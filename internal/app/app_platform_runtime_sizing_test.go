package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/appplatform"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/control"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/transport"
)

func platformFakeObserve(s *Server, profile transport.ManagedRuntimeProfile) {
	s.platformReadManagedRuntime = func(_ context.Context, e platformRuntimeEndpoint, a control.Authority) (platformManagedRuntimeObserved, error) {
		return platformFakeManagedRuntime{profile: profile, authority: a, at: time.Now(), endpoint: transport.CandidateReceiptEndpoint{Path: e.path, ControllerUID: e.controllerUID, ControllerGID: e.controllerGID, RootController: true}}, nil
	}
}

// The two network pool sizes are operator tuning (network_active, network_entries), not identity; every other
// network profile field is a protocol limit and stays strict.
func TestPlatformNetworkSizingIsNotIdentity(t *testing.T) {
	t.Parallel()
	recorded := capacityIdentityTarget()
	recorded.NetworkProfile = transport.NetworkRuntimeProfile{Format: "f", MaxStreamBytes: 10, ActiveRequests: 4, CacheEntries: 8, WritableBackend: true}
	for name, edit := range map[string]func(*transport.NetworkRuntimeProfile){
		"active up":    func(p *transport.NetworkRuntimeProfile) { p.ActiveRequests = 40 },
		"active down":  func(p *transport.NetworkRuntimeProfile) { p.ActiveRequests = 1 },
		"entries up":   func(p *transport.NetworkRuntimeProfile) { p.CacheEntries = 800 },
		"entries down": func(p *transport.NetworkRuntimeProfile) { p.CacheEntries = 1 },
	} {
		fresh := recorded
		edit(&fresh.NetworkProfile)
		if !samePlatformManagedTarget(&recorded, &fresh) || !samePlatformNetworkProfile(recorded.NetworkProfile, fresh.NetworkProfile) {
			t.Fatalf("%s: a network pool size change was treated as identity", name)
		}
	}
	for name, edit := range map[string]func(*transport.NetworkRuntimeProfile){
		"format":   func(p *transport.NetworkRuntimeProfile) { p.Format = "g" },
		"stream":   func(p *transport.NetworkRuntimeProfile) { p.MaxStreamBytes++ },
		"writable": func(p *transport.NetworkRuntimeProfile) { p.WritableBackend = false },
	} {
		fresh := recorded
		edit(&fresh.NetworkProfile)
		if samePlatformManagedTarget(&recorded, &fresh) || samePlatformNetworkProfile(recorded.NetworkProfile, fresh.NetworkProfile) {
			t.Fatalf("%s: a network identity change was accepted", name)
		}
	}
}

func TestPlatformManagedProfileIgnoresCapacityOnly(t *testing.T) {
	t.Parallel()
	recorded := capacityIdentityTarget().Profile
	fresh := recorded
	fresh.Capacity = transport.ManagedRuntimeCapacity{ImageStoreBytes: "5"}
	if !samePlatformManagedProfile(recorded, fresh) {
		t.Fatal("a capacity change was treated as a different profile")
	}
	fresh.RootInode = "99"
	if samePlatformManagedProfile(recorded, fresh) {
		t.Fatal("an identity change was accepted")
	}
}

// The path behind held-start settlement, restore and the backend root: an operation recorded its target under
// one envelope, and the runner now reports another.
func TestOperationProfileCheckSurvivesSizingChange(t *testing.T) {
	platformWritableUpdateFixtures(t)
	_, f, _ := platformReviewHTTPFor(t, false, true, nil)
	s := f.server
	endpoint := platformManagedRemovalFixtureEndpoint()
	dek, err := s.dek()
	if err != nil {
		t.Fatal(err)
	}
	runtime, seed, err := s.platformDataRuntime(migExec{s: s.st, ex: s.st.db}, f.activeEpoch, dek)
	clear(seed)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := platformManagedTargetForOperation(migExec{s: s.st, ex: s.st.db}, f.lease.id)
	if err != nil {
		t.Fatal(err)
	}
	check := func() error {
		return s.checkPlatformManagedOperationProfiles(context.Background(), f.lease.id, runtime, platformRuntimeAuthority(runtime), endpoint, false)
	}
	profile := recorded.Profile
	platformFakeObserve(s, profile)
	if err := check(); err != nil {
		t.Fatal("unchanged runner refused", err)
	}
	for _, capacity := range []transport.ManagedRuntimeCapacity{
		{MemoryMiB: "1", CPUMillis: "1", DiskBytes: "1", ImageStoreBytes: "107374182400", RunningBackends: "1"},
		{MemoryMiB: "1", CPUMillis: "1", DiskBytes: "1", ImageStoreBytes: "1073741824", RunningBackends: "1"},
		{},
	} {
		changed := profile
		changed.Capacity = capacity
		platformFakeObserve(s, changed)
		if err := check(); err != nil {
			t.Fatalf("capacity %+v: %v", capacity, err)
		}
	}
	moved := profile
	moved.RootInode = "424242"
	platformFakeObserve(s, moved)
	if err := check(); !errors.Is(err, errAppPlatformRuntimeConflict) {
		t.Fatal("a moved root was accepted", err)
	}
}

// An update reviewed before the operator raised capacity commits afterwards: the operator reclaim path.
func TestUpdateReviewCommitSurvivesACapacityChange(t *testing.T) {
	platformWritableUpdateFixtures(t)
	h, f, _ := platformReviewHTTPFor(t, false, true, nil)
	review := h.json(h.post("/api/admin/app-platform/plans", platformReviewBody(f)), http.StatusOK)
	raised := f.target.Profile
	raised.Capacity.ImageStoreBytes = "107374182400"
	raised.Capacity.RunningBackends = "9"
	platformFakeObserve(f.server, raised)
	h.json(h.post("/api/admin/app-platform/operations", fmt.Sprintf(`{"plan_id":%q,"plan_sha256":%q,"idempotency_key":%q}`, h.str(review, "plan_id"), h.str(review, "plan_sha256"), platformFixtureID(972))), http.StatusAccepted)
}

// The operator changes the runner's sizing (capacity envelope, network pool sizes) between a policy review and
// its consume: the review still commits, because sizing is not identity.
func TestPlatformCapabilityConsumeSurvivesSizingChangeSQLite(t *testing.T) {
	s, actor, installation := platformCapabilityFixture(t, false)
	runner := platformCapabilityRunnerFor(t, s, installation, nil)
	plan, err := platformCapabilityCreate(t, s, actor, installation, []appplatform.HTTPTarget{platformV2ExtraTarget()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	runner.set(func(o *platformCapabilityObservation) {
		o.Network.ActiveRequests += 3
		o.Network.CacheEntries += 5
		o.Managed.Capacity.ImageStoreBytes = "107374182400"
		o.Managed.Capacity.RunningBackends = "9"
	})
	if _, err := platformCapabilityConsume(t, s, actor, plan); err != nil {
		t.Fatal("a sizing change refused the review", err)
	}
}
