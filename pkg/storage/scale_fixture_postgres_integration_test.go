//go:build postgres_integration

package storage

import (
	"database/sql"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/pgtest"
	"github.com/jasonczech/apexload/pkg/internal/scalefixture"
)

// PostgreSQL twin of scale_fixture_test.go. Run with:
//
//	APEXLOAD_TEST_POSTGRES_URL='postgres://...' go test -tags postgres_integration \
//		./pkg/storage -run TestScaleFixtureSmokePostgres
//	APEXLOAD_TEST_POSTGRES_URL='postgres://...' APEXLOAD_SCALE_FIXTURE=M go test -timeout 0 \
//		-tags postgres_integration ./pkg/storage -run '^$' -bench BenchmarkScaleFixturePostgres -benchtime 10x
//
// -timeout 0 matters here: go test's timeout panics, a panic skips Cleanup,
// and the seeded schema (about 6 GB at L) would be left behind. The
// benchmarks and the run simulation fail before seeding when the deadline is
// too close.

func newPostgresScaleFixture(tb testing.TB, size scalefixture.Size) (*scaleFixture, string) {
	tb.Helper()
	store, scopedURL := newPostgresTestStore(tb, "scale_"+strings.ToLower(size.Name))
	f := &scaleFixture{
		store:   store.SQLiteStore,
		dialect: "postgres",
		reopen: func() (io.Closer, error) {
			return NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
		},
		sizeBytes: func() (int64, error) {
			var total int64
			err := store.db.QueryRow(`SELECT COALESCE(SUM(pg_total_relation_size(c.oid)), 0) FROM pg_class c
				JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'm', 'p')`).Scan(&total)
			return total, err
		},
	}
	seedScaleFixture(tb, f, size)
	// After a bulk load autovacuum would vacuum and analyze these tables;
	// do it now so plans and timings reflect a settled database. PARALLEL 0:
	// parallel index vacuum needs dynamic shared memory, which a default
	// Docker container (64 MB /dev/shm) runs out of at L.
	started := time.Now()
	for _, table := range scalefixture.Tables() {
		if _, err := store.db.Exec(`VACUUM (ANALYZE, PARALLEL 0) ` + table); err != nil {
			tb.Fatalf("vacuum %s: %v", table, err)
		}
	}
	vacuumed := time.Since(started)
	var sizes []string
	for _, table := range scalefixture.Tables() {
		var heap, total int64
		if err := store.db.QueryRow(`SELECT pg_relation_size(?::regclass), pg_total_relation_size(?::regclass)`, table, table).Scan(&heap, &total); err != nil {
			tb.Fatalf("size of %s: %v", table, err)
		}
		sizes = append(sizes, fmt.Sprintf("%s %.1f/%.1f", table, float64(heap)/(1<<20), float64(total)/(1<<20)))
	}
	tb.Logf("postgres scale fixture %s vacuumed and analyzed in %s; MiB heap/total: %s", size.Name, vacuumed.Round(time.Millisecond), strings.Join(sizes, ", "))
	return f, scopedURL
}

// TestScaleFixtureSmokePostgres seeds S on PostgreSQL, checks its shape,
// self-tests the plan assertion helpers against it, and runs every
// benchmarked operation once.
func TestScaleFixtureSmokePostgres(t *testing.T) {
	f, _ := newPostgresScaleFixture(t, scalefixture.Small)
	checkScaleFixtureShape(t, f)
	t.Run("PlanAssertions", func(t *testing.T) { checkPlanAssertionHelpers(t, f) })
	runScaleSmoke(t, f)
}

// BenchmarkScaleFixturePostgres seeds the APEXLOAD_SCALE_FIXTURE size once in
// an isolated schema and times each storage operation as a sub-benchmark.
func BenchmarkScaleFixturePostgres(b *testing.B) {
	size := scaleFixtureBenchmarkSize(b)
	f, _ := newPostgresScaleFixture(b, size)
	runScaleBenchmarks(b, f)
}

// Run simulation settings. The card's measurement is 10 minutes of ticks; the
// test skips unless a duration is given, and 30s is the short mode.
const (
	envRunSimulation                = "APEXLOAD_PG_RUN_SIMULATION"
	envRunSimulationTick            = "APEXLOAD_PG_RUN_SIMULATION_TICK"
	envRunSimulationCheckpointBytes = "APEXLOAD_PG_RUN_SIMULATION_CHECKPOINT_BYTES"
)

type testsTableStats struct {
	upd, hotUpd, dead, live, autovacuums, autoanalyzes int64
	heapBytes, totalBytes                              int64
}

func readTestsTableStats(t *testing.T, admin *sql.DB, schema string) testsTableStats {
	t.Helper()
	if _, err := admin.Exec(`SELECT pg_stat_clear_snapshot()`); err != nil {
		t.Fatal(err)
	}
	var stats testsTableStats
	err := admin.QueryRow(`SELECT n_tup_upd, n_tup_hot_upd, n_dead_tup, n_live_tup, autovacuum_count, autoanalyze_count,
		pg_relation_size(relid), pg_total_relation_size(relid)
		FROM pg_stat_user_tables WHERE schemaname = $1 AND relname = 'tests'`, schema).
		Scan(&stats.upd, &stats.hotUpd, &stats.dead, &stats.live, &stats.autovacuums, &stats.autoanalyzes, &stats.heapBytes, &stats.totalBytes)
	if err != nil {
		t.Fatalf("read pg_stat_user_tables for tests: %v", err)
	}
	return stats
}

// simulationCheckpointPayload renders a telemetry checkpoint of about size
// bytes shaped like the controller's ledger: totals, then per-group counters
// and window bounds that advance every revision.
func simulationCheckpointPayload(revision int64, size int, at time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, `{"version":1,"revision":%d,"totals":{"requests":%d,"errors":%d},"groups":{`, revision, revision*200, revision/4)
	for g := 0; b.Len() < size-2; g++ {
		if g > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"group-%03d":{"requests":%d,"errors":%d,"window_start":%q,"window_end":%q}`,
			g, revision*37+int64(g), revision/9, at.Add(-time.Second).Format(time.RFC3339Nano), at.Format(time.RFC3339Nano))
	}
	b.WriteString("}}")
	return b.String()
}

func simulationEnvDuration(t *testing.T, name string, fallback time.Duration) time.Duration {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		t.Fatalf("%s=%q: want a positive duration", name, raw)
	}
	return value
}

// TestPostgresRunSimulation drives the per-tick writes of one RUNNING run on
// the seeded fixture: SaveHistory and SaveTelemetryCheckpoint, the storage
// calls the controller makes for each metrics batch. It reports how many of
// the resulting tests updates were HOT, the dead tuples left, and write
// latency per tick. WP5.10 decides on these numbers.
//
//	APEXLOAD_PG_RUN_SIMULATION=30s (or 10m)          duration; unset skips
//	APEXLOAD_PG_RUN_SIMULATION_TICK=1s               interval between ticks
//	APEXLOAD_PG_RUN_SIMULATION_CHECKPOINT_BYTES=4096 checkpoint payload size
//	APEXLOAD_SCALE_FIXTURE=S                         fixture under the run
//
// Always pass -timeout 0 (go test's default 10m cannot hold a 10m run plus
// seeding); the test fails before seeding if the deadline is too close:
//
//	APEXLOAD_TEST_POSTGRES_URL='postgres://...' APEXLOAD_PG_RUN_SIMULATION=10m go test -timeout 0 \
//		-tags postgres_integration ./pkg/storage -run TestPostgresRunSimulation -v
func TestPostgresRunSimulation(t *testing.T) {
	if strings.TrimSpace(os.Getenv(envRunSimulation)) == "" {
		t.Skip(envRunSimulation + " is not set (for example 30s or 10m)")
	}
	duration := simulationEnvDuration(t, envRunSimulation, 0)
	tick := simulationEnvDuration(t, envRunSimulationTick, time.Second)
	payloadBytes := 4096
	if raw := strings.TrimSpace(os.Getenv(envRunSimulationCheckpointBytes)); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 64 {
			t.Fatalf("%s=%q: want a byte count of at least 64", envRunSimulationCheckpointBytes, raw)
		}
		payloadBytes = value
	}
	size, _, err := scalefixture.SizeFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	// Seeding, the simulation, and the stats wait after it.
	scalefixture.RequireTimeBudget(t, size.SeedBudget()+duration+time.Minute)
	f, scopedURL := newPostgresScaleFixture(t, size)
	schema := postgresSearchPath(t, scopedURL)
	run, err := f.store.GetTest(f.seed.Running.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Closing the seeding store ends its sessions, which flushes their
	// pending statistics, so the baseline below is complete.
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("pgx", pgtest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	before := readTestsTableStats(t, admin, schema)

	sim, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sim.Close() })
	var latencies []time.Duration
	var checkpointsApplied int
	started := time.Now()
	next := started
	for i := 0; time.Since(started) < duration; i++ {
		at, metrics := f.seed.NextTick()
		begin := time.Now()
		if err := sim.SaveHistory(run.ID, at, metrics); err != nil {
			t.Fatalf("tick %d SaveHistory: %v", i, err)
		}
		applied, err := sim.SaveTelemetryCheckpoint(TelemetryCheckpointWrite{
			RunIncarnation: f.seed.Running.RunIncarnation, ID: run.ID, RefKey: run.RefKey, ProjectID: run.ProjectID,
			StartTime: run.StartTime, Revision: int64(i + 1), Payload: simulationCheckpointPayload(int64(i+1), payloadBytes, at),
		})
		if err != nil {
			t.Fatalf("tick %d SaveTelemetryCheckpoint: %v", i, err)
		}
		if applied {
			checkpointsApplied++
		}
		latencies = append(latencies, time.Since(begin))
		next = next.Add(tick)
		if wait := time.Until(next); wait > 0 {
			time.Sleep(wait)
		}
	}
	elapsed := time.Since(started)
	if checkpointsApplied != len(latencies) {
		t.Fatalf("%d of %d checkpoints applied; every tick must update the run", checkpointsApplied, len(latencies))
	}
	if err := sim.Close(); err != nil {
		t.Fatal(err)
	}
	// Session exit flushes pending statistics; poll until they are visible.
	var after testsTableStats
	deadline := time.Now().Add(15 * time.Second)
	for {
		after = readTestsTableStats(t, admin, schema)
		if after.upd-before.upd >= int64(checkpointsApplied) || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	updates, hot := after.upd-before.upd, after.hotUpd-before.hotUpd
	// Opening the simulation store on the converged fixture must not write
	// tests, so every update counted here is a checkpoint.
	if updates != int64(checkpointsApplied) {
		t.Fatalf("pg_stat_user_tables shows %d tests updates, want exactly the %d checkpoints", updates, checkpointsApplied)
	}
	slices.Sort(latencies)
	percentile := func(p float64) time.Duration { return latencies[min(len(latencies)-1, int(p*float64(len(latencies))))] }
	t.Logf("run simulation: fixture %s, %d ticks in %s (tick %s, checkpoint %d B); tests: %d updates, %d HOT (%.1f%%), n_dead_tup %d -> %d, n_live_tup %d, autovacuum %d -> %d, heap %.2f -> %.2f MiB, total %.2f -> %.2f MiB; tick write latency p50 %s p95 %s max %s",
		size.Name, len(latencies), elapsed.Round(time.Millisecond), tick, payloadBytes,
		updates, hot, 100*float64(hot)/float64(updates), before.dead, after.dead, after.live, before.autovacuums, after.autovacuums,
		float64(before.heapBytes)/(1<<20), float64(after.heapBytes)/(1<<20), float64(before.totalBytes)/(1<<20), float64(after.totalBytes)/(1<<20),
		percentile(0.5), percentile(0.95), latencies[len(latencies)-1])
}
