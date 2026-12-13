package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func objectBackendEnv(t *testing.T) {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", "s3")
	t.Setenv("APEXLOAD_ARCHIVE_BUCKET", "apexload-archives")
	t.Setenv("APEXLOAD_ARCHIVE_PREFIX", "fault/run")
}

// An object archive store outage is reported against archive_writer as
// degraded, with a fixed reason and no raw error (local certification test
// T02 found the check stayed ready because it only probed local staging).
func TestArchiveWriterReadinessReportsUnreachableObjectStore(t *testing.T) {
	objectBackendEnv(t)
	server := &Server{}
	calls := 0
	server.objectStoreReadinessProbe = func(ctx context.Context) error {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("object store probe has no deadline")
		}
		return errors.New("dial tcp 10.0.0.9:8333: connect: connection refused (secret-ish detail)")
	}
	check := server.probeArchiveWriterReadiness()
	if check.Status != readinessStatusDegraded {
		t.Fatalf("status = %q, want degraded: %+v", check.Status, check)
	}
	if check.Details["object_store_reachable"] != false || check.Details["object_store_reason"] != "probe_failed" {
		t.Fatalf("details = %+v", check.Details)
	}
	for _, value := range check.Details {
		if s, ok := value.(string); ok && len(s) > 0 && (strings.Contains(s, "secret-ish") || strings.Contains(s, "connection refused")) {
			t.Fatalf("raw probe error leaked into readiness details: %q", s)
		}
	}
	// Cached within the interval: a second readiness pass does not ask the store again.
	if again := server.probeArchiveWriterReadiness(); again.Status != readinessStatusDegraded || calls != 1 {
		t.Fatalf("second pass status %q after %d probes, want degraded after 1", again.Status, calls)
	}
}

func TestArchiveWriterReadinessRecoversWhenObjectStoreReturns(t *testing.T) {
	objectBackendEnv(t)
	server := &Server{}
	reachable := false
	server.objectStoreReadinessProbe = func(context.Context) error {
		if reachable {
			return nil
		}
		return errObjectStoreBucketMissing
	}
	if check := server.probeArchiveWriterReadiness(); check.Status != readinessStatusDegraded ||
		check.Details["object_store_reason"] != "bucket_not_accessible" {
		t.Fatalf("outage check = %+v", check)
	}
	reachable = true
	server.objectStoreReadinessMu.Lock()
	server.objectStoreReadinessAt = time.Now().Add(-objectStoreReadinessInterval - time.Second)
	server.objectStoreReadinessMu.Unlock()
	check := server.probeArchiveWriterReadiness()
	if check.Status != readinessStatusReady || check.Details["object_store_reachable"] != true {
		t.Fatalf("recovered check = %+v", check)
	}
}

func TestArchiveWriterReadinessTimeoutReason(t *testing.T) {
	objectBackendEnv(t)
	server := &Server{}
	server.objectStoreReadinessProbe = func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	started := time.Now()
	check := server.probeArchiveWriterReadiness()
	if elapsed := time.Since(started); elapsed > defaultSystemReadinessProbeTimeout {
		t.Fatalf("probe took %s, beyond the readiness budget", elapsed)
	}
	if check.Status != readinessStatusDegraded || check.Details["object_store_reason"] != "probe_timeout" {
		t.Fatalf("timeout check = %+v", check)
	}
}

// The filesystem backend has no store to ask.
func TestArchiveWriterReadinessFilesystemDoesNotProbeObjectStore(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", "filesystem")
	server := &Server{}
	server.objectStoreReadinessProbe = func(context.Context) error {
		t.Fatal("filesystem backend must not probe an object store")
		return nil
	}
	if check := server.probeArchiveWriterReadiness(); check.Status != readinessStatusReady {
		t.Fatalf("filesystem check = %+v", check)
	}
}
