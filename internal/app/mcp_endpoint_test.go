package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The /mcp endpoint (ADR 0050, tests 1 to 7, 10 and 11 of its list): authentication and its refusals, the
// tool list, the read scope of the account behind a credential and the paging of a long report.

var mcpReadTools = []string{"find_symbol", "get_report", "now", "search_reports", "stock_timeline"}

func sortedNames(names []string) []string {
	out := slices.Clone(names)
	slices.Sort(out)
	return out
}

// 1. Without credentials POST /mcp answers 401 with the authorization challenge, never the SPA; GET answers
// 405; with the portal-wide switch off both answer 404.
func TestMCPEndpointRefusesTheAnonymousAndTheWrongMethod(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		w := e.rpc("", "tools/list", map[string]any{})
		wantCode(t, w, 401, "unauthorized")
		if ch := w.Header().Get("WWW-Authenticate"); !strings.HasPrefix(ch, "Bearer") {
			t.Fatalf("WWW-Authenticate = %q, want a Bearer challenge", ch)
		}
		if strings.Contains(w.Body.String(), "<html") || strings.Contains(w.Body.String(), "<!doctype") {
			t.Fatal("the SPA shell answered /mcp")
		}
		for _, bad := range []string{"rpm_notarealtoken", "garbage", "Basic abc"} {
			req := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
			req.Header.Set("Authorization", bad)
			rec := httptest.NewRecorder()
			e.mux.ServeHTTP(rec, req)
			if rec.Code != 401 || rec.Header().Get("WWW-Authenticate") == "" {
				t.Errorf("Authorization %q → %d, want 401 with a challenge", bad, rec.Code)
			}
		}
		tok := e.mint("alice", "read", 5)
		for _, m := range []string{"GET", "PUT", "DELETE", "PATCH"} {
			req := httptest.NewRequest(m, "/mcp", nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			rec := httptest.NewRecorder()
			e.mux.ServeHTTP(rec, req)
			if rec.Code != 405 || rec.Header().Get("Allow") != "POST" {
				t.Errorf("%s /mcp → %d (Allow %q), want 405 with Allow: POST", m, rec.Code, rec.Header().Get("Allow"))
			}
			if rec.Header().Get("Content-Type") == "text/event-stream" {
				t.Errorf("%s /mcp opened a stream", m)
			}
		}

		// With the portal-wide switch off, both answer 404 like an unrouted path, whatever the credential.
		if err := e.s.st.SetSetting(setMCPEnabled, "false"); err != nil {
			t.Fatal(err)
		}
		wantNotFound(t, e.rpc("", "tools/list", nil))
		wantNotFound(t, e.rpc(tok, "tools/list", nil))
		req := httptest.NewRequest("GET", "/mcp", nil)
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if rec.Code != 404 {
			t.Errorf("GET /mcp with the switch off → %d, want 404", rec.Code)
		}
		// And it answers the same as a path nothing is registered at.
		unrouted := httptest.NewRecorder()
		e.mux.ServeHTTP(unrouted, httptest.NewRequest("GET", "/api/no-such-endpoint", nil))
		if unrouted.Code != 404 {
			t.Fatalf("the unrouted reference answers %d", unrouted.Code)
		}
		// Switching back on restores the credential: nothing was lost.
		if err := e.s.st.SetSetting(setMCPEnabled, "true"); err != nil {
			t.Fatal(err)
		}
		if w := e.rpc(tok, "tools/list", map[string]any{}); w.Code != 200 {
			t.Fatalf("after switching on again: %d", w.Code)
		}
	})
}

func TestMCPEndpointDefaultsToOffOnAFreshPortal(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok := e.mint("alice", "read", 5)
	if err := e.s.st.DeleteSetting(setMCPEnabled); err != nil {
		t.Fatal(err)
	}
	wantNotFound(t, e.rpc(tok, "tools/list", nil))
}

// 7 (revised by ADR 0054). A machine token is accepted on /mcp and lists the tools its grant covers; a value
// made to look like an account credential is still looked up as one, so a machine token cannot pass as an
// account's, and neither a session cookie nor an app-bridge token opens the endpoint.
func TestMCPEndpointAcceptsMachineTokensForTheirGrant(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		for _, scope := range []string{"all", "ingest", "query"} {
			raw := "machine-" + scope + "-" + fmt.Sprint(time.Now().UnixNano())
			if err := e.s.st.CreateToken(raw, "machine "+scope, scope, ""); err != nil {
				t.Fatal(err)
			}
			if !e.s.st.TokenValid(raw, scope) {
				t.Fatalf("the %s machine token is not valid on the machine API: the test proves nothing", scope)
			}
			// Each of the three covers reports:read, so each lists the five read tools and nothing else.
			if got := sortedNames(e.toolNames(raw)); !slices.Equal(got, mcpReadTools) {
				t.Errorf("the %s machine token sees %v, want %v", scope, got, mcpReadTools)
			}
			// Even a machine token made to look like an account credential finds no account row.
			disguised := "rpm_" + strings.Repeat("A", 43)
			if err := e.s.st.CreateToken(disguised, "disguised "+scope, scope, ""); err != nil {
				t.Fatal(err)
			}
			wantCode(t, e.rpc(disguised, "tools/list", map[string]any{}), 401, "invalid_token")
			e.s.st.exec(`DELETE FROM api_tokens WHERE token_hash=?`, tokenDigest(disguised))
		}
		// A session cookie opens nothing here.
		req := sessionForPath(t, e.s, "alice", "", "/mcp")
		req.Method = "POST"
		req.Body = nil
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if rec.Code != 401 {
			t.Fatalf("a session cookie on /mcp → %d, want 401", rec.Code)
		}
	})
}

// 2. tools/list for a credential returns exactly the five read tools, each with a strict input schema.
func TestMCPToolsListIsTheFiveReadToolsWithStrictSchemas(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		for _, level := range []string{"read", "account"} {
			tok := e.mint("alice", level, 5)
			if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, mcpReadTools) {
				t.Fatalf("%s credential sees %v, want exactly %v", level, got, mcpReadTools)
			}
		}
		w := e.rpc(e.mint("alice", "read", 5), "tools/list", map[string]any{})
		var res struct {
			Tools []struct {
				Name        string
				Description string
				InputSchema map[string]any `json:"inputSchema"`
				Annotations map[string]any
			}
		}
		if err := json.Unmarshal(decodeRPC(t, w).Result, &res); err != nil {
			t.Fatal(err)
		}
		for _, tl := range res.Tools {
			if tl.InputSchema["type"] != "object" {
				t.Errorf("%s: input schema type = %v", tl.Name, tl.InputSchema["type"])
			}
			ap, present := tl.InputSchema["additionalProperties"]
			if !present || ap != false {
				t.Errorf("%s: additionalProperties = %v, want false (a strict schema refuses unknown fields)", tl.Name, ap)
			}
			if tl.Description == "" {
				t.Errorf("%s has no description", tl.Name)
			}
			if tl.Annotations["readOnlyHint"] != true {
				t.Errorf("%s is not marked read-only", tl.Name)
			}
		}
		// No tool may mutate anything at this level: no name suggests a write.
		for _, tl := range res.Tools {
			for _, w := range []string{"start_", "cancel_", "create_", "delete_", "edit_", "revoke_", "set_"} {
				if strings.HasPrefix(tl.Name, w) {
					t.Errorf("a write tool %s is listed for a read credential", tl.Name)
				}
			}
		}
	})
}

func TestMCPToolsRefuseUnknownFieldsAndOutOfRangeValues(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok := e.mint("alice", "read", 5)
	for _, c := range []struct {
		tool string
		args any
	}{
		{"now", map[string]any{"extra": 1}},
		{"search_reports", map[string]any{"symbol": "600519", "sneaky": true}},
		{"search_reports", map[string]any{"symbol": "600519", "limit": 51}},
		{"search_reports", map[string]any{"symbol": "600519", "limit": 0}},
		{"search_reports", map[string]any{"since": "yesterday"}},
		{"search_reports", map[string]any{"query": strings.Repeat("x", 101)}},
		{"get_report", map[string]any{"id": 0}},
		{"get_report", map[string]any{"id": "1"}},
		{"get_report", map[string]any{"id": 1, "admin": true}},
		{"stock_timeline", map[string]any{"symbol": ""}},
		{"find_symbol", map[string]any{"query": ""}},
		{"find_symbol", map[string]any{"query": "a", "limit": 31}},
	} {
		if res := e.call(tok, c.tool, c.args); !res.IsError {
			t.Errorf("%s %v was accepted: %s", c.tool, c.args, res.text())
		}
	}
	// A tool that does not exist is refused, not ignored.
	if res := e.call(tok, "start_run", map[string]any{}); !res.IsError {
		t.Error("an unlisted tool was run")
	}
	// A search with no filter at all is refused rather than listing the library.
	if res := e.call(tok, "search_reports", map[string]any{}); !res.IsError {
		t.Errorf("an unfiltered search was run: %s", res.text())
	}
}

func TestMCPReadToolsAnswer(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		sym := fmt.Sprintf("6%05d", time.Now().UnixNano()%100000)
		id := e.seedReport(sym, "Alpha "+sym, "", "# heading\nbody text")
		internal := e.seedReportOfType(sym, "plumbing", "公司基础快照")
		tok := e.mint("alice", "read", 5)

		var now mcpNowOut
		e.callOK(tok, "now", map[string]any{}, &now)
		if _, err := time.Parse(time.RFC3339, now.UTC); err != nil || len(now.Date) != 10 || now.TZ == "" {
			t.Errorf("now = %+v", now)
		}

		var found mcpSearchOut
		e.callOK(tok, "search_reports", map[string]any{"symbol": sym}, &found)
		if len(found.Items) != 1 || found.Items[0].ID != id || found.Items[0].Title != "Alpha "+sym || found.Items[0].Date != "2026-12-01" {
			t.Fatalf("search = %+v (the internal report %d must not be listed)", found, internal)
		}
		raw := e.call(tok, "search_reports", map[string]any{"symbol": sym}).text()
		if strings.Contains(raw, "body text") {
			t.Error("a search returned a report body")
		}
		e.callOK(tok, "search_reports", map[string]any{"query": "Alpha " + sym, "since": "2026-12-01", "until": "2026-12-01", "type": "note", "kind": "alpha"}, &found)
		if len(found.Items) != 1 {
			t.Errorf("combined filters = %+v", found)
		}
		e.callOK(tok, "search_reports", map[string]any{"symbol": sym, "since": "2026-12-02"}, &found)
		if len(found.Items) != 0 || found.Total != 0 {
			t.Errorf("a later window matched: %+v", found)
		}

		var rep mcpGetReportOut
		e.callOK(tok, "get_report", map[string]any{"id": id}, &rep)
		if rep.ID != id || rep.Body != "# heading\nbody text" || rep.NextCursor != "" || rep.Symbol != sym || rep.Type != "note" {
			t.Fatalf("report = %+v", rep)
		}
		// An internal report, a missing one and a nonsense id are the same "not found".
		for _, bad := range []int64{internal, 99999999} {
			if res := e.call(tok, "get_report", map[string]any{"id": bad}); !res.IsError || !strings.Contains(res.text(), "not found") {
				t.Errorf("get_report %d = %v %s", bad, res.IsError, res.text())
			}
		}

		var tl mcpTimelineOut
		e.callOK(tok, "stock_timeline", map[string]any{"symbol": sym}, &tl)
		if tl.Symbol != sym || len(tl.Days) != 1 || tl.Days[0].Date != "2026-12-01" || len(tl.Days[0].Reports) != 1 || tl.Days[0].Reports[0].ID != id {
			t.Fatalf("timeline = %+v (the internal report must not appear)", tl)
		}
		if res := e.call(tok, "stock_timeline", map[string]any{"symbol": "000000"}); !res.IsError {
			t.Error("the timeline of a stock with no reports succeeded")
		}

		var syms mcpFindSymbolOut
		e.callOK(tok, "find_symbol", map[string]any{"query": sym[:5]}, &syms)
		var hit bool
		for _, s := range syms.Items {
			hit = hit || (s.Symbol == sym && s.Reports >= 1)
		}
		if !hit {
			t.Errorf("find_symbol %q = %+v", sym[:5], syms)
		}
		// Reading a body is audited like the browser's, naming the credential's route.
		var read int
		for _, r := range e.auditRows(AuditReportRead) {
			if r.Actor == "alice" && r.TargetID == itoa64(id) && strings.Contains(r.Detail, `"via":"mcp"`) {
				read++
			}
		}
		if read != 1 {
			t.Errorf("%d report.read rows for one read", read)
		}
	})
}

func (e *mcpEnv) seedReportOfType(symbol, title, rtype string) int64 {
	e.t.Helper()
	id, _, err := e.s.st.UpsertReport(Rep{Symbol: symbol, Name: "N", Date: "2026-12-01", RType: rtype, Kind: "alpha", Title: title, MD: "plumbing"})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// 3. An account whose OU cannot read a version gets "not found" for a report of that version and does not
// see it in a search; moving the account to an OU that can makes it appear on the next call with the same
// credential.
func TestMCPReadScopeFollowsTheAccountsOUOnEveryCall(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		st := e.s.st
		sym := fmt.Sprintf("6%05d", time.Now().UnixNano()%100000)
		ouA := seedOU(t, st, 0, nil)
		ouB := seedOU(t, st, 0, nil)
		e.setOU(ouA, mcpLevelRead, 30)
		e.setOU(ouB, mcpLevelRead, 30)
		e.addReader("carol", ouA)
		mustExec(t, st, `UPDATE users SET restricted=1 WHERE username='carol'`)
		version := fmt.Sprintf("ext%d", time.Now().UnixNano()%1000000)
		if err := st.SaveVersion(ReportVersion{Name: version, Label: version, Visibility: VisibilityAll}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetVersionGrants(version, []string{groupPrincipal(ouB)}); err != nil {
			t.Fatal(err)
		}
		hidden := e.seedReport(sym, "External edition "+sym, version, "external body")
		tok := e.mint("carol", "read", 5)

		check := func(canRead bool, when string) {
			t.Helper()
			var found mcpSearchOut
			e.callOK(tok, "search_reports", map[string]any{"symbol": sym}, &found)
			res := e.call(tok, "get_report", map[string]any{"id": hidden})
			var tl toolResult = e.call(tok, "stock_timeline", map[string]any{"symbol": sym})
			var syms mcpFindSymbolOut
			e.callOK(tok, "find_symbol", map[string]any{"query": sym}, &syms)
			if canRead {
				if len(found.Items) != 1 || res.IsError || tl.IsError || len(syms.Items) != 1 {
					t.Fatalf("%s: the report should be readable: search %+v, get %s, timeline %s, symbols %+v", when, found, res.text(), tl.text(), syms)
				}
				return
			}
			if len(found.Items) != 0 || !res.IsError || !strings.Contains(res.text(), "not found") || !tl.IsError || len(syms.Items) != 0 {
				t.Fatalf("%s: the report must be invisible: search %+v, get %v %s, timeline %s, symbols %+v", when, found, res.IsError, res.text(), tl.text(), syms)
			}
			// "Not found", never "forbidden": the answer must not confirm the report exists.
			if strings.Contains(strings.ToLower(res.text()), "forbidden") || strings.Contains(strings.ToLower(res.text()), "permission") {
				t.Fatalf("%s: the refusal confirms the report exists: %s", when, res.text())
			}
		}
		check(false, "in the OU without the grant")
		if err := st.SetPrimaryGroup("carol", ouB); err != nil {
			t.Fatal(err)
		}
		check(true, "after moving to the OU with the grant")
		if err := st.SetPrimaryGroup("carol", ouA); err != nil {
			t.Fatal(err)
		}
		check(false, "after moving back")

		// An unrestricted reader of the same OU sees what the browser shows that reader: everything.
		mustExec(t, st, `UPDATE users SET restricted=0 WHERE username='carol'`)
		check(true, "unrestricted")
	})
}

// 4. OU policy end to end: root off refuses creation and an existing token; a child set to read lets its
// members create read tokens but not account ones; turning the child back to inherit (off) refuses those
// tokens on the next call and turning it on again restores them; an account token in an OU narrowed to read
// gets the read tool list.
func TestMCPOUPolicyLifecycle(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		st := e.s.st
		child := seedOU(t, st, 0, nil)
		e.addReader("dana", child)
		// The child inherits the Default OU, which is off.
		wantCode(t, e.create("dana", `{"name":"x","level":"read","days":5}`), 403, "mcp_off")

		e.setOU(child, mcpLevelRead, 30)
		readTok := e.mint("dana", "read", 5)
		wantCode(t, e.create("dana", `{"name":"x","level":"account","days":5}`), 403, "mcp_level_over_policy")
		if n := len(e.toolNames(readTok)); n != 5 {
			t.Fatalf("a read credential in a read OU sees %d tools", n)
		}

		// Back to inherit: the root is off, so the credential is refused on its next call.
		e.setOU(child, nil, nil)
		w := e.rpc(readTok, "tools/list", map[string]any{})
		if w.Code != 403 && w.Code != 401 {
			t.Fatalf("a credential in an OU that inherits off answers %d, want a refusal", w.Code)
		}
		if w.Header().Get("WWW-Authenticate") == "" {
			t.Error("the refusal carries no challenge")
		}
		if w := e.rpc(readTok, "tools/call", map[string]any{"name": "now", "arguments": map[string]any{}}); w.Code == 200 {
			t.Fatalf("a tool ran for a credential whose OU is off: %s", w.Body.String())
		}
		// Turning it on again restores the credential: nothing was destroyed.
		e.setOU(child, mcpLevelRead, 30)
		if n := len(e.toolNames(readTok)); n != 5 {
			t.Fatalf("after switching the OU on again the credential sees %d tools", n)
		}

		// An account credential in an OU narrowed to read gets the read tool list, and gets its level back.
		e.setOU(child, mcpLevelAccount, 30)
		accTok := e.mint("dana", "account", 5)
		e.setOU(child, mcpLevelRead, 30)
		if got := sortedNames(e.toolNames(accTok)); !slices.Equal(got, mcpReadTools) {
			t.Fatalf("an account credential in a read OU sees %v", got)
		}
		// A credential never gains a level it was not created with: the read one stays read at account.
		e.setOU(child, mcpLevelAccount, 30)
		list := decodeMap(t, e.do("dana", "GET", "/api/me/mcp/tokens", ""))["tokens"].([]any)
		levels := map[string]string{}
		for _, it := range list {
			m := it.(map[string]any)
			levels[m["level"].(string)] = m["effective_level"].(string)
		}
		if levels["read"] != "read" || levels["account"] != "account" {
			t.Fatalf("effective levels = %v", levels)
		}
		// A move to an OU that turns MCP off stops it too.
		off := seedOU(t, st, 0, nil)
		e.setOU(off, mcpLevelOff, 30)
		if err := st.SetPrimaryGroup("dana", off); err != nil {
			t.Fatal(err)
		}
		if w := e.rpc(accTok, "tools/list", map[string]any{}); w.Code != 403 {
			t.Fatalf("an account moved to an OU with MCP off answers %d, want 403", w.Code)
		}
	})
}

// 6. A disabled account's credential, a revoked one and an expired one are each refused on the next call.
func TestMCPCredentialsAreReCheckedOnEveryCall(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		st := e.s.st
		tok := e.mint("alice", "read", 5)
		if w := e.rpc(tok, "tools/list", map[string]any{}); w.Code != 200 {
			t.Fatalf("baseline: %d", w.Code)
		}
		// A disabled account.
		mustExec(t, st, `UPDATE users SET active=0 WHERE username='alice'`)
		wantCode(t, e.rpc(tok, "tools/list", map[string]any{}), 401, "invalid_token")
		mustExec(t, st, `UPDATE users SET active=1 WHERE username='alice'`)
		if w := e.rpc(tok, "tools/list", map[string]any{}); w.Code != 200 {
			t.Fatalf("re-enabling the account must restore its credential: %d", w.Code)
		}
		// An account past its validity date.
		mustExec(t, st, `UPDATE users SET expires_at='2000-01-01' WHERE username='alice'`)
		wantCode(t, e.rpc(tok, "tools/list", map[string]any{}), 401, "invalid_token")
		mustExec(t, st, `UPDATE users SET expires_at=NULL WHERE username='alice'`)
		// A deleted account.
		// An expired credential.
		mustExec(t, st, `UPDATE account_tokens SET expires_at=? WHERE token_hash=?`, mcpInstant(time.Now().Add(-time.Second)), tokenDigest(tok))
		wantCode(t, e.rpc(tok, "tools/list", map[string]any{}), 401, "invalid_token")
		mustExec(t, st, `UPDATE account_tokens SET expires_at=? WHERE token_hash=?`, mcpInstant(time.Now().Add(time.Hour)), tokenDigest(tok))
		if w := e.rpc(tok, "tools/list", map[string]any{}); w.Code != 200 {
			t.Fatalf("an unexpired credential: %d", w.Code)
		}
		// A revoked credential, which nothing restores.
		toks := st.ListAccountTokensOf(t, "alice")
		wantCode(t, e.do("alice", "DELETE", fmt.Sprintf("/api/me/mcp/tokens/%d", toks[0].ID), ""), 200, "")
		wantCode(t, e.rpc(tok, "tools/list", map[string]any{}), 401, "invalid_token")
		// A removed account.
		other := e.mint("bob", "read", 5)
		if err := st.DeleteUser("bob"); err != nil {
			t.Fatal(err)
		}
		wantCode(t, e.rpc(other, "tools/list", map[string]any{}), 401, "invalid_token")
	})
}

func TestMCPAccountHeldAtTheEnrolmentWallIsRefused(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	st := e.s.st
	tok := e.mint("alice", "read", 5)
	if err := st.SetGroupRequire2FA(e.ou, true); err != nil {
		t.Fatal(err)
	}
	w := e.rpc(tok, "tools/list", map[string]any{})
	wantCode(t, w, 403, "enrolment_required")
	if err := st.SetGroupRequire2FA(e.ou, false); err != nil {
		t.Fatal(err)
	}
	if w := e.rpc(tok, "tools/list", map[string]any{}); w.Code != 200 {
		t.Fatalf("after lifting the mandate: %d", w.Code)
	}
}

func TestMCPCredentialLastUseIsRecorded(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok := e.mint("alice", "read", 5)
	if got := e.s.st.ListAccountTokensOf(t, "alice")[0]; got.LastUsedAt != "" {
		t.Fatalf("a new credential claims a use: %+v", got)
	}
	e.rpc(tok, "tools/list", map[string]any{})
	got := e.s.st.ListAccountTokensOf(t, "alice")[0]
	if got.LastUsedAt == "" || got.LastUsedIP != "192.0.2.1" {
		t.Fatalf("last use = %q from %q", got.LastUsedAt, got.LastUsedIP)
	}
	// A refused call does not count as a use: a real credential whose OU has turned MCP off is refused
	// after it has been found, and must leave its last use where it was.
	before := e.s.st.ListAccountTokensOf(t, "alice")[0].LastUsedAt
	e.setUnit(mcpLevelOff, 30)
	wantCode(t, e.rpc(tok, "tools/list", nil), 403, "mcp_off")
	if got := e.s.st.ListAccountTokensOf(t, "alice")[0]; got.LastUsedAt != before || got.LastUsedIP != "192.0.2.1" {
		t.Fatalf("a refused call changed the last use: %q -> %+v", before, got)
	}
}

// 10. A result over the size cap is paged, and the pages joined equal the report body.
func TestMCPLongReportsArePagedAndJoinExactly(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		sym := fmt.Sprintf("6%05d", time.Now().UnixNano()%100000)
		// Multi-byte text that does not divide the page size evenly, so a split can land inside a character.
		body := strings.Repeat("研报正文：第一段，包含中文与 English mixed 内容。\n", 4000)
		if len(body) < 3*mcpReportPageBytes {
			t.Fatalf("fixture too short: %d bytes", len(body))
		}
		id := e.seedReport(sym, "Long "+sym, "", body)
		tok := e.mint("alice", "read", 5)

		var joined strings.Builder
		cursor, pages := "", 0
		for {
			args := map[string]any{"id": id}
			if cursor != "" {
				args["cursor"] = cursor
			}
			var page mcpGetReportOut
			e.callOK(tok, "get_report", args, &page)
			if !utf8.ValidString(page.Body) {
				t.Fatalf("page %d splits a character", pages)
			}
			if len(page.Body) > mcpReportPageBytes {
				t.Fatalf("page %d is %d bytes, over the %d cap", pages, len(page.Body), mcpReportPageBytes)
			}
			if page.TotalBytes != len(body) {
				t.Fatalf("total_bytes = %d, want %d", page.TotalBytes, len(body))
			}
			joined.WriteString(page.Body)
			pages++
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
			if pages > 100 {
				t.Fatal("paging does not terminate")
			}
		}
		if pages < 3 {
			t.Fatalf("a %d byte report came in %d pages", len(body), pages)
		}
		if joined.String() != body {
			t.Fatalf("the pages joined differ from the body (%d vs %d bytes)", joined.Len(), len(body))
		}
		// The report is recorded as read once, not once per page.
		var reads int
		for _, r := range e.auditRows(AuditReportRead) {
			if r.TargetID == itoa64(id) {
				reads++
			}
		}
		if reads != 1 {
			t.Errorf("%d report.read rows for one read of %d pages", reads, pages)
		}

		// A damaged or foreign cursor is refused, and so is one for a report that was edited meanwhile.
		var first mcpGetReportOut
		e.callOK(tok, "get_report", map[string]any{"id": id}, &first)
		for _, bad := range []string{"!!!", "bm90LWEtY3Vyc29y", mcpEncodeCursor(len(body)+10, body)} {
			if res := e.call(tok, "get_report", map[string]any{"id": id, "cursor": bad}); !res.IsError {
				t.Errorf("cursor %q was accepted", bad)
			}
		}
		e.seedReportEdit(sym, "Long "+sym, body+"\nedited")
		if res := e.call(tok, "get_report", map[string]any{"id": id, "cursor": first.NextCursor}); !res.IsError || !strings.Contains(res.text(), "changed") {
			t.Errorf("a cursor for an edited report: %v %s", res.IsError, res.text())
		}
	})
}

func (e *mcpEnv) seedReportEdit(symbol, title, md string) {
	e.t.Helper()
	if _, _, err := e.s.st.UpsertReport(Rep{Symbol: symbol, Name: "N" + symbol, Date: "2026-12-01", RType: "note", Kind: "alpha", Title: title, MD: md}); err != nil {
		e.t.Fatal(err)
	}
}

func TestMCPPageBoundariesNeverSplitACharacter(t *testing.T) {
	t.Parallel()
	for _, body := range []string{strings.Repeat("é", mcpReportPageBytes), strings.Repeat("日", mcpReportPageBytes), strings.Repeat("a", mcpReportPageBytes*2+1),
		strings.Repeat("😀", mcpReportPageBytes)} {
		var joined strings.Builder
		for off := 0; off < len(body); {
			end := mcpPageEnd(body, off)
			if end <= off {
				t.Fatalf("a page of no progress at %d", off)
			}
			if !utf8.ValidString(body[off:end]) {
				t.Fatalf("page [%d,%d) is not valid UTF-8", off, end)
			}
			joined.WriteString(body[off:end])
			off = end
		}
		if joined.String() != body {
			t.Fatal("pages do not join")
		}
	}
}

// The endpoint sits behind the same per-source ceiling as /api/v1, and the gzip middleware does not touch it.
func TestMCPEndpointIsRateLimitedLikeTheMachineAPI(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok := e.mint("alice", "read", 5)
	if err := e.s.st.SetSetting(setAPIV1RatePerMin, "2"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if w := e.rpc(tok, "tools/list", map[string]any{}); w.Code != 200 {
			t.Fatalf("call %d: %d", i, w.Code)
		}
	}
	w := e.rpc(tok, "tools/list", map[string]any{})
	wantCode(t, w, 429, "rate_limited")
	// The ceiling applies before authentication: an unauthenticated flood is shed too.
	wantCode(t, e.rpc("", "tools/list", nil), 429, "rate_limited")
}

func TestMCPEndpointIsNotCompressedAndIsNotCached(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok := e.mint("alice", "read", 5)
	if gzipEligible("/mcp") {
		t.Fatal("/mcp is eligible for gzip: its path has no extension, so the SPA-route rule would compress it")
	}
	h := gzipMiddleware(securityHeadersMiddleware(e.mux))
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("the response is %s encoded", rec.Header().Get("Content-Encoding"))
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q: the server must answer one JSON body, never an event stream", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	if rec.Header().Get("Mcp-Session-Id") != "" {
		t.Error("a stateless server sets no session id")
	}
	var r rpcReply
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil || r.Result == nil {
		t.Fatalf("the body is not a JSON-RPC result: %v %q", err, rec.Body.String())
	}
}

func TestMCPInitializeAdvertisesTheServerAndTools(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok := e.mint("alice", "read", 5)
	w := e.rpc(tok, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	if w.Code != 200 {
		t.Fatalf("initialize: %d %s", w.Code, w.Body.String())
	}
	var res struct {
		ServerInfo   struct{ Name, Title string } `json:"serverInfo"`
		Capabilities struct {
			Tools   map[string]any `json:"tools"`
			Prompts map[string]any `json:"prompts"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(decodeRPC(t, w).Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.ServerInfo.Name != "report-portal" || res.ServerInfo.Title != mcpDefaultDisplayName ||
		res.Capabilities.Tools == nil || res.Capabilities.Prompts != nil {
		t.Fatalf("initialize = %+v", res)
	}
}

// serverInfo.title is the display name and follows the site title; serverInfo.name stays the fixed
// identifier, so a client keying on it is not disturbed by a rebrand.
func TestMCPInitializeTitleIsTheSiteTitle(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	if err := e.s.st.SetSetting("site_title", "Example Research"); err != nil {
		t.Fatal(err)
	}
	tok := e.mint("alice", "read", 5)
	w := e.rpc(tok, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	if w.Code != 200 {
		t.Fatalf("initialize: %d %s", w.Code, w.Body.String())
	}
	var res struct {
		ServerInfo struct{ Name, Title string } `json:"serverInfo"`
	}
	if err := json.Unmarshal(decodeRPC(t, w).Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.ServerInfo.Name != "report-portal" || res.ServerInfo.Title != "Example Research" {
		t.Fatalf("serverInfo = %+v", res.ServerInfo)
	}
}

// serverInfo carries the site logo as an absolute icon URL and the portal's address as its website, so a
// client can show the portal's own mark instead of guessing from the domain.
func TestMCPInitializeAdvertisesTheSiteIcon(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	for k, v := range map[string]string{"public_url": "https://portal.example.com", "site_logo_url": "/site-assets/logo.png"} {
		if err := e.s.st.SetSetting(k, v); err != nil {
			t.Fatal(err)
		}
	}
	tok := e.mint("alice", "read", 5)
	w := e.rpc(tok, "initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	if w.Code != 200 {
		t.Fatalf("initialize: %d %s", w.Code, w.Body.String())
	}
	var res struct {
		ServerInfo struct {
			WebsiteURL string `json:"websiteUrl"`
			Icons      []struct {
				Src      string   `json:"src"`
				MIMEType string   `json:"mimeType"`
				Sizes    []string `json:"sizes"`
			} `json:"icons"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(decodeRPC(t, w).Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.ServerInfo.WebsiteURL != "https://portal.example.com" || len(res.ServerInfo.Icons) != 1 ||
		res.ServerInfo.Icons[0].Src != "https://portal.example.com/site-assets/logo.png" {
		t.Fatalf("serverInfo = %+v", res.ServerInfo)
	}

	// With no logo the icon is the bundled mark, typed, so a client need not follow a redirect to learn it.
	if err := e.s.st.SetSetting("site_logo_url", ""); err != nil {
		t.Fatal(err)
	}
	w = e.rpc(tok, "initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	if err := json.Unmarshal(decodeRPC(t, w).Result, &res); err != nil {
		t.Fatal(err)
	}
	if ic := res.ServerInfo.Icons; len(ic) != 1 || ic[0].Src != "https://portal.example.com/favicon.svg" ||
		ic[0].MIMEType != "image/svg+xml" || len(ic[0].Sizes) != 1 || ic[0].Sizes[0] != "any" {
		t.Fatalf("default icon = %+v", ic)
	}
}

// The route table says what /mcp accepts: it is not a session route, so the session policy does not claim
// it, and it is not the machine API either.
func TestMCPRouteClass(t *testing.T) {
	t.Parallel()
	s := routeTableServer(t)
	s.wireRoutes(http.NewServeMux())
	var found bool
	for _, row := range s.routeTable {
		if row.pattern == "POST /mcp" {
			found = true
			if row.class != authAccountToken {
				t.Errorf("/mcp is class %v, want authAccountToken", row.class)
			}
		}
	}
	if !found {
		t.Fatal("/mcp is not registered")
	}
	for _, row := range s.sessionRoutes() {
		if strings.HasSuffix(row.pattern, " /mcp") {
			t.Error("/mcp is in the session route set: a cookie must open nothing there")
		}
	}
}

// wantNotFound asserts the same 404 an unrouted path gets: the endpoint does not reveal that it exists.
func wantNotFound(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != 404 {
		t.Fatalf("status %d, want 404: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "mcp_off") || strings.Contains(w.Body.String(), "disabled") {
		t.Fatalf("the 404 explains itself: %s", w.Body.String())
	}
}
