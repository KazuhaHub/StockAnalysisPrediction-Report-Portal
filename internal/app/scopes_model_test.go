package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// ADR 0054, one permission model for the machine API and MCP. The numbers in the comments are the numbers of
// the ADR's Tests section.

// bearer sends a request through the mux with a Bearer credential and no cookie.
func (e *mcpEnv) bearer(token, method, path, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	return w
}

// machineToken stores a machine token with the given grant and returns its value.
func (e *mcpEnv) machineToken(scopes ...string) string {
	e.t.Helper()
	g, err := parseScopeList(scopes)
	if err != nil {
		e.t.Fatal(err)
	}
	raw := "machine-" + randToken()
	if err := e.s.st.CreateMachineToken(raw, "test "+strings.Join(scopes, " "), g, ""); err != nil {
		e.t.Fatal(err)
	}
	return raw
}

// mintScoped creates a personal token holding exactly the given scopes.
func (e *mcpEnv) mintScoped(user string, scopes ...string) (string, *httptest.ResponseRecorder) {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": "scoped", "days": 5, "scopes": scopes, "surfaces": []string{"mcp", "api"}})
	w := e.create(user, string(body))
	if w.Code != http.StatusOK {
		return "", w
	}
	raw, _ := decodeMap(e.t, w)["token"].(string)
	return raw, w
}

func (e *mcpEnv) mustMintScoped(user string, scopes ...string) string {
	e.t.Helper()
	raw, w := e.mintScoped(user, scopes...)
	if raw == "" {
		e.t.Fatalf("mint %v: %d %s", scopes, w.Code, w.Body.String())
	}
	return raw
}

// wantV1Error checks the machine API's error envelope.
func wantV1Error(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
	}
	var env struct {
		OK    bool `json:"ok"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.OK || env.Error.Code != code {
		t.Fatalf("want {ok:false, error:{code:%q}}, got %s", code, w.Body.String())
	}
}

const modelIngestBody = `{"symbol":"600519","date":"2026-12-01","subtype":"note","kind":"alpha","title":"scopes","body_md":"x"}`

// legacyMachineRows inserts rows the way a database from before step 0034 holds them: scope set, scopes NULL.
func legacyMachineRow(t *testing.T, st *Store, raw, scope string) {
	t.Helper()
	mustExec(t, st, `INSERT INTO api_tokens(token_hash,token_prefix,name,scope,created_at) VALUES(?,?,?,?,?)`,
		tokenDigest(raw), tokenPrefix(raw), "legacy "+scope, scope, nowStr())
}

func scopesOfRow(t *testing.T, st *Store, raw string) (scope string, scopes *string) {
	t.Helper()
	var s, sc *string
	if err := st.queryRow(`SELECT scope,scopes FROM api_tokens WHERE token_hash=?`, tokenDigest(raw)).Scan(&s, &sc); err != nil {
		t.Fatal(err)
	}
	return *s, sc
}

// 2. A machine query token after the migration reads reports and forecasts, and gets 403 on ingest and
// delete. A machine ingest token ingests and updates tracking, and gets 403 on forecast reads.
func TestLegacyMachineTokensKeepTheirMeaningAfterTheStep(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		q, i, a := "legacy-q-"+randToken(), "legacy-i-"+randToken(), "legacy-a-"+randToken()
		legacyMachineRow(t, e.s.st, q, "query")
		legacyMachineRow(t, e.s.st, i, "ingest")
		legacyMachineRow(t, e.s.st, a, "all")
		// Before the step ran (an older dump restored over this build) the NULL column is read through the
		// legacy table; after it, the stored grant is.
		check := func(when string) {
			t.Helper()
			if w := e.bearer(q, "GET", "/api/v1/reports?symbol=600519", ""); w.Code != 200 {
				t.Fatalf("%s: query token read reports: %d %s", when, w.Code, w.Body.String())
			}
			if w := e.bearer(q, "GET", "/api/v1/predictions?symbol=600519", ""); w.Code != 200 {
				t.Fatalf("%s: query token read forecasts: %d %s", when, w.Code, w.Body.String())
			}
			if w := e.bearer(q, "GET", "/api/v1/now", ""); w.Code != 200 {
				t.Fatalf("%s: query token read now: %d", when, w.Code)
			}
			wantV1Error(t, e.bearer(q, "POST", "/api/v1/reports", modelIngestBody), 403, "insufficient_scope")
			wantV1Error(t, e.bearer(q, "DELETE", "/api/v1/reports/1", ""), 403, "insufficient_scope")
			wantV1Error(t, e.bearer(q, "PATCH", "/api/v1/tracking/1", `{"status":"done"}`), 403, "insufficient_scope")

			if w := e.bearer(i, "POST", "/api/v1/reports", modelIngestBody); w.Code != 200 {
				t.Fatalf("%s: ingest token ingested: %d %s", when, w.Code, w.Body.String())
			}
			if w := e.bearer(i, "PATCH", "/api/v1/tracking/999999", `{"status":"done"}`); w.Code != 404 {
				t.Fatalf("%s: ingest token reached tracking update (404 for a missing item): %d %s", when, w.Code, w.Body.String())
			}
			wantV1Error(t, e.bearer(i, "GET", "/api/v1/predictions?symbol=600519", ""), 403, "insufficient_scope")
			wantV1Error(t, e.bearer(i, "GET", "/api/v1/reports/1/predictions", ""), 403, "insufficient_scope")

			if w := e.bearer(a, "POST", "/api/v1/reports", modelIngestBody); w.Code != 200 {
				t.Fatalf("%s: all token ingested: %d %s", when, w.Code, w.Body.String())
			}
			if w := e.bearer(a, "GET", "/api/v1/predictions?symbol=600519", ""); w.Code != 200 {
				t.Fatalf("%s: all token read forecasts: %d", when, w.Code)
			}
		}
		check("before the step's back-fill")
		// 10. The step maps all, ingest and query as the ADR tables them, inside its transaction.
		if err := migration0034().up(e.s.st.poolExec()); err != nil {
			t.Fatal(err)
		}
		for raw, want := range map[string]string{q: "predictions:read reports:read tracking:read", i: "reports:write tracking:write", a: "predictions:read reports:write tracking:write"} {
			if _, sc := scopesOfRow(t, e.s.st, raw); sc == nil || *sc != want {
				t.Errorf("scopes after the step = %v, want %q", sc, want)
			}
		}
		check("after the step's back-fill")
	})
}

// 3. A machine token with reports:read only is refused GET /api/v1/predictions with 403 insufficient_scope.
func TestMachineTokenWithoutPredictionsIsRefusedForecastReads(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok := e.machineToken("reports:read")
		wantV1Error(t, e.bearer(tok, "GET", "/api/v1/predictions?symbol=600519", ""), 403, "insufficient_scope")
		wantV1Error(t, e.bearer(tok, "GET", "/api/v1/reports/1/predictions", ""), 403, "insufficient_scope")
		if w := e.bearer(tok, "GET", "/api/v1/reports?symbol=600519", ""); w.Code != 200 {
			t.Fatalf("reports:read must read reports: %d %s", w.Code, w.Body.String())
		}
		// A credential that is not valid at all is still 401, not 403.
		wantV1Error(t, e.bearer("not-a-token", "GET", "/api/v1/reports?symbol=600519", ""), 401, "unauthorized")
		wantV1Error(t, e.bearer("", "GET", "/api/v1/reports?symbol=600519", ""), 401, "unauthorized")
	})
}

// 4. A machine token on /mcp lists only the read tools its grant covers, never start_run or a schedule tool.
func TestMachineTokenOnMCPListsOnlyTheToolsItsGrantCovers(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		read := e.machineToken("reports:read")
		if got := sortedNames(e.toolNames(read)); !slices.Equal(got, sortedNames(mcpReadTools)) {
			t.Fatalf("a reports:read machine token sees %v, want %v", got, mcpReadTools)
		}
		// The widest grant a machine token may hold still has no run or schedule tool.
		widest := e.machineToken(grantableTo(credMachine).List()...)
		got := e.toolNames(widest)
		for _, name := range append(append([]string{}, mcpRunToolNames...), mcpScheduleToolNames...) {
			if slices.Contains(got, name) {
				t.Errorf("a machine token sees %s", name)
			}
		}
		if res := e.call(widest, "start_run", map[string]any{"target_id": 1, "rows": []map[string]string{{"code": "1"}}}); !res.IsError {
			t.Fatal("a machine token started a run over MCP")
		}
		// Forecast and tracking scopes have no tool, so a grant of those alone lists nothing.
		if got := e.toolNames(e.machineToken("predictions:read", "tracking:write")); len(got) != 0 {
			t.Fatalf("a grant with no read tool sees %v", got)
		}
		// Reads are organization-wide, as on /api/v1, and the unit's level does not apply to a machine token.
		e.setUnit("off", 30, "off")
		id := e.seedReport("600519", "Everything", "", "body")
		var found mcpSearchOut
		e.callOK(read, "search_reports", map[string]any{"symbol": "600519"}, &found)
		if len(found.Items) == 0 {
			t.Fatalf("a machine token finds nothing: %+v (report %d)", found, id)
		}
		// A credential that is neither an account token nor a machine token is refused, as is an app token.
		wantCode(t, e.rpc("not-a-token", "tools/list", map[string]any{}), 401, "invalid_token")
		e.s.appTok = newAppTokens(time.Minute)
		app := e.s.appTok.mint([]string{"query"}, time.Now())
		wantCode(t, e.rpc(app, "tools/list", map[string]any{}), 401, "invalid_token")
	})
}

// 5. An account token on /api/v1 sees exactly what the account sees in the browser: a report outside its
// unit is 404, as in the browser, and a machine token still reads it.
func TestAccountTokenOnV1SeesWhatTheAccountSees(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		st := e.s.st
		sym := fmt.Sprintf("6%05d", time.Now().UnixNano()%100000)
		ouA, ouB := seedOU(t, st, 0, nil), seedOU(t, st, 0, nil)
		e.setOU(ouA, mcpLevelRead, 30, mcpLevelRead)
		e.setOU(ouB, mcpLevelRead, 30, mcpLevelRead)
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
		carol := e.mintAPI("carol", "read", 5)
		machine := e.machineToken("reports:read")
		count := func(tok string) int {
			t.Helper()
			w := e.bearer(tok, "GET", "/api/v1/reports?symbol="+sym, "")
			if w.Code != 200 {
				t.Fatalf("search: %d %s", w.Code, w.Body.String())
			}
			return int(decodeMap(t, w)["count"].(float64))
		}
		one := fmt.Sprintf("/api/v1/reports/%d", hidden)
		if count(carol) != 0 || count(machine) != 1 {
			t.Fatalf("search: carol %d, machine %d, want 0 and 1", count(carol), count(machine))
		}
		wantV1Error(t, e.bearer(carol, "GET", one, ""), 404, "not_found")
		if w := e.bearer(machine, "GET", one, ""); w.Code != 200 {
			t.Fatalf("a machine token reads every report: %d", w.Code)
		}
		if err := st.SetPrimaryGroup("carol", ouB); err != nil {
			t.Fatal(err)
		}
		if count(carol) != 1 || e.bearer(carol, "GET", one, "").Code != 200 {
			t.Fatal("after moving to the unit with the grant the account token must read it")
		}
		if err := st.SetPrimaryGroup("carol", ouA); err != nil {
			t.Fatal(err)
		}
		if count(carol) != 0 {
			t.Fatal("the scope is resolved on every request, not when the token was made")
		}
		// The account token is held at the enrolment wall like the account's other doors.
		// (An account token never reaches a handler without accountAuth, which checks it.)
		wantV1Error(t, e.bearer(carol, "POST", "/api/v1/reports", modelIngestBody), 403, "insufficient_scope")
		wantV1Error(t, e.bearer("rpm_"+strings.Repeat("A", 43), "GET", "/api/v1/now", ""), 401, "unauthorized")
	})
}

// 6. An account token whose unit level is read is refused every :write scope on both surfaces, whatever
// its grant.
func TestUnitAtReadLevelRefusesWriteScopesOnBothSurfaces(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, target := e.apiRunner()
		wide := e.mustMintScoped("alice", "reports:read", "runs:read", "runs:write", "schedules:read", "schedules:write")
		start := fmt.Sprintf(`{"target_id":%d,"rows":[{"code":"600519"}]}`, target)
		if w := e.bearer(wide, "POST", "/api/v1/runs", start); w.Code != 201 {
			t.Fatalf("before the unit is lowered: %d %s", w.Code, w.Body.String())
		}
		if !slices.Contains(e.toolNames(wide), "start_run") {
			t.Fatal("start_run missing while the unit allows it")
		}
		e.setUnit(mcpLevelRead, 30, mcpLevelRead)
		wantV1Error(t, e.bearer(wide, "POST", "/api/v1/runs", start), 403, "insufficient_scope")
		wantV1Error(t, e.bearer(wide, "POST", "/api/v1/schedules", `{}`), 403, "insufficient_scope")
		wantV1Error(t, e.bearer(wide, "POST", "/api/v1/runs/1/cancel", ""), 403, "insufficient_scope")
		got := e.toolNames(wide)
		for _, gone := range []string{"start_run", "cancel_run", "create_schedule", "update_schedule", "set_schedule_enabled", "run_schedule_now", "delete_schedule"} {
			if slices.Contains(got, gone) {
				t.Errorf("a read-level unit still lists %s", gone)
			}
		}
		for _, kept := range []string{"search_reports", "list_run_targets", "list_my_runs", "get_run", "list_schedules"} {
			if !slices.Contains(got, kept) {
				t.Errorf("a read-level unit lost %s", kept)
			}
		}
		if res := e.call(wide, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600519"}}}); !res.IsError {
			t.Fatal("start_run ran in a read-level unit")
		}
		if w := e.bearer(wide, "GET", "/api/v1/runs?mine=1", ""); w.Code != 200 {
			t.Fatalf("reading one's own runs stays allowed: %d %s", w.Code, w.Body.String())
		}
	})
}

// 7. A personal token granted reports:read only cannot start a run over /api/v1 or /mcp, even when the
// account can.
func TestPersonalTokenGrantedReadsOnlyCannotStartARun(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		full, target := e.apiRunner()
		narrow := e.mustMintScoped("alice", "reports:read")
		body := fmt.Sprintf(`{"target_id":%d,"rows":[{"code":"600519"}]}`, target)
		if w := e.bearer(full, "POST", "/api/v1/runs", body); w.Code != 201 {
			t.Fatalf("the account can start a run: %d %s", w.Code, w.Body.String())
		}
		wantV1Error(t, e.bearer(narrow, "POST", "/api/v1/runs", body), 403, "insufficient_scope")
		wantV1Error(t, e.bearer(narrow, "GET", "/api/v1/run-targets", ""), 403, "insufficient_scope")
		wantV1Error(t, e.bearer(narrow, "GET", "/api/v1/schedules", ""), 403, "insufficient_scope")
		if got := sortedNames(e.toolNames(narrow)); !slices.Equal(got, sortedNames(mcpReadTools)) {
			t.Fatalf("a reports:read token sees %v", got)
		}
		if res := e.call(narrow, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600520"}}}); !res.IsError {
			t.Fatal("a reports:read token started a run over MCP")
		}
		if got := e.toolNames(full); len(got) != len(allMCPToolNames()) && !slices.Contains(got, "start_run") {
			t.Fatalf("the full token lost its tools: %v", got)
		}
	})
}

// 8. An app whose manifest says query gets the same answers as before the change.
func TestAppManifestAliasesKeepTheirAnswers(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.s.appTok = newAppTokens(time.Minute)
		e.seedReport("600519", "App reads", "", "body")
		query := e.s.appTok.mint([]string{"query"}, time.Now())
		ingest := e.s.appTok.mint([]string{"ingest"}, time.Now())
		named := e.s.appTok.mint([]string{"reports:read"}, time.Now())

		for name, tok := range map[string]string{"query": query, "reports:read": named} {
			w := e.bearer(tok, "GET", "/api/v1/reports?symbol=600519", "")
			if w.Code != 200 || int(decodeMap(t, w)["count"].(float64)) != 1 {
				t.Fatalf("%s: read: %d %s", name, w.Code, w.Body.String())
			}
			if w := e.bearer(tok, "GET", "/api/v1/now", ""); w.Code != 200 {
				t.Fatalf("%s: now: %d", name, w.Code)
			}
			wantV1Error(t, e.bearer(tok, "POST", "/api/v1/reports", modelIngestBody), 403, "insufficient_scope")
		}
		// A bare app token names no account, so the forecast ledger is refused as it always was.
		wantCode(t, e.bearer(query, "GET", "/api/v1/predictions?symbol=600519", ""), 403, "forecast_unavailable")
		if w := e.bearer(ingest, "POST", "/api/v1/reports", modelIngestBody); w.Code != 200 {
			t.Fatalf("ingest: %d %s", w.Code, w.Body.String())
		}
		// An app is never an account or a machine: no run or schedule scope, whatever it asks for.
		wantV1Error(t, e.bearer(query, "GET", "/api/v1/run-targets", ""), 403, "insufficient_scope")
		if grantableScopes([]string{"query", "runs:write", "all", "reports:write"}) == nil || slices.Contains(grantableScopes([]string{"runs:write"}), "runs:write") {
			t.Fatal("grantableScopes let an app hold runs:write")
		}
		// tokenOK, which the omnibox autocomplete still uses, takes the registry's names and the old ones.
		req := httptest.NewRequest("GET", "/api/symbols", nil)
		req.Header.Set("Authorization", "Bearer "+query)
		if !e.s.tokenOK(req, "query") || !e.s.tokenOK(req, "reports:read") || e.s.tokenOK(req, "ingest") || e.s.tokenOK(req, "nonsense") {
			t.Fatal("tokenOK does not follow the alias table")
		}
	})
}

// 9. POST /api/v1/runs records via = api; the same run started over MCP records mcp.
func TestRunsStartedOverTheAPIRecordApi(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.apiRunner()
		w := e.bearer(tok, "POST", "/api/v1/runs", fmt.Sprintf(`{"target_id":%d,"rows":[{"code":"600519"}]}`, target))
		if w.Code != 201 {
			t.Fatalf("start over the API: %d %s", w.Code, w.Body.String())
		}
		var started struct {
			OK  bool `json:"ok"`
			Run struct {
				ID int64 `json:"id"`
			} `json:"run"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil || !started.OK || started.Run.ID == 0 {
			t.Fatalf("answer: %s", w.Body.String())
		}
		if got := jobOf(t, e, started.Run.ID); got.Via != RunViaAPI || got.CreatedBy != "alice" {
			t.Fatalf("API run: via %q by %q", got.Via, got.CreatedBy)
		}
		var viaMCP mcpStartRunOut
		e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600520"}}}, &viaMCP)
		if viaMCP.Run == nil {
			t.Fatalf("MCP run: %+v", viaMCP)
		}
		if got := jobOf(t, e, viaMCP.Run.ID); got.Via != RunViaMCP {
			t.Fatalf("MCP run: via %q", got.Via)
		}
		// The run is readable, listed and cancellable over the API by its owner.
		if w := e.bearer(tok, "GET", fmt.Sprintf("/api/v1/runs/%d", started.Run.ID), ""); w.Code != 200 {
			t.Fatalf("get run: %d %s", w.Code, w.Body.String())
		}
		list := decodeMap(t, e.bearer(tok, "GET", "/api/v1/runs?mine=1&limit=5", ""))
		if list["ok"] != true || len(list["items"].([]any)) < 2 {
			t.Fatalf("my runs: %v", list)
		}
		targets := decodeMap(t, e.bearer(tok, "GET", "/api/v1/run-targets", ""))
		if len(targets["targets"].([]any)) == 0 || targets["ok"] != true {
			t.Fatalf("run targets: %v", targets)
		}
		if w := e.bearer(tok, "POST", fmt.Sprintf("/api/v1/runs/%d/cancel", started.Run.ID), ""); w.Code != 200 {
			t.Fatalf("cancel: %d %s", w.Code, w.Body.String())
		}
		// Someone else's run is the same answer as a missing one.
		e.addReader("carol", e.ou)
		e.setRole("carol", "operator")
		other := e.mustMintScoped("carol", "runs:read", "runs:write")
		wantV1Error(t, e.bearer(other, "GET", fmt.Sprintf("/api/v1/runs/%d", started.Run.ID), ""), 404, "not_found")
		wantV1Error(t, e.bearer(tok, "GET", "/api/v1/runs/99999999", ""), 404, "not_found")
		// The tool's own checks answer in the envelope: an unknown field or a value out of range is a 400.
		wantV1Error(t, e.bearer(tok, "POST", "/api/v1/runs", `{"target_id":1,"rows":[{"code":"1"}],"priority":"asap"}`), 400, "invalid_param")
		wantV1Error(t, e.bearer(tok, "POST", "/api/v1/runs", `{"target_id":1}`), 400, "invalid_param")
		wantV1Error(t, e.bearer(tok, "POST", "/api/v1/runs", `not json`), 400, "bad_json")
		// A workflow the account may not run is refused with the words start_run gives.
		wantV1Error(t, e.bearer(tok, "POST", "/api/v1/runs", `{"target_id":99999,"rows":[{"code":"600519"}]}`), 400, "invalid_request")
	})
}

// Machine tokens cannot start runs: the scope is not theirs to hold, and a cookie session is not offered it.
func TestMachineTokensAndCookiesAreRefusedRuns(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, target := e.apiRunner()
		body := fmt.Sprintf(`{"target_id":%d,"rows":[{"code":"600519"}]}`, target)
		machine := e.machineToken(grantableTo(credMachine).List()...)
		wantV1Error(t, e.bearer(machine, "POST", "/api/v1/runs", body), 403, "insufficient_scope")
		wantV1Error(t, e.bearer(machine, "GET", "/api/v1/schedules", ""), 403, "insufficient_scope")
		w := e.do("alice", "POST", "/api/v1/runs", body)
		wantV1Error(t, w, 403, "insufficient_scope")
		if w := e.do("alice", "GET", "/api/v1/reports?symbol=600519", ""); w.Code != 200 {
			t.Fatalf("a cookie session still reads: %d", w.Code)
		}
	})
}

// The schedule endpoints call the schedule tools' functions.
func TestScheduleEndpointsRunTheToolFunctions(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.apiRunner()
		create := fmt.Sprintf(`{"name":"daily","target_id":%d,"rows":[{"code":"600519"}],"freq":"daily","at_time":"09:30"}`, target)
		w := e.bearer(tok, "POST", "/api/v1/schedules", create)
		if w.Code != 201 {
			t.Fatalf("create: %d %s", w.Code, w.Body.String())
		}
		m := decodeMap(t, w)
		sch, _ := m["schedule"].(map[string]any)
		id := int64(sch["id"].(float64))
		path := fmt.Sprintf("/api/v1/schedules/%d", id)
		if w := e.bearer(tok, "GET", path, ""); w.Code != 200 {
			t.Fatalf("get: %d %s", w.Code, w.Body.String())
		}
		if list := decodeMap(t, e.bearer(tok, "GET", "/api/v1/schedules", "")); list["ok"] != true || len(list["schedules"].([]any)) != 1 {
			t.Fatalf("list: %v", list)
		}
		w = e.bearer(tok, "PATCH", path, `{"name":"renamed","enabled":false}`)
		if w.Code != 200 {
			t.Fatalf("patch: %d %s", w.Code, w.Body.String())
		}
		got := decodeMap(t, w)["schedule"].(map[string]any)
		if got["name"] != "renamed" || got["enabled"] != false {
			t.Fatalf("patched schedule: %v", got)
		}
		wantV1Error(t, e.bearer(tok, "PATCH", path, `{}`), 400, "missing_param")
		wantV1Error(t, e.bearer(tok, "PATCH", path, `{"freq":"yearly"}`), 400, "invalid_param")
		if w := e.bearer(tok, "POST", path+"/run", ""); w.Code != 201 {
			t.Fatalf("run now: %d %s", w.Code, w.Body.String())
		}
		if w := e.bearer(tok, "DELETE", path, ""); w.Code != 200 {
			t.Fatalf("delete: %d %s", w.Code, w.Body.String())
		}
		wantV1Error(t, e.bearer(tok, "GET", path, ""), 404, "not_found")
		// With the Scheduled tasks app closed for the unit, the scopes are gone with it.
		e.closeScheduledTasksApp()
		wantV1Error(t, e.bearer(tok, "GET", "/api/v1/schedules", ""), 403, "insufficient_scope")
	})
}

// 10. The step's shape, and the token written after it is refused by the code path of before it.
func TestTokenGrantsStepShapeAndFailClosedForOlderCode(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	steps := st.migrations()
	at := slices.IndexFunc(steps, func(m migration) bool { return m.id == "0034" })
	if at < 1 || steps[at-1].id != "0033" {
		t.Fatalf("the token grants step must follow step 0033, found at %d", at)
	}
	m := migration0034()
	if !m.restore.olderDumpOK || m.restore.needsDataUpgrade || m.restore.upgradeOnRestore {
		t.Fatalf("step = %+v: an older dump must restore, and nothing more", m.restore)
	}
	want := []colRef{{"api_tokens", "scopes"}, {"account_tokens", "scopes"}, {"account_tokens", "surfaces"}, {"user_groups", "api_access"}}
	if !slices.Equal(m.columns, want) || len(m.tables) != 0 || len(m.indices) != 0 {
		t.Fatalf("declared = %+v %v %v", m.columns, m.tables, m.indices)
	}
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatalf("a fresh store must satisfy the step: %v", err)
	}
	if err := m.up(st.poolExec()); err != nil { // a re-run after a crash is a no-op
		t.Fatalf("re-run: %v", err)
	}

	raw := "after-step-" + randToken()
	g, _ := parseScopes("reports:read tracking:read")
	if err := st.CreateMachineToken(raw, "after", g, ""); err != nil {
		t.Fatal(err)
	}
	scope, scopes := scopesOfRow(t, st, raw)
	if scope != scopeCustom || scopes == nil || *scopes != "reports:read tracking:read" {
		t.Fatalf("row = %q %v", scope, scopes)
	}
	// Fail closed for older code: the value stored in `scope` is not one of the names the legacy table maps, so a
	// reader that only knows `scope` (an older binary restored over this database) grants it nothing. The legacy
	// reader of this build is that same table, and a row whose grants column is lost reads as an empty grant.
	if _, ok := legacyMachineGrant(scope); ok {
		t.Fatalf("scope %q is a legacy name: an older binary would map it to a grant", scope)
	}
	if g := machineGrantOf(scope, nil); len(g) != 0 {
		t.Fatalf("a custom token without its grants column reads as %v, want nothing", g.List())
	}
	// The older sweeps are untouched: the notification service scope keeps its name, with no machine grant.
	svc := "svc-" + randToken()
	if err := st.CreateToken(svc, "svc", "notify:status", ""); err != nil {
		t.Fatal(err)
	}
	if scope, scopes := scopesOfRow(t, st, svc); scope != "notify:status" || scopes == nil || *scopes != "" {
		t.Fatalf("a service token = %q %v", scope, scopes)
	}
	if mt, ok := st.MachineTokenFor(svc); !ok || len(mt.Grant) != 0 {
		t.Fatalf("a notification service token holds a machine grant: %+v", mt)
	}
}

func TestTokenGrantsBackupTakenBeforeTheStepRestoresCleanly(t *testing.T) {
	t.Parallel()
	src := newTestStore(t)
	raw := "restored-" + randToken()
	legacyMachineRow(t, src, raw, "query")
	dump := withoutSections(t, dumpOf(t, src), nil, []string{"0034", "0035", "0036"})
	dump = withoutColumn(t, dump, "api_tokens", "scopes")
	dump = withoutColumn(t, dump, "account_tokens", "scopes")
	dump = withoutColumn(t, dump, "account_tokens", "surfaces")
	dump = withoutColumn(t, dump, "user_groups", "api_access")
	if bytes.Contains(dump, []byte(`"0034"`)) {
		t.Fatal("fixture still describes step 0034")
	}
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dump), true); err != nil {
		t.Fatalf("an older dump must restore: %v", err)
	}
	if !recorded(dst, "0034") || !dst.columnExists("api_tokens", "scopes") || !dst.columnExists("account_tokens", "scopes") ||
		!dst.columnExists("account_tokens", "surfaces") || !dst.columnExists("user_groups", "api_access") {
		t.Fatal("the restored database lost the step's product")
	}
	// The rows the dump had carry no grant, and are read through the legacy table: the same answer the
	// back-fill would have stored.
	mt, ok := dst.MachineTokenFor(raw)
	if !ok || mt.Grant.String() != "predictions:read reports:read tracking:read" {
		t.Fatalf("restored query token = %+v", mt)
	}
	// A restored database opens nothing new: the Default OU has no API level of its own, so an account in it
	// reads off, and an account token with no stored surfaces is for MCP only and is refused on /api/v1.
	dst.EnsureDefaultGroup()
	probe := &Server{st: dst}
	mustAddUser(t, probe, "restored", false)
	pol, err := probe.mcpPolicyFor("restored")
	if err != nil {
		t.Fatal(err)
	}
	if pol.APIAccess != mcpLevelOff {
		t.Fatalf("the Default OU's effective api_access after a restore = %q, want off", pol.APIAccess)
	}
	e := newMCPEnvOn(t, dst)
	e.setUnit(mcpLevelAccount, 30, mcpLevelAccount)
	tok := e.mintFor("alice", "read", 5)
	mustExec(t, dst, `UPDATE account_tokens SET surfaces=NULL WHERE token_hash=?`, tokenDigest(tok))
	if status, code := e.apiStatus(tok); status != 403 || code != "surface_not_allowed" {
		t.Fatalf("a restored NULL-surfaces token on /api/v1: %d %q", status, code)
	}
	if status, _ := e.mcpStatus(tok); status != 200 {
		t.Fatalf("a restored NULL-surfaces token must still work on /mcp: %d", status)
	}
}

func TestPostgresTokenGrantsStepMapsLegacyScopes(t *testing.T) {
	t.Parallel()
	st := pgStore(t)
	for scope, want := range map[string]string{"query": "predictions:read reports:read tracking:read", "ingest": "reports:write tracking:write", "all": "predictions:read reports:write tracking:write"} {
		raw := "pg-" + scope + "-" + randToken()
		legacyMachineRow(t, st, raw, scope)
		if err := migration0034().up(st.poolExec()); err != nil {
			t.Fatal(err)
		}
		if _, sc := scopesOfRow(t, st, raw); sc == nil || *sc != want {
			t.Errorf("%s: scopes = %v, want %q", scope, sc, want)
		}
	}
	if err := migration0034().verify(st.poolExec()); err != nil {
		t.Fatal(err)
	}
}

// 11. Grids: a machine token cannot be saved with runs:write, and a personal token cannot be saved with a
// scope its account lacks.
func TestGrantsAreRefusedBeyondWhatTheCredentialMayHold(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnitAPI(mcpLevelAccount) // these tests are about /api/v1
		post := func(body string) *httptest.ResponseRecorder { return e.do("admin", "POST", "/api/admin/tokens", body) }
		for _, bad := range []string{"runs:write", "runs:read", "schedules:write", "notifications:write", "extensions:read"} {
			w := post(fmt.Sprintf(`{"name":"m","scopes":["reports:read","%s"]}`, bad))
			wantCode(t, w, 400, "scope_not_allowed")
			if got := decodeMap(t, w)["scopes"].([]any); len(got) != 1 || got[0] != bad {
				t.Errorf("%s: offending scopes %v", bad, got)
			}
		}
		wantCode(t, post(`{"name":"m","scopes":[]}`), 400, "invalid_scope")
		wantCode(t, post(`{"name":"m","scopes":["bogus:read"]}`), 400, "invalid_scope")
		wantCode(t, post(`{"name":"m","scope":"ingest","scopes":["reports:read"]}`), 400, "invalid_scope")
		if w := post(`{"name":"m","scope":"admin"}`); w.Code != 400 {
			t.Fatalf("an unknown legacy scope: %d", w.Code)
		}
		// A grant a machine may hold is stored canonical, answers on the machine API, and is listed.
		w := post(`{"name":"grid","scopes":["tracking:write","reports:read","reports:write"]}`)
		if w.Code != 200 {
			t.Fatalf("create: %d %s", w.Code, w.Body.String())
		}
		made := decodeMap(t, w)
		tok := made["token"].(string)
		if fmt.Sprint(made["scopes"]) != "[reports:write tracking:write]" {
			t.Fatalf("scopes = %v", made["scopes"])
		}
		if w := e.bearer(tok, "POST", "/api/v1/reports", modelIngestBody); w.Code != 200 {
			t.Fatalf("the new token ingests: %d %s", w.Code, w.Body.String())
		}
		wantV1Error(t, e.bearer(tok, "GET", "/api/v1/predictions?symbol=600519", ""), 403, "insufficient_scope")
		// The legacy field maps through the table and writes the same shape.
		w = post(`{"name":"old","scope":"query"}`)
		if w.Code != 200 || fmt.Sprint(decodeMap(t, w)["scopes"]) != "[predictions:read reports:read tracking:read]" {
			t.Fatalf("legacy create: %d %s", w.Code, w.Body.String())
		}
		list := decodeMap(t, e.do("admin", "GET", "/api/admin/tokens", ""))["tokens"].([]any)
		var seen int
		for _, row := range list {
			r := row.(map[string]any)
			if r["name"] == "grid" {
				seen++
				if r["scope"] != scopeCustom || fmt.Sprint(r["scopes"]) != "[reports:write tracking:write]" {
					t.Errorf("listed grid token: %v", r)
				}
			}
		}
		if seen != 1 {
			t.Fatalf("the token list shows %d grid tokens", seen)
		}

		// Personal: alice is a reader, so she lacks the run scopes; a unit at read lacks every write.
		for _, scopes := range [][]string{{"runs:write"}, {"reports:read", "schedules:read"}, {"reports:write"}, {"notifications:write"}} {
			tok, w := e.mintScoped("alice", scopes...)
			if tok != "" || w.Code != 403 {
				t.Fatalf("%v: %d %s", scopes, w.Code, w.Body.String())
			}
			wantCode(t, w, 403, "scope_not_allowed")
		}
		wantCode(t, e.create("alice", `{"name":"x","scopes":[]}`), 400, "invalid_scope")
		wantCode(t, e.create("alice", `{"name":"x","scopes":["reports"]}`), 400, "invalid_scope")
		wantCode(t, e.create("alice", `{"name":"x","level":"read","scopes":["reports:read","runs:write"]}`), 400, "scope_over_level")
		e.setRole("alice", "operator")
		raw := e.mustMintScoped("alice", "runs:write", "reports:read")
		list2 := decodeMap(t, e.do("alice", "GET", "/api/me/mcp/tokens", ""))["tokens"].([]any)
		row := list2[0].(map[string]any)
		if fmt.Sprint(row["scopes"]) != "[reports:read runs:write]" || fmt.Sprint(effScopes(row, "mcp")) != "[reports:read runs:write]" || row["level"] != "account" {
			t.Fatalf("listed personal token: %v", row)
		}
		if raw == "" {
			t.Fatal("no token")
		}
		e.setUnit(mcpLevelRead, 30, mcpLevelRead)
		_, w2 := e.mintScoped("alice", "runs:write")
		if w2.Code != 403 {
			t.Fatalf("a read-level unit saved a write scope: %d", w2.Code)
		}
		// A token that names no grant stays a grant of nothing narrower: today's behaviour.
		if raw := e.mintAPI("alice", "read", 5); e.tokenOf(raw).Scopes != "" {
			t.Fatal("a token made without scopes stored one")
		}
	})
}

// The permission registry endpoint, for the screens that grant scopes.
func TestScopesEndpointDescribesTheRegistryAndTheAccount(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		wantCode(t, e.do("", "GET", "/api/scopes", ""), 401, "")
		m := decodeMap(t, e.do("alice", "GET", "/api/scopes", ""))
		byName := map[string]map[string]any{}
		for _, r := range m["resources"].([]any) {
			row := r.(map[string]any)
			byName[row["name"].(string)] = row
		}
		if len(byName) != len(scopeRegistry) || byName["runs"]["machine"] != "" || byName["runs"]["account"] != "write" ||
			byName["reports"]["machine"] != "write" || byName["notifications"]["app"] != "write" || byName["predictions"]["account"] != "read" {
			t.Fatalf("resources = %v", m["resources"])
		}
		if fmt.Sprint(byName["notifications"]["levels"]) != "[write]" || fmt.Sprint(byName["predictions"]["levels"]) != "[read]" {
			t.Fatalf("levels = %v / %v", byName["notifications"]["levels"], byName["predictions"]["levels"])
		}
		acct := m["account"].(map[string]any)
		if acct["level"] != "account" || fmt.Sprint(acct["grantable"]) != "[reports:read tracking:read predictions:read]" {
			t.Fatalf("a reader's account = %v", acct)
		}
		e.setRole("alice", "operator")
		acct = decodeMap(t, e.do("alice", "GET", "/api/scopes", ""))["account"].(map[string]any)
		for _, want := range []string{"runs:read", "runs:write", "schedules:write"} {
			if !slices.Contains(toStrings(acct["grantable"]), want) {
				t.Errorf("an operator cannot grant %s: %v", want, acct["grantable"])
			}
		}
		e.setUnit(mcpLevelRead, 30, mcpLevelRead)
		acct = decodeMap(t, e.do("alice", "GET", "/api/scopes", ""))["account"].(map[string]any)
		if slices.Contains(toStrings(acct["grantable"]), "runs:write") || acct["level"] != "read" {
			t.Fatalf("a read-level unit's account = %v", acct)
		}
		e.setUnit("off", 30, "off")
		if g := decodeMap(t, e.do("alice", "GET", "/api/scopes", ""))["account"].(map[string]any)["grantable"]; len(toStrings(g)) != 0 {
			t.Fatalf("a unit that is off grants %v", g)
		}
		presets := m["machine_presets"].([]any)
		if len(presets) != 3 {
			t.Fatalf("presets = %v", presets)
		}
	})
}

// OAuth: the consent shows what the client asked for, the person ticks what they allow, and the grant is
// stored with the token.
func TestOAuthConsentCarriesScopesToTheToken(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setRole("alice", "operator")
		client := e.registerClient("Scoped Assistant", oauthTestRedirect)
		verifier, challenge := pkcePair("b")
		start := authorizeURL(client, oauthTestRedirect, challenge, "st-1", url.Values{"scope": {"reports:read runs:write runs:read bogus:thing"}})
		w := e.get(start)
		loc, _ := url.Parse(w.Header().Get("Location"))
		req := loc.Query().Get("request")
		if req == "" {
			t.Fatalf("authorize: %d %s", w.Code, w.Header().Get("Location"))
		}
		info := decodeMap(t, e.do("alice", "GET", "/api/oauth/requests/"+req, ""))
		if fmt.Sprint(info["requested_scopes"]) != "[reports:read runs:read runs:write]" || info["scopes_named"] != true {
			t.Fatalf("requested = %v named = %v", info["requested_scopes"], info["scopes_named"])
		}
		allowed := toStrings(info["allowed_scopes"])
		for _, want := range []string{"reports:read", "runs:write", "schedules:read"} {
			if !slices.Contains(allowed, want) {
				t.Errorf("allowed_scopes lacks %s: %v", want, allowed)
			}
		}
		if fmt.Sprint(info["default_scopes"]) != "[reports:read runs:read runs:write]" {
			t.Fatalf("default = %v", info["default_scopes"])
		}
		// The person unticks runs:write. A scope the account cannot use is refused outright.
		body := func(scopes ...string) string {
			if scopes == nil {
				scopes = []string{}
			}
			b, _ := json.Marshal(map[string]any{"allow": true, "scopes": scopes})
			return string(b)
		}
		decide := func(b string) *httptest.ResponseRecorder {
			return e.doWith("alice", "POST", "/api/oauth/requests/"+req+"/decision", b, map[string]string{stepUpHeader: mcpPassword("alice")})
		}
		wantCode(t, decide(body("reports:write")), 403, "scope_not_allowed")
		wantCode(t, decide(body()), 400, "invalid_scope")
		wantCode(t, decide(`{"allow":true,"level":"read","scopes":["runs:write"]}`), 400, "scope_over_level")
		w = decide(body("reports:read", "runs:read"))
		if w.Code != 200 {
			t.Fatalf("decision: %d %s", w.Code, w.Body.String())
		}
		back, _ := url.Parse(decodeMap(t, w)["redirect"].(string))
		tw := e.exchange(client, back.Query().Get("code"), verifier, oauthTestRedirect)
		if tw.Code != 200 {
			t.Fatalf("token: %d %s", tw.Code, tw.Body.String())
		}
		tm := decodeMap(t, tw)
		if tm["scope"] != "reports:read runs:read" {
			t.Fatalf("scope = %v", tm["scope"])
		}
		access := tm["access_token"].(string)
		row := e.tokenOf(access)
		if row.Scopes != "reports:read runs:read" || row.Level != "read" {
			t.Fatalf("stored = %q level %q", row.Scopes, row.Level)
		}
		got := e.toolNames(access)
		if slices.Contains(got, "start_run") || !slices.Contains(got, "get_run") || !slices.Contains(got, "search_reports") {
			t.Fatalf("tools = %v", got)
		}
		// A refresh keeps the grant.
		rw := e.refresh(client, tm["refresh_token"].(string))
		if rw.Code != 200 || decodeMap(t, rw)["scope"] != "reports:read runs:read" {
			t.Fatalf("refresh: %d %s", rw.Code, rw.Body.String())
		}
		// The metadata documents the registry's account scopes beside the two old levels.
		meta := decodeMap(t, e.get("/.well-known/oauth-authorization-server"))
		supported := toStrings(meta["scopes_supported"])
		if !slices.Contains(supported, "mcp:read") || !slices.Contains(supported, "mcp:account") || !slices.Contains(supported, "runs:write") || slices.Contains(supported, "reports:write") {
			t.Fatalf("scopes_supported = %v", supported)
		}
	})
}

// The old level-only flow is unchanged: no scopes named, no scopes stored, mcp:level answered.
func TestOAuthWithoutScopesKeepsTheLevelFlow(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client, tok := e.connect("alice", "read")
		if tok.Scope != "mcp:read" {
			t.Fatalf("scope = %q", tok.Scope)
		}
		if row := e.tokenOf(tok.Access); row.Scopes != "" || row.Level != "read" {
			t.Fatalf("stored = %q level %q", row.Scopes, row.Level)
		}
		_ = client
		// What an unnamed request ticks: the read scopes; mcp:account ticks everything the account may hold.
		c2 := e.registerClient("Level Assistant", oauthTestRedirect)
		_, challenge := pkcePair("c")
		for scope, wantWrite := range map[string]bool{"": false, "mcp:read": false, "mcp:account": true} {
			w := e.get(authorizeURL(c2, oauthTestRedirect, challenge, "st", url.Values{"scope": {scope}}))
			loc, _ := url.Parse(w.Header().Get("Location"))
			info := decodeMap(t, e.do("alice", "GET", "/api/oauth/requests/"+loc.Query().Get("request"), ""))
			if info["scopes_named"] != false {
				t.Errorf("%q: scopes_named = %v", scope, info["scopes_named"])
			}
			hasWrite := false
			for _, sc := range toStrings(info["requested_scopes"]) {
				hasWrite = hasWrite || strings.HasSuffix(sc, ":write")
			}
			if hasWrite != wantWrite {
				t.Errorf("%q: requested = %v", scope, info["requested_scopes"])
			}
		}
	})
}

// Every /api/v1 route enforces the scope its registration declares (drift between the table and the handler
// would show here): a credential holding exactly that scope is not refused for scope, and one holding
// everything else, or the scope's resource at a lower level, is.
func TestEveryV1RouteEnforcesItsDeclaredScope(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnitAPI(mcpLevelAccount) // these tests are about /api/v1
		e.setRole("alice", "operator")
		machineAll, accountAll := grantableTo(credMachine), grantableTo(credAccount)
		var checked int
		for _, row := range e.s.routeTable {
			if !strings.Contains(row.pattern, " /api/v1/") || row.class != authBearer {
				continue
			}
			scope := row.scope
			if strings.HasPrefix(scope, "notifications:") || strings.HasPrefix(scope, "extensions:") {
				continue // authenticated by the app token's own binding, not by a scope check
			}
			method, path, _ := strings.Cut(row.pattern, " ")
			path = strings.ReplaceAll(path, "{id}", "1")
			if row.pattern == "GET /api/v1/predictions" {
				path += "?symbol=600519"
			}
			holdable, mint := machineAll, func(scopes ...string) string { return e.machineToken(scopes...) }
			if !machineAll.Has(scope) {
				holdable, mint = accountAll, func(scopes ...string) string { return e.mustMintScoped("alice", scopes...) }
			}
			res, level, _ := splitScope(scope)
			exactly := mint(scope)
			// Everything the kind may hold, except what would satisfy this scope.
			rest := holdable.clone()
			delete(rest, res.Name)
			if level == levelWrite && res.hasLevel(levelRead) {
				rest[res.Name] = levelRead
			}
			without := mint(rest.List()...)
			refused := func(tok string) bool {
				w := e.bearer(tok, method, path, `{}`)
				return w.Code == 403 && strings.Contains(w.Body.String(), "insufficient_scope")
			}
			if refused(exactly) {
				t.Errorf("%s: a credential holding exactly %s was refused for scope", row.pattern, scope)
			}
			if !refused(without) {
				t.Errorf("%s: a credential without %s was not refused for scope", row.pattern, scope)
			}
			checked++
		}
		if checked < 20 {
			t.Fatalf("only %d routes were exercised", checked)
		}
	})
}
