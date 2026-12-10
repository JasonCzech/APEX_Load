//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// TestPostgresStressEntryPointsWithProjectDeleteNoDeadlock drives the real
// storage entry points, project delete among them, concurrently against one
// project and fails on any PostgreSQL deadlock (40P01), reporting the
// operations in flight when it was detected. STRESS_OPS narrows the
// operations (comma-separated names), STRESS_SKIP drops some; STRESS_SECONDS
// (default 8) and STRESS_WORKERS (default 8) size the run; STRESS_VERBOSE
// logs every non-deadlock refusal.

type stressOp struct {
	name string
	run  func(r *rand.Rand) error
}

func projectDeleteStressOps(s *SQLiteStore, project string) []stressOp {
	now := func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
	scripts := []string{project + "-s1", project + "-s2"}
	pool := project + "-p1"
	scenario := project + "-sc1"
	schedule := project + "-sch1"
	reservations := []string{project + "-r1", project + "-r2"}
	runs := []string{project + "-t1", project + "-t2", project + "-t3"}
	plan := project + "-pl1"
	pick := func(r *rand.Rand, ids []string) string { return ids[r.Intn(len(ids))] }
	runRecord := func(id string, status string) *TestRecord {
		record := &TestRecord{ID: id, Name: "run " + id, ProjectID: project, Status: status, StartTime: time.Unix(1_900_000_000, 0).UTC(), Duration: int64(time.Minute)}
		switch id {
		case runs[1]:
			record.Groups = []any{map[string]any{"script_id": scripts[0], "vusers": 1}}
		default:
			record.ScenarioID = scenario
			record.Groups = []any{}
		}
		return record
	}
	saveScript := func(id string, linkPool bool) error {
		script := &dsl.Script{ID: id, Name: "script " + id, Protocol: "http", ProjectID: project}
		if linkPool {
			script.DataSources = []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: pool}}
		}
		return s.SaveScript(script)
	}
	return []stressOp{
		{"saveProject", func(r *rand.Rand) error {
			return s.SaveProject(&Project{ID: project, Name: project, CreatedAt: now(), UpdatedAt: now()})
		}},
		{"savePool", func(r *rand.Rand) error {
			return s.SaveDataPool(&SharedDataPool{ID: pool, Name: "pool " + strconv.Itoa(r.Intn(3)), ProjectID: project})
		}},
		{"deletePool", func(r *rand.Rand) error { return s.DeleteDataPool(pool) }},
		{"saveScript", func(r *rand.Rand) error { return saveScript(pick(r, scripts), false) }},
		// The ...Each operations save every fixture row: the seed uses them,
		// so it never depends on which ids a random pick lands on.
		{"saveScriptEach", func(r *rand.Rand) error {
			for _, id := range scripts {
				if err := saveScript(id, false); err != nil {
					return err
				}
			}
			return nil
		}},
		{"saveReservationEach", func(r *rand.Rand) error {
			start := now().Add(time.Hour)
			for _, id := range reservations {
				if err := s.SaveCapacityReservation(&CapacityReservation{ID: id, ProjectID: project, StartAt: start, EndAt: start.Add(2 * time.Hour), ApprovalState: "pending"}); err != nil {
					return err
				}
			}
			return nil
		}},
		{"saveRunEach", func(r *rand.Rand) error {
			for _, id := range runs {
				if err := s.SaveTest(runRecord(id, "QUEUED")); err != nil {
					return err
				}
			}
			return nil
		}},
		{"saveScriptLinked", func(r *rand.Rand) error { return saveScript(scripts[1], true) }},
		{"deleteScript", func(r *rand.Rand) error { return s.DeleteScript(pick(r, scripts)) }},
		{"saveScenario", func(r *rand.Rand) error {
			return s.SaveScenarioWithDataPoolBindings(&Scenario{ID: scenario, Name: "scenario", ProjectID: project, Duration: "1m", CreatedAt: now(), UpdatedAt: now()},
				[]ScenarioScript{{ScriptID: scripts[0], Name: "a", VUsers: 1}, {ScriptID: scripts[1], Name: "b", VUsers: 1}},
				[]ScenarioDataPoolBinding{{ID: scenario + "-b1", PoolID: pool, Alias: "users", AccessMode: "read", SelectionStrategy: "sequential"}})
		}},
		{"saveScenarioPlain", func(r *rand.Rand) error {
			return s.SaveScenario(&Scenario{ID: scenario, Name: "scenario", ProjectID: project, Duration: "1m", CreatedAt: now(), UpdatedAt: now()},
				[]ScenarioScript{{ScriptID: scripts[0], Name: "a", VUsers: 1}})
		}},
		{"deleteScenario", func(r *rand.Rand) error { return s.DeleteScenario(scenario) }},
		{"saveSchedule", func(r *rand.Rand) error {
			sched := &ScenarioSchedule{ID: schedule, ScenarioID: scenario, ProjectID: project, Name: "n", CronExpr: "0 * * * *", Timezone: "UTC", Enabled: true, CreatedAt: now(), UpdatedAt: now()}
			if r.Intn(2) == 0 {
				sched.TimeslotID = reservations[0]
			}
			return s.SaveScenarioSchedule(sched)
		}},
		{"updateSchedule", func(r *rand.Rand) error {
			current, err := s.GetScenarioSchedule(schedule)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && current == nil) {
				return nil
			}
			if err != nil {
				return err
			}
			expected := current.Revision
			current.Revision++
			current.Name = "n" + strconv.Itoa(r.Intn(5))
			current.LastRunTestID = pick(r, runs)
			if r.Intn(2) == 0 {
				current.TimeslotID = reservations[0]
			} else {
				current.TimeslotID = ""
			}
			current.UpdatedAt = now()
			_, err = s.UpdateScenarioScheduleIfRevision(current, expected)
			return err
		}},
		{"deleteSchedule", func(r *rand.Rand) error { return s.DeleteScenarioSchedule(schedule) }},
		{"createOccurrence", func(r *rand.Rand) error {
			planned := time.Unix(1_900_000_000+int64(r.Intn(4))*3600, 0).UTC()
			occurrence := &ScenarioScheduleOccurrence{ID: fmt.Sprintf("%s-occ-%d", schedule, planned.Unix()), ScheduleID: schedule, ScenarioID: scenario, ProjectID: project,
				ScheduleRevision: 1, PlannedAt: planned, Status: "materialized", CreatedAt: now(), UpdatedAt: now()}
			if r.Intn(2) == 0 {
				occurrence.TestID = pick(r, runs)
			}
			_, err := s.CreateScenarioScheduleOccurrenceIfAbsent(occurrence)
			return err
		}},
		{"deleteOccurrences", func(r *rand.Rand) error {
			_, err := s.DeleteTerminalScenarioScheduleOccurrencesBefore(now().Add(100*365*24*time.Hour), 100)
			return err
		}},
		{"saveReservation", func(r *rand.Rand) error {
			start := now().Add(time.Hour)
			return s.SaveCapacityReservation(&CapacityReservation{ID: pick(r, reservations), ProjectID: project, StartAt: start, EndAt: start.Add(2 * time.Hour), ApprovalState: "pending"})
		}},
		{"approveReservation", func(r *rand.Rand) error {
			_, err := s.UpdateCapacityReservationApprovalState(pick(r, reservations), []string{"pending", "rejected"}, "approved", now())
			return err
		}},
		{"rejectReservation", func(r *rand.Rand) error {
			_, err := s.UpdateCapacityReservationApprovalState(pick(r, reservations), []string{"pending", "approved"}, "rejected", now())
			return err
		}},
		{"deleteReservation", func(r *rand.Rand) error { return s.DeleteCapacityReservation(pick(r, reservations)) }},
		{"reservationRetention", func(r *rand.Rand) error {
			_, err := s.DeleteCapacityReservationsEndedBefore(now().Add(100 * 365 * 24 * time.Hour))
			return err
		}},
		{"bindReservation", func(r *rand.Rand) error {
			_, err := s.BindCapacityReservationToTest(reservations[1], runs[2], now())
			return err
		}},
		{"createAndBind", func(r *rand.Rand) error {
			record := runRecord(runs[2], "SCHEDULED")
			slot := reservations[1]
			record.TimeslotID = &slot
			_, err := s.CreateTestAndBindCapacityReservation(record, reservations[1], now())
			return err
		}},
		{"saveRun", func(r *rand.Rand) error { return s.SaveTest(runRecord(pick(r, runs), "QUEUED")) }},
		{"abortRun", func(r *rand.Rand) error {
			record := runRecord(pick(r, runs), "ABORTED")
			end := now()
			record.EndTime = &end
			return s.SaveTest(record)
		}},
		{"statusRun", func(r *rand.Rand) error {
			end := now()
			return s.UpdateTestStatus(pick(r, runs), "COMPLETE", &end, "")
		}},
		{"startRun", func(r *rand.Rand) error {
			stored, err := s.GetTest(pick(r, runs))
			if errors.Is(err, sql.ErrNoRows) || (err == nil && stored == nil) {
				return nil
			}
			if err != nil {
				return err
			}
			stored.Status = "INITIALIZING"
			return s.SaveTestStartIfNoDeploymentLease(stored, "aud-deploy", "", "")
		}},
		{"deleteRun", func(r *rand.Rand) error { return s.DeleteTest(pick(r, runs)) }},
		{"noteRun", func(r *rand.Rand) error {
			return s.CreateTestNoteAndArchiveRefresh(&TestNote{ID: fmt.Sprintf("note-%d", r.Int63()), TestID: pick(r, runs), Body: "n", CreatedAt: now(), UpdatedAt: now()})
		}},
		{"stampPruned", func(r *rand.Rand) error {
			_, err := s.StampIntervalRowsPruned(context.Background(), pick(r, runs), now(), now())
			return err
		}},
		{"systemSettings", func(r *rand.Rand) error { return s.SaveSetting("system_settings", `{"n":`+strconv.Itoa(r.Intn(9))+`}`) }},
		{"savePlan", func(r *rand.Rand) error {
			p := &ExecutionPlan{ID: plan, ProjectID: project, Name: "p", RunMode: "sequential", CreatedAt: now(), UpdatedAt: now()}
			if r.Intn(2) == 0 {
				slot := reservations[0]
				p.TimeslotID = &slot
			}
			return s.SaveExecutionPlan(p)
		}},
		{"planApproval", func(r *rand.Rand) error {
			return s.SaveExecutionPlanApproval(&ExecutionPlanApproval{ID: plan + "-ap", PlanID: plan, ProjectID: project, Policy: "manual", Status: "pending", RequestedAt: now(), CreatedAt: now(), UpdatedAt: now()})
		}},
		{"deletePlan", func(r *rand.Rand) error { return s.DeleteExecutionPlan(plan) }},
		{"saveServiceAccount", func(r *rand.Rand) error {
			id := project + "-sa" + strconv.Itoa(r.Intn(2))
			account := &ServiceAccount{ID: id, Name: id, KeyHash: id + "-hash", Active: true, ProjectRoles: map[string][]string{project: {"viewer"}}, CreatedAt: now(), UpdatedAt: now()}
			if existing, err := s.GetServiceAccount(id); err == nil && existing != nil {
				account.CreatedAt = existing.CreatedAt
				if r.Intn(2) == 0 {
					account.ProjectRoles = nil
				}
				_, err := s.UpdateServiceAccountMetadata(account, existing.UpdatedAt)
				return err
			}
			return s.SaveServiceAccount(account)
		}},
		{"bumpRefresh", func(r *rand.Rand) error {
			_, err := s.BumpArchiveRefreshJob(pick(r, runs))
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}},
		{"finalizationJob", func(r *rand.Rand) error {
			run := pick(r, runs)
			err := s.SaveArchiveFinalizationJob(&ArchiveFinalizationJob{TestID: run, ProjectID: project,
				ArchiveRecord: RunArchiveRecord{TestID: run, ArchivePath: "/tmp/a", ManifestPath: "/tmp/a/manifest.json"}})
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}},
		{"grafanaSnapshot", func(r *rand.Rand) error {
			err := s.SaveGrafanaDashboardSnapshot(&GrafanaDashboardSnapshot{TestID: pick(r, runs), ProjectID: project, Payload: []byte(`{"dashboard":{}}`)})
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}},
		{"deleteProject", func(r *rand.Rand) error { return s.DeleteProject(project) }},
	}
}

func stressIsDeadlock(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	return strings.Contains(text, "40P01") || strings.Contains(strings.ToLower(text), "deadlock detected")
}

func TestPostgresStressEntryPointsWithProjectDeleteNoDeadlock(t *testing.T) {
	seconds := 8
	if v, err := strconv.Atoi(os.Getenv("STRESS_SECONDS")); err == nil && v > 0 {
		seconds = v
	}
	workers := 8
	if v, err := strconv.Atoi(os.Getenv("STRESS_WORKERS")); err == nil && v > 0 {
		workers = v
	}
	store := openRaceStore(t, "race_pdstress")
	s := store.SQLiteStore
	const project = "pd-stress"
	all := projectDeleteStressOps(s, project)
	ops := all
	if filter := strings.TrimSpace(os.Getenv("STRESS_OPS")); filter != "" {
		wanted := map[string]bool{}
		for _, name := range strings.Split(filter, ",") {
			wanted[strings.TrimSpace(name)] = true
		}
		ops = nil
		for _, op := range all {
			if wanted[op.name] {
				ops = append(ops, op)
			}
		}
	}
	if skip := strings.TrimSpace(os.Getenv("STRESS_SKIP")); skip != "" {
		unwanted := map[string]bool{}
		for _, name := range strings.Split(skip, ",") {
			unwanted[strings.TrimSpace(name)] = true
		}
		var kept []stressOp
		for _, op := range ops {
			if !unwanted[op.name] {
				kept = append(kept, op)
			}
		}
		ops = kept
	}
	// Seed in dependency order, ignoring refusals.
	seedRand := rand.New(rand.NewSource(1))
	for _, name := range []string{"saveProject", "savePool", "saveScriptEach", "saveScriptLinked", "saveScenario", "saveReservationEach", "saveSchedule", "saveRunEach", "savePlan"} {
		for _, op := range all {
			if op.name == name {
				if err := op.run(seedRand); err != nil {
					t.Fatalf("seed %s: %v", name, err)
				}
			}
		}
	}
	var inflight sync.Map
	var total, failed, deadlocks atomic.Int64
	type report struct {
		op, err, others string
	}
	var mu sync.Mutex
	var reports []report
	errorKinds := map[string]int{}
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(w) + time.Now().UnixNano()))
			for time.Now().Before(deadline) {
				op := ops[r.Intn(len(ops))]
				inflight.Store(w, op.name)
				err := op.run(r)
				total.Add(1)
				if err != nil {
					failed.Add(1)
					if stressIsDeadlock(err) {
						deadlocks.Add(1)
						var others []string
						inflight.Range(func(key, value any) bool {
							if key.(int) != w {
								others = append(others, value.(string))
							}
							return true
						})
						sort.Strings(others)
						mu.Lock()
						detail := err.Error()
						var pgErr *pgconn.PgError
						if errors.As(err, &pgErr) {
							detail = pgErr.Message + " | " + pgErr.Detail + " | where: " + pgErr.Where
						}
						reports = append(reports, report{op.name, detail, strings.Join(others, ",")})
						mu.Unlock()
					} else {
						text := err.Error()
						if i := strings.Index(text, "ERROR:"); i >= 0 {
							text = text[i:]
							// Keep the constraint and tables, drop the key values.
							if j := strings.Index(text, " (SQLSTATE"); j >= 0 {
								text = text[:j]
							}
						} else if len(text) > 110 {
							text = text[:110]
						}
						mu.Lock()
						// A foreign-key refusal is named (ErrReferenceConflict,
						// a 409 at the API): not a raw refusal.
						if errors.Is(err, ErrReferenceConflict) {
							text = "[reference conflict] " + text
						}
						errorKinds[op.name+": "+text]++
						mu.Unlock()
					}
				}
				inflight.Delete(w)
			}
		}(w)
	}
	wg.Wait()
	var kinds []string
	for kind, n := range errorKinds {
		kinds = append(kinds, fmt.Sprintf("%5d  %s", n, kind))
	}
	sort.Strings(kinds)
	if os.Getenv("STRESS_VERBOSE") != "" {
		t.Logf("non-deadlock errors:\n%s", strings.Join(kinds, "\n"))
	} else {
		var unexpected []string
		for _, kind := range kinds {
			lower := strings.ToLower(kind)
			if (strings.Contains(lower, "error:") || strings.Contains(lower, "violates")) && !strings.Contains(lower, "[reference conflict]") {
				unexpected = append(unexpected, kind)
			}
		}
		t.Logf("non-deadlock errors that look like raw database refusals:\n%s", strings.Join(unexpected, "\n"))
	}
	t.Logf("%d operations, %d refused, %d deadlocks", total.Load(), failed.Load(), deadlocks.Load())
	byPair := map[string]int{}
	for i, r := range reports {
		byPair[r.op]++
		if i < 12 {
			t.Logf("DEADLOCK in %s (others in flight: %s): %s", r.op, r.others, r.err)
		}
	}
	if deadlocks.Load() != 0 {
		t.Fatalf("%d deadlocks; victims by operation: %v", deadlocks.Load(), byPair)
	}
}

// TestPostgresScenarioWriterRacingRecreateDoesNotDeadlockProjectDelete
// narrows the stress above to the scenario writers that lock a scenario's
// project only when the scenario exists (lockScenarioExistingProjectTx). A
// delete that read the scenario as missing, while a save recreated it and
// committed before the delete's next statement, used to go on and lock the
// new row with no project lock; its scenario_scripts delete then key-shared
// the project from the revision trigger's second write of that row, crossing
// a DeleteProject that held the project FOR UPDATE and waited for the row
// (about one deadlock a second here before the fix).
func TestPostgresScenarioWriterRacingRecreateDoesNotDeadlockProjectDelete(t *testing.T) {
	store := openRaceStore(t, "race_scnrecreate")
	s := store.SQLiteStore
	const project = "pd-recreate"
	ops := map[string]stressOp{}
	for _, op := range projectDeleteStressOps(s, project) {
		ops[op.name] = op
	}
	seed := rand.New(rand.NewSource(1))
	for _, name := range []string{"saveProject", "saveScriptEach", "saveScenarioPlain"} {
		if err := ops[name].run(seed); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	deadline := time.Now().Add(6 * time.Second)
	var total, deadlocks atomic.Int64
	var mu sync.Mutex
	var first string
	var wg sync.WaitGroup
	loop := func(seed int64, names ...string) {
		defer wg.Done()
		r := rand.New(rand.NewSource(seed + time.Now().UnixNano()))
		for time.Now().Before(deadline) {
			for _, name := range names {
				err := ops[name].run(r)
				total.Add(1)
				if !stressIsDeadlock(err) {
					continue
				}
				deadlocks.Add(1)
				mu.Lock()
				if first == "" {
					first = name + ": " + err.Error()
					var pgErr *pgconn.PgError
					if errors.As(err, &pgErr) {
						first += " | " + pgErr.Detail + " | where: " + pgErr.Where
					}
				}
				mu.Unlock()
			}
		}
	}
	for w := int64(0); w < 3; w++ {
		wg.Add(2)
		go loop(w, "saveScenarioPlain")
		go loop(10+w, "deleteScenario")
	}
	wg.Add(1)
	go loop(99, "deleteProject", "saveProject", "saveScriptEach")
	wg.Wait()
	t.Logf("%d operations, %d deadlocks", total.Load(), deadlocks.Load())
	if deadlocks.Load() != 0 {
		t.Fatalf("%d deadlocks; first: %s", deadlocks.Load(), first)
	}
}
