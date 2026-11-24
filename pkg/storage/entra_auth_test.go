package storage

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

const entraFixtureSettings = `{"auth":{"mode":"oidc","provider":"entra","entra_cloud":"public","entra_tenant_id":"tenant","client_id":"client"}}`

func TestEntraLegacyWriteGeneration(t *testing.T) {
	testEntraLegacyWriteGeneration(t, newAuthPhase1SQLiteStore(t))
}

func testEntraLegacyWriteGeneration(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	user := &User{ID: "legacy", Subject: "legacy", Active: true, CreatedAt: now, UpdatedAt: now}
	grant := &UserRoleBinding{ID: "legacy-view", UserID: user.ID, ScopeType: "global", Role: "viewer", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveLegacyUserWithRoleBindings(ctx, 0, user, []*UserRoleBinding{grant}); err != nil {
		t.Fatal(err)
	}
	const legacySettings = `{"auth":{"mode":"trusted_headers"}}`
	expected := ""
	for _, raw := range []string{entraFixtureSettings, legacySettings} {
		changed, err := store.CompareAndSwapSettingWithCapacityFence("system_settings", expected, raw, now,
			func(string, []*CapacityReservation) error { return nil })
		if err != nil || !changed {
			t.Fatalf("change provider = %t, %v", changed, err)
		}
		expected = raw
		other := &User{ID: "unexpected", Subject: "unexpected", Active: true, CreatedAt: now, UpdatedAt: now}
		mutation := *user
		mutation.DisplayName = "unexpected update"
		unexpectedGrant := *grant
		unexpectedGrant.ID = "unexpected-editor"
		unexpectedGrant.Role = "editor"
		assertDenied := func(name string, err error) {
			t.Helper()
			if !errors.Is(err, ErrEntraGenerationChanged) {
				t.Errorf("stale %s = %v", name, err)
			}
		}
		assertDenied("create", store.SaveUserAtAuthGeneration(ctx, 0, false, other))
		assertDenied("onboard", store.SaveLegacyUserWithRoleBindings(ctx, 0, other, nil))
		assertDenied("grant", store.SaveLegacyUserRoleBinding(ctx, 0, &unexpectedGrant))
		_, err = store.DeleteLegacyUserRoleBinding(ctx, 0, grant.ID)
		assertDenied("remove grant", err)
		_, err = store.UpdateLegacyUserIfUnchanged(ctx, 0, &mutation, user)
		assertDenied("profile update", err)
		_, err = store.UpdateLegacyUserActive(ctx, 0, user.ID, false, now)
		assertDenied("disable", err)
		_, err = store.BumpLegacyUserSessionEpoch(ctx, 0, user.ID, now)
		assertDenied("session revocation", err)
		_, err = store.DeleteLegacyUser(ctx, 0, user.ID)
		assertDenied("delete", err)
		assertDenied("last seen", store.UpdateLegacyUserIdentitySeen(ctx, 0, user.ID, user.Subject, "unexpected update", "", now, now))
	}
	if unchanged, err := store.GetUser(user.ID); err != nil || !unchanged.Active || unchanged.SessionEpoch != 0 || unchanged.DisplayName != "" || len(unchanged.Bindings) != 1 {
		t.Fatalf("legacy activity changed after cutover: %+v, %v", unchanged, err)
	}
	if _, err := store.GetUser("unexpected"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stale creation persisted: %v", err)
	}
	_, generation, err := store.EntraAuthority(ctx)
	if err != nil || generation != 2 {
		t.Fatalf("rollback generation = %d, %v", generation, err)
	}
	if changed, err := store.UpdateLegacyUserActive(ctx, generation, user.ID, false, now); err != nil || !changed {
		t.Fatalf("legacy mutation under restored provider = %t, %v", changed, err)
	}
	if err := store.UpdateLegacyUserIdentitySeen(ctx, generation, user.ID, user.Subject, "Seen", "", now, now); err != nil {
		t.Fatalf("last-seen update under restored provider: %v", err)
	}
	if err := store.UpdateLegacyUserIdentitySeen(ctx, generation, user.ID, "renamed-subject", "Seen", "", now, now); !errors.Is(err, ErrUserConcurrentChange) {
		t.Fatalf("last-seen update for a changed subject = %v", err)
	}
	if seen, err := store.GetUser(user.ID); err != nil || seen.DisplayName != "Seen" {
		t.Fatalf("last-seen update not persisted: %+v, %v", seen, err)
	}
}

func TestEntraDurableLoginAndRevocation(t *testing.T) {
	testEntraDurableLogin(t, newAuthPhase1SQLiteStore(t))
}

func testEntraDurableLogin(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	mapping := &DirectoryRoleMapping{ID: "group-map", Cloud: "public", TenantID: "tenant", SourceType: "group", ExternalID: "group",
		Grants: []DirectoryRoleGrant{{ID: "grant", ScopeType: "global", Role: "system_admin"}}}
	seeded, err := store.SeedEntraSettings(ctx, "", entraFixtureSettings, mapping, &AuditEvent{
		ID: "seed", Action: "auth.settings.seeded_from_env", Status: "success", CreatedAt: now})
	if err != nil || !seeded {
		t.Fatalf("seed = %t, %v", seeded, err)
	}
	_, gen, err := store.EntraAuthority(ctx)
	if err != nil || gen != 1 {
		t.Fatalf("generation = %d, %v", gen, err)
	}
	d := EntraDirectory{Cloud: "public", TenantID: "tenant", ClientID: "client", Generation: gen}
	attempt := EntraLoginAttempt{StateHash: "state", BrowserHash: "browser", Verifier: "pkce", Nonce: "nonce", Generation: gen, ExpiresAt: now.Add(time.Minute)}
	if err := store.SaveEntraLoginAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ConsumeEntraLoginAttempt(ctx, "state", "wrong", gen, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("wrong browser error = %v", err)
	}
	persisted, err := store.ConsumeEntraLoginAttempt(ctx, "state", "browser", gen, now)
	if err != nil || persisted.Verifier != "pkce" || persisted.Sequence != 1 {
		t.Fatalf("consume = %+v, %v", persisted, err)
	}
	if _, err := store.ConsumeEntraLoginAttempt(ctx, "state", "browser", gen, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("replay error = %v", err)
	}
	expires := now.Add(8 * time.Hour)
	login := EntraLogin{Directory: d, UserID: "alice-user", Subject: "entra:tenant:alice", ObjectID: "alice", SessionHash: "session", AllowJIT: true,
		Now: now, ExpiresAt: expires, Observations: []EntraObservation{{Kind: "token_group", ExternalIDs: []string{"group"},
			Available: true, IssuedAt: now, ExpiresAt: expires, Sequence: persisted.Sequence}}}
	status, err := store.CompleteEntraLogin(ctx, login)
	if err != nil || status != "active" {
		t.Fatalf("complete = %s, %v", status, err)
	}
	resolved, err := store.ResolveEntraSession(ctx, d, "session", now.Add(time.Hour))
	if err != nil || resolved.User == nil || len(resolved.User.Bindings) != 1 || resolved.User.Bindings[0].MappingID != mapping.ID {
		t.Fatalf("resolved = %+v, %v", resolved, err)
	}
	_, err = store.MutateDirectoryRoleMapping(ctx, DirectoryMappingMutation{Directory: d,
		Actor: EntraDirectoryActor{UserID: "alice-user", TokenHash: "session"}, Mapping: DirectoryRoleMapping{ID: mapping.ID},
		ExpectedRevision: 1, Delete: true, Now: now, Event: &AuditEvent{ID: "delete", CreatedAt: now}})
	if !errors.Is(err, ErrDirectorySelfAdmin) && !errors.Is(err, ErrDirectoryLastAdmin) {
		t.Fatalf("last-admin guard = %v", err)
	}
	testEntraDelegatedGrants(t, store, d, now)
	if _, err := store.db.Exec(`UPDATE users SET entra_tenant_id = 'other-tenant' WHERE id = ?`, login.UserID); err != nil {
		t.Fatal(err)
	}
	mismatched := login
	mismatched.SessionHash = "mismatched-identity"
	if status, err := store.CompleteEntraLogin(ctx, mismatched); status != "disabled" || err != nil {
		t.Fatalf("mismatched identity login = %s, %v", status, err)
	}
	if _, err := store.db.Exec(`UPDATE users SET entra_tenant_id = ? WHERE id = ?`, d.TenantID, login.UserID); err != nil {
		t.Fatal(err)
	}
	login.SessionHash = "second-login"
	login.Observations[0].Available = false
	login.Observations[0].Sequence++
	status, err = store.CompleteEntraLogin(ctx, login)
	if err != nil || status != "group_access_unavailable" {
		t.Fatalf("overage = %s, %v", status, err)
	}
	assertEntraAdminLossAudits(t, store, 1)
	login.Observations[0].Available = true
	login.Observations[0].Sequence--
	status, err = store.CompleteEntraLogin(ctx, login)
	if err != nil || status != "no_effective_access" {
		t.Fatalf("old callback restored evidence: %s, %v", status, err)
	}
	resolved, err = store.ResolveEntraSession(ctx, d, "session", now)
	if err != nil || resolved.User != nil || resolved.Status != "no_effective_access" {
		t.Fatalf("old session retained revoked membership: %+v, %v", resolved, err)
	}
	if err := store.AuditEntraAdminAvailability(ctx, gen, now); err != nil {
		t.Fatal(err)
	}
	assertEntraAdminLossAudits(t, store, 1)
	if err := store.RevokeEntraSession(ctx, "session"); err != nil {
		t.Fatal(err)
	}
	resolved, err = store.ResolveEntraSession(ctx, d, "session", now)
	if err != nil || resolved.Status != "revoked" {
		t.Fatalf("revoked session status = %s, %v", resolved.Status, err)
	}
	deleted, err := store.DeleteUserGuardLastAdmin("alice-user")
	if err != nil || !deleted {
		t.Fatalf("offboard = %t, %v", deleted, err)
	}
	status, err = store.CompleteEntraLogin(ctx, login)
	if err != nil || status != "disabled" {
		t.Fatalf("offboarded user restored by JIT: %s, %v", status, err)
	}
}

func assertEntraAdminLossAudits(t *testing.T, store *SQLiteStore, want int) {
	t.Helper()
	events, err := store.ListAuditEvents(AuditEventFilter{Action: "auth.entra.admin_access_lost"})
	if err != nil || len(events) != want {
		t.Fatalf("admin availability audits = %d, want %d: %v", len(events), want, err)
	}
}

func testEntraDelegatedGrants(t *testing.T, store *SQLiteStore, d EntraDirectory, now time.Time) {
	t.Helper()
	ctx := context.Background()
	if err := store.CreateDomainHierarchy(&Domain{ID: "retail", Name: "Retail"},
		&ApplicationRepository{ID: "retail-repo", DomainID: "retail", Name: "Retail"},
		&RepositoryCategory{ID: "retail-category", DomainID: "retail", RepositoryID: "retail-repo", Name: "Retail"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveProject(&Project{ID: "checkout", DomainID: "retail", CategoryID: "retail-category", Name: "Checkout", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	account := &ServiceAccount{ID: "delegate", Name: "Delegate", KeyHash: "delegate-hash", Active: true,
		DomainRoles: map[string][]string{"retail": {"project_admin"}}, Scopes: []string{"service_accounts:manage"}}
	if err := store.SaveServiceAccount(account); err != nil {
		t.Fatal(err)
	}
	actor := EntraDirectoryActor{ServiceAccountID: account.ID, KeyHash: account.KeyHash}
	grant := DirectoryRoleGrant{ID: "project-viewer", ScopeType: "project", ScopeID: "checkout", Role: "viewer"}
	mutation := DirectoryMappingMutation{Directory: d, Actor: actor,
		Mapping: DirectoryRoleMapping{ID: "dept-map", Cloud: d.Cloud, TenantID: d.TenantID, ClientID: d.ClientID,
			SourceType: "app_role", ExternalID: "Checkout.Read", Grants: []DirectoryRoleGrant{grant}}, Now: now,
		Event: &AuditEvent{ID: "dept-create", CreatedAt: now}}
	if _, err := store.MutateDirectoryRoleMapping(ctx, mutation); err != nil {
		t.Fatalf("delegated mapping creation: %v", err)
	}
	binding := EntraUserMutation{Directory: d, Actor: actor, User: &User{ID: "alice-user"},
		Add: []DirectoryRoleGrant{grant}, Now: now, Event: &AuditEvent{ID: "direct-add", CreatedAt: now}}
	direct, err := store.MutateEntraDirectBindings(ctx, binding)
	if err != nil || len(direct) != 1 || direct[0].ID != grant.ID {
		t.Fatalf("add direct binding: %+v, %v", direct, err)
	}
	binding.Add, binding.Remove = nil, []string{grant.ID}
	binding.Event.ID = "direct-remove"
	direct, err = store.MutateEntraDirectBindings(ctx, binding)
	if err != nil || len(direct) != 0 {
		t.Fatalf("remove direct binding: %+v, %v", direct, err)
	}
	if err := store.DeleteProject("checkout"); err != nil {
		t.Fatal(err)
	}
	// The mapping's only grant was on the deleted project, so scope deletion
	// removes the now-empty mapping rather than leaving one no scoped admin can
	// see (404) or re-create (409).
	mapping, err := store.GetDirectoryRoleMapping(ctx, d, mutation.Mapping.ID)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("scope deletion left an empty mapping: %+v, %v", mapping, err)
	}
	if err := store.SaveProject(&Project{ID: "checkout", DomainID: "retail", CategoryID: "retail-category", Name: "Checkout", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	mutation.Mapping.ID, mutation.Event = "dept-map-again", &AuditEvent{ID: "dept-recreate", CreatedAt: now}
	if _, err := store.MutateDirectoryRoleMapping(ctx, mutation); err != nil {
		t.Fatalf("delegated admin could not map the source again after scope deletion: %v", err)
	}
}

func TestEntraGraphObservationExpiry(t *testing.T) {
	ctx := context.Background()
	store := newAuthPhase1SQLiteStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	mapping := &DirectoryRoleMapping{ID: "graph-map", Cloud: "public", TenantID: "tenant", SourceType: "group", ExternalID: "group",
		Grants: []DirectoryRoleGrant{{ID: "grant", ScopeType: "global", Role: "system_admin"}}}
	if _, err := store.SeedEntraSettings(ctx, "", entraFixtureSettings, mapping, &AuditEvent{ID: "seed", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	d := EntraDirectory{Cloud: "public", TenantID: "tenant", ClientID: "client", Generation: 1, GraphEnabled: true}
	login := EntraLogin{Directory: d, UserID: "graph-user", ObjectID: "graph", Subject: "entra:tenant:graph", SessionHash: "graph-session",
		AllowJIT: true, Now: now, ExpiresAt: now.Add(8 * time.Hour), Observations: []EntraObservation{
			{Kind: "graph_group", ExternalIDs: []string{"group"}, Available: true, IssuedAt: now, ExpiresAt: now.Add(45 * time.Minute), Sequence: 1}}}
	if got, err := store.CompleteEntraLogin(ctx, login); err != nil || got != "active" {
		t.Fatalf("graph login = %s, %v", got, err)
	}
	manual, err := store.RequestEntraGraphSync(ctx, 1, "manual-1", now.Add(time.Minute))
	if err != nil || manual != "manual-1" {
		t.Fatalf("manual request = %q, %v", manual, err)
	}
	work, err := store.ListEntraGraphWork(ctx, d, now.Add(2*time.Minute), 0, 10)
	if err != nil || len(work) != 1 {
		t.Fatalf("manual work = %v, %v", work, err)
	}
	if err := store.PublishEntraGraphRefresh(ctx, EntraGraphRefresh{Directory: d, User: work[0], Observation: EntraObservation{Sequence: 2},
		Now: now.Add(2 * time.Minute), RetryAt: now.Add(3 * time.Minute), ErrorCode: "permission_denied"}); err != nil {
		t.Fatal(err)
	}
	status, err := store.EntraGraphSyncStatus(ctx, d, now.Add(5*time.Minute))
	if err != nil || status.Covered != 1 || status.PermissionFailures != 1 || status.Pending != 0 || status.LastSuccessfulRefresh == nil {
		t.Fatalf("graph status = %+v, %v", status, err)
	}
	for _, delta := range []time.Duration{44 * time.Minute, 45 * time.Minute} {
		got, err := store.ResolveEntraSession(ctx, d, "graph-session", now.Add(delta))
		if err != nil || (got.User != nil) != (delta < 45*time.Minute) {
			t.Fatalf("after %v: %+v, %v", delta, got, err)
		}
	}
	// A late worker's local clock can be ahead of the worker that published a
	// group removal. Only the durable sequence orders Graph observations.
	for _, observation := range []EntraObservation{
		{Kind: "graph_group", Available: true, IssuedAt: now.Add(10 * time.Minute), ExpiresAt: now.Add(time.Hour), Sequence: 4},
		{Kind: "graph_group", Available: true, IssuedAt: now.Add(20 * time.Minute), ExpiresAt: now.Add(time.Hour), Sequence: 3, ExternalIDs: []string{"group"}},
	} {
		if err := store.PublishEntraGraphRefresh(ctx, EntraGraphRefresh{Directory: d, User: work[0], Observation: observation,
			Now: now.Add(21 * time.Minute), RetryAt: now.Add(21 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.ResolveEntraSession(ctx, d, "graph-session", now.Add(22*time.Minute))
	if err != nil || got.User != nil || got.Status != "no_effective_access" {
		t.Fatalf("late worker restored old Graph access: %+v, %v", got, err)
	}
	assertEntraAdminLossAudits(t, store, 1)
}

func TestEntraLifecycleFencesAndRollback(t *testing.T) {
	testEntraLifecycleFencesAndRollback(t, newAuthPhase1SQLiteStore(t))
}

func testEntraLifecycleFencesAndRollback(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	event := func(id string) *AuditEvent {
		return &AuditEvent{ID: id, Action: "auth.test", Status: "success", CreatedAt: now}
	}
	mapping := &DirectoryRoleMapping{ID: "admins", Cloud: "public", TenantID: "tenant", SourceType: "group", ExternalID: "admins",
		Grants: []DirectoryRoleGrant{{ID: "mapped-admin", ScopeType: "global", Role: "system_admin"}}}
	if _, err := store.SeedEntraSettings(ctx, "", entraFixtureSettings, mapping, event("seed")); err != nil {
		t.Fatal(err)
	}
	directory := EntraDirectory{Cloud: "public", TenantID: "tenant", ClientID: "client", Generation: 1}
	admin := EntraLogin{Directory: directory, UserID: "entra-admin", Subject: "entra:tenant:admin", ObjectID: "admin",
		SessionHash: "user-session", AllowJIT: true, Now: now, ExpiresAt: now.Add(time.Hour),
		Observations: []EntraObservation{{Kind: "token_group", Available: true, IssuedAt: now, ExpiresAt: now.Add(time.Hour), Sequence: 1, ExternalIDs: []string{"admins"}}}}
	if got, err := store.CompleteEntraLogin(ctx, admin); err != nil || got != "active" {
		t.Fatalf("Entra admin login = %q, %v", got, err)
	}
	recovery := &ServiceAccount{ID: "recovery", Name: "Recovery", KeyHash: "recovery-key", Active: true,
		GlobalRoles: []string{"system_admin"}, Scopes: []string{"service_accounts:manage"}}
	if err := store.SaveServiceAccount(recovery); err != nil {
		t.Fatal(err)
	}
	recoveryActor := EntraDirectoryActor{ServiceAccountID: recovery.ID, KeyHash: recovery.KeyHash}
	legacy := &User{ID: "legacy-admin", Subject: "legacy-admin", Active: true, CreatedAt: now, UpdatedAt: now}
	legacyGrant := &UserRoleBinding{ID: "legacy-direct", UserID: legacy.ID, ScopeType: "global", Role: "system_admin", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveUserWithRoleBindings(legacy, []*UserRoleBinding{legacyGrant}); err != nil {
		t.Fatal(err)
	}
	createRecoveryAdmin := EntraUserMutation{Directory: directory, Actor: recoveryActor, User: &User{ID: "other-admin", Active: true},
		ObjectID: "other", Add: []DirectoryRoleGrant{{ID: "other-direct", ScopeType: "global", Role: "system_admin"}}, Now: now, Event: event("other")}
	if err := store.OnboardEntraUser(ctx, createRecoveryAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MutateDirectoryRoleMapping(ctx, DirectoryMappingMutation{Directory: directory, Actor: recoveryActor,
		Mapping: DirectoryRoleMapping{ID: mapping.ID}, ExpectedRevision: 1, Delete: true, Now: now, Event: event("remove-admin")}); err != nil {
		t.Fatal(err)
	}
	if err := store.MutateEntraUserLifecycle(ctx, EntraUserLifecycleMutation{Directory: directory, Actor: EntraDirectoryActor{UserID: admin.UserID, TokenHash: admin.SessionHash},
		Action: EntraUserDisable, UserID: legacy.ID, Event: event("stale-admin")}); !errors.Is(err, ErrDirectoryForbidden) {
		t.Fatalf("formerly authorized actor mutated user after revocation: %v", err)
	}
	if err := store.MutateEntraUserLifecycle(ctx, EntraUserLifecycleMutation{Directory: directory, Actor: recoveryActor,
		Action: EntraUserDisable, UserID: createRecoveryAdmin.User.ID, Event: event("last-admin")}); !errors.Is(err, ErrDirectoryLastAdmin) {
		t.Fatalf("disabled sole Entra administrator: %v", err)
	}
	if err := store.MutateEntraUserLifecycle(ctx, EntraUserLifecycleMutation{Directory: directory, Actor: recoveryActor,
		Action: EntraUserDisable, UserID: legacy.ID, Event: event("disable-legacy")}); err != nil {
		t.Fatalf("dormant legacy admin failed Entra availability check: %v", err)
	}
	if err := store.MutateEntraUserLifecycle(ctx, EntraUserLifecycleMutation{Directory: directory, Actor: recoveryActor,
		Action: EntraUserEnable, UserID: legacy.ID, Event: event("enable-legacy")}); err != nil {
		t.Fatal(err)
	}
	reserved := &User{ID: "reserved", Subject: " EnTrA:tenant:reserved ", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveUser(reserved); !errors.Is(err, ErrReservedEntraIdentity) {
		t.Fatalf("generic user creation claimed the reserved namespace: %v", err)
	}
	if err := store.SaveUserWithRoleBindings(reserved, nil); !errors.Is(err, ErrReservedEntraIdentity) {
		t.Fatalf("generic user onboarding claimed the reserved namespace: %v", err)
	}
	if err := store.SaveUser(&User{ID: admin.UserID, Subject: "legacy-overwrite", Active: true, CreatedAt: now, UpdatedAt: now}); !errors.Is(err, ErrReservedEntraIdentity) {
		t.Fatalf("generic upsert renamed a linked identity: %v", err)
	}
	const legacySettings = `{"auth":{"mode":"trusted_headers"}}`
	if updated, err := store.CompareAndSwapSettingWithCapacityFence("system_settings", entraFixtureSettings, legacySettings, now,
		func(string, []*CapacityReservation) error { return nil }); err != nil || !updated {
		t.Fatalf("rollback settings = %v, %v", updated, err)
	}
	if count, err := store.CountActiveGlobalRoleHolders("system_admin"); err != nil || count != 1 {
		t.Fatalf("rollback counted dormant Entra administrator: %d, %v", count, err)
	}
	if deleted, err := store.DeleteUserGuardLastAdmin(legacy.ID); err != nil || deleted {
		t.Fatalf("rollback allowed deletion of only legacy admin: %v, %v", deleted, err)
	}
	if err := store.DeleteUser(admin.UserID); err != nil {
		t.Fatal(err)
	}
	if updated, err := store.CompareAndSwapSettingWithCapacityFence("system_settings", legacySettings, entraFixtureSettings, now,
		func(string, []*CapacityReservation) error { return nil }); err != nil || !updated {
		t.Fatalf("reactivate Entra settings = %v, %v", updated, err)
	}
	_, generation, err := store.EntraAuthority(ctx)
	if err != nil {
		t.Fatal(err)
	}
	admin.Directory.Generation = generation
	if status, err := store.CompleteEntraLogin(ctx, admin); err != nil || status != "disabled" {
		t.Fatalf("generic deletion missed the Entra tombstone: %q, %v", status, err)
	}
}
