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
		writeInlineIcon(w, mime, data)
		return
	}
	http.Redirect(w, r, logo, http.StatusFound)
}

// writeInlineIcon serves an admin-supplied image from a data URL. It may be an SVG, which is active
// content when opened on the portal's own origin, so it is sandboxed like the platform app icons.
func writeInlineIcon(w http.ResponseWriter, mime string, data []byte) {
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Write(data)
}

// siteLogo is the configured site logo when it passes validation, else "".
func (s *Server) siteLogo() string {
	logo := strings.TrimSpace(s.st.GetSetting("site_logo_url", ""))
	if logo == "" || !validSiteLogoURL(logo) {
		return ""
	}
	return logo
}

// siteIcon is an absolute URL and MIME type for the site's icon, for clients that need one (MCP
// serverInfo.icons). It runs on every MCP request, so it reads only the head of the setting unless the
// logo is a URL: a data URL can be a megabyte. A same-origin logo path is joined to base and an external
// https logo is used as is. A data URL, or an external http logo a careful client would refuse, points at
// /favicon.ico, which serves either. With no logo it is the bundled default mark.
func (s *Server) siteIcon(base string) (src, mime string) {
	head := strings.ToLower(strings.TrimSpace(s.st.GetSettingPrefix("site_logo_url", 16)))
	switch {
	case head == "":
		return base + "/favicon.svg", "image/svg+xml"
	case strings.HasPrefix(head, "data:"):
		return base + "/favicon.ico", ""
	}
	logo := s.siteLogo()
	switch {
	case logo == "":
		return base + "/favicon.svg", "image/svg+xml"
	case strings.HasPrefix(logo, "/"):
		return base + logo, ""
	case strings.HasPrefix(strings.ToLower(logo), "https://"):
		return logo, ""
	default:
		return base + "/favicon.ico", ""
	}
}
