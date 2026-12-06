package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The account page's Security and Audit tabs read and act on one account on an administrator's
// behalf. The handlers mirror the self-service ones; these tests pin what differs: the account is
// named in the path, an unknown name is a 404, and every revocation leaves a row naming both parties.

func adminSessionsServer(t *testing.T) *Server {
	t.Helper()
	s := tenancyServer(t)
	s.st.UpsertUser(User{Username: "admin", PasswordHash: "h", Role: "admin"})
	s.st.UpsertUser(User{Username: "alice", PasswordHash: "h", Role: "user"})
	s.st.UpsertUser(User{Username: "bob", PasswordHash: "h", Role: "user"})
	return s
}

func adminCall(h func(http.ResponseWriter, *http.Request, string), method, target, name, id string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(`{}`))
	r.SetPathValue("name", name)
	if id != "" {
		r.SetPathValue("id", id)
	}
	rec := httptest.NewRecorder()
	h(rec, r, "admin")
	return rec
}

func TestAdminListsAnotherAccountsSessions(t *testing.T) {
	t.Parallel()
	s := adminSessionsServer(t)
	a := managedTestCookie(t, s, "alice", "Chrome/130.0", time.Hour)
	managedTestCookie(t, s, "alice", "Firefox/128.0", time.Hour)
	managedTestCookie(t, s, "bob", "Chrome/130.0", time.Hour)

	rec := adminCall(s.apiAdminUserSessions, "GET", "/api/admin/users/alice/sessions", "alice", "")
	var out struct {
		Items []AccountSession `json:"items"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Items) != 2 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	for _, item := range out.Items {
		if item.Current {
			t.Errorf("an administrator reading another account's list holds none of its sessions: %+v", item)
		}
	}
	if got := out.Items[0].ID + out.Items[1].ID; !strings.Contains(got, sessionID(reqWith(a))) {
		t.Errorf("the listed sessions do not include alice's: %v", out.Items)
	}
}

func TestAdminSessionEndpointsAnswer404ForAnUnknownAccount(t *testing.T) {
	t.Parallel()
	s := adminSessionsServer(t)
	for name, h := range map[string]func(http.ResponseWriter, *http.Request, string){
		"list":     s.apiAdminUserSessions,
		"delete":   s.apiAdminUserSessionDelete,
		"revoke":   s.apiAdminUserSessionsRevoke,
		"activity": s.apiAdminUserLoginActivity,
	} {
		if rec := adminCall(h, "GET", "/x", "ghost", "whatever"); rec.Code != http.StatusNotFound {
			t.Errorf("%s of an unknown account → %d, want 404", name, rec.Code)
		}
	}
}

func TestAdminRevokesOneSessionAndItIsAudited(t *testing.T) {
	t.Parallel()
	s := adminSessionsServer(t)
	a := managedTestCookie(t, s, "alice", "Chrome/130.0", time.Hour)
	b := managedTestCookie(t, s, "alice", "Firefox/128.0", time.Hour)
	bob := managedTestCookie(t, s, "bob", "Chrome/130.0", time.Hour)

	// A session id belonging to another account is not found under this one.
	if rec := adminCall(s.apiAdminUserSessionDelete, "DELETE", "/x", "alice", sessionID(reqWith(bob))); rec.Code != 404 {
		t.Fatalf("cross-account revoke → %d, want 404", rec.Code)
	}
	if s.currentActiveUser(reqWith(bob)) != "bob" {
		t.Fatal("bob's session was revoked through alice's path")
	}

	rec := adminCall(s.apiAdminUserSessionDelete, "DELETE", "/x", "alice", sessionID(reqWith(b)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"signed_out":false`) {
		t.Fatalf("revoke → %d %s", rec.Code, rec.Body.String())
	}
	if s.currentActiveUser(reqWith(b)) != "" {
		t.Error("the revoked cookie still authenticates")
	}
	if s.currentActiveUser(reqWith(a)) != "alice" {
		t.Error("revoking one session ended another")
	}
	// Revoking it again finds nothing.
	if rec := adminCall(s.apiAdminUserSessionDelete, "DELETE", "/x", "alice", sessionID(reqWith(b))); rec.Code != 404 {
		t.Errorf("second revoke → %d, want 404", rec.Code)
	}
	rows, total := s.st.ListAudit(AuditFilter{Action: AuditSessionRevoke})
	if total != 1 || rows[0].Actor != "admin" || rows[0].TargetType != "user" || rows[0].TargetID != "alice" {
		t.Fatalf("audit = %+v (total %d), want one row by admin about alice", rows, total)
	}
}

func TestAdminSignsAnAccountOutEverywhereAndItIsAudited(t *testing.T) {
	t.Parallel()
	s := adminSessionsServer(t)
	a := managedTestCookie(t, s, "alice", "Chrome/130.0", time.Hour)
	b := managedTestCookie(t, s, "alice", "Firefox/128.0", time.Hour)
	legacy := s.sign("alice")
	bob := managedTestCookie(t, s, "bob", "Chrome/130.0", time.Hour)

	rec := adminCall(s.apiAdminUserSessionsRevoke, "POST", "/x", "alice", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"signed_out":false`) {
		t.Fatalf("revoke all → %d %s", rec.Code, rec.Body.String())
	}
	for _, c := range []string{a, b, legacy} {
		if s.currentActiveUser(reqWith(c)) != "" {
			t.Error("a cookie survived the account-wide sign-out")
		}
	}
	if s.currentActiveUser(reqWith(bob)) != "bob" {
		t.Error("signing alice out ended bob's session")
	}
	rows, total := s.st.ListAudit(AuditFilter{Action: AuditSessionsRevoke})
	if total != 1 || rows[0].Actor != "admin" || rows[0].TargetID != "alice" {
		t.Fatalf("audit = %+v (total %d), want one row by admin about alice", rows, total)
	}
}

func TestAdminLoginActivityIsTheNamedAccountsOwn(t *testing.T) {
	t.Parallel()
	s := adminSessionsServer(t)
	s.st.WriteAudit(AuditEntry{Actor: "alice", Action: AuditLogin, TargetType: "user", TargetID: "alice", At: "2026-09-27T17:00:00Z", IP: "198.51.100.7", Detail: `{"method":"password"}`})
	s.st.WriteAudit(AuditEntry{Actor: "bob", Action: AuditLogin, TargetType: "user", TargetID: "bob", At: "2026-09-27T18:00:00Z", IP: "203.0.113.9", Detail: `{"method":"sso"}`})

	rec := adminCall(s.apiAdminUserLoginActivity, "GET", "/api/admin/users/alice/login-activity?limit=10", "alice", "")
	var out struct {
		Items []struct {
			IP     string `json:"ip"`
			Method string `json:"method"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("activity → %d %s", rec.Code, rec.Body.String())
	}
	if out.Total != 1 || len(out.Items) != 1 || out.Items[0].IP != "198.51.100.7" || out.Items[0].Method != "password" {
		t.Fatalf("activity = %+v, want only alice's sign-in", out)
	}
}

func TestAuditAccountFilterMatchesActorOrTarget(t *testing.T) {
	t.Parallel()
	s := adminSessionsServer(t)
	w := func(actor, action, targetType, target string) {
		s.st.WriteAudit(AuditEntry{Actor: actor, Action: action, TargetType: targetType, TargetID: target})
	}
	w("alice", AuditLogin, "user", "alice")        // acted, and is the target
	w("admin", AuditUserChange, "user", "alice")   // done to her
	w("alice", AuditUserChange, "user", "bob")     // done by her
	w("", AuditLoginFailed, "user", "alice")       // tried, nobody authenticated
	w("admin", AuditUserChange, "user", "bob")     // unrelated
	w("admin", AuditTokenDelete, "token", "alice") // a token that happens to share her name

	rows, total := s.st.ListAudit(AuditFilter{Account: "alice"})
	if total != 4 || len(rows) != 4 {
		t.Fatalf("account filter → %d rows, want 4: %+v", total, rows)
	}
	for _, row := range rows {
		if row.TargetType == "token" {
			t.Errorf("an object of another type with the same id matched: %+v", row)
		}
	}
}
