//go:build postgres_integration

package storage

import "testing"

// The WP5.6 writer checks (promoted_json_fields_test.go) on PostgreSQL: the
// promoted rows and columns follow each writer, and the readers find them,
// with PostgreSQL's boolean columns and foreign keys.

func TestPostgresScriptDataPoolLinksFollowEveryScriptWriter(t *testing.T) {
	store, _ := newPostgresTestStore(t, "wp56_links")
	seedDataPoolLinkStore(t, store.SQLiteStore)
	exerciseScriptDerivedRowWriters(t, store.SQLiteStore)
}

func TestPostgresRunMonitorJobDerivedColumnsMatchPayload(t *testing.T) {
	t.Run("dynatrace", func(t *testing.T) {
		store, _ := newPostgresTestStore(t, "wp56_dynatrace")
		t.Cleanup(func() { requireAllMonitorJobColumnsMatch(t, store.SQLiteStore, t.Name()+" at its end") })
		exerciseDynatraceDerivedColumns(t, store.SQLiteStore)
	})
	t.Run("elastic", func(t *testing.T) {
		store, _ := newPostgresTestStore(t, "wp56_elastic")
		t.Cleanup(func() { requireAllMonitorJobColumnsMatch(t, store.SQLiteStore, t.Name()+" at its end") })
		exerciseElasticDerivedColumns(t, store.SQLiteStore)
	})
}
