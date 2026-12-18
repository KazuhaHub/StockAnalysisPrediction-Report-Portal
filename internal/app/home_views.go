package app

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/homecard"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/reportfield"
)

// Home views (ADR 0055): the filters and sorts the server runs over the whole home feed, and the
// bounded live range the browser sorts live columns over.

const (
	// homeLiveRangeDays and homeLiveRangeMax bound the cards a live sort covers: favourites and
	// cards whose newest report is at most this many days old, at most this many in all.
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
// report is at most homeLiveRangeDays old, newest first, at most homeLiveRangeMax) and the rest,
// which keeps the feed's order. A card without a code is never in range: it has no price.
func splitLiveRange(groups []Group, favs map[string]bool, today string) (in, rest []Group) {
	t, err := time.Parse(time.DateOnly, today)
	cutoff := ""
	if err == nil {
		cutoff = t.AddDate(0, 0, 1-homeLiveRangeDays).Format(time.DateOnly)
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

// homeViewMaxLen is the size limit of the home.view preference.
const homeViewMaxLen = 2048

var (
	homeViewModes   = map[string]bool{"cards": true, "table": true, "list": true}
	homeViewSortKey = regexp.MustCompile(`^(date|name|symbol|price|change|item:[a-z0-9_-]{1,32})$`)
)

// homeViewDoc is the shape of the home.view preference. Members a newer build adds are ignored, so
// a value it wrote still reads here.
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
}

// validHomeView checks a home.view value: a known mode, a sort key a view may name, at most
// homeViewMaxTypes report types, a date preset or a range of YYYY-MM-DD dates.
func validHomeView(v string) bool {
	var d homeViewDoc
	if json.Unmarshal([]byte(v), &d) != nil || !homeViewModes[d.Mode] {
		return false
	}
	if d.Sort != nil && (!homeViewSortKey.MatchString(d.Sort.Key) || (d.Sort.Dir != "asc" && d.Sort.Dir != "desc")) {
		return false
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
