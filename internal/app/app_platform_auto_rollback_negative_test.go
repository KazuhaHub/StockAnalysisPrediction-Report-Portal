package app

import (
	"context"
	"testing"
)

// Every state below is one in which the update is not the never-started case or the installation cannot take a restore.
// Each guard fails closed: no roll back is admitted, by the tick and by the direct admission alike.
func TestAutoRollbackNegativeStates(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]string{
		"installation disabled":      `UPDATE app_platform_installations SET desired_state='disabled' WHERE id=(SELECT installation_id FROM app_platform_operations WHERE id=?)`,
		"installation not recovery":  `UPDATE app_platform_installations SET phase='disabled' WHERE id=(SELECT installation_id FROM app_platform_operations WHERE id=?)`,
		"update epoch differs":       `UPDATE app_platform_operations SET controller_epoch='00000000-0000-4000-8000-0000000099ff' WHERE id=?`,
		"migration effect":           `INSERT INTO app_platform_operation_effects(effect_id,operation_id,stage,effect_number,kind,payload_sha256,runtime_id,controller_epoch,admitted_fence,observed_fence,state,receipt_json,created_ms,updated_ms) SELECT '00000000-0000-4000-8000-000000007801',operation_id,'migrate',2,'migrate-data',payload_sha256,runtime_id,controller_epoch,admitted_fence,observed_fence,'applied',receipt_json,created_ms,updated_ms FROM app_platform_operation_effects WHERE operation_id=? AND stage='quiesce' AND effect_number=1`,
		"release fails verification": `UPDATE app_platform_releases SET descriptor=CAST('x' AS BLOB) WHERE sha256=(SELECT release_sha256 FROM app_platform_recovery_sets WHERE operation_id=?)`,
		"recovery set not verified":  `UPDATE app_platform_recovery_sets SET state='review_required' WHERE operation_id=?`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := unstartedUpdateFixture(t, false)
			mustExec(t, f.s.st, mutate, f.op)
			if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 0 {
				t.Fatalf("the tick admitted %d roll backs: %v", n, err)
			}
			if ok, _ := f.s.autoRollBackUnstartedUpdate(context.Background(), f.op, f.lease.installationID); ok {
				t.Fatal("the direct admission accepted it")
			}
			if got := autoRollbackCount(t, f); got != 0 {
				t.Fatalf("%d roll backs exist", got)
			}
		})
	}
}

// An administrator who is gone, demoted or deactivated is not acted as: the roll back is still admitted (the
// application must come back), recorded with no account, and the audit says the administrator was unavailable.
func TestAutoRollbackDoesNotImpersonateAnUnavailableAdministrator(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]string{
		"plan account removed": `UPDATE app_platform_review_plans SET username=NULL WHERE id=(SELECT review_plan_id FROM app_platform_operations WHERE id=?)`,
		"account demoted":      `UPDATE users SET role='user' WHERE username=(SELECT p.username FROM app_platform_operations o JOIN app_platform_review_plans p ON p.id=o.review_plan_id WHERE o.id=?)`,
		"account expired":      `UPDATE users SET expires_at='2000-01-01' WHERE username=(SELECT p.username FROM app_platform_operations o JOIN app_platform_review_plans p ON p.id=o.review_plan_id WHERE o.id=?)`,
		"account deactivated":  `UPDATE users SET active=0 WHERE username=(SELECT p.username FROM app_platform_operations o JOIN app_platform_review_plans p ON p.id=o.review_plan_id WHERE o.id=?)`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := unstartedUpdateFixture(t, false)
			h := newMigrationHTTP(t, f)
			updateScope := scalar[string](t, f.s.st, `SELECT actor_scope FROM app_platform_operations WHERE id=?`, f.op)
			mustExec(t, f.s.st, mutate, f.op)
			if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 1 {
				t.Fatalf("admitted %d: %v", n, err)
			}
			if scalar[int](t, f.s.st, `SELECT COUNT(*) FROM app_platform_review_plans p JOIN app_platform_operations o ON o.review_plan_id=p.id WHERE o.action='restore' AND p.username IS NULL AND p.consumed_ms IS NOT NULL`) != 1 {
				t.Fatal("the plan names an account")
			}
			if scalar[int](t, f.s.st, `SELECT COUNT(*) FROM audit_log WHERE action='app_platform.operation_admitted' AND actor='system' AND detail LIKE '%"update_administrator":"unavailable"%'`) != 1 {
				t.Fatal("the audit does not say the administrator was unavailable")
			}
			restore := scalar[string](t, f.s.st, `SELECT id FROM app_platform_operations WHERE installation_id=? AND action='restore'`, f.lease.installationID)
			driveClaimedRollBack(t, f, restore)
			// No half an identity stays on the plan: nothing of the update administrator's scope, account or authority.
			if scalar[int](t, f.s.st, `SELECT COUNT(*) FROM app_platform_review_plans p JOIN app_platform_operations o ON o.review_plan_id=p.id WHERE o.action='restore' AND p.account_created='system' AND p.account_generation=0 AND o.actor_scope=p.actor_scope AND p.actor_scope<>?`, updateScope) != 1 {
				t.Fatal("the plan keeps part of the administrator's identity")
			}
			if name != "account deactivated" && name != "account expired" { // the fixture session itself belongs to that account
				expectRolledBack(t, f, h)
			}
		})
	}
}

// The tick between an administrator's review and commit wins: the administrator's own admission then sees an
// unfinished operation and is refused, so both never run.
func TestAutoRollbackTickBetweenAdministratorReviewAndCommit(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	h := newMigrationHTTP(t, f)
	const plans, operations = "/api/admin/app-platform/plans", "/api/admin/app-platform/operations"
	set := recoverySetOf(t, f.s, f.op)
	review := h.json(h.post(plans, `{"action":"restore","installation_id":"`+f.lease.installationID+`","recovery_set_id":"`+set+`"}`), 200)
	if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 1 {
		t.Fatalf("admitted %d: %v", n, err)
	}
	refused := h.post(operations, `{"plan_id":"`+h.str(review, "plan_id")+`","plan_sha256":"`+h.str(review, "plan_sha256")+`","idempotency_key":"`+platformFixtureID(7810)+`"}`)
	if refused.Code == 202 {
		t.Fatal("the administrator's roll back was admitted next to the platform's")
	}
	if got := autoRollbackCount(t, f); got != 1 {
		t.Fatalf("%d roll backs", got)
	}
}

// An administrator's roll back that is already admitted wins: the tick adds nothing.
func TestAutoRollbackAdministratorFirstThenTick(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	h := newMigrationHTTP(t, f)
	const plans, operations = "/api/admin/app-platform/plans", "/api/admin/app-platform/operations"
	set := recoverySetOf(t, f.s, f.op)
	review := h.json(h.post(plans, `{"action":"restore","installation_id":"`+f.lease.installationID+`","recovery_set_id":"`+set+`"}`), 200)
	h.json(h.post(operations, `{"plan_id":"`+h.str(review, "plan_id")+`","plan_sha256":"`+h.str(review, "plan_sha256")+`","idempotency_key":"`+platformFixtureID(7811)+`"}`), 202)
	if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 0 {
		t.Fatalf("the tick admitted %d next to the administrator's roll back: %v", n, err)
	}
	if got := autoRollbackCount(t, f); got != 1 {
		t.Fatalf("%d roll backs", got)
	}
}

// The idempotency key holds after the roll back finished and after it failed: the platform does not submit a second
// one, even when the direct admission is called past the candidate filter.
func TestAutoRollbackKeyHoldsAfterTheRollbackEnds(t *testing.T) {
	t.Parallel()
	for _, ending := range []string{"finished", "failed"} {
		t.Run(ending, func(t *testing.T) {
			t.Parallel()
			f := unstartedUpdateFixture(t, false)
			h := newMigrationHTTP(t, f)
			if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 1 {
				t.Fatalf("admitted %d: %v", n, err)
			}
			restore := scalar[string](t, f.s.st, `SELECT id FROM app_platform_operations WHERE installation_id=? AND action='restore'`, f.lease.installationID)
			if ending == "finished" {
				driveClaimedRollBack(t, f, restore)
				expectRolledBack(t, f, h)
			} else {
				mustExec(t, f.s.st, `UPDATE app_platform_operations SET stage='recovery_required',completed_ms=updated_ms,error_code='update_recovery_required' WHERE id=?`, restore)
			}
			if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 0 {
				t.Fatalf("the tick admitted %d more: %v", n, err)
			}
			if ok, _ := f.s.autoRollBackUnstartedUpdate(context.Background(), f.op, f.lease.installationID); ok {
				t.Fatal("the direct admission submitted a second roll back")
			}
			if got := autoRollbackCount(t, f); got != 1 {
				t.Fatalf("%d roll backs", got)
			}
		})
	}
}
