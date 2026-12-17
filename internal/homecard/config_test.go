package homecard

import (
	"reflect"
	"testing"
)

var types = map[string]string{
	"expected_price": "price", "report_price": "price", "horizon_end": "date",
	"rating": "enum", "catalyst": "text", "pe_ttm": "number", "position_pct": "ratio",
}

func intp(n int) *int { return &n }

func item(id, label, formula, format, color string) Item {
	return Item{ID: id, Enabled: true, Label: label, Formula: formula, Format: format, Color: color}
}

func layout(items ...Item) Config {
	return Config{MaxVisible: 4, PhoneMax: 2, Items: append([]Item{{ID: BuiltinQuote, Builtin: BuiltinQuote, Enabled: true}}, items...)}
}

func TestDefaultShowsOnlyThePriceLineAndIsValid(t *testing.T) {
	d := Default()
	if err := Validate(d, types); err != nil {
		t.Fatalf("default invalid: %v", err)
	}
	if len(d.Items) != 1 || d.Items[0].Builtin != BuiltinQuote || !d.Items[0].Enabled {
		t.Fatalf("default = %+v", d)
	}
}

func TestNormalizePutsTheQuoteBackAndStripsBuiltins(t *testing.T) {
	c := Normalize(Config{Items: []Item{
		{ID: " up ", Label: " Upside ", Formula: " expected_price / live - 1 ", Enabled: true},
		{ID: BuiltinQuote, Builtin: BuiltinQuote, Label: "x", Formula: "1", Enabled: false},
	}})
	if c.Items[0].ID != "up" || c.Items[0].Label != "Upside" || c.Items[0].Formula != "expected_price / live - 1" {
		t.Fatalf("not trimmed: %+v", c.Items[0])
	}
	if c.Items[1] != (Item{ID: BuiltinQuote, Builtin: BuiltinQuote}) {
		t.Fatalf("built-in keeps only id and switch: %+v", c.Items[1])
	}
	if c := Normalize(Config{}); len(c.Items) != 1 || c.Items[0].Builtin != BuiltinQuote || c.Items[0].Enabled {
		t.Fatalf("missing quote is put back, switched off: %+v", c.Items)
	}
}

func TestValidateAcceptsEveryKindOfItem(t *testing.T) {
	c := layout(
		item("upside", "Upside", "expected_price / live - 1", FormatPercent, ColorSign),
		item("rating", "Rating", "rating", FormatText, ColorEnum),
		item("catalyst", "Catalyst", "catalyst", FormatText, ColorNone),
		item("horizon", "Horizon", "horizon_end", FormatText, ColorNone),
		Item{ID: "pe", Enabled: true, Label: "PE", Formula: "round(pe_ttm, 1)", Format: FormatNumber, Digits: intp(1), Color: ColorNone, Hide: Hide{AfterHorizon: true, MaxAgeDays: 30}},
	)
	if err := Validate(c, types); err != nil {
		t.Fatalf("refused: %v", err)
	}
}

func TestValidateNamesTheItemItRefuses(t *testing.T) {
	ok := item("upside", "Upside", "expected_price / live - 1", FormatPercent, ColorSign)
	for name, c := range map[string]struct {
		mutate func(it *Item)
		code   string
	}{
		"no label":            {func(it *Item) { it.Label = "" }, ErrLabel},
		"long label":          {func(it *Item) { it.Label = "abcdefghijklmnopqrstuvwxy" }, ErrLabel},
		"bad formula":         {func(it *Item) { it.Formula = "expcted_price / live" }, ErrFormula},
		"unknown format":      {func(it *Item) { it.Format = "money" }, ErrFormat},
		"number as text":      {func(it *Item) { it.Format = FormatText }, ErrFormat},
		"text as number":      {func(it *Item) { it.Formula = "rating"; it.Color = ColorNone }, ErrFormat},
		"digits out of range": {func(it *Item) { it.Digits = intp(7) }, ErrFormat},
		"unknown colour":      {func(it *Item) { it.Color = "red" }, ErrColor},
		"enum colour on math": {func(it *Item) { it.Color = ColorEnum }, ErrColor},
		"sign on text":        {func(it *Item) { it.Formula = "catalyst"; it.Format = FormatText }, ErrColor},
		"enum colour on text": {func(it *Item) { it.Formula = "catalyst"; it.Format = FormatText; it.Color = ColorEnum }, ErrColor},
		"negative age":        {func(it *Item) { it.Hide.MaxAgeDays = -1 }, ErrHide},
		"bad id":              {func(it *Item) { it.ID = "Up Side" }, ErrBadID},
		"takes the quote id":  {func(it *Item) { it.ID = BuiltinQuote }, ErrBadID},
	} {
		it := ok
		c.mutate(&it)
		err := Validate(layout(it), types)
		if err == nil || err.Code != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
			continue
		}
		if err.Code != ErrBadID && err.Item != "upside" {
			t.Errorf("%s: names %q", name, err.Item)
		}
	}
	if err := Validate(layout(ok, ok), types); err == nil || err.Code != ErrDuplicateID {
		t.Fatalf("duplicate: %v", err)
	}
	if err := Validate(Config{MaxVisible: 4, PhoneMax: 2, Items: []Item{ok}}, types); err == nil || err.Code != ErrBuiltin {
		t.Fatalf("no quote: %v", err)
	}
	for _, l := range []Config{{MaxVisible: 0, PhoneMax: 0}, {MaxVisible: 9, PhoneMax: 2}, {MaxVisible: 3, PhoneMax: 4}, {MaxVisible: 3, PhoneMax: 0}} {
		l.Items = layout().Items
		if err := Validate(l, types); err == nil || err.Code != ErrLayout {
			t.Errorf("layout %d/%d: %v", l.MaxVisible, l.PhoneMax, err)
		}
	}
	var many []Item
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
		it := ok
		it.ID = id
		many = append(many, it)
	}
	if err := Validate(layout(many...), types); err == nil || err.Code != ErrTooMany {
		t.Fatalf("nine on: %v", err)
	}
	many[8].Enabled = false
	if err := Validate(layout(many...), types); err != nil {
		t.Fatalf("eight on, one off: %v", err)
	}
}

func TestUsableSkipsBrokenAndHiddenItems(t *testing.T) {
	c := layout(
		item("upside", "Upside", "expected_price / live - 1", FormatPercent, ColorSign),
		item("gone", "Gone", "deleted_key * 2", FormatNumber, ColorNone),
		item("rating", "Rating", "rating", FormatText, ColorEnum),
		Item{ID: "off", Label: "Off", Formula: "pe_ttm", Format: FormatNumber, Color: ColorNone},
	)
	got := Usable(c, types, func(k string) bool { return k == "rating" })
	var ids []string
	for _, it := range got {
		ids = append(ids, it.ID)
	}
	if want := []string{BuiltinQuote, "upside"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("usable = %v, want %v", ids, want)
	}
	if !QuoteOn(got) || !UsesLive(got) {
		t.Fatal("quote and live are both in use")
	}
	if keys := Keys(got, "report_price"); !reflect.DeepEqual(keys, []string{"expected_price", "report_price"}) {
		t.Fatalf("keys = %v: live brings the report price in", keys)
	}
}

func TestResolveTakesTheNewestMemberThatCarriesTheKey(t *testing.T) {
	members := []Member{
		{ID: 10, RType: "decision", Date: "2026-12-01"},
		{ID: 30, RType: "decision", Date: "2026-12-15"}, // newest, but has no rating
		{ID: 20, RType: "deep", Date: "2026-12-16"},     // newer still, wrong type for rating
		{ID: 25, RType: "decision", Date: "2026-12-15"}, // same day as 30, lower id
	}
	held := map[int64]map[string]string{
		10: {"rating": "hold", "expected_price": "40"},
		20: {"rating": "buy"},
		25: {"rating": "add"},
		30: {"expected_price": "43.58"},
	}
	horizons := map[int64]string{30: "2027-06-30"}
	got := Resolve(members, []string{"rating", "expected_price", "missing"},
		func(key string) []string { return []string{"decision"} },
		func(id int64, key string) (string, bool) { v, ok := held[id][key]; return v, ok },
		func(id int64) string { return horizons[id] })
	want := map[string]Value{
		"rating":         {V: "add", R: 25, D: "2026-12-15"},
		"expected_price": {V: "43.58", R: 30, D: "2026-12-15", H: "2027-06-30"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
