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
	pinnedSQLiteBaselineFingerprint   = "699a20128e6a9e4cf393411a46f187de0328770b40e68641f91700020498729c"
	pinnedPostgresBaselineFingerprint = "f5e30aaa7859f4e6e128084d9a12e6f5d683d3f00da2f039193a293739587551"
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
