package api

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// nonAtomicScheduleApprovalStore exposes only storage.Store's schedule
// contract: it cannot write a schedule and its approval in one transaction,
// nor resolve an approval atomically.
type nonAtomicScheduleApprovalStore struct{ Store storage.Store }

// TestScenarioScheduleApprovalResolutionFailsClosedWithoutAtomicStore: a
// pending approval written through the atomic store cannot be resolved once
// the runner's store lacks the atomic resolution contract, and neither row
// changes.
func TestScenarioScheduleApprovalResolutionFailsClosedWithoutAtomicStore(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = base.Close() })
	runner := NewTestRunner(10, NewHub(), base)
	storePreflightScript(runner, "schedule-resolution-script", storage.DefaultProjectID)
	scenario, err := runner.StoreScenario(CreateScenarioRequest{
		Name: "schedule resolution", Duration: "1m",
		Groups: []CreateGroupEntry{{ScriptID: "schedule-resolution-script", VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	enabled := true
	schedule, err := runner.CreateScenarioSchedule(scenario.ID, CreateScenarioScheduleRequest{
		Name: "manual schedule", CronExpr: "0 * * * *", Timezone: "UTC", Enabled: &enabled, ApprovalPolicy: "manual",
	})
	if err != nil || schedule == nil || schedule.PendingApprovalID == "" {
		t.Fatalf("CreateScenarioSchedule = (%#v, %v), want a pending approval", schedule, err)
	}
	runner.mu.Lock()
	runner.scenarioStore = storeOverlay(&nonAtomicScheduleApprovalStore{Store: base})
	runner.mu.Unlock()
	_, _, found, err := runner.ResolveScenarioScheduleApproval(scenario.ID, schedule.ID, schedule.PendingApprovalID, true, "reviewer", "approved")
	if err == nil || !strings.Contains(err.Error(), "does not support atomic resolution") || found {
		t.Fatalf("ResolveScenarioScheduleApproval = (found=%t, err=%v), want the fail-closed capability error", found, err)
	}
	approval, err := base.GetScenarioScheduleApproval(schedule.PendingApprovalID)
	if err != nil || approval == nil || approval.Status != "pending" {
		t.Fatalf("approval after refused resolution = (%#v, %v)", approval, err)
	}
	durable, err := base.GetScenarioSchedule(schedule.ID)
	if err != nil || durable == nil || durable.PendingApprovalID != schedule.PendingApprovalID || durable.Revision != schedule.Revision {
		t.Fatalf("schedule after refused resolution = (%#v, %v)", durable, err)
	}
}

// TestScenarioScheduleApprovalWriteFailsClosedWithoutAtomicStore: a schedule
// that needs an approval is written together with it or not at all. A store
// that cannot do both in one transaction is refused before any write, so no
// schedule ever names an approval that does not exist (there is no
// non-atomic fallback to compensate).
func TestScenarioScheduleApprovalWriteFailsClosedWithoutAtomicStore(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = base.Close() })
	runner := NewTestRunner(10, NewHub(), storeOverlay(&nonAtomicScheduleApprovalStore{Store: base}))
	storePreflightScript(runner, "schedule-atomic-script", storage.DefaultProjectID)
	scenario, err := runner.StoreScenario(CreateScenarioRequest{
		Name: "schedule atomic", Duration: "1m",
		Groups: []CreateGroupEntry{{ScriptID: "schedule-atomic-script", VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	enabled := true
	if _, err := runner.CreateScenarioSchedule(scenario.ID, CreateScenarioScheduleRequest{
		Name: "manual schedule", CronExpr: "0 * * * *", Timezone: "UTC",
		Enabled: &enabled, ApprovalPolicy: "manual",
	}); err == nil || !strings.Contains(err.Error(), "atomic") {
		t.Fatalf("CreateScenarioSchedule = %v, want the fail-closed capability error", err)
	}
	if schedules, ok := runner.ListScenarioSchedules(scenario.ID); !ok || len(schedules) != 0 {
		t.Fatalf("in-memory schedules = %#v, %t; want none", schedules, ok)
	}
	if durable, err := base.ListScenarioSchedules(scenario.ID); err != nil || len(durable) != 0 {
		t.Fatalf("durable schedules = %#v, %v; want none", durable, err)
	}
	// A schedule that needs no approval is still written.
	if _, err := runner.CreateScenarioSchedule(scenario.ID, CreateScenarioScheduleRequest{
		Name: "auto schedule", CronExpr: "0 * * * *", Timezone: "UTC",
		Enabled: &enabled, ApprovalPolicy: "auto",
	}); err != nil {
		t.Fatalf("CreateScenarioSchedule without an approval: %v", err)
	}
}
