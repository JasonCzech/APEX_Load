package storage

import (
	"path/filepath"
	"testing"
	"time"
)

func newFleetMembershipStore(t *testing.T, path string) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func saveTestPool(t *testing.T, store *SQLiteStore, id string) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.SaveFleetPool(&FleetPool{
		ID: id, Name: id, CloudProvider: "kubernetes", Status: "active", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveFleetPool(%s): %v", id, err)
	}
}

// TestGeneratorCannotJoinTwoPools is the invariant: a pool carries at most one
// domain, so a generator in two pools could be claimed by two domains.
func TestGeneratorCannotJoinTwoPools(t *testing.T) {
	store := newFleetMembershipStore(t, filepath.Join(t.TempDir(), "apexload.db"))
	saveTestPool(t, store, "pool-a")
	saveTestPool(t, store, "pool-b")

	now := time.Now().UTC()
	if err := store.SaveFleetPoolMembers("pool-a", []*FleetPoolMember{
		{ID: "m1", PoolID: "pool-a", GeneratorID: "gen-1", Target: "10.0.0.1:9000", JoinedAt: now},
	}); err != nil {
		t.Fatalf("SaveFleetPoolMembers(pool-a): %v", err)
	}
	err := store.SaveFleetPoolMembers("pool-b", []*FleetPoolMember{
		{ID: "m2", PoolID: "pool-b", GeneratorID: "gen-1", Target: "10.0.0.1:9000", JoinedAt: now},
	})
	if err == nil {
		t.Fatal("SaveFleetPoolMembers(pool-b) succeeded, want a unique-constraint rejection")
	}

	owner, err := store.FleetPoolIDForGenerator("gen-1")
	if err != nil {
		t.Fatalf("FleetPoolIDForGenerator: %v", err)
	}
	if owner != "pool-a" {
		t.Fatalf("owner = %q, want pool-a", owner)
	}
}

// TestPatchGeneratorMetadataMirrorsMembership proves the legacy metadata pointer
// and the authoritative members table stay in step, including on clear.
func TestPatchGeneratorMetadataMirrorsMembership(t *testing.T) {
	store := newFleetMembershipStore(t, filepath.Join(t.TempDir(), "apexload.db"))
	saveTestPool(t, store, "pool-a")
	saveTestPool(t, store, "pool-b")

	poolA := "pool-a"
	target := "10.0.0.9:9000"
	if _, err := store.PatchGeneratorMetadata("gen-1", GeneratorMetadataPatch{
		Target: &target, FleetPoolIDSet: true, FleetPoolID: &poolA,
	}); err != nil {
		t.Fatalf("PatchGeneratorMetadata(bind): %v", err)
	}
	owner, err := store.FleetPoolIDForGenerator("gen-1")
	if err != nil {
		t.Fatalf("FleetPoolIDForGenerator: %v", err)
	}
	if owner != "pool-a" {
		t.Fatalf("owner after bind = %q, want pool-a", owner)
	}
	members, err := store.ListFleetPoolMembers("pool-a")
	if err != nil {
		t.Fatalf("ListFleetPoolMembers: %v", err)
	}
	if len(members) != 1 || members[0].Target != target {
		t.Fatalf("members = %+v, want one row targeting %s", members, target)
	}

	// Re-patching the target updates the row in place rather than re-joining it,
	// so member ordering stays stable.
	joinedAt := members[0].JoinedAt
	movedTarget := "10.0.0.9:9100"
	if _, err := store.PatchGeneratorMetadata("gen-1", GeneratorMetadataPatch{
		Target: &movedTarget, FleetPoolIDSet: true, FleetPoolID: &poolA,
	}); err != nil {
		t.Fatalf("PatchGeneratorMetadata(retarget): %v", err)
	}
	members, err = store.ListFleetPoolMembers("pool-a")
	if err != nil {
		t.Fatalf("ListFleetPoolMembers: %v", err)
	}
	if len(members) != 1 || members[0].Target != movedTarget {
		t.Fatalf("members = %+v, want one row targeting %s", members, movedTarget)
	}
	if !members[0].JoinedAt.Equal(joinedAt) {
		t.Fatalf("joined_at = %v, want it preserved at %v", members[0].JoinedAt, joinedAt)
	}

	// A generator already owned by pool-a cannot be bound to pool-b.
	poolB := "pool-b"
	if _, err := store.PatchGeneratorMetadata("gen-1", GeneratorMetadataPatch{
		FleetPoolIDSet: true, FleetPoolID: &poolB,
	}); err != ErrGeneratorAlreadyInPool {
		t.Fatalf("PatchGeneratorMetadata(steal) = %v, want ErrGeneratorAlreadyInPool", err)
	}

	// Clearing the pointer releases the generator.
	if _, err := store.PatchGeneratorMetadata("gen-1", GeneratorMetadataPatch{FleetPoolIDSet: true}); err != nil {
		t.Fatalf("PatchGeneratorMetadata(clear): %v", err)
	}
	if owner, err = store.FleetPoolIDForGenerator("gen-1"); err != nil || owner != "" {
		t.Fatalf("owner after clear = %q (err %v), want empty", owner, err)
	}
	// Released, it can now join pool-b.
	if _, err := store.PatchGeneratorMetadata("gen-1", GeneratorMetadataPatch{
		FleetPoolIDSet: true, FleetPoolID: &poolB,
	}); err != nil {
		t.Fatalf("PatchGeneratorMetadata(rebind): %v", err)
	}
	if owner, err = store.FleetPoolIDForGenerator("gen-1"); err != nil || owner != "pool-b" {
		t.Fatalf("owner after rebind = %q (err %v), want pool-b", owner, err)
	}
}

// TestReplacingMembersReleasesTheMetadataPointer guards a drift the union
// readers used to hide: dropping a generator from a pool's member list must
// also release the legacy pointer, or the generator is simultaneously counted
// in that pool's targets and claimable by another pool.
func TestReplacingMembersReleasesTheMetadataPointer(t *testing.T) {
	store := newFleetMembershipStore(t, filepath.Join(t.TempDir(), "apexload.db"))
	saveTestPool(t, store, "pool-a")

	poolA := "pool-a"
	target := "10.0.0.1:9000"
	if _, err := store.PatchGeneratorMetadata("gen-1", GeneratorMetadataPatch{
		Target: &target, FleetPoolIDSet: true, FleetPoolID: &poolA,
	}); err != nil {
		t.Fatalf("PatchGeneratorMetadata: %v", err)
	}
	if err := store.SaveFleetPoolMembers("pool-a", nil); err != nil {
		t.Fatalf("SaveFleetPoolMembers(empty): %v", err)
	}

	owner, err := store.FleetPoolIDForGenerator("gen-1")
	if err != nil {
		t.Fatalf("FleetPoolIDForGenerator: %v", err)
	}
	metadata, err := store.GetGeneratorMetadata("gen-1")
	if err != nil {
		t.Fatalf("GetGeneratorMetadata: %v", err)
	}
	if owner != "" {
		t.Fatalf("owner = %q, want empty after the member row was removed", owner)
	}
	if metadata.FleetPoolID != nil {
		t.Fatalf("metadata pointer = %q, want nil so the two sources agree", *metadata.FleetPoolID)
	}
}
