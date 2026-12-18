package homecard

import (
	"sort"
	"testing"
)

var sortTypes = map[string]string{"expected_price": "price", "report_price": "price", "rating": "enum", "note": "text"}

func parsed(t *testing.T, it Item) Parsed {
	t.Helper()
	items := Usable(Config{Items: []Item{it}}, sortTypes, nil)
	if len(items) != 1 {
		t.Fatalf("item %s did not parse", it.ID)
	}
	return items[0]
}

func TestStoredValueEvaluatesFormulasLikeTheCard(t *testing.T) {
	it := parsed(t, Item{ID: "gap", Enabled: true, Formula: "expected_price / report_price - 1"})
	got, ok := StoredValue(it, sortTypes, map[string]Value{
		"expected_price": {V: "11", D: "2026-12-01"}, "report_price": {V: "10", D: "2026-12-01"},
	}, "2026-12-18")
	if !ok || !got.IsNum || got.Num < 0.0999 || got.Num > 0.1001 {
		t.Fatalf("got %+v %v", got, ok)
	}
	rating := parsed(t, Item{ID: "rating", Enabled: true, Formula: "rating"})
	if got, ok := StoredValue(rating, sortTypes, map[string]Value{"rating": {V: "增持", D: "2026-12-01"}}, "2026-12-18"); !ok || got.Str != "增持" {
		t.Fatalf("rating = %+v %v", got, ok)
	}
}

func TestStoredValueIsMissingWhenAnOperandIsMissingOrLiveOrHidden(t *testing.T) {
	gap := parsed(t, Item{ID: "gap", Enabled: true, Formula: "expected_price / report_price - 1"})
	if _, ok := StoredValue(gap, sortTypes, map[string]Value{"expected_price": {V: "11", D: "2026-12-01"}}, "2026-12-18"); ok {
		t.Fatal("a missing operand produced a value")
	}
	live := parsed(t, Item{ID: "up", Enabled: true, Formula: "expected_price / live - 1"})
	if _, ok := StoredValue(live, sortTypes, map[string]Value{"expected_price": {V: "11", D: "2026-12-01"}}, "2026-12-18"); ok {
		t.Fatal("a live formula was evaluated on the server")
	}
	if !UsesLiveRef(live) || UsesLiveRef(gap) {
		t.Fatal("UsesLiveRef disagrees with the formula")
	}
	vals := map[string]Value{"expected_price": {V: "11", D: "2026-12-01", H: "2026-12-10"}, "report_price": {V: "10", D: "2026-12-01"}}
	horizon := gap
	horizon.Hide = Hide{AfterHorizon: true}
	if _, ok := StoredValue(horizon, sortTypes, vals, "2026-12-18"); ok {
		t.Fatal("a value past its horizon was not hidden")
	}
	if _, ok := StoredValue(horizon, sortTypes, vals, "2026-12-09"); !ok {
		t.Fatal("a value inside its horizon was hidden")
	}
	aged := gap
	aged.Hide = Hide{MaxAgeDays: 10}
	if _, ok := StoredValue(aged, sortTypes, vals, "2026-12-18"); ok {
		t.Fatal("a value older than maxAgeDays was not hidden")
	}
	if _, ok := StoredValue(aged, sortTypes, vals, "2026-12-11"); !ok {
		t.Fatal("a value exactly maxAgeDays old was hidden")
	}
	if _, ok := StoredValue(Parsed{Item: Item{ID: BuiltinQuote, Builtin: BuiltinQuote}}, sortTypes, vals, "2026-12-18"); ok {
		t.Fatal("the price item has a stored value")
	}
}

func TestSortKeysOrderNumbersEnumsAndTextWithMissingLast(t *testing.T) {
	enum := []string{"买入", "增持", "中性", "减持"}
	keys := []SortKey{
		{Present: true, Num: 3}, {}, {Present: true, Num: -1}, {Present: true, Num: 10},
	}
	asc := append([]SortKey(nil), keys...)
	sort.SliceStable(asc, func(i, j int) bool { return asc[i].Less(asc[j], false) })
	if asc[0].Num != -1 || asc[2].Num != 10 || asc[3].Present {
		t.Fatalf("ascending = %+v", asc)
	}
	desc := append([]SortKey(nil), keys...)
	sort.SliceStable(desc, func(i, j int) bool { return desc[i].Less(desc[j], true) })
	if desc[0].Num != 10 || desc[2].Num != -1 || desc[3].Present {
		t.Fatalf("descending = %+v (missing must stay last)", desc)
	}
	// An enum sorts by its place in the field's list; ascending follows the list.
	k1 := EnumSortKey("中性", enum)
	k2 := EnumSortKey("买入", enum)
	if !k2.Less(k1, false) || !k1.Less(k2, true) {
		t.Fatal("enum order does not follow the list")
	}
	if EnumSortKey("其他", enum).Present {
		t.Fatal("a value outside the list sorted as present")
	}
	a, b := SortKey{Present: true, Str: "a", IsStr: true}, SortKey{Present: true, Str: "b", IsStr: true}
	if !a.Less(b, false) || a.Less(b, true) {
		t.Fatal("text order")
	}
	if a.Less(a, false) || a.Less(a, true) {
		t.Fatal("equal keys must not be less")
	}
}
