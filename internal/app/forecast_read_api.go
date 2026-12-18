package app

// The ledger's read routes (ADR 0029 §5, plan §4.1).
//
// Three routes over one store query:
//
//   GET /api/v1/reports/{id}/predictions   machine, per report
//   GET /api/v1/predictions                machine, by symbol and date range
//   GET /api/report/{id}/predictions       browser session, per report
//
// The browser route exists because the machine surface is not where a browser call belongs: /api/v1
// is classed authBearer, so it is outside sessionRoutes(). Its read handlers do admit a cookie
// session, and the forced-enrolment wall is applied explicitly (v1Need) rather
// than by the session policy — but the SPA still uses this route and never /api/v1.

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
)

type forecastPredictionView struct {
	scope        *ownerScope
	protected    bool
	reader       bool
	noMembership bool
	editions     bool
}

func (s *Server) forecastCookiePredictionView(w http.ResponseWriter, user string) (forecastPredictionView, bool) {
	d := s.forecastAccess(user)
	if s.forecastReaderStage(d) == "off" {
		// A reader whose scope is none is refused for that, whatever the stage; stage_off is the
		// refusal of a reader the scope would admit.
		reason := "stage_off"
		if d.Scope == scopeNone {
			reason = forecastRefusalReason(d)
		}
		s.noteForecastRefusal(reason)
		jsonErrorCode(w, http.StatusForbidden, "forecast_unavailable", "forecast access is unavailable")
		return forecastPredictionView{}, false
	}
	sc := s.viewerScope(user)
	view := forecastPredictionViewFor(d, sc)
	view.editions = true
	return view, true
}

func forecastPredictionViewFor(d forecastDecision, sc *ownerScope) forecastPredictionView {
	// A deletion or policy change between these reads must not turn an external decision into
	// nil scope (unrestricted). Match the external member drawer's fail-closed rule.
	if d.External && sc == nil {
		sc = &ownerScope{denyAll: true}
	}
	return forecastPredictionView{scope: sc, protected: d.External || sc != nil, reader: d.Reason != "admin", noMembership: d.Scope == scopeOwn}
}

// forecastV1PredictionView decides which view a v1 prediction read is answered with. The credential is
// resolved by the machine API's one entry point (v1Need), and the answer follows from who it is: a machine
// token reads the ledger whole (the documented machine contract, unscoped); a cookie session and an account
// token are answered with the account's own forecast decision and read scope, exactly as the browser route
// answers it. An app-bridge token on its own is refused without reading the ledger: its page's cookie is what
// names the account, as it always did, and without one there is none to stand for.
func (s *Server) forecastV1PredictionView(w http.ResponseWriter, r *http.Request) (forecastPredictionView, bool) {
	p, ok := s.v1Need(w, r, scopePredictionsRead)
	if !ok {
		return forecastPredictionView{}, false
	}
	switch p.kind {
	case credMachine:
		// Persistent machine reads retain their diagnostic contract.
		return forecastPredictionView{}, true
	case credSession, credAccount:
		return s.forecastCookiePredictionView(w, p.user)
	}
	if user := s.currentActiveUser(r); user != "" {
		return s.forecastCookiePredictionView(w, user)
	}
	s.noteForecastRefusal("bridge_token")
	jsonErrorCode(w, http.StatusForbidden, "forecast_unavailable", "forecast access is unavailable")
	return forecastPredictionView{}, false
}

func protectedPredictionSets(sets []PredictionSet, view forecastPredictionView) []PredictionSet {
	if !view.protected && !view.reader {
		return sets
	}
	out := make([]PredictionSet, 0, len(sets))
	for _, set := range sets {
		if set.State != predStateAccepted || view.protected && set.ReportID == nil {
			continue
		}
		set.Errors = nil
		if view.protected {
			set.Payload = ""
		}
		if view.protected || view.noMembership {
			set.Membership = ""
		}
		out = append(out, set)
	}
	return out
}

// v1ReportPredictions serves every set ever written for one report, oldest first.
func (s *Server) v1ReportPredictions(w http.ResponseWriter, r *http.Request) {
	view, ok := s.forecastV1PredictionView(w, r)
	if !ok {
		return
	}
	s.serveReportPredictionsView(w, r, view)
}

// apiReportPredictions is the browser twin of the route above, under the session class.
func (s *Server) apiReportPredictions(w http.ResponseWriter, r *http.Request, user string) {
	if view, ok := s.forecastCookiePredictionView(w, user); ok {
		s.serveReportPredictionsView(w, r, view)
	}
}

// serveReportPredictions is the one implementation both routes share, so a shape or a scope rule
// cannot apply to one credential and not the other.
func (s *Server) serveReportPredictions(w http.ResponseWriter, r *http.Request, sc *ownerScope) {
	s.serveReportPredictionsView(w, r, forecastPredictionView{scope: sc, protected: sc != nil})
}

func (s *Server) serveReportPredictionsView(w http.ResponseWriter, r *http.Request, view forecastPredictionView) {
	sc := view.scope
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		jsonErrorCode(w, http.StatusBadRequest, "invalid_param", "id must be a positive integer")
		return
	}
	sets, err := s.st.QueryPredictionSets(PredictionFilter{
		ReportID:       id,
		Limit:          200,
		IncludePayload: !view.protected && includePayload(r, sc),
		AcceptedOnly:   view.protected || view.reader,
		RequireReport:  view.protected,
	}, sc)
	if err != nil {
		jsonErrorCode(w, http.StatusInternalServerError, "db_error", "database error")
		return
	}
	// A report the caller cannot read answers 404, not an empty list: an empty list would say the
	// report exists and made no predictions, which is a different and false claim. It matches what
	// reading the report itself does.
	if len(sets) == 0 {
		if !s.canReadReport(id, sc) {
			jsonErrorCode(w, http.StatusNotFound, "not_found", "no such report")
			return
		}
	}
	identities, identityErr := s.st.reportPredictionIdentities(id, sc)
	membershipReady := sc == nil && !view.protected && !view.noMembership && identityErr == nil && s.st.annotateForecastReadMembership(identities) == nil
	display, counted := readPredictionIDs(identities)
	selected, selectionErr := s.st.includeSelectedPredictionSets(id, sets, display, counted, !view.protected && includePayload(r, sc), sc)
	if selectionErr == nil {
		sets = selected
	}
	if membershipReady {
		statuses := make(map[int64]string, len(identities))
		for _, set := range identities {
			statuses[set.ID] = set.Membership
		}
		for i := range sets {
			sets[i].Membership = statuses[sets[i].ID]
		}
	}
	s.annotateReadPhases(sets, s.forecastNow())
	sets = protectedPredictionSets(sets, view)
	// Oldest first here, unlike the list route: a report is read in the order it was written, and its
	// revisions only make sense against the set they revised.
	reverseSets(sets)
	out := map[string]any{"ok": true, "sets": sets, "settlement_paused": s.forecastSettlementPaused()}
	if view.editions {
		if covered, known := s.reportCovered(id, sc); known {
			out["covered"] = covered
		}
	}
	if identityErr == nil && selectionErr == nil {
		out["display_set_id"] = display
	}
	if membershipReady && selectionErr == nil {
		out["counted_set_id"] = counted
	}
	if view.editions && identityErr == nil && selectionErr == nil {
		s.addReadingEditionLinks(out, id, identities, display, counted, membershipReady, view)
	}
	writeJSON(w, out)
}

// v1QueryPredictions serves sets by symbol and date range, newest first.
func (s *Server) v1QueryPredictions(w http.ResponseWriter, r *http.Request) {
	view, ok := s.forecastV1PredictionView(w, r)
	if !ok {
		return
	}
	s.serveQueryPredictionsView(w, r, view)
}

// apiQueryPredictions is the browser twin, for the reading page's "other predictions of this
// stock" list. The SPA never calls /api/v1: that machine surface is classed authBearer, and the SPA
// route is separately scope- and enrolment-gated with the session it already carries.
func (s *Server) apiQueryPredictions(w http.ResponseWriter, r *http.Request, user string) {
	if view, ok := s.forecastCookiePredictionView(w, user); ok {
		s.serveQueryPredictionsView(w, r, view)
	}
}

func (s *Server) serveQueryPredictions(w http.ResponseWriter, r *http.Request, sc *ownerScope) {
	s.serveQueryPredictionsView(w, r, forecastPredictionView{scope: sc, protected: sc != nil})
}

func (s *Server) serveQueryPredictionsView(w http.ResponseWriter, r *http.Request, view forecastPredictionView) {
	sc := view.scope
	q := r.URL.Query()
	f := PredictionFilter{
		Symbol:        strings.TrimSpace(q.Get("symbol")),
		RType:         strings.TrimSpace(firstNonEmpty(q.Get("rtype"), q.Get("subtype"))),
		From:          strings.TrimSpace(q.Get("from")),
		To:            strings.TrimSpace(q.Get("to")),
		AcceptedOnly:  view.protected || view.reader,
		RequireReport: view.protected,
	}
	if f.Symbol == "" {
		v1err(w, http.StatusBadRequest, "missing_param", "symbol is required")
		return
	}
	if f.From != "" && !validReportDate(f.From) {
		v1err(w, http.StatusBadRequest, "invalid_param", "from must be a valid YYYY-MM-DD")
		return
	}
	if f.To != "" && !validReportDate(f.To) {
		v1err(w, http.StatusBadRequest, "invalid_param", "to must be a valid YYYY-MM-DD")
		return
	}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	f.IncludePayload = !view.protected && includePayload(r, sc)
	sets, err := s.st.QueryPredictionSets(f, sc)
	if err != nil {
		v1err(w, http.StatusInternalServerError, "db_error", "database error")
		return
	}
	s.annotateReadPhases(sets, s.forecastNow())
	if sc == nil && !view.protected && !view.noMembership {
		_ = s.st.annotateForecastReadMembership(sets)
	}
	sets = protectedPredictionSets(sets, view)
	writeJSON(w, map[string]any{"ok": true, "sets": sets, "settlement_paused": s.forecastSettlementPaused()})
}

func (s *Server) forecastSettlementPaused() bool {
	return forecastMode(s.st.GetSetting(setForecastAuto, forecastModeOff)) != forecastModeOn
}

// canReadReport reports whether the caller may read this report at all. Used only to choose between
// "no such report" and "a report with no predictions" on the per-report route.
func (s *Server) canReadReport(id int64, sc *ownerScope) bool {
	where := []string{"id = ?"}
	args := []any{id}
	if frag, fargs := sc.where(""); frag != "" {
		where = append(where, frag)
		args = append(args, fargs...)
	}
	var n int
	if err := s.st.queryRow("SELECT COUNT(*) FROM reports WHERE "+strings.Join(where, " AND "), args...).Scan(&n); err != nil {
		return false // unreadable is unreadable; a query failure must not grant access
	}
	return n > 0
}

// reportCovered reports whether the ledger covers this report's type (predictionCovered). The reading
// card needs it to tell a covered report that made no forecast, which earns the explicit empty
// state, from a report type forecast verification never applies to, which earns nothing at all.
// known is false when the type cannot be read for this caller; the field is then omitted rather
// than guessed, and the caller keeps showing the card.
func (s *Server) reportCovered(id int64, sc *ownerScope) (covered, known bool) {
	q := "SELECT rtype FROM reports WHERE id = ?"
	args := []any{id}
	if frag, fargs := sc.where(""); frag != "" {
		q += " AND " + frag
		args = append(args, fargs...)
	}
	var rtype sql.NullString
	if err := s.st.queryRow(q, args...).Scan(&rtype); err != nil {
		return false, false
	}
	return predictionCovered(rtype.String), true
}

func reverseSets(sets []PredictionSet) {
	for i, j := 0, len(sets)-1; i < j; i, j = i+1, j-1 {
		sets[i], sets[j] = sets[j], sets[i]
	}
}

// includePayload answers whether the verbatim predictions JSON may be returned. It is a diagnostic
// for an unrestricted caller; a scoped reader gets every scored field without the producer's raw
// contract, which is not theirs to read (C5).
func includePayload(r *http.Request, sc *ownerScope) bool {
	return r.URL.Query().Get("include") == "payload" && sc == nil
}
