package api

// Persistence seam for the TestRunner: bootstrap loaders for stored scripts,
// scenarios, tests, history and archives; reconcile; save/delete/update of
// records and run status; in-memory<->storage record conversion; ownership
// attribution; and usage-accounting snapshot capture/cadence.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	durableTransitionAttempts   = 3
	durableTransitionRetryDelay = 10 * time.Millisecond
)

var (
	errStoredTestMissing           = errors.New("durable test row no longer exists")
	errStoredTestTransitionFenced  = errors.New("durable test lifecycle transition was fenced")
	errLegacyRuntimeSecretSnapshot = errors.New("stored runtime snapshot contains plaintext runtime credentials")
	// errStaleRuntimeSnapshotValidation marks a compiled snapshot that no longer
	// satisfies the current DSL validator. Validation coverage widens over time —
	// pacing, run-logic, and think-time resource limits recently began applying to
	// every protocol rather than only the messaging families — so a snapshot that
	// was valid when it was written can become invalid without the test changing.
	// Treat it like the legacy-secret case: recompile from the durable source
	// scripts instead of refusing to restore the test.
	errStaleRuntimeSnapshotValidation = errors.New("stored runtime snapshot no longer satisfies script validation")
)

type testRuntimeSnapshotRepairPersistence interface {
	RepairTestRuntimeSnapshot(id, projectID, materializationKey string, startTime time.Time, groups, runtimeSettings any) (bool, error)
	RepairTestRuntimeSnapshotIfLeaseHeld(id, projectID, materializationKey string, startTime time.Time, groups, runtimeSettings any, leaseName, leaseOwnerID string) (bool, error)
}

func isStoredTestTransitionCancelled(err error) bool {
	return errors.Is(err, errStoredTestMissing) ||
		errors.Is(err, errStoredTestTransitionFenced) ||
		errors.Is(err, errNotExecutionLeader)
	// storage.ErrSchedulerLeaseLocalDeadline is deliberately not here: the
	// store refuses a fenced write at this replica's own local deadline (less
	// its headroom) while the term may still continue, so it is retryable. The
	// store answers "not held" (fenced, above) once the term has ended for the
	// token, and a retry then stops.
}

func (tr *TestRunner) requireClaimedTestExecutionFence(executionFence, testID string) (string, error) {
	fence := strings.TrimSpace(executionFence)
	if fence == "" {
		return "", fmt.Errorf("%w: test %s has no claimed execution epoch", errNotExecutionLeader, testID)
	}
	return fence, nil
}

func (tr *TestRunner) requireCurrentExecutionFenceToken() (string, error) {
	token := strings.TrimSpace(tr.currentExecutionFenceToken())
	if token == "" {
		return "", errNotExecutionLeader
	}
	return token, nil
}

func mapTestStatusTransitionResult(result storage.TestStatusTransitionResult, missingErr, fencedErr error) error {
	switch result {
	case storage.TestStatusTransitionUpdated, storage.TestStatusTransitionUnchanged:
		return nil
	case storage.TestStatusTransitionMissing:
		return missingErr
	default:
		return fencedErr
	}
}

// retryDurableTransition absorbs short storage interruptions without allowing a
// terminal state to become visible only in memory. The bound is intentionally
// small: execution goroutines may wait briefly for durability, but cannot hang
// indefinitely behind an unavailable database.
func retryDurableTransition(operation func() error) error {
	var lastErr error
	for attempt := 0; attempt < durableTransitionAttempts; attempt++ {
		if err := operation(); err != nil {
			if errors.Is(err, errStoredTestTransitionFenced) {
				return err
			}
			lastErr = err
			if attempt+1 < durableTransitionAttempts {
				time.Sleep(durableTransitionRetryDelay)
			}
			continue
		}
		return nil
	}
	return lastErr
}

func (tr *TestRunner) loadStoredScripts() {
	if tr.scriptStore == nil {
		return
	}
	scripts, err := tr.scriptStore.ListScripts(storage.AllProjects, nil)
	if err != nil {
		return
	}
	for _, script := range scripts {
		tr.scripts[script.ID] = &StoredScript{
			ID:              script.ID,
			RefKey:          script.RefKey,
			Name:            script.Name,
			Protocol:        script.Protocol,
			Version:         script.Version,
			ProjectID:       script.ProjectID,
			FolderID:        script.FolderID,
			CreatedAt:       script.CreatedAt,
			AuthoringHealth: buildStoredScriptAuthoringHealth(script),
			Script:          script,
		}
	}
}

func (tr *TestRunner) reloadStoredScripts() error {
	_, err := tr.reloadStoredScriptsApplied()
	return err
}

// reloadStoredScriptsApplied reports whether the loaded snapshot was actually
// installed. A concurrent process-local mutation advances contentRevision and
// deliberately fences the stale snapshot; callers that cache an external
// database revision must distinguish that safe skip from a completed refresh.
func (tr *TestRunner) reloadStoredScriptsApplied() (bool, error) {
	if tr == nil || tr.scriptStore == nil {
		return true, nil
	}
	tr.contentReloadMu.Lock()
	defer tr.contentReloadMu.Unlock()
	tr.mu.RLock()
	revision := tr.contentRevision
	scriptObservation, scenarioObservation := tr.scriptMutationMu.Observe(), tr.scenarioMutationMu.Observe()
	tr.mu.RUnlock()
	scripts, err := tr.scriptStore.ListScripts(storage.AllProjects, nil)
	if err != nil {
		return false, err
	}
	loaded := make(map[string]*StoredScript, len(scripts))
	for _, script := range scripts {
		if script == nil {
			continue
		}
		loaded[script.ID] = &StoredScript{
			ID:              script.ID,
			RefKey:          script.RefKey,
			Name:            script.Name,
			Protocol:        script.Protocol,
			Version:         script.Version,
			ProjectID:       script.ProjectID,
			FolderID:        script.FolderID,
			CreatedAt:       script.CreatedAt,
			AuthoringHealth: buildStoredScriptAuthoringHealth(script),
			Script:          script,
		}
	}
	tr.mu.Lock()
	if tr.contentRevision != revision || !tr.scriptMutationMu.CanPublish(scriptObservation) || !tr.scenarioMutationMu.CanPublish(scenarioObservation) {
		tr.mu.Unlock()
		return false, nil
	}
	// Private CI snapshots exist only long enough for synchronous test
	// compilation. Preserve them across an HA read refresh; they are deliberately
	// absent from the durable script listing used to build loaded.
	for id, references := range tr.privateCISnapshots {
		if references > 0 && tr.scripts[id] != nil {
			loaded[id] = tr.scripts[id]
		}
	}
	for _, script := range tr.scripts {
		if script != nil {
			tr.removeRefKeyLocked(script.RefKey)
		}
	}
	tr.scripts = loaded
	// scriptReloadInstalls (and scenarioReloadInstalls for the scenario cache)
	// count full snapshot installs. A detached single-row durable publish
	// captures the counter of its own kind before its read; if a reload of that
	// kind installed meanwhile, the reload may hold a newer row and have
	// recorded a content token for it, and nothing would reload over an older
	// row published after it. The publisher then reads the row again: a read
	// that starts after the install is at least as new as the installed
	// snapshot, so publishing it is safe. Unlike contentRevision these are not
	// local-mutation fences, so advancing them never makes writers report
	// spurious conflicts.
	tr.scriptReloadInstalls++
	for _, script := range loaded {
		tr.observeAndIndexRefKeyLocked(script.RefKey, script.ID)
	}
	tr.mu.Unlock()
	return true, nil
}

func (tr *TestRunner) loadStoredScenarios() {
	if tr.scenarioStore == nil {
		return
	}
	scenarios, err := tr.scenarioStore.ListScenarios()
	if err != nil {
		return
	}
	parts, ok := tr.readStoredScenarioParts(scenarios)
	if !ok {
		tr.loadStoredScenariosPerRow(scenarios)
		return
	}
	// ListScenarios selects the same columns as GetScenario, so its rows are
	// used as they are; the per-row path read every row again.
	for _, scenario := range scenarios {
		if scenario == nil {
			continue
		}
		scripts := parts.scripts[scenario.ID]
		dataPools := parts.bindings[scenario.ID]
		repaired, repairErr := tr.repairLegacyStoredScenarioRuntime(scenario, scripts, dataPools)
		if repairErr != nil {
			slog.Error("failed to protect stored scenario runtime", "scenario_id", scenario.ID, "error", repairErr)
		} else if repaired {
			// The repair rewrote the bindings; the per-row path reads them
			// after the repair, so read the rewritten rows here as well.
			dataPools = []storage.ScenarioDataPoolBinding{}
			if bindings, bindingsErr := tr.scenarioStore.ListScenarioDataPoolBindings(scenario.ID); bindingsErr == nil {
				dataPools = bindings
			}
		}
		tr.scenarios[scenario.ID] = tr.buildStoredScenarioFromPartsLocked(scenario, scripts, dataPools, cloneStoredScenarioSchedules(parts.schedules[scenario.ID]))
	}
}

// loadStoredScenariosPerRow is the boot load for a store without set-based
// scenario reads, or when one fails.
func (tr *TestRunner) loadStoredScenariosPerRow(scenarios []*storage.Scenario) {
	for _, scenario := range scenarios {
		full, scripts, err := tr.scenarioStore.GetScenario(scenario.ID)
		if err != nil {
			full = scenario
		}
		if full != nil {
			bindings, bindingsErr := tr.scenarioStore.ListScenarioDataPoolBindings(full.ID)
			if bindingsErr != nil {
				slog.Warn("failed to load legacy scenario bindings for runtime repair", "scenario_id", full.ID, "error", bindingsErr)
			} else if _, repairErr := tr.repairLegacyStoredScenarioRuntime(full, scripts, bindings); repairErr != nil {
				slog.Error("failed to protect stored scenario runtime", "scenario_id", full.ID, "error", repairErr)
			}
		}
		tr.scenarios[scenario.ID] = tr.buildStoredScenario(full, scripts)
	}
}

// reloadStoredScenarios refreshes the in-memory scenario/schedule view from
// shared storage so an HA leader observes CRUD performed by another replica.
func (tr *TestRunner) reloadStoredScenarios() error {
	_, err := tr.reloadStoredScenariosApplied()
	return err
}

// reloadStoredScenariosApplied is the scenario counterpart to
// reloadStoredScriptsApplied. Returning false keeps scheduler revision caching
// from accepting a DB token for a snapshot that contentRevision rejected.
func (tr *TestRunner) reloadStoredScenariosApplied() (bool, error) {
	if tr == nil || tr.scenarioStore == nil {
		return true, nil
	}
	tr.contentReloadMu.Lock()
	defer tr.contentReloadMu.Unlock()
	tr.mu.RLock()
	revision := tr.contentRevision
	scriptObservation, scenarioObservation := tr.scriptMutationMu.Observe(), tr.scenarioMutationMu.Observe()
	tr.mu.RUnlock()
	scenarios, err := tr.scenarioStore.ListScenarios()
	if err != nil {
		return false, err
	}
	loaded := make(map[string]*StoredScenario, len(scenarios))
	type loadedScenarioParts struct {
		full      *storage.Scenario
		scripts   []storage.ScenarioScript
		bindings  []storage.ScenarioDataPoolBinding
		schedules []*storage.ScenarioSchedule
	}
	parts := make([]loadedScenarioParts, 0, len(scenarios))
	batch, batched := tr.readStoredScenarioParts(scenarios)
	for _, scenario := range scenarios {
		if scenario == nil {
			continue
		}
		var full *storage.Scenario
		var scripts []storage.ScenarioScript
		var bindings []storage.ScenarioDataPoolBinding
		if batched {
			// ListScenarios selects the same columns as GetScenario.
			full, scripts, bindings = scenario, batch.scripts[scenario.ID], batch.bindings[scenario.ID]
		} else {
			var loadErr error
			full, scripts, loadErr = tr.scenarioStore.GetScenario(scenario.ID)
			if loadErr != nil {
				return false, loadErr
			}
			bindings, loadErr = tr.scenarioStore.ListScenarioDataPoolBindings(scenario.ID)
			if loadErr != nil {
				return false, fmt.Errorf("load scenario %s data pools: %w", scenario.ID, loadErr)
			}
		}
		if _, repairErr := tr.repairLegacyStoredScenarioRuntime(full, scripts, bindings); repairErr != nil {
			// A row this build cannot protect (an override path it does not
			// know, for example) is a property of that scenario, as on
			// startup: it loads as stored, with its issues listed, and the
			// rest of the library still reloads. Store failures stay fatal.
			var rowErr *storedRuntimeRowError
			if !errors.As(repairErr, &rowErr) {
				return false, fmt.Errorf("protect stored scenario %s runtime: %w", scenario.ID, repairErr)
			}
			if tr.storedRuntimeIssueLog.changed("protect", scenario.ID, storedScenarioRowFingerprint(full, repairErr.Error())) {
				slog.Warn("stored scenario runtime settings cannot be protected; the scenario loads as stored", "scenario_id", scenario.ID, "error", repairErr)
			}
		} else {
			tr.storedRuntimeIssueLog.changed("protect", scenario.ID, "")
		}
		var schedules []*storage.ScenarioSchedule
		if batched {
			schedules = batch.schedules[scenario.ID]
		} else {
			var loadErr error
			if schedules, loadErr = tr.scenarioStore.ListScenarioSchedules(scenario.ID); loadErr != nil {
				return false, fmt.Errorf("load scenario %s schedules: %w", scenario.ID, loadErr)
			}
		}
		parts = append(parts, loadedScenarioParts{full: full, scripts: scripts, bindings: bindings, schedules: schedules})
	}
	tr.mu.RLock()
	for _, part := range parts {
		// The parts were read above; buildStoredScenario would read the
		// bindings and schedules a second time only to have them replaced.
		loaded[part.full.ID] = tr.buildStoredScenarioFromPartsLocked(part.full, part.scripts,
			append([]storage.ScenarioDataPoolBinding(nil), part.bindings...), cloneStoredScenarioSchedules(part.schedules))
	}
	tr.mu.RUnlock()
	readinessProjection := schedulerReadinessProjectionForScenarios(loaded, time.Now().UTC())
	tr.mu.Lock()
	if tr.contentRevision != revision || !tr.scriptMutationMu.CanPublish(scriptObservation) || !tr.scenarioMutationMu.CanPublish(scenarioObservation) {
		tr.mu.Unlock()
		return false, nil
	}
	for _, scenario := range tr.scenarios {
		if scenario != nil {
			tr.removeRefKeyLocked(scenario.RefKey)
		}
	}
	tr.scenarios = loaded
	tr.scenarioReloadInstalls++
	tr.readinessScheduler = readinessProjection
	for _, scenario := range loaded {
		tr.observeAndIndexRefKeyLocked(scenario.RefKey, scenario.ID)
	}
	tr.publishRuntimeReadinessLocked(time.Now().UTC())
	tr.mu.Unlock()
	return true, nil
}

type schedulerContentVersionPersistence interface {
	SchedulerContentVersion() (string, error)
}

// refreshSchedulerContentForHASweep avoids re-materializing the full script and
// scenario library on every idle scheduler tick. Older/custom stores without a
// lightweight version probe retain the conservative full-refresh behavior.
func (tr *TestRunner) refreshSchedulerContentForHASweep() error {
	if tr == nil {
		return nil
	}
	tr.schedulerContentMu.Lock()
	defer tr.schedulerContentMu.Unlock()
	// A local install that may have put the cache ahead of or beside what the
	// database holds (see invalidateScenarioContentTokensLocked) leaves the
	// token unchanged, so the cached token cannot be trusted this sweep.
	// Installs that land inside this sweep's own reload window advance
	// contentRevision and are already caught by the retry check below.
	if tr.schedulerContentStale.Swap(false) {
		tr.schedulerContentKnown = false
	}
	versionStore, versioned := tr.scriptStore.(schedulerContentVersionPersistence)
	if !versioned {
		if err := tr.reloadStoredScripts(); err != nil {
			return err
		}
		return tr.reloadStoredScenarios()
	}
	token, err := versionStore.SchedulerContentVersion()
	if err != nil {
		return err
	}
	if tr.schedulerContentKnown && token == tr.schedulerContentToken {
		return nil
	}
	// If content changes while it is being loaded, retry once. A continuously
	// changing catalog remains marked unknown so the next sweep reconciles it
	// again instead of treating a potentially mixed view as authoritative.
	for attempt := 0; attempt < 2; attempt++ {
		tr.mu.RLock()
		contentRevision := tr.contentRevision
		tr.mu.RUnlock()
		scriptsApplied, err := tr.reloadStoredScriptsApplied()
		if err != nil {
			return err
		}
		scenariosApplied, err := tr.reloadStoredScenariosApplied()
		if err != nil {
			return err
		}
		after, err := versionStore.SchedulerContentVersion()
		if err != nil {
			return err
		}
		tr.mu.RLock()
		contentUnchanged := tr.contentRevision == contentRevision
		tr.mu.RUnlock()
		if scriptsApplied && scenariosApplied && contentUnchanged && after == token {
			tr.schedulerContentToken = after
			tr.schedulerContentKnown = true
			return nil
		}
		token = after
	}
	tr.schedulerContentKnown = false
	return fmt.Errorf("scheduler content changed continuously while it was being refreshed; retry next sweep")
}

// repairLegacyStoredScenarioRuntime rewrites a stored row's bare [REDACTED]
// sentinels into their deferred references on reload. A row that still holds
// a literal credential is left as stored: reload has no provisioning context,
// and a reference to a secret that was never written would lose the value.
// Reads mask the literal, and the scenario's next save seals it through the
// normal save path (provision the secret, then store the reference). It
// reports whether it wrote the repaired row.
func (tr *TestRunner) repairLegacyStoredScenarioRuntime(scenario *storage.Scenario, scripts []storage.ScenarioScript, bindings []storage.ScenarioDataPoolBinding) (bool, error) {
	if tr == nil || scenario == nil {
		return false, nil
	}
	changed := false
	protectedRoot, rootValues, rootChanged, err := protectStoredRuntimeOverrideSecrets(
		scenario.ID, -1, nil, decodeStoredRuntimeSettings(scenario.RuntimeSettings),
	)
	rootHasLiterals := len(rootValues) > 0
	for name := range rootValues {
		rootValues[name] = ""
		delete(rootValues, name)
	}
	if err != nil {
		return false, &storedRuntimeRowError{owner: "scenario", err: err}
	}
	if rootChanged && !rootHasLiterals {
		scenario.RuntimeSettings = runtimeSettingsForStorage(protectedRoot)
		changed = true
	}
	for index := range scripts {
		protected, values, groupChanged, protectErr := protectStoredRuntimeOverrideSecrets(
			scenario.ID, index, nil, decodeStoredRuntimeSettings(scripts[index].RuntimeSettings),
		)
		groupHasLiterals := len(values) > 0
		for name := range values {
			values[name] = ""
			delete(values, name)
		}
		if protectErr != nil {
			return false, &storedRuntimeRowError{owner: fmt.Sprintf("group[%d]", index), err: protectErr}
		}
		if groupChanged && !groupHasLiterals {
			scripts[index].RuntimeSettings = runtimeSettingsForStorage(protected)
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	store, ok := tr.scenarioStore.(conditionalScenarioPersistence)
	if !ok {
		return false, errors.New("scenario persistence does not support conditional legacy runtime repair")
	}
	expectedUpdatedAt := scenario.UpdatedAt
	repaired, err := store.UpdateScenarioWithDataPoolBindingsIfUnchanged(
		scenario, scripts, append([]storage.ScenarioDataPoolBinding(nil), bindings...), expectedUpdatedAt,
	)
	if err != nil {
		return false, err
	}
	// When another writer won the CAS (repaired is false), the local copy is
	// already protected and the next bounded reload adopts the durable winner.
	return repaired, nil
}

// storedRuntimeIssueLog remembers, per scenario, what was last logged about
// its unusable stored runtime rows. Every reload rebuilds every scenario, so
// without it an HA follower would log the same row on each sweep.
type storedRuntimeIssueLog struct {
	mu     sync.Mutex
	logged map[string]string
}

// changed records fingerprint as the current state of kind for scenarioID
// and reports whether it differs from what was recorded before (so the
// caller logs it). An empty fingerprint means the row is usable again: it is
// forgotten, and a later problem logs again.
func (l *storedRuntimeIssueLog) changed(kind, scenarioID, fingerprint string) bool {
	key := kind + "\x00" + scenarioID
	l.mu.Lock()
	defer l.mu.Unlock()
	if fingerprint == "" {
		delete(l.logged, key)
		return false
	}
	if l.logged[key] == fingerprint {
		return false
	}
	if l.logged == nil {
		l.logged = map[string]string{}
	}
	l.logged[key] = fingerprint
	return true
}

// storedScenarioRowFingerprint identifies one stored version of a scenario
// together with what is wrong with it, so a saved change logs again.
func storedScenarioRowFingerprint(scenario *storage.Scenario, details ...string) string {
	parts := make([]string, 0, len(details)+1)
	if scenario != nil {
		parts = append(parts, scenario.UpdatedAt.UTC().Format(time.RFC3339Nano))
	}
	parts = append(parts, details...)
	return strings.Join(parts, "\x00")
}

// storedRuntimeRowError is a stored runtime settings row that cannot be
// protected on load (as opposed to a store failure while repairing it).
type storedRuntimeRowError struct {
	owner string
	err   error
}

func (e *storedRuntimeRowError) Error() string { return e.owner + ": " + e.err.Error() }
func (e *storedRuntimeRowError) Unwrap() error { return e.err }

func (tr *TestRunner) buildStoredScenario(scenario *storage.Scenario, scripts []storage.ScenarioScript) *StoredScenario {
	if scenario == nil {
		return nil
	}
	dataPools := []storage.ScenarioDataPoolBinding{}
	if tr.scenarioStore != nil {
		if bindings, err := tr.scenarioStore.ListScenarioDataPoolBindings(scenario.ID); err == nil {
			dataPools = bindings
		}
	}
	schedules := []*storage.ScenarioSchedule{}
	if tr.scenarioStore != nil {
		if storedSchedules, err := tr.scenarioStore.ListScenarioSchedules(scenario.ID); err == nil {
			for _, schedule := range storedSchedules {
				schedules = append(schedules, cloneScenarioSchedule(schedule))
			}
		}
	}
	return tr.buildStoredScenarioFromPartsLocked(scenario, scripts, dataPools, schedules)
}

func (tr *TestRunner) buildStoredScenarioFromPartsLocked(scenario *storage.Scenario, scripts []storage.ScenarioScript, dataPools []storage.ScenarioDataPoolBinding, schedules []*storage.ScenarioSchedule) *StoredScenario {
	if scenario == nil {
		return nil
	}
	refs := make([]ScenarioScriptRef, 0, len(scripts))
	projectID, _ := tr.storedScenarioProjectIDLocked(scenario, scripts)
	rootRuntime, rootUnreadable, rootDecodeErr := decodeStoredRuntimeSettingsChecked(scenario.RuntimeSettings)
	var runtimeIssues []string
	rootIssue := storedRuntimeSettingsIssue("scenario", rootRuntime, rootDecodeErr)
	if rootIssue != "" {
		runtimeIssues = append(runtimeIssues, rootIssue)
	}
	rootUnreadable = unusableStoredRuntimeRow(scenario.RuntimeSettings, rootUnreadable, rootIssue)
	for index, script := range scripts {
		groupRuntime, groupUnreadable, groupDecodeErr := decodeStoredRuntimeSettingsChecked(script.RuntimeSettings)
		groupIssue := storedRuntimeSettingsIssue(fmt.Sprintf("group[%d]", index), groupRuntime, groupDecodeErr)
		if groupIssue != "" {
			runtimeIssues = append(runtimeIssues, groupIssue)
		}
		groupUnreadable = unusableStoredRuntimeRow(script.RuntimeSettings, groupUnreadable, groupIssue)
		ref := ScenarioScriptRef{
			Order: script.Order, Name: script.Name, ScriptID: script.ScriptID, Role: script.Role,
			VUsers: script.VUsers, RampUp: script.RampUp, RampDown: script.RampDown,
			StartOffset: script.StartOffset,
			Stages:      cloneLoadStages(script.Stages), Iterations: script.Iterations,
			Initialization:               script.Initialization,
			RuntimeSettings:              groupRuntime,
			Assignment:                   decodeStoredGeneratorAssignment(script.Assignment),
			TransactionResponseTimeSLAMs: cloneFloat64Ptr(script.TransactionResponseTimeSLAMs),
			ParameterOverrides:           dsl.CloneParameterPatches(script.ParameterOverrides),
			unreadableRuntimeSettings:    groupUnreadable,
		}
		if stored, ok := tr.scripts[script.ScriptID]; ok {
			ref.ScriptName = stored.Name
			ref.Protocol = stored.Protocol
			if ref.Name == "" {
				ref.Name = stored.Name
			}
		}
		refs = append(refs, ref)
	}
	issueFingerprint := ""
	if len(runtimeIssues) > 0 {
		issueFingerprint = storedScenarioRowFingerprint(scenario, runtimeIssues...)
	}
	if tr.storedRuntimeIssueLog.changed("issues", scenario.ID, issueFingerprint) {
		for _, issue := range runtimeIssues {
			slog.Warn("stored scenario runtime settings cannot be used; the scenario cannot run until they are saved again", "scenario_id", scenario.ID, "issue", issue)
		}
	}
	return &StoredScenario{
		ID:                          scenario.ID,
		RefKey:                      scenario.RefKey,
		Name:                        scenario.Name,
		WorkloadShapeID:             scenario.WorkloadShapeID,
		ProjectID:                   projectID,
		Duration:                    scenario.Duration,
		StartDelay:                  scenario.StartDelay,
		TerminationMode:             scenario.TerminationMode,
		ScenarioMode:                normalizeScenarioMode(scenario.ScenarioMode),
		ScriptShakeout:              scenario.ScriptShakeout,
		ResourceBaseline:            scenario.ResourceBaseline,
		Assignment:                  decodeStoredGeneratorAssignment(scenario.Assignment),
		GoalConfig:                  decodeStoredGoalConfig(scenario.GoalConfig),
		TrafficProfile:              decodeStoredTrafficProfile(scenario.TrafficProfile),
		RuntimeSettings:             rootRuntime,
		JointEvidence:               decodeStoredJointEvidence(scenario.JointEvidence),
		TelemetryAcceptancePolicyID: scenario.TelemetryAcceptancePolicyID,
		TelemetryBudgetPolicyID:     scenario.TelemetryBudgetPolicyID,
		Scripts:                     refs,
		Schedules:                   schedules,
		DataPools:                   dataPools,
		ArchivedAt:                  scenario.ArchivedAt,
		CreatedAt:                   scenario.CreatedAt,
		UpdatedAt:                   scenario.UpdatedAt,
		ScriptCount:                 len(refs),
		RuntimeSettingsIssues:       runtimeIssues,
		unreadableRuntimeSettings:   rootUnreadable,
	}
}

// storedScenarioProjectIDLocked is a stored scenario's project: its
// scenarios.project_id column (data-model remediation WP4.2), so a scenario
// with no scripts keeps its project. Only a store that does not keep the
// column (an in-memory test double) returns a scenario without one; its
// cached scripts' project stands in then ("" and false when they name none
// or span projects).
func (tr *TestRunner) storedScenarioProjectIDLocked(scenario *storage.Scenario, scripts []storage.ScenarioScript) (string, bool) {
	if scenario != nil && strings.TrimSpace(scenario.ProjectID) != "" {
		return normalizeProjectID(scenario.ProjectID), true
	}
	return tr.scenarioProjectIDFromScriptsLocked(scripts)
}

func (tr *TestRunner) scenarioProjectIDFromScriptsLocked(scripts []storage.ScenarioScript) (string, bool) {
	projectID := ""
	for _, scenarioScript := range scripts {
		stored, ok := tr.scripts[scenarioScript.ScriptID]
		if !ok || stored == nil {
			continue
		}
		candidate := normalizeProjectID(stored.ProjectID)
		if projectID == "" {
			projectID = candidate
			continue
		}
		if candidate != projectID {
			return "", false
		}
	}
	if projectID == "" {
		return "", false
	}
	return projectID, true
}

func (tr *TestRunner) loadStoredTests() {
	if tr.testStore == nil {
		return
	}
	// A booting follower starts its run change cursor at the revision read
	// before the scan, so its first refresh applies only what changed since.
	reader, _ := tr.testStore.(runChangeLogReader)
	bootStartedAt := time.Now()
	var head storage.RunChangeHead
	headErr := errors.New("no run change log")
	if reader != nil && tr.leadership != nil {
		head, headErr = reader.GetRunChangeHead()
	}
	tests, err := tr.testStore.ListTests(storage.AllProjects, nil)
	if err != nil {
		return
	}
	if headErr == nil {
		defer func() {
			if tr.leadership != nil {
				tr.runChangeSync = runChangeCursor{valid: true, revision: head.Revision, fullAt: bootStartedAt}
			}
		}()
	}
	quotaByTestID := tr.loadActiveQuotaReservationsForRecords(tests)
	for start := 0; start < len(tests); start += storedHydrationBatchSize {
		batch := tests[start:min(start+storedHydrationBatchSize, len(tests))]
		prefetch := tr.prefetchStoredRunHydration(batch)
		for _, record := range batch {
			managedTest := managedTestFromRecord(record)
			applyQuotaReservationSnapshotToManagedTest(managedTest, quotaByTestID[record.ID])
			if isTerminalTestStatus(managedTest.Status) {
				trimTerminalManagedTestRuntime(managedTest)
			} else if err := tr.restoreManagedTestRuntimeAndRepair(managedTest); err != nil {
				managedTest.runtimeHydrationError = err.Error()
				slog.Error("failed to restore stored test runtime", "test_id", managedTest.ID, "error", err)
			}
			// Marking an interrupted run FAILED is a leader-only mutation: a booting
			// non-leader (HA standby) must not clobber the active leader's live runs
			// in the shared database. The eventual leader reconciles on acquisition.
			if tr.isExecutionLeader() {
				if err := tr.reconcileStoredActiveTestFrom(managedTest, prefetch); err != nil {
					slog.Error("failed to reconcile stored active test", "test_id", managedTest.ID, "error", err)
				}
			}
			if isTerminalTestStatus(managedTest.Status) {
				tr.loadStoredTerminalTestSummary(managedTest)
			} else {
				tr.loadStoredTestHistoryFrom(managedTest, prefetch)
			}
			tr.loadStoredTestArchiveFrom(managedTest, prefetch)
			tr.tests[record.ID] = managedTest
		}
	}
}

// reloadStoredTests refreshes the in-memory test map from the database when this
// replica acquires execution leadership. Unlike loadStoredTests (boot, single
// threaded), it runs concurrently with API readers, so map mutation is locked.
// Tests this replica is actively running are left untouched; everything else is
// re-hydrated so a failover leader sees runs and queued work created elsewhere.
const haTestRefreshInterval = 250 * time.Millisecond

func (tr *TestRunner) reloadStoredTests() error {
	if tr.testStore == nil {
		return nil
	}
	tr.testReloadMu.Lock()
	defer tr.testReloadMu.Unlock()
	return tr.reloadStoredTestsLocked()
}

// activeTestRecordLister is the optional store capability behind
// reloadActiveStoredTests.
type activeTestRecordLister interface {
	ListTestsByStatus(statuses []string) ([]*storage.TestRecord, error)
}

// reloadActiveStatuses are the stored statuses reconcileStoredActiveTest
// handles: every run that may still own live execution.
var reloadActiveStatuses = []string{"INITIALIZING", "SHAKEOUT", "RUNNING", "PAUSED", "STOPPING"}

// reloadActiveStoredTests refreshes and reconciles only the stored runs that
// may still own live execution. A successor runs it first so run adoption is
// not delayed by hydrating every historical run (history and archives can sit
// in object storage); the full reload follows. It reports false when the store
// cannot list by status, in which case the caller keeps the full-reload order.
func (tr *TestRunner) reloadActiveStoredTests() (bool, error) {
	if tr.testStore == nil {
		return false, nil
	}
	if _, ok := tr.testStore.(activeTestRecordLister); !ok {
		return false, nil
	}
	tr.testReloadMu.Lock()
	defer tr.testReloadMu.Unlock()
	return true, tr.reloadStoredTestSnapshotLocked(true)
}

// appendStaleActiveRecordsLocked adds the current stored row of every
// in-memory run that looks active, has no live runtime in this execution
// epoch, and is missing from an active-only listing. It returns the ids it
// looked up; a looked-up id with no row is left for the caller to prune.
func (tr *TestRunner) appendStaleActiveRecordsLocked(records []*storage.TestRecord, executionFence string) ([]*storage.TestRecord, map[string]bool, error) {
	listed := make(map[string]bool, len(records))
	for _, record := range records {
		if record != nil {
			listed[record.ID] = true
		}
	}
	stale := make(map[string]bool)
	tr.mu.RLock()
	for id, test := range tr.tests {
		if test == nil || listed[id] || liveTestRuntimeForExecutionEpoch(test, tr.durableExecutionFence, executionFence) {
			continue
		}
		for _, status := range reloadActiveStatuses {
			if test.Status == status {
				stale[id] = true
				break
			}
		}
	}
	tr.mu.RUnlock()
	reread, err := tr.rereadStoredTests(stale)
	if err != nil {
		return nil, nil, err
	}
	return append(records, reread...), stale, nil
}

// rereadStoredTests reads the current rows of the runs in ids; a run with no
// row is left out.
func (tr *TestRunner) rereadStoredTests(ids map[string]bool) ([]*storage.TestRecord, error) {
	records := make([]*storage.TestRecord, 0, len(ids))
	for id := range ids {
		record, err := tr.testStore.GetTest(id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("re-read stored test %s: %w", id, err)
		}
		if record != nil {
			records = append(records, record)
		}
	}
	return records, nil
}

// reloadStoredTestsLocked performs the durable reconciliation while the caller
// holds testReloadMu. Keeping the implementation separate lets follower reads
// make their freshness decision and perform the refresh atomically, preventing
// a burst of waiters from each repeating the same full scan.
func (tr *TestRunner) reloadStoredTestsLocked() error {
	return tr.reloadStoredTestSnapshotLocked(false)
}

// runChangeLogReader is the optional store capability behind incremental
// follower refreshes (data-model remediation WP5.4).
type runChangeLogReader interface {
	GetRunChangeHead() (storage.RunChangeHead, error)
	ListRunChangesAfter(after int64, limit int) ([]storage.RunChange, error)
	GetTestsByIDs(ids []string) ([]*storage.TestRecord, error)
}

const (
	// runChangeReconcileInterval bounds how long a follower trusts its run
	// change cursor before a full reload reconciles it.
	runChangeReconcileInterval = 5 * time.Minute
	// runChangeMaxPending is the most log rows one incremental refresh
	// applies; more falls back to a full reload.
	runChangeMaxPending = 5000
)

// runChangeCursor is a follower's position in the run change log. testReloadMu
// guards it.
type runChangeCursor struct {
	valid    bool
	revision int64
	// fullAt is when the full reload the cursor started from began.
	fullAt time.Time
	// retry are runs an earlier refresh, incremental or full, left alone (a
	// live runtime or a passive operation owned them, or a run deleted from
	// the store still ran here), read by id on every refresh until applied.
	// An idle refresh is therefore 1 statement (the head), and 2 while any
	// run is in retry. A run whose runtime snapshot needs repair or whose
	// hydration failed is not retried here: its next row change or the
	// periodic reconcile reloads it.
	retry []string
}

// refreshStoredTestsForFollowerLocked brings a follower's runs up to date.
// With a valid cursor it reads only the runs logged since; otherwise, and
// whenever the log cannot answer (a store without it, a cursor behind the
// pruned horizon, more than runChangeMaxPending entries, the periodic
// reconcile), it reloads in full and starts a cursor at the revision it read
// before the full scan. The caller holds testReloadMu.
func (tr *TestRunner) refreshStoredTestsForFollowerLocked() error {
	reader, ok := tr.testStore.(runChangeLogReader)
	if !ok {
		_, err := tr.reloadStoredTestSnapshotForReadRefreshLocked()
		return err
	}
	if tr.runChangeSync.valid && time.Since(tr.runChangeSync.fullAt) < runChangeReconcileInterval {
		applied, err := tr.applyRunChangesLocked(reader)
		if err != nil {
			tr.runChangeSync = runChangeCursor{}
			return err
		}
		if applied {
			return nil
		}
	}
	return tr.reloadStoredTestsFromRunChangeHeadLocked(reader)
}

// reloadStoredTestsFromRunChangeHeadLocked is the full reload that (re)starts
// the cursor. The head is read before the scan, so a write committed during
// the scan is applied again by the next incremental refresh.
func (tr *TestRunner) reloadStoredTestsFromRunChangeHeadLocked(reader runChangeLogReader) error {
	tr.runChangeSync = runChangeCursor{}
	startedAt := time.Now()
	head, headErr := reader.GetRunChangeHead()
	deferred, err := tr.reloadStoredTestSnapshotForReadRefreshLocked()
	if err != nil {
		return err
	}
	if headErr != nil {
		slog.Warn("failed to read the run change revision; the next refresh reloads every run", "error", headErr)
		return nil
	}
	// The runs the reload left alone are read again by the next refresh,
	// as an incremental refresh's are.
	tr.runChangeSync = runChangeCursor{valid: true, revision: head.Revision, fullAt: startedAt, retry: deferred}
	return nil
}

// applyRunChangesLocked applies the runs logged past the cursor. An idle
// refresh is one statement (the head). It reports false, having changed
// nothing, when only a full reload can answer.
func (tr *TestRunner) applyRunChangesLocked(reader runChangeLogReader) (bool, error) {
	cursor := tr.runChangeSync
	head, err := reader.GetRunChangeHead()
	if err != nil {
		return false, err
	}
	if head.Revision == cursor.revision && len(cursor.retry) == 0 {
		return true, nil
	}
	if cursor.revision < head.PrunedThrough || cursor.revision > head.Revision {
		return false, nil
	}
	ids := make([]string, 0, len(cursor.retry))
	requested := make(map[string]bool, len(cursor.retry))
	request := func(id string) {
		if !requested[id] {
			requested[id] = true
			ids = append(ids, id)
		}
	}
	for _, id := range cursor.retry {
		request(id)
	}
	next := cursor.revision
	if head.Revision > cursor.revision {
		changes, err := reader.ListRunChangesAfter(cursor.revision, runChangeMaxPending+1)
		if err != nil {
			return false, err
		}
		if len(changes) > runChangeMaxPending {
			return false, nil
		}
		// The log is dense: every revision past the cursor up to the head
		// has a row. A missing one was pruned after the head was read.
		for _, change := range changes {
			switch change.Revision {
			case next + 1:
				next++
			case next:
			default:
				return false, nil
			}
			request(change.TestID)
		}
		if next < head.Revision {
			return false, nil
		}
	}
	readSeq := tr.grantStateSeq.Load()
	records, err := reader.GetTestsByIDs(ids)
	if err != nil {
		return false, err
	}
	leaderAtStart := tr.holdsExecutionLeadership()
	// A run whose row is gone (a delete entry, or a row deleted after its
	// upsert entry) goes through the vanished-run handling; the by-id read
	// is the confirmation.
	deferred, err := tr.applyStoredTestRecordsLocked(records, storedTestApplyScope{
		limitDeletes:         true,
		deleteCandidates:     requested,
		missingConfirmed:     true,
		readRefresh:          true,
		grantStateReadSeq:    readSeq,
		hasGrantStateReadSeq: true,
	},
		leaderAtStart, tr.currentExecutionFenceToken())
	if err != nil {
		return false, err
	}
	tr.runChangeSync = runChangeCursor{valid: true, revision: next, fullAt: cursor.fullAt, retry: deferred}
	return true, nil
}

// reloadStoredTestSnapshotLocked refreshes from the full table, or with
// activeOnly from the rows that may still own live execution. An active-only
// snapshot also re-reads every in-memory run that still looks active without a
// live runtime here: a copy left by an earlier term or a follower refresh may
// have finished or been deleted since, and run adoption must never act on it.
// It prunes only those re-read runs whose rows are gone.
func (tr *TestRunner) reloadStoredTestSnapshotLocked(activeOnly bool) error {
	_, err := tr.reloadStoredTestSnapshotDeferredLocked(activeOnly)
	return err
}

// reloadStoredTestSnapshotDeferredLocked is reloadStoredTestSnapshotLocked
// that also returns the runs it left alone because a live runtime or a
// passive operation owned them (applyStoredTestRecordsLocked), so a follower
// can read them again after a full reload.
func (tr *TestRunner) reloadStoredTestSnapshotDeferredLocked(activeOnly bool) ([]string, error) {
	return tr.reloadStoredTestSnapshotWithScopeLocked(activeOnly, false)
}

func (tr *TestRunner) reloadStoredTestSnapshotForReadRefreshLocked() ([]string, error) {
	return tr.reloadStoredTestSnapshotWithScopeLocked(false, true)
}

func (tr *TestRunner) reloadStoredTestSnapshotWithScopeLocked(activeOnly bool, readRefresh bool) ([]string, error) {
	if tr.testStore == nil {
		return nil, nil
	}
	leaderAtStart := tr.holdsExecutionLeadership()
	executionFenceAtStart := tr.currentExecutionFenceToken()
	if leaderAtStart && !readRefresh {
		// A leader never refreshes from the run change log during leadership
		// reload, so a cursor kept from an earlier follower term would skip
		// whatever changed while this replica led: the next refresh reloads in full.
		tr.runChangeSync = runChangeCursor{}
	}
	readSeq := tr.grantStateSeq.Load()
	var records []*storage.TestRecord
	var err error
	if lister, ok := tr.testStore.(activeTestRecordLister); activeOnly && ok {
		records, err = lister.ListTestsByStatus(reloadActiveStatuses)
	} else if activeOnly {
		return nil, nil
	} else {
		records, err = tr.testStore.ListTests(storage.AllProjects, nil)
	}
	if err != nil {
		return nil, err
	}
	var staleActive map[string]bool
	if activeOnly {
		if records, staleActive, err = tr.appendStaleActiveRecordsLocked(records, executionFenceAtStart); err != nil {
			return nil, err
		}
	}
	scope := storedTestApplyScope{
		limitDeletes:         activeOnly,
		deleteCandidates:     staleActive,
		readRefresh:          readRefresh,
		grantStateReadSeq:    readSeq,
		hasGrantStateReadSeq: true,
	}
	if leaderAtStart && !activeOnly && !readRefresh {
		scope.refusedReads = make(map[string]bool)
	}
	deferred, err := tr.applyStoredTestRecordsLocked(records, scope, leaderAtStart, executionFenceAtStart)
	if err != nil || len(scope.refusedReads) == 0 {
		return deferred, err
	}
	// Nothing reads a refused run again for a leader, and its row can be newer
	// than the one in memory: a request that began earlier may have stored an
	// older row while the list was read. Read those runs once more.
	readSeq = tr.grantStateSeq.Load()
	if records, err = tr.rereadStoredTests(scope.refusedReads); err != nil {
		return nil, err
	}
	again, err := tr.applyStoredTestRecordsLocked(records, storedTestApplyScope{
		limitDeletes:         true,
		deleteCandidates:     scope.refusedReads,
		grantStateReadSeq:    readSeq,
		hasGrantStateReadSeq: true,
	}, leaderAtStart, executionFenceAtStart)
	return append(deferred, again...), err
}

// storedTestApplyScope says which in-memory runs an applied snapshot may
// remove.
type storedTestApplyScope struct {
	// limitDeletes limits removal to deleteCandidates; otherwise every run the
	// snapshot does not hold is a candidate (a full listing).
	limitDeletes     bool
	deleteCandidates map[string]bool
	// missingConfirmed: the snapshot read every candidate by id, so a
	// candidate it does not hold has no row and needs no second read.
	missingConfirmed bool
	// readRefresh updates foreign-slot/follower views while preserving the
	// local leader's in-memory state for runs owned by its own execution slot.
	readRefresh          bool
	grantStateReadSeq    uint64
	hasGrantStateReadSeq bool
	// refusedReads, when set, collects the runs whose row was refused only as
	// older than the run in memory; they are then not among the deferred ones.
	refusedReads map[string]bool
}

// applyStoredTestRecordsLocked applies a durable snapshot of runs to the
// in-memory map through the per-record path, then removes the candidate runs
// the snapshot does not hold. It returns the ids it left alone for now
// because a live runtime or a passive operation owns them, so an
// incremental refresh can read them again.
func (tr *TestRunner) applyStoredTestRecordsLocked(records []*storage.TestRecord, scope storedTestApplyScope, leaderAtStart bool, executionFenceAtStart string) ([]string, error) {
	var ownerSlotChanged bool
	defer func() {
		if ownerSlotChanged {
			tr.notifyFanoutStateChanged()
		}
	}()
	var deferred []string
	deferRun := func(id string, refusedRead bool) {
		if refusedRead && scope.refusedReads != nil {
			scope.refusedReads[id] = true
			return
		}
		deferred = append(deferred, id)
	}
	sameExecutionEpoch := func() bool {
		if tr.holdsExecutionLeadership() != leaderAtStart {
			return false
		}
		return !tr.durableExecutionFence || tr.currentExecutionFenceToken() == executionFenceAtStart
	}
	ownSlot := tr.runnerExecutionSlot()
	quotaByTestID := tr.loadActiveQuotaReservationsForRecords(records)
	seen := make(map[string]struct{}, len(records))
	var prefetch *storedRunPrefetch
	for index, record := range records {
		if index%storedHydrationBatchSize == 0 {
			// Read the newest history points and archive rows of the next
			// batch's runs that will be hydrated (not reused, not live here)
			// set-based. An active run's window, and a run whose decision
			// changes before its turn, read per row.
			prefetch = tr.prefetchStoredRunHydration(tr.reloadHydrationCandidatesWithScope(records[index:min(index+storedHydrationBatchSize, len(records))], executionFenceAtStart, scope.readRefresh && leaderAtStart, ownSlot, scope))
		}
		if record == nil || strings.TrimSpace(record.ID) == "" {
			continue
		}
		if !sameExecutionEpoch() {
			return nil, fmt.Errorf("execution leadership changed while reloading tests")
		}
		// ListTests is the durable snapshot for this refresh. Re-reading every row
		// with GetTest turned each follower poll into an avoidable N+1 query burst;
		// a concurrent change is picked up by the next bounded refresh.
		seen[record.ID] = struct{}{}
		tr.mu.RLock()
		existingForSlot := tr.tests[record.ID]
		if scope.readRefresh && leaderAtStart && recordExclusivelyOwnedBySlot(record, ownSlot) && managedTestExclusivelyOwnedBySlot(existingForSlot, ownSlot) {
			folderChanged := !stringPtrEqual(existingForSlot.FolderID, record.FolderID)
			tr.mu.RUnlock()
			if folderChanged {
				tr.mu.Lock()
				if cur := tr.tests[record.ID]; cur != nil && managedTestExclusivelyOwnedBySlot(cur, ownSlot) && sameStoredTestIdentity(cur, record) {
					cur.FolderID = cloneStringPtr(record.FolderID)
				}
				tr.mu.Unlock()
			}
			continue
		}
		decision := tr.storedTestReloadDecisionLockedWithScope(record, executionFenceAtStart, scope)
		tr.mu.RUnlock()
		liveLocally, pendingStopProof := decision.liveLocally, decision.pendingStopProof
		passiveOperationInFlight, reuseReplicaState, retryHydration := decision.passiveOperationInFlight, decision.reuseReplicaState, decision.retryHydration
		if liveLocally || passiveOperationInFlight {
			deferRun(record.ID, decision.refusedRead)
			continue
		}
		managedTest := managedTestFromRecord(record)
		applyQuotaReservationSnapshotToManagedTest(managedTest, quotaByTestID[record.ID])
		if isTerminalTestStatus(managedTest.Status) {
			trimTerminalManagedTestRuntime(managedTest)
		} else if !reuseReplicaState || retryHydration {
			if err := tr.restoreManagedTestRuntimeAndRepair(managedTest); err != nil {
				managedTest.runtimeHydrationError = err.Error()
				slog.Error("failed to restore reloaded test runtime", "test_id", managedTest.ID, "error", err)
			}
		}
		if isTerminalTestStatus(managedTest.Status) {
			trimTerminalManagedTestRuntime(managedTest)
		}
		if leaderAtStart && !scope.readRefresh && sameExecutionEpoch() && !pendingStopProof && !decision.evacuationInFlight {
			if err := tr.reconcileStoredActiveTestFrom(managedTest, prefetch); err != nil {
				return nil, fmt.Errorf("reconcile stored active test %s: %w", managedTest.ID, err)
			}
		}
		reconciledTerminal := !isTerminalTestStatus(record.Status) && isTerminalTestStatus(managedTest.Status)
		terminalSummary := managedTest.storedTerminalSummary
		// Rich history and archive materialization can be large and may touch
		// object storage. Hydrate them only for a genuinely new/reused identity;
		// unchanged replicas retain their already-loaded immutable snapshots.
		if !reuseReplicaState || decision.newlyTerminal || reconciledTerminal {
			if isTerminalTestStatus(managedTest.Status) {
				tr.loadStoredTerminalTestSummary(managedTest)
			} else if !reuseReplicaState {
				tr.loadStoredTestHistoryFrom(managedTest, prefetch)
			}
			if archive, found, loadErr := tr.loadRunArchiveFrom(managedTest.ID, prefetch); loadErr != nil {
				slog.Warn("failed to load stored test archive", "test_id", managedTest.ID, "error", loadErr)
			} else if found && storedArchiveCatalogAvailable(archive) {
				managedTest.Archive = archive
			}
		}
		var (
			epochLost                bool
			deferRecord              bool
			refusedRead              bool
			inPlaceTerminalInWindow  bool
			insertedTerminalInWindow bool
		)
		func() {
			// Acquire per-run continuityCAS before tr.mu so reload cannot race
			// past an in-flight off-lock checkpoint CAS.
			unlockCAS := tr.lockContinuityCAS(record.ID)
			defer unlockCAS()
			tr.mu.Lock()
			defer tr.mu.Unlock()
			// Re-check liveness under the write lock: startManagedTestRun may have begun
			// a run for this ID in the window since the RLock above. Overwriting it with
			// the DB-hydrated copy (cancel == nil) would detach the running goroutine's
			// cancel func, so a later Stop/Abort could never stop the run.
			if !sameExecutionEpoch() {
				epochLost = true
				return
			}
			current, currentOK := tr.tests[record.ID]
			if scope.readRefresh && leaderAtStart && recordExclusivelyOwnedBySlot(record, ownSlot) && currentOK && managedTestExclusivelyOwnedBySlot(current, ownSlot) {
				return
			}
			if currentOK && current != nil {
				ownedHere := liveTestRuntimeForExecutionEpoch(current, tr.durableExecutionFence, executionFenceAtStart) || current.passiveOperationToken != "" ||
					runAdoptionPassInFlightLocked(current)
				if ownedHere || staleOrInFlightGrantRead(current, record, scope) {
					// A Phase A pass owns the object, or the row predates a newer term
					// recorded on it: read it again later, never apply or replace now.
					deferRecord, refusedRead = true, !ownedHere
					return
				}
			}
			if currentOK && current != nil && sameStoredTestIncarnation(current, record) && isTerminalTestStatus(current.Status) && !isTerminalTestStatus(managedTest.Status) {
				return
			}
			priorEpochPassiveFence := currentOK && sameStoredTestIdentity(current, record) && passiveExecutionFenceReleasable(current) && current.executionFence != "" && current.executionFence != executionFenceAtStart
			lostTermFence := currentOK && sameStoredTestIdentity(current, record) && lostTermExecutionFence(current, executionFenceAtStart)
			pendingStopProof = currentOK && sameStoredTestIdentity(current, record) && tr.pendingStopProofHandleForExecutionEpoch(current, executionFenceAtStart)
			evacActive := currentOK && sameStoredTestIdentity(current, record) && sameEpochEvacuationInFlightLocked(current, tr.durableExecutionFence, executionFenceAtStart)
			if currentOK && sameStoredTestIdentity(current, record) &&
				((current.cancel == nil && current.executionCtx == nil) || pendingStopProof || evacActive) && !priorEpochPassiveFence && !lostTermFence {
				oldRefKey := current.RefKey
				// A stop-proof worker or active evacuation owns this same-term runtime
				// even after local renewal cancels. ListTests may have read the row
				// before STOPPING, force-stop proofs, or stop_at continuity flags were
				// persisted; preserve that newer local safety state while refreshing
				// the durable row's other fields on the same object.
				status, stopReason, checkpoint := current.Status, current.Error, current.continuityCheckpoint
				stopAtFallback, stopAtTriggered := current.stopAtDurationAdjustFallback, current.stopAtTriggered
				stopAtDirty, continuitySeq := current.stopAtContinuityDirty, current.continuityStateSeq
				sameEpochOwner := leaderAtStart && (!tr.durableExecutionFence || (executionFenceAtStart != "" && current.executionFence == executionFenceAtStart))
				newerLocalContinuity := false
				if !isTerminalTestStatus(managedTest.Status) && sameEpochOwner {
					newerLocalContinuity = stopAtDirty || (scope.hasGrantStateReadSeq && scope.grantStateReadSeq < continuitySeq)
					if !newerLocalContinuity && !scope.hasGrantStateReadSeq && checkpoint != "" && managedTest.continuityCheckpoint != "" {
						if stamped, changed, ok := stampStopAtFlagsOnCheckpointJSON(managedTest.continuityCheckpoint, stopAtFallback, stopAtTriggered); ok && changed && stamped == checkpoint {
							newerLocalContinuity = true
						}
					}
				}
				// An interrupted-evacuation hold may also have written STOPPING in
				// this term after ListTests read the row RUNNING or PAUSED under the
				// same journal. Keep that newer hold: STOPPING never returns to
				// running. A STOPPING that was never written in this term, such as
				// an uncertain evacuation whose save failed, follows the row.
				heldEvacuation := status == "STOPPING" && strings.HasPrefix(stopReason, uncertainEvacuationReasonPrefix) &&
					executionFenceAtStart != "" && current.evacuationHoldOwner == executionFenceAtStart &&
					(managedTest.Status == "RUNNING" || managedTest.Status == "PAUSED") &&
					checkpoint == managedTest.continuityCheckpoint && interruptedRunEvacuation(checkpoint)
				// So may an interrupted-run hold of a run this term failed to adopt
				// (holdInterruptedDistributedRun), which this term's fence wrote.
				heldInterrupted := status == "STOPPING" && hasInterruptedDistributedStopReason(stopReason) &&
					executionFenceAtStart != "" && current.executionFence == executionFenceAtStart &&
					!hasInterruptedDistributedStopReason(managedTest.Error) && runAdoptionStatus(managedTest.Status)
				prevOwnerSlot := managedTestEffectiveOwnerSlot(current)
				prevStatus := current.Status
				prevSlot := current.executionSlot
				prevDurGen := current.durableExecutionGeneration
				prevPS := managedTestEffectivePlacementState(current)
				prevGrantID := current.grantID
				applyStoredManagedTestSnapshot(current, managedTest)
				tr.bumpGrantStateSeqIfGenerationTrackedLocked(current, prevStatus, prevSlot, prevDurGen, prevPS, prevGrantID)
				if managedTestEffectiveOwnerSlot(current) != prevOwnerSlot {
					ownerSlotChanged = true
				}
				if (pendingStopProof || heldEvacuation || heldInterrupted) && !isTerminalTestStatus(managedTest.Status) {
					current.Status, current.Error = status, stopReason
					setContinuityCheckpointLocked(current, checkpoint)
					current.stopAtDurationAdjustFallback, current.stopAtTriggered = stopAtFallback, stopAtTriggered
					current.stopAtContinuityDirty, current.continuityStateSeq = stopAtDirty, max(current.continuityStateSeq, continuitySeq)
				} else if (evacActive || newerLocalContinuity) && !isTerminalTestStatus(managedTest.Status) {
					setContinuityCheckpointLocked(current, checkpoint)
					current.stopAtDurationAdjustFallback, current.stopAtTriggered = stopAtFallback, stopAtTriggered
					current.stopAtContinuityDirty, current.continuityStateSeq = stopAtDirty, max(current.continuityStateSeq, continuitySeq)
				} else if continuitySeq > current.continuityStateSeq {
					current.continuityStateSeq = continuitySeq
				}
				if (!reuseReplicaState || retryHydration) && !isTerminalTestStatus(managedTest.Status) {
					if managedTest.runtimeHydrationError == "" {
						current.Groups = managedTest.Groups
						current.groupSpecs = managedTest.groupSpecs
						current.runtimeHydrationError = ""
						current.runtimeSnapshotRepairRequired = managedTest.runtimeSnapshotRepairRequired
					} else if !reuseReplicaState {
						current.Groups = managedTest.Groups
						current.groupSpecs = nil
						current.runtimeHydrationError = managedTest.runtimeHydrationError
						current.runtimeSnapshotRepairRequired = managedTest.runtimeSnapshotRepairRequired
					}
					if current.StartAuthorization == nil || current.StartAuthorization.ScriptShakeoutPass == nil {
						current.validatedScriptShakeoutPass = ""
						current.validatedScriptShakeoutTerm = executionLeaseTerm{}
					}
					current.pinnedSecrets.invalidate(false)
				}
				if isTerminalTestStatus(current.Status) {
					// A replica that held the run active (a follower, or a
					// follower now promoted) serves the summary the finishing
					// controller stored, not the window it last saw.
					if !isTerminalTestStatus(status) {
						applyStoredTerminalRunSummary(current, terminalSummary)
						current.storedTerminalSummary = ""
						if managedTest.Archive != nil {
							current.Archive = managedTest.Archive
							if tr.archives == nil {
								tr.archives = make(map[string]*storage.RunArchiveRecord)
							}
							tr.archives[record.ID] = managedTest.Archive
						}
						tr.forgetRunSnapshotWriteStateLocked(record.ID)
						tr.archiveReadCaches().forgetRunArchiveCache(record.ID)
						deleteGroupMetricsHistoryCache(record.ID)
						if tr.storedHistoryCache != nil {
							tr.storedHistoryCache.deleteTest(record.ID)
						}
					}
					compactTerminalManagedTestLocked(current)
				}
				if oldRefKey != current.RefKey {
					tr.removeRefKeyLocked(oldRefKey)
				}
				tr.observeAndIndexRefKeyLocked(current.RefKey, current.ID)
				inPlaceTerminalInWindow = isTerminalTestStatus(current.Status) && managedTestEffectivePlacementState(current) == "in_window"
				return
			}
			prevOwnerSlot := -1
			prevStatus, prevSlot, prevDurGen, prevPS, prevGrantID := "", -1, uint64(0), "", ""
			if currentOK && current != nil {
				prevStatus = current.Status
				prevSlot = current.executionSlot
				prevDurGen = current.durableExecutionGeneration
				prevPS = managedTestEffectivePlacementState(current)
				prevGrantID = current.grantID
				preserveLastGrantIDLocked(managedTest, current, record)
				if sameStoredTestIdentity(current, record) && !priorEpochPassiveFence && !lostTermFence && !isTerminalTestStatus(managedTest.Status) {
					sameEpochOwner := leaderAtStart && (!tr.durableExecutionFence || (executionFenceAtStart != "" && current.executionFence == executionFenceAtStart))
					newerLocalContinuity := sameEpochOwner && (current.stopAtContinuityDirty || (scope.hasGrantStateReadSeq && scope.grantStateReadSeq < current.continuityStateSeq))
					if !newerLocalContinuity && !scope.hasGrantStateReadSeq && sameEpochOwner && current.continuityCheckpoint != "" && managedTest.continuityCheckpoint != "" {
						if stamped, changed, ok := stampStopAtFlagsOnCheckpointJSON(managedTest.continuityCheckpoint, current.stopAtDurationAdjustFallback, current.stopAtTriggered); ok && changed && stamped == current.continuityCheckpoint {
							newerLocalContinuity = true
						}
					}
					if newerLocalContinuity {
						setContinuityCheckpointLocked(managedTest, current.continuityCheckpoint)
						managedTest.stopAtDurationAdjustFallback = current.stopAtDurationAdjustFallback
						managedTest.stopAtTriggered = current.stopAtTriggered
						managedTest.stopAtContinuityDirty = current.stopAtContinuityDirty
						managedTest.continuityStateSeq = max(managedTest.continuityStateSeq, current.continuityStateSeq)
					} else if current.continuityStateSeq > managedTest.continuityStateSeq {
						managedTest.continuityStateSeq = current.continuityStateSeq
					}
				}
				prevOwnerSlot = managedTestEffectiveOwnerSlot(current)
				tr.removeRefKeyLocked(current.RefKey)
				tr.forgetRunSnapshotWriteStateLocked(record.ID)
				tr.archiveReadCaches().forgetRunArchiveCache(record.ID)
				deleteGroupMetricsHistoryCache(record.ID)
				if tr.storedHistoryCache != nil {
					tr.storedHistoryCache.deleteTest(record.ID)
				}
			} else {
				managedTest.lastGrantID = strings.TrimSpace(managedTest.grantID)
				recordPreWindowGrantIDLocked(managedTest, managedTest.grantID)
			}
			tr.bumpGrantStateSeqIfGenerationTrackedLocked(managedTest, prevStatus, prevSlot, prevDurGen, prevPS, prevGrantID)
			tr.tests[record.ID] = managedTest
			if managedTest.Archive != nil {
				tr.archives[record.ID] = managedTest.Archive
			} else {
				delete(tr.archives, record.ID)
			}
			tr.observeAndIndexRefKeyLocked(managedTest.RefKey, managedTest.ID)
			if managedTestEffectiveOwnerSlot(managedTest) != prevOwnerSlot {
				ownerSlotChanged = true
			}
			insertedTerminalInWindow = isTerminalTestStatus(managedTest.Status) && managedTestEffectivePlacementState(managedTest) == "in_window"
		}()
		if epochLost {
			return nil, fmt.Errorf("execution leadership changed while reloading tests")
		}
		if deferRecord {
			deferRun(record.ID, refusedRead)
			continue
		}
		if inPlaceTerminalInWindow || insertedTerminalInWindow {
			tr.closeTerminalArchivePlacementWindowIfResolved(record.ID)
		}
	}
	tr.mu.RLock()
	deleteCandidates := make(map[string]*ManagedTest)
	for id, current := range tr.tests {
		if _, ok := seen[id]; ok {
			continue
		}
		if scope.limitDeletes && !scope.deleteCandidates[id] {
			continue
		}
		if liveTestRuntimeForExecutionEpoch(current, tr.durableExecutionFence, executionFenceAtStart) ||
			sameEpochEvacuationInFlightLocked(current, tr.durableExecutionFence, executionFenceAtStart) ||
			(current != nil && current.passiveOperationToken != "") ||
			runAdoptionPassInFlightLocked(current) {
			// A run gone from the snapshot that still runs here, or that a
			// Phase A pass is adopting, is removed once its runtime or the pass
			// ends: read it again then.
			deferred = append(deferred, id)
			continue
		}
		deleteCandidates[id] = current
	}
	tr.mu.RUnlock()
	for id, candidate := range deleteCandidates {
		if !sameExecutionEpoch() {
			return nil, fmt.Errorf("execution leadership changed while reloading tests")
		}
		if !scope.missingConfirmed {
			if durable, getErr := tr.testStore.GetTest(id); getErr == nil && durable != nil {
				continue
			} else if getErr != nil && !errors.Is(getErr, sql.ErrNoRows) {
				return nil, fmt.Errorf("confirm deleted test %s: %w", id, getErr)
			}
		}
		tr.mu.Lock()
		current := tr.tests[id]
		if current != candidate {
			tr.mu.Unlock()
			continue
		}
		if liveTestRuntimeForExecutionEpoch(current, tr.durableExecutionFence, executionFenceAtStart) ||
			sameEpochEvacuationInFlightLocked(current, tr.durableExecutionFence, executionFenceAtStart) ||
			(current != nil && current.passiveOperationToken != "") ||
			runAdoptionPassInFlightLocked(current) {
			tr.mu.Unlock()
			deferred = append(deferred, id)
			continue
		}
		if current != nil {
			tr.removeRefKeyLocked(current.RefKey)
		}
		tr.forgetRunSnapshotWriteStateLocked(id)
		tr.archiveReadCaches().forgetRunArchiveCache(id)
		deleteGroupMetricsHistoryCache(id)
		if tr.storedHistoryCache != nil {
			tr.storedHistoryCache.deleteTest(id)
		}
		tr.forgetEvacuationHold(id)
		delete(tr.tests, id)
		delete(tr.archives, id)
		tr.phaseLogs.Delete(id)
		tr.mu.Unlock()
	}
	return deferred, nil
}

// storedTestReloadDecision is what reloadStoredTestSnapshotLocked decides for
// one listed row from the in-memory copy it would refresh.
type storedTestReloadDecision struct {
	// liveLocally and passiveOperationInFlight leave the in-memory copy alone.
	liveLocally, passiveOperationInFlight bool
	pendingStopProof                      bool
	evacuationInFlight                    bool
	// reuseReplicaState keeps the copy's loaded history and archive; any other
	// row is hydrated from the store.
	reuseReplicaState bool
	retryHydration    bool
	newlyTerminal     bool
	// refusedRead: only the age of the row leaves the copy alone
	// (staleOrInFlightGrantRead); nothing here owns the run.
	refusedRead bool
}

// storedTestReloadDecisionLocked decides how a reload treats record. The caller
// holds tr.mu (read or write).
func (tr *TestRunner) storedTestReloadDecisionLocked(record *storage.TestRecord, executionFence string) storedTestReloadDecision {
	return tr.storedTestReloadDecisionLockedWithScope(record, executionFence, storedTestApplyScope{})
}

func (tr *TestRunner) storedTestReloadDecisionLockedWithScope(record *storage.TestRecord, executionFence string, scope storedTestApplyScope) storedTestReloadDecision {
	existing, ok := tr.tests[record.ID]
	liveLocally := ok && liveTestRuntimeForExecutionEpoch(existing, tr.durableExecutionFence, executionFence)
	sameIdentity := ok && sameStoredTestIdentity(existing, record)
	pendingStopProof := sameIdentity && tr.pendingStopProofHandleForExecutionEpoch(existing, executionFence)
	evacuationInFlight := sameIdentity && sameEpochEvacuationInFlightLocked(existing, tr.durableExecutionFence, executionFence)
	staleRuntimeHandle := sameIdentity && !liveLocally && !pendingStopProof && !evacuationInFlight && (existing.cancel != nil || existing.executionCtx != nil)
	// A run a Phase A pass is adopting, and a row older than the term recorded
	// on the object, are left alone like a passive operation's run: neither
	// hydrated nor reconciled, and read again by a later refresh.
	staleRead := staleOrInFlightGrantRead(existing, record, scope)
	passiveOperationInFlight := (sameIdentity && existing.passiveOperationToken != "") ||
		runAdoptionPassInFlightLocked(existing) || staleRead
	priorEpochPassiveFence := sameIdentity && passiveExecutionFenceReleasable(existing) && existing.executionFence != "" && existing.executionFence != executionFence
	lostTermFence := sameIdentity && lostTermExecutionFence(existing, executionFence)
	foreignConfigChanged := sameIdentity && !(!tr.scaleOutEnabled && tr.ownsExecutionSlot(recordEffectiveOwnerSlot(record)) && existing.runtimeSnapshotRepairRequired) && (!tr.ownsExecutionSlot(recordEffectiveOwnerSlot(record)) || !scope.readRefresh || !managedTestExclusivelyOwnedBySlot(existing, tr.runnerExecutionSlot())) && !isTerminalTestStatus(record.Status) && foreignSlotCachedTestConfigStale(existing, record)
	reuseReplicaState := sameIdentity && !staleRuntimeHandle && !passiveOperationInFlight && !priorEpochPassiveFence && !lostTermFence && !foreignConfigChanged
	newlyTerminal := sameIdentity && !isTerminalTestStatus(existing.Status) && isTerminalTestStatus(record.Status)
	return storedTestReloadDecision{
		liveLocally:              liveLocally,
		passiveOperationInFlight: passiveOperationInFlight,
		pendingStopProof:         pendingStopProof,
		evacuationInFlight:       evacuationInFlight,
		reuseReplicaState:        reuseReplicaState,
		retryHydration:           reuseReplicaState && (existing.runtimeHydrationError != "" || existing.runtimeSnapshotRepairRequired),
		newlyTerminal:            newlyTerminal,
		refusedRead:              staleRead && !liveLocally && existing.passiveOperationToken == "" && !runAdoptionPassInFlightLocked(existing),
	}
}

// reloadHydrationCandidates returns the rows of records a reload would hydrate
// from the store as things stand: listed, not live here, not under a passive
// operation, and not reusing the in-memory copy.
func (tr *TestRunner) reloadHydrationCandidates(records []*storage.TestRecord, executionFence string, skipOwnSlot bool, ownSlot int) []*storage.TestRecord {
	return tr.reloadHydrationCandidatesWithScope(records, executionFence, skipOwnSlot, ownSlot, storedTestApplyScope{})
}

func (tr *TestRunner) reloadHydrationCandidatesWithScope(records []*storage.TestRecord, executionFence string, skipOwnSlot bool, ownSlot int, scope storedTestApplyScope) []*storage.TestRecord {
	candidates := make([]*storage.TestRecord, 0, len(records))
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	for _, record := range records {
		if record == nil || strings.TrimSpace(record.ID) == "" {
			continue
		}
		if skipOwnSlot && recordExclusivelyOwnedBySlot(record, ownSlot) {
			if existing, ok := tr.tests[record.ID]; ok && managedTestExclusivelyOwnedBySlot(existing, ownSlot) {
				continue
			}
		}
		decision := tr.storedTestReloadDecisionLockedWithScope(record, executionFence, scope)
		if decision.liveLocally || decision.passiveOperationInFlight || (decision.reuseReplicaState && !decision.newlyTerminal) {
			continue
		}
		candidates = append(candidates, record)
	}
	return candidates
}

func liveTestRuntimeForExecutionEpoch(test *ManagedTest, requireFence bool, executionFence string) bool {
	if test == nil || test.cancel == nil || test.executionCtx == nil || test.executionCtx.Err() != nil {
		return false
	}
	return !requireFence || (executionFence != "" && test.executionFence == executionFence)
}

func sameEpochEvacuationInFlightLocked(test *ManagedTest, requireFence bool, executionFence string) bool {
	if test == nil || test.evacuationActive <= 0 {
		return false
	}
	return !requireFence || (executionFence != "" && test.executionFence == executionFence)
}

// lostTermExecutionFence reports an active run object with no runtime that is
// still fenced to a lease term this process lost. A reload replaces such an
// object: a goroutine of the lost term may still hold it, and must not write
// under the new term once the new term claims the run. The fresh object is
// claimed normally, by adoption, a hold, recovery or an attestation. A terminal
// run needs no fence and keeps its object, so a lease change does not
// re-hydrate every finished run.
func lostTermExecutionFence(test *ManagedTest, executionFence string) bool {
	return test != nil && executionFence != "" && test.cancel == nil && test.executionCtx == nil &&
		test.executionFence != "" && test.executionFence != executionFence && !isTerminalTestStatus(test.Status)
}

// A canceled STOPPING runtime is still owned by same-term teardown or adoption
// stop-proof work. Replacing its ManagedTest loses the generator handles and
// makes pointer-bound retries retire while the durable run is still active.
func (tr *TestRunner) pendingStopProofHandleForExecutionEpoch(test *ManagedTest, executionFence string) bool {
	if tr == nil || test == nil || test.Status != "STOPPING" || test.executionCtx == nil || test.cancel == nil ||
		(tr.durableExecutionFence && (executionFence == "" || test.executionFence != executionFence)) {
		return false
	}
	if strings.HasPrefix(test.Error, "controller failover: pending FAILED cleanup proof:") ||
		strings.HasPrefix(test.Error, "controller failover: pending ABORTED cleanup proof:") ||
		len(test.remoteClientsByTarget) > 0 || len(test.remoteGroupTargets) > 0 || len(test.remoteGroupShards) > 0 {
		return true
	}
	tr.terminalRetryMu.Lock()
	_, pending := tr.stopTeardownRetries[test.ID]
	tr.terminalRetryMu.Unlock()
	return pending
}

func sameStoredTestIdentity(test *ManagedTest, record *storage.TestRecord) bool {
	if test == nil || record == nil || test.ID != record.ID {
		return false
	}
	// Different execution generations are different execution terms (a
	// successor's adoption advances the term of the same run), so they never
	// share identity, except for a start whose commit has not returned yet: its
	// passive operation is still in flight and its row already carries the
	// generation the start stamped (executionGeneration), which it has not
	// learned as durable yet.
	if test.durableExecutionGeneration != record.ExecutionGeneration &&
		(test.passiveOperationToken == "" || test.executionGeneration == 0 || test.executionGeneration != record.ExecutionGeneration) {
		return false
	}
	return sameStoredTestIncarnation(test, record)
}

// staleStoredTestRead reports a row of test's own run incarnation read before
// a newer execution term of the run was recorded here: its execution
// generation is lower than the one test already knows is durable. A run's
// generation only grows, so the row is older than test, not another identity;
// a reload or durable read that finished after the newer write must neither
// apply it nor replace test with it (an adoption, a hold or a stop of the newer
// term would be lost, and the run left active with no owner).
func staleStoredTestRead(test *ManagedTest, record *storage.TestRecord) bool {
	return staleStoredTestReadWithReadSeq(test, record, 0, false)
}

func isPreExecutionTestStatus(status string) bool {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "QUEUED", "PENDING", "SHAKEOUT", "SHAKEOUT_REVIEW":
		return true
	default:
		return false
	}
}

// olderQueueStatus reports a status that a row stored before the run's last
// change can have while the run waits to start: one it left when it entered the
// queue or went to its review, or the one it still has, since its groups or its
// authorization can change while it waits. A run is only created as SCHEDULED,
// RESERVED, DRAFT or CREATED and never gets such a status back, so a row with
// another status is newer than a run that still has it.
func olderQueueStatus(current, stored string) bool {
	current = strings.ToUpper(strings.TrimSpace(current))
	stored = strings.ToUpper(strings.TrimSpace(stored))
	switch current {
	case "SCHEDULED", "RESERVED", "DRAFT", "CREATED":
		return stored == current
	case "QUEUED", "PENDING", "SHAKEOUT_REVIEW":
		switch stored {
		case "QUEUED", "PENDING", "SHAKEOUT_REVIEW", "SCHEDULED", "RESERVED":
			return true
		}
	}
	return false
}

func (tr *TestRunner) bumpGrantStateSeqIfGenerationTrackedLocked(
	test *ManagedTest,
	prevStatus string,
	prevSlot int,
	prevDurGen uint64,
	prevPS string,
	prevGrantID string,
) {
	if tr == nil || test == nil {
		return
	}
	effPS := managedTestEffectivePlacementState(test)
	if isTerminalTestStatus(test.Status) {
		if effPS == "completed" && (prevPS == "in_window" || test.grantStateSeq == 0) {
			test.grantStateSeq = tr.grantStateSeq.Add(1)
		}
		return
	}
	grantID := strings.TrimSpace(test.grantID)
	prevTracked := prevDurGen > 0 || prevPS == "granted" || strings.TrimSpace(prevGrantID) != ""
	nowTracked := test.durableExecutionGeneration > 0 || effPS == "granted" || grantID != ""
	if !prevTracked && !nowTracked {
		return
	}
	if test.grantStateSeq == 0 ||
		!strings.EqualFold(strings.TrimSpace(prevStatus), strings.TrimSpace(test.Status)) ||
		prevSlot != test.executionSlot ||
		prevDurGen != test.durableExecutionGeneration ||
		prevPS != effPS ||
		strings.TrimSpace(prevGrantID) != grantID {
		test.grantStateSeq = tr.grantStateSeq.Add(1)
	}
}

func staleStoredTestReadWithReadSeq(test *ManagedTest, record *storage.TestRecord, readSeq uint64, hasReadSeq bool) bool {
	if test == nil || record == nil || test.ID != record.ID || !sameStoredTestIncarnation(test, record) {
		return false
	}
	if isTerminalTestStatus(test.Status) && !isTerminalTestStatus(record.Status) {
		return true
	}
	if isTerminalTestStatus(test.Status) {
		if hasReadSeq && readSeq < test.grantStateSeq &&
			managedTestEffectivePlacementState(test) == "completed" &&
			recordEffectivePlacementState(record) == "in_window" {
			return true
		}
		return false
	}
	liveLocal := test.cancel != nil || test.executionCtx != nil || test.passiveOperationToken != "" || strings.TrimSpace(test.inFlightGrantToken) != ""
	if !liveLocal && isTerminalTestStatus(record.Status) {
		return false
	}
	recPS := recordEffectivePlacementState(record)
	recGrant := strings.TrimSpace(record.GrantID)
	unseenGrant := recPS == "granted" && recGrant != "" &&
		recGrant != strings.TrimSpace(test.grantID) &&
		!slices.Contains(test.grantHistory, recGrant)
	if !liveLocal && unseenGrant {
		return false
	}
	if hasReadSeq && readSeq < test.grantStateSeq {
		curPS := managedTestEffectivePlacementState(test)
		if record.ExecutionGeneration == test.durableExecutionGeneration && test.durableExecutionGeneration > 0 {
			if !isPreExecutionTestStatus(test.Status) {
				if isPreExecutionTestStatus(record.Status) ||
					recPS != "in_window" ||
					overlayTestStatusRank(record.Status) < overlayTestStatusRank(test.Status) {
					return true
				}
			} else {
				if (curPS == "bound_idle" || curPS == "unbound") && recPS == "in_window" && isPreExecutionTestStatus(record.Status) {
					return true
				}
				if curPS == "in_window" && recPS != "in_window" {
					return true
				}
				if olderQueueStatus(test.Status, record.Status) && curPS == recPS {
					return true
				}
			}
		}
		if curPS == "unbound" && test.executionSlot == 0 && test.durableExecutionGeneration == 0 {
			if isPreExecutionTestStatus(test.Status) && (recPS == "in_window" || recPS == "bound_idle" || recPS == "granted") {
				return true
			}
			if olderQueueStatus(test.Status, record.Status) {
				return true
			}
		}
		if curPS == "bound_idle" && test.durableExecutionGeneration == 0 &&
			olderQueueStatus(test.Status, record.Status) &&
			recPS == curPS && record.ExecutionSlot == test.executionSlot {
			return true
		}
	}
	if record.ExecutionGeneration >= test.durableExecutionGeneration {
		return false
	}
	if !liveLocal && !isTerminalTestStatus(record.Status) {
		recStatus := strings.ToUpper(strings.TrimSpace(record.Status))
		if (!hasReadSeq || readSeq >= test.grantStateSeq) &&
			record.ExecutionGeneration > 0 && record.ExecutionSlot != test.executionSlot && recPS == "in_window" &&
			recStatus != "PENDING" && recStatus != "QUEUED" {
			return false
		}
		if hasReadSeq && readSeq >= test.grantStateSeq &&
			isPreExecutionTestStatus(test.Status) &&
			(recStatus == "PENDING" || recStatus == "QUEUED" || recStatus == "SHAKEOUT_REVIEW") {
			if recPS == "unbound" && record.ExecutionSlot == 0 && record.ExecutionGeneration == 0 {
				return false
			}
			if (recPS == "bound_idle" || (recPS == "unbound" && record.ExecutionSlot == 0)) &&
				record.ExecutionGeneration > 0 && record.ExecutionSlot != test.executionSlot {
				return false
			}
		}
	}
	return true
}

func stalePreGrantStoredTestRead(current *ManagedTest, record *storage.TestRecord, readSeq uint64) bool {
	if current == nil || record == nil {
		return false
	}
	if !sameStoredTestIdentity(current, record) || isTerminalTestStatus(record.Status) {
		return false
	}
	recPS := recordEffectivePlacementState(record)
	recGrant := strings.TrimSpace(record.GrantID)
	if recPS == "granted" && recGrant != "" && strings.TrimSpace(current.grantID) != recGrant && slices.Contains(current.grantHistory, recGrant) {
		return true
	}
	if managedTestEffectivePlacementState(current) != "granted" || strings.TrimSpace(current.grantID) == "" {
		return false
	}
	if (recPS == "" || recPS == "unbound" || recPS == "bound_idle") && recGrant == "" {
		return readSeq < current.grantStateSeq
	}
	return false
}

func staleOrInFlightGrantRead(current *ManagedTest, record *storage.TestRecord, scope storedTestApplyScope) bool {
	if staleStoredTestReadWithReadSeq(current, record, scope.grantStateReadSeq, scope.hasGrantStateReadSeq) {
		return true
	}
	if !sameStoredTestIdentity(current, record) || isTerminalTestStatus(record.Status) {
		return false
	}
	if current.inFlightGrantReservationVUsers > 0 || strings.TrimSpace(current.inFlightGrantToken) != "" {
		return true
	}
	return scope.hasGrantStateReadSeq && stalePreGrantStoredTestRead(current, record, scope.grantStateReadSeq)
}

func applyTerminalPlacementCleanupLocked(test *ManagedTest, keepInWindow bool) bool {
	if test == nil {
		return false
	}
	return applyTerminalPlacementCleanupFromStatusLocked(test, test.Status, keepInWindow)
}

func applyTerminalPlacementCleanupFromStatusLocked(test *ManagedTest, prevStatus string, keepInWindow bool) bool {
	if test == nil {
		return false
	}
	prevOwnerSlot := effectiveOwnerSlotForPlacement(test.placementState, prevStatus, test.executionSlot)
	if keepInWindow && effectivePlacementState(test.placementState, prevStatus, test.executionSlot) == "in_window" {
		test.placementState = "in_window"
	} else {
		test.placementState = "completed"
	}
	test.grantSlot = 0
	test.grantOwnerID = ""
	test.grantGeneration = 0
	test.grantID = ""
	test.reservedVUsers = 0
	test.reservedWindowEndAt = nil
	return managedTestEffectiveOwnerSlot(test) != prevOwnerSlot
}

func (tr *TestRunner) applyTerminalPlacementCleanupWithSeqFromStatusLocked(test *ManagedTest, prevStatus string, keepInWindow bool) bool {
	ownerSlotChanged := applyTerminalPlacementCleanupFromStatusLocked(test, prevStatus, keepInWindow)
	if tr != nil && test != nil && !keepInWindow && managedTestEffectivePlacementState(test) == "completed" {
		test.grantStateSeq = tr.grantStateSeq.Add(1)
	}
	return ownerSlotChanged
}

func (tr *TestRunner) hasOpenInitialArchiveWindow(testID string) bool {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return false
	}
	if sourceStore := tr.archiveCollectionStore(); sourceStore != nil {
		intent, err := sourceStore.GetRunArchiveCollection(testID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return true
		}
		if err == nil && intent != nil && !intent.Resolved && !intent.Exhausted {
			return true
		}
	}
	if outbox := tr.archiveFinalizationOutbox(); outbox != nil {
		job, err := outbox.GetArchiveFinalizationJob(testID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return true
		}
		if err == nil && job != nil && strings.TrimSpace(job.RefreshToken) == "" {
			if tr.archiveStore == nil {
				return true
			}
			catalog, archErr := tr.archiveStore.GetRunArchive(testID)
			if archErr != nil && !errors.Is(archErr, sql.ErrNoRows) {
				return true
			}
			if (archErr == nil && catalog == nil) || errors.Is(archErr, sql.ErrNoRows) {
				return true
			}
		}
	}
	return false
}

func (tr *TestRunner) closeTerminalArchivePlacementWindowIfResolved(testID string) {
	if tr == nil || strings.TrimSpace(testID) == "" || tr.hasOpenInitialArchiveWindow(testID) {
		return
	}
	ownerSlotChanged := false
	tr.mu.Lock()
	if cur := tr.tests[testID]; cur != nil && isTerminalTestStatus(cur.Status) {
		ownerSlotChanged = tr.applyTerminalPlacementCleanupWithSeqFromStatusLocked(cur, cur.Status, false)
	}
	tr.mu.Unlock()
	if ownerSlotChanged {
		tr.notifyFanoutStateChanged()
	}
}

func (tr *TestRunner) evictMissingStoredTest(id string, readSeq uint64) error {
	if tr == nil || strings.TrimSpace(id) == "" {
		return nil
	}
	tr.testReloadMu.Lock()
	defer tr.testReloadMu.Unlock()
	_, err := tr.applyStoredTestRecordsLocked(
		nil,
		storedTestApplyScope{
			limitDeletes:         true,
			deleteCandidates:     map[string]bool{id: true},
			missingConfirmed:     true,
			readRefresh:          true,
			grantStateReadSeq:    readSeq,
			hasGrantStateReadSeq: true,
		},
		tr.holdsExecutionLeadership(),
		tr.currentExecutionFenceToken(),
	)
	return err
}

// sameStoredTestIncarnation is sameStoredTestIdentity without the execution
// term: the same row (id, project and creation time) and run incarnation.
func sameStoredTestIncarnation(test *ManagedTest, record *storage.TestRecord) bool {
	if test == nil || record == nil || test.ID != record.ID {
		return false
	}
	// The immutable admission receipt distinguishes replacements even when
	// their public ID and creation timestamp are identical. A missing token is
	// still compatible with a legacy row or the normal pre-admission -> admitted
	// transition; two known identities must never share runtime/read state.
	if current := managedTestRunIncarnation(test); current != "" {
		stored, err := storage.TestRunIncarnation(record.InitialProvenance)
		if err != nil || (stored != "" && stored != current) {
			return false
		}
	}
	// PostgreSQL stores timestamps at microsecond precision. A freshly created
	// in-memory test can retain finer Go nanoseconds until its first reload, so
	// compare the immutable creation identity at the least precise supported
	// backend boundary rather than falsely fencing every new PostgreSQL run.
	createdAt := test.CreatedAt.UTC().Truncate(time.Microsecond)
	storedAt := record.StartTime.UTC().Truncate(time.Microsecond)
	return normalizeProjectID(test.ProjectID) == normalizeProjectID(record.ProjectID) && createdAt.Equal(storedAt)
}

// applyStoredManagedTestSnapshot updates only fields whose source of truth is
// the durable test row. Runtime engines, compiled scripts, live metrics,
// history, archive state, and derived scheduling/capacity projections remain
// attached to the existing identity and are not repeatedly rebuilt by follower
// polling.
func syncStoredTestGroupSnapshots(current, stored []TestGroup) []TestGroup {
	if stored == nil {
		return current
	}
	next := cloneTestGroupInputSnapshotsLocked(stored)
	if len(current) != len(next) {
		return next
	}
	for i := range next {
		if current[i].Name != next[i].Name || current[i].ScriptID != next[i].ScriptID {
			continue
		}
		next[i].browserAuthoredDefinition = current[i].browserAuthoredDefinition
		next[i].ParameterOverrides = dsl.CloneParameterPatches(current[i].ParameterOverrides)
		next[i].rampUpDur = current[i].rampUpDur
		next[i].stageDriven = current[i].stageDriven
		next[i].initialVUsers = current[i].initialVUsers
		next[i].currentVUsers = current[i].currentVUsers
		next[i].browserHARCaptureRequested = current[i].browserHARCaptureRequested
		next[i].NoDeviceTransitionTransactions = current[i].NoDeviceTransitionTransactions
		next[i].script = current[i].script
		next[i].scheduleOverriddenScriptIterations = current[i].scheduleOverriddenScriptIterations
		next[i].deviceStagesDropped = current[i].deviceStagesDropped
		next[i].javaVuserCapacityPlan = current[i].javaVuserCapacityPlan
		next[i].javaVuserCapacityPlanKnown = current[i].javaVuserCapacityPlanKnown
		next[i].runtimeResourcePlan = current[i].runtimeResourcePlan
		next[i].runtimeResourcePlanKnown = current[i].runtimeResourcePlanKnown
		next[i].runtimeResourcePlanError = current[i].runtimeResourcePlanError
		next[i].messagingRuntimeFeatures = append([]string(nil), current[i].messagingRuntimeFeatures...)
		next[i].requiredRuntimeFeature = current[i].requiredRuntimeFeature
		next[i].requiredRuntimeFeatureKnown = current[i].requiredRuntimeFeatureKnown
		next[i].baseScript = current[i].baseScript
		next[i].scriptRuntime = current[i].scriptRuntime
		next[i].sharedDataSources = current[i].sharedDataSources
		next[i].redactionRules = current[i].redactionRules
		next[i].runtimeSecretValues = current[i].runtimeSecretValues
		next[i].literalRuntimeIdentities = current[i].literalRuntimeIdentities
	}
	return next
}

func (tr *TestRunner) hydrateLoadedQuotaReservations() {
	if tr == nil || !tr.scaleOutEnabled || tr.testStore == nil {
		return
	}
	tr.mu.RLock()
	records := make([]*storage.TestRecord, 0)
	for _, test := range tr.tests {
		if test == nil || isTerminalTestStatus(test.Status) {
			continue
		}
		ps := managedTestEffectivePlacementState(test)
		if ps == "in_window" || ps == "granted" {
			records = append(records, &storage.TestRecord{
				ID:             test.ID,
				Status:         test.Status,
				PlacementState: ps,
				ExecutionSlot:  test.executionSlot,
			})
		}
	}
	tr.mu.RUnlock()
	if len(records) == 0 {
		return
	}
	quotaByTestID := tr.loadActiveQuotaReservationsForRecords(records)
	if len(quotaByTestID) == 0 {
		return
	}
	tr.mu.Lock()
	for id, qRes := range quotaByTestID {
		applyQuotaReservationSnapshotToManagedTest(tr.tests[id], qRes)
	}
	tr.mu.Unlock()
}

func (tr *TestRunner) loadActiveQuotaReservationsForRecords(records []*storage.TestRecord) map[string]*storage.TestQuotaReservation {
	if tr == nil || !tr.scaleOutEnabled || tr.testStore == nil || len(records) == 0 {
		return nil
	}
	needed := make([]string, 0)
	for _, rec := range records {
		if rec == nil || strings.TrimSpace(rec.ID) == "" || isTerminalTestStatus(rec.Status) {
			continue
		}
		ps := recordEffectivePlacementState(rec)
		if ps == "in_window" || ps == "granted" {
			needed = append(needed, rec.ID)
		}
	}
	if len(needed) == 0 {
		return nil
	}
	if len(needed) > 1 {
		if lister, ok := tr.testStore.(interface {
			ListActiveTestQuotaReservations(ctx context.Context, projectID string) ([]*storage.TestQuotaReservation, error)
		}); ok && lister != nil {
			rows, err := lister.ListActiveTestQuotaReservations(context.Background(), "")
			if err == nil {
				out := make(map[string]*storage.TestQuotaReservation, len(rows))
				for _, row := range rows {
					if row != nil && strings.TrimSpace(row.TestID) != "" {
						out[row.TestID] = row
					}
				}
				return out
			}
		}
	}
	if reader, ok := tr.testStore.(interface {
		GetTestQuotaReservation(ctx context.Context, testID string) (*storage.TestQuotaReservation, error)
	}); ok && reader != nil {
		out := make(map[string]*storage.TestQuotaReservation, len(needed))
		for _, id := range needed {
			if row, err := reader.GetTestQuotaReservation(context.Background(), id); err == nil && row != nil {
				out[id] = row
			}
		}
		return out
	}
	return nil
}

func applyQuotaReservationSnapshotToManagedTest(test *ManagedTest, qRes *storage.TestQuotaReservation) {
	if test == nil || qRes == nil || isTerminalTestStatus(test.Status) {
		return
	}
	ps := managedTestEffectivePlacementState(test)
	if ps != "in_window" && ps != "granted" {
		return
	}
	test.reservedVUsers = qRes.ReservedVUsers
	test.reservedWindowEndAt = cloneTimePtr(qRes.WindowEndAt)
}

func applyStoredManagedTestSnapshot(current, stored *ManagedTest) {
	if current == nil || stored == nil {
		return
	}
	prevReservedWindowEndAt := cloneTimePtr(current.reservedWindowEndAt)
	prevGrantID := current.grantID
	current.RefKey = stored.RefKey
	current.MaterializationKey = stored.MaterializationKey
	current.Name = stored.Name
	current.Status = stored.Status
	current.ApplicationID = stored.ApplicationID
	current.ReleaseID = stored.ReleaseID
	current.ScenarioID = stored.ScenarioID
	current.ProjectID = stored.ProjectID
	current.FolderID = cloneStringPtr(stored.FolderID)
	current.DataPools = cloneScenarioDataPoolBindings(stored.DataPools)
	if stored.Groups != nil {
		current.Groups = syncStoredTestGroupSnapshots(current.Groups, stored.Groups)
	}
	current.Assignment = cloneGeneratorAssignmentSettings(stored.Assignment)
	current.GoalConfig = cloneGoalConfig(stored.GoalConfig)
	current.TrafficProfile = cloneTrafficProfile(stored.TrafficProfile)
	current.MonitorBindings = cloneMonitorBindings(stored.MonitorBindings)
	if stored.RuntimeSettings != nil || stored.storedRuntimeSettingsError == "" {
		current.RuntimeSettings = cloneRuntimeSettings(stored.RuntimeSettings)
	}
	current.TotalVUsers = stored.TotalVUsers
	current.Duration = stored.Duration
	current.DurationStr = stored.DurationStr
	current.CreatedAt = stored.CreatedAt
	current.ScheduledStartAt = cloneTimePtr(stored.ScheduledStartAt)
	current.StopAt = cloneTimePtr(stored.StopAt)
	current.StartedAt = cloneTimePtr(stored.StartedAt)
	current.TimeslotID = cloneStringPtr(stored.TimeslotID)
	current.PendingSince = cloneTimePtr(stored.PendingSince)
	current.PausedAt = cloneTimePtr(stored.PausedAt)
	current.CumulativePause = stored.CumulativePause
	setContinuityCheckpointLocked(current, stored.continuityCheckpoint)
	current.CapacityWindowStartAt = cloneTimePtr(stored.CapacityWindowStartAt)
	current.CapacityWindowEndAt = cloneTimePtr(stored.CapacityWindowEndAt)
	current.BaselinePinned = stored.BaselinePinned
	current.BaselinePinnedAt = cloneTimePtr(stored.BaselinePinnedAt)
	current.EndedAt = cloneTimePtr(stored.EndedAt)
	current.CreatedBySubject = stored.CreatedBySubject
	current.CreatedByDisplayName = stored.CreatedByDisplayName
	current.StartedBySubject = stored.StartedBySubject
	current.StartedByDisplayName = stored.StartedByDisplayName
	current.StoppedBySubject = stored.StoppedBySubject
	current.StoppedByDisplayName = stored.StoppedByDisplayName
	current.StartAuthorization = cloneQueuedStartAuthorization(stored.StartAuthorization)
	if !strings.EqualFold(strings.TrimSpace(current.Status), "PENDING") {
		current.PendingReason = ""
	} else if current.StartAuthorization != nil && strings.TrimSpace(current.StartAuthorization.PendingReason) != "" {
		persistedReason := strings.TrimSpace(current.StartAuthorization.PendingReason)
		if strings.TrimSpace(current.PendingReason) == "" || pendingPromotionReasonMustRemainVisible(persistedReason) {
			current.PendingReason = persistedReason
		}
	} else if pendingPromotionReasonMustRemainVisible(current.PendingReason) {
		current.PendingReason = ""
	}
	current.ExecutionPlanApproval = cloneRunArchiveExecutionPlanApprovalSnapshot(stored.ExecutionPlanApproval)
	current.ExecutionPlan = cloneTestExecutionPlanLink(stored.ExecutionPlan)
	current.executionSlot = stored.executionSlot
	current.placementState = stored.placementState
	current.intendedSlot = stored.intendedSlot
	current.grantSlot = stored.grantSlot
	current.grantOwnerID = stored.grantOwnerID
	current.grantGeneration = stored.grantGeneration
	current.grantID = stored.grantID
	if len(current.grantHistory) == 0 && strings.TrimSpace(current.lastGrantID) != "" {
		current.grantHistory = []string{strings.TrimSpace(current.lastGrantID)}
	}
	recordPreWindowGrantIDLocked(current, stored.grantID)
	current.reservedVUsers = stored.reservedVUsers
	if isTerminalTestStatus(current.Status) {
		current.reservedWindowEndAt = nil
	} else if stored.reservedWindowEndAt != nil && !stored.reservedWindowEndAt.IsZero() {
		current.reservedWindowEndAt = cloneTimePtr(stored.reservedWindowEndAt)
	} else {
		ps := managedTestEffectivePlacementState(current)
		if ps == "in_window" || (ps == "granted" && strings.TrimSpace(current.grantID) != "" && strings.TrimSpace(current.grantID) == strings.TrimSpace(prevGrantID)) {
			current.reservedWindowEndAt = prevReservedWindowEndAt
			if !hasBoundCapacityTimeslot(current) && current.reservedWindowEndAt != nil && current.CapacityWindowEndAt != nil && current.CapacityWindowEndAt.After(*current.reservedWindowEndAt) {
				current.reservedWindowEndAt = cloneTimePtr(current.CapacityWindowEndAt)
			}
		} else {
			current.reservedWindowEndAt = nil
		}
	}
	current.durableExecutionGeneration = stored.durableExecutionGeneration
	current.initialArchiveProvenance = decodeStoredInitialProvenance(stored.initialArchiveProvenance)
	if current.initialArchiveProvenance != nil && current.initialArchiveProvenance.ImportedFrom != nil {
		current.ImportedFrom = cloneRunArchiveImportProvenance(current.initialArchiveProvenance.ImportedFrom)
	} else {
		current.ImportedFrom = cloneRunArchiveImportProvenance(stored.ImportedFrom)
	}
	current.Error = stored.Error
}

const maxObservedGrantHistory = 32

func recordObservedGrantIDLocked(test *ManagedTest, grantID string) {
	if test == nil {
		return
	}
	trimmed := strings.TrimSpace(grantID)
	if trimmed == "" {
		return
	}
	if len(test.grantHistory) == 0 && strings.TrimSpace(test.lastGrantID) != "" {
		test.grantHistory = append(test.grantHistory, strings.TrimSpace(test.lastGrantID))
	}
	if slices.Contains(test.grantHistory, trimmed) {
		if strings.TrimSpace(test.lastGrantID) == "" && len(test.grantHistory) > 0 {
			test.lastGrantID = test.grantHistory[len(test.grantHistory)-1]
		}
		return
	}
	if len(test.grantHistory) >= maxObservedGrantHistory {
		copy(test.grantHistory, test.grantHistory[1:])
		test.grantHistory[len(test.grantHistory)-1] = trimmed
	} else {
		test.grantHistory = append(test.grantHistory, trimmed)
	}
	test.lastGrantID = trimmed
}

func recordPreWindowGrantIDLocked(test *ManagedTest, grantID string) {
	if test == nil {
		return
	}
	trimmed := strings.TrimSpace(grantID)
	if trimmed == "" {
		return
	}
	alreadyCommitted := (slices.Contains(test.grantHistory, trimmed) || strings.TrimSpace(test.lastGrantID) == trimmed) &&
		!slices.Contains(test.uncommittedGrantIDs, trimmed)
	recordObservedGrantIDLocked(test, trimmed)
	if !alreadyCommitted && managedTestEffectivePlacementState(test) == "granted" && !slices.Contains(test.uncommittedGrantIDs, trimmed) {
		if len(test.uncommittedGrantIDs) >= maxObservedGrantHistory {
			copy(test.uncommittedGrantIDs, test.uncommittedGrantIDs[1:])
			test.uncommittedGrantIDs[len(test.uncommittedGrantIDs)-1] = trimmed
		} else {
			test.uncommittedGrantIDs = append(test.uncommittedGrantIDs, trimmed)
		}
	}
}

func recordCommittedGrantIDLocked(test *ManagedTest, grantID string) {
	if test == nil {
		return
	}
	trimmed := strings.TrimSpace(grantID)
	if trimmed == "" {
		return
	}
	recordObservedGrantIDLocked(test, trimmed)
	for i := len(test.uncommittedGrantIDs) - 1; i >= 0; i-- {
		if strings.TrimSpace(test.uncommittedGrantIDs[i]) == trimmed {
			test.uncommittedGrantIDs = append(test.uncommittedGrantIDs[:i], test.uncommittedGrantIDs[i+1:]...)
		}
	}
}

func preserveLastGrantIDLocked(next, prev *ManagedTest, record *storage.TestRecord) {
	if next == nil || prev == nil || record == nil {
		return
	}
	if !sameStoredTestIncarnation(prev, record) {
		return
	}
	if prev.grantStateSeq > next.grantStateSeq {
		next.grantStateSeq = prev.grantStateSeq
	}
	if strings.EqualFold(strings.TrimSpace(prev.Status), "PENDING") &&
		strings.EqualFold(strings.TrimSpace(next.Status), "PENDING") {
		if next.QueuePosition == 0 && prev.QueuePosition > 0 {
			next.QueuePosition = prev.QueuePosition
		}
		next.recheckDeviceApps = next.recheckDeviceApps || prev.recheckDeviceApps
		if strings.TrimSpace(next.PendingReason) == "" && strings.TrimSpace(prev.PendingReason) != "" &&
			!pendingPromotionReasonMustRemainVisible(prev.PendingReason) {
			next.PendingReason = prev.PendingReason
		}
	}
	var history []string
	for _, gid := range prev.grantHistory {
		if trimmed := strings.TrimSpace(gid); trimmed != "" && !slices.Contains(history, trimmed) {
			history = append(history, trimmed)
		}
	}
	if prevLast := strings.TrimSpace(prev.lastGrantID); prevLast != "" && !slices.Contains(history, prevLast) {
		history = append(history, prevLast)
	}
	if prevCur := strings.TrimSpace(prev.grantID); prevCur != "" && !slices.Contains(history, prevCur) {
		history = append(history, prevCur)
	}
	if len(history) > maxObservedGrantHistory {
		history = history[len(history)-maxObservedGrantHistory:]
	}
	if len(history) > 0 {
		next.grantHistory = append([]string(nil), history...)
		next.lastGrantID = history[len(history)-1]
	}
	var uncommitted []string
	for _, gid := range prev.uncommittedGrantIDs {
		if trimmed := strings.TrimSpace(gid); trimmed != "" && !slices.Contains(uncommitted, trimmed) {
			uncommitted = append(uncommitted, trimmed)
		}
	}
	if len(uncommitted) > maxObservedGrantHistory {
		uncommitted = uncommitted[len(uncommitted)-maxObservedGrantHistory:]
	}
	next.uncommittedGrantIDs = uncommitted
	recGrant := strings.TrimSpace(record.GrantID)
	if recGrant != "" {
		alreadyCommittedInPrev := (slices.Contains(prev.grantHistory, recGrant) || strings.TrimSpace(prev.lastGrantID) == recGrant) &&
			!slices.Contains(prev.uncommittedGrantIDs, recGrant)
		if alreadyCommittedInPrev {
			recordObservedGrantIDLocked(next, recGrant)
		} else {
			recordPreWindowGrantIDLocked(next, recGrant)
		}
	}
	if !isTerminalTestStatus(next.Status) && next.reservedWindowEndAt == nil && prev.reservedWindowEndAt != nil && !prev.reservedWindowEndAt.IsZero() {
		ps := managedTestEffectivePlacementState(next)
		if ps == "in_window" || (ps == "granted" && strings.TrimSpace(next.grantID) != "" && strings.TrimSpace(next.grantID) == strings.TrimSpace(prev.grantID)) {
			next.reservedWindowEndAt = cloneTimePtr(prev.reservedWindowEndAt)
			if !hasBoundCapacityTimeslot(next) && next.CapacityWindowEndAt != nil && next.CapacityWindowEndAt.After(*next.reservedWindowEndAt) {
				next.reservedWindowEndAt = cloneTimePtr(next.CapacityWindowEndAt)
			}
		}
	}
}

func (tr *TestRunner) reconcileStoredActiveTest(test *ManagedTest) error {
	return tr.reconcileStoredActiveTestFrom(test, nil)
}

// reconcileStoredActiveTestFrom is reconcileStoredActiveTest reading, for a
// run it fails, the newest history point from prefetch when it covers the run.
func (tr *TestRunner) reconcileStoredActiveTestFrom(test *ManagedTest, prefetch *storedRunPrefetch) error {
	if test == nil {
		return nil
	}
	if test.executionSlot != tr.runnerExecutionSlot() || managedTestEffectivePlacementState(test) != "in_window" {
		return nil
	}
	switch test.Status {
	case "INITIALIZING", "RUNNING", "PAUSED", "STOPPING", "SHAKEOUT":
	default:
		return nil
	}
	if tr.isRunAdoptionCandidate(test) {
		// Left RUNNING/PAUSED for adoptOrphanedRuns, which adopts it from its
		// generators or finalizes it FAILED with the specific reason.
		return nil
	}
	if interruptedRunEvacuation(test.continuityCheckpoint) {
		// Prepared, staged, and source-fenced checkpoints do not prove which
		// replacement work crossed its commit barrier. A successor has neither
		// the old controller's live transports nor an authoritative process fence.
		// Keep the capacity and status fail-closed until all possible participants
		// have positive cleanup proof; a terminal FAILED row would falsely tell
		// operators that no load can still be running.
		if err := tr.claimTestExecutionFence(test); err != nil {
			return err
		}
		newError := test.Error
		if newError == "" {
			newError = "generator evacuation state is uncertain: controller ownership changed before source and replacement cleanup was proven"
			if runEvacuationReplacementNeverCommitted(test.continuityCheckpoint) {
				newError = "generator evacuation state is uncertain: controller ownership changed after the source was fenced and before the replacement received CommitWork; the replacement never committed, so the evacuated VUsers stopped with the source"
			}
			if refusal := tr.evacuationRestartRefusal(test, test.continuityCheckpoint); refusal != "" {
				newError += "; the moved share was not restarted: " + refusal
			}
		}
		if test.Status == "STOPPING" && test.Error == newError {
			return nil
		}
		if err := tr.persistStoredTestStatus(test.ID, test.executionFence, "STOPPING", nil, newError); err != nil {
			return fmt.Errorf("persist interrupted evacuation stop uncertainty: %w", err)
		}
		test.Status, test.Error = "STOPPING", newError
		return nil
	}
	if _, distributed := tr.execution.(*distributedExecutionBackend); distributed && runAdoptionStatus(test.Status) {
		// A fail-policy run has no adoption checkpoint. A continue-policy run
		// reaching here has a missing or unusable one. The current fleet list
		// cannot identify a vanished old target, which may still run through
		// its process lease or supervision grace. Preserve the timeslot until
		// the generators prove the load stopped or an administrator attests it.
		if err := tr.claimTestExecutionFence(test); err != nil {
			return err
		}
		// After admission, runInterruptedRunResolution finalizes the run once
		// every generator in its participant journal proves the load is gone.
		const reason = interruptedDistributedStopReason
		// The interrupted-stop guidance supersedes an uncertain evacuation's;
		// drop that before truncation can leave a fragment of it.
		newError := strings.ReplaceAll(withoutEvacuationIntervention(test.Error), legacyInterruptedDistributedStopReason, reason)
		if !strings.Contains(newError, reason) {
			// Record the outcome in pending-proof form, as a successor's hold
			// does, so the run ends the same however it is finalized: a stop
			// that was in flight ABORTED, anything else FAILED
			// (interruptedRunOutcome, stoppingRunAdoptionOutcome).
			// interruptedDistributedHoldMessage joins a bare marker with a space,
			// never "proof:; controller…" (LC-13).
			newError = interruptedDistributedHoldMessage(reconciledInterruptedRunHoldReason(test.Status, newError))
		}
		if test.Status == "STOPPING" && test.Error == newError {
			return nil
		}
		if err := tr.persistStoredTestStatus(test.ID, test.executionFence, "STOPPING", nil, newError); err != nil {
			return fmt.Errorf("persist unprovable distributed stop uncertainty: %w", err)
		}
		test.Status, test.Error = "STOPPING", newError
		return nil
	}
	if err := tr.claimTestExecutionFence(test); err != nil {
		return err
	}
	// The run is failed from its stored row, before its history is loaded, so
	// its terminal summary is built from its newest stored point: what a boot
	// rebuilt for a finished run before the summary was persisted. An
	// unreadable point never keeps the run active: it is failed with a
	// summary without metrics, final when the point is corrupt and
	// provisional when the read failed transiently.
	previousLiveMetrics, previousHistory := test.LiveMetrics, test.History
	previousHistoryBytes, previousHistoryWeights := test.historyBytes, test.historyWeights
	var historyErr error
	if test.LiveMetrics == nil && len(test.History) == 0 {
		if historyErr = tr.loadStoredTestHistoryLimitFrom(test, 1, prefetch); historyErr != nil {
			slog.Warn("interrupted run's newest metrics are unreadable; it is failed with a summary without metrics", "test_id", test.ID, "permanent", historyDecodeError(historyErr), "error", historyErr)
			test.LiveMetrics, test.History = previousLiveMetrics, previousHistory
			test.historyBytes, test.historyWeights = previousHistoryBytes, previousHistoryWeights
		}
	}
	previousStatus := test.Status
	previousPendingSince := cloneTimePtr(test.PendingSince)
	previousPendingReason := test.PendingReason
	previousQueuePosition := test.QueuePosition
	previousEndedAt := cloneTimePtr(test.EndedAt)
	previousError := test.Error
	previousPlacementState := test.placementState
	previousGrantSlot := test.grantSlot
	previousGrantOwnerID := test.grantOwnerID
	previousGrantGeneration := test.grantGeneration
	previousGrantID := test.grantID
	previousReservedVUsers := test.reservedVUsers
	previousReservedWindowEndAt := cloneTimePtr(test.reservedWindowEndAt)
	now := atMicrosecond(time.Now().UTC())
	test.Status = "FAILED"
	test.PendingSince = nil
	test.PendingReason = ""
	test.QueuePosition = 0
	test.EndedAt = &now
	keepWindow := !strings.EqualFold(strings.TrimSpace(previousStatus), "SHAKEOUT") && tr.hasOpenInitialArchiveWindow(test.ID)
	tr.applyTerminalPlacementCleanupWithSeqFromStatusLocked(test, previousStatus, keepWindow)
	if test.Error == "" {
		if previousStatus == "SHAKEOUT" {
			test.Error = "controller execution ownership was interrupted after script shakeout began; its outcome is ambiguous, so external shakeout actions were not replayed"
		} else {
			test.Error = "controller execution ownership was interrupted before the run completed; this run could not be resumed"
		}
	}
	summary := terminalRunSummaryJSON(test)
	if historyErr != nil {
		summary = terminalSummaryForUnreadableHistory(test, historyErr)
	}
	if err := tr.persistStoredTestStatusWithSummary(test.ID, test.executionFence, test.Status, &now, test.Error, summary); err != nil {
		test.Status = previousStatus
		test.PendingSince = previousPendingSince
		test.PendingReason = previousPendingReason
		test.QueuePosition = previousQueuePosition
		test.EndedAt = previousEndedAt
		test.Error = previousError
		test.placementState = previousPlacementState
		test.grantSlot = previousGrantSlot
		test.grantOwnerID = previousGrantOwnerID
		test.grantGeneration = previousGrantGeneration
		test.grantID = previousGrantID
		test.reservedVUsers = previousReservedVUsers
		test.reservedWindowEndAt = previousReservedWindowEndAt
		// The run stays active and loads its own window later; the point
		// read for the summary must not be counted twice.
		test.LiveMetrics, test.History = previousLiveMetrics, previousHistory
		test.historyBytes, test.historyWeights = previousHistoryBytes, previousHistoryWeights
		slog.Error("failed to persist recovered test state", "test_id", test.ID, "status", test.Status, "error", err)
		return err
	}
	// The hydrated row is deliberately not in tr.tests yet. Release from the
	// explicit durable binding and retain that slot ID for retry so startup
	// reconciliation cannot leak capacity merely because map insertion happens
	// later in the load loop.
	if test.TimeslotID != nil {
		slotID := strings.TrimSpace(*test.TimeslotID)
		if err := tr.releaseCapacityReservationBinding(test.ID, slotID); err != nil {
			tr.enqueueCapacityReservationReleaseRetry(test.ID, slotID)
		}
	}
	// The summary this write stored is the one the run is served from: a
	// replica that held it active (a follower promoted to leader) applies it
	// when the reload settles it (reloadStoredTestSnapshotLocked).
	test.storedTerminalSummary = summary
	compactTerminalManagedTestLocked(test)
	return nil
}

func managedTestFromRecord(record *storage.TestRecord) *ManagedTest {
	managedTest := &ManagedTest{
		ID:                       record.ID,
		RefKey:                   record.RefKey,
		MaterializationKey:       record.MaterializationKey,
		Name:                     record.Name,
		Status:                   record.Status,
		ApplicationID:            record.ApplicationID,
		ReleaseID:                record.ReleaseID,
		ScenarioID:               record.ScenarioID,
		ScenarioAutoAssigned:     record.ScenarioAutoAssigned,
		ProjectID:                record.ProjectID,
		FolderID:                 record.FolderID,
		DataPools:                cloneScenarioDataPoolBindings(record.DataPools),
		Groups:                   decodeStoredGroups(record.Groups),
		Assignment:               decodeStoredGeneratorAssignment(record.Assignment),
		TerminationMode:          record.TerminationMode,
		ScenarioMode:             normalizeScenarioMode(record.ScenarioMode),
		ScriptShakeout:           record.ScriptShakeout,
		ResourceBaseline:         record.ResourceBaseline,
		StartDelay:               record.StartDelay,
		GoalConfig:               decodeStoredGoalConfig(record.GoalConfig),
		TrafficProfile:           decodeStoredTrafficProfile(record.TrafficProfile),
		ELKCapture:               decodeStoredELKCapture(record.ELKCapture),
		DynatraceCapture:         decodeStoredDynatraceCapture(record.DynatraceCapture),
		MonitorBindings:          cloneMonitorBindings(record.MonitorBindings),
		TraceContext:             decodeStoredRunTraceContext(record.TraceContext),
		JointEvidence:            decodeStoredJointEvidence(record.JointEvidence),
		AnalysisPolicySelections: decodeStoredRunAnalysisPolicySelections(record.AnalysisPolicySelections),
		TotalVUsers:              record.TotalVUsers,
		Duration:                 time.Duration(record.Duration),
		DurationStr:              persistedDurationString(record.Duration, record.TerminationMode),
		CreatedAt:                record.StartTime,
		ScheduledStartAt:         cloneTimePtr(record.ScheduledStartAt),
		StopAt:                   cloneTimePtr(record.StopAt),
		StartedAt:                cloneTimePtr(record.StartedAt),
		TimeslotID:               cloneStringPtr(record.TimeslotID),
		PendingSince:             record.PendingSince,
		PausedAt:                 cloneTimePtr(record.PausedAt),
		CumulativePause:          time.Duration(record.CumulativePause),
		CapacityWindowStartAt:    cloneTimePtr(record.CapacityWindowStartAt),
		CapacityWindowEndAt:      cloneTimePtr(record.CapacityWindowEndAt),
		BaselinePinned:           record.BaselinePinned,
		BaselinePinnedAt:         record.BaselinePinnedAt,
		CreatedBySubject:         record.CreatedBySubject,
		CreatedByDisplayName:     record.CreatedByDisplayName,
		StartedBySubject:         record.StartedBySubject,
		StartedByDisplayName:     record.StartedByDisplayName,
		StoppedBySubject:         record.StoppedBySubject,
		StoppedByDisplayName:     record.StoppedByDisplayName,
		StartAuthorization:       decodeStoredStartAuthorization(record.StartAuthorization),
		ExecutionPlanApproval:    decodeStoredExecutionPlanApproval(record.ExecutionPlanApproval),
		ExecutionPlan:            decodeStoredExecutionPlanLink(record.ExecutionPlan),
		initialArchiveProvenance: decodeStoredInitialProvenance(record.InitialProvenance),
		Error:                    record.Error,
		pinnedSecrets:            &runPinnedSecretState{},
	}
	runtimeSettings, unreadable, decodeErr := decodeStoredRuntimeSettingsChecked(record.RuntimeSettings)
	managedTest.RuntimeSettings = runtimeSettings
	if decodeErr != nil {
		managedTest.storedRuntimeSettingsError = decodeErr.Error()
		managedTest.unreadableRuntimeSettings = unreadable
		slog.Warn("stored test runtime settings could not be read; the run cannot be restored for execution", "test_id", record.ID, "error", decodeErr)
	}
	if managedTest.initialArchiveProvenance != nil && managedTest.initialArchiveProvenance.ImportedFrom != nil {
		managedTest.ImportedFrom = cloneRunArchiveImportProvenance(managedTest.initialArchiveProvenance.ImportedFrom)
	}
	managedTest.executionSlot = record.ExecutionSlot
	managedTest.placementState = recordEffectivePlacementState(record)
	managedTest.intendedSlot = record.IntendedSlot
	managedTest.grantSlot = record.GrantSlot
	managedTest.grantOwnerID = record.GrantOwnerID
	managedTest.grantGeneration = record.GrantGeneration
	managedTest.grantID = record.GrantID
	recordPreWindowGrantIDLocked(managedTest, record.GrantID)
	managedTest.reservedVUsers = record.ReservedVUsers
	managedTest.durableExecutionGeneration = record.ExecutionGeneration
	managedTest.TelemetryAcceptancePolicyID = record.TelemetryAcceptancePolicyID
	managedTest.TelemetryBudgetPolicyID = record.TelemetryBudgetPolicyID
	if strings.EqualFold(strings.TrimSpace(managedTest.Status), "PENDING") &&
		managedTest.StartAuthorization != nil &&
		strings.TrimSpace(managedTest.StartAuthorization.PendingReason) != "" {
		managedTest.PendingReason = strings.TrimSpace(managedTest.StartAuthorization.PendingReason)
	}
	if record.EndTime != nil {
		managedTest.EndedAt = record.EndTime
	}
	setContinuityCheckpointLocked(managedTest, record.ContinuityCheckpoint)
	// A finished run's live point and sparkline are its stored summary
	// (WP5.3), not a rebuild from interval rows. It is decoded only when the
	// run is hydrated (loadStoredTerminalTestSummary).
	if isTerminalTestStatus(managedTest.Status) {
		managedTest.storedTerminalSummary = record.TerminalSummaryJSON
	}
	return managedTest
}

// restoreManagedTestRuntime rebuilds the process-private engine group specs that
// are intentionally absent from API JSON. New rows carry the exact compiled
// runtime script in groups_json; legacy rows are recompiled from their durable
// scripts so queued work created before this snapshot format remains runnable.
func (tr *TestRunner) restoreManagedTestRuntime(test *ManagedTest) error {
	if tr == nil || test == nil {
		return fmt.Errorf("test is required")
	}
	if len(test.Groups) == 0 {
		return fmt.Errorf("stored test has no groups")
	}
	if test.storedRuntimeSettingsError != "" {
		return fmt.Errorf("stored test runtime settings could not be read: %s", test.storedRuntimeSettingsError)
	}
	adoptDeviceTransitionSLABuiltinForStoredTest(test)
	adoptSingleDeviceInitForStoredTest(test)

	// Legacy rows may contain plaintext runtime overrides even when they already
	// have a compiled script snapshot. Convert those values (and unrecoverable
	// sentinels) to deterministic references before deciding whether the stored
	// script can be trusted. No value is written to the project secret store:
	// unattributed historical rows must never gain secret-write authority during
	// startup, failover, or an ordinary read.
	// A run created from an execution plan stores plain usernames as typed
	// (the plan write rule), so restore keeps them literal as
	// restoreStoredEngineGroupSpecs does.
	literalIdentities := managedTestLiteralRuntimeIdentities(test)
	protectedRuntimeSettings, rootValues, rootChanged, err := protectStoredRuntimeOverrideSecretsIdentities(test.ID, -1, nil, test.RuntimeSettings, literalIdentities)
	if err != nil {
		return fmt.Errorf("protect restored test runtime credentials: %w", err)
	}
	clearValues := func(values map[string]string) {
		for name := range values {
			values[name] = ""
			delete(values, name)
		}
	}
	defer clearValues(rootValues)
	runtimeOverridesChanged := rootChanged
	protectedGroupSettings := make([]*RuntimeSettingsOverride, len(test.Groups))
	for index := range test.Groups {
		protected, values, changed, protectErr := protectStoredRuntimeOverrideSecretsIdentities(test.ID, index, test.Groups[index].script, test.Groups[index].RuntimeSettings, literalIdentities)
		if protectErr != nil {
			clearValues(values)
			return fmt.Errorf("protect restored group[%d] runtime credentials: %w", index, protectErr)
		}
		clearValues(values)
		protectedGroupSettings[index] = protected
		runtimeOverridesChanged = runtimeOverridesChanged || changed
	}
	if runtimeOverridesChanged {
		test.RuntimeSettings = protectedRuntimeSettings
		for index := range test.Groups {
			test.Groups[index].RuntimeSettings = protectedGroupSettings[index]
			test.Groups[index].runtimeSecretValues = nil
		}
	}

	compiledSnapshots := true
	for _, group := range test.Groups {
		if group.script == nil {
			compiledSnapshots = false
			break
		}
	}
	// A compiled script built from plaintext overrides may already contain those
	// literals. Recompile from the durable source scripts after any conversion so
	// the new snapshot contains only {{secret.*}} references.
	if runtimeOverridesChanged {
		compiledSnapshots = false
	}
	if compiledSnapshots {
		specs, err := restoreStoredEngineGroupSpecs(test)
		if err != nil &&
			!errors.Is(err, errLegacyRuntimeSecretSnapshot) &&
			!errors.Is(err, errStaleRuntimeSnapshotValidation) {
			return err
		}
		if err == nil {
			for index := range specs {
				resolver := tr.boundSecretResolverForRunGroup(test, index, specs[index].Script.ProjectID)
				if index < len(test.Groups) {
					resolver = overlayRuntimeSecretResolver(test.Groups[index].runtimeSecretValues, resolver)
				}
				specs[index].SecretResolver = resolver
			}
			test.groupSpecs = specs
			return nil
		}
		test.runtimeSnapshotRepairRequired = true
	}

	// The recompile runs the rows the test's bindings copied when it was
	// created, which the stored groups keep, and lets each binding replace
	// the script dataset (or link) of its name, as creation did.
	sharedDataSources, sharedAvailable := revisionSharedDataSourceSnapshot(test)
	if !sharedAvailable && hasSnapshotDataPools(test.DataPools) {
		return fmt.Errorf("stored test binds data pools whose copied rows it no longer stores, so it cannot be rebuilt; create the test again")
	}
	entries := make([]CreateGroupEntry, 0, len(test.Groups))
	for index, group := range test.Groups {
		// The recompile reads the script library, which holds links, not
		// rows; the stored compiled script holds the rows this test copied.
		var linkedRowsSource *TestGroup
		if len(group.LinkedDataPools) > 0 {
			linkedRowsSource = &test.Groups[index]
		}
		iterationOverride := group.IterationOverride
		if !group.IterationOverrideKnown {
			// Legacy rows have no layer provenance. A repair must preserve their
			// effective execution, so pin that value as an explicit compact
			// override instead of incorrectly treating it as inherited.
			iterationOverride = group.Iterations
		}
		var scenarioSLABlanket *float64
		if test.GoalConfig != nil {
			scenarioSLABlanket = cloneFloat64Ptr(test.GoalConfig.TransactionResponseTimeSLAMs)
		}
		entries = append(entries, CreateGroupEntry{
			Name:                                 group.Name,
			ScriptID:                             group.ScriptID,
			Role:                                 group.Role,
			VUsers:                               group.VUsers,
			RampUp:                               group.RampUp,
			RampDown:                             group.RampDown,
			StartOffset:                          group.StartOffset,
			Stages:                               cloneLoadStages(group.Stages),
			Iterations:                           cloneIntPtr(iterationOverride),
			RuntimeSettings:                      cloneRuntimeSettings(group.RuntimeSettings),
			Assignment:                           cloneGeneratorAssignmentSettings(group.Assignment),
			TransactionResponseTimeSLAMs:         cloneFloat64Ptr(group.TransactionResponseTimeSLAMs),
			scenarioTransactionResponseTimeSLAMs: scenarioSLABlanket,
			InitStrategy:                         group.Initialization,
			ParameterOverrides:                   dsl.CloneParameterPatches(group.ParameterOverrides),
			runtimeSecretScope:                   test.ID,
			literalRuntimeIdentities:             literalIdentities,
			iterationCompletion:                  test.TerminationMode == dsl.TerminationIterations,
			linkedRowsSource:                     linkedRowsSource,
			dataBindings:                         cloneScenarioDataPoolBindings(test.DataPools),
			// The rebuild never re-derives live tables from the script: the
			// stored bindings are what this test admitted.
			declaredLiveTables: append([]DeclaredLiveTableUse(nil), group.DeclaredLiveTables...),
		})
	}
	// The recompile enforces project feature gates the way creation does, so
	// it needs the project's real quota snapshot (read before the lock).
	tr.mu.RLock()
	projectStore := tr.projectStore
	tr.mu.RUnlock()
	var projectQuotas []projectQuotaSnapshot
	if quota, ok := loadProjectQuotaEvidence(projectStore, test.ProjectID, testAssignedPoolID(test)).quotaFor(test); ok {
		projectQuotas = []projectQuotaSnapshot{quota}
	}
	tr.mu.Lock()
	groups, specs, totalVUsers, err := tr.compileManagedTestGroupsForModeWithDataSourcesLocked(entries, test.RuntimeSettings, sharedDataSources, test.ScenarioMode, projectQuotas...)
	tr.mu.Unlock()
	if err != nil {
		return fmt.Errorf("recompile legacy stored groups: %w", err)
	}
	for index := range groups {
		// A link left in place had no copied rows to reuse: the stored script
		// lost them, or the script now links a data pool this test never
		// copied. Only test creation reads data pools.
		if links := dsl.ScriptDataPoolLinks(groups[index].script); len(links) > 0 {
			return fmt.Errorf("stored group %q cannot be rebuilt: data source %q links a data pool whose rows this test did not copy or no longer stores; create the test again", groups[index].Name, links[0].Name)
		}
		// A live table the library script declares now, but the stored test
		// never admitted, would run with no table behind it.
		admitted := map[string]bool{}
		for _, binding := range test.DataPools {
			admitted[strings.ToLower(strings.TrimSpace(binding.Alias))] = true
		}
		for _, use := range groups[index].DeclaredLiveTables {
			if !use.Overridden && !admitted[strings.ToLower(use.Alias)] {
				return fmt.Errorf("stored group %q cannot be rebuilt: its script now declares the live table %q, which this test did not admit; create the test again", groups[index].Name, use.Alias)
			}
		}
	}
	if totalVUsers != test.TotalVUsers {
		return fmt.Errorf("stored test workload changed while recompiling: persisted total %d, restored total %d", test.TotalVUsers, totalVUsers)
	}
	applyTransactionResponseTimeSLAThresholds(test.GoalConfig, groups, specs)
	for index := range groups {
		if index < len(test.Groups) {
			groups[index].ParameterOverrideSources = cloneParameterOverrideSources(test.Groups[index].ParameterOverrideSources)
			if groups[index].Name == test.Groups[index].Name {
				// What a staged run's generators were assigned, and what
				// saves another upload; it is used only while it is the
				// script's file.
				groups[index].DeviceApp = test.Groups[index].DeviceApp
				groups[index].DeviceAvailability = test.Groups[index].DeviceAvailability
			}
		}
		// The recompile used only protected references. Keep no recovered literal
		// overlay in process memory; execution must resolve through the governed
		// project store and therefore fails closed until values are configured.
		groups[index].runtimeSecretValues = nil
		// Recompilation reads the mutable script library. It repairs execution,
		// but cannot recover proof of the original source for this stored run.
		groups[index].browserAuthoredDefinition = protocol.BrowserAuthoredDefinition{}
		if index < len(specs) {
			specs[index].BrowserAuthoredDefinition = protocol.BrowserAuthoredDefinition{}
			specs[index].SecretResolver = tr.boundSecretResolverForRunGroup(test, index, specs[index].Script.ProjectID)
		}
	}
	test.RuntimeSettings = protectedRuntimeSettings
	test.Groups = groups
	test.groupSpecs = specs
	test.runtimeSnapshotRepairRequired = true
	return nil
}

// adoptDeviceTransitionSLABuiltinForStoredTest gives a stored Appium group
// that predates the built-in transition SLA the policy creation gives it
// now, when the test has not started: its shipped script (no default
// threshold) would otherwise be judged by the built-in on current
// generators while the controller and archive, reading the stored policy,
// judge only what it names (or nothing), and placement would not require
// the generator feature. A group with no stored policy resolves it fresh; a
// stored policy with per-transaction entries but no default gets the
// built-in added (dsl.ApplyDeviceTransitionSLABuiltin, the step resolution
// ends with), and the shipped copy's transaction_sla is folded again from
// it. A test that started keeps its stored policy and copy, as its archive
// does.
func adoptDeviceTransitionSLABuiltinForStoredTest(test *ManagedTest) {
	if test == nil || test.StartedAt != nil {
		return
	}
	if test.GoalConfig != nil && test.GoalConfig.TransactionResponseTimeSLAMs != nil {
		// A legacy blanket resolved a policy at creation.
		return
	}
	for index := range test.Groups {
		group := &test.Groups[index]
		if group.TransactionResponseTimeSLAMs != nil || !dsl.ScriptGetsDeviceTransitionSLABuiltin(group.script) {
			continue
		}
		var policy dsl.ResolvedTransactionSLAPolicy
		if group.ResolvedTransactionSLA == nil {
			policy = dsl.ResolveScriptTransactionSLAPolicy(group.script, group.script.Config.TransactionSLA, dsl.TransactionSLALayer{}, dsl.TransactionSLALayer{}, nil, nil)
		} else {
			policy = dsl.ApplyDeviceTransitionSLABuiltin(group.script, *group.ResolvedTransactionSLA)
		}
		group.ResolvedTransactionSLA = &policy
		// The shipped copy was folded by the old ToScriptConfig, which
		// dropped entries with no target of their own (a pass share alone):
		// fold it again so generators judge them with the stored share. The
		// test has not started, so nothing was staged or hashed from the
		// old copy (launch hashes the copy it stages).
		shipped := *group.script
		shipped.Config.TransactionSLA = policy.ToScriptConfig()
		group.script = &shipped
	}
}

func (tr *TestRunner) restoreManagedTestRuntimeAndRepair(test *ManagedTest) error {
	if err := tr.restoreManagedTestRuntime(test); err != nil {
		return err
	}
	if test.CreatedAt.IsZero() {
		test.runtimeSnapshotRepairRequired = false
		return nil
	}
	if !test.runtimeSnapshotRepairRequired || !tr.holdsExecutionLeadership() || test.executionSlot != tr.runnerExecutionSlot() {
		return nil
	}
	return tr.persistManagedTestRuntimeRepair(test)
}

func (tr *TestRunner) persistManagedTestRuntimeRepair(test *ManagedTest) error {
	if tr == nil || test == nil || !test.runtimeSnapshotRepairRequired {
		return nil
	}
	store, ok := tr.testStore.(testRuntimeSnapshotRepairPersistence)
	if !ok {
		return errors.New("test persistence does not support narrow runtime snapshot repair")
	}
	groups := encodeStoredGroups(test.Groups)
	runtimeSettings := runtimeSettingsForStorage(test.RuntimeSettings)
	var (
		repaired bool
		err      error
	)
	if tr.durableExecutionFence {
		token, tokenErr := tr.requireCurrentExecutionFenceToken()
		if tokenErr != nil {
			return tokenErr
		}
		repaired, err = store.RepairTestRuntimeSnapshotIfLeaseHeld(
			test.ID, test.ProjectID, test.MaterializationKey, test.CreatedAt,
			groups, runtimeSettings, tr.executionLeaseName(), token,
		)
	} else {
		repaired, err = store.RepairTestRuntimeSnapshot(
			test.ID, test.ProjectID, test.MaterializationKey, test.CreatedAt,
			groups, runtimeSettings,
		)
	}
	if err != nil {
		return fmt.Errorf("persist protected legacy runtime snapshot: %w", err)
	}
	if !repaired {
		if tr.durableExecutionFence && !tr.holdsExecutionLeadership() {
			return errNotExecutionLeader
		}
		return fmt.Errorf("%w: test %s changed before runtime repair", errStoredTestTransitionFenced, test.ID)
	}
	test.runtimeSnapshotRepairRequired = false
	return nil
}

// managedTestLiteralRuntimeIdentities reports whether a run's root runtime
// row was protected as an execution plan entry's row, whose plain usernames
// stay literal (protectPlanEntryRuntimeOverrideSecrets). Restore, its compiled
// snapshot check and Command Center edits all key on it, so they apply the
// rule creation applied. A run created from a plan has the plan link; a
// revised copy of one has no link, so its groups carry the rule
// (TestGroup.literalRuntimeIdentities, stored with each group).
func managedTestLiteralRuntimeIdentities(test *ManagedTest) bool {
	if test == nil {
		return false
	}
	if test.ExecutionPlan != nil {
		return true
	}
	for index := range test.Groups {
		if test.Groups[index].literalRuntimeIdentities {
			return true
		}
	}
	return false
}

func restoreStoredEngineGroupSpecs(test *ManagedTest) ([]engine.GroupConfig, error) {
	specs := make([]engine.GroupConfig, 0, len(test.Groups))
	for index := range test.Groups {
		group := &test.Groups[index]
		if group.script == nil {
			return nil, fmt.Errorf("group[%d] has no compiled runtime script", index)
		}
		if group.ScriptID != "" && group.script.ID != "" && group.script.ID != group.ScriptID {
			return nil, fmt.Errorf("group[%d] runtime script id %q does not match %q", index, group.script.ID, group.ScriptID)
		}
		if issues := validateStoredExecutionScript(group.script); len(issues) > 0 {
			return nil, fmt.Errorf("group[%d] compiled runtime script is invalid: %s: %w",
				index, strings.Join(issues, "; "), errStaleRuntimeSnapshotValidation)
		}
		rampUp, err := parseOptionalGroupDuration(group.RampUp, index, "ramp_up")
		if err != nil {
			return nil, err
		}
		rampDown, err := parseOptionalGroupDuration(group.RampDown, index, "ramp_down")
		if err != nil {
			return nil, err
		}
		startOffset, err := parseOptionalGroupDuration(group.StartOffset, index, "start_offset")
		if err != nil {
			return nil, err
		}
		if startOffset > test.Duration {
			return nil, fmt.Errorf("group[%d]: start_offset %s begins after the %s scenario deadline", index, startOffset, test.Duration)
		}
		// As at compile: user stages drive a vuser_driven group that sets
		// target_vusers, and in any mode an open-model group runs the rate
		// stages its stages compiled to.
		userStageDriven := normalizeScenarioMode(test.ScenarioMode) == "vuser_driven" && len(group.Stages) > 0 && maxStageTargetVUsers(group.Stages) > 0
		stageDriven := userStageDriven || group.rateStageDriven() && rateStagesDerivedFromStages(group.script, group.Stages)
		initialVUsers := group.VUsers
		engineRampUp := rampUp
		engineRampDown := rampDown
		allowZeroVUsers := false
		// As at compile, only stages that set target_vusers scale the users.
		// Open-model rate stages keep the group's users (an open workload
		// needs a positive count) while their schedule still runs.
		if userStageDriven {
			initialVUsers = stagedInitialVUsers(group.Stages, group.VUsers)
			engineRampUp = 0
			engineRampDown = 0
			allowZeroVUsers = initialVUsers == 0
		}
		redactionConfig, err := engine.NewRedactionConfig(group.redactionRules)
		if err != nil {
			return nil, fmt.Errorf("group[%d] restore redaction config: %w", index, err)
		}
		// A restore classifies the row as the repair before it does (the
		// stored rule, narrowed to what the current rule also seals), so a
		// literal it kept stays a literal.
		// A plan entry's run kept its plain usernames literal at compile
		// (protectPlanEntryRuntimeOverrideSecrets), so its restore does too.
		// Creation protects the root row and the group row separately (a
		// username in one row beside the auth block in the other stays a
		// literal), so restore classifies each row on its own as well, under
		// the names creation gave it (root -1, group index).
		literalIdentities := managedTestLiteralRuntimeIdentities(test)
		_, projectedRuntimeSecrets, _, err := protectStoredRuleRuntimeOverrideSecrets(test.ID, -1, group.script, test.RuntimeSettings, false, literalIdentities)
		if err != nil {
			return nil, fmt.Errorf("group[%d] restore root runtime credentials: %w", index, err)
		}
		_, projectedGroupSecrets, _, err := protectStoredRuleRuntimeOverrideSecrets(test.ID, index, group.script, group.RuntimeSettings, false, literalIdentities)
		if err != nil {
			return nil, fmt.Errorf("group[%d] restore runtime credentials: %w", index, err)
		}
		if len(projectedGroupSecrets) > 0 {
			if projectedRuntimeSecrets == nil {
				projectedRuntimeSecrets = make(map[string]string, len(projectedGroupSecrets))
			}
			for name, value := range projectedGroupSecrets {
				projectedRuntimeSecrets[name] = value
			}
		}
		referencedRuntimeSecrets, err := filterReferencedRuntimeSecretValues(group.script, projectedRuntimeSecrets)
		if err != nil {
			return nil, fmt.Errorf("group[%d] inspect protected runtime credentials", index)
		}
		if len(projectedRuntimeSecrets) > len(referencedRuntimeSecrets) && runtimeSecretValueAppearsInScript(group.script, projectedRuntimeSecrets) {
			return nil, fmt.Errorf("group[%d]: %w", index, errLegacyRuntimeSecretSnapshot)
		}
		group.runtimeSecretValues = cloneRuntimeSecretValues(referencedRuntimeSecrets)
		redactionConfig, err = engine.WithSecretValueRedactionChecked(redactionConfig, runtimeSecretValueList(engine.WithoutShortIdentityOverrideSecrets(group.script, referencedRuntimeSecrets)))
		if err != nil {
			return nil, fmt.Errorf("group[%d] restore runtime credential redaction: %w", index, err)
		}
		group.rampUpDur = rampUp
		group.stageDriven = stageDriven
		group.initialVUsers = initialVUsers
		group.currentVUsers = initialVUsers
		// Restored specs must reach the engine with the same scheduler authority
		// the compile path applies. Snapshots written before that rule existed
		// still carry a script-sourced per-VUser cap, and honoring it here would
		// resume the run with groups that retire early. A Java Vuser snapshot is
		// left exactly as approved: its stamped approval is a content hash that
		// launch re-verifies, and re-stamping it belongs to the compile path, not
		// to a restore-time rewrite. Those snapshots pick the rule up on requeue.
		if _, javaVuserApproved := readJavaVuserAuthoringApproval(group.script); !javaVuserApproved {
			if overriddenCap := applyScheduleIterationAuthority(group.script, group.Iterations); overriddenCap > 0 {
				group.scheduleOverriddenScriptIterations = overriddenCap
				slog.Info("scenario schedule overrides the script per-vuser iteration cap on restore",
					"test_id", test.ID, "group", group.Name, "script_id", group.ScriptID, "script_iterations", overriddenCap)
			}
		}
		specs = append(specs, engine.GroupConfig{
			BrowserAuthoredDefinition: group.browserAuthoredDefinition,
			Name:                      group.Name,
			StartOffset:               startOffset,
			Script:                    group.script,
			VUsers:                    initialVUsers,
			RampUp:                    engineRampUp,
			RampDown:                  engineRampDown,
			AllowZeroVUsers:           allowZeroVUsers,
			InitStrategy:              group.Initialization,
			RedactionConfig:           redactionConfig,
		})
	}
	return specs, nil
}

func (tr *TestRunner) loadStoredTestHistory(test *ManagedTest) {
	tr.loadStoredTestHistoryFrom(test, nil)
}

// loadStoredTestHistoryFrom is loadStoredTestHistory served from prefetch
// when it covers the run.
func (tr *TestRunner) loadStoredTestHistoryFrom(test *ManagedTest, prefetch *storedRunPrefetch) {
	if err := tr.loadStoredTestHistoryLimitFrom(test, maxManagedTestHistory, prefetch); err != nil {
		slog.Warn("failed to load stored test history", "test_id", test.ID, "error", err)
	}
}

func (tr *TestRunner) loadStoredTestHistoryLimit(test *ManagedTest, limit int) error {
	return tr.loadStoredTestHistoryLimitContext(context.Background(), test, limit)
}

func (tr *TestRunner) loadStoredTestHistoryLimitContext(ctx context.Context, test *ManagedTest, limit int) error {
	return tr.loadStoredTestHistoryLimitFromContext(ctx, test, limit, nil)
}

func (tr *TestRunner) loadStoredTestHistoryLimitFrom(test *ManagedTest, limit int, prefetch *storedRunPrefetch) error {
	return tr.loadStoredTestHistoryLimitFromContext(context.Background(), test, limit, prefetch)
}

func (tr *TestRunner) loadStoredTestHistoryLimitFromContext(ctx context.Context, test *ManagedTest, limit int, prefetch *storedRunPrefetch) error {
	if tr.historyStore == nil {
		return nil
	}
	history, prefetched := prefetch.takeHistory(test.ID, limit)
	if !prefetched {
		var err error
		if limited, ok := tr.historyStore.(limitedHistoryPersistence); ok {
			history, err = limited.GetHistoryLimit(test.ID, limit)
		} else {
			history, err = tr.historyStore.GetHistory(test.ID)
		}
		if err != nil {
			return err
		}
	}
	entryLimit := maxManagedTestHistory
	if limit > 0 && limit < entryLimit {
		entryLimit = limit
	}
	// Retention stamps a run before it deletes its rows in chunks, so the
	// stamp is checked after the rows are read: a stamped run (whatever rows
	// remain) is served from the archive's interval file, and an unstamped
	// one had all its rows when they were read (WP5.7). Prefetched boot reads
	// cover unfinished runs only, which retention never prunes.
	if !prefetched {
		if pruned, err := tr.loadPrunedRunHistoryFromArchive(ctx, test, entryLimit); pruned || err != nil {
			return err
		}
	}
	for _, entry := range history {
		switch metrics := entry.(type) {
		case storage.IntervalSummaryRecord:
			appendManagedTestHistoryWithLimits(test, intervalSummaryRecordToLiveMetrics(metrics), entryLimit, maxManagedTestHistoryBytes)
		case *storage.IntervalSummaryRecord:
			if metrics != nil {
				appendManagedTestHistoryWithLimits(test, intervalSummaryRecordToLiveMetrics(*metrics), entryLimit, maxManagedTestHistoryBytes)
			}
		case map[string]any:
			// This is a bit lossy due to any -> map conversion,
			// but works for basic history display.
			appendManagedTestHistoryWithLimits(test, mapToLiveMetrics(metrics), entryLimit, maxManagedTestHistoryBytes)
		}
	}
	if len(test.History) > 0 {
		test.LiveMetrics = test.History[len(test.History)-1]
	}
	return nil
}

func trimTerminalManagedTestRuntime(test *ManagedTest) {
	if test == nil || !isTerminalTestStatus(test.Status) {
		return
	}
	test.pinnedSecrets.invalidate(true)
	test.groupSpecs = nil
	test.multiEngine = nil
	test.goalControl = nil
	// A prepared run that never started did not use it; it holds the
	// generators' clients and the run's supervision token.
	test.preparationDeviceHubCheck = nil
	for index := range test.Groups {
		group := &test.Groups[index]
		if group.script != nil || group.baseScript != nil || len(group.sharedDataSources) > 0 || len(group.redactionRules) > 0 {
			test.terminalGroupRuntimeTrimmed = true
		}
		if group.script != nil {
			group.BrowserDocumentCaptureRequested = dsl.BrowserDocumentCaptureRequested(group.script)
			group.browserHARCaptureRequested = dsl.BrowserHARCaptureRequested(group.script)
			group.NoDeviceTransitionTransactions = appiumScriptEmitsNoDeviceTransitions(group.script)
		}
		group.script = nil
		group.baseScript = nil
		group.sharedDataSources = nil
		group.redactionRules = nil
		group.runtimeSecretValues = nil
		// Only the per-group deadline watcher moves a group to "ended", and it
		// runs only for an enforced target_duration. A run that ends by
		// exhausting iterations, or by stop or failure, would otherwise keep
		// reporting its groups as running after the run is terminal.
		if group.RuntimeState != "" && group.RuntimeState != "ended" {
			group.RuntimeState = "ended"
			if group.EndedAt == nil {
				group.EndedAt = cloneTimePtr(test.EndedAt)
			}
		}
	}
}

func compactTerminalManagedTestLocked(test *ManagedTest) {
	trimTerminalManagedTestRuntime(test)
	// The run-comparison baseline is selected from in-memory candidates only, and
	// it reads exactly the two breakdown maps the tail compaction below releases.
	// Retain a bounded copy first, or every run terminalized in this process
	// would stop being a usable baseline the moment it finished.
	captureComparisonBaselineBreakdown(test)
	if len(test.History) > 1 || len(test.Sparkline) == 0 {
		test.Sparkline = buildManagedTestSparkline(test.History, test.LiveMetrics, defaultManagedTestSparklinePoints)
	}
	if len(test.History) > 1 {
		test.History = []*LiveMetrics{test.History[len(test.History)-1]}
	}
	test.archiveTargetLog = nil
	test.preCalibration = nil
	// The single retained point stays resident for the lifetime of the process,
	// so release the cardinality-unbounded breakdowns it carries. A run that is
	// terminalized in-process otherwise pins one map entry per distinct
	// transaction/error/dependency/operation forever. Re-hydrated terminal runs
	// pass through this same compaction after their bounded typed history loads.
	var compactedTail *LiveMetrics
	if len(test.History) == 1 {
		compactedTail = compactTerminalLiveMetricsTail(test.History[0])
		if test.LiveMetrics == test.History[0] {
			test.LiveMetrics = compactedTail
		}
		test.History[0] = compactedTail
	}
	if test.LiveMetrics != nil && test.LiveMetrics != compactedTail {
		test.LiveMetrics = compactTerminalLiveMetricsTail(test.LiveMetrics)
	}
	if len(test.History) == 0 {
		test.historyBytes = 0
		test.historyWeights = nil
		return
	}
	lastWeight := managedTestHistoryPointWeight(test.History[0], maxManagedTestHistoryBytes)
	test.historyBytes = lastWeight
	test.historyWeights = []int64{lastWeight}
}

// compactTerminalLiveMetricsTail returns a copy of point without the metric
// collections whose size grows with the workload's cardinality rather than with
// a fixed bound. Scalars, group/generator/browser rollups and telemetry are
// retained because they are bounded by the run's own shape.
//
// The detailed terminal view is served from the run archive
// (RunArchiveRecord) and the bounded run-snapshot cache, not from this resident
// point: a terminal run re-hydrated at boot builds its tail from the typed
// interval-summary columns and immediately passes it through this same
// compaction. Dropping them here makes an in-process terminalized run match
// that post-restart shape instead of pinning the live maps until the controller
// is restarted.
//
// The CI SLA limits that are evaluated against per-transaction server telemetry
// have no other terminal source, so the worst transaction per such metric is
// distilled into the bounded slaTelemetryPeaks rollup before Transactions is
// dropped. Terminal GitHub Check summaries would otherwise report every
// configured server-timing SLA as "Not available".
//
// Points that already carry none of them are returned unchanged so repeated
// compaction of the same terminal run does not allocate.
func compactTerminalLiveMetricsTail(point *LiveMetrics) *LiveMetrics {
	if point == nil {
		return nil
	}
	if point.ErrorBreakdown == nil && point.Transactions == nil && point.DependencyHealth == nil &&
		point.DependencyMap == nil && point.ErrorPatterns == nil && point.SOAPOperations == nil &&
		point.NetworkProfiles == nil && point.ByRegion == nil && point.ErrorEvidence == nil {
		return point
	}
	compacted := *point
	// Compaction is idempotent: a point whose transactions were already distilled
	// keeps the peaks it carries instead of losing them to a second pass.
	if peaks := retainedSLATelemetryPeaks(point.Transactions); len(peaks) > 0 {
		compacted.slaTelemetryPeaks = peaks
	}
	compacted.ErrorBreakdown = nil
	compacted.NativeEvidence = nil
	compacted.Transactions = nil
	compacted.DependencyHealth = nil
	compacted.DependencyMap = nil
	compacted.ErrorPatterns = nil
	compacted.SOAPOperations = nil
	compacted.NetworkProfiles = nil
	compacted.ByRegion = nil
	compacted.ErrorEvidence = nil
	return &compacted
}

// loadStoredTerminalTestSummary settles a finished run hydrated from its
// row: it applies the row's terminal summary (WP5.3), so no interval history
// is read, and a run whose summary is missing loads without live metrics or a
// sparkline. A run boot failed has no stored summary on the row it was read
// from; it keeps the newest stored point reconciliation gave it.
func (tr *TestRunner) loadStoredTerminalTestSummary(test *ManagedTest) {
	if test == nil || !isTerminalTestStatus(test.Status) {
		return
	}
	applyStoredTerminalRunSummary(test, test.storedTerminalSummary)
	test.storedTerminalSummary = ""
	compactTerminalManagedTestLocked(test)
}

// loadStoredTestArchiveFrom attaches the run's stored archive catalog row at
// boot, served from prefetch when it covers the run.
func (tr *TestRunner) loadStoredTestArchiveFrom(test *ManagedTest, prefetch *storedRunPrefetch) {
	if tr.archiveStore == nil {
		return
	}
	archive, prefetched := prefetch.archiveFor(test.ID)
	if !prefetched {
		var err error
		if archive, err = tr.archiveStore.GetRunArchive(test.ID); err != nil {
			return
		}
	}
	if archive == nil || archive.TestID != test.ID {
		return
	}
	if !storedArchiveCatalogAvailable(archive) {
		return
	}
	test.Archive = archive
	tr.mu.Lock()
	tr.archives[test.ID] = archive
	tr.mu.Unlock()
}

func storedScenarioToStorage(stored *StoredScenario) *storage.Scenario {
	if stored == nil {
		return nil
	}
	return &storage.Scenario{
		ID:                          stored.ID,
		ProjectID:                   stored.ProjectID,
		RefKey:                      stored.RefKey,
		Name:                        stored.Name,
		WorkloadShapeID:             stored.WorkloadShapeID,
		Duration:                    stored.Duration,
		StartDelay:                  stored.StartDelay,
		TerminationMode:             stored.TerminationMode,
		ScenarioMode:                stored.ScenarioMode,
		ScriptShakeout:              stored.ScriptShakeout,
		ResourceBaseline:            stored.ResourceBaseline,
		Assignment:                  generatorAssignmentForStorage(stored.Assignment),
		GoalConfig:                  goalConfigForStorage(stored.GoalConfig),
		TrafficProfile:              trafficProfileForStorage(stored.TrafficProfile),
		RuntimeSettings:             storedRuntimeSettingsForRewrite(stored.RuntimeSettings, stored.unreadableRuntimeSettings),
		JointEvidence:               jointEvidenceForStorage(stored.JointEvidence),
		TelemetryAcceptancePolicyID: stored.TelemetryAcceptancePolicyID,
		TelemetryBudgetPolicyID:     stored.TelemetryBudgetPolicyID,
		CreatedAt:                   stored.CreatedAt,
		UpdatedAt:                   stored.UpdatedAt,
	}
}

func storedScenarioRefsToStorage(stored *StoredScenario) []storage.ScenarioScript {
	if stored == nil || len(stored.Scripts) == 0 {
		return nil
	}
	scripts := make([]storage.ScenarioScript, 0, len(stored.Scripts))
	for _, ref := range stored.Scripts {
		scripts = append(scripts, storage.ScenarioScript{
			ScenarioID:                   stored.ID,
			Order:                        ref.Order,
			Name:                         ref.Name,
			ScriptID:                     ref.ScriptID,
			Role:                         ref.Role,
			VUsers:                       ref.VUsers,
			RampUp:                       ref.RampUp,
			RampDown:                     ref.RampDown,
			StartOffset:                  ref.StartOffset,
			Stages:                       cloneLoadStages(ref.Stages),
			Iterations:                   ref.Iterations,
			Initialization:               ref.Initialization,
			RuntimeSettings:              storedRuntimeSettingsForRewrite(ref.RuntimeSettings, ref.unreadableRuntimeSettings),
			Assignment:                   generatorAssignmentForStorage(ref.Assignment),
			TransactionResponseTimeSLAMs: cloneFloat64Ptr(ref.TransactionResponseTimeSLAMs),
			ParameterOverrides:           dsl.CloneParameterPatches(ref.ParameterOverrides),
		})
	}
	return scripts
}

func cloneScenarioScriptRefs(in []ScenarioScriptRef) []ScenarioScriptRef {
	if len(in) == 0 {
		return nil
	}
	out := make([]ScenarioScriptRef, len(in))
	copy(out, in)
	for i := range out {
		out[i].Stages = cloneLoadStages(in[i].Stages)
		if in[i].Iterations != nil {
			iterations := *in[i].Iterations
			out[i].Iterations = &iterations
		}
		out[i].RuntimeSettings = cloneRuntimeSettings(in[i].RuntimeSettings)
		out[i].Assignment = cloneGeneratorAssignmentSettings(in[i].Assignment)
		out[i].TransactionResponseTimeSLAMs = cloneFloat64Ptr(in[i].TransactionResponseTimeSLAMs)
		out[i].ParameterOverrides = dsl.CloneParameterPatches(in[i].ParameterOverrides)
	}
	return out
}

func mapToLiveMetrics(m map[string]any) *LiveMetrics {
	// Re-marshal to JSON and unmarshal to struct to handle all fields robustly
	data, err := json.Marshal(m)
	if err != nil {
		return &LiveMetrics{}
	}
	var lm LiveMetrics
	if err := json.Unmarshal(data, &lm); err != nil {
		return &LiveMetrics{}
	}
	return &lm
}

func intervalSummaryRecordToLiveMetrics(record storage.IntervalSummaryRecord) *LiveMetrics {
	live := &LiveMetrics{
		JavaHTTP:            record.JavaHTTP.Retained(),
		MessagingProgress:   record.MessagingProgress.Clone(),
		Messaging:           protocol.CloneMessagingSummaries(record.Messaging),
		NativeEvidence:      storage.CloneNativeIntervalEvidence(record.NativeEvidence),
		CompletedIterations: record.CompletedIterations,
		Timestamp:           record.Timestamp,
		ActiveVUsers:        record.ActiveVUsers,
		TPS:                 record.TPS,
		AvgResponseMs:       record.AvgResponseMs,
		ErrorPct:            record.ErrorPct,
		TotalTx:             record.TotalTx,
		TotalErrors:         record.TotalErrors,
		SLAEligible:         cloneInt64Ptr(record.SLAEligible),
		SLAMissed:           cloneInt64Ptr(record.SLAMissed),
		P50Ms:               record.P50Ms,
		P90Ms:               record.P90Ms,
		P95Ms:               record.P95Ms,
		P99Ms:               record.P99Ms,
		Transactions:        intervalTransactionRecordsToLiveMetrics(record.Transactions),
		ByRegion:            intervalTransactionRecordsToLiveMetrics(record.ByRegion),
		Browser:             browserSummaryRecordToLiveMetrics(record.Browser),
		BrowserByDevice:     browserDeviceSummaryRecordToLiveMetrics(record.BrowserByDevice),
		Device:              record.Device.Clone(),
		Latency:             networkLatencyRecordToLiveMetrics(record.Latency),
	}
	applyIntervalNetworkPhases(live, record.NetworkPhases)
	restoreTransactionsNotTimed(live)
	if len(record.LLM) > 0 {
		var llm LiveLLMMetrics
		if err := json.Unmarshal(record.LLM, &llm); err == nil {
			live.LLM = &llm
		}
	}
	if record.DroppedResultsAvailable || record.DroppedResults > 0 || record.WebsocketClients > 0 || record.WebsocketDroppedMessages > 0 || record.WebsocketDroppedEvents > 0 || !record.CollectedAt.IsZero() || !record.GeneratorPublishedAt.IsZero() || !record.ControllerReceivedAt.IsZero() || !record.PublishedAt.IsZero() || record.SampleAgeMs > 0 || record.GeneratorProcessingLagMs > 0 || record.TransportLagMs > 0 || record.ControllerFanoutLagMs > 0 {
		live.Telemetry = &TelemetryHealth{
			DroppedResultsAvailable:  record.DroppedResultsAvailable,
			DroppedResults:           record.DroppedResults,
			WebsocketClients:         record.WebsocketClients,
			WebsocketDroppedMessages: record.WebsocketDroppedMessages,
			WebsocketDroppedEvents:   record.WebsocketDroppedEvents,
			GeneratorPublishedAt:     record.GeneratorPublishedAt,
			ControllerReceivedAt:     record.ControllerReceivedAt,
			CollectedAt:              record.CollectedAt,
			PublishedAt:              record.PublishedAt,
			GeneratorProcessingLagMs: record.GeneratorProcessingLagMs,
			TransportLagMs:           record.TransportLagMs,
			ControllerFanoutLagMs:    record.ControllerFanoutLagMs,
			SampleAgeMs:              record.SampleAgeMs,
			restoredFromHistory:      true,
		}
	}
	return live
}

func intervalTransactionRecordsToLiveMetrics(records map[string]*storage.IntervalTransactionRecord) map[string]*TxMetrics {
	if len(records) == 0 {
		return nil
	}
	transactions := make(map[string]*TxMetrics, len(records))
	for name, record := range records {
		if record == nil {
			continue
		}
		var slaEligible, slaMissed *int64
		if record.SLAEligible != nil && record.SLAMissed != nil {
			slaEligible = cloneInt64Ptr(record.SLAEligible)
			slaMissed = cloneInt64Ptr(record.SLAMissed)
		}
		transactions[name] = &TxMetrics{
			Name:        record.Name,
			TPS:         record.TPS,
			Count:       record.Count,
			Errors:      record.Errors,
			SLAEligible: slaEligible,
			SLAMissed:   slaMissed,
			AvgMs:       record.AvgMs,
			NotTimed:    record.NotTimed,
		}
	}
	if len(transactions) == 0 {
		return nil
	}
	return transactions
}

func browserSummaryRecordToLiveMetrics(record *storage.BrowserMetricsSummaryRecord) *BrowserLiveMetrics {
	if record == nil {
		return nil
	}
	return &BrowserLiveMetrics{
		Samples:              record.Samples,
		DocumentLoads:        engine.BrowserDocumentLoads(record.DocumentLoads, record.Samples, record.AvgFCPMs, record.AvgLCPMs, record.AvgTTFBMs, record.AvgBlockingResources),
		AvgFCPMs:             record.AvgFCPMs,
		AvgLCPMs:             record.AvgLCPMs,
		AvgCLSScore:          record.AvgCLSScore,
		AvgINPMs:             record.AvgINPMs,
		AvgTTFBMs:            record.AvgTTFBMs,
		AvgBlockingResources: record.AvgBlockingResources,
		AvgLongTaskCount:     record.AvgLongTaskCount,
		AvgJSHeapUsedMB:      record.AvgJSHeapUsedMB,
		AvgBrowserProcessCPU: record.AvgBrowserProcessCPU,
		AvgBrowserProcessMem: record.AvgBrowserProcessMem,
	}
}

func browserDeviceSummaryRecordToLiveMetrics(records map[string]*storage.BrowserDeviceMetricsRecord) map[string]*BrowserDeviceLiveMetrics {
	if len(records) == 0 {
		return nil
	}
	result := make(map[string]*BrowserDeviceLiveMetrics, len(records))
	for name, record := range records {
		if record == nil {
			continue
		}
		result[name] = &BrowserDeviceLiveMetrics{
			DeviceProfile:        record.DeviceProfile,
			DevicePlatform:       record.DevicePlatform,
			DeviceTier:           record.DeviceTier,
			BrowserEngine:        record.BrowserEngine,
			Samples:              record.Samples,
			DocumentLoads:        engine.BrowserDocumentLoads(record.DocumentLoads, record.Samples, record.AvgFCPMs, record.AvgLCPMs, record.AvgTTFBMs, record.AvgBlockingResources),
			AvgFCPMs:             record.AvgFCPMs,
			AvgLCPMs:             record.AvgLCPMs,
			AvgCLSScore:          record.AvgCLSScore,
			AvgINPMs:             record.AvgINPMs,
			AvgTTFBMs:            record.AvgTTFBMs,
			AvgBlockingResources: record.AvgBlockingResources,
			AvgLongTaskCount:     record.AvgLongTaskCount,
			AvgJSHeapUsedMB:      record.AvgJSHeapUsedMB,
			AvgBrowserProcessCPU: record.AvgBrowserProcessCPU,
			AvgBrowserProcessMem: record.AvgBrowserProcessMem,
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func networkLatencyRecordToLiveMetrics(record *storage.NetworkLatencySummaryRecord) *NetworkLatency {
	if record == nil {
		return nil
	}
	latency := &NetworkLatency{Targets: make([]LatencyTarget, 0, len(record.Targets))}
	for _, target := range record.Targets {
		latency.Targets = append(latency.Targets, LatencyTarget{
			Name:           target.Name,
			Endpoint:       target.Endpoint,
			LatencyMs:      target.LatencyMs,
			ProbeTotalMs:   target.ProbeTotalMs,
			DNSMs:          target.DNSMs,
			ConnectMs:      target.ConnectMs,
			TLSMs:          target.TLSMs,
			TTFBMs:         target.TTFBMs,
			HTTPStatus:     target.HTTPStatus,
			ProbeMethod:    target.ProbeMethod,
			IP:             target.IP,
			Hops:           target.Hops,
			LastSuccess:    target.LastSuccess,
			JitterMs:       target.JitterMs,
			SuccessRatePct: target.SuccessRatePct,
			SampleCount:    target.SampleCount,
			RouteStatus:    target.RouteStatus,
			Error:          target.Error,
			Timestamp:      target.Timestamp,
		})
	}
	return latency
}

func (tr *TestRunner) releaseRefLocked(id string) ReleaseRef {
	ref := ReleaseRef{ID: id, Name: id}
	if tr.releaseStore == nil {
		return ref
	}
	release, err := tr.releaseStore.GetRelease(id)
	if err != nil || release == nil {
		return ref
	}
	return ReleaseRef{ID: release.ID, Name: release.Name, ApplicationID: release.ApplicationID}
}

func releaseRefsFromSet(set map[string]ReleaseRef) []ReleaseRef {
	out := make([]ReleaseRef, 0, len(set))
	for _, release := range set {
		out = append(out, release)
	}
	return out
}

func scenarioRefsFromSet(set map[string]ScenarioRef) []ScenarioRef {
	out := make([]ScenarioRef, 0, len(set))
	for _, scenario := range set {
		out = append(out, scenario)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].ID < out[j].ID
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// loadRunArchiveFrom is loadRunArchiveFromStore served from prefetch when it
// covers the run.
func (tr *TestRunner) loadRunArchiveFrom(id string, prefetch *storedRunPrefetch) (*storage.RunArchiveRecord, bool, error) {
	if tr.archiveStore == nil {
		return nil, false, nil
	}
	if record, prefetched := prefetch.archiveFor(id); prefetched {
		return record, record != nil, nil
	}
	return tr.loadRunArchiveFromStore(id)
}

func (tr *TestRunner) loadRunArchiveFromStore(id string) (*storage.RunArchiveRecord, bool, error) {
	if tr.archiveStore == nil {
		return nil, false, nil
	}
	record, err := tr.archiveStore.GetRunArchive(id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return record, record != nil, nil
}

// forgetProject removes successfully deleted project data from the controller's
// in-memory indexes so deleted assets are not served until the next restart.
func (tr *TestRunner) forgetProject(projectID string) {
	projectID = normalizeProjectID(projectID)
	tr.mu.Lock()
	defer tr.mu.Unlock()
	contentDeleted := false
	for id, script := range tr.scripts {
		if script != nil && normalizeProjectID(script.ProjectID) == projectID {
			tr.removeRefKeyLocked(script.RefKey)
			delete(tr.scripts, id)
			contentDeleted = true
		}
	}
	for id, scenario := range tr.scenarios {
		if scenario != nil && normalizeProjectID(scenario.ProjectID) == projectID {
			tr.removeRefKeyLocked(scenario.RefKey)
			tr.removeScenarioReadinessCountersLocked(scenario)
			delete(tr.scenarios, id)
			contentDeleted = true
		}
	}
	tr.contentRevision++
	if contentDeleted {
		tr.publishRuntimeReadinessLocked(time.Now().UTC())
	}
	for id, test := range tr.tests {
		if test != nil && normalizeProjectID(test.ProjectID) == projectID {
			tr.removeRefKeyLocked(test.RefKey)
			tr.forgetRunSnapshotWriteStateLocked(id)
			tr.forgetEvacuationHold(id)
			delete(tr.tests, id)
			tr.phaseLogs.Delete(id)
			delete(tr.archives, id)
			tr.archiveReadCaches().forgetRunArchiveCache(id)
			deleteGroupMetricsHistoryCache(id)
			if tr.storedHistoryCache != nil {
				tr.storedHistoryCache.deleteTest(id)
			}
		}
	}
}

func (tr *TestRunner) saveStoredScript(script *dsl.Script) error {
	return tr.saveStoredScriptWithImportTrust(script, nil, false, "")
}

func (tr *TestRunner) saveStoredScriptWithImportTrust(
	script, prior *dsl.Script,
	trustedImport bool,
	sourceProfile string,
) error {
	if tr.scriptStore == nil {
		return nil
	}
	var projected *dsl.Script
	var err error
	if trustedImport {
		projected, err = preparePersistentImportedLibraryScript(script, prior, sourceProfile)
	} else {
		projected, err = tr.prepareLibraryScript(script, prior)
	}
	if err != nil {
		return err
	}
	// Keep the in-memory object aligned with the disclosure-safe form passed to
	// storage. This seam is also used by the compatibility ref-key backfill for
	// lightweight stores that do not implement the atomic ref-key operation.
	*script = *projected
	return tr.scriptStore.SaveScript(script)
}

func (tr *TestRunner) deleteStoredScript(id string) error {
	if tr.scriptStore != nil {
		return tr.scriptStore.DeleteScript(id)
	}
	return nil
}

func buildManagedTestRecord(test *ManagedTest) *storage.TestRecord {
	if test == nil {
		return nil
	}
	return &storage.TestRecord{
		ID:                             test.ID,
		RefKey:                         test.RefKey,
		MaterializationKey:             test.MaterializationKey,
		Name:                           test.Name,
		Status:                         test.Status,
		ApplicationID:                  test.ApplicationID,
		ReleaseID:                      test.ReleaseID,
		ScenarioID:                     test.ScenarioID,
		ScenarioAutoAssigned:           test.ScenarioAutoAssigned,
		ProjectID:                      normalizeProjectID(test.ProjectID),
		FolderID:                       test.FolderID,
		DataPools:                      cloneScenarioDataPoolBindings(test.DataPools),
		TerminationMode:                test.TerminationMode,
		ScenarioMode:                   test.ScenarioMode,
		ScriptShakeout:                 test.ScriptShakeout,
		ResourceBaseline:               test.ResourceBaseline,
		StartDelay:                     test.StartDelay,
		Assignment:                     test.Assignment,
		TotalVUsers:                    test.TotalVUsers,
		Duration:                       int64(test.Duration),
		StartTime:                      test.CreatedAt,
		ScheduledStartAt:               cloneTimePtr(test.ScheduledStartAt),
		StopAt:                         cloneTimePtr(test.StopAt),
		StartedAt:                      cloneTimePtr(test.StartedAt),
		TimeslotID:                     cloneStringPtr(test.TimeslotID),
		PendingSince:                   test.PendingSince,
		PausedAt:                       cloneTimePtr(test.PausedAt),
		CumulativePause:                int64(test.CumulativePause),
		CapacityWindowStartAt:          cloneTimePtr(test.CapacityWindowStartAt),
		CapacityWindowEndAt:            cloneTimePtr(test.CapacityWindowEndAt),
		BaselinePinned:                 test.BaselinePinned,
		BaselinePinnedAt:               test.BaselinePinnedAt,
		EndTime:                        cloneTimePtr(test.EndedAt),
		Error:                          test.Error,
		CreatedBySubject:               test.CreatedBySubject,
		CreatedByDisplayName:           test.CreatedByDisplayName,
		StartedBySubject:               test.StartedBySubject,
		StartedByDisplayName:           test.StartedByDisplayName,
		StoppedBySubject:               test.StoppedBySubject,
		StoppedByDisplayName:           test.StoppedByDisplayName,
		StartAuthorization:             startAuthorizationForStorage(test.StartAuthorization),
		ExecutionPlanApproval:          test.ExecutionPlanApproval,
		ExecutionPlan:                  executionPlanLinkForStorage(test.ExecutionPlan),
		InitialProvenance:              initialProvenanceForStorage(test.initialArchiveProvenance),
		ExecutionSlot:                  test.executionSlot,
		PlacementState:                 normalizeTestPlacementState(test.placementState),
		IntendedSlot:                   test.intendedSlot,
		GrantSlot:                      test.grantSlot,
		GrantOwnerID:                   test.grantOwnerID,
		GrantGeneration:                test.grantGeneration,
		GrantID:                        test.grantID,
		ReservedVUsers:                 test.reservedVUsers,
		ExecutionGeneration:            test.durableExecutionGeneration,
		ExpectedProjectUpdatedAt:       test.expectedProjectUpdatedAt,
		ExpectedApplicationUpdatedAt:   test.expectedApplicationUpdatedAt,
		ExpectedReleaseUpdatedAt:       test.expectedReleaseUpdatedAt,
		ExpectedStartAdmissionRevision: test.expectedStartAdmissionRevision,
		Groups:                         encodeStoredGroups(test.Groups),
		GoalConfig:                     test.GoalConfig,
		TrafficProfile:                 trafficProfileForStorage(test.TrafficProfile),
		RuntimeSettings:                storedRuntimeSettingsForRewrite(test.RuntimeSettings, test.unreadableRuntimeSettings),
		ELKCapture:                     elkCaptureForStorage(test.ELKCapture),
		DynatraceCapture:               dynatraceCaptureForStorage(test.DynatraceCapture),
		MonitorBindings:                cloneMonitorBindings(test.MonitorBindings),
		TraceContext:                   runTraceContextForStorage(test.TraceContext),
		JointEvidence:                  jointEvidenceForStorage(test.JointEvidence),
		TelemetryAcceptancePolicyID:    test.TelemetryAcceptancePolicyID,
		TelemetryBudgetPolicyID:        test.TelemetryBudgetPolicyID,
		AnalysisPolicySelections:       runAnalysisPolicySelectionsForStorage(test.AnalysisPolicySelections),
		// A full-row save that records the terminal status carries the run's
		// summary; storage keeps the first one a terminal row was given.
		TerminalSummaryJSON: terminalRunSummaryJSONForStatus(test, test.Status),
	}
}

// trackDurableWrite publishes that a durable test write is inside the storage
// driver for the duration of write, so the run-driver panic backstop can tell a
// stalled-but-progressing store from a lock nothing will release.
//
// Every durable test-store write the runner issues while tr.mu is held must go
// through this. Counting only the terminal status write was not enough:
// stopTest's pre-start abort, failClosedUncertainVUserScale's retried record
// write and every VUser-scale reservation issued by a gradual ramp all pin tr.mu
// across a store call too, and while any of them stalled the backstop saw a zero
// gauge, classified a perfectly healthy mutex as orphaned, and re-panicked the
// controller into the crash-loop the extension exists to prevent. The
// operator-triggered writes have exactly the same shape and were the same hole:
// a comparison-baseline pin/unpin, a folder move and a delete each hold tr.mu
// across their store call, so a routine operator click during a store failover
// zeroed the gauge for both readers of it (the backstop and the liveness probe).
//
// The set is enforced by TestEveryTestStoreWriteIsCountedOrDocumented, not by
// this prose: a new tr.testStore write call site must be wrapped here or listed
// there with the reason it cannot be holding tr.mu.
//
// This wrapper covers test-store writes. Lock-held writes to the other stores
// are published by beginLockHeldDurableWrite below, which brackets the whole
// critical section; the gauge itself is shared and store-agnostic.
//
// The gauge is process-wide, so a write that is not blocking the backstop can
// still buy it one interval; that only ever delays a re-panic, and the
// extension cap bounds the delay (runTestPanicRecoveryDurableWriteExtensions).
func (tr *TestRunner) trackDurableWrite(write func() error) error {
	if tr == nil {
		return write()
	}
	tr.durableWritesInFlight.Add(1)
	defer tr.durableWritesInFlight.Add(-1)
	return write()
}

type managedTestRecordSaveSnapshot struct {
	test              *ManagedTest
	record            *storage.TestRecord
	trimmed           bool
	executionFence    string
	expectedProjectID string
	expectedStart     time.Time
	expectedExecGen   uint64
}

func (tr *TestRunner) prepareManagedTestRecordSaveLocked(test *ManagedTest) *managedTestRecordSaveSnapshot {
	if test == nil {
		return nil
	}
	record := buildManagedTestRecord(test)
	return &managedTestRecordSaveSnapshot{
		test:              test,
		record:            record,
		trimmed:           test.terminalGroupRuntimeTrimmed,
		executionFence:    test.executionFence,
		expectedProjectID: normalizeProjectID(test.ProjectID),
		expectedStart:     test.CreatedAt.UTC().Truncate(time.Microsecond),
		expectedExecGen:   test.durableExecutionGeneration,
	}
}

func (tr *TestRunner) persistPreparedManagedTestRecordSave(snap *managedTestRecordSaveSnapshot) error {
	if tr == nil || snap == nil || snap.record == nil || tr.testStore == nil {
		return nil
	}
	if !isTerminalTestStatus(snap.record.Status) && snap.test != nil {
		tr.mu.RLock()
		cur := tr.tests[snap.record.ID]
		stale := cur != snap.test || isTerminalTestStatus(cur.Status) || cur.remoteFinalizing
		tr.mu.RUnlock()
		if stale {
			return fmt.Errorf("%w: test %s transitioned out of active execution before save", errStoredTestTransitionFenced, snap.record.ID)
		}
	}
	return tr.trackDurableWrite(func() error {
		record := snap.record
		if snap.trimmed {
			durable, err := tr.testStore.GetTest(record.ID)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("%w: test %s", errStoredTestMissing, record.ID)
				}
				return fmt.Errorf("load terminal runtime snapshot for test %s: %w", record.ID, err)
			}
			if durable == nil {
				return fmt.Errorf("%w: test %s", errStoredTestMissing, record.ID)
			}
			storedStart := durable.StartTime.UTC().Truncate(time.Microsecond)
			if durable.ExecutionGeneration != snap.expectedExecGen ||
				normalizeProjectID(durable.ProjectID) != snap.expectedProjectID ||
				!storedStart.Equal(snap.expectedStart) {
				return fmt.Errorf("%w: test %s changed before compatibility save", errStoredTestTransitionFenced, record.ID)
			}
			record.Groups = durable.Groups
		}
		return tr.saveManagedTestRecordSnapshot(record, snap.executionFence)
	})
}

// beginLockHeldDurableWrite / endLockHeldDurableWrite bracket a critical section
// that issues durable I/O to a store other than the test store while tr.mu is
// held - scripts, scenarios, settings and archives.
//
// Both readers of the gauge ask the same question, and neither of them is about
// the test store: is tr.mu held by something that is inside the storage driver
// and will therefore come back, or by something nothing will ever release? The
// some compatibility and lifecycle paths still pin tr.mu across non-test-store
// writes, so an answer that only counted test-store writes remains incomplete.
// Ordinary script/scenario authoring and reference allocation run off-lock; the
// remaining guarded paths include deletes, moves, imports, and archive updates.
// Before they were counted, a managed-database failover produced a zero gauge,
// which is precisely the state
// that makes the panic backstop re-panic a healthy controller
// (awaitPanicRecoveryStage) and makes the liveness probe fall back to a blocking
// read until the kubelet restarts the replica
// (healthCheckSnapshotWithoutRunnerLock).
//
// This is a section counter rather than another per-call wrapper on purpose.
// These paths reach their store through shared helpers -
// saveStoredScriptWithImportTrust, deleteStoredScript, compatibility sequence
// allocation, and legacy scenario callbacks - so
// wrapping only the leaf store calls would leave the helper hops uncovered while
// looking complete. Bracketing the lock-held section covers every write it
// reaches, directly or through a helper.
//
// It therefore over-counts: the gauge is also non-zero for the in-memory work
// inside the section. That is deliberate. Under a healthy store a section closes
// in well under a millisecond, and both readers are bounded regardless
// (runTestPanicRecoveryDurableWriteExtensions and
// healthCheckDurableWriteBypassBudget), so the only effect is that a stalled
// store buys a bounded delay instead of an immediate restart - which is the
// whole point of the gauge.
//
// Open the section after tr.mu has been acquired, not before: a goroutine that
// is still parked waiting for the lock is not evidence that the current holder
// is healthy, and counting it would let a genuinely orphaned mutex hold the
// gauge above zero for the full extension budget.
//
// The counter nests, so annotating both an entry point and a helper it calls is
// safe. TestEveryLockHeldDurableWriteIsCounted enforces the invariant instead of
// this comment.
func (tr *TestRunner) beginLockHeldDurableWrite() {
	if tr == nil {
		return
	}
	tr.durableWritesInFlight.Add(1)
}

func (tr *TestRunner) endLockHeldDurableWrite() {
	if tr == nil {
		return
	}
	tr.durableWritesInFlight.Add(-1)
}

// saveManagedTestRecord persists the full row. Most callers hold tr.mu across
// it, so the whole projection-and-write is published to the panic backstop's
// in-flight gauge - the terminal-runtime re-read inside
// buildManagedTestRecordForSave is a store round trip that can stall for just
// as long as the write itself.
func (tr *TestRunner) saveManagedTestRecord(test *ManagedTest) error {
	if tr.testStore != nil {
		return tr.trackDurableWrite(func() error {
			record, err := tr.buildManagedTestRecordForSave(test)
			if err != nil {
				return err
			}
			executionFence := ""
			if test != nil {
				executionFence = test.executionFence
			}
			return tr.saveManagedTestRecordSnapshot(record, executionFence)
		})
	}
	return nil
}

// persistManagedTestVUserScale writes only the durable state a VUser scale
// reservation owns: the group workload snapshot and the run's total VUsers. A
// gradual ramp reserves once per ramp step, and routing every step through
// saveManagedTestRecord re-validated tenant placement, locked the parent
// release row, deep-copied every compiled group script and re-serialized every
// unrelated JSON column of the run - all while tr.mu is held.
//
// The caller must hold tr.mu and must not release it before this returns: the
// group payload references the live compiled scripts instead of deep-copying
// them, and the store marshals it synchronously.
//
// Any store that does not implement the narrow capability, and any write that
// matches no row, falls back to the full-row save so the durable outcome is
// exactly what it was before. So does a run whose terminal compaction has
// already discarded the process-private group material: this payload is built
// from the live groups, and writing that projection into groups_json would
// erase the durable runtime snapshot the compacted copy can no longer
// reconstruct (see buildManagedTestRecordForSave, which restores it).
func (tr *TestRunner) persistManagedTestVUserScale(test *ManagedTest) error {
	if tr == nil || tr.testStore == nil || test == nil {
		return nil
	}
	if test.terminalGroupRuntimeTrimmed {
		return tr.saveManagedTestRecord(test)
	}
	update := storage.TestVUserScaleUpdate{
		ID:          test.ID,
		TotalVUsers: test.TotalVUsers,
		Groups:      storedGroupsForLockedMarshal(test.Groups),
	}
	if tr.durableExecutionFence {
		store, ok := tr.testStore.(storage.LeaseFencedTestVUserScaleWriter)
		if !ok {
			return tr.saveManagedTestRecord(test)
		}
		fence, err := tr.requireClaimedTestExecutionFence(test.executionFence, test.ID)
		if err != nil {
			return err
		}
		var updated bool
		if err := tr.trackDurableWrite(func() error {
			var err error
			updated, err = store.UpdateTestVUserScaleIfLeaseHeld(update, tr.executionLeaseName(), fence)
			if err != nil || updated || isTerminalTestStatus(test.Status) {
				return err
			}
			durable, getErr := tr.testStore.GetTest(test.ID)
			if getErr != nil {
				if !errors.Is(getErr, sql.ErrNoRows) {
					return fmt.Errorf("verify test %s before scale fallback save: %w", test.ID, getErr)
				}
				return nil
			}
			if durable != nil && isTerminalTestStatus(durable.Status) {
				return fmt.Errorf("%w: test %s is already terminal", errStoredTestTransitionFenced, test.ID)
			}
			return nil
		}); err != nil {
			return err
		}
		if updated {
			return nil
		}
		// Either the epoch is gone or the row is; the full-row save reports the
		// correct fenced error for the first and re-materializes for the second.
		return tr.saveManagedTestRecord(test)
	}
	store, ok := tr.testStore.(storage.TestVUserScaleWriter)
	if !ok {
		return tr.saveManagedTestRecord(test)
	}
	var updated bool
	if err := tr.trackDurableWrite(func() error {
		var err error
		updated, err = store.UpdateTestVUserScale(update)
		if err != nil || updated || isTerminalTestStatus(test.Status) {
			return err
		}
		durable, getErr := tr.testStore.GetTest(test.ID)
		if getErr != nil {
			if !errors.Is(getErr, sql.ErrNoRows) {
				return fmt.Errorf("verify test %s before scale fallback save: %w", test.ID, getErr)
			}
			return nil
		}
		if durable != nil && isTerminalTestStatus(durable.Status) {
			return fmt.Errorf("%w: test %s is already terminal", errStoredTestTransitionFenced, test.ID)
		}
		return nil
	}); err != nil {
		return err
	}
	if updated {
		return nil
	}
	return tr.saveManagedTestRecord(test)
}

// storedGroupsForLockedMarshal builds the same durable group payload as
// encodeStoredGroups without deep-copying the compiled scripts. It is only safe
// for writes that are marshalled before tr.mu is released; encodeStoredGroups
// remains the correct builder for record snapshots that outlive the lock.
func storedGroupsForLockedMarshal(groups []TestGroup) any {
	if len(groups) == 0 {
		return []storedTestGroup{}
	}
	stored := make([]storedTestGroup, 0, len(groups))
	for _, group := range groups {
		stored = append(stored, storedTestGroup{
			BrowserAuthoredDefinition: group.browserAuthoredDefinition,
			TestGroup:                 group,
			ParameterOverrides:        group.ParameterOverrides,
			RuntimeScript:             group.script,
			BaseScript:                group.baseScript,
			ScriptRuntime:             group.scriptRuntime,
			SharedDataSources:         group.sharedDataSources,
			RedactionRules:            group.redactionRules,
			LiteralRuntimeIdentities:  group.literalRuntimeIdentities,
			EarlyEnd:                  group.earlyEnd,
		})
	}
	return stored
}

// saveManagedTestRecordSnapshot persists a caller-owned immutable projection.
// It is safe to call after releasing tr.mu and retains the same execution-lease
// fence as saveManagedTestRecord.
func (tr *TestRunner) saveManagedTestRecordSnapshot(record *storage.TestRecord, executionFence string) error {
	if tr == nil || tr.testStore == nil {
		return nil
	}
	if record == nil {
		return fmt.Errorf("test record is required")
	}
	monitoring := runMonitoringEnabled(record.ProjectID)
	if !monitoring {
		if monitors, ok := tr.testStore.(storage.RunMonitorStore); ok {
			jobs, err := monitors.ListRunMonitorJobs(record.ProjectID, record.ID)
			if err != nil {
				return fmt.Errorf("cannot load existing run monitors: %w", err)
			}
			monitoring = len(jobs) > 0
		}
	}
	if monitoring {
		store, ok := tr.testStore.(atomicRunMonitorTestPersistence)
		if !ok {
			return fmt.Errorf("run monitoring requires atomic execution persistence")
		}
		leaseName := ""
		if tr.durableExecutionFence {
			if strings.TrimSpace(executionFence) == "" {
				return errNotExecutionLeader
			}
			leaseName = tr.executionLeaseName()
		}
		if record.Status == "RUNNING" {
			if err := tr.validateMonitorStorageAndSigning(record); err != nil {
				return err
			}
		}
		saved, err := store.SaveTestWithRunMonitors(record, leaseName, executionFence, isTerminalTestStatus(record.Status))
		if err != nil {
			return err
		}
		if !saved {
			return errNotExecutionLeader
		}
		return nil
	}
	if tr.durableExecutionFence {
		fence, err := tr.requireClaimedTestExecutionFence(executionFence, record.ID)
		if err != nil {
			return err
		}
		store, ok := tr.testStore.(leaseFencedTestSavePersistence)
		if !ok {
			return fmt.Errorf("test persistence does not support execution-lease fencing")
		}
		saved, err := store.SaveTestIfLeaseHeld(record, tr.executionLeaseName(), fence)
		if err != nil {
			return err
		}
		if !saved {
			return fmt.Errorf("%w: test %s belongs to an expired execution epoch", errNotExecutionLeader, record.ID)
		}
		return nil
	}
	return tr.testStore.SaveTest(record)
}

// persistManagedTestShakeoutTransition publishes only the lifecycle evidence
// owned by a completed shakeout. The storage CAS prevents this off-lock write
// from resurrecting a row concurrently aborted, deleted, or replaced.
func (tr *TestRunner) persistManagedTestShakeoutTransition(transition storage.TestShakeoutTransition) error {
	if tr == nil || tr.testStore == nil {
		return nil
	}
	store, ok := tr.testStore.(shakeoutTransitionTestPersistence)
	if !ok {
		return errors.New("test persistence does not support conditional shakeout transitions")
	}
	result, err := store.TransitionTestFromShakeout(transition)
	if err != nil {
		return err
	}
	return mapTestStatusTransitionResult(result, errStoredTestMissing, errStoredTestTransitionFenced)
}

// buildManagedTestRecordForSave preserves immutable compiled group snapshots
// when a compatibility persistence implementation can only update a test via
// full-row SaveTest. Terminal compaction deliberately removes those often-large
// objects from ManagedTest; projecting that compacted copy directly would erase
// groups_json and make later inspection/recovery lossy. Production SQL stores
// use targeted updates for these mutations, so the extra read is confined to
// legacy/embedding paths that invoke a full-row save after compaction.
func (tr *TestRunner) buildManagedTestRecordForSave(test *ManagedTest) (*storage.TestRecord, error) {
	record := buildManagedTestRecord(test)
	if tr == nil || tr.testStore == nil || test == nil || !test.terminalGroupRuntimeTrimmed {
		return record, nil
	}
	durable, err := tr.testStore.GetTest(test.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: test %s", errStoredTestMissing, test.ID)
		}
		return nil, fmt.Errorf("load terminal runtime snapshot for test %s: %w", test.ID, err)
	}
	if durable == nil {
		return nil, fmt.Errorf("%w: test %s", errStoredTestMissing, test.ID)
	}
	if !sameStoredTestIdentity(test, durable) {
		return nil, fmt.Errorf("%w: test %s changed before compatibility save", errStoredTestTransitionFenced, test.ID)
	}
	record.Groups = durable.Groups
	return record, nil
}

type initialArchiveProvenanceStore interface {
	SaveTestInitialProvenance(id, projectID string, provenance any) (bool, error)
	SaveTestInitialProvenanceIfLeaseHeld(id, projectID string, provenance any, leaseName, leaseOwnerID string) (bool, error)
}

// persistInitialArchiveProvenance writes only the immutable provenance column
// and returns the authoritative write-once value. The targeted storage method
// reports that the row matched, not whether the candidate or an already-stored
// snapshot won its CASE expression, so durable stores are re-read before an
// archive writer is constructed.
// A full-row SaveTest here could race a concurrent lifecycle mutation and then
// replay stale status/configuration over it. The targeted storage operation is
// also execution-lease fenced in HA mode.
func (tr *TestRunner) persistInitialArchiveProvenance(test *ManagedTest, provenance *RunArchiveProvenance) (RunArchiveProvenance, error) {
	if tr == nil || test == nil || provenance == nil {
		return RunArchiveProvenance{}, fmt.Errorf("test and initial archive provenance are required")
	}
	masked := maskRunArchiveProvenance(*provenance)
	// The executing term belongs to the final provenance refreshed when the
	// archive is finalized; admission-time captures do not know it yet.
	masked.ExecutionGeneration = 0
	tr.mu.Lock()
	if test.initialArchiveProvenance == nil {
		test.initialArchiveProvenance = &masked
	}
	id := test.ID
	projectID := normalizeProjectID(test.ProjectID)
	executionFence := test.executionFence
	durableFence := tr.durableExecutionFence
	authoritativeLocal := maskRunArchiveProvenance(*test.initialArchiveProvenance)
	stored := initialProvenanceForStorage(&authoritativeLocal)
	tr.mu.Unlock()

	if tr.testStore == nil {
		return authoritativeLocal, nil
	}
	store, ok := tr.testStore.(initialArchiveProvenanceStore)
	if !ok {
		// Compatibility stores used by embedders/tests may not yet expose the
		// targeted operation. Serialize their legacy full-row projection under the
		// runner lock so it remains race-free; production SQL stores implement the
		// non-blocking targeted path above.
		tr.mu.Lock()
		err := tr.saveManagedTestRecord(test)
		tr.mu.Unlock()
		if err != nil {
			return RunArchiveProvenance{}, err
		}
		return tr.reloadAuthoritativeInitialArchiveProvenance(test, id, projectID)
	}
	var saved bool
	var err error
	if durableFence {
		fence, fenceErr := tr.requireClaimedTestExecutionFence(executionFence, id)
		if fenceErr != nil {
			return RunArchiveProvenance{}, fenceErr
		}
		saved, err = store.SaveTestInitialProvenanceIfLeaseHeld(id, projectID, stored, tr.executionLeaseName(), fence)
	} else {
		saved, err = store.SaveTestInitialProvenance(id, projectID, stored)
	}
	if err != nil {
		return RunArchiveProvenance{}, err
	}
	if !saved {
		if durableFence {
			return RunArchiveProvenance{}, fmt.Errorf("%w: test %s belongs to an expired execution epoch", errNotExecutionLeader, id)
		}
		return RunArchiveProvenance{}, fmt.Errorf("test %s was not found in project %s", id, projectID)
	}
	return tr.reloadAuthoritativeInitialArchiveProvenance(test, id, projectID)
}

func (tr *TestRunner) reloadAuthoritativeInitialArchiveProvenance(test *ManagedTest, id, projectID string) (RunArchiveProvenance, error) {
	record, err := tr.testStore.GetTest(id)
	if err != nil {
		return RunArchiveProvenance{}, fmt.Errorf("reload durable initial archive provenance for test %s: %w", id, err)
	}
	if record == nil || normalizeProjectID(record.ProjectID) != projectID {
		return RunArchiveProvenance{}, fmt.Errorf("test %s was not found in project %s after initial provenance write", id, projectID)
	}
	authoritative := decodeStoredInitialProvenance(record.InitialProvenance)
	if authoritative == nil {
		return RunArchiveProvenance{}, fmt.Errorf("test %s has no durable initial archive provenance after write", id)
	}
	masked := maskRunArchiveProvenance(*authoritative)
	tr.mu.Lock()
	test.initialArchiveProvenance = &masked
	tr.mu.Unlock()
	return maskRunArchiveProvenance(masked), nil
}

func (tr *TestRunner) AttributeTestCreated(id string, subject string, displayName string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = tr.resolveRefKeyLocked(id)
	test, ok := tr.tests[id]
	if !ok {
		return
	}
	previousSubject := test.CreatedBySubject
	previousDisplayName := test.CreatedByDisplayName
	test.CreatedBySubject = strings.TrimSpace(subject)
	test.CreatedByDisplayName = strings.TrimSpace(displayName)
	if err := tr.saveManagedTestRecord(test); err != nil {
		test.CreatedBySubject = previousSubject
		test.CreatedByDisplayName = previousDisplayName
		slog.Warn("failed to persist test creator attribution", "test_id", id, "error", err)
	}
}

func (tr *TestRunner) AttributeTestStarted(id string, subject string, displayName string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = tr.resolveRefKeyLocked(id)
	test, ok := tr.tests[id]
	if !ok {
		return
	}
	previousSubject := test.StartedBySubject
	previousDisplayName := test.StartedByDisplayName
	test.StartedBySubject = strings.TrimSpace(subject)
	test.StartedByDisplayName = strings.TrimSpace(displayName)
	if err := tr.saveManagedTestRecord(test); err != nil {
		test.StartedBySubject = previousSubject
		test.StartedByDisplayName = previousDisplayName
		slog.Warn("failed to persist test starter attribution", "test_id", id, "error", err)
	}
}

func (tr *TestRunner) AttributeTestStopped(id string, subject string, displayName string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = tr.resolveRefKeyLocked(id)
	test, ok := tr.tests[id]
	if !ok {
		return
	}
	previousSubject := test.StoppedBySubject
	previousDisplayName := test.StoppedByDisplayName
	test.StoppedBySubject = strings.TrimSpace(subject)
	test.StoppedByDisplayName = strings.TrimSpace(displayName)
	if err := tr.saveManagedTestRecord(test); err != nil {
		test.StoppedBySubject = previousSubject
		test.StoppedByDisplayName = previousDisplayName
		slog.Warn("failed to persist test stopper attribution", "test_id", id, "error", err)
	}
}

func (tr *TestRunner) AttributeTestExecutionPlanApproval(id string, approval *storage.ExecutionPlanApproval) {
	snapshot := runArchiveExecutionPlanApprovalSnapshot(approval)
	if snapshot == nil {
		return
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id = tr.resolveRefKeyLocked(id)
	test, ok := tr.tests[id]
	if !ok {
		return
	}
	previousApproval := test.ExecutionPlanApproval
	if snapshot.ApprovedPeakVUsers <= 0 {
		snapshot.ApprovedPeakVUsers = approvedExecutionPlanPeakForTest(test)
	}
	test.ExecutionPlanApproval = snapshot
	if err := tr.saveManagedTestRecord(test); err != nil {
		test.ExecutionPlanApproval = previousApproval
		slog.Warn("failed to persist execution-plan approval attribution", "test_id", id, "error", err)
	}
}

// deleteStoredTest removes the durable test row. DeleteTestDurable calls it with
// tr.mu write-locked, so the store call is published to the panic backstop's
// in-flight gauge like every other lock-held test-row write; see
// trackDurableWrite.
func (tr *TestRunner) deleteStoredTest(id string) (storage.LeaseFencedDeleteResult, error) {
	if tr.testStore == nil {
		return storage.LeaseFencedDeleteDeleted, nil
	}
	if tr.durableExecutionFence {
		leaseOwnerID, err := tr.requireCurrentExecutionFenceToken()
		if err != nil {
			return storage.LeaseFencedDeleteFenced, err
		}
		store, ok := tr.testStore.(leaseFencedTestDeletePersistence)
		if !ok {
			return storage.LeaseFencedDeleteFenced, fmt.Errorf("test persistence does not support execution-lease-fenced deletion")
		}
		var result storage.LeaseFencedDeleteResult
		if err := tr.trackDurableWrite(func() error {
			var err error
			result, err = store.DeleteTestIfLeaseHeld(id, tr.executionLeaseName(), leaseOwnerID)
			return err
		}); err != nil {
			return result, err
		}
		if result == storage.LeaseFencedDeleteFenced {
			if !tr.durableExecutionLeaseStillHeld(tr.executionLeaseName(), leaseOwnerID) {
				return result, errNotExecutionLeader
			}
			return result, errWrongExecutionSlot
		}
		return result, nil
	}
	if err := tr.trackDurableWrite(func() error {
		return tr.testStore.DeleteTest(id)
	}); err != nil {
		return storage.LeaseFencedDeleteFenced, err
	}
	return storage.LeaseFencedDeleteDeleted, nil
}

const (
	liveMetricsHistoryBatchWindow = 10 * time.Millisecond
	liveMetricsHistoryBatchMax    = 64
)

type historyBatchStore interface {
	SaveHistoryBatch([]storage.HistoryBatchItem) error
}

type historyBatchRequest struct {
	item storage.HistoryBatchItem
	done chan error
}

func (tr *TestRunner) saveLiveMetricsHistory(testID string, timestamp time.Time, live *LiveMetrics) error {
	if tr.historyStore != nil {
		activeRuns := 0
		tr.mu.RLock()
		for _, candidate := range tr.tests {
			if candidate != nil && candidate.executionCtx != nil && !isTerminalTestStatus(candidate.Status) {
				activeRuns++
				if activeRuns >= 2 {
					break
				}
			}
		}
		tr.mu.RUnlock()

		var err error
		if batchStore, ok := tr.historyStore.(historyBatchStore); ok && activeRuns >= 2 {
			err = tr.saveLiveMetricsHistoryBatched(batchStore, storage.HistoryBatchItem{
				TestID:    testID,
				Timestamp: timestamp,
				Metrics:   live,
			})
		} else {
			err = tr.historyStore.SaveHistory(testID, timestamp, live)
		}
		if err != nil {
			return err
		}
		// Only terminal runs can populate this cache. Avoid scanning its bounded
		// keyset on every active metrics tick, while still catching a final write
		// that began before terminalization and completed afterward.
		tr.mu.RLock()
		status := ""
		if test := tr.tests[testID]; test != nil {
			status = test.Status
		}
		tr.mu.RUnlock()
		if isTerminalTestStatus(status) && tr.storedHistoryCache != nil {
			tr.storedHistoryCache.deleteTest(testID)
		}
	}
	return nil
}

func (tr *TestRunner) saveLiveMetricsHistoryBatched(store historyBatchStore, item storage.HistoryBatchItem) error {
	req := historyBatchRequest{
		item: item,
		done: make(chan error, 1),
	}
	var immediate []historyBatchRequest
	tr.historyBatchMu.Lock()
	tr.historyBatchQueue = append(tr.historyBatchQueue, req)
	if len(tr.historyBatchQueue) >= liveMetricsHistoryBatchMax {
		immediate = tr.historyBatchQueue
		tr.historyBatchQueue = nil
	} else if !tr.historyBatchScheduled {
		tr.historyBatchScheduled = true
		time.AfterFunc(liveMetricsHistoryBatchWindow, func() {
			tr.flushHistoryBatch(store)
		})
	}
	tr.historyBatchMu.Unlock()
	if len(immediate) > 0 {
		tr.execHistoryBatch(store, immediate)
	}
	return <-req.done
}

func (tr *TestRunner) flushHistoryBatch(store historyBatchStore) {
	tr.historyBatchMu.Lock()
	tr.historyBatchScheduled = false
	batch := tr.historyBatchQueue
	tr.historyBatchQueue = nil
	tr.historyBatchMu.Unlock()
	if len(batch) == 0 {
		return
	}
	tr.execHistoryBatch(store, batch)
}

func (tr *TestRunner) execHistoryBatch(store historyBatchStore, batch []historyBatchRequest) {
	items := make([]storage.HistoryBatchItem, len(batch))
	for i, req := range batch {
		items[i] = req.item
	}
	err := store.SaveHistoryBatch(items)
	for _, req := range batch {
		req.done <- err
	}
}

func (tr *TestRunner) updateStoredTestStatus(testID string, status string, endTime *time.Time, errStr string) error {
	executionFence := ""
	if tr.durableExecutionFence {
		tr.mu.RLock()
		if test := tr.tests[testID]; test != nil {
			executionFence = test.executionFence
		}
		tr.mu.RUnlock()
	}
	if err := tr.persistStoredTestStatus(testID, executionFence, status, endTime, errStr); err != nil {
		return err
	}
	// A terminal status is visible to admission only after the durable test row
	// commits. Releasing the reservation first would let new work consume capacity
	// while a failover controller still sees the run as active.
	if err := tr.releaseCapacityReservationForTerminalStatus(testID, status); err != nil {
		tr.mu.RLock()
		slotID := ""
		if test := tr.tests[testID]; test != nil && test.TimeslotID != nil {
			slotID = strings.TrimSpace(*test.TimeslotID)
		}
		tr.mu.RUnlock()
		tr.enqueueCapacityReservationReleaseRetry(testID, slotID)
	}
	return nil
}

// persistStoredTestStatus writes only the test transition. Callers that hold
// tr.mu use this helper and release secondary resources after unlocking, avoiding
// the recursive tr.mu read taken by releaseCapacityReservationForTerminalStatus.
// A terminal transition is written with persistStoredTerminalTestStatus, which
// records the run's summary in the same statement.
func (tr *TestRunner) persistStoredTestStatus(testID string, executionFence string, status string, endTime *time.Time, errStr string) error {
	return tr.persistStoredTestStatusWithSummary(testID, executionFence, status, endTime, errStr, "")
}

// persistStoredTerminalTestStatus is persistStoredTestStatus for test that
// also records its terminal summary (terminal_run_summary.go), computed from
// test as it is now: the caller holds tr.mu, or owns test, and has applied
// the run's final metrics.
func (tr *TestRunner) persistStoredTerminalTestStatus(test *ManagedTest, status string, endTime *time.Time, errStr string) error {
	return tr.persistStoredTestStatusWithSummary(test.ID, test.executionFence, status, endTime, errStr, terminalRunSummaryJSONForStatus(test, status))
}

// persistStoredTestStatusWithSummary is persistStoredTestStatus carrying a
// terminal summary into the same statement. A store without the summary
// writes is written through the plain status writes, without one.
func (tr *TestRunner) persistStoredTestStatusWithSummary(testID string, executionFence string, status string, endTime *time.Time, errStr, summary string) error {
	if tr.testStore == nil {
		return nil
	}
	// Publish that a status write is in the storage driver right now. The
	// run-driver panic backstop uses this to distinguish a terminal transition
	// that is merely waiting on a stalled database from one wedged behind a lock
	// nothing will release; see awaitPanicRecoveryStage.
	tr.durableWritesInFlight.Add(1)
	defer tr.durableWritesInFlight.Add(-1)
	if tr.durableExecutionFence {
		if strings.TrimSpace(executionFence) == "" {
			return errNotExecutionLeader
		}
		store, ok := tr.testStore.(leaseFencedActiveTestStatusPersistence)
		if !ok {
			return fmt.Errorf("test persistence does not support execution-lease-fenced lifecycle transitions")
		}
		summaryStore, withSummary := tr.testStore.(leaseFencedActiveTestStatusSummaryPersistence)
		var result storage.TestStatusTransitionResult
		if err := retryDurableTransition(func() error {
			var err error
			leaseName := tr.executionLeaseName()
			if withSummary {
				result, err = summaryStore.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(testID, status, endTime, errStr, summary, leaseName, executionFence)
			} else {
				result, err = store.UpdateTestStatusIfActiveAndLeaseHeld(testID, status, endTime, errStr, leaseName, executionFence)
			}
			return err
		}); err != nil {
			return err
		}
		return mapTestStatusTransitionResult(
			result,
			fmt.Errorf("%w: %s", errStoredTestMissing, testID),
			fmt.Errorf("%w: test %s belongs to an expired execution epoch", errNotExecutionLeader, testID),
		)
	}
	if store, ok := tr.testStore.(activeTestStatusPersistence); ok {
		summaryStore, withSummary := tr.testStore.(activeTestStatusSummaryPersistence)
		var result storage.TestStatusTransitionResult
		if err := retryDurableTransition(func() error {
			var err error
			if withSummary {
				result, err = summaryStore.UpdateTestStatusIfActiveWithSummary(testID, status, endTime, errStr, summary)
			} else {
				result, err = store.UpdateTestStatusIfActive(testID, status, endTime, errStr)
			}
			return err
		}); err != nil {
			return err
		}
		return mapTestStatusTransitionResult(
			result,
			fmt.Errorf("%w: %s", errStoredTestMissing, testID),
			fmt.Errorf("%w: test %s has a newer state", errStoredTestTransitionFenced, testID),
		)
	}
	return retryDurableTransition(func() error {
		if summaryStore, ok := tr.testStore.(summaryTestStatusPersistence); ok {
			return summaryStore.UpdateTestStatusWithSummary(testID, status, endTime, errStr, summary)
		}
		return tr.testStore.UpdateTestStatus(testID, status, endTime, errStr)
	})
}

func (tr *TestRunner) saveRunArchiveRecord(record *storage.RunArchiveRecord) error {
	if tr.archiveStore == nil || record == nil {
		return nil
	}
	tr.populateRunArchiveTrendPoint(record)
	return tr.archiveStore.SaveRunArchive(record)
}

func (tr *TestRunner) updateRunArchiveTrendPointIfUnchanged(expected *storage.RunArchiveRecord, trendPointJSON string) (bool, error) {
	if tr == nil || tr.archiveStore == nil || expected == nil || strings.TrimSpace(trendPointJSON) == "" {
		return false, nil
	}
	store, ok := tr.archiveStore.(archiveTrendPointPersistence)
	if !ok {
		// A full-row SaveRunArchive fallback is intentionally unsafe here: the
		// projection is generated from a read snapshot that may have been
		// superseded by a manifest refresh.
		return false, nil
	}
	updated, err := store.UpdateRunArchiveTrendPointIfUnchanged(expected, trendPointJSON)
	if err != nil || !updated {
		return updated, err
	}

	tr.mu.Lock()
	defer tr.mu.Unlock()
	if current := tr.archives[expected.TestID]; sameRunArchiveRecordVersion(current, expected, tr.archiveStore) && current.TrendPointJSON == expected.TrendPointJSON {
		copy := *current
		copy.TrendPointJSON = trendPointJSON
		tr.archives[expected.TestID] = &copy
	}
	if test := tr.tests[expected.TestID]; test != nil && sameRunArchiveRecordVersion(test.Archive, expected, tr.archiveStore) && test.Archive.TrendPointJSON == expected.TrendPointJSON {
		copy := *test.Archive
		copy.TrendPointJSON = trendPointJSON
		test.Archive = &copy
	}
	return true, nil
}

func localStagedArchiveRecordForRead(record *storage.RunArchiveRecord) *storage.RunArchiveRecord {
	if record == nil {
		return nil
	}
	if strings.TrimSpace(record.ArchivePath) == "" || strings.TrimSpace(record.ManifestPath) == "" {
		return record
	}
	if archiveRecordBackend(record) == archiveBackendFilesystem {
		return record
	}
	if _, err := os.Stat(record.ManifestPath); err != nil {
		return record
	}
	localCopy := *record
	localCopy.ArchiveBackend = archiveBackendFilesystem
	localCopy.ArchiveURI = ""
	localCopy.ManifestURI = ""
	return &localCopy
}

func (tr *TestRunner) populateRunArchiveTrendPoint(record *storage.RunArchiveRecord) {
	if record == nil || strings.TrimSpace(record.TrendPointJSON) != "" {
		return
	}
	test, ok := tr.GetTest(record.TestID)
	if !ok || test == nil {
		return
	}
	report, err := tr.archiveReadCaches().cachedRunArchiveReport(localStagedArchiveRecordForRead(record))
	if err != nil {
		slog.Warn("archive trend point could not be generated", "test_id", record.TestID, "err", err)
		return
	}
	// The goal attainment summary rides in the trend point, which is saved
	// with the archive record, so a run reloaded from storage gets it back
	// (maskManagedTestWithOptions reads it from there).
	goal := goalAttainmentSummaryOf(report.Overview.GoalAttainment)
	encoded, err := json.Marshal(runArchiveTrendPointRecord{
		ReleaseTrendPoint: trendPointFromRun(releaseTrendRun{Test: test, Report: report}),
		GoalAttainment:    goal,
	})
	if err == nil {
		record.TrendPointJSON = string(encoded)
	}
	tr.recordGoalAttainmentSummary(test, goal)
}

func (tr *TestRunner) captureUsageSnapshotForTerminalRun(testID string, projectID string) {
	if tr == nil || tr.usageStore == nil {
		return
	}
	projectID = normalizeProjectID(projectID)
	if _, err := tr.captureUsageSnapshotForCadence(projectID); err != nil {
		slog.Warn("failed to save usage accounting snapshot", "test_id", testID, "project_id", projectID, "error", err)
	}
}

func (tr *TestRunner) captureUsageSnapshotForCadence(projectID string) (*storage.UsageAccountingSnapshot, error) {
	if tr == nil || tr.usageStore == nil {
		return nil, nil
	}
	projectID = strings.TrimSpace(projectID)
	if projectID != "" {
		projectID = normalizeProjectID(projectID)
	}
	if tr.scaleOutEnabled {
		tr.refreshTestsForHARead()
	}
	tr.mu.RLock()
	tests := make([]*ManagedTest, 0, len(tr.tests))
	for _, test := range tr.tests {
		tests = append(tests, cloneManagedTestForReadLocked(test))
	}
	tr.mu.RUnlock()
	return tr.saveUsageAccountingSnapshotFromTests(projectID, tests)
}

func (tr *TestRunner) saveUsageAccountingSnapshotFromTests(projectID string, tests []*ManagedTest) (*storage.UsageAccountingSnapshot, error) {
	usage := usageAccountingFromTests(projectID, tests)
	payload, err := json.Marshal(usage)
	if err != nil {
		return nil, fmt.Errorf("encode usage accounting snapshot: %w", err)
	}
	now := time.Now().UTC()
	snapshot := &storage.UsageAccountingSnapshot{
		ID:          uuid.NewString(),
		ProjectID:   projectID,
		GeneratedAt: usage.GeneratedAt,
		PayloadJSON: string(payload),
		CreatedAt:   now,
	}
	if err := tr.usageStore.SaveUsageAccountingSnapshot(snapshot); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func (tr *TestRunner) UsageAccountingSnapshotInterval() time.Duration {
	if tr == nil {
		return 0
	}
	seconds := tr.GetSystemSettings().General.UsageSnapshotIntervalSeconds
	if seconds <= 0 {
		return 0
	}
	interval, ok := checkedDuration(seconds, time.Second)
	if !ok {
		return 0
	}
	return interval
}

const (
	usageSnapshotLookupPageSize = 500
	maxUsageSnapshotLookupPages = 20
)

func (tr *TestRunner) latestGlobalUsageSnapshotTime() (time.Time, error) {
	if tr == nil || tr.usageStore == nil {
		return time.Time{}, nil
	}
	// Read every project (storage.AllProjects). Walk newest
	// pages until the first global cadence row is found. Bound the fallback scan:
	// a compatibility store that ignores offset (or a database containing only a
	// very large project history) must not trap leadership acquisition in an
	// infinite/full-table walk. If the marker is older than the scan window the
	// cadence safely treats it as absent and writes a fresh global marker.
	for page := 0; page < maxUsageSnapshotLookupPages; page++ {
		offset := page * usageSnapshotLookupPageSize
		snapshots, err := tr.usageStore.ListUsageAccountingSnapshots(storage.AllProjects, usageSnapshotLookupPageSize, offset)
		if err != nil {
			return time.Time{}, err
		}
		for _, snapshot := range snapshots {
			if snapshot != nil && strings.TrimSpace(snapshot.ProjectID) == "" {
				return snapshot.GeneratedAt.UTC(), nil
			}
		}
		if len(snapshots) < usageSnapshotLookupPageSize {
			return time.Time{}, nil
		}
	}
	return time.Time{}, nil
}

func (tr *TestRunner) RunUsageAccountingSnapshotCadence(ctx context.Context, ticks <-chan time.Time) {
	if tr == nil || ticks == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			if _, err := tr.captureUsageSnapshotForCadence(""); err != nil {
				slog.Warn("failed to save cadence usage accounting snapshot", "error", err)
			}
		}
	}
}
