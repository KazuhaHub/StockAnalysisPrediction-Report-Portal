package app

import (
	"fmt"
	"strings"
)

// Migration 0034 (ADR 0054): the credential grants of the one permission model.
//
// Four nullable TEXT columns and nothing else. api_tokens.scopes holds the canonical grant of a machine
// token; account_tokens.scopes holds the grant a personal token or an OAuth consent chose;
// account_tokens.surfaces holds where an account token may be used (mcp, api or mcp,api; NULL is mcp only,
// which is what every existing token was); user_groups.api_access is an OU's level for account tokens on
// /api/v1, beside mcp_access for /mcp (NULL inherits, the root default is off). Neither new column is
// back-filled: NULL is the intended meaning. NULL on an
// account credential means "no narrowing", which is what every existing one has, so nothing is back-filled
// there. For api_tokens the step does back-fill from `scope` with the table of ADR 0054 section 5, inside
// its own transaction.
//
// The step is restorable from an older dump (olderDumpOK) although it writes data, because the back-fill
// is a convenience and not a requirement: a machine token whose scopes is NULL is read through its legacy
// `scope` by the same table (machineGrantOf), so an old dump restored over this build behaves exactly as
// one that went through the step.
//
// `scope` is kept. A token created after this step writes scope = 'custom' (scopeCustom), a value no
// older binary maps to anything, so an older binary restored over this database refuses the token (fail
// closed) instead of guessing what it may do. Dropping `scope` is a later baseline decision.

const (
	tokenScopesColumn = "scopes"
	// tokenSurfacesColumn is account_tokens.surfaces; apiAccessColumn is user_groups.api_access.
	tokenSurfacesColumn = "surfaces"
	apiAccessColumn     = "api_access"
	// scopeCustom is what api_tokens.scope holds for a token created under the grant model.
	scopeCustom = "custom"
)

func migration0034() migration {
	m := migration{
		id:      "0034",
		restore: restoreRule{olderDumpOK: true},
		verify:  verifyGrantColumns,
	}
	m.columns = append(m.columns, grantColumns...)
	m.up = func(e migExec) error {
		for _, c := range grantColumns {
			if e.columnExists(c.table, c.name) {
				continue
			}
			if _, err := e.exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.name + ` TEXT`); err != nil {
				return fmt.Errorf("add %s.%s: %w", c.table, c.name, err)
			}
		}
		// The three values the column ever held. Only rows not yet carrying a grant are touched, so a re-run
		// after a crash between this and the ledger row changes nothing.
		for legacy, list := range legacyMachineScopes {
			g, err := parseScopeList(list)
			if err != nil {
				return err
			}
			if _, err := e.exec(`UPDATE api_tokens SET scopes=? WHERE scope=? AND scopes IS NULL`, g.String(), legacy); err != nil {
				return fmt.Errorf("back-fill api_tokens.scopes for %q: %w", legacy, err)
			}
		}
		// A notification service token (notify:<name>) is a publisher identity, not an API grant: it holds
		// no scope of the machine API, and the publisher still reads its name from `scope`.
		if _, err := e.exec(`UPDATE api_tokens SET scopes='' WHERE scope LIKE 'notify:%' AND scopes IS NULL`); err != nil {
			return fmt.Errorf("back-fill api_tokens.scopes for notification tokens: %w", err)
		}
		return nil
	}
	return m
}

// grantColumns is every column step 0034 adds. All are nullable TEXT.
var grantColumns = []colRef{
	{"api_tokens", tokenScopesColumn}, {"account_tokens", tokenScopesColumn},
	{"account_tokens", tokenSurfacesColumn}, {"user_groups", apiAccessColumn},
}

// verifyGrantColumns checks what the declared names cannot say: every column is TEXT and nullable. A NOT
// NULL column would refuse every credential or OU written by a path that names no value.
func verifyGrantColumns(e migExec) error {
	for _, c := range grantColumns {
		table, column := c.table, c.name
		query := `SELECT UPPER(type),"notnull" FROM pragma_table_info('` + table + `') WHERE name=?`
		if e.s.driver == "postgres" {
			query = `SELECT UPPER(data_type),CASE WHEN is_nullable='NO' THEN 1 ELSE 0 END FROM information_schema.columns
				WHERE table_schema='public' AND table_name='` + table + `' AND column_name=?`
		}
		var typ string
		var required int
		if err := e.queryRow(query, column).Scan(&typ, &required); err != nil {
			return fmt.Errorf("%s.%s is missing: %w", table, column, err)
		}
		if typ != "TEXT" {
			return fmt.Errorf("%s.%s is %s, want TEXT", table, column, typ)
		}
		if required != 0 {
			return fmt.Errorf("%s.%s must be nullable: NULL is a meaning of its own", table, column)
		}
	}
	return nil
}

// machineGrantOf is the grant of an api_tokens row: its stored scopes when it has them, otherwise the
// legacy `scope` mapped through the table. A value that parses to nothing known is an empty grant, never a
// wider one.
func machineGrantOf(scope string, scopes *string) scopeGrant {
	if scopes != nil {
		g, err := parseScopes(*scopes)
		if err != nil {
			return scopeGrant{}
		}
		return g
	}
	if strings.HasPrefix(scope, "notify:") {
		return scopeGrant{}
	}
	if g, ok := legacyMachineGrant(scope); ok {
		return g
	}
	return scopeGrant{}
}
