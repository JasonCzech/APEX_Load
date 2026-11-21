package api

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/scalefixture"
	"github.com/jasonczech/apexload/pkg/internal/testlog"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Boot-path benchmarks of data-model remediation WP0.2 over the seeded-volume
// fixture (pkg/internal/scalefixture; the storage benchmarks share it):
//
//	APEXLOAD_SCALE_FIXTURE=M go test ./pkg/api -run '^$' -timeout 0 \
//		-bench BenchmarkScaleFixtureBootSQLite -benchtime 5x
//
// Pass -timeout 0: a go test timeout panics and skips the cleanup that drops
// the fixture, so the benchmarks refuse to start under a deadline shorter
// than Size.BenchmarkBudget.
//
// Boot is NewTestRunner on a stored database: script and scenario load, then
// loadStoredTests over every run. The runner joins as an HA follower (an
// execution leadership that has not acquired the lease), so boot reads
// exactly what a leader reads but never reconciles the fixture's active runs
// to FAILED, and every iteration boots the same database. ScenarioReload is
// reloadStoredScenarios, the full library refresh a follower and the HA
// scheduler sweep run. TestScaleFixtureBootSmoke runs both once at S in every
// ordinary `go test`.

type scaleBootFixture struct {
	store storage.Store
	seed  *scalefixture.Fixture
}

// newScaleBootFixture creates the schema with open, seeds it through a raw
// connection, then opens the store the benchmarks use. That first open runs
// the boot backfills a real database has already run, so iterations boot a
// current database.
func newScaleBootFixture(tb testing.TB, size scalefixture.Size, open func() (storage.Store, error), driver, dsn string, dialect scalefixture.Dialect, settle func(*sql.DB) error) *scaleBootFixture {
	tb.Helper()
	created, err := open()
	if err != nil {
		tb.Fatalf("create schema: %v", err)
	}
	if err := created.Close(); err != nil {
		tb.Fatal(err)
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		tb.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	seed, err := scalefixture.Seed(ctx, db, dialect, size)
	if err != nil {
		tb.Fatalf("seed %s scale fixture: %v", size.Name, err)
	}
	store, err := open()
	if err != nil {
		tb.Fatalf("open seeded store: %v", err)
	}
	tb.Cleanup(func() { _ = store.Close() })
	if settle != nil {
		if err := settle(db); err != nil {
			tb.Fatal(err)
		}
	}
	tb.Logf("%s scale fixture %s seeded in %s", dialect, size.Name, seed.SeedDuration.Round(time.Millisecond))
	return &scaleBootFixture{store: store, seed: seed}
}

func newSQLiteScaleBootFixture(tb testing.TB, size scalefixture.Size) *scaleBootFixture {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "scale.db")
	return newScaleBootFixture(tb, size, func() (storage.Store, error) { return storage.NewSQLiteStore(path) },
		"sqlite", path+"?_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)", scalefixture.SQLite, nil)
}

// quietScaleBoot discards the runner's logs: boot reports every synthetic
// active run whose runtime it cannot restore, which is expected here.
func quietScaleBoot(tb testing.TB) {
	testlog.SetDefault(tb, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func bootScaleRunner(f *scaleBootFixture) (*TestRunner, error) {
	runner := NewTestRunner(1, nil, f.store, WithExecutionLeadership(newExecutionLeadership(f.store, "scale-fixture-follower")))
	if len(runner.tests) != f.seed.Size.Runs {
		return nil, fmt.Errorf("boot loaded %d runs, want %d", len(runner.tests), f.seed.Size.Runs)
	}
	return runner, nil
}

func reloadScaleScenarios(f *scaleBootFixture, runner *TestRunner) error {
	if err := runner.reloadStoredScenarios(); err != nil {
		return err
	}
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	if len(runner.scenarios) < f.seed.Size.Scenarios {
		return fmt.Errorf("scenario reload holds %d scenarios, want at least %d", len(runner.scenarios), f.seed.Size.Scenarios)
	}
	return nil
}

func runScaleBootBenchmarks(b *testing.B, f *scaleBootFixture) {
	// ScenarioReload reuses the last booted runner: at L one boot takes
	// minutes, and the reload does not depend on which boot produced it.
	var runner *TestRunner
	b.Run("Boot", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			booted, err := bootScaleRunner(f)
			if err != nil {
				b.Fatal(err)
			}
			runner = booted
		}
	})
	b.Run("ScenarioReload", func(b *testing.B) {
		if runner == nil {
			b.StopTimer()
			booted, err := bootScaleRunner(f)
			if err != nil {
				b.Fatal(err)
			}
			runner = booted
			b.StartTimer()
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := reloadScaleScenarios(f, runner); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func runScaleBootSmoke(t *testing.T, f *scaleBootFixture) {
	t.Helper()
	runner, err := bootScaleRunner(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := reloadScaleScenarios(f, runner); err != nil {
		t.Fatal(err)
	}
}

// TestScaleFixtureBootSmoke boots and reloads once over S on SQLite.
func TestScaleFixtureBootSmoke(t *testing.T) {
	quietScaleBoot(t)
	runScaleBootSmoke(t, newSQLiteScaleBootFixture(t, scalefixture.Small))
}

// BenchmarkScaleFixtureBootSQLite seeds the APEXLOAD_SCALE_FIXTURE size once
// and times boot and scenario reload.
func BenchmarkScaleFixtureBootSQLite(b *testing.B) {
	size, set, err := scalefixture.SizeFromEnv()
	if err != nil {
		b.Fatal(err)
	}
	if !set {
		b.Skip(scalefixture.EnvSize + " is not set (S, M or L)")
	}
	scalefixture.RequireTimeBudget(b, size.BenchmarkBudget())
	quietScaleBoot(b)
	runScaleBootBenchmarks(b, newSQLiteScaleBootFixture(b, size))
}
