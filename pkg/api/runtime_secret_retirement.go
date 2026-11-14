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
		for _, match := range runtimeOverrideSecretReferencePattern.FindAllSubmatch(raw, -1) {
			if len(match) < 2 {
				continue
			}
			if name, err := engine.NormalizeLogicalSecretName(string(match[1])); err == nil && strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
				names[name] = struct{}{}
			}
		}
	}
	return nil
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
	for _, ref := range scenario.Scripts {
		for name := range heldReservedRuntimeSecretNames(ref.RuntimeSettings) {
			names[name] = struct{}{}
		}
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
	for _, group := range test.Groups {
		for name := range heldReservedRuntimeSecretNames(group.RuntimeSettings) {
			names[name] = struct{}{}
		}
	}
	return names
}

// runtimeSecretNamesStillReferenced returns the reserved names that any
// scenario or run of the project still references. The scenario named by
// excludeScenarioID is read from durable storage instead of the cache, because
// the caller has just committed (or deleted) it; keep adds the references of
// that committed row for runners without durable scenario storage. Any read
// failure is returned so the caller keeps every candidate.
func (tr *TestRunner) runtimeSecretNamesStillReferenced(projectID, excludeScenarioID string, keep map[string]struct{}) (map[string]struct{}, error) {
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
		records, err := testStore.ListTests(projectID, nil)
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
// The caller must not hold tr.mu, and should hold the project's test mutation
// so a run created from the previous version cannot persist its reference
// between the reference scan and the delete.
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
	rollback, ok := store.(secretstore.CreatedValueRollbackStore)
	if !ok {
		return
	}
	excludeScenarioID := ""
	if resourceType == "scenario" {
		excludeScenarioID = resourceID
	}
	referenced, err := tr.runtimeSecretNamesStillReferenced(projectID, excludeScenarioID, keep)
	if err != nil {
		slog.Warn("governed runtime credential retirement deferred", "resource_type", resourceType, "resource_id", resourceID, "error", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), runtimeOverrideSecretProviderTimeout)
	defer cancel()
	for _, name := range names {
		if _, inUse := referenced[name]; inUse {
			continue
		}
		_, metadata, err := store.Get(ctx, projectID, name)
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
