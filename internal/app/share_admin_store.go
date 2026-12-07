package app

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// Store reads behind the administrator's share console (ADR 0049). The write paths are the ones in
// share_store.go; this file only adds the filtered, paged list and two counts.

// shareAdminFilter is every filter of the console's list. A zero field filters nothing. The date
// bounds are RFC 3339 UTC instants, from inclusive and to exclusive, already converted from the panel
// timezone by the caller, so they compare as text exactly as the stored instants do.
type shareAdminFilter struct {
	ID       int64 // one link by id, for the detail read
	Q        string
	State    string // live | ended | all ("" is all)
	OUs      []int64
	OUFilter bool // OUs is meaningful (an empty list then matches nothing)
	// WithUnassigned adds accounts that belong to no OU, which sit in the Default OU.
	WithUnassigned bool
	Sharer         string
	ReportID       int64
	Passcode       string // yes | no
	Opened         string // never | yes
	NoExpiry       bool

	CreatedFrom, CreatedTo string
	ExpiresFrom, ExpiresTo string
	OpenedFrom, OpenedTo   string

	Sort     string // created | expires | opened | last_opened, optionally prefixed by -
	Page     int
	PageSize int
}

// shareAdminRec is one listed link and what the list joins to it.
type shareAdminRec struct {
	Share
	SharerName string
	GroupID    int64
}

func shareQualifiedCols(p string) string {
	cols := strings.Split(shareCols, ",")
	for i, c := range cols {
		cols[i] = p + c
	}
	return strings.Join(cols, ",")
}

func shareLiveCond(p string) string {
	return p + `revoked_at IS NULL AND (` + p + `expires_at IS NULL OR ` + p + `expires_at > ?)`
}

func shareEndedCond(p string) string {
	return `(` + p + `revoked_at IS NOT NULL OR (` + p + `expires_at IS NOT NULL AND ` + p + `expires_at <= ?))`
}

// shareOrderBy is the ORDER BY of a sort key. A link without an expiry (or never opened) sorts after
// every dated one in both directions. The drivers place NULL differently by default (SQLite first
// ascending, PostgreSQL last), so the order is spelled out in the query and does not depend on either.
func shareOrderBy(sort string) (string, bool) {
	desc := strings.HasPrefix(sort, "-")
	key := strings.TrimPrefix(sort, "-")
	dir := " ASC"
	if desc {
		dir = " DESC"
	}
	switch key {
	case "", "created":
		if sort == "" {
			dir = " DESC"
		}
		return "sh.created_at" + dir + ", sh.id" + dir, true
	case "expires":
		return "CASE WHEN sh.expires_at IS NULL THEN 1 ELSE 0 END, sh.expires_at" + dir + ", sh.id DESC", true
	case "opened":
		return "sh.views" + dir + ", sh.id DESC", true
	case "last_opened":
		return "CASE WHEN sh.last_opened_at IS NULL THEN 1 ELSE 0 END, sh.last_opened_at" + dir + ", sh.id DESC", true
	}
	return "", false
}

func (s *Store) shareAdminWhere(f shareAdminFilter, now time.Time) (string, []any) {
	where, args := []string{"1=1"}, []any{}
	add := func(cond string, v ...any) {
		where = append(where, cond)
		args = append(args, v...)
	}
	n := shareInstant(now)
	if f.ID > 0 {
		add("sh.id=?", f.ID)
	}
	switch f.State {
	case "live":
		add(shareLiveCond("sh."), n)
	case "ended":
		add(shareEndedCond("sh."), n)
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		like := "%" + escapeLike(q) + "%"
		op := s.likeOp()
		cond := `(r.title ` + op + ` ? ESCAPE '\' OR r.symbol ` + op + ` ? ESCAPE '\' OR sh.created_by ` + op +
			` ? ESCAPE '\' OR u.display_name ` + op + ` ? ESCAPE '\'`
		qargs := []any{like, like, like, like}
		if id, err := strconv.ParseInt(q, 10, 64); err == nil {
			cond += ` OR sh.id=?`
			qargs = append(qargs, id)
		}
		add(cond+`)`, qargs...)
	}
	if f.OUFilter {
		ids := make([]any, 0, len(f.OUs)+1)
		for _, id := range f.OUs {
			ids = append(ids, id)
		}
		if f.WithUnassigned {
			ids = append(ids, int64(0))
		}
		if len(ids) == 0 {
			add("1=0")
		} else {
			add("COALESCE(u.group_id,0) IN ("+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+")", ids...)
		}
	}
	if f.Sharer != "" {
		add("sh.created_by=?", f.Sharer)
	}
	if f.ReportID > 0 {
		add("sh.resource_type=? AND sh.resource_id=?", string(ShareResourceReport), f.ReportID)
	}
	switch f.Passcode {
	case "yes":
		add("sh.passcode_hash IS NOT NULL")
	case "no":
		add("sh.passcode_hash IS NULL")
	}
	switch f.Opened {
	case "never":
		add("sh.views=0")
	case "yes":
		add("sh.views>0")
	}
	if f.NoExpiry {
		add("sh.expires_at IS NULL")
	}
	rng := func(col, from, to string) {
		if from != "" {
			add(col+" >= ?", from)
		}
		if to != "" {
			add(col+" < ?", to)
		}
	}
	rng("sh.created_at", f.CreatedFrom, f.CreatedTo)
	rng("sh.expires_at", f.ExpiresFrom, f.ExpiresTo)
	rng("sh.last_opened_at", f.OpenedFrom, f.OpenedTo)
	return strings.Join(where, " AND "), args
}

const shareAdminFrom = `FROM shares sh
	LEFT JOIN users u ON u.username=sh.created_by
	LEFT JOIN reports r ON sh.resource_type='report' AND r.id=sh.resource_id`

// ListSharesAdmin is one page of the console's list, and the number of rows that match the filter.
func (s *Store) ListSharesAdmin(f shareAdminFilter, now time.Time) ([]shareAdminRec, int, error) {
	where, args := s.shareAdminWhere(f, now)
	var total int
	if err := s.queryRow(`SELECT COUNT(*) `+shareAdminFrom+` WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order, _ := shareOrderBy(f.Sort)
	size, page := f.PageSize, f.Page
	if size < 1 {
		size = 50
	}
	if page < 1 {
		page = 1
	}
	rows, err := s.query(`SELECT `+shareQualifiedCols("sh.")+`,COALESCE(u.display_name,''),COALESCE(u.group_id,0) `+
		shareAdminFrom+` WHERE `+where+` ORDER BY `+order+` LIMIT ? OFFSET ?`,
		append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []shareAdminRec
	for rows.Next() {
		var rec shareAdminRec
		sh, err := scanShare(func(dst ...any) error {
			return rows.Scan(append(dst, &rec.SharerName, &rec.GroupID)...)
		})
		if err != nil {
			return nil, 0, err
		}
		rec.Share = *sh
		out = append(out, rec)
	}
	return out, total, rows.Err()
}

// CountSharesExceeding counts live links that would still be running after bound days: a link without
// an expiry, or one that expires later than now plus bound. It is the number the console gives when the
// lifetime ceiling is lowered, which leaves existing links as they are.
func (s *Store) CountSharesExceeding(bound int, now time.Time) (int, error) {
	limit := shareInstant(now.Add(time.Duration(bound) * 24 * time.Hour))
	var n int
	err := s.queryRow(`SELECT COUNT(*) FROM shares WHERE revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`, limit).Scan(&n)
	return n, err
}

// shareOwnerRec is a live link with the role and OU of the person who made it.
type shareOwnerRec struct {
	Share
	Role    string
	GroupID int64
}

// liveSharesInOUs lists the live links whose sharer sits directly in one of ous, or in no OU when
// unassigned is set (such an account is in the Default OU).
func (s *Store) liveSharesInOUs(ous []int64, unassigned bool, now time.Time) ([]shareOwnerRec, error) {
	ids := make([]any, 0, len(ous)+1)
	for _, id := range ous {
		ids = append(ids, id)
	}
	if unassigned {
		ids = append(ids, int64(0))
	}
	if len(ids) == 0 {
		return nil, nil
	}
	args := append([]any{shareInstant(now)}, ids...)
	rows, err := s.query(`SELECT `+shareQualifiedCols("sh.")+`,COALESCE(u.role,'user'),COALESCE(u.group_id,0)
		FROM shares sh JOIN users u ON u.username=sh.created_by
		WHERE `+shareLiveCond("sh.")+` AND COALESCE(u.group_id,0) IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`)
		ORDER BY sh.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shareOwnerRec
	for rows.Next() {
		var rec shareOwnerRec
		sh, err := scanShare(func(dst ...any) error {
			return rows.Scan(append(dst, &rec.Role, &rec.GroupID)...)
		})
		if err != nil {
			return nil, err
		}
		rec.Share = *sh
		out = append(out, rec)
	}
	return out, rows.Err()
}

// liveShareCountsByOU is the number of live links per sharer's OU id, 0 for accounts in no OU.
func (s *Store) liveShareCountsByOU(now time.Time) (map[int64]int, error) {
	rows, err := s.query(`SELECT COALESCE(u.group_id,0),COUNT(*) FROM shares sh JOIN users u ON u.username=sh.created_by
		WHERE `+shareLiveCond("sh.")+` GROUP BY COALESCE(u.group_id,0)`, shareInstant(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// ShareEdit is one edit of a link: any of its expiry and its passcode. The fields are written together,
// in one transaction, so an edit that fails part-way changes nothing.
type ShareEdit struct {
	SetExpiry    bool
	Expiry       *time.Time // nil with SetExpiry is no expiry
	SetPasscode  bool
	PasscodeHash string // required with SetPasscode; removing a passcode is ClearPasscode
	// PasscodeSealed is the sealed copy written with PasscodeHash (ADR 0049, amendment). Empty writes
	// NULL, never the previous value: a stale sealed passcode would show one that no longer opens the link.
	PasscodeSealed string
	ClearPasscode  bool
}

// EditShare applies e to a link that has not been revoked. It reports false, having changed nothing, when
// the link is revoked or gone: revocation is final and an edit never reaches it.
func (s *Store) EditShare(id int64, e ShareEdit) (bool, error) {
	if !e.SetExpiry && !e.SetPasscode && !e.ClearPasscode {
		return false, errors.New("an edit with nothing to change")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	step := func(q string, args ...any) (bool, error) {
		res, err := tx.Exec(s.bind(q), args...)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		return n > 0, err
	}
	if e.SetExpiry {
		if ok, err := step(`UPDATE shares SET expires_at=? WHERE id=? AND revoked_at IS NULL`, shareInstantPtr(e.Expiry), id); err != nil || !ok {
			return false, err
		}
	}
	switch {
	case e.SetPasscode:
		if e.PasscodeHash == "" {
			return false, errors.New("an empty passcode hash cannot be stored")
		}
		var sealed any
		if e.PasscodeSealed != "" {
			sealed = e.PasscodeSealed
		}
		if ok, err := step(`UPDATE shares SET passcode_hash=?,passcode_sealed=? WHERE id=? AND revoked_at IS NULL`, e.PasscodeHash, sealed, id); err != nil || !ok {
			return false, err
		}
	case e.ClearPasscode:
		if ok, err := step(`UPDATE shares SET passcode_hash=NULL,passcode_sealed=NULL WHERE id=? AND revoked_at IS NULL`, id); err != nil || !ok {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
