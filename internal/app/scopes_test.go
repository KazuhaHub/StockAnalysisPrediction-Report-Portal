package app

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// The registry (ADR 0054, section 1) and the tables that map older credentials onto it.

func TestScopeGrantIsCanonicalSortedAndWriteIncludesRead(t *testing.T) {
	t.Parallel()
	g, err := parseScopes("tracking:write reports:read reports:write predictions:read")
	if err != nil {
		t.Fatal(err)
	}
	if got := g.String(); got != "predictions:read reports:write tracking:write" {
		t.Fatalf("canonical grant = %q", got)
	}
	for _, scope := range []string{"reports:read", "reports:write", "tracking:read", "tracking:write", "predictions:read"} {
		if !g.Has(scope) {
			t.Errorf("a grant of %q must cover %s (write includes read)", g, scope)
		}
	}
	if g.Has("runs:read") || g.Has("schedules:write") {
		t.Fatalf("grant %q covers a resource it does not hold", g)
	}
	read, _ := parseScopes("reports:read")
	if read.Has("reports:write") {
		t.Fatal("read must not cover write")
	}
}

func TestScopeParsingRefusesWhatTheRegistryDoesNotDefine(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"reports", "reports:", "reports:admin", "nothing:read", "predictions:write", "notifications:read", "query", "mcp:read"} {
		if _, err := parseScopes(bad); err == nil {
			t.Errorf("%q parsed, want an error: an unknown name must never become a quietly smaller grant", bad)
		}
	}
	if g, err := parseScopes(""); err != nil || len(g) != 0 {
		t.Errorf("an empty grant parses to nothing, got %v %v", g, err)
	}
}

// The three machine values map exactly as the ADR's table says.
func TestLegacyMachineScopesMapAsTheADRTables(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"query":  "predictions:read reports:read tracking:read",
		"ingest": "reports:write tracking:write",
		"all":    "predictions:read reports:write tracking:write",
	}
	for legacy, canonical := range want {
		g, ok := legacyMachineGrant(legacy)
		if !ok || g.String() != canonical {
			t.Errorf("legacy %q = %q (ok %v), want %q", legacy, g.String(), ok, canonical)
		}
	}
	// `all` covered every machine operation, so mapping it to every machine-grantable scope changes nothing.
	all, _ := legacyMachineGrant("all")
	if !all.covers(grantableTo(credMachine)) || !grantableTo(credMachine).covers(all) {
		t.Fatalf("all = %q, but a machine token may hold %q", all, grantableTo(credMachine))
	}
}

// The alias table keeps every published app's manifest working.
func TestAppAliasesMapAsTheADRTable(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"query":            "predictions:read reports:read tracking:read",
		"ingest":           "reports:write tracking:write",
		"notify":           "notifications:write",
		"extension.read":   "extensions:read",
		"extension.manage": "extensions:write",
	}
	for name, canonical := range want {
		g, ok := aliasGrant(name)
		if !ok || g.String() != canonical {
			t.Errorf("alias %q = %q (ok %v), want %q", name, g.String(), ok, canonical)
		}
		if !appTokenScope(name) {
			t.Errorf("an app may declare %q", name)
		}
	}
	if appTokenScope("all") || appTokenScope("runs:write") || appTokenScope("schedules:read") {
		t.Fatal("an app is never given a catch-all, and runs and schedules are for accounts")
	}
	mixed := grantOfNames([]string{"query", "reports:write", "bogus"})
	if mixed.String() != "predictions:read reports:write tracking:read" {
		t.Fatalf("a manifest that mixes the old names and the new = %q", mixed)
	}
}

func TestWhichKindsMayHoldWhichScopes(t *testing.T) {
	t.Parallel()
	machine := grantableTo(credMachine)
	for _, scope := range []string{"runs:read", "runs:write", "schedules:read", "schedules:write", "notifications:write", "extensions:read", "extensions:write"} {
		if machine.Has(scope) {
			t.Errorf("a machine token must not hold %s", scope)
		}
	}
	for _, scope := range []string{"reports:write", "tracking:write", "predictions:read"} {
		if !machine.Has(scope) {
			t.Errorf("a machine token may hold %s", scope)
		}
	}
	account := grantableTo(credAccount)
	for _, scope := range []string{"reports:read", "predictions:read", "runs:write", "schedules:write"} {
		if !account.Has(scope) {
			t.Errorf("an account token may hold %s", scope)
		}
	}
	for _, scope := range []string{"reports:write", "tracking:write", "notifications:write", "extensions:read"} {
		if account.Has(scope) {
			t.Errorf("an account token must not hold %s", scope)
		}
	}
	app := grantableTo(credApp)
	if !app.Has("notifications:write") || !app.Has("extensions:write") || app.Has("runs:read") {
		t.Fatalf("an app holds %q", app)
	}
}

// A unit whose level is read keeps only the read levels, whatever the grant says (ADR test 6).
func TestAccountGrantInAUnitAtReadLevelKeepsOnlyReads(t *testing.T) {
	t.Parallel()
	full := accountGrant("", mcpLevelAccount)
	if !full.Has("runs:write") || !full.Has("schedules:write") {
		t.Fatalf("an account-level credential with no stored grant holds %q", full)
	}
	// Today's behaviour for a credential that names no grant: at the read level, the library's reads only.
	if def := accountGrant("", mcpLevelRead); def.String() != "predictions:read reports:read tracking:read" {
		t.Fatalf("a read-level credential with no stored grant holds %q", def)
	}
	if max := accountMaxGrant(mcpLevelRead); !max.Has("runs:read") || max.Has("runs:write") {
		t.Fatalf("a read-level unit lets a credential choose %q", max)
	}
	read := accountGrant("reports:read runs:write schedules:write", mcpLevelRead)
	if read.hasWrite() || read.Has("runs:write") || !read.Has("runs:read") || !read.Has("reports:read") {
		t.Fatalf("at the read level the grant is %q", read)
	}
	if g := accountGrant("reports:read", mcpLevelAccount); g.Has("runs:read") {
		t.Fatalf("a credential granted reports:read only holds %q", g)
	}
	if g := accountGrant("reports:write", mcpLevelAccount); g.Has("reports:write") {
		t.Fatalf("an account token cannot hold reports:write even when its row says so: %q", g)
	}
	if g := accountGrant("garbage", mcpLevelAccount); len(g) != 0 {
		t.Fatalf("an unreadable stored grant holds nothing, got %q", g)
	}
}

// Test 1 of the ADR: a route or a tool that declares no registered scope fails the build test.
func TestEveryV1RouteAndMCPToolDeclaresARegisteredScope(t *testing.T) {
	t.Parallel()
	s := routeTableServer(t)
	s.wireRoutes(http.NewServeMux())
	if bad := v1RoutesWithoutScope(s.routeTable); len(bad) > 0 {
		t.Fatalf("these /api/v1 routes declare no registered scope: %v", bad)
	}
	var v1 int
	for _, row := range s.routeTable {
		if strings.Contains(row.pattern, " /api/v1/") {
			v1++
		}
	}
	if v1 < 25 {
		t.Fatalf("only %d /api/v1 routes found: the check is not looking at the machine API", v1)
	}
	for _, tool := range s.mcpTools() {
		if !registeredScope(tool.scope) {
			t.Errorf("tool %s declares scope %q, which the registry does not define", tool.name, tool.scope)
		}
	}
	if len(s.mcpTools()) != 17 {
		t.Fatalf("the catalogue has %d tools, want 17: add the new tool's scope to this check, not around it", len(s.mcpTools()))
	}
	// The checker itself must notice an undeclared route and an unregistered one.
	rows := []routeRow{
		{pattern: "GET /api/v1/ok", class: authBearer, scope: scopeReportsRead},
		{pattern: "GET /api/v1/none", class: authBearer},
		{pattern: "GET /api/v1/typo", class: authBearer, scope: "reports:reed"},
		{pattern: "GET /api/other", class: authSession},
	}
	if bad := v1RoutesWithoutScope(rows); !slices.Equal(bad, []string{"GET /api/v1/none", "GET /api/v1/typo"}) {
		t.Fatalf("the checker answered %v", bad)
	}
}

// v1RoutesWithoutScope lists the machine API routes whose declared scope is empty or not in the registry.
func v1RoutesWithoutScope(rows []routeRow) []string {
	var bad []string
	for _, row := range rows {
		if strings.Contains(row.pattern, " /api/v1/") && !registeredScope(row.scope) {
			bad = append(bad, row.pattern)
		}
	}
	return bad
}
