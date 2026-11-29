package api

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// flakyRenewalLeaseStore grants the first call, fails the next failures
// calls, and grants every call after them, recording when each call came.
type flakyRenewalLeaseStore struct {
	mu       sync.Mutex
	failures int
	calls    []time.Time
}

func (s *flakyRenewalLeaseStore) TryAcquireSchedulerLease(string, string, time.Time, time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, time.Now())
	n := len(s.calls)
	if n >= 2 && n <= 1+s.failures {
		return false, errors.New("store unavailable")
	}
	return true, nil
}

func (s *flakyRenewalLeaseStore) ReleaseSchedulerLease(string, string) error { return nil }

func (s *flakyRenewalLeaseStore) snapshot() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.calls...)
}

// HA-20: a leader whose renewal failed retries within a fifth of the renewal
// interval, not on the next renewal tick, and returns to the ticker's cadence
// once a renewal succeeds.
func TestExecutionLeadershipRetriesFailedRenewalBeforeNextTick(t *testing.T) {
	store := &flakyRenewalLeaseStore{failures: 2}
	leadership := newExecutionLeadership(store, "renew-retry")
	leadership.ttl = 20 * time.Second
	leadership.renew = 2 * time.Second
	if got, want := leadership.renewRetryInterval(), 400*time.Millisecond; got != want {
		t.Fatalf("renewRetryInterval() = %v, want %v", got, want)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		leadership.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	// Call 1 acquires at 0 s; calls 2 (tick, 2 s) and 3 (retry, ~2.4 s) fail;
	// call 4 (retry, ~2.8 s) renews. Without the retry, call 4 would be the
	// tick at 6 s.
	deadline := time.Now().Add(5 * time.Second)
	for len(store.snapshot()) < 4 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	calls := store.snapshot()
	if len(calls) < 4 {
		t.Fatalf("lease calls = %d within 5 s, want 4 (failed renewals retried before the next tick)", len(calls))
	}
	if gap := calls[3].Sub(calls[1]); gap > 1500*time.Millisecond {
		t.Fatalf("renewal recovered %v after the first failure, want within 1.5 s", gap)
	}
	if !leadership.IsLeader() {
		t.Fatal("leader stepped down across renewal failures within its TTL")
	}

	// After the successful renewal no further retry is armed: the next call
	// is the renewal tick at 4 s (the ticker starts after call 1, so it
	// cannot fire earlier). Judge by call times, not by when this goroutine
	// wakes.
	time.Sleep(time.Until(calls[0].Add(3500 * time.Millisecond)))
	for i, at := range store.snapshot()[4:] {
		if at.Before(calls[0].Add(4 * time.Second)) {
			t.Fatalf("lease call %d came %v after the first, before the 4 s tick (retry not disarmed after a successful renewal)", i+5, at.Sub(calls[0]))
		}
	}
}

func TestExecutionLeadershipRenewRetryIntervalBounds(t *testing.T) {
	leadership := newExecutionLeadership(&flakyRenewalLeaseStore{}, "renew-retry-bounds")
	for _, tc := range []struct {
		renew, want time.Duration
	}{
		{defaultExecutionLeaseRenew, executionLeaseRenewRetryMax},
		{time.Second, 200 * time.Millisecond},
		{3 * time.Nanosecond, 3 * time.Nanosecond},
		{0, executionLeaseRenewRetryMax},
	} {
		leadership.renew = tc.renew
		if got := leadership.renewRetryInterval(); got != tc.want {
			t.Errorf("renew %v: renewRetryInterval() = %v, want %v", tc.renew, got, tc.want)
		}
	}
}
