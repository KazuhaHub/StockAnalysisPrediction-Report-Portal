package app

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// "No limit" for the longest credential lifetime (ADR 0050 amendment, 2026-12-07): stored as 0, resolved
// like any other explicit value, and a permanent credential is a far-future expires_at, never NULL.

func TestEffectiveMCPTokenExpiryClamps(t *testing.T) {
	t.Parallel()
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		expires string
		maxDays int
		want    string
	}{
		{"no limit keeps the stored expiry", "2026-06-01T00:00:00Z", 0, "2026-06-01T00:00:00Z"},
		{"no limit keeps the sentinel", mcpNeverExpires, 0, mcpNeverExpires},
		{"a never token is cut to created plus the bound", mcpNeverExpires, 90, "2026-04-01T00:00:00Z"},
		{"a shorter own expiry wins over the bound", "2026-01-10T00:00:00Z", 90, "2026-01-10T00:00:00Z"},
		{"a longer own expiry is cut", "2026-12-01T00:00:00Z", 30, "2026-01-31T00:00:00Z"},
	}
	for _, c := range cases {
		if got := effectiveMCPTokenExpiry(mcpInstant(created), c.expires, c.maxDays); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
	if got := effectiveMCPTokenExpiry("garbage", mcpNeverExpires, 90); got > mcpInstant(time.Now()) {
		t.Errorf("an unreadable created_at must read as already ended, got %s", got)
	}
	if !isNeverExpires(mcpNeverExpires) || isNeverExpires("2026-01-01T00:00:00Z") || isNeverExpires("") {
		t.Fatal("isNeverExpires must match the sentinel only")
	}
}

func TestMCPNoLimitPolicyResolvesAsAnExplicitValue(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		child := seedOU(t, e.s.st, e.ou, nil)
		e.setUnit(mcpLevelRead, 0)
		if p := resolveShare(t, e.s.st, child); p.MCPTokenMaxDays.Effective != 0 || !p.MCPTokenMaxDays.Inherited {
			t.Fatalf("a child inherits 0 from its parent: %+v", p.MCPTokenMaxDays)
		}
		e.setOU(child, nil, 7)
		if p := resolveShare(t, e.s.st, child); p.MCPTokenMaxDays.Effective != 7 {
			t.Fatalf("a child's own 7 beats the parent's no limit: %+v", p.MCPTokenMaxDays)
		}
		put := func(body string) int {
			return e.do("admin", "PUT", fmt.Sprintf("/api/admin/mcp/policy/%d", e.ou), body).Code
		}
		if code := put(`{"token_max_days":0}`); code != 200 {
			t.Fatalf("saving no limit = %d", code)
		}
		if code := put(`{"token_max_days":-1}`); code != 400 {
			t.Fatalf("saving -1 = %d", code)
		}
	})
}

func TestMCPNeverExpiresTokenNeedsANoLimitUnit(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelRead, 30)
		wantCode(t, e.create("alice", `{"name":"x","level":"read","never":true}`), 400, "mcp_never_over_policy")

		e.setUnit(mcpLevelRead, 0)
		w := e.create("alice", `{"name":"forever","level":"read","never":true}`)
		wantCode(t, w, 200, "")
		item := decodeMap(t, w)["item"].(map[string]any)
		if item["expires_at"] != mcpNeverExpires || item["never_expires"] != true || item["status"] != "active" {
			t.Fatalf("item = %v", item)
		}
		wantCode(t, e.create("alice", `{"name":"x","level":"read","never":true,"days":5}`), 400, "bad_request")
		// Without never, a no-limit unit still takes an ordinary lifetime, and defaults to 30 days.
		d := decodeMap(t, e.create("alice", `{"name":"d","level":"read"}`))["item"].(map[string]any)
		exp, _ := time.Parse(time.RFC3339, d["expires_at"].(string))
		if time.Until(exp) > 30*24*time.Hour+time.Minute || time.Until(exp) < 29*24*time.Hour {
			t.Errorf("default lifetime in a no-limit unit = %v", d["expires_at"])
		}
		// The audit row says never, not a number of days.
		var sawNever bool
		for _, r := range e.auditRows(AuditMCPTokenCreate) {
			if strings.Contains(r.Detail, `"days":"never"`) {
				sawNever = true
			}
		}
		if !sawNever {
			t.Fatal("the audit detail does not record never")
		}
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE expires_at=?`, mcpNeverExpires); n != 1 {
			t.Fatalf("sentinel rows = %d", n)
		}
	})
}

func TestMCPLoweredBoundClampsAnExistingToken(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelRead, 0)
		raw := decodeMap(t, e.create("alice", `{"name":"forever","level":"read","never":true}`))["token"].(string)
		wantCode(t, e.rpc(raw, "tools/list", nil), 200, "")
		// Eighty days after creation a 90-day bound still allows it; a 60-day bound does not.
		mustExec(t, e.s.st, `UPDATE account_tokens SET created_at=? WHERE token_hash=?`,
			mcpInstant(time.Now().Add(-80*24*time.Hour)), tokenDigest(raw))
		e.setUnit(mcpLevelRead, 90)
		wantCode(t, e.rpc(raw, "tools/list", nil), 200, "")
		e.setUnit(mcpLevelRead, 60)
		if w := e.rpc(raw, "tools/list", nil); w.Code != 401 {
			t.Fatalf("under a lowered bound: %d %s", w.Code, w.Body.String())
		}
		list := decodeMap(t, e.do("alice", "GET", "/api/me/mcp/tokens", ""))["tokens"].([]any)
		if st := list[0].(map[string]any)["status"]; st != "expired" {
			t.Fatalf("status under the lowered bound = %v, want expired", st)
		}
		// Raising it again restores the token: the clamp is applied at use, nothing was rewritten.
		e.setUnit(mcpLevelRead, 0)
		wantCode(t, e.rpc(raw, "tools/list", nil), 200, "")
	})
}

func TestMeCarriesMCPAvailability(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		avail := func() any { return decodeMap(t, e.do("alice", "GET", "/api/me", ""))["mcp_available"] }
		if avail() != true {
			t.Fatal("OU level on, portal on: available")
		}
		e.setUnit(mcpLevelOff, 30)
		if avail() != false {
			t.Fatal("OU off: unavailable")
		}
		e.setUnit(mcpLevelRead, 30)
		if err := e.s.st.SetSetting(setMCPEnabled, "false"); err != nil {
			t.Fatal(err)
		}
		if avail() != false {
			t.Fatal("portal off: unavailable")
		}
	})
}

// Every place that decides "live" follows the clamp: the 20-token cap, the live count, the administrator's
// active filter and the per-unit counts all agree with authentication.
func TestMCPClampedTokensAreNotLiveAnywhere(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelRead, 0)
		for i := 0; i < mcpLiveTokensMax; i++ {
			wantCode(t, e.create("alice", fmt.Sprintf(`{"name":"p%d","level":"read","never":true}`, i)), 200, "")
		}
		wantCode(t, e.create("alice", `{"name":"over","level":"read","never":true}`), 409, "mcp_too_many_tokens")
		// Every token is 40 days old; a 30-day bound ends them all, though none has reached its expires_at.
		mustExec(t, e.s.st, `UPDATE account_tokens SET created_at=? WHERE username='alice'`, mcpInstant(time.Now().Add(-40*24*time.Hour)))
		e.setUnit(mcpLevelRead, 30)
		if n, err := e.s.st.CountLiveAccountTokens("alice", time.Now(), 30, mcpAuthBoth); err != nil || n != 0 {
			t.Fatalf("live count under the bound = %d, %v, want 0", n, err)
		}
		if n, _ := e.s.st.CountLiveAccountTokens("alice", time.Now(), 0, mcpAuthBoth); n != mcpLiveTokensMax {
			t.Fatalf("live count with no bound = %d, want %d", n, mcpLiveTokensMax)
		}
		wantCode(t, e.create("alice", `{"name":"fresh","level":"read","days":5}`), 200, "")

		active := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/tokens?active=1", ""))
		if total := active["total"].(float64); total != 1 {
			t.Fatalf("active filter total = %v, want only the fresh token", total)
		}
		all := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/tokens", ""))
		if total := all["total"].(float64); total != mcpLiveTokensMax+1 {
			t.Fatalf("unfiltered total = %v", total)
		}
		pol := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/policy", ""))
		var live float64 = -1
		for _, g := range pol["groups"].([]any) {
			if m := g.(map[string]any); int64(m["id"].(float64)) == e.ou {
				live = m["live_tokens"].(float64)
			}
		}
		if live != 1 {
			t.Fatalf("unit live count = %v, want 1", live)
		}
	})
}

// OAuth grants have their own sliding window, so the created_at clamp leaves them alone.
func TestMCPCreationClampSparesOAuthCredentials(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelRead, 0)
		raw := e.mint("alice", "read", 5)
		mustExec(t, e.s.st, `UPDATE account_tokens SET kind='oauth', created_at=? WHERE token_hash=?`,
			mcpInstant(time.Now().Add(-100*24*time.Hour)), tokenDigest(raw))
		// A real grant always has a live refresh token, and that is what keeps it live.
		mustExec(t, e.s.st, `INSERT INTO oauth_refresh_tokens(token_hash,account_token_id,expires_at)
			SELECT ?,id,? FROM account_tokens WHERE token_hash=?`, tokenDigest("refresh-of-"+raw), mcpInstant(time.Now().Add(24*time.Hour)), tokenDigest(raw))
		e.setUnit(mcpLevelRead, 30)
		wantCode(t, e.rpc(raw, "tools/list", nil), 200, "")
		list := decodeMap(t, e.do("alice", "GET", "/api/me/mcp/tokens", ""))["tokens"].([]any)
		if st := list[0].(map[string]any)["status"]; st != "active" {
			t.Fatalf("an oauth credential's status = %v, want active", st)
		}
		if n, _ := e.s.st.CountLiveAccountTokens("alice", time.Now(), 30, mcpAuthBoth); n != 1 {
			t.Fatalf("an oauth credential is live, count = %d", n)
		}
		active := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/tokens?active=1", ""))
		if active["total"].(float64) != 1 {
			t.Fatalf("active filter drops the oauth credential: %v", active["total"])
		}
	})
}

func TestMeHidesMCPFromAnAccountHeldAtTheEnrolmentWall(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		if err := e.s.st.SetGroupRequire2FA(e.ou, true); err != nil {
			t.Fatal(err)
		}
		if decodeMap(t, e.do("alice", "GET", "/api/me", ""))["mcp_available"] != false {
			t.Fatal("an account held for 2FA enrolment must not be offered MCP")
		}
		if err := e.s.st.SetGroupRequire2FA(e.ou, false); err != nil {
			t.Fatal(err)
		}
		if decodeMap(t, e.do("alice", "GET", "/api/me", ""))["mcp_available"] != true {
			t.Fatal("available again once the mandate is lifted")
		}
	})
}

// An account whose unit the policy snapshot does not know is bound to one day by the list, and the SQL filter
// must say the same, or the list shows "expired" while the active filter counts the token.
func TestMCPClampedSQLAgreesWithTheListForAnUnknownUnit(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelRead, 0)
		raw := e.mint("bob", "read", 20)
		mustExec(t, e.s.st, `UPDATE account_tokens SET created_at=? WHERE token_hash=?`, mcpInstant(time.Now().Add(-5*24*time.Hour)), tokenDigest(raw))
		mustExec(t, e.s.st, `UPDATE users SET group_id=? WHERE username='bob'`, 987654)
		all := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/tokens", ""))["tokens"].([]any)
		if len(all) != 1 || all[0].(map[string]any)["status"] != "expired" {
			t.Fatalf("the list reads the token as %v, want expired", all)
		}
		if total := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/tokens?active=1", ""))["total"].(float64); total != 0 {
			t.Fatalf("the active filter counts %v tokens, want 0 like the list", total)
		}
	})
}
