package api

// Regression tests for review round 2 of the start-up wrapping-key check
// (M2, M3, L2, L3).

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// flakyCanaryStore answers the first canary read and fails every later one.
type flakyCanaryStore struct {
	*storage.SQLiteStore
	reads atomic.Int32
}

func (s *flakyCanaryStore) GetSetting(key string) (string, error) {
	if key == installationWrappingKeyCanarySetting && s.reads.Add(1) > 1 {
		return "", errors.New("database is restarting")
	}
	return s.SQLiteStore.GetSetting(key)
}

// M2: a controller refused for a key mismatch never contends unverified
// because a later recheck could not be made; the transient grace counts only
// consecutive failures with no mismatch seen.
func TestWrappingKeyMismatchThenOutageNeverContends(t *testing.T) {
	base := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(context.Background(), base, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	store := &flakyCanaryStore{SQLiteStore: base}
	runner := NewTestRunner(10, NewHub(), base, WithRunContinuityKeyWrapper(testWrappingKey(t, 2, "wrong")))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	server.wrappingKey.recheck = 50 * time.Millisecond
	// Long enough for the transient grace to pass many times over.
	ctx, cancel := context.WithTimeout(context.Background(), wrappingKeyCheckTransientGrace+3*time.Second)
	defer cancel()
	if server.awaitInstallationWrappingKey(ctx) {
		t.Fatalf("a controller with a refused key contended after %d failed rechecks", store.reads.Load()-1)
	}
	if server.wrappingKey.mismatchError() == nil {
		t.Fatal("the mismatch was forgotten while the rechecks failed")
	}
}

// M3: before recording the first canary, a controller tries its key on what
// the installation already sealed, and records nothing when that refuses it.
func TestFirstWrappingKeyCanaryIsNotRecordedOverSealedDataTheKeyCannotOpen(t *testing.T) {
	ctx := context.Background()
	newServer := func(t *testing.T, store *storage.SQLiteStore, wrapper keywrap.KeyWrapper) *Server {
		t.Helper()
		runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(wrapper))
		t.Cleanup(runner.beginShutdown)
		return &Server{runner: runner, store: store}
	}
	installed, other := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "other")

	t.Run("no sealed data yet: the first key defines the installation", func(t *testing.T) {
		store := testCanaryStore(t)
		server := newServer(t, store, other)
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, other, false, server.installationSealedDataProbe); err != nil {
			t.Fatal(err)
		}
		if raw, _ := store.GetSetting(installationWrappingKeyCanarySetting); raw == "" {
			t.Fatal("no canary recorded")
		}
	})

	for _, sealed := range []struct {
		name string
		seal func(t *testing.T, store *storage.SQLiteStore)
	}{
		{"an authoring receipt credential key", func(t *testing.T, store *storage.SQLiteStore) {
			wrapped, err := installed.WrapKey(ctx, bytes.Repeat([]byte{9}, 32), []byte(authoringReceiptCredentialKeyAAD))
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := store.CompareAndSwapSetting(authoringReceiptCredentialKeySetting, "", haAuditMarshalJSON(t, wrapped)); err != nil || !ok {
				t.Fatal(err)
			}
		}},
		{"a stored run's adoption token", nil},
	} {
		t.Run("sealed "+sealed.name, func(t *testing.T) {
			store := testCanaryStore(t)
			if sealed.seal != nil {
				sealed.seal(t, store)
			} else {
				// A continue-policy run the installed key armed, kept after it ended.
				sealer := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(installed))
				leadership := newExecutionLeadership(store, "sealer")
				leadership.tick()
				sealer.leadership, sealer.durableExecutionFence = leadership, true
				storedContinueRun(t, sealer, store, "sealed-run", "continue")
				sealer.beginShutdown()
			}
			wrong := newServer(t, store, other)
			err := verifyInstallationWrappingKeyWithProbe(ctx, store, other, false, wrong.installationSealedDataProbe)
			if !errors.Is(err, errInstallationWrappingKeyMismatch) {
				t.Fatalf("first check with a key that opens none of the sealed data = %v, want a mismatch", err)
			}
			if raw, _ := store.GetSetting(installationWrappingKeyCanarySetting); raw != "" {
				t.Fatal("the wrong key recorded the canary")
			}
			right := newServer(t, store, installed)
			if err := verifyInstallationWrappingKeyWithProbe(ctx, store, installed, false, right.installationSealedDataProbe); err != nil {
				t.Fatalf("the installation's key: %v", err)
			}
			if err := verifyInstallationWrappingKeyWithProbe(ctx, store, other, false, wrong.installationSealedDataProbe); !errors.Is(err, errInstallationWrappingKeyMismatch) {
				t.Fatalf("the wrong key after the canary = %v, want a mismatch", err)
			}
		})
	}
}

// captureLogs records the default logger's records for the test.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var mu sync.Mutex
	buffer := &bytes.Buffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&lockedWriter{mu: &mu, w: buffer}, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buffer
}

type lockedWriter struct {
	mu *sync.Mutex
	w  *bytes.Buffer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}

// L2: the mismatch log keeps its remediation readable: the variable names
// are logged outside the scrubbed error field.
func TestWrappingKeyMismatchLogNamesTheVariablesToSet(t *testing.T) {
	logs := captureLogs(t)
	store := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(context.Background(), store, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(testWrappingKey(t, 2, "wrong")))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if server.awaitInstallationWrappingKey(ctx) {
		t.Fatal("the wrong key was accepted")
	}
	text := logs.String()
	for _, name := range []string{keywrap.MasterKeyEnvVar, keywrap.KeyVaultKeyIDEnvVar, keywrap.KMSKeyIDEnvVar, keywrap.PreviousMasterKeyEnvVar, wrappingKeyRebindEnvVar} {
		if !strings.Contains(text, name) {
			t.Fatalf("the mismatch log does not name %s:\n%s", name, text)
		}
	}
}

// L3: APEXLOAD_WRAPPING_KEY_REBIND acts on the first check of the process
// only, and readiness warns while it is set.
func TestWrappingKeyRebindActsOncePerProcessAndWarns(t *testing.T) {
	t.Setenv(wrappingKeyRebindEnvVar, "1")
	store := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(context.Background(), store, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(testWrappingKey(t, 2, "replacement")))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	server.wrappingKey.recheck = 50 * time.Millisecond
	if !server.awaitInstallationWrappingKey(context.Background()) {
		t.Fatal("the requested rebind did not adopt the replacement key")
	}
	if check := server.metadataStoreReadiness(context.Background()); check.Status != readinessStatusDegraded || check.Details["reason"] != "wrapping_key_rebind_set" {
		t.Fatalf("readiness with the rebind variable set = %+v, want degraded", check)
	}
	// A later check of the same process, with yet another key, is not rebound.
	runner.continuityKeyWrapper = testWrappingKey(t, 3, "misconfigured")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if server.awaitInstallationWrappingKey(ctx) {
		t.Fatal("a second check of the process rebound the canary to another key")
	}
	if err := verifyInstallationWrappingKey(context.Background(), store, testWrappingKey(t, 2, "replacement"), false); err != nil {
		t.Fatalf("the canary no longer holds the key the one rebind recorded: %v", err)
	}
}
