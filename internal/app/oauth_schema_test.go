package app

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestOAuthStepDeclaresExactlyTheApprovedShape(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	steps := st.migrations()
	if next := followingStep(steps, "0029"); next != "0030" {
		t.Fatalf("the OAuth step must precede the sign-in methods step in the list, got %s", next)
	}
	m := migration0029()
	if !m.restore.olderDumpOK || m.restore.needsDataUpgrade || m.restore.upgradeOnRestore {
		t.Fatalf("step = %+v: a step that writes no data must accept an older dump and nothing more", m.restore)
	}
	if strings.Join(m.tables, ",") != "oauth_clients,oauth_refresh_tokens" {
		t.Fatalf("tables = %v", m.tables)
	}
	var cols []string
	for _, c := range m.columns {
		cols = append(cols, c.table+"."+c.name)
	}
	want := "oauth_clients.id,oauth_clients.name,oauth_clients.redirect_uris,oauth_clients.created_at,oauth_clients.last_used_at," +
		"oauth_refresh_tokens.id,oauth_refresh_tokens.token_hash,oauth_refresh_tokens.account_token_id,oauth_refresh_tokens.expires_at,oauth_refresh_tokens.rotated_at"
	if strings.Join(cols, ",") != want {
		t.Fatalf("columns = %v\nwant     %v", cols, want)
	}
	if m.verify == nil {
		t.Fatal("the step needs a shape check")
	}
	for _, stmt := range st.baseSchemaStmts() {
		if strings.Contains(stmt, "oauth_") {
			t.Fatalf("the frozen baseline declares the step's products: %s", stmt)
		}
	}
}

func TestOAuthStepShapeCheckRefusesAnotherShape(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	m := migration0029()
	if err := m.verify(st.poolExec()); err != nil {
		t.Fatalf("the real tables failed their own shape check: %v", err)
	}
	// A nullable token_hash would let a refresh token exist with no value to check.
	mustExec(t, st, `DROP TABLE oauth_refresh_tokens`)
	mustExec(t, st, `CREATE TABLE oauth_refresh_tokens(id INTEGER PRIMARY KEY AUTOINCREMENT, token_hash TEXT, account_token_id INTEGER NOT NULL,
		expires_at TEXT NOT NULL, rotated_at TEXT)`)
	mustExec(t, st, `CREATE UNIQUE INDEX idx_oauth_refresh_hash ON oauth_refresh_tokens(token_hash)`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a nullable token_hash was accepted")
	}
	// The hash index must be unique, and on token_hash.
	mustExec(t, st, `DROP TABLE oauth_refresh_tokens`)
	if err := m.up(st.poolExec()); err != nil {
		t.Fatal(err)
	}
	mustExec(t, st, `DROP INDEX idx_oauth_refresh_hash`)
	mustExec(t, st, `CREATE INDEX idx_oauth_refresh_hash ON oauth_refresh_tokens(token_hash)`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a non-unique hash index was accepted")
	}
	mustExec(t, st, `DROP INDEX idx_oauth_refresh_hash`)
	mustExec(t, st, `CREATE UNIQUE INDEX idx_oauth_refresh_hash ON oauth_refresh_tokens(account_token_id)`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a unique index over the wrong column was accepted")
	}
	// The client id is the key.
	mustExec(t, st, `DROP TABLE oauth_clients`)
	mustExec(t, st, `CREATE TABLE oauth_clients(id TEXT, name TEXT NOT NULL, redirect_uris TEXT NOT NULL, created_at TEXT NOT NULL, last_used_at TEXT)`)
	mustExec(t, st, `DROP INDEX idx_oauth_refresh_hash`)
	mustExec(t, st, `CREATE UNIQUE INDEX idx_oauth_refresh_hash ON oauth_refresh_tokens(token_hash)`)
	if err := m.verify(st.poolExec()); err == nil {
		t.Fatal("a client table with no primary key was accepted")
	}
}

func TestOAuthStepAppliesOnAStoreThatAlreadyHasRows(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	mustExec(t, st, `INSERT INTO users(username,password_hash,role) VALUES('rita','x','user')`)
	mustExec(t, st, `DROP TABLE oauth_refresh_tokens`)
	mustExec(t, st, `DROP TABLE oauth_clients`)
	mustExec(t, st, `DELETE FROM meta WHERE k='`+migrationLedgerKey("0029")+`'`)
	if err := st.verifyMigrationProducts(st.poolExec(), []migration{migration0029()}); err == nil {
		t.Fatal("the verifier accepted a store without the step's products")
	}
	if err := st.runMigrations(); err != nil {
		t.Fatal(err)
	}
	if !recorded(st, "0029") || !st.tableExists("oauth_clients") || !st.tableExists("oauth_refresh_tokens") {
		t.Fatal("0029 did not apply")
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM oauth_clients`) + scalar[int](t, st, `SELECT COUNT(*) FROM account_tokens`); n != 0 {
		t.Fatalf("the step wrote %d rows", n)
	}
	for i := 0; i < 2; i++ {
		if err := migration0029().up(st.poolExec()); err != nil {
			t.Fatalf("re-run %d: %v", i, err)
		}
	}
	if err := st.verifyMigrationProducts(st.poolExec(), []migration{migration0029()}); err != nil {
		t.Fatal(err)
	}
}

func TestOAuthBackupTakenBeforeTheStepRestoresCleanly(t *testing.T) {
	t.Parallel()
	src := newTestStore(t)
	dump := withoutSections(t, dumpOf(t, src), append(append([]string{}, migration0029().tables...), "user_preferences"), []string{"0029", "0030", "0031", "0032", "0033", "0034", "0035", "0036"})
	if bytes.Contains(dump, []byte("oauth_clients")) || bytes.Contains(dump, []byte(`"0029"`)) {
		t.Fatal("fixture still describes step 0029")
	}
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dump), true); err != nil {
		t.Fatalf("an older dump must restore: %v", err)
	}
	if !recorded(dst, "0029") || !dst.tableExists("oauth_clients") || !dst.tableExists("oauth_refresh_tokens") {
		t.Fatal("the restored database lost the step's products")
	}
}

// A restore ends every grant, and with it every refresh token: a backup cannot know which were revoked
// after it was taken.
func TestOAuthBackupRoundTripKeepsClientsAndEndsGrants(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	client, tok := e.connect("alice", "read")
	dump := dumpOf(t, e.s.st)
	for _, secret := range []string{tok.Access, tok.Refresh} {
		if bytes.Contains(dump, []byte(secret)) {
			t.Fatal("a backup holds a raw token")
		}
	}
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dump), true); err != nil {
		t.Fatal(err)
	}
	if c, err := dst.OAuthClientByID(client); err != nil || c == nil || c.Name != "Test Assistant" || len(c.RedirectURIs) != 1 {
		t.Fatalf("the client did not round-trip: %+v %v", c, err)
	}
	g, _ := dst.AccountTokenByHash(tokenDigest(tok.Access))
	if g == nil || g.Status(time.Now()) != "revoked" || g.RevokedBy != "restore" {
		t.Fatalf("the restored grant = %+v, want revoked by restore", g)
	}
	rt, err := dst.OAuthRefreshByHash(tokenDigest(tok.Refresh))
	if err != nil || rt == nil || rt.Grant.RevokedAt == "" {
		t.Fatalf("the restored refresh token must belong to a revoked grant: %+v %v", rt, err)
	}
}
