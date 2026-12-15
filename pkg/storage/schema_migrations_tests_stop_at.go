package storage

// testsStopAtMigration (121) adds stop_at to tests: an optional wall-clock
// deadline by which the run must finish active load, ramp-down, and any
// post-run resource baseline window.
func testsStopAtMigration() schemaMigration {
	return schemaMigration{
		version: 121,
		name:    "tests-stop-at",
		sqlite: []string{
			`ALTER TABLE tests ADD COLUMN stop_at DATETIME`,
		},
		postgres: []string{
			`ALTER TABLE tests ADD COLUMN stop_at TIMESTAMPTZ`,
		},
	}
}
