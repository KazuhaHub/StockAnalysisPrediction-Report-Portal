package app

import "fmt"

// Step 0030 (ADR 0050, amendment): the sign-in methods an OU lets MCP clients use.

// The values of user_groups.mcp_auth_methods. mcpAuthNone is never stored by the API: it is what a corrupt
// stored value reads as, so a damaged column fails closed instead of inheriting something broader.
const (
	mcpAuthToken = "token"
	mcpAuthOAuth = "oauth"
	mcpAuthBoth  = "both"
	mcpAuthNone  = "none"
)

// mcpAuthMethodsColumn is the one column the step adds.
const mcpAuthMethodsColumn = "mcp_auth_methods"

// normalizeMCPAuthMethods reads a stored or presented value: anything outside token, oauth and both is none.
func normalizeMCPAuthMethods(v string) string {
	switch v {
	case mcpAuthToken, mcpAuthOAuth, mcpAuthBoth:
		return v
	}
	return mcpAuthNone
}

// mcpMethodAllowed reports whether a credential of the given kind may be used under a unit's methods. An
// unknown kind or value is refused.
func mcpMethodAllowed(methods, kind string) bool {
	switch normalizeMCPAuthMethods(methods) {
	case mcpAuthBoth:
		return kind == mcpKindPersonal || kind == mcpKindOAuth
	case mcpAuthToken:
		return kind == mcpKindPersonal
	case mcpAuthOAuth:
		return kind == mcpKindOAuth
	}
	return false
}

// migration0030 adds user_groups.mcp_auth_methods, nullable and written by nothing here: NULL means
// "inherit", and the Default OU's baseline (both) is written at boot and on restore by
// ensureDefaultMCPPolicy, so applying the step changes nobody's access and an older dump restores as is.
// The statement is guarded, so a re-run after a crash between the DDL and the ledger row is a no-op.
func migration0030() migration {
	m := migration{
		id:      "0030",
		restore: restoreRule{olderDumpOK: true},
		verify:  verifyMCPAuthMethodsColumn,
	}
	m.columns = append(m.columns, colRef{"user_groups", mcpAuthMethodsColumn})
	m.up = func(e migExec) error {
		if e.columnExists("user_groups", mcpAuthMethodsColumn) {
			return nil
		}
		if _, err := e.exec(`ALTER TABLE user_groups ADD COLUMN ` + mcpAuthMethodsColumn + ` TEXT`); err != nil {
			return fmt.Errorf("add user_groups.%s: %w", mcpAuthMethodsColumn, err)
		}
		return nil
	}
	return m
}

// verifyMCPAuthMethodsColumn checks what the declared name cannot say: that the column is TEXT and
// nullable. A NOT NULL column would make every existing unit unreadable.
func verifyMCPAuthMethodsColumn(e migExec) error {
	query := `SELECT UPPER(type),"notnull" FROM pragma_table_info('user_groups') WHERE name=?`
	if e.s.driver == "postgres" {
		query = `SELECT UPPER(data_type),CASE WHEN is_nullable='NO' THEN 1 ELSE 0 END FROM information_schema.columns
			WHERE table_schema='public' AND table_name='user_groups' AND column_name=?`
	}
	var typ string
	var required int
	if err := e.queryRow(query, mcpAuthMethodsColumn).Scan(&typ, &required); err != nil {
		return fmt.Errorf("user_groups.%s is missing: %w", mcpAuthMethodsColumn, err)
	}
	if typ != "TEXT" {
		return fmt.Errorf("user_groups.%s is %s, want TEXT", mcpAuthMethodsColumn, typ)
	}
	if required != 0 {
		return fmt.Errorf("user_groups.%s must be nullable: NULL inherits", mcpAuthMethodsColumn)
	}
	return nil
}
