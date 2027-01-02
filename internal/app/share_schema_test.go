package app

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

// Step 0026 (ADR 0049): the shares table, its three indexes and the two OU policy columns.

func TestShareStepDeclaresExactlyTheApprovedShape(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	steps := st.migrations()
	at := slices.IndexFunc(steps, func(m migration) bool { return m.id == "0026" })
	if at < 0 || at+1 >= len(steps) || steps[at+1].id != "0027" {
		t.Fatalf("the share step must be followed directly by the MCP step in the list")
	}
	m := migration0026()
	if m.id != "0026" || !m.restore.olderDumpOK || m.restore.needsDataUpgrade || m.restore.upgradeOnRestore {
		t.Fatalf("step = %+v: a step that writes no data must accept an older dump and nothing more", m.restore)
	}
	if strings.Join(m.tables, ",") != "shares" {
		t.Fatalf("tables = %v", m.tables)
	}
	if strings.Join(m.indices, ",") != "idx_shares_token,idx_shares_creator,idx_shares_resource" {
		t.Fatalf("indices = %v", m.indices)
	}
	var cols []string
	for _, c := range m.columns {
		cols = append(cols, c.table+"."+c.name)
	}
	want := []string{"shares.id", "shares.token_hash", "shares.resource_type", "shares.resource_id", "shares.created_by",
		"shares.created_at", "shares.expires_at", "shares.revoked_at", "shares.passcode_hash", "shares.views",
		"shares.last_opened_at", "user_groups.share_allowed", "user_groups.share_max_days"}
	if !slices.Equal(cols, want) {
		t.Fatalf("columns = %v\nwant     %v", cols, want)
	}
	if m.verify == nil {
		t.Fatal("the step needs a shape check: CREATE TABLE IF NOT EXISTS leaves a table of another shape alone")
	}
	for _, stmt := range st.baseSchemaStmts() {
		if strings.Contains(stmt, "shares") || strings.Contains(stmt, "share_allowed") || strings.Contains(stmt, "share_max_days") {
			t.Fatalf("the frozen baseline declares the step's products: %s", stmt)
		}
	}
}

func TestShareStepShapeCheckRefusesAnotherShape(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	m := migration0026()
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatalf("the real table failed its own shape check: %v", err)
	}
	// expires_at must be nullable: a link without an expiry stores NULL.
	mustExec(t, st, `DROP TABLE shares`)
	mustExec(t, st, `CREATE TABLE shares(id INTEGER PRIMARY KEY AUTOINCREMENT, token_hash TEXT NOT NULL, resource_type TEXT NOT NULL,
		resource_id BIGINT NOT NULL, created_by TEXT NOT NULL, created_at TEXT NOT NULL, expires_at TEXT NOT NULL, revoked_at TEXT,
		passcode_hash TEXT, views INTEGER NOT NULL DEFAULT 0, last_opened_at TEXT)`)
	mustExec(t, st, `CREATE UNIQUE INDEX idx_shares_token ON shares(token_hash)`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a NOT NULL expires_at was accepted")
	}
	// The token index must be unique.
	mustExec(t, st, `DROP TABLE shares`)
	if err := m.up(st.poolExec()); err != nil {
		t.Fatal(err)
	}
	mustExec(t, st, `DROP INDEX idx_shares_token`)
	mustExec(t, st, `CREATE INDEX idx_shares_token ON shares(token_hash)`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a non-unique token index was accepted")
	}
}

// windBackBeforeShareStep leaves a database the release before step 0026 wrote.
func windBackBeforeShareStep(t *testing.T, st *Store) {
	t.Helper()
	for _, q := range []string{
		`DROP TABLE shares`,
		`ALTER TABLE user_groups DROP COLUMN share_allowed`,
		`ALTER TABLE user_groups DROP COLUMN share_max_days`,
		`DELETE FROM meta WHERE k='` + migrationLedgerKey("0026") + `'`,
		`DELETE FROM meta WHERE k='` + migrationLedgerKey("0028") + `'`, // the table goes with its sealed column
	} {
		mustExec(t, st, q)
	}
}

func TestShareStepAppliesOnAStoreThatAlreadyHasRowsAndChangesNobodysPolicy(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	parent := seedOU(t, st, 0, nil)
	child := seedOU(t, st, parent, nil)
	mustExec(t, st, `INSERT INTO users(username,password_hash,role,group_id) VALUES('rita','x','user',?)`, child)
	mustExec(t, st, `INSERT INTO reports(id,title,symbol,rtype,rdate,body_md,version) VALUES(1,'t','600519','note','2026-12-01','b','manual')`)
	windBackBeforeShareStep(t, st)

	if err := st.verifyMigrationProducts(st.poolExec(), []migration{migration0026()}); err == nil {
		t.Fatal("the verifier accepted a store without the step's products")
	}
	if err := st.runMigrations(); err != nil {
		t.Fatal(err)
	}
	if !recorded(st, "0026") {
		t.Fatal("0026 not recorded")
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM shares`); n != 0 {
		t.Fatalf("the step created %d share rows", n)
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_groups WHERE share_allowed IS NOT NULL OR share_max_days IS NOT NULL`); n != 0 {
		t.Fatalf("the step wrote a policy value into %d OUs: it must change nobody's access", n)
	}
	// Existing rows are untouched.
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM reports`); n != 1 {
		t.Fatalf("reports = %d", n)
	}
	// Until the ensure function runs the whole tree reads not-allowed / 7 through the resolver baseline.
	p := resolveShare(t, st, child)
	if p.ShareAllowed.Effective || p.ShareMaxDays.Effective != 7 {
		t.Fatalf("after the step the child resolves to %v / %d", p.ShareAllowed.Effective, p.ShareMaxDays.Effective)
	}
	if err := st.EnsureDefaultSharePolicy(); err != nil {
		t.Fatal(err)
	}
	def := st.DefaultGroupID()
	if scalar[int](t, st, `SELECT share_allowed FROM user_groups WHERE id=?`, def) != 0 || scalar[int](t, st, `SELECT share_max_days FROM user_groups WHERE id=?`, def) != 7 {
		t.Fatal("the Default OU was not normalised to 0 / 7")
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_groups WHERE id<>? AND (share_allowed IS NOT NULL OR share_max_days IS NOT NULL)`, def); n != 0 {
		t.Fatalf("the ensure function wrote a value into %d non-default OUs", n)
	}
	// A re-run after a crash between the DDL and the ledger row is a no-op.
	for i := 0; i < 2; i++ {
		if err := migration0026().up(st.poolExec()); err != nil {
			t.Fatalf("re-run %d: %v", i, err)
		}
	}
	if err := st.verifyMigrationProducts(st.poolExec(), []migration{migration0026()}); err != nil {
		t.Fatal(err)
	}
}

func TestShareStepAppliesOnAFreshStore(t *testing.T) {
	t.Parallel()
	path := fileStore(t, "share-fresh.db")
	st, err := OpenStore("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if !recorded(st, "0026") || !st.tableExists("shares") {
		t.Fatal("a fresh store lacks the step")
	}
	for _, c := range []string{"share_allowed", "share_max_days"} {
		if !st.columnExists("user_groups", c) {
			t.Errorf("user_groups.%s missing", c)
		}
	}
	for _, i := range []string{"idx_shares_token", "idx_shares_creator", "idx_shares_resource"} {
		if !st.indexExists(i) {
			t.Errorf("index %s missing", i)
		}
	}
}

func TestShareBackupTakenBeforeTheStepRestoresCleanly(t *testing.T) {
	t.Parallel()
	src := newTestStore(t)
	// The dump also predates the MCP step (0027), which follows this one in the ledger.
	dump := withoutSections(t, dumpOf(t, src), []string{"shares", "account_tokens", "user_preferences"}, []string{"0026", "0027", "0028", "0029", "0030", "0031", "0032", "0033", "0034", "0035", "0036"})
	dump = withoutColumn(t, dump, "user_groups", "share_allowed")
	dump = withoutColumn(t, dump, "user_groups", "share_max_days")
	dump = withoutColumn(t, dump, "user_groups", "mcp_access")
	dump = withoutColumn(t, dump, "user_groups", "mcp_token_max_days")
	if bytes.Contains(dump, []byte("share_allowed")) || bytes.Contains(dump, []byte(`"shares"`)) || bytes.Contains(dump, []byte(`"0026"`)) {
		t.Fatal("fixture still describes step 0026")
	}
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dump), true); err != nil {
		t.Fatalf("an older dump must restore: %v", err)
	}
	if !recorded(dst, "0026") || !dst.columnExists("user_groups", "share_allowed") || !dst.tableExists("shares") {
		t.Fatal("the restored database lost the step's products")
	}
	if n := scalar[int](t, dst, `SELECT COUNT(*) FROM shares`); n != 0 {
		t.Fatalf("an older dump restored %d share rows", n)
	}
	// Sharing is off everywhere: the Default OU is normalised on the restore's transaction.
	p := resolveShare(t, dst, dst.DefaultGroupID())
	if p.ShareAllowed.Effective || p.ShareMaxDays.Effective != 7 || p.ShareAllowed.Own == nil || p.ShareMaxDays.Own == nil {
		t.Fatalf("restored Default OU = %+v / %+v, want an explicit false / 7", p.ShareAllowed, p.ShareMaxDays)
	}
	if n := scalar[int](t, dst, `SELECT COUNT(*) FROM user_groups WHERE share_allowed=1`); n != 0 {
		t.Fatalf("%d OUs allow sharing after restoring an older dump", n)
	}
}

func TestPostgresShareStepAppliesAndKeepsPolicyUntouched(t *testing.T) {
	t.Parallel()
	dsn := pgDSN(t)
	st := pgStore(t)
	for _, q := range []string{
		`DROP TABLE IF EXISTS shares`,
		`ALTER TABLE user_groups DROP COLUMN IF EXISTS share_allowed`,
		`ALTER TABLE user_groups DROP COLUMN IF EXISTS share_max_days`,
		`DELETE FROM meta WHERE k='` + migrationLedgerKey("0026") + `'`,
		`DELETE FROM meta WHERE k='` + migrationLedgerKey("0028") + `'`, // the table goes with its sealed column
	} {
		mustExec(t, st, q)
	}
	st.Close()
	st, err := OpenStore("postgres", dsn)
	if err != nil {
		t.Fatalf("a database from before the step must be accepted and migrated: %v", err)
	}
	defer st.Close()
	if !recorded(st, "0026") || !st.tableExists("shares") || !st.columnExists("user_groups", "share_allowed") || !st.columnExists("user_groups", "share_max_days") {
		t.Fatal("the step did not apply")
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_groups WHERE share_allowed=1`); n != 0 {
		t.Fatalf("%d OUs allow sharing after the step", n)
	}
	if err := migration0026().verify(st.poolExec()); err != nil {
		t.Fatalf("the Postgres shape check: %v", err)
	}
}
