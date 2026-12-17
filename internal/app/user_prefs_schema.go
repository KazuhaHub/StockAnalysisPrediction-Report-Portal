package app

import "fmt"

// Step 0031 (ADR 0053): personal preferences that follow the account.
//
// One row per account and preference key, not a column per preference: the set of preferences grows
// (theme, language and price colours first, reading settings beside them, more later), and each key
// carries its own updated_at so two devices changing different preferences never overwrite each other.
// Which keys exist and what each accepts is code (userPreferenceRegistry), so a new preference is a
// registry entry and never a schema change.

// userPrefColumns are the table's columns in declaration order, with their shape.
var userPrefColumns = []struct {
	name, typ string
	key       int // position in the primary key, 0 when not part of it
}{
	{"username", "TEXT", 1},
	{"k", "TEXT", 2},
	{"v", "TEXT", 0},
	{"updated_at", "TEXT", 0},
}

// migration0031 creates user_preferences, empty: every account reads its defaults until it saves a
// preference, so applying the step changes nobody's view and an older dump restores as is. The
// statement is guarded, so a re-run after a crash between the DDL and the ledger row is a no-op.
func migration0031() migration {
	m := migration{
		id:      "0031",
		tables:  []string{"user_preferences"},
		restore: restoreRule{olderDumpOK: true},
		verify:  verifyUserPrefsShape,
	}
	for _, c := range userPrefColumns {
		m.columns = append(m.columns, colRef{"user_preferences", c.name})
	}
	m.up = func(e migExec) error {
		_, err := e.exec(`CREATE TABLE IF NOT EXISTS user_preferences(
			username TEXT NOT NULL,
			k TEXT NOT NULL,
			v TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY(username, k))`)
		return err
	}
	return m
}

// verifyUserPrefsShape checks what the declared names cannot say: every column is NOT NULL TEXT and the
// key is (username, k). CREATE TABLE IF NOT EXISTS would leave a table of another shape alone, and a key
// on username alone would let an account keep a single preference.
func verifyUserPrefsShape(e migExec) error {
	query := `SELECT name,UPPER(type),"notnull",pk FROM pragma_table_info('user_preferences')`
	if e.s.driver == "postgres" {
		query = `SELECT c.column_name,UPPER(c.data_type),CASE WHEN c.is_nullable='NO' THEN 1 ELSE 0 END,
			COALESCE((SELECT k.ordinal_position FROM information_schema.table_constraints t
			JOIN information_schema.key_column_usage k ON k.constraint_name=t.constraint_name
			AND k.table_schema=t.table_schema AND k.table_name=t.table_name
			WHERE t.table_schema='public' AND t.table_name=c.table_name
			AND t.constraint_type='PRIMARY KEY' AND k.column_name=c.column_name),0)
			FROM information_schema.columns c WHERE c.table_schema='public' AND c.table_name='user_preferences'`
	}
	rows, err := e.query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	want := map[string]int{}
	for _, c := range userPrefColumns {
		want[c.name] = c.key
	}
	for rows.Next() {
		var name, typ string
		var required, key int
		if err := rows.Scan(&name, &typ, &required, &key); err != nil {
			return err
		}
		wantKey, declared := want[name]
		if !declared {
			continue // a superset is tolerated, like the base shape check
		}
		if typ != "TEXT" {
			return fmt.Errorf("user_preferences.%s is %s, want TEXT", name, typ)
		}
		if required == 0 {
			return fmt.Errorf("user_preferences.%s must be NOT NULL: a reset deletes the row", name)
		}
		if key != wantKey {
			return fmt.Errorf("user_preferences.%s is key position %d, want %d: the key is (username, k)", name, key, wantKey)
		}
		delete(want, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for name := range want {
		return fmt.Errorf("user_preferences.%s is missing", name)
	}
	return nil
}
