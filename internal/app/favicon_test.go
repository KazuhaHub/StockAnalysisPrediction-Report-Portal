package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func setSettings(t *testing.T, s *Server, kv ...string) {
	t.Helper()
	for i := 0; i+1 < len(kv); i += 2 {
		if err := s.st.SetSetting(kv[i], kv[i+1]); err != nil {
			t.Fatal(err)
		}
	}
}

// /favicon.ico is the first place favicon services and many clients look. It used to fall through to
// the SPA shell, so they got an HTML page and showed no icon (or the parent domain's). It is now a public
// route on the real mux that answers with the site logo, or the default mark when none is set.
func TestFaviconICOIsTheSiteLogo(t *testing.T) {
	t.Parallel()
	s := routeTableServer(t)
	mux := http.NewServeMux()
	s.wireRoutes(mux)
	get := func(method string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, "/favicon.ico", nil))
		return rec
	}
	want := func(name, location string) {
		t.Helper()
		for _, m := range []string{http.MethodGet, http.MethodHead} {
			if rec := get(m); rec.Code != http.StatusFound || rec.Header().Get("Location") != location {
				t.Fatalf("%s %s: %d -> %q, want 302 to %q", name, m, rec.Code, rec.Header().Get("Location"), location)
			}
		}
	}

	want("no logo", "/favicon.svg")
	setSettings(t, s, "site_logo_url", "/site-assets/logo.png")
	want("path logo", "/site-assets/logo.png")
	setSettings(t, s, "site_logo_url", "https://cdn.example.com/logo.png")
	want("external logo", "https://cdn.example.com/logo.png")

	setSettings(t, s, "site_logo_url", "data:image/svg+xml;base64,PHN2Zy8+")
	rec := get(http.MethodGet)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/svg+xml" || rec.Body.String() != "<svg/>" {
		t.Fatalf("data logo: %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	// An inline SVG is active content on the portal's origin: it is served sandboxed.
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") || !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("data logo CSP = %q", csp)
	}

	// The favicon is the site logo, not the PWA icon: a separate app icon does not replace it.
	setSettings(t, s, "site_logo_url", "", "pwa_icon_url", "/site-assets/app.png")
	want("pwa icon only", "/favicon.svg")

	// A value that fails validation is never redirected to.
	setSettings(t, s, "site_logo_url", "javascript:alert(1)")
	want("invalid logo", "/favicon.svg")
}

func TestSiteIconIsAbsolute(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	const base = "https://portal.example.com"
	big := "data:image/png;base64," + strings.Repeat("A", 200000)
	cases := []struct{ logo, src, mime string }{
		{"", base + "/favicon.svg", "image/svg+xml"},
		{"/site-assets/logo.png", base + "/site-assets/logo.png", ""},
		{"https://cdn.example.com/logo.png", "https://cdn.example.com/logo.png", ""},
		{"http://cdn.example.com/logo.png", base + "/favicon.ico", ""},
		{big, base + "/favicon.ico", ""},
		{"javascript:alert(1)", base + "/favicon.svg", "image/svg+xml"},
	}
	for _, c := range cases {
		setSettings(t, s, "site_logo_url", c.logo)
		src, mime := s.siteIcon(base)
		if src != c.src || mime != c.mime {
			t.Errorf("logo %.40q: siteIcon = %q %q, want %q %q", c.logo, src, mime, c.src, c.mime)
		}
	}
}

func TestGetSettingPrefixReadsOnlyTheHead(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	setSettings(t, s, "site_logo_url", "data:image/png;base64,AAAA")
	if got := s.st.GetSettingPrefix("site_logo_url", 5); got != "data:" {
		t.Fatalf("prefix = %q", got)
	}
	if got := s.st.GetSettingPrefix("no_such_key", 5); got != "" {
		t.Fatalf("missing key prefix = %q", got)
	}
}
