package api

import (
	"context"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func recoveryTimerArmedAt(runner *TestRunner) (bool, time.Time) {
	runner.secretRecovery.mu.Lock()
	defer runner.secretRecovery.mu.Unlock()
	return runner.secretRecovery.timer != nil, runner.secretRecovery.at
}

// With no attempt of its own to wait for, a controller still rescans the
// journal periodically, so an attempt another controller left behind is
// reconciled within about one lease.
func TestRuntimeCredentialRecoveryKeepsAPeriodicSweepArmed(t *testing.T) {
	records, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = records.Close() })
	runner := &TestRunner{secretAttemptStore: records}
	t.Cleanup(runner.stopRuntimeOverrideSecretAttemptReconciliation)

	before := time.Now()
	runner.scheduleRuntimeOverrideSecretAttemptReconciliation()
	armed, at := recoveryTimerArmedAt(runner)
	if !armed {
		t.Fatal("an empty journal scan left no recovery sweep armed")
	}
	if at.Before(before) || at.After(time.Now().Add(runtimeOverrideSecretRecoverySweep)) {
		t.Fatalf("recovery sweep armed for %s, want within %s", at, runtimeOverrideSecretRecoverySweep)
	}
}

// A follower's recovery timer does no work but stays armed, so the sweep
// continues if this controller later holds the lease.
func TestRuntimeCredentialRecoveryTimerStaysArmedOnAFollower(t *testing.T) {
	records, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = records.Close() })
	runner := &TestRunner{secretAttemptStore: records, leadership: newExecutionLeadership(nil, "follower")}
	t.Cleanup(runner.stopRuntimeOverrideSecretAttemptReconciliation)

	runner.scheduleRuntimeOverrideSecretAttempt("", time.Now())
	deadline := time.Now().Add(2 * time.Second)
	for {
		armed, at := recoveryTimerArmedAt(runner)
		if armed && at.After(time.Now().Add(runtimeOverrideSecretRecoverySweep/2)) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("follower recovery timer: armed=%v at=%s, want the periodic sweep re-armed", armed, at)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// An expired journal another controller left for a scenario no longer blocks
// that scenario's next typed-credential save on the leader: the save
// reconciles it (rolling back the uncommitted value) and proceeds.
func TestScenarioCredentialSaveReconcilesAnExpiredAttemptLeftByAnotherController(t *testing.T) {
	f := newRotationFixture(t, "script-a")
	const scenarioID = "33333333-3333-4333-8333-333333333333"
	const orphanActor = "runtime-scenario:" + scenarioID + ":attempt:follower"
	orphan := runtimeOverrideSecretName(scenarioID, 0, "env.API_TOKEN")
	if _, err := f.secrets.Create(context.Background(), storage.DefaultProjectID, orphan, "uncommitted", orphanActor); err != nil {
		t.Fatal(err)
	}
	attempts := f.records.(storage.RuntimeSecretProvisioningAttemptStore)
	if created, err := attempts.CreateRuntimeSecretProvisioningAttempt(&storage.RuntimeSecretProvisioningAttempt{
		ID: "44444444-4444-4444-8444-444444444444", ProjectID: storage.DefaultProjectID, ResourceType: "scenario", TestID: scenarioID,
		CommitFingerprint: "sha256:never-committed", Actor: orphanActor, SecretNames: []string{orphan},
		LeaseExpiresAt: time.Now().Add(-time.Minute), CreatedAt: time.Now().Add(-6 * time.Minute),
	}); err != nil || !created {
		t.Fatalf("CreateRuntimeSecretProvisioningAttempt = %v, %v", created, err)
	}

	scenario, err := f.server.runner.StoreScenarioWithID(scenarioID, rotationScenario(tokenGroup("Group A", "script-a", "typed-secret")))
	if err != nil {
		t.Fatalf("StoreScenarioWithID with an expired foreign journal: %v", err)
	}
	if _, value := f.groupCredential(scenario.ID, "Group A", envToken); value != "typed-secret" {
		t.Fatalf("scenario resolves %q, want typed-secret", value)
	}
	if left, err := attempts.ListRuntimeSecretProvisioningAttempts(); err != nil || len(left) != 0 {
		t.Fatalf("provisioning journals after the save = %#v, %v", left, err)
	}
}
