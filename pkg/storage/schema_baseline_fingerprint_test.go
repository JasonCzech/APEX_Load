package storage

import "testing"

// The baseline fingerprints, pinned. Every database at the baseline records
// its dialect's fingerprint in schema_migrations, and a start refuses one
// whose fingerprint differs (fingerprint_mismatch): any change to a baseline
// statement outside whitespace (a renamed constraint, a reordered column)
// would make every
// existing version-100 database refuse to start. Until the baseline is
// sealed (WP3.7) an edit is allowed but must be deliberate: update these
// constants in the same change and say in it that development databases
// built from the earlier draft must be recreated. After the seal, a schema
// change is a migration (WP3.2), never an edit of the baseline.
const (
	pinnedSQLiteBaselineFingerprint   = "b8c9b00aeae1dffc397f3218ddff5c20df7d503804f45da80606f4840ffc2baf"
	pinnedPostgresBaselineFingerprint = "321009ac1e115be5391a82a2100112030ee01a9d3584578e51d7555479b4236d"
)

func TestBaselineFingerprintsArePinned(t *testing.T) {
	for dialect, pinned := range map[storeDialect]string{
		storeDialectSQLite:   pinnedSQLiteBaselineFingerprint,
		storeDialectPostgres: pinnedPostgresBaselineFingerprint,
	} {
		if got := baselineFingerprint(dialect); got != pinned {
			t.Errorf("the %s baseline fingerprint changed from %s to %s: every database at the baseline would now be refused. "+
				"Add a migration (WP3.2) or a new baseline: before the seal, update the pinned value on purpose and recreate development databases", dialect, pinned, got)
		}
	}
}
