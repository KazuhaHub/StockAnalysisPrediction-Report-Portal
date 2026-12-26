package app

// apiui.go —— JSON API layer consumed by the browser (React SPA). Kept separate from Dify's
// Bearer-token API (main.go): everything here uses signed-cookie session auth
// (requireUserJSON / requireAdminJSON). Domain logic (grouping / timeline ordering / type
// registry) is still reused on the Go side; React only renders, avoiding duplicate
// implementations and drift.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

var okJSON = map[string]any{"ok": true}

const (
	maxSiteTitleRunes  = 80
	maxFooterTextRunes = 1000
	maxSiteLogoBytes   = 1024 * 1024
)

// jsonError writes a uniform JSON error response.
func jsonError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{"error": msg})
}

// jsonErrorCode is jsonError plus a stable machine-readable reason, so the SPA can translate it.
//
// A server message cannot be localized: the portal speaks three languages and the browser picks one
// after the response has been written — which is why an English login page was printing
// "用户名或密码错误", and a Chinese one "captcha is required or incorrect". The message stays as a
// fallback for machine clients and for any UI that has no string for the code yet; the code is what
// the SPA renders through t().
//
// Codes are part of the API contract once shipped. They describe the REASON, never the wording.
func jsonErrorCode(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": msg, "code": code})
}

// readJSON parses the request JSON body (capped at 1MB).
func readJSON(r *http.Request, v any) error {
	return readJSONLimit(r, v, 1<<20)
}

// readJSONLimit is readJSON with the cap named at the call site, for the endpoints that legitimately
// carry a document rather than a form. The default 1MB is right for settings and CRUD bodies and
// would silently truncate a report.
func readJSONLimit(r *http.Request, v any, max int64) error {
	return json.NewDecoder(io.LimitReader(r.Body, max)).Decode(v)
}

func pathID(r *http.Request, name string) int64 {
	id, _ := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id
}

// ---------- Session auth middleware (JSON variant: 401/403 return JSON instead of redirecting) ----------

func (s *Server) requireUserJSON(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentActiveUser(r)
		if u == "" {
			// A CODE, not a bare 401. The SPA cannot tell "your session ran out" from "that
			// password was wrong" by status alone, and it has to: one of them means abandon the
			// page and go back to the login form, the other means stay put and say so. This is the
			// gate every session-backed endpoint goes through, so it is the one that can say which.
			jsonErrorCode(w, http.StatusUnauthorized, "session_expired", "登录已过期，请重新登录")
			return
		}
		// Identity first, then the policy: an anonymous caller is told they are not signed in, not
		// that they are at a wall they cannot see. A safe request decides the gate and everything the
		// handler asks of the account from one snapshot of it (requestAccount).
		r = withRequestAccount(r, u)
		if !s.gateEnrolment(w, r, u) {
			return
		}
		// Recorded HERE rather than in the handlers, so "last activity" means every authenticated
		// call and not a list of endpoints somebody has to remember to extend.
		s.touchSeen(u, time.Now())
		h(w, r, u)
	}
}

// lastSeenInterval is how stale the activity stamp is allowed to get. Writing on every request
// would be a row update per page load per user; five minutes is far finer than the question the
// column answers ("today, or last month?") and costs at most one write per user per interval.
const lastSeenInterval = 5 * time.Minute

// touchSeen records activity, at most once per interval per account.
//
// The throttle is in memory, so a restart lets the first request from each user through — which is
// correct rather than merely acceptable: that request IS activity, and the point of the throttle is
// volume, not precision. Per account, so one busy user cannot suppress everyone else's stamp.
func (s *Server) touchSeen(user string, now time.Time) {
	if user == "" {
		return
	}
	if last, ok := s.seenAt.Load(user); ok {
		if t, _ := last.(time.Time); now.Sub(t) < lastSeenInterval {
			return
		}
	}
	s.seenAt.Store(user, now)
	s.st.TouchLastSeen(user, now)
}

func (s *Server) requireAdminJSON(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentActiveUser(r)
		if u == "" {
			jsonError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if !s.isAdmin(u) {
			jsonError(w, http.StatusForbidden, "forbidden")
			return
		}
		if !s.gateEnrolment(w, r, u) {
			return
		}
		h(w, r, u)
	}
}

// requirePermJSON wraps a handler so only a logged-in user whose role holds perm
// may reach it. Generalises requireAdminJSON (which is requirePermJSON(PermManage)).
func (s *Server) requirePermJSON(perm string, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentActiveUser(r)
		if u == "" {
			jsonError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if !s.hasPerm(u, perm) {
			jsonError(w, http.StatusForbidden, "forbidden")
			return
		}
		if !s.gateEnrolment(w, r, u) {
			return
		}
		h(w, r, u)
	}
}

// canQuery allows two kinds of query auth: a logged-in browser session, or a Bearer token with the query scope (Dify).
func (s *Server) canQuery(r *http.Request) bool {
	if s.currentActiveUser(r) != "" {
		return true
	}
	return s.tokenOK(r, "query")
}

// ---------- Public site chrome ----------

// normalizeHomeMoreStyle validates how the home-page "More" button reveals folded quick
// links; anything unrecognized falls back to inline expand.
func normalizeHomeMoreStyle(v string) string {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case "modal", "popover":
		return strings.TrimSpace(strings.ToLower(v))
	default:
		return "expand"
	}
}

const (
	versionDisplayHidden = "hidden"
	versionDisplayFooter = "footer"
	versionDisplayHeader = "header"
)

func normalizeVersionDisplay(v string) string {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case versionDisplayHidden:
		return versionDisplayHidden
	case versionDisplayHeader:
		return versionDisplayHeader
	default:
		return versionDisplayFooter
	}
}

// Who sees the build label. Administrators by default: a reader has no use for a build number. The
// answer is resolved per account into /api/me (show_version), never published on /api/site.
const (
	versionAudienceAdmins   = "admins"
	versionAudienceEveryone = "everyone"
)

func (s *Server) versionAudience() string {
	if strings.TrimSpace(strings.ToLower(s.st.GetSetting("version_audience", ""))) == versionAudienceEveryone {
		return versionAudienceEveryone
	}
	return versionAudienceAdmins
}

func validVersionAudience(v string) bool {
	v = strings.TrimSpace(strings.ToLower(v))
	return v == versionAudienceAdmins || v == versionAudienceEveryone
}

func validVersionDisplay(v string) bool {
	v = strings.TrimSpace(strings.ToLower(v))
	return v == versionDisplayHidden || v == versionDisplayFooter || v == versionDisplayHeader
}

// versionDisplay preserves the old footer_show_version switch as the fallback for deployments that
// have not saved the new placement yet. The compatibility key also lets an older binary or an open
// pre-upgrade frontend keep the closest possible behavior during a rolling update.
func (s *Server) versionDisplay() string {
	if raw := s.st.GetSetting("version_display", ""); raw != "" {
		return normalizeVersionDisplay(raw)
	}
	if !settingBool(s.st.GetSetting("footer_show_version", ""), true) {
		return versionDisplayHidden
	}
	return versionDisplayFooter
}

// Which colour means a rise. A-share convention is red for a rise and green for a fall; US and
// European markets read the other way. This is the site default only: each reader may override it in
// their own preferences, and the UI language never decides it (a zh-TW or en reader may follow any
// market).
const (
	marketColorsRedUp   = "red_up"
	marketColorsGreenUp = "green_up"
)

func validMarketColors(v string) bool {
	v = strings.TrimSpace(strings.ToLower(v))
	return v == marketColorsRedUp || v == marketColorsGreenUp
}

func normalizeMarketColors(v string) string {
	if strings.TrimSpace(strings.ToLower(v)) == marketColorsGreenUp {
		return marketColorsGreenUp
	}
	return marketColorsRedUp
}

// The effect the whole portal wears, switched on and off by an administrator and never by a date: snow
// and a Santa hat, or every page in greyscale for a day of mourning. One value, so two can never be on
// together. To add a preset: a name here, the same name in web/src/lib/siteEffects.ts, and its drawing.
const siteEffectNone = "none"

var siteEffects = []string{siteEffectNone, "christmas", "mourning"}

func normalizeSiteEffect(v string) string {
	if slices.Contains(siteEffects, v) {
		return v
	}
	return siteEffectNone
}

// siteSettingsJSON is the PUBLIC brand payload: /api/site serves it with no auth so the login page
// can paint the right title and logo, and apiAdminSettings merges it into the admin payload.
//
// This key set is frozen, and site_settings_test pins it. The site announcement used to live here
// and no longer does (ADR 0025): anything in this map is readable by anyone who can reach the
// portal's front door, so a per-audience message can never come back to it. Adding a key means
// deciding, deliberately, that an anonymous visitor may have it.
func (s *Server) siteSettingsJSON() map[string]any {
	versionDisplay := s.versionDisplay()
	return map[string]any{
		"siteTitle":      s.st.GetSetting("site_title", ""),
		"siteLogoUrl":    s.st.GetSetting("site_logo_url", ""),
		"homeMoreStyle":  normalizeHomeMoreStyle(s.st.GetSetting("home_more_style", "")),
		"footerText":     s.st.GetSetting("footer_text", ""),
		"footerShowInfo": settingBool(s.st.GetSetting("footer_show_info", ""), true),
		// footerShowVersion is retained for old frontend bundles open across an upgrade. Header maps
		// to visible there, whose closest supported placement is the footer.
		"footerShowVersion": versionDisplay != versionDisplayHidden,
		"versionDisplay":    versionDisplay,
		"pwaEnabled":        settingBool(s.st.GetSetting("pwa_enabled", ""), true),
		"pwaIconUrl":        s.st.GetSetting("pwa_icon_url", ""),
		// Published deliberately: a display convention, which the login page and every reader need
		// before any per-account call, and which tells an anonymous visitor nothing about anyone.
		"marketColors": normalizeMarketColors(s.st.GetSetting("market_colors", "")),
		// Published deliberately: the login page wears the effect too.
		"siteEffect": normalizeSiteEffect(s.st.GetSetting("site_effect", "")),
	}
}

// apiSite returns public brand settings used before login as well as in the app shell.
func (s *Server) apiSite(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.siteSettingsJSON())
}

// ---------- Authentication ----------

// apiMe returns the current login state. Not logged in → 401, so the frontend switches to the login page.
func (s *Server) apiMe(w http.ResponseWriter, r *http.Request) {
	u := s.currentActiveUser(r)
	if u == "" {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	// /api/me is how the SPA LEARNS it is at the wall, so it is on the reachable list — but the call
	// belongs here anyway: a list entry nobody consults is a list that can rot.
	if !s.gateEnrolment(w, r, u) {
		return
	}
	if !s.ensureManagedSession(w, r, u) {
		return
	}
	writeJSON(w, s.meJSON(u))
}

// forecastHint is the navigation hint /api/me carries. An own reader also gets the display name of the
// OU their population is rooted at (the leaf, not the ancestor that decided the scope), so the record
// page can say whose reports it covers. Nothing is added for the other scopes, and a failed name read
// omits the field: the page then falls back to an unnamed line instead of guessing.
func (s *Server) forecastHint(d forecastDecision) map[string]any {
	hint := map[string]any{"scope": d.Scope, "external": d.External}
	if name := s.forecastPopulationRoot(d); name != "" {
		hint["ou"] = name
	}
	return hint
}

// meJSON is the shared "who am I" payload for /api/me and /api/login (email +
// mail_enabled drive the "email me when done" opt-in).
func (s *Server) meJSON(user string) map[string]any {
	forecast := s.forecastAccess(user)
	// The enrolment wall is read once: it is both a payload field and a reason MCP is not offered.
	mustEnrol, mustEnrolErr := s.mustEnroll(user)
	role, name, email := "", user, ""
	federated, totpEnabled := false, false
	if usr := s.st.GetUser(user); usr != nil {
		role, name, email = usr.EffRole(), usr.Name(), usr.Email
		federated, totpEnabled = usr.IsFederated(), usr.TOTPEnabled
	}
	return map[string]any{
		"user": user, "name": name, "admin": s.isAdmin(user), "role": role, "perms": permsOf(role),
		"show_version": s.isAdmin(user) || s.versionAudience() == versionAudienceEveryone,
		"email":        email, "mail_enabled": s.emailEnabled(),
		// Navigation only; every forecast read resolves current policy independently.
		"forecast":        s.forecastHint(forecast),
		"forecast_reader": s.forecastReaderStage(forecast),
		// Security state, so the account page can branch before the user submits: offering a
		// password change to a federated account, or enrolment to someone already enrolled, is a
		// dead end they would otherwise only discover on failure.
		"federated": federated, "totp_enabled": totpEnabled, "passkeys": len(s.st.PasskeyList(user)),
		// The resolved enrolment policy, for the same reason: whether this account MAY add a factor
		// is decided by its OU and the portal's switch, and the page hides what would only fail.
		"totp_allowed": s.totpEnrolAllowed(user), "passkey_allowed": s.passkeyEnrolAllowed(user),
		// Whether the account is held at the enrolment wall right now, so the account page can say
		// why it cannot go anywhere else. A wall that could not be read reads as not held here: /api/me has to
		// render something, and the gate, not this field, is what refuses the routes that matter.
		"must_enroll_2fa": mustEnrolErr == nil && mustEnrol,

		"password_recovery": s.passwordRecoveryEnabled(),

		// Whether MCP is usable by this account right now (MCP switch on and the OU's MCP level above off).
		// The SPA shows every MCP surface of the account, and only those, behind this one flag.
		"mcp_available": mustEnrolErr == nil && s.mcpAvailableFor(user, mustEnrol),
		// The same for the REST API, which has its own portal switch and unit level (ADR 0054): the switch is
		// on, the unit's API level is above off and personal tokens are an allowed way in.
		"api_available": mustEnrolErr == nil && s.apiAvailableFor(user, mustEnrol),
	}
}

func (s *Server) apiLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username, Password string
		captchaProof
	}
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	uname := strings.TrimSpace(in.Username)
	// Before the throttle and before bcrypt: a captcha that only runs after the expensive work has
	// already paid for the attack it was meant to price out.
	if !s.requireCaptcha(w, r, ctxLogin, uname, in.captchaProof) {
		return
	}
	ip := clientIP(r, s.trustedNets)
	// The account component is lowercased so every reader of an account key agrees: the captcha's
	// after_failures trigger already reads `u:<lower>`, and a lockout that recorded the name as typed
	// would never be seen by the check that looks for it.
	userKey := "u:" + strings.ToLower(uname)
	ipKey := "ip:" + ip
	// Recorded on every failure so the default lockout scope has a key to bind to. Nothing consults the
	// pair unless the scope names it.
	pairKey := "ipu:" + ip + "|" + strings.ToLower(uname)
	now := time.Now()
	thr := s.loginThr
	// Hard-block a flooding IP BEFORE the expensive bcrypt (CPU-exhaustion + single-source brute
	// force). This is keyed by the real peer IP, so a legit user is only affected if they share the
	// abuser's IP (a short-lived window), never by someone else attacking their account.
	if thr != nil && thr.blocked(ipKey, now) {
		jsonErrorCode(w, http.StatusTooManyRequests, "rate_limited", "尝试过于频繁，请稍后再试")
		return
	}
	// The operator's lockout, on top of the brake above and never instead of it — the brake is what
	// prices bcrypt and it runs whatever the scope says. The scope decides which key the LOCK binds to,
	// and `account` is the one that refuses a correct password for its duration. The response reuses
	// the translated "too many attempts" the brake already returns: the difference is in the audit row
	// (which names the scope) and in how long it lasts, neither of which the sign-in page can usefully
	// express.
	if thr != nil && s.lockoutEnabled() && thr.blocked(s.lockoutKey(ip, uname), now) {
		s.recordAuth(r, AuditLockout, "", uname, map[string]any{"scope": s.lockoutScope()})
		jsonErrorCode(w, http.StatusTooManyRequests, "rate_limited", "尝试过于频繁，请稍后再试")
		return
	}
	// The password is checked FIRST: a correct password always succeeds (and clears the counters), so
	// the per-account limit below can never lock a real owner out of their own account.
	u := s.st.UserForLogin(uname)
	// A federated account has no local password, so the password path must refuse it BEFORE bcrypt
	// (ADR 0023). Today an SSO row would happen to fail on an empty hash, but that is a property of
	// bcrypt rather than a stated invariant — and running bcrypt at all would leave the row exposed
	// to guessing and to CPU burn. The response is the generic one, so this is not an oracle for
	// which accounts are federated.
	if u != nil && u.IsFederated() {
		u = nil
	}
	if u == nil || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(in.Password)) != nil {
		// Recorded for a name nobody holds too. Refusing to log those would hide the enumeration
		// sweep this row exists to reveal, and it is not an oracle: only an admin who can already
		// list the accounts ever sees it.
		s.recordAuth(r, AuditLoginFailed, "", uname, map[string]any{"reason": "bad_password"})
		if thr != nil {
			thr.record(ipKey, now)
			thr.record(userKey, now)
			thr.record(pairKey, now)
			// An account under sustained wrong-password pressure rejects further WRONG guesses; a
			// correct password would have passed above, so this only rate-limits an attacker.
			if thr.blocked(userKey, now) {
				s.recordAuth(r, AuditLockout, "", uname, map[string]any{"scope": "login"})
				jsonErrorCode(w, http.StatusTooManyRequests, "rate_limited", "尝试过于频繁，请稍后再试")
				return
			}
		}
		jsonErrorCode(w, http.StatusUnauthorized, "bad_credentials", "用户名或密码错误")
		return
	}
	if !u.Active {
		s.recordAuth(r, AuditLoginFailed, "", u.Username, map[string]any{"reason": "disabled"})
		jsonErrorCode(w, http.StatusForbidden, "account_disabled", "账号已停用")
		return
	}
	if s.accountExpired(u) {
		s.recordAuth(r, AuditLoginFailed, "", u.Username, map[string]any{"reason": "expired"})
		jsonErrorCode(w, http.StatusForbidden, "account_expired", "账号已过期")
		return
	}
	// The hard policy, checked AFTER the password so it can never become an oracle for which
	// accounts are privileged: a wrong password fails identically either way. Admins are exempt —
	// this endpoint is the break-glass path when the IdP is the thing that is broken.
	if s.localLoginRefused(u) {
		s.recordAuth(r, AuditLoginFailed, "", u.Username, map[string]any{"reason": "sso_only"})
		jsonErrorCode(w, http.StatusForbidden, "local_login_refused", "本站已限制使用密码登录，请通过单点登录进入")
		return
	}
	if thr != nil {
		thr.reset(ipKey)
		thr.reset(userKey)
		thr.reset(pairKey)
	}
	// With 2FA on, the password is only the first leg: park the login behind a single-use pending
	// token and issue no session until a code is proven (ADR 0023).
	if u.TOTPEnabled {
		s.beginTOTPChallenge(w, u.Username)
		return
	}
	if !s.setSessionCookie(w, r, *u) {
		return
	}
	s.st.TouchLastLogin(u.Username)
	s.recordAuth(r, AuditLogin, u.Username, u.Username, map[string]any{"method": "password"})
	log.Printf("login %s", u.Username)
	writeJSON(w, s.meJSON(u.Username))
}

func (s *Server) apiLogout(w http.ResponseWriter, r *http.Request) {
	// Read before the cookie is cleared: after it, there is nobody to attribute the row to. A
	// request with no valid session logs nothing rather than an anonymous sign-out.
	if u := s.currentActiveUser(r); u != "" {
		if !s.ensureManagedSession(w, r, u) {
			return
		}
		if _, err := s.st.exec(`UPDATE user_sessions SET revoked=1 WHERE id=? AND username=?`, sessionID(r), u); err != nil {
			jsonError(w, 500, "could not revoke session")
			return
		}
		s.recordAuth(r, AuditLogout, u, u, nil)
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, okJSON)
}

// requestIsHTTPS reports whether the request reached the server over TLS, directly or through an
// explicitly trusted TLS-terminating proxy. An untrusted client cannot spoof X-Forwarded-Proto and
// make a plain-HTTP deployment issue an unusable Secure session cookie.
func requestIsHTTPS(r *http.Request, trusted []*net.IPNet) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return ipTrusted(net.ParseIP(host), trusted) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// ---------- Home page: search + card list + pagination (reuses the SSR grouping/filtering logic) ----------

func (s *Server) apiHome(w http.ResponseWriter, r *http.Request, user string) {
	f, src, size, page := s.filtersFrom(r)
	sc := s.viewerScopeFor(r.Context(), user) // restricted external viewer → own-OU + same-day internal pool; else nil
	var reps []Rep
	var newTotal, oldTotal int
	if src == "all" || src == "new" {
		nn, total, _ := s.st.SearchNewLatest(f, sc)
		newTotal = total
		reps = append(reps, nn...)
	}
	// oldTotal stays 0: legacy reports were migrated into the reports table and now
	// come back via SearchNew above (the live old-portal read path is gone).
	groups := buildGroups(dropInternal(reps), s.names.Get)
	// Browse/search feed shows one card per stock (its latest run); the full per-date
	// history stays on the stock detail page. Thematic (symbol-less) reports are unaffected.
	groups = collapseLatestBySymbol(groups)
	// Home views (ADR 0055): the favourites filter and the stored-value sorts run here, over the
	// whole feed, before paging. A live sort is the browser's, over the live range below.
	q := r.URL.Query()
	view := s.cardViewFor(s.fieldAccessFor(r.Context(), user))
	today := s.panelToday()
	var favs map[string]bool
	sortKey, desc := homeSortFrom(q)
	// A live column is sorted by the browser over the live range; asking for it is enough.
	live := q.Get("live") == "1" || homeSortIsLive(view, sortKey)
	if q.Get("fav") == "1" || live {
		favs = s.favouriteSet(user)
	}
	if q.Get("fav") == "1" {
		groups = s.onlyFavourites(groups, favs)
	}
	// Field conditions (ADR 0055): the stored ones filter here, before the live split and paging; a
	// live one makes the request live, and the browser filters the range.
	stored, liveConds := splitHomeConds(view, parseHomeConds(q))
	groups = s.filterHomeConds(view, groups, stored, today)
	sortLive := live
	live = live || liveConds
	if liveConds && favs == nil {
		favs = s.favouriteSet(user)
	}
	if !sortLive {
		// Not yet sorted when only a condition is live: the range below is.
		if !liveConds {
			s.sortHome(view, groups, sortKey, desc, today)
		}
	}
	totalRuns := len(groups)
	var in, rest []Group
	liveDays := s.st.HomeViews().LiveDays
	if live {
		in, rest = splitLiveRange(groups, favs, today, liveDays)
		if liveConds {
			// A card outside the range has no live value and can never match a live condition.
			rest, totalRuns = nil, len(in)
			if !sortLive {
				// The range comes favourites first; a stored sort orders it from the feed's own
				// order, as it orders the whole feed.
				pos := make(map[string]int, len(groups))
				for i, g := range groups {
					pos[g.Key] = i
				}
				sort.SliceStable(in, func(i, j int) bool { return pos[in[i].Key] < pos[in[j].Key] })
				s.sortHome(view, in, sortKey, desc, today)
			}
		}
	}
	pages := int(math.Max(1, math.Ceil(float64(totalRuns)/float64(size))))
	var liveRange map[string]any
	var shown []Group
	if live {
		// The live range comes whole, for the browser to sort; this page's share of the cards
		// outside it follows the range.
		lo, hi := pageBounds(totalRuns, page, size)
		restLo, restHi := max(lo-len(in), 0), max(hi-len(in), 0)
		shown = rest[min(restLo, len(rest)):min(restHi, len(rest))]
		inValues := s.groupValues(view, in)
		inJSON := groupsJSON(in)
		for i, g := range in {
			if v := inValues[g.Key]; len(v) > 0 {
				inJSON[i]["fields"] = v
			}
		}
		liveRange = map[string]any{"groups": inJSON, "days": liveDays, "max": homeLiveRangeMax}
	} else {
		lo, hi := pageBounds(totalRuns, page, size)
		shown = groups[lo:hi]
	}
	facetTypes, kindsPresent, facetVersions := s.st.ReportFacets(sc)
	types := uniqSorted(facetTypes)
	// 大类 filter options: the categories actually present, in the canonical
	// pipeline order (kindOrder), with any non-standard kinds appended.
	present := map[string]bool{}
	for _, k := range kindsPresent {
		present[k] = true
	}
	kinds := make([]string, 0)
	for _, k := range kindOrder {
		if present[k] {
			kinds = append(kinds, k)
			delete(present, k)
		}
	}
	for _, k := range kindsPresent {
		if present[k] {
			kinds = append(kinds, k)
		}
	}
	homeLinks, homeGroups, kindColors := s.st.HomeConfig()
	// Card items (ADR 0052). A restricted external viewer is the one an internal-only field is
	// withheld from; sc is non-nil exactly for that viewer.
	values := s.groupValues(view, shown)
	gj := groupsJSON(shown)
	for i, g := range shown {
		if v := values[g.Key]; len(v) > 0 {
			gj[i]["fields"] = v
		}
	}
	out := map[string]any{
		"groups":   gj,
		"cards":    s.cardPayloadAt(view, today),
		"newTotal": newTotal, "oldTotal": oldTotal, "totalRuns": totalRuns,
		"page": page, "pages": pages, "size": size,
		"types": types, "kinds": kinds, "versions": s.presentVersionsFrom(facetVersions),
		// Home shows only entries/groups toggled visible; the admin manager sees them all.
		"links": linksJSON(homeVisibleLinks(homeLinks, homeGroups)), "linkGroups": linkGroupsJSON(visibleGroups(homeGroups)),
		"kindColors": kindColors,
	}
	if liveRange != nil {
		out["liveRange"] = liveRange
	}
	writeJSON(w, out)
}

// presentVersions lists the written forms (ADR 0024) the caller can actually see, in registry order,
// for the browse page's version filter. It is what makes "show me only what people wrote by hand"
// expressible at all — the manual version is just one entry in it (ADR 0026).
//
// Offered only when there is more than one: a portal that has never registered a second version, or
// a reader granted only one, should not be shown a filter whose every setting means the same thing.
//
// Cost, measured rather than assumed, because this runs on the busiest endpoint there is. It is a
// DISTINCT over reports, and `version` is the LAST column of the only index naming it, so it is a
// scan. On SQLite, 50k reports, warm: 24ms — beside the pre-existing ReportKinds scan at 20ms and
// the feed's own SearchNewLatest at 261ms, i.e. about 9% of what the request already costs, and
// nearer 4ms at the size this portal actually runs at.
//
// Left as a scan deliberately. An index on `version` would have two or three distinct values across
// the whole table, which is a poor index that earns nothing on reads and charges every write — the
// same reasoning that removed idx_reports_sym and idx_reports_owner (see the reports schema).
func (s *Server) presentVersions(sc *ownerScope) []map[string]any {
	return s.presentVersionsFrom(s.st.ReportVersionsPresent(sc))
}

// presentVersionsFrom is presentVersions for a caller that already has the versions present.
func (s *Server) presentVersionsFrom(versions []string) []map[string]any {
	present := map[string]bool{}
	for _, v := range versions {
		present[v] = true
	}
	if len(present) < 2 {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(present))
	for _, v := range s.st.Versions() { // registry order, so the filter does not reshuffle itself
		if present[v.Name] {
			out = append(out, map[string]any{"name": v.Name, "label": firstNonEmpty(v.Label, v.Name)})
			delete(present, v.Name)
		}
	}
	// A version written into reports but absent from the registry cannot happen through resolveVersion,
	// which registers on sight — but a restored backup or a hand-edited row could produce one, and
	// dropping it here would hide those reports behind a filter that never lists them.
	names := make([]string, 0, len(present))
	for v := range present {
		names = append(names, v)
	}
	sort.Strings(names)
	for _, v := range names {
		out = append(out, map[string]any{"name": v, "label": v})
	}
	return out
}

func groupsJSON(gs []Group) []map[string]any {
	out := make([]map[string]any, 0, len(gs))
	for _, g := range gs {
		members := make([]map[string]any, 0, len(g.Members))
		for _, m := range g.Members {
			members = append(members, map[string]any{"id": m.ID, "rtype": m.RType, "kind": repKind(m), "title": m.Title})
		}
		out = append(out, map[string]any{
			"key": g.Key, "symbol": g.Symbol, "market": marketPrefix(g.Symbol), "name": g.Name, "curName": g.CurName, "title": g.Title, "date": g.Date,
			"time": g.Time, "kind": g.Kind, "kinds": g.Kinds, "src": g.Src, "n": g.N, "members": members,
		})
	}
	return out
}

// ---------- Stock detail: timeline → category tab → document tab → body (reuses stockView logic) ----------

func (s *Server) apiStock(w http.ResponseWriter, r *http.Request, user string) {
	symbol := r.PathValue("symbol")
	// The reads that decide which report is shown (the symbol's reports, the type and version
	// registries, the report body and the reader's OU for the read audit) share one read snapshot
	// and one connection acquisition. Nothing between here and endSnapshot may touch the pool.
	scope := s.viewerScopeFor(r.Context(), user)
	snap, endSnapshot := s.st.beginReadSnapshot(r.Context())
	defer endSnapshot()
	all, _ := s.st.newBySymbolFrom(snap, symbol, scope)
	all = dropInternal(all) // cache/plumbing entries are not reports; see internalTypes
	if len(all) == 0 {
		endSnapshot()
		jsonErrorCode(w, http.StatusNotFound, "no_reports_for_symbol", "该标的暂无报告")
		return
	}
	// Newest date first; keep a stable order within a date by ingest/report time.
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Date != all[j].Date {
			return all[i].Date > all[j].Date
		}
		return all[i].Time < all[j].Time
	})
	q := r.URL.Query()
	// Resolve the deep link only within the already-scoped symbol list. A readable report ID
	// selects its own date and category, even when the URL carries stale navigation parameters.
	selID, _ := strconv.ParseInt(q.Get("r"), 10, 64)
	linkedDate, linkedKind := "", ""
	for _, m := range all {
		if m.ID == selID {
			linkedDate, linkedKind = m.Date, repKind(m)
			break
		}
	}
	var order []string // rdate DESC → newest to oldest
	byDate := map[string][]Rep{}
	for _, m := range all {
		if _, ok := byDate[m.Date]; !ok {
			order = append(order, m.Date)
		}
		byDate[m.Date] = append(byDate[m.Date], m)
	}
	selDate := q.Get("date")
	if linkedDate != "" {
		selDate = linkedDate
	}
	if _, ok := byDate[selDate]; !ok {
		selDate = order[0]
	}
	dateReps := byDate[selDate]
	kindSet := map[string]bool{}
	for _, m := range dateReps {
		kindSet[repKind(m)] = true
	}
	var kinds []string
	for _, k := range kindOrder {
		if kindSet[k] {
			kinds = append(kinds, k)
			delete(kindSet, k)
		}
	}
	for k := range kindSet {
		kinds = append(kinds, k)
	}
	selKind := q.Get("kind")
	if linkedKind != "" {
		selKind = linkedKind
	}
	if !containsStr(kinds, selKind) {
		selKind = kinds[0]
	}
	var kindReps []Rep
	for _, m := range dateReps {
		if repKind(m) == selKind {
			kindReps = append(kindReps, m)
		}
	}
	for i := range kindReps {
		kindReps[i].Label = tabLabel(kindReps[i])
	}
	kindReps, defID := s.orderAndDefaultWith(kindReps, s.st.typeConfigsFrom(snap), func() []ReportVersion { return s.st.versionsFrom(snap) })
	if !repInList(kindReps, selID) {
		selID = defID
	}
	var rep *Rep
	var readerOU int64
	var quota readQuotaVerdict
	var quotaAnswered bool
	if selID > 0 {
		rep, _ = s.st.getNewFrom(snap, selID, scope)
		if rep != nil {
			readerOU = s.st.primaryGroupOfFrom(snap, user)
			quota, quotaAnswered = s.readQuotaRepeatFrom(r.Context(), snap, user, rep.ID)
		}
	}
	endSnapshot()
	var blocked map[string]any
	if rep != nil {
		// A report not yet counted today is charged outside the read snapshot: the gate writes.
		if !quotaAnswered {
			quota = s.readQuotaGate(r, user, readChannelSession, rep.ID)
		}
		if quota.Allowed {
			quota.setHeader(w)
			s.recordReportReadAs(r, user, readerOU, rep)
		} else {
			rep, blocked = nil, quota.facts()
		}
	}
	predictedDates := s.forecastTimelineDates(r.Context(), user, symbol, all)
	timeline := make([]map[string]any, 0, len(order)) // newest to oldest
	for _, d := range order {
		node := map[string]any{"date": d, "n": len(byDate[d])}
		if predictedDates != nil {
			node["predicted"] = predictedDates[d]
		}
		timeline = append(timeline, node)
	}
	subtabs := make([]map[string]any, 0, len(kindReps))
	for _, m := range kindReps {
		subtabs = append(subtabs, map[string]any{"id": m.ID, "label": m.Label, "rtype": m.RType,
			// A tab names the type and generator version, so the report it opens is named here
			// instead: the strip shows this on hover. Same string as the reader heading, so
			// pointing at a tab and opening it agree.
			"title": s.repDisplayTitle(&m)})
	}
	out := map[string]any{
		"symbol": symbol, "market": marketPrefix(symbol), "name": s.names.Get(symbol),
		"selDate": selDate, "selKind": selKind, "selId": selID,
		"timeline": timeline, "kinds": kinds, "subtabs": subtabs,
		"rep": repJSON(rep, s.names.Get),
	}
	if blocked != nil {
		out["read_quota_blocked"] = blocked
	}
	if prediction := s.forecastReadingSummary(r, user, rep); prediction != nil {
		out["prediction"] = prediction
	}
	s.attachKeyData(out, r, user, rep, scope)
	writeJSON(w, out)
}

// apiRun reads a report group (legacy report card / single report): member tabs + selected body.
func (s *Server) apiRun(w http.ResponseWriter, r *http.Request, user string) {
	key := r.PathValue("key")
	members := s.runMembers(r, user, key)
	if len(members) == 0 {
		jsonErrorCode(w, http.StatusNotFound, "run_not_found", "未找到该 run")
		return
	}
	members, defID := s.orderAndDefault(members)
	selID, _ := strconv.ParseInt(r.URL.Query().Get("r"), 10, 64)
	if !repInList(members, selID) {
		selID = defID
	}
	rep, verdict := s.loadRep(r, user, selID)
	verdict.setHeader(w)
	// Tabs carry their version (ADR 0024) so the reader can collapse the two axes properly: one tab
	// per report type, with a version switcher inside it. Without it, two written forms of one
	// analysis appear as two tabs with the same label, which reads as a duplicate rather than as a
	// choice.
	tabs := make([]map[string]any, 0, len(members))
	for _, m := range members {
		tabs = append(tabs, map[string]any{"id": m.ID, "label": m.Label, "rtype": m.RType, "version": m.Version,
			"title": s.repDisplayTitle(&m)})
	}
	first := members[0]
	out := map[string]any{
		"key": key, "symbol": first.Symbol, "name": s.names.Get(first.Symbol), "date": first.Date,
		"selId": selID, "tabs": tabs, "rep": repJSON(rep, s.names.Get),
	}
	if !verdict.Allowed {
		out["read_quota_blocked"] = verdict.facts()
	}
	if prediction := s.forecastReadingSummary(r, user, rep); prediction != nil {
		out["prediction"] = prediction
	}
	s.attachKeyData(out, r, user, rep, s.viewerScopeFor(r.Context(), user))
	writeJSON(w, out)
}

func repJSON(rep *Rep, nameOf func(string) string) map[string]any {
	if rep == nil {
		return nil
	}
	cur := ""
	if nameOf != nil {
		cur = nameOf(rep.Symbol)
	}
	asof := firstNonEmpty(rep.Name, cur) // as-of snapshot; fall back to current for pre-snapshot reports
	return map[string]any{
		"id": rep.ID, "title": rep.Title, "symbol": rep.Symbol,
		"name": asof, "curName": cur, // name = as-of; curName = current (client shows both when they differ)
		// displayTitle folds the as-of name into the title ("001696 宗申动力 投资决策建议") for the
		// reader heading and print-fallback filename; the server computes it once so the download
		// filenames (MD/PDF Content-Disposition) and the SPA agree. Raw title stays for machine use.
		"displayTitle": displayTitle(rep.Title, rep.Symbol, asof),
		"date":         rep.Date, "time": rep.Time, "kind": repKind(*rep), "rtype": rep.RType, "source": rep.Source,
		"md": rep.MD, "html": rep.HTML,
	}
}

// ---------- Admin: entry buttons ----------

func linksJSON(ls []Link) []map[string]any {
	out := make([]map[string]any, 0, len(ls))
	for _, l := range ls {
		out = append(out, map[string]any{"id": l.ID, "label": l.Label, "url": l.URL, "icon": l.Icon, "newTab": l.NewTab, "groupId": l.GroupID, "ord": l.Ord, "visible": l.Visible})
	}
	return out
}

func linkGroupsJSON(gs []LinkGroup) []map[string]any {
	out := make([]map[string]any, 0, len(gs))
	for _, g := range gs {
		out = append(out, map[string]any{"id": g.ID, "name": g.Name, "mode": g.Mode, "showLabel": g.ShowLabel, "icon": g.Icon, "ord": g.Ord, "visible": g.Visible})
	}
	return out
}

// homeVisibleLinks filters entry buttons to what the home page shows: a visible link whose group
// is also visible (or which is ungrouped). Hidden links, and links inside a hidden group, drop out
// — but they all stay in the admin view (which passes the unfiltered lists).
func homeVisibleLinks(ls []Link, gs []LinkGroup) []Link {
	hiddenGroup := map[int64]bool{}
	for _, g := range gs {
		if !g.Visible {
			hiddenGroup[g.ID] = true
		}
	}
	out := make([]Link, 0, len(ls))
	for _, l := range ls {
		if l.Visible && !hiddenGroup[l.GroupID] {
			out = append(out, l)
		}
	}
	return out
}

// visibleGroups keeps only the groups shown on the home page (hidden ones stay in admin).
func visibleGroups(gs []LinkGroup) []LinkGroup {
	out := make([]LinkGroup, 0, len(gs))
	for _, g := range gs {
		if g.Visible {
			out = append(out, g)
		}
	}
	return out
}

func (s *Server) apiAdminLinks(w http.ResponseWriter, r *http.Request, user string) {
	writeJSON(w, map[string]any{"links": linksJSON(s.st.Links()), "groups": linkGroupsJSON(s.st.LinkGroups())})
}

func (s *Server) apiLinkAdd(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Label, URL, Icon string
		NewTab           *bool // pointer so an omitted field defaults to true (open in new tab)
	}
	readJSON(r, &in)
	ord := 0
	if ls := s.st.Links(); len(ls) > 0 {
		ord = ls[len(ls)-1].Ord + 1
	}
	// New links start ungrouped (top-level); grouping is done by dragging in the layout.
	s.st.AddLink(strings.TrimSpace(in.Label), strings.TrimSpace(in.URL), strings.TrimSpace(in.Icon), in.NewTab == nil || *in.NewTab, 0, ord)
	writeJSON(w, okJSON)
}

func (s *Server) apiLinkEdit(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Label, URL, Icon string
		NewTab           *bool
		Visible          *bool // pointer so an omitted field defaults to visible
	}
	readJSON(r, &in)
	s.st.UpdateLinkFields(pathID(r, "id"), strings.TrimSpace(in.Label), strings.TrimSpace(in.URL), strings.TrimSpace(in.Icon), in.NewTab == nil || *in.NewTab, in.Visible == nil || *in.Visible)
	writeJSON(w, okJSON)
}

func (s *Server) apiLinkDelete(w http.ResponseWriter, r *http.Request, user string) {
	s.st.DeleteLink(pathID(r, "id"))
	writeJSON(w, okJSON)
}

// apiLinkLayout persists the whole entry-button layout in one shot: the ordered mix of group
// headers and links (from the admin's single drag list). Walked once — each group gets its
// order; each link is assigned to the most recent group above it (0 = top-level) + an order.
//
// Group ids are checked against the ones that still exist, and a header naming a group that does
// not sends the buttons under it to the top level instead. The payload is whatever the browser read
// on its last GET, so a group deleted since — in another tab, or by another admin — is still in it;
// the group's own UPDATE is a harmless no-op, but the links below it were being stamped with a
// group id nothing resolves. That hides them from the home page AND from this admin page at once,
// with no way back through the UI: re-creating the group gets a new id, so recovery was a hand-run
// UPDATE on the links table.
//
// Top level is the right landing place rather than some other group, because it is exactly what
// DeleteLinkGroup already does to the links a deleted group was holding.
func (s *Server) apiLinkLayout(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Items []struct {
			Kind string `json:"kind"` // "group" | "link"
			ID   int64  `json:"id"`
		} `json:"items"`
	}
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	live := map[int64]bool{}
	for _, g := range s.st.LinkGroups() {
		live[g.ID] = true
	}
	groupOrd, linkOrd := 0, 0
	var current int64
	var orphaned int
	for _, it := range in.Items {
		if it.Kind == "group" {
			if !live[it.ID] {
				current = 0
				orphaned++
				continue
			}
			if err := s.st.SetLinkGroupOrder(it.ID, groupOrd); err != nil {
				jsonError(w, http.StatusInternalServerError, err.Error())
				return
			}
			groupOrd++
			current = it.ID
			continue
		}
		if err := s.st.SetLinkGroupAndOrder(it.ID, current, linkOrd); err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		linkOrd++
	}
	if orphaned > 0 {
		log.Printf("link layout: %d group header(s) no longer exist; their buttons moved to the top level", orphaned)
	}
	writeJSON(w, map[string]any{"ok": true, "orphanedGroups": orphaned})
}

func normalizeLinkGroupMode(m string) string {
	switch m {
	case "row", "expand", "popover", "modal":
		return m
	default:
		return "row"
	}
}

func (s *Server) apiLinkGroupAdd(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Name, Mode, Icon string
		ShowLabel        *bool
	}
	readJSON(r, &in)
	ord := 0
	if gs := s.st.LinkGroups(); len(gs) > 0 {
		ord = gs[len(gs)-1].Ord + 1
	}
	id, err := s.st.AddLinkGroup(strings.TrimSpace(in.Name), normalizeLinkGroupMode(in.Mode), in.ShowLabel == nil || *in.ShowLabel, strings.TrimSpace(in.Icon), ord)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"id": id})
}

func (s *Server) apiLinkGroupEdit(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Name, Mode, Icon string
		ShowLabel        *bool
		Visible          *bool // pointer so an omitted field defaults to visible
	}
	readJSON(r, &in)
	s.st.UpdateLinkGroup(pathID(r, "id"), strings.TrimSpace(in.Name), normalizeLinkGroupMode(in.Mode), in.ShowLabel == nil || *in.ShowLabel, strings.TrimSpace(in.Icon), in.Visible == nil || *in.Visible)
	writeJSON(w, okJSON)
}

func (s *Server) apiLinkGroupDelete(w http.ResponseWriter, r *http.Request, user string) {
	s.st.DeleteLinkGroup(pathID(r, "id"))
	writeJSON(w, okJSON)
}

// ---------- Admin: report types (category dropdown + drag-and-drop + add/remove, reuses manageTypes grouping) ----------

func (s *Server) apiAdminTypes(w http.ResponseWriter, r *http.Request, user string) {
	cfg := s.st.TypeConfigs()
	// Group each type by its ACTUAL category so custom (user-added) categories get
	// their own group. Order: preset categories (that have rows), then custom
	// categories (sorted), then legacy fallback rows, with the current
	// uncategorized group always last.
	presets := []string{"重组决策", "投资决策", "深度研究", "技术分析", "事件监测"}
	presetSet := map[string]bool{}
	for _, k := range presets {
		presetSet[k] = true
	}
	byKind := map[string][]map[string]any{}
	for _, name := range s.st.DiscoveredTypes() {
		c := cfg[name]
		k := c.Kind
		if k == "" {
			k = runKind([]string{name})
		}
		if k == "" {
			k = "其他"
		}
		byKind[k] = append(byKind[k], map[string]any{
			"name": name, "kind": k, "ord": c.Ord, "isSummary": c.IsSummary, "label": c.Label})
	}
	var custom []string
	for k := range byKind {
		if !presetSet[k] && k != "其他" {
			custom = append(custom, k)
		}
	}
	sort.Strings(custom)

	var order []string
	for _, k := range presets {
		if len(byKind[k]) > 0 {
			order = append(order, k)
		}
	}
	for _, k := range custom {
		if k != "未分类" {
			order = append(order, k)
		}
	}
	if len(byKind["其他"]) > 0 {
		order = append(order, "其他")
	}
	if len(byKind["未分类"]) > 0 {
		order = append(order, "未分类")
	}

	var groups []map[string]any
	for _, k := range order {
		rows := byKind[k]
		sort.SliceStable(rows, func(i, j int) bool {
			oi, oj := rows[i]["ord"].(int), rows[j]["ord"].(int)
			if oi != oj {
				return oi < oj
			}
			return rows[i]["name"].(string) < rows[j]["name"].(string)
		})
		groups = append(groups, map[string]any{"kind": k, "rows": rows})
	}
	// Dropdown suggestions: preset categories + existing custom ones (users can
	// also type a brand-new category via the AutoComplete on the client).
	kinds := append([]string{}, presets...)
	kinds = append(kinds, custom...)
	writeJSON(w, map[string]any{"groups": groups, "kinds": kinds, "colors": s.st.KindColors()})
}

// apiKindColorSave upserts the antd Tag color for one kind (大类), used by the
// color picker next to each kind-group header on the Types Management page.
func (s *Server) apiKindColorSave(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Kind  string
		Color string
	}
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		jsonError(w, http.StatusBadRequest, "kind required")
		return
	}
	s.st.SetKindColor(kind, strings.TrimSpace(in.Color))
	writeJSON(w, okJSON)
}

func (s *Server) apiTypesSave(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Rows []struct {
			Name    string
			Label   string
			Kind    string
			Summary bool
		} `json:"rows"`
	}
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	cfg := s.st.TypeConfigs() // keep existing sort positions (ord is only changed by drag-and-drop)
	for _, row := range in.Rows {
		kind := strings.TrimSpace(row.Kind)
		s.st.UpsertTypeConfig(row.Name, kind, strings.TrimSpace(row.Label), cfg[row.Name].Ord, row.Summary)
		if kind != "" && kind != cfg[row.Name].Kind {
			s.st.SetReportsKind(row.Name, kind) // propagate the category change to already-stored reports
		}
	}
	writeJSON(w, okJSON)
}

func (s *Server) apiTypesAdd(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Name    string
		Kind    string
		Label   string
		Summary bool
	}
	readJSON(r, &in)
	name := strings.TrimSpace(in.Name)
	if name == "" {
		jsonError(w, http.StatusBadRequest, "name required")
		return
	}
	ord := 1
	for _, c := range s.st.TypeConfigs() {
		if c.Ord >= ord {
			ord = c.Ord + 1
		}
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = runKind([]string{name})
	}
	s.st.UpsertTypeConfig(name, kind, strings.TrimSpace(in.Label), ord, in.Summary)
	writeJSON(w, okJSON)
}

// apiTypesReorder persists the strip's order. It writes only names that still exist.
//
// SetTypeOrder is an upsert, and deliberately so: a DISCOVERED type — one that reports carry but
// nobody has configured — has no row to update, and dragging it has to create one. The same upsert
// will just as happily create a row for a name that no longer exists anywhere, and the browser is
// full of those: the list it drags came from a GET, and a type deleted since (by this admin in
// another tab, or by another admin) is still in it. The type came back — uncategorised, unlabelled,
// and back in the reader's category filter and every run form — and deleting it again only held
// until the next drag.
//
// Reordering is not a creating operation, so it refuses to be one. Unknown names are dropped rather
// than rejected: a stale drag is a race, not a mistake, and failing the whole save would strand the
// order of the rows that ARE still there.
func (s *Server) apiTypesReorder(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Names []string `json:"names"`
	}
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	known := map[string]bool{}
	for _, n := range s.st.DiscoveredTypes() {
		known[n] = true
	}
	ord := 0
	var dropped []string
	for _, n := range in.Names {
		if !known[n] {
			dropped = append(dropped, n)
			continue
		}
		if err := s.st.SetTypeOrder(n, ord); err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		ord++
	}
	if len(dropped) > 0 {
		// Said out loud, because from the admin's seat the drag succeeded and the strip they were
		// looking at was already out of date. The page reloads on the answer below.
		log.Printf("types reorder: ignored %d name(s) that no longer exist: %v", len(dropped), dropped)
	}
	writeJSON(w, map[string]any{"ok": true, "dropped": dropped})
}

func (s *Server) apiTypesDelete(w http.ResponseWriter, r *http.Request, user string) {
	s.st.DeleteTypeConfig(r.PathValue("name"))
	writeJSON(w, okJSON)
}

// apiTypesRestoreDefaults wipes the type configuration and re-seeds the shipped
// first-run defaults — the "恢复默认" button. The page returns to exactly the set
// the program generates on first run; admin-added custom types are removed.
// Report data is untouched: a type that still has reports reappears as an
// unconfigured (discovered) entry. Returns how many defaults were seeded.
func (s *Server) apiTypesRestoreDefaults(w http.ResponseWriter, r *http.Request, user string) {
	s.st.ClearTypeConfigs()
	n := seedDefaultTypes(s.st)
	seedDefaultKindColors(s.st) // also restore the shipped kind → color mapping
	writeJSON(w, map[string]any{"ok": true, "restored": n})
}

// ---------- Admin: accounts ----------

// userJSON is the enriched account row the admin UI renders. primaryGroup is 0 when
// the user has no assigned group (they inherit the Default group).
func userJSON(u User, primaryGroup int64) map[string]any {
	return map[string]any{
		"username": u.Username, "role": u.EffRole(), "display_name": u.DisplayName,
		"email": u.Email, "active": u.Active, "last_login": u.LastLogin, "last_seen": u.LastSeen, "primary_group": primaryGroup,
		"expires_at": u.ExpiresAt,
		// Whether the account signs in through an IdP, and which one. The users page needs this to
		// badge the row and to offer revoking the binding; without it an admin could not tell a
		// federated account from a local one, which is also why offering them a password reset was
		// a dead end they only discovered on failure.
		"federated": u.IsFederated(), "sso_slug": u.SourceRef,
	}
}

func (s *Server) apiAdminUsers(w http.ResponseWriter, r *http.Request, user string) {
	us := s.st.Users()
	primary := s.st.AllPrimaryGroups()
	out := make([]map[string]any, 0, len(us))
	for _, u := range us {
		out = append(out, userJSON(u, primary[u.Username]))
	}
	roles := make([]map[string]any, 0, len(roleRegistry))
	for _, ro := range roleRegistry {
		roles = append(roles, map[string]any{"code": ro.Code, "name": ro.Name})
	}
	groups, err := s.adminGroupsJSON()
	if err != nil {
		jsonErrorCode(w, http.StatusInternalServerError, "db_error", "database error")
		return
	}
	writeJSON(w, map[string]any{"users": out, "me": user, "roles": roles, "groups": groups})
}

// parseExpiry validates an account-validity date from the admin UI: "" clears it (never expires),
// otherwise it must be a "YYYY-MM-DD" panel-tz civil date. Returns the normalized value to store.
func parseExpiry(raw string) (string, error) {
	exp := strings.TrimSpace(raw)
	if exp == "" {
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", exp); err != nil {
		return "", fmt.Errorf("expires_at must be a YYYY-MM-DD date")
	}
	return exp, nil
}

func (s *Server) apiUserAdd(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Username     string `json:"username"`
		Password     string `json:"password"`
		Role         string `json:"role"`
		DisplayName  string `json:"display_name"`
		Email        string `json:"email"`
		PrimaryGroup int64  `json:"primary_group"`
		ExpiresAt    string `json:"expires_at"`
	}
	readJSON(r, &in)
	// Folded, not merely trimmed: a case variant of an existing name would be a second account
	// sharing the first one's read principal.
	name := normalizeUsername(in.Username)
	if name == "" || in.Password == "" {
		jsonError(w, http.StatusBadRequest, "username and password required")
		return
	}
	if isReservedUsername(name) {
		jsonError(w, http.StatusBadRequest, errReservedUsername.Error())
		return
	}
	if err := validateNewPassword(in.Password); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	expiry, err := parseExpiry(in.ExpiresAt)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.st.UsernameTaken(name) {
		jsonError(w, http.StatusBadRequest, "username already exists")
		return
	}
	h, err := bcrypt.GenerateFromPassword([]byte(in.Password), 12)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not set password")
		return
	}
	if err := s.st.createOUAccount(name, string(h), validRole(in.Role), strings.TrimSpace(in.DisplayName),
		strings.TrimSpace(in.Email), expiry, in.PrimaryGroup); err != nil {
		ouWriteHTTPError(w, err)
		return
	}
	s.recordChange(r, user, AuditUserCreate, "user", name, map[string]any{
		"via": "admin", "role": validRole(in.Role), "primary_group": in.PrimaryGroup})
	writeJSON(w, okJSON)
}

// apiUserSave is a partial update: only the fields present in the body are applied,
// so the password-reset modal and the full edit form can share one endpoint.
func (s *Server) apiUserSave(w http.ResponseWriter, r *http.Request, user string) {
	name := r.PathValue("name")
	u := s.st.GetUser(name)
	if u == nil {
		jsonError(w, http.StatusNotFound, "not found")
		return
	}
	var in ouAccountPatch
	readJSON(r, &in)
	pw := in.Password
	if pw != "" {
		if err := validateNewPassword(pw); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		h, err := bcrypt.GenerateFromPassword([]byte(pw), 12)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, "could not set password")
			return
		}
		in.Password = string(h)
	}
	if in.ExpiresAt != nil {
		expiry, err := parseExpiry(*in.ExpiresAt)
		if err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		in.ExpiresAt = &expiry
	}
	changes, err := s.st.saveOUAccount(name, user, time.Now().In(s.panelLocation()).Format("2006-01-02"), in)
	if err != nil {
		ouWriteHTTPError(w, err)
		return
	}
	for _, detail := range changes {
		s.recordChange(r, user, AuditUserChange, "user", name, detail)
	}
	if pw != "" {
		if err := s.revokeMCPTokensOf(r, name, "password_set"); err != nil {
			log.Printf("mcp: revoke credentials of %s after an administrator set the password: %v", name, err)
			jsonError(w, http.StatusInternalServerError, "the password was set but the account's access tokens could not be revoked; revoke them from its page")
			return
		}
	}
	writeJSON(w, okJSON)
}

func (s *Server) apiUserDelete(w http.ResponseWriter, r *http.Request, user string) {
	name := r.PathValue("name")
	u := s.st.GetUser(name)
	if u != nil && name != user && !(u.IsAdmin() && s.st.CountAdmins() <= 1) {
		s.st.DeleteUser(name)
		// After the delete, so a refusal (last admin, or deleting yourself) records nothing.
		// The row outlives the account on purpose: "who removed this" is asked precisely when
		// the account is gone.
		s.recordChange(r, user, AuditUserDelete, "user", name, map[string]any{"role": u.Role})
	}
	writeJSON(w, okJSON)
}

// ---------- Admin: system settings ----------
// old_base/old_user/old_pass persist as inert settings after the legacy importer was
// removed (the old portal is fully retired); they have no remaining consumer.

// validPublicURL accepts an http(s) origin and nothing else. A path would be concatenated into
// every reset link and redirect URL, and an IdP handed a redirect_uri it was not registered with
// rejects the login — a failure that surfaces at someone else's sign-in, not at this form.
func validPublicURL(raw string) bool {
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	return u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

func (s *Server) apiAdminSettings(w http.ResponseWriter, r *http.Request, user string) {
	out := map[string]any{
		"oldBase":  s.st.GetSetting("old_base", ""),
		"oldUser":  s.st.GetSetting("old_user", ""),
		"hasPass":  s.st.GetSetting("old_pass", "") != "",
		"timezone": s.st.GetSetting("timezone", ""), // "" = follow system zone
		// The portal's canonical origin. It lived on the email page because reset links were the
		// first thing to need an origin a forged Host header cannot poison, but six more features
		// depend on it now — SAML entity id and ACS URL, the OIDC redirect URL, the WebAuthn
		// relying-party id, registration links and the captcha host check — so it belongs with the
		// deployment's own settings. The stored key is unchanged.
		"publicUrl": s.st.GetSetting("public_url", ""),
		"newCount":  s.st.CountNew(),
		// How hard the update prompt insists (dismissible / persistent / required / automatic).
		"updatePromptPolicy": s.updatePromptPolicy(),
		"versionAudience":    s.versionAudience(),
	}
	for k, v := range s.siteSettingsJSON() {
		out[k] = v
	}
	writeJSON(w, out)
}

// apiTypesRecompute re-applies the subtype→大类 (类型管理) mapping to every stored
// report — the "重新分类" button. Returns how many reports changed kind.
func (s *Server) apiTypesRecompute(w http.ResponseWriter, r *http.Request, user string) {
	n, err := s.st.RecomputeKinds()
	if err != nil {
		jsonErrorCode(w, http.StatusInternalServerError, "recompute_failed", "重新分类失败")
		return
	}
	writeJSON(w, map[string]any{"ok": true, "updated": n})
}

func (s *Server) apiSettingsSave(w http.ResponseWriter, r *http.Request, user string) {
	// All pointers: a nil field was omitted from the request → leave that setting
	// untouched, so a timezone-only save can't wipe the legacy creds and vice-versa.
	//
	// The five Announcement* fields are retained for ONE release line and nothing sends them any
	// more — announcements are rows now (ADR 0025), and upgrade_v04.go has already folded the keys
	// they write into the table. They stay only so an operator who rolls back mid-upgrade still has
	// a working settings save. Delete them, and their three error codes, at the next release line.
	var in struct {
		OldBase, OldUser, OldPass, Timezone, SiteTitle, SiteLogoUrl, FooterText, PwaIconUrl      *string
		PublicUrl                                                                                *string
		AnnouncementLevel, AnnouncementTitle, AnnouncementContent, HomeMoreStyle, VersionDisplay *string
		VersionAudience                                                                          *string
		// The site's price colour convention: red_up (A-share, the default) or green_up (US style).
		MarketColors *string
		// The site-wide effect preset (siteEffects); none switches it off.
		SiteEffect                                                                            *string
		FooterShowInfo, FooterShowVersion, PwaEnabled, AnnouncementEnabled, AnnouncementPopup *bool
		// How hard the update prompt insists (dismissible / persistent / required / automatic). One enum, not a
		// pair of switches: see update_api.go.
		UpdatePromptPolicy *string
		// Whether the reader-facing announcement bands fold their overflow (ADR 0025). A site-wide
		// display switch, so it rides the site-settings endpoint rather than earning one of its
		// own; the announcements page posts it by itself, which is what per-field merge is for.
		AnnouncementCollapse *bool
	}
	readJSON(r, &in)
	// Validate before writing anything so a bad field can't half-apply.
	if in.Timezone != nil {
		if tz := strings.TrimSpace(*in.Timezone); tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				jsonErrorCode(w, http.StatusBadRequest, "bad_timezone", "无效的时区")
				return
			}
		}
	}
	// An origin only: a path here would be silently concatenated into every redirect and reset
	// link, and an IdP that is handed a redirect_uri it was not configured with refuses the login.
	if in.PublicUrl != nil {
		if v := strings.TrimSpace(*in.PublicUrl); v != "" && !validPublicURL(v) {
			jsonErrorCode(w, http.StatusBadRequest, "bad_public_url",
				"公开网址必须是 http(s) origin，例如 https://portal.example.com")
			return
		}
	}
	if in.SiteTitle != nil && len([]rune(strings.TrimSpace(*in.SiteTitle))) > maxSiteTitleRunes {
		jsonErrorCode(w, http.StatusBadRequest, "site_title_too_long", "站点标题过长")
		return
	}
	if in.SiteLogoUrl != nil && !validSiteLogoURL(strings.TrimSpace(*in.SiteLogoUrl)) {
		jsonErrorCode(w, http.StatusBadRequest, "bad_logo_url", "无效的 Logo 地址")
		return
	}
	if in.FooterText != nil && len([]rune(strings.TrimSpace(*in.FooterText))) > maxFooterTextRunes {
		jsonErrorCode(w, http.StatusBadRequest, "footer_too_long", "底部信息过长")
		return
	}
	if in.AnnouncementLevel != nil && !validAnnouncementLevel(strings.TrimSpace(*in.AnnouncementLevel)) {
		jsonErrorCode(w, http.StatusBadRequest, "bad_announcement_level", "无效的公告级别")
		return
	}
	if in.AnnouncementTitle != nil && len([]rune(strings.TrimSpace(*in.AnnouncementTitle))) > maxAnnouncementTitleRunes {
		jsonErrorCode(w, http.StatusBadRequest, "announcement_title_too_long", "公告标题过长")
		return
	}
	if in.AnnouncementContent != nil && len([]rune(strings.TrimSpace(*in.AnnouncementContent))) > maxAnnouncementContentRunes {
		jsonErrorCode(w, http.StatusBadRequest, "announcement_content_too_long", "公告内容过长")
		return
	}
	if in.PwaIconUrl != nil && !validSiteLogoURL(strings.TrimSpace(*in.PwaIconUrl)) {
		jsonErrorCode(w, http.StatusBadRequest, "bad_pwa_icon_url", "无效的安装图标地址")
		return
	}
	// An unknown policy is refused, not coerced: a silent fallback to the default would tell an
	// admin their choice was kept when it was not.
	if in.UpdatePromptPolicy != nil && !validUpdatePromptPolicy(*in.UpdatePromptPolicy) {
		jsonErrorCode(w, http.StatusBadRequest, "bad_update_policy",
			"更新提示策略必须是 dismissible、persistent、required 或 automatic 之一")
		return
	}
	if in.VersionDisplay != nil && !validVersionDisplay(*in.VersionDisplay) {
		jsonErrorCode(w, http.StatusBadRequest, "bad_version_display",
			"版本号位置必须是 hidden、footer 或 header 之一")
		return
	}
	if in.VersionAudience != nil && !validVersionAudience(*in.VersionAudience) {
		jsonErrorCode(w, http.StatusBadRequest, "bad_version_audience",
			"版本号可见范围必须是 admins 或 everyone")
		return
	}
	if in.MarketColors != nil && !validMarketColors(*in.MarketColors) {
		jsonErrorCode(w, http.StatusBadRequest, "bad_market_colors",
			"涨跌颜色必须是 red_up 或 green_up 之一")
		return
	}
	if in.SiteEffect != nil && !slices.Contains(siteEffects, *in.SiteEffect) {
		jsonErrorCode(w, http.StatusBadRequest, "bad_site_effect",
			"全站效果必须是 "+strings.Join(siteEffects, "、")+" 之一")
		return
	}
	if in.OldBase != nil {
		s.st.SetSetting("old_base", strings.TrimSpace(*in.OldBase))
	}
	if in.OldUser != nil {
		s.st.SetSetting("old_user", strings.TrimSpace(*in.OldUser))
	}
	if in.OldPass != nil && *in.OldPass != "" { // empty = don't change the password
		s.st.SetSetting("old_pass", *in.OldPass)
	}
	if in.Timezone != nil { // "" clears → follow system zone
		s.st.SetSetting("timezone", strings.TrimSpace(*in.Timezone))
	}
	if in.PublicUrl != nil {
		s.st.SetSetting("public_url", strings.TrimSpace(*in.PublicUrl))
	}
	if in.SiteTitle != nil { // "" clears → localized default brand title
		s.st.SetSetting("site_title", strings.TrimSpace(*in.SiteTitle))
	}
	if in.SiteLogoUrl != nil { // "" clears → built-in SVG mark
		s.st.SetSetting("site_logo_url", strings.TrimSpace(*in.SiteLogoUrl))
	}
	if in.HomeMoreStyle != nil {
		s.st.SetSetting("home_more_style", normalizeHomeMoreStyle(*in.HomeMoreStyle))
	}
	if in.FooterText != nil { // "" clears → use the site title as footer text
		s.st.SetSetting("footer_text", strings.TrimSpace(*in.FooterText))
	}
	if in.FooterShowInfo != nil {
		s.st.SetSetting("footer_show_info", strconv.FormatBool(*in.FooterShowInfo))
	}
	if in.FooterShowVersion != nil {
		s.st.SetSetting("footer_show_version", strconv.FormatBool(*in.FooterShowVersion))
		if in.VersionDisplay == nil {
			placement := versionDisplayFooter
			if !*in.FooterShowVersion {
				placement = versionDisplayHidden
			}
			s.st.SetSetting("version_display", placement)
		}
	}
	if in.VersionDisplay != nil {
		placement := normalizeVersionDisplay(*in.VersionDisplay)
		s.st.SetSetting("version_display", placement)
		s.st.SetSetting("footer_show_version", strconv.FormatBool(placement != versionDisplayHidden))
	}
	if in.MarketColors != nil {
		s.st.SetSetting("market_colors", normalizeMarketColors(*in.MarketColors))
	}
	if in.SiteEffect != nil {
		s.st.SetSetting("site_effect", *in.SiteEffect)
	}
	if in.VersionAudience != nil {
		s.st.SetSetting("version_audience", strings.TrimSpace(strings.ToLower(*in.VersionAudience)))
	}
	if in.PwaEnabled != nil {
		s.st.SetSetting("pwa_enabled", strconv.FormatBool(*in.PwaEnabled))
	}
	if in.PwaIconUrl != nil { // "" clears → follow site logo / built-in default logo
		s.st.SetSetting("pwa_icon_url", strings.TrimSpace(*in.PwaIconUrl))
	}
	if in.AnnouncementEnabled != nil {
		s.st.SetSetting("announcement_enabled", strconv.FormatBool(*in.AnnouncementEnabled))
	}
	if in.AnnouncementPopup != nil {
		s.st.SetSetting("announcement_popup", strconv.FormatBool(*in.AnnouncementPopup))
	}
	if in.UpdatePromptPolicy != nil {
		s.st.SetSetting(updatePromptPolicySetting, normalizeUpdatePromptPolicy(*in.UpdatePromptPolicy))
	}
	if in.AnnouncementCollapse != nil {
		s.st.SetSetting("announcement_collapse", strconv.FormatBool(*in.AnnouncementCollapse))
	}
	if in.AnnouncementLevel != nil {
		s.st.SetSetting("announcement_level", normalizeAnnouncementLevel(*in.AnnouncementLevel))
	}
	if in.AnnouncementTitle != nil {
		s.st.SetSetting("announcement_title", strings.TrimSpace(*in.AnnouncementTitle))
	}
	if in.AnnouncementContent != nil {
		s.st.SetSetting("announcement_content", strings.TrimSpace(*in.AnnouncementContent))
	}
	// Field NAMES, never values. Half this payload is settings whose values are of no
	// forensic interest and the other half includes an SMTP password; recording which knobs
	// an admin touched is the useful half and carries none of the risk.
	s.recordChange(r, user, AuditPolicyChange, "settings", "", map[string]any{"fields": changedSettingFields(in)})
	writeJSON(w, okJSON)
}

func settingBool(raw string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func validSiteLogoURL(raw string) bool {
	if raw == "" {
		return true
	}
	if len(raw) > maxSiteLogoBytes {
		return false
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "data:image/") {
		meta, _, ok := strings.Cut(lower, ",")
		return ok && strings.HasSuffix(meta, ";base64")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "http", "https":
		return u.Host != ""
	case "":
		return strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.Contains(raw, "\\")
	default:
		return false
	}
}

// ---------- Admin: multiple tokens (Dify API auth) ----------

func (s *Server) apiAdminTokens(w http.ResponseWriter, r *http.Request, user string) {
	ts := s.st.ListTokens()
	out := make([]map[string]any, 0, len(ts))
	for _, t := range ts {
		out = append(out, map[string]any{"id": t.ID, "prefix": t.Prefix, "name": t.Name,
			"scope": t.Scope, "scopes": t.Scopes, "legacy_write_only": t.LegacyWriteOnly, "created": t.Created, "expires": t.Expires, "lastUsed": t.LastUsed})
	}
	writeJSON(w, map[string]any{"tokens": out})
}

// POST /api/admin/tokens — create a machine token.
//
// The grant is `scopes`, an array of resource:level (ADR 0054). The older single `scope` (all, ingest or
// query, or notify:<service>) is still accepted and mapped through the registry's table; giving both is
// refused. A machine token may hold only what the registry lets a machine hold, so runs, schedules,
// notifications and extensions are refused here.
func (s *Server) apiTokenAdd(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Name    string
		Scope   string
		Scopes  *[]string
		Expires string
	}
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	exp, validExpiry := normalizeTokenExpiry(in.Expires)
	if !validExpiry {
		mcpRefusal(w, http.StatusBadRequest, "invalid_expires")
		return
	}
	name := strings.TrimSpace(in.Name)
	token := randToken()
	var grant scopeGrant
	var err error
	switch {
	case in.Scopes != nil && in.Scope != "":
		mcpRefusal(w, http.StatusBadRequest, "invalid_scope")
		return
	case in.Scopes != nil:
		grant, err = parseScopeList(*in.Scopes)
		if err != nil || len(grant) == 0 {
			mcpRefusal(w, http.StatusBadRequest, "invalid_scope")
			return
		}
		if !grantableTo(credMachine).covers(grant) {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "a machine token cannot hold these scopes", "code": "scope_not_allowed",
				"scopes": grantBeyond(grant, grantableTo(credMachine))})
			return
		}
		err = s.st.CreateMachineToken(token, name, grant, exp)
	default:
		if _, notificationScope := notificationServiceScope(in.Scope); notificationScope {
			err = s.st.CreateToken(token, name, in.Scope, exp)
			break
		}
		var ok bool
		if in.Scope == "" {
			in.Scope = "all"
		}
		if grant, ok = legacyTokenScope(in.Scope); !ok {
			jsonError(w, http.StatusBadRequest, "invalid token scope")
			return
		}
		err = s.st.CreateMachineToken(token, name, grant, exp)
	}
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not create token")
		return
	}
	// The NAME, scope and expiry — never the token. A credential in an audit row is a
	// credential in every backup of it, and the row exists to say one was minted, not to
	// be a second place to find it.
	granted := []string{}
	if grant != nil {
		granted = grant.List()
	}
	// The target is the token's id, as for update, rotate and delete; the name stays in the detail.
	targetID := ""
	if id, ok := s.st.TokenIDFor(token); ok {
		targetID = itoa64(id)
	}
	s.recordChange(r, user, AuditTokenCreate, "token", targetID,
		map[string]any{"name": name, "scope": in.Scope, "scopes": strings.Join(granted, " "), "expires": exp})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"ok": true, "token": token, "scopes": granted})
}

// normalizeTokenExpiry turns the value a form or script sends into the stored instant. Empty means the token
// never expires, a date alone expires at the end of that day, and a full "YYYY-MM-DD HH:MM:SS" is kept as
// given. Anything else is refused: the store compares expiry as text, so a value in another shape could sort
// after every real time and never expire.
func normalizeTokenExpiry(raw string) (string, bool) {
	exp := strings.TrimSpace(raw)
	if exp == "" {
		return "", true
	}
	if len(exp) == 10 {
		exp += " 23:59:59"
	}
	at, err := time.ParseInLocation(tokenExpiryLayout, exp, time.Local)
	if err != nil {
		return "", false
	}
	return at.Format(tokenExpiryLayout), true
}

// PATCH /api/admin/tokens/{id} — edit a machine token. Every field is optional and absent means unchanged;
// `expires: ""` is an explicit "never expires". The secret does not change (see apiTokenRotate).
//
// `scopes` is validated exactly as on create. Saving one stores scope "custom", which is the re-grant ADR 0054
// describes for a legacy ingest token. A notification publisher token (notify:<name>) is an identity rather
// than a grant, so only its name and expiry can change.
func (s *Server) apiTokenEdit(w http.ResponseWriter, r *http.Request, user string) {
	id := pathID(r, "id")
	cur, found := s.st.TokenByID(id)
	if !found {
		jsonError(w, http.StatusNotFound, "token not found")
		return
	}
	var in struct {
		Name    *string
		Scopes  *[]string
		Expires *string
	}
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	var grant scopeGrant
	if in.Scopes != nil {
		if _, publisher := notificationServiceScope(cur.Scope); publisher {
			mcpRefusal(w, http.StatusBadRequest, "notify_grant_fixed")
			return
		}
		var err error
		grant, err = parseScopeList(*in.Scopes)
		if err != nil || len(grant) == 0 {
			mcpRefusal(w, http.StatusBadRequest, "invalid_scope")
			return
		}
		if !grantableTo(credMachine).covers(grant) {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "a machine token cannot hold these scopes", "code": "scope_not_allowed",
				"scopes": grantBeyond(grant, grantableTo(credMachine))})
			return
		}
	}
	var name, exp *string
	if in.Name != nil {
		v := strings.TrimSpace(*in.Name)
		name = &v
	}
	if in.Expires != nil {
		v, ok := normalizeTokenExpiry(*in.Expires)
		if !ok {
			mcpRefusal(w, http.StatusBadRequest, "invalid_expires")
			return
		}
		exp = &v
	}
	if err := s.st.UpdateToken(id, name, exp, grant); err != nil {
		if errors.Is(err, errTokenNotFound) {
			jsonError(w, http.StatusNotFound, "token not found")
			return
		}
		jsonError(w, http.StatusInternalServerError, "could not update token")
		return
	}
	// Which parts changed, and the new grant and expiry: never the secret, which an edit cannot reach.
	detail := map[string]any{"name": cur.Name}
	if name != nil {
		detail["name"], detail["renamed_from"] = *name, cur.Name
	}
	if grant != nil {
		detail["scopes"] = strings.Join(grant.List(), " ")
	}
	if exp != nil {
		detail["expires"] = *exp
	}
	s.recordChange(r, user, AuditTokenUpdate, "token", itoa64(id), detail)
	writeJSON(w, map[string]any{"ok": true})
}

// POST /api/admin/tokens/{id}/rotate — issue a new secret for a token. The old secret stops working at once;
// the response carries the new one once, as create does. An expired token is refused (409 token_expired) until its
// expiry is extended, and a rotation that lost a race to another one is refused (409 token_changed). Creating a token asks nothing beyond the admin
// session, so neither does this.
func (s *Server) apiTokenRotate(w http.ResponseWriter, r *http.Request, user string) {
	id := pathID(r, "id")
	cur, found := s.st.TokenByID(id)
	if !found {
		jsonError(w, http.StatusNotFound, "token not found")
		return
	}
	// An expired token would come back with a key that is refused at once. Extending the expiry is a
	// separate, deliberate edit, so ask for it rather than hand over a key that does not work.
	if tokenExpired(cur.Expires, time.Now()) {
		mcpRefusal(w, http.StatusConflict, "token_expired")
		return
	}
	was, ok := s.st.TokenHash(id)
	if !ok {
		jsonError(w, http.StatusNotFound, "token not found")
		return
	}
	token := randToken()
	switch err := s.st.RotateToken(id, was, token); {
	case errors.Is(err, errTokenNotFound):
		jsonError(w, http.StatusNotFound, "token not found")
		return
	case errors.Is(err, errTokenChanged):
		mcpRefusal(w, http.StatusConflict, "token_changed")
		return
	case err != nil:
		jsonError(w, http.StatusInternalServerError, "could not rotate token")
		return
	}
	s.recordChange(r, user, AuditTokenRotate, "token", itoa64(id), map[string]any{"name": cur.Name})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"ok": true, "token": token})
}

func (s *Server) apiTokenDelete(w http.ResponseWriter, r *http.Request, user string) {
	id := pathID(r, "id")
	s.st.DeleteToken(id)
	s.recordChange(r, user, AuditTokenDelete, "token", itoa64(id), nil)
	writeJSON(w, okJSON)
}
