package app

import (
	"errors"
	"testing"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/appplatform"
)

// A repair the evidence does not support answers 409 with its own code, not the generic 503. Every other class of
// error, and every other action, keeps its status: the mapping fails to the generic 503 (closed).
func TestRepairRefusalHasItsOwnCode(t *testing.T) {
	t.Parallel()
	refused := platformSameReleaseRefusal(appplatform.ActionRepair, "source", errAppPlatformStageEvidence)
	if status, code := platformManagementStatus(refused); status != 409 || code != "app_platform_repair_unavailable" {
		t.Fatalf("a refused repair answers %d %s", status, code)
	}
	if status, code := platformManagementStatus(platformSameReleaseRefusal(appplatform.ActionEnable, "source", errAppPlatformStageEvidence)); status != 503 || code != "app_platform_unavailable" {
		t.Fatalf("an enable review's evidence failure answers %d %s", status, code)
	}
	other := errors.New("database is locked")
	if status, code := platformManagementStatus(platformSameReleaseRefusal(appplatform.ActionRepair, "plan", other)); status != 503 || code != "app_platform_unavailable" {
		t.Fatalf("an infrastructure error answers %d %s", status, code)
	}
}

// After a failed update that started its target, the console offers the roll back and not a repair that cannot
// succeed. Fails closed: with the point not restorable, neither is claimed to be offered by the roll back.
func TestFailedUpdateOffersRollbackNotRepair(t *testing.T) {
	t.Parallel()
	f := unstartedUpdateFixture(t, false)
	session := platformManagedFixtureSession(t, f.s)
	// Make the failure one the platform does not roll back itself: a started target.
	mustExec(t, f.s.st, `UPDATE app_platform_operation_effects SET stage='start',kind='update-start',state='reverted' WHERE operation_id=? AND stage='quiesce' AND effect_number=1`, f.op)
	// An installation past its first generation is one a repair is otherwise offered for.
	mustExec(t, f.s.st, `UPDATE app_platform_installations SET generation=generation+1 WHERE id=?`, f.lease.installationID)
	settings, err := f.s.platformInstallationSettings(session, f.lease.installationID)
	if err != nil {
		t.Fatal(err)
	}
	if !settings.RollbackEligible {
		t.Fatalf("no roll back is offered for a failed update: phase %s, points %+v", settings.Phase, settings.Recovery.Points)
	}
	if settings.RepairEligible {
		t.Fatal("a repair that cannot succeed is offered next to the roll back")
	}
	// The recovery point is no longer verified: no roll back, so nothing is withheld from the repair's own rules.
	mustExec(t, f.s.st, `UPDATE app_platform_recovery_sets SET state='deleted' WHERE operation_id=?`, f.op)
	settings, err = f.s.platformInstallationSettings(session, f.lease.installationID)
	if err != nil {
		t.Fatal(err)
	}
	if settings.RollbackEligible {
		t.Fatal("a roll back is offered with no verified recovery point")
	}
}
