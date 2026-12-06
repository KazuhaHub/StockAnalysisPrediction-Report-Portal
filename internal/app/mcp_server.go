package app

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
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
		if !s.mcpEnabled() {
			v1err(w, http.StatusNotFound, "not_found", "no such endpoint: "+r.URL.Path)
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

// mcpChallenge answers 401 or 403 with the WWW-Authenticate challenge a client can act on. The
// resource_metadata parameter the authorization specification describes arrives with the OAuth phase,
// which is what publishes the metadata it would point at.
func mcpChallenge(w http.ResponseWriter, status int, code, errParam, msg string) {
	h := `Bearer realm="report-portal"`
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
		mcpChallenge(w, http.StatusUnauthorized, "unauthorized", "", "an account access token is required")
		return nil, false
	}
	// Only a personal or OAuth access token is an account credential. A machine token never reaches the
	// lookup, whatever its scope: the machine API and webhooks are a system's way in, and a second
	// entrance for the same credential would double the surface for no new capability.
	if !strings.HasPrefix(raw, mcpTokenPrefix) {
		mcpChallenge(w, http.StatusUnauthorized, "invalid_token", "invalid_token", "the access token is not valid")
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
		mcpChallenge(w, http.StatusUnauthorized, "invalid_token", "invalid_token", "the access token is not valid")
		return nil, false
	}
	u := s.st.GetUser(tok.Username)
	if u == nil || !u.Active || s.accountExpired(u) {
		mcpChallenge(w, http.StatusUnauthorized, "invalid_token", "invalid_token", "the access token is not valid")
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
	level := minMCPLevel(tok.Level, pol.Access)
	if mcpLevelRank(level) == 0 {
		mcpChallenge(w, http.StatusForbidden, "mcp_off", "insufficient_scope", "MCP access is not enabled for this account")
		return nil, false
	}
	s.st.TouchAccountToken(tok, now, s.auditIP(r))
	return &mcpCaller{user: u.Username, level: level, tokenID: tok.ID, req: r}, true
}

// mcpPolicy is what an account's OU grants right now.
type mcpPolicy struct {
	Access  string
	MaxDays int
	OU      int64
}

// mcpPolicyFor resolves the account's OU policy from the current tree, with the same resolver the other
// OU policies use. An account that cannot be resolved is an error, never a default: a failure here must
// refuse the call.
func (s *Server) mcpPolicyFor(username string) (mcpPolicy, error) {
	sub, snap, err := s.st.loadOUPolicySubject(username)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return mcpPolicy{Access: mcpLevelOff, MaxDays: 1}, nil
		}
		return mcpPolicy{}, err
	}
	p, err := snap.resolve(sub.EffectiveOU)
	if err != nil {
		return mcpPolicy{}, err
	}
	return mcpPolicy{Access: normalizeMCPLevel(p.MCPAccess.Effective), MaxDays: p.MCPTokenMaxDays.Effective, OU: sub.EffectiveOU}, nil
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
	srv := mcp.NewServer(&mcp.Implementation{Name: "report-portal", Title: "Research report portal", Version: version.Version},
		&mcp.ServerOptions{
			Instructions: "Read the portal's research reports. Start with search_reports or find_symbol, " +
				"then get_report for the full text. Reports are returned in pages when long. " +
				"You see exactly the reports the signed-in account may read in the portal; anything else is reported as not found.",
			Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
			SchemaCache:  mcpSchemaCache,
		})
	for _, t := range s.mcpTools() {
		if mcpLevelRank(c.level) >= mcpLevelRank(t.minLevel) {
			t.register(srv, c)
		}
	}
	return srv
}
