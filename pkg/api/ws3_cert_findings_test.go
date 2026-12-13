package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/kubeops"
	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/blob/memblob"
)

// Regression tests for the findings of local certification workstream 3
// (docs/qa/reviews/local-cert-workstream-3-2026-12-11.md).

func TestArchiveFinalizeRetryBacksOffPastExecutionPlanCeiling(t *testing.T) {
	if got := terminalRetryMaxDelay("archive_finalize"); got != archiveFinalizeRetryMaxDelay || got <= executionPlanRetryMaxDelay {
		t.Fatalf("archive_finalize retry ceiling = %v, want %v", got, archiveFinalizeRetryMaxDelay)
	}
	for _, transition := range []string{"complete", "fail_before_run", ""} {
		if got := terminalRetryMaxDelay(transition); got != executionPlanRetryMaxDelay {
			t.Fatalf("%q retry ceiling = %v, want %v", transition, got, executionPlanRetryMaxDelay)
		}
	}
}

// blockingEndpointPublisher holds each Publish until released, so a test can
// observe readiness while a re-confirmation is in flight.
type blockingEndpointPublisher struct {
	fakeExecutionEndpointPublisher
	block   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (p *blockingEndpointPublisher) Publish(ctx context.Context, ownerID string, generation uint64) error {
	if p.block.Load() {
		p.entered <- struct{}{}
		<-p.release
	}
	return p.fakeExecutionEndpointPublisher.Publish(ctx, ownerID, generation)
}

func TestSameTermEndpointReconfirmationKeepsExecutionReadiness(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "endpoint.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	publisher := &blockingEndpointPublisher{entered: make(chan struct{}, 1), release: make(chan struct{})}
	server := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true, ActiveEndpointPublisher: publisher})
	server.leadership.tick()
	deadline := time.Now().Add(3 * time.Second)
	for !server.isExecutionLeader() {
		if time.Now().After(deadline) {
			t.Fatal("leader was not admitted")
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer server.leadership.relinquish()
	server.setBoundAddr("127.0.0.1:8080")
	server.publishActiveExecutionEndpoint()
	ready := func() int {
		rec := httptest.NewRecorder()
		server.handleExecutionReadiness(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/execution-readiness", nil))
		return rec.Code
	}
	if code := ready(); code != http.StatusOK {
		t.Fatalf("readiness after first publish = %d, want 200", code)
	}

	// Re-confirm the same term: readiness must stay 200 while it is in flight.
	publisher.block.Store(true)
	done := make(chan struct{})
	go func() { server.publishActiveExecutionEndpoint(); close(done) }()
	<-publisher.entered
	if code := ready(); code != http.StatusOK {
		t.Fatalf("readiness during same-term re-confirmation = %d, want 200", code)
	}
	close(publisher.release)
	<-done
	if code := ready(); code != http.StatusOK {
		t.Fatalf("readiness after re-confirmation = %d, want 200", code)
	}

	// A failed re-confirmation still closes readiness.
	publisher.block.Store(false)
	publisher.mu.Lock()
	publisher.publishErr = errors.New("kubernetes API unavailable")
	publisher.mu.Unlock()
	server.publishActiveExecutionEndpoint()
	if code := ready(); code != http.StatusServiceUnavailable {
		t.Fatalf("readiness after failed re-confirmation = %d, want 503", code)
	}
}

func TestNonLeaderRefusalsCloseTheConnection(t *testing.T) {
	rec := httptest.NewRecorder()
	writeNotExecutionLeader(rec, "", nil)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Connection") != "close" {
		t.Fatalf("not-leader refusal: code %d Connection %q", rec.Code, rec.Header().Get("Connection"))
	}

	runner, _, leadership := newAdoptionTestRunner(t)
	leadership.relinquish()
	server := &Server{runner: runner, leadership: leadership, haExecution: true}
	rec = httptest.NewRecorder()
	server.handleExecutionReadiness(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Connection") != "close" {
		t.Fatalf("non-leader readiness: code %d Connection %q", rec.Code, rec.Header().Get("Connection"))
	}
}

func TestArchiveHoldWaitsForPlacementOfAJustScaledGenerator(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "apex-cert")
	t.Setenv(generatorAutoscalingOwnerEnvVar, "keda")
	runner, _, _ := newAdoptionTestRunner(t)
	limit := kubeops.StatefulSetAutoscalingLimit{Namespace: "apexload", Workload: "apexload-generator", WorkloadUID: "sts-uid", MaximumReplicas: 4, ObservedAt: time.Now().UTC()}
	placed := func(name, uid string) *GeneratorPodPlacement {
		return &GeneratorPodPlacement{Name: name, Namespace: "apexload", UID: uid, Ready: true, scaleLimit: limit}
	}
	// The cached inventory predates the scale-up: the new pod has no placement.
	runner.setCachedGeneratorInventory([]GeneratorInventoryEntry{
		{Target: "gen-0:9090", PodPlacement: placed("apexload-generator-0", "pod-0")},
		{Target: "gen-3:9090"},
	}, time.Now())
	var refreshes atomic.Int32
	runner.refreshGeneratorInventoryFn = func(context.Context) {
		if refreshes.Add(1) < 2 {
			return
		}
		limit.ObservedAt = time.Now().UTC()
		runner.setCachedGeneratorInventory([]GeneratorInventoryEntry{
			{Target: "gen-0:9090", PodPlacement: placed("apexload-generator-0", "pod-0")},
			{Target: "gen-3:9090", PodPlacement: placed("apexload-generator-3", "pod-3")},
		}, time.Now())
	}
	hold, err := runner.settledArchiveReplicaHoldForTargets(context.Background(), nil, []string{"gen-0:9090", "gen-3:9090"})
	if err != nil || hold == nil || hold.floor != 4 || hold.workloadUID != "sts-uid" {
		t.Fatalf("hold = %+v err = %v, want floor 4", hold, err)
	}
	if refreshes.Load() < 2 {
		t.Fatalf("refreshes = %d, want the hold to wait for a fresh inventory", refreshes.Load())
	}

	// A refusal no inventory can clear returns at once.
	refreshes.Store(0)
	runner.setCachedGeneratorInventory([]GeneratorInventoryEntry{
		{Target: "gen-0:9090", PodPlacement: placed("apexload-generator-0", "pod-0")},
		{Target: "gen-0:9090", PodPlacement: placed("apexload-generator-0", "pod-0")},
	}, time.Now())
	runner.refreshGeneratorInventoryFn = func(context.Context) { refreshes.Add(1) }
	if _, err := runner.settledArchiveReplicaHoldForTargets(context.Background(), nil, []string{"gen-0:9090"}); err == nil || refreshes.Load() != 0 {
		t.Fatalf("ambiguous inventory: err %v after %d refreshes, want an immediate refusal", err, refreshes.Load())
	}
}

func TestArchiveHoldAcceptsAPausedAutoscaler(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "apex-cert")
	t.Setenv(generatorAutoscalingOwnerEnvVar, "keda")
	runner, _, _ := newAdoptionTestRunner(t)
	limit := kubeops.StatefulSetAutoscalingLimit{Namespace: "apexload", Workload: "apexload-generator", WorkloadUID: "sts-uid", ScaledObjectUID: "so", MaximumReplicas: 4, ObservedAt: time.Now().UTC(), Paused: true}
	runner.setCachedGeneratorInventory([]GeneratorInventoryEntry{{Target: "gen-1:9090", PodPlacement: &GeneratorPodPlacement{Name: "apexload-generator-1", Namespace: "apexload", UID: "pod-1", Ready: true, scaleLimit: limit}}}, time.Now())
	hold, err := runner.archiveReplicaHoldForTargets([]string{"gen-1:9090"})
	if err != nil || hold == nil || hold.floor != 2 {
		t.Fatalf("paused autoscaler: hold %+v err %v, want floor 2", hold, err)
	}
	if recoveryScaleLimitFresh(limit) {
		t.Fatal("node recovery planned replicas on a paused autoscaler")
	}
	// paused-replicas at or above the floor holds the sources; below it would remove one.
	for count, wantErr := range map[int]bool{2: false, 4: false, 1: true, 0: true} {
		pinned := limit
		pinned.PausedReplicas, pinned.HasPausedReplicas = count, true
		runner.setCachedGeneratorInventory([]GeneratorInventoryEntry{{Target: "gen-1:9090", PodPlacement: &GeneratorPodPlacement{Name: "apexload-generator-1", Namespace: "apexload", UID: "pod-1", Ready: true, scaleLimit: pinned}}}, time.Now())
		if _, err := runner.archiveReplicaHoldForTargets([]string{"gen-1:9090"}); (err != nil) != wantErr {
			t.Fatalf("paused-replicas %d: err %v, want error %v", count, err, wantErr)
		}
	}
}

func TestHeldRunReasonCarriesOnePendingProofMarker(t *testing.T) {
	once := reconciledInterruptedRunHoldReason("STOPPING", adoptedRunPendingFailedProofPrefix+"controller failover: the run could not be adopted")
	twice := reconciledInterruptedRunHoldReason("STOPPING", adoptedRunPendingFailedProofPrefix+adoptedRunPendingFailedProofPrefix+"controller failover: the run could not be adopted")
	want := adoptedRunPendingFailedProofPrefix + "controller failover: the run could not be adopted"
	if once != want || twice != want {
		t.Fatalf("held reasons:\n once  %q\n twice %q\n want  %q", once, twice, want)
	}
	bare := interruptedDistributedHoldMessage(strings.TrimSpace(adoptedRunPendingFailedProofPrefix))
	if strings.Contains(bare, ":;") || !strings.HasPrefix(bare, strings.TrimSpace(adoptedRunPendingFailedProofPrefix)) || !hasInterruptedDistributedStopReason(bare) {
		t.Fatalf("bare marker hold message = %q", bare)
	}
	if status, _ := interruptedRunDecidedOutcome("STOPPING", bare); status != "FAILED" {
		t.Fatalf("bare marker hold outcome = %s, want FAILED", status)
	}
}

func TestFencedRefusalOnTheLeaderKeepsTheConnection(t *testing.T) {
	rec := httptest.NewRecorder()
	writeNotExecutionLeader(rec, "run-1", errors.New("execution epoch expired"))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Connection") != "" {
		t.Fatalf("fenced refusal: code %d Connection %q, want 503 and no Connection header", rec.Code, rec.Header().Get("Connection"))
	}
	rec = httptest.NewRecorder()
	writeNotExecutionLeader(rec, "", errNotExecutionLeader)
	if rec.Header().Get("Connection") != "close" {
		t.Fatalf("not-leader cause: Connection %q, want close", rec.Header().Get("Connection"))
	}
}

func TestObjectStoreProbeListsUnderThePrefixAndReusesItsClient(t *testing.T) {
	backend := archiveBackendRuntime{Backend: archiveBackendS3, Bucket: "archive", Prefix: "/runs/"}
	bucket := memblob.OpenBucket(nil)
	prober := &archiveObjectStoreProber{backend: backend, bucket: bucket}
	for i := 0; i < 2; i++ {
		if err := prober.probe(context.Background(), backend); err != nil {
			t.Fatalf("probe %d of a reachable store: %v", i, err)
		}
		if prober.bucket != bucket {
			t.Fatal("the probe opened a new client for an unchanged backend")
		}
	}
	_ = bucket.Close()
	if err := prober.probe(context.Background(), backend); err == nil {
		t.Fatal("a closed client probed as reachable")
	}
	if prober.bucket != nil {
		t.Fatal("a failed client was kept for the next probe")
	}
}

func TestArchiveHoldWaitEndsWithItsRunAndOnlyAppliesToKEDAFleets(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "apex-cert")
	runner, _, _ := newAdoptionTestRunner(t)
	limit := kubeops.StatefulSetAutoscalingLimit{Namespace: "apexload", Workload: "apexload-generator", WorkloadUID: "sts-uid", MaximumReplicas: 4, ObservedAt: time.Now().UTC()}
	runner.setCachedGeneratorInventory([]GeneratorInventoryEntry{
		{Target: "gen-0:9090", PodPlacement: &GeneratorPodPlacement{Name: "apexload-generator-0", Namespace: "apexload", UID: "pod-0", Ready: true, scaleLimit: limit}},
		{Target: "static:9090"},
	}, time.Now())
	var refreshes atomic.Int32
	runner.refreshGeneratorInventoryFn = func(context.Context) { refreshes.Add(1) }

	// Not KEDA-owned: a target without placement may be a static generator; refuse at once.
	t.Setenv(generatorAutoscalingOwnerEnvVar, "")
	if _, err := runner.settledArchiveReplicaHoldForTargets(context.Background(), nil, []string{"gen-0:9090", "static:9090"}); err == nil || refreshes.Load() != 0 {
		t.Fatalf("mixed fleet: err %v after %d refreshes, want an immediate refusal", err, refreshes.Load())
	}

	// KEDA-owned: the wait ends when the run's context does.
	t.Setenv(generatorAutoscalingOwnerEnvVar, "keda")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	started := time.Now()
	if _, err := runner.settledArchiveReplicaHoldForTargets(ctx, nil, []string{"gen-0:9090", "static:9090"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait: err %v, want context.Canceled", err)
	}
	if waited := time.Since(started); waited > 3*time.Second {
		t.Fatalf("cancelled wait took %v", waited)
	}
}

func TestJoinedNotLeaderRefusalsCloseTheConnection(t *testing.T) {
	cases := []struct {
		name  string
		cause error
		plain bool
	}{
		{"nil", nil, true},
		{"sentinel", errNotExecutionLeader, true},
		{"joined sentinels", errors.Join(errNotExecutionLeader, errNotExecutionLeader), true},
		{"wrapped with detail", fmt.Errorf("%w: execution epoch expired", errNotExecutionLeader), false},
		{"joined with detail", errors.Join(errNotExecutionLeader, errors.New("execution epoch expired")), false},
	}
	for _, tc := range cases {
		if got := plainNotExecutionLeaderCause(tc.cause); got != tc.plain {
			t.Fatalf("%s: plain = %v, want %v", tc.name, got, tc.plain)
		}
		rec := httptest.NewRecorder()
		writeNotExecutionLeader(rec, "", tc.cause)
		if closed := rec.Header().Get("Connection") == "close"; closed != tc.plain {
			t.Fatalf("%s: Connection %q, want close=%v", tc.name, rec.Header().Get("Connection"), tc.plain)
		}
	}
}

func TestRecoveringLeaseHolderKeepsReadinessConnection(t *testing.T) {
	runner, _, leadership := newAdoptionTestRunner(t)
	leadership.reconciling.Store(true)
	server := &Server{runner: runner, leadership: leadership, haExecution: true}
	server.executionRecovery.begin(time.Now())
	rec := httptest.NewRecorder()
	server.handleExecutionReadiness(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Connection") != "" {
		t.Fatalf("recovering holder readiness: code %d Connection %q, want 503 without close", rec.Code, rec.Header().Get("Connection"))
	}
}

func TestArchiveHoldWaitStopsOnAFailedAutoscalerRead(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "apex-cert")
	t.Setenv(generatorAutoscalingOwnerEnvVar, "keda")
	runner, _, _ := newAdoptionTestRunner(t)
	// No entry carries autoscaler proof, and every read fails the same way.
	runner.setCachedGeneratorInventory([]GeneratorInventoryEntry{{Target: "gen-0:9090", PodPlacement: &GeneratorPodPlacement{Name: "apexload-generator-0", Namespace: "apexload", UID: "pod-0", Ready: true}}}, time.Now())
	var refreshes atomic.Int32
	// The stub honours ctx as the real refresh does: an ended ctx returns at
	// once without refreshing.
	runner.refreshGeneratorInventoryFn = func(ctx context.Context) {
		if ctx.Err() == nil {
			refreshes.Add(1)
		}
	}
	runner.scaleLimitReadErrFn = func() error { return errors.New("horizontalpodautoscalers is forbidden") }
	started := time.Now()
	_, err := runner.settledArchiveReplicaHoldForTargets(context.Background(), nil, []string{"gen-0:9090"})
	if err == nil || !strings.Contains(err.Error(), "autoscaler read failed") || refreshes.Load() != archivePlacementPersistentReadFailures || time.Since(started) > 10*time.Second {
		t.Fatalf("err %v after %d refreshes in %v, want the read failure after %d refreshes", err, refreshes.Load(), time.Since(started), archivePlacementPersistentReadFailures)
	}

	// A read failure that changes (KEDA recreating its HPA) keeps waiting.
	refreshes.Store(0)
	var reads atomic.Int32
	runner.scaleLimitReadErrFn = func() error { return fmt.Errorf("transient %d", reads.Add(1)) }
	deadline := time.Now().Add(3 * time.Second)
	_, err = runner.settledArchiveReplicaHoldForTargets(context.Background(), &deadline, []string{"gen-0:9090"})
	var pending archivePlacementPendingError
	if !errors.As(err, &pending) || refreshes.Load() < 3 {
		t.Fatalf("changing read failure: err %v after %d refreshes, want the pending refusal at the deadline", err, refreshes.Load())
	}

	// A shared budget already spent still gets one complete refresh, then the
	// pending refusal at once; a nil budget starts and is stored at the wait.
	runner.scaleLimitReadErrFn = nil
	refreshes.Store(0)
	spent := time.Now().Add(-time.Second)
	started = time.Now()
	_, err = runner.settledArchiveReplicaHoldForTargets(context.Background(), &spent, []string{"gen-0:9090"})
	if !errors.As(err, &pending) || refreshes.Load() != 1 || time.Since(started) > 5*time.Second {
		t.Fatalf("spent budget: err %v after %d refreshes in %v, want one refresh then the pending refusal", err, refreshes.Load(), time.Since(started))
	}
	var shared time.Time
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, _ = runner.settledArchiveReplicaHoldForTargets(ctx, &shared, []string{"gen-0:9090"})
	if shared.IsZero() || time.Until(shared) < archivePlacementSettleTimeout-5*time.Second {
		t.Fatalf("shared budget = %v, want it started at the first wait", shared)
	}
}

func TestScaleLimitProbePanicReleasesWaiters(t *testing.T) {
	server := &Server{}
	wait := make(chan struct{})
	server.kubeScaleLimitCache.inFlight = wait
	func() {
		defer func() { _ = recover() }()
		server.probeGeneratorScaleLimit(context.Background(), panickingScaleLimitReader{}, "apexload", "apexload-generator", wait)
	}()
	select {
	case <-wait:
	default:
		t.Fatal("a panicking probe left its waiters blocked")
	}
	if server.kubeScaleLimitCache.inFlight != nil {
		t.Fatal("a panicking probe left the cache in flight")
	}
}

type panickingScaleLimitReader struct{}

func (panickingScaleLimitReader) StatefulSetAutoscalingLimit(context.Context, string, string) (kubeops.StatefulSetAutoscalingLimit, error) {
	panic("reader bug")
}

func TestScaleLimitCacheReportsAFailedRead(t *testing.T) {
	server := &Server{}
	if err := server.cachedGeneratorScaleLimitError(); err != nil {
		t.Fatalf("empty cache error = %v", err)
	}
	ns, name := server.generatorScaleLimitKey()
	server.kubeScaleLimitCache = generatorScaleLimitCache{namespace: ns, workload: name, err: errors.New("boom"), expiresAt: time.Now().Add(time.Minute)}
	if err := server.cachedGeneratorScaleLimitError(); err == nil {
		t.Fatal("live failed read not reported")
	}
	server.kubeScaleLimitCache.workload = "another-slot-generator"
	if err := server.cachedGeneratorScaleLimitError(); err != nil {
		t.Fatalf("another workload's failed read reported: %v", err)
	}
	server.kubeScaleLimitCache.workload = name
	server.kubeScaleLimitCache.expiresAt = time.Now().Add(-time.Second)
	if err := server.cachedGeneratorScaleLimitError(); err != nil {
		t.Fatalf("expired failed read reported: %v", err)
	}
}

func TestAdoptedStopMessageDropsAnEarlierBareMarker(t *testing.T) {
	stopErr := errors.New("controller execution ownership was interrupted before the run completed")
	for _, finish := range []string{"", "controller failover: pending FAILED cleanup proof:", "controller failover: pending FAILED cleanup proof: "} {
		got := adoptedRunStopUncertaintyMessage(&adoptedRunResume{finishStatus: "FAILED", finishMessage: finish}, stopErr)
		want := "controller failover: pending FAILED cleanup proof: " + stopErr.Error()
		if got != want {
			t.Fatalf("finish %q: message %q, want %q", finish, got, want)
		}
	}
	got := adoptedRunStopUncertaintyMessage(&adoptedRunResume{finishStatus: "FAILED", finishMessage: "controller failover: pending FAILED cleanup proof: generator gen-1 lost"}, stopErr)
	if want := "controller failover: pending FAILED cleanup proof: generator gen-1 lost; " + stopErr.Error(); got != want {
		t.Fatalf("message %q, want %q", got, want)
	}
}
