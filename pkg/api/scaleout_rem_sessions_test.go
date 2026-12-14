package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/recordbridge"
	"github.com/jasonczech/apexload/pkg/storage"
)

type remSessionsRecorderListBody struct {
	Sessions          []*BrowserRecordingSession           `json:"sessions"`
	Partial           bool                                 `json:"partial"`
	FailedControllers []recordbridge.PeerControllerFailure `json:"failed_controllers"`
}

type remSessionsRecorderStatusBody struct {
	Browser struct {
		Partial           bool                                 `json:"partial"`
		FailedControllers []recordbridge.PeerControllerFailure `json:"failed_controllers"`
	} `json:"browser"`
}

func remSessionsGetJSON(t *testing.T, url string, out any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d %s", url, resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		t.Fatalf("decode %s: %v %s", url, err, body)
	}
}

// SO-72: a worker that does not answer the recorder fan-out must not make its
// recordings vanish silently; list and status report a partial result naming
// the controller, and the status call's two fan-outs share one deadline.
func TestScaleOutRemSO72RecorderFanoutReportsPartialAndSharesDeadline(t *testing.T) {
	store, _, primary, worker, _ := setupWP25Cluster(t, nil)
	const projectID = "proj-rem-so72"
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: "SO72", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	slot0, slot1 := 0, 1
	upsertWP25InstanceRecord(t, store, primary.srv, &slot0, "accepting", 100)
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 100)

	prevTimeout := browserRecorderPeerFanoutTimeout
	browserRecorderPeerFanoutTimeout = 400 * time.Millisecond
	t.Cleanup(func() { browserRecorderPeerFanoutTimeout = prevTimeout })

	var mode atomic.Int32 // 0 = answer, 1 = fail, 2 = hang until the deadline
	var deadlineMu sync.Mutex
	deadlines := map[string]time.Time{}
	// In hang mode each call waits at a barrier for the other: it passes
	// only if both calls are in flight at the same time.
	var barrierMu sync.Mutex
	arrivals := 0
	bothInFlight := make(chan struct{})
	var passedBarrier atomic.Int32
	primary.srv.runner.peerCommandCaller = func(ctx context.Context, slot int, command string, _ any, respOut any, _ int64) (int, error) {
		if deadline, ok := ctx.Deadline(); ok {
			deadlineMu.Lock()
			deadlines[command] = deadline
			deadlineMu.Unlock()
		}
		switch mode.Load() {
		case 1:
			return 0, errors.New("peer unreachable")
		case 2:
			barrierMu.Lock()
			arrivals++
			if arrivals == 2 {
				close(bothInFlight)
			}
			barrierMu.Unlock()
			select {
			case <-bothInFlight:
				passedBarrier.Add(1)
			case <-ctx.Done():
				return 0, ctx.Err()
			}
			<-ctx.Done()
			return 0, ctx.Err()
		}
		switch out := respOut.(type) {
		case *internalListBrowserRecordingsResponse:
			out.Sessions = []*BrowserRecordingSession{{ID: "br-so72-worker", ProjectID: projectID, Status: BrowserRecordingStopped, StartedAt: now}}
		case *internalBrowserRecorderInstallResponse:
			out.Install = recordbridge.InstallSnapshot{Status: "idle"}
			out.Available = true
		}
		return http.StatusOK, nil
	}
	base := primary.http.URL + "/api/v1/"

	// Healthy worker: its recording is listed and nothing is partial.
	var list remSessionsRecorderListBody
	remSessionsGetJSON(t, base+"browser-recorder/sessions?project_id="+projectID, &list)
	if list.Partial || len(list.FailedControllers) != 0 || len(list.Sessions) != 1 || list.Sessions[0].ID != "br-so72-worker" {
		t.Fatalf("healthy list = %+v, want the worker recording and no partial marker", list)
	}
	var status remSessionsRecorderStatusBody
	remSessionsGetJSON(t, base+"recorder/status?project_id="+projectID, &status)
	if status.Browser.Partial || len(status.Browser.FailedControllers) != 0 {
		t.Fatalf("healthy status = %+v, want no partial marker", status.Browser)
	}

	// Failing worker: the list is marked partial and names slot 1's holder.
	mode.Store(1)
	list = remSessionsRecorderListBody{}
	remSessionsGetJSON(t, base+"browser-recorder/sessions?project_id="+projectID, &list)
	if !list.Partial || len(list.FailedControllers) != 1 ||
		list.FailedControllers[0].Slot != 1 || list.FailedControllers[0].ControllerID != worker.srv.controllerID {
		t.Fatalf("failing-worker list = %+v, want partial naming slot 1 (%s)", list, worker.srv.controllerID)
	}
	status = remSessionsRecorderStatusBody{}
	remSessionsGetJSON(t, base+"recorder/status?project_id="+projectID, &status)
	if !status.Browser.Partial || len(status.Browser.FailedControllers) != 1 || status.Browser.FailedControllers[0].Slot != 1 {
		t.Fatalf("failing-worker status = %+v, want partial naming slot 1", status.Browser)
	}

	// Hanging worker: the list and install fan-outs are in flight at the same
	// time under one deadline (run one after the other, the first would time
	// out at the barrier and the second would get a fresh deadline), and the
	// status still answers, marked partial.
	mode.Store(2)
	deadlineMu.Lock()
	clear(deadlines)
	deadlineMu.Unlock()
	status = remSessionsRecorderStatusBody{}
	remSessionsGetJSON(t, base+"recorder/status?project_id="+projectID, &status)
	deadlineMu.Lock()
	listDeadline, listOK := deadlines["list-browser-recordings"]
	installDeadline, installOK := deadlines["get-browser-recorder-install"]
	deadlineMu.Unlock()
	if !listOK || !installOK {
		t.Fatalf("status peer calls = %v, want the list and the install fan-out", deadlines)
	}
	if !listDeadline.Equal(installDeadline) {
		t.Fatalf("list deadline %v != install deadline %v, want one shared fan-out deadline", listDeadline, installDeadline)
	}
	if passed := passedBarrier.Load(); passed < 2 {
		t.Fatalf("%d of 2 status peer calls saw the other in flight, want both (concurrent fan-outs)", passed)
	}
	if !status.Browser.Partial {
		t.Fatalf("hanging-worker status = %+v, want partial", status.Browser)
	}
}

// remGatedInventoryBackend answers at once, or, while held, when released
// (or when its context ends); down makes it report no generators.
type remGatedInventoryBackend struct {
	mu      sync.Mutex
	gate    chan struct{}
	down    atomic.Bool
	entries []GeneratorInventoryEntry
}

func (*remGatedInventoryBackend) Run(*TestRunner, *ManagedTest) {}

// hold makes later inventory reads wait until release.
func (b *remGatedInventoryBackend) hold() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.gate == nil {
		b.gate = make(chan struct{})
	}
}

// release lets every held read answer.
func (b *remGatedInventoryBackend) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.gate != nil {
		close(b.gate)
		b.gate = nil
	}
}

func (b *remGatedInventoryBackend) SystemInventory(ctx context.Context) []GeneratorInventoryEntry {
	b.mu.Lock()
	gate := b.gate
	b.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil
		}
	}
	if b.down.Load() {
		return nil
	}
	return append([]GeneratorInventoryEntry(nil), b.entries...)
}

func remReadinessServer(t *testing.T, scaleOut bool) (*Server, *remGatedInventoryBackend) {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "rem-so53.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	srv := NewServer(ServerConfig{MaxConcurrent: 2, Addr: ":8080", Store: store})
	srv.staticFS = readinessTestStaticFS()
	srv.scaleOutEnabled = scaleOut
	backend := &remGatedInventoryBackend{entries: []GeneratorInventoryEntry{{
		Target: "generator-0:9090", GeneratorID: "generator-0", Status: "connected",
	}}}
	// Registered after the store's cleanup, so they run first.
	t.Cleanup(srv.cancelReadinessProbeFlights)
	t.Cleanup(backend.release)
	srv.runner.setExecutionBackend(backend)
	refreshRuntimeReadinessForTest(t, srv)
	return srv, backend
}

func remAwaitReadinessFlightDone(t *testing.T, srv *Server, name string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		srv.readinessCacheMu.Lock()
		inFlight := srv.readinessProbeRunCountLocked(name) > 0
		srv.readinessCacheMu.Unlock()
		if !inFlight {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("readiness probe %s still in flight", name)
}

func remReadinessFlight(srv *Server, name string) *readinessProbeFlight {
	srv.readinessCacheMu.Lock()
	defer srv.readinessCacheMu.Unlock()
	return srv.readinessProbeFlights[name]
}

func remReadinessRunCount(srv *Server, name string) int {
	srv.readinessCacheMu.Lock()
	defer srv.readinessCacheMu.Unlock()
	return srv.readinessProbeRunCountLocked(name)
}

func remBackdateFlight(srv *Server, flight *readinessProbeFlight) {
	srv.readinessCacheMu.Lock()
	flight.startedAt = time.Now().Add(-readinessFlightRestartAge - time.Second)
	srv.readinessCacheMu.Unlock()
}

// SO-53: under scale-out a probe that outlives the response deadline keeps
// running, and its completed result answers later readiness requests while it
// is younger than the staleness limit. Without scale-out readiness keeps the
// baseline: 2 s sub-probe timeouts, an unfinished probe fails readiness, and
// nothing is cached.
func TestScaleOutRemSO53SlowProbeUsesLastCompletedResult(t *testing.T) {
	t.Run("flag off keeps baseline", func(t *testing.T) {
		srv, backend := remReadinessServer(t, false)
		for name, timeout := range map[string]time.Duration{
			"kubernetes": defaultKubernetesReadinessProbeTimeout,
			"metadata":   defaultMetadataReadinessProbeTimeout,
			"cache":      defaultCacheProbeTimeout,
		} {
			if timeout != 2*time.Second {
				t.Fatalf("%s readiness probe timeout = %v, want the baseline 2s", name, timeout)
			}
			if got := srv.readinessSubProbeTimeout(timeout); got != timeout {
				t.Fatalf("flag-off %s sub-probe timeout = %v, want %v", name, got, timeout)
			}
		}
		warm := srv.systemReadinessWithin(context.Background(), time.Second)
		_ = assertReadinessCheck(t, warm, "generator_rpc", readinessStatusReady)
		backend.hold()
		slow := srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
		if slow.Status != readinessStatusNotReady {
			t.Fatalf("flag-off slow probe readiness = %s, want baseline not_ready", slow.Status)
		}
		srv.readinessCacheMu.Lock()
		cached, flights, runs := len(srv.readinessCachedChecks), len(srv.readinessProbeFlights), len(srv.readinessProbeRuns)
		srv.readinessCacheMu.Unlock()
		if cached != 0 || flights != 0 || runs != 0 {
			t.Fatalf("flag-off readiness cached %d checks, %d flights, %d runs; want none", cached, flights, runs)
		}
	})

	t.Run("scale-out uses the last completed result", func(t *testing.T) {
		srv, backend := remReadinessServer(t, true)
		if got := srv.readinessSubProbeTimeout(defaultMetadataReadinessProbeTimeout); got != readinessDetachedRunLimit || got >= readinessProbeGraceWindow {
			t.Fatalf("scale-out sub-probe timeout = %v, want %v (below the %v grace window)", got, readinessDetachedRunLimit, readinessProbeGraceWindow)
		}
		warm := srv.systemReadinessWithin(context.Background(), time.Second)
		_ = assertReadinessCheck(t, warm, "generator_rpc", readinessStatusReady)
		remAwaitReadinessFlightDone(t, srv, "generator_rpc")

		// Age the last result past the staleness limit; a slow probe now fails.
		srv.readinessCacheMu.Lock()
		entry := srv.readinessCachedChecks["generator_rpc"]
		entry.observedAt = time.Now().UTC().Add(-(readinessProbeGraceWindow + time.Second))
		srv.readinessCachedChecks["generator_rpc"] = entry
		srv.readinessCacheMu.Unlock()
		backend.hold()
		stale := srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
		genStale := assertReadinessCheck(t, stale, "generator_rpc", readinessStatusNotReady)
		if genStale.Details["reason"] != "probe_timeout" {
			t.Fatalf("stale slow probe details = %#v, want probe_timeout", genStale.Details)
		}

		// That run keeps going after the response deadline; once it answers,
		// its result serves the next request while the next run is held.
		backend.release()
		remAwaitReadinessFlightDone(t, srv, "generator_rpc")
		backend.hold()
		next := srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
		if next.Status == readinessStatusNotReady {
			t.Fatalf("slow probe with a fresh completed result failed readiness: %+v", next)
		}
		gen := assertReadinessCheck(t, next, "generator_rpc", readinessStatusReady)
		if gen.Details["cached_grace"] != true {
			t.Fatalf("generator_rpc details = %#v, want cached_grace", gen.Details)
		}

		// Concurrent requests share one in-flight run.
		first := remReadinessFlight(srv, "generator_rpc")
		_ = srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
		if second := remReadinessFlight(srv, "generator_rpc"); first == nil || first != second {
			t.Fatalf("readiness started a second generator_rpc run while one was in flight")
		}

		// L3: a run older than half the grace window no longer holds back a
		// fresh one, so a slow probe cannot let the cached result age out.
		remBackdateFlight(srv, first)
		_ = srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
		fresh := remReadinessFlight(srv, "generator_rpc")
		if fresh == nil || fresh == first {
			t.Fatalf("an old in-flight run held back a fresh one")
		}

		// The two-run limit: with two runs active, an old run is joined, not
		// joined by a third.
		remBackdateFlight(srv, fresh)
		_ = srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
		if third := remReadinessFlight(srv, "generator_rpc"); third != fresh {
			t.Fatalf("readiness started a third generator_rpc run")
		}
		if runs := remReadinessRunCount(srv, "generator_rpc"); runs != readinessMaxRunsPerProbe {
			t.Fatalf("generator_rpc runs = %d, want %d", runs, readinessMaxRunsPerProbe)
		}
		backend.release()
		remAwaitReadinessFlightDone(t, srv, "generator_rpc")
	})

	t.Run("a real failure clears the last result", func(t *testing.T) {
		srv, backend := remReadinessServer(t, true)
		warm := srv.systemReadinessWithin(context.Background(), time.Second)
		_ = assertReadinessCheck(t, warm, "generator_rpc", readinessStatusReady)
		remAwaitReadinessFlightDone(t, srv, "generator_rpc")

		// A completed failure that is not a timeout answers at once and
		// replaces the cached ready result.
		backend.down.Store(true)
		failed := srv.systemReadinessWithin(context.Background(), time.Second)
		genFailed := assertReadinessCheck(t, failed, "generator_rpc", readinessStatusNotReady)
		if _, cached := genFailed.Details["cached_grace"]; cached {
			t.Fatalf("real failure answered from the cache: %#v", genFailed.Details)
		}
		remAwaitReadinessFlightDone(t, srv, "generator_rpc")

		// A slow probe after it has no ready result to fall back on.
		backend.down.Store(false)
		backend.hold()
		slow := srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
		genSlow := assertReadinessCheck(t, slow, "generator_rpc", readinessStatusNotReady)
		if genSlow.Details["reason"] != "probe_timeout" || genSlow.Details["cached_grace"] == true {
			t.Fatalf("slow probe after a real failure = %#v, want not_ready probe_timeout", genSlow.Details)
		}
		backend.release()
		remAwaitReadinessFlightDone(t, srv, "generator_rpc")
	})
}

// remSlowSettingsStore answers the metadata-store readiness read after delay.
type remSlowSettingsStore struct {
	*storage.SQLiteStore
	delay time.Duration
}

func (s *remSlowSettingsStore) GetSettingContext(ctx context.Context, key string) (string, error) {
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return s.SQLiteStore.GetSettingContext(ctx, key)
}

// SO-53 review M1: under scale-out a settings read slower than the 2 s
// baseline sub-probe timeout still completes in the background and refreshes
// the metadata_store result.
func TestScaleOutRemSO53SlowMetadataReadCompletesInBackground(t *testing.T) {
	srv, _ := remReadinessServer(t, true)
	sqlite, ok := srv.store.(*storage.SQLiteStore)
	if !ok {
		t.Fatalf("store type %T, want *storage.SQLiteStore", srv.store)
	}
	srv.store = &remSlowSettingsStore{SQLiteStore: sqlite, delay: defaultMetadataReadinessProbeTimeout + 500*time.Millisecond}

	first := srv.systemReadinessWithin(context.Background(), 100*time.Millisecond)
	_ = assertReadinessCheck(t, first, "metadata_store", readinessStatusNotReady)
	remAwaitReadinessFlightDone(t, srv, "metadata_store")
	next := srv.systemReadinessWithin(context.Background(), 100*time.Millisecond)
	meta := assertReadinessCheck(t, next, "metadata_store", readinessStatusReady)
	if meta.Details["cached_grace"] != true {
		t.Fatalf("metadata_store details = %#v, want the completed slow read's result (cached_grace)", meta.Details)
	}
}

// remFlakyRemoteCache reports itself as Redis and can fail its ping with a
// driver timeout.
type remFlakyRemoteCache struct {
	*memoryCacheBackend
	timeout atomic.Bool
}

func (c *remFlakyRemoteCache) Ping(ctx context.Context) error {
	if c.timeout.Load() {
		return context.DeadlineExceeded
	}
	return c.memoryCacheBackend.Ping(ctx)
}

func (c *remFlakyRemoteCache) Info() CacheBackendInfo {
	info := c.memoryCacheBackend.Info()
	info.Backend = cacheBackendRedis
	return info
}

// SO-53 review L4: a completed degraded result (a Redis ping that timed out)
// stands; it is not replaced by an older cached ready result.
func TestScaleOutRemSO53CompletedDegradedResultIsNotReplacedByCache(t *testing.T) {
	srv, _ := remReadinessServer(t, true)
	cache := &remFlakyRemoteCache{memoryCacheBackend: newMemoryCacheBackend(cacheRuntimeConfig{})}
	srv.cache = cache

	warm := srv.systemReadinessWithin(context.Background(), time.Second)
	_ = assertReadinessCheck(t, warm, "cache_backend", readinessStatusReady)
	remAwaitReadinessFlightDone(t, srv, "cache_backend")

	cache.timeout.Store(true)
	slow := srv.systemReadinessWithin(context.Background(), time.Second)
	check := assertReadinessCheck(t, slow, "cache_backend", readinessStatusDegraded)
	if check.Details["reason"] != "probe_timeout" || check.Details["cached_grace"] == true {
		t.Fatalf("cache_backend details = %#v, want the completed degraded probe_timeout result", check.Details)
	}
}

// SO-53 review L5: server shutdown cancels the background readiness runs,
// and none starts afterwards.
func TestScaleOutRemSO53BackgroundRunsStopAtShutdown(t *testing.T) {
	srv, backend := remReadinessServer(t, true)
	backend.hold()
	_ = srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
	run := remReadinessFlight(srv, "generator_rpc")
	if run == nil {
		t.Fatal("expected a generator_rpc background run in flight")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.shutdown(shutdownCtx); err != nil {
		t.Logf("shutdown: %v", err)
	}
	select {
	case <-run.done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not end the held background readiness run")
	}
	after := srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
	gen := assertReadinessCheck(t, after, "generator_rpc", readinessStatusNotReady)
	if gen.Details["reason"] != "probe_canceled" {
		t.Fatalf("generator_rpc after shutdown = %#v, want probe_canceled", gen.Details)
	}
	srv.readinessCacheMu.Lock()
	flights, runs := len(srv.readinessProbeFlights), len(srv.readinessProbeRuns)
	srv.readinessCacheMu.Unlock()
	if flights != 0 || runs != 0 {
		t.Fatalf("after shutdown: %d flights and %d runs, want none", flights, runs)
	}
}

// remRegistryStore can fail the live controller list.
type remRegistryStore struct {
	*multiSlotMemoryLeaseStore
	failList atomic.Bool
}

func (s *remRegistryStore) ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error) {
	if s.failList.Load() {
		return nil, errors.New("controller registry unavailable")
	}
	return s.multiSlotMemoryLeaseStore.ListLiveControllerInstancesContext(ctx)
}

// SO-72 review M2, L7, L8: a slot listed only by a live instance row counts
// as failed when it does not answer; an unreadable controller list marks the
// list and the status partial; controller IDs reach system administrators
// only.
func TestScaleOutRemSO72ReviewInstanceOnlySlotsRegistryFailureAndRedaction(t *testing.T) {
	store, _, primary, worker, _ := setupWP25Cluster(t, func(auth *AuthSettings) {
		auth.Mode = authModeTrustedHeaders
	})
	const projectID = "proj-rem-so72-review"
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: "SO72 review", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	slot0, slot1, slot2 := 0, 1, 2
	upsertWP25InstanceRecord(t, store, primary.srv, &slot0, "accepting", 100)
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 100)
	// Slot 2 is listed only by a live instance row: no lease holder resolves.
	registry, ok := storage.Store(store).(controllerInstanceStore)
	if !ok {
		t.Fatal("store does not implement controllerInstanceStore")
	}
	if _, err := registry.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID: "rem-instance-only-2", ProcessNonce: "rem-nonce-2", InternalAddr: "127.0.0.1:1",
		BuildVersion: "2.5.0-test", BuildCommit: "remtest", ExecutionSlot: &slot2,
		State: "accepting", WrappingKeyStatus: "healthy", LoadScoreMilli: 100,
	}, 30*time.Second); err != nil {
		t.Fatalf("UpsertControllerInstanceContext(slot 2): %v", err)
	}
	wrapped := &remRegistryStore{multiSlotMemoryLeaseStore: store}
	primary.srv.store = wrapped

	var failSlots sync.Map
	primary.srv.runner.peerCommandCaller = func(_ context.Context, slot int, _ string, _ any, respOut any, _ int64) (int, error) {
		if _, fail := failSlots.Load(slot); fail {
			return 0, errors.New("peer unreachable")
		}
		switch out := respOut.(type) {
		case *internalListBrowserRecordingsResponse:
			out.Sessions = []*BrowserRecordingSession{{ID: "br-slot-" + strconv.Itoa(slot), ProjectID: projectID, Status: BrowserRecordingStopped, StartedAt: now}}
		case *internalBrowserRecorderInstallResponse:
			out.Install = recordbridge.InstallSnapshot{Status: "idle"}
			out.Available = true
		}
		return http.StatusOK, nil
	}

	// M2: the instance-only slot 2 does not answer and is reported, named by
	// its instance row.
	failSlots.Store(2, true)
	_, failures := primary.srv.listPeerBrowserRecordingsDetailed(context.Background(), projectID)
	if len(failures) != 1 || failures[0].Slot != 2 || failures[0].ControllerID != "rem-instance-only-2" {
		t.Fatalf("instance-only slot failures = %+v, want slot 2 (rem-instance-only-2)", failures)
	}
	// Round 2 L3: the install fan-out names it the same way.
	_, installFailures := primary.srv.aggregateBrowserRecorderInstallDetailed(context.Background(), recordbridge.InstallSnapshot{Status: "installed"})
	if len(installFailures) != 1 || installFailures[0].Slot != 2 || installFailures[0].ControllerID != "rem-instance-only-2" {
		t.Fatalf("instance-only slot install failures = %+v, want slot 2 (rem-instance-only-2)", installFailures)
	}
	failSlots.Delete(2)

	// M2/L7: an unreadable controller list marks the list and the install
	// fan-out partial; the lease-held slot 1 is still asked and listed.
	wrapped.failList.Store(true)
	sessions, failures := primary.srv.listPeerBrowserRecordingsDetailed(context.Background(), projectID)
	if len(failures) != 1 || failures[0].Slot != -1 || failures[0].Reason != recordbridge.PeerFailureRegistryUnavailable {
		t.Fatalf("registry-failure list failures = %+v, want the registry entry", failures)
	}
	if len(sessions) != 1 || sessions[0].ID != "br-slot-1" {
		t.Fatalf("registry-failure list sessions = %+v, want slot 1's recording", sessions)
	}
	_, installFailures = primary.srv.aggregateBrowserRecorderInstallDetailed(context.Background(), recordbridge.InstallSnapshot{Status: "installed"})
	if len(installFailures) != 1 || installFailures[0].Reason != recordbridge.PeerFailureRegistryUnavailable {
		t.Fatalf("registry-failure install failures = %+v, want the registry entry", installFailures)
	}
	wrapped.failList.Store(false)

	// Round 2 L4: a lease-store outage (every slot's lease unreadable) is one
	// failure entry, not one per slot; the instance-listed slots 1 and 2 are
	// still asked and listed.
	maxSlots := max(primary.srv.effectiveMaxSlots(), primary.srv.maxTrackedScaleOutSlots())
	if maxSlots < 4 {
		t.Fatalf("max slots = %d, want a slot beyond the instance rows", maxSlots)
	}
	restoreLeases := remSimulateLeaseOutage(t, primary.srv, maxSlots)
	sessions, failures = primary.srv.listPeerBrowserRecordingsDetailed(context.Background(), projectID)
	wantLease := []recordbridge.PeerControllerFailure{{Slot: -1, Reason: recordbridge.PeerFailureLeaseStateUnavailable}}
	if !reflect.DeepEqual(failures, wantLease) {
		t.Fatalf("lease-outage list failures = %+v, want one lease_state_unavailable entry", failures)
	}
	if len(sessions) != 2 {
		t.Fatalf("lease-outage list sessions = %+v, want slots 1 and 2", sessions)
	}
	_, installFailures = primary.srv.aggregateBrowserRecorderInstallDetailed(context.Background(), recordbridge.InstallSnapshot{Status: "installed"})
	if !reflect.DeepEqual(installFailures, wantLease) {
		t.Fatalf("lease-outage install failures = %+v, want one lease_state_unavailable entry", installFailures)
	}
	outageRec := httptest.NewRecorder()
	adminCtx := context.WithValue(context.Background(), authUserContextKey{}, &AuthenticatedUser{ID: "admin", GlobalRoles: map[string]struct{}{RoleSystemAdmin: {}}})
	primary.srv.handleRecorderStatus(outageRec, httptest.NewRequest(http.MethodGet, "/api/v1/recorder/status?project_id="+projectID, nil).WithContext(adminCtx))
	var outageStatus remSessionsRecorderStatusBody
	if err := json.Unmarshal(outageRec.Body.Bytes(), &outageStatus); err != nil {
		t.Fatalf("decode lease-outage status: %v %s", err, outageRec.Body.String())
	}
	if !outageStatus.Browser.Partial || !reflect.DeepEqual(outageStatus.Browser.FailedControllers, wantLease) {
		t.Fatalf("lease-outage status = %+v, want partial with one lease_state_unavailable entry", outageStatus.Browser)
	}
	restoreLeases()

	// Round 2 L4: the serial lease scan stops at the fan-out deadline; slots
	// it did not reach are reported as unreadable instead of being skipped.
	ended, cancelEnded := context.WithCancel(context.Background())
	cancelEnded()
	_, failures = primary.srv.listPeerBrowserRecordingsDetailed(ended, projectID)
	if !remHasFailureReason(failures, recordbridge.PeerFailureLeaseStateUnavailable) {
		t.Fatalf("list failures past the deadline = %+v, want lease_state_unavailable", failures)
	}
	_, installFailures = primary.srv.aggregateBrowserRecorderInstallDetailed(ended, recordbridge.InstallSnapshot{Status: "installed"})
	if !remHasFailureReason(installFailures, recordbridge.PeerFailureLeaseStateUnavailable) {
		t.Fatalf("install failures past the deadline = %+v, want lease_state_unavailable", installFailures)
	}

	// L8: controller IDs only for system administrators.
	failSlots.Store(1, true)
	viewer := &AuthenticatedUser{ID: "viewer", GlobalRoles: map[string]struct{}{RoleViewer: {}}}
	admin := &AuthenticatedUser{ID: "admin", GlobalRoles: map[string]struct{}{RoleSystemAdmin: {}}}
	recordingsKey := &AuthenticatedServiceAccount{ID: "sa-recordings", Scopes: []string{"recordings:read"}}
	systemKey := &AuthenticatedServiceAccount{ID: "sa-system", Scopes: []string{"recordings:read", "system:read"}}
	for _, tc := range []struct {
		name    string
		user    *AuthenticatedUser
		account *AuthenticatedServiceAccount
		wantID  bool
	}{
		{"viewer", viewer, nil, false},
		{"admin", admin, nil, true},
		// L1: an administrator's API key needs system:read, as
		// GET /api/v1/system/controllers does.
		{"admin key without system:read", admin, recordingsKey, false},
		{"admin key with system:read", admin, systemKey, true},
	} {
		ctx := context.WithValue(context.Background(), authUserContextKey{}, tc.user)
		if tc.account != nil {
			ctx = context.WithValue(ctx, authServiceAccountContextKey{}, tc.account)
		}
		listRec := httptest.NewRecorder()
		primary.srv.recordingHTTPService().HandleListBrowserRecordings(listRec,
			httptest.NewRequest(http.MethodGet, "/api/v1/browser-recorder/sessions?project_id="+projectID, nil).WithContext(ctx))
		var list remSessionsRecorderListBody
		if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
			t.Fatalf("decode list for %s: %v %s", tc.name, err, listRec.Body.String())
		}
		statusRec := httptest.NewRecorder()
		primary.srv.handleRecorderStatus(statusRec,
			httptest.NewRequest(http.MethodGet, "/api/v1/recorder/status?project_id="+projectID, nil).WithContext(ctx))
		var status remSessionsRecorderStatusBody
		if err := json.Unmarshal(statusRec.Body.Bytes(), &status); err != nil {
			t.Fatalf("decode status for %s: %v %s", tc.name, err, statusRec.Body.String())
		}
		for name, got := range map[string][]recordbridge.PeerControllerFailure{"list": list.FailedControllers, "status": status.Browser.FailedControllers} {
			if len(got) == 0 || got[0].Slot != 1 {
				t.Fatalf("%s failures for %s = %+v, want slot 1", name, tc.name, got)
			}
			if hasID := got[0].ControllerID != ""; hasID != tc.wantID {
				t.Fatalf("%s failures for %s = %+v, want controller ID shown=%v", name, tc.name, got, tc.wantID)
			}
		}
	}
}

// remSimulateLeaseOutage makes every peer slot's lease read as unavailable,
// as a lease-store outage does, by holding that answer in each slot's shared
// lease observation. The returned func ends the outage.
func remSimulateLeaseOutage(t *testing.T, srv *Server, maxSlots int) func() {
	t.Helper()
	for slot := 1; slot < maxSlots; slot++ {
		leaseName, err := storage.ExecutionLeaseNameForSlot(slot)
		if err != nil {
			t.Fatalf("ExecutionLeaseNameForSlot(%d): %v", slot, err)
		}
		observer := srv.executionLeaseObserverForSlot(slot)
		observer.mu.Lock()
		observer.seq++
		observer.last = ExecutionLeaseObservation{State: executionLeaseStateUnavailable, ObservedAt: time.Now().UTC()}
		observer.leaseName = leaseName
		observer.readAt = time.Now().Add(time.Hour)
		observer.valid = true
		observer.mu.Unlock()
	}
	return func() {
		for slot := 1; slot < maxSlots; slot++ {
			observer := srv.executionLeaseObserverForSlot(slot)
			observer.mu.Lock()
			observer.seq++
			observer.valid = false
			observer.mu.Unlock()
		}
	}
}

func remHasFailureReason(failures []recordbridge.PeerControllerFailure, reason string) bool {
	for _, failure := range failures {
		if failure.Slot == -1 && failure.Reason == reason {
			return true
		}
	}
	return false
}
