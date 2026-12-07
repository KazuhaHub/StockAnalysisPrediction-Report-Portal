package app

import "fmt"

// Step 0029 (ADR 0050, phase 3): OAuth 2.1 for the MCP endpoint. Two tables, approved by the owner with the
// rest of the ADR 0050 data model on 2026-12-06:
//
//	oauth_clients(id, name, redirect_uris, created_at, last_used_at)
//	oauth_refresh_tokens(id, token_hash, account_token_id, expires_at, rotated_at)
//
// An OAuth access token is a row of account_tokens (kind 'oauth', client_id set); a refresh token points at
// that row through account_token_id, which is also how a whole chain is found and ended.

// oauthShapeColumn is one declared column. typ "ref" is the type of account_tokens.id, which differs by
// driver; every other type is the same on both.
type oauthShapeColumn struct {
	name, typ string
	required  bool
}

var oauthClientColumns = []oauthShapeColumn{
	{"name", "TEXT", true}, {"redirect_uris", "TEXT", true}, {"created_at", "TEXT", true}, {"last_used_at", "TEXT", false},
}

var oauthRefreshColumns = []oauthShapeColumn{
	{"token_hash", "TEXT", true}, {"account_token_id", "ref", true}, {"expires_at", "TEXT", true}, {"rotated_at", "TEXT", false},
}

func oauthColumnType(driver, typ string) string {
	if typ != "ref" {
		return typ
	}
	if driver == "postgres" {
		return "BIGINT"
	}
	return "INTEGER"
}

// migration0029 adds the two OAuth tables with their indexes. Nothing is back-filled and no existing table
// changes, so applying the step changes nobody's access and an older dump restores as is. Every statement
// is guarded, so a re-run after a crash between the DDL and the ledger row is a no-op.
func migration0029() migration {
	m := migration{
		id:      "0029",
		tables:  []string{"oauth_clients", "oauth_refresh_tokens"},
		indices: []string{"idx_oauth_refresh_hash", "idx_oauth_refresh_token"},
		restore: restoreRule{olderDumpOK: true},
		verify:  verifyOAuthShape,
	}
	m.columns = append(m.columns, colRef{"oauth_clients", "id"})
	for _, c := range oauthClientColumns {
		m.columns = append(m.columns, colRef{"oauth_clients", c.name})
	}
	m.columns = append(m.columns, colRef{"oauth_refresh_tokens", "id"})
	for _, c := range oauthRefreshColumns {
		m.columns = append(m.columns, colRef{"oauth_refresh_tokens", c.name})
	}
	m.up = func(e migExec) error {
		for _, q := range []string{
			`CREATE TABLE IF NOT EXISTS oauth_clients(
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				redirect_uris TEXT NOT NULL,
				created_at TEXT NOT NULL,
				last_used_at TEXT)`,
			`CREATE TABLE IF NOT EXISTS oauth_refresh_tokens(
				id ` + e.s.pkAuto() + `,
				token_hash TEXT NOT NULL,
				account_token_id ` + oauthColumnType(e.s.driver, "ref") + ` NOT NULL,
				expires_at TEXT NOT NULL,
				rotated_at TEXT)`,
			`CREATE UNIQUE INDEX IF NOT EXISTS idx_oauth_refresh_hash ON oauth_refresh_tokens(token_hash)`,
			`CREATE INDEX IF NOT EXISTS idx_oauth_refresh_token ON oauth_refresh_tokens(account_token_id)`,
		} {
			if _, err := e.exec(q); err != nil {
				return err
			}
		}
		return nil
	}
	return m
}

// verifyOAuthShape checks what the declared names cannot say: column types, nullability, the identity keys
// and that the refresh-token index is unique. CREATE TABLE IF NOT EXISTS would leave a table of another shape
// alone and the step would record itself over it; a non-unique hash index would let two refresh tokens
// answer to one value.
func verifyOAuthShape(e migExec) error {
	autoID := "INTEGER"
	if e.s.driver == "postgres" {
		autoID = "BIGINT"
	}
	if err := verifyOAuthTable(e, "oauth_clients", "TEXT", oauthClientColumns); err != nil {
		return err
	}
	if err := verifyOAuthTable(e, "oauth_refresh_tokens", autoID, oauthRefreshColumns); err != nil {
		return err
	}
	unique := `SELECT COUNT(*) FROM pragma_index_list('oauth_refresh_tokens') l
		WHERE l.name='idx_oauth_refresh_hash' AND l."unique"=1
		AND (SELECT COUNT(*) FROM pragma_index_info('idx_oauth_refresh_hash'))=1
		AND (SELECT name FROM pragma_index_info('idx_oauth_refresh_hash'))='token_hash'`
	if e.s.driver == "postgres" {
		unique = `SELECT COUNT(*) FROM pg_indexes WHERE schemaname='public' AND tablename='oauth_refresh_tokens'
			AND indexname='idx_oauth_refresh_hash' AND indexdef LIKE 'CREATE UNIQUE INDEX%' AND indexdef LIKE '%(token_hash)%'`
	}
	var n int
	if err := e.queryRow(unique).Scan(&n); err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("idx_oauth_refresh_hash is not a unique index on token_hash")
	}
	return nil
}

func verifyOAuthTable(e migExec, table, idType string, cols []oauthShapeColumn) error {
	query := `SELECT name,UPPER(type),"notnull",pk FROM pragma_table_info('` + table + `')`
	if e.s.driver == "postgres" {
		query = `SELECT c.column_name,UPPER(c.data_type),CASE WHEN c.is_nullable='NO' THEN 1 ELSE 0 END,
			COALESCE((SELECT k.ordinal_position FROM information_schema.table_constraints t
			JOIN information_schema.key_column_usage k ON k.constraint_name=t.constraint_name
			AND k.table_schema=t.table_schema AND k.table_name=t.table_name
			WHERE t.table_schema='public' AND t.table_name=c.table_name
			AND t.constraint_type='PRIMARY KEY' AND k.column_name=c.column_name),0)
			FROM information_schema.columns c WHERE c.table_schema='public' AND c.table_name='` + table + `'`
	}
	rows, err := e.query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	type shape struct {
		typ      string
		required bool
	}
	want := map[string]shape{}
	for _, c := range cols {
		want[c.name] = shape{oauthColumnType(e.s.driver, c.typ), c.required}
	}
	for rows.Next() {
		var name, typ string
		var required, key int
		if err := rows.Scan(&name, &typ, &required, &key); err != nil {
			return err
		}
		if name == "id" {
			if typ != idType || key == 0 {
				return fmt.Errorf("%s.id is %s (key %d), want a %s primary key", table, typ, key, idType)
			}
			continue
		}
		w, declared := want[name]
		if !declared {
			continue // a superset is tolerated, like the base shape check
		}
		if typ != w.typ {
			return fmt.Errorf("%s.%s is %s, want %s", table, name, typ, w.typ)
		}
		if (required != 0) != w.required {
			return fmt.Errorf("%s.%s has the wrong nullability (NOT NULL=%v, want %v)", table, name, required != 0, w.required)
		}
		if key != 0 {
			return fmt.Errorf("%s has an incompatible identity key (column %s)", table, name)
		}
		delete(want, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for name := range want {
		return fmt.Errorf("%s.%s is missing", table, name)
	}
	return nil
}
