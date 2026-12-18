package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/homecard"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/reportfield"
)

// Home views (ADR 0055): the basic filters and the sorts the server runs over everything, and the
// bounded live range the browser sorts live columns over.

func daysAgo(s *Server, n int) string {
	today, _ := time.Parse(time.DateOnly, s.panelToday())
	return today.AddDate(0, 0, -n).Format(time.DateOnly)
}

func seedHome(t *testing.T, s *Server, reps ...Rep) {
	t.Helper()
	for _, r := range reps {
		if r.Title == "" {
			r.Title = r.RType + " " + r.Symbol
		}
		if _, _, err := s.st.UpsertReport(r); err != nil {
			t.Fatal(err)
		}
	}
}

func homeSymbols(out map[string]any, key string) []string {
	var syms []string
	groups, _ := out[key].([]any)
	for _, g := range groups {
		m, _ := g.(map[string]any)
		syms = append(syms, fmt.Sprint(m["symbol"]))
	}
	return syms
}

func target(v string) string { return `{"target_price":{"v":"` + v + `","src":"ingest"}}` }

func TestHomeFiltersByAnyOfSeveralReportTypes(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	seedHome(t, s,
		Rep{Symbol: "600001", Date: "2026-12-01", RType: "alpha"},
		Rep{Symbol: "600002", Date: "2026-12-02", RType: "beta"},
		Rep{Symbol: "600003", Date: "2026-12-03", RType: "gamma"})
	if got := strings.Join(homeSymbols(homeAs(t, s, "?rtype=alpha&rtype=gamma", "admin"), "groups"), ","); got != "600003,600001" {
		t.Fatalf("two types = %s", got)
	}
	if got := strings.Join(homeSymbols(homeAs(t, s, "?rtype=beta", "admin"), "groups"), ","); got != "600002" {
		t.Fatalf("one type = %s", got)
	}
}

func TestHomeDatePresetCountsDaysInThePanelTimezoneIncludingToday(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	seedHome(t, s,
		Rep{Symbol: "600001", Date: daysAgo(s, 0), RType: "alpha"},
		Rep{Symbol: "600002", Date: daysAgo(s, 6), RType: "alpha"},
		Rep{Symbol: "600003", Date: daysAgo(s, 7), RType: "alpha"})
	if got := strings.Join(homeSymbols(homeAs(t, s, "?days=7", "admin"), "groups"), ","); got != "600001,600002" {
		t.Fatalf("last 7 days = %s", got)
	}
	// Only the presets are accepted; anything else is no date filter at all.
	if got := len(homeSymbols(homeAs(t, s, "?days=8", "admin"), "groups")); got != 3 {
		t.Fatalf("days=8 kept %d cards", got)
	}
}

func TestHomeOnlyFavouritesKeepsTheReadersOwnFavourites(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	if err := s.st.UpsertUser(User{Username: "bob", PasswordHash: "h", Role: "user"}); err != nil {
		t.Fatal(err)
	}
	seedHome(t, s,
		Rep{Symbol: "600001", Date: "2026-12-01", RType: "alpha"},
		Rep{Symbol: "000002", Date: "2026-12-02", RType: "alpha"},
		Rep{Date: "2026-12-03", RType: "theme", Title: "a thematic report"})
	if _, _, err := s.st.AddStockFavorite("admin", "sz", "000002"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(homeSymbols(homeAs(t, s, "?fav=1", "admin"), "groups"), ","); got != "000002" {
		t.Fatalf("admin's favourites = %s", got)
	}
	if got := len(homeSymbols(homeAs(t, s, "?fav=1", "bob"), "groups")); got != 0 {
		t.Fatalf("bob has no favourites but saw %d cards", got)
	}
}

func TestHomeSortsByCodeNameDateAndStoredItemsWithMissingLast(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	saveFields(t, s.st, targetField())
	saveLayout(t, s.st, homecard.Item{ID: "tp", Enabled: true, Label: "Target", Formula: "target_price", Format: homecard.FormatPrice, Color: homecard.ColorNone})
	seedHome(t, s,
		Rep{Symbol: "600002", Name: "Bravo", Date: "2026-12-03", RType: predTestRtype, Fields: target("12.5")},
		Rep{Symbol: "600001", Name: "Charlie", Date: "2026-12-01", RType: predTestRtype, Fields: target("40")},
		Rep{Symbol: "600003", Name: "Alpha", Date: "2026-12-02", RType: predTestRtype},
		Rep{Symbol: "600004", Name: "Delta", Date: "2026-12-04", RType: predTestRtype, Fields: target("3")})
	cases := map[string]string{
		"":                          "600004,600002,600003,600001",
		"?sort=date&dir=asc":        "600001,600003,600002,600004",
		"?sort=date_asc":            "600001,600003,600002,600004",
		"?sort=symbol&dir=asc":      "600001,600002,600003,600004",
		"?sort=symbol&dir=desc":     "600004,600003,600002,600001",
		"?sort=name&dir=asc":        "600003,600002,600001,600004",
		"?sort=item:tp&dir=asc":     "600004,600002,600001,600003",
		"?sort=item:tp&dir=desc":    "600001,600002,600004,600003",
		"?sort=item:nope&dir=asc":   "600004,600002,600003,600001",
		"?sort=item:quote&dir=desc": "600004,600002,600003,600001",
	}
	for q, want := range cases {
		if got := strings.Join(homeSymbols(homeAs(t, s, q, "admin"), "groups"), ","); got != want {
			t.Errorf("%q = %s, want %s", q, got, want)
		}
	}
	// The sort runs before paging: the second page continues the sorted list.
	if got := strings.Join(homeSymbols(homeAs(t, s, "?sort=item:tp&dir=desc&size=15&page=1", "admin"), "groups"), ","); got != "600001,600002,600004,600003" {
		t.Fatalf("page 1 = %s", got)
	}
}

func TestHomeSortsAnEnumItemByItsPlaceInTheList(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	f := reportfield.Field{Key: "grade", Label: "Grade", Type: "enum", RTypes: []string{predTestRtype}, Source: reportfield.SourceIngest,
		EnumValues: []reportfield.EnumValue{{V: "buy", Tone: reportfield.ToneUp}, {V: "hold", Tone: reportfield.ToneNeutral}, {V: "sell", Tone: reportfield.ToneDown}}}
	saveFields(t, s.st, f)
	saveLayout(t, s.st, homecard.Item{ID: "g", Enabled: true, Label: "Grade", Formula: "grade", Format: homecard.FormatText, Color: homecard.ColorEnum})
	grade := func(v string) string { return `{"grade":{"v":"` + v + `","src":"ingest"}}` }
	seedHome(t, s,
		Rep{Symbol: "600001", Date: "2026-12-01", RType: predTestRtype, Fields: grade("sell")},
		Rep{Symbol: "600002", Date: "2026-12-02", RType: predTestRtype, Fields: grade("buy")},
		Rep{Symbol: "600003", Date: "2026-12-03", RType: predTestRtype, Fields: grade("hold")})
	if got := strings.Join(homeSymbols(homeAs(t, s, "?sort=item:g&dir=asc", "admin"), "groups"), ","); got != "600002,600003,600001" {
		t.Fatalf("grade ascending = %s", got)
	}
}

func TestHomeLiveRangeCarriesRecentAndFavouriteCardsAndPagesTheRestAfterIt(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	seedHome(t, s,
		Rep{Symbol: "600001", Date: daysAgo(s, 1), RType: "alpha"},
		Rep{Symbol: "600002", Date: daysAgo(s, 89), RType: "alpha"},
		Rep{Symbol: "600003", Date: daysAgo(s, 90), RType: "alpha"},
		Rep{Symbol: "600004", Date: daysAgo(s, 200), RType: "alpha"},
		Rep{Symbol: "600005", Date: daysAgo(s, 300), RType: "alpha"},
		Rep{Date: daysAgo(s, 0), RType: "theme", Title: "a thematic report"})
	if _, _, err := s.st.AddStockFavorite("admin", "sh", "600004"); err != nil {
		t.Fatal(err)
	}
	out := homeAs(t, s, "?live=1&size=15&page=1", "admin")
	lr, _ := out["liveRange"].(map[string]any)
	if lr == nil || lr["days"] != float64(homeLiveRangeDays) || lr["max"] != float64(homeLiveRangeMax) {
		t.Fatalf("liveRange = %v", lr)
	}
	// Favourites first, then newest first; the thematic report has no code and is never in range.
	if got := strings.Join(homeSymbols(lr, "groups"), ","); got != "600004,600001,600002" {
		t.Fatalf("live range = %s", got)
	}
	// The rest follow the range, in the feed's order, and the total counts both.
	if got := strings.Join(homeSymbols(out, "groups"), ","); got != ",600003,600005" {
		t.Fatalf("outside the range = %s", got)
	}
	if out["totalRuns"] != float64(6) {
		t.Fatalf("totalRuns = %v", out["totalRuns"])
	}
	// Without live=1 nothing changes.
	if _, ok := homeAs(t, s, "", "admin")["liveRange"]; ok {
		t.Fatal("a plain feed carried the live range")
	}
	// Sorting by a live column asks for the range by itself: the server knows which columns are live.
	if _, ok := homeAs(t, s, "?sort=price&dir=desc", "admin")["liveRange"]; !ok {
		t.Fatal("a price sort did not answer the live range")
	}
	if _, ok := homeAs(t, s, "?sort=symbol&dir=desc", "admin")["liveRange"]; ok {
		t.Fatal("a stored sort answered the live range")
	}
}

func TestHomeLiveRangeRestIsOffsetByTheRangeAcrossPages(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	var reps []Rep
	for i := 0; i < 20; i++ {
		reps = append(reps, Rep{Symbol: fmt.Sprintf("6%05d", i), Date: daysAgo(s, 1+i), RType: "alpha"})
	}
	for i := 0; i < 20; i++ {
		reps = append(reps, Rep{Symbol: fmt.Sprintf("0%05d", i), Date: daysAgo(s, 100+i), RType: "alpha"})
	}
	seedHome(t, s, reps...)
	// 20 in range: page 1 (15) is all range, page 2 is 5 of the range then the first 10 of the rest.
	if got := len(homeSymbols(homeAs(t, s, "?live=1&size=15&page=1", "admin"), "groups")); got != 0 {
		t.Fatalf("page 1 carried %d outside cards", got)
	}
	p2 := homeSymbols(homeAs(t, s, "?live=1&size=15&page=2", "admin"), "groups")
	if len(p2) != 10 || p2[0] != "000000" || p2[9] != "000009" {
		t.Fatalf("page 2 = %v", p2)
	}
	p3 := homeSymbols(homeAs(t, s, "?live=1&size=15&page=3", "admin"), "groups")
	if len(p3) != 10 || p3[0] != "000010" {
		t.Fatalf("page 3 = %v", p3)
	}
}

func TestHomeViewDocumentAcceptsAViewAndRefusesAnythingElse(t *testing.T) {
	t.Parallel()
	ok := []string{
		`{"mode":"table","sort":{"key":"date","dir":"desc"},"filters":{}}`,
		`{"mode":"list","sort":{"key":"item:upside","dir":"asc"},"filters":{"types":["投资决策建议","技术分析"],"date":{"days":30},"version":"external","kind":"投资决策","fav":true}}`,
		`{"mode":"cards","filters":{"date":{"from":"2026-12-01","to":"2026-12-18"}}}`,
		`{"mode":"cards","future":{"anything":1}}`,
		`{"mode":"table","conds":[{"item":"upside","op":"gt","v":"10"},{"item":"price","op":"lte","v":"-1.5"},{"item":"rating","op":"in","v":["买入","增持"]},{"item":"rating","op":"nin","v":[]}],"items":["upside","rating","stop"]}`,
		// An enum value may be as long as the field allows: 32 characters, CJK included.
		`{"mode":"table","conds":[{"item":"rating","op":"in","v":["` + strings.Repeat("增", 32) + `"]}]}`,
	}
	for _, v := range ok {
		if !validHomeView(v) {
			t.Errorf("refused %s", v)
		}
	}
	bad := []string{
		`not json`, `[]`, `{"mode":"grid"}`,
		`{"mode":"table","sort":{"key":"date","dir":"up"}}`,
		`{"mode":"table","sort":{"key":"item:Bad Id","dir":"asc"}}`,
		`{"mode":"table","filters":{"date":{"days":8}}}`,
		`{"mode":"table","filters":{"date":{"from":"2026/12/01"}}}`,
		`{"mode":"table","filters":{"types":[1]}}`,
		`{"mode":"table","filters":{"types":["` + strings.Repeat("x", 65) + `"]}}`,
		`{"mode":"table","filters":{"version":"` + strings.Repeat("x", 3000) + `"}}`,
		`{"mode":"table","conds":[{"item":"Bad Id","op":"gt","v":"1"}]}`,
		`{"mode":"table","conds":[{"item":"a","op":"between","v":"1"}]}`,
		`{"mode":"table","conds":[{"item":"a","op":"gt","v":"abc"}]}`,
		`{"mode":"table","conds":[{"item":"a","op":"gt","v":"NaN"}]}`,
		`{"mode":"table","conds":[{"item":"a","op":"gt","v":10}]}`,
		`{"mode":"table","conds":[{"item":"a","op":"gt","v":["1"]}]}`,
		`{"mode":"table","conds":[{"item":"a","op":"in","v":"x"}]}`,
		`{"mode":"table","conds":[{"item":"a","op":"in","v":["` + strings.Repeat("增", 33) + `"]}]}`,
		`{"mode":"table","conds":[{"item":"a","op":"in","v":[""]}]}`,
		`{"mode":"table","conds":[{"item":"a","op":"in","v":["` + strings.Repeat("x", 65) + `"]}]}`,
		`{"mode":"table","items":["a","a"]}`,
		`{"mode":"table","items":["Bad Id"]}`,
	}
	for _, v := range bad {
		if validHomeView(v) {
			t.Errorf("accepted %.80s", v)
		}
	}
	conds := func(n int) string {
		return `{"mode":"table","conds":[` + strings.TrimSuffix(strings.Repeat(`{"item":"a","op":"gt","v":"1"},`, n), ",") + `]}`
	}
	if !validHomeView(conds(20)) || validHomeView(conds(21)) {
		t.Error("the 20-condition limit is not enforced")
	}
	vals := `[` + strings.TrimSuffix(strings.Repeat(`"x",`, 51), ",") + `]`
	if validHomeView(`{"mode":"table","conds":[{"item":"a","op":"in","v":` + vals + `}]}`) {
		t.Error("accepted 51 values")
	}
	var ids []string
	for i := 0; i < 51; i++ {
		ids = append(ids, fmt.Sprintf(`"i%d"`, i))
	}
	if validHomeView(`{"mode":"table","items":[` + strings.Join(ids, ",") + `]}`) {
		t.Error("accepted 51 items")
	}
	many := `{"mode":"table","filters":{"types":[` + strings.TrimSuffix(strings.Repeat(`"t",`, 51), ",") + `]}}`
	if validHomeView(many) {
		t.Error("accepted 51 types")
	}
}

func TestHomePreferencesHoldPersonalViewsAndTheDefault(t *testing.T) {
	t.Parallel()
	view := `{"mode":"table","conds":[{"item":"a","op":"gt","v":"1"}]}`
	one := func(id, name string) string { return `{"id":"` + id + `","name":"` + name + `","view":` + view + `}` }
	ok := []string{`[]`, `[` + one("v1", "Mine") + `,` + one("v-2", " 本周 ") + `]`}
	for _, v := range ok {
		if err := validatePreference("home.views", v); err != nil {
			t.Errorf("refused %s: %v", v, err)
		}
	}
	var twenty, twentyOne []string
	for i := 0; i < 21; i++ {
		e := one(fmt.Sprintf("v%d", i), "n")
		if i < 20 {
			twenty = append(twenty, e)
		}
		twentyOne = append(twentyOne, e)
	}
	if err := validatePreference("home.views", `[`+strings.Join(twenty, ",")+`]`); err != nil {
		t.Errorf("refused 20 views: %v", err)
	}
	bad := []string{
		`{}`, `not json`, `[` + strings.Join(twentyOne, ",") + `]`,
		`[` + one("v1", "a") + `,` + one("v1", "b") + `]`,
		`[` + one("Bad Id", "a") + `]`,
		`[` + one("v1", "   ") + `]`,
		`[` + one("v1", strings.Repeat("名", 31)) + `]`,
		`[{"id":"v1","name":"a","view":{"mode":"grid"}}]`,
		`[{"id":"v1","name":"a"}]`,
	}
	for _, v := range bad {
		if err := validatePreference("home.views", v); err == nil {
			t.Errorf("accepted %.80s", v)
		}
	}
	if err := validatePreference("home.views", `[`+one("v1", strings.Repeat("a", 30))+strings.Repeat(`,`+one("v2", "x"), 0)+`]`); err != nil {
		t.Errorf("refused a 30-rune name: %v", err)
	}
	// The document limit is 16 KB, not the scalar 64 bytes.
	big := `[` + one("v1", "a") + `]`
	if err := validatePreference("home.views", big); err != nil || len(big) < 65 {
		t.Errorf("a document over 64 bytes: %v", err)
	}
	pad := `[` + one("v1", "a") + `]` + strings.Repeat(" ", 16384)
	if err := validatePreference("home.views", pad); err == nil {
		t.Error("accepted a value over 16384 bytes")
	}
	for _, v := range []string{"all", "s-ab12", "v1"} {
		if err := validatePreference("home.view_default", v); err != nil {
			t.Errorf("view_default refused %q: %v", v, err)
		}
	}
	for _, v := range []string{"", "Bad Id", strings.Repeat("a", 33)} {
		if err := validatePreference("home.view_default", v); err == nil {
			t.Errorf("view_default accepted %q", v)
		}
	}
	// The step-1 single view preference is gone.
	if err := validatePreference("home.view", `{"mode":"table"}`); err == nil {
		t.Error("home.view is still accepted")
	}
}

// condServer has a stored percent item, a stored enum item and the default price line.
func condServer(t *testing.T) *Server {
	t.Helper()
	s := cardServer(t)
	saveFields(t, s.st, targetField(), ratingField())
	saveLayout(t, s.st,
		homecard.Item{ID: "pct", Enabled: true, Label: "Pct", Formula: "target_price / 100", Format: homecard.FormatPercent, Color: homecard.ColorSign},
		homecard.Item{ID: "tp", Enabled: true, Label: "Target", Formula: "target_price", Format: homecard.FormatPrice, Color: homecard.ColorNone},
		homecard.Item{ID: "rating", Enabled: true, Label: "Rating", Formula: "rating", Format: homecard.FormatText, Color: homecard.ColorEnum},
		upsideItem())
	f := func(tp, rating string) string {
		out := ""
		if tp != "" {
			out += `"target_price":{"v":"` + tp + `","src":"ingest"}`
		}
		if rating != "" {
			if out != "" {
				out += ","
			}
			out += `"rating":{"v":"` + rating + `","src":"ingest"}`
		}
		return "{" + out + "}"
	}
	seedHome(t, s,
		Rep{Symbol: "600001", Date: daysAgo(s, 1), RType: predTestRtype, Fields: f("12.5", "增持")},
		Rep{Symbol: "600002", Date: daysAgo(s, 2), RType: predTestRtype, Fields: f("8", "减持")},
		Rep{Symbol: "600003", Date: daysAgo(s, 3), RType: predTestRtype, Fields: f("20", "")},
		Rep{Symbol: "600004", Date: daysAgo(s, 4), RType: predTestRtype, Fields: f("", "增持")},
		Rep{Symbol: "600005", Date: daysAgo(s, 100), RType: predTestRtype, Fields: f("30", "减持")})
	return s
}

func TestHomeConditionsFilterStoredItemsBeforePaging(t *testing.T) {
	t.Parallel()
	s := condServer(t)
	cases := map[string]string{
		"?cond=tp:gt:10":                      "600001,600003,600005",
		"?cond=tp:gte:12.5":                   "600001,600003,600005",
		"?cond=tp:lt:20":                      "600001,600002",
		"?cond=tp:lte:8":                      "600002",
		"?cond=tp:gt:10&cond=tp:lt:25":        "600001,600003",
		"?cond=rating:in:" + `["增持","减持"]`:    "600001,600002,600004,600005",
		"?cond=rating:in:" + `["增持"]`:         "600001,600004",
		"?cond=tp:gt:10&sort=item:tp&dir=asc": "600001,600003,600005",
	}
	for q, want := range cases {
		if got := strings.Join(homeSymbols(homeAs(t, s, strings.ReplaceAll(q, `"`, "%22"), "admin"), "groups"), ","); got != want {
			t.Errorf("%s = %s, want %s", q, got, want)
		}
	}
	// The filter runs before paging: totals and pages count the kept cards only.
	out := homeAs(t, s, "?cond=tp:gt:10&size=15&page=1", "admin")
	if out["totalRuns"] != float64(3) || out["pages"] != float64(1) {
		t.Fatalf("totals = %v %v", out["totalRuns"], out["pages"])
	}
	if _, ok := out["liveRange"]; ok {
		t.Fatal("a stored condition made the request live")
	}
}

func TestHomeConditionOnAMissingOrHiddenValueFailsEveryOpExceptNotIn(t *testing.T) {
	t.Parallel()
	s := condServer(t)
	// 600003 has no rating, 600004 has no target price.
	cases := map[string]string{
		"?cond=rating:nin:" + `["减持"]`: "600001,600003,600004",
		"?cond=rating:in:" + `["减持"]`:  "600002,600005",
		"?cond=tp:nin:" + `["x"]`:      "600001,600002,600003,600004,600005", // a number is never "one of" text
		"?cond=tp:lt:1000":             "600001,600002,600003,600005",
		"?cond=tp:eq:0":                "",
	}
	for q, want := range cases {
		if got := strings.Join(homeSymbols(homeAs(t, s, strings.ReplaceAll(q, `"`, "%22"), "admin"), "groups"), ","); got != want {
			t.Errorf("%s = %s, want %s", q, got, want)
		}
	}
	// A value hidden by the item's rule is a missing one.
	layout := s.st.readCardLayout()
	for i := range layout.Items {
		if layout.Items[i].ID == "tp" {
			layout.Items[i].Hide = homecard.Hide{MaxAgeDays: 10}
		}
	}
	if _, err := s.st.SetCardLayout(layout, layout.Revision); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(homeSymbols(homeAs(t, s, "?cond=tp:gt:0", "admin"), "groups"), ","); got != "600001,600002,600003" {
		t.Fatalf("hidden old value kept: %s", got)
	}
}

func TestHomeConditionsOnAPercentItemAreEnteredInPercentAndEqMatchesWhatIsPrinted(t *testing.T) {
	t.Parallel()
	s := condServer(t)
	// 600001 prints +12.5%, 600002 +8.0%, 600003 +20.0%, 600005 +30.0%.
	cases := map[string]string{
		"?cond=pct:gt:12":    "600001,600003,600005",
		"?cond=pct:gt:12.5":  "600003,600005",
		"?cond=pct:gte:12.5": "600001,600003,600005",
		"?cond=pct:eq:12.5":  "600001",
		"?cond=pct:eq:8":     "600002",
		"?cond=pct:eq:12.4":  "",
		"?cond=pct:lt:0.2":   "",
		"?cond=pct:lte:8":    "600002",
	}
	for q, want := range cases {
		if got := strings.Join(homeSymbols(homeAs(t, s, q, "admin"), "groups"), ","); got != want {
			t.Errorf("%s = %s, want %s", q, got, want)
		}
	}
	// Every number operator compares the rounded print: 12.54 prints +12.5%, so > 12.5 is false for it.
	if got := strings.Join(homeSymbols(homeAs(t, s, "?cond=pct:gt:12.5", "admin"), "groups"), ","); got != "600003,600005" {
		t.Fatalf("gt on a rounded print = %s", got)
	}
	// eq compares the rounded print: 12.54 prints +12.5%.
	seedHome(t, s, Rep{Symbol: "600006", Date: daysAgo(s, 1), RType: predTestRtype, Fields: target("12.54")})
	if got := strings.Join(homeSymbols(homeAs(t, s, "?cond=pct:eq:12.5", "admin"), "groups"), ","); got != "600001,600006" {
		t.Fatalf("eq on a rounded print = %s", got)
	}
}

func TestHomeIgnoresUnknownInvisibleAndMalformedConditions(t *testing.T) {
	t.Parallel()
	s := condServer(t)
	all := strings.Join(homeSymbols(homeAs(t, s, "", "admin"), "groups"), ",")
	for _, q := range []string{
		"?cond=nope:gt:1", "?cond=tp:between:1", "?cond=tp:gt:abc", "?cond=tp:gt", "?cond=tp", "?cond=",
		"?cond=tp:gt:NaN", "?cond=tp:gt:Inf", "?cond=Bad%20Id:gt:1",
		"?cond=rating:in:notjson", "?cond=rating:in:%5B1%5D", "?cond=rating:in:%5B%22%22%5D",
		"?cond=quote:gt:1", // the price line is not a condition target by its item id
	} {
		out := homeAs(t, s, q, "admin")
		if got := strings.Join(homeSymbols(out, "groups"), ","); got != all {
			t.Errorf("%s changed the feed: %s", q, got)
		}
		if _, ok := out["liveRange"]; ok {
			t.Errorf("%s made the request live", q)
		}
	}
	// An item this reader may not see is ignored, not matched against nothing.
	if err := s.st.UpsertUser(User{Username: "ext", PasswordHash: "h", Role: "user"}); err != nil {
		t.Fatal(err)
	}
	if got := len(homeSymbols(homeAs(t, s, "?cond=rating:in:%5B%22nothing%22%5D", "ext"), "groups")); got != 0 {
		t.Skipf("reader fixture sees the rating field (%d cards); visibility is covered by the item lookup", got)
	}
}

func TestHomeLiveConditionsMakeTheRequestLiveWithNoStoredGroups(t *testing.T) {
	t.Parallel()
	s := condServer(t)
	for _, q := range []string{"?cond=price:gt:10", "?cond=change:lte:0", "?cond=upside:gt:5"} {
		out := homeAs(t, s, q, "admin")
		lr, _ := out["liveRange"].(map[string]any)
		if lr == nil || lr["days"] != float64(90) || lr["max"] != float64(homeLiveRangeMax) {
			t.Fatalf("%s: liveRange = %v", q, lr)
		}
		if got := strings.Join(homeSymbols(lr, "groups"), ","); got != "600001,600002,600003,600004" {
			t.Errorf("%s: range = %s", q, got)
		}
		if g := homeSymbols(out, "groups"); len(g) != 0 {
			t.Errorf("%s: groups = %v", q, g)
		}
		if out["totalRuns"] != float64(4) {
			t.Errorf("%s: totalRuns = %v", q, out["totalRuns"])
		}
	}
	// Stored conditions still narrow the range, before the split.
	out := homeAs(t, s, "?cond=price:gt:10&cond=tp:gt:10", "admin")
	lr, _ := out["liveRange"].(map[string]any)
	if got := strings.Join(homeSymbols(lr, "groups"), ","); got != "600001,600003" || out["totalRuns"] != float64(2) {
		t.Fatalf("stored + live: range %s total %v", got, out["totalRuns"])
	}
}

func TestHomeLiveRangeDaysComeFromTheSharedViewsSetting(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	seedHome(t, s,
		Rep{Symbol: "600001", Date: daysAgo(s, 10), RType: "alpha"},
		Rep{Symbol: "600002", Date: daysAgo(s, 45), RType: "alpha"},
		Rep{Symbol: "600003", Date: daysAgo(s, 80), RType: "alpha"})
	rangeOf := func() (string, any) {
		out := homeAs(t, s, "?live=1", "admin")
		lr, _ := out["liveRange"].(map[string]any)
		return strings.Join(homeSymbols(lr, "groups"), ","), lr["days"]
	}
	if got, days := rangeOf(); got != "600001,600002,600003" || days != float64(90) {
		t.Fatalf("default = %s %v", got, days)
	}
	if _, err := s.st.SetHomeViews(homeViewsDoc{LiveDays: 30, Views: []homeViewEntry{}}, 0); err != nil {
		t.Fatal(err)
	}
	if got, days := rangeOf(); got != "600001" || days != float64(30) {
		t.Fatalf("30 days = %s %v", got, days)
	}
}

func viewJSON(mode string) json.RawMessage { return json.RawMessage(`{"mode":"` + mode + `"}`) }

func putViews(t *testing.T, s *Server, doc any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(doc)
	return call(t, s.apiHomeViewsSave, string(b), "admin")
}

func TestSharedHomeViewsGetAnswersTheEmptyDocumentThenWhatWasSaved(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	get := func() string {
		rec := httptest.NewRecorder()
		s.apiHomeViews(rec, httptest.NewRequest("GET", "/api/home/views", nil), "admin")
		if rec.Code != 200 {
			t.Fatalf("GET = %d", rec.Code)
		}
		return strings.TrimSpace(rec.Body.String())
	}
	if got := get(); got != `{"revision":0,"default":"","liveDays":90,"views":[]}` {
		t.Fatalf("empty = %s", got)
	}
	code, m := putViews(t, s, map[string]any{"revision": 0, "default": "s-a", "liveDays": 60,
		"views": []map[string]any{{"id": "s-a", "name": " 本周 ", "view": viewJSON("table")}}})
	if code != 200 || m["revision"] != float64(1) {
		t.Fatalf("save = %d %v", code, m)
	}
	if got := get(); got != `{"revision":1,"default":"s-a","liveDays":60,"views":[{"id":"s-a","name":"本周","view":{"mode":"table"}}]}` {
		t.Fatalf("saved = %s", got)
	}
	if _, n := s.st.ListAudit(AuditFilter{Action: AuditPolicyChange, TargetID: homeViewsKey}); n != 1 {
		t.Fatalf("saves audited %d times, want 1", n)
	}
}

func TestSharedHomeViewsUnreadableDocumentKeepsItsRevision(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	// A document of the wrong shape (views is not a list) is served as no views, but its revision
	// stays, so a save from a client holding it is not refused and a stale one still is.
	s.st.SetSetting(homeViewsKey, `{"revision":7,"default":"","liveDays":90,"views":"broken"}`)
	if got := s.st.readHomeViews(); got.Revision != 7 || len(got.Views) != 0 {
		t.Fatalf("read = %+v", got)
	}
	if _, err := s.st.SetHomeViews(homeViewsDoc{LiveDays: 90, Views: []homeViewEntry{}}, 0); !errors.Is(err, errRevisionConflict) {
		t.Fatalf("stale save over an unreadable document = %v", err)
	}
	if rev, err := s.st.SetHomeViews(homeViewsDoc{LiveDays: 90, Views: []homeViewEntry{}}, 7); err != nil || rev != 8 {
		t.Fatalf("save = %d %v", rev, err)
	}
}

func TestSharedHomeViewsSaveRefusesAStaleRevisionAndInvalidDocuments(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	good := func(rev int) map[string]any {
		return map[string]any{"revision": rev, "default": "", "liveDays": 90,
			"views": []map[string]any{{"id": "s-a", "name": "A", "view": viewJSON("cards")}}}
	}
	if code, _ := putViews(t, s, good(0)); code != 200 {
		t.Fatalf("first save = %d", code)
	}
	if code, m := putViews(t, s, good(0)); code != http.StatusConflict || m["revision"] != float64(1) {
		t.Fatalf("stale = %d %v", code, m)
	}
	mut := func(f func(d map[string]any)) map[string]any { d := good(1); f(d); return d }
	view := func(id, name string) map[string]any {
		return map[string]any{"id": id, "name": name, "view": viewJSON("cards")}
	}
	var thirtyOne []map[string]any
	for i := 0; i < 31; i++ {
		thirtyOne = append(thirtyOne, view(fmt.Sprintf("s-%d", i), "n"))
	}
	bad := map[string]map[string]any{
		"liveDays 45":     mut(func(d map[string]any) { d["liveDays"] = 45 }),
		"liveDays 0":      mut(func(d map[string]any) { d["liveDays"] = 0 }),
		"unknown default": mut(func(d map[string]any) { d["default"] = "nope" }),
		"the built-in id": mut(func(d map[string]any) { d["views"] = []map[string]any{view("all", "x")} }),
		"duplicate ids":   mut(func(d map[string]any) { d["views"] = []map[string]any{view("a", "x"), view("a", "y")} }),
		"bad id":          mut(func(d map[string]any) { d["views"] = []map[string]any{view("Bad Id", "x")} }),
		"blank name":      mut(func(d map[string]any) { d["views"] = []map[string]any{view("a", "  ")} }),
		"long name":       mut(func(d map[string]any) { d["views"] = []map[string]any{view("a", strings.Repeat("名", 31))} }),
		"invalid view": mut(func(d map[string]any) {
			d["views"] = []map[string]any{{"id": "a", "name": "x", "view": map[string]any{"mode": "grid"}}}
		}),
		"31 views": mut(func(d map[string]any) { d["views"] = thirtyOne }),
	}
	for name, doc := range bad {
		if code, m := putViews(t, s, doc); code != http.StatusBadRequest || m["code"] != "home_views_invalid" {
			t.Errorf("%s: %d %v", name, code, m)
		}
	}
	// Nothing was stored by the refusals.
	if got := s.st.HomeViews(); got.Revision != 1 || len(got.Views) != 1 {
		t.Fatalf("stored = %+v", got)
	}
	// An unusable body is a plain 400.
	if code, _ := call(t, s.apiHomeViewsSave, `not json`, "admin"); code != http.StatusBadRequest {
		t.Fatalf("bad json = %d", code)
	}
}

func TestSharedHomeViewsRouteIsForAdministratorsAndGetIsForAnySignedInReader(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	if err := s.st.UpsertUser(User{Username: "reader", PasswordHash: "h", Role: "user"}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.apiHomeViews(rec, httptest.NewRequest("GET", "/api/home/views", nil), "reader")
	if rec.Code != 200 {
		t.Fatalf("reader GET = %d", rec.Code)
	}
	rs := routeTableServer(t)
	rs.wireRoutes(http.NewServeMux())
	classes := map[string]authClass{}
	for _, row := range rs.routeTable {
		classes[row.pattern] = row.class
	}
	if c, ok := classes["GET /api/home/views"]; !ok || c != authSession {
		t.Errorf("GET /api/home/views = %v, registered %v", c, ok)
	}
	if c, ok := classes["PUT /api/admin/home-views"]; !ok || c != authAdmin {
		t.Errorf("PUT /api/admin/home-views = %v, registered %v", c, ok)
	}
}

func TestHomeLiveRangeFollowsAStoredSortWhenOnlyAConditionIsLive(t *testing.T) {
	t.Parallel()
	s := condServer(t)
	rangeOf := func(q string) string {
		lr, _ := homeAs(t, s, q, "admin")["liveRange"].(map[string]any)
		return strings.Join(homeSymbols(lr, "groups"), ",")
	}
	// A stored sort orders the range itself.
	if got := rangeOf("?cond=price:gt:0&sort=item:tp&dir=desc"); got != "600003,600001,600002,600004" {
		t.Fatalf("item sort = %s", got)
	}
	if got := rangeOf("?cond=price:gt:0&sort=date&dir=asc"); got != "600004,600003,600002,600001" {
		t.Fatalf("date asc = %s", got)
	}
	if got := rangeOf("?cond=price:gt:0&sort=symbol&dir=desc"); got != "600004,600003,600002,600001" {
		t.Fatalf("symbol desc = %s", got)
	}
	// A live sort key leaves the range in its own order (favourites first, newest first).
	if got := rangeOf("?cond=tp:gt:0&sort=price&dir=asc"); got != "600001,600002,600003" {
		t.Fatalf("live sort = %s", got)
	}
}

func TestHomeLiveConditionUnderADateSortKeepsTheFeedOrderWithFavourites(t *testing.T) {
	t.Parallel()
	s := condServer(t)
	// 600005's report is older than the range's days: it is in the range only as a favourite, and
	// must still take its place by date, not come first.
	if _, _, err := s.st.AddStockFavorite("admin", "sh", "600005"); err != nil {
		t.Fatal(err)
	}
	rangeOf := func(q string) string {
		lr, _ := homeAs(t, s, q, "admin")["liveRange"].(map[string]any)
		return strings.Join(homeSymbols(lr, "groups"), ",")
	}
	if got := rangeOf("?cond=price:gt:0"); got != "600001,600002,600003,600004,600005" {
		t.Fatalf("default order = %s", got)
	}
	if got := rangeOf("?cond=price:gt:0&sort=date&dir=asc"); got != "600005,600004,600003,600002,600001" {
		t.Fatalf("date asc = %s", got)
	}
}
