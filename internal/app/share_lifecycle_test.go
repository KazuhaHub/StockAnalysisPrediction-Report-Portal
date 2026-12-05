package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"testing"
	"time"
)

// What happens to share rows when the thing they name goes away or the database is restored
// (ADR 0049: account deletion, report deletion on both paths, restore).

func seedShareReport(t *testing.T, st *Store, title string) int64 {
	t.Helper()
	id, _, err := st.UpsertReport(Rep{Symbol: "600519", Name: "N", Date: "2026-12-01", RType: "note", Kind: "alpha", Title: title, MD: "# body", Version: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestShareDeletingAnAccountRemovesItsLinksAndARecreatedAccountHasNone(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		mk := func(name string) {
			if err := st.UpsertUser(User{Username: name, PasswordHash: "x", Role: "user", Active: true}); err != nil {
				t.Fatal(err)
			}
		}
		mk("alice")
		mk("bob")
		a1 := newShareRow(t, st, "alice", 1, nil)
		a2 := newShareRow(t, st, "alice", 2, shareIn(time.Hour))
		b1 := newShareRow(t, st, "bob", 1, nil)
		if err := st.DeleteUser("alice"); err != nil {
			t.Fatal(err)
		}
		if shareExists(st, a1) || shareExists(st, a2) {
			t.Fatal("the deleted account's links survive")
		}
		if !shareExists(st, b1) {
			t.Fatal("another account's link was removed")
		}
		mk("alice")
		if got, err := st.SharesByCreator("alice"); err != nil || len(got) != 0 {
			t.Fatalf("a recreated account of the same name has %d links (%v)", len(got), err)
		}
	})
}

func TestShareDeletingAReportRemovesItsLinksOnBothPaths(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		viaDelete := seedShareReport(t, st, "one")
		viaChunk := seedShareReport(t, st, "two")
		kept := seedShareReport(t, st, "three")
		sDelete := newShareRow(t, st, "alice", viaDelete, nil)
		sChunk := newShareRow(t, st, "alice", viaChunk, shareIn(time.Hour))
		sKept := newShareRow(t, st, "alice", kept, nil)

		if n, err := st.DeleteReport(viaDelete); err != nil || n != 1 {
			t.Fatalf("DeleteReport: %d %v", n, err)
		}
		if shareExists(st, sDelete) {
			t.Fatal("DeleteReport left the report's link behind")
		}

		var sent sql.NullString
		if err := st.queryRow(`SELECT sent_at FROM reports WHERE id=?`, viaChunk).Scan(&sent); err != nil {
			t.Fatal(err)
		}
		if n, err := st.deleteReportChunk([]reportKey{{id: viaChunk, sent: sent.String}}); err != nil || n != 1 {
			t.Fatalf("deleteReportChunk: %d %v", n, err)
		}
		if shareExists(st, sChunk) {
			t.Fatal("the cleanup path left the report's link behind")
		}
		if !shareExists(st, sKept) {
			t.Fatal("another report's link was removed")
		}
		// A chunk entry whose report was re-ingested (sent_at moved) deletes nothing, links included.
		if n, err := st.deleteReportChunk([]reportKey{{id: kept, sent: "not-the-stored-instant"}}); err != nil || n != 0 {
			t.Fatalf("a stale chunk entry deleted %d reports (%v)", n, err)
		}
		if !shareExists(st, sKept) {
			t.Fatal("a stale chunk entry removed a link of a report that still exists")
		}
	})
}

// shareRevokeAudits returns the share.revoke audit rows keyed by target id.
func shareRevokeAudits(t *testing.T, st *Store) map[string][]AuditEntry {
	t.Helper()
	rows, err := st.query(`SELECT at,actor,action,target_type,target_id,detail FROM audit_log WHERE action=?`, shareRevokeAction)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string][]AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.At, &e.Actor, &e.Action, &e.TargetType, &e.TargetID, &e.Detail); err != nil {
			t.Fatal(err)
		}
		out[e.TargetID] = append(out[e.TargetID], e)
	}
	return out
}

func TestShareRestoreRevokesEveryUnrevokedLinkAndAuditsEachOne(t *testing.T) {
	forShareDrivers(t, func(t *testing.T, st *Store) {
		now := time.Now().UTC()
		live := newShareRow(t, st, "alice", 1, nil)
		dated := newShareRow(t, st, "alice", 2, ptrTime(now.Add(48*time.Hour)))
		expired := newShareRow(t, st, "bob", 3, ptrTime(now.Add(-48*time.Hour))) // expired, never revoked: it could be extended
		revoked := newShareRow(t, st, "bob", 4, nil)
		if _, err := st.RevokeShare(revoked, now.Add(-72*time.Hour)); err != nil {
			t.Fatal(err)
		}
		before := *mustShare(t, st, revoked).RevokedAt

		dump := dumpOf(t, st)
		if _, err := st.restoreFrom(bytes.NewReader(dump), true); err != nil {
			t.Fatal(err)
		}

		for _, id := range []int64{live, dated, expired} {
			if mustShare(t, st, id).RevokedAt == nil {
				t.Errorf("link %d survived the restore unrevoked", id)
			}
			if n, _ := st.CountLiveShares(mustShare(t, st, id).CreatedBy, now); n != 0 {
				t.Errorf("the restore left a live link for %s", mustShare(t, st, id).CreatedBy)
			}
		}
		if got := *mustShare(t, st, revoked).RevokedAt; got != before {
			t.Errorf("an already revoked link's revoked_at moved from %s to %s", before, got)
		}
		audits := shareRevokeAudits(t, st)
		for _, id := range []int64{live, dated, expired} {
			rows := audits[shareIDText(id)]
			if len(rows) != 1 {
				t.Fatalf("link %d has %d share.revoke audit rows, want exactly 1", id, len(rows))
			}
			var d map[string]any
			if err := json.Unmarshal([]byte(rows[0].Detail), &d); err != nil || d["by"] != "restore" || len(d) != 1 {
				t.Errorf("link %d audit detail = %s, want {\"by\":\"restore\"}", id, rows[0].Detail)
			}
			if rows[0].TargetType != "share" {
				t.Errorf("target type = %q, want share", rows[0].TargetType)
			}
		}
		if len(audits[shareIDText(revoked)]) != 0 {
			t.Error("an already revoked link was audited again")
		}
		if len(audits) != 3 {
			t.Errorf("%d links audited, want 3", len(audits))
		}
	})
}

func ptrTime(t time.Time) *time.Time { return &t }

func shareIDText(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestShareBootRevokesNothing(t *testing.T) {
	t.Parallel()
	path := fileStore(t, "share-noboot-revoke.db")
	st, err := OpenStore("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	live := newShareRow(t, st, "alice", 1, nil)
	dated := newShareRow(t, st, "alice", 2, ptrTime(time.Now().Add(time.Hour)))
	expired := newShareRow(t, st, "alice", 3, ptrTime(time.Now().Add(-time.Hour)))
	st.Close()
	st, err = OpenStore("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, id := range []int64{live, dated, expired} {
		if mustShare(t, st, id).RevokedAt != nil {
			t.Errorf("link %d was revoked by a plain boot", id)
		}
	}
	if n := len(shareRevokeAudits(t, st)); n != 0 {
		t.Errorf("a plain boot wrote %d share.revoke audit rows", n)
	}
}

func TestShareRevokeAuditActionIsTheDocumentedString(t *testing.T) {
	t.Parallel()
	if shareRevokeAction != "share.revoke" {
		t.Errorf("audit action %q, want share.revoke", shareRevokeAction)
	}
}
