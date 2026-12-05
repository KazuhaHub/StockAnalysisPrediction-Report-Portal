package app

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"html"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/version"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/web"
)

// The title baked into the built index.html; replaced at serve time with the configured
// site title so the tab never flashes the default before the SPA boots.
const defaultSiteTitle = "研报门户"

// spaBranding supplies the per-request site title and favicon href injected into the shell.
type spaBranding func() (title, faviconHref string)

// distContentType maps embedded-asset extensions to their MIME type. Needed when
// serving a precompressed asset directly (bypassing http.FileServer's sniffing).
var distContentType = map[string]string{
	".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".html": "text/html; charset=utf-8",
	".json": "application/json", ".svg": "image/svg+xml", ".map": "application/json",
	".txt": "text/plain; charset=utf-8", ".xml": "application/xml",
}

// spaHandler serves the embedded SPA: real files (JS/CSS/img) as-is, and
// index.html for every unknown path so the React router can handle deep links
// (e.g. /stock/300750, /manage/...).
func (s *Server) spaHandler() http.HandlerFunc {
	sub, err := web.FS()
	if err != nil {
		log.Printf("web dist embed: %v", err)
		return func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "web assets unavailable", http.StatusInternalServerError)
		}
	}
	// Inject the configured site title + logo into the shell so the first paint is already
	// branded (no flash of the default title / default favicon).
	brand := func() (string, string) {
		title := strings.TrimSpace(s.st.GetSetting("site_title", ""))
		if title == "" {
			title = defaultSiteTitle
		}
		return title, strings.TrimSpace(s.st.GetSetting("site_logo_url", ""))
	}
	return spaHandlerFSWithBootstrap(sub, brand, version.Commit, s.siteSettingsJSON)
}

// spaHandlerFS builds the handler over a given filesystem (injectable for tests).
// Every gzip-eligible file is pre-compressed once here (the embedded dist is a
// couple MB and immutable for the process lifetime) instead of on every request —
// the ~1.2 MB antd vendor chunk alone previously cost several hundred ms of CPU to
// re-gzip per request, directly adding to that asset's time-to-first-byte.
func spaHandlerFS(sub fs.FS, brand spaBranding, swVersion string) http.HandlerFunc {
	return spaHandlerFSWithBootstrap(sub, brand, swVersion, nil)
}

// spaHandlerFSWithBootstrap is spaHandlerFS with the public site settings embedded in the shell: the SPA reads them
// synchronously on start, so its first paint is already branded and never waits for /api/site.
func spaHandlerFSWithBootstrap(sub fs.FS, brand spaBranding, swVersion string, bootstrap func() map[string]any) http.HandlerFunc {
	index, ierr := fs.ReadFile(sub, "index.html")
	fileServer := http.FileServer(http.FS(sub))
	gzipped := precompressAssets(sub)
	// Stamp the build version into the service worker's cache name so every deploy ships a
	// fresh SW whose activate purges the old cache — no stale shell can survive a deploy.
	swRaw, _ := fs.ReadFile(sub, "sw.js")
	swJS := bytes.ReplaceAll(swRaw, []byte("__RP_SW_VERSION__"), []byte(swCacheTag(swVersion)))
	return func(w http.ResponseWriter, r *http.Request) {
		// This handler is the mux's `GET /` catch-all, so an /api/ path that matches no
		// route lands here and would be served the app shell with a 200 — a caller would
		// parse HTML as a successful answer. Retired endpoints must say so out loud.
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			v1err(w, http.StatusNotFound, "not_found", "no such endpoint: "+r.URL.Path)
			return
		}
		if ierr != nil { // frontend not built yet
			http.Error(w, "frontend not built — run: cd web && npm ci && npm run build", http.StatusServiceUnavailable)
			return
		}
		clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		// The service worker is served with its version injected and never cached itself,
		// so the browser always picks up a new SW on the next visit after a deploy.
		if clean == "sw.js" && len(swJS) > 0 {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Service-Worker-Allowed", "/")
			w.Write(swJS)
			return
		}
		if clean != "" && clean != "index.html" { // serve a real static file if present
			if f, e := sub.Open(clean); e == nil {
				f.Close()
				// Vite asset filenames are content-hashed, so they can be cached
				// forever — this makes a refresh serve them from disk with no network.
				if strings.HasPrefix(r.URL.Path, "/assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				if gz, ok := gzipped[clean]; ok && r.Header.Get("Range") == "" && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
					w.Header().Set("Content-Type", distContentTypeFor(clean))
					w.Header().Set("Content-Encoding", "gzip")
					w.Header().Set("Vary", "Accept-Encoding")
					w.Header().Set("Content-Length", strconv.Itoa(len(gz)))
					w.Write(gz)
					return
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		// fallback: SPA route → index.html, branded so the first paint isn't the default
		// title/favicon (hashed asset names make caching safe).
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		// The shared-report page (ADR 0049). These belong on the HTML document, not on the JSON it
		// loads: the page must not be indexed, must not be cached, and must not tell the sites it links
		// to which page it came from. Every other route keeps the headers above and what
		// securityHeadersMiddleware set (Referrer-Policy: same-origin).
		if path.Clean(r.URL.Path) == "/s" {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		}
		// Defense-in-depth for the SPA document that renders externally-ingested report HTML:
		// script-src has no 'unsafe-inline', neutralizing inline scripts and event-handler XSS even if
		// a body slips past sanitization. The narrow external origins are the three captcha SDKs the
		// login forms can load; their documented frame/connect/style origins are allowed alongside
		// same-origin app iframes. style 'unsafe-inline' is required by antd. frame-ancestors 'self'
		// also blocks clickjacking.
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self' https://challenges.cloudflare.com "+
				"https://www.google.com/recaptcha/ https://www.gstatic.com/recaptcha/ "+
				"https://hcaptcha.com https://*.hcaptcha.com; style-src 'self' 'unsafe-inline' "+
				"https://hcaptcha.com https://*.hcaptcha.com; img-src 'self' data: blob: https: http:; "+
				"font-src 'self' data:; connect-src 'self' https://www.google.com/recaptcha/ "+
				"https://hcaptcha.com https://*.hcaptcha.com; worker-src 'self'; frame-src 'self' "+
				"https://challenges.cloudflare.com https://www.google.com/recaptcha/ "+
				"https://recaptcha.google.com/recaptcha/ https://hcaptcha.com https://*.hcaptcha.com; "+
				"object-src 'none'; base-uri 'self'; "+
				"form-action 'self'; frame-ancestors 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write(injectBootstrap(brandIndex(index, brand), bootstrap))
	}
}

// injectBootstrap embeds the public site settings in the shell as a JSON data block:
//
//	<script type="application/json" id="rp-bootstrap">{...}</script>
//
// A data block is never executed, so the script-src policy (no 'unsafe-inline') is untouched and no nonce is needed. The
// JSON is encoded with encoding/json's HTML escaping, so "<", ">" and "&" (and U+2028/9) in an administrator's text
// cannot close the block or open markup. Only the payload the public /api/site serves is embedded: the same frozen key
// set, nothing per user, no secret. It is a no-op without a source or without a head to put it in.
func injectBootstrap(index []byte, bootstrap func() map[string]any) []byte {
	if bootstrap == nil {
		return index
	}
	payload, err := json.Marshal(bootstrap())
	if err != nil {
		return index
	}
	marker := []byte("</head>")
	i := bytes.Index(index, marker)
	if i < 0 {
		return index
	}
	var out bytes.Buffer
	out.Write(index[:i])
	out.WriteString(`<script type="application/json" id="rp-bootstrap">`)
	out.Write(payload)
	out.WriteString(`</script>`)
	out.Write(index[i:])
	return out.Bytes()
}

// precompressAssets gzip-compresses (best level) every file under sub whose
// extension is worth compressing (gzipExt, shared with gzip.go), keyed by its
// path relative to the filesystem root — matching the `clean` request-path key
// used at serve time.
func precompressAssets(sub fs.FS) map[string][]byte {
	out := map[string][]byte{}
	fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !gzipExt[path.Ext(p)] {
			return nil
		}
		raw, rerr := fs.ReadFile(sub, p)
		if rerr != nil {
			return nil
		}
		var buf bytes.Buffer
		gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		gz.Write(raw)
		gz.Close()
		out[p] = buf.Bytes()
		return nil
	})
	return out
}

func distContentTypeFor(p string) string {
	if ct, ok := distContentType[path.Ext(p)]; ok {
		return ct
	}
	return "application/octet-stream"
}

// swCacheTag reduces the build version to a safe token for the SW cache name, so a deploy
// (new commit) yields a new cache. Falls back to "dev" for an unstamped/dev build.
func swCacheTag(v string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(v) {
		if r == '-' || r == '.' || r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "dev"
	}
	return b.String()
}

// brandIndex rewrites the shell's default title + favicon with the configured ones, so the
// tab and icon are correct on the very first paint (before the SPA reads /api/site). Both
// replacements are no-ops when unset or already the default, and never mutate `index`.
func brandIndex(index []byte, brand spaBranding) []byte {
	if brand == nil {
		return index
	}
	title, favicon := brand()
	out := index
	if title != "" && title != defaultSiteTitle {
		out = bytes.Replace(out,
			[]byte("<title>"+defaultSiteTitle+"</title>"),
			[]byte("<title>"+html.EscapeString(title)+"</title>"), 1)
		out = replaceBootName(out, title)
	}
	if favicon != "" {
		esc := html.EscapeString(favicon)
		out = bytes.Replace(out,
			[]byte(`<link rel="icon" type="image/svg+xml" href="/favicon.svg" />`),
			[]byte(`<link rel="icon" href="`+esc+`" />`), 1)
		// Point the apple-touch-icon at the same logo URL (not /pwa-icon), so every logo
		// reference resolves to one cacheable URL — the browser fetches it once, no 302.
		out = bytes.Replace(out,
			[]byte(`<link rel="apple-touch-icon" href="/pwa-icon" />`),
			[]byte(`<link rel="apple-touch-icon" href="`+esc+`" />`), 1)
		out = replaceBootLogo(out, favicon)
	}
	return out
}

// replaceBootLogo swaps the marker-delimited default splash mark for the site logo, so the
// boot splash (before the SPA mounts) shows the real brand instead of the default icon.
func replaceBootLogo(html_ []byte, logo string) []byte {
	start := []byte("<!--RP_BOOT_LOGO_START-->")
	end := []byte("<!--RP_BOOT_LOGO_END-->")
	i := bytes.Index(html_, start)
	if i < 0 {
		return html_
	}
	j := bytes.Index(html_[i:], end)
	if j < 0 {
		return html_
	}
	j = i + j + len(end)
	img := []byte(`<img src="` + html.EscapeString(logo) + `" alt="" />`)
	return append(append(append([]byte{}, html_[:i]...), img...), html_[j:]...)
}

// replaceBootName swaps the marker-delimited default splash name for the site title, so the boot
// splash (before the SPA mounts) shows the real site name instead of the default brand. A no-op
// when the markers are absent; never mutates the caller's slice.
func replaceBootName(html_ []byte, title string) []byte {
	start := []byte("<!--RP_BOOT_NAME_START-->")
	end := []byte("<!--RP_BOOT_NAME_END-->")
	i := bytes.Index(html_, start)
	if i < 0 {
		return html_
	}
	j := bytes.Index(html_[i:], end)
	if j < 0 {
		return html_
	}
	j = i + j + len(end)
	name := []byte(html.EscapeString(title))
	return append(append(append([]byte{}, html_[:i]...), name...), html_[j:]...)
}
