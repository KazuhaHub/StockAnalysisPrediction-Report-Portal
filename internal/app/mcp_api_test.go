package app

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The MCP management surface (ADR 0050): the account's own credentials, the administrator's view of them,
// the OU policy and the portal-wide switch.

func (e *mcpEnv) auditRows(action string) []AuditEntry {
	rows, _ := e.s.st.ListAudit(AuditFilter{Action: action, Limit: 1000})
	return rows
}

func TestMCPTokenCreationFollowsTheOUPolicy(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		// With the unit off, nobody can create a token.
		e.setUnit(mcpLevelOff, 30)
		wantCode(t, e.create("alice", `{"name":"x","level":"read","days":5}`), 403, "mcp_off")
		// Inheriting the root (off) is the same refusal.
		e.setUnit(nil, nil)
		wantCode(t, e.create("alice", `{"name":"x","level":"read","days":5}`), 403, "mcp_off")

		// A unit at `read` lets its members create read tokens, not account ones.
		e.setUnit(mcpLevelRead, 30)
		w := e.create("alice", `{"name":"laptop","level":"read","days":5}`)
		wantCode(t, w, 200, "")
		wantCode(t, e.create("alice", `{"name":"x","level":"account","days":5}`), 403, "mcp_level_over_policy")
		wantCode(t, e.create("alice", `{"name":"x","level":"admin","days":5}`), 400, "mcp_level_value")

		// At `account` both are allowed.
		e.setUnit(mcpLevelAccount, 30)
		wantCode(t, e.create("alice", `{"name":"y","level":"account","days":5}`), 200, "")
	})
}

func TestMCPTokenLifetimeAboveTheOUMaximumIsRefused(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelRead, 30)
		w := e.create("alice", `{"name":"x","level":"read","days":31}`)
		wantCode(t, w, 400, "mcp_days_over_policy")
		if got := decodeMap(t, w)["max_days"]; got != float64(30) {
			t.Errorf("max_days = %v, want the OU's 30", got)
		}
		wantCode(t, e.create("alice", `{"name":"x","level":"read","days":0}`), 400, "mcp_days_range")
		wantCode(t, e.create("alice", `{"name":"x","level":"read","days":366}`), 400, "mcp_days_range")
		ok := e.create("alice", `{"name":"x","level":"read","days":30}`)
		wantCode(t, ok, 200, "")
		item := decodeMap(t, ok)["item"].(map[string]any)
		exp, err := time.Parse(time.RFC3339, item["expires_at"].(string))
		if err != nil || time.Until(exp) > 30*24*time.Hour+time.Minute || time.Until(exp) < 29*24*time.Hour {
			t.Errorf("expires_at = %v (%v), want about 30 days ahead", item["expires_at"], err)
		}
		// An unnamed lifetime is the shorter of 30 days and the OU's maximum.
		e.setUnit(mcpLevelRead, 7)
		d := decodeMap(t, e.create("alice", `{"name":"d","level":"read"}`))["item"].(map[string]any)
		exp, _ = time.Parse(time.RFC3339, d["expires_at"].(string))
		if time.Until(exp) > 7*24*time.Hour+time.Minute {
			t.Errorf("default lifetime %v exceeds the OU's 7 days", d["expires_at"])
		}
	})
}

func TestMCPTokenValueIsShownOnceAndStoredOnlyAsAHash(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		w := e.create("alice", `{"name":"laptop","level":"read","days":5}`)
		wantCode(t, w, 200, "")
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q on a response carrying a credential", w.Header().Get("Cache-Control"))
		}
		raw := decodeMap(t, w)["token"].(string)
		if !strings.HasPrefix(raw, "rpm_") || len(raw) != 4+43 || strings.ContainsAny(raw, "+/=") {
			t.Fatalf("token %q is not rpm_ plus 32 bytes of base64url", raw)
		}
		// The list never shows it again: only the prefix.
		list := e.do("alice", "GET", "/api/me/mcp/tokens", "")
		wantCode(t, list, 200, "")
		for _, banned := range []string{raw, tokenDigest(raw), "token_hash"} {
			if strings.Contains(list.Body.String(), banned) {
				t.Fatalf("the list leaks %q: %s", banned, list.Body.String())
			}
		}
		toks := decodeMap(t, list)["tokens"].([]any)
		if len(toks) != 1 || toks[0].(map[string]any)["prefix"] != raw[:8] || toks[0].(map[string]any)["status"] != "active" {
			t.Fatalf("list = %v", toks)
		}
		// The database holds the hash and no column holds the value.
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE token_hash=?`, tokenDigest(raw)); n != 1 {
			t.Fatalf("hash rows = %d", n)
		}
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE token_hash=? OR token_prefix=? OR name=?`, raw, raw, raw); n != 0 {
			t.Fatalf("the raw token is stored in %d columns", n)
		}
		// The audit row names the credential and never carries the value.
		rows := e.auditRows(AuditMCPTokenCreate)
		var found bool
		for _, r := range rows {
			if r.Actor == "alice" && r.TargetType == "mcp_token" {
				found = true
				if strings.Contains(r.Detail, raw) || strings.Contains(r.Detail, tokenDigest(raw)) {
					t.Fatalf("audit detail carries the credential: %s", r.Detail)
				}
			}
		}
		if !found {
			t.Fatal("creating a credential was not audited")
		}
	})
}

func TestMCPTokenNameAndCap(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	for _, body := range []string{`{"name":"","level":"read","days":5}`, `{"name":"   ","level":"read","days":5}`,
		`{"name":"` + strings.Repeat("a", 81) + `","level":"read","days":5}`, `not json`} {
		if w := e.create("alice", body); w.Code != 400 {
			t.Errorf("%q: %d, want 400", body, w.Code)
		}
	}
	for i := 0; i < mcpLiveTokensMax; i++ {
		wantCode(t, e.create("alice", fmt.Sprintf(`{"name":"t%d","level":"read","days":5}`, i)), 200, "")
	}
	wantCode(t, e.create("alice", `{"name":"one too many","level":"read","days":5}`), 409, "mcp_too_many_tokens")
	// The cap counts live credentials: another account is unaffected.
	wantCode(t, e.create("bob", `{"name":"b","level":"read","days":5}`), 200, "")
}

func TestMCPOwnerRevokesOnlyOwnTokens(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		a := e.mint("alice", "read", 5)
		b := e.mint("bob", "read", 5)
		alice := e.s.st.ListAccountTokensOf(t, "alice")
		bobTok := e.s.st.ListAccountTokensOf(t, "bob")
		// Somebody else's credential is "not found", not "forbidden".
		wantCode(t, e.do("alice", "DELETE", fmt.Sprintf("/api/me/mcp/tokens/%d", bobTok[0].ID), ""), 404, "not_found")
		if got := e.rpc(b, "tools/list", map[string]any{}); got.Code != 200 {
			t.Fatalf("bob's token stopped working: %d", got.Code)
		}
		wantCode(t, e.do("alice", "DELETE", fmt.Sprintf("/api/me/mcp/tokens/%d", alice[0].ID), ""), 200, "")
		if got := e.rpc(a, "tools/list", map[string]any{}); got.Code != 401 {
			t.Fatalf("a revoked token answers %d, want 401", got.Code)
		}
		// Revoking again changes nothing and writes no second row.
		wantCode(t, e.do("alice", "DELETE", fmt.Sprintf("/api/me/mcp/tokens/%d", alice[0].ID), ""), 200, "")
		var n int
		for _, r := range e.auditRows(AuditMCPTokenRevoke) {
			if r.TargetID == itoa64(alice[0].ID) {
				n++
				if !strings.Contains(r.Detail, `"owner"`) || r.Actor != "alice" {
					t.Errorf("revoke row = %+v", r)
				}
			}
		}
		if n != 1 {
			t.Fatalf("%d revoke rows for one revocation", n)
		}
		after := e.s.st.ListAccountTokensOf(t, "alice")
		if after[0].RevokedAt == "" || after[0].RevokedBy != "alice" {
			t.Fatalf("revoked_at/by = %q/%q", after[0].RevokedAt, after[0].RevokedBy)
		}
	})
}

// ListAccountTokensOf is a test shorthand.
func (s *Store) ListAccountTokensOf(t *testing.T, user string) []AccountToken {
	t.Helper()
	toks, err := s.ListAccountTokens(user)
	if err != nil {
		t.Fatal(err)
	}
	return toks
}

func TestMCPTokenEndpointsNeedASession(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	for _, c := range [][2]string{{"GET", "/api/me/mcp/tokens"}, {"POST", "/api/me/mcp/tokens"}, {"DELETE", "/api/me/mcp/tokens/1"},
		{"GET", "/api/admin/mcp/tokens"}, {"GET", "/api/admin/mcp/policy"}, {"PUT", "/api/admin/mcp/policy/1"},
		{"GET", "/api/admin/mcp/settings"}, {"PUT", "/api/admin/mcp/settings"},
		{"GET", "/api/admin/users/alice/mcp/tokens"}, {"DELETE", "/api/admin/users/alice/mcp/tokens/1"}, {"POST", "/api/admin/users/alice/mcp/tokens/revoke"}} {
		if w := e.do("", c[0], c[1], ""); w.Code != 401 {
			t.Errorf("%s %s without a session = %d, want 401", c[0], c[1], w.Code)
		}
	}
	// A reader is not an administrator.
	for _, c := range [][2]string{{"GET", "/api/admin/mcp/tokens"}, {"GET", "/api/admin/mcp/policy"}, {"PUT", "/api/admin/mcp/settings"},
		{"GET", "/api/admin/users/bob/mcp/tokens"}, {"POST", "/api/admin/users/bob/mcp/tokens/revoke"}} {
		if w := e.do("alice", c[0], c[1], `{}`); w.Code != 403 {
			t.Errorf("%s %s as a reader = %d, want 403", c[0], c[1], w.Code)
		}
	}
}

func TestMCPAdminSeesCredentialsButNeverValuesAndRevocationNamesTheAdmin(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		raw := e.mint("alice", "account", 5)
		other := e.mint("alice", "read", 5)
		hash := tokenDigest(raw)
		toks := e.s.st.ListAccountTokensOf(t, "alice")
		var id int64
		for _, tk := range toks {
			if tk.Level == "account" {
				id = tk.ID
			}
		}
		// An administrator can list them, with last-use details, but never a value or hash.
		e.rpc(raw, "tools/list", map[string]any{})
		list := e.do("admin", "GET", "/api/admin/users/alice/mcp/tokens", "")
		wantCode(t, list, 200, "")
		for _, banned := range []string{raw, other, hash, tokenDigest(other), "token_hash", `"token"`} {
			if strings.Contains(list.Body.String(), banned) {
				t.Fatalf("the administrator's list leaks %q: %s", banned, list.Body.String())
			}
		}
		items := decodeMap(t, list)["tokens"].([]any)
		if len(items) != 2 {
			t.Fatalf("tokens = %d, want 2", len(items))
		}
		var used map[string]any
		for _, it := range items {
			if m := it.(map[string]any); m["id"] == float64(id) {
				used = m
			}
		}
		if used["last_used_at"] == "" || used["last_used_ip"] == "" || used["effective_level"] != "account" {
			t.Fatalf("the account page lacks last use / effective level: %v", used)
		}
		// The portal-wide list is the same: no values.
		all := e.do("admin", "GET", "/api/admin/mcp/tokens", "")
		wantCode(t, all, 200, "")
		for _, banned := range []string{raw, other, hash, "token_hash"} {
			if strings.Contains(all.Body.String(), banned) {
				t.Fatalf("the portal-wide list leaks %q", banned)
			}
		}

		// A token of another account is not addressable through this account's path.
		bobTok := e.mint("bob", "read", 5)
		bobID := e.s.st.ListAccountTokensOf(t, "bob")[0].ID
		wantCode(t, e.do("admin", "DELETE", fmt.Sprintf("/api/admin/users/alice/mcp/tokens/%d", bobID), ""), 404, "not_found")
		wantCode(t, e.do("admin", "DELETE", "/api/admin/users/nobody/mcp/tokens/1", ""), 404, "not_found")

		// Revoke one: refused on its next call, audited naming the administrator.
		wantCode(t, e.do("admin", "DELETE", fmt.Sprintf("/api/admin/users/alice/mcp/tokens/%d", id), ""), 200, "")
		if w := e.rpc(raw, "tools/list", map[string]any{}); w.Code != 401 {
			t.Fatalf("a revoked credential answers %d, want 401", w.Code)
		}
		if w := e.rpc(other, "tools/list", map[string]any{}); w.Code != 200 {
			t.Fatalf("the account's other credential was affected: %d", w.Code)
		}
		if w := e.rpc(bobTok, "tools/list", map[string]any{}); w.Code != 200 {
			t.Fatalf("another account's credential was affected: %d", w.Code)
		}
		var rows []AuditEntry
		for _, r := range e.auditRows(AuditMCPTokenRevoke) {
			if r.TargetID == itoa64(id) {
				rows = append(rows, r)
			}
		}
		if len(rows) != 1 || rows[0].Actor != "admin" || !strings.Contains(rows[0].Detail, `"admin"`) || !strings.Contains(rows[0].Detail, `"holder":"alice"`) {
			t.Fatalf("the revocation must be audited naming the administrator and the holder: %+v", rows)
		}
		if strings.Contains(rows[0].Detail, raw) || strings.Contains(rows[0].Detail, hash) {
			t.Fatal("the audit row carries the credential")
		}
		revoked, _ := e.s.st.AccountTokenByID(id)
		if revoked == nil || revoked.RevokedBy != "admin" || revoked.RevokedAt == "" {
			t.Fatalf("revoked_by does not name the administrator: %+v", revoked)
		}

		// Revoke all of an account's credentials.
		w := e.do("admin", "POST", "/api/admin/users/alice/mcp/tokens/revoke", "")
		wantCode(t, w, 200, "")
		if got := decodeMap(t, w)["revoked"]; got != float64(1) {
			t.Fatalf("revoked = %v, want the one still live", got)
		}
		if w := e.rpc(other, "tools/list", map[string]any{}); w.Code != 401 {
			t.Fatalf("revoke-all left a credential working: %d", w.Code)
		}
		if w := e.rpc(bobTok, "tools/list", map[string]any{}); w.Code != 200 {
			t.Fatalf("revoke-all reached another account: %d", w.Code)
		}
	})
}

func TestMCPAdminTokenListFilters(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		other := seedOU(t, e.s.st, 0, nil)
		e.setOU(other, mcpLevelRead, 30)
		e.addReader("carol", other)
		e.mint("alice", "read", 5)
		e.mint("alice", "account", 5)
		carol := e.mint("carol", "read", 5)
		e.rpc(carol, "tools/list", map[string]any{}) // carol's token has been used; the others have not
		count := func(query string) int {
			t.Helper()
			w := e.do("admin", "GET", "/api/admin/mcp/tokens?"+query, "")
			wantCode(t, w, 200, "")
			return len(decodeMap(t, w)["tokens"].([]any))
		}
		if n := count(""); n != 3 {
			t.Errorf("all = %d", n)
		}
		if n := count("account=ali"); n != 2 {
			t.Errorf("account=ali = %d", n)
		}
		if n := count("account=CAROL"); n != 1 {
			t.Errorf("account=CAROL = %d (the filter is case-insensitive)", n)
		}
		if n := count(fmt.Sprintf("ou=%d", other)); n != 1 {
			t.Errorf("ou filter = %d", n)
		}
		if n := count(fmt.Sprintf("ou=%d", e.ou)); n != 2 {
			t.Errorf("ou filter = %d", n)
		}
		if n := count("kind=personal"); n != 3 {
			t.Errorf("kind=personal = %d", n)
		}
		if n := count("kind=oauth"); n != 0 {
			t.Errorf("kind=oauth = %d", n)
		}
		if n := count("never_used=1"); n != 2 {
			t.Errorf("never_used = %d", n)
		}
		future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		if n := count("last_used_before=" + future); n != 3 {
			t.Errorf("last_used_before(future) = %d", n)
		}
		past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
		if n := count("last_used_before=" + past); n != 2 {
			t.Errorf("last_used_before(past) = %d, want the two never used", n)
		}
		wantCode(t, e.do("admin", "GET", "/api/admin/mcp/tokens?ou=999999", ""), 404, "ou_not_found")
		wantCode(t, e.do("admin", "GET", "/api/admin/mcp/tokens?last_used_before=yesterday", ""), 400, "bad_request")
	})
}

func TestMCPAdminOUPolicyIsOwnEffectiveAndSource(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		def := e.s.st.DefaultGroupID()
		child := seedOU(t, e.s.st, e.ou, nil)
		w := e.do("admin", "GET", "/api/admin/mcp/policy", "")
		wantCode(t, w, 200, "")
		var out struct {
			Groups []struct {
				ID           int64
				IsDefault    bool                   `json:"is_default"`
				Access       ouPolicyResult[string] `json:"access"`
				TokenMaxDays ouPolicyResult[int]    `json:"token_max_days"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		seen := map[int64]bool{}
		for _, g := range out.Groups {
			seen[g.ID] = true
			switch g.ID {
			case def:
				if !g.IsDefault || g.Access.Effective != "off" || g.Access.Own == nil || g.TokenMaxDays.Effective != 90 {
					t.Errorf("Default OU = %+v", g)
				}
			case e.ou:
				if g.Access.Effective != "account" || g.Access.Own == nil || g.TokenMaxDays.Effective != 30 {
					t.Errorf("test OU = %+v", g)
				}
			case child:
				if g.Access.Own != nil || g.Access.Effective != "account" || g.Access.SourceOU != e.ou || !g.Access.Inherited {
					t.Errorf("child = own %v effective %s source %d: want inherited account from %d", g.Access.Own, g.Access.Effective, g.Access.SourceOU, e.ou)
				}
			}
		}
		if !seen[def] || !seen[e.ou] || !seen[child] {
			t.Fatalf("units missing from the list: %v", seen)
		}
	})
}

func TestMCPAdminOUPolicySaveValidatesAndAudits(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		def := e.s.st.DefaultGroupID()
		child := seedOU(t, e.s.st, e.ou, nil)
		put := func(ou int64, body string) *httptest.ResponseRecorder {
			return e.do("admin", "PUT", fmt.Sprintf("/api/admin/mcp/policy/%d", ou), body)
		}
		// Valid values.
		wantCode(t, put(child, `{"access":"read","token_max_days":7}`), 200, "")
		p := resolveShare(t, e.s.st, child)
		if p.MCPAccess.Effective != "read" || p.MCPTokenMaxDays.Effective != 7 || p.MCPAccess.Own == nil {
			t.Fatalf("after save: %+v / %+v", p.MCPAccess, p.MCPTokenMaxDays)
		}
		rows := e.auditRows(AuditGroupChange)
		var fields []string
		for _, r := range rows {
			if r.TargetID == itoa64(child) && strings.Contains(r.Detail, `"mcp_`) {
				fields = append(fields, r.Detail)
				if r.Actor != "admin" {
					t.Errorf("actor = %q", r.Actor)
				}
			}
		}
		if len(fields) != 2 || !strings.Contains(strings.Join(fields, "|"), `"field":"mcp_access"`) || !strings.Contains(strings.Join(fields, "|"), `"to":"read"`) {
			t.Fatalf("audit rows = %v", fields)
		}
		// A save that changes nothing writes no row.
		before := len(e.auditRows(AuditGroupChange))
		wantCode(t, put(child, `{"access":"read","token_max_days":7}`), 200, "")
		if got := len(e.auditRows(AuditGroupChange)); got != before {
			t.Fatalf("a no-op save wrote %d audit rows", got-before)
		}
		// Null inherits; the Default OU is the root and cannot.
		wantCode(t, put(child, `{"access":null,"token_max_days":null}`), 200, "")
		if p := resolveShare(t, e.s.st, child); p.MCPAccess.Own != nil || p.MCPAccess.Effective != "account" || p.MCPTokenMaxDays.Own != nil {
			t.Fatalf("null did not inherit: %+v", p.MCPAccess)
		}
		wantCode(t, put(def, `{"access":null}`), 400, "default_cannot_inherit")
		wantCode(t, put(def, `{"token_max_days":null}`), 400, "default_cannot_inherit")
		wantCode(t, put(def, `{"access":"read"}`), 200, "")
		put(def, `{"access":"off"}`)
		// Refused values.
		for body, code := range map[string]string{
			`{"access":"admin"}`: "mcp_access_value", `{"access":true}`: "mcp_access_value", `{"access":"READ"}`: "mcp_access_value",
			`{"token_max_days":-1}`: "mcp_days_range", `{"token_max_days":366}`: "mcp_days_range", `{"token_max_days":"7"}`: "mcp_days_range",
			`{"token_max_days":1.5}`: "mcp_days_range", `not json`: "bad_request",
		} {
			wantCode(t, put(child, body), 400, code)
		}
		wantCode(t, put(999999, `{"access":"read"}`), 404, "ou_not_found")
		// Absent fields are left alone.
		wantCode(t, put(child, `{"access":"read"}`), 200, "")
		wantCode(t, put(child, `{"token_max_days":9}`), 200, "")
		if p := resolveShare(t, e.s.st, child); p.MCPAccess.Effective != "read" || p.MCPTokenMaxDays.Effective != 9 {
			t.Fatalf("partial saves: %+v / %+v", p.MCPAccess, p.MCPTokenMaxDays)
		}
	})
}

func TestMCPAdminOUPolicyChangeNarrowsAndRestoresCredentials(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		raw := e.mint("alice", "account", 5)
		put := func(body string) {
			t.Helper()
			wantCode(t, e.do("admin", "PUT", fmt.Sprintf("/api/admin/mcp/policy/%d", e.ou), body), 200, "")
		}
		if n := len(e.toolNames(raw)); n != 5 {
			t.Fatalf("tools = %d", n)
		}
		put(`{"access":"read"}`)
		if n := len(e.toolNames(raw)); n != 5 {
			t.Fatalf("a read OU still offers the five read tools, got %d", n)
		}
		put(`{"access":"off"}`)
		if w := e.rpc(raw, "tools/list", map[string]any{}); w.Code != 403 {
			t.Fatalf("an OU switched off answers %d, want 403", w.Code)
		}
		put(`{"access":"account"}`)
		if n := len(e.toolNames(raw)); n != 5 {
			t.Fatalf("turning the OU back on must restore the credential, got %d tools", n)
		}
		// The live count the policy card shows.
		w := e.do("admin", "GET", "/api/admin/mcp/policy", "")
		var out struct {
			Groups []struct {
				ID         int64
				LiveTokens int `json:"live_tokens"`
			}
		}
		json.Unmarshal(w.Body.Bytes(), &out)
		for _, g := range out.Groups {
			if g.ID == e.ou && g.LiveTokens != 1 {
				t.Errorf("live_tokens = %d, want 1", g.LiveTokens)
			}
		}
	})
}

func TestMCPPortalSwitch(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		w := e.do("admin", "GET", "/api/admin/mcp/settings", "")
		wantCode(t, w, 200, "")
		if got := decodeMap(t, w); got["enabled"] != true || got["path"] != "/mcp" {
			t.Fatalf("settings = %v", got)
		}
		wantCode(t, e.do("admin", "PUT", "/api/admin/mcp/settings", `{}`), 400, "bad_request")
		wantCode(t, e.do("admin", "PUT", "/api/admin/mcp/settings", `{"enabled":false}`), 200, "")
		if e.s.mcpEnabled() {
			t.Fatal("the switch did not turn off")
		}
		rows := e.auditRows(AuditPolicyChange)
		if len(rows) == 0 || !strings.Contains(rows[0].Detail, setMCPEnabled) {
			t.Fatalf("the switch change was not audited: %+v", rows)
		}
		// A save that changes nothing writes no row.
		n := len(e.auditRows(AuditPolicyChange))
		wantCode(t, e.do("admin", "PUT", "/api/admin/mcp/settings", `{"enabled":false}`), 200, "")
		if len(e.auditRows(AuditPolicyChange)) != n {
			t.Fatal("a no-op save wrote an audit row")
		}
		wantCode(t, e.do("admin", "PUT", "/api/admin/mcp/settings", `{"enabled":true}`), 200, "")
		if !e.s.mcpEnabled() {
			t.Fatal("the switch did not turn on")
		}
	})
}

func TestMCPSwitchIsOffByDefault(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	s := &Server{st: st}
	if s.mcpEnabled() {
		t.Fatal("a portal that never set the switch must have MCP off")
	}
}

// The address clients are given is built from the trusted public URL, never from the request, so both reads
// carry it (empty when unset) and the screens show it instead of the origin they happen to be served from.
func TestMCPReadsCarryThePublicURL(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.s.st.SetSetting("public_url", "https://portal.example/")
		if got := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/settings", ""))["public_url"]; got != "https://portal.example" {
			t.Fatalf("settings public_url = %v", got)
		}
		if got := decodeMap(t, e.do("alice", "GET", "/api/me/mcp/tokens", ""))["public_url"]; got != "https://portal.example" {
			t.Fatalf("own list public_url = %v", got)
		}
		e.s.st.SetSetting("public_url", "")
		if got := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/settings", ""))["public_url"]; got != "" {
			t.Fatalf("unset public_url = %v", got)
		}
	})
}

// An account assigned to no unit sits in the Default unit; the portal-wide list says so by name instead of
// leaving the unit blank.
func TestMCPAdminTokenListNamesTheDefaultUnitForAccountsInNone(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		snap, err := e.s.st.loadOUPolicySnapshotFrom(e.s.st.db)
		if err != nil {
			t.Fatal(err)
		}
		def := snap.graph.defaultID
		e.setOU(def, mcpLevelRead, 30)
		e.addReader("dora", 0)
		e.mint("dora", "read", 5)
		items := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/tokens?account=dora", ""))["tokens"].([]any)
		if len(items) != 1 {
			t.Fatalf("items = %v", items)
		}
		if got := items[0].(map[string]any)["ou_name"]; got != snap.graph.nodes[def].name {
			t.Fatalf("ou_name = %v, want %q", got, snap.graph.nodes[def].name)
		}
	})
}
