package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/driver"
)

// captureBackendRefusalLog redirects the standard logger and clears the refusal limiter, so each test
// starts with every reason unseen. It must not run in parallel: the logger is process-wide.
func captureBackendRefusalLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	clearPlatformRefusals := func() {
		platformRefusals.Lock()
		clear(platformRefusals.last)
		platformRefusals.Unlock()
	}
	clearPlatformRefusals()
	var logged bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(previous); clearPlatformRefusals() })
	return &logged
}

func backendLogLines(logged *bytes.Buffer) []string {
	var lines []string
	for _, line := range strings.Split(logged.String(), "\n") {
		if strings.Contains(line, "app platform backend request refused") {
			lines = append(lines, line)
		}
	}
	return lines
}

func requireBackendRefusalLine(t *testing.T, logged *bytes.Buffer, want ...string) {
	t.Helper()
	lines := backendLogLines(logged)
	if len(lines) != 1 {
		t.Fatalf("a refused request must log exactly one line, got %d: %q", len(lines), logged.String())
	}
	for _, part := range want {
		if !strings.Contains(lines[0], part) {
			t.Fatalf("log line lacks %q: %s", part, lines[0])
		}
	}
}

func requireNoBackendSecrets(t *testing.T, logged *bytes.Buffer, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if secret != "" && strings.Contains(logged.String(), secret) {
			t.Fatalf("the log leaked %q: %s", secret, logged.String())
		}
	}
}

func TestPlatformBackendRefusalLogged(t *testing.T) {
	s, mux, _, path, cookie, body := platformBackendHTTPFixture(t, false)
	installation := strings.Split(path, "/")[4]
	secrets := []string{cookie, "fixture", "Cookie", "Authorization"}

	t.Run("binding mismatch", func(t *testing.T) {
		logged := captureBackendRefusalLog(t)
		stale := strings.Replace(body, `"generation":"1"`, `"generation":"2"`, 1)
		w := platformBackendHTTPCall(mux, path, cookie, stale, nil)
		if w.Code != 404 || strings.TrimSpace(w.Body.String()) != "application unavailable" {
			t.Fatal("the client answer changed", w.Code, w.Body.String())
		}
		requireBackendRefusalLine(t, logged, "WARNING", "installation="+installation, "kind=viewer", "method=POST", `path="/v1/echo"`, "reason=binding_mismatch", "error=")
		requireNoBackendSecrets(t, logged, secrets...)
		// The same refusal again is the same event of a polling frontend: it is not logged twice.
		platformBackendHTTPCall(mux, path, cookie, stale, nil)
		if n := len(backendLogLines(logged)); n != 1 {
			t.Fatal("a repeated refusal flooded the log", n)
		}
	})

	t.Run("admin route", func(t *testing.T) {
		logged := captureBackendRefusalLog(t)
		admin := strings.TrimSuffix(path, "/backend") + "/admin/backend"
		w := platformBackendHTTPCall(mux, admin, cookie, body, nil)
		if w.Code != 404 {
			t.Fatal("a non-administrator reached the admin backend", w.Code)
		}
		requireBackendRefusalLine(t, logged, "installation="+installation, "kind=admin", "method=POST", "reason=access_unavailable")
		requireNoBackendSecrets(t, logged, secrets...)
	})

	t.Run("runtime unavailable", func(t *testing.T) {
		logged := captureBackendRefusalLog(t)
		w := platformBackendHTTPCall(mux, path, cookie, body, nil)
		if w.Code != 503 {
			t.Fatal("unconfigured runtime", w.Code)
		}
		requireBackendRefusalLine(t, logged, "kind=viewer", "reason=runtime_unavailable")
		requireNoBackendSecrets(t, logged, secrets...)
	})

	t.Run("invalid request", func(t *testing.T) {
		logged := captureBackendRefusalLog(t)
		w := platformBackendHTTPCall(mux, path, cookie, `{"secret-looking":"fixture"}`, nil)
		if w.Code != 400 {
			t.Fatal("invalid request", w.Code)
		}
		requireBackendRefusalLine(t, logged, "reason=invalid_request", `path="-"`)
		requireNoBackendSecrets(t, logged, secrets...)
	})

	endpoint := platformRuntimeEndpoint{path: "/tmp/runner.sock", controllerUID: 41001, controllerGID: 41001}
	s.platformBackendEndpoint.Store(&endpoint)

	t.Run("send failure keeps its reason", func(t *testing.T) {
		logged := captureBackendRefusalLog(t)
		s.platformBackendSend = func(context.Context, platformActorSession, string, platformBackendRequestBinding, string, string, []byte, platformRuntimeEndpoint) (driver.BackendResponse, error) {
			return driver.BackendResponse{}, platformBackendReason(backendReasonRootGate, errAppPlatformStageEvidence)
		}
		w := platformBackendHTTPCall(mux, path, cookie, body, nil)
		if w.Code != 404 || strings.TrimSpace(w.Body.String()) != "application unavailable" {
			t.Fatal("the client answer changed", w.Code, w.Body.String())
		}
		requireBackendRefusalLine(t, logged, "reason=root_gate", errAppPlatformStageEvidence.Error())
		requireNoBackendSecrets(t, logged, secrets...)
	})

	t.Run("query is not logged", func(t *testing.T) {
		logged := captureBackendRefusalLog(t)
		s.platformBackendSend = func(context.Context, platformActorSession, string, platformBackendRequestBinding, string, string, []byte, platformRuntimeEndpoint) (driver.BackendResponse, error) {
			return driver.BackendResponse{}, errors.New("boom")
		}
		withQuery := strings.Replace(body, `"path":"/v1/echo"`, `"path":"/v1/echo?token=SECRETQUERY"`, 1)
		if w := platformBackendHTTPCall(mux, path, cookie, withQuery, nil); w.Code != 404 {
			t.Fatal("the query request was not refused by the hook", w.Code, w.Body.String())
		}
		requireBackendRefusalLine(t, logged, `path="/v1/echo"`, "query=1")
		requireNoBackendSecrets(t, logged, "SECRETQUERY", "token=")
	})

	t.Run("untagged send failure", func(t *testing.T) {
		logged := captureBackendRefusalLog(t)
		s.platformBackendSend = func(context.Context, platformActorSession, string, platformBackendRequestBinding, string, string, []byte, platformRuntimeEndpoint) (driver.BackendResponse, error) {
			return driver.BackendResponse{}, errors.New("boom")
		}
		platformBackendHTTPCall(mux, path, cookie, body, nil)
		requireBackendRefusalLine(t, logged, "reason=send_failed", `error="boom"`)
	})

	t.Run("uncertain outcome", func(t *testing.T) {
		logged := captureBackendRefusalLog(t)
		s.platformBackendSend = func(context.Context, platformActorSession, string, platformBackendRequestBinding, string, string, []byte, platformRuntimeEndpoint) (driver.BackendResponse, error) {
			return driver.BackendResponse{}, errors.Join(errAppPlatformBackendRequestUncertain, platformBackendReason(backendReasonRunnerRequest, errors.New("socket closed")))
		}
		w := platformBackendHTTPCall(mux, path, cookie, body, nil)
		if w.Code != 502 || !strings.Contains(w.Body.String(), "app_platform_request_uncertain") {
			t.Fatal("the uncertain answer changed", w.Code, w.Body.String())
		}
		requireBackendRefusalLine(t, logged, "reason=runner_request", "socket closed")
	})

	t.Run("real send path tags its refusal", func(t *testing.T) {
		logged := captureBackendRefusalLog(t)
		s.platformBackendSend = nil
		platformBackendHTTPCall(mux, path, cookie, body, nil)
		lines := backendLogLines(logged)
		if len(lines) != 1 {
			t.Fatalf("want one line, got %q", logged.String())
		}
		if strings.Contains(lines[0], "reason=send_failed") {
			t.Fatal("a refusal of the real send path was left untagged: " + lines[0])
		}
		requireNoBackendSecrets(t, logged, secrets...)
	})

	t.Run("success logs nothing", func(t *testing.T) {
		logged := captureBackendRefusalLog(t)
		s.platformBackendSend = func(context.Context, platformActorSession, string, platformBackendRequestBinding, string, string, []byte, platformRuntimeEndpoint) (driver.BackendResponse, error) {
			return driver.BackendResponse{Status: 200, Body: []byte(`{"ok":true}`)}, nil
		}
		w := platformBackendHTTPCall(mux, path, cookie, body, nil)
		if w.Code != 200 || logged.Len() != 0 {
			t.Fatal("a successful request logged", w.Code, logged.String())
		}
	})
}

// The real gate of the backend's starting operation, not a stand-in: a roll back whose operation is no
// longer a clean completed one is refused by checkPlatformManagedUpdateBackendRoot, and the log names it.
func TestPlatformBackendRefusalLogsRealRootGate(t *testing.T) {
	f := unstartedUpdateFixture(t, false)
	h := newMigrationHTTP(t, f)
	rollBackFailedOverHTTP(t, f, h, f.op)
	expectRolledBack(t, f, h)
	s := f.s
	s.platformBackendEndpoint.Store(&f.endpoint)
	actor := platformManagedFixtureSession(t, s)
	access, err := s.preparePlatformWritableBackendAccess(context.Background(), actor, f.lease.installationID)
	if err != nil {
		t.Fatal(err)
	}
	binding := platformBackendRequestBinding{Generation: strconv.FormatInt(access.intent.generation, 10), PolicyRevision: strconv.FormatInt(access.policy, 10), ReleaseSHA256: platformDigest(access.intent.start.writer.descriptor)}
	access.Close()
	request, _ := json.Marshal(map[string]any{"binding": binding, "method": "POST", "path": "/v1/echo", "body": `{"value":"fixture"}`})
	path := "/api/app-platform/installations/" + f.lease.installationID + "/backend"
	call := func() *httptest.ResponseRecorder {
		return platformBackendHTTPCall(h.mux, path, h.cookie, string(request), nil)
	}

	// The real gate runs on a genuine rolled back registration. The fixture has no live runner socket, so the
	// gate refuses at its runner read, as an unreachable or unsafe runner would in production; the log must
	// name the gate, not the generic send failure.
	logged := captureBackendRefusalLog(t)
	w := call()
	if w.Code != 404 || strings.TrimSpace(w.Body.String()) != "application unavailable" {
		t.Fatal("the client answer changed", w.Code, w.Body.String())
	}
	requireBackendRefusalLine(t, logged, "reason=root_gate", "installation="+f.lease.installationID, "kind=viewer")
	requireNoBackendSecrets(t, logged, h.cookie, "fixture")
}

// Access of generation 2 or later without its update start intent is its own refusal, not a binding mismatch.
func TestPlatformBackendUpdateIntentMissingReason(t *testing.T) {
	f := unstartedUpdateFixture(t, false)
	h := newMigrationHTTP(t, f)
	rollBackFailedOverHTTP(t, f, h, f.op)
	s := f.s
	actor := platformManagedFixtureSession(t, s)
	access, err := s.preparePlatformWritableBackendAccess(context.Background(), actor, f.lease.installationID)
	if err != nil {
		t.Fatal(err)
	}
	defer access.Close()
	access.intent.update = nil
	_, err = s.requestPlatformUpdateStartBackend(context.Background(), actor, f.lease.installationID, nil, "POST", "/v1/echo", []byte(`{}`), f.endpoint, access, nil)
	if err == nil || platformBackendReasonOf(err, "") != backendReasonUpdateIntentMissing {
		t.Fatalf("reason %q, error %v", platformBackendReasonOf(err, ""), err)
	}
}

func TestPlatformBackendReasonTagging(t *testing.T) {
	inner := errors.New("inner")
	tagged := platformBackendReason(backendReasonHandshake, inner)
	if !errors.Is(tagged, inner) || platformBackendReasonOf(tagged, "x") != backendReasonHandshake {
		t.Fatal("tag lost the error or the reason")
	}
	if platformBackendReasonOf(platformBackendReason(backendReasonSign, tagged), "x") != backendReasonHandshake {
		t.Fatal("the innermost reason must win")
	}
	if platformBackendReason(backendReasonSign, nil) != nil || platformBackendReasonOf(inner, "fallback") != "fallback" {
		t.Fatal("nil or untagged handling")
	}
}
