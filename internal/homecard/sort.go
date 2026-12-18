package homecard

import (
	"strconv"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/cardformula"
)

// Sorting and filtering home cards by an item's stored value (ADR 0055 section 2). The server can
// evaluate any item whose formula does not read `live`; a live item is the browser's to sort, over
// the bounded live range.

// UsesLiveRef reports whether an item needs the live price: the price item, or a formula reading
// `live`.
func UsesLiveRef(it Parsed) bool {
	if it.Builtin == BuiltinQuote {
		return true
	}
	for _, k := range it.Refs {
		if k == cardformula.Live {
			return true
		}
	}
	return false
}

// StoredValue evaluates a formula item on one card's stored values, as the card shows it: a missing
// operand, a value hidden by the item's hide rules (judged on today, the panel date) and any live
// item yield no value. types is the field dictionary's key -> type.
func StoredValue(it Parsed, types map[string]string, vals map[string]Value, today string) (cardformula.Value, bool) {
	if it.Builtin != "" || UsesLiveRef(it) {
		return cardformula.Value{}, false
	}
	f, err := cardformula.Parse(it.Formula, types)
	if err != nil {
		return cardformula.Value{}, false
	}
	env := make(map[string]cardformula.Value, len(f.Refs))
	for _, key := range f.Refs {
		v, ok := vals[key]
		if !ok {
			return cardformula.Value{}, false
		}
		if hidden(it.Hide, v, today) {
			return cardformula.Value{}, false
		}
		if cardformula.IsTextType(types[key]) {
			env[key] = cardformula.Value{Str: v.V}
			continue
		}
		n, perr := strconv.ParseFloat(v.V, 64)
		if perr != nil {
			return cardformula.Value{}, false
		}
		env[key] = cardformula.Value{Num: n, IsNum: true}
	}
	return f.Eval(env)
}

// hidden applies an item's hide rules to one value, as web/src/lib/cardFields.ts does.
func hidden(h Hide, v Value, today string) bool {
	if today == "" {
		return false
	}
	if h.AfterHorizon && v.H != "" && v.H < today {
		return true
	}
	if h.MaxAgeDays > 0 {
		t, err1 := time.Parse(time.DateOnly, today)
		d, err2 := time.Parse(time.DateOnly, v.D)
		if err1 == nil && err2 == nil && int(t.Sub(d).Hours()/24) > h.MaxAgeDays {
			return true
		}
	}
	return false
}

// SortKey is one card's value in a sort. A key that is not Present (a missing or hidden value)
// sorts after every present one, in both directions.
type SortKey struct {
	Present bool
	IsStr   bool
	Num     float64
	Str     string
}

// NumberSortKey and TextSortKey wrap a present value.
func NumberSortKey(n float64) SortKey { return SortKey{Present: true, Num: n} }
func TextSortKey(s string) SortKey    { return SortKey{Present: true, IsStr: true, Str: s} }

// EnumSortKey ranks an enum value by its place in the field's list, so ascending follows the list
// as the administrator ordered it. A value outside the list is not present.
func EnumSortKey(v string, list []string) SortKey {
	for i, x := range list {
		if x == v {
			return NumberSortKey(float64(i))
		}
	}
	return SortKey{}
}

// Less orders two keys for an ascending (desc false) or descending sort, missing values last.
// Equal keys are never less, so a stable sort keeps the caller's tie-break order.
func (a SortKey) Less(b SortKey, desc bool) bool {
	if a.Present != b.Present {
		return a.Present
	}
	if !a.Present {
		return false
	}
	if a.IsStr || b.IsStr {
		if a.Str == b.Str {
			return false
		}
		return (a.Str < b.Str) != desc
	}
	if a.Num == b.Num {
		return false
	}
	return (a.Num < b.Num) != desc
}
