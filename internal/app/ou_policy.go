package app

import (
	"database/sql"
	"fmt"
	"log"
	"sync"
)

type ouSubject struct {
	Username    string
	AssignedOU  int64
	EffectiveOU int64
	Role        string
	Restricted  bool
	Active      bool
	Created     string
}

type ouRunQuota struct {
	Limit  int    `json:"limit"`
	Period string `json:"period"`
}

type ouPolicyValues struct {
	weight, maxQueued               *int
	urgent, allowUrgent, restricted *bool
	runWindow, priority, scope      *string
	quota                           *ouRunQuota
	totp, passkey, require2FA       *bool
	// Reader export policy (ADR 0046); nil inherits.
	exportAllowed               *bool
	exportMax, exportDailyQuota *int
	// Report share links (ADR 0049); nil inherits. Read strictly: see ouShareAllowed, ouShareMaxDays.
	shareAllowed *bool
	shareMaxDays *int
	// MCP access (ADR 0050); nil inherits. Read strictly: see ouMCPAccess, ouMCPTokenMaxDays.
	mcpAccess      *string
	mcpTokenMaxDay *int
	// API access (ADR 0054), the level for account tokens on /api/v1 beside mcpAccess for /mcp; nil
	// inherits. Read strictly, as mcpAccess is: see ouAPIAccess.
	apiAccess *string
	// Sign-in methods MCP clients may use (ADR 0050); nil inherits. Read strictly: see ouMCPAuthMethods.
	mcpAuthMethods *string
	// Daily read quota (ADR 0056); nil inherits, 0 is unlimited. Read strictly: see ouReadDailyQuota.
	readDailyQuota *int
}

type ouPolicySnapshot struct {
	graph  ouGraph
	values map[int64]ouPolicyValues
}

type ouResolvedPolicies struct {
	Weight          ouPolicyResult[int]        `json:"weight"`
	UrgentUnlimited ouPolicyResult[bool]       `json:"urgent_unlimited"`
	AllowUrgent     ouPolicyResult[bool]       `json:"allow_urgent"`
	MaxQueued       ouPolicyResult[int]        `json:"max_queued"`
	RunWindow       ouPolicyResult[string]     `json:"run_window"`
	Restricted      ouPolicyResult[bool]       `json:"restricted"`
	Quota           ouPolicyResult[ouRunQuota] `json:"quota"`
	TOTP            ouPolicyResult[bool]       `json:"totp_enroll"`
	Passkey         ouPolicyResult[bool]       `json:"passkey_enroll"`
	Require2FA      ouPolicyResult[bool]       `json:"require_2fa"`
	ForecastScope   ouPolicyResult[string]     `json:"forecast_scope"`
	ExportAllowed   ouPolicyResult[bool]       `json:"export_allowed"`
	ExportMax       ouPolicyResult[int]        `json:"export_max_reports"`
	ExportQuota     ouPolicyResult[int]        `json:"export_daily_quota"`
	ShareAllowed    ouPolicyResult[bool]       `json:"share_allowed"`
	ShareMaxDays    ouPolicyResult[int]        `json:"share_max_days"`
	MCPAccess       ouPolicyResult[string]     `json:"mcp_access"`
	MCPTokenMaxDays ouPolicyResult[int]        `json:"mcp_token_max_days"`
	MCPAuthMethods  ouPolicyResult[string]     `json:"mcp_auth_methods"`
	APIAccess       ouPolicyResult[string]     `json:"api_access"`
	ReadDailyQuota  ouPolicyResult[int]        `json:"read_daily_quota"`
}

func ouNullInt(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}
func ouNullBool(v sql.NullInt64) *bool {
	if !v.Valid {
		return nil
	}
	b := v.Int64 != 0
	return &b
}

// Report share links (ADR 0049). The longest lifetime is 1..3650 days, or -1 for no limit; the
// baselines are "not allowed" and 7 days.
const (
	defaultShareMaxDays = 7
	shareNoLimitDays    = -1
	shareMaxDaysCeiling = 3650
)

// normalizeShareMaxDays is the one place a lifetime bound is read. Only -1 and 1..3650 are values; 0, below
// -1 and above 3650 are corrupt and read as 1, never broader. In particular a zero, which is what a
// failed scan or an unset baseline produces, must not become "no limit".
func normalizeShareMaxDays(n int) int {
	if n == shareNoLimitDays || (n >= 1 && n <= shareMaxDaysCeiling) {
		return n
	}
	return 1
}

// ouShareAllowed reads share_allowed strictly: NULL inherits, exactly 1 allows, every other stored value
// is "not allowed". ouNullBool, which treats any non-zero as true, is deliberately not used: a corrupt 2
// must fail narrow.
func ouShareAllowed(v sql.NullInt64) *bool {
	if !v.Valid {
		return nil
	}
	b := v.Int64 == 1
	return &b
}

// ouShareMaxDays reads share_max_days: NULL inherits, any other value goes through normalizeShareMaxDays.
func ouShareMaxDays(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := 1
	if v.Int64 >= -1 && v.Int64 <= shareMaxDaysCeiling {
		n = normalizeShareMaxDays(int(v.Int64))
	}
	return &n
}

// shareCorruptLogged remembers which (OU, column, value) triples were already reported, so a corrupt
// value is one diagnostic line per process and not one per request.
var shareCorruptLogged sync.Map

func logCorruptSharePolicy(ou int64, column string, v sql.NullInt64) {
	if !v.Valid {
		return
	}
	switch column {
	case "share_allowed":
		if v.Int64 == 0 || v.Int64 == 1 {
			return
		}
	case "share_max_days":
		if v.Int64 == shareNoLimitDays || (v.Int64 >= 1 && v.Int64 <= shareMaxDaysCeiling) {
			return
		}
	}
	key := fmt.Sprintf("%d/%s/%d", ou, column, v.Int64)
	if _, seen := shareCorruptLogged.LoadOrStore(key, true); !seen {
		log.Printf("share policy: OU %d has an out-of-range %s (%d); reading it as the narrowest value", ou, column, v.Int64)
	}
}

// nearestShareMaxDays resolves share_max_days with the nearest explicit value. The baseline is the
// default, and the result is normalised so that no path, a zero baseline included, can yield 0.
func nearestShareMaxDays(chain []int64, values map[int64]ouPolicyValues) ouPolicyResult[int] {
	r := nearestOUPolicy(chain, defaultShareMaxDays, func(id int64) *int { return values[id].shareMaxDays })
	r.Effective = normalizeShareMaxDays(r.Effective)
	return r
}

// ouMCPAccess reads mcp_access strictly: NULL inherits, a value in the set is itself and every other
// stored value is off. A corrupt column therefore fails closed instead of inheriting a broader level.
func ouMCPAccess(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	level := normalizeMCPLevel(v.String)
	return &level
}

// ouAPIAccess reads api_access exactly as ouMCPAccess reads mcp_access: NULL inherits, a value in the set is
// itself and every other stored value is off, so a corrupt column fails closed.
func ouAPIAccess(v sql.NullString) *string { return ouMCPAccess(v) }

// ouMCPTokenMaxDays reads mcp_token_max_days: NULL inherits, any other value goes through
// normalizeMCPTokenMaxDays.
func ouMCPTokenMaxDays(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := 1
	if v.Int64 >= mcpTokenNoLimit && v.Int64 <= mcpTokenMaxDaysCeiling {
		n = normalizeMCPTokenMaxDays(int(v.Int64))
	}
	return &n
}

// ouMCPAuthMethods reads mcp_auth_methods strictly: NULL inherits, token, oauth and both are themselves and
// every other stored value is none, so a corrupt column refuses both methods instead of inheriting a broader set.
func ouMCPAuthMethods(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	m := normalizeMCPAuthMethods(v.String)
	return &m
}

// nearestMCPTokenMaxDays resolves mcp_token_max_days with the nearest explicit value, normalised so that
// no corrupt value can yield 0 by accident: 0 is only ever an explicit "no limit" (ouMCPTokenMaxDays).
func nearestMCPTokenMaxDays(chain []int64, values map[int64]ouPolicyValues) ouPolicyResult[int] {
	r := nearestOUPolicy(chain, defaultMCPTokenMaxDays, func(id int64) *int { return values[id].mcpTokenMaxDay })
	r.Effective = normalizeMCPTokenMaxDays(r.Effective)
	return r
}

func ouNullString(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

// ouReadDailyQuota reads read_daily_quota: NULL inherits, 0 is unlimited, a positive value is a limit.
// A negative value is corrupt and reads as the default limit, not as "inherit": inheriting could land on
// an unlimited parent, and a corrupt column must never lift the limit.
func ouReadDailyQuota(v sql.NullInt64) *int {
	n := ouNullInt(v)
	if n != nil && *n < 0 {
		*n = defaultReadDailyQuota
	}
	return n
}

// ouGroupColumns is the column list of one organisation-tree row, with each column qualified by prefix ("" or
// "g."); ouGroupRow scans exactly these columns, so the tree's own query and the account-and-tree query share them.
func ouGroupColumns(p string) string {
	return p + `id,COALESCE(` + p + `parent_id,0),COALESCE(` + p + `is_default,0),
		COALESCE(` + p + `name,''),COALESCE(` + p + `created_at,''),COALESCE(` + p + `description,''),` + p + `weight,` + p + `urgent_unlimited,` + p + `allow_urgent,` + p + `max_queued,
		` + p + `run_window,` + p + `restricted,` + p + `daily_run_quota,` + p + `run_quota_period,` + p + `totp_enroll,` + p + `passkey_enroll,` + p + `require_2fa,
		` + p + `forecast_scope,` + p + `priority,` + p + `export_allowed,` + p + `export_max_reports,` + p + `export_daily_quota,
		` + p + `share_allowed,` + p + `share_max_days,` + p + `mcp_access,` + p + `mcp_token_max_days,` + p + `mcp_auth_methods,` + p + `api_access,` + p + `read_daily_quota`
}

// ouGroupRow is one scanned organisation-tree row. Its id is null only for the account-and-tree query's row of
// an account when the tree is empty.
type ouGroupRow struct {
	id                                                                      sql.NullInt64
	parent                                                                  int64
	isDefault                                                               int
	name, created, description                                              string
	weight, urgent, allow, maxQueued, restricted, quota, totp, passkey, req sql.NullInt64
	exportAllowed, exportMax, exportQuota                                   sql.NullInt64
	shareAllowed, shareMaxDays, mcpTokenMaxDays, readDailyQuota             sql.NullInt64
	window, period, scope, priority, mcpAccess, mcpAuthMethods, apiAccess   sql.NullString
}

func (r *ouGroupRow) dest() []any {
	return []any{&r.id, &r.parent, &r.isDefault, &r.name, &r.created, &r.description, &r.weight, &r.urgent, &r.allow, &r.maxQueued,
		&r.window, &r.restricted, &r.quota, &r.period, &r.totp, &r.passkey, &r.req, &r.scope, &r.priority,
		&r.exportAllowed, &r.exportMax, &r.exportQuota, &r.shareAllowed, &r.shareMaxDays, &r.mcpAccess, &r.mcpTokenMaxDays, &r.mcpAuthMethods, &r.apiAccess, &r.readDailyQuota}
}

// ouSnapshotBuilder collects scanned rows into a snapshot.
type ouSnapshotBuilder struct {
	nodes  map[int64]ouNode
	values map[int64]ouPolicyValues
}

func newOUSnapshotBuilder() *ouSnapshotBuilder {
	return &ouSnapshotBuilder{nodes: make(map[int64]ouNode), values: make(map[int64]ouPolicyValues)}
}

func (b *ouSnapshotBuilder) add(r ouGroupRow) {
	if !r.id.Valid {
		return
	}
	id := r.id.Int64
	b.nodes[id] = ouNode{parent: r.parent, isDefault: r.isDefault == 1, name: r.name, description: r.description, created: r.created}
	v := ouPolicyValues{weight: ouNullInt(r.weight), urgent: ouNullBool(r.urgent), allowUrgent: ouNullBool(r.allow),
		maxQueued: ouNullInt(r.maxQueued), runWindow: ouNullString(r.window), restricted: ouNullBool(r.restricted),
		totp: ouNullBool(r.totp), passkey: ouNullBool(r.passkey), require2FA: ouNullBool(r.req),
		scope: ouNullString(r.scope), priority: ouNullString(r.priority),
		exportAllowed: ouNullBool(r.exportAllowed), exportMax: ouNullInt(r.exportMax), exportDailyQuota: ouNullInt(r.exportQuota),
		shareAllowed: ouShareAllowed(r.shareAllowed), shareMaxDays: ouShareMaxDays(r.shareMaxDays),
		mcpAccess: ouMCPAccess(r.mcpAccess), mcpTokenMaxDay: ouMCPTokenMaxDays(r.mcpTokenMaxDays),
		mcpAuthMethods: ouMCPAuthMethods(r.mcpAuthMethods), apiAccess: ouAPIAccess(r.apiAccess),
		readDailyQuota: ouReadDailyQuota(r.readDailyQuota)}
	logCorruptSharePolicy(id, "share_allowed", r.shareAllowed)
	logCorruptSharePolicy(id, "share_max_days", r.shareMaxDays)
	if r.quota.Valid {
		p := QuotaDay
		if validQuotaPeriod(r.period.String) {
			p = r.period.String
		}
		v.quota = &ouRunQuota{Limit: int(r.quota.Int64), Period: p}
	}
	b.values[id] = v
}

func (b *ouSnapshotBuilder) snapshot() ouPolicySnapshot {
	return ouPolicySnapshot{graph: newOUGraph(b.nodes), values: b.values}
}

// loadOUPolicySnapshotFrom loads node identity and typed overrides in one statement. It never
// acquires another pool connection, so it is also safe inside SQLite's sole writer transaction.
func (s *Store) loadOUPolicySnapshotFrom(ex execer) (ouPolicySnapshot, error) {
	rows, err := ex.Query(`SELECT ` + ouGroupColumns("") + ` FROM user_groups`)
	if err != nil {
		return ouPolicySnapshot{}, err
	}
	defer rows.Close()
	b := newOUSnapshotBuilder()
	for rows.Next() {
		var r ouGroupRow
		if err := rows.Scan(r.dest()...); err != nil {
			return ouPolicySnapshot{}, err
		}
		b.add(r)
	}
	if err := rows.Err(); err != nil {
		return ouPolicySnapshot{}, err
	}
	return b.snapshot(), nil
}

func (s *Store) loadOUPolicySubjectFrom(ex execer, username string) (ouSubject, ouPolicySnapshot, error) {
	var sub ouSubject
	var restricted, active int
	err := ex.QueryRow(s.bind(`SELECT username,COALESCE(group_id,0),COALESCE(role,'user'),
		COALESCE(restricted,0),COALESCE(active,1),COALESCE(created_at,'') FROM users WHERE username=?`), username).
		Scan(&sub.Username, &sub.AssignedOU, &sub.Role, &restricted, &active, &sub.Created)
	if err != nil {
		return ouSubject{}, ouPolicySnapshot{}, err
	}
	snap, err := s.loadOUPolicySnapshotFrom(ex)
	if err != nil {
		return ouSubject{}, ouPolicySnapshot{}, err
	}
	sub.Restricted = restricted != 0
	sub.Active = active != 0
	sub.EffectiveOU = sub.AssignedOU
	if sub.EffectiveOU == 0 {
		sub.EffectiveOU = snap.graph.defaultID
	}
	return sub, snap, nil
}

// loadOUPolicySubject reads the account row and the whole organisation tree in one statement: one row per OU,
// each carrying the account's columns (one row with a null OU when the tree is empty, none when the account does
// not exist). A single statement reads one state of the database on both drivers, so the row and the tree agree
// without an explicit transaction, and it costs one round trip instead of four on PostgreSQL. It decides exactly
// what loadOUPolicySubjectFrom decides over a transaction, and a missing account is sql.ErrNoRows as there.
func (s *Store) loadOUPolicySubject(username string) (ouSubject, ouPolicySnapshot, error) {
	rows, err := s.readQuery(`SELECT u.username,COALESCE(u.group_id,0),COALESCE(u.role,'user'),
		COALESCE(u.restricted,0),COALESCE(u.active,1),COALESCE(u.created_at,''),`+ouGroupColumns("g.")+`
		FROM users u LEFT JOIN user_groups g ON 1=1 WHERE u.username=?`, username)
	if err != nil {
		return ouSubject{}, ouPolicySnapshot{}, err
	}
	defer rows.Close()
	var sub ouSubject
	var restricted, active int
	found := false
	b := newOUSnapshotBuilder()
	for rows.Next() {
		var r ouGroupRow
		dest := append([]any{&sub.Username, &sub.AssignedOU, &sub.Role, &restricted, &active, &sub.Created}, r.dest()...)
		if err := rows.Scan(dest...); err != nil {
			return ouSubject{}, ouPolicySnapshot{}, err
		}
		found = true
		b.add(r)
	}
	if err := rows.Err(); err != nil {
		return ouSubject{}, ouPolicySnapshot{}, err
	}
	if !found {
		return ouSubject{}, ouPolicySnapshot{}, sql.ErrNoRows
	}
	snap := b.snapshot()
	sub.Restricted = restricted != 0
	sub.Active = active != 0
	sub.EffectiveOU = sub.AssignedOU
	if sub.EffectiveOU == 0 {
		sub.EffectiveOU = snap.graph.defaultID
	}
	return sub, snap, nil
}

func (s ouPolicySnapshot) resolve(leaf int64) (ouResolvedPolicies, error) {
	chain, err := s.graph.policyChain(leaf)
	if err != nil {
		return ouResolvedPolicies{}, err
	}
	if len(chain) == 0 {
		return ouResolvedPolicies{}, errDanglingOU
	}
	p := ouResolvedPolicies{
		Weight:          nearestOUPolicy(chain, 0, func(id int64) *int { return s.values[id].weight }),
		UrgentUnlimited: nearestOUPolicy(chain, false, func(id int64) *bool { return s.values[id].urgent }),
		AllowUrgent:     nearestOUPolicy(chain, true, func(id int64) *bool { return s.values[id].allowUrgent }),
		MaxQueued:       nearestOUPolicy(chain, 0, func(id int64) *int { return s.values[id].maxQueued }),
		RunWindow:       nearestOUPolicy(chain, "", func(id int64) *string { return s.values[id].runWindow }),
		Restricted:      stickyOUPolicy(chain, func(id int64) *bool { return s.values[id].restricted }),
		Quota:           nearestOUPolicy(chain, ouRunQuota{Period: QuotaDay}, func(id int64) *ouRunQuota { return s.values[id].quota }),
		TOTP:            nearestOUPolicy(chain, true, func(id int64) *bool { return s.values[id].totp }),
		Passkey:         nearestOUPolicy(chain, true, func(id int64) *bool { return s.values[id].passkey }),
		Require2FA:      stickyOUPolicy(chain, func(id int64) *bool { return s.values[id].require2FA }),
		ForecastScope:   nearestOUPolicy(chain, scopeNone, func(id int64) *string { return s.values[id].scope }),
		// Not sticky: an administrator may switch export on for one sub-OU without its parent.
		ExportAllowed: nearestOUPolicy(chain, false, func(id int64) *bool { return s.values[id].exportAllowed }),
		ExportMax:     nearestOUPolicy(chain, defaultExportMaxReports, func(id int64) *int { return s.values[id].exportMax }),
		ExportQuota:   nearestOUPolicy(chain, defaultExportDailyQuota, func(id int64) *int { return s.values[id].exportDailyQuota }),
		// Not sticky either (ADR 0049): a sub-OU may allow sharing while its parent does not.
		ShareAllowed: nearestOUPolicy(chain, false, func(id int64) *bool { return s.values[id].shareAllowed }),
		ShareMaxDays: nearestShareMaxDays(chain, s.values),
		// Not sticky either (ADR 0050): a sub-OU may switch MCP on while its parent has it off, and the
		// reverse. The baseline is off, 90 days.
		MCPAccess:       nearestOUPolicy(chain, mcpLevelOff, func(id int64) *string { return s.values[id].mcpAccess }),
		MCPTokenMaxDays: nearestMCPTokenMaxDays(chain, s.values),
		// Not sticky either: a sub-OU may allow a method its parent does not. The baseline is both.
		MCPAuthMethods: nearestOUPolicy(chain, mcpAuthBoth, func(id int64) *string { return s.values[id].mcpAuthMethods }),
		// Not sticky either, and off at the root: account tokens on /api/v1 are opt-in per unit.
		APIAccess: nearestOUPolicy(chain, mcpLevelOff, func(id int64) *string { return s.values[id].apiAccess }),
		// Not sticky (ADR 0056): a sub-OU may be unlimited while its parent is not.
		ReadDailyQuota: nearestOUPolicy(chain, defaultReadDailyQuota, func(id int64) *int { return s.values[id].readDailyQuota }),
	}
	p.MCPAuthMethods.Effective = normalizeMCPAuthMethods(p.MCPAuthMethods.Effective)
	p.APIAccess.Effective = normalizeMCPLevel(p.APIAccess.Effective)
	switch p.ForecastScope.Effective {
	case scopeAll, scopeOwn, scopeNone:
	default:
		p.ForecastScope.Effective = scopeNone
	}
	return p, nil
}

func (p ouResolvedPolicies) governance() GroupSettings {
	return GroupSettings{Weight: p.Weight.Effective, UrgentUnlimited: p.UrgentUnlimited.Effective,
		AllowUrgent: p.AllowUrgent.Effective, MaxQueued: p.MaxQueued.Effective, RunWindow: p.RunWindow.Effective,
		Restricted: p.Restricted.Effective, DailyRunQuota: p.Quota.Effective.Limit, QuotaPeriod: p.Quota.Effective.Period}
}

func (p ouResolvedPolicies) security() SecuritySettings {
	return SecuritySettings{TOTPAllowed: p.TOTP.Effective, PasskeyAllowed: p.Passkey.Effective, Require2FA: p.Require2FA.Effective}
}
