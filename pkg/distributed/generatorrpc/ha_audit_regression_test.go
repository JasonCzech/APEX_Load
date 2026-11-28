//go:build ha_audit_regression

// HA/failover audit regression tests (2026-11-27).
//
// Each test in this file documents an OPEN defect from
// docs/qa/ha-audit/STATIC_FINDINGS.md and is EXPECTED TO FAIL until that defect
// is fixed. The build constraint keeps the file out of the default
// `go test ./...`; run it with
//
//	go test -tags ha_audit_regression -run 'TestHAAudit' -count=1 ./pkg/distributed/generatorrpc/
//
// When a defect is fixed, move its test into the ordinary suite (drop the build
// constraint) so it guards the fix from then on.

package generatorrpc

import (
	"context"
	"strings"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// HA-06: SetThroughputCap skips the epoch-session check.
//
// Once the controller's epoch has lapsed and its continue-policy run is
// orphaned (still generation 1, still the original token), every run mutation
// from the deposed controller must be refused: nobody holds the generation any
// more. Pause and scale are refused with "execution generation session has
// expired"; the throughput cap is still applied.
func TestHAAuditThroughputCapIsFencedAfterEpochLapse(t *testing.T) {
	service, token := startAdoptableRun(t, 10*time.Second, 150*time.Millisecond)
	if orphan := waitForOrphan(t, service); orphan.executionGeneration != 1 {
		t.Fatalf("setup: orphan generation = %d, want 1", orphan.executionGeneration)
	}
	if err := service.mutationErrorForTest(1); status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), ExecutionGenerationSessionExpiredMessage) {
		t.Fatalf("setup: generation 1 mutation check = %v, want FailedPrecondition %q", err, ExecutionGenerationSessionExpiredMessage)
	}
	service.mu.RLock()
	execution := service.executions["run"]["group"]
	service.mu.RUnlock()
	if execution == nil || execution.engine == nil || execution.executionGeneration != 1 {
		t.Fatalf("setup: the orphaned run has no generation-1 engine to cap: %+v", execution)
	}
	groupEngine := execution.engine
	tpsBefore, enabledBefore := groupEngine.GroupThroughputCap("group")
	if enabledBefore {
		t.Fatalf("setup: the run started with a throughput cap (%v TPS)", tpsBefore)
	}

	// Control: the same deposed controller (generation 1, original token) is
	// refused by the other run mutations.
	_, err := service.SetPaused(context.Background(), &pb.PauseRequest{
		TestId: "run", ExecutionGeneration: 1, RunSupervisionToken: token,
		Pause: true, OperationId: "deposed-pause", OperationSequence: 1,
	})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), ExecutionGenerationSessionExpiredMessage) {
		t.Fatalf("control: SetPaused after the epoch lapsed = %v, want FailedPrecondition %q", err, ExecutionGenerationSessionExpiredMessage)
	}
	_, err = service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run", GroupName: "group", TargetVusers: 2, ExecutionGeneration: 1, RunSupervisionToken: token,
	})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), ExecutionGenerationSessionExpiredMessage) {
		t.Fatalf("control: AdjustVUsers after the epoch lapsed = %v, want FailedPrecondition %q", err, ExecutionGenerationSessionExpiredMessage)
	}
	if _, orphaned := runAssignment(service); !orphaned {
		t.Fatal("setup: the orphaned run stopped before the throughput cap was tried")
	}

	ack, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run", ExecutionGeneration: 1, RunSupervisionToken: token,
		GroupName: "group", Enabled: true, Tps: 5,
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Errorf("HA-06: SetThroughputCap after the epoch lapsed = (accepted=%v, err=%v), want %s like SetPaused and AdjustVUsers",
			ack.GetAccepted(), err, codes.FailedPrecondition)
	}
	if tps, enabled := groupEngine.GroupThroughputCap("group"); enabled != enabledBefore || tps != tpsBefore {
		t.Errorf("HA-06: a deposed controller moved the orphaned run's throughput cap to %v TPS (enabled=%v); it was %v TPS (enabled=%v)",
			tps, enabled, tpsBefore, enabledBefore)
	}
}
