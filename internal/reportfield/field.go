// Package reportfield is the report field dictionary of ADR 0052 section 1: named, typed values a
// report may carry, how an ingest's values are checked, and how a value is read out of a report's
// Markdown. It holds no storage; internal/app keeps the dictionary in meta and the values on the
// report row.
package reportfield

import (
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/cardformula"
)

// Sources.
const (
	SourceSystem  = "system"
	SourceIngest  = "ingest"
	SourceExtract = "extract"
)

// Rule kinds.
const (
	RuleLabel = "label"
	RuleRegex = "regex"
)

// Tones: what a value means, never a colour (the up/down colour convention is decided elsewhere).
const (
	ToneUp      = "up"
	ToneDown    = "down"
	ToneNeutral = "neutral"
)

// System field keys: read from the prediction ledger when shown, never stored on the report.
const (
	ExpectedPrice = "expected_price"
	EntryPrice    = "entry_price"
	ReportPrice   = "report_price"
	HorizonEnd    = "horizon_end"
)

// Limits.
const (
	MaxFields          = 64
	MaxLabelRunes      = 32
	MaxTextRunes       = 200
	MaxExtractedRunes  = 80
	MaxEnumValues      = 32
	MaxRuleTextRunes   = 64
	MaxRulePatternRune = 300
)

var (
	keyRe     = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)
	types     = []string{cardformula.TypePrice, cardformula.TypeRatio, cardformula.TypeNumber, cardformula.TypeText, cardformula.TypeEnum, cardformula.TypeDate}
	decimalRe = regexp.MustCompile(`^[+-]?\d+(\.\d+)?$`)
	isoDateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	tones     = []string{ToneUp, ToneDown, ToneNeutral}
	// A system field's label is empty until an administrator names it; the SPA shows a translated
	// name meanwhile, so the default reads right in every language.
	systemFields = []Field{
		{Key: ExpectedPrice, Type: cardformula.TypePrice},
		{Key: ReportPrice, Type: cardformula.TypePrice},
		{Key: EntryPrice, Type: cardformula.TypePrice},
		{Key: HorizonEnd, Type: cardformula.TypeDate},
	}
)

// EnumValue is one allowed value of an enum field.
type EnumValue struct {
	V    string `json:"v"`
	Tone string `json:"tone"`
}

// Rule reads a field out of a report's Markdown. What is taken follows from the field's type.
type Rule struct {
	Kind     string `json:"kind"`               // label | regex
	Section  string `json:"section,omitempty"`  // label: a heading containing this; empty = whole body
	Contains string `json:"contains,omitempty"` // label: the line containing this
	Pattern  string `json:"pattern,omitempty"`  // regex: RE2, exactly one capture group
}

// Field is one entry of the dictionary.
type Field struct {
	Key          string      `json:"key"`
	Label        string      `json:"label"`
	Type         string      `json:"type"`
	RTypes       []string    `json:"rtypes"`
	Source       string      `json:"source"`
	EnumValues   []EnumValue `json:"enumValues,omitempty"`
	Rule         *Rule       `json:"rule,omitempty"`
	InternalOnly bool        `json:"internalOnly"`
	Desc         string      `json:"desc,omitempty"`
}

// Config is the dictionary as stored.
type Config struct {
	Revision int     `json:"revision"`
	Fields   []Field `json:"fields"`
}

// IsSystem reports whether key names a system field.
func IsSystem(key string) bool {
	for _, f := range systemFields {
		if f.Key == key {
			return true
		}
	}
	return false
}

// WithSystem puts the system fields, in their fixed order and applying to systemRTypes, in front
// of the administrator's, keeping a stored label, description and internal-only flag for each.
func WithSystem(c Config, systemRTypes []string) Config {
	override := map[string]Field{}
	var own []Field
	for _, f := range c.Fields {
		if IsSystem(f.Key) {
			override[f.Key] = f
		} else {
			own = append(own, f)
		}
	}
	out := Config{Revision: c.Revision}
	for _, sf := range systemFields {
		f := sf
		f.Source = SourceSystem
		f.RTypes = append([]string(nil), systemRTypes...)
		if o, ok := override[f.Key]; ok {
			f.Label, f.InternalOnly, f.Desc = o.Label, o.InternalOnly, o.Desc
		}
		out.Fields = append(out.Fields, f)
	}
	out.Fields = append(out.Fields, own...)
	return out
}

// ForStorage reduces a dictionary to what is stored: for a system field only what an administrator
// may change about it.
func ForStorage(c Config) Config {
	out := Config{Revision: c.Revision}
	for _, f := range c.Fields {
		if IsSystem(f.Key) {
			out.Fields = append(out.Fields, Field{Key: f.Key, Label: f.Label, InternalOnly: f.InternalOnly, Desc: f.Desc})
		} else {
			out.Fields = append(out.Fields, f)
		}
	}
	return out
}

// TypesOf maps every key to its type: the dictionary a formula is checked against.
func TypesOf(c Config) map[string]string {
	out := make(map[string]string, len(c.Fields))
	for _, f := range c.Fields {
		out[f.Key] = f.Type
	}
	return out
}

// ByKey finds a field.
func ByKey(c Config, key string) (Field, bool) {
	for _, f := range c.Fields {
		if f.Key == key {
			return f, true
		}
	}
	return Field{}, false
}

// Normalize trims what an administrator typed.
func Normalize(c Config) Config {
	for i := range c.Fields {
		f := &c.Fields[i]
		f.Key = strings.TrimSpace(f.Key)
		f.Label = strings.TrimSpace(f.Label)
		f.Desc = strings.TrimSpace(f.Desc)
		seen := map[string]bool{}
		var rts []string
		for _, rt := range f.RTypes {
			if rt = strings.TrimSpace(rt); rt != "" && !seen[rt] {
				seen[rt] = true
				rts = append(rts, rt)
			}
		}
		sort.Strings(rts)
		f.RTypes = rts
		for j := range f.EnumValues {
			f.EnumValues[j].V = strings.TrimSpace(f.EnumValues[j].V)
		}
		if f.Rule != nil {
			f.Rule.Section = strings.TrimSpace(f.Rule.Section)
			f.Rule.Contains = strings.TrimSpace(f.Rule.Contains)
		}
	}
	return c
}

// Validate checks a dictionary as an administrator saves it. A system field may appear (to carry
// a label, description or the internal-only flag); nothing else about it is read.
func Validate(c Config) error {
	own := 0
	seen := map[string]bool{}
	for _, f := range c.Fields {
		if seen[f.Key] {
			return fmt.Errorf("the key %q is used twice", f.Key)
		}
		seen[f.Key] = true
		if utf8.RuneCountInString(f.Label) > MaxLabelRunes {
			return fmt.Errorf("%s: a label is at most %d characters", f.Key, MaxLabelRunes)
		}
		if IsSystem(f.Key) {
			continue
		}
		own++
		if err := ValidateField(f); err != nil {
			return err
		}
	}
	if own > MaxFields {
		return fmt.Errorf("at most %d fields", MaxFields)
	}
	return nil
}

// ValidateField checks one administrator-defined field, on save and before a dry run.
func ValidateField(f Field) error {
	if !keyRe.MatchString(f.Key) || f.Key == cardformula.Live {
		return fmt.Errorf("%q: a key is 2 to 32 lowercase letters, digits or underscores, starting with a letter, and not %q", f.Key, cardformula.Live)
	}
	if IsSystem(f.Key) {
		return fmt.Errorf("%s is a system field", f.Key)
	}
	if f.Label == "" {
		return fmt.Errorf("%s: a label is required", f.Key)
	}
	if !has(types, f.Type) {
		return fmt.Errorf("%s: unknown type %q", f.Key, f.Type)
	}
	if len(f.RTypes) == 0 {
		return fmt.Errorf("%s: choose at least one report type", f.Key)
	}
	switch f.Source {
	case SourceIngest:
		if f.Rule != nil {
			return fmt.Errorf("%s: an ingested field has no extraction rule", f.Key)
		}
	case SourceExtract:
		if f.Rule == nil {
			return fmt.Errorf("%s: an extracted field needs a rule", f.Key)
		}
		if err := ValidateRule(*f.Rule); err != nil {
			return fmt.Errorf("%s: %w", f.Key, err)
		}
	default:
		return fmt.Errorf("%s: unknown source %q", f.Key, f.Source)
	}
	if f.Type == cardformula.TypeEnum {
		if len(f.EnumValues) == 0 || len(f.EnumValues) > MaxEnumValues {
			return fmt.Errorf("%s: an enum field has 1 to %d values", f.Key, MaxEnumValues)
		}
		vals := map[string]bool{}
		for _, e := range f.EnumValues {
			if e.V == "" || utf8.RuneCountInString(e.V) > MaxLabelRunes || vals[e.V] {
				return fmt.Errorf("%s: enum values must be distinct, non-empty and at most %d characters", f.Key, MaxLabelRunes)
			}
			vals[e.V] = true
			if !has(tones, e.Tone) {
				return fmt.Errorf("%s: unknown tone %q", f.Key, e.Tone)
			}
		}
	} else if len(f.EnumValues) > 0 {
		return fmt.Errorf("%s: only an enum field has values", f.Key)
	}
	return nil
}

// ValidateRule checks an extraction rule on its own.
func ValidateRule(r Rule) error {
	switch r.Kind {
	case RuleLabel:
		if r.Contains == "" {
			return fmt.Errorf("say what the line contains")
		}
		if utf8.RuneCountInString(r.Contains) > MaxRuleTextRunes || utf8.RuneCountInString(r.Section) > MaxRuleTextRunes {
			return fmt.Errorf("a section or line text is at most %d characters", MaxRuleTextRunes)
		}
		if r.Pattern != "" {
			return fmt.Errorf("a label rule has no pattern")
		}
	case RuleRegex:
		if utf8.RuneCountInString(r.Pattern) > MaxRulePatternRune {
			return fmt.Errorf("a pattern is at most %d characters", MaxRulePatternRune)
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return fmt.Errorf("the pattern does not compile: %v", err)
		}
		if re.NumSubexp() != 1 {
			return fmt.Errorf("the pattern needs exactly one capture group, it has %d", re.NumSubexp())
		}
		if r.Section != "" || r.Contains != "" {
			return fmt.Errorf("a pattern rule has no section or line text")
		}
	default:
		return fmt.Errorf("unknown rule kind %q", r.Kind)
	}
	return nil
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// NormalizeValue parses a value as the field's type and returns its canonical text; ok is false for
// a value the field cannot hold. Decimals stay decimal strings, never floats.
func NormalizeValue(f Field, raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	switch f.Type {
	case cardformula.TypePrice, cardformula.TypeNumber, cardformula.TypeRatio:
		percent := false
		if f.Type == cardformula.TypeRatio {
			for _, sign := range []string{"%", "％"} { // ASCII and full-width percent signs
				if strings.HasSuffix(v, sign) {
					percent = true
					v = strings.TrimSpace(strings.TrimSuffix(v, sign))
					break
				}
			}
		}
		v = strings.TrimPrefix(strings.ReplaceAll(v, ",", ""), "+")
		if !decimalRe.MatchString(v) {
			return "", false
		}
		if percent {
			r, ok := new(big.Rat).SetString(v)
			if !ok {
				return "", false
			}
			return trimDecimal(r.Quo(r, big.NewRat(100, 1)).FloatString(12)), true
		}
		return v, true
	case cardformula.TypeDate:
		if !isoDateRe.MatchString(v) {
			return "", false
		}
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return "", false
		}
		return v, true
	case cardformula.TypeEnum:
		for _, e := range f.EnumValues {
			if e.V == v {
				return v, true
			}
		}
		return "", false
	case cardformula.TypeText:
		if v == "" || utf8.RuneCountInString(v) > MaxTextRunes {
			return "", false
		}
		return v, true
	}
	return "", false
}

// trimDecimal drops trailing zeros of a fixed-point string: "0.150000" -> "0.15", "2.000" -> "2".
func trimDecimal(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}

// Stored is one entry of reports.fields.
type Stored struct {
	V   string `json:"v"`
	Src string `json:"src"`          // ingest | rule
	At  string `json:"at,omitempty"` // rule: "<section>:<line>", the 1-based line of the body
	Q   string `json:"q,omitempty"`  // rule: the matched line, for the reader's "read from here" link
}

// Value sources as stored.
const (
	SrcIngest = "ingest"
	SrcRule   = "rule"
)

// Ignored is one entry of the ingest response's fields_ignored.
type Ignored struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

// Reasons a sent value was not stored.
const (
	IgnoredUnknownKey   = "unknown_key"
	IgnoredSystemField  = "system_field"
	IgnoredNotForRType  = "not_for_rtype"
	IgnoredInvalidValue = "invalid_value"
	// IgnoredNotObject is reported under the key "fields" itself: the whole value was not a JSON
	// object, so nothing in it was read. The report is still stored, as for any other reason.
	IgnoredNotObject = "not_an_object"
)

// FieldsKey names the whole `fields` value in an IgnoredNotObject entry.
const FieldsKey = "fields"

// DecodeSent reads an ingest's `fields` value. Absent or null is no fields; anything other than a
// JSON object (a string, an array, a stringified object) is reported and read as none, never
// failing the ingest: a field is an annotation, and a report is not lost over one.
func DecodeSent(raw json.RawMessage) (map[string]json.RawMessage, []Ignored) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, []Ignored{{FieldsKey, IgnoredNotObject}}
	}
	return out, nil
}

// ForIngest builds a report's stored fields from what the producer sent and what the extraction
// rules find in its Markdown. Sent values win; rules fill only keys that were not sent. Nothing here
// fails an ingest: what cannot be stored is listed instead, sorted by key.
func ForIngest(dict Config, rtype string, sent map[string]json.RawMessage, md string) (map[string]Stored, []Ignored) {
	out := map[string]Stored{}
	var ignored []Ignored
	for key, raw := range sent {
		f, ok := ByKey(dict, key)
		switch {
		case !ok:
			ignored = append(ignored, Ignored{key, IgnoredUnknownKey})
			continue
		case f.Source == SourceSystem:
			ignored = append(ignored, Ignored{key, IgnoredSystemField})
			continue
		case !has(f.RTypes, rtype):
			ignored = append(ignored, Ignored{key, IgnoredNotForRType})
			continue
		}
		text, ok := rawText(raw)
		if ok {
			text, ok = NormalizeValue(f, text)
		}
		if !ok {
			ignored = append(ignored, Ignored{key, IgnoredInvalidValue})
			continue
		}
		out[key] = Stored{V: text, Src: SrcIngest}
	}
	if md != "" {
		for _, f := range dict.Fields {
			if f.Source != SourceExtract || f.Rule == nil || !has(f.RTypes, rtype) {
				continue
			}
			if _, sentIt := out[f.Key]; sentIt {
				continue
			}
			if hit := Extract(f, md); hit.OK {
				out[f.Key] = Stored{V: hit.Value, Src: SrcRule, At: hit.At, Q: hit.Line}
			}
		}
	}
	sort.Slice(ignored, func(i, j int) bool { return ignored[i].Key < ignored[j].Key })
	return out, ignored
}

// rawText accepts a JSON string or number; an object, a bool or null is not a field value.
func rawText(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var n json.Number
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if dec.Decode(&n) == nil {
		return n.String(), true
	}
	return "", false
}

// Encode is the column's text, "" (stored as NULL) for no fields. encoding/json sorts map keys, so
// the same fields always encode the same way, and every top-level entry is spelled `"key":{`, which
// is what CoveragePattern matches.
func Encode(m map[string]Stored) string {
	if len(m) == 0 {
		return ""
	}
	b, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return string(b)
}

// Decode reads the column's text; anything unreadable is no fields.
func Decode(raw string) map[string]Stored {
	if raw == "" {
		return nil
	}
	var m map[string]Stored
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil
	}
	return m
}

// CoveragePattern is a LIKE pattern (with ESCAPE '\') matching a stored column that carries key.
// Keys are [a-z0-9_]; the underscore is a LIKE wildcard and is escaped.
func CoveragePattern(key string) string {
	return `%"` + strings.ReplaceAll(key, "_", `\_`) + `":{%`
}
