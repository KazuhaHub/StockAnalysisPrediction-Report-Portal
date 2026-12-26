package app

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Report share links, reader side (ADR 0049): cookie session, own links only. The rule a link is served
// under lives in share_open.go; the administrator's surface in share_admin_api.go.

// The states of a link as the lists show them. withdrawn is computed: the link is neither expired nor
// revoked, but rules 2 to 5 of the open order fail now, so it would answer 404.
const (
	shareStateLive      = "live"
	shareStateExpired   = "expired"
	shareStateRevoked   = "revoked"
	shareStateWithdrawn = "withdrawn"
)

// The reasons a live link is unavailable, in the words an administrator's drawer needs. They never
// reach the public endpoint, which answers one body for all of them.
const (
	shareReasonAccountMissing  = "account_missing"
	shareReasonAccountDisabled = "account_disabled"
	shareReasonAccountExpired  = "account_expired"
	shareReasonNotAllowed      = "sharing_not_allowed"
	shareReasonReportMissing   = "report_missing"
	shareReasonReportInternal  = "report_internal"
	shareReasonReportDenied    = "report_not_readable"
	shareReasonEvaluation      = "evaluation_error"
)

// shareRefusal answers a share error: {"error": code, "code": code} plus the limit fields, so the SPA can
// translate it (ADR 0049, "API").
func shareRefusal(w http.ResponseWriter, status int, code string, extra map[string]any) {
	body := map[string]any{"error": code, "code": code}
	for k, v := range extra {
		body[k] = v
	}
	writeJSONStatus(w, status, body)
}

func shareNotFound(w http.ResponseWriter) {
	shareRefusal(w, http.StatusNotFound, "not_found", nil)
}

// newShareToken is 32 bytes from crypto/rand as base64url without padding (43 characters), and the hex
// SHA-256 of it, which is all the database ever holds.
func newShareToken() (token, hash string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, shareTokenHash(token), nil
}

func shareTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// validShareTokenShape is the form newShareToken produces. A presented token of any other shape cannot
// name a link, and is refused without a hash or a read.
func validShareTokenShape(t string) bool {
	if len(t) != 43 {
		return false
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// validSharePasscode: 6 to 72 bytes. The bound is bcrypt's input limit, stated in bytes because a
// passcode may not be ASCII.
func validSharePasscode(p string) bool {
	return len(p) >= sharePasscodeMinBytes && len(p) <= sharePasscodeMaxBytes
}

func hashSharePasscode(p string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(p), 12)
	return string(h), err
}

// ---------- policy ----------

// sharePolicy is an account's resolved share policy. MaxDays is the effective maximum lifetime after the
// portal ceiling, -1 for no limit.
type sharePolicy struct {
	Allowed bool
	MaxDays int
}

// sharePolicyFor resolves the policy for an account from one OU snapshot, as readerExportPolicy does.
// An administrator is not governed by share_allowed and is bounded by the portal ceiling alone. An
// account that is missing or inactive is not allowed. An error means the policy could not be read, and
// every caller treats it as "not allowed".
func (s *Server) sharePolicyFor(user string) (sharePolicy, error) {
	sub, snap, err := s.st.loadOUPolicySubject(user)
	if errors.Is(err, sql.ErrNoRows) {
		return sharePolicy{MaxDays: 1}, nil
	}
	if err != nil {
		return sharePolicy{MaxDays: 1}, err
	}
	ceiling := s.shareCeilingDays()
	if !sub.Active {
		return sharePolicy{MaxDays: 1}, nil
	}
	if can(sub.Role, PermManage) {
		return sharePolicy{Allowed: true, MaxDays: ceiling}, nil
	}
	p, err := snap.resolve(sub.EffectiveOU)
	if err != nil {
		return sharePolicy{MaxDays: 1}, err
	}
	return sharePolicy{Allowed: p.ShareAllowed.Effective,
		MaxDays: shareLifetimeBound(p.ShareMaxDays.Effective, ceiling)}, nil
}

// GET /api/shares/policy
func (s *Server) apiSharePolicy(w http.ResponseWriter, _ *http.Request, user string) {
	pol, err := s.sharePolicyFor(user)
	if err != nil {
		// Fail closed: the UI then does not offer sharing.
		log.Printf("share policy for %q: %v", user, err)
		pol = sharePolicy{MaxDays: 1}
	}
	writeJSON(w, map[string]any{"allowed": pol.Allowed, "max_days": pol.MaxDays})
}

// ---------- evaluation of a link's rules 2 to 5 ----------

// shareSharer is what is known about the person a batch of links belongs to: whether rules 3 and 4 hold
// and, once asked for, the read scope of rule 5.
type shareSharer struct {
	user    string
	display string // the name shown as "shared by"
	admin   bool   // not governed by share_allowed (ADR 0049, Policy: Administrators)
	reason  string // the first of rules 3 and 4 that fails, or an evaluation error; "" when none does
	policy  sharePolicy
	scoped  bool
	scope   *ownerScope
	err     error // the scope could not be read
}

func (s *Server) loadSharer(user string) *shareSharer {
	sh := &shareSharer{user: user}
	u := s.st.GetUser(user)
	if u != nil {
		// The display name only: when an account has none, the page says "shared by a colleague". The login
		// name is never sent to the holder of a link.
		sh.display, sh.admin = u.DisplayName, can(u.Role, PermManage)
	}
	switch {
	case u == nil:
		sh.reason = shareReasonAccountMissing
		return sh
	case !u.Active:
		sh.reason = shareReasonAccountDisabled
		return sh
	case s.accountExpired(u):
		sh.reason = shareReasonAccountExpired
		return sh
	}
	pol, err := s.sharePolicyFor(user)
	switch {
	case err != nil:
		log.Printf("share policy for %q: %v", user, err)
		sh.reason = shareReasonEvaluation
	case !pol.Allowed:
		sh.reason = shareReasonNotAllowed
	}
	sh.policy = pol
	return sh
}

// loadScope resolves rule 5's read scope once. A nil scope is unrestricted; an error is carried and
// denies.
func (s *Server) loadScope(sh *shareSharer) {
	if sh.scoped {
		return
	}
	sh.scoped = true
	sh.scope, sh.err = s.st.viewerScopeSnapshot(sh.user)
	if sh.err != nil {
		log.Printf("share scope for %q: %v", sh.user, sh.err)
	}
}

// shareReportInfo is one report as the lists need it. Readable is rule 2 and rule 5 together.
type shareReportInfo struct {
	Title, Symbol, Version string
	Internal               bool
	Readable               bool
}

const shareInChunk = 400

func shareArgs(ids []int64) ([]any, string) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args, strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
}

// shareReportInfos looks reports up in batches. scope nil means unrestricted; a non-nil err denies every
// report. A report missing from the result does not exist.
func (s *Server) shareReportInfos(sh *shareSharer, ids []int64) (map[int64]shareReportInfo, error) {
	out := make(map[int64]shareReportInfo, len(ids))
	for from := 0; from < len(ids); from += shareInChunk {
		to := min(from+shareInChunk, len(ids))
		args, marks := shareArgs(ids[from:to])
		rows, err := s.st.readQuery(`SELECT id,COALESCE(title,''),COALESCE(symbol,''),COALESCE(rtype,''),COALESCE(version,'')
			FROM reports WHERE id IN (`+marks+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var in shareReportInfo
			var rtype string
			if err := rows.Scan(&id, &in.Title, &in.Symbol, &rtype, &in.Version); err != nil {
				rows.Close()
				return nil, err
			}
			in.Internal = internalTypes[rtype]
			out[id] = in
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		if sh == nil || sh.err != nil {
			continue
		}
		q := `SELECT id FROM reports WHERE id IN (` + marks + `)`
		if frag, fargs := sh.scope.where(""); frag != "" {
			q += ` AND ` + frag
			args = append(args, fargs...)
		}
		rows, err = s.st.readQuery(q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			if in, ok := out[id]; ok {
				in.Readable = !in.Internal
				out[id] = in
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// shareEval is the verdict on one link.
type shareEval struct {
	State  string
	Reason string // why a withdrawn link is unavailable
	Info   shareReportInfo
	Exists bool
}

func shareStateOf(sh *Share, now time.Time) string {
	switch {
	case sh.RevokedAt != nil:
		return shareStateRevoked
	case sh.ExpiresAt != nil && *sh.ExpiresAt <= shareInstant(now):
		return shareStateExpired
	}
	return shareStateLive
}

// shareEvaluate decides the state of every link in shares. Links are grouped by sharer so each sharer's
// policy and read scope are resolved once. titlesOf, when set, is a sharer whose read scope is needed
// for every link so that titles can be shown to that person; for other sharers the scope is resolved only
// when they have a live link to judge.
func (s *Server) shareEvaluate(shares []Share, now time.Time, titlesOf string) []shareEval {
	out := make([]shareEval, len(shares))
	bySharer := map[string][]int{}
	for i := range shares {
		bySharer[shares[i].CreatedBy] = append(bySharer[shares[i].CreatedBy], i)
	}
	for user, idxs := range bySharer {
		sharer := s.loadSharer(user)
		live := false
		for _, i := range idxs {
			out[i].State = shareStateOf(&shares[i], now)
			live = live || out[i].State == shareStateLive
		}
		wantScope := user == titlesOf || (live && sharer.reason == "")
		if wantScope && sharer.reason != shareReasonAccountMissing {
			s.loadScope(sharer)
		}
		var ids []int64
		for _, i := range idxs {
			if shares[i].ResourceType == ShareResourceReport {
				ids = append(ids, shares[i].ResourceID)
			}
		}
		var scoped *shareSharer
		if sharer.scoped {
			scoped = sharer
		}
		infos, err := s.shareReportInfos(scoped, ids)
		for _, i := range idxs {
			info, found := infos[shares[i].ResourceID]
			out[i].Info, out[i].Exists = info, found && err == nil
			if out[i].State != shareStateLive {
				continue
			}
			switch {
			case sharer.reason != "":
				out[i].State, out[i].Reason = shareStateWithdrawn, sharer.reason
			case err != nil || sharer.err != nil:
				out[i].State, out[i].Reason = shareStateWithdrawn, shareReasonEvaluation
			case shares[i].ResourceType != ShareResourceReport || !found:
				out[i].State, out[i].Reason = shareStateWithdrawn, shareReasonReportMissing
			case info.Internal:
				out[i].State, out[i].Reason = shareStateWithdrawn, shareReasonReportInternal
			case !info.Readable:
				out[i].State, out[i].Reason = shareStateWithdrawn, shareReasonReportDenied
			}
		}
	}
	return out
}

// ---------- row shape ----------

// shareRow is the reader list's row. title is absent, not empty, when the caller may not read the report
// now: a withdrawn row must not tell the caller what the report was called.
type shareRow struct {
	ID           int64   `json:"id"`
	ReportID     int64   `json:"report_id"`
	Title        *string `json:"title,omitempty"`
	CreatedAt    string  `json:"created_at"`
	ExpiresAt    *string `json:"expires_at"`
	RevokedAt    *string `json:"revoked_at"`
	HasPasscode  bool    `json:"has_passcode"`
	Locked       bool    `json:"locked"`
	Views        int64   `json:"views"`
	LastOpenedAt *string `json:"last_opened_at"`
	State        string  `json:"state"`
}

func (s *Server) shareRowOf(sh *Share, ev shareEval) shareRow {
	row := shareRow{ID: sh.ID, ReportID: sh.ResourceID, CreatedAt: sh.CreatedAt, ExpiresAt: sh.ExpiresAt,
		RevokedAt: sh.RevokedAt, HasPasscode: sh.PasscodeHash != nil, Views: sh.Views,
		LastOpenedAt: sh.LastOpenedAt, State: ev.State}
	if ev.State == shareStateLive {
		row.Locked, _ = s.shareState().guard.locked(sh.ID)
	}
	return row
}

// shareReaderRows builds the caller's own rows. A title is included only when the caller can read the
// report now.
func (s *Server) shareReaderRows(user string, shares []Share) []shareRow {
	evals := s.shareEvaluate(shares, s.shareNow(), user)
	rows := make([]shareRow, 0, len(shares))
	for i := range shares {
		row := s.shareRowOf(&shares[i], evals[i])
		// A withdrawn row carries no title (ADR 0049): the caller may no longer be allowed to read the
		// report, and its title is part of it. That holds when sharing was switched off as well, and for
		// any row whose report the caller cannot read now.
		if evals[i].Exists && evals[i].Info.Readable && evals[i].State != shareStateWithdrawn {
			title := evals[i].Info.Title
			row.Title = &title
		}
		rows = append(rows, row)
	}
	return rows
}

// ---------- create ----------

type shareCreateRequest struct {
	ReportID int64   `json:"report_id"`
	Days     *int    `json:"days"`
	Never    bool    `json:"never"`
	Passcode *string `json:"passcode"`
}

// shareLifetime checks days / never against the bound (-1: no limit) and returns the expiry. ok is
// false once an answer has been written. Both given is a malformed request; neither is a lifetime of
// zero days, which is outside 1..max.
func shareLifetime(w http.ResponseWriter, days *int, never bool, bound int, now time.Time) (exp *time.Time, ok bool) {
	if never && days != nil {
		shareRefusal(w, http.StatusBadRequest, "bad_request", nil)
		return nil, false
	}
	if never {
		if bound != shareNoLimitDays {
			shareRefusal(w, http.StatusUnprocessableEntity, "share_days", map[string]any{"limit": bound})
			return nil, false
		}
		return nil, true
	}
	if days == nil || *days < 1 || (bound != shareNoLimitDays && *days > bound) || *days > shareMaxDaysCeiling {
		shareRefusal(w, http.StatusUnprocessableEntity, "share_days", map[string]any{"limit": bound})
		return nil, false
	}
	t := now.Add(time.Duration(*days) * 24 * time.Hour)
	return &t, true
}

func sharePasscodeRefusal(w http.ResponseWriter) {
	shareRefusal(w, http.StatusUnprocessableEntity, "share_passcode",
		map[string]any{"min": sharePasscodeMinBytes, "max": sharePasscodeMaxBytes})
}

// POST /api/shares
//
// The order of checks is the ADR's: policy, lifetime, then the report, then the limits. The token is in
// this response and nowhere else, ever: the database keeps its hash.
func (s *Server) apiShareCreate(w http.ResponseWriter, r *http.Request, user string) {
	w.Header().Set("Cache-Control", "no-store")
	var in shareCreateRequest
	if err := readJSON(r, &in); err != nil {
		shareRefusal(w, http.StatusBadRequest, "bad_request", nil)
		return
	}
	pol, err := s.sharePolicyFor(user)
	if err != nil {
		log.Printf("share policy for %q: %v", user, err)
	}
	if err != nil || !pol.Allowed {
		shareRefusal(w, http.StatusForbidden, "share_disabled", nil)
		return
	}
	now := s.shareNow()
	exp, ok := shareLifetime(w, in.Days, in.Never, pol.MaxDays, now)
	if !ok {
		return
	}
	if in.Passcode != nil && !validSharePasscode(*in.Passcode) {
		sharePasscodeRefusal(w)
		return
	}
	rep, _ := s.st.GetNew(in.ReportID, s.viewerScope(user))
	if rep == nil || isInternalReport(*rep) {
		shareNotFound(w)
		return
	}
	// A link carries the body out to whoever opens it, and an open is counted against nobody. So the
	// report is charged to its sharer here (ADR 0056): past the daily limit only a report already read
	// today can be shared, or a link would be the way around the limit.
	if v := s.readQuotaGate(r, user, readChannelSession, rep.ID); !v.Allowed {
		v.refuse(w)
		return
	}
	rt := s.shareState()
	if !rt.createRate.allow("u:"+user, s.shareLimit(setShareCreatePerHour), time.Hour, now) {
		w.Header().Set("Retry-After", "3600")
		shareRefusal(w, http.StatusTooManyRequests, "rate_limited", nil)
		return
	}
	live := func() (bool, error) {
		n, err := s.st.CountLiveShares(user, now)
		return n >= s.shareLimit(setShareLiveCap), err
	}
	if full, err := live(); err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	} else if full {
		shareRefusal(w, http.StatusTooManyRequests, "share_limit", map[string]any{"limit": s.shareLimit(setShareLiveCap)})
		return
	}
	var passHash string
	if in.Passcode != nil {
		if passHash, err = hashSharePasscode(*in.Passcode); err != nil {
			jsonError(w, http.StatusInternalServerError, "could not hash the passcode")
			return
		}
	}
	token, hash, err := newShareToken()
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not create the link")
		return
	}
	// The data key is obtained here, before the cap lock and before CreateShare opens its transaction:
	// reading or creating the keyring inside that transaction deadlocks a single-connection pool.
	var seal func(id int64) (string, error)
	if in.Passcode != nil {
		dek, err := s.dek()
		if err != nil {
			log.Printf("share create for %q: data key: %v", user, err)
			jsonError(w, http.StatusInternalServerError, "could not seal the passcode")
			return
		}
		seal = func(id int64) (string, error) {
			return sealWithDEK(dek, sharePasscodeSlug(id), sharePasscodePurpose, *in.Passcode)
		}
	}
	// The cap is counted again under a lock that covers the insert, so two requests that each saw room
	// cannot both take the last place.
	rt.createMu.Lock()
	full, err := live()
	var id int64
	if err == nil && !full {
		id, err = s.st.CreateShare(NewShare{TokenHash: hash, ResourceType: ShareResourceReport, ResourceID: rep.ID,
			CreatedBy: user, ExpiresAt: exp, PasscodeHash: passHash, SealPasscode: seal}, now)
	}
	rt.createMu.Unlock()
	switch {
	case err != nil:
		log.Printf("share create for %q: %v", user, err)
		jsonError(w, http.StatusInternalServerError, "could not create the link")
		return
	case full:
		shareRefusal(w, http.StatusTooManyRequests, "share_limit", map[string]any{"limit": s.shareLimit(setShareLiveCap)})
		return
	}
	var expiresAt any
	if exp != nil {
		expiresAt = shareInstant(*exp)
	}
	s.recordChange(r, user, AuditShareCreate, "share", itoa64(id), map[string]any{
		"report_id": rep.ID, "expires_at": expiresAt, "passcode": in.Passcode != nil})
	writeJSONStatus(w, http.StatusCreated, map[string]any{"id": id, "token": token, "expires_at": expiresAt})
}

// ---------- list ----------

// GET /api/shares?report_id=
func (s *Server) apiShareList(w http.ResponseWriter, r *http.Request, user string) {
	var shares []Share
	var err error
	if v := strings.TrimSpace(r.URL.Query().Get("report_id")); v != "" {
		id, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil || id <= 0 {
			shareRefusal(w, http.StatusBadRequest, "bad_request", nil)
			return
		}
		shares, err = s.st.listShares(`created_by=? AND resource_type=? AND resource_id=?`, user, string(ShareResourceReport), id)
	} else {
		shares, err = s.st.SharesByCreator(user)
	}
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, map[string]any{"shares": s.shareReaderRows(user, shares)})
}

// ownShare finds the link addressed by the path, and answers 404 for one that is not the caller's, the
// same answer as for an id that does not exist, so ids do not leak existence.
func (s *Server) ownShare(w http.ResponseWriter, r *http.Request, user string) *Share {
	id := pathID(r, "id")
	sh, err := s.st.ShareByID(id)
	if id <= 0 || err != nil || sh.CreatedBy != user {
		if err != nil && !errors.Is(err, errShareNotFound) {
			log.Printf("share %d: %v", id, err)
		}
		shareNotFound(w)
		return nil
	}
	return sh
}

// ---------- revoke ----------

// revokeOne ends one link and reports whether this call did. It writes the audit row and drops the
// guard's entry; an already revoked link is left alone and writes nothing.
func (s *Server) revokeOne(r *http.Request, actor, by string, sh *Share) (bool, error) {
	changed, err := s.st.RevokeShare(sh.ID, s.shareNow())
	if err != nil {
		return false, err
	}
	if changed {
		s.shareState().guard.forget(sh.ID)
		s.recordChange(r, actor, AuditShareRevoke, "share", itoa64(sh.ID), map[string]any{"by": by})
	}
	return changed, nil
}

// POST /api/shares/{id}/revoke
func (s *Server) apiShareRevoke(w http.ResponseWriter, r *http.Request, user string) {
	sh := s.ownShare(w, r, user)
	if sh == nil {
		return
	}
	if _, err := s.revokeOne(r, user, "owner", sh); err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	s.writeOwnShare(w, user, sh.ID)
}

func (s *Server) writeOwnShare(w http.ResponseWriter, user string, id int64) {
	sh, err := s.st.ShareByID(id)
	if err != nil {
		shareNotFound(w)
		return
	}
	writeJSON(w, s.shareReaderRows(user, []Share{*sh})[0])
}

// ---------- edit ----------

// shareEditRequest is the body of both edits. Passcode is raw so that absent (unchanged), null (remove)
// and a string (set or replace) stay apart.
type shareEditRequest struct {
	Days     *int            `json:"days"`
	Never    bool            `json:"never"`
	Passcode json.RawMessage `json:"passcode"`
}

// shareEditPlan is a validated edit: what to write, nothing yet written.
type shareEditPlan struct {
	setExpiry bool
	expiry    *time.Time
	passcode  string // a new passcode in the clear, hashed on apply
	setPass   bool
	clearPass bool
}

// planShareEdit validates an edit against the bound on the lifetime (-1: no limit). It writes the
// refusal itself and returns ok false. A revoked link is refused by the caller before this runs.
func planShareEdit(w http.ResponseWriter, in shareEditRequest, bound int, now time.Time) (plan shareEditPlan, ok bool) {
	if in.Days == nil && !in.Never && len(in.Passcode) == 0 {
		shareRefusal(w, http.StatusBadRequest, "bad_request", nil)
		return plan, false
	}
	if in.Days != nil || in.Never {
		exp, ok := shareLifetime(w, in.Days, in.Never, bound, now)
		if !ok {
			return plan, false
		}
		plan.setExpiry, plan.expiry = true, exp
	}
	if len(in.Passcode) > 0 {
		if isJSONNull(in.Passcode) {
			plan.clearPass = true
		} else {
			var p string
			if json.Unmarshal(in.Passcode, &p) != nil {
				shareRefusal(w, http.StatusBadRequest, "bad_request", nil)
				return plan, false
			}
			if !validSharePasscode(p) {
				sharePasscodeRefusal(w)
				return plan, false
			}
			plan.passcode, plan.setPass = p, true
		}
	}
	return plan, true
}

// applyShareEdit writes a plan in one transaction and then one share.update row per field that changed;
// an edit that changes nothing writes none. A failure part-way changes nothing. It returns false, having
// answered, when the link was revoked between the caller's check (409 share_revoked), or when the edit
// would bring an ended link back to life past the sharer's live-link cap (429 share_limit).
//
// capped is true for the sharer's own edit and false for an administrator's: the cap is per sharer
// account and protects the sharer from their own links, and an administrator acting on someone else's
// link is not bound by it. A link that is live already is not counted again by an edit that keeps it
// live, so only an edit that makes a non-live link live takes the cap's lock and is counted.
func (s *Server) applyShareEdit(w http.ResponseWriter, r *http.Request, actor, by string, sh *Share, plan shareEditPlan, capped bool) bool {
	fail := func(err error) bool {
		log.Printf("share %d edit: %v", sh.ID, err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return false
	}
	edit := ShareEdit{SetExpiry: plan.setExpiry, Expiry: plan.expiry, ClearPasscode: plan.clearPass}
	if plan.setPass {
		hash, err := hashSharePasscode(plan.passcode)
		if err != nil {
			return fail(err)
		}
		sealed, err := s.sealSharePasscode(sh.ID, plan.passcode)
		if err != nil {
			log.Printf("share %d edit: seal the passcode: %v", sh.ID, err)
			jsonError(w, http.StatusInternalServerError, "could not seal the passcode")
			return false
		}
		edit.SetPasscode, edit.PasscodeHash, edit.PasscodeSealed = true, hash, sealed
	}
	now := s.shareNow()
	if capped && plan.setExpiry && !shareLiveAt(sh, now) {
		// The same lock as create, held through the write, so a create and a renewal cannot both take
		// the last place.
		rt := s.shareState()
		rt.createMu.Lock()
		defer rt.createMu.Unlock()
		n, err := s.st.CountLiveShares(sh.CreatedBy, now)
		if err != nil {
			return fail(err)
		}
		if limit := s.shareLimit(setShareLiveCap); n >= limit {
			shareRefusal(w, http.StatusTooManyRequests, "share_limit", map[string]any{"limit": limit})
			return false
		}
	}
	ok, err := s.st.EditShare(sh.ID, edit)
	if err != nil {
		return fail(err)
	}
	if !ok {
		shareRefusal(w, http.StatusConflict, "share_revoked", nil)
		return false
	}
	if plan.setExpiry {
		var from, to any
		if sh.ExpiresAt != nil {
			from = *sh.ExpiresAt
		}
		if plan.expiry != nil {
			to = shareInstant(*plan.expiry)
		}
		if from != to {
			s.recordChange(r, actor, AuditShareUpdate, "share", itoa64(sh.ID), map[string]any{"by": by, "field": "expires_at", "from": from, "to": to})
		}
	}
	switch {
	case plan.setPass:
		from, to := "none", "set"
		if sh.PasscodeHash != nil {
			from, to = "set", "replaced"
		}
		s.recordChange(r, actor, AuditShareUpdate, "share", itoa64(sh.ID), map[string]any{"by": by, "field": "passcode", "from": from, "to": to})
	case plan.clearPass && sh.PasscodeHash != nil:
		s.recordChange(r, actor, AuditShareUpdate, "share", itoa64(sh.ID), map[string]any{"by": by, "field": "passcode", "from": "set", "to": "cleared"})
	}
	return true
}

// PATCH /api/shares/{id}
//
// Only while the caller may still share and still read the report: an edit is a renewal, and renewing
// is sharing. The bound on the lifetime is the caller's own effective maximum, applied to each edit on
// its own, so a link can be extended again and again, each time by at most that maximum.
func (s *Server) apiShareEdit(w http.ResponseWriter, r *http.Request, user string) {
	sh := s.ownShare(w, r, user)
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
	pol, err := s.sharePolicyFor(user)
	if err != nil {
		log.Printf("share policy for %q: %v", user, err)
	}
	if err != nil || !pol.Allowed {
		shareRefusal(w, http.StatusForbidden, "share_disabled", nil)
		return
	}
	plan, ok := planShareEdit(w, in, pol.MaxDays, s.shareNow())
	if !ok {
		return
	}
	infos, err := s.shareReportInfos(s.scopedSharer(user), []int64{sh.ResourceID})
	if info, found := infos[sh.ResourceID]; err != nil || !found || !info.Readable {
		shareNotFound(w)
		return
	}
	if !s.applyShareEdit(w, r, user, "owner", sh, plan, true) {
		return
	}
	s.writeOwnShare(w, user, sh.ID)
}

// scopedSharer is a sharer whose read scope has been resolved, for a handler that only needs rule 5.
func (s *Server) scopedSharer(user string) *shareSharer {
	sh := &shareSharer{user: user}
	s.loadScope(sh)
	return sh
}
