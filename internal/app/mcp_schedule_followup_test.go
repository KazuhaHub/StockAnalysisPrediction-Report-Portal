package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Follow-up review of the scheduled-task work (ADR 0050): the zone Go uses, each refusal of a browser
// run-now, allow-list drift on edits and resumes, edit plus toggle, and the name-length check.

// writeTestZoneFile writes a minimal valid zone file (one UTC zone) and returns its path.
func writeTestZoneFile(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b := append([]byte("TZif"), 0)
	b = append(b, make([]byte, 15)...)
	for _, n := range []uint32{0, 0, 0, 0, 1, 4} { // isutcnt isstdcnt leapcnt timecnt typecnt charcnt
		b = append(b, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
	b = append(b, 0, 0, 0, 0, 0, 0) // one ttinfo: offset 0, not dst, abbreviation index 0
	b = append(b, 'U', 'T', 'C', 0)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestZoneNameFrom(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tokyo := writeTestZoneFile(t, filepath.Join(dir, "zoneinfo", "Asia", "Tokyo"))
	outside := writeTestZoneFile(t, filepath.Join(dir, "custom-zone"))
	junk := filepath.Join(dir, "zoneinfo", "Europe", "Junk")
	if err := os.MkdirAll(filepath.Dir(junk), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(junk, []byte("not zone data"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		tz   string
		set  bool
		link string
		want string
	}{
		{"TZ names a zone", "Asia/Shanghai", true, "", "Asia/Shanghai"},
		{"colon prefix", ":Europe/Paris", true, "", "Europe/Paris"},
		{"TZ wins over the link", "Europe/Paris", true, "/usr/share/zoneinfo/Asia/Tokyo", "Europe/Paris"},
		{"invalid TZ is UTC, as in Go", "Not/AZone", true, "/usr/share/zoneinfo/Asia/Tokyo", "UTC"},
		{"empty TZ is UTC, as in Go", "", true, "/usr/share/zoneinfo/Asia/Tokyo", "UTC"},
		{"TZ=UTC", "UTC", true, "", "UTC"},
		{"absolute path named by its zoneinfo suffix", tokyo, true, "", "Asia/Tokyo"},
		{"colon and absolute path", ":" + tokyo, true, "/other/zoneinfo/Europe/Paris", "Asia/Tokyo"},
		{"missing file is UTC", "/no/such/zone/file", true, "", "UTC"},
		{"missing file under zoneinfo is UTC, as in Go", "/no/such/zoneinfo/Asia/Tokyo", true, "/usr/share/zoneinfo/Asia/Tokyo", "UTC"},
		{"a file that is not zone data is UTC", junk, true, "", "UTC"},
		{"zone file outside zoneinfo has no name", outside, true, "", ""},
		{"unset TZ uses the link", "", false, "/var/db/timezone/zoneinfo/America/New_York", "America/New_York"},
		{"unset TZ and no link", "", false, "", ""},
		{"unset TZ and a link outside zoneinfo", "", false, "/etc/somewhere/else", ""},
	} {
		if got := zoneNameFrom(c.tz, c.set, c.link); got != c.want {
			t.Errorf("%s: zoneNameFrom(%q, %v, %q) = %q, want %q", c.name, c.tz, c.set, c.link, got, c.want)
		}
	}
}

// seedAliceSchedule is a stored schedule owned by the (non-admin) account behind tok.
func (e *mcpEnv) seedAliceSchedule(target int64) int64 {
	e.t.Helper()
	return seedRecurring(e.t, e.s.st, target, "alice", RecurringTask{Name: "Nightly", Freq: "daily", AtTime: "08:00",
		Enabled: true, Rows: `[{"code":"600519"}]`})
}

func (e *mcpEnv) browserRunNow(id int64) *httpResultCode {
	e.t.Helper()
	w := e.do("alice", "POST", fmt.Sprintf("/api/admin/batch/recurring/%d/run", id), "")
	return &httpResultCode{w.Code, w.Body.String()}
}

type httpResultCode struct {
	Code int
	Body string
}

// The browser's run-now is refused outside the group's run window, and runs once the window opens.
func TestBrowserScheduleRunNowIsRefusedOutsideTheRunWindow(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, target := e.runner()
		id := e.seedAliceSchedule(target)
		h := time.Now().In(e.s.panelLocation()).Hour()
		closed := fmt.Sprintf("%d-%d", (h+2)%24, (h+3)%24) // an hour that is not this one
		if err := e.s.st.SetGroupGovernance(e.ou, nil, nil, &closed); err != nil {
			t.Fatal(err)
		}
		jobs := countRows(t, e.s.st, "batch_jobs")
		if r := e.browserRunNow(id); r.Code != 403 || !strings.Contains(r.Body, "only allowed during") {
			t.Fatalf("outside the window: %d %s", r.Code, r.Body)
		}
		if countRows(t, e.s.st, "batch_jobs") != jobs {
			t.Fatal("a refused run now queued a job")
		}
		open := ""
		if err := e.s.st.SetGroupGovernance(e.ou, nil, nil, &open); err != nil {
			t.Fatal(err)
		}
		if r := e.browserRunNow(id); r.Code != 200 {
			t.Fatalf("with the window open: %d %s", r.Code, r.Body)
		}
	})
}

// The browser's run-now is refused at the active-run cap with 409.
func TestBrowserScheduleRunNowIsRefusedAtTheActiveRunCap(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, target := e.runner()
		id := e.seedAliceSchedule(target)
		one := 1
		if err := e.s.st.SetGroupGovernance(e.ou, nil, &one, nil); err != nil {
			t.Fatal(err)
		}
		if r := e.browserRunNow(id); r.Code != 200 {
			t.Fatalf("the first run within the cap: %d %s", r.Code, r.Body)
		}
		jobs := countRows(t, e.s.st, "batch_jobs")
		if r := e.browserRunNow(id); r.Code != 409 || !strings.Contains(r.Body, "maximum number of active runs") {
			t.Fatalf("at the cap: %d %s", r.Code, r.Body)
		}
		if countRows(t, e.s.st, "batch_jobs") != jobs {
			t.Fatal("a refused run now queued a job")
		}
	})
}

// The browser's run-now honours the unit's allow-list on the recurring surface: a workflow granted only for
// runs is refused with 403.
func TestBrowserScheduleRunNowIsRefusedByTheRecurringAllowList(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, target := e.runner()
		id := e.seedAliceSchedule(target)
		e.s.st.SetGroupRestricted(e.ou, true)
		if err := e.s.st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: target, Surfaces: SurfaceRun}}); err != nil {
			t.Fatal(err)
		}
		jobs := countRows(t, e.s.st, "batch_jobs")
		if r := e.browserRunNow(id); r.Code != 403 || !strings.Contains(r.Body, "not available to your group") {
			t.Fatalf("a run-only grant: %d %s", r.Code, r.Body)
		}
		if countRows(t, e.s.st, "batch_jobs") != jobs {
			t.Fatal("a refused run now queued a job")
		}
		if err := e.s.st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: target, Surfaces: SurfaceRecurring}}); err != nil {
			t.Fatal(err)
		}
		if r := e.browserRunNow(id); r.Code != 200 {
			t.Fatalf("with the recurring surface granted: %d %s", r.Code, r.Body)
		}
	})
}

// A workflow that left the caller's allowed set blocks every change to the schedule and resuming it, but
// pausing it stays possible.
func TestMCPScheduleAllowListDriftBlocksEditsAndResume(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		other := e.seedRunTarget("Other")
		id := e.seedAliceSchedule(target)
		e.s.st.SetGroupRestricted(e.ou, true)
		if err := e.s.st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: other}}); err != nil {
			t.Fatal(err)
		}

		for name, args := range map[string]map[string]any{
			"rename":      {"id": id, "name": "Renamed"},
			"retime":      {"id": id, "at_time": "09:00"},
			"concurrency": {"id": id, "concurrency": 2},
		} {
			if res := e.call(tok, "update_schedule", args); !res.IsError {
				t.Errorf("%s of a schedule whose workflow left the allow-list was accepted", name)
			}
		}
		if task, _ := e.s.st.GetRecurringTask(id); task.Name != "Nightly" || task.AtTime != "08:00" {
			t.Fatalf("a refused edit was stored: %+v", task)
		}

		// Pausing is always allowed; resuming is not.
		var out mcpScheduleResult
		e.callOK(tok, "set_schedule_enabled", map[string]any{"id": id, "enabled": false}, &out)
		if out.Schedule.Enabled {
			t.Fatalf("pause: %+v", out)
		}
		if res := e.call(tok, "set_schedule_enabled", map[string]any{"id": id, "enabled": true}); !res.IsError {
			t.Fatal("a schedule whose workflow left the allow-list was resumed")
		}
		if task, _ := e.s.st.GetRecurringTask(id); task.Enabled {
			t.Fatal("the refused resume was stored")
		}

		// Back in the set, both work.
		if err := e.s.st.SetGroupTargets(e.ou, []GroupTarget{{TargetID: target}}); err != nil {
			t.Fatal(err)
		}
		e.callOK(tok, "set_schedule_enabled", map[string]any{"id": id, "enabled": true}, &out)
		e.callOK(tok, "update_schedule", map[string]any{"id": id, "name": "Renamed"}, &out)
		if out.Schedule.Name != "Renamed" || !out.Schedule.Enabled {
			t.Fatalf("%+v", out)
		}
	})
}

// The browser edit applies the toggle before the fields: a toggle that fails saves nothing and reports the
// error, and a successful edit reports success with both applied.
func TestScheduleEditAppliesTheToggleBeforeTheFields(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		_, target := e.runner()
		st := e.s.st
		id := e.seedAliceSchedule(target)
		sid := strconv.FormatInt(id, 10)
		body := fmt.Sprintf(`{"name":"Both","target_id":%d,"rows":[{"code":"1"}],"freq":"daily","at_time":"09:15","enabled":false}`, target)
		if w := e.do("alice", "PUT", "/api/admin/batch/recurring/"+sid, body); w.Code != 200 {
			t.Fatalf("edit with a toggle: %d %s", w.Code, w.Body.String())
		}
		if got, _ := st.GetRecurringTask(id); got.Enabled || got.Name != "Both" || got.AtTime != "09:15" {
			t.Fatalf("after the edit: %+v", got)
		}
		if len(e.runAuditRows("schedule.disable", sid)) != 1 || len(e.runAuditRows("schedule.update", sid)) != 1 {
			t.Fatal("the edit and the toggle are not both audited once")
		}

		// A toggle that fails (the task is gone) saves nothing and reports it, with no update row.
		stale, _ := st.GetRecurringTask(id)
		st.DeleteRecurringTask(id)
		in := recurringIn{Name: "Late", TargetID: target, Rows: []map[string]string{{"code": "1"}}, Freq: "daily", AtTime: "10:00", Enabled: true}
		rerr := e.s.updateRecurring("alice", stale, in, runOrigin{})
		if rerr == nil || rerr.Status != 404 {
			t.Fatalf("an edit of a gone task: %v", rerr)
		}
		if _, ok := st.GetRecurringTask(id); ok {
			t.Fatal("the failed edit recreated the task")
		}
		if n := len(e.runAuditRows("schedule.update", sid)); n != 1 {
			t.Fatalf("%d schedule.update rows after the failed edit, want the one from before", n)
		}
	})
}

// Replacing the rows checks the rows, not the stored name: a long name made in the browser stays editable.
func TestMCPScheduleRowReplacementSkipsTheStoredNameCheck(t *testing.T) {
	forMCPScheduleEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		long := strings.Repeat("n", mcpScheduleNameMax+100)
		id := seedRecurring(t, e.s.st, target, "alice", RecurringTask{Name: long, Freq: "daily", AtTime: "08:00",
			Enabled: true, Rows: `[{"code":"600519"}]`})
		var out mcpScheduleResult
		e.callOK(tok, "update_schedule", map[string]any{"id": id, "rows": []map[string]string{{"code": "1"}, {"code": "2"}}}, &out)
		if out.Schedule.RowCount != 2 || out.Schedule.Name != long {
			t.Fatalf("%+v", out.Schedule)
		}
		// A supplied name is still held to the limit.
		if res := e.call(tok, "update_schedule", map[string]any{"id": id, "name": long}); !res.IsError {
			t.Fatal("an over-long supplied name was accepted")
		}
	})
}
