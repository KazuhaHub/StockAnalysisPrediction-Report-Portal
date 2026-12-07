package app

import (
	"strconv"
	"testing"
)

// A cadence fire is held to the owner's run quota (ADR 0018 amendment, ADR 0050): a non-administrator owner
// who is over quota gets no job, the period is still stamped, one schedule.skip row records it, and the next
// period fires normally once the quota allows.
func TestCadenceFireIsSkippedWhenTheOwnerIsOverQuota(t *testing.T) {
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
		// One run spends the day's quota.
		e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600519"}}}, &mcpStartRunOut{})

		id := seedRecurring(t, st, target, "alice", RecurringTask{Name: "Tick", Freq: "daily", AtTime: "00:00", Enabled: true})
		sid := strconv.FormatInt(id, 10)
		jobs := countRows(t, st, "batch_jobs")

		e.s.recurringTick()
		if countRows(t, st, "batch_jobs") != jobs {
			t.Fatal("a cadence fire over the owner's quota created a job")
		}
		rows := e.runAuditRows("schedule.skip", sid)
		if len(rows) != 1 {
			t.Fatalf("%d schedule.skip rows, want 1", len(rows))
		}
		r := rows[0]
		if r["_actor"] != auditSystemActor || r["reason"] != "quota_exceeded" || r["owner"] != "alice" ||
			r["limit"] != float64(1) || r["used"] != float64(1) || r["via"] != "schedule" || r["name"] != "Tick" {
			t.Fatalf("skip row: %v", r)
		}
		stamped, _ := st.GetRecurringTask(id)
		if stamped.LastFired == "" {
			t.Fatal("the skipped period was not stamped")
		}

		// A second tick in the same period does nothing: no job, no second row.
		e.s.recurringTick()
		if countRows(t, st, "batch_jobs") != jobs || len(e.runAuditRows("schedule.skip", sid)) != 1 {
			t.Fatal("the skipped period was retried")
		}

		// get_schedule shows the skipped period.
		var got mcpScheduleResult
		e.callOK(tok, "get_schedule", map[string]any{"id": id}, &got)
		if len(got.Schedule.RecentSkips) != 1 || got.Schedule.RecentSkips[0].Reason != "quota_exceeded" || got.Schedule.RecentSkips[0].At == "" {
			t.Fatalf("recent skips: %+v", got.Schedule.RecentSkips)
		}

		// The next period, with quota available, fires normally.
		if err := st.MarkRecurringFired(id, "2000-01-01"); err != nil {
			t.Fatal(err)
		}
		if err := st.SetGroupDailyQuota(e.ou, quotaPtr(5), QuotaDay); err != nil {
			t.Fatal(err)
		}
		e.s.recurringTick()
		if countRows(t, st, "batch_jobs") != jobs+1 {
			t.Fatal("the next period did not fire")
		}
		if len(e.runAuditRows("schedule.skip", sid)) != 1 {
			t.Fatal("a fire that ran wrote a skip row")
		}
	})
}

// Only the quota holds a cadence fire back: an administrator owner is never skipped, and neither is an
// owner whose account is gone.
func TestCadenceFireOfAnAdminOrAGoneOwnerIsNeverSkipped(t *testing.T) {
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
		e.setRole("alice", "admin")
		admin := seedRecurring(t, st, target, "alice", RecurringTask{Name: "Admin", Freq: "daily", AtTime: "00:00", Enabled: true})
		gone := seedRecurring(t, st, target, "ghost", RecurringTask{Name: "Gone", Freq: "daily", AtTime: "00:00", Enabled: true})
		jobs := countRows(t, st, "batch_jobs")
		e.s.recurringTick()
		if countRows(t, st, "batch_jobs") != jobs+2 {
			t.Fatalf("%d jobs created, want one for the administrator's task and one for the gone owner's", countRows(t, st, "batch_jobs")-jobs)
		}
		for _, id := range []int64{admin, gone} {
			if rows := e.runAuditRows("schedule.skip", strconv.FormatInt(id, 10)); len(rows) != 0 {
				t.Fatalf("task %d was skipped: %v", id, rows)
			}
		}
	})
}
