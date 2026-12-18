package app

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// A restricted (external) account that opens a read-only app gets the app's reads, scoped exactly as the
// account's browser reads are. The bridge sends no cookie, and the app principal carries the account, so every
// read path answers under viewerScope(account): nothing outside the account's unit is visible, and nothing
// the browser would show is withheld.
func TestRestrictedAccountAppTokenReadsExactlyWhatTheAccountReads(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		st := e.s.st
		e.s.appTok = newAppTokens(time.Hour)
		if err := st.InstallApp(App{ID: "viewer", Name: "Viewer", Entry: "index.html", Scopes: []string{"query"}},
			map[string]AppFile{"index.html": {Ctype: "text/html", Content: []byte("x")}}); err != nil {
			t.Fatal(err)
		}
		sym := fmt.Sprintf("6%05d", time.Now().UnixNano()%100000)
		ouA, ouB := seedOU(t, st, 0, nil), seedOU(t, st, 0, nil)
		e.setOU(ouA, mcpLevelRead, 30, mcpLevelRead)
		e.setOU(ouB, mcpLevelRead, 30, mcpLevelRead)
		e.addReader("carol", ouA)
		mustExec(t, st, `UPDATE users SET restricted=1 WHERE username='carol'`)
		version := fmt.Sprintf("ext%d", time.Now().UnixNano()%1000000)
		if err := st.SaveVersion(ReportVersion{Name: version, Label: version, Visibility: VisibilityAll}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetVersionGrants(version, []string{groupPrincipal(ouB)}); err != nil {
			t.Fatal(err)
		}
		own := fmt.Sprintf("own%d", time.Now().UnixNano()%1000000)
		if err := st.SaveVersion(ReportVersion{Name: own, Label: own, Visibility: VisibilityAll}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetVersionGrants(own, []string{groupPrincipal(ouA)}); err != nil {
			t.Fatal(err)
		}
		hidden := e.seedReport(sym, "External edition "+sym, version, "external body")
		shown := e.seedReport(sym, "Own edition "+sym, own, "own body")

		mint := func(user string) string {
			t.Helper()
			w := e.do(user, "POST", "/api/apps/viewer/token", "")
			if w.Code != 200 {
				t.Fatalf("mint for %s: %d %s", user, w.Code, w.Body.String())
			}
			m := decodeMap(t, w)
			scopes := toStrings(m["scopes"])
			if !slices.Contains(scopes, "query") {
				t.Fatalf("%s's app token lost its read scope: %v", user, scopes)
			}
			return m["token"].(string)
		}
		carol, bob := mint("carol"), mint("bob")
		count := func(tok string) int {
			t.Helper()
			w := e.bearer(tok, "GET", "/api/v1/reports?symbol="+sym, "")
			if w.Code != 200 {
				t.Fatalf("search: %d %s", w.Code, w.Body.String())
			}
			return int(decodeMap(t, w)["count"].(float64))
		}
		browser := e.do("carol", "GET", "/api/v1/reports?symbol="+sym, "")
		if got, want := count(carol), int(decodeMap(t, browser)["count"].(float64)); got != want || got != 1 {
			t.Fatalf("a restricted account's app reads %d reports, its browser session %d, want both 1", got, want)
		}
		if got := count(bob); got < 2 {
			t.Fatalf("an unrestricted account's app reads %d reports, want both", got)
		}
		wantV1Error(t, e.bearer(carol, "GET", fmt.Sprintf("/api/v1/reports/%d", hidden), ""), 404, "not_found")
		if w := e.bearer(carol, "GET", fmt.Sprintf("/api/v1/reports/%d", shown), ""); w.Code != 200 {
			t.Fatalf("the visible report: %d", w.Code)
		}
		w := e.bearer(carol, "GET", "/api/v1/reports/manifest?symbol="+sym, "")
		if w.Code != 200 || decodeMap(t, w)["total"].(float64) != 1 {
			t.Fatalf("manifest: %d %s", w.Code, w.Body.String())
		}
		if w := e.bearer(carol, "GET", "/api/v1/runs?symbol="+sym, ""); w.Code != 200 {
			t.Fatalf("runs: %d %s", w.Code, w.Body.String())
		}
	})
}
