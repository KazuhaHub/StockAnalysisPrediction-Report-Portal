package app

import (
	"sync"
	"time"
)

// appTokenScope reports whether the name is one the iframe bridge may grant an app: a scope the registry
// lets an app hold (ADR 0054) or one of the names manifests used before it, which stand for a set
// (scopeAliases). Phase 2 (docs/adr/0003-downloadable-apps.md) added the write scope `ingest` alongside
// read-only `query`; notification publication added the bound `notify` capability. An admin approves the
// app's declared scopes at install (the install-time permission prompt). The catch-all `all` scope is
// deliberately absent: no app receives a catch-all permission.
func appTokenScope(name string) bool {
	if _, ok := scopeAliases[name]; ok {
		return true
	}
	res, level, ok := splitScope(name)
	return ok && res.Max[credApp] >= level
}

// grantableScopes filters an app's requested scopes down to the ones this phase
// permits (deduplicated). An app that declares only unsupported scopes gets none.
func grantableScopes(req []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range req {
		if appTokenScope(s) && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// dropScope returns scopes with drop removed (order preserved), used to downgrade a minted app
// token to read-only when the caller lacks the privilege for a write scope. drop may be an old name: the
// scopes that name stands for go with it, so an app that declared them under the new names is held to the
// same rule.
func dropScope(scopes []string, drop string) []string {
	gone := map[string]bool{drop: true}
	for _, s := range scopeAliases[drop] {
		gone[s] = true
	}
	out := scopes[:0:0]
	for _, s := range scopes {
		if !gone[s] {
			out = append(out, s)
		}
	}
	return out
}

// appTokens is an in-memory registry of short-lived, scoped bearer tokens minted
// when a user opens an app. The token authorizes the host-mediated /api/v1 bridge;
// it is held by the trusted host page and never handed to the sandboxed iframe.
// Tokens are ephemeral by design — they live only in memory (a restart drops them,
// the host simply re-mints on next open) and never touch the api_tokens table.
type appTokens struct {
	mu  sync.Mutex
	m   map[string]appTokenEntry
	ttl time.Duration
}

type appTokenEntry struct {
	grant                  scopeGrant
	expires                time.Time
	appID                  string
	username               string
	sessionRev             int64
	accountCreated         string
	accountGeneration      int64
	accountGenerationKnown bool
	backendInstance        string
}

func (a *appTokens) mintForApp(scopes []string, now time.Time, appID string, user *User) string {
	token := a.mint(scopes, now)
	if user != nil {
		a.mu.Lock()
		entry := a.m[token]
		entry.appID = appID
		entry.username = user.Username
		entry.sessionRev = user.SessionRev
		entry.accountCreated = user.CreatedAt
		a.m[token] = entry
		a.mu.Unlock()
	}
	return token
}

func (a *appTokens) publisher(token string, now time.Time) (appTokenEntry, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.m[token]
	return entry, ok && now.Before(entry.expires) && entry.grant.Has(scopeNotificationsPub) && entry.appID != "" && entry.username != ""
}

func newAppTokens(ttl time.Duration) *appTokens {
	return &appTokens{m: map[string]appTokenEntry{}, ttl: ttl}
}

// mint issues a token limited to the given scopes and returns its string. now is
// injected so tests are deterministic; callers pass time.Now().
func (a *appTokens) mint(scopes []string, now time.Time) string {
	tok := randToken()
	grant := grantOfNames(scopes)
	a.mu.Lock()
	a.pruneLocked(now)
	a.m[tok] = appTokenEntry{grant: grant, expires: now.Add(a.ttl)}
	a.mu.Unlock()
	return tok
}

// live returns the entry of a token that exists and has not expired; an expired one is dropped.
func (a *appTokens) live(tok string, now time.Time) (appTokenEntry, bool) {
	if tok == "" {
		return appTokenEntry{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.m[tok]
	if !ok || now.After(e.expires) {
		if ok {
			delete(a.m, tok)
		}
		return appTokenEntry{}, false
	}
	return e, true
}

// valid reports whether tok is live and covers the needed scope at time now. need is a registered scope or
// one of the names manifests used before the registry; an unknown one is never covered.
func (a *appTokens) valid(tok, need string, now time.Time) bool {
	e, ok := a.live(tok, now)
	if !ok {
		return false
	}
	if need == "" {
		return true
	}
	want, known := needGrant(need)
	return known && e.grant.covers(want)
}

func (a *appTokens) pruneLocked(now time.Time) {
	for k, e := range a.m {
		if now.After(e.expires) {
			delete(a.m, k)
		}
	}
}

func (a *appTokens) extensionEntry(token string, now time.Time) (appTokenEntry, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.m[token]
	return e, ok && now.Before(e.expires) && e.appID != "" && e.username != ""
}
func (a *appTokens) bindExtension(token string, generation int64, instance string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.m[token]
	if !ok {
		return
	}
	e.accountGeneration = generation
	e.accountGenerationKnown = true
	e.backendInstance = instance
	a.m[token] = e
}

// entry returns the recorded identity of a live token.
func (a *appTokens) entry(tok string) (appTokenEntry, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.m[tok]
	return e, ok
}

func (a *appTokens) revokeApp(id string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for token, e := range a.m {
		if e.appID == id {
			delete(a.m, token)
		}
	}
}
