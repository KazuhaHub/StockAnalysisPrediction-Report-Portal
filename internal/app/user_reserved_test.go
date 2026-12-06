package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// "system" is the actor of rows the portal writes itself, and the audit log's default view hides
// that actor. An account with that name would have its own actions filed under the system and
// vanish from the default view, so no creation path may hand the name out.

var reservedSpellings = []string{"system", "System", "SYSTEM", "  system  "}

func TestReservedUsername(t *testing.T) {
	t.Parallel()
	for _, n := range reservedSpellings {
		if !isReservedUsername(n) {
			t.Errorf("%q should be reserved", n)
		}
	}
	for _, n := range []string{"", "systems", "sys", "system2", "a@system"} {
		if isReservedUsername(n) {
			t.Errorf("%q should not be reserved", n)
		}
	}
}

func TestStoreRefusesTheReservedUsername(t *testing.T) {
	forAuditDrivers(t, func(t *testing.T, st *Store) {
		for _, n := range reservedSpellings {
			if err := st.UpsertUser(User{Username: n, PasswordHash: "x", Role: "user"}); err == nil {
				t.Errorf("UpsertUser(%q) succeeded", n)
			}
			if err := st.createOUAccount(n, "x", "user", "", "", "", 0); err == nil {
				t.Errorf("createOUAccount(%q) succeeded", n)
			}
		}
		if st.UsernameTaken("system") && st.GetUser("system") != nil {
			t.Error("a system account exists")
		}
	})
}

func TestAdminAddUserRefusesTheReservedUsername(t *testing.T) {
	t.Parallel()
	s := auditServer(t)
	for _, n := range reservedSpellings {
		rec := httptest.NewRecorder()
		body := `{"username":"` + n + `","password":"correct-horse-battery"}`
		req := httptest.NewRequest(http.MethodPost, "/api/admin/users", strings.NewReader(body))
		s.apiUserAdd(rec, req, "admin")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("admin add %q = %d %s, want 400", n, rec.Code, rec.Body.String())
		}
	}
	if s.st.GetUser("system") != nil {
		t.Error("a system account was created")
	}
}

func TestAddUserCLIRefusesTheReservedUsername(t *testing.T) {
	t.Parallel()
	cfgPath := writeTestConfig(t, filepath.Join(t.TempDir(), "portal.db"))
	if err := AddUser(cfgPath, "System", "correct-horse-battery", false); err == nil {
		t.Fatal("AddUser created the reserved account")
	}
}
