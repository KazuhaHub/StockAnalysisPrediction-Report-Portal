package app

import (
	"bytes"
	"strings"
	"testing"
)

// Step 0031 (ADR 0053): user_preferences, one row per account and preference key.

func TestUserPrefsStepDeclaresExactlyTheApprovedShape(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	steps := st.migrations()
	if next := followingStep(steps, "0031"); next != "0032" {
		t.Fatalf("the preferences step must directly precede the report fields step (0032), got %s", next)
	}
	m := migration0031()
	if m.id != "0031" || !m.restore.olderDumpOK || m.restore.needsDataUpgrade || m.restore.upgradeOnRestore {
		t.Fatalf("step = %+v: a step that writes no data must accept an older dump and nothing more", m.restore)
	}
	if strings.Join(m.tables, ",") != "user_preferences" || len(m.indices) != 0 {
		t.Fatalf("tables = %v, indices = %v", m.tables, m.indices)
	}
	var cols []string
	for _, c := range m.columns {
		cols = append(cols, c.table+"."+c.name)
	}
	if strings.Join(cols, ",") != "user_preferences.username,user_preferences.k,user_preferences.v,user_preferences.updated_at" {
		t.Fatalf("columns = %v", cols)
	}
	if m.verify == nil {
		t.Fatal("the step needs a shape check: CREATE TABLE IF NOT EXISTS leaves a table of another shape alone")
	}
	for _, stmt := range st.baseSchemaStmts() {
		if strings.Contains(stmt, "user_preferences") {
			t.Fatalf("the frozen baseline declares the step's products: %s", stmt)
		}
	}
}

func TestUserPrefsStepShapeCheckRefusesAnotherShape(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	m := migration0031()
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatalf("the real table failed its own shape check: %v", err)
	}
	// The key is (username, k): a key on username alone would let an account hold one preference.
	mustExec(t, st, `DROP TABLE user_preferences`)
	mustExec(t, st, `CREATE TABLE user_preferences(username TEXT NOT NULL PRIMARY KEY, k TEXT NOT NULL, v TEXT NOT NULL, updated_at TEXT NOT NULL)`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a key on username alone was accepted")
	}
	// v must be NOT NULL: a reset deletes the row rather than storing NULL.
	mustExec(t, st, `DROP TABLE user_preferences`)
	mustExec(t, st, `CREATE TABLE user_preferences(username TEXT NOT NULL, k TEXT NOT NULL, v TEXT, updated_at TEXT NOT NULL, PRIMARY KEY(username,k))`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a nullable v was accepted")
	}
}

func windBackBeforeUserPrefsStep(t *testing.T, st *Store) {
	t.Helper()
	mustExec(t, st, `DROP TABLE user_preferences`)
	mustExec(t, st, `DELETE FROM meta WHERE k='`+migrationLedgerKey("0031")+`'`)
}

func TestUserPrefsStepAppliesOnAStoreThatAlreadyHasRows(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	seedFavoriteUser(t, st, "rita")
	windBackBeforeUserPrefsStep(t, st)
	if err := st.verifyMigrationProducts(st.poolExec(), []migration{migration0031()}); err == nil {
		t.Fatal("the verifier accepted a store without the step's products")
	}
	if err := st.runMigrations(); err != nil {
		t.Fatal(err)
	}
	if !recorded(st, "0031") || !st.tableExists("user_preferences") {
		t.Fatal("0031 not applied")
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_preferences`); n != 0 {
		t.Fatalf("the step wrote %d preference rows", n)
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM users WHERE username='rita'`); n != 1 {
		t.Fatal("existing rows were touched")
	}
	for i := 0; i < 2; i++ {
		if err := migration0031().up(st.poolExec()); err != nil {
			t.Fatalf("re-run %d: %v", i, err)
		}
	}
	if err := st.verifyMigrationProducts(st.poolExec(), []migration{migration0031()}); err != nil {
		t.Fatal(err)
	}
}

func TestUserPrefsStepAppliesOnAFreshStore(t *testing.T) {
	t.Parallel()
	st, err := OpenStore("sqlite", fileStore(t, "prefs-fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if !recorded(st, "0031") || !st.tableExists("user_preferences") {
		t.Fatal("a fresh store lacks the step")
	}
}

func TestUserPrefsBackupTakenBeforeTheStepRestoresCleanly(t *testing.T) {
	t.Parallel()
	src := newTestStore(t)
	// The dump also predates 0032 (report fields) and 0033 (run origin), which follow this step in the ledger.
	dump := withoutSections(t, dumpOf(t, src), []string{"user_preferences"}, []string{"0031", "0032", "0033", "0034", "0035", "0036"})
	if bytes.Contains(dump, []byte(`"user_preferences"`)) || bytes.Contains(dump, []byte(`"0031"`)) {
		t.Fatal("fixture still describes step 0031")
	}
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dump), true); err != nil {
		t.Fatalf("an older dump must restore: %v", err)
	}
	if !recorded(dst, "0031") || !dst.tableExists("user_preferences") {
		t.Fatal("the restored database lost the step's products")
	}
}

func TestUserPrefsBackupRoundTripKeepsPreferences(t *testing.T) {
	t.Parallel()
	src := newTestStore(t)
	seedFavoriteUser(t, src, "rita")
	if _, err := src.SetUserPreferences("rita", map[string]*string{"market_colors": ptr("green_up")}); err != nil {
		t.Fatal(err)
	}
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dumpOf(t, src)), true); err != nil {
		t.Fatal(err)
	}
	if got := dst.UserPreferences("rita"); got["market_colors"] != "green_up" {
		t.Fatalf("restored preferences = %v", got)
	}
}

func TestPostgresUserPrefsStepApplies(t *testing.T) {
	t.Parallel()
	dsn := pgDSN(t)
	st := pgStore(t)
	mustExec(t, st, `DROP TABLE IF EXISTS user_preferences`)
	mustExec(t, st, `DELETE FROM meta WHERE k='`+migrationLedgerKey("0031")+`'`)
	st.Close()
	st, err := OpenStore("postgres", dsn)
	if err != nil {
		t.Fatalf("a database from before the step must be accepted and migrated: %v", err)
	}
	defer st.Close()
	if !recorded(st, "0031") || !st.tableExists("user_preferences") {
		t.Fatal("the step did not apply")
	}
	if err := migration0031().verify(st.poolExec()); err != nil {
		t.Fatalf("the Postgres shape check: %v", err)
	}
}
