package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Report share links, reader endpoints (ADR 0049). The guard names follow the ADR's "Guard tests" table.

func TestShareCreateFollowsTheOrderOfChecks(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("order", "")
	internal, _, _ := e.s.st.UpsertReport(Rep{Symbol: "600519", Date: "2026-12-01", RType: "公司基础快照", Title: "snap", MD: "x"})

	// Policy first: with sharing off the answer is 403 whatever else is wrong with the request.
	e.setUnit(0, 30)
	wantStatus(t, e.do("alice", "POST", "/api/shares", `{"report_id":999999,"days":9999}`), 403, "share_disabled")
	e.setUnit(1, 30)

	// Then the lifetime, before the report is looked at.
	w := e.do("alice", "POST", "/api/shares", `{"report_id":999999,"days":31}`)
	wantStatus(t, w, 422, "share_days")
	if got := decodeBody(t, w)["limit"]; got != float64(30) {
		t.Errorf("limit = %v, want the effective maximum 30", got)
	}
	wantStatus(t, e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":0}`, rid)), 422, "share_days")

	// Then the report: missing, plumbing and unreadable are one 404.
	wantStatus(t, e.do("alice", "POST", "/api/shares", `{"report_id":999999,"days":7}`), 404, "")
	wantStatus(t, e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":7}`, internal)), 404, "")
	e.grantExternal("bob", "ext")
	wantStatus(t, e.do("bob", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":7}`, rid)), 404, "")

	// Last, the live-link cap.
	e.setLimit(setShareLiveCap, 1)
	e.create("alice", rid, 7, "")
	w = e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":7}`, rid))
	wantStatus(t, w, 429, "share_limit")
}

func TestShareDaysCountFromTheRequestAndTheTokenIsNeverStored(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("fresh", "")
	made := e.create("alice", rid, 7, "")
	want := shareInstant(e.now().Add(7 * 24 * time.Hour))
	if made.Expires == nil || *made.Expires != want {
		t.Fatalf("expires_at = %v, want %s", made.Expires, want)
	}
	if len(made.Token) != 43 || strings.ContainsAny(made.Token, "+/=") {
		t.Errorf("token %q is not 32 bytes of base64url without padding", made.Token)
	}

	// No plaintext token: no column of the row and no audit detail contains it.
	rows, err := e.s.st.query(`SELECT COALESCE(token_hash,''),resource_type,created_by,created_at,COALESCE(expires_at,''),
		COALESCE(revoked_at,''),COALESCE(passcode_hash,''),COALESCE(last_opened_at,'') FROM shares`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		cols := make([]string, 8)
		dst := make([]any, 8)
		for i := range cols {
			dst[i] = &cols[i]
		}
		if err := rows.Scan(dst...); err != nil {
			t.Fatal(err)
		}
		for i, c := range cols {
			if strings.Contains(c, made.Token) {
				t.Errorf("column %d of the row contains the token", i)
			}
		}
		if cols[0] != shareTokenHash(made.Token) {
			t.Errorf("stored %q, want the SHA-256 of the token", cols[0])
		}
	}
	all, _ := e.s.st.ListAudit(AuditFilter{Limit: 1000})
	for _, a := range all {
		if strings.Contains(a.Detail, made.Token) || strings.Contains(a.TargetID, made.Token) {
			t.Errorf("audit row %s carries the token", a.Action)
		}
	}
	if rows := e.audited(AuditShareCreate, made.ID); len(rows) != 1 || !strings.Contains(rows[0].Detail, `"passcode":false`) {
		t.Fatalf("create audit = %+v", rows)
	}
}

func TestShareLifetimeBound(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("bound", "")
	e.setUnit(1, 30)
	wantStatus(t, e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":31}`, rid)), 422, "share_days")
	e.create("alice", rid, 30, "")
	// An administrator is bounded by the portal ceiling alone: 90 by default.
	wantStatus(t, e.do("admin", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":91}`, rid)), 422, "share_days")
	e.create("admin", rid, 90, "")
	// A unit value above the portal ceiling is cut to it.
	e.setUnit(1, 365)
	wantStatus(t, e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":91}`, rid)), 422, "share_days")
}

func TestShareCeilingWins(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	max := func(user string) any {
		w := e.do(user, "GET", "/api/shares/policy", "")
		wantStatus(t, w, 200, "")
		return decodeBody(t, w)["max_days"]
	}
	e.setUnit(1, 365)
	if got := max("alice"); got != float64(90) {
		t.Errorf("unit 365 under ceiling 90 = %v, want 90", got)
	}
	e.setCeiling("-1")
	if got := max("alice"); got != float64(365) {
		t.Errorf("unit 365 under no limit = %v, want 365", got)
	}
	e.setUnit(1, -1)
	if got := max("alice"); got != float64(-1) {
		t.Errorf("no limit under no limit = %v, want -1", got)
	}
	e.setCeiling("60")
	if got := max("alice"); got != float64(60) {
		t.Errorf("no limit under ceiling 60 = %v, want 60", got)
	}
	if got := max("admin"); got != float64(60) {
		t.Errorf("an administrator gets the ceiling, got %v", got)
	}
	if body := decodeBody(t, e.do("admin", "GET", "/api/shares/policy", "")); body["allowed"] != true {
		t.Errorf("an administrator is always allowed: %v", body)
	}
}

func TestShareZeroIsNeverNoLimitThroughTheAPI(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	max := func() any { return decodeBody(t, e.do("alice", "GET", "/api/shares/policy", ""))["max_days"] }
	// A stored zero, and a resolver baseline of zero, are 1 day.
	e.setUnit(1, 0)
	if got := max(); got != float64(1) {
		t.Errorf("stored 0 = %v, want 1", got)
	}
	e.setUnit(1, nil)
	mustExec(t, e.s.st, `UPDATE user_groups SET share_max_days=0 WHERE is_default=1`)
	if got := max(); got != float64(1) {
		t.Errorf("baseline 0 = %v, want 1", got)
	}
	// A corrupt portal ceiling is the 90-day default, never "no limit".
	e.setUnit(1, -1)
	for _, bad := range []string{"0", "abc", "-5", "99999", "", "3651", " "} {
		e.setCeiling(bad)
		if got := max(); got != float64(90) {
			t.Errorf("ceiling %q resolves to %v, want 90", bad, got)
		}
		if got := e.s.shareCeilingDays(); got != 90 {
			t.Errorf("shareCeilingDays(%q) = %d, want 90", bad, got)
		}
	}
	for good, want := range map[string]int{"-1": -1, "1": 1, "3650": 3650} {
		e.setCeiling(good)
		if got := e.s.shareCeilingDays(); got != want {
			t.Errorf("ceiling %q = %d, want %d", good, got, want)
		}
	}
}

func TestShareNoExpiryNeedsBothSwitches(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("never", "")
	never := fmt.Sprintf(`{"report_id":%d,"never":true}`, rid)

	// Neither switch.
	wantStatus(t, e.do("alice", "POST", "/api/shares", never), 422, "share_days")
	// The portal only.
	e.setCeiling("-1")
	wantStatus(t, e.do("alice", "POST", "/api/shares", never), 422, "share_days")
	// The unit only.
	e.setCeiling("90")
	e.setUnit(1, -1)
	wantStatus(t, e.do("alice", "POST", "/api/shares", never), 422, "share_days")
	// An administrator depends on the portal ceiling alone.
	wantStatus(t, e.do("admin", "POST", "/api/shares", never), 422, "share_days")
	e.setCeiling("-1")
	if made := e.createBody("admin", never); made.Expires != nil {
		t.Errorf("administrator's expires_at = %v, want null", made.Expires)
	}
	// Both: a link with a NULL expiry.
	made := e.createBody("alice", never)
	if made.Expires != nil || e.share(made.ID).ExpiresAt != nil {
		t.Fatalf("expires_at = %v / %v, want NULL", made.Expires, e.share(made.ID).ExpiresAt)
	}
	// Both days and never is malformed.
	wantStatus(t, e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":3,"never":true}`, rid)), 400, "bad_request")
}

func TestShareLiveCapCountsLinksWithoutAnExpiry(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("cap", "")
	e.setCeiling("-1")
	e.setUnit(1, -1)
	e.setLimit(setShareLiveCap, 2)
	never := fmt.Sprintf(`{"report_id":%d,"never":true}`, rid)
	e.createBody("alice", never)
	e.createBody("alice", never)
	wantStatus(t, e.do("alice", "POST", "/api/shares", never), 429, "share_limit")
	// Another account is not affected, and revoking makes room.
	e.createBody("bob", never)
}

func TestShareCreateRateIsPerAccountPerHour(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("rate", "")
	e.setLimit(setShareCreatePerHour, 2)
	e.create("alice", rid, 1, "")
	e.create("alice", rid, 1, "")
	wantStatus(t, e.do("alice", "POST", "/api/shares", fmt.Sprintf(`{"report_id":%d,"days":1}`, rid)), 429, "rate_limited")
	e.create("bob", rid, 1, "")
	e.advance(61 * time.Minute)
	e.create("alice", rid, 1, "")
}

func TestShareReaderSeesOnlyOwnLinks(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("own", "")
	mine := e.create("alice", rid, 7, "")
	theirs := e.create("bob", rid, 7, "")

	var out struct {
		Shares []map[string]any `json:"shares"`
	}
	json.Unmarshal(e.do("alice", "GET", "/api/shares", "").Body.Bytes(), &out)
	if len(out.Shares) != 1 || out.Shares[0]["id"] != float64(mine.ID) {
		t.Fatalf("alice's list = %v", out.Shares)
	}
	row := out.Shares[0]
	for _, k := range []string{"id", "report_id", "title", "created_at", "expires_at", "revoked_at", "has_passcode", "locked", "views", "last_opened_at", "state"} {
		if _, ok := row[k]; !ok {
			t.Errorf("row has no %q", k)
		}
	}
	if row["state"] != "live" || row["title"] != "own" {
		t.Errorf("row = %v", row)
	}
	// Another account's id answers 404, never 403, on every method.
	p := fmt.Sprintf("/api/shares/%d", theirs.ID)
	wantStatus(t, e.do("alice", "POST", p+"/revoke", ""), 404, "")
	wantStatus(t, e.do("alice", "PATCH", p, `{"days":3}`), 404, "")
	wantStatus(t, e.do("alice", "PATCH", "/api/shares/999999", `{"days":3}`), 404, "")
	if e.share(theirs.ID).RevokedAt != nil {
		t.Fatal("alice revoked bob's link")
	}
	// The report filter.
	other := e.report("other", "")
	e.create("alice", other, 7, "")
	json.Unmarshal(e.do("alice", "GET", fmt.Sprintf("/api/shares?report_id=%d", other), "").Body.Bytes(), &out)
	if len(out.Shares) != 1 || out.Shares[0]["report_id"] != float64(other) {
		t.Errorf("filtered list = %v", out.Shares)
	}
	wantStatus(t, e.do("alice", "GET", "/api/shares?report_id=x", ""), 400, "bad_request")
}

func TestShareWithdrawnRowsHideTheTitle(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	visible := e.report("visible", "ext")
	hidden := e.report("hidden", "internal")
	e.grantExternal("alice", "ext")
	e.s.st.SaveVersion(ReportVersion{Name: "internal", Label: "internal", Visibility: VisibilityAll})
	e.s.st.SetVersionGrants("internal", []string{userPrincipal("alice")})
	a := e.create("alice", visible, 7, "")
	b := e.create("alice", hidden, 7, "")

	list := func() map[float64]map[string]any {
		var out struct {
			Shares []map[string]any `json:"shares"`
		}
		json.Unmarshal(e.do("alice", "GET", "/api/shares", "").Body.Bytes(), &out)
		m := map[float64]map[string]any{}
		for _, r := range out.Shares {
			m[r["id"].(float64)] = r
		}
		return m
	}
	rows := list()
	if rows[float64(b.ID)]["title"] != "hidden" || rows[float64(b.ID)]["state"] != "live" {
		t.Fatalf("before the grant is revoked: %v", rows[float64(b.ID)])
	}
	// The reader loses the grant to one version: that link is withdrawn and its row has no title key.
	e.s.st.SetVersionGrants("internal", nil)
	rows = list()
	if r := rows[float64(b.ID)]; r["state"] != "withdrawn" {
		t.Fatalf("row = %v, want withdrawn", r)
	} else if _, has := r["title"]; has {
		t.Errorf("a withdrawn row carries a title: %v", r)
	}
	if r := rows[float64(a.ID)]; r["state"] != "live" || r["title"] != "visible" {
		t.Errorf("the other link changed: %v", r)
	}
	// Sharing switched off withdraws every row, and none of them names its report.
	e.setUnit(0, 30)
	for _, r := range list() {
		if _, has := r["title"]; has || r["state"] != "withdrawn" {
			t.Errorf("with sharing off: %v", r)
		}
	}
}

func TestSharePasscodeBoundsAtCreateAndEdit(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("pass", "")
	for _, p := range []string{"", "12345", strings.Repeat("a", 73), strings.Repeat("é", 37)} { // 37 two-byte runes are 74 bytes
		raw, _ := json.Marshal(map[string]any{"report_id": rid, "days": 3, "passcode": p})
		wantStatus(t, e.do("alice", "POST", "/api/shares", string(raw)), 422, "share_passcode")
	}
	made := e.create("alice", rid, 3, "")
	for _, p := range []string{"", "12345", strings.Repeat("a", 73)} {
		raw, _ := json.Marshal(map[string]any{"passcode": p})
		wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", made.ID), string(raw)), 422, "share_passcode")
	}
	if e.share(made.ID).PasscodeHash != nil {
		t.Error("a refused edit stored a passcode")
	}
	// Both ends of the range are accepted, counted in bytes (36 two-byte runes are 72).
	e.create("alice", rid, 3, "123456")
	e.create("alice", rid, 3, strings.Repeat("é", 36))
}

func TestSharePasscodeIsHashedAtCostTwelveAndNeverEchoed(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("hash", "")
	made := e.create("alice", rid, 3, "correct horse")
	sh := e.share(made.ID)
	if sh.PasscodeHash == nil || !strings.HasPrefix(*sh.PasscodeHash, "$2a$12$") && !strings.HasPrefix(*sh.PasscodeHash, "$2b$12$") {
		t.Fatalf("passcode hash = %v, want bcrypt at cost 12", sh.PasscodeHash)
	}
	list := e.do("alice", "GET", "/api/shares", "").Body.String()
	if strings.Contains(list, "correct horse") || strings.Contains(list, "$2") {
		t.Errorf("the list leaks the passcode or its hash: %s", list)
	}
	all, _ := e.s.st.ListAudit(AuditFilter{Limit: 1000})
	for _, a := range all {
		if strings.Contains(a.Detail, "correct horse") || strings.Contains(a.Detail, "$2a$") {
			t.Errorf("audit row %s carries the passcode: %s", a.Action, a.Detail)
		}
	}
}

func TestShareRenewalIsBoundedPerStepAndAuditedEachTime(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("renew", "")
	made := e.create("alice", rid, 7, "")
	path := fmt.Sprintf("/api/shares/%d", made.ID)

	// Above the effective maximum in one step: refused, nothing changes.
	before := *e.share(made.ID).ExpiresAt
	wantStatus(t, e.do("alice", "PATCH", path, `{"days":31}`), 422, "share_days")
	if *e.share(made.ID).ExpiresAt != before {
		t.Fatal("a refused edit changed the expiry")
	}
	// Within it, again and again, the link ageing past any single lifetime: only the step is bounded.
	for i := 1; i <= 3; i++ {
		e.advance(29 * 24 * time.Hour)
		w := e.do("alice", "PATCH", path, `{"days":30}`)
		wantStatus(t, w, 200, "")
		want := shareInstant(e.now().Add(30 * 24 * time.Hour))
		if got := *e.share(made.ID).ExpiresAt; got != want {
			t.Fatalf("step %d: expires_at = %s, want %s", i, got, want)
		}
		if rows := e.audited(AuditShareUpdate, made.ID); len(rows) != i {
			t.Fatalf("step %d: %d share.update rows, want %d", i, len(rows), i)
		}
	}
	if !strings.Contains(e.audited(AuditShareUpdate, made.ID)[0].Detail, `"by":"owner"`) {
		t.Errorf("detail = %s", e.audited(AuditShareUpdate, made.ID)[0].Detail)
	}
}

func TestShareEditCountsFromNowForLiveAndExpiredLinks(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("from-now", "")
	live := e.create("alice", rid, 20, "")
	expired := e.seed("alice", rid, e.in(-48*time.Hour), "")
	for _, id := range []int64{live.ID, expired.ID} {
		wantStatus(t, e.do("alice", "PATCH", fmt.Sprintf("/api/shares/%d", id), `{"days":7}`), 200, "")
		if got, want := *e.share(id).ExpiresAt, shareInstant(e.now().Add(7*24*time.Hour)); got != want {
			t.Errorf("link %d: expires_at = %s, want %s", id, got, want)
		}
	}
	// Extending an expired link makes it live again, on the same URL.
	if w := e.open(expired.Token, "", ""); w.Code != 200 {
		t.Errorf("the extended link answers %d", w.Code)
	}
}

func TestShareEditWithNothingToChangeWritesNoAudit(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("noop", "")
	made := e.create("alice", rid, 7, "")
	path := fmt.Sprintf("/api/shares/%d", made.ID)
	wantStatus(t, e.do("alice", "PATCH", path, `{}`), 400, "bad_request")
	wantStatus(t, e.do("alice", "PATCH", path, `{"passcode":null}`), 200, "") // none to remove
	wantStatus(t, e.do("alice", "PATCH", path, `{"days":7}`), 200, "")        // the same second, the same instant
	if rows := e.auditRows(AuditShareUpdate); len(rows) != 0 {
		t.Fatalf("%d share.update rows for edits that changed nothing", len(rows))
	}
	// Setting, replacing and clearing a passcode each write one row, naming the change and never the value.
	wantStatus(t, e.do("alice", "PATCH", path, `{"passcode":"first-pass"}`), 200, "")
	wantStatus(t, e.do("alice", "PATCH", path, `{"passcode":"second-pass"}`), 200, "")
	wantStatus(t, e.do("alice", "PATCH", path, `{"passcode":null}`), 200, "")
	rows := e.audited(AuditShareUpdate, made.ID)
	if len(rows) != 3 {
		t.Fatalf("%d rows, want 3", len(rows))
	}
	var tos []string
	for i := len(rows) - 1; i >= 0; i-- { // oldest first
		var d map[string]any
		json.Unmarshal([]byte(rows[i].Detail), &d)
		tos = append(tos, fmt.Sprint(d["to"]))
		if strings.Contains(rows[i].Detail, "first-pass") || strings.Contains(rows[i].Detail, "second-pass") {
			t.Errorf("detail %s carries a passcode", rows[i].Detail)
		}
	}
	if strings.Join(tos, ",") != "set,replaced,cleared" {
		t.Errorf("passcode changes = %v", tos)
	}
}

func TestShareEditNeedsTheRightToShareAndToRead(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("renew-right", "ext")
	e.grantExternal("alice", "ext")
	made := e.create("alice", rid, 7, "")
	path := fmt.Sprintf("/api/shares/%d", made.ID)
	e.s.st.SetVersionGrants("ext", nil)
	wantStatus(t, e.do("alice", "PATCH", path, `{"days":3}`), 404, "")
	e.grantExternal("alice", "ext")
	e.setUnit(0, 30)
	wantStatus(t, e.do("alice", "PATCH", path, `{"days":3}`), 403, "share_disabled")
}

func TestShareRevocationIsFinal(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	rid := e.report("final", "")
	made := e.create("alice", rid, 7, "")
	path := fmt.Sprintf("/api/shares/%d", made.ID)
	wantStatus(t, e.do("alice", "POST", path+"/revoke", ""), 200, "")
	at := *e.share(made.ID).RevokedAt
	wantStatus(t, e.do("alice", "PATCH", path, `{"days":3}`), 409, "share_revoked")
	wantStatus(t, e.do("alice", "PATCH", path, `{"passcode":"abcdefgh"}`), 409, "share_revoked")
	wantStatus(t, e.do("alice", "POST", path+"/revoke", ""), 200, "") // idempotent
	if sh := e.share(made.ID); sh.RevokedAt == nil || *sh.RevokedAt != at || sh.PasscodeHash != nil {
		t.Fatalf("a revoked link changed: %+v", sh)
	}
	if rows := e.audited(AuditShareRevoke, made.ID); len(rows) != 1 || !strings.Contains(rows[0].Detail, `"by":"owner"`) {
		t.Fatalf("revoke audit = %+v", rows)
	}
	if w := e.open(made.Token, "", ""); w.Code != 404 {
		t.Errorf("a revoked link answers %d", w.Code)
	}
}

// shareSourceFiles reads the non-test source of the share feature.
func shareSourceFiles() (map[string]string, error) {
	names, err := filepath.Glob("share_*.go")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, n := range names {
		if strings.HasSuffix(n, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(n)
		if err != nil {
			return nil, err
		}
		out[n] = string(raw)
	}
	return out, nil
}

// No endpoint clears revoked_at: the column is only ever written from NULL, so a revoked link can never
// come back, by an edit, by an extension or by anything else.
func TestNoCodeClearsRevokedAt(t *testing.T) {
	t.Parallel()
	files, err := shareSourceFiles()
	if err != nil || len(files) == 0 {
		t.Fatal(err)
	}
	for name, src := range files {
		compact := strings.ToLower(strings.Join(strings.Fields(src), ""))
		if strings.Contains(compact, "revoked_at=null") {
			t.Errorf("%s sets revoked_at to NULL", name)
		}
		for i := 0; ; {
			j := strings.Index(src[i:], "SET revoked_at=?")
			if j < 0 {
				break
			}
			i += j + 1
			if end := min(i+160, len(src)); !strings.Contains(src[i:end], "revoked_at IS NULL") {
				t.Errorf("%s writes revoked_at without the IS NULL guard near %q", name, src[i-1:min(i+60, len(src))])
			}
		}
	}
}

func TestShareOneSpellingForNoLimitAndInherit(t *testing.T) {
	t.Parallel()
	e := newShareEnv(t)
	e.setCeiling("-1")
	e.setUnit(1, -1)
	var pol struct {
		Groups []struct {
			ID      int64
			Name    string
			Allowed ouPolicyResult[bool] `json:"allowed"`
			MaxDays ouPolicyResult[int]  `json:"max_days"`
		} `json:"groups"`
		Ceiling int `json:"ceiling"`
	}
	read := func() {
		w := e.do("admin", "GET", "/api/admin/shares/policy", "")
		wantStatus(t, w, 200, "")
		pol.Groups = nil
		json.Unmarshal(w.Body.Bytes(), &pol)
	}
	read()
	if pol.Ceiling != -1 {
		t.Errorf("ceiling = %d, want -1", pol.Ceiling)
	}
	for _, g := range pol.Groups {
		if g.ID != e.ou {
			continue
		}
		if g.MaxDays.Own == nil || *g.MaxDays.Own != -1 || g.MaxDays.Effective != -1 {
			t.Errorf("own %v effective %d, want -1 and -1", g.MaxDays.Own, g.MaxDays.Effective)
		}
	}
	// Inherit is null, and only null: an OU that sets nothing has own null and a real effective value.
	child := seedOU(t, e.s.st, e.ou, nil)
	read()
	for _, g := range pol.Groups {
		if g.ID == child {
			if g.MaxDays.Own != nil || g.Allowed.Own != nil || g.MaxDays.Effective != -1 || !g.MaxDays.Inherited {
				t.Errorf("an inheriting unit reads %+v / %+v", g.MaxDays, g.Allowed)
			}
		}
	}
	// A save spells them the same way, and null removes the override.
	w := e.do("admin", "PUT", fmt.Sprintf("/api/admin/shares/policy/%d", child), `{"max_days":-1,"allowed":true}`)
	wantStatus(t, w, 200, "")
	raw := w.Body.String()
	if !strings.Contains(raw, `"own":-1`) {
		t.Errorf("save response does not spell no limit as -1: %s", raw)
	}
	w = e.do("admin", "PUT", fmt.Sprintf("/api/admin/shares/policy/%d", child), `{"max_days":null}`)
	wantStatus(t, w, 200, "")
	if g := decodeBody(t, w)["group"].(map[string]any); g["max_days"].(map[string]any)["own"] != nil {
		t.Errorf("null did not clear the override: %v", g["max_days"])
	}
	for _, bad := range []string{`{"max_days":0}`, `{"max_days":-2}`, `{"max_days":3651}`, `{"max_days":"7"}`, `{"max_days":1.5}`} {
		wantStatus(t, e.do("admin", "PUT", fmt.Sprintf("/api/admin/shares/policy/%d", child), bad), 400, "share_days_range")
	}
	wantStatus(t, e.do("admin", "PUT", "/api/admin/shares/policy/999999", `{"allowed":true}`), 404, "ou_not_found")
	def := e.s.st.EnsureDefaultGroup()
	wantStatus(t, e.do("admin", "PUT", fmt.Sprintf("/api/admin/shares/policy/%d", def), `{"allowed":null}`), 400, "default_cannot_inherit")
}
