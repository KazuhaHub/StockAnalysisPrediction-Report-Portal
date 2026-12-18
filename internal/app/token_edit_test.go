package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// tokenRowByName finds one row of the admin token list.
func tokenRowByName(t *testing.T, e *mcpEnv, name string) map[string]any {
	t.Helper()
	for _, row := range decodeMap(t, e.do("admin", "GET", "/api/admin/tokens", ""))["tokens"].([]any) {
		if r := row.(map[string]any); r["name"] == name {
			return r
		}
	}
	t.Fatalf("no token named %q in the list", name)
	return nil
}

func tokenPath(r map[string]any, suffix string) string {
	return fmt.Sprintf("/api/admin/tokens/%d%s", int64(r["id"].(float64)), suffix)
}

func createGridToken(t *testing.T, e *mcpEnv, name string, scopes ...string) (string, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "scopes": scopes, "expires": "2099-01-01"})
	w := e.do("admin", "POST", "/api/admin/tokens", string(body))
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	return decodeMap(t, w)["token"].(string), tokenRowByName(t, e, name)
}

func TestEditingATokenChangesNameGrantAndExpiryButNotTheSecret(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		name := "edit-" + randToken()[:8]
		secret, row := createGridToken(t, e, name, "reports:read")
		path := tokenPath(row, "")

		w := e.do("admin", "PATCH", path, fmt.Sprintf(`{"name":%q,"scopes":["tracking:write","reports:write"],"expires":"2098-02-03"}`, name+"-b"))
		if w.Code != 200 {
			t.Fatalf("edit: %d %s", w.Code, w.Body.String())
		}
		if _, leaked := decodeMap(t, w)["token"]; leaked {
			t.Fatal("an edit must not return a secret")
		}
		got := tokenRowByName(t, e, name+"-b")
		if got["id"] != row["id"] || got["prefix"] != row["prefix"] || got["scope"] != scopeCustom ||
			fmt.Sprint(got["scopes"]) != "[reports:write tracking:write]" || got["expires"] != "2098-02-03 23:59:59" {
			t.Fatalf("after edit: %v", got)
		}
		// The same secret now ingests, so the grant really changed and the secret did not.
		if w := e.bearer(secret, "POST", "/api/v1/reports", modelIngestBody); w.Code != 200 {
			t.Fatalf("the unchanged secret ingests under the new grant: %d %s", w.Code, w.Body.String())
		}
		if _, total := e.s.st.ListAudit(AuditFilter{Action: AuditTokenUpdate, TargetID: fmt.Sprint(int64(row["id"].(float64)))}); total != 1 {
			t.Fatal("an edit is audited")
		}
	})
}

func TestEditingOnlyTheNameLeavesTheGrantAndExpiryAlone(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		name := "keep-" + randToken()[:8]
		_, row := createGridToken(t, e, name, "reports:read")
		if w := e.do("admin", "PATCH", tokenPath(row, ""), fmt.Sprintf(`{"name":%q}`, name+"-r")); w.Code != 200 {
			t.Fatalf("edit: %d %s", w.Code, w.Body.String())
		}
		got := tokenRowByName(t, e, name+"-r")
		if fmt.Sprint(got["scopes"]) != "[reports:read]" || got["expires"] != row["expires"] {
			t.Fatalf("grant or expiry moved: %v", got)
		}
		// An empty expiry is an explicit "never expires".
		if w := e.do("admin", "PATCH", tokenPath(row, ""), `{"expires":""}`); w.Code != 200 {
			t.Fatalf("clear expiry: %d %s", w.Code, w.Body.String())
		}
		if got := tokenRowByName(t, e, name+"-r"); got["expires"] != "" {
			t.Fatalf("expiry = %v", got["expires"])
		}
	})
}

func TestEditingValidatesScopesAsCreateDoes(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, row := createGridToken(t, e, "val-"+randToken()[:8], "reports:read")
		path := tokenPath(row, "")
		wantCode(t, e.do("admin", "PATCH", path, `{"scopes":["runs:write"]}`), 400, "scope_not_allowed")
		wantCode(t, e.do("admin", "PATCH", path, `{"scopes":[]}`), 400, "invalid_scope")
		wantCode(t, e.do("admin", "PATCH", path, `{"scopes":["bogus:read"]}`), 400, "invalid_scope")
		if got := fmt.Sprint(tokenRowByName(t, e, row["name"].(string))["scopes"]); got != "[reports:read]" {
			t.Fatalf("a refused edit changed the grant: %s", got)
		}
		wantCode(t, e.do("admin", "PATCH", "/api/admin/tokens/999999", `{"name":"x"}`), 404, "")
		wantCode(t, e.do("admin", "POST", "/api/admin/tokens/999999/rotate", ``), 404, "")
	})
}

func TestEditingALegacyTokenLiftsTheWriteOnlyLimit(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		raw := "legacy-edit-" + randToken()
		legacyMachineRow(t, e.s.st, raw, "ingest")
		row := tokenRowByName(t, e, "legacy ingest")
		if row["legacy_write_only"] != true {
			t.Fatalf("setup: %v", row)
		}
		// Even the same grant, saved through the grid, is a re-grant.
		if w := e.do("admin", "PATCH", tokenPath(row, ""), `{"scopes":["reports:write","tracking:write"]}`); w.Code != 200 {
			t.Fatalf("edit: %d %s", w.Code, w.Body.String())
		}
		if scope, _ := scopesOfRow(t, e.s.st, raw); scope != scopeCustom {
			t.Fatalf("scope = %q", scope)
		}
		if got := tokenRowByName(t, e, "legacy ingest"); got["legacy_write_only"] == true {
			t.Fatalf("still flagged: %v", got)
		}
		if w := e.bearer(raw, "GET", "/api/v1/now", ""); w.Code != 200 { // write includes read now
			t.Fatalf("a re-granted token reads: %d %s", w.Code, w.Body.String())
		}
	})
}

func TestEditingANameDoesNotRegrantALegacyToken(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		raw := "legacy-name-" + randToken()
		legacyMachineRow(t, e.s.st, raw, "ingest")
		row := tokenRowByName(t, e, "legacy ingest")
		if w := e.do("admin", "PATCH", tokenPath(row, ""), `{"name":"renamed"}`); w.Code != 200 {
			t.Fatalf("edit: %d %s", w.Code, w.Body.String())
		}
		if scope, _ := scopesOfRow(t, e.s.st, raw); scope != "ingest" {
			t.Fatalf("a rename changed the scope to %q", scope)
		}
	})
}

func TestNotificationPublisherTokensEditNameAndExpiryButNotAGrant(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		if w := e.do("admin", "POST", "/api/admin/tokens", `{"name":"pub","scope":"notify:crm"}`); w.Code != 200 {
			t.Fatalf("create: %d %s", w.Code, w.Body.String())
		}
		row := tokenRowByName(t, e, "pub")
		wantCode(t, e.do("admin", "PATCH", tokenPath(row, ""), `{"scopes":["reports:read"]}`), 400, "notify_grant_fixed")
		if w := e.do("admin", "PATCH", tokenPath(row, ""), `{"name":"pub2","expires":"2099-05-06"}`); w.Code != 200 {
			t.Fatalf("edit: %d %s", w.Code, w.Body.String())
		}
		got := tokenRowByName(t, e, "pub2")
		if got["scope"] != "notify:crm" || got["expires"] != "2099-05-06 23:59:59" {
			t.Fatalf("after edit: %v", got)
		}
	})
}

func TestRotatingATokenIssuesANewSecretAndRevokesTheOld(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		name := "rot-" + randToken()[:8]
		old, row := createGridToken(t, e, name, "reports:write", "tracking:write")
		if w := e.bearer(old, "POST", "/api/v1/reports", modelIngestBody); w.Code != 200 {
			t.Fatalf("setup: %d", w.Code)
		}
		w := e.do("admin", "POST", tokenPath(row, "/rotate"), ``)
		if w.Code != 200 {
			t.Fatalf("rotate: %d %s", w.Code, w.Body.String())
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q", got)
		}
		fresh, _ := decodeMap(t, w)["token"].(string)
		if len(fresh) != 48 || fresh == old {
			t.Fatalf("new secret = %q", fresh)
		}
		if w := e.bearer(old, "POST", "/api/v1/reports", modelIngestBody); w.Code != 401 {
			t.Fatalf("the old secret still works: %d", w.Code)
		}
		if w := e.bearer(fresh, "POST", "/api/v1/reports", modelIngestBody); w.Code != 200 {
			t.Fatalf("the new secret: %d %s", w.Code, w.Body.String())
		}
		got := tokenRowByName(t, e, name)
		if got["id"] != row["id"] || got["prefix"] != fresh[:8] || got["scope"] != row["scope"] ||
			fmt.Sprint(got["scopes"]) != fmt.Sprint(row["scopes"]) || got["expires"] != row["expires"] {
			t.Fatalf("rotate changed more than the secret: %v vs %v", got, row)
		}
		// The new secret is stored hashed, never in the plaintext column.
		var plain *string
		if err := e.s.st.queryRow(`SELECT token FROM api_tokens WHERE token_hash=?`, tokenDigest(fresh)).Scan(&plain); err != nil || plain != nil {
			t.Fatalf("plaintext column = %v (%v)", plain, err)
		}
		// lastUsed resets: the use above was the new secret's, and the old one's was cleared.
		rows, total := e.s.st.ListAudit(AuditFilter{Action: AuditTokenRotate, TargetID: fmt.Sprint(int64(row["id"].(float64)))})
		if total != 1 {
			t.Fatalf("rotate audit rows = %d", total)
		}
		if strings.Contains(fmt.Sprint(rows), fresh) || strings.Contains(fmt.Sprint(rows), old) {
			t.Fatal("a secret reached the audit row")
		}
	})
}

func TestRotatingResetsLastUsedAndKeepsALegacyTokenLegacy(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		raw := "legacy-rot-" + randToken()
		legacyMachineRow(t, e.s.st, raw, "ingest")
		mustExec(t, e.s.st, `UPDATE api_tokens SET last_used_at=? WHERE token_hash=?`, "2026-01-01 00:00:00", tokenDigest(raw))
		row := tokenRowByName(t, e, "legacy ingest")
		w := e.do("admin", "POST", tokenPath(row, "/rotate"), ``)
		if w.Code != 200 {
			t.Fatalf("rotate: %d %s", w.Code, w.Body.String())
		}
		got := tokenRowByName(t, e, "legacy ingest")
		if got["lastUsed"] != "" || got["legacy_write_only"] != true {
			t.Fatalf("after rotate: %v", got)
		}
	})
}

func TestTokenEditAndRotateAreAdminOnly(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, row := createGridToken(t, e, "adm-"+randToken()[:8], "reports:read")
		for _, c := range [][2]string{{"PATCH", tokenPath(row, "")}, {"POST", tokenPath(row, "/rotate")}} {
			if w := e.do("alice", c[0], c[1], `{"name":"x"}`); w.Code != 403 {
				t.Errorf("%s %s as a reader: %d", c[0], c[1], w.Code)
			}
			if w := e.do("", c[0], c[1], ``); w.Code != 401 {
				t.Errorf("%s %s anonymous: %d", c[0], c[1], w.Code)
			}
		}
	})
}

func TestTokenExpiryMustBeEmptyOrATimeInTheStoredFormat(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, row := createGridToken(t, e, "exp-"+randToken()[:8], "reports:read")
		path := tokenPath(row, "")
		for _, bad := range []string{"tomorrow", "2099-13-45", "2099-02-30", "2099-01-01 25:00:00", "2099-1-1", "2099-01-01T10:00:00Z", "99999-01-01"} {
			wantCode(t, e.do("admin", "PATCH", path, fmt.Sprintf(`{"expires":%q}`, bad)), 400, "invalid_expires")
			body, _ := json.Marshal(map[string]any{"name": "bad-exp", "scopes": []string{"reports:read"}, "expires": bad})
			wantCode(t, e.do("admin", "POST", "/api/admin/tokens", string(body)), 400, "invalid_expires")
			body, _ = json.Marshal(map[string]any{"name": "bad-exp", "scope": "query", "expires": bad})
			wantCode(t, e.do("admin", "POST", "/api/admin/tokens", string(body)), 400, "invalid_expires")
		}
		if got := tokenRowByName(t, e, row["name"].(string))["expires"]; got != row["expires"] {
			t.Fatalf("a refused edit changed the expiry: %v", got)
		}
		// A time of day survives, and a date alone means the end of that day.
		if w := e.do("admin", "PATCH", path, `{"expires":"2097-01-01 09:00:00"}`); w.Code != 200 {
			t.Fatalf("edit: %d %s", w.Code, w.Body.String())
		}
		if got := tokenRowByName(t, e, row["name"].(string))["expires"]; got != "2097-01-01 09:00:00" {
			t.Fatalf("expiry = %v", got)
		}
		if w := e.do("admin", "PATCH", path, `{"expires":" 2096-02-03 "}`); w.Code != 200 {
			t.Fatalf("edit: %d %s", w.Code, w.Body.String())
		}
		if got := tokenRowByName(t, e, row["name"].(string))["expires"]; got != "2096-02-03 23:59:59" {
			t.Fatalf("expiry = %v", got)
		}
	})
}

func TestAStoredExpiryThatIsNotATimeNeverKeepsATokenAlive(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		raw := "junk-exp-" + randToken()
		legacyMachineRow(t, e.s.st, raw, "all")
		mustExec(t, e.s.st, `UPDATE api_tokens SET expires_at=? WHERE token_hash=?`, "tomorrow", tokenDigest(raw))
		if w := e.bearer(raw, "GET", "/api/v1/now", ""); w.Code != 401 {
			t.Fatalf("a token whose expiry cannot be read is live: %d", w.Code)
		}
	})
}

func TestTokenCreateAuditTargetsTheTokenID(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		name := "aud-" + randToken()[:8]
		_, row := createGridToken(t, e, name, "reports:read")
		id := fmt.Sprint(int64(row["id"].(float64)))
		rows, total := e.s.st.ListAudit(AuditFilter{Action: AuditTokenCreate, TargetID: id})
		if total != 1 {
			t.Fatalf("create audit rows for target %s = %d", id, total)
		}
		if !strings.Contains(fmt.Sprint(rows[0].Detail), name) {
			t.Fatalf("the name left the detail: %v", rows[0].Detail)
		}
	})
}

func TestEditingOrRotatingATokenThatIsGoneIsNotFoundAndNotAudited(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, row := createGridToken(t, e, "gone-"+randToken()[:8], "reports:read")
		id := int64(row["id"].(float64))
		name := "x"
		if err := e.s.st.UpdateToken(999999, &name, nil, nil); err != errTokenNotFound {
			t.Fatalf("update of a missing row = %v", err)
		}
		if err := e.s.st.RotateToken(999999, "", randToken()); err != errTokenNotFound {
			t.Fatalf("rotate of a missing row = %v", err)
		}
		wantCode(t, e.do("admin", "PATCH", "/api/admin/tokens/999999", `{"name":"x"}`), 404, "")
		wantCode(t, e.do("admin", "POST", "/api/admin/tokens/999999/rotate", ``), 404, "")
		for _, a := range []string{AuditTokenUpdate, AuditTokenRotate} {
			if _, total := e.s.st.ListAudit(AuditFilter{Action: a, TargetID: "999999"}); total != 0 {
				t.Fatalf("%s was audited for a token that does not exist", a)
			}
		}
		_ = id
	})
}

func TestRotationIsACompareAndSwapOnTheCurrentSecret(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		old, row := createGridToken(t, e, "cas-"+randToken()[:8], "reports:write")
		id := int64(row["id"].(float64))
		seen, ok := e.s.st.TokenHash(id)
		if !ok || seen != tokenDigest(old) {
			t.Fatalf("hash = %q %v", seen, ok)
		}
		first, second := randToken(), randToken()
		if err := e.s.st.RotateToken(id, seen, first); err != nil {
			t.Fatalf("first rotate: %v", err)
		}
		// A second rotation that read the same state loses, and its key never becomes valid.
		if err := e.s.st.RotateToken(id, seen, second); err != errTokenChanged {
			t.Fatalf("second rotate = %v", err)
		}
		if w := e.bearer(first, "POST", "/api/v1/reports", modelIngestBody); w.Code != 200 {
			t.Fatalf("the winner's key: %d", w.Code)
		}
		if w := e.bearer(second, "POST", "/api/v1/reports", modelIngestBody); w.Code != 401 {
			t.Fatalf("the loser's key works: %d", w.Code)
		}
	})
}

func TestRotatingAnExpiredTokenAsksForANewExpiryFirst(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		old, row := createGridToken(t, e, "stale-"+randToken()[:8], "reports:write")
		path := tokenPath(row, "")
		mustExec(t, e.s.st, `UPDATE api_tokens SET expires_at=? WHERE token_hash=?`, "2020-01-01 00:00:00", tokenDigest(old))
		wantCode(t, e.do("admin", "POST", path+"/rotate", ``), 409, "token_expired")
		if _, total := e.s.st.ListAudit(AuditFilter{Action: AuditTokenRotate, TargetID: fmt.Sprint(int64(row["id"].(float64)))}); total != 0 {
			t.Fatal("a refused rotation was audited")
		}
		if h, _ := e.s.st.TokenHash(int64(row["id"].(float64))); h != tokenDigest(old) {
			t.Fatal("a refused rotation changed the secret")
		}
		if w := e.do("admin", "PATCH", path, `{"expires":"2099-01-01"}`); w.Code != 200 {
			t.Fatalf("extend: %d", w.Code)
		}
		if w := e.do("admin", "POST", path+"/rotate", ``); w.Code != 200 {
			t.Fatalf("rotate after extending: %d %s", w.Code, w.Body.String())
		}
	})
}
