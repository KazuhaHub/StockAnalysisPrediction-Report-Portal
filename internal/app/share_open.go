package app

import (
	"log"
	"net/http"
	"strconv"
	"time"
)

// POST /api/share/open (ADR 0049): the one endpoint that serves a report to someone with no account.
//
// It reads no session cookie and no Bearer token (nothing here touches the request's credentials, and
// it is registered as a public route), so the answer is the same for a signed-in and an anonymous
// caller. Every response carries Cache-Control: no-store. Every failure of the five rules, and every
// error while evaluating them, answers one body, so an unknown token, an expired link, a revoked link
// and a withdrawn link are indistinguishable from outside whether or not the link has a passcode.

// shareUnavailable is the uniform refusal.
func shareUnavailable(w http.ResponseWriter) {
	shareRefusal(w, http.StatusNotFound, "share_unavailable", nil)
}

func shareRetryAfter(w http.ResponseWriter, d time.Duration) {
	secs := int((d + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
}

// shareOpenRequest is the closed body: the token, and the passcode when the link has one.
type shareOpenRequest struct {
	Token    string  `json:"token"`
	Passcode *string `json:"passcode"`
}

// apiShareOpen runs the order of checks of ADR 0049 exactly:
//
//  1. per-address damping, using the existing rateLimiter (flood damping only; nothing below relies on it)
//  2. token lookup: SHA-256 of the token, one indexed read; no row is a 404
//  3. the per-link open budget, counted before the rules because rule 5 resolves the sharer's scope in a
//     read transaction over the OU tree, and that work must not be available without a ceiling
//  4. rules 1 to 5, any failure a 404
//  5. the passcode, when the link has one: locked, then the verification budget, then absent, then bcrypt
//  6. serve, count the view, audit
func (s *Server) apiShareOpen(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rt := s.shareState()
	now := s.shareNow()

	// 1. Per-address damping. An IPv6 address counts by its /64.
	addr := shareAddrKey(clientIP(r, s.trustedNets))
	if !rt.openRate.allow(addr, s.shareLimit(setShareOpenPerIPMin), time.Minute, now) {
		shareRetryAfter(w, time.Minute)
		shareRefusal(w, http.StatusTooManyRequests, "rate_limited", nil)
		return
	}

	// 2. Token lookup. A body that is not the closed shape, or a token that is not one this portal could
	// have issued, names no link and costs neither a hash nor a read.
	var in shareOpenRequest
	if err := readJSONLimit(r, &in, 4<<10); err != nil || !validShareTokenShape(in.Token) {
		shareUnavailable(w)
		return
	}
	sh, err := s.st.ShareByTokenHash(shareTokenHash(in.Token))
	if err != nil {
		if err != errShareNotFound {
			log.Printf("share open: lookup: %v", err)
		}
		shareUnavailable(w)
		return
	}

	// 3. The per-link budget. The guard entry exists only because a row was found.
	if !rt.guard.allowOpen(sh.ID, s.shareLimit(setShareOpenPerLinkMin)) {
		shareRetryAfter(w, time.Minute)
		shareRefusal(w, http.StatusTooManyRequests, "rate_limited", nil)
		return
	}

	// 4. Rules 1 to 5.
	rep, sharer := s.shareServable(sh, now)
	if rep == nil {
		if !shareLiveAt(sh, now) {
			rt.guard.forget(sh.ID) // a link that has ended keeps no state
		}
		shareUnavailable(w)
		return
	}

	// 5. The passcode.
	if sh.PasscodeHash != nil {
		if locked, remaining := rt.guard.locked(sh.ID); locked {
			shareRetryAfter(w, remaining)
			shareRefusal(w, http.StatusTooManyRequests, "passcode_locked", nil)
			return
		}
		if !rt.guard.allowVerify(sh.ID) {
			shareRetryAfter(w, time.Minute)
			shareRefusal(w, http.StatusTooManyRequests, "rate_limited", nil)
			return
		}
		if in.Passcode == nil || *in.Passcode == "" {
			shareRefusal(w, http.StatusUnauthorized, "passcode_required", nil)
			return
		}
		// bcrypt is reached only here: a valid token, a servable link, not locked, inside the budget.
		// A value over bcrypt's input limit cannot be the passcode and is not hashed.
		match := len(*in.Passcode) <= sharePasscodeMaxBytes &&
			rt.compare([]byte(*sh.PasscodeHash), []byte(*in.Passcode)) == nil
		if !match {
			window := time.Duration(s.shareLimit(setSharePasscodeLockMin)) * time.Minute
			if rt.guard.fail(sh.ID, s.shareLimit(setSharePasscodeFailMax), window) &&
				rt.guard.auditLockOnce(sh.ID, s.sharePanelDay(now)) {
				s.st.WriteAudit(AuditEntry{Action: AuditShareLock, TargetType: "share", TargetID: itoa64(sh.ID),
					Detail: auditJSON(map[string]any{"report_id": sh.ResourceID}), IP: s.auditIP(r)})
			}
			shareRefusal(w, http.StatusUnauthorized, "passcode_invalid", nil)
			return
		}
	}

	// 6. Serve. A failure to count the view does not stop the read, as an audit failure never does.
	if err := s.st.RecordShareOpen(sh.ID, now); err != nil {
		log.Printf("share open: count view of %d: %v", sh.ID, err)
	}
	if write, overflow := rt.guard.auditRead(sh.ID, addr, s.sharePanelDay(now)); write {
		detail := map[string]any{"report_id": sh.ResourceID}
		if overflow {
			detail = map[string]any{"overflow": true}
		}
		s.st.WriteAudit(AuditEntry{Action: AuditShareRead, TargetType: "share", TargetID: itoa64(sh.ID),
			Detail: auditJSON(detail), IP: s.auditIP(r)})
	}
	label := rep.Version
	if v, ok := s.st.Version(rep.Version); ok && v.Label != "" {
		label = v.Label
	}
	name := rep.Name
	if name == "" && s.names != nil {
		name = s.names.Get(rep.Symbol)
	}
	// The closed list of fields. A test pins the key set, so adding one is a decision, not an accident.
	var expires any
	if sh.ExpiresAt != nil {
		expires = *sh.ExpiresAt
	}
	writeJSON(w, map[string]any{
		"title": rep.Title, "symbol": rep.Symbol, "name": name, "date": rep.Date, "version_label": label,
		"body": rep.MD, "shared_by": sharer.display, "expires_at": expires, "share_id": sh.ID,
	})
}

// shareServable evaluates rules 1 to 5 for one link and returns the report when all hold. nil means
// unavailable, for any reason and for any error: nothing is served on a failure to decide.
//
// The cheap rules come first and the OU work last, which is the order that keeps the expensive part
// behind the per-link budget and behind every failure that needs no read of the tree.
func (s *Server) shareServable(sh *Share, now time.Time) (*Rep, *shareSharer) {
	// Rule 1 (and the closed enum of what a link may point at).
	if !sh.ResourceType.valid() || !shareLiveAt(sh, now) {
		return nil, nil
	}
	// Rules 3 and 4.
	sharer := s.loadSharer(sh.CreatedBy)
	if sharer.reason != "" {
		return nil, nil
	}
	// Rule 5, then rule 2 on the report that scope lets through. A scope that cannot be read denies.
	s.loadScope(sharer)
	if sharer.err != nil {
		return nil, nil
	}
	rep, err := s.st.GetNew(sh.ResourceID, sharer.scope)
	if err != nil {
		log.Printf("share open: read report %d: %v", sh.ResourceID, err)
		return nil, nil
	}
	if rep == nil || isInternalReport(*rep) {
		return nil, nil
	}
	return rep, sharer
}

// sharePanelDay is the civil day in the panel timezone that the per-day audit rules count in.
func (s *Server) sharePanelDay(now time.Time) string {
	return now.In(s.panelLocation()).Format("2006-01-02")
}
