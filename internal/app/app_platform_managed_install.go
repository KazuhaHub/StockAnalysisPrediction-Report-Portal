package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/appplatform"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/control"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/transport"
)

const platformManagedInstallFormat = "portal.managed-install-review/1-dev.1"
const platformWritableInstallFormat = "portal.writable-install-review/1-dev.1"

func platformManagedFormat(format string) bool {
	return format == platformManagedInstallFormat || format == platformWritableInstallFormat
}

type platformManagedInstallTarget struct {
	RuntimeID           string                          `json:"runtime_id"`
	DeploymentID        string                          `json:"deployment_id"`
	ControllerEpoch     string                          `json:"controller_epoch"`
	BindingRevision     int64                           `json:"binding_revision"`
	ControlRevision     int64                           `json:"control_revision"`
	Fingerprint         string                          `json:"fingerprint"`
	Profile             transport.ManagedRuntimeProfile `json:"profile"`
	NetworkPolicy       string                          `json:"network_policy,omitempty"`
	NetworkStreamPolicy string                          `json:"network_stream_policy,omitempty"`
	NetworkProfile      transport.NetworkRuntimeProfile `json:"network_profile,omitzero"`
}

func managedInstallTarget(f platformManagedRuntimeFacts, e platformRuntimeEndpoint) (*platformManagedInstallTarget, error) {
	if !validPlatformInstallRuntimeFacts(f, e) {
		return nil, errAppPlatformRuntimeConflict
	}
	r := f.runtime
	target := &platformManagedInstallTarget{RuntimeID: r.id, DeploymentID: r.deploymentID, ControllerEpoch: r.controllerEpoch, BindingRevision: r.revision, ControlRevision: r.controlRevision, Fingerprint: r.fingerprint, Profile: f.observation.Profile()}
	if f.networkPolicy != "" || f.streamPolicy != "" {
		if f.network == nil || !samePlatformManagedRuntime(f.network.runtime, r) || !validPlatformNetworkRuntimeObservation(f.network.observation, r, e) {
			return nil, errAppPlatformRuntimeConflict
		}
		target.NetworkPolicy = f.networkPolicy
		target.NetworkStreamPolicy = f.streamPolicy
		target.NetworkProfile = f.network.observation.Profile()
	} else if f.network != nil {
		return nil, errAppPlatformRuntimeConflict
	}
	if _, _, err := platformNetworkTargetPolicies(target); err != nil {
		return nil, err
	}
	return target, nil
}
func validateManagedInstallTarget(e migExec, p *platformManagedInstallTarget, epoch string) error {
	if p == nil || !platformValidUUID(p.RuntimeID) || !platformValidUUID(p.DeploymentID) || p.ControllerEpoch != epoch || !platformValidSHA(p.Fingerprint) || p.BindingRevision != 2 || p.ControlRevision < 1 || p.Profile.ExecutionReady || (p.Profile.WritableSandboxProfile != "" && p.Profile.WritableSandboxProfile != control.WritableCandidateSandboxProfile) || p.Profile.SandboxProfile != control.CandidateSandboxProfile || (p.Profile.Platform != "linux/amd64" && p.Profile.Platform != "linux/arm64") || p.Profile.Protocol != transport.ManagedRunnerProtocol || p.Profile.BackendProtocol != transport.ManagedBackendProtocol || !platformValidUUID(p.Profile.RootFilesystemUUID) {
		return errAppPlatformRuntimeConflict
	}
	if _, _, err := platformNetworkTargetPolicies(p); err != nil {
		return err
	}
	inode, err := strconv.ParseUint(p.Profile.RootInode, 10, 64)
	if err != nil || inode == 0 || strconv.FormatUint(inode, 10) != p.Profile.RootInode {
		return errAppPlatformRuntimeConflict
	}
	var count int
	err = e.queryRow(`SELECT COUNT(*) FROM app_platform_runtime_bindings WHERE id=? AND deployment_id=? AND controller_epoch=? AND control_revision=? AND revision=? AND enabled=1 AND verification_key_fingerprint=? AND sealed_control_key IS NOT NULL`, p.RuntimeID, p.DeploymentID, p.ControllerEpoch, p.ControlRevision, p.BindingRevision, p.Fingerprint).Scan(&count)
	if err != nil {
		return err
	}
	if count != 1 {
		return errAppPlatformRuntimeConflict
	}
	return nil
}
func installRequirementsForTarget(m appplatform.Manifest, format string, p *platformManagedInstallTarget) error {
	if !platformManagedFormat(format) {
		if p != nil {
			return errAppPlatformPlanChanged
		}
		return platformInstallRequirements(m)
	}
	if p == nil || m.Backend == nil || ((p.NetworkPolicy != "" || p.NetworkStreamPolicy != "") && format != platformWritableInstallFormat) || (format == platformWritableInstallFormat && p.Profile.WritableSandboxProfile != control.WritableCandidateSandboxProfile) {
		return errAppPlatformInstallUnavailable
	}
	if _, err := platformInstallCapabilitySelection(m, p); err != nil {
		return err
	}
	target := appplatform.CompatibilityTarget{PlatformAPI: platformDevelopmentAPI, Runner: &appplatform.RunnerCompatibility{Protocol: p.Profile.Protocol, Platform: p.Profile.Platform, BackendProtocol: p.Profile.BackendProtocol}}
	compatible, err := appplatform.EvaluateCompatibility(m, target)
	if err != nil || !compatible.Compatible {
		return errAppPlatformInstallUnavailable
	}
	return nil
}

// Explicit development entry points; generic frontend HTTP admission stays static.
// A managed install remains pending through data/start/probe, with no access grant.
func (s *Server) createPlatformManagedInstallReview(ctx context.Context, session platformActorSession, release string, revision int64, targets []platformAudienceTarget, endpoint platformRuntimeEndpoint) (platformRemovalReview, error) {
	facts, err := s.observePlatformManagedRuntime(ctx, session, endpoint)
	if err != nil {
		return platformRemovalReview{}, err
	}
	return s.createPlatformInstallReviewWithRuntime(ctx, session, release, revision, targets, platformManagedInstallFormat, &facts, endpoint)
}
func (s *Server) consumePlatformManagedInstallReview(ctx context.Context, session platformActorSession, plan, sha, key string, endpoint platformRuntimeEndpoint) (platformRemovalCommit, error) {
	facts, err := s.observePlatformManagedRuntime(ctx, session, endpoint)
	if err != nil {
		return platformRemovalCommit{}, err
	}
	return s.consumePlatformInstallReviewWithRuntime(ctx, session, plan, sha, key, platformManagedInstallFormat, &facts, endpoint)
}
func platformManagedTargetForOperation(e migExec, operation string) (*platformManagedInstallTarget, error) {
	var raw string
	if err := e.queryRow(`SELECT p.plan_json FROM app_platform_operations o JOIN app_platform_review_plans p ON p.id=o.review_plan_id WHERE o.id=?`, operation).Scan(&raw); err != nil {
		return nil, err
	}
	var probe struct {
		Format string `json:"format"`
	}
	if json.Unmarshal([]byte(raw), &probe) != nil {
		return nil, errAppPlatformStageEvidence
	}
	switch probe.Format {
	case platformUpdateReviewFormat:
		var plan platformUpdateProjection
		if json.Unmarshal([]byte(raw), &plan) != nil ||
			plan.Format != probe.Format || plan.Target.Runtime == nil {
			return nil, errAppPlatformStageEvidence
		}
		if err := validateManagedInstallTarget(
			e, plan.Target.Runtime, plan.ControllerEpoch); err != nil {
			return nil, err
		}
		return plan.Target.Runtime, nil
	case platformManagedUpdateFormat:
		var plan platformManagedUpdatePlan
		if json.Unmarshal([]byte(raw), &plan) != nil ||
			plan.Format != probe.Format || plan.TargetRuntime == nil {
			return nil, errAppPlatformStageEvidence
		}
		if err := validateManagedInstallTarget(
			e, plan.TargetRuntime, plan.ControllerEpoch); err != nil {
			return nil, err
		}
		return plan.TargetRuntime, nil
	case platformRestoreResumeFormat:
		var resume platformRestoreResumePlan
		if json.Unmarshal([]byte(raw), &resume) != nil || resume.Format != probe.Format || resume.Target == nil {
			return nil, errAppPlatformStageEvidence
		}
		if err := validateManagedInstallTarget(e, resume.Target, resume.ControllerEpoch); err != nil {
			return nil, err
		}
		return resume.Target, nil
	case platformManagedRestoreFormat:
		var restore platformManagedRestorePlan
		if json.Unmarshal([]byte(raw), &restore) != nil ||
			restore.Format != probe.Format ||
			!platformValidUUID(restore.CheckpointOperationID) {
			return nil, errAppPlatformStageEvidence
		}
		var updateRaw string
		if err := e.queryRow(`SELECT p.plan_json
			FROM app_platform_operations o
			JOIN app_platform_review_plans p ON p.id=o.review_plan_id
			WHERE o.id=? AND o.action='update' AND o.managed=1`,
			restore.CheckpointOperationID).Scan(&updateRaw); err != nil {
			return nil, errAppPlatformStageEvidence
		}
		var update platformManagedUpdatePlan
		if json.Unmarshal([]byte(updateRaw), &update) != nil ||
			update.Format != platformManagedUpdateFormat ||
			update.TargetRuntime == nil ||
			update.InstallationID != restore.InstallationID ||
			update.SourceReleaseSHA256 != restore.ReleaseSHA256 {
			return nil, errAppPlatformStageEvidence
		}
		if err := validateManagedInstallTarget(
			e, update.TargetRuntime, update.ControllerEpoch); err != nil {
			return nil, err
		}
		return update.TargetRuntime, nil
	case platformManagedEnableFormat, platformManagedRepairFormat, platformManagedImportDataFormat:
		var enable platformManagedUpdatePlan
		if json.Unmarshal([]byte(raw), &enable) != nil ||
			enable.Format != probe.Format ||
			!platformSameReleaseLifecycle(enable.Action) ||
			enable.TargetRuntime == nil {
			return nil, errAppPlatformStageEvidence
		}
		if err := validateManagedInstallTarget(
			e, enable.TargetRuntime, enable.ControllerEpoch); err != nil {
			return nil, err
		}
		return enable.TargetRuntime, nil
	}
	var p platformInstallProjection
	if json.Unmarshal([]byte(raw), &p) != nil || !platformManagedFormat(p.Format) || p.Runtime == nil {
		return nil, errAppPlatformStageEvidence
	}
	if err := validateManagedInstallTarget(e, p.Runtime, p.ControllerEpoch); err != nil {
		return nil, err
	}
	return p.Runtime, nil
}
func (s *Server) checkPlatformManagedRuntimeRoot(ctx context.Context, lease platformOperationLease, runtime platformRuntimeRegistration, authority control.Authority, endpoint platformRuntimeEndpoint) error {
	return s.checkPlatformManagedOperationRoot(ctx, lease.id, runtime, authority, endpoint)
}

func (s *Server) checkPlatformManagedOperationRoot(ctx context.Context, operation string, runtime platformRuntimeRegistration, authority control.Authority, endpoint platformRuntimeEndpoint) error {
	return s.checkPlatformManagedOperationProfiles(ctx, operation, runtime, authority, endpoint, true)
}

// Completed own-backend business traffic still validates the current managed
// root and source. Network-provider availability is checked by network calls;
// an optional provider outage must not disable unrelated backend operations.
func (s *Server) checkPlatformManagedBackendRoot(ctx context.Context, operation string, runtime platformRuntimeRegistration, authority control.Authority, endpoint platformRuntimeEndpoint) error {
	var completed int
	if err := s.st.queryRowContext(ctx, `SELECT COUNT(*) FROM app_platform_operations WHERE id=? AND action='install' AND managed=1 AND stage='complete' AND completed_ms IS NOT NULL`, operation).Scan(&completed); err != nil {
		return err
	}
	if completed != 1 {
		return errAppPlatformStageEvidence
	}
	return s.checkPlatformManagedOperationProfiles(ctx, operation, runtime, authority, endpoint, false)
}

func (s *Server) checkPlatformManagedUpdateBackendRoot(ctx context.Context, operation string, runtime platformRuntimeRegistration, authority control.Authority, endpoint platformRuntimeEndpoint) error {
	var completed int
	// A completed managed restore (a roll back or a recovery resume) started the backend it now serves, exactly as an
	// update would have.
	if err := s.st.queryRowContext(ctx, `SELECT COUNT(*) FROM app_platform_operations WHERE id=? AND action IN ('update','enable','repair','import_data','restore') AND managed=1 AND stage='complete' AND completed_ms IS NOT NULL AND error_code IS NULL AND lease_owner IS NULL AND lease_until_ms IS NULL`, operation).Scan(&completed); err != nil {
		return err
	}
	if completed != 1 {
		return errAppPlatformStageEvidence
	}
	return s.checkPlatformManagedOperationProfiles(
		ctx, operation, runtime, authority, endpoint, false)
}
func (s *Server) checkPlatformManagedOperationProfiles(ctx context.Context, operation string, runtime platformRuntimeRegistration, authority control.Authority, endpoint platformRuntimeEndpoint, requireNetwork bool) error {
	pool := migExec{s: s.st, ex: platformContextPool{DB: s.st.db, ctx: ctx}}
	target, err := platformManagedTargetForOperation(pool, operation)
	if err != nil {
		return err
	}
	var observed platformManagedRuntimeObserved
	if s.platformReadManagedRuntime != nil {
		observed, err = s.platformReadManagedRuntime(ctx, endpoint, authority)
	} else {
		var probed transport.ManagedRuntimeObservation
		probed, err = platformReadManagedRuntime(ctx, endpoint, authority)
		observed = probed
	}
	if err != nil {
		return err
	}
	facts := platformManagedRuntimeFacts{runtime: runtime, observation: observed}
	if requireNetwork && (target.NetworkPolicy != "" || target.NetworkStreamPolicy != "") {
		network, err := platformReadNetworkRuntime(ctx, endpoint)
		if err != nil {
			return err
		}
		facts.network = &platformNetworkRuntimeFacts{runtime: runtime, observation: network}
		facts.networkPolicy = target.NetworkPolicy
		facts.streamPolicy = target.NetworkStreamPolicy
	}
	actual, err := managedInstallTarget(facts, endpoint)
	if err != nil {
		return err
	}
	expected := *target
	if !requireNetwork {
		expected.NetworkPolicy = ""
		expected.NetworkStreamPolicy = ""
		expected.NetworkProfile = transport.NetworkRuntimeProfile{}
	}
	if !samePlatformManagedTarget(actual, &expected) {
		return errAppPlatformRuntimeConflict
	}
	return nil
}
func managedInstallRuntimeID(p platformInstallProjection) sql.NullString {
	if p.Runtime != nil {
		return sql.NullString{String: p.Runtime.RuntimeID, Valid: true}
	}
	return sql.NullString{}
}

func platformManagedInstallFlag(p platformInstallProjection) int {
	if platformManagedFormat(p.Format) {
		return 1
	}
	return 0
}
