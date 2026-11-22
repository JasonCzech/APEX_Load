//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEntraManualGraphSyncRetriesThrottledWorkPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "entra_graph_retry")
	testEntraManualGraphSyncRetriesThrottledWork(t, store.SQLiteStore)
}

func TestEntraMappingReportsStaleRevisionAfterScopePrunePostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_mapping_prune")
	peer, name := sourcePeer(t, url, "entra_mapping_patch")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := store.CreateDomainHierarchy(&Domain{ID: "pruning", Name: "Pruning"},
		&ApplicationRepository{ID: "pruning-repo", DomainID: "pruning", Name: "Pruning"},
		&RepositoryCategory{ID: "pruning-category", DomainID: "pruning", RepositoryID: "pruning-repo", Name: "Pruning"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	directory := EntraDirectory{Cloud: "public", TenantID: "tenant", ClientID: "client", Generation: 1}
	mapping := &DirectoryRoleMapping{ID: "mixed-map", SourceType: "group", ExternalID: "mixed", Cloud: directory.Cloud, TenantID: directory.TenantID,
		Grants: []DirectoryRoleGrant{{ID: "global-viewer", ScopeType: "global", Role: "viewer"},
			{ID: "scoped-viewer", ScopeType: "domain", ScopeID: "pruning", Role: "viewer"}}}
	if seeded, err := store.SeedEntraSettings(ctx, "", entraFixtureSettings, mapping, &AuditEvent{ID: "seed", CreatedAt: now}); err != nil || !seeded {
		t.Fatalf("seed = %t, %v", seeded, err)
	}
	account := &ServiceAccount{ID: "recovery", Name: "Recovery", KeyHash: "test-recovery", Active: true,
		GlobalRoles: []string{"system_admin"}, Scopes: []string{"service_accounts:manage"}}
	if err := store.SaveServiceAccount(account); err != nil {
		t.Fatal(err)
	}
	locked, resume := make(chan struct{}), make(chan struct{})
	var lockedOnce, resumeOnce sync.Once
	prior := SetQueryObserver(func(event QueryEvent) {
		if event.Operation == QueryOperationExec && strings.HasPrefix(event.Statement, "LOCK TABLE github_connection_revocations") {
			lockedOnce.Do(func() {
				close(locked)
				<-resume
			})
		}
	})
	defer SetQueryObserver(prior)
	defer resumeOnce.Do(func() { close(resume) })
	deletionDone := make(chan error, 1)
	go func() { deletionDone <- store.DeleteDomain("pruning") }()
	select {
	case <-locked:
	case err := <-deletionDone:
		t.Fatalf("domain deletion did not acquire the authorization lock: %v", err)
	case <-ctx.Done():
		t.Fatal("domain deletion did not reach its authorization lock")
	}
	editDone := make(chan error, 1)
	go func() {
		_, err := peer.MutateDirectoryRoleMapping(ctx, DirectoryMappingMutation{Directory: directory,
			Actor:   EntraDirectoryActor{ServiceAccountID: account.ID, KeyHash: account.KeyHash},
			Mapping: DirectoryRoleMapping{ID: mapping.ID}, ExpectedRevision: 1,
			Add:   []DirectoryRoleGrant{{ID: "global-editor", ScopeType: "global", Role: "editor"}},
			Event: &AuditEvent{ID: "edit", CreatedAt: now}})
		editDone <- err
	}()
	waitEntraPostgresLock(t, ctx, store.SQLiteStore, name, editDone)
	resumeOnce.Do(func() { close(resume) })
	if err := finishEntraPostgresWrite(t, ctx, deletionDone); err != nil {
		t.Fatal(err)
	}
	if err := finishEntraPostgresWrite(t, ctx, editDone); !errors.Is(err, ErrDirectoryRevision) {
		t.Fatalf("racing edit did not report the changed revision: %v", err)
	}
	got, err := store.GetDirectoryRoleMapping(ctx, directory, mapping.ID)
	if err != nil || got.Revision != 2 || len(got.Grants) != 1 || got.Grants[0].ID != "global-viewer" {
		t.Fatalf("concurrent stale edit changed the pruned mapping: %+v %v", got, err)
	}
}
