package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/appplatform"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/transport"
)

// resized is the target the runner reports after the operator changed its sizing.
func resized(target *platformManagedInstallTarget) *platformManagedInstallTarget {
	changed := *target
	changed.Profile.Capacity = transport.ManagedRuntimeCapacity{MemoryMiB: "7", CPUMillis: "7", DiskBytes: "7", ImageStoreBytes: "107374182400", RunningBackends: "9"}
	changed.NetworkProfile.ActiveRequests += 3
	changed.NetworkProfile.CacheEntries += 5
	return &changed
}

// A set-data-quota review created before the operator changed the runner's sizing still commits.
func TestSetDataQuotaCommitSurvivesASizingChangeSQLite(t *testing.T) {
	s, actor, enabled, target, runtime := platformDataActionFixture(t, false)
	(&platformFakeDataRunner{fits: true}).install(t)
	installation := enabled.installationID
	beforeBytes := scalar[int64](t, s.st, `SELECT quota_bytes FROM app_platform_data_namespaces WHERE owner_installation_id=?`, installation)
	beforeInodes := scalar[int64](t, s.st, `SELECT quota_inodes FROM app_platform_data_namespaces WHERE owner_installation_id=?`, installation)
	review, err := s.createPlatformSetDataQuotaReviewWithRuntimeContext(context.Background(), actor, installation, beforeBytes*4, beforeInodes*2, target, runtime, platformCheckpointEndpointFixture())
	if err != nil {
		t.Fatal("review", err)
	}
	commit, err := s.consumePlatformSetDataQuotaReviewWithRuntimeContext(context.Background(), actor, review.ID, review.SHA256, platformFixtureID(1450), resized(target), runtime)
	if err != nil || commit.Stage != appplatform.StageQueued {
		t.Fatal("a sizing change refused the quota review", commit, err)
	}
}

// An enable review (and so the repair and import reviews that share its rebuild) created before the operator
// changed the runner's sizing still commits.
func TestEnableCommitSurvivesASizingChangeSQLite(t *testing.T) {
	s, actor, firstEnable := testPlatformManagedEnableSyntheticStart(t, false)
	platformCompleteSyntheticDisable(t, s, actor, firstEnable)
	var recorded platformManagedUpdatePlan
	var raw string
	if err := s.st.queryRow(`SELECT p.plan_json FROM app_platform_operations o JOIN app_platform_review_plans p ON p.id=o.review_plan_id
		WHERE o.installation_id=? AND o.action='enable' AND o.stage='complete' ORDER BY o.completed_ms DESC LIMIT 1`,
		firstEnable.installationID).Scan(&raw); err != nil || json.Unmarshal([]byte(raw), &recorded) != nil || recorded.TargetRuntime == nil {
		t.Fatal("first enable target", err)
	}
	epoch := scalar[string](t, s.st, `SELECT controller_epoch FROM app_platform_installations WHERE id=?`, firstEnable.installationID)
	dek, err := s.dek()
	if err != nil {
		t.Fatal(err)
	}
	runtime, seed, err := s.platformDataRuntime(s.st.poolExec(), epoch, dek)
	clear(seed)
	if err != nil {
		t.Fatal(err)
	}
	review, err := s.createPlatformManagedEnableReviewWithRuntimeContext(context.Background(), actor, firstEnable.installationID, recorded.TargetRuntime, runtime)
	if err != nil {
		t.Fatal("enable review", err)
	}
	commit, err := s.consumePlatformManagedEnableReviewWithRuntimeContext(context.Background(), actor, review.ID, review.SHA256, platformFixtureID(1460), resized(recorded.TargetRuntime), runtime)
	if err != nil || commit.Stage != appplatform.StageQueued {
		t.Fatal("a sizing change refused the enable review", commit, err)
	}
}
