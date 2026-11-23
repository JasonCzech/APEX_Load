// Package scalefixture seeds a deterministic, realistically shaped volume of
// projects, scripts, scenarios, runs, interval rows and audit events into an
// APEX Load database whose schema the storage package has already created. It
// is test support for the data-model remediation program (WP0.2): storage and
// API benchmarks, plan assertions and the PostgreSQL run simulation measure
// against it, so speed claims carry numbers (ruling R10).
//
// Rows are written with raw multi-row INSERT statements inside one
// transaction per table batch, which is orders of magnitude faster than the
// store's one-row-per-call API. The columns the fixture writes are listed once,
// in the table specs in columns.go; the row builders return values in that
// order and the writer rejects a row of the wrong width.
//
// The data satisfies every foreign key the schema declares for the tables it
// touches, and is shaped for the planner: distinct project ids with a skewed
// run distribution, terminal and active statuses, start times spread over two
// years, unique reference keys, and the documented interval-row counts.
// Identical inputs produce identical rows (except the content revisions the
// schema's own triggers mint).
package scalefixture

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"time"
)

// EnvSize names the fixture size: S (the default), M or L.
const EnvSize = "APEXLOAD_SCALE_FIXTURE"

// Size is one fixture volume. L is the card's target volume; S and M keep its
// proportions where that stays meaningful (every project has scenarios, a
// handful of runs are active, the long-run share is the same 0.2%).
type Size struct {
	Name string
	// Runs is the number of rows in tests.
	Runs int
	// Projects, Scripts and Scenarios are the library volume. Scripts and
	// scenarios are dealt round-robin to projects.
	Projects, Scripts, Scenarios int
	// LongRuns carry LongRunIntervals interval rows each (the persisted
	// window, maxPersistedTestHistoryPoints); every other run carries
	// ShortRunIntervals.
	LongRuns, LongRunIntervals, ShortRunIntervals int
	// ActiveRuns are the newest runs, in a non-terminal status. The first is
	// RUNNING and is the run SaveHistory benchmarks and the run simulation
	// tick against. Active runs that have started (RUNNING, PAUSED,
	// STOPPING) are long runs; those that have not (PENDING, QUEUED,
	// INITIALIZING, SHAKEOUT) carry no interval rows, so the interval total is
	// slightly under LongRuns*LongRunIntervals + rest*ShortRunIntervals.
	ActiveRuns int
	// AuditEvents is the number of rows in audit_events.
	AuditEvents int
}

var (
	// Small runs in ordinary `go test` (smoke tests) and in CI.
	Small = Size{Name: "S", Runs: 1_000, Projects: 10, Scripts: 100, Scenarios: 25, LongRuns: 2, LongRunIntervals: 3_600, ShortRunIntervals: 60, ActiveRuns: 5, AuditEvents: 10_000}
	// Medium is ten times Small.
	Medium = Size{Name: "M", Runs: 10_000, Projects: 50, Scripts: 500, Scenarios: 125, LongRuns: 20, LongRunIntervals: 3_600, ShortRunIntervals: 60, ActiveRuns: 10, AuditEvents: 100_000}
	// Large is the WP0.2 target: 100k runs, 200 projects, 2k scripts, 500
	// scenarios, 3,600 interval rows for 200 runs and 60 for the rest, and
	// 1M audit events.
	Large = Size{Name: "L", Runs: 100_000, Projects: 200, Scripts: 2_000, Scenarios: 500, LongRuns: 200, LongRunIntervals: 3_600, ShortRunIntervals: 60, ActiveRuns: 20, AuditEvents: 1_000_000}
)

// RunsPerProject, ScriptsPerProject and ScenariosPerProject are the average
// project footprint; the project-delete benchmark deletes a project this size.
func (s Size) RunsPerProject() int      { return max(1, s.Runs/s.Projects) }
func (s Size) ScriptsPerProject() int   { return max(1, s.Scripts/s.Projects) }
func (s Size) ScenariosPerProject() int { return max(1, s.Scenarios/s.Projects) }

func (s Size) validate() error {
	switch {
	case s.Runs <= 0 || s.Projects <= 0 || s.Scripts < s.Projects || s.Scenarios < s.Projects:
		return fmt.Errorf("scale fixture %s: every project needs at least one script and one scenario", s.Name)
	case s.ActiveRuns < 1 || s.ActiveRuns > s.Runs:
		return fmt.Errorf("scale fixture %s: at least one active run is required", s.Name)
	case s.LongRuns < 1 || s.LongRuns > s.Runs:
		return fmt.Errorf("scale fixture %s: long runs must be between 1 and the run count", s.Name)
	case s.LongRunIntervals < s.ShortRunIntervals || s.ShortRunIntervals < 1:
		return fmt.Errorf("scale fixture %s: interval counts are inconsistent", s.Name)
	}
	return nil
}

// ParseSize maps S, M or L (any case) to its Size.
func ParseSize(name string) (Size, error) {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "S", "":
		return Small, nil
	case "M":
		return Medium, nil
	case "L":
		return Large, nil
	}
	return Size{}, fmt.Errorf("%s=%q: want S, M or L", EnvSize, name)
}

// SizeFromEnv reads EnvSize. set reports whether the variable was present, so
// benchmarks can skip unless a size was asked for.
func SizeFromEnv() (size Size, set bool, err error) {
	raw, set := os.LookupEnv(EnvSize)
	size, err = ParseSize(raw)
	return size, set && strings.TrimSpace(raw) != "", err
}

// Dialect selects placeholder syntax and parameter ceilings.
type Dialect string

const (
	SQLite   Dialect = "sqlite"
	Postgres Dialect = "postgres"
)

// RunRef identifies one seeded run.
type RunRef struct {
	ID, RefKey, ProjectID, Status string
	StartTime                     time.Time
	// RunIncarnation is the run_incarnation recorded in its provenance.
	RunIncarnation string
	// Intervals is the number of interval rows written for it, and
	// LastIntervalAt the newest interval timestamp.
	Intervals      int
	LastIntervalAt time.Time
}

// ProjectRef is one seeded project and its run count.
type ProjectRef struct {
	ID, Name string
	Runs     int
}

// Fixture describes what Seed wrote and creates the extra rows destructive
// benchmarks delete. It is not safe for concurrent use.
type Fixture struct {
	Size    Size
	Dialect Dialect
	// Epoch is the fixed "now" of the data set: every seeded timestamp is
	// before it. Victim audit events are dated years before it.
	Epoch time.Time
	// Projects in seed order; LargestProject has the most runs.
	Projects       []ProjectRef
	LargestProject ProjectRef
	// SampleRuns is a deterministic spread of terminal runs for point reads.
	SampleRuns []RunRef
	// Running is the active RUNNING run.
	Running RunRef
	// RowCounts is rows written per table.
	RowCounts map[string]int
	// SeedDuration is the wall time Seed took.
	SeedDuration time.Duration

	db       *sql.DB
	library  *library
	victims  int
	auditSeq int
	ticks    int
}

// Seed writes the fixture into db, which must hold a current APEX Load schema
// and no rows the fixture would collide with (a freshly created store).
func Seed(ctx context.Context, db *sql.DB, dialect Dialect, size Size) (*Fixture, error) {
	if err := size.validate(); err != nil {
		return nil, err
	}
	if dialect != SQLite && dialect != Postgres {
		return nil, fmt.Errorf("unknown dialect %q", dialect)
	}
	started := time.Now()
	f := &Fixture{
		Size:      size,
		Dialect:   dialect,
		Epoch:     fixtureEpoch,
		RowCounts: map[string]int{},
		db:        db,
	}
	lib := buildLibrary(size, f.Epoch)
	f.library = lib
	if err := f.writeLibrary(ctx, lib); err != nil {
		return nil, err
	}
	if err := f.writeRuns(ctx, lib); err != nil {
		return nil, err
	}
	if err := f.writeAudit(ctx, lib); err != nil {
		return nil, err
	}
	f.SeedDuration = time.Since(started)
	return f, nil
}

// fixtureEpoch is fixed so the data set never depends on the wall clock.
var fixtureEpoch = time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
