package app

import (
	"encoding/json"
	"testing"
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

// TestReplayAsOfRejections pins the backfill: a set refused only over baseline.as_of becomes the set
// the classifier now accepts, in place and with its claims and pending marks; a set refused for any
// other reason is left alone; a dry run writes nothing; and a second apply changes nothing.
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

	rows, err := st.replayAsOfRejections(false, false, receipt.AddDate(0, 0, 1))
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
		if r.SetID == target && (r.AsOfRead != "2026-10-16" || r.NewState != predStateAccepted) {
			t.Fatalf("target previewed as %+v", r)
		}
		if r.SetID == stillBad && r.NewState != predStateRejected {
			t.Fatalf("a still-invalid payload previewed as %q", r.NewState)
		}
	}
	if s, _, _, _ := setState(t, st, target); s != predStateRejected {
		t.Fatalf("dry run changed the target to %q", s)
	}

	if _, err := st.replayAsOfRejections(true, false, receipt.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if s, asOf, claims, marks := setState(t, st, target); s != predStateAccepted || asOf != "2026-10-16" || claims == 0 || marks == 0 {
		t.Fatalf("target after apply: state=%q as_of=%q claims=%d marks=%d", s, asOf, claims, marks)
	}
	for _, id := range []int64{mixed, stillBad} {
		if s, _, claims, _ := setState(t, st, id); s != predStateRejected || claims != 0 {
			t.Fatalf("set %d after apply: state=%q claims=%d, want untouched", id, s, claims)
		}
	}
	audited, _ := st.ListAudit(AuditFilter{Action: AuditForecastReplay})
	if len(audited) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(audited))
	}

	again, err := st.replayAsOfRejections(true, false, receipt.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range again {
		if r.Applied {
			t.Fatalf("second apply wrote set %d", r.SetID)
		}
	}
	if _, _, claims, _ := setState(t, st, target); claims != len(mustClaims(t, annotated)) {
		t.Fatalf("claims doubled: %d", claims)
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
