package storage

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func newAuthoringReceiptTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func authoringReceiptInput(owner string) AuthoringMutationReceiptClaimInput {
	return AuthoringMutationReceiptClaimInput{
		ProjectID: DefaultProjectID, Actor: "user:alice", Purpose: AuthoringPurposeScriptCreate,
		KeyHash: "hmac-sha256:key", RequestDigest: "hmac-sha256:request", ResourceType: "script",
		ResourceID: "derived-script-id", OwnerToken: owner, Retention: 24 * time.Hour,
	}
}

func TestAuthoringReceiptClaimCompleteAndReplay(t *testing.T) {
	store := newAuthoringReceiptTestStore(t)
	now := time.Now().UTC()
	claim, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-1"), now, time.Minute)
	if err != nil || !claim.Created || claim.Replay || claim.Receipt.ResourceID != "derived-script-id" {
		t.Fatalf("first claim: %#v %v", claim, err)
	}
	if _, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-2"), now, time.Minute); !errors.Is(err, ErrAuthoringReceiptBusy) {
		t.Fatalf("concurrent claim while leased: %v", err)
	}
	if done, err := store.CompleteAuthoringMutationReceipt(claim.Receipt.ID, "owner-2", "rev-1", now); err != nil || done {
		t.Fatalf("non-owner completed the receipt: %v %v", done, err)
	}
	if done, err := store.CompleteAuthoringMutationReceipt(claim.Receipt.ID, "owner-1", "rev-1", now); err != nil || !done {
		t.Fatalf("owner completion: %v %v", done, err)
	}
	replay, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-3"), now.Add(time.Hour), time.Minute)
	if err != nil || !replay.Replay || replay.Receipt.ResourceRevision != "rev-1" || replay.Receipt.ResourceID != "derived-script-id" {
		t.Fatalf("replay: %#v %v", replay, err)
	}
}

func TestAuthoringReceiptRefusesChangedRequestExpiryAndDeletedResource(t *testing.T) {
	store := newAuthoringReceiptTestStore(t)
	now := time.Now().UTC()
	claim, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-1"), now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompleteAuthoringMutationReceipt(claim.Receipt.ID, "owner-1", "rev-1", now); err != nil {
		t.Fatal(err)
	}
	changed := authoringReceiptInput("owner-2")
	changed.RequestDigest = "hmac-sha256:other"
	if _, err := store.ClaimAuthoringMutationReceipt(changed, now, time.Minute); !errors.Is(err, ErrAuthoringReceiptConflict) {
		t.Fatalf("changed request: %v", err)
	}
	if _, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-2"), now.Add(25*time.Hour), time.Minute); !errors.Is(err, ErrAuthoringReceiptExpired) {
		t.Fatalf("expired key: %v", err)
	}
	if err := store.TombstoneAuthoringMutationReceipts("script", "derived-script-id", "deleted", now); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{now, now.Add(25 * time.Hour)} {
		if _, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-2"), at, time.Minute); !errors.Is(err, ErrAuthoringReceiptTombstoned) {
			t.Fatalf("deleted resource at %s: %v", at, err)
		}
	}
}

func TestAuthoringReceiptStalePendingIsTakenOverAndAbandonReleasesKey(t *testing.T) {
	store := newAuthoringReceiptTestStore(t)
	now := time.Now().UTC()
	first, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-1"), now, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	takeover, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-2"), now.Add(2*time.Second), time.Minute)
	if err != nil || takeover.Created || takeover.Replay || takeover.Receipt.ID != first.Receipt.ID || takeover.Receipt.OwnerToken != "owner-2" {
		t.Fatalf("stale takeover: %#v %v", takeover, err)
	}
	if done, _ := store.CompleteAuthoringMutationReceipt(first.Receipt.ID, "owner-1", "rev", now); done {
		t.Fatal("the displaced owner completed the receipt")
	}
	if gone, err := store.AbandonAuthoringMutationReceipt(first.Receipt.ID, "owner-2"); err != nil || !gone {
		t.Fatalf("abandon: %v %v", gone, err)
	}
	fresh, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-3"), now.Add(3*time.Second), time.Minute)
	if err != nil || !fresh.Created {
		t.Fatalf("key after abandon: %#v %v", fresh, err)
	}
}

func TestAuthoringReceiptConcurrentClaimsHaveOneOwner(t *testing.T) {
	store := newAuthoringReceiptTestStore(t)
	now := time.Now().UTC()
	var wg sync.WaitGroup
	results := make([]error, 8)
	created := make([]bool, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			claim, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-"+string(rune('a'+i))), now, time.Minute)
			results[i] = err
			created[i] = err == nil && claim.Created
		}(i)
	}
	wg.Wait()
	owners := 0
	for i, err := range results {
		if created[i] {
			owners++
		} else if !errors.Is(err, ErrAuthoringReceiptBusy) {
			t.Fatalf("claim %d: %v", i, err)
		}
	}
	if owners != 1 {
		t.Fatalf("owners = %d, want 1", owners)
	}
}

func TestAuthoringReceiptsAreScopedByActorAndPurpose(t *testing.T) {
	store := newAuthoringReceiptTestStore(t)
	now := time.Now().UTC()
	base := authoringReceiptInput("owner-1")
	if _, err := store.ClaimAuthoringMutationReceipt(base, now, time.Minute); err != nil {
		t.Fatal(err)
	}
	otherActor := base
	otherActor.Actor, otherActor.OwnerToken = "user:bob", "owner-2"
	otherPurpose := base
	otherPurpose.Purpose, otherPurpose.ResourceType, otherPurpose.OwnerToken = AuthoringPurposeScenarioCreate, "scenario", "owner-3"
	for _, in := range []AuthoringMutationReceiptClaimInput{otherActor, otherPurpose} {
		if claim, err := store.ClaimAuthoringMutationReceipt(in, now, time.Minute); err != nil || !claim.Created {
			t.Fatalf("independent scope %s/%s: %#v %v", in.Actor, in.Purpose, claim, err)
		}
	}
}

// exerciseAuthoringReceiptTombstoneRestore withdraws only the tombstones a
// refused delete wrote, never an earlier one.
func exerciseAuthoringReceiptTombstoneRestore(t *testing.T, store *SQLiteStore) {
	// A tombstone is restored only while its resource still exists.
	if err := store.SaveScript(&dsl.Script{ID: "derived-script-id", Name: "Derived", Version: "1.0.0", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "https://example.test"}, Actions: []dsl.Action{{Name: "request", Type: "request", Method: "GET", Target: "/"}}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-1"), now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompleteAuthoringMutationReceipt(claim.Receipt.ID, "owner-1", "rev-1", now); err != nil {
		t.Fatal(err)
	}
	refused := now.Add(time.Second)
	if err := store.TombstoneAuthoringMutationReceipts("script", "derived-script-id", "deleted", refused); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreAuthoringMutationReceiptTombstones("script", "derived-script-id", "deleted", refused.Add(time.Microsecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-2"), now, time.Minute); !errors.Is(err, ErrAuthoringReceiptTombstoned) {
		t.Fatalf("a different delete's restore withdrew the tombstone: %v", err)
	}
	if err := store.RestoreAuthoringMutationReceiptTombstones("script", "derived-script-id", "deleted", refused); err != nil {
		t.Fatal(err)
	}
	replay, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-2"), now, time.Minute)
	if err != nil || !replay.Replay || replay.Receipt.ResourceRevision != "rev-1" {
		t.Fatalf("restored receipt does not replay: %#v %v", replay, err)
	}
	deleted := now.Add(2 * time.Second)
	if err := store.TombstoneAuthoringMutationReceipts("script", "derived-script-id", "deleted", deleted); err != nil {
		t.Fatal(err)
	}
	// A later refused delete of a recreated resource cannot revive it.
	if err := store.TombstoneAuthoringMutationReceipts("script", "derived-script-id", "deleted", deleted.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreAuthoringMutationReceiptTombstones("script", "derived-script-id", "deleted", deleted.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-3"), now, time.Minute); !errors.Is(err, ErrAuthoringReceiptTombstoned) {
		t.Fatalf("committed delete's tombstone was withdrawn: %v", err)
	}
	// Once the resource is gone, even the matching restore keeps the
	// tombstone: that refused delete lost to one that committed.
	if err := store.DeleteScript("derived-script-id"); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreAuthoringMutationReceiptTombstones("script", "derived-script-id", "deleted", deleted); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-4"), now, time.Minute); !errors.Is(err, ErrAuthoringReceiptTombstoned) {
		t.Fatalf("a deleted resource's tombstone was restored: %v", err)
	}
}

func TestAuthoringReceiptTombstoneRestore(t *testing.T) {
	exerciseAuthoringReceiptTombstoneRestore(t, newAuthoringReceiptTestStore(t))
}

// exerciseAuthoringReceiptTombstoneRenewal replays a refused delete racing
// one that commits: whether the refused delete's restore runs before the
// winner commits or after the winner renewed its tombstone, the deleted
// resource's create key stays tombstoned.
func exerciseAuthoringReceiptTombstoneRenewal(t *testing.T, store *SQLiteStore) {
	if err := store.SaveScript(&dsl.Script{ID: "derived-script-id", Name: "Derived", Version: "1.0.0", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "https://example.test"}, Actions: []dsl.Action{{Name: "request", Type: "request", Method: "GET", Target: "/"}}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-1"), now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompleteAuthoringMutationReceipt(claim.Receipt.ID, "owner-1", "rev-1", now); err != nil {
		t.Fatal(err)
	}
	loser := now.Add(time.Second)
	if err := store.TombstoneAuthoringMutationReceipts("script", "derived-script-id", "deleted", loser); err != nil {
		t.Fatal(err)
	}
	// The winner's own tombstone finds the row already tombstoned; the loser
	// is refused and restores while the resource still exists.
	if err := store.TombstoneAuthoringMutationReceipts("script", "derived-script-id", "deleted", loser.Add(time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreAuthoringMutationReceiptTombstones("script", "derived-script-id", "deleted", loser); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteScript("derived-script-id"); err != nil {
		t.Fatal(err)
	}
	if err := store.RenewAuthoringMutationReceiptTombstones("script", "derived-script-id", "deleted", loser.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-2"), now, time.Minute); !errors.Is(err, ErrAuthoringReceiptTombstoned) {
		t.Fatalf("the winner's renewal did not tombstone the deleted resource: %v", err)
	}
	// A restore keyed on the loser's time no longer matches the renewed row.
	if err := store.RestoreAuthoringMutationReceiptTombstones("script", "derived-script-id", "deleted", loser); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimAuthoringMutationReceipt(authoringReceiptInput("owner-3"), now, time.Minute); !errors.Is(err, ErrAuthoringReceiptTombstoned) {
		t.Fatalf("a stale restore withdrew the renewed tombstone: %v", err)
	}
}

func TestAuthoringReceiptTombstoneRenewal(t *testing.T) {
	exerciseAuthoringReceiptTombstoneRenewal(t, newAuthoringReceiptTestStore(t))
}

// exerciseScriptDeleteRefusedWhileInUse: a script a scenario still uses is a
// definite refusal (ErrScriptInUse), never an unknown commit outcome.
func exerciseScriptDeleteRefusedWhileInUse(t *testing.T, store *SQLiteStore) {
	if err := store.SaveScript(&dsl.Script{ID: "used-script", Name: "Used", Version: "1.0.0", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "https://example.test"}, Actions: []dsl.Action{{Name: "request", Type: "request", Method: "GET", Target: "/"}}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.SaveScenario(&Scenario{ID: "uses-it", Name: "Uses it", Duration: "1m", CreatedAt: now, UpdatedAt: now}, []ScenarioScript{{ScenarioID: "uses-it", ScriptID: "used-script", Name: "Used", VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.deleteScriptConditional("used-script", time.Time{}, nil)
	if deleted || !errors.Is(err, ErrScriptInUse) || errors.Is(err, ErrScriptAuthoringOutcomeUnknown) {
		t.Fatalf("delete of a script in use = %v, %v", deleted, err)
	}
	if script, err := store.GetScript("used-script"); err != nil || script == nil {
		t.Fatalf("the refused delete removed the script: %v", err)
	}
}

func TestScriptDeleteRefusedWhileInUse(t *testing.T) {
	exerciseScriptDeleteRefusedWhileInUse(t, newAuthoringReceiptTestStore(t))
}

// exerciseAbandonCompletedAuthoringReceipt: a completed receipt is removed
// only while its resource is absent and it is not tombstoned, so a create the
// controller undid can be made again with the same key, while a resource that
// exists keeps its replay and a deleted one keeps its tombstone.
func exerciseAbandonCompletedAuthoringReceipt(t *testing.T, store *SQLiteStore) {
	now := time.Now().UTC()
	claimCompleted := func(input AuthoringMutationReceiptClaimInput) *AuthoringMutationReceipt {
		t.Helper()
		claim, err := store.ClaimAuthoringMutationReceipt(input, now, time.Minute)
		if err != nil || !claim.Created {
			t.Fatalf("claim: %#v %v", claim, err)
		}
		if done, err := store.CompleteAuthoringMutationReceipt(claim.Receipt.ID, input.OwnerToken, "rev-1", now); err != nil || !done {
			t.Fatalf("complete: %v %v", done, err)
		}
		return claim.Receipt
	}
	existing := authoringReceiptInput("owner-1")
	existing.KeyHash, existing.ResourceID = "hmac-sha256:existing", "existing-script"
	if err := store.SaveScript(&dsl.Script{ID: "existing-script", Name: "Existing", Version: "1.0.0", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "https://example.test"}, Actions: []dsl.Action{{Name: "request", Type: "request", Method: "GET", Target: "/"}}}); err != nil {
		t.Fatal(err)
	}
	if gone, err := store.AbandonCompletedAuthoringMutationReceipt(claimCompleted(existing).ID); err != nil || gone {
		t.Fatalf("abandon with the resource present = %v %v, want it kept", gone, err)
	}

	deleted := authoringReceiptInput("owner-1")
	deleted.KeyHash, deleted.ResourceID = "hmac-sha256:deleted", "deleted-script"
	deletedReceipt := claimCompleted(deleted)
	if err := store.TombstoneAuthoringMutationReceipts("script", "deleted-script", "deleted", now); err != nil {
		t.Fatal(err)
	}
	if gone, err := store.AbandonCompletedAuthoringMutationReceipt(deletedReceipt.ID); err != nil || gone {
		t.Fatalf("abandon of a tombstoned receipt = %v %v, want it kept", gone, err)
	}

	undone := authoringReceiptInput("owner-1")
	undone.KeyHash, undone.ResourceID = "hmac-sha256:undone", "undone-script"
	if gone, err := store.AbandonCompletedAuthoringMutationReceipt(claimCompleted(undone).ID); err != nil || !gone {
		t.Fatalf("abandon with the resource absent = %v %v, want it removed", gone, err)
	}
	undone.OwnerToken = "owner-2"
	if fresh, err := store.ClaimAuthoringMutationReceipt(undone, now, time.Minute); err != nil || !fresh.Created {
		t.Fatalf("key after the undone create: %#v %v", fresh, err)
	}
}

func TestAbandonCompletedAuthoringReceipt(t *testing.T) {
	exerciseAbandonCompletedAuthoringReceipt(t, newAuthoringReceiptTestStore(t))
}
