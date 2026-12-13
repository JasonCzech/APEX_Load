package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEntraOfflineRecoverySQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth recovery #1.db")
	initialized, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := initialized.Close(); err != nil {
		t.Fatal(err)
	}
	testEntraOfflineRecovery(t, StoreConfig{Backend: StoreBackendSQLite, SQLitePath: path})
}

func TestEntraOfflineRecoveryDoesNotInitializeSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	config := StoreConfig{Backend: StoreBackendSQLite, SQLitePath: path}
	if store, err := OpenEntraRecoveryStore(t.Context(), config); err == nil {
		_ = store.Close()
		t.Fatal("recovery opened a missing database")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery altered the missing path: %v", err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if store, err := OpenEntraRecoveryStore(t.Context(), config); err == nil {
		_ = store.Close()
		t.Fatal("recovery initialized an empty database")
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() != 0 {
		t.Fatalf("empty database changed: %v, %v", info, err)
	}
}

// The SQLite recovery open makes the start's own read-only decision first:
// a pre-baseline database (a rollback-journal file here) is refused and
// left unchanged, never opened read-write.
func TestEntraOfflineRecoveryRefusesADatabaseTheStartRefuses(t *testing.T) {
	path := rollbackPreBaselineDatabase(t)
	before := sqliteFileState(t, path)
	if store, err := OpenEntraRecoveryStore(t.Context(), StoreConfig{Backend: StoreBackendSQLite, SQLitePath: path}); err == nil {
		_ = store.Close()
		t.Fatal("recovery opened a pre-baseline database")
	}
	if !sqliteStatesEqual(before, sqliteFileState(t, path)) {
		t.Fatal("the refused database changed")
	}
}

func testEntraOfflineRecovery(t *testing.T, config StoreConfig) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	store, err := OpenEntraRecoveryStore(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC()
	expires := now.Add(time.Hour)
	const original = `{"unrelated":{"retained":true},"auth":{"mode":"oidc","provider":"entra","entra_cloud":"public","entra_tenant_id":"tenant","client_id":"client"}}`
	const replacement = `{"unrelated":{"retained":true},"auth":{"mode":"trusted_headers"}}`
	if seeded, err := store.SeedEntraSettings(ctx, "", original, nil, &AuditEvent{ID: "seed", Action: "auth.settings.seeded_from_env", CreatedAt: now}); err != nil || !seeded {
		t.Fatalf("seed = %t, %v", seeded, err)
	}
	account := &ServiceAccount{ID: "recovery", Name: "Offline recovery", KeyHash: "fixture-hash", Active: true,
		GlobalRoles: []string{"system_admin"}, Scopes: []string{"settings:manage"}, CreatedAt: now, UpdatedAt: now, ExpiresAt: &expires}
	audit := &AuditEvent{ID: "seed", Action: "auth.entra.offline_recovery", CreatedAt: now}
	if err := store.RecoverEntraAuth(ctx, original, replacement, 1, account, audit); err == nil {
		t.Fatal("duplicate audit ID did not reject recovery")
	}
	if _, err := store.GetServiceAccount(account.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("failed recovery persisted account: %v", err)
	}
	if raw, err := store.GetSettingContext(ctx, "system_settings"); err != nil || raw != original {
		t.Fatalf("failed recovery changed settings: %q, %v", raw, err)
	}
	if _, generation, err := store.EntraAuthority(ctx); err != nil || generation != 1 {
		t.Fatalf("failed recovery changed generation: %d, %v", generation, err)
	}
	audit.ID = "recovered"
	if err := store.RecoverEntraAuth(ctx, original, replacement, 0, account, audit); err == nil {
		t.Fatal("recovery allowed a missing generation")
	}
	if err := store.RecoverEntraAuth(ctx, original, replacement, 2, account, audit); !errors.Is(err, ErrEntraGenerationChanged) {
		t.Fatalf("recovery did not reject stale authority: %v", err)
	}
	// --controllers-stopped is verified: a live controller lease refuses recovery.
	if _, err := store.db.ExecContext(ctx, `INSERT INTO scheduler_leases (name, owner_id, generation, acquired_at, expires_at, updated_at)
		VALUES ('controller-execution-leader', 'live-replica', 1, ?, ?, ?)`, now, now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if err := store.RecoverEntraAuth(ctx, original, replacement, 1, account, audit); !errors.Is(err, ErrEntraRecoveryControllersRunning) {
		t.Fatalf("recovery ran while a controller held a lease: %v", err)
	}
	if raw, err := store.GetSettingContext(ctx, "system_settings"); err != nil || raw != original {
		t.Fatalf("refused recovery changed settings: %q, %v", raw, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = ? WHERE name = 'controller-execution-leader'`, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := store.RecoverEntraAuth(ctx, original, replacement, 1, account, audit); err != nil {
		t.Fatal(err)
	}
	if raw, err := store.GetSettingContext(ctx, "system_settings"); err != nil || raw != replacement {
		t.Fatalf("successful recovery settings: %q, %v", raw, err)
	}
	if raw, generation, err := store.EntraAuthority(ctx); err != nil || generation != 2 || raw != `{"mode":"trusted_headers"}` {
		t.Fatalf("successful recovery authority: %q, %d, %v", raw, generation, err)
	}
	if seeded, err := store.EntraSettingsSeeded(ctx); err != nil || !seeded {
		t.Fatalf("recovery changed seed marker: %t, %v", seeded, err)
	}
	if key, err := store.GetServiceAccountByKeyHash(account.KeyHash); err != nil || key.ID != account.ID || key.ExpiresAt == nil {
		t.Fatalf("recovery account missing or incorrect: %v", err)
	}
	if events, err := store.ListAuditEvents(AuditEventFilter{Action: audit.Action}); err != nil || len(events) != 1 {
		t.Fatalf("recovery audit events = %d, %v", len(events), err)
	}
}
