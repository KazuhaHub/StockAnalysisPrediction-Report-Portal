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
//
// No code path writes correction rows any more. They were appended once, on 2026-12-21, for six sets
// the classifier had refused over a free-text baseline.as_of; the decision workflow now reads the quote
// and its time in code, so the cause is gone and the one-off backfill with it. What stays is what the
// stored rows need: the column, the index, and the readers that count them.

import (
	"database/sql"
	"fmt"
	"strings"
)

const predCorrectsColumn = "corrects_set_id"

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
