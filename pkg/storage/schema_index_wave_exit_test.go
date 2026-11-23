// The Phase 2 exit benchmark (data-model remediation WP2.5). It uses only the
// WP0.2 fixture and store methods every release has, so the same file also
// runs on the tree before the index wave for an A/B comparison on one
// machine.

package storage

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/scalefixture"
)

// indexWaveExitOperations are the timed operations of the Phase 2 exit check
// (README PR map, WP2.5): the WP0.2 operations it names plus two SaveTest
// rows, rewriting the RUNNING run (a lifecycle write, whose indexed columns do
// not change) and inserting a new run (which maintains every tests index).
func indexWaveExitOperations() []scaleOperation {
	exit := []string{
		"ListTests_largest_project", "GetTest_by_id", "GetTest_by_ref_key", "DeleteTest", "DeleteProject",
		"DeleteScript", "SaveHistory_trim_cycle", "SaveHistory_insert_only", "SaveHistory_trim_only",
	}
	var operations []scaleOperation
	for _, op := range scaleOperations() {
		if slices.Contains(exit, op.name) {
			operations = append(operations, op)
		}
	}
	inserted := 0
	revision := int64(0)
	checkpoint := strings.Repeat("x", 4096)
	return append(operations,
		scaleOperation{
			// The per-tick write on tests: an UPDATE of the RUNNING run's
			// checkpoint columns, which no index covers, so it stays HOT.
			name: "SaveTelemetryCheckpoint",
			prepare: func(_ context.Context, f *scaleFixture) (any, error) {
				return f.store.GetTest(f.seed.Running.ID)
			},
			run: func(f *scaleFixture, arg any) error {
				run := arg.(*TestRecord)
				revision++
				applied, err := f.store.SaveTelemetryCheckpoint(TelemetryCheckpointWrite{
					RunIncarnation: f.seed.Running.RunIncarnation, ID: run.ID, RefKey: run.RefKey, ProjectID: run.ProjectID,
					StartTime: run.StartTime, Revision: revision, Payload: `{"revision":` + fmt.Sprint(revision) + `,"pad":"` + checkpoint + `"}`,
				})
				if err == nil && !applied {
					err = fmt.Errorf("checkpoint %d was not applied", revision)
				}
				return err
			},
		},
		scaleOperation{
			name: "SaveTest_running_run",
			prepare: func(_ context.Context, f *scaleFixture) (any, error) {
				return f.store.GetTest(f.seed.Running.ID)
			},
			run: func(f *scaleFixture, run any) error { return f.store.SaveTest(run.(*TestRecord)) },
		},
		scaleOperation{
			name: "SaveTest_new_run",
			prepare: func(_ context.Context, f *scaleFixture) (any, error) {
				inserted++
				return &TestRecord{
					ID: fmt.Sprintf("exit-run-%06d", inserted), ProjectID: f.seed.LargestProject.ID, Name: "exit run",
					Status: "COMPLETE", StartTime: f.seed.Epoch.Add(time.Duration(inserted) * time.Second),
				}, nil
			},
			run: func(f *scaleFixture, run any) error { return f.store.SaveTest(run.(*TestRecord)) },
		},
	)
}

// BenchmarkIndexWaveExitSQLite times the exit operations on the
// APEXLOAD_SCALE_FIXTURE size.
func BenchmarkIndexWaveExitSQLite(b *testing.B) {
	size := scaleFixtureBenchmarkSize(b)
	f := newSQLiteScaleFixture(b, size)
	for _, op := range indexWaveExitOperations() {
		b.Run(op.name, func(b *testing.B) { runScaleOperationBenchmark(b, f, op) })
	}
}

// profileScaleOperation runs op profileRepeats times with the query observer attached and
// logs the statements that took the most time, so an operation that misses
// its target shows where the time goes.
func profileScaleOperation(tb testing.TB, f *scaleFixture, op scaleOperation) {
	tb.Helper()
	var mu sync.Mutex
	totals := map[string]time.Duration{}
	counts := map[string]int{}
	previous := SetQueryObserver(func(event QueryEvent) {
		mu.Lock()
		key := slowQueryStatementPreview(event.Statement)
		totals[key] += event.Duration
		counts[key]++
		mu.Unlock()
	})
	var elapsed time.Duration
	for range profileRepeats {
		var arg any
		if op.prepare != nil {
			// Untimed and unobserved, like the benchmark's prepare.
			SetQueryObserver(previous)
			var err error
			if arg, err = op.prepare(context.Background(), f); err != nil {
				tb.Fatal(err)
			}
			SetQueryObserver(func(event QueryEvent) {
				mu.Lock()
				key := slowQueryStatementPreview(event.Statement)
				totals[key] += event.Duration
				counts[key]++
				mu.Unlock()
			})
		}
		started := time.Now()
		err := op.run(f, arg)
		elapsed += time.Since(started)
		if err != nil {
			SetQueryObserver(previous)
			tb.Fatal(err)
		}
	}
	SetQueryObserver(previous)
	type entry struct {
		statement string
		took      time.Duration
	}
	var entries []entry
	statements := 0
	for statement, took := range totals {
		entries = append(entries, entry{statement, took})
		statements += counts[statement]
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].took > entries[j].took })
	var lines []string
	for _, e := range entries[:min(10, len(entries))] {
		lines = append(lines, fmt.Sprintf("%8.3f ms/call x%d  %s", float64(e.took.Microseconds())/1000/profileRepeats, counts[e.statement]/profileRepeats, e.statement))
	}
	tb.Logf("%s took %s per call (mean of %d) in %d statements; slowest:\n%s", op.name, (elapsed / profileRepeats).Round(time.Microsecond),
		profileRepeats, statements/profileRepeats, strings.Join(lines, "\n"))
}

// profileRepeats is how many calls profileScaleOperation averages.
const profileRepeats = 10

// profiledExitOperations are the exit operations TestIndexWaveExitProfile*
// profiles.
var profiledExitOperations = []string{"DeleteProject", "DeleteTest", "GetTest_by_ref_key"}

func runIndexWaveExitProfile(t *testing.T, f *scaleFixture) {
	for _, op := range indexWaveExitOperations() {
		if slices.Contains(profiledExitOperations, op.name) {
			profileScaleOperation(t, f, op)
		}
	}
}

// TestIndexWaveExitProfileSQLite profiles the slow exit operations once at
// the APEXLOAD_SCALE_FIXTURE size; it skips when the variable is unset.
func TestIndexWaveExitProfileSQLite(t *testing.T) {
	size, set, err := scalefixture.SizeFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !set {
		t.Skip(scalefixture.EnvSize + " is not set (S, M or L)")
	}
	runIndexWaveExitProfile(t, newSQLiteScaleFixture(t, size))
}
