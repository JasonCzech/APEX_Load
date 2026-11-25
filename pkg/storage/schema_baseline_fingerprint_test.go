package storage

import (
	"fmt"
	"strings"
	"testing"
)

// The baseline is sealed (data-model remediation WP3.7, owner decision D7:
// sealed after the last Phase 4 and Phase 5 schema change merged). Every
// database at the baseline records its dialect's fingerprint in
// schema_migrations, and a start refuses one whose fingerprint differs
// (fingerprint_mismatch), so any change to what feeds baselineFingerprint
// (schemaCreateTableStatementsFor, schemaIndexes, the baseline's triggers,
// trigger functions, insertion-order sequences and PostgreSQL foreign keys,
// or rewriteSQL's output for them) outside whitespace would make every
// installed version-100 database refuse to start. These values are never
// updated: a schema change is a migration from version 101 (schemaMigrations
// in schema_migration_runner.go; AGENTS.md "Schema Changes").
const (
	sealedSQLiteBaselineFingerprint   = "b8c9b00aeae1dffc397f3218ddff5c20df7d503804f45da80606f4840ffc2baf"
	sealedPostgresBaselineFingerprint = "321009ac1e115be5391a82a2100112030ee01a9d3584578e51d7555479b4236d"
)

var sealedBaselineFingerprints = map[storeDialect]string{
	storeDialectSQLite:   sealedSQLiteBaselineFingerprint,
	storeDialectPostgres: sealedPostgresBaselineFingerprint,
}

// sealedBaselineFingerprintProblem is the failure of TestBaselineFingerprintIsFrozen
// for one dialect ("" when got is the sealed fingerprint).
func sealedBaselineFingerprintProblem(dialect storeDialect, got string) string {
	sealed := sealedBaselineFingerprints[dialect]
	if got == sealed {
		return ""
	}
	return fmt.Sprintf("the %s baseline (schema version 100) is sealed, and its fingerprint changed from %s to %s: "+
		"every installed database at the baseline would now be refused (fingerprint_mismatch). "+
		"Revert the edit to the baseline (schemaCreateTableStatementsFor, schemaIndexes, baseline triggers, functions, "+
		"sequences or foreign keys) and make the change a migration instead: append a schemaMigration from version %d "+
		"to schemaMigrations (pkg/storage/schema_migration_runner.go) and pin it in pinnedSchemaMigrationFingerprints, "+
		"as AGENTS.md \"Schema Changes\" describes. Never update the sealed value",
		dialect, sealed, got, firstSchemaMigrationVersion)
}

func TestBaselineFingerprintIsFrozen(t *testing.T) {
	for _, dialect := range []storeDialect{storeDialectSQLite, storeDialectPostgres} {
		if problem := sealedBaselineFingerprintProblem(dialect, baselineFingerprint(dialect)); problem != "" {
			t.Error(problem)
		}
	}
}

// TestBaselineFingerprintIsFrozenCatchesABaselineEdit is the negative
// control: one index added to the baseline changes each dialect's
// fingerprint, and the frozen check then fails with the sealed message,
// which points at the migration registry and AGENTS.md.
func TestBaselineFingerprintIsFrozenCatchesABaselineEdit(t *testing.T) {
	edit := append(append([]schemaIndex(nil), schemaIndexes...), schemaIndex{
		name:  "idx_scripts_seal_probe",
		query: `CREATE INDEX IF NOT EXISTS idx_scripts_seal_probe ON scripts(name)`,
	})
	for _, dialect := range []storeDialect{storeDialectSQLite, storeDialectPostgres} {
		if unedited := computeBaselineFingerprintWithIndexes(dialect, schemaIndexes); unedited != baselineFingerprint(dialect) {
			t.Fatalf("%s: fingerprinting with the baseline's own indexes gives %s, the baseline is %s", dialect, unedited, baselineFingerprint(dialect))
		}
		edited := computeBaselineFingerprintWithIndexes(dialect, edit)
		if edited == sealedBaselineFingerprints[dialect] {
			t.Fatalf("an added baseline index left the %s fingerprint unchanged", dialect)
		}
		problem := sealedBaselineFingerprintProblem(dialect, edited)
		for _, want := range []string{"is sealed", "schemaMigrations", "schema_migration_runner.go", "from version 101",
			"pinnedSchemaMigrationFingerprints", `AGENTS.md "Schema Changes"`, "Never update the sealed value"} {
			if !strings.Contains(problem, want) {
				t.Errorf("%s: the sealed message lacks %q: %s", dialect, want, problem)
			}
		}
		if strings.Contains(problem, "recreate") {
			t.Errorf("%s: the sealed message still tells developers to recreate databases: %s", dialect, problem)
		}
	}
}
