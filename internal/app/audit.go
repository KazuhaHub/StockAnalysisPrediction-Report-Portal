package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/geoip"
)

// The audit log (retention is the storage-cleanup subsystem's Target D, ADR 0017).
//
// Two audiences, one table. "Who read this report" is what a client asks, and it is the only
// question the portal can answer with evidence rather than assurance — which is what makes it worth
// keeping once the portal serves people outside the company. "Who changed this grant" is what an
// operator asks when something is visible that should not be. Both are actor / action / target /
// when, so they share one table and one query.

// AuditEntry is one recorded action.
type AuditEntry struct {
	ID         int64  `json:"id"`
	At         string `json:"at"`
	Actor      string `json:"actor"`    // "" for a machine caller holding a token
	ActorOU    int64  `json:"actor_ou"` // the actor's OU AT THE TIME; see the schema comment
	Action     string `json:"action"`
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	Detail     string `json:"detail"` // JSON
	// IP is the request's source address, "" for a writer with no request (CLI, scheduler loops).
	// A column rather than a detail field because the question it answers — "what else did this host
	// try" — is an equality lookup, and detail is only reachable through an unindexed substring
	// match that would also hit a target_id containing the same bytes.
	IP string `json:"ip"`
	// Geo is resolved when the log is READ, never stored. A database improves and an
	// address changes hands, so a place written beside the row would be a snapshot of what
	// one build once thought, shown later as fact. The address is the record.
	Geo *geoip.Location `json:"geo,omitempty"`
}

// AuditFilter narrows the log. The zero value is everything.
type AuditFilter struct {
	Actor      string
	Category   string // an auditCategories key, or "other"
	Action     string
	TargetType string
	TargetID   string
	IP         string
	// Account matches every row about one account: those it acted in, and those an actor did to it
	// (a sign-in it attempted, a role an administrator changed). It is the account page's timeline.
	Account string
	Q       string // substring of the detail
	Since   string // "YYYY-MM-DD"; inclusive. The older form of From, kept for links that carry it.
	// From and To bound the time range, both inclusive; the zero value leaves that end open.
	From, To time.Time
	// The negated filters: rows whose field differs, a row without the field included.
	NotAction, NotActor, NotIP, NotTargetID string
	// Source splits the log by who wrote the row: auditSourcePeople, auditSourceSystem or
	// auditSourceAll. Empty means all, so a caller that predates the switch is unchanged. It is a
	// filter of its own, ANDed with Actor and NotActor, because those are single-valued and the
	// console lets an admin set them as well.
	Source string
	Limit  int
	Offset int
}

// Who wrote an audit row. The system actor is the portal itself (app platform operation stages,
// background egress summaries); every other row, including a token holder's (actor empty), is
// somebody acting.
const (
	auditSourcePeople = "people"
	auditSourceSystem = "system"
	auditSourceAll    = "all"
	auditSystemActor  = "system"
)

// LoginActivity is the small, self-service view of a successful authentication event. The full
// audit row remains admin-facing; an account holder needs only when, where and how their own
// session was created.
type LoginActivity struct {
	ID     int64           `json:"id"`
	At     string          `json:"at"`
	IP     string          `json:"ip"`
	Geo    *geoip.Location `json:"geo,omitempty"`
	Method string          `json:"method,omitempty"`
	Client *ClientSummary  `json:"client,omitempty"`
}

// The action vocabulary the portal itself writes. Kept as constants so a rename is a compile error
// rather than a filter that silently stops matching.
// Naming: <object>.<verb>, one dot, lowercase. The verb is create/change/delete/read where CRUD
// describes it, and a domain verb where CRUD would lie (login, submit, install).
//
// Two rules settle the cases that look ambiguous:
//
//   - auth.* is what a principal does to its OWN authentication; user.change is what an
//     administrator does to somebody ELSE's account. Both carry the username as the target, so one
//     target_id filter is a complete per-account timeline no matter who acted.
//   - A subsystem that already keeps durable, admin-visible history (batch_items, cleanup_runs)
//     gets a row for the human DECISION and none for the machine outcome. That is what keeps run.*
//     at human rate instead of scheduler rate.
//
// The five original strings keep their exact spelling: rows written by older builds have to go on
// filtering, and the console's dropdown is SELECT DISTINCT action, so new ones need no migration.
const (
	AuditReportRead   = "report.read"
	AuditGrantChange  = "grant.change"
	AuditUserChange   = "user.change"
	AuditGroupChange  = "group.change"
	AuditPolicyChange = "policy.change"
	AuditQuoteOrder   = "quote.order"

	// Authentication — the principal acting on its own credentials.
	AuditLogin                 = "auth.login"
	AuditLoginFailed           = "auth.login_failed"
	AuditLockout               = "auth.lockout"
	AuditLogout                = "auth.logout"
	AuditSessionRevoke         = "auth.session_revoke"
	AuditSessionsRevoke        = "auth.sessions_revoke"
	AuditLoginHistoryRetention = "auth.login_history_retention"
	AuditPasswordChange        = "auth.password_change"
	AuditPasswordReset         = "auth.password_reset"
	AuditMFAChange             = "auth.mfa_change"
	AuditIdentityLink          = "auth.identity_link"
	AuditIdentityUnlink        = "auth.identity_unlink"
	// A completed re-authentication at the identity provider. Its own action rather than a
	// second "auth.login": no session was issued, and reading it as a sign-in would put a login
	// in the log for a browser that was already signed in.
	AuditStepUp = "auth.step_up"

	// Accounts and the OU tree, acted on by an administrator.
	AuditUserCreate  = "user.create"
	AuditUserDelete  = "user.delete"
	AuditGroupCreate = "group.create"
	AuditGroupDelete = "group.delete"

	// Reports and runs.
	AuditReportIngest = "report.ingest"
	// Forecast verification (ADR 0029 §3). Rejected is the producer's bug — the report reads normally,
	// so nothing else would surface it. StoreFailed is the portal's: the report is stored and the set
	// is not, which is visible on the storage page as an unrecorded report.
	AuditPredictionsRejected    = "predictions.reject"
	AuditPredictionsStoreFailed = "predictions.store_failed"
	// Turning the evaluator on or off. A background loop that reaches a third party is exactly the
	// kind of change an operator wants attributed.
	AuditForecastAuto   = "forecast.auto"
	AuditForecastReader = "forecast.reader"
	// Changing comparison-only vendor measurement; never permission for an alternate ledger writer.
	AuditForecastFallback = "forecast.fallback"
	// Setting the ledger start (P5). Write-once, so the one row that carries it has to say who set
	// which instant and which sets left the record.
	AuditForecastPopulation = "forecast.population"
	// Scheduling or promoting a benchmark (P4). Effective-dated and audited, so a reader can tell
	// which cohort a number was scored against and who changed the index.
	AuditForecastBench = "forecast.bench"
	// The one-shot repair of refusals written by the pre-P1 evaluator (P1). A data repair with no
	// operator behind it still has to be attributable and counted.
	AuditForecastRepair = "forecast.repair"
	// Replaying a set refused only over an unreadable baseline.as_of, after the classifier learned
	// to read the annotated values the producer writes. A data repair run from the CLI.
	AuditForecastReplay = "forecast.replay"
	// A manual evaluator pass (P9). It reaches a third party on the operator's behalf, so it is the
	// same kind of act as flipping the switch.
	AuditForecastEvalRun = "forecast.eval.run"
	// Changing where the evaluator's alerts go (P41). Field NAMES only: one of the values is a
	// webhook secret that must never enter the log.
	AuditForecastAlert = "forecast.alert"
	// Sending the test alert that readiness item 5 is about.
	AuditForecastAlertTest = "forecast.alert.test"
	// Recording a hand-checked dry run for one benchmark (P9). It is what lets mode 1 write for that
	// code, so the note and the code belong in the log.
	AuditForecastDryGate = "forecast.dry_gate"
	AuditReportDelete    = "report.delete"
	// Writing a report by hand is its own pair of actions, separate from report.ingest: "a person
	// wrote this" and "a workflow produced this" are the two things a reader of the log most needs
	// told apart, and one shared action would make that unanswerable.
	AuditReportCreate = "report.create"
	AuditReportEdit   = "report.edit"
	// Its own action rather than another report.edit. A restore is the one edit whose content nobody
	// composed just now, so "what did this say and who decided it should" is answered by the revision
	// it came from — which only a distinct action can carry.
	AuditReportRestore = "report.restore"
	AuditRunSubmit     = "run.submit"
	AuditRunCancel     = "run.cancel"
	AuditRunChange     = "run.change"
	AuditRunDelete     = "run.delete"

	// Scheduled tasks (ADR 0018, ADR 0050), target type "schedule", target id the task id. A standing
	// instruction that spends run quota every day is audited whichever entrance changed it, the browser or
	// an MCP credential (detail via and token_id). schedule.run is the manual run-now, with the job it
	// queued; the cadence's own fires are not audited (they are the schedule working, and the run queue
	// records the jobs), except a fire withheld for the quota (schedule.skip).
	AuditScheduleCreate  = "schedule.create"
	AuditScheduleUpdate  = "schedule.update"
	AuditScheduleEnable  = "schedule.enable"
	AuditScheduleDisable = "schedule.disable"
	AuditScheduleRun     = "schedule.run"
	AuditScheduleDelete  = "schedule.delete"
	// schedule.skip is a cadence fire the portal itself withheld because the owner was over the run
	// quota (actor system, detail names the owner and the quota numbers).
	AuditScheduleSkip = "schedule.skip"

	// Credentials and egress — the things that let something out of the portal.
	AuditTokenCreate          = "token.create"
	AuditTokenDelete          = "token.delete"
	AuditTokenUpdate          = "token.update"
	AuditTokenRotate          = "token.rotate"
	AuditAppInstall           = "app.install"
	AuditAppDelete            = "app.delete"
	AuditAppOrder             = "app.order"
	AuditAppAccess            = "app.access"
	AuditAppBackendChange     = "app_backend.change"
	AuditAppBackendDelete     = "app_backend.delete"
	AuditWebhookCreate        = "webhook.create"
	AuditWebhookDelete        = "webhook.delete"
	AuditTargetChange         = "target.change"
	AuditNotificationChange   = "notification.change"
	AuditNotificationTest     = "notification.test"
	AuditNotificationReplay   = "notification.replay"
	AuditNotificationReview   = "notification.review"
	AuditNotificationDispatch = "notification.dispatch"
	AuditNotificationPublish  = "notification.publish"

	// Data export tasks (ADR 0045). One row when a task is submitted and one per download; reading
	// the exported rows records nothing per report.
	AuditExportCreate   = "export.create"
	AuditExportDownload = "export.download"

	// Report share links (ADR 0049), target type "share", target id the share id. share.read and
	// share.lock are written for a caller with no account (actor empty, ip set) and are bounded per link
	// per day, so an outsider holding a link cannot grow the table without limit.
	AuditShareCreate = "share.create"
	AuditShareUpdate = "share.update"
	AuditShareRevoke = "share.revoke"
	AuditShareDelete = "share.delete"
	AuditShareLock   = "share.lock"
	AuditShareRead   = "share.read"
	// share.reveal is a manager reading a link's passcode back (ADR 0049, amendment): the owner, or an
	// administrator (detail "by"). The passcode is never written to the row.
	AuditShareReveal = "share.reveal"

	// Account credentials for the MCP endpoint (ADR 0050), target type "mcp_token", target id the
	// credential id. A revocation by an administrator names the administrator as the actor and the holder
	// in the detail; the token value and its hash are never written.
	AuditMCPTokenCreate = "mcp_token.create"
	AuditMCPTokenRevoke = "mcp_token.revoke"

	// OAuth for the MCP endpoint (ADR 0050, phase 3). oauth.consent is a person approving a client (target type
	// "oauth_client", the client id; the detail names the client, its redirect host and the level); the
	// credential it leads to is audited as mcp_token.create when the client collects it. oauth.refresh_reuse is
	// the system ending a grant because a spent refresh token was presented again (target type "mcp_token").
	AuditOAuthConsent      = "oauth.consent"
	AuditOAuthRefreshReuse = "oauth.refresh_reuse"
)

// WriteAudit records one action. Deliberately best-effort and never returns an error to its caller:
// an audit write must not be able to fail the operation it is describing. A portal that refuses to
// serve a report because it could not log the read has turned an observability feature into an
// outage.
func (s *Store) WriteAudit(e AuditEntry) {
	at := e.At
	if at == "" {
		// A UTC instant, in the RFC3339 form the rest of the portal already uses for instants
		// (a report's sent_at, /api/v1/now). It used to be the host's local wall clock, so lining an
		// audit row up against a Dify run — the sandbox is UTC — meant knowing the server's timezone,
		// which nothing recorded. The client renders it in the panel timezone.
		at = time.Now().UTC().Format(time.RFC3339)
	}
	if e.Action == AuditLogin && e.Actor != "" && e.TargetType == "user" && e.TargetID == e.Actor {
		if err := s.writeLoginAudit(e, at); err == nil {
			return
		} else {
			log.Printf("login history: %v", err)
		}
	}
	s.exec(`INSERT INTO audit_log(at,actor,actor_ou,action,target_type,target_id,detail,ip)
		VALUES(?,?,?,?,?,?,?,?)`, at, e.Actor, e.ActorOU, e.Action, e.TargetType, e.TargetID, e.Detail, e.IP)
}

// auditTokenDetail snapshots the authenticated key's label without retaining its secret.
// Existing detail storage preserves the label after the key is renamed or deleted.
func (s *Server) auditTokenDetail(r *http.Request, actor string, detail map[string]any) map[string]any {
	if r == nil || actor != "" {
		return detail
	}
	raw := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if !s.st.TokenValid(raw, "") {
		return detail
	}
	var name string
	if err := s.st.queryRow("SELECT COALESCE(name,'') FROM api_tokens WHERE token_hash=? OR token=?", tokenDigest(raw), raw).Scan(&name); err != nil || strings.TrimSpace(name) == "" {
		return detail
	}
	snapshot := make(map[string]any, len(detail)+1)
	for k, v := range detail {
		snapshot[k] = v
	}
	snapshot["token_name"] = name
	return snapshot
}

// recordChange records an administrative action: one principal acting on something that is not
// its own credentials. r may be nil for a writer with no request (CLI, scheduler).
//
// Two recorders rather than one WriteAudit everywhere, because the two things every call site got
// wrong are the two these fill in: the actor's OU AT THE TIME, and the source address.
func (s *Server) recordChange(r *http.Request, actor, action, targetType, targetID string, detail map[string]any) {
	s.st.WriteAudit(AuditEntry{
		Actor: actor, ActorOU: s.st.PrimaryGroupOf(actor), Action: action,
		TargetType: targetType, TargetID: targetID,
		Detail: auditJSON(s.auditTokenDetail(r, actor, detail)), IP: s.auditIP(r),
	})
}

// recordAuth records something a principal did to its own authentication. The target is the account
// either way, so an account's timeline is one target_id filter whether the actor was its holder or
// an administrator — and for a FAILED sign-in the actor may be empty while the target is not, which
// is the case that matters: nobody has authenticated yet, but a name was tried.
func (s *Server) recordAuth(r *http.Request, action, actor, account string, detail map[string]any) {
	if action == AuditLogin && r != nil {
		method, _ := detail["method"].(string)
		s.st.exec(`UPDATE user_sessions SET method=? WHERE id=? AND username=?`, method, sessionID(r), actor)
	}
	s.st.WriteAudit(AuditEntry{
		Actor: actor, ActorOU: s.st.PrimaryGroupOf(actor), Action: action,
		TargetType: "user", TargetID: account,
		Detail: auditJSON(authDetailWithClient(r, detail)), IP: s.auditIP(r),
	})
}

// changedSettingFields lists the fields a partial-update payload actually carried.
//
// Every field on those payloads is a pointer precisely so that "omitted" and "cleared" are
// different, which makes the set of non-nil fields exactly the set an admin touched. The NAMES
// go in the row and the values do not: half of them are of no forensic interest and one of them
// is an SMTP password, so "which knobs moved" is the useful half and carries none of the risk.
func changedSettingFields(in any) []string {
	v := reflect.ValueOf(in)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	t := v.Type()
	out := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := v.Field(i)
		if f.Kind() == reflect.Pointer && !f.IsNil() {
			out = append(out, t.Field(i).Name)
		}
	}
	sort.Strings(out) // stable, so two identical saves read identically in the log
	return out
}

// auditIP resolves the source address through the same trusted-proxy configuration the throttle
// uses, so the two agree about who a request came from. Behind a misconfigured proxy they would
// otherwise disagree, and the log would exonerate whoever the throttle blocked.
//
// It also NOTICES the misconfiguration. A request carrying X-Forwarded-For from a peer that is not
// in trusted_proxies means there is a reverse proxy in front and the portal has not been told to
// believe it — so every address recorded from here on is the proxy's own, identical for every
// visitor. Refusing the header is correct (believing an unvouched-for peer would let anyone claim
// any address), but staying silent about it is not: the column looks populated either way, and a
// plausible wrong address is worse than none.
func (s *Server) auditIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	if r.Header.Get("X-Forwarded-For") != "" {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		if peer := net.ParseIP(host); peer != nil && !ipTrusted(peer, s.trustedNets) {
			s.proxySeen.Store(true)
		}
	}
	return clientIP(r, s.trustedNets)
}

// proxyHint reports whether a forwarded request has arrived that the portal was not configured to
// trust. In memory and one-way: it is a nudge for the console, not a statistic, and a restart
// re-learns it from the first request through the proxy.
func (s *Server) proxyHint() bool {
	v, _ := s.proxySeen.Load().(bool)
	return v
}

// ListAudit returns one page newest-first, plus the total matching the filter.
func (s *Store) ListAudit(f AuditFilter) ([]AuditEntry, int) {
	where, args := []string{"1=1"}, []any{}
	add := func(cond string, v ...any) {
		where = append(where, cond)
		args = append(args, v...)
	}
	if f.Actor != "" {
		add("actor=?", f.Actor)
	}
	if f.Action != "" {
		add("action=?", f.Action)
	}
	if f.Category != "" {
		// "other" is everything no category declares; a key this build does not know matches nothing
		// rather than quietly showing the whole log.
		list, known := auditCategoryActions(f.Category)
		switch {
		case f.Category == auditCategoryOther:
			// COALESCE so a row with no action at all lands here rather than in no category.
			add("COALESCE(action,'') NOT IN ("+placeholders(len(auditVocabulary))+")", anyStrings(auditVocabulary)...)
		case known:
			add("action IN ("+placeholders(len(list))+")", anyStrings(list)...)
		default:
			add("1=0")
		}
	}
	if f.TargetType != "" {
		add("target_type=?", f.TargetType)
	}
	if f.TargetID != "" {
		add("target_id=?", f.TargetID)
	}
	if f.IP != "" {
		add("ip=?", f.IP)
	}
	if f.Account != "" {
		add("(actor=? OR (target_type='user' AND target_id=?))", f.Account, f.Account)
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		add("(detail "+s.likeOp()+" ? OR target_id "+s.likeOp()+" ? OR actor "+s.likeOp()+" ?)",
			"%"+q+"%", "%"+q+"%", "%"+q+"%")
	}
	if f.Since != "" {
		add("at >= ?", f.Since)
	}
	if !f.From.IsZero() {
		cond, v := auditAt(">=", f.From)
		add(cond, v...)
	}
	if !f.To.IsZero() {
		cond, v := auditAt("<=", f.To)
		add(cond, v...)
	}
	for _, neg := range []struct{ col, v string }{
		{"action", f.NotAction}, {"actor", f.NotActor}, {"ip", f.NotIP}, {"target_id", f.NotTargetID},
	} {
		if neg.v != "" {
			add("COALESCE("+neg.col+",'') <> ?", neg.v)
		}
	}
	switch f.Source {
	case auditSourcePeople:
		add("COALESCE(actor,'') <> ?", auditSystemActor)
	case auditSourceSystem:
		add("actor = ?", auditSystemActor)
	}
	cond := strings.Join(where, " AND ")

	var total int
	s.queryRow("SELECT COUNT(*) FROM audit_log WHERE "+cond, args...).Scan(&total)

	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	rows, err := s.query(fmt.Sprintf(`SELECT id,at,COALESCE(actor,''),COALESCE(actor_ou,0),action,
			COALESCE(target_type,''),COALESCE(target_id,''),COALESCE(detail,''),COALESCE(ip,'')
		FROM audit_log WHERE %s ORDER BY at DESC, id DESC LIMIT %d OFFSET %d`, cond, limit, offset), args...)
	if err != nil {
		return nil, total
	}
	defer rows.Close()
	// Keep allocation independent of the request even though limit is clamped above. Besides making
	// the memory bound structural, a small fixed headroom fits the common admin and self-service
	// pages while append still grows safely for the allowed larger page.
	out := make([]AuditEntry, 0, 100)
	for rows.Next() {
		var e AuditEntry
		var ou sql.NullInt64
		if rows.Scan(&e.ID, &e.At, &e.Actor, &ou, &e.Action, &e.TargetType, &e.TargetID, &e.Detail, &e.IP) == nil {
			e.ActorOU = ou.Int64
			out = append(out, e)
		}
	}
	return out, total
}

// DeleteAuditBefore drops entries older than the cutoff.
func (s *Store) DeleteAuditBefore(cutoff time.Time) (int64, error) {
	cond, args := auditBefore(cutoff)
	res, err := s.exec("DELETE FROM audit_log WHERE "+cond, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// auditBefore is the retention predicate, and it handles BOTH stamp formats explicitly rather than
// relying on them happening to sort compatibly.
//
// Rows written before v0.4.15 are the host's local wall clock ("2006-01-02 15:04:05"); rows written
// since are UTC RFC3339. A single lexical cutoff would be wrong for one of them by the host's UTC
// offset — harmless at a 30-day retention, but the kind of nearly-right that survives until the day
// somebody sets retention to one day. Matching each row against a cutoff in its OWN format is exact
// for both, and needs no rewrite of existing rows: an instant that was never recorded as UTC cannot
// be converted to UTC without assuming an offset nobody wrote down.
// Ordering is plain `at DESC, id DESC` (ADR 0045), so idx_audit_at serves it and a keyset export
// can walk it. The two stamp formats compare correctly across days: a legacy row is a local wall
// clock ("2006-01-02 15:04:05", 2026-08-01..03 only) and every later row is RFC 3339, so only the
// order WITHIN those three days is approximate (a space sorts before the T of the same date).
// Rewriting the legacy stamps would be a runtime data conversion, which ADR 0034 rules out.

func auditBefore(cutoff time.Time) (string, []any) {
	return auditAt("<", cutoff)
}

// auditAt compares each row's stamp with an instant in the row's own format: UTC RFC 3339 for
// current rows, the host's local wall clock for legacy ones (see auditBefore).
func auditAt(op string, t time.Time) (string, []any) {
	return "at <> '' AND ((at " + likeT + " AND at " + op + " ?) OR (at NOT " + likeT + " AND at " + op + " ?))",
		[]any{t.UTC().Format(time.RFC3339), t.In(time.Local).Format("2006-01-02 15:04:05")}
}

// likeT distinguishes the two formats: an RFC3339 stamp has a T between the date and the time, a
// legacy one has a space.
const likeT = "LIKE '%T%'"

// auditCategory is one heading of the console's action filter: an area of the portal and the events
// it records, in the order an operator reads them (sign-in, then failed sign-in, then lockout), not
// sorted by key. Picking a category alone filters to all of its events.
type auditCategory struct {
	Key     string   `json:"key"`
	Actions []string `json:"actions"`
}

// auditCategoryOther holds actions present in the data that no category declares: rows written by an
// older build, or by one that has since retired an action. It is offered only when there are some.
const auditCategoryOther = "other"

// auditCategories is every action this build can write, grouped. Each action sits in exactly one
// category; a new action goes into the category of the area that writes it.
var auditCategories = []auditCategory{
	{"auth", []string{
		AuditLogin, AuditLoginFailed, AuditLockout, AuditLogout, AuditStepUp,
		AuditSessionRevoke, AuditSessionsRevoke,
		AuditPasswordChange, AuditPasswordReset, AuditMFAChange,
		AuditIdentityLink, AuditIdentityUnlink, AuditLoginHistoryRetention,
	}},
	{"accounts", []string{
		AuditUserCreate, AuditUserChange, AuditUserDelete,
		AuditGroupCreate, AuditGroupChange, AuditGroupDelete,
		AuditGrantChange, AuditPolicyChange,
	}},
	{"reports", []string{
		AuditReportRead, AuditReportIngest, AuditReportCreate, AuditReportEdit, AuditReportRestore, AuditReportDelete,
	}},
	{"runs", []string{AuditRunSubmit, AuditRunCancel, AuditRunChange, AuditRunDelete, AuditTargetChange,
		AuditScheduleCreate, AuditScheduleUpdate, AuditScheduleEnable, AuditScheduleDisable, AuditScheduleRun, AuditScheduleDelete, AuditScheduleSkip}},
	{"forecast", []string{
		AuditForecastAuto, AuditForecastEvalRun, AuditForecastDryGate, AuditForecastBench,
		AuditForecastPopulation, AuditForecastRepair, AuditForecastReplay, AuditForecastReader, AuditForecastFallback,
		AuditForecastAlert, AuditForecastAlertTest, AuditPredictionsRejected, AuditPredictionsStoreFailed,
	}},
	{"apps", []string{
		AuditAppInstall, AuditAppDelete, AuditAppOrder, AuditAppAccess, AuditAppBackendChange, AuditAppBackendDelete,
		AuditTokenCreate, AuditTokenUpdate, AuditTokenRotate, AuditTokenDelete, AuditWebhookCreate, AuditWebhookDelete,
		AuditMCPTokenCreate, AuditMCPTokenRevoke, AuditOAuthConsent, AuditOAuthRefreshReuse,
	}},
	{"notifications", []string{
		AuditNotificationChange, AuditNotificationPublish, AuditNotificationDispatch,
		AuditNotificationReview, AuditNotificationReplay, AuditNotificationTest,
	}},
	// Sharing sits with exports: both are ways of moving a report out of the portal. A category of its
	// own would need a label in every language; the action labels it does need are in the locale files.
	{"exports", []string{AuditExportCreate, AuditExportDownload,
		AuditShareCreate, AuditShareUpdate, AuditShareRevoke, AuditShareDelete, AuditShareLock, AuditShareRead, AuditShareReveal}},
	{"data", []string{AuditQuoteOrder}},
}

// auditVocabulary is every action this build can write. The filter offers these WHETHER OR NOT
// they have happened, because a dropdown built only from the data cannot distinguish "not
// recorded" from "has not happened yet" — a freshly upgraded portal would offer one option and
// look like a log that records one thing.
var auditVocabulary = func() []string {
	var out []string
	for _, c := range auditCategories {
		out = append(out, c.Actions...)
	}
	return out
}()

// auditCategoryActions is the actions a category key stands for; ok is false for a key this build
// does not know. "other" is resolved against the data, not here.
func auditCategoryActions(key string) (actions []string, ok bool) {
	for _, c := range auditCategories {
		if c.Key == key {
			return c.Actions, true
		}
	}
	return nil, false
}

// AuditCategories is the filter's grouping: every declared category, then "other" for actions in
// the data that none declares, when there are any.
func (s *Store) AuditCategories() []auditCategory {
	out := append([]auditCategory(nil), auditCategories...)
	known := map[string]bool{}
	for _, a := range auditVocabulary {
		known[a] = true
	}
	var other []string
	for _, a := range s.auditActionsPresent() {
		if !known[a] {
			other = append(other, a)
		}
	}
	if len(other) > 0 {
		out = append(out, auditCategory{auditCategoryOther, other})
	}
	return out
}

// AuditActions lists what the filter offers: this build's whole vocabulary, plus anything present
// in the data that is not in it. The second half is what keeps a row written by an older build —
// or by a build that has since retired an action — reachable instead of stranded.
func (s *Store) AuditActions() []string {
	seen := map[string]bool{}
	for _, a := range auditVocabulary {
		seen[a] = true
	}
	for _, a := range s.auditActionsPresent() {
		seen[a] = true
	}
	out := make([]string, 0, len(seen))
	for a := range seen {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// auditActionsPresent is what the data actually contains.
func (s *Store) auditActionsPresent() []string {
	rows, err := s.query("SELECT DISTINCT action FROM audit_log WHERE action <> '' ORDER BY 1")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if rows.Scan(&a) == nil {
			out = append(out, a)
		}
	}
	return out
}

// auditJSON renders a detail payload, returning "" rather than failing: a detail that cannot be
// encoded must not cost the audit line itself.
// runSubmitAudit is what a run submission records about itself. Named rather than assembled inline
// because the same shape has to come out of the single-run dialog, the CSV batch console and a
// scheduled run, and a field that only some of them fill is a field an operator cannot rely on.
type runSubmitAudit struct {
	TargetID   int64
	TargetName string              // what was run, in the words the console shows
	Surface    string              // where it was submitted from: run / batch / recurring
	Rows       []map[string]string // as submitted; only the first is recorded, bounded
	Priority   string
	Downgraded bool
	Retries    int
	Notify     bool
	RunAt      string
	Preset     string
	// Via and TokenID name the credential when the submission came through an account token (MCP), so
	// "who ran this, and through what" stays answerable; a browser submit leaves both empty.
	Via     string
	TokenID int64
}

// Bounds for the inputs recorded with a run. An agent run carries its whole prompt, so an
// unbounded copy would let one submission outweigh a month of ordinary lines — and the audit log
// is a record of the decision, not a transcript of it. The queue console shows the full inputs,
// and the run itself keeps them.
const (
	auditInputValueMax = 120
	auditInputTotalMax = 600
)

// auditInputs renders a submitted row as "key=value" pairs, each value clamped on its own so one
// long field cannot push the others out, and the whole list clamped again.
func auditInputs(row map[string]string) string {
	keys := make([]string, 0, len(row))
	for k, v := range row {
		if strings.TrimSpace(v) != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys) // a map ranges in random order; the log must not differ run to run
	var b strings.Builder
	for _, k := range keys {
		if b.Len() >= auditInputTotalMax {
			b.WriteString("  …")
			break
		}
		if b.Len() > 0 {
			b.WriteString("  ")
		}
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(auditInputValue(row[k]))
	}
	return b.String()
}

// auditInputValue renders one submitted input.
//
// A value that is itself structured data — a time window, a JSON parameter — is SUMMARISED rather
// than clamped. Clamping a serialised object mid-token stores half an object, which tells a reader
// less than its shape does, and it is what put a truncated blob of JSON in the console's detail
// column. Nothing is lost by summarising that was not already lost by clamping.
//
// A value that is not JSON, or only looks like it, falls through to the plain clamp — a prompt that
// happens to start with "{" is prose, and an unparseable one must not be guessed at.
func auditInputValue(v string) string {
	t := strings.Join(strings.Fields(v), " ") // collapsed once here so the check sees a single line
	if len(t) > 1 && (t[0] == '{' || t[0] == '[') {
		var parsed any
		if json.Unmarshal([]byte(t), &parsed) == nil {
			if summary, ok := auditValueSummary(parsed); ok {
				return clampAuditText(summary, auditInputValueMax)
			}
		}
	}
	return clampAuditText(v, auditInputValueMax)
}

// auditElision marks a part of a value that was left out. Kept rather than dropped, because a
// reader has to be able to see that there was more.
const auditElision = "…"

// auditValueSummary renders the TOP LEVEL of a decoded JSON value and elides whatever is nested, so
// the result is bounded by how many members a value has rather than by how large it was.
//
// ok=false when there is nothing a summary can usefully say — a top-level array of structures has
// no scalars to show, and its length alone would read as a value rather than as a summary. The
// caller then falls back to the plain clamp, which at least keeps the value's own spelling.
func auditValueSummary(v any) (string, bool) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k, e := range x {
			if e == nil || e == "" {
				continue // the same rule the detail line follows: a field with nothing in it says nothing
			}
			keys = append(keys, k)
		}
		if len(keys) == 0 {
			return "", false
		}
		sort.Strings(keys) // a map ranges in random order; the log must not differ run to run
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+": "+auditScalar(x[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}", true
	case []any:
		if len(x) == 0 {
			return "", false
		}
		parts := make([]string, 0, len(x))
		for _, e := range x {
			switch e.(type) {
			case map[string]any, []any:
				return "", false // an array of structures: a bare count would read as a value, not a summary
			}
			parts = append(parts, auditScalar(e))
		}
		return "[" + strings.Join(parts, ", ") + "]", true
	}
	return "", false
}

// auditScalar renders one member of a summary: the elision marker for anything nested, and the
// value itself otherwise.
//
// Deliberately not JSON. The summary is READ, not parsed — it goes into the detail's "key=value"
// input line, which was never JSON to begin with — and a quote around every string is exactly the
// noise that made the raw column unreadable.
func auditScalar(v any) string {
	switch x := v.(type) {
	case map[string]any, []any:
		return auditElision
	case string:
		return clampAuditText(x, auditInputValueMax/2)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return fmt.Sprint(x)
	}
}

// clampAuditText collapses whitespace (a multi-line prompt is one value, not a shape) and cuts to
// max RUNES — cutting bytes would split a multi-byte character and leave invalid UTF-8 in the log.
func clampAuditText(v string, max int) string {
	flat := strings.Join(strings.Fields(v), " ")
	r := []rune(flat)
	if len(r) <= max {
		return flat
	}
	return string(r[:max]) + "…"
}

// runSubmitDetail is the JSON stored on a run.submit line: which workflow, with what, and under
// which options.
func runSubmitDetail(a runSubmitAudit) string {
	d := map[string]any{
		"target_id":  a.TargetID,
		"rows":       len(a.Rows),
		"priority":   a.Priority,
		"downgraded": a.Downgraded,
		"run_at":     a.RunAt,
		"retries":    a.Retries,
		"notify":     a.Notify,
	}
	if a.TargetName != "" {
		d["target"] = a.TargetName
	}
	if a.Surface != "" {
		d["surface"] = a.Surface
	}
	if a.Preset != "" {
		d["preset"] = a.Preset
	}
	if a.Via != "" {
		d["via"] = a.Via
		d["token_id"] = a.TokenID
	}
	// The first row stands for the submission: a single run has exactly one, and for a CSV batch
	// it says what kind of thing was sent alongside the count that says how much of it.
	if len(a.Rows) > 0 {
		if in := auditInputs(a.Rows[0]); in != "" {
			d["inputs"] = in
		}
	}
	return auditJSON(d)
}

func auditJSON(v map[string]any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// CountAuditBefore is the dry-run counterpart of DeleteAuditBefore: the cleanup console previews a
// pass before it runs, and a preview that counted differently from the delete would be a lie.
func (s *Store) CountAuditBefore(cutoff time.Time) (int64, error) {
	var n int64
	cond, args := auditBefore(cutoff)
	err := s.queryRow("SELECT COUNT(*) FROM audit_log WHERE "+cond, args...).Scan(&n)
	return n, err
}

// GET /api/admin/audit — read the log. Admin-only for now, but gated on a PERMISSION rather than on
// role == "admin", so granting it to an OU-scoped role later is a registry entry and not a change
// here. That is also why every row carries actor_ou: narrowing this to one OU becomes a filter.
func (s *Server) apiAdminAudit(w http.ResponseWriter, r *http.Request, user string) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	// The range is two RFC 3339 instants. A malformed one is refused rather than ignored, because
	// ignoring it would answer with the whole log as though it were the range asked for.
	var bounds [2]time.Time
	for i, key := range []string{"from", "to"} {
		if v := strings.TrimSpace(q.Get(key)); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				jsonError(w, http.StatusBadRequest, key+" must be an RFC 3339 instant")
				return
			}
			bounds[i] = t
		}
	}
	source := strings.TrimSpace(q.Get("source"))
	switch source {
	case "", auditSourcePeople, auditSourceSystem, auditSourceAll:
	default:
		// Reading an unknown source as "all" would show the rows the reader meant to hide.
		jsonError(w, http.StatusBadRequest, "source must be people, system or all")
		return
	}
	rows, total := s.st.ListAudit(AuditFilter{
		Source:      source,
		From:        bounds[0],
		To:          bounds[1],
		NotAction:   strings.TrimSpace(q.Get("not_action")),
		NotActor:    strings.TrimSpace(q.Get("not_actor")),
		NotIP:       strings.TrimSpace(q.Get("not_ip")),
		NotTargetID: strings.TrimSpace(q.Get("not_target_id")),
		Actor:       strings.TrimSpace(q.Get("actor")),
		Category:    strings.TrimSpace(q.Get("category")),
		Action:      strings.TrimSpace(q.Get("action")),
		TargetType:  strings.TrimSpace(q.Get("target_type")),
		TargetID:    strings.TrimSpace(q.Get("target_id")),
		IP:          strings.TrimSpace(q.Get("ip")),
		Account:     strings.TrimSpace(q.Get("account")),
		Q:           strings.TrimSpace(q.Get("q")),
		Since:       strings.TrimSpace(q.Get("since")),
		Limit:       limit,
		Offset:      offset,
	})
	// OU ids are meaningless on screen; resolve them once here rather than per row in the client.
	ouNames := map[string]string{}
	for _, g := range s.st.ListUserGroups() {
		ouNames[strconv.FormatInt(g.ID, 10)] = g.Name
	}
	// Resolved here rather than in the store, so the log stays a log and the place stays a
	// rendering. One memory-mapped lookup per row, no network, no cache to keep coherent.
	for i := range rows {
		if loc := s.geo.Lookup(rows[i].IP); !loc.Empty() {
			rows[i].Geo = &loc
		}
	}
	writeJSON(w, map[string]any{
		"items": rows, "total": total,
		"actions": s.st.AuditActions(), // built from the data, so an older build's rows still filter
		// The same actions grouped for the filter, with "other" for what no category declares.
		"categories": s.st.AuditCategories(),
		"ou_names":   ouNames,
		// The stamps are UTC; the panel timezone is what they are READ in. Sent with the page rather
		// than fetched separately, because a time column cannot render without it.
		"timezone": s.st.GetSetting("timezone", ""),
		// Whether an IP database is loaded, and which. Without this the page cannot tell "no
		// database installed" from "installed but every address so far is on the LAN" — and an
		// operator who copied a file in has no way to find out it was rejected.
		"geo": s.geo.Status(),
		// True when a forwarded request arrived from an untrusted peer: every address in this table
		// is then the proxy's, and the console has to say so rather than let it read as data.
		"proxy_hint": s.proxyHint(),
	})
}

// GET /api/me/login-activity — successful sign-ins for the account holding this session. This is
// deliberately a separate projection from the admin audit API: accepting a username filter from
// the browser would turn a self-service security feature into a cross-account audit reader.
func (s *Server) apiLoginActivity(w http.ResponseWriter, r *http.Request, user string) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 10
	}
	if limit > 20 {
		limit = 20
	}
	rows, total, keep, err := s.st.listLoginHistory(user, limit)
	if err != nil {
		jsonError(w, 500, "could not read login history")
		return
	}
	items := make([]LoginActivity, 0, len(rows))
	for _, row := range rows {
		item := LoginActivity{ID: row.ID, At: row.At, IP: row.IP}
		var detail struct {
			Method string     `json:"method"`
			Client ClientInfo `json:"client"`
		}
		if json.Unmarshal([]byte(row.Detail), &detail) == nil {
			item.Method = detail.Method
			item.Client = detail.Client.Summary()
		}
		if loc := s.geo.Lookup(row.IP); !loc.Empty() {
			item.Geo = &loc
		}
		items = append(items, item)
	}
	writeJSON(w, map[string]any{
		"items": items, "total": total, "keep": keep, "timezone": s.st.GetSetting("timezone", ""),
	})
}
