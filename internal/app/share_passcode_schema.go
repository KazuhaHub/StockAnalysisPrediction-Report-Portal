package app

import "fmt"

// Step 0028 (ADR 0049, amendment): the sealed copy of a share link's passcode.
//
// A passcode is a convenience gate in front of a link, not a credential, so whoever may manage the link
// can read it back later. The visitor's check still runs against the bcrypt passcode_hash; this column
// only feeds the "view passcode" action. It holds the passcode sealed under the keyring (sealSecret,
// bound to the row by its id), never the passcode itself.

// sharePasscodeSealedColumn is the one column the step adds.
const sharePasscodeSealedColumn = "passcode_sealed"

// migration0028 adds shares.passcode_sealed, nullable and written by nothing here: a link made before
// the step has a hash and no sealed value, which the API reports as unrecoverable until a new passcode is
// set. The base schema stays frozen and nothing is back-filled, so an older dump restores as is.
//
// The statement is guarded, so a re-run after a crash between the DDL and the ledger row is a no-op.
func migration0028() migration {
	m := migration{
		id:      "0028",
		restore: restoreRule{olderDumpOK: true},
		verify:  verifySharePasscodeSealed,
	}
	m.columns = append(m.columns, colRef{"shares", sharePasscodeSealedColumn})
	m.up = func(e migExec) error {
		if e.columnExists("shares", sharePasscodeSealedColumn) {
			return nil
		}
		if _, err := e.exec(`ALTER TABLE shares ADD COLUMN ` + sharePasscodeSealedColumn + ` TEXT`); err != nil {
			return fmt.Errorf("add shares.%s: %w", sharePasscodeSealedColumn, err)
		}
		return nil
	}
	return m
}

// verifySharePasscodeSealed checks what the declared name cannot say: that the column is TEXT and
// nullable. A NOT NULL column would make a link without a passcode impossible to insert.
func verifySharePasscodeSealed(e migExec) error {
	query := `SELECT UPPER(type),"notnull" FROM pragma_table_info('shares') WHERE name=?`
	if e.s.driver == "postgres" {
		query = `SELECT UPPER(data_type),CASE WHEN is_nullable='NO' THEN 1 ELSE 0 END FROM information_schema.columns
			WHERE table_schema='public' AND table_name='shares' AND column_name=?`
	}
	var typ string
	var required int
	if err := e.queryRow(query, sharePasscodeSealedColumn).Scan(&typ, &required); err != nil {
		return fmt.Errorf("shares.%s is missing: %w", sharePasscodeSealedColumn, err)
	}
	if typ != "TEXT" {
		return fmt.Errorf("shares.%s is %s, want TEXT", sharePasscodeSealedColumn, typ)
	}
	if required != 0 {
		return fmt.Errorf("shares.%s must be nullable: a link without a passcode stores NULL", sharePasscodeSealedColumn)
	}
	return nil
}
