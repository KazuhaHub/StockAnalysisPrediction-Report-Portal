package app

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// OAuth 2.1 for the MCP endpoint (ADR 0050, phase 3). Requests go through the real mux, so the registered
// routes and middleware are what is under test.

const oauthTestRedirect = "https://client.example.com/callback"

func pkcePair(seed string) (verifier, challenge string) {
	verifier = strings.Repeat(seed, 43)[:43]
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// postForm sends an application/x-www-form-urlencoded request with no session, as an OAuth client does.
func (e *mcpEnv) postForm(path string, vals url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

func (e *mcpEnv) get(path string) *httptest.ResponseRecorder {
	e.t.Helper()
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

// registerClient registers a public client and returns its id.
func (e *mcpEnv) registerClient(name string, redirects ...string) string {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"client_name": name, "redirect_uris": redirects, "token_endpoint_auth_method": "none"})
	req := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		e.t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	id, _ := decodeMap(e.t, w)["client_id"].(string)
	if id == "" {
		e.t.Fatalf("no client_id: %s", w.Body.String())
	}
	return id
}

func authorizeURL(client, redirect, challenge, state string, extra url.Values) string {
	v := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {redirect},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "state": {state}}
	for k, vs := range extra {
		v[k] = vs
	}
	return "/oauth/authorize?" + v.Encode()
}

// beginAuthorize runs GET /oauth/authorize and returns the pending request id the consent page is given.
func (e *mcpEnv) beginAuthorize(client, redirect, challenge string) string {
	e.t.Helper()
	w := e.get(authorizeURL(client, redirect, challenge, "st-1", nil))
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || loc == nil || loc.Path != "/oauth/consent" || loc.Query().Get("request") == "" {
		e.t.Fatalf("authorize: %d Location %q", w.Code, w.Header().Get("Location"))
	}
	return loc.Query().Get("request")
}

// decide posts the consent decision as user, with the step-up proof an approval needs.
func (e *mcpEnv) decide(user, req string, allow bool, level string) *httptest.ResponseRecorder {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"allow": allow, "level": level})
	return e.doWith(user, "POST", "/api/oauth/requests/"+req+"/decision", string(body), map[string]string{stepUpHeader: mcpPassword(user)})
}

// approve runs authorize + approve and returns the code the client gets back.
func (e *mcpEnv) approve(user, client, redirect, challenge, level string) string {
	e.t.Helper()
	req := e.beginAuthorize(client, redirect, challenge)
	w := e.decide(user, req, true, level)
	if w.Code != 200 {
		e.t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	back, _ := url.Parse(decodeMap(e.t, w)["redirect"].(string))
	if back.Query().Get("state") != "st-1" || back.Query().Get("code") == "" {
		e.t.Fatalf("redirect %q lacks the code or the echoed state", back)
	}
	return back.Query().Get("code")
}

func (e *mcpEnv) exchange(client, code, verifier, redirect string) *httptest.ResponseRecorder {
	return e.postForm("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {client},
		"code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirect}})
}

func (e *mcpEnv) refresh(client, refresh string) *httptest.ResponseRecorder {
	return e.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {refresh}})
}

type oauthTokens struct{ Access, Refresh, Scope string }

// connect runs the whole flow and returns the client's tokens.
func (e *mcpEnv) connect(user, level string) (client string, tok oauthTokens) {
	e.t.Helper()
	client = e.registerClient("Test Assistant", oauthTestRedirect)
	verifier, challenge := pkcePair("a")
	code := e.approve(user, client, oauthTestRedirect, challenge, level)
	w := e.exchange(client, code, verifier, oauthTestRedirect)
	if w.Code != 200 {
		e.t.Fatalf("token: %d %s", w.Code, w.Body.String())
	}
	m := decodeMap(e.t, w)
	tok = oauthTokens{Access: m["access_token"].(string), Refresh: m["refresh_token"].(string), Scope: fmt.Sprint(m["scope"])}
	return client, tok
}

func wantOAuthError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
	}
	if got := decodeMap(t, w)["error"]; got != code {
		t.Fatalf("error %v, want %q: %s", got, code, w.Body.String())
	}
}

// ---------- metadata and the challenge ----------

func TestOAuthMetadataDocuments(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		if err := e.s.st.SetSetting("public_url", "https://portal.example.com/"); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
			w := e.get(path)
			wantCode(t, w, 200, "")
			m := decodeMap(t, w)
			if m["resource"] != "https://portal.example.com/mcp" {
				t.Errorf("%s resource = %v", path, m["resource"])
			}
			if as, _ := m["authorization_servers"].([]any); len(as) != 1 || as[0] != "https://portal.example.com" {
				t.Errorf("%s authorization_servers = %v", path, m["authorization_servers"])
			}
			if w.Header().Get("Access-Control-Allow-Origin") != "*" {
				t.Errorf("%s has no CORS header", path)
			}
		}
		m := decodeMap(t, e.get("/.well-known/oauth-authorization-server"))
		base := "https://portal.example.com"
		for k, want := range map[string]string{"issuer": base, "authorization_endpoint": base + "/oauth/authorize",
			"token_endpoint": base + "/oauth/token", "registration_endpoint": base + "/oauth/register", "revocation_endpoint": base + "/oauth/revoke"} {
			if m[k] != want {
				t.Errorf("%s = %v, want %s", k, m[k], want)
			}
		}
		if cm, _ := m["code_challenge_methods_supported"].([]any); len(cm) != 1 || cm[0] != "S256" {
			t.Errorf("code_challenge_methods_supported = %v, want only S256", m["code_challenge_methods_supported"])
		}
		if am, _ := m["token_endpoint_auth_methods_supported"].([]any); len(am) != 1 || am[0] != "none" {
			t.Errorf("token_endpoint_auth_methods_supported = %v, want only none", am)
		}
		// Without a configured public address the request's own origin is used, and a forwarded scheme is believed
		// only from a trusted proxy (the loopback peer of the test default is trusted; 192.0.2.1 is not).
		if err := e.s.st.DeleteSetting("public_url"); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "http://portal.internal/.well-known/oauth-protected-resource", nil)
		req.Host = "portal.internal"
		req.RemoteAddr = "192.0.2.1:1234"
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if got := decodeMap(t, rec)["resource"]; got != "http://portal.internal/mcp" {
			t.Errorf("an untrusted peer's X-Forwarded-Proto was believed: %v", got)
		}
		e.s.trustedNets, _ = parseTrustedProxies([]string{"192.0.2.0/24"})
		rec = httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if got := decodeMap(t, rec)["resource"]; got != "https://portal.internal/mcp" {
			t.Errorf("a trusted proxy's X-Forwarded-Proto was ignored: %v", got)
		}
	})
}

func TestMCPUnauthorizedPointsAtTheProtectedResourceMetadata(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		if err := e.s.st.SetSetting("public_url", "https://portal.example.com"); err != nil {
			t.Fatal(err)
		}
		w := e.rpc("", "tools/list", nil)
		wantCode(t, w, 401, "unauthorized")
		want := `resource_metadata="https://portal.example.com/.well-known/oauth-protected-resource"`
		if ch := w.Header().Get("WWW-Authenticate"); !strings.HasPrefix(ch, "Bearer") || !strings.Contains(ch, want) {
			t.Fatalf("WWW-Authenticate = %q, want a Bearer challenge carrying %s", ch, want)
		}
		// A personal token still works unchanged.
		tok := e.mint("alice", "read", 5)
		if w := e.rpc(tok, "tools/list", map[string]any{}); w.Code != 200 {
			t.Fatalf("a personal token was refused: %d", w.Code)
		}
	})
}

// ---------- dynamic client registration ----------

func TestOAuthRegistrationValidatesTheClient(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		post := func(body string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			e.mux.ServeHTTP(w, req)
			return w
		}
		good := []string{"https://claude.ai/api/mcp/auth_callback", "http://127.0.0.1:33418/cb", "http://localhost/cb", "http://[::1]:8080/cb",
			"com.anysphere.cursor://oauth/callback", "io.github.app.client:/callback", "workbuddy://callback", "cursor://anysphere.cursor-retrieval/oauth/callback"}
		for _, u := range good {
			w := post(`{"client_name":"App","redirect_uris":["` + u + `"],"token_endpoint_auth_method":"none"}`)
			if w.Code != http.StatusCreated {
				t.Errorf("%s refused: %d %s", u, w.Code, w.Body.String())
				continue
			}
			m := decodeMap(t, w)
			if m["token_endpoint_auth_method"] != "none" || m["client_id"] == "" || m["client_secret"] != nil {
				t.Errorf("%s: a public client must be issued an id and no secret: %v", u, m)
			}
		}
		bad := []string{"http://client.example.com/cb", "https://client.example.com/cb#frag", "javascript:alert(1)", "data:text/html,x",
			"file:///etc/passwd", "https://user:pw@client.example.com/cb", "/relative", "https:///nohost", "", "ftp://x.example.com/cb",
			// Schemes the system or a browser handles for other purposes are never an app's callback.
			"ms-word:ofe|u|http://x", "ms-appx.web://x", "search-ms:query=x", "jnlp:x", "itms-services://?action=x", "shell:startup", "smb://h/s"}
		for _, u := range bad {
			w := post(`{"client_name":"App","redirect_uris":[` + jsonString(u) + `]}`)
			wantOAuthError(t, w, 400, "invalid_redirect_uri")
		}
		wantOAuthError(t, post(`{"client_name":"App","redirect_uris":[]}`), 400, "invalid_redirect_uri")
		wantOAuthError(t, post(`{"client_name":"App"}`), 400, "invalid_redirect_uri")
		many := make([]string, 0, 11)
		for i := 0; i < 11; i++ {
			many = append(many, fmt.Sprintf("https://client.example.com/cb%d", i))
		}
		mb, _ := json.Marshal(map[string]any{"client_name": "App", "redirect_uris": many})
		wantOAuthError(t, post(string(mb)), 400, "invalid_redirect_uri")
		// Only public clients: a client that asks to authenticate with a secret is refused, not downgraded.
		wantOAuthError(t, post(`{"client_name":"App","redirect_uris":["https://c.example.com/cb"],"token_endpoint_auth_method":"client_secret_basic"}`), 400, "invalid_client_metadata")
		wantOAuthError(t, post(`{"client_name":"App","redirect_uris":["https://c.example.com/cb"],"grant_types":["client_credentials"]}`), 400, "invalid_client_metadata")
		wantOAuthError(t, post(`not json`), 400, "invalid_client_metadata")
		// The name is capped and cleaned, never refused for length alone.
		w := post(`{"client_name":"` + strings.Repeat("n", 300) + `\u0007x","redirect_uris":["https://c.example.com/cb"]}`)
		wantCode(t, w, 201, "")
		if name, _ := decodeMap(t, w)["client_name"].(string); len([]rune(name)) > oauthClientNameMax || strings.ContainsRune(name, 7) {
			t.Errorf("name not capped or cleaned: %q", name)
		}
		// Registering is audited nowhere (it is logged), and writes a client row only.
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM audit_log WHERE action LIKE 'oauth.%'`); n != 0 {
			t.Errorf("registration wrote %d audit rows", n)
		}
	})
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestOAuthRegistrationIsRateLimitedPerSource(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	var last int
	for i := 0; i < oauthRegisterPerHour+1; i++ {
		req := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"client_name":"A","redirect_uris":["https://c.example.com/cb"]}`))
		req.RemoteAddr = "198.51.100.7:4000"
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, req)
		last = w.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("registration %d from one source answered %d, want 429", oauthRegisterPerHour+1, last)
	}
	req := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"client_name":"A","redirect_uris":["https://c.example.com/cb"]}`))
	req.RemoteAddr = "198.51.100.8:4000"
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("another source was limited too: %d", w.Code)
	}
}

// ---------- the flow ----------

func TestOAuthAuthorizationCodeFlowEndToEnd(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client, tok := e.connect("alice", "read")
		if !strings.HasPrefix(tok.Access, "rpm_") || !strings.HasPrefix(tok.Refresh, "rpr_") {
			t.Fatalf("token shapes: %q %q", tok.Access, tok.Refresh)
		}
		// The access token opens /mcp at the level that was approved.
		names := e.toolNames(tok.Access)
		if len(names) != 5 {
			t.Fatalf("a read grant sees %v, want the five read tools", names)
		}
		// It is listed on the account page as a connected app, by the client's name, with a level and no value.
		list := e.do("alice", "GET", "/api/me/mcp/tokens", "")
		wantCode(t, list, 200, "")
		if strings.Contains(list.Body.String(), tok.Access) || strings.Contains(list.Body.String(), tok.Refresh) {
			t.Fatal("the list leaks a credential")
		}
		toks := decodeMap(t, list)["tokens"].([]any)
		if len(toks) != 1 {
			t.Fatalf("list = %v", toks)
		}
		row := toks[0].(map[string]any)
		if row["kind"] != "oauth" || row["name"] != "Test Assistant" || row["level"] != "read" || row["client_id"] != client || row["status"] != "active" {
			t.Fatalf("row = %v", row)
		}
		// The approval and the credential are audited; the secrets are not.
		if n := len(e.auditRows(AuditOAuthConsent)); n != 1 {
			t.Errorf("%d consent audit rows, want 1", n)
		}
		if n := len(e.auditRows(AuditMCPTokenCreate)); n != 1 {
			t.Errorf("%d credential-creation audit rows, want 1", n)
		}
		for _, a := range []string{AuditOAuthConsent, AuditMCPTokenCreate} {
			for _, r := range e.auditRows(a) {
				if strings.Contains(r.Detail, tok.Access) || strings.Contains(r.Detail, tok.Refresh) {
					t.Fatalf("audit row carries a secret: %s", r.Detail)
				}
			}
		}
		// The response said how to use it, and was never cached.
		w := e.refresh(client, tok.Refresh)
		wantCode(t, w, 200, "")
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q on a token response", w.Header().Get("Cache-Control"))
		}
		m := decodeMap(t, w)
		if m["token_type"] != "Bearer" || m["expires_in"] != float64(3600) {
			t.Errorf("token response = %v", m)
		}
	})
}

func TestOAuthAuthorizeRefusals(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("App", oauthTestRedirect)
		_, challenge := pkcePair("b")
		// An unknown client or an unregistered redirect never redirects: the page that explains it is ours.
		for _, u := range []string{
			authorizeURL("rpc_nope", oauthTestRedirect, challenge, "s", nil),
			authorizeURL(client, "https://evil.example.com/callback", challenge, "s", nil),
			authorizeURL(client, oauthTestRedirect+"/../x", challenge, "s", nil),
		} {
			w := e.get(u)
			loc := w.Header().Get("Location")
			if w.Code != http.StatusFound || !strings.HasPrefix(loc, "/oauth/consent?error=") {
				t.Errorf("%s → %d %q, want our own error page", u, w.Code, loc)
			}
		}
		// Every other fault is raised before anyone has approved anything, so it is shown on our own page too:
		// nothing goes back to the client's address until a signed-in person has chosen Allow or Deny.
		for name, u := range map[string]string{
			"plain":        authorizeURL(client, oauthTestRedirect, challenge, "s", url.Values{"code_challenge_method": {"plain"}}),
			"no method":    authorizeURL(client, oauthTestRedirect, challenge, "s", url.Values{"code_challenge_method": {""}}),
			"no challenge": authorizeURL(client, oauthTestRedirect, "", "s", nil),
			"short":        authorizeURL(client, oauthTestRedirect, "abc", "s", nil),
			"token":        authorizeURL(client, oauthTestRedirect, challenge, "s", url.Values{"response_type": {"token"}}),
			"resource":     authorizeURL(client, oauthTestRedirect, challenge, "s", url.Values{"resource": {"https://other.example.com/mcp"}}),
		} {
			w := e.get(u)
			loc := w.Header().Get("Location")
			if w.Code != http.StatusFound || !strings.HasPrefix(loc, "/oauth/consent?error=") {
				t.Errorf("%s -> %d %q, want our own error page and no redirect to the client", name, w.Code, loc)
			}
			if strings.Contains(loc, "client.example.com") {
				t.Errorf("%s leaked a redirect to the client: %q", name, loc)
			}
		}
		// The portal's own /mcp is the one resource.
		if err := e.s.st.SetSetting("public_url", "https://portal.example.com"); err != nil {
			t.Fatal(err)
		}
		w := e.get(authorizeURL(client, oauthTestRedirect, challenge, "s", url.Values{"resource": {"https://portal.example.com/mcp"}}))
		if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/oauth/consent?request=") {
			t.Errorf("the right resource was refused: %q", loc)
		}
	})
}

func TestOAuthLoopbackRedirectMatchesOnAnyPort(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("Desktop", "http://127.0.0.1/callback")
		_, challenge := pkcePair("c")
		w := e.get(authorizeURL(client, "http://127.0.0.1:53682/callback", challenge, "s", nil))
		if !strings.HasPrefix(w.Header().Get("Location"), "/oauth/consent?request=") {
			t.Fatalf("a loopback redirect on another port was refused: %q", w.Header().Get("Location"))
		}
		// Only the port is free: another host, path or scheme is not a match.
		for _, u := range []string{"http://localhost:53682/callback", "http://127.0.0.1:53682/other", "https://127.0.0.1:53682/callback"} {
			w := e.get(authorizeURL(client, u, challenge, "s", nil))
			if !strings.HasPrefix(w.Header().Get("Location"), "/oauth/consent?error=") {
				t.Errorf("%s was accepted", u)
			}
		}
	})
}

func TestOAuthConsentDecisionIsGuarded(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("App", oauthTestRedirect)
		_, challenge := pkcePair("d")
		req := e.beginAuthorize(client, oauthTestRedirect, challenge)
		// Anonymous: refused.
		wantCode(t, e.do("", "POST", "/api/oauth/requests/"+req+"/decision", `{"allow":true,"level":"read"}`), 401, "")
		wantCode(t, e.do("", "GET", "/api/oauth/requests/"+req, ""), 401, "")
		// Approving asks for the step-up a new credential asks for, unless the person signed in a moment ago.
		w := e.doAged("alice", "POST", "/api/oauth/requests/"+req+"/decision", `{"allow":true,"level":"read"}`)
		if w.Code != 403 {
			t.Fatalf("approval without a step-up: %d %s", w.Code, w.Body.String())
		}
		// A cross-site page cannot post it, whatever the cookie.
		w = e.doWith("alice", "POST", "/api/oauth/requests/"+req+"/decision", `{"allow":true,"level":"read"}`,
			map[string]string{stepUpHeader: mcpPassword("alice"), "Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.com"})
		if w.Code != 403 {
			t.Fatalf("a cross-origin approval: %d %s", w.Code, w.Body.String())
		}
		// An unknown request is gone, not "forbidden".
		wantCode(t, e.decide("alice", "nosuchrequest", true, "read"), 410, "oauth_request_expired")
		// Denying needs no proof and goes back with access_denied and the state.
		w = e.do("alice", "POST", "/api/oauth/requests/"+req+"/decision", `{"allow":false}`)
		wantCode(t, w, 200, "")
		back, _ := url.Parse(decodeMap(t, w)["redirect"].(string))
		if back.Query().Get("error") != "access_denied" || back.Query().Get("state") != "st-1" || back.Query().Get("code") != "" {
			t.Fatalf("deny redirect = %s", back)
		}
		// The request is used up: a second answer (even an approval) finds nothing.
		wantCode(t, e.decide("alice", req, true, "read"), 410, "oauth_request_expired")
		if n := len(e.auditRows(AuditOAuthConsent)); n != 0 {
			t.Errorf("a refusal wrote %d consent rows", n)
		}
	})
}

func TestOAuthConsentOffersOnlyWhatTheOUAllows(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("Claude", oauthTestRedirect)
		_, challenge := pkcePair("e")
		info := func() map[string]any {
			req := e.beginAuthorize(client, oauthTestRedirect, challenge)
			w := e.do("alice", "GET", "/api/oauth/requests/"+req, "")
			wantCode(t, w, 200, "")
			return decodeMap(t, w)
		}
		levels := func(m map[string]any) string {
			var out []string
			for _, l := range m["allowed_levels"].([]any) {
				out = append(out, l.(string))
			}
			return strings.Join(out, ",")
		}
		m := info()
		if levels(m) != "read,account" || m["enabled"] != true || m["lifetime_days"] != float64(30) {
			t.Fatalf("account OU: %v", m)
		}
		cl := m["client"].(map[string]any)
		rd := m["redirect"].(map[string]any)
		if cl["name"] != "Claude" || rd["host"] != "client.example.com" || rd["kind"] != "web" {
			t.Fatalf("client or redirect not shown: %v %v", cl, rd)
		}
		e.setUnit(mcpLevelRead, 30)
		if got := levels(info()); got != "read" {
			t.Fatalf("read OU offers %q", got)
		}
		req := e.beginAuthorize(client, oauthTestRedirect, challenge)
		wantCode(t, e.decide("alice", req, true, "account"), 403, "mcp_level_over_policy")
		wantCode(t, e.decide("alice", req, true, "bogus"), 400, "mcp_level_value")
		e.setUnit(mcpLevelOff, 30)
		m = info()
		if levels(m) != "" || m["access"] != "off" {
			t.Fatalf("an OU with MCP off offers %v", m)
		}
		req = e.beginAuthorize(client, oauthTestRedirect, challenge)
		wantCode(t, e.decide("alice", req, true, "read"), 403, "mcp_off")
		// Portal-wide off: the request is explained, not offered.
		e.setUnit(mcpLevelAccount, 30)
		req = e.beginAuthorize(client, oauthTestRedirect, challenge)
		if err := e.s.st.SetSetting(setMCPEnabled, "false"); err != nil {
			t.Fatal(err)
		}
		m = decodeMap(t, e.do("alice", "GET", "/api/oauth/requests/"+req, ""))
		if m["enabled"] != false {
			t.Fatalf("portal off: %v", m)
		}
		wantCode(t, e.decide("alice", req, true, "read"), 404, "")
	})
}

func TestOAuthCodeIsSingleUseAndBoundToItsRequest(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("App", oauthTestRedirect)
		other := e.registerClient("Other", oauthTestRedirect)
		verifier, challenge := pkcePair("f")
		wrongVerifier, _ := pkcePair("g")

		// A wrong verifier is refused and leaves the code alone (somebody who only saw the code cannot burn
		// it); the right one then redeems it, and only once.
		code := e.approve("alice", client, oauthTestRedirect, challenge, "read")
		wantOAuthError(t, e.exchange(client, code, wrongVerifier, oauthTestRedirect), 400, "invalid_grant")
		wantCode(t, e.exchange(client, code, verifier, oauthTestRedirect), 200, "")
		wantOAuthError(t, e.exchange(client, code, verifier, oauthTestRedirect), 400, "invalid_grant")

		// A mismatched redirect_uri, another client, a malformed verifier: refused.
		for name, f := range map[string]func(code string) *httptest.ResponseRecorder{
			"redirect": func(c string) *httptest.ResponseRecorder {
				return e.exchange(client, c, verifier, "https://client.example.com/other")
			},
			"client": func(c string) *httptest.ResponseRecorder { return e.exchange(other, c, verifier, oauthTestRedirect) },
			"short":  func(c string) *httptest.ResponseRecorder { return e.exchange(client, c, "short", oauthTestRedirect) },
			"none":   func(c string) *httptest.ResponseRecorder { return e.exchange(client, c, "", oauthTestRedirect) },
		} {
			code := e.approve("alice", client, oauthTestRedirect, challenge, "read")
			if w := f(code); w.Code != 400 {
				t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
			}
		}
		wantOAuthError(t, e.exchange(client, "nosuchcode", verifier, oauthTestRedirect), 400, "invalid_grant")
		wantOAuthError(t, e.postForm("/oauth/token", url.Values{"grant_type": {"password"}}), 400, "unsupported_grant_type")
		wantOAuthError(t, e.exchange("rpc_unknown", code, verifier, oauthTestRedirect), 401, "invalid_client")

		// Reuse of a code that worked ends what it bought.
		code = e.approve("alice", client, oauthTestRedirect, challenge, "read")
		w := e.exchange(client, code, verifier, oauthTestRedirect)
		wantCode(t, w, 200, "")
		access := decodeMap(t, w)["access_token"].(string)
		if e.rpc(access, "tools/list", map[string]any{}).Code != 200 {
			t.Fatal("the fresh token does not work")
		}
		wantOAuthError(t, e.exchange(client, code, verifier, oauthTestRedirect), 400, "invalid_grant")
		if e.rpc(access, "tools/list", map[string]any{}).Code != 401 {
			t.Fatal("a code replayed after use left the token it bought alive")
		}
	})
}

func TestOAuthCodeExpiresAfterSixtySeconds(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		now := time.Now()
		e.s.oauthClock = func() time.Time { return now }
		client := e.registerClient("App", oauthTestRedirect)
		verifier, challenge := pkcePair("h")
		code := e.approve("alice", client, oauthTestRedirect, challenge, "read")
		now = now.Add(61 * time.Second)
		wantOAuthError(t, e.exchange(client, code, verifier, oauthTestRedirect), 400, "invalid_grant")
		// A request left unanswered for ten minutes is gone too.
		req := e.beginAuthorize(client, oauthTestRedirect, challenge)
		now = now.Add(11 * time.Minute)
		wantCode(t, e.decide("alice", req, true, "read"), 410, "oauth_request_expired")
	})
}

// ---------- refresh ----------

func TestOAuthRefreshRotatesAndReuseRevokesTheChain(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		now := time.Now()
		e.s.oauthClock = func() time.Time { return now }
		client, first := e.connect("alice", "read")
		w := e.refresh(client, first.Refresh)
		wantCode(t, w, 200, "")
		m := decodeMap(t, w)
		second := oauthTokens{Access: m["access_token"].(string), Refresh: m["refresh_token"].(string)}
		if second.Access == first.Access || second.Refresh == first.Refresh {
			t.Fatal("a refresh did not rotate both tokens")
		}
		if e.rpc(first.Access, "tools/list", map[string]any{}).Code != 401 {
			t.Error("the previous access token still works after a rotation")
		}
		if e.rpc(second.Access, "tools/list", map[string]any{}).Code != 200 {
			t.Fatal("the rotated access token does not work")
		}
		// Another client cannot use this client's refresh token.
		other := e.registerClient("Other", oauthTestRedirect)
		wantOAuthError(t, e.refresh(other, second.Refresh), 400, "invalid_grant")
		// The old refresh token presented again, after the grace window, is a theft signal: the whole chain ends.
		now = now.Add(2 * oauthRefreshGrace)
		wantOAuthError(t, e.refresh(client, first.Refresh), 400, "invalid_grant")
		if e.rpc(second.Access, "tools/list", map[string]any{}).Code != 401 {
			t.Error("reuse detection left the live access token working")
		}
		wantOAuthError(t, e.refresh(client, second.Refresh), 400, "invalid_grant")
		rows := e.auditRows(AuditOAuthRefreshReuse)
		if len(rows) != 1 || rows[0].Actor != "system" {
			t.Fatalf("reuse audit rows = %v", rows)
		}
		tok := e.s.st.ListAccountTokensOf(t, "alice")[0]
		if tok.Status(time.Now()) != "revoked" {
			t.Fatalf("the grant is %s", tok.Status(time.Now()))
		}
		// Only that chain: a second grant of the same account is untouched.
		_, third := e.connect("alice", "read")
		wantOAuthError(t, e.refresh(client, first.Refresh), 400, "invalid_grant")
		if e.rpc(third.Access, "tools/list", map[string]any{}).Code != 200 {
			t.Error("reuse on one chain ended another grant")
		}
	})
}

func TestOAuthRefreshIsSlidingAndExpiresWhenIdle(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelAccount, 30)
		now := time.Now()
		e.s.oauthClock = func() time.Time { return now }
		client, tok := e.connect("alice", "read")
		day := 24 * time.Hour
		refreshExpiry := func() time.Time {
			s := scalar[string](t, e.s.st, `SELECT expires_at FROM oauth_refresh_tokens WHERE rotated_at IS NULL`)
			ts, err := time.Parse(time.RFC3339, s)
			if err != nil {
				t.Fatal(err)
			}
			return ts
		}
		if d := refreshExpiry().Sub(now); d < 30*day-time.Minute || d > 30*day+time.Minute {
			t.Fatalf("a new grant's refresh token runs %v, want 30 days", d)
		}
		// Used on day 20: the window moves to day 50.
		now = now.Add(20 * day)
		w := e.refresh(client, tok.Refresh)
		wantCode(t, w, 200, "")
		tok.Refresh = decodeMap(t, w)["refresh_token"].(string)
		if d := refreshExpiry().Sub(now); d < 30*day-time.Minute || d > 30*day+time.Minute {
			t.Fatalf("after a refresh the window is %v from now, want 30 days (sliding)", d)
		}
		// Used again on day 45, 25 days later: still inside the window.
		now = now.Add(25 * day)
		w = e.refresh(client, tok.Refresh)
		wantCode(t, w, 200, "")
		tok.Refresh = decodeMap(t, w)["refresh_token"].(string)
		// Idle for 31 days: the connection is gone and the person is asked again.
		now = now.Add(31 * day)
		wantOAuthError(t, e.refresh(client, tok.Refresh), 400, "invalid_grant")
	})
}

func TestOAuthLoweringTheOULimitAppliesToTheNextRefresh(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelAccount, 30)
		now := time.Now()
		e.s.oauthClock = func() time.Time { return now }
		client, tok := e.connect("alice", "read")
		day := 24 * time.Hour
		e.setUnit(mcpLevelAccount, 10)
		// Five days in, inside the new 10-day window: allowed, and the new window is the shorter one.
		now = now.Add(5 * day)
		w := e.refresh(client, tok.Refresh)
		wantCode(t, w, 200, "")
		next := decodeMap(t, w)["refresh_token"].(string)
		s := scalar[string](t, e.s.st, `SELECT expires_at FROM oauth_refresh_tokens WHERE rotated_at IS NULL`)
		exp, _ := time.Parse(time.RFC3339, s)
		if d := exp.Sub(now); d > 10*day+time.Minute {
			t.Fatalf("the new refresh token runs %v, want the lowered 10 days", d)
		}
		// A token last rotated more than the new limit ago is refused, though its stored expiry is later.
		e.setUnit(mcpLevelAccount, 3)
		now = now.Add(4 * day)
		wantOAuthError(t, e.refresh(client, next), 400, "invalid_grant")
	})
}

func TestOAuthLevelIsCappedByTheOUNowAndRefreshFollowsThePolicy(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setRole("alice", "operator")
		client, tok := e.connect("alice", "account")
		if len(e.toolNames(tok.Access)) <= 5 {
			t.Fatal("an account-level grant of an operator sees no run tools")
		}
		// Narrowed later: the grant acts as read.
		e.setUnit(mcpLevelRead, 30)
		if got := e.toolNames(tok.Access); len(got) != 5 {
			t.Fatalf("after narrowing the OU: %v", got)
		}
		w := e.refresh(client, tok.Refresh)
		wantCode(t, w, 200, "")
		tok.Access = decodeMap(t, w)["access_token"].(string)
		tok.Refresh = decodeMap(t, w)["refresh_token"].(string)
		if got := e.toolNames(tok.Access); len(got) != 5 {
			t.Fatalf("a refresh widened the level: %v", got)
		}
		e.setUnit(mcpLevelAccount, 30) // switching back restores up to what was granted
		if len(e.toolNames(tok.Access)) <= 5 {
			t.Fatal("restoring the OU did not restore the grant")
		}
		// OU off: the access token is refused and the refresh fails.
		e.setUnit(mcpLevelOff, 30)
		if e.rpc(tok.Access, "tools/list", map[string]any{}).Code != 403 {
			t.Fatal("an OU with MCP off still serves the grant")
		}
		wantOAuthError(t, e.refresh(client, tok.Refresh), 400, "invalid_grant")
	})
}

func TestOAuthReadGrantNeverExceedsRead(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelRead, 30)
		_, tok := e.connect("alice", "read")
		if got := e.toolNames(tok.Access); len(got) != 5 {
			t.Fatalf("read grant tools = %v", got)
		}
		if tok.Scope != "mcp:read" {
			t.Errorf("scope = %q", tok.Scope)
		}
	})
}

func TestOAuthRefreshFailsForADisabledAccount(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client, tok := e.connect("alice", "read")
		mustExec(t, e.s.st, `UPDATE users SET active=0 WHERE username='alice'`)
		wantOAuthError(t, e.refresh(client, tok.Refresh), 400, "invalid_grant")
		if e.rpc(tok.Access, "tools/list", map[string]any{}).Code != 401 {
			t.Fatal("a disabled account's access token works")
		}
	})
}

// ---------- revocation ----------

func TestOAuthRevokeEndpoint(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client, tok := e.connect("alice", "read")
		other := e.registerClient("Other", oauthTestRedirect)
		// Another client's request changes nothing, and unknown values answer the same 200.
		wantCode(t, e.postForm("/oauth/revoke", url.Values{"token": {tok.Refresh}, "client_id": {other}}), 200, "")
		wantCode(t, e.postForm("/oauth/revoke", url.Values{"token": {"rpr_unknown"}, "client_id": {client}}), 200, "")
		if e.rpc(tok.Access, "tools/list", map[string]any{}).Code != 200 {
			t.Fatal("a stranger's revocation ended the grant")
		}
		wantCode(t, e.postForm("/oauth/revoke", url.Values{"token": {tok.Refresh}, "client_id": {client}}), 200, "")
		if e.rpc(tok.Access, "tools/list", map[string]any{}).Code != 401 {
			t.Fatal("the access token survived its refresh token's revocation")
		}
		wantOAuthError(t, e.refresh(client, tok.Refresh), 400, "invalid_grant")
		if n := len(e.auditRows(AuditMCPTokenRevoke)); n != 1 {
			t.Errorf("%d revocation audit rows, want 1", n)
		}
		// An access token can be revoked the same way.
		client2, tok2 := e.connect("bob", "read")
		wantCode(t, e.postForm("/oauth/revoke", url.Values{"token": {tok2.Access}, "client_id": {client2}}), 200, "")
		wantOAuthError(t, e.refresh(client2, tok2.Refresh), 400, "invalid_grant")
	})
}

func TestOAuthGrantRevokedFromTheAccountPageLosesItsRefreshChain(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client, tok := e.connect("alice", "read")
		g := e.s.st.ListAccountTokensOf(t, "alice")[0]
		wantCode(t, e.do("alice", "DELETE", fmt.Sprintf("/api/me/mcp/tokens/%d", g.ID), ""), 200, "")
		wantOAuthError(t, e.refresh(client, tok.Refresh), 400, "invalid_grant")
		if n := len(e.auditRows(AuditOAuthRefreshReuse)); n != 0 {
			t.Errorf("a revoked chain was reported as a reuse: %d rows", n)
		}
		// An administrator sees it in the portal-wide list and can revoke another's.
		_, tok2 := e.connect("bob", "read")
		w := e.do("admin", "GET", "/api/admin/mcp/tokens?kind=oauth&active=1", "")
		wantCode(t, w, 200, "")
		items := decodeMap(t, w)["tokens"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["username"] != "bob" || items[0].(map[string]any)["kind"] != "oauth" {
			t.Fatalf("admin list = %v", items)
		}
		bob := e.s.st.ListAccountTokensOf(t, "bob")[0]
		wantCode(t, e.do("admin", "DELETE", fmt.Sprintf("/api/admin/users/bob/mcp/tokens/%d", bob.ID), ""), 200, "")
		if e.rpc(tok2.Access, "tools/list", map[string]any{}).Code != 401 {
			t.Fatal("an administrator's revocation left the grant working")
		}
	})
}

func TestOAuthGrantStaysListedActiveWhileItsRefreshTokenLives(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, _ = e.connect("alice", "read")
		g := e.s.st.ListAccountTokensOf(t, "alice")[0]
		mustExec(t, e.s.st, `UPDATE account_tokens SET expires_at=? WHERE id=?`, mcpInstant(time.Now().Add(-time.Minute)), g.ID)
		toks := decodeMap(t, e.do("alice", "GET", "/api/me/mcp/tokens", ""))["tokens"].([]any)
		if toks[0].(map[string]any)["status"] != "active" {
			t.Fatalf("an idle-but-refreshable grant is listed %v", toks[0].(map[string]any)["status"])
		}
		// Cleanup keeps it while its refresh token works, even when the access token ended long ago...
		mustExec(t, e.s.st, `UPDATE account_tokens SET expires_at=? WHERE id=?`, mcpInstant(time.Now().Add(-40*24*time.Hour)), g.ID)
		if _, err := e.s.st.PurgeEndedAccountTokens(time.Now()); err != nil {
			t.Fatal(err)
		}
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE id=?`, g.ID); n != 1 {
			t.Fatal("cleanup removed a grant whose refresh token still works")
		}
		// ...and removes it, with its refresh tokens, once that has ended too.
		mustExec(t, e.s.st, `UPDATE oauth_refresh_tokens SET expires_at=? WHERE account_token_id=?`, mcpInstant(time.Now().Add(-40*24*time.Hour)), g.ID)
		if _, err := e.s.st.PurgeEndedAccountTokens(time.Now()); err != nil {
			t.Fatal(err)
		}
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE id=?`, g.ID) + scalar[int](t, e.s.st, `SELECT COUNT(*) FROM oauth_refresh_tokens`); n != 0 {
			t.Fatalf("%d rows of an ended grant remain", n)
		}
	})
}

// ---------- switches ----------

func TestOAuthEndpointsAnswer404WhenMCPIsOff(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("App", oauthTestRedirect)
		_, challenge := pkcePair("i")
		if err := e.s.st.SetSetting(setMCPEnabled, "false"); err != nil {
			t.Fatal(err)
		}
		for _, w := range []*httptest.ResponseRecorder{
			e.get("/.well-known/oauth-protected-resource"),
			e.get("/.well-known/oauth-protected-resource/mcp"),
			e.get("/.well-known/oauth-authorization-server"),
			e.get(authorizeURL(client, oauthTestRedirect, challenge, "s", nil)),
			e.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}}),
			e.postForm("/oauth/revoke", url.Values{"token": {"x"}}),
			e.postForm("/oauth/register", url.Values{}),
		} {
			wantNotFound(t, w)
		}
	})
}

func TestOAuthRoutesAreRegisteredAsPublicOrSession(t *testing.T) {
	t.Parallel()
	s := routeTableServer(t)
	s.wireRoutes(http.NewServeMux())
	want := map[string]authClass{
		"GET /.well-known/oauth-protected-resource": authPublic, "GET /.well-known/oauth-authorization-server": authPublic,
		"POST /oauth/register": authPublic, "GET /oauth/authorize": authPublic, "POST /oauth/token": authPublic, "POST /oauth/revoke": authPublic,
		"GET /api/oauth/requests/{id}": authSession, "POST /api/oauth/requests/{id}/decision": authSession,
	}
	for _, row := range s.routeTable {
		if c, ok := want[row.pattern]; ok {
			if row.class != c {
				t.Errorf("%s is class %v, want %v", row.pattern, row.class, c)
			}
			delete(want, row.pattern)
		}
	}
	for p := range want {
		t.Errorf("%s is not registered", p)
	}
}

// The name a client shows for this portal is the operator's site title, not a fixed English label:
// the protected-resource document is public, so it is what a client can read before anyone signs in.
func TestOAuthProtectedResourceNamesTheSite(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		// The Postgres run shares one database across runs, so start from no title and leave none behind.
		reset := func() {
			if err := e.s.st.SetSetting("site_title", ""); err != nil {
				t.Fatal(err)
			}
		}
		reset()
		t.Cleanup(reset)
		name := func() any { return decodeMap(t, e.get("/.well-known/oauth-protected-resource"))["resource_name"] }
		if got := name(); got != mcpDefaultDisplayName {
			t.Fatalf("resource_name with no site title = %v, want %q", got, mcpDefaultDisplayName)
		}
		if err := e.s.st.SetSetting("site_title", "  Example Research  "); err != nil {
			t.Fatal(err)
		}
		if got := name(); got != "Example Research" {
			t.Fatalf("resource_name = %v, want the trimmed site title", got)
		}
	})
}
