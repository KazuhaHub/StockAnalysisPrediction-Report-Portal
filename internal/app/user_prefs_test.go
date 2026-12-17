package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Personal preferences that follow the account (ADR 0053).

func TestUserPreferenceRegistryAcceptsOnlyKnownKeysAndValues(t *testing.T) {
	t.Parallel()
	good := map[string][]string{
		"theme":              {"light", "dark", "auto"},
		"lang":               {"zh-CN", "zh-TW", "en-US", "ja-JP", "fr"},
		"market_colors":      {"red_up", "green_up"},
		"reader.font_size":   {"13", "15", "26"},
		"reader.font_weight": {"400", "500", "600"},
		"reader.wide":        {"true", "false"},
	}
	bad := map[string][]string{
		"theme":              {"", "Dark", "blue"},
		"lang":               {"", "zh_cn", "../x", "en-US-x-very-long-private-tag", strings.Repeat("a", 40)},
		"market_colors":      {"", "RED_UP", "purple_up"},
		"reader.font_size":   {"12", "27", "15.5", "x", ""},
		"reader.font_weight": {"300", "700", "bold"},
		"reader.wide":        {"1", "yes", ""},
		"unknown.key":        {"x"},
	}
	for k, vs := range good {
		for _, v := range vs {
			if err := validatePreference(k, v); err != nil {
				t.Errorf("%s=%q refused: %v", k, v, err)
			}
		}
	}
	for k, vs := range bad {
		for _, v := range vs {
			if err := validatePreference(k, v); err == nil {
				t.Errorf("%s=%q accepted", k, v)
			}
		}
	}
}

func TestUserPreferencesAreWrittenPerKeyAndResetByNull(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	seedFavoriteUser(t, st, "alice")
	seedFavoriteUser(t, st, "bob")

	got, err := st.SetUserPreferences("alice", map[string]*string{"theme": ptr("dark"), "market_colors": ptr("green_up")})
	if err != nil {
		t.Fatal(err)
	}
	if got["theme"] != "dark" || got["market_colors"] != "green_up" || len(got) != 2 {
		t.Fatalf("after first write = %v", got)
	}
	// A second device changes one key: the other stays.
	if _, err := st.SetUserPreferences("alice", map[string]*string{"theme": ptr("light")}); err != nil {
		t.Fatal(err)
	}
	if got := st.UserPreferences("alice"); got["theme"] != "light" || got["market_colors"] != "green_up" {
		t.Fatalf("after one-key write = %v", got)
	}
	// null resets the key to its default by removing the row.
	if _, err := st.SetUserPreferences("alice", map[string]*string{"market_colors": nil}); err != nil {
		t.Fatal(err)
	}
	if got := st.UserPreferences("alice"); len(got) != 1 || got["theme"] != "light" {
		t.Fatalf("after reset = %v", got)
	}
	if got := st.UserPreferences("bob"); len(got) != 0 {
		t.Fatalf("bob sees %v", got)
	}
}

func TestUserPreferencesWriteNothingWhenAnyValueIsRefused(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	seedFavoriteUser(t, st, "alice")
	_, err := st.SetUserPreferences("alice", map[string]*string{"theme": ptr("dark"), "market_colors": ptr("purple_up")})
	var bad *preferenceError
	if !errors.As(err, &bad) || bad.Key != "market_colors" {
		t.Fatalf("err = %v, want a preferenceError naming market_colors", err)
	}
	if got := st.UserPreferences("alice"); len(got) != 0 {
		t.Fatalf("a refused write half-applied: %v", got)
	}
	if _, err := st.SetUserPreferences("alice", map[string]*string{"retired.key": ptr("x")}); !errors.As(err, &bad) {
		t.Fatalf("an unknown key was accepted: %v", err)
	}
}

func TestUserPreferencesSkipKeysThisBuildDoesNotKnow(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	seedFavoriteUser(t, st, "alice")
	// A key a newer release wrote, or one a later release retired, and a value that no longer passes.
	mustExec(t, st, `INSERT INTO user_preferences(username,k,v,updated_at) VALUES('alice','future.key','x','2026-12-17T00:00:00Z')`)
	mustExec(t, st, `INSERT INTO user_preferences(username,k,v,updated_at) VALUES('alice','theme','sepia','2026-12-17T00:00:00Z')`)
	mustExec(t, st, `INSERT INTO user_preferences(username,k,v,updated_at) VALUES('alice','lang','zh-TW','2026-12-17T00:00:00Z')`)
	if got := st.UserPreferences("alice"); len(got) != 1 || got["lang"] != "zh-TW" {
		t.Fatalf("read = %v, want only lang", got)
	}
}

func TestUserPreferencesAreNotWrittenForAnAccountThatIsGone(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	if _, err := st.SetUserPreferences("ghost", map[string]*string{"theme": ptr("dark")}); !errors.Is(err, errPreferenceOwnerGone) {
		t.Fatalf("err = %v, want errPreferenceOwnerGone", err)
	}
	if n := scalar[int](t, st, `SELECT COUNT(*) FROM user_preferences`); n != 0 {
		t.Fatalf("%d rows written for a missing account", n)
	}
}

func TestDeletingAUserSweepsPreferences(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	seedFavoriteUser(t, st, "alice")
	if _, err := st.SetUserPreferences("alice", map[string]*string{"market_colors": ptr("green_up")}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser("alice"); err != nil {
		t.Fatal(err)
	}
	seedFavoriteUser(t, st, "alice")
	if got := st.UserPreferences("alice"); len(got) != 0 {
		t.Fatalf("a reused username inherited preferences: %v", got)
	}
}

func prefsMux(s *Server) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me/preferences", s.requireUserJSON(s.apiMyPreferences))
	mux.HandleFunc("PATCH /api/me/preferences", s.requireUserJSON(s.apiMyPreferencesUpdate))
	return mux
}

func prefsRequest(t *testing.T, s *Server, user, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/me/preferences", strings.NewReader(body))
	if user != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: s.sign(user)})
	}
	rec := httptest.NewRecorder()
	prefsMux(s).ServeHTTP(rec, req)
	return rec
}

func prefsBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	var out struct {
		Preferences map[string]string `json:"preferences"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v (body %s)", err, rec.Body.String())
	}
	return out.Preferences
}

func TestPreferencesAPIReadsAndPatchesTheSessionOwnersOwn(t *testing.T) {
	t.Parallel()
	s := favoriteServer(t)
	if rec := prefsRequest(t, s, "", http.MethodGet, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous read status = %d", rec.Code)
	}
	rec := prefsRequest(t, s, "alice", http.MethodGet, "")
	if rec.Code != http.StatusOK || len(prefsBody(t, rec)) != 0 {
		t.Fatalf("empty read = %d %s", rec.Code, rec.Body.String())
	}
	rec = prefsRequest(t, s, "alice", http.MethodPatch, `{"market_colors":"green_up","theme":"dark"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d %s", rec.Code, rec.Body.String())
	}
	if got := prefsBody(t, rec); got["market_colors"] != "green_up" || got["theme"] != "dark" {
		t.Fatalf("patch answer = %v", got)
	}
	rec = prefsRequest(t, s, "alice", http.MethodPatch, `{"theme":null}`)
	if got := prefsBody(t, rec); len(got) != 1 || got["market_colors"] != "green_up" {
		t.Fatalf("after reset = %v", got)
	}
	if got := prefsBody(t, prefsRequest(t, s, "bob", http.MethodGet, "")); len(got) != 0 {
		t.Fatalf("bob reads %v", got)
	}
}

func TestPreferencesAPIRefusesABadValueAndNamesTheKey(t *testing.T) {
	t.Parallel()
	s := favoriteServer(t)
	for _, body := range []string{`{"market_colors":"purple_up"}`, `{"nope":"x"}`, `{"reader.font_size":15}`, `not json`, `{}`} {
		rec := prefsRequest(t, s, "alice", http.MethodPatch, body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "bad_preference") {
			t.Errorf("%s: status=%d body=%s", body, rec.Code, rec.Body.String())
		}
	}
	if got := prefsBody(t, prefsRequest(t, s, "alice", http.MethodGet, "")); len(got) != 0 {
		t.Fatalf("a refused patch wrote %v", got)
	}
}
