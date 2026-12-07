package app

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Per-unit sign-in methods for MCP clients (ADR 0050, amendment): personal token, OAuth or both. Step 0030
// adds user_groups.mcp_auth_methods; NULL inherits, the Default OU is seeded `both`, and turning a method off
// refuses its credentials at use time without deleting anything.

// setMethods writes the test unit's own sign-in methods (nil is NULL, inherit).
func (e *mcpEnv) setMethods(v any) {
	e.t.Helper()
	mustExec(e.t, e.s.st, `UPDATE user_groups SET mcp_auth_methods=? WHERE id=?`, v, e.ou)
}

func TestMCPAuthMethodsStepDeclaresExactlyTheColumn(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	steps := st.migrations()
	if last := steps[len(steps)-1]; last.id != "0030" {
		t.Fatalf("the sign-in methods step must be appended last, got %s", last.id)
	}
	m := migration0030()
	if m.id != "0030" || !m.restore.olderDumpOK || m.restore.needsDataUpgrade || m.restore.upgradeOnRestore {
		t.Fatalf("step = %+v: a step that writes no data must accept an older dump and nothing more", m.restore)
	}
	if len(m.columns) != 1 || m.columns[0] != (colRef{"user_groups", "mcp_auth_methods"}) || len(m.tables) != 0 || len(m.indices) != 0 {
		t.Fatalf("declared = %+v %v %v", m.columns, m.tables, m.indices)
	}
	if m.verify == nil {
		t.Fatal("the step needs a shape check")
	}
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatalf("the real column failed its own shape check: %v", err)
	}
	for _, stmt := range st.baseSchemaStmts() {
		if strings.Contains(stmt, "mcp_auth_methods") {
			t.Fatalf("the frozen baseline declares the step's column: %s", stmt)
		}
	}
	// Re-running is a no-op.
	if err := m.up(st.poolExec()); err != nil {
		t.Fatalf("a second run: %v", err)
	}
}

func TestMCPAuthMethodsDefaultUnitIsSeededBothAndNothingElseIsTouched(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	def := st.DefaultGroupID()
	ou := seedOU(t, st, 0, nil)
	if err := st.EnsureDefaultMCPPolicy(); err != nil {
		t.Fatal(err)
	}
	if got := scalar[string](t, st, `SELECT mcp_auth_methods FROM user_groups WHERE id=?`, def); got != "both" {
		t.Fatalf("Default OU = %q, want both", got)
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_groups WHERE id=? AND mcp_auth_methods IS NOT NULL`, ou); n != 0 {
		t.Fatal("a non-default OU was given a value")
	}
	// An administrator's decision is never overwritten.
	mustExec(t, st, `UPDATE user_groups SET mcp_auth_methods='oauth' WHERE id=?`, def)
	if err := st.EnsureDefaultMCPPolicy(); err != nil {
		t.Fatal(err)
	}
	if got := scalar[string](t, st, `SELECT mcp_auth_methods FROM user_groups WHERE id=?`, def); got != "oauth" {
		t.Fatalf("a second call overwrote the decision: %q", got)
	}
}

func TestMCPAuthMethodsResolveTheNearestExplicitValue(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	def := st.DefaultGroupID()
	parent := seedOU(t, st, 0, nil)
	child := seedOU(t, st, parent, nil)
	set := func(ou int64, v any) { mustExec(t, st, `UPDATE user_groups SET mcp_auth_methods=? WHERE id=?`, v, ou) }
	set(def, "both")
	if p := resolveShare(t, st, child); p.MCPAuthMethods.Effective != "both" || p.MCPAuthMethods.SourceOU != def || !p.MCPAuthMethods.Inherited {
		t.Fatalf("an OU with no value inherits the root: %+v", p.MCPAuthMethods)
	}
	set(parent, "token")
	if p := resolveShare(t, st, child); p.MCPAuthMethods.Effective != "token" || p.MCPAuthMethods.SourceOU != parent {
		t.Fatalf("child = %+v, want token from the parent", p.MCPAuthMethods)
	}
	// Not sticky: a child may widen again.
	set(child, "both")
	if p := resolveShare(t, st, child); p.MCPAuthMethods.Effective != "both" || p.MCPAuthMethods.Inherited || p.MCPAuthMethods.Own == nil {
		t.Fatalf("the child's own value must win: %+v", p.MCPAuthMethods)
	}
	set(child, nil)
	set(def, nil) // a root with no value reads the baseline, which is both
	set(parent, nil)
	if p := resolveShare(t, st, child); p.MCPAuthMethods.Effective != "both" {
		t.Fatalf("baseline = %q, want both", p.MCPAuthMethods.Effective)
	}
}

func TestMCPAuthMethodsCorruptValuesFailClosed(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	ou := seedOU(t, st, 0, nil)
	for _, c := range []struct {
		stored any
		want   string
	}{{"token", "token"}, {"oauth", "oauth"}, {"both", "both"}, {"all", "none"}, {"", "none"}, {"TOKEN", "none"}, {"token,oauth", "none"}} {
		mustExec(t, st, `UPDATE user_groups SET mcp_auth_methods=? WHERE id=?`, c.stored, ou)
		got := resolveShare(t, st, ou).MCPAuthMethods.Effective
		if got != c.want {
			t.Errorf("stored %q resolves to %q, want %q", c.stored, got, c.want)
		}
	}
	for _, c := range []struct {
		methods, kind string
		want          bool
	}{{"both", mcpKindPersonal, true}, {"both", mcpKindOAuth, true}, {"token", mcpKindPersonal, true}, {"token", mcpKindOAuth, false},
		{"oauth", mcpKindPersonal, false}, {"oauth", mcpKindOAuth, true}, {"none", mcpKindPersonal, false}, {"none", mcpKindOAuth, false},
		{"bogus", mcpKindPersonal, false}, {"both", "other", false}} {
		if got := mcpMethodAllowed(c.methods, c.kind); got != c.want {
			t.Errorf("mcpMethodAllowed(%q, %q) = %v, want %v", c.methods, c.kind, got, c.want)
		}
	}
}

func TestMCPEndpointRefusesACredentialWhoseMethodIsOffAndRestoresItWhenOn(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		personal := e.mint("alice", "read", 5)
		_, oauth := e.connect("alice", "read")
		ok := func(tok string) bool { return e.rpc(tok, "tools/list", map[string]any{}).Code == 200 }
		if !ok(personal) || !ok(oauth.Access) {
			t.Fatal("both credentials must work while both methods are on")
		}
		e.setMethods("oauth")
		w := e.rpc(personal, "tools/list", map[string]any{})
		if w.Code != 401 {
			t.Fatalf("a personal token with the token method off answers %d, want 401 like an invalid token", w.Code)
		}
		if !ok(oauth.Access) {
			t.Fatal("the OAuth grant must keep working")
		}
		e.setMethods("token")
		if !ok(personal) {
			t.Fatal("the personal token must work again")
		}
		if w := e.rpc(oauth.Access, "tools/list", map[string]any{}); w.Code != 401 {
			t.Fatalf("an OAuth token with OAuth off answers %d, want 401", w.Code)
		}
		// Nothing was deleted: turning both back on restores both.
		e.setMethods(nil) // inherits the Default OU's both
		if !ok(personal) || !ok(oauth.Access) {
			t.Fatal("re-enabling did not restore the credentials")
		}
		// The check follows the account's CURRENT unit.
		other := seedOU(t, e.s.st, 0, nil)
		mustExec(t, e.s.st, `UPDATE user_groups SET mcp_access='account',mcp_token_max_days=30,mcp_auth_methods='oauth' WHERE id=?`, other)
		mustExec(t, e.s.st, `UPDATE users SET group_id=? WHERE username='alice'`, other)
		if ok(personal) || !ok(oauth.Access) {
			t.Fatal("moving the account to a unit with only OAuth must suspend its personal token")
		}
	})
}

func TestMCPTokenCreationIsRefusedWhenTheTokenMethodIsOff(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setMethods("oauth")
		wantCode(t, e.create("alice", `{"name":"x","level":"read","days":5}`), 403, "mcp_token_method_off")
		e.setMethods("none") // not storable through the API, but a corrupt value fails closed
		wantCode(t, e.create("alice", `{"name":"x","level":"read","days":5}`), 403, "mcp_token_method_off")
		e.setMethods("token")
		wantCode(t, e.create("alice", `{"name":"x","level":"read","days":5}`), 200, "")
		e.setMethods(nil)
		wantCode(t, e.create("alice", `{"name":"y","level":"read","days":5}`), 200, "")
		// MCP off still reports itself first.
		e.setUnit(mcpLevelOff, 30)
		e.setMethods("oauth")
		wantCode(t, e.create("alice", `{"name":"z","level":"read","days":5}`), 403, "mcp_off")
	})
}

func TestOAuthAuthorizeShowsASpecificErrorToASignedInAccountWithOAuthOff(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("Claude", oauthTestRedirect)
		_, challenge := pkcePair("f")
		u := authorizeURL(client, oauthTestRedirect, challenge, "s", nil)
		e.setMethods("token")
		// Signed in: the client's own, already validated redirect gets access_denied with the original state
		// (RFC 6749 section 4.1.2.1), so the assistant is not left waiting.
		w := e.do("alice", "GET", u, "")
		back, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != 302 || back == nil || back.Scheme+"://"+back.Host+back.Path != oauthTestRedirect ||
			back.Query().Get("error") != "access_denied" || back.Query().Get("state") != "s" || back.Query().Get("error_description") == "" || back.Query().Get("code") != "" {
			t.Fatalf("signed-in authorize = %d %q", w.Code, w.Header().Get("Location"))
		}
		// Anonymous: nothing about the policy is revealed, the request proceeds to the sign-in-gated page.
		w = e.get(u)
		if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/oauth/consent?request=") {
			t.Fatalf("anonymous authorize = %d %q, want the ordinary consent redirect", w.Code, loc)
		}
		req := strings.TrimPrefix(w.Header().Get("Location"), "/oauth/consent?request=")
		// The page's own API and the decision refuse it too.
		wantCode(t, e.do("alice", "GET", "/api/oauth/requests/"+req, ""), 403, "mcp_oauth_method_off")
		wantCode(t, e.decide("alice", req, true, "read"), 403, "mcp_oauth_method_off")
		// The consent page's button sends the refusal back to the client, and the request is spent.
		w = e.decide("alice", req, false, "")
		wantCode(t, w, 200, "")
		if r, _ := url.Parse(decodeMap(t, w)["redirect"].(string)); r.Query().Get("error") != "access_denied" || r.Query().Get("state") != "st-1" && r.Query().Get("state") != "s" {
			t.Fatalf("deny redirect = %v", decodeMap(t, w)["redirect"])
		}
		// Turned back on, the same flow works.
		e.setMethods("both")
		w = e.do("alice", "GET", u, "")
		if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/oauth/consent?request=") {
			t.Fatalf("authorize after re-enabling = %q", loc)
		}
	})
}

func TestOAuthCodeExchangeAndRefreshAreRefusedWhenOAuthIsOff(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		// A code approved while OAuth was on, redeemed after it went off.
		client := e.registerClient("Claude", oauthTestRedirect)
		verifier, challenge := pkcePair("g")
		code := e.approve("alice", client, oauthTestRedirect, challenge, "read")
		e.setMethods("token")
		wantOAuthError(t, e.exchange(client, code, verifier, oauthTestRedirect), 400, "invalid_grant")
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE kind='oauth'`); n != 0 {
			t.Fatalf("a grant was issued: %d", n)
		}
		// A refresh is refused and does not spend the refresh token, so re-enabling restores the chain.
		e.setMethods(nil)
		c2, tok := e.connect("alice", "read")
		e.setMethods("token")
		wantOAuthError(t, e.refresh(c2, tok.Refresh), 400, "invalid_grant")
		e.setMethods("both")
		w := e.refresh(c2, tok.Refresh)
		wantCode(t, w, 200, "")
		if e.rpc(decodeMap(t, w)["access_token"].(string), "tools/list", map[string]any{}).Code != 200 {
			t.Fatal("the refreshed token does not work")
		}
	})
}

func TestSuspendedCredentialsAreListedWithAStatusAndDoNotCount(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.mint("alice", "read", 5)
		e.connect("alice", "read")
		status := func() map[string]string {
			w := e.do("alice", "GET", "/api/me/mcp/tokens", "")
			wantCode(t, w, 200, "")
			out := map[string]string{}
			for _, x := range decodeMap(t, w)["tokens"].([]any) {
				m := x.(map[string]any)
				out[m["kind"].(string)] = m["status"].(string)
				if m["status"] == "suspended" && m["effective_level"] != "" {
					t.Errorf("a suspended credential reports effective level %v", m["effective_level"])
				}
			}
			return out
		}
		if s := status(); s["personal"] != "active" || s["oauth"] != "active" {
			t.Fatalf("status = %v", s)
		}
		e.setMethods("oauth")
		if s := status(); s["personal"] != "suspended" || s["oauth"] != "active" {
			t.Fatalf("status = %v", s)
		}
		e.setMethods("token")
		if s := status(); s["personal"] != "active" || s["oauth"] != "suspended" {
			t.Fatalf("status = %v", s)
		}
		w := e.do("alice", "GET", "/api/me/mcp/tokens", "")
		if pol := decodeMap(t, w)["policy"].(map[string]any); pol["auth_methods"] != "token" {
			t.Fatalf("policy = %v", pol)
		}
		// The per-account count and the cap.
		now := time.Now()
		if n, _ := e.s.st.CountLiveAccountTokens("alice", now, 30, "token"); n != 1 {
			t.Fatalf("live under token-only = %d, want 1", n)
		}
		if n, _ := e.s.st.CountLiveAccountTokens("alice", now, 30, "both"); n != 2 {
			t.Fatalf("live under both = %d, want 2", n)
		}
		// Suspended OAuth grants do not use up the cap of a unit that only allows tokens.
		for i := 0; i < mcpLiveTokensMax-1; i++ {
			wantCode(t, e.create("alice", fmt.Sprintf(`{"name":"t%d","level":"read","days":5}`, i)), 200, "")
		}
		wantCode(t, e.create("alice", `{"name":"over","level":"read","days":5}`), 409, "mcp_too_many_tokens")
		// The administrator's lists: the unit's live count and the active filter leave suspended ones out.
		live := func() int {
			w := e.do("admin", "GET", "/api/admin/mcp/policy", "")
			var out struct {
				Groups []struct {
					ID         int64
					LiveTokens int `json:"live_tokens"`
				}
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			for _, g := range out.Groups {
				if g.ID == e.ou {
					return g.LiveTokens
				}
			}
			t.Fatal("unit missing")
			return 0
		}
		active := func() int {
			w := e.do("admin", "GET", "/api/admin/mcp/tokens?active=1&account=alice", "")
			wantCode(t, w, 200, "")
			return len(decodeMap(t, w)["tokens"].([]any))
		}
		if live() != mcpLiveTokensMax || active() != mcpLiveTokensMax {
			t.Fatalf("token-only: live %d active %d, want %d (the OAuth grant is suspended)", live(), active(), mcpLiveTokensMax)
		}
		e.setMethods("both")
		if live() != mcpLiveTokensMax+1 || active() != mcpLiveTokensMax+1 {
			t.Fatalf("both: live %d active %d, want %d", live(), active(), mcpLiveTokensMax+1)
		}
		// The unfiltered admin list still shows everything, with the status.
		e.setMethods("oauth")
		w = e.do("admin", "GET", "/api/admin/mcp/tokens?account=alice", "")
		suspended := 0
		for _, x := range decodeMap(t, w)["tokens"].([]any) {
			if x.(map[string]any)["status"] == "suspended" {
				suspended++
			}
		}
		if suspended != mcpLiveTokensMax {
			t.Fatalf("suspended rows = %d, want %d", suspended, mcpLiveTokensMax)
		}
	})
}

func TestMCPSuspendedCredentialsSurviveThePurge(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	e.mint("alice", "read", 25)
	e.connect("alice", "read")
	e.setMethods("none")
	if _, err := e.s.st.PurgeEndedAccountTokens(time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE revoked_at IS NULL`); n != 2 {
		t.Fatalf("%d credentials left after a purge with every method off, want 2: policy suspends, it does not delete", n)
	}
}

func TestMCPAdminPolicyExposesAndSavesTheMethods(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		def := e.s.st.DefaultGroupID()
		child := seedOU(t, e.s.st, e.ou, nil)
		put := func(ou int64, body string) *httptest.ResponseRecorder {
			return e.do("admin", "PUT", fmt.Sprintf("/api/admin/mcp/policy/%d", ou), body)
		}
		entry := func(ou int64) ouPolicyResult[string] {
			w := e.do("admin", "GET", "/api/admin/mcp/policy", "")
			var out struct {
				Groups []struct {
					ID          int64
					AuthMethods ouPolicyResult[string] `json:"auth_methods"`
				}
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			for _, g := range out.Groups {
				if g.ID == ou {
					return g.AuthMethods
				}
			}
			t.Fatalf("unit %d missing", ou)
			return ouPolicyResult[string]{}
		}
		if r := entry(def); r.Effective != "both" || r.Own == nil {
			t.Fatalf("Default OU = %+v, want an explicit both", r)
		}
		if r := entry(child); r.Effective != "both" || r.Own != nil || !r.Inherited || r.SourceOU != def {
			t.Fatalf("child = %+v, want both inherited from the Default OU", r)
		}
		wantCode(t, put(child, `{"auth_methods":"token"}`), 200, "")
		if r := entry(child); r.Effective != "token" || r.Own == nil || *r.Own != "token" {
			t.Fatalf("after save = %+v", r)
		}
		// The save response carries the entry too.
		w := put(child, `{"auth_methods":"oauth"}`)
		wantCode(t, w, 200, "")
		if got := decodeMap(t, w)["group"].(map[string]any)["auth_methods"].(map[string]any)["effective"]; got != "oauth" {
			t.Fatalf("response = %v", decodeMap(t, w))
		}
		// Audited like the other policy fields, with the descendant impact.
		var rows []string
		for _, r := range e.auditRows(AuditGroupChange) {
			if r.TargetID == itoa64(child) && strings.Contains(r.Detail, `"mcp_auth_methods"`) {
				rows = append(rows, r.Detail)
				if r.Actor != "admin" {
					t.Errorf("actor = %q", r.Actor)
				}
			}
		}
		if len(rows) != 2 || !strings.Contains(rows[0], `"to":"oauth"`) || !strings.Contains(rows[0], `"from":"token"`) {
			t.Fatalf("audit rows = %v", rows)
		}
		// Descendants whose effective value changed are counted.
		grand := seedOU(t, e.s.st, child, nil)
		wantCode(t, put(child, `{"auth_methods":"both"}`), 200, "")
		var impact string
		for _, r := range e.auditRows(AuditGroupChange) {
			if r.TargetID == itoa64(child) && strings.Contains(r.Detail, `"to":"both"`) {
				impact = r.Detail
				break
			}
		}
		if !strings.Contains(impact, `"descendants_changed":1`) {
			t.Fatalf("detail = %s (grandchild %d)", impact, grand)
		}
		// A save that changes nothing writes no row.
		before := len(e.auditRows(AuditGroupChange))
		wantCode(t, put(child, `{"auth_methods":"both"}`), 200, "")
		if got := len(e.auditRows(AuditGroupChange)); got != before {
			t.Fatalf("a no-op save wrote %d rows", got-before)
		}
		// Null inherits; the Default OU cannot.
		wantCode(t, put(child, `{"auth_methods":null}`), 200, "")
		if r := entry(child); r.Own != nil || !r.Inherited {
			t.Fatalf("null did not inherit: %+v", r)
		}
		wantCode(t, put(def, `{"auth_methods":null}`), 400, "default_cannot_inherit")
		// Invalid values.
		for _, body := range []string{`{"auth_methods":"none"}`, `{"auth_methods":"all"}`, `{"auth_methods":"BOTH"}`, `{"auth_methods":true}`, `{"auth_methods":["token"]}`, `{"auth_methods":""}`} {
			wantCode(t, put(child, body), 400, "mcp_auth_methods_value")
		}
		// Absent leaves it alone.
		wantCode(t, put(child, `{"auth_methods":"token"}`), 200, "")
		wantCode(t, put(child, `{"access":"read"}`), 200, "")
		if r := entry(child); r.Effective != "token" {
			t.Fatalf("a save of another field changed the methods: %+v", r)
		}
	})
}

func TestMCPAuthMethodsInputParsing(t *testing.T) {
	t.Parallel()
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	if ch, code := parseMCPPolicyInput(mcpPolicyInput{AuthMethods: raw(`"oauth"`)}, false); code != "" || len(ch) != 1 || ch[0].column != "mcp_auth_methods" || ch[0].value != "oauth" {
		t.Fatalf("changes = %+v code %q", ch, code)
	}
	if ch, code := parseMCPPolicyInput(mcpPolicyInput{AuthMethods: raw(`null`)}, false); code != "" || len(ch) != 1 || ch[0].value != nil {
		t.Fatalf("null = %+v %q", ch, code)
	}
	if _, code := parseMCPPolicyInput(mcpPolicyInput{AuthMethods: raw(`null`)}, true); code != "default_cannot_inherit" {
		t.Fatalf("default null = %q", code)
	}
	if _, code := parseMCPPolicyInput(mcpPolicyInput{AuthMethods: raw(`"none"`)}, false); code != "mcp_auth_methods_value" {
		t.Fatalf("none = %q", code)
	}
}

func TestMCPPolicyJSONCarriesTheMethods(t *testing.T) {
	t.Parallel()
	got := mcpPolicyJSON(mcpPolicy{Access: "read", MaxDays: 5, Methods: "oauth", OU: 3})
	if got["auth_methods"] != "oauth" {
		t.Fatalf("policy json = %v", got)
	}
}

func TestMCPSuspendedLeavesOutAccountsInAUnitTheSnapshotDoesNotKnow(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.mint("alice", "read", 5)
		active := func() int {
			w := e.do("admin", "GET", "/api/admin/mcp/tokens?active=1&account=alice", "")
			wantCode(t, w, 200, "")
			return len(decodeMap(t, w)["tokens"].([]any))
		}
		if active() != 1 {
			t.Fatal("the token must be active in a known unit")
		}
		// The endpoint refuses an account whose unit cannot be resolved, so the list must not call it live.
		mustExec(t, e.s.st, `UPDATE users SET group_id=999999 WHERE username='alice'`)
		if n := active(); n != 0 {
			t.Fatalf("active = %d for an account in an unknown unit, want 0", n)
		}
	})
}

// Suspension does not pause any clock: a grant that sat idle past its window while OAuth was off is gone when it
// is turned back on, and one still inside the window resumes.
func TestSuspensionDoesNotPauseTheIdleWindow(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		now := time.Now()
		grant := func(client string) int64 {
			toks, err := e.s.st.ListAccountTokens("alice")
			if err != nil {
				t.Fatal(err)
			}
			for _, tk := range toks {
				if tk.ClientID == client {
					return tk.ID
				}
			}
			t.Fatalf("no grant for %s", client)
			return 0
		}
		// idle makes the grant look as if it was last used d ago, under the unit's 30 day window.
		idle := func(id int64, d time.Duration) {
			last := now.Add(-d)
			mustExec(t, e.s.st, `UPDATE account_tokens SET expires_at=? WHERE id=?`, mcpInstant(last.Add(oauthAccessTTL)), id)
			mustExec(t, e.s.st, `UPDATE oauth_refresh_tokens SET expires_at=? WHERE account_token_id=? AND rotated_at IS NULL`, mcpInstant(last.Add(30*24*time.Hour)), id)
		}
		oldClient, oldTok := e.connect("alice", "read")
		freshClient, freshTok := e.connect("alice", "read")
		oldID, freshID := grant(oldClient), grant(freshClient)
		e.setMethods("token") // OAuth off
		idle(oldID, 70*24*time.Hour)
		idle(freshID, 10*24*time.Hour)
		e.setMethods(nil) // back on
		wantOAuthError(t, e.refresh(oldClient, oldTok.Refresh), 400, "invalid_grant")
		wantCode(t, e.refresh(freshClient, freshTok.Refresh), 200, "")
		if _, err := e.s.st.PurgeEndedAccountTokens(now); err != nil {
			t.Fatal(err)
		}
		if got, _ := e.s.st.AccountTokenByID(oldID); got != nil {
			t.Fatal("the grant idle past its window is still there")
		}
		if got, _ := e.s.st.AccountTokenByID(freshID); got == nil {
			t.Fatal("the grant inside its window was removed")
		}
	})
}
