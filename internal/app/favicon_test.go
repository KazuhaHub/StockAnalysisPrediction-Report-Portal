package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// /favicon.ico is the first place favicon services and many clients look. It used to fall through to
// the SPA shell, so they got an HTML page and showed no icon (or the parent domain's). It now answers
// with the site logo, or the default mark when none is set.
func TestFaviconICOIsTheSiteLogo(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	get := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.faviconICO(rec, httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
		return rec
	}

	if rec := get(); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/favicon.svg" {
		t.Fatalf("no logo: %d -> %q, want 302 to the default /favicon.svg", rec.Code, rec.Header().Get("Location"))
	}

	s.st.SetSetting("site_logo_url", "/site-assets/logo.png")
	if rec := get(); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/site-assets/logo.png" {
		t.Fatalf("path logo: %d -> %q", rec.Code, rec.Header().Get("Location"))
	}

	s.st.SetSetting("site_logo_url", "data:image/png;base64,aWNvbg==")
	if rec := get(); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Body.String() != "icon" {
		t.Fatalf("data logo: %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}

	// The favicon is the site logo, not the PWA icon: a separate app icon does not replace it.
	s.st.SetSetting("site_logo_url", "")
	s.st.SetSetting("pwa_icon_url", "/site-assets/app.png")
	if rec := get(); rec.Header().Get("Location") != "/favicon.svg" {
		t.Fatalf("pwa icon leaked into the favicon: %q", rec.Header().Get("Location"))
	}

	// A value that fails validation is never redirected to.
	s.st.SetSetting("site_logo_url", "javascript:alert(1)")
	if rec := get(); rec.Header().Get("Location") != "/favicon.svg" {
		t.Fatalf("invalid logo was used: %q", rec.Header().Get("Location"))
	}
}

func TestSiteIconURLIsAbsolute(t *testing.T) {
	t.Parallel()
	s := newV1Server(t)
	const base = "https://portal.example.com"
	cases := []struct{ logo, want string }{
		{"", base + "/favicon.ico"},
		{"/site-assets/logo.png", base + "/site-assets/logo.png"},
		{"https://cdn.example.com/logo.png", "https://cdn.example.com/logo.png"},
		{"data:image/png;base64,aWNvbg==", base + "/favicon.ico"},
		{"javascript:alert(1)", base + "/favicon.ico"},
	}
	for _, c := range cases {
		s.st.SetSetting("site_logo_url", c.logo)
		if got := s.siteIconURL(base); got != c.want {
			t.Errorf("logo %q: siteIconURL = %q, want %q", c.logo, got, c.want)
		}
	}
}
