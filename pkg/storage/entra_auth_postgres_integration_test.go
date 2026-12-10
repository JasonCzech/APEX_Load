//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEntraDurableLoginPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "entra_auth")
	testEntraDurableLogin(t, store.SQLiteStore)
}

func TestEntraLegacyWriteGenerationPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "entra_legacy_generation")
	testEntraLegacyWriteGeneration(t, store.SQLiteStore)
}

func TestEntraLifecycleFencesAndRollbackPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "entra_lifecycle")
	testEntraLifecycleFencesAndRollback(t, store.SQLiteStore)
}

func TestEntraRepositoryGrantRacesDomainDeletionPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_domain")
	peer, name := sourcePeer(t, url, "entra_domain_delete")
	if err := store.CreateDomainHierarchy(&Domain{ID: "retail", Name: "Retail"},
		&ApplicationRepository{ID: "retail-repo", DomainID: "retail", Name: "Retail"},
		&RepositoryCategory{ID: "retail-cat", DomainID: "retail", RepositoryID: "retail-repo", Name: "Retail"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := lockRoleScope(tx, "application_repository", "retail-repo"); err != nil {
		t.Fatal(err)
	}
	if err := lockAuthMutationTables(tx); err != nil {
		t.Fatal(err)
	}
	mapping := &DirectoryRoleMapping{ID: "repo-map", Cloud: "public", TenantID: "tenant", SourceType: "group", ExternalID: "group",
		Grants: []DirectoryRoleGrant{{ID: "repo-grant", ScopeType: "application_repository", ScopeID: "retail-repo", Role: "viewer"}}}
	if err := insertDirectoryMapping(tx, mapping); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- peer.DeleteDomain("retail") }()
	waitEntraPostgresLock(t, ctx, store.SQLiteStore, name, done)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := finishEntraPostgresWrite(t, ctx, done); err != nil {
		t.Fatal(err)
	}
	// The repository grant was the mapping's only grant, so pruning it removes
	// the mapping too; a surviving grant or empty mapping would be a defect.
	got, err := store.GetDirectoryRoleMapping(ctx, EntraDirectory{Cloud: "public", TenantID: "tenant"}, mapping.ID)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("repository disappeared while leaving its Entra grant or an empty mapping: %+v, %v", got, err)
	}
}

func waitEntraPostgresLock(t *testing.T, ctx context.Context, store *SQLiteStore, name string, done <-chan error) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE `+postgresOwnSessionCondition("application_name", "?")+` AND wait_event_type = 'Lock')`, name).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("write did not wait for the database lock: %v", err)
		case <-ctx.Done():
			t.Fatal("database lock wait was not observed")
		case <-ticker.C:
		}
	}
}

func finishEntraPostgresWrite(t *testing.T, ctx context.Context, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		t.Fatal("write did not finish")
		return ctx.Err()
	}
}

func waitEntraPostgresExpiry(t *testing.T, ctx context.Context, store *SQLiteStore, expires time.Time) {
	t.Helper()
	if _, err := store.db.ExecContext(ctx, `SELECT pg_sleep(GREATEST(0, EXTRACT(EPOCH FROM (?::timestamptz - clock_timestamp())))::double precision)`,
		expires.Add(25*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
}

func TestEntraGovernanceUsesPostLockClockPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_governance_clock")
	peer, name := sourcePeer(t, url, "governance")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	d := EntraDirectory{Cloud: "public", TenantID: "tenant", ClientID: "client", Generation: 1}
	if seeded, err := store.SeedEntraSettings(ctx, "", entraFixtureSettings, nil, &AuditEvent{ID: "seed", CreatedAt: time.Now()}); err != nil || !seeded {
		t.Fatalf("seed = %t, %v", seeded, err)
	}
	target := &User{ID: "legacy", Subject: "legacy", Active: true, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := store.SaveUser(target); err != nil {
		t.Fatal(err)
	}
	blocker, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if err := lockAuthMutationTablesContext(ctx, blocker); err != nil {
		t.Fatal(err)
	}
	now, err := preciseDatabaseTimeContext(ctx, blocker, storeDialectPostgres)
	if err != nil {
		t.Fatal(err)
	}
	expires := now.Add(2 * time.Second)
	account := &ServiceAccount{ID: "admin", Name: "Expiring admin", KeyHash: "temporary", Active: true, ExpiresAt: &expires,
		GlobalRoles: []string{"system_admin"}, Scopes: []string{"service_accounts:manage"}}
	if err := store.SaveServiceAccount(account); err != nil {
		t.Fatal(err)
	}
	actor := EntraDirectoryActor{ServiceAccountID: account.ID, KeyHash: account.KeyHash}
	grant := DirectoryRoleGrant{ID: "viewer", ScopeType: "global", Role: "viewer"}
	mapping := DirectoryRoleMapping{ID: "new-mapping", Cloud: d.Cloud, TenantID: d.TenantID, SourceType: "group", ExternalID: "group", Grants: []DirectoryRoleGrant{grant}}
	done := make(chan error, 1)
	go func() {
		_, err := peer.MutateDirectoryRoleMapping(ctx, DirectoryMappingMutation{Directory: d, Actor: actor, Mapping: mapping, Now: now,
			Event: &AuditEvent{ID: "mapping", CreatedAt: now}})
		done <- err
	}()
	waitEntraPostgresLock(t, ctx, store.SQLiteStore, name, done)
	waitEntraPostgresExpiry(t, ctx, store.SQLiteStore, expires)
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := finishEntraPostgresWrite(t, ctx, done); !errors.Is(err, ErrDirectoryForbidden) {
		t.Fatalf("mapping used authority that expired in its lock wait: %v", err)
	}
	userMutation := EntraUserMutation{Directory: d, Actor: actor, User: &User{ID: "onboarded", Active: true}, ObjectID: "new-user",
		Add: []DirectoryRoleGrant{grant}, Now: now, Event: &AuditEvent{ID: "user-mutation", CreatedAt: now}}
	if err := peer.OnboardEntraUser(ctx, userMutation); !errors.Is(err, ErrDirectoryForbidden) {
		t.Fatalf("onboarding accepted expired authority: %v", err)
	}
	userMutation.User, userMutation.ExpectedSubject = target, target.Subject
	if err := peer.LinkEntraUser(ctx, userMutation); !errors.Is(err, ErrDirectoryForbidden) {
		t.Fatalf("linking accepted expired authority: %v", err)
	}
	if _, err := peer.MutateEntraDirectBindings(ctx, userMutation); !errors.Is(err, ErrDirectoryForbidden) {
		t.Fatalf("binding edit accepted expired authority: %v", err)
	}
	if _, err := store.GetDirectoryRoleMapping(ctx, d, mapping.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("denied mapping persisted: %v", err)
	}
	if got, err := store.GetUser(target.ID); err != nil || got.Subject != target.Subject || len(got.Bindings) != 0 {
		t.Fatalf("denied target mutations persisted: %+v, %v", got, err)
	}
}

func TestEntraGraphRechecksLeaseAfterDatabaseLocksPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_graph_lease")
	peer, name := sourcePeer(t, url, "graph_lease")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	now := time.Now().UTC()
	d := EntraDirectory{Cloud: "public", TenantID: "tenant", ClientID: "client", Generation: 1, GraphEnabled: true}
	settings := strings.Replace(entraFixtureSettings, `"client_id":"client"`, `"client_id":"client","graph_enabled":true`, 1)
	mapping := &DirectoryRoleMapping{ID: "graph-map", SourceType: "group", ExternalID: "group", Cloud: d.Cloud, TenantID: d.TenantID,
		Grants: []DirectoryRoleGrant{{ID: "graph-viewer", ScopeType: "global", Role: "viewer"}}}
	if seeded, err := store.SeedEntraSettings(ctx, "", settings, mapping, &AuditEvent{ID: "seed", CreatedAt: now}); err != nil || !seeded {
		t.Fatalf("seed = %t, %v", seeded, err)
	}
	if _, err := store.RequestEntraGraphSync(ctx, d.Generation, "sync-request", now); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"complete", "publish"} {
		t.Run(action, func(t *testing.T) {
			user := EntraGraphUser{ID: "graph-user", ObjectID: "graph-object"}
			if action == "publish" {
				login := EntraLogin{Directory: d, UserID: user.ID, ObjectID: user.ObjectID, Subject: "entra:tenant:graph-object", SessionHash: "initial",
					AllowJIT: true, Now: now, ExpiresAt: now.Add(time.Hour), Observations: []EntraObservation{
						{Kind: "graph_group", ExternalIDs: []string{"group"}, Available: true, IssuedAt: now, ExpiresAt: now.Add(time.Hour), Sequence: 1}}}
				if status, err := store.CompleteEntraLogin(ctx, login); status != "active" || err != nil {
					t.Fatalf("initial login = %s, %v", status, err)
				}
			}
			blocker, err := store.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer blocker.Rollback()
			if action == "complete" {
				err = lockEntraGeneration(ctx, blocker, d.Generation)
			} else {
				err = lockAuthMutationTablesContext(ctx, blocker)
			}
			if err != nil {
				t.Fatal(err)
			}
			const owner = "leader"
			ok, lease, err := store.TryAcquireSchedulerLeaseTerm(action, owner, time.Time{}, 2*time.Second)
			if err != nil || !ok || lease == nil {
				t.Fatalf("acquire lease: %t %+v %v", ok, lease, err)
			}
			done := make(chan error, 1)
			go func() {
				if action == "complete" {
					done <- peer.FinishEntraGraphSync(ctx, d, now, action, owner, lease.Generation)
					return
				}
				done <- peer.PublishEntraGraphRefresh(ctx, EntraGraphRefresh{Directory: d, User: user, Now: now, RetryAt: now,
					LeaseName: action, LeaseOwnerID: owner, LeaseGeneration: lease.Generation,
					Observation: EntraObservation{Kind: "graph_group", Available: true, IssuedAt: now, ExpiresAt: now.Add(time.Hour), Sequence: 2}})
			}()
			waitEntraPostgresLock(t, ctx, store.SQLiteStore, name, done)
			waitEntraPostgresExpiry(t, ctx, store.SQLiteStore, lease.ExpiresAt)
			if err := blocker.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err := finishEntraPostgresWrite(t, ctx, done); !errors.Is(err, ErrEntraGenerationChanged) {
				t.Fatalf("%s used lease that expired in a lock wait: %v", action, err)
			}
			status, err := store.EntraGraphSyncStatus(ctx, d, now)
			if err != nil || status.RequestID != "sync-request" || status.CompletedAt != nil {
				t.Fatalf("expired lease completed sync: %+v, %v", status, err)
			}
			if action == "publish" {
				session, err := store.ResolveEntraSession(ctx, d, "initial", now)
				if err != nil || session.User == nil || len(session.User.Bindings) != 1 || status.Pending != 1 {
					t.Fatalf("expired lease changed observation or refresh status: %+v %+v, %v", session, status, err)
				}
			}
		})
	}
}

func TestEntraAuthLockHonorsCancellationPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_lock_cancellation")
	peer, name := sourcePeer(t, url, "auth_wait")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	blocker, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if err := lockAuthMutationTablesContext(ctx, blocker); err != nil {
		t.Fatal(err)
	}
	writeCtx, cancelWrite := context.WithCancel(ctx)
	defer cancelWrite()
	done := make(chan error, 1)
	go func() { done <- peer.PublishEntraGraphRefresh(writeCtx, EntraGraphRefresh{}) }()
	waitEntraPostgresLock(t, ctx, store.SQLiteStore, name, done)
	cancelWrite()
	finishCtx, cancelFinish := context.WithTimeout(ctx, 3*time.Second)
	defer cancelFinish()
	if err := finishEntraPostgresWrite(t, finishCtx, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled auth lock wait returned %v", err)
	}
}

func TestEntraLegacyWriteLockHonorsCancellationPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "legacy_lock_cancellation")
	peer, name := sourcePeer(t, url, "legacy_auth_wait")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := store.db.Exec(`INSERT INTO entra_auth_runtime (id) VALUES (?)`, entraRuntimeID); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateDomainHierarchy(&Domain{ID: "locked-domain", Name: "Locked domain"},
		&ApplicationRepository{ID: "locked-repo", DomainID: "locked-domain", Name: "Locked repo"},
		&RepositoryCategory{ID: "locked-category", DomainID: "locked-domain", RepositoryID: "locked-repo", Name: "Locked category"}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, lock string
		write      func(context.Context) error
	}{
		{"runtime", `UPDATE entra_auth_runtime SET generation = generation WHERE id = 'current'`, func(writeCtx context.Context) error {
			_, err := peer.DeleteLegacyUser(writeCtx, 0, "missing")
			return err
		}},
		{"scope", `UPDATE domains SET updated_at = updated_at WHERE id = 'locked-domain'`, func(writeCtx context.Context) error {
			return peer.SaveLegacyUserRoleBinding(writeCtx, 0, &UserRoleBinding{ID: "grant", UserID: "missing", ScopeType: "domain", ScopeID: "locked-domain", Role: "viewer"})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			blocker, err := store.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer blocker.Rollback()
			if _, err := blocker.ExecContext(ctx, test.lock); err != nil {
				t.Fatal(err)
			}
			writeCtx, cancelWrite := context.WithCancel(ctx)
			defer cancelWrite()
			done := make(chan error, 1)
			go func() { done <- test.write(writeCtx) }()
			waitEntraPostgresLock(t, ctx, store.SQLiteStore, name, done)
			cancelWrite()
			finishCtx, cancelFinish := context.WithTimeout(ctx, 3*time.Second)
			defer cancelFinish()
			if err := finishEntraPostgresWrite(t, finishCtx, done); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled legacy %s lock wait returned %v", test.name, err)
			}
		})
	}
}

func TestEntraDomainAndProjectPruneShareLockOrderPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_prune_order")
	peer, name := sourcePeer(t, url, "domain_prune")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := store.CreateDomainHierarchy(&Domain{ID: "empty", Name: "Empty"},
		&ApplicationRepository{ID: "empty-repo", DomainID: "empty", Name: "Empty"},
		&RepositoryCategory{ID: "empty-category", DomainID: "empty", RepositoryID: "empty-repo", Name: "Empty"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveProject(&Project{ID: "other-project", DomainID: DefaultDomainID, CategoryID: DefaultRepositoryCategoryID, Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	account := &ServiceAccount{ID: "mixed", Name: "Mixed scope", KeyHash: "mixed-key", Active: true,
		ProjectRoles: map[string][]string{"other-project": {"viewer"}}, DomainRoles: map[string][]string{"empty": {"viewer"}},
		RepositoryRoles: map[string][]string{"empty-repo": {"viewer"}}}
	if err := store.SaveServiceAccount(account); err != nil {
		t.Fatal(err)
	}
	mapping := &DirectoryRoleMapping{ID: "cross-scope-map", SourceType: "group", ExternalID: "group", Cloud: "public", TenantID: "tenant",
		Grants: []DirectoryRoleGrant{{ID: "domain-grant", ScopeType: "domain", ScopeID: "empty", Role: "viewer"},
			{ID: "project-grant", ScopeType: "project", ScopeID: "other-project", Role: "viewer"}}}
	if seeded, err := store.SeedEntraSettings(ctx, "", entraFixtureSettings, mapping, &AuditEvent{ID: "seed", CreatedAt: time.Now()}); err != nil || !seeded {
		t.Fatalf("seed = %t, %v", seeded, err)
	}
	held := make(chan struct{})
	resume := make(chan struct{})
	var lockOnce, resumeOnce sync.Once
	prior := SetQueryObserver(func(event QueryEvent) {
		if event.Operation == QueryOperationExec && strings.HasPrefix(event.Statement, "LOCK TABLE github_connection_revocations") {
			lockOnce.Do(func() {
				close(held)
				<-resume
			})
		}
	})
	defer SetQueryObserver(prior)
	defer resumeOnce.Do(func() { close(resume) })
	projectDone := make(chan error, 1)
	go func() { projectDone <- store.DeleteProject("other-project") }()
	select {
	case <-held:
	case err := <-projectDone:
		t.Fatalf("project did not acquire the auth fence: %v", err)
	case <-ctx.Done():
		t.Fatal("project auth fence not reached")
	}
	domainDone := make(chan error, 1)
	go func() { domainDone <- peer.DeleteDomain("empty") }()
	waitEntraPostgresLock(t, ctx, store.SQLiteStore, name, domainDone)
	resumeOnce.Do(func() { close(resume) })
	if err := finishEntraPostgresWrite(t, ctx, projectDone); err != nil {
		t.Fatalf("project prune: %v", err)
	}
	if err := finishEntraPostgresWrite(t, ctx, domainDone); err != nil {
		t.Fatalf("domain prune: %v", err)
	}
	remaining, err := store.GetServiceAccount(account.ID)
	if err != nil || len(remaining.ProjectRoles)+len(remaining.DomainRoles)+len(remaining.RepositoryRoles) != 0 {
		t.Fatalf("service-account prune lost a scope removal: %+v, %v", remaining, err)
	}
	// Both scopes were pruned, so the mapping has no grants left and is removed.
	got, err := store.GetDirectoryRoleMapping(ctx, EntraDirectory{Cloud: mapping.Cloud, TenantID: mapping.TenantID}, mapping.ID)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("directory scope prune left an empty mapping: %+v, %v", got, err)
	}
}

func TestEntraSessionQueryHonorsCancellationPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_read_deadline")
	peer, _ := sourcePeer(t, url, "entra_deadline")
	blocker, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.Exec(`LOCK TABLE entra_sessions IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := peer.ResolveEntraSession(ctx, EntraDirectory{}, "blocked", time.Now())
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("session lookup failed for the wrong reason: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("an Entra lookup remained blocked in PostgreSQL after its deadline")
	}
}

func TestEntraMappingReadsConsistentRevisionPostgres(t *testing.T) {
	store, url := newPostgresTestStore(t, "entra_mapping_read")
	peer, _ := sourcePeer(t, url, "entra_mapping_read")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	mapping := &DirectoryRoleMapping{ID: "revision-map", Cloud: "public", TenantID: "tenant", SourceType: "group", ExternalID: "group",
		Grants: []DirectoryRoleGrant{{ID: "old-grant", ScopeType: "global", Role: "viewer"}}}
	now := time.Now().UTC()
	if _, err := store.SeedEntraSettings(ctx, "", entraFixtureSettings, mapping, &AuditEvent{ID: "seed", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	selected := make(chan struct{})
	resume := make(chan struct{})
	var selectedOnce, resumeOnce sync.Once
	prior := SetQueryObserver(func(event QueryEvent) {
		if event.Operation == QueryOperationQueryRow && strings.HasPrefix(event.Statement, "SELECT "+directoryMappingColumns+" FROM directory_role_mappings") {
			selectedOnce.Do(func() {
				close(selected)
				<-resume
			})
		}
	})
	defer SetQueryObserver(prior)
	defer resumeOnce.Do(func() { close(resume) })
	type result struct {
		mapping DirectoryRoleMapping
		err     error
	}
	done := make(chan result, 1)
	go func() {
		got, err := peer.GetDirectoryRoleMapping(ctx, EntraDirectory{Cloud: "public", TenantID: "tenant"}, mapping.ID)
		done <- result{got, err}
	}()
	select {
	case <-selected:
	case <-ctx.Done():
		t.Fatal("did not reach the mapping row read")
	}
	writer, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.Exec(`UPDATE directory_role_mappings SET revision = 2 WHERE id = ?`, mapping.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(`UPDATE directory_role_mapping_grants SET role = 'editor' WHERE mapping_id = ?`, mapping.ID); err != nil {
		t.Fatal(err)
	}
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	resumeOnce.Do(func() { close(resume) })
	select {
	case got := <-done:
		if got.err != nil || got.mapping.Revision != 1 || len(got.mapping.Grants) != 1 || got.mapping.Grants[0].Role != "viewer" {
			t.Fatalf("mapping paired old revision with new grants: %+v, %v", got.mapping, got.err)
		}
	case <-ctx.Done():
		t.Fatal("mapping read did not finish")
	}
}
