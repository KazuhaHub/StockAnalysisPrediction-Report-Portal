package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/queue"
)

// The phase 2 tool catalogue of ADR 0050: run analyses. Every tool calls the same service functions the
// browser's run dialog, "My tasks" tray and cancel button call (submitRun, cancelRun, runTargetsFor,
// runTaskJSONs), never an HTTP endpoint of the portal itself, so the priority, urgent-ticket, run-window,
// active-run, allow-list, quota and schedule rules cannot be missing from one path.
//
// A run tool is offered only to a credential that holds its runs scope (ADR 0054) and whose account holds
// PermRunBatch: a tool the caller cannot use is absent from tools/list. That is the gate the browser's "Run
// analysis" button uses (runAvailableFor). The
// batch console app (builtin:batch) is a different thing, the console's own entry, so its per-OU switch
// does not decide whether the run tools exist. The per-OU workflow allow-list still applies on every call.

// Result and input caps.
const (
	mcpRunMaxRows       = 50    // rows one start_run may carry
	mcpRunValueMaxBytes = 8000  // one input value
	mcpRunMaxInputKeys  = 40    // keys in one row
	mcpRunListDefault   = 20    // list_my_runs page
	mcpRunListMax       = 50    // list_my_runs page ceiling
	mcpRunErrorsMax     = 10    // errors returned by get_run
	mcpRunErrorRunes    = 300   // one error text
	mcpRunReportsMax    = 50    // reports returned by get_run
	mcpRunMaxRetries    = 3     // start_run max_retries ceiling
	mcpRunMaxConcurrent = 10    // start_run concurrency ceiling (the portal's admin cap still applies)
	mcpRunOffsetMax     = 10000 // list_my_runs offset ceiling
)

// mcpRunnableTargets is the workflows the caller may start a run of through MCP: the run dialog's list
// (the per-OU allow-list applied) narrowed to those that can serve the run or batch surface.
func (s *Server) mcpRunnableTargets(user string) []BatchTarget {
	var out []BatchTarget
	for _, t := range s.runTargetsFor(user) {
		if targetServesSurface(t, SurfaceRun) || targetServesSurface(t, SurfaceBatch) {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) mcpRunTools() []mcpTool {
	write := mcpWrite
	return []mcpTool{
		{name: "list_run_targets", scope: scopeRunsRead, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "list_run_targets", Title: "List the analyses you can run",
				Description: "List the workflows this account may run, each with the inputs start_run needs (key, type, whether " +
					"it is required, the choices of a select), plus the run quota and urgent-ticket balance. Call this before start_run.",
				InputSchema: mcpListTargetsSchema(), Annotations: mcpReadOnly()}, s.mcpListRunTargets(c))
		}},
		{name: "start_run", scope: scopeRunsWrite, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "start_run", Title: "Start an analysis run",
				Description: "Submit one run (one row) or a batch (several rows) of a workflow from list_run_targets. It spends the " +
					"account's run quota and, for priority urgent, an urgent ticket, exactly as the portal's run dialog does. It returns " +
					"at once with the run id and its queue position; a run takes minutes. Do not wait: call get_run with the id again " +
					"after about poll_after_seconds, until done is true, then read the reports it lists with get_report. The portal also " +
					"notifies the account when the run finishes. Starting a run is not idempotent: if you did not get the answer to a " +
					"start_run (a timeout, a dropped connection), call list_my_runs before calling it again, or the run is submitted " +
					"twice and spends the quota twice.",
				InputSchema: mcpStartRunSchema(), Annotations: write(false)}, s.mcpStartRun(c))
		}},
		{name: "get_run", scope: scopeRunsRead, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "get_run", Title: "Check on a run",
				Description: "A run's state: queued (with how many runs are ahead), scheduled, running or finished, per-row counts, " +
					"errors, and, once done is true, the ids and titles of the reports it produced (only reports this account may " +
					"read; read them with get_report). While done is false, call again after about poll_after_seconds. A finished run " +
					"can list no reports even when it succeeded: the link from a run to its reports is best-effort, so fall back to " +
					"search_reports by symbol and date.",
				InputSchema: mcpRunIDSchema(), Annotations: mcpReadOnly()}, s.mcpGetRun(c))
		}},
		{name: "list_my_runs", scope: scopeRunsRead, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "list_my_runs", Title: "List my runs",
				Description: "This account's own runs, newest first, in pages (limit, offset). Only the account's own runs are listed.",
				InputSchema: mcpListRunsSchema(), Annotations: mcpReadOnly()}, s.mcpListMyRuns(c))
		}},
		{name: "cancel_run", scope: scopeRunsWrite, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "cancel_run", Title: "Cancel a run",
				Description: "Cancel one of this account's own runs that is still queued, scheduled or running. A run that has " +
					"already finished is left as it is. Cancelling does not refund run quota or an urgent ticket.",
				InputSchema: mcpRunIDSchema(), Annotations: write(true)}, s.mcpCancelRun(c))
		}},
	}
}

// ---------- input schemas ----------

type mcpListTargetsIn struct {
	Surface string `json:"surface,omitempty" jsonschema:"run (default): workflows for start_run; recurring: workflows create_schedule and update_schedule accept"`
}

type mcpStartRunIn struct {
	TargetID    int64               `json:"target_id" jsonschema:"the workflow id from list_run_targets"`
	Rows        []map[string]string `json:"rows" jsonschema:"one object per run, keyed by the workflow's input keys; one row is a single run, several rows a batch; at most 50 rows, each value at most 8000 bytes of UTF-8"`
	Priority    string              `json:"priority,omitempty" jsonschema:"normal (default), urgent (spends an urgent ticket) or idle (runs when the queue is idle)"`
	RunAt       string              `json:"run_at,omitempty" jsonschema:"start no earlier than this time, RFC 3339 for example 2026-12-07T09:00:00Z; leave out to run as soon as possible"`
	MaxRetries  int                 `json:"max_retries,omitempty" jsonschema:"how many times a failed row is retried, 0 to 3 (default 0)"`
	Concurrency int                 `json:"concurrency,omitempty" jsonschema:"how many rows of a batch run at once (default 1)"`
}

type mcpRunIDIn struct {
	ID int64 `json:"id" jsonschema:"the run id returned by start_run or list_my_runs"`
}

type mcpListRunsIn struct {
	Limit  int `json:"limit,omitempty" jsonschema:"page size, 1 to 50 (default 20)"`
	Offset int `json:"offset,omitempty" jsonschema:"how many runs to skip, for the next page"`
}

var mcpListTargetsSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpListTargetsIn](func(p map[string]*jsonschema.Schema) {
		p["surface"].Enum = []any{"run", "recurring"}
	})
})

var mcpStartRunSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpStartRunIn](func(p map[string]*jsonschema.Schema) {
		p["target_id"].Minimum = fptr(1)
		p["rows"].MinItems, p["rows"].MaxItems = iptr(1), iptr(mcpRunMaxRows)
		if it := p["rows"].Items; it != nil {
			it.MaxProperties = iptr(mcpRunMaxInputKeys)
			// No MaxLength: the schema counts characters, the server bytes (see the rows description).
			it.AdditionalProperties = &jsonschema.Schema{Type: "string"}
		}
		p["priority"].Enum = []any{"normal", "urgent", "idle"}
		p["run_at"].MaxLength = iptr(40)
		p["max_retries"].Minimum, p["max_retries"].Maximum = fptr(0), fptr(mcpRunMaxRetries)
		p["concurrency"].Minimum, p["concurrency"].Maximum = fptr(1), fptr(mcpRunMaxConcurrent)
	})
})

var mcpRunIDSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpRunIDIn](func(p map[string]*jsonschema.Schema) { p["id"].Minimum = fptr(1) })
})

var mcpListRunsSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpListRunsIn](func(p map[string]*jsonschema.Schema) {
		p["limit"].Minimum, p["limit"].Maximum = fptr(1), fptr(mcpRunListMax)
		p["offset"].Minimum, p["offset"].Maximum = fptr(0), fptr(mcpRunOffsetMax)
	})
})

// ---------- list_run_targets ----------

type mcpRunTarget struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Mode     string   `json:"mode,omitempty"`
	Surfaces []string `json:"surfaces"`
	Inputs   any      `json:"inputs"`
}

type mcpRunQuota struct {
	Limited   bool   `json:"limited"`
	Limit     int    `json:"limit"`
	Used      int    `json:"used"`
	Remaining int    `json:"remaining"`
	Period    string `json:"period,omitempty"`
	ResetsAt  string `json:"resets_at,omitempty"`
}

type mcpUrgentTickets struct {
	Enabled   bool `json:"enabled"`
	Unlimited bool `json:"unlimited"`
	Remaining int  `json:"remaining"`
}

type mcpListTargetsOut struct {
	Targets       []mcpRunTarget   `json:"targets"`
	MaxRowsPerRun int              `json:"max_rows_per_call"`
	RunQuota      mcpRunQuota      `json:"run_quota"`
	Urgent        mcpUrgentTickets `json:"urgent_tickets"`
}

func (s *Server) mcpListRunTargets(c *mcpCaller) mcp.ToolHandlerFor[mcpListTargetsIn, mcpListTargetsOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpListTargetsIn) (*mcp.CallToolResult, mcpListTargetsOut, error) {
		out := mcpListTargetsOut{Targets: []mcpRunTarget{}, MaxRowsPerRun: mcpRunMaxRows}
		targets, surfaces := s.mcpRunnableTargets(c.user), mcpRunSurfaces
		if in.Surface == SurfaceRecurring {
			// The scheduled-task surface: what create_schedule and update_schedule accept.
			targets = nil
			for _, t := range s.runTargetsFor(c.user) {
				if targetServesSurface(t, SurfaceRecurring) {
					targets = append(targets, t)
				}
			}
			surfaces = func(BatchTarget) []string { return []string{SurfaceRecurring} }
		}
		for _, t := range targets {
			m := s.targetJSON(t) // the run dialog's own rendering: never carries the target's config or key
			mode, _ := m["mode"].(string)
			out.Targets = append(out.Targets, mcpRunTarget{ID: t.ID, Name: t.Name, Mode: mode,
				Surfaces: surfaces(t), Inputs: m["inputs"]})
		}
		// The two balances the dialog shows beside its submit button.
		if limit, used, _ := s.runQuotaCheck(c.user, 0); limit > 0 {
			period := s.st.EffectiveGroupSettings(c.user).QuotaPeriod
			out.RunQuota = mcpRunQuota{Limited: true, Limit: limit, Used: used, Remaining: max(limit-used, 0), Period: period,
				ResetsAt: s.quotaResetsAt(period, time.Now())}
		}
		out.Urgent.Enabled = s.urgentEnabled()
		if s.st.UserUrgentUnlimited(c.user) {
			out.Urgent.Unlimited = true
		} else {
			out.Urgent.Remaining = s.st.TicketStatus(c.user, s.st.UserTicketAllocation(c.user), s.ticketPeriodDays(), time.Now())
		}
		return nil, out, nil
	}
}

// mcpRunSurfaces is the run surfaces a workflow can serve for this caller (run: one row, batch: several).
func mcpRunSurfaces(t BatchTarget) []string {
	out := []string{}
	for _, sf := range []string{SurfaceRun, SurfaceBatch} {
		if targetServesSurface(t, sf) {
			out = append(out, sf)
		}
	}
	return out
}

// ---------- run state, shared by start_run and get_run ----------

type mcpRunCounts struct {
	Queued    int `json:"queued"`
	Running   int `json:"running"`
	Succeeded int `json:"succeeded"`
	Partial   int `json:"partial"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
}

type mcpRunError struct {
	Row   int    `json:"row"`
	Error string `json:"error"`
}

type mcpRunState struct {
	ID               int64          `json:"id"`
	Workflow         string         `json:"workflow"`
	Status           string         `json:"status"`
	Done             bool           `json:"done"`
	Rows             int            `json:"rows"`
	Counts           mcpRunCounts   `json:"counts"`
	Ahead            *int           `json:"ahead,omitempty"`
	Scheduled        bool           `json:"scheduled,omitempty"`
	RunAt            string         `json:"run_at,omitempty"`
	CreatedAt        string         `json:"created_at"`
	StartedAt        string         `json:"started_at,omitempty"`
	FinishedAt       string         `json:"finished_at,omitempty"`
	PollAfterSeconds int            `json:"poll_after_seconds,omitempty"`
	Errors           []mcpRunError  `json:"errors,omitempty"`
	Reports          []mcpReportRef `json:"reports,omitempty"`
	Note             string         `json:"note,omitempty"`
}

func mcpJobDone(status string) bool {
	switch status {
	case "finished", "cancelled", "expired":
		return true
	}
	return false
}

// mcpLocalTime renders a batch_jobs timestamp (zoneless wall clock in the server's zone) as a UTC instant.
func mcpLocalTime(ts string) string {
	ms := msFromLocal(ts)
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

// mcpPollAfter is when to ask again: a hint to stop a model from polling in a loop, not a prediction. It
// grows with the number of runs ahead and is longest for a scheduled run, which cannot start before run_at.
func mcpPollAfter(j BatchJob, scheduled bool, ahead *int, now time.Time) int {
	switch {
	case mcpJobDone(j.Status):
		return 0
	case j.Status == "cancelling":
		return 10
	case scheduled:
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", j.RunAt, time.Local); err == nil && t.After(now) {
			return int(min(max(t.Sub(now)/time.Second, 60), 900))
		}
		return 300
	case j.Status == "queued":
		n := 0
		if ahead != nil {
			n = *ahead
		}
		return min(60+30*n, 300)
	}
	return 60
}

// mcpRunStateOf builds a run's state from the same reads the queue console and the tray use. withReports
// adds the produced reports once the run is done.
func (s *Server) mcpRunStateOf(c *mcpCaller, j BatchJob, withReports bool) mcpRunState {
	now := time.Now()
	st := mcpRunState{ID: j.ID, Status: j.Status, Done: mcpJobDone(j.Status), Rows: j.Total, RunAt: mcpLocalTime(j.RunAt),
		CreatedAt: mcpLocalTime(j.CreatedAt), StartedAt: mcpLocalTime(j.StartedAt), FinishedAt: mcpLocalTime(j.FinishedAt)}
	if tg, ok := s.st.GetTarget(j.TargetID); ok {
		st.Workflow = tg.Name
	}
	queuedRows, runningRows := 0, 0
	if st.Done {
		st.Counts = mcpRunCounts{Succeeded: j.Succeeded, Partial: j.Partial, Failed: j.Failed,
			Cancelled: max(j.Total-j.Succeeded-j.Partial-j.Failed, 0)}
	} else {
		var succeeded, partial, failed, cancelled int
		queuedRows, runningRows, succeeded, partial, failed, cancelled = s.st.LiveJobCounts(j.ID)
		st.Counts = mcpRunCounts{Queued: queuedRows, Running: runningRows, Succeeded: succeeded, Partial: partial, Failed: failed, Cancelled: cancelled}
	}
	if j.Status == "queued" {
		// The queue console's rule: a window-blocked or not-yet-due job is scheduled, not waiting.
		if s.jobWindowBlocked(j, now, queuedRows, runningRows) || !runAtDue(j.RunAt, now) {
			st.Scheduled = true
		} else {
			waiting := s.queuedItems()
			n := queueAhead(j.ID, waiting)
			st.Ahead = &n
		}
	}
	st.PollAfterSeconds = mcpPollAfter(j, st.Scheduled, st.Ahead, now)
	items := s.st.BatchJobItems(j.ID)
	for _, it := range items {
		if it.Error != "" && len(st.Errors) < mcpRunErrorsMax {
			st.Errors = append(st.Errors, mcpRunError{Row: it.RowIndex, Error: clampRunes(strings.Join(strings.Fields(it.Error), " "), mcpRunErrorRunes)})
		}
	}
	if withReports && st.Done {
		st.Reports = s.mcpRunReports(c, items)
		if len(st.Reports) == 0 && st.Counts.Succeeded+st.Counts.Partial > 0 {
			st.Note = "the run is finished, but no readable report could be linked to it (the link is best-effort, and a " +
				"chat-mode row has no run id to link by); use search_reports with the stock symbol and date to find its reports"
		}
	} else if withReports && len(st.Reports) == 0 {
		st.Note = "the run has not finished; its reports are listed once done is true"
	}
	return st
}

// mcpRunReports is the reports a finished run produced that the caller may read: those carrying one of the
// items' Dify run ids as their run label (best-effort: the workflow decides what label it publishes under,
// and a chat-mode item has no run id), through the caller's own read scope, so a report the account cannot
// open is simply absent. One statement per chunk of run ids, stopping at the cap.
func (s *Server) mcpRunReports(c *mcpCaller, items []BatchItem) []mcpReportRef {
	const chunk = 200
	scope := s.viewerScope(c.user)
	seen := map[string]bool{}
	var ids []string
	for _, it := range items {
		if it.RunID != "" && !seen[it.RunID] {
			seen[it.RunID] = true
			ids = append(ids, it.RunID)
		}
	}
	var refs []mcpReportRef
	for len(ids) > 0 && len(refs) < mcpRunReportsMax {
		n := min(chunk, len(ids))
		reps, _, err := s.st.QueryReports(ReportQuery{RunIDs: ids[:n], Limit: mcpRunReportsMax - len(refs), ExcludeInternal: true}, scope)
		ids = ids[n:]
		if err != nil {
			continue
		}
		for _, r := range reps {
			refs = append(refs, s.mcpRef(r))
		}
	}
	slices.SortFunc(refs, func(a, b mcpReportRef) int { return int(b.ID - a.ID) })
	return refs
}

// queueAhead is queue.Ahead for one job id against the waiting set.
func queueAhead(id int64, waiting []queue.Item) int {
	return queue.Ahead(itemByID(waiting, id), waiting)
}

// ---------- start_run ----------

type mcpStartRunOut struct {
	Run        *mcpRunState  `json:"run,omitempty"`
	Priority   string        `json:"priority,omitempty"`
	Downgraded bool          `json:"downgraded,omitempty"`
	Reused     bool          `json:"reused,omitempty"`
	Report     *mcpReportRef `json:"report,omitempty"`
	Note       string        `json:"note,omitempty"`
}

// mcpValidateRows checks the rows against the workflow's declared inputs, the checks the run dialog makes
// in the page before it posts (a model has no form to be stopped by): known keys only, required inputs
// filled, a select's value one of its choices, and no file inputs (a file cannot be sent through a tool).
func mcpValidateRows(t BatchTarget, rows []map[string]string) error {
	if t.PluginSlug != difyPluginSlug {
		return nil
	}
	ins := difyTargetInputs(t.Config)
	if len(ins) == 0 {
		return nil
	}
	byKey := map[string]int{}
	for i, in := range ins {
		byKey[in.Variable] = i
	}
	for n, row := range rows {
		for k, v := range row {
			i, ok := byKey[k]
			if !ok {
				if isReservedInput(k) {
					continue // dropped by the submit, as in the browser
				}
				return fmt.Errorf("row %d: %q is not an input of this workflow; call list_run_targets for its inputs", n+1, k)
			}
			switch in := ins[i]; {
			case in.Type == "file" || in.Type == "file-list":
				return fmt.Errorf("row %d: input %q takes a file, which cannot be sent through MCP; run this workflow in the portal", n+1, k)
			case in.Type == "select" && v != "" && len(in.Options) > 0 && !slices.Contains(in.Options, v):
				return fmt.Errorf("row %d: input %q must be one of %s", n+1, k, strings.Join(in.Options, ", "))
			}
		}
		for _, in := range ins {
			if in.Required && strings.TrimSpace(row[in.Variable]) == "" {
				if in.Type == "file" || in.Type == "file-list" {
					return fmt.Errorf("this workflow needs a file (%q), which cannot be sent through MCP; run it in the portal", in.Variable)
				}
				return fmt.Errorf("row %d: input %q is required", n+1, in.Variable)
			}
		}
	}
	return nil
}

func (s *Server) mcpStartRun(c *mcpCaller) mcp.ToolHandlerFor[mcpStartRunIn, mcpStartRunOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpStartRunIn) (*mcp.CallToolResult, mcpStartRunOut, error) {
		if len(in.Rows) == 0 || len(in.Rows) > mcpRunMaxRows {
			return nil, mcpStartRunOut{}, fmt.Errorf("give between 1 and %d rows", mcpRunMaxRows)
		}
		if err := mcpCheckRowCaps(in.Rows); err != nil {
			return nil, mcpStartRunOut{}, err
		}
		// The workflow must be one the run dialog would list for this account, on the surface the call uses
		// (one row is the single-run dialog, several rows the batch console).
		surface := SurfaceRun
		if len(in.Rows) > 1 {
			surface = SurfaceBatch
		}
		var target *BatchTarget
		for _, t := range s.runTargetsFor(c.user) {
			if t.ID == in.TargetID {
				t := t
				target = &t
				break
			}
		}
		if target == nil || !targetServesSurface(*target, surface) {
			return nil, mcpStartRunOut{}, errors.New("that workflow is not available to this account for " + surface +
				"s; call list_run_targets for the ones that are")
		}
		if err := mcpValidateRows(*target, in.Rows); err != nil {
			return nil, mcpStartRunOut{}, err
		}
		priority := in.Priority
		if priority == "normal" {
			priority = ""
		}
		out, serr := s.submitRun(c.user, runSubmitIn{TargetID: in.TargetID, Concurrency: in.Concurrency, MaxRetries: in.MaxRetries,
			Priority: priority, RunAt: in.RunAt, Rows: in.Rows, Surface: surface},
			s.mcpOrigin(c))
		if serr != nil {
			return nil, mcpStartRunOut{}, mcpSubmitError(serr, len(in.Rows))
		}
		if out.Reused {
			res := mcpStartRunOut{Reused: true, Note: "this exact analysis was already produced today, so nothing was queued and no run quota was spent; read the report with get_report"}
			if rep, err := s.st.GetNew(out.ReportID, s.viewerScope(c.user)); err == nil && rep != nil && !isInternalReport(*rep) {
				ref := s.mcpRef(*rep)
				res.Report = &ref
			} else {
				res.Note += fmt.Sprintf(" (report %d could not be read back with this account's access; try get_report with that id)", out.ReportID)
			}
			return nil, res, nil
		}
		job, ok := s.st.GetBatchJob(out.JobID)
		if !ok {
			return nil, mcpStartRunOut{}, &svcError{Status: http.StatusInternalServerError, Code: "read_back_failed", Msg: "the run was queued but could not be read back; call list_my_runs"}
		}
		st := s.mcpRunStateOf(c, job, false)
		res := mcpStartRunOut{Run: &st, Priority: out.Priority, Downgraded: out.Downgraded}
		if out.Downgraded {
			res.Note = "urgent priority was not available (no ticket left, the urgent lane is off, or this account's unit does not allow urgent runs), so the run was queued at its normal priority"
		}
		return nil, res, nil
	}
}

// mcpCheckRowCaps is the size limits on the rows a call carries: keys per row and bytes per value.
func mcpCheckRowCaps(rows []map[string]string) error {
	for _, row := range rows {
		if len(row) > mcpRunMaxInputKeys {
			return errors.New("a row has too many inputs")
		}
		for _, v := range row {
			if len(v) > mcpRunValueMaxBytes {
				return fmt.Errorf("an input value is longer than %d bytes", mcpRunValueMaxBytes)
			}
		}
	}
	return nil
}

// mcpSubmitError words a refused submission for a model: the portal's own sentence, and for a quota refusal
// the numbers the run dialog shows.
func mcpSubmitError(e *runSubmitErr, rows int) error {
	// The status and code are the portal's own for this refusal; the MCP surface shows only the words, and
	// the machine API answers with all three.
	switch e.Code {
	case "quota_exceeded":
		limit, _ := e.Extra["limit"].(int)
		used, _ := e.Extra["used"].(int)
		msg := fmt.Sprintf("the run quota does not cover this call: %d row(s) requested, %d of %d used, %d left for the %v period",
			rows, used, limit, max(limit-used, 0), e.Extra["period"])
		if at, _ := e.Extra["resets_at"].(string); at != "" {
			msg += "; it resets at " + at
		} else {
			msg += "; this quota does not reset"
		}
		return &svcError{Status: e.Status, Code: e.Code, Msg: msg}
	case "ou_policy_unavailable":
		return &svcError{Status: e.Status, Code: e.Code, Msg: "the organizational policy could not be read, so the run was not started; try again shortly"}
	}
	if e.Status >= 500 {
		return &svcError{Status: e.Status, Code: e.Code, Msg: "the run could not be started, try again"}
	}
	return &svcError{Status: e.Status, Code: e.Code, Msg: e.Msg}
}

// ---------- get_run ----------

func (s *Server) mcpGetRun(c *mcpCaller) mcp.ToolHandlerFor[mcpRunIDIn, mcpRunState] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpRunIDIn) (*mcp.CallToolResult, mcpRunState, error) {
		job, ok := s.st.GetBatchJob(in.ID)
		// Someone else's run, a missing one and a bad id are the same answer.
		if !ok || job.CreatedBy != c.user {
			return nil, mcpRunState{}, errMCPNotFound
		}
		return nil, s.mcpRunStateOf(c, job, true), nil
	}
}

// ---------- list_my_runs ----------

// mcpDoneCounts is the settled per-row outcomes a listing can give; the live queued and running counts
// are get_run's.
type mcpDoneCounts struct {
	Succeeded int `json:"succeeded"`
	Partial   int `json:"partial"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
}

type mcpRunSummary struct {
	ID         int64         `json:"id"`
	Workflow   string        `json:"workflow"`
	Detail     string        `json:"detail,omitempty"`
	Status     string        `json:"status"`
	Done       bool          `json:"done"`
	Rows       int64         `json:"rows"`
	Counts     mcpDoneCounts `json:"counts"`
	Ahead      *int          `json:"ahead,omitempty"`
	Scheduled  bool          `json:"scheduled,omitempty"`
	CreatedAt  string        `json:"created_at"`
	FinishedAt string        `json:"finished_at,omitempty"`
}

type mcpListRunsOut struct {
	Items   []mcpRunSummary `json:"items"`
	Total   int             `json:"total"`
	Offset  int             `json:"offset"`
	HasMore bool            `json:"has_more"`
}

func mcpMillis(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func (s *Server) mcpListMyRuns(c *mcpCaller) mcp.ToolHandlerFor[mcpListRunsIn, mcpListRunsOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpListRunsIn) (*mcp.CallToolResult, mcpListRunsOut, error) {
		limit := in.Limit
		if limit <= 0 {
			limit = mcpRunListDefault
		}
		limit = min(limit, mcpRunListMax)
		offset := max(in.Offset, 0)
		jobs, total := s.st.ListOwnJobsPage(c.user, limit, offset)
		out := mcpListRunsOut{Items: []mcpRunSummary{}, Total: total, Offset: offset, HasMore: offset+len(jobs) < total}
		// The tray's own shaping: the same counts, queue position and scheduled flag.
		for _, t := range s.runTaskJSONs(c.user, jobs) {
			sum := mcpRunSummary{Workflow: t.Name, Detail: t.Detail, Status: t.Status, Done: mcpJobDone(t.Status), Rows: t.Total,
				Ahead: t.Ahead, Scheduled: t.Scheduled, CreatedAt: mcpMillis(t.CreatedAt), FinishedAt: mcpMillis(t.FinishedAt)}
			fmt.Sscan(t.ID, &sum.ID)
			if t.Counts != nil {
				sum.Counts = mcpDoneCounts{Succeeded: t.Counts.Succeeded, Partial: t.Counts.Partial, Failed: t.Counts.Failed, Cancelled: t.Counts.Cancelled}
			}
			out.Items = append(out.Items, sum)
		}
		return nil, out, nil
	}
}

// ---------- cancel_run ----------

type mcpCancelRunOut struct {
	ID        int64  `json:"id"`
	Cancelled bool   `json:"cancelled"`
	Status    string `json:"status"`
	Note      string `json:"note,omitempty"`
}

func (s *Server) mcpCancelRun(c *mcpCaller) mcp.ToolHandlerFor[mcpRunIDIn, mcpCancelRunOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpRunIDIn) (*mcp.CallToolResult, mcpCancelRunOut, error) {
		job, ok := s.st.GetBatchJob(in.ID)
		// Only the caller's own run: an administrator's browser may cancel anyone's, an assistant acts for
		// its person alone. Someone else's run answers like a missing one.
		if !ok || job.CreatedBy != c.user {
			return nil, mcpCancelRunOut{}, errMCPNotFound
		}
		if mcpJobDone(job.Status) {
			return nil, mcpCancelRunOut{ID: job.ID, Status: job.Status, Note: "this run had already ended, so there was nothing to cancel"}, nil
		}
		changed, err := s.cancelRun(c.user, job, s.mcpOrigin(c))
		if err != nil {
			return nil, mcpCancelRunOut{}, &svcError{Status: http.StatusInternalServerError, Code: "cancel_failed", Msg: "the run could not be cancelled, try again"}
		}
		// The status after the call is the truth: a run that finished in between, or was already being
		// cancelled, was not cancelled by this call.
		status := job.Status
		if j, ok := s.st.GetBatchJob(job.ID); ok {
			status = j.Status
		}
		out := mcpCancelRunOut{ID: job.ID, Cancelled: changed, Status: status}
		switch {
		case !changed && mcpJobDone(status):
			out.Note = "this run had already ended, so there was nothing to cancel"
		case !changed:
			out.Note = "this run was already being cancelled"
		}
		return nil, out, nil
	}
}
