package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/config"
)

// The environment of the MCP tests (ADR 0050): a Server on a real store, the real route table on a mux,
// the portal-wide switch on, and accounts in OUs whose MCP level the test sets. Requests go through the mux,
// so the registered routes and middleware are what is under test, not the handlers called directly.

type mcpEnv struct {
	t   *testing.T
	s   *Server
	mux *http.ServeMux
	ou  int64 // the unit alice and bob live in: MCP `account` for 30 days
}

func newMCPEnv(t *testing.T) *mcpEnv { return newMCPEnvOn(t, newTestStore(t)) }

// forMCPEnvs runs fn on SQLite and, when TEST_POSTGRES_DSN is set, on Postgres.
func forMCPEnvs(t *testing.T, fn func(t *testing.T, e *mcpEnv)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		fn(t, newMCPEnv(t))
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		fn(t, newMCPEnvOn(t, pgStore(t, "account_tokens")))
	})
}

func newMCPEnvOn(t *testing.T, st *Store) *mcpEnv {
	t.Helper()
	s := &Server{st: st, names: LoadNames(t.TempDir(), st), v1Rate: newRateLimiter(),
		cfg: &config.Config{SecretKey: "0123456789abcdef0123456789abcdef"}}
	s.names.fetch = func(string) string { return "" }
	e := &mcpEnv{t: t, s: s, mux: http.NewServeMux()}
	s.wireRoutes(e.mux)
	st.EnsureDefaultGroup()
	if err := st.EnsureDefaultMCPPolicy(); err != nil {
		t.Fatal(err)
	}
	// A shared Postgres database keeps the previous test's settings and Default OU values.
	mustExec(t, st, `UPDATE user_groups SET mcp_access='off',api_access='off',mcp_token_max_days=90,mcp_auth_methods='both' WHERE is_default=1`)
	if err := st.SetSetting(setMCPEnabled, "true"); err != nil {
		t.Fatal(err)
	}
	// The REST API has its own switch, off by default (ADR 0054); the tests of the shared behaviour run with
	// it on, and the tests of the separation switch it back.
	if err := st.SetSetting(setAPIEnabled, "true"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSetting(setAPIV1RatePerMin); err != nil {
		t.Fatal(err)
	}
	mustAddUser(t, s, "admin", true)
	setMCPPassword(t, s, "admin")
	e.ou = seedOU(t, st, 0, nil)
	e.setUnit(mcpLevelAccount, 30)
	e.addReader("alice", e.ou)
	e.addReader("bob", e.ou)
	return e
}

func (e *mcpEnv) addReader(name string, ou int64) {
	e.t.Helper()
	mustAddUser(e.t, e.s, name, false)
	mustExec(e.t, e.s.st, `UPDATE users SET group_id=?,active=1,expires_at=NULL WHERE username=?`, ou, name)
	setMCPPassword(e.t, e.s, name)
}

// mcpPassword is the password every test account has: the proof a step-up asks for.
func mcpPassword(name string) string { return "Pw-" + name + "-correct-horse" }

func setMCPPassword(t *testing.T, s *Server, name string) {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(mcpPassword(name)), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, s.st, `UPDATE users SET password_hash=? WHERE username=?`, string(h), name)
}

// setUnit writes the test unit's own MCP level and token lifetime (nil is NULL, inherit). The API level is
// left alone, so a test never opens /api/v1 by accident; a test that needs it passes the level as the
// optional last argument, or calls setUnitAPI.
func (e *mcpEnv) setUnit(access, maxDays any, api ...any) { e.setOU(e.ou, access, maxDays, api...) }

func (e *mcpEnv) setOU(ou int64, access, maxDays any, api ...any) {
	e.t.Helper()
	mustExec(e.t, e.s.st, `UPDATE user_groups SET mcp_access=?,mcp_token_max_days=? WHERE id=?`, access, maxDays, ou)
	if len(api) > 0 {
		mustExec(e.t, e.s.st, `UPDATE user_groups SET api_access=? WHERE id=?`, api[0], ou)
	}
}

// setUnitAPI writes only the test unit's API level (nil is NULL, inherit).
func (e *mcpEnv) setUnitAPI(access any) {
	e.t.Helper()
	mustExec(e.t, e.s.st, `UPDATE user_groups SET api_access=? WHERE id=?`, access, e.ou)
}

// setUnitMCP writes only the test unit's MCP level (nil is NULL, inherit).
func (e *mcpEnv) setUnitMCP(access any) {
	e.t.Helper()
	mustExec(e.t, e.s.st, `UPDATE user_groups SET mcp_access=? WHERE id=?`, access, e.ou)
}

// seedReport ingests one report. Distinct titles are distinct reports; a version is the written form.
func (e *mcpEnv) seedReport(symbol, title, version, md string) int64 {
	e.t.Helper()
	id, _, err := e.s.st.UpsertReport(Rep{Symbol: symbol, Name: "N" + symbol, Date: "2026-12-01", RType: "note",
		Kind: "alpha", Title: title, MD: md, Version: version})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// do sends a request through the mux as a signed-in user ("" is anonymous).
func (e *mcpEnv) do(user, method, path, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.doWith(user, method, path, body, nil)
}

// doWith is do with extra request headers.
func (e *mcpEnv) doWith(user, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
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
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

func decodeMap(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("not JSON (%d): %q", w.Code, w.Body.String())
	}
	return m
}

func wantCode(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
	}
	if code != "" {
		if got := decodeMap(t, w)["code"]; got != code {
			t.Fatalf("code %v, want %q: %s", got, code, w.Body.String())
		}
	}
}

// mint creates a personal token for user through the account API and returns its raw value. It is made for
// MCP only, as a token that names no surface is; mintAPI makes one for both surfaces, which needs the unit's
// API level to be open, and mintFor names the surfaces.
func (e *mcpEnv) mint(user, level string, days int) string {
	e.t.Helper()
	return e.mintFor(user, level, days)
}

// mintAPI is mint for both surfaces, so a test of what a credential may do reaches it on /mcp and on /api/v1
// alike.
func (e *mcpEnv) mintAPI(user, level string, days int) string {
	e.t.Helper()
	return e.mintFor(user, level, days, "mcp", "api")
}

// mintFor is mint for the named surfaces (none sends no field, which is mcp only).
func (e *mcpEnv) mintFor(user, level string, days int, surfaces ...string) string {
	e.t.Helper()
	req := map[string]any{"name": "test " + level, "level": level, "days": days}
	if len(surfaces) > 0 {
		req["surfaces"] = surfaces
	}
	body, _ := json.Marshal(req)
	w := e.doWith(user, "POST", "/api/me/mcp/tokens", string(body), map[string]string{stepUpHeader: mcpPassword(user)})
	if w.Code != http.StatusOK {
		e.t.Fatalf("mint %s/%s: %d %s", user, level, w.Code, w.Body.String())
	}
	raw, _ := decodeMap(e.t, w)["token"].(string)
	if raw == "" {
		e.t.Fatalf("no token in %s", w.Body.String())
	}
	return raw
}

// rpc posts one JSON-RPC request to /mcp with the given bearer token ("" sends none).
func (e *mcpEnv) rpc(token, method string, params any) *httptest.ResponseRecorder {
	e.t.Helper()
	msg := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		msg["params"] = params
	}
	raw, _ := json.Marshal(msg)
	return e.post(token, string(raw))
}

func (e *mcpEnv) post(token, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.postFrom(token, body, "")
}

// postFrom is post from a given source address ("" keeps the test default).
func (e *mcpEnv) postFrom(token, body, remote string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	if remote != "" {
		req.RemoteAddr = remote
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-06-18")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

type rpcReply struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeRPC(t *testing.T, w *httptest.ResponseRecorder) rpcReply {
	t.Helper()
	var r rpcReply
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
		t.Fatalf("not a JSON-RPC reply (%d, %s): %q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	return r
}

// toolNames is what tools/list answers.
func (e *mcpEnv) toolNames(token string) []string {
	e.t.Helper()
	w := e.rpc(token, "tools/list", map[string]any{})
	if w.Code != http.StatusOK {
		e.t.Fatalf("tools/list: %d %s", w.Code, w.Body.String())
	}
	var res struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(decodeRPC(e.t, w).Result, &res); err != nil {
		e.t.Fatal(err)
	}
	names := []string{}
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	return names
}

// toolResult is one tools/call answer.
type toolResult struct {
	IsError           bool            `json:"isError"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	Content           []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func (r toolResult) text() string {
	var b strings.Builder
	for _, c := range r.Content {
		b.WriteString(c.Text)
	}
	return b.String()
}

// call runs one tool. A protocol error (an unknown tool, a schema violation) comes back as an error
// result carrying its message, so a test asserts on isError either way.
func (e *mcpEnv) call(token, name string, args any) toolResult {
	e.t.Helper()
	w := e.rpc(token, "tools/call", map[string]any{"name": name, "arguments": args})
	if w.Code != http.StatusOK {
		e.t.Fatalf("tools/call %s: %d %s", name, w.Code, w.Body.String())
	}
	r := decodeRPC(e.t, w)
	if r.Error != nil {
		return toolResult{IsError: true, Content: []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{{Type: "text", Text: r.Error.Message}}}
	}
	var res toolResult
	if err := json.Unmarshal(r.Result, &res); err != nil {
		e.t.Fatalf("tools/call %s result: %v: %s", name, err, w.Body.String())
	}
	return res
}

// callOK runs a tool that must succeed and decodes its structured result into out.
func (e *mcpEnv) callOK(token, name string, args any, out any) {
	e.t.Helper()
	res := e.call(token, name, args)
	if res.IsError {
		e.t.Fatalf("%s failed: %s", name, res.text())
	}
	if err := json.Unmarshal(res.StructuredContent, out); err != nil {
		e.t.Fatalf("%s result: %v: %s", name, err, res.StructuredContent)
	}
}

// create posts to the token-creation endpoint with the step-up proof every real client sends.
func (e *mcpEnv) create(user, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.doWith(user, "POST", "/api/me/mcp/tokens", body, map[string]string{stepUpHeader: mcpPassword(user)})
}
