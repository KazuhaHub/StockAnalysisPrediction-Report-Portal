package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The REST API and MCP share one permission vocabulary, one token store and one audit trail, and are
// separate products with separate switches (ADR 0054, "Separate switches"): a portal switch and an OU level
// each, and a token carries the surfaces it may be used on.

const surfaceSearchPath = "/api/v1/reports?symbol=600519"

// mcpStatus is the status and code of tools/list on /mcp for a token.
func (e *mcpEnv) mcpStatus(tok string) (int, string) {
	e.t.Helper()
	w := e.rpc(tok, "tools/list", map[string]any{})
	code := ""
	if w.Code != http.StatusOK {
		code, _ = decodeMap(e.t, w)["code"].(string)
	}
	return w.Code, code
}

// apiStatus is the status and machine API error code of a read on /api/v1 for a token.
func (e *mcpEnv) apiStatus(tok string) (int, string) {
	e.t.Helper()
	w := e.bearer(tok, "GET", surfaceSearchPath, "")
	if w.Code == http.StatusOK {
		return w.Code, ""
	}
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return w.Code, env.Error.Code
}

func (e *mcpEnv) setAPISwitch(on bool) {
	e.t.Helper()
	if err := e.s.st.SetSetting(setAPIEnabled, fmt.Sprint(on)); err != nil {
		e.t.Fatal(err)
	}
}

// The switch matrix. For an account token on /api/v1 the portal's API switch, the unit's API level and the
// token's surfaces decide; on /mcp the MCP switch, the unit's MCP level and the surfaces do, and nothing of
// the other surface leaks across. A machine token answers to neither switch.
func TestSurfaceSwitchMatrix(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.seedReport("600519", "Matrix report", "", "body")
		e.setUnitAPI("account") // a token for the API is only made where the unit allows it
		tokens := map[string]string{
			"mcp":  e.mintFor("alice", "read", 5, "mcp"),
			"api":  e.mintFor("alice", "read", 5, "api"),
			"both": e.mintFor("alice", "read", 5, "mcp", "api"),
		}
		carries := map[string]map[string]bool{"mcp": {"mcp": true}, "api": {"api": true}, "both": {"mcp": true, "api": true}}
		machine := e.machineToken("reports:read")

		for _, apiOn := range []bool{false, true} {
			for _, apiLevel := range []string{"off", "read", "account"} {
				for name, tok := range tokens {
					e.setAPISwitch(apiOn)
					e.setUnitAPI(apiLevel)
					status, code := e.apiStatus(tok)
					wantStatus, wantCodeV := http.StatusOK, ""
					switch {
					case !apiOn:
						wantStatus, wantCodeV = 403, "access_off"
					case !carries[name]["api"]:
						wantStatus, wantCodeV = 403, "surface_not_allowed"
					case apiLevel == "off":
						wantStatus, wantCodeV = 403, "access_off"
					}
					if status != wantStatus || code != wantCodeV {
						t.Errorf("/api/v1 token=%s switch=%v level=%s: %d %q, want %d %q", name, apiOn, apiLevel, status, code, wantStatus, wantCodeV)
					}
					// The API's switch and level never reach /mcp.
					ms, mc := e.mcpStatus(tok)
					wantMS, wantMC := http.StatusOK, ""
					if !carries[name]["mcp"] {
						wantMS, wantMC = 403, "surface_not_allowed"
					}
					if ms != wantMS || mc != wantMC {
						t.Errorf("/mcp token=%s api switch=%v api level=%s: %d %q, want %d %q", name, apiOn, apiLevel, ms, mc, wantMS, wantMC)
					}
				}
				// A machine token is not an account's access.
				if status, code := e.apiStatus(machine); status != http.StatusOK {
					t.Errorf("machine token switch=%v level=%s: %d %q", apiOn, apiLevel, status, code)
				}
			}
		}

		// The other direction: the MCP level and switch never reach /api/v1.
		e.setAPISwitch(true)
		e.setUnitAPI("account")
		for _, mcpLevel := range []string{"off", "read", "account"} {
			e.setUnitMCP(mcpLevel)
			for name, tok := range tokens {
				ms, mc := e.mcpStatus(tok)
				wantMS, wantMC := http.StatusOK, ""
				switch {
				case !carries[name]["mcp"]:
					wantMS, wantMC = 403, "surface_not_allowed"
				case mcpLevel == "off":
					wantMS, wantMC = 403, "mcp_off"
				}
				if ms != wantMS || mc != wantMC {
					t.Errorf("/mcp token=%s mcp level=%s: %d %q, want %d %q", name, mcpLevel, ms, mc, wantMS, wantMC)
				}
				as, ac := e.apiStatus(tok)
				wantAS, wantAC := http.StatusOK, ""
				if !carries[name]["api"] {
					wantAS, wantAC = 403, "surface_not_allowed"
				}
				if as != wantAS || ac != wantAC {
					t.Errorf("/api/v1 token=%s mcp level=%s: %d %q, want %d %q", name, mcpLevel, as, ac, wantAS, wantAC)
				}
			}
		}
		e.setUnitMCP("account")
		if err := e.s.st.SetSetting(setMCPEnabled, "false"); err != nil {
			t.Fatal(err)
		}
		if status, code := e.apiStatus(tokens["api"]); status != http.StatusOK {
			t.Errorf("the MCP switch off must not reach /api/v1: %d %q", status, code)
		}
		if status, _ := e.apiStatus(tokens["both"]); status != http.StatusOK {
			t.Errorf("the MCP switch off must not reach /api/v1 for a token of both: %d", status)
		}
	})
}

// A read level on the API caps an account token there, whatever its own level or grant, and leaves its MCP
// level alone.
func TestAPILevelCapsAnAccountTokenOnlyOnTheAPI(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnitAPI("account")
		tok := e.mintFor("alice", "account", 5, "mcp", "api")
		e.setUnitAPI("read")
		if w := e.bearer(tok, "POST", "/api/v1/reports", modelIngestBody); w.Code != 403 {
			t.Fatalf("a read API level must refuse a write on /api/v1: %d %s", w.Code, w.Body.String())
		}
		list := decodeMap(t, e.do("alice", "GET", "/api/me/mcp/tokens", ""))["tokens"].([]any)
		row := list[0].(map[string]any)
		if effLevel(row, "api") != "read" || effLevel(row, "mcp") != "account" {
			t.Fatalf("effective = %v, want api read and mcp account", row["effective"])
		}
	})
}

// NULL surfaces is mcp only: that is what every token created before the field was.
func TestNullSurfacesMeansMCPOnly(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.seedReport("600519", "Null surfaces", "", "body")
		// A token that names no surfaces is made for MCP.
		raw := e.mint2("alice", "read", 5)
		if got := e.tokenOf(raw).Surfaces; got != "mcp" {
			t.Fatalf("stored surfaces = %q, want mcp", got)
		}
		// A token from before the field has none stored.
		mustExec(t, e.s.st, `UPDATE account_tokens SET surfaces=NULL WHERE token_hash=?`, tokenDigest(raw))
		if got := e.tokenOf(raw).Surfaces; got != "" {
			t.Fatalf("NULL read as %q", got)
		}
		if status, code := e.mcpStatus(raw); status != 200 {
			t.Fatalf("a NULL-surfaces token must work on /mcp: %d %q", status, code)
		}
		if status, code := e.apiStatus(raw); status != 403 || code != "surface_not_allowed" {
			t.Fatalf("a NULL-surfaces token on /api/v1: %d %q", status, code)
		}
		// The list shows what it is.
		list := decodeMap(t, e.do("alice", "GET", "/api/me/mcp/tokens", ""))["tokens"].([]any)
		for _, row := range list {
			r := row.(map[string]any)
			if fmt.Sprint(r["surfaces"]) != "[mcp]" {
				t.Errorf("listed surfaces = %v, want [mcp]", r["surfaces"])
			}
		}
		// An unreadable stored value carries nothing, never everything.
		mustExec(t, e.s.st, `UPDATE account_tokens SET surfaces='web' WHERE token_hash=?`, tokenDigest(raw))
		if status, _ := e.mcpStatus(raw); status != 403 {
			t.Fatalf("an unreadable surfaces value must not open /mcp: %d", status)
		}
		if status, _ := e.apiStatus(raw); status != 403 {
			t.Fatalf("an unreadable surfaces value must not open /api/v1: %d", status)
		}
	})
}

// mint2 creates a token that names no surfaces.
func (e *mcpEnv) mint2(user, level string, days int) string {
	e.t.Helper()
	return e.mintFor(user, level, days)
}

func TestPersonalTokenCreationValidatesSurfaces(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		create := func(surfaces string) *httptest.ResponseRecorder {
			return e.create("alice", `{"name":"s","level":"read","days":5`+surfaces+`}`)
		}
		for _, bad := range []string{`,"surfaces":[]`, `,"surfaces":["web"]`, `,"surfaces":["api","api"]`, `,"surfaces":["MCP"]`, `,"surfaces":[""]`} {
			wantCode(t, create(bad), 400, "invalid_surface")
		}
		// Each surface the token names must be open for the account.
		e.setUnitAPI("off")
		wantCode(t, create(`,"surfaces":["api"]`), 403, "api_off")
		wantCode(t, create(`,"surfaces":["mcp","api"]`), 403, "api_off")
		wantCode(t, create(`,"surfaces":["mcp"]`), 200, "")
		e.setUnitAPI("account")
		e.setUnitMCP("off")
		wantCode(t, create(`,"surfaces":["mcp"]`), 403, "mcp_off")
		wantCode(t, create(`,"surfaces":["api"]`), 200, "")

		// The lowest level of the surfaces named caps the token's own level and its grant.
		e.setUnitMCP("account")
		e.setUnitAPI("read")
		wantCode(t, e.create("alice", `{"name":"s","level":"account","days":5,"surfaces":["mcp","api"]}`), 403, "mcp_level_over_policy")
		wantCode(t, e.create("alice", `{"name":"s","level":"account","days":5,"surfaces":["mcp"]}`), 200, "")
		wantCode(t, e.create("alice", `{"name":"s","level":"read","days":5,"surfaces":["mcp","api"]}`), 200, "")
		wantCode(t, e.create("alice", `{"name":"s","days":5,"scopes":["runs:write"],"surfaces":["mcp","api"]}`), 403, "mcp_level_over_policy")
		// A canonical order is stored whatever the order sent.
		w := e.create("alice", `{"name":"s","level":"read","days":5,"surfaces":["api","mcp"]}`)
		wantCode(t, w, 200, "")
		item := decodeMap(t, w)["item"].(map[string]any)
		if fmt.Sprint(item["surfaces"]) != "[mcp api]" {
			t.Fatalf("surfaces = %v", item["surfaces"])
		}
		// The creation is audited with its surfaces.
		var seen bool
		for _, r := range e.auditRows(AuditMCPTokenCreate) {
			if strings.Contains(r.Detail, `"surfaces":"mcp,api"`) {
				seen = true
			}
		}
		if !seen {
			t.Fatal("the creation audit row does not name the surfaces")
		}
	})
}

// An OAuth grant is an MCP client's: it is mcp only, whatever is asked or stored.
func TestOAuthTokensAreMCPOnly(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.seedReport("600519", "OAuth surfaces", "", "body")
		_, tok := e.connect("alice", "read")
		if status, code := e.mcpStatus(tok.Access); status != 200 {
			t.Fatalf("an OAuth token on /mcp: %d %q", status, code)
		}
		if status, code := e.apiStatus(tok.Access); status != 403 || code != "surface_not_allowed" {
			t.Fatalf("an OAuth token on /api/v1: %d %q", status, code)
		}
		// Even a row that somehow names the API is read as mcp only.
		mustExec(t, e.s.st, `UPDATE account_tokens SET surfaces='mcp,api' WHERE token_hash=?`, tokenDigest(tok.Access))
		if status, code := e.apiStatus(tok.Access); status != 403 || code != "surface_not_allowed" {
			t.Fatalf("an OAuth token naming the API on /api/v1: %d %q", status, code)
		}
		// The store refuses to write one.
		for _, surfaces := range []string{"api", "mcp,api"} {
			raw, hash, prefix, err := newMCPToken()
			if err != nil {
				t.Fatal(err)
			}
			_ = raw
			grant := AccountToken{Username: "alice", Name: "x", Prefix: prefix, Level: "read", ClientID: "c", CreatedAt: mcpInstant(time.Now()), ExpiresAt: mcpInstant(time.Now().Add(time.Hour)), Surfaces: surfaces}
			if _, _, err := e.s.st.CreateOAuthGrant(grant, hash, tokenDigest("r"+raw), mcpInstant(time.Now().Add(2*time.Hour)), time.Now(), 20, 30, mcpAuthBoth); err != errOAuthSurface {
				t.Errorf("surfaces=%q: err = %v, want errOAuthSurface", surfaces, err)
			}
		}
		// A grant made through the flow stores NULL.
		_, tok2 := e.connect("bob", "read")
		if got := e.tokenOf(tok2.Access).Surfaces; got != "" {
			t.Errorf("an OAuth grant stored surfaces %q, want NULL", got)
		}
	})
}

// Each level resolves like mcp_access: NULL inherits, the root is off, a corrupt value is off.
func TestAPIAccessOUPolicyInheritsAndFailsClosed(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		def := e.s.st.DefaultGroupID()
		parent := seedOU(t, e.s.st, def, nil)
		child := seedOU(t, e.s.st, parent, nil)
		mustExec(t, e.s.st, `UPDATE user_groups SET api_access=NULL WHERE id IN (?,?)`, parent, child)
		if p := resolveShare(t, e.s.st, child); p.APIAccess.Effective != "off" || p.APIAccess.Own != nil {
			t.Fatalf("nothing set: %+v, want off", p.APIAccess)
		}
		mustExec(t, e.s.st, `UPDATE user_groups SET api_access='read' WHERE id=?`, parent)
		if p := resolveShare(t, e.s.st, child); p.APIAccess.Effective != "read" || !p.APIAccess.Inherited || p.APIAccess.SourceOU != parent {
			t.Fatalf("inherit: %+v", p.APIAccess)
		}
		// The two levels are independent.
		mustExec(t, e.s.st, `UPDATE user_groups SET mcp_access='account' WHERE id=?`, parent)
		p := resolveShare(t, e.s.st, child)
		if p.MCPAccess.Effective != "account" || p.APIAccess.Effective != "read" {
			t.Fatalf("mcp %q api %q", p.MCPAccess.Effective, p.APIAccess.Effective)
		}
		mustExec(t, e.s.st, `UPDATE user_groups SET api_access='bogus' WHERE id=?`, child)
		if p := resolveShare(t, e.s.st, child); p.APIAccess.Effective != "off" || p.APIAccess.Own == nil {
			t.Fatalf("a corrupt value must read off, not inherit: %+v", p.APIAccess)
		}
		if got := scalar[string](t, e.s.st, `SELECT api_access FROM user_groups WHERE id=?`, def); got != "off" {
			t.Fatalf("the Default OU holds %q, want an explicit off", got)
		}
	})
}

func TestAdminOUPolicySavesTheAPILevel(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		def := e.s.st.DefaultGroupID()
		child := seedOU(t, e.s.st, e.ou, nil)
		put := func(ou int64, body string) *httptest.ResponseRecorder {
			return e.do("admin", "PUT", fmt.Sprintf("/api/admin/mcp/policy/%d", ou), body)
		}
		wantCode(t, put(child, `{"api_access":"bogus"}`), 400, "api_access_value")
		wantCode(t, put(child, `{"api_access":3}`), 400, "api_access_value")
		wantCode(t, put(def, `{"api_access":null}`), 400, "default_cannot_inherit")
		w := put(child, `{"api_access":"read"}`)
		wantCode(t, w, 200, "")
		g := decodeMap(t, w)["group"].(map[string]any)
		api := g["api_access"].(map[string]any)
		if api["effective"] != "read" || api["own"] != "read" {
			t.Fatalf("api_access = %v", api)
		}
		if acc := g["access"].(map[string]any); acc["own"] != nil || acc["effective"] != "account" {
			t.Fatalf("the MCP level changed with the API level: %v", acc)
		}
		var detail string
		for _, r := range e.auditRows(AuditGroupChange) {
			if r.TargetID == itoa64(child) && strings.Contains(r.Detail, `"field":"api_access"`) {
				detail = r.Detail
			}
		}
		if !strings.Contains(detail, `"to":"read"`) {
			t.Fatalf("the change was not audited: %q", detail)
		}
		n := len(e.auditRows(AuditGroupChange))
		wantCode(t, put(child, `{"api_access":"read"}`), 200, "")
		if len(e.auditRows(AuditGroupChange)) != n {
			t.Fatal("a no-op save wrote an audit row")
		}
		wantCode(t, put(child, `{"api_access":null}`), 200, "")
		if p := resolveShare(t, e.s.st, child); p.APIAccess.Own != nil {
			t.Fatalf("null did not inherit: %+v", p.APIAccess)
		}
		// The list carries it for every unit.
		list := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/policy", ""))["groups"].([]any)
		for _, row := range list {
			if _, ok := row.(map[string]any)["api_access"]; !ok {
				t.Fatalf("a unit without api_access: %v", row)
			}
		}
	})
}

func TestAPISwitchIsOffByDefaultAndSavedOnItsOwn(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		if err := e.s.st.DeleteSetting(setAPIEnabled); err != nil {
			t.Fatal(err)
		}
		if e.s.apiEnabled() {
			t.Fatal("a portal that never set the API switch must have it off")
		}
		got := decodeMap(t, e.do("admin", "GET", "/api/admin/mcp/settings", ""))
		if got["api_enabled"] != false || got["enabled"] != true {
			t.Fatalf("settings = %v", got)
		}
		wantCode(t, e.do("admin", "PUT", "/api/admin/mcp/settings", `{}`), 400, "bad_request")
		wantCode(t, e.do("admin", "PUT", "/api/admin/mcp/settings", `{"api_enabled":true}`), 200, "")
		if !e.s.apiEnabled() || !e.s.mcpEnabled() {
			t.Fatalf("api %v mcp %v: saving one switch must leave the other alone", e.s.apiEnabled(), e.s.mcpEnabled())
		}
		var seen bool
		for _, r := range e.auditRows(AuditPolicyChange) {
			if strings.Contains(r.Detail, setAPIEnabled) {
				seen = true
			}
		}
		if !seen {
			t.Fatal("the API switch change was not audited")
		}
		wantCode(t, e.do("admin", "PUT", "/api/admin/mcp/settings", `{"enabled":false}`), 200, "")
		if !e.s.apiEnabled() || e.s.mcpEnabled() {
			t.Fatalf("api %v mcp %v", e.s.apiEnabled(), e.s.mcpEnabled())
		}
	})
}

func TestMeReportsAPIAvailableAndMCPAvailableIndependently(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		avail := func() (api, mcp any) {
			m := decodeMap(t, e.do("alice", "GET", "/api/me", ""))
			return m["api_available"], m["mcp_available"]
		}
		check := func(when string, wantAPI, wantMCP bool) {
			t.Helper()
			if api, mcp := avail(); api != wantAPI || mcp != wantMCP {
				t.Errorf("%s: api_available=%v mcp_available=%v, want %v %v", when, api, mcp, wantAPI, wantMCP)
			}
		}
		e.setUnitAPI("account")
		check("both on", true, true)
		e.setAPISwitch(false)
		check("API switch off", false, true)
		e.setAPISwitch(true)
		e.setUnitAPI("off")
		check("API level off", false, true)
		e.setUnitAPI("read")
		check("API level read", true, true)
		e.setUnitMCP("off")
		check("MCP level off", true, false)
		e.setUnitMCP("account")
		// Personal tokens are the only way an API caller signs in.
		e.setMethods("oauth")
		check("personal tokens off", false, true)
		e.setMethods("both")
		check("methods back", true, true)
		if err := e.s.st.SetSetting(setMCPEnabled, "false"); err != nil {
			t.Fatal(err)
		}
		check("MCP switch off", true, false)
	})
}

// /api/scopes describes each surface for the account, so a form offers what a token for that surface may hold.
func TestScopesDescribesEachSurface(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnitMCP("account")
		e.setUnitAPI("read")
		acct := decodeMap(t, e.do("alice", "GET", "/api/scopes", ""))["account"].(map[string]any)
		if acct["level"] != "account" {
			t.Fatalf("the top level is /mcp: %v", acct["level"])
		}
		api := acct["api"].(map[string]any)
		if api["level"] != "read" || api["enabled"] != true {
			t.Fatalf("api = %v", api)
		}
		for _, sc := range api["grantable"].([]any) {
			if strings.HasSuffix(sc.(string), ":write") {
				t.Errorf("a read API level offers %v", sc)
			}
		}
		e.setAPISwitch(false)
		e.setUnitAPI("off")
		api = decodeMap(t, e.do("alice", "GET", "/api/scopes", ""))["account"].(map[string]any)["api"].(map[string]any)
		if api["level"] != "off" || api["enabled"] != false || len(api["grantable"].([]any)) != 0 {
			t.Fatalf("api = %v", api)
		}
	})
}

// Step 0034's two new columns: added idempotently, nullable, never back-filled, and caught when missing.
func TestStep0034AddsSurfaceAndAPIAccessColumns(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	m := migration0034()
	for _, c := range []colRef{{"account_tokens", "surfaces"}, {"user_groups", "api_access"}} {
		if !st.columnExists(c.table, c.name) {
			t.Fatalf("%s.%s missing on a fresh store", c.table, c.name)
		}
	}
	// A database from before the step: no columns, no ledger row.
	mustExec(t, st, `ALTER TABLE account_tokens DROP COLUMN surfaces`)
	mustExec(t, st, `ALTER TABLE user_groups DROP COLUMN api_access`)
	if err := m.verify(st.poolExec()); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("verify did not catch a missing column: %v", err)
	}
	mustExec(t, st, `ALTER TABLE user_groups ADD COLUMN api_access TEXT`)
	if err := m.verify(st.poolExec()); err == nil || !strings.Contains(err.Error(), "account_tokens.surfaces") {
		t.Fatalf("verify did not name the missing surfaces column: %v", err)
	}
	for i := 0; i < 2; i++ { // the second run is the crash-recovery re-run
		if err := m.up(st.poolExec()); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatal(err)
	}
	// No back-fill: the existing OUs and tokens hold NULL, which is the intended meaning.
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_groups WHERE api_access IS NOT NULL`); n != 0 {
		t.Fatalf("the step wrote api_access into %d OUs", n)
	}
	// A NOT NULL column would refuse every credential and OU written without a value.
	mustExec(t, st, `ALTER TABLE account_tokens DROP COLUMN surfaces`)
	mustExec(t, st, `ALTER TABLE account_tokens ADD COLUMN surfaces TEXT NOT NULL DEFAULT ''`)
	if err := m.verify(st.poolExec()); err == nil || !strings.Contains(err.Error(), "nullable") {
		t.Fatalf("verify accepted a NOT NULL surfaces column: %v", err)
	}
}

func TestPostgresStep0034AddsSurfaceAndAPIAccessColumns(t *testing.T) {
	t.Parallel()
	st := pgStore(t)
	m := migration0034()
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := m.up(st.poolExec()); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	for _, c := range []colRef{{"account_tokens", "surfaces"}, {"user_groups", "api_access"}} {
		var typ, nullable string
		if err := st.queryRow(`SELECT data_type,is_nullable FROM information_schema.columns WHERE table_schema='public' AND table_name=? AND column_name=?`, c.table, c.name).Scan(&typ, &nullable); err != nil {
			t.Fatalf("%s.%s: %v", c.table, c.name, err)
		}
		if typ != "text" || nullable != "YES" {
			t.Errorf("%s.%s is %s nullable=%s", c.table, c.name, typ, nullable)
		}
	}
}

func TestSurfaceSetParsing(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"mcp": "mcp", "api": "api", "api,mcp": "mcp,api"} {
		set, err := parseSurfaceList(strings.Split(in, ","))
		if err != nil || set.String() != want {
			t.Errorf("%q -> %q %v, want %q", in, set.String(), err, want)
		}
	}
	for _, bad := range [][]string{nil, {}, {"web"}, {"api", "api"}, {""}, {"API"}} {
		if _, err := parseSurfaceList(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if !(AccountToken{}).Carries("mcp") || (AccountToken{}).Carries("api") {
		t.Error("a token with no stored surfaces must carry mcp and only mcp")
	}
	if (AccountToken{Kind: mcpKindOAuth, Surfaces: "api"}).Carries("api") {
		t.Error("an OAuth token must never carry the API")
	}
}
