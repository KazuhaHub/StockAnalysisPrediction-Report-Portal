package app

import (
	"fmt"
	"strings"
)

const readQuotaColumn = "read_daily_quota"

// reportReadsColumns is the declared shape of report_reads_daily (ADR 0056), all of it the primary key.
var reportReadsColumns = []struct{ name, typ string }{
	{"username", "TEXT"}, {"day", "TEXT"}, {"report_id", "BIGINT"},
}

// migration0036 adds the daily read quota (ADR 0056): the nullable OU column user_groups.read_daily_quota
// (NULL inherits, 0 is unlimited, N > 0 a limit) and the side table that counts distinct reports per
// account and panel-timezone day. Nothing is back-filled: the Default OU is normalised to 300 at boot and
// on restore (ensureDefaultReadQuota), so an older dump restores as is. Both statements are guarded, so a
// re-run after a crash between the DDL and the ledger row is a no-op.
func migration0036() migration {
	cols := []colRef{{"user_groups", readQuotaColumn}}
	for _, c := range reportReadsColumns {
		cols = append(cols, colRef{"report_reads_daily", c.name})
	}
	return migration{
		id:      "0036",
		columns: cols,
		tables:  []string{"report_reads_daily"},
		restore: restoreRule{olderDumpOK: true},
		verify:  verifyReadQuotaShape,
		up: func(e migExec) error {
			if !e.columnExists("user_groups", readQuotaColumn) {
				if _, err := e.exec(`ALTER TABLE user_groups ADD COLUMN ` + readQuotaColumn + ` INTEGER`); err != nil {
					return fmt.Errorf("add user_groups.%s: %w", readQuotaColumn, err)
				}
			}
			_, err := e.exec(`CREATE TABLE IF NOT EXISTS report_reads_daily(
				username TEXT NOT NULL, day TEXT NOT NULL, report_id BIGINT NOT NULL,
				PRIMARY KEY(username, day, report_id))`)
			return err
		},
	}
}

// verifyReadQuotaShape checks the types, nullability and identity key the declared names cannot say.
// Without the key, ON CONFLICT DO NOTHING would count one report many times.
func verifyReadQuotaShape(e migExec) error {
	query := `SELECT UPPER(type),"notnull" FROM pragma_table_info('user_groups') WHERE name=?`
	if e.s.driver == "postgres" {
		query = `SELECT UPPER(data_type),CASE WHEN is_nullable='NO' THEN 1 ELSE 0 END FROM information_schema.columns
			WHERE table_schema='public' AND table_name='user_groups' AND column_name=?`
	}
	var typ string
	var required int
	if err := e.queryRow(query, readQuotaColumn).Scan(&typ, &required); err != nil {
		return fmt.Errorf("user_groups.%s is missing: %w", readQuotaColumn, err)
	}
	if typ != "INTEGER" || required != 0 {
		return fmt.Errorf("user_groups.%s must be a nullable INTEGER: NULL inherits", readQuotaColumn)
	}

	query = `SELECT name,UPPER(type),pk FROM pragma_table_info('report_reads_daily')`
	if e.s.driver == "postgres" {
		query = `SELECT c.column_name,UPPER(c.data_type),
			COALESCE((SELECT k.ordinal_position FROM information_schema.table_constraints t
			JOIN information_schema.key_column_usage k ON k.constraint_name=t.constraint_name
			AND k.table_schema=t.table_schema AND k.table_name=t.table_name
			WHERE t.table_schema='public' AND t.table_name=c.table_name
			AND t.constraint_type='PRIMARY KEY' AND k.column_name=c.column_name),0)
			FROM information_schema.columns c WHERE c.table_schema='public' AND c.table_name='report_reads_daily'`
	}
	rows, err := e.query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	want := map[string]string{}
	for _, c := range reportReadsColumns {
		want[c.name] = c.typ
	}
	var missingKey []string
	for rows.Next() {
		var name, typ string
		var key int
		if err := rows.Scan(&name, &typ, &key); err != nil {
			return err
		}
		expected, declared := want[name]
		if !declared {
			if key != 0 {
				return fmt.Errorf("report_reads_daily has an incompatible identity key (column %s)", name)
			}
			continue
		}
		if typ != expected {
			return fmt.Errorf("report_reads_daily.%s is %s, want %s", name, typ, expected)
		}
		if key == 0 {
			missingKey = append(missingKey, name)
		}
		delete(want, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for name := range want {
		return fmt.Errorf("report_reads_daily.%s is missing", name)
	}
	if len(missingKey) > 0 {
		return fmt.Errorf("report_reads_daily identity key lacks %s", strings.Join(missingKey, ","))
	}
	return nil
}
