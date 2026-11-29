package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"sync"
)

// An update that failed before its target ever started leaves the source stopped and removed, with the
// checkpoint taken and nothing in doubt. There is nothing for an administrator to review: the platform submits the
// roll back to the source itself, the same restore an administrator would, and the application comes back running
// the old version with the failed update in its history. An update that failed after a target started is not
// handled here: its outcome is in doubt, so it stays with the administrator.

// platformAutoRollbackBatch bounds how many failed updates one tick considers.
const platformAutoRollbackBatch = 8

// platformAutoRollbackState rotates the candidate scan, so rows that stay ineligible cannot starve the ones behind
// them, and remembers which skips were already logged.
type platformAutoRollbackState struct {
	mu       sync.Mutex
	afterMS  int64
	afterID  string
	reported map[string]string
}

// logOnce logs a skip once per update and reason.
func (a *platformAutoRollbackState) logOnce(update, reason string) {
	a.mu.Lock()
	if a.reported == nil {
		a.reported = map[string]string{}
	}
	seen := a.reported[update] == reason
	a.reported[update] = reason
	a.mu.Unlock()
	if !seen {
		log.Printf("app-platform automatic roll back of %s skipped: %s", update, reason)
	}
}

// platformAutoRollbackKey is the idempotency key of the roll back the platform submits for a failed update. It is
// derived from the update, so the platform submits at most one per update, however often the driver runs.
func platformAutoRollbackKey(updateOperation string) string {
	return platformDerivedUUID("auto-rollback", updateOperation)
}

type platformAutoRollbackCandidate struct {
	id, installation string
	completed        int64
}

// platformAutoRollbackCandidates reads one window of failed updates after the rotation position. The filters that
// can be read from the rows (epoch, state of the installation, no migration, a verified recovery set, no operation
// created after the update) are in SQL, so ineligible updates do not occupy the window; the window then moves on
// from its last row and wraps at the end.
func (s *Server) platformAutoRollbackCandidates(ctx context.Context) ([]platformAutoRollbackCandidate, error) {
	state := &s.autoRollback
	for pass := 0; pass < 2; pass++ {
		state.mu.Lock()
		afterMS, afterID := state.afterMS, state.afterID
		state.mu.Unlock()
		rows, err := s.st.queryContext(ctx, `SELECT o.id,o.installation_id,o.completed_ms FROM app_platform_operations o
			JOIN app_platform_installations i ON i.id=o.installation_id
			WHERE o.action='update' AND o.managed=1 AND o.stage='recovery_required' AND o.completed_ms IS NOT NULL
			AND o.error_code=? AND o.lease_owner IS NULL
			AND (o.completed_ms>? OR (o.completed_ms=? AND o.id>?))
			AND i.desired_state='enabled' AND i.phase='recovery_required'
			AND o.controller_epoch=(SELECT v FROM meta WHERE k='app_platform_controller_epoch') AND i.controller_epoch=o.controller_epoch
			AND NOT EXISTS (SELECT 1 FROM app_platform_operations n WHERE n.installation_id=o.installation_id AND n.id<>o.id
				AND (n.created_ms>o.created_ms OR (n.created_ms=o.created_ms AND n.id>o.id)))
			AND NOT EXISTS (SELECT 1 FROM app_platform_operation_effects f WHERE f.operation_id=o.id AND (f.stage='recovered' OR (f.stage='migrate' AND f.effect_number=2)))
			AND EXISTS (SELECT 1 FROM app_platform_recovery_sets r WHERE r.operation_id=o.id AND r.state='verified')
			ORDER BY o.completed_ms,o.id LIMIT ?`, platformUpdateRecoveryCode, afterMS, afterMS, afterID, platformAutoRollbackBatch)
		if err != nil {
			return nil, err
		}
		var out []platformAutoRollbackCandidate
		for rows.Next() {
			var c platformAutoRollbackCandidate
			if err := rows.Scan(&c.id, &c.installation, &c.completed); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, c)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		state.mu.Lock()
		if len(out) < platformAutoRollbackBatch {
			// The end of the list: the next tick starts again from the beginning.
			state.afterMS, state.afterID = 0, ""
		} else {
			state.afterMS, state.afterID = out[len(out)-1].completed, out[len(out)-1].id
		}
		state.mu.Unlock()
		if len(out) > 0 || afterMS == 0 {
			return out, nil
		}
	}
	return nil, nil
}

// autoRollBackUnstartedUpdates admits the roll back of each failed update that never started a target. It is
// restartable: a candidate that already has its roll back (the key exists) is skipped, and one that is not yet
// admissible (an image load still in doubt, a pause) is tried again on a later tick. One candidate's failure
// never fails the tick.
func (s *Server) autoRollBackUnstartedUpdates(ctx context.Context) (int, error) {
	candidates, err := s.platformAutoRollbackCandidates(ctx)
	if err != nil {
		return 0, err
	}
	admitted := 0
	for _, c := range candidates {
		ok, err := s.autoRollBackUnstartedUpdate(ctx, c.id, c.installation)
		if err != nil {
			log.Printf("app-platform automatic roll back of %s: %v", c.id, err)
			continue
		}
		if ok {
			admitted++
		}
	}
	return admitted, nil
}

// platformPlanActorAuthorised reports whether the account that reviewed the failed update is still the same
// administrator, by the rule an install's sponsor is held to: present, an admin, active, not expired, the same account
// (creation time) and generation. The roll back is admitted under the update's own authority only while it holds.
func platformPlanActorAuthorised(e migExec, username, created string, generation, now int64) bool {
	return platformInstallSponsor(e, sql.NullString{String: username, Valid: true}, created, generation, now) == nil
}

// platformSystemActor is the identity of a roll back the platform submits when the failed update's administrator is
// unavailable: no account, and a scope, creation marker, generation and authority that name no administrator.
func platformSystemActor() (scope, created string, generation int64, authority string) {
	return platformDigest([]byte("portal-system-actor/auto-rollback")), "system", 0, platformDigest([]byte("portal-system-authority/auto-rollback"))
}

// autoRollBackUnstartedUpdate admits one roll back. Every guard that does not hold returns (false, nil) and
// leaves the update with the administrator: the guards fail closed.
func (s *Server) autoRollBackUnstartedUpdate(ctx context.Context, update, installation string) (bool, error) {
	dek, err := s.dek()
	if err != nil {
		return false, err
	}
	tx, err := s.st.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	e := migExec{s: s.st, ex: platformContextTx{Tx: tx, ctx: ctx}}
	if err := lockOUMutation(e); err != nil {
		return false, err
	}
	if err := lockPlatformPublisherTrust(e); err != nil {
		return false, err
	}
	var paused, epoch string
	if err := e.queryRow(`SELECT v FROM meta WHERE k='app_platform_restore_paused'`).Scan(&paused); err != nil || paused != "0" {
		return false, nil
	}
	if err := e.queryRow(`SELECT v FROM meta WHERE k='app_platform_controller_epoch'`).Scan(&epoch); err != nil {
		return false, nil
	}
	now, err := platformDatabaseNow(e)
	if err != nil {
		return false, err
	}
	keyDigest := platformIdempotencySHA(platformAutoRollbackKey(update))
	var taken int
	if err := e.queryRow(`SELECT COUNT(*) FROM app_platform_operations WHERE installation_id=? AND idempotency_sha256=?`,
		installation, keyDigest).Scan(&taken); err != nil || taken != 0 {
		return false, err
	}
	// Never started, with no migration: every other ending (a migration, a started target) is the
	// administrator's to review.
	if state, err := platformMigrationSettlementState(e, update); err != nil || state != "" {
		return false, err
	}
	if never, err := platformUpdateNeverStarted(e, update); err != nil || !never {
		return false, err
	}
	var scope, created, authority, updateEpoch, stage string
	var username sql.NullString
	var generation int64
	if err := e.queryRow(`SELECT p.actor_scope,p.username,p.account_created,p.account_generation,p.authority_fingerprint,o.controller_epoch,o.stage
		FROM app_platform_operations o JOIN app_platform_review_plans p ON p.id=o.review_plan_id
		WHERE o.id=? AND o.installation_id=? AND o.action='update' AND o.managed=1`, update, installation).
		Scan(&scope, &username, &created, &generation, &authority, &updateEpoch, &stage); err != nil ||
		stage != "recovery_required" || updateEpoch != epoch {
		return false, nil
	}
	// The failed update's administrator may be gone, demoted, expired or recreated since. The platform does not act as
	// them then: the plan carries no account and none of that account's scope, generation or authority.
	actor := "update_administrator"
	unavailable := !username.Valid || !platformPlanActorAuthorised(e, username.String, created, generation, now)
	if unavailable {
		username = sql.NullString{}
		scope, created, generation, authority = platformSystemActor()
		actor = "unavailable"
	}
	var recoverySet string
	if err := e.queryRow(`SELECT id FROM app_platform_recovery_sets WHERE operation_id=? AND installation_id=? AND state='verified'`,
		update, installation).Scan(&recoverySet); err != nil {
		return false, nil
	}
	runtime, seed, err := s.platformDataRuntime(e, epoch, dek)
	if err != nil {
		return false, err
	}
	defer clear(seed)
	candidate, err := loadPlatformManagedRestoreReviewCandidate(e, installation, recoverySet, runtime, now)
	if err != nil || candidate.runtimeID != runtime.id {
		return false, nil
	}
	trust, err := loadPlatformPublisherTrust(e)
	if err != nil {
		return false, err
	}
	if _, err := platformVerifyStoredRelease(e, candidate.plan.ReleaseSHA256, candidate.trustRevision, trust, now); err != nil {
		return false, nil
	}
	var pending int
	if err := e.queryRow(`SELECT COUNT(*) FROM app_platform_operations WHERE installation_id=? AND completed_ms IS NULL`, installation).Scan(&pending); err != nil || pending != 0 {
		return false, err
	}
	raw, err := json.Marshal(candidate.plan)
	if err != nil {
		return false, err
	}
	planID, err := platformNewUUID()
	if err != nil {
		return false, err
	}
	digest := platformDigest(raw)
	// The plan is consumed in this transaction.
	if _, err := e.exec(`INSERT INTO app_platform_review_plans(
		id,installation_id,app_id,publisher_id,action,source_release_sha256,target_release_sha256,
		installation_revision,policy_revision,trust_revision,controller_epoch,actor_scope,username,account_created,
		account_generation,authority_fingerprint,plan_sha256,plan_json,expires_ms,consumed_ms,created_ms,updated_ms)
		VALUES(?,?,?,?,'restore',?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		planID, installation, candidate.appID, candidate.publisherID, candidate.plan.ReleaseSHA256, candidate.plan.ReleaseSHA256,
		candidate.updateRevision, candidate.policyRevision, candidate.trustRevision, epoch, scope, username, created,
		generation, authority, digest, string(raw), now+platformReviewPlanValidityMS, now, now, now); err != nil {
		return false, err
	}
	request, _ := json.Marshal([]string{"portal-operation-commit/v1", planID, digest})
	operationID, err := platformNewUUID()
	if err != nil {
		return false, err
	}
	if err := insertPlatformOperation(e, platformOperationRow{
		ID: operationID, InstallationID: installation, ReviewPlanID: planID, ActorScope: scope,
		IdempotencySHA: keyDigest, RequestSHA: platformDigest(request), Action: "restore", Managed: true,
		SourceGeneration: candidate.plan.SourceGeneration, TargetGeneration: candidate.plan.TargetGeneration,
		Stage: "quiesce", StateRevision: 4, ControllerEpoch: epoch, NowMS: now}); err != nil {
		if errors.Is(err, errAppPlatformOperationConflict) {
			// An image load with no verdict: tried again once it is settled.
			return false, nil
		}
		return false, err
	}
	detail, _ := json.Marshal(struct {
		Plan, Action string
		RecoverySet  string `json:"recovery_set_id"`
		Update       string `json:"failed_update_operation_id"`
		Trigger      string `json:"trigger"`
		Actor        string `json:"update_administrator"`
		Generation   int64
		Managed      bool
	}{planID, "restore", recoverySet, update, "update_never_started", actor, candidate.plan.TargetGeneration, true})
	if _, err := e.exec(`INSERT INTO audit_log(at,actor,actor_ou,action,target_type,target_id,detail,ip)
		VALUES(?,'system',0,'app_platform.operation_admitted','app_platform_operation',?,?,'')`,
		databaseNowRFC3339(now), operationID, string(detail)); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if unavailable {
		s.autoRollback.logOnce(update, "the administrator of the failed update is no longer authorised; rolled back as the system")
	}
	return true, nil
}
