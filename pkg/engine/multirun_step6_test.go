package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestResourceCollectorComputesPerCollectorCPUFreeFromTimes(t *testing.T) {
	rc1 := NewResourceCollector()
	rc2 := NewResourceCollector()
	first1 := rc1.Collect()
	first2 := rc2.Collect()
	if first1 == nil || first2 == nil {
		t.Fatal("initial Collect returned nil")
	}
	time.Sleep(25 * time.Millisecond)
	second1 := rc1.Collect()
	second2 := rc2.Collect()
	if second1 == nil || second2 == nil {
		t.Fatal("second Collect returned nil")
	}
	for label, pct := range map[string]float64{"rc1": second1.CPUFreePct, "rc2": second2.CPUFreePct} {
		if pct < 0 || pct > 100 {
			t.Fatalf("%s CPUFreePct = %v, want [0, 100]", label, pct)
		}
	}
}

func TestRunArrivalSchedulerNotifiesLagObserver(t *testing.T) {
	var calls atomic.Int64
	var maxLagNs atomic.Int64
	elapsedCalls := atomic.Int64{}
	activeElapsed := func() time.Duration {
		n := elapsedCalls.Add(1)
		if n <= 1 {
			return 0
		}
		// Jump past several arrival deadlines to trigger overdue schedule lag.
		return 50 * time.Millisecond
	}
	ctx := withArrivalLagObserver(context.Background(), func(lag time.Duration) {
		calls.Add(1)
		if int64(lag) > maxLagNs.Load() {
			maxLagNs.Store(int64(lag))
		}
	})
	runArrivalSchedulerFromOrigin(ctx, 100, 3, nil, nil, activeElapsed, true, func(int) {}, nil)
	if calls.Load() == 0 || time.Duration(maxLagNs.Load()) <= time.Millisecond {
		t.Fatalf("expected arrival lag observer callback (>1ms), got calls=%d maxLag=%v", calls.Load(), time.Duration(maxLagNs.Load()))
	}
}
