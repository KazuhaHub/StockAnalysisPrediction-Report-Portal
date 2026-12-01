package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// Effective access: one account's answer to "what may this person read, run, export and open",
// resolved from the same role, OU chain, account flag and grants the request-time gates use. It is a
// preview, never a gate: the gates keep their own reads, and nothing here is consulted by them.
//
// The edit dialog previews a draft, so the role and OU in the request override the saved ones. A new
// account has no username yet and is previewed from its role and OU alone.

type accessOU struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Inherited is true when the account names no OU and is governed by the Default OU.
	Inherited bool `json:"inherited,omitempty"`
}

type accessVersion struct {
	Name       string `json:"name"`
	Label      string `json:"label"`
	Visibility string `json:"visibility"`
}

type accessTarget struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Surfaces string `json:"surfaces"`
}

type accessApp struct {
	Key      string   `json:"key"`
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	Open     bool     `json:"open"`
	SourceOU accessOU `json:"source_ou"`
}

type userAccessView struct {
	Username   string   `json:"username"`
	Role       string   `json:"role"`
	Active     bool     `json:"active"`
	OU         accessOU `json:"ou"`
	Manage     bool     `json:"manage"`
	EditReport bool     `json:"edit_report"`
	Read       struct {
		// Scope is "all" (no version or audience filter) or "granted" (version grants plus each
		// version's visibility).
		Scope string `json:"scope"`
		// Reason is why: "admin", "unrestricted", "ou" (an OU in the chain restricts) or "account"
		// (the account row restricts, as self-registration does).
		Reason       string          `json:"reason"`
		RestrictedBy accessOU        `json:"restricted_by"`
		Versions     []accessVersion `json:"versions"`
		// GrantSource is "account", "ou" or "none"; GrantOU names the OU when it is "ou".
		GrantSource string   `json:"grant_source,omitempty"`
		GrantOU     accessOU `json:"grant_ou"`
	} `json:"read"`
	Run struct {
		Allowed bool `json:"allowed"`
		// Targets is nil when every target may be run (unrestricted), else the allow-list.
		Targets *[]accessTarget `json:"targets"`
		Quota   *ouRunQuota     `json:"quota"`
	} `json:"run"`
	Export struct {
		Allowed   bool     `json:"allowed"`
		Unlimited bool     `json:"unlimited"`
		SourceOU  accessOU `json:"source_ou"`
	} `json:"export"`
	Apps []accessApp `json:"apps"`
}

var errAccessUnknownOU = errors.New("unknown OU")

type accessDraft struct {
	Username     string  `json:"username"`
	Role         *string `json:"role"`
	PrimaryGroup *int64  `json:"primary_group"`
}

func (s *Server) effectiveAccess(in accessDraft) (userAccessView, error) {
	var out userAccessView
	snapEx, end := s.st.beginReadSnapshot(context.Background())
	defer end()
	ex := snapEx.ex

	var sub ouSubject
	var snap ouPolicySnapshot
	var err error
	if in.Username != "" {
		if sub, snap, err = s.st.loadOUPolicySubjectFrom(ex, in.Username); err != nil {
			return out, err
		}
	} else {
		if snap, err = s.st.loadOUPolicySnapshotFrom(ex); err != nil {
			return out, err
		}
		sub = ouSubject{Role: "user", Active: true}
	}
	if in.Role != nil {
		sub.Role = validRole(*in.Role)
	}
	if in.PrimaryGroup != nil {
		sub.AssignedOU = *in.PrimaryGroup
	}
	if sub.AssignedOU != 0 {
		if _, ok := snap.graph.nodes[sub.AssignedOU]; !ok {
			return out, errAccessUnknownOU
		}
	}
	sub.EffectiveOU = sub.AssignedOU
	if sub.EffectiveOU == 0 {
		sub.EffectiveOU = snap.graph.defaultID
	}
	ou := func(id int64) accessOU {
		if id == 0 {
			return accessOU{}
		}
		return accessOU{ID: id, Name: snap.graph.nodes[id].name}
	}
	policies, err := snap.resolve(sub.EffectiveOU)
	if err != nil {
		return out, err
	}

	out.Username, out.Role, out.Active = sub.Username, sub.Role, sub.Active
	out.OU = ou(sub.EffectiveOU)
	out.OU.Inherited = sub.AssignedOU == 0
	out.Manage = can(sub.Role, PermManage)
	out.EditReport = can(sub.Role, PermEditReport)
	unrestricted, err := unrestrictedViewer(sub, snap)
	if err != nil {
		return out, err
	}

	registry := s.st.versionsFrom(snapEx)
	out.Read.Versions = []accessVersion{}
	asView := func(v ReportVersion) accessVersion {
		vis := string(v.Visibility)
		if vis == "" {
			vis = string(VisibilityOwner)
		}
		return accessVersion{Name: v.Name, Label: v.Label, Visibility: vis}
	}
	switch {
	case out.Manage:
		out.Read.Scope, out.Read.Reason = "all", "admin"
	case unrestricted:
		out.Read.Scope, out.Read.Reason = "all", "unrestricted"
	case policies.Restricted.Effective:
		out.Read.Scope, out.Read.Reason = "granted", "ou"
		out.Read.RestrictedBy = ou(policies.Restricted.SourceOU)
	default:
		out.Read.Scope, out.Read.Reason = "granted", "account"
	}
	if out.Read.Scope == "all" {
		for _, v := range registry {
			out.Read.Versions = append(out.Read.Versions, asView(v))
		}
	} else {
		names, source, err := s.st.grantedVersionsSourced(ex, sub, snap)
		if err != nil {
			return out, err
		}
		for _, v := range registry {
			if slices.Contains(names, v.Name) {
				out.Read.Versions = append(out.Read.Versions, asView(v))
			}
		}
		switch {
		case source.Account:
			out.Read.GrantSource = "account"
		case source.OU != 0 && len(names) > 0:
			out.Read.GrantSource, out.Read.GrantOU = "ou", ou(source.OU)
		default:
			out.Read.GrantSource = "none"
		}
	}

	// Run: the role decides whether at all; an unrestricted runner may run every target (runAllowed),
	// a restricted one only its OU chain's allow-list, and only a restricted one is quota-capped
	// (runQuotaCheck).
	out.Run.Allowed = can(sub.Role, PermRunBatch)
	var allowList []GroupTarget
	if out.Run.Allowed && !unrestricted {
		chain, err := snap.graph.policyChain(sub.EffectiveOU)
		if err != nil {
			return out, err
		}
		values, err := loadOUTargetPoliciesFrom(ex)
		if err != nil {
			return out, err
		}
		allowList = resolveOUTargetPolicy(chain, values).Effective
		if q := policies.Quota.Effective; q.Limit > 0 {
			out.Run.Quota = &q
		}
	}

	// Export mirrors readerExportPolicy. A deactivated account can do nothing at all.
	if !sub.Active {
		out.Run.Allowed = false
	} else if out.Manage {
		out.Export.Allowed, out.Export.Unlimited = true, true
	} else {
		out.Export.Allowed = policies.ExportAllowed.Effective
		out.Export.SourceOU = ou(policies.ExportAllowed.SourceOU)
	}
	end()

	// Reads below take their own connections, so they come after the snapshot is released.
	if out.Run.Allowed && !unrestricted {
		targets := make([]accessTarget, 0, len(allowList))
		for _, g := range allowList {
			if t, ok := s.st.GetTarget(g.TargetID); ok {
				targets = append(targets, accessTarget{ID: t.ID, Name: t.Name, Surfaces: g.Surfaces})
			}
		}
		out.Run.Targets = &targets
	}
	layout, err := s.appLayout()
	if err != nil {
		return out, err
	}
	out.Apps = make([]accessApp, 0, len(layout))
	for _, e := range layout {
		for _, a := range e.Access {
			if a.OU == sub.EffectiveOU {
				out.Apps = append(out.Apps, accessApp{Key: e.Key, Kind: e.Kind, Name: e.Name, Open: a.Effective && sub.Active,
					SourceOU: ou(a.SourceOU)})
			}
		}
	}
	return out, nil
}

// POST /api/admin/users/access-preview — what an account (saved, or the draft in the edit dialog)
// may read, run, export and open. Writes nothing.
func (s *Server) apiUserAccessPreview(w http.ResponseWriter, r *http.Request, _ string) {
	var in accessDraft
	if err := readJSON(r, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "bad json")
		return
	}
	in.Username = strings.TrimSpace(in.Username)
	out, err := s.effectiveAccess(in)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		jsonError(w, http.StatusNotFound, "no such account")
	case errors.Is(err, errAccessUnknownOU):
		jsonError(w, http.StatusBadRequest, "unknown OU")
	case err != nil:
		jsonError(w, http.StatusInternalServerError, "database error")
	default:
		writeJSON(w, out)
	}
}
