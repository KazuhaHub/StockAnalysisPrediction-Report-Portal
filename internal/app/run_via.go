package app

import "fmt"

// How a run was started, stored on batch_jobs.via. A closed set: the UI translates each value, so a
// new entry point adds its value here and its label in every locale.
const (
	RunViaWeb      = "web"      // the browser's run dialog, batch console or chat (cookie session)
	RunViaAPI      = "api"      // a /api/v1 Bearer token (no submit route exists yet)
	RunViaMCP      = "mcp"      // the MCP connector's start_run
	RunViaSchedule = "schedule" // a saved schedule, fired by its cadence or by "run now"
	RunViaApp      = "app"      // an installed app through the bridge (no submit capability exists yet)
)

// runVias lists the closed set in display order.
var runVias = []string{RunViaWeb, RunViaAPI, RunViaMCP, RunViaSchedule, RunViaApp}

// jobViaColumn is batch_jobs.via. NULL means the job predates the column.
const jobViaColumn = "via"

// jobVia maps a submission's origin to the value stored on the job. runOrigin.Via keeps its audit
// meaning ("" is the browser, which names no credential); the job always names its origin.
func (o runOrigin) jobVia() string {
	if o.Via == "" {
		return RunViaWeb
	}
	return o.Via
}

// migration0033 adds batch_jobs.via, nullable and with no back-fill: an existing job's origin is not
// known, and NULL says exactly that, so applying the step changes no reader's view and an older dump
// restores as is. The statement is guarded, so a re-run after a crash between the DDL and the ledger
// row is a no-op.
func migration0033() migration {
	m := migration{
		id:      "0033",
		restore: restoreRule{olderDumpOK: true},
		verify:  verifyJobViaColumn,
	}
	m.columns = append(m.columns, colRef{"batch_jobs", jobViaColumn})
	m.up = func(e migExec) error {
		if e.columnExists("batch_jobs", jobViaColumn) {
			return nil
		}
		if _, err := e.exec(`ALTER TABLE batch_jobs ADD COLUMN ` + jobViaColumn + ` TEXT`); err != nil {
			return fmt.Errorf("add batch_jobs.%s: %w", jobViaColumn, err)
		}
		return nil
	}
	return m
}

// verifyJobViaColumn checks what the declared name cannot say: that the column is TEXT and nullable.
// A NOT NULL column would refuse every job written by a path that names no origin.
func verifyJobViaColumn(e migExec) error {
	query := `SELECT UPPER(type),"notnull" FROM pragma_table_info('batch_jobs') WHERE name=?`
	if e.s.driver == "postgres" {
		query = `SELECT UPPER(data_type),CASE WHEN is_nullable='NO' THEN 1 ELSE 0 END FROM information_schema.columns
			WHERE table_schema='public' AND table_name='batch_jobs' AND column_name=?`
	}
	var typ string
	var required int
	if err := e.queryRow(query, jobViaColumn).Scan(&typ, &required); err != nil {
		return fmt.Errorf("batch_jobs.%s is missing: %w", jobViaColumn, err)
	}
	if typ != "TEXT" {
		return fmt.Errorf("batch_jobs.%s is %s, want TEXT", jobViaColumn, typ)
	}
	if required != 0 {
		return fmt.Errorf("batch_jobs.%s must be nullable: NULL means the origin is not known", jobViaColumn)
	}
	return nil
}
