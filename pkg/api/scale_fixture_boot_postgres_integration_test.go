//go:build postgres_integration

package api

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/internal/pgtest"
	"github.com/jasonczech/apexload/pkg/internal/scalefixture"
	"github.com/jasonczech/apexload/pkg/storage"
)

// PostgreSQL twin of scale_fixture_boot_test.go:
//
//	APEXLOAD_TEST_POSTGRES_URL='postgres://...' APEXLOAD_SCALE_FIXTURE=M go test -timeout 0 \
//		-tags postgres_integration ./pkg/api -run '^$' -bench BenchmarkScaleFixtureBootPostgres -benchtime 5x

func newPostgresScaleBootFixture(tb testing.TB, size scalefixture.Size) *scaleBootFixture {
	tb.Helper()
	scopedURL, _ := pgtest.NewSchema(tb, "api_boot_"+strings.ToLower(size.Name))
	open := func() (storage.Store, error) {
		return storage.NewPostgresStore(scopedURL, storage.StoreConnectionOptions{}, false)
	}
	// After a bulk load autovacuum would vacuum and analyze these tables.
	// PARALLEL 0 avoids dynamic shared memory (64 MB in a default container).
	settle := func(db *sql.DB) error {
		for _, table := range scalefixture.Tables() {
			if _, err := db.Exec(`VACUUM (ANALYZE, PARALLEL 0) ` + table); err != nil {
				return err
			}
		}
		return nil
	}
	return newScaleBootFixture(tb, size, open, "pgx", scopedURL, scalefixture.Postgres, settle)
}

// TestScaleFixtureBootSmokePostgres boots and reloads once over S.
func TestScaleFixtureBootSmokePostgres(t *testing.T) {
	quietScaleBoot(t)
	runScaleBootSmoke(t, newPostgresScaleBootFixture(t, scalefixture.Small))
}

// BenchmarkScaleFixtureBootPostgres seeds the APEXLOAD_SCALE_FIXTURE size
// once in an isolated schema and times boot and scenario reload.
func BenchmarkScaleFixtureBootPostgres(b *testing.B) {
	size, set, err := scalefixture.SizeFromEnv()
	if err != nil {
		b.Fatal(err)
	}
	if !set {
		b.Skip(scalefixture.EnvSize + " is not set (S, M or L)")
	}
	scalefixture.RequireTimeBudget(b, size.BenchmarkBudget())
	quietScaleBoot(b)
	runScaleBootBenchmarks(b, newPostgresScaleBootFixture(b, size))
}
