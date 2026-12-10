package api

// HA-05, review round 5: a key that opens nothing records the first canary
// only once its walk has read every store to its end; the walks are paced and
// reported by readiness; an item that fails the same way at every probe does
// not pin the walk; evidence counted before a failure is kept.

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// checkWrongKeyWalksEveryStoreBeforeTheFirstCanary: 600 cluster connections,
// only c-400 sealed (under A), in the second walking window of 256 rows (the
// first holds c-000..c-255, the tail window c-536..c-599). A wrong key C must
// not record the first canary at its first check, whose sample holds nothing
// sealed, nor at any later one; A records once its walk reaches c-400; on a
// fresh installation with nothing sealed the first check records at once.
func checkWrongKeyWalksEveryStoreBeforeTheFirstCanary(t *testing.T, newStore func(t *testing.T) *storage.SQLiteStore) {
	ctx := context.Background()
	keyA, keyC := testWrappingKey(t, 1, "key-a"), testWrappingKey(t, 3, "key-c")
	store := newStore(t)
	saveFailPolicyRun(t, store, "fail-policy-run")
	storeClusterConnections(t, store, 600, keyA, 400)

	wrong := probingServer(t, store, keyC)
	wrong.wrappingKey.walkWindow = 256
	if err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyC, false, wrong.installationSealedDataProbe); !errors.Is(err, errInstallationWrappingKeyWalking) || canaryRecorded(store) {
		t.Fatalf("wrong key's first check = %v, recorded %v; want the walk to go on, nothing recorded", err, canaryRecorded(store))
	}
	// The second step reaches c-400; the walk ends at the third and starts
	// over; the key stays refused at every check.
	for check := 1; check < 8; check++ {
		err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyC, false, wrong.installationSealedDataProbe)
		if canaryRecorded(store) || !errors.Is(err, errInstallationWrappingKeyUnverified) {
			t.Fatalf("wrong key's check %d = %v, recorded %v; want refused once the walk reached c-400", check, err, canaryRecorded(store))
		}
	}

	right := probingServer(t, store, keyA)
	right.leadership = newExecutionLeadership(store, "keyed")
	right.wrappingKey.walkWindow = 256
	right.wrappingKey.walkPause = 400 * time.Millisecond
	result, stop := awaitInBackground(t, right)
	defer func() {
		stop()
		right.backgroundWG.Wait()
	}()
	waitFor(t, "readiness to report the walk", func() bool {
		check := right.metadataStoreReadiness(ctx)
		return check.Status == readinessStatusNotReady && check.Details["reason"] == "wrapping_key_checking_sealed_data"
	})
	if canaryRecorded(store) {
		t.Fatal("a canary was recorded before the walk reached sealed data")
	}
	right.leadership.tick()
	if right.leadership.IsLeader() {
		t.Fatal("a controller led before its walk concluded")
	}
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("the wait failed")
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the installation's key was never accepted (mismatch %v)", right.wrappingKey.mismatchError())
	}
	if !canaryRecorded(store) || right.wrappingKey.mismatchError() != nil {
		t.Fatalf("recorded %v, mismatch %v", canaryRecorded(store), right.wrappingKey.mismatchError())
	}
	if check := right.metadataStoreReadiness(ctx); check.Status != readinessStatusReady {
		t.Fatalf("readiness after the canary = %+v, want ready", check)
	}

	fresh := newStore(t)
	first := probingServer(t, fresh, keyC)
	if err := verifyInstallationWrappingKeyWithProbe(ctx, fresh, keyC, false, first.installationSealedDataProbe); err != nil || !canaryRecorded(fresh) {
		t.Fatalf("first check of a fresh installation = %v, recorded %v; want the key recorded at once", err, canaryRecorded(fresh))
	}
}

func TestWrongKeyWalksEveryStoreBeforeTheFirstCanary(t *testing.T) {
	checkWrongKeyWalksEveryStoreBeforeTheFirstCanary(t, testCanaryStore)
}

// timedSealedKeySampler records when each sealed-key sample was asked for,
// and the request.
type timedSealedKeySampler struct {
	*storage.SQLiteStore
	mu       sync.Mutex
	at       []time.Time
	requests []storage.SealedKeySampleRequest
}

func (h *timedSealedKeySampler) SampleSealedKeys(ctx context.Context, request storage.SealedKeySampleRequest) (storage.SealedKeySampleSet, error) {
	h.mu.Lock()
	h.at = append(h.at, time.Now())
	h.requests = append(h.requests, request)
	h.mu.Unlock()
	return h.SQLiteStore.SampleSealedKeys(ctx, request)
}

// The keyless walk asks for the larger walking windows, pauses between its
// steps, and readiness reports it while the controller does not contend.
func TestKeylessWalkIsPacedAndReported(t *testing.T) {
	ctx := context.Background()
	base := testCanaryStore(t)
	saveFailPolicyRun(t, base, "fail-policy-run")
	storeClusterConnections(t, base, 600, nil)
	sampler := &timedSealedKeySampler{SQLiteStore: base}
	server, leadership := keylessServer(t, base, "keyless-paced")
	server.store = sqliteOverlay(sampler)
	if got := server.wrappingKey.walkRows(); got != sealedDataWalkWindow {
		t.Fatalf("default walking window = %d, want %d", got, sealedDataWalkWindow)
	}
	server.wrappingKey.walkWindow = 256
	const pause = 300 * time.Millisecond
	server.wrappingKey.walkPause = pause
	result, stop := awaitInBackground(t, server)
	defer stop()
	waitFor(t, "readiness to report the keyless walk", func() bool {
		check := server.metadataStoreReadiness(ctx)
		return check.Status == readinessStatusNotReady && check.Details["reason"] == "wrapping_key_requirement_checking"
	})
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("a controller with no wrapping key led before its walk concluded")
	}
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("the wait failed")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the keyless walk did not conclude")
	}
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusReady {
		t.Fatalf("readiness after the walk = %+v, want ready", check)
	}
	sampler.mu.Lock()
	defer sampler.mu.Unlock()
	// Three windows of 256 rows walk 600 connections.
	if len(sampler.requests) != 3 {
		t.Fatalf("%d steps, want 3", len(sampler.requests))
	}
	for i, request := range sampler.requests {
		if request.WalkWindow != 256 {
			t.Fatalf("step %d asked for a walking window of %d", i, request.WalkWindow)
		}
		if i > 0 && sampler.at[i].Sub(sampler.at[i-1]) < pause-10*time.Millisecond {
			t.Fatalf("step %d followed the one before after %v, want at least %v", i, sampler.at[i].Sub(sampler.at[i-1]), pause)
		}
	}
}

// failingItemWrapper is key, except that opening an item bound to aad fails
// the same way every time (an Azure unwrapkey 400, say): not an
// authentication failure, not a refusal.
type failingItemWrapper struct {
	keywrap.KeyWrapper
	aad []byte
}

func (w failingItemWrapper) UnwrapKey(ctx context.Context, wrapped keywrap.WrappedKey, aad []byte) ([]byte, error) {
	if bytes.Equal(aad, w.aad) {
		return nil, errors.New("unwrapkey: 400 bad request")
	}
	return w.KeyWrapper.UnwrapKey(ctx, wrapped, aad)
}

// An item that fails the same way at every probe does not pin the walk: the
// windows holding it are skipped past at the sealedDataWindowFailureLimit-th
// probe in a row, so the walk reaches the key's own data. With nothing else
// sealed, the key is not verified (an outage-like failure), never recorded.
func TestPersistentlyFailingSealedItemDoesNotPinTheWalk(t *testing.T) {
	ctx := context.Background()
	key := testWrappingKey(t, 1, "installed")
	failing := failingItemWrapper{KeyWrapper: key, aad: clusterCredentialAAD("c-100", clusterCredentialStaticToken)}

	store := testCanaryStore(t)
	storeClusterConnections(t, store, 600, key, 100, 400)
	server := probingServer(t, store, failing)
	server.wrappingKey.walkWindow = 256
	for attempt := 1; attempt < sealedDataWindowFailureLimit; attempt++ {
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, failing, false, server.installationSealedDataProbe); err == nil || errors.Is(err, errInstallationWrappingKeyWalking) || canaryRecorded(store) {
			t.Fatalf("attempt %d = %v, recorded %v; want the failure", attempt, err, canaryRecorded(store))
		}
	}
	if err := verifyInstallationWrappingKeyWithProbe(ctx, store, failing, false, server.installationSealedDataProbe); !errors.Is(err, errInstallationWrappingKeyWalking) {
		t.Fatalf("attempt %d = %v; want the failing item skipped and the walk going on", sealedDataWindowFailureLimit, err)
	}
	if err := verifyInstallationWrappingKeyWithProbe(ctx, store, failing, false, server.installationSealedDataProbe); err != nil || !canaryRecorded(store) {
		t.Fatalf("next step = %v, recorded %v; want the key accepted at c-400", err, canaryRecorded(store))
	}

	t.Run("nothing else sealed", func(t *testing.T) {
		store := testCanaryStore(t)
		storeClusterConnections(t, store, 600, key, 100)
		server := probingServer(t, store, failing)
		server.wrappingKey.walkWindow = 256
		var err error
		for attempt := range 10 {
			err = verifyInstallationWrappingKeyWithProbe(ctx, store, failing, false, server.installationSealedDataProbe)
			if canaryRecorded(store) {
				t.Fatalf("attempt %d recorded a canary over an item it never opened", attempt)
			}
		}
		if err == nil || errors.Is(err, errInstallationWrappingKeyMismatch) || errors.Is(err, errInstallationWrappingKeyWalking) {
			t.Fatalf("after the walk = %v; want the key not verified (retried like an outage)", err)
		}
	})
}

// Evidence counted before a later failure of the same probe is kept: the key
// refused a stored item, then the authoring receipt key could not be tried.
func TestSealedEvidenceIsKeptWhenTheProbeThenFails(t *testing.T) {
	ctx := context.Background()
	keyA, keyC := testWrappingKey(t, 1, "key-a"), testWrappingKey(t, 3, "key-c")
	store := testCanaryStore(t)
	storeClusterConnections(t, store, 3, keyA, 1)
	if err := store.SaveSetting(authoringReceiptCredentialKeySetting, `{"ciphertext":"receipt"}`); err != nil {
		t.Fatal(err)
	}
	failing := failingItemWrapper{KeyWrapper: keyC, aad: []byte(authoringReceiptCredentialKeyAAD)}
	server := probingServer(t, store, failing)
	found, err := server.installationSealedDataProbe(ctx, failing)
	if err == nil || found.storedRefused != 1 {
		t.Fatalf("probe = %+v, %v; want the stored item refused, then the failure", found, err)
	}
	server.wrappingKey.mu.Lock()
	seen := server.wrappingKey.sealedEvidenceSeen
	server.wrappingKey.mu.Unlock()
	if !seen {
		t.Fatal("the evidence found before the failure was discarded")
	}
}
