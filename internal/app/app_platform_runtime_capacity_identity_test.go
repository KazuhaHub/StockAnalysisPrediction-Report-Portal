package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/appplatform"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/control"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/transport"
)

func capacityIdentityTarget() platformManagedInstallTarget {
	return platformManagedInstallTarget{
		RuntimeID: platformFixtureID(1), DeploymentID: platformFixtureID(2), ControllerEpoch: platformFixtureID(3),
		BindingRevision: 2, ControlRevision: 4, Fingerprint: "f",
		Profile: transport.ManagedRuntimeProfile{
			Protocol: transport.ManagedRunnerProtocol, Platform: "linux/amd64", BackendProtocol: transport.ManagedBackendProtocol,
			SandboxProfile: control.CandidateSandboxProfile, WritableSandboxProfile: control.WritableCandidateSandboxProfile,
			RootFilesystemUUID: "11111111-1111-4111-8111-111111111111", RootInode: "7",
			Capacity: transport.ManagedRuntimeCapacity{MemoryMiB: "1024", CPUMillis: "2000", DiskBytes: "1000", ImageStoreBytes: "10737418240", RunningBackends: "4", EstimatedRows: "0", ReservedCPUs: "0", AppCPUs: "1-3"},
		},
		NetworkPolicy: "p", NetworkStreamPolicy: "s",
	}
}

// Capacity is sizing, not identity: a target recorded under one envelope is still the same runtime under
// another, larger or smaller, and under none.
func TestPlatformManagedTargetIgnoresCapacity(t *testing.T) {
	t.Parallel()
	recorded := capacityIdentityTarget()
	for name, edit := range map[string]func(*transport.ManagedRuntimeCapacity){
		"image store raised":  func(c *transport.ManagedRuntimeCapacity) { c.ImageStoreBytes = "107374182400" },
		"image store lowered": func(c *transport.ManagedRuntimeCapacity) { c.ImageStoreBytes = "1073741824" },
		"memory":              func(c *transport.ManagedRuntimeCapacity) { c.MemoryMiB = "512" },
		"cpu":                 func(c *transport.ManagedRuntimeCapacity) { c.CPUMillis = "500" },
		"disk":                func(c *transport.ManagedRuntimeCapacity) { c.DiskBytes = "5" },
		"backends":            func(c *transport.ManagedRuntimeCapacity) { c.RunningBackends = "8" },
		"estimated rows":      func(c *transport.ManagedRuntimeCapacity) { c.EstimatedRows = "9" },
		"cpu sets":            func(c *transport.ManagedRuntimeCapacity) { c.ReservedCPUs, c.AppCPUs = "", "" },
		"none reported":       func(c *transport.ManagedRuntimeCapacity) { *c = transport.ManagedRuntimeCapacity{} },
	} {
		fresh := capacityIdentityTarget()
		edit(&fresh.Profile.Capacity)
		if !samePlatformManagedTarget(&recorded, &fresh) || !samePlatformManagedTarget(&fresh, &recorded) {
			t.Fatalf("%s: a capacity change was treated as a different runtime", name)
		}
	}
}

// Everything else in the target still has to match exactly.
func TestPlatformManagedTargetIdentityStillConflicts(t *testing.T) {
	t.Parallel()
	recorded := capacityIdentityTarget()
	for name, edit := range map[string]func(*platformManagedInstallTarget){
		"runtime":          func(p *platformManagedInstallTarget) { p.RuntimeID = platformFixtureID(9) },
		"deployment":       func(p *platformManagedInstallTarget) { p.DeploymentID = platformFixtureID(9) },
		"epoch":            func(p *platformManagedInstallTarget) { p.ControllerEpoch = platformFixtureID(9) },
		"binding revision": func(p *platformManagedInstallTarget) { p.BindingRevision = 3 },
		"control revision": func(p *platformManagedInstallTarget) { p.ControlRevision = 5 },
		"fingerprint":      func(p *platformManagedInstallTarget) { p.Fingerprint = "g" },
		"protocol":         func(p *platformManagedInstallTarget) { p.Profile.Protocol += "x" },
		"platform":         func(p *platformManagedInstallTarget) { p.Profile.Platform = "linux/arm64" },
		"backend protocol": func(p *platformManagedInstallTarget) { p.Profile.BackendProtocol += "x" },
		"sandbox":          func(p *platformManagedInstallTarget) { p.Profile.SandboxProfile += "x" },
		"writable sandbox": func(p *platformManagedInstallTarget) { p.Profile.WritableSandboxProfile = "" },
		"root uuid": func(p *platformManagedInstallTarget) {
			p.Profile.RootFilesystemUUID = "22222222-2222-4222-8222-222222222222"
		},
		"root inode":      func(p *platformManagedInstallTarget) { p.Profile.RootInode = "8" },
		"execution ready": func(p *platformManagedInstallTarget) { p.Profile.ExecutionReady = true },
		"network policy":  func(p *platformManagedInstallTarget) { p.NetworkPolicy = "q" },
		"stream policy":   func(p *platformManagedInstallTarget) { p.NetworkStreamPolicy = "t" },
		"network profile": func(p *platformManagedInstallTarget) { p.NetworkProfile.ActiveRequests++ },
	} {
		fresh := capacityIdentityTarget()
		edit(&fresh)
		if samePlatformManagedTarget(&recorded, &fresh) {
			t.Fatalf("%s: an identity change was accepted", name)
		}
	}
	if samePlatformManagedTarget(nil, &recorded) || samePlatformManagedTarget(&recorded, nil) {
		t.Fatal("a missing target matched")
	}
}

// The operator raises capacity between a console review and its commit: the review stays valid and the
// commit sees the live envelope.
func TestConsoleInstallCommitSurvivesACapacityChange(t *testing.T) {
	platformWritableUpdateFixtures(t)
	h, f, _ := platformReviewHTTPFor(t, false, true, nil)
	s := f.server
	raw, archive := platformManagedReleaseFixture(t, f.target.Profile.Platform)
	var manifest appplatform.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest.ID, manifest.Publisher = "notes-capacity-change", f.sourcePlan.PublisherID
	raw, _ = json.Marshal(manifest)
	release, err := s.stagePlatformRelease(f.actor, raw, platformSignTestDescriptor(t, raw), archive)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"action":"install","release_sha256":%q,"trust_revision":%q,"open_to_ous":[%q]}`, release.sha256, strconv.FormatInt(release.trustRevision, 10), strconv.FormatInt(platformOpenTargets(t, s)[0].ouID, 10))
	profile := f.target.Profile
	profile.WritableSandboxProfile = control.WritableCandidateSandboxProfile
	profile.Capacity = transport.ManagedRuntimeCapacity{MemoryMiB: "1024", CPUMillis: "2000", DiskBytes: "1000", ImageStoreBytes: "10737418240", RunningBackends: "4", EstimatedRows: "0"}
	observe := func(profile transport.ManagedRuntimeProfile) {
		s.platformReadManagedRuntime = func(_ context.Context, e platformRuntimeEndpoint, a control.Authority) (platformManagedRuntimeObserved, error) {
			return platformFakeManagedRuntime{profile: profile, authority: a, at: time.Now(), endpoint: transport.CandidateReceiptEndpoint{Path: e.path, ControllerUID: e.controllerUID, ControllerGID: e.controllerGID, RootController: true}}, nil
		}
	}
	observe(profile)
	review := h.json(h.post("/api/admin/app-platform/plans", body), http.StatusOK)
	raised := profile
	raised.Capacity.ImageStoreBytes = "107374182400"
	observe(raised)
	h.json(h.post("/api/admin/app-platform/operations", fmt.Sprintf(`{"plan_id":%q,"plan_sha256":%q,"idempotency_key":%q}`, h.str(review, "plan_id"), h.str(review, "plan_sha256"), platformFixtureID(971))), http.StatusAccepted)
}
