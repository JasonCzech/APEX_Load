package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	maxDirectoryGrantOperations = 100
	maxEntraMutationBodyBytes   = 64 << 10
)

func decodeEntraMutationJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "invalid request body: expected one JSON object")
		return false
	}
	// Check the entire bounded body before decoding. A valid prefix does not
	// make a chunked request that exceeds the limit valid.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEntraMutationBodyBytes))
	var sizeErr *http.MaxBytesError
	if errors.As(err, &sizeErr) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds the configured size limit")
		return false
	}
	object := bytes.TrimSpace(body)
	if err != nil || len(object) == 0 || object[0] != '{' || json.Unmarshal(body, dst) != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: expected one JSON object")
		return false
	}
	return true
}

type directoryGrantRequest struct {
	ScopeType string `json:"scope_type"`
	ScopeID   string `json:"scope_id"`
	Role      string `json:"role"`
}

type directoryMappingRequest struct {
	SourceType  string                  `json:"source_type"`
	ExternalID  string                  `json:"external_id"`
	DisplayName string                  `json:"display_name"`
	Description string                  `json:"description"`
	Grants      []directoryGrantRequest `json:"grants"`
}

type directoryMappingPatch struct {
	DisplayName *string                 `json:"display_name"`
	Description *string                 `json:"description"`
	Add         []directoryGrantRequest `json:"add"`
	Remove      []string                `json:"remove"`
}

type directoryMappingsResponse struct {
	Items      []storage.DirectoryRoleMapping `json:"items"`
	NextCursor string                         `json:"next_cursor,omitempty"`
}

type directoryMappingStore interface {
	GetDirectoryRoleMapping(context.Context, storage.EntraDirectory, string) (storage.DirectoryRoleMapping, error)
	ListDirectoryRoleMappings(context.Context, storage.EntraDirectory, string, int) ([]storage.DirectoryRoleMapping, error)
	MutateDirectoryRoleMapping(context.Context, storage.DirectoryMappingMutation) (storage.DirectoryRoleMapping, error)
}

func (s *Server) requireEntraDirectory(w http.ResponseWriter, r *http.Request) (AuthSettings, storage.EntraDirectory, bool) {
	settings, generation, err := s.authAuthorityForAdmittedRequest(r)
	if err != nil {
		writeAdmittedAuthAuthorityError(w, err)
		return settings, storage.EntraDirectory{}, false
	}
	if !isEntraAuth(settings) {
		writeError(w, http.StatusConflict, "Entra directory is not configured")
		return settings, storage.EntraDirectory{}, false
	}
	return settings, entraDirectory(settings, generation), true
}

// For a human caller, the provider and generation that admitted the request
// govern which directory it may read. Recovery keys are independent of Entra.
func (s *Server) authAuthorityForAdmittedRequest(r *http.Request) (AuthSettings, int64, error) {
	ctx := r.Context()
	settings, generation, err := resolveEntraAuthority(ctx, s.authSettingsForRequest(), s.store)
	if err != nil {
		return settings, 0, err
	}
	if account, _ := AuthenticatedServiceAccountFromContext(ctx); account != nil {
		return settings, generation, nil
	}
	user, _ := AuthenticatedUserFromContext(ctx)
	admittedGeneration, admitted := ctx.Value(entraGenerationContextKey{}).(int64)
	if isEntraAuth(settings) {
		if user == nil || !user.EntraIdentity || admittedGeneration == 0 || admittedGeneration != generation {
			return settings, 0, storage.ErrEntraGenerationChanged
		}
	} else if (admitted && admittedGeneration != generation) || (user != nil && user.EntraIdentity) {
		return settings, 0, storage.ErrEntraGenerationChanged
	}
	return settings, generation, nil
}

func writeAdmittedAuthAuthorityError(w http.ResponseWriter, err error) {
	if errors.Is(err, storage.ErrEntraGenerationChanged) {
		writeError(w, http.StatusConflict, "authentication configuration changed")
		return
	}
	writeError(w, http.StatusServiceUnavailable, "authentication is unavailable")
}

func (s *Server) directoryContext(w http.ResponseWriter, r *http.Request) (directoryMappingStore, AuthSettings, storage.EntraDirectory, bool) {
	settings, directory, ok := s.requireEntraDirectory(w, r)
	if !ok {
		return nil, settings, directory, false
	}
	if !currentUserCanManageUserBindings(r, s.store) {
		writeError(w, http.StatusForbidden, "forbidden")
		return nil, settings, directory, false
	}
	store, supported := s.store.(directoryMappingStore)
	if !supported {
		writeError(w, http.StatusServiceUnavailable, "Entra directory storage unavailable")
	}
	return store, settings, directory, supported
}

func (s *Server) directoryActor(r *http.Request, settings AuthSettings, now time.Time) storage.EntraDirectoryActor {
	if account, ok := AuthenticatedServiceAccountFromContext(r.Context()); ok && account != nil {
		return storage.EntraDirectoryActor{ServiceAccountID: account.ID, KeyHash: hashAPIKey(extractAPIKey(r))}
	}
	user, ok := AuthenticatedUserFromContext(r.Context())
	if !ok || user == nil {
		return storage.EntraDirectoryActor{}
	}
	secret, err := authSessionSecret(settings)
	if err != nil {
		return storage.EntraDirectoryActor{}
	}
	return storage.EntraDirectoryActor{UserID: user.ID, TokenHash: entraTokenHash(readEntraCookie(r, settings, secret, entraSessionCookie, now))}
}

func directoryGrantBinding(grant storage.DirectoryRoleGrant) *storage.UserRoleBinding {
	return &storage.UserRoleBinding{ID: grant.ID, ScopeType: grant.ScopeType, ScopeID: grant.ScopeID, Role: grant.Role}
}

func (s *Server) projectDirectoryMapping(mapping storage.DirectoryRoleMapping, visibility *userVisibilityResolver) (storage.DirectoryRoleMapping, bool) {
	visible := make([]storage.DirectoryRoleGrant, 0, len(mapping.Grants))
	for _, grant := range mapping.Grants {
		if visibility.canManageBinding(directoryGrantBinding(grant)) {
			visible = append(visible, grant)
		}
	}
	mapping.HiddenGrantCount = len(mapping.Grants) - len(visible)
	mapping.Grants = visible
	return mapping, len(visible) > 0 || visibility.canManageUserLifecycle()
}

func (s *Server) handleListEntraDirectoryMappings(w http.ResponseWriter, r *http.Request) {
	store, _, directory, ok := s.directoryContext(w, r)
	if !ok {
		return
	}
	limit := 50
	if input := r.URL.Query().Get("limit"); input != "" {
		value, err := strconv.Atoi(input)
		if err != nil || value < 1 || value > 100 {
			writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
			return
		}
		limit = value
	}
	cursor := strings.TrimSpace(r.URL.Query().Get("cursor"))
	if cursor != "" {
		// Use the canonical (lower-case) form: mapping IDs are stored lower-case
		// and paged with id > cursor, so an upper-case cursor would replay rows.
		if cursor = canonicalEntraGUID(cursor); cursor == "" {
			writeError(w, http.StatusBadRequest, "invalid mapping cursor")
			return
		}
	}
	out := directoryMappingsResponse{Items: make([]storage.DirectoryRoleMapping, 0, limit)}
	visibility := s.newUserVisibilityResolver(r)
	ctx, cancel := context.WithTimeout(r.Context(), defaultCacheWriteTimeout)
	defer cancel()
	for {
		page, err := store.ListDirectoryRoleMappings(ctx, directory, cursor, limit)
		if err != nil {
			writeDirectoryMutationError(w, err)
			return
		}
		for _, mapping := range page {
			projected, ok := s.projectDirectoryMapping(mapping, visibility)
			if !ok {
				continue
			}
			if len(out.Items) == limit {
				out.NextCursor = out.Items[len(out.Items)-1].ID
				writeJSON(w, http.StatusOK, out)
				return
			}
			out.Items = append(out.Items, projected)
		}
		if len(page) < limit {
			writeJSON(w, http.StatusOK, out)
			return
		}
		cursor = page[len(page)-1].ID
	}
}

func (s *Server) handleGetEntraDirectoryMapping(w http.ResponseWriter, r *http.Request) {
	store, _, directory, ok := s.directoryContext(w, r)
	if !ok {
		return
	}
	mapping, err := store.GetDirectoryRoleMapping(r.Context(), directory, r.PathValue("id"))
	if err != nil {
		writeDirectoryMutationError(w, err)
		return
	}
	mapping, visible := s.projectDirectoryMapping(mapping, s.newUserVisibilityResolver(r))
	if !visible {
		writeError(w, http.StatusNotFound, "directory mapping not found")
		return
	}
	writeDirectoryMapping(w, http.StatusOK, mapping)
}

func normalizeDirectoryGrants(w http.ResponseWriter, inputs []directoryGrantRequest) ([]storage.DirectoryRoleGrant, bool) {
	out := make([]storage.DirectoryRoleGrant, 0, len(inputs))
	seen := make(map[[3]string]bool, len(inputs))
	for _, input := range inputs {
		raw := AuthUserBindingRequest{ScopeType: input.ScopeType, ScopeID: input.ScopeID, Role: input.Role}
		binding := normalizeUserBindingRequest("", raw)
		if !isCanonicalRole(binding.Role) || binding.Role == RoleCIRunner ||
			(binding.Role == RoleSystemAdmin && binding.ScopeType != "global") ||
			binding.ScopeType == "" || (binding.ScopeType != "global" && strings.TrimSpace(input.ScopeID) == "") ||
			(binding.ScopeType == "global" && strings.TrimSpace(input.ScopeID) != "") {
			writeError(w, http.StatusBadRequest, "invalid human role or grant scope")
			return nil, false
		}
		key := [3]string{binding.ScopeType, binding.ScopeID, binding.Role}
		if seen[key] {
			writeError(w, http.StatusBadRequest, "duplicate grant")
			return nil, false
		}
		seen[key] = true
		out = append(out, storage.DirectoryRoleGrant{ID: uuid.NewString(), ScopeType: binding.ScopeType, ScopeID: binding.ScopeID, Role: binding.Role})
	}
	return out, true
}

func (s *Server) handleCreateEntraDirectoryMapping(w http.ResponseWriter, r *http.Request) {
	store, settings, directory, ok := s.directoryContext(w, r)
	if !ok {
		return
	}
	var req directoryMappingRequest
	if !decodeEntraMutationJSON(w, r, &req) {
		return
	}
	if len(req.Grants) < 1 || len(req.Grants) > maxDirectoryGrantOperations {
		writeError(w, http.StatusBadRequest, "mapping requires between 1 and 100 grants")
		return
	}
	grants, ok := normalizeDirectoryGrants(w, req.Grants)
	if !ok {
		return
	}
	mapping := storage.DirectoryRoleMapping{ID: uuid.NewString(), SourceType: req.SourceType, Cloud: directory.Cloud,
		TenantID: directory.TenantID, DisplayName: strings.TrimSpace(req.DisplayName), Description: strings.TrimSpace(req.Description), Grants: grants}
	switch req.SourceType {
	case "group":
		mapping.ExternalID = canonicalEntraGUID(req.ExternalID)
	case "app_role":
		mapping.ClientID = directory.ClientID
		mapping.ExternalID = strings.TrimSpace(req.ExternalID)
		if strings.ContainsAny(mapping.ExternalID, " \t\r\n") {
			mapping.ExternalID = ""
		}
	}
	if mapping.ExternalID == "" || len(mapping.ExternalID) > 256 || len(mapping.DisplayName) > 256 || len(mapping.Description) > 4096 {
		writeError(w, http.StatusBadRequest, "invalid directory source or metadata")
		return
	}
	s.saveDirectoryMapping(w, r, store, settings, storage.DirectoryMappingMutation{Directory: directory, Mapping: mapping}, "created", http.StatusCreated)
}

func (s *Server) handlePatchEntraDirectoryMapping(w http.ResponseWriter, r *http.Request) {
	store, settings, directory, ok := s.directoryContext(w, r)
	if !ok {
		return
	}
	if !s.canSeeDirectoryMapping(w, r, store, directory) {
		return
	}
	revision, ok := requireDirectoryRevision(w, r)
	if !ok {
		return
	}
	var req directoryMappingPatch
	if !decodeEntraMutationJSON(w, r, &req) {
		return
	}
	if len(req.Add)+len(req.Remove) > maxDirectoryGrantOperations || (req.DisplayName != nil && len(*req.DisplayName) > 256) ||
		(req.Description != nil && len(*req.Description) > 4096) {
		writeError(w, http.StatusBadRequest, "mapping edit exceeds limits")
		return
	}
	add, ok := normalizeDirectoryGrants(w, req.Add)
	if !ok {
		return
	}
	s.saveDirectoryMapping(w, r, store, settings, storage.DirectoryMappingMutation{Directory: directory,
		Mapping: storage.DirectoryRoleMapping{ID: r.PathValue("id")}, ExpectedRevision: revision,
		Add: add, Remove: req.Remove, DisplayName: req.DisplayName, Description: req.Description}, "updated", http.StatusOK)
}

func (s *Server) handleDeleteEntraDirectoryMapping(w http.ResponseWriter, r *http.Request) {
	store, settings, directory, ok := s.directoryContext(w, r)
	if !ok {
		return
	}
	if !s.canSeeDirectoryMapping(w, r, store, directory) {
		return
	}
	revision, ok := requireDirectoryRevision(w, r)
	if !ok {
		return
	}
	s.saveDirectoryMapping(w, r, store, settings, storage.DirectoryMappingMutation{Directory: directory,
		Mapping: storage.DirectoryRoleMapping{ID: r.PathValue("id")}, ExpectedRevision: revision, Delete: true}, "deleted", http.StatusNoContent)
}

func (s *Server) canSeeDirectoryMapping(w http.ResponseWriter, r *http.Request, store directoryMappingStore, directory storage.EntraDirectory) bool {
	mapping, err := store.GetDirectoryRoleMapping(r.Context(), directory, r.PathValue("id"))
	if err != nil {
		writeDirectoryMutationError(w, err)
		return false
	}
	if _, visible := s.projectDirectoryMapping(mapping, s.newUserVisibilityResolver(r)); !visible {
		writeError(w, http.StatusNotFound, "directory mapping not found")
		return false
	}
	return true
}

func requireDirectoryRevision(w http.ResponseWriter, r *http.Request) (int64, bool) {
	value := strings.TrimSpace(r.Header.Get("If-Match"))
	if value == "" {
		writeError(w, http.StatusPreconditionRequired, "mapping revision is required")
		return 0, false
	}
	revision, err := strconv.ParseInt(strings.Trim(value, "\""), 10, 64)
	if err != nil || revision < 1 || value != strconv.Quote(strconv.FormatInt(revision, 10)) {
		writeError(w, http.StatusBadRequest, "invalid mapping revision")
		return 0, false
	}
	return revision, true
}

func (s *Server) saveDirectoryMapping(w http.ResponseWriter, r *http.Request, store directoryMappingStore, settings AuthSettings, mutation storage.DirectoryMappingMutation, action string, status int) {
	mutation.Now = time.Now().UTC()
	mutation.Actor = s.directoryActor(r, settings, mutation.Now)
	mutation.Event = directoryAuditEvent(r, "auth.directory_mapping."+action, "directory_mapping", mutation.Mapping.ID, mutation.Now)
	mapping, err := store.MutateDirectoryRoleMapping(r.Context(), mutation)
	if err != nil {
		writeDirectoryMutationError(w, err)
		return
	}
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	writeDirectoryMapping(w, status, mapping)
}

func directoryAuditEvent(r *http.Request, action, resourceType, id string, now time.Time) *storage.AuditEvent {
	actorType, subject, displayName := "system", "", ""
	if user, ok := AuthenticatedUserFromContext(r.Context()); ok && user != nil {
		actorType, subject, displayName = "user", user.Subject, user.DisplayName
	}
	if account, ok := AuthenticatedServiceAccountFromContext(r.Context()); ok && account != nil {
		actorType, subject, displayName = "service_account", account.ID, account.Name
	}
	return &storage.AuditEvent{ID: uuid.NewString(), Action: action, ResourceType: resourceType, ResourceID: id,
		ActorType: actorType, ActorSubject: subject, ActorDisplayName: displayName, Status: "success", CreatedAt: now}
}

func writeDirectoryMapping(w http.ResponseWriter, status int, mapping storage.DirectoryRoleMapping) {
	w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(mapping.Revision, 10)))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, mapping)
}

func writeDirectoryMutationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "directory object not found")
	case errors.Is(err, storage.ErrDirectoryForbidden):
		writeError(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, storage.ErrDirectoryRevision):
		writeError(w, http.StatusPreconditionFailed, err.Error())
	case errors.Is(err, storage.ErrDirectoryLastAdmin), errors.Is(err, storage.ErrDirectorySelfAdmin), errors.Is(err, storage.ErrDirectoryConflict),
		errors.Is(err, storage.ErrRoleScopeNotFound), errors.Is(err, storage.ErrEntraGenerationChanged):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusServiceUnavailable, "directory request could not be completed")
	}
}
