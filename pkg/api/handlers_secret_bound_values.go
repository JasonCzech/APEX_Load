package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
)

// updateSecretBoundValuesRequest replaces a secret's plain bound values
// without touching its value. Bound values are read by scripts as
// {{secret.NAME:field}}.
type updateSecretBoundValuesRequest struct {
	// BoundValues is required: [] clears them, so a misspelled field never
	// silently clears every bound value.
	BoundValues                 *[]secretstore.BoundValue `json:"bound_values"`
	ExpectedBoundValuesRevision string                    `json:"expected_bound_values_revision"`
	ExpectedUsageRevision       string                    `json:"expected_usage_revision,omitempty"`
	AcknowledgeSharedUsage      bool                      `json:"acknowledge_shared_usage,omitempty"`
}

var (
	errBoundValuesRevisionRequired = errors.New("changing bound values requires a current bound values revision")
	errBoundValuesRequired         = errors.New("bound_values is required; send [] to clear them")
	errApplicationSecretNotStored  = errors.New("application secret not found; override it in the application first")
)

// errReservedSecretBoundValues refuses bound values on the controller-owned
// runtime-credential namespace.
var errReservedSecretBoundValues = fmt.Errorf("secrets under the reserved %s prefix cannot carry bound values", runtimeOverrideSecretPrefix)

// canonicalSecretBoundValues validates bound values for the canonical secret
// name.
func canonicalSecretBoundValues(name string, values []secretstore.BoundValue) ([]secretstore.BoundValue, error) {
	if len(values) > 0 && strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
		return nil, errReservedSecretBoundValues
	}
	return secretstore.CanonicalBoundValues(name, values)
}

func supportsSecretBoundValues(store secretstore.Store) bool {
	return store != nil && secretstore.SupportsBoundValues(store)
}

// boundValuesWriteStatus maps bound values write errors to a status and the
// message the caller sees.
func boundValuesWriteStatus(err error) (int, string, bool) {
	switch {
	case errors.Is(err, secretstore.ErrBoundValuesConflictAfterRotation):
		return http.StatusConflict, secretstore.ErrBoundValuesConflictAfterRotation.Error(), true
	case errors.Is(err, secretstore.ErrBoundValuesConflict):
		return http.StatusConflict, secretstore.ErrBoundValuesConflict.Error(), true
	case errors.Is(err, secretstore.ErrBoundValuesUnsupported):
		return http.StatusConflict, secretstore.ErrBoundValuesUnsupported.Error(), true
	}
	return 0, "", false
}

// boundValueChanges lists the bound value NAMES a change adds, removes and
// changes, for the audit trail. Values are never recorded.
func boundValueChanges(before, after []secretstore.BoundValue) map[string]any {
	previous := make(map[string]string, len(before))
	for _, item := range before {
		previous[item.Name] = item.Value
	}
	added, changed := []string{}, []string{}
	for _, item := range after {
		value, existed := previous[item.Name]
		switch {
		case !existed:
			added = append(added, item.Name)
		case value != item.Value:
			changed = append(changed, item.Name)
		}
		delete(previous, item.Name)
	}
	removed := make([]string, 0, len(previous))
	for name := range previous {
		removed = append(removed, name)
	}
	sort.Strings(removed)
	return map[string]any{
		"bound_values_added":   added,
		"bound_values_removed": removed,
		"bound_values_changed": changed,
	}
}

// createProjectSecretWithBoundValuesReconciliation is
// createProjectSecretWithReconciliation for a secret that may carry bound
// values. An ambiguous provider error is reported as created only when both
// the value and the bound values match what was requested.
func createProjectSecretWithBoundValuesReconciliation(ctx context.Context, store secretstore.Store, projectID, name, value string, bound []secretstore.BoundValue, actor string) (secretstore.Metadata, string, error) {
	mutationCtx, cancel := engine.WithSecretResolutionBudget(ctx)
	defer cancel()
	var metadata secretstore.Metadata
	var err error
	if len(bound) > 0 {
		writer, ok := store.(secretstore.BoundValuesStore)
		if !ok || !secretstore.SupportsBoundValues(store) {
			return secretstore.Metadata{}, projectSecretErrorReason(secretstore.ErrBoundValuesUnsupported), secretstore.ErrBoundValuesUnsupported
		}
		metadata, err = writer.CreateWithBoundValues(mutationCtx, projectID, name, value, bound, actor)
	} else {
		metadata, err = store.Create(mutationCtx, projectID, name, value, actor)
	}
	if err == nil {
		return metadata, "created", nil
	}
	if projectSecretErrorReason(err) != "provider_error" {
		return secretstore.Metadata{}, projectSecretErrorReason(err), err
	}
	observedValue, observedMetadata, probeErr := store.Get(mutationCtx, projectID, name)
	if probeErr == nil && strings.TrimSpace(observedMetadata.CreatedBy) == strings.TrimSpace(actor) &&
		subtle.ConstantTimeCompare([]byte(observedValue), []byte(value)) == 1 &&
		boundValuesMatch(observedMetadata, bound) {
		return observedMetadata, "created_reconciled", nil
	}
	if probeErr != nil && !errors.Is(probeErr, secretstore.ErrNotFound) {
		return secretstore.Metadata{}, "provider_error_commit_ambiguous", err
	}
	return secretstore.Metadata{}, "provider_error", err
}

// replaceProjectSecretWithBoundValuesReconciliation is
// replaceProjectSecretWithReconciliation that, when bound is non-nil, also
// replaces the bound values in the same write.
func replaceProjectSecretWithBoundValuesReconciliation(ctx context.Context, store secretstore.Store, projectID, name, value string, bound *[]secretstore.BoundValue, expectedRevision, actor string) (secretstore.Metadata, string, error) {
	mutationCtx, cancel := engine.WithSecretResolutionBudget(ctx)
	defer cancel()
	attemptStarted := time.Now().UTC().Truncate(time.Microsecond)
	var metadata secretstore.Metadata
	var err error
	if bound != nil {
		writer, ok := store.(secretstore.BoundValuesStore)
		if !ok || !secretstore.SupportsBoundValues(store) {
			return secretstore.Metadata{}, projectSecretErrorReason(secretstore.ErrBoundValuesUnsupported), secretstore.ErrBoundValuesUnsupported
		}
		metadata, err = writer.ReplaceWithBoundValues(mutationCtx, projectID, name, value, *bound, expectedRevision, actor)
	} else {
		metadata, err = store.Replace(mutationCtx, projectID, name, value, actor)
	}
	if err == nil {
		return metadata, "rotated", nil
	}
	if projectSecretErrorReason(err) != "provider_error" {
		return secretstore.Metadata{}, projectSecretErrorReason(err), err
	}
	observedValue, observedMetadata, probeErr := store.Get(mutationCtx, projectID, name)
	if probeErr == nil && projectSecretRotationMetadataCommitted(observedMetadata, projectID, name, actor, attemptStarted) &&
		subtle.ConstantTimeCompare([]byte(observedValue), []byte(value)) == 1 &&
		(bound == nil || boundValuesMatch(observedMetadata, *bound)) {
		return observedMetadata, "rotated_reconciled", nil
	}
	return secretstore.Metadata{}, "provider_error_commit_ambiguous", err
}

// rotationBoundValuesBefore is what a rotation read of the bound values it is
// about to replace: known is false when the read failed.
type rotationBoundValuesBefore struct {
	values []secretstore.BoundValue
	known  bool
}

// rotationBoundValueChanges returns the audit details of a rotation that
// replaced bound values: their names added, removed and changed, or a marker
// that the previous names could not be read.
func rotationBoundValueChanges(before rotationBoundValuesBefore, bound *[]secretstore.BoundValue, after secretstore.Metadata) map[string]any {
	if bound == nil {
		return nil
	}
	if !before.known {
		return map[string]any{"bound_values_diff": "unavailable"}
	}
	return boundValueChanges(before.values, after.BoundValues)
}

// boundValuesBeforeRotation reads, from the value-free listing, the stored
// bound values a rotation is about to replace, for its audit details. Nothing
// is read when the rotation keeps them.
func boundValuesBeforeRotation(ctx context.Context, store secretstore.Store, scopeID, name string, bound *[]secretstore.BoundValue) rotationBoundValuesBefore {
	if bound == nil || store == nil {
		return rotationBoundValuesBefore{}
	}
	ctx, cancel := engine.WithSecretResolutionBudget(ctx)
	defer cancel()
	listed, err := store.List(ctx, scopeID)
	if err != nil {
		return rotationBoundValuesBefore{}
	}
	for _, item := range listed {
		if strings.EqualFold(strings.TrimSpace(item.Name), name) {
			return rotationBoundValuesBefore{values: item.BoundValues, known: true}
		}
	}
	return rotationBoundValuesBefore{}
}

func boundValuesMatch(metadata secretstore.Metadata, bound []secretstore.BoundValue) bool {
	return metadata.BoundValuesRevision == secretstore.BoundValuesRevision(bound) ||
		(metadata.BoundValuesRevision == "" && len(bound) == 0)
}

// decodeBoundValuesUpdate reads and validates an update request for the
// secret named in the path.
func decodeBoundValuesUpdate(w http.ResponseWriter, r *http.Request) (string, updateSecretBoundValuesRequest, []secretstore.BoundValue, bool) {
	name, err := normalizeProjectSecretName(r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return "", updateSecretBoundValuesRequest{}, nil, false
	}
	var req updateSecretBoundValuesRequest
	if !decodeJSONBody(w, r, &req) {
		return "", updateSecretBoundValuesRequest{}, nil, false
	}
	if req.BoundValues == nil {
		writeError(w, http.StatusBadRequest, errBoundValuesRequired.Error())
		return "", updateSecretBoundValuesRequest{}, nil, false
	}
	if strings.TrimSpace(req.ExpectedBoundValuesRevision) == "" {
		writeError(w, http.StatusBadRequest, errBoundValuesRevisionRequired.Error())
		return "", updateSecretBoundValuesRequest{}, nil, false
	}
	// The controller-owned runtime-credential namespace is refused outright,
	// even an empty list: those secrets never carry bound values.
	if strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
		writeError(w, http.StatusBadRequest, errReservedSecretBoundValues.Error())
		return "", updateSecretBoundValuesRequest{}, nil, false
	}
	bound, err := canonicalSecretBoundValues(name, *req.BoundValues)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return "", updateSecretBoundValuesRequest{}, nil, false
	}
	return name, req, bound, true
}

// checkBoundValuesUsage applies rotation's shared-usage rule: a change that
// affects more than one consumer needs a current usage revision and an
// explicit acknowledgement.
func checkBoundValuesUsage(w http.ResponseWriter, usage projectSecretUsage, req updateSecretBoundValuesRequest) bool {
	if strings.TrimSpace(req.ExpectedUsageRevision) != "" && req.ExpectedUsageRevision != usage.UsageRevision {
		writeError(w, http.StatusConflict, "secret consumers changed; refresh usage before changing bound values")
		return false
	}
	if usage.ConsumerCount > 1 {
		if strings.TrimSpace(req.ExpectedUsageRevision) == "" {
			writeError(w, http.StatusConflict, "changing shared bound values requires a current usage revision")
			return false
		}
		if !req.AcknowledgeSharedUsage {
			writeError(w, http.StatusConflict, "changing shared bound values requires acknowledgement of all consuming scripts")
			return false
		}
	}
	return true
}

// setSecretBoundValues reads the stored secret (for the audit diff), then
// writes the new bound values through the provider's compare-and-set.
func setSecretBoundValues(ctx context.Context, store secretstore.Store, scopeID, name string, bound []secretstore.BoundValue, expectedRevision, actor string) (before, after secretstore.Metadata, err error) {
	ctx, cancel := engine.WithSecretResolutionBudget(ctx)
	defer cancel()
	_, before, err = store.Get(ctx, scopeID, name)
	if err != nil {
		return secretstore.Metadata{}, secretstore.Metadata{}, err
	}
	writer, ok := store.(secretstore.BoundValuesStore)
	if !ok || !secretstore.SupportsBoundValues(store) {
		return before, secretstore.Metadata{}, secretstore.ErrBoundValuesUnsupported
	}
	after, err = writer.SetBoundValues(ctx, scopeID, name, bound, expectedRevision, actor)
	return before, after, err
}

func boundValuesSetFailure(err error, notFound string) (int, string) {
	if status, message, ok := boundValuesWriteStatus(err); ok {
		return status, message
	}
	switch {
	case errors.Is(err, secretstore.ErrNotFound):
		return http.StatusNotFound, notFound
	case errors.Is(err, secretstore.ErrReadOnly):
		return http.StatusConflict, "secret is owned by a read-only provider"
	}
	return http.StatusServiceUnavailable, "secret bound values could not be saved"
}

func (s *Server) handleUpdateProjectSecretBoundValues(w http.ResponseWriter, r *http.Request) {
	projectID := normalizeProjectID(r.PathValue("id"))
	if !s.ensureSecretProjectExists(w, projectID) || !s.requireHumanSecretWrite(w, r) {
		return
	}
	name, req, bound, ok := decodeBoundValuesUpdate(w, r)
	if !ok {
		return
	}
	releaseReferenceMutation, fenceErr := s.acquireSecretReferenceMutation(projectID)
	if fenceErr != nil {
		writeError(w, http.StatusServiceUnavailable, "project secret usage fence is unavailable")
		return
	}
	defer releaseReferenceMutation()
	usage, usageErr := s.projectSecretUsage(projectID, name)
	if usageErr != nil {
		writeError(w, http.StatusServiceUnavailable, "project secret usage is unavailable")
		return
	}
	if !checkBoundValuesUsage(w, usage, req) {
		return
	}
	if s.projectSecretStore == nil || !s.projectSecretStore.Writable() {
		writeError(w, http.StatusServiceUnavailable, "no writable project secret provider is configured")
		return
	}
	const action = "project_secret.bound_values.update"
	provider := secretStoreProvider(s.projectSecretStore)
	operationID, auditErr := s.beginProjectSecretOperation(r, action, name, projectID, provider)
	if auditErr != nil {
		writeProjectSecretAuditUnavailable(w)
		return
	}
	mutationCtx, cancelMutation := context.WithTimeout(r.Context(), projectSecretMutationBudget)
	defer cancelMutation()
	before, after, err := setSecretBoundValues(mutationCtx, s.projectSecretStore, projectID, name, bound, req.ExpectedBoundValuesRevision, secretActorSubject(s, r))
	if err != nil {
		if auditErr := s.completeProjectSecretOperation(r, operationID, action, "failed", projectSecretErrorReason(err), name, projectID, provider, projectSecretErrorReason(err), nil); auditErr != nil {
			writeProjectSecretAuditUnavailable(w)
			return
		}
		status, message := boundValuesSetFailure(err, "project secret not found")
		writeError(w, status, message)
		return
	}
	provider = firstNonEmpty(strings.TrimSpace(after.Provider), provider)
	if auditErr := s.completeProjectSecretOperation(r, operationID, action, "success", "updated", name, projectID, provider, "", boundValueChanges(before.BoundValues, after.BoundValues)); auditErr != nil {
		writeError(w, http.StatusServiceUnavailable, "secret bound values were saved but their audit outcome could not be persisted; refresh the secret before retrying")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project_id": projectID,
		"secret":     publicProjectSecretMetadata([]secretstore.Metadata{after})[0],
		"usage":      usage,
	})
}

func (s *Server) handleUpdateApplicationSecretBoundValues(w http.ResponseWriter, r *http.Request) {
	app, ok := s.secretApplication(w, r)
	if !ok || !s.requireHumanSecretWrite(w, r) {
		return
	}
	name, req, bound, ok := decodeBoundValuesUpdate(w, r)
	if !ok {
		return
	}
	unlock, err := s.acquireSecretReferenceMutation(app.ProjectID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "secret usage fence is unavailable")
		return
	}
	defer unlock()
	usage, err := s.applicationSecretUsage(app, name)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "secret usage is unavailable")
		return
	}
	if !checkBoundValuesUsage(w, usage, req) {
		return
	}
	if s.applicationSecretStore == nil || !s.applicationSecretStore.Writable() {
		writeError(w, http.StatusServiceUnavailable, "no writable application secret provider is configured")
		return
	}
	const action = "application_secret.bound_values.update"
	operationID, err := s.beginRequiredAuditOperation(r, action, "application_secret",
		name, app.ProjectID, map[string]any{"application_id": app.ID})
	if err != nil {
		writeProjectSecretAuditUnavailable(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), projectSecretMutationBudget)
	defer cancel()
	// Only a secret stored in this application can be edited here: one the
	// application inherits from its project is edited in the project, or
	// overridden in the application first.
	before, after, err := setSecretBoundValues(ctx, s.applicationSecretStore, storage.ApplicationSecretScopeID(app.ID),
		name, bound, req.ExpectedBoundValuesRevision, secretActorSubject(s, r))
	details := map[string]any{"application_id": app.ID}
	status, outcome := "success", "updated"
	if err != nil {
		status, outcome = "failed", projectSecretErrorReason(err)
	} else {
		details["provider"] = after.Provider
		for key, value := range boundValueChanges(before.BoundValues, after.BoundValues) {
			details[key] = value
		}
	}
	if auditErr := s.completeRequiredAuditOperation(r, operationID, action, status, outcome,
		"application_secret", name, app.ProjectID, details); auditErr != nil {
		writeProjectSecretAuditUnavailable(w)
		return
	}
	if err != nil {
		code, message := boundValuesSetFailure(err, errApplicationSecretNotStored.Error())
		writeError(w, code, message)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"application_id": app.ID, "project_id": app.ProjectID,
		"secret": applicationPublicSecretMetadata([]secretstore.Metadata{after}, app)[0], "usage": usage})
}
