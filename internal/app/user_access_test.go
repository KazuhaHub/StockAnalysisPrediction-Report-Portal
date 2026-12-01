package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// The effective-access preview answers, for one account (saved or still a draft in the edit dialog),
// what it may read, run, export and open. It is read-only and must agree with the gates that decide
// the same questions at request time, so each case below states the runtime rule it mirrors.

func previewAccess(t *testing.T, s *Server, body string) (int, userAccessView) {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/admin/users/access-preview", strings.NewReader(body))
	s.apiUserAccessPreview(w, r, "admin")
	var out userAccessView
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, out
}

func accessVersionNames(vs []accessVersion) []string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		out = append(out, v.Name)
	}
	return out
}

// The request that prompted this: an account that reads every report and runs nothing. A plain
// user in an unrestricted OU gets a nil viewer scope (viewerScopeSnapshot), so every version is
// readable and no run is possible without run_batch.
func TestAccessPreviewInternalReaderReadsEverythingAndRunsNothing(t *testing.T) {
	t.Parallel()
	s, _, _, _ := grantFixture(t)
	s.st.UpsertUser(User{Username: "reader", PasswordHash: "h", Role: "user"})

	code, got := previewAccess(t, s, `{"username":"reader"}`)
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if got.Read.Scope != "all" || got.Read.Reason != "unrestricted" {
		t.Fatalf("read = %+v, want all/unrestricted", got.Read)
	}
	names := accessVersionNames(got.Read.Versions)
	for _, want := range []string{s.st.DefaultVersion(), "对外版", "客户版"} {
		if !slices.Contains(names, want) {
			t.Errorf("readable versions %v miss %q", names, want)
		}
	}
	if got.Run.Allowed || got.Manage || got.EditReport {
		t.Fatalf("a plain user may not run, manage or edit: %+v", got)
	}
	if s.viewerScope("reader") != nil {
		t.Fatal("runtime disagrees: the reader is scoped")
	}
}

// A restricted OU reads only what the nearest granted OU was given, and the preview names both the
// OU that restricts and the OU the grant comes from.
func TestAccessPreviewRestrictedOUNamesBothSources(t *testing.T) {
	t.Parallel()
	s, _, parent, child := grantFixture(t)
	s.st.UpsertUser(User{Username: "client", PasswordHash: "h", Role: "operator"})
	s.st.SetPrimaryGroup("client", child)
	s.st.SetVersionGrants("对外版", []string{groupPrincipal(parent)})
	target, err := s.st.CreateTarget("dify", "Daily brief", "{}")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.st.SetGroupTargets(parent, []GroupTarget{{TargetID: target}}); err != nil {
		t.Fatal(err)
	}

	_, got := previewAccess(t, s, `{"username":"client"}`)
	if got.Read.Scope != "granted" || got.Read.Reason != "ou" || got.Read.RestrictedBy.ID != parent {
		t.Fatalf("read = %+v, want granted, restricted by the parent OU", got.Read)
	}
	if names := accessVersionNames(got.Read.Versions); !slices.Equal(names, []string{"对外版"}) {
		t.Fatalf("versions %v, want [对外版]", names)
	}
	if got.Read.GrantSource != "ou" || got.Read.GrantOU.ID != parent || got.Read.GrantOU.Name != "clients" {
		t.Fatalf("grant source = %+v", got.Read)
	}
	if got.Read.Versions[0].Visibility != "owner" {
		t.Fatalf("visibility = %q", got.Read.Versions[0].Visibility)
	}
	if !got.Run.Allowed || got.Run.Targets == nil || len(*got.Run.Targets) != 1 || (*got.Run.Targets)[0].Name != "Daily brief" {
		t.Fatalf("run = %+v, want the one allow-listed target", got.Run)
	}
	if !s.targetGranted("client", target) {
		t.Fatal("runtime disagrees on the allow-listed target")
	}
}

// The edit dialog previews a draft: a different OU or role than the one saved, and nothing written.
func TestAccessPreviewAppliesDraftWithoutSaving(t *testing.T) {
	t.Parallel()
	s, _, parent, child := grantFixture(t)
	s.st.UpsertUser(User{Username: "reader", PasswordHash: "h", Role: "user"})
	s.st.SetVersionGrants("客户版", []string{groupPrincipal(parent)})

	_, got := previewAccess(t, s, `{"username":"reader","role":"user","primary_group":`+itoa64(child)+`}`)
	if got.Read.Scope != "granted" || !slices.Equal(accessVersionNames(got.Read.Versions), []string{"客户版"}) {
		t.Fatalf("draft OU not applied: %+v", got.Read)
	}
	if got.OU.ID != child {
		t.Fatalf("ou = %+v, want the draft OU", got.OU)
	}
	if g := scalar[int64](t, s.st, `SELECT COALESCE(group_id,0) FROM users WHERE username='reader'`); g != 0 {
		t.Fatalf("preview moved the account to OU %d", g)
	}

	_, admin := previewAccess(t, s, `{"username":"reader","role":"admin","primary_group":`+itoa64(child)+`}`)
	if admin.Read.Scope != "all" || admin.Read.Reason != "admin" || !admin.Manage || !admin.Run.Allowed || admin.Run.Targets != nil {
		t.Fatalf("admin draft = %+v, want everything", admin)
	}
}

// A new account has no username yet; it is previewed from its role and OU alone.
func TestAccessPreviewNewAccount(t *testing.T) {
	t.Parallel()
	s, root, _, _ := grantFixture(t)
	code, got := previewAccess(t, s, `{"role":"user","primary_group":0}`)
	if code != http.StatusOK || got.Read.Scope != "all" || got.OU.ID != root || !got.OU.Inherited {
		t.Fatalf("new account: %d %+v", code, got)
	}
}

// A self-registered account is restricted on the account row, not by its OU (ADR 0024). The preview
// must say so, or an admin looking at an unrestricted OU cannot explain why the account is scoped.
func TestAccessPreviewAccountLevelRestriction(t *testing.T) {
	t.Parallel()
	s, _, _, _ := grantFixture(t)
	s.st.UpsertUser(User{Username: "signup", PasswordHash: "h", Role: "user"})
	if err := s.st.SetUserRestricted("signup", true); err != nil {
		t.Fatal(err)
	}
	s.st.SetVersionGrants("对外版", []string{userPrincipal("signup")})

	_, got := previewAccess(t, s, `{"username":"signup"}`)
	if got.Read.Scope != "granted" || got.Read.Reason != "account" || got.Read.GrantSource != "account" {
		t.Fatalf("read = %+v, want an account-level restriction and grant", got.Read)
	}
}

// A restricted account nobody granted anything reads nothing: the preview reports the empty list
// rather than falling back to anything.
func TestAccessPreviewRestrictedWithoutGrantsReadsNothing(t *testing.T) {
	t.Parallel()
	s, _, _, child := grantFixture(t)
	s.st.UpsertUser(User{Username: "lonely", PasswordHash: "h", Role: "user"})
	s.st.SetPrimaryGroup("lonely", child)
	_, got := previewAccess(t, s, `{"username":"lonely"}`)
	if got.Read.Scope != "granted" || len(got.Read.Versions) != 0 || got.Read.GrantSource != "none" {
		t.Fatalf("read = %+v, want nothing granted", got.Read)
	}
}

func TestAccessPreviewRefusesUnknownOUAndAccount(t *testing.T) {
	t.Parallel()
	s, _, _, _ := grantFixture(t)
	if code, _ := previewAccess(t, s, `{"role":"user","primary_group":99999}`); code != http.StatusBadRequest {
		t.Fatalf("unknown OU: %d, want 400", code)
	}
	if code, _ := previewAccess(t, s, `{"username":"ghost"}`); code != http.StatusNotFound {
		t.Fatalf("unknown account: %d, want 404", code)
	}
}

// The version page and the OU page read each OU's effective grant from the same resolver the read
// path uses: nearest OU with any grant wins.
func TestVersionListingCarriesEachOUsEffectiveGrant(t *testing.T) {
	t.Parallel()
	s, root, parent, child := grantFixture(t)
	s.st.SetVersionGrants("对外版", []string{groupPrincipal(parent)})

	w := httptest.NewRecorder()
	s.apiAdminVersions(w, httptest.NewRequest("GET", "/api/admin/versions", nil), "admin")
	var out struct {
		Groups []struct {
			Principal string `json:"principal"`
			ParentID  int64  `json:"parent_id"`
		} `json:"groups"`
		OUEffective map[string]struct {
			Versions []string `json:"versions"`
			SourceOU int64    `json:"source_ou"`
		} `json:"ou_effective"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if e := out.OUEffective[itoa64(child)]; !slices.Equal(e.Versions, []string{"对外版"}) || e.SourceOU != parent {
		t.Fatalf("child effective = %+v, want 对外版 from the parent", e)
	}
	if e := out.OUEffective[itoa64(root)]; len(e.Versions) != 0 || e.SourceOU != 0 {
		t.Fatalf("root effective = %+v, want nothing", e)
	}
	for _, g := range out.Groups {
		if g.Principal == groupPrincipal(child) && g.ParentID != parent {
			t.Fatalf("child parent_id = %d, want %d", g.ParentID, parent)
		}
	}
}

// A deactivated account cannot sign in, so the preview must not claim it can run or export.
func TestAccessPreviewDeactivatedAccountDoesNothing(t *testing.T) {
	t.Parallel()
	s, _, _, _ := grantFixture(t)
	s.st.UpsertUser(User{Username: "gone", PasswordHash: "h", Role: "admin"})
	if _, err := s.st.exec(`UPDATE users SET active=0 WHERE username='gone'`); err != nil {
		t.Fatal(err)
	}
	_, got := previewAccess(t, s, `{"username":"gone"}`)
	if got.Active || got.Run.Allowed || got.Export.Allowed {
		t.Fatalf("deactivated account: %+v", got)
	}
}
