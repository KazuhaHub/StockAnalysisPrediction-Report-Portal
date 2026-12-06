package app

import (
	"database/sql"
	"encoding/json"
	"net/http"
)

// An administrator's view of one account's second factors, and the way to remove them.
//
// An administrator can only look and remove, never enrol a factor or read a secret: the response
// carries when a factor was set up and how many recovery codes are left, not the sealed secret or
// the recovery hashes. Removal mirrors the self-service path (apiTOTPDisable, apiPasskeyDelete): it
// clears the factor and records it, and it does not end the account's sessions — the self-service
// path does not either. Removal asks the ACTING administrator to re-prove themselves first (the
// step-up every credential change goes through), so a stolen admin session cannot strip an
// account's second factors. If the portal requires a second factor of this account, the enrolment wall
// goes up again at its next request and the person enrols a new one there.

// factorsOf is the read-only picture of what an account holds.
func (s *Server) factorsOf(r *http.Request, u User) (map[string]any, error) {
	var since sql.NullString
	s.st.queryRow(`SELECT totp_confirmed_at FROM users WHERE username=?`, u.Username).Scan(&since)
	var hashes []string
	json.Unmarshal([]byte(s.st.RecoveryCodes(u.Username)), &hashes)
	required, err := s.required2FAFor(r.Context(), u.Username)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"totp":                map[string]any{"enabled": u.TOTPEnabled, "since": since.String},
		"passkeys":            s.st.PasskeyList(u.Username),
		"recovery_codes_left": len(hashes),
		// Whether policy demands a second factor of this account, and whether it can never have one
		// because it signs in through an IdP that owns its factors.
		"required":  required,
		"federated": u.IsFederated(),
	}, nil
}

// GET /api/admin/users/{name}/factors
func (s *Server) apiAdminUserFactors(w http.ResponseWriter, r *http.Request, admin string) {
	u := s.st.GetUser(r.PathValue("name"))
	if u == nil {
		jsonError(w, http.StatusNotFound, "no such user")
		return
	}
	out, err := s.factorsOf(r, *u)
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, "the sign-in policy could not be read")
		return
	}
	writeJSON(w, out)
}

// DELETE /api/admin/users/{name}/passkeys/{id}
func (s *Server) apiAdminUserPasskeyDelete(w http.ResponseWriter, r *http.Request, admin string) {
	u := s.st.GetUser(r.PathValue("name"))
	if u == nil {
		jsonError(w, http.StatusNotFound, "no such user")
		return
	}
	id := pathID(r, "id")
	found := false
	for _, pk := range s.st.PasskeyList(u.Username) {
		if pk["id"] == id {
			found = true
		}
	}
	if !found {
		jsonError(w, http.StatusNotFound, "passkey not found")
		return
	}
	if !s.requireStepUp(w, r, admin) {
		return
	}
	if err := s.st.DeletePasskey(u.Username, id); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordChange(r, admin, AuditMFAChange, "user", u.Username,
		map[string]any{"factor": "passkey", "op": "remove", "cred_id": id, "by": "admin"})
	writeJSON(w, okJSON)
}

// DELETE /api/admin/users/{name}/totp — clears the enrolment, its secret and its recovery codes.
func (s *Server) apiAdminUserTOTPReset(w http.ResponseWriter, r *http.Request, admin string) {
	u := s.st.GetUser(r.PathValue("name"))
	if u == nil {
		jsonError(w, http.StatusNotFound, "no such user")
		return
	}
	if !u.TOTPEnabled {
		jsonError(w, http.StatusNotFound, "two-factor is not enabled")
		return
	}
	if !s.requireStepUp(w, r, admin) {
		return
	}
	if err := s.st.DisableTOTP(u.Username); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordChange(r, admin, AuditMFAChange, "user", u.Username,
		map[string]any{"factor": "totp", "op": "reset", "by": "admin"})
	writeJSON(w, okJSON)
}

// POST /api/admin/users/{name}/factors/reset — every factor the account holds. Resetting an
// account with none is not an error, and writes nothing.
func (s *Server) apiAdminUserFactorsReset(w http.ResponseWriter, r *http.Request, admin string) {
	u := s.st.GetUser(r.PathValue("name"))
	if u == nil {
		jsonError(w, http.StatusNotFound, "no such user")
		return
	}
	if !s.requireStepUp(w, r, admin) {
		return
	}
	totp, passkeys, err := s.st.resetFactors(u.Username)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not reset the account's factors")
		return
	}
	if totp || passkeys > 0 {
		s.recordChange(r, admin, AuditMFAChange, "user", u.Username,
			map[string]any{"factor": "all", "op": "reset", "totp": totp, "passkeys": passkeys, "by": "admin"})
	}
	writeJSON(w, map[string]any{"ok": true, "removed": map[string]any{"totp": totp, "passkeys": passkeys}})
}

// resetFactors removes the authenticator and every passkey in one transaction, so a failure part
// way leaves the account exactly as it was and the audit row, written by the caller after commit,
// always describes what really happened. It reports what it removed.
func (s *Store) resetFactors(username string) (totp bool, passkeys int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, 0, err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op once committed
	e := migExec{s: s, ex: tx}
	var enabled int
	if err = e.queryRow(`SELECT COALESCE(totp_enabled,0) FROM users WHERE username=?`, username).Scan(&enabled); err != nil {
		return false, 0, err
	}
	if err = e.queryRow(`SELECT COUNT(*) FROM webauthn_credentials WHERE username=?`, username).Scan(&passkeys); err != nil {
		return false, 0, err
	}
	if enabled != 0 {
		if _, err = e.exec(`UPDATE users SET totp_enabled=0, totp_secret_enc=NULL, totp_confirmed_at=NULL,
			recovery_codes=NULL, updated_at=? WHERE username=?`, nowStr(), username); err != nil {
			return false, 0, err
		}
	}
	if passkeys > 0 {
		if _, err = e.exec(`DELETE FROM webauthn_credentials WHERE username=?`, username); err != nil {
			return false, 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return false, 0, err
	}
	return enabled != 0, passkeys, nil
}
