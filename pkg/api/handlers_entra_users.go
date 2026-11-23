package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

type entraUserWriteStore interface {
	OnboardEntraUser(context.Context, storage.EntraUserMutation) error
	LinkEntraUser(context.Context, storage.EntraUserMutation) error
	MutateEntraDirectBindings(context.Context, storage.EntraUserMutation) ([]storage.DirectoryRoleGrant, error)
}

func (s *Server) onboardEntraUser(w http.ResponseWriter, r *http.Request, settings AuthSettings, generation int64, req AuthUserOnboardRequest) {
	store, ok := s.store.(entraUserWriteStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "Entra onboarding is unavailable")
		return
	}
	oid := canonicalEntraGUID(req.EntraObjectID)
	if oid == "" || req.Subject != "" || len(req.Bindings) == 0 || len(req.Bindings) > maxDirectoryGrantOperations {
		writeError(w, http.StatusBadRequest, "Entra onboarding requires an object ID and 1 to 100 initial grants")
		return
	}
	inputs := make([]directoryGrantRequest, len(req.Bindings))
	for i, b := range req.Bindings {
		inputs[i] = directoryGrantRequest(b)
	}
	grants, ok := normalizeDirectoryGrants(w, inputs)
	if !ok {
		return
	}
	now := time.Now().UTC()
	user := &storage.User{ID: uuid.NewString(), Email: strings.TrimSpace(req.Email), DisplayName: strings.TrimSpace(req.DisplayName), Active: req.Active == nil || *req.Active}
	if !user.Active {
		user.DisabledAt = &now
	}
	err := store.OnboardEntraUser(r.Context(), storage.EntraUserMutation{Directory: entraDirectory(settings, generation), Actor: s.directoryActor(r, settings, now),
		User: user, ObjectID: oid, Restore: req.RestoreOffboarded, Add: grants, Now: now,
		Event: directoryAuditEvent(r, "auth.user.onboard", "user", user.ID, now)})
	if err != nil {
		writeDirectoryMutationError(w, err)
		return
	}
	user, err = s.store.GetUser(user.ID)
	if err != nil {
		writeDirectoryMutationError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, user)
}

func (s *Server) handleLinkEntraUser(w http.ResponseWriter, r *http.Request) {
	settings, directory, ok := s.requireEntraDirectory(w, r)
	if !ok {
		return
	}
	if !s.currentRequestCanManageUserLifecycle(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	store, ok := s.store.(entraUserWriteStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "Entra migration is unavailable")
		return
	}
	var req struct {
		ExpectedSubject string `json:"expected_subject"`
		EntraObjectID   string `json:"entra_object_id"`
	}
	if !decodeEntraMutationJSON(w, r, &req) {
		return
	}
	oid := canonicalEntraGUID(req.EntraObjectID)
	if oid == "" || strings.TrimSpace(req.ExpectedSubject) == "" {
		writeError(w, http.StatusBadRequest, "expected subject and Entra object ID are required")
		return
	}
	id := r.PathValue("id")
	now := time.Now().UTC()
	err := store.LinkEntraUser(r.Context(), storage.EntraUserMutation{Directory: directory, Actor: s.directoryActor(r, settings, now),
		User: &storage.User{ID: id}, ObjectID: oid, ExpectedSubject: req.ExpectedSubject, Now: now,
		Event: directoryAuditEvent(r, "auth.user.identity_relinked", "user", id, now)})
	if err != nil {
		writeDirectoryMutationError(w, err)
		return
	}
	user, err := s.store.GetUser(id)
	if err != nil {
		writeDirectoryMutationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) handleBatchEntraUserBindings(w http.ResponseWriter, r *http.Request) {
	settings, directory, ok := s.requireEntraDirectory(w, r)
	if !ok {
		return
	}
	if !currentUserCanManageUserBindings(r, s.store) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	store, ok := s.store.(entraUserWriteStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "batch binding changes are unavailable")
		return
	}
	var req directoryMappingPatch
	if !decodeEntraMutationJSON(w, r, &req) {
		return
	}
	count := len(req.Add) + len(req.Remove)
	if count == 0 || count > maxDirectoryGrantOperations || req.DisplayName != nil || req.Description != nil {
		writeError(w, http.StatusBadRequest, "batch requires 1 to 100 binding operations")
		return
	}
	add, ok := normalizeDirectoryGrants(w, req.Add)
	if !ok {
		return
	}
	out, err := s.mutateEntraDirectBindings(r, store, settings, directory, r.PathValue("id"), add, req.Remove)
	if err != nil {
		writeDirectoryMutationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": out})
}

func (s *Server) mutateEntraDirectBindings(r *http.Request, store entraUserWriteStore, settings AuthSettings, directory storage.EntraDirectory, id string, add []storage.DirectoryRoleGrant, remove []string) ([]storage.DirectoryRoleGrant, error) {
	now := time.Now().UTC()
	return store.MutateEntraDirectBindings(r.Context(), storage.EntraUserMutation{Directory: directory, Actor: s.directoryActor(r, settings, now),
		User: &storage.User{ID: id}, Add: add, Remove: remove, Now: now, Event: directoryAuditEvent(r, "auth.user.bindings.batch", "user", id, now)})
}

func isReservedEntraSubject(subject string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(subject)), "entra:")
}
