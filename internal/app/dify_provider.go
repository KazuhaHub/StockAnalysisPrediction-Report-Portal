package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/batch"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/dify"
)

// Reconnect-not-retry tuning: how often to poll a started-but-disconnected run, and
// how long to keep reconciling before giving up (bounded by the same run budget).
// difyStopTimeout bounds the best-effort server-side stop issued on cancel.
const (
	difyReconcilePoll    = 3 * time.Second
	difyReconcileTimeout = difyRunTimeout
	difyStopTimeout      = 15 * time.Second
)

// The Dify-native batch path (docs/adr/0006-dify-native.md). A Dify target is a
// batch_targets row with plugin_slug == difyPluginSlug and a config JSON of
// {base_url, api_key, inputs}. buildProvider adapts a dify.Client to batch.Provider
// so the engine/queue (ADR 0001/0004) run Dify workflows unchanged.

const difyPluginSlug = "dify"

// difyTargetConfig is what a Dify target stores in batch_targets.config. Mode picks
// the run surface: "workflow" (default, /workflows/run) or "chat" (a chat/agent app,
// /chat-messages) — the row's "query" input becomes the chat message.
type difyTargetConfig struct {
	BaseURL string       `json:"base_url"`
	APIKey  string       `json:"api_key"`
	Mode    string       `json:"mode,omitempty"`
	Inputs  []dify.Input `json:"inputs"`
	// External-tenancy declarations (ADR 0022). OutputSubtype is the report type this workflow
	// produces; SymbolInput names the input key carrying the stock code. Together they enable the
	// same-day reuse gate and the restricted read filter's subtype narrowing. They live here so the
	// target editor round-trips them — re-marshalling the config without them would silently wipe
	// them and disable reuse.
	OutputSubtype string `json:"output_subtype,omitempty"`
	SymbolInput   string `json:"symbol_input,omitempty"`
	// CollapseOptionalInputs is a target-level presentation default for the one-run form. It is
	// stored with the rest of the target definition so it round-trips without changing the DB
	// shape; it never changes what is sent to Dify.
	CollapseOptionalInputs bool `json:"collapse_optional_inputs,omitempty"`
	// ReservedInputs names the inputs Dify declares as the portal's own (_rp_*). They are never part
	// of the user-facing list; recording them lets a later release inject only where the workflow has
	// the key (P39a/P39b). Stored inside the config JSON: no schema change.
	ReservedInputs []string `json:"reserved_inputs,omitempty"`
}

// difyModeChat reports whether a probed app mode is a chat/agent app (anything that
// isn't the workflow app). Dify workflow apps report mode "workflow".
func difyModeChat(mode string) bool {
	return mode != "" && mode != "workflow"
}

// difyProvider adapts a dify.Client to the batch engine's Provider interface.
// user is the caller identity Dify records for each run (the configurable end-user,
// resolved per job from the dify_end_user template). reconcilePoll/reconcileTimeout
// override the reconcile cadence (0 → the package defaults); tests set them short.
type difyProvider struct {
	c                *dify.Client
	user             string
	chat             bool // chat/agent app (/chat-messages) vs workflow (/workflows/run)
	poll             bool // poll mode: capture the run id then poll for the outcome (don't hold the stream open)
	reconcilePoll    time.Duration
	reconcileTimeout time.Duration
	// onRef is called the instant a run/conversation/task id streams in, so the caller can
	// persist it immediately — a crash/restart mid-run then reconciles by that id instead of
	// re-running (the restart-durable half of reconcile-not-retry, ADR 0015). nil disables it. It may be
	// called repeatedly as ids accumulate; each call carries every id known so far.
	onRef func(runID, convID, taskID string)
	// onStarted is called once the instant the stream opens (2xx), BEFORE any id — the caller
	// persists "this run reached Dify" so a crash before the first id still marks it started
	// (→ untracked, never re-run) rather than un-started (→ re-run). nil disables it.
	onStarted func()
	// fileInputs is the declared type (file / file-list) of the target's file-carrying inputs,
	// keyed by variable. A row carries those as a JSON array of uploaded Dify file ids — a
	// string, like every other cell — so Run needs the declaration to know which keys to turn
	// into file objects and whether the variable takes one object or an array.
	fileInputs map[string]string
	// selectInputs names the target's select inputs. Dify validates a select against its
	// options, so an unchosen one must be left out of the request rather than sent as "".
	selectInputs map[string]struct{}
}

// runStream dispatches to the chat or workflow stream by the target's mode. Both
// return the same shape, so the reconnect / reconcile / stop logic is identical. In poll
// mode the stream returns as soon as the run id is captured.
func (p difyProvider) runStream(ctx context.Context, in map[string]any, onEvent func(dify.StreamEvent)) (dify.RunResult, string, error) {
	if p.chat {
		return p.c.RunChatStream(ctx, in, p.user, p.poll, onEvent)
	}
	return p.c.RunWorkflowStream(ctx, in, p.user, p.poll, onEvent)
}

func (p difyProvider) Run(ctx context.Context, inputs map[string]string) (batch.RunResult, error) {
	in := make(map[string]any, len(inputs))
	for k, v := range inputs {
		if declared, isFile := p.fileInputs[k]; isFile {
			// Unparseable or empty is treated as "the operator left it blank" rather than an error:
			// a required field is the workflow's own gate, and failing the whole run here would
			// turn one bad cell into a failed row with a reason nobody can act on.
			if fv, ok := difyFileValue(declared, v); ok {
				in[k] = fv
			}
			continue
		}
		if _, isSelect := p.selectInputs[k]; isSelect && v == "" {
			// An unchosen select. Dify treats an absent key as unset (and applies its own
			// "required" check), but rejects "" as not being one of the options.
			continue
		}
		in[k] = v
	}
	// Capture the ids as they stream: the task id lets a cancel stop the run server-side, and
	// every id is handed to onRef the moment it appears so the caller can persist it before the
	// run finishes — that is what makes a crash/restart mid-run reconcilable instead of re-run.
	var taskID, evRunID, evConvID string
	r, runID, err := p.runStream(ctx, in, func(e dify.StreamEvent) {
		if e.Event == dify.EventStreamOpen { // stream is open (2xx) — the run reached Dify
			if p.onStarted != nil {
				p.onStarted()
			}
			return
		}
		changed := false
		if e.TaskID != "" && e.TaskID != taskID {
			taskID, changed = e.TaskID, true
		}
		if e.RunID != "" && e.RunID != evRunID {
			evRunID, changed = e.RunID, true
		}
		if e.ConvID != "" && e.ConvID != evConvID {
			evConvID, changed = e.ConvID, true
		}
		if changed && p.onRef != nil {
			p.onRef(evRunID, evConvID, taskID)
		}
	})
	convID := r.ConversationID // chat/agent apps: the handle to reconcile a dropped run
	// Poll mode: the stream returned as soon as the run id was captured. Poll the run to
	// its terminal state instead of holding the connection open. Reconcile never re-runs.
	if p.poll && err == nil && runID != "" && !difyTerminal(r.Status) {
		r, err = p.reconcile(ctx, runID)
		if err != nil {
			// Couldn't poll the started run to a terminal state — the outcome is unknown, not a
			// failure. Untracked (no error → no re-run) keeps run_id so it can be reconciled later.
			return batch.RunResult{Status: batch.Untracked, RunID: runID, Detail: fmt.Sprintf("poll dify run %s: %v", runID, err)}, nil
		}
		return p.reconcileResult(ctx, r, convID), nil
	}
	if err == nil {
		return p.reconcileResult(ctx, r, convID), nil
	}
	// Job cancelled: aborting the stream only stops OUR wait — Dify keeps executing the
	// workflow until told to stop. Best-effort stop it, then let the engine mark the row.
	if ctx.Err() != nil {
		if taskID != "" {
			p.stop(taskID)
		}
		return batch.RunResult{}, classifyDifyErr(err)
	}
	// The stream dropped mid-run. NEVER re-run a run that started — reconcile its true outcome by
	// polling whatever handle we captured. If reconcile itself can't reach a terminal state the
	// outcome is UNKNOWN, not failed: return Untracked (no error → the engine can't retry, so a
	// retry never re-runs the started run — the ~1M-token duplicate this exists to avoid) and keep
	// the handle so it can be reconciled later.
	if runID != "" { // workflow / chatflow: reconcile by workflow run id
		r, err = p.reconcile(ctx, runID)
		if err != nil {
			return batch.RunResult{Status: batch.Untracked, RunID: runID, Detail: fmt.Sprintf("reconcile dify run %s: %v", runID, err)}, nil
		}
		return p.reconcileResult(ctx, r, convID), nil
	}
	if p.chat && convID != "" { // pure agent/chat: no run id — reconcile via message history
		r, err = p.reconcileChat(ctx, convID)
		if err != nil {
			return batch.RunResult{Status: batch.Untracked, Detail: fmt.Sprintf("reconcile dify chat %s: %v", convID, err)}, nil
		}
		return difyResultToBatch(r), nil
	}
	// A task id means a run demonstrably STARTED but left us no id to reconcile it with (e.g. the
	// stream was torn down before the run/conversation id was emitted). Its outcome is UNKNOWN and
	// re-running would duplicate it, so mark Untracked — never re-run.
	if taskID != "" {
		return batch.RunResult{Status: batch.Untracked, Detail: fmt.Sprintf("dify run started (task %s) but the stream ended before an id to reconcile; not re-run to avoid a duplicate charged run: %v", taskID, err)}, nil
	}
	// No ids at all — but if the STREAM OPENED (Dify returned 2xx and accepted the request), a run
	// was almost certainly created and is running blind (e.g. it stalled before emitting any event
	// under DB pressure). Re-running duplicates it, so mark Untracked — never re-run. This is also
	// the runaway amplifier: without it, an overloaded Dify makes every run look "unstarted", the
	// engine re-fires them, and that piles on more load + burns tokens on duplicate runs.
	if errors.Is(err, dify.ErrStreamEnded) {
		return batch.RunResult{Status: batch.Untracked, Detail: fmt.Sprintf("dify accepted the run but the stream ended before any id; not re-run to avoid a duplicate charged run: %v", err)}, nil
	}
	// A genuine pre-stream failure (connection refused / non-2xx) → nothing started → safe to retry.
	return batch.RunResult{}, classifyDifyErr(err)
}

// Reconcile recovers a run's terminal outcome from a persisted handle WITHOUT re-running it —
// by workflow run id if present, else by conversation id for a pure agent/chat app. It is the
// restart/resume and manual-reconcile entry point (batch.Reconciler); an empty pair means there
// is no handle to reconcile from.
func (p difyProvider) Reconcile(ctx context.Context, runID, convID string) (batch.RunResult, error) {
	switch {
	case runID != "":
		r, err := p.reconcile(ctx, runID)
		if err != nil {
			return batch.RunResult{}, err
		}
		// Pass convID so a chatflow whose workflow run reconciles failed-with-no-error still
		// recovers its real reason from the message level — this is the admin's manual retry.
		return p.reconcileResult(ctx, r, convID), nil
	case convID != "":
		r, err := p.reconcileChat(ctx, convID)
		if err != nil {
			return batch.RunResult{}, err
		}
		return difyResultToBatch(r), nil
	default:
		return batch.RunResult{}, fmt.Errorf("no run or conversation id to reconcile")
	}
}

// reconcile polls a started WORKFLOW/chatflow run to its terminal state by its run id.
func (p difyProvider) reconcile(ctx context.Context, runID string) (dify.RunResult, error) {
	return p.reconcileLoop(ctx, func(ctx context.Context) (dify.RunResult, error) {
		return p.c.GetWorkflowRun(ctx, runID)
	})
}

// reconcileChat polls a started pure agent/chat run to its terminal state by its
// conversation id — it has no workflow run id, so GetWorkflowRun can't reconcile it;
// the outcome is read from the conversation's message history instead.
func (p difyProvider) reconcileChat(ctx context.Context, convID string) (dify.RunResult, error) {
	return p.reconcileLoop(ctx, func(ctx context.Context) (dify.RunResult, error) {
		return p.c.GetChatOutcome(ctx, convID, p.user)
	})
}

// reconcileLoop polls fetch until it reports a terminal state so a dropped stream never
// triggers a re-run. Transient poll failures (5xx / 429 / network) and a still-"running"
// status are retried within the reconcile deadline; only a permanent error (e.g. an
// unknown id) gives up early.
func (p difyProvider) reconcileLoop(ctx context.Context, fetch func(context.Context) (dify.RunResult, error)) (dify.RunResult, error) {
	poll, deadline := p.reconcilePoll, p.reconcileTimeout
	if poll <= 0 {
		poll = difyReconcilePoll
	}
	if deadline <= 0 {
		deadline = difyReconcileTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	for {
		r, err := fetch(ctx)
		if err == nil && r.Status != "" && r.Status != "running" {
			return r, nil // terminal: succeeded / failed / stopped
		}
		if err != nil && isPermanentDifyErr(err) {
			return dify.RunResult{}, err // e.g. id not found — polling won't help
		}
		// A transient error or a still-running status: wait and poll again until the
		// deadline (whereupon ctx.Done fires and we give up — permanently, per Run).
		select {
		case <-ctx.Done():
			return dify.RunResult{}, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// stop asks Dify to stop a run server-side (true cancel). It runs on a fresh, short
// context because the job context that triggered the cancel is already done. Best
// effort — a failed stop only means the run finishes on Dify as it would have.
func (p difyProvider) stop(taskID string) {
	ctx, cancel := context.WithTimeout(context.Background(), difyStopTimeout)
	defer cancel()
	if p.chat {
		_ = p.c.StopChat(ctx, taskID, p.user)
		return
	}
	_ = p.c.StopWorkflow(ctx, taskID, p.user)
}

// difyTerminal reports whether a Dify status is final (succeeded / partial-succeeded /
// failed / stopped) —
// i.e. not empty and not "running".
func difyTerminal(status string) bool {
	return status != "" && status != "running"
}

// difyResultToBatch maps a Dify run outcome to the engine's per-row result. A Dify
// workflow status is succeeded / partial-succeeded / failed / stopped. Partial success is
// preserved as the engine's distinct partial outcome instead of being collapsed into failure.
// A failure always carries a non-empty Detail so a failed run is never shown in the queue
// with no reason: Dify's own error when it gave one, else a synthesized note — Dify commonly
// reports a failed / timed-out run (e.g. a long Deep Research run) with an empty error field.
func difyResultToBatch(r dify.RunResult) batch.RunResult {
	var out batch.Outcome
	switch r.Status {
	case "succeeded":
		out = batch.Ok
	case "partial-succeeded":
		out = batch.Partial
	default:
		out = batch.Failed
	}
	detail := r.Error
	if out == batch.Failed && detail == "" {
		detail = difyFailFallback(r)
	}
	return batch.RunResult{RunID: r.WorkflowRunID, Status: out, Detail: detail, Raw: r.Raw}
}

// difyFailFallback synthesizes a human-readable reason for a run Dify reported failed with an
// empty error field, so the run queue never shows a bare "failed" with no detail. It names the
// raw status and the run id (to look it up in the Dify console) and flags the common long-run
// time-limit case.
func difyFailFallback(r dify.RunResult) string {
	status := r.Status
	if status == "" {
		status = "failed"
	}
	msg := fmt.Sprintf("dify reported the run as %q with no error message (a long run may have hit a time limit)", status)
	if r.WorkflowRunID != "" {
		msg += fmt.Sprintf("; check run %s in the dify console", r.WorkflowRunID)
	}
	return msg
}

// reconcileResult maps a reconciled/streamed Dify outcome to the engine result and, for a
// chatflow failure with no workflow-level error, supplements the detail from the conversation's
// last message — a chatflow's real failure reason usually lives at the message level, not on the
// workflow run (whose error field is often empty). Pure supplement: it never changes the outcome
// or run id, so it cannot cause a re-run; a non-chat app or an empty convID makes it a no-op.
func (p difyProvider) reconcileResult(ctx context.Context, r dify.RunResult, convID string) batch.RunResult {
	out := difyResultToBatch(r)
	if out.Status == batch.Failed && r.Error == "" && p.chat && convID != "" {
		if cr, err := p.c.GetChatOutcome(ctx, convID, p.user); err == nil && cr.Error != "" {
			out.Detail = cr.Error
		}
	}
	return out
}

// isPermanentDifyErr reports whether an error is a non-retryable Dify 4xx (a 429
// rate-limit is still transient).
func isPermanentDifyErr(err error) bool {
	var ae *dify.APIError
	return errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 && ae.Status != http.StatusTooManyRequests
}

// classifyDifyErr marks a run error retryable unless it's a permanent 4xx.
func classifyDifyErr(err error) error {
	if isPermanentDifyErr(err) {
		return permanentRunErr{err}
	}
	return transientRunErr{err}
}

// transientRunErr / permanentRunErr carry the retry classification the batch engine
// reads via batch.IsTransient (which looks for an interface{ Transient() bool }).
type transientRunErr struct{ error }

func (transientRunErr) Transient() bool { return true }
func (e transientRunErr) Unwrap() error { return e.error }

type permanentRunErr struct{ error }

func (permanentRunErr) Transient() bool { return false }
func (e permanentRunErr) Unwrap() error { return e.error }

// buildDifyProvider constructs the provider for a Dify target from its config JSON.
// user is the end-user identity Dify records for each run (resolved from the
// dify_end_user template); an empty user falls back to "report-portal" at run time.
// onRef (may be nil) persists the run/conversation/task ids as they stream in; onStarted (may be
// nil) persists "the run reached Dify" the instant the stream opens, before any id.
func buildDifyProvider(configJSON, user string, poll bool, pollInterval, runTimeout time.Duration, onRef func(runID, convID, taskID string), onStarted func()) (batch.Provider, error) {
	var cfg difyTargetConfig
	if err := json.Unmarshal([]byte(configJSON), &cfg); err != nil {
		return nil, fmt.Errorf("dify target config: %w", err)
	}
	if cfg.BaseURL == "" || cfg.APIKey == "" {
		return nil, fmt.Errorf("dify target: base_url and api_key are required")
	}
	if runTimeout <= 0 {
		runTimeout = difyRunTimeout // package default (admin can override via dify_run_timeout_minutes)
	}
	p := difyProvider{
		c:                dify.New(cfg.BaseURL, cfg.APIKey, &http.Client{Timeout: runTimeout}),
		user:             user,
		chat:             difyModeChat(cfg.Mode),
		poll:             poll,
		reconcileTimeout: runTimeout, // the reconcile poll window matches the run cap
		onRef:            onRef,
		onStarted:        onStarted,
		fileInputs:       difyFileInputs(cfg.Inputs),
		selectInputs:     difySelectInputs(cfg.Inputs),
	}
	if poll && pollInterval > 0 {
		p.reconcilePoll = pollInterval
	}
	return p, nil
}

// difyFileInputs indexes a target's file-carrying inputs by variable name (value = the
// declared type), or nil when the workflow declares none — which is every existing target,
// so the conversion in Run costs nothing until a workflow actually takes a file.
func difyFileInputs(ins []dify.Input) map[string]string {
	var out map[string]string
	for _, in := range ins {
		if in.Variable == "" || (in.Type != dify.InputFile && in.Type != dify.InputFileList) {
			continue
		}
		if out == nil {
			out = make(map[string]string, 1)
		}
		out[in.Variable] = in.Type
	}
	return out
}

// difySelectInputs indexes a target's select inputs by variable name, or nil when the
// workflow declares none.
func difySelectInputs(ins []dify.Input) map[string]struct{} {
	var out map[string]struct{}
	for _, in := range ins {
		if in.Variable == "" || in.Type != dify.InputSelect {
			continue
		}
		if out == nil {
			out = make(map[string]struct{}, 1)
		}
		out[in.Variable] = struct{}{}
	}
	return out
}

// difyFileValue turns a row's cell — a JSON array of file ids already uploaded to Dify — into
// the run-input value the declared type expects: an array of file objects for file-list, the
// first object alone for a single file. ok is false when the cell holds nothing usable, which
// the caller treats as an unfilled input.
func difyFileValue(declared, cell string) (any, bool) {
	var ids []string
	if json.Unmarshal([]byte(cell), &ids) != nil {
		return nil, false
	}
	objs := make([]any, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		objs = append(objs, map[string]any{
			"type": "document", "transfer_method": "local_file", "upload_file_id": id,
		})
	}
	if len(objs) == 0 {
		return nil, false
	}
	if len(objs) > dify.MaxRunFiles {
		// Refuse rather than truncate: a silently dropped attachment would leave the operator
		// reading a report that is missing evidence it looks like it had.
		return nil, false
	}
	if declared == dify.InputFile {
		return objs[0], true
	}
	return objs, true
}

// difyTargetInputs returns a Dify target's discovered inputs (for the run form), or
// nil if the config can't be read.
func difyTargetInputs(configJSON string) []dify.Input {
	var cfg difyTargetConfig
	json.Unmarshal([]byte(configJSON), &cfg)
	// A config stored before P39a may carry a reserved input in its list; it is filtered on read so
	// the run form never shows one even then.
	return dropReservedInputs(cfg.Inputs)
}

// difyTargetReserved returns the reserved input names recorded on a target (P39a).
func difyTargetReserved(configJSON string) []string {
	var cfg difyTargetConfig
	if err := json.Unmarshal([]byte(configJSON), &cfg); err != nil {
		return nil
	}
	// Read-side validation: a hand-edited or stale config cannot hand a non-`_rp_*` or duplicated
	// name to the editor or to a later release.
	return cleanReservedInputNames(cfg.ReservedInputs)
}

// difyTargetMode returns a Dify target's app mode ("" / "workflow" / "chat").
func difyTargetMode(configJSON string) string {
	var cfg difyTargetConfig
	json.Unmarshal([]byte(configJSON), &cfg)
	return cfg.Mode
}

func difyTargetCollapseOptionalInputs(configJSON string) bool {
	var cfg difyTargetConfig
	json.Unmarshal([]byte(configJSON), &cfg)
	return cfg.CollapseOptionalInputs
}
