package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/batch"
)

// Phase 2 of ADR 0050: the run tools. Tests 8 and 9 of its list, plus the rules each tool shares with the
// browser path it is built on (the run dialog's submit, the tray, the cancel button).

var mcpRunToolNames = []string{"cancel_run", "get_run", "list_my_runs", "list_run_targets", "start_run"}

func allMCPToolNames() []string {
	return sortedNames(slices.Concat(mcpReadTools, mcpRunToolNames, mcpScheduleToolNames))
}

// forMCPRunEnvs is forMCPEnvs with the batch tables of a shared Postgres database cleaned too: the run tools
// read the queue, which is global state.
func forMCPRunEnvs(t *testing.T, fn func(t *testing.T, e *mcpEnv)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		fn(t, newMCPEnv(t))
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		st := pgStore(t, "account_tokens", "batch_items", "batch_jobs", "batch_targets", "app_ou_access", "group_targets", "audit_log")
		fn(t, newMCPEnvOn(t, st))
	})
}

func (e *mcpEnv) setRole(user, role string) {
	e.t.Helper()
	mustExec(e.t, e.s.st, `UPDATE users SET role=? WHERE username=?`, role, user)
}

// closeBatchConsole closes the batch console app (ADR 0048) for the test unit. It is the console's own entry,
// not the run entry point, so it must not take the run tools away.
func (e *mcpEnv) closeBatchConsole() {
	e.t.Helper()
	mustExec(e.t, e.s.st, `DELETE FROM app_ou_access WHERE app_key=? AND group_id=?`, "builtin:batch", e.ou)
	mustExec(e.t, e.s.st, `INSERT INTO app_ou_access(app_key,group_id,enabled) VALUES(?,?,0)`, "builtin:batch", e.ou)
}

// seedRunTarget makes a Dify workflow with a required "code" input and an optional "style" select.
func (e *mcpEnv) seedRunTarget(name string) int64 {
	e.t.Helper()
	cfg := `{"base_url":"http://dify.invalid","api_key":"SECRET-KEY","mode":"workflow","symbol_input":"code",` +
		`"inputs":[{"variable":"code","label":"Stock code","type":"text-input","required":true},` +
		`{"variable":"style","label":"Style","type":"select","required":false,"options":["short","long"]},` +
		`{"variable":"attachment","label":"Attachment","type":"file","required":false}]}`
	id, err := e.s.st.CreateTarget(difyPluginSlug, name, cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// blockQueue puts another account's run in the only slot, so what the tests submit stays queued and the
// engine never calls a workflow.
func (e *mcpEnv) blockQueue(target int64) {
	e.t.Helper()
	if e.s.st.GetUser("carol") == nil {
		e.addReader("carol", e.ou)
	}
	id, err := e.s.st.CreateBatchJob(target, 1, 0, "carol", []map[string]string{{"code": "000001"}}, "normal")
	if err != nil {
		e.t.Fatal(err)
	}
	items := e.s.st.BatchJobItems(id)
	if len(items) != 1 || !e.s.st.MarkItemRunning(items[0].ID) {
		e.t.Fatal("could not occupy the queue")
	}
	e.s.st.MarkJobRunning(id)
}

// runner is an account that may run: alice as an operator, with a target and the queue blocked.
func (e *mcpEnv) runner() (tok string, target int64) {
	e.t.Helper()
	e.setRole("alice", "operator")
	target = e.seedRunTarget("Daily " + strconv.FormatInt(time.Now().UnixNano()%100000, 10))
	e.blockQueue(target)
	return e.mint("alice", "account", 5), target
}

// apiRunner is runner for a test that starts runs over /api/v1: the unit's API level is opened and the token is
// made for both surfaces.
func (e *mcpEnv) apiRunner() (tok string, target int64) {
	e.t.Helper()
	e.setUnitAPI(mcpLevelAccount)
	e.setRole("alice", "operator")
	target = e.seedRunTarget("Daily " + strconv.FormatInt(time.Now().UnixNano()%100000, 10))
	e.blockQueue(target)
	return e.mintAPI("alice", "account", 5), target
}

func (e *mcpEnv) tokenID(raw string) int64 {
	e.t.Helper()
	var id int64
	if err := e.s.st.queryRow(`SELECT id FROM account_tokens WHERE token_hash=?`, tokenDigest(raw)).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *mcpEnv) runAuditRows(action, targetID string) []map[string]any {
	e.t.Helper()
	rows, err := e.s.st.query(`SELECT actor,COALESCE(detail,'') FROM audit_log WHERE action=? AND target_id=? ORDER BY id`, action, targetID)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var actor, detail string
		if err := rows.Scan(&actor, &detail); err != nil {
			e.t.Fatal(err)
		}
		m := map[string]any{}
		json.Unmarshal([]byte(detail), &m)
		m["_actor"] = actor
		out = append(out, m)
	}
	return out
}

func jobOf(t *testing.T, e *mcpEnv, id int64) BatchJob {
	t.Helper()
	j, ok := e.s.st.GetBatchJob(id)
	if !ok {
		t.Fatalf("no job %d", id)
	}
	return j
}

// 8. Phase 2: an account credential without run_batch does not see the run tools and is refused if it calls
// one anyway; below `account` they are absent whatever the role. The batch console's switch is not a gate.
func TestMCPRunToolsAreListedOnlyWhenTheBrowserWouldAllowTheRun(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		target := e.seedRunTarget("Daily")
		args := map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600519"}}}

		// A reader (no run_batch): the five read tools only, and start_run is unknown to it.
		tok := e.mint("alice", "account", 5)
		if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, sortedNames(mcpReadTools)) {
			t.Fatalf("a reader sees %v", got)
		}
		if res := e.call(tok, "start_run", args); !res.IsError {
			t.Fatal("a reader started a run")
		}

		// An operator on an account credential sees all ten.
		e.setRole("alice", "operator")
		if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, allMCPToolNames()) {
			t.Fatalf("an operator sees %v, want %v", got, allMCPToolNames())
		}
		// ...but not on a read credential, nor when the OU is narrowed to read.
		readTok := e.mint("alice", "read", 5)
		if got := sortedNames(e.toolNames(readTok)); !slices.Equal(got, sortedNames(mcpReadTools)) {
			t.Fatalf("a read credential sees %v", got)
		}
		if res := e.call(readTok, "start_run", args); !res.IsError {
			t.Fatal("a read credential started a run")
		}
		e.setUnit(mcpLevelRead, 30)
		if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, sortedNames(mcpReadTools)) {
			t.Fatalf("an account credential in a read unit sees %v", got)
		}
		e.setUnit(mcpLevelAccount, 30)

		// The batch console app closed for the OU does not take the run tools away: the browser's Run analysis
		// button needs only run_batch, and so does MCP. An administrator likewise.
		for _, role := range []string{"operator", "admin"} {
			e.setRole("alice", role)
			e.closeBatchConsole()
			if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, allMCPToolNames()) {
				t.Fatalf("%s with the batch console closed sees %v", role, got)
			}
		}
		// Losing the role takes them away again on the next call.
		e.setRole("alice", "user")
		if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, sortedNames(mcpReadTools)) {
			t.Fatalf("after losing run_batch: %v", got)
		}
	})
}

func TestMCPRunToolsHaveStrictSchemasAndTellTheModelToPoll(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok, _ := e.runner()
	w := e.rpc(tok, "tools/list", map[string]any{})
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
		if ap, ok := tl.InputSchema["additionalProperties"]; !ok || ap != false {
			t.Errorf("%s: additionalProperties = %v, want false", tl.Name, ap)
		}
		switch tl.Name {
		case "start_run":
			for _, want := range []string{"get_run", "poll_after_seconds", "minutes"} {
				if !strings.Contains(tl.Description, want) {
					t.Errorf("start_run's description must tell the model about %q: %s", want, tl.Description)
				}
			}
			if tl.Annotations["readOnlyHint"] == true {
				t.Error("start_run is marked read-only")
			}
		case "get_run":
			if !strings.Contains(tl.Description, "poll_after_seconds") {
				t.Errorf("get_run's description must say when to ask again: %s", tl.Description)
			}
		case "cancel_run":
			if tl.Annotations["destructiveHint"] != true {
				t.Error("cancel_run is not marked destructive")
			}
		}
	}
	// The SDK this build pins has no task mechanism, so none is advertised (ADR 0050, "Getting a run's result back").
	w = e.rpc(tok, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "t", "version": "1"}})
	if strings.Contains(w.Body.String(), `"tasks"`) {
		t.Errorf("the server advertises a task capability: %s", w.Body.String())
	}
}

func TestMCPRunToolsRefuseUnknownFieldsAndOutOfRangeValues(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok, target := e.runner()
	rows := []map[string]string{{"code": "600519"}}
	many := make([]map[string]string, mcpRunMaxRows+1)
	for i := range many {
		many[i] = map[string]string{"code": "600519"}
	}
	for _, c := range []struct {
		tool string
		args any
	}{
		{"list_run_targets", map[string]any{"x": 1}},
		{"start_run", map[string]any{"target_id": target, "rows": rows, "admin": true}},
		{"start_run", map[string]any{"target_id": target, "rows": []any{}}},
		{"start_run", map[string]any{"target_id": target, "rows": many}},
		{"start_run", map[string]any{"target_id": target}},
		{"start_run", map[string]any{"target_id": 0, "rows": rows}},
		{"start_run", map[string]any{"target_id": target, "rows": rows, "priority": "9"}},
		{"start_run", map[string]any{"target_id": target, "rows": rows, "max_retries": 4}},
		{"start_run", map[string]any{"target_id": target, "rows": []any{map[string]any{"code": 1}}}},
		{"start_run", map[string]any{"target_id": target, "rows": []any{map[string]any{"code": strings.Repeat("x", mcpRunValueMaxBytes+1)}}}},
		{"get_run", map[string]any{"id": 0}},
		{"get_run", map[string]any{"id": "1"}},
		{"cancel_run", map[string]any{"id": 1, "force": true}},
		{"list_my_runs", map[string]any{"limit": 51}},
		{"list_my_runs", map[string]any{"offset": -1}},
	} {
		if res := e.call(tok, c.tool, c.args); !res.IsError {
			t.Errorf("%s %v was accepted: %s", c.tool, c.args, res.text())
		}
	}
	if n := e.s.st.ActiveJobCount("alice"); n != 0 {
		t.Fatalf("a refused call left %d runs behind", n)
	}
}

// list_run_targets is the run dialog's list: the same ids, the allow-list of a restricted OU applied, and
// never the workflow's key.
func TestMCPListRunTargetsIsTheRunDialogsList(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, allowed := e.runner()
		hidden := e.seedRunTarget("Hidden")
		browser := func() []int64 {
			w := e.do("alice", "GET", "/api/admin/batch/targets", "")
			if w.Code != 200 {
				t.Fatalf("browser targets: %d %s", w.Code, w.Body.String())
			}
			var r struct{ Targets []struct{ ID int64 } }
			json.Unmarshal(w.Body.Bytes(), &r)
			var ids []int64
			for _, x := range r.Targets {
				ids = append(ids, x.ID)
			}
			slices.Sort(ids)
			return ids
		}
		mcpIDs := func() (ids []int64, out mcpListTargetsOut, raw string) {
			res := e.call(tok, "list_run_targets", map[string]any{})
			if res.IsError {
				t.Fatalf("list_run_targets: %s", res.text())
			}
			json.Unmarshal(res.StructuredContent, &out)
			for _, x := range out.Targets {
				ids = append(ids, x.ID)
			}
			slices.Sort(ids)
			return ids, out, string(res.StructuredContent)
		}

		// Unrestricted: everything, and the same as the browser.
		ids, out, raw := mcpIDs()
		if !slices.Equal(ids, browser()) || len(ids) < 2 {
			t.Fatalf("mcp %v, browser %v", ids, browser())
		}
		if strings.Contains(raw, "SECRET-KEY") || strings.Contains(raw, "dify.invalid") {
			t.Fatalf("the list leaks the workflow's configuration: %s", raw)
		}
		var found *mcpRunTarget
		for i := range out.Targets {
			if out.Targets[i].ID == allowed {
				found = &out.Targets[i]
			}
		}
		if found == nil || found.Mode != "workflow" || !strings.Contains(fmt.Sprint(found.Inputs), "code") || out.MaxRowsPerRun != mcpRunMaxRows {
			t.Fatalf("the workflow's description is missing its inputs: %+v", out)
		}

		// A restricted unit sees only its allow-list, in both.
		st := e.s.st
		st.SetGroupRestricted(e.ou, true)
		if err := st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: allowed}}); err != nil {
			t.Fatal(err)
		}
		ids, _, _ = mcpIDs()
		if !slices.Equal(ids, []int64{allowed}) || !slices.Equal(browser(), ids) {
			t.Fatalf("restricted: mcp %v, browser %v, want only %d (not %d)", ids, browser(), allowed, hidden)
		}
		// And starting the hidden one is refused.
		res := e.call(tok, "start_run", map[string]any{"target_id": hidden, "rows": []map[string]string{{"code": "600519"}}})
		if !res.IsError || e.s.st.ActiveJobCount("alice") != 0 {
			t.Fatalf("a workflow outside the allow-list was run: %s", res.text())
		}
	})
}

// 8. start_run: the run is queued for the caller, shows in My tasks, and the audit row is the browser's with
// the credential named.
func TestMCPStartRunQueuesTheRunAndAuditsItWithTheCredential(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		tokID := e.tokenID(tok)

		var out mcpStartRunOut
		e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600519", "style": "short"}}}, &out)
		if out.Run == nil || out.Run.ID == 0 || out.Run.Status != "queued" || out.Run.Done || out.Run.PollAfterSeconds <= 0 {
			t.Fatalf("start_run answered %+v", out)
		}
		if out.Run.Ahead == nil || *out.Run.Ahead != 0 || out.Run.Rows != 1 || out.Run.Counts.Queued != 1 {
			t.Fatalf("queue info: %+v", out.Run)
		}
		job := jobOf(t, e, out.Run.ID)
		if job.CreatedBy != "alice" || job.Total != 1 {
			t.Fatalf("job %+v", job)
		}

		// The same submission through the browser, to compare the audit rows key for key.
		body := fmt.Sprintf(`{"target_id":%d,"concurrency":1,"surface":"run","rows":[{"code":"600519","style":"short"}]}`, target)
		w := e.do("alice", "POST", "/api/admin/batch/jobs", body)
		if w.Code != 200 {
			t.Fatalf("browser submit: %d %s", w.Code, w.Body.String())
		}
		browserJob := int64(decodeMap(t, w)["job_id"].(float64))

		mcpAudit := e.runAuditRows("run.submit", strconv.FormatInt(out.Run.ID, 10))
		browserAudit := e.runAuditRows("run.submit", strconv.FormatInt(browserJob, 10))
		if len(mcpAudit) != 1 || len(browserAudit) != 1 {
			t.Fatalf("audit rows: mcp %d, browser %d", len(mcpAudit), len(browserAudit))
		}
		a, b := mcpAudit[0], browserAudit[0]
		if a["_actor"] != "alice" || a["via"] != "mcp" || a["token_id"] != float64(tokID) {
			t.Fatalf("the audit row does not name the credential: %v", a)
		}
		for k, v := range b {
			if k == "_actor" {
				continue
			}
			if fmt.Sprint(a[k]) != fmt.Sprint(v) {
				t.Errorf("audit field %q: mcp %v, browser %v", k, a[k], v)
			}
		}
		if _, leaked := b["via"]; leaked {
			t.Error("the browser's audit row names a credential")
		}

		// The run is in the tray, like any run of the account.
		w = e.do("alice", "GET", "/api/tasks?limit=50", "")
		if !strings.Contains(w.Body.String(), fmt.Sprintf(`"id":"%d"`, out.Run.ID)) {
			t.Fatalf("the run is not in My tasks: %s", w.Body.String())
		}

		// A batch of rows is the batch surface, and one row each.
		var batchOut mcpStartRunOut
		e.callOK(tok, "start_run", map[string]any{"target_id": target,
			"rows": []map[string]string{{"code": "600519"}, {"code": "000001"}, {"code": "000002"}}, "max_retries": 1}, &batchOut)
		if batchOut.Run == nil || batchOut.Run.Rows != 3 || jobOf(t, e, batchOut.Run.ID).MaxRetries != 1 {
			t.Fatalf("batch: %+v", batchOut)
		}
		if got := e.runAuditRows("run.submit", strconv.FormatInt(batchOut.Run.ID, 10)); len(got) != 1 || got[0]["surface"] != "batch" {
			t.Fatalf("batch audit: %v", got)
		}
		// Two queued runs are ahead of nothing but the blocker: the third waits behind the second.
		var again mcpRunState
		e.callOK(tok, "get_run", map[string]any{"id": batchOut.Run.ID}, &again)
		if again.Ahead == nil || *again.Ahead < 1 {
			t.Fatalf("the later run should have runs ahead of it: %+v", again)
		}
	})
}

func TestMCPStartRunValidatesRowsAgainstTheWorkflow(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok, target := e.runner()
	for name, rows := range map[string][]map[string]string{
		"a missing required input": {{"style": "short"}},
		"a blank required input":   {{"code": "   "}},
		"an unknown input":         {{"code": "600519", "bogus": "x"}},
		"a bad select value":       {{"code": "600519", "style": "medium"}},
		"a file input":             {{"code": "600519", "attachment": "f"}},
		"a bad second row":         {{"code": "600519"}, {"style": "short"}},
	} {
		if res := e.call(tok, "start_run", map[string]any{"target_id": target, "rows": rows}); !res.IsError {
			t.Errorf("%s was accepted", name)
		}
	}
	// A reserved input is dropped as in the browser, not stored.
	var out mcpStartRunOut
	e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600519", "_rp_owner_token": "forged"}}}, &out)
	if out.Run == nil {
		t.Fatal("a reserved input blocked the run")
	}
	for _, it := range e.s.st.BatchJobItems(out.Run.ID) {
		if strings.Contains(it.Inputs, "forged") {
			t.Fatalf("a reserved input was stored: %s", it.Inputs)
		}
	}
	// An unknown workflow and a bad schedule are refused without queueing.
	before := e.s.st.ActiveJobCount("alice")
	for _, args := range []map[string]any{
		{"target_id": target + 1000, "rows": []map[string]string{{"code": "1"}}},
		{"target_id": target, "rows": []map[string]string{{"code": "1"}}, "run_at": "tomorrow-ish"},
	} {
		if res := e.call(tok, "start_run", args); !res.IsError {
			t.Errorf("%v was accepted", args)
		}
	}
	if e.s.st.ActiveJobCount("alice") != before {
		t.Fatal("a refused call queued a run")
	}
}

func TestMCPStartRunSchedulesWithRunAt(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok, target := e.runner()
	at := time.Now().Add(3 * time.Hour).UTC().Format(time.RFC3339)
	var out mcpStartRunOut
	e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600519"}}, "run_at": at}, &out)
	if out.Run == nil || !out.Run.Scheduled || out.Run.Ahead != nil || out.Run.RunAt == "" || out.Run.PollAfterSeconds < 60 {
		t.Fatalf("a scheduled run: %+v", out.Run)
	}
	// Reported as a UTC instant (RFC 3339 with a zone), whatever zone the server stores wall-clock time in.
	if _, err := time.Parse(time.RFC3339, out.Run.RunAt); err != nil || !strings.HasSuffix(out.Run.RunAt, "Z") {
		t.Fatalf("run_at %q is not UTC RFC 3339: %v", out.Run.RunAt, err)
	}
	if want := mcpLocalTime(jobOf(t, e, out.Run.ID).RunAt); out.Run.RunAt != want {
		t.Fatalf("run_at stored %q, reported %q", want, out.Run.RunAt)
	}
	if got, _ := time.Parse(time.RFC3339, out.Run.RunAt); got.Sub(time.Now().Add(3*time.Hour)).Abs() > time.Minute {
		t.Fatalf("run_at %v is not the requested instant %s", got, at)
	}
}

// 8. The run quota, urgent tickets, the active-run cap and the run window apply as in the browser: the same
// submission is refused the same way on both entrances.
func TestMCPStartRunAppliesTheBrowsersQuotaPriorityAndLimits(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		st := e.s.st
		st.SetGroupRestricted(e.ou, true)
		if err := st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: target}}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetGroupDailyQuota(e.ou, quotaPtr(2), QuotaDay); err != nil {
			t.Fatal(err)
		}
		row := []map[string]string{{"code": "600519"}}
		browser := func(rows string) *httpResult {
			w := e.do("alice", "POST", "/api/admin/batch/jobs", fmt.Sprintf(`{"target_id":%d,"surface":"run","rows":%s}`, target, rows))
			return &httpResult{w.Code, w.Body.String()}
		}

		// The quota shows in list_run_targets, then two rows spend it.
		var lt mcpListTargetsOut
		e.callOK(tok, "list_run_targets", map[string]any{}, &lt)
		if !lt.RunQuota.Limited || lt.RunQuota.Limit != 2 || lt.RunQuota.Remaining != 2 {
			t.Fatalf("quota: %+v", lt.RunQuota)
		}
		var out mcpStartRunOut
		e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600519"}, {"code": "000001"}}}, &out)
		// Over quota on the next submit, through either door; the message names the numbers.
		if r := browser(`[{"code":"600519"}]`); r.code != http.StatusTooManyRequests || !strings.Contains(r.body, "quota_exceeded") {
			t.Fatalf("browser over quota: %d %s", r.code, r.body)
		}
		res := e.call(tok, "start_run", map[string]any{"target_id": target, "rows": row})
		if !res.IsError || !strings.Contains(res.text(), "quota") || !strings.Contains(res.text(), "2 of 2") {
			t.Fatalf("mcp over quota: %v %s", res.IsError, res.text())
		}
		if n := e.s.st.RunsToday("alice", time.Now().Truncate(24*time.Hour)); n != 2 {
			t.Fatalf("the refused calls spent quota: %d rows counted", n)
		}
		lt = mcpListTargetsOut{}
		e.callOK(tok, "list_run_targets", map[string]any{}, &lt)
		if lt.RunQuota.Remaining != 0 {
			t.Fatalf("remaining after the spend: %+v", lt.RunQuota)
		}

		// Urgent: the lane is off by default, so the call is queued at its normal priority and says so;
		// once on, with unlimited tickets, it runs urgent, as the browser's does.
		if err := st.SetGroupDailyQuota(e.ou, quotaPtr(0), QuotaDay); err != nil {
			t.Fatal(err)
		}
		out = mcpStartRunOut{}
		e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": row, "priority": "urgent"}, &out)
		if !out.Downgraded || out.Priority == "urgent" || out.Note == "" || jobOf(t, e, out.Run.ID).Priority == "urgent" {
			t.Fatalf("urgent with the lane off: %+v", out)
		}
		st.SetSetting("batch_urgent_enabled", "1")
		mustExec(t, st, `UPDATE user_groups SET urgent_unlimited=1, allow_urgent=1 WHERE id=?`, e.ou)
		out = mcpStartRunOut{}
		e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": row, "priority": "urgent"}, &out)
		if out.Downgraded || out.Priority != "urgent" || jobOf(t, e, out.Run.ID).Priority != "urgent" {
			t.Fatalf("urgent with the lane on: %+v", out)
		}
		// idle is open to anyone and lowers the priority.
		out = mcpStartRunOut{}
		e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": row, "priority": "idle"}, &out)
		if jobOf(t, e, out.Run.ID).Priority != "idle" {
			t.Fatalf("idle: %+v", jobOf(t, e, out.Run.ID))
		}

		// The active-run cap of the unit (max queued) refuses both the same way.
		active := st.ActiveJobCount("alice")
		mustExec(t, st, `UPDATE user_groups SET max_queued=? WHERE id=?`, active, e.ou)
		if r := browser(`[{"code":"600519"}]`); r.code != http.StatusConflict {
			t.Fatalf("browser over the cap: %d %s", r.code, r.body)
		}
		if res := e.call(tok, "start_run", map[string]any{"target_id": target, "rows": row}); !res.IsError || !strings.Contains(res.text(), "maximum number of active runs") {
			t.Fatalf("mcp over the cap: %v %s", res.IsError, res.text())
		}
	})
}

type httpResult struct {
	code int
	body string
}

// The admin cannot buy a higher priority through MCP: the enum has no number, and an admin's own base
// priority is the portal's, as in the dialog.
func TestMCPStartRunNormalPriorityResolvesTheAccountsBase(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok, target := e.runner()
	var out mcpStartRunOut
	e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600519"}}, "priority": "normal"}, &out)
	if want := strconv.Itoa(e.s.resolveBasePriority("alice")); jobOf(t, e, out.Run.ID).Priority != want {
		t.Fatalf("priority %q, want the account's base %q", jobOf(t, e, out.Run.ID).Priority, want)
	}
}

// 9. get_run: not found for another account's run, whatever the caller's role; the finished answer lists the
// reports the caller may read and no others, and get_report reads them.
func TestMCPGetRunIsPrivateAndListsOnlyReadableReports(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		st := e.s.st
		e.addReader("bob", e.ou)
		e.setRole("bob", "operator")
		bobTok := e.mint("bob", "account", 5)

		job, err := st.CreateBatchJob(target, 1, 0, "alice", []map[string]string{{"code": "600519"}, {"code": "600520"}}, "normal")
		if err != nil {
			t.Fatal(err)
		}
		runLabel := fmt.Sprintf("dify-run-%d", time.Now().UnixNano())
		items := st.BatchJobItems(job)
		if err := st.FinishItem(items[0].ID, batch.Ok, 1, runLabel, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.FinishItem(items[1].ID, batch.Failed, 1, "", "model timed out\nafter 60s"); err != nil {
			t.Fatal(err)
		}
		if err := st.FinishJob(job, false); err != nil {
			t.Fatal(err)
		}

		// Two reports carry the run's label; alice is restricted and has the grant for only one of the versions.
		st.SetGroupRestricted(e.ou, true)
		seq := time.Now().UnixNano() % 1000000
		okVer, noVer := fmt.Sprintf("okv%d", seq), fmt.Sprintf("nov%d", seq)
		otherOU := seedOU(t, st, 0, nil)
		for ver, grantee := range map[string]int64{okVer: e.ou, noVer: otherOU} {
			if err := st.SaveVersion(ReportVersion{Name: ver, Label: ver, Visibility: VisibilityAll}); err != nil {
				t.Fatal(err)
			}
			if err := st.SetVersionGrants(ver, []string{groupPrincipal(grantee)}); err != nil {
				t.Fatal(err)
			}
		}
		sym := fmt.Sprintf("6%05d", seq%100000)
		mine := e.seedLabelled(sym, "Mine "+sym, okVer, runLabel)
		hidden := e.seedLabelled(sym, "Hidden "+sym, noVer, runLabel)

		var got mcpRunState
		e.callOK(tok, "get_run", map[string]any{"id": job}, &got)
		if !got.Done || got.Status != "finished" || got.PollAfterSeconds != 0 || got.Counts.Succeeded != 1 || got.Counts.Failed != 1 {
			t.Fatalf("finished run: %+v", got)
		}
		if len(got.Errors) != 1 || got.Errors[0].Row != 1 || strings.Contains(got.Errors[0].Error, "\n") || !strings.Contains(got.Errors[0].Error, "timed out") {
			t.Fatalf("errors: %+v", got.Errors)
		}
		ids := []int64{}
		for _, r := range got.Reports {
			ids = append(ids, r.ID)
			if r.Title == "" {
				t.Error("a report without a title")
			}
		}
		if !slices.Contains(ids, mine) || slices.Contains(ids, hidden) {
			t.Fatalf("reports %v: want %d and never %d", ids, mine, hidden)
		}
		var rep mcpGetReportOut
		e.callOK(tok, "get_report", map[string]any{"id": mine}, &rep)
		if rep.ID != mine {
			t.Fatalf("get_report: %+v", rep)
		}
		if res := e.call(tok, "get_report", map[string]any{"id": hidden}); !res.IsError {
			t.Fatal("the hidden report was readable")
		}

		// Another account's run, even an operator's and an administrator's, answers like a missing one.
		missing := e.call(bobTok, "get_run", map[string]any{"id": job + 100000})
		other := e.call(bobTok, "get_run", map[string]any{"id": job})
		if !other.IsError || other.text() != missing.text() || !strings.Contains(other.text(), "not found") {
			t.Fatalf("bob reading alice's run: %v %q vs missing %q", other.IsError, other.text(), missing.text())
		}
		e.setRole("bob", "admin")
		if res := e.call(bobTok, "get_run", map[string]any{"id": job}); !res.IsError {
			t.Fatal("an administrator read another account's run through MCP")
		}
	})
}

// seedLabelled ingests a report under a run label, like the workflow does.
func (e *mcpEnv) seedLabelled(symbol, title, version, runID string) int64 {
	e.t.Helper()
	id, _, err := e.s.st.UpsertReport(Rep{Symbol: symbol, Name: "N" + symbol, Date: "2026-12-01", RType: "note",
		Kind: "alpha", Title: title, MD: "body of " + title, Version: version, RunID: runID})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func TestMCPGetRunWhileQueuedAndRunning(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok, target := e.runner()
	var first, second mcpStartRunOut
	e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "1"}}}, &first)
	e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "2"}}}, &second)
	var st mcpRunState
	e.callOK(tok, "get_run", map[string]any{"id": second.Run.ID}, &st)
	if st.Status != "queued" || st.Done || st.Ahead == nil || *st.Ahead != 1 || len(st.Reports) != 0 || !strings.Contains(st.Note, "not finished") {
		t.Fatalf("queued run: %+v", st)
	}
	if st.PollAfterSeconds <= first.Run.PollAfterSeconds {
		t.Fatalf("a run further back should be asked about later: %d vs %d", st.PollAfterSeconds, first.Run.PollAfterSeconds)
	}
	// Running: counts follow the rows live, and there is no queue position.
	items := e.s.st.BatchJobItems(first.Run.ID)
	e.s.st.MarkItemRunning(items[0].ID)
	e.s.st.MarkJobRunning(first.Run.ID)
	st = mcpRunState{}
	e.callOK(tok, "get_run", map[string]any{"id": first.Run.ID}, &st)
	if st.Status != "running" || st.Ahead != nil || st.Counts.Running != 1 || st.PollAfterSeconds != 60 {
		t.Fatalf("running run: %+v", st)
	}
	// A finished run whose reports are not attached says so instead of an empty list.
	if err := e.s.st.FinishItem(items[0].ID, batch.Ok, 1, "unlabelled", ""); err != nil {
		t.Fatal(err)
	}
	e.s.st.FinishJob(first.Run.ID, false)
	st = mcpRunState{}
	e.callOK(tok, "get_run", map[string]any{"id": first.Run.ID}, &st)
	if !st.Done || len(st.Reports) != 0 || !strings.Contains(st.Note, "search_reports") || strings.Contains(st.Note, "later") {
		t.Fatalf("finished without reports: %+v", st)
	}
}

// list_my_runs: only the caller's own, newest first, in pages that join to the whole.
func TestMCPListMyRunsPagesNewestFirstAndOnlyTheCallersOwn(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		e.addReader("bob", e.ou)
		e.setRole("bob", "operator")
		var ids []int64
		for i := 0; i < 5; i++ {
			var out mcpStartRunOut
			e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": strconv.Itoa(600000 + i)}}}, &out)
			ids = append(ids, out.Run.ID)
		}
		if _, err := e.s.st.CreateBatchJob(target, 1, 0, "bob", []map[string]string{{"code": "1"}}, "normal"); err != nil {
			t.Fatal(err)
		}
		// One of alice's has finished: terminal runs are listed too.
		items := e.s.st.BatchJobItems(ids[0])
		e.s.st.FinishItem(items[0].ID, batch.Ok, 1, "x", "")
		e.s.st.FinishJob(ids[0], false)

		var got []int64
		offset := 0
		for page := 0; page < 5; page++ {
			var out mcpListRunsOut
			e.callOK(tok, "list_my_runs", map[string]any{"limit": 2, "offset": offset}, &out)
			if out.Total != 5 || out.Offset != offset || len(out.Items) > 2 {
				t.Fatalf("page %d: %+v", page, out)
			}
			for _, it := range out.Items {
				got = append(got, it.ID)
				if it.Workflow == "" || it.CreatedAt == "" || it.Status == "" {
					t.Errorf("a thin summary: %+v", it)
				}
			}
			if !out.HasMore {
				break
			}
			offset += len(out.Items)
		}
		want := slices.Clone(ids)
		slices.Reverse(want)
		if !slices.Equal(got, want) {
			t.Fatalf("pages joined %v, want newest first %v", got, want)
		}
		var first mcpListRunsOut
		e.callOK(tok, "list_my_runs", map[string]any{}, &first)
		if len(first.Items) != 5 || first.HasMore {
			t.Fatalf("default page: %+v", first)
		}
		last := first.Items[len(first.Items)-1]
		if !last.Done || last.Status != "finished" || last.Counts.Succeeded != 1 || last.FinishedAt == "" {
			t.Fatalf("the finished run: %+v", last)
		}
		// Past the end is empty, not an error.
		var past mcpListRunsOut
		e.callOK(tok, "list_my_runs", map[string]any{"offset": 100}, &past)
		if len(past.Items) != 0 || past.HasMore || past.Total != 5 {
			t.Fatalf("past the end: %+v", past)
		}
	})
}

// cancel_run: the caller's own queued run is cancelled by the browser's path and audited with the credential;
// someone else's, or a missing one, is not found; a finished one is left alone.
func TestMCPCancelRunIsOwnRunsOnlyAndAuditedWithTheCredential(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		e.addReader("bob", e.ou)
		e.setRole("bob", "admin")
		bobTok := e.mint("bob", "account", 5)
		var out mcpStartRunOut
		e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "1"}}}, &out)
		id := out.Run.ID

		// Not found for another account, an administrator included: an assistant acts for its person alone.
		missing := e.call(bobTok, "cancel_run", map[string]any{"id": id + 100000})
		other := e.call(bobTok, "cancel_run", map[string]any{"id": id})
		if !other.IsError || other.text() != missing.text() || jobOf(t, e, id).Status != "queued" {
			t.Fatalf("bob cancelling alice's run: %v %q (status %s)", other.IsError, other.text(), jobOf(t, e, id).Status)
		}

		var c mcpCancelRunOut
		e.callOK(tok, "cancel_run", map[string]any{"id": id}, &c)
		if !c.Cancelled || c.Status != "cancelled" || jobOf(t, e, id).Status != "cancelled" {
			t.Fatalf("cancel: %+v", c)
		}
		rows := e.runAuditRows("run.cancel", strconv.FormatInt(id, 10))
		if len(rows) != 1 || rows[0]["via"] != "mcp" || rows[0]["token_id"] != float64(e.tokenID(tok)) || rows[0]["_actor"] != "alice" || rows[0]["owner"] != "alice" {
			t.Fatalf("cancel audit: %v", rows)
		}
		// The browser's cancel writes the same row without the credential.
		var out2 mcpStartRunOut
		e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "2"}}}, &out2)
		if w := e.do("alice", "POST", fmt.Sprintf("/api/admin/batch/jobs/%d/cancel", out2.Run.ID), ""); w.Code != 200 {
			t.Fatalf("browser cancel: %d %s", w.Code, w.Body.String())
		}
		br := e.runAuditRows("run.cancel", strconv.FormatInt(out2.Run.ID, 10))
		if len(br) != 1 || br[0]["owner"] != "alice" || br[0]["via"] != nil {
			t.Fatalf("browser cancel audit: %v", br)
		}

		// Cancelling again changes nothing and writes nothing.
		e.callOK(tok, "cancel_run", map[string]any{"id": id}, &c)
		if c.Cancelled || c.Status != "cancelled" || len(e.runAuditRows("run.cancel", strconv.FormatInt(id, 10))) != 1 {
			t.Fatalf("second cancel: %+v", c)
		}
	})
}

// A run started through MCP gives the account the same in-portal notification when it finishes as a run
// started in the browser: the notification keys on the job's owner, not on how it was submitted.
func TestMCPRunNotifiesTheOwnerLikeABrowserRun(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok, target := e.runner()
	st := e.s.st
	var out mcpStartRunOut
	e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "1"}}}, &out)
	w := e.do("alice", "POST", "/api/admin/batch/jobs", fmt.Sprintf(`{"target_id":%d,"surface":"run","rows":[{"code":"1"}]}`, target))
	browserJob := int64(decodeMap(t, w)["job_id"].(float64))

	if err := st.InsertNotificationChannel(NotificationChannel{ID: "run-inbox", Adapter: "inbox", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNotificationRoute(NotificationRoute{ID: "run-inbox-rule", ChannelID: "run-inbox", Events: EventBatchFinished,
		RecipientMode: "creator", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{out.Run.ID, browserJob} {
		if err := st.FinishJob(id, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.s.recoverJobNotifications(); err != nil {
		t.Fatal(err)
	}
	for _, job := range []int64{out.Run.ID, browserJob} {
		var n int
		st.queryRow(`SELECT COUNT(*) FROM notification_events WHERE event_type=? AND resource_type='job' AND resource_id LIKE ?`,
			EventBatchFinished, strconv.FormatInt(job, 10)+"@%").Scan(&n)
		if n != 1 {
			t.Fatalf("job %d: %d completion events, want 1", job, n)
		}
	}
	// One inbox entry per finished run, both for the account that started it.
	var n int
	st.queryRow(`SELECT COUNT(*) FROM notification_recipients WHERE username='alice'`).Scan(&n)
	if n != 2 {
		t.Fatalf("alice has %d inbox entries for two finished runs, want 2", n)
	}
}

// The per-credential ceiling applies to the run tools like the read tools.
func TestMCPRunToolsAreRateLimitedPerCredential(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok, target := e.runner()
	e.s.mcpRatePerMin = 3
	other := e.mint("bob", "account", 5)
	for i := 0; i < 3; i++ {
		if res := e.call(tok, "list_my_runs", map[string]any{}); res.IsError {
			t.Fatalf("call %d: %s", i, res.text())
		}
	}
	w := e.rpc(tok, "tools/call", map[string]any{"name": "start_run", "arguments": map[string]any{"target_id": target, "rows": []map[string]string{{"code": "1"}}}})
	wantCode(t, w, 429, "rate_limited")
	if e.s.st.ActiveJobCount("alice") != 0 {
		t.Fatal("a rate-limited start_run queued a run")
	}
	// Another credential is unaffected.
	if w := e.rpc(other, "tools/list", map[string]any{}); w.Code != 200 {
		t.Fatalf("another credential: %d", w.Code)
	}
}

// seedModeTarget makes a Dify target of the given app mode with surfaces set by the caller.
func (e *mcpEnv) seedModeTarget(name, mode, surfaces string, inputs string) int64 {
	e.t.Helper()
	cfg := `{"base_url":"http://dify.invalid","api_key":"SECRET-KEY","mode":"` + mode + `","symbol_input":"code","inputs":` + inputs + `}`
	id, err := e.s.st.CreateTarget(difyPluginSlug, name, cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	if surfaces != "" {
		mustExec(e.t, e.s.st, `UPDATE batch_targets SET surfaces=? WHERE id=?`, surfaces, id)
	}
	return id
}

const mcpCodeInput = `[{"variable":"code","label":"Stock code","type":"text-input","required":true}]`

// A run-only workflow refuses a multi-row call, an agent-chat app is neither listed nor startable, and a
// required file input is refused.
func TestMCPRunTargetsHonourModeSurfacesAndFiles(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, _ := e.runner()
		runOnly := e.seedModeTarget("RunOnly", "workflow", SurfaceRun, mcpCodeInput)
		agent := e.seedModeTarget("Agent", "agent-chat", "", mcpCodeInput)
		needsFile := e.seedModeTarget("NeedsFile", "workflow", "",
			`[{"variable":"code","label":"Code","type":"text-input","required":false},{"variable":"doc","label":"Doc","type":"file","required":true}]`)

		var lt mcpListTargetsOut
		e.callOK(tok, "list_run_targets", map[string]any{}, &lt)
		var listed []int64
		for _, x := range lt.Targets {
			listed = append(listed, x.ID)
			if x.ID == runOnly && !slices.Equal(x.Surfaces, []string{SurfaceRun}) {
				t.Fatalf("surfaces of the run-only workflow: %v", x.Surfaces)
			}
		}
		if !slices.Contains(listed, runOnly) || slices.Contains(listed, agent) {
			t.Fatalf("listed %v: want the run-only workflow %d and never the agent %d", listed, runOnly, agent)
		}

		one := []map[string]string{{"code": "600519"}}
		if res := e.call(tok, "start_run", map[string]any{"target_id": runOnly, "rows": one}); res.IsError {
			t.Fatalf("a single row on a run-only workflow: %s", res.text())
		}
		before := e.s.st.ActiveJobCount("alice")
		if res := e.call(tok, "start_run", map[string]any{"target_id": runOnly, "rows": []map[string]string{{"code": "1"}, {"code": "2"}}}); !res.IsError {
			t.Fatal("a multi-row run was accepted on a run-only workflow")
		}
		if res := e.call(tok, "start_run", map[string]any{"target_id": agent, "rows": one}); !res.IsError {
			t.Fatal("an agent-chat app was started")
		}
		if res := e.call(tok, "start_run", map[string]any{"target_id": needsFile, "rows": one}); !res.IsError || !strings.Contains(res.text(), "file") {
			t.Fatalf("a required file input: %v %s", res.IsError, res.text())
		}
		if e.s.st.ActiveJobCount("alice") != before {
			t.Fatal("a refused call queued a run")
		}
	})
}

// An unreadable organizational policy refuses the submit with its own code and queues nothing, and the MCP
// answer says to try again. (Called on the service function: with the tree broken the credential's own
// level cannot be resolved either, so the tool is never reached.)
func TestSubmitRunRefusesWhenThePolicyCannotBeRead(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	_, target := e.runner()
	if _, err := e.s.st.EffectiveGroupSettingsErr("alice"); err != nil {
		t.Fatal(err)
	}
	mustExec(t, e.s.st, `UPDATE user_groups SET parent_id=id WHERE id=?`, e.ou) // a cycle: the tree cannot be resolved
	if _, err := e.s.st.EffectiveGroupSettingsErr("alice"); err == nil {
		t.Fatal("a cyclic OU tree was readable")
	}
	_, serr := e.s.submitRun("alice", runSubmitIn{TargetID: target, Rows: []map[string]string{{"code": "1"}}, Surface: SurfaceRun}, runOrigin{Via: "mcp"})
	if serr == nil || serr.Code != "ou_policy_unavailable" || serr.Status != http.StatusServiceUnavailable {
		t.Fatalf("policy unreadable: %+v", serr)
	}
	if e.s.st.ActiveJobCount("alice") != 0 {
		t.Fatal("a refused submit queued a run")
	}
}

// mcpSubmitError words the unavailable-policy refusal and the lifetime quota without a reset time.
func TestMCPSubmitErrorWording(t *testing.T) {
	t.Parallel()
	if err := mcpSubmitError(refuse(503, "ou_policy_unavailable", "x"), 1); !strings.Contains(err.Error(), "organizational policy") {
		t.Fatalf("unavailable: %v", err)
	}
	q := refuse(429, "quota_exceeded", "x")
	q.Extra = map[string]any{"limit": 5, "used": 4, "period": QuotaTotal, "resets_at": ""}
	msg := mcpSubmitError(q, 3).Error()
	for _, want := range []string{"3 row(s) requested", "4 of 5 used", "1 left", "does not reset"} {
		if !strings.Contains(msg, want) {
			t.Errorf("quota message %q lacks %q", msg, want)
		}
	}
}

// Cancel racing completion: a run that finished after the caller read it is not reported cancelled and writes
// no audit row; a run already being cancelled is the same. The browser's cancel shares the function.
func TestCancelRunReportsWhetherItChangedTheJob(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	tok, target := e.runner()
	var out mcpStartRunOut
	e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "1"}}}, &out)
	id := out.Run.ID
	stale := jobOf(t, e, id) // read while queued

	// It finishes before the cancel lands.
	if err := e.s.st.FinishJob(id, false); err != nil {
		t.Fatal(err)
	}
	changed, err := e.s.cancelRun("alice", stale, runOrigin{Via: "mcp"})
	if err != nil || changed {
		t.Fatalf("cancel of a finished run: changed=%v err=%v", changed, err)
	}
	if n := len(e.runAuditRows("run.cancel", strconv.FormatInt(id, 10))); n != 0 {
		t.Fatalf("a no-op cancel wrote %d audit rows", n)
	}

	// Through the tool, with a run that is running and then cancelling.
	var run2 mcpStartRunOut
	e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "2"}}}, &run2)
	items := e.s.st.BatchJobItems(run2.Run.ID)
	e.s.st.MarkItemRunning(items[0].ID)
	e.s.st.MarkJobRunning(run2.Run.ID)
	var c mcpCancelRunOut
	e.callOK(tok, "cancel_run", map[string]any{"id": run2.Run.ID}, &c)
	if !c.Cancelled || c.Status != "cancelling" {
		t.Fatalf("first cancel of a running run: %+v", c)
	}
	c = mcpCancelRunOut{}
	e.callOK(tok, "cancel_run", map[string]any{"id": run2.Run.ID}, &c)
	if c.Cancelled || c.Status != "cancelling" || c.Note == "" {
		t.Fatalf("cancelling a cancelling run: %+v", c)
	}
	if n := len(e.runAuditRows("run.cancel", strconv.FormatInt(run2.Run.ID, 10))); n != 1 {
		t.Fatalf("a repeated cancel wrote %d audit rows, want 1", n)
	}
	// The browser's response shape is unchanged.
	if w := e.do("alice", "POST", fmt.Sprintf("/api/admin/batch/jobs/%d/cancel", run2.Run.ID), ""); w.Code != 200 || !strings.Contains(w.Body.String(), "ok") {
		t.Fatalf("browser cancel of a cancelling run: %d %s", w.Code, w.Body.String())
	}
}

// get_run reads every item's reports in one statement per chunk and stops at the cap.
func TestMCPGetRunCollectsReportsOfAllItemsAndStopsAtTheCap(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		st := e.s.st
		rows := make([]map[string]string, 0, mcpRunReportsMax+5)
		for i := 0; i < mcpRunReportsMax+5; i++ {
			rows = append(rows, map[string]string{"code": strconv.Itoa(600000 + i)})
		}
		job, err := st.CreateBatchJob(target, 1, 0, "alice", rows, "normal")
		if err != nil {
			t.Fatal(err)
		}
		seq := time.Now().UnixNano()
		for i, it := range st.BatchJobItems(job) {
			label := fmt.Sprintf("multi-%d-%d", seq, i)
			if err := st.FinishItem(it.ID, batch.Ok, 1, label, ""); err != nil {
				t.Fatal(err)
			}
			e.seedLabelled(fmt.Sprintf("7%05d", i), fmt.Sprintf("Multi %d", i), "", label)
		}
		if err := st.FinishJob(job, false); err != nil {
			t.Fatal(err)
		}
		var got mcpRunState
		e.callOK(tok, "get_run", map[string]any{"id": job}, &got)
		if len(got.Reports) != mcpRunReportsMax {
			t.Fatalf("%d reports, want the cap %d", len(got.Reports), mcpRunReportsMax)
		}
	})
}
