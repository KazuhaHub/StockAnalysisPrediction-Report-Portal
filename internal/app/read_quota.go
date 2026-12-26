package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The daily read quota (ADR 0056): distinct reports whose body was served to an account in one
// panel-timezone day, counted in report_reads_daily and limited per OU.
//
// The guard fails open (acceptance 8): a policy or counter that cannot be read or written serves the
// read and logs, because the audit row is still written and reading must not go down with the counter.

const (
	defaultReadDailyQuota = 300
	readQuotaMinimum      = 10
	readQuotaMaximum      = 100000

	// readQuotaKeepDays is how long counter rows are kept.
	readQuotaKeepDays = 7

	// Markers in report_reads_daily that a signal went out today. Report ids are positive, so these
	// never collide with a read and every count excludes them. A marker is inserted with ON CONFLICT DO
	// NOTHING and only the insert that wins emits, which is "once per account per day" across
	// concurrent requests and restarts without scanning the audit log.
	readMarkNear    = int64(0)
	readMarkReached = int64(-1)

	readChannelSession = "session"
	readChannelAPI     = "api"
	readChannelApp     = "app"
	readChannelMCP     = "mcp"

	readQuotaHeader         = "X-Read-Quota"
	readQuotaRetentionSweep = "read_quota_retention_day"
)

// ensureDefaultReadQuota gives the Default OU its baseline. It fills a NULL only, never an
// administrator's decision, and runs at boot and at the end of a restore.
func ensureDefaultReadQuota(e migExec) error {
	_, err := e.exec(`UPDATE user_groups SET read_daily_quota=? WHERE is_default=1 AND read_daily_quota IS NULL`,
		defaultReadDailyQuota)
	return err
}

// EnsureDefaultReadQuota is ensureDefaultReadQuota on the pool.
func (s *Store) EnsureDefaultReadQuota() error { return ensureDefaultReadQuota(s.poolExec()) }

// chargeReads admits the reports for one account and day, all or none. A report already counted is
// free; needed is how many of ids were not yet counted. The count and the inserts are one transaction
// serialised per account, as a reader export's quota check is: on Postgres the account's user row is
// locked for the transaction, and SQLite has a single connection, so the transaction itself is the
// lock. Without it, parallel requests each read the same count and all pass.
func (s *Store) chargeReads(user, day string, ids []int64, limit int) (ok bool, used, needed int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, 0, 0, err
	}
	defer tx.Rollback()
	lock := `SELECT username FROM users WHERE username=?`
	if s.driver == "postgres" {
		lock += ` FOR UPDATE`
	}
	var u string
	if err := tx.QueryRow(s.bind(lock), user).Scan(&u); err != nil {
		return false, 0, 0, err
	}
	var fresh []int64
	for _, id := range ids {
		var n int
		if err := tx.QueryRow(s.bind(`SELECT COUNT(*) FROM report_reads_daily WHERE username=? AND day=? AND report_id=?`),
			user, day, id).Scan(&n); err != nil {
			return false, 0, 0, err
		}
		if n == 0 && !slices.Contains(fresh, id) {
			fresh = append(fresh, id)
		}
	}
	if err := tx.QueryRow(s.bind(`SELECT COUNT(*) FROM report_reads_daily WHERE username=? AND day=? AND report_id>0`),
		user, day).Scan(&used); err != nil {
		return false, 0, 0, err
	}
	needed = len(fresh)
	if needed == 0 {
		return true, used, 0, nil
	}
	if used+needed > limit {
		return false, used, needed, nil
	}
	for _, id := range fresh {
		if _, err := tx.Exec(s.bind(`INSERT INTO report_reads_daily(username,day,report_id) VALUES(?,?,?) ON CONFLICT DO NOTHING`),
			user, day, id); err != nil {
			return false, used, needed, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, used, needed, err
	}
	return true, used + needed, needed, nil
}

// readCount is how many distinct reports the account has read on day.
func (s *Store) readCount(user, day string) (int, error) {
	var n int
	err := s.queryRow(`SELECT COUNT(*) FROM report_reads_daily WHERE username=? AND day=? AND report_id>0`, user, day).Scan(&n)
	return n, err
}

// markReadSignal reports whether this call is the first to raise the signal for the account today.
func (s *Store) markReadSignal(user, day string, mark int64) (bool, error) {
	res, err := s.exec(`INSERT INTO report_reads_daily(username,day,report_id) VALUES(?,?,?) ON CONFLICT DO NOTHING`, user, day, mark)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ---------- the clock ----------

func (s *Server) readClock() time.Time {
	if s.readNow != nil {
		return s.readNow()
	}
	return time.Now()
}

// readDay is the current panel-timezone civil date and the next panel midnight as a UTC instant.
func (s *Server) readDay() (day string, resets time.Time) { return s.readDayIn(s.panelLocation()) }

func (s *Server) readDayIn(loc *time.Location) (day string, resets time.Time) {
	now := s.readClock().In(loc)
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	return now.Format("2006-01-02"), next.UTC()
}

// ---------- the gate ----------

// readQuotaVerdict is the answer for one read. Limit 0 means the account is not governed or has no
// limit, and then nothing was counted.
type readQuotaVerdict struct {
	Allowed bool
	Limit   int
	Used    int
	// Needed is how many reports of the request were not yet counted today. A refusal with Used below
	// Limit is a request too large for what remains, not an account at its limit.
	Needed        int
	ResetsAt      time.Time
	ExportAllowed bool
}

// near is true from 80% of the limit.
func (v readQuotaVerdict) near() bool { return v.Limit > 0 && v.Used*5 >= v.Limit*4 }

// setHeader tells an HTTP client that it is close to the limit.
func (v readQuotaVerdict) setHeader(w http.ResponseWriter) {
	if v.Allowed && v.near() {
		w.Header().Set(readQuotaHeader, strconv.Itoa(v.Used)+"/"+strconv.Itoa(v.Limit))
	}
}

// facts is the machine-readable part shared by the refusal and the page-level block.
func (v readQuotaVerdict) facts() map[string]any {
	return map[string]any{"limit": v.Limit, "used": v.Used, "needed": v.Needed,
		"resets_at": v.ResetsAt.Format(time.RFC3339), "export_allowed": v.ExportAllowed}
}

func (v readQuotaVerdict) refuse(w http.ResponseWriter) {
	exportRefusal(w, http.StatusTooManyRequests, "read_quota", v.facts())
}

// message is the refusal in words, for an assistant.
func (v readQuotaVerdict) message() string {
	msg := fmt.Sprintf("Daily reading limit reached: this account may read %d different reports per day and has read %d. "+
		"The limit resets at %s (UTC). Reports already read today stay readable.", v.Limit, v.Used, v.ResetsAt.Format(time.RFC3339))
	if v.Used < v.Limit {
		msg = fmt.Sprintf("This request needs %d reports not yet read today, and %d of the daily limit of %d remain. "+
			"The limit resets at %s (UTC). Ask for fewer reports at once.", v.Needed, v.Limit-v.Used, v.Limit, v.ResetsAt.Format(time.RFC3339))
	}
	if v.ExportAllowed {
		return msg + " To take reports in bulk, use Export in the portal."
	}
	return msg + " Bulk export is not enabled for your unit; ask an administrator if you need more."
}

func (v readQuotaVerdict) notice() string {
	if !v.Allowed || !v.near() {
		return ""
	}
	return fmt.Sprintf("Daily reading limit: %d of %d reports read today; it resets at %s (UTC).",
		v.Used, v.Limit, v.ResetsAt.Format(time.RFC3339))
}

// readQuotaPolicy resolves the account's limit and whether its unit may export, from the request's account
// snapshot when it has one. governed is false for machine callers, administrators and units with no limit.
func (s *Server) readQuotaPolicy(ctx context.Context, user string) (v readQuotaVerdict, governed bool) {
	if user == "" {
		return readQuotaVerdict{Allowed: true}, false
	}
	sub, snap, err := s.accountPolicy(ctx, user)
	v, governed, err = readQuotaLimits(sub, snap, err)
	if err != nil {
		log.Printf("read quota: cannot resolve the policy of %q, serving the read: %v", user, err)
	}
	return v, governed
}

// readQuotaLimits reads the limit off an account and tree already loaded. On an error the verdict is
// ungoverned: the quota fails open.
func readQuotaLimits(sub ouSubject, snap ouPolicySnapshot, err error) (v readQuotaVerdict, governed bool, _ error) {
	v = readQuotaVerdict{Allowed: true}
	if err != nil {
		return v, false, err
	}
	if can(sub.Role, PermManage) {
		v.ExportAllowed = true
		return v, false, nil
	}
	p, err := snap.resolve(sub.EffectiveOU)
	if err != nil {
		return v, false, err
	}
	v.ExportAllowed, v.Limit = p.ExportAllowed.Effective, p.ReadDailyQuota.Effective
	return v, v.Limit > 0, nil
}

// readQuotaGate charges the reports to the account and says whether they may be served, all or none.
// An empty user is a machine credential and is never counted. It runs before the report.read row is
// written, so a refused read writes none.
func (s *Server) readQuotaGate(r *http.Request, user, channel string, ids ...int64) readQuotaVerdict {
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	v, governed := s.readQuotaPolicy(ctx, user)
	if !governed || len(ids) == 0 {
		return v
	}
	day, resets := s.readDay()
	v.ResetsAt = resets
	ok, used, needed, err := s.st.chargeReads(user, day, ids, v.Limit)
	if err != nil {
		log.Printf("read quota: cannot count a read by %q, serving it: %v", user, err)
		v.Limit = 0
		return v
	}
	v.Allowed, v.Used, v.Needed = ok, used, needed
	switch {
	case !ok && used < v.Limit:
		// Several reports at once that do not fit in what remains. The account has not reached its
		// limit, so the day's one "reached" signal is not spent on it.
	case !ok:
		s.signalReadQuota(r, user, day, channel, readMarkReached, v)
	case v.near():
		s.signalReadQuota(r, user, day, channel, readMarkNear, v)
	}
	return v
}

// readQuotaRepeatFrom answers, from the caller's read snapshot, a read that needs no write: the account
// is not governed, or the report is already counted today. The stock page asks here so that re-opening a
// report takes no connection beyond its snapshot. ok false means the caller asks readQuotaGate, which
// also owns the fail-open handling; this must be the snapshot's last statement, because a failed one
// aborts a PostgreSQL transaction.
func (s *Server) readQuotaRepeatFrom(ctx context.Context, e migExec, user string, id int64) (v readQuotaVerdict, ok bool) {
	if user == "" {
		return readQuotaVerdict{Allowed: true}, true
	}
	var sub ouSubject
	var snap ouPolicySnapshot
	var err error
	// The request's snapshot is already loaded by the viewer scope; without one, read in this snapshot.
	if requestAccountOf(ctx, user) != nil {
		sub, snap, err = s.accountPolicy(ctx, user)
	} else {
		sub, snap, err = s.st.loadOUPolicySubjectFrom(e.ex, user)
	}
	v, governed, err := readQuotaLimits(sub, snap, err)
	if err != nil || !governed {
		return v, err == nil
	}
	day, resets := s.readDayIn(locationNamed(e.setting("timezone")))
	v.ResetsAt = resets
	var used, counted int
	err = e.queryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN report_id=? THEN 1 ELSE 0 END),0)
		FROM report_reads_daily WHERE username=? AND day=? AND report_id>0`, id, user, day).Scan(&used, &counted)
	v.Used = used
	return v, err == nil && counted > 0
}

// readQuotaWouldAdmit says, without counting anything, whether a read of the report would be served.
func (s *Server) readQuotaWouldAdmit(ctx context.Context, user string, id int64) bool {
	v, governed := s.readQuotaPolicy(ctx, user)
	if !governed {
		return true
	}
	day, _ := s.readDay()
	var counted int
	err := s.st.queryRow(`SELECT COUNT(*) FROM report_reads_daily WHERE username=? AND day=? AND report_id=?`, user, day, id).Scan(&counted)
	if err != nil || counted > 0 {
		return true
	}
	used, err := s.st.readCount(user, day)
	return err != nil || used < v.Limit
}

// signalReadQuota writes read.quota_near or read.quota_reached once per account per day, and for the
// latter raises the operational event administrators subscribe to (inbox route or webhook).
func (s *Server) signalReadQuota(r *http.Request, user, day, channel string, mark int64, v readQuotaVerdict) {
	first, err := s.st.markReadSignal(user, day, mark)
	if err != nil {
		log.Printf("read quota: cannot record a signal for %q: %v", user, err)
		return
	}
	if !first {
		return
	}
	action := AuditReadQuotaNear
	if mark == readMarkReached {
		action = AuditReadQuotaReached
	}
	ip := s.auditIP(r)
	detail := map[string]any{"limit": v.Limit, "used": v.Used, "channel": channel, "day": day}
	s.st.WriteAudit(AuditEntry{Actor: user, ActorOU: s.st.PrimaryGroupOf(user), Action: action,
		TargetType: "user", TargetID: user, Detail: auditJSON(detail), IP: ip})
	if mark == readMarkReached {
		detail["username"], detail["ip"] = user, ip
		s.fireEvent(EventReadQuotaReached, detail)
	}
}

// loadRepGated is loadRep behind the quota. refused is true once the 429 has been written; a nil
// report with refused false is the caller's own not-found answer.
func (s *Server) loadRepGated(w http.ResponseWriter, r *http.Request, user string, id int64) (rep *Rep, refused bool) {
	rep, v := s.loadRep(r, user, id)
	if !v.Allowed {
		v.refuse(w)
		return nil, true
	}
	v.setHeader(w)
	return rep, false
}

// v1ReadGate is the gate for the /api/v1 bodies. Machine tokens carry no user and are never counted.
func (s *Server) v1ReadGate(w http.ResponseWriter, r *http.Request, p *principal, ids ...int64) bool {
	channel := readChannelAPI
	switch p.kind {
	case credSession:
		channel = readChannelSession
	case credApp:
		channel = readChannelApp
	}
	v := s.readQuotaGate(r, p.user, channel, ids...)
	if !v.Allowed {
		v.refuse(w)
		return false
	}
	v.setHeader(w)
	return true
}

// ---------- retention ----------

// readQuotaRetentionTick removes counter rows older than readQuotaKeepDays, once a day.
func (s *Server) readQuotaRetentionTick() {
	today, _ := s.readDay()
	if s.st.GetSetting(readQuotaRetentionSweep, "") == today {
		return
	}
	cut := s.readClock().In(s.panelLocation()).AddDate(0, 0, -readQuotaKeepDays).Format("2006-01-02")
	if _, err := s.st.exec(`DELETE FROM report_reads_daily WHERE day<?`, cut); err != nil {
		log.Printf("read quota retention: %v", err)
		return
	}
	if err := s.st.SetSetting(readQuotaRetentionSweep, today); err != nil {
		log.Printf("read quota retention: stamp: %v", err)
	}
}

// ---------- GET /api/read-quota ----------

func (s *Server) apiReadQuota(w http.ResponseWriter, _ *http.Request, user string) {
	sub, snap, err := s.st.loadOUPolicySubject(user)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	limit, exportAllowed := 0, true
	if !can(sub.Role, PermManage) {
		p, err := snap.resolve(sub.EffectiveOU)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, "database error")
			return
		}
		limit, exportAllowed = p.ReadDailyQuota.Effective, p.ExportAllowed.Effective
	}
	day, resets := s.readDay()
	used := 0
	if limit > 0 {
		if used, err = s.st.readCount(user, day); err != nil {
			jsonError(w, http.StatusInternalServerError, "database error")
			return
		}
	}
	writeJSON(w, map[string]any{"limit": limit, "used": used, "remaining": max(limit-used, 0), "unlimited": limit == 0,
		"resets_at": resets.Format(time.RFC3339), "export_allowed": exportAllowed})
}

// ---------- admin policy console ----------

type readQuotaPolicyEntry struct {
	ID         int64               `json:"id"`
	Name       string              `json:"name"`
	ParentID   int64               `json:"parent_id"`
	IsDefault  bool                `json:"is_default"`
	DailyQuota ouPolicyResult[int] `json:"daily_quota"`
}

func readQuotaPolicyEntries(snap ouPolicySnapshot) []readQuotaPolicyEntry {
	out := make([]readQuotaPolicyEntry, 0, len(snap.graph.nodes))
	for id, node := range snap.graph.nodes {
		e := readQuotaPolicyEntry{ID: id, Name: node.name, ParentID: node.parent, IsDefault: node.isDefault}
		if p, err := snap.resolve(id); err == nil {
			e.DailyQuota = p.ReadDailyQuota
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b readQuotaPolicyEntry) int {
		if a.IsDefault != b.IsDefault {
			if a.IsDefault {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func (s *Server) apiAdminReadQuotaPolicy(w http.ResponseWriter, _ *http.Request, _ string) {
	snap, err := s.st.loadOUPolicySnapshotFrom(s.st.db)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, map[string]any{"groups": readQuotaPolicyEntries(snap)})
}

type readQuotaPolicyInput struct {
	DailyQuota json.RawMessage `json:"daily_quota"`
}

// parseReadQuotaInput reads the tri-state body: absent is unchanged, null inherits (refused on the
// Default OU, the root), 0 is unlimited, otherwise the bounds apply.
func parseReadQuotaInput(in readQuotaPolicyInput, isDefault bool) (change bool, value any, msg string) {
	if len(in.DailyQuota) == 0 {
		return false, nil, ""
	}
	if isJSONNull(in.DailyQuota) {
		if isDefault {
			return false, nil, "daily_quota cannot inherit on the Default OU"
		}
		return true, nil, ""
	}
	var n int
	if json.Unmarshal(in.DailyQuota, &n) != nil || (n != 0 && (n < readQuotaMinimum || n > readQuotaMaximum)) {
		return false, nil, "daily_quota is out of range"
	}
	return true, n, ""
}

func (s *Server) apiAdminReadQuotaPolicySave(w http.ResponseWriter, r *http.Request, user string) {
	id := pathID(r, "ou")
	var in readQuotaPolicyInput
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	var audit map[string]any
	var after ouPolicySnapshot
	notFound, invalid := false, ""
	err := s.st.withOUMutation(func(e migExec) error {
		audit, notFound, invalid = nil, false, ""
		snap, err := s.st.loadOUPolicySnapshotFrom(e.ex)
		if err != nil {
			return err
		}
		node, ok := snap.graph.nodes[id]
		if !ok {
			notFound = true
			return nil
		}
		change, value, msg := parseReadQuotaInput(in, node.isDefault)
		if msg != "" {
			invalid = msg
			return nil
		}
		var from any
		if own := snap.values[id].readDailyQuota; own != nil {
			from = *own
		}
		if change && !equalPolicyValue(from, value) {
			if _, err := e.exec(`UPDATE user_groups SET read_daily_quota=? WHERE id=?`, value, id); err != nil {
				return err
			}
			audit = map[string]any{"field": readQuotaColumn, "from": from, "to": value}
		}
		after, err = s.st.loadOUPolicySnapshotFrom(e.ex)
		return err
	})
	switch {
	case err != nil:
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	case notFound:
		jsonError(w, http.StatusNotFound, "group not found")
		return
	case invalid != "":
		jsonError(w, http.StatusBadRequest, invalid)
		return
	}
	if audit != nil {
		s.recordChange(r, user, AuditGroupChange, "group", itoa64(id), audit)
	}
	for _, e := range readQuotaPolicyEntries(after) {
		if e.ID == id {
			writeJSON(w, e)
			return
		}
	}
}
