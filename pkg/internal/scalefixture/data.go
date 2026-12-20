package scalefixture

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/refkey"
)

// Values the storage package defines; the fixture writes rows exactly as the
// store's writers would.
const (
	defaultDomainID             = "default"
	defaultProjectID            = "unassigned"
	defaultRepositoryCategoryID = "uncategorized"
	intervalSchemaVersion       = "apexload.interval-summary.v9"
	fixtureEnv                  = "local"
	victimEnv                   = "victim"
)

// seedSpan is how far back seeded start times reach.
const seedSpan = 730 * 24 * time.Hour

// Identifier kinds. IDs are UUID-shaped, unique per kind and namespace, and
// stable across runs: namespace 0 is the seeded data set, 1 the victims.
const (
	kindProject uint16 = iota + 1
	kindScript
	kindScenario
	kindRun
	kindIncarnation
	kindAudit
)

func fixtureID(kind uint16, namespace uint32, n int) string {
	return fmt.Sprintf("5ca1e%03x-%04x-4000-8000-%012x", namespace&0xfff, kind, n)
}

var (
	terminalStatuses = []struct {
		status string
		weight int
	}{{"COMPLETE", 80}, {"FAILED", 14}, {"ABORTED", 6}}
	// activeStatuses cycles over the newest runs; index 0 is the RUNNING run.
	activeStatuses = []string{"RUNNING", "PENDING", "QUEUED", "PAUSED", "INITIALIZING", "STOPPING", "SHAKEOUT"}
	runDurations   = []time.Duration{5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour}
	failureReasons = []string{
		"threshold breached: p95 response time above 800 ms for 60 s",
		"generator pool lost 2 of 4 generators",
		"error rate above 5% for 30 s",
		"script initialization failed: data pool orders exhausted",
	}
	transactionNames = []string{"login", "search_catalog", "view_item", "add_to_cart", "checkout", "logout"}
	auditActions     = []struct {
		action, resourceType string
	}{
		{"test.start", "test"}, {"test.stop", "test"}, {"test.create", "test"}, {"script.update", "script"},
		{"script.create", "script"}, {"scenario.update", "scenario"}, {"auth.login", "session"},
		{"project.settings.update", "project"}, {"report.export", "test"}, {"secret.read", "secret"},
	}
)

func runStarted(status string) bool {
	switch status {
	case "PENDING", "QUEUED", "INITIALIZING", "SHAKEOUT":
		return false
	}
	return true
}

type fixtureUser struct{ subject, display string }

func users() []fixtureUser {
	all := make([]fixtureUser, 40)
	for i := range all {
		all[i] = fixtureUser{subject: fmt.Sprintf("user-%02d@example.test", i), display: fmt.Sprintf("Fixture User %02d", i)}
	}
	return all
}

type scriptDef struct {
	id, refKey, name, projectID string
	script                      *dsl.Script
	config, actions             string
	createdAt                   time.Time
}

type scenarioDef struct {
	id, refKey, name, projectID string
	scripts                     []int
	vusers                      []int
	createdAt                   time.Time
}

type projectDef struct {
	id, name  string
	scripts   []int
	scenarios []int
	createdAt time.Time
}

type library struct {
	projects  []projectDef
	scripts   []scriptDef
	scenarios []scenarioDef
	users     []fixtureUser
	// groups caches groups_json per scenario index, and per script index
	// (offset by len(scenarios)) for ad hoc runs.
	groups map[int]string
}

func newScript(namespace uint32, n int, env string, projectID string, createdAt time.Time) scriptDef {
	actionCount := 4 + n%9
	methods := []string{"GET", "GET", "POST", "GET", "PUT"}
	actions := make([]dsl.Action, actionCount)
	for a := range actions {
		method := methods[a%len(methods)]
		action := dsl.Action{
			Name:    fmt.Sprintf("%s_%s_%02d", method, transactionNames[a%len(transactionNames)], a),
			Type:    "http",
			Method:  method,
			Target:  fmt.Sprintf("/api/v%d/%s/{{data.orders.id}}", 1+a%2, transactionNames[a%len(transactionNames)]),
			Headers: map[string]string{"Accept": "application/json", "X-Correlation-ID": "{{run.id}}-{{vuser.id}}"},
			Assertions: []dsl.Assertion{
				{Type: "status_code", Expected: 200},
				{Type: "response_time_ms", Max: 2_000},
			},
		}
		if method != "GET" {
			action.Headers["Content-Type"] = "application/json"
			action.Body = `{"order":"{{data.orders.id}}","quantity":{{param.quantity}},"note":"scale fixture"}`
		}
		actions[a] = action
	}
	name := fmt.Sprintf("%s order flow %04d", strings.ToUpper(env[:1])+env[1:], n)
	script := &dsl.Script{
		ID:        fixtureID(kindScript, namespace, n),
		RefKey:    refkey.Script(env, n+1, 1),
		Name:      name,
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: projectID,
		Config:    dsl.ScriptConfig{BaseURL: fmt.Sprintf("https://shop-%02d.example.test", n%17)},
		Actions:   actions,
	}
	config, _ := json.Marshal(script.Config)
	actionsJSON, _ := json.Marshal(script.Actions)
	return scriptDef{id: script.ID, refKey: script.RefKey, name: name, projectID: projectID, script: script, config: string(config), actions: string(actionsJSON), createdAt: createdAt}
}

func (s scriptDef) values() []any {
	return []any{
		s.id, s.refKey, s.name, "http", "1.0.0", s.projectID, "scale-fixture", "",
		"null", "null", s.config, "null", "null", "null", s.actions, "null",
		s.createdAt, s.createdAt,
	}
}

func newScenario(namespace uint32, n int, env string, project projectDef, rng *rand.Rand, createdAt time.Time) scenarioDef {
	count := 1 + rng.Intn(min(4, len(project.scripts)))
	scenario := scenarioDef{
		id:        fixtureID(kindScenario, namespace, n),
		refKey:    refkey.Scenario(env, n+1),
		name:      fmt.Sprintf("%s peak load %04d", project.name, n),
		projectID: project.id,
		createdAt: createdAt,
	}
	start := rng.Intn(len(project.scripts))
	for k := 0; k < count; k++ {
		scenario.scripts = append(scenario.scripts, project.scripts[(start+k)%len(project.scripts)])
		scenario.vusers = append(scenario.vusers, 10*(1+rng.Intn(20)))
	}
	return scenario
}

func (s scenarioDef) values() []any {
	return []any{s.id, s.projectID, s.refKey, s.name, "30m", "", "duration", false, false, s.createdAt, s.createdAt}
}

func (s scenarioDef) scriptValues(lib *library) [][]any {
	rows := make([][]any, len(s.scripts))
	for k, script := range s.scripts {
		rows[k] = []any{s.id, k, lib.scripts[script].name, lib.scripts[script].id, s.vusers[k], "2m", "1m", ""}
	}
	return rows
}

func buildLibrary(size Size, epoch time.Time) *library {
	rng := rand.New(rand.NewSource(0x5ca1e1))
	lib := &library{users: users(), groups: map[int]string{}}
	libraryStart := epoch.Add(-seedSpan - 30*24*time.Hour)
	for p := 0; p < size.Projects; p++ {
		lib.projects = append(lib.projects, projectDef{
			id:        fixtureID(kindProject, 0, p),
			name:      fmt.Sprintf("Fixture project %03d", p),
			createdAt: libraryStart.Add(time.Duration(p) * time.Hour),
		})
	}
	for n := 0; n < size.Scripts; n++ {
		project := &lib.projects[n%size.Projects]
		lib.scripts = append(lib.scripts, newScript(0, n, fixtureEnv, project.id, libraryStart.Add(time.Duration(n)*time.Minute)))
		project.scripts = append(project.scripts, n)
	}
	for n := 0; n < size.Scenarios; n++ {
		project := &lib.projects[n%size.Projects]
		lib.scenarios = append(lib.scenarios, newScenario(0, n, fixtureEnv, *project, rng, libraryStart.Add(time.Duration(n)*time.Minute)))
		project.scenarios = append(project.scenarios, n)
	}
	return lib
}

// legacyHierarchy is the legacy application and release the store gives a
// project (storage.legacyApplicationID and legacyReleaseID, which this package
// cannot import): "legacy" and "legacy-imported", suffixed with the first 12
// hex digits of the SHA-1 of the project id. Before Phase 1 of the
// data-model remediation the store's first open after the bulk load wrote
// them into every seeded run (ensureLegacyProjectHierarchiesTx), and the
// WP0.2 baseline was measured on that data. That backfill now runs once per
// database, and the fixture's first open happens before the rows exist, so
// the fixture writes what the backfill would have: the two rows per project
// and the ids on every seeded run. Victim rows keep none, as in the
// baseline, where they were written after the converging open.
// TestScaleFixtureMatchesStoreLegacyHierarchy (pkg/storage) holds the two
// derivations together.
func legacyHierarchy(projectID string) (applicationID, releaseID string) {
	// The default project (storage.DefaultProjectID; a blank id normalizes to
	// it) keeps the unsuffixed ids, as storage.legacyApplicationID does.
	if projectID == "" || projectID == defaultProjectID {
		return "legacy", "legacy-imported"
	}
	sum := sha1.Sum([]byte(projectID))
	suffix := "-" + hex.EncodeToString(sum[:])[:12]
	return "legacy" + suffix, "legacy-imported" + suffix
}

// LegacyHierarchy exposes legacyHierarchy to the storage tests that check it.
func LegacyHierarchy(projectID string) (applicationID, releaseID string) {
	return legacyHierarchy(projectID)
}

func projectValues(p projectDef) []any {
	return []any{p.id, defaultDomainID, defaultRepositoryCategoryID, p.name, `{"description":"scale fixture project"}`, p.createdAt, p.createdAt}
}

func (f *Fixture) writeLibrary(ctx context.Context, lib *library) error {
	return f.inTx(ctx, true, func(tx *sql.Tx) ([]*bulkWriter, error) {
		projects := newBulkWriter(ctx, tx, f.Dialect, projectsTable)
		for _, p := range lib.projects {
			if err := projects.add(projectValues(p)...); err != nil {
				return nil, err
			}
		}
		scripts := newBulkWriter(ctx, tx, f.Dialect, scriptsTable)
		scenarios := newBulkWriter(ctx, tx, f.Dialect, scenariosTable)
		links := newBulkWriter(ctx, tx, f.Dialect, scenarioScriptsTable)
		applications := newBulkWriter(ctx, tx, f.Dialect, applicationsTable)
		releases := newBulkWriter(ctx, tx, f.Dialect, releasesTable)
		ordered := []*bulkWriter{projects, applications, releases, scripts, scenarios, links}
		// Flush in foreign-key order before the next table's rows go out.
		if err := projects.flush(); err != nil {
			return nil, err
		}
		for _, p := range lib.projects {
			applicationID, releaseID := legacyHierarchy(p.id)
			if err := applications.add(applicationID, p.id, "Legacy", p.createdAt, p.createdAt); err != nil {
				return nil, err
			}
			if err := releases.add(releaseID, applicationID, p.id, releaseID, "Imported Legacy", p.createdAt, p.createdAt); err != nil {
				return nil, err
			}
		}
		if err := applications.flush(); err != nil {
			return nil, err
		}
		if err := releases.flush(); err != nil {
			return nil, err
		}
		for _, s := range lib.scripts {
			if err := scripts.add(s.values()...); err != nil {
				return nil, err
			}
		}
		if err := scripts.flush(); err != nil {
			return nil, err
		}
		for _, s := range lib.scenarios {
			if err := scenarios.add(s.values()...); err != nil {
				return nil, err
			}
		}
		if err := scenarios.flush(); err != nil {
			return nil, err
		}
		for _, s := range lib.scenarios {
			for _, row := range s.scriptValues(lib) {
				if err := links.add(row...); err != nil {
					return nil, err
				}
			}
		}
		return ordered, nil
	})
}

// groupsJSON renders the groups snapshot a run stores: one group per scenario
// script, each carrying the runtime script copy the controller persists.
func (lib *library) groupsJSON(key int, scripts []int, vusers []int, duration time.Duration) string {
	if cached, ok := lib.groups[key]; ok {
		return cached
	}
	type group struct {
		Name           string      `json:"name"`
		ScriptID       string      `json:"script_id"`
		ScriptName     string      `json:"script_name"`
		Protocol       string      `json:"protocol"`
		VUsers         int         `json:"vusers"`
		TargetDuration string      `json:"target_duration,omitempty"`
		RampUp         string      `json:"ramp_up,omitempty"`
		RampDown       string      `json:"ramp_down,omitempty"`
		RuntimeScript  *dsl.Script `json:"runtime_script,omitempty"`
	}
	groups := make([]group, len(scripts))
	for k, index := range scripts {
		s := lib.scripts[index]
		groups[k] = group{Name: s.name, ScriptID: s.id, ScriptName: s.name, Protocol: "http", VUsers: vusers[k], TargetDuration: duration.String(), RampUp: "2m", RampDown: "1m", RuntimeScript: s.script}
	}
	encoded, _ := json.Marshal(groups)
	lib.groups[key] = string(encoded)
	return lib.groups[key]
}

// runSpec is one run row and the interval rows that belong to it.
type runSpec struct {
	id, refKey, name, status, projectID string
	scenarioID                          any
	groupsJSON                          string
	totalVUsers                         int
	duration                            time.Duration
	start                               time.Time
	started, ended                      any
	// pendingSince and pausedAt are the state columns the PENDING/QUEUED
	// and PAUSED transitions set.
	pendingSince, pausedAt any
	errText                any
	// applicationID and releaseID are the project's legacy hierarchy on
	// seeded runs and nil (NULL) on victim runs; see legacyHierarchy.
	applicationID, releaseID any
	createdBy                fixtureUser
	stoppedBy                *fixtureUser
	incarnation              string
	intervals                int
	intervalStep             time.Duration
	seed                     int64
}

func (r *runSpec) values() []any {
	var stoppedSubject, stoppedDisplay any
	if r.stoppedBy != nil {
		stoppedSubject, stoppedDisplay = r.stoppedBy.subject, r.stoppedBy.display
	}
	provenance := fmt.Sprintf(`{"run_incarnation":%q,"source":"scale-fixture","recorded_at":%q,"controller":"controller-0"}`, r.incarnation, r.start.Format(time.RFC3339Nano))
	return []any{
		r.id, r.refKey, r.name, r.status, r.scenarioID, r.projectID, "duration",
		false, false, "", r.totalVUsers, int64(r.duration),
		r.start, r.started, r.ended, r.pendingSince, r.pausedAt, r.errText,
		r.createdBy.subject, r.createdBy.display, r.createdBy.subject, r.createdBy.display,
		stoppedSubject, stoppedDisplay, r.groupsJSON, provenance,
		r.applicationID, r.releaseID,
	}
}

// firstIntervalAt is the timestamp of the run's first interval row.
func (r *runSpec) firstIntervalAt() time.Time { return r.start.Add(5*time.Second + r.intervalStep) }

func (r *runSpec) lastIntervalAt() time.Time {
	if r.intervals == 0 {
		return time.Time{}
	}
	return r.firstIntervalAt().Add(time.Duration(r.intervals-1) * r.intervalStep)
}

func (r *runSpec) writeIntervals(w *bulkWriter) error {
	rng := rand.New(rand.NewSource(r.seed))
	baseTPS := 20 + float64(r.totalVUsers)*0.8
	baseMs := 120 + float64(rng.Intn(400))
	var total, errors int64
	at := r.firstIntervalAt()
	for k := 0; k < r.intervals; k++ {
		tps := baseTPS * (0.9 + 0.2*rng.Float64())
		avg := baseMs * (0.85 + 0.3*rng.Float64())
		errorPct := math.Round(rng.Float64()*150) / 100
		count := int64(tps * r.intervalStep.Seconds())
		total += count
		errors += int64(float64(count) * errorPct / 100)
		if err := w.add(r.id, intervalSchemaVersion, at, r.totalVUsers, tps, avg, errorPct, total, errors,
			avg*0.8, avg*1.6, avg*2.1, avg*3.4, intervalTransactionsJSON(tps, avg, count, errorPct)); err != nil {
			return err
		}
		at = at.Add(r.intervalStep)
	}
	return nil
}

// intervalTransactionsJSON renders the per-transaction breakdown SaveHistory
// stores in transactions_json. The controller sends it on every tick, so every
// interval row carries one.
func intervalTransactionsJSON(tps, avg float64, count int64, errorPct float64) string {
	var b strings.Builder
	b.Grow(400)
	b.WriteByte('{')
	for t, name := range transactionNames[:5] {
		if t > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `%q:{"name":%q,"tps":%.2f,"count":%d,"errors":%d,"avg_ms":%.1f}`, name, name, tps/5, count/5, int64(float64(count/5)*errorPct/100), avg*(0.6+0.2*float64(t)))
	}
	b.WriteByte('}')
	return b.String()
}

func pickTerminalStatus(rng *rand.Rand) string {
	n := rng.Intn(100)
	for _, s := range terminalStatuses {
		if n < s.weight {
			return s.status
		}
		n -= s.weight
	}
	return terminalStatuses[0].status
}

// buildRun shapes run n of namespace for project. intervals of zero means the
// run has not started.
func (lib *library) buildRun(rng *rand.Rand, namespace uint32, n int, env string, refDay time.Time, refSeq int, project projectDef, status string, start time.Time, long bool, shortIntervals, longIntervals int) runSpec {
	run := runSpec{
		id:         fixtureID(kindRun, namespace, n),
		refKey:     refkey.Run(env, refDay, refSeq),
		status:     status,
		projectID:  project.id,
		scenarioID: nil,
		// The store writes an empty error, never NULL, and scans it into a string.
		errText:     "",
		start:       start,
		createdBy:   lib.users[rng.Intn(len(lib.users))],
		incarnation: fixtureID(kindIncarnation, namespace, n),
		seed:        int64(namespace)<<40 | int64(n),
	}
	run.duration = runDurations[rng.Intn(len(runDurations))]
	if long && run.duration < time.Hour {
		run.duration = time.Hour
	}
	var scripts, vusers []int
	var groupKey int
	if rng.Intn(5) == 0 || len(project.scenarios) == 0 {
		script := project.scripts[rng.Intn(len(project.scripts))]
		scripts, vusers = []int{script}, []int{50}
		groupKey = len(lib.scenarios) + script
		run.name = fmt.Sprintf("Ad hoc %s", lib.scripts[script].name)
	} else {
		index := project.scenarios[rng.Intn(len(project.scenarios))]
		scenario := lib.scenarios[index]
		run.scenarioID = scenario.id
		scripts, vusers = scenario.scripts, scenario.vusers
		groupKey = index
		run.name = scenario.name
	}
	for _, v := range vusers {
		run.totalVUsers += v
	}
	run.groupsJSON = lib.groupsJSON(groupKey, scripts, vusers, run.duration)
	if status == "PENDING" || status == "QUEUED" {
		run.pendingSince = start
	}
	if !runStarted(status) {
		return run
	}
	started := start.Add(5 * time.Second)
	run.started = started
	if status == "PAUSED" {
		run.pausedAt = started.Add(run.duration / 2)
	}
	if long {
		run.intervals, run.intervalStep = longIntervals, time.Second
	} else {
		run.intervals, run.intervalStep = shortIntervals, max(time.Second, run.duration/time.Duration(shortIntervals))
	}
	switch status {
	case "COMPLETE":
		run.ended = started.Add(run.duration)
	case "FAILED":
		run.ended = started.Add(run.duration / 2)
		run.errText = failureReasons[rng.Intn(len(failureReasons))]
	case "ABORTED":
		run.ended = started.Add(run.duration / 3)
		stopper := lib.users[rng.Intn(len(lib.users))]
		run.stoppedBy = &stopper
	}
	return run
}

// longRunIndexes picks which runs keep the full interval window: every active
// run that has started, then terminal runs at an even stride.
func longRunIndexes(size Size) map[int]bool {
	long := map[int]bool{}
	activeFrom := size.Runs - size.ActiveRuns
	for a := 0; a < size.ActiveRuns && len(long) < size.LongRuns; a++ {
		if runStarted(activeStatuses[a%len(activeStatuses)]) {
			long[activeFrom+a] = true
		}
	}
	remaining := size.LongRuns - len(long)
	if remaining <= 0 || activeFrom == 0 {
		return long
	}
	stride := max(1, activeFrom/remaining)
	for i := stride / 2; i < activeFrom && remaining > 0; i += stride {
		long[i] = true
		remaining--
	}
	return long
}

func (f *Fixture) writeRuns(ctx context.Context, lib *library) error {
	size := f.Size
	rng := rand.New(rand.NewSource(0x5ca1e2))
	// Half the runs land uniformly and half on a Zipf curve, so a few
	// projects are much larger than the median, as on real installs.
	zipf := rand.NewZipf(rng, 1.3, 2, uint64(size.Projects-1))
	activeFrom := size.Runs - size.ActiveRuns
	long := longRunIndexes(size)
	spacing := seedSpan / time.Duration(size.Runs)
	first := f.Epoch.Add(-seedSpan)
	projectRuns := make([]int, size.Projects)
	sampleStride := max(1, activeFrom/100)
	var refDay time.Time
	refSeq := 0
	const runsPerTx = 5_000
	for chunk := 0; chunk < size.Runs; chunk += runsPerTx {
		end := min(size.Runs, chunk+runsPerTx)
		specs := make([]runSpec, 0, end-chunk)
		for i := chunk; i < end; i++ {
			var p int
			if rng.Intn(2) == 0 {
				p = rng.Intn(size.Projects)
			} else {
				p = int(zipf.Uint64())
			}
			status := pickTerminalStatus(rng)
			if i >= activeFrom {
				status = activeStatuses[(i-activeFrom)%len(activeStatuses)]
			}
			start := first.Add(time.Duration(i)*spacing + time.Duration(rng.Int63n(int64(spacing/2))))
			day := start.Truncate(24 * time.Hour)
			if !day.Equal(refDay) {
				refDay, refSeq = day, 0
			}
			refSeq++
			run := lib.buildRun(rng, 0, i, fixtureEnv, refDay, refSeq, lib.projects[p], status, start, long[i], size.ShortRunIntervals, size.LongRunIntervals)
			applicationID, releaseID := legacyHierarchy(run.projectID)
			run.applicationID, run.releaseID = applicationID, releaseID
			projectRuns[p]++
			ref := RunRef{ID: run.id, RefKey: run.refKey, ProjectID: run.projectID, Status: run.status, StartTime: run.start, RunIncarnation: run.incarnation, Intervals: run.intervals, LastIntervalAt: run.lastIntervalAt()}
			if i == activeFrom {
				f.Running = ref
			} else if i < activeFrom && i%sampleStride == sampleStride/2 {
				f.SampleRuns = append(f.SampleRuns, ref)
			}
			specs = append(specs, run)
		}
		err := f.inTx(ctx, true, func(tx *sql.Tx) ([]*bulkWriter, error) {
			runs := newBulkWriter(ctx, tx, f.Dialect, testsTable)
			for k := range specs {
				if err := runs.add(specs[k].values()...); err != nil {
					return nil, err
				}
			}
			if err := runs.flush(); err != nil {
				return nil, err
			}
			intervals := newBulkWriter(ctx, tx, f.Dialect, intervalsTable)
			for k := range specs {
				if err := specs[k].writeIntervals(intervals); err != nil {
					return nil, err
				}
			}
			return []*bulkWriter{runs, intervals}, nil
		})
		if err != nil {
			return err
		}
	}
	for p, project := range lib.projects {
		ref := ProjectRef{ID: project.id, Name: project.name, Runs: projectRuns[p]}
		f.Projects = append(f.Projects, ref)
		if ref.Runs > f.LargestProject.Runs {
			f.LargestProject = ref
		}
	}
	return nil
}

func (f *Fixture) auditRow(rng *rand.Rand, namespace uint32, n int, createdAt time.Time) []any {
	lib := f.library
	action := auditActions[rng.Intn(len(auditActions))]
	user := lib.users[rng.Intn(len(lib.users))]
	status := "success"
	switch r := rng.Intn(100); {
	case r < 3:
		status = "denied"
	case r < 5:
		status = "failure"
	}
	var projectID, resourceID any
	if rng.Intn(10) != 0 {
		project := lib.projects[rng.Intn(len(lib.projects))]
		projectID = project.id
		switch action.resourceType {
		case "test":
			resourceID = fixtureID(kindRun, 0, rng.Intn(f.Size.Runs))
		case "script":
			resourceID = lib.scripts[project.scripts[rng.Intn(len(project.scripts))]].id
		case "scenario":
			if len(project.scenarios) > 0 {
				resourceID = lib.scenarios[project.scenarios[rng.Intn(len(project.scenarios))]].id
			}
		case "project":
			resourceID = project.id
		}
	}
	details := fmt.Sprintf(`{"remote_addr":"10.%d.%d.%d","request_id":"req-%08x"}`, rng.Intn(4), rng.Intn(256), rng.Intn(256), rng.Uint32())
	return []any{fixtureID(kindAudit, namespace, n), action.action, "user", user.subject, user.display, projectID, action.resourceType, resourceID, status, details, createdAt}
}

func (f *Fixture) writeAudit(ctx context.Context, lib *library) error {
	rng := rand.New(rand.NewSource(0x5ca1e3))
	total := f.Size.AuditEvents
	first := f.Epoch.Add(-seedSpan)
	spacing := seedSpan / time.Duration(max(1, total))
	const eventsPerTx = 50_000
	for chunk := 0; chunk < total; chunk += eventsPerTx {
		end := min(total, chunk+eventsPerTx)
		err := f.inTx(ctx, true, func(tx *sql.Tx) ([]*bulkWriter, error) {
			events := newBulkWriter(ctx, tx, f.Dialect, auditEventsTable)
			for n := chunk; n < end; n++ {
				if err := events.add(f.auditRow(rng, 0, n, first.Add(time.Duration(n)*spacing))...); err != nil {
					return nil, err
				}
			}
			return []*bulkWriter{events}, nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
