package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

// recordRunArchiveSourceProcesses records, on the run's archive collection
// intent, the generator process each target reported on this term's epoch
// claim (LC-15), with the pod and zone the inventory places it in. A target
// whose generator reported no identity is left out: it can only be proven at
// its recorded address, or attested. The record is written before work is
// committed, so an interrupted run's successor finds it. Pod fields are kept
// only when the generator's own pod UID matches the inventory's placement (or
// the inventory has none), so a stale placement never names a different pod.
func (tr *TestRunner) recordRunArchiveSourceProcesses(ctx context.Context, test *ManagedTest, targets []string, identities map[string]generatorrpc.ExecutionIdentity, generation uint64, keepRecorded bool) error {
	store, ok := tr.archiveCollectionStore().(runArchiveSourceProcessStore)
	if !ok || test == nil || len(identities) == 0 || generation == 0 {
		return nil
	}
	intent, err := tr.runArchiveCollectionIntent(test)
	if err != nil || intent == nil {
		return err
	}
	entries, _ := tr.cachedGeneratorInventorySnapshot()
	placements := make(map[string]*GeneratorPodPlacement, len(entries))
	for i := range entries {
		placements[entries[i].Target] = entries[i].PodPlacement
	}
	processes := make(map[string]storage.RunArchiveSourceProcess, len(targets))
	for _, target := range targets {
		identity, ok := identities[target]
		if _, expected := intent.Sources[target]; !ok || !expected {
			continue
		}
		process := storage.RunArchiveSourceProcess{
			GeneratorID:        boundedSourceProcessField(identity.GeneratorID),
			ProcessIncarnation: boundedSourceProcessField(identity.ProcessIncarnation),
			PodUID:             boundedSourceProcessField(identity.PodUID),
			Generation:         generation,
		}
		// A field the store cannot keep leaves this target out (it then needs
		// proof at its address or an attestation), never the whole batch.
		if process.GeneratorID == "" || process.ProcessIncarnation == "" || (identity.PodUID != "" && process.PodUID == "") {
			continue
		}
		if p := placements[target]; p != nil && (process.PodUID == "" || p.UID == process.PodUID) {
			process.PodName, process.Namespace, process.NodeName = boundedSourceProcessField(p.Name), boundedSourceProcessField(p.Namespace), boundedSourceProcessField(p.NodeName)
			if tr.nodeZoneFn != nil && process.NodeName != "" {
				process.Zone = boundedSourceProcessField(tr.nodeZoneFn(ctx, process.NodeName))
			}
		}
		if existing, recorded := intent.SourceProcesses[target]; recorded && (keepRecorded || existing == process) {
			// An evacuation never replaces a record: its identity may come
			// from a claim other than the one this run's work was sent under.
			continue
		}
		processes[target] = process
	}
	if len(processes) == 0 {
		return nil
	}
	lease, owner := "", ""
	if tr.durableExecutionFence {
		_, holder, _, err := tr.generatorExecutionClaim()
		if err != nil {
			return err
		}
		lease, owner = tr.executionLeaseName(), holder
	}
	var saved bool
	err = tr.trackDurableWrite(func() error {
		var err error
		saved, err = store.RecordRunArchiveSourceProcesses(intent.TestID, intent.IntentToken, processes, lease, owner)
		return err
	})
	if err != nil {
		return fmt.Errorf("persist archive source processes: %w", err)
	}
	if !saved {
		return errors.New("archive source processes were fenced or the collection closed")
	}
	return nil
}

// boundedSourceProcessField keeps a reported identity field within the
// storage bounds: trimmed, without control characters, at most 256 bytes.
func boundedSourceProcessField(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 256 || strings.ContainsAny(value, "\x00\r\n") {
		return ""
	}
	return value
}

// logRunArchiveSourceProcessRecordFailure keeps a failed identity record from
// failing the run: the record only enables an automatic proof later, and a
// run without it falls back to its recorded addresses and attestation.
func logRunArchiveSourceProcessRecordFailure(testID string, err error) {
	if err != nil {
		slog.Warn("archive source processes not recorded; an interrupted run will need proof at the recorded addresses or an attestation", "test_id", testID, "error", err)
	}
}

// noteExecutionIdentity keeps target's process identity from an epoch claim on
// a dispatch path, for the archive source record (LC-15).
func (b *distributedExecutionBackend) noteExecutionIdentity(target string, identity generatorrpc.ExecutionIdentity, generation uint64) {
	if b == nil || target == "" || identity.GeneratorID == "" || generation == 0 {
		return
	}
	b.identityMu.Lock()
	defer b.identityMu.Unlock()
	if b.executionIdentities == nil || len(b.executionIdentities) >= maxNotedExecutionIdentities {
		// Only the evacuation candidates dialled moments ago are read back;
		// starting over bounds a long-lived controller's map.
		b.executionIdentities = make(map[string]notedExecutionIdentity)
	}
	b.executionIdentities[target] = notedExecutionIdentity{identity: identity, generation: generation, at: time.Now()}
}

const (
	maxNotedExecutionIdentities = 1024
	// notedExecutionIdentityMaxAge bounds how old a noted identity may be when
	// it is recorded: an evacuation reads back candidates it claimed moments
	// ago, never a note an earlier evacuation left.
	notedExecutionIdentityMaxAge = 2 * time.Minute
)

// notedExecutionIdentity is a target's identity from an epoch claim of
// generation, at a time.
type notedExecutionIdentity struct {
	identity   generatorrpc.ExecutionIdentity
	generation uint64
	at         time.Time
}

// executionIdentitiesFor returns the identities noted for targets under
// generation in the last notedExecutionIdentityMaxAge.
func (b *distributedExecutionBackend) executionIdentitiesFor(targets []string, generation uint64) map[string]generatorrpc.ExecutionIdentity {
	out := make(map[string]generatorrpc.ExecutionIdentity, len(targets))
	if b == nil {
		return out
	}
	b.identityMu.RLock()
	defer b.identityMu.RUnlock()
	for _, target := range targets {
		if noted, ok := b.executionIdentities[target]; ok && noted.generation == generation && time.Since(noted.at) <= notedExecutionIdentityMaxAge {
			out[target] = noted.identity
		}
	}
	return out
}

var errNoReaddressedSource = errors.New("no current address for the recorded generator process")

// readdressedSourceTarget is the single current inventory address of the pod
// a recorded source ran in, when that pod now answers elsewhere: the same pod
// UID (and, when recorded, name and namespace), Ready and not terminating, at
// a target other than the recorded one. A pod UID belongs to one pod object
// on one node; a forced deletion or recreation gives a new UID, so a match
// never names a second copy of the pod. Ambiguity or an absent pod finds
// nothing.
func (tr *TestRunner) readdressedSourceTarget(recorded string, process storage.RunArchiveSourceProcess) (string, bool) {
	if process.PodUID == "" || process.GeneratorID == "" {
		return "", false
	}
	entries, _ := tr.cachedGeneratorInventorySnapshot()
	found := ""
	for i := range entries {
		p := entries[i].PodPlacement
		if p == nil || p.UID != process.PodUID {
			continue
		}
		if entries[i].Target == recorded || !p.Ready || p.Terminating ||
			(process.PodName != "" && p.Name != process.PodName) || (process.Namespace != "" && p.Namespace != process.Namespace) || found != "" {
			return "", false
		}
		found = entries[i].Target
	}
	return found, found != ""
}

// readdressedIdentityProves checks that the process answering at a new
// address is the recorded generator: the same generator ID and pod UID, and
// either the same process or a restart of it in that pod that restored the
// durable execution state the run was dispatched under. Kubernetes runs one
// container per pod at a time and a new pod sandbox replaces the old one, so a
// restart in the same pod means the process that ran the work has exited;
// this term's accepted epoch claim then fences anything older on the new one.
func readdressedIdentityProves(process storage.RunArchiveSourceProcess, identity generatorrpc.ExecutionIdentity) error {
	switch {
	case !identity.Complete():
		return errors.New("the generator at the new address reports no process identity")
	case identity.GeneratorID != process.GeneratorID:
		return fmt.Errorf("the generator at the new address is %q, not %q", identity.GeneratorID, process.GeneratorID)
	case identity.PodUID != process.PodUID:
		return errors.New("the generator at the new address runs in a different pod")
	case identity.ProcessIncarnation != process.ProcessIncarnation && identity.RestoredGeneration < process.Generation:
		return fmt.Errorf("the restarted generator restored execution generation %d, older than the run's %d", identity.RestoredGeneration, process.Generation)
	}
	return nil
}

// proveReaddressedSource proves a recorded source whose address no longer
// answers, through the same generator process lineage at its new address (see
// readdressedSourceTarget and readdressedIdentityProves), by an accepted
// epoch claim of this term there. It returns the new address.
func (tr *TestRunner) proveReaddressedSource(ctx context.Context, backend *distributedExecutionBackend, recorded string, process storage.RunArchiveSourceProcess, generation uint64, owner string, deadline time.Time) (string, error) {
	target, ok := tr.readdressedSourceTarget(recorded, process)
	if !ok {
		return "", errNoReaddressedSource
	}
	dialCtx, cancel := context.WithTimeout(ctx, backend.timeout)
	client, err := backend.dial(dialCtx, target)
	cancel()
	if err != nil {
		return "", err
	}
	defer func() { _ = client.Close() }()
	claimed, err := claimGeneratorExecutionEpochWithAdoptions(ctx, client, generation, owner, deadline, backend.generatorEpochKeeperTransit(), nil)
	if err != nil {
		return "", err
	}
	if err := readdressedIdentityProves(process, claimed.Identity); err != nil {
		return "", err
	}
	return target, nil
}

// recordedSourceProcess is the generator process the run recorded for target.
func (tr *TestRunner) recordedSourceProcess(test *ManagedTest, target string) (storage.RunArchiveSourceProcess, bool) {
	intent, err := tr.runArchiveCollectionIntent(test)
	if err != nil || intent == nil {
		return storage.RunArchiveSourceProcess{}, false
	}
	process, ok := intent.SourceProcesses[target]
	return process, ok
}

// proveReaddressedAdoptedTarget is proveReaddressedSource for a run held by a
// failed adoption. The process at the new address must first prove, on a
// plain epoch claim of this term, that it is the recorded generator's lineage
// (readdressedIdentityProves); only then is the adoption replayed there. No
// unfinished trace of the run (an unknown test, or a retained terminal
// outcome) is proof. A process that still holds the run (adopted, or stopped
// without a terminal state) gets the same exact-generation stop the recorded
// address would, and is proof only once it acknowledges it.
func (tr *TestRunner) proveReaddressedAdoptedTarget(ctx context.Context, b *distributedExecutionBackend, test *ManagedTest, recorded string, adoption generatorrpc.RunAdoption, generation uint64, owner string, deadline time.Time, token []byte) (string, bool) {
	process, ok := tr.recordedSourceProcess(test, recorded)
	if !ok {
		return "", false
	}
	target, ok := tr.readdressedSourceTarget(recorded, process)
	if !ok {
		return "", false
	}
	dialCtx, cancel := context.WithTimeout(ctx, b.timeout)
	client, err := b.dial(dialCtx, target)
	cancel()
	if err != nil {
		return "", false
	}
	claimed, err := claimGeneratorExecutionEpochWithAdoptions(ctx, client, generation, owner, deadline, b.generatorEpochKeeperTransit(), nil)
	_ = client.Close()
	if err != nil || readdressedIdentityProves(process, claimed.Identity) != nil {
		return "", false
	}
	results := b.claimRunAdoptions(ctx, map[string][]generatorrpc.RunAdoption{target: {adoption}}, generation, owner, deadline)
	result, present := results[target]
	if present && result.client != nil {
		defer func() { _ = result.client.Close() }()
	}
	if !present || result.err != nil || result.client == nil || readdressedIdentityProves(process, result.identity) != nil {
		return "", false
	}
	outcome, reported := result.outcomes[test.ID]
	if !reported {
		return "", false
	}
	switch {
	case outcome.Outcome == pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_UNKNOWN_TEST && !outcome.Finalizing:
		return target, true
	case (outcome.Outcome == pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ALREADY_COMPLETED || outcome.Outcome == pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ALREADY_STOPPED) && isTerminalRemoteLifecycle(outcome.TerminalState):
		return target, true
	case outcome.Outcome == pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED || outcome.Outcome == pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ALREADY_STOPPED:
		stopCtx, stopCancel := tr.runAdoptionStepContext(ctx, generation, owner)
		defer stopCancel()
		stepCtx, stepCancel := context.WithTimeout(stopCtx, b.timeout)
		defer stepCancel()
		stopped, stopErr := stopGeneratorTestWithToken(stepCtx, result.client, test.ID, false, generation, token)
		return target, stopErr == nil && stopped.Acknowledged
	}
	return "", false
}

// adoptedStopUnconfirmed is confirmAdoptedRunStopped's failure, naming the
// targets whose stop it could not prove (LC-16).
type adoptedStopUnconfirmed struct {
	targets []string
	err     error
}

func (e *adoptedStopUnconfirmed) Error() string { return e.err.Error() }
func (e *adoptedStopUnconfirmed) Unwrap() error { return e.err }

// unconfirmedGeneratorsClause introduces, in a held run's reason, the
// generators whose stop proof is still missing (LC-16). It always ends the
// detail before the interrupted-run marker, so it can be replaced.
const unconfirmedGeneratorsClause = "awaiting stop proof from generators: "

// unconfirmedGeneratorsFinal names them in an attested run's final reason.
const unconfirmedGeneratorsFinal = "unconfirmed generators: "

const maxUnconfirmedGeneratorLabels = 8

// maxUnconfirmedGeneratorsBytes bounds the clause's list of generators.
const maxUnconfirmedGeneratorsBytes = 600

// generatorLabel names a source for a reason: its generator, zone and address.
func (tr *TestRunner) generatorLabel(test *ManagedTest, backend *distributedExecutionBackend, target string, processes map[string]storage.RunArchiveSourceProcess) string {
	name, zone := "", ""
	if process, ok := processes[target]; ok {
		name, zone = process.GeneratorID, process.Zone
	}
	if name == "" && backend != nil {
		name = backend.GeneratorIDForTarget(target)
	}
	if name == "" || name == target {
		name = "generator"
	}
	if zone == "" {
		zone = "unknown"
	}
	label := fmt.Sprintf("%s (zone %s, %s)", boundedtext.TruncateUTF8(name, 64), boundedtext.TruncateUTF8(zone, 32), boundedtext.TruncateUTF8(target, 64))
	return scrub.Value(label, scrub.Policy{})
}

// generatorLabels lists targets for a reason, at most
// maxUnconfirmedGeneratorLabels of them.
func (tr *TestRunner) generatorLabels(test *ManagedTest, backend *distributedExecutionBackend, targets []string) string {
	return tr.generatorLabelsMoved(test, backend, targets, nil)
}

// generatorLabelsMoved is generatorLabels, with " -> <new>" added to each
// target that moved names.
func (tr *TestRunner) generatorLabelsMoved(test *ManagedTest, backend *distributedExecutionBackend, targets []string, moved map[string]string) string {
	var processes map[string]storage.RunArchiveSourceProcess
	if intent, err := tr.runArchiveCollectionIntent(test); err == nil && intent != nil {
		processes = intent.SourceProcesses
	}
	sorted := slices.Clone(targets)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	labels := make([]string, 0, min(len(sorted), maxUnconfirmedGeneratorLabels)+1)
	for i, target := range sorted {
		if i == maxUnconfirmedGeneratorLabels {
			labels = append(labels, fmt.Sprintf("and %d more", len(sorted)-i))
			break
		}
		label := tr.generatorLabel(test, backend, target, processes)
		if to := moved[target]; to != "" {
			label = strings.TrimSuffix(label, ")") + " -> " + scrub.Value(boundedtext.TruncateUTF8(to, 64), scrub.Policy{}) + ")"
		}
		labels = append(labels, label)
	}
	return strings.Join(labels, ", ")
}

// withUnconfirmedGenerators replaces any unconfirmed-generators clause at the
// end of detail with one naming labels (none when labels is empty).
func withUnconfirmedGenerators(detail, labels string) string {
	detail = withoutUnconfirmedGenerators(detail)
	if labels == "" {
		return detail
	}
	// interruptedDistributedHoldMessage keeps 1024 bytes of detail: bound the
	// earlier detail so the clause always survives whole.
	labels = boundedtext.TruncateUTF8(labels, maxUnconfirmedGeneratorsBytes)
	// Scrubbed first, as interruptedDistributedHoldMessage scrubs it (scrubbing
	// may lengthen it): the size below is then the size it keeps.
	detail = boundedtext.TruncateUTF8(scrub.Value(detail, scrub.Policy{}), 1024-len(unconfirmedGeneratorsClause)-len(labels)-2)
	switch {
	case detail == "":
		return unconfirmedGeneratorsClause + labels
	case strings.HasSuffix(detail, ":"):
		return detail + " " + unconfirmedGeneratorsClause + labels
	default:
		return detail + "; " + unconfirmedGeneratorsClause + labels
	}
}

// withoutUnconfirmedGenerators drops the clause and what follows it.
func withoutUnconfirmedGenerators(detail string) string {
	if i := strings.Index(detail, unconfirmedGeneratorsClause); i >= 0 {
		detail = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(detail[:i]), ";"))
	}
	return detail
}

// unconfirmedGeneratorsIn is the clause's list in detail, "" when absent.
func unconfirmedGeneratorsIn(detail string) string {
	if i := strings.Index(detail, unconfirmedGeneratorsClause); i >= 0 {
		rest := detail[i+len(unconfirmedGeneratorsClause):]
		if j := strings.Index(rest, "; "+interruptedDistributedStopReason); j >= 0 {
			rest = rest[:j]
		}
		return strings.TrimSpace(rest)
	}
	return ""
}

// recordUnconfirmedGenerators rewrites a held run's reason to name the
// generators whose stop proof is missing. It changes nothing else about the
// hold and does not wake the settle loop.
func (tr *TestRunner) recordUnconfirmedGenerators(test *ManagedTest, backend *distributedExecutionBackend, targets []string) error {
	labels := ""
	if len(targets) > 0 {
		labels = tr.generatorLabels(test, backend, targets)
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.tests[test.ID] != test || test.Status != "STOPPING" || !interruptedDistributedRunLocked(test) {
		return nil
	}
	message := interruptedDistributedHoldMessage(withUnconfirmedGenerators(withoutInterruptedDistributedStopReason(test.Error), labels))
	if message == test.Error {
		return nil
	}
	if err := tr.claimTestExecutionFence(test); err != nil {
		return err
	}
	if err := tr.persistStoredTestStatus(test.ID, test.executionFence, "STOPPING", nil, message); err != nil {
		return fmt.Errorf("persist unconfirmed generators: %w", err)
	}
	test.Error = message
	return nil
}

// readdressedLabels lists generators proven at a new address, as
// "<generator> (zone <zone>, <recorded> -> <new>)".
func (tr *TestRunner) readdressedLabels(test *ManagedTest, backend *distributedExecutionBackend, recorded []string, moved map[string]string) string {
	return tr.generatorLabelsMoved(test, backend, recorded, moved)
}
