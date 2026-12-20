package app

// Loading what the group statistics need, in one pass per table.
//
// The read route's QueryPredictionSets caps its LIMIT at 200 and joins the report body, neither of
// which suits a computation over up to 36 months of sets. This loader is separate for that reason,
// and it selects only the columns the statistics read: no payload, no body, no errors.

import (
	"database/sql"
	"time"
)

// groupSet is one ledger row with the claims and marks the statistics read flattened out, so the
// metric code never has to search a claim slice per member.
type groupSet struct {
	ID         int64
	ReportID   *int64
	Symbol     string
	ReportDate string
	State      string
	// Corrected marks a refused set a later correction row stands in for (forecast_correction.go). It
	// is counted as corrected, outside the report total, so one ingest is never counted twice.
	Corrected bool

	MadeAt string
	MadeOn string
	Cohort string
	// BenchCode is the index the set was FROZEN with at ingest. A set whose code differs from its
	// cohort's benchmark is off-benchmark: it is counted and kept out of the cell.
	BenchCode string

	DecisionQuality      string
	BaseCheck            string
	PolicyVersion        string
	ProbabilityMethod    string
	ProbabilityTransform string

	HorizonStd bool
	S0Fen      *int64
	S0Date     string

	Marks map[string]PredictionMark

	// Flattened claims.
	Stance      string
	TerminalFen *int64
	PProfitBp   *int32
	EntryFen    *int64
	BearFen     *int64
	BaseFen     *int64
	BullFen     *int64
}

// loadForecastGroupSets reads every set of one covered type in a made_on range, oldest first within
// each symbol so "the earliest accepted set" is a slice scan rather than a sort.
func (s *Store) loadForecastGroupSets(rtype, from, to string, pop forecastPopulation) ([]*groupSet, error) {
	where, ous := forecastPopulationFilter(pop)
	args := append([]any{rtype, from, to}, ous...)
	if pop.OUs != nil && len(pop.OUs) == 0 {
		return []*groupSet{}, nil
	}
	rows, err := s.query(`SELECT ps.id, ps.report_id, ps.symbol, ps.report_date, ps.state,
			ps.made_at, ps.made_on, ps.cohort, ps.bench_code,
			ps.decision_quality, ps.base_check, ps.horizon_std, ps.s0_fen, ps.s0_date,
			ps.policy_version, ps.probability_method, ps.probability_transform, ps.corrects_set_id
		FROM prediction_sets ps
		WHERE ps.rtype = ? AND ps.made_on >= ? AND ps.made_on <= ?`+where+`
		ORDER BY ps.symbol, ps.made_at, ps.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*groupSet
	var ids []int64
	corrected := map[int64]bool{}
	for rows.Next() {
		var (
			gs         groupSet
			reportID   sql.NullInt64
			horizonStd int
			s0         sql.NullInt64
			corrects   sql.NullInt64
		)
		if err := rows.Scan(&gs.ID, &reportID, &gs.Symbol, &gs.ReportDate, &gs.State, &gs.MadeAt, &gs.MadeOn,
			&gs.Cohort, &gs.BenchCode,
			&gs.DecisionQuality, &gs.BaseCheck, &horizonStd, &s0, &gs.S0Date,
			&gs.PolicyVersion, &gs.ProbabilityMethod, &gs.ProbabilityTransform, &corrects); err != nil {
			return nil, err
		}
		if reportID.Valid {
			v := reportID.Int64
			gs.ReportID = &v
		}
		gs.HorizonStd = horizonStd == 1
		if s0.Valid {
			v := s0.Int64
			gs.S0Fen = &v
		}
		gs.Marks = map[string]PredictionMark{}
		out = append(out, &gs)
		ids = append(ids, gs.ID)
		if corrects.Valid {
			corrected[corrects.Int64] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A correction copies its refused row's type, made_on and attribution, so the two always load
	// together and the mark can be set here rather than by a second query.
	for _, gs := range out {
		gs.Corrected = corrected[gs.ID]
	}
	if len(ids) == 0 {
		return out, nil
	}

	claims, err := s.predictionClaimsFor(ids)
	if err != nil {
		return nil, err
	}
	marks, err := s.predictionMarksFor(ids)
	if err != nil {
		return nil, err
	}
	for _, gs := range out {
		for _, c := range claims[gs.ID] {
			switch c.Kind {
			case kindStance:
				gs.Stance = c.Stance
			case kindTerminal:
				gs.TerminalFen = c.PriceFen
				gs.PProfitBp = c.ProbBp
			case kindEntry:
				gs.EntryFen = c.PriceFen
			case kindScenario:
				switch c.Label {
				case "bear":
					gs.BearFen = c.PriceFen
				case "base":
					gs.BaseFen = c.PriceFen
				case "bull":
					gs.BullFen = c.PriceFen
				}
			}
		}
		for _, m := range marks[gs.ID] {
			gs.Marks[m.Checkpoint] = m
		}
	}
	return out, nil
}

func forecastPopulationFilter(pop forecastPopulation) (string, []any) {
	if pop.OUs == nil {
		return "", nil
	}
	if len(pop.OUs) == 0 {
		return " AND 1=0", nil
	}
	args := make([]any, len(pop.OUs))
	for i, id := range pop.OUs {
		args[i] = id
	}
	return " AND ps.attributed_ou IN (" + placeholders(len(pop.OUs)) + ")", args
}

// countForecastUnrecorded counts covered reports created since the ledger start that have no set row.
// It is the one number that catches store_failed: a covered ingest is supposed to leave a row in
// every outcome, so a report with none means the ledger never heard about it.
//
// `since` is the ledger start (P2). ok=false while it is unset: the page then says "set the ledger
// start" rather than showing a number, because without the floor the count would include every
// pre-ledger report and read as a mass failure (the B1 defect).
func (s *Store) countForecastUnrecorded(rtype string) (n int, since string, ok bool, err error) {
	from, has := s.ForecastPopulationFrom()
	if !has {
		return 0, "", false, nil
	}
	floor, hasFloor := s.forecastUnrecordedFloor()
	if !hasFloor {
		// The floor was never captured (a boundary set before P2, or a restore that could not read
		// it). Show nothing rather than re-deriving on a read path; boot/restore persists it.
		return 0, "", false, nil
	}
	err = s.queryRow(`SELECT COUNT(*) FROM reports r
		WHERE r.rtype = ?
		  AND r.id > ?
		  AND r.version <> ?
		  AND NOT EXISTS (SELECT 1 FROM prediction_sets ps WHERE ps.report_id = r.id)`,
		rtype, floor, manualVersionName).Scan(&n)
	return n, from.UTC().Format(time.RFC3339), true, err
}

// countPredictionsStoreFailed counts store-failed ingest audit rows at or after an instant.
func (s *Store) countPredictionsStoreFailed(since time.Time) (int, error) {
	var n int
	err := s.queryRow(`SELECT COUNT(*) FROM audit_log WHERE action=? AND at >= ?`,
		AuditPredictionsStoreFailed, since.UTC().Format(time.RFC3339)).Scan(&n)
	return n, err
}

// forecastEarliestMadeOn is where monthly mode starts: the first month the ledger has anything for.
// It returns "" when the ledger is empty.
func (s *Store) forecastEarliestMadeOn(rtype string) (string, error) {
	return s.forecastEarliestMadeOnForPopulation(rtype, forecastPopulation{Key: "all"})
}

// forecastEarliestMadeOnForPopulation is the first day a population holds a set on. An own population
// does not count sets inside a month retention has emptied: a set written after the purge is filtered
// from every read, and letting it start the calendar would leave an empty leading month that a reader
// who is not told about the purge could only explain by it. The months the population is told about
// are added back by the caller. The all population is unchanged, because every purged month is
// already added back for it.
func (s *Store) forecastEarliestMadeOnForPopulation(rtype string, pop forecastPopulation) (string, error) {
	filter, args := forecastPopulationFilter(pop)
	if pop.OUs != nil && len(pop.OUs) == 0 {
		return "", nil
	}
	if pop.OUs != nil {
		filter += ` AND NOT EXISTS (SELECT 1 FROM prediction_purges pp WHERE pp.rtype = ps.rtype AND pp.cohort = ps.cohort)`
	}
	var v sql.NullString
	if err := s.queryRow(`SELECT MIN(ps.made_on) FROM prediction_sets ps WHERE ps.rtype = ?`+filter, append([]any{rtype}, args...)...).Scan(&v); err != nil {
		return "", err
	}
	return v.String, nil
}

// reportKindName is the pair the member drawer needs to build a stock link. kind is the report's
// TOP-LEVEL kind (e.g. 投资决策), not the subtype: apiStock matches it against repKind and silently
// falls back to the first kind on a miss, so passing the rtype would open the wrong tab.
type reportKindName struct {
	Kind string
	Name string
}

func (s *Store) reportKindsFor(ids []int64, sc *ownerScope) (map[int64]reportKindName, error) {
	uniq := make([]int64, 0, len(ids))
	seen := map[int64]bool{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	out := make(map[int64]reportKindName, len(uniq))
	if len(uniq) == 0 {
		return out, nil
	}
	query := `SELECT r.id, COALESCE(r.kind,''), COALESCE(r.rtype,''), COALESCE(r.name,'') FROM reports r WHERE r.id IN (` + placeholders(len(uniq)) + `)`
	args := int64Args(uniq)
	if where, more := sc.where("r."); where != "" {
		query += " AND " + where
		args = append(args, more...)
	}
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var v reportKindName
		var rtype string
		if err := rows.Scan(&id, &v.Kind, &rtype, &v.Name); err != nil {
			return nil, err
		}
		v.Kind = repKind(Rep{Kind: v.Kind, RType: rtype})
		out[id] = v
	}
	return out, rows.Err()
}
