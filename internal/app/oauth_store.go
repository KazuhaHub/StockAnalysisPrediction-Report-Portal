package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Storage for the OAuth phase of the MCP endpoint (ADR 0050). A grant is one account_tokens row of kind
// "oauth" (client_id set): its token_hash, token_prefix and expires_at describe the current access token and
// are replaced in place on every refresh, so the row's id is the grant's stable identity for the account
// page, the audit log and revocation. oauth_refresh_tokens rows point at it, one live (unrotated) row at a
// time; the chain of a grant is every refresh row with its account_token_id.

// OAuthClient is a registered public client.
type OAuthClient struct {
	ID           string
	Name         string
	RedirectURIs []string
	CreatedAt    string
	LastUsedAt   string
}

// CreateOAuthClient stores a client. Redirect URIs are kept as a JSON array.
func (s *Store) CreateOAuthClient(c OAuthClient) error {
	uris, err := json.Marshal(c.RedirectURIs)
	if err != nil {
		return err
	}
	_, err = s.exec(`INSERT INTO oauth_clients(id,name,redirect_uris,created_at) VALUES(?,?,?,?)`, c.ID, c.Name, string(uris), c.CreatedAt)
	return err
}

// OAuthClientByID reads one client; nil when there is none.
func (s *Store) OAuthClientByID(id string) (*OAuthClient, error) {
	var c OAuthClient
	var uris string
	err := s.queryRow(`SELECT id,name,redirect_uris,created_at,COALESCE(last_used_at,'') FROM oauth_clients WHERE id=?`, id).
		Scan(&c.ID, &c.Name, &uris, &c.CreatedAt, &c.LastUsedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(uris), &c.RedirectURIs); err != nil {
		return nil, err
	}
	return &c, nil
}

// CountOAuthClients bounds the registration table.
func (s *Store) CountOAuthClients() (int, error) {
	var n int
	err := s.queryRow(`SELECT COUNT(*) FROM oauth_clients`).Scan(&n)
	return n, err
}

// TouchOAuthClient stamps a client's last use.
func (s *Store) TouchOAuthClient(id string, now time.Time) {
	_, _ = s.exec(`UPDATE oauth_clients SET last_used_at=? WHERE id=?`, mcpInstant(now), id)
}

// mcpLiveBase is the unexpired-and-unrevoked half of "live" for account credentials: not revoked, and either
// a credential before its own expires_at or an OAuth grant whose refresh token is unrotated and unexpired
// (the access token's hour says nothing about the connection). prefix is the table alias with its dot, or
// empty for the bare table. It takes the instant twice. The personal-token lifetime clamp is added by the
// callers (mcpLiveSQL, mcpClampedSQL) and never touches an OAuth grant, whose window slides with its use.
func mcpLiveBase(prefix string, now time.Time) (string, []any) {
	idRef := prefix + "id"
	if prefix == "" {
		idRef = "account_tokens.id"
	}
	q := prefix + `revoked_at IS NULL AND ((` + prefix + `kind<>'oauth' AND ` + prefix + `expires_at>?) OR (` + prefix + `kind='oauth' AND EXISTS
		(SELECT 1 FROM oauth_refresh_tokens r WHERE r.account_token_id=` + idRef + ` AND r.rotated_at IS NULL AND r.expires_at>?)))`
	at := mcpInstant(now)
	return q, []any{at, at}
}

// OAuthGrantExpiries maps each live oauth grant id to the latest moment its refresh token still works. A
// grant between two access tokens is not "expired": it is listed by this, not by the access token's hour.
func (s *Store) OAuthGrantExpiries(ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		ph[i], args[i] = "?", id
	}
	rows, err := s.query(`SELECT account_token_id,MAX(expires_at) FROM oauth_refresh_tokens
		WHERE rotated_at IS NULL AND account_token_id IN (`+strings.Join(ph, ",")+`) GROUP BY account_token_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var exp string
		if err := rows.Scan(&id, &exp); err != nil {
			return nil, err
		}
		out[id] = exp
	}
	return out, rows.Err()
}

// withGrantExpiry shows an oauth grant until its refresh token ends rather than until its current access
// token does, for the lists: the access token is one hour, the connection lasts as long as it is used.
func (s *Store) withGrantExpiry(toks []AccountToken) {
	var ids []int64
	for _, t := range toks {
		if t.Kind == mcpKindOAuth && t.RevokedAt == "" {
			ids = append(ids, t.ID)
		}
	}
	exp, err := s.OAuthGrantExpiries(ids)
	if err != nil {
		return
	}
	for i := range toks {
		// The refresh token decides, longer or shorter than the access token's hour: a connection whose
		// refresh token has ended is over even while its last access token has minutes left.
		if e, ok := exp[toks[i].ID]; ok {
			toks[i].accessExpires = toks[i].ExpiresAt
			toks[i].ExpiresAt = e
		}
	}
}

// withGrantExpiryRows is withGrantExpiry for the portal-wide list.
func (s *Store) withGrantExpiryRows(rows []AccountTokenRow) {
	toks := make([]AccountToken, len(rows))
	for i := range rows {
		toks[i] = rows[i].AccountToken
	}
	s.withGrantExpiry(toks)
	for i := range rows {
		rows[i].AccountToken = toks[i]
	}
}

// errOAuthSurface is CreateOAuthGrant's refusal of a grant that names a surface other than mcp.
var errOAuthSurface = errors.New("oauth: a grant is for MCP only")

// errOAuthGrantEnded is returned when the grant was revoked between a check and the write that rotates it.
var errOAuthGrantEnded = errors.New("oauth: the grant has ended")

// CreateOAuthGrant writes a new grant in one transaction: any live grant the account already holds for the
// same client is revoked (a new approval replaces the old one), the live-credential cap is enforced, and
// the access row and its first refresh token are inserted together. It returns the new grant's id and the
// ids it replaced.
func (s *Store) CreateOAuthGrant(t AccountToken, accessHash, refreshHash, refreshExpires string, now time.Time, max, maxDays int, methods string) (int64, []int64, error) {
	if !validShareTokenHash(accessHash) || !validShareTokenHash(refreshHash) {
		return 0, nil, errors.New("oauth grant: the hashes must be hex SHA-256")
	}
	t.Kind = mcpKindOAuth
	// An OAuth grant is an MCP client's: the surfaces column stays NULL (mcp only), and a request for anything
	// else is refused rather than quietly narrowed.
	if t.Surfaces != "" && t.Surfaces != surfaceMCP {
		return 0, nil, errOAuthSurface
	}
	t.Surfaces = ""
	var id int64
	var replaced []int64
	err := s.withOUMutation(func(e migExec) error {
		replaced, id = nil, 0
		rows, err := e.query(`SELECT id FROM account_tokens WHERE username=? AND kind=? AND client_id=? AND revoked_at IS NULL`,
			t.Username, mcpKindOAuth, t.ClientID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var old int64
			if err := rows.Scan(&old); err != nil {
				rows.Close()
				return err
			}
			replaced = append(replaced, old)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, old := range replaced {
			if err := endGrant(e, old, "replaced", now); err != nil {
				return err
			}
		}
		var n int
		live, liveArgs := mcpLiveSQL("", now, maxDays, methods)
		if err := e.queryRow(`SELECT COUNT(*) FROM account_tokens WHERE username=? AND `+live,
			append([]any{t.Username}, liveArgs...)...).Scan(&n); err != nil {
			return err
		}
		if n >= max {
			return errMCPTokenCap
		}
		args := []any{t.Username, t.Name, t.Kind, accessHash, t.Prefix, t.Level, t.ClientID, t.CreatedAt, t.ExpiresAt, scopesColumn(t.Scopes), scopesColumn(t.Surfaces)}
		if s.driver == "postgres" {
			if err := e.queryRow(insertAccountTokenSQL+" RETURNING id", args...).Scan(&id); err != nil {
				return err
			}
		} else {
			res, err := e.exec(insertAccountTokenSQL, args...)
			if err != nil {
				return err
			}
			if id, err = res.LastInsertId(); err != nil {
				return err
			}
		}
		_, err = e.exec(`INSERT INTO oauth_refresh_tokens(token_hash,account_token_id,expires_at) VALUES(?,?,?)`, refreshHash, id, refreshExpires)
		return err
	})
	return id, replaced, err
}

// endGrant revokes one grant row and retires its refresh tokens, inside a transaction.
func endGrant(e migExec, id int64, by string, now time.Time) error {
	if _, err := e.exec(`UPDATE account_tokens SET revoked_at=?,revoked_by=? WHERE id=? AND revoked_at IS NULL`, mcpInstant(now), by, id); err != nil {
		return err
	}
	_, err := e.exec(`UPDATE oauth_refresh_tokens SET rotated_at=COALESCE(rotated_at,?) WHERE account_token_id=?`, mcpInstant(now), id)
	return err
}

// OAuthRefresh is a refresh token as the token endpoint reads it, with the grant it belongs to.
type OAuthRefresh struct {
	ID        int64
	GrantID   int64
	ExpiresAt string
	RotatedAt string
	Grant     AccountToken
}

// OAuthRefreshByHash finds the refresh token a presented value names; nil when there is none.
func (s *Store) OAuthRefreshByHash(hash string) (*OAuthRefresh, error) {
	var r OAuthRefresh
	g := &r.Grant
	err := s.queryRow(`SELECT r.id,r.account_token_id,r.expires_at,COALESCE(r.rotated_at,''),
		a.id,a.username,a.name,a.kind,a.token_prefix,a.level,COALESCE(a.client_id,''),a.created_at,a.expires_at,
		COALESCE(a.last_used_at,''),COALESCE(a.last_used_ip,''),COALESCE(a.revoked_at,''),COALESCE(a.revoked_by,''),COALESCE(a.scopes,'')
		FROM oauth_refresh_tokens r JOIN account_tokens a ON a.id=r.account_token_id WHERE r.token_hash=?`, hash).
		Scan(&r.ID, &r.GrantID, &r.ExpiresAt, &r.RotatedAt, &g.ID, &g.Username, &g.Name, &g.Kind, &g.Prefix, &g.Level, &g.ClientID,
			&g.CreatedAt, &g.ExpiresAt, &g.LastUsedAt, &g.LastUsedIP, &g.RevokedAt, &g.RevokedBy, &g.Scopes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// RotateOAuthGrant spends a refresh token and issues the next pair, in one transaction: the presented
// refresh row is marked rotated only if it was not already, the grant row takes the new access token in
// place, and the next refresh row is inserted. A false result means the refresh token had already been spent
// (a reuse); errOAuthGrantEnded means the grant was revoked in the meantime.
func (s *Store) RotateOAuthGrant(r *OAuthRefresh, accessHash, prefix, accessExpires, refreshHash, refreshExpires string, now time.Time) (bool, error) {
	if !validShareTokenHash(accessHash) || !validShareTokenHash(refreshHash) {
		return false, errors.New("oauth grant: the hashes must be hex SHA-256")
	}
	fresh := false
	err := s.withOUMutation(func(e migExec) error {
		fresh = false
		res, err := e.exec(`UPDATE oauth_refresh_tokens SET rotated_at=? WHERE id=? AND rotated_at IS NULL`, mcpInstant(now), r.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		res, err = e.exec(`UPDATE account_tokens SET token_hash=?,token_prefix=?,expires_at=? WHERE id=? AND revoked_at IS NULL`,
			accessHash, prefix, accessExpires, r.GrantID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errOAuthGrantEnded
		}
		if _, err = e.exec(`INSERT INTO oauth_refresh_tokens(token_hash,account_token_id,expires_at) VALUES(?,?,?)`,
			refreshHash, r.GrantID, refreshExpires); err != nil {
			return err
		}
		fresh = true
		return nil
	})
	return fresh, err
}

// EndOAuthGrant revokes a grant and its refresh chain (a replayed code, a stolen refresh token). It reports
// whether this call is the one that ended it.
func (s *Store) EndOAuthGrant(id int64, by string, now time.Time) (bool, error) {
	done := false
	err := s.withOUMutation(func(e migExec) error {
		var revoked sql.NullString
		if err := e.queryRow(`SELECT revoked_at FROM account_tokens WHERE id=?`, id).Scan(&revoked); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		done = !revoked.Valid
		return endGrant(e, id, by, now)
	})
	return done, err
}

// purgeOAuth removes what the cleanup loop owns: refresh rows of grants that are gone or long over, and
// clients that were registered and never used, or not used for a long time and holding no grant.
func (s *Store) purgeOAuth(now time.Time) error {
	cut := mcpInstant(now.Add(-mcpEndedRetention))
	if _, err := s.exec(`DELETE FROM oauth_refresh_tokens WHERE expires_at<? OR account_token_id NOT IN (SELECT id FROM account_tokens)`, cut); err != nil {
		return err
	}
	// A rotated row only serves reuse detection, and only for the grace window plus a margin; it must go on
	// its own clock, because under a no-limit policy its expiry would never come.
	spent := mcpInstant(now.Add(-oauthRefreshGrace - oauthRotatedRetention))
	if _, err := s.exec(`DELETE FROM oauth_refresh_tokens WHERE rotated_at IS NOT NULL AND rotated_at<?`, spent); err != nil {
		return err
	}
	unusedCut := mcpInstant(now.Add(-oauthUnusedClientRetention))
	idleCut := mcpInstant(now.Add(-oauthIdleClientRetention))
	_, err := s.exec(`DELETE FROM oauth_clients WHERE id NOT IN (SELECT client_id FROM account_tokens WHERE client_id IS NOT NULL)
		AND ((last_used_at IS NULL AND created_at<?) OR (last_used_at IS NOT NULL AND last_used_at<?))`, unusedCut, idleCut)
	return err
}

// EvictUnusedOAuthClients removes up to n of the oldest clients that were never used and hold no live grant,
// and reports how many went. It is how a full table makes room without refusing a registration.
func (s *Store) EvictUnusedOAuthClients(n int) (int, error) {
	if n <= 0 {
		return 0, nil
	}
	res, err := s.exec(`DELETE FROM oauth_clients WHERE id IN (SELECT id FROM oauth_clients WHERE last_used_at IS NULL
		AND id NOT IN (SELECT client_id FROM account_tokens WHERE client_id IS NOT NULL AND revoked_at IS NULL)
		ORDER BY created_at LIMIT ?)`, n)
	if err != nil {
		return 0, err
	}
	k, err := res.RowsAffected()
	return int(k), err
}
