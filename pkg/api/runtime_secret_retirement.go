package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
)

// reservedRuntimeSecretNamesIn returns the controller-reserved runtime secret
// names the JSON form of values references. An encoding failure is returned:
// callers deciding whether a value is still in use must not read it as none.
func reservedRuntimeSecretNamesIn(names map[string]struct{}, values ...any) error {
	for _, value := range values {
		raw, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("inspect runtime secret references: %w", err)
		}
		reservedRuntimeSecretNamesInText(names, raw)
	}
	return nil
}

// reservedRuntimeSecretNamesInText adds the controller-reserved runtime
// secret names raw text references, whether or not the text decodes as a
// runtime settings row.
func reservedRuntimeSecretNamesInText(names map[string]struct{}, raw []byte) {
	for _, match := range runtimeOverrideSecretReferencePattern.FindAllSubmatch(raw, -1) {
		if len(match) < 2 {
			continue
		}
		if name, err := engine.NormalizeLogicalSecretName(string(match[1])); err == nil && strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
			names[name] = struct{}{}
		}
	}
}

// storedScenarioRuntimeSecretNames lists the reserved names a cached scenario's
// root and group runtime settings reference.
func storedScenarioRuntimeSecretNames(scenario *StoredScenario) map[string]struct{} {
	names := map[string]struct{}{}
	if scenario == nil {
		return names
	}
	for name := range heldReservedRuntimeSecretNames(scenario.RuntimeSettings) {
		names[name] = struct{}{}
	}
	// A row this build cannot use is kept as stored (and runs again on a
	// build that can), so its references are still held.
	reservedRuntimeSecretNamesInText(names, scenario.unreadableRuntimeSettings)
	for _, ref := range scenario.Scripts {
		for name := range heldReservedRuntimeSecretNames(ref.RuntimeSettings) {
			names[name] = struct{}{}
		}
		reservedRuntimeSecretNamesInText(names, ref.unreadableRuntimeSettings)
	}
	return names
}

// managedTestRuntimeSecretNames lists the reserved names a run's root and group
// runtime settings reference.
func managedTestRuntimeSecretNames(test *ManagedTest) map[string]struct{} {
	names := map[string]struct{}{}
	if test == nil {
		return names
	}
	for name := range heldReservedRuntimeSecretNames(test.RuntimeSettings) {
		names[name] = struct{}{}
	}
	reservedRuntimeSecretNamesInText(names, test.unreadableRuntimeSettings)
	for _, group := range test.Groups {
		for name := range heldReservedRuntimeSecretNames(group.RuntimeSettings) {
			names[name] = struct{}{}
		}
	}
	return names
}

// runtimeTextReferenceTestPersistence reads only the stored runs that mention
// given text in their runtime settings or groups, so checking a few names does
// not load every run of the project.
type runtimeTextReferenceTestPersistence interface {
	ListTestsMentioningRuntimeText(projectID string, needles []string) ([]*storage.TestRecord, error)
}

// runtimeTextReferenceScenarioPersistence reads only the stored scenario
// runtime rows (root and group, as stored, decodable or not) that mention
// given text, so checking a few names does not load every scenario.
type runtimeTextReferenceScenarioPersistence interface {
	ListScenarioRuntimeRowsMentioning(needles []string) ([]storage.ScenarioRuntimeRowMention, error)
}

// runtimeSecretNamesStillReferenced returns the reserved names that any
// scenario or run of the project still references. The scenario named by
// excludeScenarioID is read from durable storage instead of the cache, because
// the caller has just committed (or deleted) it; keep adds the references of
// that committed row for runners without durable scenario storage. Durable
// runs are read by the candidate names when the store supports it, so the scan
// is bounded by the runs that mention them. Other scenarios are read from
// durable storage by the candidate names as well, not only from this
// replica's cache: in HA another replica may have stored a copy that holds
// the same references (and a kept row this build cannot decode still holds
// its references). A durable scenario row counts in any project: names are
// scoped by scenario, so only a copy shares them, and keeping a value is safe
// where retiring one a scenario needs is not. Any read failure is returned so
// the caller keeps every candidate.
func (tr *TestRunner) runtimeSecretNamesStillReferenced(projectID, excludeScenarioID string, keep map[string]struct{}, candidates []string) (map[string]struct{}, error) {
	projectID = normalizeProjectID(projectID)
	excludeScenarioID = strings.TrimSpace(excludeScenarioID)
	referenced := map[string]struct{}{}
	for name := range keep {
		referenced[name] = struct{}{}
	}
	tr.mu.RLock()
	for id, scenario := range tr.scenarios {
		if scenario == nil || id == excludeScenarioID || normalizeProjectID(scenario.ProjectID) != projectID {
			continue
		}
		for name := range storedScenarioRuntimeSecretNames(scenario) {
			referenced[name] = struct{}{}
		}
	}
	for _, test := range tr.tests {
		if test == nil || normalizeProjectID(test.ProjectID) != projectID {
			continue
		}
		for name := range managedTestRuntimeSecretNames(test) {
			referenced[name] = struct{}{}
		}
	}
	tr.mu.RUnlock()
	testStore, scenarioStore := tr.testStore, tr.scenarioStore
	if testStore != nil {
		var records []*storage.TestRecord
		var err error
		if targeted, ok := testStore.(runtimeTextReferenceTestPersistence); ok {
			records, err = targeted.ListTestsMentioningRuntimeText(projectID, candidates)
		} else {
			records, err = testStore.ListTests(projectID, nil)
		}
		if err != nil {
			return nil, fmt.Errorf("list runs for runtime credential references: %w", err)
		}
		for _, record := range records {
			if record == nil {
				continue
			}
			if err := reservedRuntimeSecretNamesIn(referenced, record.RuntimeSettings, record.Groups); err != nil {
				return nil, err
			}
		}
	}
	if targeted, ok := scenarioStore.(runtimeTextReferenceScenarioPersistence); ok && len(candidates) > 0 {
		rows, err := targeted.ListScenarioRuntimeRowsMentioning(candidates)
		if err != nil {
			return nil, fmt.Errorf("list scenarios for runtime credential references: %w", err)
		}
		for _, row := range rows {
			reservedRuntimeSecretNamesInText(referenced, []byte(row.RuntimeSettings))
		}
	}
	if scenarioStore != nil && excludeScenarioID != "" {
		scenario, scripts, err := scenarioStore.GetScenario(excludeScenarioID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("read scenario for runtime credential references: %w", err)
		}
		if err == nil && scenario != nil {
			if err := reservedRuntimeSecretNamesIn(referenced, scenario, scripts); err != nil {
				return nil, err
			}
		}
	}
	return referenced, nil
}

// retireRuntimeOverrideSecrets deletes governed runtime credentials that a
// committed change (a replaced or cleared credential, a removed group, a
// deleted scenario or run) stopped referencing. A candidate is deleted only
// when no scenario or run of the project references it any more and the
// controller's own provisioning created the current value; the delete is the
// store's creator-checked rollback, so a value an operator replaced or created
// under the same name is never removed. Failures keep the value and are only
// logged: the change itself has already committed.
//
// The caller must not hold tr.mu, and must hold the project's test mutation
// exclusively (retireRuntimeOverrideSecretsFenced) so a run created from the
// previous version cannot persist its reference between the reference scan
// and the delete.
func (tr *TestRunner) retireRuntimeOverrideSecrets(projectID string, candidates map[string]struct{}, resourceType, resourceID string, auditActor testCreationActor, trigger string, keep map[string]struct{}) {
	if tr == nil || len(candidates) == 0 {
		return
	}
	names := make([]string, 0, len(candidates))
	for name := range candidates {
		if _, kept := keep[name]; kept || !strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	store := tr.projectSecretStore
	if !secretstore.SupportsCreatedValueRollback(store) {
		return
	}
	if (resourceType == "scenario" && (!tr.holdsExecutionLeadership() || tr.runnerExecutionSlot() != 0)) ||
		(resourceType == "test" && tr.runnerExecutionSlot() != 0) {
		// Runs are created on primary slot 0, which holds the active
		// retired-secret log checked during test creation. Neither a follower
		// nor a worker slot may retire secrets locally where slot 0's
		// in-process log cannot observe them, so they hand the names to
		// slot 0 via the durable recovery journal.
		tr.deferRuntimeOverrideSecretRetirementForResource(projectID, names, resourceType, resourceID, auditActor)
		return
	}
	tr.retireRuntimeOverrideSecretNames(projectID, names, resourceType, resourceID, auditActor, trigger, keep)
}

// runtimeOverrideSecretRetirementGateWait bounds how long an inline
// retirement (a scenario save or delete, a run delete) waits to hold the
// project's mutation gate exclusively. A project that stays busy hands
// scenario names to the leader's deferred sweep and keeps run names: a leaked
// value is safe, a retired one a run still needs is not.
const runtimeOverrideSecretRetirementGateWait = 2 * time.Second

// retireRuntimeOverrideSecretsFenced is retireRuntimeOverrideSecrets holding
// the project's mutation gate exclusively, as the deferred sweep does. A run
// being created in the project holds the gate shared from its retired-name
// check through its durable insert, so it either stored its reference before
// the scan or is checked after the delete (rejectRetiredRuntimeSecretReferences).
// The caller must hold neither tr.mu nor the project's gate.
func (tr *TestRunner) retireRuntimeOverrideSecretsFenced(projectID string, candidates map[string]struct{}, resourceType, resourceID string, auditActor testCreationActor, trigger string, keep map[string]struct{}) {
	if tr == nil || len(candidates) == 0 {
		return
	}
	deadline := time.Now().Add(runtimeOverrideSecretRetirementGateWait)
	for {
		release, acquired := tr.projectDeletionGates.tryAcquireExclusive(projectID)
		if acquired {
			defer release()
			tr.retireRuntimeOverrideSecrets(projectID, candidates, resourceType, resourceID, auditActor, trigger, keep)
			return
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	names := make([]string, 0, len(candidates))
	for name := range candidates {
		if _, kept := keep[name]; kept || !strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	if resourceType == "scenario" || (resourceType == "test" && tr.runnerExecutionSlot() != 0) {
		tr.deferRuntimeOverrideSecretRetirementForResource(projectID, names, resourceType, resourceID, auditActor)
		return
	}
	slog.Warn("governed runtime credential retirement skipped while the project stayed busy; the values are kept", "resource_type", resourceType, "resource_id", resourceID)
}

// retiredRuntimeSecretRetention is how long a retired name is remembered. A
// stale compile lasts until the leader next reloads its scenario cache, far
// shorter than this; a new leader reloads the cache before it creates runs.
const retiredRuntimeSecretRetention = time.Hour

// retiredRuntimeSecretLog is the set of governed runtime credentials this
// controller retired within retiredRuntimeSecretRetention, by project.
type retiredRuntimeSecretLog struct {
	mu        sync.Mutex
	byProject map[string]map[string]time.Time
}

func (l *retiredRuntimeSecretLog) record(projectID, name string, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	projectID = normalizeProjectID(projectID)
	if l.byProject == nil {
		l.byProject = map[string]map[string]time.Time{}
	}
	if l.byProject[projectID] == nil {
		l.byProject[projectID] = map[string]time.Time{}
	}
	l.byProject[projectID][name] = at
}

// retired returns the names of referenced that were retired in projectID
// within the retention window, pruning older entries.
func (l *retiredRuntimeSecretLog) retired(projectID string, referenced map[string]struct{}, now time.Time) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	projectID = normalizeProjectID(projectID)
	names := l.byProject[projectID]
	var hits []string
	for name, at := range names {
		if now.Sub(at) > retiredRuntimeSecretRetention {
			delete(names, name)
			continue
		}
		if _, ok := referenced[name]; ok {
			hits = append(hits, name)
		}
	}
	if len(names) == 0 {
		delete(l.byProject, projectID)
	}
	sort.Strings(hits)
	return hits
}

// rejectRetiredRuntimeSecretReferences refuses a run that references a
// governed runtime credential this controller retired after the run's
// scenario was read (the leader's cache can still hold the previous version
// of a scenario another replica changed). The caller holds the project's
// mutation gate shared, so no retirement runs between this check and the
// run's durable insert. A name an operator created again since is accepted.
// The error is a stale build, so creation recompiles from the current
// scenario.
func (tr *TestRunner) rejectRetiredRuntimeSecretReferences(test *ManagedTest) error {
	if tr == nil || test == nil {
		return nil
	}
	hits := tr.retiredRuntimeSecrets.retired(test.ProjectID, managedTestRuntimeSecretNames(test), time.Now())
	if len(hits) == 0 {
		return nil
	}
	store := tr.projectSecretStore
	if store == nil {
		return fmt.Errorf("%w: runtime credentials %s were retired after this run was compiled", errManagedTestBuildFenceStale, strings.Join(hits, ", "))
	}
	ctx, cancel := context.WithTimeout(context.Background(), runtimeOverrideSecretProviderTimeout)
	defer cancel()
	for _, name := range hits {
		_, _, err := store.Get(ctx, normalizeProjectID(test.ProjectID), name)
		if errors.Is(err, secretstore.ErrNotFound) {
			return fmt.Errorf("%w: runtime credential %s was retired by a scenario change after this run was compiled", errManagedTestBuildFenceStale, name)
		}
		if err != nil {
			return fmt.Errorf("check runtime credential %s: %w", name, err)
		}
	}
	return nil
}

// runtimeOverrideSecretRetirementGrace is how long a deferred retirement
// waits before the leader checks the names, so a run the leader was creating
// from the previous scenario version when the change committed has stored its
// reference by then.
const runtimeOverrideSecretRetirementGrace = runtimeOverrideSecretRecoveryRetry

// deferRuntimeOverrideSecretRetirement journals names for the execution
// leader's recovery sweep to retire after the grace period
// (reconcileRuntimeOverrideSecretAttempt). If the journal cannot be written
// the names are kept: a leaked value is safe, a retired one a run still
// needs is not.
func (tr *TestRunner) deferRuntimeOverrideSecretRetirement(projectID string, names []string, scenarioID string, auditActor testCreationActor) {
	tr.deferRuntimeOverrideSecretRetirementForResource(projectID, names, "scenario", scenarioID, auditActor)
}

func (tr *TestRunner) deferRuntimeOverrideSecretRetirementForResource(projectID string, names []string, resourceType, resourceID string, auditActor testCreationActor) {
	if tr.secretAttemptStore == nil {
		slog.Warn("governed runtime credential retirement skipped without a recovery journal", "resource_type", resourceType, "resource_id", resourceID)
		return
	}
	auditActor = normalizeTestCreationActor(auditActor)
	now := time.Now().UTC()
	id := uuid.NewString()
	actor := "runtime-retirement:" + id
	if resourceType == "test" {
		actor = "runtime-test-retirement:" + id
	}
	record := &storage.RuntimeSecretProvisioningAttempt{
		ID: id, ProjectID: normalizeProjectID(projectID), ResourceType: "scenario_retirement",
		TestID: "retire:" + id, RefKey: strings.TrimSpace(resourceID), Actor: actor,
		AuditActorType: auditActor.Type, AuditActorSubject: auditActor.Subject, AuditActorDisplayName: auditActor.DisplayName,
		SecretNames:    append([]string(nil), names...),
		LeaseExpiresAt: now.Add(runtimeOverrideSecretRetirementGrace), CreatedAt: now,
	}
	if created, err := tr.secretAttemptStore.CreateRuntimeSecretProvisioningAttempt(record); err != nil || !created {
		slog.Warn("governed runtime credential retirement could not be handed to slot 0; the values are kept", "resource_type", resourceType, "resource_id", resourceID, "error", err)
	}
}

// retireRuntimeOverrideSecretNames is retireRuntimeOverrideSecrets on this
// replica, for the sorted reserved names.
func (tr *TestRunner) retireRuntimeOverrideSecretNames(projectID string, names []string, resourceType, resourceID string, auditActor testCreationActor, trigger string, keep map[string]struct{}) {
	store := tr.projectSecretStore
	rollback, ok := store.(secretstore.CreatedValueRollbackStore)
	if !ok {
		return
	}
	excludeScenarioID := ""
	if resourceType == "scenario" {
		excludeScenarioID = resourceID
	}
	referenced, err := tr.runtimeSecretNamesStillReferenced(projectID, excludeScenarioID, keep, names)
	if err != nil {
		slog.Warn("governed runtime credential retirement deferred", "resource_type", resourceType, "resource_id", resourceID, "error", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), runtimeOverrideSecretProviderTimeout)
	defer cancel()
	// retired keeps each removed value until the references are read again:
	// a scenario copy committed on another replica between the scan above and
	// the delete still references it, and is given the value back below.
	type retiredValue struct{ value, createdBy string }
	retired := map[string]retiredValue{}
	defer func() {
		for name := range retired {
			retired[name] = retiredValue{}
			delete(retired, name)
		}
	}()
	for _, name := range names {
		if _, inUse := referenced[name]; inUse {
			continue
		}
		value, metadata, err := store.Get(ctx, projectID, name)
		if errors.Is(err, secretstore.ErrNotFound) {
			continue
		}
		status, outcome := "success", "retired"
		if err != nil {
			status, outcome = "failure", "provider_error"
		} else if !internalRuntimeSecretRollbackOwner(metadata.CreatedBy) {
			// Not created by runtime provisioning (for example replaced through
			// the project credentials list): an operator owns it now.
			status, outcome = "success", "ownership_not_held"
		} else if removed, rollbackErr := rollback.RollbackCreated(ctx, projectID, name, metadata.CreatedBy); rollbackErr != nil {
			status, outcome = "failure", "provider_error"
		} else if !removed {
			status, outcome = "success", "ownership_not_held"
		}
		if status == "failure" {
			slog.Warn("governed runtime credential retirement failed", "secret", name, "resource_type", resourceType, "resource_id", resourceID)
		}
		if outcome == "retired" {
			retired[name] = retiredValue{value: value, createdBy: metadata.CreatedBy}
		}
		tr.auditRuntimeOverrideSecretRetirement(projectID, name, resourceType, resourceID, auditActor, status, outcome, trigger)
	}
	if len(retired) == 0 {
		return
	}
	// Read the references again after the deletes. A copy that committed
	// before this read is seen and its value restored; one that commits
	// after it finds the value gone when it verifies its references
	// (verifyScenarioCopyRuntimeSecrets) and is refused for a retry.
	retiredNames := make([]string, 0, len(retired))
	for name := range retired {
		retiredNames = append(retiredNames, name)
	}
	sort.Strings(retiredNames)
	again, err := tr.runtimeSecretNamesStillReferenced(projectID, excludeScenarioID, keep, retiredNames)
	for _, name := range retiredNames {
		if err == nil {
			if _, inUse := again[name]; !inUse {
				tr.retiredRuntimeSecrets.record(projectID, name, time.Now())
				continue
			}
		}
		// A failed read keeps every value: a leaked value is safe, a
		// retired one a scenario needs is not.
		entry := retired[name]
		status, outcome := "success", "restored"
		if _, createErr := store.Create(ctx, projectID, name, entry.value, entry.createdBy); createErr != nil {
			status, outcome = "failure", "restore_failed"
			tr.retiredRuntimeSecrets.record(projectID, name, time.Now())
			slog.Warn("governed runtime credential still referenced after retirement could not be restored", "secret", name, "resource_type", resourceType, "resource_id", resourceID)
		}
		tr.auditRuntimeOverrideSecretRetirement(projectID, name, resourceType, resourceID, auditActor, status, outcome, trigger)
	}
}

func (tr *TestRunner) auditRuntimeOverrideSecretRetirement(projectID, name, resourceType, resourceID string, actor testCreationActor, status, outcome, trigger string) {
	auditStore := tr.scenarioStore
	if auditStore == nil {
		return
	}
	details := map[string]any{
		"outcome":       outcome,
		"trigger":       strings.TrimSpace(trigger),
		"provider":      secretStoreProvider(tr.projectSecretStore),
		"resource_type": strings.TrimSpace(resourceType),
		"resource_id":   strings.TrimSpace(resourceID),
	}
	switch strings.TrimSpace(resourceType) {
	case "test":
		details["test_id"] = strings.TrimSpace(resourceID)
	case "scenario":
		details["scenario_id"] = strings.TrimSpace(resourceID)
	}
	actor = normalizeTestCreationActor(actor)
	if err := auditStore.SaveAuditEvent(&storage.AuditEvent{
		ID:               uuid.New().String(),
		Action:           "project_secret.runtime_override.retire",
		ActorType:        actor.Type,
		ActorSubject:     actor.Subject,
		ActorDisplayName: actor.DisplayName,
		ProjectID:        normalizeProjectID(projectID),
		ResourceType:     "project_secret",
		ResourceID:       strings.TrimSpace(name),
		Status:           status,
		Details:          details,
		CreatedAt:        time.Now().UTC(),
	}); err != nil {
		slog.Warn("audit governed runtime credential retirement failed", "secret", name, "error", err)
	}
}

// errScenarioCopyCredentialRetired refuses a scenario copy whose restored
// credential references point at a value retired while it was being saved
// (the source's credential was changed or deleted on another controller).
// It is a concurrent change: the copy is removed and a retry reads the
// source as it is now.
var errScenarioCopyCredentialRetired = fmt.Errorf("%w: a credential of the source scenario was changed while it was being copied; reload the source and copy it again", errScenarioConcurrentChange)

// scenarioCopyRuntimeSecretNames returns the controller-reserved names a
// scenario copy holds, other than the ones its own save provisioned
// (provisioned), and the governed store that keeps their values, or a nil
// store when nothing can be retired under the copy.
func (tr *TestRunner) scenarioCopyRuntimeSecretNames(provisioned map[string]string, rows ...any) (secretstore.Store, []string) {
	store := tr.projectSecretStore
	if store == nil || !secretstore.SupportsCreatedValueRollback(store) {
		// Without retirement nothing is deleted under a copy.
		return nil, nil
	}
	names := map[string]struct{}{}
	if err := reservedRuntimeSecretNamesIn(names, rows...); err != nil {
		return nil, nil
	}
	held := make([]string, 0, len(names))
	for name := range names {
		if _, own := provisioned[name]; !own {
			held = append(held, name)
		}
	}
	sort.Strings(held)
	return store, held
}

// resolvingScenarioCopyRuntimeSecrets returns the reserved names a scenario
// copy restored from its source (every reserved name it holds other than the
// ones it provisions) that the governed store has a value for before the
// copy commits. A reference the source already held with no value (a
// repaired legacy placeholder, a value an operator deleted) is not one: the
// copy keeps it, as the source does. A provider error counts as resolving,
// so the check after the commit decides. The caller must not hold tr.mu.
func (tr *TestRunner) resolvingScenarioCopyRuntimeSecrets(projectID string, provisioned map[string]string, rows ...any) map[string]struct{} {
	store, names := tr.scenarioCopyRuntimeSecretNames(provisioned, rows...)
	if store == nil || len(names) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), runtimeOverrideSecretProviderTimeout)
	defer cancel()
	resolved := map[string]struct{}{}
	for _, name := range names {
		if _, _, err := store.Get(ctx, normalizeProjectID(projectID), name); !errors.Is(err, secretstore.ErrNotFound) {
			resolved[name] = struct{}{}
		}
	}
	return resolved
}

// missingScenarioCopyRuntimeSecrets returns the controller-reserved names a
// committed scenario copy holds, other than the ones its own save provisioned
// (provisioned), that the governed store no longer has and that were retired
// while the copy was saved: the value resolved before the commit
// (resolvedBefore), or the source no longer holds the reference
// (sourceHolds reports false: its credential was replaced or the source
// deleted between the copy's read of it and that check). A reference the
// source still holds with no value is kept, as the source keeps it. A
// provider error is not a missing value. The caller must not hold tr.mu.
func (tr *TestRunner) missingScenarioCopyRuntimeSecrets(projectID string, provisioned map[string]string, resolvedBefore map[string]struct{}, sourceHolds func() (map[string]struct{}, error), rows ...any) []string {
	store, names := tr.scenarioCopyRuntimeSecretNames(provisioned, rows...)
	if store == nil || len(names) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), runtimeOverrideSecretProviderTimeout)
	defer cancel()
	var missing []string
	var held map[string]struct{}
	heldRead := false
	for _, name := range names {
		if _, _, err := store.Get(ctx, normalizeProjectID(projectID), name); !errors.Is(err, secretstore.ErrNotFound) {
			continue
		}
		if _, resolved := resolvedBefore[name]; !resolved {
			if !heldRead {
				heldRead = true
				var err error
				if held, err = sourceHolds(); err != nil {
					// Unknown: the source cannot vouch for the reference.
					held = nil
				}
			}
			if _, still := held[name]; still {
				continue
			}
		}
		missing = append(missing, name)
	}
	return missing
}
