package app

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Password reset by email. The token is stateless: an HMAC (reusing the session
// secret) over "pwreset|<user>|<expiry>" AND the user's current password hash — so
// once the password changes the token stops verifying (effectively single-use), with
// no reset table to maintain.

const resetTokenTTL = time.Hour

func (s *Server) resetToken(u *User) string {
	exp := time.Now().Add(resetTokenTTL).Unix()
	msg := fmt.Sprintf("pwreset|%s|%d", u.Username, exp)
	sig := s.hmac(msg + "|" + u.PasswordHash) // binding to the current hash makes it single-use
	return base64.RawURLEncoding.EncodeToString([]byte(msg)) + "." + sig
}

// verifyResetToken returns the username a valid, unexpired reset token authorizes, or
// "" if the token is malformed, expired, or no longer matches the account.
func (s *Server) verifyResetToken(token string) string {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ""
	}
	seg := strings.Split(string(raw), "|")
	if len(seg) != 3 || seg[0] != "pwreset" {
		return ""
	}
	exp, err := strconv.ParseInt(seg[2], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return ""
	}
	u := s.st.GetUser(seg[1])
	if u == nil || !u.Active { // a disabled account can't be reset
		return ""
	}
	if !hmac.Equal([]byte(s.hmac(string(raw)+"|"+u.PasswordHash)), []byte(parts[1])) {
		return ""
	}
	return u.Username
}

// resetLinkBase is the trusted public origin for reset links: the admin-set
// public_url, or "" if unset. There is deliberately NO request-derived fallback —
// r.Host and X-Forwarded-* are all attacker-controllable and a forged one would
// poison the emailed link into an account-takeover primitive. Reset-by-email
// therefore requires public_url to be configured (Manage → General).
func (s *Server) resetLinkBase() string { return s.publicBaseURL() }

// publicBaseURL is the portal's externally-reachable origin, and the single source for every
// self-referential URL we hand out: password-reset links, and the SAML entity id / ACS URL and OIDC
// redirect URI (ADR 0023). One function on purpose — SAML compares the Destination of an incoming
// assertion against the ACS URL it published, so if those two could be derived differently you
// would have a bypass. There is deliberately no request-derived fallback: a Host header is
// attacker-controlled, and "" here makes the dependent feature refuse rather than trust it.
func (s *Server) publicBaseURL() string {
	return strings.TrimRight(strings.TrimSpace(s.st.GetSetting("public_url", "")), "/")
}

// apiForgotPassword emails a reset link to the account matching the username or email.
// Site-wide configuration and malformed input fail explicitly. Eligible and unknown accounts
// receive the same acceptance response, so account existence cannot be inferred.
func (s *Server) apiPasswordRecoveryConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"mode": s.passwordRecoveryMode()})
}

func (s *Server) apiForgotPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Account string `json:"account"`
		captchaProof
	}
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	acct := strings.TrimSpace(in.Account)
	if acct == "" {
		jsonErrorCode(w, http.StatusBadRequest, "account_required", "enter a username or email address")
		return
	}
	if !s.passwordRecoveryEnabled() {
		jsonErrorCode(w, http.StatusForbidden, "recovery_disabled", "self-service password recovery is disabled")
		return
	}

	// Gated before anything else: this form's abuse is an outbound-email flood aimed at someone
	// else's inbox, so the cost has to be imposed on the sender, not on the victim.
	if !s.requireCaptcha(w, r, ctxForgot, acct, in.captchaProof) {
		return
	}
	if !s.emailEnabled() || s.resetLinkBase() == "" {
		jsonErrorCode(w, http.StatusServiceUnavailable, "recovery_unavailable", "password recovery is not configured; contact an administrator")
		return
	}
	u := s.st.UserForLogin(acct)
	if u == nil {
		u = s.st.UserByEmail(acct)
	}
	base := s.resetLinkBase()
	// A federated account has no local password, so a reset link would be meaningless — and
	// following one would silently give it a password that the SSO login path then refuses. The
	// response is unchanged either way, so this is not an oracle for which accounts are federated.
	//
	eligible := u != nil && u.Active && !u.IsFederated() && u.Email != ""
	// Rate-limit per resolved account so a flood of POSTs can't spam a victim's inbox or pile up SMTP
	// goroutines/sockets. Only a real, eligible account ever spawns a send, so a per-account cap fully
	// bounds it; the response stays a constant okJSON either way (no account-existence leak).
	if eligible {
		now := time.Now()
		key := "pwreset:" + strings.ToLower(u.Username)
		limited := s.loginThr != nil && s.loginThr.blocked(key, now)
		if s.loginThr != nil {
			s.loginThr.record(key, now)
		}
		eligible = !limited
	}
	if eligible {
		link := base + "/reset?token=" + url.QueryEscape(s.resetToken(u))
		// Send off the request path: a synchronous SMTP round-trip only for real
		// accounts would leak account existence via response latency.
		s.submitTransactionalMail(func(ctx context.Context) {
			if err := s.sendResetEmailContext(ctx, u, link); err != nil {
				log.Printf("password reset email to %s failed: %v", u.Username, err)
			}
		})
	}
	writeJSON(w, okJSON)
}

func (s *Server) sendResetEmailContext(ctx context.Context, u *User, link string) error {
	brand := s.brandName()
	body := fmt.Sprintf(
		`<p>Hi %s,</p><p>A password reset was requested for your %s account. Use the link below within the hour to set a new password:</p><p><a href="%s">%s</a></p><p>If you didn't request this, you can ignore this email — your password stays unchanged.</p>`,
		html.EscapeString(u.Name()), html.EscapeString(brand), html.EscapeString(link), html.EscapeString(link))
	return s.sendEmailContext(ctx, []string{u.Email}, brand+" — password reset", body)
}

// apiResetPassword sets a new password given a valid reset token.
func (s *Server) apiResetPassword(w http.ResponseWriter, r *http.Request) {
	// A link minted before recovery was switched off must not still work, or the switch would only
	// stop new requests. The refusal says nothing about any account: it is a fact about the site, and
	// the token is not even looked at.
	if !s.passwordRecoveryEnabled() {
		jsonError(w, http.StatusForbidden, "password recovery is turned off on this portal")
		return
	}
	var in struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	user := s.verifyResetToken(in.Token)
	if user == "" {
		// Deliberately NOT audited. This path is unauthenticated and has no throttle, so a row here
		// would be a free table-filling primitive for anyone who can POST — and a bad token is
		// overwhelmingly a mail scanner following a link, not an attack. Throttle first, then log.
		jsonError(w, http.StatusBadRequest, "this reset link is invalid or has expired")
		return
	}
	if err := validateNewPassword(in.Password); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	h, err := bcrypt.GenerateFromPassword([]byte(in.Password), 12)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not set password")
		return
	}
	s.recordAuth(r, AuditPasswordReset, user, user, nil)
	if err := s.st.SetUserPassword(user, string(h)); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.revokeMCPTokensOf(r, user, "password_reset"); err != nil {
		log.Printf("mcp: revoke credentials of %s after a password reset: %v", user, err)
		jsonError(w, http.StatusInternalServerError, "the password was reset but access tokens could not be revoked; sign in and revoke them from your account page")
		return
	}
	writeJSON(w, okJSON)
}
