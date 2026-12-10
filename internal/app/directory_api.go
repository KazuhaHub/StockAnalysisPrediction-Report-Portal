package app

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// Directory API: the read-only, lazily browsed view of the OU tree and its accounts that the
// recipient picker is drawn from. The older recipientPicker payload ships every OU plus a capped
// account list in one response, so accounts past the cap could not be chosen at all and the tree
// arrived flat. These routes page and search on the server instead.
//
// Principals keep their existing encoding: "g:<id>" for an OU, "u:<username>" for an account.

const (
	directoryDefaultLimit = 100
	directoryMaxLimit     = 200
	directorySearchOUs    = 10
	directorySearchUsers  = 20
	directoryMaxQuery     = 100 // runes
	directoryMaxPrincipal = 500
	directoryMaxBody      = 256 << 10
)

// dirSnapshot is one consistent-enough read of the tree and the accounts, indexed for the handlers.
// Every walk over the tree is guarded against cycles: a broken tree degrades to shorter paths and
// smaller subtrees rather than a failed request or an infinite loop.
type dirSnapshot struct {
	groups    []UserGroup // Default first, then by name (ListUserGroups order)
	byID      map[int64]UserGroup
	children  map[int64][]int64
	defaultID int64
	users     []User
	primary   map[string]int64 // username -> assigned OU (0 = unassigned)
	direct    map[int64]int    // OU -> number of accounts whose primary OU it is
}

func (s *Server) loadDirectory() (*dirSnapshot, error) {
	groups, err := s.st.ListUserGroupsErr()
	if err != nil {
		return nil, err
	}
	users, err := s.st.UsersErr()
	if err != nil {
		return nil, err
	}
	primary, err := s.st.AllPrimaryGroupsErr()
	if err != nil {
		return nil, err
	}
	d := &dirSnapshot{
		groups:   groups,
		byID:     make(map[int64]UserGroup, len(groups)),
		children: make(map[int64][]int64),
		users:    users,
		primary:  primary,
		direct:   map[int64]int{},
	}
	for _, g := range groups {
		d.byID[g.ID] = g
		if g.IsDefault {
			d.defaultID = g.ID
		}
	}
	for _, g := range groups {
		if g.ParentID != 0 {
			d.children[g.ParentID] = append(d.children[g.ParentID], g.ID)
		}
	}
	for _, u := range d.users {
		if u.Active {
			d.direct[d.ouOf(u.Username)]++
		}
	}
	return d, nil
}

// ouOf is the OU an account is listed under: its primary OU, or the Default OU when it has none
// (or when the assignment names an OU that no longer exists).
func (d *dirSnapshot) ouOf(username string) int64 {
	if id := d.primary[username]; id != 0 {
		if _, ok := d.byID[id]; ok {
			return id
		}
	}
	return d.defaultID
}

// chain returns OU names root -> id (inclusive), stopping at a cycle or a missing parent.
func (d *dirSnapshot) chain(id int64) []UserGroup {
	var rev []UserGroup
	seen := map[int64]bool{}
	for id != 0 && !seen[id] && len(rev) < 64 {
		g, ok := d.byID[id]
		if !ok {
			break
		}
		seen[id] = true
		rev = append(rev, g)
		id = g.ParentID
	}
	slices.Reverse(rev)
	return rev
}

// shownChain is chain without a leading Default OU. The Default OU is the root of the tree, so it
// is implicit in every path (the picker's "all organisation" crumb); it appears only when it is
// the OU itself, so an account that sits directly in it can still be told apart.
func (d *dirSnapshot) shownChain(id int64) []UserGroup {
	c := d.chain(id)
	if len(c) > 1 && c[0].ID == d.defaultID {
		c = c[1:]
	}
	return c
}

// ancestorNames is the shown path of an OU's ancestors, excluding the OU itself.
func (d *dirSnapshot) ancestorNames(id int64) []string {
	c := d.shownChain(id)
	return names(c[:max(len(c)-1, 0)])
}

func names(chain []UserGroup) []string {
	out := make([]string, 0, len(chain))
	for _, g := range chain {
		out = append(out, g.Name)
	}
	return out
}

// subtree lists id and every descendant, each once.
func (d *dirSnapshot) subtree(id int64) []int64 {
	seen := map[int64]bool{id: true}
	out := []int64{id}
	for i := 0; i < len(out); i++ {
		for _, c := range d.children[out[i]] {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}

// headcount is the number of distinct ACTIVE accounts in an OU's subtree. An account has exactly one
// primary OU, so summing direct counts over the subtree never double counts. The Default OU
// reaches everyone, matching how a grant to it is read.
func (d *dirSnapshot) headcount(id int64) int {
	if id == d.defaultID {
		n := 0
		for _, u := range d.users {
			if u.Active {
				n++
			}
		}
		return n
	}
	n := 0
	for _, o := range d.subtree(id) {
		n += d.direct[o]
	}
	return n
}

func (d *dirSnapshot) ouJSON(g UserGroup) map[string]any {
	return map[string]any{
		"id": g.ID, "principal": groupPrincipal(g.ID), "name": g.Name, "parentId": g.ParentID,
		"restricted": g.RestrictedEffective, "isDefault": g.IsDefault,
		"directMembers": d.direct[g.ID], "headcount": d.headcount(g.ID),
	}
}

func (d *dirSnapshot) memberJSON(u User) map[string]any {
	ou := d.ouOf(u.Username)
	restricted := u.Restricted
	if g, ok := d.byID[ou]; ok && g.RestrictedEffective {
		restricted = true
	}
	return map[string]any{
		"principal": userPrincipal(u.Username), "username": u.Username, "display": u.Name(),
		"ouId": ou, "ouPath": names(d.shownChain(ou)), "restricted": restricted, "active": u.Active,
	}
}

func sortUsers(users []User) {
	slices.SortFunc(users, func(a, b User) int {
		if c := strings.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name())); c != 0 {
			return c
		}
		return strings.Compare(a.Username, b.Username)
	})
}

// GET /api/directory/ous
func (s *Server) apiDirectoryOUs(w http.ResponseWriter, r *http.Request, user string) {
	d, err := s.loadDirectory()
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "directory unavailable")
		return
	}
	ous := make([]map[string]any, 0, len(d.groups))
	for _, g := range d.groups {
		ous = append(ous, d.ouJSON(g))
	}
	writeJSON(w, map[string]any{"ous": ous})
}

// GET /api/directory/members?ou=<id>&offset=<n>&limit=<n>
func (s *Server) apiDirectoryMembers(w http.ResponseWriter, r *http.Request, user string) {
	d, err := s.loadDirectory()
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "directory unavailable")
		return
	}
	q := r.URL.Query()
	ou, _ := strconv.ParseInt(q.Get("ou"), 10, 64)
	if _, ok := d.byID[ou]; !ok {
		jsonError(w, http.StatusNotFound, "OU not found")
		return
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil || limit <= 0 {
		limit = directoryDefaultLimit
	}
	limit = min(limit, directoryMaxLimit)
	offset = max(offset, 0)

	var in []User
	for _, u := range d.users {
		if d.ouOf(u.Username) == ou {
			in = append(in, u)
		}
	}
	sortUsers(in)
	total := len(in)
	if offset > total {
		offset = total
	}
	in = in[offset:min(offset+limit, total)]
	members := make([]map[string]any, 0, len(in))
	for _, u := range in {
		members = append(members, d.memberJSON(u))
	}
	writeJSON(w, map[string]any{"members": members, "total": total})
}

// GET /api/directory/search?q=<text>&users=0|1
func (s *Server) apiDirectorySearch(w http.ResponseWriter, r *http.Request, user string) {
	d, err := s.loadDirectory()
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "directory unavailable")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if rs := []rune(q); len(rs) > directoryMaxQuery {
		q = strings.TrimSpace(string(rs[:directoryMaxQuery]))
	}
	needle := strings.ToLower(q)
	withUsers := r.URL.Query().Get("users") != "0"
	ous := make([]map[string]any, 0)
	members := make([]map[string]any, 0)
	truncated := false
	if needle != "" {
		for _, g := range d.groups {
			if len(ous) >= directorySearchOUs {
				break
			}
			if strings.Contains(strings.ToLower(g.Name), needle) {
				o := d.ouJSON(g)
				o["path"] = d.ancestorNames(g.ID)
				ous = append(ous, o)
			}
		}
		if withUsers {
			var hits []User
			for _, u := range d.users {
				if strings.Contains(strings.ToLower(u.Username), needle) ||
					strings.Contains(strings.ToLower(u.Name()), needle) ||
					strings.Contains(strings.ToLower(u.Email), needle) {
					hits = append(hits, u)
				}
			}
			sortUsers(hits)
			if len(hits) > directorySearchUsers {
				hits, truncated = hits[:directorySearchUsers], true
			}
			for _, u := range hits {
				members = append(members, d.memberJSON(u))
			}
		}
	}
	writeJSON(w, map[string]any{"ous": ous, "users": members, "usersTruncated": truncated})
}

type directoryPrincipals struct {
	Principals []string `json:"principals"`
}

func readDirectoryPrincipals(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	var body directoryPrincipals
	if err := readJSONLimit(r, &body, directoryMaxBody); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON body")
		return nil, false
	}
	if len(body.Principals) > directoryMaxPrincipal {
		jsonError(w, http.StatusBadRequest, "too many principals")
		return nil, false
	}
	return body.Principals, true
}

// parsePrincipal splits "g:<id>" / "u:<name>". ok is false for anything else.
func parsePrincipal(p string) (kind string, id int64, name string, ok bool) {
	p = strings.TrimSpace(p)
	switch {
	case strings.HasPrefix(p, "g:"):
		n, err := strconv.ParseInt(p[2:], 10, 64)
		if err != nil || n <= 0 {
			return "", 0, "", false
		}
		return "group", n, "", true
	case strings.HasPrefix(p, "u:"):
		name := normalizeUsername(p[2:])
		if name == "" {
			return "", 0, "", false
		}
		return "user", 0, name, true
	}
	return "", 0, "", false
}

// POST /api/directory/resolve
func (s *Server) apiDirectoryResolve(w http.ResponseWriter, r *http.Request, user string) {
	principals, ok := readDirectoryPrincipals(w, r)
	if !ok {
		return
	}
	d, err := s.loadDirectory()
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "directory unavailable")
		return
	}
	byName := make(map[string]User, len(d.users))
	for _, u := range d.users {
		byName[normalizeUsername(u.Username)] = u
	}
	items := make([]map[string]any, 0, len(principals))
	for _, p := range principals {
		kind, id, name, valid := parsePrincipal(p)
		missing := map[string]any{"principal": p, "kind": "user", "name": p, "display": p,
			"path": []string{}, "restricted": false, "missing": true}
		if strings.HasPrefix(strings.TrimSpace(p), "g:") {
			missing["kind"] = "group"
		}
		if !valid {
			items = append(items, missing)
			continue
		}
		if kind == "group" {
			g, found := d.byID[id]
			if !found {
				items = append(items, missing)
				continue
			}
			items = append(items, map[string]any{"principal": p, "kind": "group", "name": g.Name,
				"display": g.Name, "path": d.ancestorNames(id),
				"restricted": g.RestrictedEffective, "missing": false})
			continue
		}
		u, found := byName[name]
		if !found {
			items = append(items, missing)
			continue
		}
		m := d.memberJSON(u)
		items = append(items, map[string]any{"principal": p, "kind": "user", "name": u.Username,
			"display": u.Name(), "path": m["ouPath"], "ouId": m["ouId"], "restricted": m["restricted"], "missing": false})
	}
	writeJSON(w, map[string]any{"items": items})
}

// POST /api/directory/reach
//
// Counts the distinct ACTIVE accounts a set of principals covers. An OU covers its whole subtree,
// the Default OU covers everyone, and an account named both directly and through an OU counts once.
func (s *Server) apiDirectoryReach(w http.ResponseWriter, r *http.Request, user string) {
	principals, ok := readDirectoryPrincipals(w, r)
	if !ok {
		return
	}
	d, err := s.loadDirectory()
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "directory unavailable")
		return
	}
	everyone := false
	covered := map[int64]bool{}
	named := map[string]bool{}
	for _, p := range principals {
		kind, id, name, valid := parsePrincipal(p)
		switch {
		case !valid:
		case kind == "user":
			named[name] = true
		default:
			if _, found := d.byID[id]; !found {
				continue
			}
			if id == d.defaultID {
				everyone = true
				continue
			}
			for _, o := range d.subtree(id) {
				covered[o] = true
			}
		}
	}
	count := 0
	for _, u := range d.users {
		if !u.Active {
			continue
		}
		if everyone || covered[d.ouOf(u.Username)] || named[normalizeUsername(u.Username)] {
			count++
		}
	}
	writeJSON(w, map[string]any{"count": count})
}
