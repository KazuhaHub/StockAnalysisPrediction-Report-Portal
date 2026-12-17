package app

// Report fields (ADR 0052 section 1): the storage and HTTP side of internal/reportfield.
//
// The dictionary is a site setting, meta['report_fields']. Values live on the report row, in
// reports.fields. System fields are not stored there: they are read from the prediction ledger
// when shown, so the ledger stays their only truth.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/cardformula"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/homecard"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/reportfield"
)

const (
	reportFieldsKey = "report_fields"
	// How many reports a dry run and the coverage count look at.
	fieldDryRunReports = 20
	fieldCoverageDays  = 30
	// Rows a re-extraction reads per batch.
	reextractBatch = 200
)

// errRevisionConflict is a save based on settings someone else has changed since they were read.
var errRevisionConflict = errors.New("the settings were changed by someone else")

// fieldSettingsMu serialises the read-check-write of both revisioned settings (the dictionary and
// the card layout), so two saves cannot both pass the revision check.
var fieldSettingsMu sync.Mutex

// systemFieldRTypes are the report types the ledger covers.
func systemFieldRTypes() []string {
	out := make([]string, 0, len(predictionRtypes))
	for rt := range predictionRtypes {
		out = append(out, rt)
	}
	return uniqSorted(out)
}

// storedReportFields is the dictionary as an administrator saved it, without the system fields.
// An unreadable or invalid value is logged and treated as empty, keeping its revision so the next
// save is not refused as stale.
func (s *Store) storedReportFields() reportfield.Config {
	raw := s.GetSetting(reportFieldsKey, "")
	if raw == "" {
		return reportfield.Config{}
	}
	var c reportfield.Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		log.Printf("report fields: stored value is unreadable, showing the system fields only: %v", err)
		return reportfield.Config{}
	}
	if err := reportfield.Validate(c); err != nil {
		log.Printf("report fields: stored value is invalid, showing the system fields only: %v", err)
		return reportfield.Config{Revision: c.Revision}
	}
	return c
}

// readReportFields reads the full dictionary from the database. ReportFields is the cached read.
func (s *Store) readReportFields() reportfield.Config {
	return reportfield.WithSystem(s.storedReportFields(), systemFieldRTypes())
}

// ReportFields is the dictionary, system fields first, cached with the rest of the home config.
// Callers must not modify the result.
func (s *Store) ReportFields() reportfield.Config { return s.homeConfigSnap().fields }

// SetReportFields stores the dictionary after checking it against the card layout that reads it:
// a key the layout uses cannot be removed, nor its type changed so that a formula stops making
// sense. The returned error is errRevisionConflict, a *reportfield validation error, or a
// *homecard.Error naming the card item the change would break.
func (s *Store) SetReportFields(c reportfield.Config, expectRevision int) (int, error) {
	fieldSettingsMu.Lock()
	defer fieldSettingsMu.Unlock()
	current := s.storedReportFields()
	if current.Revision != expectRevision {
		return current.Revision, errRevisionConflict
	}
	c = reportfield.Normalize(c)
	if err := reportfield.Validate(c); err != nil {
		return current.Revision, fieldsInvalid{err}
	}
	full := reportfield.WithSystem(c, systemFieldRTypes())
	if herr := homecard.Validate(s.readCardLayout(), reportfield.TypesOf(full)); herr != nil {
		return current.Revision, herr
	}
	c.Revision = current.Revision + 1
	b, err := json.Marshal(reportfield.ForStorage(c))
	if err != nil {
		return current.Revision, err
	}
	if err := s.SetSetting(reportFieldsKey, string(b)); err != nil {
		return current.Revision, err
	}
	s.dropHomeConfig()
	return c.Revision, nil
}

type fieldsInvalid struct{ error }

// extractedFields runs the extraction rules on a body that has no producer to send fields: a
// hand-written report.
func (s *Server) extractedFields(rtype, md string) string {
	values, _ := reportfield.ForIngest(s.st.ReportFields(), rtype, nil, md)
	return reportfield.Encode(values)
}

// reportFieldsRaw reads one report's stored fields ("" for none or a missing report).
func (s *Store) reportFieldsRaw(id int64) string {
	var raw *string
	if err := s.queryRow(`SELECT fields FROM reports WHERE id=?`, id).Scan(&raw); err != nil || raw == nil {
		return ""
	}
	return *raw
}

// reportFieldsFor reads the stored fields of many reports in one query. A failed read is logged
// and returns nothing: fields decorate a page and never fail it.
func (s *Store) reportFieldsFor(ids []int64) map[int64]map[string]reportfield.Stored {
	out := map[int64]map[string]reportfield.Stored{}
	if len(ids) == 0 {
		return out
	}
	rows, err := s.readQuery(`SELECT id, fields FROM reports WHERE id IN (`+placeholders(len(ids))+`) AND fields IS NOT NULL`, int64Args(ids)...)
	if err != nil {
		log.Printf("report fields: read failed: %v", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			log.Printf("report fields: scan failed: %v", err)
			return map[int64]map[string]reportfield.Stored{}
		}
		if m := reportfield.Decode(raw); m != nil {
			out[id] = m
		}
	}
	return out
}

// ledgerFieldValues is what the newest accepted prediction set of one report says, as system
// field values (yuan decimals and a date) plus the horizon.
type ledgerFieldValues struct {
	values  map[string]string
	horizon string
}

// reportLedgerValues reads the newest accepted set for each report in one query. A failed read is
// logged and returns nothing.
func (s *Store) reportLedgerValues(reportIDs []int64) map[int64]*ledgerFieldValues {
	out := map[int64]*ledgerFieldValues{}
	if len(reportIDs) == 0 {
		return out
	}
	args := append(int64Args(reportIDs), predStateAccepted)
	rows, err := s.readQuery(`SELECT ps.report_id, ps.id, ps.emitted_base_fen, ps.horizon_end, pc.kind, pc.price_fen
		FROM prediction_sets ps LEFT JOIN prediction_claims pc ON pc.set_id = ps.id
		WHERE ps.report_id IN (`+placeholders(len(reportIDs))+`) AND ps.state = ?
		ORDER BY ps.report_id, ps.made_at DESC, ps.id DESC`, args...)
	if err != nil {
		log.Printf("report fields: ledger read failed: %v", err)
		return out
	}
	defer rows.Close()
	newest := map[int64]int64{} // report -> its newest set
	for rows.Next() {
		var (
			reportID, setID int64
			base, price     *int64
			horizon         string
			kind            *string
		)
		if err := rows.Scan(&reportID, &setID, &base, &horizon, &kind, &price); err != nil {
			log.Printf("report fields: ledger scan failed: %v", err)
			return map[int64]*ledgerFieldValues{}
		}
		if id, ok := newest[reportID]; ok && id != setID {
			continue // an older set of a report already read
		}
		newest[reportID] = setID
		v := out[reportID]
		if v == nil {
			v = &ledgerFieldValues{values: map[string]string{}, horizon: horizon}
			if base != nil {
				v.values[reportfield.ReportPrice] = string(yuan(*base))
			}
			if horizon != "" {
				v.values[reportfield.HorizonEnd] = horizon
			}
			out[reportID] = v
		}
		if kind == nil || price == nil {
			continue
		}
		switch *kind {
		case kindTerminal:
			v.values[reportfield.ExpectedPrice] = string(yuan(*price))
		case kindEntry:
			v.values[reportfield.EntryPrice] = string(yuan(*price))
		}
	}
	return out
}

// fieldReader answers what one of a set of reports holds, from the stored column and the ledger,
// read once for all of them.
type fieldReader struct {
	stored map[int64]map[string]reportfield.Stored
	ledger map[int64]*ledgerFieldValues
}

func (s *Store) newFieldReader(ids []int64, needLedger bool) fieldReader {
	r := fieldReader{stored: s.reportFieldsFor(ids)}
	if needLedger {
		r.ledger = s.reportLedgerValues(ids)
	} else {
		r.ledger = map[int64]*ledgerFieldValues{}
	}
	return r
}

func (r fieldReader) value(id int64, key string) (string, bool) {
	if reportfield.IsSystem(key) {
		if l := r.ledger[id]; l != nil {
			v, ok := l.values[key]
			return v, ok
		}
		return "", false
	}
	v, ok := r.stored[id][key]
	return v.V, ok
}

func (r fieldReader) horizon(id int64) string {
	if l := r.ledger[id]; l != nil {
		return l.horizon
	}
	return ""
}

// GET /api/admin/report-fields — the dictionary, the report types it can apply to, how often each
// field has had a value lately, and which card items read each key.
func (s *Server) apiReportFields(w http.ResponseWriter, r *http.Request, user string) {
	c := s.st.readReportFields()
	layout := s.st.readCardLayout()
	usedBy := map[string][]string{}
	for _, it := range layout.Items {
		if it.Builtin != "" {
			continue
		}
		f, err := cardformula.Parse(it.Formula, reportfield.TypesOf(c))
		if err != nil {
			continue
		}
		for _, k := range f.Refs {
			if k != cardformula.Live {
				usedBy[k] = append(usedBy[k], it.Label)
			}
		}
	}
	writeJSON(w, map[string]any{
		"revision":  c.Revision,
		"fields":    c.Fields,
		"rtypes":    uniqSorted(s.st.DiscoveredTypes()),
		"coverage":  s.st.fieldCoverage(c, s.coverageSince()),
		"usedBy":    usedBy,
		"reextract": reextractStatuses(s.st),
	})
}

func (s *Server) coverageSince() string {
	return time.Now().In(s.panelLocation()).AddDate(0, 0, -fieldCoverageDays).Format("2006-01-02")
}

type fieldCoverage struct {
	Hits  int `json:"hits"`
	Total int `json:"total"`
}

// fieldCoverage counts, per field, the reports since a date of the types it applies to and how many
// of them carry it: the number that shows a rule has stopped matching. Stored fields are matched
// on the column's encoding, where every entry is spelled `"key":{` (reportfield.Encode).
func (s *Store) fieldCoverage(c reportfield.Config, since string) map[string]fieldCoverage {
	out := map[string]fieldCoverage{}
	for _, f := range c.Fields {
		if len(f.RTypes) == 0 {
			continue
		}
		hit, hitArg := `fields LIKE ? ESCAPE '\'`, any(reportfield.CoveragePattern(f.Key))
		if f.Source == reportfield.SourceSystem {
			hit = `EXISTS (SELECT 1 FROM prediction_sets ps WHERE ps.report_id = reports.id AND ps.state = ?)`
			hitArg = predStateAccepted
		}
		args := []any{hitArg, since}
		for _, rt := range f.RTypes {
			args = append(args, rt)
		}
		var cov fieldCoverage
		err := s.readQueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN `+hit+` THEN 1 ELSE 0 END), 0) FROM reports
			WHERE rdate >= ? AND rtype IN (`+placeholders(len(f.RTypes))+`)`, args...).Scan(&cov.Total, &cov.Hits)
		if err != nil {
			log.Printf("report fields: coverage of %s failed: %v", f.Key, err)
			continue
		}
		out[f.Key] = cov
	}
	return out
}

type reportFieldsSave struct {
	Revision int                 `json:"revision"`
	Fields   []reportfield.Field `json:"fields"`
}

// POST /api/admin/report-fields — replace the dictionary. Refused as a whole when any field is
// invalid, when it is based on a stale revision, or when it would break a card item.
func (s *Server) apiReportFieldsSave(w http.ResponseWriter, r *http.Request, user string) {
	var in reportFieldsSave
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	before := s.st.readReportFields()
	rev, err := s.st.SetReportFields(reportfield.Config{Fields: in.Fields}, in.Revision)
	var herr *homecard.Error
	var invalid fieldsInvalid
	switch {
	case errors.Is(err, errRevisionConflict):
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]any{"error": err.Error(), "code": "stale_revision", "revision": rev})
		return
	case errors.As(err, &invalid):
		jsonErrorCode(w, http.StatusBadRequest, "report_fields_invalid", invalid.Error())
		return
	case errors.As(err, &herr):
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]any{"error": herr.Error(), "code": "field_in_use", "item": herr.Item})
		return
	case err != nil:
		jsonError(w, http.StatusInternalServerError, "could not save the report fields")
		return
	}
	s.recordChange(r, user, AuditPolicyChange, "settings", reportFieldsKey, fieldDictionaryDiff(before, s.st.readReportFields()))
	writeJSON(w, map[string]any{"ok": true, "revision": rev})
}

// fieldDictionaryDiff is the audit detail of a dictionary save: which keys came, went or changed.
func fieldDictionaryDiff(before, after reportfield.Config) map[string]any {
	old := map[string]string{}
	for _, f := range before.Fields {
		b, _ := json.Marshal(f)
		old[f.Key] = string(b)
	}
	var added, changed []string
	for _, f := range after.Fields {
		b, _ := json.Marshal(f)
		prev, ok := old[f.Key]
		switch {
		case !ok:
			added = append(added, f.Key)
		case prev != string(b):
			changed = append(changed, f.Key)
		}
		delete(old, f.Key)
	}
	removed := make([]string, 0, len(old))
	for k := range old {
		removed = append(removed, k)
	}
	return map[string]any{"added": added, "changed": changed, "removed": uniqSorted(removed)}
}

type fieldDryRunRow struct {
	ID     int64  `json:"id"`
	Symbol string `json:"symbol"`
	Name   string `json:"name"`
	Title  string `json:"title"`
	Date   string `json:"date"`
	OK     bool   `json:"ok"`
	Value  string `json:"value,omitempty"`
	At     string `json:"at,omitempty"`
	Line   string `json:"line,omitempty"`
	Miss   string `json:"miss,omitempty"`
}

// POST /api/admin/report-fields/dry-run — run one field's rule, as the editor holds it, on the
// newest reports of its types. Nothing is stored.
func (s *Server) apiReportFieldsDryRun(w http.ResponseWriter, r *http.Request, user string) {
	var f reportfield.Field
	if err := readJSON(r, &f); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	f = reportfield.Normalize(reportfield.Config{Fields: []reportfield.Field{f}}).Fields[0]
	if f.Source != reportfield.SourceExtract {
		jsonErrorCode(w, http.StatusBadRequest, "report_fields_invalid", "only an extracted field has a rule to try")
		return
	}
	if err := reportfield.ValidateField(f); err != nil {
		jsonErrorCode(w, http.StatusBadRequest, "report_fields_invalid", err.Error())
		return
	}
	reports, err := s.st.newestReportsOfTypes(f.RTypes, fieldDryRunReports)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not read reports")
		return
	}
	rows := make([]fieldDryRunRow, 0, len(reports))
	hits := 0
	for _, rep := range reports {
		hit := reportfield.Extract(f, rep.MD)
		if hit.OK {
			hits++
		}
		rows = append(rows, fieldDryRunRow{ID: rep.ID, Symbol: rep.Symbol, Name: rep.Name, Title: rep.Title, Date: rep.Date,
			OK: hit.OK, Value: hit.Value, At: hit.At, Line: hit.Line, Miss: hit.Miss})
	}
	writeJSON(w, map[string]any{"rows": rows, "hits": hits, "total": len(rows)})
}

// newestReportsOfTypes reads the newest reports of some types with their Markdown.
func (s *Store) newestReportsOfTypes(rtypes []string, limit int) ([]Rep, error) {
	if len(rtypes) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(rtypes)+1)
	for _, rt := range rtypes {
		args = append(args, rt)
	}
	args = append(args, limit)
	rows, err := s.readQuery(`SELECT id, COALESCE(symbol,''), COALESCE(name,''), COALESCE(title,''), COALESCE(rdate,''), COALESCE(body_md,'')
		FROM reports WHERE rtype IN (`+placeholders(len(rtypes))+`) ORDER BY rdate DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rep
	for rows.Next() {
		var rep Rep
		if err := rows.Scan(&rep.ID, &rep.Symbol, &rep.Name, &rep.Title, &rep.Date, &rep.MD); err != nil {
			return nil, err
		}
		out = append(out, rep)
	}
	return out, rows.Err()
}

// Re-extraction: rerun one field's rule over every report of its types, in the background. It
// touches only that key, and never a value the producer sent (an ingested value beats a rule).

type reextractStatus struct {
	Running bool   `json:"running"`
	Done    int    `json:"done"`
	Hits    int    `json:"hits"`
	Error   string `json:"error,omitempty"`
	Started string `json:"started"`
}

var (
	reextractMu   sync.Mutex
	reextractJobs = map[*Store]map[string]*reextractStatus{}
)

func reextractStatuses(st *Store) map[string]reextractStatus {
	reextractMu.Lock()
	defer reextractMu.Unlock()
	out := map[string]reextractStatus{}
	for k, v := range reextractJobs[st] {
		out[k] = *v
	}
	return out
}

// POST /api/admin/report-fields/{key}/reextract — start rerunning a saved field's rule. 409 while a
// run for the same key is still going.
func (s *Server) apiReportFieldsReextract(w http.ResponseWriter, r *http.Request, user string) {
	key := r.PathValue("key")
	f, ok := reportfield.ByKey(s.st.readReportFields(), key)
	if !ok || f.Source != reportfield.SourceExtract || f.Rule == nil {
		jsonErrorCode(w, http.StatusNotFound, "no_such_field", "no saved extracted field has this key")
		return
	}
	st := &reextractStatus{Running: true, Started: time.Now().UTC().Format(time.RFC3339)}
	reextractMu.Lock()
	if reextractJobs[s.st] == nil {
		reextractJobs[s.st] = map[string]*reextractStatus{}
	}
	if cur := reextractJobs[s.st][key]; cur != nil && cur.Running {
		reextractMu.Unlock()
		jsonErrorCode(w, http.StatusConflict, "reextract_running", "this field is already being re-extracted")
		return
	}
	reextractJobs[s.st][key] = st
	reextractMu.Unlock()
	s.recordChange(r, user, AuditPolicyChange, "settings", reportFieldsKey, map[string]any{"reextract": key})
	go func() {
		done, hits, err := s.st.reextractField(context.Background(), f, func(done, hits int) {
			reextractMu.Lock()
			st.Done, st.Hits = done, hits
			reextractMu.Unlock()
		})
		reextractMu.Lock()
		st.Running, st.Done, st.Hits = false, done, hits
		if err != nil {
			st.Error = err.Error()
			log.Printf("report fields: re-extracting %s stopped after %d reports: %v", key, done, err)
		}
		reextractMu.Unlock()
	}()
	writeJSON(w, okJSON)
}

// reextractField rewrites one key on every report of the field's types, in id order and in batches.
// Each row is updated only if its column is still what was read, so an ingest that lands meanwhile
// is never overwritten with values computed from the body it replaced; such a row keeps the
// ingest's own extraction, which already ran the current rule.
func (s *Store) reextractField(ctx context.Context, f reportfield.Field, progress func(done, hits int)) (done, hits int, err error) {
	var after int64
	for {
		if err := ctx.Err(); err != nil {
			return done, hits, err
		}
		args := []any{after}
		for _, rt := range f.RTypes {
			args = append(args, rt)
		}
		args = append(args, reextractBatch)
		rows, err := s.readQuery(`SELECT id, COALESCE(fields,''), COALESCE(body_md,'') FROM reports
			WHERE id > ? AND rtype IN (`+placeholders(len(f.RTypes))+`) ORDER BY id LIMIT ?`, args...)
		if err != nil {
			return done, hits, err
		}
		type row struct {
			id         int64
			fields, md string
		}
		var batch []row
		for rows.Next() {
			var rw row
			if err := rows.Scan(&rw.id, &rw.fields, &rw.md); err != nil {
				rows.Close()
				return done, hits, err
			}
			batch = append(batch, rw)
		}
		rows.Close()
		if len(batch) == 0 {
			return done, hits, nil
		}
		for _, rw := range batch {
			after = rw.id
			done++
			values := reportfield.Decode(rw.fields)
			if values == nil {
				values = map[string]reportfield.Stored{}
			}
			if v, ok := values[f.Key]; ok && v.Src == reportfield.SrcIngest {
				hits++
				continue
			}
			hit := reportfield.Extract(f, rw.md)
			if hit.OK {
				hits++
				values[f.Key] = reportfield.Stored{V: hit.Value, Src: reportfield.SrcRule, At: hit.At, Q: hit.Line}
			} else {
				delete(values, f.Key)
			}
			next := reportfield.Encode(values)
			if next == rw.fields {
				continue
			}
			// Written only if neither the fields nor the body changed since they were read: an
			// ingest meanwhile may have replaced the body and, under the new rule, produced the
			// very same fields string, and a value from the old body must not overwrite it.
			if _, err := s.exec(`UPDATE reports SET fields=? WHERE id=? AND COALESCE(fields,'')=? AND COALESCE(body_md,'')=?`, nullIfEmpty(next), rw.id, rw.fields, rw.md); err != nil {
				return done, hits, err
			}
		}
		progress(done, hits)
	}
}

// reportFieldValues is a report's own field values for the report page: every field that applies
// to its type and that this reader may see, stored or from the ledger, with where each came from,
// and the ledger's horizon when horizon_end is visible too.
func (s *Server) reportFieldValues(rep *Rep, a fieldAccess) (map[string]reportFieldOut, string) {
	id, rtype := rep.ID, rep.RType
	dict := s.st.ReportFields()
	reader := fieldReader{stored: map[int64]map[string]reportfield.Stored{id: reportfield.Decode(rep.Fields)}, ledger: map[int64]*ledgerFieldValues{}}
	if a.ledger && predictionRtypes[rtype] {
		reader.ledger = s.st.reportLedgerValues([]int64{id})
	}
	value := validValue(dict, reader.value)
	out := map[string]reportFieldOut{}
	horizon := ""
	for _, f := range dict.Fields {
		if a.hides(f) || !slices.Contains(f.RTypes, rtype) {
			continue
		}
		if f.Key == reportfield.HorizonEnd {
			horizon = reader.horizon(id)
		}
		v, ok := value(id, f.Key)
		if !ok {
			continue
		}
		entry := reportFieldOut{V: v, Src: f.Source, Label: f.Label, Type: f.Type}
		if sv, ok := reader.stored[id][f.Key]; ok {
			entry.Src, entry.At, entry.Q = sv.Src, sv.At, sv.Q
		}
		out[f.Key] = entry
	}
	return out, horizon
}

type reportFieldOut struct {
	V     string `json:"v"`
	Src   string `json:"src"` // system | ingest | rule
	At    string `json:"at,omitempty"`
	Q     string `json:"q,omitempty"`
	Label string `json:"label,omitempty"` // empty for a system field nobody renamed
	Type  string `json:"type"`
}
