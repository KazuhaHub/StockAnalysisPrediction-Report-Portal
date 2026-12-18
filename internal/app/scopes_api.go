package app

import (
	"log"
	"net/http"
)

// GET /api/scopes — the permission registry (ADR 0054), for the screens that grant scopes: the machine
// token form, the personal token form and the OAuth consent page.
//
// resources lists every resource with its levels and, per kind of credential, the highest level that kind
// may hold ("" when it may hold none), so a form offers a machine token only what a machine may hold.
// machine_presets are the one-click grants of the machine token form. account describes the signed-in
// account: its unit's level and the scopes it can use right now, which is what a personal token or an
// approval may be granted.
func (s *Server) apiScopes(w http.ResponseWriter, _ *http.Request, user string) {
	resources := make([]map[string]any, 0, len(scopeRegistry))
	for _, res := range scopeRegistry {
		levels := make([]string, 0, len(res.Levels))
		for _, l := range res.Levels {
			levels = append(levels, l.String())
		}
		resources = append(resources, map[string]any{
			"name": res.Name, "levels": levels,
			"machine": res.Max[credMachine].String(), "account": res.Max[credAccount].String(), "app": res.Max[credApp].String(),
			"needs_run": res.NeedsRun, "needs_recurring": res.NeedsRecurring,
		})
	}
	presets := make([]map[string]any, 0, len(machineScopePresets))
	for _, p := range machineScopePresets {
		presets = append(presets, map[string]any{"key": p.Key, "scopes": p.Scopes})
	}
	acct := map[string]any{"level": mcpLevelOff, "grantable": []string{}, "enabled": s.mcpEnabled()}
	pol, err := s.mcpPolicyFor(user)
	if err != nil {
		log.Printf("scopes: policy for %s: %v", user, err)
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	acct["level"] = pol.Access
	if mcpLevelRank(pol.Access) > 0 {
		p := s.newPrincipal(&principal{kind: credAccount, user: user, level: pol.Access, grant: accountMaxGrant(pol.Access)})
		grantable := []string{}
		for _, sc := range allScopes() {
			if p.can(sc) {
				grantable = append(grantable, sc)
			}
		}
		acct["grantable"] = grantable
	}
	writeJSON(w, map[string]any{"levels": []string{"read", "write"}, "resources": resources, "machine_presets": presets, "account": acct})
}
