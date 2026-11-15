package storage

import (
	"database/sql"
	"strings"
	"testing"
)

func TestSchemaReleaseFingerprintIsCurrent(t *testing.T) {
	want := currentSchemaRelease().Fingerprint
	if got := schemaConvergenceFingerprint(); got != want {
		t.Fatalf("schema convergence fingerprint = %s, want %s; append a schema release before accepting schema changes", got, want)
	}
}

func TestSQLiteSchemaStatusRecordsConvergenceIdempotently(t *testing.T) {
	path := t.TempDir() + "/schema-status.db"
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatalf("schema status: %v", err)
	}
	if status.CurrentVersion != currentSchemaRelease().Version || status.AppliedVersion != currentSchemaRelease().Version || len(status.Applied) != len(schemaReleases) || len(status.Pending) != 0 {
		t.Fatalf("schema status after init = %#v", status)
	}
	firstAppliedAt := status.Applied[0].AppliedAt
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	reopened, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	reopenedStatus, err := reopened.SchemaStatus()
	if err != nil {
		t.Fatalf("schema status after reopen: %v", err)
	}
	if len(reopenedStatus.Applied) != len(schemaReleases) || !reopenedStatus.Applied[0].AppliedAt.Equal(firstAppliedAt) {
		t.Fatalf("idempotent reopen changed ledger: first=%#v reopened=%#v", status, reopenedStatus)
	}
}

func TestConfiguredStoreExposesSchemaStatus(t *testing.T) {
	store, err := NewConfiguredStore(StoreConfig{Backend: StoreBackendSQLite, SQLitePath: t.TempDir() + "/configured.db"})
	if err != nil {
		t.Fatalf("configured store: %v", err)
	}
	defer store.Close()
	provider, ok := store.(SchemaStatusProvider)
	if !ok {
		t.Fatalf("configured store %T does not expose schema status", store)
	}
	status, err := provider.SchemaStatus()
	if err != nil || status.AppliedVersion != currentSchemaRelease().Version {
		t.Fatalf("configured schema status = %#v, %v", status, err)
	}
	info := store.(BackendInfoProvider).BackendInfo()
	if info.MigrationVersion != currentSchemaVersionLabel() {
		t.Fatalf("backend migration version = %q, want %q", info.MigrationVersion, currentSchemaVersionLabel())
	}
}

func TestProductionTrafficSnapshotReleaseUpgradesPriorProfileRelease(t *testing.T) {
	path := t.TempDir() + "/traffic-profile-v5.db"
	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	if _, err := raw.Exec(schemaMigrationLedgerDDL); err != nil {
		t.Fatalf("create ledger: %v", err)
	}
	prior := schemaReleases[4]
	if _, err := raw.Exec(`INSERT INTO schema_migrations (version, name, fingerprint, applied_at) VALUES (?, ?, ?, CURRENT_TIMESTAMP)`, prior.Version, prior.Name, prior.Fingerprint); err != nil {
		t.Fatalf("seed prior release: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("upgrade prior traffic-profile release: %v", err)
	}
	defer store.Close()
	status, err := store.SchemaStatus()
	if err != nil || status.AppliedVersion != currentSchemaRelease().Version || len(status.Pending) != 0 {
		t.Fatalf("upgraded status = %#v, %v", status, err)
	}
}

func TestSchemaLedgerRejectsNewerAndChangedReleases(t *testing.T) {
	tests := []struct {
		name        string
		version     int
		releaseName string
		fingerprint string
		wantError   string
	}{
		{name: "newer", version: currentSchemaRelease().Version + 1, releaseName: "future", fingerprint: "future", wantError: "newer than supported"},
		{name: "changed", version: 1, releaseName: "changed", fingerprint: "changed", wantError: "identity mismatch"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := t.TempDir() + "/ledger.db"
			raw, err := sql.Open("sqlite", sqliteDSN(path))
			if err != nil {
				t.Fatalf("open raw db: %v", err)
			}
			if _, err := raw.Exec(schemaMigrationLedgerDDL); err != nil {
				t.Fatalf("create ledger: %v", err)
			}
			if _, err := raw.Exec(`INSERT INTO schema_migrations (version, name, fingerprint, applied_at) VALUES (?, ?, ?, CURRENT_TIMESTAMP)`, test.version, test.releaseName, test.fingerprint); err != nil {
				t.Fatalf("seed ledger: %v", err)
			}
			if err := raw.Close(); err != nil {
				t.Fatalf("close raw db: %v", err)
			}
			_, err = NewSQLiteStore(path)
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("NewSQLiteStore error = %v, want %q", err, test.wantError)
			}
		})
	}
}

func TestBrowserSchemaPreservesPublishedAuthoringRelease(t *testing.T) {
	path := t.TempDir() + "/authoring-v72.db"
	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(schemaMigrationLedgerDDL); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO schema_migrations (version, name, fingerprint, applied_at) VALUES (72, 'authoring-receipt-original-outcomes', '3a95b9a7636dfe578c7ea62353c9604d1c772c9ca54d0bfeee61ecfd7f39f9c5', CURRENT_TIMESTAMP)`); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	status, err := store.SchemaStatus()
	if err != nil || status.AppliedVersion != currentSchemaRelease().Version || len(status.Pending) != 0 {
		t.Fatal(status, err)
	}
}

// A controller built before partial runtime override rows existed must not
// start against a database this build opened: it would read
// override_fields rows as whole-section rows and wipe what they leave out.
func TestControllerBeforePartialOverrideRowsRefusesADatabaseThatMayHoldThem(t *testing.T) {
	marker := -1
	for index, release := range schemaReleases {
		if release.Name == partialRuntimeOverrideRowsPhase {
			marker = index
		}
	}
	if marker < 0 {
		t.Fatalf("no schema release named %q", partialRuntimeOverrideRowsPhase)
	}
	path := t.TempDir() + "/partial-rows.db"
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("open with the current build: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	current := schemaReleases
	schemaReleases = append([]schemaRelease(nil), current[:marker]...)
	defer func() { schemaReleases = current }()
	if _, err := NewSQLiteStore(path); err == nil || !strings.Contains(err.Error(), "newer than supported") {
		t.Fatalf("a pre-release controller opened the database: %v", err)
	}
}
