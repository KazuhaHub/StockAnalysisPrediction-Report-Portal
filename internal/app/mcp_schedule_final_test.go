package app

import (
	"fmt"
	"strconv"
	"testing"
)

// Final review of the scheduled-task work (ADR 0018 amendment, ADR 0050): a policy that cannot be read is not
// a quota refusal, the admin and gone-owner exemptions are proven, and the browser's resume honours the
// allow-list.

// A policy read error is not "over quota": the period is left unstamped with no skip row, so the next tick
// retries, and once the policy is readable the fire goes ahead.
func TestCadenceFireRetriesWhenThePolicyCannotBeRead(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	_, target := e.runner()
	st := e.s.st
	id := seedRecurring(t, st, target, "alice", RecurringTask{Name: "Tick", Freq: "daily", AtTime: "00:00", Enabled: true})
	sid := strconv.FormatInt(id, 10)
	jobs := countRows(t, st, "batch_jobs")

	mustExec(t, st, `UPDATE user_groups SET parent_id=id WHERE id=?`, e.ou) // a cycle: the policy cannot be resolved
	if _, err := st.EffectiveGroupSettingsErr("alice"); err == nil {
		t.Fatal("a cyclic OU tree was readable")
	}
	e.s.recurringTick()
	if countRows(t, st, "batch_jobs") != jobs {
		t.Fatal("a fire went ahead with an unreadable policy")
	}
	if task, _ := st.GetRecurringTask(id); task.LastFired != "" {
		t.Fatalf("the period was stamped (%q) although the quota could not be checked", task.LastFired)
	}
	if rows := e.runAuditRows("schedule.skip", sid); len(rows) != 0 {
		t.Fatalf("a read failure was audited as a skip: %v", rows)
	}

	mustExec(t, st, `UPDATE user_groups SET parent_id=NULL WHERE id=?`, e.ou)
	e.s.recurringTick()
	if countRows(t, st, "batch_jobs") != jobs+1 {
		t.Fatal("the next tick did not retry the period")
	}
	if task, _ := st.GetRecurringTask(id); task.LastFired == "" {
		t.Fatal("the fired period was not stamped")
	}
}

// The exemptions are real: the same account that is skipped over quota is not skipped once it is an
// administrator, and an owner whose account is gone fires as before.
func TestCadenceFireExemptionsHoldForAnAdminAndAGoneOwner(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, target := e.runner()
		st := e.s.st
		st.SetGroupRestricted(e.ou, true)
		if err := st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: target}}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetGroupDailyQuota(e.ou, quotaPtr(1), QuotaDay); err != nil {
			t.Fatal(err)
		}
		e.addReader("dora", e.ou)
		for _, who := range []string{"alice", "dora"} { // each spends the day's quota
			if _, err := st.CreateBatchJob(target, 1, 0, who, []map[string]string{{"code": "1"}}, "normal"); err != nil {
				t.Fatal(err)
			}
		}
		aliceTask := seedRecurring(t, st, target, "alice", RecurringTask{Name: "Alice", Freq: "daily", AtTime: "00:00", Enabled: true})
		doraTask := seedRecurring(t, st, target, "dora", RecurringTask{Name: "Dora", Freq: "daily", AtTime: "00:00", Enabled: true})
		skips := func(id int64) int { return len(e.runAuditRows("schedule.skip", strconv.FormatInt(id, 10))) }
		nextPeriod := func(id int64) {
			if err := st.MarkRecurringFired(id, "2000-01-01"); err != nil {
				t.Fatal(err)
			}
		}

		// Both are over quota and non-admin: skipped.
		jobs := countRows(t, st, "batch_jobs")
		e.s.recurringTick()
		if countRows(t, st, "batch_jobs") != jobs || skips(aliceTask) != 1 || skips(doraTask) != 1 {
			t.Fatalf("over-quota fires: %d new jobs, skips alice %d, dora %d", countRows(t, st, "batch_jobs")-jobs, skips(aliceTask), skips(doraTask))
		}

		// Promote alice to administrator: her next period fires, with no further skip.
		e.setRole("alice", "admin")
		nextPeriod(aliceTask)
		jobs = countRows(t, st, "batch_jobs")
		e.s.recurringTick()
		if countRows(t, st, "batch_jobs") != jobs+1 || skips(aliceTask) != 1 {
			t.Fatalf("an administrator owner: %d new jobs, %d skips", countRows(t, st, "batch_jobs")-jobs, skips(aliceTask))
		}

		// Dora's account is gone (the task stays, as a stale row would): her next period fires.
		mustExec(t, st, `DELETE FROM users WHERE username=?`, "dora")
		nextPeriod(doraTask)
		jobs = countRows(t, st, "batch_jobs")
		e.s.recurringTick()
		if countRows(t, st, "batch_jobs") != jobs+1 || skips(doraTask) != 1 {
			t.Fatalf("a gone owner: %d new jobs, %d skips", countRows(t, st, "batch_jobs")-jobs, skips(doraTask))
		}
	})
}

// The browser's enable refuses a non-admin when the workflow left their allowed list for the scheduled-task
// surface, with the allow-list refusal's status; pausing is always allowed, and so is resuming once allowed.
func TestBrowserScheduleEnableHonoursTheAllowList(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, target := e.runner()
		other := e.seedRunTarget("Other")
		st := e.s.st
		paused := seedRecurring(t, st, target, "alice", RecurringTask{Name: "Paused", Freq: "daily", AtTime: "08:00", Rows: `[{"code":"1"}]`})
		running := seedRecurring(t, st, target, "alice", RecurringTask{Name: "Running", Freq: "daily", AtTime: "09:00", Enabled: true, Rows: `[{"code":"1"}]`})
		path := func(id int64) string { return fmt.Sprintf("/api/admin/batch/recurring/%d/enable", id) }
		st.SetGroupRestricted(e.ou, true)
		if err := st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: other}}); err != nil {
			t.Fatal(err)
		}

		w := e.do("alice", "POST", path(paused), `{"enabled":true}`)
		if w.Code != 403 {
			t.Fatalf("resume outside the allow-list: %d %s", w.Code, w.Body.String())
		}
		if task, _ := st.GetRecurringTask(paused); task.Enabled {
			t.Fatal("the refused resume was stored")
		}
		if rows := e.runAuditRows("schedule.enable", strconv.FormatInt(paused, 10)); len(rows) != 0 {
			t.Fatalf("a refused resume was audited: %v", rows)
		}
		// The edit form's switch is held to the same rule.
		body := fmt.Sprintf(`{"name":"Paused","target_id":%d,"rows":[{"code":"1"}],"freq":"daily","at_time":"08:00","enabled":true}`, target)
		if w := e.do("alice", "PUT", fmt.Sprintf("/api/admin/batch/recurring/%d", paused), body); w.Code != 403 {
			t.Fatalf("resume through the edit form: %d %s", w.Code, w.Body.String())
		}
		// Pausing is always allowed.
		if w := e.do("alice", "POST", path(running), `{"enabled":false}`); w.Code != 200 {
			t.Fatalf("pause outside the allow-list: %d %s", w.Code, w.Body.String())
		}
		// Back on the list, resuming works.
		if err := st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: target}}); err != nil {
			t.Fatal(err)
		}
		if w := e.do("alice", "POST", path(paused), `{"enabled":true}`); w.Code != 200 {
			t.Fatalf("resume inside the allow-list: %d %s", w.Code, w.Body.String())
		}
	})
}
