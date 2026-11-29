package app

import (
	"context"
	"testing"
)

func autoRollbackCount(t *testing.T, f *settleFixture) int {
	t.Helper()
	return scalar[int](t, f.s.st, `SELECT COUNT(*) FROM app_platform_operations WHERE installation_id=? AND action='restore'`, f.lease.installationID)
}

// A failed update that never started a target is rolled back by the platform: no administrator submits anything,
// and the application launches again on the source.
func testAutoRollbackOfAnUnstartedUpdate(t *testing.T, pg bool) {
	f := unstartedUpdateFixture(t, pg)
	h := newMigrationHTTP(t, f)
	if got := h.launch(); got == 200 {
		t.Fatal("fixture: the application launches before the roll back")
	}
	n, err := f.s.autoRollBackUnstartedUpdates(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("admitted %d automatic roll backs: %v", n, err)
	}
	restore := scalar[string](t, f.s.st, `SELECT id FROM app_platform_operations WHERE installation_id=? AND action='restore'`, f.lease.installationID)
	if scalar[int](t, f.s.st, `SELECT COUNT(*) FROM audit_log WHERE action='app_platform.operation_admitted' AND target_id=? AND actor='system'`, restore) != 1 {
		t.Fatal("the automatic roll back is not audited as the system's")
	}
	driveClaimedRollBack(t, f, restore)
	expectRolledBack(t, f, h)
	// The failed update stays in the history, ended for review with its reason.
	if got := scalar[string](t, f.s.st, `SELECT error_code FROM app_platform_operations WHERE id=?`, f.op); got != platformUpdateRecoveryCode {
		t.Fatalf("the failed update lost its reason: %q", got)
	}
}

func TestAutoRollbackOfAnUnstartedUpdateSQLite(t *testing.T) {
	t.Parallel()
	testAutoRollbackOfAnUnstartedUpdate(t, false)
}

func TestAutoRollbackOfAnUnstartedUpdatePostgres(t *testing.T) {
	t.Parallel()
	testAutoRollbackOfAnUnstartedUpdate(t, true)
}

// The platform submits at most one roll back per failed update, however often it ticks. Fails closed: a second
// tick admits nothing.
func TestAutoRollbackIsSubmittedOnce(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	for i := 0; i < 3; i++ {
		if _, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if got := autoRollbackCount(t, f); got != 1 {
		t.Fatalf("%d roll backs for one failed update", got)
	}
}

// An update that may have started a target is in doubt: no roll back is submitted, whichever way the doubt
// shows. Each guard fails closed (nothing admitted).
func TestAutoRollbackLeavesAnUpdateInDoubtToTheAdministrator(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]string{
		"start effect reverted": `UPDATE app_platform_operation_effects SET stage='start',kind='update-start',state='reverted' WHERE operation_id=? AND stage='quiesce' AND effect_number=1`,
		"removal unknown":       `UPDATE app_platform_operation_effects SET state='unknown' WHERE operation_id=? AND stage='migrate' AND effect_number=1`,
		"stop prepared":         `UPDATE app_platform_operation_effects SET state='prepared' WHERE operation_id=? AND stage='quiesce' AND effect_number=1`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := unstartedUpdateFixture(t, false)
			mustExec(t, f.s.st, mutate, f.op)
			if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 0 {
				t.Fatalf("admitted %d roll backs of an update in doubt: %v", n, err)
			}
			if got := autoRollbackCount(t, f); got != 0 {
				t.Fatalf("%d roll backs exist", got)
			}
		})
	}
}

// An image load with no verdict blocks every operation that starts a backend: the roll back waits (closed) and is
// admitted on the tick after the load settles.
func TestAutoRollbackWaitsForAnImageLoadInDoubt(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	mustExec(t, f.s.st, `INSERT INTO app_platform_operation_effects(effect_id,operation_id,stage,effect_number,kind,payload_sha256,runtime_id,controller_epoch,admitted_fence,observed_fence,state,receipt_json,created_ms,updated_ms)
		SELECT ?,?,'stage',1,'load_image',payload_sha256,runtime_id,controller_epoch,admitted_fence,observed_fence,'unknown',receipt_json,created_ms,updated_ms
		FROM app_platform_operation_effects WHERE operation_id=? AND stage='quiesce' AND effect_number=1`, platformFixtureID(7601), f.op, f.op)
	if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 0 {
		t.Fatalf("admitted %d roll backs over an unsettled load: %v", n, err)
	}
	mustExec(t, f.s.st, `UPDATE app_platform_operation_effects SET state='reverted' WHERE effect_id=?`, platformFixtureID(7601))
	if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 1 {
		t.Fatalf("admitted %d roll backs after the load settled: %v", n, err)
	}
}

// A paused restore queue holds the roll back (closed); the administrator's pause is honoured.
func TestAutoRollbackHonoursThePause(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	mustExec(t, f.s.st, `UPDATE meta SET v='1' WHERE k='app_platform_restore_paused'`)
	if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 0 {
		t.Fatalf("admitted %d roll backs while paused: %v", n, err)
	}
}

// An update that is not the installation's latest operation is not rolled back: a later operation means somebody
// already acted.
func TestAutoRollbackSkipsAnUpdateThatIsNotTheLatest(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	_, _ = seedRollbackOnto(t, f.s, f.op)
	if n, err := f.s.autoRollBackUnstartedUpdates(context.Background()); err != nil || n != 0 {
		t.Fatalf("admitted %d roll backs of a superseded update: %v", n, err)
	}
}
