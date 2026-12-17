package app

// Report fields and configurable home cards (ADR 0052): the storage and HTTP side. The formula,
// dictionary and layout rules themselves are tested in internal/cardformula, internal/reportfield
// and internal/homecard.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/homecard"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/reportfield"
)

// cardServer is a v1 server with an administrator who can read the home feed.
func cardServer(t *testing.T) *Server {
	t.Helper()
	s := newV1Server(t)
	if err := s.st.UpsertUser(User{Username: "admin", PasswordHash: "h", Role: "admin"}); err != nil {
		t.Fatal(err)
	}
	return s
}

// ratingField is an extracted enum most tests define.
func ratingField() reportfield.Field {
	return reportfield.Field{Key: "rating", Label: "Rating", Type: "enum", RTypes: []string{predTestRtype},
		Source: reportfield.SourceExtract, InternalOnly: true,
		EnumValues: []reportfield.EnumValue{{V: "增持", Tone: reportfield.ToneUp}, {V: "减持", Tone: reportfield.ToneDown}},
		Rule:       &reportfield.Rule{Kind: reportfield.RuleLabel, Contains: "评级"}}
}

func targetField() reportfield.Field {
	return reportfield.Field{Key: "target_price", Label: "Target", Type: "price", RTypes: []string{predTestRtype}, Source: reportfield.SourceIngest}
}

// fullAccess is an internal reader the forecast policy answers in full.
var fullAccess = fieldAccess{internal: true, ledger: true}

func saveFields(t *testing.T, st *Store, fields ...reportfield.Field) {
	t.Helper()
	rev := st.readReportFields().Revision
	if _, err := st.SetReportFields(reportfield.Config{Fields: fields}, rev); err != nil {
		t.Fatalf("save fields: %v", err)
	}
}

func upsideItem() homecard.Item {
	return homecard.Item{ID: "upside", Enabled: true, Label: "Upside", Formula: "expected_price / live - 1",
		Format: homecard.FormatPercent, Color: homecard.ColorSign, Hide: homecard.Hide{AfterHorizon: true}}
}

func ratingItem() homecard.Item {
	return homecard.Item{ID: "rating", Enabled: true, Label: "Rating", Formula: "rating", Format: homecard.FormatText, Color: homecard.ColorEnum}
}

func saveLayout(t *testing.T, st *Store, items ...homecard.Item) {
	t.Helper()
	c := homecard.Default()
	c.Items = append(c.Items, items...)
	if _, err := st.SetCardLayout(c, st.readCardLayout().Revision); err != nil {
		t.Fatalf("save layout: %v", err)
	}
}

// homeCard returns the feed's card for one symbol.
func homeCard(t *testing.T, out map[string]any, symbol string) map[string]any {
	t.Helper()
	groups, _ := out["groups"].([]any)
	for _, g := range groups {
		m, _ := g.(map[string]any)
		if m["symbol"] == symbol {
			return m
		}
	}
	t.Fatalf("no card for %s", symbol)
	return nil
}

func TestMigrationAddsANullableFieldsColumnToReports(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	if err := verifyReportFieldsColumn(st.poolExec()); err != nil {
		t.Fatal(err)
	}
	// A hand-written path that never sets the column still inserts.
	if _, err := st.CreateManualReport(Rep{Symbol: "600160", Date: "2026-12-15", RType: "x", Title: "t", MD: "m"}); err != nil {
		t.Fatalf("a report without fields: %v", err)
	}
}

func TestDefaultsShowThePriceLineAndTheSystemFields(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	if c := st.CardLayout(); len(c.Items) != 1 || c.Items[0].Builtin != homecard.BuiltinQuote || !c.Items[0].Enabled {
		t.Fatalf("default layout = %+v", c)
	}
	var keys []string
	for _, f := range st.ReportFields().Fields {
		keys = append(keys, f.Key)
	}
	if strings.Join(keys, ",") != "expected_price,report_price,entry_price,horizon_end" {
		t.Fatalf("default dictionary = %v", keys)
	}
}

// An unreadable stored layout is never served half-parsed, and keeps nobody from saving.
func TestUnreadableStoredLayoutFallsBackToDefault(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	if err := st.SetSetting(cardLayoutKey, `{"items":[{"id":"x"`); err != nil {
		t.Fatal(err)
	}
	if c := st.readCardLayout(); len(c.Items) != 1 || c.Items[0].Builtin != homecard.BuiltinQuote {
		t.Fatalf("served %+v", c)
	}
	saveLayout(t, st, upsideItem())
}

func TestSavesAreRefusedWhenStale(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	saveFields(t, st, targetField())
	if _, err := st.SetReportFields(reportfield.Config{}, 0); err != errRevisionConflict {
		t.Fatalf("stale dictionary save: %v", err)
	}
	saveLayout(t, st, upsideItem())
	if _, err := st.SetCardLayout(homecard.Default(), 0); err != errRevisionConflict {
		t.Fatalf("stale layout save: %v", err)
	}
}

// A field a card item reads cannot be removed, nor retyped so the formula stops making sense.
func TestDictionaryCannotBreakTheLayout(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	saveFields(t, st, targetField())
	saveLayout(t, st, homecard.Item{ID: "tp", Enabled: true, Label: "Target", Formula: "target_price / live - 1",
		Format: homecard.FormatPercent, Color: homecard.ColorSign})
	rev := st.readReportFields().Revision
	_, err := st.SetReportFields(reportfield.Config{}, rev)
	herr, ok := err.(*homecard.Error)
	if !ok || herr.Item != "tp" {
		t.Fatalf("removing a used field: %v", err)
	}
	retyped := targetField()
	retyped.Type = "text"
	if _, err := st.SetReportFields(reportfield.Config{Fields: []reportfield.Field{retyped}}, rev); err == nil {
		t.Fatal("retyping a used field to text was accepted")
	}
	if _, ok := reportfield.ByKey(st.readReportFields(), "target_price"); !ok {
		t.Fatal("a refused save changed the dictionary")
	}
}

func TestIngestStoresFieldsAndReportsWhatItIgnored(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	saveFields(t, s.st, targetField(), ratingField())
	body := replaceOnce(ingestBody(string(predWire(nil))), `"body_md":"# body"`,
		`"body_md":"# x\n- 评级：增持（维持）","fields":{"target_price":"43.58","made_up":1,"expected_price":50}`)
	code, m := ingestPost(t, s, body)
	if code != http.StatusOK {
		t.Fatalf("ingest: %d %v", code, m)
	}
	ignored, _ := json.Marshal(m["fields_ignored"])
	if string(ignored) != `[{"key":"expected_price","reason":"system_field"},{"key":"made_up","reason":"unknown_key"}]` {
		t.Fatalf("fields_ignored = %s", ignored)
	}
	id := int64(m["id"].(float64))
	got := reportfield.Decode(s.st.reportFieldsRaw(id))
	if got["target_price"] != (reportfield.Stored{V: "43.58", Src: reportfield.SrcIngest}) {
		t.Fatalf("target = %+v", got["target_price"])
	}
	if r := got["rating"]; r.V != "增持" || r.Src != reportfield.SrcRule || r.At != "x:2" {
		t.Fatalf("rating = %+v", r)
	}
	// A fields value that is not an object is reported, and the report is still stored.
	for _, bad := range []string{`""`, `[]`, `"{\"rating\":\"x\"}"`} {
		body = replaceOnce(ingestBody(string(predWire(nil))), `"body_md":"# body"`, `"body_md":"# z","fields":`+bad)
		code, m := ingestPost(t, s, body)
		ignored, _ := json.Marshal(m["fields_ignored"])
		if code != http.StatusOK || string(ignored) != `[{"key":"fields","reason":"not_an_object"}]` {
			t.Fatalf("fields %s: %d %s", bad, code, ignored)
		}
	}
	// Nothing to ignore: the key is absent rather than an empty list.
	body = replaceOnce(ingestBody(string(predWire(nil))), `"body_md":"# body"`, `"body_md":"# y"`)
	if _, m := ingestPost(t, s, body); m["fields_ignored"] != nil {
		t.Fatalf("fields_ignored on a clean ingest: %v", m["fields_ignored"])
	}
}

func TestHandWrittenReportsAreExtractedOnSave(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	saveFields(t, s.st, ratingField())
	if got := s.extractedFields(predTestRtype, "- 评级：减持"); got != `{"rating":{"v":"减持","src":"rule","at":":1","q":"- 评级：减持"}}` {
		t.Fatalf("extracted = %s", got)
	}
	if got := s.extractedFields("other type", "- 评级：减持"); got != "" {
		t.Fatalf("another type took a value: %s", got)
	}
}

func TestHomeCarriesItemsAndEachCardsOwnValues(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	saveFields(t, s.st, ratingField())
	seedLedgerFor(t, s, "600160", "2026-10-17", `# body\n- 评级：增持`)
	if _, _, err := s.st.UpsertReport(Rep{Symbol: "600519", Date: "2026-10-17", RType: "other", Title: "other", MD: "- 评级：增持"}); err != nil {
		t.Fatal(err)
	}
	saveLayout(t, s.st, upsideItem(), ratingItem())

	out := homeAs(t, s, "", "admin")
	cards, _ := out["cards"].(map[string]any)
	items, _ := cards["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("items = %v", items)
	}
	if it, _ := items[1].(map[string]any); it["formula"] != "expected_price / live - 1" || fmt.Sprint(it["refs"]) != "[expected_price live]" {
		t.Fatalf("upside item = %v", it)
	}
	keys, _ := cards["keys"].(map[string]any)
	for _, k := range []string{"expected_price", "report_price", "rating"} {
		if _, ok := keys[k]; !ok {
			t.Fatalf("keys = %v, missing %s (live brings report_price)", keys, k)
		}
	}
	if cards["maxVisible"] != float64(homecard.DefaultVisible) || cards["today"] == "" {
		t.Fatalf("layout = %v", cards)
	}
	fields, _ := homeCard(t, out, "600160")["fields"].(map[string]any)
	// predWire: terminal 9.95 against a baseline of 8.52, horizon from the ledger.
	ep, _ := fields["expected_price"].(map[string]any)
	if ep["v"] != "9.95" || ep["d"] != "2026-10-17" || ep["h"] == nil {
		t.Fatalf("expected_price = %v", ep)
	}
	if rp, _ := fields["report_price"].(map[string]any); rp["v"] != "8.52" {
		t.Fatalf("report_price = %v", rp)
	}
	if r, _ := fields["rating"].(map[string]any); r["v"] != "增持" {
		t.Fatalf("rating = %v", r)
	}
	// The other card's report is not of the field's type.
	if other, _ := homeCard(t, out, "600519")["fields"].(map[string]any); len(other) != 0 {
		t.Fatalf("a card with no matching report carried values: %v", other)
	}
}

// Only an accepted set is a claim the portal stands behind, and the newest one wins.
func TestSystemValuesComeFromTheNewestAcceptedSet(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	seedLedgerFor(t, s, "600160", "2026-10-17", "# body")
	moved := predWire(func(m map[string]any) {
		claim(m, "expected_terminal", func(c map[string]any) { c["price"] = "11.20" })
	})
	if code, m := ingestPost(t, s, replaceOnce(ingestBody(string(moved)), `"body_md":"# body"`, `"body_md":"# v2"`)); code != http.StatusOK {
		t.Fatalf("revision ingest: %d %v", code, m)
	}
	saveLayout(t, s.st, upsideItem())
	fields, _ := homeCard(t, homeAs(t, s, "", "admin"), "600160")["fields"].(map[string]any)
	if ep, _ := fields["expected_price"].(map[string]any); ep["v"] != "11.20" {
		t.Fatalf("expected_price = %v, want the revision's", ep)
	}
	if _, err := s.st.exec(`UPDATE prediction_sets SET state='rejected'`); err != nil {
		t.Fatal(err)
	}
	s.st.dropHomeConfig()
	if fields, _ := homeCard(t, homeAs(t, s, "", "admin"), "600160")["fields"].(map[string]any); len(fields) != 0 {
		t.Fatalf("a rejected set was shown: %v", fields)
	}
}

// An internal-only field, and every item that reads it, is withheld from an external viewer.
func TestInternalOnlyFieldsAreWithheldFromExternalViewers(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	saveFields(t, s.st, ratingField())
	reportID, _ := seedLedgerFor(t, s, "600160", "2026-10-17", `# body\n- 评级：增持`)
	saveLayout(t, s.st, upsideItem(), ratingItem())
	groups := []Group{{Key: "k", Symbol: "600160", Members: []Rep{{ID: reportID, RType: predTestRtype, Date: "2026-10-17"}}}}

	inside := s.cardViewFor(fullAccess)
	if vals := s.groupValues(inside, groups)["k"]; len(vals) != 3 {
		t.Fatalf("internal viewer got %v", vals)
	}
	outside := s.cardViewFor(fieldAccess{ledger: true})
	if len(outside.items) != 2 {
		t.Fatalf("external items = %+v, want quote and upside", outside.items)
	}
	if vals := s.groupValues(outside, groups)["k"]; vals["rating"].V != "" || len(vals) != 2 {
		t.Fatalf("external viewer got %v", vals)
	}
	if f, _ := s.reportFieldValues(&Rep{ID: reportID, RType: predTestRtype, Fields: s.st.reportFieldsRaw(reportID)}, fieldAccess{ledger: true}); f["rating"].V != "" {
		t.Fatalf("report page leaked an internal field: %v", f)
	}
}

func TestQuoteOffAndNoFormulasSendsNoKeys(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	seedLedgerFor(t, s, "600160", "2026-10-17", "# body")
	c := homecard.Default()
	c.Items[0].Enabled = false
	if _, err := s.st.SetCardLayout(c, 0); err != nil {
		t.Fatal(err)
	}
	out := homeAs(t, s, "", "admin")
	cards, _ := out["cards"].(map[string]any)
	if items, _ := cards["items"].([]any); len(items) != 0 {
		t.Fatalf("items = %v", items)
	}
	if fields := homeCard(t, out, "600160")["fields"]; fields != nil {
		t.Fatalf("values were read with nothing to show: %v", fields)
	}
}

func TestReportPageCarriesItsOwnFieldsWithSources(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	saveFields(t, s.st, ratingField(), targetField())
	body := replaceOnce(ingestBody(string(predWire(nil))), `"body_md":"# body"`, `"body_md":"## 摘要\n- 评级：增持","fields":{"target_price":43.58}`)
	_, m := ingestPost(t, s, body)
	id := int64(m["id"].(float64))
	fields, horizon := s.reportFieldValues(&Rep{ID: id, RType: predTestRtype, Fields: s.st.reportFieldsRaw(id)}, fullAccess)
	if fields["rating"] != (reportFieldOut{V: "增持", Src: "rule", At: "摘要:2", Q: "- 评级：增持", Label: "Rating", Type: "enum"}) {
		t.Fatalf("rating = %+v", fields["rating"])
	}
	if fields["target_price"] != (reportFieldOut{V: "43.58", Src: "ingest", Label: "Target", Type: "price"}) || fields["expected_price"].Src != "system" || horizon == "" {
		t.Fatalf("fields = %+v horizon %q", fields, horizon)
	}
}

func TestAdminRoundTripsAndAudits(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	saveBody := func(fields ...reportfield.Field) string {
		b, _ := json.Marshal(reportFieldsSave{Revision: s.st.readReportFields().Revision, Fields: fields})
		return string(b)
	}
	if code, m := call(t, s.apiReportFieldsSave, saveBody(targetField()), "admin"); code != http.StatusOK || m["revision"] != float64(1) {
		t.Fatalf("save fields: %d %v", code, m)
	}
	bad := targetField()
	bad.Key = "Bad Key"
	if code, m := call(t, s.apiReportFieldsSave, saveBody(bad), "admin"); code != http.StatusBadRequest || m["code"] != "report_fields_invalid" {
		t.Fatalf("invalid field: %d %v", code, m)
	}
	if code, m := call(t, s.apiReportFieldsSave, `{"revision":0,"fields":[]}`, "admin"); code != http.StatusConflict || m["code"] != "stale_revision" || m["revision"] != float64(1) {
		t.Fatalf("stale: %d %v", code, m)
	}

	layout := homecard.Default()
	layout.Items = append(layout.Items, homecard.Item{ID: "tp", Enabled: true, Label: "Target", Formula: "target_pric / live", Format: "percent", Color: "sign"})
	b, _ := json.Marshal(layout)
	code, m := call(t, s.apiCardFieldsSave, string(b), "admin")
	if code != http.StatusBadRequest || m["code"] != "card_fields_invalid" || m["item"] != "tp" || m["reason"] != homecard.ErrFormula {
		t.Fatalf("bad formula: %d %v", code, m)
	}
	if f, _ := m["formula"].(map[string]any); f["code"] != "unknown_key" || f["pos"] != float64(0) {
		t.Fatalf("formula error = %v", m["formula"])
	}
	layout.Items[1].Formula = "target_price / live - 1"
	b, _ = json.Marshal(layout)
	if code, m := call(t, s.apiCardFieldsSave, string(b), "admin"); code != http.StatusOK {
		t.Fatalf("save layout: %d %v", code, m)
	}
	// The dictionary now refuses to drop the key the item reads.
	if code, m := call(t, s.apiReportFieldsSave, saveBody(), "admin"); code != http.StatusConflict || m["code"] != "field_in_use" || m["item"] != "tp" {
		t.Fatalf("drop used key: %d %v", code, m)
	}

	rec := httptest.NewRecorder()
	s.apiReportFields(rec, httptest.NewRequest("GET", "/api/admin/report-fields", nil), "admin")
	var got struct {
		Fields []reportfield.Field `json:"fields"`
		UsedBy map[string][]string `json:"usedBy"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Fields) != 5 || fmt.Sprint(got.UsedBy["target_price"]) != "[Target]" {
		t.Fatalf("GET report fields: %v %s", err, rec.Body.String())
	}
	if _, n := s.st.ListAudit(AuditFilter{Action: AuditPolicyChange, TargetID: reportFieldsKey}); n != 1 {
		t.Fatalf("dictionary saves audited %d times, want 1", n)
	}
	if _, n := s.st.ListAudit(AuditFilter{Action: AuditPolicyChange, TargetID: cardLayoutKey}); n != 1 {
		t.Fatalf("layout saves audited %d times, want 1", n)
	}
}

func TestDryRunAndReextract(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	for i, md := range []string{"- 评级：增持", "- 评级：谨慎增持", "nothing"} {
		if _, _, err := s.st.UpsertReport(Rep{Symbol: fmt.Sprintf("60000%d", i), Date: "2026-12-1" + fmt.Sprint(i), RType: predTestRtype, Title: "t", MD: md}); err != nil {
			t.Fatal(err)
		}
	}
	// A value the producer sent is never replaced by a rule.
	sentID, _, err := s.st.UpsertReport(Rep{Symbol: "600009", Date: "2026-12-01", RType: predTestRtype, Title: "t", MD: "- 评级：增持",
		Fields: `{"rating":{"v":"减持","src":"ingest"}}`})
	if err != nil {
		t.Fatal(err)
	}
	f, _ := json.Marshal(ratingField())
	code, m := call(t, s.apiReportFieldsDryRun, string(f), "admin")
	if code != http.StatusOK || m["hits"] != float64(2) || m["total"] != float64(4) {
		t.Fatalf("dry run: %d %v", code, m)
	}
	rows, _ := m["rows"].([]any)
	if r, _ := rows[1].(map[string]any); r["ok"] != false || r["miss"] != reportfield.MissInvalidValue {
		t.Fatalf("a qualified rating must miss: %v", r)
	}

	// Saved after the reports, so only a re-extraction fills them in.
	saveFields(t, s.st, ratingField())
	done, hits, err := s.st.reextractField(t.Context(), ratingField(), func(int, int) {})
	if err != nil || done != 4 || hits != 2 {
		t.Fatalf("reextract: done %d hits %d err %v", done, hits, err)
	}
	if got := reportfield.Decode(s.st.reportFieldsRaw(sentID))["rating"]; got.V != "减持" || got.Src != reportfield.SrcIngest {
		t.Fatalf("a sent value was overwritten: %+v", got)
	}
	cov := s.st.fieldCoverage(s.st.readReportFields(), "2026-12-01")["rating"]
	if cov.Total != 4 || cov.Hits != 2 {
		t.Fatalf("coverage = %+v", cov)
	}
	if code, _ := call(t, s.apiReportFieldsReextract, "", "admin"); code != http.StatusNotFound {
		t.Fatalf("re-extract without a key: %d", code)
	}
}

// The ledger read runs on both drivers. On Postgres the database is shared with other tests, so
// this uses report ids nothing else writes and removes only its own rows.
func TestReportLedgerValuesOnBothDrivers(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, st *Store, base int64) {
		const older, newer, rejected = 1, 2, 3
		ids := []int64{base + older, base + newer, base + rejected}
		t.Cleanup(func() {
			_, _ = st.exec(`DELETE FROM prediction_claims WHERE set_id IN (SELECT id FROM prediction_sets WHERE report_id IN (?,?,?))`, ids[0], ids[1], ids[2])
			_, _ = st.exec(`DELETE FROM prediction_sets WHERE report_id IN (?,?,?)`, ids[0], ids[1], ids[2])
		})
		seed := func(reportID int64, madeAt, state string, base *int64, terminal int64) {
			setID, err := st.insertID(`INSERT INTO prediction_sets(report_id, rtype, made_at, made_on, cohort, state, payload_sha256,
				emitted_base_fen, emitted_base_as_of, horizon_end) VALUES(?,?,?,?,?,?,?,?,?,?)`,
				reportID, predTestRtype, madeAt, madeAt[:10], madeAt[:7], state, fmt.Sprintf("sha-%d-%s", reportID, madeAt),
				base, "2026-10-16", "2027-10-16")
			if err != nil {
				t.Fatalf("seed set: %v", err)
			}
			if _, err := st.exec(`INSERT INTO prediction_claims(set_id, claim_key, kind, price_fen) VALUES(?,?,?,?)`,
				setID, "expected_terminal", kindTerminal, terminal); err != nil {
				t.Fatalf("seed claim: %v", err)
			}
		}
		ref := int64(852)
		seed(ids[0], "2026-10-16T14:40:12Z", predStateAccepted, &ref, 995)
		seed(ids[1], "2026-10-16T14:40:12Z", predStateAccepted, nil, 900)
		seed(ids[1], "2026-10-17T14:40:12Z", predStateAccepted, &ref, 1120) // the revision wins
		seed(ids[2], "2026-10-16T14:40:12Z", predStateRejected, &ref, 700)

		got := st.reportLedgerValues(ids)
		if v := got[ids[0]]; v == nil || v.values[reportfield.ExpectedPrice] != "9.95" || v.values[reportfield.ReportPrice] != "8.52" || v.horizon != "2027-10-16" {
			t.Fatalf("older report = %+v", v)
		}
		if v := got[ids[1]]; v == nil || v.values[reportfield.ExpectedPrice] != "11.20" {
			t.Fatalf("revised report = %+v, want the newest set", v)
		}
		if _, ok := got[ids[2]]; ok {
			t.Fatal("a rejected set was read")
		}
	}
	t.Run("sqlite", func(t *testing.T) { check(t, newTestStore(t), 0) })
	t.Run("postgres", func(t *testing.T) {
		dsn := testPostgresDSN(t)
		st, err := OpenStore("postgres", dsn)
		if err != nil {
			t.Fatalf("OpenStore postgres: %v", err)
		}
		t.Cleanup(func() { st.Close() })
		check(t, st, 9_052_000_000)
	})
}

// The stored-fields read and the coverage LIKE run on both drivers.
func TestStoredFieldsAndCoverageOnPostgres(t *testing.T) {
	t.Parallel()
	dsn := testPostgresDSN(t)
	st, err := OpenStore("postgres", dsn)
	if err != nil {
		t.Fatalf("OpenStore postgres: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	rtype := "card-fields-pg-test"
	t.Cleanup(func() { _, _ = st.exec(`DELETE FROM reports WHERE rtype=?`, rtype) })
	id, _, err := st.UpsertReport(Rep{Symbol: "600160", Date: "2026-12-15", RType: rtype, Title: "pg", MD: "m",
		Fields: `{"rating":{"v":"x","src":"ingest"},"ratingx":{"v":"y","src":"ingest"}}`})
	if err != nil {
		t.Fatal(err)
	}
	if got := st.reportFieldsFor([]int64{id})[id]["rating"].V; got != "x" {
		t.Fatalf("read = %q", got)
	}
	// The underscore in a key must not match any character: rating_x is not on the report.
	c := reportfield.Config{Fields: []reportfield.Field{
		{Key: "rating", RTypes: []string{rtype}, Source: reportfield.SourceIngest},
		{Key: "rating_x", RTypes: []string{rtype}, Source: reportfield.SourceIngest},
	}}
	cov := st.fieldCoverage(c, "2026-12-01")
	if cov["rating"] != (fieldCoverage{Hits: 1, Total: 1}) || cov["rating_x"] != (fieldCoverage{Hits: 0, Total: 1}) {
		t.Fatalf("coverage = %+v", cov)
	}
}

// The stand-in a live formula brings (report_price) and the horizon that rides on ledger values are
// fields too: an outsider who may not see them gets neither, even though no item names them.
func TestImpliedKeysFollowTheirOwnVisibility(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	saveFields(t, s.st,
		reportfield.Field{Key: reportfield.ReportPrice, InternalOnly: true},
		reportfield.Field{Key: reportfield.HorizonEnd, InternalOnly: true})
	reportID, _ := seedLedgerFor(t, s, "600160", "2026-10-17", "# body")
	saveLayout(t, s.st, upsideItem())
	groups := []Group{{Key: "k", Symbol: "600160", Members: []Rep{{ID: reportID, RType: predTestRtype, Date: "2026-10-17"}}}}

	outside := s.cardViewFor(fieldAccess{ledger: true})
	if slices.Contains(outside.keys, reportfield.ReportPrice) {
		t.Fatalf("outsider keys = %v, want no report_price", outside.keys)
	}
	vals := s.groupValues(outside, groups)["k"]
	if _, ok := vals[reportfield.ReportPrice]; ok || vals[reportfield.ExpectedPrice].H != "" {
		t.Fatalf("outsider values = %+v, want no report_price and no horizon", vals)
	}
	if f, horizon := s.reportFieldValues(&Rep{ID: reportID, RType: predTestRtype, Fields: s.st.reportFieldsRaw(reportID)}, fieldAccess{ledger: true}); horizon != "" || f[reportfield.ReportPrice].V != "" {
		t.Fatalf("report page leaked: fields %v horizon %q", f, horizon)
	}

	inside := s.groupValues(s.cardViewFor(fullAccess), groups)["k"]
	if inside[reportfield.ReportPrice].V == "" || inside[reportfield.ExpectedPrice].H == "" {
		t.Fatalf("insider values = %+v, want report_price and the horizon", inside)
	}
}

// Ledger figures follow the forecast reader policy, not just internal-only: a reader the forecast
// chip would not answer sees no system field anywhere, and items built on one are withheld.
func TestSystemFieldsFollowForecastAccess(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	reportID, _ := seedLedgerFor(t, s, "600160", "2026-10-17", "# body")
	saveLayout(t, s.st, upsideItem())
	groups := []Group{{Key: "k", Symbol: "600160", Members: []Rep{{ID: reportID, RType: predTestRtype, Date: "2026-10-17"}}}}

	noLedger := fieldAccess{internal: true}
	v := s.cardViewFor(noLedger)
	if len(v.items) != 1 || len(v.keys) != 0 || v.needLedger {
		t.Fatalf("view = %+v, want the quote only and no ledger read", v)
	}
	if vals := s.groupValues(v, groups); len(vals) != 0 {
		t.Fatalf("values = %v", vals)
	}
	if f, horizon := s.reportFieldValues(&Rep{ID: reportID, RType: predTestRtype, Fields: s.st.reportFieldsRaw(reportID)}, noLedger); len(f) != 0 || horizon != "" {
		t.Fatalf("report page = %v %q", f, horizon)
	}

	// The access itself: an admin is answered in full; a plain reader only when the reader
	// stage is full.
	if a := s.fieldAccessFor(context.Background(), "admin"); !a.ledger || !a.internal {
		t.Fatalf("admin access = %+v", a)
	}
	if a := s.fieldAccessFor(context.Background(), ""); a.ledger {
		t.Fatalf("anonymous access = %+v, want no ledger", a)
	}
}

// A stored value that no longer fits its field (retyped, or a deleted key recreated) is not read,
// and the report page lists only fields that apply to the report's type.
func TestStaleAndInapplicableValuesAreNotShown(t *testing.T) {
	t.Parallel()
	s := cardServer(t)
	f := ratingField()
	f.InternalOnly = false
	saveFields(t, s.st, f)
	reportID, _ := seedLedgerFor(t, s, "600160", "2026-10-17", `# body\n- 评级：增持`)
	if got, _ := s.reportFieldValues(&Rep{ID: reportID, RType: predTestRtype, Fields: s.st.reportFieldsRaw(reportID)}, fullAccess); got["rating"].V != "增持" {
		t.Fatalf("before: %v", got)
	}

	// Recreated as a price: the stored enum string is no longer a value of it.
	f.Type, f.EnumValues, f.Source, f.Rule = "price", nil, reportfield.SourceIngest, nil
	saveFields(t, s.st, f)
	if got, _ := s.reportFieldValues(&Rep{ID: reportID, RType: predTestRtype, Fields: s.st.reportFieldsRaw(reportID)}, fullAccess); got["rating"].V != "" {
		t.Fatalf("stale value shown: %v", got)
	}

	// Moved off this report type: no longer listed for it.
	f = ratingField()
	f.InternalOnly, f.RTypes = false, []string{"other"}
	saveFields(t, s.st, f)
	if got, _ := s.reportFieldValues(&Rep{ID: reportID, RType: predTestRtype, Fields: s.st.reportFieldsRaw(reportID)}, fullAccess); got["rating"].V != "" {
		t.Fatalf("inapplicable value shown: %v", got)
	}
}
