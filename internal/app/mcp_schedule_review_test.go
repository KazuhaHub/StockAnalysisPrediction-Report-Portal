package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Review fixes of the scheduled-task work (ADR 0050): run-now governance, priority and enabled-state
// handling on edit, rows-affected reporting, cadence changes, large browser templates, target discovery
// and the zone name.

// A manual run-now meets the refusals a run submission does, on both surfaces, for a non-administrator:
// an exhausted run quota refuses it with the browser's quota answer and the wording start_run gives. An
// administrator is not refused, and the cadence's own fires never are.
func TestScheduleRunNowMeetsTheRunQuota(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		st := e.s.st
		st.SetGroupRestricted(e.ou, true)
		if err := st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: target}}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetGroupDailyQuota(e.ou, quotaPtr(1), QuotaDay); err != nil {
			t.Fatal(err)
		}
		sc := e.createSchedule(tok, scheduleArgs(target)).Schedule
		path := fmt.Sprintf("/api/admin/batch/recurring/%d/run", sc.ID)

		// The first run-now fits the quota of one row.
		var run mcpScheduleRunOut
		e.callOK(tok, "run_schedule_now", map[string]any{"id": sc.ID}, &run)
		if run.Run == nil {
			t.Fatalf("first run now: %+v", run)
		}
		jobs := countRows(t, st, "batch_jobs")

		// The second is refused on the browser surface with the run dialog's answer...
		w := e.do("alice", "POST", path, "")
		wantCode(t, w, 429, "quota_exceeded")
		if decodeMap(t, w)["limit"] != float64(1) {
			t.Fatalf("the quota refusal lacks its numbers: %s", w.Body.String())
		}
		// ...and on MCP with start_run's wording.
		res := e.call(tok, "run_schedule_now", map[string]any{"id": sc.ID})
		if !res.IsError || !strings.Contains(res.text(), "run quota does not cover this call") {
			t.Fatalf("mcp run now over quota: %v %q", res.IsError, res.text())
		}
		if countRows(t, st, "batch_jobs") != jobs {
			t.Fatal("a refused run now queued a job")
		}
		if rows := e.runAuditRows("schedule.run", strconv.FormatInt(sc.ID, 10)); len(rows) != 1 {
			t.Fatalf("%d schedule.run rows, want only the run that happened", len(rows))
		}

		// The cadence's own fire is not refused.
		seedRecurring(t, st, target, "alice", RecurringTask{Name: "Tick", Freq: "daily", AtTime: "00:00", Enabled: true})
		e.s.recurringTick()
		if countRows(t, st, "batch_jobs") <= jobs {
			t.Fatal("the cadence's fire was refused by the quota")
		}

		// An administrator is not refused.
		e.setRole("alice", "admin")
		jobs = countRows(t, st, "batch_jobs")
		if w := e.do("alice", "POST", path, ""); w.Code != 200 {
			t.Fatalf("admin run now: %d %s", w.Code, w.Body.String())
		}
		if countRows(t, st, "batch_jobs") != jobs+1 {
			t.Fatal("the administrator's run now queued nothing")
		}
	})
}

// Whoever edits a schedule, a call that does not mention priority keeps the stored priority and base.
func TestMCPScheduleUpdateKeepsStoredPriorityForANonAdmin(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner() // alice is an operator, not an administrator
		for _, pinned := range []string{"urgent", "55"} {
			id := seedRecurring(t, e.s.st, target, "alice", RecurringTask{Name: "Pinned", Freq: "daily", AtTime: "08:00",
				Priority: pinned, Enabled: true, Rows: `[{"code":"600519"}]`})
			var out mcpScheduleResult
			e.callOK(tok, "update_schedule", map[string]any{"id": id, "name": "Renamed"}, &out)
			if task, _ := e.s.st.GetRecurringTask(id); task.Priority != pinned || task.Name != "Renamed" {
				t.Fatalf("stored after a rename: %+v, want priority %q", task, pinned)
			}
			// An explicit priority still goes through validation: a non-admin's normal is blank.
			e.callOK(tok, "update_schedule", map[string]any{"id": id, "priority": "normal"}, &out)
			if task, _ := e.s.st.GetRecurringTask(id); task.Priority != "" {
				t.Fatalf("an explicit normal left %q", task.Priority)
			}
		}
	})
}

// Setting the state a schedule already has changes nothing and writes no audit row; a missing one is not found.
func TestScheduleEnableAndDeleteReportRowsAffected(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		st := e.s.st
		id := seedRecurring(t, st, target, "alice", RecurringTask{Name: "T", Freq: "daily", AtTime: "08:00", Enabled: true})
		if changed, err := st.SetRecurringEnabled(id, true); err != nil || changed {
			t.Fatalf("enable an enabled task: changed=%v err=%v", changed, err)
		}
		if changed, err := st.SetRecurringEnabled(id, false); err != nil || !changed {
			t.Fatalf("disable: changed=%v err=%v", changed, err)
		}
		if _, err := st.SetRecurringEnabled(id+1000, true); err != errRecurringNotFound {
			t.Fatalf("enable a missing task: %v", err)
		}
		if err := st.DeleteRecurringTask(id + 1000); err != errRecurringNotFound {
			t.Fatalf("delete a missing task: %v", err)
		}

		// Through the tool: no change, no row, and the answer says so.
		st.SetRecurringEnabled(id, true)
		var out mcpScheduleResult
		e.callOK(tok, "set_schedule_enabled", map[string]any{"id": id, "enabled": true}, &out)
		if out.Changed == nil || *out.Changed || !out.Schedule.Enabled {
			t.Fatalf("a no-op enable answered %+v", out)
		}
		if rows := e.runAuditRows("schedule.enable", strconv.FormatInt(id, 10)); len(rows) != 0 {
			t.Fatalf("a no-op enable was audited: %v", rows)
		}
		e.callOK(tok, "set_schedule_enabled", map[string]any{"id": id, "enabled": false}, &out)
		if out.Changed == nil || !*out.Changed || out.Schedule.Enabled {
			t.Fatalf("disable answered %+v", out)
		}

		// A task deleted under the caller is not found and writes no row.
		task, _ := st.GetRecurringTask(id)
		st.DeleteRecurringTask(id)
		if rerr := e.s.deleteRecurring("alice", task, runOrigin{}); rerr == nil || rerr.Status != 404 {
			t.Fatalf("delete of a gone task: %v", rerr)
		}
		if _, rerr := e.s.setRecurringEnabled("alice", task, true, runOrigin{}); rerr == nil || rerr.Status != 404 {
			t.Fatalf("enable of a gone task: %v", rerr)
		}
		if rows := e.runAuditRows("schedule.delete", strconv.FormatInt(id, 10)); len(rows) != 0 {
			t.Fatalf("a delete of nothing was audited: %v", rows)
		}
	})
}

// An edit never overwrites the enabled flag by itself; the browser's edit form still changes it, through
// the toggle path, and only when the form's value differs from the task.
func TestScheduleEditDoesNotClobberAToggle(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, target := e.runner()
		st := e.s.st
		id := seedRecurring(t, st, target, "alice", RecurringTask{Name: "T", Freq: "daily", AtTime: "08:00", Enabled: true, Rows: `[{"code":"1"}]`})
		stale, _ := st.GetRecurringTask(id) // what an editor read
		st.SetRecurringEnabled(id, false)   // a toggle after the read
		stale.Name = "Edited"
		if err := st.UpdateRecurringFields(stale); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.GetRecurringTask(id); got.Enabled || got.Name != "Edited" {
			t.Fatalf("the field update wrote enabled or lost the edit: %+v", got)
		}
		if err := st.UpdateRecurringFields(RecurringTask{ID: id + 1000, Name: "x"}); err != errRecurringNotFound {
			t.Fatalf("update of a missing task: %v", err)
		}

		// The edit form: enabled false applies and is audited as a pause.
		st.SetRecurringEnabled(id, true)
		body := fmt.Sprintf(`{"name":"T","target_id":%d,"rows":[{"code":"1"}],"freq":"daily","at_time":"08:00","enabled":false}`, target)
		if w := e.do("alice", "PUT", fmt.Sprintf("/api/admin/batch/recurring/%d", id), body); w.Code != 200 {
			t.Fatalf("edit: %d %s", w.Code, w.Body.String())
		}
		if got, _ := st.GetRecurringTask(id); got.Enabled {
			t.Fatal("the edit form's switch did not apply")
		}
		if rows := e.runAuditRows("schedule.disable", strconv.FormatInt(id, 10)); len(rows) != 1 {
			t.Fatalf("%d schedule.disable rows", len(rows))
		}
	})
}

// Changing the cadence to weekly or monthly needs its day; an edit that keeps the cadence does not.
func TestMCPScheduleCadenceChangeNeedsItsDay(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		daily := e.createSchedule(tok, map[string]any{"name": "D", "target_id": target, "rows": []map[string]string{{"code": "1"}},
			"freq": "daily", "at_time": "08:00"}).Schedule
		for _, freq := range []string{"weekly", "monthly"} {
			if res := e.call(tok, "update_schedule", map[string]any{"id": daily.ID, "freq": freq}); !res.IsError {
				t.Fatalf("a change to %s without its day was accepted", freq)
			}
		}
		if task, _ := e.s.st.GetRecurringTask(daily.ID); task.Freq != "daily" {
			t.Fatalf("a refused change was stored: %+v", task)
		}
		var out mcpScheduleResult
		e.callOK(tok, "update_schedule", map[string]any{"id": daily.ID, "freq": "weekly", "weekday": 4}, &out)
		if out.Schedule.Freq != "weekly" || out.Schedule.Weekday != 4 {
			t.Fatalf("%+v", out.Schedule)
		}
		// Already weekly: a time edit needs no weekday.
		e.callOK(tok, "update_schedule", map[string]any{"id": daily.ID, "freq": "weekly", "at_time": "07:00"}, &out)
		if out.Schedule.Weekday != 4 || out.Schedule.AtTime != "07:00" {
			t.Fatalf("%+v", out.Schedule)
		}
	})
}

// A template made in the browser can be larger than a call may carry; renaming it must still work, and its
// rows are not re-validated against the MCP limits.
func TestMCPScheduleRenameOfALargeBrowserTemplate(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		var rows []map[string]string
		for i := 0; i < 80; i++ {
			rows = append(rows, map[string]string{"code": strconv.Itoa(600000 + i), "legacy_key": "kept"})
		}
		raw, _ := json.Marshal(rows)
		id := seedRecurring(t, e.s.st, target, "alice", RecurringTask{Name: "Big", Freq: "daily", AtTime: "08:00", Enabled: true, Rows: string(raw)})
		var out mcpScheduleResult
		e.callOK(tok, "update_schedule", map[string]any{"id": id, "name": "Big renamed", "at_time": "09:00"}, &out)
		if out.Schedule.Name != "Big renamed" || out.Schedule.RowCount != 80 {
			t.Fatalf("%+v", out.Schedule)
		}
		if task, _ := e.s.st.GetRecurringTask(id); len(decodeRecurringRows(task.Rows)) != 80 {
			t.Fatal("the template was changed by a rename")
		}
		// A call that replaces the rows is held to the limits.
		if res := e.call(tok, "update_schedule", map[string]any{"id": id, "rows": rows}); !res.IsError {
			t.Fatal("80 rows in one call were accepted")
		}
	})
}

// list_run_targets takes a surface: recurring lists what a schedule accepts.
func TestMCPListRunTargetsHasARecurringSurface(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		recurringOnly := e.seedModeTarget("RecurringOnly", "workflow", SurfaceRecurring, mcpCodeInput)
		runOnly := e.seedModeTarget("RunOnly", "workflow", SurfaceRun, mcpCodeInput)
		ids := func(args map[string]any) []int64 {
			var lt mcpListTargetsOut
			e.callOK(tok, "list_run_targets", args, &lt)
			var out []int64
			for _, x := range lt.Targets {
				out = append(out, x.ID)
				if args["surface"] == "recurring" && !slices.Equal(x.Surfaces, []string{SurfaceRecurring}) {
					t.Fatalf("surfaces of a recurring listing: %v", x.Surfaces)
				}
			}
			return out
		}
		def := ids(map[string]any{})
		if !slices.Contains(def, target) || !slices.Contains(def, runOnly) || slices.Contains(def, recurringOnly) {
			t.Fatalf("default listing %v", def)
		}
		rec := ids(map[string]any{"surface": "recurring"})
		if !slices.Contains(rec, target) || !slices.Contains(rec, recurringOnly) || slices.Contains(rec, runOnly) {
			t.Fatalf("recurring listing %v", rec)
		}
		if res := e.call(tok, "list_run_targets", map[string]any{"surface": "chat"}); !res.IsError {
			t.Fatal("an unknown surface was accepted")
		}
		// The listing is what create_schedule accepts.
		if res := e.call(tok, "create_schedule", scheduleArgs(recurringOnly)); res.IsError {
			t.Fatalf("a recurring-surface workflow was refused: %s", res.text())
		}
		if res := e.call(tok, "create_schedule", scheduleArgs(runOnly)); !res.IsError || !strings.Contains(res.text(), "surface recurring") {
			t.Fatalf("a run-only workflow: %v %q", res.IsError, res.text())
		}
	})
}

func TestZoneNameFrom(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ env, link, want string }{
		{"Asia/Shanghai", "", "Asia/Shanghai"},
		{":Europe/Paris", "", "Europe/Paris"},
		{"", "/var/db/timezone/zoneinfo/America/New_York", "America/New_York"},
		{"Not/AZone", "/usr/share/zoneinfo/Asia/Tokyo", "Asia/Tokyo"},
		{"", "", ""},
		{"Local", "", ""},
	} {
		if got := zoneNameFrom(c.env, c.link); got != c.want {
			t.Errorf("zoneNameFrom(%q, %q) = %q, want %q", c.env, c.link, got, c.want)
		}
	}
}
