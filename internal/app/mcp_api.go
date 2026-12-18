package app

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The MCP management surface (ADR 0050): the account's own credentials, the administrator's view of them,
// the per-OU policy and the portal-wide switch. None of it is a tool: nothing under /api/admin becomes
// one, and a credential's value is shown once, to the account that created it.

const (
	mcpTokenNameMax = 80
	// mcpLiveTokensMax bounds how many live credentials one account may hold, so a script cannot fill the
	// table. It is generous: a person has a handful of clients.
	mcpLiveTokensMax = 20
	// mcpDefaultTokenDays is the lifetime offered when a request names none, capped by the OU's longest.
	mcpDefaultTokenDays = 30
)

// mcpRefusal answers with a stable code, in the shape the other refusals of this kind use.
func mcpRefusal(w http.ResponseWriter, status int, code string) {
	writeJSONStatus(w, status, map[string]any{"error": code, "code": code})
}

// mcpTokenJSON is one credential as a response shows it: never the value, never the hash. effective is what it
// acts at right now, per surface it carries: {mcp: {level}, api: {level}}, each the lower of its own level and
// its OU's for that surface. It is empty once the credential has ended or is suspended (its unit has switched
// its sign-in method off). Nothing is folded across surfaces: a level on one surface says nothing of the other.
func mcpTokenJSON(t AccountToken, pol mcpPolicy, now time.Time) map[string]any {
	status := t.StatusFor(now, pol)
	maxDays := pol.MaxDays
	effective := map[string]map[string]any{}
	if status == "active" {
		for _, sf := range surfacesOfToken(t.Kind, t.Surfaces).List() {
			effective[sf] = map[string]any{"level": minMCPLevel(t.Level, pol.accessFor(sf))}
		}
	}
	return map[string]any{
		"surfaces": surfacesOfToken(t.Kind, t.Surfaces).List(), "effective": effective,
		"id": t.ID, "username": t.Username, "name": t.Name, "kind": t.Kind, "prefix": t.Prefix, "level": t.Level,
		"client_id": t.ClientID, "status": status,
		"created_at": t.CreatedAt, "expires_at": t.ExpiresAt, "effective_expires_at": t.EffectiveExpiry(maxDays),
		"never_expires": isNeverExpires(t.ExpiresAt), "last_used_at": t.LastUsedAt, "last_used_ip": t.LastUsedIP,
		"revoked_at": t.RevokedAt, "revoked_by": t.RevokedBy,
		"scopes": storedScopeList(t.Scopes),
	}
}

// storedScopeList is a credential's stored grant as the API shows it: the canonical list, or null when the
// credential names none (no narrowing: everything its account and unit allow).
func storedScopeList(stored string) any {
	if stored == "" {
		return nil
	}
	g, err := parseScopes(stored)
	if err != nil {
		return []string{}
	}
	return g.List()
}

// mcpTokenView is mcpTokenJSON plus the scopes in effect on each surface: what the credential may do right now
// there, which is its grant narrowed by its unit's level for that surface and its account's role. It reads the
// role, so it is for one account's own listing, not for a page of everyone's.
func (s *Server) mcpTokenView(t AccountToken, pol mcpPolicy, now time.Time) map[string]any {
	m := mcpTokenJSON(t, pol, now)
	effective, _ := m["effective"].(map[string]map[string]any)
	for sf, e := range effective {
		held := scopeGrant{}
		if level, _ := e["level"].(string); mcpLevelRank(level) > 0 {
			p := s.newPrincipal(&principal{kind: credAccount, user: t.Username, tokenID: t.ID, grant: accountGrant(t.Scopes, level)})
			for _, sc := range p.effective() {
				held.add(sc)
			}
		}
		e["scopes"] = held.List()
		effective[sf] = e
	}
	return m
}

func mcpPolicyJSON(p mcpPolicy) map[string]any {
	return map[string]any{"access": p.Access, "api_access": p.APIAccess, "max_days": p.MaxDays, "auth_methods": p.Methods, "ou": p.OU}
}

// ---------- the account's own credentials ----------

// GET /api/me/mcp/tokens
func (s *Server) apiMCPTokenList(w http.ResponseWriter, _ *http.Request, user string) {
	pol, err := s.mcpPolicyFor(user)
	if err != nil {
		log.Printf("mcp token list: %v", err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	toks, err := s.st.ListAccountTokens(user)
	if err != nil {
		log.Printf("mcp token list: %v", err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	s.st.withGrantExpiry(toks)
	now := time.Now()
	out := make([]map[string]any, 0, len(toks))
	for _, t := range toks {
		out = append(out, s.mcpTokenView(t, pol, now))
	}
	writeJSON(w, map[string]any{"enabled": s.mcpEnabled(), "api_enabled": s.apiEnabled(), "public_url": s.publicBaseURL(), "policy": mcpPolicyJSON(pol), "tokens": out})
}

type mcpTokenInput struct {
	Name  string `json:"name"`
	Level string `json:"level"`
	// Scopes is the grant the token is created with, resource:level each (ADR 0054). Left out, the token
	// names no grant and holds whatever its account, role and unit allow.
	Scopes *[]string `json:"scopes"`
	// Surfaces is where the token may be used: mcp, api or both. Left out it is mcp only.
	Surfaces *[]string `json:"surfaces"`
	Days     *int      `json:"days"`
	// Never asks for a permanent credential; only an OU with no lifetime limit allows it.
	Never bool `json:"never"`
}

// POST /api/me/mcp/tokens
//
// Creates a personal access token for the signed-in account and returns its value, once. The level may not
// exceed what the account's OU grants now, and the lifetime may not exceed the OU's longest.
func (s *Server) apiMCPTokenCreate(w http.ResponseWriter, r *http.Request, user string) {
	// A new credential outlives the session that asked for it, so it asks for the same re-proof as
	// registering a passkey or enrolling a second factor.
	if !s.requireStepUp(w, r, user) {
		return
	}
	var in mcpTokenInput
	if err := readJSON(r, &in); err != nil {
		mcpRefusal(w, http.StatusBadRequest, "bad_request")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > mcpTokenNameMax || strings.ContainsAny(name, "\x00\r\n") {
		mcpRefusal(w, http.StatusBadRequest, "mcp_token_name")
		return
	}
	var grant scopeGrant
	if in.Scopes != nil {
		var err error
		if grant, err = parseScopeList(*in.Scopes); err != nil || len(grant) == 0 {
			mcpRefusal(w, http.StatusBadRequest, "invalid_scope")
			return
		}
	}
	surfaces := surfaceSet{surfaceMCP: true}
	if in.Surfaces != nil {
		var err error
		if surfaces, err = parseSurfaceList(*in.Surfaces); err != nil {
			mcpRefusal(w, http.StatusBadRequest, "invalid_surface")
			return
		}
	}
	level := in.Level
	if level == "" {
		level = mcpLevelRead
		if grant.hasWrite() {
			level = mcpLevelAccount // a grant that writes is an account-level credential
		}
	}
	if level != mcpLevelRead && level != mcpLevelAccount {
		mcpRefusal(w, http.StatusBadRequest, "mcp_level_value")
		return
	}
	if level == mcpLevelRead && grant.hasWrite() {
		mcpRefusal(w, http.StatusBadRequest, "scope_over_level")
		return
	}
	pol, err := s.mcpPolicyFor(user)
	if err != nil {
		log.Printf("mcp token create: %v", err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	// A token is made for the surfaces it names, and the account must be allowed on every one of them: the
	// unit's level on each surface is a ceiling on the token's own level and on its grant.
	ceiling := mcpLevelAccount
	for _, sf := range surfaces.List() {
		// The portal switch of each surface first: a credential for a surface that is switched off could
		// not be used, and would start to work the moment the switch came back on.
		if !s.surfaceEnabled(sf) || mcpLevelRank(pol.accessFor(sf)) == 0 {
			mcpRefusal(w, http.StatusForbidden, surfaceOffCode(sf))
			return
		}
		ceiling = minMCPLevel(ceiling, pol.accessFor(sf))
	}
	if !pol.allows(mcpKindPersonal) {
		mcpRefusal(w, http.StatusForbidden, "mcp_token_method_off")
		return
	}
	if mcpLevelRank(level) > mcpLevelRank(ceiling) {
		mcpRefusal(w, http.StatusForbidden, "mcp_level_over_policy")
		return
	}
	noLimit := pol.MaxDays == mcpTokenNoLimit
	if in.Never && (!noLimit || in.Days != nil) {
		if !noLimit {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "mcp_never_over_policy", "code": "mcp_never_over_policy", "max_days": pol.MaxDays})
			return
		}
		mcpRefusal(w, http.StatusBadRequest, "bad_request") // never and days together contradict
		return
	}
	days := mcpDefaultTokenDays
	if !noLimit {
		days = min(mcpDefaultTokenDays, pol.MaxDays)
	}
	if in.Days != nil {
		days = *in.Days
	}
	if !in.Never {
		if days < 1 || days > mcpTokenMaxDaysCeiling {
			mcpRefusal(w, http.StatusBadRequest, "mcp_days_range")
			return
		}
		if !noLimit && days > pol.MaxDays {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "mcp_days_over_policy", "code": "mcp_days_over_policy", "max_days": pol.MaxDays})
			return
		}
	}
	// A scope the account cannot use now is refused, not stored: a grant wider than the account would be a
	// promise the credential could never keep, and would start to hold the moment the account gained it.
	if grant != nil {
		capped := pol
		capped.Access = ceiling
		if over := s.scopesAccountLacks(user, grant, capped); len(over) > 0 {
			writeJSONStatus(w, http.StatusForbidden, map[string]any{"error": "scope_not_allowed", "code": "scope_not_allowed", "scopes": over})
			return
		}
	}
	now := time.Now()
	raw, hash, prefix, err := newMCPToken()
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not create token")
		return
	}
	expiresAt := mcpInstant(now.Add(time.Duration(days) * 24 * time.Hour))
	if in.Never {
		expiresAt = mcpNeverExpires
	}
	tok := AccountToken{Username: user, Name: name, Kind: mcpKindPersonal, Prefix: prefix, Level: level,
		CreatedAt: mcpInstant(now), ExpiresAt: expiresAt, Surfaces: surfaces.String()}
	if grant != nil {
		tok.Scopes = grant.String()
	}
	id, err := s.st.CreateAccountTokenCapped(tok, hash, now, mcpLiveTokensMax, pol.MaxDays, pol.Methods)
	if errors.Is(err, errMCPTokenCap) {
		mcpRefusal(w, http.StatusConflict, "mcp_too_many_tokens")
		return
	}
	if err != nil {
		log.Printf("mcp token create: %v", err)
		jsonError(w, http.StatusInternalServerError, "could not create token")
		return
	}
	tok.ID = id
	// The name, level and lifetime: never the value or its hash.
	auditDays := any(days)
	if in.Never {
		auditDays = "never" // a permanent credential is recorded as such, not as a number of days
	}
	s.recordChange(r, user, AuditMCPTokenCreate, "mcp_token", itoa64(id),
		map[string]any{"name": name, "kind": tok.Kind, "level": level, "days": auditDays, "expires_at": tok.ExpiresAt, "scopes": tok.Scopes, "surfaces": tok.Surfaces})
	w.Header().Set("Cache-Control", "no-store")
	body := s.mcpTokenView(tok, pol, now)
	body["token"] = raw // shown once; every later read shows the prefix
	writeJSON(w, map[string]any{"ok": true, "token": raw, "item": body})
}

// DELETE /api/me/mcp/tokens/{id}
func (s *Server) apiMCPTokenRevoke(w http.ResponseWriter, r *http.Request, user string) {
	id := pathID(r, "id")
	tok, err := s.st.AccountTokenByID(id)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	// Somebody else's credential is "not found", like a report the account cannot read.
	if tok == nil || tok.Username != user {
		mcpRefusal(w, http.StatusNotFound, "not_found")
		return
	}
	s.revokeMCPToken(r, user, "owner", *tok)
	writeJSON(w, okJSON)
}

// revokeMCPToken ends one credential and audits it when this call is the one that ended it. by is "owner" or
// "admin"; the actor of the row is whoever made the call, so an administrator's revocation names them.
func (s *Server) revokeMCPToken(r *http.Request, actor, by string, tok AccountToken) bool {
	done, err := s.st.RevokeAccountToken(tok.ID, actor, time.Now())
	if err != nil {
		log.Printf("mcp token revoke: %v", err)
		return false
	}
	if done {
		s.recordChange(r, actor, AuditMCPTokenRevoke, "mcp_token", itoa64(tok.ID),
			map[string]any{"by": by, "holder": tok.Username, "name": tok.Name, "level": tok.Level})
	}
	return done
}

// ---------- the administrator's view ----------

func (s *Server) mcpAdminHolder(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("name")
	if s.st.GetUser(name) == nil {
		mcpRefusal(w, http.StatusNotFound, "not_found")
		return "", false
	}
	return name, true
}

// GET /api/admin/users/{name}/mcp/tokens
func (s *Server) apiAdminMCPUserTokens(w http.ResponseWriter, r *http.Request, _ string) {
	name, ok := s.mcpAdminHolder(w, r)
	if !ok {
		return
	}
	pol, err := s.mcpPolicyFor(name)
	toks, err2 := s.st.ListAccountTokens(name)
	if err != nil || err2 != nil {
		log.Printf("admin mcp tokens: %v %v", err, err2)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	s.st.withGrantExpiry(toks)
	now := time.Now()
	out := make([]map[string]any, 0, len(toks))
	for _, t := range toks {
		out = append(out, mcpTokenJSON(t, pol, now))
	}
	writeJSON(w, map[string]any{"username": name, "enabled": s.mcpEnabled(), "api_enabled": s.apiEnabled(), "policy": mcpPolicyJSON(pol), "tokens": out})
}

// DELETE /api/admin/users/{name}/mcp/tokens/{id}
func (s *Server) apiAdminMCPTokenRevoke(w http.ResponseWriter, r *http.Request, admin string) {
	name, ok := s.mcpAdminHolder(w, r)
	if !ok {
		return
	}
	tok, err := s.st.AccountTokenByID(pathID(r, "id"))
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	if tok == nil || tok.Username != name {
		mcpRefusal(w, http.StatusNotFound, "not_found")
		return
	}
	s.revokeMCPToken(r, admin, "admin", *tok)
	writeJSON(w, okJSON)
}

// POST /api/admin/users/{name}/mcp/tokens/revoke — every live credential of the account.
func (s *Server) apiAdminMCPTokensRevokeAll(w http.ResponseWriter, r *http.Request, admin string) {
	name, ok := s.mcpAdminHolder(w, r)
	if !ok {
		return
	}
	toks, err := s.st.ListAccountTokens(name)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	now := time.Now()
	n := 0
	for _, t := range toks {
		if t.Status(now) == "revoked" {
			continue
		}
		// An expired credential is already unusable; revoking it too is harmless and leaves the record
		// saying an administrator closed it.
		if s.revokeMCPToken(r, admin, "admin", t) {
			n++
		}
	}
	writeJSON(w, map[string]any{"ok": true, "revoked": n})
}

// GET /api/admin/mcp/tokens?account=&ou=&kind=&last_used_before=&never_used=&active=&limit=&offset=
//
// Every account credential in the portal. ou includes the units below it.
func (s *Server) apiAdminMCPTokens(w http.ResponseWriter, r *http.Request, _ string) {
	q := r.URL.Query()
	f := AccountTokenFilter{Account: strings.TrimSpace(q.Get("account")), Kind: q.Get("kind"), Now: time.Now(),
		NeverUsed: q.Get("never_used") == "1" || q.Get("never_used") == "true", ActiveOnly: q.Get("active") == "1" || q.Get("active") == "true"}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	f.Offset, _ = strconv.Atoi(q.Get("offset"))
	if v := q.Get("last_used_before"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			d, derr := time.Parse("2006-01-02", v)
			if derr != nil {
				mcpRefusal(w, http.StatusBadRequest, "bad_request")
				return
			}
			t = d
		}
		f.LastUsedBefore = mcpInstant(t)
	}
	snap, err := s.st.loadOUPolicySnapshotFrom(s.st.db)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	if v := q.Get("ou"); v != "" {
		ou, convErr := strconv.ParseInt(v, 10, 64)
		sub, subErr := snap.graph.subtree(ou)
		if convErr != nil || subErr != nil {
			mcpRefusal(w, http.StatusNotFound, "ou_not_found")
			return
		}
		f.OUs = sub
		f.UnassignedToo = ou == snap.graph.defaultID // accounts in no unit sit in the Default OU
	}
	f.Policy = &snap
	rows, total, err := s.st.ListAllAccountTokens(f)
	if err != nil {
		log.Printf("admin mcp token list: %v", err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	s.st.withGrantExpiryRows(rows)
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		// The level a credential acts at needs its OU's current value, which differs per row.
		pol := mcpPolicy{Access: mcpLevelOff, APIAccess: mcpLevelOff, MaxDays: 1, Methods: mcpAuthNone}
		leaf := row.OU
		if leaf == 0 {
			leaf = snap.graph.defaultID
		}
		if p, rerr := snap.resolve(leaf); rerr == nil {
			pol = mcpPolicy{Access: p.MCPAccess.Effective, APIAccess: p.APIAccess.Effective, MaxDays: p.MCPTokenMaxDays.Effective,
				Methods: normalizeMCPAuthMethods(p.MCPAuthMethods.Effective), OU: leaf}
		}
		item := mcpTokenJSON(row.AccountToken, pol, f.Now)
		item["ou"] = row.OU
		// An account in no unit sits in the Default unit, and is shown under its name.
		if node, ok := snap.graph.nodes[leaf]; ok {
			item["ou_name"] = node.name
		}
		items = append(items, item)
	}
	writeJSON(w, map[string]any{"tokens": items, "total": total})
}

// ---------- the OU policy ----------

type mcpPolicyEntry struct {
	ID           int64                  `json:"id"`
	Name         string                 `json:"name"`
	ParentID     int64                  `json:"parent_id"`
	IsDefault    bool                   `json:"is_default"`
	Access       ouPolicyResult[string] `json:"access"`
	APIAccess    ouPolicyResult[string] `json:"api_access"`
	TokenMaxDays ouPolicyResult[int]    `json:"token_max_days"`
	AuthMethods  ouPolicyResult[string] `json:"auth_methods"`
	LiveTokens   int                    `json:"live_tokens"`
}

// mcpPolicyEntries lists every unit with its resolved values. A unit whose chain cannot be resolved is
// listed with Available false and zero values, never with a guessed one.
func mcpPolicyEntries(snap ouPolicySnapshot, counts map[int64]int) []mcpPolicyEntry {
	out := make([]mcpPolicyEntry, 0, len(snap.graph.nodes))
	for id, node := range snap.graph.nodes {
		e := mcpPolicyEntry{ID: id, Name: node.name, ParentID: node.parent, IsDefault: node.isDefault}
		if p, err := snap.resolve(id); err == nil {
			e.Access, e.APIAccess, e.TokenMaxDays, e.AuthMethods = p.MCPAccess, p.APIAccess, p.MCPTokenMaxDays, p.MCPAuthMethods
		}
		if sub, err := snap.graph.subtree(id); err == nil {
			for _, n := range sub {
				e.LiveTokens += counts[n]
				if n == snap.graph.defaultID {
					e.LiveTokens += counts[0] // accounts in no unit sit in the Default OU
				}
			}
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b mcpPolicyEntry) int {
		if a.IsDefault != b.IsDefault {
			if a.IsDefault {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// liveAccountTokenCountsByOU counts credentials that are neither revoked, expired nor suspended, by the OU their
// account is assigned to (0 is no unit).
func (s *Store) liveAccountTokenCountsByOU(snap ouPolicySnapshot, now time.Time) (map[int64]int, error) {
	live, args := mcpLiveBase("t.", now)
	q := `SELECT COALESCE(u.group_id,0),COUNT(*) FROM account_tokens t JOIN users u ON u.username=t.username
		WHERE ` + live
	if clamped, cargs := mcpClampedSQL(snap, now); clamped != "" {
		q += ` AND NOT ` + clamped
		args = append(args, cargs...)
	}
	if suspended, sargs := mcpSuspendedSQL(snap); suspended != "" {
		q += ` AND NOT ` + suspended
		args = append(args, sargs...)
	}
	rows, err := s.query(q+` GROUP BY COALESCE(u.group_id,0)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var ou int64
		var n int
		if err := rows.Scan(&ou, &n); err != nil {
			return nil, err
		}
		out[ou] = n
	}
	return out, rows.Err()
}

// GET /api/admin/mcp/policy
func (s *Server) apiAdminMCPPolicy(w http.ResponseWriter, _ *http.Request, _ string) {
	snap, err := s.st.loadOUPolicySnapshotFrom(s.st.db)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	counts, err := s.st.liveAccountTokenCountsByOU(snap, time.Now())
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, map[string]any{"groups": mcpPolicyEntries(snap, counts), "ceiling_days": mcpTokenMaxDaysCeiling, "no_limit": mcpTokenNoLimit})
}

type mcpPolicyInput struct {
	Access       json.RawMessage `json:"access"`
	APIAccess    json.RawMessage `json:"api_access"`
	TokenMaxDays json.RawMessage `json:"token_max_days"`
	AuthMethods  json.RawMessage `json:"auth_methods"`
}

type mcpPolicyChange struct {
	field, column string
	value         any // nil is NULL (inherit)
}

// parseMCPPolicyInput turns the tri-state body into column writes: absent is unchanged, null is inherit
// (refused for the Default OU, the root of inheritance), a value is an override. code is a stable error
// code, "" when the input is valid.
func parseMCPPolicyInput(in mcpPolicyInput, isDefault bool) (changes []mcpPolicyChange, code string) {
	if len(in.Access) > 0 {
		if isJSONNull(in.Access) {
			if isDefault {
				return nil, "default_cannot_inherit"
			}
			changes = append(changes, mcpPolicyChange{"access", "mcp_access", nil})
		} else {
			var v string
			if json.Unmarshal(in.Access, &v) != nil || (v != mcpLevelOff && v != mcpLevelRead && v != mcpLevelAccount) {
				return nil, "mcp_access_value"
			}
			changes = append(changes, mcpPolicyChange{"access", "mcp_access", v})
		}
	}
	if len(in.APIAccess) > 0 {
		if isJSONNull(in.APIAccess) {
			if isDefault {
				return nil, "default_cannot_inherit"
			}
			changes = append(changes, mcpPolicyChange{"api_access", "api_access", nil})
		} else {
			var v string
			if json.Unmarshal(in.APIAccess, &v) != nil || (v != mcpLevelOff && v != mcpLevelRead && v != mcpLevelAccount) {
				return nil, "api_access_value"
			}
			changes = append(changes, mcpPolicyChange{"api_access", "api_access", v})
		}
	}
	if len(in.TokenMaxDays) > 0 {
		if isJSONNull(in.TokenMaxDays) {
			if isDefault {
				return nil, "default_cannot_inherit"
			}
			changes = append(changes, mcpPolicyChange{"token_max_days", "mcp_token_max_days", nil})
		} else {
			var n int
			if json.Unmarshal(in.TokenMaxDays, &n) != nil || n < mcpTokenNoLimit || n > mcpTokenMaxDaysCeiling {
				return nil, "mcp_days_range"
			}
			changes = append(changes, mcpPolicyChange{"token_max_days", "mcp_token_max_days", n})
		}
	}
	if len(in.AuthMethods) > 0 {
		if isJSONNull(in.AuthMethods) {
			if isDefault {
				return nil, "default_cannot_inherit"
			}
			changes = append(changes, mcpPolicyChange{"auth_methods", "mcp_auth_methods", nil})
		} else {
			var v string
			if json.Unmarshal(in.AuthMethods, &v) != nil || (v != mcpAuthToken && v != mcpAuthOAuth && v != mcpAuthBoth) {
				return nil, "mcp_auth_methods_value"
			}
			changes = append(changes, mcpPolicyChange{"auth_methods", "mcp_auth_methods", v})
		}
	}
	return changes, ""
}

// mcpPolicyFrom reads a unit's own value of one field in the shape the writer binds (nil = inherit), so
// before and after compare and audit alike.
func mcpPolicyFrom(v ouPolicyValues, field string) any {
	switch field {
	case "access":
		if v.mcpAccess != nil {
			return *v.mcpAccess
		}
	case "api_access":
		if v.apiAccess != nil {
			return *v.apiAccess
		}
	case "token_max_days":
		if v.mcpTokenMaxDay != nil {
			return *v.mcpTokenMaxDay
		}
	case "auth_methods":
		if v.mcpAuthMethods != nil {
			return *v.mcpAuthMethods
		}
	}
	return nil
}

// mcpChangedDescendants counts the units below ou whose effective value of one field differs between two
// snapshots: the "bulk descendant impact" a policy change records.
func mcpChangedDescendants(before, after ouPolicySnapshot, ou int64, field string) int {
	sub, err := before.graph.subtree(ou)
	if err != nil {
		return 0
	}
	n := 0
	for _, id := range sub {
		if id == ou {
			continue
		}
		b, errB := before.resolve(id)
		a, errA := after.resolve(id)
		if errA != nil || errB != nil {
			continue
		}
		if (field == "access" && a.MCPAccess.Effective != b.MCPAccess.Effective) ||
			(field == "api_access" && a.APIAccess.Effective != b.APIAccess.Effective) ||
			(field == "token_max_days" && a.MCPTokenMaxDays.Effective != b.MCPTokenMaxDays.Effective) ||
			(field == "auth_methods" && a.MCPAuthMethods.Effective != b.MCPAuthMethods.Effective) {
			n++
		}
	}
	return n
}

// PUT /api/admin/mcp/policy/{ou}
//
// Saves one unit's own values. A change is audited as group.change on the unit, as the export and share
// policies are, with {"field","from","to"} and the number of descendant units whose effective value
// changed; a save that changes nothing writes no row. Credentials are not touched: a narrower level or a
// switch to off, or a sign-in method switched off, applies to them on their next call, and switching back
// restores them.
func (s *Server) apiAdminMCPPolicySave(w http.ResponseWriter, r *http.Request, user string) {
	ou := pathID(r, "ou")
	var in mcpPolicyInput
	if err := readJSON(r, &in); err != nil {
		mcpRefusal(w, http.StatusBadRequest, "bad_request")
		return
	}
	snap0, err := s.st.loadOUPolicySnapshotFrom(s.st.db)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	node, found := snap0.graph.nodes[ou]
	if !found {
		mcpRefusal(w, http.StatusNotFound, "ou_not_found")
		return
	}
	changes, code := parseMCPPolicyInput(in, node.isDefault)
	if code != "" {
		mcpRefusal(w, http.StatusBadRequest, code)
		return
	}
	type audit struct {
		detail map[string]any
		field  string
	}
	var audits []audit
	var before, after ouPolicySnapshot
	notFound := false
	err = s.st.withOUMutation(func(e migExec) error {
		audits, notFound = nil, false
		snap, err := s.st.loadOUPolicySnapshotFrom(e.ex)
		if err != nil {
			return err
		}
		if _, ok := snap.graph.nodes[ou]; !ok {
			notFound = true
			return nil
		}
		before = snap
		for _, c := range changes {
			from := mcpPolicyFrom(snap.values[ou], c.field)
			if equalPolicyValue(from, c.value) {
				continue
			}
			if _, err := e.exec(`UPDATE user_groups SET `+c.column+`=? WHERE id=?`, c.value, ou); err != nil {
				return err
			}
			audits = append(audits, audit{field: c.field, detail: map[string]any{"field": c.column, "from": from, "to": c.value}})
		}
		after, err = s.st.loadOUPolicySnapshotFrom(e.ex)
		return err
	})
	switch {
	case err != nil:
		log.Printf("mcp policy save: %v", err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	case notFound:
		mcpRefusal(w, http.StatusNotFound, "ou_not_found")
		return
	}
	for _, a := range audits {
		a.detail["descendants_changed"] = mcpChangedDescendants(before, after, ou, a.field)
		s.recordChange(r, user, AuditGroupChange, "group", itoa64(ou), a.detail)
	}
	counts, _ := s.st.liveAccountTokenCountsByOU(after, time.Now())
	for _, e := range mcpPolicyEntries(after, counts) {
		if e.ID == ou {
			writeJSON(w, map[string]any{"group": e, "ceiling_days": mcpTokenMaxDaysCeiling, "no_limit": mcpTokenNoLimit})
			return
		}
	}
	mcpRefusal(w, http.StatusNotFound, "ou_not_found")
}

// ---------- the portal-wide switch ----------

// GET /api/admin/mcp/settings
func (s *Server) apiAdminMCPSettings(w http.ResponseWriter, r *http.Request, _ string) {
	writeJSON(w, s.mcpSettingsView(r))
}

// mcpSettingsView is the portal-wide MCP page's data. The issuer is the address OAuth clients will be told
// to use; when it is plain http on a host that is not this computer, the page warns that the Public URL
// setting is missing (a TLS-terminating proxy hides the scheme from the portal, and clients refuse an http issuer).
func (s *Server) mcpSettingsView(r *http.Request) map[string]any {
	issuer := s.oauthBase(r)
	insecure := false
	if u, err := url.Parse(issuer); err == nil {
		insecure = u.Scheme == "http" && !oauthLoopbackHost(u.Hostname())
	}
	return map[string]any{"enabled": s.mcpEnabled(), "api_enabled": s.apiEnabled(), "path": "/mcp", "public_url": s.publicBaseURL(), "issuer": issuer, "issuer_insecure": insecure}
}

// PUT /api/admin/mcp/settings
func (s *Server) apiAdminMCPSettingsSave(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Enabled    *bool `json:"enabled"`
		APIEnabled *bool `json:"api_enabled"`
	}
	if err := readJSON(r, &in); err != nil || (in.Enabled == nil && in.APIEnabled == nil) {
		mcpRefusal(w, http.StatusBadRequest, "bad_request")
		return
	}
	// Each switch is saved and audited on its own; one the body does not name is left as it is.
	for _, sw := range []struct {
		key  string
		want *bool
		from bool
	}{{setMCPEnabled, in.Enabled, s.mcpEnabled()}, {setAPIEnabled, in.APIEnabled, s.apiEnabled()}} {
		if sw.want == nil || *sw.want == sw.from {
			continue
		}
		if err := s.st.SetSetting(sw.key, strconv.FormatBool(*sw.want)); err != nil {
			jsonError(w, http.StatusInternalServerError, "database error")
			return
		}
		s.recordChange(r, user, AuditPolicyChange, "settings", sw.key,
			map[string]any{"field": sw.key, "from": sw.from, "to": *sw.want})
	}
	writeJSON(w, s.mcpSettingsView(r))
}

// revokeMCPTokensOf ends every live MCP credential of an account because the secret it was issued under is
// gone (a password change, reset or set, or a cut SSO binding), or for any other reason that is not the
// holder's or an administrator's own revocation. Each revocation is audited as the system with the reason.
// A failure is returned: the caller must not report the change as complete while a credential still works.
func (s *Server) revokeMCPTokensOf(r *http.Request, username, reason string) error {
	toks, err := s.st.ListAccountTokens(username)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, t := range toks {
		if t.RevokedAt != "" {
			continue
		}
		done, err := s.st.RevokeAccountToken(t.ID, "system", now)
		if err != nil {
			return err
		}
		if done {
			s.recordChange(r, "system", AuditMCPTokenRevoke, "mcp_token", itoa64(t.ID),
				map[string]any{"by": "system", "reason": reason, "holder": username, "name": t.Name, "level": t.Level})
		}
	}
	return nil
}
