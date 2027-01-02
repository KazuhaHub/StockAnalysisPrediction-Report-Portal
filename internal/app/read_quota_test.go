package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The daily read quota (ADR 0056). One test per acceptance condition of its first phase.

type quotaEnv struct {
	*mcpEnv
	clock time.Time
	ids   []int64
}

// newQuotaEnv is an MCP environment whose test unit allows the read limit given (nil inherits), with the
// API level open so one account can read over all three channels, and n seeded reports.
func newQuotaEnv(t *testing.T, limit any, n int) *quotaEnv {
	t.Helper()
	e := &quotaEnv{mcpEnv: newMCPEnv(t), clock: time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)}
	e.s.readNow = func() time.Time { return e.clock }
	if err := e.s.st.SetSetting("timezone", "Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	e.setUnit(mcpLevelAccount, 30, mcpLevelAccount)
	e.setLimit(limit)
	for i := range n {
		e.ids = append(e.ids, e.seedReport(fmt.Sprintf("6%05d", i), fmt.Sprintf("title %d", i), "", "# body "+strconv.Itoa(i)))
	}
	return e
}

func (e *quotaEnv) setLimit(limit any) {
	e.t.Helper()
	mustExec(e.t, e.s.st, `UPDATE user_groups SET read_daily_quota=? WHERE id=?`, limit, e.ou)
}

func (e *quotaEnv) counted(user string) int {
	e.t.Helper()
	return scalar[int](e.t, e.s.st, `SELECT COUNT(*) FROM report_reads_daily WHERE username=? AND report_id>0`, user)
}

func (e *quotaEnv) readAudits(user string) int {
	e.t.Helper()
	return scalar[int](e.t, e.s.st, `SELECT COUNT(*) FROM audit_log WHERE action=? AND actor=?`, AuditReportRead, user)
}

// md downloads a report body over the session channel.
func (e *quotaEnv) md(user string, id int64) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(user, "GET", "/report/"+strconv.FormatInt(id, 10)+"/md", "")
}

func (e *quotaEnv) v1(token string, id int64) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.doWith("", "GET", "/api/v1/reports/"+strconv.FormatInt(id, 10), "", map[string]string{"Authorization": "Bearer " + token})
}

func (e *quotaEnv) mcpRead(token string, id int64) toolResult {
	e.t.Helper()
	return e.call(token, "get_report", map[string]any{"id": id})
}

func wantRefused(t *testing.T, w *httptest.ResponseRecorder, limit, used int) map[string]any {
	t.Helper()
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d, want 429: %s", w.Code, w.Body.String())
	}
	got := decodeMap(t, w)
	if got["error"] != "read_quota" || got["code"] != "read_quota" || got["limit"] != float64(limit) ||
		got["used"] != float64(used) || got["resets_at"] == "" {
		t.Fatalf("refusal = %v, want read_quota %d/%d", got, used, limit)
	}
	if _, ok := got["export_allowed"].(bool); !ok {
		t.Fatalf("refusal has no export_allowed: %v", got)
	}
	return got
}

func wantServed(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", w.Code, w.Body.String())
	}
}

// ---------- 1. the step ----------

func assertDefaultReadQuota(t *testing.T, st *Store) {
	t.Helper()
	snap, err := st.loadOUPolicySnapshotFrom(st.db)
	if err != nil {
		t.Fatal(err)
	}
	p, err := snap.resolve(st.DefaultGroupID())
	if err != nil {
		t.Fatal(err)
	}
	if p.ReadDailyQuota.Effective != 300 || p.ReadDailyQuota.Own == nil {
		t.Fatalf("Default read quota = %d (own %v), want its own 300", p.ReadDailyQuota.Effective, p.ReadDailyQuota.Own)
	}
}

func TestReadQuotaStepAddsExactlyTheColumnAndTheTable(t *testing.T) {
	t.Parallel()
	m := migration0036()
	if len(m.tables) != 1 || m.tables[0] != "report_reads_daily" || !m.restore.olderDumpOK {
		t.Fatalf("step = %+v", m)
	}
	want := []colRef{{"user_groups", "read_daily_quota"}, {"report_reads_daily", "username"},
		{"report_reads_daily", "day"}, {"report_reads_daily", "report_id"}}
	if fmt.Sprint(m.columns) != fmt.Sprint(want) {
		t.Fatalf("columns = %v, want %v", m.columns, want)
	}
	st := newTestStore(t)
	for _, stmt := range st.baseSchemaStmts() {
		if strings.Contains(stmt, "read_daily_quota") || strings.Contains(stmt, "report_reads_daily") {
			t.Fatalf("the frozen baseline declares the step's products: %s", stmt)
		}
	}
	assertDefaultReadQuota(t, st)
}

func TestReadQuotaOlderDumpRestores(t *testing.T) {
	t.Parallel()
	src := newTestStore(t)
	mustExec(t, src, `ALTER TABLE user_groups DROP COLUMN read_daily_quota`)
	dump := withoutSections(t, dumpOf(t, src), []string{"report_reads_daily"}, []string{"0036"})
	dst := newTestStore(t)
	if _, err := dst.restoreFrom(bytes.NewReader(dump), true); err != nil {
		t.Fatalf("an older dump must restore: %v", err)
	}
	assertDefaultReadQuota(t, dst)
}

func TestReadQuotaDefaultIsNeverOverwritten(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	mustExec(t, st, `UPDATE user_groups SET read_daily_quota=0 WHERE is_default=1`)
	if err := st.EnsureDefaultReadQuota(); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int](t, st, `SELECT read_daily_quota FROM user_groups WHERE is_default=1`); n != 0 {
		t.Fatalf("an administrator's value was overwritten: %d", n)
	}
}

// ---------- 2. the policy ----------

func TestReadQuotaPolicyInheritsOverridesAndReportsItsSource(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 50, 0)
	child := seedOU(t, e.s.st, e.ou, nil)
	def := e.s.st.DefaultGroupID()
	resolve := func(ou int64) ouPolicyResult[int] {
		snap, err := e.s.st.loadOUPolicySnapshotFrom(e.s.st.db)
		if err != nil {
			t.Fatal(err)
		}
		p, err := snap.resolve(ou)
		if err != nil {
			t.Fatal(err)
		}
		return p.ReadDailyQuota
	}
	if got := resolve(child); got.Effective != 50 || got.Own != nil || got.SourceOU != e.ou {
		t.Fatalf("child inherits: %+v", got)
	}
	mustExec(t, e.s.st, `UPDATE user_groups SET read_daily_quota=0 WHERE id=?`, child)
	if got := resolve(child); got.Effective != 0 || got.SourceOU != child {
		t.Fatalf("0 overrides and is unlimited: %+v", got)
	}
	// A corrupt negative value reads as the default, never as unlimited, even under an unlimited parent.
	mustExec(t, e.s.st, `UPDATE user_groups SET read_daily_quota=0 WHERE id=?`, e.ou)
	mustExec(t, e.s.st, `UPDATE user_groups SET read_daily_quota=-1 WHERE id=?`, child)
	if got := resolve(child); got.Effective != 300 {
		t.Fatalf("corrupt value: %+v", got)
	}
	if got := resolve(def); got.Effective != 300 {
		t.Fatalf("default: %+v", got)
	}
}

func TestReadQuotaPolicyEndpoints(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, nil, 0)
	def := e.s.st.DefaultGroupID()
	put := func(ou int64, body string) *httptest.ResponseRecorder {
		return e.do("admin", "PUT", "/api/admin/read-quota/policy/"+strconv.FormatInt(ou, 10), body)
	}
	cases := []struct {
		name, body string
		ou         int64
		status     int
	}{
		{"unlimited", `{"daily_quota":0}`, e.ou, 200},
		{"lower bound", `{"daily_quota":10}`, e.ou, 200},
		{"upper bound", `{"daily_quota":100000}`, e.ou, 200},
		{"inherit", `{"daily_quota":null}`, e.ou, 200},
		{"absent", `{}`, e.ou, 200},
		{"below bound", `{"daily_quota":9}`, e.ou, 400},
		{"one", `{"daily_quota":1}`, e.ou, 400},
		{"negative", `{"daily_quota":-1}`, e.ou, 400},
		{"above bound", `{"daily_quota":100001}`, e.ou, 400},
		{"fraction", `{"daily_quota":10.5}`, e.ou, 400},
		{"string", `{"daily_quota":"10"}`, e.ou, 400},
		{"boolean", `{"daily_quota":true}`, e.ou, 400},
		{"not json", `{`, e.ou, 400},
		{"default cannot inherit", `{"daily_quota":null}`, def, 400},
		{"default may be unlimited", `{"daily_quota":0}`, def, 200},
		{"unknown unit", `{"daily_quota":10}`, 999999, 404},
	}
	for _, c := range cases {
		if w := put(c.ou, c.body); w.Code != c.status {
			t.Errorf("%s: status %d, want %d: %s", c.name, w.Code, c.status, w.Body.String())
		}
	}
	// The change is audited, and the list reports own value, effective value and source.
	mustExec(t, e.s.st, `DELETE FROM audit_log`)
	wantServed(t, put(e.ou, `{"daily_quota":40}`))
	wantServed(t, put(e.ou, `{"daily_quota":40}`))
	detail := scalar[string](t, e.s.st, `SELECT detail FROM audit_log WHERE action=?`, AuditGroupChange)
	if !strings.Contains(detail, `"field":"read_daily_quota"`) || !strings.Contains(detail, `"to":40`) {
		t.Fatalf("audit detail = %s", detail)
	}
	w := e.do("admin", "GET", "/api/admin/read-quota/policy", "")
	wantServed(t, w)
	var out struct {
		Groups []struct {
			ID         int64               `json:"id"`
			Name       string              `json:"name"`
			IsDefault  bool                `json:"is_default"`
			DailyQuota ouPolicyResult[int] `json:"daily_quota"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range out.Groups {
		if g.ID == e.ou {
			found = g.DailyQuota.Effective == 40 && g.DailyQuota.SourceOU == e.ou && g.DailyQuota.Own != nil
		}
	}
	if !found || !out.Groups[0].IsDefault {
		t.Fatalf("groups = %s", w.Body.String())
	}
	if w := e.do("alice", "GET", "/api/admin/read-quota/policy", ""); w.Code == http.StatusOK {
		t.Fatal("a reader listed the policy")
	}
}

// ---------- 3. one counter for every channel ----------

func TestReadQuotaDefaultServesThe300thAndRefusesThe301st(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, nil, 3)
	tok := e.mintAPI("alice", mcpLevelAccount, 7)
	for i := range 299 {
		mustExec(t, e.s.st, `INSERT INTO report_reads_daily(username,day,report_id) VALUES('alice','2026-12-26',?)`, 1000000+i)
	}
	wantServed(t, e.md("alice", e.ids[0]))
	wantRefused(t, e.md("alice", e.ids[1]), 300, 300)
	wantRefused(t, e.v1(tok, e.ids[1]), 300, 300)
	if res := e.mcpRead(tok, e.ids[1]); !res.IsError {
		t.Fatalf("mcp served the 301st: %s", res.text())
	}
}

func TestReadQuotaIsSharedAcrossChannels(t *testing.T) {
	t.Parallel()
	channels := []string{"session", "mcp", "api"}
	for _, last := range channels {
		t.Run("refused on "+last, func(t *testing.T) {
			t.Parallel()
			e := newQuotaEnv(t, 3, 4)
			tok := e.mintAPI("alice", mcpLevelAccount, 7)
			// One read on each channel fills a limit of three.
			wantServed(t, e.md("alice", e.ids[0]))
			if res := e.mcpRead(tok, e.ids[1]); res.IsError {
				t.Fatal(res.text())
			}
			wantServed(t, e.v1(tok, e.ids[2]))
			audits := e.readAudits("alice")
			switch last {
			case "session":
				wantRefused(t, e.md("alice", e.ids[3]), 3, 3)
			case "api":
				wantRefused(t, e.v1(tok, e.ids[3]), 3, 3)
			case "mcp":
				res := e.mcpRead(tok, e.ids[3])
				if !res.IsError || !strings.Contains(res.text(), "Daily reading limit reached") ||
					!strings.Contains(res.text(), "3") || !strings.Contains(res.text(), "UTC") ||
					!strings.Contains(strings.ToLower(res.text()), "export") {
					t.Fatalf("mcp refusal: %v %s", res.IsError, res.text())
				}
			}
			// 4. what was read today stays readable on every channel.
			wantServed(t, e.md("alice", e.ids[1]))
			wantServed(t, e.v1(tok, e.ids[0]))
			if res := e.mcpRead(tok, e.ids[2]); res.IsError {
				t.Fatalf("a counted report was refused over mcp: %s", res.text())
			}
			if e.counted("alice") != 3 {
				t.Fatalf("counted %d, want 3", e.counted("alice"))
			}
			// A refused read writes no report.read row: the three re-reads are the only new ones.
			if got := e.readAudits("alice"); got != audits+3 {
				t.Fatalf("report.read rows %d, want %d", got, audits+3)
			}
		})
	}
}

// ---------- every body-serving path ----------

func TestReadQuotaGatesEveryBodyServingPath(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 1, 3)
	tok := e.mintAPI("alice", mcpLevelAccount, 7)
	wantServed(t, e.md("alice", e.ids[0]))
	b := strconv.FormatInt(e.ids[1], 10)
	for name, path := range map[string]string{
		"markdown": "/report/" + b + "/md",
		"pdf":      "/report/" + b + "/pdf",
		"diff":     "/api/reports/diff?a=" + strconv.FormatInt(e.ids[0], 10) + "&b=" + b,
		"day zip":  "/report/day.zip?symbol=600001&date=2026-12-01",
	} {
		t.Run(name, func(t *testing.T) { wantRefused(t, e.do("alice", "GET", path, ""), 1, 1) })
	}
	t.Run("api list with bodies", func(t *testing.T) {
		auth := map[string]string{"Authorization": "Bearer " + tok}
		wantRefused(t, e.doWith("", "GET", "/api/v1/reports?symbol=600001&with_body=1", "", auth), 1, 1)
		wantServed(t, e.doWith("", "GET", "/api/v1/reports?symbol=600000&with_body=1", "", auth))
	})
	t.Run("versions writes no read row for a refused report", func(t *testing.T) {
		before := e.readAudits("alice")
		wantServed(t, e.do("alice", "GET", "/api/report/"+b+"/versions", ""))
		if e.readAudits("alice") != before || e.counted("alice") != 1 {
			t.Fatal("the version list charged or recorded a refused report")
		}
	})
	if e.counted("alice") != 1 {
		t.Fatalf("counted %d, want 1", e.counted("alice"))
	}
}

func TestReadQuotaComparisonIsAllOrNothing(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 2, 3)
	wantServed(t, e.md("alice", e.ids[0]))
	path := fmt.Sprintf("/api/reports/diff?a=%d&b=%d", e.ids[1], e.ids[2])
	wantRefused(t, e.do("alice", "GET", path, ""), 2, 1)
	if e.counted("alice") != 1 {
		t.Fatalf("a refused comparison charged: %d", e.counted("alice"))
	}
	wantServed(t, e.do("alice", "GET", fmt.Sprintf("/api/reports/diff?a=%d&b=%d", e.ids[0], e.ids[1]), ""))
}

func TestReadQuotaPagesAnswerWithoutTheBody(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 1, 2)
	wantServed(t, e.md("alice", e.ids[0]))
	for name, path := range map[string]string{
		"stock page":  "/api/stock/600001",
		"run page":    "/api/run/" + strconv.FormatInt(e.ids[1], 10),
		"run by date": "/api/run/600001%7C2026-12-01",
	} {
		t.Run(name, func(t *testing.T) {
			before := e.readAudits("alice")
			w := e.do("alice", "GET", path, "")
			wantServed(t, w)
			got := decodeMap(t, w)
			if got["rep"] != nil || strings.Contains(w.Body.String(), "# body 1") {
				t.Fatalf("the body was served: %s", w.Body.String())
			}
			blocked, ok := got["read_quota_blocked"].(map[string]any)
			if !ok || blocked["limit"] != float64(1) || blocked["used"] != float64(1) ||
				blocked["resets_at"] != "2026-12-26T16:00:00Z" || blocked["export_allowed"] != false {
				t.Fatalf("read_quota_blocked = %v", got["read_quota_blocked"])
			}
			if e.readAudits("alice") != before {
				t.Fatal("a refused read wrote a report.read row")
			}
		})
	}
	w := e.do("alice", "GET", "/api/stock/600000", "")
	wantServed(t, w)
	got := decodeMap(t, w)
	if got["rep"] == nil || got["read_quota_blocked"] != nil {
		t.Fatalf("a counted report must be served on its page: %s", w.Body.String())
	}
}

func TestReadQuotaGatesTheEditorBody(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 1, 2)
	mustExec(t, e.s.st, `UPDATE users SET role='editor' WHERE username='alice'`)
	wantServed(t, e.md("alice", e.ids[0]))
	wantRefused(t, e.do("alice", "GET", "/api/reports/editor?from="+strconv.FormatInt(e.ids[1], 10), ""), 1, 1)
}

// ---------- 5. lists carry no body ----------

func TestReadQuotaLeavesListsAlone(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 1, 2)
	tok := e.mintAPI("alice", mcpLevelAccount, 7)
	wantServed(t, e.md("alice", e.ids[0]))
	for name, args := range map[string]struct {
		tool string
		args map[string]any
	}{
		"search":   {"search_reports", map[string]any{"symbol": "600001"}},
		"timeline": {"stock_timeline", map[string]any{"symbol": "600001"}},
		"symbols":  {"find_symbol", map[string]any{"query": "600001"}},
	} {
		if res := e.call(tok, args.tool, args.args); res.IsError {
			t.Errorf("%s: %s", name, res.text())
		}
	}
	wantServed(t, e.do("alice", "GET", "/api/symbols?q=600001", ""))
	wantServed(t, e.doWith("", "GET", "/api/v1/reports?symbol=600001", "", map[string]string{"Authorization": "Bearer " + tok}))
}

// ---------- 6. who is not governed ----------

func TestReadQuotaNeverAppliesToMachinesAdministratorsOrShareLinks(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 1, 3)
	mustExec(t, e.s.st, `UPDATE user_groups SET read_daily_quota=1 WHERE is_default=1`)
	if err := e.s.st.CreateToken("machine-secret", "dify", "query", ""); err != nil {
		t.Fatal(err)
	}
	for _, id := range e.ids {
		wantServed(t, e.v1("machine-secret", id))
		wantServed(t, e.md("admin", id))
	}
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM report_reads_daily`); n != 0 {
		t.Fatalf("counter rows for the ungoverned: %d", n)
	}
}

func TestReadQuotaShareLinkOpenChangesNoCounter(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	mustExec(t, e.s.st, `UPDATE user_groups SET read_daily_quota=1`)
	id := e.report("shared", "")
	made := e.create("alice", id, 7, "")
	// Creating the link charged the report to its sharer; the opens charge nobody.
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM report_reads_daily WHERE username='alice' AND report_id=?`, id); n != 1 {
		t.Fatalf("creating a link charged the sharer %d times, want 1", n)
	}
	wantStatus(t, e.open(made.Token, "", ""), 200, "")
	wantStatus(t, e.open(made.Token, "", ""), 200, "")
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM report_reads_daily WHERE report_id>0`); n != 1 {
		t.Fatalf("a share open was counted: %d rows", n)
	}
}

// A link carries the body out uncounted, so past the limit only a report already read can be shared.
func TestReadQuotaRefusesALinkToAnUnreadReportPastTheLimit(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	mustExec(t, e.s.st, `UPDATE user_groups SET read_daily_quota=1`)
	read, unread := e.report("read", ""), e.report("unread", "")
	e.create("alice", read, 7, "")
	raw := fmt.Sprintf(`{"report_id":%d,"days":7}`, unread)
	wantRefused(t, e.do("alice", "POST", "/api/shares", raw), 1, 1)
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM shares`); n != 1 {
		t.Fatalf("share links = %d, want only the first", n)
	}
	e.create("alice", read, 7, "")
}

// Parallel requests on one account each used to read the same count and all pass.
func TestReadQuotaParallelReadsNeverExceedTheLimit(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 10, 40)
	var served atomic.Int32
	var wg sync.WaitGroup
	for _, id := range e.ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e.md("alice", id).Code == http.StatusOK {
				served.Add(1)
			}
		}()
	}
	wg.Wait()
	if served.Load() != 10 || e.counted("alice") != 10 {
		t.Fatalf("served %d and counted %d under a limit of 10", served.Load(), e.counted("alice"))
	}
}

// Two unread reports with one read left: refused, but the account has not reached its limit, so the
// day's one signal is kept for when it does.
func TestReadQuotaOversizedRequestIsNotTheLimitReached(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 10, 3)
	for i := range 9 {
		mustExec(t, e.s.st, `INSERT INTO report_reads_daily(username,day,report_id) VALUES('alice','2026-12-26',?)`, 1000000+i)
	}
	got := wantRefused(t, e.do("alice", "GET", fmt.Sprintf("/api/reports/diff?a=%d&b=%d", e.ids[0], e.ids[1]), ""), 10, 9)
	if got["needed"] != float64(2) {
		t.Fatalf("needed = %v, want 2", got["needed"])
	}
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM audit_log WHERE action=?`, AuditReadQuotaReached); n != 0 {
		t.Fatalf("an oversized request spent the reached signal: %d rows", n)
	}
	wantServed(t, e.md("alice", e.ids[0]))
	wantRefused(t, e.md("alice", e.ids[1]), 10, 10)
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM audit_log WHERE action=?`, AuditReadQuotaReached); n != 1 {
		t.Fatalf("read.quota_reached rows = %d, want 1", n)
	}
}

// ---------- 7. the day is the panel's ----------

func TestReadQuotaDayIsThePanelTimezones(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 1, 2)
	e.clock = time.Date(2026, 12, 26, 15, 59, 0, 0, time.UTC) // 23:59 in Shanghai
	wantServed(t, e.md("alice", e.ids[0]))
	got := wantRefused(t, e.md("alice", e.ids[1]), 1, 1)
	if got["resets_at"] != "2026-12-26T16:00:00Z" {
		t.Fatalf("resets_at = %v", got["resets_at"])
	}
	e.clock = time.Date(2026, 12, 26, 16, 1, 0, 0, time.UTC) // the next panel day, the same UTC day
	wantServed(t, e.md("alice", e.ids[1]))
}

func TestReadQuotaRetentionKeepsSevenDays(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 1, 0)
	for _, day := range []string{"2026-12-18", "2026-12-19", "2026-12-26"} {
		mustExec(t, e.s.st, `INSERT INTO report_reads_daily(username,day,report_id) VALUES('alice',?,1)`, day)
	}
	e.s.readQuotaRetentionTick()
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM report_reads_daily`); n != 2 {
		t.Fatalf("rows left: %d, want 2", n)
	}
}

// ---------- 8. a broken counter fails open ----------

func TestReadQuotaCounterFailureServesAndLogs(t *testing.T) {
	// Not parallel: it captures the process log.
	e := newQuotaEnv(t, 1, 2)
	mustExec(t, e.s.st, `DROP TABLE report_reads_daily`)
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	wantServed(t, e.md("alice", e.ids[0]))
	wantServed(t, e.md("alice", e.ids[1]))
	if !strings.Contains(buf.String(), "read quota") {
		t.Fatalf("nothing logged: %q", buf.String())
	}
	if e.readAudits("alice") != 2 {
		t.Fatalf("the audit rows must still be written: %d", e.readAudits("alice"))
	}
}

// ---------- 9. signals ----------

func TestReadQuotaReachedIsSignalledOncePerDay(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 1, 3)
	if err := e.s.st.InsertNotificationChannel(NotificationChannel{ID: "inbox", Adapter: "inbox", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.st.SaveNotificationRoute(NotificationRoute{ID: "rule", ChannelID: "inbox", Events: EventReadQuotaReached,
		RecipientMode: "grant", Enabled: true, Grants: []string{userPrincipal("admin")}}, 0); err != nil {
		t.Fatal(err)
	}
	wantServed(t, e.md("alice", e.ids[0]))
	for range 3 {
		wantRefused(t, e.md("alice", e.ids[1]), 1, 1)
		wantRefused(t, e.md("alice", e.ids[2]), 1, 1)
	}
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM audit_log WHERE action=?`, AuditReadQuotaReached); n != 1 {
		t.Fatalf("read.quota_reached rows: %d", n)
	}
	detail := scalar[string](t, e.s.st, `SELECT detail FROM audit_log WHERE action=?`, AuditReadQuotaReached)
	for _, want := range []string{`"limit":1`, `"used":1`, `"channel":"session"`} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail %s lacks %s", detail, want)
		}
	}
	if ip := scalar[string](t, e.s.st, `SELECT ip FROM audit_log WHERE action=?`, AuditReadQuotaReached); ip == "" {
		t.Error("no address on the refusal")
	}
	items, err := e.s.notificationInboxItems("admin")
	if err != nil || len(items) != 1 {
		t.Fatalf("inbox = %v %v, want one notification", items, err)
	}
	// The next panel day signals again.
	e.clock = e.clock.Add(24 * time.Hour)
	wantServed(t, e.md("alice", e.ids[0]))
	wantRefused(t, e.md("alice", e.ids[1]), 1, 1)
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM audit_log WHERE action=?`, AuditReadQuotaReached); n != 2 {
		t.Fatalf("read.quota_reached rows on day two: %d", n)
	}
}

func TestReadQuotaNearHeaderAndAuditStartAtEightyPercent(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 10, 10)
	tok := e.mintAPI("alice", mcpLevelAccount, 7)
	for i := range 7 {
		w := e.md("alice", e.ids[i])
		wantServed(t, w)
		if h := w.Header().Get("X-Read-Quota"); h != "" {
			t.Fatalf("read %d carries %q", i+1, h)
		}
	}
	near := func() int {
		return scalar[int](t, e.s.st, `SELECT COUNT(*) FROM audit_log WHERE action=?`, AuditReadQuotaNear)
	}
	if near() != 0 {
		t.Fatal("near signalled too early")
	}
	if h := e.md("alice", e.ids[7]).Header().Get("X-Read-Quota"); h != "8/10" {
		t.Fatalf("header = %q, want 8/10", h)
	}
	if h := e.v1(tok, e.ids[0]).Header().Get("X-Read-Quota"); h != "8/10" {
		t.Fatalf("v1 header = %q", h)
	}
	if h := e.do("alice", "GET", "/api/stock/600000", "").Header().Get("X-Read-Quota"); h != "8/10" {
		t.Fatalf("stock page header = %q", h)
	}
	if h := e.do("alice", "GET", "/api/run/"+strconv.FormatInt(e.ids[0], 10), "").Header().Get("X-Read-Quota"); h != "8/10" {
		t.Fatalf("run page header = %q", h)
	}
	var out struct {
		Notice string `json:"notice"`
	}
	e.callOK(tok, "get_report", map[string]any{"id": e.ids[8]}, &out)
	if !strings.Contains(out.Notice, "9") || !strings.Contains(out.Notice, "10") {
		t.Fatalf("notice = %q", out.Notice)
	}
	if near() != 1 {
		t.Fatalf("read.quota_near rows: %d, want 1", near())
	}
}

// ---------- the reader endpoint ----------

func TestReadQuotaReaderEndpoint(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 5, 1)
	wantServed(t, e.md("alice", e.ids[0]))
	get := func(user string) map[string]any {
		w := e.do(user, "GET", "/api/read-quota", "")
		wantServed(t, w)
		return decodeMap(t, w)
	}
	want := map[string]any{"limit": float64(5), "used": float64(1), "remaining": float64(4), "unlimited": false,
		"resets_at": "2026-12-26T16:00:00Z", "export_allowed": false}
	if got := get("alice"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := get("admin"); got["unlimited"] != true || got["limit"] != float64(0) {
		t.Fatalf("admin = %v", got)
	}
	e.setLimit(0)
	if got := get("alice"); got["unlimited"] != true {
		t.Fatalf("unlimited unit = %v", got)
	}
	if w := e.do("", "GET", "/api/read-quota", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", w.Code)
	}
}

// ---------- 13. deletion ----------

func TestReadQuotaRowsAreDeletedWithTheAccount(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 5, 2)
	wantServed(t, e.md("alice", e.ids[0]))
	wantServed(t, e.md("bob", e.ids[1]))
	if err := e.s.st.DeleteUser("alice"); err != nil {
		t.Fatal(err)
	}
	if e.counted("alice") != 0 || e.counted("bob") != 1 {
		t.Fatalf("alice %d, bob %d", e.counted("alice"), e.counted("bob"))
	}
}

// A later page of a report counted today is free; a new report over MCP is refused.
func TestReadQuotaLaterMCPPagesAreFree(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 1, 1)
	tok := e.mintAPI("alice", mcpLevelAccount, 7)
	long := e.seedReport("700000", "long", "", strings.Repeat("line of the report\n", 20000))
	var first mcpGetReportOut
	e.callOK(tok, "get_report", map[string]any{"id": long}, &first)
	if first.NextCursor == "" {
		t.Fatal("the fixture does not page")
	}
	if res := e.call(tok, "get_report", map[string]any{"id": long, "cursor": first.NextCursor}); res.IsError {
		t.Fatalf("second page refused: %s", res.text())
	}
	if res := e.mcpRead(tok, e.ids[0]); !res.IsError {
		t.Fatal("a second report was served")
	}
}

func TestReadQuotaGatesARevisionRead(t *testing.T) {
	t.Parallel()
	e := newQuotaEnv(t, 1, 1)
	mustExec(t, e.s.st, `UPDATE users SET role='editor' WHERE username='alice'`)
	manual := e.seedReport("700001", "hand written", e.s.st.ManualVersion(), "# current")
	mustExec(t, e.s.st, `INSERT INTO report_revisions(id,report_id,saved_at,author,title,symbol,name,rtype,rdate,kind,source,body_md)
		VALUES(1,?,'2026-12-01T00:00:00Z','alice','t','700001','n','note','2026-12-01','alpha','','# old')`, manual)
	wantServed(t, e.md("alice", e.ids[0]))
	wantRefused(t, e.do("alice", "GET", fmt.Sprintf("/api/reports/%d/revisions/1", manual), ""), 1, 1)
}
