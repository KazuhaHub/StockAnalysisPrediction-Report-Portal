package app

import (
	"fmt"
	"strings"
)

// Migration 0034 (ADR 0054): the credential grants of the one permission model.
//
// Two nullable TEXT columns and nothing else. api_tokens.scopes holds the canonical grant of a machine
// token; account_tokens.scopes holds the grant a personal token or an OAuth consent chose. NULL on an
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
	// scopeCustom is what api_tokens.scope holds for a token created under the grant model.
	scopeCustom = "custom"
)

func migration0034() migration {
	m := migration{
		id:      "0034",
		restore: restoreRule{olderDumpOK: true},
		verify:  verifyTokenScopesColumns,
	}
	m.columns = append(m.columns, colRef{"api_tokens", tokenScopesColumn}, colRef{"account_tokens", tokenScopesColumn})
	m.up = func(e migExec) error {
		for _, table := range []string{"api_tokens", "account_tokens"} {
			if e.columnExists(table, tokenScopesColumn) {
				continue
			}
			if _, err := e.exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + tokenScopesColumn + ` TEXT`); err != nil {
				return fmt.Errorf("add %s.%s: %w", table, tokenScopesColumn, err)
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

// verifyTokenScopesColumns checks what the declared names cannot say: both columns are TEXT and nullable.
// A NOT NULL column would refuse every credential written by a path that names no grant.
func verifyTokenScopesColumns(e migExec) error {
	for _, table := range []string{"api_tokens", "account_tokens"} {
		query := `SELECT UPPER(type),"notnull" FROM pragma_table_info('` + table + `') WHERE name=?`
		if e.s.driver == "postgres" {
			query = `SELECT UPPER(data_type),CASE WHEN is_nullable='NO' THEN 1 ELSE 0 END FROM information_schema.columns
				WHERE table_schema='public' AND table_name='` + table + `' AND column_name=?`
		}
		var typ string
		var required int
		if err := e.queryRow(query, tokenScopesColumn).Scan(&typ, &required); err != nil {
			return fmt.Errorf("%s.%s is missing: %w", table, tokenScopesColumn, err)
		}
		if typ != "TEXT" {
			return fmt.Errorf("%s.%s is %s, want TEXT", table, tokenScopesColumn, typ)
		}
		if required != 0 {
			return fmt.Errorf("%s.%s must be nullable: NULL means no grant is stored", table, tokenScopesColumn)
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
