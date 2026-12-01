package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/config"
)

// Sign-in treats the username case-insensitively, the way Google Workspace does: accounts are stored
// folded (see normalizeUsername), so a person who types `GZZ` means the account `gzz`.

func loginAs(t *testing.T, s *Server, username, password string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	w := httptest.NewRecorder()
	s.apiLogin(w, httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(string(body))))
	return w
}

func TestLoginIgnoresTheCaseOfTheTypedUsername(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	h, _ := bcrypt.GenerateFromPassword([]byte("secret123"), bcrypt.MinCost)
	st.UpsertUser(User{Username: "gzz", PasswordHash: string(h), Role: "user"})
	s := &Server{st: st, cfg: &config.Config{SecretKey: "0123456789abcdef0123456789abcdef"}}

	for _, typed := range []string{"gzz", "GZZ", "Gzz", "  GZZ  "} {
		w := loginAs(t, s, typed, "secret123")
		if w.Code != http.StatusOK {
			t.Fatalf("login as %q → %d, want 200 (body %s)", typed, w.Code, w.Body.String())
		}
		// The session belongs to the stored account, never to the spelling that was typed.
		if !strings.Contains(w.Body.String(), `"user":"gzz"`) {
			t.Errorf("login as %q answered for the wrong account: %s", typed, w.Body.String())
		}
	}
	if w := loginAs(t, s, "GZZ", "wrong-password"); w.Code == http.StatusOK {
		t.Error("a wrong password was accepted once the username was folded")
	}
}

// A database written before names were folded may still hold `Alice`. Typing it exactly keeps working.
func TestUserForLoginPrefersTheExactRowThenTheFoldedOne(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	st.UpsertUser(User{Username: "Legacy", Role: "user"})
	st.UpsertUser(User{Username: "gzz", Role: "user"})

	cases := map[string]string{"Legacy": "Legacy", "GZZ": "gzz", " gzz ": "gzz", "nobody": "", "": ""}
	for typed, want := range cases {
		got := ""
		if u := st.UserForLogin(typed); u != nil {
			got = u.Username
		}
		if got != want {
			t.Errorf("UserForLogin(%q) = %q, want %q", typed, got, want)
		}
	}
}
