package generatorrpc

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A process-epoch ack names the answering generator process (LC-15): its
// generator ID, a per-process incarnation, the pod UID from the downward API,
// and the generation high-water it restored from durable state at start.
func TestProcessEpochAckNamesTheAnsweringProcess(t *testing.T) {
	t.Setenv("APEXLOAD_POD_UID", "pod-uid-1")
	statePath := filepath.Join(t.TempDir(), "epoch.json")
	first := newEpochTestService(t, statePath)
	ack := claimEpoch(t, first, 5, time.Second)
	if !ack.GetAccepted() || ack.GetGeneratorId() != "epoch-test" || ack.GetPodUid() != "pod-uid-1" || ack.GetProcessIncarnation() == "" || ack.GetRestoredGeneration() != 0 {
		t.Fatalf("first process ack = %+v", ack)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := first.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	// A restart with the same state restores generation 5 under a new incarnation.
	second := newEpochTestService(t, statePath)
	again := claimEpoch(t, second, 6, time.Second)
	if again.GetProcessIncarnation() == ack.GetProcessIncarnation() || again.GetRestoredGeneration() != 5 || again.GetPodUid() != "pod-uid-1" {
		t.Fatalf("restarted process ack = %+v", again)
	}
}
