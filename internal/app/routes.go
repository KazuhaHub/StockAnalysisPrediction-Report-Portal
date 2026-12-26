package app

import "net/http"

// Route registration, in one table.
//
// The portal has one ServeMux and something over two hundred registrations, and the question that
// matters about them is not visible in any one line: WHICH of them accept a cookie session. That
// question is what a policy that has to hold every reader somewhere (the forced-enrolment gate, and
// anything like it) has to answer completely — miss one route and the policy has a hole, and a hole
// is not something a reader of a 200-line registration block can be asked to check.
//
// So registration goes through a helper per authentication class, and the helper records the class.
// The route table that produces is then the thing tests can be written against — including, in a
// test, the assertion that nothing registers a route any other way.

// authClass is what a route accepts. It is deliberately about the CREDENTIAL rather than about the
// handler: two routes with the same class may still wrap it differently (the HTML pages redirect to
// the login form, the JSON ones answer 401), and that difference is not what the table is for.
type authClass int

const (
	// authPublic accepts no credential at all.
	authPublic authClass = iota
	// authSession requires one.
	authSession
	// authSessionOptional uses one when it is presented and works without it: the route cannot be
	// gated, because it is part of signing in or out.
	authSessionOptional
	// authAdmin / authPerm are a session plus a role check.
	authAdmin
	authPerm
	// authBearer is the machine surface: a token is the documented credential, and its token-only
	// registrations (ingest/delete/tracking writes) accept nothing else. Its READ handlers also admit a
	// browser cookie via canQuery, but the class does not put them in sessionRoutes(), so they apply the
	// forced-enrolment wall themselves (v1CanRead) instead of inheriting the session wrapper.
	authBearer
	// authSessionOrBearer is either one (canQuery) — a session IS accepted, so it is gated when a
	// session is what the caller used.
	authSessionOrBearer
	// authMachine is the authenticated machine read surface (doc 183): the one credential it accepts is
	// a machine token in an Authorization header. It never reads a cookie, so it is not a session
	// route, and it is not authBearer, whose read handlers also admit a cookie.
	authMachine
	// authAccountToken is the MCP endpoint (ADR 0050, revised by ADR 0054): it accepts an account's own
	// access token or a machine token, in an Authorization header, and nothing else. It never reads a
	// cookie, so it is not a session route, and it refuses app-bridge tokens.
	authAccountToken
)

// routeRow is one registration.
type routeRow struct {
	pattern string
	class   authClass
	perm    string // for authPerm
	gate    string // an additional handler-enforced policy
	// scope is the registry scope (scopes.go) a /api/v1 route needs. Every route of the machine API names
	// one, and TestEveryV1RouteDeclaresARegisteredScope fails when one does not.
	scope string
}

// route records the registration and hands it to the mux. Every registration in the server goes
// through here, and routes_test.go asserts that by reading this package's source.
func (s *Server) route(mux *http.ServeMux, pattern string, class authClass, perm string, h http.HandlerFunc) {
	s.routeGated(mux, pattern, class, perm, "", h)
}

func (s *Server) routeGated(mux *http.ServeMux, pattern string, class authClass, perm, gate string, h http.HandlerFunc) {
	s.routeTable = append(s.routeTable, routeRow{pattern: pattern, class: class, perm: perm, gate: gate})
	mux.HandleFunc(pattern, h)
}

// routeScoped registers a machine API route together with the scope it needs. The handler enforces the
// scope itself (v1Need), so a handler called directly is as guarded as one reached through the mux; the
// declaration here is what the table and its tests read.
func (s *Server) routeScoped(mux *http.ServeMux, pattern, scope string, h http.HandlerFunc) {
	s.routeTable = append(s.routeTable, routeRow{pattern: pattern, class: authBearer, scope: scope})
	mux.HandleFunc(pattern, s.rateLimitV1(h))
}

// The annotation is verified against actual refusals in forecast_routes_test.go.
const gateForecastScope = "forecast_scope"

func (s *Server) sessionGated(mux *http.ServeMux, gate, pattern string, h handler) {
	s.routeGated(mux, pattern, authSession, "", gate, s.requireUserJSON(h))
}

// gateFeaturePrefix marks a route that only one built-in feature uses; the rest of the gate string is
// that feature's app key. The feature's per-OU switch is enforced on the route itself (doc 190, D2),
// in addition to its credential guard. Shared routes carry no such gate.
const gateFeaturePrefix = "app:"

// featureGate answers 403 app_closed (503 if the policy cannot be read) when the feature is switched
// off for the caller. It runs after the credential guard, so an unauthenticated or unauthorized caller
// still meets that guard's answer first.
func (s *Server) featureGate(key string, h handler) handler {
	return func(w http.ResponseWriter, r *http.Request, user string) {
		if _, done := s.appOpenFor(w, user, key); done {
			return
		}
		h(w, r, user)
	}
}

func (s *Server) permFeature(mux *http.ServeMux, pattern, perm, key string, h handler) {
	s.routeGated(mux, pattern, authPerm, perm, gateFeaturePrefix+key, s.requirePermJSON(perm, s.featureGate(key, h)))
}

func (s *Server) public(mux *http.ServeMux, pattern string, h http.HandlerFunc) {
	s.route(mux, pattern, authPublic, "", h)
}

// machine registers a route of the machine read surface (doc 183). The handler authenticates its own
// token before it does anything else.
func (s *Server) machine(mux *http.ServeMux, pattern string, h http.HandlerFunc) {
	s.route(mux, pattern, authMachine, "", h)
}

// session is the JSON session class: 401 rather than a redirect, because the caller is the SPA.
func (s *Server) session(mux *http.ServeMux, pattern string, h handler) {
	s.route(mux, pattern, authSession, "", s.requireUserJSON(h))
}

// sessionHTML is the same class for the server-rendered report pages, which send a browser to the
// login form rather than answering a status code it would display.
func (s *Server) sessionHTML(mux *http.ServeMux, pattern string, h handler) {
	s.route(mux, pattern, authSession, "", s.requireUser(h))
}

func (s *Server) admin(mux *http.ServeMux, pattern string, h handler) {
	s.route(mux, pattern, authAdmin, "", s.requireAdminJSON(h))
}

func (s *Server) perm(mux *http.ServeMux, pattern, perm string, h handler) {
	s.route(mux, pattern, authPerm, perm, s.requirePermJSON(perm, h))
}

// sessionOptional is for the routes that are part of signing in or out: they read a session when one
// is there, must answer without one, and therefore cannot be gated.
func (s *Server) sessionOptional(mux *http.ServeMux, pattern string, h http.HandlerFunc) {
	s.route(mux, pattern, authSessionOptional, "", h)
}

func (s *Server) sessionOrBearer(mux *http.ServeMux, pattern string, h http.HandlerFunc) {
	s.route(mux, pattern, authSessionOrBearer, "", h)
}

// accountToken registers the MCP endpoint behind the same per-source request ceiling as the machine API.
// The handler authenticates its own credential before it does anything else.
func (s *Server) accountToken(mux *http.ServeMux, pattern string, h http.HandlerFunc) {
	s.route(mux, pattern, authAccountToken, "", s.rateLimitV1(h))
}

// sessionRoutes is every pattern a cookie session opens, which is the set a whole-portal policy has
// to cover.
func (s *Server) sessionRoutes() []routeRow {
	var out []routeRow
	for _, row := range s.routeTable {
		switch row.class {
		case authSession, authAdmin, authPerm, authSessionOrBearer:
			out = append(out, row)
		}
	}
	return out
}

// wireRoutes registers every route there is, and records the credential each one accepts. It is one
// function so that a test can install the real registration on a mux of its own and then ask the
// table what any given pattern accepts — which is a question no reading of the call sites answers
// reliably, and the question a whole-portal policy is built on.
func (s *Server) wireRoutes(mux *http.ServeMux) {
	s.public(mux, "GET /healthz", s.handleHealthz)
	// The evaluator's own status-only probe (P9). Public because an external monitor is not a portal
	// account; the body is one boolean, never the heartbeat.
	s.public(mux, "GET /healthz/forecast", s.handleHealthzForecast)
	// Session-gated, not public: build identity (version/commit) is only shown in the signed-in
	// app footer, so an anonymous scanner can't fingerprint the build against known CVEs.
	s.session(mux, "GET /api/version", s.handleVersion)
	// The permission registry, for the screens that grant scopes (ADR 0054).
	s.session(mux, "GET /api/scopes", s.apiScopes)
	s.session(mux, "POST /api/me/version-use", s.handleVersionUse)
	// The deployed build's committed release note, for the update dialog. Session-gated like
	// /api/version: nothing in it is secret, but the endpoint is app infrastructure, not a public
	// path to probe.
	s.session(mux, "GET /api/release-notes", s.handleReleaseNotes)
	s.session(mux, "GET /api/release-history", s.handleReleaseHistory)
	s.public(mux, "GET /api/site", s.apiSite) // public: brand title/logo for login + browser chrome
	// The announcement feed is NOT on /api/site, and the wrapper is the reason (ADR 0025): a row can
	// be addressed to one OU, and who is being told what is itself disclosure. Polled, so it answers
	// with a 304 while nothing changes.
	s.session(mux, "GET /api/announcements", s.apiAnnouncements)
	s.public(mux, "GET /api/openapi.json", s.apiOpenAPI) // public: OpenAPI 3.1 spec for the v1 machine API
	s.public(mux, "GET /manifest.webmanifest", s.pwaManifest)
	s.public(mux, "GET /pwa-icon", s.pwaIcon)
	s.public(mux, "GET /favicon.ico", s.faviconICO) // favicon services ask here before reading the shell

	// The machine API is /api/v1/* (apiv1.go) — the pre-v1 routes that used to sit here were
	// retired once Dify's tool schemas spoke only v1. This one is the remainder, and it is not
	// a machine route at all: the omnibox's autocomplete, called from the browser.
	// SSO (ADR 0023). Unauthenticated by necessity — they ARE the login. Each 404s when the
	// addressed provider is missing or disabled, so a portal with SSO off is indistinguishable
	// from one that never had the feature.
	s.public(mux, "GET /api/sso/providers", s.apiSSOProviders)
	// Public-form captcha and self-service registration.
	s.public(mux, "GET /api/captcha", s.apiCaptcha)
	s.public(mux, "GET /api/register/config", s.apiRegisterConfig)
	s.public(mux, "POST /api/register", s.apiRegister)
	s.public(mux, "POST /api/register/verify", s.apiRegisterVerify)
	s.public(mux, "POST /api/login/2fa", s.apiLoginTOTP) // second leg of a password login
	s.session(mux, "POST /api/me/password", s.apiChangePassword)
	s.session(mux, "POST /api/me/2fa/setup", s.apiTOTPSetup)
	s.session(mux, "POST /api/me/2fa/enable", s.apiTOTPEnable)
	s.session(mux, "POST /api/me/2fa/disable", s.apiTOTPDisable)
	s.public(mux, "POST /api/login/passkey/begin", s.apiPasskeyLoginBegin)
	s.public(mux, "POST /api/login/passkey/finish", s.apiPasskeyLoginFinish)
	s.session(mux, "GET /api/me/passkeys", s.apiPasskeyList)
	s.session(mux, "GET /api/me/login-activity", s.apiLoginActivity)
	s.session(mux, "GET /api/me/sessions", s.apiSessions)
	s.session(mux, "DELETE /api/me/sessions/{id}", s.apiSessionDelete)
	s.session(mux, "POST /api/me/sessions/revoke", s.apiSessionsRevoke)
	s.session(mux, "POST /api/me/passkeys/register/begin", s.apiPasskeyRegisterBegin)
	s.session(mux, "POST /api/me/passkeys/register/finish", s.apiPasskeyRegisterFinish)
	s.session(mux, "DELETE /api/me/passkeys/{id}", s.apiPasskeyDelete)
	s.session(mux, "GET /api/account/stepup/policy", s.apiStepUpPolicy)
	s.public(mux, "GET /api/auth/oidc/{slug}/start", s.oidcStart)
	s.public(mux, "GET /api/auth/oidc/{slug}/callback", s.oidcCallback)
	s.public(mux, "GET /api/auth/saml/{slug}/start", s.samlStart)
	s.public(mux, "POST /api/auth/saml/{slug}/acs", s.samlACS)
	s.public(mux, "GET /api/auth/saml/{slug}/metadata", s.samlMetadata)
	s.sessionOrBearer(mux, "GET /api/symbols", s.apiSymbols) // stock list / autocomplete (omnibox)

	// ---- Dify machine API v1: clean contract (JSON errors, portal-derived identity, envelopes) ----
	// v1 registers a machine-API route behind the per-source request ceiling (limits.go). Every
	// route goes through it, including the ones that are cheap to serve: a ceiling with a hole in
	// it is a ceiling an abusive caller uses the hole in. It is off until an admin sets one.
	v1 := func(pattern, scope string, h http.HandlerFunc) { s.routeScoped(mux, pattern, scope, h) }
	v1("POST /api/v1/reports", scopeReportsWrite, s.v1Ingest)
	// Apps only: these three authenticate the app token's own binding (the notification publisher, the
	// extension identity), which is narrower than a scope, and refuse every other credential.
	v1("POST /api/v1/notifications", scopeNotificationsPub, s.v1PublishNotification)
	v1("GET /api/v1/notifications/publisher", scopeNotificationsPub, s.v1NotificationPublisherIdentity)
	v1("POST /api/v1/extensions/{id}/request", scopeExtensionsRead, s.v1ExtensionRequest) // write for a non-GET request, checked in the handler
	v1("GET /api/v1/extensions/{id}/principals", scopeExtensionsWrite, s.v1ExtensionPrincipals)
	v1("GET /api/v1/reports", scopeReportsRead, s.v1QueryReports)
	v1("GET /api/v1/reports/manifest", scopeReportsRead, s.v1Manifest) // more specific than {id}, matched first
	v1("GET /api/v1/reports/{id}", scopeReportsRead, s.v1GetReport)
	v1("DELETE /api/v1/reports/{id}", scopeReportsWrite, s.v1DeleteReport)
	v1("GET /api/v1/runs", scopeReportsRead, s.v1Runs) // ?mine=1 lists the account's own runs and needs runs:read
	v1("GET /api/v1/symbols", scopeReportsRead, s.v1Symbols)
	v1("GET /api/v1/tracking", scopeTrackingRead, s.v1Tracking)
	v1("PATCH /api/v1/tracking/{id}", scopeTrackingWrite, s.v1TrackingUpdate)
	v1("GET /api/v1/now", scopeReportsRead, s.v1Now) // authoritative clock: UTC instant + panel-tz civil date
	v1("GET /api/v1/reports/{id}/predictions", scopePredictionsRead, s.v1ReportPredictions)
	v1("GET /api/v1/predictions", scopePredictionsRead, s.v1QueryPredictions)
	// Runs and scheduled tasks (ADR 0054): the same service functions the MCP tools call.
	v1("GET /api/v1/run-targets", scopeRunsRead, s.v1RunTargets)
	v1("POST /api/v1/runs", scopeRunsWrite, s.v1StartRun)
	v1("GET /api/v1/runs/{id}", scopeRunsRead, s.v1GetRun)
	v1("POST /api/v1/runs/{id}/cancel", scopeRunsWrite, s.v1CancelRun)
	v1("GET /api/v1/schedules", scopeSchedulesRead, s.v1ListSchedules)
	v1("POST /api/v1/schedules", scopeSchedulesWrite, s.v1CreateSchedule)
	v1("GET /api/v1/schedules/{id}", scopeSchedulesRead, s.v1GetSchedule)
	v1("PATCH /api/v1/schedules/{id}", scopeSchedulesWrite, s.v1UpdateSchedule)
	v1("DELETE /api/v1/schedules/{id}", scopeSchedulesWrite, s.v1DeleteSchedule)
	v1("POST /api/v1/schedules/{id}/run", scopeSchedulesWrite, s.v1RunSchedule)

	// ---- Browser (React SPA) API: signed-cookie session auth ----
	// A session route like the rest, registered without the shared wrapper because it resolves the
	// session itself: it answers 401 without one (verified in routes_test.go), so the class — not the
	// wrapper — is what says a policy has to account for it.
	s.route(mux, "GET /api/me", authSession, "", s.apiMe)
	s.public(mux, "POST /api/login", s.apiLogin)
	s.sessionOptional(mux, "POST /api/logout", s.apiLogout)
	// Public password reset (no session).
	s.public(mux, "GET /api/password/config", s.apiPasswordRecoveryConfig)
	s.public(mux, "POST /api/password/forgot", s.apiForgotPassword)
	s.public(mux, "POST /api/password/reset", s.apiResetPassword)
	s.session(mux, "GET /api/home", s.apiHome)
	s.session(mux, "GET /api/home/views", s.apiHomeViews)
	s.session(mux, "GET /api/stock/{symbol}", s.apiStock)
	// The ledger, for the SPA. The browser needs its own route rather than reusing the v1 one: /api/v1
	// is classed authBearer, so it sits outside sessionRoutes() and the session policy's wrapper does
	// not cover its handlers (the forced-enrolment wall is applied inside the v1 reads by v1CanRead
	// instead). Same handler body, same scope rules.
	s.session(mux, "GET /api/report/{id}/predictions", s.apiReportPredictions)
	// The reading page asks for the symbol's other sets. Session-scoped, because the SPA must not
	// use /api/v1 and the viewer scope is what a browser read is gated by.
	s.session(mux, "GET /api/predictions", s.apiQueryPredictions)
	s.sessionGated(mux, gateForecastScope, "GET /api/forecast/groups", s.apiReaderForecastGroups)
	s.sessionGated(mux, gateForecastScope, "GET /api/forecast/groups/members", s.apiReaderForecastGroupMembers)
	s.session(mux, "GET /api/quote/{symbol}", s.apiQuote) // one symbol: live quote + its series; cached and single-flighted (quote_cache.go)
	s.session(mux, "GET /api/quote-history/{symbol}", s.apiQuoteHistory)
	// Many symbols at once, for the home feed's cards: ONE upstream call for a page of codes, the
	// same cache as the line above, and per-symbol results so one bad code cannot blank the page.
	// Behind a session for the same reason /api/quote is — it makes this server fetch on the
	// caller's behalf — and behind the home_quotes switch, because it is the one quote request a
	// reader makes without asking for a quote.
	s.session(mux, "GET /api/quotes", s.apiQuotes)
	// Personal stock favorites (ADR 0033). Ownership comes only from the signed session; the path
	// carries the canonical market identity and never a username.
	s.session(mux, "GET /api/favorites", s.apiFavorites)
	// Personal preferences that follow the account (ADR 0053).
	s.session(mux, "GET /api/me/preferences", s.apiMyPreferences)
	s.session(mux, "PATCH /api/me/preferences", s.apiMyPreferencesUpdate)
	s.session(mux, "PUT /api/favorites/order", s.apiFavoriteReorder)
	s.session(mux, "PUT /api/favorites/{market}/{symbol}", s.apiFavoriteAdd)
	s.session(mux, "DELETE /api/favorites/{market}/{symbol}", s.apiFavoriteDelete)
	s.session(mux, "GET /api/run/{key}", s.apiRun)
	// The review queue (tracking items). Session-scoped, unlike /api/v1/tracking, which runs on an
	// ingest token that already has access to everything.
	s.session(mux, "GET /api/tracking", s.apiTracking)
	s.session(mux, "PATCH /api/tracking/{id}", s.apiTrackingUpdate)
	// Compare any two reports the caller may read (both ids are scoped).
	s.session(mux, "GET /api/reports/diff", s.apiReportDiff)
	s.session(mux, "GET /api/reports/comparable", s.apiComparableReports)
	// Hand-written reports (ADR 0026). PermEditReport, not PermManage: writing the commentary and
	// administering the portal are different jobs, and 编辑员 holds only the first. Every write is
	// additionally constrained to the manual version inside the store, so none of these can reach a
	// report that records what a workflow said.
	s.perm(mux, "GET /api/reports/editor", PermEditReport, s.apiReportEditor)
	s.perm(mux, "POST /api/reports", PermEditReport, s.apiReportCreate)
	s.perm(mux, "PUT /api/reports/{id}", PermEditReport, s.apiReportSave)
	s.perm(mux, "DELETE /api/reports/{id}", PermEditReport, s.apiReportDelete)
	// Recipient picker (read-only): browse the OU tree lazily and search server-side.
	s.perm(mux, "GET /api/directory/ous", PermEditReport, s.apiDirectoryOUs)
	s.perm(mux, "GET /api/directory/members", PermEditReport, s.apiDirectoryMembers)
	s.perm(mux, "GET /api/directory/search", PermEditReport, s.apiDirectorySearch)
	s.perm(mux, "POST /api/directory/resolve", PermEditReport, s.apiDirectoryResolve)
	s.perm(mux, "POST /api/directory/reach", PermEditReport, s.apiDirectoryReach)
	// The edit history. Same permission and same parent-report authorization as the editor: a
	// revision carries no viewer rows of its own, so the report's read scope is the only scope there
	// is. Restore is a save, not a fourth write path — see report_revision_api.go.
	s.perm(mux, "GET /api/reports/{id}/revisions", PermEditReport, s.apiReportRevisions)
	s.perm(mux, "GET /api/reports/{id}/revisions/{rev}", PermEditReport, s.apiReportRevision)
	s.perm(mux, "POST /api/reports/{id}/revisions/{rev}/restore", PermEditReport, s.apiReportRevisionRestore)
	s.session(mux, "POST /api/mermaid-cache", s.apiMermaidCache)

	// ---- Admin API: session + admin ----
	s.admin(mux, "GET /api/admin/links", s.apiAdminLinks)
	s.admin(mux, "POST /api/admin/links", s.apiLinkAdd)
	s.admin(mux, "PUT /api/admin/links/{id}", s.apiLinkEdit)
	s.admin(mux, "DELETE /api/admin/links/{id}", s.apiLinkDelete)
	s.admin(mux, "POST /api/admin/links/layout", s.apiLinkLayout)
	// Site announcements (ADR 0025). PATCH is the list's two inline switches and only those: a
	// whole-row PUT to flip one would also write back a stale audience.
	s.admin(mux, "GET /api/admin/announcements", s.apiAdminAnnouncements)
	// "Preview as": an admin does not receive a targeted announcement either, so without this,
	// addressed-correctly and addressed-to-nobody look identical from the console.
	s.admin(mux, "GET /api/admin/announcements/preview", s.apiAnnouncementPreview)
	s.admin(mux, "POST /api/admin/announcements", s.apiAnnouncementAdd)
	s.admin(mux, "POST /api/admin/announcements/reorder", s.apiAnnouncementReorder)
	s.admin(mux, "PUT /api/admin/announcements/{id}", s.apiAnnouncementSave)
	s.admin(mux, "PATCH /api/admin/announcements/{id}", s.apiAnnouncementToggle)
	s.admin(mux, "DELETE /api/admin/announcements/{id}", s.apiAnnouncementDelete)
	s.admin(mux, "POST /api/admin/link-groups", s.apiLinkGroupAdd)
	s.admin(mux, "PUT /api/admin/link-groups/{id}", s.apiLinkGroupEdit)
	s.admin(mux, "DELETE /api/admin/link-groups/{id}", s.apiLinkGroupDelete)
	// Report versions (ADR 0024): the registry, who may read each version, and the reader-side
	// switcher over the forms of one report.
	s.admin(mux, "GET /api/admin/security", s.apiAdminSecurity)
	s.admin(mux, "POST /api/admin/security", s.apiAdminSecuritySave)
	s.admin(mux, "GET /api/admin/versions", s.apiAdminVersions)
	s.admin(mux, "POST /api/admin/versions", s.apiAdminVersionSave)
	s.admin(mux, "DELETE /api/admin/versions/{name}", s.apiAdminVersionDelete)
	s.session(mux, "GET /api/report/{id}/versions", s.apiReportVersions)
	s.admin(mux, "GET /api/admin/types", s.apiAdminTypes)
	s.admin(mux, "POST /api/admin/types/save", s.apiTypesSave)
	s.admin(mux, "POST /api/admin/types/add", s.apiTypesAdd)
	s.admin(mux, "POST /api/admin/types/reorder", s.apiTypesReorder)
	s.admin(mux, "POST /api/admin/types/recompute", s.apiTypesRecompute)
	s.admin(mux, "POST /api/admin/types/restore-defaults", s.apiTypesRestoreDefaults)
	s.admin(mux, "DELETE /api/admin/types/{name}", s.apiTypesDelete)
	s.admin(mux, "POST /api/admin/kind-colors", s.apiKindColorSave)
	// Report fields and home cards (ADR 0052).
	s.admin(mux, "GET /api/admin/report-fields", s.apiReportFields)
	s.admin(mux, "POST /api/admin/report-fields", s.apiReportFieldsSave)
	s.admin(mux, "POST /api/admin/report-fields/dry-run", s.apiReportFieldsDryRun)
	s.admin(mux, "POST /api/admin/report-fields/{key}/reextract", s.apiReportFieldsReextract)
	s.admin(mux, "GET /api/admin/card-fields", s.apiCardFields)
	s.admin(mux, "PUT /api/admin/home-views", s.apiHomeViewsSave)
	s.admin(mux, "POST /api/admin/card-fields", s.apiCardFieldsSave)
	s.admin(mux, "GET /api/admin/card-fields/sample", s.apiCardFieldsSample)
	s.admin(mux, "GET /api/admin/dashboard/layout", s.apiDashboardLayout)
	s.admin(mux, "PUT /api/admin/dashboard/layout", s.apiDashboardLayoutSave)
	s.admin(mux, "GET /api/admin/reports/overview", s.apiReportOverview)
	s.admin(mux, "GET /api/admin/statistics", s.apiStatistics)
	s.admin(mux, "GET /api/admin/users", s.apiAdminUsers)
	s.admin(mux, "POST /api/admin/users", s.apiUserAdd)
	s.admin(mux, "POST /api/admin/users/bulk", s.apiUsersBulk)
	s.admin(mux, "POST /api/admin/users/access-preview", s.apiUserAccessPreview)
	s.admin(mux, "PUT /api/admin/users/{name}", s.apiUserSave)
	s.admin(mux, "DELETE /api/admin/users/{name}", s.apiUserDelete)
	// Seeing and revoking the identity-provider binding on an account (ADR 0023). The store could do
	// both from the day SSO shipped; nothing could reach either until now.
	s.admin(mux, "GET /api/admin/users/{name}/identity", s.apiAdminUserIdentity)
	s.admin(mux, "DELETE /api/admin/users/{name}/identity", s.apiAdminUserUnlink)
	s.admin(mux, "GET /api/admin/users/{name}/sessions", s.apiAdminUserSessions)
	s.admin(mux, "DELETE /api/admin/users/{name}/sessions/{id}", s.apiAdminUserSessionDelete)
	s.admin(mux, "POST /api/admin/users/{name}/sessions/revoke", s.apiAdminUserSessionsRevoke)
	s.admin(mux, "GET /api/admin/users/{name}/login-activity", s.apiAdminUserLoginActivity)
	s.admin(mux, "GET /api/admin/users/{name}/factors", s.apiAdminUserFactors)
	s.admin(mux, "DELETE /api/admin/users/{name}/passkeys/{id}", s.apiAdminUserPasskeyDelete)
	s.admin(mux, "DELETE /api/admin/users/{name}/totp", s.apiAdminUserTOTPReset)
	s.admin(mux, "POST /api/admin/users/{name}/factors/reset", s.apiAdminUserFactorsReset)
	// Organizational user groups (labels; permissions still come from the role).
	s.admin(mux, "GET /api/admin/groups", s.apiAdminGroups)
	s.admin(mux, "GET /api/admin/groups/topology", s.apiOUTopology)
	s.admin(mux, "POST /api/admin/groups", s.apiGroupAdd)
	s.admin(mux, "PUT /api/admin/groups/{id}", s.apiGroupSave)
	s.admin(mux, "PATCH /api/admin/groups/{id}", s.apiGroupPatch)
	s.admin(mux, "POST /api/admin/groups/{id}/preview", s.apiGroupPolicyPreview)
	// Asked before the delete is offered: deleting an OU can leave an announcement addressed to
	// nobody, and DELETE refuses until the caller says what should happen to those (ADR 0025).
	s.admin(mux, "GET /api/admin/groups/{id}/announcements", s.apiGroupAnnouncements)
	s.admin(mux, "DELETE /api/admin/groups/{id}", s.apiGroupDelete)
	// Per-OU run allow-list matrix (ADR 0022 R3): which workflows an OU may run, on which surfaces.
	// SSO administration (ADR 0023). Admin-only; a secret is never returned by any of these.
	s.admin(mux, "GET /api/admin/sso/providers", s.apiAdminSSOProviders)
	s.admin(mux, "POST /api/admin/sso/providers", s.apiAdminSSOSave)
	s.admin(mux, "DELETE /api/admin/sso/providers/{id}", s.apiAdminSSODelete)
	s.admin(mux, "POST /api/admin/sso/providers/{slug}/metadata", s.apiAdminSSOFetchMetadata)
	s.admin(mux, "GET /api/admin/sso/providers/{slug}/last-seen", s.apiAdminSSOLastSeen)
	s.admin(mux, "POST /api/admin/sso/allow-private", s.apiAdminSSOAllowPrivate)
	s.admin(mux, "GET /api/admin/sso/rules", s.apiAdminSSORules)
	s.admin(mux, "PUT /api/admin/sso/rules", s.apiAdminSSORulesSave)
	s.admin(mux, "GET /api/admin/groups/{id}/targets", s.apiGroupTargets)
	s.admin(mux, "PUT /api/admin/groups/{id}/targets", s.apiGroupTargetsSave)
	s.admin(mux, "GET /api/admin/settings", s.apiAdminSettings)
	s.admin(mux, "GET /api/admin/forecast", s.apiForecastSettings)
	s.admin(mux, "GET /api/admin/forecast/access", s.apiForecastAccess)
	s.admin(mux, "POST /api/admin/forecast", s.apiForecastSettingsSave)
	// One pass now, in the current mode (P9). Admin, like the switch it stands in for.
	s.admin(mux, "POST /api/admin/forecast/evaluate", s.apiForecastEvaluate)
	// The alert test (P41): the one action that proves a channel works.
	s.admin(mux, "POST /api/admin/forecast/alert-test", s.apiForecastAlertTest)
	// The verification page's aggregate. PermManage, not admin: the ledger's statistics are a
	// management view, and a bridge query token must never reach them (ADR 0029 §7).
	s.perm(mux, "GET /api/admin/forecast/groups", PermManage, s.apiForecastGroups)
	s.perm(mux, "GET /api/admin/forecast/groups/members", PermManage, s.apiForecastGroupMembers)
	// The audit log. requirePermJSON, not requireAdminJSON: see apiAdminAudit.
	s.perm(mux, "GET /api/admin/audit", PermManage, s.apiAdminAudit)
	s.admin(mux, "POST /api/admin/settings", s.apiSettingsSave)
	s.admin(mux, "GET /api/admin/email", s.apiEmailGet)
	s.admin(mux, "POST /api/admin/email", s.apiEmailSave)
	s.admin(mux, "POST /api/admin/email/test", s.apiEmailTest)
	s.admin(mux, "POST /api/admin/site-asset", s.apiSiteAssetUpload)
	s.admin(mux, "GET /api/admin/tokens", s.apiAdminTokens)
	s.admin(mux, "POST /api/admin/tokens", s.apiTokenAdd)
	s.admin(mux, "PATCH /api/admin/tokens/{id}", s.apiTokenEdit)
	s.admin(mux, "POST /api/admin/tokens/{id}/rotate", s.apiTokenRotate)
	s.admin(mux, "DELETE /api/admin/tokens/{id}", s.apiTokenDelete)

	// ---- Batch-run feature (see docs/adr/0001-batch-run-engine.md) ----
	// Executor manifests + targets + config are admin-only (PermManage); running jobs is PermRunBatch.
	s.admin(mux, "GET /api/admin/batch/plugins", s.apiBatchPlugins)
	s.admin(mux, "POST /api/admin/batch/plugins/import", s.apiBatchPluginImport)
	s.admin(mux, "DELETE /api/admin/batch/plugins/{slug}", s.apiBatchPluginDelete)
	s.admin(mux, "GET /api/admin/batch/config", s.apiBatchConfigGet)
	s.admin(mux, "GET /api/admin/batch/defaults/{id}", s.apiRunDefaultsOU)
	s.admin(mux, "PUT /api/admin/batch/defaults/{id}", s.apiRunDefaultsOU)
	s.admin(mux, "POST /api/admin/batch/config", s.apiBatchConfigSave)
	s.perm(mux, "GET /api/admin/batch/targets", PermRunBatch, s.apiBatchTargets)
	s.admin(mux, "POST /api/admin/batch/targets", s.apiBatchTargetAdd)
	s.admin(mux, "POST /api/admin/batch/targets/reorder", s.apiBatchTargetReorder)
	s.admin(mux, "PUT /api/admin/batch/targets/{id}/surfaces", s.apiBatchTargetSurfaces)
	// Uploading a file for a run is part of SUBMITTING one, not of configuring a target, so it
	// carries PermRunBatch like POST .../jobs — admin-only here would leave operators unable to
	// run any workflow that takes a file.
	s.perm(mux, "POST /api/admin/batch/targets/{id}/upload", PermRunBatch, s.apiBatchDifyFileUpload)
	// Dify-native config (docs/adr/0006-dify-native.md): probe a workflow by key, then save it.
	s.admin(mux, "POST /api/admin/batch/dify/probe", s.apiBatchDifyProbe)
	s.admin(mux, "POST /api/admin/batch/dify/refresh", s.apiBatchDifyRefresh)
	s.admin(mux, "POST /api/admin/batch/dify/refresh/apply", s.apiBatchDifyRefreshApply)
	s.admin(mux, "POST /api/admin/batch/dify/targets", s.apiBatchDifyTargetAdd)
	s.admin(mux, "GET /api/admin/batch/dify/targets/{id}", s.apiBatchDifyTargetGet)
	s.admin(mux, "PUT /api/admin/batch/dify/targets/{id}", s.apiBatchDifyTargetUpdate)
	s.admin(mux, "DELETE /api/admin/batch/targets/{id}", s.apiBatchTargetDelete)
	s.perm(mux, "GET /api/admin/batch/tickets", PermRunBatch, s.apiBatchTickets)
	s.perm(mux, "GET /api/admin/batch/run-quota", PermRunBatch, s.apiRunQuota) // daily run quota (ADR 0022 R2)
	s.perm(mux, "GET /api/admin/batch/queue", PermRunBatch, s.apiBatchQueue)
	s.perm(mux, "GET /api/admin/batch/jobs", PermRunBatch, s.apiBatchJobs)
	s.perm(mux, "POST /api/admin/batch/jobs", PermRunBatch, s.apiBatchJobCreate)
	s.perm(mux, "GET /api/admin/batch/jobs/{id}", PermRunBatch, s.apiBatchJobDetail)
	// Queue mutations are admin-only, except cancel — a non-admin may cancel their own
	// run (ownership is checked inside apiBatchJobCancel).
	s.admin(mux, "POST /api/admin/batch/jobs/clear-finished", s.apiBatchClearFinished)
	s.admin(mux, "DELETE /api/admin/batch/jobs/{id}", s.apiBatchJobDelete)
	s.perm(mux, "POST /api/admin/batch/jobs/{id}/cancel", PermRunBatch, s.apiBatchJobCancel)
	s.perm(mux, "POST /api/admin/batch/jobs/{id}/items/cancel", PermRunBatch, s.apiBatchItemsCancel)
	s.admin(mux, "POST /api/admin/batch/items/{id}/reconcile", s.apiBatchItemReconcile)
	s.admin(mux, "POST /api/admin/batch/jobs/{id}/retry", s.apiBatchJobRetry)
	s.admin(mux, "POST /api/admin/batch/jobs/{id}/priority", s.apiBatchJobReprioritize)
	s.admin(mux, "POST /api/admin/batch/jobs/{id}/schedule", s.apiBatchJobSchedule)
	// Preset low-peak scheduling windows (ADR 0014): the run form reads the list (PermRunBatch);
	// admins manage them.
	s.perm(mux, "GET /api/admin/batch/presets", PermRunBatch, s.apiRunPresets)
	s.admin(mux, "POST /api/admin/batch/presets", s.apiRunPresetCreate)
	s.admin(mux, "POST /api/admin/batch/presets/reorder", s.apiRunPresetReorder)
	s.admin(mux, "PUT /api/admin/batch/presets/{id}", s.apiRunPresetUpdate)
	s.admin(mux, "DELETE /api/admin/batch/presets/{id}", s.apiRunPresetDelete)

	// ---- Recurring tasks (scheduled tasks; docs/adr/0018-recurring-tasks.md) ----
	// PermRunBatch (operators schedule their own recurring runs, not admin-only); every handler
	// checks ownership in-line (a non-admin sees/edits only their own tasks, an admin all).
	s.permFeature(mux, "GET /api/admin/batch/recurring", PermRunBatch, appKeyRecurring, s.apiRecurringList)
	s.permFeature(mux, "POST /api/admin/batch/recurring", PermRunBatch, appKeyRecurring, s.apiRecurringCreate)
	s.permFeature(mux, "GET /api/admin/batch/recurring/{id}", PermRunBatch, appKeyRecurring, s.apiRecurringDetail)
	s.permFeature(mux, "PUT /api/admin/batch/recurring/{id}", PermRunBatch, appKeyRecurring, s.apiRecurringUpdate)
	s.permFeature(mux, "POST /api/admin/batch/recurring/{id}/enable", PermRunBatch, appKeyRecurring, s.apiRecurringEnable)
	s.permFeature(mux, "POST /api/admin/batch/recurring/{id}/run", PermRunBatch, appKeyRecurring, s.apiRecurringRunNow)
	s.permFeature(mux, "DELETE /api/admin/batch/recurring/{id}", PermRunBatch, appKeyRecurring, s.apiRecurringDelete)

	// ---- Storage cleanup console (docs/adr/0017-storage-cleanup.md): admin-only (PermManage) ----
	s.admin(mux, "GET /api/admin/cleanup/config", s.apiCleanupConfigGet)
	s.admin(mux, "GET /api/admin/login-activity/retention", s.apiLoginHistoryRetentionGet)
	s.admin(mux, "PUT /api/admin/login-activity/retention", s.apiLoginHistoryRetention)
	s.admin(mux, "POST /api/admin/cleanup/config", s.apiCleanupConfigSave)
	// The application platform's retention policy (docs/app-platform/172-retention-plan.md), shown beside the cleanup config.
	s.admin(mux, "GET /api/admin/app-platform/retention", s.apiPlatformRetentionGet)
	s.admin(mux, "PUT /api/admin/app-platform/retention", s.apiPlatformRetentionSave)
	s.admin(mux, "GET /api/admin/cleanup/usage", s.apiCleanupUsage)
	s.admin(mux, "POST /api/admin/cleanup/preview", s.apiCleanupPreview)
	s.admin(mux, "POST /api/admin/cleanup/run", s.apiCleanupRunNow)
	// The IP database: where it lives, what is loaded, and a button to fetch a new one.
	s.admin(mux, "GET /api/admin/geoip", s.apiGeoStatus)
	s.admin(mux, "POST /api/admin/geoip", s.apiGeoSave)
	s.admin(mux, "POST /api/admin/geoip/update", s.apiGeoUpdate)
	s.admin(mux, "GET /api/admin/cleanup/history", s.apiCleanupHistory)
	// ---- Market data sources (ADR 0028): per-source health, the failover order and the two TTLs.
	// The vendor URLs are deliberately NOT editable — a source is a parser, not a host
	// (quote_admin_api.go).
	s.admin(mux, "GET /api/admin/quote", s.apiAdminQuotes)
	s.admin(mux, "POST /api/admin/quote", s.apiAdminQuotesSave)
	s.admin(mux, "POST /api/admin/quote/cache/clear", s.apiAdminQuotesCacheClear)

	// ---- Interactive chat / assistant (docs/adr/0012-interactive-chat.md) ----
	// Cookie session, gated by PermRunBatch (a chat turn runs a Dify app). Conversations
	// are personal — each handler is scoped to the caller's own rows.
	s.perm(mux, "GET /api/chat/config", PermRunBatch, s.apiChatConfig)
	s.perm(mux, "GET /api/chat/targets", PermRunBatch, s.apiChatTargets)
	s.perm(mux, "GET /api/chat/targets/{id}/intro", PermRunBatch, s.apiChatTargetIntro)
	s.perm(mux, "GET /api/chat/conversations", PermRunBatch, s.apiChatConversations)
	s.perm(mux, "POST /api/chat/conversations", PermRunBatch, s.apiChatConversationCreate)
	s.perm(mux, "DELETE /api/chat/conversations/{id}", PermRunBatch, s.apiChatConversationDelete)
	s.perm(mux, "POST /api/chat/conversations/{id}/rename", PermRunBatch, s.apiChatConversationRename)
	s.perm(mux, "POST /api/chat/conversations/{id}/star", PermRunBatch, s.apiChatConversationStar)
	s.perm(mux, "GET /api/chat/conversations/{id}/messages", PermRunBatch, s.apiChatHistory)
	s.perm(mux, "POST /api/chat/conversations/{id}/messages", PermRunBatch, s.apiChatSend)
	s.perm(mux, "POST /api/chat/conversations/{id}/messages/stream", PermRunBatch, s.apiChatSendStream)
	s.perm(mux, "GET /api/chat/conversations/{id}/outcome", PermRunBatch, s.apiChatOutcome)
	s.perm(mux, "POST /api/chat/conversations/{id}/stop", PermRunBatch, s.apiChatStop) // owner stops their in-flight turn
	// Assistant admin: the concurrency ceiling, the live "who is chatting now" view, and read-only
	// oversight of any user's conversations + messages (ADR 0012).
	s.admin(mux, "GET /api/admin/chat/conversations", s.apiAdminChatConversations)
	s.admin(mux, "GET /api/admin/chat/conversations/{id}/messages", s.apiAdminChatHistory)
	s.admin(mux, "GET /api/admin/chat/live", s.apiAdminChatLive)
	s.admin(mux, "POST /api/admin/chat/stop/{id}", s.apiAdminChatStop) // admin stops any in-flight turn
	s.admin(mux, "POST /api/admin/chat/config", s.apiAdminChatConfigSave)

	// ---- Downloadable iframe apps (see docs/adr/0003-downloadable-apps.md) ----
	// List/open is any-user; install/uninstall is admin; assets are served publicly.
	s.session(mux, "GET /api/apps", s.apiApps)
	s.session(mux, "POST /api/apps/{id}/token", s.apiAppToken)
	s.admin(mux, "POST /api/admin/apps/install", s.apiAppInstall)
	s.admin(mux, "GET /api/admin/apps/market", s.apiAppMarket)
	s.admin(mux, "POST /api/admin/apps/market/install", s.apiAppMarketInstall)
	s.admin(mux, "POST /api/admin/apps/market/index", s.apiAppMarketIndexSave)
	s.admin(mux, "DELETE /api/admin/apps/{id}", s.apiAppDelete)
	s.admin(mux, "GET /api/admin/apps/layout", s.apiAdminAppsLayout)
	s.admin(mux, "PUT /api/admin/apps/order", s.apiAdminAppsOrder)
	s.admin(mux, "PUT /api/admin/apps/{key}/access/{ou}", s.apiAdminAppAccess)
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		s.admin(mux, method+" /api/admin/apps/{id}/backend", s.apiExtensionBackend)
	}
	s.public(mux, "GET /app-assets/{id}/{path...}", s.appAssets)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/plans", s.apiPlatformInstallPlan)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/operations", s.apiPlatformInstallCommit)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/operations/{id}", s.apiPlatformOperationProgress)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/operations", s.apiPlatformOperationList)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/releases", s.apiPlatformStagedReleases)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/subjects", s.apiPlatformSubjects)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/storage-status", s.apiPlatformImageStorageStatus)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/installations/{installation}/settings", s.apiPlatformInstallationSettings)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/principals-read", s.apiPlatformPrincipalsGrant)
	// Delegated administrators of an app's own admin page (doc 191). Only Portal administrators reach these.
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/installations/{installation}/app-admins", s.apiPlatformAppAdminList)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/app-admins", s.apiPlatformAppAdminGrant)
	s.platformAdminRoute(mux, "DELETE /api/admin/app-platform/installations/{installation}/app-admins/{username}", s.apiPlatformAppAdminRevoke)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/installations/{installation}/public-projection", s.apiPlatformPublicPreview)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/public-projection", s.apiPlatformPublicGrant)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/installations/{installation}/machine-read", s.apiPlatformMachinePreview)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/machine-read", s.apiPlatformMachineGrant)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/installations/{installation}/machine-tokens", s.apiPlatformMachineTokens)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/machine-tokens", s.apiPlatformMachineTokenCreate)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/machine-tokens/{handle}/revoke", s.apiPlatformMachineTokenRevoke)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/machine-tokens/{handle}/rotate", s.apiPlatformMachineTokenRotate)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/installations/{installation}/ingress", s.apiPlatformIngressPreview)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/ingress", s.apiPlatformIngressGrant)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/capability-policy/plan", s.apiPlatformCapabilityPolicyPlan)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/capability-policy-reviews/{id}", s.apiPlatformCapabilityPolicyConsume)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/installations/{installation}/network-proxy", s.apiPlatformProxyView)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/network-proxy/plan", s.apiPlatformProxyPlan)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/network-proxy-reviews/{id}", s.apiPlatformProxyConsume)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/installations/{installation}/postgres-policy", s.apiPlatformPostgresPolicyPreview)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/postgres-policy/plan", s.apiPlatformPostgresPolicyPlan)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/postgres-policy/consume", s.apiPlatformPostgresPolicyConsume)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/market/catalogue", s.apiPlatformMarketCatalogue)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/market/stage", s.apiPlatformMarketStage)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/market/stage", s.apiPlatformMarketStageStatus)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/market/offline", s.apiPlatformMarketOffline)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/market/sources", s.apiPlatformMarketSources)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/market/sources", s.apiPlatformMarketSourcesChange)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/publishers", s.apiPlatformPublishers)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/publishers", s.apiPlatformPublisherChange)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/credentials", s.apiPlatformCredentialList)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/credentials", s.apiPlatformCredentialCreate)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/credentials/{id}/preview", s.apiPlatformCredentialPreview)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/credentials/{id}/commit", s.apiPlatformCredentialCommit)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/installations/{installation}/secret-bindings", s.apiPlatformSecretBindingList)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/installations/{installation}/secret-bindings/plan", s.apiPlatformSecretBindingPlan)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/apps/{app}/secret-bindings", s.apiPlatformAppSecretBindingList)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/tasks", s.apiPlatformTaskList)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/tasks/{id}", s.apiPlatformTaskDetail)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/tasks/{id}/cancel", s.apiPlatformTaskCancel)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/tasks/{id}/review", s.apiPlatformTaskReview)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/event-subscriptions", s.apiPlatformEventSubscriptionList)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/event-subscriptions", s.apiPlatformEventSubscriptionCreate)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/event-subscriptions/{id}/state", s.apiPlatformEventSubscriptionState)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/event-subscriptions/{id}/rebind", s.apiPlatformEventSubscriptionRebind)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/apps/{app}/secret-bindings/plan", s.apiPlatformAppSecretBindingPlan)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/secret-binding-reviews/{id}", s.apiPlatformSecretBindingCommit)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/secret-bindings/{id}/revoke", s.apiPlatformSecretBindingRevoke)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/control/initialize", s.apiPlatformControlInitialize)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/control/end-recovery", s.apiPlatformEndRecovery)
	s.platformAdminRoute(mux, "GET /api/admin/app-platform/runtime", s.apiPlatformRuntimeStatus)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/control/runtime", s.apiPlatformRuntimeControl)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/control/replacement-runtime", s.apiPlatformReplacementRuntime)
	s.platformAdminRoute(mux, "POST /api/admin/app-platform/control/abandon-runtime", s.apiPlatformAbandonRuntime)
	// V2 documents remain session-only and inherit the enrolment wall. Response
	// policy wraps that wall too, so authentication failures cannot be cached.
	s.platformIconRoute(mux)
	s.route(mux, "GET /api/app-platform/apps", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformDocuments, platformHTTPBusy, s.requireUserJSON(s.apiPlatformApps))))
	s.route(mux, "GET /api/app-platform/installations/{installation}/status", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformDocuments, platformHTTPBusy, s.requireUserJSON(s.apiPlatformInstallationStatus))))
	s.route(mux, "GET /api/app-platform/installations/{installation}/launch", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformDocuments, platformHTTPBusy, s.requireUserJSON(s.apiPlatformLaunch))))
	s.route(mux, "POST /api/app-platform/installations/{installation}/backend", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformBackendRequests, platformJSONBusy, s.requireUserJSON(s.apiPlatformBackend))))
	// The app's own admin page (doc 191): the same chains, admitted by the app-admin check instead of the audience.
	s.route(mux, "GET /api/app-platform/installations/{installation}/admin/launch", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformDocuments, platformHTTPBusy, s.requireUserJSON(s.apiPlatformAdminLaunch))))
	s.route(mux, "POST /api/app-platform/installations/{installation}/admin/backend", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformBackendRequests, platformJSONBusy, s.requireUserJSON(s.apiPlatformAdminBackend))))
	s.route(mux, "POST /api/app-platform/installations/{installation}/network", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformNetworkRequests, platformJSONBusy, s.requireUserJSON(s.apiPlatformNetwork))))
	s.route(mux, "POST /api/app-platform/installations/{installation}/network/stream", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformNetworkStreams, platformJSONBusy, s.requireUserJSON(s.apiPlatformNetworkStream))))
	s.route(mux, "POST /api/app-platform/installations/{installation}/principals/search", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformDocuments, platformJSONBusy, s.requireUserJSON(s.apiPlatformPrincipalSearch))))
	s.route(mux, "POST /api/app-platform/installations/{installation}/principals/resolve", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformDocuments, platformJSONBusy, s.requireUserJSON(s.apiPlatformPrincipalResolve))))
	s.route(mux, "POST /api/app-platform/installations/{installation}/notifications", authSession, "", platformDocumentHeaders(s.requireUserJSON(s.apiPlatformNotificationPublish)))
	s.public(mux, "POST /api/app-platform/installations/{installation}/notifications/background", platformDocumentHeaders(s.rateLimitV1(s.apiPlatformServiceNotificationPublish)))
	s.public(mux, "POST /api/app-platform/installations/{installation}/tasks/background", platformDocumentHeaders(s.rateLimitV1(s.apiPlatformServiceTaskSchedule)))
	s.route(mux, "POST /api/app-platform/installations/{installation}/reports", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformDocuments, platformHTTPBusy, s.requireUserJSON(s.apiPlatformReports))))
	s.route(mux, "POST /api/app-platform/installations/{installation}/objects", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformDocuments, platformHTTPBusy, s.requireUserJSON(s.apiPlatformObjects))))
	s.route(mux, "GET /app-documents/{installation}/{generation}/{policy}/{release}/{frontend}/{entry...}", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformDocuments, platformHTTPBusy, s.requireUserJSON(s.platformAppDocument))))
	s.route(mux, "GET /app-documents/{installation}/admin/{generation}/{policy}/{release}/{frontend}/{entry...}", authSession, "", platformDocumentHeaders(s.platformBudgetPrecheck(&s.platformDocuments, platformHTTPBusy, s.requireUserJSON(s.platformAppAdminDocument))))
	s.public(mux, "GET /site-assets/{name}", s.siteAsset)
	// The anonymous reviewed public projection (doc 179). GET only; no cookie, session or POST.
	s.public(mux, "GET /public/apps/{installation}/data/{route}", s.publicAppData)
	s.public(mux, "GET /public/apps/{installation}/{asset...}", s.publicAppDocument)
	// The authenticated machine read API (doc 183). GET only; one bearer token, never a cookie. The
	// catch-all keeps every other GET path under /machine/ off the application's single page; the mux
	// itself answers every other method with a 405.
	s.machine(mux, "GET /machine/apps/{installation}/data/{route}", s.machineAppData)
	s.machine(mux, "GET /machine/apps/{installation}/openapi.json", s.machineOpenAPI)
	s.machine(mux, "GET /machine/{rest...}", s.machineOther)
	// Authenticated inbound ingress (doc 180). POST only, signed by the sender, never a session.
	s.public(mux, "POST /ingress/apps/{installation}/{route}/{endpoint}", s.ingressRequest)

	// ---- Outbound event webhooks (extension point; see docs/adr/0002-extension-architecture.md) ----
	s.admin(mux, "GET /api/admin/webhooks", s.apiWebhooks)
	s.admin(mux, "POST /api/admin/webhooks", s.apiWebhookAdd)
	s.admin(mux, "DELETE /api/admin/webhooks/{id}", s.apiWebhookDelete)
	s.admin(mux, "POST /api/admin/webhooks/{id}/test", s.apiWebhookTest)
	s.admin(mux, "GET /api/admin/notifications", s.apiNotifications)
	s.admin(mux, "PUT /api/admin/notifications/retention", s.apiNotificationRetention)
	s.session(mux, "GET /api/notifications", s.apiNotificationInbox)
	s.session(mux, "GET /api/notifications/unread", s.apiNotificationUnread)
	s.session(mux, "POST /api/notifications/{id}", s.apiNotificationInboxUpdate)
	s.session(mux, "POST /api/notifications/read-snapshot", s.apiNotificationReadSnapshot)
	s.session(mux, "POST /api/notifications/read-all", s.apiNotificationReadAll)
	s.session(mux, "GET /api/notifications/preferences", s.apiNotificationPreferences)
	s.session(mux, "PUT /api/notifications/preferences", s.apiNotificationPreferencesSave)
	s.admin(mux, "POST /api/admin/notifications/channels", s.apiNotificationChannelSave)
	s.admin(mux, "PUT /api/admin/notifications/channels/{id}", s.apiNotificationChannelSave)
	s.admin(mux, "POST /api/admin/notifications/routes", s.apiNotificationRouteSave)
	s.admin(mux, "PUT /api/admin/notifications/routes/{id}", s.apiNotificationRouteSave)
	s.admin(mux, "GET /api/admin/notifications/deliveries", s.apiNotificationHistory)
	s.admin(mux, "GET /api/admin/notifications/deliveries/{id}", s.apiNotificationDelivery)
	s.admin(mux, "POST /api/admin/notifications/deliveries/{id}/replay", s.apiNotificationReplay)
	s.admin(mux, "POST /api/admin/notifications/deliveries/{id}/review", s.apiNotificationReview)
	s.admin(mux, "POST /api/admin/notifications/dispatch", s.apiNotificationDispatch)
	s.admin(mux, "POST /api/admin/notifications/preview", s.apiNotificationPreview)
	s.admin(mux, "POST /api/admin/notifications/channels/{id}/test", s.apiNotificationChannelTest)
	s.admin(mux, "DELETE /api/admin/notifications/channels/{id}", s.apiNotificationChannelDelete)
	s.admin(mux, "DELETE /api/admin/notifications/routes/{id}", s.apiNotificationRouteDelete)

	// ---- Data export tasks (docs/adr/0045-data-export-tasks.md) ----
	s.admin(mux, "GET /api/admin/exports/sources", s.apiExportSources)
	s.admin(mux, "POST /api/admin/exports/preview", s.apiExportPreview)
	s.admin(mux, "POST /api/admin/exports", s.apiExportCreate)
	s.admin(mux, "GET /api/admin/exports", s.apiExportList)
	s.admin(mux, "GET /api/admin/exports/{id}", s.apiExportGet)
	s.admin(mux, "POST /api/admin/exports/{id}/cancel", s.apiExportCancel)
	s.admin(mux, "GET /api/admin/exports/{id}/file", s.apiExportFile)
	// ---- Reader report export (docs/adr/0046-reader-report-export.md) ----
	s.admin(mux, "GET /api/admin/exports/policy", s.apiAdminExportPolicy)
	s.admin(mux, "PUT /api/admin/exports/policy/{ou}", s.apiAdminExportPolicySave)
	s.session(mux, "GET /api/exports/policy", s.apiReaderExportPolicy)
	// Daily read quota (ADR 0056).
	s.admin(mux, "GET /api/admin/read-quota/policy", s.apiAdminReadQuotaPolicy)
	s.admin(mux, "PUT /api/admin/read-quota/policy/{ou}", s.apiAdminReadQuotaPolicySave)
	s.session(mux, "GET /api/read-quota", s.apiReadQuota)
	s.session(mux, "GET /api/exports/sources", s.apiReaderExportSources)
	s.session(mux, "POST /api/exports/preview", s.apiReaderExportPreview)
	s.session(mux, "POST /api/exports", s.apiReaderExportCreate)
	s.session(mux, "GET /api/exports", s.apiReaderExportList)
	s.session(mux, "GET /api/exports/{id}", s.apiReaderExportGet)
	s.session(mux, "POST /api/exports/{id}/cancel", s.apiReaderExportCancel)
	s.session(mux, "GET /api/exports/{id}/file", s.apiReaderExportFile)
	s.session(mux, "GET /api/tasks", s.apiMyTasks)

	// ---- Report share links (docs/adr/0049-report-share-links.md) ----
	// Deliberately not on /api/v1: a link is a browser feature, and nothing here is a machine surface.
	// The open endpoint is public by design: it reads no cookie and no token, and answers one uniform
	// refusal for every link that cannot be served.
	s.session(mux, "GET /api/shares/policy", s.apiSharePolicy)
	s.session(mux, "POST /api/shares", s.apiShareCreate)
	s.session(mux, "GET /api/shares", s.apiShareList)
	s.session(mux, "PATCH /api/shares/{id}", s.apiShareEdit)
	s.session(mux, "POST /api/shares/{id}/revoke", s.apiShareRevoke)
	s.session(mux, "GET /api/shares/{id}/passcode", s.apiSharePasscode)
	s.public(mux, "POST /api/share/open", s.apiShareOpen)
	s.admin(mux, "GET /api/admin/shares", s.apiAdminShareList)
	s.admin(mux, "POST /api/admin/shares/bulk", s.apiAdminShareBulk)
	s.admin(mux, "GET /api/admin/shares/limits", s.apiAdminShareLimits)
	s.admin(mux, "PUT /api/admin/shares/limits", s.apiAdminShareLimitsSave)
	s.admin(mux, "GET /api/admin/shares/policy", s.apiAdminSharePolicy)
	s.admin(mux, "PUT /api/admin/shares/policy/{ou}", s.apiAdminSharePolicySave)
	s.admin(mux, "POST /api/admin/shares/policy/{ou}/preview", s.apiAdminSharePolicyPreview)
	s.admin(mux, "GET /api/admin/shares/{id}", s.apiAdminShareGet)
	s.admin(mux, "GET /api/admin/shares/{id}/history", s.apiAdminShareHistory)
	s.admin(mux, "PATCH /api/admin/shares/{id}", s.apiAdminShareEdit)
	s.admin(mux, "POST /api/admin/shares/{id}/revoke", s.apiAdminShareRevoke)
	s.admin(mux, "GET /api/admin/shares/{id}/passcode", s.apiAdminSharePasscode)
	s.admin(mux, "DELETE /api/admin/shares/{id}", s.apiAdminShareDelete)

	// ---- The portal as an MCP server (docs/adr/0050-mcp-server.md) ----
	// Every method is routed here, so a GET reaches the handler's 405 instead of the SPA's catch-all.
	// An all-methods pattern would conflict with the SPA's "GET /", so each method is named; the handler
	// answers 405 to all but POST.
	for _, m := range []string{"POST", "GET", "PUT", "DELETE", "PATCH"} {
		s.accountToken(mux, m+" /mcp", s.mcpEndpoint())
	}
	// OAuth 2.1 for the same endpoint (phase 3). Public by necessity: they are how a client with no credential
	// yet finds out how to get one. Each answers 404 while the portal-wide switch is off, authenticates nothing
	// from a cookie, and sits behind the per-source ceiling. The consent page itself is the SPA's.
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		s.public(mux, "GET "+p, s.rateLimitV1(s.oauthProtectedResource))
		s.public(mux, "OPTIONS "+p, s.oauthProtectedResource)
	}
	s.public(mux, "GET /.well-known/oauth-authorization-server", s.rateLimitV1(s.oauthServerMetadata))
	s.public(mux, "OPTIONS /.well-known/oauth-authorization-server", s.oauthServerMetadata)
	s.public(mux, "POST /oauth/register", s.rateLimitV1(s.oauthRegister))
	s.public(mux, "OPTIONS /oauth/register", s.oauthRegister)
	s.public(mux, "GET /oauth/authorize", s.rateLimitV1(s.oauthAuthorize))
	s.public(mux, "POST /oauth/token", s.rateLimitV1(s.oauthToken))
	s.public(mux, "OPTIONS /oauth/token", s.oauthToken)
	s.public(mux, "POST /oauth/revoke", s.rateLimitV1(s.oauthRevoke))
	s.public(mux, "OPTIONS /oauth/revoke", s.oauthRevoke)
	s.session(mux, "GET /api/oauth/requests/{id}", s.apiOAuthRequestInfo)
	s.session(mux, "POST /api/oauth/requests/{id}/decision", s.apiOAuthDecision)
	s.session(mux, "GET /api/me/mcp/tokens", s.apiMCPTokenList)
	s.session(mux, "POST /api/me/mcp/tokens", s.apiMCPTokenCreate)
	s.session(mux, "DELETE /api/me/mcp/tokens/{id}", s.apiMCPTokenRevoke)
	s.admin(mux, "GET /api/admin/users/{name}/mcp/tokens", s.apiAdminMCPUserTokens)
	s.admin(mux, "DELETE /api/admin/users/{name}/mcp/tokens/{id}", s.apiAdminMCPTokenRevoke)
	s.admin(mux, "POST /api/admin/users/{name}/mcp/tokens/revoke", s.apiAdminMCPTokensRevokeAll)
	s.admin(mux, "GET /api/admin/mcp/tokens", s.apiAdminMCPTokens)
	s.admin(mux, "GET /api/admin/mcp/policy", s.apiAdminMCPPolicy)
	s.admin(mux, "PUT /api/admin/mcp/policy/{ou}", s.apiAdminMCPPolicySave)
	s.admin(mux, "GET /api/admin/mcp/settings", s.apiAdminMCPSettings)
	s.admin(mux, "PUT /api/admin/mcp/settings", s.apiAdminMCPSettingsSave)

	// ---- Downloads: MD / PDF (cookie session) ----
	s.sessionHTML(mux, "GET /report/{id}/md", s.reportMD)
	s.sessionHTML(mux, "GET /report/{id}/pdf", s.reportPDF)
	s.sessionHTML(mux, "GET /report/day.zip", s.reportDayZip) // every report a stock has on one date, as a ZIP of .md + .pdf

	// ---- SPA: hand all other paths to React (deep links fall back to index.html) ----
	s.public(mux, "GET /", s.spaHandler())
}
