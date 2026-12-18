package app

import (
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/cardformula"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/homecard"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/reportfield"
)

// Home views (ADR 0055): the filters and sorts the server runs over the whole home feed, and the
// bounded live range the browser sorts live columns over.

const (
	// homeLiveRangeDays is the default age of the cards a live sort covers; the site setting
	// meta['home_views'].liveDays overrides it. homeLiveRangeMax bounds their number: favourites and
	// cards whose newest report is at most that many days old, at most this many in all.
	homeLiveRangeDays = 90
	homeLiveRangeMax  = 500
	// homeViewMaxTypes is the most report types one filter may name.
	homeViewMaxTypes = 50
)

// homeDatePresets are the report-date presets a view may store ("last N days").
var homeDatePresets = map[int]bool{7: true, 30: true, 90: true}

// Sort keys a view may name. item:<id> is a card item; price and change are the price item's.
const (
	homeSortDate   = "date"
	homeSortName   = "name"
	homeSortSymbol = "symbol"
	homeSortPrice  = "price"
	homeSortChange = "change"
	homeSortItem   = "item:"
)

// homeSortFrom reads the sort a request asks for. The pre-view values date_desc and date_asc still
// work; anything unknown is the default, newest report first.
func homeSortFrom(q url.Values) (key string, desc bool) {
	switch q.Get("sort") {
	case "", "date_desc":
		return homeSortDate, true
	case "date_asc":
		return homeSortDate, false
	}
	return q.Get("sort"), q.Get("dir") != "asc"
}

// homeSortIsLive reports whether a sort key is a live column: the price item's two, or an item whose
// formula reads the live price, among the items this reader sees.
func homeSortIsLive(v cardView, key string) bool {
	switch key {
	case homeSortPrice, homeSortChange:
		return homecard.QuoteOn(v.items)
	}
	id, ok := strings.CutPrefix(key, homeSortItem)
	if !ok {
		return false
	}
	for _, it := range v.items {
		if it.ID == id {
			return it.Builtin == "" && homecard.UsesLiveRef(it)
		}
	}
	return false
}

// onlyFavourites keeps the cards whose code is one of the reader's favourites (ADR 0033).
func (s *Server) onlyFavourites(groups []Group, favs map[string]bool) []Group {
	out := groups[:0:0]
	for _, g := range groups {
		if g.Symbol != "" && favs[marketPrefix(g.Symbol)+g.Symbol] {
			out = append(out, g)
		}
	}
	return out
}

func (s *Server) favouriteSet(user string) map[string]bool {
	out := map[string]bool{}
	for _, f := range s.st.StockFavorites(user) {
		out[f.Key()] = true
	}
	return out
}

// homeDisplayName is what a card is titled by, and what the name sort compares.
func homeDisplayName(g Group) string {
	return firstNonEmpty(firstNonEmpty(g.Name, g.Symbol), g.Title)
}

// sortHome orders the feed by a stored column. The feed arrives newest first, which is the default
// and every sort's tie-break (a stable sort keeps it). A key the server cannot evaluate (a live
// column, an item this reader does not see) leaves the default order: the browser sorts live columns
// over the live range itself.
func (s *Server) sortHome(v cardView, groups []Group, key string, desc bool, today string) {
	switch key {
	case homeSortDate:
		if !desc {
			// The feed's newest-first order reversed, so equal dates keep a defined order too.
			for i, j := 0, len(groups)-1; i < j; i, j = i+1, j-1 {
				groups[i], groups[j] = groups[j], groups[i]
			}
		}
		return
	case homeSortName, homeSortSymbol:
		keyOf := func(g Group) homecard.SortKey {
			text := g.Symbol
			if key == homeSortName {
				text = homeDisplayName(g)
			}
			if text == "" {
				return homecard.SortKey{}
			}
			return homecard.TextSortKey(text)
		}
		sortGroupsBy(groups, keyOf, desc)
		return
	}
	id, ok := strings.CutPrefix(key, homeSortItem)
	if !ok {
		return
	}
	var item *homecard.Parsed
	for i := range v.items {
		if v.items[i].ID == id {
			item = &v.items[i]
		}
	}
	if item == nil || homecard.UsesLiveRef(*item) {
		return
	}
	types := reportfield.TypesOf(v.dict)
	var enum []string
	if item.Text && len(item.Refs) == 1 {
		if f, ok := reportfield.ByKey(v.dict, item.Refs[0]); ok && f.Type == "enum" {
			for _, e := range f.EnumValues {
				enum = append(enum, e.V)
			}
		}
	}
	values := s.groupValues(v, groups)
	keys := make(map[string]homecard.SortKey, len(groups))
	for _, g := range groups {
		val, ok := homecard.StoredValue(*item, types, values[g.Key], today)
		switch {
		case !ok:
		case enum != nil:
			keys[g.Key] = homecard.EnumSortKey(val.Str, enum)
		case val.IsNum:
			keys[g.Key] = homecard.NumberSortKey(val.Num)
		default:
			keys[g.Key] = homecard.TextSortKey(val.Str)
		}
	}
	sortGroupsBy(groups, func(g Group) homecard.SortKey { return keys[g.Key] }, desc)
}

func sortGroupsBy(groups []Group, keyOf func(Group) homecard.SortKey, desc bool) {
	keys := make([]homecard.SortKey, len(groups))
	for i, g := range groups {
		keys[i] = keyOf(g)
	}
	idx := make([]int, len(groups))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return keys[idx[a]].Less(keys[idx[b]], desc) })
	sorted := make([]Group, len(groups))
	for i, j := range idx {
		sorted[i] = groups[j]
	}
	copy(groups, sorted)
}

// splitLiveRange divides the feed into the live range (favourites first, then cards whose newest
// report is at most days old, newest first, at most homeLiveRangeMax) and the rest,
// which keeps the feed's order. A card without a code is never in range: it has no price.
func splitLiveRange(groups []Group, favs map[string]bool, today string, days int) (in, rest []Group) {
	t, err := time.Parse(time.DateOnly, today)
	cutoff := ""
	if err == nil {
		cutoff = t.AddDate(0, 0, 1-days).Format(time.DateOnly)
	}
	var fav, recent []int
	for i, g := range groups {
		switch {
		case g.Symbol == "":
		case favs[marketPrefix(g.Symbol)+g.Symbol]:
			fav = append(fav, i)
		case cutoff != "" && g.Date >= cutoff:
			recent = append(recent, i)
		}
	}
	byDate := func(list []int) {
		sort.SliceStable(list, func(a, b int) bool { return groups[list[a]].Date > groups[list[b]].Date })
	}
	byDate(fav)
	byDate(recent)
	chosen := append(fav, recent...)
	if len(chosen) > homeLiveRangeMax {
		chosen = chosen[:homeLiveRangeMax]
	}
	taken := make(map[int]bool, len(chosen))
	for _, i := range chosen {
		taken[i] = true
		in = append(in, groups[i])
	}
	for i, g := range groups {
		if !taken[i] {
			rest = append(rest, g)
		}
	}
	return in, rest
}

// pageBounds is the [lo, hi) slice of n items that page (1-based) of size covers.
func pageBounds(n, page, size int) (int, int) {
	lo := min((page-1)*size, n)
	return lo, min(lo+size, n)
}

const (
	// homeViewsMaxLen is the size limit of the home.views preference.
	homeViewsMaxLen = 16384
	// homeViewMaxConds, homeViewMaxItems and homeCondMaxValues bound a view's conditions and item
	// list; an enum value is as long as a field allows (reportfield.MaxLabelRunes).
	homeViewMaxConds  = 20
	homeViewMaxItems  = 50
	homeCondMaxValues = 50
	// homePersonalViewsMax and homeSharedViewsMax bound the saved views; homeViewNameMax is a name's runes.
	homePersonalViewsMax = 20
	homeSharedViewsMax   = 30
	homeViewNameMax      = 30
)

var (
	homeViewModes   = map[string]bool{"cards": true, "table": true, "list": true}
	homeViewSortKey = regexp.MustCompile(`^(date|name|symbol|price|change|item:[a-z0-9_-]{1,32})$`)
	homeViewID      = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	homeCondItem    = regexp.MustCompile(`^(price|change|[a-z0-9_-]{1,32})$`)
	homeCondNumber  = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
)

// homeViewDoc is the shape of a view: the value of a saved view, and the element of home.views.
// Members a newer build adds are ignored, so a value it wrote still reads here.
type homeViewDoc struct {
	Mode string `json:"mode"`
	Sort *struct {
		Key string `json:"key"`
		Dir string `json:"dir"`
	} `json:"sort"`
	Filters *struct {
		Types   []string `json:"types"`
		Version string   `json:"version"`
		Kind    string   `json:"kind"`
		Fav     bool     `json:"fav"`
		Date    *struct {
			Days int    `json:"days"`
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"date"`
	} `json:"filters"`
	Conds []struct {
		Item string          `json:"item"`
		Op   string          `json:"op"`
		V    json.RawMessage `json:"v"`
	} `json:"conds"`
	Items []string `json:"items"`
}

// validHomeView checks a view: a known mode, a sort key a view may name, at most homeViewMaxTypes
// report types, a date preset or a range of YYYY-MM-DD dates, at most homeViewMaxConds conditions
// and at most homeViewMaxItems distinct item ids.
func validHomeView(v string) bool {
	var d homeViewDoc
	if json.Unmarshal([]byte(v), &d) != nil || !homeViewModes[d.Mode] {
		return false
	}
	if d.Sort != nil && (!homeViewSortKey.MatchString(d.Sort.Key) || (d.Sort.Dir != "asc" && d.Sort.Dir != "desc")) {
		return false
	}
	if len(d.Conds) > homeViewMaxConds || len(d.Items) > homeViewMaxItems {
		return false
	}
	for _, c := range d.Conds {
		if !homeCondItem.MatchString(c.Item) || !validHomeCondValue(c.Op, c.V) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, id := range d.Items {
		if !homeViewID.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	f := d.Filters
	if f == nil {
		return true
	}
	if len(f.Types) > homeViewMaxTypes || len(f.Version) > maxPreferenceValueLen || len(f.Kind) > maxPreferenceValueLen {
		return false
	}
	for _, t := range f.Types {
		if t == "" || len(t) > maxPreferenceValueLen {
			return false
		}
	}
	if dt := f.Date; dt != nil {
		if dt.Days != 0 && !homeDatePresets[dt.Days] {
			return false
		}
		for _, day := range []string{dt.From, dt.To} {
			if _, err := time.Parse(time.DateOnly, day); day != "" && err != nil {
				return false
			}
		}
	}
	return true
}

// validHomeCondValue checks a condition's v against its operator: a decimal string for the number
// comparisons and eq, a list of short non-empty strings for in and nin.
func validHomeCondValue(op string, raw json.RawMessage) bool {
	switch op {
	case "gt", "gte", "lt", "lte", "eq":
		var s string
		return json.Unmarshal(raw, &s) == nil && homeCondNumber.MatchString(s)
	case "in", "nin":
		var list []string
		if json.Unmarshal(raw, &list) != nil || len(list) > homeCondMaxValues {
			return false
		}
		for _, x := range list {
			if x == "" || utf8.RuneCountInString(x) > reportfield.MaxLabelRunes {
				return false
			}
		}
		return true
	}
	return false
}

// homeViewEntry is one saved view: a personal one in home.views, a shared one in meta['home_views'].
type homeViewEntry struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	View json.RawMessage `json:"view"`
}

// cleanHomeViews trims names and checks a list of saved views: at most max, unique ids of the id
// pattern (and none named in reserved), names of 1 to homeViewNameMax runes, valid views.
func cleanHomeViews(list []homeViewEntry, max int, reserved ...string) ([]homeViewEntry, bool) {
	if len(list) > max {
		return nil, false
	}
	out := make([]homeViewEntry, 0, len(list))
	seen := map[string]bool{}
	for _, e := range list {
		e.Name = strings.TrimSpace(e.Name)
		if n := utf8.RuneCountInString(e.Name); n < 1 || n > homeViewNameMax || !homeViewID.MatchString(e.ID) ||
			seen[e.ID] || slices.Contains(reserved, e.ID) || !validHomeView(string(e.View)) {
			return nil, false
		}
		seen[e.ID] = true
		out = append(out, e)
	}
	return out, true
}

// validHomeViews checks the home.views preference.
func validHomeViews(v string) bool {
	var list []homeViewEntry
	if json.Unmarshal([]byte(v), &list) != nil || list == nil {
		return false
	}
	_, ok := cleanHomeViews(list, homePersonalViewsMax)
	return ok
}

// validHomeViewDefault checks home.view_default: a view id, personal or shared, or the built-in "all".
func validHomeViewDefault(v string) bool { return homeViewID.MatchString(v) }

// ---------- Field conditions (ADR 0055 section 2) ----------

// homeCond is one condition of a view as a request carries it.
type homeCond struct {
	Item string
	Op   string
	Num  float64  // gt gte lt lte eq
	List []string // in nin
}

// parseHomeConds reads the repeatable cond parameters, <item>:<op>:<value>. For in and nin the value
// is a JSON array of strings. Anything malformed is skipped, as is whatever follows the 20th.
func parseHomeConds(q url.Values) []homeCond {
	var out []homeCond
	for _, raw := range q["cond"] {
		if len(out) == homeViewMaxConds {
			break
		}
		parts := strings.SplitN(raw, ":", 3)
		if len(parts) != 3 || !homeCondItem.MatchString(parts[0]) {
			continue
		}
		c := homeCond{Item: parts[0], Op: parts[1]}
		v, _ := json.Marshal(parts[2])
		switch c.Op {
		case "in", "nin":
			v = []byte(parts[2])
			if !validHomeCondValue(c.Op, v) || json.Unmarshal(v, &c.List) != nil {
				continue
			}
		case "gt", "gte", "lt", "lte", "eq":
			if !validHomeCondValue(c.Op, v) {
				continue
			}
			n, err := strconv.ParseFloat(parts[2], 64)
			if err != nil || math.IsInf(n, 0) {
				continue
			}
			c.Num = n
		default:
			continue
		}
		out = append(out, c)
	}
	return out
}

// roundHalfAway rounds as the card printer does (web/src/lib/cardFields.ts).
func roundHalfAway(x float64, digits int) float64 {
	f := math.Pow(10, float64(digits))
	r := math.Floor(math.Abs(x)*f+0.5) / f
	if x < 0 {
		return -r
	}
	return r
}

// cardDigits is the decimals an item prints with.
func cardDigits(it homecard.Parsed) int {
	switch {
	case it.Digits != nil:
		return *it.Digits
	case it.Format == homecard.FormatPercent:
		return 1
	}
	return 2
}

// matchHomeCond tests one stored value against a condition. A missing value fails every operator
// but nin. A number is compared as the card prints it: a percent item in percent, rounded half away
// from zero to the item's digits (web/src/lib/homeConds.ts testCond does the same).
func matchHomeCond(c homeCond, it homecard.Parsed, val cardformula.Value, ok bool) bool {
	if !ok {
		return c.Op == "nin"
	}
	if !val.IsNum {
		switch c.Op {
		case "in":
			return slices.Contains(c.List, val.Str)
		case "nin":
			return !slices.Contains(c.List, val.Str)
		}
		return false
	}
	n := val.Num
	if it.Format == homecard.FormatPercent {
		n *= 100
	}
	if c.Op == "in" || c.Op == "nin" {
		return c.Op == "nin"
	}
	shown := roundHalfAway(n, cardDigits(it))
	switch c.Op {
	case "gt":
		return shown > c.Num
	case "gte":
		return shown >= c.Num
	case "lt":
		return shown < c.Num
	case "lte":
		return shown <= c.Num
	}
	return shown == c.Num
}

// splitHomeConds sorts the request's conditions into those the server runs (an item this reader
// sees whose formula does not read live) and whether any is live (the price line's price or change,
// or an item reading live). Conditions on an unknown or invisible item are dropped.
func splitHomeConds(v cardView, conds []homeCond) (stored []homeCond, live bool) {
	for _, c := range conds {
		if c.Item == homeSortPrice || c.Item == homeSortChange {
			live = live || homecard.QuoteOn(v.items)
			continue
		}
		for _, it := range v.items {
			if it.ID != c.Item || it.Builtin != "" {
				continue
			}
			if homecard.UsesLiveRef(it) {
				live = true
			} else {
				stored = append(stored, c)
			}
		}
	}
	return stored, live
}

// filterHomeConds keeps the cards that satisfy every stored condition, with the stored sort's
// value rules: the item's hide rules apply and a missing operand is a missing value.
func (s *Server) filterHomeConds(v cardView, groups []Group, conds []homeCond, today string) []Group {
	if len(conds) == 0 {
		return groups
	}
	types := reportfield.TypesOf(v.dict)
	values := s.groupValues(v, groups)
	items := map[string]homecard.Parsed{}
	for _, it := range v.items {
		items[it.ID] = it
	}
	out := groups[:0:0]
	for _, g := range groups {
		keep := true
		for _, c := range conds {
			it := items[c.Item]
			val, ok := homecard.StoredValue(it, types, values[g.Key], today)
			if !matchHomeCond(c, it, val, ok) {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, g)
		}
	}
	return out
}
