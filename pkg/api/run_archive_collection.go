package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
)

type runArchiveCollectionStore interface {
	PrepareRunArchiveCollection(string, string, time.Time, map[string]string, string, string) (*storage.RunArchiveCollectionIntent, bool, error)
	GetRunArchiveCollection(string) (*storage.RunArchiveCollectionIntent, error)
	ListRunArchiveCollections(int, time.Time) ([]*storage.RunArchiveCollectionIntent, error)
	ClaimRunArchiveCollectionAttempt(string, string, int, string, string) (bool, error)
	ExhaustRunArchiveCollection(string, string, int, string, string) (bool, error)
}

type runArchiveReplacedSourceStore interface {
	RecordRunArchiveCollectionReplacedSources(string, string, []string, string, string) (bool, error)
}

// runArchiveSourceProcessStore records each source's generator process (LC-15).
type runArchiveSourceProcessStore interface {
	RecordRunArchiveSourceProcesses(string, string, map[string]storage.RunArchiveSourceProcess, string, string) (bool, error)
}

// recordReplacedArchiveSources stores, with the run's collection intent, the
// expected sources the run fenced and replaced (HA-17), so a collection retry
// by any controller does not require them either. The stored set grows with
// each call; a source that holds an assignment again leaves it. fenced names
// sources an evacuation has just durably fenced: they are added although the
// in-memory topology still lists them until the replacement commits, because
// a fenced source never runs the run again (the evacuation commits or fails
// closed). staged names replacements that evacuation has staged but not yet
// committed: they hold an assignment although the in-memory topology does not
// list them yet, so they are never recorded (a previously replaced generator
// reused as a replacement among them stays required). A run without a
// collection intent, or a store without the column, records nothing.
func (tr *TestRunner) recordReplacedArchiveSources(test *ManagedTest, fenced, staged []string) error {
	if tr == nil || test == nil {
		return nil
	}
	store, ok := tr.testStore.(runArchiveReplacedSourceStore)
	if !ok {
		return nil
	}
	tr.archiveSourceIntentMu.Lock()
	defer tr.archiveSourceIntentMu.Unlock()
	intent, err := tr.runArchiveCollectionIntent(test)
	if err != nil || intent == nil {
		return err
	}
	// An evacuation that failed closed after durably fencing its source, even
	// after recording its replacement commit, can leave the in-memory clients
	// or topology listing that source (failing closed puts every participant
	// back), but the source never runs the run again: it stays replaced, as
	// its guard, still in the continuity column, says (and as a collection
	// retry reads it, continuityAssignedTargets).
	row, err := tr.testStore.GetTest(test.ID)
	if err != nil {
		return err
	}
	if row != nil {
		if source := fencedEvacuationGuardSource(row.ContinuityCheckpoint); source != "" {
			fenced = append(fenced, source)
		}
	}
	tr.mu.RLock()
	current := replacedArchiveSourcesLocked(test)
	assigned := make(map[string]bool, len(test.remoteClientsByTarget)+len(test.GeneratorShards))
	for target := range test.remoteClientsByTarget {
		assigned[strings.TrimSpace(target)] = true
	}
	for _, shard := range test.GeneratorShards {
		assigned[strings.TrimSpace(shard.Target)] = true
	}
	tr.mu.RUnlock()
	for _, target := range fenced {
		target = strings.TrimSpace(target)
		current[target] = true
		delete(assigned, target)
	}
	for _, target := range staged {
		assigned[strings.TrimSpace(target)] = true
	}
	next := make([]string, 0, len(intent.ReplacedSources)+len(current))
	for _, target := range intent.ReplacedSources {
		if !assigned[target] {
			next = append(next, target)
		}
	}
	for target := range current {
		if _, expected := intent.Sources[target]; expected && !assigned[target] {
			next = append(next, target)
		}
	}
	slices.Sort(next)
	next = slices.Compact(next)
	if slices.Equal(next, intent.ReplacedSources) {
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
		saved, err = store.RecordRunArchiveCollectionReplacedSources(intent.TestID, intent.IntentToken, next, lease, owner)
		return err
	})
	if err != nil {
		return fmt.Errorf("persist replaced archive sources: %w", err)
	}
	if !saved {
		return errors.New("replaced archive sources were fenced or the collection closed")
	}
	return nil
}

type runArchiveReplicaHoldStore interface {
	HoldRunArchiveReplicaFloor(string, string, string, string, string, int, string, string) (bool, error)
}

type archiveReplicaHold struct {
	fleet, namespace, workloadUID string
	floor                         int
}

func archiveReplicaHoldRequired() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(generatorAutoscalingOwnerEnvVar)), "keda")
}

// archivePlacementPendingError is a hold refusal that a fresher generator
// inventory can clear: the targets are valid, but the cached inventory does not
// yet show their pods or their autoscaling workload.
type archivePlacementPendingError struct {
	message string
	// workloadProof marks a refusal for missing autoscaler proof rather than
	// missing pod placement.
	workloadProof bool
}

func (e archivePlacementPendingError) Error() string { return e.message }

const (
	// archivePlacementSettleTimeout bounds how long a starting run waits for the
	// inventory to show pods KEDA has just added. The pod inventory is cached
	// for generatorPodInventoryCacheTTL, so a start right after a scale-up used
	// to fail on a stale snapshot (local certification test T17).
	archivePlacementSettleTimeout  = 20 * time.Second
	archivePlacementSettleInterval = time.Second
	// archivePlacementPersistentReadFailures is how many consecutive refreshes
	// must see the same autoscaler read failure before a start stops waiting.
	archivePlacementPersistentReadFailures = 3
)

// settledArchiveReplicaHoldForTargets is archiveReplicaHoldForTargets, but in a
// KEDA-owned fleet (where every generator is a pod of the workload) a refusal a
// fresher inventory can clear refreshes the inventory and retries until
// *deadline, ctx ends, shutdown begins or this replica stops leading. Other
// refusals return at once. A nil or zero *deadline starts the budget
// (archivePlacementSettleTimeout) at this call's first wait and stores it, so
// callers sharing one deadline across groups spend one budget. The first
// refresh of every call runs to completion (it is bounded by the probe's own
// timeout) even when the shared budget is already spent.
func (tr *TestRunner) settledArchiveReplicaHoldForTargets(ctx context.Context, deadline *time.Time, targets []string) (*archiveReplicaHold, error) {
	hold, err := tr.archiveReplicaHoldForTargets(targets)
	var pending archivePlacementPendingError
	if err == nil || !errors.As(err, &pending) || tr.refreshGeneratorInventoryFn == nil || !archiveReplicaHoldRequired() {
		return hold, err
	}
	if deadline == nil {
		deadline = new(time.Time)
	}
	if deadline.IsZero() {
		*deadline = time.Now().Add(archivePlacementSettleTimeout)
	}
	settleCtx, cancel := context.WithDeadline(ctx, *deadline)
	defer cancel()
	readFailures, lastReadErr := 0, ""
	for first := true; ; first = false {
		if first {
			tr.refreshGeneratorInventoryFn(ctx)
		} else {
			tr.refreshGeneratorInventoryFn(settleCtx)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		hold, err = tr.archiveReplicaHoldForTargets(targets)
		if err == nil || !errors.As(err, &pending) || settleCtx.Err() != nil {
			return hold, err
		}
		// The same autoscaler read failure across several fresh reads is not a
		// pod still being placed, nor KEDA briefly recreating its HPA (after an
		// unpause, say): waiting cannot produce the workload proof.
		if pending.workloadProof && tr.scaleLimitReadErrFn != nil {
			if readErr := tr.scaleLimitReadErrFn(); readErr != nil && (readFailures == 0 || readErr.Error() == lastReadErr) {
				readFailures, lastReadErr = readFailures+1, readErr.Error()
				if readFailures >= archivePlacementPersistentReadFailures {
					return nil, fmt.Errorf("%s: autoscaler read failed: %w", pending.message, readErr)
				}
			} else if readErr != nil {
				readFailures, lastReadErr = 1, readErr.Error()
			} else {
				readFailures, lastReadErr = 0, ""
			}
		}
		timer := time.NewTimer(archivePlacementSettleInterval)
		select {
		case <-timer.C:
		case <-settleCtx.Done():
		case <-tr.shutdownDone():
			timer.Stop()
			return hold, err
		}
		timer.Stop()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !tr.executionSlotRetryAllowed() {
			return hold, err
		}
	}
}

func (tr *TestRunner) archiveReplicaHoldForTargets(targets []string) (*archiveReplicaHold, error) {
	baseFleet := strings.TrimSpace(os.Getenv("APEXLOAD_FLEET_ID"))
	fleet := baseFleet
	if tr != nil && tr.scaleOutEnabled {
		fleet = fleetIDForSlot(baseFleet, tr.runnerExecutionSlot())
	}
	if !autoscalingFleetIDPattern.MatchString(fleet) || strings.Contains(strings.ToLower(fleet), "change-me") {
		if archiveReplicaHoldRequired() {
			return nil, errors.New("KEDA archive source hold requires a valid fleet identity")
		}
		return nil, nil
	}
	entries, at := tr.cachedGeneratorInventorySnapshot()
	if at.IsZero() || len(entries) == 0 {
		if archiveReplicaHoldRequired() {
			return nil, archivePlacementPendingError{message: "KEDA archive source hold requires fresh generator inventory"}
		}
		return nil, nil
	}
	byTarget := make(map[string]GeneratorInventoryEntry, len(entries))
	autoscaled := false
	for _, entry := range entries {
		if _, exists := byTarget[entry.Target]; exists {
			return nil, errors.New("archive replica hold requires unambiguous generator inventory")
		}
		byTarget[entry.Target] = entry
		if p := entry.PodPlacement; p != nil && p.scaleLimit.WorkloadUID != "" {
			autoscaled = true
		}
	}
	if !autoscaled {
		if archiveReplicaHoldRequired() {
			return nil, archivePlacementPendingError{message: "KEDA archive source hold requires identified autoscaling workload", workloadProof: true}
		}
		return nil, nil
	}
	var hold archiveReplicaHold
	hold.fleet = fleet
	for _, target := range targets {
		p := byTarget[target].PodPlacement
		if p == nil || !p.Ready || p.Terminating || p.UID == "" || p.Name == "" {
			return nil, archivePlacementPendingError{message: fmt.Sprintf("archive source %q lacks current Kubernetes placement", target)}
		}
		limit := p.scaleLimit
		if limit.WorkloadUID == "" || limit.Namespace != p.Namespace || limit.MaximumReplicas <= 0 || limit.ObservedAt.IsZero() || limit.ObservedAt.After(time.Now()) || time.Since(limit.ObservedAt) > defaultGeneratorSnapshotTTL {
			return nil, archivePlacementPendingError{message: fmt.Sprintf("archive source %q lacks current autoscaling workload proof", target), workloadProof: true}
		}
		ordinal, err := strconv.Atoi(strings.TrimPrefix(p.Name, limit.Workload+"-"))
		if err != nil || ordinal < 0 || ordinal >= limit.MaximumReplicas || p.Name != limit.Workload+"-"+strconv.Itoa(ordinal) {
			return nil, fmt.Errorf("archive source %q has invalid StatefulSet ordinal", target)
		}
		if hold.workloadUID != "" && (hold.workloadUID != limit.WorkloadUID || hold.namespace != limit.Namespace) {
			return nil, errors.New("archive sources span autoscaling workloads")
		}
		hold.namespace, hold.workloadUID = limit.Namespace, limit.WorkloadUID
		hold.floor = max(hold.floor, ordinal+1)
		// KEDA ignores the floor while paused, and a paused-replicas count
		// below it would remove an archive source during the run.
		if limit.Paused && limit.HasPausedReplicas && hold.floor > limit.PausedReplicas {
			return nil, fmt.Errorf("archive source %q is above the %d replicas KEDA is paused at", target, limit.PausedReplicas)
		}
	}
	return &hold, nil
}

func (tr *TestRunner) archiveCollectionStore() runArchiveCollectionStore {
	if tr == nil {
		return nil
	}
	store, _ := tr.testStore.(runArchiveCollectionStore)
	return store
}

func (tr *TestRunner) runArchiveCollectionIntent(test *ManagedTest) (*storage.RunArchiveCollectionIntent, error) {
	store := tr.archiveCollectionStore()
	if store == nil || test == nil {
		return nil, nil
	}
	tr.mu.RLock()
	id, project, created := test.ID, test.ProjectID, test.CreatedAt
	tr.mu.RUnlock()
	job, err := store.GetRunArchiveCollection(id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if job == nil || normalizeProjectID(job.ProjectID) != normalizeProjectID(project) || !archiveRunTimestampMatches(job.StartTime, created, tr.testStore) {
		return nil, errors.New("archive collection belongs to a different run incarnation")
	}
	return job, nil
}

// Record expected source identity before dispatch. The digest is tied to the
// original assignment on each target, so a later adoption token cannot rebind it.
// Evacuation uses it too: it holds archiveSourceIntentMu, which every run's
// source bookkeeping shares, so it keeps the immediate hold refusal.
func (tr *TestRunner) prepareRunArchiveSources(test *ManagedTest, targets []string, generation uint64, token []byte) error {
	return tr.prepareRunArchiveSourcesWithHold(test, targets, generation, token, tr.archiveReplicaHoldForTargets)
}

// prepareStartingRunArchiveSources is prepareRunArchiveSources for a run being
// started: a hold refusal a fresher generator inventory can clear waits for one
// (settledArchiveReplicaHoldForTargets) until deadline, for as long as ctx lives.
func (tr *TestRunner) prepareStartingRunArchiveSources(ctx context.Context, deadline *time.Time, test *ManagedTest, targets []string, generation uint64, token []byte) error {
	return tr.prepareRunArchiveSourcesWithHold(test, targets, generation, token, func(targets []string) (*archiveReplicaHold, error) {
		return tr.settledArchiveReplicaHoldForTargets(ctx, deadline, targets)
	})
}

func (tr *TestRunner) prepareRunArchiveSourcesWithHold(test *ManagedTest, targets []string, generation uint64, token []byte, holdFor func([]string) (*archiveReplicaHold, error)) error {
	store := tr.archiveCollectionStore()
	if store == nil || len(token) == 0 {
		if archiveReplicaHoldRequired() {
			return errors.New("KEDA archive source hold requires durable collection and supervised assignment")
		}
		return nil
	}
	if test == nil {
		return errors.New("archive collection test is required")
	}
	tr.mu.RLock()
	id, project, created := test.ID, test.ProjectID, test.CreatedAt
	tr.mu.RUnlock()
	job, err := tr.runArchiveCollectionIntent(test)
	if err != nil {
		return err
	}
	sources := make(map[string]string, len(targets))
	for _, target := range targets {
		sources[target] = generatorrpc.ArchiveSourceIdentity(id, token, target)
		if sources[target] == "" {
			return errors.New("archive collection requires a valid supervised target assignment")
		}
		if job != nil && job.Sources[target] != "" {
			sources[target] = job.Sources[target]
		}
	}
	if len(sources) == 0 {
		return nil
	}
	holdStore, canHold := tr.testStore.(runArchiveReplicaHoldStore)
	if !canHold && archiveReplicaHoldRequired() {
		return errors.New("KEDA archive source hold requires durable storage support")
	}
	var hold *archiveReplicaHold
	if canHold {
		hold, err = holdFor(targets)
		if err != nil {
			return err
		}
	}
	lease, owner := "", ""
	if tr.durableExecutionFence {
		current, holder, _, err := tr.generatorExecutionClaim()
		if err != nil || current != generation {
			return errNotExecutionLeader
		}
		lease, owner = tr.executionLeaseName(), holder
	}
	var saved bool
	var savedIntent *storage.RunArchiveCollectionIntent
	err = tr.trackDurableWrite(func() error {
		var err error
		savedIntent, saved, err = store.PrepareRunArchiveCollection(id, project, created, sources, lease, owner)
		return err
	})
	if err != nil {
		return fmt.Errorf("persist archive collection intent: %w", err)
	}
	if !saved {
		return errors.New("archive collection intent was fenced or the run is no longer active")
	}
	if hold != nil {
		if savedIntent == nil || savedIntent.IntentToken == "" {
			return errors.New("archive collection did not return its durable intent token")
		}
		var retained bool
		err = tr.trackDurableWrite(func() error {
			var err error
			retained, err = holdStore.HoldRunArchiveReplicaFloor(id, savedIntent.IntentToken, hold.fleet, hold.namespace, hold.workloadUID, hold.floor, lease, owner)
			return err
		})
		if err != nil {
			return fmt.Errorf("persist archive replica hold: %w", err)
		}
		if !retained {
			return errors.New("archive replica hold was fenced or its collection intent closed")
		}
	}
	return nil
}

// Extend only an already-bound run during evacuation. A run started by an older
// controller has no durable original source identities; creating a partial map
// here would incorrectly exclude its original generators from collection.
func (tr *TestRunner) extendRunArchiveSources(test *ManagedTest, targets []string, generation uint64, token []byte) error {
	intent, err := tr.runArchiveCollectionIntent(test)
	if err != nil {
		return err
	}
	if intent == nil {
		return nil
	}
	if len(token) == 0 {
		return errors.New("bound archive collection requires the supervised assignment token")
	}
	// A target staged again is a live candidate: an earlier rollback no longer
	// proves it ran nothing, so a retraction still pending for it is dropped.
	// The source lock keeps a retraction that already read that proof from
	// writing after this re-adds the target (PrepareRunArchiveCollection
	// merges it back if the retraction committed first).
	tr.archiveSourceIntentMu.Lock()
	defer tr.archiveSourceIntentMu.Unlock()
	tr.mu.Lock()
	for _, target := range targets {
		delete(test.rolledBackArchiveSources, strings.TrimSpace(target))
	}
	tr.mu.Unlock()
	if err := tr.prepareRunArchiveSources(test, targets, generation, token); err != nil {
		return err
	}
	return tr.unrecordReplacedArchiveSources(test, targets)
}

type runArchiveSourceRetractionStore interface {
	RetractRunArchiveCollectionSources(string, string, []string, []string, string, string) (bool, error)
}

// retractRolledBackArchiveSources takes evacuation replacement candidates out
// of the run's archive collection intent once their staging was positively
// rolled back. An evacuation adds each candidate to the intent before it
// stages work there (extendRunArchiveSources), and the intent only grows, so
// without this a rolled-back candidate stayed an expected source that holds
// no archive for the run, and a required collection then failed a run that
// was otherwise COMPLETE ("archive not available from targets").
//
// rolledBack must hold only candidates proven to have run none of the run's
// load: CommitWork, which alone releases a staged assignment's VUsers, was
// never sent to them under the run's current continuity record, and either
// no AssignWork was ever sent or the rollback's exact-generation StopTest (or
// a successor's epoch claim, which drains a staged assignment) was
// acknowledged. The proof is kept in memory first, with the continuity record
// it was made under, so a failed write is retried (rolledBack nil retries
// only those) by the evacuation's journal restore, the next evacuation and
// the archive stage. A candidate is retracted only when nothing else says it
// took part in the run: not a participant, replaced or archive-only source in
// memory or in the telemetry ledger, not in the run's durable continuity
// record, not a stored replaced source and not cached. The next topology of
// an evacuation journal counts once its source was fenced or its commit may
// have been sent (runEvacuationNextMayHaveRun), except while the journal is
// still the very record a candidate's proof was made under and records no
// commit: the proof says no CommitWork was sent under it (a clean rollback
// after the source fence, when the live-table channels fail to open). A
// candidate the run had fenced and replaced earlier, and then reused
// (extendRunArchiveSources took it out of the replaced set), is put back in
// the replaced set instead (HA-17), in the same write. owner is the
// execution lease holder to write under; "" uses this process's current
// claim. A run without a collection intent, or a store without the method,
// retracts nothing. A nil result means nothing is left pending.
func (tr *TestRunner) retractRolledBackArchiveSources(test *ManagedTest, rolledBack []string, owner string) error {
	if tr == nil || test == nil {
		return nil
	}
	store, ok := tr.testStore.(runArchiveSourceRetractionStore)
	if !ok {
		return nil
	}
	tr.archiveSourceIntentMu.Lock()
	defer tr.archiveSourceIntentMu.Unlock()
	tr.mu.Lock()
	for _, target := range rolledBack {
		if target = strings.TrimSpace(target); target != "" {
			if test.rolledBackArchiveSources == nil {
				test.rolledBackArchiveSources = make(map[string]string)
			}
			test.rolledBackArchiveSources[target] = test.continuityCheckpoint
		}
	}
	pending := make(map[string]string, len(test.rolledBackArchiveSources))
	for target, journal := range test.rolledBackArchiveSources {
		pending[target] = journal
	}
	tr.mu.Unlock()
	if len(pending) == 0 {
		return nil
	}
	targets := slices.Sorted(maps.Keys(pending))
	forget := func() {
		tr.mu.Lock()
		for target, journal := range pending {
			// Only the proof this call decided; a newer one stays.
			if current, ok := test.rolledBackArchiveSources[target]; ok && current == journal {
				delete(test.rolledBackArchiveSources, target)
			}
		}
		tr.mu.Unlock()
	}
	intent, err := tr.runArchiveCollectionIntent(test)
	if err != nil {
		return err
	}
	if intent == nil {
		forget()
		return nil
	}
	row, err := tr.testStore.GetTest(test.ID)
	if err != nil {
		return err
	}
	type durableHistory struct{ took, replaced, assigned map[string]bool }
	var conservative, uncommitted durableHistory
	recorded := ""
	if row != nil {
		recorded = row.ContinuityCheckpoint
		var known bool
		conservative.took, conservative.replaced, conservative.assigned, known = continuityArchiveSourceHistoryFor(recorded, runEvacuationNextMayHaveRun)
		if !known {
			return errors.New("the run's continuity record cannot be read; rolled-back candidates stay archive sources")
		}
		uncommitted.took, uncommitted.replaced, uncommitted.assigned, _ = continuityArchiveSourceHistoryFor(recorded, runEvacuationCommitMayHaveBeenSent)
	}
	tr.mu.RLock()
	memoryTook := archiveSourceHistoryLocked(test)
	memoryReplaced := replacedArchiveSourcesLocked(test)
	tr.mu.RUnlock()
	var retract, restore []string
	for _, target := range targets {
		if _, expected := intent.Sources[target]; !expected || slices.Contains(intent.ReplacedSources, target) {
			continue
		}
		durable := conservative
		if pending[target] != "" && pending[target] == recorded {
			// The record is still the journal this candidate's proof was
			// made under: no CommitWork was sent under it.
			durable = uncommitted
		}
		if memoryTook[target] || durable.took[target] {
			if (memoryReplaced[target] || durable.replaced[target]) && !durable.assigned[target] {
				restore = append(restore, target)
			}
			continue
		}
		if _, cached := intent.CachedSources[target]; cached {
			continue
		}
		retract = append(retract, target)
	}
	if len(retract) > 0 || len(restore) > 0 {
		lease := ""
		if tr.durableExecutionFence {
			if owner == "" {
				_, holder, _, err := tr.generatorExecutionClaim()
				if err != nil {
					return err
				}
				owner = holder
			}
			lease = tr.executionLeaseName()
		} else {
			owner = ""
		}
		var saved bool
		err := tr.trackDurableWrite(func() error {
			var err error
			saved, err = store.RetractRunArchiveCollectionSources(intent.TestID, intent.IntentToken, retract, restore, lease, owner)
			return err
		})
		if err != nil {
			return fmt.Errorf("retract rolled-back evacuation candidates from the archive sources: %w", err)
		}
		if !saved {
			return errors.New("retracting rolled-back evacuation candidates from the archive sources was fenced or the collection closed")
		}
	}
	forget()
	return nil
}

// restoreRolledBackEvacuationJournal restores a cleanly rolled-back prepared
// or staged evacuation journal (raw) to its prior checkpoint once no
// rolled-back candidate's archive source retraction is pending, trying the
// pending ones once more first. While one still is, the journal is the only
// durable record that the candidate ran nothing: restoring it would leave a
// successor after a crash nothing to roll back from, and the collection
// retry worker would require the candidate (a COMPLETE run would end with a
// failed archive). It is then kept, so a successor rolls the evacuation back
// again and retracts the candidate with it; the next evacuation of the run
// retries and restores it (restoreKeptEvacuationJournal), as does a
// continuity re-arm before it would mark the journal abandoned, and the
// archive stage retries the retraction. Until then the run cannot begin
// another evacuation.
func (tr *TestRunner) restoreRolledBackEvacuationJournal(test *ManagedTest, raw string, generation uint64, owner string) {
	if tr == nil || test == nil || raw == "" {
		return
	}
	if err := tr.retractRolledBackArchiveSources(test, nil, owner); err != nil {
		slog.Warn("a rolled-back evacuation candidate is still an archive source; its evacuation journal is kept so a successor can roll it back again",
			"test_id", test.ID, "error", err)
		tr.mu.Lock()
		if test.continuityCheckpoint == raw {
			test.keptEvacuationJournal = raw
		}
		tr.mu.Unlock()
		return
	}
	tr.restoreRunEvacuationPriorCheckpoint(test, raw, generation, owner)
}

// restoreKeptEvacuationJournal finishes a journal restoreRolledBackEvacuationJournal
// kept: once the pending retraction commits, the journal, if it is still the
// run's continuity record (marked abandoned since, by a re-arm whose own
// retry failed, or not), is restored to its prior checkpoint, as the clean
// rollback would have done. The mark changes nothing the restore or the
// retraction reads: the journal still proves its staged candidates ran
// nothing. A record changed otherwise is left alone. The journal stays kept
// until it is no longer the record, so a failed restore write is retried.
func (tr *TestRunner) restoreKeptEvacuationJournal(test *ManagedTest, generation uint64, owner string) {
	if tr == nil || test == nil {
		return
	}
	tr.mu.Lock()
	kept, current := test.keptEvacuationJournal, test.continuityCheckpoint
	if kept != "" && !keptRunEvacuationJournalIsRecord(kept, current) {
		test.keptEvacuationJournal, kept = "", ""
	}
	tr.mu.Unlock()
	if kept == "" {
		return
	}
	if err := tr.retractRolledBackArchiveSources(test, nil, owner); err != nil {
		slog.Warn("a rolled-back evacuation candidate is still an archive source; its kept evacuation journal still blocks a new evacuation",
			"test_id", test.ID, "error", err)
		return
	}
	tr.restoreRunEvacuationPriorCheckpoint(test, current, generation, owner)
	tr.mu.Lock()
	if test.keptEvacuationJournal == kept && test.continuityCheckpoint != current {
		test.keptEvacuationJournal = ""
	}
	tr.mu.Unlock()
}

// keptRunEvacuationJournalIsRecord reports whether the continuity record
// current is the kept journal, or that journal with only an abandonment mark
// added (markRunEvacuationCheckpointAbandoned changes nothing else).
func keptRunEvacuationJournalIsRecord(kept, current string) bool {
	if kept == current {
		return true
	}
	var keptGuard, currentGuard runEvacuationCheckpoint
	if json.Unmarshal([]byte(kept), &keptGuard) != nil || json.Unmarshal([]byte(current), &currentGuard) != nil || currentGuard.AbandonedAt.IsZero() {
		return false
	}
	keptGuard.AbandonedAt, currentGuard.AbandonedAt = time.Time{}, time.Time{}
	keptEncoded, keptErr := json.Marshal(keptGuard)
	currentEncoded, currentErr := json.Marshal(currentGuard)
	return keptErr == nil && currentErr == nil && string(keptEncoded) == string(currentEncoded)
}

// runEvacuationCommitMayHaveBeenSent reports whether CommitWork may have been
// sent under an evacuation journal: it records the commit as being sent or
// done, or its phase is past the source fence. It answers for a journal
// whose writer is known not to have sent CommitWork while it stood at the
// source fence (a version 3 or 4 journal records no committing mark, so
// runEvacuationNextMayHaveRun cannot tell that from its record alone).
func runEvacuationCommitMayHaveBeenSent(guard runEvacuationCheckpoint) bool {
	if !guard.CommittingAt.IsZero() || !guard.ReplacementCommittedAt.IsZero() {
		return true
	}
	switch guard.Phase {
	case runEvacuationPhasePrepared, runEvacuationPhaseStaged, runEvacuationPhaseRollingBack, runEvacuationPhaseSourceFenced:
		return false
	}
	return true
}

// archiveSourceHistoryLocked names every generator the run's in-memory state
// knows to take part in the run or to keep an archive for it: participants
// and their shards, retired archive sources, any target with a lifecycle
// state, the first target, and every source the telemetry ledger knows. An
// evacuation candidate whose staging was rolled back is none of these. The
// caller holds tr.mu (read).
func archiveSourceHistoryLocked(test *ManagedTest) map[string]bool {
	known := replacedArchiveSourcesLocked(test)
	add := func(target string) {
		if target = strings.TrimSpace(target); target != "" {
			known[target] = true
		}
	}
	for target := range test.remoteClientsByTarget {
		add(target)
	}
	for target := range test.remoteArchiveClientsByTarget {
		add(target)
	}
	for target := range test.remoteTargetStates {
		add(target)
	}
	for _, shard := range test.GeneratorShards {
		add(shard.Target)
	}
	for _, shards := range test.remoteGroupShards {
		for _, shard := range shards {
			add(shard.Target)
		}
	}
	add(test.remoteTarget)
	for _, target := range telemetryKnownSources(test.telemetrySources) {
		add(target)
	}
	return known
}

// telemetryKnownSources lists every source the ledger has a requirement,
// coverage or publication epoch for. It never creates the ledger.
func telemetryKnownSources(ledger *telemetrySourceLedger) []string {
	if ledger == nil {
		return nil
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	sources := make([]string, 0, len(ledger.requirements)+len(ledger.coverage))
	for source := range ledger.requirements {
		sources = append(sources, source)
	}
	for source := range ledger.coverage {
		sources = append(sources, source)
	}
	for key := range ledger.epochs {
		sources = append(sources, key.source)
	}
	return sources
}

// continuityArchiveSourceHistoryFor reads a run's durable continuity record:
// took names every target it says ran or may have run part of the run
// (continuityParticipantsFor with nextMayHaveRun, the fenced source
// included) or that keeps an archive, completed or was stopped; replaced
// names its archive-only targets; assigned the targets it assigns, without a
// fenced source (as continuityAssignedTargets). An evacuation journal answers
// for its prior topology (and its next one once nextMayHaveRun says that may
// have run). known is false for a record that is neither empty, a continuity
// checkpoint nor an evacuation journal.
func continuityArchiveSourceHistoryFor(raw string, nextMayHaveRun func(runEvacuationCheckpoint) bool) (took, replaced, assigned map[string]bool, known bool) {
	took, fenced := continuityParticipantsFor(raw, nextMayHaveRun)
	assigned = maps.Clone(took)
	replaced = map[string]bool{}
	if fenced != "" {
		took[fenced] = true
		delete(assigned, fenced)
	}
	add := func(checkpoint runContinuityCheckpoint) {
		for _, target := range checkpoint.ArchiveTargets {
			took[target], replaced[target] = true, true
		}
		for _, target := range append(slices.Clone(checkpoint.CompletedTargets), checkpoint.StoppedTargets...) {
			took[target] = true
		}
		for target := range groupShardTargets(checkpoint.Shards) {
			took[target] = true
		}
	}
	if strings.TrimSpace(raw) == "" {
		return took, replaced, assigned, true
	}
	if checkpoint, present, err := decodeRunContinuityCheckpoint(raw); err == nil {
		if present {
			add(checkpoint)
		}
		return took, replaced, assigned, true
	}
	var guard runEvacuationCheckpoint
	if json.Unmarshal([]byte(raw), &guard) != nil || strings.TrimSpace(guard.Source) == "" {
		return nil, nil, nil, false
	}
	took[strings.TrimSpace(guard.Source)] = true
	add(guard.Prior)
	if guard.RollForwardCheckpoint != nil {
		add(*guard.RollForwardCheckpoint)
	}
	if guard.RestartCheckpoint != nil {
		add(*guard.RestartCheckpoint)
	}
	return took, replaced, assigned, true
}

// unrecordReplacedArchiveSources durably removes targets from the run's
// replaced archive sources before they are staged as replacements: a
// generator the run fenced earlier and now reuses is required again, and a
// stored replaced entry must never make a live participant optional for a
// later collection retry, whatever the run's failover policy. It fails, and
// so stops the staging, when that cannot be recorded.
func (tr *TestRunner) unrecordReplacedArchiveSources(test *ManagedTest, targets []string) error {
	if tr == nil || test == nil {
		return nil
	}
	store, ok := tr.testStore.(runArchiveReplacedSourceStore)
	if !ok {
		return nil
	}
	intent, err := tr.runArchiveCollectionIntent(test)
	if err != nil || intent == nil {
		return err
	}
	reused := make(map[string]bool, len(targets))
	for _, target := range targets {
		reused[strings.TrimSpace(target)] = true
	}
	next := make([]string, 0, len(intent.ReplacedSources))
	for _, target := range intent.ReplacedSources {
		if !reused[target] {
			next = append(next, target)
		}
	}
	if len(next) == len(intent.ReplacedSources) {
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
		saved, err = store.RecordRunArchiveCollectionReplacedSources(intent.TestID, intent.IntentToken, next, lease, owner)
		return err
	})
	if err != nil {
		return fmt.Errorf("clear a reused replacement from the replaced archive sources: %w", err)
	}
	if !saved {
		return errors.New("clearing a reused replacement from the replaced archive sources was fenced or the collection closed")
	}
	return nil
}

func (tr *TestRunner) archiveSourceTargetForRun(test *ManagedTest, target string) (string, error) {
	intent, err := tr.runArchiveCollectionIntent(test)
	if err != nil || intent == nil {
		return "", err
	}
	if intent.Sources[target] == "" {
		return "", errors.New("archive target has no durable source identity")
	}
	return target, nil
}

func (tr *TestRunner) bindRunArchiveSourcePlans(test *ManagedTest, plans []distributedTargetAssignmentPlan) error {
	intent, err := tr.runArchiveCollectionIntent(test)
	if err != nil || intent == nil {
		return err
	}
	for i := range plans {
		if intent.Sources[plans[i].target] == "" {
			return errors.New("archive target has no durable source identity")
		}
		plans[i].archiveSourceTarget = plans[i].target
	}
	return nil
}
