package app

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// ADR 0054 test 5, in full. On /api/v1 an account token is refused exactly where /mcp refuses it, and it never
// sees the pipeline-internal reports the browser and /mcp hide. A machine token is a different credential and
// keeps reading everything.
func TestAccountTokenOnV1IsRefusedWhereTheAPIIsOffAndHidesInternalReports(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		e.setUnitAPI(mcpLevelAccount) // these tests are about /api/v1
		st := e.s.st
		sym := fmt.Sprintf("6%05d", time.Now().UnixNano()%100000)
		visible := e.seedReport(sym, "Visible "+sym, "", "body")
		internal := e.seedReportOfType(sym, "Plumbing "+sym, "公司基础快照")
		search := "/api/v1/reports?symbol=" + sym
		count := func(tok string) int {
			t.Helper()
			w := e.bearer(tok, "GET", search, "")
			if w.Code != 200 {
				t.Fatalf("search: %d %s", w.Code, w.Body.String())
			}
			return int(decodeMap(t, w)["count"].(float64))
		}
		machine := e.machineToken("reports:read")

		t.Run("internal reports are hidden from an account token", func(t *testing.T) {
			tok := e.mintAPI("alice", "read", 5)
			if got := count(tok); got != 1 {
				t.Fatalf("an account token finds %d reports, want only the visible one", got)
			}
			if w := e.bearer(tok, "GET", fmt.Sprintf("/api/v1/reports/%d", visible), ""); w.Code != 200 {
				t.Fatalf("visible report: %d", w.Code)
			}
			wantV1Error(t, e.bearer(tok, "GET", fmt.Sprintf("/api/v1/reports/%d", internal), ""), 404, "not_found")
			// A machine token is the producing workflow, which reads its own cache back.
			if got := count(machine); got != 2 {
				t.Fatalf("a machine token finds %d reports, want both", got)
			}
			if w := e.bearer(machine, "GET", fmt.Sprintf("/api/v1/reports/%d", internal), ""); w.Code != 200 {
				t.Fatalf("a machine token reads the internal report: %d", w.Code)
			}
		})
		t.Run("revoked", func(t *testing.T) {
			tok := e.mintAPI("alice", "read", 5)
			id := e.tokenOf(tok).ID
			wantCode(t, e.do("alice", "DELETE", fmt.Sprintf("/api/me/mcp/tokens/%d", id), ""), 200, "")
			wantV1Error(t, e.bearer(tok, "GET", search, ""), 401, "unauthorized")
		})
		t.Run("expired", func(t *testing.T) {
			tok := e.mintAPI("alice", "read", 5)
			mustExec(t, st, `UPDATE account_tokens SET expires_at=? WHERE token_hash=?`, mcpInstant(time.Now().Add(-time.Second)), tokenDigest(tok))
			wantV1Error(t, e.bearer(tok, "GET", search, ""), 401, "unauthorized")
		})
		t.Run("held at the enrolment wall", func(t *testing.T) {
			tok := e.mintAPI("alice", "read", 5)
			if err := st.SetGroupRequire2FA(e.ou, true); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.SetGroupRequire2FA(e.ou, false) })
			wantV1Error(t, e.bearer(tok, "GET", search, ""), 403, "enrolment_required")
			if err := st.SetGroupRequire2FA(e.ou, false); err != nil {
				t.Fatal(err)
			}
			if w := e.bearer(tok, "GET", search, ""); w.Code != 200 {
				t.Fatalf("after lifting the mandate: %d", w.Code)
			}
		})
		t.Run("sign-in method switched off", func(t *testing.T) {
			tok := e.mintAPI("alice", "read", 5)
			e.setMethods("oauth")
			t.Cleanup(func() { e.setMethods("both") })
			wantV1Error(t, e.bearer(tok, "GET", search, ""), 401, "unauthorized")
			e.setMethods("both")
			if w := e.bearer(tok, "GET", search, ""); w.Code != 200 {
				t.Fatalf("method back on: %d", w.Code)
			}
		})
		t.Run("API switch off", func(t *testing.T) {
			tok := e.mintAPI("alice", "read", 5)
			if err := st.SetSetting(setAPIEnabled, "false"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.SetSetting(setAPIEnabled, "true") })
			wantV1Error(t, e.bearer(tok, "GET", search, ""), 403, "access_off")
			// The switch governs account tokens only: a machine token is not an account's access.
			if got := count(machine); got != 2 {
				t.Fatalf("a machine token with the switch off finds %d", got)
			}
			if err := st.SetSetting(setAPIEnabled, "true"); err != nil {
				t.Fatal(err)
			}
			if w := e.bearer(tok, "GET", search, ""); w.Code != http.StatusOK {
				t.Fatalf("switch back on: %d", w.Code)
			}
		})
		t.Run("MCP switch off leaves the API alone", func(t *testing.T) {
			tok := e.mintAPI("alice", "read", 5)
			if err := st.SetSetting(setMCPEnabled, "false"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.SetSetting(setMCPEnabled, "true") })
			if w := e.bearer(tok, "GET", search, ""); w.Code != http.StatusOK {
				t.Fatalf("the API with the MCP switch off: %d %s", w.Code, w.Body.String())
			}
		})
	})
}
