package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

var errRuntimeSecretProvisioningActive = errors.New("runtime credential provisioning attempt is still active on this controller")

func (tr *TestRunner) markRuntimeOverrideSecretAttemptActive(id string) func() {
	id = strings.TrimSpace(id)
	if tr == nil || id == "" {
		return func() {}
	}
	tr.secretRecovery.mu.Lock()
	if tr.secretRecovery.active == nil {
		tr.secretRecovery.active = make(map[string]struct{})
	}
	tr.secretRecovery.active[id] = struct{}{}
	tr.secretRecovery.mu.Unlock()
	return func() {
		tr.secretRecovery.mu.Lock()
		delete(tr.secretRecovery.active, id)
		tr.secretRecovery.mu.Unlock()
	}
}

func (tr *TestRunner) runtimeOverrideSecretAttemptActive(id string) bool {
	if tr == nil {
		return false
	}
	tr.secretRecovery.mu.Lock()
	_, active := tr.secretRecovery.active[strings.TrimSpace(id)]
	tr.secretRecovery.mu.Unlock()
	return active
}

// scheduleRuntimeOverrideSecretAttemptReconciliation performs boot recovery for
// attempts whose lease has already expired and schedules a one-shot recovery
// for attempts created shortly before a controller restart.
func (tr *TestRunner) scheduleRuntimeOverrideSecretAttemptReconciliation() {
	if tr == nil || tr.secretAttemptStore == nil || tr.runnerExecutionSlot() != 0 || !tr.beginRuntimeOverrideSecretRecovery() {
		return
	}
	defer tr.endRuntimeOverrideSecretRecovery()
	attempts, err := tr.secretAttemptStore.ListRuntimeSecretProvisioningAttempts()
	if err != nil {
		slog.Warn("runtime credential provisioning recovery scan failed", "error", err)
		tr.scheduleRuntimeOverrideSecretAttempt("", time.Now().Add(runtimeOverrideSecretRecoveryRetry))
		return
	}
	now := time.Now().UTC()
	for _, attempt := range attempts {
		if attempt == nil {
			continue
		}
		if !attempt.LeaseExpiresAt.After(now) {
			if tr.holdsExecutionLeadership() && tr.runnerExecutionSlot() == 0 {
				if err := tr.reconcileRuntimeOverrideSecretAttempt(attempt); err != nil {
					slog.Warn("runtime credential provisioning recovery failed", "attempt_id", attempt.ID, "test_id", attempt.TestID, "error", err)
					tr.scheduleRuntimeOverrideSecretAttempt(attempt.ID, now.Add(runtimeOverrideSecretRecoveryRetry))
				}
			}
			continue
		}
		tr.scheduleRuntimeOverrideSecretAttempt(attempt.ID, attempt.LeaseExpiresAt)
	}
	// Another controller may journal an attempt and die, or leave it to
	// recovery, without this process ever learning of it: keep a periodic
	// sweep armed so the leader reconciles such a journal within about one
	// lease rather than at its next restart or leadership change.
	tr.scheduleRuntimeOverrideSecretAttempt("", now.Add(runtimeOverrideSecretRecoverySweep))
}

func (tr *TestRunner) scheduleRuntimeOverrideSecretAttempt(_ string, expiresAt time.Time) {
	if tr == nil || tr.runnerExecutionSlot() != 0 {
		return
	}
	delay := time.Until(expiresAt)
	if delay < 0 {
		delay = 0
	}
	tr.secretRecovery.mu.Lock()
	if tr.secretRecovery.stopped {
		tr.secretRecovery.mu.Unlock()
		return
	}
	if tr.secretRecovery.timer != nil && !expiresAt.Before(tr.secretRecovery.at) {
		tr.secretRecovery.mu.Unlock()
		return
	}
	if tr.secretRecovery.timer != nil {
		tr.secretRecovery.timer.Stop()
	}
	tr.secretRecovery.generation++
	generation := tr.secretRecovery.generation
	tr.secretRecovery.at = expiresAt
	tr.secretRecovery.timer = time.AfterFunc(delay, func() {
		tr.secretRecovery.mu.Lock()
		if tr.secretRecovery.stopped || tr.secretRecovery.generation != generation {
			tr.secretRecovery.mu.Unlock()
			return
		}
		tr.secretRecovery.timer = nil
		tr.secretRecovery.at = time.Time{}
		// Register before releasing the admission guard. Shutdown can now stop
		// new callbacks and still wait for this already-owned callback.
		tr.beginRuntimeOverrideSecretRecoveryLocked()
		tr.secretRecovery.mu.Unlock()
		defer tr.endRuntimeOverrideSecretRecovery()
		if tr.runnerExecutionSlot() != 0 {
			return
		}
		if !tr.holdsExecutionLeadership() {
			// A follower keeps the sweep armed: leadership may move here
			// without this process observing a term transition.
			tr.scheduleRuntimeOverrideSecretAttempt("", time.Now().Add(runtimeOverrideSecretRecoverySweep))
			return
		}
		if err := tr.reconcileExpiredRuntimeOverrideSecretAttempts(time.Now().UTC()); err != nil {
			slog.Warn("runtime credential provisioning recovery retry failed", "error", err)
			tr.scheduleRuntimeOverrideSecretAttempt("", time.Now().Add(runtimeOverrideSecretRecoveryRetry))
			return
		}
		// The timer is coalesced. After clearing expired attempts, rescan once to
		// arm it for the next future lease.
		tr.scheduleRuntimeOverrideSecretAttemptReconciliation()
	})
	tr.secretRecovery.mu.Unlock()
}

func (tr *TestRunner) stopRuntimeOverrideSecretAttemptReconciliation() {
	if tr == nil {
		return
	}
	tr.secretRecovery.mu.Lock()
	tr.secretRecovery.stopped = true
	tr.secretRecovery.generation++
	if tr.secretRecovery.timer != nil {
		tr.secretRecovery.timer.Stop()
	}
	tr.secretRecovery.timer = nil
	tr.secretRecovery.at = time.Time{}
	tr.secretRecovery.mu.Unlock()
}

func (tr *TestRunner) reconcileExpiredRuntimeOverrideSecretAttempts(now time.Time) error {
	if tr == nil || tr.secretAttemptStore == nil || tr.runnerExecutionSlot() != 0 {
		return nil
	}
	if !tr.beginRuntimeOverrideSecretRecovery() {
		return errRunnerShuttingDown
	}
	defer tr.endRuntimeOverrideSecretRecovery()
	if !tr.holdsExecutionLeadership() {
		return errNotExecutionLeader
	}
	attempts, err := tr.secretAttemptStore.ListRuntimeSecretProvisioningAttempts()
	if err != nil {
		return fmt.Errorf("list runtime credential provisioning journals: %w", err)
	}
	var reconcileErr error
	for _, attempt := range attempts {
		if attempt == nil || attempt.LeaseExpiresAt.After(now) {
			continue
		}
		if err := tr.reconcileRuntimeOverrideSecretAttempt(attempt); err != nil {
			reconcileErr = errors.Join(reconcileErr, fmt.Errorf("reconcile runtime credential provisioning attempt %s: %w", attempt.ID, err))
		}
	}
	return reconcileErr
}

func (tr *TestRunner) reconcileRuntimeOverrideSecretAttempt(record *storage.RuntimeSecretProvisioningAttempt) error {
	if record == nil {
		return nil
	}
	// An expired lease means a previous controller may have died, but it does
	// not prove a non-cooperative provider call in this process has stopped. Do
	// not race compensation against a late successful create; panic unwinding
	// removes this marker and leaves the durable timer armed for recovery.
	if tr.runtimeOverrideSecretAttemptActive(record.ID) {
		return errRuntimeSecretProvisioningActive
	}
	resourceType := strings.ToLower(strings.TrimSpace(record.ResourceType))
	if resourceType == "" {
		resourceType = "test"
	}
	attempt := runtimeOverrideSecretAttempt{
		ID:           record.ID,
		Actor:        record.Actor,
		ResourceType: resourceType,
		ResourceID:   strings.TrimSpace(record.TestID),
		AuditActor: testCreationActor{
			Type:        record.AuditActorType,
			Subject:     record.AuditActorSubject,
			DisplayName: record.AuditActorDisplayName,
		},
		Names:          append([]string(nil), record.SecretNames...),
		LeaseExpiresAt: record.LeaseExpiresAt,
	}
	if resourceType == "scenario_retirement" {
		// A follower's deferred retirement (deferRuntimeOverrideSecretRetirement):
		// the leader retires the names nothing references now, and runs
		// created from the previous scenario version keep theirs. The scan
		// and delete hold the project's mutation gate exclusively, so a run
		// this leader is creating (which holds the gate shared through its
		// durable insert) either stored its reference before the scan or
		// starts after the delete. The gate is only tried: a sweep may run
		// inside a project mutation, and must not wait behind a project
		// deletion; a busy project keeps the journal for the next sweep.
		release, acquired := tr.projectDeletionGates.tryAcquireExclusive(record.ProjectID)
		if !acquired {
			tr.scheduleRuntimeOverrideSecretAttempt(record.ID, time.Now().Add(runtimeOverrideSecretRecoveryRetry))
			return nil
		}
		defer release()
		names := append([]string(nil), record.SecretNames...)
		sort.Strings(names)
		retireResourceType := "scenario"
		retireTrigger := "deferred_scenario_retirement"
		if strings.HasPrefix(strings.TrimSpace(record.Actor), "runtime-test-retirement:") {
			retireResourceType = "test"
			retireTrigger = "deferred_test_retirement"
		}
		tr.retireRuntimeOverrideSecretNames(record.ProjectID, names, retireResourceType, strings.TrimSpace(record.RefKey), attempt.AuditActor, retireTrigger, nil)
		return tr.completeRuntimeOverrideSecretAttempt(attempt)
	}
	for _, name := range record.SecretNames {
		attempt.Candidates = append(attempt.Candidates, runtimeOverrideSecretRollbackCandidate{
			Name:      name,
			Ambiguous: true,
		})
	}
	if resourceType == "scenario" {
		if tr.scenarioStore == nil {
			return fmt.Errorf("scenario persistence is unavailable")
		}
		scenario, scripts, err := tr.scenarioStore.GetScenario(strings.TrimSpace(record.TestID))
		if err == nil && scenario != nil {
			tr.mu.RLock()
			projectID, singleProject := tr.storedScenarioProjectIDLocked(scenario, scripts)
			tr.mu.RUnlock()
			if singleProject && normalizeProjectID(projectID) == normalizeProjectID(record.ProjectID) {
				if scenarioRuntimeCommitFingerprint(scenario, scripts) == strings.TrimSpace(record.CommitFingerprint) {
					return tr.completeRuntimeOverrideSecretAttempt(attempt)
				}
				// A scenario saved again since (an edit echoing the masked
				// values inside the journal's lease), or the earlier version an
				// update failed to replace, no longer matches the fingerprint
				// but may still use some of these credentials. Rolling those
				// back would leave its references dangling; the rest are
				// rolled back as usual.
				if referenced, unreferenced := scenarioRuntimeSecretReferences(scenario, scripts, record.SecretNames); len(referenced) > 0 {
					if len(unreferenced) == 0 {
						return tr.completeRuntimeOverrideSecretAttempt(attempt)
					}
					attempt.Candidates = attempt.Candidates[:0]
					for _, name := range unreferenced {
						attempt.Candidates = append(attempt.Candidates, runtimeOverrideSecretRollbackCandidate{Name: name, Ambiguous: true})
					}
					return tr.rollbackRuntimeOverrideSecretAttempt(record.ProjectID, record.TestID, attempt, "expired_provisioning_attempt")
				}
			}
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check durable scenario for runtime credential recovery: %w", err)
		}
		return tr.rollbackRuntimeOverrideSecretAttempt(record.ProjectID, record.TestID, attempt, "expired_provisioning_attempt")
	}
	if resourceType != "test" {
		return fmt.Errorf("unsupported runtime credential provisioning resource type %q", resourceType)
	}
	if tr.testStore == nil {
		return fmt.Errorf("test persistence is unavailable")
	}
	test, err := tr.testStore.GetTest(strings.TrimSpace(record.TestID))
	intended := &storage.TestRecord{
		ID:                 strings.TrimSpace(record.TestID),
		MaterializationKey: strings.TrimSpace(record.MaterializationKey),
		RefKey:             strings.TrimSpace(record.RefKey),
	}
	legacyRestoreAttempt := strings.TrimSpace(record.AuditActorSubject) == "controller:runtime-restore"
	if !legacyRestoreAttempt && err == nil && test != nil &&
		normalizeProjectID(test.ProjectID) == normalizeProjectID(record.ProjectID) &&
		sameTestMaterialization(test, intended) {
		// Matching durable ownership proves this exact materialization committed
		// even if the process died before deleting its journal. Test ID and project
		// alone are insufficient because a colliding run may own the same ID.
		return tr.completeRuntimeOverrideSecretAttempt(runtimeOverrideSecretAttempt{ID: record.ID, Actor: record.Actor})
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check durable test for runtime credential recovery: %w", err)
	}
	return tr.rollbackRuntimeOverrideSecretAttempt(record.ProjectID, record.TestID, attempt, "expired_provisioning_attempt")
}

// beginRuntimeOverrideSecretRecovery is shared by synchronous scans and timer
// callbacks. No recovery store/provider work may escape this shutdown fence.
func (tr *TestRunner) beginRuntimeOverrideSecretRecovery() bool {
	if tr == nil {
		return false
	}
	tr.secretRecovery.mu.Lock()
	defer tr.secretRecovery.mu.Unlock()
	if tr.secretRecovery.stopped {
		return false
	}
	tr.beginRuntimeOverrideSecretRecoveryLocked()
	return true
}
func (tr *TestRunner) beginRuntimeOverrideSecretRecoveryLocked() {
	if tr.secretRecovery.running == 0 {
		tr.secretRecovery.drained = make(chan struct{})
	}
	tr.secretRecovery.running++
}
func (tr *TestRunner) endRuntimeOverrideSecretRecovery() {
	tr.secretRecovery.mu.Lock()
	tr.secretRecovery.running--
	if tr.secretRecovery.running == 0 {
		close(tr.secretRecovery.drained)
	}
	tr.secretRecovery.mu.Unlock()
}

// waitRuntimeOverrideSecretAttemptReconciliation never fabricates cancellation
// of a store/provider call which ignores context. A successful drain proves all
// admitted recovery work has returned; a deadline reports the retained work.
func (tr *TestRunner) waitRuntimeOverrideSecretAttemptReconciliation(ctx context.Context) error {
	if tr == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tr.stopRuntimeOverrideSecretAttemptReconciliation()
	tr.secretRecovery.mu.Lock()
	running, drained := tr.secretRecovery.running, tr.secretRecovery.drained
	tr.secretRecovery.mu.Unlock()
	if running == 0 {
		return nil
	}
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// scenarioRuntimeSecretReferences splits the named governed runtime
// credentials into those the stored scenario still references and the rest.
// A scenario that cannot be encoded references none of them.
func scenarioRuntimeSecretReferences(scenario *storage.Scenario, scripts []storage.ScenarioScript, names []string) (referenced, unreferenced []string) {
	payload, err := json.Marshal(struct {
		Scenario *storage.Scenario
		Scripts  []storage.ScenarioScript
	}{scenario, scripts})
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if err == nil && strings.Contains(string(payload), "{{secret."+name+"}}") {
			referenced = append(referenced, name)
		} else {
			unreferenced = append(unreferenced, name)
		}
	}
	return referenced, unreferenced
}
