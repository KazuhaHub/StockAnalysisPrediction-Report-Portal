package app

// Replaying prediction sets that were refused only over baseline.as_of.
//
// Until the classifier learned to read an annotated quote time ("2026-12-18（周五收盘，15:00 CST）")
// and to drop a value it cannot read, any such value refused the whole set. The payload of every
// refused set is stored verbatim with its receipt instant, so the set the classifier would accept
// today can be rebuilt exactly as it would have been at receipt: same payload, same made_at, same
// frozen benchmark. That is what this does, and nothing wider:
//
//   - Only sets whose every recorded error is on baseline.as_of. A set refused for anything else
//     stays refused; replaying it would mean re-judging a producer bug this change did not fix.
//   - Only sets whose payload was stored whole. A truncated payload is not the one that was sent.
//   - The row is updated in place, keeping its id, report, version, title and attribution. Inserting
//     a second row would collide with the (report_id, payload_sha256) idempotency key by design.
//   - Dry run by default. --apply writes, one transaction per set, and records each in the audit log.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/config"
)

// predReplayRow is one candidate and what the classifier now makes of it.
type predReplayRow struct {
	SetID    int64  `json:"set_id"`
	Symbol   string `json:"symbol"`
	MadeOn   string `json:"made_on"`
	AsOfSent string `json:"as_of_sent"`
	AsOfRead string `json:"as_of_read"` // "" when the value is dropped
	NewState string `json:"new_state"`  // what the set becomes; "rejected" means it is left alone
	// MatureCohort is true when the set's month already has a mature (published, final) cell. Adding
	// a set there changes a number that was presented as final, so it is skipped unless asked for.
	MatureCohort bool   `json:"mature_cohort"`
	Reason       string `json:"reason,omitempty"`
	Applied      bool   `json:"applied"`
}

// ReplayAsOfRejections opens the configured store and replays (or, without apply, previews) every
// set refused only over baseline.as_of.
func ReplayAsOfRejections(cfgPath string, apply, includeMature bool) ([]predReplayRow, error) {
	c, err := config.EnsureConfig(cfgPath)
	if err != nil {
		return nil, err
	}
	st, err := OpenStore(c.DBDriver, c.DBSource())
	if err != nil {
		return nil, err
	}
	defer st.Close()
	return st.replayAsOfRejections(apply, includeMature, time.Now())
}

func (s *Store) replayAsOfRejections(apply, includeMature bool, now time.Time) ([]predReplayRow, error) {
	type cand struct {
		id                    int64
		symbol, rtype, madeAt string
		madeOn, payload, errs string
		bodySHA, benchCode    string
	}
	rows, err := s.db.Query(s.bind(`SELECT id, symbol, rtype, made_at, made_on, payload, errors,
			body_sha256, bench_code
		FROM prediction_sets
		WHERE state=? AND payload_truncated=0 AND report_id IS NOT NULL
		ORDER BY id`), predStateRejected)
	if err != nil {
		return nil, err
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.symbol, &c.rtype, &c.madeAt, &c.madeOn, &c.payload, &c.errs,
			&c.bodySHA, &c.benchCode); err != nil {
			rows.Close()
			return nil, err
		}
		if onlyAsOfErrors(c.errs) {
			cands = append(cands, c)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]predReplayRow, 0, len(cands))
	for _, c := range cands {
		r := predReplayRow{SetID: c.id, Symbol: c.symbol, MadeOn: c.madeOn}
		var wire struct {
			Baseline struct {
				AsOf string `json:"as_of"`
			} `json:"baseline"`
		}
		_ = json.Unmarshal(unwrapStringEncodedObject(json.RawMessage(c.payload)), &wire)
		r.AsOfSent = wire.Baseline.AsOf

		madeAt, err := time.Parse(time.RFC3339, c.madeAt)
		if err != nil {
			r.NewState, r.Reason = predStateRejected, "stored made_at is unreadable: "+err.Error()
			out = append(out, r)
			continue
		}
		set, claims, errs := classifyPredictions(predInput{
			Raw: json.RawMessage(c.payload), Rtype: c.rtype, Symbol: c.symbol,
			MadeAt: madeAt, BodySHA: c.bodySHA, BenchCode: c.benchCode,
		})
		if set == nil || len(errs) > 0 {
			r.NewState = predStateRejected
			if len(errs) > 0 {
				r.Reason = errs[0].Path + ": " + errs[0].Detail
			}
			out = append(out, r)
			continue
		}
		r.AsOfRead, r.NewState = set.EmittedBaseAsOf, set.State
		if day, err := time.ParseInLocation("2006-01-02", c.madeOn, chinaZone); err == nil {
			mature, err := s.cohortHasMatureCell(c.rtype, day, now)
			if err != nil {
				return out, fmt.Errorf("set %d: maturity check: %w", c.id, err)
			}
			r.MatureCohort = mature
		}
		if r.MatureCohort && !includeMature {
			r.Reason = "cohort already has a mature cell; pass --include-mature to replay it"
		}
		if apply && (!r.MatureCohort || includeMature) {
			ok, err := s.applyPredReplay(c.id, set, claims)
			if err != nil {
				return out, fmt.Errorf("set %d: %w", c.id, err)
			}
			r.Applied = ok
			if ok {
				detail, _ := json.Marshal(map[string]any{
					"kind": "baseline_as_of", "symbol": c.symbol, "made_on": c.madeOn,
					"as_of_sent": r.AsOfSent, "as_of_read": r.AsOfRead, "state": set.State,
				})
				s.WriteAudit(AuditEntry{Actor: "system", Action: AuditForecastReplay,
					TargetType: "prediction_set", TargetID: fmt.Sprint(c.id), Detail: string(detail)})
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// onlyAsOfErrors reports whether a refused set's recorded errors are all on baseline.as_of.
func onlyAsOfErrors(raw string) bool {
	var errs []predError
	if json.Unmarshal([]byte(raw), &errs) != nil || len(errs) == 0 {
		return false
	}
	for _, e := range errs {
		if e.Path != "baseline.as_of" {
			return false
		}
	}
	return true
}

// applyPredReplay turns one refused row into the set the classifier now produces, with its claims
// and pending marks, in one transaction. It reports false when the row is no longer refused (another
// replay got there first), so running the command twice changes nothing the second time.
func (s *Store) applyPredReplay(setID int64, set *predSetRow, claims []predClaimRow) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op once committed

	res, err := tx.Exec(s.bind(`UPDATE prediction_sets SET
			state=?, errors='',
			emitter_app=?, emitter_version=?, calculator=?, schema_name=?,
			policy_version=?, probability_method=?, probability_transform=?, scenario_basis=?,
			decision_status=?, decision_quality=?, information_cutoff=?,
			horizon_end=?, horizon_std=?,
			emitted_base_fen=?, emitted_base_as_of=?, emitted_base_source=?
		WHERE id=? AND state=? AND report_id IS NOT NULL`),
		set.State,
		set.EmitterApp, set.EmitterVersion, set.Calculator, set.SchemaName,
		set.PolicyVersion, set.ProbabilityMethod, set.ProbabilityTransform, set.ScenarioBasis,
		set.DecisionStatus, set.DecisionQuality, set.InformationCutoff,
		set.HorizonEnd, set.HorizonStd,
		nullableFen(set.EmittedBaseFen), set.EmittedBaseAsOf, set.EmittedBaseSrc,
		setID, predStateRejected)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, nil
	}
	if err := s.insertClaimsAndMarksTx(tx, setID, set, claims); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// insertClaimsAndMarksTx writes a set's claims and, for an accepted set, its pending marks. Shared by
// the ingest write path and the replay so the two can never disagree on what a stored set carries.
func (s *Store) insertClaimsAndMarksTx(tx *sql.Tx, setID int64, set *predSetRow, claims []predClaimRow) error {
	for _, c := range claims {
		if _, err := tx.Exec(s.bind(`INSERT INTO prediction_claims(
				set_id, claim_key, kind, stance, label, price_fen, prob_bp, weight_bp)
			VALUES(?,?,?,?,?,?,?,?)`),
			setID, c.ClaimKey, c.Kind, c.Stance, c.Label,
			nullableFen(c.PriceFen), nullableInt32(c.ProbBp), nullableInt32(c.WeightBp)); err != nil {
			return err
		}
	}
	// Marks are created with the set, one per checkpoint, pending. A set with nothing resolved is
	// then visible as "waiting" rather than absent from every query that joins marks.
	if set.State == predStateAccepted {
		for _, cp := range predMarkCheckpoints(set.HorizonStd == 1) {
			if _, err := tx.Exec(s.bind(
				`INSERT INTO prediction_marks(set_id, checkpoint, status, bench_code) VALUES(?,?,?,?)`),
				setID, cp, markPending, set.BenchCode); err != nil {
				return err
			}
		}
	}
	return nil
}
