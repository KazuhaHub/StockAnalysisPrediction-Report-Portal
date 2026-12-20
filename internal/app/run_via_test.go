package app

import (
	"fmt"
	"testing"
)

func TestRunViaStepDeclaresExactlyTheColumn(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	steps := st.migrations()
	if next := followingStep(steps, "0033"); next != "0034" {
		t.Fatalf("the run origin step must directly precede the token grants step (0034), got %s", next)
	}
	m := migration0033()
	if !m.restore.olderDumpOK || m.restore.needsDataUpgrade || m.restore.upgradeOnRestore {
		t.Fatalf("step = %+v: a step that writes no data must accept an older dump and nothing more", m.restore)
	}
	if len(m.columns) != 1 || m.columns[0] != (colRef{"batch_jobs", "via"}) || len(m.tables) != 0 || len(m.indices) != 0 {
		t.Fatalf("declared = %+v %v %v", m.columns, m.tables, m.indices)
	}
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatalf("a fresh store must satisfy the step: %v", err)
	}
	// Re-running the step after a crash between the DDL and the ledger row is a no-op.
	if err := m.up(st.poolExec()); err != nil {
		t.Fatalf("re-run: %v", err)
	}
}

// The closed set is what the UI translates; a value outside it would show as a raw identifier.
func TestRunViaValuesAreTheClosedSet(t *testing.T) {
	t.Parallel()
	want := []string{"web", "api", "mcp", "schedule", "app"}
	if fmt.Sprint(runVias) != fmt.Sprint(want) {
		t.Fatalf("runVias = %v, want %v", runVias, want)
	}
	cases := map[string]string{"": RunViaWeb, "mcp": RunViaMCP}
	for in, want := range cases {
		if got := (runOrigin{Via: in}).jobVia(); got != want {
			t.Errorf("runOrigin{Via:%q}.jobVia() = %q, want %q", in, got, want)
		}
	}
}

// A job created before the column existed (or by a path that names no origin) reads as "", which the
// UI shows as nothing rather than guessing.
func TestBatchJobWithoutViaReadsEmpty(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	tgt := seedTarget(t, st)
	id, err := st.CreateBatchJob(tgt, 1, 0, "alice", []map[string]string{{"code": "600519"}}, "normal")
	if err != nil {
		t.Fatal(err)
	}
	if j, _ := st.GetBatchJob(id); j.Via != "" {
		t.Fatalf("via = %q, want empty", j.Via)
	}
	if v := jobJSON(BatchJob{}); v["via"] != "" {
		t.Fatalf("jobJSON via = %v, want empty", v["via"])
	}
}

func TestRecurringFireRecordsScheduleVia(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	tgt := seedTarget(t, st)
	s := okProviderServer(st)
	task, _ := st.GetRecurringTask(seedRecurring(t, st, tgt, "alice",
		RecurringTask{Name: "v", Freq: "daily", AtTime: "00:00", Enabled: true}))
	job, err := s.fireRecurringTask(task)
	if err != nil || job == 0 {
		t.Fatalf("fire: %d %v", job, err)
	}
	if j, _ := st.GetBatchJob(job); j.Via != RunViaSchedule {
		t.Fatalf("via = %q, want %q", j.Via, RunViaSchedule)
	}
}

// The browser and the MCP connector share submitRun; each stores its own origin, and the job detail
// the queue drawer reads carries it.
func TestSubmitRecordsWebAndMCPVia(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		tok, target := e.runner()
		var out mcpStartRunOut
		e.callOK(tok, "start_run", map[string]any{"target_id": target, "rows": []map[string]string{{"code": "600519"}}}, &out)
		if out.Run == nil {
			t.Fatalf("start_run answered %+v", out)
		}
		if j := jobOf(t, e, out.Run.ID); j.Via != RunViaMCP {
			t.Fatalf("mcp via = %q", j.Via)
		}

		body := fmt.Sprintf(`{"target_id":%d,"concurrency":1,"surface":"run","rows":[{"code":"000001"}]}`, target)
		w := e.do("alice", "POST", "/api/admin/batch/jobs", body)
		if w.Code != 200 {
			t.Fatalf("browser submit: %d %s", w.Code, w.Body.String())
		}
		browserJob := int64(decodeMap(t, w)["job_id"].(float64))
		if j := jobOf(t, e, browserJob); j.Via != RunViaWeb {
			t.Fatalf("browser via = %q", j.Via)
		}

		w = e.do("alice", "GET", fmt.Sprintf("/api/admin/batch/jobs/%d", browserJob), "")
		if w.Code != 200 {
			t.Fatalf("detail: %d %s", w.Code, w.Body.String())
		}
		job, _ := decodeMap(t, w)["job"].(map[string]any)
		if job["via"] != RunViaWeb {
			t.Fatalf("detail job via = %v", job["via"])
		}
	})
}
