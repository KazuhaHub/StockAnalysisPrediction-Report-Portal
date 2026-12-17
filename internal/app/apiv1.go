package app

// apiv1.go — the Dify machine API (/api/v1), and the portal's entire machine surface. The
// pre-v1 bare /api/* paths this grew out of were retired once Dify's tool schemas spoke
// only v1, so what follows is no longer a contrast with them — it is simply the contract:
//   - errors are a JSON envelope {ok:false, error:{code,message}} (never plain text)
//   - collections use a uniform {ok:true, count, items:[...]} shape (+ total/offset/limit)
//   - report identity is portal-derived & deterministic (symbol + date + rtype + title,
//     enforced by a unique index); the client never supplies an id, and the server-inferred
//     kind is NOT part of identity. Title always participates — a symbol-less thematic
//     report is told apart by it, and so are two topics sharing a subtype on one day.
//   - date is validated (YYYY-MM-DD); the as-of name snapshot is honored on every path

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/reportfield"
)

var reISODate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// validReportDate accepts only a zero-padded, real calendar date (YYYY-MM-DD).
func validReportDate(s string) bool {
	if !reISODate.MatchString(s) {
		return false
	}
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// v1ReportByPathID resolves a v1 report {id} path value to its stored report, scoped to sc.
// Returns nil if the value is not a positive integer or there is no report visible to sc — so a
// restricted cookie caller cannot read another OU's report by id enumeration (sc nil = machine/
// internal, unscoped).
func (s *Server) v1ReportByPathID(id string, sc *ownerScope) *Rep {
	rowid, err := strconv.ParseInt(id, 10, 64)
	if err != nil || rowid <= 0 {
		return nil
	}
	rep, _ := s.st.GetNew(rowid, sc)
	return rep
}

// recordV1Read logs a body served over the machine API.
//
// loadRep covers every path that serves a body to a person through the SPA; this covers the other
// door. It matters because it is not hypothetical: apiAppToken mints a `query` token to any
// non-restricted logged-in user, so every downloadable app reads reports through here, and those
// reads were invisible.
//
// The actor is the cookie user when there is one and empty for a token. The detail
// snapshots a persistent token label and records the API entry point.
func (s *Server) recordV1Read(r *http.Request, rep Rep) {
	s.recordChange(r, s.currentActiveUser(r), AuditReportRead, "report", strconv.FormatInt(rep.ID, 10),
		map[string]any{"symbol": rep.Symbol, "date": rep.Date, "title": rep.Title, "via": "api"})
}

// ingestInstant is the real time-of-day stamped onto a report's sent_at. It is a
// UTC RFC3339 instant, server-stamped by default so same-day reports always order
// correctly; a client-supplied `time` is honored only when it parses as a full
// RFC3339 instant (e.g. the utc from GET /api/v1/now), never the old date-only
// fallback. The instant is stored/returned in UTC and localized for display
// client-side; it never enters the report identity (symbol + date + subtype + title).
func ingestInstant(clientTime string) string {
	if t := strings.TrimSpace(clientTime); t != "" {
		if _, err := time.Parse(time.RFC3339, t); err == nil {
			return t
		}
	}
	return time.Now().UTC().Format(time.RFC3339)
}

// panelLocation resolves the configured panel timezone (meta['timezone']), falling
// back to the process/system zone when unset or unparseable. This is the business
// timezone: date-only values (report date, date=today, /now's date) resolve here,
// while instant timestamps travel as UTC and are localized for display client-side.
// panelToday is the civil date in the business timezone — the date reports are filed under and
// every day-boundary rule is measured against.
func (s *Server) panelToday() string {
	return time.Now().In(s.panelLocation()).Format("2006-01-02")
}

func (s *Server) panelLocation() *time.Location {
	name := s.st.GetSetting("timezone", "")
	if name == "" {
		return time.Local
	}
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	return time.Local
}

// GET /api/v1/now — the portal's authoritative clock. Returns a UTC instant plus the
// civil date/datetime in the panel timezone, so producers (e.g. Dify) anchor "today"
// to the portal instead of their own (possibly UTC) sandbox clock. scope query.
func (s *Server) v1Now(w http.ResponseWriter, r *http.Request) {
	if !s.v1CanRead(w, r) {
		return
	}
	loc := s.panelLocation()
	now := time.Now()
	writeJSON(w, map[string]any{
		"ok":       true,
		"utc":      now.UTC().Format(time.RFC3339),
		"date":     now.In(loc).Format("2006-01-02"),
		"datetime": now.In(loc).Format("2006-01-02 15:04:05"),
		"tz":       loc.String(),
	})
}

// rejectBlankSymbol guards the difference between an ABSENT symbol and a BLANK one, and
// returns the error message when the caller sent the latter. Absent means "any stock" — that
// is how thematic reports, which carry no code, are legitimately queried. Blank means the
// caller had a symbol, lost it, and does not know: silently dropping the condition turns
// "the previous 股权分析 of MY stock" into "the previous 股权分析 of ANY stock".
//
// That is not hypothetical. On 2026-07-16 a workflow's symbol resolved to "" upstream, this
// endpoint handed it a different company's report, and the model wrote an "incremental
// update" of that company under the caller's own run. Failing here costs one loud 400;
// answering costs a report about the wrong business.
func rejectBlankSymbol(q url.Values) string {
	if !q.Has("symbol") || strings.TrimSpace(q.Get("symbol")) != "" {
		return ""
	}
	return "symbol was sent but is blank — omit the parameter entirely to search every stock, " +
		"or pass a real code. A blank symbol usually means the caller lost it upstream."
}

// v1err writes a JSON error envelope with the given HTTP status and machine code.
func v1err(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]string{"code": code, "message": msg}})
}

// v1RepJSON shapes a report for v1 responses. name prefers the stored as-of snapshot,
// falling back to the current name only when no snapshot was recorded.
func (s *Server) v1RepJSON(r Rep, withBody bool) map[string]any {
	// "id" is the report's numeric row id — the one identifier every API speaks.
	m := map[string]any{
		"id": r.ID, "run_id": r.RunID, "symbol": r.Symbol,
		"name": firstNonEmpty(r.Name, s.names.Get(r.Symbol)),
		"date": r.Date, "time": r.Time, "kind": r.Kind, "subtype": r.RType, "title": r.Title, "source": r.Source,
		// version (ADR 0024) so a consumer can tell which written form it received, and label it.
		"version": r.Version,
	}
	if withBody {
		m["body_md"] = r.MD
	}
	return m
}

// v1IngestRequest is the decoded body of POST /api/v1/reports. It is a named type so a test can
// reflect its json tags against the documented IngestRequest schema: every field here that the spec
// omits is a wire field a producer may send and a machine consumer cannot discover
// (TestOpenAPIIngestRequestDocumentsEveryWireField).
type v1IngestRequest struct {
	RunID      string `json:"run_id"`
	OwnerToken string `json:"owner_token"` // signed OU-attribution token echoed from the run inputs (ADR 0022 R1)
	Symbol     string `json:"symbol"`
	Name       string `json:"name"`
	Date       string `json:"date"`
	Kind       string `json:"kind"`
	Subtype    string `json:"subtype"`
	RType      string `json:"rtype"`
	// Version (ADR 0024): which written form of this analysis the workflow just produced.
	// Omitted means the default version — exactly what every existing producer means today —
	// so a workflow that has never heard of versions keeps overwriting its own row in place.
	Version  string `json:"version"`
	Title    string `json:"title"`
	Source   string `json:"source"`
	Time     string `json:"time"`
	BodyMD   string `json:"body_md"`
	BodyHTML string `json:"body_html"`
	// Predictions (ADR 0029): the structured claims this report makes, projected from the
	// producer's code nodes. Kept raw rather than decoded, because the classifier has to see the
	// bytes — an object and a string are both valid JSON. A string holding an object (or "null") is
	// unwrapped by the classifier; any other string is the most likely producer bug (an unrendered
	// Dify template or an emptied parameter) and is refused as not_object.
	Predictions json.RawMessage      `json:"predictions"`
	Tracking    []v1TrackingItemWire `json:"tracking"`
	// Fields (ADR 0052): structured values by field key. A value that cannot be stored never fails
	// the ingest; it is listed in the response's fields_ignored instead.
	Fields json.RawMessage `json:"fields"` // kept raw: a malformed value is reported, never a failed ingest
}

// v1TrackingItemWire is one assumption/tracking item on the ingest body.
type v1TrackingItemWire struct {
	IType       string `json:"itype"`
	Content     string `json:"content"`
	Status      string `json:"status"`
	ReviewPoint string `json:"review_point"`
}

// POST /api/v1/reports — ingest (portal-derived identity, validated). scope ingest.
func (s *Server) v1Ingest(w http.ResponseWriter, r *http.Request) {
	if !s.tokenOK(r, "ingest") {
		v1err(w, http.StatusUnauthorized, "unauthorized", "missing or invalid ingest token")
		return
	}
	var in v1IngestRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&in); err != nil {
		v1err(w, http.StatusBadRequest, "bad_json", "request body is not valid JSON")
		return
	}
	// A symbol that is not a code is discarded rather than refused. Refusing would lose a finished
	// report behind a status nobody reads, which is why this endpoint accepts what it is given; but
	// storing it files the report under a company that does not exist. Dropping it leaves the report
	// where a thematic one already sits — with no holding — and says so in the response, because a
	// silently emptied field is how this went unnoticed. See normalizeSymbol.
	symbolRaw := strings.TrimSpace(in.Symbol)
	symbol, symbolDropped := normalizeSymbol(in.Symbol)
	in.Symbol = symbol
	in.Title = strings.TrimSpace(in.Title)
	if in.Symbol == "" && in.Title == "" {
		v1err(w, http.StatusBadRequest, "missing_param", "symbol or title is required")
		return
	}
	if !validReportDate(in.Date) {
		v1err(w, http.StatusBadRequest, "invalid_param", "date must be a valid YYYY-MM-DD")
		return
	}
	rtype := strings.TrimSpace(firstNonEmpty(in.Subtype, in.RType))
	if rtype == "" {
		v1err(w, http.StatusBadRequest, "missing_param", "subtype (or rtype) is required")
		return
	}
	// A report is a published document, not a draft placeholder. Normalize only
	// all-whitespace values so meaningful Markdown indentation and trailing spaces survive.
	// This also lets a whitespace-only Markdown field fall back to a valid legacy HTML body.
	if strings.TrimSpace(in.BodyMD) == "" {
		in.BodyMD = ""
	}
	if strings.TrimSpace(in.BodyHTML) == "" {
		in.BodyHTML = ""
	}
	if in.BodyMD == "" && in.BodyHTML == "" {
		v1err(w, http.StatusBadRequest, "missing_param", "body_md or body_html is required and must not be blank")
		return
	}
	// The manual version is reserved for what people write by hand (ADR 0026), and this refusal is
	// the whole of that reservation. Without it, "a workflow cannot overwrite your words" would be a
	// convention held up by nobody thinking to send that version name — and the failure mode is
	// silent: UpsertReport would find the identity, overwrite the body, and report success.
	if isManualVersion(in.Version) {
		v1err(w, http.StatusBadRequest, "invalid_param",
			"version \""+manualVersionName+"\" is reserved for hand-written reports and cannot be ingested")
		return
	}
	// The ledger's classification runs BEFORE RegisterType, and it is pure: no DB, no clock of its own.
	//
	// Order matters twice over. RegisterType below writes report_types, and a payload that turns out
	// to be unusable must not have caused a write; and the store's SQLite side is a single-connection
	// pool, so a classifier that reached for the store here would deadlock against the transaction it
	// is meant to precede. See forecast_ingest.go.
	//
	// The symbol it sees is the NORMALISED one, so a producer that sent " 600160 " is classified on
	// the value that will actually be stored and scored.
	// One instant decides both the frozen benchmark and the cohort: reading the clock twice could
	// cross a cohort boundary (or a scheduled change) between them.
	madeAt := time.Now().UTC()
	if s.forecastReceiptForTest != nil {
		madeAt = s.forecastReceiptForTest().UTC()
	}
	predSet, predClaims, predErrs := classifyPredictions(predInput{
		Raw:       in.Predictions,
		Rtype:     rtype,
		Symbol:    in.Symbol,
		MadeAt:    madeAt,
		BodySHA:   sha256Hex([]byte(in.BodyMD + "\x00" + in.BodyHTML)),
		BenchCode: s.st.ForecastBenchFor(shanghaiCohort(madeAt)),
	})
	kind := in.Kind
	if kind == "" {
		kind = s.st.TypeKind(rtype)
	}
	if kind == "" {
		kind = runKind([]string{rtype})
	}
	s.st.RegisterType(rtype, kind)
	// Freeze the as-of name onto this report row: an explicit payload name wins,
	// otherwise resolve the current live name (rename-safe; earlier reports keep theirs).
	name := cleanName(in.Name)
	if name == "" {
		name = s.names.Resolve(in.Symbol)
	}
	// Identity is resolved by the store's unique index (code-or-title + date + subtype + version),
	// so a re-ingest overwrites in place and hands back the same id, while a different version is a
	// row of its own rather than an overwrite of the analysis it was derived from.
	// The version the report will actually carry, not the one the payload happened to send. The
	// store resolves an empty version to the default, so reporting the raw field would describe the
	// report as version "" while the row says "default" — a difference a subscriber comparing this
	// event against a later read has no way to reconcile. Computed rather than re-resolved, because
	// resolveVersion also REGISTERS an unknown name and calling it twice for one ingest is a side
	// effect nobody asked for.
	version := strings.TrimSpace(in.Version)
	if version == "" {
		version = s.st.DefaultVersion()
	}
	sentFields, fieldsIgnored := reportfield.DecodeSent(in.Fields)
	fieldValues, ignoredValues := reportfield.ForIngest(s.st.ReportFields(), rtype, sentFields, in.BodyMD)
	fieldsIgnored = append(fieldsIgnored, ignoredValues...)
	id, created, err := s.st.UpsertReport(Rep{
		RunID: in.RunID, Symbol: in.Symbol, Name: name, Date: in.Date, Kind: kind,
		RType: rtype, Title: in.Title, Source: in.Source, Time: ingestInstant(in.Time),
		MD: in.BodyMD, HTML: htmlToStore(in.BodyMD, in.BodyHTML), Version: in.Version,
		Fields: reportfield.Encode(fieldValues),
	})
	if err != nil {
		log.Printf("v1 ingest db error: %v", err)
		v1err(w, http.StatusInternalServerError, "db_error", "database error")
		return
	}
	// created says whether this was a new report or an overwrite of an existing one — the identity
	// key upserts, so "the report changed and nobody knows when" is otherwise unanswerable.
	ingestAudit := map[string]any{
		"created": created, "symbol": in.Symbol, "date": in.Date, "subtype": rtype,
		"version": version, "run_id": in.RunID}
	if symbolDropped {
		// Keep what was sent: without it the audit trail shows a report that simply had no symbol,
		// which is indistinguishable from a thematic one and hides the producer that needs fixing.
		ingestAudit["symbol_raw"] = symbolRaw
	}
	s.recordChange(r, "", AuditReportIngest, "report", strconv.FormatInt(id, 10), ingestAudit)
	// Stamp the generating OU first-writer-wins from the signed owner_token (ADR 0022 R1). A missing
	// or invalid token leaves owner_group NULL (unattributed). Ownership is never taken from a plain
	// client-supplied field.
	// Attribution (ADR 0022 R1) and the requester's place on the report's viewer list (ADR 0024) are
	// both decided by the signed token, never by a client-supplied field. The viewer row is what
	// makes the report readable by the person who paid for it under per-person visibility; stamping
	// the OU alone would leave them unable to open their own result.
	// Decoded ONCE, before both users: the report's owner stamp and the set's frozen attribution
	// come from the same signed token (P38).
	claims, ownerOK := s.parseOwnerToken(in.OwnerToken)
	ou := claims.OU
	if ownerOK {
		if _, err := s.st.StampReportOwner(id, ou); err != nil {
			log.Printf("v1 ingest stamp owner id=%d ou=%d: %v", id, ou, err)
		}
		if err := s.recordRunRequester(id, in.Date, claims); err != nil {
			log.Printf("v1 ingest record viewer id=%d user=%q: %v", id, claims.User, err)
		}
	}
	if len(in.Tracking) > 0 {
		items := make([]TrackingItem, 0, len(in.Tracking))
		for _, t := range in.Tracking {
			items = append(items, TrackingItem{IType: t.IType, Content: t.Content, Status: t.Status, ReviewPoint: t.ReviewPoint})
		}
		s.st.SetTracking(id, in.Symbol, items)
	}
	// The ledger write. It is a transaction of its own (see forecast_store.go) and its failure is
	// reported in the response rather than as an HTTP error: the report is already stored, so a 5xx
	// would make the producer retry a whole run whose report exists, and the batch rule is that a
	// started run is never re-run. The coverage page is where a "store_failed" shows up instead.
	predStatus := ""
	if predSet != nil {
		predSet.Version, predSet.Title, predSet.ReportDate = version, in.Title, in.Date
		// Frozen attribution: the OU whose run produced the set, from the signed token only, written
		// once at insert and never updated afterwards (ADR 0039). No token, or a zero OU, leaves it
		// NULL — the set belongs to no OU's 'own' population.
		if ownerOK && ou != 0 && s.st.userGroupExists(ou) {
			// The token lives seven days; an OU deleted after the run was minted must not come back
			// as a dangling attribution (or, after an id reuse, as a new OU's).
			v := ou
			predSet.AttributedOU = &v
		}
		// Retried once, and then reported rather than raised. On SQLite a transient "database is
		// locked" is the common cause and a second attempt is cheap next to a lost set; if it still
		// fails, the response says store_failed and the ingest stays a success. Raising here would
		// make the producer retry a run whose report already exists, and a started run is never
		// re-run.
		predStatus = predSet.State
		_, _, first := s.st.InsertPredictionSet(id, predSet, predClaims)
		if first != nil {
			if _, _, again := s.st.InsertPredictionSet(id, predSet, predClaims); again != nil {
				predStatus = "store_failed"
				logPredictionsStoreFailed(id, again)
				s.recordChange(r, "", AuditPredictionsStoreFailed, "report", strconv.FormatInt(id, 10),
					map[string]any{"error": again.Error()})
				// The report exists and the set does not, and a started run is never re-run, so this
				// is the one ingest outcome a subscriber should alert on (P2).
				s.fireEvent(EventPredictionsStoreFailed, map[string]any{
					"report_id": id, "symbol": in.Symbol, "rtype": rtype,
					"made_at": predSet.MadeAt, "error": again.Error(),
				})
			}
		}
	}
	// A rejection is the producer's bug, and it is the only thing here that a person has to be told
	// about: the report reads normally, so nothing else would surface it. Audited (with the IP and
	// token the request arrived on) and broadcast, so a subscriber can alert on it.
	if predStatus == predStateRejected {
		details := make([]map[string]any, 0, len(predErrs))
		for _, e := range predErrs {
			details = append(details, map[string]any{"reason": e.Reason, "path": e.Path, "detail": e.Detail})
		}
		s.recordChange(r, "", AuditPredictionsRejected, "report", strconv.FormatInt(id, 10),
			map[string]any{"errors": details, "symbol": in.Symbol, "rtype": rtype})
		s.fireEvent(EventPredictionsRejected, map[string]any{
			"report_id": id, "symbol": in.Symbol, "rtype": rtype,
			"made_at": predSet.MadeAt, "errors": details,
		})
	}
	log.Printf("v1 ingest %s %s id=%d created=%v", in.Symbol, in.Date, id, created)
	// version and author are here so this payload and the hand-written one (announceReport) are the
	// same shape. author is empty for everything a workflow produced, which is the honest answer:
	// the byline exists only on reports a person wrote.
	s.fireEvent(EventReportIngested, map[string]any{
		"id": id, "symbol": in.Symbol, "name": name, "date": in.Date,
		"rtype": rtype, "kind": kind, "title": in.Title, "source": in.Source,
		"version": version, "author": "", "created": created,
	})
	// symbol is echoed as STORED, not as sent, so a caller can tell that its value was normalized or
	// discarded without going and reading the row back.
	out := map[string]any{"ok": true, "id": id, "created": created, "symbol": in.Symbol}
	// predictions_status is always present, including "none": a producer comparing a run's response
	// against what it sent needs a field that distinguishes "nothing was sent" from "the portal had
	// nowhere to put it". It is informational — the HTTP status is 200 whatever it says (ADR 0029
	// §5.5, D3: a payload the ledger cannot use never costs a report).
	out["predictions_status"] = predStatusValue(predStatus, predSet)
	// fields_ignored is present only when something was sent or extracted that could not be kept:
	// unlike predictions it has no "none", because a producer that sends no fields has nothing to
	// compare against (ADR 0052).
	if len(fieldsIgnored) > 0 {
		out["fields_ignored"] = fieldsIgnored
	}
	if predStatus == predStateRejected {
		errsOut := make([]map[string]any, 0, len(predErrs))
		for _, e := range predErrs {
			errsOut = append(errsOut, map[string]any{"reason": e.Reason, "path": e.Path, "detail": e.Detail})
		}
		out["predictions_errors"] = errsOut
	}
	if symbolDropped {
		out["note"] = "symbol " + strconv.Quote(symbolRaw) + " is not a 6-digit code and was dropped; the report is stored without one"
	}
	writeJSON(w, out)
}

// queryScope resolves the owner-scope for a canQuery-admitted v1 READ. canQuery admits BOTH a machine
// Bearer(query) token AND a browser cookie session, so a restricted external user's own cookie reaches
// these otherwise-"machine" endpoints — they MUST be scoped exactly like the cookie SPA API, or the
// whole P2 isolation is bypassable by hitting /api/v1 directly. A Bearer/machine caller has no session
// (currentActiveUser==""), so viewerScope returns nil and the machine surface stays byte-identical.
func (s *Server) queryScope(r *http.Request) *ownerScope {
	return s.viewerScope(s.currentActiveUser(r))
}

// v1CanRead is canQuery PLUS the forced-enrolment wall, with the v1 error envelope. Every v1 READ
// handler goes through it.
//
// canQuery admits a browser cookie, and /api/v1 is classed authBearer so it sits outside
// sessionRoutes() — which means the session policy that holds a mandated account at the wall until it
// binds a second factor did NOT cover these handlers. A cookie holder under a 2FA mandate but without a
// factor could read every report over /api/v1 while the SPA itself refused it (the same hole
// /api/symbols closes by gating explicitly). The gate is applied only when a COOKIE is what the caller
// used, exactly as /api/symbols does: a machine Bearer(query) token is not a reader to be held at an
// enrolment wall, and gating it would break Dify and the app bridge.
func (s *Server) v1CanRead(w http.ResponseWriter, r *http.Request) bool {
	if !s.canQuery(r) {
		v1err(w, http.StatusUnauthorized, "unauthorized", "missing or invalid query credentials")
		return false
	}
	u := s.currentActiveUser(r)
	if u == "" { // machine Bearer token: not a session, not gated
		return true
	}
	holds, err := s.enrolmentHolds(r, u)
	if err != nil {
		if s.refuseForecastReadOnBrokenTree(w, r, u) {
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

// GET /api/v1/reports — search. scope query.
func (s *Server) v1QueryReports(w http.ResponseWriter, r *http.Request) {
	if !s.v1CanRead(w, r) {
		return
	}
	q := r.URL.Query()
	symbol := strings.TrimSpace(q.Get("symbol"))
	if err := rejectBlankSymbol(q); err != "" {
		v1err(w, http.StatusBadRequest, "invalid_param", err)
		return
	}
	kw := strings.TrimSpace(q.Get("q"))
	runID := strings.TrimSpace(q.Get("run_id"))
	subtype := firstNonEmpty(strings.TrimSpace(q.Get("subtype")), strings.TrimSpace(q.Get("rtype")))
	// A query must be scoped by at least one selector so it can't scan the whole store.
	// symbol/q/run_id or any category/time filter all qualify — dedup tools legitimately
	// query by subtype alone for symbol-less reports (e.g. 行业分析 has no stock code), so
	// requiring specifically symbol/q/run_id wrongly 400s those (missing_param).
	scoped := symbol != "" || kw != "" || runID != "" || subtype != "" ||
		strings.TrimSpace(q.Get("kind")) != "" || strings.TrimSpace(q.Get("source")) != "" ||
		strings.TrimSpace(q.Get("date")) != "" || strings.TrimSpace(q.Get("since")) != "" ||
		strings.TrimSpace(q.Get("until")) != ""
	if !scoped {
		v1err(w, http.StatusBadRequest, "missing_param", "at least one filter is required (symbol, q, run_id, subtype, kind, source, or date)")
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	withBody := q.Get("with_body") == "1" || q.Get("with_body") == "true"
	since, until := q.Get("since"), q.Get("until")
	if d := strings.TrimSpace(q.Get("date")); d != "" {
		if d == "today" {
			d = time.Now().In(s.panelLocation()).Format("2006-01-02")
		}
		since, until = d, d
	}
	reps, total, err := s.st.QueryReports(ReportQuery{
		Symbol: symbol, Q: kw, Kind: q.Get("kind"), RType: subtype,
		Source: strings.TrimSpace(q.Get("source")), RunID: runID, Since: since, Until: until,
		Limit: limit, Offset: offset, WithBody: withBody,
	}, s.queryScope(r))
	if err != nil {
		log.Printf("v1 query db error: %v", err)
		v1err(w, http.StatusInternalServerError, "db_error", "database error")
		return
	}
	items := make([]map[string]any, 0, len(reps))
	for _, rp := range reps {
		items = append(items, s.v1RepJSON(rp, withBody))
	}
	// Only when bodies were actually served. A list of titles is a search; a list of bodies is a
	// read of each one, and the app bridge fetches exactly this way — so without these rows the
	// table's own claim ("who read this report") is false for every app.
	if withBody {
		for _, rp := range reps {
			s.recordV1Read(r, rp)
		}
	}
	writeJSON(w, map[string]any{"ok": true, "count": len(items), "total": total, "offset": offset, "limit": limit, "items": items})
}

// GET /api/v1/reports/{id} — single report with body. scope query.
func (s *Server) v1GetReport(w http.ResponseWriter, r *http.Request) {
	if !s.v1CanRead(w, r) {
		return
	}
	rep := s.v1ReportByPathID(r.PathValue("id"), s.queryScope(r))
	if rep == nil {
		v1err(w, http.StatusNotFound, "not_found", "no report with that id")
		return
	}
	s.recordV1Read(r, *rep)
	m := s.v1RepJSON(*rep, true)
	m["ok"] = true
	m["body_html"] = htmlOf(*rep)
	writeJSON(w, m)
}

// DELETE /api/v1/reports/{id} — retract a report (cascades tracking). scope ingest.
func (s *Server) v1DeleteReport(w http.ResponseWriter, r *http.Request) {
	if !s.tokenOK(r, "ingest") {
		v1err(w, http.StatusUnauthorized, "unauthorized", "missing or invalid ingest token")
		return
	}
	// The tracking cascade keys on report_id, so the id deletes both directly — no
	// lookup needed. A non-numeric id simply matches nothing (deleted=0, idempotent).
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, map[string]any{"ok": true, "deleted": 0})
		return
	}
	n, err := s.st.DeleteReport(id)
	if err != nil {
		log.Printf("v1 delete db error: %v", err)
		v1err(w, http.StatusInternalServerError, "db_error", "database error")
		return
	}
	// Only when something was actually removed: a repeat of an idempotent delete is not an event.
	// A deletion nobody can attribute is the worst case this table exists for.
	if n > 0 {
		s.recordChange(r, "", AuditReportDelete, "report", strconv.FormatInt(id, 10), nil)
	}
	writeJSON(w, map[string]any{"ok": true, "deleted": n})
}

// GET /api/v1/reports/manifest?symbol= — probe. scope query.
func (s *Server) v1Manifest(w http.ResponseWriter, r *http.Request) {
	if !s.v1CanRead(w, r) {
		return
	}
	symbol := strings.TrimSpace(r.URL.Query().Get("symbol"))
	if symbol == "" {
		v1err(w, http.StatusBadRequest, "missing_param", "symbol is required")
		return
	}
	m := s.st.Manifest(symbol, s.queryScope(r))
	m["ok"] = true
	m["name"] = s.names.Get(symbol)
	writeJSON(w, m)
}

// GET /api/v1/runs?symbol=&date= — report-group view. scope query.
func (s *Server) v1Runs(w http.ResponseWriter, r *http.Request) {
	if !s.v1CanRead(w, r) {
		return
	}
	symbol := strings.TrimSpace(r.URL.Query().Get("symbol"))
	if symbol == "" {
		v1err(w, http.StatusBadRequest, "missing_param", "symbol is required")
		return
	}
	runs := s.st.ListRuns(symbol, strings.TrimSpace(r.URL.Query().Get("date")), s.queryScope(r))
	items := make([]map[string]any, 0, len(runs))
	for _, rn := range runs {
		items = append(items, map[string]any{"symbol": rn.Symbol, "date": rn.Date, "kind": rn.Kind,
			"run_id": rn.RunID, "subtypes": rn.Subtypes, "count": rn.Count})
	}
	writeJSON(w, map[string]any{"ok": true, "symbol": symbol, "name": s.names.Get(symbol),
		"count": len(items), "has": len(items) > 0, "items": items})
}

// GET /api/v1/symbols?q=&limit= — stocks with reports. scope query.
func (s *Server) v1Symbols(w http.ResponseWriter, r *http.Request) {
	if !s.v1CanRead(w, r) {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	list := s.st.ListSymbols(strings.TrimSpace(q.Get("q")), limit, s.queryScope(r))
	items := make([]map[string]any, 0, len(list))
	for _, si := range list {
		name := si.Name
		if name == "" {
			name = s.names.Get(si.Symbol)
		}
		items = append(items, map[string]any{"symbol": si.Symbol, "name": name, "count": si.Count, "latest": si.Latest})
	}
	writeJSON(w, map[string]any{"ok": true, "count": len(items), "has": len(items) > 0, "items": items})
}

// GET /api/v1/tracking?symbol=&status=&limit= — assumption/tracking items. scope query.
func (s *Server) v1Tracking(w http.ResponseWriter, r *http.Request) {
	if !s.v1CanRead(w, r) {
		return
	}
	q := r.URL.Query()
	symbol := strings.TrimSpace(q.Get("symbol"))
	if symbol == "" {
		v1err(w, http.StatusBadRequest, "missing_param", "symbol is required")
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	items := s.st.QueryTracking(symbol, strings.TrimSpace(q.Get("status")), limit, s.queryScope(r))
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		out = append(out, map[string]any{"id": it.ID, "report_id": it.ReportID, "itype": it.IType,
			"content": it.Content, "status": it.Status, "review_point": it.ReviewPoint, "created_at": it.Created})
	}
	writeJSON(w, map[string]any{"ok": true, "symbol": symbol, "count": len(out), "has": len(out) > 0, "items": out})
}

// PATCH /api/v1/tracking/{id} — update one item's status/review_point. scope ingest.
func (s *Server) v1TrackingUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.tokenOK(r, "ingest") {
		v1err(w, http.StatusUnauthorized, "unauthorized", "missing or invalid ingest token")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		v1err(w, http.StatusBadRequest, "invalid_param", "id must be an integer")
		return
	}
	var in struct {
		Status      string `json:"status"`
		ReviewPoint string `json:"review_point"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in)
	if strings.TrimSpace(in.Status) == "" && strings.TrimSpace(in.ReviewPoint) == "" {
		v1err(w, http.StatusBadRequest, "missing_param", "status or review_point is required")
		return
	}
	ok, err := s.st.UpdateTrackingStatus(id, strings.TrimSpace(in.Status), strings.TrimSpace(in.ReviewPoint))
	if err != nil {
		log.Printf("v1 tracking update db error: %v", err)
		v1err(w, http.StatusInternalServerError, "db_error", "database error")
		return
	}
	if !ok {
		v1err(w, http.StatusNotFound, "not_found", "no tracking item with that id")
		return
	}
	writeJSON(w, map[string]any{"ok": true, "id": id, "status": in.Status})
}
