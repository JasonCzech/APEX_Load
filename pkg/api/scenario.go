package api

// Scenario persistence and scheduling: CRUD for stored scenarios plus the
// schedule/occurrence bookkeeping (save, audit, list, health) that drives the
// run calendar. Extracted from runner.go; all methods hang off *TestRunner and
// follow its locking contract ("Locked" suffix = caller holds tr.mu).

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/contentmutation"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/refkey"
	"github.com/jasonczech/apexload/pkg/storage"
)

type scenarioScheduleCASPersistence interface {
	CreateScenarioScheduleIfAbsent(schedule *storage.ScenarioSchedule) (bool, error)
	UpdateScenarioScheduleIfRevision(schedule *storage.ScenarioSchedule, expectedRevision int) (bool, error)
}

type conditionalScenarioPersistence interface {
	CreateScenarioWithDataPoolBindingsIfAbsent(*storage.Scenario, []storage.ScenarioScript, []storage.ScenarioDataPoolBinding) (bool, error)
	UpdateScenarioWithDataPoolBindingsIfUnchanged(*storage.Scenario, []storage.ScenarioScript, []storage.ScenarioDataPoolBinding, time.Time) (bool, error)
}

type conditionalScenarioDeletePersistence interface {
	DeleteScenarioIfUnchanged(string, time.Time) (bool, error)
}

func updateScenarioAggregateIfUnchanged(store conditionalScenarioPersistence, scenario *storage.Scenario, scripts []storage.ScenarioScript, bindings []storage.ScenarioDataPoolBinding, expected time.Time) error {
	updated, err := store.UpdateScenarioWithDataPoolBindingsIfUnchanged(scenario, scripts, bindings, expected)
	if err != nil {
		return err
	}
	if !updated {
		return errScenarioConcurrentChange
	}
	return nil
}

func createScenarioAggregateIfAbsent(store conditionalScenarioPersistence, scenario *storage.Scenario, scripts []storage.ScenarioScript, bindings []storage.ScenarioDataPoolBinding) error {
	created, err := store.CreateScenarioWithDataPoolBindingsIfAbsent(scenario, scripts, bindings)
	if err != nil {
		return err
	}
	if !created {
		return errScenarioConcurrentChange
	}
	return nil
}

var errScenarioConcurrentChange = fmt.Errorf("scenario changed concurrently after conflict preflight")
var errScheduleConcurrentChange = errors.New("schedule changed concurrently")
var errScheduleHasActiveOccurrence = errors.New("schedule has an active materializing occurrence")

type executionFencedScenarioSchedulePersistence interface {
	CreateScenarioScheduleIfAbsentAndLeaseHeld(schedule *storage.ScenarioSchedule, leaseName, leaseOwnerID string) (bool, error)
	UpdateScenarioScheduleIfRevisionAndLeaseHeld(schedule *storage.ScenarioSchedule, expectedRevision int, leaseName, leaseOwnerID string) (bool, error)
	SaveScenarioScheduleOccurrenceIfLeaseHeld(occurrence *storage.ScenarioScheduleOccurrence, leaseName, leaseOwnerID string) (bool, error)
}

type leaseTermFencedScenarioSchedulePersistence interface {
	CreateScenarioScheduleIfAbsentAndLeaseTermHeld(schedule *storage.ScenarioSchedule, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	UpdateScenarioScheduleIfRevisionAndLeaseTermHeld(schedule *storage.ScenarioSchedule, expectedRevision int, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	CreateScenarioScheduleOccurrenceIfAbsentAndLeaseTermHeld(occurrence *storage.ScenarioScheduleOccurrence, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
	CompareAndSwapScenarioScheduleOccurrenceIfLeaseTermHeld(occurrence *storage.ScenarioScheduleOccurrence, expectedRevision int64, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
}

type guardedScenarioScheduleDeletePersistence interface {
	DeleteScenarioScheduleGuarded(id string) (storage.ScheduleDeleteResult, error)
	DeleteScenarioScheduleOccurrenceGuarded(id string) (storage.ScheduleOccurrenceDeleteResult, error)
}

type leaseTermFencedScenarioScheduleDeletePersistence interface {
	DeleteScenarioScheduleGuardedIfLeaseTermHeld(id, leaseName, leaseOwnerID string, leaseGeneration uint64) (storage.ScheduleDeleteResult, error)
}

type scenarioScheduleOccurrenceCASPersistence interface {
	CreateScenarioScheduleOccurrenceIfAbsent(occurrence *storage.ScenarioScheduleOccurrence) (bool, error)
	CompareAndSwapScenarioScheduleOccurrence(occurrence *storage.ScenarioScheduleOccurrence, expectedRevision int64) (bool, error)
}

type scenarioScheduleOccurrenceClaimPersistence interface {
	ClaimScenarioScheduleOccurrenceIfCurrent(occurrence *storage.ScenarioScheduleOccurrence) (bool, error)
}

type leaseTermFencedScenarioScheduleOccurrenceClaimPersistence interface {
	ClaimScenarioScheduleOccurrenceIfCurrentAndLeaseTermHeld(occurrence *storage.ScenarioScheduleOccurrence, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error)
}

func (tr *TestRunner) StoreScenario(req CreateScenarioRequest) (*StoredScenario, error) {
	tr.scenarioMutationMu.Lock()
	defer tr.scenarioMutationMu.Unlock()
	defer tr.flushContentReferenceFloors()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	stored, err := tr.storeScenarioLocked(uuid.New().String(), req)
	return cloneStoredScenarioForReadLocked(stored), err
}

func (tr *TestRunner) StoreScenarioWithID(id string, req CreateScenarioRequest) (*StoredScenario, error) {
	tr.scenarioMutationMu.Lock()
	defer tr.scenarioMutationMu.Unlock()
	defer tr.flushContentReferenceFloors()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("scenario id is required")
	}
	stored, err := tr.storeScenarioLocked(id, req)
	return cloneStoredScenarioForReadLocked(stored), err
}

func (tr *TestRunner) UpdateScenario(id string, req CreateScenarioRequest) (*StoredScenario, bool, error) {
	tr.scenarioMutationMu.Lock()
	defer tr.scenarioMutationMu.Unlock()
	defer tr.flushContentReferenceFloors()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = tr.resolveRefKeyLocked(id)
	current, ok := tr.scenarios[id]
	if !ok {
		return nil, false, nil
	}
	var scenario *StoredScenario
	var err error
	if store, supported := tr.scenarioStore.(conditionalScenarioPersistence); supported {
		expectedUpdatedAt := current.UpdatedAt
		scenario, err = tr.storeScenarioLockedWithWriter(id, req, func(scenario *storage.Scenario, scripts []storage.ScenarioScript, bindings []storage.ScenarioDataPoolBinding) error {
			return updateScenarioAggregateIfUnchanged(store, scenario, scripts, bindings, expectedUpdatedAt)
		})
	} else {
		// Lightweight adapters retain the legacy writer contract. Production
		// SQLite/PostgreSQL stores implement the aggregate CAS above.
		scenario, err = tr.storeScenarioLocked(id, req)
	}
	return cloneStoredScenarioForReadLocked(scenario), true, err
}

func (tr *TestRunner) storeScenarioLocked(id string, req CreateScenarioRequest) (*StoredScenario, error) {
	return tr.storeScenarioLockedWithWriter(id, req, nil)
}

// StoreScenarioWithIDCreateOnly materializes a deterministic imported scenario
// without permitting a concurrent replica or client to be overwritten.
func (tr *TestRunner) StoreScenarioWithIDCreateOnly(id string, req CreateScenarioRequest) (*StoredScenario, error) {
	tr.scenarioMutationMu.Lock()
	defer tr.scenarioMutationMu.Unlock()
	defer tr.flushContentReferenceFloors()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("scenario id is required")
	}
	return tr.storeScenarioLockedWithWriter(id, req, tr.createOnlyScenarioWriterLocked(id))
}

// createOnlyScenarioWriterLocked persists a new scenario and refuses an
// existing ID instead of overwriting it.
func (tr *TestRunner) createOnlyScenarioWriterLocked(id string) func(*storage.Scenario, []storage.ScenarioScript, []storage.ScenarioDataPoolBinding) error {
	return func(scenario *storage.Scenario, scripts []storage.ScenarioScript, bindings []storage.ScenarioDataPoolBinding) error {
		if store, ok := tr.scenarioStore.(conditionalScenarioPersistence); ok {
			return createScenarioAggregateIfAbsent(store, scenario, scripts, bindings)
		}
		if tr.scenarioStore != nil {
			return fmt.Errorf("durable scenario store does not support atomic create-only persistence")
		}
		if tr.scenarios[id] != nil {
			return errScenarioConcurrentChange
		}
		return nil
	}
}

// UpdateScenarioIfUnchanged applies a library synchronization update only when
// the durable scenario version observed during conflict detection is current.
func (tr *TestRunner) UpdateScenarioIfUnchanged(id string, req CreateScenarioRequest, expectedUpdatedAt time.Time) (*StoredScenario, error) {
	tr.scenarioMutationMu.Lock()
	defer tr.scenarioMutationMu.Unlock()
	defer tr.flushContentReferenceFloors()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = strings.TrimSpace(id)
	if id == "" || expectedUpdatedAt.IsZero() {
		return nil, fmt.Errorf("scenario id and expected updated_at are required")
	}
	return tr.storeScenarioLockedWithWriter(id, req, func(scenario *storage.Scenario, scripts []storage.ScenarioScript, bindings []storage.ScenarioDataPoolBinding) error {
		if store, ok := tr.scenarioStore.(conditionalScenarioPersistence); ok {
			return updateScenarioAggregateIfUnchanged(store, scenario, scripts, bindings, expectedUpdatedAt)
		}
		if tr.scenarioStore != nil {
			return fmt.Errorf("durable scenario store does not support conditional updates")
		}
		current := tr.scenarios[id]
		if current == nil || !current.UpdatedAt.Equal(expectedUpdatedAt) {
			return errScenarioConcurrentChange
		}
		return nil
	})
}

func (tr *TestRunner) DeleteScenarioIfUnchanged(id string, expectedUpdatedAt time.Time) (bool, error) {
	tr.scenarioMutationMu.Lock()
	defer tr.scenarioMutationMu.Unlock()
	defer tr.flushContentReferenceFloors()
	releaseProjectMutation := tr.acquireProjectTestMutation(tr.scenarioProjectIDForContentMutation(id))
	defer releaseProjectMutation()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = strings.TrimSpace(id)
	if id == "" || expectedUpdatedAt.IsZero() {
		return false, fmt.Errorf("scenario id and expected updated_at are required")
	}
	if store, ok := tr.scenarioStore.(conditionalScenarioDeletePersistence); ok {
		deleted, err := contentmutation.OutsideLock(&tr.mu, func() (bool, error) { return store.DeleteScenarioIfUnchanged(id, expectedUpdatedAt) })
		if err != nil || !deleted {
			return deleted, err
		}
	} else if tr.scenarioStore != nil {
		return false, fmt.Errorf("durable scenario store does not support conditional delete")
	} else {
		current := tr.scenarios[id]
		if current == nil || !current.UpdatedAt.Equal(expectedUpdatedAt) || len(current.Schedules) != 0 || current.ResultCount != 0 {
			return false, nil
		}
	}
	current := tr.scenarios[id]
	if current != nil {
		tr.removeRefKeyLocked(current.RefKey)
		tr.removeScenarioReadinessLocked(current)
	}
	delete(tr.scenarios, id)
	tr.contentRevision++
	releaseProjectMutation()
	tr.retireDeletedScenarioRuntimeSecretsLocked(current)
	return true, nil
}

// retireDeletedScenarioRuntimeSecretsLocked retires the governed runtime
// credentials a just-deleted scenario referenced and nothing else still uses.
// The caller holds tr.mu (released around the store calls) and has released
// the project's test mutation (the delete is already installed), which the
// retirement takes exclusively.
func (tr *TestRunner) retireDeletedScenarioRuntimeSecretsLocked(deleted *StoredScenario) {
	if deleted == nil {
		return
	}
	names := storedScenarioRuntimeSecretNames(deleted)
	if len(names) == 0 {
		return
	}
	_, _ = contentmutation.OutsideLock(&tr.mu, func() (struct{}, error) {
		tr.retireRuntimeOverrideSecretsFenced(deleted.ProjectID, names, "scenario", deleted.ID, systemTestCreationActor("controller:scenario-delete"), "scenario_deleted", nil)
		return struct{}{}, nil
	})
}

// scenarioCopySourceLocked returns the stored scenario a create names in
// source_scenario_id, whose rows the copy's masked credentials restore from.
// Every script of the copy must be in the source's project, so a copy never
// reads another project's credentials. The source's rows are read from
// durable storage when there is one: in HA this replica's cache can still
// hold a version whose credentials another replica has already replaced and
// retired, and restoring those references would point the copy at deleted
// values. The caller holds tr.mu.
func (tr *TestRunner) scenarioCopySourceLocked(req CreateScenarioRequest) (*StoredScenario, error) {
	id := strings.TrimSpace(req.SourceScenarioID)
	if id == "" {
		return nil, nil
	}
	source := tr.scenarios[id]
	if source == nil {
		return nil, fmt.Errorf("source_scenario_id %q: scenario not found", id)
	}
	projectID := normalizeProjectID(source.ProjectID)
	if strings.TrimSpace(req.ProjectID) != "" && normalizeProjectID(req.ProjectID) != projectID {
		return nil, fmt.Errorf("source_scenario_id %q: scenario not found in this project", id)
	}
	for _, group := range req.Groups {
		stored := tr.scripts[tr.resolveRefKeyLocked(group.ScriptID)]
		if stored == nil || normalizeProjectID(stored.ProjectID) != projectID {
			return nil, fmt.Errorf("source_scenario_id %q: scenario not found in this project", id)
		}
	}
	if tr.scenarioStore == nil {
		return source, nil
	}
	durable, scripts, err := tr.scenarioStore.GetScenario(source.ID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && durable == nil) {
		return nil, fmt.Errorf("source_scenario_id %q: scenario not found", id)
	}
	if err != nil {
		return nil, fmt.Errorf("source_scenario_id %q: read the source scenario: %w", id, err)
	}
	current := tr.buildStoredScenarioFromPartsLocked(durable, scripts, source.DataPools, source.Schedules)
	if current == nil || normalizeProjectID(current.ProjectID) != projectID {
		return nil, fmt.Errorf("source_scenario_id %q: scenario not found in this project", id)
	}
	return current, nil
}

// scenarioCopySourceRuntimeSecretNames returns the reserved names the source
// of a scenario copy holds now, read from durable storage when there is one.
// A source that is gone holds none. The caller must not hold tr.mu.
func (tr *TestRunner) scenarioCopySourceRuntimeSecretNames(scenarioStore scenarioPersistence, sourceID string) (map[string]struct{}, error) {
	names := map[string]struct{}{}
	if scenarioStore == nil {
		tr.mu.RLock()
		defer tr.mu.RUnlock()
		return storedScenarioRuntimeSecretNames(tr.scenarios[sourceID]), nil
	}
	durable, scripts, err := scenarioStore.GetScenario(sourceID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && durable == nil) {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	if err := reservedRuntimeSecretNamesIn(names, durable, scripts); err != nil {
		return nil, err
	}
	return names, nil
}

// scenarioRequestCarriesRedactionMasks reports whether any runtime row of a
// scenario save still holds the placeholder of a masked read (a redaction
// rule's replacement text is not one).
func scenarioRequestCarriesRedactionMasks(req CreateScenarioRequest) bool {
	rows := []*RuntimeSettingsOverride{req.RuntimeSettings}
	for _, group := range req.Groups {
		rows = append(rows, group.RuntimeSettings)
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		raw, err := json.Marshal(row)
		if err != nil || len(executionPlanRedactedPaths(raw)) > 0 {
			return true
		}
	}
	return false
}

// scenarioSaveProjectIDLocked is the project a scenario save stores in
// scenarios.project_id (data-model remediation WP4.2): an existing
// scenario's own, which never changes; else the request's project_id; else
// its scripts' project; else the default project, so a scenario saved with
// no scripts keeps the project it was created in. A script of another
// project is refused here, and again by the store inside the write's
// transaction (scenarioRequestedProjectIDTx). A script this replica has not
// cached is not judged here; when no cached script names the project, ""
// is returned and the store takes the scripts' project in the transaction.
func (tr *TestRunner) scenarioSaveProjectIDLocked(existing *StoredScenario, requested string, scripts []storage.ScenarioScript) (string, error) {
	requested = strings.TrimSpace(requested)
	projectID := ""
	switch {
	case existing != nil && strings.TrimSpace(existing.ProjectID) != "":
		projectID = normalizeProjectID(existing.ProjectID)
		if requested != "" && normalizeProjectID(requested) != projectID {
			return "", fmt.Errorf("scenario project_id cannot change from %q to %q", projectID, normalizeProjectID(requested))
		}
	case requested != "":
		projectID = normalizeProjectID(requested)
	default:
		uncached := false
		for _, script := range scripts {
			stored := tr.scripts[script.ScriptID]
			if stored == nil {
				uncached = true
				continue
			}
			candidate := normalizeProjectID(stored.ProjectID)
			if projectID != "" && candidate != projectID {
				return "", fmt.Errorf("scenario scripts span multiple projects")
			}
			projectID = candidate
		}
		if projectID == "" && uncached {
			// No cached script says which project: the store resolves it
			// from the scripts inside the write's transaction.
			return "", nil
		}
		projectID = normalizeProjectID(projectID)
	}
	for _, script := range scripts {
		if stored := tr.scripts[script.ScriptID]; stored != nil && normalizeProjectID(stored.ProjectID) != projectID {
			return "", fmt.Errorf("scenario script %q belongs to project %q, not the scenario's project %q", script.ScriptID, normalizeProjectID(stored.ProjectID), projectID)
		}
	}
	return projectID, nil
}

func (tr *TestRunner) storeScenarioLockedWithWriter(id string, req CreateScenarioRequest, writer func(*storage.Scenario, []storage.ScenarioScript, []storage.ScenarioDataPoolBinding) error) (*StoredScenario, error) {
	return tr.storeScenarioLockedWithSources(id, req, nil, writer)
}

// scenarioSourceBinder replaces the private build snapshot's cached group
// sources with durable ones before compilation, so validation runs against
// exactly the source revisions the final write claims. It runs with tr.mu
// released and must touch only the snapshot it is given.
type scenarioSourceBinder func(snapshot *TestRunner, groups []CreateGroupEntry) error

func (tr *TestRunner) storeScenarioLockedWithSources(id string, req CreateScenarioRequest, bind scenarioSourceBinder, writer func(*storage.Scenario, []storage.ScenarioScript, []storage.ScenarioDataPoolBinding) error) (*StoredScenario, error) {
	// Scenario data bindings are retired; every caller strips or refuses them
	// first, and this backstop keeps any other path from storing one.
	if len(req.DataPools) > 0 {
		return nil, errScenarioDataBindingsRetired
	}
	if strings.TrimSpace(req.Name) == "" {
		return nil, fmt.Errorf("scenario name is required")
	}
	if req.TerminationMode != dsl.TerminationIterations && strings.TrimSpace(req.Duration) == "" {
		return nil, fmt.Errorf("scenario duration is required")
	}
	// Reconcile masked runtime secrets against the prior stored scenario before any
	// downstream use (compile, review, persist), so an echoed [REDACTED] never
	// clobbers a stored Env secret and never reaches the engine. Keyed by stable
	// group identity, not array index (reorder-safe).
	existing := tr.scenarios[id]
	if existing != nil {
		if err := tr.projectDeletionErrorLocked(existing.ProjectID); err != nil {
			return nil, err
		}
	}
	// A sentinel with no saved value to keep (a copied scenario, a renamed
	// group or key, a replaced script) is refused rather than stored as an
	// empty credential.
	prior := existing
	if prior == nil {
		// The source matters only to restore a copy's masked credentials;
		// a copy that carries none saves without it.
		source, err := tr.scenarioCopySourceLocked(req)
		if err != nil && scenarioRequestCarriesRedactionMasks(req) {
			return nil, err
		}
		prior = source
	}
	if req.clientAuthoredRuntime {
		if err := rejectAuthoredReservedScenarioRuntimeReferences(&req, prior); err != nil {
			return nil, err
		}
	}
	if err := reconcileScenarioRequestRuntimeSecrets(&req, prior); err != nil {
		return nil, err
	}
	if req.clientAuthoredRuntime {
		// A browser group ignores the HTTP replay's proxy, TLS, credentials
		// and timeouts: a client may not write a new one there. Values the
		// saved scenario (or the copied one) already holds keep loading,
		// whichever of its rows holds them: a group keeps its row when its
		// script is swapped or it is renamed, so no group identity is needed.
		held := storedScenarioRuntimeRows(prior)
		if err := tr.rejectBrowserInertGroupHTTPWritesLocked(req.Groups, func(int) []*RuntimeSettingsOverride {
			return held
		}); err != nil {
			return nil, err
		}
	}
	keptRootRuntime, keptGroupRuntime := unreadableRuntimeRowsToKeep(req, prior)
	// A row sent back exactly as the read returned it (its unknown path's
	// values already dropped by decoding) is the stored row unchanged: it
	// is kept as stored, as when the save sends none, instead of being
	// refused for the path this build does not know. An edited row is
	// still checked, and refused for that path.
	if len(keptRootRuntime) > 0 && req.RuntimeSettings != nil && runtimeSettingsDecodeTo(keptRootRuntime, req.RuntimeSettings) {
		req.RuntimeSettings = nil
	}
	for index := range req.Groups {
		if index < len(keptGroupRuntime) && len(keptGroupRuntime[index]) > 0 && req.Groups[index].RuntimeSettings != nil && runtimeSettingsDecodeTo(keptGroupRuntime[index], req.Groups[index].RuntimeSettings) {
			req.Groups[index].RuntimeSettings = nil
		}
	}
	heldRuntimeRows := storedScenarioRuntimeRows(prior)
	strippedRoot, err := stripManagedHARArtifactDirOverride(req.RuntimeSettings, heldRuntimeRows)
	if err != nil {
		return nil, fmt.Errorf("scenario runtime_settings: %w", err)
	}
	req.RuntimeSettings = strippedRoot
	for i := range req.Groups {
		stripped, stripErr := stripManagedHARArtifactDirOverride(req.Groups[i].RuntimeSettings, heldRuntimeRows)
		if stripErr != nil {
			return nil, fmt.Errorf("group[%d] runtime_settings: %w", i, stripErr)
		}
		req.Groups[i].RuntimeSettings = stripped
	}
	// The governed store is create-only and a stored credential's name is
	// fixed, so an update seals each typed value under a name minted for this
	// save; the values the update stops referencing are retired after commit.
	sealScope := id
	priorRuntimeSecretNames := map[string]struct{}(nil)
	if existing != nil {
		sealScope = id + ":save:" + uuid.New().String()
		priorRuntimeSecretNames = storedScenarioRuntimeSecretNames(existing)
	}
	protectedRoot, rootValues, _, err := protectScenarioUpdateRuntimeOverrideSecrets(id, sealScope, -1, req.RuntimeSettings)
	if err != nil {
		return nil, runtimeProtectError("scenario runtime_settings", "protect scenario runtime credentials", err)
	}
	runtimeSecretValues := cloneRuntimeSecretValues(rootValues)
	clearRuntimeValues := func(values map[string]string) {
		for name := range values {
			values[name] = ""
			delete(values, name)
		}
	}
	clearRuntimeValues(rootValues)
	defer clearRuntimeValues(runtimeSecretValues)
	req.RuntimeSettings = protectedRoot
	for i := range req.Groups {
		protected, values, _, protectErr := protectScenarioUpdateRuntimeOverrideSecrets(id, sealScope, i, req.Groups[i].RuntimeSettings)
		if protectErr != nil {
			clearRuntimeValues(values)
			return nil, runtimeProtectError(fmt.Sprintf("scenario group[%d] runtime_settings", i), fmt.Sprintf("protect scenario group[%d] runtime credentials", i), protectErr)
		}
		if runtimeSecretValues == nil && len(values) > 0 {
			runtimeSecretValues = make(map[string]string, len(values))
		}
		for name, value := range values {
			if prior, exists := runtimeSecretValues[name]; exists && prior != value {
				clearRuntimeValues(values)
				return nil, fmt.Errorf("runtime credential projection conflict for %s", name)
			}
			runtimeSecretValues[name] = value
		}
		clearRuntimeValues(values)
		req.Groups[i].RuntimeSettings = protected
	}
	if _, err := validateScenarioRequest(CreateTestRequest{
		TerminationMode: req.TerminationMode,
		ScenarioMode:    req.ScenarioMode,
		Duration:        req.Duration,
		StartDelay:      req.StartDelay,
		Assignment:      req.Assignment,
		GoalConfig:      req.GoalConfig,
		Groups:          req.Groups,
	}); err != nil {
		return nil, err
	}
	groups, err := normalizeCreateTestGroups(CreateTestRequest{Groups: req.Groups})
	if err != nil {
		return nil, err
	}
	jointEvidence, err := normalizeJointEvidence(req.JointEvidence)
	if err != nil {
		return nil, err
	}
	if err := validateTrafficProfile(req.TrafficProfile, groups, req.Duration, req.ScenarioMode, req.GoalConfig); err != nil {
		return nil, err
	}
	effectiveShapeID := ""
	if req.WorkloadShapeID != nil {
		effectiveShapeID = strings.TrimSpace(*req.WorkloadShapeID)
	} else if existing != nil {
		effectiveShapeID = existing.WorkloadShapeID
	}
	if err := validateTrafficProfileForWorkloadShape(effectiveShapeID, req.TrafficProfile, groups); err != nil {
		return nil, err
	}
	for index := range groups {
		groups[index].runtimeSecretScope = id
		groups[index].deferParameterOverrides = true
		normalizedOverrides, err := normalizeParameterOverrides(fmt.Sprintf("group[%d]", index), groups[index].ParameterOverrides)
		if err != nil {
			return nil, err
		}
		groups[index].ParameterOverrides = normalizedOverrides
		if stored := tr.scripts[tr.resolveRefKeyLocked(groups[index].ScriptID)]; stored != nil && stored.Script != nil && stored.Script.Config.JMeter != nil && stored.Script.Config.JMeter.Profile == dsl.JMeterMessagingProfile {
			groups[index].preserveJMeterDraft = true
		}
		groups[index].iterationCompletion = req.TerminationMode == dsl.TerminationIterations
	}
	buildRequest := CreateTestRequest{
		Groups:          groups,
		RuntimeSettings: req.RuntimeSettings,
		TerminationMode: req.TerminationMode,
		ScenarioMode:    normalizeScenarioMode(req.ScenarioMode),
	}
	buildSnapshot, preparedBuildRequest, buildFence := tr.managedTestBuildSnapshotLocked(buildRequest)
	quotaScripts := make([]storage.ScenarioScript, 0, len(groups))
	for _, group := range groups {
		quotaScripts = append(quotaScripts, storage.ScenarioScript{ScriptID: tr.resolveRefKeyLocked(group.ScriptID)})
	}
	quotaProjectID, err := tr.scenarioSaveProjectIDLocked(existing, req.ProjectID, quotaScripts)
	if err != nil {
		return nil, err
	}
	quotaPoolID := generatorAssignmentPoolID(req.Assignment)
	projectStore := tr.projectStore
	tr.mu.Unlock()
	projectQuotas := compileProjectQuotas(projectStore, quotaProjectID, quotaPoolID)
	var testGroups []TestGroup
	var engineGroups []engine.GroupConfig
	if bind != nil {
		err = bind(buildSnapshot, preparedBuildRequest.Groups)
	}
	if err == nil {
		testGroups, engineGroups, _, err = buildSnapshot.compileManagedTestGroupsForModeWithDataSourcesLocked(
			preparedBuildRequest.Groups,
			preparedBuildRequest.RuntimeSettings,
			nil,
			preparedBuildRequest.ScenarioMode,
			projectQuotas...,
		)
	}
	var overrideErr error
	if err == nil {
		aliases := dataBindingAliases(req.DataPools)
		for i := range groups {
			if len(groups[i].ParameterOverrides) == 0 {
				continue
			}
			stored := buildSnapshot.scripts[buildSnapshot.resolveRefKeyLocked(groups[i].ScriptID)]
			if stored != nil && stored.Script != nil {
				groupName := groups[i].Name
				if i < len(testGroups) && testGroups[i].Name != "" {
					groupName = testGroups[i].Name
				}
				if _, vErr := validateGroupParameterOverridesForSave(i, groupName, stored.Script, groups[i].ParameterOverrides, aliases); vErr != nil {
					overrideErr = scenarioOverrideDataSourceHint(vErr)
					break
				}
			}
		}
	}
	tr.mu.Lock()
	if err != nil {
		return nil, err
	}
	if overrideErr != nil {
		return nil, overrideErr
	}
	if err := validateTrafficProfileCompiledGroups(req.TrafficProfile, testGroups); err != nil {
		return nil, err
	}
	if err := validateJointEvidenceCategories(jointEvidence, testGroups); err != nil {
		return nil, err
	}
	scenarioDuration, err := parseTerminationDuration(req.Duration, req.TerminationMode)
	if err != nil {
		return nil, fmt.Errorf("invalid duration: %w", err)
	}
	if err := validateIterationEngineGroups(req.TerminationMode, engineGroups); err != nil {
		return nil, err
	}
	for index, group := range engineGroups {
		if req.TerminationMode != dsl.TerminationIterations && group.StartOffset > scenarioDuration {
			return nil, fmt.Errorf("group[%d]: start_offset %s begins after the %s scenario deadline", index, group.StartOffset, scenarioDuration)
		}
	}
	if tr.contentRevision != buildFence.contentRevision {
		return nil, errScenarioConcurrentChange
	}
	if runtimeSettingsReview := buildRuntimeSettingsScenarioReview(testGroups, engineGroups); runtimeSettingsReview != nil && runtimeSettingsReview.Status == "blocked" {
		return nil, fmt.Errorf("runtime settings blocked: %s", runtimeSettingsReview.Summary)
	}
	// Scenarios are stored at microseconds, and the cached copy's CreatedAt
	// must equal the stored one.
	now := time.Now().UTC().Truncate(time.Microsecond)
	createdAt := now
	refKey := ""
	if existing != nil && !existing.CreatedAt.IsZero() {
		createdAt = existing.CreatedAt
	}
	if existing != nil {
		refKey = existing.RefKey
	}
	workloadShapeID := ""
	if req.WorkloadShapeID != nil {
		workloadShapeID = strings.TrimSpace(*req.WorkloadShapeID)
	} else if existing != nil {
		workloadShapeID = existing.WorkloadShapeID
	}
	if refKey == "" {
		tr.mu.Unlock()
		sequence, err := tr.nextScenarioSeqOutsideRunnerLock()
		tr.mu.Lock()
		if err != nil {
			return nil, fmt.Errorf("allocate scenario reference key: %w", err)
		}
		refKey = refkey.Scenario(tr.envCode, sequence)
	}
	scenario := &storage.Scenario{
		ID:               id,
		RefKey:           refKey,
		Name:             req.Name,
		WorkloadShapeID:  workloadShapeID,
		Duration:         req.Duration,
		StartDelay:       req.StartDelay,
		TerminationMode:  req.TerminationMode,
		ScenarioMode:     normalizeScenarioMode(req.ScenarioMode),
		ScriptShakeout:   req.ScriptShakeout,
		ResourceBaseline: req.ResourceBaseline,
		Assignment:       generatorAssignmentForStorage(req.Assignment),
		GoalConfig:       goalConfigForStorage(req.GoalConfig),
		TrafficProfile:   trafficProfileForStorage(req.TrafficProfile),
		RuntimeSettings:  storedRuntimeSettingsForRewrite(req.RuntimeSettings, keptRootRuntime),
		JointEvidence:    jointEvidenceForStorage(jointEvidence),
		CreatedAt:        createdAt,
		UpdatedAt:        now,
	}
	scripts := make([]storage.ScenarioScript, 0, len(groups))
	for i, group := range groups {
		var keptRuntime json.RawMessage
		if i < len(keptGroupRuntime) {
			keptRuntime = keptGroupRuntime[i]
		}
		// compileManagedTestGroupsLocked validated and normalized the role
		// (e.g. the "canary" alias), so persist the normalized value.
		scripts = append(scripts, storage.ScenarioScript{
			ScenarioID:                   id,
			Order:                        i,
			Name:                         group.Name,
			ScriptID:                     tr.resolveRefKeyLocked(group.ScriptID),
			Role:                         testGroups[i].Role,
			VUsers:                       group.VUsers,
			RampUp:                       group.RampUp,
			RampDown:                     group.RampDown,
			StartOffset:                  group.StartOffset,
			Stages:                       cloneLoadStages(group.Stages),
			Iterations:                   group.Iterations,
			Initialization:               group.InitStrategy,
			RuntimeSettings:              storedRuntimeSettingsForRewrite(group.RuntimeSettings, keptRuntime),
			Assignment:                   generatorAssignmentForStorage(group.Assignment),
			TransactionResponseTimeSLAMs: cloneFloat64Ptr(group.TransactionResponseTimeSLAMs),
			ParameterOverrides:           dsl.CloneParameterPatches(group.ParameterOverrides),
		})
	}
	projectID, err := tr.scenarioSaveProjectIDLocked(existing, req.ProjectID, scripts)
	if err != nil {
		return nil, err
	}
	scenario.ProjectID = projectID
	if err := tr.projectDeletionErrorLocked(projectID); err != nil {
		return nil, err
	}
	dataPools, err := normalizeScenarioDataPoolBindings(id, req.DataPools)
	if err != nil {
		return nil, err
	}
	bindingChecks := tr.scenarioBindingChecksLocked(groups, testGroups)
	poolStore := tr.dataPoolStore
	tr.mu.Unlock()
	poolProjectErr := validateDataPoolProjects(poolStore, projectID, dataPools)
	poolArchiveErr := validateDataPoolsNotArchived(poolStore, dataPools)
	var bindingReplaceErr error
	if poolProjectErr == nil {
		for _, check := range bindingChecks {
			if check.script == nil {
				continue
			}
			patched, _ := dsl.ApplyParameterPatches(check.script.Parameters, check.overrides)
			if _, replaceErr := checkScenarioBindingReplacement(poolStore, projectID, check.name, check.script, patched, dataPools); replaceErr != nil {
				bindingReplaceErr = fmt.Errorf("group %q: %w", check.name, replaceErr)
				break
			}
		}
	}
	var livePolicyErr error
	if hasLiveDataPools(dataPools) {
		livePolicyErr = tr.validateLiveTablePolicy(projectID)
	}
	// The scenario's chosen telemetry acceptance policy must be one of its
	// own project's live, valid policies when it is saved (TEL-B); each run
	// created from it is checked again at creation and pinned at Start.
	// A save that keeps the scenario's current choice (an unrelated edit, a
	// library import update, a rollback) is not judged again: a choice
	// deleted since is refused by every run that inherits it, and restoring a
	// scenario must not depend on a policy read.
	telemetryPolicyID, telemetryPolicyErr := normalizeTelemetryPolicyChoice(req.TelemetryAcceptancePolicyID), error(nil)
	if existing == nil || telemetryPolicyID != existing.TelemetryAcceptancePolicyID || normalizeProjectID(existing.ProjectID) != normalizeProjectID(projectID) {
		telemetryPolicyID, telemetryPolicyErr = tr.validateRunTelemetryAcceptancePolicy(projectID, req.TelemetryAcceptancePolicyID)
	}
	// The chosen telemetry budget policy is judged the same way, and only
	// when the save changes it or the scenario's project.
	telemetryBudgetPolicyID, telemetryBudgetPolicyErr := normalizeTelemetryPolicyChoice(req.TelemetryBudgetPolicyID), error(nil)
	if existing == nil || telemetryBudgetPolicyID != existing.TelemetryBudgetPolicyID || normalizeProjectID(existing.ProjectID) != normalizeProjectID(projectID) {
		telemetryBudgetPolicyID, telemetryBudgetPolicyErr = tr.validateRunTelemetryBudgetPolicy(projectID, req.TelemetryBudgetPolicyID)
	}
	tr.mu.Lock()
	if poolProjectErr != nil {
		return nil, poolProjectErr
	}
	if bindingReplaceErr != nil {
		return nil, bindingReplaceErr
	}
	if telemetryPolicyErr != nil {
		return nil, telemetryPolicyErr
	}
	if telemetryBudgetPolicyErr != nil {
		return nil, telemetryBudgetPolicyErr
	}
	scenario.TelemetryAcceptancePolicyID = telemetryPolicyID
	scenario.TelemetryBudgetPolicyID = telemetryBudgetPolicyID
	if poolArchiveErr != nil {
		return nil, poolArchiveErr
	}
	if livePolicyErr != nil {
		return nil, livePolicyErr
	}
	if err := tr.projectDeletionErrorLocked(projectID); err != nil {
		return nil, err
	}
	tr.mu.Unlock()
	releaseProjectMutation := tr.acquireProjectTestMutation(projectID)
	tr.mu.Lock()
	defer releaseProjectMutation()
	if err := tr.projectDeletionErrorLocked(projectID); err != nil {
		return nil, err
	}
	actor := req.creationActor
	if strings.TrimSpace(actor.Type) == "" && strings.TrimSpace(actor.Subject) == "" {
		actor = systemTestCreationActor("controller:scenario-store")
	}
	credentialGroups := []TestGroup(nil)
	if len(runtimeSecretValues) > 0 {
		credentialGroups = []TestGroup{{runtimeSecretValues: runtimeSecretValues}}
	}
	commitFingerprint := scenarioRuntimeCommitFingerprint(scenario, scripts)
	scenarioStore := tr.scenarioStore
	tr.mu.Unlock()
	var copyResolved map[string]struct{}
	if existing == nil && prior != nil {
		// The copy's restored references that resolve now, after it read its
		// source: one of them gone after the commit was retired meanwhile.
		copyResolved = tr.resolvingScenarioCopyRuntimeSecrets(projectID, runtimeSecretValues, scenario, scripts)
	}
	runtimeSecretAttempt, persistErr := tr.persistRuntimeOverrideSecretValuesForResource(
		projectID, id, commitFingerprint, refKey, credentialGroups, actor,
		runtimeSecretProvisioningOptions{ResourceType: "scenario", CommitFingerprint: commitFingerprint},
	)
	if persistErr == nil {
		rollbackProvisioning := func(commitErr error) error {
			if errors.Is(commitErr, storage.ErrScenarioAuthoringOutcomeUnknown) {
				// The scenario may have committed. Its commit fingerprint is the
				// evidence recovery uses to keep or roll back the credentials, so
				// the attempt is left to recovery instead of being undone here.
				if runtimeSecretAttempt.ID != "" {
					tr.scheduleRuntimeOverrideSecretAttempt(runtimeSecretAttempt.ID, runtimeSecretAttempt.LeaseExpiresAt)
				}
				return commitErr
			}
			rollbackErr := tr.rollbackRuntimeOverrideSecretAttempt(projectID, id, runtimeSecretAttempt, "scenario_persistence_failed")
			return errors.Join(commitErr, rollbackErr)
		}
		if writer != nil {
			if commitErr := writer(scenario, scripts, dataPools); commitErr != nil {
				persistErr = rollbackProvisioning(commitErr)
			}
		} else if scenarioStore != nil {
			if atomicStore, ok := scenarioStore.(atomicScenarioPersistence); ok {
				if commitErr := atomicStore.SaveScenarioWithDataPoolBindings(scenario, scripts, dataPools); commitErr != nil {
					persistErr = rollbackProvisioning(commitErr)
				}
			} else if commitErr := scenarioStore.SaveScenario(scenario, scripts); commitErr != nil {
				persistErr = rollbackProvisioning(commitErr)
			} else if commitErr := scenarioStore.SaveScenarioDataPoolBindings(id, dataPools); commitErr != nil {
				persistErr = rollbackProvisioning(commitErr)
			}
		}
	}
	if persistErr == nil && existing == nil && prior != nil {
		// A copy restored the source's stored references. Another controller
		// may have retired one between the source read and this commit; the
		// retirement reads references again after deleting, so a copy that
		// finds its value gone now is the one it could not see. The copy is
		// removed and refused for a retry.
		sourceID := prior.ID
		sourceHolds := func() (map[string]struct{}, error) {
			return tr.scenarioCopySourceRuntimeSecretNames(scenarioStore, sourceID)
		}
		if missing := tr.missingScenarioCopyRuntimeSecrets(projectID, runtimeSecretValues, copyResolved, sourceHolds, scenario, scripts); len(missing) > 0 {
			slog.Warn("scenario copy references retired credentials; the copy is removed", "scenario_id", id, "source_scenario_id", prior.ID, "secrets", strings.Join(missing, ","))
			persistErr = tr.removeRefusedScenarioCopy(id, scenario.UpdatedAt, projectID, runtimeSecretAttempt)
		}
	}
	cleanupErr := error(nil)
	var superseded, committed map[string]struct{}
	if persistErr == nil {
		cleanupErr = tr.completeRuntimeOverrideSecretAttempt(runtimeSecretAttempt)
		if len(priorRuntimeSecretNames) > 0 {
			committed = map[string]struct{}{}
			if err := reservedRuntimeSecretNamesIn(committed, scenario, scripts); err == nil {
				superseded = map[string]struct{}{}
				for name := range priorRuntimeSecretNames {
					if _, still := committed[name]; !still {
						superseded[name] = struct{}{}
					}
				}
			}
		}
	}
	tr.mu.Lock()
	if persistErr != nil {
		return nil, persistErr
	}
	if cleanupErr != nil {
		// The scenario fingerprint is durable commit evidence. Recovery retains
		// the governed values and removes only the value-free journal.
		slog.Warn("scenario runtime credential provisioning journal cleanup deferred", "scenario_id", id, "error", cleanupErr)
		tr.scheduleRuntimeOverrideSecretAttempt(runtimeSecretAttempt.ID, runtimeSecretAttempt.LeaseExpiresAt)
	}
	schedules := []*storage.ScenarioSchedule(nil)
	if current := tr.scenarios[id]; current != nil {
		for _, schedule := range current.Schedules {
			schedules = append(schedules, cloneScenarioSchedule(schedule))
		}
	}
	stored := tr.buildStoredScenarioFromPartsLocked(scenario, scripts, dataPools, schedules)
	tr.scenarios[id] = stored
	tr.contentRevision++
	tr.indexRefKeyLocked(stored.RefKey, stored.ID)
	if len(superseded) > 0 {
		// The save is installed: release the shared gate so the retirement
		// can hold it exclusively against runs being created meanwhile.
		releaseProjectMutation()
		_, _ = contentmutation.OutsideLock(&tr.mu, func() (struct{}, error) {
			tr.retireRuntimeOverrideSecretsFenced(projectID, superseded, "scenario", id, actor, "scenario_updated", committed)
			return struct{}{}, nil
		})
	}
	return stored, nil
}

// unreadableRuntimeRowsToKeep returns, for a scenario write, the stored rows
// this build cannot use (undecodable, or naming an override path it does not
// know) that the write keeps as stored where it sends
// no row of its own: a write built from the stored scenario (a library import
// rollback) carries them, and a client's save or copy keeps the prior
// scenario's row of the same group (matched as credentials are). A row the
// write does send, even an empty object, replaces the stored one; that is how
// the row is repaired.
func unreadableRuntimeRowsToKeep(req CreateScenarioRequest, prior *StoredScenario) (json.RawMessage, []json.RawMessage) {
	root := req.unreadableRuntimeSettings
	if len(root) == 0 && req.clientAuthoredRuntime && prior != nil {
		root = prior.unreadableRuntimeSettings
	}
	groups := make([]json.RawMessage, len(req.Groups))
	for index, group := range req.Groups {
		groups[index] = group.unreadableRuntimeSettings
		if len(groups[index]) == 0 && req.clientAuthoredRuntime {
			if ref := existingGroupRef(prior, req.Groups, index); ref != nil {
				groups[index] = ref.unreadableRuntimeSettings
			}
		}
	}
	return root, groups
}

// scenarioRuntimeCommitFingerprint identifies the scenario content a runtime
// credential attempt committed with. Recovery recomputes it from storage,
// where settings decode into maps, so the value is canonicalized through
// generic JSON first: typed settings and their decoded form hash alike.
func scenarioRuntimeCommitFingerprint(scenario *storage.Scenario, scripts []storage.ScenarioScript) string {
	if scenario == nil {
		return ""
	}
	// Both dialects store a group's SLA as an 8-byte float (PostgreSQL
	// DOUBLE PRECISION since WP3.6), so recovery reads back the exact value
	// and the scripts hash as they are.
	return hashCanonical(canonicalJSONValue(struct {
		ID               string
		RefKey           string
		Name             string
		WorkloadShapeID  string
		Duration         string
		StartDelay       string
		ScenarioMode     string
		TerminationMode  string
		ScriptShakeout   bool
		ResourceBaseline bool
		Assignment       any
		GoalConfig       any
		TrafficProfile   any
		RuntimeSettings  any
		JointEvidence    any    `json:",omitempty"`
		TelemetryPolicy  string `json:",omitempty"`
		TelemetryBudget  string `json:",omitempty"`
		Scripts          []storage.ScenarioScript
	}{
		ID:               scenario.ID,
		RefKey:           scenario.RefKey,
		Name:             scenario.Name,
		WorkloadShapeID:  scenario.WorkloadShapeID,
		Duration:         scenario.Duration,
		StartDelay:       scenario.StartDelay,
		TerminationMode:  scenario.TerminationMode,
		ScenarioMode:     scenario.ScenarioMode,
		ScriptShakeout:   scenario.ScriptShakeout,
		ResourceBaseline: scenario.ResourceBaseline,
		Assignment:       scenario.Assignment,
		GoalConfig:       scenario.GoalConfig,
		TrafficProfile:   scenario.TrafficProfile,
		RuntimeSettings:  scenario.RuntimeSettings,
		JointEvidence:    scenario.JointEvidence,
		TelemetryPolicy:  scenario.TelemetryAcceptancePolicyID,
		TelemetryBudget:  scenario.TelemetryBudgetPolicyID,
		Scripts:          scripts,
	}))
}

func normalizeScenarioDataPoolBindings(scenarioID string, bindings []storage.ScenarioDataPoolBinding) ([]storage.ScenarioDataPoolBinding, error) {
	out, err := normalizeDataPoolBindingIntent(bindings)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for index := range out {
		binding := &out[index]
		binding.ScenarioID = scenarioID
		binding.ID = strings.TrimSpace(binding.ID)
		if binding.ID == "" {
			binding.ID = uuid.New().String()
		}
		if binding.CreatedAt.IsZero() {
			binding.CreatedAt = now
		}
		binding.UpdatedAt = now
	}
	return out, nil
}

// normalizeDataPoolBindingIntent canonicalizes the executable portion of data
// pool bindings without rewriting persistence-only identity/audit metadata. It
// is shared by scenario authoring and test materialization so direct, scenario,
// revision, and execution-plan requests all observe one contract.
func normalizeDataPoolBindingIntent(bindings []storage.ScenarioDataPoolBinding) ([]storage.ScenarioDataPoolBinding, error) {
	return normalizeDataPoolBindingIntentWithLegacy(bindings, false)
}

// normalizeLegacyDataPoolBindingIntent preserves compatibility for trusted,
// already-persisted scenario/run/plan snapshots authored before access-mode
// enforcement. Those modes historically executed as read-only in-memory CSV
// snapshots, so canonicalizing them to read_only preserves actual behavior
// without pretending durable consume/write semantics exist.
func normalizeLegacyDataPoolBindingIntent(bindings []storage.ScenarioDataPoolBinding) ([]storage.ScenarioDataPoolBinding, error) {
	return normalizeDataPoolBindingIntentWithLegacy(bindings, true)
}

func normalizeDataPoolBindingIntentWithLegacy(bindings []storage.ScenarioDataPoolBinding, allowLegacyModes bool) ([]storage.ScenarioDataPoolBinding, error) {
	if bindings == nil {
		return nil, nil
	}
	out := make([]storage.ScenarioDataPoolBinding, len(bindings))
	seenAliases := make(map[string]struct{}, len(bindings))
	liveCount := 0
	for index, original := range bindings {
		binding := original
		binding.PoolID = strings.TrimSpace(binding.PoolID)
		binding.Scope = strings.TrimSpace(binding.Scope)
		binding.ProjectTableID = strings.TrimSpace(binding.ProjectTableID)
		if binding.Scope != "" && binding.Scope != "run" && binding.Scope != "project" {
			return nil, fmt.Errorf("unsupported data binding scope")
		}
		if binding.Scope != "project" && binding.ProjectTableID != "" {
			return nil, fmt.Errorf("project_table_id requires project scope")
		}
		if binding.Scope == "project" && binding.AccessMode != "live" {
			return nil, fmt.Errorf("project scope requires live access")
		}
		binding.Alias = strings.TrimSpace(binding.Alias)
		binding.AccessMode = strings.TrimSpace(binding.AccessMode)
		binding.SelectionStrategy = strings.TrimSpace(binding.SelectionStrategy)
		if binding.Alias == "" {
			return nil, fmt.Errorf("data pool binding alias is required")
		}
		aliasKey := strings.ToLower(binding.Alias)
		if _, duplicate := seenAliases[aliasKey]; duplicate {
			return nil, fmt.Errorf("duplicate data pool binding alias %q", binding.Alias)
		}
		seenAliases[aliasKey] = struct{}{}

		if binding.AccessMode == "" {
			binding.AccessMode = "read_only"
		}
		switch binding.AccessMode {
		case "read_only":
		case "live":
			liveCount++
			if liveCount > maxLiveTablesPerRun {
				return nil, fmt.Errorf("at most %d live tables are supported per run", maxLiveTablesPerRun)
			}
			var err error
			binding, err = normalizeLiveTableBinding(binding)
			if err != nil {
				return nil, err
			}
			out[index] = binding
			continue
		case "read_write", "consume":
			if allowLegacyModes {
				binding.AccessMode = "read_only"
			} else {
				return nil, fmt.Errorf("unsupported data pool access mode %q for binding %q; use \"read_only\" or \"live\"", binding.AccessMode, binding.Alias)
			}
		default:
			return nil, fmt.Errorf("unsupported data pool access mode %q for binding %q; use \"read_only\" or \"live\"", binding.AccessMode, binding.Alias)
		}
		if binding.PoolID == "" {
			return nil, fmt.Errorf("data pool id is required")
		}
		if binding.LiveOptions != nil {
			return nil, fmt.Errorf("live_options require access_mode live")
		}
		if binding.SelectionStrategy == "" {
			binding.SelectionStrategy = "sequential"
		}
		switch binding.SelectionStrategy {
		case "sequential", "random", "unique", "pop":
		default:
			return nil, fmt.Errorf("unsupported data pool selection strategy %q", binding.SelectionStrategy)
		}
		out[index] = binding
	}
	return out, nil
}

func (tr *TestRunner) GetScenario(id string) (*StoredScenario, bool) {
	tr.refreshScenariosForHARead()
	tr.mu.RLock()
	id = tr.resolveRefKeyLocked(id)
	scenario, ok := tr.scenarios[id]
	if !ok {
		tr.mu.RUnlock()
		return nil, false
	}
	snapshot := tr.enrichScenarioSummaryLocked(scenario)
	tr.mu.RUnlock()
	return tr.publishedScenarioSnapshot(snapshot)
}

// getScenarioForMutation deliberately preserves the cached updated_at value.
// The aggregate CAS in UpdateScenario must observe and reject an HA write that
// raced this replica's snapshot; public read revalidation would otherwise turn
// that stale-but-real scenario into a misleading 404 before the CAS can return
// its 409. Pending direct-import assets remain hidden.
func (tr *TestRunner) getScenarioForMutation(id string) (*StoredScenario, bool) {
	if tr == nil {
		return nil, false
	}
	tr.mu.RLock()
	id = tr.resolveRefKeyLocked(id)
	snapshot := cloneStoredScenarioForReadLocked(tr.scenarios[id])
	tr.mu.RUnlock()
	if snapshot == nil {
		return nil, false
	}
	if tr.importPublicationConfigured() && !tr.importAssetPublished("scenario", snapshot.ID) {
		return nil, false
	}
	return snapshot, true
}

func (tr *TestRunner) refreshScenariosForHARead(force ...bool) {
	if tr == nil || tr.leadership == nil {
		return
	}
	tr.haScenarioRefreshMu.Lock()
	defer tr.haScenarioRefreshMu.Unlock()
	// A forced refresh skips the 250 ms window, not the content check: it
	// always asks the database whether anything the scenario cache is built
	// from changed, and reloads only when it did.
	forceRefresh := len(force) > 0 && force[0]
	if !forceRefresh && !tr.haScenarioRefreshAt.IsZero() && time.Since(tr.haScenarioRefreshAt) < 250*time.Millisecond {
		return
	}
	scenarioGeneration := tr.haScenarioContent.begin()
	scriptGeneration := tr.haScriptContent.begin()
	token, schedulerToken, versioned, err := tr.scenarioContentToken()
	if err != nil {
		slog.Warn("failed to check scenario content version for HA read", "error", err)
		return
	}
	if versioned && tr.haScenarioContent.current(token) {
		tr.haScenarioRefreshAt = time.Now()
		return
	}
	scriptsApplied, err := tr.reloadStoredScriptsApplied()
	if err != nil {
		slog.Warn("failed to refresh scripts for HA scenario read", "error", err)
		return
	}
	scenariosApplied, err := tr.reloadStoredScenariosApplied()
	if err != nil {
		slog.Warn("failed to refresh scenarios for HA read", "error", err)
		return
	}
	if versioned {
		// Scenario rows embed script names, so the scenario cache counts as
		// rebuilt only when both snapshots were installed. The script cache
		// stands on its own and can record its half of the token either way,
		// provided the script read path checks the same store's token.
		if scriptsApplied && sameStoreInstance(tr.scriptStore, tr.scenarioStore) {
			tr.haScriptContent.record(scriptGeneration, schedulerToken)
		}
		if scriptsApplied && scenariosApplied {
			tr.haScenarioContent.record(scenarioGeneration, token)
		}
	}
	tr.haScenarioRefreshAt = time.Now()
}

type scenarioDataPoolNamesVersionPersistence interface {
	ScenarioDataPoolNamesVersion() (string, error)
}

// scenarioContentToken reads, before a reload, the token covering every table
// the scenario refresh reads. The scheduler content revision covers scripts,
// scenarios, scenario_scripts, scenario_schedules and
// scenario_data_pool_bindings, and object_archive_states through the parent
// row SetObjectArchived updates with it. The one input it misses is the
// shared_data_pools name joined onto each binding, which a pool rename changes
// without touching any tracked table; the data-pool names version covers it.
// versioned is false when the store lacks either probe, and the caller then
// keeps the unconditional reload.
func (tr *TestRunner) scenarioContentToken() (token, schedulerToken string, versioned bool, err error) {
	versionStore, hasVersion := tr.scenarioStore.(schedulerContentVersionPersistence)
	namesStore, hasNames := tr.scenarioStore.(scenarioDataPoolNamesVersionPersistence)
	if !hasVersion || !hasNames {
		return "", "", false, nil
	}
	schedulerToken, err = versionStore.SchedulerContentVersion()
	if err != nil {
		return "", "", false, err
	}
	names, err := namesStore.ScenarioDataPoolNamesVersion()
	if err != nil {
		return "", "", false, err
	}
	return schedulerToken + "/" + names, schedulerToken, true, nil
}

// durableSingleRowPublishAttempts bounds how often a detached single-row read
// is repeated because a full reload of the same cache installed while it ran.
const durableSingleRowPublishAttempts = 3

// invalidateScenarioContentTokensLocked makes both the HA read refresh and the
// scheduler sweep rebuild the scenario cache on their next run regardless of
// the database token. A local install calls it when it changed the cache after
// a full reload had installed and possibly recorded a token for a snapshot the
// install did not see. Callable with tr.mu held: haContentToken has its own
// leaf mutex and the sweep flag is atomic.
func (tr *TestRunner) invalidateScenarioContentTokensLocked() {
	tr.haScenarioContent.forget()
	tr.schedulerContentStale.Store(true)
}

// forgetScenarioContentToken makes the next HA scenario refresh reload even if
// the database token is unchanged. Callers use it when the cache is known to
// disagree with the durable rows for a reason no trigger records.
func (tr *TestRunner) forgetScenarioContentToken() {
	if tr == nil {
		return
	}
	tr.haScenarioContent.forget()
}

// refreshScenariosAfterDurableMismatch reloads the scenario cache when it is
// known to disagree with the durable rows: after a write whose commit
// acknowledgement was lost, or when a cached clock differs from the durable
// one. Unlike the HA read refresh it also runs on a single controller. On HA
// it drops the recorded content token first: a write that rolled back, or a
// cached clock that differs from the stored one, leaves the database token
// where it was, and the forced refresh must not take that as "up to date".
func (tr *TestRunner) refreshScenariosAfterDurableMismatch() {
	if tr == nil {
		return
	}
	if tr.leadership != nil {
		tr.forgetScenarioContentToken()
		tr.refreshScenariosForHARead(true)
		return
	}
	if err := tr.reloadStoredScenarios(); err != nil {
		slog.Warn("failed to reload scenarios after a durable mismatch", "error", err)
	}
}

// refreshScenarioScheduleContentForHARead keeps a polled schedule read coherent
// across replicas without the unthrottled full-library reload a forced refresh
// performs on every poll: the scheduler content version probe short-circuits
// when no replica has touched the script/scenario/schedule tables. Stores
// without the probe keep the conservative forced refresh.
func (tr *TestRunner) refreshScenarioScheduleContentForHARead() {
	if tr == nil || tr.leadership == nil {
		return
	}
	if _, versioned := tr.scriptStore.(schedulerContentVersionPersistence); !versioned {
		tr.refreshScenariosForHARead(true)
		return
	}
	if err := tr.refreshSchedulerContentForHASweep(); err != nil {
		slog.Warn("failed to refresh scheduler content for HA schedule read", "error", err)
	}
}

func (tr *TestRunner) replaceScenarioDataPools(id string, bindings []storage.ScenarioDataPoolBinding, expectedUpdatedAt, updatedAt time.Time) bool {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = tr.resolveRefKeyLocked(id)
	scenario := tr.scenarios[id]
	if scenario == nil || !scenario.UpdatedAt.Equal(expectedUpdatedAt) {
		return false
	}
	scenario.DataPools = append([]storage.ScenarioDataPoolBinding(nil), bindings...)
	scenario.UpdatedAt = updatedAt
	tr.contentRevision++
	return true
}

func (tr *TestRunner) ListScenarios() []*StoredScenario {
	tr.refreshScenariosForHARead()
	tr.mu.RLock()
	selected := make([]*StoredScenario, 0, len(tr.scenarios))
	for _, scenario := range tr.scenarios {
		selected = append(selected, scenario)
	}
	selected = tr.enrichScenarioSummariesLocked(selected)
	tr.mu.RUnlock()
	return tr.filterPublishedScenarios(selected)
}

func (tr *TestRunner) ListScenariosFiltered(projectID string) []*StoredScenario {
	tr.refreshScenariosForHARead()
	projectID = normalizeProjectID(projectID)
	tr.mu.RLock()
	// Filter before enrichment: enrichment never changes ProjectID, so building
	// a full summary for scenarios that are about to be discarded is pure waste.
	selected := make([]*StoredScenario, 0, len(tr.scenarios))
	for _, scenario := range tr.scenarios {
		if scenario == nil || scenario.ProjectID != projectID {
			continue
		}
		selected = append(selected, scenario)
	}
	selected = tr.enrichScenarioSummariesLocked(selected)
	tr.mu.RUnlock()
	return tr.filterPublishedScenariosScoped(selected, projectID)
}

func (tr *TestRunner) DeleteScenario(id string) bool {
	deleted, _ := tr.DeleteScenarioDurable(id)
	return deleted
}

func (tr *TestRunner) DeleteScenarioDurable(id string, guard ...*storage.ScenarioWriterGuard) (bool, error) {
	tr.scenarioMutationMu.Lock()
	defer tr.scenarioMutationMu.Unlock()
	defer tr.flushContentReferenceFloors()
	releaseProjectMutation := tr.acquireProjectTestMutation(tr.scenarioProjectIDForContentMutation(id))
	defer releaseProjectMutation()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = tr.resolveRefKeyLocked(id)
	scenario, ok := tr.scenarios[id]
	if !ok {
		return false, nil
	}
	for _, test := range tr.tests {
		if test.ScenarioID == id {
			return false, nil
		}
	}
	if tr.scenarioStore != nil {
		if guardedStore, canGuard := tr.scenarioStore.(storage.ScenarioGuardedWriterStore); canGuard && len(guard) > 0 && guard[0] != nil {
			if err := contentmutation.WriteOutsideLock(&tr.mu, func() error { return guardedStore.DeleteScenarioGuarded(id, *guard[0]) }); err != nil {
				return false, err
			}
		} else if err := contentmutation.WriteOutsideLock(&tr.mu, func() error { return tr.scenarioStore.DeleteScenario(id) }); err != nil {
			return false, err
		}
	}
	tr.removeRefKeyLocked(scenario.RefKey)
	tr.removeScenarioReadinessLocked(scenario)
	delete(tr.scenarios, id)
	tr.contentRevision++
	releaseProjectMutation()
	tr.retireDeletedScenarioRuntimeSecretsLocked(scenario)
	return true, nil
}

func (tr *TestRunner) saveScenarioScheduleLocked(schedule *storage.ScenarioSchedule) error {
	if schedule == nil {
		return fmt.Errorf("schedule is required")
	}
	fence, err := tr.captureScenarioScheduleMemoryFenceLocked(schedule.ScenarioID, schedule.ID)
	if err != nil {
		return err
	}
	store := tr.scenarioStore
	if store != nil {
		tr.mu.Unlock()
		changed := true
		if casStore, ok := store.(scenarioScheduleCASPersistence); ok {
			if fence.existed {
				changed, err = casStore.UpdateScenarioScheduleIfRevision(schedule, fence.expectedRevision)
			} else {
				changed, err = casStore.CreateScenarioScheduleIfAbsent(schedule)
			}
		} else {
			err = store.SaveScenarioSchedule(schedule)
		}
		tr.mu.Lock()
		if err != nil {
			return err
		}
		if !changed {
			return fmt.Errorf("%w: scenario schedule %q changed or was deleted; reload and retry", errScheduleConcurrentChange, schedule.ID)
		}
	}
	return tr.installScenarioScheduleAfterPersistenceLocked(schedule, fence)
}

type scenarioScheduleMemoryFence struct {
	scenarioID       string
	scheduleID       string
	existed          bool
	expectedRevision int
	// reloadInstalls is scenarioReloadInstalls when the fence was captured.
	reloadInstalls uint64
}

// captureScenarioScheduleMemoryFenceLocked records only the mutable state that
// determines whether a schedule CAS result can still be installed. Persistence
// is allowed to run after tr.mu is released; the exact schedule identity and
// revision are revalidated before the in-memory projection is changed.
func (tr *TestRunner) captureScenarioScheduleMemoryFenceLocked(scenarioID, scheduleID string) (scenarioScheduleMemoryFence, error) {
	scenario, ok := tr.scenarios[scenarioID]
	if !ok {
		return scenarioScheduleMemoryFence{}, fmt.Errorf("scenario not found: %s", scenarioID)
	}
	fence := scenarioScheduleMemoryFence{scenarioID: scenarioID, scheduleID: scheduleID, reloadInstalls: tr.scenarioReloadInstalls}
	for _, existing := range scenario.Schedules {
		if existing != nil && existing.ID == scheduleID {
			fence.existed = true
			fence.expectedRevision = existing.Revision
			break
		}
	}
	return fence, nil
}

func (tr *TestRunner) installScenarioScheduleAfterPersistenceLocked(schedule *storage.ScenarioSchedule, fence scenarioScheduleMemoryFence) error {
	if schedule == nil || schedule.ScenarioID != fence.scenarioID || schedule.ID != fence.scheduleID {
		return fmt.Errorf("%w: scenario schedule identity changed while persistence was in flight", errScheduleConcurrentChange)
	}
	scenario, ok := tr.scenarios[fence.scenarioID]
	if !ok {
		return fmt.Errorf("%w: scenario %q changed or was deleted while schedule persistence was in flight", errScheduleConcurrentChange, fence.scenarioID)
	}
	currentIndex := -1
	for index, current := range scenario.Schedules {
		if current == nil || current.ID != fence.scheduleID {
			continue
		}
		currentIndex = index
		if !fence.existed || current.Revision != fence.expectedRevision {
			return fmt.Errorf("%w: scenario schedule %q changed while persistence was in flight", errScheduleConcurrentChange, fence.scheduleID)
		}
		break
	}
	if fence.existed && currentIndex < 0 {
		return fmt.Errorf("%w: scenario schedule %q was deleted while persistence was in flight", errScheduleConcurrentChange, fence.scheduleID)
	}
	var previous *storage.ScenarioSchedule
	if currentIndex >= 0 {
		previous = scenario.Schedules[currentIndex]
		scenario.Schedules[currentIndex] = cloneScenarioSchedule(schedule)
	} else {
		scenario.Schedules = append(scenario.Schedules, cloneScenarioSchedule(schedule))
		tr.invalidateTokensAfterScheduleAppendLocked(fence.reloadInstalls)
	}
	tr.contentRevision++
	tr.adjustSchedulerReadinessLocked(previous, schedule)
	return nil
}

// invalidateTokensAfterScheduleAppendLocked handles a create whose cache
// append lands after a full scenario reload installed. That snapshot lacks the
// new schedule, so either it was read before the create committed, or another
// replica deleted the schedule after the commit and the reload recorded the
// post-delete token. The two cannot be told apart here. The append stays (on a
// single controller only the first is possible, and nothing else would add the
// schedule), and the scenario tokens are dropped so the next HA refresh and
// scheduler sweep rebuild from the database instead of keeping a phantom.
func (tr *TestRunner) invalidateTokensAfterScheduleAppendLocked(reloadInstallsAtCapture uint64) {
	if tr.scenarioReloadInstalls != reloadInstallsAtCapture {
		tr.invalidateScenarioContentTokensLocked()
	}
}

func (tr *TestRunner) saveScenarioScheduleOccurrenceLocked(occurrence *storage.ScenarioScheduleOccurrence) error {
	if occurrence == nil {
		return fmt.Errorf("schedule occurrence is required")
	}
	tr.beginLockHeldDurableWrite()
	defer tr.endLockHeldDurableWrite()
	if tr.scenarioStore != nil {
		if existing, err := tr.scenarioStore.GetScenarioScheduleOccurrenceByScheduleAndPlannedAt(occurrence.ScheduleID, occurrence.PlannedAt); err != nil {
			return err
		} else if existing != nil && existing.ID != "" {
			occurrence.ID = existing.ID
			occurrence.CreatedAt = existing.CreatedAt
		}
		if err := tr.scenarioStore.SaveScenarioScheduleOccurrence(occurrence); err != nil {
			return err
		}
		tr.recordScenarioScheduleOccurrenceAuditLocked(occurrence)
		return nil
	}
	return nil
}

func (tr *TestRunner) recordScenarioScheduleOccurrenceAuditLocked(occurrence *storage.ScenarioScheduleOccurrence) {
	if tr == nil || tr.scenarioStore == nil || occurrence == nil {
		return
	}
	action, status, ok := scenarioScheduleOccurrenceAuditAction(occurrence.Status)
	if !ok {
		return
	}
	// saveScenarioScheduleOccurrenceLocked reaches this with tr.mu held; the
	// scheduler sweep reaches it with tr.mu released. Counting both is correct -
	// the gauge answers "is a durable write inside the driver", and the
	// lock-held caller is the one the backstop must not misread.
	tr.beginLockHeldDurableWrite()
	defer tr.endLockHeldDurableWrite()
	details := map[string]any{
		"schedule_id":       occurrence.ScheduleID,
		"scenario_id":       occurrence.ScenarioID,
		"schedule_revision": occurrence.ScheduleRevision,
		"planned_at":        occurrence.PlannedAt.UTC().Format(time.RFC3339),
		"occurrence_status": occurrence.Status,
		"reason_code":       occurrence.ReasonCode,
	}
	if occurrence.MaterializedAt != nil {
		details["materialized_at"] = occurrence.MaterializedAt.UTC().Format(time.RFC3339)
	}
	if occurrence.TestID != "" {
		details["test_id"] = occurrence.TestID
	}
	if occurrence.ApprovalID != "" {
		details["approval_id"] = occurrence.ApprovalID
	}
	if occurrence.ConflictSummary != "" {
		details["conflict_summary"] = occurrence.ConflictSummary
	}
	if err := tr.scenarioStore.SaveAuditEvent(&storage.AuditEvent{
		ID:               uuid.New().String(),
		Action:           action,
		ActorType:        "system",
		ActorSubject:     "scenario-scheduler",
		ActorDisplayName: "Scenario Scheduler",
		ProjectID:        normalizeProjectID(occurrence.ProjectID),
		ResourceType:     "scenario_schedule_occurrence",
		ResourceID:       occurrence.ID,
		Status:           status,
		Details:          details,
		CreatedAt:        time.Now().UTC(),
	}); err != nil {
		slog.Warn("failed to persist scenario-scheduler audit event", "occurrence_id", occurrence.ID, "action", action, "error", err)
	}
}

func scenarioScheduleOccurrenceAuditAction(occurrenceStatus string) (string, string, bool) {
	switch strings.TrimSpace(occurrenceStatus) {
	case "materialized", "queued", "completed", "approved":
		return "scenario.schedule.occurrence.materialized", "success", true
	case "blocked":
		return "scenario.schedule.occurrence.blocked", "blocked", true
	case "skipped":
		return "scenario.schedule.occurrence.skipped", "success", true
	case "failed":
		return "scenario.schedule.occurrence.failed", "failure", true
	default:
		return "", "", false
	}
}

func (tr *TestRunner) ListScenarioScheduleOccurrences(scenarioID string, scheduleID string) ([]*storage.ScenarioScheduleOccurrence, bool) {
	tr.refreshScenariosForHARead(true)
	tr.mu.RLock()
	scenario, ok := tr.scenarios[scenarioID]
	if !ok {
		tr.mu.RUnlock()
		return nil, false
	}
	found := false
	for _, schedule := range scenario.Schedules {
		if schedule != nil && schedule.ID == scheduleID {
			found = true
			break
		}
	}
	if !found {
		tr.mu.RUnlock()
		return nil, false
	}
	store := tr.scenarioStore
	tr.mu.RUnlock()
	if store == nil {
		return []*storage.ScenarioScheduleOccurrence{}, true
	}
	occurrences, err := store.ListScenarioScheduleOccurrences(scheduleID)
	if err != nil {
		return []*storage.ScenarioScheduleOccurrence{}, true
	}
	out := make([]*storage.ScenarioScheduleOccurrence, 0, len(occurrences))
	for _, occurrence := range occurrences {
		out = append(out, cloneScenarioScheduleOccurrence(occurrence))
	}
	return out, true
}

// ListScenarioScheduleOccurrencesPage is the controller-facing bounded history
// read. Production storage applies LIMIT/OFFSET in SQL; compatibility stores
// are sliced after their legacy read.
func (tr *TestRunner) ListScenarioScheduleOccurrencesPage(scenarioID, scheduleID string, limit, offset int) ([]*storage.ScenarioScheduleOccurrence, bool, error) {
	tr.refreshScenariosForHARead(true)
	tr.mu.RLock()
	scenario, ok := tr.scenarios[scenarioID]
	found := false
	if ok {
		for _, schedule := range scenario.Schedules {
			if schedule != nil && schedule.ID == scheduleID {
				found = true
				break
			}
		}
	}
	store := tr.scenarioStore
	tr.mu.RUnlock()
	if !ok || !found {
		return nil, false, nil
	}
	if store == nil {
		return []*storage.ScenarioScheduleOccurrence{}, true, nil
	}
	var occurrences []*storage.ScenarioScheduleOccurrence
	var err error
	if paged, ok := store.(interface {
		ListScenarioScheduleOccurrencesPage(string, int, int) ([]*storage.ScenarioScheduleOccurrence, error)
	}); ok {
		occurrences, err = paged.ListScenarioScheduleOccurrencesPage(scheduleID, limit, offset)
	} else {
		occurrences, err = store.ListScenarioScheduleOccurrences(scheduleID)
		if err == nil {
			occurrences = pageScenarioScheduleOccurrences(occurrences, limit, offset)
		}
	}
	if err != nil {
		return nil, true, fmt.Errorf("list scenario schedule occurrences: %w", err)
	}
	out := make([]*storage.ScenarioScheduleOccurrence, 0, len(occurrences))
	for _, occurrence := range occurrences {
		out = append(out, cloneScenarioScheduleOccurrence(occurrence))
	}
	return out, true, nil
}

func pageScenarioScheduleOccurrences(items []*storage.ScenarioScheduleOccurrence, limit, offset int) []*storage.ScenarioScheduleOccurrence {
	if limit <= 0 || offset >= len(items) {
		return []*storage.ScenarioScheduleOccurrence{}
	}
	if offset < 0 {
		offset = 0
	}
	end := len(items)
	if limit < len(items)-offset {
		end = offset + limit
	}
	return items[offset:end]
}

// ListScenarioScheduleApprovals returns the approval history (pending + resolved)
// for a schedule, scoped to its scenario. ok=false when the scenario or schedule
// is unknown. Mirrors ListScenarioScheduleOccurrences. The approvals come straight
// from a store query (not shared in-memory state), so they are returned as-is.
func (tr *TestRunner) ListScenarioScheduleApprovals(scenarioID string, scheduleID string) ([]*storage.ScenarioScheduleApproval, bool) {
	tr.refreshScenariosForHARead(true)
	tr.mu.RLock()
	scenario, ok := tr.scenarios[scenarioID]
	if !ok {
		tr.mu.RUnlock()
		return nil, false
	}
	found := false
	for _, schedule := range scenario.Schedules {
		if schedule != nil && schedule.ID == scheduleID {
			found = true
			break
		}
	}
	if !found {
		tr.mu.RUnlock()
		return nil, false
	}
	store := tr.scenarioStore
	tr.mu.RUnlock()
	if store == nil {
		return []*storage.ScenarioScheduleApproval{}, true
	}
	approvals, err := store.ListScenarioScheduleApprovals(scheduleID)
	if err != nil {
		return []*storage.ScenarioScheduleApproval{}, true
	}
	if approvals == nil {
		approvals = []*storage.ScenarioScheduleApproval{}
	}
	return approvals, true
}

// ListScenarioScheduleApprovalsPage is the bounded API counterpart of the
// complete approval-history reader used by scheduler internals.
func (tr *TestRunner) ListScenarioScheduleApprovalsPage(scenarioID, scheduleID string, limit, offset int) ([]*storage.ScenarioScheduleApproval, bool, error) {
	tr.refreshScenariosForHARead(true)
	tr.mu.RLock()
	scenario, ok := tr.scenarios[scenarioID]
	found := false
	if ok {
		for _, schedule := range scenario.Schedules {
			if schedule != nil && schedule.ID == scheduleID {
				found = true
				break
			}
		}
	}
	store := tr.scenarioStore
	tr.mu.RUnlock()
	if !ok || !found {
		return nil, false, nil
	}
	if store == nil {
		return []*storage.ScenarioScheduleApproval{}, true, nil
	}
	var approvals []*storage.ScenarioScheduleApproval
	var err error
	if paged, ok := store.(interface {
		ListScenarioScheduleApprovalsPage(string, int, int) ([]*storage.ScenarioScheduleApproval, error)
	}); ok {
		approvals, err = paged.ListScenarioScheduleApprovalsPage(scheduleID, limit, offset)
	} else {
		approvals, err = store.ListScenarioScheduleApprovals(scheduleID)
		if err == nil {
			if limit <= 0 || offset >= len(approvals) {
				approvals = []*storage.ScenarioScheduleApproval{}
			} else {
				if offset < 0 {
					offset = 0
				}
				end := len(approvals)
				if limit < len(approvals)-offset {
					end = offset + limit
				}
				approvals = approvals[offset:end]
			}
		}
	}
	if err != nil {
		return nil, true, fmt.Errorf("list scenario schedule approvals: %w", err)
	}
	if approvals == nil {
		approvals = []*storage.ScenarioScheduleApproval{}
	}
	return approvals, true, nil
}

// DeleteScenarioScheduleOccurrence removes a single occurrence record for a
// schedule, scoped to its scenario. Returns false (→ 404) when the scenario,
// schedule, or occurrence is unknown or the occurrence belongs to a different
// schedule. Only terminal history whose parent schedule has durably advanced
// past the occurrence may be pruned; active or cross-row-commit-window records
// remain the scheduler's duplicate-prevention anchor. The schedule's cached
// LastOccurrence is cleared if it pointed at the deleted record.
func (tr *TestRunner) DeleteScenarioScheduleOccurrence(scenarioID string, scheduleID string, occurrenceID string) (bool, error) {
	tr.refreshScenariosForHARead(true)
	tr.mu.Lock()
	scenario, ok := tr.scenarios[scenarioID]
	if !ok {
		tr.mu.Unlock()
		return false, nil
	}
	found := false
	for _, schedule := range scenario.Schedules {
		if schedule != nil && schedule.ID == scheduleID {
			found = true
			break
		}
	}
	store := tr.scenarioStore
	tr.mu.Unlock()
	if !found || store == nil {
		return false, nil
	}
	occurrence, err := store.GetScenarioScheduleOccurrence(occurrenceID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || occurrence == nil || occurrence.ScheduleID != scheduleID {
		return false, err
	}
	if guardedStore, ok := store.(guardedScenarioScheduleDeletePersistence); ok {
		result, deleteErr := guardedStore.DeleteScenarioScheduleOccurrenceGuarded(occurrenceID)
		if deleteErr != nil {
			return true, deleteErr
		}
		switch result {
		case storage.ScheduleOccurrenceDeleteBlockedByStatus:
			return true, errScheduleHasActiveOccurrence
		case storage.ScheduleOccurrenceDeleteMissing:
			return false, nil
		}
	} else {
		switch strings.ToLower(strings.TrimSpace(occurrence.Status)) {
		case "materialized", "failed", "blocked", "skipped":
		default:
			return true, errScheduleHasActiveOccurrence
		}
		if err := store.DeleteScenarioScheduleOccurrence(occurrenceID); err != nil {
			return true, err
		}
	}
	tr.mu.Lock()
	if currentScenario := tr.scenarios[scenarioID]; currentScenario != nil {
		for _, current := range currentScenario.Schedules {
			if current != nil && current.ID == scheduleID && current.LastOccurrence != nil && current.LastOccurrence.ID == occurrenceID {
				current.LastOccurrence = nil
				break
			}
		}
	}
	tr.mu.Unlock()
	return true, nil
}

func (tr *TestRunner) ScenarioScheduleHealth(now time.Time) ScenarioScheduleHealth {
	// Health is a schedule entry point, so it must not reuse a recently cached
	// empty snapshot after another controller replica commits schedule changes.
	// The dashboard polls it every 5s, so the version probe supplies that
	// cross-replica freshness without re-materializing the whole library.
	tr.refreshScenarioScheduleContentForHARead()
	tr.mu.RLock()
	health := ScenarioScheduleHealth{StatusCounts: map[string]int{}}
	for _, schedule := range tr.listAllScenarioSchedulesLocked() {
		if schedule == nil {
			continue
		}
		health.Total++
		if schedule.Enabled {
			health.Enabled++
		}
		if schedule.NextRunAt != nil && !schedule.NextRunAt.After(now) {
			health.Due++
		}
		if strings.TrimSpace(schedule.ConflictSummary) != "" {
			health.Blocked++
		}
		if strings.TrimSpace(schedule.LastError) != "" {
			health.Failed++
		}
		if schedule.NextRequiredAction == "approval_required" {
			health.PendingApproval++
		}
	}
	store := tr.scenarioStore
	tr.mu.RUnlock()
	if store != nil {
		var err error
		if counter, ok := store.(scenarioScheduleOccurrenceStatusCounter); ok {
			var counts map[string]int
			counts, err = counter.CountScenarioScheduleOccurrencesByStatus()
			if counts != nil {
				health.StatusCounts = counts
			}
		} else {
			var occurrences []*storage.ScenarioScheduleOccurrence
			occurrences, err = store.ListAllScenarioScheduleOccurrences()
			if err == nil {
				for _, occurrence := range occurrences {
					if occurrence != nil {
						health.StatusCounts[occurrence.Status]++
					}
				}
			}
		}
		if err != nil {
			health.StorageError = "scenario occurrence history unavailable: " + err.Error()
		}
	}
	health.Queued = health.StatusCounts["queued"]
	health.Materialized = health.StatusCounts["materialized"]
	health.Skipped = health.StatusCounts["skipped"]
	health.Completed = health.StatusCounts["completed"]
	return health
}

type scenarioScheduleOccurrenceStatusCounter interface {
	CountScenarioScheduleOccurrencesByStatus() (map[string]int, error)
}

// scenarioRunSummary is the per-scenario rollup of the runner's test map that
// decorates a scenario listing. It is accumulated in a single pass over
// tr.tests so a listing costs O(tests) instead of O(scenarios x tests).
type scenarioRunSummary struct {
	resultCount      int
	releaseIDs       map[string]struct{}
	lastRunTestID    string
	lastRunStartedAt *time.Time
	lastRunEndedAt   *time.Time
}

// absorb folds one test into the rollup. Ties on startedAt keep the
// first-observed test, matching the previous per-scenario loop (tr.tests is a
// map, so that ordering was already unspecified).
func (summary *scenarioRunSummary) absorb(test *ManagedTest) {
	if test == nil {
		return
	}
	if test.Status == "COMPLETE" || test.Status == "FAILED" || test.Status == "ABORTED" {
		summary.resultCount++
	}
	if test.ReleaseID != "" {
		if summary.releaseIDs == nil {
			summary.releaseIDs = map[string]struct{}{}
		}
		summary.releaseIDs[test.ReleaseID] = struct{}{}
	}
	startedAt := test.CreatedAt
	if test.StartedAt != nil && !test.StartedAt.IsZero() {
		startedAt = *test.StartedAt
	}
	if summary.lastRunStartedAt == nil || startedAt.After(*summary.lastRunStartedAt) {
		t := startedAt
		summary.lastRunStartedAt = &t
		summary.lastRunTestID = test.ID
		summary.lastRunEndedAt = cloneTimePtr(test.EndedAt)
	}
}

func (tr *TestRunner) enrichScenarioSummaryLocked(scenario *StoredScenario) *StoredScenario {
	if scenario == nil {
		return nil
	}
	summary := scenarioRunSummary{}
	for _, test := range tr.tests {
		if test == nil || test.ScenarioID != scenario.ID {
			continue
		}
		summary.absorb(test)
	}
	return tr.applyScenarioRunSummaryLocked(scenario, &summary, nil)
}

// enrichScenarioSummariesLocked is the listing form of
// enrichScenarioSummaryLocked. It walks tr.tests once for the whole batch and
// resolves each distinct release once, instead of re-scanning every test (and
// re-reading the same release rows) for every scenario.
func (tr *TestRunner) enrichScenarioSummariesLocked(scenarios []*StoredScenario) []*StoredScenario {
	summaries := make(map[string]*scenarioRunSummary, len(scenarios))
	for _, scenario := range scenarios {
		if scenario == nil {
			continue
		}
		if _, exists := summaries[scenario.ID]; !exists {
			summaries[scenario.ID] = &scenarioRunSummary{}
		}
	}
	if len(summaries) > 0 {
		for _, test := range tr.tests {
			if test == nil {
				continue
			}
			if summary, ok := summaries[test.ScenarioID]; ok {
				summary.absorb(test)
			}
		}
	}
	releaseCache := make(map[string]ReleaseRef)
	out := make([]*StoredScenario, 0, len(scenarios))
	for _, scenario := range scenarios {
		if scenario == nil {
			out = append(out, nil)
			continue
		}
		out = append(out, tr.applyScenarioRunSummaryLocked(scenario, summaries[scenario.ID], releaseCache))
	}
	return out
}

// applyScenarioRunSummaryLocked projects a rollup onto a read-safe clone. The
// optional releaseCache lets a batch resolve each release ref exactly once;
// pass nil for a single-scenario read.
func (tr *TestRunner) applyScenarioRunSummaryLocked(scenario *StoredScenario, summary *scenarioRunSummary, releaseCache map[string]ReleaseRef) *StoredScenario {
	if scenario == nil {
		return nil
	}
	copy := cloneStoredScenarioForReadLocked(scenario)
	if summary == nil {
		summary = &scenarioRunSummary{}
	}
	releaseSet := make(map[string]ReleaseRef, len(summary.releaseIDs))
	for releaseID := range summary.releaseIDs {
		ref, cached := releaseCache[releaseID]
		if !cached {
			ref = tr.releaseRefLocked(releaseID)
			if releaseCache != nil {
				releaseCache[releaseID] = ref
			}
		}
		releaseSet[releaseID] = ref
	}
	copy.ResultCount = summary.resultCount
	copy.AssociatedReleases = releaseRefsFromSet(releaseSet)
	copy.LastRunTestID = summary.lastRunTestID
	// Clone the timestamps so two clones built from one rollup never share a
	// mutable pointer, preserving cloneStoredScenarioForReadLocked's contract.
	copy.LastRunAt = cloneTimePtr(summary.lastRunStartedAt)
	copy.LastRunEndedAt = cloneTimePtr(summary.lastRunEndedAt)
	return copy
}

// cloneStoredScenarioForReadLocked returns a snapshot that shares no mutable
// pointers, slices, or maps with the runner's canonical scenario. Callers hold
// tr.mu while taking the snapshot, then may safely encode or mutate it after
// the lock is released.
func cloneStoredScenarioForReadLocked(scenario *StoredScenario) *StoredScenario {
	if scenario == nil {
		return nil
	}
	cloned := *scenario
	cloned.Assignment = cloneGeneratorAssignmentSettings(scenario.Assignment)
	cloned.GoalConfig = cloneGoalConfig(scenario.GoalConfig)
	cloned.TrafficProfile = cloneTrafficProfile(scenario.TrafficProfile)
	cloned.RuntimeSettings = cloneRuntimeSettings(scenario.RuntimeSettings)
	cloned.RuntimeSettingsIssues = append([]string(nil), scenario.RuntimeSettingsIssues...)
	cloned.JointEvidence = scenario.JointEvidence.Clone()
	cloned.Scripts = cloneScenarioScriptRefs(scenario.Scripts)
	cloned.Schedules = make([]*storage.ScenarioSchedule, len(scenario.Schedules))
	for index, schedule := range scenario.Schedules {
		cloned.Schedules[index] = cloneScenarioSchedule(schedule)
	}
	cloned.DataPools = append([]storage.ScenarioDataPoolBinding(nil), scenario.DataPools...)
	cloned.AssociatedReleases = append([]ReleaseRef(nil), scenario.AssociatedReleases...)
	cloned.InputWarnings = cloneEffectiveInputsIssues(scenario.InputWarnings)
	cloned.LastRunAt = cloneTimePtr(scenario.LastRunAt)
	cloned.LastRunEndedAt = cloneTimePtr(scenario.LastRunEndedAt)
	return &cloned
}

// scenarioProjectIDForContentMutation resolves the project before acquiring its
// deletion gate; the mutation owner prevents a local same-ID replacement.
func (tr *TestRunner) scenarioProjectIDForContentMutation(id string) string {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	if scenario := tr.scenarios[tr.resolveRefKeyLocked(strings.TrimSpace(id))]; scenario != nil {
		return scenario.ProjectID
	}
	return ""
}

// removeRefusedScenarioCopy undoes a just-committed scenario copy whose
// restored credentials were retired meanwhile (missingScenarioCopyRuntimeSecrets)
// and returns the retryable refusal. The copy is deleted only while it is
// unchanged, and the values its own save provisioned are rolled back. If the
// copy cannot be removed it is kept (its runs fail closed until the
// credential is entered again) and nil is returned. The caller holds
// scenarioMutationMu but not tr.mu.
func (tr *TestRunner) removeRefusedScenarioCopy(id string, updatedAt time.Time, projectID string, attempt runtimeOverrideSecretAttempt) error {
	if tr.scenarioStore != nil {
		store, ok := tr.scenarioStore.(conditionalScenarioDeletePersistence)
		if !ok {
			return nil
		}
		deleted, err := store.DeleteScenarioIfUnchanged(id, updatedAt)
		if err != nil || !deleted {
			slog.Warn("scenario copy referencing retired credentials could not be removed; it is kept", "scenario_id", id, "error", err)
			return nil
		}
	}
	if err := tr.rollbackRuntimeOverrideSecretAttempt(projectID, id, attempt, "scenario_copy_refused"); err != nil {
		slog.Warn("refused scenario copy credential rollback deferred", "scenario_id", id, "error", err)
		if attempt.ID != "" {
			tr.scheduleRuntimeOverrideSecretAttempt(attempt.ID, attempt.LeaseExpiresAt)
		}
	}
	return errScenarioCopyCredentialRetired
}

// scenarioOverrideDataSourceHint explains a scenario parameter override that
// reads a data name the script does not hold: before scenario data bindings
// were retired, a scenario binding could supply it.
func scenarioOverrideDataSourceHint(err error) error {
	if err == nil || !strings.Contains(err.Error(), "data_source") || !strings.Contains(err.Error(), "does not exist") {
		return err
	}
	return fmt.Errorf("%w; a scenario override reads only data its script holds (scenario data bindings are retired)", err)
}

// runOverrideDataSourceHint explains the same error when a run is created: a
// scenario that named data its bindings supplied can no longer start.
func runOverrideDataSourceHint(err error) error {
	if err == nil || !strings.Contains(err.Error(), "data_source") || !strings.Contains(err.Error(), "does not exist") {
		return err
	}
	return fmt.Errorf("%w; scenario data bindings are retired, so a parameter override reads only data its script holds or this run binds", err)
}
