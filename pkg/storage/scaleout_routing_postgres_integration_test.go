//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPostgresClaimLiveTableSlotZeroTerminalAdoptionAndRevivedWorkerReclaim(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "claim_live_table_slot0")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	leaseName1, err := ExecutionLeaseNameForSlot(1)
	if err != nil {
		t.Fatalf("ExecutionLeaseNameForSlot(1): %v", err)
	}

	acquired0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "pg-primary", now, time.Minute)
	if err != nil || !acquired0 || term0 == nil {
		t.Fatalf("acquire slot 0: acquired=%v err=%v", acquired0, err)
	}
	acquired1, term1, err := s.TryAcquireSchedulerLeaseTerm(leaseName1, "pg-worker-1", now, time.Minute)
	if err != nil || !acquired1 || term1 == nil {
		t.Fatalf("acquire slot 1: acquired=%v err=%v", acquired1, err)
	}

	testID := "pg-live-adopt-run-1"
	if err := s.SaveTest(&TestRecord{
		ID:        testID,
		ProjectID: DefaultProjectID,
		Name:      "Worker Terminal Live Table",
		Status:    "RUNNING",
		StartTime: now,
		Groups:    []any{},
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if ok, err := s.SetTestExecutionSlot(ctx, testID, 1); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot: ok=%v err=%v", ok, err)
	}

	liveTerm0 := LiveTableExecutionTerm{LeaseName: ExecutionLeaseName, OwnerID: term0.OwnerID, Generation: term0.Generation}
	liveTerm1 := LiveTableExecutionTerm{LeaseName: leaseName1, OwnerID: term1.OwnerID, Generation: term1.Generation}

	tbl := LiveTableRecord{
		ID:             "pg-live-adopt-tbl-1",
		TestID:         testID,
		ProjectID:      DefaultProjectID,
		RunIncarnation: "inc-" + testID,
		Alias:          "accounts",
		Profile:        "native",
		Durability:     "durable",
		SeedDigest:     strings.Repeat("a", 64),
		SeedMetadata:   `{"v":1}`,
	}
	if _, err := s.InitializeLiveTable(ctx, tbl, []byte("cp"), liveTerm1); err != nil {
		t.Fatalf("InitializeLiveTable: %v", err)
	}
	if err := s.CloseLiveTable(ctx, tbl.ID, 0, liveTerm1); err != nil {
		t.Fatalf("CloseLiveTable: %v", err)
	}

	// Mark the run terminal on slot 1, but keep worker 1's lease live -> slot 0 MUST be refused.
	endTime := now.Add(time.Second)
	if res, err := s.UpdateTestStatusIfActiveAndLeaseHeld(testID, "COMPLETE", &endTime, "", leaseName1, term1.OwnerID); err != nil || res != TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeld: res=%v err=%v", res, err)
	}
	if info, err := s.LookupTestRoutingInfoContext(ctx, testID); err != nil || !info.Exists || info.ExecutionSlot != 1 || info.Status != "COMPLETE" {
		t.Fatalf("LookupTestRoutingInfoContext = %+v, err=%v", info, err)
	}
	if err := s.ClaimLiveTable(ctx, tbl.ID, liveTerm0); !errors.Is(err, ErrLiveTableFenced) {
		t.Fatalf("slot 0 ClaimLiveTable while slot 1 lease is live = %v, want ErrLiveTableFenced", err)
	}

	// Release slot 1's lease (worker down/retired) -> slot 0 CAN adopt closed terminal slot-1 live table.
	if err := s.ReleaseSchedulerLeaseContext(ctx, leaseName1, term1.OwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLeaseContext(slot 1): err=%v", err)
	}
	if err := s.ClaimLiveTable(ctx, tbl.ID, liveTerm0); err != nil {
		t.Fatalf("slot 0 ClaimLiveTable(dead-worker terminal closed table) = %v, want nil", err)
	}

	// Worker slot 1 revives -> worker can reclaim ownership before FinalizeLiveTable.
	acquired1Next, term1Next, err := s.TryAcquireSchedulerLeaseTerm(leaseName1, "pg-worker-1b", now.Add(time.Second), time.Minute)
	if err != nil || !acquired1Next || term1Next == nil {
		t.Fatalf("re-acquire slot 1: acquired=%v err=%v", acquired1Next, err)
	}
	liveTerm1Next := LiveTableExecutionTerm{LeaseName: leaseName1, OwnerID: term1Next.OwnerID, Generation: term1Next.Generation}
	if err := s.ClaimLiveTable(ctx, tbl.ID, liveTerm1Next); err != nil {
		t.Fatalf("revived slot 1 ClaimLiveTable reclaim = %v, want nil", err)
	}
}
