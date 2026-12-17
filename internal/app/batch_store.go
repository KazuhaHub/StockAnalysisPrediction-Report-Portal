package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/batch"
)

const maxBatchRows = 5000

// This file is the persistence layer for the batch-run feature: plugin/target/job/item
// CRUD that the app-layer run-level scheduler drives. See
// docs/adr/0011-run-level-scheduling.md (item-level scheduling; the batch package is now
// just the stateless per-run trigger).

// ---------- types ----------

type Plugin struct {
	ID                                int64
	Slug, Name, Version, Spec, Source string
	Enabled                           bool
	ImportedAt                        string
}

type BatchTarget struct {
	ID                                int64
	PluginSlug, Name, Config, Created string
	// Surfaces is the admin's allow-list of places this target may be offered, as a
	// comma-separated list of surfaceKind values. Empty means "every surface" — the
	// pre-existing behaviour, which is what every target created before this field had.
	//
	// This is policy, not capability: an agent-chat app can never produce a report, so it
	// stays out of 运行分析 regardless of what is ticked here. Effective visibility is
	// capability AND policy; see surfaceKind.
	Surfaces string
}

// surfaceKind enumerates the places a target can be offered. Each corresponds to a real
// selection UI; the run queue is not one — it lists jobs that already exist and never picks
// a target.
const (
	SurfaceRun       = "run"       // 运行分析 — one manual run
	SurfaceBatch     = "batch"     // 批量执行 — CSV fan-out
	SurfaceRecurring = "recurring" // 计划任务 — scheduled
	SurfaceChat      = "chat"      // 助手 — conversational
)

// TargetSurfaces returns the surfaces a target is allowed on. An empty column means all of
// them, so targets predating the setting keep working untouched.
func TargetSurfaces(surfaces string) []string {
	all := []string{SurfaceRun, SurfaceBatch, SurfaceRecurring, SurfaceChat}
	trimmed := strings.TrimSpace(surfaces)
	if trimmed == "" {
		return all
	}
	valid := map[string]bool{}
	for _, s := range all {
		valid[s] = true
	}
	var out []string
	for _, part := range strings.Split(trimmed, ",") {
		part = strings.TrimSpace(part)
		if valid[part] {
			out = append(out, part)
		}
	}
	return out
}

// AllowsSurface reports whether policy permits this target on the given surface. It says
// nothing about capability — the caller still applies that (an agent app cannot run).
func AllowsSurface(surfaces, surface string) bool {
	for _, s := range TargetSurfaces(surfaces) {
		if s == surface {
			return true
		}
	}
	return false
}

type BatchJob struct {
	ID, TargetID                                int64
	Status                                      string
	Priority                                    string // queue priority level (see docs/adr/0004-run-queue.md)
	Concurrency, MaxRetries                     int
	Total, Succeeded, Partial, Failed           int
	CreatedBy, CreatedAt, StartedAt, FinishedAt string
	RunAt                                       string // one-shot scheduled start (ADR 0007); "" = run ASAP
	RunPreset                                   string // JSON preset-window snapshot (ADR 0014); "" = none
	Via                                         string // how the run was started (run_via.go); "" = not recorded
	runningItems, liveItems                     int    // scheduler snapshot; populated by SchedulableJobs
}

type BatchItem struct {
	ID, JobID             int64
	RowIndex              int
	Inputs                string
	Status                string
	Attempts              int
	RunID, ConvID, TaskID string // Dify handles, for tracing + manual reconcile + the details view
	Error                 string
	StartedAt, FinishedAt string
}

// itemStatus maps a normalised Outcome to the terminal item status vocabulary.
func itemStatus(o batch.Outcome) string {
	switch o {
	case batch.Ok:
		return "succeeded"
	case batch.Partial:
		return "partial"
	case batch.Untracked:
		return "untracked"
	default:
		return "failed"
	}
}

// ---------- job/item persistence (driven by the run-level scheduler, ADR 0011) ----------

func (s *Store) QueuedItems(jobID int64) ([]batch.Item, error) {
	rows, err := s.query(`SELECT id,row_index,inputs FROM batch_items WHERE job_id=? AND status='queued' ORDER BY row_index`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []batch.Item
	for rows.Next() {
		var it batch.Item
		var inputs sql.NullString
		if err := rows.Scan(&it.ID, &it.RowIndex, &inputs); err != nil {
			return nil, err
		}
		it.Inputs = map[string]string{}
		if inputs.Valid && inputs.String != "" {
			json.Unmarshal([]byte(inputs.String), &it.Inputs)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// QueuedItemWindows returns, for every job still queued or running, the first
// max(concurrency,1) queued rows in row order, keyed by job id, in a single query. That is the
// most rows the run-level scheduler can take from one job (its producer window), so it is
// exactly what QueuedItems(jobID) would yield for the scheduler's purposes, without one round
// trip per job.
func (s *Store) QueuedItemWindows() (map[int64][]batch.Item, error) {
	// The window is chosen over (id, job_id, row_index) only; the wide inputs column is joined
	// back for the surviving rows, so it is never carried through the sort.
	rows, err := s.query(`SELECT i.id, t.job_id, i.row_index, i.inputs FROM (
			SELECT x.id AS id, x.job_id AS job_id,
				ROW_NUMBER() OVER (PARTITION BY x.job_id ORDER BY x.row_index, x.id) AS rn,
				CASE WHEN b.concurrency < 1 THEN 1 ELSE b.concurrency END AS win
			FROM batch_items x JOIN batch_jobs b ON b.id=x.job_id
			WHERE x.status='queued' AND b.status IN ('queued','running')
		) t JOIN batch_items i ON i.id=t.id
		WHERE t.rn <= t.win ORDER BY t.job_id, t.rn`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]batch.Item{}
	for rows.Next() {
		var it batch.Item
		var jobID int64
		var inputs sql.NullString
		if err := rows.Scan(&it.ID, &jobID, &it.RowIndex, &inputs); err != nil {
			return nil, err
		}
		it.Inputs = map[string]string{}
		if inputs.Valid && inputs.String != "" {
			json.Unmarshal([]byte(inputs.String), &it.Inputs)
		}
		out[jobID] = append(out[jobID], it)
	}
	return out, rows.Err()
}

func (s *Store) FinishItem(id int64, st batch.Outcome, attempts int, runID, detail string) error {
	// run_id is written only when non-empty so a finish that carries no id (e.g. a pure-chat run
	// whose result has no workflow run id) never wipes the id already persisted mid-stream.
	_, err := s.exec("UPDATE batch_items SET status=?, attempts=?, run_id=CASE WHEN ?<>'' THEN ? ELSE run_id END, error=?, finished_at=? WHERE id=?",
		itemStatus(st), attempts, runID, runID, detail, nowStr(), id)
	return err
}

// SaveItemDifyRef persists the Dify handles (run / conversation / task id) for an in-flight run the
// moment they stream in, so a crash or restart can reconcile the run by id instead of re-running it
// (the restart-durable half of reconcile-not-retry, ADR 0015). Each id is written only when
// non-empty, so a later event that lacks one never clobbers an already-captured value.
func (s *Store) SaveItemDifyRef(itemID int64, runID, convID, taskID string) error {
	_, err := s.exec(`UPDATE batch_items SET
		run_id=CASE WHEN ?<>'' THEN ? ELSE run_id END,
		conversation_id=CASE WHEN ?<>'' THEN ? ELSE conversation_id END,
		task_id=CASE WHEN ?<>'' THEN ? ELSE task_id END
		WHERE id=?`, runID, runID, convID, convID, taskID, taskID, itemID)
	return err
}

// MarkItemDifyStarted stamps dify_started_at the instant the Dify stream opens (2xx), BEFORE any id
// is emitted — the persisted "this run reached Dify and started" signal. Written once (guarded on an
// empty value) so a later call never overwrites the first-contact time. On a crash before any id is
// captured this is the only evidence the run started, letting resume tell a started run (→ untracked,
// never re-run) from one that never reached Dify (→ safe to re-run).
func (s *Store) MarkItemDifyStarted(itemID int64) error {
	_, err := s.exec(`UPDATE batch_items SET dify_started_at=?
		WHERE id=? AND COALESCE(dify_started_at,'')=''`, nowStr(), itemID)
	return err
}

func (s *Store) FinishJob(jobID int64, cancelled bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	e := migExec{s: s, ex: tx}
	var total, ok, partial, failed int
	if err := e.queryRow(`SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN status='succeeded' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='partial'   THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='failed'    THEN 1 ELSE 0 END),0)
		FROM batch_items WHERE job_id=?`, jobID).Scan(&total, &ok, &partial, &failed); err != nil {
		return err
	}
	status := "finished"
	if cancelled {
		status = "cancelled"
	}
	_, err = e.exec(`UPDATE batch_jobs SET status=?, total=?, succeeded=?, partial=?, failed=?, finished_at=? WHERE id=?`,
		status, total, ok, partial, failed, nowStr(), jobID)
	if err != nil {
		return err
	}
	j, err := scanBatchJob(e.queryRow(`SELECT `+batchJobCols+` `+batchJobFrom+` WHERE b.id=?`, jobID).Scan)
	if err != nil {
		return err
	}
	if err := recordJobNotificationOccurrence(e, j); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------- crash recovery ----------

// ResetInFlightItems requeues crash-orphaned 'running' items that show NO evidence of ever reaching
// Dify — no run/conversation/task id AND no dify_started_at stamp — so a resumed job re-triggers
// them from scratch. Re-running is data-idempotent (report ingest upserts on identity) though NOT
// cost-idempotent (a re-run still burns tokens), so this bucket is deliberately the narrowest: only
// rows that never opened a stream. Everything that shows it started is handled without a re-run —
// a run/conversation id → RECONCILE (ResumableInFlightItems); a task_id or a dify_started_at stamp
// with no reconcilable id → mark untracked (StartedUnreconcilableItems). So a started/charged run
// is never duplicated.
func (s *Store) ResetInFlightItems() error {
	_, err := s.exec(`UPDATE batch_items SET status='queued'
		WHERE status='running' AND COALESCE(run_id,'')='' AND COALESCE(conversation_id,'')=''
		AND COALESCE(task_id,'')='' AND COALESCE(dify_started_at,'')=''`)
	return err
}

// ResumeRef is a crash-orphaned in-flight run recovered on resume: it carries whatever Dify ids
// were persisted before the crash (run/conversation id for a reconcilable run; task id for a run
// that started but left nothing to reconcile with).
type ResumeRef struct {
	ItemID, JobID int64
	RunID, ConvID string
	TaskID        string
}

// ResumableInFlightItems returns the 'running' items that carry a reconcilable Dify handle — the
// runs resumeBatchJobs settles by reconciling their true outcome instead of re-running them.
func (s *Store) ResumableInFlightItems() []ResumeRef {
	rows, err := s.query(`SELECT id, job_id, COALESCE(run_id,''), COALESCE(conversation_id,'')
		FROM batch_items WHERE status='running'
		AND (COALESCE(run_id,'')<>'' OR COALESCE(conversation_id,'')<>'')`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []ResumeRef
	for rows.Next() {
		var r ResumeRef
		if rows.Scan(&r.ItemID, &r.JobID, &r.RunID, &r.ConvID) == nil {
			out = append(out, r)
		}
	}
	return out
}

// StartedUnreconcilableItems returns 'running' items that show the run STARTED on Dify — it captured
// a task_id, or the stream opened (dify_started_at stamped) — but left NO reconcilable id (no run or
// conversation id). Dify has no get-by-task_id and the stream never yielded an id, so there is
// nothing to poll: resumeBatchJobs marks these UNTRACKED and never re-runs them (mirroring the
// in-process guard in dify_provider.go), so a started/charged run is not duplicated.
func (s *Store) StartedUnreconcilableItems() []ResumeRef {
	rows, err := s.query(`SELECT id, job_id, COALESCE(task_id,'')
		FROM batch_items WHERE status='running'
		AND COALESCE(run_id,'')='' AND COALESCE(conversation_id,'')=''
		AND (COALESCE(task_id,'')<>'' OR COALESCE(dify_started_at,'')<>'')`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []ResumeRef
	for rows.Next() {
		var r ResumeRef
		if rows.Scan(&r.ItemID, &r.JobID, &r.TaskID) == nil {
			out = append(out, r)
		}
	}
	return out
}

// ItemReconcileRef returns one item's persisted Dify handle and current status — the input to a
// manual reconcile (settle the row by its true outcome without re-running). ok=false if absent.
func (s *Store) ItemReconcileRef(itemID int64) (ref ResumeRef, status string, ok bool) {
	var runID, convID, st sql.NullString
	if err := s.queryRow(`SELECT job_id, COALESCE(run_id,''), COALESCE(conversation_id,''), status
		FROM batch_items WHERE id=?`, itemID).Scan(&ref.JobID, &runID, &convID, &st); err != nil {
		return ResumeRef{}, "", false
	}
	ref.ItemID = itemID
	ref.RunID, ref.ConvID, status = runID.String, convID.String, st.String
	return ref, status, true
}

// ResumableJobIDs lists jobs that were mid-flight when the server stopped.
func (s *Store) ResumableJobIDs() []int64 {
	rows, err := s.query("SELECT id FROM batch_jobs WHERE status IN ('running','cancelling') ORDER BY id")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		out = append(out, id)
	}
	return out
}

// CancellingJobIDs lists jobs mid-cancel (status 'cancelling'), so the scheduler can
// finalize any whose in-flight runs have all drained. SchedulableJobs deliberately
// excludes them (a cancelling job admits no new runs), so the backstop sweeps them here
// — otherwise a job cancelled while it had no in-flight run would strand (ADR 0011).
func (s *Store) CancellingJobIDs() []int64 {
	rows, err := s.query("SELECT id FROM batch_jobs WHERE status='cancelling' ORDER BY id")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		out = append(out, id)
	}
	return out
}

// ---------- jobs ----------

// CreateBatchJob inserts a queued job (status 'queued', no started_at yet) with the
// given priority and its items. The scheduler admits it to 'running' later, subject
// to the global budget (see docs/adr/0004-run-queue.md).
func (s *Store) CreateBatchJob(targetID int64, concurrency, maxRetries int, createdBy string, rows []map[string]string, priority string, notify ...bool) (int64, error) {
	return s.CreateBatchJobVia("", targetID, concurrency, maxRetries, createdBy, rows, priority, notify...)
}

// CreateBatchJobVia is CreateBatchJob recording how the run was started (one of runVias). Every
// submission entry point uses it; "" stores NULL, the value of a job whose origin is not known.
func (s *Store) CreateBatchJobVia(via string, targetID int64, concurrency, maxRetries int, createdBy string, rows []map[string]string, priority string, notify ...bool) (int64, error) {
	if len(rows) == 0 {
		return 0, fmt.Errorf("batch job has no rows")
	}
	if len(rows) > maxBatchRows {
		return 0, fmt.Errorf("too many batch rows: %d (max %d)", len(rows), maxBatchRows)
	}
	if priority == "" {
		priority = "normal"
	}
	now := nowStr()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	jobSQL := `INSERT INTO batch_jobs(target_id,status,concurrency,max_retries,total,created_by,created_at,started_at,priority,via)
		VALUES(?,?,?,?,?,?,?,?,?,?)`
	ownerGeneration, err := jobNotificationOwnerGeneration(migExec{s: s, ex: tx}, createdBy)
	if err != nil {
		return 0, err
	}
	args := []any{targetID, "queued", concurrency, maxRetries, len(rows), createdBy, now, "", priority, nullIfEmpty(via)}
	var jobID int64
	if s.driver == "postgres" {
		err = tx.QueryRow(s.bind(jobSQL+" RETURNING id"), args...).Scan(&jobID)
	} else {
		var res sql.Result
		res, err = tx.Exec(s.bind(jobSQL), args...)
		if err == nil {
			jobID, err = res.LastInsertId()
		}
	}
	if err != nil {
		return 0, err
	}
	stmt, err := tx.Prepare(s.bind(`INSERT INTO batch_items(job_id,row_index,inputs,status) VALUES(?,?,?,'queued')`))
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for i, row := range rows {
		b, _ := json.Marshal(row)
		if _, err := stmt.Exec(jobID, i, string(b)); err != nil {
			return 0, err
		}
	}
	if len(notify) > 0 && notify[0] {
		if _, err := tx.Exec(s.bind(`INSERT INTO job_notification_intents(job_id,username,created_at) VALUES(?,?,?)`), jobID, createdBy, time.Now().UTC().UnixMilli()); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(s.bind(`INSERT INTO notification_source_cycles(source_key,occurrence_id,signature) VALUES(?,?,?) ON CONFLICT(source_key) DO UPDATE SET generation=notification_source_cycles.generation+1,occurrence_id=excluded.occurrence_id,signature=excluded.signature`), "job:"+itoa64(jobID), randToken(), strconv.FormatInt(ownerGeneration, 10)); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return jobID, nil
}

// QueuedJobs lists jobs waiting to be admitted (status 'queued'), with their priority,
// submitter, and enqueue time (created_at), for the scheduler and the queue view. The
// submitter feeds the fair-share factor (docs/adr/0008-multifactor-priority.md).
func (s *Store) QueuedJobs() []BatchJob {
	rows, err := s.readQuery(`SELECT b.id, b.priority, COALESCE(b.created_by,''), b.created_at, b.run_at, b.run_preset
		FROM batch_jobs b
		WHERE b.status='queued' ORDER BY b.id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []BatchJob
	for rows.Next() {
		var j BatchJob
		var priority, createdBy, createdAt, runAt, runPreset sql.NullString
		rows.Scan(&j.ID, &priority, &createdBy, &createdAt, &runAt, &runPreset)
		j.Status, j.Priority, j.CreatedBy, j.CreatedAt, j.RunAt, j.RunPreset = "queued", priority.String, createdBy.String, createdAt.String, runAt.String, runPreset.String
		out = append(out, j)
	}
	return out
}

// JobActivity is one run's (submitter, created_at) — the raw input to the fair-share
// factor. created_at is the stored local "2006-01-02 15:04:05" string; the caller
// parses and time-decays it (docs/adr/0008-multifactor-priority.md).
type JobActivity struct {
	User, CreatedAt string
}

// RecentJobActivity returns every batch job created at or after `since` (a stored
// "2006-01-02 15:04:05" timestamp), for the fair-share usage tally. The string bound
// sorts correctly because the timestamp format is zero-padded and lexicographic.
func (s *Store) RecentJobActivity(since string) []JobActivity {
	rows, err := s.readQuery(`SELECT COALESCE(created_by,''), COALESCE(created_at,'')
		FROM batch_jobs WHERE created_at>=? ORDER BY created_at`, since)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []JobActivity
	for rows.Next() {
		var a JobActivity
		if rows.Scan(&a.User, &a.CreatedAt) == nil {
			out = append(out, a)
		}
	}
	return out
}

// RunningJobCount returns how many jobs are currently admitted (status 'running'
// or 'cancelling') — the in-flight count the scheduler weighs against the budget.
// A non-empty owner restricts the count to that creator's jobs.
func (s *Store) RunningJobCount(owner string) int {
	var n int
	if owner != "" {
		s.queryRow("SELECT COUNT(*) FROM batch_jobs WHERE status IN ('running','cancelling') AND created_by=?", owner).Scan(&n)
		return n
	}
	s.queryRow("SELECT COUNT(*) FROM batch_jobs WHERE status IN ('running','cancelling')").Scan(&n)
	return n
}

// RunningItemCount returns how many individual rows are executing right now (item
// status 'running') across all jobs — the true count of concurrent runs the global
// run gate caps. This is what "N running at once" means to the user, whereas
// RunningJobCount counts whole jobs (a batch can hold several running rows).
// A non-empty owner restricts the count to rows of that creator's jobs.
func (s *Store) RunningItemCount(owner string) int {
	var n int
	if owner != "" {
		s.queryRow("SELECT COUNT(*) FROM batch_items i JOIN batch_jobs b ON b.id=i.job_id WHERE i.status='running' AND b.created_by=?", owner).Scan(&n)
		return n
	}
	s.queryRow("SELECT COUNT(*) FROM batch_items WHERE status='running'").Scan(&n)
	return n
}

// MarkJobRunning atomically flips a job from 'queued' to 'running' (stamping
// started_at). It returns true only for the caller that won the transition, so two
// concurrent scheduler ticks can never launch the same job twice.
func (s *Store) MarkJobRunning(jobID int64) bool {
	res, err := s.exec("UPDATE batch_jobs SET status='running', started_at=? WHERE id=? AND status='queued'", nowStr(), jobID)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// MarkItemRunning atomically flips ONE item (run) from 'queued' to 'running' (stamping
// started_at). It returns true only for the caller that won the transition — the per-run
// admission gate (ADR 0011): the winner takes one of the budget's concurrency slots, and
// two scheduler ticks can never dispatch the same run twice.
func (s *Store) MarkItemRunning(itemID int64) bool {
	res, err := s.exec("UPDATE batch_items SET status='running', started_at=? WHERE id=? AND status='queued'", nowStr(), itemID)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// SchedulableJobs lists jobs the run-level scheduler may draw runs from: those still
// queued or already running (a running job keeps contributing rows as earlier ones
// finish). Each carries its target, status, queue priority, producer window
// (concurrency), retry budget, submitter, enqueue time, and one-shot run_at —
// everything itemCandidates and the provider need. Cancelling/cancelled/finished jobs
// are excluded. See docs/adr/0011-run-level-scheduling.md.
func (s *Store) SchedulableJobs() []BatchJob {
	rows, err := s.query(`SELECT b.id, b.target_id, b.status, b.priority,
		b.concurrency, b.max_retries, COALESCE(b.created_by,''), b.created_at, b.run_at, b.run_preset,
		(SELECT COUNT(*) FROM batch_items i WHERE i.job_id=b.id AND i.status='running'),
		(SELECT COUNT(*) FROM batch_items i WHERE i.job_id=b.id AND i.status IN ('queued','running'))
		FROM batch_jobs b
		WHERE b.status IN ('queued','running') ORDER BY b.id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []BatchJob
	for rows.Next() {
		var j BatchJob
		var priority, createdBy, createdAt, runAt, runPreset sql.NullString
		if err := rows.Scan(&j.ID, &j.TargetID, &j.Status, &priority, &j.Concurrency, &j.MaxRetries, &createdBy, &createdAt, &runAt, &runPreset, &j.runningItems, &j.liveItems); err != nil {
			continue
		}
		j.Priority, j.CreatedBy, j.CreatedAt, j.RunAt, j.RunPreset = priority.String, createdBy.String, createdAt.String, runAt.String, runPreset.String
		out = append(out, j)
	}
	return out
}

// SetJobPriority changes a job's queue priority (the re-prioritise / jump-the-queue action).
// A no-op if the job no longer exists.
func (s *Store) SetJobPriority(jobID int64, priority string) error {
	_, err := s.exec(`UPDATE batch_jobs SET priority=? WHERE id=?`, priority, jobID)
	return err
}

// ScheduleJob sets a one-shot future start time (scheduled run, ADR 0007). run_at uses the
// same "2006-01-02 15:04:05" local basis as created_at; queuedItems() hides the job until
// run_at passes. An empty run_at clears the schedule (run now).
func (s *Store) ScheduleJob(jobID int64, runAt string) error {
	if runAt == "" {
		return s.ClearSchedule(jobID)
	}
	_, err := s.exec(`UPDATE batch_jobs SET run_at=? WHERE id=?`, runAt, jobID)
	return err
}

// ClearSchedule drops a job's scheduled start (run_at back to the ” run-ASAP sentinel),
// making it eligible on the next tick.
func (s *Store) ClearSchedule(jobID int64) error {
	_, err := s.exec("UPDATE batch_jobs SET run_at='' WHERE id=?", jobID)
	return err
}

// SetJobWindow attaches a preset low-peak window to a job: run_at = the occurrence start (the
// job stays hidden until it opens) and run_preset = the JSON snapshot (rule + on_overrun +
// until). Rolling the window forward (on_overrun 'next') calls this again with the recomputed
// values. See docs/adr/0014-idle-lane-and-preset-windows.md.
func (s *Store) SetJobWindow(jobID int64, runAt, runPreset string) error {
	_, err := s.exec("UPDATE batch_jobs SET run_at=?, run_preset=? WHERE id=?", runAt, runPreset, jobID)
	return err
}

// ClearJobWindow drops both the schedule and the preset window (on_overrun 'continue': the run
// becomes a normal ASAP job once its window has closed without it starting).
func (s *Store) ClearJobWindow(jobID int64) error {
	_, err := s.exec("UPDATE batch_jobs SET run_at='', run_preset='' WHERE id=?", jobID)
	return err
}

// ExpireJob marks a still-queued preset job terminal 'expired' (on_overrun 'cancel': its window
// closed before it ever started). Guarded on status='queued' so it never touches a run that
// began inside the window.
func (s *Store) ExpireJob(jobID int64) error {
	_, err := s.exec("UPDATE batch_jobs SET status='expired', finished_at=? WHERE id=? AND status='queued'", nowStr(), jobID)
	return err
}

// QueuedPresetJobs lists still-queued jobs that carry a preset window, for the scheduler's
// overrun sweep (has the window closed before this run started?). Only queued jobs matter — a
// running job already opened its window; a finished/expired one is done.
func (s *Store) QueuedPresetJobs() []BatchJob {
	rows, err := s.query(`SELECT id, COALESCE(run_at,''), COALESCE(run_preset,'')
		FROM batch_jobs WHERE status='queued' AND COALESCE(run_preset,'')<>'' ORDER BY id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []BatchJob
	for rows.Next() {
		j := BatchJob{Status: "queued"}
		if rows.Scan(&j.ID, &j.RunAt, &j.RunPreset) == nil {
			out = append(out, j)
		}
	}
	return out
}

// DeleteBatchJob removes a job and its item rows. Intended for terminal jobs
// (finished/cancelled); callers gate on status so a running job is cancelled first. The
// job's priority/run_at are columns on batch_jobs now, so they vanish with the row.
func (s *Store) DeleteBatchJob(jobID int64) error {
	// One transaction, children first: without it a failed item-delete followed by a succeeded
	// job-delete would strand orphan batch_items (no FK cascade) that keep inflating usage stats.
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := clearJobNotificationEvidence(migExec{s: s, ex: tx}, "id=?", jobID); err != nil {
		return err
	}
	if _, err := tx.Exec(s.bind("DELETE FROM batch_items WHERE job_id=?"), jobID); err != nil {
		tx.Rollback()
		return err
	}
	if _, err := tx.Exec(s.bind("DELETE FROM batch_jobs WHERE id=?"), jobID); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// DeleteFinishedJobs removes every terminal (finished / cancelled) job and its rows,
// returning how many jobs were cleared. Active jobs (queued/running/cancelling) are
// left untouched.
func (s *Store) DeleteFinishedJobs() int {
	rows, err := s.query("SELECT id FROM batch_jobs WHERE status IN ('finished','cancelled')")
	if err != nil {
		return 0
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		s.DeleteBatchJob(id)
	}
	return len(ids)
}

// CancelBatchJob cancels a job. A still-queued job is cancelled outright (nothing
// is dispatching it); a running job is asked to stop and its workers observe the
// 'cancelling' status via Cancelled().
func (s *Store) CancelBatchJob(jobID int64) error {
	_, err := s.CancelBatchJobChanged(jobID)
	return err
}

// CancelBatchJobChanged is CancelBatchJob that also says whether this call moved the job: false when it
// had already finished or was already being cancelled, so a caller can skip the audit row and not claim
// a cancellation it did not make.
func (s *Store) CancelBatchJobChanged(jobID int64) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	e := migExec{s: s, ex: tx}
	res, err := e.exec("UPDATE batch_jobs SET status='cancelled', finished_at=? WHERE id=? AND status='queued'", nowStr(), jobID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	changed := n == 1
	if changed {
		j, err := scanBatchJob(e.queryRow(`SELECT `+batchJobCols+` `+batchJobFrom+` WHERE b.id=?`, jobID).Scan)
		if err != nil {
			return false, err
		}
		if err := recordJobNotificationOccurrence(e, j); err != nil {
			return false, err
		}
	} else {
		res, err := e.exec("UPDATE batch_jobs SET status='cancelling' WHERE id=? AND status='running'", jobID)
		if err != nil {
			return false, err
		}
		m, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		changed = m == 1
	}
	return changed, tx.Commit()
}

// RequeueItems moves finished items of the given statuses back to queued and marks
// the job running again, so the engine can resume just those rows. Defaults to
// 'failed' when no statuses are given.
func (s *Store) RequeueItems(jobID int64, statuses ...string) (int, error) {
	if len(statuses) == 0 {
		statuses = []string{"failed"}
	}
	ph := strings.TrimRight(strings.Repeat("?,", len(statuses)), ",")
	args := []any{jobID}
	for _, st := range statuses {
		args = append(args, st)
	}
	// One transaction: flipping items to 'queued' but failing to flip the parent job back to
	// 'queued' would leave requeued items under a terminal job that the scheduler never re-admits.
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	res, err := tx.Exec(s.bind("UPDATE batch_items SET status='queued', error='', run_id='', conversation_id='', task_id='', started_at='', finished_at='' WHERE job_id=? AND status IN ("+ph+")"), args...)
	if err != nil {
		tx.Rollback()
		return 0, err
	}
	n, _ := res.RowsAffected()
	// Re-enter the queue (status 'queued'); the scheduler re-admits it by priority.
	if _, err := tx.Exec(s.bind("UPDATE batch_jobs SET status='queued', finished_at='' WHERE id=?"), jobID); err != nil {
		tx.Rollback()
		return 0, err
	}
	if _, err := tx.Exec(s.bind(`UPDATE notification_source_cycles SET generation=generation+1,occurrence_id=? WHERE source_key=?`), randToken(), "job:"+itoa64(jobID)); err != nil {
		tx.Rollback()
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

// batchJobCols is the shared SELECT list for a job row. priority and run_at are columns
// on batch_jobs now (folded from job_queue / job_schedule, ADR 0013).
const batchJobCols = `b.id,b.target_id,b.status,b.priority,b.concurrency,b.max_retries,
	b.total,b.succeeded,b.partial,b.failed,b.created_by,b.created_at,b.started_at,b.finished_at,b.run_at,b.run_preset,b.via`

// batchJobFrom is the shared FROM clause.
const batchJobFrom = `FROM batch_jobs b`

func scanBatchJob(scan func(...any) error) (BatchJob, error) {
	var j BatchJob
	var priority, createdBy, createdAt, startedAt, finishedAt, status, runAt, runPreset, via sql.NullString
	if err := scan(&j.ID, &j.TargetID, &status, &priority, &j.Concurrency, &j.MaxRetries,
		&j.Total, &j.Succeeded, &j.Partial, &j.Failed, &createdBy, &createdAt, &startedAt, &finishedAt, &runAt, &runPreset, &via); err != nil {
		return BatchJob{}, err
	}
	j.Via = via.String
	j.Status, j.Priority, j.CreatedBy, j.CreatedAt, j.StartedAt, j.FinishedAt, j.RunAt, j.RunPreset =
		status.String, priority.String, createdBy.String, createdAt.String, startedAt.String, finishedAt.String, runAt.String, runPreset.String
	return j, nil
}

func (s *Store) GetBatchJob(id int64) (BatchJob, bool) {
	j, err := scanBatchJob(s.queryRow(`SELECT `+batchJobCols+` `+batchJobFrom+` WHERE b.id=?`, id).Scan)
	if err != nil {
		return BatchJob{}, false
	}
	return j, true
}

// queryBatchJobs runs a SELECT of the shared job columns with the given WHERE/ORDER/LIMIT tail.
func (s *Store) queryBatchJobs(tail string, args ...any) []BatchJob {
	rows, err := s.query(`SELECT `+batchJobCols+` `+batchJobFrom+` `+tail, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []BatchJob
	for rows.Next() {
		j, err := scanBatchJob(rows.Scan)
		if err != nil {
			continue
		}
		out = append(out, j)
	}
	if rows.Err() != nil {
		return nil
	}
	return out
}

// ListQueueJobs returns the jobs the queue console shows: EVERY active job (queued / running /
// cancelling — always few, so a pending or in-flight job is never hidden behind the limit) plus the
// most recent termLimit terminal jobs (finished / cancelled / expired — the unbounded history),
// newest-first, and the total job count. This bounds the 3s poll to O(active + termLimit) instead of
// serializing the whole job history + every job's first-input blob on the single SQLite connection.
// The console's search box reaches the whole queue through here rather than filtering what it was
// sent. It has to: the list now carries a PREVIEW of each job's inputs, so a client-side filter
// would quietly stop matching anything past the first line of a prompt — and it never covered more
// than the fetched page anyway, which made "no results" ambiguous between "nothing matches" and
// "nothing matches on this page".
//
// Matched against the workflow's name, the submitter, and the full inputs of the job's first row.
func (s *Store) queueSearchClause(q string) (string, []any) {
	q = strings.TrimSpace(q)
	if q == "" {
		return "", nil
	}
	like := "%" + strings.ToLower(q) + "%"
	// EXISTS rather than a join: one job has many rows, and a join would return the job once per
	// matching row.
	cond := ` AND (LOWER(COALESCE(b.created_by,'')) ` + s.likeOp() + ` ?` +
		` OR EXISTS (SELECT 1 FROM batch_targets t WHERE t.id=b.target_id AND LOWER(t.name) ` + s.likeOp() + ` ?)` +
		` OR EXISTS (SELECT 1 FROM batch_items i WHERE i.job_id=b.id AND i.row_index=0 AND LOWER(COALESCE(i.inputs,'')) ` + s.likeOp() + ` ?))`
	return cond, []any{like, like, like}
}

func (s *Store) ListQueueJobs(termLimit int, q string) ([]BatchJob, int) {
	return s.listQueueJobs("", termLimit, q)
}

// ListOwnQueueJobs is ListQueueJobs restricted to the jobs one user created: the search, both
// halves of the list and the returned total all stay inside that user's own rows (ADR 0047).
func (s *Store) ListOwnQueueJobs(owner string, termLimit int, q string) ([]BatchJob, int) {
	return s.listQueueJobs(owner, termLimit, q)
}

// ListOwnTaskJobs backs the my-tasks tray (ADR 0047): every active job one user created, plus their
// termLimit most recently FINISHED terminal jobs, ranked by finish time (creation time when none was
// recorded) so a long-running old job that just finished is not cut by newer ones that finished
// earlier. Both reads are bounded by the owner filter and the limit; there is no total.
func (s *Store) ListOwnTaskJobs(owner string, termLimit int) []BatchJob {
	if termLimit <= 0 {
		termLimit = 10
	}
	jobs := s.queryBatchJobs(`WHERE b.status IN ('queued','running','cancelling') AND b.created_by=? ORDER BY b.id DESC`, owner)
	return append(jobs, s.queryBatchJobs(`WHERE b.status IN ('finished','cancelled','expired') AND b.created_by=?
		ORDER BY COALESCE(NULLIF(b.finished_at,''), b.created_at) DESC, b.id DESC LIMIT ?`, owner, termLimit)...)
}

// ListOwnJobsPage pages one user's own jobs, newest first, with their total (MCP list_my_runs, ADR 0050).
// Unlike ListOwnTaskJobs it is a plain offset page over every state, so a client can walk the history.
func (s *Store) ListOwnJobsPage(owner string, limit, offset int) ([]BatchJob, int) {
	var total int
	s.queryRow(`SELECT COUNT(*) FROM batch_jobs WHERE created_by=?`, owner).Scan(&total)
	return s.queryBatchJobs(`WHERE b.created_by=? ORDER BY b.id DESC LIMIT ? OFFSET ?`, owner, limit, offset), total
}

// listQueueJobs backs both forms; a non-empty owner restricts every query to that creator.
func (s *Store) listQueueJobs(owner string, termLimit int, q string) ([]BatchJob, int) {
	if termLimit <= 0 {
		termLimit = 300
	}
	where, qArgs := s.queueSearchClause(q)
	var ownerArgs []any
	if owner != "" {
		where = ` AND b.created_by=?` + where
		ownerArgs = []any{owner}
		qArgs = append(append([]any{}, ownerArgs...), qArgs...)
	}
	active := append([]any{}, qArgs...)
	terminal := append(append([]any{}, qArgs...), termLimit)
	jobs := s.queryBatchJobs(`WHERE b.status IN ('queued','running','cancelling')`+where+` ORDER BY b.id DESC`, active...)
	jobs = append(jobs, s.queryBatchJobs(`WHERE b.status IN ('finished','cancelled','expired')`+where+` ORDER BY b.id DESC LIMIT ?`, terminal...)...)
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].ID > jobs[j].ID }) // active ids aren't always > terminal (a scheduled job)
	var total int
	if owner != "" {
		s.queryRow("SELECT COUNT(*) FROM batch_jobs WHERE created_by=?", owner).Scan(&total)
	} else {
		s.queryRow("SELECT COUNT(*) FROM batch_jobs").Scan(&total)
	}
	return jobs, total
}

// JobsFirstInputs returns the first row's inputs (raw JSON) for the given job ids only — the
// page-scoped form used by the console poll, so it reads O(page) rows instead of every job's row.
func (s *Store) JobsFirstInputs(ids []int64) map[int64]string {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out
	}
	ph := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	// SUBSTR at the database, not after: the prompt is the whole reason this column is heavy, and a
	// row never carried is cheaper than one carried and then trimmed. The cut is by BYTES and can
	// land mid-JSON; queueInputsPreview finishes the job and copes with a body that no longer
	// parses. The budget is generous enough that it almost always still does.
	rows, err := s.query("SELECT job_id, SUBSTR(inputs,1,"+strconv.Itoa(queueInputsFetchMax)+") FROM batch_items WHERE row_index=0 AND job_id IN ("+ph+")", args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var inputs sql.NullString
		if rows.Scan(&id, &inputs) == nil {
			out[id] = inputs.String
		}
	}
	_ = rows.Err()
	return out
}

// JobSurfaces recovers where each queue job was submitted. Normal run and batch submissions
// already carry their surface in the run.submit audit row; recurring_runs is the durable direct
// link for jobs fired by a saved schedule. Keeping this derived avoids duplicating provenance in
// batch_jobs while still making the queue's source explicit.
func (s *Store) JobSurfaces(ids []int64) map[int64]string {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out
	}
	ph := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
	auditArgs := make([]any, len(ids))
	for i, id := range ids {
		auditArgs[i] = strconv.FormatInt(id, 10)
	}
	rows, err := s.query(`SELECT target_id, detail FROM audit_log
		WHERE target_type='batch_job' AND action='run.submit' AND target_id IN (`+ph+`)
		ORDER BY at DESC`, auditArgs...)
	if err == nil {
		for rows.Next() {
			var targetID, detail string
			if rows.Scan(&targetID, &detail) != nil {
				continue
			}
			id, err := strconv.ParseInt(targetID, 10, 64)
			if err != nil || out[id] != "" {
				continue
			}
			var submitted struct {
				Surface string `json:"surface"`
			}
			if json.Unmarshal([]byte(detail), &submitted) == nil {
				switch submitted.Surface {
				case SurfaceRun, SurfaceBatch:
					out[id] = submitted.Surface
				}
			}
		}
		rows.Close()
	}

	recurringArgs := make([]any, len(ids))
	for i, id := range ids {
		recurringArgs[i] = id
	}
	rows, err = s.query(`SELECT DISTINCT job_id FROM recurring_runs WHERE job_id IN (`+ph+`)`, recurringArgs...)
	if err == nil {
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				out[id] = SurfaceRecurring
			}
		}
		rows.Close()
	}
	return out
}

// LiveJobCounts returns the live per-status tallies computed from items (so a
// running job's progress is always consistent, not a stale cached counter).
// cancelled counts rows the operator cancelled individually (ADR 0011) — terminal
// but neither success nor failure.
func (s *Store) LiveJobCounts(jobID int64) (queued, running, succeeded, partial, failed, cancelled int) {
	rows, err := s.query("SELECT status, COUNT(*) FROM batch_items WHERE job_id=? GROUP BY status", jobID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		rows.Scan(&st, &n)
		switch st {
		case "queued":
			queued = n
		case "running":
			running = n
		case "succeeded":
			succeeded = n
		case "partial":
			partial = n
		case "failed":
			failed = n
		case "cancelled":
			cancelled = n
		}
	}
	return
}

// CancelQueuedItem marks ONE queued item (a run that hasn't started) 'cancelled' so the
// scheduler never admits it. Atomic on status='queued', so it can't cancel a row that
// started running between the read and the write; returns true only for the winner.
func (s *Store) CancelQueuedItem(itemID int64) bool {
	res, err := s.exec("UPDATE batch_items SET status='cancelled', finished_at=? WHERE id=? AND status='queued'", nowStr(), itemID)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// FinishItemCancelled marks a running item 'cancelled' (its in-flight run was aborted by
// a per-item or job cancel). Unconditional: the run's own goroutine calls it after the
// provider returns, so it owns the transition.
func (s *Store) FinishItemCancelled(itemID int64) error {
	_, err := s.exec("UPDATE batch_items SET status='cancelled', finished_at=? WHERE id=?", nowStr(), itemID)
	return err
}

// ItemJobAndStatus returns the parent job id and current status of an item, for the
// per-item cancel endpoint to authorize (job ownership) and route (queued vs running).
func (s *Store) ItemJobAndStatus(itemID int64) (jobID int64, status string, ok bool) {
	err := s.queryRow("SELECT job_id, status FROM batch_items WHERE id=?", itemID).Scan(&jobID, &status)
	if err != nil {
		return 0, "", false
	}
	return jobID, status, true
}

// CountFinishedOn counts terminal jobs whose finished_at falls on the given local date
// (YYYY-MM-DD) — the server-side "done today" count, so the console tile stays exact even though the
// job list is now paginated. finished_at is the local nowStr() wall clock; the (status,finished_at)
// index serves this.
// A non-empty owner restricts the count to that creator's jobs.
func (s *Store) CountFinishedOn(dayPrefix, owner string) int {
	var n int
	if owner != "" {
		s.queryRow("SELECT COUNT(*) FROM batch_jobs WHERE status IN ('finished','cancelled') AND finished_at LIKE ? AND created_by=?", dayPrefix+"%", owner).Scan(&n)
		return n
	}
	s.queryRow("SELECT COUNT(*) FROM batch_jobs WHERE status IN ('finished','cancelled') AND finished_at LIKE ?", dayPrefix+"%").Scan(&n)
	return n
}

func (s *Store) BatchJobItems(jobID int64) []BatchItem {
	rows, err := s.query(`SELECT id,job_id,row_index,inputs,status,attempts,run_id,conversation_id,task_id,error,started_at,finished_at
		FROM batch_items WHERE job_id=? ORDER BY row_index`, jobID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []BatchItem
	for rows.Next() {
		var it BatchItem
		var inputs, status, runID, convID, taskID, errMsg, startedAt, finishedAt sql.NullString
		rows.Scan(&it.ID, &it.JobID, &it.RowIndex, &inputs, &status, &it.Attempts, &runID, &convID, &taskID, &errMsg, &startedAt, &finishedAt)
		it.Inputs, it.Status, it.RunID, it.ConvID, it.TaskID, it.Error, it.StartedAt, it.FinishedAt =
			inputs.String, status.String, runID.String, convID.String, taskID.String, errMsg.String, startedAt.String, finishedAt.String
		out = append(out, it)
	}
	return out
}

// ---------- targets ----------

func (s *Store) CreateTarget(pluginSlug, name, config string) (int64, error) {
	return s.insertID(`INSERT INTO batch_targets(plugin_slug,name,config,created_at) VALUES(?,?,?,?)`,
		pluginSlug, name, config, nowStr())
}

func (s *Store) ListTargets() []BatchTarget {
	// Admin drag-order first (batch_targets.ord), then any not-yet-ordered target newest-first
	// — the pre-ordering default. 2147483647 = "unordered, sort last".
	rows, err := s.query(`SELECT b.id, b.plugin_slug, b.name, b.config, b.created_at, b.surfaces
		FROM batch_targets b
		ORDER BY COALESCE(b.ord, 2147483647) ASC, b.id DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []BatchTarget
	for rows.Next() {
		var t BatchTarget
		var slug, name, config, created, surfaces sql.NullString
		rows.Scan(&t.ID, &slug, &name, &config, &created, &surfaces)
		t.PluginSlug, t.Name, t.Config, t.Created = slug.String, name.String, config.String, created.String
		t.Surfaces = surfaces.String
		out = append(out, t)
	}
	return out
}

// SetTargetOrder records a target's admin-set display position (drag-to-sort). A plain
// UPDATE on the target row (ord is a batch_targets column now, ADR 0013); re-ordering just
// overwrites it.
func (s *Store) SetTargetOrder(id int64, ord int) error {
	_, err := s.exec(`UPDATE batch_targets SET ord=? WHERE id=?`, ord, id)
	return err
}

func (s *Store) GetTarget(id int64) (BatchTarget, bool) {
	var t BatchTarget
	var slug, name, config, created, surfaces sql.NullString
	err := s.queryRow(`SELECT id,plugin_slug,name,config,created_at,surfaces FROM batch_targets WHERE id=?`, id).
		Scan(&t.ID, &slug, &name, &config, &created, &surfaces)
	if err != nil {
		return BatchTarget{}, false
	}
	t.PluginSlug, t.Name, t.Config, t.Created = slug.String, name.String, config.String, created.String
	t.Surfaces = surfaces.String
	return t, true
}

func (s *Store) UpdateTarget(id int64, name, config string) error {
	_, err := s.exec(`UPDATE batch_targets SET name=?, config=? WHERE id=?`, name, config, id)
	return err
}

// SetTargetSurfaces stores the admin's allow-list. Values are normalised through
// TargetSurfaces, so an unknown surface is dropped rather than persisted and silently
// filtered forever after. Passing every surface stores ” — the same as "unset", which
// keeps one representation for "no restriction" instead of two.
func (s *Store) SetTargetSurfaces(id int64, surfaces []string) error {
	valid := TargetSurfaces(strings.Join(surfaces, ","))
	stored := strings.Join(valid, ",")
	if len(valid) == 4 {
		stored = ""
	}
	_, err := s.exec(`UPDATE batch_targets SET surfaces=? WHERE id=?`, stored, id)
	return err
}

func (s *Store) DeleteTarget(id int64) error {
	return s.withOUMutation(func(e migExec) error {
		if _, err := e.exec(`INSERT INTO group_target_policies(group_id)
			SELECT DISTINCT group_id FROM group_targets WHERE target_id=?
			ON CONFLICT(group_id) DO NOTHING`, id); err != nil {
			return err
		}
		if _, err := e.exec(`DELETE FROM group_targets WHERE target_id=?`, id); err != nil {
			return err
		}
		_, err := e.exec(`DELETE FROM batch_targets WHERE id=?`, id)
		return err
	})
}

// ---------- plugins ----------

func (s *Store) UpsertPlugin(slug, name, version, spec, source string) error {
	_, err := s.exec(`INSERT INTO plugins(slug,name,version,spec,enabled,source,imported_at)
		VALUES(?,?,?,?,1,?,?)
		ON CONFLICT(slug) DO UPDATE SET name=excluded.name,version=excluded.version,spec=excluded.spec,source=excluded.source,imported_at=excluded.imported_at`,
		slug, name, version, spec, source, nowStr())
	return err
}

func (s *Store) ListPlugins() []Plugin {
	rows, err := s.query(`SELECT id,slug,name,version,spec,enabled,source,imported_at FROM plugins ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Plugin
	for rows.Next() {
		var p Plugin
		var slug, name, version, spec, source, imported sql.NullString
		var enabled sql.NullInt64
		rows.Scan(&p.ID, &slug, &name, &version, &spec, &enabled, &source, &imported)
		p.Slug, p.Name, p.Version, p.Spec, p.Source, p.ImportedAt = slug.String, name.String, version.String, spec.String, source.String, imported.String
		p.Enabled = enabled.Int64 != 0
		out = append(out, p)
	}
	return out
}

func (s *Store) GetPlugin(slug string) (Plugin, bool) {
	var p Plugin
	var sl, name, version, spec, source, imported sql.NullString
	var enabled sql.NullInt64
	err := s.queryRow(`SELECT id,slug,name,version,spec,enabled,source,imported_at FROM plugins WHERE slug=?`, slug).
		Scan(&p.ID, &sl, &name, &version, &spec, &enabled, &source, &imported)
	if err != nil {
		return Plugin{}, false
	}
	p.Slug, p.Name, p.Version, p.Spec, p.Source, p.ImportedAt = sl.String, name.String, version.String, spec.String, source.String, imported.String
	p.Enabled = enabled.Int64 != 0
	return p, true
}

func (s *Store) DeletePlugin(slug string) error {
	_, err := s.exec("DELETE FROM plugins WHERE slug=?", slug)
	return err
}
