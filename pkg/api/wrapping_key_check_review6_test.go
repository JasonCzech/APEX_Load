package api

// HA-05, review round 6: once a check finds sealed data none of which opens,
// the rest of the walk follows at the walk's pace (not one window per recheck
// interval), then the recheck interval applies again; a walk before
// contending is reported not ready, so a rolling update waits for it.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// storeClusterConnectionsSealedBy stores n cluster connections, c-000 onward
// in primary-key order: in-cluster ones, which hold no credential, except the
// ones in sealed, whose static token is sealed under the key given.
func storeClusterConnectionsSealedBy(t *testing.T, store *storage.SQLiteStore, n int, sealed map[int]keywrap.KeyWrapper) {
	t.Helper()
	for i := range n {
		id := fmt.Sprintf("c-%03d", i)
		conn := &storage.ClusterConnection{ID: id, Name: id, Kind: storage.ClusterKindInCluster, Namespace: "apex", TLSMode: storage.ClusterTLSSystemRoots, AuthMode: storage.ClusterAuthInCluster}
		if key, ok := sealed[i]; ok {
			conn.Kind, conn.AuthMode, conn.APIServerURL = storage.ClusterKindGeneric, storage.ClusterAuthStaticToken, "https://k8s.example.com:6443"
			var err error
			if conn.StaticTokenCiphertext, conn.StaticTokenWrappedKey, err = sealClusterCredential(context.Background(), key, id, clusterCredentialStaticToken, "cluster-token"); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.CreateClusterConnection(conn); err != nil {
			t.Fatalf("store %s: %v", id, err)
		}
	}
}

// rotatedInstallation is an installation that rotated its key from dropped to
// kept before any canary was recorded: 800 cluster connections walked in
// windows of 256 rows, c-790 (in the tail window, c-736..c-799) sealed under
// the dropped key, c-600 (in the third walking window) under the kept one.
func rotatedInstallation(t *testing.T) (*storage.SQLiteStore, keywrap.KeyWrapper) {
	t.Helper()
	dropped, kept := testWrappingKey(t, 4, "dropped"), testWrappingKey(t, 1, "kept")
	store := testCanaryStore(t)
	storeClusterConnectionsSealedBy(t, store, 800, map[int]keywrap.KeyWrapper{790: dropped, 600: kept})
	return store, kept
}

// At start-up the first check finds the dropped key's item and refuses the
// kept key; the rest of the walk follows at the walk's pace, so the kept key
// is accepted once the walk reaches c-600, not one recheck interval (an hour
// here) per window later.
func TestEvidenceFoundWalksOnAtTheWalkPaceAtStartUp(t *testing.T) {
	store, kept := rotatedInstallation(t)
	server := probingServer(t, store, kept)
	server.leadership = newExecutionLeadership(store, "keyed")
	server.wrappingKey.walkWindow = 256
	server.wrappingKey.walkPause = 5 * time.Millisecond
	server.wrappingKey.recheck = time.Hour
	result, stop := awaitInBackground(t, server)
	defer func() {
		stop()
		server.backgroundWG.Wait()
	}()
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("the wait failed")
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the kept key was not accepted once the walk reached its data (mismatch %v)", server.wrappingKey.mismatchError())
	}
	if !canaryRecorded(store) || server.wrappingKey.mismatchError() != nil {
		t.Fatalf("recorded %v, mismatch %v", canaryRecorded(store), server.wrappingKey.mismatchError())
	}
}

// The background recheck of a controller that contends unverified walks on
// at the walk's pace too, without backing off: with a 2 s recheck interval it
// accepts the kept key well before its second recheck would (at 6 s).
func TestEvidenceFoundWalksOnAtTheWalkPaceInTheBackgroundRecheck(t *testing.T) {
	store, kept := rotatedInstallation(t)
	server := probingServer(t, store, kept)
	server.wrappingKey.walkWindow = 256
	server.wrappingKey.walkPause = 5 * time.Millisecond
	server.wrappingKey.recheck = 2 * time.Second
	server.recordWrappingKeyStatus(wrappingKeyCheckStatus{unverified: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		server.backgroundWG.Wait()
	}()
	start := time.Now()
	server.recheckInstallationWrappingKey(ctx, store, false)
	for !canaryRecorded(store) {
		if time.Since(start) > 3500*time.Millisecond {
			t.Fatalf("the kept key was not accepted at the walk's pace (mismatch %v)", server.wrappingKey.mismatchError())
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitFor(t, "the recheck to accept the key", func() bool {
		return server.wrappingKey.mismatchError() == nil && !server.wrappingKey.checkStatus().unverified
	})
}

// Once the walk in progress when the evidence was found has completed, the
// recheck interval applies again: a key that opens nothing does not keep
// walking the installation at the walk's pace.
func TestEvidenceFoundWalkFallsBackToTheRecheckIntervalOnceComplete(t *testing.T) {
	ctx := context.Background()
	dropped, kept := testWrappingKey(t, 4, "dropped"), testWrappingKey(t, 1, "kept")
	base := testCanaryStore(t)
	storeClusterConnectionsSealedBy(t, base, 600, map[int]keywrap.KeyWrapper{590: dropped})
	sampler := &timedSealedKeySampler{SQLiteStore: base}
	server := probingServer(t, base, kept)
	server.store = sqliteOverlay(sampler)
	server.leadership = newExecutionLeadership(base, "keyed")
	server.wrappingKey.walkWindow = 256
	server.wrappingKey.walkPause = 5 * time.Millisecond
	server.wrappingKey.recheck = time.Hour
	result, stop := awaitInBackground(t, server)
	defer func() {
		stop()
		server.backgroundWG.Wait()
	}()
	waitFor(t, "the walk after the evidence to complete", func() bool {
		server.wrappingKey.mu.Lock()
		defer server.wrappingKey.mu.Unlock()
		return server.wrappingKey.probeWalkComplete && !server.wrappingKey.evidenceWalkPending
	})
	steps := func() int {
		sampler.mu.Lock()
		defer sampler.mu.Unlock()
		return len(sampler.requests)
	}
	settled := steps()
	time.Sleep(300 * time.Millisecond)
	// Three windows of 256 rows walk 600 connections: three steps, then the
	// next check waits for the recheck interval.
	if got := steps(); got != settled || got != 3 {
		t.Fatalf("%d steps, then %d; want 3, then none until the recheck interval", settled, got)
	}
	if !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyUnverified) || canaryRecorded(base) {
		t.Fatalf("mismatch %v, recorded %v; want the key refused", server.wrappingKey.mismatchError(), canaryRecorded(base))
	}
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusNotReady || check.Details["reason"] != "wrapping_key_unverified_sealed_data" {
		t.Fatalf("readiness = %+v", check)
	}
	select {
	case <-result:
		t.Fatal("the wait ended while the key was refused")
	default:
	}
}

// A walk before contending is not ready (HTTP 503), with or without a key, and
// a set rebind override is named in the message.
func TestWalkingReadinessIsNotReady(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	keyless := NewTestRunner(10, NewHub(), store)
	t.Cleanup(keyless.beginShutdown)
	for _, fixture := range []struct {
		name   string
		runner *TestRunner
		reason string
	}{
		{"keyed", nil, "wrapping_key_checking_sealed_data"},
		{"keyless", keyless, "wrapping_key_requirement_checking"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			server := &Server{store: store, runner: fixture.runner}
			server.wrappingKey.rebindSet = true
			server.recordWrappingKeyStatus(wrappingKeyCheckStatus{walking: true})
			check := server.metadataStoreReadiness(ctx)
			if check.Status != readinessStatusNotReady || check.Details["reason"] != fixture.reason || !strings.Contains(check.Message, wrappingKeyRebindEnvVar+" is set") {
				t.Fatalf("readiness = %+v", check)
			}
			if got := aggregateReadinessStatus([]SystemReadinessCheck{check}); got != readinessStatusNotReady {
				t.Fatalf("aggregate = %q, want not_ready", got)
			}
			server.wrappingKey.setWalking(false)
			if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusDegraded || check.Details["reason"] != "wrapping_key_rebind_set" {
				t.Fatalf("readiness after the walk = %+v", check)
			}
		})
	}
}
