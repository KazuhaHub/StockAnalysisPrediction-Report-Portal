package app

import (
	"fmt"
	"slices"
	"strings"
)

// The one permission vocabulary of the machine API and of MCP (ADR 0054).
//
// A scope is `resource:level`. Each resource has up to two levels, read and write, and write includes
// read. A grant is a set of scopes, written space-separated as an OAuth scope parameter is. This file is
// the registry: which resources exist, which level of each a credential kind may hold, and how the names
// older credentials used map onto the new ones. Every /api/v1 route and every MCP tool names the scope it
// needs from this table, and a test fails when one does not.

// scopeLevel orders what a grant holds on one resource.
type scopeLevel int

const (
	levelNone scopeLevel = iota
	levelRead
	levelWrite
)

func (l scopeLevel) String() string {
	switch l {
	case levelRead:
		return "read"
	case levelWrite:
		return "write"
	}
	return ""
}

func parseScopeLevel(s string) scopeLevel {
	switch s {
	case "read":
		return levelRead
	case "write":
		return levelWrite
	}
	return levelNone
}

// credKind is a kind of credential. The kind decides which scopes it may hold at all; what it may do with
// them is the intersection computed in principal.
type credKind string

const (
	// credSession is the browser's signed cookie. It holds no grant of its own: it is the account's full
	// non-administrative permissions, and on /api/v1 that is the read scopes, as it always was.
	credSession credKind = "session"
	// credMachine is an api_tokens row: the organization's, with a grant an administrator chose.
	credMachine credKind = "machine"
	// credAccount is an account_tokens row, personal or OAuth: an account's own, with the grant it chose.
	credAccount credKind = "account"
	// credApp is the in-memory token minted for an iframe app: the account that opened it, with the
	// manifest's scopes.
	credApp credKind = "app"
)

// The scope names. Every route and tool references these, never a string literal.
const (
	scopeReportsRead      = "reports:read"
	scopeReportsWrite     = "reports:write"
	scopeTrackingRead     = "tracking:read"
	scopeTrackingWrite    = "tracking:write"
	scopePredictionsRead  = "predictions:read"
	scopeRunsRead         = "runs:read"
	scopeRunsWrite        = "runs:write"
	scopeSchedulesRead    = "schedules:read"
	scopeSchedulesWrite   = "schedules:write"
	scopeNotificationsPub = "notifications:write"
	scopeExtensionsRead   = "extensions:read"
	scopeExtensionsWrite  = "extensions:write"
)

// scopeResource is one row of the registry.
type scopeResource struct {
	Name string
	// Max is the highest level a credential of each kind may hold. A kind that is absent holds nothing.
	// Levels the resource does not have (notifications has no read, predictions no write) are simply
	// never the maximum of any kind.
	Max map[credKind]scopeLevel
	// Levels lists the levels the resource has, lowest first.
	Levels []scopeLevel
	// NeedsRun marks a resource an account may use only when its role holds PermRunBatch, which is what
	// the browser's Run analysis button needs.
	NeedsRun bool
	// NeedsRecurring marks a resource that additionally needs the Scheduled tasks app open for the
	// account's unit, which is what the browser's recurring routes require.
	NeedsRecurring bool
}

// scopeRegistry is the table. Its order is the order the admin UI lists resources in.
//
// Machine tokens cannot hold runs or schedules: a run needs an account, for its quota, its unit's
// priority, its notifications and its "started by". Notifications and extensions are app-only. Account
// tokens hold reads of the library and the run and schedule resources; writing the library (ingest,
// delete, tracking updates) is a producer's job, and no role of an account grants it.
var scopeRegistry = []scopeResource{
	{Name: "reports", Levels: []scopeLevel{levelRead, levelWrite},
		Max: map[credKind]scopeLevel{credMachine: levelWrite, credAccount: levelRead, credApp: levelWrite, credSession: levelRead}},
	{Name: "tracking", Levels: []scopeLevel{levelRead, levelWrite},
		Max: map[credKind]scopeLevel{credMachine: levelWrite, credAccount: levelRead, credApp: levelWrite, credSession: levelRead}},
	{Name: "predictions", Levels: []scopeLevel{levelRead},
		Max: map[credKind]scopeLevel{credMachine: levelRead, credAccount: levelRead, credApp: levelRead, credSession: levelRead}},
	{Name: "runs", Levels: []scopeLevel{levelRead, levelWrite}, NeedsRun: true,
		Max: map[credKind]scopeLevel{credAccount: levelWrite}},
	{Name: "schedules", Levels: []scopeLevel{levelRead, levelWrite}, NeedsRun: true, NeedsRecurring: true,
		Max: map[credKind]scopeLevel{credAccount: levelWrite}},
	{Name: "notifications", Levels: []scopeLevel{levelWrite},
		Max: map[credKind]scopeLevel{credApp: levelWrite}},
	{Name: "extensions", Levels: []scopeLevel{levelRead, levelWrite},
		Max: map[credKind]scopeLevel{credApp: levelWrite}},
}

func scopeResourceNamed(name string) *scopeResource {
	for i := range scopeRegistry {
		if scopeRegistry[i].Name == name {
			return &scopeRegistry[i]
		}
	}
	return nil
}

func (r scopeResource) hasLevel(l scopeLevel) bool { return slices.Contains(r.Levels, l) }

// splitScope splits `resource:level` and checks both halves against the registry.
func splitScope(scope string) (*scopeResource, scopeLevel, bool) {
	name, lv, ok := strings.Cut(scope, ":")
	if !ok {
		return nil, levelNone, false
	}
	res := scopeResourceNamed(name)
	level := parseScopeLevel(lv)
	if res == nil || level == levelNone || !res.hasLevel(level) {
		return nil, levelNone, false
	}
	return res, level, true
}

// registeredScope reports whether the string is a scope the registry defines.
func registeredScope(scope string) bool {
	_, _, ok := splitScope(scope)
	return ok
}

// allScopes lists every registered scope, resource by resource, lowest level first.
func allScopes() []string {
	var out []string
	for _, r := range scopeRegistry {
		for _, l := range r.Levels {
			out = append(out, r.Name+":"+l.String())
		}
	}
	return out
}

// scopeGrant is a set of scopes held as the highest level per resource, so that write includes read.
type scopeGrant map[string]scopeLevel

// Has reports whether the grant covers the scope: the resource is held at that level or above.
func (g scopeGrant) Has(scope string) bool {
	res, level, ok := splitScope(scope)
	if !ok {
		return false
	}
	return g[res.Name] >= level
}

// add widens the grant by one scope, which must be registered.
func (g scopeGrant) add(scope string) {
	if res, level, ok := splitScope(scope); ok && g[res.Name] < level {
		g[res.Name] = level
	}
}

// List is the canonical form: one `resource:level` per held resource at its highest level, sorted.
func (g scopeGrant) List() []string {
	out := []string{}
	for name, level := range g {
		if level != levelNone {
			out = append(out, name+":"+level.String())
		}
	}
	slices.Sort(out)
	return out
}

// String is the stored form: the canonical list, space-separated.
func (g scopeGrant) String() string { return strings.Join(g.List(), " ") }

// Expanded lists every scope the grant covers, write included as write and read, for a reader that wants
// to test membership of a flat list.
func (g scopeGrant) Expanded() []string {
	out := []string{}
	for _, s := range allScopes() {
		if g.Has(s) {
			out = append(out, s)
		}
	}
	return out
}

func (g scopeGrant) clone() scopeGrant {
	out := scopeGrant{}
	for k, v := range g {
		out[k] = v
	}
	return out
}

// intersect keeps what both grants hold, at the lower level.
func (g scopeGrant) intersect(o scopeGrant) scopeGrant {
	out := scopeGrant{}
	for name, level := range g {
		if lo := min(level, o[name]); lo != levelNone {
			out[name] = lo
		}
	}
	return out
}

// covers reports whether the grant holds every scope of want.
func (g scopeGrant) covers(want scopeGrant) bool {
	for name, level := range want {
		if g[name] < level {
			return false
		}
	}
	return true
}

// capRead lowers every resource to read, dropping those that have no read level. It is what a unit whose
// level is `read` allows.
func (g scopeGrant) capRead() scopeGrant {
	out := scopeGrant{}
	for name, level := range g {
		if level == levelNone {
			continue
		}
		if res := scopeResourceNamed(name); res != nil && res.hasLevel(levelRead) {
			out[name] = levelRead
		}
	}
	return out
}

// grantableTo is the most a credential kind may hold.
func grantableTo(kind credKind) scopeGrant {
	out := scopeGrant{}
	for _, r := range scopeRegistry {
		if l := r.Max[kind]; l != levelNone {
			out[r.Name] = l
		}
	}
	return out
}

// parseScopeList reads scopes given one by one. The canonical names only: an alias is a manifest's or an
// older credential's way of saying a set, and is expanded by its own function. An unknown name is an error
// so that a typo never turns into a quietly smaller grant.
func parseScopeList(list []string) (scopeGrant, error) {
	g := scopeGrant{}
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !registeredScope(s) {
			return nil, fmt.Errorf("unknown scope %q", s)
		}
		g.add(s)
	}
	return g, nil
}

// parseScopes reads a space-separated grant, as stored and as an OAuth scope parameter writes it.
func parseScopes(s string) (scopeGrant, error) { return parseScopeList(strings.Fields(s)) }

// scopeAliases maps the names the app bridge accepted before ADR 0054 onto the registry. Manifests that
// use them keep working.
var scopeAliases = map[string][]string{
	"query":            {scopeReportsRead, scopeTrackingRead, scopePredictionsRead},
	"ingest":           {scopeReportsWrite, scopeTrackingWrite},
	"notify":           {scopeNotificationsPub},
	"extension.read":   {scopeExtensionsRead},
	"extension.manage": {scopeExtensionsWrite},
}

// legacyMachineScopes maps the three values api_tokens.scope held onto the registry, the table of ADR 0054
// section 5. `all` covered every machine operation, so it is every machine-grantable scope at the level
// the old token used it: ingest and tracking updates, and reads of the forecast ledger.
var legacyMachineScopes = map[string][]string{
	"query":  {scopeReportsRead, scopeTrackingRead, scopePredictionsRead},
	"ingest": {scopeReportsWrite, scopeTrackingWrite},
	"all":    {scopeReportsWrite, scopeTrackingWrite, scopePredictionsRead},
}

// legacyMachineGrant is the grant an old api_tokens.scope value stands for.
func legacyMachineGrant(scope string) (scopeGrant, bool) {
	list, ok := legacyMachineScopes[scope]
	if !ok {
		return nil, false
	}
	g, _ := parseScopeList(list)
	return g, true
}

// aliasGrant is the grant an old app-bridge name stands for.
func aliasGrant(name string) (scopeGrant, bool) {
	list, ok := scopeAliases[name]
	if !ok {
		return nil, false
	}
	g, _ := parseScopeList(list)
	return g, true
}

// grantOfNames turns a manifest's scope list, which may mix the new names and the old, into one grant.
// Names it does not know are ignored, as the app bridge always did (grantableScopes).
func grantOfNames(names []string) scopeGrant {
	g := scopeGrant{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if a, ok := aliasGrant(n); ok {
			for s := range a {
				if a[s] > g[s] {
					g[s] = a[s]
				}
			}
			continue
		}
		g.add(n)
	}
	return g
}

// needGrant resolves a requirement written either as a registered scope or as one of the old names, which
// stand for a set: a holder satisfies it by covering all of them.
func needGrant(need string) (scopeGrant, bool) {
	if registeredScope(need) {
		g := scopeGrant{}
		g.add(need)
		return g, true
	}
	if g, ok := aliasGrant(need); ok {
		return g, true
	}
	if g, ok := legacyMachineGrant(need); ok {
		return g, true
	}
	return nil, false
}

// scopePresets are the three one-click grants the machine token form offers.
type scopePreset struct {
	Key    string
	Scopes []string
}

var machineScopePresets = []scopePreset{
	{Key: "ingest", Scopes: []string{scopeReportsWrite, scopeTrackingWrite}},
	{Key: "read_only", Scopes: []string{scopeReportsRead, scopeTrackingRead, scopePredictionsRead}},
	{Key: "everything", Scopes: []string{scopeReportsWrite, scopeTrackingWrite, scopePredictionsRead}},
}

// hasWrite reports whether the grant holds any resource at the write level.
func (g scopeGrant) hasWrite() bool {
	for _, level := range g {
		if level >= levelWrite {
			return true
		}
	}
	return false
}

// grantBeyond lists the scopes of g that max does not cover.
func grantBeyond(g, max scopeGrant) []string {
	over := []string{}
	for _, sc := range g.List() {
		if !max.Has(sc) {
			over = append(over, sc)
		}
	}
	return over
}

// legacyTokenScope is the grant of the older single-name token scope field (all, ingest, query).
func legacyTokenScope(scope string) (scopeGrant, bool) {
	return legacyMachineGrant(strings.TrimSpace(scope))
}

// legacyIngestScope is the stored api_tokens.scope of a token made before the grants as an ingest token.
const legacyIngestScope = "ingest"

// isLegacyWriteOnlyScope reports whether a stored api_tokens.scope is the legacy `ingest`: a credential that
// predates "write includes read". It is never widened silently; re-granting it through the grid stores
// scope = custom and gives it the normal semantics (ADR 0054).
func isLegacyWriteOnlyScope(scope string) bool { return scope == legacyIngestScope }

// onlyWrites reports whether every scope of the grant is held at the write level, which is all a legacy
// write-only credential can satisfy.
func (g scopeGrant) onlyWrites() bool {
	for _, level := range g {
		if level != levelNone && level < levelWrite {
			return false
		}
	}
	return true
}
