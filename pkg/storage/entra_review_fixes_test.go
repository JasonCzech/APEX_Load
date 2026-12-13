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

// A successful sign-in Graph refresh clears a scheduled failure, makes the user
// due again, never advances attempted_at, and blocks an older in-flight
// scheduled attempt from publishing a stale result over it.
func TestLoginGraphRefreshBookkeeping(t *testing.T) {
	store := newAuthPhase1SQLiteStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	d := EntraDirectory{Generation: 7}
	failedAt, retryAt := now.Add(-time.Minute), now.Add(5*time.Minute)
	for _, id := range []string{"failed", "fresh"} {
		if err := store.SaveUser(&User{ID: id, Subject: id, Active: true, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(`INSERT INTO entra_graph_refreshes (generation, user_id, observation_sequence, attempted_at, next_attempt_at, error_code)
		VALUES (7, 'failed', 1, ?, ?, 'permission_denied')`, failedAt, retryAt); err != nil {
		t.Fatal(err)
	}
	mark := func(userID string, sequence int64) {
		t.Helper()
		tx, err := store.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := markEntraGraphRefreshedAtLogin(ctx, tx, d, userID, []EntraObservation{{Kind: "graph_group", Available: true, Sequence: sequence, IssuedAt: now}}, now); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	read := func(userID string) (seq int64, attempted, next time.Time, code string) {
		t.Helper()
		if err := store.db.QueryRow(`SELECT observation_sequence, attempted_at, next_attempt_at, error_code FROM entra_graph_refreshes
			WHERE generation = 7 AND user_id = ?`, userID).Scan(&seq, &attempted, &next, &code); err != nil {
			t.Fatal(err)
		}
		return
	}
	mark("failed", 3)
	if seq, attempted, next, code := read("failed"); seq != 3 || code != "" || !attempted.Equal(failedAt) || next.After(now) {
		t.Fatalf("failed row after sign-in = seq %d code %q attempted %s next %s", seq, code, attempted, next)
	}
	mark("fresh", 4)
	if seq, attempted, _, code := read("fresh"); seq != 4 || code != "" || !attempted.Equal(entraGraphNeverAttempted) {
		t.Fatalf("new row after sign-in = seq %d code %q attempted %s", seq, code, attempted)
	}
	// An older in-flight scheduled attempt (sequence 2) must not overwrite it.
	if _, err := store.db.Exec(`INSERT INTO entra_graph_refreshes (generation, user_id, observation_sequence, attempted_at, next_attempt_at, error_code)
		VALUES (7, 'failed', 2, ?, ?, 'unavailable') ON CONFLICT(generation, user_id) DO UPDATE SET observation_sequence = excluded.observation_sequence,
		attempted_at = excluded.attempted_at, next_attempt_at = excluded.next_attempt_at, error_code = excluded.error_code
		WHERE entra_graph_refreshes.observation_sequence < excluded.observation_sequence`, now, retryAt); err != nil {
		t.Fatal(err)
	}
	if seq, _, _, code := read("failed"); seq != 3 || code != "" {
		t.Fatalf("stale scheduled publish applied over sign-in: seq %d code %q", seq, code)
	}
}
