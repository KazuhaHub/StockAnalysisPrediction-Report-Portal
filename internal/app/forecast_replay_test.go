package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// seedRefusedSet writes a set exactly as the old classifier stored a refusal: the payload verbatim,
// state rejected, and the errors it recorded.
func seedRefusedSet(t *testing.T, st *Store, symbol string, payload json.RawMessage, errs []predError) int64 {
	t.Helper()
	id := seedReportOnly(t, st, symbol, "2026-10-17", "")
	madeOn, _ := shanghaiDate(receipt)
	setID, _, err := st.InsertPredictionSet(id, &predSetRow{
		Symbol: symbol, Rtype: predTestRtype, MadeAt: receipt.Format("2006-01-02T15:04:05Z"), MadeOn: madeOn,
		Cohort: madeOn[:7], Zone: predZone, State: predStateRejected, Errors: marshalErrors(errs),
		Payload: string(payload), PayloadSHA: sha256Hex(payload), BodySHA: "body", BenchCode: "sh000852",
	}, nil)
	if err != nil {
		t.Fatalf("seed refused set: %v", err)
	}
	return setID
}

func setState(t *testing.T, st *Store, id int64) (state, asOf string, claims, marks int) {
	t.Helper()
	if err := st.db.QueryRow(st.bind(`SELECT state, emitted_base_as_of FROM prediction_sets WHERE id=?`), id).
		Scan(&state, &asOf); err != nil {
		t.Fatal(err)
	}
	_ = st.db.QueryRow(st.bind(`SELECT COUNT(*) FROM prediction_claims WHERE set_id=?`), id).Scan(&claims)
	_ = st.db.QueryRow(st.bind(`SELECT COUNT(*) FROM prediction_marks WHERE set_id=?`), id).Scan(&marks)
	return
}

// TestReplayAsOfRejections pins the backfill: a set refused only over baseline.as_of gains a correction
// row with the set the classifier now accepts, its claims and pending marks, while the refused row stays
// exactly as stored; a set refused for any other reason is left alone; a dry run writes nothing; and a
// second apply changes nothing.
func TestReplayAsOfRejections(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	asOfErr := predError{Reason: reasonBadDate, Path: "baseline.as_of", Detail: "old refusal"}

	annotated := predWire(func(m map[string]any) {
		m["baseline"].(map[string]any)["as_of"] = "2026-10-16（周五收盘，15:00 CST）"
	})
	target := seedRefusedSet(t, st, "600160", annotated, []predError{asOfErr})
	// Refused for something this change did not touch, alongside as_of: stays refused.
	mixed := seedRefusedSet(t, st, "600161", annotated, []predError{asOfErr,
		{Reason: reasonBadEnum, Path: "decision_status", Detail: "x"}})
	// Refused only over as_of, but the payload is still refused today for another reason.
	stillBad := seedRefusedSet(t, st, "600162", predWire(func(m map[string]any) {
		m["baseline"].(map[string]any)["as_of"] = "2026-10-16（收盘）"
		m["decision_status"] = "nonsense"
	}), []predError{asOfErr})

	// A later run of the target's symbol this month, accepted: today it is the member.
	later := predWire(func(m map[string]any) { m["emitter"].(map[string]any)["version"] = "V3.16.3" })
	laterSet, laterClaims, lerrs := classifyPredictions(predInput{Raw: later, Rtype: predTestRtype, Symbol: "600160",
		MadeAt: receipt.Add(time.Hour), BodySHA: "body", BenchCode: "sh000852"})
	if len(lerrs) > 0 {
		t.Fatal(lerrs)
	}
	laterSet.Symbol, laterSet.Rtype, laterSet.MadeAt = "600160", predTestRtype, receipt.Add(time.Hour).Format(time.RFC3339)
	laterSet.MadeOn, laterSet.Cohort, laterSet.Payload, laterSet.PayloadSHA = "2026-10-17", "2026-10", string(later), sha256Hex(later)
	laterID, _, err := st.InsertPredictionSet(reportOfSet(t, st, target), laterSet, laterClaims)
	if err != nil {
		t.Fatal(err)
	}

	rows, err := st.replayAsOfRejections(false, receipt.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("dry run listed %d candidates, want 2 (the mixed refusal is not one): %+v", len(rows), rows)
	}
	for _, r := range rows {
		if r.Applied {
			t.Fatalf("dry run applied set %d", r.SetID)
		}
		if r.SetID == target && (r.AsOfRead != "2026-10-16" || r.NewState != predStateAccepted || r.Displaces != laterID) {
			t.Fatalf("target previewed as %+v", r)
		}
		if r.SetID == stillBad && r.NewState != predStateRejected {
			t.Fatalf("a still-invalid payload previewed as %q", r.NewState)
		}
	}
	if n := correctionCount(t, st, target); n != 0 {
		t.Fatalf("dry run wrote %d correction rows", n)
	}

	applied, err := st.replayAsOfRejections(true, receipt.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	var corr int64
	for _, r := range applied {
		if r.SetID == target {
			corr = r.CorrectionID
		}
	}
	if corr == 0 {
		t.Fatalf("apply reported no correction row for the target: %+v", applied)
	}
	if s, _, claims, marks := setState(t, st, target); s != predStateRejected || claims != 0 || marks != 0 {
		t.Fatalf("refused row after apply: state=%q claims=%d marks=%d, want it untouched", s, claims, marks)
	}
	if s, asOf, claims, marks := setState(t, st, corr); s != predStateAccepted || asOf != "2026-10-16" || claims == 0 || marks == 0 {
		t.Fatalf("correction row: state=%q as_of=%q claims=%d marks=%d", s, asOf, claims, marks)
	}
	var corrMadeAt, origMadeAt string
	var corrReport, origReport int64
	_ = st.queryRow(`SELECT made_at, report_id FROM prediction_sets WHERE id=?`, corr).Scan(&corrMadeAt, &corrReport)
	_ = st.queryRow(`SELECT made_at, report_id FROM prediction_sets WHERE id=?`, target).Scan(&origMadeAt, &origReport)
	if corrMadeAt != origMadeAt || corrReport != origReport {
		t.Fatalf("correction made_at=%q report=%d, want the original's %q / %d", corrMadeAt, corrReport, origMadeAt, origReport)
	}
	for _, id := range []int64{mixed, stillBad} {
		if n := correctionCount(t, st, id); n != 0 {
			t.Fatalf("set %d gained %d correction rows, want none", id, n)
		}
	}
	audited, _ := st.ListAudit(AuditFilter{Action: AuditForecastReplay})
	if len(audited) != 1 || !strings.Contains(audited[0].Detail, fmt.Sprintf(`"correction_set_id":%d`, corr)) {
		t.Fatalf("audit rows = %+v, want one naming correction %d", audited, corr)
	}

	again, err := st.replayAsOfRejections(true, receipt.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range again {
		if r.Applied || r.SetID == target {
			t.Fatalf("second apply touched set %d: %+v", r.SetID, r)
		}
	}
	if n := correctionCount(t, st, target); n != 1 {
		t.Fatalf("corrections of the target = %d, want 1", n)
	}

	// The month's coverage counts the ingest once: corrected, outside the total, with the correction
	// standing in its place.
	sets, err := st.loadForecastGroupSets(predTestRtype, "2026-10-01", "2026-10-31", forecastPopulation{Key: "all"})
	if err != nil {
		t.Fatal(err)
	}
	members, _, cov := forecastMembership(sets, time.Time{}, "")
	if cov.Corrected != 1 || cov.Reports != len(sets)-1 || cov.Rejected != 2 || cov.Duplicate != 1 {
		t.Fatalf("coverage = %+v over %d rows, want corrected 1, reports %d, rejected 2, duplicate 1", cov, len(sets), len(sets)-1)
	}
	for _, m := range members {
		if m.Symbol == "600160" && m.ID != corr {
			t.Fatalf("member of 600160 is %d, want the correction %d (the later run %d is now a duplicate)", m.ID, corr, laterID)
		}
	}
}

func mustClaims(t *testing.T, raw json.RawMessage) []predClaimRow {
	t.Helper()
	_, claims, errs := classify(t, raw, predTestRtype)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	return claims
}
