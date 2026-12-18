package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

// ADR 0054, "never silently widen an existing credential". Write includes read for every grant made under the
// grid, but a machine token whose stored scope is still the legacy `ingest` (never re-granted) keeps what it
// always had: it ingests, deletes and updates tracking, reads nothing on /api/v1 and has no MCP tool.
func TestLegacyIngestTokenKeepsItsWriteOnlyBehaviour(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		legacy := "legacy-ingest-" + randToken()
		legacyMachineRow(t, e.s.st, legacy, "ingest")
		sym := "600519"
		id := e.seedReport(sym, "legacy "+randToken(), "", "body")

		for _, path := range []string{
			"/api/v1/reports?symbol=" + sym, fmt.Sprintf("/api/v1/reports/%d", id), "/api/v1/reports/manifest?symbol=" + sym,
			"/api/v1/now", "/api/v1/symbols?q=6", "/api/v1/tracking?symbol=" + sym, "/api/v1/predictions?symbol=" + sym,
			fmt.Sprintf("/api/v1/reports/%d/predictions", id), "/api/v1/runs?symbol=" + sym,
		} {
			wantV1Error(t, e.bearer(legacy, "GET", path, ""), 403, "insufficient_scope")
		}
		// The omnibox's autocomplete takes a query token, not this one.
		if w := e.bearer(legacy, "GET", "/api/symbols?q=6", ""); w.Code != 401 {
			t.Fatalf("/api/symbols with a legacy ingest token: %d", w.Code)
		}
		// What it always did still works.
		if w := e.bearer(legacy, "POST", "/api/v1/reports", modelIngestBody); w.Code != 200 {
			t.Fatalf("ingest: %d %s", w.Code, w.Body.String())
		}
		if w := e.bearer(legacy, "DELETE", fmt.Sprintf("/api/v1/reports/%d", id), ""); w.Code != 200 {
			t.Fatalf("delete: %d %s", w.Code, w.Body.String())
		}
		// No MCP tool at all, and a call is refused.
		if got := e.toolNames(legacy); len(got) != 0 {
			t.Fatalf("a legacy ingest token sees tools %v", got)
		}
		if res := e.call(legacy, "search_reports", map[string]any{"symbol": sym}); !res.IsError {
			t.Fatal("a legacy ingest token searched reports over MCP")
		}

		// The same grant made through the grid carries the normal semantics: write includes read.
		regranted := e.machineToken("reports:write", "tracking:write")
		if w := e.bearer(regranted, "GET", "/api/v1/reports?symbol="+sym, ""); w.Code != 200 {
			t.Fatalf("a re-granted token reads: %d %s", w.Code, w.Body.String())
		}
		if got := e.toolNames(regranted); !slices.Contains(got, "search_reports") {
			t.Fatalf("a re-granted token sees %v", got)
		}
	})
}

// The admin token list says which tokens still carry the legacy limit, so the page can tag them.
func TestAdminTokenListFlagsLegacyWriteOnlyTokens(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		legacyMachineRow(t, e.s.st, "flag-i-"+randToken(), "ingest")
		legacyMachineRow(t, e.s.st, "flag-q-"+randToken(), "query")
		e.machineToken("reports:write", "tracking:write")
		w := e.do("admin", "GET", "/api/admin/tokens", "")
		if w.Code != 200 {
			t.Fatalf("list: %d %s", w.Code, w.Body.String())
		}
		var out struct {
			Tokens []struct {
				Scope           string `json:"scope"`
				LegacyWriteOnly bool   `json:"legacy_write_only"`
			} `json:"tokens"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		flagged := 0
		for _, tk := range out.Tokens {
			if tk.LegacyWriteOnly != (tk.Scope == "ingest") {
				t.Errorf("token with scope %q: legacy_write_only = %v", tk.Scope, tk.LegacyWriteOnly)
			}
			if tk.LegacyWriteOnly {
				flagged++
			}
		}
		if flagged < 1 {
			t.Fatal("no token was flagged")
		}
	})
}
