package app

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
)

// The share policy values on the OU tree (ADR 0049): share_allowed and share_max_days, resolved with
// the nearest explicit value, read strictly, and never broader than what is stored.

func setSharePolicy(t *testing.T, st *Store, ou int64, allowed, maxDays any) {
	t.Helper()
	mustExec(t, st, `UPDATE user_groups SET share_allowed=?,share_max_days=? WHERE id=?`, allowed, maxDays, ou)
}

func resolveShare(t *testing.T, st *Store, ou int64) ouResolvedPolicies {
	t.Helper()
	snap, err := st.loadOUPolicySnapshotFrom(st.db)
	if err != nil {
		t.Fatal(err)
	}
	p, err := snap.resolve(ou)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestShareZeroIsNeverNoLimit(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	ou := seedOU(t, st, 0, nil)
	for _, c := range []struct {
		stored any
		want   int
	}{
		{0, 1},       // a zero is invalid, and it must not be read as "no limit"
		{-1, -1},     // the only spelling of no limit
		{-2, 1},      // anything else below -1 is corrupt
		{-1000, 1},   //
		{1, 1},       //
		{7, 7},       //
		{3650, 3650}, // the top of the range
		{3651, 1},    //
		{5000, 1},    // above the range
	} {
		setSharePolicy(t, st, ou, 1, c.stored)
		p := resolveShare(t, st, ou)
		if p.ShareMaxDays.Effective != c.want {
			t.Errorf("stored share_max_days %v resolves to %d, want %d", c.stored, p.ShareMaxDays.Effective, c.want)
		}
		if p.ShareMaxDays.Own == nil || *p.ShareMaxDays.Own != c.want {
			t.Errorf("stored %v: own = %v, want %d", c.stored, p.ShareMaxDays.Own, c.want)
		}
	}
}

func TestShareAllowedIsTrueOnlyForExactlyOne(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	ou := seedOU(t, st, 0, nil)
	for _, c := range []struct {
		stored any
		want   bool
	}{{1, true}, {0, false}, {2, false}, {-1, false}, {100, false}} {
		setSharePolicy(t, st, ou, c.stored, 7)
		if got := resolveShare(t, st, ou).ShareAllowed.Effective; got != c.want {
			t.Errorf("stored share_allowed %v resolves to %v, want %v (only exactly 1 allows)", c.stored, got, c.want)
		}
	}
	// The row reader is strict on its own: a non-NULL value other than 1 is "not allowed", never nil.
	if v := ouShareAllowed(sql.NullInt64{Int64: 2, Valid: true}); v == nil || *v {
		t.Errorf("ouShareAllowed(2) = %v", v)
	}
	if v := ouShareAllowed(sql.NullInt64{}); v != nil {
		t.Errorf("ouShareAllowed(NULL) = %v, want nil (inherit)", v)
	}
}

func TestShareResolverBaselinesAreNotAllowedAndSevenDays(t *testing.T) {
	t.Parallel()
	snap := ouPolicySnapshot{}
	got := nearestShareMaxDays(nil, snap.values)
	if got.Effective != 7 {
		t.Fatalf("an empty chain resolves to %d days, want 7", got.Effective)
	}
	if normalizeShareMaxDays(0) != 1 || normalizeShareMaxDays(-1) != -1 || normalizeShareMaxDays(3650) != 3650 || normalizeShareMaxDays(3651) != 1 || normalizeShareMaxDays(-7) != 1 {
		t.Fatal("normalizeShareMaxDays must read 0, below -1 and above 3650 as 1 and keep -1 and 1..3650")
	}
	// A tree with no explicit value anywhere (an OU the ensure function has not reached) is not allowed, 7 days.
	st := newTestStore(t)
	ou := seedOU(t, st, 0, nil)
	p := resolveShare(t, st, ou)
	if p.ShareAllowed.Effective || p.ShareMaxDays.Effective != 7 || p.ShareAllowed.Own != nil || p.ShareMaxDays.Own != nil {
		t.Fatalf("unset OU resolves to %v / %d (own %v / %v)", p.ShareAllowed.Effective, p.ShareMaxDays.Effective, p.ShareAllowed.Own, p.ShareMaxDays.Own)
	}
}

func TestShareDefaultOUCarriesTheBaseline(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	def := st.DefaultGroupID()
	p := resolveShare(t, st, def)
	if p.ShareAllowed.Effective || p.ShareMaxDays.Effective != 7 {
		t.Fatalf("Default OU resolves to %v / %d, want false / 7", p.ShareAllowed.Effective, p.ShareMaxDays.Effective)
	}
	if p.ShareAllowed.Own == nil || p.ShareMaxDays.Own == nil {
		t.Fatal("the Default OU still has NULL share columns: it is the root of inheritance and must not inherit")
	}
}

func TestShareDefaultOUIsNormalisedButNeverOverwritten(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	def := st.DefaultGroupID()
	setSharePolicy(t, st, def, nil, nil)
	if err := st.EnsureDefaultSharePolicy(); err != nil {
		t.Fatal(err)
	}
	if a, d := scalar[int](t, st, `SELECT share_allowed FROM user_groups WHERE id=?`, def), scalar[int](t, st, `SELECT share_max_days FROM user_groups WHERE id=?`, def); a != 0 || d != 7 {
		t.Fatalf("Default OU = %d / %d, want 0 / 7", a, d)
	}
	// Each NULL is filled on its own, and an administrator's decision is kept.
	setSharePolicy(t, st, def, 1, nil)
	if err := st.EnsureDefaultSharePolicy(); err != nil {
		t.Fatal(err)
	}
	if a, d := scalar[int](t, st, `SELECT share_allowed FROM user_groups WHERE id=?`, def), scalar[int](t, st, `SELECT share_max_days FROM user_groups WHERE id=?`, def); a != 1 || d != 7 {
		t.Fatalf("Default OU = %d / %d after a partial fill, want 1 / 7", a, d)
	}
	setSharePolicy(t, st, def, 1, -1)
	if err := st.EnsureDefaultSharePolicy(); err != nil {
		t.Fatal(err)
	}
	if d := scalar[int](t, st, `SELECT share_max_days FROM user_groups WHERE id=?`, def); d != -1 {
		t.Fatalf("a second call overwrote the decision: %d", d)
	}
	// Only the Default OU is touched.
	other := seedOU(t, st, 0, nil)
	if err := st.EnsureDefaultSharePolicy(); err != nil {
		t.Fatal(err)
	}
	var a, d sql.NullInt64
	if err := st.queryRow(`SELECT share_allowed,share_max_days FROM user_groups WHERE id=?`, other).Scan(&a, &d); err != nil {
		t.Fatal(err)
	}
	if a.Valid || d.Valid {
		t.Fatalf("a non-default OU was given a value: %v %v", a, d)
	}
}

func TestShareDefaultOUIsNormalisedAtBoot(t *testing.T) {
	t.Parallel()
	path := fileStore(t, "share-boot.db")
	st, err := OpenStore("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	def := st.DefaultGroupID()
	setSharePolicy(t, st, def, nil, nil)
	st.Close()
	st, err = OpenStore("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if a, d := scalar[int](t, st, `SELECT share_allowed FROM user_groups WHERE id=?`, def), scalar[int](t, st, `SELECT share_max_days FROM user_groups WHERE id=?`, def); a != 0 || d != 7 {
		t.Fatalf("boot left the Default OU at %d / %d, want 0 / 7", a, d)
	}
}

func TestShareInheritsFromTheNearestExplicitAncestor(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	parent := seedOU(t, st, 0, nil)
	child := seedOU(t, st, parent, nil)
	grand := seedOU(t, st, child, nil)
	setSharePolicy(t, st, parent, 1, 30)
	p := resolveShare(t, st, grand)
	if !p.ShareAllowed.Effective || p.ShareMaxDays.Effective != 30 {
		t.Fatalf("grandchild = %v / %d, want the parent's true / 30", p.ShareAllowed.Effective, p.ShareMaxDays.Effective)
	}
	if p.ShareMaxDays.SourceOU != parent || !p.ShareMaxDays.Inherited || p.ShareMaxDays.Own != nil {
		t.Fatalf("source = %+v", p.ShareMaxDays)
	}
	// The nearest explicit value wins, and the two columns resolve independently.
	setSharePolicy(t, st, child, nil, -1)
	p = resolveShare(t, st, grand)
	if !p.ShareAllowed.Effective || p.ShareAllowed.SourceOU != parent || p.ShareMaxDays.Effective != -1 || p.ShareMaxDays.SourceOU != child {
		t.Fatalf("grandchild = %+v / %+v", p.ShareAllowed, p.ShareMaxDays)
	}
	setSharePolicy(t, st, grand, 0, nil)
	if p = resolveShare(t, st, grand); p.ShareAllowed.Effective {
		t.Fatal("an explicit 0 on the leaf must win over an allowing ancestor")
	}
}

func TestShareAChildMayBeAllowedWhileItsParentIsNot(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	parent := seedOU(t, st, 0, nil)
	child := seedOU(t, st, parent, nil)
	setSharePolicy(t, st, parent, 0, 7)
	setSharePolicy(t, st, child, 1, nil)
	if resolveShare(t, st, parent).ShareAllowed.Effective {
		t.Error("the parent must stay not allowed")
	}
	if !resolveShare(t, st, child).ShareAllowed.Effective {
		t.Error("sharing is not sticky: a child that allows it is allowed although its parent is not")
	}
}

func TestShareResolvedPolicyUsesTheDocumentedJSONNames(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	raw, err := json.Marshal(resolveShare(t, st, st.DefaultGroupID()))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"share_allowed"`, `"share_max_days"`} {
		if !strings.Contains(string(raw), k) {
			t.Errorf("resolved policies lack %s: %s", k, raw)
		}
	}
}

func TestShareAccountAndTreeQueryReadsTheSameColumns(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	ou := seedOU(t, st, 0, nil)
	setSharePolicy(t, st, ou, 1, 14)
	mustExec(t, st, `INSERT INTO users(username,password_hash,role,group_id) VALUES('rita','x','user',?)`, ou)
	sub, snap, err := st.loadOUPolicySubject("rita")
	if err != nil {
		t.Fatal(err)
	}
	p, err := snap.resolve(sub.EffectiveOU)
	if err != nil {
		t.Fatal(err)
	}
	if !p.ShareAllowed.Effective || p.ShareMaxDays.Effective != 14 {
		t.Fatalf("the account-and-tree query resolved %v / %d, want true / 14", p.ShareAllowed.Effective, p.ShareMaxDays.Effective)
	}
}
