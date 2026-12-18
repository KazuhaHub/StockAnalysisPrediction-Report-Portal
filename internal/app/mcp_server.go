package app

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/version"
)

// The portal as an MCP server (ADR 0050).
//
// One endpoint, POST /mcp, over MCP's Streamable HTTP transport in its stateless, JSON-response form: no
// session id, no server-initiated messages, no SSE stream. A call is made with one of two credentials
// (ADR 0054): an account's own (account_tokens), which reads exactly what the account reads, or a machine
// token (api_tokens), which reads the whole organization as on /api/v1. Which tools a call is offered is
// what its credential's effective scopes cover (principal.can); there is no other list. Everything that
// decides what the call may do is resolved again on every request, never remembered: the credential
// (revoked, expired), the account (disabled, expired, held at the enrolment wall) and the OU's access level.

// setMCPEnabled is the portal-wide MCP switch (a meta key). Off, the endpoint answers 404 like any
// unrouted path. The REST API has a switch of its own (setAPIEnabled).
const setMCPEnabled = "mcp_enabled"

// mcpTokenRateDefault is how many calls a minute one credential may make. A tool-using assistant bursts a
// few calls per answer, so 120 leaves an interactive client far from the ceiling while stopping a runaway
// loop. It is a built-in value, not a setting (config.yaml holds infrastructure only); Server.mcpRatePerMin
// overrides it in tests.
const mcpTokenRateDefault = 120

// mcpCrossOrigin refuses a cross-origin request from a browser. Non-browser clients send neither Origin nor
// Sec-Fetch-Site and pass; the endpoint answers only to a Bearer credential a page cannot attach, and this
// keeps it that way if a client ever sends one.
var mcpCrossOrigin = http.NewCrossOriginProtection()

// mcpNoStore forces Cache-Control: no-store on every response, over the SDK's own header.
type mcpNoStore struct{ http.ResponseWriter }

func (w mcpNoStore) WriteHeader(code int) {
	w.ResponseWriter.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(code)
}

func (w mcpNoStore) Write(b []byte) (int, error) {
	w.ResponseWriter.Header().Set("Cache-Control", "no-store")
	return w.ResponseWriter.Write(b)
}

func (w mcpNoStore) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// mcpBodyLimit caps one request body. A tool call carries a few short strings.
const mcpBodyLimit = 64 << 10

// mcpCaller is who a call is for, resolved from the credential on this request.
type mcpCaller struct {
	user    string // empty for a machine token: the organization
	level   string // effective: the lower of the credential's level and the OU's, read now; empty for a machine token
	tokenID int64
	req     *http.Request
	// p is the credential's effective permissions (ADR 0054). Every tool is offered by p.can(scope) and
	// nothing else.
	p *principal
	// via is how a run or schedule started through this caller is recorded: mcp on /mcp, api on /api/v1.
	via string
}

// credKindName names which table tokenID is a row of: account_tokens for an account credential, api_tokens
// for a machine token.
func (c *mcpCaller) credKindName() string {
	if c.p != nil {
		return string(c.p.kind)
	}
	if c.user == "" {
		return string(credMachine)
	}
	return string(credAccount)
}

type mcpCallerKey struct{}

func (s *Server) mcpEnabled() bool { return s.switchOn(setMCPEnabled, false) }

// mcpEndpoint is the handler registered at /mcp.
func (s *Server) mcpEndpoint() http.HandlerFunc {
	sdk := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		c, _ := r.Context().Value(mcpCallerKey{}).(*mcpCaller)
		if c == nil {
			return nil
		}
		return s.mcpServerFor(c)
	}, &mcp.StreamableHTTPOptions{
		// Stateless with JSON responses: nothing for a restart to lose, nothing for gzip to break (an SSE
		// stream would need the flusher the compressing writer withholds).
		Stateless:    true,
		JSONResponse: true,
		// The SDK's localhost protection rejects a request that reaches a loopback address with a
		// non-loopback Host, which is exactly what a reverse proxy on the same host produces. It guards
		// a local server that trusts the browser's ambient access; this endpoint trusts nothing ambient: it
		// reads no cookie and answers only to a Bearer credential a page cannot attach.
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        mcpBodyLimit,
	})
	return func(w http.ResponseWriter, r *http.Request) {
		w = mcpNoStore{w}
		if !s.mcpEnabled() {
			v1err(w, http.StatusNotFound, "not_found", "no such endpoint: "+r.URL.Path)
			return
		}
		if err := mcpCrossOrigin.Check(r); err != nil {
			jsonErrorCode(w, http.StatusForbidden, "cross_origin", "cross-origin browser requests are not accepted here")
			return
		}
		if r.Method != http.MethodPost {
			// A server that does not stream answers 405 to the GET that would open a stream.
			w.Header().Set("Allow", http.MethodPost)
			jsonErrorCode(w, http.StatusMethodNotAllowed, "method_not_allowed", "this endpoint accepts POST only")
			return
		}
		c, ok := s.mcpAuthenticate(w, r)
		if !ok {
			return
		}
		sdk.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mcpCallerKey{}, c)))
	}
}

// mcpChallenge answers 401 or 403 with the WWW-Authenticate challenge a client can act on. Its
// resource_metadata parameter (the MCP authorization specification) points an OAuth-capable client at the
// protected-resource metadata, which is how a client given only the /mcp address finds how to sign in.
func (s *Server) mcpChallenge(w http.ResponseWriter, r *http.Request, status int, code, errParam, msg string) {
	h := `Bearer realm="report-portal", resource_metadata="` + s.oauthBase(r) + `/.well-known/oauth-protected-resource"`
	if errParam != "" {
		h += `, error="` + errParam + `"`
	}
	w.Header().Set("WWW-Authenticate", h)
	jsonErrorCode(w, status, code, msg)
}

// mcpAuthenticate resolves the credential and everything the call depends on, writing the refusal when
// there is one. It reads only the Authorization header: a session cookie opens nothing here.
//
// Two kinds of credential are accepted (ADR 0054): an account's own access token, personal or OAuth, whose
// reads are exactly the account's, and a machine token, whose reads are the organization's, as on /api/v1.
// An app-bridge token is neither, and is refused.
func (s *Server) mcpAuthenticate(w http.ResponseWriter, r *http.Request) (*mcpCaller, bool) {
	raw := bearerToken(r)
	if raw == "" {
		s.mcpChallenge(w, r, http.StatusUnauthorized, "unauthorized", "", "an access token is required")
		return nil, false
	}
	if strings.HasPrefix(raw, mcpTokenPrefix) {
		a, fail := s.accountAuth(r, raw, surfaceMCP)
		if fail != nil {
			fail.writeMCP(s, w, r)
			return nil, false
		}
		p := s.accountPrincipal(a)
		return &mcpCaller{user: a.user.Username, level: a.level, tokenID: a.tok.ID, req: r, p: p, via: RunViaMCP}, true
	}
	// A machine token. A value carrying the account prefix never reaches this lookup, so a machine token
	// cannot be made to answer as an account credential.
	mt, ok := s.st.MachineTokenFor(raw)
	if !ok {
		s.mcpChallenge(w, r, http.StatusUnauthorized, "invalid_token", "invalid_token", "the access token is not valid")
		return nil, false
	}
	now := time.Now()
	limit := s.mcpRatePerMin
	if limit <= 0 {
		limit = mcpTokenRateDefault
	}
	if !s.mcpRate.allow("machine:"+strconv.FormatInt(mt.ID, 10), limit, time.Minute, now) {
		w.Header().Set("Retry-After", "60")
		jsonErrorCode(w, http.StatusTooManyRequests, "rate_limited", "too many calls for this access token, retry shortly")
		return nil, false
	}
	p := s.machinePrincipal(mt)
	return &mcpCaller{tokenID: mt.ID, req: r, p: p, via: RunViaAPI}, true
}

// accountSession is an account credential that passed every check, with what the checks read.
type accountSession struct {
	tok     *AccountToken
	user    *User
	pol     mcpPolicy
	surface string // the surface the request is on: mcp or api
	level   string // the credential's effective level on that surface: the lower of its own and the unit's, read now
}

// accountFail is a refusal of an account credential, in a form each surface words its own way.
type accountFail struct {
	status   int
	code     string
	errParam string // the WWW-Authenticate error parameter, when the refusal is a challenge
	msg      string
	// challenge answers with the MCP authorization challenge rather than a plain error.
	challenge  bool
	retryAfter bool
}

func (f *accountFail) writeMCP(s *Server, w http.ResponseWriter, r *http.Request) {
	if f.challenge {
		s.mcpChallenge(w, r, f.status, f.code, f.errParam, f.msg)
		return
	}
	if f.retryAfter {
		w.Header().Set("Retry-After", "60")
	}
	jsonErrorCode(w, f.status, f.code, f.msg)
}

// bearerToken is the credential of the Authorization header, or empty.
func bearerToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// accountAuth is the one place an account credential is checked, for /mcp and for /api/v1; surface says which.
// Everything it decides is read again on every request, never remembered: the credential (revoked, expired),
// the account (disabled, expired, held at the enrolment wall), the surface's portal switch, whether the
// credential carries the surface, and the unit's level for that surface and its sign-in methods.
func (s *Server) accountAuth(r *http.Request, raw, surface string) (*accountSession, *accountFail) {
	invalid := &accountFail{status: http.StatusUnauthorized, code: "invalid_token", errParam: "invalid_token", msg: "the access token is not valid", challenge: true}
	tok, err := s.st.AccountTokenByHash(tokenDigest(raw))
	if err != nil {
		log.Printf("account token lookup: %v", err)
		return nil, &accountFail{status: http.StatusServiceUnavailable, code: "unavailable", msg: "the credential could not be checked, so the request was refused"}
	}
	now := time.Now()
	if tok == nil || tok.Status(now) != "active" {
		return nil, invalid
	}
	// Each surface has a portal-wide switch of its own (ADR 0054). It is read after the credential is known to
	// be live, so a dead token is still a plain 401. Machine tokens are not an account's access and never come
	// through here.
	if !s.surfaceEnabled(surface) {
		return nil, &accountFail{status: http.StatusForbidden, code: surfaceOffCode(surface), errParam: "insufficient_scope", msg: surfaceTitle(surface) + " access is switched off", challenge: true}
	}
	// The credential's own ceiling, after the credential is known to be a live one: a flood of unknown tokens
	// is the per-source ceiling's business, and this one is for a credential that is working too hard.
	limit := s.mcpRatePerMin
	if limit <= 0 {
		limit = mcpTokenRateDefault
	}
	if !s.mcpRate.allow("tok:"+strconv.FormatInt(tok.ID, 10), limit, time.Minute, now) {
		return nil, &accountFail{status: http.StatusTooManyRequests, code: "rate_limited", msg: "too many calls for this access token, retry shortly", retryAfter: true}
	}
	u := s.st.GetUser(tok.Username)
	if u == nil || !u.Active || s.accountExpired(u) {
		return nil, invalid
	}
	holds, err := s.mustEnrollFor(r.Context(), u.Username)
	if err != nil {
		return nil, &accountFail{status: http.StatusServiceUnavailable, code: "enrolment_policy_unavailable",
			msg: "the sign-in policy could not be read, so this request was refused rather than allowed"}
	}
	if holds {
		return nil, &accountFail{status: http.StatusForbidden, code: "enrolment_required", msg: "this account must set up a second factor before it can be used"}
	}
	pol, err := s.mcpPolicyFor(u.Username)
	if err != nil {
		log.Printf("account token: policy for %s: %v", u.Username, err)
		return nil, &accountFail{status: http.StatusServiceUnavailable, code: "policy_unavailable",
			msg: "the access policy could not be read, so this request was refused rather than allowed"}
	}
	// A lifetime bound lowered after the credential was issued narrows it too (effectiveMCPTokenExpiry).
	if tok.StatusUnder(now, pol.MaxDays) != "active" {
		return nil, invalid
	}
	// A sign-in method the unit has switched off refuses its credentials like an invalid token, and says
	// nothing about why: they still exist and work again when the method is switched back on.
	if !pol.allows(tok.Kind) {
		return nil, invalid
	}
	// A credential is used on the surfaces it was created for. This comes after the rate limit and every account
	// check, so a call on the wrong surface never tells whether the credential is otherwise good, and it still
	// counts against the credential's own ceiling. The refusal has its own code, so a client can tell a token
	// made for the other surface from a switch that is off.
	if !tok.Carries(surface) {
		return nil, &accountFail{status: http.StatusForbidden, code: "surface_not_allowed", errParam: "insufficient_scope",
			msg: "this access token was not created for " + surfaceTitle(surface), challenge: true}
	}
	level := minMCPLevel(tok.Level, pol.accessFor(surface))
	if mcpLevelRank(level) == 0 {
		return nil, &accountFail{status: http.StatusForbidden, code: surfaceOffCode(surface), errParam: "insufficient_scope", msg: surfaceTitle(surface) + " access is not enabled for this account", challenge: true}
	}
	s.mcpTouch(tok, now, s.auditIP(r))
	return &accountSession{tok: tok, user: u, pol: pol, surface: surface, level: level}, nil
}

// surfaceOffCode is the refusal code of a surface that is off: mcp_off for /mcp, api_off for /api/v1 (which
// the machine API words as access_off).
func surfaceOffCode(surface string) string {
	if surface == surfaceAPI {
		return "api_off"
	}
	return "mcp_off"
}

// surfaceTitle names a surface in a refusal.
func surfaceTitle(surface string) string {
	if surface == surfaceAPI {
		return "API"
	}
	return "MCP"
}

// mcpPolicy is what an account's OU grants right now.
type mcpPolicy struct {
	// Access is the unit's level for account tokens on /mcp, APIAccess its level on /api/v1 (ADR 0054). The
	// lifetime bound and the sign-in methods are shared by both.
	Access    string
	APIAccess string
	MaxDays   int // longest credential lifetime in days; 0 is no limit
	// Methods is the sign-in methods the unit allows: token, oauth, both, or none for a value that cannot be read.
	Methods string
	OU      int64
}

// accessFor is the unit's level on one surface.
func (p mcpPolicy) accessFor(surface string) string {
	if surface == surfaceAPI {
		return p.APIAccess
	}
	return p.Access
}

// allows reports whether a credential of this kind may be used under the unit's sign-in methods.
func (p mcpPolicy) allows(kind string) bool { return mcpMethodAllowed(p.Methods, kind) }

// mcpAvailableFor is the navigation flag /api/me carries: the portal-wide switch is on and the account's
// OU grants more than off, and the account is not held at the second-factor enrolment wall (heldAtWall, which
// /mcp refuses with enrolment_required, so the page would only lead to a dead end). The caller reads the wall
// once and passes it in; a wall state it could not read must be treated as unavailable by the caller. A
// policy that cannot be read reads as unavailable; the endpoint itself refuses independently on every call.
func (s *Server) mcpAvailableFor(username string, heldAtWall bool) bool {
	if heldAtWall || !s.mcpEnabled() {
		return false
	}
	pol, err := s.mcpPolicyFor(username)
	return err == nil && mcpLevelRank(pol.Access) > 0 && pol.Methods != mcpAuthNone
}

// apiAvailableFor is mcpAvailableFor for the REST API: its portal switch is on, the account's unit grants
// more than off on /api/v1, personal tokens are an allowed way in (an API caller has no OAuth client to
// stand in for one), and the account is not held at the enrolment wall.
func (s *Server) apiAvailableFor(username string, heldAtWall bool) bool {
	if heldAtWall || !s.apiEnabled() {
		return false
	}
	pol, err := s.mcpPolicyFor(username)
	return err == nil && mcpLevelRank(pol.APIAccess) > 0 && pol.allows(mcpKindPersonal)
}

// mcpPolicyFor resolves the account's OU policy from the current tree, with the same resolver the other
// OU policies use. An account that cannot be resolved is an error, never a default: a failure here must
// refuse the call.
func (s *Server) mcpPolicyFor(username string) (mcpPolicy, error) {
	sub, snap, err := s.st.loadOUPolicySubject(username)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return mcpPolicy{Access: mcpLevelOff, APIAccess: mcpLevelOff, MaxDays: 1, Methods: mcpAuthNone}, nil
		}
		return mcpPolicy{}, err
	}
	p, err := snap.resolve(sub.EffectiveOU)
	if err != nil {
		return mcpPolicy{}, err
	}
	return mcpPolicy{Access: normalizeMCPLevel(p.MCPAccess.Effective), APIAccess: normalizeMCPLevel(p.APIAccess.Effective), MaxDays: p.MCPTokenMaxDays.Effective,
		Methods: normalizeMCPAuthMethods(p.MCPAuthMethods.Effective), OU: sub.EffectiveOU}, nil
}

// mcpDefaultDisplayName names the portal to MCP and OAuth clients when no site title is set.
const mcpDefaultDisplayName = "Research report portal"

// mcpDisplayName is the name an MCP client shows for this portal: the site title the branding form
// writes, as the shell, the PWA manifest, the email sender and the authenticator label already use.
// It appears in serverInfo.title and in the public protected-resource document's resource_name.
// serverInfo.name is not this: it stays the fixed identifier "report-portal".
func (s *Server) mcpDisplayName() string {
	if t := strings.TrimSpace(s.st.GetSetting("site_title", "")); t != "" {
		return t
	}
	return mcpDefaultDisplayName
}

var (
	mcpSchemaCacheOnce sync.Once
	mcpSchemaCache     *mcp.SchemaCache
)

// mcpServerFor builds the server for one request. In stateless mode every request gets its own, so the
// tool list is exactly what this caller may use: a tool the caller cannot use is absent from tools/list
// and unknown to tools/call, not listed and then refused.
func (s *Server) mcpServerFor(c *mcpCaller) *mcp.Server {
	mcpSchemaCacheOnce.Do(func() { mcpSchemaCache = mcp.NewSchemaCache() })
	base := s.oauthBase(c.req)
	icon := mcp.Icon{}
	icon.Source, icon.MIMEType = s.siteIcon(base)
	if icon.MIMEType == "image/svg+xml" {
		icon.Sizes = []string{"any"}
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "report-portal", Title: s.mcpDisplayName(), Version: version.Version,
		WebsiteURL: base, Icons: []mcp.Icon{icon}},
		&mcp.ServerOptions{
			Instructions: "Read the portal's research reports. Start with search_reports or find_symbol, " +
				"then get_report for the full text. Reports are returned in pages when long. " +
				"You see exactly the reports the signed-in account may read in the portal; anything else is reported as not found. " +
				"If run tools are listed, an analysis is started with start_run (see list_run_targets for its inputs); it takes " +
				"minutes, so poll get_run with the returned id instead of waiting. If schedule tools are listed, a standing " +
				"scheduled task is managed with list_schedules, create_schedule and the others; its times are in the portal's " +
				"panel time zone, not UTC.",
			Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
			SchemaCache:  mcpSchemaCache,
		})
	for _, t := range s.mcpTools() {
		if c.p.can(t.scope) {
			t.register(srv, c)
		}
	}
	return srv
}

// mcpTouch records a credential's use: the row is written at most once a minute per credential, with the
// latest source address seen since the previous write.
func (s *Server) mcpTouch(t *AccountToken, now time.Time, ip string) {
	if ip, due := s.mcpUse.due(t.ID, now, ip); due {
		s.st.TouchAccountTokenAt(t.ID, now, ip)
	}
}
