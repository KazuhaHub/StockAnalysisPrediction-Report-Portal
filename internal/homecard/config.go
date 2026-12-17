// Package homecard is the display side of ADR 0052: which items a home card shows, how each is
// computed from report fields (a formula, see internal/cardformula) and how it is formatted. It
// also decides which report each card's values come from. Storage and HTTP live in internal/app.
package homecard

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/cardformula"
)

// BuiltinQuote is the live price line, an item that can be switched off and moved but not removed.
const BuiltinQuote = "quote"

// Formats.
const (
	FormatPercent = "percent"
	FormatPrice   = "price"
	FormatNumber  = "number"
	FormatText    = "text"
)

// Colours: what decides an item's tone. The colour of a tone is the reader's convention, not ours.
const (
	ColorSign = "sign" // up when positive, down when negative
	ColorEnum = "enum" // the tone the enum value carries
	ColorNone = "none"
)

// Limits.
const (
	MaxItems        = 8 // enabled items besides the quote line
	MaxLabelRunes   = 24
	MaxAgeDaysLimit = 3650
	DefaultVisible  = 4
	DefaultPhone    = 2
)

var (
	idRe    = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	formats = []string{FormatPercent, FormatPrice, FormatNumber, FormatText}
	colors  = []string{ColorSign, ColorEnum, ColorNone}
)

// Hide says when an item shows no value although it has one.
type Hide struct {
	AfterHorizon bool `json:"afterHorizon,omitempty"` // the report's investment horizon has passed
	MaxAgeDays   int  `json:"maxAgeDays,omitempty"`   // the report is older than this; 0 = never
}

// Item is one line of a card.
type Item struct {
	ID      string `json:"id"`
	Builtin string `json:"builtin,omitempty"`
	Enabled bool   `json:"enabled"`
	// The rest applies to formula items only.
	Label   string `json:"label,omitempty"`
	Formula string `json:"formula,omitempty"`
	Format  string `json:"format,omitempty"`
	Digits  *int   `json:"digits,omitempty"` // decimals shown; nil = the format's default
	Color   string `json:"color,omitempty"`
	Hide    Hide   `json:"hide"`
}

// Config is the site's card layout as stored in meta['home_card_fields'].
type Config struct {
	Revision   int    `json:"revision"`
	MaxVisible int    `json:"maxVisible"` // items shown on a card before "+N"
	PhoneMax   int    `json:"phoneMax"`   // the same on a phone
	Items      []Item `json:"items"`
}

// Default is what a site shows before an administrator has touched the layout: the price line it
// has always shown, so applying this change alters nobody's home page.
func Default() Config {
	return Config{MaxVisible: DefaultVisible, PhoneMax: DefaultPhone, Items: []Item{{ID: BuiltinQuote, Builtin: BuiltinQuote, Enabled: true}}}
}

// Normalize trims what an administrator typed and puts the quote item back if it was left out.
func Normalize(c Config) Config {
	out := c
	out.Items = make([]Item, 0, len(c.Items)+1)
	hasQuote := false
	for _, it := range c.Items {
		it.ID = strings.TrimSpace(it.ID)
		it.Label = strings.TrimSpace(it.Label)
		it.Formula = strings.TrimSpace(it.Formula)
		if it.Builtin != "" {
			// A built-in item carries nothing but its place and switch.
			it = Item{ID: it.ID, Builtin: it.Builtin, Enabled: it.Enabled}
			hasQuote = hasQuote || it.Builtin == BuiltinQuote
		}
		out.Items = append(out.Items, it)
	}
	if !hasQuote {
		out.Items = append([]Item{{ID: BuiltinQuote, Builtin: BuiltinQuote}}, out.Items...)
	}
	return out
}

// Error is a refusal naming the item it is about, so the console can point at it.
type Error struct {
	Item    string // the item's id, empty for the layout as a whole
	Code    string
	Formula *cardformula.Error
	Msg     string
}

func (e *Error) Error() string {
	if e.Item == "" {
		return e.Msg
	}
	return e.Item + ": " + e.Msg
}

// Error codes.
const (
	ErrLayout      = "layout"
	ErrDuplicateID = "duplicate_id"
	ErrBadID       = "bad_id"
	ErrBuiltin     = "builtin"
	ErrLabel       = "label"
	ErrFormula     = "formula"
	ErrFormat      = "format"
	ErrColor       = "color"
	ErrHide        = "hide"
	ErrTooMany     = "too_many"
)

// Validate checks a layout against the field dictionary (key -> type) it will read.
func Validate(c Config, types map[string]string) *Error {
	if c.MaxVisible < 1 || c.MaxVisible > MaxItems {
		return &Error{Code: ErrLayout, Msg: fmt.Sprintf("a card shows 1 to %d items before folding", MaxItems)}
	}
	if c.PhoneMax < 1 || c.PhoneMax > c.MaxVisible {
		return &Error{Code: ErrLayout, Msg: "a phone shows at least 1 item and no more than a wide screen"}
	}
	seen := map[string]bool{}
	enabled := 0
	quotes := 0
	for _, it := range c.Items {
		if !idRe.MatchString(it.ID) {
			return &Error{Item: it.ID, Code: ErrBadID, Msg: "an id is 1 to 32 lowercase letters, digits, - or _"}
		}
		if it.ID == BuiltinQuote && it.Builtin == "" {
			return &Error{Item: it.ID, Code: ErrBadID, Msg: "the id quote belongs to the built-in price line"}
		}
		if seen[it.ID] {
			return &Error{Item: it.ID, Code: ErrDuplicateID, Msg: "the id is used twice"}
		}
		seen[it.ID] = true
		if it.Builtin != "" {
			if it.Builtin != BuiltinQuote || it.ID != BuiltinQuote {
				return &Error{Item: it.ID, Code: ErrBuiltin, Msg: fmt.Sprintf("unknown built-in item %q", it.Builtin)}
			}
			quotes++
			continue
		}
		if it.Enabled {
			enabled++
		}
		if err := ValidateItem(it, types); err != nil {
			return err
		}
	}
	if quotes != 1 {
		return &Error{Code: ErrBuiltin, Msg: "the price line appears exactly once"}
	}
	if enabled > MaxItems {
		return &Error{Code: ErrTooMany, Msg: fmt.Sprintf("at most %d items are switched on", MaxItems)}
	}
	return nil
}

// ValidateItem checks one formula item: what the editor's live check and the save both run.
func ValidateItem(it Item, types map[string]string) *Error {
	if n := utf8.RuneCountInString(it.Label); n == 0 || n > MaxLabelRunes {
		return &Error{Item: it.ID, Code: ErrLabel, Msg: fmt.Sprintf("a label is 1 to %d characters", MaxLabelRunes)}
	}
	f, ferr := cardformula.Parse(it.Formula, types)
	if ferr != nil {
		return &Error{Item: it.ID, Code: ErrFormula, Formula: ferr, Msg: ferr.Error()}
	}
	if !has(formats, it.Format) {
		return &Error{Item: it.ID, Code: ErrFormat, Msg: fmt.Sprintf("unknown format %q", it.Format)}
	}
	// A lone text, enum or date field is shown as text; a calculation never is.
	if f.Text != (it.Format == FormatText) {
		return &Error{Item: it.ID, Code: ErrFormat, Msg: "a single text, enum or date field is shown as text, and only it"}
	}
	if it.Digits != nil && (*it.Digits < 0 || *it.Digits > 6 || it.Format == FormatText) {
		return &Error{Item: it.ID, Code: ErrFormat, Msg: "decimals are 0 to 6, for numbers only"}
	}
	if !has(colors, it.Color) {
		return &Error{Item: it.ID, Code: ErrColor, Msg: fmt.Sprintf("unknown colour rule %q", it.Color)}
	}
	if it.Color == ColorSign && f.Text {
		return &Error{Item: it.ID, Code: ErrColor, Msg: "text has no sign to colour by"}
	}
	if it.Color == ColorEnum && !(f.Text && types[f.Refs[0]] == cardformula.TypeEnum) {
		return &Error{Item: it.ID, Code: ErrColor, Msg: "only a single enum field is coloured by its values"}
	}
	if it.Hide.MaxAgeDays < 0 || it.Hide.MaxAgeDays > MaxAgeDaysLimit {
		return &Error{Item: it.ID, Code: ErrHide, Msg: fmt.Sprintf("an age limit is 0 to %d days", MaxAgeDaysLimit)}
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

// Parsed is an enabled formula item that still parses against today's dictionary.
type Parsed struct {
	Item
	Refs []string
	Text bool
}

// Usable lists the enabled items a reader sees, in order, skipping any whose formula no longer
// parses (a field it read was deleted) or that reads a field hidden from this reader. The quote
// item is included when it is on; its Refs are empty.
func Usable(c Config, types map[string]string, hidden func(key string) bool) []Parsed {
	var out []Parsed
	for _, it := range c.Items {
		if !it.Enabled {
			continue
		}
		if it.Builtin != "" {
			out = append(out, Parsed{Item: it})
			continue
		}
		f, err := cardformula.Parse(it.Formula, types)
		if err != nil {
			continue
		}
		ok := true
		for _, k := range f.Refs {
			if k != cardformula.Live && hidden != nil && hidden(k) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, Parsed{Item: it, Refs: f.Refs, Text: f.Text})
		}
	}
	return out
}

// QuoteOn reports whether the price line is shown.
func QuoteOn(items []Parsed) bool {
	for _, it := range items {
		if it.Builtin == BuiltinQuote {
			return true
		}
	}
	return false
}

// Keys is every field key the items read, `live` excluded, in first-use order. When an item reads
// `live`, report_price is added: it stands in for the live price when no quote comes.
func Keys(items []Parsed, reportPriceKey string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(k string) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for _, it := range items {
		for _, k := range it.Refs {
			if k == cardformula.Live {
				add(reportPriceKey)
			} else {
				add(k)
			}
		}
	}
	return out
}

// UsesLive reports whether any item needs the live price.
func UsesLive(items []Parsed) bool {
	for _, it := range items {
		for _, k := range it.Refs {
			if k == cardformula.Live {
				return true
			}
		}
	}
	return false
}
