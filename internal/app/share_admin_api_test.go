package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// The administrator's share console API and the guards around the whole feature (ADR 0049).

func (e *shareEnv) adminList(query string) map[string]any {
	e.t.Helper()
	w := e.do("admin", "GET", "/api/admin/shares"+query, "")
	wantStatus(e.t, w, 200, "")
	return decodeBody(e.t, w)
}

func idsOf(t *testing.T, list map[string]any) []int64 {
	t.Helper()
	var out []int64
	for _, r := range list["shares"].([]any) {
		out = append(out, int64(r.(map[string]any)["id"].(float64)))
	}
	return out
}

func sameIDs(got []int64, want ...int64) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[int64]int{}
	for _, g := range got {
		seen[g]++
	}
	for _, w := range want {
		seen[w]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}

func TestShareAdminRoutesAreGated(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("gate", ""), 7, "")
	var checked int
	for _, row := range e.s.routeTable {
		if !strings.Contains(row.pattern, "/api/admin/shares") {
			continue
		}
		checked++
		method, path, _ := strings.Cut(row.pattern, " ")
		path = strings.NewReplacer("{id}", fmt.Sprint(made.ID), "{ou}", fmt.Sprint(e.ou)).Replace(path)
		body := "{}"
		if w := e.do("", method, path, body); w.Code != http.StatusUnauthorized {
			t.Errorf("%s without a session = %d, want 401", row.pattern, w.Code)
		}
		if w := e.do("alice", method, path, body); w.Code != http.StatusForbidden {
			t.Errorf("%s as a reader = %d, want 403", row.pattern, w.Code)
		}
	}
	if checked != 12 {
		t.Errorf("checked %d admin share routes, want 12", checked)
	}
	// The reader routes need a session and nothing more.
	for _, p := range []string{"GET /api/shares", "GET /api/shares/policy"} {
		method, path, _ := strings.Cut(p, " ")
		if w := e.do("", method, path, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("%s without a session = %d", p, w.Code)
		}
	}
}

func TestShareResponsesNeverCarryATokenOrItsHash(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("secret", ""), 7, "sesame-seed")
	var hash string
	if err := e.s.st.queryRow(`SELECT token_hash FROM shares WHERE id=?`, made.ID).Scan(&hash); err != nil || hash == "" {
		t.Fatalf("hash %q, %v", hash, err)
	}
	id := fmt.Sprint(made.ID)
	for name, raw := range map[string]string{
		"reader list":   e.do("alice", "GET", "/api/shares", "").Body.String(),
		"admin list":    e.do("admin", "GET", "/api/admin/shares", "").Body.String(),
		"admin detail":  e.do("admin", "GET", "/api/admin/shares/"+id, "").Body.String(),
		"admin history": e.do("admin", "GET", "/api/admin/shares/"+id+"/history", "").Body.String(),
		"admin edit":    e.do("admin", "PATCH", "/api/admin/shares/"+id, `{"days":3}`).Body.String(),
		"reader edit":   e.do("alice", "PATCH", "/api/shares/"+id, `{"days":3}`).Body.String(),
		"admin revoke":  e.do("admin", "POST", "/api/admin/shares/"+id+"/revoke", "").Body.String(),
	} {
		low := strings.ToLower(raw)
		if strings.Contains(raw, made.Token) || strings.Contains(raw, hash) || strings.Contains(low, "token") ||
			strings.Contains(low, "passcode_hash") || strings.Contains(raw, "$2a$") {
			t.Errorf("%s leaks a secret: %s", name, raw)
		}
	}
}

func TestShareAdminEditCountsFromNowAndIsBoundedByTheCeilingAlone(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	e.setCeiling("100")
	made := e.create("alice", e.report("admin-edit", ""), 7, "")
	e.advance(10 * 24 * time.Hour) // the link has expired by now
	path := fmt.Sprintf("/api/admin/shares/%d", made.ID)
	// An administrator is not held to the sharer's unit (30 days), only to the ceiling.
	w := e.do("admin", "PATCH", path, `{"days":90}`)
	wantStatus(t, w, 200, "")
	want := shareInstant(e.now().AddDate(0, 0, 90))
	if got := decodeBody(t, w)["expires_at"]; got != want {
		t.Errorf("expires_at = %v, want %s (counted from now, not from the old expiry)", got, want)
	}
	wantStatus(t, e.do("admin", "PATCH", path, `{"days":101}`), 422, "share_days")
	wantStatus(t, e.do("admin", "PATCH", path, `{"days":0}`), 422, "share_days")
	wantStatus(t, e.do("admin", "PATCH", path, `{"never":true}`), 422, "share_days") // a finite ceiling forbids it
	e.setCeiling("-1")
	wantStatus(t, e.do("admin", "PATCH", path, `{"never":true}`), 200, "")
	if rows := e.audited(AuditShareUpdate, made.ID); len(rows) != 2 || !strings.Contains(rows[0].Detail, `"by":"admin"`) {
		t.Errorf("update rows = %+v", rows)
	}
	wantStatus(t, e.do("admin", "PATCH", "/api/admin/shares/999999", `{"days":3}`), 404, "not_found")
	// Revoked is final here too.
	wantStatus(t, e.do("admin", "POST", path+"/revoke", ""), 200, "")
	wantStatus(t, e.do("admin", "PATCH", path, `{"days":3}`), 409, "share_revoked")
}

func TestShareAdminDeleteNeedsAnEndedLinkAndKeepsHistory(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("delete", ""), 7, "")
	path := fmt.Sprintf("/api/admin/shares/%d", made.ID)
	wantStatus(t, e.do("admin", "DELETE", path, ""), 409, "share_live")
	if _, err := e.s.st.ShareByID(made.ID); err != nil {
		t.Fatal("a live link was deleted")
	}
	wantStatus(t, e.do("admin", "POST", path+"/revoke", ""), 200, "")
	wantStatus(t, e.do("admin", "DELETE", path, ""), 200, "")
	wantStatus(t, e.do("admin", "GET", path, ""), 404, "not_found")
	wantStatus(t, e.do("admin", "DELETE", path, ""), 404, "not_found")

	// The history is the record of what happened and outlives the row.
	w := e.do("admin", "GET", path+"/history", "")
	wantStatus(t, w, 200, "")
	var actions []string
	for _, r := range decodeBody(t, w)["items"].([]any) {
		actions = append(actions, r.(map[string]any)["action"].(string))
	}
	if strings.Join(actions, ",") != "share.delete,share.revoke,share.create" {
		t.Errorf("history = %v", actions)
	}
}

func TestShareAdminBulk(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("bulk", "")
	a, b := e.create("alice", rid, 7, ""), e.create("bob", rid, 7, "")
	ended := e.seed("alice", rid, e.in(-time.Hour), "")
	bulk := func(body string) *httptest.ResponseRecorder {
		return e.do("admin", "POST", "/api/admin/shares/bulk", body)
	}

	// Bad input.
	wantStatus(t, bulk(`{"action":"revoke","ids":[]}`), 400, "bad_request")
	wantStatus(t, bulk(`{"action":"nuke","ids":[1]}`), 400, "bad_request")
	var many []string
	for i := 1; i <= 501; i++ {
		many = append(many, fmt.Sprint(i))
	}
	wantStatus(t, bulk(`{"action":"revoke","ids":[`+strings.Join(many, ",")+`]}`), 400, "bulk_too_large")

	// A missing id is a 404 and nothing changes: one transaction.
	wantStatus(t, bulk(fmt.Sprintf(`{"action":"revoke","ids":[%d,%d,999999]}`, a.ID, b.ID)), 404, "not_found")
	if e.share(a.ID).RevokedAt != nil || e.share(b.ID).RevokedAt != nil {
		t.Fatal("a failed bulk revoke changed a link")
	}
	// Deleting a set that contains a live link is a 409 and nothing is removed.
	wantStatus(t, bulk(fmt.Sprintf(`{"action":"delete","ids":[%d,%d]}`, ended.ID, a.ID)), 409, "share_live")
	if _, err := e.s.st.ShareByID(ended.ID); err != nil {
		t.Fatal("a failed bulk delete removed a link")
	}

	// Revoke: ended links are skipped and counted, live ones change, one audit row each.
	w := bulk(fmt.Sprintf(`{"action":"revoke","ids":[%d,%d,%d,%d]}`, a.ID, b.ID, ended.ID, a.ID))
	wantStatus(t, w, 200, "")
	if got := decodeBody(t, w); got["changed"] != float64(2) || got["skipped"] != float64(1) {
		t.Errorf("bulk revoke = %v, want changed 2 skipped 1", got)
	}
	for _, id := range []int64{a.ID, b.ID} {
		if rows := e.audited(AuditShareRevoke, id); len(rows) != 1 {
			t.Errorf("link %d has %d revoke rows", id, len(rows))
		}
		wantStatus(t, e.open(map[int64]string{a.ID: a.Token, b.ID: b.Token}[id], "", ""), 404, "share_unavailable")
	}
	if rows := e.audited(AuditShareRevoke, ended.ID); len(rows) != 0 {
		t.Errorf("a skipped link was audited")
	}
	// Delete the ended ones.
	w = bulk(fmt.Sprintf(`{"action":"delete","ids":[%d,%d,%d]}`, a.ID, b.ID, ended.ID))
	wantStatus(t, w, 200, "")
	if got := decodeBody(t, w); got["changed"] != float64(3) {
		t.Errorf("bulk delete = %v", got)
	}
	if n := len(e.auditRows(AuditShareDelete)); n != 3 {
		t.Errorf("%d delete rows, want one per link", n)
	}
}

func TestShareAdminListFiltersAgreeWithState(t *testing.T) {
	forShareEnvs(t, func(t *testing.T, e *shareEnv) {
		r1, r2 := e.report("filter-1", ""), e.report("filter-2", "")
		live := e.create("alice", r1, 7, "sesame-seed")
		other := e.create("bob", r2, 7, "")
		ended := e.seed("alice", r2, e.in(-time.Hour), "")
		revoked := e.create("alice", r1, 7, "")
		e.do("alice", "POST", fmt.Sprintf("/api/shares/%d/revoke", revoked.ID), "")
		wantStatus(t, e.open(other.Token, "", ""), 200, "")

		cases := []struct {
			query string
			want  []int64
		}{
			{"", []int64{live.ID, other.ID, ended.ID, revoked.ID}},
			{"?state=live", []int64{live.ID, other.ID}},
			{"?state=ended", []int64{ended.ID, revoked.ID}},
			{"?state=all", []int64{live.ID, other.ID, ended.ID, revoked.ID}},
			{"?sharer=bob", []int64{other.ID}},
			{"?sharer=alice", []int64{live.ID, ended.ID, revoked.ID}},
			{"?report_id=" + fmt.Sprint(r2), []int64{other.ID, ended.ID}},
			{"?passcode=yes", []int64{live.ID}},
			{"?passcode=no", []int64{other.ID, ended.ID, revoked.ID}},
			{"?opened=yes", []int64{other.ID}},
			{"?opened=never", []int64{live.ID, ended.ID, revoked.ID}},
			{"?q=filter-2", []int64{other.ID, ended.ID}},
			{"?q=%25", nil}, // a wildcard is a literal, so nothing matches it
			{"?created_from=2000-01-01&created_to=2000-01-02", nil},
			{"?state=live&sharer=alice&passcode=yes", []int64{live.ID}},
		}
		for _, c := range cases {
			list := e.adminList(c.query)
			if got := idsOf(t, list); !sameIDs(got, c.want...) {
				t.Errorf("%q = %v, want %v", c.query, got, c.want)
			}
			if int(list["total"].(float64)) != len(c.want) {
				t.Errorf("%q total = %v, want %d", c.query, list["total"], len(c.want))
			}
		}
		// The state a row reports is the one the filter used.
		for _, r := range e.adminList("?state=live")["shares"].([]any) {
			if r.(map[string]any)["state"] != "live" {
				t.Errorf("a live-filtered row is %v", r)
			}
		}
		// Bad values are refused, not ignored.
		for _, q := range []string{"?state=bogus", "?sort=bogus", "?passcode=maybe", "?created_from=yesterday", "?report_id=x", "?ou=999999"} {
			if w := e.do("admin", "GET", "/api/admin/shares"+q, ""); w.Code != 400 && w.Code != 404 {
				t.Errorf("%q answered %d", q, w.Code)
			}
		}
		// Paging.
		first := e.adminList("?page_size=3&sort=created")
		second := e.adminList("?page_size=3&page=2&sort=created")
		if len(first["shares"].([]any)) != 3 || len(second["shares"].([]any)) != 1 || first["total"] != float64(4) {
			t.Errorf("paging: %v / %v", first, second)
		}
	})
}

func TestShareAdminSortPutsNeverExpiringLast(t *testing.T) {
	forShareEnvs(t, func(t *testing.T, e *shareEnv) {
		e.setCeiling("-1")
		e.setUnit(1, -1)
		rid := e.report("sort", "")
		short := e.create("alice", rid, 3, "")
		long := e.create("alice", rid, 20, "")
		never := e.createBody("alice", fmt.Sprintf(`{"report_id":%d,"never":true}`, rid))
		for _, c := range []struct {
			sort string
			want []int64
		}{
			{"expires", []int64{short.ID, long.ID, never.ID}},
			{"-expires", []int64{long.ID, short.ID, never.ID}},
		} {
			got := idsOf(t, e.adminList("?sort="+c.sort))
			if fmt.Sprint(got) != fmt.Sprint(c.want) {
				t.Errorf("sort=%s = %v, want %v", c.sort, got, c.want)
			}
		}
		if got := idsOf(t, e.adminList("?no_expiry=1")); !sameIDs(got, never.ID) {
			t.Errorf("no_expiry = %v", got)
		}
	})
}

func TestShareAdminListFiltersByOUSubtree(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	kid := seedOU(t, e.s.st, e.ou, nil)
	other := seedOU(t, e.s.st, 0, nil)
	mustAddUser(t, e.s, "kiddo", false)
	mustAddUser(t, e.s, "outsider", false)
	mustExec(t, e.s.st, `UPDATE users SET group_id=? WHERE username='kiddo'`, kid)
	mustExec(t, e.s.st, `UPDATE users SET group_id=? WHERE username='outsider'`, other)
	rid := e.report("ou-filter", "")
	a := e.seed("alice", rid, e.in(time.Hour), "")
	k := e.seed("kiddo", rid, e.in(time.Hour), "")
	o := e.seed("outsider", rid, e.in(time.Hour), "")
	if got := idsOf(t, e.adminList(fmt.Sprintf("?ou=%d", e.ou))); !sameIDs(got, a.ID, k.ID) {
		t.Errorf("parent unit = %v, want its own and its child's links", got)
	}
	if got := idsOf(t, e.adminList(fmt.Sprintf("?ou=%d", kid))); !sameIDs(got, k.ID) {
		t.Errorf("child unit = %v", got)
	}
	if got := idsOf(t, e.adminList(fmt.Sprintf("?ou=%d", other))); !sameIDs(got, o.ID) {
		t.Errorf("other unit = %v", got)
	}
	row := e.adminList(fmt.Sprintf("?ou=%d", kid))["shares"].([]any)[0].(map[string]any)
	if ou := row["ou"].(map[string]any); ou["id"] != float64(kid) || row["sharer"] != "kiddo" || row["symbol"] != "600519" {
		t.Errorf("row = %v", row)
	}
}

func TestShareAdminPolicyPreviewCountsExactlyWhatStops(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("policy-off", "")
	kidOwn := seedOU(t, e.s.st, e.ou, nil)
	kidInherits := seedOU(t, e.s.st, e.ou, nil)
	mustExec(t, e.s.st, `UPDATE user_groups SET share_allowed=1 WHERE id=?`, kidOwn)
	for name, ou := range map[string]int64{"carol": kidOwn, "dave": kidInherits} {
		mustAddUser(t, e.s, name, false)
		mustExec(t, e.s.st, `UPDATE users SET group_id=? WHERE username=?`, ou, name)
	}
	mustExec(t, e.s.st, `UPDATE users SET group_id=? WHERE username='admin'`, e.ou)

	counted := map[string]madeShare{
		"alice": e.seed("alice", rid, e.in(time.Hour), ""),
		"bob":   e.seed("bob", rid, e.in(time.Hour), "sesame-seed"),
		"dave":  e.seed("dave", rid, nil, ""),
	}
	notCounted := map[string]madeShare{
		"carol (own allow)":  e.seed("carol", rid, e.in(time.Hour), ""),
		"admin":              e.seed("admin", rid, e.in(time.Hour), ""),
		"already expired":    e.seed("alice", rid, e.in(-time.Hour), ""),
		"already revoked":    e.seed("alice", rid, e.in(time.Hour), ""),
		"sharer deactivated": e.seed("bob", rid, e.in(time.Hour), ""),
	}
	e.s.st.RevokeShare(notCounted["already revoked"].ID, e.now())
	mustAddUser(t, e.s, "off", false)
	mustExec(t, e.s.st, `UPDATE users SET group_id=?,active=0 WHERE username='off'`, e.ou)
	e.s.st.exec(`UPDATE shares SET created_by='off' WHERE id=?`, notCounted["sharer deactivated"].ID)

	answers := func() map[string]int {
		out := map[string]int{}
		for k, m := range counted {
			pass := ""
			if k == "bob" {
				pass = "sesame-seed"
			}
			out[k] = e.open(m.Token, pass, "").Code
		}
		for k, m := range notCounted {
			out[k] = e.open(m.Token, "", "").Code
		}
		return out
	}
	before := answers()
	for k := range counted {
		if before[k] != 200 {
			t.Fatalf("%s answered %d before the change", k, before[k])
		}
	}
	for _, k := range []string{"carol (own allow)", "admin"} {
		if before[k] != 200 {
			t.Fatalf("%s answered %d before the change", k, before[k])
		}
	}

	ouPath := fmt.Sprintf("/api/admin/shares/policy/%d", e.ou)
	// The preview writes nothing and counts what would stop.
	w := e.do("admin", "POST", ouPath+"/preview", `{"allowed":false}`)
	wantStatus(t, w, 200, "")
	prev := decodeBody(t, w)
	if prev["withdraws"] != float64(len(counted)) {
		t.Errorf("preview withdraws = %v, want %d", prev["withdraws"], len(counted))
	}
	if after := answers(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the preview changed what answers: %v", after)
	}
	if n := len(e.auditRows(AuditGroupChange)); n != 0 {
		t.Errorf("the preview wrote %d audit rows", n)
	}

	// Saved without revoking: the count equals the links that answered 200 before and 404 after.
	wantStatus(t, e.do("admin", "PUT", ouPath, `{"allowed":false}`), 200, "")
	stopped := 0
	for k, code := range answers() {
		if before[k] == 200 && code == 404 {
			stopped++
		}
	}
	if stopped != len(counted) {
		t.Errorf("%d links stopped, the preview said %d", stopped, len(counted))
	}
	// Switching it back on brings them back, because nothing was revoked.
	wantStatus(t, e.do("admin", "PUT", ouPath, `{"allowed":true}`), 200, "")
	if got := answers(); got["alice"] != 200 || got["dave"] != 200 {
		t.Errorf("switching back on did not restore the links: %v", got)
	}
	// Saved with revoke: they are revoked, audited by the policy, and stay dead after switching back on.
	w = e.do("admin", "PUT", ouPath, `{"allowed":false,"revoke":true}`)
	wantStatus(t, w, 200, "")
	if got := decodeBody(t, w)["revoked"]; got != float64(len(counted)) {
		t.Errorf("revoked = %v, want %d", got, len(counted))
	}
	wantStatus(t, e.do("admin", "PUT", ouPath, `{"allowed":true}`), 200, "")
	got := answers()
	for k := range counted {
		if got[k] != 404 {
			t.Errorf("%s answered %d after a revoking save", k, got[k])
		}
	}
	if got["carol (own allow)"] != 200 || got["admin"] != 200 {
		t.Errorf("unaffected links changed: %v", got)
	}
	rows := e.auditRows(AuditShareRevoke)
	byPolicy := 0
	for _, r := range rows {
		if strings.Contains(r.Detail, `"by":"policy"`) {
			byPolicy++
		}
	}
	if byPolicy != len(counted) {
		t.Errorf("%d share.revoke rows by policy, want %d", byPolicy, len(counted))
	}
}

func TestShareAdminPolicySaveUsesTheOneSpellingForNoLimitAndInherit(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	kid := seedOU(t, e.s.st, e.ou, nil)
	save := func(ou int64, body string) *httptest.ResponseRecorder {
		return e.do("admin", "PUT", fmt.Sprintf("/api/admin/shares/policy/%d", ou), body)
	}
	wantStatus(t, save(kid, `{"max_days":0}`), 400, "share_days_range")
	wantStatus(t, save(kid, `{"max_days":-2}`), 400, "share_days_range")
	wantStatus(t, save(kid, `{"max_days":3651}`), 400, "share_days_range")
	wantStatus(t, save(kid, `{"max_days":"7"}`), 400, "share_days_range")
	wantStatus(t, save(kid, `{"allowed":"yes"}`), 400, "bad_request")
	wantStatus(t, save(kid, `nope`), 400, "bad_request")
	wantStatus(t, save(999999, `{"allowed":true}`), 404, "ou_not_found")
	var defaultID int64
	if err := e.s.st.queryRow(`SELECT id FROM user_groups WHERE is_default=1`).Scan(&defaultID); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, save(defaultID, `{"allowed":null}`), 400, "default_cannot_inherit")

	w := save(kid, `{"max_days":-1}`)
	wantStatus(t, w, 200, "")
	if own := decodeBody(t, w)["group"].(map[string]any)["max_days"].(map[string]any); own["own"] != float64(-1) {
		t.Errorf("max_days = %v, want an own value of -1", own)
	}
	w = save(kid, `{"max_days":null}`)
	wantStatus(t, w, 200, "")
	if own := decodeBody(t, w)["group"].(map[string]any)["max_days"].(map[string]any); own["own"] != nil || own["inherited"] != true {
		t.Errorf("after null max_days = %v, want inherited", own)
	}
	// Audited as a group change with the before and after, and a save that changes nothing writes nothing.
	rows := e.auditRows(AuditGroupChange)
	if len(rows) != 2 || !strings.Contains(rows[0].Detail, `"field":"share_max_days"`) || !strings.Contains(rows[0].Detail, "descendants_changed") {
		t.Errorf("policy audit rows = %+v", rows)
	}
	wantStatus(t, save(kid, `{"max_days":null}`), 200, "")
	if n := len(e.auditRows(AuditGroupChange)); n != 2 {
		t.Errorf("a no-op save wrote a row: %d", n)
	}
	// The read lists every unit with its live-link count.
	list := decodeBody(t, e.do("admin", "GET", "/api/admin/shares/policy", ""))
	if len(list["groups"].([]any)) < 3 || list["ceiling"] != float64(90) {
		t.Errorf("policy = %v", list)
	}
}

func TestShareAdminLimitsAreBoundedAndApplyLive(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	get := func() map[string]any {
		w := e.do("admin", "GET", "/api/admin/shares/limits", "")
		wantStatus(t, w, 200, "")
		return decodeBody(t, w)
	}
	// A portal that never saved a limit reports the defaults.
	limits := get()["limits"].(map[string]any)
	for _, sp := range shareLimitSpecs {
		if limits[sp.key] != float64(sp.def) {
			t.Errorf("%s = %v, want the default %d", sp.key, limits[sp.key], sp.def)
		}
	}
	put := func(body string) *httptest.ResponseRecorder {
		return e.do("admin", "PUT", "/api/admin/shares/limits", body)
	}
	for _, bad := range []string{
		`{"limits":{"share_live_cap":0}}`, `{"limits":{"share_live_cap":5001}}`, `{"limits":{"share_live_cap":null}}`,
		`{"limits":{"share_live_cap":"5"}}`, `{"limits":{"share_live_cap":2.5}}`, `{"limits":{"nonsense":5}}`,
		`{"limits":{"share_max_lifetime_days":0}}`, `{"limits":{"share_max_lifetime_days":3651}}`,
		`{"limits":{"share_max_lifetime_days":null}}`, `{"limits":{"share_open_per_ip_min":9}}`,
		`{"limits":{"share_passcode_fail_max":2}}`, `{"limits":{"share_retention_days":6}}`, `{"limits":{}}`, `nope`,
		// One bad value anywhere saves nothing.
		`{"limits":{"share_live_cap":7,"share_create_per_hour":0}}`,
	} {
		wantStatus(t, put(bad), 400, "bad_limit")
	}
	if got := get()["limits"].(map[string]any)["share_live_cap"]; got != float64(200) {
		t.Fatalf("a refused save changed the stored value: %v", got)
	}
	wantStatus(t, put(`{"limits":{"share_max_lifetime_days":-1,"share_live_cap":2}}`), 200, "")
	if rows := e.auditRows(AuditPolicyChange); len(rows) != 1 || rows[0].TargetType != "share" {
		t.Errorf("limits audit = %+v", rows)
	}
	wantStatus(t, put(`{"limits":{"share_live_cap":2}}`), 200, "") // nothing changed: nothing audited
	if n := len(e.auditRows(AuditPolicyChange)); n != 1 {
		t.Errorf("a no-op limits save wrote %d rows", n)
	}
	// Live: the new cap applies to the next create with no restart.
	rid := e.report("limits-live", "")
	e.create("alice", rid, 5, "")
	e.create("alice", rid, 5, "")
	wantStatus(t, e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":5}`, rid)), 429, "share_limit")
	// Lowering the ceiling reports how many links now exceed it and leaves them alone.
	w := put(`{"limits":{"share_max_lifetime_days":2}}`)
	wantStatus(t, w, 200, "")
	if got := decodeBody(t, w)["exceeding"]; got != float64(2) {
		t.Errorf("exceeding = %v, want 2", got)
	}
	if got := idsOf(t, e.adminList("?state=live")); len(got) != 2 {
		t.Errorf("lowering the ceiling changed the links: %v", got)
	}
}

func TestShareHistoryIsReadByTargetTypeNotByIDAlone(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("typed", ""), 7, "")
	id := fmt.Sprint(made.ID)
	// A group and a token carry audit rows with the very same target id.
	e.s.st.WriteAudit(AuditEntry{Actor: "admin", Action: AuditGroupChange, TargetType: "group", TargetID: id, Detail: "{}"})
	e.s.st.WriteAudit(AuditEntry{Actor: "admin", Action: "token.create", TargetType: "token", TargetID: id, Detail: "{}"})
	w := e.do("admin", "GET", "/api/admin/shares/"+id+"/history", "")
	wantStatus(t, w, 200, "")
	items := decodeBody(t, w)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["action"] != AuditShareCreate {
		t.Errorf("history = %v, want only the link's own row", items)
	}
}

func TestShareRestoreRevokesEveryLinkAndBootRevokesNone(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("restore", "")
	live := e.create("alice", rid, 7, "")
	expired := e.seed("alice", rid, e.in(-time.Hour), "")
	done := e.seed("bob", rid, e.in(time.Hour), "")
	e.s.st.RevokeShare(done.ID, e.now())
	wantStatus(t, e.open(live.Token, "", ""), 200, "")

	// Starting up revokes nothing: the sweep and the tick leave live links alone.
	e.s.shareRetentionTick(e.now())
	e.s.cleanupTick()
	wantStatus(t, e.open(live.Token, "", ""), 200, "")

	if err := e.s.st.withOUMutation(func(x migExec) error { return revokeSharesOnRestore(x) }); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, e.open(live.Token, "", ""), 404, "share_unavailable")
	for _, id := range []int64{live.ID, expired.ID} {
		if e.share(id).RevokedAt == nil {
			t.Errorf("link %d was not revoked by the restore", id)
		}
		if rows := e.audited(AuditShareRevoke, id); len(rows) != 1 {
			t.Errorf("link %d has %d revoke rows", id, len(rows))
		}
	}
	if rows := e.audited(AuditShareRevoke, done.ID); len(rows) != 0 {
		t.Errorf("an already revoked link was audited again: %d", len(rows))
	}
}

func TestShareRetentionRunsByDefaultOnTheCleanupTicker(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	// Every storage-console target is off, as shipped. The default retention is 30 days.
	rid := e.report("retention", "")
	ago := func(days int) *time.Time { return e.in(-time.Duration(days) * 24 * time.Hour) }
	revokedAt := func(id int64, days int) {
		if ok, err := e.s.st.RevokeShare(id, *ago(days)); err != nil || !ok {
			t.Fatalf("revoke: %v %v", ok, err)
		}
	}
	expired29, expired31 := e.seed("alice", rid, ago(29), ""), e.seed("alice", rid, ago(31), "")
	revoked29, revoked31 := e.seed("alice", rid, e.in(time.Hour), ""), e.seed("alice", rid, e.in(time.Hour), "")
	revokedAt(revoked29.ID, 29)
	revokedAt(revoked31.ID, 31)
	live := e.seed("alice", rid, e.in(24*time.Hour*365), "")
	never := e.seed("alice", rid, nil, "")
	gone := func(id int64) bool { _, err := e.s.st.ShareByID(id); return err != nil }

	e.s.cleanupTick()
	for name, m := range map[string]madeShare{"expired 29 days ago": expired29, "revoked 29 days ago": revoked29, "live": live, "never expires": never} {
		if gone(m.ID) {
			t.Errorf("%s was removed before its retention ended", name)
		}
	}
	for name, m := range map[string]madeShare{"expired 31 days ago": expired31, "revoked 31 days ago": revoked31} {
		if !gone(m.ID) {
			t.Errorf("%s survived the cleanup ticker", name)
		}
	}

	// The cadence is daily: a second tick the same day does nothing, even with a shorter retention.
	e.setLimit(setShareRetentionDays, 7)
	e.advance(time.Hour)
	e.s.cleanupTick()
	if gone(expired29.ID) || gone(revoked29.ID) {
		t.Error("a second tick on the same day swept again")
	}
	// A changed N applies on the next day's sweep: 29 and 8 days are past 7, and 5 days (6 by then) is not.
	young, old := e.seed("alice", rid, ago(5), ""), e.seed("alice", rid, ago(8), "")
	e.advance(25 * time.Hour)
	e.s.cleanupTick()
	for name, m := range map[string]madeShare{"expired 29 days ago": expired29, "revoked 29 days ago": revoked29, "expired 8 days ago": old} {
		if !gone(m.ID) {
			t.Errorf("%s survived a retention of 7 days", name)
		}
	}
	if gone(young.ID) {
		t.Error("a link that ended before the changed retention (N-1 days, plus the day waited) was removed")
	}
	if gone(live.ID) || gone(never.ID) {
		t.Error("a link that has not ended was removed")
	}
}

func TestShareShellCarriesPrivacyHeadersOnlyOnThePage(t *testing.T) {
	t.Parallel()
	dist := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><html><head><title>x</title></head><body></body></html>")}}
	// The handler is driven through the same wrapper the server puts around its mux, so the answer is
	// what a browser gets: the middleware's default Referrer-Policy first, the shell's override on top.
	mux := http.NewServeMux()
	mux.Handle("/", spaHandlerFS(dist, func() (string, string) { return "x", "" }, "test"))
	chain := securityHeadersMiddleware(mux)
	get := func(path string) http.Header {
		w := httptest.NewRecorder()
		chain.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Header()
	}
	for _, p := range []string{"/s", "/s/"} {
		hd := get(p)
		if hd.Get("Referrer-Policy") != "no-referrer" || hd.Get("X-Robots-Tag") != "noindex, nofollow" || hd.Get("Cache-Control") != "no-store" {
			t.Errorf("%s headers = %v", p, hd)
		}
	}
	for _, p := range []string{"/", "/reports", "/sx"} {
		hd := get(p)
		if hd.Get("X-Robots-Tag") != "" || hd.Get("Referrer-Policy") != "same-origin" || hd.Get("Cache-Control") == "no-store" {
			t.Errorf("%s carries the share page's headers: %v", p, hd)
		}
	}
}
