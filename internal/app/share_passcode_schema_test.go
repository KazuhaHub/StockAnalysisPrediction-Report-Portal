package app

import (
	"bytes"
	"strings"
	"testing"
)

// Step 0028 (ADR 0049, amendment): shares.passcode_sealed.

func TestSharePasscodeStepDeclaresExactlyTheApprovedShape(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	steps := st.migrations()
	if next := followingStep(steps, "0028"); next != "0029" {
		t.Fatalf("the share passcode step must precede the OAuth step in the list, got %s", next)
	}
	m := migration0028()
	if m.id != "0028" || !m.restore.olderDumpOK || m.restore.needsDataUpgrade || m.restore.upgradeOnRestore {
		t.Fatalf("step = %+v: a step that writes no data must accept an older dump and nothing more", m.restore)
	}
	if len(m.tables) != 0 || len(m.indices) != 0 {
		t.Fatalf("the step adds a column only, got tables %v indices %v", m.tables, m.indices)
	}
	if len(m.columns) != 1 || m.columns[0] != (colRef{"shares", "passcode_sealed"}) {
		t.Fatalf("columns = %v", m.columns)
	}
	if m.verify == nil {
		t.Fatal("the step needs a shape check")
	}
	for _, stmt := range st.baseSchemaStmts() {
		if strings.Contains(stmt, "passcode_sealed") {
			t.Fatalf("the frozen baseline declares the step's product: %s", stmt)
		}
	}
}

func TestSharePasscodeStepShapeCheckRefusesAnotherShape(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	m := migration0028()
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatalf("the real column failed its own shape check: %v", err)
	}
	// A NOT NULL column would make a link without a passcode impossible to insert.
	mustExec(t, st, `ALTER TABLE shares DROP COLUMN passcode_sealed`)
	mustExec(t, st, `ALTER TABLE shares ADD COLUMN passcode_sealed TEXT NOT NULL DEFAULT ''`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a NOT NULL passcode_sealed was accepted")
	}
	mustExec(t, st, `ALTER TABLE shares DROP COLUMN passcode_sealed`)
	mustExec(t, st, `ALTER TABLE shares ADD COLUMN passcode_sealed INTEGER`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("an INTEGER passcode_sealed was accepted")
	}
	mustExec(t, st, `ALTER TABLE shares DROP COLUMN passcode_sealed`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a missing passcode_sealed was accepted")
	}
}

func windBackBeforeSharePasscodeStep(t *testing.T, st *Store) {
	t.Helper()
	for _, q := range []string{
		`ALTER TABLE shares DROP COLUMN passcode_sealed`,
		`DELETE FROM meta WHERE k='` + migrationLedgerKey("0028") + `'`,
	} {
		mustExec(t, st, q)
	}
}

func TestSharePasscodeStepAppliesOnAStoreThatAlreadyHasLinks(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	hash := "$2a$12$" + strings.Repeat("p", 53)
	mustExec(t, st, `INSERT INTO shares(token_hash,resource_type,resource_id,created_by,created_at,passcode_hash)
		VALUES(?,'report',1,'alice','2026-12-01T00:00:00Z',?)`, strings.Repeat("a", 64), hash)
	windBackBeforeSharePasscodeStep(t, st)
	if err := st.verifyMigrationProducts(st.poolExec(), []migration{migration0028()}); err == nil {
		t.Fatal("the verifier accepted a store without the step's product")
	}
	if err := st.runMigrations(); err != nil {
		t.Fatal(err)
	}
	if !recorded(st, "0028") || !st.columnExists("shares", "passcode_sealed") {
		t.Fatal("the step did not apply")
	}
	// Nothing is back-filled: an existing link keeps its hash and has no sealed value.
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM shares WHERE passcode_hash IS NOT NULL AND passcode_sealed IS NULL`); n != 1 {
		t.Fatalf("%d links with a hash and no sealed value, want 1", n)
	}
	// A re-run after a crash between the DDL and the ledger row is a no-op.
	for i := 0; i < 2; i++ {
		if err := migration0028().up(st.poolExec()); err != nil {
			t.Fatalf("re-run %d: %v", i, err)
		}
	}
	if err := migration0028().verify(st.poolExec()); err != nil {
		t.Fatal(err)
	}
}

func TestSharePasscodeBackupTakenBeforeTheStepRestoresCleanly(t *testing.T) {
	t.Parallel()
	src := newTestStore(t)
	dump := withoutSections(t, dumpOf(t, src), []string{"user_preferences"}, []string{"0028", "0029", "0030", "0031", "0032", "0033", "0034", "0035", "0036"})
	dump = withoutColumn(t, dump, "shares", "passcode_sealed")
	if bytes.Contains(dump, []byte("passcode_sealed")) || bytes.Contains(dump, []byte(`"0028"`)) {
		t.Fatal("fixture still describes step 0028")
	}
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dump), true); err != nil {
		t.Fatalf("an older dump must restore: %v", err)
	}
	if !recorded(dst, "0028") || !dst.columnExists("shares", "passcode_sealed") {
		t.Fatal("the restored database lost the step's product")
	}
}

func TestPostgresSharePasscodeStepApplies(t *testing.T) {
	t.Parallel()
	dsn := pgDSN(t)
	st := pgStore(t)
	for _, q := range []string{
		`ALTER TABLE shares DROP COLUMN IF EXISTS passcode_sealed`,
		`DELETE FROM meta WHERE k='` + migrationLedgerKey("0028") + `'`,
	} {
		mustExec(t, st, q)
	}
	st.Close()
	st, err := OpenStore("postgres", dsn)
	if err != nil {
		t.Fatalf("a database from before the step must be accepted and migrated: %v", err)
	}
	defer st.Close()
	if !recorded(st, "0028") || !st.columnExists("shares", "passcode_sealed") {
		t.Fatal("the step did not apply")
	}
	if err := migration0028().verify(st.poolExec()); err != nil {
		t.Fatal(err)
	}
}
