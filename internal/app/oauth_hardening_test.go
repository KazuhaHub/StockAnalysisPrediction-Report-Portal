package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Review hardening of the OAuth phase (ADR 0050): open-redirect, registration and request flooding, the
// refresh race, the proxy-aware issuer, the live-credential rule, retention and the recent-sign-in proof.

// doAged is do with a session that was signed in an hour ago: the request is built (which starts a session)
// and that session is then aged before the request is served.
func (e *mcpEnv) doAged(user, method, path, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := sessionForPath(e.t, e.s, user, "", path)
	req.Method = method
	mustExec(e.t, e.s.st, `UPDATE user_sessions SET created_at=created_at-3600 WHERE username=?`, user)
	if body != "" {
		req.Body = io.NopCloser(strings.NewReader(body))
		req.ContentLength = int64(len(body))
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

// directClient stores a client without going through the per-source registration limit.
func (e *mcpEnv) directClient(name string) string {
	e.t.Helper()
	id, err := randomOAuthString(oauthClientPrefix, 18)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.s.st.CreateOAuthClient(OAuthClient{ID: id, Name: name, RedirectURIs: []string{oauthTestRedirect}, CreatedAt: mcpInstant(time.Now())}); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *mcpEnv) registerFrom(addr, name, redirect string) *httptest.ResponseRecorder {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"client_name": name, "redirect_uris": []string{redirect}})
	req := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(string(body)))
	req.RemoteAddr = addr
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

func (e *mcpEnv) authorizeFrom(addr, client, challenge string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodGet, authorizeURL(client, oauthTestRedirect, challenge, "s", nil), nil)
	req.RemoteAddr = addr
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

func requestIDOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	loc, _ := url.Parse(w.Header().Get("Location"))
	if loc == nil || loc.Query().Get("request") == "" {
		t.Fatalf("no request id in %d %q", w.Code, w.Header().Get("Location"))
	}
	return loc.Query().Get("request")
}

func (e *mcpEnv) pendingRequests() int {
	e.s.oauth.mu.Lock()
	defer e.s.oauth.mu.Unlock()
	return len(e.s.oauth.requests)
}

// ---------- 1. nothing redirects to the client before a person has chosen ----------

func TestOAuthUnauthenticatedAuthorizeNeverRedirectsToAForeignHost(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("App", oauthTestRedirect)
		_, challenge := pkcePair("e")
		for name, u := range map[string]string{
			"bad response_type": authorizeURL(client, oauthTestRedirect, challenge, "s", url.Values{"response_type": {"token"}}),
			"no pkce":           authorizeURL(client, oauthTestRedirect, "", "s", nil),
			"plain pkce":        authorizeURL(client, oauthTestRedirect, challenge, "s", url.Values{"code_challenge_method": {"plain"}}),
			"bad resource":      authorizeURL(client, oauthTestRedirect, challenge, "s", url.Values{"resource": {"https://evil.example.com/mcp"}}),
			"unknown client":    authorizeURL("rpc_nope", oauthTestRedirect, challenge, "s", nil),
			"foreign redirect":  authorizeURL(client, "https://evil.example.com/cb", challenge, "s", nil),
		} {
			w := e.get(u)
			loc, err := url.Parse(w.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			if loc.Host != "" || loc.Scheme != "" || loc.Path != "/oauth/consent" {
				t.Errorf("%s: %d redirects to %q, want a path on this portal", name, w.Code, w.Header().Get("Location"))
			}
		}
	})
}

// ---------- 2. private-use schemes ----------

func TestOAuthRedirectSchemeRules(t *testing.T) {
	t.Parallel()
	// Dotted private-use schemes are preferred but a bare one is allowed: the consent page names it and a
	// redirect to it only ever follows a signed-in person's explicit Allow or Deny.
	for _, u := range []string{"com.example.app:/cb", "com.example.app://cb", "io.github.x.y:/oauth", "workbuddy://callback",
		"cursor://anysphere.cursor-retrieval/oauth/callback", "WorkBuddy://callback", "cherrystudio://mcp/oauth/callback",
		"https://claude.ai/api/mcp/auth_callback", "http://127.0.0.1:12346/oauth/callback", "http://localhost:8080/callback", "http://[::1]:9/cb"} {
		if _, ok := oauthRedirectKind(u); !ok {
			t.Errorf("%s was refused", u)
		}
	}
	if k, _ := oauthRedirectKind("workbuddy://callback"); k != "app" {
		t.Errorf("a bare custom scheme is %q, want app", k)
	}
	for _, u := range []string{"javascript:alert(1)", "data:text/html,x", "file:///x", "vbscript:x", "ms-word:x", "ms-settings:x", "ms-msdt:x",
		"ms-appx-web.x://a", "search-ms:query=x", "search-ms.x://a", "jnlp:x", "itms-services://?action=download", "about:blank",
		"blob:x", "filesystem:x", "view-source:x", "intent://x", "shell:startup", "cmd://c", "powershell://x", "mshta:x", "res://x",
		"smb://host/share", "ftp://x.example.com/cb", "ldap://x", "chrome://x", "chrome-extension://x/cb", "moz-extension://x/cb",
		"steam://run/1", "tel:+1", "sms:+1", "mailto:a@b.example", "JavaScript:alert(1)", "SHELL:x", "cmd.exe://x"} {
		if k, ok := oauthRedirectKind(u); ok {
			t.Errorf("%s was accepted as %q", u, k)
		}
	}
}

// ---------- 3. registration flooding ----------

func TestOAuthRegistrationRateLimitKeysIPv6ByPrefix(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		// Twenty registrations from twenty addresses of one /64 are one source.
		for i := 0; i < oauthRegisterPerHour; i++ {
			w := e.registerFrom(fmt.Sprintf("[2001:db8:1:2::%x]:4000", i+1), "A", oauthTestRedirect)
			if w.Code != http.StatusCreated {
				t.Fatalf("registration %d: %d", i, w.Code)
			}
		}
		if w := e.registerFrom("[2001:db8:1:2:ffff::9]:4000", "A", oauthTestRedirect); w.Code != http.StatusTooManyRequests {
			t.Errorf("another address of the same /64 got %d, want 429", w.Code)
		}
		// Another /64 is another source; an IPv4 address is keyed whole.
		if w := e.registerFrom("[2001:db8:1:3::1]:4000", "A", oauthTestRedirect); w.Code != http.StatusCreated {
			t.Errorf("another /64 was limited: %d", w.Code)
		}
		for i := 0; i < oauthRegisterPerHour; i++ {
			if w := e.registerFrom(fmt.Sprintf("203.0.113.%d:4000", i+1), "A", oauthTestRedirect); w.Code != http.StatusCreated {
				t.Fatalf("distinct IPv4 address %d limited: %d", i, w.Code)
			}
		}
	})
}

func TestOAuthClientCapEvictsTheOldestNeverUsedClients(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.s.oauthClientsCap = 3
		used, _ := e.connect("alice", "read") // registers and uses one client
		oldest := e.registerClient("B", oauthTestRedirect)
		newer := e.registerClient("C", oauthTestRedirect)
		old := time.Now().Add(-3 * time.Hour)
		mustExec(t, e.s.st, `UPDATE oauth_clients SET created_at=? WHERE id=?`, mcpInstant(old.Add(-time.Hour)), used)
		mustExec(t, e.s.st, `UPDATE oauth_clients SET created_at=? WHERE id=?`, mcpInstant(old), oldest)
		mustExec(t, e.s.st, `UPDATE oauth_clients SET created_at=? WHERE id=?`, mcpInstant(old.Add(time.Hour)), newer)
		w := e.registerFrom("198.51.100.1:1", "D", oauthTestRedirect)
		if w.Code != http.StatusCreated {
			t.Fatalf("a full table refused a registration instead of evicting: %d %s", w.Code, w.Body.String())
		}
		has := func(id string) bool {
			return scalar[int](t, e.s.st, `SELECT COUNT(*) FROM oauth_clients WHERE id=?`, id) == 1
		}
		if has(oldest) {
			t.Error("the oldest never-used client was kept")
		}
		if !has(used) || !has(newer) {
			t.Error("a used client or a newer one was evicted")
		}
		// With nothing left to evict (every client is used or newer) the table stays bounded.
		mustExec(t, e.s.st, `UPDATE oauth_clients SET last_used_at=?`, mcpInstant(time.Now()))
		if w := e.registerFrom("198.51.100.2:1", "E", oauthTestRedirect); w.Code != http.StatusServiceUnavailable {
			t.Errorf("a table of used clients accepted one more: %d", w.Code)
		}
	})
}

func TestOAuthUnusedClientsArePurgedAfterADay(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		stale := e.registerClient("Stale", oauthTestRedirect)
		fresh := e.registerClient("Fresh", oauthTestRedirect)
		mustExec(t, e.s.st, `UPDATE oauth_clients SET created_at=? WHERE id=?`, mcpInstant(time.Now().Add(-25*time.Hour)), stale)
		mustExec(t, e.s.st, `UPDATE oauth_clients SET created_at=? WHERE id=?`, mcpInstant(time.Now().Add(-23*time.Hour)), fresh)
		if _, err := e.s.st.PurgeEndedAccountTokens(time.Now()); err != nil {
			t.Fatal(err)
		}
		has := func(id string) bool {
			return scalar[int](t, e.s.st, `SELECT COUNT(*) FROM oauth_clients WHERE id=?`, id) == 1
		}
		if has(stale) || !has(fresh) {
			t.Errorf("stale kept=%v fresh kept=%v, want only the fresh one", has(stale), has(fresh))
		}
	})
}

// ---------- 4. pending requests are bounded per client and per source ----------

func TestOAuthPendingRequestsAreCappedPerClientAndPerSource(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, challenge := pkcePair("f")
		// One client, one source: capped per client, newest kept.
		c := e.registerClient("One", oauthTestRedirect)
		var last string
		for i := 0; i < oauthRequestsPerClient+5; i++ {
			last = requestIDOf(t, e.authorizeFrom("192.0.2.1:1", c, challenge))
		}
		if n := e.pendingRequests(); n > oauthRequestsPerClient {
			t.Errorf("%d pending requests for one client, cap is %d", n, oauthRequestsPerClient)
		}
		if e.s.oauth.peekRequest(last, time.Now()) == nil {
			t.Error("the newest request was dropped instead of the oldest")
		}
		// One source, many clients: capped per source, so it cannot fill the table; another source is untouched.
		e.s.oauth.requests = map[string]*oauthRequest{}
		var ids []string
		for i := 0; i < 4; i++ {
			ci := e.registerFrom(fmt.Sprintf("198.51.100.%d:1", 10+i), "M", oauthTestRedirect)
			id, _ := decodeMap(t, ci)["client_id"].(string)
			ids = append(ids, id)
		}
		other := requestIDOf(t, e.authorizeFrom("[2001:db8:9:9::1]:1", ids[0], challenge))
		for i := 0; i < oauthRequestsPerSource+10; i++ {
			e.authorizeFrom(fmt.Sprintf("[2001:db8:7:7::%x]:1", i+1), ids[i%len(ids)], challenge)
		}
		e.s.oauth.mu.Lock()
		perSource := 0
		for _, r := range e.s.oauth.requests {
			if r.source == "2001:db8:7:7::/64" {
				perSource++
			}
		}
		e.s.oauth.mu.Unlock()
		if perSource > oauthRequestsPerSource {
			t.Errorf("%d pending requests from one /64, cap is %d", perSource, oauthRequestsPerSource)
		}
		if e.s.oauth.peekRequest(other, time.Now()) == nil {
			t.Error("a flood from one source evicted another source's request")
		}
	})
}

func TestOAuthPendingRequestsDropTheOldestWhenTheTableIsFull(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.s.oauth.max = 4
		_, challenge := pkcePair("g")
		var ids []string
		for i := 0; i < 7; i++ {
			c := e.registerFrom(fmt.Sprintf("198.51.100.%d:1", 20+i), "M", oauthTestRedirect)
			id, _ := decodeMap(t, c)["client_id"].(string)
			w := e.authorizeFrom(fmt.Sprintf("192.0.2.%d:1", 20+i), id, challenge)
			ids = append(ids, requestIDOf(t, w))
		}
		if n := e.pendingRequests(); n != 4 {
			t.Errorf("%d pending requests, want the table held at 4", n)
		}
		if e.s.oauth.peekRequest(ids[0], time.Now()) != nil || e.s.oauth.peekRequest(ids[6], time.Now()) == nil {
			t.Error("the oldest was kept or the newest was dropped")
		}
	})
}

// ---------- 5. the refresh race ----------

func TestOAuthRefreshRotatedWithinTheGraceWindowIsRefusedWithoutEndingTheGrant(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		now := time.Now()
		e.s.oauthClock = func() time.Time { return now }
		client, first := e.connect("alice", "read")
		w := e.refresh(client, first.Refresh)
		wantCode(t, w, 200, "")
		second := decodeMap(t, w)["refresh_token"].(string)
		// A second request carrying the same token, a moment later (a retry after a lost response, or two
		// processes refreshing at once), is refused but is not theft.
		now = now.Add(30 * time.Second)
		wantOAuthError(t, e.refresh(client, first.Refresh), 400, "invalid_grant")
		if n := len(e.auditRows(AuditOAuthRefreshReuse)); n != 0 {
			t.Fatalf("a retry inside the grace window wrote %d reuse rows", n)
		}
		w = e.refresh(client, second)
		wantCode(t, w, 200, "")
		third := decodeMap(t, w)["refresh_token"].(string)
		// The same token after the grace window is reuse: the chain ends.
		now = now.Add(oauthRefreshGrace + time.Second)
		wantOAuthError(t, e.refresh(client, first.Refresh), 400, "invalid_grant")
		if n := len(e.auditRows(AuditOAuthRefreshReuse)); n != 1 {
			t.Fatalf("reuse after the grace window wrote %d rows, want 1", n)
		}
		wantOAuthError(t, e.refresh(client, third), 400, "invalid_grant")
	})
}

// ---------- 6. public URL and proxies ----------

func TestOAuthResourceIsComparedByHostAndPathNotScheme(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("App", oauthTestRedirect)
		_, challenge := pkcePair("h")
		if err := e.s.st.SetSetting("public_url", "https://portal.example.com"); err != nil {
			t.Fatal(err)
		}
		for _, res := range []string{"https://portal.example.com/mcp", "http://portal.example.com/mcp", "https://PORTAL.example.com/mcp/"} {
			w := e.get(authorizeURL(client, oauthTestRedirect, challenge, "s", url.Values{"resource": {res}}))
			if !strings.HasPrefix(w.Header().Get("Location"), "/oauth/consent?request=") {
				t.Errorf("resource %q was refused: %q", res, w.Header().Get("Location"))
			}
		}
		for _, res := range []string{"https://other.example.com/mcp", "https://portal.example.com/other", "https://portal.example.com:8443/mcp"} {
			w := e.get(authorizeURL(client, oauthTestRedirect, challenge, "s", url.Values{"resource": {res}}))
			if !strings.HasPrefix(w.Header().Get("Location"), "/oauth/consent?error=") {
				t.Errorf("resource %q was accepted", res)
			}
		}
		// The token endpoint compares the same way.
		verifier, ch := pkcePair("i")
		code := e.approve("alice", client, oauthTestRedirect, ch, "read")
		w := e.postForm("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code},
			"code_verifier": {verifier}, "redirect_uri": {oauthTestRedirect}, "resource": {"http://portal.example.com/mcp"}})
		wantCode(t, w, 200, "")
	})
}

func TestMCPSettingsWarnWhenTheIssuerIsPlainHTTP(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		for _, c := range []struct {
			public string
			warn   bool
		}{
			{"", true}, // a request to an unknown host over http: the issuer would be http://example.com
			{"https://portal.example.com", false},
			{"http://portal.example.com", true},
			{"http://localhost:8790", false},
			{"http://127.0.0.1:8790", false},
		} {
			if c.public == "" {
				if err := e.s.st.DeleteSetting("public_url"); err != nil {
					t.Fatal(err)
				}
			} else if err := e.s.st.SetSetting("public_url", c.public); err != nil {
				t.Fatal(err)
			}
			m := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/settings", ""))
			if got, _ := m["issuer_insecure"].(bool); got != c.warn {
				t.Errorf("public_url %q: issuer_insecure=%v, want %v (%v)", c.public, got, c.warn, m)
			}
			if m["issuer"] == nil || m["issuer"] == "" {
				t.Errorf("public_url %q: the settings do not name the issuer", c.public)
			}
		}
	})
}

// ---------- 7. the live-credential rule ----------

func TestOAuthGrantLivenessFollowsItsRefreshToken(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, _ = e.connect("alice", "read")
		g := e.s.st.ListAccountTokensOf(t, "alice")[0]
		now := time.Now()
		// The access token ended an hour ago but the refresh token lives: still counted and still listed active.
		mustExec(t, e.s.st, `UPDATE account_tokens SET expires_at=? WHERE id=?`, mcpInstant(now.Add(-time.Hour)), g.ID)
		if n, err := e.s.st.CountLiveAccountTokens("alice", now, 0, mcpAuthBoth); err != nil || n != 1 {
			t.Fatalf("live count with a living refresh token = %d, %v, want 1", n, err)
		}
		rows, total, err := e.s.st.ListAllAccountTokens(AccountTokenFilter{ActiveOnly: true, Now: now, Limit: 50})
		if err != nil || total != 1 || len(rows) != 1 {
			t.Fatalf("the active-only list = %d rows (%v), want the grant", total, err)
		}
		// The refresh token ended while the access token still has minutes: no longer live.
		mustExec(t, e.s.st, `UPDATE account_tokens SET expires_at=? WHERE id=?`, mcpInstant(now.Add(30*time.Minute)), g.ID)
		mustExec(t, e.s.st, `UPDATE oauth_refresh_tokens SET expires_at=? WHERE account_token_id=?`, mcpInstant(now.Add(-time.Minute)), g.ID)
		if n, _ := e.s.st.CountLiveAccountTokens("alice", now, 0, mcpAuthBoth); n != 0 {
			t.Errorf("a grant with an ended refresh token still counts: %d", n)
		}
		if _, total, _ := e.s.st.ListAllAccountTokens(AccountTokenFilter{ActiveOnly: true, Now: now, Limit: 50}); total != 0 {
			t.Errorf("the active-only list still shows a grant whose refresh token ended")
		}
		toks := decodeMap(t, e.do("alice", "GET", "/api/me/mcp/tokens", ""))["tokens"].([]any)
		if toks[0].(map[string]any)["status"] == "active" {
			t.Errorf("the account page lists a grant with an ended refresh token as active")
		}
	})
}

func TestOAuthGrantsCountTowardTheCapOnlyWhileTheirRefreshTokenLives(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		for i := 0; i < mcpLiveTokensMax; i++ {
			c := e.directClient(fmt.Sprintf("App %d", i))
			verifier, ch := pkcePair("j")
			code := e.approve("alice", c, oauthTestRedirect, ch, "read")
			wantCode(t, e.exchange(c, code, verifier, oauthTestRedirect), 200, "")
		}
		c := e.directClient("One too many")
		verifier, ch := pkcePair("k")
		code := e.approve("alice", c, oauthTestRedirect, ch, "read")
		wantOAuthError(t, e.exchange(c, code, verifier, oauthTestRedirect), 400, "invalid_grant")
		// Grants whose refresh tokens ended make room, even when their access tokens have not run out.
		mustExec(t, e.s.st, `UPDATE oauth_refresh_tokens SET expires_at=?`, mcpInstant(time.Now().Add(-time.Minute)))
		code = e.approve("alice", c, oauthTestRedirect, ch, "read")
		wantCode(t, e.exchange(c, code, verifier, oauthTestRedirect), 200, "")
	})
}

// ---------- 8. rotated refresh rows ----------

func TestOAuthRotatedRefreshRowsAreRemovedAfterTheGraceWindowAndADay(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		now := time.Now()
		e.s.oauthClock = func() time.Time { return now }
		e.setUnit(mcpLevelAccount, 365) // the rows' own expiry is a year away: only the retention rule can remove them
		client, tok := e.connect("alice", "read")
		w := e.refresh(client, tok.Refresh)
		wantCode(t, w, 200, "")
		rotated := func() int {
			return scalar[int](t, e.s.st, `SELECT COUNT(*) FROM oauth_refresh_tokens WHERE rotated_at IS NOT NULL`)
		}
		live := func() int {
			return scalar[int](t, e.s.st, `SELECT COUNT(*) FROM oauth_refresh_tokens WHERE rotated_at IS NULL`)
		}
		if _, err := e.s.st.PurgeEndedAccountTokens(now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if rotated() != 1 {
			t.Fatal("a rotated row was removed within the day: reuse detection needs it")
		}
		if _, err := e.s.st.PurgeEndedAccountTokens(now.Add(oauthRefreshGrace + 25*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if rotated() != 0 {
			t.Error("a rotated row outlived the grace window plus a day")
		}
		if live() != 1 {
			t.Error("the live refresh token was removed")
		}
	})
}

// ---------- 9. a sign-in a moment ago is the proof ----------

func TestOAuthConsentAcceptsARecentSignInAsTheStepUp(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("App", oauthTestRedirect)
		_, challenge := pkcePair("l")
		body := `{"allow":true,"level":"read"}`
		// Just signed in: no proof header needed, and the page is told so.
		req := e.beginAuthorize(client, oauthTestRedirect, challenge)
		info := decodeMap(t, e.do("alice", "GET", "/api/oauth/requests/"+req, ""))
		if info["recent_signin"] != true {
			t.Errorf("the consent info does not say the sign-in is recent: %v", info)
		}
		wantCode(t, e.do("alice", "POST", "/api/oauth/requests/"+req+"/decision", body), 200, "")
		// A session older than five minutes asks for the step-up again.
		req = e.beginAuthorize(client, oauthTestRedirect, challenge)
		info = decodeMap(t, e.doAged("alice", "GET", "/api/oauth/requests/"+req, ""))
		if info["recent_signin"] != false {
			t.Errorf("an old sign-in is called recent: %v", info)
		}
		wantCode(t, e.doAged("alice", "POST", "/api/oauth/requests/"+req+"/decision", body), 403, "")
		wantCode(t, e.decide("alice", req, true, "read"), 200, "")
		// Anonymous and another account's session never count.
		req = e.beginAuthorize(client, oauthTestRedirect, challenge)
		wantCode(t, e.do("", "POST", "/api/oauth/requests/"+req+"/decision", body), 401, "")
	})
}

// ---------- nits ----------

func TestOAuthTokenRequestMayOmitRedirectURIWhenAuthorizeDid(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("App", oauthTestRedirect)
		verifier, challenge := pkcePair("m")
		// Authorize without redirect_uri (the client has exactly one registered).
		u := authorizeURL(client, "", challenge, "st-1", nil)
		u = strings.Replace(u, "redirect_uri=&", "", 1)
		w := e.get(u)
		req := requestIDOf(t, w)
		d := e.decide("alice", req, true, "read")
		wantCode(t, d, 200, "")
		back, _ := url.Parse(decodeMap(t, d)["redirect"].(string))
		code := back.Query().Get("code")
		tw := e.postForm("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code}, "code_verifier": {verifier}})
		wantCode(t, tw, 200, "")
		// When it was given at authorize it is still required, and must match.
		code = e.approve("alice", client, oauthTestRedirect, challenge, "read")
		wantOAuthError(t, e.postForm("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code}, "code_verifier": {verifier}}), 400, "invalid_grant")
	})
}

func TestCleanOAuthNameStripsFormatCharacters(t *testing.T) {
	t.Parallel()
	got := cleanOAuthName("Cla\u202Eude\u200B Desk\u2066top\u00AD\uFEFF")
	if got != "Claude Desktop" {
		t.Errorf("name = %q, want bidi controls, zero-width and other format characters removed", got)
	}
}

// ---------- the no-limit policy and the personal-token clamp (merged from the onboarding change) ----------

func TestOAuthGrantInANoLimitUnitNeverExpiresWhenIdle(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelAccount, mcpTokenNoLimit)
		now := time.Now()
		e.s.oauthClock = func() time.Time { return now }
		client, tok := e.connect("alice", "read")
		if got := scalar[string](t, e.s.st, `SELECT expires_at FROM oauth_refresh_tokens WHERE rotated_at IS NULL`); !isNeverExpires(got) {
			t.Fatalf("a no-limit grant's refresh token ends at %q, want the permanent sentinel", got)
		}
		day := 24 * time.Hour
		for i := 0; i < 3; i++ {
			now = now.Add(400 * day) // idle for more than a year each time
			w := e.refresh(client, tok.Refresh)
			wantCode(t, w, 200, "")
			tok.Refresh = decodeMap(t, w)["refresh_token"].(string)
			if got := scalar[string](t, e.s.st, `SELECT expires_at FROM oauth_refresh_tokens WHERE rotated_at IS NULL`); !isNeverExpires(got) {
				t.Fatalf("after a refresh the window is %q, want the permanent sentinel", got)
			}
		}
		g := e.s.st.ListAccountTokensOf(t, "alice")[0]
		if n, err := e.s.st.CountLiveAccountTokens("alice", now, mcpTokenNoLimit, mcpAuthBoth); err != nil || n != 1 {
			t.Errorf("a no-limit grant counts as %d live (%v), want 1", n, err)
		}
		listed := []AccountToken{g}
		e.s.st.withGrantExpiry(listed)
		if !isNeverExpires(listed[0].ExpiresAt) {
			t.Errorf("the list shows the grant ending at %q, want never", listed[0].ExpiresAt)
		}
		_, challenge := pkcePair("n")
		req := e.beginAuthorize(client, oauthTestRedirect, challenge)
		if info := decodeMap(t, e.do("alice", "GET", "/api/oauth/requests/"+req, "")); info["lifetime_days"] != float64(mcpTokenNoLimit) {
			t.Errorf("lifetime_days = %v, want 0 for no limit", info["lifetime_days"])
		}
	})
}

func TestOAuthGrantIsNotCutOffByThePersonalTokenLifetimeClamp(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelAccount, 10)
		now := time.Now()
		e.s.oauthClock = func() time.Time { return now }
		client, tok := e.connect("alice", "read")
		day := 24 * time.Hour
		// Used every five days for 30 days: three times the unit's 10-day limit since consent.
		for i := 0; i < 6; i++ {
			now = now.Add(5 * day)
			w := e.refresh(client, tok.Refresh)
			wantCode(t, w, 200, "")
			tok.Refresh = decodeMap(t, w)["refresh_token"].(string)
		}
		g := e.s.st.ListAccountTokensOf(t, "alice")[0]
		if got := g.EffectiveExpiry(10); got != g.ExpiresAt {
			t.Errorf("a grant's effective expiry is %q, want its own %q: only personal tokens are clamped", got, g.ExpiresAt)
		}
		if n, err := e.s.st.CountLiveAccountTokens("alice", now, 10, mcpAuthBoth); err != nil || n != 1 {
			t.Errorf("a grant refreshed for 30 days counts as %d live (%v), want 1", n, err)
		}
		rows, total, err := e.s.st.ListAllAccountTokens(AccountTokenFilter{ActiveOnly: true, Now: now, Limit: 50})
		if err != nil || total != 1 || len(rows) != 1 {
			t.Errorf("the active-only list drops a grant in use: %d rows (%v)", total, err)
		}
		// Another stretch past the 10-day window without use ends it.
		now = now.Add(11 * day)
		wantOAuthError(t, e.refresh(client, tok.Refresh), 400, "invalid_grant")
	})
}
