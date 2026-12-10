package api

import (
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func reviewL1AStore(t *testing.T) *storage.SQLiteStore {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "l1a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func reviewL1AAuth(t *testing.T, store storage.Store, key string) (*AuthenticatedServiceAccount, *AuthenticatedUser, error) {
	t.Helper()
	r := httptest.NewRequest("GET", "/api/v1/tests", nil)
	r.Header.Set("X-APEXLoad-API-Key", key)
	sa, user, _, err := authenticatedUserFromAPIKey(r, store)
	return sa, user, err
}

// The effective user the API-key path builds from the stored rows must equal
// the one built from the pre-change in-memory (JSON-shaped) grants.
func TestReviewL1AAPIKeyEffectiveAccessMatchesLegacyShape(t *testing.T) {
	store := reviewL1AStore(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := store.SaveProject(&storage.Project{ID: "l1a-p", Name: "p", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	legacy := &storage.ServiceAccount{
		GlobalRoles:     []string{"viewer"},
		ProjectRoles:    map[string][]string{"": {"editor"}, "l1a-p": {"project_admin"}},
		DomainRoles:     map[string][]string{"": {"viewer"}},
		RepositoryRoles: map[string][]string{"   ": {"viewer"}},
		Scopes:          []string{"results:read", "results:read"},
	}
	want := authenticatedUserFromServiceAccount(legacy)
	key := "srk_l1a_effective"
	account := &storage.ServiceAccount{ID: "l1a-eff", Name: "eff", KeyHash: hashAPIKey(key), Active: true,
		GlobalRoles: legacy.GlobalRoles, ProjectRoles: map[string][]string{"": {"editor"}, "l1a-p": {"project_admin"}},
		DomainRoles: map[string][]string{"": {"viewer"}}, RepositoryRoles: map[string][]string{"   ": {"viewer"}},
		Scopes: legacy.Scopes, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveServiceAccount(account); err != nil {
		t.Fatal(err)
	}
	sa, got, err := reviewL1AAuth(t, store, key)
	if err != nil {
		t.Fatal(err)
	}
	got.Subject, want.Subject, got.DisplayName, want.DisplayName = "", "", "", ""
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("effective user from rows = %#v, legacy = %#v", got, want)
	}
	if !reflect.DeepEqual(sa.Scopes, []string{"results:read"}) {
		t.Fatalf("scopes = %#v", sa.Scopes)
	}
	// No grants at all: authenticates with nothing.
	key2 := "srk_l1a_none"
	if err := store.SaveServiceAccount(&storage.ServiceAccount{ID: "l1a-none", Name: "none", KeyHash: hashAPIKey(key2), Active: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	sa2, u2, err := reviewL1AAuth(t, store, key2)
	if err != nil {
		t.Fatal(err)
	}
	if len(sa2.Scopes) != 0 || len(u2.GlobalRoles)+len(u2.ProjectRoles)+len(u2.DomainRoles)+len(u2.RepositoryRoles) != 0 {
		t.Fatalf("grant-less account gained access: %#v %#v", sa2, u2)
	}
	if serviceAccountAllowsScopes(sa2, []string{"results:read"}) {
		t.Fatal("grant-less account allowed a scope")
	}
}

// A failed edit (stale CAS, or a grant on a missing project) must leave the
// old grants exactly; a narrowing edit must not leave stale rows.
func TestReviewL1AFailedEditsKeepOldGrantsAndNarrowingRemovesRows(t *testing.T) {
	store := reviewL1AStore(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := store.SaveProject(&storage.Project{ID: "l1a-q", Name: "q", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	key := "srk_l1a_edit"
	if err := store.SaveServiceAccount(&storage.ServiceAccount{ID: "l1a-edit", Name: "e", KeyHash: hashAPIKey(key), Active: true,
		ProjectRoles: map[string][]string{"l1a-q": {"viewer"}}, Scopes: []string{"results:read"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	stale := now.Add(-time.Hour)
	ok, err := store.UpdateServiceAccountMetadata(&storage.ServiceAccount{ID: "l1a-edit", Name: "e", Active: true,
		GlobalRoles: []string{"system_admin"}, Scopes: []string{"*"}, UpdatedAt: now.Add(time.Second)}, stale)
	if ok || err != nil {
		t.Fatalf("stale edit ok=%v err=%v", ok, err)
	}
	ok, err = store.UpdateServiceAccountMetadata(&storage.ServiceAccount{ID: "l1a-edit", Name: "e", Active: true,
		GlobalRoles: []string{"system_admin"}, ProjectRoles: map[string][]string{"missing": {"viewer"}}, Scopes: []string{"*"}, UpdatedAt: now.Add(time.Second)}, now)
	if ok || err == nil {
		t.Fatalf("missing-scope edit ok=%v err=%v", ok, err)
	}
	sa, user, err := reviewL1AAuth(t, store, key)
	if err != nil {
		t.Fatal(err)
	}
	if user.hasGlobalRole(RoleSystemAdmin) || serviceAccountAllowsScopes(sa, []string{"settings:manage"}) || !user.hasProjectRole("l1a-q", RoleViewer) {
		t.Fatalf("failed edits changed access: %#v %#v", sa, user)
	}
	ok, err = store.UpdateServiceAccountMetadata(&storage.ServiceAccount{ID: "l1a-edit", Name: "e", Active: true,
		Scopes: []string{"read"}, UpdatedAt: now.Add(2 * time.Second)}, now)
	if !ok || err != nil {
		t.Fatalf("narrowing edit ok=%v err=%v", ok, err)
	}
	sa, user, err = reviewL1AAuth(t, store, key)
	if err != nil {
		t.Fatal(err)
	}
	if len(user.ProjectRoles) != 0 || serviceAccountAllowsScopes(sa, []string{"results:read"}) {
		t.Fatalf("narrowing edit left access: %#v %#v", sa, user)
	}
	// Disabled and expired accounts fail closed.
	if err := store.UpdateServiceAccountActive("l1a-edit", false, now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reviewL1AAuth(t, store, key); err == nil {
		t.Fatal("disabled account authenticated")
	}
}
