package app

// Correcting prediction sets that were refused only over baseline.as_of.
//
// Until the classifier learned to read an annotated quote time ("2026-12-18（周五收盘，15:00 CST）")
// and to drop a value it cannot read, any such value refused the whole set. The payload of every
// refused set is stored verbatim with its receipt instant, so the set the classifier would accept
// today can be rebuilt exactly as it would have been at receipt: same payload, same made_at, same
// frozen benchmark. That is what this does, and nothing wider:
//
//   - Only sets whose every recorded error is on baseline.as_of. A set refused for anything else
//     stays refused; correcting it would mean re-judging a producer bug this change did not fix.
//   - Only sets whose payload was stored whole. A truncated payload is not the one that was sent.
//   - The refused row is never changed. A correction row is appended next to it (forecast_correction.go),
//     and statistics count the refused row as corrected, so the ingest is counted once.
//   - A cohort with a mature cell is never corrected: a mature cell never changes once published.
//   - The dry run lists, per set, the member it would displace: the correction keeps the original,
//     earlier receipt, so it becomes the symbol's member and a later run of that month a duplicate.
//   - Dry run by default. --apply writes, one transaction per set with its audit row.

import (
	"database/sql"
	"encoding/json"
	"errors"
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
	// MatureCohort is true when the set's month already has a mature (published, final) cell. A mature
	// cell never changes once published, so such a set is never corrected.
	MatureCohort bool `json:"mature_cohort"`
	// Displaces names the accepted set that is its symbol's member for the month today. The correction
	// carries the original, earlier receipt, so it becomes the member and that set a duplicate.
	Displaces    int64  `json:"displaces,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Applied      bool   `json:"applied"`
	CorrectionID int64  `json:"correction_id,omitempty"`
}

// ReplayAsOfRejections opens the configured store and replays (or, without apply, previews) every
// set refused only over baseline.as_of.
func ReplayAsOfRejections(cfgPath string, apply bool) ([]predReplayRow, error) {
	c, err := config.EnsureConfig(cfgPath)
	if err != nil {
		return nil, err
	}
	st, err := OpenStore(c.DBDriver, c.DBSource())
	if err != nil {
		return nil, err
	}
	defer st.Close()
	return st.replayAsOfRejections(apply, time.Now())
}

func (s *Store) replayAsOfRejections(apply bool, now time.Time) ([]predReplayRow, error) {
	type cand struct {
		id                    int64
		symbol, rtype, madeAt string
		madeOn, payload, errs string
		cohort                string
		bodySHA, benchCode    string
	}
	rows, err := s.db.Query(s.bind(`SELECT id, symbol, rtype, made_at, made_on, payload, errors,
			body_sha256, bench_code, cohort
		FROM prediction_sets
		WHERE state=? AND payload_truncated=0 AND report_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM prediction_sets c WHERE c.corrects_set_id = prediction_sets.id)
		ORDER BY id`), predStateRejected)
	if err != nil {
		return nil, err
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.symbol, &c.rtype, &c.madeAt, &c.madeOn, &c.payload, &c.errs,
			&c.bodySHA, &c.benchCode, &c.cohort); err != nil {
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
		if r.MatureCohort {
			r.Reason = "cohort already has a mature cell, which never changes once published"
		}
		// The symbol's earliest accepted set this month, if it is later than the refused one, is the
		// member the correction would displace. Listed so the dry run shows every set that changes.
		var first sql.NullInt64
		var firstAt sql.NullString
		if err := s.queryRow(`SELECT id, made_at FROM prediction_sets
			WHERE rtype=? AND symbol=? AND cohort=? AND state=? ORDER BY made_at, id LIMIT 1`,
			c.rtype, c.symbol, c.cohort, predStateAccepted).Scan(&first, &firstAt); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, fmt.Errorf("set %d: member check: %w", c.id, err)
		}
		if first.Valid && firstAt.String > c.madeAt {
			r.Displaces = first.Int64
		}
		if apply && !r.MatureCohort {
			detail, _ := json.Marshal(map[string]any{
				"kind": "baseline_as_of", "symbol": c.symbol, "made_on": c.madeOn,
				"as_of_sent": r.AsOfSent, "as_of_read": r.AsOfRead, "state": set.State,
				"displaces": r.Displaces,
			})
			corr, ok, err := s.InsertPredictionCorrection(c.id, set, claims, &AuditEntry{Actor: "system",
				Action: AuditForecastReplay, TargetType: "prediction_set", TargetID: fmt.Sprint(c.id), Detail: string(detail)})
			if err != nil {
				return out, fmt.Errorf("set %d: %w", c.id, err)
			}
			r.Applied, r.CorrectionID = ok, corr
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
