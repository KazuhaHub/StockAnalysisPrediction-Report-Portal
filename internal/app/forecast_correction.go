package app

// Correction rows in the prediction ledger.
//
// The ledger is append-only (ADR 0029 §2): a stored set is never rewritten, its state least of all.
// When a set was refused for a reason later shown to be the portal's own fault (a classifier too strict
// about a field it only keeps for diagnosis), the fix is a second row, not an edit of the first:
//
//   - The correction row copies the refused row's identity verbatim (report, symbol, type, version,
//     title, receipt instant, cohort, payload and its hash, body hash, frozen benchmark, attribution)
//     and carries what the classifier makes of that payload today. Its made_at is the original
//     receipt, so it takes exactly the place in the record the set would have taken at the time.
//   - corrects_set_id names the refused row. A row is corrected at most once: the idempotency index
//     is (report_id, payload_sha256, COALESCE(corrects_set_id, 0)), so a retried ingest still maps to
//     one row and a second correction of the same row is refused by the database itself.
//   - Statistics count the refused row as "corrected", outside the report total, so one ingest is
//     counted once. The refused row stays visible with its original errors.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const predCorrectsColumn = "corrects_set_id"

// predSetCopyCols are the columns a correction row copies verbatim from the row it corrects: everything
// that says which ingest this was, and nothing the classifier derives.
const predSetCopyCols = `report_id, symbol, rtype, version, title, report_date, made_at, made_on, cohort, zone,
	payload, payload_truncated, payload_sha256, body_sha256, bench_code, attributed_ou`

// migration0035 adds prediction_sets.corrects_set_id and widens the idempotency key to include it.
//
// The column is nullable with no default and nothing is back-filled, so a dump from before this step
// loads as it is. The index keeps its name, which migration 0005 declares: a database recorded at 0005
// still has an index of that name, and verifyCorrectionShape is what tells the two shapes apart.
func migration0035() migration {
	return migration{
		id:      "0035",
		columns: []colRef{{table: "prediction_sets", name: predCorrectsColumn}},
		restore: restoreRule{olderDumpOK: true},
		verify:  verifyCorrectionShape,
		up: func(e migExec) error {
			if !e.columnExists("prediction_sets", predCorrectsColumn) {
				if _, err := e.exec(`ALTER TABLE prediction_sets ADD COLUMN ` + predCorrectsColumn + ` BIGINT`); err != nil {
					return fmt.Errorf("add prediction_sets.%s: %w", predCorrectsColumn, err)
				}
			}
			// Replaced in the step's own transaction, so no committed state lacks the key. NULL
			// report_ids (purged sets) stay distinct exactly as before.
			if _, err := e.exec(`DROP INDEX IF EXISTS idx_pred_sets_idem`); err != nil {
				return fmt.Errorf("drop idx_pred_sets_idem: %w", err)
			}
			if _, err := e.exec(`CREATE UNIQUE INDEX idx_pred_sets_idem
				ON prediction_sets(report_id, payload_sha256, COALESCE(` + predCorrectsColumn + `, 0))`); err != nil {
				return fmt.Errorf("create idx_pred_sets_idem: %w", err)
			}
			return nil
		},
	}
}

// verifyCorrectionShape checks what the declared names cannot: the column is a nullable integer, and the
// idempotency index is the one that includes it. An index of the right name and the old shape would
// refuse every correction while looking migrated.
func verifyCorrectionShape(e migExec) error {
	typQuery := `SELECT UPPER(type),"notnull" FROM pragma_table_info('prediction_sets') WHERE name=?`
	idxQuery := `SELECT sql FROM sqlite_master WHERE type='index' AND name='idx_pred_sets_idem'`
	if e.s.driver == "postgres" {
		typQuery = `SELECT UPPER(data_type),CASE WHEN is_nullable='NO' THEN 1 ELSE 0 END FROM information_schema.columns
			WHERE table_schema='public' AND table_name='prediction_sets' AND column_name=?`
		idxQuery = `SELECT indexdef FROM pg_indexes WHERE schemaname='public' AND indexname='idx_pred_sets_idem'`
	}
	var typ string
	var required int
	if err := e.queryRow(typQuery, predCorrectsColumn).Scan(&typ, &required); err != nil {
		return fmt.Errorf("prediction_sets.%s is missing: %w", predCorrectsColumn, err)
	}
	if typ != "BIGINT" {
		return fmt.Errorf("prediction_sets.%s is %s, want BIGINT", predCorrectsColumn, typ)
	}
	if required != 0 {
		return fmt.Errorf("prediction_sets.%s must be nullable: NULL means an ordinary ingest", predCorrectsColumn)
	}
	var def sql.NullString
	if err := e.queryRow(idxQuery).Scan(&def); err != nil {
		return fmt.Errorf("idx_pred_sets_idem is missing: %w", err)
	}
	d := strings.ToLower(def.String)
	if !strings.Contains(d, "unique") || !strings.Contains(d, predCorrectsColumn) {
		return fmt.Errorf("idx_pred_sets_idem does not include %s: %s", predCorrectsColumn, def.String)
	}
	return nil
}

var errNotCorrectable = errors.New("only a refused set of a live report can be corrected")

// InsertPredictionCorrection appends the correction row for a refused set: the refused row's identity,
// with the state, derived columns, claims and pending marks of `set` (what the classifier now makes of
// the same payload). It reports false with the existing correction's id when the row was already
// corrected, so running a backfill twice writes nothing the second time. The refused row is not
// touched. When audit is non-nil its row is written in the same transaction, with correction_set_id
// added to its detail, so a correction can never exist without its audit row.
func (s *Store) InsertPredictionCorrection(origID int64, set *predSetRow, claims []predClaimRow, audit *AuditEntry) (int64, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op once committed

	var existing int64
	switch err := tx.QueryRow(s.bind(`SELECT id FROM prediction_sets WHERE `+predCorrectsColumn+`=?`), origID).Scan(&existing); {
	case err == nil:
		return existing, false, nil
	case !errors.Is(err, sql.ErrNoRows):
		return 0, false, err
	}
	var state string
	var reportID sql.NullInt64
	switch err := tx.QueryRow(s.bind(`SELECT state, report_id FROM prediction_sets WHERE id=?`), origID).Scan(&state, &reportID); {
	case errors.Is(err, sql.ErrNoRows):
		return 0, false, fmt.Errorf("set %d: %w", origID, errNotCorrectable)
	case err != nil:
		return 0, false, err
	}
	if state != predStateRejected || !reportID.Valid {
		return 0, false, fmt.Errorf("set %d is %s: %w", origID, state, errNotCorrectable)
	}

	id, err := s.insertIDTx(tx, s.bind(`INSERT INTO prediction_sets(`+predSetCopyCols+`,
			state, errors,
			emitter_app, emitter_version, calculator, schema_name,
			policy_version, probability_method, probability_transform, scenario_basis,
			decision_status, decision_quality, information_cutoff,
			horizon_end, horizon_std,
			emitted_base_fen, emitted_base_as_of, emitted_base_source, `+predCorrectsColumn+`)
		SELECT `+predSetCopyCols+`,
			?, ?,
			?, ?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?,
			?, ?,
			?, ?, ?, id
		FROM prediction_sets WHERE id=?`),
		set.State, set.Errors,
		set.EmitterApp, set.EmitterVersion, set.Calculator, set.SchemaName,
		set.PolicyVersion, set.ProbabilityMethod, set.ProbabilityTransform, set.ScenarioBasis,
		set.DecisionStatus, set.DecisionQuality, set.InformationCutoff,
		set.HorizonEnd, set.HorizonStd,
		nullableFen(set.EmittedBaseFen), set.EmittedBaseAsOf, set.EmittedBaseSrc,
		origID)
	if err != nil {
		return 0, false, err
	}
	if err := s.insertClaimsAndMarksTx(tx, id, set, claims); err != nil {
		return 0, false, err
	}
	if audit != nil {
		detail := map[string]any{}
		_ = json.Unmarshal([]byte(audit.Detail), &detail)
		detail["correction_set_id"] = id
		raw, _ := json.Marshal(detail)
		if _, err := tx.Exec(s.bind(`INSERT INTO audit_log(at,actor,actor_ou,action,target_type,target_id,detail,ip)
			VALUES(?,?,?,?,?,?,?,?)`), time.Now().UTC().Format(time.RFC3339), audit.Actor, audit.ActorOU,
			audit.Action, audit.TargetType, audit.TargetID, string(raw), audit.IP); err != nil {
			return 0, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return id, true, nil
}
