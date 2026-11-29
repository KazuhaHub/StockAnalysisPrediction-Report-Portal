package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
)

// An update that failed before its target ever started leaves the source stopped and removed, with the
// checkpoint taken and nothing in doubt. There is nothing for an administrator to review: the platform submits the
// roll back to the source itself, the same restore an administrator would, and the application comes back running
// the old version with the failed update in its history. An update that failed after a target started is not
// handled here: its outcome is in doubt, so it stays with the administrator.

// platformAutoRollbackBatch bounds how many failed updates one tick considers.
const platformAutoRollbackBatch = 8

// platformAutoRollbackKey is the idempotency key of the roll back the platform submits for a failed update. It is
// derived from the update, so the platform submits at most one per update, however often the driver runs.
func platformAutoRollbackKey(updateOperation string) string {
	return platformDerivedUUID("auto-rollback", updateOperation)
}

// autoRollBackUnstartedUpdates admits the roll back of each failed update that never started a target. It is
// restartable: a candidate that already has its roll back (the key exists) is skipped, and one that is not yet
// admissible (an image load still in doubt, a pause) is tried again on the next tick. One candidate's failure
// never fails the tick.
func (s *Server) autoRollBackUnstartedUpdates(ctx context.Context) (int, error) {
	rows, err := s.st.queryContext(ctx, `SELECT o.id,o.installation_id FROM app_platform_operations o
		WHERE o.action='update' AND o.managed=1 AND o.stage='recovery_required' AND o.completed_ms IS NOT NULL
		AND o.error_code=? AND o.lease_owner IS NULL
		AND NOT EXISTS (SELECT 1 FROM app_platform_operations n WHERE n.installation_id=o.installation_id AND n.id<>o.id
			AND n.target_generation>=o.target_generation)
		AND NOT EXISTS (SELECT 1 FROM app_platform_operation_effects f WHERE f.operation_id=o.id AND f.stage='recovered')
		ORDER BY o.completed_ms,o.id LIMIT ?`, platformUpdateRecoveryCode, platformAutoRollbackBatch)
	if err != nil {
		return 0, err
	}
	type candidate struct{ id, installation string }
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.installation); err != nil {
			rows.Close()
			return 0, err
		}
		candidates = append(candidates, c)
	}
	err = rows.Err()
	rows.Close()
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
	var scope, username, created, authority, updateEpoch, stage string
	var generation int64
	if err := e.queryRow(`SELECT p.actor_scope,p.username,p.account_created,p.account_generation,p.authority_fingerprint,o.controller_epoch,o.stage
		FROM app_platform_operations o JOIN app_platform_review_plans p ON p.id=o.review_plan_id
		WHERE o.id=? AND o.installation_id=? AND o.action='update' AND o.managed=1`, update, installation).
		Scan(&scope, &username, &created, &generation, &authority, &updateEpoch, &stage); err != nil ||
		stage != "recovery_required" || updateEpoch != epoch {
		return false, nil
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
	// The plan carries the failed update's own authority forward and is consumed in this transaction: the
	// platform acts for the operation that began the update, not for a new session.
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
		Generation   int64
		Managed      bool
	}{planID, "restore", recoverySet, update, "update_never_started", candidate.plan.TargetGeneration, true})
	if _, err := e.exec(`INSERT INTO audit_log(at,actor,actor_ou,action,target_type,target_id,detail,ip)
		VALUES(?,'system',0,'app_platform.operation_admitted','app_platform_operation',?,?,'')`,
		databaseNowRFC3339(now), operationID, string(detail)); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
