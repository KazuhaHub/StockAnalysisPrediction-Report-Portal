package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The scheduled-task tools of ADR 0050 (built after phase 2): a standing run on a daily, weekly or
// monthly cadence (ADR 0018). Every tool calls the same service functions the browser's recurring
// handlers call (recurringFor, createRecurring, updateRecurring, setRecurringEnabled, runRecurringNow,
// deleteRecurring), so validation, ownership and the audit row exist once.
//
// A schedule tool is offered when the run tools are (an account credential whose role holds run_batch)
// AND the Scheduled tasks app is open for the account's unit, the switch the browser's recurring routes
// consult (appKeyRecurring). Closing the app governs interactive access only, as in the browser: schedules
// that already exist keep firing.

const (
	mcpScheduleListMax  = 100 // schedules one list_schedules answer carries
	mcpScheduleFiresMax = 10  // recent fires get_schedule lists
	mcpScheduleNameMax  = 200 // bytes of a schedule's name
)

// mcpScheduleAvailable is whether the caller may use the schedule tools right now: the run gate, and the
// Scheduled tasks app open for the account's unit. A policy that cannot be read is closed.
func (s *Server) mcpScheduleAvailable(c *mcpCaller) bool {
	if !s.mcpRunAvailable(c) {
		return false
	}
	open, err := s.st.appOpenForKey(c.user, appKeyRecurring)
	return err == nil && open
}

func (s *Server) mcpOrigin(c *mcpCaller) runOrigin {
	return runOrigin{IP: s.auditIP(c.req), Via: "mcp", TokenID: c.tokenID}
}

func (s *Server) mcpScheduleTools() []mcpTool {
	return []mcpTool{
		{name: "list_schedules", minLevel: mcpLevelAccount, needsRun: true, needsSchedule: true, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "list_schedules", Title: "List my scheduled tasks",
				Description: "This account's scheduled tasks (standing runs fired on a daily, weekly or monthly cadence), newest first, " +
					"each with its workflow, cadence, whether it is enabled and when it fires next. Times of day (at_time, next_run, " +
					"last_fired) are in the portal's panel time zone, named in the timezone field, not UTC.",
				InputSchema: mcpNoInputSchema(), Annotations: mcpReadOnly()}, s.mcpListSchedules(c))
		}},
		{name: "get_schedule", minLevel: mcpLevelAccount, needsRun: true, needsSchedule: true, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "get_schedule", Title: "Read a scheduled task",
				Description: "One scheduled task with its full run template (rows) and its most recent fires. Each fire carries a run_id " +
					"you can pass to get_run, while the account owns that run. Times of day are in the portal's panel time zone " +
					"(the timezone field), not UTC; fired_at is UTC.",
				InputSchema: mcpScheduleIDSchema(), Annotations: mcpReadOnly()}, s.mcpGetSchedule(c))
		}},
		{name: "create_schedule", minLevel: mcpLevelAccount, needsRun: true, needsSchedule: true, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "create_schedule", Title: "Create a scheduled task",
				Description: "Create a standing run: the rows (as start_run takes them) of a workflow from list_run_targets (call it with surface recurring), fired on a " +
					"daily, weekly or monthly cadence. at_time is HH:MM in the portal's panel time zone (see the timezone field of " +
					"list_schedules), not UTC. weekly needs weekday (0 Sunday to 6 Saturday), monthly needs monthday (1 to 31, " +
					"clamped to the month's length). It is enabled unless enabled is false. Each fire queues a run that spends run " +
					"quota, so confirm the cadence with the person first. Creating is not idempotent: call list_schedules before " +
					"repeating a create whose answer you did not get.",
				InputSchema: mcpScheduleCreateSchema(), Annotations: mcpWrite(false)}, s.mcpCreateSchedule(c))
		}},
		{name: "update_schedule", minLevel: mcpLevelAccount, needsRun: true, needsSchedule: true, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "update_schedule", Title: "Change a scheduled task",
				Description: "Change the fields you give of one of this account's scheduled tasks; the others stay as they are. rows replaces " +
					"the whole template. at_time is HH:MM in the portal's panel time zone, not UTC. The enabled state is changed " +
					"with set_schedule_enabled, not here.",
				InputSchema: mcpScheduleUpdateSchema(), Annotations: mcpWrite(false)}, s.mcpUpdateSchedule(c))
		}},
		{name: "set_schedule_enabled", minLevel: mcpLevelAccount, needsRun: true, needsSchedule: true, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "set_schedule_enabled", Title: "Pause or resume a scheduled task",
				Description: "Enable or pause one scheduled task. A paused task never fires until it is enabled again; it is kept.",
				InputSchema: mcpScheduleEnabledSchema(), Annotations: mcpWrite(false)}, s.mcpSetScheduleEnabled(c))
		}},
		{name: "run_schedule_now", minLevel: mcpLevelAccount, needsRun: true, needsSchedule: true, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "run_schedule_now", Title: "Run a scheduled task now",
				Description: "Queue the task's run immediately, outside its cadence; the next scheduled fire is unaffected. It returns at " +
					"once with the run id: call get_run with it after about poll_after_seconds, until done is true. Every call " +
					"queues another run, so do not repeat it without checking list_my_runs.",
				InputSchema: mcpScheduleIDSchema(), Annotations: mcpWrite(false)}, s.mcpRunScheduleNow(c))
		}},
		{name: "delete_schedule", minLevel: mcpLevelAccount, needsRun: true, needsSchedule: true, register: func(srv *mcp.Server, c *mcpCaller) {
			mcp.AddTool(srv, &mcp.Tool{Name: "delete_schedule", Title: "Delete a scheduled task",
				Description: "Delete one scheduled task and its fire history. Runs it already queued are left alone. This cannot be undone; " +
					"to stop a task for a while use set_schedule_enabled.",
				InputSchema: mcpScheduleIDSchema(), Annotations: mcpWrite(true)}, s.mcpDeleteSchedule(c))
		}},
	}
}

// ---------- input schemas ----------

type mcpNoIn struct{}

type mcpScheduleIDIn struct {
	ID int64 `json:"id" jsonschema:"the schedule id from list_schedules or create_schedule"`
}

type mcpScheduleCreateIn struct {
	Name        string              `json:"name" jsonschema:"a short name for the task"`
	TargetID    int64               `json:"target_id" jsonschema:"the workflow id from list_run_targets with surface recurring"`
	Rows        []map[string]string `json:"rows" jsonschema:"the run template, one object per run keyed by the workflow's input keys; at most 50 rows, each value at most 8000 bytes of UTF-8"`
	Freq        string              `json:"freq" jsonschema:"daily, weekly or monthly"`
	AtTime      string              `json:"at_time" jsonschema:"time of day as HH:MM (24-hour) in the portal's panel time zone, not UTC"`
	Weekday     *int                `json:"weekday,omitempty" jsonschema:"for weekly: 0 Sunday to 6 Saturday"`
	Monthday    *int                `json:"monthday,omitempty" jsonschema:"for monthly: day of the month 1 to 31, clamped to the month's length"`
	Priority    string              `json:"priority,omitempty" jsonschema:"normal (default) or idle (runs when the queue is idle)"`
	MaxRetries  *int                `json:"max_retries,omitempty" jsonschema:"how many times a failed row is retried, 0 to 3 (default 0)"`
	Concurrency *int                `json:"concurrency,omitempty" jsonschema:"how many rows run at once (default 1)"`
	Enabled     *bool               `json:"enabled,omitempty" jsonschema:"false to create it paused (default true)"`
}

type mcpScheduleUpdateIn struct {
	ID          int64               `json:"id" jsonschema:"the schedule id from list_schedules"`
	Name        string              `json:"name,omitempty" jsonschema:"a new name"`
	TargetID    int64               `json:"target_id,omitempty" jsonschema:"a new workflow id from list_run_targets with surface recurring"`
	Rows        []map[string]string `json:"rows,omitempty" jsonschema:"a new run template, replacing the whole one; at most 50 rows, each value at most 8000 bytes of UTF-8"`
	Freq        string              `json:"freq,omitempty" jsonschema:"daily, weekly or monthly"`
	AtTime      string              `json:"at_time,omitempty" jsonschema:"time of day as HH:MM (24-hour) in the portal's panel time zone, not UTC"`
	Weekday     *int                `json:"weekday,omitempty" jsonschema:"for weekly: 0 Sunday to 6 Saturday"`
	Monthday    *int                `json:"monthday,omitempty" jsonschema:"for monthly: day of the month 1 to 31, clamped to the month's length"`
	Priority    string              `json:"priority,omitempty" jsonschema:"normal or idle"`
	MaxRetries  *int                `json:"max_retries,omitempty" jsonschema:"how many times a failed row is retried, 0 to 3"`
	Concurrency *int                `json:"concurrency,omitempty" jsonschema:"how many rows run at once"`
}

type mcpScheduleEnabledIn struct {
	ID      int64 `json:"id" jsonschema:"the schedule id from list_schedules"`
	Enabled bool  `json:"enabled" jsonschema:"true to enable, false to pause"`
}

// mcpNonNull makes a pointer field's schema a plain type: the generated one also allows null, which the
// tools do not accept (leave a field out instead).
func mcpNonNull(sc *jsonschema.Schema, typ string) {
	sc.Types = nil
	sc.Type = typ
}

func mcpScheduleCommon(p map[string]*jsonschema.Schema) {
	p["name"].MaxLength = iptr(mcpScheduleNameMax)
	p["rows"].MaxItems = iptr(mcpRunMaxRows)
	if it := p["rows"].Items; it != nil {
		it.MaxProperties = iptr(mcpRunMaxInputKeys)
		it.AdditionalProperties = &jsonschema.Schema{Type: "string"}
	}
	p["freq"].Enum = []any{"daily", "weekly", "monthly"}
	p["at_time"].Pattern = `^\d{2}:\d{2}$`
	mcpNonNull(p["weekday"], "integer")
	p["weekday"].Minimum, p["weekday"].Maximum = fptr(0), fptr(6)
	mcpNonNull(p["monthday"], "integer")
	p["monthday"].Minimum, p["monthday"].Maximum = fptr(1), fptr(31)
	p["priority"].Enum = []any{"normal", "idle"}
	mcpNonNull(p["max_retries"], "integer")
	p["max_retries"].Minimum, p["max_retries"].Maximum = fptr(0), fptr(mcpRunMaxRetries)
	mcpNonNull(p["concurrency"], "integer")
	p["concurrency"].Minimum, p["concurrency"].Maximum = fptr(1), fptr(mcpRunMaxConcurrent)
}

var mcpNoInputSchema = sync.OnceValue(func() *jsonschema.Schema { return mcpSchemaOf[mcpNoIn](nil) })

var mcpScheduleIDSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpScheduleIDIn](func(p map[string]*jsonschema.Schema) { p["id"].Minimum = fptr(1) })
})

var mcpScheduleCreateSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpScheduleCreateIn](func(p map[string]*jsonschema.Schema) {
		mcpScheduleCommon(p)
		p["target_id"].Minimum = fptr(1)
		p["rows"].MinItems = iptr(1)
		mcpNonNull(p["enabled"], "boolean")
	})
})

var mcpScheduleUpdateSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpScheduleUpdateIn](func(p map[string]*jsonschema.Schema) {
		mcpScheduleCommon(p)
		p["id"].Minimum = fptr(1)
		p["target_id"].Minimum = fptr(1)
		p["rows"].MinItems = iptr(1)
	})
})

var mcpScheduleEnabledSchema = sync.OnceValue(func() *jsonschema.Schema {
	return mcpSchemaOf[mcpScheduleEnabledIn](func(p map[string]*jsonschema.Schema) { p["id"].Minimum = fptr(1) })
})

// ---------- output ----------

type mcpScheduleFire struct {
	FiredAt string `json:"fired_at"`
	RunID   int64  `json:"run_id"`
	Status  string `json:"status,omitempty"`
}

// mcpScheduleSkip is a period the portal withheld a cadence fire for (the owner was over the run quota),
// read from the audit log.
type mcpScheduleSkip struct {
	At     string `json:"at"`
	Reason string `json:"reason"`
}

type mcpSchedule struct {
	ID          int64               `json:"id"`
	Name        string              `json:"name"`
	TargetID    int64               `json:"target_id"`
	Workflow    string              `json:"workflow"`
	Freq        string              `json:"freq"`
	AtTime      string              `json:"at_time"`
	Weekday     int                 `json:"weekday"`
	Monthday    int                 `json:"monthday"`
	Priority    string              `json:"priority"`
	MaxRetries  int                 `json:"max_retries"`
	Concurrency int                 `json:"concurrency"`
	Enabled     bool                `json:"enabled"`
	RowCount    int                 `json:"row_count"`
	Owner       string              `json:"owner"`
	CreatedAt   string              `json:"created_at"`
	LastFired   string              `json:"last_fired,omitempty"`
	NextRun     string              `json:"next_run,omitempty"`
	NextRunUTC  string              `json:"next_run_utc,omitempty"`
	Rows        []map[string]string `json:"rows,omitempty"`
	RecentFires []mcpScheduleFire   `json:"recent_fires,omitempty"`
	RecentSkips []mcpScheduleSkip   `json:"recent_skips,omitempty"`
}

type mcpScheduleResult struct {
	Timezone string      `json:"timezone"`
	Schedule mcpSchedule `json:"schedule"`
	Note     string      `json:"note,omitempty"`
	// Changed is set by set_schedule_enabled: false when the schedule already had the state asked for.
	Changed *bool `json:"changed,omitempty"`
}

type mcpScheduleListOut struct {
	Timezone  string        `json:"timezone"`
	Schedules []mcpSchedule `json:"schedules"`
	Total     int           `json:"total"`
	Truncated bool          `json:"truncated,omitempty"`
}

// mcpPanelTimezone names the panel time zone for a model: the IANA name when the portal has one set,
// otherwise the zone the server process actually uses (see zoneNameFrom), and the UTC offset only when
// the host has no name for it.
func (s *Server) mcpPanelTimezone() string {
	loc := s.panelLocation()
	if name := loc.String(); name != "" && name != "Local" {
		return name
	}
	tz, tzSet := os.LookupEnv("TZ")
	link, _ := os.Readlink("/etc/localtime")
	if name := zoneNameFrom(tz, tzSet, link); name != "" {
		return name
	}
	_, off := time.Now().In(loc).Zone()
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, off/3600, off%3600/60)
}

// zoneNameFrom is the IANA name of the zone Go uses as time.Local. When TZ is set it alone decides, as in
// Go: a valid zone name is that name; ":name" is the same; an absolute path (with or without the colon) is
// loaded from the file and named by the part of the path after "zoneinfo/" ("" when it has none); and an
// empty or unusable value is UTC. Only when TZ is unset is the /etc/localtime link consulted ("" when it
// names nothing usable).
func zoneNameFrom(tz string, tzSet bool, localtimeLink string) string {
	if tzSet {
		tz = strings.TrimPrefix(tz, ":")
		switch {
		case tz == "" || tz == "UTC":
			return "UTC"
		case strings.HasPrefix(tz, "/"):
			// Go loads the file; one that is missing or is not zone data leaves the zone UTC.
			data, err := os.ReadFile(tz)
			if err != nil {
				return "UTC"
			}
			if _, err := time.LoadLocationFromTZData(tz, data); err != nil {
				return "UTC"
			}
			return zoneinfoSuffix(tz) // "" for a zone file outside zoneinfo: it has no IANA name
		}
		if _, err := time.LoadLocation(tz); err == nil && tz != "Local" {
			return tz
		}
		return "UTC"
	}
	if name := zoneinfoSuffix(localtimeLink); name != "" {
		if _, err := time.LoadLocation(name); err == nil && name != "Local" {
			return name
		}
	}
	return ""
}

// zoneinfoSuffix is the part of a path after "zoneinfo/", or "".
func zoneinfoSuffix(path string) string {
	if i := strings.Index(path, "zoneinfo/"); i >= 0 {
		return path[i+len("zoneinfo/"):]
	}
	return ""
}

// mcpScheduleOf renders a task for the wire: the browser's own fields (recurringJSON), with the instants
// that are UTC elsewhere in the MCP tools as UTC and the cadence fields in the panel zone, which every
// result states.
func (s *Server) mcpScheduleOf(t RecurringTask, targetName string, detail bool) mcpSchedule {
	priority := t.Priority
	if priority == "" {
		priority = "normal"
	}
	rows := decodeRecurringRows(t.Rows)
	out := mcpSchedule{ID: t.ID, Name: t.Name, TargetID: t.TargetID, Workflow: targetName, Freq: t.Freq, AtTime: t.AtTime,
		Weekday: t.Weekday, Monthday: t.Monthday, Priority: priority, MaxRetries: t.MaxRetries, Concurrency: t.Concurrency,
		Enabled: t.Enabled, RowCount: len(rows), Owner: t.CreatedBy, CreatedAt: mcpLocalTime(t.CreatedAt), LastFired: t.LastFired}
	if t.Enabled {
		if nx, ok := nextCadence(t.Freq, t.AtTime, t.Weekday, t.Monthday, time.Now(), s.panelLocation()); ok {
			out.NextRun = nx.In(s.panelLocation()).Format("2006-01-02 15:04:05")
			out.NextRunUTC = nx.UTC().Format(time.RFC3339)
		}
	}
	if detail {
		out.Rows = rows
		for _, r := range s.st.ListRecurringRuns(t.ID, mcpScheduleFiresMax) {
			out.RecentFires = append(out.RecentFires, mcpScheduleFire{FiredAt: mcpLocalTime(r.FiredAt), RunID: r.JobID, Status: r.JobStatus})
		}
		// Periods withheld for the run quota leave no fire; the audit rows say when and why.
		skips, _ := s.st.ListAudit(AuditFilter{Action: AuditScheduleSkip, TargetType: "schedule", TargetID: itoa64(t.ID), Limit: mcpScheduleFiresMax})
		for _, a := range skips {
			var d struct {
				Reason string `json:"reason"`
			}
			json.Unmarshal([]byte(a.Detail), &d)
			out.RecentSkips = append(out.RecentSkips, mcpScheduleSkip{At: a.At, Reason: d.Reason})
		}
	}
	return out
}

func (s *Server) mcpScheduleResultOf(t RecurringTask, detail bool, note string) mcpScheduleResult {
	name := ""
	if tg, ok := s.st.GetTarget(t.TargetID); ok {
		name = tg.Name
	}
	return mcpScheduleResult{Timezone: s.mcpPanelTimezone(), Schedule: s.mcpScheduleOf(t, name, detail), Note: note}
}

// mcpScheduleError words a failed schedule operation for a model.
func mcpScheduleError(e *recurringErr, rows int) error {
	if e.Refusal != nil {
		return mcpSubmitError(e.Refusal, rows) // the wording start_run gives the same refusal
	}
	if e.Status == 404 {
		return errMCPNotFound
	}
	if e.Status >= 500 {
		return errors.New("the schedule could not be saved, try again")
	}
	return errors.New(e.Msg)
}

// mcpScheduleTarget finds the workflow among those the account may run on the scheduled-task surface (the
// unit's allow-list applied, an agent-chat app excluded; list_run_targets with surface recurring lists
// them). The browser's form offers the same list.
func (s *Server) mcpScheduleTarget(user string, targetID int64) (BatchTarget, error) {
	for _, t := range s.runTargetsFor(user) {
		if t.ID == targetID && targetServesSurface(t, SurfaceRecurring) {
			return t, nil
		}
	}
	return BatchTarget{}, errors.New("that workflow is not available to this account for scheduled tasks; call list_run_targets with surface recurring for the workflows it may schedule")
}

// mcpScheduleCheck is the check a model's workflow and rows must pass: the workflow is schedulable by the
// account and the rows are valid for its declared inputs, as start_run requires.
func (s *Server) mcpScheduleCheck(user string, targetID int64, rows []map[string]string) error {
	t, err := s.mcpScheduleTarget(user, targetID)
	if err != nil {
		return err
	}
	return mcpValidateRows(t, rows)
}

// mcpPriorityIn maps the tool's priority words onto the stored values.
func mcpPriorityIn(p string) string {
	if p == "normal" {
		return ""
	}
	return p
}

func mcpCheckScheduleShape(name string, rows []map[string]string) error {
	if len(name) > mcpScheduleNameMax {
		return fmt.Errorf("the name is longer than %d bytes", mcpScheduleNameMax)
	}
	return mcpCheckScheduleRows(rows)
}

// mcpCheckScheduleRows is the row limits of a call that carries rows.
func mcpCheckScheduleRows(rows []map[string]string) error {
	if len(rows) > mcpRunMaxRows {
		return fmt.Errorf("give between 1 and %d rows", mcpRunMaxRows)
	}
	return mcpCheckRowCaps(rows)
}

// ---------- list_schedules / get_schedule ----------

func (s *Server) mcpListSchedules(c *mcpCaller) mcp.ToolHandlerFor[mcpNoIn, mcpScheduleListOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, _ mcpNoIn) (*mcp.CallToolResult, mcpScheduleListOut, error) {
		out := mcpScheduleListOut{Timezone: s.mcpPanelTimezone(), Schedules: []mcpSchedule{}}
		names := s.targetNames()
		admin := s.isAdmin(c.user)
		for _, t := range s.st.ListRecurringTasks() {
			if !admin && t.CreatedBy != c.user {
				continue
			}
			out.Total++
			if len(out.Schedules) < mcpScheduleListMax {
				out.Schedules = append(out.Schedules, s.mcpScheduleOf(t, names[t.TargetID], false))
			}
		}
		out.Truncated = out.Total > len(out.Schedules)
		return nil, out, nil
	}
}

func (s *Server) mcpGetSchedule(c *mcpCaller) mcp.ToolHandlerFor[mcpScheduleIDIn, mcpScheduleResult] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpScheduleIDIn) (*mcp.CallToolResult, mcpScheduleResult, error) {
		task, ok := s.recurringFor(c.user, in.ID)
		if !ok {
			return nil, mcpScheduleResult{}, errMCPNotFound
		}
		return nil, s.mcpScheduleResultOf(task, true, ""), nil
	}
}

// ---------- create_schedule / update_schedule ----------

func (s *Server) mcpCreateSchedule(c *mcpCaller) mcp.ToolHandlerFor[mcpScheduleCreateIn, mcpScheduleResult] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpScheduleCreateIn) (*mcp.CallToolResult, mcpScheduleResult, error) {
		if err := mcpCheckScheduleShape(in.Name, in.Rows); err != nil {
			return nil, mcpScheduleResult{}, err
		}
		rin := recurringIn{Name: in.Name, TargetID: in.TargetID, Rows: in.Rows, Freq: in.Freq, AtTime: in.AtTime,
			Weekday: 1, Monthday: 1, Priority: mcpPriorityIn(in.Priority), Concurrency: 1, Enabled: true}
		if in.Weekday != nil {
			rin.Weekday = *in.Weekday
		} else if in.Freq == "weekly" {
			return nil, mcpScheduleResult{}, errors.New("weekday is required for a weekly schedule (0 Sunday to 6 Saturday)")
		}
		if in.Monthday != nil {
			rin.Monthday = *in.Monthday
		} else if in.Freq == "monthly" {
			return nil, mcpScheduleResult{}, errors.New("monthday is required for a monthly schedule (1 to 31)")
		}
		if in.MaxRetries != nil {
			rin.MaxRetries = *in.MaxRetries
		}
		if in.Concurrency != nil {
			rin.Concurrency = *in.Concurrency
		}
		if in.Enabled != nil {
			rin.Enabled = *in.Enabled
		}
		if err := s.mcpScheduleCheck(c.user, in.TargetID, in.Rows); err != nil {
			return nil, mcpScheduleResult{}, err
		}
		id, rerr := s.createRecurring(c.user, rin, s.mcpOrigin(c))
		if rerr != nil {
			return nil, mcpScheduleResult{}, mcpScheduleError(rerr, 0)
		}
		task, ok := s.st.GetRecurringTask(id)
		if !ok {
			return nil, mcpScheduleResult{}, errors.New("the schedule was saved but could not be read back; call list_schedules")
		}
		return nil, s.mcpScheduleResultOf(task, true, ""), nil
	}
}

func (s *Server) mcpUpdateSchedule(c *mcpCaller) mcp.ToolHandlerFor[mcpScheduleUpdateIn, mcpScheduleResult] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpScheduleUpdateIn) (*mcp.CallToolResult, mcpScheduleResult, error) {
		existing, ok := s.recurringFor(c.user, in.ID)
		if !ok {
			return nil, mcpScheduleResult{}, errMCPNotFound
		}
		// The task as it is, then the fields the call gives over it: the browser's PUT sends them all, a
		// model sends what it means to change. The stored priority is kept unless the call names one
		// (KeepPriority), whoever the caller is, and the enabled state is the stored one.
		rin := recurringIn{Name: existing.Name, TargetID: existing.TargetID, Rows: decodeRecurringRows(existing.Rows),
			Concurrency: existing.Concurrency, Priority: existing.Priority, MaxRetries: existing.MaxRetries, Freq: existing.Freq,
			AtTime: existing.AtTime, Weekday: existing.Weekday, Monthday: existing.Monthday, Enabled: existing.Enabled,
			KeepPriority: in.Priority == ""}
		if in.Name != "" {
			if len(in.Name) > mcpScheduleNameMax {
				return nil, mcpScheduleResult{}, fmt.Errorf("the name is longer than %d bytes", mcpScheduleNameMax)
			}
			rin.Name = in.Name
		}
		if in.TargetID != 0 {
			rin.TargetID = in.TargetID
		}
		if in.Rows != nil {
			rin.Rows = in.Rows
		}
		if in.Freq != "" {
			// A change of cadence needs the day it runs on; the stored day belongs to the old cadence.
			if in.Freq != existing.Freq && in.Freq == "weekly" && in.Weekday == nil {
				return nil, mcpScheduleResult{}, errors.New("weekday is required to change a schedule to weekly (0 Sunday to 6 Saturday)")
			}
			if in.Freq != existing.Freq && in.Freq == "monthly" && in.Monthday == nil {
				return nil, mcpScheduleResult{}, errors.New("monthday is required to change a schedule to monthly (1 to 31)")
			}
			rin.Freq = in.Freq
		}
		if in.AtTime != "" {
			rin.AtTime = in.AtTime
		}
		if in.Weekday != nil {
			rin.Weekday = *in.Weekday
		}
		if in.Monthday != nil {
			rin.Monthday = *in.Monthday
		}
		if in.Priority != "" {
			rin.Priority = mcpPriorityIn(in.Priority)
		}
		if in.MaxRetries != nil {
			rin.MaxRetries = *in.MaxRetries
		}
		if in.Concurrency != nil {
			rin.Concurrency = *in.Concurrency
		}
		// Only what changed is checked against the MCP's limits: a template made in the browser (more rows
		// than a call may carry) must stay renamable. The workflow is checked when it or the rows change.
		if in.Rows != nil {
			if err := mcpCheckScheduleRows(in.Rows); err != nil {
				return nil, mcpScheduleResult{}, err
			}
		}
		if (in.TargetID != 0 && in.TargetID != existing.TargetID) || in.Rows != nil {
			if err := s.mcpScheduleCheck(c.user, rin.TargetID, rin.Rows); err != nil {
				return nil, mcpScheduleResult{}, err
			}
		} else if !s.isAdmin(c.user) {
			// Any other change still needs the workflow to be one the caller may schedule now: the
			// allow-list can have narrowed since the schedule was made. The stored rows are not re-checked.
			if _, err := s.mcpScheduleTarget(c.user, rin.TargetID); err != nil {
				return nil, mcpScheduleResult{}, err
			}
		}
		if rerr := s.updateRecurring(c.user, existing, rin, s.mcpOrigin(c)); rerr != nil {
			return nil, mcpScheduleResult{}, mcpScheduleError(rerr, 0)
		}
		task, ok := s.st.GetRecurringTask(existing.ID)
		if !ok {
			return nil, mcpScheduleResult{}, errMCPNotFound
		}
		return nil, s.mcpScheduleResultOf(task, true, ""), nil
	}
}

// ---------- set_schedule_enabled / run_schedule_now / delete_schedule ----------

func (s *Server) mcpSetScheduleEnabled(c *mcpCaller) mcp.ToolHandlerFor[mcpScheduleEnabledIn, mcpScheduleResult] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpScheduleEnabledIn) (*mcp.CallToolResult, mcpScheduleResult, error) {
		task, ok := s.recurringFor(c.user, in.ID)
		if !ok {
			return nil, mcpScheduleResult{}, errMCPNotFound
		}
		// Pausing is always allowed; resuming needs the workflow to still be one the caller may schedule.
		if in.Enabled && !s.isAdmin(c.user) {
			if _, err := s.mcpScheduleTarget(c.user, task.TargetID); err != nil {
				return nil, mcpScheduleResult{}, err
			}
		}
		changed, rerr := s.setRecurringEnabled(c.user, task, in.Enabled, s.mcpOrigin(c))
		if rerr != nil {
			return nil, mcpScheduleResult{}, mcpScheduleError(rerr, 0)
		}
		// The state after the call is the truth: a task toggled in between is read back, not assumed.
		if t, ok := s.st.GetRecurringTask(task.ID); ok {
			task = t
		}
		note := ""
		if !changed {
			note = "the schedule already had that state, so nothing was changed"
		}
		res := s.mcpScheduleResultOf(task, false, note)
		res.Changed = &changed
		return nil, res, nil
	}
}

type mcpScheduleRunOut struct {
	ScheduleID int64        `json:"schedule_id"`
	Run        *mcpRunState `json:"run,omitempty"`
	Note       string       `json:"note,omitempty"`
}

func (s *Server) mcpRunScheduleNow(c *mcpCaller) mcp.ToolHandlerFor[mcpScheduleIDIn, mcpScheduleRunOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpScheduleIDIn) (*mcp.CallToolResult, mcpScheduleRunOut, error) {
		task, ok := s.recurringFor(c.user, in.ID)
		if !ok {
			return nil, mcpScheduleRunOut{}, errMCPNotFound
		}
		// The workflow must still be one the account may run: the allow-list can have narrowed since the
		// schedule was made, and the cadence's own fires are the schedule's, not this call's.
		if _, err := s.mcpScheduleTarget(c.user, task.TargetID); err != nil {
			return nil, mcpScheduleRunOut{}, err
		}
		jobID, rerr := s.runRecurringNow(c.user, task, s.mcpOrigin(c))
		if rerr != nil {
			return nil, mcpScheduleRunOut{}, mcpScheduleError(rerr, len(decodeRecurringRows(task.Rows)))
		}
		job, ok := s.st.GetBatchJob(jobID)
		if !ok {
			return nil, mcpScheduleRunOut{}, errors.New("the run was queued but could not be read back; call list_my_runs")
		}
		st := s.mcpRunStateOf(c, job, false)
		out := mcpScheduleRunOut{ScheduleID: task.ID, Run: &st}
		if job.CreatedBy != c.user {
			out.Note = "the run belongs to " + job.CreatedBy + ", the schedule's owner, so get_run cannot read it for this account"
		}
		return nil, out, nil
	}
}

type mcpScheduleDeleteOut struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}

func (s *Server) mcpDeleteSchedule(c *mcpCaller) mcp.ToolHandlerFor[mcpScheduleIDIn, mcpScheduleDeleteOut] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in mcpScheduleIDIn) (*mcp.CallToolResult, mcpScheduleDeleteOut, error) {
		task, ok := s.recurringFor(c.user, in.ID)
		if !ok {
			return nil, mcpScheduleDeleteOut{}, errMCPNotFound
		}
		if rerr := s.deleteRecurring(c.user, task, s.mcpOrigin(c)); rerr != nil {
			return nil, mcpScheduleDeleteOut{}, mcpScheduleError(rerr, 0)
		}
		return nil, mcpScheduleDeleteOut{ID: task.ID, Name: strings.TrimSpace(task.Name), Deleted: true}, nil
	}
}
