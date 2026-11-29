package app

import (
	"context"
	"testing"
)

// An administrator's own roll back that fails early leaves the generation and the recovery set exactly as they were,
// so every other guard still passes. Only the newer-operation guard tells the tick that somebody already acted: it must
// not submit a second roll back behind the administrator's failed one.
func TestAutoRollbackDoesNotFollowAnAdministratorsFailedRollback(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	h := newMigrationHTTP(t, f)
	const plans, operations = "/api/admin/app-platform/plans", "/api/admin/app-platform/operations"
	set := recoverySetOf(t, f.s, f.op)
	review := h.json(h.post(plans, `{"action":"restore","installation_id":"`+f.lease.installationID+`","recovery_set_id":"`+set+`"}`), 200)
	commit := h.json(h.post(operations, `{"plan_id":"`+h.str(review, "plan_id")+`","plan_sha256":"`+h.str(review, "plan_sha256")+`","idempotency_key":"`+platformFixtureID(7820)+`"}`), 202)
	// It failed before it did anything.
	mustExec(t, f.s.st, `UPDATE app_platform_operations SET stage='recovery_required',completed_ms=updated_ms,error_code='update_recovery_required' WHERE id=?`, h.str(commit, "operation_id"))
	if scalar[string](t, f.s.st, `SELECT state FROM app_platform_recovery_sets WHERE operation_id=?`, f.op) != "verified" {
		t.Fatal("fixture: the recovery set changed")
	}
	if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 0 {
		t.Fatalf("the tick submitted %d roll backs behind the administrator's failed one: %v", n, err)
	}
	if got := autoRollbackCount(t, f); got != 1 {
		t.Fatalf("%d roll backs", got)
	}
}
