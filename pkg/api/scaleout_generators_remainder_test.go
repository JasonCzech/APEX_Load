package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/javasidecar"
	"github.com/jasonczech/apexload/pkg/storage"
)

func remainderSlotTargets(backend *distributedExecutionBackend) map[string]bool {
	out := make(map[string]bool)
	for _, spec := range backend.configuredTargetSpecs() {
		out[spec.Address] = true
	}
	return out
}

func remainderReadiness(t *testing.T, srv *Server, query string) ExecutionReadinessResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.handleExecutionReadiness(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/execution-readiness"+query, nil))
	var body ExecutionReadinessResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode readiness %q: %v (%s)", query, err, rec.Body.String())
	}
	return body
}

// TestSO43SlotZeroKeepsOverlapAndWorkerRefusesIt: a worker pool overlapping
// slot 0's APEXLOAD_GENERATORS must not fail slot 0's bind (its recovery
// would fail forever). Slot 0 keeps the generator and still counts the worker
// as an owner (SO-55: it never rotates over a generation the worker may have
// claimed). The worker refuses only the overlapping member, binds the rest,
// and both slots report the conflict on execution readiness.
func TestSO43SlotZeroKeepsOverlapAndWorkerRefusesIt(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.rawGeneratorTargets = []string{"10.95.0.1:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{{ID: "p-so43", Name: "p-so43", CloudProvider: "static", ExecutionSlot: 1, Status: "active",
		Members: []*storage.FleetPoolMember{
			{ID: "m-so43-a", PoolID: "p-so43", GeneratorID: "g-so43-a", Target: "10.95.0.1:9090", Status: "ready"},
			{ID: "m-so43-b", PoolID: "p-so43", GeneratorID: "g-so43-b", Target: "10.95.0.2:9090", Status: "ready"},
		}}}}

	partition, err := srv.computeSlotTargetPartition(0)
	if err != nil {
		t.Fatalf("partition 0: %v", err)
	}
	if len(partition.conflicts) != 0 || len(partition.yieldConflicts) != 1 {
		t.Fatalf("slot 0 conflicts = %v, yielded = %v; want none failing and one reported", partition.conflicts, partition.yieldConflicts)
	}
	if owners := partition.otherSlotOwners[canonicalGeneratorTargetKey("10.95.0.1:9090")]; !slices.Contains(owners, 1) {
		t.Fatalf("SO-55: slot 0 must keep counting the worker slot as an owner of the shared generator: %v", owners)
	}

	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("SO-43: slot 0 bind failed on a worker overlap: %v", err)
	}
	if !remainderSlotTargets(backend)["10.95.0.1:9090"] {
		t.Fatalf("slot 0 lost its generator: %v", remainderSlotTargets(backend))
	}
	if ready := remainderReadiness(t, srv, ""); ready.GeneratorTargetConflicts != 1 || ready.GeneratorTargetBindFailing {
		t.Fatalf("slot 0 readiness conflicts = %d failing = %v, want 1 and false", ready.GeneratorTargetConflicts, ready.GeneratorTargetBindFailing)
	}

	srv.clearBoundSlotGeneratorTargets()
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("SO-43: the worker must refuse only the overlapping member and bind the rest: %v", err)
	}
	targets := remainderSlotTargets(backend)
	if targets["10.95.0.1:9090"] || !targets["10.95.0.2:9090"] {
		t.Fatalf("worker targets = %v, want 10.95.0.2:9090 only", targets)
	}
	srv.generatorDiscovery.mu.Lock()
	_, excluded := srv.generatorDiscovery.disallowed[canonicalGeneratorTargetKey("10.95.0.1:9090")]
	srv.generatorDiscovery.mu.Unlock()
	if !excluded {
		t.Fatal("the refused member must be on the worker's exclusion list")
	}
	if ready := remainderReadiness(t, srv, "?slot=1"); ready.GeneratorTargetConflicts != 1 || ready.GeneratorTargetBindFailing {
		t.Fatalf("worker readiness conflicts = %d failing = %v, want 1 and false", ready.GeneratorTargetConflicts, ready.GeneratorTargetBindFailing)
	}
}

// TestSO43WorkersSharingSlotZeroGeneratorBothRefuseIt: a slot-0 generator
// that two worker pools also list is refused by both workers, so their
// overlap with each other is moot: each worker binds the rest of its pool and
// reports only its overlap with slot 0.
func TestSO43WorkersSharingSlotZeroGeneratorBothRefuseIt(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.rawGeneratorTargets = []string{"10.95.2.1:9090"}
	pool := func(id string, slot int, own string) *storage.FleetPool {
		return &storage.FleetPool{ID: id, Name: id, CloudProvider: "static", ExecutionSlot: slot, Status: "active",
			Members: []*storage.FleetPoolMember{
				{ID: "m-" + id + "-shared", PoolID: id, GeneratorID: "g-" + id + "-shared", Target: "10.95.2.1:9090", Status: "ready"},
				{ID: "m-" + id + "-own", PoolID: id, GeneratorID: "g-" + id + "-own", Target: own, Status: "ready"},
			}}
	}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{pool("p-so43-w1", 1, "10.95.2.11:9090"), pool("p-so43-w2", 2, "10.95.2.12:9090")}}
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("SO-43: a worker overlap on a generator slot 0 keeps must not fail the worker's bind: %v", err)
	}
	targets := remainderSlotTargets(backend)
	if targets["10.95.2.1:9090"] || !targets["10.95.2.11:9090"] {
		t.Fatalf("worker 1 targets = %v, want 10.95.2.11:9090 only", targets)
	}
	if ready := remainderReadiness(t, srv, "?slot=1"); ready.GeneratorTargetBindFailing || ready.GeneratorTargetConflicts != 1 {
		t.Fatalf("worker 1 readiness failing = %v conflicts = %d, want false and 1", ready.GeneratorTargetBindFailing, ready.GeneratorTargetConflicts)
	}
}

// TestSO43FailingBindSurfacedInReadiness: a bind that fails (one generator in
// two worker slots' pools) is reported on the slot's execution readiness, and
// a later clean bind clears it.
func TestSO43FailingBindSurfacedInReadiness(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	member := func(pool string) []*storage.FleetPoolMember {
		return []*storage.FleetPoolMember{{ID: "m-" + pool, PoolID: pool, GeneratorID: "g-" + pool, Target: "10.95.1.1:9090", Status: "ready"}}
	}
	wrapped := &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{
		{ID: "p-so43-1", Name: "p-so43-1", CloudProvider: "static", ExecutionSlot: 1, Status: "active", Members: member("p-so43-1")},
		{ID: "p-so43-2", Name: "p-so43-2", CloudProvider: "static", ExecutionSlot: 2, Status: "active", Members: member("p-so43-2")},
	}}
	srv.store = wrapped
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err == nil {
		t.Fatal("a generator in two worker slots must fail the bind")
	}
	if ready := remainderReadiness(t, srv, "?slot=1"); !ready.GeneratorTargetBindFailing || ready.GeneratorTargetConflicts != 1 {
		t.Fatalf("readiness failing = %v conflicts = %d, want true and 1", ready.GeneratorTargetBindFailing, ready.GeneratorTargetConflicts)
	}
	wrapped.workerPools = wrapped.workerPools[:1]
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("clean bind: %v", err)
	}
	if ready := remainderReadiness(t, srv, "?slot=1"); ready.GeneratorTargetBindFailing || ready.GeneratorTargetConflicts != 0 {
		t.Fatalf("after a clean bind readiness failing = %v conflicts = %d", ready.GeneratorTargetBindFailing, ready.GeneratorTargetConflicts)
	}
}

// TestAdminDisjointnessWarnsOnUnresolvableNamesUnderScaleOut (SO-56 owner
// decision 4, replacing the admin validation refusal): with scale-out on, a
// generator name a change adds that cannot be resolved is accepted and
// reported as unverified rather than refused; a name that does not exist
// (NXDOMAIN) resolves to nothing and is not reported. A name the pool already
// has on that slot is not reported again, and another slot's name that
// cannot be resolved is still compared by spelling (M2): the same spelling is
// refused. One slot, or scale-out off: nothing reported. The handlers' 2xx
// with warnings is TestSO56UnresolvedNameSavesWarnUnderScaleOut.
func TestAdminDisjointnessWarnsOnUnresolvableNamesUnderScaleOut(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{
		hosts: map[string][]string{"gen-ok.gen.svc": {"10.96.0.1"}},
		errs: map[string]error{
			"gen-flaky.gen.svc":   &net.DNSError{Err: "i/o timeout", Name: "gen-flaky.gen.svc", IsTimeout: true},
			"gen-missing.gen.svc": &net.DNSError{Err: "no such host", Name: "gen-missing.gen.svc", IsNotFound: true},
		},
	}
	expectUnverified := func(label string, slot int, candidates []string, excludePoolID string, want ...string) {
		t.Helper()
		unverified, err := srv.validateCandidateSlotTargetDisjointness(slot, candidates, excludePoolID, "")
		if err != nil || !slices.Equal(unverified, want) {
			t.Fatalf("%s = %v, %v; want accepted with unverified %v", label, unverified, err, want)
		}
	}
	expectUnverified("unresolvable candidate name", 1, []string{"gen-flaky.gen.svc:9090", "10.96.7.7:9090"}, "", "gen-flaky.gen.svc:9090")
	expectUnverified("resolvable candidate name", 1, []string{"gen-ok.gen.svc:9090"}, "")
	expectUnverified("non-existent (NXDOMAIN) candidate name", 1, []string{"gen-missing.gen.svc:9090"}, "")

	// Another slot's name that cannot be resolved is compared by spelling:
	// an IP candidate passes, the same spelling is still refused.
	srv.rawGeneratorTargets = []string{"gen-flaky.gen.svc:9090"}
	expectUnverified("M2: an IP candidate beside another slot's unresolvable name", 1, []string{"10.96.9.9:9090"}, "")
	if unverified, err := srv.validateCandidateSlotTargetDisjointness(1, []string{"gen-flaky.gen.svc:9090"}, "", ""); err == nil || !strings.Contains(err.Error(), "slot 0") || unverified != nil {
		t.Fatalf("the same spelling as slot 0's entry = %v, %v; want refused naming slot 0", unverified, err)
	}
	srv.rawGeneratorTargets = nil

	// A name the pool already has on the same slot is not reported again; the
	// same pool moving to another slot adds it there, so it is.
	base := srv.store
	srv.store = &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{{ID: "p-m2", Name: "p-m2", CloudProvider: "static", ExecutionSlot: 1, Status: "active",
		Members: []*storage.FleetPoolMember{{ID: "m-m2", PoolID: "p-m2", GeneratorID: "g-m2", Target: "gen-flaky.gen.svc:9090", Status: "ready"}}}}}
	expectUnverified("M2: an edit of a pool that already has the unresolvable name", 1, []string{"gen-flaky.gen.svc:9090", "10.96.5.5:9090"}, "p-m2")
	expectUnverified("moving the pool's unresolvable name to another slot", 2, []string{"gen-flaky.gen.svc:9090"}, "p-m2", "gen-flaky.gen.svc:9090")

	srv.store = base
	srv.scaleOutMaxSlots = 1
	expectUnverified("L5: with one slot there is nothing to overlap", 0, []string{"gen-flaky.gen.svc:9090"}, "")
	srv.scaleOutMaxSlots = 3
	srv.scaleOutEnabled = false
	expectUnverified("scale-out off", 1, []string{"gen-flaky.gen.svc:9090"}, "")
}

// TestSO43WorkerDNSFleetNeverAdmitsSlotZeroGenerator (review H1): a worker
// slot's own dns:// fleet that reaches a generator slot 0 lists explicitly
// must exclude it (the worker refuses it) while admitting the rest.
func TestSO43WorkerDNSFleetNeverAdmitsSlotZeroGenerator(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{
		"gen-headless.gen.svc":        {"10.91.0.7"},
		"gen-headless-slot-1.gen.svc": {"10.91.0.5", "10.91.0.6"},
		"gen-headless-slot-2.gen.svc": {"10.91.0.8"},
	}}
	srv.rawGeneratorTargets = []string{"10.91.0.5:9090", "dns://gen-headless-slot-{slot}.gen.svc:9090"}
	part, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition: %v", err)
	}
	if _, excluded := part.otherSlotAddresses["10.91.0.5:9090"]; !excluded || len(part.conflicts) != 0 || len(part.yieldConflicts) == 0 {
		t.Fatalf("H1: worker partition excluded=%v conflicts=%v reported=%v; want excluded, no failing conflict, reported", excluded, part.conflicts, part.yieldConflicts)
	}
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("bind(1): %v", err)
	}
	targets := remainderSlotTargets(backend)
	if targets["10.91.0.5:9090"] || !targets["10.91.0.6:9090"] {
		t.Fatalf("H1: worker fleet targets = %v, want 10.91.0.6:9090 and not slot 0's 10.91.0.5:9090", targets)
	}
}

// TestSO43WorkersSharingANameSlotZeroListsByIPBothRefuseIt (review L3): two
// worker pools list one generator by name, slot 0 by its IP. Both workers
// refuse the whole entry, so their overlap on the name is moot too.
func TestSO43WorkersSharingANameSlotZeroListsByIPBothRefuseIt(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{"gen-shared.gen.svc": {"10.95.3.1"}}}
	srv.rawGeneratorTargets = []string{"10.95.3.1:9090"}
	pool := func(id string, slot int, own string) *storage.FleetPool {
		return &storage.FleetPool{ID: id, Name: id, CloudProvider: "static", ExecutionSlot: slot, Status: "active",
			Members: []*storage.FleetPoolMember{
				{ID: "m-" + id + "-shared", PoolID: id, GeneratorID: "g-" + id + "-shared", Target: "gen-shared.gen.svc:9090", Status: "ready"},
				{ID: "m-" + id + "-own", PoolID: id, GeneratorID: "g-" + id + "-own", Target: own, Status: "ready"},
			}}
	}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{pool("p-l3-w1", 1, "10.95.3.11:9090"), pool("p-l3-w2", 2, "10.95.3.12:9090")}}
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("L3: workers sharing a name slot 0 keeps by IP must not fail the bind: %v", err)
	}
	targets := remainderSlotTargets(backend)
	if targets["gen-shared.gen.svc:9090"] || targets["10.95.3.1:9090"] || !targets["10.95.3.11:9090"] {
		t.Fatalf("worker 1 targets = %v, want 10.95.3.11:9090 only", targets)
	}
}

// TestSO43OlderFailingBindNeverHidesNewerSuccess (review L1): a failing
// computation that started before a later successful bind must not mark the
// slot's bind as failing when it finishes last.
func TestSO43OlderFailingBindNeverHidesNewerSuccess(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.rawGeneratorTargets = []string{"10.95.4.1:9090"}
	older := srv.slotTargetBindSeq.Add(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("bind(0): %v", err)
	}
	srv.recordSlotTargetBindFailure(0, older, 3, nil, nil)
	if ready := remainderReadiness(t, srv, ""); ready.GeneratorTargetBindFailing || ready.GeneratorTargetConflicts != 0 {
		t.Fatalf("L1: an older failing computation overwrote the newer success: failing=%v conflicts=%d", ready.GeneratorTargetBindFailing, ready.GeneratorTargetConflicts)
	}
	newer := srv.slotTargetBindSeq.Add(1)
	srv.recordSlotTargetBindFailure(0, newer, 1, nil, nil)
	if ready := remainderReadiness(t, srv, ""); !ready.GeneratorTargetBindFailing || ready.GeneratorTargetConflicts != 1 {
		t.Fatalf("a newer failing computation must be reported: failing=%v conflicts=%d", ready.GeneratorTargetBindFailing, ready.GeneratorTargetConflicts)
	}
}

// TestGeneratorTargetResolverStrictWithLenientFallback (review M3, round 2):
// "not found" comes only from a strict lookup (a timed-out search-list query
// never passes for NXDOMAIN), and a strict lookup that fails on a temporary
// error falls back to the system resolver, whose non-empty answer is
// accepted. Discovery keeps the system resolver; an injected one is used.
func TestGeneratorTargetResolverStrictWithLenientFallback(t *testing.T) {
	const host = "loadgen01.lab.corp.com"
	temporary := &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
	notFound := &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	timeout := &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
	answer := func(addrs []string, err error) func(context.Context, string) ([]string, error) {
		return func(context.Context, string) ([]string, error) { return addrs, err }
	}
	cases := []struct {
		name            string
		strict, lenient func(context.Context, string) ([]string, error)
		want            []string
		wantNotFound    bool
		wantPartial     bool
	}{
		{"strict answer", answer([]string{"10.99.0.1"}, nil), answer(nil, temporary), []string{"10.99.0.1"}, false, false},
		{"strict temporary, lenient answers", answer(nil, temporary), answer([]string{"10.99.0.2"}, nil), []string{"10.99.0.2"}, false, true},
		{"strict temporary, lenient empty", answer(nil, temporary), answer(nil, nil), nil, false, false},
		{"strict temporary, lenient not found", answer(nil, temporary), answer(nil, notFound), nil, false, false},
		{"strict not found, lenient not found", answer(nil, notFound), answer(nil, notFound), nil, true, false},
		{"strict not found, lenient empty", answer(nil, notFound), answer(nil, nil), nil, true, false},
		// R5 L2: a name only the system resolver knows (NSS files, mDNS,
		// LDAP, /etc/resolver) is a partial answer, never "not found".
		{"strict not found, lenient answers", answer(nil, notFound), answer([]string{"10.99.0.3"}, nil), []string{"10.99.0.3"}, false, true},
		// R6 L1: a system resolver that fails after a strict "not found"
		// leaves the name unresolved, never cached as nonexistent.
		{"strict not found, lenient times out", answer(nil, notFound), answer(nil, timeout), nil, false, false},
		{"strict not found, lenient fails", answer(nil, notFound), answer(nil, errors.New("nss backend unavailable")), nil, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolver := &strictFallbackResolver{strict: tc.strict, lenient: tc.lenient}
			addrs, err := resolver.LookupHost(context.Background(), host)
			if !slices.Equal(addrs, tc.want) || (err == nil) != (len(tc.want) > 0 && !tc.wantPartial) ||
				generatorNameNotFound(err) != tc.wantNotFound || generatorPartialAnswerError(err) != tc.wantPartial {
				t.Fatalf("LookupHost = %v, %v; want %v (not found %v, partial %v)", addrs, err, tc.want, tc.wantNotFound, tc.wantPartial)
			}
			cache := &generatorNameCache{}
			cached, ok, _, partial := cache.lookup(context.Background(), resolver, host)
			resolved := len(tc.want) > 0 || tc.wantNotFound
			if ok != resolved || !slices.Equal(cached, tc.want) || partial != tc.wantPartial {
				t.Fatalf("name cache = %v resolved=%v partial=%v; want %v resolved=%v partial=%v", cached, ok, partial, tc.want, resolved, tc.wantPartial)
			}
		})
	}

	srv, _, _ := newScaleOutBindServer(t)
	if srv.generatorDiscovery.resolver != generatorHostResolver(net.DefaultResolver) {
		t.Fatal("fixture: discovery must keep the system resolver")
	}
	if _, ok := srv.generatorTargetResolver().(*strictFallbackResolver); !ok {
		t.Fatalf("slot disjointness resolver = %T, want *strictFallbackResolver", srv.generatorTargetResolver())
	}
	fake := &fakeHostResolver{}
	srv.generatorDiscovery.resolver = fake
	if srv.generatorTargetResolver() != generatorHostResolver(fake) {
		t.Fatal("an injected resolver must still be used")
	}
}

// remainderPools builds one single-member static pool per worker slot.
func remainderPools(prefix string, members map[int]string) []*storage.FleetPool {
	var pools []*storage.FleetPool
	for slot := 1; slot <= 2; slot++ {
		target, ok := members[slot]
		if !ok {
			continue
		}
		id := prefix + "-w" + strconv.Itoa(slot)
		pools = append(pools, &storage.FleetPool{ID: id, Name: id, CloudProvider: "static", ExecutionSlot: slot, Status: "active",
			Members: []*storage.FleetPoolMember{{ID: "m-" + id, PoolID: id, GeneratorID: "g-" + id, Target: target, Status: "ready"}}})
	}
	return pools
}

// remainderBind binds slot as its holder and returns the slot's targets, its
// readiness and the bind error.
func remainderBind(t *testing.T, srv *Server, backend *distributedExecutionBackend, slot int) (map[string]bool, ExecutionReadinessResponse, error) {
	t.Helper()
	srv.clearBoundSlotGeneratorTargets()
	srv.runner.setLiveSlotForTest(slot)
	err := srv.bindAndValidateSlotGeneratorTargets(slot)
	return remainderSlotTargets(backend), remainderReadiness(t, srv, "?slot="+strconv.Itoa(slot)), err
}

// TestSO43OverlapThroughADroppedEntryIsMoot (review M-1 case 1, round 3):
// worker 1's name reaches X (slot 0's) and Y; worker 2 lists Y. Worker 1
// drops the name whole and uses neither address, so the overlap on Y is
// moot: worker 2 binds Y, worker 1 binds nothing from the name and excludes
// Y, and neither bind fails.
func TestSO43OverlapThroughADroppedEntryIsMoot(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{"gen-multi.gen.svc": {"10.95.5.1", "10.95.5.2"}}}
	srv.rawGeneratorTargets = []string{"10.95.5.1:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-m1c1", map[int]string{1: "gen-multi.gen.svc:9090", 2: "10.95.5.2:9090"})}

	targets, ready, err := remainderBind(t, srv, backend, 1)
	if err != nil || len(targets) != 0 || ready.GeneratorTargetBindFailing || ready.GeneratorTargetConflicts != 1 {
		t.Fatalf("worker 1: bind err=%v targets=%v failing=%v conflicts=%d; want no error, no targets, the overlap with slot 0 reported", err, targets, ready.GeneratorTargetBindFailing, ready.GeneratorTargetConflicts)
	}
	part, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition 1: %v", err)
	}
	for _, key := range []string{"10.95.5.1:9090", "10.95.5.2:9090"} {
		if _, excluded := part.otherSlotAddresses[key]; !excluded {
			t.Fatalf("worker 1 must exclude %s (slot 0's and worker 2's): %v", key, part.otherSlotAddresses)
		}
	}

	targets, ready, err = remainderBind(t, srv, backend, 2)
	if err != nil || !targets["10.95.5.2:9090"] || ready.GeneratorTargetBindFailing || ready.GeneratorTargetConflicts != 0 {
		t.Fatalf("worker 2: bind err=%v targets=%v failing=%v conflicts=%d; want Y bound and nothing reported", err, targets, ready.GeneratorTargetBindFailing, ready.GeneratorTargetConflicts)
	}
}

// TestSO43WorkersSharingADroppedNameBothBindWithoutIt (review M-1 case 2):
// both workers list a name reaching slot 0's X and Y. Both drop it, so their
// overlaps on the name and on Y are moot: both bind (without the name) and
// both exclude Y.
func TestSO43WorkersSharingADroppedNameBothBindWithoutIt(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{"gen-multi.gen.svc": {"10.95.8.1", "10.95.8.2"}}}
	srv.rawGeneratorTargets = []string{"10.95.8.1:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-m1c2", map[int]string{1: "gen-multi.gen.svc:9090", 2: "gen-multi.gen.svc:9090"})}
	for _, slot := range []int{1, 2} {
		targets, ready, err := remainderBind(t, srv, backend, slot)
		if err != nil || len(targets) != 0 || ready.GeneratorTargetBindFailing {
			t.Fatalf("worker %d: bind err=%v targets=%v failing=%v; want a bind without the dropped name", slot, err, targets, ready.GeneratorTargetBindFailing)
		}
		part, err := srv.computeSlotTargetPartition(slot)
		if err != nil {
			t.Fatalf("partition %d: %v", slot, err)
		}
		if _, excluded := part.otherSlotAddresses["10.95.8.2:9090"]; !excluded || len(part.conflicts) != 0 {
			t.Fatalf("worker %d: Y excluded=%v conflicts=%v; want excluded and none", slot, excluded, part.conflicts)
		}
	}
}

// TestSO43DroppedNameNeverBlocksAnotherWorkersName (review M-1 case 3):
// worker 1's name reaches slot 0's X and Y, worker 2's name reaches Y and Z.
// Worker 1 drops its name; worker 2 binds its own.
func TestSO43DroppedNameNeverBlocksAnotherWorkersName(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{
		"gen-n.gen.svc": {"10.95.10.1", "10.95.10.2"},
		"gen-m.gen.svc": {"10.95.10.2", "10.95.10.3"},
	}}
	srv.rawGeneratorTargets = []string{"10.95.10.1:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-m1c3", map[int]string{1: "gen-n.gen.svc:9090", 2: "gen-m.gen.svc:9090"})}
	targets, ready, err := remainderBind(t, srv, backend, 2)
	if err != nil || !targets["gen-m.gen.svc:9090"] || ready.GeneratorTargetBindFailing || ready.GeneratorTargetConflicts != 0 {
		t.Fatalf("worker 2: bind err=%v targets=%v failing=%v conflicts=%d; want its name bound", err, targets, ready.GeneratorTargetBindFailing, ready.GeneratorTargetConflicts)
	}
	targets, ready, err = remainderBind(t, srv, backend, 1)
	if err != nil || len(targets) != 0 || ready.GeneratorTargetBindFailing {
		t.Fatalf("worker 1: bind err=%v targets=%v failing=%v; want a bind without its dropped name", err, targets, ready.GeneratorTargetBindFailing)
	}
	part, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition 1: %v", err)
	}
	for _, key := range []string{"10.95.10.2:9090", "10.95.10.3:9090"} {
		if _, excluded := part.otherSlotAddresses[key]; !excluded {
			t.Fatalf("worker 1 must exclude worker 2's %s: %v", key, part.otherSlotAddresses)
		}
	}
}

// TestSO43FailingBindNarrowsThePartitionInForce (review M-1, round 3): a
// worker bound a name while it reached Y only. The name then also resolves
// to slot 0's X while an unrelated overlap fails the worker's bind: the
// partition in force must lose the name and exclude X (it keeps the
// conflicting member it already had), so the worker never claims X.
func TestSO43FailingBindNarrowsThePartitionInForce(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	resolver := &fakeHostResolver{hosts: map[string][]string{"gen-grow.gen.svc": {"10.95.11.2"}}}
	srv.generatorDiscovery.resolver = resolver
	srv.rawGeneratorTargets = []string{"10.95.11.1:9090"}
	worker1 := &storage.FleetPool{ID: "p-grow-w1", Name: "p-grow-w1", CloudProvider: "static", ExecutionSlot: 1, Status: "active",
		Members: []*storage.FleetPoolMember{
			{ID: "m-grow-name", PoolID: "p-grow-w1", GeneratorID: "g-grow-name", Target: "gen-grow.gen.svc:9090", Status: "ready"},
			{ID: "m-grow-shared", PoolID: "p-grow-w1", GeneratorID: "g-grow-shared", Target: "10.95.11.9:9090", Status: "ready"},
		}}
	wrapped := &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{worker1}}
	srv.store = wrapped
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("first bind: %v", err)
	}
	if targets := remainderSlotTargets(backend); !targets["gen-grow.gen.svc:9090"] || !targets["10.95.11.9:9090"] {
		t.Fatalf("first bind targets = %v", targets)
	}

	resolver.hosts["gen-grow.gen.svc"] = []string{"10.95.11.1", "10.95.11.2"}
	srv.generatorNames.mu.Lock()
	srv.generatorNames.entries = nil
	srv.generatorNames.mu.Unlock()
	wrapped.workerPools = append(wrapped.workerPools, remainderPools("p-grow", map[int]string{2: "10.95.11.9:9090"})...)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err == nil {
		t.Fatal("fixture: the overlap with worker 2 must fail worker 1's bind")
	}
	targets := remainderSlotTargets(backend)
	if targets["gen-grow.gen.svc:9090"] || !targets["10.95.11.9:9090"] {
		t.Fatalf("partition in force after the failing bind = %v; want the name removed and the member it had kept", targets)
	}
	srv.generatorDiscovery.mu.Lock()
	_, excludesX := srv.generatorDiscovery.disallowed["10.95.11.1:9090"]
	static := append([]string(nil), srv.generatorDiscovery.static...)
	srv.generatorDiscovery.mu.Unlock()
	if !excludesX || slices.Contains(static, "gen-grow.gen.svc:9090") {
		t.Fatalf("discovery after the failing bind: excludes X=%v static=%v", excludesX, static)
	}
	if ready := remainderReadiness(t, srv, "?slot=1"); !ready.GeneratorTargetBindFailing {
		t.Fatal("the failing bind must still be reported")
	}
}

// TestSO43DroppedEntryAddressAnotherSlotReachesStaleIsExcluded (review L2,
// round 3): worker 1's name reaches slot 0's X and Y and is dropped; worker 2
// reaches Y only through last-good addresses of a failing name. Y is no
// longer worker 1's own, so it goes on worker 1's exclusion list.
func TestSO43DroppedEntryAddressAnotherSlotReachesStaleIsExcluded(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{"gen-multi.gen.svc": {"10.95.12.1", "10.95.12.2"}}}
	srv.rawGeneratorTargets = []string{"10.95.12.1:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-l2r3", map[int]string{1: "gen-multi.gen.svc:9090", 2: "gen-stale.gen.svc:9090"})}
	now := time.Now()
	srv.generatorNames.mu.Lock()
	srv.generatorNames.entries = map[string]*generatorNameEntry{
		"gen-stale.gen.svc": {addrs: []string{"10.95.12.2"}, resolved: true, resolvedAt: now.Add(-time.Minute), failedAt: now, usedAt: now, refreshing: true},
	}
	srv.generatorNames.mu.Unlock()
	part, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition 1: %v", err)
	}
	if _, excluded := part.otherSlotAddresses["10.95.12.2:9090"]; !excluded || len(part.conflicts) != 0 || len(part.staticTargets) != 0 {
		t.Fatalf("L2: Y excluded=%v conflicts=%v static=%v; want excluded, no conflict, the name dropped", excluded, part.conflicts, part.staticTargets)
	}
}

// TestSO43SlotZeroFleetNeverAdmitsAWorkersEnvMember (round 3): slot 0's
// dns:// fleet reaches an address a worker slot lists in
// APEXLOAD_GENERATORS. As for a pool member (SO-56), the worker refuses it
// and slot 0's fleet excludes it: no fleet admits another slot's explicit
// member, whichever source lists it.
func TestSO43SlotZeroFleetNeverAdmitsAWorkersEnvMember(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{"gen-fleet0.gen.svc": {"10.95.15.1", "10.95.15.9"}}}
	srv.rawGeneratorTargets = []string{"dns://gen-fleet0.gen.svc:9090", "10.95.15.{slot}:9090"}
	part0, err := srv.computeSlotTargetPartition(0)
	if err != nil {
		t.Fatalf("partition 0: %v", err)
	}
	_, excludesMember := part0.otherSlotAddresses["10.95.15.1:9090"]
	_, excludesOwn := part0.otherSlotAddresses["10.95.15.9:9090"]
	if !excludesMember || excludesOwn || len(part0.conflicts) != 0 || part0.withheld != 1 {
		t.Fatalf("slot 0 excludes worker member=%v own fleet address=%v conflicts=%v withheld=%d; want the member only (withheld), no conflict", excludesMember, excludesOwn, part0.conflicts, part0.withheld)
	}
	part1, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition 1: %v", err)
	}
	if slices.Contains(part1.staticTargets, "10.95.15.1:9090") || len(part1.conflicts) != 0 || len(part1.yieldConflicts) == 0 {
		t.Fatalf("worker 1 static=%v conflicts=%v reported=%v; want the member refused and reported", part1.staticTargets, part1.conflicts, part1.yieldConflicts)
	}
}

// TestAdminDisjointnessRefusesFallbackOnlyAnswers (review L3, round 3): a
// name only the system-resolver fallback answered counts by those addresses
// for overlaps and exclusions, but a change adding it is still refused (the
// answer may be partial, and unlike a name no resolver answers, the
// controller dials it at once). SO-56 decision 4 accepts with a warning only
// a name whose lookup failed outright.
func TestAdminDisjointnessRefusesFallbackOnlyAnswers(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	temporary := &net.DNSError{Err: "server misbehaving", Name: "gen-partial.gen.svc", IsTemporary: true}
	srv.generatorDiscovery.resolver = &strictFallbackResolver{
		strict:  func(context.Context, string) ([]string, error) { return nil, temporary },
		lenient: func(context.Context, string) ([]string, error) { return []string{"10.95.13.1"}, nil },
	}
	if unverified, err := srv.validateCandidateSlotTargetDisjointness(1, []string{"gen-partial.gen.svc:9090"}, "", ""); err == nil || !strings.Contains(err.Error(), "only the system resolver answered") || unverified != nil {
		t.Fatalf("L3: a fallback-only answer must not count as resolved: %v, %v", unverified, err)
	}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-l3r3", map[int]string{2: "10.95.13.1:9090"})}
	if _, err := srv.validateCandidateSlotTargetDisjointness(1, []string{"gen-partial.gen.svc:9090"}, "", ""); err == nil || !strings.Contains(err.Error(), "already bound") {
		t.Fatalf("L3: the fallback's addresses must still find the overlap: %v", err)
	}
	srv.rawGeneratorTargets = []string{"gen-partial.gen.svc:9090"}
	part, err := srv.computeSlotTargetPartition(2)
	if err != nil {
		t.Fatalf("partition 2: %v", err)
	}
	if _, excluded := part.otherSlotAddresses["10.95.13.1:9090"]; !excluded {
		t.Fatalf("L3: slot 0's fallback-only address must be excluded on a worker: %v", part.otherSlotAddresses)
	}
}

// TestStrictLookupLeavesTheFallbackTime (review L4, round 3): a strict lookup
// that times out uses only part of the budget, so the system resolver still
// answers within it.
func TestStrictLookupLeavesTheFallbackTime(t *testing.T) {
	resolver := &strictFallbackResolver{
		strict: func(ctx context.Context, host string) ([]string, error) {
			<-ctx.Done()
			return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true, IsTemporary: true}
		},
		lenient: func(ctx context.Context, host string) ([]string, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return []string{"10.95.14.1"}, nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	addrs, err := resolver.LookupHost(ctx, "gen-slow.gen.svc")
	if !slices.Equal(addrs, []string{"10.95.14.1"}) || !generatorPartialAnswerError(err) {
		t.Fatalf("L4: LookupHost after a strict timeout = %v, %v; want the fallback's answer", addrs, err)
	}
}

// TestFleetAllocationCapturesTheLeaseTermWithScaleOut (review L5, round 3):
// with scale-out and HA on, the allocation captures the leader's term and
// persists through the fenced write.
func TestFleetAllocationCapturesTheLeaseTermWithScaleOut(t *testing.T) {
	store := &fenceRecordingStore{SQLiteStore: openLeaseTestStore(t)}
	server := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true, ScaleOutEnabled: true, ScaleOutMaxSlots: 2})
	t.Cleanup(func() {
		server.leadership.relinquish()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	})
	server.leadership.tick()
	waitForCondition(t, 5*time.Second, server.leadership.IsAdmitted, "leader admission")
	hasTerm, term, err := server.fleetAllocationLeaseTerm()
	if err != nil || !hasTerm || term.generation == 0 || term.ownerID == "" {
		t.Fatalf("L5: allocation lease term with scale-out on = %v, %+v, %v; want the leader's term", hasTerm, term, err)
	}
	now := time.Now().UTC()
	pool := &storage.FleetPool{ID: "p-l5", Name: "p-l5", CloudProvider: "kubernetes", Status: "active", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveFleetPool(pool); err != nil {
		t.Fatalf("save pool: %v", err)
	}
	stored, err := store.GetFleetPool(pool.ID)
	if err != nil {
		t.Fatalf("get pool: %v", err)
	}
	stored.Description = "allocation persisted"
	if updated, err := server.updateFleetPoolAllocation(context.Background(), hasTerm, term, stored, stored.UpdatedAt); err != nil || !updated {
		t.Fatalf("fenced allocation persist = %v, %v", updated, err)
	}
	if fenced := store.calls(); !slices.Contains(fenced, "pool update") {
		t.Fatalf("L5: the allocation persist must take the lease fence: %v", fenced)
	}
}

// TestSO43DroppedEntryExcludesOnlySlotZeroAddresses (review L2, round 2): a
// worker entry whose name reaches slot 0's X and another address Y is dropped
// whole, but only X is excluded: Y is no other slot's, so the worker's own
// dns:// fleet still admits it.
func TestSO43DroppedEntryExcludesOnlySlotZeroAddresses(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{
		"gen-multi.gen.svc":        {"10.95.6.1", "10.95.6.2"},
		"gen-fleet.gen.svc":        {"10.95.6.9"},
		"gen-fleet-slot-1.gen.svc": {"10.95.6.2"},
		"gen-fleet-slot-2.gen.svc": {"10.95.6.8"},
	}}
	srv.rawGeneratorTargets = []string{"10.95.6.1:9090", "dns://gen-fleet-slot-{slot}.gen.svc:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: []*storage.FleetPool{{ID: "p-l2", Name: "p-l2", CloudProvider: "static", ExecutionSlot: 1, Status: "active",
		Members: []*storage.FleetPoolMember{{ID: "m-l2", PoolID: "p-l2", GeneratorID: "g-l2", Target: "gen-multi.gen.svc:9090", Status: "ready"}}}}}
	part, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition: %v", err)
	}
	_, excludesX := part.otherSlotAddresses["10.95.6.1:9090"]
	_, excludesY := part.otherSlotAddresses["10.95.6.2:9090"]
	if !excludesX || excludesY || len(part.staticTargets) != 0 {
		t.Fatalf("L2: excludes X=%v Y=%v static=%v; want X excluded, Y not, the entry dropped", excludesX, excludesY, part.staticTargets)
	}
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("bind(1): %v", err)
	}
	if targets := remainderSlotTargets(backend); targets["10.95.6.1:9090"] || !targets["10.95.6.2:9090"] {
		t.Fatalf("L2: worker targets = %v, want its fleet's 10.95.6.2:9090 and not slot 0's 10.95.6.1:9090", targets)
	}
}

// fenceRecordingStore records every Primary-fenced fleet write (the ones that
// lock and check the execution lease row).
type fenceRecordingStore struct {
	*storage.SQLiteStore
	mu     sync.Mutex
	fenced []string
}

func (f *fenceRecordingStore) note(name string) {
	f.mu.Lock()
	f.fenced = append(f.fenced, name)
	f.mu.Unlock()
}

func (f *fenceRecordingStore) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.fenced...)
}

func (f *fenceRecordingStore) CreateFleetPoolWithMembersIfLeaseHeld(ctx context.Context, owner string, generation uint64, pool *storage.FleetPool, members []*storage.FleetPoolMember) (bool, error) {
	f.note("pool create")
	return f.SQLiteStore.CreateFleetPoolWithMembersIfLeaseHeld(ctx, owner, generation, pool, members)
}

func (f *fenceRecordingStore) UpdateFleetPoolIfUnchangedIfLeaseHeld(ctx context.Context, owner string, generation uint64, pool *storage.FleetPool, members []*storage.FleetPoolMember, replace bool, expected time.Time) (bool, bool, error) {
	f.note("pool update")
	return f.SQLiteStore.UpdateFleetPoolIfUnchangedIfLeaseHeld(ctx, owner, generation, pool, members, replace, expected)
}

func (f *fenceRecordingStore) DeleteFleetPoolIfLeaseHeld(ctx context.Context, owner string, generation uint64, id string) (bool, error) {
	f.note("pool delete")
	return f.SQLiteStore.DeleteFleetPoolIfLeaseHeld(ctx, owner, generation, id)
}

func (f *fenceRecordingStore) PatchGeneratorMetadataIfLeaseTermHeld(ctx context.Context, lease, owner string, generation uint64, id string, patch storage.GeneratorMetadataPatch) (bool, *storage.GeneratorMetadata, error) {
	f.note("metadata patch")
	return f.SQLiteStore.PatchGeneratorMetadataIfLeaseTermHeld(ctx, lease, owner, generation, id, patch)
}

func (f *fenceRecordingStore) DeleteGeneratorMetadataIfLeaseTermHeld(ctx context.Context, lease, owner string, generation uint64, id string) (bool, error) {
	f.note("metadata delete")
	return f.SQLiteStore.DeleteGeneratorMetadataIfLeaseTermHeld(ctx, lease, owner, generation, id)
}

func (f *fenceRecordingStore) CreateProvisioningRequestIfAbsentIfLeaseTermHeld(ctx context.Context, lease, owner string, generation uint64, req *storage.ProvisioningRequest) (bool, bool, error) {
	f.note("provisioning request create")
	return f.SQLiteStore.CreateProvisioningRequestIfAbsentIfLeaseTermHeld(ctx, lease, owner, generation, req)
}

// TestFleetMutationsTakeNoLeaseFenceWithScaleOutOff (review M1, invariant 9):
// with HA leadership on and scale-out off, the leader's fleet pool create,
// update and delete, pool allocation persist, generator metadata patch and
// delete, and provisioning request create use the unfenced writes they used
// before scale-out: none locks or checks the execution lease row.
func TestFleetMutationsTakeNoLeaseFenceWithScaleOutOff(t *testing.T) {
	store := &fenceRecordingStore{SQLiteStore: openLeaseTestStore(t)}
	server := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true})
	t.Cleanup(func() {
		server.leadership.relinquish()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	})
	server.leadership.tick()
	waitForCondition(t, 5*time.Second, server.leadership.IsAdmitted, "leader admission")
	if server.scaleOutEnabled || !server.runner.durableExecutionFence {
		t.Fatalf("fixture: want HA fence on and scale-out off, got scale-out=%v fence=%v", server.scaleOutEnabled, server.runner.durableExecutionFence)
	}

	createPool := func(name string) *storage.FleetPool {
		t.Helper()
		rec := httptest.NewRecorder()
		server.handleCreateFleetPool(rec, httptest.NewRequest(http.MethodPost, "/api/v1/fleet/pools", strings.NewReader(`{"name":"`+name+`","cloud_provider":"kubernetes"}`)))
		if rec.Code != http.StatusCreated {
			t.Fatalf("pool create = %d %s", rec.Code, rec.Body.String())
		}
		var created storage.FleetPool
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode pool: %v", err)
		}
		stored, err := store.GetFleetPool(created.ID)
		if err != nil {
			t.Fatalf("get pool: %v", err)
		}
		return stored
	}
	pool := createPool("m1-pool")
	updateBody, _ := json.Marshal(map[string]any{"name": "m1-pool-renamed", "cloud_provider": "kubernetes", "updated_at": pool.UpdatedAt})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/fleet/pools/"+pool.ID, bytes.NewReader(updateBody))
	req.SetPathValue("id", pool.ID)
	server.handleUpdateFleetPool(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("pool update = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/fleet/pools/"+pool.ID, nil)
	req.SetPathValue("id", pool.ID)
	server.handleDeleteFleetPool(rec, req)
	if rec.Code >= 300 {
		t.Fatalf("pool delete = %d %s", rec.Code, rec.Body.String())
	}

	now := time.Now().UTC()
	if err := store.SaveGeneratorMetadata(&storage.GeneratorMetadata{GeneratorID: "gen-m1", Target: "10.98.0.1:9090", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("save metadata: %v", err)
	}
	cordoned := true
	if _, err := server.patchGeneratorMetadataFenced("gen-m1", storage.GeneratorMetadataPatch{Cordoned: &cordoned}); err != nil {
		t.Fatalf("metadata patch: %v", err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/fleet/generators/gen-m1", nil)
	req.SetPathValue("id", "gen-m1")
	server.handleDeleteGeneratorMetadata(rec, req)
	if rec.Code >= 300 {
		t.Fatalf("metadata delete = %d %s", rec.Code, rec.Body.String())
	}

	allocationPool := createPool("m1-allocation-pool")
	hasTerm, term, err := server.fleetAllocationLeaseTerm()
	if err != nil || hasTerm {
		t.Fatalf("M1: allocation lease term with scale-out off = %v, %v; want none", hasTerm, err)
	}
	allocationPool.Description = "allocation persisted"
	if updated, err := server.updateFleetPoolAllocation(context.Background(), hasTerm, term, allocationPool, allocationPool.UpdatedAt); err != nil || !updated {
		t.Fatalf("allocation persist = %v, %v", updated, err)
	}

	provisionPool := createPool("m1-provision-pool")
	if err := server.createProvisioningRequest(&storage.ProvisioningRequest{ID: "prov-m1", FleetPoolID: provisionPool.ID, Status: "pending", DesiredCount: 1, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("provisioning request create: %v", err)
	}

	if fenced := store.calls(); len(fenced) != 0 {
		t.Fatalf("M1: with scale-out off these fleet writes took the lease fence: %v", fenced)
	}
}

// remainderMakeStale serves host from srv's name cache as last-good
// addresses of a failing name (a refresh failed), with no refresh pending.
func remainderMakeStale(srv *Server, host string, addrs ...string) {
	now := time.Now()
	srv.generatorNames.mu.Lock()
	if srv.generatorNames.entries == nil {
		srv.generatorNames.entries = make(map[string]*generatorNameEntry)
	}
	srv.generatorNames.entries[host] = &generatorNameEntry{addrs: addrs, resolved: true, resolvedAt: now.Add(-time.Minute), failedAt: now, usedAt: now, refreshing: true}
	srv.generatorNames.mu.Unlock()
}

// remainderForgetNames empties srv's name cache (DNS answers again).
func remainderForgetNames(srv *Server) {
	srv.generatorNames.mu.Lock()
	srv.generatorNames.entries = nil
	srv.generatorNames.mu.Unlock()
}

// TestR4H1StaleOwnNameReachingSlotZeroIsDropped (round-4 H1, the reviewer's
// probe): slot 0 lists X; worker 1's name reaches X and Y. With the name
// served from a stale lookup the worker still drops it, excludes X and
// reports the overlap.
func TestR4H1StaleOwnNameReachingSlotZeroIsDropped(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{}}
	srv.rawGeneratorTargets = []string{"10.95.21.1:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-r4h1a", map[int]string{1: "gen-n.gen.svc:9090"})}
	remainderMakeStale(srv, "gen-n.gen.svc", "10.95.21.1", "10.95.21.2")
	part, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition 1: %v", err)
	}
	_, excludesX := part.otherSlotAddresses["10.95.21.1:9090"]
	if len(part.staticTargets) != 0 || !excludesX || len(part.conflicts) != 0 || len(part.yieldConflicts) == 0 {
		t.Fatalf("H1: stale own name: static=%v excludes X=%v conflicts=%v reported=%v; want dropped, X excluded, reported", part.staticTargets, excludesX, part.conflicts, part.yieldConflicts)
	}
	targets, ready, err := remainderBind(t, srv, backend, 1)
	if err != nil || len(targets) != 0 || ready.GeneratorTargetConflicts == 0 || ready.GeneratorTargetsWithheld != 1 {
		t.Fatalf("H1: bind err=%v targets=%v conflicts=%d withheld=%d; want no targets, the overlap and one withheld generator reported", err, targets, ready.GeneratorTargetConflicts, ready.GeneratorTargetsWithheld)
	}
}

// TestR4H1StaleSlotZeroNameNeverLetsAWorkerBindIt (round-4 H1, P→X by IP):
// slot 0 names P, which resolves to X; worker 1 lists X by IP. While this
// controller serves P from a stale lookup, the worker still refuses X and
// its bind only narrows the partition in force.
func TestR4H1StaleSlotZeroNameNeverLetsAWorkerBindIt(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{}}
	srv.rawGeneratorTargets = []string{"gen0.gen.svc:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-r4h1b", map[int]string{1: "10.95.22.1:9090"})}
	remainderMakeStale(srv, "gen0.gen.svc", "10.95.22.1")
	part, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("partition 1: %v", err)
	}
	_, excludesX := part.otherSlotAddresses["10.95.22.1:9090"]
	if len(part.staticTargets) != 0 || !excludesX || len(part.unverifiedSlot0Names) != 1 {
		t.Fatalf("H1: stale slot-0 name: static=%v excludes X=%v unverified=%v", part.staticTargets, excludesX, part.unverifiedSlot0Names)
	}
	targets, ready, err := remainderBind(t, srv, backend, 1)
	if err == nil || len(targets) != 0 || !ready.GeneratorTargetBindFailing {
		t.Fatalf("H1: bind err=%v targets=%v failing=%v; want a narrowing bind that adds nothing", err, targets, ready.GeneratorTargetBindFailing)
	}
}

// TestR4H1WorkerStartingDuringADNSOutageAddsNothing (round-4 H1): a worker
// that takes its slot while slot 0's name does not resolve binds nothing
// (it cannot tell which generators slot 0 has); once the name resolves it
// binds what slot 0 does not reach.
func TestR4H1WorkerStartingDuringADNSOutageAddsNothing(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	resolver := &fakeHostResolver{
		hosts: map[string][]string{"gen0.gen.svc": {"10.95.23.1"}},
		errs:  map[string]error{"gen0.gen.svc": &net.DNSError{Err: "server misbehaving", Name: "gen0.gen.svc", IsTemporary: true}},
	}
	srv.generatorDiscovery.resolver = resolver
	srv.rawGeneratorTargets = []string{"gen0.gen.svc:9090"}
	pools := remainderPools("p-r4h1c", map[int]string{1: "10.95.23.1:9090"})
	pools[0].Members = append(pools[0].Members, &storage.FleetPoolMember{ID: "m-r4h1c-z", PoolID: pools[0].ID, GeneratorID: "g-r4h1c-z", Target: "10.95.23.9:9090", Status: "ready"})
	srv.store = &partitionReadStore{Store: srv.store, workerPools: pools}
	targets, ready, err := remainderBind(t, srv, backend, 1)
	if err == nil || len(targets) != 0 || !ready.GeneratorTargetBindFailing {
		t.Fatalf("H1: bind during the outage err=%v targets=%v failing=%v; want nothing added and the bind failing", err, targets, ready.GeneratorTargetBindFailing)
	}
	delete(resolver.errs, "gen0.gen.svc")
	remainderForgetNames(srv)
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("bind after DNS recovers: %v", err)
	}
	if targets := remainderSlotTargets(backend); targets["10.95.23.1:9090"] || !targets["10.95.23.9:9090"] {
		t.Fatalf("after DNS recovers worker targets = %v, want 10.95.23.9:9090 only", targets)
	}
}

// TestR4M1FailingBindMergesOwnersIntoTheViewInForce (round-4 M1): worker 1
// bound P alone; worker 2 then lists P too. Worker 1's failing bind keeps P,
// so its ownership view must name slot 2 as an owner of P (the epoch
// recovery never rotates over it).
func TestR4M1FailingBindMergesOwnersIntoTheViewInForce(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	wrapped := &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-r4m1", map[int]string{1: "10.95.24.9:9090"})}
	srv.store = wrapped
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("first bind: %v", err)
	}
	if owners := backend.otherSlotTargetOwners("10.95.24.9:9090"); len(owners) != 0 {
		t.Fatalf("fixture: owners before the overlap = %v", owners)
	}
	wrapped.workerPools = remainderPools("p-r4m1", map[int]string{1: "10.95.24.9:9090", 2: "10.95.24.9:9090"})
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err == nil {
		t.Fatal("fixture: the overlap with worker 2 must fail worker 1's bind")
	}
	if !remainderSlotTargets(backend)["10.95.24.9:9090"] {
		t.Fatal("fixture: the failing bind keeps the member it had")
	}
	if owners := backend.otherSlotTargetOwners("10.95.24.9:9090"); !slices.Contains(owners, 2) {
		t.Fatalf("M1: ownership view after the failing bind = %v, want slot 2 included", owners)
	}
}

// TestR4L1OlderSuccessNeverWidensANewerNarrow (round-4 L1): a successful
// computation older than a failing bind's narrow must not be applied after
// it (it would re-add a generator slot 0 now has).
func TestR4L1OlderSuccessNeverWidensANewerNarrow(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	pools := remainderPools("p-r4l1", map[int]string{1: "10.95.25.1:9090"})
	pools[0].Members = append(pools[0].Members, &storage.FleetPoolMember{ID: "m-r4l1-p", PoolID: pools[0].ID, GeneratorID: "g-r4l1-p", Target: "10.95.25.9:9090", Status: "ready"})
	wrapped := &partitionReadStore{Store: srv.store, workerPools: pools}
	srv.store = wrapped
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("first bind: %v", err)
	}
	older := srv.slotTargetBindSeq.Add(1)
	stalePart, err := srv.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("older partition: %v", err)
	}
	srv.rawGeneratorTargets = []string{"10.95.25.1:9090"}
	wrapped.workerPools = append(wrapped.workerPools, remainderPools("p-r4l1", map[int]string{2: "10.95.25.9:9090"})...)
	newerErr := srv.bindAndValidateSlotGeneratorTargets(1)
	if newerErr == nil {
		t.Fatal("fixture: the overlap with worker 2 must fail worker 1's bind")
	}
	if remainderSlotTargets(backend)["10.95.25.1:9090"] {
		t.Fatal("fixture: the narrow must remove the generator slot 0 now has")
	}
	// Superseded by the failing bind, it reports that failure (round-9 M).
	if err := srv.applySlotTargetPartition(1, older, stalePart); !errors.Is(err, newerErr) {
		t.Fatalf("older apply = %v; want the newer bind's failure %v", err, newerErr)
	}
	if remainderSlotTargets(backend)["10.95.25.1:9090"] {
		t.Fatal("L1: an older successful computation re-added a generator after a newer narrow")
	}
}

// TestR4L2NarrowCarriesExclusionCompleteness (round-4 L2): a failing bind
// whose exclusions are incomplete (another slot's name did not resolve)
// marks the partition in force incomplete, so discovery does not reuse a
// retained fleet on its strength.
func TestR4L2NarrowCarriesExclusionCompleteness(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{}}
	wrapped := &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-r4l2", map[int]string{1: "10.95.26.9:9090"})}
	srv.store = wrapped
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("first bind: %v", err)
	}
	srv.generatorDiscovery.mu.Lock()
	complete := srv.generatorDiscovery.exclusionComplete
	srv.generatorDiscovery.mu.Unlock()
	if !complete {
		t.Fatal("fixture: the first partition's exclusions are complete")
	}
	pool2 := remainderPools("p-r4l2", map[int]string{2: "10.95.26.9:9090"})[0]
	pool2.Members = append(pool2.Members, &storage.FleetPoolMember{ID: "m-r4l2-dns", PoolID: pool2.ID, GeneratorID: "g-r4l2-dns", Target: "gen-unresolved.gen.svc:9090", Status: "ready"})
	wrapped.workerPools = append(wrapped.workerPools, pool2)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err == nil {
		t.Fatal("fixture: the overlap with worker 2 must fail worker 1's bind")
	}
	srv.generatorDiscovery.mu.Lock()
	complete = srv.generatorDiscovery.exclusionComplete
	srv.generatorDiscovery.mu.Unlock()
	if complete {
		t.Fatal("L2: the narrowed partition kept claiming complete exclusions")
	}
}

// TestR4L3OverlapLogsAreRateLimited (round-4 L3): an overlap is logged when
// first seen and then at most once per slotTargetOverlapLogEvery.
func TestR4L3OverlapLogsAreRateLimited(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.rawGeneratorTargets = []string{"10.95.27.1:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-r4l3", map[int]string{1: "10.95.27.1:9090"})}
	if _, err := srv.computeSlotTargetPartition(0); err != nil {
		t.Fatalf("partition 0: %v", err)
	}
	srv.slotTargetOverlapLog.mu.Lock()
	logged := make([]string, 0, len(srv.slotTargetOverlapLog.last))
	for key := range srv.slotTargetOverlapLog.last {
		logged = append(logged, key)
	}
	srv.slotTargetOverlapLog.mu.Unlock()
	if len(logged) != 1 || !strings.Contains(logged[0], "slot 0 keeps it") {
		t.Fatalf("L3: logged overlaps = %v, want the one overlap with the slot-0-keeps advice", logged)
	}
	if srv.slotTargetOverlapLog.allow(logged[0]) {
		t.Fatal("L3: the same overlap was logged again within the interval")
	}
	previous := slotTargetOverlapLogEvery
	slotTargetOverlapLogEvery = 0
	t.Cleanup(func() { slotTargetOverlapLogEvery = previous })
	if !srv.slotTargetOverlapLog.allow(logged[0]) {
		t.Fatal("L3: the overlap must be logged again once the interval passed")
	}
}

// TestR4L5SeparateControllersStaleSlotZeroName (round-4 L5, H1): the slot 0
// controller resolves P to X; the worker controller's own cache serves P
// stale. The worker never binds X (slot 0 keeps it) and adds nothing until
// its view of P is current again.
func TestR4L5SeparateControllersStaleSlotZeroName(t *testing.T) {
	primary, _, primaryBackend := newScaleOutBindServer(t)
	worker, _, workerBackend := newScaleOutBindServer(t)
	pools := remainderPools("p-r4l5a", map[int]string{1: "10.95.28.1:9090"})
	pools[0].Members = append(pools[0].Members, &storage.FleetPoolMember{ID: "m-r4l5a-z", PoolID: pools[0].ID, GeneratorID: "g-r4l5a-z", Target: "10.95.28.9:9090", Status: "ready"})
	for _, srv := range []*Server{primary, worker} {
		srv.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{"gen0.gen.svc": {"10.95.28.1"}}}
		srv.rawGeneratorTargets = []string{"gen0.gen.svc:9090"}
		srv.store = &partitionReadStore{Store: srv.store, workerPools: pools}
	}
	if err := primary.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("slot 0 bind: %v", err)
	}
	if !remainderSlotTargets(primaryBackend)["gen0.gen.svc:9090"] {
		t.Fatalf("slot 0 targets = %v", remainderSlotTargets(primaryBackend))
	}
	remainderMakeStale(worker, "gen0.gen.svc", "10.95.28.1")
	worker.runner.setLiveSlotForTest(1)
	if err := worker.bindAndValidateSlotGeneratorTargets(1); err == nil {
		t.Fatal("H1: the worker's bind must not widen while its view of slot 0's name is stale")
	}
	if targets := remainderSlotTargets(workerBackend); len(targets) != 0 {
		t.Fatalf("H1: worker targets with a stale slot-0 name = %v, want none", targets)
	}
	remainderForgetNames(worker)
	if err := worker.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("worker bind once current: %v", err)
	}
	if targets := remainderSlotTargets(workerBackend); targets["10.95.28.1:9090"] || !targets["10.95.28.9:9090"] {
		t.Fatalf("worker targets = %v, want 10.95.28.9:9090 only", targets)
	}
}

// TestR4L5SeparateControllersDivergentWorkerName (round-4 L5, case f): slot
// 0 lists X; worker 1 lists N, worker 2 lists Y. Worker 1's controller
// resolves N to X and Y; worker 2's controller still serves N stale as Y
// only. Worker 1 drops N; worker 2 binds Y (an overlap only a stale lookup
// reports never fails a bind): no generator is bound by two slots.
func TestR4L5SeparateControllersDivergentWorkerName(t *testing.T) {
	workerA, _, backendA := newScaleOutBindServer(t)
	workerB, _, backendB := newScaleOutBindServer(t)
	pools := remainderPools("p-r4l5f", map[int]string{1: "gen-n.gen.svc:9090", 2: "10.95.29.2:9090"})
	for _, srv := range []*Server{workerA, workerB} {
		srv.rawGeneratorTargets = []string{"10.95.29.1:9090"}
		srv.store = &partitionReadStore{Store: srv.store, workerPools: pools}
	}
	workerA.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{"gen-n.gen.svc": {"10.95.29.1", "10.95.29.2"}}}
	workerB.generatorDiscovery.resolver = &fakeHostResolver{hosts: map[string][]string{}}
	remainderMakeStale(workerB, "gen-n.gen.svc", "10.95.29.2")
	workerA.runner.setLiveSlotForTest(1)
	if err := workerA.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("worker 1 bind: %v", err)
	}
	workerB.runner.setLiveSlotForTest(2)
	if err := workerB.bindAndValidateSlotGeneratorTargets(2); err != nil {
		t.Fatalf("worker 2 bind: %v", err)
	}
	targetsA, targetsB := remainderSlotTargets(backendA), remainderSlotTargets(backendB)
	if len(targetsA) != 0 || !targetsB["10.95.29.2:9090"] {
		t.Fatalf("(f): worker 1 targets = %v (want none), worker 2 targets = %v (want Y)", targetsA, targetsB)
	}
}

// lockedHostResolver is a fake resolver safe for concurrent lookups; an
// unknown host does not exist.
type lockedHostResolver struct {
	mu    sync.Mutex
	hosts map[string][]string
}

func (r *lockedHostResolver) set(host string, addrs ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hosts == nil {
		r.hosts = make(map[string][]string)
	}
	r.hosts[host] = addrs
}

func (r *lockedHostResolver) LookupHost(_ context.Context, host string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	addrs, ok := r.hosts[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return append([]string(nil), addrs...), nil
}

// TestR5HighUnresolvedSlotZeroNameOutlastsTheOrdinaryGiveUp (round-5 High,
// L3; round-6 M2): slot 0 lists a deleted member whose strict lookup fails
// on a broken search domain while the system resolver says it does not
// exist, so a worker cannot resolve it. The worker taking its slot keeps
// failing its bind; past the ordinary give-up budget it must keep the slot
// with admission closed (its own, longer budget applies:
// TestR6M2UnverifiedRecoveryStepsDownAfterItsOwnBudget), report the name on
// execution readiness, and finish recovery once the name resolves.
func TestR5HighUnresolvedSlotZeroNameOutlastsTheOrdinaryGiveUp(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	const name = "gen0-gone.gen.svc"
	priorRetry := generatorNameRetryDelay
	generatorNameRetryDelay = 20 * time.Millisecond
	t.Cleanup(func() { generatorNameRetryDelay = priorRetry })
	var searchDomainBroken atomic.Bool
	searchDomainBroken.Store(true)
	notFound := func(host string) error { return &net.DNSError{Err: "no such host", Name: host, IsNotFound: true} }
	srv.generatorDiscovery.resolver = &strictFallbackResolver{
		strict: func(_ context.Context, host string) ([]string, error) {
			if searchDomainBroken.Load() {
				return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
			}
			return nil, notFound(host)
		},
		lenient: func(_ context.Context, host string) ([]string, error) { return nil, notFound(host) },
	}
	srv.rawGeneratorTargets = []string{name + ":9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-r5h", map[int]string{1: "10.97.1.1:9090"})}
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); !errors.As(err, new(*slotTargetsUnverifiedError)) {
		t.Fatalf("fixture: a strict temporary failure plus a fallback NXDOMAIN must block the worker's bind as unverified, got %v", err)
	}
	leadership := srv.runner.leadership
	leadership.reconciling.Store(true) // acquire-time recovery: not admitted
	srv.leadership = leadership
	srv.executionRecoveryGiveUp = 100 * time.Millisecond
	var attempts atomic.Int32
	srv.executionRecoveryStep = func() error {
		attempts.Add(1)
		return srv.bindAndValidateSlotGeneratorTargets(1)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		leadership.leader.Store(false)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
		srv.leadership = nil
	})
	go func() {
		defer close(done)
		srv.recoverExecutionLeadership()
	}()

	// Attempts 1-3 run at about 0, 0.25 and 0.75 s: far past the 100 ms
	// give-up budget, after which a counted failure steps down.
	waitForCondition(t, 5*time.Second, func() bool { return attempts.Load() >= 3 }, "recovery retries past the give-up budget")
	if !leadership.IsLeader() {
		t.Fatal("High: a worker waiting on an unresolved slot 0 name stepped down")
	}
	if active, _, _ := srv.executionRecovery.snapshot(); !active {
		t.Fatal("High: recovery must still be in progress (admission closed)")
	}
	if targets := remainderSlotTargets(backend); len(targets) != 0 {
		t.Fatalf("worker targets while slot 0's name does not resolve = %v, want none", targets)
	}
	ready := remainderReadiness(t, srv, "?slot=1")
	if ready.Status == readinessStatusReady || !ready.Recovering || !ready.GeneratorTargetBindFailing ||
		ready.GeneratorTargetsUnresolvedSlot0 != 1 || !slices.Equal(ready.GeneratorTargetsUnresolvedSlot0Names, []string{name + ":9090"}) ||
		!strings.Contains(ready.Message, "slot 0 generator names") {
		t.Fatalf("M2: readiness while waiting = %+v; want recovering, failing, the unresolved name and the reason", ready)
	}

	searchDomainBroken.Store(false) // the name now resolves: it does not exist
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("recovery did not finish once slot 0's name resolved")
	}
	if !leadership.IsLeader() {
		t.Fatal("High: the worker lost its slot while waiting")
	}
	if active, _, _ := srv.executionRecovery.snapshot(); active {
		t.Fatal("recovery must be finished")
	}
	if targets := remainderSlotTargets(backend); !targets["10.97.1.1:9090"] {
		t.Fatalf("worker targets after slot 0's name resolved = %v, want 10.97.1.1:9090", targets)
	}
	if ready := remainderReadiness(t, srv, "?slot=1"); ready.GeneratorTargetBindFailing || ready.GeneratorTargetsUnresolvedSlot0 != 0 {
		t.Fatalf("readiness after recovery = %+v, want the bind no longer failing", ready)
	}
}

// TestR5L3SlotZeroNXDOMAINNeverBlocksAWorker (round-5 L3): a slot 0 name
// both lookups report as not existing resolves to nothing; it blocks no
// worker.
func TestR5L3SlotZeroNXDOMAINNeverBlocksAWorker(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	notFound := func(_ context.Context, host string) ([]string, error) {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	srv.generatorDiscovery.resolver = &strictFallbackResolver{strict: notFound, lenient: notFound}
	srv.rawGeneratorTargets = []string{"gen0-deleted.gen.svc:9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-r5nx", map[int]string{1: "10.97.4.1:9090"})}
	targets, ready, err := remainderBind(t, srv, backend, 1)
	if err != nil || !targets["10.97.4.1:9090"] || ready.GeneratorTargetBindFailing || ready.GeneratorTargetsUnresolvedSlot0 != 0 {
		t.Fatalf("L3: slot 0 NXDOMAIN: bind err=%v targets=%v readiness=%+v; want the worker bound and nothing failing", err, targets, ready)
	}
}

// TestR5L3AdmittedWorkerNarrowsAwayWhatAStaleSlotZeroNameReaches (round-5
// L3): an admitted worker has X and Z bound. Slot 0's name then reaches X,
// but only through a stale (last-good) answer: the worker's next bind fails
// as unverified and its narrow removes X, keeping Z.
func TestR5L3AdmittedWorkerNarrowsAwayWhatAStaleSlotZeroNameReaches(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	resolver := &lockedHostResolver{}
	resolver.set("gen0.gen.svc", "10.97.3.1")
	srv.generatorDiscovery.resolver = resolver
	srv.rawGeneratorTargets = []string{"gen0.gen.svc:9090"}
	pools := remainderPools("p-r5st", map[int]string{1: "10.97.3.5:9090"})
	pools[0].Members = append(pools[0].Members, &storage.FleetPoolMember{ID: "m-r5st-z", PoolID: pools[0].ID, GeneratorID: "g-r5st-z", Target: "10.97.3.6:9090", Status: "ready"})
	srv.store = &partitionReadStore{Store: srv.store, workerPools: pools}
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("first bind: %v", err)
	}
	if targets := remainderSlotTargets(backend); !targets["10.97.3.5:9090"] || !targets["10.97.3.6:9090"] {
		t.Fatalf("fixture: worker targets = %v, want X and Z bound", targets)
	}
	remainderMakeStale(srv, "gen0.gen.svc", "10.97.3.5")
	err := srv.bindAndValidateSlotGeneratorTargets(1)
	if !errors.As(err, new(*slotTargetsUnverifiedError)) {
		t.Fatalf("bind with slot 0's name stale = %v, want an unverified-names failure", err)
	}
	if targets := remainderSlotTargets(backend); targets["10.97.3.5:9090"] || !targets["10.97.3.6:9090"] {
		t.Fatalf("L3: worker targets after the narrow = %v, want X removed and Z kept", targets)
	}
	if ready := remainderReadiness(t, srv, "?slot=1"); !ready.GeneratorTargetBindFailing || ready.GeneratorTargetsUnresolvedSlot0 != 1 {
		t.Fatalf("readiness = %+v, want the failing bind and one unresolved slot 0 name", ready)
	}
}

// TestR5M1DiscoveryRechecksSlotZeroNamesBeforeAdding (round-5 M1): slot 0
// names pod P (at X); worker 1's dns:// fleet returns Y. P restarts at X'
// and the worker's fleet now returns X' too, while this controller's cached
// answer for P is still X. The worker's discovery must not add X'.
func TestR5M1DiscoveryRechecksSlotZeroNamesBeforeAdding(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	resolver := &lockedHostResolver{}
	resolver.set("gen0-pod.gen.svc", "10.97.2.1")
	resolver.set("gen-fleet.gen.svc", "10.97.2.2")
	resolver.set("gen-fleet-slot-1.gen.svc", "10.97.2.5")
	srv.generatorDiscovery.resolver = resolver
	srv.generatorDiscovery.vetAdded = srv.vetDiscoveredSlotTargets
	srv.rawGeneratorTargets = []string{"gen0-pod.gen.svc:9090", "dns://gen-fleet-slot-{slot}.gen.svc:9090"}
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("bind(1): %v", err)
	}
	if targets := remainderSlotTargets(backend); len(targets) != 1 || !targets["10.97.2.5:9090"] {
		t.Fatalf("fixture: worker targets = %v, want Y only", targets)
	}

	resolver.set("gen0-pod.gen.svc", "10.97.2.9")
	resolver.set("gen-fleet-slot-1.gen.svc", "10.97.2.5", "10.97.2.9")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.generatorDiscovery.runOnce(ctx)
	if targets := remainderSlotTargets(backend); targets["10.97.2.9:9090"] || !targets["10.97.2.5:9090"] {
		t.Fatalf("M1: worker targets after P moved to X' = %v, want X' withheld and Y kept", targets)
	}
	// The forced lookup refreshed the cache: the next bind excludes X'.
	if err := srv.bindAndValidateSlotGeneratorTargets(1); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	srv.generatorDiscovery.runOnce(ctx)
	if targets := remainderSlotTargets(backend); targets["10.97.2.9:9090"] || !targets["10.97.2.5:9090"] {
		t.Fatalf("worker targets after the rebind = %v, want X' excluded", targets)
	}
	srv.generatorDiscovery.mu.Lock()
	_, excluded := srv.generatorDiscovery.disallowed["10.97.2.9:9090"]
	srv.generatorDiscovery.mu.Unlock()
	if !excluded {
		t.Fatal("M1: the rebind's exclusions must carry X'")
	}

	// A new fleet address no other slot reaches is still added.
	resolver.set("gen-fleet-slot-1.gen.svc", "10.97.2.5", "10.97.2.9", "10.97.2.6")
	srv.generatorDiscovery.runOnce(ctx)
	if targets := remainderSlotTargets(backend); !targets["10.97.2.6:9090"] || targets["10.97.2.9:9090"] {
		t.Fatalf("worker targets after an unrelated fleet member joined = %v, want it added", targets)
	}
}

// TestR5M1DiscoveryCheckOnlyWithScaleOut (round-5 M1, invariant 9): the
// discovery check is installed with scale-out only.
func TestR5M1DiscoveryCheckOnlyWithScaleOut(t *testing.T) {
	for _, scaleOut := range []bool{false, true} {
		store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		srv := NewServer(ServerConfig{Store: store, MaxConcurrent: 1, GeneratorTargets: []string{"dns://gen.gen.svc:9090"}, ScaleOutEnabled: scaleOut, ScaleOutMaxSlots: 2})
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
		})
		if srv.generatorDiscovery == nil {
			t.Fatalf("scale-out=%v: fixture: generator discovery must exist", scaleOut)
		}
		if installed := srv.generatorDiscovery.vetAdded != nil; installed != scaleOut {
			t.Fatalf("scale-out=%v: discovery check installed=%v", scaleOut, installed)
		}
	}
}

// TestR5L1FailingBindsNeverAccumulateOwners (round-5 L1): each failing
// bind's owners join the view the latest applied partition set; owners only
// an earlier failing bind found are dropped.
func TestR5L1FailingBindsNeverAccumulateOwners(t *testing.T) {
	backend := newDistributedExecutionBackend(nil, time.Second, nil)
	backend.setSlotTargetOwnership(1, map[string][]int{"10.97.5.1:9090": {2}}, nil)
	backend.mergeSlotTargetOwnership(1, map[string][]int{"10.97.5.2:9090": {2}})
	if owners := backend.otherSlotTargetOwners("10.97.5.2:9090"); !slices.Equal(owners, []int{2}) {
		t.Fatalf("fixture: owners after the first failing bind = %v", owners)
	}
	backend.mergeSlotTargetOwnership(1, map[string][]int{"10.97.5.3:9090": {2}})
	if owners := backend.otherSlotTargetOwners("10.97.5.2:9090"); len(owners) != 0 {
		t.Fatalf("L1: owners only an earlier failing bind found = %v, want dropped", owners)
	}
	if owners := backend.otherSlotTargetOwners("10.97.5.3:9090"); !slices.Equal(owners, []int{2}) {
		t.Fatalf("latest failing bind's owners = %v, want [2]", owners)
	}
	if owners := backend.otherSlotTargetOwners("10.97.5.1:9090"); !slices.Equal(owners, []int{2}) {
		t.Fatalf("applied view's owners = %v, want [2] kept", owners)
	}
	backend.mergeSlotTargetOwnership(1, nil)
	if owners := backend.otherSlotTargetOwners("10.97.5.3:9090"); len(owners) != 0 {
		t.Fatalf("a failing bind with no owners must restore the applied view, got %v", owners)
	}
}

// TestR6M2UnverifiedRecoveryStepsDownAfterItsOwnBudget (round-6 M2): a
// worker whose bind keeps failing only on slot 0's unresolved names steps
// down once its own budget (10 minutes in production) runs out, so a fault
// in one replica's resolver cannot pin the slot there.
func TestR6M2UnverifiedRecoveryStepsDownAfterItsOwnBudget(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.runner.setLiveSlotForTest(1)
	// SQLite holds no worker-slot lease; the slot's lease lives in memory.
	leadership := newSlotExecutionLeadership(newMultiSlotMemoryLeaseStore(t, "r6-m2-leases.db"), "worker-m2", 1)
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("fixture: the worker must take slot 1")
	}
	leadership.reconciling.Store(true)
	srv.leadership = leadership
	srv.executionRecoveryGiveUp = time.Hour // the ordinary budget never applies here
	srv.executionRecoveryUnverifiedGiveUp = 400 * time.Millisecond
	var attempts atomic.Int32
	srv.executionRecoveryStep = func() error {
		attempts.Add(1)
		return &slotTargetsUnverifiedError{slot: 1, names: []string{"gen0-gone.gen.svc:9090"}}
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		leadership.leader.Store(false)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
		srv.leadership = nil
	})
	go func() {
		defer close(done)
		srv.recoverExecutionLeadership()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("M2: recovery waiting for slot 0's names never gave up")
	}
	if leadership.IsLeader() {
		t.Fatal("M2: the worker must step down once its unverified-names budget ran out")
	}
	if attempts.Load() < 2 {
		t.Fatalf("M2: attempts = %d, want retries before stepping down", attempts.Load())
	}
	if active, _, _ := srv.executionRecovery.snapshot(); active {
		t.Fatal("M2: recovery must be finished after stepping down")
	}
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("M2: the worker that gave up must not contend again during its cooldown")
	}
}

// scaleStateStore serves a fixed controller scale state.
type scaleStateStore struct {
	*storage.SQLiteStore
	state storage.ControllerScaleState
}

func (s *scaleStateStore) GetControllerScaleStateContext(context.Context) (storage.ControllerScaleState, error) {
	return s.state, nil
}

// TestR6M1RecoveringWorkerIsNotPlacementCapacity (round-6 M1): a worker
// slot's holder that is not admitted publishes the state "recovering", not
// "accepting", so placement and session routing skip it; once admitted it
// accepts again. Slot 0 keeps its state while it recovers.
func TestR6M1RecoveringWorkerIsNotPlacementCapacity(t *testing.T) {
	srv, st, _ := newScaleOutBindServer(t)
	srv.setBoundAddr("127.0.0.1:8091")
	srv.runner.setLiveSlotForTest(1)
	leadership := srv.runner.leadership
	srv.leadership = leadership
	t.Cleanup(func() { srv.leadership = nil })
	published := func() storage.ControllerInstanceRecord {
		t.Helper()
		if err := srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register: %v", err)
		}
		rows, err := st.ListLiveControllerInstancesContext(context.Background())
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		for _, row := range rows {
			if row.ID == srv.controllerID {
				return row
			}
		}
		t.Fatalf("no row for %s in %+v", srv.controllerID, rows)
		return storage.ControllerInstanceRecord{}
	}
	leadership.reconciling.Store(true)
	if row := published(); row.State != controllerStateRecovering || row.ExecutionSlot == nil || *row.ExecutionSlot != 1 {
		t.Fatalf("M1: a recovering worker published %+v; want state %q on slot 1", row, controllerStateRecovering)
	}
	if state := srv.controllerLifecycleStateForMetrics(); state != controllerStateRecovering {
		t.Fatalf("R7: a recovering worker's metrics state = %q, want %q", state, controllerStateRecovering)
	}
	// Draining takes precedence over recovering (R7). Registration reloads
	// the scale state from the store (which SQLite keeps only at its
	// default), so the drain is served by the store.
	// No UpdatedAt: the cache takes either state over the other.
	srv.store = &scaleStateStore{SQLiteStore: st, state: storage.ControllerScaleState{DesiredSlots: 2, DrainingSlots: []int{1}}}
	t.Cleanup(func() { srv.store = st })
	if row := published(); row.State != "draining" {
		t.Fatalf("R7: a draining worker that is not admitted published %q, want draining", row.State)
	}
	if state := srv.controllerLifecycleStateForMetrics(); state != "draining" {
		t.Fatalf("R7: a draining worker's metrics state = %q, want draining", state)
	}
	srv.store = st
	leadership.reconciling.Store(false)
	if row := published(); row.State != "accepting" {
		t.Fatalf("M1: an admitted worker published %q, want accepting", row.State)
	}
	if state := srv.controllerLifecycleStateForMetrics(); state == controllerStateRecovering {
		t.Fatal("R7: an admitted worker's metrics state must not be recovering")
	}
	srv.runner.setLiveSlotForTest(0)
	leadership.reconciling.Store(true)
	if row := published(); row.State != "accepting" || row.ExecutionSlot == nil || *row.ExecutionSlot != 0 {
		t.Fatalf("M1: slot 0 must keep its state while it recovers, got %+v", row)
	}
	leadership.reconciling.Store(false)
}

// TestR6L2FallbackOnlySlotZeroNameBlocksAWorkerBind (round-6 L2): one of
// slot 0's names that only the system-resolver fallback answers (the answer
// may lack an address slot 0 reaches) counts as unverified on a worker
// slot; the same name answered by the strict lookup does not.
func TestR6L2FallbackOnlySlotZeroNameBlocksAWorkerBind(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	const host = "gen0-partial.gen.svc"
	var strictAnswers atomic.Bool
	srv.generatorDiscovery.resolver = &strictFallbackResolver{
		strict: func(_ context.Context, h string) ([]string, error) {
			if strictAnswers.Load() {
				return []string{"10.97.8.1"}, nil
			}
			return nil, &net.DNSError{Err: "server misbehaving", Name: h, IsTemporary: true}
		},
		lenient: func(context.Context, string) ([]string, error) { return []string{"10.97.8.1"}, nil },
	}
	srv.rawGeneratorTargets = []string{host + ":9090"}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-r6l2", map[int]string{1: "10.97.8.2:9090"})}
	_, ready, err := remainderBind(t, srv, backend, 1)
	var unverified *slotTargetsUnverifiedError
	if !errors.As(err, &unverified) || !slices.Equal(unverified.names, []string{host + ":9090"}) || ready.GeneratorTargetsUnresolvedSlot0 != 1 {
		t.Fatalf("L2: a fallback-only slot 0 name: bind err=%v readiness=%+v; want it unverified", err, ready)
	}
	strictAnswers.Store(true)
	remainderForgetNames(srv)
	targets, ready, err := remainderBind(t, srv, backend, 1)
	if err != nil || !targets["10.97.8.2:9090"] || targets["10.97.8.1:9090"] || ready.GeneratorTargetsUnresolvedSlot0 != 0 {
		t.Fatalf("control: a strictly resolved slot 0 name: bind err=%v targets=%v readiness=%+v; want the worker bound", err, targets, ready)
	}
}

// TestR6L3RefreshNamesCapsParallelLookups (round-6 L3): a forced refresh of
// many slot 0 names runs at most generatorRefreshParallelism lookups at once
// and still answers every name.
func TestR6L3RefreshNamesCapsParallelLookups(t *testing.T) {
	var inFlight, peak atomic.Int32
	lookup := func(context.Context, string) ([]string, error) {
		n := inFlight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		inFlight.Add(-1)
		return []string{"10.97.9.1"}, nil
	}
	keys := &generatorEndpointKeys{ctx: context.Background(), resolver: &strictFallbackResolver{strict: lookup, lenient: lookup}, names: &generatorNameCache{}}
	var raws []string
	for i := range 12 {
		raws = append(raws, "gen0-"+strconv.Itoa(i)+".gen.svc:9090")
	}
	keys.refreshNames(raws)
	if got := peak.Load(); got > generatorRefreshParallelism || got < 2 {
		t.Fatalf("L3: peak concurrent lookups = %d, want between 2 and %d", got, generatorRefreshParallelism)
	}
	if len(keys.answers) != len(raws) {
		t.Fatalf("L3: answered %d of %d names", len(keys.answers), len(raws))
	}
	for host, answer := range keys.answers {
		if !answer.ok || !slices.Equal(answer.addrs, []string{"10.97.9.1"}) {
			t.Fatalf("L3: %s = %+v, want resolved", host, answer)
		}
	}
}

// TestR6L4ReadinessNamesUnresolvedSlotZeroNamesOnlyToAuthenticatedCallers
// (round-6 L4): with authentication on, an anonymous caller of the public
// readiness route sees how many of slot 0's names do not resolve but not
// the names; an authenticated caller sees both.
func TestR6L4ReadinessNamesUnresolvedSlotZeroNamesOnlyToAuthenticatedCallers(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	enableTrustedHeaderAuth(t, srv)
	const name = "gen0-hidden.gen.svc:9090"
	notFound := func(_ context.Context, host string) ([]string, error) {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	srv.generatorDiscovery.resolver = &strictFallbackResolver{
		strict: func(_ context.Context, host string) ([]string, error) {
			return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
		},
		lenient: notFound,
	}
	srv.rawGeneratorTargets = []string{name}
	srv.store = &partitionReadStore{Store: srv.store, workerPools: remainderPools("p-r6l4", map[int]string{1: "10.97.7.1:9090"})}
	srv.runner.setLiveSlotForTest(1)
	if err := srv.bindAndValidateSlotGeneratorTargets(1); !errors.As(err, new(*slotTargetsUnverifiedError)) {
		t.Fatalf("fixture: the worker's bind must fail as unverified, got %v", err)
	}
	read := func(mutate func(*http.Request)) (ExecutionReadinessResponse, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/execution-readiness?slot=1", nil)
		if mutate != nil {
			mutate(req)
		}
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, req)
		var body ExecutionReadinessResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
		return body, rec.Body.String()
	}
	anonymous, raw := read(nil)
	if anonymous.GeneratorTargetsUnresolvedSlot0 != 1 || len(anonymous.GeneratorTargetsUnresolvedSlot0Names) != 0 || strings.Contains(raw, "gen0-hidden") {
		t.Fatalf("L4: anonymous readiness = %s; want the count without the name", raw)
	}
	authenticated, raw := read(func(r *http.Request) { r.Header.Set("X-Auth-Request-User", "viewer-1") })
	if authenticated.GeneratorTargetsUnresolvedSlot0 != 1 || !slices.Equal(authenticated.GeneratorTargetsUnresolvedSlot0Names, []string{name}) {
		t.Fatalf("L4: authenticated readiness = %s; want the count and %s", raw, name)
	}
}

// TestR7RecoveringWorkerIsSkippedByPlacement (round-7 Low): the primary's
// placement lists a worker slot while its holder is admitted, and skips it
// while the holder publishes recovering.
func TestR7RecoveringWorkerIsSkippedByPlacement(t *testing.T) {
	store, keyPath, _, _, primary, _ := setupWP24PrimaryAndStandby(t)
	worker := startWP24ControllerNode(t, store, "ctrl-worker-r7", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	ctx := context.Background()
	placesSlotOne := func() bool {
		t.Helper()
		if err := worker.srv.registerControllerInstanceOnce(ctx); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		candidates, _, err := primary.srv.listSlotPlacementCandidates(ctx)
		if err != nil {
			t.Fatalf("listSlotPlacementCandidates: %v", err)
		}
		return slices.ContainsFunc(candidates, func(c slotPlacementCandidate) bool { return c.Slot == 1 })
	}
	if !placesSlotOne() {
		t.Fatal("fixture: placement must list an admitted worker's slot")
	}
	worker.srv.leadership.reconciling.Store(true)
	t.Cleanup(func() { worker.srv.leadership.reconciling.Store(false) })
	if placesSlotOne() {
		t.Fatal("R7: placement must skip a recovering worker's slot")
	}
}

// TestR7AutoscalerIgnoresRecoveringSlotLoad (round-7 Low): a recovering
// worker refuses every grant, so its load score neither holds off scale-out
// (its near-zero score while every other open slot is busy) nor counts for or
// against scale-in: the other open slots decide.
func TestR7AutoscalerIgnoresRecoveringSlotLoad(t *testing.T) {
	settings := defaultControllerScalingSettings()
	slot := func(n int) *int { return &n }
	busy := storage.ControllerInstanceRecord{ID: "primary", ExecutionSlot: slot(0), State: "accepting", LoadScoreMilli: 950}
	quiet := busy
	quiet.LoadScoreMilli = 10
	idle := storage.ControllerInstanceRecord{ID: "worker-idle", ExecutionSlot: slot(1), State: "accepting", LoadScoreMilli: 10}
	stuck := storage.ControllerInstanceRecord{ID: "worker-stuck", ExecutionSlot: slot(1), State: controllerStateRecovering, LoadScoreMilli: 10}
	stuckLoaded := stuck
	stuckLoaded.LoadScoreMilli = 900
	open := []int{0, 1}

	if aboveScaleOut, abovePlacement, _ := openSlotLoadSignals(open, map[int]storage.ControllerInstanceRecord{0: busy, 1: idle}, nil, settings); aboveScaleOut || abovePlacement {
		t.Fatal("fixture: an idle accepting worker is capacity")
	}
	if aboveScaleOut, abovePlacement, _ := openSlotLoadSignals(open, map[int]storage.ControllerInstanceRecord{0: busy, 1: stuck}, nil, settings); !aboveScaleOut || !abovePlacement {
		t.Fatalf("R7: a recovering worker held off scale-out: above scale-out %v, above placement %v", aboveScaleOut, abovePlacement)
	}
	for _, worker := range []storage.ControllerInstanceRecord{stuck, stuckLoaded} {
		if _, _, belowScaleIn := openSlotLoadSignals(open, map[int]storage.ControllerInstanceRecord{0: quiet, 1: worker}, nil, settings); !belowScaleIn {
			t.Fatalf("R7: a recovering worker (load %d) held off scale-in while every other open slot is quiet", worker.LoadScoreMilli)
		}
		if _, _, belowScaleIn := openSlotLoadSignals(open, map[int]storage.ControllerInstanceRecord{0: busy, 1: worker}, nil, settings); belowScaleIn {
			t.Fatalf("R7: a recovering worker (load %d) counted toward scale-in while another open slot is busy", worker.LoadScoreMilli)
		}
	}
	if _, _, belowScaleIn := openSlotLoadSignals(open, map[int]storage.ControllerInstanceRecord{0: quiet}, nil, settings); belowScaleIn {
		t.Fatal("an open slot with no live controller clears the signals")
	}
}

// TestR7UnverifiedRunEndCoversAGracefulRelinquish (round-7 M-b): the delay
// after which a recovery waiting for slot 0's names ends the slot's runs
// covers the longest their generators can keep running after the lost term
// released its lease at once: the lease TTL the generators keep the term's
// epoch for, plus the largest orphan grace, abandonment drain and post-drain
// stop the generators accept. Each term is checked against its source (round-8
// L6): the lease every leadership takes, the generator package's limits and
// stop timings, and the external runners' lease and cleanup.
func TestR7UnverifiedRunEndCoversAGracefulRelinquish(t *testing.T) {
	// A term's epoch lasts at most the lease's remaining time (the claim's
	// TTL is what is left of the lease, less transit), so at most the TTL
	// every leadership takes its lease for.
	leaseStore := newMultiSlotMemoryLeaseStore(t, "r8-l6-leases.db")
	for name, leadership := range map[string]*executionLeadership{
		"slot 0":     newExecutionLeadership(leaseStore, "l6-primary"),
		"one slot":   newSlotExecutionLeadership(leaseStore, "l6-worker", 1),
		"many slots": newMultiSlotExecutionLeadership(leaseStore, "l6-multi", 3),
	} {
		if leadership.ttl <= 0 || leadership.ttl > defaultExecutionLeaseTTL {
			t.Fatalf("L6: a %s leadership takes its lease for %s; the run end assumes at most %s", name, leadership.ttl, defaultExecutionLeaseTTL)
		}
	}
	if runSupervisionHardStopContract < generatorrpc.RunSupervisionHardGrace || runSupervisionSafetyExitContract < generatorrpc.SafetyExitDelay {
		t.Fatalf("L6: generators stop %s + %s after the drain; the run end assumes %s + %s",
			generatorrpc.RunSupervisionHardGrace, generatorrpc.SafetyExitDelay, runSupervisionHardStopContract, runSupervisionSafetyExitContract)
	}
	// The hard grace of a run that records an iPad's screen fits into what
	// the external runners need anyway: it makes no fence longer.
	if external := externalRunnerOwnerLeaseContract + externalRunnerCleanupExitContract; runSupervisionPostDrainContract != external {
		t.Fatalf("the fence after the drain is %s, want the external runners' %s", runSupervisionPostDrainContract, external)
	}
	if externalRunnerOwnerLeaseContract < javasidecar.RunnerOwnerLeaseTTL || externalRunnerCleanupExitContract < javasidecar.RuntimeLeaseCleanupDeadline {
		t.Fatalf("L6: external runners stop %s + %s after the drain; the run end assumes %s + %s",
			javasidecar.RunnerOwnerLeaseTTL, javasidecar.RuntimeLeaseCleanupDeadline, externalRunnerOwnerLeaseContract, externalRunnerCleanupExitContract)
	}
	limits, err := generatorrpc.RunSupervisionConfigFromEnv(func(key string) string {
		return map[string]string{"APEXLOAD_GENERATOR_ABANDON_DRAIN": "10s", "APEXLOAD_GENERATOR_MAX_ADOPTION_GRACE": "120s"}[key]
	})
	if err != nil {
		t.Fatalf("the generators' largest limits: %v", err)
	}
	for key, value := range map[string]string{"APEXLOAD_GENERATOR_ABANDON_DRAIN": "10001ms", "APEXLOAD_GENERATOR_MAX_ADOPTION_GRACE": "121s"} {
		if _, err := generatorrpc.RunSupervisionConfigFromEnv(func(k string) string {
			if k == key {
				return value
			}
			return ""
		}); err == nil {
			t.Fatalf("fixture: generators accept %s=%s, above the limits this test assumes", key, value)
		}
	}
	if generatorUnsupervisedLoadCeiling < limits.MaxAdoptionGrace || maxRunSupervisionAbandonDrainContract < limits.Drain {
		t.Fatalf("L6: generators accept a %s grace and a %s drain; the run end assumes %s and %s",
			limits.MaxAdoptionGrace, limits.Drain, generatorUnsupervisedLoadCeiling, maxRunSupervisionAbandonDrainContract)
	}
	worst := defaultExecutionLeaseTTL + limits.MaxAdoptionGrace + limits.Drain +
		max(generatorrpc.RunSupervisionHardGrace+generatorrpc.SafetyExitDelay, javasidecar.RunnerOwnerLeaseTTL+javasidecar.RuntimeLeaseCleanupDeadline)
	if slotTargetsUnverifiedRunFailAfter < worst {
		t.Fatalf("M-b: runs end %s after the slot is taken, but generators may run %s after a graceful relinquish", slotTargetsUnverifiedRunFailAfter, worst)
	}
	if slotTargetsUnverifiedRunFailAfter > worst+10*time.Second {
		t.Fatalf("runs end %s after the slot is taken; the bound is %s", slotTargetsUnverifiedRunFailAfter, worst)
	}
}

// TestR7ContinueRunResumesWhenSlotZeroNamesResolveInTime (round-7 H-a): a
// continue-policy run that its generator keeps orphaned stays RUNNING and
// unadopted while the controller's bind waits for slot 0's names, so when the
// names resolve within the generator's grace the ordinary recovery adopts and
// resumes it instead of ending it. (Its end when they do not resolve is
// TestUnverifiedRecoveryEndsTheSlotsRunsAcrossSuccessors, on PostgreSQL.)
// Slot 0's lease stands in for the worker slot's: SQLite holds no worker-slot
// lease, and this run recovery does not depend on the slot.
func TestR7ContinueRunResumesWhenSlotZeroNamesResolveInTime(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_GENERATOR_ARCHIVE_MIN_FREE_BYTES", "1")
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(target.Close)
	client, _ := newTestGeneratorRPCClient(t, "gen-real", 10, generatorrpc.WithExecution(), generatorrpc.WithExecutionEpochStatePath(filepath.Join(t.TempDir(), "epoch.json")))
	srv, st, _ := newScaleOutBindServer(t)
	ctx := context.Background()
	const id = "r7-resume"

	// The lost term stages and commits the run with an adoption grace.
	lost := newExecutionLeadership(st, "lost-leader")
	lost.tick()
	lostOwner, lostGeneration := lost.executionLeaseTerm()
	if _, err := client.ClaimExecutionEpoch(ctx, lostGeneration, lostOwner, 400*time.Millisecond); err != nil {
		t.Fatalf("lost term epoch claim: %v", err)
	}
	content := []byte(fmt.Sprintf(`{"name":"r7-resume","protocol":"http","config":{"base_url":%q,"think_time":{"type":"fixed","mean_ms":50}},"actions":[{"name":"request","type":"GET","target":"/","think_time_after":true}]}`, target.URL))
	digest := sha256.Sum256(content)
	hash := hex.EncodeToString(digest[:])
	token := bytes.Repeat([]byte{5}, generatorrpc.RunSupervisionTokenSize)
	if _, err := client.DistributeScript(ctx, generatorrpc.Script{ID: "script", ExecutionGeneration: lostGeneration, Content: content, ContentHash: hash}); err != nil {
		t.Fatalf("distribute script: %v", err)
	}
	if assign, err := client.AssignWork(ctx, generatorrpc.Assignment{
		TestID: id, GroupName: "ga", ScriptID: "script", ScriptContent: content, ExpectedScriptHash: hash,
		VUserCount: 1, ExecutionGeneration: lostGeneration, TargetDuration: time.Minute,
		RunSupervisionToken: token, AdoptionGrace: 30 * time.Second,
	}); err != nil || !assign.Accepted {
		t.Fatalf("assign work = (%+v, %v)", assign, err)
	}
	if claim, err := client.ClaimRunSupervision(ctx, generatorrpc.RunSupervisionClaim{TestID: id, ExecutionGeneration: lostGeneration, Token: token, RequestedTTL: time.Minute, ExecutionLeaseOwnerID: lostOwner}); err != nil || !claim.Accepted {
		t.Fatalf("supervision claim = (%+v, %v)", claim, err)
	}
	if commit, err := client.CommitWorkSupervisedAt(ctx, id, lostGeneration, time.Now().Add(100*time.Millisecond), token); err != nil || !commit.Accepted {
		t.Fatalf("commit = (%+v, %v)", commit, err)
	}
	if err := st.ReleaseSchedulerLease(executionLeaseName, lostOwner); err != nil {
		t.Fatalf("release lost lease: %v", err)
	}
	time.Sleep(600 * time.Millisecond) // the lost term's epoch lapses; the run is orphaned

	wrapper := testContinuityWrapper(t)
	runner := NewTestRunner(10, NewHub(), st, WithRunContinuityKeyWrapper(wrapper))
	t.Cleanup(runner.beginShutdown)
	successor := newExecutionLeadership(st, "successor")
	successor.tick()
	if !successor.IsLeader() {
		t.Fatal("fixture: the successor must take the slot")
	}
	runner.leadership = successor
	runner.durableExecutionFence = true
	backend := newDistributedExecutionBackend([]string{"gen-real"}, 5*time.Second, func(context.Context, string) (generatorClient, error) { return client, nil })
	backend.enableRunSupervision(time.Minute, 10*time.Second)
	runner.execution = backend
	started := time.Now().UTC()
	if err := st.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", StartTime: started, StartedAt: &started, Groups: []any{},
		Assignment: &GeneratorAssignmentSettings{FailoverPolicy: failoverPolicyContinue}}); err != nil {
		t.Fatalf("save run: %v", err)
	}
	sealed, err := sealRunSupervisionToken(ctx, wrapper, id, lostGeneration, token)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	checkpoint, _ := json.Marshal(runContinuityCheckpoint{
		Version: runContinuityCheckpointVersion, ExecutionGeneration: lostGeneration, ExecutionLeaseOwnerID: lostOwner,
		RunSupervisionToken: sealed, Shards: map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: "gen-real", VUsers: 1, ShardCount: 1}}},
	})
	successorOwner, _ := successor.executionLeaseTerm()
	if result, err := st.UpdateTestContinuityCheckpointIfLeaseHeld(id, string(checkpoint), executionLeaseName, successorOwner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("persist checkpoint: %s %v", result, err)
	}

	successor.reconciling.Store(true) // acquisition recovery: not admitted
	origRunner, origLeadership := srv.runner, srv.leadership
	srv.runner, srv.leadership = runner, successor
	srv.executionRecoveryUnverifiedRunFailAfter = time.Minute // never reached here
	var attempts atomic.Int32
	srv.executionRecoveryStep = func() error {
		if attempts.Add(1) <= 3 {
			return &slotTargetsUnverifiedError{slot: 0, names: []string{"gen0-gone.gen.svc:9090"}}
		}
		return runner.reloadAndReconcile() // the names resolved: the ordinary run recovery
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		successor.leader.Store(false)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
		srv.runner, srv.leadership = origRunner, origLeadership
	})
	go func() {
		defer close(done)
		srv.recoverExecutionLeadership()
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("recovery did not finish once the names resolved")
	}
	if active, _, _ := srv.executionRecovery.snapshot(); active || attempts.Load() != 4 {
		t.Fatalf("fixture: recovery active=%v after %d attempts; want it finished on the fourth", active, attempts.Load())
	}
	if record, err := st.GetTest(id); err != nil || record.Status != "RUNNING" || strings.Contains(record.Error, slotTargetsUnverifiedHoldPhrase) || record.EndTime != nil {
		t.Fatalf("H-a: the continue-policy run after the names resolved = %+v %v; want it RUNNING, adopted rather than ended", record, err)
	}
	successor.reconciling.Store(false)
	runner.resumeAdoptedRuns()
	_, newGeneration := successor.executionLeaseTerm()
	waitForCondition(t, 10*time.Second, func() bool {
		runner.mu.RLock()
		defer runner.mu.RUnlock()
		test := runner.tests[id]
		return test != nil && test.remoteActivated && test.Status == "RUNNING" && test.executionGeneration == newGeneration
	}, "the adopted run resumes under the successor's term")
	if err := runner.StopTest(id); err != nil {
		t.Logf("stop after test: %v", err)
	}
}

// TestR8L1UnverifiedHoldKeepsItsNoteAfterALongPriorReason (round-8 L1): the
// hold of a run whose recorded reason is long keeps the note that marks it,
// so the run can still be ended or attested; the reason still leads (a CI
// abort reason is read from its start), the outcome is unchanged, and
// holding the run again changes nothing. A note too long to follow the
// reason still keeps the CI abort reason first (round-9 L2).
func TestR8L1UnverifiedHoldKeepsItsNoteAfterALongPriorReason(t *testing.T) {
	note := slotTargetsUnverifiedHoldNote(&slotTargetsUnverifiedError{slot: 1, names: []string{"gen0-gone.gen.svc:9090"}})
	long := strings.Repeat("x", 1000)
	for _, tc := range []struct {
		name, status, reason, outcome, ciReason string
	}{
		{"CI abort in progress", "STOPPING", "ci abort reason: timed_out; " + long, "ABORTED", "timed_out"},
		{"held by reconcile", "STOPPING", reconciledInterruptedRunHoldReason("RUNNING", "generator crashed: "+long) + "; " + interruptedDistributedStopReason, "FAILED", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message := interruptedDistributedHoldMessage(slotTargetsUnverifiedHoldDetail(tc.status, tc.reason, note))
			if !strings.Contains(message, slotTargetsUnverifiedHoldPhrase) {
				t.Fatalf("L1: the stored reason lost the hold's note: %q", message)
			}
			outcome, prior := interruptedRunOutcome(withoutInterruptedDistributedStopReason(message))
			if outcome != tc.outcome {
				t.Fatalf("L1: outcome = %s, want %s", outcome, tc.outcome)
			}
			if got := ciAbortReasonFromError(prior); got != tc.ciReason {
				t.Fatalf("L1: CI abort reason = %q, want %q (prior %q)", got, tc.ciReason, prior)
			}
			if again := interruptedDistributedHoldMessage(slotTargetsUnverifiedHoldDetail("STOPPING", message, note)); again != message {
				t.Fatalf("L1: holding the run again changed its reason:\n%q\n%q", message, again)
			}
		})
	}
	// A note that alone fills the reason leads it, ahead of a long reason,
	// behind the reason's CI abort reason (R9 L2): dozens of slot 0 names,
	// and a note that leaves too little room for that reason uncut.
	names := make([]string, 60)
	for i := range names {
		names[i] = fmt.Sprintf("gen0-%02d.generators.loadtest.svc:9090", i)
	}
	const room = 10 // < len("ci abort reason: timed_out")
	base := len(slotTargetsUnverifiedHoldNote(&slotTargetsUnverifiedError{slot: 1, names: []string{""}}))
	tight := strings.Repeat("n", interruptedHoldDetailMaxBytes-len(adoptedRunPendingAbortedProofPrefix)-len("; ")-room-base)
	for _, tc := range []struct {
		name  string
		names []string
	}{{"dozens of names", names}, {"no room for the CI abort reason", []string{tight}}} {
		t.Run(tc.name, func(t *testing.T) {
			longNote := slotTargetsUnverifiedHoldNote(&slotTargetsUnverifiedError{slot: 1, names: tc.names})
			message := interruptedDistributedHoldMessage(slotTargetsUnverifiedHoldDetail("STOPPING", "ci abort reason: timed_out; "+long, longNote))
			if !strings.Contains(message, slotTargetsUnverifiedHoldPhrase) {
				t.Fatalf("L1: a long note was cut away: %q", message)
			}
			outcome, prior := interruptedRunOutcome(withoutInterruptedDistributedStopReason(message))
			if outcome != "ABORTED" {
				t.Fatalf("L1: outcome with a long note = %s, want ABORTED", outcome)
			}
			if got := ciAbortReasonFromError(prior); got != "timed_out" {
				t.Fatalf("R9 L2: CI abort reason with a long note = %q, want timed_out (prior %q)", got, prior)
			}
			if again := interruptedDistributedHoldMessage(slotTargetsUnverifiedHoldDetail("STOPPING", message, longNote)); again != message {
				t.Fatalf("holding the run again changed its reason:\n%q\n%q", message, again)
			}
		})
	}
}

// TestR8L3RecoveringHolderAttestationNeedsScaleOutAndAWorkerSlot (round-8
// L3): a holder whose recovery waits takes the attestation of a run that
// recovery held only on a worker slot with scale-out on; slot 0, and every
// controller with scale-out off, refuses it until admitted (503), as before.
func TestR8L3RecoveringHolderAttestationNeedsScaleOutAndAWorkerSlot(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.runner.setLiveSlotForTest(1)
	leadership := srv.runner.leadership
	srv.leadership = leadership
	leadership.reconciling.Store(true) // acquisition recovery: not admitted
	srv.executionRecovery.begin(time.Now())
	const id = "r8-l3-held"
	held := &ManagedTest{ID: id, Status: "STOPPING", executionSlot: 1, placementState: "in_window",
		Error: interruptedDistributedHoldMessage(slotTargetsUnverifiedHoldDetail("RUNNING", "",
			slotTargetsUnverifiedHoldNote(&slotTargetsUnverifiedError{slot: 1, names: []string{"gen0-gone.gen.svc:9090"}})))}
	srv.runner.mu.Lock()
	srv.runner.tests[id] = held
	srv.runner.mu.Unlock()
	t.Cleanup(func() {
		srv.runner.mu.Lock()
		delete(srv.runner.tests, id)
		srv.runner.mu.Unlock()
		srv.executionRecovery.finish()
		leadership.reconciling.Store(false)
		srv.leadership = nil
		srv.scaleOutEnabled = true
	})
	if !srv.recoveringSlotHolderMayResolve(id) {
		t.Fatal("fixture: a recovering worker-slot holder takes the attestation of a run its recovery held")
	}
	resolve := func() int {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+id+"/interrupted-stop/resolve",
			strings.NewReader(`{"attestation":"`+interruptedRunResolutionAttestation+`","note":"generator pods deleted"}`))
		req.SetPathValue("id", id)
		srv.handleResolveInterruptedRun(rec, req)
		return rec.Code
	}
	srv.scaleOutEnabled = false
	if code := resolve(); code != http.StatusServiceUnavailable {
		t.Fatalf("L3: attestation on a controller that is not admitted, with scale-out off = %d, want 503", code)
	}
	srv.scaleOutEnabled = true
	srv.runner.setLiveSlotForTest(0)
	srv.runner.mu.Lock()
	held.executionSlot = 0
	srv.runner.mu.Unlock()
	if code := resolve(); code != http.StatusServiceUnavailable {
		t.Fatalf("L3: attestation on a slot-0 holder that is not admitted = %d, want 503", code)
	}
	srv.runner.mu.RLock()
	status, endTime := held.Status, held.EndedAt
	srv.runner.mu.RUnlock()
	if status != "STOPPING" || endTime != nil {
		t.Fatalf("L3: the refused attestation changed the run: %s %v", status, endTime)
	}
}

// drainingScaleStateStore serves a controller scale state, once set, over a
// shared multi-slot store (SQLite keeps it only at its default).
type drainingScaleStateStore struct {
	*multiSlotMemoryLeaseStore
	state atomic.Pointer[storage.ControllerScaleState]
}

func (s *drainingScaleStateStore) GetControllerScaleStateContext(ctx context.Context) (storage.ControllerScaleState, error) {
	if state := s.state.Load(); state != nil {
		return *state, nil
	}
	return s.multiSlotMemoryLeaseStore.GetControllerScaleStateContext(ctx)
}

// TestR8L5DrainingWorkerThatIsNotAdmittedIsSkippedByBoundPlacement (round-8
// L5): a worker slot's holder that is not admitted publishes draining while
// its slot drains (R7), yet placement of a run bound to that slot, which
// takes a draining holder, skips it: it would refuse the grant. Once
// admitted it is placed again. The flag is not shown in the API's view.
func TestR8L5DrainingWorkerThatIsNotAdmittedIsSkippedByBoundPlacement(t *testing.T) {
	store, keyPath, _, _, primary, _ := setupWP24PrimaryAndStandby(t)
	workerStore := &drainingScaleStateStore{multiSlotMemoryLeaseStore: store}
	worker := startWP24ControllerNode(t, workerStore, "ctrl-worker-r8", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	ctx := context.Background()
	// Registration reloads the scale state from the store; no UpdatedAt, so
	// the cache takes it.
	workerStore.state.Store(&storage.ControllerScaleState{DesiredSlots: 2, DrainingSlots: []int{1}})
	published := func() storage.ControllerInstanceRecord {
		t.Helper()
		if err := worker.srv.registerControllerInstanceOnce(ctx); err != nil {
			t.Fatalf("register worker: %v", err)
		}
		rows, err := store.ListLiveControllerInstancesContext(ctx)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		for _, row := range rows {
			if row.ID == worker.srv.controllerID {
				return row
			}
		}
		t.Fatalf("no row for %s", worker.srv.controllerID)
		return storage.ControllerInstanceRecord{}
	}
	boundPlacesSlotOne := func() bool {
		t.Helper()
		candidates, _, err := primary.srv.listSlotPlacementCandidatesForBoundSlot(ctx, 1)
		if err != nil {
			t.Fatalf("listSlotPlacementCandidatesForBoundSlot: %v", err)
		}
		return slices.ContainsFunc(candidates, func(c slotPlacementCandidate) bool { return c.Slot == 1 })
	}
	if row := published(); row.State != "draining" {
		t.Fatalf("fixture: an admitted worker on a draining slot published %q, want draining", row.State)
	}
	if !boundPlacesSlotOne() {
		t.Fatal("fixture: placement bound to a draining slot takes its admitted holder")
	}
	worker.srv.leadership.reconciling.Store(true)
	t.Cleanup(func() { worker.srv.leadership.reconciling.Store(false) })
	row := published()
	if row.State != "draining" {
		t.Fatalf("R7: a draining worker that is not admitted published %q, want draining", row.State)
	}
	if boundPlacesSlotOne() {
		t.Fatal("L5: placement bound to a draining slot took a holder that is not admitted")
	}
	if _, shown := publicLoadComponents(row.LoadComponents)[executionAdmissionClosedComponent]; shown {
		t.Fatal("L5: the API view shows the internal admission flag")
	}
	worker.srv.leadership.reconciling.Store(false)
	if row := published(); row.LoadComponents[executionAdmissionClosedComponent] != 0 {
		t.Fatalf("L5: an admitted worker still publishes the admission flag: %v", row.LoadComponents)
	}
	if !boundPlacesSlotOne() {
		t.Fatal("L5: once admitted, the draining slot's holder is placed again")
	}
}

// TestR9MNewerFailingBindKeepsRecoveryFromAnOlderSuccess (round-9 Medium):
// recovery's bind computes a partition that would succeed, but a later bind
// of the same slot (a drop-pool or metadata-patch bind) fails first and
// narrows the partition in force. Recovery's computation, now superseded,
// must report that failure instead of success, so recovery neither marks
// the slot's targets bound nor goes on to admission; the next bind that
// succeeds does both. On a worker slot the superseded success reports slot
// 0's unresolved names as such, and recovery refuses a bind that returns no
// error without a partition in force.
func TestR9MNewerFailingBindKeepsRecoveryFromAnOlderSuccess(t *testing.T) {
	t.Run("recovery overtaken by a failing bind", func(t *testing.T) {
		srv, _, backend := newScaleOutBindServer(t)
		srv.rawGeneratorTargets = []string{"10.95.9.1:9090"}
		stall := &partitionReadStore{Store: srv.store, block: make(chan struct{}), entered: make(chan struct{}), blockFirstOnly: true}
		srv.store = stall
		steps := make(chan error, 1)
		go func() { steps <- srv.runExecutionRecoverySteps() }()
		select {
		case <-stall.entered:
		case <-time.After(5 * time.Second):
			close(stall.block)
			t.Fatal("fixture: recovery's bind never reached the store")
		}
		newerErr := srv.applySlotTargetPartition(0, srv.slotTargetBindSeq.Add(1), &slotTargetPartition{conflicts: []string{"injected: 10.95.9.1:9090 is configured for slots 0 and 1"}})
		if newerErr == nil {
			close(stall.block)
			t.Fatal("fixture: the later bind must fail")
		}
		close(stall.block)
		var err error
		select {
		case err = <-steps:
		case <-time.After(10 * time.Second):
			t.Fatal("recovery steps never returned")
		}
		if !errors.Is(err, newerErr) {
			t.Fatalf("M: recovery steps after a later failing bind = %v; want that bind's error %v", err, newerErr)
		}
		if srv.executionRecovery.slotTargetsBound() || backend.slotTargetOwnershipApplied(0) {
			t.Fatal("M: recovery took a partition the later bind refused as bound")
		}
		for _, spec := range backend.configuredTargetSpecs() {
			if spec.Address == "10.95.9.1:9090" {
				t.Fatal("M: the superseded computation applied its targets")
			}
		}
		if ready := remainderReadiness(t, srv, ""); !ready.GeneratorTargetBindFailing {
			t.Fatal("fixture: readiness reports the later bind failing")
		}
		if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
			t.Fatalf("fixture: the next bind: %v", err)
		}
		if !srv.slotTargetPartitionInForce(0) {
			t.Fatal("M: a bind that applied its partition must put it in force")
		}
	})
	t.Run("worker slot keeps the unverified names", func(t *testing.T) {
		srv, _, backend := newScaleOutBindServer(t)
		srv.runner.setLiveSlotForTest(1)
		older, newer := srv.slotTargetBindSeq.Add(1), srv.slotTargetBindSeq.Add(1)
		if err := srv.applySlotTargetPartition(1, newer, &slotTargetPartition{unverifiedSlot0Names: []string{"gen0-gone.gen.svc:9090"}}); err == nil {
			t.Fatal("fixture: the later bind must fail")
		}
		err := srv.applySlotTargetPartition(1, older, &slotTargetPartition{staticTargets: []string{"10.95.9.2:9090"}})
		var unverified *slotTargetsUnverifiedError
		if !errors.As(err, &unverified) || unverified.slot != 1 || !slices.Equal(unverified.names, []string{"gen0-gone.gen.svc:9090"}) {
			t.Fatalf("M: an older success after a later bind failed on slot 0's names = %v; want that failure", err)
		}
		if srv.executionRecovery.slotTargetsBound() || backend.slotTargetOwnershipApplied(1) {
			t.Fatal("M: the superseded success marked the slot's targets bound")
		}
	})
	t.Run("a bind that returns no error without a partition", func(t *testing.T) {
		srv, _, _ := newScaleOutBindServer(t)
		srv.rawGeneratorTargets = []string{"10.95.9.3:9090"}
		// The term is lost while the bind runs: it applies nothing and
		// returns no error.
		srv.runner.leadership.leader.Store(false)
		t.Cleanup(func() { srv.runner.leadership.leader.Store(true) })
		if err := srv.runExecutionRecoverySteps(); err == nil {
			t.Fatal("M: recovery steps succeeded without a partition in force")
		}
		if srv.executionRecovery.slotTargetsBound() {
			t.Fatal("M: recovery marked the slot's targets bound without a partition in force")
		}
	})
}

// TestR9L1AnyBindThatAppliesAPartitionMarksTheTermBound (round-9 L1): a bind
// outside recovery (fast-forward, drop-pool, metadata patch) that applies a
// partition marks the term's targets bound, so a recovery waiting for slot
// 0's names no longer ends runs on generators the term may have claimed. A
// recovery that begins later in the term keeps the mark; the term-loss clear
// drops it.
func TestR9L1AnyBindThatAppliesAPartitionMarksTheTermBound(t *testing.T) {
	srv, _, _ := newScaleOutBindServer(t)
	srv.rawGeneratorTargets = []string{"10.95.9.4:9090"}
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("fixture: bind: %v", err)
	}
	if !srv.executionRecovery.slotTargetsBound() {
		t.Fatal("L1: a bind outside recovery that applied a partition did not mark the term bound")
	}
	srv.executionRecovery.begin(time.Now())
	t.Cleanup(srv.executionRecovery.finish)
	if !srv.executionRecovery.slotTargetsBound() {
		t.Fatal("L1: a recovery beginning after a bind of the term dropped the mark")
	}
	srv.clearBoundSlotGeneratorTargets()
	if srv.executionRecovery.slotTargetsBound() {
		t.Fatal("L1: the term-loss clear kept the mark")
	}
}

// TestR10L1FailingBindNarrowsBehindALaterUncomputedBind (round-10 L1): a bind
// that could not compute a partition (a store error) records its outcome
// first, then an earlier computation finds a conflict. That failing
// partition still narrows the partition in force and counts as applied, so
// an older success applied after it neither widens the partition nor
// reports success.
func TestR10L1FailingBindNarrowsBehindALaterUncomputedBind(t *testing.T) {
	srv, _, backend := newScaleOutBindServer(t)
	srv.rawGeneratorTargets = []string{"10.95.10.1:9090"}
	if err := srv.bindAndValidateSlotGeneratorTargets(0); err != nil {
		t.Fatalf("fixture: first bind: %v", err)
	}
	if !remainderSlotTargets(backend)["10.95.10.1:9090"] {
		t.Fatal("fixture: the first bind binds the generator")
	}
	seq7, seq8, seq9 := srv.slotTargetBindSeq.Add(1), srv.slotTargetBindSeq.Add(1), srv.slotTargetBindSeq.Add(1)
	srv.recordSlotTargetBindFailure(0, seq9, 0, nil, errors.New("injected: store unavailable"))
	err8 := srv.applySlotTargetPartition(0, seq8, &slotTargetPartition{conflicts: []string{"injected: 10.95.10.1:9090 is configured for slots 0 and 1"}})
	if err8 == nil {
		t.Fatal("fixture: the conflicting bind must fail")
	}
	if remainderSlotTargets(backend)["10.95.10.1:9090"] {
		t.Fatal("L1: a failing bind behind a later bind that computed nothing did not narrow the partition in force")
	}
	err := srv.applySlotTargetPartition(0, seq7, &slotTargetPartition{staticTargets: []string{"10.95.10.1:9090", "10.95.10.2:9090"}})
	if !errors.Is(err, err8) {
		t.Fatalf("L1: the older success after the failing bind = %v; want its failure %v", err, err8)
	}
	if targets := remainderSlotTargets(backend); targets["10.95.10.1:9090"] || targets["10.95.10.2:9090"] {
		t.Fatalf("L1: the older success widened the partition in force: %v", targets)
	}
	if ready := remainderReadiness(t, srv, ""); !ready.GeneratorTargetBindFailing {
		t.Fatal("readiness must report the latest bind failing")
	}
}

// TestR10L2PlacementSweepRateLimitsItsBindFailureLog (round-10 L2): the
// placement sweep binds every second; a bind failure is logged at once,
// not again while the same error lasts, at once when the error changes, and
// its recovery once.
func TestR10L2PlacementSweepRateLimitsItsBindFailureLog(t *testing.T) {
	logs := captureDefaultLogs(t)
	srv, _, _ := newScaleOutBindServer(t)
	srv.rawGeneratorTargets = []string{"10.95.10.3:9090"}
	store := &partitionReadStore{Store: srv.store}
	srv.store = store
	if !srv.runner.isExecutionLeader() {
		t.Fatal("fixture: an admitted slot 0 holder")
	}
	fail := func(err error) {
		store.mu.Lock()
		store.metadataErr = err
		store.mu.Unlock()
	}
	sweep := func(n int) {
		for range n {
			srv.sweepGrantPlacementCycle(context.Background(), false)
		}
	}
	count := func(msg string) int { return strings.Count(logs.String(), `"msg":"`+msg+`"`) }
	const failed, recovered = "failed to refresh slot 0 generator targets during placement sweep", "placement sweep generator target refresh succeeded again"
	fail(errors.New("injected: store unavailable"))
	sweep(3)
	if got := count(failed); got != 1 {
		t.Fatalf("L2: %d warnings for one failure over 3 sweeps; want 1", got)
	}
	fail(errors.New("injected: another store error"))
	sweep(2)
	if got := count(failed); got != 2 {
		t.Fatalf("L2: %d warnings after the error changed; want it logged at once (2)", got)
	}
	fail(nil)
	sweep(2)
	if got := count(recovered); got != 1 {
		t.Fatalf("L2: %d recovery lines over 2 good sweeps; want 1", got)
	}
	fail(errors.New("injected: store unavailable"))
	sweep(1)
	if got := count(failed); got != 3 {
		t.Fatalf("L2: %d warnings after a new failure; want it logged at once (3)", got)
	}
}
