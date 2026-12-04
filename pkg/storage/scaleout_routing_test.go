package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestLookupTestRoutingInfoContext(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "routing.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	now := time.Now().UTC()

	// Create two runs where runB.RefKey collides with runA.ID to verify id beats ref_key.
	runA := &TestRecord{
		ID:        "run-alpha",
		RefKey:    "ALPHA-1",
		ProjectID: DefaultProjectID,
		Name:      "Alpha",
		Status:    "COMPLETE",
		StartTime: now,
		Groups:    []any{},
	}
	runB := &TestRecord{
		ID:        "run-beta",
		RefKey:    "run-alpha",
		ProjectID: DefaultProjectID,
		Name:      "Beta",
		Status:    "RUNNING",
		StartTime: now.Add(time.Second),
		Groups:    []any{},
	}
	if err := store.SaveTest(runA); err != nil {
		t.Fatalf("SaveTest(runA): %v", err)
	}
	if err := store.SaveTest(runB); err != nil {
		t.Fatalf("SaveTest(runB): %v", err)
	}

	if got, err := store.LookupTestRoutingInfoContext(ctx, ""); err != nil || got.Exists {
		t.Fatalf("blank lookup = %+v, %v; want Exists=false", got, err)
	}
	if got, err := store.LookupTestRoutingInfoContext(ctx, "missing-id"); err != nil || got.Exists {
		t.Fatalf("missing lookup = %+v, %v; want Exists=false", got, err)
	}

	gotA, err := store.LookupTestRoutingInfoContext(ctx, "run-alpha")
	if err != nil {
		t.Fatalf("LookupTestRoutingInfoContext(run-alpha): %v", err)
	}
	if !gotA.Exists || gotA.ID != "run-alpha" || gotA.ExecutionSlot != 0 || gotA.Status != "COMPLETE" {
		t.Fatalf("id match = %+v, want run-alpha COMPLETE slot 0", gotA)
	}

	gotAByRef, err := store.LookupTestRoutingInfoContext(ctx, "ALPHA-1")
	if err != nil {
		t.Fatalf("LookupTestRoutingInfoContext(ALPHA-1): %v", err)
	}
	if !gotAByRef.Exists || gotAByRef.ID != "run-alpha" || gotAByRef.Status != "COMPLETE" {
		t.Fatalf("ref_key match = %+v, want run-alpha", gotAByRef)
	}

	gotB, err := store.LookupTestRoutingInfoContext(ctx, "run-beta")
	if err != nil {
		t.Fatalf("LookupTestRoutingInfoContext(run-beta): %v", err)
	}
	if !gotB.Exists || gotB.ID != "run-beta" || gotB.Status != "RUNNING" {
		t.Fatalf("runB match = %+v, want run-beta RUNNING", gotB)
	}
}
