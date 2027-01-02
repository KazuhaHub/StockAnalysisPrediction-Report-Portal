package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The phase 1 tool catalogue of ADR 0050: five read tools. Each calls the store and service functions the
// browser's and the machine API's handlers call, never an HTTP endpoint of the portal itself, and scopes
// by the ACCOUNT's read scope (viewerScope), resolved on every call: a report the account cannot read is
// "not found", exactly as in the browser, so a tool never confirms that one exists.

// mcpTool is one catalogue entry. scope is the registry scope (scopes.go) a caller must hold for the tool to
// be offered at all: a tool the caller cannot use is absent from tools/list and unknown to tools/call. What
// else a scope needs (the role's run_batch permission for the run and schedule resources, the Scheduled
// tasks app being open for the schedule resource, the unit's level) is the registry's and the principal's,
// not each tool's.
type mcpTool struct {
	name     string
	scope    string
	register func(*mcp.Server, *mcpCaller)
}

// Result size caps. One call cannot pull the library out in one answer.
const (
	mcpSearchDefaultLimit = 20
	mcpSearchMaxLimit     = 50
	mcpSymbolDefaultLimit = 10
	mcpSymbolMaxLimit     = 30
	mcpReportPageBytes    = 32 * 1024
	mcpTimelineMaxDates   = 90
	mcpTimelineMaxPerDate = 30
)

var errMCPNotFound = errors.New("not found")

func (s *Server) mcpTools() []mcpTool {
	return append(append(s.mcpReadTools(), s.mcpRunTools()...), s.mcpScheduleTools()...)
}

func (s *Server) mcpReadTools() []mcpTool {
	return []mcpTool{
		{name: "search_reports", scope: scopeReportsRead, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "search_reports", Title: "Search reports",
				Description: "Search the research library for reports matching a stock code, keyword, report type, category or " +
					"date range, newest first. Returns titles and ids only, never the text: call get_report with an id to read one. " +
					"At least one filter is required.",
				InputSchema: mcpSearchSchema(), Annotations: mcpReadOnly()}, s.mcpSearchReports(c))
		}},
		{name: "get_report", scope: scopeReportsRead, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "get_report", Title: "Read a report",
				Description: "Read one report's Markdown text by id (from search_reports or stock_timeline). Long reports come in " +
					"pages: when next_cursor is present, call again with that cursor to get the next page.",
				InputSchema: mcpGetReportSchema(), Annotations: mcpReadOnly()}, s.mcpGetReport(c))
		}},
		{name: "stock_timeline", scope: scopeReportsRead, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "stock_timeline", Title: "A stock's report timeline",
				Description: "List the dates on which one stock has reports, newest first, with the type, version and id of each report.",
				InputSchema: mcpTimelineSchema(), Annotations: mcpReadOnly()}, s.mcpStockTimeline(c))
		}},
		{name: "find_symbol", scope: scopeReportsRead, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "find_symbol", Title: "Find a stock",
				Description: "Find stocks that have reports, by part of the code or of the company name. Returns code, name, " +
					"report count and the latest report date.",
				InputSchema: mcpFindSymbolSchema(), Annotations: mcpReadOnly()}, s.mcpFindSymbol(c))
		}},
		{name: "now", scope: scopeReportsRead, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "now", Title: "The portal's clock",
				Description: "The portal's current time: the UTC instant and the civil date in the portal's business timezone. " +
					"Use it to resolve 'today' before searching by date.",
				InputSchema: mcpNowSchema(), Annotations: mcpReadOnly()}, s.mcpNow(c))
		}},
	}
}

// mcpWrite is the annotations of a tool that changes state: destructive when it removes or cancels
// something, never open-world (it talks only to this portal).
func mcpWrite(destructive bool) *mcp.ToolAnnotations {
	closed, d := false, destructive
	return &mcp.ToolAnnotations{DestructiveHint: &d, OpenWorldHint: &closed}
}

func mcpReadOnly() *mcp.ToolAnnotations {
	closed := false
	return &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closed}
}

// ---------- input schemas ----------

// mcpSchemaOf infers a strict object schema from T (the SDK's inference already refuses unknown
// properties) and lets the caller add the bounds a struct tag cannot express. The same pointer is
// returned for every request, which is what lets the SDK's schema cache hit.
func mcpSchemaOf[T any](tweak func(p map[string]*jsonschema.Schema)) *jsonschema.Schema {
	sc, err := jsonschema.For[T](nil)
	if err != nil {
		panic(fmt.Sprintf("mcp: input schema: %v", err))
	}
	sc.AdditionalProperties = &jsonschema.Schema{Not: &jsonschema.Schema{}}
	if tweak != nil {
		tweak(sc.Properties)
	}
	return sc
}

func fptr(v float64) *float64 { return &v }
func iptr(v int) *int         { return &v }

const mcpDatePattern = `^\d{4}-\d{2}-\d{2}$`

var mcpSearchSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpSearchIn](func(p map[string]*jsonschema.Schema) {
		p["symbol"].MaxLength = iptr(16)
		p["query"].MaxLength = iptr(100)
		p["type"].MaxLength = iptr(60)
		p["kind"].MaxLength = iptr(60)
		p["since"].Pattern, p["until"].Pattern = mcpDatePattern, mcpDatePattern
		p["limit"].Minimum, p["limit"].Maximum = fptr(1), fptr(mcpSearchMaxLimit)
		p["offset"].Minimum, p["offset"].Maximum = fptr(0), fptr(10000)
	})
})

var mcpGetReportSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpGetReportIn](func(p map[string]*jsonschema.Schema) {
		p["id"].Minimum = fptr(1)
		p["cursor"].MaxLength = iptr(200)
	})
})

var mcpTimelineSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpTimelineIn](func(p map[string]*jsonschema.Schema) {
		p["symbol"].MinLength, p["symbol"].MaxLength = iptr(1), iptr(16)
	})
})

var mcpFindSymbolSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpFindSymbolIn](func(p map[string]*jsonschema.Schema) {
		p["query"].MinLength, p["query"].MaxLength = iptr(1), iptr(40)
		p["limit"].Minimum, p["limit"].Maximum = fptr(1), fptr(mcpSymbolMaxLimit)
	})
})

var mcpNowSchema = sync.OnceValue(func() *jsonschema.Schema { return mcpSchemaOf[mcpNowIn](nil) })

// ---------- shared ----------

type mcpReportRef struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Date    string `json:"date"`
	Symbol  string `json:"symbol"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Kind    string `json:"kind"`
	Version string `json:"version"`
}

func (s *Server) mcpName(r Rep) string {
	if r.Name != "" || s.names == nil {
		return r.Name
	}
	return s.names.Get(r.Symbol)
}

func (s *Server) mcpRef(r Rep) mcpReportRef {
	return mcpReportRef{ID: r.ID, Title: r.Title, Date: r.Date, Symbol: r.Symbol, Name: s.mcpName(r),
		Type: r.RType, Kind: r.Kind, Version: r.Version}
}

// ---------- search_reports ----------

type mcpSearchIn struct {
	Symbol string `json:"symbol,omitempty" jsonschema:"stock code, for example 600519"`
	Query  string `json:"query,omitempty" jsonschema:"keyword matched against title, stock code, company name and report text"`
	Type   string `json:"type,omitempty" jsonschema:"report type, as named on the report's tab"`
	Kind   string `json:"kind,omitempty" jsonschema:"report category"`
	Since  string `json:"since,omitempty" jsonschema:"earliest report date, YYYY-MM-DD"`
	Until  string `json:"until,omitempty" jsonschema:"latest report date, YYYY-MM-DD"`
	Limit  int    `json:"limit,omitempty" jsonschema:"page size, 1 to 50 (default 20)"`
	Offset int    `json:"offset,omitempty" jsonschema:"how many matches to skip, for the next page"`
}

type mcpSearchOut struct {
	Items   []mcpReportRef `json:"items"`
	Total   int            `json:"total"`
	Offset  int            `json:"offset"`
	HasMore bool           `json:"has_more"`
}

func (s *Server) mcpSearchReports(c *mcpCaller) mcp.ToolHandlerFor[mcpSearchIn, mcpSearchOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpSearchIn) (*mcp.CallToolResult, mcpSearchOut, error) {
		in.Symbol, in.Query, in.Type, in.Kind = strings.TrimSpace(in.Symbol), strings.TrimSpace(in.Query),
			strings.TrimSpace(in.Type), strings.TrimSpace(in.Kind)
		if in.Symbol == "" && in.Query == "" && in.Type == "" && in.Kind == "" && in.Since == "" && in.Until == "" {
			return nil, mcpSearchOut{}, errors.New("give at least one filter: symbol, query, type, kind, since or until")
		}
		for _, d := range []string{in.Since, in.Until} {
			if d != "" && !validReportDate(d) {
				return nil, mcpSearchOut{}, errors.New("dates are written YYYY-MM-DD")
			}
		}
		limit := in.Limit
		if limit <= 0 {
			limit = mcpSearchDefaultLimit
		}
		limit = min(limit, mcpSearchMaxLimit)
		offset := max(in.Offset, 0)
		reps, total, err := s.st.QueryReports(ReportQuery{Symbol: in.Symbol, Q: in.Query, Kind: in.Kind, RType: in.Type,
			Since: in.Since, Until: in.Until, Limit: limit, Offset: offset, ExcludeInternal: true}, s.viewerScope(c.user))
		if err != nil {
			return nil, mcpSearchOut{}, errors.New("the search could not be run, try again")
		}
		out := mcpSearchOut{Items: []mcpReportRef{}, Total: total, Offset: offset}
		for _, r := range reps {
			out.Items = append(out.Items, s.mcpRef(r))
		}
		out.HasMore = offset+len(reps) < total
		return nil, out, nil
	}
}

// ---------- get_report ----------

type mcpGetReportIn struct {
	ID     int64  `json:"id" jsonschema:"the report id"`
	Cursor string `json:"cursor,omitempty" jsonschema:"the next_cursor of the previous page; leave out for the first page"`
}

type mcpGetReportOut struct {
	mcpReportRef
	Body       string `json:"body_md"`
	TotalBytes int    `json:"total_bytes"`
	NextCursor string `json:"next_cursor,omitempty"`
	Notice     string `json:"notice,omitempty" jsonschema:"set when the account is close to its daily reading limit"`
}

// mcpEncodeCursor / mcpDecodeCursor carry the byte offset of the next page and a fingerprint of the body
// it belongs to, so a report that was edited between two pages is refused rather than served as a splice
// of two texts.
func mcpEncodeCursor(offset int, body string) string {
	sum := sha256.Sum256([]byte(body))
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset) + "." + hex.EncodeToString(sum[:6])))
}

func mcpDecodeCursor(cursor, body string) (int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, errors.New("the cursor is not valid")
	}
	off, fp, ok := strings.Cut(string(raw), ".")
	n, convErr := strconv.Atoi(off)
	if !ok || convErr != nil || n < 0 || n > len(body) {
		return 0, errors.New("the cursor is not valid")
	}
	sum := sha256.Sum256([]byte(body))
	if fp != hex.EncodeToString(sum[:6]) {
		return 0, errors.New("the report changed since its first page; call get_report again without a cursor")
	}
	if n < len(body) && !utf8.RuneStart(body[n]) {
		return 0, errors.New("the cursor is not valid")
	}
	return n, nil
}

// mcpPageEnd is where a page that starts at offset ends: at most mcpReportPageBytes later, backed off to a
// character boundary so a multi-byte character is never split between two pages.
func mcpPageEnd(body string, offset int) int {
	end := offset + mcpReportPageBytes
	if end >= len(body) {
		return len(body)
	}
	for end > offset && !utf8.RuneStart(body[end]) {
		end--
	}
	return end
}

func (s *Server) mcpGetReport(c *mcpCaller) mcp.ToolHandlerFor[mcpGetReportIn, mcpGetReportOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpGetReportIn) (*mcp.CallToolResult, mcpGetReportOut, error) {
		if in.ID <= 0 {
			return nil, mcpGetReportOut{}, errMCPNotFound
		}
		rep, err := s.st.GetNew(in.ID, s.viewerScope(c.user))
		if err != nil {
			return nil, mcpGetReportOut{}, errors.New("the report could not be read, try again")
		}
		// An unreadable report, a missing one and a pipeline-internal one are the same answer.
		if rep == nil || isInternalReport(*rep) {
			return nil, mcpGetReportOut{}, errMCPNotFound
		}
		offset := 0
		if in.Cursor != "" {
			if offset, err = mcpDecodeCursor(in.Cursor, rep.MD); err != nil {
				return nil, mcpGetReportOut{}, err
			}
		}
		// Every page asks: a later page of a report counted today is free because its row exists.
		v := s.readQuotaGate(c.req, c.user, readChannelMCP, rep.ID)
		if !v.Allowed {
			return nil, mcpGetReportOut{}, errors.New(v.message())
		}
		end := mcpPageEnd(rep.MD, offset)
		out := mcpGetReportOut{mcpReportRef: s.mcpRef(*rep), Body: rep.MD[offset:end], TotalBytes: len(rep.MD), Notice: v.notice()}
		if end < len(rep.MD) {
			out.NextCursor = mcpEncodeCursor(end, rep.MD)
		}
		// The read is recorded once per report, on its first page, like the browser records it when it
		// serves a body; the credential is named so "who read this, and through what" stays answerable.
		if offset == 0 {
			s.st.WriteReportReadAudit(AuditEntry{Actor: c.user, ActorOU: s.st.PrimaryGroupOf(c.user), Action: AuditReportRead,
				TargetType: "report", TargetID: strconv.FormatInt(rep.ID, 10),
				Detail: auditJSON(map[string]any{"symbol": rep.Symbol, "date": rep.Date, "title": rep.Title, "via": "mcp", "token_id": c.tokenID, "token_kind": c.credKindName()}),
				IP:     s.auditIP(c.req)})
		}
		return nil, out, nil
	}
}

// ---------- stock_timeline ----------

type mcpTimelineIn struct {
	Symbol string `json:"symbol" jsonschema:"stock code, for example 600519"`
}

type mcpTimelineDay struct {
	Date    string         `json:"date"`
	Reports []mcpReportRef `json:"reports"`
}

type mcpTimelineOut struct {
	Symbol    string           `json:"symbol"`
	Name      string           `json:"name"`
	Days      []mcpTimelineDay `json:"days"`
	Truncated bool             `json:"truncated"`
}

func (s *Server) mcpStockTimeline(c *mcpCaller) mcp.ToolHandlerFor[mcpTimelineIn, mcpTimelineOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpTimelineIn) (*mcp.CallToolResult, mcpTimelineOut, error) {
		symbol := strings.TrimSpace(in.Symbol)
		reps, err := s.st.NewBySymbol(symbol, s.viewerScope(c.user))
		if err != nil {
			return nil, mcpTimelineOut{}, errors.New("the timeline could not be read, try again")
		}
		reps = dropInternal(reps)
		if symbol == "" || len(reps) == 0 {
			return nil, mcpTimelineOut{}, errors.New("no reports for this stock")
		}
		out := mcpTimelineOut{Symbol: symbol, Name: s.mcpName(reps[0]), Days: []mcpTimelineDay{}}
		if out.Name == "" && s.names != nil {
			out.Name = s.names.Get(symbol)
		}
		for _, r := range reps { // newest date first
			n := len(out.Days)
			if n == 0 || out.Days[n-1].Date != r.Date {
				if n == mcpTimelineMaxDates {
					out.Truncated = true
					break
				}
				out.Days = append(out.Days, mcpTimelineDay{Date: r.Date, Reports: []mcpReportRef{}})
				n++
			}
			day := &out.Days[n-1]
			if len(day.Reports) == mcpTimelineMaxPerDate {
				out.Truncated = true
				continue
			}
			day.Reports = append(day.Reports, s.mcpRef(r))
		}
		return nil, out, nil
	}
}

// ---------- find_symbol ----------

type mcpFindSymbolIn struct {
	Query string `json:"query" jsonschema:"part of a stock code or of the company name"`
	Limit int    `json:"limit,omitempty" jsonschema:"how many matches, 1 to 30 (default 10)"`
}

type mcpSymbolRef struct {
	Symbol  string `json:"symbol"`
	Name    string `json:"name"`
	Reports int    `json:"reports"`
	Latest  string `json:"latest"`
}

type mcpFindSymbolOut struct {
	Items []mcpSymbolRef `json:"items"`
}

func (s *Server) mcpFindSymbol(c *mcpCaller) mcp.ToolHandlerFor[mcpFindSymbolIn, mcpFindSymbolOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpFindSymbolIn) (*mcp.CallToolResult, mcpFindSymbolOut, error) {
		q := strings.TrimSpace(in.Query)
		if q == "" {
			return nil, mcpFindSymbolOut{}, errors.New("query must not be empty")
		}
		limit := in.Limit
		if limit <= 0 {
			limit = mcpSymbolDefaultLimit
		}
		limit = min(limit, mcpSymbolMaxLimit)
		out := mcpFindSymbolOut{Items: []mcpSymbolRef{}}
		syms, err := s.st.ListSymbolsErr(q, limit, s.viewerScope(c.user))
		if err != nil {
			log.Printf("mcp: find_symbol: %v", err)
			return nil, mcpFindSymbolOut{}, errors.New("the symbol lookup could not be run, try again")
		}
		for _, si := range syms {
			name := si.Name
			if name == "" && s.names != nil {
				name = s.names.Get(si.Symbol)
			}
			out.Items = append(out.Items, mcpSymbolRef{Symbol: si.Symbol, Name: name, Reports: si.Count, Latest: si.Latest})
		}
		return nil, out, nil
	}
}

// ---------- now ----------

type mcpNowIn struct{}

type mcpNowOut struct {
	UTC      string `json:"utc"`
	Date     string `json:"date"`
	Datetime string `json:"datetime"`
	TZ       string `json:"tz"`
}

func (s *Server) mcpNow(_ *mcpCaller) mcp.ToolHandlerFor[mcpNowIn, mcpNowOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, _ mcpNowIn) (*mcp.CallToolResult, mcpNowOut, error) {
		loc := s.panelLocation()
		now := time.Now()
		return nil, mcpNowOut{UTC: now.UTC().Format(time.RFC3339), Date: now.In(loc).Format("2006-01-02"),
			Datetime: now.In(loc).Format("2006-01-02 15:04:05"), TZ: loc.String()}, nil
	}
}
