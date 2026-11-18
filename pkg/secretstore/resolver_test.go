package secretstore

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/importartifact"
	"github.com/jasonczech/apexload/pkg/storage"
)

func newScopedResolverStores(t *testing.T) (project, application *DatabaseStore, appScope string) {
	t.Helper()
	records, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = records.Close() })
	now := time.Now().UTC()
	if err := records.SaveProject(&storage.Project{ID: "project", Name: "P", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := records.SaveApplication(&storage.Application{ID: "app", ProjectID: "project", Name: "A", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x46}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	project = &DatabaseStore{Records: records, Wrapper: wrapper}
	application = &DatabaseStore{Records: storage.ApplicationSecretStorage{SQLiteStore: records}, Wrapper: wrapper}
	return project, application, storage.ApplicationSecretScopeID("app")
}

func TestScopedResolverReadsBoundValuesFromTheAnsweringRow(t *testing.T) {
	project, application, appScope := newScopedResolverStores(t)
	ctx := context.Background()
	mustCreate := func(store *DatabaseStore, scope, name, value string, bound ...BoundValue) {
		t.Helper()
		canonical, err := CanonicalBoundValues(name, bound)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateWithBoundValues(ctx, scope, name, value, canonical, "editor"); err != nil {
			t.Fatal(err)
		}
	}
	// SHARED: both scopes; the application row lacks "domain".
	mustCreate(project, "project", "SHARED", "project-pw", BoundValue{Name: "username", Value: "project-user"}, BoundValue{Name: "domain", Value: "CORP"})
	mustCreate(application, appScope, "SHARED", "app-pw", BoundValue{Name: "username", Value: "app-user"})
	// PROJECT_ONLY: project scope only.
	mustCreate(project, "project", "PROJECT_ONLY", "p-only", BoundValue{Name: "username", Value: "p-only-user"})
	fallback := engine.SecretResolverFunc(func(name string) (string, bool) {
		if name == "ENV_ONLY" {
			return "env-value", true
		}
		return "", false
	})
	resolver := NewScopedResolver([]ResolverLayer{{Store: application, ScopeID: appScope}, {Store: project, ScopeID: "project"}},
		ScopedResolverOptions{Fallback: fallback})
	cases := []struct {
		key   string
		value string
		ok    bool
	}{
		{"SHARED", "app-pw", true},
		{"SHARED:username", "app-user", true},
		{"shared:USERNAME", "app-user", true},
		{"SHARED:domain", "", false}, // the application row answers and lacks it: never the project's
		{"PROJECT_ONLY", "p-only", true},
		{"PROJECT_ONLY:username", "p-only-user", true},
		{"PROJECT_ONLY:domain", "", false},
		{"ENV_ONLY", "env-value", true},
		{"ENV_ONLY:username", "", false}, // bound keys never reach the fallback
		{"MISSING:username", "", false},
		{"BAD KEY", "", false},
	}
	for _, tc := range cases {
		value, ok := engine.ResolveSecret(ctx, resolver, tc.key)
		if value != tc.value || ok != tc.ok {
			t.Errorf("Resolve(%q) = %q, %t; want %q, %t", tc.key, value, ok, tc.value, tc.ok)
		}
	}
}

func TestScopedResolverKeepsTheFirstRowItReads(t *testing.T) {
	project, _, _ := newScopedResolverStores(t)
	ctx := context.Background()
	bound, _ := CanonicalBoundValues("LOGIN", []BoundValue{{Name: "username", Value: "first-user"}})
	if _, err := project.CreateWithBoundValues(ctx, "project", "LOGIN", "first-pw", bound, "editor"); err != nil {
		t.Fatal(err)
	}
	resolver := NewScopedResolver([]ResolverLayer{{Store: project, ScopeID: "project"}}, ScopedResolverOptions{})
	if value, _ := engine.ResolveSecret(ctx, resolver, "LOGIN"); value != "first-pw" {
		t.Fatalf("value = %q", value)
	}
	next, _ := CanonicalBoundValues("LOGIN", []BoundValue{{Name: "username", Value: "second-user"}})
	if _, err := project.ReplaceWithBoundValues(ctx, "project", "LOGIN", "second-pw", next, BoundValuesRevision(bound), "admin"); err != nil {
		t.Fatal(err)
	}
	// One resolver reads the user name and the password from one row.
	if value, _ := engine.ResolveSecret(ctx, resolver, "LOGIN:username"); value != "first-user" {
		t.Fatalf("bound value after a rotation = %q; want the row the resolver already read", value)
	}
}

type failingGetStore struct{ Store }

func (failingGetStore) Get(context.Context, string, string) (string, Metadata, error) {
	return "", Metadata{}, errors.New("provider unavailable")
}

func TestScopedResolverFailsClosedOnProviderErrors(t *testing.T) {
	project, application, appScope := newScopedResolverStores(t)
	ctx := context.Background()
	if _, err := project.CreateWithBoundValues(ctx, "project", "LOGIN", "project-pw", []BoundValue{{Name: "username", Value: "u"}}, "editor"); err != nil {
		t.Fatal(err)
	}
	misses := 0
	resolver := NewScopedResolver([]ResolverLayer{{Store: failingGetStore{application}, ScopeID: appScope}, {Store: project, ScopeID: "project"}},
		ScopedResolverOptions{OnMiss: func(string) (string, bool) { misses++; return "placeholder", true }})
	for _, key := range []string{"LOGIN", "LOGIN:username"} {
		if value, ok := engine.ResolveSecret(ctx, resolver, key); ok {
			t.Fatalf("Resolve(%q) = %q after a provider error; want a miss, never the project's value or a placeholder", key, value)
		}
	}
	if misses != 0 {
		t.Fatalf("a provider error reached the placeholder %d times", misses)
	}
	devResolver := NewScopedResolver([]ResolverLayer{{Store: project, ScopeID: "project"}},
		ScopedResolverOptions{OnMiss: func(key string) (string, bool) { return "dev:" + key, true }})
	if value, ok := engine.ResolveSecret(ctx, devResolver, "LOGIN:domain"); !ok || value != "dev:LOGIN:domain" {
		t.Fatalf("genuine miss = %q, %t; want the placeholder", value, ok)
	}
}
