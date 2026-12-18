package app

import (
	"encoding/json"
	"slices"
	"testing"
)

// GET /api/scopes carries what a credential that names no grant holds, per level, so the forms show exactly
// what the backend will give and never a wider default of their own.
func TestScopesEndpointCarriesTheBackendDefaultPerLevel(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnitAPI(mcpLevelAccount) // these tests are about /api/v1
		e.setRole("alice", "operator")
		w := e.do("alice", "GET", "/api/scopes", "")
		if w.Code != 200 {
			t.Fatalf("scopes: %d %s", w.Code, w.Body.String())
		}
		var out struct {
			Account struct {
				Grantable []string `json:"grantable"`
				Defaults  struct {
					Read    []string `json:"read"`
					Account []string `json:"account"`
				} `json:"defaults"`
			} `json:"account"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		d := out.Account.Defaults
		if want := accountDefaultGrant(mcpLevelRead).Expanded(); !slices.Equal(d.Read, want) {
			t.Fatalf("read default = %v, want %v", d.Read, want)
		}
		if slices.Contains(d.Read, "runs:read") || slices.Contains(d.Read, "schedules:read") {
			t.Fatalf("the read default must not widen what a read token always held: %v", d.Read)
		}
		if !slices.Equal(d.Account, out.Account.Grantable) {
			t.Fatalf("account default = %v, want everything the account may grant %v", d.Account, out.Account.Grantable)
		}
		// The default is what a token minted with no grant really holds.
		tok := e.mintAPI("alice", "read", 5)
		for _, sc := range []string{"runs:read", "schedules:read"} {
			if slices.Contains(d.Read, sc) {
				continue
			}
			path := "/api/v1/run-targets"
			if sc == "schedules:read" {
				path = "/api/v1/schedules"
			}
			wantV1Error(t, e.bearer(tok, "GET", path, ""), 403, "insufficient_scope")
		}
	})
}
