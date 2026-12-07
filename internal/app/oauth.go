package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// OAuth 2.1 for the MCP endpoint (ADR 0050, phase 3), with the portal as authorization server so a client
// given only the /mcp address can discover how to sign in, register itself, and be approved by the person in
// the browser. Authorization code with PKCE (S256 only), public clients only, refresh tokens that rotate.
//
// What lives where: clients are oauth_clients rows; a grant is an account_tokens row of kind "oauth" whose
// token is replaced in place at each refresh; refresh tokens are oauth_refresh_tokens rows; the pending
// consent requests and the authorization codes are in memory, by design (a restart inside their minutes only
// makes the person approve again).

const (
	oauthAccessTTL     = time.Hour
	oauthCodeTTL       = 60 * time.Second
	oauthRequestTTL    = 10 * time.Minute
	oauthRefreshPrefix = "rpr_"
	oauthClientPrefix  = "rpc_"

	oauthClientNameMax   = 100
	oauthRedirectURIsMax = 10
	oauthRedirectURIMax  = 2000
	oauthRegisterBodyMax = 16 << 10
	// oauthRegisterPerHour is the registrations one source address may make in an hour; oauthClientsMax bounds
	// the table whatever the sources. Registration is open by design (RFC 7591), so these are the whole defence
	// against filling it, together with the cleanup of clients that were never used.
	oauthRegisterPerHour = 20
	oauthClientsMax      = 20000
	// oauthMemMax bounds each in-memory table.
	oauthMemMax = 5000

	oauthUnusedClientRetention = 30 * 24 * time.Hour
	oauthIdleClientRetention   = 180 * 24 * time.Hour
)

func (s *Server) oauthNow() time.Time {
	if s.oauthClock != nil {
		return s.oauthClock()
	}
	return time.Now()
}

// oauthBase is the portal's public address, the issuer and the root of every URL the metadata publishes: the
// configured public URL when there is one, else this request's own origin, believing a forwarded scheme only
// from a trusted proxy (the same rule the session cookie's Secure flag follows).
func (s *Server) oauthBase(r *http.Request) string {
	if b := s.publicBaseURL(); b != "" {
		return b
	}
	scheme := "http"
	if requestIsHTTPS(r, s.trustedNets) {
		scheme = "https"
	}
	host := r.Host
	if host == "" || strings.ContainsAny(host, "\"\\ \r\n\t/") {
		host = "localhost"
	}
	return scheme + "://" + host
}

// oauthGate answers 404 like an unrouted path when the portal-wide MCP switch is off, and reports whether the
// request may go on.
func (s *Server) oauthGate(w http.ResponseWriter, r *http.Request) bool {
	oauthCORS(w)
	w.Header().Set("Cache-Control", "no-store")
	if !s.mcpEnabled() {
		v1err(w, http.StatusNotFound, "not_found", "no such endpoint: "+r.URL.Path)
		return false
	}
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, MCP-Protocol-Version")
		w.Header().Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return false
	}
	return true
}

// oauthCORS lets a browser-based client read the discovery documents and call the token endpoints. None of
// these endpoints reads a cookie, so a cross-origin page gains nothing it could not do with curl.
func oauthCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
}

func oauthJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSONStatus(w, status, v)
}

// oauthError is the RFC 6749 error body.
func oauthError(w http.ResponseWriter, status int, code, desc string) {
	oauthJSON(w, status, map[string]any{"error": code, "error_description": desc})
}

func (s *Server) oauthRateOK(r *http.Request, bucket string, limit int, window time.Duration) bool {
	return s.mcpRate.allow("oauth:"+bucket+":"+clientIP(r, s.trustedNets), limit, window, time.Now())
}

// ---------- discovery ----------

// GET /.well-known/oauth-protected-resource (RFC 9728)
func (s *Server) oauthProtectedResource(w http.ResponseWriter, r *http.Request) {
	if !s.oauthGate(w, r) {
		return
	}
	base := s.oauthBase(r)
	oauthJSON(w, http.StatusOK, map[string]any{
		"resource":                 base + "/mcp",
		"authorization_servers":    []string{base},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{"mcp:read", "mcp:account"},
		"resource_name":            "Research report portal",
	})
}

// GET /.well-known/oauth-authorization-server (RFC 8414)
func (s *Server) oauthServerMetadata(w http.ResponseWriter, r *http.Request) {
	if !s.oauthGate(w, r) {
		return
	}
	base := s.oauthBase(r)
	oauthJSON(w, http.StatusOK, map[string]any{
		"issuer":                                     base,
		"authorization_endpoint":                     base + "/oauth/authorize",
		"token_endpoint":                             base + "/oauth/token",
		"registration_endpoint":                      base + "/oauth/register",
		"revocation_endpoint":                        base + "/oauth/revoke",
		"response_types_supported":                   []string{"code"},
		"grant_types_supported":                      []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":           []string{"S256"},
		"token_endpoint_auth_methods_supported":      []string{"none"},
		"revocation_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                           []string{"mcp:read", "mcp:account"},
	})
}

// ---------- client registration ----------

var (
	oauthSchemeRE = regexp.MustCompile(`^[a-z][a-z0-9+.-]{0,63}$`)
	// A custom scheme is how a desktop application receives its callback, but these schemes are never one.
	oauthDeniedSchemes = map[string]bool{
		"javascript": true, "data": true, "file": true, "vbscript": true, "blob": true, "about": true, "ftp": true,
		"ws": true, "wss": true, "chrome": true, "chrome-extension": true, "view-source": true, "jar": true,
		"intent": true, "content": true, "mailto": true, "tel": true, "sms": true, "filesystem": true,
	}
)

func oauthLoopbackHost(h string) bool {
	switch strings.ToLower(h) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// oauthRedirectKind validates a redirect URI a client asks to register and says what it is: "web" (https),
// "local" (http on a loopback address, RFC 8252 section 7.3) or "app" (a custom scheme a desktop application
// handles, RFC 8252 section 7.1). Fragments, user information and the schemes a page can run are refused.
func oauthRedirectKind(raw string) (string, bool) {
	if raw == "" || len(raw) > oauthRedirectURIMax || strings.Contains(raw, "#") || strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	switch {
	case scheme == "https":
		return "web", u.Hostname() != ""
	case scheme == "http":
		return "local", oauthLoopbackHost(u.Hostname())
	case oauthDeniedSchemes[scheme] || !oauthSchemeRE.MatchString(scheme):
		return "", false
	}
	if u.Host == "" && u.Path == "" && u.Opaque == "" {
		return "", false
	}
	return "app", true
}

// oauthRegisteredRedirect is the exact-match rule, with the one exception RFC 8252 makes: on a loopback
// address the port is chosen by the client at run time, so a registered loopback redirect matches the same
// host, path and query on any port. It returns the address to redirect to, which is always built from a
// registered value (never the request's own text): the registered string itself, or for a loopback match
// that string with the port the client asked for.
func oauthRegisteredRedirect(registered []string, given string) (string, bool) {
	for _, r := range registered {
		if r == given {
			return r, true
		}
	}
	g, err := url.Parse(given)
	if err != nil || g.Scheme != "http" || !oauthLoopbackHost(g.Hostname()) {
		return "", false
	}
	for _, r := range registered {
		ru, err := url.Parse(r)
		if err != nil || ru.Scheme != "http" || !strings.EqualFold(ru.Hostname(), g.Hostname()) ||
			ru.EscapedPath() != g.EscapedPath() || ru.RawQuery != g.RawQuery {
			continue
		}
		host := ru.Hostname()
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		if port := g.Port(); port != "" {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				return "", false
			}
			host += ":" + port
		}
		out := *ru
		out.Host = host
		return out.String(), true
	}
	return "", false
}

func cleanOAuthName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > oauthClientNameMax {
		s = string([]rune(s)[:oauthClientNameMax])
	}
	return strings.TrimSpace(s)
}

func randomOAuthString(prefix string, n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// POST /oauth/register (RFC 7591)
//
// Open registration of public clients: anyone may register, which is what lets a client that was given only
// the portal's address connect. A client gains nothing by registering: it still needs a person's approval
// in the browser, and the approval page names the client and shows where it would be sent.
func (s *Server) oauthRegister(w http.ResponseWriter, r *http.Request) {
	if !s.oauthGate(w, r) {
		return
	}
	var in struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
		GrantTypes   []string `json:"grant_types"`
		ResponseType []string `json:"response_types"`
	}
	if err := readJSONLimit(r, &in, oauthRegisterBodyMax); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the registration is not valid JSON")
		return
	}
	if in.AuthMethod != "" && in.AuthMethod != "none" {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "only public clients are supported: token_endpoint_auth_method must be none")
		return
	}
	for _, g := range in.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported grant type "+g)
			return
		}
	}
	for _, t := range in.ResponseType {
		if t != "code" {
			oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported response type "+t)
			return
		}
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > oauthRedirectURIsMax {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "give between 1 and 10 redirect URIs")
		return
	}
	for _, u := range in.RedirectURIs {
		if _, ok := oauthRedirectKind(u); !ok {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "a redirect URI must be https, http on a loopback address, or a custom application scheme, without a fragment")
			return
		}
	}
	// Only a registration that would be stored counts: a malformed one costs nothing to refuse.
	if !s.oauthRateOK(r, "register", oauthRegisterPerHour, time.Hour) {
		w.Header().Set("Retry-After", "3600")
		oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many registrations from this address, try again later")
		return
	}
	if n, err := s.st.CountOAuthClients(); err != nil || n >= oauthClientsMax {
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "client registration is unavailable")
		return
	}
	name := cleanOAuthName(in.ClientName)
	if name == "" {
		name = "Unnamed application"
	}
	id, err := randomOAuthString(oauthClientPrefix, 18)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not register the client")
		return
	}
	now := s.oauthNow()
	if err := s.st.CreateOAuthClient(OAuthClient{ID: id, Name: name, RedirectURIs: in.RedirectURIs, CreatedAt: mcpInstant(now)}); err != nil {
		log.Printf("oauth register: %v", err)
		oauthError(w, http.StatusInternalServerError, "server_error", "could not register the client")
		return
	}
	// Registration is logged, not audited: it changes nothing a person has agreed to.
	log.Printf("oauth: registered client %s %q from %s", id, name, s.auditIP(r))
	oauthJSON(w, http.StatusCreated, map[string]any{
		"client_id": id, "client_id_issued_at": now.Unix(), "client_name": name, "redirect_uris": in.RedirectURIs,
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	})
}

// ---------- the authorization request ----------

// oauthRequest is an authorization request that passed validation and waits for a person's answer.
type oauthRequest struct {
	clientID, redirectURI, challenge, state, resource string
	level                                             string // what the client asked for (scope), a hint for the form
	expires                                           time.Time
}

// oauthCode is an issued authorization code.
type oauthCode struct {
	user, clientID, redirectURI, challenge, level, resource string
	expires                                                 time.Time
	used                                                    bool
	grantID                                                 int64 // the grant a successful exchange created, so a replay can end it
}

type oauthMem struct {
	mu       sync.Mutex
	requests map[string]*oauthRequest
	codes    map[string]*oauthCode
}

func (m *oauthMem) sweep(now time.Time) {
	for k, v := range m.requests {
		if now.After(v.expires) {
			delete(m.requests, k)
		}
	}
	for k, v := range m.codes {
		if now.After(v.expires) {
			delete(m.codes, k)
		}
	}
}

func (m *oauthMem) putRequest(id string, r *oauthRequest, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.requests == nil {
		m.requests = map[string]*oauthRequest{}
	}
	if len(m.requests) >= oauthMemMax {
		m.sweep(now)
		if len(m.requests) >= oauthMemMax {
			return false
		}
	}
	m.requests[id] = r
	return true
}

func (m *oauthMem) peekRequest(id string, now time.Time) *oauthRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.requests[id]
	if r == nil || now.After(r.expires) {
		delete(m.requests, id)
		return nil
	}
	return r
}

// takeRequest removes and returns a request: the answer to it is single use.
func (m *oauthMem) takeRequest(id string, now time.Time) *oauthRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.requests[id]
	delete(m.requests, id)
	if r == nil || now.After(r.expires) {
		return nil
	}
	return r
}

func (m *oauthMem) putCode(code string, c *oauthCode, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.codes == nil {
		m.codes = map[string]*oauthCode{}
	}
	if len(m.codes) >= oauthMemMax {
		m.sweep(now)
		if len(m.codes) >= oauthMemMax {
			return false
		}
	}
	m.codes[code] = c
	return true
}

// useCode marks a code spent and returns it. A code already spent comes back with replay true so the caller
// can end what it bought.
func (m *oauthMem) useCode(code string, now time.Time) (c *oauthCode, replay bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c = m.codes[code]
	if c == nil || now.After(c.expires) {
		delete(m.codes, code)
		return nil, false
	}
	if c.used {
		return c, true
	}
	c.used = true
	return c, false
}

func (m *oauthMem) bindCode(code string, grantID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.codes[code]; c != nil {
		c.grantID = grantID
	}
}

var pkceChallengeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
var pkceVerifierRE = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

// oauthRedirectWith appends parameters to a client's redirect URI, keeping what it already carries.
func oauthRedirectWith(redirect string, params map[string]string) string {
	u, err := url.Parse(redirect)
	if err != nil {
		return redirect
	}
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// GET /oauth/authorize
//
// Validates the request and hands the browser to the SPA's consent page with an opaque request id. A fault in
// the client or the redirect URI is shown on our own page and never redirected (the redirect target cannot be
// trusted); every other fault goes back to the client's registered redirect with the state.
func (s *Server) oauthAuthorize(w http.ResponseWriter, r *http.Request) {
	if !s.oauthGate(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "use GET")
		return
	}
	consentError := func(code string) {
		http.Redirect(w, r, "/oauth/consent?error="+url.QueryEscape(code), http.StatusFound)
	}
	q := r.URL.Query()
	client, err := s.st.OAuthClientByID(q.Get("client_id"))
	if err != nil {
		log.Printf("oauth authorize: %v", err)
		consentError("server_error")
		return
	}
	if client == nil {
		consentError("invalid_client")
		return
	}
	// Nothing below redirects to the client until the address is one it registered: an unknown client or
	// address renders the consent page's error and never leaves the portal (RFC 6749, section 4.1.2.1).
	given := q.Get("redirect_uri")
	if given == "" && len(client.RedirectURIs) == 1 {
		given = client.RedirectURIs[0]
	}
	redirect, ok := oauthRegisteredRedirect(client.RedirectURIs, given)
	if !ok {
		consentError("invalid_redirect")
		return
	}
	state := q.Get("state")
	fail := func(code, desc string) {
		http.Redirect(w, r, oauthRedirectWith(redirect, map[string]string{"error": code, "error_description": desc, "state": state}), http.StatusFound)
	}
	if q.Get("response_type") != "code" {
		fail("unsupported_response_type", "only response_type=code is supported")
		return
	}
	if q.Get("code_challenge_method") != "S256" || !pkceChallengeRE.MatchString(q.Get("code_challenge")) {
		fail("invalid_request", "PKCE with code_challenge_method=S256 is required")
		return
	}
	resource := q.Get("resource")
	if resource != "" && strings.TrimRight(resource, "/") != s.oauthBase(r)+"/mcp" {
		fail("invalid_target", "the resource must be this portal's /mcp address")
		return
	}
	level := mcpLevelRead
	if strings.Contains(" "+q.Get("scope")+" ", " mcp:account ") {
		level = mcpLevelAccount
	}
	id, err := randomOAuthString("", 32)
	if err != nil {
		fail("server_error", "could not start the request")
		return
	}
	now := s.oauthNow()
	if !s.oauthRateOK(r, "authorize", 60, time.Minute) || !s.oauth.putRequest(id, &oauthRequest{clientID: client.ID, redirectURI: redirect,
		challenge: q.Get("code_challenge"), state: state, resource: resource, level: level, expires: now.Add(oauthRequestTTL)}, now) {
		fail("temporarily_unavailable", "too many requests, try again shortly")
		return
	}
	http.Redirect(w, r, "/oauth/consent?request="+url.QueryEscape(id), http.StatusFound)
}

// ---------- the consent page's API ----------

// oauthRedirectInfo is what the consent page shows of the place the client would be sent to.
func oauthRedirectInfo(raw string) map[string]any {
	kind, _ := oauthRedirectKind(raw)
	u, _ := url.Parse(raw)
	host := ""
	if u != nil {
		switch kind {
		case "app":
			host = u.Scheme + "://"
		default:
			host = u.Host
		}
	}
	return map[string]any{"uri": raw, "kind": kind, "host": host}
}

// allowedOAuthLevels is the levels an account's unit lets it grant, lowest first.
func allowedOAuthLevels(access string) []string {
	out := []string{}
	for _, l := range []string{mcpLevelRead, mcpLevelAccount} {
		if mcpLevelRank(l) <= mcpLevelRank(access) {
			out = append(out, l)
		}
	}
	return out
}

// mcpGrantWindow is how long a refresh token issued now stays usable: the unit's longest credential lifetime,
// read at the time of issue. It is the one place that turns that policy into a duration for OAuth grants.
func mcpGrantWindow(maxDays int) time.Duration {
	return time.Duration(normalizeMCPTokenMaxDays(maxDays)) * 24 * time.Hour
}

// GET /api/oauth/requests/{id}
func (s *Server) apiOAuthRequestInfo(w http.ResponseWriter, r *http.Request, user string) {
	w.Header().Set("Cache-Control", "no-store")
	req := s.oauth.peekRequest(r.PathValue("id"), s.oauthNow())
	if req == nil {
		mcpRefusal(w, http.StatusGone, "oauth_request_expired")
		return
	}
	client, err := s.st.OAuthClientByID(req.clientID)
	if err != nil || client == nil {
		mcpRefusal(w, http.StatusGone, "oauth_request_expired")
		return
	}
	pol, err := s.mcpPolicyFor(user)
	if err != nil {
		log.Printf("oauth consent: policy: %v", err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	allowed := []string{}
	if s.mcpEnabled() {
		allowed = allowedOAuthLevels(pol.Access)
	}
	def := ""
	if len(allowed) > 0 {
		def = allowed[0]
		if req.level != "" && mcpLevelRank(req.level) <= mcpLevelRank(allowed[len(allowed)-1]) {
			def = req.level
		}
	}
	writeJSON(w, map[string]any{
		"enabled": s.mcpEnabled(), "access": pol.Access, "allowed_levels": allowed, "default_level": def,
		"lifetime_days": normalizeMCPTokenMaxDays(pol.MaxDays),
		"client":        map[string]any{"id": client.ID, "name": client.Name},
		"redirect":      oauthRedirectInfo(req.redirectURI),
	})
}

var oauthDecisionOrigin = http.NewCrossOriginProtection()

// POST /api/oauth/requests/{id}/decision
//
// The person's answer. It is a session request like every other, with the guards a credential-issuing action
// has: a same-origin check (a page of another site cannot post it, whatever cookie the browser holds), and, for
// an approval, the step-up creating a personal token asks for, since an approval too is a credential that
// outlives the session that gave it.
func (s *Server) apiOAuthDecision(w http.ResponseWriter, r *http.Request, user string) {
	w.Header().Set("Cache-Control", "no-store")
	if err := oauthDecisionOrigin.Check(r); err != nil {
		jsonErrorCode(w, http.StatusForbidden, "cross_origin", "cross-origin requests are not accepted here")
		return
	}
	if !s.mcpEnabled() {
		v1err(w, http.StatusNotFound, "not_found", "no such endpoint: "+r.URL.Path)
		return
	}
	var in struct {
		Allow bool   `json:"allow"`
		Level string `json:"level"`
	}
	if err := readJSON(r, &in); err != nil {
		mcpRefusal(w, http.StatusBadRequest, "bad_request")
		return
	}
	id := r.PathValue("id")
	now := s.oauthNow()
	req := s.oauth.peekRequest(id, now)
	if req == nil {
		mcpRefusal(w, http.StatusGone, "oauth_request_expired")
		return
	}
	client, err := s.st.OAuthClientByID(req.clientID)
	if err != nil || client == nil {
		mcpRefusal(w, http.StatusGone, "oauth_request_expired")
		return
	}
	if !in.Allow {
		if s.oauth.takeRequest(id, now) == nil {
			mcpRefusal(w, http.StatusGone, "oauth_request_expired")
			return
		}
		writeJSON(w, map[string]any{"redirect": oauthRedirectWith(req.redirectURI, map[string]string{"error": "access_denied", "state": req.state})})
		return
	}
	pol, err := s.mcpPolicyFor(user)
	if err != nil {
		log.Printf("oauth consent: policy: %v", err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	if mcpLevelRank(pol.Access) == 0 {
		mcpRefusal(w, http.StatusForbidden, "mcp_off")
		return
	}
	if in.Level != mcpLevelRead && in.Level != mcpLevelAccount {
		mcpRefusal(w, http.StatusBadRequest, "mcp_level_value")
		return
	}
	if mcpLevelRank(in.Level) > mcpLevelRank(pol.Access) {
		mcpRefusal(w, http.StatusForbidden, "mcp_level_over_policy")
		return
	}
	if !s.requireStepUp(w, r, user) {
		return
	}
	if s.oauth.takeRequest(id, now) == nil {
		mcpRefusal(w, http.StatusGone, "oauth_request_expired")
		return
	}
	code, err := randomOAuthString("", 32)
	if err != nil || !s.oauth.putCode(code, &oauthCode{user: user, clientID: client.ID, redirectURI: req.redirectURI, challenge: req.challenge,
		level: in.Level, resource: req.resource, expires: now.Add(oauthCodeTTL)}, now) {
		jsonError(w, http.StatusServiceUnavailable, "could not issue the approval, try again")
		return
	}
	s.st.TouchOAuthClient(client.ID, now)
	host, _ := oauthRedirectInfo(req.redirectURI)["host"].(string)
	s.recordChange(r, user, AuditOAuthConsent, "oauth_client", client.ID,
		map[string]any{"client_name": client.Name, "redirect_host": host, "level": in.Level})
	writeJSON(w, map[string]any{"redirect": oauthRedirectWith(req.redirectURI, map[string]string{"code": code, "state": req.state})})
}

// ---------- the token endpoint ----------

// POST /oauth/token
func (s *Server) oauthToken(w http.ResponseWriter, r *http.Request) {
	if !s.oauthGate(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "the request is not a valid form")
		return
	}
	grant := r.PostForm.Get("grant_type")
	if grant != "authorization_code" && grant != "refresh_token" {
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "use authorization_code or refresh_token")
		return
	}
	client, err := s.st.OAuthClientByID(r.PostForm.Get("client_id"))
	if err != nil {
		log.Printf("oauth token: %v", err)
		oauthError(w, http.StatusInternalServerError, "server_error", "the request could not be checked")
		return
	}
	if client == nil {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "unknown client")
		return
	}
	if grant == "authorization_code" {
		s.oauthExchangeCode(w, r, client)
		return
	}
	s.oauthRefreshGrant(w, r, client)
}

// oauthIssue is the secrets of one access and refresh pair.
type oauthIssue struct {
	access, accessHash, accessPrefix, refresh, refreshHash string
}

func newOAuthIssue() (oauthIssue, error) {
	var i oauthIssue
	var err error
	if i.access, i.accessHash, i.accessPrefix, err = newMCPToken(); err != nil {
		return i, err
	}
	if i.refresh, err = randomOAuthString(oauthRefreshPrefix, 32); err != nil {
		return i, err
	}
	i.refreshHash = tokenDigest(i.refresh)
	return i, nil
}

func oauthTokenResponse(w http.ResponseWriter, i oauthIssue, level string) {
	oauthJSON(w, http.StatusOK, map[string]any{
		"access_token": i.access, "token_type": "Bearer", "expires_in": int(oauthAccessTTL / time.Second),
		"refresh_token": i.refresh, "scope": "mcp:" + level,
	})
}

func (s *Server) oauthExchangeCode(w http.ResponseWriter, r *http.Request, client *OAuthClient) {
	form := r.PostForm
	now := s.oauthNow()
	code := form.Get("code")
	c, replay := s.oauth.useCode(code, now)
	if c == nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the authorization code is invalid or has expired")
		return
	}
	if replay {
		// A code presented twice means somebody other than the first holder has it: end what it bought.
		if c.grantID != 0 {
			if ended, err := s.st.EndOAuthGrant(c.grantID, "system", now); err == nil && ended {
				s.recordChange(r, "system", AuditMCPTokenRevoke, "mcp_token", itoa64(c.grantID),
					map[string]any{"by": "system", "reason": "code_reuse", "holder": c.user, "client_id": c.clientID})
			}
		}
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the authorization code was already used")
		return
	}
	verifier := form.Get("code_verifier")
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	switch {
	case c.clientID != client.ID, form.Get("redirect_uri") != c.redirectURI:
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the code was not issued for this client and redirect URI")
		return
	case !pkceVerifierRE.MatchString(verifier), subtle.ConstantTimeCompare([]byte(computed), []byte(c.challenge)) != 1:
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the PKCE verifier does not match")
		return
	}
	if res := form.Get("resource"); res != "" && c.resource != "" && strings.TrimRight(res, "/") != strings.TrimRight(c.resource, "/") {
		oauthError(w, http.StatusBadRequest, "invalid_target", "the resource differs from the one approved")
		return
	}
	u := s.st.GetUser(c.user)
	if u == nil || !u.Active || s.accountExpired(u) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the account can no longer be used")
		return
	}
	pol, err := s.mcpPolicyFor(c.user)
	if err != nil {
		log.Printf("oauth token: policy: %v", err)
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "the access policy could not be read")
		return
	}
	level := minMCPLevel(c.level, pol.Access)
	if mcpLevelRank(level) == 0 {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "MCP access is not enabled for this account")
		return
	}
	i, err := newOAuthIssue()
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not issue the tokens")
		return
	}
	tok := AccountToken{Username: c.user, Name: client.Name, Kind: mcpKindOAuth, Prefix: i.accessPrefix, Level: c.level, ClientID: client.ID,
		CreatedAt: mcpInstant(now), ExpiresAt: mcpInstant(now.Add(oauthAccessTTL))}
	refreshEnds := mcpInstant(now.Add(mcpGrantWindow(pol.MaxDays)))
	id, replaced, err := s.st.CreateOAuthGrant(tok, i.accessHash, i.refreshHash, refreshEnds, now, mcpLiveTokensMax)
	if errors.Is(err, errMCPTokenCap) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "this account holds too many access tokens; revoke one first")
		return
	}
	if err != nil {
		log.Printf("oauth token: grant: %v", err)
		oauthError(w, http.StatusInternalServerError, "server_error", "could not issue the tokens")
		return
	}
	s.oauth.bindCode(code, id)
	s.st.TouchOAuthClient(client.ID, now)
	for _, old := range replaced {
		s.recordChange(r, c.user, AuditMCPTokenRevoke, "mcp_token", itoa64(old),
			map[string]any{"by": "replaced", "holder": c.user, "name": client.Name, "level": c.level})
	}
	s.recordChange(r, c.user, AuditMCPTokenCreate, "mcp_token", itoa64(id),
		map[string]any{"name": client.Name, "kind": mcpKindOAuth, "level": c.level, "client_id": client.ID, "idle_days": normalizeMCPTokenMaxDays(pol.MaxDays)})
	oauthTokenResponse(w, i, level)
}

func (s *Server) oauthRefreshGrant(w http.ResponseWriter, r *http.Request, client *OAuthClient) {
	invalid := func(desc string) { oauthError(w, http.StatusBadRequest, "invalid_grant", desc) }
	raw := r.PostForm.Get("refresh_token")
	if !strings.HasPrefix(raw, oauthRefreshPrefix) {
		invalid("the refresh token is invalid")
		return
	}
	rt, err := s.st.OAuthRefreshByHash(tokenDigest(raw))
	if err != nil {
		log.Printf("oauth refresh: %v", err)
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "the refresh token could not be checked")
		return
	}
	if rt == nil || rt.Grant.ClientID != client.ID || rt.Grant.Kind != mcpKindOAuth {
		invalid("the refresh token is invalid")
		return
	}
	grant := rt.Grant
	if grant.RevokedAt != "" {
		invalid("the refresh token has been revoked")
		return
	}
	now := s.oauthNow()
	reuse := func() {
		// A spent refresh token presented again: the chain may be in two hands, so it ends.
		if ended, err := s.st.EndOAuthGrant(grant.ID, "system", now); err == nil && ended {
			detail := map[string]any{"reason": "refresh_reuse", "holder": grant.Username, "name": grant.Name, "client_id": client.ID}
			s.recordChange(r, "system", AuditOAuthRefreshReuse, "mcp_token", itoa64(grant.ID), detail)
			s.recordChange(r, "system", AuditMCPTokenRevoke, "mcp_token", itoa64(grant.ID),
				map[string]any{"by": "system", "reason": "refresh_reuse", "holder": grant.Username, "name": grant.Name, "level": grant.Level})
		}
		invalid("the refresh token was already used")
	}
	if rt.RotatedAt != "" {
		reuse()
		return
	}
	if rt.ExpiresAt <= mcpInstant(now) {
		invalid("the connection was idle for too long")
		return
	}
	u := s.st.GetUser(grant.Username)
	if u == nil || !u.Active || s.accountExpired(u) {
		invalid("the account can no longer be used")
		return
	}
	pol, err := s.mcpPolicyFor(grant.Username)
	if err != nil {
		log.Printf("oauth refresh: policy: %v", err)
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "the access policy could not be read")
		return
	}
	level := minMCPLevel(grant.Level, pol.Access)
	if mcpLevelRank(level) == 0 {
		invalid("MCP access is not enabled for this account")
		return
	}
	// Idle expiry follows the unit's limit as it is now: a grant last used longer ago than the limit allows is
	// refused even if its stored expiry is later, so lowering the limit applies at the next refresh. The
	// last use of the chain is the moment its current access token was issued, an hour before it expires.
	window := mcpGrantWindow(pol.MaxDays)
	if last, perr := time.Parse(time.RFC3339, grant.ExpiresAt); perr == nil && !last.Add(-oauthAccessTTL).Add(window).After(now) {
		invalid("the connection was idle for longer than this account's limit")
		return
	}
	i, err := newOAuthIssue()
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not issue the tokens")
		return
	}
	fresh, err := s.st.RotateOAuthGrant(rt, i.accessHash, i.accessPrefix, mcpInstant(now.Add(oauthAccessTTL)), i.refreshHash, mcpInstant(now.Add(window)), now)
	if errors.Is(err, errOAuthGrantEnded) {
		invalid("the refresh token has been revoked")
		return
	}
	if err != nil {
		log.Printf("oauth refresh: rotate: %v", err)
		oauthError(w, http.StatusInternalServerError, "server_error", "could not issue the tokens")
		return
	}
	if !fresh {
		reuse()
		return
	}
	s.st.TouchOAuthClient(client.ID, now)
	oauthTokenResponse(w, i, level)
}

// ---------- revocation ----------

// POST /oauth/revoke (RFC 7009)
//
// Ends the grant a token belongs to. It answers 200 whatever the token was, so it cannot be used to find out
// which values exist; a token that belongs to another client is left alone.
func (s *Server) oauthRevoke(w http.ResponseWriter, r *http.Request) {
	if !s.oauthGate(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "the request is not a valid form")
		return
	}
	raw := r.PostForm.Get("token")
	clientID := r.PostForm.Get("client_id")
	var grant *AccountToken
	switch {
	case strings.HasPrefix(raw, oauthRefreshPrefix):
		if rt, err := s.st.OAuthRefreshByHash(tokenDigest(raw)); err == nil && rt != nil {
			grant = &rt.Grant
		}
	case strings.HasPrefix(raw, mcpTokenPrefix):
		if t, err := s.st.AccountTokenByHash(tokenDigest(raw)); err == nil && t != nil && t.Kind == mcpKindOAuth {
			grant = t
		}
	}
	if grant != nil && clientID != "" && grant.ClientID == clientID && grant.RevokedAt == "" {
		if ended, err := s.st.EndOAuthGrant(grant.ID, "client", s.oauthNow()); err == nil && ended {
			s.recordChange(r, grant.Username, AuditMCPTokenRevoke, "mcp_token", itoa64(grant.ID),
				map[string]any{"by": "client", "holder": grant.Username, "name": grant.Name, "level": grant.Level})
		}
	}
	oauthJSON(w, http.StatusOK, map[string]any{})
}
