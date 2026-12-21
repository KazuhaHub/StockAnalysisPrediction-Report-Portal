package app

import (
	"encoding/json"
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

// correctionCopyCols are the columns the 2026-12-21 backfill copied from a refused row into its
// correction. No code path writes correction rows any more, so the tests write them the same way.
const correctionCopyCols = `report_id, symbol, rtype, version, title, report_date, made_at, made_on, cohort, zone,
	payload, payload_truncated, payload_sha256, body_sha256, bench_code, attributed_ou`

func appendCorrection(st *Store, origID int64) error {
	_, err := st.exec(`INSERT INTO prediction_sets(`+correctionCopyCols+`, state, errors, corrects_set_id)
		SELECT `+correctionCopyCols+`, ?, '[]', id FROM prediction_sets WHERE id=?`, predStateAccepted, origID)
	return err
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
		raw := predWire(nil)
		orig := seedRefusedSet(t, st, "600170", raw, []predError{{Reason: reasonBadDate, Path: "baseline.as_of", Detail: "old"}})

		// A retry of the same ingest finds the original row, as before.
		reportID := reportOfSet(t, st, orig)
		retry := func(when string) {
			t.Helper()
			again, dup, err := st.InsertPredictionSet(reportID, &predSetRow{
				Symbol: "600170", Rtype: predTestRtype, MadeAt: receipt.Format(time.RFC3339), State: predStateRejected,
				Payload: string(raw), PayloadSHA: sha256Hex(raw),
			}, nil)
			if err != nil || !dup || again != orig {
				t.Fatalf("retry %s: id=%d dup=%v err=%v, want the original %d as a duplicate", when, again, dup, err, orig)
			}
		}
		retry("before the correction")

		// One correction row carrying the same payload fits beside the original...
		if err := appendCorrection(st, orig); err != nil {
			t.Fatalf("correction: %v", err)
		}
		// ...a retry still resolves to the original, never to its correction...
		retry("after the correction")
		// ...and the database refuses a second correction of the same row.
		if err := appendCorrection(st, orig); err == nil || !strings.Contains(strings.ToLower(err.Error()), "unique") {
			t.Fatalf("a second correction: err=%v, want the unique index to refuse it", err)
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

// seedRefusedSet writes a set as the classifier stores a refusal: the payload verbatim,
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

func reportOfSet(t *testing.T, st *Store, setID int64) int64 {
	t.Helper()
	var id int64
	if err := st.queryRow(`SELECT report_id FROM prediction_sets WHERE id=?`, setID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
