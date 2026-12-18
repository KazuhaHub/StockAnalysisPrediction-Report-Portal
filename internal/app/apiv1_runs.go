package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The run and schedule endpoints of /api/v1 (ADR 0054, section 4).
//
// None of them does any work of its own. Each calls the function the matching MCP tool calls, with the same
// input type, so the run window, the urgent-ticket, the active-run, the allow-list, the quota and the
// schedule rules cannot be missing from one surface. The request body is checked against the tool's own
// input schema before the function runs, which is the check the MCP SDK makes for a tool call, so a value
// the tool refuses is refused here with the same words.
//
// Only an account credential holds these scopes (a run needs an account), so a machine token is refused
// with insufficient_scope and a cookie session is not offered them: a state-changing request made with a
// cookie is a cross-site request waiting to happen, and this surface has never taken one.

// v1Caller is the MCP caller a machine API request stands for.
func (s *Server) v1Caller(r *http.Request, p *principal) *mcpCaller {
	return &mcpCaller{user: p.user, level: p.level, tokenID: p.tokenID, req: r, p: p, via: RunViaAPI}
}

// v1Result writes a tool's output as the machine API's envelope: the output's own fields, plus ok.
func v1Result(w http.ResponseWriter, status int, out any) {
	raw, err := json.Marshal(out)
	if err != nil {
		v1err(w, http.StatusInternalServerError, "encode_error", "the answer could not be encoded")
		return
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		m = map[string]any{"result": json.RawMessage(raw)}
	}
	m["ok"] = true
	writeJSONStatus(w, status, m)
}

var v1SchemaResolved sync.Map // *jsonschema.Schema -> *jsonschema.Resolved

// v1CheckBody validates an instance against a tool's input schema.
func v1CheckBody(w http.ResponseWriter, sc *jsonschema.Schema, instance map[string]any) bool {
	var resolved *jsonschema.Resolved
	if v, ok := v1SchemaResolved.Load(sc); ok {
		resolved = v.(*jsonschema.Resolved)
	} else {
		var err error
		if resolved, err = sc.Resolve(nil); err != nil {
			v1err(w, http.StatusInternalServerError, "schema_error", "the request could not be checked")
			return false
		}
		v1SchemaResolved.Store(sc, resolved)
	}
	if err := resolved.Validate(instance); err != nil {
		v1err(w, http.StatusBadRequest, "invalid_param", err.Error())
		return false
	}
	return true
}

// v1ReadBody reads a JSON object body, bounded.
func v1ReadBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		v1err(w, http.StatusBadRequest, "bad_json", "the request body could not be read")
		return nil, false
	}
	m := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &m); err != nil || m == nil {
			v1err(w, http.StatusBadRequest, "bad_json", "request body is not a valid JSON object")
			return nil, false
		}
	}
	return m, true
}

// v1Decode checks the instance against the schema and decodes it into dst.
func v1Decode(w http.ResponseWriter, sc *jsonschema.Schema, instance map[string]any, dst any) bool {
	if !v1CheckBody(w, sc, instance) {
		return false
	}
	raw, _ := json.Marshal(instance)
	if err := json.Unmarshal(raw, dst); err != nil {
		v1err(w, http.StatusBadRequest, "invalid_param", err.Error())
		return false
	}
	return true
}

// v1PathID reads the numeric {id} of a path. A value that is not a positive integer names nothing.
func v1PathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		v1err(w, http.StatusNotFound, "not_found", "not found")
		return 0, false
	}
	return id, true
}

// v1Tool is the whole body of an endpoint that wraps one tool function: authenticate with the scope, build
// the input, call, answer. The credential is checked first, so a caller with none is told so (401) before the
// request's own path or query is looked at; a handler that has input to check calls v1Need itself and then
// v1ToolAs.
func v1Tool[In, Out any](s *Server, w http.ResponseWriter, r *http.Request, scope string, status int, in In,
	handler func(*mcpCaller) mcp.ToolHandlerFor[In, Out]) {
	p, ok := s.v1Need(w, r, scope)
	if !ok {
		return
	}
	v1ToolAs(s, w, r, p, status, in, handler)
}

// v1ToolAs is v1Tool for a caller that is already authenticated.
func v1ToolAs[In, Out any](s *Server, w http.ResponseWriter, r *http.Request, p *principal, status int, in In,
	handler func(*mcpCaller) mcp.ToolHandlerFor[In, Out]) {
	_, out, err := handler(s.v1Caller(r, p))(context.Background(), nil, in)
	if err != nil {
		v1ServiceError(w, err)
		return
	}
	v1Result(w, status, out)
}

// ---------- runs ----------

// GET /api/v1/run-targets?surface= — the workflows the account may run. scope runs:read.
func (s *Server) v1RunTargets(w http.ResponseWriter, r *http.Request) {
	p, ok := s.v1Need(w, r, scopeRunsRead)
	if !ok {
		return
	}
	in := mcpListTargetsIn{Surface: r.URL.Query().Get("surface")}
	inst := map[string]any{}
	if in.Surface != "" {
		inst["surface"] = in.Surface
	}
	if !v1CheckBody(w, mcpListTargetsSchema(), inst) {
		return
	}
	v1ToolAs(s, w, r, p, http.StatusOK, in, s.mcpListRunTargets)
}

// POST /api/v1/runs — start a run. scope runs:write.
func (s *Server) v1StartRun(w http.ResponseWriter, r *http.Request) {
	p, ok := s.v1Need(w, r, scopeRunsWrite)
	if !ok {
		return
	}
	body, ok := v1ReadBody(w, r)
	if !ok {
		return
	}
	var in mcpStartRunIn
	if !v1Decode(w, mcpStartRunSchema(), body, &in) {
		return
	}
	_, out, err := s.mcpStartRun(s.v1Caller(r, p))(r.Context(), nil, in)
	if err != nil {
		v1ServiceError(w, err)
		return
	}
	status := http.StatusCreated
	if out.Reused {
		status = http.StatusOK // nothing was queued: today's identical analysis already exists
	}
	v1Result(w, status, out)
}

// GET /api/v1/runs?mine=1 — the account's own runs, newest first. scope runs:read.
func (s *Server) v1MyRuns(w http.ResponseWriter, r *http.Request) {
	p, ok := s.v1Need(w, r, scopeRunsRead)
	if !ok {
		return
	}
	q := r.URL.Query()
	inst := map[string]any{}
	for _, k := range []string{"limit", "offset"} {
		if v := q.Get(k); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				v1err(w, http.StatusBadRequest, "invalid_param", k+" must be an integer")
				return
			}
			inst[k] = n
		}
	}
	var in mcpListRunsIn
	if !v1Decode(w, mcpListRunsSchema(), inst, &in) {
		return
	}
	v1ToolAs(s, w, r, p, http.StatusOK, in, s.mcpListMyRuns)
}

// GET /api/v1/runs/{id} — one of the account's own runs. scope runs:read.
func (s *Server) v1GetRun(w http.ResponseWriter, r *http.Request) {
	p, ok := s.v1Need(w, r, scopeRunsRead)
	if !ok {
		return
	}
	id, ok := v1PathID(w, r)
	if !ok {
		return
	}
	v1ToolAs(s, w, r, p, http.StatusOK, mcpRunIDIn{ID: id}, s.mcpGetRun)
}

// POST /api/v1/runs/{id}/cancel — cancel one of the account's own runs. scope runs:write.
func (s *Server) v1CancelRun(w http.ResponseWriter, r *http.Request) {
	p, ok := s.v1Need(w, r, scopeRunsWrite)
	if !ok {
		return
	}
	id, ok := v1PathID(w, r)
	if !ok {
		return
	}
	v1ToolAs(s, w, r, p, http.StatusOK, mcpRunIDIn{ID: id}, s.mcpCancelRun)
}

// ---------- schedules ----------

// GET /api/v1/schedules — the account's scheduled tasks. scope schedules:read.
func (s *Server) v1ListSchedules(w http.ResponseWriter, r *http.Request) {
	v1Tool(s, w, r, scopeSchedulesRead, http.StatusOK, mcpNoIn{}, s.mcpListSchedules)
}

// GET /api/v1/schedules/{id} — one scheduled task with its template and recent fires. scope schedules:read.
func (s *Server) v1GetSchedule(w http.ResponseWriter, r *http.Request) {
	p, ok := s.v1Need(w, r, scopeSchedulesRead)
	if !ok {
		return
	}
	id, ok := v1PathID(w, r)
	if !ok {
		return
	}
	v1ToolAs(s, w, r, p, http.StatusOK, mcpScheduleIDIn{ID: id}, s.mcpGetSchedule)
}

// POST /api/v1/schedules — create a scheduled task. scope schedules:write.
func (s *Server) v1CreateSchedule(w http.ResponseWriter, r *http.Request) {
	p, ok := s.v1Need(w, r, scopeSchedulesWrite)
	if !ok {
		return
	}
	body, ok := v1ReadBody(w, r)
	if !ok {
		return
	}
	var in mcpScheduleCreateIn
	if !v1Decode(w, mcpScheduleCreateSchema(), body, &in) {
		return
	}
	_, out, err := s.mcpCreateSchedule(s.v1Caller(r, p))(r.Context(), nil, in)
	if err != nil {
		v1ServiceError(w, err)
		return
	}
	v1Result(w, http.StatusCreated, out)
}

// PATCH /api/v1/schedules/{id} — change a scheduled task. scope schedules:write.
func (s *Server) v1UpdateSchedule(w http.ResponseWriter, r *http.Request) {
	p, ok := s.v1Need(w, r, scopeSchedulesWrite)
	if !ok {
		return
	}
	id, ok := v1PathID(w, r)
	if !ok {
		return
	}
	body, ok := v1ReadBody(w, r)
	if !ok {
		return
	}
	var enabled *bool
	if v, has := body["enabled"]; has {
		b, isBool := v.(bool)
		if !isBool {
			v1err(w, http.StatusBadRequest, "invalid_param", "enabled must be true or false")
			return
		}
		enabled = &b
		delete(body, "enabled")
	}
	if _, has := body["id"]; has {
		v1err(w, http.StatusBadRequest, "invalid_param", "the schedule id is the path's, not the body's")
		return
	}
	c := s.v1Caller(r, p)
	var out mcpScheduleResult
	if len(body) > 0 {
		body["id"] = id
		var in mcpScheduleUpdateIn
		if !v1Decode(w, mcpScheduleUpdateSchema(), body, &in) {
			return
		}
		var err error
		if _, out, err = s.mcpUpdateSchedule(c)(r.Context(), nil, in); err != nil {
			v1ServiceError(w, err)
			return
		}
	} else if enabled == nil {
		v1err(w, http.StatusBadRequest, "missing_param", "give at least one field to change")
		return
	}
	if enabled != nil {
		var err error
		if _, out, err = s.mcpSetScheduleEnabled(c)(r.Context(), nil, mcpScheduleEnabledIn{ID: id, Enabled: *enabled}); err != nil {
			v1ServiceError(w, err)
			return
		}
	}
	v1Result(w, http.StatusOK, out)
}

// DELETE /api/v1/schedules/{id} — delete a scheduled task and its fire history. scope schedules:write.
func (s *Server) v1DeleteSchedule(w http.ResponseWriter, r *http.Request) {
	p, ok := s.v1Need(w, r, scopeSchedulesWrite)
	if !ok {
		return
	}
	id, ok := v1PathID(w, r)
	if !ok {
		return
	}
	v1ToolAs(s, w, r, p, http.StatusOK, mcpScheduleIDIn{ID: id}, s.mcpDeleteSchedule)
}

// POST /api/v1/schedules/{id}/run — queue the task's run now, outside its cadence. scope schedules:write.
func (s *Server) v1RunSchedule(w http.ResponseWriter, r *http.Request) {
	p, ok := s.v1Need(w, r, scopeSchedulesWrite)
	if !ok {
		return
	}
	id, ok := v1PathID(w, r)
	if !ok {
		return
	}
	v1ToolAs(s, w, r, p, http.StatusCreated, mcpScheduleIDIn{ID: id}, s.mcpRunScheduleNow)
}
