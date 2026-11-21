package scalefixture

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"time"
)

// Victims are extra rows a destructive benchmark creates untimed and then
// deletes timed, so the seeded data set keeps its size across iterations.
// They use identifier namespace 1 and their own reference-key environment, so
// they never collide with seeded rows or with each other.

// auditRetentionAge is how far before Epoch expired audit victims are dated;
// every seeded event is newer than Epoch-seedSpan, so a cutoff between the two
// deletes victims only.
const auditRetentionAge = 3 * 365 * 24 * time.Hour

func (f *Fixture) nextVictim() int {
	f.victims++
	return f.victims
}

func (f *Fixture) largestProjectDef() projectDef {
	for _, p := range f.library.projects {
		if p.id == f.LargestProject.ID {
			return p
		}
	}
	return f.library.projects[0]
}

// InsertVictimRun adds one finished run, with the short interval window, to
// the largest project and returns its id.
func (f *Fixture) InsertVictimRun(ctx context.Context) (string, error) {
	n := f.nextVictim()
	rng := rand.New(rand.NewSource(int64(n)))
	start := f.Epoch.Add(-time.Duration(n) * time.Minute)
	run := f.library.buildRun(rng, 1, n, victimEnv, f.Epoch.AddDate(0, 0, n), 1, f.largestProjectDef(), "COMPLETE", start, false, f.Size.ShortRunIntervals, f.Size.LongRunIntervals)
	return run.id, f.inTx(ctx, false, func(tx *sql.Tx) ([]*bulkWriter, error) {
		runs := newBulkWriter(ctx, tx, f.Dialect, testsTable)
		if err := runs.add(run.values()...); err != nil {
			return nil, err
		}
		if err := runs.flush(); err != nil {
			return nil, err
		}
		intervals := newBulkWriter(ctx, tx, f.Dialect, intervalsTable)
		return []*bulkWriter{runs, intervals}, run.writeIntervals(intervals)
	})
}

// InsertVictimScript adds one script no scenario or run references to the
// largest project and returns its id.
func (f *Fixture) InsertVictimScript(ctx context.Context) (string, error) {
	n := f.nextVictim()
	script := newScript(1, n*1_000, victimEnv, f.LargestProject.ID, f.Epoch.Add(-time.Hour))
	return script.id, f.inTx(ctx, false, func(tx *sql.Tx) ([]*bulkWriter, error) {
		scripts := newBulkWriter(ctx, tx, f.Dialect, scriptsTable)
		return []*bulkWriter{scripts}, scripts.add(script.values()...)
	})
}

// InsertVictimProject adds a project with the average footprint (scripts,
// scenarios, finished runs and their interval rows) and returns its id.
func (f *Fixture) InsertVictimProject(ctx context.Context) (string, error) {
	n := f.nextVictim()
	rng := rand.New(rand.NewSource(int64(n) << 8))
	created := f.Epoch.Add(-24 * time.Hour)
	lib := &library{users: f.library.users, groups: map[int]string{}}
	project := projectDef{id: fixtureID(kindProject, 1, n), name: fmt.Sprintf("Victim project %06d", n), createdAt: created}
	for k := 0; k < f.Size.ScriptsPerProject(); k++ {
		lib.scripts = append(lib.scripts, newScript(1, n*1_000+k, victimEnv, project.id, created))
		project.scripts = append(project.scripts, k)
	}
	for k := 0; k < f.Size.ScenariosPerProject(); k++ {
		lib.scenarios = append(lib.scenarios, newScenario(1, n*1_000+k, victimEnv, project, rng, created))
		project.scenarios = append(project.scenarios, k)
	}
	lib.projects = []projectDef{project}
	runs := make([]runSpec, f.Size.RunsPerProject())
	day := f.Epoch.AddDate(0, 0, n)
	for k := range runs {
		runs[k] = lib.buildRun(rng, 1, n*1_000_000+k, victimEnv, day, k+1, project, pickTerminalStatus(rng), created.Add(time.Duration(k)*time.Minute), false, f.Size.ShortRunIntervals, f.Size.LongRunIntervals)
	}
	return project.id, f.inTx(ctx, false, func(tx *sql.Tx) ([]*bulkWriter, error) {
		projects := newBulkWriter(ctx, tx, f.Dialect, projectsTable)
		scripts := newBulkWriter(ctx, tx, f.Dialect, scriptsTable)
		scenarios := newBulkWriter(ctx, tx, f.Dialect, scenariosTable)
		links := newBulkWriter(ctx, tx, f.Dialect, scenarioScriptsTable)
		tests := newBulkWriter(ctx, tx, f.Dialect, testsTable)
		intervals := newBulkWriter(ctx, tx, f.Dialect, intervalsTable)
		writers := []*bulkWriter{projects, scripts, scenarios, links, tests, intervals}
		if err := projects.add(projectValues(project)...); err != nil {
			return nil, err
		}
		for _, s := range lib.scripts {
			if err := scripts.add(s.values()...); err != nil {
				return nil, err
			}
		}
		for _, s := range lib.scenarios {
			if err := scenarios.add(s.values()...); err != nil {
				return nil, err
			}
		}
		for _, w := range writers[:3] {
			if err := w.flush(); err != nil {
				return nil, err
			}
		}
		for _, s := range lib.scenarios {
			for _, row := range s.scriptValues(lib) {
				if err := links.add(row...); err != nil {
					return nil, err
				}
			}
		}
		for k := range runs {
			if err := tests.add(runs[k].values()...); err != nil {
				return nil, err
			}
		}
		if err := tests.flush(); err != nil {
			return nil, err
		}
		for k := range runs {
			if err := runs[k].writeIntervals(intervals); err != nil {
				return nil, err
			}
		}
		return writers, nil
	})
}

// InsertExpiredAuditEvents adds count audit events older than every seeded
// event and returns a cutoff that selects exactly them.
func (f *Fixture) InsertExpiredAuditEvents(ctx context.Context, count int) (time.Time, error) {
	n := f.nextVictim()
	rng := rand.New(rand.NewSource(int64(n) << 16))
	cutoff := f.Epoch.Add(-auditRetentionAge)
	newest := cutoff.Add(-time.Duration(n) * time.Hour)
	return cutoff, f.inTx(ctx, false, func(tx *sql.Tx) ([]*bulkWriter, error) {
		events := newBulkWriter(ctx, tx, f.Dialect, auditEventsTable)
		for k := 0; k < count; k++ {
			if err := events.add(f.auditRow(rng, 1, n*10_000_000+k, newest.Add(-time.Duration(count-k)*time.Second))...); err != nil {
				return nil, err
			}
		}
		return []*bulkWriter{events}, nil
	})
}

// InsertRunningIntervals writes count interval rows for the RUNNING run at
// the next tick timestamps, directly and without the store's trim pacing, so
// a benchmark can time one trim over a known excess.
func (f *Fixture) InsertRunningIntervals(ctx context.Context, count int) error {
	first := f.ticks
	f.ticks += count
	run := runSpec{
		id: f.Running.ID, totalVUsers: 200, intervals: count, intervalStep: time.Second,
		// firstIntervalAt is start + 5s + step; place the first row at tick first.
		start: f.Running.LastIntervalAt.Add(time.Duration(first)*time.Second - 5*time.Second),
		seed:  int64(first) << 20,
	}
	return f.inTx(ctx, false, func(tx *sql.Tx) ([]*bulkWriter, error) {
		intervals := newBulkWriter(ctx, tx, f.Dialect, intervalsTable)
		return []*bulkWriter{intervals}, run.writeIntervals(intervals)
	})
}

// NextAuditEventID returns a fresh audit event id for insert benchmarks.
func (f *Fixture) NextAuditEventID() string {
	f.auditSeq++
	return fixtureID(kindAudit, 2, f.auditSeq)
}

// NextTick returns the next interval timestamp of the RUNNING run and a
// metrics payload of the shape the controller hands SaveHistory each tick.
// Ticks are numbered across all callers, so timestamps only move forward.
func (f *Fixture) NextTick() (time.Time, map[string]any) {
	tick := f.ticks
	f.ticks++
	at := f.Running.LastIntervalAt.Add(time.Duration(tick+1) * time.Second)
	rng := rand.New(rand.NewSource(int64(tick)))
	tps := 180 + 40*rng.Float64()
	avg := 240 + 60*rng.Float64()
	transactions := map[string]any{}
	for t, name := range transactionNames[:5] {
		transactions[name] = map[string]any{"name": name, "tps": tps / 5, "count": int64(tps / 5), "errors": int64(rng.Intn(2)), "avg_ms": avg * (0.6 + 0.2*float64(t))}
	}
	return at, map[string]any{
		"timestamp":          at,
		"active_vusers":      200,
		"tps":                tps,
		"avg_response_ms":    avg,
		"error_pct":          0.4,
		"total_transactions": int64(tick+1) * 200,
		"total_errors":       int64(tick+1) / 4,
		"p50_ms":             avg * 0.8,
		"p90_ms":             avg * 1.6,
		"p95_ms":             avg * 2.1,
		"p99_ms":             avg * 3.4,
		"transactions":       transactions,
	}
}
