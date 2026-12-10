package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

// fastFanoutRetry keeps the subscription retry quick in tests.
var fastFanoutRetry = cacheFanoutRetryPolicy{initial: 5 * time.Millisecond, max: 20 * time.Millisecond, subscribeTimeout: 200 * time.Millisecond}

func fanoutEnvelopeForTest(t *testing.T, origin, message string) []byte {
	t.Helper()
	payload, err := json.Marshal(websocketFanoutEnvelope{
		Origin:       origin,
		SentAt:       time.Now().UTC(),
		BroadcastAll: true,
		Payload:      json.RawMessage(`{"type":"` + message + `"}`),
	})
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	return payload
}

// awaitRelayedFanout publishes an envelope until the hub receives it relayed
// (a subscription may not be live yet when publishing starts). Copies of
// earlier messages are skipped; a controller's own event is never relayed.
func awaitRelayedFanout(t *testing.T, publish func() error, hub *Hub, message string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case got := <-hub.broadcast:
			switch string(got.payload) {
			case `{"type":"` + message + `"}`:
				return
			case `{"type":"own"}`:
				t.Fatal("the controller's own fan-out event was relayed back to it")
			}
		case <-tick.C:
			_ = publish()
		case <-deadline:
			t.Fatalf("no relayed %s broadcast within the deadline", message)
		}
	}
}

func runCacheFanoutForTest(t *testing.T, server *Server, policy cacheFanoutRetryPolicy) (context.CancelFunc, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.runCacheFanout(ctx, server.cache.Info().FanoutChannel, policy)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("fan-out relay did not stop after its context ended")
		}
	})
	return cancel, done
}

// HA-10: a controller that starts while Redis is unreachable keeps trying to
// subscribe and relays the other controllers' events once Redis is back, and
// keeps relaying across a Redis restart (go-redis resubscribes on its own).
func TestCacheFanoutSubscribesOnceRedisBecomesReachable(t *testing.T) {
	redisServer := miniredis.RunT(t)
	follower := newMiniredisCacheForTest(t, redisServer)
	leader := newMiniredisCacheForTest(t, redisServer)
	redisServer.Close()

	server := &Server{cache: follower, hub: NewHub(), controllerID: "follower"}
	runCacheFanoutForTest(t, server, fastFanoutRetry)

	time.Sleep(100 * time.Millisecond) // several failed attempts
	if err := redisServer.Restart(); err != nil {
		t.Fatalf("restart miniredis: %v", err)
	}
	publish := func(message string) func() error {
		return func() error {
			return leader.Publish(context.Background(), "events", fanoutEnvelopeForTest(t, "leader", message))
		}
	}
	awaitRelayedFanout(t, publish("after-start"), server.hub, "after-start")

	// Flapping: Redis goes away and comes back under a live subscription.
	redisServer.Close()
	time.Sleep(100 * time.Millisecond)
	if err := redisServer.Restart(); err != nil {
		t.Fatalf("restart miniredis: %v", err)
	}
	awaitRelayedFanout(t, publish("after-restart"), server.hub, "after-restart")
}

// flakyFanoutCache fails its first subscribes, and its subscriptions can be
// ended by the test, as a FanoutBus whose stream closes would end them.
type flakyFanoutCache struct {
	*memoryCacheBackend
	failuresLeft atomic.Int32
	subscribes   atomic.Int32
}

func (c *flakyFanoutCache) Info() CacheBackendInfo {
	return CacheBackendInfo{Backend: cacheBackendRedis, FanoutChannel: "events"}
}

func (c *flakyFanoutCache) Subscribe(ctx context.Context, channel string) (FanoutSubscription, error) {
	c.subscribes.Add(1)
	if c.failuresLeft.Add(-1) >= 0 {
		return nil, errors.New("redis is unreachable")
	}
	return c.memoryCacheBackend.Subscribe(ctx, channel)
}

// waitRecorder records the attempt number of each backoff wait.
type waitRecorder struct {
	mu       sync.Mutex
	attempts []int
}

func (r *waitRecorder) record(attempt int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts = append(r.attempts, attempt)
}

func (r *waitRecorder) snapshot() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int(nil), r.attempts...)
}

func memorySubscriberCount(cache *memoryCacheBackend) int {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	count := 0
	for _, subscribers := range cache.subscribers {
		count += len(subscribers)
	}
	return count
}

func TestCacheFanoutRetriesAndResubscribesWhenTheStreamEnds(t *testing.T) {
	for _, test := range []struct {
		name        string
		stableAfter time.Duration
		// wantAfterEnd is the backoff attempt after the stream ends: a
		// short-lived stream continues the outage's backoff, a long-lived one
		// starts a new outage at attempt 1.
		wantAfterEnd int
	}{
		{name: "short-lived stream keeps backing off", stableAfter: time.Hour, wantAfterEnd: 4},
		{name: "long-lived stream starts a new outage", stableAfter: time.Nanosecond, wantAfterEnd: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			cache := &flakyFanoutCache{memoryCacheBackend: newMemoryCacheBackend(cacheRuntimeConfig{})}
			cache.failuresLeft.Store(3)
			server := &Server{cache: cache, hub: NewHub(), controllerID: "follower"}
			waits := &waitRecorder{}
			policy := fastFanoutRetry
			policy.stableAfter = test.stableAfter
			policy.onWait = waits.record
			cancel, done := runCacheFanoutForTest(t, server, policy)

			publish := func(message string) func() error {
				return func() error {
					return cache.Publish(context.Background(), "events", fanoutEnvelopeForTest(t, "leader", message))
				}
			}
			awaitRelayedFanout(t, publish("first"), server.hub, "first")
			if got := cache.subscribes.Load(); got != 4 {
				t.Fatalf("subscribe attempts = %d, want 3 failures and 1 success", got)
			}
			if got := waits.snapshot(); len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
				t.Fatalf("backoff attempts = %v, want [1 2 3]", got)
			}
			// Its own controller's events are not relayed back to it.
			if err := cache.Publish(context.Background(), "events", fanoutEnvelopeForTest(t, "follower", "own")); err != nil {
				t.Fatalf("publish own event: %v", err)
			}

			// The stream ends under a live server: the relay subscribes again.
			_ = cache.memoryCacheBackend.Close()
			awaitRelayedFanout(t, publish("second"), server.hub, "second")
			if got := cache.subscribes.Load(); got != 5 {
				t.Fatalf("subscribe attempts after the stream ended = %d, want one new subscription", got)
			}
			if got := waits.snapshot(); len(got) != 4 || got[3] != test.wantAfterEnd {
				t.Fatalf("backoff attempts = %v, want a fourth wait at attempt %d", got, test.wantAfterEnd)
			}

			// Shutdown closes the live subscription.
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("relay did not stop")
			}
			if got := memorySubscriberCount(cache.memoryCacheBackend); got != 0 {
				t.Fatalf("subscriptions left open after shutdown = %d, want 0", got)
			}
		})
	}
}

// hangingFanoutCache accepts a subscribe and never answers, as a Redis that
// accepts the connection but is wedged would.
type hangingFanoutCache struct {
	*memoryCacheBackend
	subscribes atomic.Int32
}

func (c *hangingFanoutCache) Info() CacheBackendInfo {
	return CacheBackendInfo{Backend: cacheBackendRedis, FanoutChannel: "events"}
}

func (c *hangingFanoutCache) Subscribe(ctx context.Context, _ string) (FanoutSubscription, error) {
	c.subscribes.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

// Each subscribe attempt is bounded, so a wedged Redis is retried rather than
// waited on forever.
func TestCacheFanoutBoundsEachSubscribeAttempt(t *testing.T) {
	cache := &hangingFanoutCache{memoryCacheBackend: newMemoryCacheBackend(cacheRuntimeConfig{})}
	server := &Server{cache: cache, hub: NewHub(), controllerID: "follower"}
	runCacheFanoutForTest(t, server, cacheFanoutRetryPolicy{initial: time.Millisecond, max: 2 * time.Millisecond, subscribeTimeout: 10 * time.Millisecond})
	deadline := time.Now().Add(5 * time.Second)
	for cache.subscribes.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("subscribe attempts = %d after 5 s, want a bounded attempt retried", cache.subscribes.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestFanoutWarnThrottleWarnsFirstThenPerInterval(t *testing.T) {
	throttle := fanoutWarnThrottle{interval: time.Minute}
	start := time.Unix(1_000_000, 0)
	for _, step := range []struct {
		at   time.Duration
		want slog.Level
	}{
		{0, slog.LevelWarn},
		{time.Second, slog.LevelDebug},
		{59 * time.Second, slog.LevelDebug},
		{time.Minute, slog.LevelWarn},
		{time.Minute + time.Second, slog.LevelDebug},
		{3 * time.Minute, slog.LevelWarn},
	} {
		if got := throttle.level(start.Add(step.at)); got != step.want {
			t.Fatalf("level at +%s = %s, want %s", step.at, got, step.want)
		}
	}
	throttle.last = time.Time{}
	if got := throttle.level(start.Add(3*time.Minute + time.Second)); got != slog.LevelWarn {
		t.Fatalf("level after a reset = %s, want WARN", got)
	}
}

// Shutdown while retrying: the relay leaves its backoff wait at once, and a
// stopped server starts no relay.
func TestCacheFanoutStopsWhileRetryingAndAfterShutdown(t *testing.T) {
	cache := &flakyFanoutCache{memoryCacheBackend: newMemoryCacheBackend(cacheRuntimeConfig{})}
	cache.failuresLeft.Store(1 << 30)
	server := &Server{cache: cache, hub: NewHub(), controllerID: "follower"}
	// A long backoff: only the context can end the wait.
	cancel, done := runCacheFanoutForTest(t, server, cacheFanoutRetryPolicy{initial: time.Hour, max: time.Hour})
	deadline := time.Now().Add(5 * time.Second)
	for cache.subscribes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("relay did not stop during its backoff wait")
	}
	if got := cache.subscribes.Load(); got != 1 {
		t.Fatalf("subscribe attempts = %d, want 1 before the long wait", got)
	}

	// Through the server's own lifecycle: start, then shut the background down.
	owned := &Server{cache: cache, hub: NewHub(), controllerID: "follower"}
	owned.startCacheFanout()
	if owned.fanoutCancel == nil {
		t.Fatal("startCacheFanout did not start the relay for a remote cache")
	}
	owned.beginBackgroundShutdown()
	owned.fanoutCancel()
	ctx, cancelWait := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelWait()
	if err := owned.waitForBackground(ctx); err != nil {
		t.Fatalf("relay outlived shutdown: %v", err)
	}
	stopped := &Server{cache: cache, hub: NewHub(), controllerID: "follower"}
	stopped.beginBackgroundShutdown()
	stopped.startCacheFanout()
	if stopped.fanoutCancel != nil {
		t.Fatal("a server that is shutting down started the relay")
	}
}

func TestCacheFanoutIsNotStartedForAMisconfiguredOrLocalCache(t *testing.T) {
	misconfigured := &Server{cache: &unavailableCacheBackend{
		info: CacheBackendInfo{Backend: cacheBackendRedis, ConfigError: "remote cache URL is not configured"},
		err:  errors.New("remote cache URL is not configured"),
	}, hub: NewHub()}
	misconfigured.startCacheFanout()
	if misconfigured.fanoutCancel != nil {
		t.Fatal("relay started for a cache whose configuration is invalid")
	}
	local := &Server{cache: newMemoryCacheBackend(cacheRuntimeConfig{}), hub: NewHub()}
	local.startCacheFanout()
	if local.fanoutCancel != nil {
		t.Fatal("relay started for the in-memory cache")
	}
}

func TestCacheFanoutRetryDelayIsCappedWithJitter(t *testing.T) {
	policy := cacheFanoutRetryPolicy{}.withDefaults()
	for attempt := 1; attempt <= 40; attempt++ {
		step := policy.initial
		for i := 1; i < attempt && step < policy.max; i++ {
			step *= 2
		}
		if step > policy.max {
			step = policy.max
		}
		for sample := 0; sample < 20; sample++ {
			delay := cacheFanoutRetryDelay(policy, attempt)
			if delay < step/2 || delay > step || delay > policy.max {
				t.Fatalf("attempt %d delay = %s, want within [%s, %s] and at most %s", attempt, delay, step/2, step, policy.max)
			}
		}
	}
	if got := cacheFanoutRetryDelay(policy, 1000); got > policy.max {
		t.Fatalf("delay after many attempts = %s, want at most %s", got, policy.max)
	}
}
