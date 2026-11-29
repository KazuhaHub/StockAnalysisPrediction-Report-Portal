package app

import (
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/appplatform"
	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/apprunner/control"
)

// platformCapabilitySnapshotSource is the completed operation whose consumed review the capability rows are judged
// against: the install, a lifecycle or resume that landed on the current generation, or, once an ordinary roll back
// landed on it, the operation that completed the generation the roll back restored. An ordinary roll back grants
// nothing of its own: the rows it keeps are the restored operation's.
func platformCapabilitySnapshotSource(e migExec, installation, epoch, release string) (planID, raw, digest, action string, err error) {
	// No chain of ordinary roll backs onto the current generation matches no operation (-1 is no generation).
	origin, ok, err := platformRollbackOrigin(e, installation, epoch, false)
	if err != nil {
		return "", "", "", "", err
	}
	if !ok {
		origin = -1
	}
	err = e.queryRow(`SELECT p.id,p.plan_json,p.plan_sha256,o.action FROM app_platform_operations o JOIN app_platform_review_plans p ON p.id=o.review_plan_id JOIN app_platform_installations i ON i.id=o.installation_id
		WHERE o.installation_id=? AND ((o.action='install') OR ((o.action='update' OR o.action='enable' OR o.action='repair' OR o.action='import_data') AND o.target_generation=i.generation) OR
			(o.action='restore' AND o.managed=1 AND o.target_generation=i.generation AND p.plan_json LIKE ?) OR
			(o.action IN ('install','update','enable','repair','import_data') AND o.managed=1 AND o.target_generation=?))
		AND o.stage='complete' AND o.completed_ms IS NOT NULL AND o.controller_epoch=? AND p.target_release_sha256=? AND p.controller_epoch=o.controller_epoch AND p.consumed_ms IS NOT NULL
		ORDER BY o.completed_ms DESC,o.id DESC LIMIT 1`, installation, platformResumePlanPrefix(), origin, epoch, release).Scan(&planID, &raw, &digest, &action)
	return planID, raw, digest, action, err
}

// Capability rows must exactly match the signed declaration and consumed review,
// including explicit network restrictions. A grant bit alone proves no scope.
// This read grants no authority and does not repair inconsistent records.
func verifyPlatformLaunchCapabilitySnapshot(e migExec, installation, release, epoch string, policy int64, m appplatform.Manifest) error {
	fail := errAppPlatformLaunchUnavailable
	if policy < 1 {
		return fail
	}
	// A network.http row may hold a policy a consumed capability review set (doc 175
	// section 2.5); everything else is judged against the signed declaration and the
	// operation's own review exactly as before.
	overlay := platformCapabilityOverlay(e, installation, release, epoch)
	planID, raw, digest, action, err := platformCapabilitySnapshotSource(e, installation, epoch, release)
	if err != nil {
		return fail
	}
	if len(raw) > 65536 || platformDigest([]byte(raw)) != digest {
		return fail
	}
	var projection platformInstallProjection
	var keptCapabilities []string
	isUpdate := false
	switch action {
	case "install":
		if json.Unmarshal([]byte(raw), &projection) != nil {
			return fail
		}
		canonical, err := json.Marshal(projection)
		if err != nil || string(canonical) != raw {
			return fail
		}
	case "update":
		var formatProbe struct {
			Format string `json:"format"`
		}
		if json.Unmarshal([]byte(raw), &formatProbe) != nil {
			return fail
		}
		switch formatProbe.Format {
		case platformManagedUpdateFormat:
			var update platformManagedUpdatePlan
			if json.Unmarshal([]byte(raw), &update) != nil {
				return fail
			}
			canonical, err := json.Marshal(update)
			if err != nil || string(canonical) != raw ||
				update.TargetRuntime == nil ||
				update.AppID != m.ID || update.PublisherID != m.Publisher ||
				update.TargetReleaseSHA256 != release ||
				update.ControllerEpoch != epoch ||
				installRequirementsForTarget(
					m, platformWritableInstallFormat,
					update.TargetRuntime) != nil {
				return fail
			}
			expected, err := platformInstallCapabilitySelection(
				m, update.TargetRuntime)
			if err != nil {
				return fail
			}
			return verifyPlatformSelectedCapabilityRows(
				e, installation, expected, true, policy, planID, overlay, fail)
		case platformUpdateReviewFormat:
			var update platformUpdateProjection
			if json.Unmarshal([]byte(raw), &update) != nil {
				return fail
			}
			canonical, err := json.Marshal(update)
			if err != nil || string(canonical) != raw {
				return fail
			}
			projection = update.Target
			keptCapabilities, isUpdate = update.KeptCapabilities, true
		default:
			return fail
		}
	case "restore":
		// Only a resume reaches here (the query admits no other restore). A restore of a host's
		// controller epoch is the operation that re-establishes the capability snapshot the epoch
		// rotation retired, so it is read like the same-release lifecycles: the consumed review
		// names the runtime the retained rows were granted against.
		var resume platformRestoreResumePlan
		if json.Unmarshal([]byte(raw), &resume) != nil {
			return fail
		}
		canonical, err := json.Marshal(resume)
		if err != nil || string(canonical) != raw ||
			resume.Format != platformRestoreResumeFormat ||
			resume.InstallationID != installation ||
			resume.ControllerEpoch != epoch ||
			resume.ReleaseSHA256 != release ||
			resume.Target == nil ||
			resume.Target.ControllerEpoch != epoch {
			return fail
		}
		format := platformManagedInstallFormat
		if resume.Target.Profile.WritableSandboxProfile ==
			control.WritableCandidateSandboxProfile {
			format = platformWritableInstallFormat
		}
		if installRequirementsForTarget(m, format, resume.Target) != nil {
			return fail
		}
		expected, err := platformInstallCapabilitySelection(m, resume.Target)
		if err != nil {
			return fail
		}
		return verifyPlatformRetainedCapabilityRows(
			e, installation, expected, policy, overlay, fail)
	case "enable", "repair", "import_data":
		var formatProbe struct {
			Format string `json:"format"`
		}
		if json.Unmarshal([]byte(raw), &formatProbe) != nil {
			return fail
		}
		if formatProbe.Format == platformFrontendEnableFormat || formatProbe.Format == platformFrontendResumeFormat {
			var enable platformFrontendEnablePlan
			if json.Unmarshal([]byte(raw), &enable) != nil {
				return fail
			}
			canonical, err := json.Marshal(enable)
			if err != nil || string(canonical) != raw ||
				enable.Action != appplatform.ActionEnable ||
				enable.AppID != m.ID ||
				enable.PublisherID != m.Publisher ||
				enable.SourceReleaseSHA256 != release ||
				enable.ControllerEpoch != epoch ||
				enable.DeclaredDataSchema != int64(m.Data.Schema) ||
				m.Backend != nil || m.Data.WritesOnStartup {
				return fail
			}
			compatibility, err := appplatform.EvaluateCompatibility(
				m,
				appplatform.CompatibilityTarget{PlatformAPI: platformDevelopmentAPI})
			if err != nil || !compatibility.Compatible {
				return fail
			}
			expected, err := platformInstallCapabilitySelection(m, nil)
			if err != nil {
				return fail
			}
			return verifyPlatformRetainedCapabilityRows(
				e, installation, expected, policy, overlay, fail)
		}
		expectedFormat := platformSameReleaseLifecycleFormat(
			appplatform.Action(action))
		if formatProbe.Format != expectedFormat {
			return fail
		}
		var enable platformManagedUpdatePlan
		if json.Unmarshal([]byte(raw), &enable) != nil {
			return fail
		}
		if enable.TargetRuntime == nil {
			return fail
		}
		format := platformManagedInstallFormat
		if enable.TargetRuntime.Profile.WritableSandboxProfile ==
			control.WritableCandidateSandboxProfile {
			format = platformWritableInstallFormat
		}
		canonical, err := json.Marshal(enable)
		if err != nil || string(canonical) != raw ||
			enable.Format != expectedFormat ||
			enable.Action != appplatform.Action(action) ||
			enable.TargetRuntime == nil ||
			enable.AppID != m.ID || enable.PublisherID != m.Publisher ||
			enable.TargetReleaseSHA256 != release ||
			enable.ControllerEpoch != epoch ||
			installRequirementsForTarget(
				m, format,
				enable.TargetRuntime) != nil {
			return fail
		}
		expected, err := platformInstallCapabilitySelection(
			m, enable.TargetRuntime)
		if err != nil {
			return fail
		}
		return verifyPlatformRetainedCapabilityRows(
			e, installation, expected, policy, overlay, fail)
	default:
		return fail
	}
	if projection.AppID != m.ID || projection.PublisherID != m.Publisher || projection.ReleaseSHA256 != release || projection.ControllerEpoch != epoch || projection.PlatformAPI != platformDevelopmentAPI {
		return fail
	}
	if installRequirementsForTarget(m, projection.Format, projection.Runtime) != nil {
		return fail
	}
	return verifyPlatformCapabilityRowsOf(e, installation, m, projection, keptCapabilities, isUpdate, true, policy, planID, overlay, fail)
}

// platformOrdinaryRestorePlanPrefix matches the plan of an ordinary roll back, as platformResumePlanPrefix matches a
// resume's.
func platformOrdinaryRestorePlanPrefix() string {
	return `{"format":"` + platformManagedRestoreFormat + `",%`
}

// platformRollbackChainBound caps how many ordinary roll backs are followed from the current generation back to the
// operation that produced the release they restored. A longer chain is refused rather than trusted.
const platformRollbackChainBound = 16

// platformRollbackOrigin follows the ordinary roll backs that landed on the installation's current generation: each
// roll back's source generation is the one it restored, and when that generation was itself produced by an ordinary
// roll back the walk continues, until it reaches a generation no roll back produced. That generation is where the
// install, update or lifecycle operation that originally produced the release completed. It is false when the
// current generation was not produced by an ordinary roll back, or when any link is missing, ambiguous, unsettled,
// unactivated, not exactly one generation back, or the chain is longer than platformRollbackChainBound. The newest link must
// also hold the installation's control fence when requireFence is set; older links are history and cannot.
// It grants nothing: callers still judge the operation found at the origin.
func platformRollbackOrigin(e migExec, installation, epoch string, requireFence bool) (int64, bool, error) {
	var generation int64
	if err := e.queryRow(`SELECT generation FROM app_platform_installations WHERE id=? AND controller_epoch=?`, installation, epoch).Scan(&generation); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, err
	}
	for hop := 0; hop <= platformRollbackChainBound; hop++ {
		fenceRequired := 0
		if hop == 0 && requireFence {
			fenceRequired = 1
		}
		rows, err := e.query(`SELECT r.source_generation
			FROM app_platform_operations r
			JOIN app_platform_review_plans rp ON rp.id=r.review_plan_id
			JOIN app_platform_installations i ON i.id=r.installation_id
			WHERE r.installation_id=? AND r.action='restore' AND r.managed=1 AND r.stage='complete'
			AND r.completed_ms IS NOT NULL AND r.target_generation=? AND r.controller_epoch=?
			AND r.error_code IS NULL AND r.lease_owner IS NULL AND r.lease_until_ms IS NULL AND (?=0 OR r.fence=i.control_fence)
			AND rp.action='restore' AND rp.plan_json LIKE ? AND rp.consumed_ms IS NOT NULL AND rp.controller_epoch=r.controller_epoch
			AND EXISTS (SELECT 1 FROM app_platform_operation_effects ra WHERE ra.operation_id=r.id AND ra.stage='activate' AND ra.state='applied')
			LIMIT 2`, installation, generation, epoch, fenceRequired, platformOrdinaryRestorePlanPrefix())
		if err != nil {
			return 0, false, err
		}
		var sources []int64
		for rows.Next() {
			var source int64
			if err := rows.Scan(&source); err != nil {
				rows.Close()
				return 0, false, err
			}
			sources = append(sources, source)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return 0, false, err
		}
		switch {
		case len(sources) == 0:
			return generation, hop > 0, nil
		case len(sources) > 1 || sources[0] < 1 || sources[0] != generation-1:
			return 0, false, nil
		}
		generation = sources[0]
	}
	return 0, false, nil
}
