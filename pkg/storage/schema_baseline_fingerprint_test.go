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
	pinnedSQLiteBaselineFingerprint   = "31fcf91330662e59aa1f0cc2006e404ad94e4419984660495bb1675b48e86071"
	pinnedPostgresBaselineFingerprint = "295c6bf514cd303710e37e1777a6385147b2f460fc1a1b2714b0374bd0e28d2c"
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
