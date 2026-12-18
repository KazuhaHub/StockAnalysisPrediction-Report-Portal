package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log"
	"net"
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
	// oauthMemMax bounds each in-memory table. A pending authorization request is also bounded per client and
	// per source, so one actor cannot fill the table; when a bound is reached the oldest request goes.
	oauthMemMax            = 5000
	oauthRequestsPerClient = 10
	oauthRequestsPerSource = 20

	// A client that was registered and never used is useless after a day: nothing a person approved depends on it.
	oauthUnusedClientRetention = 24 * time.Hour
	oauthIdleClientRetention   = 180 * 24 * time.Hour

	// oauthRefreshGrace is how long after a rotation the spent refresh token is still only "already used": a
	// retry after a lost response, or two processes refreshing at once, is not theft. After it, reuse ends the
	// grant. A rotated row is kept a day beyond the grace window, then removed.
	oauthRefreshGrace     = 60 * time.Second
	oauthRotatedRetention = 24 * time.Hour

	// The longest state and resource kept for a pending request, in bytes: the table holds thousands of rows.
	oauthStateMax    = 512
	oauthResourceMax = 1024

	// oauthFreshSignIn is how recent a sign-in must be to stand in for the step-up proof on the consent page.
	oauthFreshSignIn = 5 * time.Minute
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

// oauthSource names who a request comes from for limits: the whole address for IPv4, the /64 for IPv6 (one
// subscriber commonly holds a whole /64, so keying by address would let it pick a fresh source at will).
func oauthSource(r *http.Request, trusted []*net.IPNet) string {
	raw := clientIP(r, trusted)
	ip := net.ParseIP(raw)
	if ip == nil {
		return raw
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

func (s *Server) oauthRateOK(r *http.Request, bucket string, limit int, window time.Duration) bool {
	return s.mcpRate.allow("oauth:"+bucket+":"+oauthSource(r, s.trustedNets), limit, window, time.Now())
}

// oauthSameResource compares an RFC 8707 resource with this portal's /mcp address by host and path, not by
// scheme: behind a TLS-terminating proxy the portal may see http while the client correctly says https.
func oauthSameResource(given, want string) bool {
	g, err := url.Parse(strings.TrimSpace(given))
	w, err2 := url.Parse(want)
	if err != nil || err2 != nil || g.Host == "" || (g.Scheme != "https" && g.Scheme != "http") || g.RawQuery != "" || g.Fragment != "" {
		return false
	}
	return strings.EqualFold(g.Host, w.Host) && strings.TrimRight(g.Path, "/") == strings.TrimRight(w.Path, "/")
}

// recentSignIn reports whether this request's session was created within the last oauthFreshSignIn. A
// person who has just typed their password does not need to type it again to approve an app in the same
// minute; an older session (or none) does. Uses the session's own start, so there is nothing new to store.
func (s *Server) recentSignIn(r *http.Request, user string) bool {
	id := sessionID(r)
	// A legacy cookie upgraded on this request has a fresh row but no sign-in behind it.
	if id == "" || strings.HasPrefix(id, "legacy-") {
		return false
	}
	now := time.Now().Unix()
	var created int64
	err := s.st.queryRow(`SELECT created_at FROM user_sessions WHERE id=? AND username=? AND revoked=0 AND expires_at>?`, id, user, now).Scan(&created)
	return err == nil && now-created <= int64(oauthFreshSignIn/time.Second) && created <= now+60
}

func (s *Server) oauthClientsLimit() int {
	if s.oauthClientsCap > 0 {
		return s.oauthClientsCap
	}
	return oauthClientsMax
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
		"scopes_supported":         oauthScopesSupported(),
		"resource_name":            s.mcpDisplayName(),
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
		"scopes_supported":                           oauthScopesSupported(),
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
		"search-ms": true, "jnlp": true, "itms-services": true,
		"shell": true, "cmd": true, "powershell": true, "mshta": true, "res": true, "ms-settings": true, "ms-msdt": true,
		"smb": true, "ldap": true, "moz-extension": true, "steam": true,
	}
)

func oauthLoopbackHost(h string) bool {
	switch strings.ToLower(h) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// oauthSchemeDenied is the second layer behind the dotted-scheme rule: schemes the operating system or a
// browser handles for other purposes, matched on the whole scheme and on its first label.
func oauthSchemeDenied(scheme string) bool {
	label, _, _ := strings.Cut(scheme, ".")
	for _, s := range []string{scheme, label} {
		if oauthDeniedSchemes[s] || strings.HasPrefix(s, "ms-") {
			return true
		}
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
	case !oauthSchemeRE.MatchString(scheme), oauthSchemeDenied(scheme):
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
		// Controls and format characters (bidi overrides, zero-width joiners) could make a name read as another.
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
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
	if !s.makeRoomForClient() {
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

// makeRoomForClient keeps the client table under its cap by evicting the oldest clients that were never used
// and hold no grant, rather than refusing registrations: a flood of throwaway clients then only pushes out its
// own kind. It reports false when the table is full of clients that matter.
func (s *Server) makeRoomForClient() bool {
	limit := s.oauthClientsLimit()
	n, err := s.st.CountOAuthClients()
	if err != nil {
		return false
	}
	if n < limit {
		return true
	}
	if _, err := s.st.EvictUnusedOAuthClients(n - limit + 1); err != nil {
		log.Printf("oauth register: evict: %v", err)
		return false
	}
	n, err = s.st.CountOAuthClients()
	return err == nil && n < limit
}

// ---------- the authorization request ----------

// oauthRequest is an authorization request that passed validation and waits for a person's answer.
type oauthRequest struct {
	clientID, redirectURI, challenge, state, resource string
	level                                             string     // what the client asked for (scope), a hint for the form
	requested                                         scopeGrant // the resource:level scopes the client named, which the form ticks by default
	redirectGiven                                     bool       // redirect_uri was in the request, so the token request must repeat it
	source                                            string     // who started it, for the per-source bound
	created, expires                                  time.Time
}

// oauthCode is an issued authorization code.
type oauthCode struct {
	user, clientID, redirectURI, challenge, level, resource string
	scopes                                                  string // the grant the person approved, canonical; empty when the approval named none
	redirectGiven                                           bool
	expires                                                 time.Time
	used                                                    bool
	bound                                                   bool  // the grant the exchange created is recorded in grantID
	replayed                                                bool  // presented again before the grant was recorded
	grantID                                                 int64 // the grant a successful exchange created, so a replay can end it
}

type oauthMem struct {
	max      int // the table bound; zero is oauthMemMax (a test sets it lower)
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

func (m *oauthMem) limit() int {
	if m.max > 0 {
		return m.max
	}
	return oauthMemMax
}

// evictOldestRequest drops the oldest request that match accepts; the caller holds the lock.
func (m *oauthMem) evictOldestRequest(match func(*oauthRequest) bool) {
	var oldestID string
	var oldest time.Time
	for id, q := range m.requests {
		if match(q) && (oldestID == "" || q.created.Before(oldest)) {
			oldestID, oldest = id, q.created
		}
	}
	delete(m.requests, oldestID)
}

func (m *oauthMem) countRequests(match func(*oauthRequest) bool) int {
	n := 0
	for _, q := range m.requests {
		if match(q) {
			n++
		}
	}
	return n
}

// putRequest stores a pending request. It never refuses: when the client's, the source's or the whole table's
// bound is reached the oldest request in that scope is dropped, so a flood from one actor displaces only its
// own requests and the newest request always survives.
func (m *oauthMem) putRequest(id string, r *oauthRequest, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.requests == nil {
		m.requests = map[string]*oauthRequest{}
	}
	m.sweep(now)
	r.created = now
	byClient := func(q *oauthRequest) bool { return q.clientID == r.clientID }
	bySource := func(q *oauthRequest) bool { return q.source == r.source }
	all := func(*oauthRequest) bool { return true }
	for m.countRequests(byClient) >= oauthRequestsPerClient {
		m.evictOldestRequest(byClient)
	}
	for m.countRequests(bySource) >= oauthRequestsPerSource {
		m.evictOldestRequest(bySource)
	}
	for len(m.requests) >= m.limit() {
		m.evictOldestRequest(all)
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
	if len(m.codes) >= m.limit() {
		m.sweep(now)
		if len(m.codes) >= m.limit() {
			return false
		}
	}
	m.codes[code] = c
	return true
}

// useCode redeems a code. check, when set, runs on the code first (client, redirect and PKCE) and a non-empty
// answer refuses the attempt without spending the code, so a wrong verifier from somebody who only saw the
// code cannot burn it; a correct client with a correct verifier spends it, once. A code already spent comes
// back with replay true so the caller can end what it bought; if that grant is not recorded yet the replay
// is remembered and bindCode reports it. The returned code is a copy.
func (m *oauthMem) useCode(code string, now time.Time, check func(*oauthCode) string) (c *oauthCode, replay bool, problem string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	live := m.codes[code]
	if live == nil || now.After(live.expires) {
		delete(m.codes, code)
		return nil, false, ""
	}
	if live.used {
		if !live.bound {
			live.replayed = true
		}
		cp := *live
		return &cp, true, ""
	}
	if check != nil {
		if p := check(live); p != "" {
			cp := *live
			return &cp, false, p
		}
	}
	live.used = true
	cp := *live
	return &cp, false, ""
}

// bindCode records the grant a spent code bought and reports whether the code was presented again before
// that, in which case the caller ends the grant itself.
func (m *oauthMem) bindCode(code string, grantID int64) (replayed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.codes[code]; c != nil {
		c.grantID, c.bound = grantID, true
		return c.replayed
	}
	return false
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
// Validates the request and hands the browser to the SPA's consent page with an opaque request id. Every fault,
// whether in the client, the redirect address, the PKCE parameters or the resource, is shown on our own consent
// page: nothing is redirected to the client's address until a signed-in person has chosen Allow or Deny (the
// only redirects there are the answers to that choice). A request that fails validation has proved nothing
// about the address it names, and an unauthenticated visitor must not be able to bounce the browser anywhere.
// A unit that does not allow OAuth is no exception: its refusal is explained on the consent page, whose
// "Return to the app" button sends access_denied back through the ordinary Deny decision.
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
	given := q.Get("redirect_uri")
	redirectGiven := given != ""
	if given == "" && len(client.RedirectURIs) == 1 {
		given = client.RedirectURIs[0]
	}
	// The address kept from here on is built from a registered one (oauthRegisteredRedirect), never from the
	// request's own text.
	redirect, ok := oauthRegisteredRedirect(client.RedirectURIs, given)
	if !ok {
		consentError("invalid_redirect")
		return
	}
	// Everything kept for a pending request is bounded, so the table cannot be made to hold megabytes per row.
	if len(q.Get("state")) > oauthStateMax || len(q.Get("resource")) > oauthResourceMax {
		consentError("invalid_request")
		return
	}
	if q.Get("response_type") != "code" {
		consentError("unsupported_response_type")
		return
	}
	if q.Get("code_challenge_method") != "S256" || !pkceChallengeRE.MatchString(q.Get("code_challenge")) {
		consentError("invalid_request")
		return
	}
	resource := q.Get("resource")
	if resource != "" && !oauthSameResource(resource, s.oauthBase(r)+"/mcp") {
		consentError("invalid_target")
		return
	}
	level, requested := oauthRequestedScopes(q.Get("scope"))
	id, err := randomOAuthString("", 32)
	if err != nil {
		consentError("server_error")
		return
	}
	now := s.oauthNow()
	if !s.oauthRateOK(r, "authorize", 60, time.Minute) {
		consentError("temporarily_unavailable")
		return
	}
	s.oauth.putRequest(id, &oauthRequest{clientID: client.ID, redirectURI: redirect, redirectGiven: redirectGiven,
		challenge: q.Get("code_challenge"), state: q.Get("state"), resource: resource, level: level, requested: requested,
		source: oauthSource(r, s.trustedNets), expires: now.Add(oauthRequestTTL)}, now)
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
			host = strings.ToLower(u.Scheme)
		default:
			host = u.Host
		}
	}
	return map[string]any{"uri": raw, "kind": kind, "host": host}
}

// oauthRequestedScopes reads an authorization request's scope parameter. mcp:read and mcp:account are the
// levels MCP clients asked for before the registry existed; resource:level is the grant of ADR 0054. A
// name the portal does not know is ignored, as RFC 6749 section 3.3 allows. The level is the highest the
// request implies, and requested is the explicit grant, empty when the client named none.
func oauthRequestedScopes(param string) (level string, requested scopeGrant) {
	level, requested = mcpLevelRead, scopeGrant{}
	hold := grantableTo(credAccount)
	for _, name := range strings.Fields(param) {
		switch {
		case name == "mcp:account":
			level = mcpLevelAccount
		case registeredScope(name) && hold.Has(name):
			requested.add(name)
		}
	}
	if requested.hasWrite() {
		level = mcpLevelAccount
	}
	return level, requested
}

// oauthDefaultScopes is what the consent form ticks: the scopes the client named, or, when it named none,
// the old default for its level (mcp:account is everything an account may hold, anything else is the
// library's read scopes). It is a default for the person to change, never a limit.
func oauthDefaultScopes(level string, requested scopeGrant) scopeGrant {
	if len(requested) > 0 {
		return requested
	}
	return accountDefaultGrant(level)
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
//
// A unit with no limit (0, mcpTokenNoLimit) has no idle expiry: the window is the far-future sentinel instant
// and the grant lasts until it is revoked. The caller turns the returned window into an instant with
// mcpGrantEnds, never by adding it to now, so the sentinel stays the exact value isNeverExpires reads.
func mcpGrantWindow(maxDays int) time.Duration {
	days := normalizeMCPTokenMaxDays(maxDays)
	if days == mcpTokenNoLimit {
		return 0
	}
	return time.Duration(days) * 24 * time.Hour
}

// mcpGrantEnds is the instant a refresh token issued at now stops working under maxDays.
func mcpGrantEnds(now time.Time, maxDays int) string {
	w := mcpGrantWindow(maxDays)
	if w == 0 {
		return mcpNeverExpires
	}
	return mcpInstant(now.Add(w))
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
	if !pol.allows(mcpKindOAuth) {
		mcpRefusal(w, http.StatusForbidden, "mcp_oauth_method_off")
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
	// The scopes the person may tick are those the account can use now (role, unit level, app); the ones
	// ticked are the client's request, or the old default for its level. Both are expanded, so a
	// checkbox exists for every level a resource has.
	allowedScopes, defaultScopes, requestedScopes := []string{}, []string{}, []string{}
	if s.mcpEnabled() {
		p := s.newPrincipal(&principal{kind: credAccount, user: user, level: pol.Access, grant: accountMaxGrant(pol.Access)})
		for _, sc := range allScopes() {
			if p.can(sc) {
				allowedScopes = append(allowedScopes, sc)
			}
		}
		for _, sc := range oauthDefaultScopes(req.level, req.requested).Expanded() {
			if p.can(sc) {
				defaultScopes = append(defaultScopes, sc)
			}
		}
	}
	requestedScopes = oauthDefaultScopes(req.level, req.requested).Expanded()
	writeJSON(w, map[string]any{
		"allowed_scopes": allowedScopes, "default_scopes": defaultScopes, "requested_scopes": requestedScopes,
		"scopes_named": len(req.requested) > 0,
		"enabled":      s.mcpEnabled(), "access": pol.Access, "allowed_levels": allowed, "default_level": def,
		"lifetime_days": normalizeMCPTokenMaxDays(pol.MaxDays),
		"recent_signin": s.recentSignIn(r, user),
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
		// Scopes is the grant the person approved (ADR 0054). Given, it is the approval and level follows
		// from it; left out, level is the approval, as before the registry.
		Scopes *[]string `json:"scopes"`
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
	if !pol.allows(mcpKindOAuth) {
		mcpRefusal(w, http.StatusForbidden, "mcp_oauth_method_off")
		return
	}
	approved := scopeGrant(nil)
	if in.Scopes != nil {
		var perr error
		if approved, perr = parseScopeList(*in.Scopes); perr != nil || len(approved) == 0 {
			mcpRefusal(w, http.StatusBadRequest, "invalid_scope")
			return
		}
		if in.Level == "" {
			in.Level = mcpLevelRead
			if approved.hasWrite() {
				in.Level = mcpLevelAccount
			}
		}
		if in.Level == mcpLevelRead && approved.hasWrite() {
			mcpRefusal(w, http.StatusBadRequest, "scope_over_level")
			return
		}
		if over := s.scopesAccountLacks(user, approved, pol); len(over) > 0 {
			writeJSONStatus(w, http.StatusForbidden, map[string]any{"error": "scope_not_allowed", "code": "scope_not_allowed", "scopes": over})
			return
		}
	}
	if in.Level != mcpLevelRead && in.Level != mcpLevelAccount {
		mcpRefusal(w, http.StatusBadRequest, "mcp_level_value")
		return
	}
	if mcpLevelRank(in.Level) > mcpLevelRank(pol.Access) {
		mcpRefusal(w, http.StatusForbidden, "mcp_level_over_policy")
		return
	}
	// A sign-in from the last few minutes is proof enough (login, consent and Allow in one go does not ask
	// twice); a session older than that has to re-prove, as creating a personal token does.
	if !s.recentSignIn(r, user) && !s.requireStepUp(w, r, user) {
		return
	}
	if s.oauth.takeRequest(id, now) == nil {
		mcpRefusal(w, http.StatusGone, "oauth_request_expired")
		return
	}
	code, err := randomOAuthString("", 32)
	if err != nil || !s.oauth.putCode(code, &oauthCode{user: user, clientID: client.ID, redirectURI: req.redirectURI, challenge: req.challenge,
		level: in.Level, scopes: approved.String(), resource: req.resource, redirectGiven: req.redirectGiven, expires: now.Add(oauthCodeTTL)}, now) {
		jsonError(w, http.StatusServiceUnavailable, "could not issue the approval, try again")
		return
	}
	s.st.TouchOAuthClient(client.ID, now)
	host, _ := oauthRedirectInfo(req.redirectURI)["host"].(string)
	s.recordChange(r, user, AuditOAuthConsent, "oauth_client", client.ID,
		map[string]any{"client_name": client.Name, "redirect_host": host, "level": in.Level, "scopes": approved.String()})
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

// oauthTokenResponse is the token endpoint's answer. scope is the grant when the approval named one, and
// the level's old name otherwise.
func oauthTokenResponse(w http.ResponseWriter, i oauthIssue, level, scopes string) {
	scope := "mcp:" + level
	if scopes != "" {
		scope = scopes
	}
	oauthJSON(w, http.StatusOK, map[string]any{
		"access_token": i.access, "token_type": "Bearer", "expires_in": int(oauthAccessTTL / time.Second),
		"refresh_token": i.refresh, "scope": scope,
	})
}

func (s *Server) oauthExchangeCode(w http.ResponseWriter, r *http.Request, client *OAuthClient) {
	form := r.PostForm
	now := s.oauthNow()
	code := form.Get("code")
	verifier := form.Get("code_verifier")
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	c, replay, problem := s.oauth.useCode(code, now, func(c *oauthCode) string {
		switch {
		// RFC 6749 section 4.1.3: the redirect_uri is required only when the authorization request carried one;
		// when present it must always be the same.
		case c.clientID != client.ID, c.redirectGiven && form.Get("redirect_uri") != c.redirectURI,
			form.Get("redirect_uri") != "" && form.Get("redirect_uri") != c.redirectURI:
			return "the code was not issued for this client and redirect URI"
		case !pkceVerifierRE.MatchString(verifier), subtle.ConstantTimeCompare([]byte(computed), []byte(c.challenge)) != 1:
			return "the PKCE verifier does not match"
		}
		return ""
	})
	if c == nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the authorization code is invalid or has expired")
		return
	}
	if replay {
		// A code presented twice means somebody other than the first holder has it: end what it bought.
		if c.grantID != 0 {
			s.endReplayedGrant(r, c, now)
		}
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the authorization code was already used")
		return
	}
	if problem != "" {
		oauthError(w, http.StatusBadRequest, "invalid_grant", problem)
		return
	}
	if res := form.Get("resource"); res != "" && c.resource != "" && !oauthSameResource(res, c.resource) {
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
	if !pol.allows(mcpKindOAuth) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "OAuth sign-in is not allowed for this account")
		return
	}
	i, err := newOAuthIssue()
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not issue the tokens")
		return
	}
	tok := AccountToken{Username: c.user, Name: client.Name, Kind: mcpKindOAuth, Prefix: i.accessPrefix, Level: c.level, ClientID: client.ID,
		CreatedAt: mcpInstant(now), ExpiresAt: mcpInstant(now.Add(oauthAccessTTL)), Scopes: c.scopes}
	refreshEnds := mcpGrantEnds(now, pol.MaxDays)
	id, replaced, err := s.st.CreateOAuthGrant(tok, i.accessHash, i.refreshHash, refreshEnds, now, mcpLiveTokensMax, pol.MaxDays, pol.Methods)
	if errors.Is(err, errMCPTokenCap) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "this account holds too many access tokens; revoke one first")
		return
	}
	if err != nil {
		log.Printf("oauth token: grant: %v", err)
		oauthError(w, http.StatusInternalServerError, "server_error", "could not issue the tokens")
		return
	}
	if s.oauthBeforeBind != nil {
		s.oauthBeforeBind()
	}
	if s.oauth.bindCode(code, id) {
		// The code was presented again while this grant was being written: it is in two hands, so it ends here.
		c.grantID = id
		s.endReplayedGrant(r, c, now)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the authorization code was already used")
		return
	}
	s.st.TouchOAuthClient(client.ID, now)
	for _, old := range replaced {
		s.recordChange(r, c.user, AuditMCPTokenRevoke, "mcp_token", itoa64(old),
			map[string]any{"by": "replaced", "holder": c.user, "name": client.Name, "level": c.level})
	}
	s.recordChange(r, c.user, AuditMCPTokenCreate, "mcp_token", itoa64(id),
		map[string]any{"name": client.Name, "kind": mcpKindOAuth, "level": c.level, "client_id": client.ID, "idle_days": normalizeMCPTokenMaxDays(pol.MaxDays), "scopes": c.scopes})
	oauthTokenResponse(w, i, level, c.scopes)
}

// endReplayedGrant revokes the grant a replayed code had bought.
func (s *Server) endReplayedGrant(r *http.Request, c *oauthCode, now time.Time) {
	if ended, err := s.st.EndOAuthGrant(c.grantID, "system", now); err == nil && ended {
		s.recordChange(r, "system", AuditMCPTokenRevoke, "mcp_token", itoa64(c.grantID),
			map[string]any{"by": "system", "reason": "code_reuse", "holder": c.user, "client_id": c.clientID})
	}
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
		// Spent a moment ago: a retry or a concurrent refresh, refused but not theft. Spent longer ago: reuse.
		if at, perr := time.Parse(time.RFC3339, rt.RotatedAt); perr == nil && now.Sub(at) < oauthRefreshGrace {
			invalid("the refresh token was already used")
			return
		}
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
	// Refused before anything is rotated: the refresh token stays as it is and works again when OAuth is
	// switched back on.
	if !pol.allows(mcpKindOAuth) {
		invalid("OAuth sign-in is not allowed for this account")
		return
	}
	// Idle expiry follows the unit's limit as it is now: a grant last used longer ago than the limit allows is
	// refused even if its stored expiry is later, so lowering the limit applies at the next refresh. The
	// last use of the chain is the moment its current access token was issued, an hour before it expires.
	window := mcpGrantWindow(pol.MaxDays)
	if last, perr := time.Parse(time.RFC3339, grant.ExpiresAt); perr == nil && window > 0 && !last.Add(-oauthAccessTTL).Add(window).After(now) {
		invalid("the connection was idle for longer than this account's limit")
		return
	}
	i, err := newOAuthIssue()
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not issue the tokens")
		return
	}
	fresh, err := s.st.RotateOAuthGrant(rt, i.accessHash, i.accessPrefix, mcpInstant(now.Add(oauthAccessTTL)), i.refreshHash, mcpGrantEnds(now, pol.MaxDays), now)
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
		// Another request spent this token between the read and the write: inside the grace window by construction.
		invalid("the refresh token was already used")
		return
	}
	s.st.TouchOAuthClient(client.ID, now)
	// The scope answered is what the credential may do now: the grant narrowed by the unit's level and by the
	// account's role, as every request resolves it, not the grant as approved.
	scopes := grant.Scopes
	if scopes != "" {
		scopes = strings.Join(s.accountPrincipal(&accountSession{tok: &grant, user: u, pol: pol, level: level}).effective(), " ")
	}
	oauthTokenResponse(w, i, level, scopes)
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

// oauthScopesSupported is what the metadata documents: the two levels MCP clients have always asked for,
// and every scope an account credential may hold.
func oauthScopesSupported() []string {
	out := []string{"mcp:read", "mcp:account"}
	hold := grantableTo(credAccount)
	for _, sc := range allScopes() {
		if hold.Has(sc) {
			out = append(out, sc)
		}
	}
	return out
}
