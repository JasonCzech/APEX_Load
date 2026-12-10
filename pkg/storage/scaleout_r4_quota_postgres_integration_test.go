//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestR4PostgresScenario23ConcurrentReserveQuotaWithSlot0TrafficProfile(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "r4_quota_scenario23")
	s := pg.SQLiteStore
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	const projID = "proj-r4-quota"
	if err := s.SaveProject(&Project{
		ID:   projID,
		Name: "R4 Quota",
		Settings: ProjectSettings{
			MaxVUsers:          25,
			MaxConcurrentTests: 5,
		},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	heldP, termP, err := s.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, "r4-primary/n0/1", now, 2*time.Minute)
	if err != nil || !heldP {
		t.Fatalf("acquire slot 0: held=%v err=%v", heldP, err)
	}
	defer func() { _ = s.ReleaseSchedulerLease(ExecutionLeaseName, termP.OwnerID) }()

	wLease, err := ExecutionLeaseNameForSlot(1)
	if err != nil {
		t.Fatalf("ExecutionLeaseNameForSlot(1): %v", err)
	}
	heldW, termW, err := s.TryAcquireSchedulerLeaseTermContext(ctx, wLease, "r4-worker-1/n1/1", now, 2*time.Minute)
	if err != nil || !heldW {
		t.Fatalf("acquire slot 1: held=%v err=%v", heldW, err)
	}
	defer func() { _ = s.ReleaseSchedulerLease(wLease, termW.OwnerID) }()

	// SO-14: Slot-0 run with TrafficProfile (runtime_target=vusers, mapping peak=15) and NO
	// PrecomputedQuotaCeiling must compute and record reserved_vusers=15 in both tests and ledger.
	slot0Rec := &TestRecord{
		ID:                  "t-r4-slot0",
		RefKey:              "ref-r4-slot0",
		ProjectID:           projID,
		Name:                "Slot 0 TrafficProfile",
		Status:              "PENDING",
		StartTime:           now,
		TotalVUsers:         1,
		Duration:            60,
		Groups:              []any{map[string]any{"name": "g1", "vusers": 1}},
		TrafficProfile:      map[string]any{"runtime_target": "vusers", "mappings": []map[string]any{{"group_name": "g1", "peak_target": 15.0}}},
		EnforceQuotaOnStart: true,
		ExecutionGeneration: termP.Generation,
	}
	if err := s.SaveTest(slot0Rec); err != nil {
		t.Fatalf("SaveTest(slot0): %v", err)
	}
	slot0Rec.Status = "INITIALIZING"
	if saved, sErr := s.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(slot0Rec, ExecutionLeaseName, termP.OwnerID, DefaultDeploymentLeaseName, "", ""); sErr != nil || !saved {
		t.Fatalf("SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease: saved=%v err=%v", saved, sErr)
	}
	q0, err := s.GetTestQuotaReservation(ctx, slot0Rec.ID)
	if err != nil || q0.ReservedVUsers != 15 {
		t.Fatalf("SO-14 slot-0 TrafficProfile reservation = (%+v, %v), want ReservedVUsers=15", q0, err)
	}

	// Failed/unexpected floor shrink on non-terminal slot-0 row must NEVER drop below durable admission ceiling (15).
	heldRel, relRes, err := s.ReleaseTestQuotaReservationFloorIfLeaseHeld(ctx, termP.OwnerID, termP.Generation, slot0Rec.ID, 0, 0, nil, false)
	if err != nil || !heldRel || relRes.ReservedVUsers != 15 {
		t.Fatalf("SO-14 floor clamp: held=%v res=%+v err=%v, want ReservedVUsers=15", heldRel, relRes, err)
	}

	// Low 3: Slot-0 bound_idle test must be refused by IssueTestStartGrantIfLeaseHeld when targetSlot >= 1.
	slot0BoundRec := &TestRecord{
		ID:        "t-r4-bound0",
		RefKey:    "ref-r4-bound0",
		ProjectID: projID,
		Name:      "Slot 0 Bound Idle",
		Status:    "PENDING",
		StartTime: now,
		Groups:    []any{map[string]any{"name": "g1", "vusers": 2}},
	}
	if err := s.SaveTest(slot0BoundRec); err != nil {
		t.Fatalf("SaveTest(bound0): %v", err)
	}
	if okSet, sErr := s.SetTestExecutionSlot(ctx, slot0BoundRec.ID, 0); sErr != nil {
		t.Fatalf("SetTestExecutionSlot(0): %v", sErr)
	} else {
		_ = okSet
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE tests SET placement_state = 'bound_idle', execution_slot = 0 WHERE id = ?`, slot0BoundRec.ID); err != nil {
		t.Fatalf("mark slot-0 bound_idle: %v", err)
	}
	if _, _, gErr := s.IssueTestStartGrantIfLeaseHeld(ctx, termP.OwnerID, termP.Generation, TestStartGrantInput{
		TestID:          slot0BoundRec.ID,
		ProjectID:       projID,
		TargetSlot:      1,
		GrantOwnerID:    termW.OwnerID,
		GrantGeneration: termW.Generation,
		GrantID:         "grant-bound0",
		ReservedVUsers:  2,
	}); !errors.Is(gErr, ErrTestGrantConflict) {
		t.Fatalf("Low 3: expected ErrTestGrantConflict granting slot-0 bound_idle to slot 1, got %v", gErr)
	}

	// Worker test granted 5 VUsers (project total now 15 + 5 = 20 / 25).
	wRec := &TestRecord{
		ID:        "t-r4-worker",
		RefKey:    "ref-r4-worker",
		ProjectID: projID,
		Name:      "Worker Scaled",
		Status:    "PENDING",
		StartTime: now,
		Duration:  60,
		Groups:    []any{map[string]any{"name": "g1", "vusers": 5}},
	}
	if err := s.SaveTest(wRec); err != nil {
		t.Fatalf("SaveTest(worker): %v", err)
	}
	heldG, qW, err := s.IssueTestStartGrantIfLeaseHeld(ctx, termP.OwnerID, termP.Generation, TestStartGrantInput{
		TestID:          wRec.ID,
		ProjectID:       projID,
		TargetSlot:      1,
		GrantOwnerID:    termW.OwnerID,
		GrantGeneration: termW.Generation,
		GrantID:         "grant-w1",
		ReservedVUsers:  5,
	})
	if err != nil || !heldG || qW.ReservedVUsers != 5 {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld(worker): held=%v q=%+v err=%v", heldG, qW, err)
	}
	wRec.Status = "INITIALIZING"
	if accepted, aErr := s.SaveTestStartWithGrantAcceptance(wRec, wLease, termW.OwnerID, TestStartGrantAcceptance{
		GrantID:            "grant-w1",
		ExpectedGeneration: termW.Generation,
	}, DefaultDeploymentLeaseName, "", ""); aErr != nil || !accepted {
		t.Fatalf("SaveTestStartWithGrantAcceptance: accepted=%v err=%v", accepted, aErr)
	}

	// Concurrent reserve-run-quota burst while slot-0 TrafficProfile run holds 15 VUsers:
	// capacity remaining is 10 more for worker (up to 10 total -> 15+10=25). Requests for 12 (>10)
	// and competing 8/9 bursts must never push total active project reserved_vusers above 25.
	var (
		wg          sync.WaitGroup
		succeeded8  atomic.Int32
		overQuota12 atomic.Int32
	)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		target := 8
		if i%2 == 0 {
			target = 12
		}
		go func(v int) {
			defer wg.Done()
			h, r, rErr := s.ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(ctx, termP.OwnerID, termP.Generation, wRec.ID, 1, termW.Generation, v, nil)
			if v == 12 {
				if !errors.Is(rErr, ErrTestQuotaExceeded) {
					t.Errorf("Scenario 23 burst %d while slot-0 holds 15/25: got held=%v res=%+v err=%v, want ErrTestQuotaExceeded", v, h, r, rErr)
					return
				}
				overQuota12.Add(1)
				return
			}
			if rErr == nil && h && r != nil && r.ReservedVUsers == 8 {
				succeeded8.Add(1)
			} else if rErr != nil && !errors.Is(rErr, ErrTestQuotaExceeded) {
				t.Errorf("unexpected error on resize(%d): %v", v, rErr)
			}
		}(target)
	}
	wg.Wait()
	if overQuota12.Load() != 3 || succeeded8.Load() == 0 {
		t.Fatalf("Scenario 23 unexpected results: overQuota12=%d succeeded8=%d", overQuota12.Load(), succeeded8.Load())
	}
	active, err := s.ListActiveTestQuotaReservations(ctx, projID)
	if err != nil {
		t.Fatalf("ListActiveTestQuotaReservations: %v", err)
	}
	totalReserved := 0
	for _, r := range active {
		totalReserved += r.ReservedVUsers
	}
	if totalReserved > 25 {
		t.Fatalf("Scenario 23 project quota exceeded under concurrent resize: totalReserved=%d > 25", totalReserved)
	}

	// Low 2: Grant acceptance rejects terminal durable status even if grant columns remain.
	termRec := &TestRecord{
		ID:        "t-r4-term-accept",
		RefKey:    "ref-r4-term-accept",
		ProjectID: projID,
		Name:      "Terminal Accept",
		Status:    "PENDING",
		StartTime: now,
		Groups:    []any{map[string]any{"name": "g1", "vusers": 1}},
	}
	if err := s.SaveTest(termRec); err != nil {
		t.Fatalf("SaveTest(termRec): %v", err)
	}
	if _, _, gErr := s.IssueTestStartGrantIfLeaseHeld(ctx, termP.OwnerID, termP.Generation, TestStartGrantInput{
		TestID:          termRec.ID,
		ProjectID:       projID,
		TargetSlot:      1,
		GrantOwnerID:    termW.OwnerID,
		GrantGeneration: termW.Generation,
		GrantID:         "grant-term-1",
		ReservedVUsers:  1,
	}); gErr != nil {
		t.Fatalf("Issue grant-term-1: %v", gErr)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE tests SET status = 'CANCELLED' WHERE id = ? AND set_config('apexload.slot_aware', '1', true) = '1'`, termRec.ID); err != nil {
		t.Fatalf("mark cancelled: %v", err)
	}
	termRec.Status = "INITIALIZING"
	if accepted, aErr := s.SaveTestStartWithGrantAcceptance(termRec, wLease, termW.OwnerID, TestStartGrantAcceptance{
		GrantID:            "grant-term-1",
		ExpectedGeneration: termW.Generation,
	}, DefaultDeploymentLeaseName, "", ""); accepted {
		t.Fatalf("Low 2: expected grant acceptance to reject CANCELLED durable status, got accepted=%v err=%v", accepted, aErr)
	}
	gotTerm, gTermErr := s.GetTest(termRec.ID)
	if gTermErr != nil || gotTerm == nil || gotTerm.Status != "CANCELLED" {
		t.Fatalf("Low 2: expected durable status to stay CANCELLED, got (%+v, %v)", gotTerm, gTermErr)
	}
}
