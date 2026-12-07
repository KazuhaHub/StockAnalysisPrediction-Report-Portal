package app

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// The share link store (ADR 0049). It deals in token HASHES only: the caller hashes the token before
// anything here sees it, and a value that is not a lowercase hex SHA-256 is refused, so a raw token
// that reaches this layer by mistake is rejected rather than written to disk.
//
// Instants are RFC 3339 UTC text, the form audit_log.at uses, so they compare correctly as text on
// both drivers. nowStr, the local civil time, is not used. Every method that reads the clock takes it
// as a parameter, so a test needs no sleep.
//
// Revocation is final: revoked_at is only ever set from NULL, and no method here clears it.

// ShareResource is what a link points at. It is a closed enum with one member; an unknown value is
// never served.
type ShareResource string

const ShareResourceReport ShareResource = "report"

func (r ShareResource) valid() bool { return r == ShareResourceReport }

var (
	errShareNotFound  = errors.New("share not found")
	errShareLive      = errors.New("share is live")
	errShareTokenHash = errors.New("share token hash must be 64 lowercase hex characters")
	errShareResource  = errors.New("share resource type is not supported")
)

// Share is one stored link. The token hash is not part of it: nothing that serialises a Share can then
// leak it, and a caller that looked a link up by hash already holds the hash.
type Share struct {
	ID           int64
	ResourceType ShareResource
	ResourceID   int64
	CreatedBy    string
	CreatedAt    string
	ExpiresAt    *string // nil: the link has no expiry
	RevokedAt    *string // nil: not revoked
	PasscodeHash *string `json:"-"` // nil: no passcode
	Views        int64
	LastOpenedAt *string
}

// NewShare is a link to create. TokenHash is the hex SHA-256 of the token; PasscodeHash, when set, is a
// bcrypt hash. ExpiresAt nil makes a link without an expiry, which the caller must have authorised.
type NewShare struct {
	TokenHash    string
	ResourceType ShareResource
	ResourceID   int64
	CreatedBy    string
	ExpiresAt    *time.Time
	PasscodeHash string
	// SealPasscode returns the sealed copy of the passcode for the new row (ADR 0049, amendment). The
	// seal is bound to the row's id, which exists only once the row does, so it is called inside the
	// insert's transaction with that id: an error rolls the insert back and no link is made. Nil stores
	// the hash alone, which the API never does.
	SealPasscode func(id int64) (string, error)
}

const shareCols = `id,resource_type,resource_id,created_by,created_at,expires_at,revoked_at,passcode_hash,views,last_opened_at`

// shareInstant is the one spelling of an instant in this table.
func shareInstant(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func shareInstantPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return shareInstant(*t)
}

func validShareTokenHash(h string) bool {
	if len(h) != 64 {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func nullPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

func scanShare(scan func(...any) error) (*Share, error) {
	var sh Share
	var rt string
	var exp, rev, pass, opened sql.NullString
	if err := scan(&sh.ID, &rt, &sh.ResourceID, &sh.CreatedBy, &sh.CreatedAt, &exp, &rev, &pass, &sh.Views, &opened); err != nil {
		return nil, err
	}
	sh.ResourceType = ShareResource(rt)
	sh.ExpiresAt, sh.RevokedAt, sh.PasscodeHash, sh.LastOpenedAt = nullPtr(exp), nullPtr(rev), nullPtr(pass), nullPtr(opened)
	return &sh, nil
}

// CreateShare inserts a link and returns its id. now is the creation instant.
func (s *Store) CreateShare(n NewShare, now time.Time) (int64, error) {
	if !validShareTokenHash(n.TokenHash) {
		return 0, errShareTokenHash
	}
	if !n.ResourceType.valid() {
		return 0, errShareResource
	}
	if n.CreatedBy == "" {
		return 0, errors.New("share needs a creator")
	}
	var pass any
	if n.PasscodeHash != "" {
		pass = n.PasscodeHash
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id, err := s.insertIDTx(tx, s.bind(`INSERT INTO shares(token_hash,resource_type,resource_id,created_by,created_at,expires_at,passcode_hash)
		VALUES(?,?,?,?,?,?,?)`), n.TokenHash, string(n.ResourceType), n.ResourceID, n.CreatedBy, shareInstant(now),
		shareInstantPtr(n.ExpiresAt), pass)
	if err != nil {
		return 0, err
	}
	if n.PasscodeHash != "" && n.SealPasscode != nil {
		sealed, err := n.SealPasscode(id)
		if err != nil {
			return 0, fmt.Errorf("seal the passcode: %w", err)
		}
		if _, err := tx.Exec(s.bind(`UPDATE shares SET passcode_sealed=? WHERE id=?`), sealed, id); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

// SharePasscodeSealed reads the sealed passcode of one live link. A revoked link answers errShareNotFound
// in the same statement, so a revoke that lands between the caller's check and this read cannot leak the
// value. sealed is nil for a link without one: no
// passcode at all, or a passcode set before step 0028. hasHash says which of the two it is. The sealed
// value is read on its own, never as part of Share, so no list or row type can carry it by accident.
func (s *Store) SharePasscodeSealed(id int64) (sealed *string, hasHash bool, err error) {
	var hash, seal sql.NullString
	err = s.queryRow(`SELECT passcode_hash,passcode_sealed FROM shares WHERE id=? AND revoked_at IS NULL`, id).Scan(&hash, &seal)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, errShareNotFound
	}
	if err != nil {
		return nil, false, err
	}
	return nullPtr(seal), hash.Valid, nil
}

// ShareByTokenHash is the one indexed read an open starts with. A hash that matches no row is
// errShareNotFound.
func (s *Store) ShareByTokenHash(hash string) (*Share, error) {
	sh, err := scanShare(s.queryRow(`SELECT `+shareCols+` FROM shares WHERE token_hash=?`, hash).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errShareNotFound
	}
	return sh, err
}

func (s *Store) ShareByID(id int64) (*Share, error) {
	sh, err := scanShare(s.queryRow(`SELECT `+shareCols+` FROM shares WHERE id=?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errShareNotFound
	}
	return sh, err
}

func (s *Store) listShares(where string, args ...any) ([]Share, error) {
	rows, err := s.query(`SELECT `+shareCols+` FROM shares WHERE `+where+` ORDER BY created_at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Share
	for rows.Next() {
		sh, err := scanShare(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *sh)
	}
	return out, rows.Err()
}

// SharesByCreator lists one account's links, newest first.
func (s *Store) SharesByCreator(username string) ([]Share, error) {
	return s.listShares(`created_by=?`, username)
}

// SharesByResource lists every link to one resource, newest first.
func (s *Store) SharesByResource(rt ShareResource, id int64) ([]Share, error) {
	return s.listShares(`resource_type=? AND resource_id=?`, string(rt), id)
}

// SetShareExpiry replaces the expiry; nil removes it. It reports whether a row changed. A revoked link
// is never edited, so extending cannot revive one: revocation is final.
func (s *Store) SetShareExpiry(id int64, expires *time.Time) (bool, error) {
	return s.editShare(`UPDATE shares SET expires_at=? WHERE id=? AND revoked_at IS NULL`, shareInstantPtr(expires), id)
}

// SetSharePasscode stores a bcrypt hash. Removing a passcode is ClearSharePasscode, so an empty hash can
// never be written by accident. The sealed copy of the old passcode is dropped with it: it would show a
// passcode that no longer opens the link.
func (s *Store) SetSharePasscode(id int64, hash string) (bool, error) {
	if hash == "" {
		return false, errors.New("an empty passcode hash cannot be stored")
	}
	return s.editShare(`UPDATE shares SET passcode_hash=?,passcode_sealed=NULL WHERE id=? AND revoked_at IS NULL`, hash, id)
}

func (s *Store) ClearSharePasscode(id int64) (bool, error) {
	return s.editShare(`UPDATE shares SET passcode_hash=NULL,passcode_sealed=NULL WHERE id=? AND revoked_at IS NULL`, id)
}

func (s *Store) editShare(q string, args ...any) (bool, error) {
	res, err := s.exec(q, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RevokeShare sets revoked_at, and only while it is NULL: a second revoke changes nothing and reports
// false, and the first instant stays. It revokes an expired link as well, which could still be extended.
func (s *Store) RevokeShare(id int64, now time.Time) (bool, error) {
	return s.editShare(`UPDATE shares SET revoked_at=?,passcode_sealed=NULL WHERE id=? AND revoked_at IS NULL`, shareInstant(now), id)
}

// shareLiveAt is the Go form of the live rule; shareLiveSQL is the same rule in SQL, and the two must
// agree. A link is live when it is not revoked and has no expiry or one in the future.
func shareLiveAt(sh *Share, now time.Time) bool {
	return sh.RevokedAt == nil && (sh.ExpiresAt == nil || *sh.ExpiresAt > shareInstant(now))
}

const shareLiveSQL = `revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`

// shareEndedSQL is the negation of shareLiveSQL, for a statement that must only touch an ended link.
const shareEndedSQL = `(revoked_at IS NOT NULL OR (expires_at IS NOT NULL AND expires_at <= ?))`

// DeleteShare removes one ended link, reporting whether a row was removed. A live link is refused with
// errShareLive: stopping a link has one way, revoking.
func (s *Store) DeleteShare(id int64, now time.Time) (bool, error) {
	n, err := s.DeleteShares([]int64{id}, now)
	if errors.Is(err, errShareNotFound) {
		return false, nil
	}
	return n > 0, err
}

func uniqueShareIDs(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// shareOnTx reads one link inside a transaction.
func (s *Store) shareOnTx(tx *sql.Tx, id int64) (*Share, error) {
	sh, err := scanShare(tx.QueryRow(s.bind(`SELECT `+shareCols+` FROM shares WHERE id=?`), id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %d", errShareNotFound, id)
	}
	return sh, err
}

// RevokeShares revokes the live links among ids in one transaction. A link that has already ended is
// skipped and counted; an id with no row fails the whole call with errShareNotFound and changes
// nothing. It returns the ids it changed, so the caller can write one audit row each.
func (s *Store) RevokeShares(ids []int64, now time.Time) (changed []int64, skipped int, err error) {
	ids = uniqueShareIDs(ids)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	for _, id := range ids {
		sh, err := s.shareOnTx(tx, id)
		if err != nil {
			return nil, 0, err
		}
		if !shareLiveAt(sh, now) {
			skipped++
			continue
		}
		res, err := tx.Exec(s.bind(`UPDATE shares SET revoked_at=?,passcode_sealed=NULL WHERE id=? AND revoked_at IS NULL`), shareInstant(now), id)
		if err != nil {
			return nil, 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = append(changed, id)
		} else {
			skipped++
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	return changed, skipped, nil
}

// DeleteShares removes ended links in one transaction and returns how many it removed. An id with no
// row fails the call with errShareNotFound, and a live link with errShareLive; either way nothing is
// removed.
func (s *Store) DeleteShares(ids []int64, now time.Time) (int, error) {
	ids = uniqueShareIDs(ids)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for _, id := range ids {
		sh, err := s.shareOnTx(tx, id)
		if err != nil {
			return 0, err
		}
		if shareLiveAt(sh, now) {
			return 0, fmt.Errorf("%w: %d", errShareLive, id)
		}
	}
	// The ended condition is repeated in the DELETE itself. The check above reads the row without
	// locking it, so on PostgreSQL another connection could extend the link between the read and the
	// delete; a statement that matched no row means exactly that, and the whole call is refused.
	n := 0
	for _, id := range ids {
		res, err := tx.Exec(s.bind(`DELETE FROM shares WHERE id=? AND `+shareEndedSQL), id, shareInstant(now))
		if err != nil {
			return 0, err
		}
		c, _ := res.RowsAffected()
		if c == 0 {
			return 0, fmt.Errorf("%w: %d", errShareLive, id)
		}
		n += int(c)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// RecordShareOpen counts one served open and stamps its instant.
func (s *Store) RecordShareOpen(id int64, now time.Time) error {
	_, err := s.exec(`UPDATE shares SET views=views+1, last_opened_at=? WHERE id=?`, shareInstant(now), id)
	return err
}

// CountLiveShares counts an account's links that are not revoked and have no expiry or one in the
// future. A link without an expiry counts: the cap is on what is out there, not on what will lapse.
func (s *Store) CountLiveShares(username string, now time.Time) (int, error) {
	var n int
	err := s.queryRow(`SELECT COUNT(*) FROM shares WHERE created_by=? AND `+shareLiveSQL, username, shareInstant(now)).Scan(&n)
	return n, err
}

// PurgeEndedShares deletes links that ended more than retentionDays days before now: revoked or expired,
// whichever came first. A link with a NULL expiry has only ever ended by being revoked, so it is kept
// until then. A retention below one day is refused: it would delete a link the moment it ended.
func (s *Store) PurgeEndedShares(retentionDays int, now time.Time) (int64, error) {
	if retentionDays < 1 {
		return 0, fmt.Errorf("share retention of %d days is not valid", retentionDays)
	}
	cutoff := shareInstant(now.AddDate(0, 0, -retentionDays))
	res, err := s.exec(`DELETE FROM shares WHERE (revoked_at IS NOT NULL AND revoked_at < ?) OR (expires_at IS NOT NULL AND expires_at < ?)`, cutoff, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// revokeSharesOnRestore runs on the restore's transaction and nowhere else. A backup cannot know which
// of its links were revoked afterwards, and the audit rows that would say so are replaced by the
// restore as well, so every link that is not already revoked is revoked, expired ones included since an
// expired link can be extended. Each gets a share.revoke audit row saying so (ADR 0049).
func revokeSharesOnRestore(e migExec) error {
	rows, err := e.query(`SELECT id FROM shares WHERE revoked_at IS NULL ORDER BY id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	// Each link is revoked by id, not by one blanket UPDATE, so the rows revoked are exactly the rows
	// audited even if another connection commits a link while the restore runs.
	now := shareInstant(time.Now())
	for _, id := range ids {
		if _, err := e.exec(`UPDATE shares SET revoked_at=?,passcode_sealed=NULL WHERE id=? AND revoked_at IS NULL`, now, id); err != nil {
			return fmt.Errorf("revoke the restored share link %d: %w", id, err)
		}
		if _, err := e.exec(`INSERT INTO audit_log(at,actor,actor_ou,action,target_type,target_id,detail,ip)
			VALUES(?,?,?,?,?,?,?,?)`, now, "system", 0, AuditShareRevoke, "share", strconv.FormatInt(id, 10), `{"by":"restore"}`, ""); err != nil {
			return fmt.Errorf("audit the restored share link %d: %w", id, err)
		}
	}
	return nil
}
