package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The audit source switch: what people did, what the system did, or both. It is a parameter of its
// own rather than a mapping onto actor / not_actor, because those are single-valued and the console
// lets an admin set them too: "system" and a typed actor filter must AND, and a typed not_actor must
// survive the switch. A dedicated filter composes with every other one.

const auditSourceType = "srcsw"

func seedAuditSources(t *testing.T, st *Store) {
	t.Helper()
	for _, e := range []AuditEntry{
		{Actor: "alice", Action: AuditLogin, TargetType: auditSourceType, TargetID: "a"},
		{Actor: "bob", Action: AuditLogin, TargetType: auditSourceType, TargetID: "b"},
		{Actor: "", Action: AuditLogin, TargetType: auditSourceType, TargetID: "token"}, // a token holder: a machine, not the system
		{Actor: "system", Action: AuditLogin, TargetType: auditSourceType, TargetID: "s1"},
		{Actor: "system", Action: AuditLogin, TargetType: auditSourceType, TargetID: "s2"},
	} {
		st.WriteAudit(e)
	}
}

func forAuditDrivers(t *testing.T, fn func(t *testing.T, st *Store)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		fn(t, newTestStore(t))
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		// No table reset: the rows are told apart by their own target type, so a parallel audit test
		// on the shared database cannot disturb this one.
		st := pgStore(t)
		t.Cleanup(func() { _, _ = st.exec(`DELETE FROM audit_log WHERE target_type = ?`, auditSourceType) })
		fn(t, st)
	})
}

func TestAuditSourceFilter(t *testing.T) {
	t.Parallel()
	forAuditDrivers(t, func(t *testing.T, st *Store) {
		seedAuditSources(t, st)
		count := func(f AuditFilter) int {
			f.TargetType = auditSourceType
			_, total := st.ListAudit(f)
			return total
		}
		cases := []struct {
			name string
			f    AuditFilter
			want int
		}{
			{"unset is everything", AuditFilter{}, 5},
			{"all", AuditFilter{Source: AuditSourceAll}, 5},
			{"people keeps token callers and drops system", AuditFilter{Source: AuditSourcePeople}, 3},
			{"system", AuditFilter{Source: AuditSourceSystem}, 2},
			{"people AND a typed actor", AuditFilter{Source: AuditSourcePeople, Actor: "alice"}, 1},
			{"system AND a typed actor is empty", AuditFilter{Source: AuditSourceSystem, Actor: "alice"}, 0},
			{"system AND actor system", AuditFilter{Source: AuditSourceSystem, Actor: "system"}, 2},
			{"people AND a typed not_actor", AuditFilter{Source: AuditSourcePeople, NotActor: "alice"}, 2},
			{"system AND a typed not_actor", AuditFilter{Source: AuditSourceSystem, NotActor: "alice"}, 2},
		}
		for _, c := range cases {
			if got := count(c.f); got != c.want {
				t.Errorf("%s: got %d, want %d", c.name, got, c.want)
			}
		}
	})
}

func TestAuditAPISource(t *testing.T) {
	t.Parallel()
	s := auditServer(t)
	s.st.UpsertUser(User{Username: "admin", PasswordHash: mustHash("admin-password-here"), Role: "admin"})
	seedAuditSources(t, s.st)
	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.apiAdminAudit(rec, httptest.NewRequest(http.MethodGet, "/api/admin/audit?target_type="+auditSourceType+"&"+q, nil), "admin")
		return rec
	}
	for q, total := range map[string]string{
		"":                          `"total":5`, // no source: every row, so an older client is unchanged
		"source=people":             `"total":3`,
		"source=system":             `"total":2`,
		"source=all":                `"total":5`,
		"source=system&actor=alice": `"total":0`,
	} {
		if rec := get(q); rec.Code != 200 || !strings.Contains(rec.Body.String(), total) {
			t.Errorf("?%s: %d, want %s in %.200s", q, rec.Code, total, rec.Body.String())
		}
	}
	// An unknown source is refused rather than read as "all": that would show the rows the reader
	// meant to hide.
	if rec := get("source=bots"); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown source answered %d, want 400", rec.Code)
	}
}
