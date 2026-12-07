package app

import (
	"encoding/json"
	"errors"
	"net/http"
)

// The scheduled-task operations as service functions. The browser's recurring handlers
// (recurring_api.go) and the MCP schedule tools (mcp_schedule_tools.go, ADR 0050) both call these, so
// validation, ownership, the store write and the audit row exist once and cannot drift apart between the
// two entrances.

// recurringErr is a refused or failed schedule operation. Status is the HTTP status the browser answers
// with; the MCP tools word it for a model from Msg.
type recurringErr struct {
	Status int
	Msg    string
	// Refusal is set when a run-now was refused by the rules a run submission meets (quota, run window,
	// active-run cap, allow-list); the browser answers with it exactly as the run dialog does.
	Refusal *runSubmitErr
}

func (e *recurringErr) Error() string { return e.Msg }

func recurringFail(status int, msg string) *recurringErr {
	return &recurringErr{Status: status, Msg: msg}
}

// recurringFor fetches a task the caller may touch: the owner, or an administrator. Someone else's task
// and an unknown id are the same answer (ok false), so ids do not leak existence.
func (s *Server) recurringFor(user string, id int64) (RecurringTask, bool) {
	task, ok := s.st.GetRecurringTask(id)
	if !ok || (!s.isAdmin(user) && task.CreatedBy != user) {
		return RecurringTask{}, false
	}
	return task, true
}

// decodeRecurringRows is a task's stored template as rows; a template that does not parse is empty.
func decodeRecurringRows(raw string) []map[string]string {
	var rows []map[string]string
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &rows)
	}
	return rows
}

// auditSchedule records one schedule change. The row names the task and what it runs, never the template
// rows themselves (an agent run carries a whole prompt; the schedule page shows the template). A change
// that came through an account credential names it, as the run rows do.
func (s *Server) auditSchedule(user, action string, task RecurringTask, origin runOrigin, extra map[string]any) {
	detail := map[string]any{
		"name": task.Name, "target_id": task.TargetID, "freq": task.Freq, "at_time": task.AtTime,
		"enabled": task.Enabled, "rows": len(decodeRecurringRows(task.Rows)), "owner": task.CreatedBy,
	}
	if tg, ok := s.st.GetTarget(task.TargetID); ok {
		detail["target_name"] = tg.Name
	}
	switch task.Freq {
	case "weekly":
		detail["weekday"] = task.Weekday
	case "monthly":
		detail["monthday"] = task.Monthday
	}
	if task.Priority != "" {
		detail["priority"] = task.Priority
	}
	for k, v := range extra {
		detail[k] = v
	}
	if origin.Via != "" {
		detail["via"] = origin.Via
		detail["token_id"] = origin.TokenID
	}
	s.st.WriteAudit(AuditEntry{
		Actor: user, ActorOU: s.st.PrimaryGroupOf(user), Action: action,
		TargetType: "schedule", TargetID: itoa64(task.ID), Detail: auditJSON(detail), IP: origin.IP,
	})
}

// createRecurring validates and stores a new task owned by user.
func (s *Server) createRecurring(user string, in recurringIn, origin runOrigin) (int64, *recurringErr) {
	task, msg := s.validateRecurring(in, s.isAdmin(user))
	if msg != "" {
		return 0, recurringFail(http.StatusBadRequest, msg)
	}
	task.CreatedBy = user
	id, err := s.st.CreateRecurringTask(task)
	if err != nil {
		return 0, recurringFail(http.StatusInternalServerError, err.Error())
	}
	task.ID = id
	s.auditSchedule(user, AuditScheduleCreate, task, origin, nil)
	return id, nil
}

// updateRecurring validates in and rewrites the editable fields of an existing task the caller already
// proved they may touch. The fire-guard stamp is not touched, and neither is the enabled flag by the
// field write: a change of it goes through setRecurringEnabled, and only when in differs from the task as
// the caller read it, so an edit cannot overwrite a toggle made in between. in.KeepPriority leaves the
// stored priority and base untouched (the caller did not mention priority); only an explicit priority is
// validated and applied.
func (s *Server) updateRecurring(user string, existing RecurringTask, in recurringIn, origin runOrigin) *recurringErr {
	task, msg := s.validateRecurring(in, s.isAdmin(user))
	if msg != "" {
		return recurringFail(http.StatusBadRequest, msg)
	}
	task.ID = existing.ID
	task.CreatedBy = existing.CreatedBy
	if in.KeepPriority {
		task.Priority = existing.Priority
	}
	task.Enabled = existing.Enabled
	// The toggle goes first: if it fails the caller gets that error and nothing has been saved, and a
	// failure is never reported after the fields were saved.
	if in.Enabled != existing.Enabled {
		if _, rerr := s.setRecurringEnabled(user, task, in.Enabled, origin); rerr != nil {
			return rerr
		}
		task.Enabled = in.Enabled
	}
	if err := s.st.UpdateRecurringFields(task); err != nil {
		if errors.Is(err, errRecurringNotFound) {
			return recurringFail(http.StatusNotFound, "task not found")
		}
		return recurringFail(http.StatusInternalServerError, err.Error())
	}
	s.auditSchedule(user, AuditScheduleUpdate, task, origin, nil)
	return nil
}

// scheduleTargetAllowed is whether the workflow is one the account may schedule now: the unit's allow-list
// for the scheduled-task surface applied, an agent-chat app excluded.
func (s *Server) scheduleTargetAllowed(user string, targetID int64) bool {
	for _, t := range s.runTargetsFor(user) {
		if t.ID == targetID && targetServesSurface(t, SurfaceRecurring) {
			return true
		}
	}
	return false
}

// setRecurringEnabled turns a task on or off. changed is false (and nothing is audited) when the task
// already had that state; a task that no longer exists is a 404 and is not audited.
func (s *Server) setRecurringEnabled(user string, task RecurringTask, enabled bool, origin runOrigin) (bool, *recurringErr) {
	// Resuming a task needs its workflow to still be on the caller's allowed list for the scheduled-task
	// surface (the list can have narrowed since it was made); pausing is always allowed.
	if enabled && !task.Enabled && !s.isAdmin(user) && !s.scheduleTargetAllowed(user, task.TargetID) {
		e := refuse(http.StatusForbidden, "", "this workflow is not available to your group")
		return false, &recurringErr{Status: e.Status, Msg: e.Msg, Refusal: e}
	}
	changed, err := s.st.SetRecurringEnabled(task.ID, enabled)
	if err != nil {
		if errors.Is(err, errRecurringNotFound) {
			return false, recurringFail(http.StatusNotFound, "task not found")
		}
		return false, recurringFail(http.StatusInternalServerError, err.Error())
	}
	if !changed {
		return false, nil
	}
	task.Enabled = enabled
	action := AuditScheduleDisable
	if enabled {
		action = AuditScheduleEnable
	}
	s.auditSchedule(user, action, task, origin, nil)
	return true, nil
}

// runRecurringNow fires the task immediately, out of cadence, and returns the new job id. It does not
// touch last_fired, so the next scheduled fire is unaffected. A non-administrator's run-now meets the
// refusals a run submission does (run window, active-run cap, workflow allow-list, run quota), because it
// queues a run on their behalf like any other; same-day reuse is deliberately left out, since a run-now is
// a deliberate re-run. The cadence's own fires (recurringTick) call fireRecurringTask directly and meet
// only the owner's run quota (skipCadenceFireForQuota). A create failure is a 500 (a real internal error); a genuine no-op (missing target,
// empty template) is a 400.
func (s *Server) runRecurringNow(user string, task RecurringTask, origin runOrigin) (int64, *recurringErr) {
	if !s.isAdmin(user) {
		e := s.checkRunGovernance(user, task.TargetID, SurfaceRecurring, "")
		if e == nil {
			e = s.checkRunQuota(user, len(decodeRecurringRows(task.Rows)))
		}
		if e != nil {
			return 0, &recurringErr{Status: e.Status, Msg: e.Msg, Refusal: e}
		}
	}
	jobID, err := s.fireRecurringTask(task)
	if err != nil {
		return 0, recurringFail(http.StatusInternalServerError, err.Error())
	}
	if jobID == 0 {
		return 0, recurringFail(http.StatusBadRequest, "nothing to run (missing target or empty template)")
	}
	s.auditSchedule(user, AuditScheduleRun, task, origin, map[string]any{"job_id": jobID})
	return jobID, nil
}

// deleteRecurring removes a task and its fire history; a task that no longer exists is a 404 and is not
// audited.
func (s *Server) deleteRecurring(user string, task RecurringTask, origin runOrigin) *recurringErr {
	if err := s.st.DeleteRecurringTask(task.ID); err != nil {
		if errors.Is(err, errRecurringNotFound) {
			return recurringFail(http.StatusNotFound, "task not found")
		}
		return recurringFail(http.StatusInternalServerError, err.Error())
	}
	s.auditSchedule(user, AuditScheduleDelete, task, origin, nil)
	return nil
}
