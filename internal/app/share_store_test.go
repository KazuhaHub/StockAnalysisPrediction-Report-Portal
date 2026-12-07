package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The share store (ADR 0049). Every test runs on SQLite and, when TEST_POSTGRES_DSN is set, on
// Postgres, because the unique token index, the text comparison of instants and the multi-statement
// transactions are exactly what the two drivers could disagree about.

var shareNow = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

// forShareDrivers runs fn once per driver. The Postgres subtest skips itself when no DSN is set.
func forShareDrivers(t *testing.T, fn func(t *testing.T, st *Store)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		fn(t, newTestStore(t))
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		st := pgStore(t, "shares")
		t.Cleanup(func() { _, _ = st.exec(`DELETE FROM shares`) })
		fn(t, st)
	})
}

// shareHash is what a caller does with a raw token before it reaches the store.
func shareHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

var shareSeq atomic.Int64

// newShareRow creates one link and returns its id. expires nil means no expiry.
func newShareRow(t *testing.T, st *Store, owner string, resource int64, expires *time.Time) int64 {
	t.Helper()
	id, err := st.CreateShare(NewShare{
		TokenHash:    shareHash("token-" + owner + "-" + strconv.FormatInt(shareSeq.Add(1), 10)),
		ResourceType: ShareResourceReport, ResourceID: resource, CreatedBy: owner, ExpiresAt: expires,
	}, shareNow)
	if err != nil {
		t.Fatalf("CreateShare: %v", err)
	}
	return id
}

func shareIn(d time.Duration) *time.Time { v := shareNow.Add(d); return &v }

func mustShare(t *testing.T, st *Store, id int64) *Share {
	t.Helper()
	sh, err := st.ShareByID(id)
	if err != nil {
		t.Fatalf("ShareByID(%d): %v", id, err)
	}
	return sh
}

func shareExists(st *Store, id int64) bool {
	_, err := st.ShareByID(id)
	return err == nil
}

func TestShareStoreNeverHoldsAPlaintextToken(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		// Both values are built at run time: a literal shaped like a credential, even a fake one, is what
		// the repository's secret scan exists to refuse.
		token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte("share-fixture-"), 3))
		passcodeHash := "$2a$12$" + strings.Repeat("p", 53)
		id, err := st.CreateShare(NewShare{TokenHash: shareHash(token), ResourceType: ShareResourceReport,
			ResourceID: 9, CreatedBy: "alice", PasscodeHash: passcodeHash}, shareNow)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := st.query(`SELECT * FROM shares WHERE id=?`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		// passcode_sealed (step 0028) is the sealed copy of a passcode, never a token: the intent of this check
		// is that no raw token or token prefix has a column.
		if got, want := strings.Join(cols, ","), "id,token_hash,resource_type,resource_id,created_by,created_at,expires_at,revoked_at,passcode_hash,views,last_opened_at,passcode_sealed"; got != want {
			t.Fatalf("shares columns = %s, want %s: the row has no place for a raw token or a prefix of one", got, want)
		}
		if !rows.Next() {
			t.Fatal("no row")
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		for i, v := range vals {
			if strings.Contains(strings.ToLower(toString(v)), strings.ToLower(token)) {
				t.Errorf("column %s holds the raw token", cols[i])
			}
		}
		// A caller that passes the token itself instead of its hash is refused rather than stored.
		for _, bad := range []string{token, "", strings.ToUpper(shareHash(token)), shareHash(token)[:63]} {
			if _, err := st.CreateShare(NewShare{TokenHash: bad, ResourceType: ShareResourceReport, ResourceID: 1, CreatedBy: "alice"}, shareNow); !errors.Is(err, errShareTokenHash) {
				t.Errorf("CreateShare(%q) = %v, want errShareTokenHash", bad, err)
			}
		}
	})
}

func toString(v any) string {
	switch x := v.(type) {
	case []byte:
		return string(x)
	case string:
		return x
	}
	return ""
}

func TestShareCreateStoresInstantsAsRFC3339UTC(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		zone := time.FixedZone("x", 8*3600)
		exp := time.Date(2026, 12, 11, 20, 0, 0, 0, zone)
		id, err := st.CreateShare(NewShare{TokenHash: shareHash("a"), ResourceType: ShareResourceReport, ResourceID: 1, CreatedBy: "alice", ExpiresAt: &exp}, shareNow.In(zone))
		if err != nil {
			t.Fatal(err)
		}
		sh := mustShare(t, st, id)
		if sh.CreatedAt != "2026-12-04T12:00:00Z" || sh.ExpiresAt == nil || *sh.ExpiresAt != "2026-12-11T12:00:00Z" {
			t.Fatalf("instants = %q / %v, want RFC 3339 UTC", sh.CreatedAt, sh.ExpiresAt)
		}
		if sh.RevokedAt != nil || sh.PasscodeHash != nil || sh.LastOpenedAt != nil || sh.Views != 0 {
			t.Fatalf("a new link must start unrevoked, without passcode and unopened: %+v", sh)
		}
		never := newShareRow(t, st, "alice", 1, nil)
		if mustShare(t, st, never).ExpiresAt != nil {
			t.Fatal("a link created without an expiry must store NULL, not an empty or zero instant")
		}
	})
}

func TestShareTokenHashIsUnique(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		in := NewShare{TokenHash: shareHash("dup"), ResourceType: ShareResourceReport, ResourceID: 1, CreatedBy: "alice"}
		if _, err := st.CreateShare(in, shareNow); err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateShare(in, shareNow); err == nil {
			t.Fatal("two links with one token hash were admitted")
		}
	})
}

func TestShareResourceTypeIsAClosedEnum(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		_, err := st.CreateShare(NewShare{TokenHash: shareHash("r"), ResourceType: "notes", ResourceID: 1, CreatedBy: "alice"}, shareNow)
		if !errors.Is(err, errShareResource) {
			t.Fatalf("an unknown resource type was admitted: %v", err)
		}
		if _, err := st.CreateShare(NewShare{TokenHash: shareHash("r"), ResourceType: ShareResourceReport, ResourceID: 1}, shareNow); err == nil {
			t.Fatal("a link with no creator was admitted")
		}
	})
}

func TestShareLookupsByHashIDCreatorAndResource(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		a1 := newShareRow(t, st, "alice", 10, nil)
		a2 := newShareRow(t, st, "alice", 11, shareIn(time.Hour))
		b1 := newShareRow(t, st, "bob", 10, nil)

		hash := shareHash("lookup")
		id, err := st.CreateShare(NewShare{TokenHash: hash, ResourceType: ShareResourceReport, ResourceID: 12, CreatedBy: "carol"}, shareNow)
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.ShareByTokenHash(hash)
		if err != nil || got.ID != id || got.CreatedBy != "carol" || got.ResourceID != 12 {
			t.Fatalf("ShareByTokenHash = %+v, %v", got, err)
		}
		if _, err := st.ShareByTokenHash(shareHash("missing")); !errors.Is(err, errShareNotFound) {
			t.Fatalf("an unknown hash must be errShareNotFound, got %v", err)
		}
		if _, err := st.ShareByID(999999); !errors.Is(err, errShareNotFound) {
			t.Fatalf("an unknown id must be errShareNotFound, got %v", err)
		}

		mine, err := st.SharesByCreator("alice")
		if err != nil || len(mine) != 2 {
			t.Fatalf("SharesByCreator(alice) = %d rows, %v", len(mine), err)
		}
		if mine[0].ID != a2 || mine[1].ID != a1 {
			t.Errorf("creator list must be newest first, got %d then %d", mine[0].ID, mine[1].ID)
		}
		onTen, err := st.SharesByResource(ShareResourceReport, 10)
		if err != nil || len(onTen) != 2 {
			t.Fatalf("SharesByResource = %d rows, %v", len(onTen), err)
		}
		seen := map[int64]bool{onTen[0].ID: true, onTen[1].ID: true}
		if !seen[a1] || !seen[b1] {
			t.Errorf("SharesByResource returned %v", seen)
		}
		if none, _ := st.SharesByCreator("nobody"); len(none) != 0 {
			t.Errorf("an account with no links listed %d", len(none))
		}
	})
}

func TestShareExpiryAndPasscodeEditsAreNullable(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		id := newShareRow(t, st, "alice", 1, shareIn(time.Hour))
		if ok, err := st.SetShareExpiry(id, nil); err != nil || !ok {
			t.Fatalf("clear expiry: %v %v", ok, err)
		}
		if mustShare(t, st, id).ExpiresAt != nil {
			t.Fatal("clearing the expiry must store NULL")
		}
		later := shareNow.Add(48 * time.Hour)
		if ok, err := st.SetShareExpiry(id, &later); err != nil || !ok {
			t.Fatalf("set expiry: %v %v", ok, err)
		}
		if e := mustShare(t, st, id).ExpiresAt; e == nil || *e != "2026-12-06T12:00:00Z" {
			t.Fatalf("expiry = %v", e)
		}
		if ok, err := st.SetSharePasscode(id, "$2a$12$abc"); err != nil || !ok {
			t.Fatalf("set passcode: %v %v", ok, err)
		}
		if p := mustShare(t, st, id).PasscodeHash; p == nil || *p != "$2a$12$abc" {
			t.Fatalf("passcode hash = %v", p)
		}
		if _, err := st.SetSharePasscode(id, ""); err == nil {
			t.Fatal("an empty passcode hash must be refused; clearing is its own call")
		}
		if ok, err := st.ClearSharePasscode(id); err != nil || !ok {
			t.Fatalf("clear passcode: %v %v", ok, err)
		}
		if mustShare(t, st, id).PasscodeHash != nil {
			t.Fatal("clearing the passcode must store NULL")
		}
		if ok, _ := st.SetShareExpiry(424242, nil); ok {
			t.Fatal("editing a missing link reported a change")
		}
	})
}

func TestShareRevokeIsFinalAtTheStoreLevel(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		id := newShareRow(t, st, "alice", 1, shareIn(time.Hour))
		first := shareNow.Add(time.Minute)
		if changed, err := st.RevokeShare(id, first); err != nil || !changed {
			t.Fatalf("first revoke: %v %v", changed, err)
		}
		stamp := *mustShare(t, st, id).RevokedAt
		if stamp != "2026-12-04T12:01:00Z" {
			t.Fatalf("revoked_at = %s", stamp)
		}
		if changed, err := st.RevokeShare(id, first.Add(time.Hour)); err != nil || changed {
			t.Fatalf("second revoke reported a change: %v %v", changed, err)
		}
		if got := *mustShare(t, st, id).RevokedAt; got != stamp {
			t.Fatalf("a second revoke moved revoked_at from %s to %s", stamp, got)
		}
		// A revoked link takes no edits: the store refuses them, so no caller can revive one by extending it.
		later := shareNow.Add(100 * time.Hour)
		if ok, _ := st.SetShareExpiry(id, &later); ok {
			t.Error("a revoked link's expiry was edited")
		}
		if ok, _ := st.SetSharePasscode(id, "$2a$12$abc"); ok {
			t.Error("a revoked link's passcode was edited")
		}
		if ok, _ := st.ClearSharePasscode(id); ok {
			t.Error("a revoked link's passcode was cleared")
		}
		if got := mustShare(t, st, id); got.RevokedAt == nil || *got.RevokedAt != stamp || got.ExpiresAt == nil || *got.ExpiresAt != "2026-12-04T13:00:00Z" {
			t.Fatalf("a revoked link changed: %+v", got)
		}
	})
}

func TestShareNoStoreMethodClearsRevokedAt(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("share_store.go")
	if err != nil {
		t.Fatal(err)
	}
	if m := regexp.MustCompile(`(?i)revoked_at\s*=\s*NULL`).Find(src); m != nil {
		t.Fatalf("share_store.go sets revoked_at to NULL (%q): revocation is final", m)
	}
}

func TestShareLiveCountIncludesNoExpiryAndExcludesEndedLinks(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		newShareRow(t, st, "alice", 1, nil)                // live, no expiry: counts
		newShareRow(t, st, "alice", 2, shareIn(time.Hour)) // live, dated: counts
		newShareRow(t, st, "alice", 3, shareIn(-time.Hour))
		revoked := newShareRow(t, st, "alice", 4, shareIn(time.Hour))
		if _, err := st.RevokeShare(revoked, shareNow); err != nil {
			t.Fatal(err)
		}
		revokedNoExpiry := newShareRow(t, st, "alice", 5, nil)
		if _, err := st.RevokeShare(revokedNoExpiry, shareNow); err != nil {
			t.Fatal(err)
		}
		newShareRow(t, st, "bob", 1, nil) // another account's link does not count
		n, err := st.CountLiveShares("alice", shareNow)
		if err != nil || n != 2 {
			t.Fatalf("CountLiveShares = %d, %v, want 2 (no-expiry and dated live links; not the expired or revoked ones)", n, err)
		}
		// The count moves with the clock: an hour later the dated link has ended, the no-expiry one has not.
		if n, _ := st.CountLiveShares("alice", shareNow.Add(2*time.Hour)); n != 1 {
			t.Fatalf("two hours later the count is %d, want 1", n)
		}
		// Exactly at the expiry the link is over: the rule is expires_at > now.
		if n, _ := st.CountLiveShares("alice", shareNow.Add(time.Hour)); n != 1 {
			t.Fatalf("at the expiry instant the count is %d, want 1", n)
		}
	})
}

func TestShareRecordOpenCountsViewsAndStampsTheInstant(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		id := newShareRow(t, st, "alice", 1, nil)
		for i := 0; i < 3; i++ {
			if err := st.RecordShareOpen(id, shareNow.Add(time.Duration(i)*time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
		got := mustShare(t, st, id)
		if got.Views != 3 || got.LastOpenedAt == nil || *got.LastOpenedAt != "2026-12-04T12:02:00Z" {
			t.Fatalf("views=%d last=%v", got.Views, got.LastOpenedAt)
		}
	})
}

func TestShareDeleteRefusesALiveLink(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		live := newShareRow(t, st, "alice", 1, nil)
		if _, err := st.DeleteShare(live, shareNow); !errors.Is(err, errShareLive) {
			t.Fatalf("deleting a live link = %v, want errShareLive", err)
		}
		if !shareExists(st, live) {
			t.Fatal("the live link was deleted")
		}
		expired := newShareRow(t, st, "alice", 2, shareIn(-time.Hour))
		if ok, err := st.DeleteShare(expired, shareNow); err != nil || !ok {
			t.Fatalf("deleting an expired link: %v %v", ok, err)
		}
		revoked := newShareRow(t, st, "alice", 3, nil)
		st.RevokeShare(revoked, shareNow)
		if ok, err := st.DeleteShare(revoked, shareNow); err != nil || !ok {
			t.Fatalf("deleting a revoked link: %v %v", ok, err)
		}
		if ok, err := st.DeleteShare(revoked, shareNow); err != nil || ok {
			t.Fatalf("deleting a missing link: %v %v", ok, err)
		}
	})
}

func TestShareBulkRevokeIsAtomic(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		a := newShareRow(t, st, "alice", 1, nil)
		b := newShareRow(t, st, "alice", 2, shareIn(time.Hour))
		// An id with no row changes nothing, whatever its position in the list.
		for _, ids := range [][]int64{{a, b, 999999}, {999999, a, b}} {
			if _, _, err := st.RevokeShares(ids, shareNow); !errors.Is(err, errShareNotFound) {
				t.Fatalf("RevokeShares(%v) = %v, want errShareNotFound", ids, err)
			}
			if mustShare(t, st, a).RevokedAt != nil || mustShare(t, st, b).RevokedAt != nil {
				t.Fatalf("a failed bulk revoke changed rows (%v)", ids)
			}
		}
		// Ended links are skipped and counted; the live ones change; a repeated id counts once.
		ended := newShareRow(t, st, "alice", 3, shareIn(-time.Hour))
		gone := newShareRow(t, st, "alice", 4, nil)
		st.RevokeShare(gone, shareNow)
		changed, skipped, err := st.RevokeShares([]int64{a, b, ended, gone, a}, shareNow)
		if err != nil {
			t.Fatal(err)
		}
		if len(changed) != 2 || skipped != 2 {
			t.Fatalf("changed=%v skipped=%d, want the two live links changed and the two ended ones skipped", changed, skipped)
		}
		if mustShare(t, st, a).RevokedAt == nil || mustShare(t, st, b).RevokedAt == nil {
			t.Fatal("live links were not revoked")
		}
		if mustShare(t, st, ended).RevokedAt != nil {
			t.Fatal("an expired link was revoked by the bulk call; the single revoke is the one that does that")
		}
	})
}

func TestShareBulkDeleteIsAtomic(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		ended1 := newShareRow(t, st, "alice", 1, shareIn(-time.Hour))
		ended2 := newShareRow(t, st, "alice", 2, nil)
		st.RevokeShare(ended2, shareNow)
		live := newShareRow(t, st, "alice", 3, nil)

		if _, err := st.DeleteShares([]int64{ended1, ended2, live}, shareNow); !errors.Is(err, errShareLive) {
			t.Fatalf("a delete containing a live link = %v, want errShareLive", err)
		}
		if _, err := st.DeleteShares([]int64{ended1, ended2, 999999}, shareNow); !errors.Is(err, errShareNotFound) {
			t.Fatalf("a delete containing a missing id = %v, want errShareNotFound", err)
		}
		for _, id := range []int64{ended1, ended2, live} {
			if !shareExists(st, id) {
				t.Fatalf("a failed bulk delete removed link %d", id)
			}
		}
		n, err := st.DeleteShares([]int64{ended1, ended2, ended1}, shareNow)
		if err != nil || n != 2 {
			t.Fatalf("DeleteShares = %d, %v", n, err)
		}
		if shareExists(st, ended1) || shareExists(st, ended2) || !shareExists(st, live) {
			t.Fatal("the wrong rows were deleted")
		}
	})
}

func TestShareRetentionDeletesEndedLinksOnlyAfterTheirRetention(t *testing.T) {
	for _, n := range []int{30, 7} {
		n := n
		t.Run("days"+strconv.Itoa(n), func(t *testing.T) {
			forShareDrivers(t, func(t *testing.T, st *Store) {
				day := 24 * time.Hour
				expiredOld := newShareRow(t, st, "alice", 1, shareIn(-time.Duration(n+1)*day))
				expiredRecent := newShareRow(t, st, "alice", 2, shareIn(-time.Duration(n-1)*day))
				revokedOld := newShareRow(t, st, "alice", 3, shareIn(10*day))
				revokedRecent := newShareRow(t, st, "alice", 4, shareIn(10*day))
				revokedNoExpiryOld := newShareRow(t, st, "alice", 5, nil)
				liveNoExpiry := newShareRow(t, st, "alice", 6, nil)
				liveDated := newShareRow(t, st, "alice", 7, shareIn(day))
				for id, ago := range map[int64]time.Duration{revokedOld: time.Duration(n+1) * day, revokedRecent: time.Duration(n-1) * day, revokedNoExpiryOld: time.Duration(n+1) * day} {
					if _, err := st.RevokeShare(id, shareNow.Add(-ago)); err != nil {
						t.Fatal(err)
					}
				}
				removed, err := st.PurgeEndedShares(n, shareNow)
				if err != nil {
					t.Fatal(err)
				}
				if removed != 3 {
					t.Errorf("removed %d rows, want 3", removed)
				}
				for _, gone := range []int64{expiredOld, revokedOld, revokedNoExpiryOld} {
					if shareExists(st, gone) {
						t.Errorf("link %d ended more than %d days ago and was kept", gone, n)
					}
				}
				for _, kept := range []int64{expiredRecent, revokedRecent, liveNoExpiry, liveDated} {
					if !shareExists(st, kept) {
						t.Errorf("link %d was removed before its retention of %d days", kept, n)
					}
				}
			})
		})
	}
}

func TestShareRetentionRejectsAnUnsetRetention(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		id := newShareRow(t, st, "alice", 1, shareIn(-1000*24*time.Hour))
		if _, err := st.PurgeEndedShares(0, shareNow); err == nil {
			t.Fatal("a zero retention would delete every ended link at once; it must be refused")
		}
		if !shareExists(st, id) {
			t.Fatal("the row was deleted")
		}
	})
}

// The live rule exists twice, in Go (shareLiveAt, which the bulk calls use) and in SQL (shareLiveSQL,
// which the count uses, and its negation shareEndedSQL, which the delete uses). They must agree at the
// boundary and for a clock that carries a fraction of a second: an instant is stored to the second, so
// a link is over from the second it expires in, never later.
func TestShareLiveRuleAgreesBetweenGoAndSQL(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		id := newShareRow(t, st, "erin", 31, shareIn(time.Hour))
		expiry := shareNow.Add(time.Hour)
		for name, at := range map[string]time.Time{
			"a second before":        expiry.Add(-time.Second),
			"at the expiry":          expiry,
			"a fraction before":      expiry.Add(-time.Millisecond),
			"a fraction after":       expiry.Add(time.Millisecond),
			"across a year boundary": time.Date(2027, 1, 1, 0, 0, 0, 500, time.UTC),
		} {
			n, err := st.CountLiveShares("erin", at)
			if err != nil {
				t.Fatal(err)
			}
			if goLive := shareLiveAt(mustShare(t, st, id), at); goLive != (n == 1) {
				t.Errorf("%s: Go says live=%v, SQL counts %d", name, goLive, n)
			}
		}
		// The delete carries the ended rule itself: a link that is live is refused even when the
		// caller's own check is bypassed, which is what a concurrent extension amounts to.
		if _, err := st.DeleteShares([]int64{id}, expiry.Add(-time.Second)); !errors.Is(err, errShareLive) {
			t.Fatalf("deleting a live link: %v, want errShareLive", err)
		}
		if n, err := st.DeleteShares([]int64{id}, expiry); err != nil || n != 1 {
			t.Fatalf("deleting at the expiry: n=%d err=%v", n, err)
		}
	})
}
