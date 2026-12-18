package app

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// One authorization entry point for the machine API and MCP (ADR 0054).
//
// A request carries one of four credentials. This file resolves it to a principal, which is an identity
// plus the scopes it effectively holds, and answers one question for every route and tool: may this
// principal use this scope. The effective set is the credential's grant, narrowed by what the identity
// may do:
//
//	effective = grant ∩ kind maximum ∩ unit level ∩ role ∩ app open
//
// Data visibility is not part of it. It comes from the identity alone: a machine token reads the whole
// organization, every other credential reads exactly what its account reads in the browser (viewerScope),
// resolved again on every request.

// principal is a resolved credential.
type principal struct {
	kind credKind
	// user is the account behind a session, an account token or an app token; empty for a machine token.
	user string
	// tokenID is the api_tokens or account_tokens row, for the audit trail and the run's origin.
	tokenID int64
	appID   string
	// grant is the credential's grant after the kind's maximum and the unit's level: what is left once
	// everything that needs no further lookup has been applied. The role and the Scheduled tasks app are
	// consulted lazily, on the one resource that needs them.
	grant scopeGrant
	// level is an account credential's effective unit level, read when it was resolved.
	level string
	// writeOnly marks a legacy ingest machine token: it holds its write scopes and none of the reads that
	// "write includes read" would otherwise give it (ADR 0054, never silently widen a credential).
	writeOnly bool

	s     *Server
	runOK func() bool
	sched func() bool
}

// can reports whether the principal holds the scope right now.
func (p *principal) can(scope string) bool {
	res, level, ok := splitScope(scope)
	if !ok || p.grant[res.Name] < level {
		return false
	}
	if p.writeOnly && level < levelWrite {
		return false
	}
	if p.kind != credAccount {
		return true
	}
	if res.NeedsRun && !p.runOK() {
		return false
	}
	if res.NeedsRecurring && !p.sched() {
		return false
	}
	return true
}

// canAll reports whether the principal holds every scope of the grant right now.
func (p *principal) canAll(want scopeGrant) bool {
	for _, sc := range want.Expanded() {
		if !p.can(sc) {
			return false
		}
	}
	return true
}

// effective is the canonical list of what the principal holds right now, one entry per resource at its
// highest level.
func (p *principal) effective() []string {
	g := scopeGrant{}
	for _, sc := range allScopes() {
		if p.can(sc) {
			g.add(sc)
		}
	}
	return g.List()
}

func (s *Server) newPrincipal(p *principal) *principal {
	p.s = s
	if p.kind == credAccount {
		p.runOK = sync.OnceValue(func() bool { return s.runAvailableFor(p.user) })
		p.sched = sync.OnceValue(func() bool { return s.scheduleAvailableFor(p.user) })
	}
	return p
}

// runAvailableFor is whether the account may use the run resources right now: its role holds PermRunBatch,
// as the browser's Run analysis button requires. The batch console app (builtin:batch) is a different thing,
// the console's own entry, so its per-OU switch does not decide it. It is read on every request.
func (s *Server) runAvailableFor(user string) bool { return s.hasPerm(user, PermRunBatch) }

// scheduleAvailableFor is whether the account may use the schedule resources right now: the run gate, and
// the Scheduled tasks app open for the account's unit, the switch the browser's recurring routes consult. A
// policy that cannot be read is closed. Closing the app governs interactive access only, as in the browser:
// schedules that already exist keep firing.
func (s *Server) scheduleAvailableFor(user string) bool {
	if !s.runAvailableFor(user) {
		return false
	}
	open, err := s.st.appOpenForKey(user, appKeyRecurring)
	return err == nil && open
}

// machinePrincipal is an api_tokens row: the organization, with the grant an administrator chose, never
// more than a machine token may hold.
func (s *Server) machinePrincipal(t *MachineToken) *principal {
	return s.newPrincipal(&principal{kind: credMachine, tokenID: t.ID, grant: t.Grant.intersect(grantableTo(credMachine)), writeOnly: t.LegacyWriteOnly})
}

// accountMaxGrant is the most an account credential may hold under its unit's level: what the kind may hold,
// and only the read levels when the unit's level is read. A grant is chosen from it, and a stored grant is
// narrowed to it on every request.
func accountMaxGrant(level string) scopeGrant {
	max := grantableTo(credAccount)
	if mcpLevelRank(level) < mcpLevelRank(mcpLevelAccount) {
		max = max.capRead()
	}
	return max
}

// accountDefaultGrant is what a credential that names no grant holds: today's behaviour, exactly. At the read
// level that is the library's reads (what MCP's read tools have always been); at the account level it is
// everything the unit and the role allow. A grant naming more, runs:read for instance, is a choice made when
// the credential is created, not a default.
func accountDefaultGrant(level string) scopeGrant {
	if mcpLevelRank(level) < mcpLevelRank(mcpLevelAccount) {
		g, _ := parseScopeList([]string{scopeReportsRead, scopeTrackingRead, scopePredictionsRead})
		return g
	}
	return accountMaxGrant(level)
}

// accountGrant is the grant an account credential holds before the role is consulted: what it was created
// with (the default for its level when it names nothing), never more than the unit's level and the kind allow.
func accountGrant(stored, level string) scopeGrant {
	max := accountMaxGrant(level)
	if stored == "" {
		return accountDefaultGrant(level).intersect(max)
	}
	g, err := parseScopes(stored)
	if err != nil {
		return scopeGrant{} // an unreadable grant holds nothing, never everything
	}
	return g.intersect(max)
}

func (s *Server) accountPrincipal(a *accountSession) *principal {
	return s.newPrincipal(&principal{kind: credAccount, user: a.user.Username, tokenID: a.tok.ID,
		grant: accountGrant(a.tok.Scopes, a.level), level: a.level})
}

// svcError is a refusal of a service function (the ones the MCP tools and the machine API share) with the
// status and code the machine API answers with. The MCP surface shows only its message.
type svcError struct {
	Status int
	Code   string
	Msg    string
}

func (e *svcError) Error() string { return e.Msg }

// authFail is a credential that could not be resolved, in the form v1 answers it.
type authFail struct {
	status int
	code   string
	msg    string
	retry  bool
}

func (f *authFail) write(w http.ResponseWriter) {
	if f.retry {
		w.Header().Set("Retry-After", "60")
	}
	v1err(w, f.status, f.code, f.msg)
}

func unauthorizedFail() *authFail {
	return &authFail{status: http.StatusUnauthorized, code: "unauthorized", msg: "missing or invalid credentials"}
}

// credential resolves the request to a principal for a request that needs one scope.
//
// An Authorization header is the credential when there is one: a request that presents a bad token is
// refused, not rescued by a cookie that happens to ride along. Without the header a browser session is the
// credential. Nothing is read from the request body or the query string.
//
// One rule keeps the browser's contract as it was: a machine token that arrives with a signed-in cookie does
// not widen what the cookie may read. When the scope is one a session holds (a read), the session answers,
// with its own forecast decision and read scope; a scope a session does not hold (an ingest) is the token's.
func (s *Server) credential(r *http.Request, need string) (*principal, *authFail) {
	raw := bearerToken(r)
	if raw != "" {
		switch {
		case strings.HasPrefix(raw, mcpTokenPrefix):
			a, fail := s.accountAuth(r, raw, surfaceAPI)
			if fail != nil {
				return nil, &authFail{status: fail.status, code: v1AccountCode(fail.code), msg: fail.msg, retry: fail.retryAfter}
			}
			return s.accountPrincipal(a), nil
		case s.appTok != nil:
			if e, ok := s.appTok.live(raw, time.Now()); ok {
				return s.appPrincipal(r, e), nil
			}
		}
		if mt, ok := s.st.MachineTokenFor(raw); ok {
			if u := s.currentActiveUser(r); u != "" && grantableTo(credSession).Has(need) {
				return s.sessionPrincipal(u), nil
			}
			return s.machinePrincipal(mt), nil
		}
		return nil, unauthorizedFail()
	}
	if u := s.currentActiveUser(r); u != "" {
		return s.sessionPrincipal(u), nil
	}
	return nil, unauthorizedFail()
}

func (s *Server) sessionPrincipal(user string) *principal {
	return s.newPrincipal(&principal{kind: credSession, user: user, grant: grantableTo(credSession)})
}

// v1AccountCode renames the refusals whose names say MCP or the API switch.
func v1AccountCode(code string) string {
	switch code {
	case "invalid_token":
		return "unauthorized"
	case "mcp_off", "api_off":
		return "access_off"
	}
	return code
}

// appPrincipal is the token minted for an iframe app: the account that opened it, with the manifest's
// scopes. A token is only as good as that account's access to the app right now (ADR 0048): a closed app,
// or a user moved into a closed OU, is cut off here rather than when the token's lifetime ends.
func (s *Server) appPrincipal(r *http.Request, e appTokenEntry) *principal {
	user := e.username
	if user == "" {
		user = s.currentActiveUser(r) // a token minted without an account takes the browser's, as it always did
	}
	grant := e.grant.intersect(grantableTo(credApp))
	if e.appID != "" && e.username != "" && s.st.appClosedFor(e.username, e.appID) {
		grant = scopeGrant{}
	}
	return s.newPrincipal(&principal{kind: credApp, user: user, appID: e.appID, grant: grant})
}

// scopeOf is the data scope a principal reads under: nil is the whole organization, which only a machine
// token has; everyone else reads what their account reads in the browser.
func (s *Server) scopeOf(p *principal) *ownerScope {
	if p == nil || p.user == "" {
		return nil
	}
	return s.viewerScope(p.user)
}

// v1Need authenticates a machine API request and requires one scope. It writes the refusal and returns
// false when the request is unauthenticated (401), held at the second-factor enrolment wall, or does not
// hold the scope (403 insufficient_scope).
func (s *Server) v1Need(w http.ResponseWriter, r *http.Request, scope string) (*principal, bool) {
	p, fail := s.credential(r, scope)
	if fail != nil {
		fail.write(w)
		return nil, false
	}
	// The enrolment wall holds a browser cookie, and an app token, which rides with one, exactly as the
	// session policy holds the SPA. An account token carries its own check (accountAuth), and a machine
	// token is not a reader to be held at a wall.
	if p.kind == credSession || p.kind == credApp {
		if u := s.currentActiveUser(r); u != "" && !s.v1PassesWall(w, r, u) {
			return nil, false
		}
	}
	if !p.can(scope) {
		v1err(w, http.StatusForbidden, "insufficient_scope", "this credential does not grant "+scope)
		return nil, false
	}
	return p, true
}

// v1PassesWall applies the forced-enrolment wall to a cookie reader.
func (s *Server) v1PassesWall(w http.ResponseWriter, r *http.Request, user string) bool {
	holds, err := s.enrolmentHolds(r, user)
	if err != nil {
		if s.refuseForecastReadOnBrokenTree(w, r, user) {
			return false
		}
		v1err(w, http.StatusServiceUnavailable, "enrolment_policy_unavailable",
			"the sign-in policy could not be read, so this request was refused rather than allowed")
		return false
	}
	if holds {
		v1err(w, http.StatusForbidden, "enrolment_required",
			"this account must set up a second factor before it can be used")
		return false
	}
	return true
}

// tokenOK reports whether the request carries a machine or app token that covers need, which is a
// registered scope or one of the older names (query, ingest). It is for the routes outside /api/v1 that
// still take a machine token (the omnibox's autocomplete).
func (s *Server) tokenOK(r *http.Request, need string) bool {
	raw := bearerToken(r)
	if raw == "" || strings.HasPrefix(raw, mcpTokenPrefix) {
		return false
	}
	want, known := needGrant(need)
	if !known {
		return false
	}
	if s.appTok != nil {
		if e, ok := s.appTok.live(raw, time.Now()); ok {
			return s.appPrincipal(r, e).canAll(want)
		}
	}
	mt, ok := s.st.MachineTokenFor(raw)
	return ok && s.machinePrincipal(mt).canAll(want)
}

// v1ServiceError maps an error a shared service function returned onto the machine API's answer.
func v1ServiceError(w http.ResponseWriter, err error) {
	var se *svcError
	switch {
	case errors.Is(err, errMCPNotFound):
		v1err(w, http.StatusNotFound, "not_found", "not found")
	case errors.As(err, &se):
		code := se.Code
		if code == "" {
			code = "invalid_request"
		}
		status := se.Status
		if status == 0 {
			status = http.StatusBadRequest
		}
		v1err(w, status, code, se.Msg)
	default:
		v1err(w, http.StatusBadRequest, "invalid_request", err.Error())
	}
}

// scopesAccountLacks lists the scopes of a requested grant the account cannot use right now: not held by an
// account credential at all, above its unit's level, or needing a role or an app the account does not have.
// An empty answer means the account may hold the whole grant.
func (s *Server) scopesAccountLacks(user string, want scopeGrant, pol mcpPolicy) []string {
	p := s.newPrincipal(&principal{kind: credAccount, user: user, level: pol.Access, grant: accountMaxGrant(pol.Access)})
	over := []string{}
	for _, sc := range want.List() {
		if !p.can(sc) {
			over = append(over, sc)
		}
	}
	return over
}
