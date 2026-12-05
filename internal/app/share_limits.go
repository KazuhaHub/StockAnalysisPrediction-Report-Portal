package app

import (
	"encoding/json"
	"log"
	"net/http"
	"reflect"
	"strconv"
	"time"
)

// The portal-wide limits of report share links (ADR 0049, "Limits an administrator can change"). They
// are scalars in `meta`, read on each request with settingInt as the login and machine-API limits are,
// so a change applies to the next request and no schema is involved. Every rate and count has a floor
// and a ceiling: it can be tuned but not switched off. The one exception is the longest lifetime, a
// policy choice rather than flood protection, which may be lifted altogether (stored as -1).
const (
	setShareOpenPerIPMin    = "share_open_per_ip_min"
	setShareOpenPerLinkMin  = "share_open_per_link_min"
	setSharePasscodeFailMax = "share_passcode_fail_max"
	setSharePasscodeLockMin = "share_passcode_lock_min"
	setShareCreatePerHour   = "share_create_per_hour"
	setShareLiveCap         = "share_live_cap"
	setShareRetentionDays   = "share_retention_days"
	setShareMaxLifetimeDays = "share_max_lifetime_days"
	defaultShareCeilingDays = 90
	sharePasscodeMinBytes   = 6
	sharePasscodeMaxBytes   = 72 // bcrypt's input limit, in bytes because a passcode may not be ASCII
	shareVerifyPerMinute    = 10 // passcode verifications per link per minute: the bound on bcrypt work
	shareReadAddressCeiling = 50 // audited addresses per link per day, before the overflow row
	shareBulkMax            = 500
	shareRetentionInterval  = 24 * time.Hour
	shareRetentionLastSweep = "share_retention_last_sweep"
)

// shareLimitSpec is one limit's key, default and allowed range. The lifetime ceiling is the odd one
// out and is handled by shareCeilingDays; its spec records the plain 1..3650 part of the range.
type shareLimitSpec struct {
	key    string
	def    int
	lo, hi int
}

// shareLimitSpecs is the table of ADR 0049, in the order the console shows it.
var shareLimitSpecs = []shareLimitSpec{
	{setShareOpenPerIPMin, 60, 10, 600},
	{setShareOpenPerLinkMin, 120, 10, 1200},
	{setSharePasscodeFailMax, 5, 3, 10},
	{setSharePasscodeLockMin, 15, 5, 1440},
	{setShareCreatePerHour, 30, 1, 500},
	{setShareLiveCap, 200, 1, 5000},
	{setShareRetentionDays, 30, 7, 365},
	{setShareMaxLifetimeDays, defaultShareCeilingDays, 1, shareMaxDaysCeiling},
}

func shareLimitSpecFor(key string) shareLimitSpec {
	for _, sp := range shareLimitSpecs {
		if sp.key == key {
			return sp
		}
	}
	panic("share: unknown limit " + key)
}

// shareLimit reads one of the seven plain limits; anything unreadable or out of range is the default.
func (s *Server) shareLimit(key string) int {
	sp := shareLimitSpecFor(key)
	return s.settingInt(key, sp.def, sp.lo, sp.hi)
}

// shareCeilingDays is the portal-wide longest lifetime: -1 (no limit) or 1..3650. settingInt accepts one
// contiguous range, so it is read over -1..3650 and the one value inside it that is not a setting, 0, is
// turned back into the default. A stored value that is neither reads as 90 days, never as no limit.
func (s *Server) shareCeilingDays() int {
	n := s.settingInt(setShareMaxLifetimeDays, defaultShareCeilingDays, shareNoLimitDays, shareMaxDaysCeiling)
	if n == 0 {
		return defaultShareCeilingDays
	}
	return n
}

// shareLifetimeBound is the effective maximum lifetime: the smaller of a unit's value and the portal
// ceiling, with -1 (no limit) larger than any number. Both arguments are already normalised.
func shareLifetimeBound(unit, ceiling int) int {
	switch {
	case unit == shareNoLimitDays:
		return ceiling
	case ceiling == shareNoLimitDays:
		return unit
	case unit < ceiling:
		return unit
	}
	return ceiling
}

// shareLimitsJSON is the block the console reads: every value resolved, so the form shows what the
// portal is doing even on a portal that never saved one.
func (s *Server) shareLimitsJSON() map[string]any {
	out := map[string]any{}
	for _, sp := range shareLimitSpecs {
		if sp.key == setShareMaxLifetimeDays {
			out[sp.key] = s.shareCeilingDays()
			continue
		}
		out[sp.key] = s.shareLimit(sp.key)
	}
	return out
}

func shareLimitDefaults() map[string]any {
	out := map[string]any{}
	for _, sp := range shareLimitSpecs {
		out[sp.key] = sp.def
	}
	return out
}

// shareLimitRanges is [lo, hi] per key. The lifetime ceiling also accepts -1; no_limit says so in the
// payload, so the form does not have to know it.
func shareLimitRanges() map[string]any {
	out := map[string]any{}
	for _, sp := range shareLimitSpecs {
		out[sp.key] = []int{sp.lo, sp.hi}
	}
	return out
}

func (s *Server) shareLimitsView(extra map[string]any) map[string]any {
	out := map[string]any{
		"limits": s.shareLimitsJSON(), "defaults": shareLimitDefaults(), "ranges": shareLimitRanges(),
		"no_limit": shareNoLimitDays,
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// GET /api/admin/shares/limits
func (s *Server) apiAdminShareLimits(w http.ResponseWriter, _ *http.Request, _ string) {
	writeJSON(w, s.shareLimitsView(nil))
}

// PUT /api/admin/shares/limits {"limits": {key: int, ...}}
//
// A value outside its range answers 400 bad_limit and saves nothing, as the Security page's limits do:
// the whole block is validated before any of it is stored. A key that is not one of the eight, a value
// that is not an integer and an explicit null are refused too, so a typo cannot save nothing quietly.
// Null in particular is refused because, for the lifetime ceiling, "no limit" has exactly one spelling
// (-1) and null means only "inherit" elsewhere in this feature.
func (s *Server) apiAdminShareLimitsSave(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Limits map[string]json.RawMessage `json:"limits"`
	}
	if err := readJSON(r, &in); err != nil || len(in.Limits) == 0 {
		jsonErrorCode(w, http.StatusBadRequest, "bad_limit", "invalid share limits")
		return
	}
	type change struct {
		key string
		val int
	}
	var changes []change
	for key, raw := range in.Limits {
		known := false
		for _, sp := range shareLimitSpecs {
			known = known || sp.key == key
		}
		var n int
		if !known || json.Unmarshal(raw, &n) != nil || isJSONNull(raw) {
			jsonErrorCode(w, http.StatusBadRequest, "bad_limit", "invalid share limit: "+key)
			return
		}
		sp := shareLimitSpecFor(key)
		ok := n >= sp.lo && n <= sp.hi
		if key == setShareMaxLifetimeDays && n == shareNoLimitDays {
			ok = true
		}
		if !ok {
			jsonErrorCode(w, http.StatusBadRequest, "bad_limit", "invalid share limit: "+key)
			return
		}
		changes = append(changes, change{key, n})
	}
	before := s.shareLimitsJSON()
	for _, c := range changes {
		if err := s.st.SetSetting(c.key, strconv.Itoa(c.val)); err != nil {
			jsonError(w, http.StatusInternalServerError, "database error")
			return
		}
	}
	after := s.shareLimitsJSON()
	if !reflect.DeepEqual(before, after) {
		s.recordChange(r, user, AuditPolicyChange, "share", "limits", map[string]any{"limits": after, "from": before})
	}
	extra := map[string]any{}
	// Lowering the ceiling leaves existing links as they are (ADR 0049); the console says how many now
	// exceed it, so an administrator can edit or revoke them.
	if ceiling := s.shareCeilingDays(); ceiling != shareNoLimitDays {
		if n, err := s.st.CountSharesExceeding(ceiling, s.shareNow()); err == nil {
			extra["exceeding"] = n
		}
	}
	writeJSON(w, s.shareLimitsView(extra))
}

// shareRetentionTick deletes links that ended more than the configured retention ago, at most once a
// day. The cadence is stamped in meta only after a sweep succeeded, so a failed one is tried again on the
// next tick rather than a day later. It also lets the guard drop entries that outlived their row.
func (s *Server) shareRetentionTick(now time.Time) {
	last, _ := strconv.ParseInt(s.st.GetSetting(shareRetentionLastSweep, ""), 10, 64)
	if last != 0 && now.Sub(time.UnixMilli(last)) < shareRetentionInterval {
		return
	}
	if _, err := s.st.PurgeEndedShares(s.shareLimit(setShareRetentionDays), now); err != nil {
		log.Printf("share retention: %v", err)
		return
	}
	s.shareState().guard.prune()
	if err := s.st.SetSetting(shareRetentionLastSweep, strconv.FormatInt(now.UnixMilli(), 10)); err != nil {
		log.Printf("share retention: stamp: %v", err)
	}
}
