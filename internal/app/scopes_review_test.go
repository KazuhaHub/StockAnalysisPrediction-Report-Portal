package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A caller with no credential is told so before anything else about the request is looked at: a malformed
// query or path must not turn a 401 into a 400 or a 404.
func TestV1RunAndScheduleEndpointsAuthenticateBeforeValidating(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		for _, c := range []struct{ method, path, body string }{
			{"GET", "/api/v1/run-targets?surface=bogus", ""},
			{"GET", "/api/v1/runs?mine=1&limit=x", ""},
			{"GET", "/api/v1/runs/abc", ""},
			{"POST", "/api/v1/runs/abc/cancel", ""},
			{"GET", "/api/v1/schedules/abc", ""},
			{"PATCH", "/api/v1/schedules/abc", `{"enabled":"yes"}`},
			{"DELETE", "/api/v1/schedules/abc", ""},
			{"POST", "/api/v1/schedules/abc/run", ""},
		} {
			wantV1Error(t, e.bearer("", c.method, c.path, c.body), 401, "unauthorized")
		}
	})
}

// Every /api/v1 route's declared scope is the x-scope openapi.json documents for it.
func TestEveryV1RouteDeclaresTheScopeTheSpecDocuments(t *testing.T) {
	t.Parallel()
	e := newMCPEnv(t)
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(openapiJSON, &spec); err != nil {
		t.Fatal(err)
	}
	var checked int
	for _, row := range e.s.routeTable {
		method, path, _ := strings.Cut(row.pattern, " ")
		if !strings.HasPrefix(path, "/api/v1/") || row.class != authBearer {
			continue
		}
		raw, ok := spec.Paths[path][strings.ToLower(method)]
		if !ok {
			t.Errorf("%s is not documented in openapi.json", row.pattern)
			continue
		}
		var op struct {
			Scope string `json:"x-scope"`
		}
		if err := json.Unmarshal(raw, &op); err != nil {
			t.Fatal(err)
		}
		if op.Scope != row.scope {
			t.Errorf("%s: route declares %q, openapi.json x-scope is %q", row.pattern, row.scope, op.Scope)
		}
		checked++
	}
	if checked < 25 {
		t.Fatalf("only %d routes compared", checked)
	}
}

// A refresh answers with what the credential may do now, not with the grant it was approved with.
func TestOAuthRefreshReportsTheEffectiveScopes(t *testing.T) {
	forMCPRunEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setRole("alice", "operator")
		client := e.registerClient("Scoped Assistant", oauthTestRedirect)
		verifier, challenge := pkcePair("b")
		w := e.get(authorizeURL(client, oauthTestRedirect, challenge, "st-1", url.Values{"scope": {"reports:read runs:read runs:write"}}))
		loc, _ := url.Parse(w.Header().Get("Location"))
		req := loc.Query().Get("request")
		if req == "" {
			t.Fatalf("authorize: %d %s", w.Code, w.Header().Get("Location"))
		}
		dw := e.doWith("alice", "POST", "/api/oauth/requests/"+req+"/decision", `{"allow":true,"scopes":["reports:read","runs:read","runs:write"]}`,
			map[string]string{stepUpHeader: mcpPassword("alice")})
		if dw.Code != 200 {
			t.Fatalf("decision: %d %s", dw.Code, dw.Body.String())
		}
		back, _ := url.Parse(decodeMap(t, dw)["redirect"].(string))
		code := back.Query().Get("code")
		tw := e.exchange(client, code, verifier, oauthTestRedirect)
		if tw.Code != 200 {
			t.Fatalf("token: %d %s", tw.Code, tw.Body.String())
		}
		tm := decodeMap(t, tw)
		if tm["scope"] != "reports:read runs:write" {
			t.Fatalf("scope = %v", tm["scope"])
		}
		// The account loses the role that runs analyses: the grant is unchanged, what it holds is not.
		e.setRole("alice", "user")
		rw := e.refresh(client, tm["refresh_token"].(string))
		if rw.Code != 200 {
			t.Fatalf("refresh: %d %s", rw.Code, rw.Body.String())
		}
		if got := decodeMap(t, rw)["scope"]; got != "reports:read" {
			t.Fatalf("refresh scope = %v, want the effective reports:read", got)
		}
	})
}

// A report read is audited with the credential's id and which table the id belongs to, so a machine token's
// id is never mistaken for an account token's.
func TestReportReadAuditNamesTheKindOfCredentialID(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnitAPI(mcpLevelAccount) // these tests are about /api/v1
		sym := "600519"
		id := e.seedReport(sym, "audited "+randToken(), "", "body")
		account, machine := e.mintAPI("alice", "read", 5), e.machineToken("reports:read")
		path := fmt.Sprintf("/api/v1/reports/%d", id)
		for _, tok := range []string{account, machine} {
			if w := e.bearer(tok, "GET", path, ""); w.Code != http.StatusOK {
				t.Fatalf("read: %d", w.Code)
			}
		}
		var res mcpGetReportOut
		e.callOK(machine, "get_report", map[string]any{"id": id}, &res)
		kinds := map[string]int{}
		for _, row := range e.auditRows(AuditReportRead) {
			if row.TargetID != fmt.Sprint(id) {
				continue
			}
			var d map[string]any
			_ = json.Unmarshal([]byte(row.Detail), &d)
			if _, has := d["token_id"]; has {
				kind, _ := d["token_kind"].(string)
				kinds[kind]++
			}
		}
		if kinds["account"] != 1 || kinds["machine"] != 2 || len(kinds) != 2 {
			t.Fatalf("token_kind counts = %v, want account 1, machine 2", kinds)
		}
	})
}
