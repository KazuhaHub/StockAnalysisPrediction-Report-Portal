package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/appplatform"
)

var errPlatformInstallationMissing = errors.New("application installation not found")

// platformSettingsAudience is one OU's own access row for the installation. Enabled is its value: an
// open row and a closed override are both shown, the closed ones being what explains a user's refusal.
type platformSettingsAudience struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

// platformSettingsAudienceMax caps the rows listed; audience_total says how many exist.
const platformSettingsAudienceMax = 100

type platformSettingsCapability struct {
	Capability string `json:"capability"`
	Granted    bool   `json:"granted"`
	Required   bool   `json:"required"`
}

type platformSettingsBackend struct {
	Required   bool `json:"required"`
	Registered bool `json:"registered"`
	Enabled    bool `json:"enabled"`
}

type platformSettingsData struct {
	ID            string `json:"id"`
	State         string `json:"state"`
	Format        int64  `json:"format"`
	QuotaBytes    string `json:"quota_bytes"`
	QuotaInodes   string `json:"quota_inodes"`
	ObservedBytes string `json:"observed_bytes"`
	Revision      string `json:"revision"`
}

type platformSettingsRecovery struct {
	Count   int                             `json:"count"`
	State   string                          `json:"state,omitempty"`
	Pending bool                            `json:"pending"`
	Points  []platformSettingsRecoveryPoint `json:"points"`
}

type platformSettingsRecoveryPoint struct {
	ID              string `json:"id"`
	State           string `json:"state"`
	CheckpointID    string `json:"checkpoint_id"`
	ReleaseSHA256   string `json:"release_sha256"`
	Format          int64  `json:"format"`
	Bytes           string `json:"bytes"`
	VerifiedMS      string `json:"verified_ms,omitempty"`
	RestoreEligible bool   `json:"restore_eligible"`
}

type platformInstallationSettings struct {
	InstallationID       string                       `json:"installation_id"`
	AppID                string                       `json:"app_id"`
	PublisherID          string                       `json:"publisher_id"`
	DesiredState         string                       `json:"desired_state"`
	Phase                string                       `json:"phase"`
	Generation           string                       `json:"generation"`
	Revision             string                       `json:"revision"`
	PolicyRevision       string                       `json:"policy_revision"`
	CurrentReleaseSHA256 string                       `json:"current_release_sha256,omitempty"`
	Version              string                       `json:"version,omitempty"`
	Display              *platformDisplayView         `json:"display,omitempty"`
	Audience             []platformSettingsAudience   `json:"audience"`
	AudienceTotal        int                          `json:"audience_total"`
	Capabilities         []platformSettingsCapability `json:"capabilities"`
	Backend              platformSettingsBackend      `json:"backend"`
	Data                 *platformSettingsData        `json:"data,omitempty"`
	Recovery             platformSettingsRecovery     `json:"recovery"`
	ConfigurationGaps    []string                     `json:"configuration_gaps"`
	RepairEligible       bool                         `json:"repair_eligible"`
	// RollbackEligible is true when a roll back to a verified recovery point is offered: the installation is enabled and
	// in recovery with a restorable point. A repair cannot succeed from there, so it is not offered alongside.
	RollbackEligible bool `json:"rollback_eligible"`
	// rollbackWithholdsRepair is set when the offered roll back is of an update whose failure a repair cannot resolve.
	rollbackWithholdsRepair bool
	AdminPage               bool `json:"admin_page"` // the release declares admin_routes (doc 191)
	// ResolveKeepDataEligible is true when the installation's one unresolved operation is a failed import, enable or
	// repair whose data can be accepted as it is. The review asks the runner before it is offered for confirmation.
	ResolveKeepDataEligible bool `json:"resolve_keep_data_eligible"`
	// QuotaRaiseEligible and ImportEligible offer the reviewed set_data_quota and import_data actions (doc 185).
	// A raise is online, so a running installation qualifies; an import needs the installation stopped.
	QuotaRaiseEligible bool `json:"quota_raise_eligible"`
	ImportEligible     bool `json:"import_eligible"`
	ControlPaused      bool `json:"control_paused"`
	// OperationPending is true while an operation of this installation is unfinished or unresolved;
	// grant changes are refused until it settles.
	OperationPending bool `json:"operation_pending"`
	// MigrationRecovery is present while a failed data migration waits for a recovery choice.
	MigrationRecovery *platformSettingsMigrationRecovery `json:"migration_recovery,omitempty"`
	// ImageDelivery is present while a release the installation needs has image blobs that are gone or unreadable,
	// so the package must be uploaded again.
	ImageDelivery *platformSettingsImageDelivery `json:"image_delivery,omitempty"`
	// ServiceEgress is the background broker egress diagnostics (doc 174 F9): the last session event and the last
	// summary of this installation, read from audit_log. Both are null until something was recorded.
	ServiceEgress platformSettingsServiceEgress `json:"serviceEgress"`
	// NetworkPolicy is the reviewed network.http destination set while the grant is on (doc 175
	// section 2.6): a v1 policy is shown as one public target named "default". PolicySHA256 is what a
	// change request names as the policy it was made against.
	NetworkPolicy *platformSettingsNetworkPolicy `json:"networkPolicy,omitempty"`
}

type platformSettingsNetworkPolicy struct {
	Format       string                     `json:"format"`
	Targets      []platformCapabilityTarget `json:"targets"`
	PolicySHA256 string                     `json:"policy_sha256"`
	Bounds       platformSettingsBounds     `json:"bounds"`
}

type platformSettingsBounds struct {
	RequestBytes  int64 `json:"request_bytes"`
	ResponseBytes int64 `json:"response_bytes"`
	DeadlineMS    int64 `json:"deadline_ms"`
	Concurrency   int   `json:"concurrency"`
}

// platformReadSettingsNetworkPolicy reads the granted network.http policy for display. It is a
// projection, not an authority: a policy that does not parse is simply not shown.
func platformReadSettingsNetworkPolicy(e migExec, installation string, policyRevision int64) (*platformSettingsNetworkPolicy, error) {
	var raw string
	err := e.queryRow(`SELECT policy_json FROM app_platform_capability_grants WHERE installation_id=? AND capability='network.http' AND granted=1 AND policy_revision=?`, installation, policyRevision).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	parsed, err := appplatform.ParseHTTPPolicyAny([]byte(raw))
	if err != nil {
		return nil, nil
	}
	targets, err := platformCapabilityTargetViews(parsed.Policy.Targets)
	if err != nil {
		return nil, nil
	}
	format := appplatform.HTTPPolicyV2Format
	if parsed.Version == 1 {
		format = appplatform.HTTPPolicyFormat
	}
	p := parsed.Policy
	return &platformSettingsNetworkPolicy{Format: format, Targets: targets, PolicySHA256: parsed.SHA256,
		Bounds: platformSettingsBounds{RequestBytes: p.RequestBytes, ResponseBytes: p.ResponseBytes, DeadlineMS: p.Deadline.Milliseconds(), Concurrency: p.Concurrency}}, nil
}

// platformSettingsServiceEgress is {lastSession, lastSummary}. LastSummary is always null: the window summary
// is a telemetry log line, written by the task worker that runs the egress coordinator, which is a different
// process from this one, so no in-memory state of it can be read here. The field stays for the response shape.
type platformSettingsServiceEgress struct {
	LastSession *platformSettingsEgressEvent `json:"lastSession"`
	LastSummary *platformSettingsEgressEvent `json:"lastSummary"`
}

// platformSettingsEgressEvent is one audit row of background egress: its time, which event it is
// (opened, closed or summary) and the recorded detail, which never carries a path, query, body or header.
type platformSettingsEgressEvent struct {
	At     string          `json:"at"`
	Event  string          `json:"event"`
	Detail json.RawMessage `json:"detail"`
}

// platformSettingsImageDelivery says which release needs its package again, and why.
type platformSettingsImageDelivery struct {
	State         string `json:"state"`
	ReleaseSHA256 string `json:"release_sha256"`
	// Reason is "manifest_unreadable" (the stored manifest or config cannot be read, so the layers cannot be
	// named) or "blobs_missing" (a blob is absent).
	Reason string `json:"reason"`
}

// platformSettingsMigrationRecovery projects the settlement of a failed data migration: settling or blocked
// while the namespace is being brought back to the checkpoint, settled once both choices are offered.
type platformSettingsMigrationRecovery struct {
	State       string `json:"state"`
	OperationID string `json:"operation_id"`
	// Reason says why a blocked settlement is stuck, when the runner reported it ("foreign_container").
	Reason  string                            `json:"reason,omitempty"`
	Choices []platformSettingsMigrationChoice `json:"choices"`
}

// platformSettingsMigrationChoice is one recovery choice. Rollback carries the recovery set to restore the
// source release from; retry carries the failed update it recovers and the release to try again.
type platformSettingsMigrationChoice struct {
	Kind                string `json:"kind"`
	RecoverySetID       string `json:"recovery_set_id,omitempty"`
	RecoversOperationID string `json:"recovers_operation_id,omitempty"`
	ReleaseSHA256       string `json:"release_sha256,omitempty"`
	TrustRevision       string `json:"trust_revision,omitempty"`
}

func (s *Server) apiPlatformInstallationSettings(w http.ResponseWriter, r *http.Request, user string) {
	installation := r.PathValue("installation")
	if !platformValidUUID(installation) || len(r.URL.Query()) != 0 {
		platformManagementError(w, errPlatformManagementInput)
		return
	}
	session, err := s.platformHTTPReader(r, user)
	if err != nil {
		platformManagementError(w, err)
		return
	}
	settings, err := s.platformInstallationSettings(session, installation)
	if err != nil {
		platformManagementError(w, err)
		return
	}
	writeJSON(w, settings)
}

func (s *Server) platformInstallationSettings(session platformActorSession, installation string) (platformInstallationSettings, error) {
	result := platformInstallationSettings{
		InstallationID:    installation,
		Audience:          []platformSettingsAudience{},
		Capabilities:      []platformSettingsCapability{},
		Recovery:          platformSettingsRecovery{Points: []platformSettingsRecoveryPoint{}},
		ConfigurationGaps: []string{},
	}
	err := s.withAppPlatformActorRead(session, func(e migExec, actor platformActorFacts, control platformActorControl) error {
		var runtimeID sql.NullString
		var release, version sql.NullString
		operations, err := platformUnresolvedOperationCount(e, installation)
		if err != nil {
			return err
		}
		effects, err := platformUnresolvedOperationEffectCount(e, installation)
		if err != nil {
			return err
		}
		result.OperationPending = operations+effects != 0
		var descriptor []byte
		var generation, revision, policyRevision int64
		err = e.queryRow(`SELECT i.app_id,i.publisher_id,i.desired_state,i.phase,
			i.generation,i.revision,i.policy_revision,i.runtime_id,
			r.sha256,r.version,r.descriptor
			FROM app_platform_installations i
			LEFT JOIN app_platform_activations a
			  ON a.id=(
			    SELECT id FROM app_platform_activations
			    WHERE installation_id=i.id
			    ORDER BY CASE WHEN state='active' THEN 0 ELSE 1 END,
			      generation DESC,updated_ms DESC,id DESC LIMIT 1
			  )
			LEFT JOIN app_platform_releases r ON r.sha256=a.release_sha256
			WHERE i.id=?`, installation).Scan(
			&result.AppID, &result.PublisherID, &result.DesiredState,
			&result.Phase, &generation, &revision,
			&policyRevision, &runtimeID, &release, &version,
			&descriptor,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return errPlatformInstallationMissing
		}
		if err != nil {
			return err
		}
		result.Generation = strconv.FormatInt(generation, 10)
		result.Revision = strconv.FormatInt(revision, 10)
		result.PolicyRevision = strconv.FormatInt(policyRevision, 10)
		if release.Valid {
			result.CurrentReleaseSHA256 = release.String
		}
		if version.Valid {
			result.Version = version.String
		}

		required := map[string]bool{}
		if len(descriptor) > 0 {
			parsed, err := appplatform.ParseDescriptor(descriptor)
			if err != nil {
				return err
			}
			manifest := parsed.Manifest
			// The stored release is parsed, not signature-verified, here: its custom icon and
			// publisher name are left out; the built-in icon key and texts remain.
			result.Display = platformDisplayViewUnverified(manifest.Presentation.Display)
			result.Backend.Required = manifest.Backend != nil
			result.AdminPage = len(manifest.Presentation.AdminRoutes) > 0
			for _, capability := range manifest.Capabilities.Required {
				required[capability] = true
			}
		}

		rows, err := e.query(`SELECT capability,granted
			FROM app_platform_capability_grants
			WHERE installation_id=? ORDER BY capability LIMIT 257`, installation)
		if err != nil {
			return err
		}
		granted := map[string]bool{}
		for rows.Next() {
			var capability string
			var value int
			if err := rows.Scan(&capability, &value); err != nil {
				rows.Close()
				return err
			}
			if len(result.Capabilities) >= 256 {
				rows.Close()
				return errAppPlatformInstallUnavailable
			}
			granted[capability] = value != 0
			result.Capabilities = append(result.Capabilities, platformSettingsCapability{
				Capability: capability,
				Granted:    value != 0,
				Required:   required[capability],
			})
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if result.NetworkPolicy, err = platformReadSettingsNetworkPolicy(e, installation, policyRevision); err != nil {
			return err
		}
		missing := make([]string, 0)
		for capability := range required {
			if !granted[capability] {
				missing = append(missing, capability)
			}
		}
		sort.Strings(missing)
		for _, capability := range missing {
			result.ConfigurationGaps = append(result.ConfigurationGaps, "capability:"+capability)
		}

		if runtimeID.Valid {
			var enabled int
			err := e.queryRow(`SELECT enabled
				FROM app_platform_runtime_bindings WHERE id=?`, runtimeID.String).Scan(&enabled)
			switch {
			case err == nil:
				result.Backend.Registered = true
				result.Backend.Enabled = enabled != 0
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		if result.Backend.Required && !result.Backend.Registered {
			result.ConfigurationGaps = append(result.ConfigurationGaps, "backend_not_registered")
		} else if result.Backend.Registered && !result.Backend.Enabled {
			result.ConfigurationGaps = append(result.ConfigurationGaps, "backend_disabled")
		}
		if result.Phase == "setup_required" {
			result.ConfigurationGaps = append(result.ConfigurationGaps, "setup_required")
		}
		missingSetup, err := platformMissingSetupBindings(
			e, installation, result.AppID, policyRevision)
		if err != nil {
			return err
		}
		for _, name := range missingSetup {
			result.ConfigurationGaps = append(
				result.ConfigurationGaps, "secret_binding:"+name)
		}

		// Who can use the installation is its OU policy: the OUs that have an own row, open or closed. The
		// inherited and effective values are on the access page (/manage/apps/platform:<id>/access). A
		// large policy is capped, not refused: audience_total carries the full count.
		if err := e.queryRow(`SELECT COUNT(*) FROM app_ou_access WHERE app_key=?`, platformAppKey(installation)).Scan(&result.AudienceTotal); err != nil {
			return err
		}
		rows, err = e.query(`SELECT a.group_id,a.enabled,COALESCE(NULLIF(ug.name,''),'')
			FROM app_ou_access a
			LEFT JOIN user_groups ug ON ug.id=a.group_id
			WHERE a.app_key=?
			ORDER BY a.group_id LIMIT ?`,
			platformAppKey(installation), platformSettingsAudienceMax)
		if err != nil {
			return err
		}
		for rows.Next() {
			var groupName string
			var groupID int64
			var enabled int
			if err := rows.Scan(&groupID, &enabled, &groupName); err != nil {
				rows.Close()
				return err
			}
			item := platformSettingsAudience{Type: "ou", ID: strconv.FormatInt(groupID, 10), Name: groupName, Enabled: enabled != 0}
			if item.Name == "" {
				item.Name = item.ID
			}
			result.Audience = append(result.Audience, item)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}

		var namespace, state string
		var format, quota, inodes, observed, dataRevision int64
		err = e.queryRow(`SELECT id,state,data_format,quota_bytes,quota_inodes,observed_bytes,revision
			FROM app_platform_data_namespaces
			WHERE origin_installation_id=? OR owner_installation_id=?
			ORDER BY updated_ms DESC,id DESC LIMIT 1`,
			installation, installation).
			Scan(&namespace, &state, &format, &quota, &inodes, &observed, &dataRevision)
		switch {
		case err == nil:
			result.Data = &platformSettingsData{
				ID: namespace, State: state, Format: format,
				QuotaBytes:    strconv.FormatInt(quota, 10),
				QuotaInodes:   strconv.FormatInt(inodes, 10),
				ObservedBytes: strconv.FormatInt(observed, 10),
				Revision:      strconv.FormatInt(dataRevision, 10),
			}
			if state == "review_required" {
				result.ConfigurationGaps = append(result.ConfigurationGaps, "data_review_required")
			}
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}

		serviceEgress, err := loadPlatformSettingsServiceEgress(e, installation)
		if err != nil {
			return err
		}
		result.ServiceEgress = serviceEgress

		var pending int
		if err := e.queryRow(`SELECT COUNT(*)
			FROM app_platform_operations
			WHERE installation_id=? AND completed_ms IS NULL`,
			installation).Scan(&pending); err != nil {
			return err
		}
		var paused string
		if err := e.queryRow(`SELECT v FROM meta
			WHERE k='app_platform_restore_paused'`).Scan(&paused); err != nil {
			return err
		}
		result.ControlPaused = paused != "0"
		if result.ControlPaused {
			result.ConfigurationGaps = append(
				result.ConfigurationGaps, "control_paused")
		}
		if err := e.queryRow(`SELECT COUNT(*)
			FROM app_platform_recovery_sets
			WHERE installation_id=? AND state<>'deleted'`,
			installation).Scan(&result.Recovery.Count); err != nil {
			return err
		}
		if result.Recovery.Count > 0 {
			err := e.queryRow(`SELECT state
				FROM app_platform_recovery_sets
				WHERE installation_id=? AND state<>'deleted'
				ORDER BY updated_ms DESC,id DESC LIMIT 1`,
				installation).Scan(&result.Recovery.State)
			if err != nil {
				return err
			}
			result.Recovery.Pending = result.Recovery.State == "review_required" ||
				result.Recovery.State == "restoring" ||
				result.Recovery.State == "preparing"
			rows, err := e.query(`SELECT id,state,checkpoint_id,release_sha256,
				data_format,bytes,verified_ms
				FROM app_platform_recovery_sets
				WHERE installation_id=? AND state<>'deleted'
				ORDER BY created_ms DESC,id DESC LIMIT 16`,
				installation)
			if err != nil {
				return err
			}
			restoreBaseEligible := !result.ControlPaused &&
				pending == 0 &&
				result.DesiredState == "enabled" &&
				result.Phase == "recovery_required" &&
				result.Backend.Required &&
				result.Backend.Registered &&
				result.Backend.Enabled &&
				result.Data != nil &&
				result.Data.State == "active"
			for rows.Next() {
				var point platformSettingsRecoveryPoint
				var bytes int64
				var verified sql.NullInt64
				if err := rows.Scan(
					&point.ID, &point.State, &point.CheckpointID,
					&point.ReleaseSHA256, &point.Format, &bytes,
					&verified); err != nil {
					rows.Close()
					return err
				}
				point.Bytes = strconv.FormatInt(bytes, 10)
				if verified.Valid {
					point.VerifiedMS = strconv.FormatInt(
						verified.Int64, 10)
				}
				point.RestoreEligible = restoreBaseEligible &&
					point.State == "verified" &&
					point.ReleaseSHA256 == result.CurrentReleaseSHA256
				result.Recovery.Points = append(
					result.Recovery.Points, point)
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
			// The console check above is only a precheck: a point is offered for roll back when the admission the
			// review runs would accept it, and a repair is withheld only when that roll back is the failed update's own.
			for i := range result.Recovery.Points {
				point := &result.Recovery.Points[i]
				if !point.RestoreEligible {
					continue
				}
				admissible, repairResolves := s.platformRollbackAdmissible(e, installation, point.ID, control)
				point.RestoreEligible = admissible
				if admissible {
					result.RollbackEligible = true
					if !repairResolves {
						result.rollbackWithholdsRepair = true
					}
				}
			}
		}
		// A failed import, enable or repair of an installation whose latest lifecycle operation is its install leaves it
		// at the install's own generation, below the disable's: a repair is reviewed from there as well.
		if (generation >= 2 || (generation >= 1 && platformRepairFromRecovery(result.DesiredState, result.Phase))) &&
			!result.ControlPaused &&
			pending == 0 &&
			result.Backend.Required &&
			result.Backend.Registered &&
			result.Backend.Enabled &&
			platformValidSHA(result.CurrentReleaseSHA256) &&
			result.Data != nil &&
			result.Data.State == "active" &&
			((result.DesiredState == "disabled" &&
				(result.Phase == "disabled" ||
					result.Phase == "recovery_required" ||
					result.Phase == "review_required")) ||
				(result.DesiredState == "enabled" &&
					(result.Phase == "pending" ||
						result.Phase == "recovery_required" ||
						result.Phase == "review_required"))) {
			result.RepairEligible = true
		}
		// A failed update leaves the installation enabled and in recovery with its checkpoint: the way back is the roll
		// back, and a repair from that state cannot succeed, so it is not offered next to it. An ending at the snapshot
		// stage is the repair's own (it resolves it), and when the roll back's admission is unsure both are offered.
		if result.rollbackWithholdsRepair && result.DesiredState == "enabled" && result.Phase == "recovery_required" {
			result.RepairEligible = false
		}
		if !result.ControlPaused {
			if _, resolveErr := loadPlatformResolveKeepDataPlan(e, installation, control, false); resolveErr == nil {
				result.ResolveKeepDataEligible = true
			}
		}
		if !result.ControlPaused && pending == 0 && result.Backend.Required && result.Backend.Registered &&
			platformValidSHA(result.CurrentReleaseSHA256) && result.Data != nil && result.Data.State == "active" {
			running := result.DesiredState == "enabled" && result.Phase == "ready"
			stopped := result.DesiredState == "disabled" && result.Phase == "disabled"
			result.QuotaRaiseEligible = running || stopped
			result.ImportEligible = stopped && generation >= 2
		}
		recovery, err := platformMigrationRecoveryProjection(e, installation)
		if err != nil {
			return err
		}
		result.MigrationRecovery = recovery
		if result.ImageDelivery, err = s.platformImageDeliveryProjection(e, installation, result.CurrentReleaseSHA256); err != nil {
			return err
		}
		_, err = platformRevalidateActorWithoutPause(
			e, session, actor, control.nowMS)
		return err
	})
	return result, err
}

// platformMigrationRecoveryProjection finds the installation's failed update whose data migration is still
// waiting for a choice, and reports where its settlement stands. It returns nil when there is none.
func platformMigrationRecoveryProjection(e migExec, installation string) (*platformSettingsMigrationRecovery, error) {
	var operation, release string
	if err := e.queryRow(`SELECT o.id,p.target_release_sha256 FROM app_platform_operations o
		JOIN app_platform_review_plans p ON p.id=o.review_plan_id
		JOIN app_platform_installations i ON i.id=o.installation_id
		WHERE o.installation_id=? AND o.action='update' AND o.managed=1 AND o.stage='recovery_required' AND i.phase='recovery_required'
		AND EXISTS (SELECT 1 FROM app_platform_operation_effects f WHERE f.operation_id=o.id AND f.stage='migrate' AND f.effect_number=2)
		AND NOT EXISTS (SELECT 1 FROM app_platform_operation_effects f WHERE f.operation_id=o.id AND f.stage='recovered' AND f.state='applied')
		ORDER BY o.completed_ms DESC,o.id DESC LIMIT 1`, installation).Scan(&operation, &release); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	state, err := platformMigrationSettlementState(e, operation)
	if err != nil || state == "" {
		return nil, err
	}
	result := &platformSettingsMigrationRecovery{State: state, OperationID: operation, Choices: []platformSettingsMigrationChoice{}}
	if state == "blocked" {
		if result.Reason, err = platformMigrationSettlementReason(e, operation); err != nil {
			return nil, err
		}
	}
	if state != "settled" {
		return result, nil
	}
	var recoverySet string
	if err := e.queryRow(`SELECT id FROM app_platform_recovery_sets WHERE installation_id=? AND operation_id=? AND state='verified'`, installation, operation).Scan(&recoverySet); err != nil {
		return nil, err
	}
	var trust int64
	if err := e.queryRow(`SELECT p.revision FROM app_platform_publishers p JOIN app_platform_installations i ON i.publisher_id=p.id WHERE i.id=?`, installation).Scan(&trust); err != nil {
		return nil, err
	}
	result.Choices = append(result.Choices,
		platformSettingsMigrationChoice{Kind: "rollback", RecoverySetID: recoverySet},
		platformSettingsMigrationChoice{Kind: "retry", RecoversOperationID: operation, ReleaseSHA256: release, TrustRevision: strconv.FormatInt(trust, 10)})
	return result, nil
}

// loadPlatformSettingsServiceEgress reads the newest session event (opened or closed) of one installation from
// audit_log. The summary is not an audit row, so LastSummary stays null. The rows are Portal's own (actor
// system); an installation sees only its own.
func loadPlatformSettingsServiceEgress(e migExec, installation string) (platformSettingsServiceEgress, error) {
	var result platformSettingsServiceEgress
	read := func(first, second string) (*platformSettingsEgressEvent, error) {
		var action, at, detail string
		err := e.queryRow(`SELECT action,at,detail FROM audit_log
			WHERE target_type='app_platform_installation' AND target_id=? AND actor='system'
			AND action IN (?,?) ORDER BY id DESC LIMIT 1`,
			installation, first, second).Scan(&action, &at, &detail)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !json.Valid([]byte(detail)) {
			return nil, nil
		}
		event := strings.TrimPrefix(action, "app_platform.service_egress_")
		return &platformSettingsEgressEvent{At: at, Event: event, Detail: json.RawMessage(detail)}, nil
	}
	var err error
	if result.LastSession, err = read(platformServiceEgressAuditOpened, platformServiceEgressAuditClosed); err != nil {
		return result, err
	}
	return result, nil
}

// platformRollbackAdmissible is the console's read of the one predicate (platformRollbackFor): it supplies the runtime
// the candidate load needs. Anything it cannot establish is not admissible, so the roll back is not offered and the
// repair is not withheld.
func (s *Server) platformRollbackAdmissible(e migExec, installation, recoverySet string, control platformActorControl) (admissible, repairResolves bool) {
	dek, err := s.dek()
	if err != nil {
		return false, false
	}
	runtime, seed, err := s.platformDataRuntimeLocked(e, control.epoch, dek, " FOR SHARE")
	if err != nil {
		return false, false
	}
	defer clear(seed)
	return platformRollbackFor(e, installation, recoverySet, runtime, control.nowMS)
}

// platformRollbackFor is the one predicate for "this recovery set can be rolled back to", read-only: the same candidate
// load the restore review and its commit run. repairResolves is true when the failed update ended at a checkpoint
// stage, which a repair resolves: the repair is then not withheld and a refused repair is not redirected to the roll
// back. The console and the repair refusal both read it, so they cannot disagree.
func platformRollbackFor(e migExec, installation, recoverySet string, runtime platformRuntimeRegistration, now int64) (admissible, repairResolves bool) {
	candidate, err := loadPlatformManagedRestoreReviewCandidate(e, installation, recoverySet, runtime, now)
	if err != nil || candidate.runtimeID != runtime.id {
		return false, false
	}
	var code sql.NullString
	if err := e.queryRow(`SELECT o.error_code FROM app_platform_operations o JOIN app_platform_recovery_sets r ON r.operation_id=o.id WHERE r.id=?`, recoverySet).Scan(&code); err != nil {
		return false, false
	}
	return true, platformCheckpointRefusalCode(code.String)
}
