package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// GET /api/v1/now is the portal's authoritative clock: a UTC instant plus the
// civil date in the configured panel timezone. Dify anchors "today" here so a
// UTC-only sandbox clock can't mis-date a China-market report by a day.
func TestV1Now(t *testing.T) {
	t.Parallel()
	s := seedDedupServer(t) // provides tok-query + tok-ingest

	call := func(token string) (*httptest.ResponseRecorder, map[string]any) {
		req := httptest.NewRequest("GET", "/api/v1/now", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		s.v1Now(rec, req)
		var m map[string]any
		if rec.Body.Len() > 0 {
			if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
				t.Fatalf("not JSON: %q", rec.Body.String())
			}
		}
		return rec, m
	}

	// scope: reads need reports:read; a legacy ingest token keeps its write-only behaviour (ADR 0054) and anon is rejected
	if rec, _ := call("tok-query"); rec.Code != http.StatusOK {
		t.Fatalf("query token: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec, _ := call("tok-ingest"); rec.Code != http.StatusForbidden {
		t.Errorf("ingest token on /now: status=%d, want 403", rec.Code)
	}
	if rec, _ := call(""); rec.Code != http.StatusUnauthorized {
		t.Errorf("anon on /now: status=%d, want 401", rec.Code)
	}

	// default (no setting): utc is RFC3339 Z, date is a valid YYYY-MM-DD
	_, m := call("tok-query")
	if m["ok"] != true {
		t.Fatalf("ok=%v", m["ok"])
	}
	utc, _ := m["utc"].(string)
	if ts, err := time.Parse(time.RFC3339, utc); err != nil || utc == "" || utc[len(utc)-1] != 'Z' {
		t.Errorf("utc=%q not RFC3339 Z (%v)", utc, err)
	} else if time.Since(ts) > time.Minute {
		t.Errorf("utc=%q not ~now", utc)
	}
	if d, _ := m["date"].(string); !validReportDate(d) {
		t.Errorf("date=%q not YYYY-MM-DD", m["date"])
	}

	// timezone=UTC → date/datetime resolve in UTC
	s.st.SetSetting("timezone", "UTC")
	_, m = call("tok-query")
	if m["tz"] != "UTC" {
		t.Errorf("tz=%v, want UTC", m["tz"])
	}
	if want := time.Now().UTC().Format("2006-01-02"); m["date"] != want {
		t.Errorf("date=%v, want %v (UTC)", m["date"], want)
	}

	// timezone=Asia/Shanghai → civil date resolves in CST (the business zone)
	s.st.SetSetting("timezone", "Asia/Shanghai")
	_, m = call("tok-query")
	if m["tz"] != "Asia/Shanghai" {
		t.Errorf("tz=%v, want Asia/Shanghai", m["tz"])
	}
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		if want := time.Now().In(loc).Format("2006-01-02"); m["date"] != want {
			t.Errorf("date=%v, want %v (Shanghai)", m["date"], want)
		}
	}

	// invalid tz still returns 200 with a valid date (falls back to system)
	s.st.SetSetting("timezone", "Not/AZone")
	if rec, m2 := call("tok-query"); rec.Code != http.StatusOK || !validReportDate(m2["date"].(string)) {
		t.Errorf("invalid tz should fall back: status=%d date=%v", rec.Code, m2["date"])
	}
}

// The panel timezone is admin-editable via /api/admin/settings: valid IANA zones
// persist, invalid ones are rejected without clobbering, and an omitted field is
// left untouched (so saving legacy-import settings never wipes the timezone).
func TestTimezoneSetting(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	save := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/admin/settings", strings.NewReader(payload))
		rec := httptest.NewRecorder()
		s.apiSettingsSave(rec, req, "admin")
		return rec
	}

	if rec := save(`{"Timezone":"Asia/Tokyo"}`); rec.Code != http.StatusOK {
		t.Fatalf("save valid tz: %d body=%s", rec.Code, rec.Body.String())
	}
	if s.st.GetSetting("timezone", "") != "Asia/Tokyo" || s.panelLocation().String() != "Asia/Tokyo" {
		t.Errorf("tz not persisted/applied: %q", s.st.GetSetting("timezone", ""))
	}

	// invalid zone → 400, existing value preserved
	if rec := save(`{"Timezone":"Nope/Zone"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid tz: status=%d, want 400", rec.Code)
	}
	if s.st.GetSetting("timezone", "") != "Asia/Tokyo" {
		t.Errorf("invalid save clobbered tz to %q", s.st.GetSetting("timezone", ""))
	}

	// omitted Timezone field → tz untouched (legacy settings save path); and the
	// legacy field it did send is applied.
	if rec := save(`{"OldBase":"http://x"}`); rec.Code != http.StatusOK {
		t.Fatalf("legacy save: %d", rec.Code)
	}
	if s.st.GetSetting("timezone", "") != "Asia/Tokyo" {
		t.Errorf("omitted Timezone wiped the setting to %q", s.st.GetSetting("timezone", ""))
	}
	if s.st.GetSetting("old_base", "") != "http://x" {
		t.Errorf("oldBase not applied: %q", s.st.GetSetting("old_base", ""))
	}

	// converse: a timezone-only save must not wipe the legacy creds
	if rec := save(`{"Timezone":"Asia/Shanghai"}`); rec.Code != http.StatusOK {
		t.Fatalf("tz-only save: %d", rec.Code)
	}
	if s.st.GetSetting("old_base", "") != "http://x" {
		t.Errorf("tz-only save wiped old_base to %q", s.st.GetSetting("old_base", ""))
	}

	// explicit empty → clears to system default
	if rec := save(`{"Timezone":""}`); rec.Code != http.StatusOK {
		t.Fatalf("clear tz: %d", rec.Code)
	}
	if s.panelLocation() != time.Local {
		t.Errorf("cleared tz should fall back to system, got %v", s.panelLocation())
	}

	// GET exposes the current timezone for the UI
	grec := httptest.NewRecorder()
	s.apiAdminSettings(grec, httptest.NewRequest("GET", "/api/admin/settings", nil), "admin")
	var m map[string]any
	json.Unmarshal(grec.Body.Bytes(), &m)
	if _, ok := m["timezone"]; !ok {
		t.Errorf("admin settings must include timezone; got %v", m)
	}
}

func TestSiteSettings(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	save := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/admin/settings", strings.NewReader(payload))
		rec := httptest.NewRecorder()
		s.apiSettingsSave(rec, req, "admin")
		return rec
	}
	get := func(h func(http.ResponseWriter, *http.Request), path string) map[string]any {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("%s not JSON: %v", path, err)
		}
		return m
	}

	pub := get(s.apiSite, "/api/site")
	if pub["siteTitle"] != "" || pub["siteLogoUrl"] != "" || pub["footerText"] != "" ||
		pub["footerShowInfo"] != true || pub["footerShowVersion"] != true ||
		pub["versionDisplay"] != "footer" ||
		pub["pwaEnabled"] != true || pub["pwaIconUrl"] != "" {
		t.Fatalf("default site settings = %v, want empty overrides", pub)
	}

	if rec := save(`{"siteTitle":" 智研平台 ","siteLogoUrl":"/brand/logo.png","footerText":"© 智研平台","footerShowInfo":false,"footerShowVersion":false,"pwaEnabled":true,"pwaIconUrl":"/brand/app.png","announcementEnabled":true,"announcementPopup":true,"announcementLevel":"warning","announcementTitle":"节点维护","announcementContent":"今晚 22:00 开始维护。"}`); rec.Code != http.StatusOK {
		t.Fatalf("save site settings: %d body=%s", rec.Code, rec.Body.String())
	}
	if got := s.st.GetSetting("site_title", ""); got != "智研平台" {
		t.Errorf("site_title=%q", got)
	}
	if got := s.st.GetSetting("site_logo_url", ""); got != "/brand/logo.png" {
		t.Errorf("site_logo_url=%q", got)
	}
	if got := s.st.GetSetting("footer_text", ""); got != "© 智研平台" {
		t.Errorf("footer_text=%q", got)
	}
	if settingBool(s.st.GetSetting("footer_show_info", ""), true) || settingBool(s.st.GetSetting("footer_show_version", ""), true) {
		t.Errorf("footer visibility settings not saved")
	}
	if got := s.st.GetSetting("pwa_icon_url", ""); got != "/brand/app.png" {
		t.Errorf("pwa_icon_url=%q", got)
	}
	if !settingBool(s.st.GetSetting("announcement_enabled", ""), false) ||
		!settingBool(s.st.GetSetting("announcement_popup", ""), false) ||
		s.st.GetSetting("announcement_level", "") != "warning" ||
		s.st.GetSetting("announcement_title", "") != "节点维护" ||
		s.st.GetSetting("announcement_content", "") != "今晚 22:00 开始维护。" {
		t.Errorf("announcement settings not saved")
	}

	// The five announcement_* keys are still WRITTEN by this endpoint for one more release line
	// (checked above), but they are no longer PUBLISHED by either payload: announcements are rows
	// now and are served, per reader, from /api/announcements (ADR 0025). What that must never
	// regress into is pinned by TestPublicSiteSettingsKeySetIsFrozen.
	admin := get(func(w http.ResponseWriter, r *http.Request) { s.apiAdminSettings(w, r, "admin") }, "/api/admin/settings")
	if admin["siteTitle"] != "智研平台" || admin["siteLogoUrl"] != "/brand/logo.png" ||
		admin["footerText"] != "© 智研平台" || admin["footerShowInfo"] != false || admin["footerShowVersion"] != false ||
		admin["versionDisplay"] != "hidden" ||
		admin["pwaEnabled"] != true || admin["pwaIconUrl"] != "/brand/app.png" {
		t.Errorf("admin settings missing site fields: %v", admin)
	}
	pub = get(s.apiSite, "/api/site")
	if pub["siteTitle"] != "智研平台" || pub["siteLogoUrl"] != "/brand/logo.png" ||
		pub["footerText"] != "© 智研平台" || pub["footerShowInfo"] != false || pub["footerShowVersion"] != false ||
		pub["versionDisplay"] != "hidden" ||
		pub["pwaEnabled"] != true || pub["pwaIconUrl"] != "/brand/app.png" {
		t.Errorf("public site settings = %v", pub)
	}

	if rec := save(`{"siteTitle":"不应保存","siteLogoUrl":"javascript:alert(1)"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid logo status=%d, want 400", rec.Code)
	}
	if got := s.st.GetSetting("site_title", ""); got != "智研平台" {
		t.Errorf("invalid save half-applied title: %q", got)
	}

	longFooter := `{"footerText":"` + strings.Repeat("x", maxFooterTextRunes+1) + `","footerShowInfo":true}`
	if rec := save(longFooter); rec.Code != http.StatusBadRequest {
		t.Errorf("long footer status=%d, want 400", rec.Code)
	}
	if settingBool(s.st.GetSetting("footer_show_info", ""), true) {
		t.Errorf("invalid footer save half-applied visibility")
	}

	if rec := save(`{"announcementLevel":"critical","announcementTitle":"不应保存"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid announcement level status=%d, want 400", rec.Code)
	}
	if got := s.st.GetSetting("announcement_title", ""); got != "节点维护" {
		t.Errorf("invalid announcement save half-applied title: %q", got)
	}

	if rec := save(`{"siteTitle":"","siteLogoUrl":"","footerText":"","footerShowInfo":true,"footerShowVersion":true,"pwaIconUrl":"","announcementEnabled":false,"announcementPopup":false,"announcementLevel":"","announcementTitle":"","announcementContent":""}`); rec.Code != http.StatusOK {
		t.Fatalf("clear site settings: %d body=%s", rec.Code, rec.Body.String())
	}
	if s.st.GetSetting("site_title", "x") != "" || s.st.GetSetting("site_logo_url", "x") != "" ||
		s.st.GetSetting("footer_text", "x") != "" || s.st.GetSetting("pwa_icon_url", "x") != "" ||
		s.st.GetSetting("announcement_title", "x") != "" || s.st.GetSetting("announcement_content", "x") != "" {
		t.Errorf("clear did not empty site settings")
	}
	if !settingBool(s.st.GetSetting("footer_show_info", ""), false) || !settingBool(s.st.GetSetting("footer_show_version", ""), false) {
		t.Errorf("clear did not restore footer visibility")
	}
	if settingBool(s.st.GetSetting("announcement_enabled", ""), true) || normalizeAnnouncementLevel(s.st.GetSetting("announcement_level", "")) != "notice" {
		t.Errorf("clear did not disable announcement")
	}
	if settingBool(s.st.GetSetting("announcement_popup", ""), true) {
		t.Errorf("clear did not disable announcement popup")
	}
}

func TestPWAManifestAndIcon(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	s.st.SetSetting("site_title", "智研平台")

	rec := httptest.NewRecorder()
	s.pwaManifest(rec, httptest.NewRequest("GET", "/manifest.webmanifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status=%d body=%s", rec.Code, rec.Body.String())
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("manifest JSON: %v", err)
	}
	if m["name"] != "智研平台" || m["display"] != "standalone" || m["start_url"] != "/" ||
		m["id"] != "/" || m["prefer_related_applications"] != false {
		t.Errorf("manifest = %v", m)
	}

	// The default icon is a raster PNG (browsers won't treat an SVG advertised at fixed
	// pixel sizes as installable).
	rec = httptest.NewRecorder()
	s.pwaIcon(rec, httptest.NewRequest("GET", "/pwa-icon", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "image/png") {
		t.Fatalf("default icon status=%d type=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	s.st.SetSetting("pwa_icon_url", "data:image/png;base64,aWNvbg==")
	rec = httptest.NewRecorder()
	s.pwaIcon(rec, httptest.NewRequest("GET", "/pwa-icon", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Body.String() != "icon" {
		t.Fatalf("data icon status=%d type=%q body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}

	s.st.SetSetting("pwa_enabled", "false")
	rec = httptest.NewRecorder()
	s.pwaManifest(rec, httptest.NewRequest("GET", "/manifest.webmanifest", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled manifest status=%d, want 404", rec.Code)
	}
}

// panelLocation resolves the configured panel tz, falling back to the system
// zone (time.Local) when unset or invalid.
func TestPanelLocation(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	if s.panelLocation() != time.Local {
		t.Errorf("default panelLocation = %v, want time.Local", s.panelLocation())
	}
	s.st.SetSetting("timezone", "UTC")
	if s.panelLocation().String() != "UTC" {
		t.Errorf("panelLocation = %v, want UTC", s.panelLocation())
	}
	s.st.SetSetting("timezone", "garbage/zone")
	if s.panelLocation() != time.Local {
		t.Errorf("invalid tz should fall back to time.Local, got %v", s.panelLocation())
	}
}
