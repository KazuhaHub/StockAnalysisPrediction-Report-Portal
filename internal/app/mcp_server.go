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
// session id, no server-initiated messages, no SSE stream. Every call is made by an account through one
// of its own credentials (account_tokens); machine tokens (api_tokens) are not accepted here. Everything
// that decides what the call may do is resolved again on every request, never remembered: the credential
// (revoked, expired), the account (disabled, expired, held at the enrolment wall) and the OU's MCP level.

// setMCPEnabled is the portal-wide switch (a meta key). Off, the endpoint answers 404 like any
// unrouted path.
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
	user    string
	level   string // effective: the lower of the credential's level and the OU's, read now
	tokenID int64
	req     *http.Request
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
func (s *Server) mcpAuthenticate(w http.ResponseWriter, r *http.Request) (*mcpCaller, bool) {
	raw := ""
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		raw = strings.TrimSpace(h[7:])
	}
	if raw == "" {
		s.mcpChallenge(w, r, http.StatusUnauthorized, "unauthorized", "", "an account access token is required")
		return nil, false
	}
	// Only a personal or OAuth access token is an account credential. A machine token never reaches the
	// lookup, whatever its scope: the machine API and webhooks are a system's way in, and a second
	// entrance for the same credential would double the surface for no new capability.
	if !strings.HasPrefix(raw, mcpTokenPrefix) {
		s.mcpChallenge(w, r, http.StatusUnauthorized, "invalid_token", "invalid_token", "the access token is not valid")
		return nil, false
	}
	tok, err := s.st.AccountTokenByHash(tokenDigest(raw))
	if err != nil {
		log.Printf("mcp: token lookup: %v", err)
		jsonErrorCode(w, http.StatusServiceUnavailable, "unavailable", "the credential could not be checked, so the request was refused")
		return nil, false
	}
	now := time.Now()
	if tok == nil || tok.Status(now) != "active" {
		s.mcpChallenge(w, r, http.StatusUnauthorized, "invalid_token", "invalid_token", "the access token is not valid")
		return nil, false
	}
	// The credential's own ceiling, after the credential is known to be a live one: a flood of unknown tokens
	// is the per-source ceiling's business, and this one is for a credential that is working too hard.
	limit := s.mcpRatePerMin
	if limit <= 0 {
		limit = mcpTokenRateDefault
	}
	if !s.mcpRate.allow("tok:"+strconv.FormatInt(tok.ID, 10), limit, time.Minute, now) {
		w.Header().Set("Retry-After", "60")
		jsonErrorCode(w, http.StatusTooManyRequests, "rate_limited", "too many calls for this access token, retry shortly")
		return nil, false
	}
	u := s.st.GetUser(tok.Username)
	if u == nil || !u.Active || s.accountExpired(u) {
		s.mcpChallenge(w, r, http.StatusUnauthorized, "invalid_token", "invalid_token", "the access token is not valid")
		return nil, false
	}
	holds, err := s.mustEnrollFor(r.Context(), u.Username)
	if err != nil {
		jsonErrorCode(w, http.StatusServiceUnavailable, "enrolment_policy_unavailable",
			"the sign-in policy could not be read, so this request was refused rather than allowed")
		return nil, false
	}
	if holds {
		jsonErrorCode(w, http.StatusForbidden, "enrolment_required", "this account must set up a second factor before it can be used")
		return nil, false
	}
	pol, err := s.mcpPolicyFor(u.Username)
	if err != nil {
		log.Printf("mcp: policy for %s: %v", u.Username, err)
		jsonErrorCode(w, http.StatusServiceUnavailable, "policy_unavailable", "the access policy could not be read, so this request was refused rather than allowed")
		return nil, false
	}
	// A lifetime bound lowered after the credential was issued narrows it too (effectiveMCPTokenExpiry).
	if tok.StatusUnder(now, pol.MaxDays) != "active" {
		s.mcpChallenge(w, r, http.StatusUnauthorized, "invalid_token", "invalid_token", "the access token is not valid")
		return nil, false
	}
	// A sign-in method the unit has switched off refuses its credentials like an invalid token, and says
	// nothing about why: they still exist and work again when the method is switched back on.
	if !pol.allows(tok.Kind) {
		s.mcpChallenge(w, r, http.StatusUnauthorized, "invalid_token", "invalid_token", "the access token is not valid")
		return nil, false
	}
	level := minMCPLevel(tok.Level, pol.Access)
	if mcpLevelRank(level) == 0 {
		s.mcpChallenge(w, r, http.StatusForbidden, "mcp_off", "insufficient_scope", "MCP access is not enabled for this account")
		return nil, false
	}
	s.mcpTouch(tok, now, s.auditIP(r))
	return &mcpCaller{user: u.Username, level: level, tokenID: tok.ID, req: r}, true
}

// mcpPolicy is what an account's OU grants right now.
type mcpPolicy struct {
	Access  string
	MaxDays int // longest credential lifetime in days; 0 is no limit
	// Methods is the sign-in methods the unit allows: token, oauth, both, or none for a value that cannot be read.
	Methods string
	OU      int64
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

// mcpPolicyFor resolves the account's OU policy from the current tree, with the same resolver the other
// OU policies use. An account that cannot be resolved is an error, never a default: a failure here must
// refuse the call.
func (s *Server) mcpPolicyFor(username string) (mcpPolicy, error) {
	sub, snap, err := s.st.loadOUPolicySubject(username)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return mcpPolicy{Access: mcpLevelOff, MaxDays: 1, Methods: mcpAuthNone}, nil
		}
		return mcpPolicy{}, err
	}
	p, err := snap.resolve(sub.EffectiveOU)
	if err != nil {
		return mcpPolicy{}, err
	}
	return mcpPolicy{Access: normalizeMCPLevel(p.MCPAccess.Effective), MaxDays: p.MCPTokenMaxDays.Effective,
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
	runOK := func() bool { return false }
	if mcpLevelRank(c.level) >= mcpLevelRank(mcpLevelAccount) {
		runOK = sync.OnceValue(func() bool { return s.mcpRunAvailable(c) }) // read once for the request's tools
	}
	scheduleOK := sync.OnceValue(func() bool { return runOK() && s.mcpScheduleAvailable(c) })
	for _, t := range s.mcpTools() {
		if mcpLevelRank(c.level) >= mcpLevelRank(t.minLevel) && (!t.needsRun || runOK()) && (!t.needsSchedule || scheduleOK()) {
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
