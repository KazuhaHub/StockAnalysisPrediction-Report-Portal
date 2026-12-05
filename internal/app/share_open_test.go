package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// POST /api/share/open (ADR 0049): the public endpoint and its guards.

func randomShareToken(t *testing.T) string {
	t.Helper()
	tok, _, err := newShareToken()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func sortedKeys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestShareOpenServesTheClosedFieldList(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	mustExec(t, e.s.st, `UPDATE users SET display_name=? WHERE username=?`, "Alice A", "alice")
	e.s.st.SaveVersion(ReportVersion{Name: "ext", Label: "External edition", Visibility: VisibilityAll})
	rid := e.report("closed", "ext")
	made := e.create("alice", rid, 7, "")
	w := e.open(made.Token, "", "")
	wantStatus(t, w, 200, "")
	got := decodeBody(t, w)
	want := []string{"body", "date", "expires_at", "name", "share_id", "shared_by", "symbol", "title", "version_label"}
	if !reflect.DeepEqual(sortedKeys(got), want) {
		t.Fatalf("keys = %v, want exactly %v", sortedKeys(got), want)
	}
	if got["title"] != "closed" || got["body"] != "# body of closed" || got["shared_by"] != "Alice A" ||
		got["version_label"] != "External edition" || got["share_id"] != float64(made.ID) || got["symbol"] != "600519" ||
		got["date"] != "2026-12-01" || got["expires_at"] != *made.Expires {
		t.Errorf("body = %v", got)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	// The view is counted and stamped.
	if sh := e.share(made.ID); sh.Views != 1 || sh.LastOpenedAt == nil {
		t.Errorf("views = %d, last opened = %v", sh.Views, sh.LastOpenedAt)
	}
}

func TestShareUniformRefusal(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("uniform", "")
	mustAddUser(t, e.s, "gone", false)
	mustExec(t, e.s.st, `UPDATE users SET group_id=? WHERE username=?`, e.ou, "gone")

	type tc struct{ name, token, passcode string }
	var cases []tc
	for _, pass := range []string{"", "sesame-seed"} {
		label := map[bool]string{false: "no passcode", true: "passcode"}[pass != ""]
		expired := e.seed("alice", rid, e.in(-time.Hour), pass)
		revoked := e.seed("alice", rid, e.in(time.Hour), pass)
		if _, err := e.s.st.RevokeShare(revoked.ID, e.now()); err != nil {
			t.Fatal(err)
		}
		withdrawn := e.seed("gone", rid, e.in(time.Hour), pass)
		cases = append(cases,
			tc{"expired/" + label, expired.Token, pass}, tc{"revoked/" + label, revoked.Token, pass},
			tc{"withdrawn/" + label, withdrawn.Token, pass}, tc{"withdrawn, no passcode sent/" + label, withdrawn.Token, ""})
	}
	mustExec(t, e.s.st, `UPDATE users SET active=0 WHERE username='gone'`)
	cases = append(cases, tc{"unknown", randomShareToken(t), ""}, tc{"unknown with a passcode", randomShareToken(t), "whatever1"},
		tc{"malformed token", "short", ""}, tc{"empty token", "", ""})

	ref := e.open(randomShareToken(t), "", "")
	if ref.Code != 404 || ref.Body.String() != `{"code":"share_unavailable","error":"share_unavailable"}`+"\n" {
		t.Fatalf("reference refusal: %d %q", ref.Code, ref.Body.String())
	}
	for _, c := range cases {
		w := e.open(c.token, c.passcode, "")
		if w.Code != ref.Code || w.Body.String() != ref.Body.String() || !reflect.DeepEqual(w.Header(), ref.Header()) {
			t.Errorf("%s: %d %q %v differs from the reference %d %q %v", c.name, w.Code, w.Body.String(), w.Header(),
				ref.Code, ref.Body.String(), ref.Header())
		}
	}
}

func TestShareOpenIsTheSameWithAndWithoutASession(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("session", "")
	made := e.create("alice", rid, 7, "")
	plain := e.open(made.Token, "", "")
	wantStatus(t, plain, 200, "")
	withCookie := func(user string) func(*http.Request) {
		return func(r *http.Request) {
			for _, c := range sessionForPath(t, e.s, user, "", "/").Cookies() {
				r.AddCookie(c)
			}
		}
	}
	for name, mut := range map[string]func(*http.Request){
		"owner's session": withCookie("alice"), "another account's session": withCookie("bob"),
		"administrator's session": withCookie("admin"),
		"bearer token":            func(r *http.Request) { r.Header.Set("Authorization", "Bearer tok-all") },
		"garbage cookie":          func(r *http.Request) { r.AddCookie(&http.Cookie{Name: cookieName, Value: "garbage"}) },
	} {
		w := e.open(made.Token, "", "", mut)
		if w.Code != plain.Code || w.Body.String() != plain.Body.String() || !reflect.DeepEqual(w.Header(), plain.Header()) {
			t.Errorf("%s changes the answer: %d %q", name, w.Code, w.Body.String())
		}
	}
	// And the audit row is anonymous whoever was signed in: nothing read the session.
	for _, a := range e.auditRows(AuditShareRead) {
		if a.Actor != "" || a.ActorOU != 0 {
			t.Errorf("share.read row has actor %q ou %d", a.Actor, a.ActorOU)
		}
	}
}

func TestShareScopeWithdrawn(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("scope", "ext")
	e.grantExternal("alice", "ext")
	made := e.create("alice", rid, 7, "")
	wantStatus(t, e.open(made.Token, "", ""), 200, "")

	// The version grant is revoked.
	e.s.st.SetVersionGrants("ext", nil)
	wantStatus(t, e.open(made.Token, "", ""), 404, "share_unavailable")
	e.s.st.SetVersionGrants("ext", []string{userPrincipal("alice")})
	wantStatus(t, e.open(made.Token, "", ""), 200, "") // put back, the link works again

	// Their unit becomes restricted without the audience.
	mustExec(t, e.s.st, `UPDATE users SET restricted=0 WHERE username='alice'`)
	e.s.st.SetVersionGrants("ext", nil)
	mustExec(t, e.s.st, `UPDATE user_groups SET restricted=1 WHERE id=?`, e.ou)
	wantStatus(t, e.open(made.Token, "", ""), 404, "share_unavailable")
}

func TestShareAccountDisabledOrDeleted(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("account", "")
	made := e.create("alice", rid, 7, "")
	mustExec(t, e.s.st, `UPDATE users SET active=0 WHERE username='alice'`)
	wantStatus(t, e.open(made.Token, "", ""), 404, "share_unavailable")
	mustExec(t, e.s.st, `UPDATE users SET active=1 WHERE username='alice'`)
	wantStatus(t, e.open(made.Token, "", ""), 200, "")

	// An account past its own expiry.
	mustExec(t, e.s.st, `UPDATE users SET expires_at='2000-01-01' WHERE username='alice'`)
	wantStatus(t, e.open(made.Token, "", ""), 404, "share_unavailable")
	mustExec(t, e.s.st, `UPDATE users SET expires_at=NULL WHERE username='alice'`)
	wantStatus(t, e.open(made.Token, "", ""), 200, "")

	// Deleted: the link stops, and a recreated account of the same name has no links.
	if err := e.s.st.DeleteUser("alice"); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, e.open(made.Token, "", ""), 404, "share_unavailable")
	e.addReader("alice")
	var n int
	if err := e.s.st.queryRow(`SELECT COUNT(*) FROM shares WHERE created_by='alice'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a recreated account has %d links (%v)", n, err)
	}
	wantStatus(t, e.open(made.Token, "", ""), 404, "share_unavailable")
}

func TestSharePolicySwitchedOff(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("switch", "")
	made := e.create("alice", rid, 7, "")
	e.setUnit(0, 30)
	wantStatus(t, e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":7}`, rid)), 403, "share_disabled")
	wantStatus(t, e.open(made.Token, "", ""), 404, "share_unavailable")
	e.setUnit(1, 30) // saved without revoking: switching back on restores them
	wantStatus(t, e.open(made.Token, "", ""), 200, "")
	// An administrator's link is not governed by the switch.
	adm := e.create("admin", rid, 7, "")
	e.setUnit(0, 30)
	mustExec(t, e.s.st, `UPDATE user_groups SET share_allowed=0 WHERE is_default=1`)
	wantStatus(t, e.open(adm.Token, "", ""), 200, "")
}

func TestShareScopeAndPolicyReadErrorsAnswerTheUniformRefusal(t *testing.T) {
	t.Parallel()
	t.Run("policy", func(t *testing.T) {
		t.Parallel()
		e := newShareEnv(t)
		made := e.create("alice", e.report("policy-error", ""), 7, "")
		child := seedOU(t, e.s.st, e.ou, nil)
		mustExec(t, e.s.st, `UPDATE user_groups SET parent_id=? WHERE id=?`, child, e.ou) // a cycle
		w := e.open(made.Token, "", "")
		wantStatus(t, w, 404, "share_unavailable")
		if strings.Contains(w.Body.String(), "policy-error") {
			t.Error("a body was served")
		}
		// Creating fails closed too. With the OU tree unreadable it is the sign-in policy middleware that
		// answers first, before the handler's own share_disabled check can run.
		wantStatus(t, e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":7}`, 1)), 503, "enrolment_policy_unavailable")
	})
	t.Run("scope", func(t *testing.T) {
		t.Parallel()
		e := newShareEnv(t)
		rid := e.report("scope-error", "ext")
		e.grantExternal("alice", "ext")
		made := e.create("alice", rid, 7, "")
		wantStatus(t, e.open(made.Token, "", ""), 200, "")
		mustExec(t, e.s.st, `ALTER TABLE report_versions RENAME TO report_versions_broken`)
		w := e.open(made.Token, "", "")
		wantStatus(t, w, 404, "share_unavailable")
		if strings.Contains(w.Body.String(), "scope-error") {
			t.Error("a body was served")
		}
	})
}

func TestShareVersionIsolation(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	internal := e.report("same analysis", "internal")
	external := e.report("same analysis", "external")
	if internal == external {
		t.Fatal("the two editions collapsed into one report")
	}
	e.s.st.UpsertReport(Rep{Symbol: "600519", Name: "N", Date: "2026-12-01", RType: "note", Kind: "alpha",
		Title: "same analysis", MD: "internal text", Version: "internal"})
	e.s.st.UpsertReport(Rep{Symbol: "600519", Name: "N", Date: "2026-12-01", RType: "note", Kind: "alpha",
		Title: "same analysis", MD: "external text", Version: "external"})
	a := e.create("alice", external, 7, "")
	b := e.create("alice", internal, 7, "")
	if got := decodeBody(t, e.open(a.Token, "", ""))["body"]; got != "external text" {
		t.Errorf("the external link served %v", got)
	}
	if got := decodeBody(t, e.open(b.Token, "", ""))["body"]; got != "internal text" {
		t.Errorf("the internal link served %v", got)
	}
	// Nothing in an edit can retarget a link.
	wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", a.ID),
		fmt.Sprintf(`{"days":3,"report_id":%d,"resource_id":%d}`, internal, internal)), 200, "")
	if got := e.share(a.ID).ResourceID; got != external {
		t.Fatalf("the link now points at %d, want %d", got, external)
	}
	if got := decodeBody(t, e.open(a.Token, "", ""))["body"]; got != "external text" {
		t.Errorf("after an edit the link served %v", got)
	}
}

func TestShareInternalTypesAreNotServed(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	snap, _, _ := e.s.st.UpsertReport(Rep{Symbol: "600519", Date: "2026-12-01", RType: "公司基础快照", Title: "snap", MD: "plumbing"})
	wantStatus(t, e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":7}`, snap)), 404, "")
	forced := e.seed("alice", snap, e.in(time.Hour), "")
	w := e.open(forced.Token, "", "")
	wantStatus(t, w, 404, "share_unavailable")
	if strings.Contains(w.Body.String(), "plumbing") {
		t.Error("a plumbing report was served")
	}
}

func TestShareReportDeletedAnswers404AndTheRowIsGone(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	for name, remove := range map[string]func(id int64){
		"DeleteReport": func(id int64) {
			if _, err := e.s.st.DeleteReport(id); err != nil {
				t.Fatal(err)
			}
		},
		"cleanup path": func(id int64) {
			var sent string
			if err := e.s.st.queryRow(`SELECT sent_at FROM reports WHERE id=?`, id).Scan(&sent); err != nil {
				t.Fatal(err)
			}
			if n, err := e.s.st.deleteReportChunk([]reportKey{{id: id, sent: sent}}); err != nil || n != 1 {
				t.Fatalf("deleteReportChunk = %d, %v", n, err)
			}
		},
	} {
		rid := e.report("doomed "+name, "")
		made := e.create("alice", rid, 7, "")
		wantStatus(t, e.open(made.Token, "", ""), 200, "")
		remove(rid)
		wantStatus(t, e.open(made.Token, "", ""), 404, "share_unavailable")
		if _, err := e.s.st.ShareByID(made.ID); err == nil {
			t.Errorf("%s: the share row is still there", name)
		}
	}
}

func TestShareNoExpiryStillEnds(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	e.setCeiling("-1")
	e.setUnit(1, -1)
	never := func(report int64) madeShare {
		return e.createBody("alice", fmt.Sprintf(`{"report_id":%d,"never":true}`, report))
	}
	plain := e.report("no-expiry", "")
	made := never(plain)

	// It still opens a year later on a moved clock, and retention does not remove it.
	e.advance(366 * 24 * time.Hour)
	wantStatus(t, e.open(made.Token, "", ""), 200, "")
	e.s.shareRetentionTick(e.now())
	e.advance(3650 * 24 * time.Hour)
	e.s.shareRetentionTick(e.now())
	if _, err := e.s.st.ShareByID(made.ID); err != nil {
		t.Fatalf("retention removed a link that was never revoked: %v", err)
	}
	wantStatus(t, e.open(made.Token, "", ""), 200, "")

	// It still ends when the sharer is disabled...
	mustExec(t, e.s.st, `UPDATE users SET active=0 WHERE username='alice'`)
	wantStatus(t, e.open(made.Token, "", ""), 404, "share_unavailable")
	mustExec(t, e.s.st, `UPDATE users SET active=1 WHERE username='alice'`)
	// ...loses the report...
	ext := e.report("no-expiry ext", "ext")
	e.grantExternal("bob", "ext")
	bobs := e.createBody("bob", fmt.Sprintf(`{"report_id":%d,"never":true}`, ext))
	wantStatus(t, e.open(bobs.Token, "", ""), 200, "")
	e.s.st.SetVersionGrants("ext", nil)
	wantStatus(t, e.open(bobs.Token, "", ""), 404, "share_unavailable")
	// ...or loses the right to share.
	e.setUnit(0, -1)
	wantStatus(t, e.open(made.Token, "", ""), 404, "share_unavailable")
	e.setUnit(1, -1)

	// Revoked, it is removed by retention once it has been ended for the retention period.
	wantStatus(t, e.do("alice", "POST", fmt.Sprintf("/api/shares/%d/revoke", made.ID), ""), 200, "")
	e.advance(31 * 24 * time.Hour)
	e.s.shareRetentionTick(e.now())
	if _, err := e.s.st.ShareByID(made.ID); err == nil {
		t.Error("a revoked link was not removed by retention")
	}
}

// ---------- passcode ----------

func TestSharePasscodeLock(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("lock", "")
	made := e.seed("alice", rid, e.in(24*time.Hour), "sesame-seed")

	wantStatus(t, e.open(made.Token, "", ""), 401, "passcode_required")
	for i := 1; i <= 5; i++ {
		wantStatus(t, e.open(made.Token, "wrong-pass", ""), 401, "passcode_invalid")
	}
	// The sixth wrong passcode inside the window is refused outright, and so is the correct one.
	w := e.open(made.Token, "wrong-pass", "")
	wantStatus(t, w, 429, "passcode_locked")
	if w.Header().Get("Retry-After") == "" {
		t.Error("a lock carries no Retry-After")
	}
	wantStatus(t, e.open(made.Token, "sesame-seed", ""), 429, "passcode_locked")
	wantStatus(t, e.open(made.Token, "", ""), 429, "passcode_locked")
	if rows := e.auditRows(AuditShareRead); len(rows) != 0 {
		t.Errorf("%d reads audited while locked", len(rows))
	}
	// The sharer's list marks it locked.
	if lockedRow := decodeBodyList(t, e.do("alice", "GET", "/api/shares", "")); len(lockedRow) != 1 || lockedRow[0]["locked"] != true {
		t.Errorf("list = %v, want locked", lockedRow)
	}
	// When the window ends the correct passcode works again.
	e.advance(15*time.Minute + time.Second)
	wantStatus(t, e.open(made.Token, "sesame-seed", ""), 200, "")
	if lockedRow := decodeBodyList(t, e.do("alice", "GET", "/api/shares", "")); lockedRow[0]["locked"] != false {
		t.Errorf("still marked locked: %v", lockedRow)
	}
}

func decodeBodyList(t *testing.T, w *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, r := range decodeBody(t, w)["shares"].([]any) {
		out = append(out, r.(map[string]any))
	}
	return out
}

func TestShareLockIsConfigurable(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	e.setLimit(setSharePasscodeFailMax, 3)
	e.setLimit(setSharePasscodeLockMin, 5)
	made := e.seed("alice", e.report("lock-cfg", ""), e.in(time.Hour), "sesame-seed")
	for i := 0; i < 3; i++ {
		wantStatus(t, e.open(made.Token, "wrong-pass", ""), 401, "passcode_invalid")
	}
	wantStatus(t, e.open(made.Token, "sesame-seed", ""), 429, "passcode_locked")
	e.advance(5*time.Minute + time.Second)
	wantStatus(t, e.open(made.Token, "sesame-seed", ""), 200, "")
}

func TestShareLockSurvivesAFlood(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.seed("alice", e.report("flood", ""), e.in(24*time.Hour), "sesame-seed")
	id := made.ID
	for i := 0; i < 5; i++ {
		e.open(made.Token, "wrong-pass", "")
	}
	if locked, _ := e.s.shareState().guard.locked(id); !locked {
		t.Fatal("the link did not lock")
	}
	// 5,000 opens from distinct addresses with random tokens: the guard holds one entry per existing row,
	// so nothing here can displace or reset the lock, and the per-address table dropping its contents
	// under the flood changes nothing for the link.
	for i := 0; i < 5000; i++ {
		addr := fmt.Sprintf("10.%d.%d.%d", (i>>16)&255, (i>>8)&255, i&255)
		if w := e.open(randomShareToken(t), "x", addr); w.Code != 404 {
			t.Fatalf("flood request %d answered %d", i, w.Code)
		}
	}
	if n := e.s.shareState().guard.size(); n != 1 {
		t.Errorf("the guard holds %d entries after a flood of unknown tokens, want only the link's", n)
	}
	if locked, _ := e.s.shareState().guard.locked(id); !locked {
		t.Error("the flood cleared the lock")
	}
	if n := e.s.shareState().guard.failures(id); n != 5 {
		t.Errorf("the flood changed the failure count to %d", n)
	}
	wantStatus(t, e.open(made.Token, "sesame-seed", ""), 429, "passcode_locked")
}

func TestShareBcryptIsGated(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	var compares atomic.Int64
	rt := e.s.shareState()
	inner := rt.compare
	rt.compare = func(h, p []byte) error { compares.Add(1); return inner(h, p) }
	rid := e.report("gated", "")
	made := e.seed("alice", rid, e.in(24*time.Hour), "sesame-seed")
	calls := func() int64 { return compares.Load() }

	// An unknown token.
	e.open(randomShareToken(t), "sesame-seed", "")
	// An ended or withdrawn link.
	ended := e.seed("alice", rid, e.in(-time.Hour), "sesame-seed")
	e.open(ended.Token, "sesame-seed", "")
	if calls() != 0 {
		t.Fatalf("%d comparisons for unknown or ended tokens", calls())
	}
	// A locked link: five real comparisons take the lock, then none.
	for i := 0; i < 5; i++ {
		e.open(made.Token, "wrong-pass", "")
	}
	if calls() != 5 {
		t.Fatalf("%d comparisons for five wrong passcodes", calls())
	}
	e.open(made.Token, "sesame-seed", "")
	e.open(made.Token, "wrong-pass", "")
	if calls() != 5 {
		t.Errorf("a locked link was compared: %d", calls())
	}
	// A link whose sharer has lost the right to read the report is refused before the passcode is
	// looked at: a correct passcode costs no comparison.
	ext := e.report("gated ext", "ext")
	e.grantExternal("bob", "ext")
	withdrawn := e.seed("bob", ext, e.in(24*time.Hour), "sesame-seed")
	before0 := calls()
	wantStatus(t, e.open(withdrawn.Token, "sesame-seed", ""), 200, "")
	if calls() != before0+1 {
		t.Fatalf("a readable link was not compared: %d", calls()-before0)
	}
	e.s.st.SetVersionGrants("ext", nil)
	wantStatus(t, e.open(withdrawn.Token, "sesame-seed", ""), 404, "share_unavailable")
	wantStatus(t, e.open(withdrawn.Token, "wrong-pass", ""), 404, "share_unavailable")
	if calls() != before0+1 {
		t.Errorf("a withdrawn link was compared: %d", calls()-before0)
	}
	// A passcode over bcrypt's limit is not hashed at all.
	fresh := e.seed("alice", rid, e.in(24*time.Hour), "sesame-seed")
	e.open(fresh.Token, strings.Repeat("x", 73), "")
	if calls() != before0+1 {
		t.Errorf("an oversize passcode reached bcrypt: %d", calls())
	}

	// Over the verification budget (10 a minute): the eleventh does not compare.
	budget := e.seed("alice", rid, e.in(24*time.Hour), "sesame-seed")
	before := calls()
	for i := 0; i < 10; i++ {
		wantStatus(t, e.open(budget.Token, "sesame-seed", ""), 200, "")
	}
	if calls()-before != 10 {
		t.Fatalf("%d comparisons for ten verifications", calls()-before)
	}
	wantStatus(t, e.open(budget.Token, "sesame-seed", ""), 429, "rate_limited")
	if calls()-before != 10 {
		t.Errorf("an over-budget request was compared")
	}

	// Over the open budget: the request is refused before the rules, so before any comparison too.
	e.setLimit(setShareOpenPerLinkMin, 10)
	over := e.seed("alice", rid, e.in(24*time.Hour), "sesame-seed")
	for i := 0; i < 10; i++ {
		e.open(over.Token, "wrong-pass", fmt.Sprintf("10.9.9.%d", i))
	}
	before = calls()
	wantStatus(t, e.open(over.Token, "sesame-seed", "10.9.9.99"), 429, "rate_limited")
	if calls() != before {
		t.Error("an over-budget link was compared")
	}
}

func TestShareScopeWorkIsBounded(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	e.setLimit(setShareOpenPerLinkMin, 10)
	made := e.create("alice", e.report("bounded", ""), 7, "")
	for i := 0; i < 10; i++ {
		wantStatus(t, e.open(made.Token, "", fmt.Sprintf("10.1.1.%d", i)), 200, "")
	}
	// From here any resolution of the sharer's policy or scope fails, and would answer 404. The
	// eleventh open answers 429, so none was attempted.
	mustExec(t, e.s.st, `ALTER TABLE user_groups RENAME TO user_groups_broken`)
	wantStatus(t, e.open(made.Token, "", "10.1.1.50"), 429, "rate_limited")
	// The budget is a window: after a minute the rules run again (and now fail closed, as they must).
	e.advance(time.Minute + time.Second)
	wantStatus(t, e.open(made.Token, "", "10.1.1.51"), 404, "share_unavailable")
}

func TestSharePerAddressDampingAndLimitsApplyLive(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("live-limits", ""), 7, "")
	// A portal that never saved a limit reports the defaults.
	for _, sp := range shareLimitSpecs {
		if got := e.s.shareLimitsJSON()[sp.key]; got != sp.def {
			t.Errorf("%s = %v, want the default %d", sp.key, got, sp.def)
		}
	}
	e.setLimit(setShareOpenPerIPMin, 10)
	for i := 0; i < 10; i++ {
		wantStatus(t, e.open(made.Token, "", "198.51.100.7"), 200, "")
	}
	wantStatus(t, e.open(made.Token, "", "198.51.100.7"), 429, "rate_limited")
	wantStatus(t, e.open(made.Token, "", "198.51.100.8"), 200, "")

	// Lowering the per-link limit takes effect on the next open, with no restart.
	e.setLimit(setShareOpenPerLinkMin, 12)
	var codes []int
	for i := 0; i < 4; i++ {
		codes = append(codes, e.open(made.Token, "", fmt.Sprintf("203.0.113.%d", i)).Code)
	}
	if !reflect.DeepEqual(codes, []int{200, 429, 429, 429}) {
		// 11 opens were already counted in this minute (10 + 1); the budget of 12 leaves one.
		t.Errorf("codes after lowering the per-link limit = %v", codes)
	}
}

func TestShareIPv6CountsByItsSlash64(t *testing.T) {
	t.Parallel()
	if a, b := shareAddrKey("2001:db8:1:2:aaaa::1"), shareAddrKey("2001:db8:1:2:bbbb::9"); a != b {
		t.Errorf("one /64 is two keys: %q %q", a, b)
	}
	if a, b := shareAddrKey("2001:db8:1:2::1"), shareAddrKey("2001:db8:1:3::1"); a == b {
		t.Errorf("two /64s share a key: %q", a)
	}
	if shareAddrKey("203.0.113.9") != "203.0.113.9" || shareAddrKey("::ffff:203.0.113.9") != "203.0.113.9" {
		t.Error("IPv4 is not kept as it is")
	}
	e := newShareEnv(t)
	e.setLimit(setShareOpenPerIPMin, 10)
	made := e.create("alice", e.report("v6", ""), 7, "")
	for i := 0; i < 10; i++ {
		e.open(made.Token, "", fmt.Sprintf("[2001:db8:1:2:%x::1]", i+1))
	}
	// The same /64, a new low half: still the same budget.
	req := httptest.NewRequest(http.MethodPost, "/api/share/open", strings.NewReader(`{"token":"`+made.Token+`"}`))
	req.RemoteAddr = "[2001:db8:1:2:ffff::7]:1234"
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, req)
	wantStatus(t, w, 429, "rate_limited")
}

// ---------- audit ----------

func TestShareLockIsAuditedOncePerLinkPerDay(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	e.s.st.SetSetting("timezone", "UTC")
	made := e.seed("alice", e.report("lock-audit", ""), e.in(72*time.Hour), "sesame-seed")
	lock := func() {
		for i := 0; i < 5; i++ {
			e.open(made.Token, "wrong-pass", "192.0.2.77")
		}
		wantStatus(t, e.open(made.Token, "sesame-seed", "192.0.2.77"), 429, "passcode_locked")
	}
	lock()
	e.advance(16 * time.Minute)
	lock() // locks again the same day
	e.advance(16 * time.Minute)
	lock()
	rows := e.audited(AuditShareLock, made.ID)
	if len(rows) != 1 {
		t.Fatalf("%d share.lock rows for three locks in one day, want 1", len(rows))
	}
	if rows[0].Actor != "" || rows[0].IP != "192.0.2.77" || !strings.Contains(rows[0].Detail, fmt.Sprintf(`"report_id":%d`, e.share(made.ID).ResourceID)) {
		t.Errorf("lock row = %+v", rows[0])
	}
	// The next panel day writes one more.
	e.setNow(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC))
	lock()
	if rows := e.audited(AuditShareLock, made.ID); len(rows) != 2 {
		t.Errorf("%d rows after the next day's lock, want 2", len(rows))
	}
}

func TestShareReadAuditHasACeiling(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	e.s.st.SetSetting("timezone", "UTC")
	e.setLimit(setShareOpenPerLinkMin, 1200)
	made := e.create("alice", e.report("audit-ceiling", ""), 30, "")

	// Repeated opens from one address in a day: one row.
	for i := 0; i < 5; i++ {
		wantStatus(t, e.open(made.Token, "", "192.0.2.1"), 200, "")
	}
	if rows := e.audited(AuditShareRead, made.ID); len(rows) != 1 {
		t.Fatalf("%d rows for one address, want 1", len(rows))
	}
	// 200 distinct addresses: 50 rows and one overflow row, and every served open counted in views.
	opens := 5
	for i := 0; i < 200; i++ {
		wantStatus(t, e.open(made.Token, "", fmt.Sprintf("198.51.%d.%d", i/250, i%250+1)), 200, "")
		opens++
	}
	rows := e.audited(AuditShareRead, made.ID)
	if len(rows) != 51 {
		t.Fatalf("%d rows, want 50 addresses and one overflow", len(rows))
	}
	overflow := 0
	for _, r := range rows {
		if strings.Contains(r.Detail, `"overflow":true`) {
			overflow++
		} else if r.IP == "" || r.Actor != "" || !strings.Contains(r.Detail, "report_id") {
			t.Errorf("read row = %+v", r)
		}
	}
	if overflow != 1 {
		t.Errorf("%d overflow rows", overflow)
	}
	if got := e.share(made.ID).Views; got != int64(opens) {
		t.Errorf("views = %d, want every open counted (%d)", got, opens)
	}
	// An IPv6 address counts by its /64.
	e.open(made.Token, "", "[2001:db8:7:7::1]")
	if got := len(e.audited(AuditShareRead, made.ID)); got != 51 {
		t.Errorf("a new address after the ceiling wrote a row: %d", got)
	}
	// A new panel day starts the count again.
	e.setNow(time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC))
	e.open(made.Token, "", "192.0.2.1")
	if got := len(e.audited(AuditShareRead, made.ID)); got != 52 {
		t.Errorf("rows after the next day = %d, want 52", got)
	}
}

func TestShareFailedOpensAreNotAudited(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.seed("alice", e.report("quiet", ""), e.in(time.Hour), "sesame-seed")
	e.open(randomShareToken(t), "", "")
	e.open(made.Token, "", "")
	e.open(made.Token, "wrong-pass", "")
	e.setUnit(0, 30)
	e.open(made.Token, "sesame-seed", "")
	all, _ := e.s.st.ListAudit(AuditFilter{Limit: 100})
	if len(all) != 0 {
		t.Fatalf("failed opens wrote %d audit rows: %+v", len(all), all)
	}
}
