package app

import (
	"errors"
	"strconv"
	"testing"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/appplatform"
)

// A repair the evidence does not support answers 409 with its own code, not the generic 503. Every other class of
// error, and every other action, keeps its status: the mapping fails to the generic 503 (closed).
func TestRepairRefusalHasItsOwnCode(t *testing.T) {
	t.Parallel()
	refused := platformSameReleaseRefusal(appplatform.ActionRepair, "source", errAppPlatformStageEvidence, true)
	if status, code := platformManagementStatus(refused); status != 409 || code != "app_platform_repair_unavailable" {
		t.Fatalf("a refused repair answers %d %s", status, code)
	}
	// No roll back is available: the refusal keeps the class it had.
	if status, code := platformManagementStatus(platformSameReleaseRefusal(appplatform.ActionRepair, "source", errAppPlatformStageEvidence, false)); status != 503 || code != "app_platform_unavailable" {
		t.Fatalf("a repair refusal with no roll back answers %d %s", status, code)
	}
	if status, code := platformManagementStatus(platformSameReleaseRefusal(appplatform.ActionEnable, "source", errAppPlatformStageEvidence, true)); status != 503 || code != "app_platform_unavailable" {
		t.Fatalf("an enable review's evidence failure answers %d %s", status, code)
	}
	other := errors.New("database is locked")
	if status, code := platformManagementStatus(platformSameReleaseRefusal(appplatform.ActionRepair, "plan", other, true)); status != 503 || code != "app_platform_unavailable" {
		t.Fatalf("an infrastructure error answers %d %s", status, code)
	}
	// An inner class survives the wrap (%w): a trust change keeps its own code.
	if status, code := platformManagementStatus(platformSameReleaseRefusal(appplatform.ActionRepair, "plan", errAppPlatformTrustConflict, true)); status != 409 || code != "app_platform_package_untrusted" {
		t.Fatalf("a trust conflict answers %d %s", status, code)
	}
}

// failedStartedUpdate is a failed update the platform does not roll back itself (its target started) on an
// installation past its first generation, which is where a repair is otherwise offered. The generation is lifted
// consistently so the roll back's admission still holds.
func failedStartedUpdate(t *testing.T) *settleFixture {
	t.Helper()
	f := unstartedUpdateFixture(t, false)
	mustExec(t, f.s.st, `UPDATE app_platform_operation_effects SET stage='start',kind='update-start',state='reverted' WHERE operation_id=? AND stage='quiesce' AND effect_number=1`, f.op)
	target := scalar[int64](t, f.s.st, `SELECT target_generation FROM app_platform_operations WHERE id=?`, f.op)
	mustExec(t, f.s.st, `UPDATE app_platform_installations SET generation=generation+1 WHERE id=?`, f.lease.installationID)
	mustExec(t, f.s.st, `UPDATE app_platform_activations SET generation=generation+1 WHERE installation_id=? AND state='active'`, f.lease.installationID)
	mustExec(t, f.s.st, `UPDATE app_platform_operations SET source_generation=source_generation+1,target_generation=target_generation+1 WHERE id=?`, f.op)
	mustExec(t, f.s.st, `UPDATE app_platform_operation_effects SET receipt_json=REPLACE(receipt_json,?,?) WHERE operation_id=? AND stage='snapshot' AND effect_number=1`,
		`"target_generation":"`+strconv.FormatInt(target, 10)+`"`, `"target_generation":"`+strconv.FormatInt(target+1, 10)+`"`, f.op)
	return f
}

func consoleSettings(t *testing.T, f *settleFixture) platformInstallationSettings {
	t.Helper()
	settings, err := f.s.platformInstallationSettings(platformManagedFixtureSession(t, f.s), f.lease.installationID)
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

// After a failed update that started its target, the console offers the roll back and not a repair that cannot
// succeed.
func TestFailedUpdateOffersRollbackNotRepair(t *testing.T) {
	t.Parallel()
	f := failedStartedUpdate(t)
	settings := consoleSettings(t, f)
	if !settings.RollbackEligible {
		t.Fatalf("no roll back is offered for a failed update: phase %s, points %+v", settings.Phase, settings.Recovery.Points)
	}
	if settings.RepairEligible {
		t.Fatal("a repair that cannot succeed is offered next to the roll back")
	}
	// No verified recovery point: no roll back is offered.
	mustExec(t, f.s.st, `UPDATE app_platform_recovery_sets SET state='deleted' WHERE operation_id=?`, f.op)
	if consoleSettings(t, f).RollbackEligible {
		t.Fatal("a roll back is offered with no verified recovery point")
	}
}

// The roll back is offered only when its admission would accept it, and a repair is withheld only then. Each state
// below is one the old per-point check offered a roll back in and the review refused. Fails open towards the repair:
// when the roll back is not admissible, the repair is offered.
func TestRollbackNotOfferedWhereTheReviewRefusesIt(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(t *testing.T, f *settleFixture){
		"migration settling": func(t *testing.T, f *settleFixture) {
			mustExec(t, f.s.st, `INSERT INTO app_platform_operation_effects(effect_id,operation_id,stage,effect_number,kind,payload_sha256,runtime_id,controller_epoch,admitted_fence,observed_fence,state,receipt_json,created_ms,updated_ms)
				SELECT ?,?,'migrate',2,'migrate-data',payload_sha256,runtime_id,controller_epoch,admitted_fence,observed_fence,'unknown',receipt_json,created_ms,updated_ms
				FROM app_platform_operation_effects WHERE operation_id=? AND stage='migrate' AND effect_number=1`, platformFixtureID(7701), f.op, f.op)
		},
		"quota raise without a verdict": func(t *testing.T, f *settleFixture) {
			mustExec(t, f.s.st, `INSERT INTO app_platform_operation_effects(effect_id,operation_id,stage,effect_number,kind,payload_sha256,runtime_id,controller_epoch,admitted_fence,observed_fence,state,receipt_json,created_ms,updated_ms)
				SELECT ?,?,'validate',1,'set-data-quota',payload_sha256,runtime_id,controller_epoch,admitted_fence,observed_fence,'unknown',receipt_json,created_ms,updated_ms
				FROM app_platform_operation_effects WHERE operation_id=? AND stage='migrate' AND effect_number=1`, platformFixtureID(7702), f.op, f.op)
		},
		"checkpoint deletion decided": func(t *testing.T, f *settleFixture) {
			platformInsertDeleteCheckpointRow(t, f.s, f.op, recoverySetOf(t, f.s, f.op), "prepared", 2)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := failedStartedUpdate(t)
			if !consoleSettings(t, f).RollbackEligible {
				t.Fatal("fixture: no roll back is offered before the change")
			}
			mutate(t, f)
			settings := consoleSettings(t, f)
			if settings.RollbackEligible {
				t.Fatal("a roll back is offered that the review refuses")
			}
			for _, point := range settings.Recovery.Points {
				if point.RestoreEligible {
					t.Fatal("a point is offered for restore that the review refuses")
				}
			}
			if !settings.RepairEligible {
				t.Fatal("the repair is withheld although no roll back can be admitted")
			}
		})
	}
}

// After the platform's own roll back the set stays verified and retained. When the installation later needs recovery
// again, the roll back is not offered (the generation moved on) and the repair is.
func TestRepairStaysOfferedAfterAnAutomaticRollback(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	h := newMigrationHTTP(t, f)
	if n, err := f.s.autoRollBackUnstartedUpdates(t.Context()); err != nil || n != 1 {
		t.Fatalf("admitted %d: %v", n, err)
	}
	driveClaimedRollBack(t, f, scalar[string](t, f.s.st, `SELECT id FROM app_platform_operations WHERE installation_id=? AND action='restore'`, f.lease.installationID))
	expectRolledBack(t, f, h)
	mustExec(t, f.s.st, `UPDATE app_platform_installations SET phase='recovery_required' WHERE id=?`, f.lease.installationID)
	if scalar[string](t, f.s.st, `SELECT state FROM app_platform_recovery_sets WHERE operation_id=?`, f.op) != "verified" {
		t.Fatal("fixture: the recovery set did not stay verified")
	}
	settings := consoleSettings(t, f)
	if settings.RollbackEligible {
		t.Fatal("a roll back is offered onto a generation the set no longer belongs to")
	}
	if !settings.RepairEligible {
		t.Fatal("the repair is withheld after an automatic roll back")
	}
}

// A failed update that ended at the snapshot stage is one a repair resolves: the roll back being admissible does not
// withhold it.
func TestRepairIsNotWithheldForACheckpointRefusal(t *testing.T) {
	t.Parallel()
	f := failedStartedUpdate(t)
	mustExec(t, f.s.st, `UPDATE app_platform_operations SET error_code='checkpoint_incomplete' WHERE id=?`, f.op)
	settings := consoleSettings(t, f)
	if !settings.RollbackEligible {
		t.Fatal("fixture: the roll back is not admissible, so the check below proves nothing")
	}
	if !settings.RepairEligible {
		t.Fatal("the repair is withheld for an ending the repair resolves")
	}
	// The repair refusal reads the same predicate: it does not redirect to a roll back the console does not withhold
	// the repair for.
	dek, err := f.s.dek()
	if err != nil {
		t.Fatal(err)
	}
	e := f.s.st.poolExec()
	runtime, seed, err := f.s.platformDataRuntime(e, scalar[string](t, f.s.st, `SELECT controller_epoch FROM app_platform_installations WHERE id=?`, f.lease.installationID), dek)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(seed)
	now, _ := platformDatabaseNow(e)
	if admissible, resolves := platformRollbackFor(e, f.lease.installationID, recoverySetOf(t, f.s, f.op), runtime, now); !admissible || !resolves {
		t.Fatalf("fixture: admissible=%v repairResolves=%v", admissible, resolves)
	}
	if platformRollbackAvailable(e, f.lease.installationID, runtime, now) {
		t.Fatal("a refused repair is redirected to a roll back the repair resolves instead")
	}
}
