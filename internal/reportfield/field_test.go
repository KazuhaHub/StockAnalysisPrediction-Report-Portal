package reportfield

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const decision = "投资决策建议"

func dict() Config {
	return WithSystem(Config{Fields: []Field{
		{Key: "rating", Label: "Rating", Type: "enum", RTypes: []string{decision}, Source: SourceExtract,
			EnumValues: []EnumValue{{"增持", ToneUp}, {"中性", ToneNeutral}, {"减持", ToneDown}},
			Rule:       &Rule{Kind: RuleLabel, Section: "投资摘要", Contains: "评级"}},
		{Key: "target_price", Label: "Target", Type: "price", RTypes: []string{decision}, Source: SourceIngest},
		{Key: "upside", Label: "Upside", Type: "ratio", RTypes: []string{decision}, Source: SourceExtract,
			Rule: &Rule{Kind: RuleLabel, Section: "投资摘要", Contains: "期望收益率"}},
		{Key: "position_pct", Label: "Position", Type: "ratio", RTypes: []string{decision}, Source: SourceIngest},
		{Key: "catalyst", Label: "Catalyst", Type: "text", RTypes: []string{decision}, Source: SourceIngest},
	}}, []string{decision})
}

func TestWithSystemPutsSystemFieldsFirstAndKeepsOnlyTheirOverrides(t *testing.T) {
	c := WithSystem(Config{Revision: 4, Fields: []Field{
		{Key: "rating", Label: "Rating", Type: "text"},
		// A stored system field may rename it and mark it internal; its type and source are fixed.
		{Key: ExpectedPrice, Label: "Fair value", Type: "text", Source: SourceIngest, InternalOnly: true},
	}}, []string{decision})
	var keys []string
	for _, f := range c.Fields {
		keys = append(keys, f.Key)
	}
	if want := []string{ExpectedPrice, ReportPrice, EntryPrice, HorizonEnd, "rating"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("order = %v, want %v", keys, want)
	}
	ep := c.Fields[0]
	if ep.Label != "Fair value" || !ep.InternalOnly || ep.Type != "price" || ep.Source != SourceSystem || !reflect.DeepEqual(ep.RTypes, []string{decision}) {
		t.Fatalf("expected_price = %+v", ep)
	}
	if c.Revision != 4 {
		t.Fatalf("revision lost: %d", c.Revision)
	}
	stored := ForStorage(c)
	if f := stored.Fields[0]; f.Type != "" || f.Source != "" || f.RTypes != nil || f.Label != "Fair value" {
		t.Fatalf("a stored system field keeps only what may change: %+v", f)
	}
}

func TestValidateRefusesWhatCannotBeUsed(t *testing.T) {
	ok := Field{Key: "rating", Label: "Rating", Type: "enum", RTypes: []string{decision}, Source: SourceIngest,
		EnumValues: []EnumValue{{"增持", ToneUp}}}
	if err := ValidateField(ok); err != nil {
		t.Fatalf("valid field refused: %v", err)
	}
	cases := map[string]func(f *Field){
		"uppercase key":       func(f *Field) { f.Key = "Rating" },
		"one-letter key":      func(f *Field) { f.Key = "r" },
		"reserved live":       func(f *Field) { f.Key = "live" },
		"system key":          func(f *Field) { f.Key = ExpectedPrice },
		"no label":            func(f *Field) { f.Label = "" },
		"unknown type":        func(f *Field) { f.Type = "money" },
		"no report type":      func(f *Field) { f.RTypes = nil },
		"unknown source":      func(f *Field) { f.Source = SourceSystem },
		"ingest with rule":    func(f *Field) { f.Rule = &Rule{Kind: RuleLabel, Contains: "x"} },
		"extract no rule":     func(f *Field) { f.Source = SourceExtract },
		"enum without values": func(f *Field) { f.EnumValues = nil },
		"duplicate enum":      func(f *Field) { f.EnumValues = []EnumValue{{"a", ToneUp}, {"a", ToneDown}} },
		"unknown tone":        func(f *Field) { f.EnumValues = []EnumValue{{"a", "red"}} },
		"values on a number":  func(f *Field) { f.Type = "number" },
	}
	for name, mutate := range cases {
		f := ok
		f.EnumValues = append([]EnumValue(nil), ok.EnumValues...)
		mutate(&f)
		if err := ValidateField(f); err == nil {
			t.Errorf("%s: accepted %+v", name, f)
		}
	}
	for name, r := range map[string]Rule{
		"label without text":   {Kind: RuleLabel},
		"label with pattern":   {Kind: RuleLabel, Contains: "x", Pattern: "(x)"},
		"no capture group":     {Kind: RuleRegex, Pattern: `x\d+`},
		"two capture groups":   {Kind: RuleRegex, Pattern: `(x)(\d+)`},
		"does not compile":     {Kind: RuleRegex, Pattern: `(x`},
		"pattern with section": {Kind: RuleRegex, Pattern: `(x)`, Section: "s"},
		"unknown kind":         {Kind: "xpath"},
	} {
		if err := ValidateRule(r); err == nil {
			t.Errorf("%s: accepted %+v", name, r)
		}
	}
	if err := Validate(Config{Fields: []Field{ok, ok}}); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("duplicate key: %v", err)
	}
}

func TestNormalizeValueKeepsDecimalsExact(t *testing.T) {
	price := Field{Type: "price"}
	ratio := Field{Type: "ratio"}
	for _, c := range []struct {
		f    Field
		in   string
		want string
		ok   bool
	}{
		{price, "43.58", "43.58", true},
		{price, " 1,234.50 ", "1234.50", true},
		{price, "+12", "12", true},
		{price, "-0.5", "-0.5", true},
		{price, "12元", "", false},
		{price, "1e3", "", false},
		{ratio, "22%", "0.22", true},
		{ratio, "-3.5％", "-0.035", true},
		{ratio, "0.22", "0.22", true},
		{ratio, "33.333333%", "0.33333333", true},
		{Field{Type: "date"}, "2027-06-30", "2027-06-30", true},
		{Field{Type: "date"}, "2027-02-30", "", false},
		{Field{Type: "date"}, "2027/06/30", "", false},
		{Field{Type: "enum", EnumValues: []EnumValue{{"增持", ToneUp}}}, "增持", "增持", true},
		{Field{Type: "enum", EnumValues: []EnumValue{{"增持", ToneUp}}}, "谨慎增持", "", false},
		{Field{Type: "text"}, "", "", false},
		{Field{Type: "text"}, strings.Repeat("a", MaxTextRunes+1), "", false},
	} {
		got, ok := NormalizeValue(c.f, c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("%s %q = %q,%v want %q,%v", c.f.Type, c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestForIngestStoresWhatItCanAndListsTheRest(t *testing.T) {
	sent := map[string]json.RawMessage{
		"target_price":   json.RawMessage(`43.58`),
		"position_pct":   json.RawMessage(`"15%"`),
		"catalyst":       json.RawMessage(`"Q1 deliveries"`),
		"rating":         json.RawMessage(`"减持"`), // sent beats the rule below
		"made_up":        json.RawMessage(`1`),
		ExpectedPrice:    json.RawMessage(`50`),
		"upside":         json.RawMessage(`{"v":1}`),
		"target_price_x": json.RawMessage(`null`),
	}
	md := "# 九号公司\n## 投资摘要\n- 评级：增持（维持）\n- 现价期望收益率：22%\n"
	got, ignored := ForIngest(dict(), decision, sent, md)
	want := map[string]Stored{
		"target_price": {V: "43.58", Src: SrcIngest},
		"position_pct": {V: "0.15", Src: SrcIngest},
		"catalyst":     {V: "Q1 deliveries", Src: SrcIngest},
		"rating":       {V: "减持", Src: SrcIngest},
		// upside was sent as an object, which is not a value, so the rule still fills it.
		"upside": {V: "0.22", Src: SrcRule, At: "投资摘要:4", Q: "- 现价期望收益率：22%"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stored = %#v\nwant %#v", got, want)
	}
	wantIgnored := []Ignored{
		{ExpectedPrice, IgnoredSystemField},
		{"made_up", IgnoredUnknownKey},
		{"target_price_x", IgnoredUnknownKey},
		{"upside", IgnoredInvalidValue},
	}
	if !reflect.DeepEqual(ignored, wantIgnored) {
		t.Fatalf("ignored = %v, want %v", ignored, wantIgnored)
	}
	// Another report type takes nothing, and says so for what it was sent.
	got, ignored = ForIngest(dict(), "个股深度", map[string]json.RawMessage{"target_price": json.RawMessage(`1`)}, md)
	if len(got) != 0 || !reflect.DeepEqual(ignored, []Ignored{{"target_price", IgnoredNotForRType}}) {
		t.Fatalf("other type: %v %v", got, ignored)
	}
}

func TestEncodeIsStableAndMatchesTheCoveragePattern(t *testing.T) {
	m := map[string]Stored{"b_key": {V: "2", Src: SrcIngest}, "a": {V: "1", Src: SrcRule, At: "s:3"}}
	enc := Encode(m)
	if enc != `{"a":{"v":"1","src":"rule","at":"s:3"},"b_key":{"v":"2","src":"ingest"}}` {
		t.Fatalf("encoded = %s", enc)
	}
	if Encode(nil) != "" || Decode("") != nil || Decode("not json") != nil {
		t.Fatal("empty and unreadable must both mean no fields")
	}
	if !reflect.DeepEqual(Decode(enc), m) {
		t.Fatalf("round trip = %v", Decode(enc))
	}
	if p := CoveragePattern("b_key"); p != `%"b\_key":{%` {
		t.Fatalf("pattern = %s", p)
	}
}

func TestDecodeSentNeverFailsOnAMalformedValue(t *testing.T) {
	for _, raw := range []string{``, `null`, ` null `} {
		if got, ignored := DecodeSent(json.RawMessage(raw)); got != nil || ignored != nil {
			t.Fatalf("%q: got %v %v, want nothing", raw, got, ignored)
		}
	}
	for _, raw := range []string{`""`, `[]`, `"{\"rating\":\"x\"}"`, `3`} {
		got, ignored := DecodeSent(json.RawMessage(raw))
		if got != nil || len(ignored) != 1 || ignored[0] != (Ignored{FieldsKey, IgnoredNotObject}) {
			t.Fatalf("%s: got %v %v, want one not_an_object", raw, got, ignored)
		}
	}
	got, ignored := DecodeSent(json.RawMessage(`{"rating":"x"}`))
	if len(got) != 1 || ignored != nil {
		t.Fatalf("object: %v %v", got, ignored)
	}
}
