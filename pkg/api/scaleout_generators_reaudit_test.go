package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
)

// partitionReadStore wraps a store so a test can stall or fail the reads a
// slot target partition makes.
type partitionReadStore struct {
	storage.Store
	mu          sync.Mutex
	metadataErr error
	block       chan struct{}
	entered     chan struct{}
	enteredOnce sync.Once
	// workerPools are worker-slot pools SQLite cannot store (they need
	// PostgreSQL); they are listed as if stored.
	workerPools    []*storage.FleetPool
	workerMetadata []*storage.GeneratorMetadata
	// blockFirstOnly stalls only the first metadata read; calls counts reads.
	blockFirstOnly bool
	calls          atomic.Int32
}

func (p *partitionReadStore) ListFleetPools(limit, offset int) ([]*storage.FleetPool, error) {
	pools, err := p.Store.ListFleetPools(limit, offset)
	if err != nil {
		return nil, err
	}
	return append(pools, p.workerPools...), nil
}

func (p *partitionReadStore) ListGeneratorMetadata(limit, offset int) ([]*storage.GeneratorMetadata, error) {
	p.mu.Lock()
	err, block := p.metadataErr, p.block
	p.mu.Unlock()
	if n := p.calls.Add(1); p.blockFirstOnly && n > 1 {
		block = nil
	}
	if block != nil {
		p.enteredOnce.Do(func() { close(p.entered) })
		<-block
	}
	if err != nil {
		return nil, err
	}
	metadata, err := p.Store.ListGeneratorMetadata(limit, offset)
	if err != nil {
		return nil, err
	}
	return append(metadata, p.workerMetadata...), nil
}

func newScaleOutBindServer(t *testing.T) (*Server, *storage.SQLiteStore, *distributedExecutionBackend) {
	t.Helper()
	srv, rawStore := newTimeslotServer(t)
	st := rawStore.(*storage.SQLiteStore)
	srv.scaleOutEnabled = true
	srv.scaleOutMaxSlots = 3
	backend := newDistributedExecutionBackend(nil, time.Second, func(context.Context, string) (generatorClient, error) {
		return nil, errors.New("unreachable")
	})
	srv.runner.execution = backend
	srv.generatorDiscovery = newGeneratorDiscovery(nil, nil, backend)
	srv.runner.setLiveSlotForTest(0)
	return srv, st, backend
}

// TestSO68TermLossClearNeverWaitsOnPartitionStoreReads: the term-loss clear
// takes slotTargetBindMu first. A partition computation stalled on the store
// must not hold it, and the stale computation must not re-apply targets after
// the clear.
func TestSO68TermLossClearNeverWaitsOnPartitionStoreReads(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.rawGeneratorTargets = []string{"10.80.0.1:9090"}
	stall := &partitionReadStore{Store: srv.store, block: make(chan struct{}), entered: make(chan struct{})}
	srv.store = stall
	bindDone := make(chan error, 1)
	go func() { bindDone <- srv.bindAndValidateSlotGeneratorTargets(0) }()
	select {
	case <-stall.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("bind never reached the store")
	}
	cleared := make(chan struct{})
	go func() {
		srv.clearBoundSlotGeneratorTargets()
		close(cleared)
	}()
	select {
	case <-cleared:
	case <-time.After(2 * time.Second):
		close(stall.block)
		<-bindDone
		t.Fatal("SO-68: term-loss clear waited on a partition computation's store read")
	}
	close(stall.block)
	if err := <-bindDone; !errors.Is(err, errSlotTargetBindSuperseded) {
		t.Fatalf("bind overtaken by a term-loss clear = %v, want errSlotTargetBindSuperseded", err)
	}
	for _, spec := range backend.configuredTargetSpecs() {
		if spec.Address == "10.80.0.1:9090" {
			t.Fatal("SO-68: a computation started before the term-loss clear re-applied its targets after it")
		}
	}
}

// TestSO68PartitionComputationIsBounded: a stalled store read ends the bind
// with an error after slotTargetPartitionTimeout and keeps the old binding.
func TestSO68PartitionComputationIsBounded(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.rawGeneratorTargets = []string{"10.80.0.2:9090"}
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("initial bind: %v", err)
	}
	previous := slotTargetPartitionTimeout
	slotTargetPartitionTimeout = 100 * time.Millisecond
	t.Cleanup(func() { slotTargetPartitionTimeout = previous })
	stall := &partitionReadStore{Store: srv.store, block: make(chan struct{}), entered: make(chan struct{})}
	srv.store = stall
	defer close(stall.block)
	srv.rawGeneratorTargets = nil
	started := time.Now()
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err == nil {
		t.Fatal("expected a bounded bind to fail on a stalled store")
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("bind took %s, want about the partition timeout", elapsed)
	}
	found := false
	for _, spec := range backend.configuredTargetSpecs() {
		found = found || spec.Address == "10.80.0.2:9090"
	}
	if !found {
		t.Fatal("a failed computation must keep the previous binding")
	}
}

// TestSO69PartitionReadErrorKeepsExclusionList: a metadata read error must not
// shrink the exclusion list (fail closed: keep the previous partition).
func TestSO69PartitionReadErrorKeepsExclusionList(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	poolID := "p-so69"
	srv.store = &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{{ID: poolID, Name: poolID, CloudProvider: "static", ExecutionSlot: 1, Status: "active", Members: []*storage.FleetPoolMember{}}},
		workerMetadata: []*storage.GeneratorMetadata{{GeneratorID: "g-so69", Target: "10.81.0.1:9090", FleetPoolID: &poolID}}}
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("initial bind: %v", err)
	}
	key := canonicalGeneratorTargetKey("10.81.0.1:9090")
	disallowed := func() bool {
		srv.generatorDiscovery.mu.Lock()
		defer srv.generatorDiscovery.mu.Unlock()
		_, ok := srv.generatorDiscovery.disallowed[key]
		return ok
	}
	if !disallowed() {
		t.Fatal("slot 1's metadata-only pool member must be excluded from slot 0 discovery")
	}
	failing := srv.store.(*partitionReadStore)
	failing.mu.Lock()
	failing.metadataErr = errors.New("metadata read failed")
	failing.mu.Unlock()
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err == nil {
		t.Fatal("SO-69: a metadata read error must fail the partition")
	}
	if !disallowed() {
		t.Fatal("SO-69: a metadata read error shrank the exclusion list")
	}
}

// TestSO70TermLossKeepsReverseSessionsWithScaleOutOff: with scale-out off a
// term loss (including an in-place rotation) leaves reverse sessions and
// enrolled targets alone, as before scale-out; with it on they are dropped.
func TestSO70TermLossKeepsReverseSessionsWithScaleOutOff(t *testing.T) {
	for _, scaleOut := range []bool{false, true} {
		srv, _ := newTimeslotServer(t)
		srv.scaleOutEnabled = scaleOut
		registry := generatorrpc.NewReverseRegistry()
		srv.reverseGenerators = registry
		backend := newDistributedExecutionBackend([]string{"10.82.0.1:9090"}, time.Second, func(context.Context, string) (generatorClient, error) {
			return nil, errors.New("unreachable")
		})
		srv.runner.execution = backend
		local, remote := net.Pipe()
		t.Cleanup(func() { _ = local.Close(); _ = remote.Close() })
		if _, err := registry.Register("gen-so70", local); err != nil {
			t.Fatalf("register: %v", err)
		}
		srv.addReverseTargetSession("et-so70", "gen-so70")
		backend.AddTarget(generatorrpc.ReverseTargetPrefix + "gen-so70")

		srv.clearBoundSlotGeneratorTargets()

		enrolled := false
		for _, spec := range backend.configuredTargetSpecs() {
			enrolled = enrolled || strings.HasPrefix(spec.Address, generatorrpc.ReverseTargetPrefix)
		}
		if scaleOut {
			if registry.Connected("gen-so70") || enrolled {
				t.Fatalf("scale-out on: term loss must drop reverse sessions (connected=%v enrolled=%v)", registry.Connected("gen-so70"), enrolled)
			}
			continue
		}
		if !registry.Connected("gen-so70") || !enrolled {
			t.Fatalf("SO-70 scale-out off: term loss dropped reverse state (connected=%v enrolled=%v)", registry.Connected("gen-so70"), enrolled)
		}
	}
}

func so56Resolver() *fakeHostResolver {
	return &fakeHostResolver{hosts: map[string][]string{
		"gen-headless.gen.svc": {"10.90.0.5", "10.90.0.6"},
		"gen-pod-0.gen.svc":    {"10.90.0.5"},
		"gen-pod-1.gen.svc":    {"10.90.0.6"},
	}}
}

// TestSO56DisjointnessComparesResolvedEndpoints: a pod one slot reaches
// through a dns:// fleet (or by name) is the same generator another slot lists
// by IP, and the reverse.
func TestSO56DisjointnessComparesResolvedEndpoints(t *testing.T) {
	srv, st, _ := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = so56Resolver()
	srv.rawGeneratorTargets = []string{"dns://gen-headless.gen.svc:9090"}

	// Slot 1 lists slot 0's discovered pod by IP.
	if _, err := srv.validateCandidateSlotTargetDisjointness(1, []string{"10.90.0.5:9090"}, "", ""); err == nil {
		t.Fatal("SO-56: a slot-1 IP inside slot 0's dns:// fleet passed disjointness")
	}
	// Slot 1 lists it by its pod name.
	if _, err := srv.validateCandidateSlotTargetDisjointness(1, []string{"gen-pod-1.gen.svc:9090"}, "", ""); err == nil {
		t.Fatal("SO-56: a slot-1 pod name resolving into slot 0's dns:// fleet passed disjointness")
	}
	// An unrelated address still passes.
	if _, err := srv.validateCandidateSlotTargetDisjointness(1, []string{"10.90.9.9:9090"}, "", ""); err != nil {
		t.Fatalf("unrelated target refused: %v", err)
	}

	// A slot-0 pool lists a pod by IP; slot 1 names it.
	srv.rawGeneratorTargets = nil
	if err := st.CreateFleetPoolWithMembers(&storage.FleetPool{ID: "p-so56-s0", Name: "p-so56-s0", CloudProvider: "static", ExecutionSlot: 0, Status: "active"},
		[]*storage.FleetPoolMember{{ID: "m-so56", PoolID: "p-so56-s0", GeneratorID: "g-so56", Target: "10.90.0.5:9090", Status: "ready"}}); err != nil {
		t.Fatalf("create pool: %v", err)
	}
	if _, err := srv.validateCandidateSlotTargetDisjointness(1, []string{"gen-pod-0.gen.svc:9090"}, "", ""); err == nil {
		t.Fatal("SO-56: a slot-1 name resolving to a slot-0 pool IP passed disjointness")
	}

	// Scale-out off: unchanged (no validation at all).
	srv.scaleOutEnabled = false
	if _, err := srv.validateCandidateSlotTargetDisjointness(1, []string{"gen-pod-0.gen.svc:9090"}, "", ""); err != nil {
		t.Fatalf("scale-out off must not validate: %v", err)
	}
}

// TestSO56PartitionExcludesOtherSlotsResolvedAddresses: discovery's exclusion
// list is keyed by IP; another slot's member named by DNS must land in it
// resolved, so slot 0's dns:// fleet never admits that pod.
func TestSO56PartitionExcludesOtherSlotsResolvedAddresses(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = so56Resolver()
	srv.rawGeneratorTargets = []string{"dns://gen-headless.gen.svc:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{{ID: "p-so56-s1", Name: "p-so56-s1", CloudProvider: "static", ExecutionSlot: 1, Status: "active",
		Members: []*storage.FleetPoolMember{{ID: "m-so56-1", PoolID: "p-so56-s1", GeneratorID: "g-so56-1", Target: "gen-pod-0.gen.svc:9090", Status: "ready"}}}}}
	partition, err := srv.computeSlotTargetPartition(0)
	if err != nil {
		t.Fatalf("partition: %v", err)
	}
	if _, ok := partition.otherSlotAddresses["10.90.0.5:9090"]; !ok {
		t.Fatalf("SO-56: slot 1's named member's address missing from slot 0's exclusion list: %v", partition.otherSlotAddresses)
	}
	worker, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition 1: %v", err)
	}
	// SO-43: slot 0 keeps the generator; slot 1 reports the overlap and
	// refuses its member instead of failing its whole bind.
	if len(worker.yieldConflicts) == 0 || len(worker.staticTargets) != 0 {
		t.Fatalf("SO-56/SO-43: slot 1 must report the overlap with slot 0's dns:// fleet and refuse the member (yielded=%v static=%v)", worker.yieldConflicts, worker.staticTargets)
	}
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("bind slot 0: %v", err)
	}
	for _, spec := range backend.configuredTargetSpecs() {
		if spec.Address == "10.90.0.5:9090" {
			t.Fatalf("SO-56: slot 0 discovery admitted slot 1's generator: %+v", backend.configuredTargetSpecs())
		}
	}
}

// TestSO56PoolMemberAddressCheckedAgainstSlotInventory: a pool member given
// by address (or name) that another slot has in its live inventory is refused
// with 409 by the pool API.
func TestSO56PoolMemberAddressCheckedAgainstSlotInventory(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = so56Resolver()
	srv.runner.liveInventoryMu.Lock()
	srv.runner.liveInventory = []GeneratorInventoryEntry{{GeneratorID: "disc-0", Target: "10.90.0.6:9090"}}
	srv.runner.liveInventoryAt = time.Now().UTC()
	srv.runner.liveInventoryMu.Unlock()
	member := []*storage.FleetPoolMember{{ID: "m", PoolID: "p-new", Target: "gen-pod-1.gen.svc:9090", Status: "ready"}}
	if _, err := srv.validateCandidatePoolMembersForSlot(1, member, "p-new", ""); err == nil {
		t.Fatal("SO-56: a member resolving to slot 0's inventory passed validation")
	}

	body := `{"name":"so56","cloud_provider":"static","execution_slot":1,"members":[{"target":"gen-pod-1.gen.svc:9090"}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fleet/pools", strings.NewReader(body))
	srv.handleCreateFleetPool(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("pool create = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "slot 0") {
		t.Fatalf("409 must name the owning slot: %s", rec.Body.String())
	}
}

// TestGeneratorDiscoveryKeepsLastKnownFleetAcrossTermChange: a DNS outage
// across a term change must not shrink the slot's fleet to its static entries
// when the same process re-acquires the same slot.
func TestGeneratorDiscoveryKeepsLastKnownFleetAcrossTermChange(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	resolver := &fakeHostResolver{hosts: map[string][]string{"gen-headless.gen.svc": {"10.91.0.1", "10.91.0.2"}}}
	srv.generatorDiscovery.resolver = resolver
	srv.rawGeneratorTargets = []string{"dns://gen-headless.gen.svc:9090"}
	countFleet := func() int {
		n := 0
		for _, spec := range backend.configuredTargetSpecs() {
			if strings.HasPrefix(spec.Address, "10.91.0.") {
				n++
			}
		}
		return n
	}
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if got := countFleet(); got != 2 {
		t.Fatalf("resolved fleet = %d, want 2 (%+v)", got, backend.configuredTargetSpecs())
	}
	srv.clearBoundSlotGeneratorTargets()
	if got := countFleet(); got != 0 {
		t.Fatalf("term loss must clear the fleet, got %d", got)
	}
	resolver.errs = map[string]error{"gen-headless.gen.svc": errors.New("dns outage")}
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("re-bind: %v", err)
	}
	if got := countFleet(); got != 2 {
		t.Fatalf("re-acquired slot during a DNS outage has %d of its 2 last-known generators", got)
	}
	// Another slot never inherits it.
	srv.clearBoundSlotGeneratorTargets()
	srv.rawGeneratorTargets = []string{"dns://gen-headless.gen.svc:9090", "dns://gen-headless-slot-{slot}.gen.svc:9090"}
	srv.runner.setLiveSlotForTest(1)
	_ = srv.bindAndValidateSlotGeneratorTargets(1)
	if got := countFleet(); got != 0 {
		t.Fatalf("slot 1 inherited slot 0's last-known fleet: %d", got)
	}
}

// TestSO68WorkerBindNotDiscardedByConcurrentSlot0Bind (review MEDIUM-2): a
// bind(0) on a worker (admin handlers, rebinds) must not discard the worker's
// own bind(1) that was computing at the same time, which would open admission
// with no targets.
func TestSO68WorkerBindNotDiscardedByConcurrentSlot0Bind(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.runner.setLiveSlotForTest(1)
	stall := &partitionReadStore{Store: srv.store, block: make(chan struct{}), entered: make(chan struct{}), blockFirstOnly: true,
		workerPools: []*storage.FleetPool{{ID: "p-m2", Name: "p-m2", CloudProvider: "static", ExecutionSlot: 1, Status: "active",
			Members: []*storage.FleetPoolMember{{ID: "m-m2", PoolID: "p-m2", GeneratorID: "g-m2", Target: "10.83.0.1:9090", Status: "ready"}}}}}
	srv.store = stall
	workerBind := make(chan error, 1)
	go func() { workerBind <- srv.bindAndValidateSlotGeneratorTargets(1) }()
	select {
	case <-stall.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("worker bind never reached the store")
	}
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("bind(0) on a worker: %v", err)
	}
	close(stall.block)
	if err := <-workerBind; err != nil {
		t.Fatalf("worker bind: %v", err)
	}
	found := false
	for _, spec := range backend.configuredTargetSpecs() {
		found = found || spec.Address == "10.83.0.1:9090"
	}
	if !found {
		t.Fatalf("MEDIUM-2: a concurrent bind(0) discarded the worker's own bind(1): %+v", backend.configuredTargetSpecs())
	}
}

// TestSO68StalledStoreHoldsOneComputationPerSlot (review LOW-1): repeated
// binds against a stalled store time out without starting a new store read
// (and goroutine) each time.
func TestSO68StalledStoreHoldsOneComputationPerSlot(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	previous := slotTargetPartitionTimeout
	slotTargetPartitionTimeout = 50 * time.Millisecond
	t.Cleanup(func() { slotTargetPartitionTimeout = previous })
	stall := &partitionReadStore{Store: srv.store, block: make(chan struct{}), entered: make(chan struct{})}
	srv.store = stall
	for i := 0; i < 5; i++ {
		if _, err := srv.computeSlotTargetPartitionBounded(0); err == nil {
			t.Fatal("expected a timeout on a stalled store")
		}
	}
	if got := stall.calls.Load(); got != 1 {
		t.Fatalf("LOW-1: %d concurrent store reads for one slot during a stall, want 1", got)
	}
	close(stall.block)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := srv.computeSlotTargetPartitionBounded(0); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("partition never recovered after the stall ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type so56CountingResolver struct {
	mu    sync.Mutex
	hosts map[string][]string
	fail  bool
	err   error // returned instead of the generic outage error when set
	block chan struct{}
	calls int
}

func (r *so56CountingResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	r.mu.Lock()
	r.calls++
	fail, block := r.fail, r.block
	r.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if fail {
		r.mu.Lock()
		err := r.err
		r.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("dns outage")
	}
	addrs, ok := r.hosts[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	return addrs, nil
}

func (r *so56CountingResolver) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// TestSO56NameResolutionCachedAndKeepsLastGood (review MEDIUM-1): the
// partition runs every second, so names are cached server-wide, a stale name
// is served while a background lookup refreshes it (the tick never waits on
// DNS), and a failed refresh keeps the last good addresses instead of
// shrinking the exclusion set.
func TestSO56NameResolutionCachedAndKeepsLastGood(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	resolver := &so56CountingResolver{hosts: map[string][]string{"gen-pod-0.gen.svc": {"10.90.0.5"}}}
	srv.generatorDiscovery.resolver = resolver
	srv.store = &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{{ID: "p-m1", Name: "p-m1", CloudProvider: "static", ExecutionSlot: 1, Status: "active",
		Members: []*storage.FleetPoolMember{{ID: "m-m1", PoolID: "p-m1", GeneratorID: "g-m1", Target: "gen-pod-0.gen.svc:9090", Status: "ready"}}}}}
	excluded := func() bool {
		t.Helper()
		partition, err := srv.computeSlotTargetPartition(0)
		if err != nil {
			t.Fatalf("partition: %v", err)
		}
		_, ok := partition.otherSlotAddresses["10.90.0.5:9090"]
		return ok
	}
	for i := 0; i < 3; i++ {
		if !excluded() {
			t.Fatalf("pass %d: resolved member address missing from the exclusion set", i)
		}
	}
	if got := resolver.callCount(); got != 1 {
		t.Fatalf("MEDIUM-1: %d lookups for 3 partitions within the cache TTL, want 1", got)
	}

	previous := generatorNameCacheTTL
	generatorNameCacheTTL = 0
	t.Cleanup(func() { generatorNameCacheTTL = previous })
	resolver.mu.Lock()
	resolver.fail, resolver.block = true, make(chan struct{})
	release := resolver.block
	resolver.mu.Unlock()
	started := time.Now()
	if !excluded() {
		t.Fatal("MEDIUM-1: a stale name must be served while it refreshes")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("MEDIUM-1: the partition waited %s on a stale name's lookup", elapsed)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for resolver.callCount() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	for i := 0; i < 3; i++ {
		if !excluded() {
			t.Fatalf("MEDIUM-1: a failed refresh shrank the exclusion set (pass %d)", i)
		}
	}
}

// TestGeneratorDiscoveryLastKnownFleetBoundedByAgeAndExclusions (review
// LOW-3): the retained fleet is not reused once it is older than its TTL, nor
// when the new partition's exclusion set is incomplete.
func TestGeneratorDiscoveryLastKnownFleetBoundedByAgeAndExclusions(t *testing.T) {
	run := func(t *testing.T, mutate func(srv *Server)) int {
		srv, _, backend := newScaleOutBindServer(t)
		resolver := &so56CountingResolver{hosts: map[string][]string{"gen-headless.gen.svc": {"10.92.0.1", "10.92.0.2"}}}
		srv.generatorDiscovery.resolver = resolver
		srv.rawGeneratorTargets = []string{"dns://gen-headless.gen.svc:9090"}
		if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
			t.Fatalf("bind: %v", err)
		}
		srv.clearBoundSlotGeneratorTargets()
		mutate(srv)
		srv.generatorDiscovery.resolver = &fakeHostResolver{errs: map[string]error{"gen-headless.gen.svc": errors.New("dns outage")}}
		if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
			t.Fatalf("re-bind: %v", err)
		}
		n := 0
		for _, spec := range backend.configuredTargetSpecs() {
			if strings.HasPrefix(spec.Address, "10.92.0.") {
				n++
			}
		}
		return n
	}
	t.Run("expired", func(t *testing.T) {
		previous := generatorDiscoveryRetainTTL
		generatorDiscoveryRetainTTL = 0
		t.Cleanup(func() { generatorDiscoveryRetainTTL = previous })
		if got := run(t, func(*Server) {}); got != 0 {
			t.Fatalf("LOW-3: reused a last-known fleet older than its TTL (%d targets)", got)
		}
	})
	t.Run("incomplete exclusions", func(t *testing.T) {
		got := run(t, func(srv *Server) {
			// Slot 1 now has a member whose name does not resolve, so slot
			// 0's exclusion set may miss its address.
			srv.store = &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{{ID: "p-l3", Name: "p-l3", CloudProvider: "static", ExecutionSlot: 1, Status: "active",
				Members: []*storage.FleetPoolMember{{ID: "m-l3", PoolID: "p-l3", GeneratorID: "g-l3", Target: "gen-unresolvable.gen.svc:9090", Status: "ready"}}}}}
		})
		if got != 0 {
			t.Fatalf("LOW-3: reused a last-known fleet under an incomplete exclusion set (%d targets)", got)
		}
	})
	t.Run("control", func(t *testing.T) {
		if got := run(t, func(*Server) {}); got != 2 {
			t.Fatalf("fresh retained fleet under complete exclusions = %d targets, want 2", got)
		}
	})
}

// TestSO55UnconfiguredLiveSlotIsNoOwner (review HIGH-1): worker slots acquire
// at the cluster-wide MAX(generation)+1, so a live slot that outranks a
// generator's generation is not its owner unless it is configured with it.
// Dead slot 2 raised gen-a to N; live slot 1 sits at N+3 but is configured
// with another generator only: slot 0 rotates above N, no fault.
func TestSO55UnconfiguredLiveSlotIsNoOwner(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "so55-unconfigured.db")
	ctx := context.Background()
	leaseName1, _ := storage.ExecutionLeaseNameForSlot(1)
	leaseName2, _ := storage.ExecutionLeaseNameForSlot(2)
	runner, _, _ := newAdoptionTestRunner(t)
	runner.testStore = store
	leadership := newExecutionLeadership(store, "owner-slot0")
	_ = leadership.tick()
	runner.leadership = leadership
	runner.durableExecutionFence = true
	slot0Owner, slot0Gen := leadership.executionLeaseTerm()
	if slot0Gen == 0 {
		t.Fatal("slot 0 not acquired")
	}
	now := time.Now().UTC()
	store.mu.Lock()
	store.leases[leaseName2] = storage.SchedulerLease{Name: leaseName2, OwnerID: "dead-2", Generation: slot0Gen + 2, ExpiresAt: now.Add(-time.Minute)}
	store.leases[leaseName1] = storage.SchedulerLease{Name: leaseName1, OwnerID: "live-1", Generation: slot0Gen + 5, ExpiresAt: now.Add(time.Minute)}
	store.mu.Unlock()
	backend := runner.execution.(*distributedExecutionBackend)
	backend.SetTargets([]string{"gen-a:9091"})
	backend.setOtherSlotTargetOwners(map[string][]int{canonicalGeneratorTargetKey("gen-z:9091"): {1}})

	stale := &generatorEpochTargetError{target: "gen-a:9091", err: &generatorExecutionEpochRejection{generation: slot0Gen, currentGeneration: slot0Gen + 2, message: "fenced"}}
	if !runner.recoverAheadGeneratorEpoch(ctx, slot0Gen, slot0Owner, stale) {
		t.Fatal("HIGH-1: slot 0 refused to rotate over a dead lineage's generation because an unrelated live slot outranks it")
	}
	if faults := backend.generatorOwnershipFaultTargets(); len(faults) != 0 {
		t.Fatalf("HIGH-1: unconfigured live slot raised a fault: %v", faults)
	}
}

// TestSO55FaultFollowsConfiguration (review HIGH-1 scenario A, LOW-4): a
// generator moved from live slot 1's configuration stops being contested on
// the next keeper pass even though slot 1 keeps running, and a fault is
// dropped as soon as the generator leaves this slot's own targets.
func TestSO55FaultFollowsConfiguration(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "so55-config.db")
	ctx := context.Background()
	leaseName1, _ := storage.ExecutionLeaseNameForSlot(1)
	runner, _, _ := newAdoptionTestRunner(t)
	runner.testStore = store
	leadership := newExecutionLeadership(store, "owner-slot0")
	_ = leadership.tick()
	runner.leadership = leadership
	runner.durableExecutionFence = true
	slot0Owner, slot0Gen := leadership.executionLeaseTerm()
	store.mu.Lock()
	store.leases[leaseName1] = storage.SchedulerLease{Name: leaseName1, OwnerID: "live-1", Generation: slot0Gen + 5, ExpiresAt: time.Now().UTC().Add(time.Minute)}
	store.mu.Unlock()
	backend := runner.execution.(*distributedExecutionBackend)
	backend.SetTargets([]string{"gen-a:9091"})
	owned := map[string][]int{canonicalGeneratorTargetKey("gen-a:9091"): {1}}
	backend.setOtherSlotTargetOwners(owned)
	contested := &generatorEpochTargetError{target: "gen-a:9091", err: &generatorExecutionEpochRejection{generation: slot0Gen, currentGeneration: slot0Gen + 5, message: "fenced"}}
	if runner.recoverAheadGeneratorEpoch(ctx, slot0Gen, slot0Owner, contested) {
		t.Fatal("slot 0 rotated over live, configured slot 1")
	}
	if len(backend.generatorOwnershipFaultTargets()) != 1 {
		t.Fatal("expected a fault for the configured, live owner")
	}
	// The generator moves off slot 1's configuration; slot 1 keeps running.
	backend.setOtherSlotTargetOwners(map[string][]int{})
	runner.refreshGeneratorOwnershipFaults(ctx)
	if faults := backend.generatorOwnershipFaultTargets(); len(faults) != 0 {
		t.Fatalf("HIGH-1: fault outlived the configuration that raised it while slot 1 lives: %v", faults)
	}

	// LOW-4: a fault is dropped when the generator leaves this slot's targets.
	backend.setOtherSlotTargetOwners(owned)
	if runner.recoverAheadGeneratorEpoch(ctx, slot0Gen, slot0Owner, contested) || len(backend.generatorOwnershipFaultTargets()) != 1 {
		t.Fatal("expected the fault again")
	}
	backend.SetTargets(nil)
	if faults := backend.generatorOwnershipFaultTargets(); len(faults) != 0 {
		t.Fatalf("LOW-4: fault for an unconfigured target survived SetTargets: %v", faults)
	}
}

// waitForLookups waits until the resolver has seen at least n lookups and
// the cache has settled (no refresh in flight).
func waitForLookups(t *testing.T, srv *Server, r *so56CountingResolver, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if r.callCount() >= n {
			srv.generatorNames.mu.Lock()
			busy := false
			for _, entry := range srv.generatorNames.entries {
				busy = busy || entry.refreshing
			}
			srv.generatorNames.mu.Unlock()
			if !busy {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("resolver saw %d lookups, want >= %d", r.callCount(), n)
}

func workerPoolStore(base storage.Store, id string, slot int, target string) *partitionReadStore {
	return &partitionReadStore{Store: base, workerPools: []*storage.FleetPool{{ID: id, Name: id, CloudProvider: "static", ExecutionSlot: slot, Status: "active",
		Members: []*storage.FleetPoolMember{{ID: "m-" + id, PoolID: id, GeneratorID: "g-" + id, Target: target, Status: "ready"}}}}}
}

// TestSO55OwnershipMatchesAcrossSpellings (R2-1): slot 0 names a generator,
// worker 1 lists the same pod by IP (and the reverse); the owner lookup by
// slot 0's own spelling must find slot 1.
func TestSO55OwnershipMatchesAcrossSpellings(t *testing.T) {
	cases := []struct {
		name, own, other string
	}{
		{"name here, IP there", "gen-x.gen.svc:9090", "10.0.0.5:9090"},
		{"IP here, name there", "10.0.0.5:9090", "gen-x.gen.svc:9090"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, backend := newScaleOutBindServer(t)
			srv.generatorDiscovery.resolver = &so56CountingResolver{hosts: map[string][]string{"gen-x.gen.svc": {"10.0.0.5"}}}
			srv.rawGeneratorTargets = []string{tc.own}
			srv.store = workerPoolStore(srv.store, "p-r21", 1, tc.other)
			if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
				t.Fatalf("bind: %v", err)
			}
			if owners := backend.otherSlotTargetOwners(tc.own); len(owners) != 1 || owners[0] != 1 {
				t.Fatalf("R2-1: owners of slot 0's %q = %v, want [1] (slot 1 lists %q)", tc.own, owners, tc.other)
			}
		})
	}
}

// newScaleOutRecoveryRunner is a slot-0 runner with scale-out on and slot 1
// live at slot0Gen+5 (slot 2 dead at slot0Gen+2).
func newScaleOutRecoveryRunner(t *testing.T) (*TestRunner, *multiSlotMemoryLeaseStore, *distributedExecutionBackend, string, uint64) {
	t.Helper()
	store := newMultiSlotMemoryLeaseStore(t, "r2-"+strings.ReplaceAll(t.Name(), "/", "-")+".db")
	leaseName1, _ := storage.ExecutionLeaseNameForSlot(1)
	leaseName2, _ := storage.ExecutionLeaseNameForSlot(2)
	runner, _, _ := newAdoptionTestRunner(t)
	runner.testStore = store
	leadership := newExecutionLeadership(store, "owner-slot0")
	_ = leadership.tick()
	runner.leadership = leadership
	runner.durableExecutionFence = true
	runner.scaleOutEnabled = true
	owner, gen := leadership.executionLeaseTerm()
	if gen == 0 {
		t.Fatal("slot 0 not acquired")
	}
	now := time.Now().UTC()
	store.mu.Lock()
	store.leases[leaseName1] = storage.SchedulerLease{Name: leaseName1, OwnerID: "live-1", Generation: gen + 5, ExpiresAt: now.Add(time.Minute)}
	store.leases[leaseName2] = storage.SchedulerLease{Name: leaseName2, OwnerID: "dead-2", Generation: gen + 2, ExpiresAt: now.Add(-time.Minute)}
	store.mu.Unlock()
	backend := runner.execution.(*distributedExecutionBackend)
	backend.SetTargets([]string{"gen-a:9091"})
	return runner, store, backend, owner, gen
}

// TestSO55UnverifiableConfigurationIsConservative (R2-2, R2-4): with
// scale-out on, a live slot whose controllers do not publish this
// controller's APEXLOAD_GENERATORS hash may be configured with the generator:
// slot 0 faults instead of rotating. Once that slot's configuration is
// visible and does not include the generator, the fault clears and slot 0
// rotates. A dead lineage never needs visibility. Before any partition is
// applied for the held slot, nothing rotates.
func TestSO55UnverifiableConfigurationIsConservative(t *testing.T) {
	ctx := context.Background()
	runner, _, backend, owner, gen := newScaleOutRecoveryRunner(t)
	overLive := &generatorEpochTargetError{target: "gen-a:9091", err: &generatorExecutionEpochRejection{generation: gen, currentGeneration: gen + 5, message: "fenced"}}
	// gen+2 is dead slot 2's generation, below live slot 1: rotatable once
	// ownership is known.
	overDead := &generatorEpochTargetError{target: "gen-a:9091", err: &generatorExecutionEpochRejection{generation: gen, currentGeneration: gen + 2, message: "fenced"}}

	// R2-4: no partition applied yet.
	if runner.recoverAheadGeneratorEpoch(ctx, gen, owner, overDead) {
		t.Fatal("R2-4: rotated before this slot's generator ownership was known")
	}

	backend.setSlotTargetOwnership(0, map[string][]int{}, map[int]bool{})
	if runner.recoverAheadGeneratorEpoch(ctx, gen, owner, overLive) {
		t.Fatal("R2-2: rotated over a live slot whose configuration is not visible")
	}
	if faults := backend.generatorOwnershipFaultTargets(); len(faults) != 1 {
		t.Fatalf("R2-2: faults = %v, want [gen-a:9091]", faults)
	}

	// Slot 1's configuration becomes visible and lacks gen-a.
	backend.setSlotTargetOwnership(0, map[string][]int{}, map[int]bool{1: true})
	runner.refreshGeneratorOwnershipFaults(ctx)
	if faults := backend.generatorOwnershipFaultTargets(); len(faults) != 0 {
		t.Fatalf("R2-2: fault outlived visible configuration: %v", faults)
	}
	if !runner.recoverAheadGeneratorEpoch(ctx, gen, owner, overLive) {
		t.Fatal("R2-2: did not rotate once slot 1 visibly lacks the generator")
	}
}

// TestSO55DeadLineageRotatesWithoutVisibility (R2-2 must not recreate the
// round-1 permanent fault): a generation only a dead lineage could hold
// rotates even when no other slot's configuration is visible.
func TestSO55DeadLineageRotatesWithoutVisibility(t *testing.T) {
	ctx := context.Background()
	runner, store, backend, owner, gen := newScaleOutRecoveryRunner(t)
	leaseName1, _ := storage.ExecutionLeaseNameForSlot(1)
	store.mu.Lock()
	row := store.leases[leaseName1]
	row.Generation = gen + 1 // live slot 1 below the generator's generation
	store.leases[leaseName1] = row
	store.mu.Unlock()
	stale := &generatorEpochTargetError{target: "gen-a:9091", err: &generatorExecutionEpochRejection{generation: gen, currentGeneration: gen + 2, message: "fenced"}}
	// R2-4: before a partition is applied for the held slot, not even a
	// dead lineage's generation is rotated over.
	if runner.recoverAheadGeneratorEpoch(ctx, gen, owner, stale) {
		t.Fatal("R2-4: rotated before this slot's generator ownership was known")
	}
	backend.setSlotTargetOwnership(0, map[string][]int{}, map[int]bool{})
	if !runner.recoverAheadGeneratorEpoch(ctx, gen, owner, stale) {
		t.Fatal("a dead lineage's generation must rotate without visibility")
	}
	if faults := backend.generatorOwnershipFaultTargets(); len(faults) != 0 {
		t.Fatalf("dead lineage faulted: %v", faults)
	}
}

// TestGeneratorConfigHashPublishedAndCompared (R2-2): the heartbeat publishes
// the APEXLOAD_GENERATORS hash (hidden from the API view), and only slots
// whose every live controller publishes the same hash are visible.
func TestGeneratorConfigHashPublishedAndCompared(t *testing.T) {
	srv, st, _ := newScaleOutBindServer(t)
	srv.rawGeneratorTargets = []string{"10.84.0.1:9090", " dns://gen.svc:9090 "}
	own := generatorConfigHash(srv.rawGeneratorTargets)
	if own != generatorConfigHash([]string{"dns://gen.svc:9090", "10.84.0.1:9090", ""}) {
		t.Fatal("hash must ignore order, whitespace and empty entries")
	}
	components := srv.heartbeatLoadComponents(map[string]float64{"cpu": 0.5})
	if components[generatorConfigHashComponent] != own || components["cpu"] != 0.5 {
		t.Fatalf("heartbeat components = %v", components)
	}
	if _, leaked := publicLoadComponents(components)[generatorConfigHashComponent]; leaked {
		t.Fatal("the configuration hash must not appear in the API view")
	}
	ctx := context.Background()
	upsert := func(id string, slot int, hash *float64) {
		components := map[string]float64{"cpu": 0.1}
		if hash != nil {
			components[generatorConfigHashComponent] = *hash
		}
		slotCopy := slot
		if _, err := st.UpsertControllerInstanceContext(ctx, storage.ControllerInstanceRecord{ID: id, ProcessNonce: "n-" + id, InternalAddr: id + ":8080", ExecutionSlot: &slotCopy, LoadComponents: components}, time.Minute); err != nil {
			t.Fatalf("upsert %s: %v", id, err)
		}
	}
	other := own + 1
	upsert("c-1", 1, &own)
	upsert("c-2", 2, &other)
	upsert("c-3", 3, nil)
	upsert("c-4a", 4, &own)
	upsert("c-4b", 4, &other)
	visible := srv.visibleGeneratorConfigSlots(ctx, 0)
	for slot, want := range map[int]bool{1: true, 2: false, 3: false, 4: false} {
		if visible[slot] != want {
			t.Fatalf("slot %d visible = %v, want %v (%v)", slot, visible[slot], want, visible)
		}
	}
}

// TestGeneratorNameCacheNotFoundIsAuthoritative (R2-3): a deleted name
// (NXDOMAIN) drops its old addresses at once instead of keeping them as
// last-good, so a reused IP never stays excluded or in conflict.
func TestGeneratorNameCacheNotFoundIsAuthoritative(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	resolver := &so56CountingResolver{hosts: map[string][]string{"gen-pod-0.gen.svc": {"10.90.0.5"}}}
	srv.generatorDiscovery.resolver = resolver
	srv.store = workerPoolStore(srv.store, "p-r23", 1, "gen-pod-0.gen.svc:9090")
	excluded := func() bool {
		t.Helper()
		partition, err := srv.computeSlotTargetPartition(0)
		if err != nil {
			t.Fatalf("partition: %v", err)
		}
		_, ok := partition.otherSlotAddresses["10.90.0.5:9090"]
		return ok
	}
	if !excluded() {
		t.Fatal("resolved member missing from exclusions")
	}
	previous := generatorNameCacheTTL
	generatorNameCacheTTL = 0
	t.Cleanup(func() { generatorNameCacheTTL = previous })
	resolver.mu.Lock()
	resolver.fail, resolver.err = true, &net.DNSError{Err: "no such host", Name: "gen-pod-0.gen.svc", IsNotFound: true}
	resolver.mu.Unlock()
	_ = excluded() // serves the stale entry and starts the refresh
	waitForLookups(t, srv, resolver, 2)
	if excluded() {
		t.Fatal("R2-3: a name the resolver reports as not found kept its old address")
	}
}

// TestGeneratorNameCacheLastGoodIsCappedAndNeverConflicts (R2-3): last-good
// addresses of a failing name are excluded but never raise a partition
// conflict, and they are dropped after generatorNameLastGoodMax.
func TestGeneratorNameCacheLastGoodIsCappedAndNeverConflicts(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	resolver := &so56CountingResolver{hosts: map[string][]string{"gen-old.gen.svc": {"10.0.0.7"}}}
	srv.generatorDiscovery.resolver = resolver
	srv.rawGeneratorTargets = []string{"gen-old.gen.svc:9090"}
	srv.store = workerPoolStore(srv.store, "p-r23b", 1, "10.0.0.7:9090")
	conflicts := func() (failing, reported int, static []string) {
		t.Helper()
		partition, err := srv.computeSlotTargetPartition(1)
		if err != nil {
			t.Fatalf("partition: %v", err)
		}
		return len(partition.conflicts), len(partition.yieldConflicts), partition.staticTargets
	}
	if failing, reported, _ := conflicts(); failing != 0 || reported == 0 {
		t.Fatal("control: a fresh overlap with slot 0 must be reported, not failing (the worker refuses it)")
	}
	previousTTL := generatorNameCacheTTL
	generatorNameCacheTTL = 0
	t.Cleanup(func() { generatorNameCacheTTL = previousTTL })
	resolver.mu.Lock()
	resolver.fail = true
	resolver.mu.Unlock()
	_, _, _ = conflicts()
	waitForLookups(t, srv, resolver, 2)
	// R2-3 / round-4 H1: an address only slot 0's failing name still reports
	// never fails a bind, but the worker still refuses it and reports it.
	if failing, reported, static := conflicts(); failing != 0 || reported == 0 || len(static) != 0 {
		t.Fatalf("stale overlap with slot 0: failing=%d reported=%d static=%v; want none failing, reported, the member refused", failing, reported, static)
	}
	partition, err := srv.computeSlotTargetPartition(0)
	if err != nil {
		t.Fatalf("partition 0: %v", err)
	}
	if owners := partition.otherSlotOwners[canonicalGeneratorTargetKey("gen-old.gen.svc:9090")]; len(owners) != 1 || owners[0] != 1 {
		t.Fatalf("last-good addresses must still count for ownership, owners = %v", owners)
	}

	previousMax := generatorNameLastGoodMax
	generatorNameLastGoodMax = 0
	t.Cleanup(func() { generatorNameLastGoodMax = previousMax })
	partition, err = srv.computeSlotTargetPartition(0)
	if err != nil {
		t.Fatalf("partition 0: %v", err)
	}
	if owners := partition.otherSlotOwners[canonicalGeneratorTargetKey("gen-old.gen.svc:9090")]; len(owners) != 0 {
		t.Fatalf("R2-3: last-good addresses outlived generatorNameLastGoodMax: owners = %v", owners)
	}
}

// TestGeneratorNameCacheEvictsUnusedNames (R2-3): names nobody asked for in
// generatorNameEvictAfter leave the cache.
func TestGeneratorNameCacheEvictsUnusedNames(t *testing.T) {
	previous := generatorNameEvictAfter
	generatorNameEvictAfter = 10 * time.Millisecond
	t.Cleanup(func() { generatorNameEvictAfter = previous })
	var cache generatorNameCache
	resolver := &so56CountingResolver{hosts: map[string][]string{}}
	for i := 0; i < 20; i++ {
		resolver.hosts[fmt.Sprintf("admin-%d.svc", i)] = []string{"10.1.0.1"}
	}
	for i := 0; i < 20; i++ {
		cache.lookup(context.Background(), resolver, fmt.Sprintf("admin-%d.svc", i))
	}
	time.Sleep(30 * time.Millisecond)
	resolver.hosts["fresh.svc"] = []string{"10.1.0.2"}
	cache.lookup(context.Background(), resolver, "fresh.svc")
	cache.mu.Lock()
	n := len(cache.entries)
	cache.mu.Unlock()
	if n != 1 {
		t.Fatalf("R2-3: %d cached names after the unused ones aged out, want 1", n)
	}
}
