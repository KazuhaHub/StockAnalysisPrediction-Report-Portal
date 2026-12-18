package app

// Configurable home cards (ADR 0052 sections 3 to 8): the storage and HTTP side of internal/homecard.
//
// The layout is a site setting, meta['home_card_fields']. The server validates formulas and picks
// which report each card's values come from; the browser evaluates the formulas, because only the
// browser has the live price.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/cardformula"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/homecard"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/reportfield"
)

const cardLayoutKey = "home_card_fields"

// readCardLayout reads the layout from the database; CardLayout is the cached read. What cannot be
// read falls back to the default, keeping the stored revision so the next save is not refused as
// stale. Items whose formula no longer parses are kept: homecard.Usable skips them for readers, and
// the console shows them as broken.
func (s *Store) readCardLayout() homecard.Config {
	raw := s.GetSetting(cardLayoutKey, "")
	if raw == "" {
		return homecard.Default()
	}
	var c homecard.Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		log.Printf("home cards: stored layout is unreadable, serving the default: %v", err)
		return homecard.Default()
	}
	c = homecard.Normalize(c)
	if c.MaxVisible < 1 || c.MaxVisible > homecard.MaxItems || c.PhoneMax < 1 || c.PhoneMax > c.MaxVisible {
		c.MaxVisible, c.PhoneMax = homecard.DefaultVisible, homecard.DefaultPhone
	}
	return c
}

// CardLayout is the layout, cached with the rest of the home config. Callers must not modify it.
func (s *Store) CardLayout() homecard.Config { return s.homeConfigSnap().cards }

// SetCardLayout validates and stores a layout. The error is errRevisionConflict, a *homecard.Error
// naming the item at fault, or a storage error.
func (s *Store) SetCardLayout(c homecard.Config, expectRevision int) (int, error) {
	fieldSettingsMu.Lock()
	defer fieldSettingsMu.Unlock()
	current := s.readCardLayout()
	if current.Revision != expectRevision {
		return current.Revision, errRevisionConflict
	}
	c = homecard.Normalize(c)
	if herr := homecard.Validate(c, reportfield.TypesOf(s.readReportFields())); herr != nil {
		return current.Revision, herr
	}
	c.Revision = current.Revision + 1
	b, err := json.Marshal(c)
	if err != nil {
		return current.Revision, err
	}
	if err := s.SetSetting(cardLayoutKey, string(b)); err != nil {
		return current.Revision, err
	}
	s.dropHomeConfig()
	return c.Revision, nil
}

// cardItemJSON is an item as the browser renders it.
type cardItemJSON struct {
	ID      string        `json:"id"`
	Builtin string        `json:"builtin,omitempty"`
	Label   string        `json:"label,omitempty"`
	Formula string        `json:"formula,omitempty"`
	Refs    []string      `json:"refs,omitempty"`
	Text    bool          `json:"text,omitempty"`
	Format  string        `json:"format,omitempty"`
	Digits  *int          `json:"digits,omitempty"`
	Color   string        `json:"color,omitempty"`
	Hide    homecard.Hide `json:"hide"`
}

// cardKeyJSON is what the browser needs to know about a key a formula reads.
type cardKeyJSON struct {
	Type       string                  `json:"type"`
	Label      string                  `json:"label,omitempty"`
	Source     string                  `json:"source"`
	EnumValues []reportfield.EnumValue `json:"enumValues,omitempty"`
}

// fieldAccess is which fields one reader may see. Internal-only fields are for internal readers
// (ADR 0039 section 2). System fields are the prediction ledger's figures, so they follow the
// forecast reader policy: only a reader the forecast chip would answer in full, with no owner
// scope narrowing which prediction sets they see, gets them. That is fail-closed on purpose: a
// card shows the newest accepted set of a report, and re-deriving the forecast read scope per card
// is not worth showing a target price to a reader the forecast pages would refuse.
type fieldAccess struct {
	internal bool // may see internal-only fields
	ledger   bool // may see system (prediction ledger) fields
}

func (s *Server) fieldAccessFor(ctx context.Context, user string) fieldAccess {
	return s.fieldAccessWith(ctx, user, s.viewerScopeFor(ctx, user), true)
}

// fieldAccessWith decides with a scope the caller already holds, and asks the forecast policy only
// when a ledger figure could be shown at all: a page with none spends no read on the question.
func (s *Server) fieldAccessWith(ctx context.Context, user string, scope *ownerScope, ledgerMatters bool) fieldAccess {
	a := fieldAccess{internal: scope == nil}
	if ledgerMatters {
		d := s.forecastAccessFor(ctx, user)
		a.ledger = s.forecastReaderStage(d) == "full" && !forecastPredictionViewFor(d, scope).protected
	}
	return a
}

func (a fieldAccess) hides(f reportfield.Field) bool {
	return (f.InternalOnly && !a.internal) || (f.Source == reportfield.SourceSystem && !a.ledger)
}

// cardView is the layout as one reader sees it: the usable items, the keys they read, and the
// fields this reader may not see.
type cardView struct {
	items       []homecard.Parsed
	keys        []string
	dict        reportfield.Config
	needLedger  bool
	showHorizon bool // the horizon rides along with ledger values; withheld with horizon_end
}

func (s *Server) cardViewFor(a fieldAccess) cardView {
	dict := s.st.ReportFields()
	hidden := func(key string) bool {
		f, ok := reportfield.ByKey(dict, key)
		return ok && a.hides(f)
	}
	items := homecard.Usable(s.st.CardLayout(), reportfield.TypesOf(dict), hidden)
	// A formula over live also brings report_price, its stand-in when no quote comes; a reader
	// who may not see report_price gets no stand-in rather than the figure.
	var keys []string
	for _, k := range homecard.Keys(items, reportfield.ReportPrice) {
		if !hidden(k) {
			keys = append(keys, k)
		}
	}
	v := cardView{items: items, keys: keys, dict: dict, showHorizon: !hidden(reportfield.HorizonEnd)}
	for _, k := range keys {
		v.needLedger = v.needLedger || reportfield.IsSystem(k)
	}
	return v
}

// validValue reads a value only while it still fits its field: a field retyped or recreated
// under a deleted key's name leaves old stored strings that are no longer its type.
func validValue(dict reportfield.Config, read func(int64, string) (string, bool)) func(int64, string) (string, bool) {
	return func(id int64, key string) (string, bool) {
		v, ok := read(id, key)
		if !ok {
			return "", false
		}
		f, known := reportfield.ByKey(dict, key)
		if !known {
			return "", false
		}
		if _, valid := reportfield.NormalizeValue(f, v); !valid {
			return "", false
		}
		return v, true
	}
}

func (v cardView) itemsJSON() []cardItemJSON {
	out := make([]cardItemJSON, 0, len(v.items))
	for _, it := range v.items {
		out = append(out, cardItemJSON{ID: it.ID, Builtin: it.Builtin, Label: it.Label, Formula: it.Formula,
			Refs: it.Refs, Text: it.Text, Format: it.Format, Digits: it.Digits, Color: it.Color, Hide: it.Hide})
	}
	return out
}

func (v cardView) keysJSON() map[string]cardKeyJSON {
	out := make(map[string]cardKeyJSON, len(v.keys))
	for _, k := range v.keys {
		if f, ok := reportfield.ByKey(v.dict, k); ok {
			out[k] = cardKeyJSON{Type: f.Type, Label: f.Label, Source: f.Source, EnumValues: f.EnumValues}
		}
	}
	return out
}

func (v cardView) rtypesOf(key string) []string {
	f, _ := reportfield.ByKey(v.dict, key)
	return f.RTypes
}

// groupValues resolves each card's values from its own members, in two queries for the page.
// A card without a symbol (a thematic report) shows no items, so its members are not read.
func (s *Server) groupValues(v cardView, groups []Group) map[string]map[string]homecard.Value {
	out := map[string]map[string]homecard.Value{}
	if len(v.keys) == 0 {
		return out
	}
	var ids []int64
	for _, g := range groups {
		if g.Symbol == "" {
			continue
		}
		for _, m := range g.Members {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return out
	}
	reader := s.st.newFieldReader(ids, v.needLedger)
	for _, g := range groups {
		if g.Symbol == "" {
			continue
		}
		members := make([]homecard.Member, 0, len(g.Members))
		for _, m := range g.Members {
			members = append(members, homecard.Member{ID: m.ID, RType: m.RType, Date: m.Date})
		}
		horizon := reader.horizon
		if !v.showHorizon {
			horizon = func(int64) string { return "" }
		}
		if vals := homecard.Resolve(members, v.keys, v.rtypesOf, validValue(v.dict, reader.value), horizon); len(vals) > 0 {
			out[g.Key] = vals
		}
	}
	return out
}

// symbolCardsMax is how many omnibox suggestions carry their card's values. The omnibox asks for
// this many suggestions; a caller asking for more gets the rest listed without values.
const symbolCardsMax = 10

// attachSymbolCards gives the omnibox's first suggestions what their home cards show (ADR 0052):
// the layout this reader sees, once, and per suggestion its market, for the quote batch, and the
// values of its card. A card's members are its code's newest report date, read for every
// suggestion in one query, and its values resolve exactly as the home feed's do. One difference:
// plumbing types are dropped before the newest date is picked, so a code whose newest date holds
// only plumbing reports (which the feed shows no card for) shows its previous date's values.
func (s *Server) attachSymbolCards(r *http.Request, user string, symbols []map[string]any, out map[string]any) {
	ctx := r.Context()
	scope := s.viewerScopeFor(ctx, user)
	view := s.cardViewFor(s.fieldAccessWith(ctx, user, scope, true))
	shown := symbols[:min(len(symbols), symbolCardsMax)]
	codes := make([]string, 0, len(shown))
	for _, e := range shown {
		code, _ := e["symbol"].(string)
		e["market"] = marketPrefix(code)
		codes = append(codes, code)
	}
	out["cards"] = s.cardPayload(view)
	if len(view.keys) == 0 {
		return
	}
	reps, err := s.st.LatestDayReportsForSymbols(codes, scope)
	if err != nil {
		// The values decorate a suggestion list; a failed read leaves them out rather than failing it.
		log.Printf("omnibox card values: %v", err)
		return
	}
	index := map[string]int{}
	var groups []Group
	for _, rep := range reps {
		i, ok := index[rep.Symbol]
		if !ok {
			i = len(groups)
			index[rep.Symbol] = i
			groups = append(groups, Group{Key: rep.Symbol, Symbol: rep.Symbol})
		}
		groups[i].Members = append(groups[i].Members, rep)
	}
	values := s.groupValues(view, groups)
	for _, e := range shown {
		code, _ := e["symbol"].(string)
		if v := values[code]; len(v) > 0 {
			e["fields"] = v
		}
	}
}

// cardPayload is what the home feed adds for the cards: the layout this reader sees, and today's
// date in the panel timezone for the hide rules.
func (s *Server) cardPayload(v cardView) map[string]any {
	return s.cardPayloadAt(v, s.panelToday())
}

// cardPayloadAt is cardPayload with today given: empty on a report page, which hides nothing for
// age and so need not read the panel timezone.
func (s *Server) cardPayloadAt(v cardView, today string) map[string]any {
	layout := s.st.CardLayout()
	out := map[string]any{
		"items":      v.itemsJSON(),
		"keys":       v.keysJSON(),
		"maxVisible": layout.MaxVisible,
		"phoneMax":   layout.PhoneMax,
	}
	if today != "" {
		out["today"] = today
	}
	return out
}

// attachKeyData adds a report page's key data (ADR 0052 section 7): every card item this reader
// sees, to be evaluated on this report's own values only, and all of its fields with where each
// came from. A report without a symbol has none, like its card. scope is the reader's, which the
// caller already holds; the stored fields came with the report's own read.
func (s *Server) attachKeyData(out map[string]any, r *http.Request, user string, rep *Rep, scope *ownerScope) {
	if rep == nil || rep.Symbol == "" {
		return
	}
	ledgerMatters := predictionRtypes[rep.RType] || s.cardViewFor(fieldAccess{internal: true, ledger: true}).needLedger
	access := s.fieldAccessWith(r.Context(), user, scope, ledgerMatters)
	fields, horizon := s.reportFieldValues(rep, access)
	out["cards"] = s.cardPayloadAt(s.cardViewFor(access), "")
	out["fields"] = fields
	if horizon != "" {
		out["horizon"] = horizon
	}
}

// adminFieldKey is a dictionary entry as the card console's field picker shows it.
type adminFieldKey struct {
	Key          string                  `json:"key"`
	Label        string                  `json:"label"`
	Type         string                  `json:"type"`
	Source       string                  `json:"source"`
	RTypes       []string                `json:"rtypes"`
	EnumValues   []reportfield.EnumValue `json:"enumValues,omitempty"`
	InternalOnly bool                    `json:"internalOnly"`
}

// GET /api/admin/card-fields — the layout as stored, every key a formula may read, which items no
// longer parse, and the limits the console enforces.
func (s *Server) apiCardFields(w http.ResponseWriter, r *http.Request, user string) {
	c := s.st.readCardLayout()
	dict := s.st.readReportFields()
	types := reportfield.TypesOf(dict)
	broken := map[string]any{}
	for _, it := range c.Items {
		if it.Builtin != "" {
			continue
		}
		if err := homecard.ValidateItem(it, types); err != nil {
			broken[it.ID] = cardErrJSON(err)
		}
	}
	keys := make([]adminFieldKey, 0, len(dict.Fields))
	for _, f := range dict.Fields {
		keys = append(keys, adminFieldKey{Key: f.Key, Label: f.Label, Type: f.Type, Source: f.Source, RTypes: f.RTypes,
			EnumValues: f.EnumValues, InternalOnly: f.InternalOnly})
	}
	writeJSON(w, map[string]any{
		"layout": c,
		"keys":   keys,
		"broken": broken,
		"today":  s.panelToday(), // the preview's hide rules use the panel date, as the home feed does
		"limits": map[string]any{"items": homecard.MaxItems, "label": homecard.MaxLabelRunes, "formula": cardformula.MaxLen, "maxAgeDays": homecard.MaxAgeDaysLimit},
	})
}

func cardErrJSON(e *homecard.Error) map[string]any {
	out := map[string]any{"item": e.Item, "code": e.Code, "error": e.Msg}
	if e.Formula != nil {
		out["formula"] = map[string]any{"code": e.Formula.Code, "pos": e.Formula.Pos}
	}
	return out
}

// POST /api/admin/card-fields — replace the layout. Refused as a whole with the first item at
// fault (and, for a formula, the error code and position the editor underlines).
func (s *Server) apiCardFieldsSave(w http.ResponseWriter, r *http.Request, user string) {
	var in homecard.Config
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	rev, err := s.st.SetCardLayout(in, in.Revision)
	var herr *homecard.Error
	switch {
	case errors.Is(err, errRevisionConflict):
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]any{"error": err.Error(), "code": "stale_revision", "revision": rev})
		return
	case errors.As(err, &herr):
		body := cardErrJSON(herr)
		body["code"] = "card_fields_invalid"
		body["reason"] = herr.Code
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(body)
		return
	case err != nil:
		jsonError(w, http.StatusInternalServerError, "could not save the home cards")
		return
	}
	// What readers now see, in order: enough to tell the change apart without storing formulas.
	shown := []string{}
	for _, it := range homecard.Normalize(in).Items {
		if it.Enabled {
			shown = append(shown, it.ID)
		}
	}
	s.recordChange(r, user, AuditPolicyChange, "settings", cardLayoutKey, map[string]any{"shown": shown})
	writeJSON(w, map[string]any{"ok": true, "revision": rev})
}

// GET /api/admin/card-fields/sample?symbol= — every field value the newest card of a symbol would
// read, for the console's live preview. Without a symbol, the newest card that has any value.
func (s *Server) apiCardFieldsSample(w http.ResponseWriter, r *http.Request, user string) {
	symbol := strings.TrimSpace(r.URL.Query().Get("symbol"))
	dict := s.st.readReportFields()
	keys := make([]string, 0, len(dict.Fields))
	for _, f := range dict.Fields {
		keys = append(keys, f.Key)
	}
	v := cardView{dict: dict, keys: keys, needLedger: true}
	groups, err := s.st.sampleCards(symbol)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not read reports")
		return
	}
	values := s.groupValues(v, groups)
	for _, g := range groups {
		if vals := values[g.Key]; len(vals) > 0 || symbol != "" {
			writeJSON(w, map[string]any{"symbol": g.Symbol, "market": marketPrefix(g.Symbol), "name": s.names.Get(g.Symbol), "date": g.Date, "values": vals})
			return
		}
	}
	writeJSON(w, map[string]any{"symbol": symbol, "values": map[string]homecard.Value{}})
}

// sampleCards reads the newest cards (symbol + date) carrying a decision report, or of one symbol,
// with their members, for the console's preview.
func (s *Store) sampleCards(symbol string) ([]Group, error) {
	q := `SELECT id, COALESCE(symbol,''), COALESCE(rdate,''), COALESCE(rtype,'') FROM reports WHERE symbol <> ''`
	var args []any
	if symbol != "" {
		q += ` AND symbol = ?`
		args = append(args, symbol)
	} else {
		rts := systemFieldRTypes()
		q += ` AND rtype IN (` + placeholders(len(rts)) + `)`
		for _, rt := range rts {
			args = append(args, rt)
		}
	}
	q += ` ORDER BY rdate DESC, id DESC LIMIT 200`
	rows, err := s.readQuery(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	index := map[string]int{}
	for rows.Next() {
		var m Rep
		if err := rows.Scan(&m.ID, &m.Symbol, &m.Date, &m.RType); err != nil {
			return nil, err
		}
		key := m.Symbol + "|" + m.Date
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			out = append(out, Group{Key: key, Symbol: m.Symbol, Date: m.Date})
		}
		out[i].Members = append(out[i].Members, m)
	}
	return out, rows.Err()
}
