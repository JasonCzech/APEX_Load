package engine

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestRunArrivalSchedulerUsesAbsoluteActiveDeadlines(t *testing.T) {
	var active time.Duration
	dispatchedAt := make([]time.Duration, 0, 5)
	runArrivalScheduler(
		context.Background(),
		10,
		5,
		nil,
		func(_ context.Context, delay time.Duration) bool {
			active += delay
			return true
		},
		func() time.Duration { return active },
		func(_ int) {
			dispatchedAt = append(dispatchedAt, active)
			// Simulate material dispatcher overhead. Relative sleeps would add
			// this 25ms to every 100ms arrival interval.
			active += 25 * time.Millisecond
		},
		nil,
	)
	want := []time.Duration{0, 100 * time.Millisecond, 200 * time.Millisecond, 300 * time.Millisecond, 400 * time.Millisecond}
	if !reflect.DeepEqual(dispatchedAt, want) {
		t.Fatalf("dispatch active times = %v, want %v", dispatchedAt, want)
	}
}

func TestRunArrivalSchedulerCanPreserveSharedActiveOrigin(t *testing.T) {
	active := 150 * time.Millisecond
	dispatched := make([]int, 0, 2)
	var slept time.Duration
	runArrivalSchedulerFromOrigin(
		context.Background(),
		10,
		2,
		nil,
		func(_ context.Context, delay time.Duration) bool {
			slept += delay
			active += delay
			return true
		},
		func() time.Duration { return active },
		true,
		func(index int) { dispatched = append(dispatched, index) },
		nil,
	)
	if !reflect.DeepEqual(dispatched, []int{0, 1}) {
		t.Fatalf("shared-origin dispatches = %v, want overdue arrivals 0 and 1", dispatched)
	}
	if slept != 0 {
		t.Fatalf("shared-origin scheduler slept %v before overdue arrivals", slept)
	}
}

func TestRunArrivalSchedulerBoundsAndAccountsCatchUp(t *testing.T) {
	activeReads := 0
	dispatched := 0
	shedStart := -1
	shedCount := 0
	runArrivalScheduler(
		context.Background(), 1000, 2000, nil,
		func(context.Context, time.Duration) bool { return true },
		func() time.Duration {
			activeReads++
			if activeReads == 1 {
				return 0 // scheduler origin
			}
			return 5 * time.Second // simulated stall after scheduler start
		},
		func(int) { dispatched++ },
		func(first, count int) {
			shedStart = first
			shedCount += count
		},
	)
	if dispatched != maxOpenWorkloadCatchUpBurst {
		t.Fatalf("dispatched catch-up arrivals = %d, want bounded %d", dispatched, maxOpenWorkloadCatchUpBurst)
	}
	if shedStart != maxOpenWorkloadCatchUpBurst || shedCount != 2000-maxOpenWorkloadCatchUpBurst {
		t.Fatalf("shed range = start %d count %d, want start %d count %d", shedStart, shedCount, maxOpenWorkloadCatchUpBurst, 2000-maxOpenWorkloadCatchUpBurst)
	}
}

func TestRunArrivalSchedulerPauseDoesNotCreateBacklog(t *testing.T) {
	var active time.Duration
	wall := time.Duration(0)
	paused := false
	dispatchedAt := make([]time.Duration, 0, 2)
	runArrivalScheduler(
		context.Background(), 10, 2,
		func(context.Context) error {
			if paused {
				wall += 10 * time.Second
				paused = false
			}
			return nil
		},
		func(_ context.Context, delay time.Duration) bool {
			active += delay
			wall += delay
			return true
		},
		func() time.Duration { return active },
		func(index int) {
			dispatchedAt = append(dispatchedAt, active)
			if index == 0 {
				paused = true
			}
		},
		nil,
	)
	if !reflect.DeepEqual(dispatchedAt, []time.Duration{0, 100 * time.Millisecond}) {
		t.Fatalf("dispatch active times across pause = %v", dispatchedAt)
	}
	if wall != 10*time.Second+100*time.Millisecond {
		t.Fatalf("wall time = %v, want pause plus one active interval", wall)
	}
}

func openWorkloadScript(tps float64) *dsl.Script {
	script := &dsl.Script{}
	script.Config.RunLogic.WorkloadModel = "open"
	script.Config.Pacing.Type = "tps"
	script.Config.Pacing.TPS = tps
	return script
}

func TestOpenWorkloadInFlightLimit(t *testing.T) {
	tests := []struct {
		name        string
		script      *dsl.Script
		maxInFlight int
		want        int
	}{
		{name: "nil script unbounded", script: nil, want: 0},
		{name: "derived from tps", script: openWorkloadScript(10), want: 10 * defaultOpenWorkloadInFlightPerTPS},
		{name: "fractional tps floors to per-tps default", script: openWorkloadScript(0.5), want: defaultOpenWorkloadInFlightPerTPS},
		{name: "zero tps unbounded", script: openWorkloadScript(0), want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.maxInFlight > 0 && tc.script != nil {
				tc.script.Config.RunLogic.MaxInFlight = tc.maxInFlight
			}
			if got := openWorkloadInFlightLimit(tc.script); got != tc.want {
				t.Fatalf("openWorkloadInFlightLimit = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestOpenWorkloadInFlightLimitExplicitWins(t *testing.T) {
	script := openWorkloadScript(1000) // derived would be 60000
	script.Config.RunLogic.MaxInFlight = 42
	if got := openWorkloadInFlightLimit(script); got != 42 {
		t.Fatalf("explicit MaxInFlight should win: got %d, want 42", got)
	}
}

func TestInFlightLimiterAcquireReleaseShed(t *testing.T) {
	l := newInFlightLimiter(2)
	if l == nil {
		t.Fatal("expected non-nil limiter for positive cap")
	}
	for range 2 {
		if !l.tryAcquire() {
			t.Fatal("expected first two acquires to succeed")
		}
	}
	// At capacity: the next acquire must fail and record a shed.
	if l.tryAcquire() {
		t.Fatal("expected acquire to fail at capacity")
	}
	if l.tryAcquire() {
		t.Fatal("expected acquire to fail at capacity (second attempt)")
	}
	if got := l.Shed(); got != 2 {
		t.Fatalf("expected 2 shed arrivals, got %d", got)
	}
	// Freeing a slot lets exactly one more in.
	l.release()
	if !l.tryAcquire() {
		t.Fatal("expected acquire to succeed after release")
	}
	if l.tryAcquire() {
		t.Fatal("expected acquire to fail again at capacity")
	}
}

func TestInFlightLimiterNilIsUnbounded(t *testing.T) {
	var l *inFlightLimiter // newInFlightLimiter(0) returns nil
	if got := newInFlightLimiter(0); got != nil {
		t.Fatal("expected nil limiter for non-positive cap")
	}
	for i := 0; i < 1000; i++ {
		if !l.tryAcquire() {
			t.Fatal("nil limiter must always grant capacity")
		}
	}
	l.release() // must not panic
	if l.Shed() != 0 {
		t.Fatal("nil limiter must report zero sheds")
	}
	if l.shouldWarn() {
		t.Fatal("nil limiter must never warn")
	}
}

func TestInFlightLimiterShouldWarnOnce(t *testing.T) {
	l := newInFlightLimiter(1)
	if !l.shouldWarn() {
		t.Fatal("first shouldWarn must return true")
	}
	if l.shouldWarn() {
		t.Fatal("subsequent shouldWarn must return false")
	}
}

func TestOpenWorkloadShardTPSSplit(t *testing.T) {
	script := openWorkloadScript(30)
	if got := openWorkloadShardTPS(script, DataShardConfig{}); got != 30 {
		t.Fatalf("unsharded TPS = %v, want 30", got)
	}
	if got := openWorkloadShardTPS(script, DataShardConfig{Ordinal: 0, Count: 3}); got != 10 {
		t.Fatalf("sharded TPS (1 of 3) = %v, want 10", got)
	}
	if got := openWorkloadInFlightLimitForShard(script, DataShardConfig{Ordinal: 1, Count: 3}); got != 10*defaultOpenWorkloadInFlightPerTPS {
		t.Fatalf("sharded in-flight limit = %d, want %d", got, 10*defaultOpenWorkloadInFlightPerTPS)
	}
}

func TestMultiGroupOpenWorkloadShardRateSplit(t *testing.T) {
	const (
		targetTPS  = 20.0
		shardCount = 2
		duration   = 450 * time.Millisecond
	)
	runShard := func(ordinal uint32) *MultiGroupRunResult {
		script := openWorkloadScript(targetTPS)
		script.Name = "open-sharded"
		script.Protocol = "stub"
		script.Actions = []dsl.Action{
			{Type: "http_request", Name: "ping"},
		}
		mge, err := NewMultiGroup(MultiGroupConfig{
			Duration: duration,
			Groups: []GroupConfig{
				{
					Name:      "open-users",
					Script:    script,
					VUsers:    5,
					DataShard: DataShardConfig{Ordinal: ordinal, Count: shardCount},
				},
			},
		})
		if err != nil {
			t.Fatalf("NewMultiGroup shard %d: %v", ordinal, err)
		}
		res, err := mge.Run(context.Background())
		if err != nil {
			t.Fatalf("Run shard %d: %v", ordinal, err)
		}
		return res
	}

	r0 := runShard(0)
	r1 := runShard(1)
	if r0.FinalSnapshot.TargetTPS != targetTPS/shardCount {
		t.Fatalf("shard 0 TargetTPS = %v, want %v", r0.FinalSnapshot.TargetTPS, targetTPS/shardCount)
	}
	totalTx := r0.TotalTransactions + r1.TotalTransactions
	// Over 450ms at 10 TPS per shard (deadlines 0ms, 100ms, 200ms, 300ms, 400ms),
	// each shard dispatches ~5 arrivals (total ~10 across 2 shards). Without the
	// shard split each shard would run at 20 TPS (~9-10 arrivals each, total ~18-20).
	if totalTx < 6 || totalTx > 14 {
		t.Fatalf("combined open transactions across %d shards = %d (shard0=%d, shard1=%d), want ~10 (not %dx)", shardCount, totalTx, r0.TotalTransactions, r1.TotalTransactions, shardCount)
	}
}

func TestClosedPacingTPSIsSplitAcrossGeneratorShards(t *testing.T) {
	closed := &dsl.Script{}
	closed.Config.Pacing.Type = "tps"
	closed.Config.Pacing.TPS = 30
	if got := closedPacingShardTPS(closed, DataShardConfig{Ordinal: 1, Count: 3}); got != 10 {
		t.Fatalf("closed shard TPS = %v, want 10 (aggregate 30 over 3 generators)", got)
	}
	if got := closedPacingShardTPS(closed, DataShardConfig{}); got != 30 {
		t.Fatalf("unsharded closed TPS = %v, want 30", got)
	}
	limiter := newShardIterationRateLimiter(closed, DataShardConfig{Ordinal: 0, Count: 3})
	if limiter == nil {
		t.Fatal("closed tps group must get a rate limiter")
	}
	defer limiter.Stop()
	if want := tokenBucketFillInterval(10); limiter.interval != want {
		t.Fatalf("limiter interval = %v, want %v (10 TPS per shard)", limiter.interval, want)
	}

	script := &dsl.Script{Name: "closed-sharded", Protocol: "stub"}
	script.Config.Pacing.Type = "tps"
	script.Config.Pacing.TPS = 30
	script.Actions = []dsl.Action{{Type: "http_request", Name: "ping"}}
	mge, err := NewMultiGroup(MultiGroupConfig{
		Duration: 150 * time.Millisecond,
		Groups: []GroupConfig{{
			Name:      "closed-users",
			Script:    script,
			VUsers:    2,
			DataShard: DataShardConfig{Ordinal: 0, Count: 3},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	res, err := mge.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FinalSnapshot.TargetTPS != 10 {
		t.Fatalf("shard TargetTPS = %v, want 10", res.FinalSnapshot.TargetTPS)
	}
}
