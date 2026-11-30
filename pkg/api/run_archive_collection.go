package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
		lease, owner = executionLeaseName, holder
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

func (tr *TestRunner) archiveReplicaHoldForTargets(targets []string) (*archiveReplicaHold, error) {
	fleet := strings.TrimSpace(os.Getenv("APEXLOAD_FLEET_ID"))
	if !autoscalingFleetIDPattern.MatchString(fleet) || strings.Contains(strings.ToLower(fleet), "change-me") {
		if archiveReplicaHoldRequired() {
			return nil, errors.New("KEDA archive source hold requires a valid fleet identity")
		}
		return nil, nil
	}
	entries, at := tr.cachedGeneratorInventorySnapshot()
	if at.IsZero() || len(entries) == 0 {
		if archiveReplicaHoldRequired() {
			return nil, errors.New("KEDA archive source hold requires fresh generator inventory")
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
			return nil, errors.New("KEDA archive source hold requires identified autoscaling workload")
		}
		return nil, nil
	}
	var hold archiveReplicaHold
	hold.fleet = fleet
	for _, target := range targets {
		p := byTarget[target].PodPlacement
		if p == nil || !p.Ready || p.Terminating || p.UID == "" || p.Name == "" {
			return nil, fmt.Errorf("archive source %q lacks current Kubernetes placement", target)
		}
		limit := p.scaleLimit
		if limit.WorkloadUID == "" || limit.Namespace != p.Namespace || limit.MaximumReplicas <= 0 || limit.ObservedAt.IsZero() || limit.ObservedAt.After(time.Now()) || time.Since(limit.ObservedAt) > defaultGeneratorSnapshotTTL {
			return nil, fmt.Errorf("archive source %q lacks current autoscaling workload proof", target)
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
func (tr *TestRunner) prepareRunArchiveSources(test *ManagedTest, targets []string, generation uint64, token []byte) error {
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
		hold, err = tr.archiveReplicaHoldForTargets(targets)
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
		lease, owner = executionLeaseName, holder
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
	RetractRunArchiveCollectionSources(string, string, []string, string, string) (bool, error)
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
// never sent to them, and either no AssignWork was ever sent or the rollback's
// exact-generation StopTest (or a successor's epoch claim, which drains a
// staged assignment) was acknowledged. The proof is kept in memory first, so
// a failed write is retried by the archive stage (rolledBack nil retries only
// those). A candidate is retracted only when nothing else says it took part
// in the run: not a participant, replaced or archive-only source in memory or
// in the telemetry ledger, not in the run's durable continuity record, not a
// stored replaced source and not cached. A candidate the run had fenced and
// replaced earlier, and then reused (extendRunArchiveSources took it out of
// the replaced set), is put back in the replaced set instead (HA-17). owner
// is the execution lease holder to write under; "" uses this process's
// current claim. A run without a collection intent, or a store without the
// method, retracts nothing.
func (tr *TestRunner) retractRolledBackArchiveSources(test *ManagedTest, rolledBack []string, owner string) error {
	if tr == nil || test == nil {
		return nil
	}
	store, ok := tr.testStore.(runArchiveSourceRetractionStore)
	if !ok {
		return nil
	}
	tr.mu.Lock()
	for _, target := range rolledBack {
		if target = strings.TrimSpace(target); target != "" {
			if test.rolledBackArchiveSources == nil {
				test.rolledBackArchiveSources = make(map[string]struct{})
			}
			test.rolledBackArchiveSources[target] = struct{}{}
		}
	}
	pending := make([]string, 0, len(test.rolledBackArchiveSources))
	for target := range test.rolledBackArchiveSources {
		pending = append(pending, target)
	}
	tr.mu.Unlock()
	if len(pending) == 0 {
		return nil
	}
	slices.Sort(pending)
	forget := func(targets []string) {
		tr.mu.Lock()
		for _, target := range targets {
			delete(test.rolledBackArchiveSources, target)
		}
		tr.mu.Unlock()
	}
	intent, err := tr.runArchiveCollectionIntent(test)
	if err != nil {
		return err
	}
	if intent == nil {
		forget(pending)
		return nil
	}
	row, err := tr.testStore.GetTest(test.ID)
	if err != nil {
		return err
	}
	var durableTook, durableReplaced, durableAssigned map[string]bool
	if row != nil {
		var known bool
		durableTook, durableReplaced, known = continuityArchiveSourceHistory(row.ContinuityCheckpoint)
		if !known {
			return errors.New("the run's continuity record cannot be read; rolled-back candidates stay archive sources")
		}
		durableAssigned = continuityAssignedTargets(row.ContinuityCheckpoint)
	}
	tr.mu.RLock()
	memoryTook := archiveSourceHistoryLocked(test)
	memoryReplaced := replacedArchiveSourcesLocked(test)
	tr.mu.RUnlock()
	storedReplaced := make(map[string]bool, len(intent.ReplacedSources))
	for _, target := range intent.ReplacedSources {
		storedReplaced[target] = true
	}
	var retract, restore []string
	for _, target := range pending {
		if _, expected := intent.Sources[target]; !expected || storedReplaced[target] {
			continue
		}
		if memoryTook[target] || durableTook[target] {
			if (memoryReplaced[target] || durableReplaced[target]) && !durableAssigned[target] {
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
			lease = executionLeaseName
		} else {
			owner = ""
		}
		if len(retract) > 0 {
			var saved bool
			err := tr.trackDurableWrite(func() error {
				var err error
				saved, err = store.RetractRunArchiveCollectionSources(intent.TestID, intent.IntentToken, retract, lease, owner)
				return err
			})
			if err != nil {
				return fmt.Errorf("retract rolled-back evacuation candidates from the archive sources: %w", err)
			}
			if !saved {
				return errors.New("retracting rolled-back evacuation candidates from the archive sources was fenced or the collection closed")
			}
		}
		if len(restore) > 0 {
			replacedStore, ok := tr.testStore.(runArchiveReplacedSourceStore)
			if ok {
				next := append(slices.Clone(intent.ReplacedSources), restore...)
				slices.Sort(next)
				next = slices.Compact(next)
				var saved bool
				err := tr.trackDurableWrite(func() error {
					var err error
					saved, err = replacedStore.RecordRunArchiveCollectionReplacedSources(intent.TestID, intent.IntentToken, next, lease, owner)
					return err
				})
				if err != nil {
					forget(retract)
					return fmt.Errorf("restore rolled-back reused replacements as replaced archive sources: %w", err)
				}
				if !saved {
					forget(retract)
					return errors.New("restoring rolled-back reused replacements as replaced archive sources was fenced or the collection closed")
				}
			}
		}
	}
	forget(pending)
	return nil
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

// continuityArchiveSourceHistory reads a run's durable continuity record: took
// names every target it says ran or may have run part of the run
// (continuityParticipants, the fenced source included) or that keeps an
// archive, completed or was stopped; replaced names its archive-only targets.
// An evacuation journal answers for its prior topology (and its next one once
// that may have run). known is false for a record that is neither empty, a
// continuity checkpoint nor an evacuation journal.
func continuityArchiveSourceHistory(raw string) (took, replaced map[string]bool, known bool) {
	took, fenced := continuityParticipants(raw)
	replaced = map[string]bool{}
	if fenced != "" {
		took[fenced] = true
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
		return took, replaced, true
	}
	if checkpoint, present, err := decodeRunContinuityCheckpoint(raw); err == nil {
		if present {
			add(checkpoint)
		}
		return took, replaced, true
	}
	var guard runEvacuationCheckpoint
	if json.Unmarshal([]byte(raw), &guard) != nil || strings.TrimSpace(guard.Source) == "" {
		return nil, nil, false
	}
	took[strings.TrimSpace(guard.Source)] = true
	add(guard.Prior)
	if guard.RollForwardCheckpoint != nil {
		add(*guard.RollForwardCheckpoint)
	}
	if guard.RestartCheckpoint != nil {
		add(*guard.RestartCheckpoint)
	}
	return took, replaced, true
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
		lease, owner = executionLeaseName, holder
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
