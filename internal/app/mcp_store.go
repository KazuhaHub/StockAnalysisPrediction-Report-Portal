package app

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Account credentials for the MCP endpoint (ADR 0050). A credential belongs to an account, unlike a
// machine token (api_tokens), which belongs to nobody. Only the SHA-256 of the token is stored; the raw
// value is shown once, when it is created.

// mcpTokenPrefix marks a personal access token so a leaked one is recognisable by a scanner, and so the
// endpoint can tell an account credential from a machine token without a lookup.
const mcpTokenPrefix = "rpm_"

// mcpEndedRetention is how long a revoked or expired credential stays listed (and in the audit trail's
// reach) before the cleanup loop removes it.
const mcpEndedRetention = 30 * 24 * time.Hour

// mcpRetentionLastSweep is the meta key of the last successful retention sweep, in Unix milliseconds.
const mcpRetentionLastSweep = "mcp_retention_last_sweep"

const mcpRetentionInterval = 24 * time.Hour

// mcpTokenRandomBytes is the entropy of a token: 32 random bytes, base64url without padding.
const mcpTokenRandomBytes = 32

// newMCPToken makes a fresh personal access token. It returns the raw value (shown once), its stored
// hash and the short prefix the lists show.
func newMCPToken() (raw, hash, prefix string, err error) {
	b := make([]byte, mcpTokenRandomBytes)
	if _, err = rand.Read(b); err != nil {
		return "", "", "", err
	}
	raw = mcpTokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	return raw, tokenDigest(raw), tokenPrefix(raw), nil
}

// mcpInstant is the stored form of a time: UTC RFC3339, whole seconds, so stored values compare as text.
func mcpInstant(t time.Time) string { return t.UTC().Truncate(time.Second).Format(time.RFC3339) }

// AccountToken is one account credential row, minus its hash: the hash never leaves the store.
type AccountToken struct {
	ID         int64  `json:"id"`
	Username   string `json:"username"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Prefix     string `json:"prefix"`
	Level      string `json:"level"`
	ClientID   string `json:"client_id"`
	CreatedAt  string `json:"created_at"`
	ExpiresAt  string `json:"expires_at"`
	LastUsedAt string `json:"last_used_at"`
	LastUsedIP string `json:"last_used_ip"`
	RevokedAt  string `json:"revoked_at"`
	RevokedBy  string `json:"revoked_by"`
	// Scopes is the canonical grant (ADR 0054) the credential was created with, space-separated. Empty is
	// NULL in the table: no narrowing, which is every credential created before the grant model.
	Scopes string `json:"-"`
	// Surfaces is where the credential may be used: mcp, api or mcp,api. Empty is NULL in the table: mcp only,
	// which every credential created before the field existed was. An OAuth credential is always mcp only.
	Surfaces string `json:"-"`

	// accessExpires is, for an OAuth grant shown by its refresh token's end (withGrantExpiry), the real expiry
	// of its current access token: an hour after the grant was last used, which the idle window counts from.
	accessExpires string
}

// Status is where the credential stands at now: active, expired or revoked. Revocation wins, because it is
// the stronger statement.
func (t AccountToken) Status(now time.Time) string {
	switch {
	case t.RevokedAt != "":
		return "revoked"
	case t.ExpiresAt <= mcpInstant(now):
		return "expired"
	}
	return "active"
}

// EffectiveExpiry is the instant the credential stops working under the account's current OU bound
// (maxDays, 0 for no limit): see effectiveMCPTokenExpiry.
func (t AccountToken) EffectiveExpiry(maxDays int) string {
	if t.Kind == mcpKindOAuth && t.accessExpires != "" {
		// An OAuth grant follows its sliding idle window, as the unit sets it now, and not the creation-time clamp.
		if end := mcpIdleEnd(t.accessExpires, maxDays); end != "" && end < t.ExpiresAt {
			return end
		}
		return t.ExpiresAt
	}
	if t.Kind != mcpKindPersonal {
		return t.ExpiresAt
	}
	return effectiveMCPTokenExpiry(t.CreatedAt, t.ExpiresAt, maxDays)
}

// StatusFor is StatusUnder with the unit's sign-in methods applied too: a live credential whose method the unit
// has switched off reads "suspended". It is still there and works again when the method is switched back on.
func (t AccountToken) StatusFor(now time.Time, pol mcpPolicy) string {
	status := t.StatusUnder(now, pol.MaxDays)
	if status == "active" && !pol.allows(t.Kind) {
		return "suspended"
	}
	return status
}

// StatusUnder is Status with the OU's current longest lifetime applied: a credential older than the bound
// allows reads as expired even though its own expires_at is later. Only personal tokens are clamped.
func (t AccountToken) StatusUnder(now time.Time, maxDays int) string {
	switch {
	case t.RevokedAt != "":
		return "revoked"
	case t.EffectiveExpiry(maxDays) <= mcpInstant(now):
		return "expired"
	}
	return "active"
}

const accountTokenSelect = `SELECT id,username,name,kind,token_prefix,level,COALESCE(client_id,''),created_at,expires_at,
	COALESCE(last_used_at,''),COALESCE(last_used_ip,''),COALESCE(revoked_at,''),COALESCE(revoked_by,''),COALESCE(scopes,''),COALESCE(surfaces,'')`

func scanAccountToken(sc func(...any) error) (AccountToken, error) {
	var t AccountToken
	err := sc(&t.ID, &t.Username, &t.Name, &t.Kind, &t.Prefix, &t.Level, &t.ClientID, &t.CreatedAt, &t.ExpiresAt,
		&t.LastUsedAt, &t.LastUsedIP, &t.RevokedAt, &t.RevokedBy, &t.Scopes, &t.Surfaces)
	return t, err
}

// CreateAccountToken stores one credential. The caller passes the hash, never the raw token; a value that
// is not a hex SHA-256 is refused so a raw token can never be stored by mistake.
func (s *Store) CreateAccountToken(t AccountToken, tokenHash string) (int64, error) {
	if !validShareTokenHash(tokenHash) {
		return 0, fmt.Errorf("account token: the hash must be a hex SHA-256")
	}
	if t.Kind == "" {
		t.Kind = mcpKindPersonal
	}
	var client any
	if t.ClientID != "" {
		client = t.ClientID
	}
	return s.insertID(insertAccountTokenSQL, t.Username, t.Name, t.Kind, tokenHash, t.Prefix, t.Level, client, t.CreatedAt, t.ExpiresAt, scopesColumn(t.Scopes), scopesColumn(t.Surfaces))
}

// errMCPTokenCap is CreateAccountTokenCapped's refusal: the account already holds the most live credentials
// it may.
var errMCPTokenCap = errors.New("mcp: the account holds the most live credentials it may")

const insertAccountTokenSQL = `INSERT INTO account_tokens(username,name,kind,token_hash,token_prefix,level,client_id,created_at,expires_at,scopes,surfaces)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`

// scopesColumn is the stored form of a credential's grant: NULL when it has none.
func scopesColumn(scopes string) any {
	if scopes == "" {
		return nil
	}
	return scopes
}

// CreateAccountTokenCapped is CreateAccountToken that refuses, in the same transaction that writes the
// row, once the account holds max live credentials. Counting and inserting under the membership writer
// lock is what keeps concurrent creations from both passing the count and overshooting the cap.
func (s *Store) CreateAccountTokenCapped(t AccountToken, tokenHash string, now time.Time, max, maxDays int, methods string) (int64, error) {
	if !validShareTokenHash(tokenHash) {
		return 0, fmt.Errorf("account token: the hash must be a hex SHA-256")
	}
	if t.Kind == "" {
		t.Kind = mcpKindPersonal
	}
	var client any
	if t.ClientID != "" {
		client = t.ClientID
	}
	var id int64
	err := s.withOUMutation(func(e migExec) error {
		var n int
		live, liveArgs := mcpLiveSQL("", now, maxDays, methods)
		if err := e.queryRow(`SELECT COUNT(*) FROM account_tokens WHERE username=? AND `+live,
			append([]any{t.Username}, liveArgs...)...).Scan(&n); err != nil {
			return err
		}
		if n >= max {
			return errMCPTokenCap
		}
		args := []any{t.Username, t.Name, t.Kind, tokenHash, t.Prefix, t.Level, client, t.CreatedAt, t.ExpiresAt, scopesColumn(t.Scopes), scopesColumn(t.Surfaces)}
		if s.driver == "postgres" {
			return e.queryRow(insertAccountTokenSQL+" RETURNING id", args...).Scan(&id)
		}
		res, err := e.exec(insertAccountTokenSQL, args...)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// AccountTokenByHash finds the credential a presented token digest names. The lookup reads the writer's
// view: a revocation is final the moment it commits, and a lagging read replica of the pool must not
// let a revoked token through.
func (s *Store) AccountTokenByHash(hash string) (*AccountToken, error) {
	row := s.queryRow(accountTokenSelect+` FROM account_tokens WHERE token_hash=?`, hash)
	t, err := scanAccountToken(row.Scan)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// AccountTokenByID reads one credential.
func (s *Store) AccountTokenByID(id int64) (*AccountToken, error) {
	row := s.queryRow(accountTokenSelect+` FROM account_tokens WHERE id=?`, id)
	t, err := scanAccountToken(row.Scan)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ListAccountTokens lists one account's credentials, newest first, ended ones included until the cleanup
// loop removes them.
func (s *Store) ListAccountTokens(username string) ([]AccountToken, error) {
	rows, err := s.query(accountTokenSelect+` FROM account_tokens WHERE username=? ORDER BY id DESC`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccountToken{}
	for rows.Next() {
		t, err := scanAccountToken(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CountLiveAccountTokens counts an account's credentials that are neither revoked nor expired, under the
// account's current OU lifetime bound (maxDays, 0 for no limit) and sign-in methods: a credential whose method
// the unit has switched off is suspended, not live.
func (s *Store) CountLiveAccountTokens(username string, now time.Time, maxDays int, methods string) (int, error) {
	var n int
	live, liveArgs := mcpLiveSQL("", now, maxDays, methods)
	err := s.queryRow(`SELECT COUNT(*) FROM account_tokens WHERE username=? AND `+live,
		append([]any{username}, liveArgs...)...).Scan(&n)
	return n, err
}

// mcpLiveSQL is the one SQL statement of "live" for a single account: not revoked, not past expires_at,
// and, for a personal token, created after now minus the bound, which is effectiveMCPTokenExpiry rewritten
// as a comparison the database can make, and of a kind the unit's sign-in methods still allow. prefix is the
// table alias with its dot, or empty.
func mcpLiveSQL(prefix string, now time.Time, maxDays int, methods string) (string, []any) {
	q, args := mcpLiveBase(prefix, now)
	if !mcpMethodAllowed(methods, mcpKindPersonal) {
		q += ` AND ` + prefix + `kind<>'personal'`
	}
	if !mcpMethodAllowed(methods, mcpKindOAuth) {
		q += ` AND ` + prefix + `kind<>'oauth'`
	}
	if maxDays > mcpTokenNoLimit {
		q += ` AND (` + prefix + `kind<>'personal' OR ` + prefix + `created_at>?)`
		args = append(args, mcpInstant(now.Add(-time.Duration(maxDays)*24*time.Hour)))
		// An OAuth grant is also over once it has been idle for the window as it stands now, whatever its
		// refresh token's stored expiry says (the grant was issued under a longer or unlimited window).
		q += ` AND (` + prefix + `kind<>'oauth' OR ` + prefix + `expires_at>?)`
		args = append(args, mcpIdleCut(now, maxDays))
	}
	return q, args
}

// mcpIdleCut is the instant an OAuth access row's expires_at must be later than for the grant to be inside
// a window of days: the row expires an hour after the grant's last use, so the use was at expires_at minus
// that hour and the window runs from there (the refresh path in oauthRefreshGrant applies the same rule).
func mcpIdleCut(now time.Time, days int) string {
	return mcpInstant(now.Add(-time.Duration(days)*24*time.Hour + oauthAccessTTL))
}

// mcpIdleEnd is the instant a grant whose current access token expires at accessExpires stops being refreshable
// under a window of days; empty for no limit or an expiry that cannot be read.
func mcpIdleEnd(accessExpires string, days int) string {
	days = normalizeMCPTokenMaxDays(days)
	if days == mcpTokenNoLimit {
		return ""
	}
	at, err := time.Parse(time.RFC3339, accessExpires)
	if err != nil {
		return ""
	}
	return mcpInstant(at.Add(-oauthAccessTTL).Add(time.Duration(days) * 24 * time.Hour))
}

// mcpClampedSQL is the same rule across accounts in different units: a condition over aliases t
// (account_tokens) and u (users) that is true for a personal token its unit's current bound has already
// ended. Units are grouped by their bound, so the statement stays short however many units there are. A
// unit whose policy cannot be resolved counts as bound to one day, as the token list shows it; so does an
// account whose group_id names no unit in the snapshot (the list resolves it the same way and fails the same
// way).
//
// created_at is compared as text, the way every instant here is stored (RFC3339 UTC with a fixed width, so the
// order of the strings is the order of the instants). A created_at that is not an instant at all cannot be
// ordered by SQL; the Go path reads it as already ended and this statement leaves it to whatever order the
// text happens to have. Nothing writes such a value, so the difference is deliberate and left alone.
func mcpClampedSQL(snap ouPolicySnapshot, now time.Time) (string, []any) {
	byDays := map[int][]int64{}
	known := []int64{0} // 0 is "no unit", which the list reads as the Default OU
	for id := range snap.graph.nodes {
		known = append(known, id)
		days := 1
		if p, err := snap.resolve(id); err == nil {
			days = p.MCPTokenMaxDays.Effective
		}
		if days <= mcpTokenNoLimit {
			continue
		}
		byDays[days] = append(byDays[days], id)
		if id == snap.graph.defaultID {
			byDays[days] = append(byDays[days], 0) // accounts in no unit sit in the Default OU
		}
	}
	keys := make([]int, 0, len(byDays))
	for d := range byDays {
		keys = append(keys, d)
	}
	slices.Sort(keys)
	var args []any
	placeholders := func(ids []int64) string {
		ph := make([]string, len(ids))
		for i, id := range ids {
			ph[i] = "?"
			args = append(args, id)
		}
		return strings.Join(ph, ",")
	}
	// A personal token has ended when it was created more than its unit's bound ago; an OAuth grant when its
	// access row (an hour past its last use) is older than the bound allows, the rule the refresh applies.
	slices.Sort(known)
	// The two halves are built one after the other so the placeholders and their arguments stay in step.
	var personal, oauth []string
	for _, d := range keys {
		personal = append(personal, `(COALESCE(u.group_id,0) IN (`+placeholders(byDays[d])+`) AND t.created_at<=?)`)
		args = append(args, mcpInstant(now.Add(-time.Duration(d)*24*time.Hour)))
	}
	// An account in a unit the snapshot does not know is bound to one day.
	personal = append(personal, `(COALESCE(u.group_id,0) NOT IN (`+placeholders(known)+`) AND t.created_at<=?)`)
	args = append(args, mcpInstant(now.Add(-24*time.Hour)))
	for _, d := range keys {
		oauth = append(oauth, `(COALESCE(u.group_id,0) IN (`+placeholders(byDays[d])+`) AND t.expires_at<=?)`)
		args = append(args, mcpIdleCut(now, d))
	}
	oauth = append(oauth, `(COALESCE(u.group_id,0) NOT IN (`+placeholders(known)+`) AND t.expires_at<=?)`)
	args = append(args, mcpIdleCut(now, 1))
	return `((t.kind='personal' AND (` + strings.Join(personal, " OR ") + `)) OR (t.kind='oauth' AND (` + strings.Join(oauth, " OR ") + `)))`, args
}

// mcpSuspendedSQL is the same rule across accounts in different units for the sign-in methods: a condition
// over aliases t (account_tokens) and u (users) that is true for a credential whose unit has switched its
// method off. Unlike mcpClampedSQL it never ends a credential, so it filters the active lists and counts but is
// never a reason to purge. A unit whose policy cannot be resolved allows nothing, as the endpoint does.
func mcpSuspendedSQL(snap ouPolicySnapshot) (string, []any) {
	var personalOff, oauthOff []int64
	known := []int64{0} // 0 is "no unit", which sits in the Default OU
	for id := range snap.graph.nodes {
		known = append(known, id)
		methods := mcpAuthNone
		if p, err := snap.resolve(id); err == nil {
			methods = p.MCPAuthMethods.Effective
		}
		ids := []int64{id}
		if id == snap.graph.defaultID {
			ids = append(ids, 0) // accounts in no unit sit in the Default OU
		}
		if !mcpMethodAllowed(methods, mcpKindPersonal) {
			personalOff = append(personalOff, ids...)
		}
		if !mcpMethodAllowed(methods, mcpKindOAuth) {
			oauthOff = append(oauthOff, ids...)
		}
	}
	slices.Sort(personalOff)
	slices.Sort(oauthOff)
	var args []any
	part := func(kind string, ids []int64) string {
		if len(ids) == 0 {
			return ""
		}
		ph := make([]string, len(ids))
		for i, id := range ids {
			ph[i] = "?"
			args = append(args, id)
		}
		return `(t.kind='` + kind + `' AND COALESCE(u.group_id,0) IN (` + strings.Join(ph, ",") + `))`
	}
	var parts []string
	for _, p := range []string{part(mcpKindPersonal, personalOff), part(mcpKindOAuth, oauthOff)} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	// An account in a unit the snapshot does not know has no policy the endpoint can resolve, so it is refused
	// there and must not be counted live here (mcpClampedSQL treats it the same way).
	slices.Sort(known)
	ph := make([]string, len(known))
	for i, id := range known {
		ph[i] = "?"
		args = append(args, id)
	}
	parts = append(parts, `COALESCE(u.group_id,0) NOT IN (`+strings.Join(ph, ",")+`)`)
	if len(parts) == 0 {
		return "", nil
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

// AccountTokenFilter narrows the portal-wide list. Zero fields do not filter.
type AccountTokenFilter struct {
	Account string // substring of the account name
	OUs     []int64
	// UnassignedToo adds accounts with no OU of their own, which sit in the Default OU.
	UnassignedToo bool
	Kind          string
	// LastUsedBefore keeps credentials last used before this instant, never-used ones included.
	LastUsedBefore string
	NeverUsed      bool
	// ActiveOnly drops revoked and expired credentials.
	ActiveOnly bool
	// Policy, when set, makes ActiveOnly apply each unit's current lifetime bound (mcpClampedSQL) and sign-in
	// methods (mcpSuspendedSQL).
	Policy *ouPolicySnapshot
	Now    time.Time
	Limit  int
	Offset int
}

// AccountTokenRow is a credential with the OU its account sits in.
type AccountTokenRow struct {
	AccountToken
	OU int64 `json:"ou"`
}

// ListAllAccountTokens is the portal-wide list behind the administrator's MCP page.
func (s *Store) ListAllAccountTokens(f AccountTokenFilter) ([]AccountTokenRow, int, error) {
	var where []string
	var args []any
	if f.Account != "" {
		where = append(where, `LOWER(t.username) `+s.likeOp()+` ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(strings.ToLower(f.Account))+"%")
	}
	if f.Kind != "" {
		where = append(where, `t.kind=?`)
		args = append(args, f.Kind)
	}
	if len(f.OUs) > 0 || f.UnassignedToo {
		var parts []string
		if len(f.OUs) > 0 {
			ph := make([]string, len(f.OUs))
			for i, id := range f.OUs {
				ph[i] = "?"
				args = append(args, id)
			}
			parts = append(parts, `COALESCE(u.group_id,0) IN (`+strings.Join(ph, ",")+`)`)
		}
		if f.UnassignedToo {
			parts = append(parts, `COALESCE(u.group_id,0)=0`)
		}
		where = append(where, "("+strings.Join(parts, " OR ")+")")
	}
	switch {
	case f.NeverUsed:
		where = append(where, `t.last_used_at IS NULL`)
	case f.LastUsedBefore != "":
		where = append(where, `(t.last_used_at IS NULL OR t.last_used_at<?)`)
		args = append(args, f.LastUsedBefore)
	}
	if f.ActiveOnly {
		live, liveArgs := mcpLiveBase("t.", f.Now)
		where = append(where, live)
		args = append(args, liveArgs...)
		if f.Policy != nil {
			if clamped, cargs := mcpClampedSQL(*f.Policy, f.Now); clamped != "" {
				where = append(where, `NOT `+clamped)
				args = append(args, cargs...)
			}
			if suspended, sargs := mcpSuspendedSQL(*f.Policy); suspended != "" {
				where = append(where, `NOT `+suspended)
				args = append(args, sargs...)
			}
		}
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	from := ` FROM account_tokens t LEFT JOIN users u ON u.username=t.username` + cond
	var total int
	if err := s.queryRow(`SELECT COUNT(*)`+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := `SELECT t.id,t.username,t.name,t.kind,t.token_prefix,t.level,COALESCE(t.client_id,''),t.created_at,t.expires_at,
		COALESCE(t.last_used_at,''),COALESCE(t.last_used_ip,''),COALESCE(t.revoked_at,''),COALESCE(t.revoked_by,''),
		COALESCE(u.group_id,0),COALESCE(t.scopes,''),COALESCE(t.surfaces,'')` + from + ` ORDER BY t.id DESC LIMIT ? OFFSET ?`
	rows, err := s.query(q, append(args, limit, max(f.Offset, 0))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []AccountTokenRow{}
	for rows.Next() {
		var r AccountTokenRow
		t := &r.AccountToken
		if err := rows.Scan(&t.ID, &t.Username, &t.Name, &t.Kind, &t.Prefix, &t.Level, &t.ClientID, &t.CreatedAt, &t.ExpiresAt,
			&t.LastUsedAt, &t.LastUsedIP, &t.RevokedAt, &t.RevokedBy, &r.OU, &t.Scopes, &t.Surfaces); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// RevokeAccountToken ends one credential. Revocation is final: nothing clears revoked_at, and revoking a
// revoked credential changes nothing, so the first revocation's time and author stand. It reports whether
// this call is the one that revoked it.
func (s *Store) RevokeAccountToken(id int64, by string, now time.Time) (bool, error) {
	res, err := s.exec(`UPDATE account_tokens SET revoked_at=?,revoked_by=? WHERE id=? AND revoked_at IS NULL`,
		mcpInstant(now), by, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		// An OAuth grant's refresh tokens end with it. A refresh also checks the grant, so a failure here
		// cannot leave a working chain; it is logged and not returned.
		if _, err := s.exec(`UPDATE oauth_refresh_tokens SET rotated_at=COALESCE(rotated_at,?) WHERE account_token_id=?`, mcpInstant(now), id); err != nil {
			log.Printf("mcp: retire refresh tokens of %d: %v", id, err)
		}
	}
	return n > 0, nil
}

// RevokeAccountTokensOf revokes every live credential of one account and returns the ids it revoked.
func (s *Store) RevokeAccountTokensOf(username, by string, now time.Time) ([]int64, error) {
	rows, err := s.query(`SELECT id FROM account_tokens WHERE username=? AND revoked_at IS NULL ORDER BY id`, username)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var done []int64
	for _, id := range ids {
		ok, err := s.RevokeAccountToken(id, by, now)
		if err != nil {
			return done, err
		}
		if ok {
			done = append(done, id)
		}
	}
	return done, nil
}

// revokeAccountTokensOnRestore runs on the restore's transaction and nowhere else. A backup cannot know
// which of its credentials were revoked afterwards, and the audit rows that would say so are replaced by the
// restore as well, so every credential that is not already revoked is revoked, expired ones included.
// Each gets an mcp_token.revoke audit row by the system saying so (ADR 0050). Credentials that ended before
// the dump are left as they were.
func revokeAccountTokensOnRestore(e migExec) error {
	if !e.tableExists("account_tokens") {
		return nil // a dump from before step 0027: nothing to revoke, the step creates the table
	}
	rows, err := e.query(`SELECT id,username,name,level FROM account_tokens WHERE revoked_at IS NULL ORDER BY id`)
	if err != nil {
		return err
	}
	type held struct {
		id                int64
		user, name, level string
	}
	var live []held
	for rows.Next() {
		var h held
		if err := rows.Scan(&h.id, &h.user, &h.name, &h.level); err != nil {
			rows.Close()
			return err
		}
		live = append(live, h)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	now := mcpInstant(time.Now())
	for _, h := range live {
		if _, err := e.exec(`UPDATE account_tokens SET revoked_at=?,revoked_by=? WHERE id=? AND revoked_at IS NULL`, now, "restore", h.id); err != nil {
			return fmt.Errorf("revoke the restored credential %d: %w", h.id, err)
		}
		detail := auditJSON(map[string]any{"by": "restore", "holder": h.user, "name": h.name, "level": h.level})
		if _, err := e.exec(`INSERT INTO audit_log(at,actor,actor_ou,action,target_type,target_id,detail,ip)
			VALUES(?,?,?,?,?,?,?,?)`, now, "system", 0, AuditMCPTokenRevoke, "mcp_token", strconv.FormatInt(h.id, 10), detail, ""); err != nil {
			return fmt.Errorf("audit the restored credential %d: %w", h.id, err)
		}
	}
	return nil
}

// mcpLastUsedWriteInterval is how stale last_used_at may get. Writing it on every call would be a row
// update per tool call. It throttles on time alone: a rule that also wrote on a change of source address
// would let a client that rotates addresses force a write per call.
const mcpLastUsedWriteInterval = time.Minute

// mcpUseTracker remembers, per credential, when its last use was written and the latest source address seen
// since. The address is only ever written together with the time, at the next write.
type mcpUseTracker struct {
	mu sync.Mutex
	m  map[int64]*mcpUse
}

type mcpUse struct {
	wrote time.Time
	ip    string
}

// due records a use and reports whether the row is to be written now, with the address to write.
func (u *mcpUseTracker) due(id int64, now time.Time, ip string) (string, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.m == nil {
		u.m = map[int64]*mcpUse{}
	}
	if len(u.m) > 4096 { // bounded: drop what has not been written for a while
		for k, v := range u.m {
			if now.Sub(v.wrote) > 10*mcpLastUsedWriteInterval {
				delete(u.m, k)
			}
		}
	}
	e := u.m[id]
	if e == nil {
		u.m[id] = &mcpUse{wrote: now, ip: ip}
		return ip, true
	}
	e.ip = ip
	if now.Sub(e.wrote) < mcpLastUsedWriteInterval {
		return "", false
	}
	e.wrote = now
	return ip, true
}

// TouchAccountTokenAt stamps a credential's last use.
func (s *Store) TouchAccountTokenAt(id int64, now time.Time, ip string) {
	if _, err := s.exec(`UPDATE account_tokens SET last_used_at=?,last_used_ip=? WHERE id=?`, mcpInstant(now), ip, id); err != nil {
		log.Printf("mcp: stamp token %d: %v", id, err)
	}
}

// PurgeEndedAccountTokens removes credentials that were revoked or expired more than the retention ago. An
// OAuth grant is ended by its refresh token, and by the idle window of its unit as it stands now (a window
// lowered after the grant was issued ends grants whose stored refresh expiry is later or permanent).
func (s *Store) PurgeEndedAccountTokens(now time.Time) (int64, error) {
	cut := mcpInstant(now.Add(-mcpEndedRetention))
	// An OAuth grant whose refresh token still works is not ended by its access token's hour.
	res, err := s.exec(`DELETE FROM account_tokens WHERE (revoked_at IS NOT NULL AND revoked_at<?)
		OR (expires_at<? AND NOT EXISTS (SELECT 1 FROM oauth_refresh_tokens r
			WHERE r.account_token_id=account_tokens.id AND r.rotated_at IS NULL AND r.expires_at>=?))`, cut, cut, cut)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	idle, err := s.purgeIdleOAuthGrants(now)
	if err != nil {
		return n, err
	}
	return n + idle, s.purgeOAuth(now)
}

// purgeIdleOAuthGrants removes grants whose idle window, under their unit's current limit, ended more than
// the retention ago. The stored refresh expiry cannot say so for a grant issued under a longer window.
func (s *Store) purgeIdleOAuthGrants(now time.Time) (int64, error) {
	snap, err := s.loadOUPolicySnapshotFrom(s.db)
	if err != nil {
		return 0, err
	}
	// The same condition the lists use, evaluated at the instant the retention starts counting from.
	ended, args := mcpClampedSQL(snap, now.Add(-mcpEndedRetention))
	res, err := s.exec(`DELETE FROM account_tokens WHERE kind='oauth' AND id IN (SELECT t.id FROM account_tokens t
		LEFT JOIN users u ON u.username=t.username WHERE t.kind='oauth' AND `+ended+`)`, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// mcpRetentionTick purges ended credentials at most once a day, stamping the cadence only after a sweep
// succeeded so a failed one is tried again on the next tick.
func (s *Server) mcpRetentionTick(now time.Time) {
	last, _ := strconv.ParseInt(s.st.GetSetting(mcpRetentionLastSweep, ""), 10, 64)
	if last != 0 && now.Sub(time.UnixMilli(last)) < mcpRetentionInterval {
		return
	}
	if _, err := s.st.PurgeEndedAccountTokens(now); err != nil {
		log.Printf("mcp retention: %v", err)
		return
	}
	if err := s.st.SetSetting(mcpRetentionLastSweep, strconv.FormatInt(now.UnixMilli(), 10)); err != nil {
		log.Printf("mcp retention: stamp: %v", err)
	}
}
