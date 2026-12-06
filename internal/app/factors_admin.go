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
// path does not either. If the portal requires a second factor of this account, the enrolment wall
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
	passkeys := s.st.PasskeyList(u.Username)
	if u.TOTPEnabled {
		if err := s.st.DisableTOTP(u.Username); err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	for _, pk := range passkeys {
		if id, ok := pk["id"].(int64); ok {
			if err := s.st.DeletePasskey(u.Username, id); err != nil {
				jsonError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
	}
	if u.TOTPEnabled || len(passkeys) > 0 {
		s.recordChange(r, admin, AuditMFAChange, "user", u.Username,
			map[string]any{"factor": "all", "op": "reset", "totp": u.TOTPEnabled, "passkeys": len(passkeys), "by": "admin"})
	}
	writeJSON(w, map[string]any{"ok": true, "removed": map[string]any{"totp": u.TOTPEnabled, "passkeys": len(passkeys)}})
}
