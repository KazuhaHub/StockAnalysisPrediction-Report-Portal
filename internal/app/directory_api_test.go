package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// dirFixture mirrors the real tree, where the Default OU is the root and every ordinary OU hangs
// below it, plus one legacy parentless OU:
//
//	Default              (plain, ua, editor: unassigned)
//	  Alpha              (a1)
//	    Beta             (b1, b2)
//	      Gamma          (c1 inactive, c2)
//	  Ext (restricted)   (e1)
//	Orphan               (legacy root: parentless, not the Default OU)
type dirEnv struct {
	s                                    *Server
	def, alpha, beta, gamma, ext, orphan int64
	mux                                  *http.ServeMux
}

func dirFixture(t *testing.T) *dirEnv {
	t.Helper()
	s := editorFixture(t)
	st := s.st
	e := &dirEnv{s: s, def: st.DefaultGroupID()}
	mk := func(name string, parent int64) int64 {
		id, err := st.CreateUserGroup(name, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		if parent != 0 {
			if err := st.SetGroupParent(id, parent); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	e.alpha = mk("Alpha", e.def)
	e.beta = mk("Beta", e.alpha)
	e.gamma = mk("Gamma", e.beta)
	e.ext = mk("Ext", e.def)
	e.orphan = mk("Orphan", 0)
	if err := st.SetGroupRestricted(e.ext, true); err != nil {
		t.Fatal(err)
	}
	add := func(name, display string, ou int64) {
		if err := st.UpsertUser(User{Username: name, PasswordHash: "h"}); err != nil {
			t.Fatal(err)
		}
		if display != "" {
			st.SetUserProfile(name, display, "")
		}
		if ou != 0 {
			if err := st.SetPrimaryGroup(name, ou); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("plain", "", 0)
	add("ua", "Una Zed", 0)
	add("a1", "Alice", e.alpha)
	add("b1", "Bob", e.beta)
	add("b2", "Bea", e.beta)
	add("c1", "Cara", e.gamma)
	add("c2", "Cleo", e.gamma)
	add("e1", "Eve", e.ext)
	if err := st.SetUserActive("c1", false); err != nil {
		t.Fatal(err)
	}
	e.mux = http.NewServeMux()
	s.wireRoutes(e.mux)
	return e
}

func (e *dirEnv) call(t *testing.T, as, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := sessionForPath(t, e.s, as, "", path)
	req.Method = method
	if body != "" {
		req.Body = httptest.NewRequest(method, path, strings.NewReader(body)).Body
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func (e *dirEnv) get(t *testing.T, path string) map[string]any {
	t.Helper()
	rec := e.call(t, "editor", "GET", path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (e *dirEnv) post(t *testing.T, path, body string) map[string]any {
	t.Helper()
	rec := e.call(t, "editor", "POST", path, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s: %d %s", path, rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func objs(v any) []map[string]any {
	var out []map[string]any
	for _, x := range v.([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func TestDirectoryPermGate(t *testing.T) {
	t.Parallel()
	e := dirFixture(t)
	for _, p := range []string{"/api/directory/ous", "/api/directory/members?ou=1", "/api/directory/search?q=a"} {
		if rec := e.call(t, "plain", "GET", p, ""); rec.Code != http.StatusForbidden {
			t.Errorf("plain user GET %s = %d, want 403", p, rec.Code)
		}
		if rec := e.call(t, "editor", "GET", p, ""); rec.Code != http.StatusOK && rec.Code != http.StatusNotFound {
			t.Errorf("editor GET %s = %d", p, rec.Code)
		}
	}
	for _, p := range []string{"/api/directory/resolve", "/api/directory/reach"} {
		if rec := e.call(t, "plain", "POST", p, `{"principals":[]}`); rec.Code != http.StatusForbidden {
			t.Errorf("plain user POST %s = %d, want 403", p, rec.Code)
		}
		if rec := e.call(t, "editor", "POST", p, `{"principals":[]}`); rec.Code != http.StatusOK {
			t.Errorf("editor POST %s = %d", p, rec.Code)
		}
	}
}

func TestDirectoryOUsTreeFields(t *testing.T) {
	t.Parallel()
	e := dirFixture(t)
	by := map[string]map[string]any{}
	for _, o := range objs(e.get(t, "/api/directory/ous")["ous"]) {
		by[o["name"].(string)] = o
	}
	type want struct {
		parent        int64
		direct, count float64
		restricted    bool
		def           bool
	}
	// Users: editor, plain, ua unassigned (3) + a1 + b1,b2 + c1 (inactive), c2 + e1 = 9 accounts, 8 active.
	for name, w := range map[string]struct {
		w  want
		id int64
	}{
		"Alpha":  {want{e.def, 1, 4, false, false}, e.alpha},
		"Beta":   {want{e.alpha, 2, 3, false, false}, e.beta},
		"Gamma":  {want{e.beta, 1, 1, false, false}, e.gamma},
		"Ext":    {want{e.def, 1, 1, true, false}, e.ext},
		"Orphan": {want{0, 0, 0, false, false}, e.orphan},
	} {
		o := by[name]
		if o == nil {
			t.Fatalf("OU %s missing", name)
		}
		if int64(o["id"].(float64)) != w.id || o["principal"] != fmt.Sprintf("g:%d", w.id) ||
			int64(o["parentId"].(float64)) != w.w.parent || o["directMembers"] != w.w.direct ||
			o["headcount"] != w.w.count || o["restricted"] != w.w.restricted || o["isDefault"] != w.w.def {
			t.Errorf("%s = %v", name, o)
		}
	}
	var def map[string]any
	for _, o := range by {
		if o["isDefault"] == true {
			def = o
		}
	}
	if def == nil || def["directMembers"] != float64(3) || def["headcount"] != float64(8) {
		t.Errorf("default OU = %v", def)
	}
}

func TestDirectoryOUsSurvivesCycle(t *testing.T) {
	t.Parallel()
	e := dirFixture(t)
	if err := e.s.st.SetGroupParent(e.alpha, e.gamma); err != nil {
		t.Fatal(err)
	}
	rec := e.call(t, "editor", "GET", "/api/directory/ous", "")
	if rec.Code != http.StatusOK || len(objs(e.get(t, "/api/directory/ous")["ous"])) < 5 {
		t.Fatalf("cycle: %d %s", rec.Code, rec.Body.String())
	}
	e.get(t, fmt.Sprintf("/api/directory/members?ou=%d", e.gamma))
	e.post(t, "/api/directory/reach", fmt.Sprintf(`{"principals":["g:%d"]}`, e.alpha))
}

func TestDirectoryMembersDefaultAndPaging(t *testing.T) {
	t.Parallel()
	e := dirFixture(t)
	out := e.get(t, fmt.Sprintf("/api/directory/members?ou=%d", e.def))
	if out["total"] != float64(3) {
		t.Fatalf("default total = %v", out["total"])
	}
	ms := objs(out["members"])
	// Ordered by display name: editor, plain (display falls back to username), Una Zed.
	got := []string{}
	for _, m := range ms {
		got = append(got, m["username"].(string))
		if int64(m["ouId"].(float64)) != e.def {
			t.Errorf("unassigned account must report the default OU: %v", m)
		}
	}
	if strings.Join(got, ",") != "editor,plain,ua" {
		t.Errorf("order = %v", got)
	}
	g := objs(e.get(t, fmt.Sprintf("/api/directory/members?ou=%d", e.gamma))["members"])
	if len(g) != 2 || g[0]["username"] != "c1" || g[0]["active"] != false || g[1]["active"] != true {
		t.Errorf("gamma members = %v", g)
	}
	if p := g[0]["ouPath"].([]any); len(p) != 3 || p[0] != "Alpha" || p[2] != "Gamma" {
		t.Errorf("ouPath must omit the implicit Default root: %v", p)
	}
	for _, m := range ms {
		if p := m["ouPath"].([]any); len(p) != 1 || p[0] != "Default" {
			t.Errorf("an account in the Default OU keeps its own name as the path: %v", p)
		}
	}
	if g[0]["principal"] != "u:c1" || g[0]["display"] != "Cara" {
		t.Errorf("member = %v", g[0])
	}
	ext := objs(e.get(t, fmt.Sprintf("/api/directory/members?ou=%d", e.ext))["members"])
	if ext[0]["restricted"] != true {
		t.Errorf("restricted OU member = %v", ext[0])
	}
	if rec := e.call(t, "editor", "GET", "/api/directory/members?ou=99999", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown OU = %d", rec.Code)
	}
	one := e.get(t, fmt.Sprintf("/api/directory/members?ou=%d&limit=1&offset=1", e.beta))
	if m := objs(one["members"]); len(m) != 1 || m[0]["username"] != "b1" || one["total"] != float64(2) {
		t.Errorf("paged = %v", one)
	}
}

func TestDirectoryMembersLimitCap(t *testing.T) {
	t.Parallel()
	e := dirFixture(t)
	var names []string
	for i := 0; i < 250; i++ {
		n := fmt.Sprintf("bulk%03d", i)
		if err := e.s.st.UpsertUser(User{Username: n, PasswordHash: "h"}); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if _, err := e.s.st.SetPrimaryGroups(names, e.alpha); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/api/directory/members?ou=%d", e.alpha)
	out := e.get(t, base+"&limit=1000")
	if len(objs(out["members"])) != 200 || out["total"] != float64(251) {
		t.Errorf("cap: %d members, total %v", len(objs(out["members"])), out["total"])
	}
	if len(objs(e.get(t, base)["members"])) != 100 {
		t.Error("default limit must be 100")
	}
	if n := len(objs(e.get(t, base+"&limit=200&offset=200")["members"])); n != 51 {
		t.Errorf("tail page = %d", n)
	}
}

func TestDirectorySearch(t *testing.T) {
	t.Parallel()
	e := dirFixture(t)
	out := e.get(t, "/api/directory/search?q=%20BET%20")
	ous := objs(out["ous"])
	if len(ous) != 1 || ous[0]["name"] != "Beta" {
		t.Fatalf("ous = %v", ous)
	}
	if p := ous[0]["path"].([]any); len(p) != 1 || p[0] != "Alpha" {
		t.Errorf("path = %v", p)
	}
	if p := objs(e.get(t, "/api/directory/search?q=alpha")["ous"])[0]["path"].([]any); len(p) != 0 {
		t.Errorf("an OU directly under Default has an empty path: %v", p)
	}
	if o := objs(e.get(t, "/api/directory/search?q=default")["ous"]); len(o) != 1 || len(o[0]["path"].([]any)) != 0 {
		t.Errorf("default OU search = %v", o)
	}
	if o := objs(e.get(t, "/api/directory/search?q=orphan")["ous"]); len(o) != 1 || len(o[0]["path"].([]any)) != 0 {
		t.Errorf("legacy root search = %v", o)
	}
	// "bo" hits username b1? no: display "Bob" only.
	if us := objs(e.get(t, "/api/directory/search?q=bo")["users"]); len(us) != 1 || us[0]["username"] != "b1" {
		t.Errorf("display match = %v", us)
	}
	if us := objs(e.get(t, "/api/directory/search?q=E1")["users"]); len(us) != 1 || us[0]["username"] != "e1" {
		t.Errorf("username match = %v", us)
	}
	// The placeholder promises email: match it case-insensitively, but never return it.
	e.s.st.SetUserProfile("e1", "Eve", "Eve.Mail@Example.com")
	out = e.get(t, "/api/directory/search?q=mail@EXAMPLE")
	if us := objs(out["users"]); len(us) != 1 || us[0]["username"] != "e1" {
		t.Errorf("email match = %v", us)
	} else if _, leaked := us[0]["email"]; leaked || strings.Contains(fmt.Sprint(us[0]), "example.com") {
		t.Errorf("email leaked: %v", us[0])
	}
	if out := e.get(t, "/api/directory/search?q=alpha&users=0"); len(objs(out["users"])) != 0 || len(objs(out["ous"])) != 1 {
		t.Errorf("users=0 = %v", out)
	}
	for _, q := range []string{"", "%20%20"} {
		out := e.get(t, "/api/directory/search?q="+q)
		if len(objs(out["ous"])) != 0 || len(objs(out["users"])) != 0 || out["usersTruncated"] != false {
			t.Errorf("empty q %q = %v", q, out)
		}
	}
	for i := 0; i < 25; i++ {
		e.s.st.UpsertUser(User{Username: fmt.Sprintf("zz%02d", i), PasswordHash: "h"})
		e.s.st.CreateUserGroup(fmt.Sprintf("zzou%02d", i), "", 0)
	}
	out = e.get(t, "/api/directory/search?q=ZZ")
	if len(objs(out["users"])) != 20 || out["usersTruncated"] != true || len(objs(out["ous"])) != 10 {
		t.Errorf("limits: %d users, %d ous, truncated=%v", len(objs(out["users"])), len(objs(out["ous"])), out["usersTruncated"])
	}
	// An over-long query is capped, not rejected.
	if rec := e.call(t, "editor", "GET", "/api/directory/search?q="+strings.Repeat("x", 5000), ""); rec.Code != http.StatusOK {
		t.Errorf("long q = %d", rec.Code)
	}
}

func TestDirectoryResolve(t *testing.T) {
	t.Parallel()
	e := dirFixture(t)
	body := fmt.Sprintf(`{"principals":["u:a1","g:%d","g:99999","u:ghost","junk","u:B1"]}`, e.gamma)
	items := objs(e.post(t, "/api/directory/resolve", body)["items"])
	if len(items) != 6 {
		t.Fatalf("items = %v", items)
	}
	if items[0]["kind"] != "user" || items[0]["display"] != "Alice" || items[0]["missing"] != false ||
		items[0]["path"].([]any)[0] != "Alpha" || items[0]["ouId"] == nil {
		t.Errorf("user item = %v", items[0])
	}
	if items[1]["kind"] != "group" || items[1]["path"].([]any)[0] != "Alpha" || items[1]["name"] != "Gamma" || len(items[1]["path"].([]any)) != 2 {
		t.Errorf("group item = %v", items[1])
	}
	legacy := objs(e.post(t, "/api/directory/resolve", fmt.Sprintf(`{"principals":["g:%d","g:%d"]}`, e.orphan, e.def))["items"])
	if len(legacy[0]["path"].([]any)) != 0 || len(legacy[1]["path"].([]any)) != 0 {
		t.Errorf("legacy root / default paths = %v", legacy)
	}
	if items[5]["missing"] != false || items[5]["name"] != "b1" {
		t.Errorf("mixed-case principal = %v", items[5])
	}
	for _, i := range []int{2, 3, 4} {
		if items[i]["missing"] != true || items[i]["name"] != []string{"g:99999", "u:ghost", "junk"}[i-2] {
			t.Errorf("missing item %d = %v", i, items[i])
		}
	}
	if items[2]["kind"] != "group" || items[3]["kind"] != "user" {
		t.Errorf("missing kinds = %v %v", items[2], items[3])
	}
	too := make([]string, 501)
	for i := range too {
		too[i] = `"u:x"`
	}
	if rec := e.call(t, "editor", "POST", "/api/directory/resolve", `{"principals":[`+strings.Join(too, ",")+`]}`); rec.Code != http.StatusBadRequest {
		t.Errorf("over cap = %d", rec.Code)
	}
}

func TestDirectoryReach(t *testing.T) {
	t.Parallel()
	e := dirFixture(t)
	reach := func(ps ...string) float64 {
		b, _ := json.Marshal(map[string]any{"principals": ps})
		return e.post(t, "/api/directory/reach", string(b))["count"].(float64)
	}
	g := func(id int64) string { return fmt.Sprintf("g:%d", id) }
	if n := reach(); n != 0 {
		t.Errorf("empty = %v", n)
	}
	// Beta subtree: b1, b2, c2 (c1 is inactive).
	if n := reach(g(e.beta)); n != 3 {
		t.Errorf("beta = %v", n)
	}
	// Overlap: b1 is named directly and through Beta; a1 adds one.
	if n := reach(g(e.beta), "u:b1", "u:a1", "u:B1"); n != 4 {
		t.Errorf("union = %v", n)
	}
	if n := reach("u:c1"); n != 0 {
		t.Errorf("inactive = %v", n)
	}
	// Everyone active: editor, plain, ua, a1, b1, b2, c2, e1 = 8.
	if n := reach(g(e.def)); n != 8 {
		t.Errorf("default = %v", n)
	}
	if n := reach("garbage", "g:", "g:99999", "u:", "u:ghost"); n != 0 {
		t.Errorf("malformed = %v", n)
	}
}

// A failed read is a 500, never an empty directory: reach must not report 0 and nobody may look
// unassigned because the database errored.
func TestDirectoryDBErrorIs500(t *testing.T) {
	t.Parallel()
	e := dirFixture(t)
	if _, err := e.s.st.UsersErr(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.st.AllPrimaryGroupsErr(); err != nil {
		t.Fatal(err)
	}
	e.s.st.db.Close()
	if _, err := e.s.st.UsersErr(); err == nil {
		t.Error("UsersErr must report a failed read")
	}
	if _, err := e.s.st.AllPrimaryGroupsErr(); err == nil {
		t.Error("AllPrimaryGroupsErr must report a failed read")
	}
	if _, err := e.s.loadDirectory(); err == nil {
		t.Error("loadDirectory must fail on a failed read")
	}
}
