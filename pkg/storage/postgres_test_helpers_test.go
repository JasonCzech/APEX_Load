//go:build postgres_integration

package storage

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/internal/pgtest"
)

// newPostgresTestSchema is the shared PostgreSQL schema helper for new
// integration tests (data-model remediation WP0.2; older tests keep their own
// helpers). It creates apexload_test_<label>_<nanos>, returns the
// APEXLOAD_TEST_POSTGRES_URL scoped to it through search_path, skips when the
// variable is unset, and drops the schema with everything in it when tb ends,
// pass or fail.
func newPostgresTestSchema(tb testing.TB, label string) string {
	tb.Helper()
	scopedURL, _ := pgtest.NewSchema(tb, label)
	return scopedURL
}

// newPostgresTestStore opens a store on a fresh schema from
// newPostgresTestSchema and closes it before the schema is dropped.
func newPostgresTestStore(tb testing.TB, label string) (*PostgresStore, string) {
	tb.Helper()
	scopedURL := newPostgresTestSchema(tb, label)
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if err != nil {
		tb.Fatalf("open PostgreSQL store: %v", err)
	}
	tb.Cleanup(func() { _ = store.Close() })
	return store, scopedURL
}
