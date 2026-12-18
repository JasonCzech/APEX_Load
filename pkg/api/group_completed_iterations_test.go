package api

import (
	"math"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A local run's groups carry their completed iterations; a group the engine
// does not count leaves the field out rather than reporting zero.
func TestLocalLiveGroupsCarryCompletedIterations(t *testing.T) {
	live := buildLiveMetricsFromSnapshot(engine.MetricsSnapshot{ByGroup: map[string]*engine.GroupMetrics{
		"checkout": {Name: "checkout", CompletedIterations: 12, CompletedIterationsReported: true},
		"browse":   {Name: "browse"},
	}}, nil)
	if got := live.GroupMetrics["checkout"].CompletedIterations; got == nil || *got != 12 {
		t.Fatalf("checkout iterations = %v, want 12", got)
	}
	if got := live.GroupMetrics["browse"].CompletedIterations; got != nil {
		t.Fatalf("browse iterations = %d, want not reported", *got)
	}
}

// Across generators a group's completed iterations are the sum of each
// generator's running total; one generator that does not count them leaves
// the group's count unknown rather than short.
func TestDistributedLiveGroupsSumCompletedIterations(t *testing.T) {
	combined, tps, groups := aggregateDistributedMetricsBatches("run", map[string]generatorrpc.MetricsBatch{
		"gen-a": {Groups: []generatorrpc.GroupMetric{
			{Name: "checkout", ActiveVUsers: 2, CompletedIterations: ptr(int64(5))},
			{Name: "browse", ActiveVUsers: 1, CompletedIterations: ptr(int64(2))},
		}},
		"gen-b": {Groups: []generatorrpc.GroupMetric{
			{Name: "checkout", ActiveVUsers: 2, CompletedIterations: ptr(int64(4))},
			{Name: "browse", ActiveVUsers: 1},
		}},
	})
	live := buildLiveMetricsFromDistributedBatch(&ManagedTest{}, combined, tps, groups)
	if got := live.GroupMetrics["checkout"].CompletedIterations; got == nil || *got != 9 {
		t.Fatalf("checkout iterations = %v, want 9", got)
	}
	if got := live.GroupMetrics["browse"].CompletedIterations; got != nil {
		t.Fatalf("browse iterations = %d, want unknown", *got)
	}
}

// A terminal batch rebuilt without its counters keeps each group's last
// reported iterations, and never overwrites ones it reports.
func TestTerminalBatchCarriesGroupCompletedIterations(t *testing.T) {
	groups := []generatorrpc.GroupMetric{{Name: "checkout"}, {Name: "browse", CompletedIterations: ptr(int64(9))}, {Name: "search"}}
	prior := []generatorrpc.GroupMetric{{Name: "checkout", CompletedIterations: ptr(int64(5))}, {Name: "browse", CompletedIterations: ptr(int64(7))}}
	carried := carryGroupCompletedIterations(groups, prior)
	if carried[0].CompletedIterations == nil || *carried[0].CompletedIterations != 5 || *carried[1].CompletedIterations != 9 || carried[2].CompletedIterations != nil {
		t.Fatalf("carried = %+v, want checkout 5, browse 9, search unknown", carried)
	}
	if groups[0].CompletedIterations != nil {
		t.Fatal("the terminal batch's own groups were modified")
	}
}

// A generator's terminal batch rebuilt without its counters keeps the
// groups' iterations its previous batch reported.
func TestStoredTerminalBatchKeepsGroupCompletedIterations(t *testing.T) {
	runner, testRun, backend := newDistributedThresholdTestRunner(t)
	running := distributedP99Batch(testRun.ID, 1000, 100)
	running.BatchSequence = 1
	running.Groups = []generatorrpc.GroupMetric{{Name: "shop", ActiveVUsers: 1, CompletedIterations: ptr(int64(5))}}
	if !backend.storeRemoteMetricsBatchOnly(runner, testRun, "generator-a", running) {
		t.Fatal("running batch rejected")
	}
	terminal := distributedP99Batch(testRun.ID, 2000, 100)
	terminal.BatchSequence = 2
	terminal.LifecycleState = "COMPLETE"
	terminal.Groups = []generatorrpc.GroupMetric{{Name: "shop"}}
	if !backend.storeRemoteMetricsBatchOnly(runner, testRun, "generator-a", terminal) {
		t.Fatal("terminal batch rejected")
	}
	stored := testRun.remoteMetricsBatchesByTarget["generator-a"]
	if len(stored.Groups) != 1 || stored.Groups[0].CompletedIterations == nil || *stored.Groups[0].CompletedIterations != 5 {
		t.Fatalf("stored terminal groups = %+v, want shop with 5 iterations", stored.Groups)
	}
}

// Streamed terminal batches go directly through applyRemoteMetricsBatchWithFreshness
// (bypassing storeRemoteMetricsBatchOnly) and metricsBatchForState populates named
// Groups with nil CompletedIterations/Metrics/Requests. Verify multi-shard live
// aggregation preserves CompletedIterations, group Metrics/Transactions, Requests,
// and TransactionMetrics across both shards when one shard sends a metricsBatchForState
// COMPLETE batch.
func TestApplyRemoteMetricsBatchStateTerminalPreservesNamedGroupTelemetryAcrossShards(t *testing.T) {
	tr := NewTestRunner(1, NewHub(), nil)
	b := &distributedExecutionBackend{}
	test := &ManagedTest{
		ID:     "t-state-terminal-groups",
		Status: "RUNNING",
		Groups: []TestGroup{{Name: "shop", VUsers: 4}},
		distributedTestRuntime: distributedTestRuntime{
			remoteClientsByTarget: map[string]generatorClient{"gen-a": nil, "gen-b": nil},
		},
	}

	runBatch := func(genID string, seq uint64, iters int64, txCount int64, reqs int64) generatorrpc.MetricsBatch {
		agg := generatorrpc.MetricAggregate{
			Name:  "Checkout",
			Count: txCount,
			AvgMs: 12,
			P95Ms: 20,
			P99Ms: 25,
			TPS:   float64(txCount),
		}
		grpAgg := agg
		grpAgg.Name = "shop"
		return generatorrpc.MetricsBatch{
			TestID:                   test.ID,
			GeneratorID:              genID,
			LifecycleState:           "RUNNING",
			BatchSequence:            seq,
			TimestampUnixMs:          1000,
			WindowMs:                 1000,
			Stats:                    generatorrpc.GeneratorStats{ActiveVUsers: 2},
			FleetMetrics:             &agg,
			TransactionMetrics:       []generatorrpc.MetricAggregate{agg},
			RequestCountsVersion:     generatorrpc.CurrentRequestCountsVersion,
			GroupTransactionsVersion: generatorrpc.CurrentGroupTransactionsVersion,
			Groups: []generatorrpc.GroupMetric{{
				Name:                "shop",
				ActiveVUsers:        2,
				CompletedIterations: ptr(iters),
				Metrics:             &grpAgg,
				Requests:            reqs,
				RequestErrors:       1,
				TransactionMetrics:  []generatorrpc.MetricAggregate{agg},
			}},
		}
	}

	b.applyRemoteMetricsBatch(tr, test, "gen-a", runBatch("gen-a", 1, 7, 14, 28))
	liveBefore, _, _ := b.applyRemoteMetricsBatch(tr, test, "gen-b", runBatch("gen-b", 1, 5, 10, 20))
	if liveBefore == nil || liveBefore.GroupMetrics["shop"] == nil ||
		liveBefore.GroupMetrics["shop"].CompletedIterations == nil || *liveBefore.GroupMetrics["shop"].CompletedIterations != 12 {
		t.Fatalf("running multi-shard GroupMetrics[shop] = %+v, want CompletedIterations=12", liveBefore.GroupMetrics["shop"])
	}

	// gen-a emits a counterless metricsBatchForState COMPLETE batch with named Groups:
	// CompletedIterations == nil, Metrics == nil, Requests == 0, TransactionMetrics == nil.
	stateTerminalA := generatorrpc.MetricsBatch{
		TestID:          test.ID,
		GeneratorID:     "gen-a",
		LifecycleState:  "COMPLETE",
		BatchSequence:   2,
		TimestampUnixMs: 2000,
		WindowMs:        0,
		Stats:           generatorrpc.GeneratorStats{ActiveVUsers: 0},
		Groups: []generatorrpc.GroupMetric{{
			Name:         "shop",
			ActiveVUsers: 0,
		}},
	}
	liveMid, finalMid, _ := b.applyRemoteMetricsBatch(tr, test, "gen-a", stateTerminalA)
	if finalMid != "" {
		t.Fatalf("partial fleet completion finalStatus = %q, want empty while gen-b still running", finalMid)
	}
	shopMid := liveMid.GroupMetrics["shop"]
	if shopMid == nil || shopMid.CompletedIterations == nil || *shopMid.CompletedIterations != 12 {
		t.Fatalf("after gen-a state-only COMPLETE, CompletedIterations = %v, want 12 (7+5)", shopMid)
	}
	if shopMid.Transactions != 24 || shopMid.Requests != 48 || shopMid.RequestErrors != 2 {
		t.Fatalf("after gen-a state-only COMPLETE, GroupMetrics[shop] = %+v, want Transactions=24 Requests=48 RequestErrors=2", shopMid)
	}

	// gen-b also finishes with a counterless metricsBatchForState COMPLETE batch.
	stateTerminalB := stateTerminalA
	stateTerminalB.GeneratorID = "gen-b"
	liveFinal, finalStatus, _ := b.applyRemoteMetricsBatch(tr, test, "gen-b", stateTerminalB)
	if finalStatus != "COMPLETE" {
		t.Fatalf("finalStatus = %q, want COMPLETE", finalStatus)
	}
	shopFinal := liveFinal.GroupMetrics["shop"]
	if shopFinal == nil || shopFinal.CompletedIterations == nil || *shopFinal.CompletedIterations != 12 {
		t.Fatalf("final GroupMetrics[shop].CompletedIterations = %v, want 12", shopFinal)
	}
	if shopFinal.Transactions != 24 || shopFinal.Requests != 48 || shopFinal.RequestErrors != 2 {
		t.Fatalf("final GroupMetrics[shop] = %+v, want Transactions=24 Requests=48 RequestErrors=2", shopFinal)
	}
}

func TestWindowlessTerminalPreservesQualifiedTelemetryAndSideChannelsAndSkipsActionOnlyDrain(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	makeRunningBatch := func(testID, genID string) generatorrpc.MetricsBatch {
		agg := generatorrpc.MetricAggregate{
			Name:  "Checkout",
			Count: 10,
			AvgMs: 15,
			P95Ms: 25,
			P99Ms: 30,
			TPS:   10,
		}
		grpAgg := agg
		grpAgg.Name = "shop"
		age := int64(10)
		position := protocol.MessagingProgressPosition{
			Sequence:         "9007199254740993",
			ProviderOffset:   "2:-1:-1",
			State:            "observed",
			ObservedAt:       now,
			ReceivedAt:       now,
			ObservationAgeMs: &age,
		}
		return generatorrpc.MetricsBatch{
			TestID:                   testID,
			GeneratorID:              genID,
			SourceEpoch:              "ep-" + genID,
			LifecycleState:           "RUNNING",
			BatchSequence:            1,
			TimestampUnixMs:          now.UnixMilli(),
			WindowMs:                 1000,
			Stats:                    generatorrpc.GeneratorStats{ActiveVUsers: 2, CompletedIterations: 7},
			FleetMetrics:             &agg,
			TransactionMetrics:       []generatorrpc.MetricAggregate{agg},
			RequestCountsVersion:     generatorrpc.CurrentRequestCountsVersion,
			GroupTransactionsVersion: generatorrpc.CurrentGroupTransactionsVersion,
			CollectionWindows: []generatorrpc.MetricsCollectionWindow{{
				Group: "shop",
				Start: now.Add(-time.Second),
				End:   now,
			}},
			CollectionWindowsComplete: true,
			Browser: &generatorrpc.BrowserMetrics{
				Samples:       3,
				DocumentLoads: 3,
				AvgLCPMs:      210,
			},
			BrowserDocuments: &protocol.BrowserDocumentSummary{
				Version:             protocol.BrowserEvidenceVersion,
				DroppedObservations: 2,
			},
			BrowserDocumentsVersion: protocol.BrowserEvidenceVersion,
			MessagingProgress: &protocol.MessagingProgressSnapshot{
				Version:    protocol.MessagingProgressVersion,
				Lifecycle:  "running",
				CapturedAt: now,
				Rows: []protocol.MessagingProgressRow{{
					Group:                  "shop",
					Protocol:               "eventhubs",
					Mode:                   "processor",
					SourceID:               "orders",
					Source:                 "<hub>",
					Subscription:           "consumer",
					SessionID:              "session",
					Partition:              "0",
					Generation:             "1",
					Revision:               "1",
					CaptureRevision:        "1",
					CapturedAt:             now,
					UpdatedAt:              now,
					ExpectedPartitions:     1,
					InventoryComplete:      true,
					Ownership:              "owned",
					OwnershipVerifiedAt:    now,
					OwnershipVerifiedAgeMs: &age,
					Acquired:               1,
					Delivered:              1,
					DeliveredPosition:      position,
					CheckpointPosition:     position,
					TailPosition:           position,
					Checkpoint: protocol.MessagingCheckpointProgress{
						Duration: protocol.MessagingDurationSummary{
							Metric:     "checkpoint",
							Population: "checkpoint_operation",
						},
					},
				}},
			},
			MessagingProgressVersion: protocol.MessagingProgressVersion,
			Telemetry: &generatorrpc.MetricsTelemetry{
				DroppedResults:                       3,
				SheddedArrivals:                      4,
				DroppedSubscriberBatches:             2,
				TestDroppedSubscriberBatches:         2,
				TestDroppedSubscriberBatchesReported: true,
				CollectedAtUnixMs:                    now.Add(-20 * time.Millisecond).UnixMilli(),
				PublishedAtUnixMs:                    now.Add(-15 * time.Millisecond).UnixMilli(),
				GeneratorProcessingLagMs:             5,
				CollectionSequence:                   1,
			},
			Groups: []generatorrpc.GroupMetric{{
				Name:                "shop",
				ActiveVUsers:        2,
				CompletedIterations: ptr(int64(7)),
				Metrics:             &grpAgg,
				Requests:            20,
				RequestErrors:       1,
				TransactionMetrics:  []generatorrpc.MetricAggregate{agg},
			}},
		}
	}

	// 1. Both immediate applyRemoteMetricsBatch and delayed storeRemoteMetricsBatchOnly
	// preserve qualified Telemetry drop counters/availability, BrowserDocuments,
	// MessagingProgress, and CollectionWindows across qualifyRemoteMetricsReceipt,
	// without double-sampling generator_processing stage latency.
	for _, storePath := range []bool{false, true} {
		tr := NewTestRunner(1, NewHub(), nil)
		b := &distributedExecutionBackend{}
		test := &ManagedTest{
			ID:     "t-r23-windowless-tel",
			Status: "RUNNING",
			Groups: []TestGroup{{Name: "shop", VUsers: 2}},
			distributedTestRuntime: distributedTestRuntime{
				remoteClientsByTarget: map[string]generatorClient{"gen-a": nil},
			},
		}
		running := makeRunningBatch(test.ID, "gen-a")
		qualifyRemoteMetricsReceipt(tr, test, "gen-a", &running, now)
		if storePath {
			if !b.storeRemoteMetricsBatchOnly(tr, test, "gen-a", running) {
				t.Fatal("store running batch failed")
			}
		} else {
			b.applyRemoteMetricsBatch(tr, test, "gen-a", running)
		}

		stateTerminal := generatorrpc.MetricsBatch{
			TestID:          test.ID,
			GeneratorID:     "gen-a",
			SourceEpoch:     "ep-gen-a",
			LifecycleState:  "COMPLETE",
			BatchSequence:   2,
			TimestampUnixMs: now.Add(time.Second).UnixMilli(),
			Groups: []generatorrpc.GroupMetric{{
				Name:         "shop",
				ActiveVUsers: 0,
				Completed:    true,
			}},
		}
		qualifyRemoteMetricsReceipt(tr, test, "gen-a", &stateTerminal, now.Add(time.Second))
		if stateTerminal.Telemetry == nil || !stateTerminal.Telemetry.DroppedResultsUnavailable {
			t.Fatalf("precondition: qualifyRemoteMetricsReceipt should mark state-only telemetry DroppedResultsUnavailable, got %+v", stateTerminal.Telemetry)
		}

		var liveFinal *LiveMetrics
		if storePath {
			if !b.storeRemoteMetricsBatchOnly(tr, test, "gen-a", stateTerminal) {
				t.Fatal("store terminal batch failed")
			}
			tr.mu.RLock()
			stored := test.remoteMetricsBatchesByTarget["gen-a"]
			batches := map[string]generatorrpc.MetricsBatch{"gen-a": stored}
			tr.mu.RUnlock()
			if len(stored.CollectionWindows) != 1 || !stored.CollectionWindowsComplete {
				t.Fatalf("stored terminal CollectionWindows = %+v (complete=%v), want 1 window", stored.CollectionWindows, stored.CollectionWindowsComplete)
			}
			agg, fleetTPS, groupTPS := aggregateDistributedMetricsBatches(test.ID, batches)
			tr.mu.Lock()
			liveFinal = buildLiveMetricsFromDistributedBatch(test, agg, fleetTPS, groupTPS)
			tr.mu.Unlock()
		} else {
			liveFinal, _, _ = b.applyRemoteMetricsBatch(tr, test, "gen-a", stateTerminal)
			tr.mu.RLock()
			stored := test.remoteMetricsBatchesByTarget["gen-a"]
			tr.mu.RUnlock()
			if len(stored.CollectionWindows) != 1 || !stored.CollectionWindowsComplete {
				t.Fatalf("applied terminal CollectionWindows = %+v (complete=%v), want 1 window", stored.CollectionWindows, stored.CollectionWindowsComplete)
			}
		}

		if liveFinal == nil || liveFinal.Telemetry == nil || !liveFinal.Telemetry.DroppedResultsAvailable ||
			liveFinal.Telemetry.DroppedResults != 3 || liveFinal.Telemetry.SheddedArrivals != 4 || liveFinal.Telemetry.DroppedSubscriberBatches != 2 {
			t.Fatalf("storePath=%v liveFinal.Telemetry = %+v, want DroppedResultsAvailable=true DroppedResults=3 SheddedArrivals=4 DroppedSubscriberBatches=2", storePath, liveFinal.Telemetry)
		}
		if liveFinal.BrowserDocuments == nil || liveFinal.BrowserDocuments.DroppedObservations != 2 {
			t.Fatalf("storePath=%v liveFinal.BrowserDocuments = %+v, want DroppedObservations=2", storePath, liveFinal.BrowserDocuments)
		}
		if liveFinal.MessagingProgress == nil || len(liveFinal.MessagingProgress.Rows) != 1 {
			t.Fatalf("storePath=%v liveFinal.MessagingProgress = %+v, want 1 row", storePath, liveFinal.MessagingProgress)
		}
		tr.mu.RLock()
		stages := test.telemetryStages.snapshot()
		tr.mu.RUnlock()
		for _, dist := range stages {
			if dist.Stage == telemetryStageGeneratorProcessing && dist.Samples != 1 {
				t.Fatalf("storePath=%v generator_processing samples = %d, want 1 (must not double-sample carried telemetry)", storePath, dist.Samples)
			}
		}
	}

	// 2. An active action/request-only final drain (!windowless) must NOT splice
	// stale FleetMetrics/TransactionMetrics/Group.Metrics from the prior window
	// onto the new action-only final window, while still preserving cumulative
	// CompletedIterations.
	trDrain := NewTestRunner(1, NewHub(), nil)
	bDrain := &distributedExecutionBackend{}
	testDrain := &ManagedTest{
		ID:     "t-r23-action-drain",
		Status: "RUNNING",
		Groups: []TestGroup{{Name: "shop", VUsers: 2}},
		distributedTestRuntime: distributedTestRuntime{
			remoteClientsByTarget: map[string]generatorClient{"gen-a": nil},
		},
	}
	running := makeRunningBatch(testDrain.ID, "gen-a")
	bDrain.applyRemoteMetricsBatch(trDrain, testDrain, "gen-a", running)

	actionOnlyTerminal := generatorrpc.MetricsBatch{
		TestID:               testDrain.ID,
		GeneratorID:          "gen-a",
		SourceEpoch:          "ep-gen-a",
		LifecycleState:       "COMPLETE",
		BatchSequence:        2,
		TimestampUnixMs:      now.Add(time.Second).UnixMilli(),
		WindowMs:             1000,
		ActionMetricsVersion: 3,
		RequestCountsVersion: generatorrpc.CurrentRequestCountsVersion,
		ActionMetrics: []generatorrpc.MetricAggregate{{
			Name:  "GET /health",
			Count: 2,
			AvgMs: 4,
			TPS:   2,
		}},
		Groups: []generatorrpc.GroupMetric{{
			Name:         "shop",
			ActiveVUsers: 0,
			Requests:     2,
			Completed:    true,
		}},
	}
	liveDrain, _, _ := bDrain.applyRemoteMetricsBatch(trDrain, testDrain, "gen-a", actionOnlyTerminal)
	if liveDrain.Requests != 2 || liveDrain.GroupMetrics["shop"].Requests != 2 {
		t.Fatalf("action-only final drain Requests = %d (group=%d), want 2", liveDrain.Requests, liveDrain.GroupMetrics["shop"].Requests)
	}
	if liveDrain.TPS != 0 || liveDrain.GroupMetrics["shop"].TPS != 0 || len(liveDrain.Transactions) != 0 {
		t.Fatalf("action-only final drain spliced stale transactions onto new window: fleetTPS=%v groupTPS=%v txs=%+v", liveDrain.TPS, liveDrain.GroupMetrics["shop"].TPS, liveDrain.Transactions)
	}
	if got := liveDrain.GroupMetrics["shop"].CompletedIterations; got == nil || *got != 7 {
		t.Fatalf("action-only final drain lost cumulative CompletedIterations = %v, want 7", got)
	}

	// 3. A genuine quiet final collection window (CollectionWindows populated,
	// fresh CollectionSequence=2 with DroppedResultsUnavailable=false, and zero
	// SLAEligible/SLAMissed) must NOT be misclassified as windowless and must NOT
	// splice prior FleetMetrics/Transactions/Group.Metrics/Requests onto Window 2,
	// while still carrying cumulative CompletedIterations and side-channels.
	trQuiet := NewTestRunner(1, NewHub(), nil)
	bQuiet := &distributedExecutionBackend{}
	testQuiet := &ManagedTest{
		ID:     "t-r24-quiet-final-window",
		Status: "RUNNING",
		Groups: []TestGroup{{Name: "shop", VUsers: 2}},
		distributedTestRuntime: distributedTestRuntime{
			remoteClientsByTarget: map[string]generatorClient{"gen-a": nil},
		},
	}
	runningQuiet := makeRunningBatch(testQuiet.ID, "gen-a")
	runningQuiet.TransactionSLACountsVersion = generatorrpc.CurrentTransactionSLACountsVersion
	runningQuiet.SLAEligible = ptr(int64(10))
	runningQuiet.SLAMissed = ptr(int64(1))
	bQuiet.applyRemoteMetricsBatch(trQuiet, testQuiet, "gen-a", runningQuiet)

	zeroSLA := int64(0)
	quietFinalWindow := generatorrpc.MetricsBatch{
		TestID:                      testQuiet.ID,
		GeneratorID:                 "gen-a",
		SourceEpoch:                 "ep-gen-a",
		LifecycleState:              "COMPLETE",
		BatchSequence:               2,
		TimestampUnixMs:             now.Add(time.Second).UnixMilli(),
		WindowMs:                    1000,
		RequestCountsVersion:        generatorrpc.CurrentRequestCountsVersion,
		GroupTransactionsVersion:    generatorrpc.CurrentGroupTransactionsVersion,
		TransactionSLACountsVersion: generatorrpc.CurrentTransactionSLACountsVersion,
		SLAEligible:                 &zeroSLA,
		SLAMissed:                   &zeroSLA,
		CollectionWindows: []generatorrpc.MetricsCollectionWindow{{
			Group: "shop",
			Start: now,
			End:   now.Add(time.Second),
		}},
		CollectionWindowsComplete: true,
		Telemetry: &generatorrpc.MetricsTelemetry{
			DroppedResults:                       3,
			SheddedArrivals:                      4,
			DroppedSubscriberBatches:             2,
			TestDroppedSubscriberBatches:         2,
			TestDroppedSubscriberBatchesReported: true,
			CollectedAtUnixMs:                    now.Add(980 * time.Millisecond).UnixMilli(),
			PublishedAtUnixMs:                    now.Add(985 * time.Millisecond).UnixMilli(),
			GeneratorProcessingLagMs:             5,
			CollectionSequence:                   2,
		},
		Groups: []generatorrpc.GroupMetric{{
			Name:         "shop",
			ActiveVUsers: 0,
			Completed:    true,
		}},
	}
	liveQuiet, _, _ := bQuiet.applyRemoteMetricsBatch(trQuiet, testQuiet, "gen-a", quietFinalWindow)
	if liveQuiet.TotalTx != 0 || liveQuiet.TPS != 0 || liveQuiet.Requests != 0 {
		t.Fatalf("quiet final collection spliced stale window aggregates: TotalTx=%d TPS=%v Requests=%d, want 0/0/0", liveQuiet.TotalTx, liveQuiet.TPS, liveQuiet.Requests)
	}
	if liveQuiet.SLAEligible == nil || *liveQuiet.SLAEligible != 0 || liveQuiet.SLAMissed == nil || *liveQuiet.SLAMissed != 0 {
		t.Fatalf("quiet final collection SLA = (%v, %v), want 0/0", liveQuiet.SLAEligible, liveQuiet.SLAMissed)
	}
	if got := liveQuiet.GroupMetrics["shop"].CompletedIterations; got == nil || *got != 7 {
		t.Fatalf("quiet final collection lost cumulative CompletedIterations = %v, want 7", got)
	}
	if liveQuiet.BrowserDocuments == nil || liveQuiet.BrowserDocuments.DroppedObservations != 2 {
		t.Fatalf("quiet final collection lost cumulative BrowserDocuments = %+v", liveQuiet.BrowserDocuments)
	}
	if liveQuiet.MessagingProgress == nil || len(liveQuiet.MessagingProgress.Rows) != 1 {
		t.Fatalf("quiet final collection lost cumulative MessagingProgress = %+v", liveQuiet.MessagingProgress)
	}
}

func TestCoalescedStoredCompletedGroupRetiresShardAcrossMultiGeneratorPublication(t *testing.T) {
	tr := NewTestRunner(1, NewHub(), nil)
	b := &distributedExecutionBackend{}
	target100, max20 := 100.0, 20
	test := &ManagedTest{
		ID:           "t-r25-coalesced-group-retire",
		Status:       "RUNNING",
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{TargetAverageTPS: &target100, MaxVUsers: &max20},
		TotalVUsers:  16,
		Groups: []TestGroup{
			{Name: "group-a", VUsers: 8},
			{Name: "group-b", VUsers: 8},
		},
		distributedTestRuntime: distributedTestRuntime{
			remoteClientsByTarget: map[string]generatorClient{"gen-1": nil, "gen-2": nil},
			remoteGroupShards: map[string][]GeneratorShardSummary{
				"group-a": {{Group: "group-a", Target: "gen-1", VUsers: 4}, {Group: "group-a", Target: "gen-2", VUsers: 4}},
				"group-b": {{Group: "group-b", Target: "gen-1", VUsers: 4}, {Group: "group-b", Target: "gen-2", VUsers: 4}},
			},
		},
	}
	tr.tests[test.ID] = test

	// gen-1 finishes group-a early while group-b keeps running, and its batch is
	// only stored (coalesced behind gen-2's upcoming tick).
	gen1Stored := generatorrpc.MetricsBatch{
		TestID:          test.ID,
		GeneratorID:     "gen-1",
		SourceEpoch:     "ep-gen-1",
		LifecycleState:  "RUNNING",
		BatchSequence:   1,
		TimestampUnixMs: 1000,
		WindowMs:        1000,
		Groups: []generatorrpc.GroupMetric{
			{Name: "group-a", ActiveVUsers: 0, Completed: true, CompletedIterations: ptr(int64(10))},
			{Name: "group-b", ActiveVUsers: 4, CompletedIterations: ptr(int64(4))},
		},
	}
	if !b.storeRemoteMetricsBatchOnly(tr, test, "gen-1", gen1Stored) {
		t.Fatal("storeRemoteMetricsBatchOnly(gen-1) rejected")
	}

	tr.mu.RLock()
	shardsAfterStore := append([]GeneratorShardSummary(nil), test.remoteGroupShards["group-a"]...)
	retiredGen1 := test.remoteRetiredGroupTargets["group-a\x00gen-1"]
	capSyncPending := test.remoteCapSyncPending
	groupAVUsers := test.Groups[0].VUsers
	tr.mu.RUnlock()
	if len(shardsAfterStore) != 1 || shardsAfterStore[0].Target != "gen-2" || !retiredGen1 {
		t.Fatalf("after coalesced storeRemoteMetricsBatchOnly, group-a shards=%+v retiredGen1=%v, want only gen-2 & retiredGen1=true", shardsAfterStore, retiredGen1)
	}
	if !capSyncPending || groupAVUsers != 4 {
		t.Fatalf("after coalesced storeRemoteMetricsBatchOnly, capSyncPending=%v groupAVUsers=%d, want true / 4", capSyncPending, groupAVUsers)
	}

	// Verify applyStoredRemoteMetricsBatch triggered by gen-2 also sweeps any
	// stored peer Completed group in remoteMetricsBatchesByTarget.
	gen2Batch := generatorrpc.MetricsBatch{
		TestID:          test.ID,
		GeneratorID:     "gen-2",
		SourceEpoch:     "ep-gen-2",
		LifecycleState:  "RUNNING",
		BatchSequence:   1,
		TimestampUnixMs: 1050,
		WindowMs:        1000,
		Groups: []generatorrpc.GroupMetric{
			{Name: "group-a", ActiveVUsers: 4, CompletedIterations: ptr(int64(6))},
			{Name: "group-b", ActiveVUsers: 4, CompletedIterations: ptr(int64(5))},
		},
	}
	if !b.storeRemoteMetricsBatchOnly(tr, test, "gen-2", gen2Batch) {
		t.Fatal("storeRemoteMetricsBatchOnly(gen-2) rejected")
	}
	// Simulate a pre-seeded unretired peer entry in remoteMetricsBatchesByTarget
	// when gen-2 publishes via applyStoredRemoteMetricsBatch.
	tr.mu.Lock()
	stored1 := test.remoteMetricsBatchesByTarget["gen-1"]
	stored1.Groups[1].Completed = true
	stored1.Groups[1].ActiveVUsers = 0
	test.remoteMetricsBatchesByTarget["gen-1"] = stored1
	tr.mu.Unlock()

	live, _, _, accepted, _ := b.applyStoredRemoteMetricsBatch(tr, test, "gen-2")
	if !accepted || live == nil {
		t.Fatalf("applyStoredRemoteMetricsBatch(gen-2) accepted=%v live=%v", accepted, live)
	}
	tr.mu.RLock()
	shardsBAfterPublish := append([]GeneratorShardSummary(nil), test.remoteGroupShards["group-b"]...)
	retiredBGen1 := test.remoteRetiredGroupTargets["group-b\x00gen-1"]
	tr.mu.RUnlock()
	if len(shardsBAfterPublish) != 1 || shardsBAfterPublish[0].Target != "gen-2" || !retiredBGen1 {
		t.Fatalf("after gen-2 applyStoredRemoteMetricsBatch, group-b shards=%+v retiredBGen1=%v, want only gen-2 & true", shardsBAfterPublish, retiredBGen1)
	}
}

func TestPartialFleetCompleteAndFinalizingRetireShardSyncsSurvivingGoalCaps(t *testing.T) {
	for _, tc := range []struct {
		name      string
		lifecycle string
	}{
		{name: "partial_fleet_complete", lifecycle: "COMPLETE"},
		{name: "finalizing_group_completed", lifecycle: generatorrpc.MetricsLifecycleFinalizing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := NewTestRunner(1, NewHub(), nil)
			b := &distributedExecutionBackend{timeout: time.Second}
			tr.setExecutionBackend(b)
			gen1, gen2 := &capRecordingClient{}, &capRecordingClient{}
			target100, max20 := 100.0, 20
			test := &ManagedTest{
				ID:           "t-r26-cap-resync-" + tc.name,
				Status:       "RUNNING",
				ScenarioMode: "goal_oriented",
				GoalConfig:   &GoalConfig{TargetAverageTPS: &target100, MaxVUsers: &max20},
				GoalTargets:  map[string]GoalTargetStatus{"group-a": {Group: "group-a", TargetTPS: 100}},
				TotalVUsers:  8,
				Groups:       []TestGroup{{Name: "group-a", VUsers: 8}},
				// Leave goalControl nil to exercise lazy initialization on early shard retirement.
				goalControl: nil,
				distributedTestRuntime: distributedTestRuntime{
					remoteClientsByTarget: map[string]generatorClient{"gen-1": gen1, "gen-2": gen2},
					remoteGroupShards: map[string][]GeneratorShardSummary{
						"group-a": {
							{Group: "group-a", Target: "gen-1", VUsers: 4},
							{Group: "group-a", Target: "gen-2", VUsers: 4},
						},
					},
					remoteThroughputCaps: map[string]float64{
						throughputCapKey("gen-1", "group-a"): 50,
						throughputCapKey("gen-2", "group-a"): 50,
					},
					remoteGroupCapTargets: map[string]float64{"group-a": 100},
				},
			}
			tr.tests[test.ID] = test

			if !b.storeRemoteMetricsBatchOnly(tr, test, "gen-2", generatorrpc.MetricsBatch{
				TestID:          test.ID,
				GeneratorID:     "gen-2",
				SourceEpoch:     "ep-gen-2",
				LifecycleState:  "RUNNING",
				BatchSequence:   1,
				TimestampUnixMs: 1000,
				WindowMs:        1000,
				Groups:          []generatorrpc.GroupMetric{{Name: "group-a", ActiveVUsers: 4, CompletedIterations: ptr(int64(5))}},
			}) {
				t.Fatal("storeRemoteMetricsBatchOnly(gen-2) rejected")
			}

			gen1Batch := generatorrpc.MetricsBatch{
				TestID:          test.ID,
				GeneratorID:     "gen-1",
				SourceEpoch:     "ep-gen-1",
				LifecycleState:  tc.lifecycle,
				BatchSequence:   2,
				TimestampUnixMs: 1100,
				WindowMs:        1000,
				Groups:          []generatorrpc.GroupMetric{{Name: "group-a", ActiveVUsers: 0, Completed: true, CompletedIterations: ptr(int64(10))}},
			}
			live, finalStatus, _, accepted, _ := b.applyRemoteMetricsBatchWithFreshness(tr, test, "gen-1", gen1Batch, false)
			if !accepted || live == nil || finalStatus != "" {
				t.Fatalf("applyRemoteMetricsBatchWithFreshness(gen-1 %s) accepted=%v live=%v finalStatus=%q, want true/non-nil/empty", tc.lifecycle, accepted, live, finalStatus)
			}

			deadline := time.Now().Add(2 * time.Second)
			var lastTPS float64
			for time.Now().Before(deadline) {
				sent := gen2.sent()
				if len(sent) > 0 {
					lastTPS = sent[len(sent)-1].TPS
					if math.Abs(lastTPS-100) <= 1e-6 {
						break
					}
				}
				time.Sleep(5 * time.Millisecond)
			}
			tr.waitRetiredShardAccountingUntil(t.Context())
			sent := gen2.sent()
			if len(sent) == 0 || math.Abs(sent[len(sent)-1].TPS-100) > 1e-6 {
				t.Fatalf("surviving shard gen-2 cap RPCs after gen-1 %s = %+v (lastTPS=%.2f), want 100 TPS share resynced immediately", tc.lifecycle, sent, lastTPS)
			}
		})
	}

	t.Run("throttled_store_only_and_cap_rpc_group_completed_error", func(t *testing.T) {
		// 1. storeRemoteMetricsBatchOnly with nil goalControl must lazily initialize
		// goalControl and resync gen-2 to 100 TPS when gen-1 retires group-a.
		trStore := NewTestRunner(1, NewHub(), nil)
		bStore := &distributedExecutionBackend{timeout: time.Second}
		trStore.setExecutionBackend(bStore)
		gen1Store, gen2Store := &capRecordingClient{}, &capRecordingClient{}
		target100, max20 := 100.0, 20
		storeTest := &ManagedTest{
			ID:           "t-r27-store-only-cap-resync",
			Status:       "RUNNING",
			ScenarioMode: "goal_oriented",
			GoalConfig:   &GoalConfig{TargetAverageTPS: &target100, MaxVUsers: &max20},
			GoalTargets:  map[string]GoalTargetStatus{"group-a": {Group: "group-a", TargetTPS: 100}},
			TotalVUsers:  8,
			Groups:       []TestGroup{{Name: "group-a", VUsers: 8}, {Name: "group-b", VUsers: 4}},
			distributedTestRuntime: distributedTestRuntime{
				remoteClientsByTarget: map[string]generatorClient{"gen-1": gen1Store, "gen-2": gen2Store},
				remoteGroupShards: map[string][]GeneratorShardSummary{
					"group-a": {{Group: "group-a", Target: "gen-1", VUsers: 4}, {Group: "group-a", Target: "gen-2", VUsers: 4}},
					"group-b": {{Group: "group-b", Target: "gen-1", VUsers: 4}},
				},
				remoteThroughputCaps: map[string]float64{
					throughputCapKey("gen-1", "group-a"): 50,
					throughputCapKey("gen-2", "group-a"): 50,
				},
				remoteGroupCapTargets: map[string]float64{"group-a": 100},
			},
		}
		trStore.tests[storeTest.ID] = storeTest
		if !bStore.storeRemoteMetricsBatchOnly(trStore, storeTest, "gen-1", generatorrpc.MetricsBatch{
			TestID:          storeTest.ID,
			GeneratorID:     "gen-1",
			SourceEpoch:     "ep-gen-1",
			LifecycleState:  "RUNNING",
			BatchSequence:   1,
			TimestampUnixMs: 1000,
			WindowMs:        1000,
			Groups: []generatorrpc.GroupMetric{
				{Name: "group-a", ActiveVUsers: 0, Completed: true, CompletedIterations: ptr(int64(10))},
				{Name: "group-b", ActiveVUsers: 4, CompletedIterations: ptr(int64(3))},
			},
		}) {
			t.Fatal("storeRemoteMetricsBatchOnly(gen-1) rejected")
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if sent := gen2Store.sent(); len(sent) > 0 && math.Abs(sent[len(sent)-1].TPS-100) <= 1e-6 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		trStore.waitRetiredShardAccountingUntil(t.Context())
		if sent := gen2Store.sent(); len(sent) == 0 || math.Abs(sent[len(sent)-1].TPS-100) > 1e-6 {
			t.Fatalf("gen-2 cap RPCs after throttled storeRemoteMetricsBatchOnly = %+v, want 100 TPS", sent)
		}

		// 2. SetGroupThroughputCaps retiring gen-1 via GroupExecutionCompletedMessage
		// error must immediately resync surviving shard gen-2 to the full target.
		trRPC := NewTestRunner(1, NewHub(), nil)
		bRPC := &distributedExecutionBackend{timeout: time.Second}
		trRPC.setExecutionBackend(bRPC)
		gen1RPC := &capRecordingClient{err: status.Error(codes.FailedPrecondition, generatorrpc.GroupExecutionCompletedMessage)}
		gen2RPC := &capRecordingClient{}
		target120 := 120.0
		rpcTest := &ManagedTest{
			ID:           "t-r27-cap-rpc-retire-resync",
			Status:       "RUNNING",
			ScenarioMode: "goal_oriented",
			GoalConfig:   &GoalConfig{TargetAverageTPS: &target120, MaxVUsers: &max20},
			GoalTargets:  map[string]GoalTargetStatus{"group-a": {Group: "group-a", TargetTPS: 120}},
			TotalVUsers:  8,
			Groups:       []TestGroup{{Name: "group-a", VUsers: 8}},
			goalControl:  &goalControllerState{},
			distributedTestRuntime: distributedTestRuntime{
				remoteClientsByTarget: map[string]generatorClient{"gen-1": gen1RPC, "gen-2": gen2RPC},
				remoteGroupShards: map[string][]GeneratorShardSummary{
					"group-a": {{Group: "group-a", Target: "gen-1", VUsers: 4}, {Group: "group-a", Target: "gen-2", VUsers: 4}},
				},
			},
		}
		trRPC.tests[rpcTest.ID] = rpcTest
		trRPC.syncGoalThroughputCaps(rpcTest.ID)

		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if sent := gen2RPC.sent(); len(sent) > 0 && math.Abs(sent[len(sent)-1].TPS-120) <= 1e-6 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		trRPC.waitRetiredShardAccountingUntil(t.Context())
		if sent := gen2RPC.sent(); len(sent) == 0 || math.Abs(sent[len(sent)-1].TPS-120) > 1e-6 {
			t.Fatalf("gen-2 cap RPCs after gen-1 SetThroughputCap GroupExecutionCompleted = %+v, want final 120 TPS share", sent)
		}

		// 3. When surviving shard client does not implement throughputCapClient,
		// remoteCapEpoch change during SetGroupThroughputCaps must clear remoteCapSyncPending.
		type nonCapperClient struct{ generatorClient }
		trNonCap := NewTestRunner(1, NewHub(), nil)
		bNonCap := &distributedExecutionBackend{timeout: time.Second}
		trNonCap.setExecutionBackend(bNonCap)
		gen1NonCap := &capRecordingClient{err: status.Error(codes.FailedPrecondition, generatorrpc.GroupExecutionCompletedMessage)}
		nonCapTest := &ManagedTest{
			ID:           "t-r29-non-capper-epoch-change",
			Status:       "RUNNING",
			ScenarioMode: "goal_oriented",
			GoalConfig:   &GoalConfig{TargetAverageTPS: &target120, MaxVUsers: &max20},
			GoalTargets:  map[string]GoalTargetStatus{"group-a": {Group: "group-a", TargetTPS: 120}},
			TotalVUsers:  8,
			Groups:       []TestGroup{{Name: "group-a", VUsers: 8}},
			goalControl:  &goalControllerState{},
			distributedTestRuntime: distributedTestRuntime{
				remoteClientsByTarget: map[string]generatorClient{"gen-1": gen1NonCap, "gen-2": nonCapperClient{}},
				remoteGroupShards: map[string][]GeneratorShardSummary{
					"group-a": {{Group: "group-a", Target: "gen-1", VUsers: 4}, {Group: "group-a", Target: "gen-2", VUsers: 4}},
				},
			},
		}
		trNonCap.tests[nonCapTest.ID] = nonCapTest
		trNonCap.syncGoalThroughputCaps(nonCapTest.ID)
		trNonCap.waitRetiredShardAccountingUntil(t.Context())
		trNonCap.mu.RLock()
		pendingAfterNonCap := nonCapTest.remoteCapSyncPending
		trNonCap.mu.RUnlock()
		if pendingAfterNonCap {
			t.Fatal("remoteCapSyncPending stayed true when surviving shard does not implement throughputCapClient")
		}

		// 4. Mixed same-epoch collection identity (prior CollectionSequence > 0,
		// terminal batch CollectionSequence == 0 with newer PublishedAtUnixMs)
		// matches runTotalsAccumulator.newDistributedWindow and is not windowless.
		priorSeq := generatorrpc.MetricsBatch{
			SourceEpoch: "ep-1",
			Telemetry:   &generatorrpc.MetricsTelemetry{CollectionSequence: 1, PublishedAtUnixMs: 1_000},
		}
		terminalPubOnly := generatorrpc.MetricsBatch{
			SourceEpoch:    "ep-1",
			LifecycleState: "COMPLETE",
			Telemetry:      &generatorrpc.MetricsTelemetry{CollectionSequence: 0, PublishedAtUnixMs: 2_000},
		}
		if isWindowlessTerminalMetricsBatch(terminalPubOnly, priorSeq) {
			t.Fatal("isWindowlessTerminalMetricsBatch treated newer PublishedAtUnixMs (seq=0) after seq=1 as windowless, diverging from newDistributedWindow")
		}
	})
}
