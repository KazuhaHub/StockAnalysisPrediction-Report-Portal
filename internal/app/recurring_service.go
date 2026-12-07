package app

import (
	"encoding/json"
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
// proved they may touch. The fire-guard stamp is not touched.
func (s *Server) updateRecurring(user string, existing RecurringTask, in recurringIn, origin runOrigin) *recurringErr {
	task, msg := s.validateRecurring(in, s.isAdmin(user))
	if msg != "" {
		return recurringFail(http.StatusBadRequest, msg)
	}
	task.ID = existing.ID
	task.CreatedBy = existing.CreatedBy
	if err := s.st.UpdateRecurringTask(task); err != nil {
		return recurringFail(http.StatusInternalServerError, err.Error())
	}
	s.auditSchedule(user, AuditScheduleUpdate, task, origin, nil)
	return nil
}

// setRecurringEnabled turns a task on or off.
func (s *Server) setRecurringEnabled(user string, task RecurringTask, enabled bool, origin runOrigin) *recurringErr {
	if err := s.st.SetRecurringEnabled(task.ID, enabled); err != nil {
		return recurringFail(http.StatusInternalServerError, err.Error())
	}
	task.Enabled = enabled
	action := AuditScheduleDisable
	if enabled {
		action = AuditScheduleEnable
	}
	s.auditSchedule(user, action, task, origin, nil)
	return nil
}

// runRecurringNow fires the task immediately, out of cadence, and returns the new job id. It does not
// touch last_fired, so the next scheduled fire is unaffected. A create failure is a 500 (a real internal
// error); a genuine no-op (missing target, empty template) is a 400.
func (s *Server) runRecurringNow(user string, task RecurringTask, origin runOrigin) (int64, *recurringErr) {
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

// deleteRecurring removes a task and its fire history.
func (s *Server) deleteRecurring(user string, task RecurringTask, origin runOrigin) *recurringErr {
	if err := s.st.DeleteRecurringTask(task.ID); err != nil {
		return recurringFail(http.StatusInternalServerError, err.Error())
	}
	s.auditSchedule(user, AuditScheduleDelete, task, origin, nil)
	return nil
}
