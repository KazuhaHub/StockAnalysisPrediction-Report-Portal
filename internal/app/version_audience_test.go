package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Who sees the build label (version_audience). It defaults to administrators: a reader has no use for
// a build number, and the label is the portal's only place that shows it. An administrator can widen
// it to everyone. The decision is resolved per account into /api/me, so the public /api/site key set
// stays frozen (TestPublicSiteSettingsKeySetIsFrozen).

func adminSettingsJSON(t *testing.T, s *Server) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	s.apiAdminSettings(rec, httptest.NewRequest(http.MethodGet, "/api/admin/settings", nil), "admin")
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode admin settings: %v", err)
	}
	return out
}

func TestVersionLabelDefaultsToAdministratorsOnly(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	s.st.UpsertUser(User{Username: "boss", Role: "admin"})
	s.st.UpsertUser(User{Username: "reader", Role: "user"})

	if got := adminSettingsJSON(t, s)["versionAudience"]; got != "admins" {
		t.Fatalf("default versionAudience=%v, want admins", got)
	}
	if s.meJSON("boss")["show_version"] != true {
		t.Error("an administrator lost the version label")
	}
	if s.meJSON("reader")["show_version"] != false {
		t.Error("a reader sees the version label by default")
	}

	if rec := postSettingsJSON(t, s, map[string]any{"versionAudience": "everyone"}); rec.Code != http.StatusOK {
		t.Fatalf("save everyone status=%d body=%s", rec.Code, rec.Body.String())
	}
	if s.meJSON("reader")["show_version"] != true {
		t.Error("audience everyone did not reach a reader")
	}

	rec := postSettingsJSON(t, s, map[string]any{"siteTitle": "must not save", "versionAudience": "readers"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid audience status=%d, want 400", rec.Code)
	}
	if s.st.GetSetting("site_title", "") != "" || adminSettingsJSON(t, s)["versionAudience"] != "everyone" {
		t.Error("an invalid audience half-applied the save")
	}
	if _, leaked := publicSiteSettings(t, s)["versionAudience"]; leaked {
		t.Error("the audience setting leaked into the public site payload")
	}
}
