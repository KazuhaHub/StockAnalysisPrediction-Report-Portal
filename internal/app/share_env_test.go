package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/config"
)

// The environment of the share link API tests (ADR 0049): a Server on a real store, the real route
// table on a mux, a controllable clock, and accounts in an OU that allows sharing. Requests go through
// the mux, so the registered middleware and routes are what is under test, not the handlers called
// directly.

type shareEnv struct {
	t     *testing.T
	s     *Server
	mux   *http.ServeMux
	clock atomic.Int64
	ou    int64 // the unit the readers live in; sharing is allowed there for 30 days
	seq   atomic.Int64
}

func newShareEnv(t *testing.T) *shareEnv { return newShareEnvOn(t, newTestStore(t)) }

// forShareEnvs runs fn on SQLite and, when TEST_POSTGRES_DSN is set, on Postgres, for the tests whose
// subject is SQL the two drivers could disagree about.
func forShareEnvs(t *testing.T, fn func(t *testing.T, e *shareEnv)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		fn(t, newShareEnv(t))
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		fn(t, newShareEnvOn(t, pgStore(t)))
	})
}

func newShareEnvOn(t *testing.T, st *Store) *shareEnv {
	t.Helper()
	s := &Server{st: st, names: LoadNames(t.TempDir(), st),
		cfg: &config.Config{SecretKey: "0123456789abcdef0123456789abcdef"}}
	s.names.fetch = func(string) string { return "" }
	e := &shareEnv{t: t, s: s}
	e.setNow(shareNow)
	s.shareClock = func() time.Time { return time.Unix(0, e.clock.Load()).UTC() }
	e.mux = http.NewServeMux()
	s.wireRoutes(e.mux)
	st.EnsureDefaultGroup()
	if err := st.EnsureDefaultSharePolicy(); err != nil {
		t.Fatal(err)
	}
	mustAddUser(t, s, "admin", true)
	e.ou = seedOU(t, st, 0, nil)
	mustExec(t, st, `UPDATE user_groups SET share_allowed=1,share_max_days=30 WHERE id=?`, e.ou)
	e.addReader("alice")
	e.addReader("bob")
	return e
}

func (e *shareEnv) setNow(t time.Time) { e.clock.Store(t.UnixNano()) }
func (e *shareEnv) advance(d time.Duration) {
	e.clock.Store(time.Unix(0, e.clock.Load()).Add(d).UnixNano())
}
func (e *shareEnv) now() time.Time { return time.Unix(0, e.clock.Load()).UTC() }

func (e *shareEnv) addReader(name string) {
	e.t.Helper()
	mustAddUser(e.t, e.s, name, false)
	mustExec(e.t, e.s.st, `UPDATE users SET group_id=? WHERE username=?`, e.ou, name)
}

func (e *shareEnv) setUnit(allowed, maxDays any) {
	e.t.Helper()
	mustExec(e.t, e.s.st, `UPDATE user_groups SET share_allowed=?,share_max_days=? WHERE id=?`, allowed, maxDays, e.ou)
}

func (e *shareEnv) setCeiling(v string) {
	e.t.Helper()
	if err := e.s.st.SetSetting(setShareMaxLifetimeDays, v); err != nil {
		e.t.Fatal(err)
	}
}

func (e *shareEnv) setLimit(key string, v int) {
	e.t.Helper()
	if err := e.s.st.SetSetting(key, fmt.Sprint(v)); err != nil {
		e.t.Fatal(err)
	}
}

// report ingests one report. Distinct titles are distinct reports; a version is the written form.
func (e *shareEnv) report(title, version string) int64 {
	e.t.Helper()
	id, _, err := e.s.st.UpsertReport(Rep{Symbol: "600519", Name: "N", Date: "2026-12-01", RType: "note",
		Kind: "alpha", Title: title, MD: "# body of " + title, Version: version})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// do sends a request through the mux as user ("" is anonymous).
func (e *shareEnv) do(user, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	var req *http.Request
	if user == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = sessionForPath(e.t, e.s, user, "", path)
		req.Method = method
	}
	if body != "" {
		req.Body = io.NopCloser(strings.NewReader(body))
		req.ContentLength = int64(len(body))
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

// open posts to the public endpoint from addr (an IP, no port; "" is the default test address).
func (e *shareEnv) open(token, passcode, addr string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	e.t.Helper()
	body := map[string]any{"token": token}
	if passcode != "" {
		body["passcode"] = passcode
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/share/open", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	if addr != "" {
		req.RemoteAddr = addr + ":40000"
	}
	for _, m := range mutate {
		m(req)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

func wantStatus(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d (%s), want %d %s", w.Code, w.Body.String(), status, code)
	}
	if code != "" {
		if got := decodeBody(t, w)["code"]; got != code {
			t.Fatalf("code %v (%s), want %s", got, w.Body.String(), code)
		}
	}
}

type madeShare struct {
	ID      int64
	Token   string
	Expires *string
}

// create makes a link through the API as user and fails unless it answers 201.
func (e *shareEnv) create(user string, report int64, days int, passcode string) madeShare {
	e.t.Helper()
	in := map[string]any{"report_id": report, "days": days}
	if passcode != "" {
		in["passcode"] = passcode
	}
	raw, _ := json.Marshal(in)
	return e.createBody(user, string(raw))
}

func (e *shareEnv) createBody(user, raw string) madeShare {
	e.t.Helper()
	w := e.do(user, "POST", "/api/shares", raw)
	if w.Code != http.StatusCreated {
		e.t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var out struct {
		ID      int64   `json:"id"`
		Token   string  `json:"token"`
		Expires *string `json:"expires_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		e.t.Fatal(err)
	}
	return madeShare{out.ID, out.Token, out.Expires}
}

// seed writes a link straight to the store: no API, no bcrypt at cost 12. passcode "" is none.
func (e *shareEnv) seed(user string, report int64, expires *time.Time, passcode string) madeShare {
	e.t.Helper()
	token, hash, err := newShareToken()
	if err != nil {
		e.t.Fatal(err)
	}
	var ph string
	if passcode != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(passcode), 4)
		if err != nil {
			e.t.Fatal(err)
		}
		ph = string(h)
	}
	id, err := e.s.st.CreateShare(NewShare{TokenHash: hash, ResourceType: ShareResourceReport, ResourceID: report,
		CreatedBy: user, ExpiresAt: expires, PasscodeHash: ph}, e.now())
	if err != nil {
		e.t.Fatal(err)
	}
	return madeShare{ID: id, Token: token}
}

func (e *shareEnv) in(d time.Duration) *time.Time { v := e.now().Add(d); return &v }

func (e *shareEnv) share(id int64) *Share {
	e.t.Helper()
	sh, err := e.s.st.ShareByID(id)
	if err != nil {
		e.t.Fatalf("share %d: %v", id, err)
	}
	return sh
}

func (e *shareEnv) auditRows(action string) []AuditEntry {
	rows, _ := e.s.st.ListAudit(AuditFilter{Action: action, Limit: 1000})
	return rows
}

func (e *shareEnv) audited(action string, id int64) []AuditEntry {
	rows, _ := e.s.st.ListAudit(AuditFilter{Action: action, TargetType: "share", TargetID: itoa64(id), Limit: 1000})
	return rows
}

// grantExternal makes user a restricted reader who can read reports of the given version and nothing
// else, and returns nothing: the read scope is the account's own.
func (e *shareEnv) grantExternal(user, version string) {
	e.t.Helper()
	mustExec(e.t, e.s.st, `UPDATE users SET restricted=1 WHERE username=?`, user)
	if err := e.s.st.SaveVersion(ReportVersion{Name: version, Label: version, Visibility: VisibilityAll}); err != nil {
		e.t.Fatal(err)
	}
	if err := e.s.st.SetVersionGrants(version, []string{userPrincipal(user)}); err != nil {
		e.t.Fatal(err)
	}
}
