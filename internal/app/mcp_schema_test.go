package app

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"
)

// Step 0027 (ADR 0050): the account_tokens table, its two indexes and the two OU policy columns, and the
// policy values on the OU tree.

func TestMCPStepDeclaresExactlyTheApprovedShape(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	steps := st.migrations()
	if next := followingStep(steps, "0027"); next != "0028" {
		t.Fatalf("the MCP step must precede the share passcode step in the list, got %s", next)
	}
	m := migration0027()
	if m.id != "0027" || !m.restore.olderDumpOK || m.restore.needsDataUpgrade || m.restore.upgradeOnRestore {
		t.Fatalf("step = %+v: a step that writes no data must accept an older dump and nothing more", m.restore)
	}
	if strings.Join(m.tables, ",") != "account_tokens" {
		t.Fatalf("tables = %v", m.tables)
	}
	if strings.Join(m.indices, ",") != "idx_account_tokens_hash,idx_account_tokens_user" {
		t.Fatalf("indices = %v", m.indices)
	}
	var cols []string
	for _, c := range m.columns {
		cols = append(cols, c.table+"."+c.name)
	}
	want := []string{"account_tokens.id", "account_tokens.username", "account_tokens.name", "account_tokens.kind",
		"account_tokens.token_hash", "account_tokens.token_prefix", "account_tokens.level", "account_tokens.client_id",
		"account_tokens.created_at", "account_tokens.expires_at", "account_tokens.last_used_at", "account_tokens.last_used_ip",
		"account_tokens.revoked_at", "account_tokens.revoked_by", "user_groups.mcp_access", "user_groups.mcp_token_max_days"}
	if !slices.Equal(cols, want) {
		t.Fatalf("columns = %v\nwant     %v", cols, want)
	}
	if m.verify == nil {
		t.Fatal("the step needs a shape check: CREATE TABLE IF NOT EXISTS leaves a table of another shape alone")
	}
	for _, stmt := range st.baseSchemaStmts() {
		if strings.Contains(stmt, "account_tokens") || strings.Contains(stmt, "mcp_access") || strings.Contains(stmt, "mcp_token_max_days") {
			t.Fatalf("the frozen baseline declares the step's products: %s", stmt)
		}
	}
}

func TestMCPStepShapeCheckRefusesAnotherShape(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	m := migration0027()
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatalf("the real table failed its own shape check: %v", err)
	}
	// expires_at must be NOT NULL: a permanent token stores the sentinel, never NULL.
	mustExec(t, st, `DROP TABLE account_tokens`)
	mustExec(t, st, `CREATE TABLE account_tokens(id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL, name TEXT NOT NULL,
		kind TEXT NOT NULL, token_hash TEXT NOT NULL, token_prefix TEXT NOT NULL, level TEXT NOT NULL, client_id TEXT,
		created_at TEXT NOT NULL, expires_at TEXT, last_used_at TEXT, last_used_ip TEXT, revoked_at TEXT, revoked_by TEXT)`)
	mustExec(t, st, `CREATE UNIQUE INDEX idx_account_tokens_hash ON account_tokens(token_hash)`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a nullable expires_at was accepted")
	}
	// The token index must be unique.
	mustExec(t, st, `DROP TABLE account_tokens`)
	if err := m.up(st.poolExec()); err != nil {
		t.Fatal(err)
	}
	mustExec(t, st, `DROP INDEX idx_account_tokens_hash`)
	mustExec(t, st, `CREATE INDEX idx_account_tokens_hash ON account_tokens(token_hash)`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a non-unique token index was accepted")
	}
}

// windBackBeforeMCPStep leaves a database the release before step 0027 wrote.
func windBackBeforeMCPStep(t *testing.T, st *Store) {
	t.Helper()
	for _, q := range []string{
		`DROP TABLE account_tokens`,
		`ALTER TABLE user_groups DROP COLUMN mcp_access`,
		`ALTER TABLE user_groups DROP COLUMN mcp_token_max_days`,
		`DELETE FROM meta WHERE k='` + migrationLedgerKey("0027") + `'`,
		// Step 0034 adds a column to the table that was just dropped, so a database from before 0027 cannot
		// have it recorded either.
		`DELETE FROM meta WHERE k='` + migrationLedgerKey("0034") + `'`,
	} {
		mustExec(t, st, q)
	}
}

func TestMCPStepAppliesOnAStoreThatAlreadyHasRowsAndChangesNobodysAccess(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	parent := seedOU(t, st, 0, nil)
	child := seedOU(t, st, parent, nil)
	mustExec(t, st, `INSERT INTO users(username,password_hash,role,group_id) VALUES('rita','x','user',?)`, child)
	windBackBeforeMCPStep(t, st)

	if err := st.verifyMigrationProducts(st.poolExec(), []migration{migration0027()}); err == nil {
		t.Fatal("the verifier accepted a store without the step's products")
	}
	if err := st.runMigrations(); err != nil {
		t.Fatal(err)
	}
	if !recorded(st, "0027") {
		t.Fatal("0027 not recorded")
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM account_tokens`); n != 0 {
		t.Fatalf("the step created %d credential rows", n)
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_groups WHERE mcp_access IS NOT NULL OR mcp_token_max_days IS NOT NULL`); n != 0 {
		t.Fatalf("the step wrote a policy value into %d OUs: it must change nobody's access", n)
	}
	// Until the ensure function runs the whole tree reads off / 90 through the resolver baseline.
	p := resolveShare(t, st, child)
	if p.MCPAccess.Effective != mcpLevelOff || p.MCPTokenMaxDays.Effective != 90 {
		t.Fatalf("after the step the child resolves to %v / %d", p.MCPAccess.Effective, p.MCPTokenMaxDays.Effective)
	}
	if err := st.EnsureDefaultMCPPolicy(); err != nil {
		t.Fatal(err)
	}
	def := st.DefaultGroupID()
	if scalar[string](t, st, `SELECT mcp_access FROM user_groups WHERE id=?`, def) != "off" || scalar[int](t, st, `SELECT mcp_token_max_days FROM user_groups WHERE id=?`, def) != 90 {
		t.Fatal("the Default OU was not normalised to off / 90")
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_groups WHERE id<>? AND (mcp_access IS NOT NULL OR mcp_token_max_days IS NOT NULL)`, def); n != 0 {
		t.Fatalf("the ensure function wrote a value into %d non-default OUs", n)
	}
	// A re-run after a crash between the DDL and the ledger row is a no-op.
	for i := 0; i < 2; i++ {
		if err := migration0027().up(st.poolExec()); err != nil {
			t.Fatalf("re-run %d: %v", i, err)
		}
	}
	if err := st.verifyMigrationProducts(st.poolExec(), []migration{migration0027()}); err != nil {
		t.Fatal(err)
	}
}

func TestMCPStepAppliesOnAFreshStore(t *testing.T) {
	t.Parallel()
	path := fileStore(t, "mcp-fresh.db")
	st, err := OpenStore("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if !recorded(st, "0027") || !st.tableExists("account_tokens") {
		t.Fatal("a fresh store lacks the step")
	}
	for _, c := range []string{"mcp_access", "mcp_token_max_days"} {
		if !st.columnExists("user_groups", c) {
			t.Errorf("user_groups.%s missing", c)
		}
	}
	for _, i := range []string{"idx_account_tokens_hash", "idx_account_tokens_user"} {
		if !st.indexExists(i) {
			t.Errorf("index %s missing", i)
		}
	}
	// A fresh store boots with MCP off for everyone.
	p := resolveShare(t, st, st.DefaultGroupID())
	if p.MCPAccess.Effective != mcpLevelOff || p.MCPTokenMaxDays.Effective != 90 || p.MCPAccess.Own == nil || p.MCPTokenMaxDays.Own == nil {
		t.Fatalf("the Default OU resolves to %+v / %+v", p.MCPAccess, p.MCPTokenMaxDays)
	}
}

func TestMCPBackupTakenBeforeTheStepRestoresCleanly(t *testing.T) {
	t.Parallel()
	src := newTestStore(t)
	dump := withoutSections(t, dumpOf(t, src), []string{"account_tokens", "user_preferences"}, []string{"0027", "0028", "0029", "0030", "0031", "0032", "0033", "0034", "0035", "0036"})
	dump = withoutColumn(t, dump, "shares", "passcode_sealed")
	dump = withoutColumn(t, dump, "user_groups", "mcp_access")
	dump = withoutColumn(t, dump, "user_groups", "mcp_token_max_days")
	if bytes.Contains(dump, []byte("mcp_access")) || bytes.Contains(dump, []byte(`"account_tokens"`)) || bytes.Contains(dump, []byte(`"0027"`)) {
		t.Fatal("fixture still describes step 0027")
	}
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dump), true); err != nil {
		t.Fatalf("an older dump must restore: %v", err)
	}
	if !recorded(dst, "0027") || !dst.columnExists("user_groups", "mcp_access") || !dst.tableExists("account_tokens") {
		t.Fatal("the restored database lost the step's products")
	}
	// MCP is off everywhere: the Default OU is normalised on the restore's transaction.
	p := resolveShare(t, dst, dst.DefaultGroupID())
	if p.MCPAccess.Effective != mcpLevelOff || p.MCPTokenMaxDays.Effective != 90 || p.MCPAccess.Own == nil || p.MCPTokenMaxDays.Own == nil {
		t.Fatalf("restored Default OU = %+v / %+v, want an explicit off / 90", p.MCPAccess, p.MCPTokenMaxDays)
	}
	if n := scalar[int](t, dst, `SELECT COUNT(*) FROM user_groups WHERE mcp_access IS NOT NULL AND mcp_access<>'off'`); n != 0 {
		t.Fatalf("%d OUs allow MCP after restoring an older dump", n)
	}
}

func TestMCPBackupRoundTripKeepsCredentialsAndPolicy(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	raw := e.mint("alice", mcpLevelRead, 10)
	dump := dumpOf(t, e.s.st)
	if bytes.Contains(dump, []byte(raw)) {
		t.Fatal("a backup holds a raw token")
	}
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dump), true); err != nil {
		t.Fatal(err)
	}
	// The credential row survives, ended: a backup cannot know which tokens were revoked after it was
	// taken, so none of them is live afterwards (ADR 0050, the same rule as share links).
	tok, err := dst.AccountTokenByHash(tokenDigest(raw))
	if err != nil || tok == nil || tok.Username != "alice" || tok.Level != mcpLevelRead {
		t.Fatalf("the credential did not round-trip: %+v %v", tok, err)
	}
	if tok.Status(time.Now()) != "revoked" || tok.RevokedBy != "restore" {
		t.Fatalf("a restored credential is %q (revoked by %q), want revoked by restore", tok.Status(time.Now()), tok.RevokedBy)
	}
	if n := scalar[int](t, dst, `SELECT COUNT(*) FROM audit_log WHERE action=? AND actor='system' AND target_id=? AND detail LIKE '%"by":"restore"%'`,
		AuditMCPTokenRevoke, itoa64(tok.ID)); n != 1 {
		t.Fatalf("%d restore audit rows for the revoked credential, want 1", n)
	}
	// The policy is carried over untouched.
	if p := scalar[string](t, dst, `SELECT mcp_access FROM user_groups WHERE id=?`, e.ou); p != mcpLevelAccount {
		t.Fatalf("restored OU level = %q", p)
	}
}

// A credential that was already revoked before the dump is not revoked or audited a second time.
func TestMCPRestoreLeavesEndedCredentialsAlone(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	e.mint("alice", mcpLevelRead, 10)
	raw := e.mint("alice", mcpLevelRead, 10)
	tok, _ := e.s.st.AccountTokenByHash(tokenDigest(raw))
	if _, err := e.s.st.RevokeAccountToken(tok.ID, "alice", time.Now()); err != nil {
		t.Fatal(err)
	}
	dump := dumpOf(t, e.s.st)
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dump), true); err != nil {
		t.Fatal(err)
	}
	got, _ := dst.AccountTokenByHash(tokenDigest(raw))
	if got.RevokedBy != "alice" {
		t.Fatalf("an owner's revocation was overwritten: %+v", got)
	}
	if n := scalar[int](t, dst, `SELECT COUNT(*) FROM audit_log WHERE action=? AND detail LIKE '%"by":"restore"%'`, AuditMCPTokenRevoke); n != 1 {
		t.Fatalf("%d restore audit rows, want exactly one (for the token that was live)", n)
	}
}

// The unique token index must be on token_hash: a unique index named the same over another column
// would pass a name-only check and let two credentials answer to one token.
func TestMCPVerifyChecksTheIndexColumn(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	m := migration0027()
	mustExec(t, st, `DROP INDEX idx_account_tokens_hash`)
	mustExec(t, st, `CREATE UNIQUE INDEX idx_account_tokens_hash ON account_tokens(username)`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a unique index over the wrong column was accepted")
	}
}

func TestPostgresMCPVerifyChecksTheIndexColumn(t *testing.T) {
	// Not parallel: it rebuilds the shared table's index.
	st := pgStore(t)
	m := migration0027()
	mustExec(t, st, `DROP INDEX IF EXISTS idx_account_tokens_hash`)
	mustExec(t, st, `CREATE UNIQUE INDEX idx_account_tokens_hash ON account_tokens(username)`)
	defer func() {
		mustExec(t, st, `DROP INDEX IF EXISTS idx_account_tokens_hash`)
		mustExec(t, st, `CREATE UNIQUE INDEX idx_account_tokens_hash ON account_tokens(token_hash)`)
	}()
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a unique index over the wrong column was accepted")
	}
}

func TestPostgresMCPStepAppliesAndKeepsPolicyUntouched(t *testing.T) {
	t.Parallel()
	dsn := pgDSN(t)
	st := pgStore(t)
	for _, q := range []string{
		`DROP TABLE IF EXISTS account_tokens`,
		`ALTER TABLE user_groups DROP COLUMN IF EXISTS mcp_access`,
		`ALTER TABLE user_groups DROP COLUMN IF EXISTS mcp_token_max_days`,
		`DELETE FROM meta WHERE k='` + migrationLedgerKey("0027") + `'`,
		// Step 0034 adds a column to the table that was just dropped, so a database from before 0027 cannot
		// have it recorded either.
		`DELETE FROM meta WHERE k='` + migrationLedgerKey("0034") + `'`,
	} {
		mustExec(t, st, q)
	}
	st.Close()
	st, err := OpenStore("postgres", dsn)
	if err != nil {
		t.Fatalf("a database from before the step must be accepted and migrated: %v", err)
	}
	defer st.Close()
	if !recorded(st, "0027") || !st.tableExists("account_tokens") || !st.columnExists("user_groups", "mcp_access") || !st.columnExists("user_groups", "mcp_token_max_days") {
		t.Fatal("the step did not apply")
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_groups WHERE mcp_access IS NOT NULL AND mcp_access<>'off'`); n != 0 {
		t.Fatalf("%d OUs allow MCP after the step", n)
	}
	if err := migration0027().verify(st.poolExec()); err != nil {
		t.Fatalf("the Postgres shape check: %v", err)
	}
}

// ---------- the policy values on the OU tree ----------

func TestMCPDefaultOUIsNormalisedButNeverOverwritten(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	def := st.DefaultGroupID()
	setMCP := func(access, days any) {
		mustExec(t, st, `UPDATE user_groups SET mcp_access=?,mcp_token_max_days=? WHERE id=?`, access, days, def)
	}
	read := func() (string, int) {
		return scalar[string](t, st, `SELECT mcp_access FROM user_groups WHERE id=?`, def),
			scalar[int](t, st, `SELECT mcp_token_max_days FROM user_groups WHERE id=?`, def)
	}
	setMCP(nil, nil)
	if err := st.EnsureDefaultMCPPolicy(); err != nil {
		t.Fatal(err)
	}
	if a, d := read(); a != "off" || d != 90 {
		t.Fatalf("Default OU = %s / %d, want off / 90", a, d)
	}
	// Each NULL is filled on its own, and an administrator's decision is kept.
	setMCP("read", nil)
	if err := st.EnsureDefaultMCPPolicy(); err != nil {
		t.Fatal(err)
	}
	if a, d := read(); a != "read" || d != 90 {
		t.Fatalf("Default OU = %s / %d after a partial fill, want read / 90", a, d)
	}
	setMCP("account", 365)
	if err := st.EnsureDefaultMCPPolicy(); err != nil {
		t.Fatal(err)
	}
	if a, d := read(); a != "account" || d != 365 {
		t.Fatalf("a second call overwrote the decision: %s / %d", a, d)
	}
	// Only the Default OU is touched.
	ou := seedOU(t, st, 0, nil)
	if err := st.EnsureDefaultMCPPolicy(); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_groups WHERE id=? AND (mcp_access IS NOT NULL OR mcp_token_max_days IS NOT NULL)`, ou); n != 0 {
		t.Fatal("a non-default OU was given a value")
	}
}

func TestMCPPolicyResolvesTheNearestExplicitValue(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	def := st.DefaultGroupID()
	parent := seedOU(t, st, 0, nil)
	child := seedOU(t, st, parent, nil)
	set := func(ou int64, access, days any) {
		mustExec(t, st, `UPDATE user_groups SET mcp_access=?,mcp_token_max_days=? WHERE id=?`, access, days, ou)
	}
	set(def, "off", 90)
	if p := resolveShare(t, st, child); p.MCPAccess.Effective != "off" || p.MCPAccess.SourceOU != def || !p.MCPAccess.Inherited {
		t.Fatalf("an OU with no value of its own inherits the root: %+v", p.MCPAccess)
	}
	// A parent that switches MCP on is inherited by a child with no value; not sticky: the child may go back.
	set(parent, "account", 30)
	p := resolveShare(t, st, child)
	if p.MCPAccess.Effective != "account" || p.MCPAccess.SourceOU != parent || p.MCPTokenMaxDays.Effective != 30 {
		t.Fatalf("child = %+v / %+v, want account / 30 from the parent", p.MCPAccess, p.MCPTokenMaxDays)
	}
	set(child, "read", 7)
	p = resolveShare(t, st, child)
	if p.MCPAccess.Effective != "read" || p.MCPAccess.Inherited || p.MCPAccess.Own == nil || *p.MCPAccess.Own != "read" || p.MCPTokenMaxDays.Effective != 7 {
		t.Fatalf("child's own value must win: %+v / %+v", p.MCPAccess, p.MCPTokenMaxDays)
	}
	set(child, "off", 7) // not sticky: a child can be stricter than its parent
	if p = resolveShare(t, st, child); p.MCPAccess.Effective != "off" {
		t.Fatalf("child = %v", p.MCPAccess.Effective)
	}
}

func TestMCPPolicyCorruptValuesFailClosed(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	ou := seedOU(t, st, 0, nil)
	for _, c := range []struct {
		stored any
		want   string
	}{{"off", "off"}, {"read", "read"}, {"account", "account"}, {"admin", "off"}, {"", "off"}, {"READ", "off"}, {"all", "off"}} {
		mustExec(t, st, `UPDATE user_groups SET mcp_access=? WHERE id=?`, c.stored, ou)
		if got := resolveShare(t, st, ou).MCPAccess.Effective; got != c.want {
			t.Errorf("stored mcp_access %q resolves to %q, want %q", c.stored, got, c.want)
		}
	}
	for _, c := range []struct {
		stored any
		want   int
	}{{1, 1}, {90, 90}, {365, 365}, {0, 0}, {-1, 1}, {366, 1}, {100000, 1}} {
		mustExec(t, st, `UPDATE user_groups SET mcp_token_max_days=? WHERE id=?`, c.stored, ou)
		if got := resolveShare(t, st, ou).MCPTokenMaxDays.Effective; got != c.want {
			t.Errorf("stored mcp_token_max_days %v resolves to %d, want %d (never longer than stored)", c.stored, got, c.want)
		}
	}
	if minMCPLevel("account", "off") != "off" || minMCPLevel("read", "account") != "read" || minMCPLevel("bogus", "account") != "off" {
		t.Fatal("minMCPLevel must take the lower and read an unknown level as off")
	}
}

func TestMCPEndedCredentialsArePurgedAfterThirtyDays(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	st := e.s.st
	now := time.Now()
	mk := func(name string, created, expires time.Time) int64 {
		_, hash, prefix, _ := newMCPToken()
		id, err := st.CreateAccountToken(AccountToken{Username: "alice", Name: name, Prefix: prefix, Level: mcpLevelRead,
			CreatedAt: mcpInstant(created), ExpiresAt: mcpInstant(expires)}, hash)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	live := mk("live", now.Add(-time.Hour), now.Add(24*time.Hour))
	freshExpired := mk("expired-recently", now.Add(-48*time.Hour), now.Add(-24*time.Hour))
	oldExpired := mk("expired-long-ago", now.Add(-90*24*time.Hour), now.Add(-40*24*time.Hour))
	oldRevoked := mk("revoked-long-ago", now.Add(-90*24*time.Hour), now.Add(24*time.Hour))
	freshRevoked := mk("revoked-recently", now.Add(-time.Hour), now.Add(24*time.Hour))
	mustExec(t, st, `UPDATE account_tokens SET revoked_at=?,revoked_by='alice' WHERE id=?`, mcpInstant(now.Add(-35*24*time.Hour)), oldRevoked)
	mustExec(t, st, `UPDATE account_tokens SET revoked_at=?,revoked_by='alice' WHERE id=?`, mcpInstant(now.Add(-24*time.Hour)), freshRevoked)
	n, err := st.PurgeEndedAccountTokens(now)
	if err != nil || n != 2 {
		t.Fatalf("purged %d (%v), want 2", n, err)
	}
	for id, want := range map[int64]bool{live: true, freshExpired: true, freshRevoked: true, oldExpired: false, oldRevoked: false} {
		got, _ := st.AccountTokenByID(id)
		if (got != nil) != want {
			t.Errorf("token %d kept=%v, want %v", id, got != nil, want)
		}
	}
	// The daily sweep runs once, then waits.
	e.s.mcpRetentionTick(now)
	if st.GetSetting(mcpRetentionLastSweep, "") == "" {
		t.Fatal("the sweep did not stamp its cadence")
	}
}

func TestDeletingAnAccountRemovesItsCredentials(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	e.mint("alice", mcpLevelRead, 5)
	e.mint("bob", mcpLevelRead, 5)
	if err := e.s.st.DeleteUser("alice"); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE username='alice'`); n != 0 {
		t.Fatalf("%d credentials outlived their account: the next holder of the name would inherit them", n)
	}
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE username='bob'`); n != 1 {
		t.Fatalf("another account's credential was removed: %d", n)
	}
}
