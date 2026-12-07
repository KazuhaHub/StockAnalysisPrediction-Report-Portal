package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The scheduled-task tools of ADR 0050 and the audit rows both entrances now write for a schedule change.

var mcpScheduleToolNames = []string{"create_schedule", "delete_schedule", "get_schedule", "list_schedules",
	"run_schedule_now", "set_schedule_enabled", "update_schedule"}

// forMCPScheduleEnvs is forMCPRunEnvs with the schedule tables of a shared Postgres database cleaned too.
func forMCPScheduleEnvs(t *testing.T, fn func(t *testing.T, e *mcpEnv)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		fn(t, newMCPEnv(t))
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		st := pgStore(t, "account_tokens", "batch_items", "batch_jobs", "batch_targets", "app_ou_access", "group_targets",
			"audit_log", "recurring_tasks", "recurring_runs")
		fn(t, newMCPEnvOn(t, st))
	})
}

// closeScheduledTasksApp switches the Scheduled tasks app off for the test unit, the switch the browser's
// recurring routes consult.
func (e *mcpEnv) closeScheduledTasksApp() {
	e.t.Helper()
	mustExec(e.t, e.s.st, `DELETE FROM app_ou_access WHERE app_key=? AND group_id=?`, appKeyRecurring, e.ou)
	mustExec(e.t, e.s.st, `INSERT INTO app_ou_access(app_key,group_id,enabled) VALUES(?,?,0)`, appKeyRecurring, e.ou)
}

func (e *mcpEnv) openScheduledTasksApp() {
	e.t.Helper()
	mustExec(e.t, e.s.st, `DELETE FROM app_ou_access WHERE app_key=? AND group_id=?`, appKeyRecurring, e.ou)
}

func scheduleArgs(target int64) map[string]any {
	return map[string]any{"name": "Weekly check", "target_id": target, "rows": []map[string]string{{"code": "600519"}},
		"freq": "weekly", "weekday": 2, "at_time": "09:30"}
}

func (e *mcpEnv) createSchedule(tok string, args map[string]any) mcpScheduleResult {
	e.t.Helper()
	var out mcpScheduleResult
	e.callOK(tok, "create_schedule", args, &out)
	return out
}

// The schedule tools are listed under the run gate AND the Scheduled tasks app switch the browser's recurring
// routes use; a tool that is not listed is refused when called anyway.
func TestMCPScheduleToolsAreListedOnlyWhenTheBrowserWouldAllowThem(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		target := e.seedRunTarget("Daily")
		args := scheduleArgs(target)
		tok := e.mint("alice", "account", 5)

		// A reader (no run_batch) sees the read tools only and is refused the schedule tools.
		if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, sortedNames(mcpReadTools)) {
			t.Fatalf("a reader sees %v", got)
		}
		if res := e.call(tok, "create_schedule", args); !res.IsError {
			t.Fatal("a reader created a schedule")
		}

		// An operator on an account credential sees everything.
		e.setRole("alice", "operator")
		if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, allMCPToolNames()) {
			t.Fatalf("an operator sees %v, want %v", got, allMCPToolNames())
		}

		// The Scheduled tasks app closed for the unit: the tools are gone, calls are refused, and the browser
		// answers the same closed app. The run tools stay.
		e.closeScheduledTasksApp()
		want := sortedNames(slices.Concat(mcpReadTools, mcpRunToolNames))
		if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, want) {
			t.Fatalf("with scheduled tasks closed an operator sees %v, want %v", got, want)
		}
		for _, name := range []string{"list_schedules", "create_schedule"} {
			if res := e.call(tok, name, map[string]any{}); !res.IsError {
				t.Fatalf("%s answered with the app closed", name)
			}
		}
		if res := e.call(tok, "create_schedule", args); !res.IsError {
			t.Fatal("a schedule was created with the app closed")
		}
		if w := e.do("alice", "GET", "/api/admin/batch/recurring", ""); w.Code != 403 {
			t.Fatalf("the browser answered %d with the app closed", w.Code)
		}
		if n := len(e.s.st.ListRecurringTasks()); n != 0 {
			t.Fatalf("%d schedule(s) exist after refused calls", n)
		}
		e.openScheduledTasksApp()
		if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, allMCPToolNames()) {
			t.Fatalf("after reopening: %v", got)
		}

		// Not on a read credential, not when the unit is narrowed to read, not after losing run_batch.
		readTok := e.mint("alice", "read", 5)
		if got := sortedNames(e.toolNames(readTok)); !slices.Equal(got, sortedNames(mcpReadTools)) {
			t.Fatalf("a read credential sees %v", got)
		}
		e.setUnit(mcpLevelRead, 30)
		if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, sortedNames(mcpReadTools)) {
			t.Fatalf("an account credential in a read unit sees %v", got)
		}
		e.setUnit(mcpLevelAccount, 30)
		e.setRole("alice", "user")
		if got := sortedNames(e.toolNames(tok)); !slices.Equal(got, sortedNames(mcpReadTools)) {
			t.Fatalf("after losing run_batch: %v", got)
		}
	})
}

func TestMCPScheduleToolsHaveStrictSchemasAndStateTheTimeZone(t *testing.T) {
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
	seen := 0
	for _, tl := range res.Tools {
		if !slices.Contains(mcpScheduleToolNames, tl.Name) {
			continue
		}
		seen++
		if ap, ok := tl.InputSchema["additionalProperties"]; !ok || ap != false {
			t.Errorf("%s: additionalProperties = %v, want false", tl.Name, ap)
		}
		switch tl.Name {
		case "list_schedules", "get_schedule":
			if !strings.Contains(tl.Description, "time zone") || tl.Annotations["readOnlyHint"] != true {
				t.Errorf("%s: description %q, annotations %v", tl.Name, tl.Description, tl.Annotations)
			}
		case "create_schedule", "update_schedule":
			if !strings.Contains(tl.Description, "time zone") || !strings.Contains(tl.Description, "not UTC") {
				t.Errorf("%s must say its times are not UTC: %s", tl.Name, tl.Description)
			}
			if tl.Annotations["destructiveHint"] == true || tl.Annotations["readOnlyHint"] == true {
				t.Errorf("%s annotations: %v", tl.Name, tl.Annotations)
			}
		case "run_schedule_now":
			if !strings.Contains(tl.Description, "get_run") || !strings.Contains(tl.Description, "poll_after_seconds") {
				t.Errorf("run_schedule_now must tell the model to poll: %s", tl.Description)
			}
		case "delete_schedule":
			if tl.Annotations["destructiveHint"] != true {
				t.Error("delete_schedule is not marked destructive")
			}
		}
	}
	if seen != len(mcpScheduleToolNames) {
		t.Fatalf("saw %d schedule tools, want %d", seen, len(mcpScheduleToolNames))
	}
}

// create -> get -> update -> disable/enable -> run now -> delete, each change audited with the credential.
func TestMCPScheduleLifecycleIsAuditedWithTheCredential(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		tokID := float64(e.tokenID(tok))

		created := e.createSchedule(tok, scheduleArgs(target))
		sc := created.Schedule
		if created.Timezone == "" || sc.ID == 0 || !sc.Enabled || sc.Freq != "weekly" || sc.Weekday != 2 || sc.AtTime != "09:30" ||
			sc.Priority != "normal" || sc.RowCount != 1 || sc.Owner != "alice" || sc.NextRun == "" || sc.NextRunUTC == "" {
			t.Fatalf("create answered %+v", created)
		}
		id := strconv.FormatInt(sc.ID, 10)
		task, ok := e.s.st.GetRecurringTask(sc.ID)
		if !ok || task.CreatedBy != "alice" || task.TargetID != target || task.Freq != "weekly" {
			t.Fatalf("stored task %+v", task)
		}

		var got mcpScheduleResult
		e.callOK(tok, "get_schedule", map[string]any{"id": sc.ID}, &got)
		if got.Schedule.ID != sc.ID || len(got.Schedule.Rows) != 1 || got.Schedule.Rows[0]["code"] != "600519" || got.Timezone != created.Timezone {
			t.Fatalf("get answered %+v", got)
		}
		var list mcpScheduleListOut
		e.callOK(tok, "list_schedules", map[string]any{}, &list)
		if list.Total != 1 || len(list.Schedules) != 1 || list.Schedules[0].ID != sc.ID || list.Timezone == "" {
			t.Fatalf("list answered %+v", list)
		}

		// Update changes what is given and nothing else (the enabled state and the weekday stay).
		var upd mcpScheduleResult
		e.callOK(tok, "update_schedule", map[string]any{"id": sc.ID, "at_time": "10:45", "priority": "idle",
			"rows": []map[string]string{{"code": "600519"}, {"code": "000001"}}}, &upd)
		if upd.Schedule.AtTime != "10:45" || upd.Schedule.Priority != "idle" || upd.Schedule.RowCount != 2 || upd.Schedule.Weekday != 2 || !upd.Schedule.Enabled {
			t.Fatalf("update answered %+v", upd)
		}
		if task, _ = e.s.st.GetRecurringTask(sc.ID); task.AtTime != "10:45" || task.Priority != "idle" || task.Name != "Weekly check" {
			t.Fatalf("stored after update %+v", task)
		}

		// Pause and resume.
		var off mcpScheduleResult
		e.callOK(tok, "set_schedule_enabled", map[string]any{"id": sc.ID, "enabled": false}, &off)
		if off.Schedule.Enabled || off.Schedule.NextRun != "" {
			t.Fatalf("paused: %+v", off)
		}
		if task, _ = e.s.st.GetRecurringTask(sc.ID); task.Enabled {
			t.Fatal("the task is still enabled")
		}
		var on mcpScheduleResult
		e.callOK(tok, "set_schedule_enabled", map[string]any{"id": sc.ID, "enabled": true}, &on)
		if !on.Schedule.Enabled || on.Schedule.NextRun == "" {
			t.Fatalf("resumed: %+v", on)
		}

		// Run now queues a job for the owner and answers its run id, which get_run reads.
		var run mcpScheduleRunOut
		e.callOK(tok, "run_schedule_now", map[string]any{"id": sc.ID}, &run)
		if run.Run == nil || run.Run.ID == 0 || run.Run.Done || run.ScheduleID != sc.ID {
			t.Fatalf("run now answered %+v", run)
		}
		if job := jobOf(t, e, run.Run.ID); job.CreatedBy != "alice" || job.TargetID != target || job.Total != 2 {
			t.Fatalf("job %+v", job)
		}
		var polled mcpRunState
		e.callOK(tok, "get_run", map[string]any{"id": run.Run.ID}, &polled)
		if polled.ID != run.Run.ID {
			t.Fatalf("get_run: %+v", polled)
		}
		e.callOK(tok, "get_schedule", map[string]any{"id": sc.ID}, &got)
		if len(got.Schedule.RecentFires) != 1 || got.Schedule.RecentFires[0].RunID != run.Run.ID || got.Schedule.RecentFires[0].FiredAt == "" {
			t.Fatalf("recent fires %+v", got.Schedule.RecentFires)
		}

		var del mcpScheduleDeleteOut
		e.callOK(tok, "delete_schedule", map[string]any{"id": sc.ID}, &del)
		if !del.Deleted || del.ID != sc.ID {
			t.Fatalf("delete answered %+v", del)
		}
		if _, ok := e.s.st.GetRecurringTask(sc.ID); ok {
			t.Fatal("the task survived its delete")
		}
		if res := e.call(tok, "get_schedule", map[string]any{"id": sc.ID}); !res.IsError {
			t.Fatal("a deleted schedule was read")
		}

		// One audit row per change, naming the credential.
		for action, n := range map[string]int{"schedule.create": 1, "schedule.update": 1, "schedule.disable": 1,
			"schedule.enable": 1, "schedule.run": 1, "schedule.delete": 1} {
			rows := e.runAuditRows(action, id)
			if len(rows) != n {
				t.Fatalf("%s: %d audit row(s), want %d", action, len(rows), n)
			}
			r := rows[0]
			if r["_actor"] != "alice" || r["via"] != "mcp" || r["token_id"] != tokID || r["owner"] != "alice" || r["name"] != "Weekly check" {
				t.Errorf("%s audit row: %v", action, r)
			}
		}
		if r := e.runAuditRows("schedule.run", id)[0]; r["job_id"] != float64(run.Run.ID) {
			t.Errorf("schedule.run does not name the job: %v", r)
		}
		if r := e.runAuditRows("schedule.create", id)[0]; r["rows"] != float64(1) || r["freq"] != "weekly" || r["weekday"] != float64(2) {
			t.Errorf("schedule.create detail: %v", r)
		}
		// The template itself (a prompt can be long) is never written to the log.
		for _, a := range e.auditRows("schedule.create") {
			if strings.Contains(a.Detail, "600519") {
				t.Errorf("the template is in the audit detail: %s", a.Detail)
			}
		}
	})
}

// The browser's recurring handlers write the same rows, without the credential, and answer as they always did.
func TestBrowserScheduleChangesAreAudited(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, target := e.runner()
		body := fmt.Sprintf(`{"name":"Nightly","target_id":%d,"rows":[{"code":"600519"}],"freq":"daily","at_time":"08:00","enabled":true}`, target)
		w := e.do("alice", "POST", "/api/admin/batch/recurring", body)
		if w.Code != 200 {
			t.Fatalf("create: %d %s", w.Code, w.Body.String())
		}
		m := decodeMap(t, w)
		if m["ok"] != true || m["id"] == nil {
			t.Fatalf("create answered %v", m)
		}
		idNum := int64(m["id"].(float64))
		id := strconv.FormatInt(idNum, 10)

		upd := fmt.Sprintf(`{"name":"Nightly 2","target_id":%d,"rows":[{"code":"600519"}],"freq":"daily","at_time":"09:00","enabled":true}`, target)
		for _, step := range []struct{ method, path, body, action string }{
			{"PUT", "/api/admin/batch/recurring/" + id, upd, "schedule.update"},
			{"POST", "/api/admin/batch/recurring/" + id + "/enable", `{"enabled":false}`, "schedule.disable"},
			{"POST", "/api/admin/batch/recurring/" + id + "/enable", `{"enabled":true}`, "schedule.enable"},
			{"POST", "/api/admin/batch/recurring/" + id + "/run", ``, "schedule.run"},
			{"DELETE", "/api/admin/batch/recurring/" + id, ``, "schedule.delete"},
		} {
			if w := e.do("alice", step.method, step.path, step.body); w.Code != 200 {
				t.Fatalf("%s %s: %d %s", step.method, step.path, w.Code, w.Body.String())
			}
			if rows := e.runAuditRows(step.action, id); len(rows) != 1 {
				t.Fatalf("%s: %d audit row(s)", step.action, len(rows))
			}
		}
		for _, action := range []string{"schedule.create", "schedule.update", "schedule.disable", "schedule.enable", "schedule.run", "schedule.delete"} {
			rows := e.runAuditRows(action, id)
			if len(rows) != 1 {
				t.Fatalf("%s: %d audit row(s)", action, len(rows))
			}
			r := rows[0]
			if r["_actor"] != "alice" || r["owner"] != "alice" {
				t.Errorf("%s audit row: %v", action, r)
			}
			if _, leaked := r["via"]; leaked {
				t.Errorf("%s: a browser row names a credential: %v", action, r)
			}
			if _, leaked := r["token_id"]; leaked {
				t.Errorf("%s: a browser row names a token: %v", action, r)
			}
		}
		if r := e.runAuditRows("schedule.update", id)[0]; r["name"] != "Nightly 2" || r["at_time"] != "09:00" {
			t.Errorf("schedule.update records the new values: %v", r)
		}

		// A refused change writes nothing.
		before := len(e.auditRows("schedule.create"))
		if w := e.do("alice", "POST", "/api/admin/batch/recurring", `{"name":"","target_id":1,"rows":[],"freq":"daily","at_time":"08:00"}`); w.Code != 400 {
			t.Fatalf("invalid create: %d", w.Code)
		}
		if len(e.auditRows("schedule.create")) != before {
			t.Fatal("a refused create was audited")
		}
	})
}

// A non-admin sees and changes only their own schedules; someone else's, a deleted one and an unknown one
// are the same answer. An administrator reaches any, as in the browser.
func TestMCPScheduleOwnershipIsolation(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		aliceTok, target := e.runner()
		e.setRole("bob", "operator")
		bobTok := e.mint("bob", "account", 5)
		sc := e.createSchedule(aliceTok, scheduleArgs(target)).Schedule
		id := strconv.FormatInt(sc.ID, 10)

		var list mcpScheduleListOut
		e.callOK(bobTok, "list_schedules", map[string]any{}, &list)
		if list.Total != 0 || len(list.Schedules) != 0 {
			t.Fatalf("bob sees alice's schedules: %+v", list)
		}
		missing := e.call(bobTok, "get_schedule", map[string]any{"id": sc.ID + 100000})
		if !missing.IsError {
			t.Fatal("an unknown id was found")
		}
		for name, args := range map[string]map[string]any{
			"get_schedule":         {"id": sc.ID},
			"update_schedule":      {"id": sc.ID, "name": "stolen"},
			"set_schedule_enabled": {"id": sc.ID, "enabled": false},
			"run_schedule_now":     {"id": sc.ID},
			"delete_schedule":      {"id": sc.ID},
		} {
			args := slicesCloneMap(args)
			res := e.call(bobTok, name, args)
			want := e.call(bobTok, name, withID(args, sc.ID+100000))
			if !res.IsError || res.text() != want.text() {
				t.Errorf("%s on alice's schedule: error=%v %q, an unknown id answers %q", name, res.IsError, res.text(), want.text())
			}
		}
		task, ok := e.s.st.GetRecurringTask(sc.ID)
		if !ok || task.Name != "Weekly check" || !task.Enabled {
			t.Fatalf("alice's schedule was changed: %+v", task)
		}
		if n := countRows(t, e.s.st, "batch_jobs"); n != 1 { // only the queue blocker
			t.Fatalf("a foreign run-now queued a job: %d jobs", n)
		}
		for _, action := range []string{"schedule.update", "schedule.disable", "schedule.run", "schedule.delete"} {
			if rows := e.runAuditRows(action, id); len(rows) != 0 {
				t.Errorf("%s was audited for a refused call", action)
			}
		}

		// Bob's own schedule is his alone.
		own := e.createSchedule(bobTok, scheduleArgs(target)).Schedule
		e.callOK(bobTok, "list_schedules", map[string]any{}, &list)
		if list.Total != 1 || list.Schedules[0].ID != own.ID {
			t.Fatalf("bob's list: %+v", list)
		}
		e.callOK(aliceTok, "list_schedules", map[string]any{}, &list)
		if list.Total != 1 || list.Schedules[0].ID != sc.ID {
			t.Fatalf("alice's list: %+v", list)
		}

		// An administrator reaches both, as the browser's console lets one.
		e.setRole("bob", "admin")
		e.callOK(bobTok, "list_schedules", map[string]any{}, &list)
		if list.Total != 2 {
			t.Fatalf("an administrator's list: %+v", list)
		}
	})
}

func slicesCloneMap(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func withID(m map[string]any, id int64) map[string]any {
	out := slicesCloneMap(m)
	out["id"] = id
	return out
}

// Bad input surfaces as a tool error and creates or changes nothing; a workflow the account may not run, or
// that cannot serve a scheduled task, is refused.
func TestMCPScheduleValidationErrorsAreToolErrors(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		with := func(k string, v any) map[string]any {
			a := scheduleArgs(target)
			a[k] = v
			return a
		}
		without := func(k string) map[string]any {
			a := scheduleArgs(target)
			delete(a, k)
			return a
		}
		cases := map[string]map[string]any{
			"unknown freq":           with("freq", "yearly"),
			"bad time":               with("at_time", "25:99"),
			"time without colon":     with("at_time", "0930"),
			"weekday out of range":   with("weekday", 9),
			"monthly no monthday":    {"name": "m", "target_id": target, "rows": []map[string]string{{"code": "1"}}, "freq": "monthly", "at_time": "09:00"},
			"weekly no weekday":      without("weekday"),
			"no name":                with("name", ""),
			"no rows":                with("rows", []map[string]string{}),
			"unknown target":         with("target_id", target+100000),
			"unknown field":          with("owner", "bob"),
			"unknown input key":      with("rows", []map[string]string{{"code": "1", "bogus": "x"}}),
			"required input absent":  with("rows", []map[string]string{{"style": "short"}}),
			"select outside choices": with("rows", []map[string]string{{"code": "1", "style": "medium"}}),
			"file input":             with("rows", []map[string]string{{"code": "1", "attachment": "x"}}),
			"too many retries":       with("max_retries", 9),
			"urgent":                 with("priority", "urgent"),
		}
		for name, args := range cases {
			if res := e.call(tok, "create_schedule", args); !res.IsError {
				t.Errorf("%s: accepted", name)
			}
		}
		if n := len(e.s.st.ListRecurringTasks()); n != 0 {
			t.Fatalf("%d schedule(s) were created by refused calls", n)
		}
		if n := len(e.auditRows("schedule.create")); n != 0 {
			t.Fatalf("%d audit row(s) for refused calls", n)
		}

		// A workflow outside the unit's allow-list, and an agent-chat app, are not schedulable.
		other := e.seedRunTarget("Other")
		agent := e.seedModeTarget("Agent", "agent-chat", "", mcpCodeInput)
		sc := e.createSchedule(tok, scheduleArgs(target)).Schedule
		e.s.st.SetGroupRestricted(e.ou, true)
		if err := e.s.st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: target}}); err != nil {
			t.Fatal(err)
		}
		if res := e.call(tok, "create_schedule", withTarget(scheduleArgs(target), other)); !res.IsError {
			t.Error("a workflow outside the allow-list was scheduled")
		}
		if res := e.call(tok, "create_schedule", withTarget(scheduleArgs(target), agent)); !res.IsError {
			t.Error("an agent-chat app was scheduled")
		}
		if res := e.call(tok, "update_schedule", map[string]any{"id": sc.ID, "target_id": other}); !res.IsError {
			t.Error("a schedule was moved to a workflow outside the allow-list")
		}
		if task, _ := e.s.st.GetRecurringTask(sc.ID); task.TargetID != target {
			t.Fatalf("the refused update changed the target: %+v", task)
		}
		// A surface the unit does not grant for scheduled tasks refuses too.
		if err := e.s.st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: target, Surfaces: SurfaceRun}}); err != nil {
			t.Fatal(err)
		}
		if res := e.call(tok, "create_schedule", scheduleArgs(target)); !res.IsError {
			t.Error("a workflow granted only for runs was scheduled")
		}
		// Run now refuses once the workflow has left the allow-list, and queues nothing.
		jobs := countRows(t, e.s.st, "batch_jobs")
		if res := e.call(tok, "run_schedule_now", map[string]any{"id": sc.ID}); !res.IsError {
			t.Error("run now fired a schedule whose workflow the account may no longer run")
		}
		if countRows(t, e.s.st, "batch_jobs") != jobs {
			t.Error("a refused run now queued a job")
		}
		// Updates validate as well.
		if err := e.s.st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: target}}); err != nil {
			t.Fatal(err)
		}
		for name, args := range map[string]map[string]any{
			"bad time":    {"id": sc.ID, "at_time": "7am"},
			"bad freq":    {"id": sc.ID, "freq": "hourly"},
			"empty rows":  {"id": sc.ID, "rows": []map[string]string{}},
			"bad inputs":  {"id": sc.ID, "rows": []map[string]string{{"nope": "1"}}},
			"zero id":     {"id": 0, "name": "x"},
			"weekday 7":   {"id": sc.ID, "weekday": 7},
			"monthly day": {"id": sc.ID, "freq": "monthly", "monthday": 40},
		} {
			if res := e.call(tok, "update_schedule", args); !res.IsError {
				t.Errorf("update %s: accepted", name)
			}
		}
		if task, _ := e.s.st.GetRecurringTask(sc.ID); task.AtTime != "09:30" || task.Freq != "weekly" {
			t.Fatalf("a refused update changed the schedule: %+v", task)
		}
	})
}

func withTarget(m map[string]any, target int64) map[string]any {
	out := slicesCloneMap(m)
	out["target_id"] = target
	return out
}

// A schedule an administrator pinned to a priority the tool cannot set keeps it through an edit that does not
// mention it.
func TestMCPScheduleUpdateKeepsAnAdministratorsPriority(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		e.setRole("alice", "admin")
		id := seedRecurring(t, e.s.st, target, "alice", RecurringTask{Name: "Pinned", Freq: "daily", AtTime: "08:00",
			Priority: "urgent", Enabled: true, Rows: `[{"code":"600519"}]`})
		var out mcpScheduleResult
		e.callOK(tok, "update_schedule", map[string]any{"id": id, "at_time": "09:15"}, &out)
		if out.Schedule.Priority != "urgent" || out.Schedule.AtTime != "09:15" {
			t.Fatalf("update answered %+v", out.Schedule)
		}
		if task, _ := e.s.st.GetRecurringTask(id); task.Priority != "urgent" {
			t.Fatalf("stored priority %q", task.Priority)
		}
	})
}

// An enabled-false create is stored paused and has no next run.
func TestMCPScheduleCreatePaused(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		args := scheduleArgs(target)
		args["enabled"] = false
		out := e.createSchedule(tok, args)
		if out.Schedule.Enabled || out.Schedule.NextRun != "" {
			t.Fatalf("created paused: %+v", out.Schedule)
		}
		if task, _ := e.s.st.GetRecurringTask(out.Schedule.ID); task.Enabled {
			t.Fatal("stored enabled")
		}
	})
}

func TestMCPPanelTimezoneNamesTheZone(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	if err := e.s.st.SetSetting("timezone", "Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	if got := e.s.mcpPanelTimezone(); got != "Asia/Shanghai" {
		t.Fatalf("got %q", got)
	}
	if err := e.s.st.SetSetting("timezone", ""); err != nil {
		t.Fatal(err)
	}
	// An unset zone is the host's own: named by its offset, never by the word "Local".
	if got := e.s.mcpPanelTimezone(); got == "Local" || got == "" {
		t.Fatalf("an unset zone reads %q", got)
	}
}
