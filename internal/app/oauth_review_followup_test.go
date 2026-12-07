package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Follow-up to the adversarial review of the OAuth phase (ADR 0050): bounded request fields, the idle window
// as it stands now, spent codes, upgraded sessions and the bind gap.

// ---------- state is bounded ----------

func TestOAuthAuthorizeRefusesAnOversizedStateBeforeStoringAnything(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.directClient("App")
		_, challenge := pkcePair("s")
		long := strings.Repeat("x", oauthStateMax+1)
		w := e.get(authorizeURL(client, oauthTestRedirect, challenge, long, nil))
		loc, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || loc == nil || loc.Path != "/oauth/consent" || loc.Query().Get("error") != "invalid_request" {
			t.Fatalf("an oversized state: %d %q, want our consent page with invalid_request", w.Code, w.Header().Get("Location"))
		}
		if n := e.pendingRequests(); n != 0 {
			t.Errorf("%d pending requests were stored for a refused authorize, want 0", n)
		}
		// The limit itself is accepted, and the state still comes back untouched.
		ok := strings.Repeat("y", oauthStateMax)
		w = e.get(authorizeURL(client, oauthTestRedirect, challenge, ok, nil))
		req := requestIDOf(t, w)
		d := e.decide("alice", req, true, "read")
		wantCode(t, d, 200, "")
		back, _ := url.Parse(decodeMap(t, d)["redirect"].(string))
		if back.Query().Get("state") != ok {
			t.Errorf("the state was changed on its way back")
		}
	})
}

func TestOAuthAuthorizeRefusesAnOversizedResource(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.directClient("App")
		_, challenge := pkcePair("s")
		extra := url.Values{"resource": {"http://example.com/mcp?" + strings.Repeat("z", oauthStateMax*2)}}
		w := e.get(authorizeURL(client, oauthTestRedirect, challenge, "s", extra))
		loc, _ := url.Parse(w.Header().Get("Location"))
		if loc == nil || loc.Query().Get("error") == "" || e.pendingRequests() != 0 {
			t.Errorf("an oversized resource was stored: %q pending=%d", w.Header().Get("Location"), e.pendingRequests())
		}
	})
}

// ---------- the idle window as it stands now ----------

func TestOAuthLoweredIdleWindowEndsAnIdleGrantEverywhere(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		day := 24 * time.Hour
		now := time.Now()
		e.s.oauthClock = func() time.Time { return now }
		e.setUnit(mcpLevelAccount, mcpTokenNoLimit)
		client, tok := e.connect("alice", "read")
		// Control: a grant just used, and a personal token, are untouched by what follows.
		e.setUnit(mcpLevelAccount, 30)
		snap, err := e.s.st.loadOUPolicySnapshotFrom(e.s.st.db)
		if err != nil {
			t.Fatal(err)
		}
		listed := func(at time.Time) int {
			_, total, err := e.s.st.ListAllAccountTokens(AccountTokenFilter{ActiveOnly: true, Now: at, Policy: &snap, Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			return total
		}
		byOU := func(at time.Time) int {
			m, err := e.s.st.liveAccountTokenCountsByOU(snap, at)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, c := range m {
				n += c
			}
			return n
		}
		cnt := func(at time.Time) int {
			n, err := e.s.st.CountLiveAccountTokens("alice", at, 30, mcpAuthBoth)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		inside := now.Add(20 * day)
		if cnt(inside) != 1 || listed(inside) != 1 || byOU(inside) != 1 {
			t.Fatalf("a grant idle for 20 of 30 days: count %d, list %d, per-unit %d, want 1 each", cnt(inside), listed(inside), byOU(inside))
		}
		// Idle for 40 days under a 30-day limit: refresh refuses it, so nothing may still call it live.
		later := now.Add(40 * day)
		if n := cnt(later); n != 0 {
			t.Errorf("the per-account count still holds a grant the refresh refuses: %d", n)
		}
		if n := listed(later); n != 0 {
			t.Errorf("the active-only list still shows it: %d", n)
		}
		if n := byOU(later); n != 0 {
			t.Errorf("the per-unit count still holds it: %d", n)
		}
		toks := e.s.st.ListAccountTokensOf(t, "alice")
		e.s.st.withGrantExpiry(toks)
		if got := toks[0].StatusUnder(later, 30); got != "expired" {
			t.Errorf("the account page shows the idle grant as %q, want expired", got)
		}
		if got := toks[0].StatusUnder(inside, 30); got != "active" {
			t.Errorf("a grant idle for 20 days shows as %q, want active", got)
		}
		now = later
		wantOAuthError(t, e.refresh(client, tok.Refresh), 400, "invalid_grant")
		// Purge: ended 10 days ago is still inside the retention, ended 31+ days ago is removed.
		if _, err := e.s.st.PurgeEndedAccountTokens(later); err != nil {
			t.Fatal(err)
		}
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE kind='oauth'`); n != 1 {
			t.Fatalf("a grant that ended 10 days ago was purged inside the retention (%d rows)", n)
		}
		if _, err := e.s.st.PurgeEndedAccountTokens(now.Add(25 * day)); err != nil {
			t.Fatal(err)
		}
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE kind='oauth'`); n != 0 {
			t.Errorf("an idle-ended grant is never purged (%d rows)", n)
		}
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM oauth_refresh_tokens`); n != 0 {
			t.Errorf("its refresh rows outlived it (%d)", n)
		}
	})
}

func TestOAuthNoLimitGrantStaysLiveAndUnpurgedWhileIdle(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		day := 24 * time.Hour
		now := time.Now()
		e.s.oauthClock = func() time.Time { return now }
		e.setUnit(mcpLevelAccount, mcpTokenNoLimit)
		e.connect("alice", "read")
		far := now.Add(900 * day)
		snap, err := e.s.st.loadOUPolicySnapshotFrom(e.s.st.db)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := e.s.st.CountLiveAccountTokens("alice", far, mcpTokenNoLimit, mcpAuthBoth); n != 1 {
			t.Errorf("a no-limit grant counts as %d, want 1", n)
		}
		if _, total, _ := e.s.st.ListAllAccountTokens(AccountTokenFilter{ActiveOnly: true, Now: far, Policy: &snap, Limit: 50}); total != 1 {
			t.Errorf("a no-limit grant is missing from the active list")
		}
		if _, err := e.s.st.PurgeEndedAccountTokens(far); err != nil {
			t.Fatal(err)
		}
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE kind='oauth'`); n != 1 {
			t.Errorf("a no-limit grant was purged while idle")
		}
	})
}

// ---------- a wrong verifier does not burn a code ----------

func TestOAuthWrongVerifierDoesNotSpendTheCode(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("App", oauthTestRedirect)
		verifier, challenge := pkcePair("v")
		code := e.approve("alice", client, oauthTestRedirect, challenge, "read")
		junk, _ := pkcePair("w")
		wantOAuthError(t, e.exchange(client, code, junk, oauthTestRedirect), 400, "invalid_grant")
		other := e.registerClient("Other", oauthTestRedirect)
		wantOAuthError(t, e.exchange(other, code, verifier, oauthTestRedirect), 400, "invalid_grant")
		// The legitimate holder still redeems it, once.
		wantCode(t, e.exchange(client, code, verifier, oauthTestRedirect), 200, "")
		wantOAuthError(t, e.exchange(client, code, verifier, oauthTestRedirect), 400, "invalid_grant")
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE kind='oauth' AND revoked_at IS NULL`); n != 0 {
			t.Errorf("a replay left %d live grants, want it ended", n)
		}
	})
}

// ---------- an upgraded session is not a recent sign-in ----------

func TestRecentSignInIgnoresAnUpgradedLegacySession(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		legacy := e.s.sign("alice")
		w := httptest.NewRecorder()
		if !e.s.ensureManagedSession(w, reqWith(legacy), "alice") {
			t.Fatal("the legacy cookie was not upgraded")
		}
		if e.s.recentSignIn(reqWith(legacy), "alice") {
			t.Error("an upgraded legacy session counts as a sign-in a moment ago")
		}
	})
}

// ---------- the gap between creating a grant and binding the code ----------

func TestOAuthReplayInTheBindGapEndsTheGrant(t *testing.T) {
	forMCPEnvs(t, func(t *testing.T, e *mcpEnv) {
		client := e.registerClient("App", oauthTestRedirect)
		verifier, challenge := pkcePair("g")
		code := e.approve("alice", client, oauthTestRedirect, challenge, "read")
		var replay *httptest.ResponseRecorder
		e.s.oauthBeforeBind = func() { replay = e.exchange(client, code, verifier, oauthTestRedirect) }
		first := e.exchange(client, code, verifier, oauthTestRedirect)
		if replay == nil {
			t.Fatal("the hook never ran")
		}
		wantOAuthError(t, replay, 400, "invalid_grant")
		// The grant the first request created is ended, and its tokens are not handed out.
		wantOAuthError(t, first, 400, "invalid_grant")
		if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM account_tokens WHERE kind='oauth' AND revoked_at IS NULL`); n != 0 {
			t.Errorf("%d grants stayed live after a replay in the gap", n)
		}
	})
}
