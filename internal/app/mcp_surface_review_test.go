package app

import (
	"encoding/json"
	"fmt"
	"testing"
)

// effLevel and effScopes read one surface of a token's effective grant.
func effLevel(row map[string]any, surface string) any {
	m, _ := row["effective"].(map[string]any)
	g, _ := m[surface].(map[string]any)
	return g["level"]
}

func effScopes(row map[string]any, surface string) any {
	m, _ := row["effective"].(map[string]any)
	g, _ := m[surface].(map[string]any)
	return g["scopes"]
}

// A token is created only for surfaces whose portal switch is on, the same refusal the unit level gives.
func TestTokenCreationChecksThePortalSwitchOfEverySurface(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelAccount, 30, mcpLevelAccount)
		e.setAPISwitch(false)
		for _, surfaces := range [][]string{{"api"}, {"mcp", "api"}} {
			body, _ := json.Marshal(map[string]any{"name": "t", "level": "read", "days": 5, "surfaces": surfaces})
			wantCode(t, e.create("alice", string(body)), 403, "api_off")
		}
		if w := e.create("alice", `{"name":"t","level":"read","days":5,"surfaces":["mcp"]}`); w.Code != 200 {
			t.Fatalf("an mcp token with the API switch off: %d %s", w.Code, w.Body.String())
		}
		e.setAPISwitch(true)
		if err := e.s.st.SetSetting(setMCPEnabled, "false"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.s.st.SetSetting(setMCPEnabled, "true") })
		for _, surfaces := range [][]string{{"mcp"}, {"mcp", "api"}} {
			body, _ := json.Marshal(map[string]any{"name": "t", "level": "read", "days": 5, "surfaces": surfaces})
			wantCode(t, e.create("alice", string(body)), 403, "mcp_off")
		}
		if w := e.create("alice", `{"name":"t","level":"read","days":5,"surfaces":["api"]}`); w.Code != 200 {
			t.Fatalf("an api token with the MCP switch off: %d %s", w.Code, w.Body.String())
		}
	})
}

// A call on the surface a token was not made for must not reveal anything the account state hides: the
// account checks and the token's rate limit come first.
func TestWrongSurfaceRefusalComesAfterAccountChecksAndRateLimit(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnit(mcpLevelAccount, 30, mcpLevelAccount)
		tok := e.mintFor("alice", "read", 5, "mcp")
		wantWrong := func(label string) {
			t.Helper()
			if code, c := e.apiStatus(tok); code != 403 || c != "surface_not_allowed" {
				t.Fatalf("%s: a live token on the other surface = %d %q", label, code, c)
			}
		}
		wantInvalid := func(label string) {
			t.Helper()
			if code, c := e.apiStatus(tok); code != 401 || c != "unauthorized" {
				t.Fatalf("%s: want 401 unauthorized on the wrong surface, got %d %q", label, code, c)
			}
			if code, c := e.mcpStatus(tok); code != 401 || c != "invalid_token" {
				t.Fatalf("%s: want 401 invalid_token on its own surface, got %d %q", label, code, c)
			}
		}
		wantWrong("live")

		mustExec(t, e.s.st, `UPDATE users SET active=0 WHERE username='alice'`)
		wantInvalid("disabled account")
		mustExec(t, e.s.st, `UPDATE users SET active=1 WHERE username='alice'`)
		wantWrong("re-enabled")

		mustExec(t, e.s.st, `UPDATE users SET expires_at='2000-01-01' WHERE username='alice'`)
		wantInvalid("expired account")
		mustExec(t, e.s.st, `UPDATE users SET expires_at='' WHERE username='alice'`)

		e.setMethods("oauth")
		wantInvalid("personal tokens switched off")
		e.setMethods(nil)
		wantWrong("methods restored")

		// The wrong-surface call counts against the token's own rate limit (a fresh token, so the calls above
		// do not count).
		e.s.mcpRatePerMin = 2
		tok = e.mintFor("alice", "read", 5, "mcp")
		wantWrong("first")
		wantWrong("second")
		if code, c := e.apiStatus(tok); code != 429 || c != "rate_limited" {
			t.Fatalf("a third wrong-surface call = %d %q, want 429 rate_limited", code, c)
		}
	})
}

// The effective grant is per surface: one surface's level and scopes are never the max or union of both.
func TestEffectiveGrantIsPerSurface(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setRole("alice", "operator")
		e.setUnit(mcpLevelAccount, 30, mcpLevelAccount)
		body := `{"name":"both","level":"account","scopes":["reports:read","runs:write"],"days":5,"surfaces":["mcp","api"]}`
		wantCode(t, e.create("alice", body), 200, "")
		e.setUnitAPI(mcpLevelRead) // the unit narrows the API afterwards
		mcpOnly := `{"name":"mcp only","level":"read","scopes":["reports:read"],"days":5}`
		wantCode(t, e.create("alice", mcpOnly), 200, "")
		list := decodeMap(t, e.do("alice", "GET", "/api/me/mcp/tokens", ""))["tokens"].([]any)
		byName := map[string]map[string]any{}
		for _, it := range list {
			m := it.(map[string]any)
			byName[m["name"].(string)] = m
		}
		both := byName["both"]
		if effLevel(both, "mcp") != "account" || effLevel(both, "api") != "read" {
			t.Fatalf("levels = %v", both["effective"])
		}
		if got := fmt.Sprint(effScopes(both, "mcp")); got != "[reports:read runs:write]" {
			t.Fatalf("mcp scopes = %s", got)
		}
		if got := fmt.Sprint(effScopes(both, "api")); got != "[reports:read runs:read]" {
			t.Fatalf("api scopes = %s, a read level on the API holds no write", got)
		}
		only := byName["mcp only"]["effective"].(map[string]any)
		if _, ok := only["api"]; ok || len(only) != 1 {
			t.Fatalf("an mcp-only token reports %v", only)
		}
		for _, k := range []string{"effective_level", "effective_levels", "effective_scopes"} {
			if _, ok := both[k]; ok {
				t.Fatalf("the folded field %q is still returned", k)
			}
		}
	})
}

// A unit level that opens MCP only leaves /api/v1 refused, even for a token made for both surfaces by an
// account whose unit later changed: the helper that sets the MCP level does not touch the API level.
func TestMCPOnlyUnitLevelLeavesTheAPIRefused(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.seedReport("600519", "Leak check", "", "body")
		e.setUnit(mcpLevelAccount, 30, mcpLevelAccount)
		tok := e.mintFor("alice", "account", 5, "mcp", "api")
		e.setUnit(mcpLevelAccount, 30, mcpLevelOff)
		if status, _ := e.mcpStatus(tok); status != 200 {
			t.Fatalf("MCP must stay open: %d", status)
		}
		if status, code := e.apiStatus(tok); status != 403 || code != "access_off" {
			t.Fatalf("an MCP-only unit on /api/v1: %d %q, want 403 access_off", status, code)
		}
		wantCode(t, e.create("alice", `{"name":"x","level":"read","days":5,"surfaces":["api"]}`), 403, "api_off")
		// The default helper call leaves the API level where it was.
		e.setUnit(mcpLevelRead, 30)
		pol, err := e.s.mcpPolicyFor("alice")
		if err != nil || pol.APIAccess != mcpLevelOff || pol.Access != mcpLevelRead {
			t.Fatalf("after setUnit(read): mcp %q api %q (%v), want read and off", pol.Access, pol.APIAccess, err)
		}
	})
}
