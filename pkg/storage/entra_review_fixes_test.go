package storage

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

// An earlier release stored fmt.Sprint(nil) ("<nil>") for absent optional
// claims. The startup repair clears it for Entra users only.
func TestRepairEntraProfilePlaceholdersClearsOnlyEntraRows(t *testing.T) {
	store := newAuthPhase1SQLiteStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, row := range []struct{ id, subject, provider string }{
		{"entra-user", "entra:tenant:object", "entra"},
		{"legacy-user", "legacy-subject", ""},
	} {
		if _, err := store.db.Exec(`INSERT INTO users (id, subject, email, display_name, active, created_at, updated_at, identity_provider, user_principal_name)
			VALUES (?, ?, '<nil>', '<nil>', TRUE, ?, ?, ?, '<nil>')`, row.id, row.subject, now, now, row.provider); err != nil {
			t.Fatal(err)
		}
	}
	repaired, err := store.RepairEntraProfilePlaceholders(ctx)
	if err != nil || repaired != 3 {
		t.Fatalf("repaired = %d, %v; want 3 columns", repaired, err)
	}
	var email, name, upn string
	if err := store.db.QueryRow(`SELECT email, display_name, user_principal_name FROM users WHERE id = 'entra-user'`).Scan(&email, &name, &upn); err != nil {
		t.Fatal(err)
	}
	if email != "" || name != "" || upn != "" {
		t.Fatalf("entra profile not repaired: %q %q %q", email, name, upn)
	}
	if err := store.db.QueryRow(`SELECT email FROM users WHERE id = 'legacy-user'`).Scan(&email); err != nil || email != "<nil>" {
		t.Fatalf("legacy row changed: %q, %v", email, err)
	}
	if again, err := store.RepairEntraProfilePlaceholders(ctx); err != nil || again != 0 {
		t.Fatalf("repair is not idempotent: %d, %v", again, err)
	}
}

// Every writer of system_settings must keep the Entra auth runtime in step.
func TestSaveSettingAndCASSyncEntraAuthority(t *testing.T) {
	store := newAuthPhase1SQLiteStore(t)
	ctx := context.Background()
	const entraSettings = `{"auth":{"mode":"oidc","provider":"entra","entra_cloud":"public","entra_tenant_id":"tenant","client_id":"client"}}`
	const legacySettings = `{"auth":{"mode":"trusted_headers"}}`
	if err := store.SaveSetting("system_settings", entraSettings); err != nil {
		t.Fatal(err)
	}
	raw, generation, err := store.EntraAuthority(ctx)
	if err != nil || generation < 1 || raw == "" {
		t.Fatalf("SaveSetting did not activate Entra authority: %q, %d, %v", raw, generation, err)
	}
	swapped, err := store.CompareAndSwapSetting("system_settings", entraSettings, legacySettings)
	if err != nil || !swapped {
		t.Fatalf("CAS = %t, %v", swapped, err)
	}
	raw, next, err := store.EntraAuthority(ctx)
	if err != nil || raw != `{"mode":"trusted_headers"}` || next <= generation {
		t.Fatalf("CAS did not sync authority: %q, %d (was %d), %v", raw, next, generation, err)
	}
	if swapped, err := store.CompareAndSwapSetting("system_settings", entraSettings, legacySettings); err != nil || swapped {
		t.Fatalf("stale CAS = %t, %v", swapped, err)
	}
}

// A mapping whose only grants were on a deleted scope must not survive with no
// grants: scoped admins can neither see it (404) nor map the source again (409).
func TestProjectDeleteRemovesMappingsLeftWithoutGrants(t *testing.T) {
	store := newAuthPhase1SQLiteStore(t)
	now := time.Now().UTC()
	for _, id := range []string{"doomed", "kept"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, mapping := range []struct{ id, external string }{{"only-doomed", "group-a"}, {"mixed", "group-b"}} {
		if _, err := store.db.Exec(`INSERT INTO directory_role_mappings (id, cloud, tenant_id, source_type, client_id, external_id, display_name, description)
			VALUES (?, 'public', 'tenant', 'group', '', ?, '', '')`, mapping.id, mapping.external); err != nil {
			t.Fatal(err)
		}
	}
	for _, grant := range []struct{ id, mapping, project string }{
		{"g1", "only-doomed", "doomed"}, {"g2", "mixed", "doomed"}, {"g3", "mixed", "kept"},
	} {
		if _, err := store.db.Exec(`INSERT INTO directory_role_mapping_grants (id, mapping_id, scope_type, scope_id, role) VALUES (?, ?, 'project', ?, 'viewer')`,
			grant.id, grant.mapping, grant.project); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.DeleteProject("doomed"); err != nil {
		t.Fatal(err)
	}
	var exists int
	if err := store.db.QueryRow(`SELECT 1 FROM directory_role_mappings WHERE id = 'only-doomed'`).Scan(&exists); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("empty mapping survived scope deletion: %v", err)
	}
	var grants int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM directory_role_mapping_grants WHERE mapping_id = 'mixed'`).Scan(&grants); err != nil || grants != 1 {
		t.Fatalf("mixed mapping grants = %d, %v; want the surviving grant only", grants, err)
	}
	if _, err := store.GetProject("doomed"); err == nil {
		t.Fatal("project row survived deletion")
	}
}
