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

	"github.com/jasonczech/apexload/pkg/credential"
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

// boundValueRepeatingSecretValue refuses a bound value that is the secret's
// own value (whitespace around the value aside). Bound values are listed in
// clear and written unmasked to run evidence, so a copy there would expose
// the value. Requests that write the value check it: create, and rotate
// against the bound values it sends or keeps. The editor-only bound values
// update never compares: editors cannot read the value, and a refusal there
// would tell them what it is.
func boundValueRepeatingSecretValue(value string, bound []secretstore.BoundValue) error {
	trimmed := []byte(strings.TrimSpace(value))
	for _, entry := range bound {
		if subtle.ConstantTimeCompare([]byte(entry.Value), trimmed) == 1 {
			return fmt.Errorf("bound value %q is the same as the secret value; bound values are shown in clear, so they cannot repeat it", entry.Name)
		}
	}
	return nil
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

// rotationBoundValuesBefore is what a rotation read of the bound values
// stored with the secret: known is false when the read failed.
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

// boundValuesBeforeRotation reads, from the value-free listing, the bound
// values stored with the secret a rotation is about to write: a rotation that
// keeps them checks its new value against them, and one that replaces them
// names what it changed in its audit details. A secret that is not listed
// has none.
func boundValuesBeforeRotation(ctx context.Context, store secretstore.Store, scopeID, name string) rotationBoundValuesBefore {
	if store == nil {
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
	return rotationBoundValuesBefore{known: true}
}

// rotationKeptBoundValuesIssue checks the new value of a rotation that keeps
// the stored bound values against them. It returns the status and message to
// refuse with, or 0 to go ahead. A failed read refuses (fail closed): the
// listing reads the same database the write needs.
func rotationKeptBoundValuesIssue(value string, bound *[]secretstore.BoundValue, before rotationBoundValuesBefore, unavailable string) (int, string) {
	if bound != nil {
		// validateRotationBoundValues checked the bound values it sends.
		return 0, ""
	}
	if !before.known {
		return http.StatusServiceUnavailable, unavailable
	}
	if err := boundValueRepeatingSecretValue(value, before.values); err != nil {
		return http.StatusBadRequest, err.Error()
	}
	return 0, ""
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

// normalizeSecretStatusName accepts a secret name or a bound value key
// (NAME:field), the names a replay preflight lists as required. A bound value
// key is returned canonical: NAME as the store names it, field lower-case.
func normalizeSecretStatusName(raw string) (string, error) {
	if strings.Contains(raw, credential.BoundValueSeparator) {
		name, field, bound, err := engine.ParseSecretReferenceKey(raw)
		if err != nil || !bound {
			return "", errors.New("secret status name must be a secret name or NAME:field for one of its bound values")
		}
		return engine.SecretBoundValueKey(name, field), nil
	}
	return normalizeProjectSecretName(raw)
}

// secretStatusBaseNames lists the secret names to read for a status request:
// each requested name, and the secret of each requested bound value key.
func secretStatusBaseNames(names []string) []string {
	seen := make(map[string]struct{}, len(names))
	result := make([]string, 0, len(names))
	for _, name := range names {
		base, _, _ := strings.Cut(name, credential.BoundValueSeparator)
		if _, exists := seen[base]; exists {
			continue
		}
		seen[base] = struct{}{}
		result = append(result, base)
	}
	return result
}

// boundValueStatus answers a bound value key from its secret's status: the
// key is configured only when the secret is and the row that answered holds
// the field.
func boundValueStatus(key string, base projectSecretStatus) projectSecretStatus {
	_, field, _ := strings.Cut(key, credential.BoundValueSeparator)
	status := projectSecretStatus{Name: key}
	if base.Configured && (secretstore.Metadata{BoundValues: base.BoundValues}).HasBoundValue(field) {
		status.Configured = true
		status.Provider, status.Writable, status.SourceScope = base.Provider, base.Writable, base.SourceScope
	}
	return status
}

// requestedSecretStatuses returns one status per requested name, in request
// order, answering bound value keys from their secret's status.
func requestedSecretStatuses(requested []string, statuses []projectSecretStatus) []projectSecretStatus {
	byName := make(map[string]projectSecretStatus, len(statuses))
	for _, status := range statuses {
		byName[status.Name] = status
	}
	result := make([]projectSecretStatus, 0, len(requested))
	for _, name := range requested {
		base, _, bound := strings.Cut(name, credential.BoundValueSeparator)
		if bound {
			result = append(result, boundValueStatus(name, byName[base]))
			continue
		}
		if status, ok := byName[name]; ok {
			result = append(result, status)
		} else {
			result = append(result, projectSecretStatus{Name: name})
		}
	}
	return result
}

// requestedApplicationSecretStatuses is requestedSecretStatuses for the
// application status shape.
func requestedApplicationSecretStatuses(requested []string, statuses []map[string]any) []map[string]any {
	byName := make(map[string]map[string]any, len(statuses))
	for _, status := range statuses {
		if name, _ := status["name"].(string); name != "" {
			byName[name] = status
		}
	}
	result := make([]map[string]any, 0, len(requested))
	for _, name := range requested {
		base, _, bound := strings.Cut(name, credential.BoundValueSeparator)
		if !bound {
			if status, ok := byName[name]; ok {
				result = append(result, status)
			} else {
				result = append(result, map[string]any{"name": name, "configured": false})
			}
			continue
		}
		source := byName[base]
		baseStatus := projectSecretStatus{Name: base}
		baseStatus.Configured, _ = source["configured"].(bool)
		baseStatus.Provider, _ = source["provider"].(string)
		baseStatus.Writable, _ = source["writable"].(bool)
		baseStatus.SourceScope, _ = source["source_scope"].(string)
		baseStatus.BoundValues, _ = source["bound_values"].([]secretstore.BoundValue)
		status := boundValueStatus(name, baseStatus)
		entry := map[string]any{"name": status.Name, "configured": status.Configured}
		if status.Configured {
			entry["provider"], entry["writable"], entry["source_scope"] = status.Provider, status.Writable, status.SourceScope
		}
		result = append(result, entry)
	}
	return result
}
