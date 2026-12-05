package app

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Regression tests for the review of the share API slice (ADR 0049).

func TestShareOpenNeverSendsTheLoginNameAsSharedBy(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	mustExec(t, e.s.st, `UPDATE users SET display_name=NULL WHERE username='alice'`)
	made := e.create("alice", e.report("anonymous sharer", ""), 7, "")
	w := e.open(made.Token, "", "")
	wantStatus(t, w, 200, "")
	if got := decodeBody(t, w)["shared_by"]; got != "" {
		t.Errorf("shared_by = %q, want an empty string when there is no display name", got)
	}
	if strings.Contains(w.Body.String(), "alice") {
		t.Errorf("the response contains the login name: %s", w.Body.String())
	}
}

func TestSharePolicyAuditUsesFieldNamesOfItsOwn(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	kid := seedOU(t, e.s.st, e.ou, nil)
	path := fmt.Sprintf("/api/admin/shares/policy/%d", kid)
	wantStatus(t, e.do("admin", "PUT", path, `{"allowed":false,"max_days":10}`), 200, "")
	fields := map[string]bool{}
	for _, r := range e.auditRows(AuditGroupChange) {
		for _, f := range []string{"share_allowed", "share_max_days", `"allowed"`, `"max_days"`} {
			if strings.Contains(r.Detail, `"field":`+quoteField(f)) {
				fields[strings.Trim(f, `"`)] = true
			}
		}
	}
	if len(fields) != 2 || !fields["share_allowed"] || !fields["share_max_days"] {
		t.Errorf("audited fields = %v, want exactly share_allowed and share_max_days (reader export uses allowed)", fields)
	}
}

func quoteField(f string) string {
	if strings.HasPrefix(f, `"`) {
		return f
	}
	return `"` + f + `"`
}

func TestShareRevokeOnSaveIsOneTransactionWithThePolicyWrite(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.seed("alice", e.report("atomic policy", ""), e.in(time.Hour), "")
	// A trigger makes any revocation fail, as a database error in the middle of the save would.
	mustExec(t, e.s.st, `CREATE TRIGGER share_revoke_fails BEFORE UPDATE OF revoked_at ON shares
		BEGIN SELECT RAISE(ABORT, 'injected'); END`)
	path := fmt.Sprintf("/api/admin/shares/policy/%d", e.ou)
	w := e.do("admin", "PUT", path, `{"allowed":false,"revoke":true}`)
	if w.Code != 500 {
		t.Fatalf("a failed revoke answered %d (%s), want 500", w.Code, w.Body.String())
	}
	var allowed int
	if err := e.s.st.queryRow(`SELECT share_allowed FROM user_groups WHERE id=?`, e.ou).Scan(&allowed); err != nil || allowed != 1 {
		t.Errorf("the policy was saved (%d, %v) though the revoke failed", allowed, err)
	}
	if e.share(made.ID).RevokedAt != nil {
		t.Error("the link was revoked")
	}
	if n := len(e.auditRows(AuditGroupChange)) + len(e.auditRows(AuditShareRevoke)); n != 0 {
		t.Errorf("%d audit rows were written for a save that did not happen", n)
	}
	wantStatus(t, e.open(made.Token, "", ""), 200, "")
	// Without the fault the same save revokes, saves, and audits each link after the commit.
	mustExec(t, e.s.st, `DROP TRIGGER share_revoke_fails`)
	w = e.do("admin", "PUT", path, `{"allowed":false,"revoke":true}`)
	wantStatus(t, w, 200, "")
	if decodeBody(t, w)["revoked"] != float64(1) || e.share(made.ID).RevokedAt == nil {
		t.Errorf("save with revoke: %s", w.Body.String())
	}
	if rows := e.audited(AuditShareRevoke, made.ID); len(rows) != 1 || !strings.Contains(rows[0].Detail, `"by":"policy"`) {
		t.Errorf("revoke rows = %+v", rows)
	}
}

func TestShareReaderRenewalOfAnExpiredLinkIsHeldToTheLiveCap(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	e.setLimit(setShareLiveCap, 2)
	rid := e.report("cap on edit", "")
	expired := e.seed("alice", rid, e.in(-time.Hour), "")
	e.create("alice", rid, 5, "")
	live := e.create("alice", rid, 5, "")
	// At the cap: renewing a live link keeps the count, reviving an expired one raises it.
	wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", live.ID), `{"days":9}`), 200, "")
	wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", expired.ID), `{"days":5}`), 429, "share_limit")
	if sh := e.share(expired.ID); sh.ExpiresAt == nil || !strings.HasPrefix(*sh.ExpiresAt, shareInstant(e.now().Add(-time.Hour))[:10]) {
		t.Errorf("a refused edit changed the expiry: %v", sh.ExpiresAt)
	}
	// Room again: the same edit works.
	e.do("alice", "POST", fmt.Sprintf("/api/shares/%d/revoke", live.ID), "")
	wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", expired.ID), `{"days":5}`), 200, "")
	// A link made never-expiring by an edit is live too.
	e.setCeiling("-1")
	e.setUnit(1, -1)
	a := e.seed("alice", rid, e.in(-time.Hour), "")
	wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", a.ID), `{"never":true}`), 429, "share_limit")
}

func TestShareAdminRenewalIsNotHeldToTheSharersCap(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	e.setLimit(setShareLiveCap, 1)
	rid := e.report("admin cap", "")
	e.create("alice", rid, 5, "")
	expired := e.seed("alice", rid, e.in(-time.Hour), "")
	// The cap is per sharer account and protects the sharer; an administrator acting on someone else's
	// link is not bound by it.
	wantStatus(t, e.do("admin", "PATCH", fmt.Sprintf("/api/admin/shares/%d", expired.ID), `{"days":5}`), 200, "")
	if n, _ := e.s.st.CountLiveShares("alice", e.now()); n != 2 {
		t.Errorf("alice has %d live links, want 2", n)
	}
}

func TestShareAdminDateFiltersCutAtThePanelDay(t *testing.T) {
	forShareEnvs(t, func(t *testing.T, e *shareEnv) {
		if err := e.s.st.SetSetting("timezone", "Pacific/Auckland"); err != nil { // UTC+13 in December
			t.Fatal(err)
		}
		// Panel day 2026-12-05 is [2026-12-04T11:00Z, 2026-12-05T11:00Z).
		at := []time.Time{
			time.Date(2026, 12, 4, 10, 59, 59, 0, time.UTC), // 23:59:59 on the 4th: out
			time.Date(2026, 12, 4, 11, 0, 0, 0, time.UTC),   // 00:00:00 on the 5th: in
			time.Date(2026, 12, 5, 10, 59, 59, 0, time.UTC), // 23:59:59 on the 5th: in
			time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC),   // 00:00:00 on the 6th: out
		}
		rid := e.report("dates", "")
		ids := make([]int64, 4)
		for i := range at {
			// created is at[i], expires is at[(i+1)%4], last opened is at[(i+2)%4]: each column has its own
			// rows, so a filter reading the wrong column is caught.
			e.setNow(at[i])
			exp := at[(i+1)%4]
			ids[i] = e.seed("alice", rid, &exp, "").ID
			if err := e.s.st.RecordShareOpen(ids[i], at[(i+2)%4]); err != nil {
				t.Fatal(err)
			}
		}
		e.setNow(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC))
		cases := []struct {
			query string
			want  []int64
		}{
			{"created_from=2026-12-05&created_to=2026-12-05", []int64{ids[1], ids[2]}},
			{"created_from=2026-12-05", []int64{ids[1], ids[2], ids[3]}},
			{"created_to=2026-12-05", []int64{ids[0], ids[1], ids[2]}},
			{"expires_from=2026-12-05&expires_to=2026-12-05", []int64{ids[0], ids[1]}},
			{"expires_from=2026-12-05", []int64{ids[0], ids[1], ids[2]}},
			{"expires_to=2026-12-05", []int64{ids[0], ids[1], ids[3]}},
			{"opened_from=2026-12-05&opened_to=2026-12-05", []int64{ids[3], ids[0]}},
			{"opened_from=2026-12-05", []int64{ids[3], ids[0], ids[1]}},
			{"opened_to=2026-12-05", []int64{ids[2], ids[3], ids[0]}},
			{"created_from=2026-12-05&created_to=2026-12-05&opened_from=2026-12-05&opened_to=2026-12-05", []int64{}},
		}
		for _, c := range cases {
			got := idsOf(t, e.adminList("?"+c.query))
			if !sameIDs(got, c.want...) {
				t.Errorf("%s = %v, want %v", c.query, got, c.want)
			}
		}
	})
}

func TestShareGuardFailuresSlide(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	g := newShareGuard(func() time.Time { return now })
	const window = 15 * time.Minute
	at := func(d time.Duration) { now = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC).Add(d) }
	// One failure opens what a fixed window would call the first window; three more land just before its
	// end and two just after. Any five inside one window length lock, wherever a boundary would be.
	at(0)
	g.fail(1, 5, window)
	at(14 * time.Minute)
	for i := 0; i < 3; i++ {
		if g.fail(1, 5, window) {
			t.Fatal("locked early")
		}
	}
	at(16 * time.Minute)
	if g.fail(1, 5, window) {
		t.Fatal("locked on the fourth failure inside the window")
	}
	if !g.fail(1, 5, window) {
		t.Error("five failures within one window length did not lock the link")
	}
	if locked, left := g.locked(1); !locked || left != window {
		t.Errorf("locked = %v for %v, want a lock of one window", locked, left)
	}
	// Failures that are further apart than the window never add up.
	g2 := newShareGuard(func() time.Time { return now })
	at(0)
	for i := 0; i < 20; i++ {
		if g2.fail(2, 5, window) {
			t.Fatalf("locked on failure %d, which is a window after the one before it", i+1)
		}
		now = now.Add(window)
	}
	if n := g2.failures(2); n != 1 {
		t.Errorf("%d failures remembered, want the last one", n)
	}
}

func TestShareWrongPasscodesStraddlingAWindowStillLock(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.seed("alice", e.report("straddle", ""), e.in(24*time.Hour), "sesame-seed")
	wrong := func() { wantStatus(t, e.open(made.Token, "wrong-pass", ""), 401, "passcode_invalid") }
	wrong()
	e.advance(14 * time.Minute)
	wrong()
	wrong()
	wrong()
	e.advance(2 * time.Minute)
	// The first failure is now more than a window old; the other three and these two make five.
	wrong()
	wrong() // the fifth inside one window: this one is answered 401 and takes the lock
	wantStatus(t, e.open(made.Token, "sesame-seed", ""), 429, "passcode_locked")
}

func TestSharePolicyEntryLookup(t *testing.T) {
	t.Parallel()
	entries := []sharePolicyEntry{{ID: 3}, {ID: 5}}
	if e, ok := sharePolicyEntryFor(entries, 5); !ok || e.ID != 5 {
		t.Errorf("lookup = %v %v", e, ok)
	}
	if _, ok := sharePolicyEntryFor(entries, 9); ok {
		t.Error("a unit that is not listed was found")
	}
}

func TestShareMultiFieldEditIsAtomic(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.seed("alice", e.report("atomic edit", ""), e.in(time.Hour), "")
	before := *e.share(made.ID).ExpiresAt
	later := e.now().Add(10 * 24 * time.Hour)
	// The passcode step fails (an empty hash is refused) after the expiry step has run.
	ok, err := e.s.st.EditShare(made.ID, ShareEdit{SetExpiry: true, Expiry: &later, SetPasscode: true})
	if err == nil || ok {
		t.Fatalf("EditShare = %v, %v, want an error", ok, err)
	}
	if got := *e.share(made.ID).ExpiresAt; got != before {
		t.Errorf("a failed edit left the expiry at %s, was %s", got, before)
	}
	ok, err = e.s.st.EditShare(made.ID, ShareEdit{SetExpiry: true, Expiry: &later, SetPasscode: true, PasscodeHash: "$2a$04$abc"})
	if err != nil || !ok {
		t.Fatalf("EditShare = %v, %v", ok, err)
	}
	sh := e.share(made.ID)
	if *sh.ExpiresAt != shareInstant(later) || sh.PasscodeHash == nil {
		t.Errorf("edit not applied: %+v", sh)
	}
	e.s.st.RevokeShare(made.ID, e.now())
	if ok, err := e.s.st.EditShare(made.ID, ShareEdit{ClearPasscode: true}); ok || err != nil {
		t.Errorf("an edit reached a revoked link: %v %v", ok, err)
	}
}

// A revoke-on-save works from a list computed before its transaction. If the tree or any unit's share
// policy changed in between, the save must be refused rather than revoke fewer links than it withdraws.
func TestShareRevokeOnSaveRefusesWhenThePolicyChangedSinceThePreview(t *testing.T) {
	b := func(v bool) *bool { return &v }
	i := func(v int) *int { return &v }
	base := func() ouPolicySnapshot {
		return ouPolicySnapshot{
			graph: newOUGraph(map[int64]ouNode{1: {isDefault: true}, 2: {parent: 1}}),
			values: map[int64]ouPolicyValues{
				1: {shareAllowed: b(false), shareMaxDays: i(7)},
				2: {shareAllowed: b(true)},
			},
		}
	}
	if !sameSharePolicyState(base(), base()) {
		t.Fatal("identical snapshots must agree")
	}
	flipped := base()
	flipped.values[2] = ouPolicyValues{shareAllowed: b(false)}
	if sameSharePolicyState(base(), flipped) {
		t.Error("a unit whose share_allowed changed must count as a change")
	}
	unset := base()
	unset.values[2] = ouPolicyValues{}
	if sameSharePolicyState(base(), unset) {
		t.Error("an explicit value becoming inherit must count as a change")
	}
	days := base()
	days.values[1] = ouPolicyValues{shareAllowed: b(false), shareMaxDays: i(-1)}
	if sameSharePolicyState(base(), days) {
		t.Error("a changed lifetime must count as a change")
	}
	moved := base()
	moved.graph = newOUGraph(map[int64]ouNode{1: {isDefault: true}, 2: {parent: 1}, 3: {parent: 2}})
	moved.values[3] = ouPolicyValues{}
	if sameSharePolicyState(base(), moved) {
		t.Error("a new unit must count as a change")
	}
	other := base()
	other.values[2] = ouPolicyValues{shareAllowed: b(true), exportAllowed: b(true)}
	if !sameSharePolicyState(base(), other) {
		t.Error("a change to another feature's policy must not refuse a share save")
	}
}
