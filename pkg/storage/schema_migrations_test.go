package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSQLiteSchemaStatusRecordsTheBaselineOnce(t *testing.T) {
	path := t.TempDir() + "/schema-status.db"
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatalf("schema status: %v", err)
	}
	releases := schemaReleasesFor(storeDialectSQLite)
	head := releases[len(releases)-1]
	if status.CurrentVersion != head.Version || status.AppliedVersion != head.Version || len(status.Applied) != len(releases) || len(status.Pending) != 0 {
		t.Fatalf("schema status after init = %#v", status)
	}
	for i, release := range releases {
		if row := status.Applied[i]; row.Version != release.Version || row.Name != release.Name || row.Fingerprint != release.Fingerprint {
			t.Fatalf("ledger row %d = %#v, want %#v", i, row, release)
		}
	}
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
	if len(reopenedStatus.Applied) != len(status.Applied) {
		t.Fatalf("reopen changed ledger row count: first=%#v reopened=%#v", status, reopenedStatus)
	}
	for i := range status.Applied {
		if !reopenedStatus.Applied[i].AppliedAt.Equal(status.Applied[i].AppliedAt) {
			t.Fatalf("reopen changed ledger row %d AppliedAt: first=%#v reopened=%#v", i, status, reopenedStatus)
		}
	}
}

func TestBaselineFingerprintsDifferByDialect(t *testing.T) {
	sqlite, postgres := baselineFingerprint(storeDialectSQLite), baselineFingerprint(storeDialectPostgres)
	if len(sqlite) != 64 || len(postgres) != 64 || sqlite == postgres {
		t.Fatalf("baseline fingerprints sqlite=%q postgres=%q", sqlite, postgres)
	}
	if again := computeBaselineFingerprint(storeDialectSQLite); again != sqlite {
		t.Fatalf("baseline fingerprint is not deterministic: %s then %s", sqlite, again)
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
	head := currentSchemaRelease(storeDialectSQLite)
	if err != nil || status.AppliedVersion != head.Version {
		t.Fatalf("configured schema status = %#v, %v", status, err)
	}
	info := store.(BackendInfoProvider).BackendInfo()
	wantLabel := fmt.Sprintf("apexload.schema.v%d", head.Version)
	if info.MigrationVersion != currentSchemaVersionLabel() || info.MigrationVersion != wantLabel {
		t.Fatalf("backend migration version = %q, want %q / %q", info.MigrationVersion, currentSchemaVersionLabel(), wantLabel)
	}
}

// TestSchemaLedgerRejectsNewerAndChangedReleases covers the ledger rows the
// baseline tests do not: a version above this build's and a baseline row
// whose name changed.
func TestSchemaLedgerRejectsNewerAndChangedReleases(t *testing.T) {
	head := currentSchemaRelease(storeDialectSQLite).Version
	tests := []struct {
		name        string
		version     int
		releaseName string
		fingerprint string
		wantError   string
	}{
		{name: "newer", version: head + 1, releaseName: "future", fingerprint: "future", wantError: fmt.Sprintf("newer than supported version %d", head)},
		{name: "changed", version: baselineSchemaVersion, releaseName: "changed", fingerprint: baselineFingerprint(storeDialectSQLite), wantError: "identity mismatch"},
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
			if err == nil || !errors.Is(err, ErrSchemaStartRefused) || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("NewSQLiteStore error = %v, want %q", err, test.wantError)
			}
		})
	}
}
