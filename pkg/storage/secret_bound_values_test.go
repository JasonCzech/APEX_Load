package storage

import (
	"path/filepath"
	"testing"
	"time"
)

const (
	testBoundValuesA = `[{"name":"username","value":"svc_load"}]`
	testBoundValuesB = `[{"name":"domain","value":"CORP"},{"name":"username","value":"svc_two"}]`
)

func newBoundValuesTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "bound-values.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedBoundValuesStore(t, store)
	return store
}

func seedBoundValuesStore(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.SaveProject(&Project{ID: "project", Name: "Project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveApplication(&Application{ID: "app", ProjectID: "project", Name: "app", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
}

// boundValuesCipherStore is satisfied by both the project and the application
// adapters; the same assertions run against each table.
type boundValuesCipherStore interface {
	ProjectSecretCipherStore
	ProjectSecretCipherBoundValuesStore
}

type boundValuesMetadataStore interface {
	ProjectSecretMetadataStore
	ProjectSecretMetadataBoundValuesStore
}

func TestSecretCipherBoundValuesLifecycle(t *testing.T) {
	exerciseSecretCipherBoundValues(t, newBoundValuesTestStore(t))
}

func exerciseSecretCipherBoundValues(t *testing.T, db *SQLiteStore) {
	for name, tc := range map[string]struct {
		store boundValuesCipherStore
		scope string
	}{
		"project":     {store: db, scope: "project"},
		"application": {store: ApplicationSecretStorage{SQLiteStore: db}, scope: ApplicationSecretScopeID("app")},
	} {
		t.Run(name, func(t *testing.T) {
			store := tc.store
			record := &ProjectSecretCipher{ProjectID: tc.scope, SecretName: "CRM_LOGIN", Provider: "encrypted_database",
				Ciphertext: "one", WrappedKeyJSON: "{}", CreatedBy: "editor", BoundValuesJSON: testBoundValuesA}
			if created, err := store.CreateProjectSecretCipher(record); err != nil || !created {
				t.Fatalf("create = %t, %v", created, err)
			}
			assertCipherBoundValues(t, store, tc.scope, testBoundValuesA)
			assertListedBoundValues(t, store.ListProjectSecretMetadata, tc.scope, testBoundValuesA)

			// A plain replace (rotate) keeps the stored bound values.
			plain := &ProjectSecretCipher{ProjectID: tc.scope, SecretName: "CRM_LOGIN", Provider: "encrypted_database",
				Ciphertext: "two", WrappedKeyJSON: "{}", CreatedBy: "admin"}
			if replaced, err := store.ReplaceProjectSecretCipher(plain); err != nil || !replaced {
				t.Fatalf("plain replace = %t, %v", replaced, err)
			}
			assertCipherBoundValues(t, store, tc.scope, testBoundValuesA)

			// A flagged replace with a stale expectation changes nothing.
			stale := &ProjectSecretCipher{ProjectID: tc.scope, SecretName: "CRM_LOGIN", Provider: "encrypted_database",
				Ciphertext: "three", WrappedKeyJSON: "{}", CreatedBy: "admin",
				ReplaceBoundValues: true, BoundValuesJSON: testBoundValuesB, ExpectedBoundValuesJSON: ""}
			if replaced, err := store.ReplaceProjectSecretCipher(stale); err != nil || replaced {
				t.Fatalf("stale flagged replace = %t, %v", replaced, err)
			}
			if got, _ := store.GetProjectSecretCipher(tc.scope, "CRM_LOGIN"); got == nil || got.Ciphertext != "two" {
				t.Fatalf("stale flagged replace changed the value: %#v", got)
			}

			// A current flagged replace swaps value and bound values together.
			stale.ExpectedBoundValuesJSON = testBoundValuesA
			if replaced, err := store.ReplaceProjectSecretCipher(stale); err != nil || !replaced {
				t.Fatalf("flagged replace = %t, %v", replaced, err)
			}
			got, err := store.GetProjectSecretCipher(tc.scope, "CRM_LOGIN")
			if err != nil || got.Ciphertext != "three" || got.BoundValuesJSON != testBoundValuesB {
				t.Fatalf("after flagged replace = %#v, %v", got, err)
			}

			// The bound values compare-and-set.
			if updated, err := store.UpdateProjectSecretCipherBoundValues(tc.scope, "CRM_LOGIN", testBoundValuesA, testBoundValuesA, time.Time{}); err != nil || updated {
				t.Fatalf("stale bound update = %t, %v", updated, err)
			}
			if updated, err := store.UpdateProjectSecretCipherBoundValues(tc.scope, "CRM_LOGIN", "", testBoundValuesB, time.Time{}); err != nil || !updated {
				t.Fatalf("bound update = %t, %v", updated, err)
			}
			// A bound values edit never changes the row's owner (created_by),
			// which create rollback and runtime-credential retirement use.
			got, _ = store.GetProjectSecretCipher(tc.scope, "CRM_LOGIN")
			if got.BoundValuesJSON != "" || got.CreatedBy != "admin" || got.Ciphertext != "three" {
				t.Fatalf("after clearing bound values = %#v", got)
			}
			if updated, err := store.UpdateProjectSecretCipherBoundValues(tc.scope, "MISSING", testBoundValuesA, "", time.Time{}); err != nil || updated {
				t.Fatalf("missing row update = %t, %v", updated, err)
			}
		})
	}
}

func TestSecretMetadataBoundValuesLifecycle(t *testing.T) {
	exerciseSecretMetadataBoundValues(t, newBoundValuesTestStore(t))
}

func exerciseSecretMetadataBoundValues(t *testing.T, db *SQLiteStore) {
	for name, tc := range map[string]struct {
		store boundValuesMetadataStore
		scope string
	}{
		"project":     {store: db, scope: "project"},
		"application": {store: ApplicationSecretStorage{SQLiteStore: db}, scope: ApplicationSecretScopeID("app")},
	} {
		t.Run(name, func(t *testing.T) {
			store := tc.store
			claim := &ProjectSecretMetadata{ProjectID: tc.scope, SecretName: "VAULT_LOGIN", Provider: "azure_key_vault", CreatedBy: "editor"}
			if created, err := store.CreateProjectSecretMetadata(claim); err != nil || !created {
				t.Fatalf("claim = %t, %v", created, err)
			}
			if updated, err := store.UpdateProjectSecretMetadataBoundValues(tc.scope, "VAULT_LOGIN", testBoundValuesA, "", time.Time{}); err != nil || !updated {
				t.Fatalf("bound update = %t, %v", updated, err)
			}
			got, err := store.GetProjectSecretMetadata(tc.scope, "VAULT_LOGIN")
			if err != nil || got.BoundValuesJSON != testBoundValuesA {
				t.Fatalf("metadata = %#v, %v", got, err)
			}
			assertListedBoundValues(t, store.ListExternalProjectSecretMetadata, tc.scope, testBoundValuesA)
			// Rotation's metadata replace keeps bound values unless flagged.
			if replaced, err := store.ReplaceProjectSecretMetadata(&ProjectSecretMetadata{ProjectID: tc.scope, SecretName: "VAULT_LOGIN", Provider: "azure_key_vault", CreatedBy: "admin"}); err != nil || !replaced {
				t.Fatalf("metadata replace = %t, %v", replaced, err)
			}
			got, _ = store.GetProjectSecretMetadata(tc.scope, "VAULT_LOGIN")
			if got.BoundValuesJSON != testBoundValuesA {
				t.Fatalf("plain metadata replace dropped bound values: %#v", got)
			}
			flagged := &ProjectSecretMetadata{ProjectID: tc.scope, SecretName: "VAULT_LOGIN", Provider: "azure_key_vault", CreatedBy: "admin",
				ReplaceBoundValues: true, BoundValuesJSON: testBoundValuesB, ExpectedBoundValuesJSON: testBoundValuesA}
			if replaced, err := store.ReplaceProjectSecretMetadata(flagged); err != nil || !replaced {
				t.Fatalf("flagged metadata replace = %t, %v", replaced, err)
			}
			got, _ = store.GetProjectSecretMetadata(tc.scope, "VAULT_LOGIN")
			if got.BoundValuesJSON != testBoundValuesB {
				t.Fatalf("flagged metadata replace = %#v", got)
			}
		})
	}
}

func TestSecretBoundValuesStayInTheirScope(t *testing.T) {
	db := newBoundValuesTestStore(t)
	app := ApplicationSecretStorage{SQLiteStore: db}
	if _, err := db.CreateProjectSecretCipher(&ProjectSecretCipher{ProjectID: "project", SecretName: "CRM_LOGIN", Provider: "encrypted_database", Ciphertext: "p", WrappedKeyJSON: "{}", CreatedBy: "editor", BoundValuesJSON: testBoundValuesA}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.CreateProjectSecretCipher(&ProjectSecretCipher{ProjectID: ApplicationSecretScopeID("app"), SecretName: "CRM_LOGIN", Provider: "encrypted_database", Ciphertext: "a", WrappedKeyJSON: "{}", CreatedBy: "editor"}); err != nil {
		t.Fatal(err)
	}
	assertCipherBoundValues(t, app, ApplicationSecretScopeID("app"), "")
	assertCipherBoundValues(t, db, "project", testBoundValuesA)
}

func assertCipherBoundValues(t *testing.T, store ProjectSecretCipherStore, scope, want string) {
	t.Helper()
	got, err := store.GetProjectSecretCipher(scope, "CRM_LOGIN")
	if err != nil || got.BoundValuesJSON != want {
		t.Fatalf("bound values in %q = %#v, %v; want %q", scope, got, err, want)
	}
}

func assertListedBoundValues(t *testing.T, list func(string) ([]ProjectSecretMetadata, error), scope, want string) {
	t.Helper()
	items, err := list(scope)
	if err != nil || len(items) != 1 || items[0].BoundValuesJSON != want {
		t.Fatalf("listed metadata in %q = %#v, %v; want bound values %q", scope, items, err, want)
	}
}
