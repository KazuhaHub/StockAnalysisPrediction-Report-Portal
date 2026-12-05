package app

import "fmt"

// shareColumns is the declared shape of shares (ADR 0049). The id type is the dialect's auto key and
// is checked separately; every other column is the same on both drivers.
var shareColumns = []struct {
	name, typ string
	required  bool
}{
	{"token_hash", "TEXT", true}, {"resource_type", "TEXT", true}, {"resource_id", "BIGINT", true},
	{"created_by", "TEXT", true}, {"created_at", "TEXT", true},
	// expires_at, revoked_at, passcode_hash and last_opened_at are NULL on purpose: NULL expires_at is
	// a link without an expiry, NULL revoked_at is a link that is not revoked.
	{"expires_at", "TEXT", false}, {"revoked_at", "TEXT", false}, {"passcode_hash", "TEXT", false},
	{"views", "INTEGER", true}, {"last_opened_at", "TEXT", false},
}

// migration0026 adds report share links (ADR 0049, schema approved by the owner on 2026-12-04): the
// shares table with its three indexes, and two nullable OU policy columns. The base schema stays
// frozen, nothing is back-filled and every new policy column is NULL, which means "inherit", so
// applying the step changes nobody's access: the Default OU's baseline (not allowed, 7 days) is written
// at boot and on restore by ensureDefaultSharePolicy, not here, so an older dump still restores.
//
// Every statement is guarded, so a re-run after a crash between the DDL and the ledger row is a no-op.
func migration0026() migration {
	m := migration{
		id:      "0026",
		tables:  []string{"shares"},
		indices: []string{"idx_shares_token", "idx_shares_creator", "idx_shares_resource"},
		restore: restoreRule{olderDumpOK: true},
		verify:  verifySharesShape,
	}
	m.columns = append(m.columns, colRef{"shares", "id"})
	for _, c := range shareColumns {
		m.columns = append(m.columns, colRef{"shares", c.name})
	}
	m.columns = append(m.columns, colRef{"user_groups", "share_allowed"}, colRef{"user_groups", "share_max_days"})
	m.up = func(e migExec) error {
		for _, q := range []string{
			`CREATE TABLE IF NOT EXISTS shares(
				id ` + e.s.pkAuto() + `,
				token_hash TEXT NOT NULL,
				resource_type TEXT NOT NULL,
				resource_id BIGINT NOT NULL,
				created_by TEXT NOT NULL,
				created_at TEXT NOT NULL,
				expires_at TEXT,
				revoked_at TEXT,
				passcode_hash TEXT,
				views INTEGER NOT NULL DEFAULT 0,
				last_opened_at TEXT)`,
			`CREATE UNIQUE INDEX IF NOT EXISTS idx_shares_token ON shares(token_hash)`,
			`CREATE INDEX IF NOT EXISTS idx_shares_creator ON shares(created_by, created_at)`,
			`CREATE INDEX IF NOT EXISTS idx_shares_resource ON shares(resource_type, resource_id)`,
		} {
			if _, err := e.exec(q); err != nil {
				return err
			}
		}
		for _, c := range []string{"share_allowed", "share_max_days"} {
			if e.columnExists("user_groups", c) {
				continue
			}
			if _, err := e.exec(`ALTER TABLE user_groups ADD COLUMN ` + c + ` INTEGER`); err != nil {
				return fmt.Errorf("add user_groups.%s: %w", c, err)
			}
		}
		return nil
	}
	return m
}

// verifySharesShape checks what the declared names cannot say: column types, which columns are
// nullable, the identity key and that the token index is unique. CREATE TABLE IF NOT EXISTS would
// leave a table of another shape alone and the step would record itself over it; a NOT NULL
// expires_at would make a link without an expiry impossible, and a non-unique token index would let
// two links answer to one token.
func verifySharesShape(e migExec) error {
	query := `SELECT name,UPPER(type),"notnull",pk FROM pragma_table_info('shares')`
	idType := "INTEGER"
	if e.s.driver == "postgres" {
		idType = "BIGINT"
		query = `SELECT c.column_name,UPPER(c.data_type),CASE WHEN c.is_nullable='NO' THEN 1 ELSE 0 END,
			COALESCE((SELECT k.ordinal_position FROM information_schema.table_constraints t
			JOIN information_schema.key_column_usage k ON k.constraint_name=t.constraint_name
			AND k.table_schema=t.table_schema AND k.table_name=t.table_name
			WHERE t.table_schema='public' AND t.table_name=c.table_name
			AND t.constraint_type='PRIMARY KEY' AND k.column_name=c.column_name),0)
			FROM information_schema.columns c WHERE c.table_schema='public' AND c.table_name='shares'`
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
	for _, c := range shareColumns {
		want[c.name] = shape{c.typ, c.required}
	}
	for rows.Next() {
		var name, typ string
		var required, key int
		if err := rows.Scan(&name, &typ, &required, &key); err != nil {
			return err
		}
		if name == "id" {
			if typ != idType || key == 0 {
				return fmt.Errorf("shares.id is %s (key %d), want a %s primary key", typ, key, idType)
			}
			continue
		}
		w, declared := want[name]
		if !declared {
			continue // a superset is tolerated, like the base shape check
		}
		if typ != w.typ {
			return fmt.Errorf("shares.%s is %s, want %s", name, typ, w.typ)
		}
		if (required != 0) != w.required {
			return fmt.Errorf("shares.%s has the wrong nullability (NOT NULL=%v, want %v)", name, required != 0, w.required)
		}
		if key != 0 {
			return fmt.Errorf("shares has an incompatible identity key (column %s)", name)
		}
		delete(want, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for name := range want {
		return fmt.Errorf("shares.%s is missing", name)
	}
	unique := `SELECT COUNT(*) FROM pragma_index_list('shares') WHERE name='idx_shares_token' AND "unique"=1`
	if e.s.driver == "postgres" {
		unique = `SELECT COUNT(*) FROM pg_indexes WHERE schemaname='public' AND tablename='shares'
			AND indexname='idx_shares_token' AND indexdef LIKE 'CREATE UNIQUE INDEX%'`
	}
	var n int
	if err := e.queryRow(unique).Scan(&n); err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("idx_shares_token is not a unique index")
	}
	return nil
}
