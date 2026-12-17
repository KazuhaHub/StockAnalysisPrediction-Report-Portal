package homecard

// Member is the part of a card's report a value is chosen by.
type Member struct {
	ID    int64
	RType string
	Date  string // YYYY-MM-DD
}

// Value is one field value on the wire: the value as stored, the report it came from, that
// report's date and, when the ledger has one, its investment horizon.
type Value struct {
	V string `json:"v"`
	R int64  `json:"r"`
	D string `json:"d"`
	H string `json:"h,omitempty"`
}

// Source answers what one report holds: the value of key (ok false when it has none) and the
// report's horizon end ("" when unknown).
type Source func(reportID int64, key string) (v string, ok bool)

// Resolve picks, for each key, the value from the card's newest member (by date, then id) whose
// type the field applies to and which carries the key. Members were filtered by the viewer's scope
// before they reached here, so a value only ever comes from a report this viewer may open.
func Resolve(members []Member, keys []string, rtypesOf func(key string) []string, value Source, horizon func(reportID int64) string) map[string]Value {
	ordered := append([]Member(nil), members...)
	// Newest first: date descending, then id descending. Insertion sort, cards hold few members.
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && newer(ordered[j], ordered[j-1]); j-- {
			ordered[j], ordered[j-1] = ordered[j-1], ordered[j]
		}
	}
	out := map[string]Value{}
	for _, key := range keys {
		applies := map[string]bool{}
		for _, rt := range rtypesOf(key) {
			applies[rt] = true
		}
		for _, m := range ordered {
			if !applies[m.RType] {
				continue
			}
			v, ok := value(m.ID, key)
			if !ok {
				continue
			}
			out[key] = Value{V: v, R: m.ID, D: m.Date, H: horizon(m.ID)}
			break
		}
	}
	return out
}

func newer(a, b Member) bool {
	if a.Date != b.Date {
		return a.Date > b.Date
	}
	return a.ID > b.ID
}
