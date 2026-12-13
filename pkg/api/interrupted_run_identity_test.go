package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/kubeops"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Regression tests for LC-15 (a held run resolves when its generator answers,
// as the same pod's process lineage, at a new address) and LC-16 (held and
// final reasons name the unconfirmed generators and their zones); local
// certification test T38.

// identityFakeClient answers epoch claims as one generator process.
type identityFakeClient struct {
	adoptionFakeClient
	identity generatorrpc.ExecutionIdentity
}

func (c *identityFakeClient) ClaimExecutionEpoch(ctx context.Context, generation uint64, owner string, ttl time.Duration) (generatorrpc.ExecutionEpochResult, error) {
	result, err := c.adoptionFakeClient.ClaimExecutionEpoch(ctx, generation, owner, ttl)
	result.Identity = c.identity
	return result, err
}

func (c *identityFakeClient) ClaimExecutionEpochWithAdoptions(ctx context.Context, generation uint64, owner string, ttl time.Duration, adoptions []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	result, err := c.adoptionFakeClient.ClaimExecutionEpochWithAdoptions(ctx, generation, owner, ttl, adoptions)
	result.Identity = c.identity
	return result, err
}

const (
	lc15Old = "10.0.0.1:9091"
	lc15New = "10.0.0.9:9091"
)

type lc15Lab struct {
	runner     *TestRunner
	store      *storage.SQLiteStore
	generation uint64
	owner      string
	answering  map[string]generatorrpc.ExecutionIdentity
}

// newLC15Lab holds a fail-policy run whose only source, lc15Old, no longer
// answers; answering lists the processes that do, by address.
func newLC15Lab(t *testing.T, id string, record *storage.RunArchiveSourceProcess, placement *GeneratorPodPlacement) *lc15Lab {
	t.Helper()
	runner, store, leadership := newAdoptionTestRunner(t)
	owner, generation := leadership.executionLeaseTerm()
	lab := &lc15Lab{runner: runner, store: store, generation: generation, owner: owner, answering: map[string]generatorrpc.ExecutionIdentity{}}
	runner.execution = newDistributedExecutionBackend([]string{lc15Old}, 200*time.Millisecond, func(_ context.Context, target string) (generatorClient, error) {
		if identity, ok := lab.answering[target]; ok {
			return &identityFakeClient{identity: identity}, nil
		}
		return nil, errors.New("generator unreachable")
	})
	interruptedRunFixture(t, runner, store, id, lc15Old)
	if record != nil {
		if record.Generation == 0 {
			// Dispatched under the fixture's term.
			record.Generation = generation
		}
		intent, err := store.GetRunArchiveCollection(id)
		if err != nil {
			t.Fatal(err)
		}
		if saved, err := store.RecordRunArchiveSourceProcesses(id, intent.IntentToken, map[string]storage.RunArchiveSourceProcess{lc15Old: *record}, executionLeaseName, owner); err != nil || !saved {
			t.Fatalf("record source process = %v, %v", saved, err)
		}
	}
	if placement != nil {
		runner.setCachedGeneratorInventory([]GeneratorInventoryEntry{{Target: lc15New, PodPlacement: placement}}, time.Now())
	}
	return lab
}

func lc15Record(generation uint64) *storage.RunArchiveSourceProcess {
	return &storage.RunArchiveSourceProcess{GeneratorID: "apexload-generator-1", ProcessIncarnation: "inc-before", PodUID: "pod-uid-1", PodName: "apexload-generator-1", Namespace: "apexload", NodeName: "worker", Zone: "zone-a", Generation: generation}
}

func lc15Placement(uid string) *GeneratorPodPlacement {
	return &GeneratorPodPlacement{UID: uid, Name: "apexload-generator-1", Namespace: "apexload", NodeName: "worker", Ready: true}
}

func TestReaddressedGeneratorInTheSamePodProvesTheRunStopped(t *testing.T) {
	lab := newLC15Lab(t, "lc15-readdressed", lc15Record(0), lc15Placement("pod-uid-1"))
	lab.answering[lc15New] = generatorrpc.ExecutionIdentity{GeneratorID: "apexload-generator-1", ProcessIncarnation: "inc-after", PodUID: "pod-uid-1", RestoredGeneration: lab.generation}
	if pending := lab.runner.resolveInterruptedDistributedRuns(context.Background(), lab.generation, nil); pending != 0 {
		t.Fatalf("pending = %d, want the re-addressed generator to prove the stop", pending)
	}
	record := storedStatus(t, lab.store, "lc15-readdressed")
	if record.Status != "FAILED" || !strings.Contains(record.Error, "confirmed at a new address: apexload-generator-1 (zone zone-a, "+lc15Old+" -> "+lc15New+")") {
		t.Fatalf("resolved run = %s %q", record.Status, record.Error)
	}
	if strings.Contains(record.Error, unconfirmedGeneratorsClause) || strings.Contains(record.Error, ":;") {
		t.Fatalf("resolved reason keeps hold progress: %q", record.Error)
	}
}

// The same process (same incarnation) at a new address needs no restored
// state: this term's accepted claim fences it.
func TestReaddressedSameProcessProvesTheRunStopped(t *testing.T) {
	lab := newLC15Lab(t, "lc15-same-process", lc15Record(0), lc15Placement("pod-uid-1"))
	lab.answering[lc15New] = generatorrpc.ExecutionIdentity{GeneratorID: "apexload-generator-1", ProcessIncarnation: "inc-before", PodUID: "pod-uid-1"}
	if pending := lab.runner.resolveInterruptedDistributedRuns(context.Background(), lab.generation, nil); pending != 0 {
		t.Fatalf("pending = %d, want the same process to prove the stop", pending)
	}
	record := storedStatus(t, lab.store, "lc15-same-process")
	if record.Status != "FAILED" || !strings.Contains(record.Error, lc15Old+" -> "+lc15New) {
		t.Fatalf("resolved run = %s %q, want the new address named", record.Status, record.Error)
	}
}

func TestUnconfirmedGeneratorsClauseSurvivesALongReason(t *testing.T) {
	long := "controller failover: pending FAILED cleanup proof: " + strings.Repeat("x", 2000)
	labels := strings.Repeat("apexload-generator-1 (zone zone-a, 10.0.0.1:9091), ", 20)
	message := interruptedDistributedHoldMessage(withUnconfirmedGenerators(long, labels))
	if !hasInterruptedDistributedStopReason(message) || !strings.Contains(message, unconfirmedGeneratorsClause+"apexload-generator-1") {
		t.Fatalf("long reason lost the clause or the marker: %q", message[len(message)-400:])
	}
	if status, _ := interruptedRunOutcome(withoutInterruptedDistributedStopReason(message)); status != "FAILED" {
		t.Fatalf("outcome = %s", status)
	}
}

func TestNodeZoneComesFromOneSharedNodeList(t *testing.T) {
	lister := &countingNodeLister{nodes: []kubeops.NodeRef{{Name: "worker", Labels: map[string]string{"topology.kubernetes.io/zone": "zone-a"}}, {Name: "worker2", Labels: map[string]string{"failure-domain.beta.kubernetes.io/zone": "zone-b"}}}}
	server := &Server{kubeRestarter: lister}
	for node, want := range map[string]string{"worker": "zone-a", "worker2": "zone-b", "absent": "", "worker ": "zone-a"} {
		if got := server.generatorNodeZone(context.Background(), node); got != want {
			t.Fatalf("zone of %q = %q, want %q", node, got, want)
		}
	}
	if lister.calls != 1 {
		t.Fatalf("node lists = %d, want one list to answer every node, misses included", lister.calls)
	}
	refused := &countingNodeLister{err: errors.New("nodes is forbidden")}
	server = &Server{kubeRestarter: refused}
	server.generatorNodeZone(context.Background(), "worker")
	server.generatorNodeZone(context.Background(), "worker2")
	if refused.calls != 1 {
		t.Fatalf("refused node lists = %d, want the refusal cached", refused.calls)
	}
}

type countingNodeLister struct {
	KubeRestarter
	nodes []kubeops.NodeRef
	err   error
	calls int
}

func (l *countingNodeLister) ListNodes(context.Context, string) ([]kubeops.NodeRef, error) {
	l.calls++
	return l.nodes, l.err
}

func TestReaddressedGeneratorThatIsNotProvablyTheSameProcessStillNeedsProof(t *testing.T) {
	cases := []struct {
		name     string
		record   bool
		uid      string
		identity func(generation uint64) generatorrpc.ExecutionIdentity
	}{
		{"new pod UID", true, "pod-uid-2", func(g uint64) generatorrpc.ExecutionIdentity {
			return generatorrpc.ExecutionIdentity{GeneratorID: "apexload-generator-1", ProcessIncarnation: "inc-after", PodUID: "pod-uid-2", RestoredGeneration: g}
		}},
		// The inventory still shows the recorded pod, but another pod answers
		// at that address: only the generator's own report can tell.
		{"stale inventory, another pod answers", true, "pod-uid-1", func(g uint64) generatorrpc.ExecutionIdentity {
			return generatorrpc.ExecutionIdentity{GeneratorID: "apexload-generator-1", ProcessIncarnation: "inc-after", PodUID: "pod-uid-2", RestoredGeneration: g}
		}},
		{"other generator in the pod", true, "pod-uid-1", func(g uint64) generatorrpc.ExecutionIdentity {
			return generatorrpc.ExecutionIdentity{GeneratorID: "apexload-generator-7", ProcessIncarnation: "inc-after", PodUID: "pod-uid-1", RestoredGeneration: g}
		}},
		{"restart without the run's state", true, "pod-uid-1", func(uint64) generatorrpc.ExecutionIdentity {
			return generatorrpc.ExecutionIdentity{GeneratorID: "apexload-generator-1", ProcessIncarnation: "inc-after", PodUID: "pod-uid-1", RestoredGeneration: 0}
		}},
		{"older generator without identity", true, "pod-uid-1", func(uint64) generatorrpc.ExecutionIdentity { return generatorrpc.ExecutionIdentity{} }},
		{"run recorded before identities", false, "pod-uid-1", func(g uint64) generatorrpc.ExecutionIdentity {
			return generatorrpc.ExecutionIdentity{GeneratorID: "apexload-generator-1", ProcessIncarnation: "inc-after", PodUID: "pod-uid-1", RestoredGeneration: g}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var record *storage.RunArchiveSourceProcess
			if tc.record {
				record = lc15Record(0)
			}
			lab := newLC15Lab(t, "lc15-refused", record, lc15Placement(tc.uid))
			lab.answering[lc15New] = tc.identity(lab.generation)
			if pending := lab.runner.resolveInterruptedDistributedRuns(context.Background(), lab.generation, nil); pending != 1 {
				t.Fatalf("pending = %d, want the run still held", pending)
			}
			held := storedStatus(t, lab.store, "lc15-refused")
			want := unconfirmedGeneratorsClause + "apexload-generator-1 (zone zone-a, " + lc15Old + ")"
			if !tc.record {
				want = unconfirmedGeneratorsClause + "generator (zone unknown, " + lc15Old + ")"
			}
			if held.Status != "STOPPING" || !strings.Contains(held.Error, want) || !hasInterruptedDistributedStopReason(held.Error) || strings.Contains(held.Error, ":;") {
				t.Fatalf("held run = %s %q, want it to name %q", held.Status, held.Error, want)
			}
		})
	}
}

func TestAttestedRunNamesItsUnconfirmedGenerators(t *testing.T) {
	lab := newLC15Lab(t, "lc16-attested", lc15Record(0), nil)
	if pending := lab.runner.resolveInterruptedDistributedRuns(context.Background(), lab.generation, nil); pending != 1 {
		t.Fatalf("pending = %d", pending)
	}
	// A second pass rewrites nothing: the clause is replaced, not repeated.
	lab.runner.resolveInterruptedDistributedRuns(context.Background(), lab.generation, nil)
	held := storedStatus(t, lab.store, "lc16-attested")
	if strings.Count(held.Error, unconfirmedGeneratorsClause) != 1 {
		t.Fatalf("held reason = %q, want the clause once", held.Error)
	}
	server := &Server{runner: lab.runner, store: lab.store}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tests/lc16-attested/interrupted-stop/resolve", strings.NewReader(`{"attestation":"all-generator-processes-stopped"}`))
	req.SetPathValue("id", "lc16-attested")
	server.handleResolveInterruptedRun(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("attest = %d %s", rec.Code, rec.Body.String())
	}
	final := storedStatus(t, lab.store, "lc16-attested")
	if final.Status != "FAILED" || !strings.Contains(final.Error, unconfirmedGeneratorsFinal+"apexload-generator-1 (zone zone-a, "+lc15Old+")") || strings.Contains(final.Error, unconfirmedGeneratorsClause) {
		t.Fatalf("attested run = %s %q", final.Status, final.Error)
	}
}

func TestUnconfirmedGeneratorsClauseIsReplacedAndLeavesTheOutcomeAlone(t *testing.T) {
	held := withUnconfirmedGenerators(strings.TrimSpace(adoptedRunPendingAbortedProofPrefix), "g-1 (zone a, x:1)")
	if held != "controller failover: pending ABORTED cleanup proof: awaiting stop proof from generators: g-1 (zone a, x:1)" {
		t.Fatalf("bare-marker detail = %q", held)
	}
	again := withUnconfirmedGenerators(held, "g-2 (zone b, y:1)")
	if strings.Count(again, unconfirmedGeneratorsClause) != 1 || !strings.HasSuffix(again, "g-2 (zone b, y:1)") {
		t.Fatalf("replaced clause = %q", again)
	}
	if cleared := withUnconfirmedGenerators(again, ""); cleared != strings.TrimSpace(adoptedRunPendingAbortedProofPrefix) {
		t.Fatalf("cleared clause = %q", cleared)
	}
	message := interruptedDistributedHoldMessage(again)
	if status, _ := interruptedRunOutcome(withoutInterruptedDistributedStopReason(message)); status != "ABORTED" {
		t.Fatalf("outcome = %s, want the marker to still decide", status)
	}
	if got := unconfirmedGeneratorsIn(message); got != "g-2 (zone b, y:1)" {
		t.Fatalf("clause list = %q", got)
	}
}

func TestReaddressedSourceTargetNeedsOneReadyPodWithTheRecordedIdentity(t *testing.T) {
	runner, _, _ := newAdoptionTestRunner(t)
	record := *lc15Record(3)
	set := func(entries ...GeneratorInventoryEntry) { runner.setCachedGeneratorInventory(entries, time.Now()) }
	set(GeneratorInventoryEntry{Target: lc15New, PodPlacement: lc15Placement("pod-uid-1")})
	if target, ok := runner.readdressedSourceTarget(lc15Old, record); !ok || target != lc15New {
		t.Fatalf("match = %q %v", target, ok)
	}
	notReady := lc15Placement("pod-uid-1")
	notReady.Ready = false
	renamed := lc15Placement("pod-uid-1")
	renamed.Name = "apexload-generator-2"
	for name, entries := range map[string][]GeneratorInventoryEntry{
		"not ready":           {{Target: lc15New, PodPlacement: notReady}},
		"other pod name":      {{Target: lc15New, PodPlacement: renamed}},
		"still at the old":    {{Target: lc15Old, PodPlacement: lc15Placement("pod-uid-1")}},
		"two addresses":       {{Target: lc15New, PodPlacement: lc15Placement("pod-uid-1")}, {Target: "10.0.0.10:9091", PodPlacement: lc15Placement("pod-uid-1")}},
		"no pod with the UID": {{Target: lc15New, PodPlacement: lc15Placement("pod-uid-2")}},
	} {
		set(entries...)
		if target, ok := runner.readdressedSourceTarget(lc15Old, record); ok {
			t.Fatalf("%s: matched %q", name, target)
		}
	}
	record.PodUID = ""
	set(GeneratorInventoryEntry{Target: lc15New, PodPlacement: lc15Placement("")})
	if _, ok := runner.readdressedSourceTarget(lc15Old, record); ok {
		t.Fatal("a record without a pod UID matched")
	}
}

func TestReconcileHoldJoinsABareMarkerWithoutASemicolon(t *testing.T) {
	lab := newLC15Lab(t, "lc13-reconcile", nil, nil)
	held := storedStatus(t, lab.store, "lc13-reconcile")
	if strings.Contains(held.Error, ":;") || !hasInterruptedDistributedStopReason(held.Error) {
		t.Fatalf("reconcile hold reason = %q", held.Error)
	}
}

// An evacuation records only identities its own claim of this term noted
// moments ago, and never replaces a record (LC-15 review round 2).
func TestNotedExecutionIdentityIsReadOnlyForItsTermAndWhileFresh(t *testing.T) {
	b := newDistributedExecutionBackend([]string{lc15Old}, time.Second, nil)
	identity := generatorrpc.ExecutionIdentity{GeneratorID: "apexload-generator-1", ProcessIncarnation: "inc", PodUID: "pod-uid-1"}
	b.noteExecutionIdentity(lc15Old, identity, 7)
	if got := b.executionIdentitiesFor([]string{lc15Old}, 7); got[lc15Old] != identity {
		t.Fatalf("same term = %+v, want the noted identity", got)
	}
	if got := b.executionIdentitiesFor([]string{lc15Old}, 8); len(got) != 0 {
		t.Fatalf("later term = %+v, want none", got)
	}
	b.identityMu.Lock()
	noted := b.executionIdentities[lc15Old]
	noted.at = time.Now().Add(-notedExecutionIdentityMaxAge - time.Second)
	b.executionIdentities[lc15Old] = noted
	b.identityMu.Unlock()
	if got := b.executionIdentitiesFor([]string{lc15Old}, 7); len(got) != 0 {
		t.Fatalf("stale note = %+v, want none", got)
	}

	lab := newLC15Lab(t, "lc15-keep-recorded", lc15Record(0), lc15Placement("pod-uid-1"))
	test := lab.runner.tests["lc15-keep-recorded"]
	other := map[string]generatorrpc.ExecutionIdentity{lc15Old: {GeneratorID: "apexload-generator-1", ProcessIncarnation: "inc-other", PodUID: "pod-uid-2"}}
	if err := lab.runner.recordRunArchiveSourceProcesses(context.Background(), test, []string{lc15Old}, other, lab.generation, true); err != nil {
		t.Fatal(err)
	}
	intent, err := lab.store.GetRunArchiveCollection("lc15-keep-recorded")
	if err != nil || intent.SourceProcesses[lc15Old].ProcessIncarnation != "inc-before" {
		t.Fatalf("evacuation replaced the dispatch record: %+v, %v", intent, err)
	}
}

// A later term that adopts a held run again does not keep the earlier term's
// list of generators it was waiting on.
func TestDecidedOutcomeDropsTheUnconfirmedGeneratorsClause(t *testing.T) {
	held := interruptedDistributedHoldMessage(withUnconfirmedGenerators(adoptedRunPendingFailedProofPrefix+"generator lost", "apexload-generator-1 (zone zone-a, "+lc15Old+")"))
	status, message := interruptedRunDecidedOutcome("STOPPING", held)
	if status != "FAILED" || strings.Contains(message, unconfirmedGeneratorsClause) || !strings.Contains(message, "generator lost") {
		t.Fatalf("decided outcome = %s %q", status, message)
	}
}
