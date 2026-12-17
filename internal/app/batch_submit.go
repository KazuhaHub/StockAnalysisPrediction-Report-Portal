package app

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/batch"
)

// The run submission as a service function. The browser's run dialog, the batch console and the MCP
// start_run tool (ADR 0050) all submit through submitRun, so priority, urgent tickets, the run window,
// the active-run cap, the OU allow-list, same-day reuse, the run quota and the schedule rules exist
// once and cannot drift apart between the entrances.

// runSubmitIn is one submission, in the shape the run dialog posts.
type runSubmitIn struct {
	TargetID    int64
	Concurrency int
	MaxRetries  int
	Priority    string
	RunAt       string // one-shot schedule; "" = run now
	PresetID    int64  // preset low-peak window (ADR 0014); 0 = none
	Notify      bool   // email the submitter when the job finishes
	Rows        []map[string]string
	// Surface the submit came from (run|batch|recurring|chat); "" = run. It is what the per-OU
	// allow-list checks against, so a restricted group can be granted a workflow on one surface only
	// (ADR 0022 R3).
	Surface string
}

// runOrigin says how a submission arrived, for the audit row: the source address and, for a call that
// came through an account credential, which credential. A browser submit has neither Via nor a token.
type runOrigin struct {
	IP      string
	Via     string // "" for the browser, "mcp" for an MCP credential
	TokenID int64
}

// runSubmitOut is what a successful submission answers. Reused is set instead of JobID when the same
// request already produced a report today (ADR 0022 R1): nothing was queued.
type runSubmitOut struct {
	JobID       int64
	Concurrency int
	Priority    string
	Downgraded  bool
	RunAt       string
	Reused      bool
	ReportID    int64
	Key         string
}

// runSubmitErr is a refused submission. Code is the stable machine reason ("" when the browser has
// always answered without one); Extra carries the numbers the run form needs (quota refusals).
type runSubmitErr struct {
	Status int
	Code   string
	Msg    string
	Extra  map[string]any
}

func (e *runSubmitErr) Error() string { return e.Msg }

func refuse(status int, code, msg string) *runSubmitErr {
	return &runSubmitErr{Status: status, Code: code, Msg: msg}
}

// write answers the browser exactly as the handler always did: jsonError when there is no code,
// jsonErrorCode when there is one, and the quota refusal's own shape.
func (e *runSubmitErr) write(w http.ResponseWriter) {
	if e.Extra != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(e.Status)
		m := map[string]any{"error": e.Msg, "code": e.Code}
		for k, v := range e.Extra {
			m[k] = v
		}
		json.NewEncoder(w).Encode(m)
		return
	}
	if e.Code != "" {
		jsonErrorCode(w, e.Status, e.Code, e.Msg)
		return
	}
	jsonError(w, e.Status, e.Msg)
}

// checkRunGovernance is the per-group governance a non-admin's run meets before it is queued (group
// model B): the run window, the active-run cap and the per-OU workflow allow-list for the surface. The run
// window is checked against the effective run time (runAt's hour when scheduled, else now), so a run
// cannot be scheduled to slip outside the window. Callers skip it for an administrator. It is shared by
// submitRun and by the manual run-now of a scheduled task, so the rules exist once.
func (s *Server) checkRunGovernance(user string, targetID int64, surface, runAt string) *runSubmitErr {
	hour := time.Now().In(s.panelLocation()).Hour()
	policy, policyErr := s.st.EffectiveGroupSettingsErr(user)
	if policyErr != nil {
		return refuse(http.StatusServiceUnavailable, "ou_policy_unavailable", "the organizational policy could not be read")
	}
	if runAt != "" {
		if rt, err := time.ParseInLocation("2006-01-02 15:04:05", runAt, time.Local); err == nil {
			hour = rt.In(s.panelLocation()).Hour()
		}
	}
	if open, win := s.runWindowOpenAt(user, hour); !open {
		return refuse(http.StatusForbidden, "", "runs are only allowed during "+win+":00 (panel time)")
	}
	if cap := policy.MaxQueued; cap > 0 && s.st.ActiveJobCount(user) >= cap {
		return refuse(http.StatusConflict, "", "you already have the maximum number of active runs; wait for one to finish")
	}
	// Per-OU run allow-list (ADR 0022 R3). Default-deny for a restricted OU, and the surface
	// must be permitted too — this is the authoritative server-side gate, so a crafted request
	// cannot reach a workflow the UI never offered.
	if !s.runAllowed(user, targetID, surface) {
		return refuse(http.StatusForbidden, "", "this workflow is not available to your group")
	}
	return nil
}

// checkRunQuota is the run quota for a restricted OU (ADR 0022 R2). MaxQueued caps CONCURRENCY (it clears
// as runs finish); this caps VOLUME over the OU's quota period. Rows are counted, so a multi-row submit
// can't dodge it, and every boundary is a panel-tz civil one.
func (s *Server) checkRunQuota(user string, rows int) *runSubmitErr {
	limit, used, ok := s.runQuotaCheck(user, rows)
	if ok {
		return nil
	}
	// Shaped like jsonErrorCode — machine token in "code", human sentence in "error", which
	// is what the toast prints — plus the numbers the run form needs. It used to send the
	// token as the message, so an external user out of runs was shown "rate_limited".
	period := s.st.EffectiveGroupSettings(user).QuotaPeriod
	e := refuse(http.StatusTooManyRequests, "quota_exceeded", "已达到运行次数上限")
	e.Extra = map[string]any{"limit": limit, "used": used, "period": period, "resets_at": s.quotaResetsAt(period, time.Now())}
	return e
}

// submitRun validates the target's plugin compiles, clamps concurrency to the admin cap, persists the
// job and its queued rows, audits the submission and launches it in the background.
func (s *Server) submitRun(user string, in runSubmitIn, origin runOrigin) (runSubmitOut, *runSubmitErr) {
	// Resolve the stored priority: an explicit urgent request escalates (ticket-gated below);
	// otherwise the base priority resolves from the submitter's group default / the
	// system default (ADR 0008). Only admins may set an explicit base number — a
	// non-admin can't hand themselves a higher priority to jump the queue. base is the
	// fallback if urgent is denied.
	base := s.resolveBasePriority(user)
	stored := strconv.Itoa(base)
	if in.Priority != "" {
		if b, urgent, idle := parsePriority(in.Priority); urgent {
			stored = "urgent"
		} else if idle {
			stored = "idle" // run-when-queue-idle bottom lane; anyone may pick it (it only lowers priority, ADR 0014)
		} else if s.isAdmin(user) {
			base, stored = b, strconv.Itoa(b)
		}
	}
	if len(in.Rows) == 0 {
		return runSubmitOut{}, refuse(http.StatusBadRequest, "", "no rows to run")
	}
	// Reserved inputs belong to the portal. A client-supplied _rp_* value is dropped here, before it
	// is stored, reused or audited — runInputs would ignore it anyway, but it must not be persisted as
	// if it were part of the run (P39a).
	for _, row := range in.Rows {
		for k := range row {
			if isReservedInput(k) {
				delete(row, k)
			}
		}
	}
	// Resolve the optional schedule up front so a bad time never leaves an orphan job. A preset
	// window (preset_id) resolves to run_at + a run_preset snapshot in the panel timezone (ADR
	// 0014); an explicit run_at is the plain scheduled path. They're mutually exclusive (preset wins).
	runAt, runPreset := "", ""
	if in.PresetID != 0 {
		p, ok := s.st.GetRunPreset(in.PresetID)
		if !ok || !p.Enabled {
			return runSubmitOut{}, refuse(http.StatusBadRequest, "", "unknown or disabled preset")
		}
		var intervals []presetInterval
		json.Unmarshal([]byte(p.Intervals), &intervals)
		ra, snap, ok := resolvePresetWindow(p.Freq, intervals, p.OnOverrun, p.Invert, time.Now(), s.panelLocation())
		if !ok {
			return runSubmitOut{}, refuse(http.StatusBadRequest, "", "preset window is misconfigured")
		}
		runAt, runPreset = ra, snap
	} else if in.RunAt != "" {
		rt, ok := normalizeRunAt(in.RunAt)
		if !ok {
			return runSubmitOut{}, refuse(http.StatusBadRequest, "", "bad run_at")
		}
		runAt = rt
	}
	// Per-group governance (group model B): non-admins are held to their group's run
	// window and active-run cap. Admins are exempt (operational). allow-urgent is enforced
	// separately, inside urgentAllowed. The window is checked against the effective run
	// time — a scheduled job's run_at hour, not submit time — so a run can't be scheduled
	// to slip outside the window (nor wrongly rejected for a submit that lands outside it).
	if !s.isAdmin(user) {
		if e := s.checkRunGovernance(user, in.TargetID, firstNonEmpty(in.Surface, SurfaceRun), runAt); e != nil {
			return runSubmitOut{}, e
		}
		// Same-day reuse (ADR 0022 R1): if this exact request already produced a report today, hand
		// it back instead of running. Deliberately BEFORE the quota check, so a reuse costs the
		// caller nothing — that is the point of the rule.
		if id, key, ok := s.reuseSameDayReport(user, in.TargetID, in.Rows); ok {
			return runSubmitOut{Reused: true, ReportID: id, Key: key}, nil
		}
		if e := s.checkRunQuota(user, len(in.Rows)); e != nil {
			return runSubmitOut{}, e
		}
	}
	tgt, ok := s.st.GetTarget(in.TargetID)
	if !ok {
		return runSubmitOut{}, refuse(http.StatusNotFound, "", "target not found")
	}
	// Dify-native targets have no manifest (they run via buildDifyProvider, ADR 0006);
	// only generic plugin targets carry a manifest to validate.
	if tgt.PluginSlug != difyPluginSlug {
		plug, ok := s.st.GetPlugin(tgt.PluginSlug)
		if !ok {
			return runSubmitOut{}, refuse(http.StatusBadRequest, "", "target's plugin is missing")
		}
		if _, err := batch.Compile([]byte(plug.Spec)); err != nil {
			return runSubmitOut{}, refuse(http.StatusBadRequest, "", "target's plugin manifest is invalid: "+err.Error())
		}
	}
	conc := s.clampConcurrency(in.Concurrency)
	maxRetries := in.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	// Urgent costs a ticket for non-admins; out of tickets → runs at its base priority.
	priority, downgraded := s.urgentAllowed(user, stored, base)
	jobID, err := s.st.CreateBatchJobVia(origin.jobVia(), in.TargetID, conc, maxRetries, user, in.Rows, priority, in.Notify)
	if err != nil {
		return runSubmitOut{}, refuse(http.StatusInternalServerError, "", err.Error())
	}
	if runPreset != "" {
		s.st.SetJobWindow(jobID, runAt, runPreset) // preset window: run_at + snapshot (ADR 0014)
	} else if runAt != "" {
		s.st.ScheduleJob(jobID, runAt) // hidden from admission until run_at passes
	}
	s.scheduleTick() // admit now if due + budget allows, else it waits (or waits for its schedule)
	// The human decision, not the machine outcome: batch_items already records every row's fate and
	// the console serves it, so a row per item would double the table to duplicate an existing one.
	s.st.WriteAudit(AuditEntry{
		Actor: user, ActorOU: s.st.PrimaryGroupOf(user), Action: AuditRunSubmit,
		TargetType: "batch_job", TargetID: itoa64(jobID), IP: origin.IP,
		Detail: runSubmitDetail(runSubmitAudit{
			TargetID: in.TargetID, TargetName: tgt.Name, Surface: in.Surface, Rows: in.Rows,
			Priority: priority, Downgraded: downgraded, Retries: maxRetries, Notify: in.Notify,
			RunAt: runAt, Preset: runPreset, Via: origin.Via, TokenID: origin.TokenID,
		}),
	})
	return runSubmitOut{JobID: jobID, Concurrency: conc, Priority: priority, Downgraded: downgraded, RunAt: runAt}, nil
}

// cancelRun cancels a job the caller may cancel and records it. The ownership check is the caller's
// (the browser lets an administrator cancel anyone's run; MCP only the caller's own). It reports whether
// this call changed the job: a run that finished between the caller's read and the cancel, or that is
// already being cancelled, is left alone and writes no audit row.
func (s *Server) cancelRun(user string, job BatchJob, origin runOrigin) (bool, error) {
	changed, err := s.st.CancelBatchJobChanged(job.ID)
	if err != nil {
		return false, err
	}
	if !changed {
		return false, nil
	}
	s.cancelRunningJob(job.ID) // abort the in-flight run so the cancel is immediate
	// Close it out now: if the job had no in-flight run (its rows were parked behind a
	// saturated budget), no finishing run will ever finalize it — without this it would
	// strand in 'cancelling'. finalizeJob is a no-op if runs are still in flight (their
	// afterItem finalizes later) or the job was already terminal.
	s.finalizeJob(job.ID)
	detail := map[string]any{"owner": job.CreatedBy}
	if origin.Via != "" {
		detail["via"] = origin.Via
		detail["token_id"] = origin.TokenID
	}
	s.st.WriteAudit(AuditEntry{
		Actor: user, ActorOU: s.st.PrimaryGroupOf(user), Action: AuditRunCancel,
		TargetType: "batch_job", TargetID: itoa64(job.ID), Detail: auditJSON(detail), IP: origin.IP,
	})
	return true, nil
}

// targetServesSurface is whether a workflow can actually serve a surface the run tools use (run or
// batch): the admin's policy lists the surface AND the app's capability allows it. An agent-chat app holds a
// conversation and never posts a report, so it can serve neither whatever the policy says; this is the
// server twin of the browser's surfaceSupportsMode and policyAllows (web/src/lib/batchUi.tsx).
func targetServesSurface(t BatchTarget, surface string) bool {
	if t.PluginSlug == difyPluginSlug && strings.Contains(difyTargetMode(t.Config), "agent") {
		return false
	}
	return AllowsSurface(t.Surfaces, surface)
}

// runTargetsFor is the workflow list the run dialog offers: a restricted OU only ever sees the
// workflows its allow-list grants, with the surfaces intersected — so the run form cannot offer
// something the submit gate would refuse (ADR 0022 R3). Unrestricted callers get the full list.
func (s *Server) runTargetsFor(user string) []BatchTarget {
	allowed := map[int64]string{}
	restricted := s.viewerScope(user) != nil
	if restricted {
		for _, g := range s.st.resolveGroupTargets(user) {
			allowed[g.TargetID] = g.Surfaces
		}
	}
	var out []BatchTarget
	for _, t := range s.st.ListTargets() {
		if restricted {
			sub, ok := allowed[t.ID]
			if !ok {
				continue
			}
			if sub != "" {
				t.Surfaces = intersectSurfaces(t.Surfaces, sub)
			}
		}
		out = append(out, t)
	}
	return out
}
