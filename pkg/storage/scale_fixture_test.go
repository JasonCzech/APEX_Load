package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/scalefixture"
)

// The seeded-volume fixture and benchmarks of data-model remediation WP0.2.
// The rows themselves come from pkg/internal/scalefixture, which the pkg/api
// boot benchmarks share; this file binds it to a store and lists the timed
// storage operations.
//
// Benchmarks skip unless APEXLOAD_SCALE_FIXTURE is set (S, M or L):
//
//	APEXLOAD_SCALE_FIXTURE=M go test ./pkg/storage -run '^$' -timeout 0 \
//		-bench BenchmarkScaleFixtureSQLite -benchtime 10x
//
// Use a fixed -benchtime count: the delete benchmarks build their victim rows
// untimed before every iteration, so a time-based target multiplies that setup.
// Pass -timeout 0 (or one above Size.BenchmarkBudget): a go test timeout
// panics and skips the cleanup that removes the fixture; the benchmarks refuse
// to start when the timeout is too short.
// TestScaleFixtureSmoke seeds S in every ordinary `go test` run and performs
// each benchmarked operation once, so neither the fixture nor an operation can
// rot while the benchmarks are not being run.

// scaleFixture is a seeded store plus what the benchmarks need to reopen it.
type scaleFixture struct {
	store   *SQLiteStore
	seed    *scalefixture.Fixture
	dialect string
	// reopen opens a second store on the same database.
	reopen func() (io.Closer, error)
	// sizeBytes reports the database's size on disk.
	sizeBytes func() (int64, error)
	// next rotates point reads.
	next int
}

func (f *scaleFixture) fixtureDialect() scalefixture.Dialect {
	if f.store.db.dialect == storeDialectPostgres {
		return scalefixture.Postgres
	}
	return scalefixture.SQLite
}

func seedScaleFixture(tb testing.TB, f *scaleFixture, size scalefixture.Size) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	seed, err := scalefixture.Seed(ctx, f.store.db.db, f.fixtureDialect(), size)
	if err != nil {
		tb.Fatalf("seed %s scale fixture: %v", size.Name, err)
	}
	f.seed = seed
	// The first open after the bulk load runs the boot backfills a real
	// database has already run (legacy application and release ids for every
	// run, among others). Run them now, so benchmarks and the run simulation
	// see a current database, as a restarted controller does.
	converged := time.Now()
	reopened, err := f.reopen()
	if err != nil {
		tb.Fatalf("converge %s scale fixture: %v", size.Name, err)
	}
	if err := reopened.Close(); err != nil {
		tb.Fatal(err)
	}
	convergeDuration := time.Since(converged)
	bytes, err := f.sizeBytes()
	if err != nil {
		tb.Fatalf("measure %s scale fixture: %v", f.dialect, err)
	}
	tb.Logf("%s scale fixture %s seeded in %s, first open (backfills) %s: %d runs, %d interval rows, %d audit events, %d scripts, %d scenarios, %d projects (largest %d runs); %.1f MiB on disk",
		f.dialect, size.Name, seed.SeedDuration.Round(time.Millisecond), convergeDuration.Round(time.Millisecond), seed.RowCounts["tests"], seed.RowCounts["test_interval_summaries"],
		seed.RowCounts["audit_events"], seed.RowCounts["scripts"], seed.RowCounts["scenarios"], seed.RowCounts["projects"],
		seed.LargestProject.Runs, float64(bytes)/(1<<20))
}

func newSQLiteScaleFixture(tb testing.TB, size scalefixture.Size) *scaleFixture {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "scale.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		tb.Fatalf("open SQLite store: %v", err)
	}
	tb.Cleanup(func() { _ = store.Close() })
	f := &scaleFixture{
		store:   store,
		dialect: "sqlite",
		reopen:  func() (io.Closer, error) { return NewSQLiteStore(path) },
		sizeBytes: func() (int64, error) {
			var total int64
			for _, suffix := range []string{"", "-wal"} {
				info, err := os.Stat(path + suffix)
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					return 0, err
				}
				total += info.Size()
			}
			return total, nil
		},
	}
	seedScaleFixture(tb, f, size)
	return f
}

// scaleFixtureBenchmarkSize skips b unless APEXLOAD_SCALE_FIXTURE names a size.
func scaleFixtureBenchmarkSize(b *testing.B) scalefixture.Size {
	b.Helper()
	size, set, err := scalefixture.SizeFromEnv()
	if err != nil {
		b.Fatal(err)
	}
	if !set {
		b.Skip(scalefixture.EnvSize + " is not set (S, M or L)")
	}
	scalefixture.RequireTimeBudget(b, size.BenchmarkBudget())
	return size
}

// scaleOperation is one timed storage call. prepare, when set, runs untimed
// before each call and hands it its argument; verify runs only in the smoke
// test, after the call, to prove the call did what the benchmark claims.
// unitsPerOp > 1 means one call does that many units of work (unit names
// them), and the benchmark also reports time per unit.
type scaleOperation struct {
	name       string
	prepare    func(ctx context.Context, f *scaleFixture) (any, error)
	run        func(f *scaleFixture, arg any) error
	verify     func(f *scaleFixture, arg any) error
	unitsPerOp int
	unit       string
}

// insertOnlyTicks is how many ticks after a trim stay below the next one when
// the counter starts at 1: counts 2 through historyTrimInterval-1.
const insertOnlyTicks = historyTrimInterval - 2

// countRunningIntervals is the RUNNING run's persisted window size.
func (f *scaleFixture) countRunningIntervals() (int, error) {
	var rows int
	err := f.store.db.QueryRow(`SELECT COUNT(*) FROM test_interval_summaries WHERE test_id = ?`, f.seed.Running.ID).Scan(&rows)
	return rows, err
}

// countRunningIntervalsOrZero feeds prepare steps whose count only the smoke
// test's verify reads; a benchmark does not pay for an error path there.
func (f *scaleFixture) countRunningIntervalsOrZero() int {
	rows, _ := f.countRunningIntervals()
	return rows
}

func (f *scaleFixture) sampleRun() scalefixture.RunRef {
	f.next++
	return f.seed.SampleRuns[f.next%len(f.seed.SampleRuns)]
}

func scaleOperations() []scaleOperation {
	expiredAuditBatch := func(f *scaleFixture) int { return max(100, f.seed.Size.AuditEvents/100) }
	deleted := func(err error) error {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err == nil {
			return errors.New("row still present after delete")
		}
		return err
	}
	return []scaleOperation{
		{
			name: "StoreReopen",
			run: func(f *scaleFixture, _ any) error {
				reopened, err := f.reopen()
				if err != nil {
					return err
				}
				return reopened.Close()
			},
		},
		{
			name: "ListTests_all",
			run: func(f *scaleFixture, _ any) error {
				tests, err := f.store.ListTests(AllProjects, nil)
				if err == nil && len(tests) < f.seed.Size.Runs {
					err = fmt.Errorf("ListTests returned %d runs, want at least %d", len(tests), f.seed.Size.Runs)
				}
				return err
			},
		},
		{
			name: "ListTests_largest_project",
			run: func(f *scaleFixture, _ any) error {
				tests, err := f.store.ListTests(f.seed.LargestProject.ID, nil)
				if err == nil && len(tests) != f.seed.LargestProject.Runs {
					err = fmt.Errorf("ListTests(project) returned %d runs, want %d", len(tests), f.seed.LargestProject.Runs)
				}
				return err
			},
		},
		{
			name: "GetTest_by_id",
			run: func(f *scaleFixture, _ any) error {
				want := f.sampleRun()
				got, err := f.store.GetTest(want.ID)
				if err == nil && got.ID != want.ID {
					err = fmt.Errorf("GetTest(%s) returned %s", want.ID, got.ID)
				}
				return err
			},
		},
		{
			name: "GetTest_by_ref_key",
			run: func(f *scaleFixture, _ any) error {
				want := f.sampleRun()
				got, err := f.store.GetTest(want.RefKey)
				if err == nil && got.ID != want.ID {
					err = fmt.Errorf("GetTest(%s) returned %s", want.RefKey, got.ID)
				}
				return err
			},
		},
		{
			name: "DeleteTest",
			prepare: func(ctx context.Context, f *scaleFixture) (any, error) {
				return f.seed.InsertVictimRun(ctx)
			},
			run: func(f *scaleFixture, id any) error { return f.store.DeleteTest(id.(string)) },
			verify: func(f *scaleFixture, id any) error {
				_, err := f.store.GetTest(id.(string))
				return deleted(err)
			},
		},
		{
			name: "DeleteProject",
			prepare: func(ctx context.Context, f *scaleFixture) (any, error) {
				return f.seed.InsertVictimProject(ctx)
			},
			run: func(f *scaleFixture, id any) error { return f.store.DeleteProject(id.(string)) },
			verify: func(f *scaleFixture, id any) error {
				if _, err := f.store.GetProject(id.(string)); deleted(err) != nil {
					return deleted(err)
				}
				var remaining int
				if err := f.store.db.QueryRow(`SELECT COUNT(*) FROM tests WHERE project_id = ?`, id).Scan(&remaining); err != nil {
					return err
				}
				if remaining != 0 {
					return fmt.Errorf("%d runs survived their project's deletion", remaining)
				}
				return nil
			},
		},
		{
			name: "DeleteScript",
			prepare: func(ctx context.Context, f *scaleFixture) (any, error) {
				return f.seed.InsertVictimScript(ctx)
			},
			run: func(f *scaleFixture, id any) error { return f.store.DeleteScript(id.(string)) },
			verify: func(f *scaleFixture, id any) error {
				_, err := f.store.GetScript(id.(string))
				return deleted(err)
			},
		},
		{
			// One iteration is one full trim cycle: historyTrimInterval ticks
			// against the RUNNING run, whose window is already at
			// maxPersistedTestHistoryPoints rows. The store trims on a run's
			// first insert and then on every historyTrimInterval-th, so every
			// iteration holds exactly one trim whatever the iteration count,
			// and ns/tick is the steady-state cost of one tick.
			name:       "SaveHistory_trim_cycle",
			unitsPerOp: historyTrimInterval,
			unit:       "tick",
			run: func(f *scaleFixture, _ any) error {
				for range historyTrimInterval {
					at, metrics := f.seed.NextTick()
					if err := f.store.SaveHistory(f.seed.Running.ID, at, metrics); err != nil {
						return err
					}
				}
				return nil
			},
			verify: func(f *scaleFixture, _ any) error {
				// A cycle holds one trim: the window stays inside the bound
				// and a second cycle ends at the same size. Without the trim
				// the second cycle would end historyTrimInterval rows higher.
				first, err := f.countRunningIntervals()
				if err != nil {
					return err
				}
				for range historyTrimInterval {
					at, metrics := f.seed.NextTick()
					if err := f.store.SaveHistory(f.seed.Running.ID, at, metrics); err != nil {
						return err
					}
				}
				second, err := f.countRunningIntervals()
				if err != nil {
					return err
				}
				if first < maxPersistedTestHistoryPoints || first >= maxPersistedTestHistoryPoints+historyTrimInterval || second != first {
					return fmt.Errorf("window after one cycle %d, after two %d; want equal and in [%d, %d)", first, second, maxPersistedTestHistoryPoints, maxPersistedTestHistoryPoints+historyTrimInterval)
				}
				return nil
			},
		},
		{
			// The ticks of a cycle that are not due for a trim, back to back:
			// one iteration is historyTrimInterval-2 ticks (the counter is set
			// once so none of them reaches the trim), timed like the trim
			// cycle so the two ns/tick figures compare. The untimed prepare
			// also trims the window back to 3,600 rows, so every iteration
			// starts where the trim cycle runs.
			name:       "SaveHistory_insert_only",
			unitsPerOp: insertOnlyTicks,
			unit:       "tick",
			prepare: func(_ context.Context, f *scaleFixture) (any, error) {
				if err := f.store.trimPersistedTestHistory("test_interval_summaries", f.seed.Running.ID, maxPersistedTestHistoryPoints); err != nil {
					return nil, err
				}
				f.store.historyTrims.mu.Lock()
				if f.store.historyTrims.counts == nil {
					f.store.historyTrims.counts = map[historyTrimKey]int{}
				}
				f.store.historyTrims.counts[historyTrimKey{table: "test_interval_summaries", testID: f.seed.Running.ID}] = 1
				f.store.historyTrims.mu.Unlock()
				return f.countRunningIntervalsOrZero(), nil
			},
			run: func(f *scaleFixture, _ any) error {
				for range insertOnlyTicks {
					at, metrics := f.seed.NextTick()
					if err := f.store.SaveHistory(f.seed.Running.ID, at, metrics); err != nil {
						return err
					}
				}
				return nil
			},
			verify: func(f *scaleFixture, before any) error {
				after, err := f.countRunningIntervals()
				if err == nil && after != before.(int)+insertOnlyTicks {
					err = fmt.Errorf("%d insert-only ticks changed the window from %d to %d rows, want %d more (no trim)", insertOnlyTicks, before, after, insertOnlyTicks)
				}
				return err
			},
		},
		{
			// The trim statement alone (WP0.6), over one interval of excess
			// rows written untimed beforehand.
			name: "SaveHistory_trim_only",
			prepare: func(ctx context.Context, f *scaleFixture) (any, error) {
				return nil, f.seed.InsertRunningIntervals(ctx, historyTrimInterval)
			},
			run: func(f *scaleFixture, _ any) error {
				return f.store.trimPersistedTestHistory("test_interval_summaries", f.seed.Running.ID, maxPersistedTestHistoryPoints)
			},
			verify: func(f *scaleFixture, _ any) error {
				rows, err := f.countRunningIntervals()
				if err == nil && rows != maxPersistedTestHistoryPoints {
					err = fmt.Errorf("trim left %d interval rows, want %d", rows, maxPersistedTestHistoryPoints)
				}
				return err
			},
		},
		{
			name: "ListScripts_all",
			run: func(f *scaleFixture, _ any) error {
				scripts, err := f.store.ListScripts(AllProjects, nil)
				if err == nil && len(scripts) < f.seed.Size.Scripts {
					err = fmt.Errorf("ListScripts returned %d scripts, want at least %d", len(scripts), f.seed.Size.Scripts)
				}
				return err
			},
		},
		{
			name: "AuditEvent_insert",
			run: func(f *scaleFixture, _ any) error {
				f.next++
				return f.store.SaveAuditEvent(&AuditEvent{
					ID: f.seed.NextAuditEventID(), Action: "test.start", ActorType: "user",
					ActorSubject: "user-01@example.test", ActorDisplayName: "Fixture User 01",
					ProjectID: f.seed.LargestProject.ID, ResourceType: "test", ResourceID: f.seed.Running.ID,
					Status: "success", Details: map[string]any{"remote_addr": "10.0.0.1"},
					CreatedAt: f.seed.Epoch.Add(time.Duration(f.next) * time.Millisecond),
				})
			},
		},
		{
			name: "AuditEvent_retention_delete",
			prepare: func(ctx context.Context, f *scaleFixture) (any, error) {
				return f.seed.InsertExpiredAuditEvents(ctx, expiredAuditBatch(f))
			},
			run: func(f *scaleFixture, cutoff any) error {
				deleted, err := f.store.DeleteAuditEventsBefore(context.Background(), cutoff.(time.Time))
				if err == nil && int(deleted) != expiredAuditBatch(f) {
					err = fmt.Errorf("retention deleted %d events, want the %d expired ones", deleted, expiredAuditBatch(f))
				}
				return err
			},
		},
	}
}

func runScaleOperationBenchmark(b *testing.B, f *scaleFixture, op scaleOperation) {
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	var timed time.Duration
	for i := 0; i < b.N; i++ {
		var arg any
		if op.prepare != nil {
			b.StopTimer()
			var err error
			if arg, err = op.prepare(ctx, f); err != nil {
				b.Fatalf("prepare %s: %v", op.name, err)
			}
			b.StartTimer()
		}
		started := time.Now()
		if err := op.run(f, arg); err != nil {
			b.Fatalf("%s: %v", op.name, err)
		}
		timed += time.Since(started)
	}
	if op.unitsPerOp > 1 {
		b.ReportMetric(float64(timed.Nanoseconds())/float64(b.N*op.unitsPerOp), "ns/"+op.unit)
	}
}

func runScaleBenchmarks(b *testing.B, f *scaleFixture) {
	for _, op := range scaleOperations() {
		b.Run(op.name, func(b *testing.B) { runScaleOperationBenchmark(b, f, op) })
	}
}

// runScaleSmoke performs every benchmarked operation once and verifies it.
func runScaleSmoke(t *testing.T, f *scaleFixture) {
	t.Helper()
	for _, op := range scaleOperations() {
		t.Run(op.name, func(t *testing.T) {
			var arg any
			if op.prepare != nil {
				var err error
				if arg, err = op.prepare(context.Background(), f); err != nil {
					t.Fatalf("prepare: %v", err)
				}
			}
			if err := op.run(f, arg); err != nil {
				t.Fatal(err)
			}
			if op.verify != nil {
				if err := op.verify(f, arg); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// checkScaleFixtureShape proves the seeded rows landed and look like the card
// asks: counts per table, the long-run window, terminal and active statuses,
// a skewed project distribution and intact references.
func checkScaleFixtureShape(t *testing.T, f *scaleFixture) {
	t.Helper()
	size := f.seed.Size
	counts := map[string]string{
		"projects":                `SELECT COUNT(*) FROM projects WHERE id LIKE '5ca1e%'`,
		"scripts":                 `SELECT COUNT(*) FROM scripts WHERE id LIKE '5ca1e%'`,
		"scenarios":               `SELECT COUNT(*) FROM scenarios WHERE id LIKE '5ca1e%'`,
		"scenario_scripts":        `SELECT COUNT(*) FROM scenario_scripts WHERE scenario_id LIKE '5ca1e%'`,
		"tests":                   `SELECT COUNT(*) FROM tests WHERE id LIKE '5ca1e%'`,
		"test_interval_summaries": `SELECT COUNT(*) FROM test_interval_summaries WHERE test_id LIKE '5ca1e%'`,
		"audit_events":            `SELECT COUNT(*) FROM audit_events WHERE id LIKE '5ca1e%'`,
	}
	for _, table := range scalefixture.Tables() {
		var got int
		if err := f.store.db.QueryRow(counts[table]).Scan(&got); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if got != f.seed.RowCounts[table] || got == 0 {
			t.Errorf("%s holds %d fixture rows, the fixture wrote %d", table, got, f.seed.RowCounts[table])
		}
	}
	for table, want := range map[string]int{"tests": size.Runs, "projects": size.Projects, "scripts": size.Scripts, "scenarios": size.Scenarios, "audit_events": size.AuditEvents} {
		if f.seed.RowCounts[table] != want {
			t.Errorf("fixture wrote %d %s rows, size %s wants %d", f.seed.RowCounts[table], table, size.Name, want)
		}
	}
	var longRuns int
	if err := f.store.db.QueryRow(`SELECT COUNT(*) FROM (SELECT test_id FROM test_interval_summaries GROUP BY test_id HAVING COUNT(*) = ?) long_runs`, size.LongRunIntervals).Scan(&longRuns); err != nil {
		t.Fatal(err)
	}
	if longRuns != size.LongRuns {
		t.Errorf("%d runs carry %d interval rows, want %d", longRuns, size.LongRunIntervals, size.LongRuns)
	}
	var terminal, active, projects, refKeys int
	if err := f.store.db.QueryRow(`SELECT
		SUM(CASE WHEN status IN ('COMPLETE','FAILED','ABORTED') THEN 1 ELSE 0 END),
		SUM(CASE WHEN status IN ('COMPLETE','FAILED','ABORTED') THEN 0 ELSE 1 END),
		COUNT(DISTINCT project_id), COUNT(DISTINCT ref_key) FROM tests`).Scan(&terminal, &active, &projects, &refKeys); err != nil {
		t.Fatal(err)
	}
	if active != size.ActiveRuns || terminal != size.Runs-size.ActiveRuns || projects != size.Projects || refKeys != size.Runs {
		t.Errorf("runs: %d terminal, %d active, %d projects, %d ref keys; want %d, %d, %d, %d",
			terminal, active, projects, refKeys, size.Runs-size.ActiveRuns, size.ActiveRuns, size.Projects, size.Runs)
	}
	if 2*f.seed.LargestProject.Runs < 3*size.RunsPerProject() {
		t.Errorf("largest project has %d runs; the distribution should be skewed well above the %d average", f.seed.LargestProject.Runs, size.RunsPerProject())
	}
	running, err := f.store.GetTest(f.seed.Running.ID)
	if err != nil || running.Status != "RUNNING" {
		t.Fatalf("running run = %+v, %v", running, err)
	}
	// Every seeded run carries its project's legacy application and release,
	// as the pre-Phase-1 boot backfill left the baseline fixture.
	var unconverged int
	if err := f.store.db.QueryRow(`SELECT COUNT(*) FROM tests t WHERE t.id LIKE '5ca1e%' AND (
		NOT EXISTS (SELECT 1 FROM applications a WHERE a.id = t.application_id AND a.project_id = t.project_id)
		OR NOT EXISTS (SELECT 1 FROM releases r WHERE r.id = t.release_id AND r.application_id = t.application_id))`).Scan(&unconverged); err != nil {
		t.Fatal(err)
	}
	if unconverged != 0 {
		t.Errorf("%d seeded runs lack their project's legacy application or release", unconverged)
	}
	if f.store.db.dialect == storeDialectSQLite {
		rows, err := f.store.db.Query(`PRAGMA foreign_key_check`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		if rows.Next() {
			t.Error("seeded rows violate a foreign key (PRAGMA foreign_key_check)")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
}

// TestScaleFixtureMatchesStoreLegacyHierarchy holds the fixture's copy of the
// legacy application and release ids (scalefixture.LegacyHierarchy) to the
// store's own derivation.
func TestScaleFixtureMatchesStoreLegacyHierarchy(t *testing.T) {
	for _, project := range []string{"5ca1e000-0000-4000-8000-000000000001", "project-1", "a", " ", DefaultProjectID, ""} {
		application, release := scalefixture.LegacyHierarchy(project)
		if application != legacyApplicationID(project) || release != legacyReleaseID(project) {
			t.Errorf("fixture hierarchy of %s = %s/%s, store = %s/%s", project, application, release, legacyApplicationID(project), legacyReleaseID(project))
		}
	}
}

// TestScaleFixtureSmoke seeds S on SQLite, checks its shape, runs every
// benchmarked operation once, and self-tests the plan assertion helpers.
func TestScaleFixtureSmoke(t *testing.T) {
	f := newSQLiteScaleFixture(t, scalefixture.Small)
	checkScaleFixtureShape(t, f)
	t.Run("PlanAssertions", func(t *testing.T) { checkPlanAssertionHelpers(t, f) })
	runScaleSmoke(t, f)
}

// BenchmarkScaleFixtureSQLite seeds the APEXLOAD_SCALE_FIXTURE size once and
// times each storage operation as a sub-benchmark.
func BenchmarkScaleFixtureSQLite(b *testing.B) {
	size := scaleFixtureBenchmarkSize(b)
	f := newSQLiteScaleFixture(b, size)
	runScaleBenchmarks(b, f)
}
