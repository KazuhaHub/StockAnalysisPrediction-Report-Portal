package app

import (
	"strings"
	"testing"
	"time"
)

// forCorrectionDrivers runs fn on SQLite and, when TEST_POSTGRES_DSN is set, on Postgres. The index
// under test is an expression index, which is exactly the part the two engines could disagree on.
func forCorrectionDrivers(t *testing.T, fn func(t *testing.T, st *Store)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { fn(t, newTestStore(t)) })
	t.Run("postgres", func(t *testing.T) {
		fn(t, pgStore(t, "prediction_marks", "prediction_claims", "prediction_sets", "audit_log", "reports"))
	})
}

func correctionCount(t *testing.T, st *Store, origID int64) int {
	t.Helper()
	var n int
	if err := st.queryRow(`SELECT COUNT(*) FROM prediction_sets WHERE corrects_set_id=?`, origID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestCorrectionRowKeepsTheIdempotencyKey pins the shape of migration 0035 on both drivers: a retried
// ingest of a stored payload is still one row, a refused row may be corrected by exactly one row that
// carries the same payload, and the database itself refuses a second correction even when the Go
// check is bypassed.
func TestCorrectionRowKeepsTheIdempotencyKey(t *testing.T) {
	forCorrectionDrivers(t, func(t *testing.T, st *Store) {
		annotated := predWire(func(m map[string]any) {
			m["baseline"].(map[string]any)["as_of"] = "2026-10-16（周五收盘，15:00 CST）"
		})
		orig := seedRefusedSet(t, st, "600170", annotated, []predError{{Reason: reasonBadDate, Path: "baseline.as_of", Detail: "old"}})

		// A retry of the same ingest finds the original row, as before.
		reportID := reportOfSet(t, st, orig)
		again, dup, err := st.InsertPredictionSet(reportID, &predSetRow{
			Symbol: "600170", Rtype: predTestRtype, MadeAt: receipt.Format(time.RFC3339), State: predStateRejected,
			Payload: string(annotated), PayloadSHA: sha256Hex(annotated),
		}, nil)
		if err != nil || !dup || again != orig {
			t.Fatalf("retry: id=%d dup=%v err=%v, want the original %d as a duplicate", again, dup, err, orig)
		}

		set, claims, errs := classifyPredictions(predInput{Raw: annotated, Rtype: predTestRtype, Symbol: "600170",
			MadeAt: receipt, BodySHA: "body", BenchCode: "sh000852"})
		if len(errs) > 0 || set == nil {
			t.Fatalf("classifier still refuses the payload: %v", errs)
		}
		corr, ok, err := st.InsertPredictionCorrection(orig, set, claims, nil)
		if err != nil || !ok || corr == 0 || corr == orig {
			t.Fatalf("correction: id=%d ok=%v err=%v", corr, ok, err)
		}

		// The retry still resolves to the original, never to its correction.
		if again, dup, err := st.InsertPredictionSet(reportID, &predSetRow{PayloadSHA: sha256Hex(annotated)}, nil); err != nil || !dup || again != orig {
			t.Fatalf("retry after correction: id=%d dup=%v err=%v, want the original %d", again, dup, err, orig)
		}
		// A second correction through the store is a no-op.
		if id, ok, err := st.InsertPredictionCorrection(orig, set, claims, nil); err != nil || ok || id != corr {
			t.Fatalf("second correction: id=%d ok=%v err=%v, want the existing %d unchanged", id, ok, err, corr)
		}
		// And the database refuses one written around the store.
		if _, err := st.exec(`INSERT INTO prediction_sets(`+predSetCopyCols+`, state, errors, corrects_set_id)
			SELECT `+predSetCopyCols+`, state, errors, id FROM prediction_sets WHERE id=?`, orig); err == nil ||
			!strings.Contains(strings.ToLower(err.Error()), "unique") {
			t.Fatalf("a second correction written around the store: err=%v, want the unique index to refuse it", err)
		}
		if n := correctionCount(t, st, orig); n != 1 {
			t.Fatalf("corrections of the original = %d, want 1", n)
		}

		var origState, origErrs string
		if err := st.queryRow(`SELECT state, errors FROM prediction_sets WHERE id=?`, orig).Scan(&origState, &origErrs); err != nil {
			t.Fatal(err)
		}
		if origState != predStateRejected || origErrs == "" {
			t.Fatalf("original became state=%q errors=%q; the ledger never rewrites a row", origState, origErrs)
		}
	})
}

// A correction is refused for anything that is not a stored refusal of a live report.
func TestCorrectionOnlyForARefusedRow(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	raw := predWire(nil)
	set, claims, errs := classifyPredictions(predInput{Raw: raw, Rtype: predTestRtype, Symbol: "600171",
		MadeAt: receipt, BodySHA: "body", BenchCode: "sh000852"})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	reportID := seedReportOnly(t, st, "600171", "2026-10-17", "")
	set.Symbol, set.Rtype, set.MadeAt, set.MadeOn, set.Cohort = "600171", predTestRtype, receipt.Format(time.RFC3339), "2026-10-17", "2026-10"
	set.Payload, set.PayloadSHA = string(raw), sha256Hex(raw)
	accepted, _, err := st.InsertPredictionSet(reportID, set, claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.InsertPredictionCorrection(accepted, set, claims, nil); err == nil || ok {
		t.Fatalf("correcting an accepted row: ok=%v err=%v, want a refusal", ok, err)
	}
	if _, ok, err := st.InsertPredictionCorrection(accepted+1000, set, claims, nil); err == nil || ok {
		t.Fatalf("correcting a missing row: ok=%v err=%v, want a refusal", ok, err)
	}
}

// TestMembershipCountsACorrectedRefusalOnce: the refused row a correction supersedes is reported as
// corrected, outside the report total, so one ingest is never counted twice.
func TestMembershipCountsACorrectedRefusalOnce(t *testing.T) {
	t.Parallel()
	refused := &groupSet{ID: 1, Symbol: "600172", State: predStateRejected, MadeAt: "2026-10-17T13:14:00Z", Cohort: "2026-10", Corrected: true}
	correction := &groupSet{ID: 2, Symbol: "600172", State: predStateAccepted, MadeAt: "2026-10-17T13:14:00Z", Cohort: "2026-10",
		BaseCheck: baseMatch, DecisionQuality: predQualityNormal}
	plain := &groupSet{ID: 3, Symbol: "600173", State: predStateRejected, MadeAt: "2026-10-18T13:14:00Z", Cohort: "2026-10"}

	statuses := map[int64]string{}
	for _, v := range classifyMembership([]*groupSet{correction, plain, refused}, time.Time{}, nil) {
		statuses[v.Set.ID] = v.Status
	}
	if statuses[1] != membershipCorrected || statuses[2] != membershipMember || statuses[3] != predStateRejected {
		t.Fatalf("statuses = %v", statuses)
	}

	members, _, cov := forecastMembership([]*groupSet{refused, correction, plain}, time.Time{}, "")
	if len(members) != 1 || members[0].ID != 2 {
		t.Fatalf("members = %v, want the correction", members)
	}
	if cov.Reports != 2 || cov.Corrected != 1 || cov.Rejected != 1 || cov.Member != 1 {
		t.Fatalf("coverage = %+v, want reports 2 (corrected 1 outside it), rejected 1, member 1", cov)
	}
}

func reportOfSet(t *testing.T, st *Store, setID int64) int64 {
	t.Helper()
	var id int64
	if err := st.queryRow(`SELECT report_id FROM prediction_sets WHERE id=?`, setID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
