package app

import (
	"net/http"
)

// An administrator's view of one account's sessions and sign-ins, behind the account page in the
// console. These mirror the self-service handlers in sessions.go and audit.go, with two differences:
// the account is named in the path rather than read from the caller's cookie, and every revocation
// is recorded as an administrative action (actor = the administrator, target = the account), so the
// account's own audit timeline shows who ended its sessions.

// GET /api/admin/users/{name}/sessions
func (s *Server) apiAdminUserSessions(w http.ResponseWriter, r *http.Request, admin string) {
	u := s.st.GetUser(r.PathValue("name"))
	if u == nil {
		jsonError(w, http.StatusNotFound, "no such user")
		return
	}
	// An administrator reading their own account sees which session is the one in their hand, so
	// it is not ended by accident.
	current := ""
	if u.Username == admin {
		current = sessionID(r)
	}
	s.writeAccountSessions(w, *u, current)
}

// DELETE /api/admin/users/{name}/sessions/{id}
func (s *Server) apiAdminUserSessionDelete(w http.ResponseWriter, r *http.Request, admin string) {
	u := s.st.GetUser(r.PathValue("name"))
	if u == nil {
		jsonError(w, http.StatusNotFound, "no such user")
		return
	}
	id := r.PathValue("id")
	res, err := s.st.exec(`UPDATE user_sessions SET revoked=1 WHERE id=? AND username=? AND revoked=0`, id, u.Username)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not revoke session")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		jsonError(w, http.StatusNotFound, "session not found")
		return
	}
	// An administrator can end their own session from here; the browser must then drop the cookie.
	signedOut := u.Username == admin && id == sessionID(r)
	if signedOut {
		s.clearSessionCookie(w, r)
	}
	s.recordChange(r, admin, AuditSessionRevoke, "user", u.Username, map[string]any{"session_id": id, "by": "admin"})
	writeJSON(w, map[string]any{"ok": true, "signed_out": signedOut})
}

// POST /api/admin/users/{name}/sessions/revoke — sign the account out everywhere. Bumping the
// revision invalidates every cookie ever issued for it, managed or legacy, in one write.
func (s *Server) apiAdminUserSessionsRevoke(w http.ResponseWriter, r *http.Request, admin string) {
	u := s.st.GetUser(r.PathValue("name"))
	if u == nil {
		jsonError(w, http.StatusNotFound, "no such user")
		return
	}
	tx, err := s.st.db.Begin()
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not revoke sessions")
		return
	}
	defer tx.Rollback()
	e := migExec{s: s.st, ex: tx}
	if _, err = e.exec(`UPDATE users SET session_rev=COALESCE(session_rev,0)+1 WHERE username=?`, u.Username); err != nil {
		jsonError(w, http.StatusInternalServerError, "could not revoke sessions")
		return
	}
	if _, err = e.exec(`DELETE FROM user_sessions WHERE username=?`, u.Username); err != nil {
		jsonError(w, http.StatusInternalServerError, "could not revoke sessions")
		return
	}
	if err = tx.Commit(); err != nil {
		jsonError(w, http.StatusInternalServerError, "could not revoke sessions")
		return
	}
	signedOut := u.Username == admin
	if signedOut {
		s.clearSessionCookie(w, r)
	}
	s.recordChange(r, admin, AuditSessionsRevoke, "user", u.Username, map[string]any{"scope": "all", "by": "admin"})
	writeJSON(w, map[string]any{"ok": true, "signed_out": signedOut})
}

// GET /api/admin/users/{name}/login-activity — the same projection the account holder sees.
func (s *Server) apiAdminUserLoginActivity(w http.ResponseWriter, r *http.Request, admin string) {
	u := s.st.GetUser(r.PathValue("name"))
	if u == nil {
		jsonError(w, http.StatusNotFound, "no such user")
		return
	}
	s.apiLoginActivity(w, r, u.Username)
}
