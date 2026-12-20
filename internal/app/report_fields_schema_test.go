package app

import "testing"

func TestReportFieldsStepDeclaresExactlyTheColumn(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	steps := st.migrations()
	if next := followingStep(steps, "0032"); next != "0033" {
		t.Fatalf("the report fields step must directly precede the run origin step (0033), got %s", next)
	}
	m := migration0032()
	if !m.restore.olderDumpOK || m.restore.needsDataUpgrade || m.restore.upgradeOnRestore {
		t.Fatalf("step = %+v: a step that writes no data must accept an older dump and nothing more", m.restore)
	}
	if len(m.columns) != 1 || m.columns[0] != (colRef{"reports", "fields"}) || len(m.tables) != 0 || len(m.indices) != 0 {
		t.Fatalf("declared = %+v %v %v", m.columns, m.tables, m.indices)
	}
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatalf("a fresh store must satisfy the step: %v", err)
	}
}

func TestUpsertReportStoresAndReplacesFields(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	r := Rep{Symbol: "600160", Date: "2026-12-15", RType: "投资决策建议", Title: "t", MD: "# body",
		Fields: `{"rating":{"v":"增持","src":"ingest"}}`}
	id, created, err := st.UpsertReport(r)
	if err != nil || !created {
		t.Fatalf("insert: %v created=%v", err, created)
	}
	if got := st.reportFieldsRaw(id); got != r.Fields {
		t.Fatalf("stored %q, want %q", got, r.Fields)
	}
	// A re-ingest replaces the report and its fields with it: a field the producer stopped sending
	// does not linger on the new body.
	r.Fields = ""
	if _, created, err := st.UpsertReport(r); err != nil || created {
		t.Fatalf("overwrite: %v created=%v", err, created)
	}
	if got := st.reportFieldsRaw(id); got != "" {
		t.Fatalf("after a re-ingest without fields: %q", got)
	}
}
