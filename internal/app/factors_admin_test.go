package app

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// An administrator can see an account's second factors and remove them, never enrol one or read a
// secret. Removal follows the self-service path: it clears the factor and writes an audit row, and
// it does not end the account's sessions (the self-service path does not either).

func factorsServer(t *testing.T) *Server {
	t.Helper()
	s := adminSessionsServer(t)
	if err := s.st.SetTOTPSecret("alice", "sealed-secret"); err != nil {
		t.Fatal(err)
	}
	if err := s.st.EnableTOTP("alice", `["h1","h2","h3"]`); err != nil {
		t.Fatal(err)
	}
	s.st.AddPasskey("alice", "YubiKey", fakeCred("cred-a", 0))
	s.st.AddPasskey("alice", "Laptop", fakeCred("cred-b", 0))
	s.st.AddPasskey("bob", "Phone", fakeCred("cred-c", 0))
	return s
}

type factorsView struct {
	TOTP struct {
		Enabled bool   `json:"enabled"`
		Since   string `json:"since"`
	} `json:"totp"`
	Passkeys []struct {
		ID    int64  `json:"id"`
		Label string `json:"label"`
	} `json:"passkeys"`
	RecoveryCodesLeft int  `json:"recovery_codes_left"`
	Required          bool `json:"required"`
	Federated         bool `json:"federated"`
}

func readFactors(t *testing.T, s *Server, name string) factorsView {
	t.Helper()
	rec := adminCall(s.apiAdminUserFactors, "GET", "/x", name, "")
	var v factorsView
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &v) != nil {
		t.Fatalf("factors → %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sealed-secret") || strings.Contains(rec.Body.String(), "h1") {
		t.Fatalf("the response carries a secret or a recovery hash: %s", rec.Body.String())
	}
	return v
}

func TestAdminSeesAnAccountsFactors(t *testing.T) {
	t.Parallel()
	s := factorsServer(t)
	v := readFactors(t, s, "alice")
	if !v.TOTP.Enabled || v.TOTP.Since == "" || v.RecoveryCodesLeft != 3 || len(v.Passkeys) != 2 {
		t.Fatalf("alice = %+v, want TOTP on since a date, 3 codes, 2 passkeys", v)
	}
	if v.Required {
		t.Error("nothing requires a second factor by default")
	}
	// A required account says so, and so does the policy that makes it so.
	s.st.SetSetting(setRequire2FAForStaff, "1")
	if !readFactors(t, s, "admin").Required {
		t.Error("an administrator is required to hold a second factor once the staff policy is on")
	}
	b := readFactors(t, s, "bob")
	if b.TOTP.Enabled || b.RecoveryCodesLeft != 0 || len(b.Passkeys) != 1 {
		t.Fatalf("bob = %+v, want only his own passkey", b)
	}
}

func TestAdminFactorEndpointsAnswer404ForAnUnknownAccountOrFactor(t *testing.T) {
	t.Parallel()
	s := factorsServer(t)
	for name, h := range map[string]func(http.ResponseWriter, *http.Request, string){
		"factors": s.apiAdminUserFactors,
		"passkey": s.apiAdminUserPasskeyDelete,
		"totp":    s.apiAdminUserTOTPReset,
		"reset":   s.apiAdminUserFactorsReset,
	} {
		if rec := adminCall(h, "GET", "/x", "ghost", "1"); rec.Code != http.StatusNotFound {
			t.Errorf("%s of an unknown account → %d, want 404", name, rec.Code)
		}
	}
	// A passkey that belongs to somebody else is not found under this account, and survives.
	bobKey := readFactors(t, s, "bob").Passkeys[0].ID
	if rec := adminCall(s.apiAdminUserPasskeyDelete, "DELETE", "/x", "alice", strconv.FormatInt(bobKey, 10)); rec.Code != 404 {
		t.Errorf("another account's passkey → %d, want 404", rec.Code)
	}
	if len(readFactors(t, s, "bob").Passkeys) != 1 {
		t.Error("bob's passkey was removed through alice's path")
	}
	// Resetting a TOTP that was never enrolled finds nothing.
	if rec := adminCall(s.apiAdminUserTOTPReset, "DELETE", "/x", "bob", ""); rec.Code != 404 {
		t.Errorf("TOTP reset on an account without one → %d, want 404", rec.Code)
	}
}

func TestAdminRemovesOnePasskeyAndItIsAudited(t *testing.T) {
	t.Parallel()
	s := factorsServer(t)
	cookie := managedTestCookie(t, s, "alice", "Chrome/130.0", time.Hour)
	id := readFactors(t, s, "alice").Passkeys[0].ID
	if rec := adminCall(s.apiAdminUserPasskeyDelete, "DELETE", "/x", "alice", strconv.FormatInt(id, 10)); rec.Code != 200 {
		t.Fatalf("remove → %d %s", rec.Code, rec.Body.String())
	}
	v := readFactors(t, s, "alice")
	if len(v.Passkeys) != 1 || v.Passkeys[0].ID == id || !v.TOTP.Enabled {
		t.Fatalf("after = %+v, want the other passkey and TOTP untouched", v)
	}
	rows, total := s.st.ListAudit(AuditFilter{Action: AuditMFAChange})
	if total != 1 || rows[0].Actor != "admin" || rows[0].TargetID != "alice" || !strings.Contains(rows[0].Detail, "passkey") {
		t.Fatalf("audit = %+v, want one row by admin about alice naming the passkey", rows)
	}
	if s.currentActiveUser(reqWith(cookie)) != "alice" {
		t.Error("removing a factor ended the account's session, which the self-service path does not do")
	}
}

func TestAdminResetsTOTPAndItIsAudited(t *testing.T) {
	t.Parallel()
	s := factorsServer(t)
	if rec := adminCall(s.apiAdminUserTOTPReset, "DELETE", "/x", "alice", ""); rec.Code != 200 {
		t.Fatalf("reset → %d %s", rec.Code, rec.Body.String())
	}
	v := readFactors(t, s, "alice")
	if v.TOTP.Enabled || v.RecoveryCodesLeft != 0 || len(v.Passkeys) != 2 {
		t.Fatalf("after = %+v, want TOTP and its recovery codes gone, passkeys kept", v)
	}
	if s.st.TOTPSecret("alice") != "" {
		t.Error("the sealed secret survived, so re-enabling would not start from a fresh one")
	}
	rows, total := s.st.ListAudit(AuditFilter{Action: AuditMFAChange})
	if total != 1 || rows[0].Actor != "admin" || !strings.Contains(rows[0].Detail, "totp") {
		t.Fatalf("audit = %+v", rows)
	}
}

func TestAdminResetsEveryFactorAndTheEnrolmentHoldReturns(t *testing.T) {
	t.Parallel()
	s := factorsServer(t)
	s.st.SetSetting(setRequire2FAForStaff, "1")
	s.st.UpsertUser(User{Username: "boss", PasswordHash: "h", Role: "admin"})
	s.st.AddPasskey("boss", "Key", fakeCred("cred-boss", 0))
	if held, _ := s.mustEnrollFor(t.Context(), "boss"); held {
		t.Fatal("an enrolled administrator must not be held")
	}
	rec := adminCall(s.apiAdminUserFactorsReset, "POST", "/x", "boss", "")
	if rec.Code != 200 {
		t.Fatalf("reset all → %d %s", rec.Code, rec.Body.String())
	}
	if held, _ := s.mustEnrollFor(t.Context(), "boss"); !held {
		t.Error("after a reset the required account is held at the enrolment wall again")
	}
	// A second reset has nothing to remove and writes nothing more.
	adminCall(s.apiAdminUserFactorsReset, "POST", "/x", "boss", "")
	if _, total := s.st.ListAudit(AuditFilter{Action: AuditMFAChange, TargetID: "boss"}); total != 1 {
		t.Errorf("audit rows for boss = %d, want 1", total)
	}

	if rec := adminCall(s.apiAdminUserFactorsReset, "POST", "/x", "alice", ""); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	v := readFactors(t, s, "alice")
	if v.TOTP.Enabled || len(v.Passkeys) != 0 || v.RecoveryCodesLeft != 0 {
		t.Fatalf("alice after reset = %+v", v)
	}
	if len(readFactors(t, s, "bob").Passkeys) != 1 {
		t.Error("resetting alice removed bob's passkey")
	}
}
