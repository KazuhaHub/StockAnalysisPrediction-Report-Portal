package app

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/config"
)

// The passcode of a link is a convenience gate, not a credential (ADR 0049, amendment): whoever may manage
// the link can read it back. It is stored sealed under the keyring next to the bcrypt hash the visitor's
// check still uses; the link's token stays hash-only.

func (e *shareEnv) sealedOf(id int64) *string {
	e.t.Helper()
	var v sql.NullString
	if err := e.s.st.queryRow(`SELECT passcode_sealed FROM shares WHERE id=?`, id).Scan(&v); err != nil {
		e.t.Fatal(err)
	}
	return nullPtr(v)
}

func (e *shareEnv) revealed(user, path string) string {
	e.t.Helper()
	w := e.do(user, "GET", path, "")
	wantStatus(e.t, w, 200, "")
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		e.t.Errorf("Cache-Control = %q, want no-store: the response carries a passcode", cc)
	}
	p, _ := decodeBody(e.t, w)["passcode"].(string)
	return p
}

func TestShareCreateSealsThePasscodeAndTheOwnerCanReadItBack(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("sealed", ""), 7, "correct horse")
	sealed := e.sealedOf(made.ID)
	if sealed == nil || strings.Contains(*sealed, "correct horse") || !strings.HasPrefix(*sealed, sealPrefix) {
		t.Fatalf("stored value = %v, want a sealed box that does not contain the passcode", sealed)
	}
	// The seal is bound to the row, so it opens only as that row's passcode.
	if got, err := e.s.openSecret("share:"+itoa64(made.ID), "passcode", *sealed); err != nil || got != "correct horse" {
		t.Fatalf("open = %q, %v", got, err)
	}
	if got := e.revealed("alice", fmt.Sprintf("/api/shares/%d/passcode", made.ID)); got != "correct horse" {
		t.Errorf("owner reads %q", got)
	}
	// The visitor's check is still the hash.
	if sh := e.share(made.ID); sh.PasscodeHash == nil {
		t.Fatal("the hash was dropped")
	}
	wantStatus(t, e.open(made.Token, "wrong-passcode", ""), 401, "passcode_invalid")
	wantStatus(t, e.open(made.Token, "correct horse", ""), 200, "")
}

func TestShareRevealIsOwnerOnlyAndAdminHasItsOwnRoute(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("who", ""), 7, "sesame-seed")
	own := fmt.Sprintf("/api/shares/%d/passcode", made.ID)
	adm := fmt.Sprintf("/api/admin/shares/%d/passcode", made.ID)
	wantStatus(t, e.do("", "GET", own, ""), 401, "")
	// Another reader gets the answer a missing link gets.
	wantStatus(t, e.do("bob", "GET", own, ""), 404, "not_found")
	wantStatus(t, e.do("alice", "GET", adm, ""), 403, "")
	wantStatus(t, e.do("", "GET", adm, ""), 401, "")
	if got := e.revealed("admin", adm); got != "sesame-seed" {
		t.Errorf("admin reads %q", got)
	}
	wantStatus(t, e.do("admin", "GET", "/api/admin/shares/999999/passcode", ""), 404, "not_found")
}

func TestShareRevealAnswersForLinksWithoutAReadablePasscode(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("states", "")
	none := e.create("alice", rid, 7, "")
	wantStatus(t, e.do("alice", "GET", fmt.Sprintf("/api/shares/%d/passcode", none.ID), ""), 409, "share_no_passcode")
	// A link made before step 0028 has a hash and no sealed value.
	legacy := e.seed("alice", rid, nil, "old-passcode")
	if e.sealedOf(legacy.ID) != nil {
		t.Fatal("the fixture has a sealed value")
	}
	w := e.do("alice", "GET", fmt.Sprintf("/api/shares/%d/passcode", legacy.ID), "")
	wantStatus(t, w, 409, "passcode_unrecoverable")
	if strings.Contains(w.Body.String(), "old-passcode") {
		t.Errorf("the refusal carries the passcode: %s", w.Body.String())
	}
	// A sealed value moved from another row does not open: the seal is bound to its row.
	other := e.create("alice", rid, 7, "other-passcode")
	mustExec(t, e.s.st, `UPDATE shares SET passcode_sealed=(SELECT passcode_sealed FROM shares WHERE id=?) WHERE id=?`, other.ID, legacy.ID)
	wantStatus(t, e.do("alice", "GET", fmt.Sprintf("/api/shares/%d/passcode", legacy.ID), ""), 409, "passcode_unrecoverable")
	// A revoked link is final, and editing it is refused the same way.
	wantStatus(t, e.do("alice", "POST", fmt.Sprintf("/api/shares/%d/revoke", other.ID), ""), 200, "")
	wantStatus(t, e.do("alice", "GET", fmt.Sprintf("/api/shares/%d/passcode", other.ID), ""), 409, "share_revoked")
}

func TestShareRevealFollowsTheAuthorizationOfAnEdit(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("authz", ""), 7, "sesame-seed")
	path := fmt.Sprintf("/api/shares/%d/passcode", made.ID)
	e.setUnit(0, 30) // sharing switched off for the unit
	wantStatus(t, e.do("alice", "GET", path, ""), 403, "share_disabled")
	e.setUnit(1, 30)
	if got := e.revealed("alice", path); got != "sesame-seed" {
		t.Errorf("after sharing is back on: %q", got)
	}
}

func TestShareEditReplacesAndClearsTheSealedPasscode(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("edit", ""), 7, "first-passcode")
	path := fmt.Sprintf("/api/shares/%d", made.ID)
	reveal := path + "/passcode"
	wantStatus(t, e.do("alice", "PATCH", path, `{"passcode":"second-passcode"}`), 200, "")
	if got := e.revealed("alice", reveal); got != "second-passcode" {
		t.Errorf("after a replace the owner reads %q", got)
	}
	// An administrator's edit seals too.
	wantStatus(t, e.do("admin", "PATCH", fmt.Sprintf("/api/admin/shares/%d", made.ID), `{"passcode":"third-passcode"}`), 200, "")
	if got := e.revealed("admin", fmt.Sprintf("/api/admin/shares/%d/passcode", made.ID)); got != "third-passcode" {
		t.Errorf("after an admin replace: %q", got)
	}
	// A passcode set on a link that had none is readable as well.
	bare := e.create("alice", e.report("bare", ""), 7, "")
	wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", bare.ID), `{"passcode":"fresh-passcode"}`), 200, "")
	if got := e.revealed("alice", fmt.Sprintf("/api/shares/%d/passcode", bare.ID)); got != "fresh-passcode" {
		t.Errorf("a passcode set later reads %q", got)
	}
	// Replacing the passcode of a link made before step 0028 makes it readable.
	legacy := e.seed("alice", e.report("legacy", ""), nil, "old-passcode")
	wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", legacy.ID), `{"passcode":"newer-passcode"}`), 200, "")
	if got := e.revealed("alice", fmt.Sprintf("/api/shares/%d/passcode", legacy.ID)); got != "newer-passcode" {
		t.Errorf("a replaced legacy passcode reads %q", got)
	}
	// Clearing drops both columns.
	wantStatus(t, e.do("alice", "PATCH", path, `{"passcode":null}`), 200, "")
	if sh := e.share(made.ID); sh.PasscodeHash != nil || e.sealedOf(made.ID) != nil {
		t.Fatalf("clear left a hash (%v) or a sealed value (%v)", sh.PasscodeHash, e.sealedOf(made.ID))
	}
	wantStatus(t, e.do("alice", "GET", reveal, ""), 409, "share_no_passcode")
	// An edit that does not touch the passcode keeps the sealed value.
	keep := e.create("alice", e.report("keep", ""), 7, "kept-passcode")
	wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", keep.ID), `{"days":3}`), 200, "")
	if got := e.revealed("alice", fmt.Sprintf("/api/shares/%d/passcode", keep.ID)); got != "kept-passcode" {
		t.Errorf("an expiry edit changed the passcode to %q", got)
	}
}

func TestShareRevealIsAuditedAndNeverWritesThePasscode(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("audit", ""), 7, "audited-passcode")
	e.revealed("alice", fmt.Sprintf("/api/shares/%d/passcode", made.ID))
	e.revealed("admin", fmt.Sprintf("/api/admin/shares/%d/passcode", made.ID))
	rows := e.audited(AuditShareReveal, made.ID)
	if len(rows) != 2 {
		t.Fatalf("%d reveal rows, want 2", len(rows))
	}
	// Newest first: the administrator's, then the owner's.
	if rows[0].Actor != "admin" || !strings.Contains(rows[0].Detail, `"by":"admin"`) || rows[1].Actor != "alice" || !strings.Contains(rows[1].Detail, `"by":"owner"`) {
		t.Errorf("rows = %+v", rows)
	}
	all, _ := e.s.st.ListAudit(AuditFilter{Limit: 1000})
	for _, a := range all {
		if strings.Contains(a.Detail, "audited-passcode") {
			t.Errorf("audit row %s carries the passcode: %s", a.Action, a.Detail)
		}
	}
	// A refused reveal reads nothing and writes nothing.
	n := len(e.auditRows(AuditShareReveal))
	e.do("bob", "GET", fmt.Sprintf("/api/shares/%d/passcode", made.ID), "")
	if len(e.auditRows(AuditShareReveal)) != n {
		t.Error("a refused reveal wrote an audit row")
	}
}

func TestShareListsNeverCarryThePasscode(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("lists", ""), 7, "listed-passcode")
	id := fmt.Sprint(made.ID)
	for name, raw := range map[string]string{
		"reader list":   e.do("alice", "GET", "/api/shares", "").Body.String(),
		"admin list":    e.do("admin", "GET", "/api/admin/shares", "").Body.String(),
		"admin detail":  e.do("admin", "GET", "/api/admin/shares/"+id, "").Body.String(),
		"admin history": e.do("admin", "GET", "/api/admin/shares/"+id+"/history", "").Body.String(),
		"reader edit":   e.do("alice", "PATCH", "/api/shares/"+id, `{"days":3}`).Body.String(),
	} {
		if strings.Contains(raw, "listed-passcode") || strings.Contains(raw, sealPrefix) || strings.Contains(raw, "passcode_sealed") {
			t.Errorf("%s leaks the passcode or its seal: %s", name, raw)
		}
	}
}

// Without a usable key a passcode cannot be sealed. The request fails, as every other caller of sealSecret
// does, rather than storing a hash alone: a link whose passcode its owner can never read back is the
// state this feature exists to end, and it would not say so.
func TestShareWithoutAKeyringRefusesAPasscodeAndWritesNothing(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("nokey", "")
	existing := e.seed("alice", rid, e.in(24*time.Hour), "existing-passcode") // nothing has sealed yet
	e.s.cfg = &config.Config{}                                                // no secret_key
	raw := fmt.Sprintf(`{"report_id":%d,"days":3,"passcode":"brand-new-pass"}`, rid)
	wantStatus(t, e.do("alice", "POST", "/api/shares", raw), 500, "")
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM shares`); n != 1 {
		t.Fatalf("%d links, want only the one seeded: a failed seal must not leave a row", n)
	}
	before := *e.share(existing.ID).PasscodeHash
	wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", existing.ID), `{"passcode":"changed-passcode"}`), 500, "")
	wantStatus(t, e.do("admin", "PATCH", fmt.Sprintf("/api/admin/shares/%d", existing.ID), `{"passcode":"changed-passcode"}`), 500, "")
	if *e.share(existing.ID).PasscodeHash != before {
		t.Error("a failed edit changed the hash")
	}
	// Links without a passcode do not need a key.
	raw = fmt.Sprintf(`{"report_id":%d,"days":3}`, rid)
	wantStatus(t, e.do("alice", "POST", "/api/shares", raw), 201, "")
	// Clearing needs none either.
	wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", existing.ID), `{"passcode":null}`), 200, "")
}

func TestShareStoreCreateRollsBackWhenTheSealFails(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	_, hash, _ := newShareToken()
	_, err := e.s.st.CreateShare(NewShare{TokenHash: hash, ResourceType: ShareResourceReport, ResourceID: 1, CreatedBy: "alice",
		PasscodeHash: "$2a$12$" + strings.Repeat("p", 53), SealPasscode: func(int64) (string, error) { return "", fmt.Errorf("no key") }}, e.now())
	if err == nil {
		t.Fatal("a failed seal created the link")
	}
	if n := scalar[int](t, e.s.st, `SELECT COUNT(*) FROM shares`); n != 0 {
		t.Fatalf("%d rows after a failed seal", n)
	}
}

// Creating a link with a passcode on a server whose data key has never been loaded must not touch the
// keyring from inside the insert's transaction: on a single-connection pool that deadlocks, and every
// later caller of dek then blocks behind the once. The request is guarded by a timeout so a regression
// fails the test instead of hanging the suite.
func TestShareCreateWithAColdKeyCacheDoesNotDeadlock(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t) // builds no key: nothing has sealed yet
	e.s.st.db.SetMaxOpenConns(1)
	rid := e.report("cold", "")
	body := fmt.Sprintf(`{"report_id":%d,"days":3,"passcode":"cold-cache-pass"}`, rid)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- e.do("alice", "POST", "/api/shares", body) }()
	select {
	case w := <-done:
		wantStatus(t, w, 201, "")
		id := int64(decodeBody(t, w)["id"].(float64))
		if got := e.revealed("alice", fmt.Sprintf("/api/shares/%d/passcode", id)); got != "cold-cache-pass" {
			t.Errorf("revealed %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("create with a passcode hung on a cold key cache")
	}
}

func TestShareRevealOfAnExpiredLinkIsAllowedForOwnerAndAdmin(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	made := e.create("alice", e.report("expired", ""), 1, "still-readable")
	e.advance(48 * time.Hour)
	if shareLiveAt(e.share(made.ID), e.now()) {
		t.Fatal("the link is still live")
	}
	// Extending an expired link is still possible, so its passcode is still the manager's to read.
	if got := e.revealed("alice", fmt.Sprintf("/api/shares/%d/passcode", made.ID)); got != "still-readable" {
		t.Errorf("owner reads %q", got)
	}
	if got := e.revealed("admin", fmt.Sprintf("/api/admin/shares/%d/passcode", made.ID)); got != "still-readable" {
		t.Errorf("admin reads %q", got)
	}
}

func TestShareRevealOfAWithdrawnLinkIsNotFoundForTheOwner(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	hidden := e.report("hidden", "ext")
	// The reader is restricted to the versions granted to them; losing the grant withdraws the link. An
	// unrestricted reader would still read the report, which is why the grant has to be the only way in.
	e.grantExternal("alice", "ext")
	made := e.create("alice", hidden, 7, "withdrawn-pass")
	if got := e.revealed("alice", fmt.Sprintf("/api/shares/%d/passcode", made.ID)); got != "withdrawn-pass" {
		t.Fatalf("before the grant is revoked the owner reads %q", got)
	}
	e.s.st.SetVersionGrants("ext", nil) // alice may no longer read the report
	wantStatus(t, e.do("alice", "GET", fmt.Sprintf("/api/shares/%d/passcode", made.ID), ""), 404, "not_found")
}

func TestShareRevokeClearsTheSealedPasscode(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("revoke-seal", "")
	one := e.create("alice", rid, 7, "one-passcode")
	two := e.create("alice", rid, 7, "two-passcode")
	three := e.create("alice", rid, 7, "three-passcode")
	for _, id := range []int64{one.ID, two.ID, three.ID} {
		if e.sealedOf(id) == nil {
			t.Fatalf("link %d was not sealed", id)
		}
	}
	wantStatus(t, e.do("alice", "POST", fmt.Sprintf("/api/shares/%d/revoke", one.ID), ""), 200, "")
	if e.sealedOf(one.ID) != nil {
		t.Error("RevokeShare left the sealed passcode")
	}
	if _, _, err := e.s.st.RevokeShares([]int64{two.ID}, e.now()); err != nil {
		t.Fatal(err)
	}
	if e.sealedOf(two.ID) != nil {
		t.Error("RevokeShares left the sealed passcode")
	}
	if e.sealedOf(three.ID) == nil {
		t.Error("a link that was not revoked lost its sealed passcode")
	}
	// The hash stays: the visitor's refusal is unchanged, and the link is simply final.
	if e.share(one.ID).PasscodeHash == nil {
		t.Error("revoke dropped the hash")
	}
	wantStatus(t, e.do("alice", "GET", fmt.Sprintf("/api/shares/%d/passcode", one.ID), ""), 409, "share_revoked")
	// The store read filters on revoked_at itself.
	if _, _, err := e.s.st.SharePasscodeSealed(one.ID); !errors.Is(err, errShareNotFound) {
		t.Errorf("SharePasscodeSealed on a revoked link = %v, want errShareNotFound", err)
	}
}

func TestShareCreateWithASealWorksOnBothDrivers(t *testing.T) {
	forShareEnvs(t, func(t *testing.T, e *shareEnv) {
		made := e.create("alice", e.report("drivers", ""), 7, "driver-passcode")
		if e.sealedOf(made.ID) == nil {
			t.Fatal("the passcode was not sealed")
		}
		if got := e.revealed("alice", fmt.Sprintf("/api/shares/%d/passcode", made.ID)); got != "driver-passcode" {
			t.Errorf("revealed %q", got)
		}
		wantStatus(t, e.do("alice", "POST", fmt.Sprintf("/api/shares/%d/revoke", made.ID), ""), 200, "")
		if e.sealedOf(made.ID) != nil {
			t.Error("revoke left the seal")
		}
	})
}
