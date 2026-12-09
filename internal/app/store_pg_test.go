package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/queue"
)

// likeOp must yield the case-insensitive operator on Postgres (whose LIKE is
// case-sensitive, unlike SQLite's) so name/keyword search keeps working there.
func TestLikeOpPerDriver(t *testing.T) {
	t.Parallel()
	if op := (&Store{driver: "postgres"}).likeOp(); op != "ILIKE" {
		t.Errorf("postgres likeOp = %q, want ILIKE", op)
	}
	for _, d := range []string{"sqlite", ""} {
		if op := (&Store{driver: d}).likeOp(); op != "LIKE" {
			t.Errorf("driver %q likeOp = %q, want LIKE", d, op)
		}
	}
}

// TestByteOrderPerDriver pins the spelling a prefix range relies on: SQLite's BINARY default is
// already byte order, PostgreSQL's database collation may not be.
func TestByteOrderPerDriver(t *testing.T) {
	if got := (&Store{driver: "postgres"}).byteOrder("a.action"); got != `a.action COLLATE "C"` {
		t.Errorf("postgres byteOrder = %q", got)
	}
	if got := (&Store{driver: "sqlite"}).byteOrder("a.action"); got != "a.action" {
		t.Errorf("sqlite byteOrder = %q", got)
	}
}

// groupConcatDistinct must emit a Postgres-valid aggregate (STRING_AGG); Postgres
// has no GROUP_CONCAT, which is the one hard breakage in ListRuns.
func TestGroupConcatDistinctPerDriver(t *testing.T) {
	t.Parallel()
	if got := (&Store{driver: "postgres"}).groupConcatDistinct("rtype"); got != "STRING_AGG(DISTINCT rtype, ',' ORDER BY rtype)" {
		t.Errorf("postgres groupConcatDistinct = %q", got)
	}
	if got := (&Store{driver: "sqlite"}).groupConcatDistinct("rtype"); got != "GROUP_CONCAT(DISTINCT rtype)" {
		t.Errorf("sqlite groupConcatDistinct = %q", got)
	}
}

// TestPostgresQueries runs the real dialect-sensitive queries against a live
// Postgres. It is skipped unless TEST_POSTGRES_DSN is set (CI provides a pg
// service; local dev without pg just skips). This proves STRING_AGG grouping and
// ILIKE case-insensitive search actually execute on Postgres.
func TestPostgresQueries(t *testing.T) {
	t.Parallel()
	dsn := testPostgresDSN(t)
	st, err := OpenStore("postgres", dsn)
	if err != nil {
		t.Fatalf("OpenStore postgres: %v", err)
	}
	for _, tbl := range []string{"reports", "stocks", "api_tokens"} {
		if _, err := st.exec("DELETE FROM " + tbl); err != nil {
			t.Fatalf("clean %s: %v", tbl, err)
		}
	}
	ins := "INSERT INTO reports(title,symbol,name,rtype,rdate,kind,run_id,source,sent_at,body_md,body_html) VALUES(?,?,?,?,?,?,?,?,?,?,?)"
	if _, err := st.exec(ins, "T1", "600160", "Apple Inc", "交易分析", "2026-07-01", "重组决策", "run1", "dify", nowStr(), "body one", ""); err != nil {
		t.Fatalf("insert 1: %v", err)
	}
	if _, err := st.exec(ins, "T2", "600160", "Apple Inc", "舆情分析", "2026-07-01", "重组决策", "run1", "dify", nowStr(), "body two", ""); err != nil {
		t.Fatalf("insert 2: %v", err)
	}
	// ListRuns must fold both subtypes into one run (STRING_AGG must not error).
	runs := st.ListRuns("600160", "", nil)
	if len(runs) != 1 {
		t.Fatalf("ListRuns len = %d, want 1", len(runs))
	}
	if len(runs[0].Subtypes) != 2 {
		t.Errorf("run subtypes = %v, want 2 distinct", runs[0].Subtypes)
	}
	// Case-insensitive name search: lowercase query, mixed-case stored name.
	if _, err := st.exec("INSERT INTO stocks(code,name,updated_at) VALUES(?,?,?)", "600160", "Apple Inc", nowStr()); err != nil {
		t.Fatalf("insert stock: %v", err)
	}
	reps, err := st.SearchNew(Filters{Q: "apple"}, nil)
	if err != nil {
		t.Fatalf("SearchNew: %v", err)
	}
	if len(reps) == 0 {
		t.Error("case-insensitive search for 'apple' found nothing; ILIKE not applied on Postgres")
	}

	// FreezeReportNames: the correlated-subquery UPDATE must run on Postgres and only
	// touch un-named rows whose symbol is known.
	if _, err := st.exec(ins, "T3", "600161", "", "交易分析", "2026-07-01", "重组决策", "run2", "dify", nowStr(), "body three", ""); err != nil {
		t.Fatalf("insert 3: %v", err)
	}
	if _, err := st.exec("INSERT INTO stocks(code,name,updated_at) VALUES(?,?,?)", "600161", "Frozen Co", nowStr()); err != nil {
		t.Fatalf("insert stock 2: %v", err)
	}
	n, err := st.FreezeReportNames()
	if err != nil {
		t.Fatalf("FreezeReportNames: %v", err)
	}
	if n != 1 {
		t.Fatalf("frozen rows = %d, want 1 (only the un-named u3)", n)
	}
	if r := repByIdent(t, st, "600161", "2026-07-01", "交易分析"); r == nil || r.Name != "Frozen Co" {
		t.Fatalf("T3 name = %v, want Frozen Co", r)
	}
	if r := repByIdent(t, st, "600160", "2026-07-01", "交易分析"); r == nil || r.Name != "Apple Inc" {
		t.Fatalf("T1 name = %v, want Apple Inc (already-named row must be untouched)", r)
	}

	// Generation-3 credential storage and report indexes must use Postgres-valid SQL too.
	const token = "postgres-token-secret"
	if err := st.CreateToken(token, "pg", "query", ""); err != nil {
		t.Fatalf("CreateToken postgres: %v", err)
	}
	if !st.TokenValid(token, "query") {
		t.Fatal("digest-backed Postgres token was rejected")
	}
	var plaintext string
	if err := st.queryRow(`SELECT COALESCE(token,'') FROM api_tokens WHERE name='pg'`).Scan(&plaintext); err != nil || plaintext != "" {
		t.Fatalf("Postgres plaintext token = %q, err=%v", plaintext, err)
	}
	for _, index := range []string{"idx_api_tokens_hash", "idx_reports_symbol_date_time", "idx_reports_date_time"} {
		var n int
		if err := st.queryRow(`SELECT COUNT(*) FROM pg_indexes WHERE schemaname='public' AND indexname=?`, index).Scan(&n); err != nil || n != 1 {
			t.Errorf("Postgres index %s count=%d err=%v", index, n, err)
		}
	}

	// An account's audit trail: rows it acted in plus rows done to it, never another object type's id.
	for _, e := range []AuditEntry{
		{Actor: "pg-acct", Action: AuditLogin, TargetType: "user", TargetID: "pg-acct"},
		{Actor: "pg-admin", Action: AuditUserChange, TargetType: "user", TargetID: "pg-acct"},
		{Actor: "pg-acct", Action: AuditUserChange, TargetType: "user", TargetID: "pg-other"},
		{Actor: "pg-admin", Action: AuditTokenDelete, TargetType: "token", TargetID: "pg-acct"},
	} {
		st.WriteAudit(e)
	}
	if _, total := st.ListAudit(AuditFilter{Account: "pg-acct"}); total != 3 {
		t.Errorf("Postgres account audit filter matched %d rows, want 3", total)
	}
}

// pgStore opens the integration database and empties the tables a test is about to use. Shared by
// the tests below so each states only what it needs cleaned.
func pgStore(t *testing.T, tables ...string) *Store {
	t.Helper()
	dsn := testPostgresDSN(t)
	st, err := OpenStore("postgres", dsn)
	if err != nil {
		t.Fatalf("OpenStore postgres: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	// State that outlives a test and that the named tables do not cover: the ledger's settings (the
	// write-once start above all) and the machine tokens. A fresh database has neither.
	for _, stmt := range []string{`DELETE FROM meta WHERE k LIKE 'forecast\_%'`, `DELETE FROM api_tokens`} {
		if _, err := st.exec(stmt); err != nil {
			t.Fatalf("reset shared state: %v", err)
		}
	}
	for _, tbl := range tables {
		if _, err := st.exec("DELETE FROM " + tbl); err != nil {
			t.Fatalf("clean %s: %v", tbl, err)
		}
	}
	return st
}

// TestPostgresVersionIdentity covers the ADR 0024 identity change on the driver production actually
// runs. The SQLite path is exercised by every other test; this one exists because the parts that
// differ between drivers are exactly the parts that would fail silently — the five-column unique
// index and the ON CONFLICT target inferred from it.
func TestPostgresVersionIdentity(t *testing.T) {
	t.Parallel()
	st := pgStore(t, "reports")

	base := Rep{Symbol: "600519", Date: "2026-07-28", RType: "投资决策", Title: "投资决策 600519"}
	internal := base
	internal.MD = "scoring table"
	full, created, err := st.UpsertReport(internal)
	if err != nil || !created {
		t.Fatalf("first ingest: created=%v err=%v", created, err)
	}
	pub := base
	pub.Version, pub.MD = "对外版", "conclusion"
	other, created, err := st.UpsertReport(pub)
	if err != nil || !created {
		t.Fatalf("second version: created=%v err=%v", created, err)
	}
	if full == other {
		t.Fatal("two versions collapsed into one row on Postgres")
	}
	// Re-ingest still overwrites in place — the ON CONFLICT target must match the index exactly, or
	// Postgres raises "no unique or exclusion constraint matching the ON CONFLICT specification".
	again := pub
	again.MD = "revised"
	if id, created, err := st.UpsertReport(again); err != nil || created || id != other {
		t.Errorf("re-ingest: id=%d created=%v err=%v, want an in-place overwrite of %d", id, created, err, other)
	}
	if r, _ := st.GetNew(other, nil); r == nil || r.MD != "revised" || r.Version != "对外版" {
		t.Errorf("read back = %+v", r)
	}
}

// TestPostgresScopedReads covers the ADR 0024 read predicate on Postgres: an EXISTS subquery and up
// to three IN-lists, assembled in Go and then rewritten to $N placeholders. Argument order is the
// thing that breaks, and it breaks into a wrong answer rather than an error.
func TestPostgresScopedReads(t *testing.T) {
	t.Parallel()
	st := pgStore(t, "reports", "report_viewers", "version_grants", "report_versions", "users", "user_groups")
	root := st.EnsureDefaultGroup()
	ou, err := st.CreateUserGroup("pg-clients", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	st.SetGroupParent(ou, root)
	st.SetGroupRestricted(ou, true)
	st.UpsertUser(User{Username: "pg-ext", PasswordHash: "h", Role: "user"})
	st.SetPrimaryGroup("pg-ext", ou)
	st.ensureDefaultVersion()
	st.SaveVersion(ReportVersion{Name: "对外版", Ord: 1, Visibility: VisibilityOwner})
	st.SaveVersion(ReportVersion{Name: "客户版", Ord: 2, Visibility: VisibilityAll})
	st.SetVersionGrants("对外版", []string{groupPrincipal(ou)})
	st.SetVersionGrants("客户版", []string{groupPrincipal(ou)})

	mk := func(version, title string) int64 {
		id, _, err := st.UpsertReport(Rep{Symbol: "600519", Date: "2026-07-28", RType: "投资决策",
			Title: title, Version: version, MD: "body of " + title})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	hidden := mk(st.DefaultVersion(), "内部") // ungranted version
	mine := mk("对外版", "我申请的")               // granted, owner visibility
	theirs := mk("对外版", "别人申请的")            // granted, owner visibility, not mine
	library := mk("客户版", "公开库")             // granted, visible to all
	st.AddReportViewer(mine, "2026-07-28", "pg-ext", ou)

	// Built by hand rather than through viewerScope, so the test needs no Server and states the
	// scope it is exercising.
	sc := &ownerScope{
		self:       userPrincipal("pg-ext"),
		principals: []string{userPrincipal("pg-ext"), groupPrincipal(ou), groupPrincipal(root)},
		versAll:    []string{"客户版"},
		versOwner:  []string{"对外版"},
	}
	for _, tc := range []struct {
		name    string
		id      int64
		visible bool
	}{
		{"ungranted version", hidden, false},
		{"granted, asked for it", mine, true},
		{"granted, someone else asked", theirs, false},
		{"visible to everyone granted it", library, true},
	} {
		r, err := st.GetNew(tc.id, sc)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if (r != nil) != tc.visible {
			t.Errorf("%s: visible=%v, want %v", tc.name, r != nil, tc.visible)
		}
	}
	// The same predicate through a list query, where it is appended to a larger WHERE and the
	// argument order has more chances to go wrong.
	reps, err := st.SearchNew(Filters{}, sc)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]bool{}
	for _, r := range reps {
		got[r.ID] = true
	}
	if !got[mine] || !got[library] || got[hidden] || got[theirs] || len(reps) != 2 {
		t.Errorf("scoped list = %v (%d rows), want exactly the granted+owned pair", got, len(reps))
	}
	// And the switcher, which groups by identity minus the version.
	if forms := st.VersionsOfReport(Rep{Symbol: "600519", Date: "2026-07-28", RType: "投资决策"}, sc); len(forms) != 2 {
		t.Errorf("switcher offered %d forms, want the two this viewer may read", len(forms))
	}
}

// TestPostgresRejectsAnOlderShape is the boundary on the driver production actually runs. The shape
// check reads information_schema here and sqlite_master on SQLite, so the refusal — the thing every
// existing deployment meets first — has to be exercised on Postgres rather than assumed portable.
func TestPostgresRejectsAnOlderShape(t *testing.T) {
	t.Parallel()
	st := pgStore(t)
	if _, err := st.exec(`ALTER TABLE cleanup_runs RENAME COLUMN bytes_reclaimed TO bytes_reclaimed_old`); err != nil {
		t.Fatal(err)
	}
	// Restore before anything else runs: one DSN is shared by every Postgres test in this package,
	// so a renamed column left behind would fail the tests after this one instead of this one.
	t.Cleanup(func() {
		if _, err := st.exec(`ALTER TABLE cleanup_runs RENAME COLUMN bytes_reclaimed_old TO bytes_reclaimed`); err != nil {
			t.Errorf("restoring cleanup_runs.bytes_reclaimed: %v", err)
		}
	})

	err := st.init()
	if err == nil {
		t.Fatal("init accepted an older Postgres shape")
	}
	if !strings.Contains(err.Error(), "bytes_reclaimed") || !strings.Contains(err.Error(), "v0.4.72") {
		t.Errorf("error %q should name the missing column and the bridge release", err)
	}
}

// TestPostgresUsernameCaseGuards runs the case-folding guards on the driver production actually
// uses. LOWER() and GROUP BY LOWER() are the kind of thing that reads as portable and then behaves
// differently — and both of these decide whether two accounts can share one read principal, so a
// silent driver difference here is a disclosure, not a formatting quirk.
func TestPostgresUsernameCaseGuards(t *testing.T) {
	t.Parallel()
	st := pgStore(t, "report_viewers", "version_grants", "users")

	if err := st.UpsertUser(User{Username: "alice", PasswordHash: "h", Role: "user"}); err != nil {
		t.Fatal(err)
	}
	for _, probe := range []string{"alice", "Alice", "ALICE", "  AlIcE  "} {
		if !st.UsernameTaken(probe) {
			t.Errorf("UsernameTaken(%q) = false; a case variant would become a second account "+
				"on the principal %q", probe, userPrincipal("alice"))
		}
	}
	if st.UsernameTaken("bob") {
		t.Error("UsernameTaken reported an uncontested name as taken")
	}
	if got := st.CaseVariantUsernames(); len(got) != 0 {
		t.Errorf("a clean users table reported collisions %v", got)
	}

	// The pair a database written before the fold may already hold.
	if _, err := st.exec("INSERT INTO users(username,password_hash,role) VALUES($1,$2,$3)",
		"Alice", "h", "user"); err != nil {
		t.Fatal(err)
	}
	got := st.CaseVariantUsernames()
	if len(got) != 1 || got[0] != "alice" {
		t.Errorf("CaseVariantUsernames() = %v, want [alice]", got)
	}
}

// TestPostgresStockFavorites executes the transaction and window query on the production driver.
// SQLite covers the behavior exhaustively in favorite_test.go; this catches placeholder, locking,
// and ROW_NUMBER differences that can otherwise survive every local test.
func TestPostgresStockFavorites(t *testing.T) {
	t.Parallel()
	st := pgStore(t, "user_stock_favorites", "users", "reports")
	if err := st.UpsertUser(User{Username: "favorite-pg", PasswordHash: "h", Role: "user"}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []FavoriteIdentity{{Market: "sh", Symbol: "600519"}, {Market: "hk", Symbol: "00700"}} {
		if _, created, err := st.AddStockFavorite("favorite-pg", item.Market, item.Symbol); err != nil || !created {
			t.Fatalf("add %+v: created=%v err=%v", item, created, err)
		}
	}
	if _, created, err := st.AddStockFavorite("favorite-pg", "sh", "600519"); err != nil || created {
		t.Fatalf("idempotent add: created=%v err=%v", created, err)
	}
	if err := st.ReorderStockFavorites("favorite-pg", []FavoriteIdentity{
		{Market: "hk", Symbol: "00700"}, {Market: "sh", Symbol: "600519"},
	}); err != nil {
		t.Fatal(err)
	}
	got := st.StockFavorites("favorite-pg")
	if len(got) != 2 || got[0].Key() != "hk00700" || got[1].Key() != "sh600519" {
		t.Fatalf("ordered favorites = %+v", got)
	}

	if _, _, err := st.UpsertReport(Rep{Title: "Newest", Symbol: "600519", Name: "Moutai",
		RType: "investment", Date: "2026-09-08", MD: "body"}); err != nil {
		t.Fatal(err)
	}
	latest, err := st.LatestReportsForFavoriteSymbols([]string{"600519"}, nil)
	if err != nil || latest["600519"].Title != "Newest" {
		t.Fatalf("latest report = %+v, err=%v", latest, err)
	}

	if err := st.DeleteUser("favorite-pg"); err != nil {
		t.Fatal(err)
	}
	if got := st.StockFavorites("favorite-pg"); len(got) != 0 {
		t.Fatalf("favorites survived account deletion: %+v", got)
	}
}

// The dispatch decision's queries on Postgres: the single-query producer windows must equal the
// per-job reads they replace (concurrency 0, 1 and 3, with a row in flight), SchedulableJobs must
// report the in-flight counts, and the full candidate set must match the per-job reference. The
// database is shared, so the test only compares rows of its own jobs and removes them afterwards.
func TestPostgresDispatchDecision(t *testing.T) {
	t.Parallel()
	st := pgStore(t)
	const user, slug = "pg_dispatch", "pg_dispatch_plugin"
	// Everything the test inserts is keyed by its own user, plugin slug and target, so it removes
	// exactly that and no shared row is ever overwritten.
	clean := func() {
		st.exec(`DELETE FROM notification_source_cycles WHERE source_key IN (SELECT 'job:' || CAST(id AS TEXT) FROM batch_jobs WHERE created_by=?)`, user)
		st.exec(`DELETE FROM batch_items WHERE job_id IN (SELECT id FROM batch_jobs WHERE created_by=?)`, user)
		st.exec(`DELETE FROM batch_jobs WHERE created_by=?`, user)
		st.exec(`DELETE FROM batch_targets WHERE plugin_slug=?`, slug)
		st.exec(`DELETE FROM plugins WHERE slug=?`, slug)
	}
	clean()
	t.Cleanup(clean)
	if err := st.UpsertPlugin(slug, "PG dispatch", "1.0.0", "{}", "test"); err != nil {
		t.Fatal(err)
	}
	targetID, err := st.CreateTarget(slug, "PG dispatch", `{"base_url":"x","api_key":"k"}`)
	if err != nil {
		t.Fatal(err)
	}

	ids, want := windowFixture(t, st, targetID, user)
	checkQueuedItemWindows(t, st, ids, want)

	now := dispatchNow()
	s := &Server{st: st}
	mine := map[int64]bool{}
	for _, id := range ids {
		mine[id] = true
	}
	wantC, wantM := s.refItemCandidates(now)
	gotC, gotM := s.itemCandidatesAt(now)
	keep := func(c []queue.Item, m map[int64]candMeta) ([]queue.Item, map[int64]candMeta) {
		var oc []queue.Item
		om := map[int64]candMeta{}
		for _, it := range c {
			if mine[m[it.ID].job.ID] {
				oc = append(oc, it)
				om[it.ID] = m[it.ID]
			}
		}
		return oc, om
	}
	wc, wm := keep(wantC, wantM)
	gc, gm := keep(gotC, gotM)
	if len(wc) == 0 {
		t.Fatal("degenerate: no candidates from the fixture jobs")
	}
	if !reflect.DeepEqual(wc, gc) || !reflect.DeepEqual(wm, gm) {
		t.Fatalf("candidates differ on Postgres\nwant %+v\n got %+v", wc, gc)
	}
	// The queued-job view, restricted to the test's own jobs (its item id is the job id).
	own := func(items []queue.Item) []queue.Item {
		var out []queue.Item
		for _, it := range items {
			if mine[it.ID] {
				out = append(out, it)
			}
		}
		return out
	}
	w, g := own(s.refQueuedItems(now)), own(s.queuedItemsAt(now))
	if len(w) == 0 || !reflect.DeepEqual(w, g) {
		t.Fatalf("queuedItems differ on Postgres\nwant %+v\n got %+v", w, g)
	}
}

// pgStore is how every Postgres test gets a clean database, and the database is one that all of
// them share, in whatever order the package or one of its shards runs them. Settings and
// credentials that a test leaves behind must not reach the next one: a ledger start written by one
// test turns every set another seeds before it into a pre-live row, and a query token left behind
// collides with the next test that creates the same one.
func TestPgStoreStartsWithoutSettingsOrTokensLeftByEarlierTests(t *testing.T) {
	t.Parallel()
	st := pgStore(t)
	if err := st.SetSetting(setForecastPopulationFrom, "2099-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateToken("leaked-by-an-earlier-test", "leak", "all", ""); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st = pgStore(t)
	var n int
	if err := st.queryRow(`SELECT COUNT(*) FROM meta WHERE k LIKE 'forecast\_%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("forecast settings survived into the next test: %d, %v", n, err)
	}
	if err := st.queryRow(`SELECT COUNT(*) FROM api_tokens`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("tokens survived into the next test: %d, %v", n, err)
	}
}

// GetSettingPrefix binds its length as a parameter to substr, which Postgres must type as an integer.
// The key is test-only, removed before and after, so the shared database keeps nothing.
func TestPostgresGetSettingPrefix(t *testing.T) {
	t.Parallel()
	st := pgStore(t)
	const key = "test_setting_prefix"
	clear := func() {
		if _, err := st.exec("DELETE FROM meta WHERE k=?", key); err != nil {
			t.Fatal(err)
		}
	}
	clear()
	t.Cleanup(clear)
	if got := st.GetSettingPrefix(key, 5); got != "" {
		t.Fatalf("missing key prefix = %q", got)
	}
	if err := st.SetSetting(key, "data:image/png;base64,AAAA"); err != nil {
		t.Fatal(err)
	}
	if got := st.GetSettingPrefix(key, 5); got != "data:" {
		t.Fatalf("prefix = %q", got)
	}
}
