package app

import (
	"net/http"
	"strings"
)

// faviconICO answers GET /favicon.ico with the site logo. The shell declares its icon with a <link>, but
// favicon services and many clients (an MCP client showing a connector, for one) ask /favicon.ico first;
// without this route that path fell through to the SPA shell and they got an HTML page. The favicon is
// the site logo, like the shell's <link rel="icon">, not the separate PWA app icon.
func (s *Server) faviconICO(w http.ResponseWriter, r *http.Request) {
	logo := s.siteLogo()
	if logo == "" {
		http.Redirect(w, r, "/favicon.svg", http.StatusFound)
		return
	}
	if mime, data, ok := parseImageDataURL(logo); ok {
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(data)
		return
	}
	http.Redirect(w, r, logo, http.StatusFound)
}

// siteLogo is the configured site logo when it passes validation, else "".
func (s *Server) siteLogo() string {
	logo := strings.TrimSpace(s.st.GetSetting("site_logo_url", ""))
	if logo == "" || !validSiteLogoURL(logo) {
		return ""
	}
	return logo
}

// siteIconURL is an absolute URL for the site's icon, for clients that need one (MCP serverInfo.icons).
// A same-origin logo path is joined to base, an external logo is used as is, and a data URL or no logo
// points at /favicon.ico, which serves either.
func (s *Server) siteIconURL(base string) string {
	logo := s.siteLogo()
	switch {
	case strings.HasPrefix(logo, "/"):
		return base + logo
	case strings.HasPrefix(strings.ToLower(logo), "http://"), strings.HasPrefix(strings.ToLower(logo), "https://"):
		return logo
	default:
		return base + "/favicon.ico"
	}
}
