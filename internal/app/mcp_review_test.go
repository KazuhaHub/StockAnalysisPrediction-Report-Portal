package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Review follow-ups to the MCP phase-1 work (ADR 0050): step-up on creation, credentials that end with
// the secret they were issued under, exact search totals, a bounded and atomic token cap, browser
// cross-origin refusal and the per-credential ceilings.

func (e *mcpEnv) tokenOf(raw string) *AccountToken {
	e.t.Helper()
	tok, err := e.s.st.AccountTokenByHash(tokenDigest(raw))
	if err != nil || tok == nil {
		e.t.Fatalf("no credential for the token: %v", err)
	}
	return tok
}

// 1. Creating a credential is a credential change, so it asks for the same re-proof as registering a
// passkey or a TOTP factor: a stolen cookie must not buy a long-lived token.
func TestMCPTokenCreationNeedsStepUp(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		body := `{"name":"laptop","level":"read","days":5}`
		w := e.do("alice", "POST", "/api/me/mcp/tokens", body)
		if w.Code != http.StatusForbidden {
			t.Fatalf("no proof: %d %s, want 403", w.Code, w.Body.String())
		}
		w = e.doWith("alice", "POST", "/api/me/mcp/tokens", body, map[string]string{stepUpHeader: "not-the-password"})
		if w.Code != http.StatusForbidden {
			t.Fatalf("wrong proof: %d %s, want 403", w.Code, w.Body.String())
		}
		if n := len(e.s.st.ListAccountTokensOf(t, "alice")); n != 0 {
			t.Fatalf("%d credentials were created without proof", n)
		}
		wantCode(t, e.create("alice", body), 200, "")
		// Reading and revoking need no proof: ending access is always allowed.
		wantCode(t, e.do("alice", "GET", "/api/me/mcp/tokens", ""), 200, "")
		id := e.s.st.ListAccountTokensOf(t, "alice")[0].ID
		wantCode(t, e.do("alice", "DELETE", fmt.Sprintf("/api/me/mcp/tokens/%d", id), ""), 200, "")
	})
}

// 3. A credential is issued under a secret: changing or resetting the password, or cutting the SSO binding,
// ends every MCP credential of the account, audited as the system with the reason. Signing out everywhere
// leaves them alone, since they are listed and revocable on their own.
func TestMCPCredentialsEndWithThePasswordOrTheSSOBinding(t *testing.T) {
	const newPassword = "Another-Correct-Horse-91"
	cases := []struct {
		name   string
		reason string
		act    func(t *testing.T, e *mcpEnv)
	}{
		{"change", "password_change", func(t *testing.T, e *mcpEnv) {
			body := fmt.Sprintf(`{"current":%q,"new":%q}`, mcpPassword("alice"), newPassword)
			wantCode(t, e.do("alice", "POST", "/api/me/password", body), 200, "")
		}},
		{"reset", "password_reset", func(t *testing.T, e *mcpEnv) {
			tok := e.s.resetToken(e.s.st.GetUser("alice"))
			body := fmt.Sprintf(`{"token":%q,"password":%q}`, tok, newPassword)
			wantCode(t, e.do("", "POST", "/api/password/reset", body), 200, "")
		}},
		{"admin set", "password_set", func(t *testing.T, e *mcpEnv) {
			wantCode(t, e.do("admin", "PUT", "/api/admin/users/alice", fmt.Sprintf(`{"password":%q}`, newPassword)), 200, "")
		}},
		{"unlink", "identity_unlinked", func(t *testing.T, e *mcpEnv) {
			if err := e.s.st.LinkIdentity(Identity{Provider: "oidc", Issuer: "https://idp.example", Subject: "alice-sub",
				Username: "alice", ProviderSlug: "corp"}); err != nil {
				t.Fatal(err)
			}
			wantCode(t, e.do("admin", "DELETE", "/api/admin/users/alice/identity", ""), 200, "")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newMCPEnv(t)
			a1, a2, b := e.mint("alice", "read", 5), e.mint("alice", "account", 5), e.mint("bob", "read", 5)
			c.act(t, e)
			for _, raw := range []string{a1, a2} {
				tok := e.tokenOf(raw)
				if tok.Status(time.Now()) != "revoked" || tok.RevokedBy != "system" {
					t.Fatalf("after %s: status %q revoked by %q, want revoked by system", c.name, tok.Status(time.Now()), tok.RevokedBy)
				}
				wantCode(t, e.rpc(raw, "tools/list", map[string]any{}), 401, "invalid_token")
			}
			if st := e.tokenOf(b).Status(time.Now()); st != "active" {
				t.Fatalf("another account's credential is %q", st)
			}
			var rows int
			for _, r := range e.auditRows(AuditMCPTokenRevoke) {
				if r.Actor == "system" && strings.Contains(r.Detail, `"holder":"alice"`) &&
					strings.Contains(r.Detail, `"by":"system"`) && strings.Contains(r.Detail, `"reason":"`+c.reason+`"`) {
					rows++
				}
			}
			if rows != 2 {
				t.Fatalf("%d audit rows for the two revoked credentials, want 2 with reason %s", rows, c.reason)
			}
		})
	}
}

func TestMCPCredentialsSurviveSigningOutEverywhere(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	raw := e.mint("alice", "read", 5)
	wantCode(t, e.do("alice", "POST", "/api/me/sessions/revoke", `{"scope":"all"}`), 200, "")
	if st := e.tokenOf(raw).Status(time.Now()); st != "active" {
		t.Fatalf("signing out everywhere changed the credential: %q", st)
	}
	if w := e.rpc(raw, "tools/list", map[string]any{}); w.Code != 200 {
		t.Fatalf("the credential stopped working: %d", w.Code)
	}
}

// 8. The live-token cap is enforced where the row is written: concurrent creations cannot overshoot it.
func TestMCPTokenCapHoldsUnderConcurrentCreation(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		const attempts = 40
		codes := make([]int, attempts)
		var wg sync.WaitGroup
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w := e.create("alice", fmt.Sprintf(`{"name":"t%d","level":"read","days":5}`, i))
				codes[i] = w.Code
			}()
		}
		wg.Wait()
		ok := 0
		for _, c := range codes {
			if c == 200 {
				ok++
			}
		}
		live, err := e.s.st.CountLiveAccountTokens("alice", time.Now(), mcpTokenNoLimit, mcpAuthBoth)
		if err != nil {
			t.Fatal(err)
		}
		if ok != mcpLiveTokensMax || live != mcpLiveTokensMax {
			t.Fatalf("%d creations succeeded and %d are live, want exactly %d", ok, live, mcpLiveTokensMax)
		}
	})
}

// 10. Internal report types are excluded in the query, so the total and the paging are exact.
func TestMCPSearchTotalAndPagingExcludeInternalTypes(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		sym := fmt.Sprintf("6%05d", time.Now().UnixNano()%100000)
		var want []int64
		for i := 0; i < 3; i++ {
			want = append(want, e.seedReport(sym, fmt.Sprintf("Visible %d %s", i, sym), "", "body"))
		}
		for i := 0; i < 4; i++ {
			e.seedReportOfType(sym, fmt.Sprintf("Plumbing %d %s", i, sym), "公司基础快照")
		}
		tok := e.mint("alice", "read", 5)
		var p1, p2 mcpSearchOut
		e.callOK(tok, "search_reports", map[string]any{"symbol": sym, "limit": 2}, &p1)
		e.callOK(tok, "search_reports", map[string]any{"symbol": sym, "limit": 2, "offset": 2}, &p2)
		if p1.Total != 3 || p2.Total != 3 {
			t.Fatalf("totals = %d / %d, want 3: internal rows are counted", p1.Total, p2.Total)
		}
		if len(p1.Items) != 2 || !p1.HasMore || len(p2.Items) != 1 || p2.HasMore {
			t.Fatalf("pages = %+v / %+v", p1, p2)
		}
		got := map[int64]bool{}
		for _, it := range append(p1.Items, p2.Items...) {
			got[it.ID] = true
		}
		for _, id := range want {
			if !got[id] {
				t.Fatalf("report %d is missing from the pages", id)
			}
		}
	})
}

// 12. A store failure is a tool error, never "no matches".
func TestMCPFindSymbolSurfacesStoreErrors(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok := e.mint("alice", "read", 5)
	mustExec(t, e.s.st, `ALTER TABLE reports RENAME TO reports_moved`)
	res := e.call(tok, "find_symbol", map[string]any{"query": "600"})
	mustExec(t, e.s.st, `ALTER TABLE reports_moved RENAME TO reports`)
	if !res.IsError {
		t.Fatalf("a failing lookup answered as a result: %s", res.text())
	}
	if strings.Contains(strings.ToLower(res.text()), "no match") {
		t.Fatalf("the failure reads as an empty result: %s", res.text())
	}
}

// 11. A browser page cannot drive the endpoint: a cross-origin browser request is refused even with a
// valid token, while a non-browser client (no Origin, no Sec-Fetch-Site) passes.
func TestMCPRefusesCrossOriginBrowserRequests(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok := e.mint("alice", "read", 5)
	send := func(h map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+tok)
		for k, v := range h {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, req)
		return w
	}
	for name, h := range map[string]map[string]string{
		"cross-site fetch metadata": {"Sec-Fetch-Site": "cross-site"},
		"foreign origin":            {"Origin": "https://evil.example"},
	} {
		if w := send(h); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s, want 403", name, w.Code, w.Body.String())
		}
	}
	for name, h := range map[string]map[string]string{
		"no browser headers": nil,
		"same origin":        {"Sec-Fetch-Site": "same-origin"},
		"direct navigation":  {"Sec-Fetch-Site": "none"},
	} {
		if w := send(h); w.Code != http.StatusOK {
			t.Errorf("%s: %d %s, want 200", name, w.Code, w.Body.String())
		}
	}
}

// 13. last_used is written at most once a minute per credential whatever the source address does; the
// latest address is remembered and lands in the next write.
func TestMCPLastUsedIsThrottledOnTimeOnly(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	raw := e.mint("alice", "read", 5)
	t0 := time.Now().Truncate(time.Second)
	tok := e.tokenOf(raw)
	e.s.mcpTouch(tok, t0, "192.0.2.1")
	e.s.mcpTouch(tok, t0.Add(10*time.Second), "192.0.2.2")
	e.s.mcpTouch(tok, t0.Add(20*time.Second), "192.0.2.3")
	got := e.s.st.ListAccountTokensOf(t, "alice")[0]
	if got.LastUsedAt != mcpInstant(t0) || got.LastUsedIP != "192.0.2.1" {
		t.Fatalf("after three calls in one minute: %q from %q, want the first write only", got.LastUsedAt, got.LastUsedIP)
	}
	e.s.mcpTouch(tok, t0.Add(61*time.Second), "192.0.2.4")
	got = e.s.st.ListAccountTokensOf(t, "alice")[0]
	if got.LastUsedAt != mcpInstant(t0.Add(61*time.Second)) || got.LastUsedIP != "192.0.2.4" {
		t.Fatalf("after the minute: %q from %q", got.LastUsedAt, got.LastUsedIP)
	}
}

// The latest address inside the window is the one the next write records.
func TestMCPLastUsedRecordsTheLatestAddressOfTheWindow(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	raw := e.mint("alice", "read", 5)
	t0 := time.Now().Truncate(time.Second)
	tok := e.tokenOf(raw)
	e.s.mcpTouch(tok, t0, "192.0.2.1")
	e.s.mcpTouch(tok, t0.Add(30*time.Second), "192.0.2.9")
	e.s.mcpTouch(tok, t0.Add(70*time.Second), "192.0.2.9")
	if got := e.s.st.ListAccountTokensOf(t, "alice")[0]; got.LastUsedIP != "192.0.2.9" {
		t.Fatalf("last used from %q", got.LastUsedIP)
	}
}

// 13. Each credential has its own ceiling, so one runaway client cannot spend a shared source budget and
// one source cannot hide a runaway credential.
func TestMCPPerCredentialRateLimit(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	e.s.mcpRatePerMin = 3
	a, b := e.mint("alice", "read", 5), e.mint("alice", "read", 5)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	for i := 0; i < 3; i++ {
		if w := e.postFrom(a, body, fmt.Sprintf("192.0.2.%d:4000", 10+i)); w.Code != 200 {
			t.Fatalf("call %d: %d", i, w.Code)
		}
	}
	w := e.postFrom(a, body, "192.0.2.99:4000") // a new source address does not reset the credential's budget
	wantCode(t, w, 429, "rate_limited")
	if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After on the 429")
	}
	if w := e.postFrom(b, body, "192.0.2.10:4000"); w.Code != 200 {
		t.Fatalf("another credential of the same account was limited: %d", w.Code)
	}
}
