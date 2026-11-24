package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func newServiceAccountGrantsSQLiteStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestServiceAccountGrantsRoundTripAsRows(t *testing.T) {
	testServiceAccountGrantsRoundTripAsRows(t, newServiceAccountGrantsSQLiteStore(t))
}

func TestProjectDeleteRemovesServiceAccountBindings(t *testing.T) {
	testProjectDeleteRemovesServiceAccountBindings(t, newServiceAccountGrantsSQLiteStore(t))
}

func TestDomainDeleteRemovesServiceAccountBindings(t *testing.T) {
	testDomainDeleteRemovesServiceAccountBindings(t, newServiceAccountGrantsSQLiteStore(t))
}

// serviceAccountGrants is the grant part of a ServiceAccount, compared as a
// whole.
type serviceAccountGrants struct {
	Global     []string
	Project    map[string][]string
	Domain     map[string][]string
	Repository map[string][]string
	Scopes     []string
}

func grantsOf(account *ServiceAccount) serviceAccountGrants {
	return serviceAccountGrants{account.GlobalRoles, account.ProjectRoles, account.DomainRoles, account.RepositoryRoles, account.Scopes}
}

// readServiceAccountEveryWay reads the account through every read path an
// authorizer uses and checks they agree.
func readServiceAccountEveryWay(t *testing.T, store *SQLiteStore, id, keyHash string) *ServiceAccount {
	t.Helper()
	byID, err := store.GetServiceAccount(id)
	if err != nil {
		t.Fatalf("GetServiceAccount(%s): %v", id, err)
	}
	byKey, err := store.GetServiceAccountByKeyHash(keyHash)
	if err != nil {
		t.Fatalf("GetServiceAccountByKeyHash(%s): %v", id, err)
	}
	byContext, err := store.GetServiceAccountContext(context.Background(), id)
	if err != nil {
		t.Fatalf("GetServiceAccountContext(%s): %v", id, err)
	}
	listed, err := store.ListServiceAccounts()
	if err != nil {
		t.Fatal(err)
	}
	var fromList *ServiceAccount
	for _, account := range listed {
		if account.ID == id {
			fromList = account
		}
	}
	if fromList == nil {
		t.Fatalf("ListServiceAccounts has no %s", id)
	}
	for label, other := range map[string]*ServiceAccount{"by key hash": byKey, "with context": byContext, "listed": fromList} {
		if !reflect.DeepEqual(other, byID) {
			t.Fatalf("service account %s read %s = %#v, by id = %#v", id, label, other, byID)
		}
	}
	return byID
}

func countServiceAccountGrantRows(t *testing.T, store *SQLiteStore, id string) (bindings, scopes int) {
	t.Helper()
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM service_account_role_bindings WHERE service_account_id = ?`, id).Scan(&bindings); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM service_account_scopes WHERE service_account_id = ?`, id).Scan(&scopes); err != nil {
		t.Fatal(err)
	}
	return bindings, scopes
}

// testServiceAccountGrantsRoundTripAsRows round-trips every grant shape the
// JSON columns held: global roles; project, domain and application
// repository roles keyed by scope ID; roles in any case and order with
// duplicates (stored sorted, deduplicated, lower case); the empty project and
// domain keys (the default project and domain, as the authorizer reads them)
// and a key that normalizes onto an explicit one (merged); an empty role list
// (grants nothing, dropped); every role including the admin and ci_runner
// roles; API scopes in their saved order with duplicates and the wildcard
// scopes; and an account with no grants at all.
func testServiceAccountGrantsRoundTripAsRows(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, id := range []string{"grants-alpha", "grants-beta"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.CreateDomainHierarchy(&Domain{ID: "grants-domain", Name: "Grants"},
		&ApplicationRepository{ID: "grants-repo", DomainID: "grants-domain", Name: "Grants"},
		&RepositoryCategory{ID: "grants-cat", DomainID: "grants-domain", RepositoryID: "grants-repo", Name: "Grants"}); err != nil {
		t.Fatal(err)
	}

	account := &ServiceAccount{
		ID: "grants-full", Name: "grants", KeyHash: "grants-full-hash", Active: true,
		GlobalRoles: []string{"Viewer", " system_admin ", "viewer", "PROJECT_ADMIN", "editor"},
		ProjectRoles: map[string][]string{
			"grants-alpha":   {"EDITOR", "viewer", "editor", "project_admin"},
			"grants-beta":    {"ci_runner"},
			"":               {"viewer"},
			DefaultProjectID: {"Editor"},
			"grants-empty":   {},
		},
		DomainRoles:     map[string][]string{"grants-domain": {"project_admin", "viewer"}, "": {"viewer"}},
		RepositoryRoles: map[string][]string{" grants-repo ": {"viewer", "Editor"}, "   ": {"viewer"}},
		Scopes:          []string{"tests:run", "*", "results:read", "tests:run", "automation:*"},
		CreatedAt:       now, UpdatedAt: now,
	}
	if err := store.SaveServiceAccount(account); err != nil {
		t.Fatal(err)
	}
	want := serviceAccountGrants{
		Global: []string{"editor", "project_admin", "system_admin", "viewer"},
		Project: map[string][]string{
			"grants-alpha":   {"editor", "project_admin", "viewer"},
			"grants-beta":    {"ci_runner"},
			DefaultProjectID: {"editor", "viewer"},
		},
		Domain:     map[string][]string{"grants-domain": {"project_admin", "viewer"}, DefaultDomainID: {"viewer"}},
		Repository: map[string][]string{"grants-repo": {"editor", "viewer"}},
		Scopes:     []string{"tests:run", "*", "results:read", "tests:run", "automation:*"},
	}
	if got := grantsOf(account); !reflect.DeepEqual(got, want) {
		t.Fatalf("saved account normalized to %#v, want %#v", got, want)
	}
	stored := readServiceAccountEveryWay(t, store, account.ID, account.KeyHash)
	if got := grantsOf(stored); !reflect.DeepEqual(got, want) {
		t.Fatalf("stored grants = %#v, want %#v", got, want)
	}
	if bindings, scopes := countServiceAccountGrantRows(t, store, account.ID); bindings != 15 || scopes != 5 {
		t.Fatalf("grant rows = %d bindings, %d scopes; want 15, 5", bindings, scopes)
	}
	// Each global grant is one row with the empty scope ID.
	var globalRows int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM service_account_role_bindings WHERE service_account_id = ? AND scope_type = 'global' AND scope_id = ''`, account.ID).Scan(&globalRows); err != nil {
		t.Fatal(err)
	}
	if globalRows != 4 {
		t.Fatalf("global binding rows = %d, want 4", globalRows)
	}

	// An account with no grants reads back with empty grants.
	bare := &ServiceAccount{ID: "grants-bare", Name: "bare", KeyHash: "grants-bare-hash", CreatedAt: now.Add(time.Second), UpdatedAt: now}
	if err := store.SaveServiceAccount(bare); err != nil {
		t.Fatal(err)
	}
	storedBare := readServiceAccountEveryWay(t, store, bare.ID, bare.KeyHash)
	if wantBare := (serviceAccountGrants{Global: []string{}, Project: map[string][]string{}, Domain: map[string][]string{},
		Repository: map[string][]string{}}); !reflect.DeepEqual(grantsOf(storedBare), wantBare) {
		t.Fatalf("bare account grants = %#v, want %#v", grantsOf(storedBare), wantBare)
	}
	if storedBare.Active {
		t.Fatal("bare account read back active")
	}
	listed, err := store.ListServiceAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[0].ID != bare.ID || listed[1].ID != account.ID {
		t.Fatalf("ListServiceAccounts order = %v, want newest first", []string{listed[0].ID, listed[1].ID})
	}

	// A metadata edit replaces the grants; a stale one changes nothing.
	edit := *stored
	edit.GlobalRoles = nil
	edit.ProjectRoles = map[string][]string{"grants-beta": {"viewer"}}
	edit.DomainRoles = nil
	edit.RepositoryRoles = map[string][]string{"grants-repo": {"viewer"}}
	edit.Scopes = []string{"read", "write", "read"}
	edit.UpdatedAt = stored.UpdatedAt.Add(time.Minute)
	if updated, err := store.UpdateServiceAccountMetadata(&edit, stored.UpdatedAt); err != nil || !updated {
		t.Fatalf("UpdateServiceAccountMetadata = %v, %v; want true, nil", updated, err)
	}
	wantEdit := serviceAccountGrants{
		Global:     []string{},
		Project:    map[string][]string{"grants-beta": {"viewer"}},
		Domain:     map[string][]string{},
		Repository: map[string][]string{"grants-repo": {"viewer"}},
		Scopes:     []string{"read", "write", "read"},
	}
	edited := readServiceAccountEveryWay(t, store, account.ID, account.KeyHash)
	if got := grantsOf(edited); !reflect.DeepEqual(got, wantEdit) {
		t.Fatalf("edited grants = %#v, want %#v", got, wantEdit)
	}
	stale := *stored
	stale.Scopes = []string{"*"}
	stale.UpdatedAt = edited.UpdatedAt.Add(time.Minute)
	if updated, err := store.UpdateServiceAccountMetadata(&stale, stored.UpdatedAt); err != nil || updated {
		t.Fatalf("stale UpdateServiceAccountMetadata = %v, %v; want false, nil", updated, err)
	}
	if got := grantsOf(readServiceAccountEveryWay(t, store, account.ID, account.KeyHash)); !reflect.DeepEqual(got, wantEdit) {
		t.Fatalf("stale edit changed grants to %#v", got)
	}
	// A requested grant on a missing scope is refused and changes nothing.
	missing := *edited
	missing.ProjectRoles = map[string][]string{"grants-missing": {"viewer"}}
	missing.UpdatedAt = edited.UpdatedAt.Add(time.Minute)
	if _, err := store.UpdateServiceAccountMetadata(&missing, edited.UpdatedAt); !errors.Is(err, ErrRoleScopeNotFound) {
		t.Fatalf("grant on a missing project error = %v, want ErrRoleScopeNotFound", err)
	}

	// Deleting the account deletes its grant rows.
	if err := store.DeleteServiceAccount(account.ID); err != nil {
		t.Fatal(err)
	}
	if bindings, scopes := countServiceAccountGrantRows(t, store, account.ID); bindings != 0 || scopes != 0 {
		t.Fatalf("deleted account left %d bindings, %d scopes", bindings, scopes)
	}
	if _, err := store.GetServiceAccount(account.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetServiceAccount after delete error = %v, want sql.ErrNoRows", err)
	}
}

func testProjectDeleteRemovesServiceAccountBindings(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, id := range []string{"sa-delete-gone", "sa-delete-kept"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	holder := &ServiceAccount{
		ID: "sa-delete-holder", Name: "holder", KeyHash: "sa-delete-holder-hash", Active: true,
		GlobalRoles:  []string{"viewer"},
		ProjectRoles: map[string][]string{"sa-delete-gone": {"editor", "viewer"}, "sa-delete-kept": {"viewer"}},
		Scopes:       []string{"read"},
		CreatedAt:    now, UpdatedAt: now,
	}
	bystander := &ServiceAccount{
		ID: "sa-delete-bystander", Name: "bystander", KeyHash: "sa-delete-bystander-hash", Active: true,
		ProjectRoles: map[string][]string{"sa-delete-kept": {"editor"}}, Scopes: []string{"read"},
		CreatedAt: now, UpdatedAt: now,
	}
	for _, account := range []*ServiceAccount{holder, bystander} {
		if err := store.SaveServiceAccount(account); err != nil {
			t.Fatal(err)
		}
	}
	before, err := store.GetServiceAccount(holder.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteProject("sa-delete-gone"); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM service_account_role_bindings WHERE scope_type = 'project' AND scope_id = ?`, "sa-delete-gone").Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d bindings on the deleted project remain", left)
	}
	after := readServiceAccountEveryWay(t, store, holder.ID, holder.KeyHash)
	want := serviceAccountGrants{Global: []string{"viewer"}, Project: map[string][]string{"sa-delete-kept": {"viewer"}},
		Domain: map[string][]string{}, Repository: map[string][]string{}, Scopes: []string{"read"}}
	if got := grantsOf(after); !reflect.DeepEqual(got, want) {
		t.Fatalf("holder grants after project delete = %#v, want %#v", got, want)
	}
	if !after.UpdatedAt.After(before.UpdatedAt) {
		t.Fatalf("holder updated_at %v not advanced past %v", after.UpdatedAt, before.UpdatedAt)
	}
	unchanged, err := store.GetServiceAccount(bystander.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !unchanged.UpdatedAt.Equal(now) || !reflect.DeepEqual(unchanged.ProjectRoles, map[string][]string{"sa-delete-kept": {"editor"}}) {
		t.Fatalf("bystander changed: updated_at %v, project roles %#v", unchanged.UpdatedAt, unchanged.ProjectRoles)
	}
	// An edit read before the delete cannot write the grant back.
	stale := *before
	stale.Name = "renamed"
	stale.UpdatedAt = after.UpdatedAt.Add(time.Minute)
	if updated, err := store.UpdateServiceAccountMetadata(&stale, before.UpdatedAt); updated || (err != nil && !errors.Is(err, ErrRoleScopeNotFound)) {
		t.Fatalf("stale edit after project delete = %v, %v; want refused", updated, err)
	}
	// Reusing the project ID does not revive the grant.
	if err := store.SaveProject(&Project{ID: "sa-delete-gone", Name: "again", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if got := grantsOf(readServiceAccountEveryWay(t, store, holder.ID, holder.KeyHash)); !reflect.DeepEqual(got, want) {
		t.Fatalf("holder grants after project ID reuse = %#v, want %#v", got, want)
	}
}

func testDomainDeleteRemovesServiceAccountBindings(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := store.CreateDomainHierarchy(&Domain{ID: "sa-retired", Name: "Retired"},
		&ApplicationRepository{ID: "sa-retired-repo", DomainID: "sa-retired", Name: "Retired"},
		&RepositoryCategory{ID: "sa-retired-cat", DomainID: "sa-retired", RepositoryID: "sa-retired-repo", Name: "Retired"}); err != nil {
		t.Fatal(err)
	}
	holder := &ServiceAccount{
		ID: "sa-domain-holder", Name: "holder", KeyHash: "sa-domain-holder-hash", Active: true,
		DomainRoles:     map[string][]string{"sa-retired": {"project_admin"}, DefaultDomainID: {"viewer"}},
		RepositoryRoles: map[string][]string{"sa-retired-repo": {"editor"}, DefaultApplicationRepositoryID: {"viewer"}},
		ProjectRoles:    map[string][]string{DefaultProjectID: {"viewer"}},
		Scopes:          []string{"read"},
		CreatedAt:       now, UpdatedAt: now,
	}
	if err := store.SaveServiceAccount(holder); err != nil {
		t.Fatal(err)
	}
	before, err := store.GetServiceAccount(holder.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDomain("sa-retired"); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM service_account_role_bindings
		WHERE (scope_type = 'domain' AND scope_id = ?) OR (scope_type = 'application_repository' AND scope_id = ?)`,
		"sa-retired", "sa-retired-repo").Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d bindings on the deleted domain or repository remain", left)
	}
	after := readServiceAccountEveryWay(t, store, holder.ID, holder.KeyHash)
	want := serviceAccountGrants{Global: []string{}, Project: map[string][]string{DefaultProjectID: {"viewer"}},
		Domain: map[string][]string{DefaultDomainID: {"viewer"}}, Repository: map[string][]string{DefaultApplicationRepositoryID: {"viewer"}},
		Scopes: []string{"read"}}
	if got := grantsOf(after); !reflect.DeepEqual(got, want) {
		t.Fatalf("holder grants after domain delete = %#v, want %#v", got, want)
	}
	if !after.UpdatedAt.After(before.UpdatedAt) {
		t.Fatalf("holder updated_at %v not advanced past %v", after.UpdatedAt, before.UpdatedAt)
	}
	if err := store.CreateDomainHierarchy(&Domain{ID: "sa-retired", Name: "Again"},
		&ApplicationRepository{ID: "sa-retired-repo", DomainID: "sa-retired", Name: "Again"},
		&RepositoryCategory{ID: "sa-retired-cat-2", DomainID: "sa-retired", RepositoryID: "sa-retired-repo", Name: "Again"}); err != nil {
		t.Fatal(err)
	}
	if got := grantsOf(readServiceAccountEveryWay(t, store, holder.ID, holder.KeyHash)); !reflect.DeepEqual(got, want) {
		t.Fatalf("holder grants after domain ID reuse = %#v, want %#v", got, want)
	}
}
