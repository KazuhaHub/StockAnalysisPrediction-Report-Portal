package app

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

// The administrator's per-unit share policy (ADR 0049, "Policy: two OU columns"), in the template's
// read shape. Both values spell "no limit" as -1 and "inherit" as null, in every request and response:
// the own and effective values of the read, the write, and the reader's policy read use the same two
// spellings. ouPolicyResult already carries own (null = inherit), effective, source unit and whether
// the value could be read at all.

type sharePolicyEntry struct {
	ID        int64                `json:"id"`
	Name      string               `json:"name"`
	ParentID  int64                `json:"parent_id"`
	IsDefault bool                 `json:"is_default"`
	Allowed   ouPolicyResult[bool] `json:"allowed"`
	MaxDays   ouPolicyResult[int]  `json:"max_days"`
	// LiveLinks counts the links of accounts in this unit and below that are not revoked and not
	// expired. It is what the policy card says: "N live links in this unit and below".
	LiveLinks int `json:"live_links"`
}

// sharePolicyEntries lists every unit with its resolved values. A unit whose chain cannot be resolved is
// listed with Available false and zero values, never with a guessed one.
func sharePolicyEntries(snap ouPolicySnapshot, counts map[int64]int) []sharePolicyEntry {
	out := make([]sharePolicyEntry, 0, len(snap.graph.nodes))
	for id, node := range snap.graph.nodes {
		e := sharePolicyEntry{ID: id, Name: node.name, ParentID: node.parent, IsDefault: node.isDefault}
		if p, err := snap.resolve(id); err == nil {
			e.Allowed, e.MaxDays = p.ShareAllowed, p.ShareMaxDays
		}
		if sub, err := snap.graph.subtree(id); err == nil {
			for _, n := range sub {
				e.LiveLinks += counts[n]
				if n == snap.graph.defaultID {
					e.LiveLinks += counts[0] // accounts in no unit sit in the Default OU
				}
			}
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b sharePolicyEntry) int {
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

// GET /api/admin/shares/policy
func (s *Server) apiAdminSharePolicy(w http.ResponseWriter, _ *http.Request, _ string) {
	snap, err := s.st.loadOUPolicySnapshotFrom(s.st.db)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	counts, err := s.st.liveShareCountsByOU(s.shareNow())
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, map[string]any{"groups": sharePolicyEntries(snap, counts), "ceiling": s.shareCeilingDays()})
}

type sharePolicyInput struct {
	Allowed json.RawMessage `json:"allowed"`
	MaxDays json.RawMessage `json:"max_days"`
	// Revoke, on a save, revokes the links the change withdraws. It is the confirmation's checkbox.
	Revoke bool `json:"revoke"`
}

// sharePolicyChange is one column to write; a nil value is NULL (inherit).
type sharePolicyChange struct {
	field, column string
	value         any
}

// parseSharePolicyInput turns the tri-state body into column writes: absent is unchanged, null is
// inherit (refused for the Default OU, the root of inheritance), a value is an override. code is a
// stable error code, "" when the input is valid.
func parseSharePolicyInput(in sharePolicyInput, isDefault bool) (changes []sharePolicyChange, code string) {
	if len(in.Allowed) > 0 {
		switch {
		case isJSONNull(in.Allowed):
			if isDefault {
				return nil, "default_cannot_inherit"
			}
			changes = append(changes, sharePolicyChange{"allowed", "share_allowed", nil})
		default:
			var b bool
			if json.Unmarshal(in.Allowed, &b) != nil {
				return nil, "bad_request"
			}
			changes = append(changes, sharePolicyChange{"allowed", "share_allowed", boolInt(b)})
		}
	}
	if len(in.MaxDays) > 0 {
		switch {
		case isJSONNull(in.MaxDays):
			if isDefault {
				return nil, "default_cannot_inherit"
			}
			changes = append(changes, sharePolicyChange{"max_days", "share_max_days", nil})
		default:
			var n int
			// -1 is no limit; there is no zero. A value that is not an integer is as out of range as one
			// that is too large.
			if json.Unmarshal(in.MaxDays, &n) != nil || (n != shareNoLimitDays && (n < 1 || n > shareMaxDaysCeiling)) {
				return nil, "share_days_range"
			}
			changes = append(changes, sharePolicyChange{"max_days", "share_max_days", n})
		}
	}
	return changes, ""
}

// sharePolicyFrom reads a unit's own value of one field in the shape the writer binds (nil = inherit),
// so before and after compare and audit alike.
func sharePolicyFrom(v ouPolicyValues, field string) any {
	switch field {
	case "allowed":
		if v.shareAllowed != nil {
			return boolInt(*v.shareAllowed)
		}
	case "max_days":
		if v.shareMaxDays != nil {
			return *v.shareMaxDays
		}
	}
	return nil
}

// withShareProposal is the snapshot as it would be after changes were applied to one unit. The graph is
// shared and the values are copied; nothing is written.
func withShareProposal(snap ouPolicySnapshot, ou int64, changes []sharePolicyChange) ouPolicySnapshot {
	values := make(map[int64]ouPolicyValues, len(snap.values))
	for k, v := range snap.values {
		values[k] = v
	}
	v := values[ou]
	for _, c := range changes {
		switch c.field {
		case "allowed":
			v.shareAllowed = nil
			if n, ok := c.value.(int); ok {
				b := n != 0
				v.shareAllowed = &b
			}
		case "max_days":
			v.shareMaxDays = nil
			if n, ok := c.value.(int); ok {
				v.shareMaxDays = &n
			}
		}
	}
	values[ou] = v
	return ouPolicySnapshot{graph: snap.graph, values: values}
}

type sharePolicyPreview struct {
	Groups []sharePolicyEntry `json:"groups"`
	// Withdraws is the number of links that are servable now and would stop. It leaves out links made by
	// administrators (not governed by the switch), links that are already unavailable for another
	// reason, and links of accounts in descendant units that set their own "allowed", whose effective
	// value does not change. It is not the list's row count.
	Withdraws int     `json:"withdraws"`
	ids       []int64 // the links counted, for a save that revokes them
}

// sharePolicyPreviewOf computes the proposed state of a unit and its descendants with the same resolver
// the live paths use, and the links a switch-off would withdraw. It writes nothing.
func (s *Server) sharePolicyPreviewOf(snap ouPolicySnapshot, ou int64, changes []sharePolicyChange, now time.Time) (sharePolicyPreview, error) {
	after := withShareProposal(snap, ou, changes)
	sub, err := snap.graph.subtree(ou)
	if err != nil {
		return sharePolicyPreview{}, err
	}
	prev := sharePolicyPreview{Groups: []sharePolicyEntry{}}
	var flipped []int64
	unassigned := false
	for _, id := range sub {
		node := snap.graph.nodes[id]
		e := sharePolicyEntry{ID: id, Name: node.name, ParentID: node.parent, IsDefault: node.isDefault}
		pa, errA := after.resolve(id)
		if errA == nil {
			e.Allowed, e.MaxDays = pa.ShareAllowed, pa.ShareMaxDays
		}
		prev.Groups = append(prev.Groups, e)
		pb, errB := snap.resolve(id)
		if errA == nil && errB == nil && pb.ShareAllowed.Effective && !pa.ShareAllowed.Effective {
			flipped = append(flipped, id)
			unassigned = unassigned || id == snap.graph.defaultID
		}
	}
	recs, err := s.st.liveSharesInOUs(flipped, unassigned, now)
	if err != nil {
		return sharePolicyPreview{}, err
	}
	var shares []Share
	for _, rec := range recs {
		if !can(rec.Role, PermManage) {
			shares = append(shares, rec.Share)
		}
	}
	for i, ev := range s.shareEvaluate(shares, now, "") {
		if ev.State == shareStateLive {
			prev.ids = append(prev.ids, shares[i].ID)
		}
	}
	prev.Withdraws = len(prev.ids)
	return prev, nil
}

// loadShareProposal reads the snapshot and parses the body against the addressed unit. ok is false once
// an answer has been written.
func (s *Server) loadShareProposal(w http.ResponseWriter, r *http.Request) (snap ouPolicySnapshot, ou int64, in sharePolicyInput, changes []sharePolicyChange, ok bool) {
	ou = pathID(r, "ou")
	if err := readJSON(r, &in); err != nil {
		shareRefusal(w, http.StatusBadRequest, "bad_request", nil)
		return
	}
	snap, err := s.st.loadOUPolicySnapshotFrom(s.st.db)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	node, found := snap.graph.nodes[ou]
	if !found {
		shareRefusal(w, http.StatusNotFound, "ou_not_found", nil)
		return
	}
	changes, code := parseSharePolicyInput(in, node.isDefault)
	if code != "" {
		shareRefusal(w, http.StatusBadRequest, code, nil)
		return
	}
	return snap, ou, in, changes, true
}

// POST /api/admin/shares/policy/{ou}/preview
//
// The proposed state, before saving: the effective values the unit and its descendants would get and the
// number of links that switching sharing off would withdraw. The body is the save's body; nothing is
// written.
func (s *Server) apiAdminSharePolicyPreview(w http.ResponseWriter, r *http.Request, _ string) {
	snap, ou, _, changes, ok := s.loadShareProposal(w, r)
	if !ok {
		return
	}
	prev, err := s.sharePolicyPreviewOf(snap, ou, changes, s.shareNow())
	if err != nil {
		log.Printf("share policy preview: %v", err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, map[string]any{"groups": prev.Groups, "withdraws": prev.Withdraws, "ceiling": s.shareCeilingDays()})
}

// changedDescendants counts the units below ou whose effective value of one field differs between two
// snapshots: the "bulk descendant impact" a policy change records.
func changedDescendants(before, after ouPolicySnapshot, ou int64, field string) int {
	sub, err := before.graph.subtree(ou)
	if err != nil {
		return 0
	}
	n := 0
	for _, id := range sub {
		if id == ou {
			continue
		}
		b, errB := before.resolve(id)
		a, errA := after.resolve(id)
		if errA != nil || errB != nil {
			continue
		}
		switch {
		case field == "allowed" && a.ShareAllowed.Effective != b.ShareAllowed.Effective,
			field == "max_days" && a.ShareMaxDays.Effective != b.ShareMaxDays.Effective:
			n++
		}
	}
	return n
}

// PUT /api/admin/shares/policy/{ou}
//
// Saves one unit's own values. A change is audited as group.change on the unit, as reader export policy
// changes are, with {"field","from","to"} and the number of descendant units whose effective value
// changed; a save that changes nothing writes no row. With revoke set, the links the change withdraws are
// revoked (share.revoke, by "policy") so that switching sharing back on does not bring them back.
func (s *Server) apiAdminSharePolicySave(w http.ResponseWriter, r *http.Request, user string) {
	snap0, id, in, changes, ok := s.loadShareProposal(w, r)
	if !ok {
		return
	}
	// The links a switch-off withdraws are worked out before the transaction: the preview reads through
	// the store's own connection, and the SQLite pool has only one, which the transaction holds.
	var revokeIDs []int64
	if in.Revoke {
		prev, err := s.sharePolicyPreviewOf(snap0, id, changes, s.shareNow())
		if err != nil {
			log.Printf("share policy save: %v", err)
			jsonError(w, http.StatusInternalServerError, "database error")
			return
		}
		revokeIDs = prev.ids
	}
	type audit struct {
		detail map[string]any
		field  string
	}
	var audits []audit
	var before, after ouPolicySnapshot
	var revoked []int64
	notFound := false
	err := s.st.withOUMutation(func(e migExec) error {
		audits, notFound, revoked = nil, false, nil
		snap, err := s.st.loadOUPolicySnapshotFrom(e.ex)
		if err != nil {
			return err
		}
		if _, ok := snap.graph.nodes[id]; !ok {
			notFound = true
			return nil
		}
		// The revoke list was computed from snap0, outside the transaction. If another save changed the
		// tree or any unit's share policy in between, that list may be short, and a "revoke" save that
		// left withdrawn links unrevoked would let them come back later. Refuse instead; the caller
		// retries against the current state. A link created in that window is not caught by this; the
		// preview is shown to an administrator, who saves seconds later, and the next save covers it.
		if in.Revoke && !sameSharePolicyState(snap0, snap) {
			return errSharePolicyChanged
		}
		before = snap
		for _, c := range changes {
			from := sharePolicyFrom(snap.values[id], c.field)
			if equalPolicyValue(from, c.value) {
				continue
			}
			if _, err := e.exec(`UPDATE user_groups SET `+c.column+`=? WHERE id=?`, c.value, id); err != nil {
				return err
			}
			// The audited field is named for the feature, because reader export policy audits its own
			// "allowed" on the same action and the two must be told apart.
			audits = append(audits, audit{field: c.field, detail: map[string]any{"field": "share_" + c.field,
				"from": auditPolicyValue(c.field, from), "to": auditPolicyValue(c.field, c.value)}})
		}
		after, err = s.st.loadOUPolicySnapshotFrom(e.ex)
		if err != nil {
			return err
		}
		// The revocation is part of the same transaction: a failure here saves nothing, and the caller
		// answers 500 rather than a save that withdrew no links.
		now := shareInstant(s.shareNow())
		for _, sid := range revokeIDs {
			res, err := e.exec(`UPDATE shares SET revoked_at=?,passcode_sealed=NULL WHERE id=? AND revoked_at IS NULL`, now, sid)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				revoked = append(revoked, sid)
			}
		}
		return nil
	})
	switch {
	case errors.Is(err, errSharePolicyChanged):
		shareRefusal(w, http.StatusConflict, "policy_changed", nil)
		return
	case err != nil:
		log.Printf("share policy save: %v", err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	case notFound:
		shareRefusal(w, http.StatusNotFound, "ou_not_found", nil)
		return
	}
	// Audited after the commit, one row per link.
	s.shareState().guard.forget(revoked...)
	for _, sid := range revoked {
		s.recordChange(r, user, AuditShareRevoke, "share", itoa64(sid), map[string]any{"by": "policy"})
	}
	for _, a := range audits {
		a.detail["descendants_changed"] = changedDescendants(before, after, id, a.field)
		if a.field == "allowed" && in.Revoke {
			a.detail["revoked"] = len(revoked)
		}
		s.recordChange(r, user, AuditGroupChange, "group", itoa64(id), a.detail)
	}
	counts, _ := s.st.liveShareCountsByOU(s.shareNow())
	e, found := sharePolicyEntryFor(sharePolicyEntries(after, counts), id)
	if !found {
		shareRefusal(w, http.StatusNotFound, "ou_not_found", nil)
		return
	}
	writeJSON(w, map[string]any{"group": e, "revoked": len(revoked), "ceiling": s.shareCeilingDays()})
}

var errSharePolicyChanged = errors.New("share policy changed since the preview")

// sameSharePolicyState reports whether two snapshots agree on everything a share policy preview depends
// on: the shape of the tree and every unit's own share values.
func sameSharePolicyState(a, b ouPolicySnapshot) bool {
	if len(a.graph.nodes) != len(b.graph.nodes) {
		return false
	}
	eqBool := func(x, y *bool) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	eqInt := func(x, y *int) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	for id, n := range a.graph.nodes {
		m, ok := b.graph.nodes[id]
		if !ok || m.parent != n.parent || m.isDefault != n.isDefault {
			return false
		}
		if !eqBool(a.values[id].shareAllowed, b.values[id].shareAllowed) ||
			!eqInt(a.values[id].shareMaxDays, b.values[id].shareMaxDays) {
			return false
		}
	}
	return true
}

// sharePolicyEntryFor finds one unit in a list of entries.
func sharePolicyEntryFor(entries []sharePolicyEntry, id int64) (sharePolicyEntry, bool) {
	for _, e := range entries {
		if e.ID == id {
			return e, true
		}
	}
	return sharePolicyEntry{}, false
}
