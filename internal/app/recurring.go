package app

import (
	"encoding/json"
	"log"
	"strconv"
	"time"
)

// Recurring-task scheduler (scheduled tasks; docs/adr/0018-recurring-tasks.md): the third always-on
// ticker (after scheduleLoop, ADR 0007, and cleanupLoop, ADR 0017). A recurring task is a
// time-triggered producer — on its daily/weekly/monthly cadence this loop creates an ordinary queued
// batch job from the task's saved rows template and hands it to the one run queue, which owns
// execution unchanged. It adds no concurrency gate: a fired task competes for a slot like any other
// run (ADR 0011).

// recurringLoop checks once a minute whether any enabled task's cadence is due. It runs for the
// process lifetime. Under continuous operation the 60s cadence bounds fire lateness; after an outage
// spanning the scheduled time, the same-day period still fires once (as late as the outage lasted),
// and a whole missed period is skipped, never backfilled.
func (s *Server) recurringLoop() {
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for range t.C {
		s.recurringTick()
	}
}

// A cadence fire is held to the owner's run quota (skipCadenceFireForQuota) and to nothing else a run
// submission checks. Closing builtin:recurring for an OU governs interactive access to the routes only (routes.go); it
// does not pause automation, so the tick below never consults app access and existing schedules keep
// running (TestRecurringTickIgnoresTheSwitch).
//
// recurringTick fires every enabled task whose cadence is due. It stamps the period BEFORE firing
// (MarkRecurringFired) so a crash or a slow fire can't let the ticker re-fire the same period.
func (s *Server) recurringTick() {
	now := time.Now()
	loc := s.panelLocation()
	for _, task := range s.st.EnabledRecurringTasks() {
		due, stamp := cadenceDue(task.Freq, task.AtTime, task.Weekday, task.Monthday, task.LastFired, now, loc)
		if !due {
			continue
		}
		// The owner's run quota is decided BEFORE the period is stamped, so a policy that cannot be read
		// (an error, not a refusal) leaves the period unstamped and the next tick retries it.
		over, err := s.cadenceQuotaVerdict(task)
		if err != nil {
			log.Printf("recurring task %d (%q): run quota not checked, retrying next tick: %v", task.ID, task.Name, err)
			continue
		}
		// Fail closed: last_fired is the SOLE idempotency guard, so only fire once the stamp is
		// durably recorded. If the write fails (a transient DB error), skip this period rather than
		// risk an unguarded duplicate paid run — the next tick retries, consistent with no-backfill.
		if err := s.st.MarkRecurringFired(task.ID, stamp); err != nil {
			log.Printf("recurring task %d (%q): stamping last_fired failed, not firing: %v", task.ID, task.Name, err)
			continue
		}
		if over != nil {
			s.recordCadenceSkip(task, over) // once: the stamp above is what stops a retry
			continue
		}
		s.fireRecurringTask(task)
	}
}

// cadenceQuotaVerdict applies the owner's run quota to a cadence fire (ADR 0018 amendment). A fire queues
// runs on the owner's behalf, so a non-administrator owner out of quota gets no job this period. It returns
// the refusal (nil when the fire may go ahead). Only the quota is checked: the run window, the active-run
// cap and the allow-list stay as they were for a cadence fire. An administrator owner, and an owner whose
// account no longer exists, are never refused (a gone owner fires as before). A policy that cannot be read
// is an error, not a refusal.
func (s *Server) cadenceQuotaVerdict(task RecurringTask) (*runSubmitErr, error) {
	if s.st.GetUser(task.CreatedBy) == nil || s.isAdmin(task.CreatedBy) {
		return nil, nil
	}
	if _, err := s.st.EffectiveGroupSettingsErr(task.CreatedBy); err != nil {
		return nil, err
	}
	return s.checkRunQuota(task.CreatedBy, len(decodeRecurringRows(task.Rows))), nil
}

// recordCadenceSkip records a period withheld for the run quota: one schedule.skip audit row and one log
// line. The caller has already stamped the period, so the task is not retried every tick and the next
// period fires normally.
func (s *Server) recordCadenceSkip(task RecurringTask, e *runSubmitErr) {
	rows := len(decodeRecurringRows(task.Rows))
	detail := map[string]any{
		"reason": e.Code, "name": task.Name, "target_id": task.TargetID, "owner": task.CreatedBy,
		"rows": rows, "freq": task.Freq, "at_time": task.AtTime, "via": "schedule",
	}
	for k, v := range e.Extra {
		detail[k] = v
	}
	if tg, ok := s.st.GetTarget(task.TargetID); ok {
		detail["target_name"] = tg.Name
	}
	// The portal itself is the actor (the system-origin convention); the row sits in the owner's OU.
	s.st.WriteAudit(AuditEntry{
		Actor: auditSystemActor, ActorOU: s.st.PrimaryGroupOf(task.CreatedBy), Action: AuditScheduleSkip,
		TargetType: "schedule", TargetID: itoa64(task.ID), Detail: auditJSON(detail),
	})
	log.Printf("recurring task %d (%q): skipped this period, owner %q is over the run quota", task.ID, task.Name, task.CreatedBy)
}

// fireRecurringTask creates one batch job from the task's template and records the fire. It is used
// by both the cadence tick and the manual "run now" action, so it does no cadence/period bookkeeping
// itself. Returns (0, nil) when there is genuinely nothing to run (empty template or a missing
// target — both logged-and-skipped, never a hard failure that would strand the loop) and
// (0, err) when the job could not be created (a real internal error the caller should surface).
func (s *Server) fireRecurringTask(task RecurringTask) (int64, error) {
	var rows []map[string]string
	if task.Rows != "" {
		json.Unmarshal([]byte(task.Rows), &rows)
	}
	if len(rows) == 0 {
		log.Printf("recurring task %d (%q): empty template, skipped", task.ID, task.Name)
		return 0, nil
	}
	if _, ok := s.st.GetTarget(task.TargetID); !ok {
		log.Printf("recurring task %d (%q): target %d missing, skipped", task.ID, task.Name, task.TargetID)
		return 0, nil
	}
	// Use the task's stored priority as-is: 'idle', 'urgent', or an explicit base number (all
	// admin-configured governance, ADR 0018 §4); a blank means "normal" → resolve the creator's
	// group-default base at fire time. This path never spends an urgent ticket — a recurring task's
	// priority is a standing config decision, not an ad-hoc escalation.
	priority := task.Priority
	if priority == "" {
		priority = strconv.Itoa(s.resolveBasePriority(task.CreatedBy))
	}
	conc := s.clampConcurrency(task.Concurrency)
	maxRetries := task.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	jobID, err := s.st.CreateBatchJobVia(RunViaSchedule, task.TargetID, conc, maxRetries, task.CreatedBy, rows, priority)
	if err != nil {
		log.Printf("recurring task %d (%q): create job failed: %v", task.ID, task.Name, err)
		return 0, err
	}
	s.st.InsertRecurringRun(task.ID, jobID)
	s.scheduleTick() // admit now if the budget allows, else it waits in the queue
	log.Printf("recurring task %d (%q): fired job %d (%d row(s), priority %s)", task.ID, task.Name, jobID, len(rows), priority)
	return jobID, nil
}
