package api

import (
	"database/sql"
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
	if err := tr.prepareRunArchiveSources(test, targets, generation, token); err != nil {
		return err
	}
	return tr.unrecordReplacedArchiveSources(test, targets)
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
