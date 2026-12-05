package app

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The administrator's share console API (ADR 0049, "API" and "Admin console"). Every route here is
// registered through s.admin, so a signed-in non-administrator is answered 403 and a caller with no
// session 401. No response carries a token or its hash: the store never hands a hash out and the row
// types here have no field for one.

// shareOURef names the unit a sharer sits in.
type shareOURef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// shareAdminRow is the reader list's row plus who made the link and where they sit. title is shown to an
// administrator whenever the report exists: the administrator's own read is not the sharer's.
type shareAdminRow struct {
	shareRow
	CreatedBy    string      `json:"created_by"`
	Sharer       string      `json:"sharer"`
	OU           *shareOURef `json:"ou"`
	Symbol       string      `json:"symbol"`
	VersionLabel string      `json:"version_label"`
	// Reason says which rule fails now for a withdrawn link, so the drawer can state it in words.
	Reason string `json:"reason,omitempty"`
}

// shareAdminRows builds rows for a batch of links, resolving each sharer's policy and scope once.
func (s *Server) shareAdminRows(recs []shareAdminRec) []shareAdminRow {
	shares := make([]Share, len(recs))
	for i := range recs {
		shares[i] = recs[i].Share
	}
	evals := s.shareEvaluate(shares, s.shareNow(), "")
	labels := map[string]string{}
	for _, v := range s.st.Versions() {
		labels[v.Name] = v.Label
	}
	var snap ouPolicySnapshot
	haveSnap := false
	if sn, err := s.st.loadOUPolicySnapshotFrom(s.st.db); err == nil {
		snap, haveSnap = sn, true
	}
	out := make([]shareAdminRow, 0, len(recs))
	for i := range recs {
		ev := evals[i]
		row := shareAdminRow{shareRow: s.shareRowOf(&shares[i], ev), CreatedBy: shares[i].CreatedBy,
			Sharer: recs[i].SharerName, Symbol: ev.Info.Symbol, Reason: ev.Reason}
		if row.Sharer == "" {
			row.Sharer = shares[i].CreatedBy
		}
		if ev.Exists {
			t := ev.Info.Title
			row.Title = &t
			row.VersionLabel = ev.Info.Version
			if l := labels[ev.Info.Version]; l != "" {
				row.VersionLabel = l
			}
		}
		if haveSnap {
			ou := recs[i].GroupID
			if ou == 0 {
				ou = snap.graph.defaultID
			}
			if n, ok := snap.graph.nodes[ou]; ok {
				row.OU = &shareOURef{ID: ou, Name: n.name}
			}
		}
		out = append(out, row)
	}
	return out
}

// adminShare finds the link addressed by the path, or answers 404.
func (s *Server) adminShare(w http.ResponseWriter, r *http.Request) *Share {
	id := pathID(r, "id")
	sh, err := s.st.ShareByID(id)
	if id <= 0 || err != nil {
		if err != nil && !errors.Is(err, errShareNotFound) {
			log.Printf("share %d: %v", id, err)
		}
		shareNotFound(w)
		return nil
	}
	return sh
}

// writeAdminShare answers one link in the console's row shape.
func (s *Server) writeAdminShare(w http.ResponseWriter, id int64) {
	recs, _, err := s.st.ListSharesAdmin(shareAdminFilter{ID: id, PageSize: 1}, s.shareNow())
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	for _, rec := range recs {
		if rec.ID == id {
			writeJSON(w, s.shareAdminRows([]shareAdminRec{rec})[0])
			return
		}
	}
	shareNotFound(w)
}

// panelDayRange converts an inclusive pair of panel-timezone civil dates to the UTC instants that bound
// it: from at the start of its day, to at the start of the day after. Either may be empty.
func (s *Server) panelDayRange(from, to string) (lo, hi string, ok bool) {
	loc := s.panelLocation()
	if from != "" {
		t, err := time.ParseInLocation("2006-01-02", from, loc)
		if err != nil {
			return "", "", false
		}
		lo = shareInstant(t)
	}
	if to != "" {
		t, err := time.ParseInLocation("2006-01-02", to, loc)
		if err != nil {
			return "", "", false
		}
		hi = shareInstant(t.AddDate(0, 0, 1))
	}
	return lo, hi, true
}

func parseShareAdminFilter(s *Server, r *http.Request) (shareAdminFilter, string) {
	q := r.URL.Query()
	f := shareAdminFilter{Q: strings.TrimSpace(q.Get("q")), State: q.Get("state"), Sharer: strings.TrimSpace(q.Get("sharer")),
		Passcode: q.Get("passcode"), Opened: q.Get("opened"), Sort: q.Get("sort")}
	switch f.State {
	case "", "live", "ended", "all":
	default:
		return f, "state"
	}
	switch f.Passcode {
	case "", "yes", "no":
	default:
		return f, "passcode"
	}
	switch f.Opened {
	case "", "never", "yes":
	default:
		return f, "opened"
	}
	if _, ok := shareOrderBy(f.Sort); !ok {
		return f, "sort"
	}
	switch q.Get("no_expiry") {
	case "", "0":
	case "1", "true":
		f.NoExpiry = true
	default:
		return f, "no_expiry"
	}
	if v := q.Get("report_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			return f, "report_id"
		}
		f.ReportID = id
	}
	var ok bool
	if f.CreatedFrom, f.CreatedTo, ok = s.panelDayRange(q.Get("created_from"), q.Get("created_to")); !ok {
		return f, "created"
	}
	if f.ExpiresFrom, f.ExpiresTo, ok = s.panelDayRange(q.Get("expires_from"), q.Get("expires_to")); !ok {
		return f, "expires"
	}
	if f.OpenedFrom, f.OpenedTo, ok = s.panelDayRange(q.Get("opened_from"), q.Get("opened_to")); !ok {
		return f, "opened_range"
	}
	f.Page, _ = strconv.Atoi(q.Get("page"))
	f.PageSize, _ = strconv.Atoi(q.Get("page_size"))
	if f.PageSize < 1 {
		f.PageSize = 50
	}
	f.PageSize = min(f.PageSize, 200)
	return f, ""
}

// GET /api/admin/shares
func (s *Server) apiAdminShareList(w http.ResponseWriter, r *http.Request, _ string) {
	f, bad := parseShareAdminFilter(s, r)
	if bad != "" {
		shareRefusal(w, http.StatusBadRequest, "bad_request", map[string]any{"field": bad})
		return
	}
	if v := strings.TrimSpace(r.URL.Query().Get("ou")); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		snap, serr := s.st.loadOUPolicySnapshotFrom(s.st.db)
		if serr != nil {
			jsonError(w, http.StatusInternalServerError, "database error")
			return
		}
		if _, ok := snap.graph.nodes[id]; err != nil || !ok {
			shareRefusal(w, http.StatusNotFound, "ou_not_found", nil)
			return
		}
		// The unit and its descendants, and nothing else. A tree that cannot be walked answers an error
		// rather than a list that silently leaves a branch out.
		sub, err := snap.graph.subtree(id)
		if err != nil {
			log.Printf("share list: ou %d: %v", id, err)
			jsonError(w, http.StatusInternalServerError, "database error")
			return
		}
		f.OUFilter, f.OUs = true, sub
		for _, n := range sub {
			f.WithUnassigned = f.WithUnassigned || n == snap.graph.defaultID
		}
	}
	recs, total, err := s.st.ListSharesAdmin(f, s.shareNow())
	if err != nil {
		log.Printf("share list: %v", err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	page := f.Page
	if page < 1 {
		page = 1
	}
	writeJSON(w, map[string]any{"shares": s.shareAdminRows(recs), "total": total, "page": page, "page_size": f.PageSize})
}

// GET /api/admin/shares/{id}
func (s *Server) apiAdminShareGet(w http.ResponseWriter, r *http.Request, _ string) {
	if sh := s.adminShare(w, r); sh != nil {
		s.writeAdminShare(w, sh.ID)
	}
}

// GET /api/admin/shares/{id}/history
//
// The link's audit rows, newest first, read by target type and id: the id alone would also match a
// group or a token with the same number. It answers for a link whose row is gone too, because the
// audit rows are the record of what happened to it.
func (s *Server) apiAdminShareHistory(w http.ResponseWriter, r *http.Request, _ string) {
	id := pathID(r, "id")
	if id <= 0 {
		shareNotFound(w)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 500 {
		limit = 200
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	rows, total := s.st.ListAudit(AuditFilter{TargetType: "share", TargetID: itoa64(id), Limit: limit, Offset: offset})
	for i := range rows {
		if loc := s.geo.Lookup(rows[i].IP); !loc.Empty() {
			rows[i].Geo = &loc
		}
	}
	writeJSON(w, map[string]any{"items": rows, "total": total, "timezone": s.st.GetSetting("timezone", "")})
}

// PATCH /api/admin/shares/{id}
func (s *Server) apiAdminShareEdit(w http.ResponseWriter, r *http.Request, user string) {
	sh := s.adminShare(w, r)
	if sh == nil {
		return
	}
	var in shareEditRequest
	if err := readJSON(r, &in); err != nil {
		shareRefusal(w, http.StatusBadRequest, "bad_request", nil)
		return
	}
	if sh.RevokedAt != nil {
		shareRefusal(w, http.StatusConflict, "share_revoked", nil)
		return
	}
	// An administrator is bounded by the portal ceiling alone.
	plan, ok := planShareEdit(w, in, s.shareCeilingDays(), s.shareNow())
	if !ok || !s.applyShareEdit(w, r, user, "admin", sh, plan, false) {
		return
	}
	s.writeAdminShare(w, sh.ID)
}

// POST /api/admin/shares/{id}/revoke
func (s *Server) apiAdminShareRevoke(w http.ResponseWriter, r *http.Request, user string) {
	sh := s.adminShare(w, r)
	if sh == nil {
		return
	}
	if _, err := s.revokeOne(r, user, "admin", sh); err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	s.writeAdminShare(w, sh.ID)
}

// auditShareDelete records a removed row with what is needed to identify it after it is gone.
func (s *Server) auditShareDelete(r *http.Request, actor string, sh *Share, state string) {
	s.recordChange(r, actor, AuditShareDelete, "share", itoa64(sh.ID), map[string]any{
		"report_id": sh.ResourceID, "created_by": sh.CreatedBy, "state": state})
}

// DELETE /api/admin/shares/{id}
//
// Ended links only: stopping a link has one way, revoking. A live link answers 409 share_live.
func (s *Server) apiAdminShareDelete(w http.ResponseWriter, r *http.Request, user string) {
	sh := s.adminShare(w, r)
	if sh == nil {
		return
	}
	state := shareStateOf(sh, s.shareNow())
	switch _, err := s.st.DeleteShares([]int64{sh.ID}, s.shareNow()); {
	case errors.Is(err, errShareLive):
		shareRefusal(w, http.StatusConflict, "share_live", nil)
		return
	case errors.Is(err, errShareNotFound):
		shareNotFound(w)
		return
	case err != nil:
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	s.shareState().guard.forget(sh.ID)
	s.auditShareDelete(r, user, sh, state)
	writeJSON(w, okJSON)
}

// POST /api/admin/shares/bulk {action: "revoke" | "delete", ids: [...]}
//
// At most 500 ids, one transaction, one audit row per changed link. An id with no row answers 404 and
// changes nothing. A revoke skips links that have already ended and counts them in skipped; a delete
// containing a live link answers 409 and changes nothing.
func (s *Server) apiAdminShareBulk(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Action string  `json:"action"`
		IDs    []int64 `json:"ids"`
	}
	if err := readJSONLimit(r, &in, 256<<10); err != nil || (in.Action != "revoke" && in.Action != "delete") || len(in.IDs) == 0 {
		shareRefusal(w, http.StatusBadRequest, "bad_request", nil)
		return
	}
	if len(in.IDs) > shareBulkMax {
		shareRefusal(w, http.StatusBadRequest, "bulk_too_large", map[string]any{"limit": shareBulkMax})
		return
	}
	ids := uniqueShareIDs(in.IDs)
	now := s.shareNow()
	switch in.Action {
	case "revoke":
		changed, skipped, err := s.st.RevokeShares(ids, now)
		switch {
		case errors.Is(err, errShareNotFound):
			shareNotFound(w)
			return
		case err != nil:
			jsonError(w, http.StatusInternalServerError, "database error")
			return
		}
		s.shareState().guard.forget(changed...)
		for _, id := range changed {
			s.recordChange(r, user, AuditShareRevoke, "share", itoa64(id), map[string]any{"by": "admin"})
		}
		writeJSON(w, map[string]any{"changed": len(changed), "skipped": skipped})
	case "delete":
		// What identifies a row after it is gone is read first; the delete itself re-checks that every
		// link has ended, in its own transaction.
		var rows []Share
		for _, id := range ids {
			sh, err := s.st.ShareByID(id)
			if errors.Is(err, errShareNotFound) {
				shareNotFound(w)
				return
			}
			if err != nil {
				jsonError(w, http.StatusInternalServerError, "database error")
				return
			}
			rows = append(rows, *sh)
		}
		n, err := s.st.DeleteShares(ids, now)
		switch {
		case errors.Is(err, errShareLive):
			shareRefusal(w, http.StatusConflict, "share_live", nil)
			return
		case errors.Is(err, errShareNotFound):
			shareNotFound(w)
			return
		case err != nil:
			jsonError(w, http.StatusInternalServerError, "database error")
			return
		}
		s.shareState().guard.forget(ids...)
		for i := range rows {
			s.auditShareDelete(r, user, &rows[i], shareStateOf(&rows[i], now))
		}
		writeJSON(w, map[string]any{"changed": n, "skipped": 0})
	}
}
