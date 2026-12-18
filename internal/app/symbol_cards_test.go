package app

// The omnibox's suggestions carry the same card values the home feed shows (ADR 0052), so the
// dropdown and the cards read one configuration.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/config"
)

func symbolsAs(t *testing.T, s *Server, req *http.Request) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	s.apiSymbols(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("apiSymbols → %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func symbolEntry(t *testing.T, out map[string]any, symbol string) map[string]any {
	t.Helper()
	list, _ := out["symbols"].([]any)
	for _, e := range list {
		m, _ := e.(map[string]any)
		if m["symbol"] == symbol {
			return m
		}
	}
	t.Fatalf("no suggestion for %s in %v", symbol, out)
	return nil
}

func symbolCardServer(t *testing.T) *Server {
	t.Helper()
	s := cardServer(t)
	s.cfg = &config.Config{SecretKey: "test-secret"}
	return s
}

// A session caller gets the layout once and each suggestion's values, exactly as its home card has them.
func TestSymbolSuggestionsCarryTheirHomeCardValues(t *testing.T) {
	t.Parallel()
	s := symbolCardServer(t)
	saveFields(t, s.st, ratingField())
	seedLedgerFor(t, s, "600160", "2026-10-17", `# body\n- 评级：增持`)
	saveLayout(t, s.st, upsideItem(), ratingItem())

	out := symbolsAs(t, s, sessionForPath(t, s, "admin", "GET /api/symbols", "/api/symbols?q=600160&limit=10"))
	cards, _ := out["cards"].(map[string]any)
	if items, _ := cards["items"].([]any); len(items) != 3 {
		t.Fatalf("cards = %v, want the quote and both items", cards)
	}
	if cards["today"] == "" || cards["today"] == nil {
		t.Fatalf("cards = %v, want today for the hide rules", cards)
	}
	e := symbolEntry(t, out, "600160")
	if e["market"] != "sh" {
		t.Fatalf("market = %v, want sh for the quote batch", e["market"])
	}
	fields, _ := e["fields"].(map[string]any)
	home, _ := homeCard(t, homeAs(t, s, "", "admin"), "600160")["fields"].(map[string]any)
	got, _ := json.Marshal(fields)
	want, _ := json.Marshal(home)
	if string(got) != string(want) || len(fields) != 3 {
		t.Fatalf("suggestion fields = %s, home card fields = %s", got, want)
	}
}

// A reader who is not an administrator sees on a suggestion exactly what their home card shows:
// the same field access, scope and forecast policy decide both.
func TestSymbolSuggestionsFollowTheReadersOwnAccess(t *testing.T) {
	t.Parallel()
	s := symbolCardServer(t)
	if err := s.st.UpsertUser(User{Username: "reader", PasswordHash: "h", Role: "user"}); err != nil {
		t.Fatal(err)
	}
	saveFields(t, s.st, ratingField())
	seedLedgerFor(t, s, "600160", "2026-10-17", `# body\n- 评级：增持`)
	saveLayout(t, s.st, upsideItem(), ratingItem())

	out := symbolsAs(t, s, sessionForPath(t, s, "reader", "GET /api/symbols", "/api/symbols?q=600160"))
	home := homeAs(t, s, "", "reader")
	got, _ := json.Marshal(symbolEntry(t, out, "600160")["fields"])
	want, _ := json.Marshal(homeCard(t, home, "600160")["fields"])
	if string(got) != string(want) {
		t.Fatalf("reader's suggestion fields = %s, home card fields = %s", got, want)
	}
	gotCards, _ := out["cards"].(map[string]any)
	wantCards, _ := home["cards"].(map[string]any)
	gotItems, _ := json.Marshal(gotCards["items"])
	wantItems, _ := json.Marshal(wantCards["items"])
	if string(gotItems) != string(wantItems) {
		t.Fatalf("reader's items = %s, home items = %s", gotItems, wantItems)
	}
	if a := s.fieldAccessFor(context.Background(), "reader"); !a.ledger {
		f, _ := symbolEntry(t, out, "600160")["fields"].(map[string]any)
		if _, ok := f["expected_price"]; ok {
			t.Fatalf("a reader without forecast access got a ledger figure: %s", got)
		}
	}
}

// The values come from the newest day only, like the card's members, and never from a report the
// field does not apply to.
func TestSymbolSuggestionValuesComeFromTheNewestDay(t *testing.T) {
	t.Parallel()
	s := symbolCardServer(t)
	saveFields(t, s.st, ratingField())
	seedLedgerFor(t, s, "600160", "2026-10-17", `# body\n- 评级：增持`)
	if _, _, err := s.st.UpsertReport(Rep{Symbol: "600160", Date: "2026-10-18", RType: "other", Title: "later", MD: "- 评级：减持"}); err != nil {
		t.Fatal(err)
	}
	saveLayout(t, s.st, ratingItem())

	out := symbolsAs(t, s, sessionForPath(t, s, "admin", "GET /api/symbols", "/api/symbols?q=600160"))
	if fields, _ := symbolEntry(t, out, "600160")["fields"].(map[string]any); len(fields) != 0 {
		t.Fatalf("fields = %v, want none: the newest day has no report the field applies to", fields)
	}
}

// Card values are for people: a machine token gets the list it always got.
func TestSymbolSuggestionsForTokensCarryNoCards(t *testing.T) {
	t.Parallel()
	s := symbolCardServer(t)
	if err := s.st.CreateToken("query-token", "autocomplete", "query", ""); err != nil {
		t.Fatal(err)
	}
	seedLedgerFor(t, s, "600160", "2026-10-17", "# body")
	saveLayout(t, s.st, upsideItem())

	req := httptest.NewRequest("GET", "/api/symbols?q=600160", nil)
	req.Header.Set("Authorization", "Bearer query-token")
	out := symbolsAs(t, s, req)
	if _, ok := out["cards"]; ok {
		t.Fatalf("token caller got cards: %v", out)
	}
	e := symbolEntry(t, out, "600160")
	for _, k := range []string{"fields", "market"} {
		if _, ok := e[k]; ok {
			t.Fatalf("token caller got %s: %v", k, e)
		}
	}
}

// At most symbolCardsMax suggestions are priced, in one batch; the rest are listed without values.
func TestSymbolSuggestionCardsAreBounded(t *testing.T) {
	t.Parallel()
	s := symbolCardServer(t)
	saveFields(t, s.st, targetField())
	saveLayout(t, s.st)
	for i := 0; i < symbolCardsMax+2; i++ {
		sym := "6001" + string(rune('0'+i/10)) + string(rune('0'+i%10))
		if _, _, err := s.st.UpsertReport(Rep{Symbol: sym, Date: "2026-10-17", RType: predTestRtype, Title: "t" + sym}); err != nil {
			t.Fatal(err)
		}
	}
	out := symbolsAs(t, s, sessionForPath(t, s, "admin", "GET /api/symbols", "/api/symbols?q=6001&limit=20"))
	list, _ := out["symbols"].([]any)
	if len(list) != symbolCardsMax+2 {
		t.Fatalf("list = %d, want every match listed", len(list))
	}
	for i, e := range list {
		m, _ := e.(map[string]any)
		_, has := m["market"]
		if has != (i < symbolCardsMax) {
			t.Fatalf("suggestion %d market present = %v, want only the first %d", i, has, symbolCardsMax)
		}
	}
}

// One query for every suggestion's newest-day reports, scoped and without plumbing types.
func TestLatestDayReportsForSymbols(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	for _, r := range []Rep{
		{Symbol: "600160", Date: "2026-10-16", RType: "a", Title: "old"},
		{Symbol: "600160", Date: "2026-10-17", RType: "a", Title: "new1"},
		{Symbol: "600160", Date: "2026-10-17", RType: "b", Title: "new2"},
		{Symbol: "600519", Date: "2026-10-15", RType: "a", Title: "only"},
		{Symbol: "000001", Date: "2026-10-18", RType: "a", Title: "unasked"},
	} {
		if _, _, err := st.UpsertReport(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.LatestDayReportsForSymbols([]string{"600160", "600519", "600160"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string][]string{}
	for _, r := range got {
		titles[r.Symbol] = append(titles[r.Symbol], r.Title)
	}
	if len(titles["600160"]) != 2 || len(titles["600519"]) != 1 || len(titles["000001"]) != 0 {
		t.Fatalf("reports = %v", titles)
	}
	for _, r := range got {
		if r.Title == "old" {
			t.Fatalf("an older day was read: %v", titles)
		}
	}
}

// "Show more" pages through the suggestions: offset skips the ones already listed, in the same
// order, and each page's first symbolCardsMax carry their values.
func TestSymbolSuggestionsPage(t *testing.T) {
	t.Parallel()
	s := symbolCardServer(t)
	for i := 0; i < 5; i++ {
		sym := "60010" + string(rune('0'+i))
		if _, _, err := s.st.UpsertReport(Rep{Symbol: sym, Date: "2026-10-17", RType: predTestRtype, Title: "t" + sym}); err != nil {
			t.Fatal(err)
		}
	}
	codes := func(path string) []string {
		out := symbolsAs(t, s, sessionForPath(t, s, "admin", "GET /api/symbols", path))
		var got []string
		list, _ := out["symbols"].([]any)
		for _, e := range list {
			m, _ := e.(map[string]any)
			if _, ok := m["market"]; !ok {
				t.Fatalf("%s: suggestion %v carries no card", path, m)
			}
			got = append(got, m["symbol"].(string))
		}
		return got
	}
	all := codes("/api/symbols?q=6001&limit=5")
	first := codes("/api/symbols?q=6001&limit=3")
	rest := codes("/api/symbols?q=6001&limit=3&offset=3")
	if fmt.Sprint(append(first, rest...)) != fmt.Sprint(all) {
		t.Fatalf("pages %v + %v, want %v", first, rest, all)
	}
	if got, err := s.st.ListSymbolsPage("6001", 3, 4, nil); err != nil || len(got) != 1 {
		t.Fatalf("last page = %v %v", got, err)
	}
}
