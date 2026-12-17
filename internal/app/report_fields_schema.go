package app

import "fmt"

// reportFieldsColumn holds a report's structured field values as a JSON object keyed by field key
// (ADR 0052 section 2). NULL means the report carries none.
const reportFieldsColumn = "fields"

// migration0032 adds reports.fields, nullable and with no back-fill: NULL is what every existing
// report means ("no fields"), so applying the step changes no reader's view and an older dump
// restores as is. The statement is guarded, so a re-run after a crash between the DDL and the
// ledger row is a no-op.
func migration0032() migration {
	m := migration{
		id:      "0032",
		restore: restoreRule{olderDumpOK: true},
		verify:  verifyReportFieldsColumn,
	}
	m.columns = append(m.columns, colRef{"reports", reportFieldsColumn})
	m.up = func(e migExec) error {
		if e.columnExists("reports", reportFieldsColumn) {
			return nil
		}
		if _, err := e.exec(`ALTER TABLE reports ADD COLUMN ` + reportFieldsColumn + ` TEXT`); err != nil {
			return fmt.Errorf("add reports.%s: %w", reportFieldsColumn, err)
		}
		return nil
	}
	return m
}

// verifyReportFieldsColumn checks what the declared name cannot say: that the column is TEXT and
// nullable. A NOT NULL column would refuse every hand-written report, which never sets it.
func verifyReportFieldsColumn(e migExec) error {
	query := `SELECT UPPER(type),"notnull" FROM pragma_table_info('reports') WHERE name=?`
	if e.s.driver == "postgres" {
		query = `SELECT UPPER(data_type),CASE WHEN is_nullable='NO' THEN 1 ELSE 0 END FROM information_schema.columns
			WHERE table_schema='public' AND table_name='reports' AND column_name=?`
	}
	var typ string
	var required int
	if err := e.queryRow(query, reportFieldsColumn).Scan(&typ, &required); err != nil {
		return fmt.Errorf("reports.%s is missing: %w", reportFieldsColumn, err)
	}
	if typ != "TEXT" {
		return fmt.Errorf("reports.%s is %s, want TEXT", reportFieldsColumn, typ)
	}
	if required != 0 {
		return fmt.Errorf("reports.%s must be nullable: NULL means no fields", reportFieldsColumn)
	}
	return nil
}
