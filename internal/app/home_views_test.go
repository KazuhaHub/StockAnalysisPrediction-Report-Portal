package app

import (
	"fmt"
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

func TestHomeViewPreferenceAcceptsAViewAndRefusesAnythingElse(t *testing.T) {
	t.Parallel()
	ok := []string{
		`{"mode":"table","sort":{"key":"date","dir":"desc"},"filters":{}}`,
		`{"mode":"list","sort":{"key":"item:upside","dir":"asc"},"filters":{"types":["投资决策建议","技术分析"],"date":{"days":30},"version":"external","kind":"投资决策","fav":true}}`,
		`{"mode":"cards","filters":{"date":{"from":"2026-12-01","to":"2026-12-18"}}}`,
		`{"mode":"cards","future":{"anything":1}}`,
	}
	for _, v := range ok {
		if err := validatePreference("home.view", v); err != nil {
			t.Errorf("refused %s: %v", v, err)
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
	}
	for _, v := range bad {
		if err := validatePreference("home.view", v); err == nil {
			t.Errorf("accepted %.80s", v)
		}
	}
	many := `{"mode":"table","filters":{"types":[` + strings.TrimSuffix(strings.Repeat(`"t",`, 51), ",") + `]}}`
	if err := validatePreference("home.view", many); err == nil {
		t.Error("accepted 51 types")
	}
	// The scalar preferences keep their 64-byte limit.
	if err := validatePreference("lang", "zh-CN"+strings.Repeat("x", 70)); err == nil {
		t.Error("lang took a long value")
	}
}
