package app

import (
	"fmt"
	"strings"
)

// The surfaces of the machine API and MCP (ADR 0054, "Separate switches"). The two share one permission
// vocabulary, one token store and one audit trail, but they are separate products with separate switches: a
// portal switch and an OU level each. An account token carries the surfaces it may be used on.

const (
	surfaceMCP = "mcp"
	surfaceAPI = "api"
)

// surfaceNames is every surface in its canonical order.
var surfaceNames = []string{surfaceMCP, surfaceAPI}

// setAPIEnabled is the portal-wide switch of account-token use on /api/v1 (a meta key). It is off by
// default. Machine tokens are not an account's access and are not affected by it.
const setAPIEnabled = "api_enabled"

func (s *Server) apiEnabled() bool { return s.switchOn(setAPIEnabled, false) }

// surfaceEnabled is the portal switch of one surface.
func (s *Server) surfaceEnabled(surface string) bool {
	if surface == surfaceAPI {
		return s.apiEnabled()
	}
	return s.mcpEnabled()
}

// surfaceSet is a set of surfaces.
type surfaceSet map[string]bool

// parseSurfaceList validates a requested list: every entry a known surface, no duplicates, at least one.
func parseSurfaceList(list []string) (surfaceSet, error) {
	if len(list) == 0 {
		return nil, fmt.Errorf("at least one surface is required")
	}
	out := surfaceSet{}
	for _, v := range list {
		if v != surfaceMCP && v != surfaceAPI {
			return nil, fmt.Errorf("unknown surface %q", v)
		}
		if out[v] {
			return nil, fmt.Errorf("surface %q is listed twice", v)
		}
		out[v] = true
	}
	return out, nil
}

// String is the stored form: the canonical order, comma separated ("mcp", "api" or "mcp,api").
func (set surfaceSet) String() string {
	var names []string
	for _, n := range surfaceNames {
		if set[n] {
			names = append(names, n)
		}
	}
	return strings.Join(names, ",")
}

// List is the canonical list.
func (set surfaceSet) List() []string {
	out := []string{}
	for _, n := range surfaceNames {
		if set[n] {
			out = append(out, n)
		}
	}
	return out
}

// surfacesOfToken reads the surfaces an account credential carries. NULL (stored as "") means mcp only,
// which is every credential created before the field existed. An OAuth credential is an MCP client's and is
// mcp only whatever is stored. A stored value that cannot be read carries nothing, never everything.
func surfacesOfToken(kind, stored string) surfaceSet {
	if kind == mcpKindOAuth || stored == "" {
		return surfaceSet{surfaceMCP: true}
	}
	set, err := parseSurfaceList(strings.Split(stored, ","))
	if err != nil {
		return surfaceSet{}
	}
	return set
}

// Carries reports whether the credential may be used on the surface.
func (t AccountToken) Carries(surface string) bool {
	return surfacesOfToken(t.Kind, t.Surfaces)[surface]
}
