//go:build postgres_integration

// See schema_index_wave_exit_test.go.

package storage

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/internal/scalefixture"
)

// BenchmarkIndexWaveExitPostgres times the exit operations on the
// APEXLOAD_SCALE_FIXTURE size in an isolated schema. Run it as WP0.2 runs
// its benchmarks:
//
//	APEXLOAD_TEST_POSTGRES_URL=... APEXLOAD_SCALE_FIXTURE=L go test -timeout 0 \
//		-tags postgres_integration ./pkg/storage -run '^$' \
//		-bench BenchmarkIndexWaveExitPostgres -benchtime 10x -v
func BenchmarkIndexWaveExitPostgres(b *testing.B) {
	size := scaleFixtureBenchmarkSize(b)
	f, _ := newPostgresScaleFixture(b, size)
	for _, op := range indexWaveExitOperations() {
		b.Run(op.name, func(b *testing.B) { runScaleOperationBenchmark(b, f, op) })
	}
}

// TestIndexWaveExitProfilePostgres is TestIndexWaveExitProfileSQLite on
// PostgreSQL.
func TestIndexWaveExitProfilePostgres(t *testing.T) {
	size, set, err := scalefixture.SizeFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !set {
		t.Skip(scalefixture.EnvSize + " is not set (S, M or L)")
	}
	f, _ := newPostgresScaleFixture(t, size)
	runIndexWaveExitProfile(t, f)
}
