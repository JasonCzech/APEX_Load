package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

func testWrappingKey(t *testing.T, fill byte, id string) keywrap.KeyWrapper {
	t.Helper()
	wrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{Key: bytes.Repeat([]byte{fill}, 32), KeyID: id})
	if err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func testCanaryStore(t *testing.T) *storage.SQLiteStore {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// outageWrapper is a key service that cannot be reached.
type outageWrapper struct{}

func (outageWrapper) WrapKey(context.Context, []byte, []byte) (keywrap.WrappedKey, error) {
	return keywrap.WrappedKey{}, errors.New("key service unreachable")
}

func (outageWrapper) UnwrapKey(context.Context, keywrap.WrappedKey, []byte) ([]byte, error) {
	return nil, errors.New("key service unreachable")
}

// HA-05, at start-up: the first controller records the installation's key
// canary; one with the same key opens it, one with another key is refused,
// and an unreachable key service is not mistaken for a wrong key.
func TestInstallationWrappingKeyCheck(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	installed := testWrappingKey(t, 1, "installed")
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatalf("first check: %v", err)
	}
	recorded, err := store.GetSetting(installationWrappingKeyCanariesSetting)
	if err != nil || recorded == "" {
		t.Fatalf("no canary recorded: %q %v", recorded, err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatalf("same key: %v", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, testWrappingKey(t, 1, "same key, other id"), false); err != nil {
		t.Fatalf("same key under another id: %v", err)
	}
	other := testWrappingKey(t, 2, "other")
	if err := verifyInstallationWrappingKey(ctx, store, other, false); !errors.Is(err, errInstallationWrappingKeyMismatch) {
		t.Fatalf("other key = %v, want a mismatch", err)
	}
	err = verifyInstallationWrappingKey(ctx, store, outageWrapper{}, false)
	if err == nil || errors.Is(err, errInstallationWrappingKeyMismatch) {
		t.Fatalf("key service outage = %v, want an error that is not a mismatch", err)
	}
	if after, _ := store.GetSetting(installationWrappingKeyCanariesSetting); after != recorded {
		t.Fatal("a refused or failed check changed the canaries")
	}

	// An operator who replaced the key on purpose rebinds once.
	if err := verifyInstallationWrappingKey(ctx, store, other, true); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, other, false); err != nil {
		t.Fatalf("after rebind: %v", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); !errors.Is(err, errInstallationWrappingKeyMismatch) {
		t.Fatalf("old key after rebind = %v, want a mismatch", err)
	}
}

// A corrupt canary, of either format, is a mismatch, never silently replaced;
// only a REBIND replaces it.
func TestInstallationWrappingKeyCheckRefusesACorruptCanary(t *testing.T) {
	for _, setting := range []string{installationWrappingKeyCanarySetting, installationWrappingKeyCanariesSetting} {
		t.Run(setting, func(t *testing.T) {
			store := testCanaryStore(t)
			if ok, err := store.CompareAndSwapSetting(setting, "", "not json"); err != nil || !ok {
				t.Fatal(err)
			}
			key := testWrappingKey(t, 1, "k")
			if err := verifyInstallationWrappingKey(context.Background(), store, key, false); !errors.Is(err, errInstallationWrappingKeyMismatch) {
				t.Fatalf("corrupt canary = %v, want a mismatch", err)
			}
			if err := verifyInstallationWrappingKey(context.Background(), store, key, true); err != nil {
				t.Fatalf("rebind over a corrupt canary: %v", err)
			}
			if err := verifyInstallationWrappingKey(context.Background(), store, key, false); err != nil {
				t.Fatalf("after the rebind: %v", err)
			}
		})
	}
}

// A canary of the earlier single-canary format is migrated into the set.
func TestInstallationWrappingKeyCheckMigratesTheSingleCanary(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	installed := testWrappingKey(t, 1, "installed")
	wrapped, err := installed.WrapKey(ctx, bytes.Repeat([]byte{3}, 32), installationWrappingKeyCanaryAAD)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.CompareAndSwapSetting(installationWrappingKeyCanarySetting, "", haAuditMarshalJSON(t, wrapped)); err != nil || !ok {
		t.Fatal(err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, testWrappingKey(t, 2, "other"), false); !errors.Is(err, errInstallationWrappingKeyMismatch) {
		t.Fatalf("another key over the migrated canary = %v, want a mismatch", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatalf("the key of the migrated canary: %v", err)
	}
	raw, err := store.GetSetting(installationWrappingKeyCanariesSetting)
	if err != nil {
		t.Fatal(err)
	}
	var set installationKeyCanaries
	if err := json.Unmarshal([]byte(raw), &set); err != nil || len(set.Canaries) != 1 || set.Canaries[0].Ciphertext != wrapped.Ciphertext {
		t.Fatalf("migrated set = %q, %v", raw, err)
	}
}

// Key rotation, two phases. Phase 1 rolls out the new key as the previous
// key: it gets a canary of its own. Phase 2 makes it active with the old key
// as previous. Canaries are never rewrapped, so an old-key controller that
// restarts mid-rollout is still accepted, and a mistyped new key is refused
// without locking anyone out.
func TestInstallationWrappingKeyRotationIsTwoPhase(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	oldKey, newKey, typo := testWrappingKey(t, 1, "old"), testWrappingKey(t, 2, "new"), testWrappingKey(t, 3, "typo")
	ring := func(active, previous keywrap.KeyWrapper) keywrap.KeyWrapper {
		r, err := keywrap.NewKeyRingWrapper(active, previous)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if err := verifyInstallationWrappingKey(ctx, store, oldKey, false); err != nil {
		t.Fatal(err)
	}
	// Skipping phase 1: the new key opens no canary yet.
	if err := verifyInstallationWrappingKey(ctx, store, ring(newKey, oldKey), false); !errors.Is(err, errInstallationWrappingKeyMismatch) {
		t.Fatalf("phase 2 before phase 1 = %v, want a mismatch", err)
	}
	// Phase 1.
	if err := verifyInstallationWrappingKey(ctx, store, ring(oldKey, newKey), false); err != nil {
		t.Fatalf("phase 1: %v", err)
	}
	// Phase 2, with an old-key controller restarting in the middle and one
	// whose new key is mistyped.
	for name, tc := range map[string]struct {
		wrapper  keywrap.KeyWrapper
		accepted bool
	}{
		"new key active":              {ring(newKey, oldKey), true},
		"old key alone":               {oldKey, true},
		"mistyped new key":            {ring(typo, oldKey), false},
		"new key active again":        {ring(newKey, oldKey), true},
		"new key alone, old retired?": {newKey, true},
	} {
		err := verifyInstallationWrappingKey(ctx, store, tc.wrapper, false)
		if tc.accepted && err != nil {
			t.Fatalf("%s refused: %v", name, err)
		}
		if !tc.accepted && !errors.Is(err, errInstallationWrappingKeyMismatch) {
			t.Fatalf("%s = %v, want a mismatch", name, err)
		}
	}
	raw, err := store.GetSetting(installationWrappingKeyCanariesSetting)
	if err != nil {
		t.Fatal(err)
	}
	var set installationKeyCanaries
	if err := json.Unmarshal([]byte(raw), &set); err != nil || len(set.Canaries) != 2 {
		t.Fatalf("canaries = %d (%v), want one for each accepted key", len(set.Canaries), err)
	}
}

// Two controllers that start together record one canary; the loser checks it.
func TestInstallationWrappingKeyCheckRace(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	first, second := testWrappingKey(t, 1, "first"), testWrappingKey(t, 2, "second")
	racing := &canaryRaceStore{SQLiteStore: store, before: func() {
		if err := verifyInstallationWrappingKey(ctx, store, first, false); err != nil {
			t.Errorf("first controller: %v", err)
		}
	}}
	if err := verifyInstallationWrappingKey(ctx, racing, second, false); !errors.Is(err, errInstallationWrappingKeyMismatch) {
		t.Fatalf("the controller that lost the race with another key = %v, want a mismatch", err)
	}
}

// canaryRaceStore lets another controller record its canary just before this
// one's first write.
type canaryRaceStore struct {
	*storage.SQLiteStore
	before func()
}

func (s *canaryRaceStore) CompareAndSwapSetting(key, expected, value string) (bool, error) {
	if s.before != nil {
		before := s.before
		s.before = nil
		before()
	}
	return s.SQLiteStore.CompareAndSwapSetting(key, expected, value)
}

// A controller whose key is not the installation's never contends for
// execution leadership, and readiness says why; once the canary matches it
// goes on.
func TestMismatchedWrappingKeyRefusesLeadershipAndReadiness(t *testing.T) {
	store := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(context.Background(), store, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(testWrappingKey(t, 2, "wrong")))
	t.Cleanup(runner.beginShutdown)
	leadership := newExecutionLeadership(store, "wrong-key-controller")
	server := &Server{runner: runner, store: store, leadership: leadership}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.RunExecutionLeadership(ctx)
	}()
	waitFor(t, "the mismatch to be recorded", func() bool { return server.wrappingKey.mismatchError() != nil })
	time.Sleep(200 * time.Millisecond)
	if leadership.IsLeader() {
		t.Fatal("a controller with the wrong wrapping key took execution leadership")
	}
	if owner, _ := leadership.executionLeaseTerm(); owner != "" {
		t.Fatalf("a controller with the wrong wrapping key holds lease term %q", owner)
	}
	check := server.metadataStoreReadiness(context.Background())
	if check.Status != readinessStatusNotReady || check.Details["reason"] != "wrapping_key_mismatch" {
		t.Fatalf("metadata store readiness = %+v, want not ready for the key mismatch", check)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunExecutionLeadership did not return after its context ended")
	}

	// The same controller with the installation's key leads.
	runner.continuityKeyWrapper = testWrappingKey(t, 1, "installed")
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	if !server.awaitInstallationWrappingKey(ctx) || server.wrappingKey.mismatchError() != nil {
		t.Fatal("the installation's key was not accepted")
	}
	if check := server.metadataStoreReadiness(context.Background()); check.Status != readinessStatusReady {
		t.Fatalf("metadata store readiness = %+v, want ready", check)
	}
}
