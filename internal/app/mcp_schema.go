package app

import (
	"fmt"
	"time"
)

// MCP access policy and account credentials (ADR 0050). Step 0027.

// MCP access levels an OU can grant (ADR 0050, "OU policy"). Ordered by what they allow: a credential's
// effective level is the lower of its own and its OU's.
const (
	mcpLevelOff     = "off"
	mcpLevelRead    = "read"
	mcpLevelAccount = "account"
)

// The longest credential lifetime is 1..365 days, or 0 for "no limit" (owner decision 2026-12-07); the
// Default OU's baseline is 90.
const (
	defaultMCPTokenMaxDays = 90
	mcpTokenMaxDaysCeiling = 365
	// mcpTokenNoLimit is the stored value of an OU whose credentials may be permanent. It is an explicit
	// value, not an absent one: it wins over an inherited bound like any other number.
	mcpTokenNoLimit = 0
)

// mcpNeverExpires is the expires_at of a permanent credential. The column is NOT NULL and the boot check
// verifies it, so "never" is a far-future instant, not an absent one. isNeverExpires is the only reader.
const mcpNeverExpires = "9999-12-31T23:59:59Z"

// isNeverExpires reports whether a stored expires_at is the permanent-credential sentinel.
func isNeverExpires(expiresAt string) bool { return expiresAt == mcpNeverExpires }

// effectiveMCPTokenExpiry is the instant a credential really stops working: its own expires_at, or
// created_at plus the OU's longest lifetime as it stands now, whichever is earlier. maxDays is the
// account's current effective bound (0 means no limit, so only expires_at applies). This is the one place
// the clamp lives, and it applies to personal tokens only (AccountToken.EffectiveExpiry checks the kind):
// every check of "is this personal token still valid", and the SQL twin mcpClampedSQL, follow it, so a
// later-lowered limit narrows existing tokens the way a lowered level does. OAuth grants are governed by
// their own sliding idle window instead, where 0 means the grant never idles out. A created_at that cannot
// be read yields the epoch (already ended): fail closed.
func effectiveMCPTokenExpiry(createdAt, expiresAt string, maxDays int) string {
	if maxDays <= mcpTokenNoLimit {
		return expiresAt
	}
	created, err := time.Parse(time.RFC3339, createdAt)
	if err != nil {
		return mcpInstant(time.Unix(0, 0))
	}
	capAt := mcpInstant(created.Add(time.Duration(maxDays) * 24 * time.Hour))
	if capAt < expiresAt {
		return capAt
	}
	return expiresAt
}

// Credential kinds. Only personal tokens exist until the OAuth phase; the column carries the kind so
// the later access tokens share one list, one revoke and one lookup.
const (
	mcpKindPersonal = "personal"
	mcpKindOAuth    = "oauth"
)

// mcpLevelRank orders the levels; an unknown value ranks as off, which is how a corrupt column fails
// closed.
func mcpLevelRank(level string) int {
	switch level {
	case mcpLevelRead:
		return 1
	case mcpLevelAccount:
		return 2
	}
	return 0
}

// normalizeMCPLevel reads a stored or presented level: anything outside the set is off.
func normalizeMCPLevel(level string) string {
	switch level {
	case mcpLevelRead, mcpLevelAccount:
		return level
	}
	return mcpLevelOff
}

// minMCPLevel is the lower of two levels.
func minMCPLevel(a, b string) string {
	if mcpLevelRank(a) <= mcpLevelRank(b) {
		return normalizeMCPLevel(a)
	}
	return normalizeMCPLevel(b)
}

// normalizeMCPTokenMaxDays is the one place a lifetime bound is read: 1..365 are values, 0 is "no limit",
// every other stored number is corrupt and reads as 1 day, never longer.
func normalizeMCPTokenMaxDays(n int) int {
	if n == mcpTokenNoLimit || (n >= 1 && n <= mcpTokenMaxDaysCeiling) {
		return n
	}
	return 1
}

// accountTokenColumns is the declared shape of account_tokens. The id type is the dialect's auto key and
// is checked separately; every other column is the same on both drivers.
var accountTokenColumns = []struct {
	name, typ string
	required  bool
}{
	{"username", "TEXT", true}, {"name", "TEXT", true}, {"kind", "TEXT", true},
	{"token_hash", "TEXT", true}, {"token_prefix", "TEXT", true}, {"level", "TEXT", true},
	{"client_id", "TEXT", false},
	{"created_at", "TEXT", true},
	// expires_at is required and never NULL: a permanent token stores the mcpNeverExpires sentinel (ADR 0050).
	{"expires_at", "TEXT", true},
	{"last_used_at", "TEXT", false}, {"last_used_ip", "TEXT", false},
	{"revoked_at", "TEXT", false}, {"revoked_by", "TEXT", false},
}

// migration0027 adds the MCP policy and account credentials (ADR 0050, data model approved by the owner on
// 2026-12-06): the account_tokens table with its two indexes, and two nullable OU policy columns. The base
// schema stays frozen, nothing is back-filled and every new policy column is NULL, which means "inherit", so
// applying the step changes nobody's access: the Default OU's baseline (off, 90 days) is written at boot and
// on restore by ensureDefaultMCPPolicy, not here, so an older dump still restores.
//
// Every statement is guarded, so a re-run after a crash between the DDL and the ledger row is a no-op.
func migration0027() migration {
	m := migration{
		id:      "0027",
		tables:  []string{"account_tokens"},
		indices: []string{"idx_account_tokens_hash", "idx_account_tokens_user"},
		restore: restoreRule{olderDumpOK: true},
		verify:  verifyAccountTokensShape,
	}
	m.columns = append(m.columns, colRef{"account_tokens", "id"})
	for _, c := range accountTokenColumns {
		m.columns = append(m.columns, colRef{"account_tokens", c.name})
	}
	m.columns = append(m.columns, colRef{"user_groups", "mcp_access"}, colRef{"user_groups", "mcp_token_max_days"})
	m.up = func(e migExec) error {
		for _, q := range []string{
			`CREATE TABLE IF NOT EXISTS account_tokens(
				id ` + e.s.pkAuto() + `,
				username TEXT NOT NULL,
				name TEXT NOT NULL,
				kind TEXT NOT NULL,
				token_hash TEXT NOT NULL,
				token_prefix TEXT NOT NULL,
				level TEXT NOT NULL,
				client_id TEXT,
				created_at TEXT NOT NULL,
				expires_at TEXT NOT NULL,
				last_used_at TEXT,
				last_used_ip TEXT,
				revoked_at TEXT,
				revoked_by TEXT)`,
			`CREATE UNIQUE INDEX IF NOT EXISTS idx_account_tokens_hash ON account_tokens(token_hash)`,
			`CREATE INDEX IF NOT EXISTS idx_account_tokens_user ON account_tokens(username, revoked_at)`,
		} {
			if _, err := e.exec(q); err != nil {
				return err
			}
		}
		for _, c := range []struct{ name, typ string }{{"mcp_access", "TEXT"}, {"mcp_token_max_days", "INTEGER"}} {
			if e.columnExists("user_groups", c.name) {
				continue
			}
			if _, err := e.exec(`ALTER TABLE user_groups ADD COLUMN ` + c.name + ` ` + c.typ); err != nil {
				return fmt.Errorf("add user_groups.%s: %w", c.name, err)
			}
		}
		return nil
	}
	return m
}

// verifyAccountTokensShape checks what the declared names cannot say: column types, which columns are
// nullable, the identity key and that the token index is unique. CREATE TABLE IF NOT EXISTS would leave a
// table of another shape alone and the step would record itself over it; a nullable expires_at would allow
// a credential with no end, and a non-unique token index would let two credentials answer to one token.
func verifyAccountTokensShape(e migExec) error {
	query := `SELECT name,UPPER(type),"notnull",pk FROM pragma_table_info('account_tokens')`
	idType := "INTEGER"
	if e.s.driver == "postgres" {
		idType = "BIGINT"
		query = `SELECT c.column_name,UPPER(c.data_type),CASE WHEN c.is_nullable='NO' THEN 1 ELSE 0 END,
			COALESCE((SELECT k.ordinal_position FROM information_schema.table_constraints t
			JOIN information_schema.key_column_usage k ON k.constraint_name=t.constraint_name
			AND k.table_schema=t.table_schema AND k.table_name=t.table_name
			WHERE t.table_schema='public' AND t.table_name=c.table_name
			AND t.constraint_type='PRIMARY KEY' AND k.column_name=c.column_name),0)
			FROM information_schema.columns c WHERE c.table_schema='public' AND c.table_name='account_tokens'`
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
	for _, c := range accountTokenColumns {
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
				return fmt.Errorf("account_tokens.id is %s (key %d), want a %s primary key", typ, key, idType)
			}
			continue
		}
		w, declared := want[name]
		if !declared {
			continue // a superset is tolerated, like the base shape check
		}
		if typ != w.typ {
			return fmt.Errorf("account_tokens.%s is %s, want %s", name, typ, w.typ)
		}
		if (required != 0) != w.required {
			return fmt.Errorf("account_tokens.%s has the wrong nullability (NOT NULL=%v, want %v)", name, required != 0, w.required)
		}
		if key != 0 {
			return fmt.Errorf("account_tokens has an incompatible identity key (column %s)", name)
		}
		delete(want, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for name := range want {
		return fmt.Errorf("account_tokens.%s is missing", name)
	}
	unique := `SELECT COUNT(*) FROM pragma_index_list('account_tokens') l
		WHERE l.name='idx_account_tokens_hash' AND l."unique"=1
		AND (SELECT COUNT(*) FROM pragma_index_info('idx_account_tokens_hash'))=1
		AND (SELECT name FROM pragma_index_info('idx_account_tokens_hash'))='token_hash'`
	if e.s.driver == "postgres" {
		unique = `SELECT COUNT(*) FROM pg_indexes WHERE schemaname='public' AND tablename='account_tokens'
			AND indexname='idx_account_tokens_hash' AND indexdef LIKE 'CREATE UNIQUE INDEX%' AND indexdef LIKE '%(token_hash)%'`
	}
	var n int
	if err := e.queryRow(unique).Scan(&n); err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("idx_account_tokens_hash is not a unique index on token_hash")
	}
	return nil
}

// EnsureDefaultMCPPolicy gives the Default OU, the root of inheritance, a concrete value for each MCP
// policy column (off / 90 / both). It fills NULLs only and never overwrites an administrator's decision. Like the
// export and share policies it runs at boot and at the end of a restore rather than in step 0027, so an
// older dump can still be restored.
func (s *Store) EnsureDefaultMCPPolicy() error {
	return ensureDefaultMCPPolicy(s.poolExec())
}

func ensureDefaultMCPPolicy(e migExec) error {
	_, err := e.exec(`UPDATE user_groups SET
		mcp_access=COALESCE(mcp_access,?),
		mcp_token_max_days=COALESCE(mcp_token_max_days,?),
		mcp_auth_methods=COALESCE(mcp_auth_methods,?),
		api_access=COALESCE(api_access,?)
		WHERE is_default=1 AND (mcp_access IS NULL OR mcp_token_max_days IS NULL OR mcp_auth_methods IS NULL OR api_access IS NULL)`,
		mcpLevelOff, defaultMCPTokenMaxDays, mcpAuthBoth, mcpLevelOff)
	return err
}
