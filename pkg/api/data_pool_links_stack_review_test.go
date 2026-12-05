package api

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A load generator applies its script limit to the total of the scripts its
// assignments pin, and one generator can run several groups of a test. The
// check totals the distinct scripts one generator may hold: a script counts
// once per script id, and groups pinned to different generators never meet.
func TestGeneratorScriptTotalBudget(t *testing.T) {
	t.Setenv("APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES", "1048576")
	const heavy = 600 << 10
	load := func(group, scriptID string, bytes int64, carriesRows bool, targets ...string) generatorScriptLoad {
		return generatorScriptLoad{group: group, scriptID: scriptID, bytes: bytes, carriesRows: carriesRows, targets: targets}
	}
	cases := []struct {
		name  string
		loads []generatorScriptLoad
		want  string
	}{
		{name: "two scripts under the limit each, over it together",
			loads: []generatorScriptLoad{load("one", "script-a", heavy, true), load("two", "script-b", heavy, true)},
			want:  `the compiled scripts of groups "one" and "two", with their datasets and data pool rows, total 1.2 MiB, more than the 1.0 MiB a load generator accepts (APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES)`},
		{name: "the same script in two groups counts once",
			loads: []generatorScriptLoad{load("one", "script-a", heavy, true), load("two", "script-a", heavy, true)}},
		{name: "the same script counts at its largest copy",
			loads: []generatorScriptLoad{load("one", "script-a", 300<<10, true), load("two", "script-a", heavy, true), load("three", "script-b", heavy, true)},
			want:  `groups "one", "two" and "three"`},
		{name: "under the limit together",
			loads: []generatorScriptLoad{load("one", "script-a", 400<<10, true), load("two", "script-b", 400<<10, true)}},
		{name: "one group alone is the per-group check's",
			loads: []generatorScriptLoad{load("one", "script-a", 2<<20, true)}},
		{name: "no data pool rows: dispatched as before",
			loads: []generatorScriptLoad{load("one", "script-a", heavy, false), load("two", "script-b", heavy, false)}},
		{name: "rows in one group enlarge the total",
			loads: []generatorScriptLoad{load("one", "script-a", heavy, true), load("two", "script-b", heavy, false)},
			want:  "total 1.2 MiB"},
		{name: "pinned to different load generators",
			loads: []generatorScriptLoad{load("one", "script-a", heavy, true, "gen-1:9090"), load("two", "script-b", heavy, true, "gen-2:9090")}},
		{name: "pinned to load generators that overlap",
			loads: []generatorScriptLoad{load("one", "script-a", heavy, true, "gen-1:9090", "gen-2:9090"), load("two", "script-b", heavy, true, "gen-2:9090")},
			want:  `groups "one" and "two"`},
		{name: "a group free to run anywhere can join a pinned one",
			loads: []generatorScriptLoad{load("one", "script-a", heavy, true, "gen-1:9090"), load("two", "script-b", heavy, true)},
			want:  `groups "one" and "two"`},
		{name: "groups without a script id never share a cache entry",
			loads: []generatorScriptLoad{load("one", "", heavy, true), load("two", "", heavy, true)},
			want:  "total 1.2 MiB"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkGeneratorScriptTotalBudget(tc.loads)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
	if got := quotedNameList([]string{"a", "b", "c", "d", "e", "f", "g"}); got != `"a", "b", "c", "d", "e" and 2 more` {
		t.Fatalf("long list = %s", got)
	}
}

// Placement confines a group to the load generators it, or the test it
// inherits from, selects; everything else may land on any generator.
func TestGeneratorScriptTargetsFollowPlacement(t *testing.T) {
	specific := func(targets ...string) *GeneratorAssignmentSettings {
		return &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: targets}
	}
	cases := []struct {
		name      string
		group     TestGroup
		inherited *GeneratorAssignmentSettings
		want      string
	}{
		{name: "no assignment"},
		{name: "inherits the test's hosts", inherited: specific("gen-1:9090", "gen-2:9090"), want: "gen-1:9090,gen-2:9090"},
		{name: "its own hosts win", group: TestGroup{Assignment: specific("gen-3:9090")}, inherited: specific("gen-1:9090"), want: "gen-3:9090"},
		{name: "inherit mode reads the test's hosts", group: TestGroup{Assignment: &GeneratorAssignmentSettings{Mode: generatorAssignmentModeInherit}}, inherited: specific("gen-1:9090"), want: "gen-1:9090"},
		{name: "auto runs anywhere", group: TestGroup{Assignment: &GeneratorAssignmentSettings{Mode: generatorAssignmentModeAuto}}, inherited: specific("gen-1:9090")},
		{name: "a weighted test runs anywhere", inherited: &GeneratorAssignmentSettings{Mode: generatorAssignmentModeRegionWeighted}},
		{name: "a source-affine test shares one generator", group: TestGroup{Assignment: specific("gen-3:9090")}, inherited: &GeneratorAssignmentSettings{SourceAffinity: "single_generator"}},
		{name: "a Java host group is confined to its hosts too", group: TestGroup{Assignment: &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: []string{"gen-3:9090"}, JavaHost: &JavaHostAssignmentSettings{ProfileID: "p"}}}, want: "gen-3:9090"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := strings.Join(generatorScriptTargets(tc.group, tc.inherited), ","); got != tc.want {
				t.Fatalf("targets = %q, want %q", got, tc.want)
			}
		})
	}
}

// The targets the budget counts a group against are the ones placement can
// give it: a group never lands outside them.
func TestGeneratorScriptTargetsBoundWherePlacementPutsAGroup(t *testing.T) {
	all := []string{"gen-a", "gen-b", "gen-c"}
	loads := map[string]generatorLoadSnapshot{}
	for _, target := range all {
		loads[target] = generatorLoadSnapshot{Target: target, AvailableCapacity: 500}
	}
	specific := func(targets ...string) *GeneratorAssignmentSettings {
		return &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: targets}
	}
	groups := []TestGroup{
		{Name: "inherits-1", VUsers: 30},
		{Name: "inherits-2", VUsers: 30},
		{Name: "pinned", VUsers: 30, Assignment: specific("gen-c")},
		{Name: "pinned-wide", VUsers: 60, Assignment: specific("gen-b", "gen-c")},
		{Name: "anywhere", VUsers: 10, Assignment: &GeneratorAssignmentSettings{Mode: generatorAssignmentModeAuto}},
	}
	for name, inherited := range map[string]*GeneratorAssignmentSettings{
		"the test selects hosts": specific("gen-a", "gen-b"),
		"the test selects none":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			// The backend offers inheriting groups the test's hosts, or all.
			allowed := all
			if inherited != nil {
				allowed = inherited.SelectedTargets
			}
			placed := planDistributedGroupShardsForCandidates(groups, loads, loadSnapshotsForTargets(loads, allowed), all, allowed, inherited, nil)
			for _, group := range groups {
				shards := placed[group.Name]
				if len(shards) == 0 {
					t.Fatalf("group %q was not placed", group.Name)
				}
				targets := generatorScriptTargets(group, inherited)
				for _, shard := range shards {
					if len(targets) > 0 && !slices.Contains(targets, shard.Target) {
						t.Fatalf("group %q was placed on %q, outside the targets the budget counts it against (%v)", group.Name, shard.Target, targets)
					}
				}
			}
			if pinned := generatorScriptTargets(groups[2], inherited); len(pinned) != 1 || pinned[0] != "gen-c" {
				t.Fatalf("pinned group targets = %v", pinned)
			}
			if free := generatorScriptTargets(groups[4], inherited); len(free) != 0 {
				t.Fatalf("an auto group is counted against %v only", free)
			}
		})
	}
}

// Two groups whose scripts each fit a load generator, but not together, are
// refused when the test is created and in load-model validation, on a
// controller that dispatches to generators. The same script in both groups
// counts once.
func TestGroupsOverTheGeneratorLimitTogetherAreRefused(t *testing.T) {
	t.Setenv("APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES", "1048576")
	server, store := newRuntimeOverrideTestServer(t)
	saveTestDataPool(t, store, "pool-heavy", "Heavy", nil, map[string]string{"blob": strings.Repeat("x", 600<<10)})
	link := []dsl.DataSource{{Name: "heavy", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-heavy"}}
	first := storeLinkedScript(t, server, "script-heavy-a", link, "/{{data.heavy.blob}}")
	second := storeLinkedScript(t, server, "script-heavy-b", link, "/{{data.heavy.blob}}")
	plain := storeLinkedScript(t, server, "script-heavy-plain", nil, "/")
	request := func(scripts ...string) CreateTestRequest {
		req := CreateTestRequest{Name: "Heavy run", Duration: "1m"}
		for i, scriptID := range scripts {
			req.Groups = append(req.Groups, CreateGroupEntry{Name: "group-" + itoa(i+1), ScriptID: scriptID, VUsers: 1})
		}
		return req
	}
	const refusal = `the compiled scripts of groups "group-1" and "group-2", with their datasets and data pool rows, total 1.2 MiB, more than the 1.0 MiB a load generator accepts (APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES), and one load generator may run them all`

	if _, err := server.runner.CreateTest(request(first, second)); err != nil {
		t.Fatalf("a controller that runs tests itself refused it: %v", err)
	}
	server.runner.mu.Lock()
	server.runner.execution = &distributedExecutionBackend{}
	server.runner.mu.Unlock()
	if _, err := server.runner.CreateTest(request(first, second)); err == nil || !strings.Contains(err.Error(), refusal) {
		t.Fatalf("CreateTest (two scripts): %v", err)
	}
	if _, err := server.runner.CreateTest(request(first, first)); err != nil {
		t.Fatalf("CreateTest (the same script twice): %v", err)
	}
	if _, err := server.runner.CreateTest(request(first, plain)); err != nil {
		t.Fatalf("CreateTest (under the limit together): %v", err)
	}
	// A revised copy that adds a group is totalled with the groups it keeps.
	source, err := server.runner.CreateTest(request(first))
	if err != nil {
		t.Fatalf("CreateTest (source): %v", err)
	}
	kept := 0
	revision := request(first, second)
	revision.RevisionSourceTestID = source.ID
	revision.Groups[0].RevisionSourceGroupIndex = &kept
	revision.Groups[1].RevisionNewGroup = true
	if _, err := server.runner.CreateTest(revision); err == nil || !strings.Contains(err.Error(), refusal) {
		t.Fatalf("CreateTest (revision that adds a group): %v", err)
	}
	// Each script's size is counted for its own group: a 0.6 MiB and a
	// 0.3 MiB script share one load generator, and another 0.6 MiB script has
	// a second. Any other attribution of the sizes would put 1.2 MiB on one.
	saveTestDataPool(t, store, "pool-medium", "Medium", nil, map[string]string{"blob": strings.Repeat("x", 300<<10)})
	medium := storeLinkedScript(t, server, "script-medium", []dsl.DataSource{{Name: "medium", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-medium"}}, "/{{data.medium.blob}}")
	pinTo := func(target string) *GeneratorAssignmentSettings {
		return &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: []string{target}}
	}
	pinned := request(first, medium, second)
	pinned.Groups[0].Assignment = pinTo("gen-1:9090")
	pinned.Groups[1].Assignment = pinTo("gen-1:9090")
	pinned.Groups[2].Assignment = pinTo("gen-2:9090")
	if _, err := server.runner.CreateTest(pinned); err != nil {
		t.Fatalf("CreateTest (0.6 + 0.3 MiB on one load generator, 0.6 MiB on another): %v", err)
	}
	pinned = request(first, medium, second)
	pinned.Groups[0].Assignment = pinTo("gen-1:9090")
	pinned.Groups[1].Assignment = pinTo("gen-2:9090")
	pinned.Groups[2].Assignment = pinTo("gen-1:9090")
	if _, err := server.runner.CreateTest(pinned); err == nil || !strings.Contains(err.Error(), `the compiled scripts of groups "group-1" and "group-3"`) {
		t.Fatalf("CreateTest (two 0.6 MiB scripts pinned to one load generator): %v", err)
	}
	// Bound rows count as linked ones do: both groups carry the binding.
	binding := storage.ScenarioDataPoolBinding{PoolID: "pool-heavy", Alias: "bound", AccessMode: "read_only", SelectionStrategy: "sequential"}
	boundA := storeLinkedScript(t, server, "script-heavy-bound-a", nil, "/{{data.bound.blob}}")
	boundB := storeLinkedScript(t, server, "script-heavy-bound-b", nil, "/{{data.bound.blob}}")
	boundRequest := request(boundA, boundB)
	boundRequest.DataPools = []storage.ScenarioDataPoolBinding{binding}
	if _, err := server.runner.CreateTest(boundRequest); err == nil || !strings.Contains(err.Error(), refusal) {
		t.Fatalf("CreateTest (binding): %v", err)
	}

	stored := func(id string) *dsl.Script {
		script, ok := server.runner.GetScript(id)
		if !ok {
			t.Fatalf("script %q is not stored", id)
		}
		return script.Script
	}
	group := func(name, scriptID string, assignment *GeneratorAssignmentSettings) TestGroup {
		return TestGroup{Name: name, ScriptID: scriptID, VUsers: 1, script: stored(scriptID), Assignment: assignment}
	}
	validate := func(dispatches bool, inherited *GeneratorAssignmentSettings, groups ...TestGroup) []LoadModelValidationItem {
		items, _ := validateLoadModelDataSourcesForPlacement(store, storage.DefaultProjectID, nil, groups, nil, dispatches, inherited)
		return items
	}
	if items := validate(true, nil, group("group-1", first, nil), group("group-2", second, nil)); !loadModelItemContains(items, "blocked", refusal) {
		t.Fatalf("load-model items = %#v", items)
	}
	if items := validate(false, nil, group("group-1", first, nil), group("group-2", second, nil)); loadModelItemContains(items, "blocked", "a load generator accepts") {
		t.Fatalf("a controller that runs tests itself refused it: %#v", items)
	}
	if items := validate(true, nil, group("group-1", first, nil), group("group-2", first, nil)); loadModelItemContains(items, "blocked", "a load generator accepts") {
		t.Fatalf("the same script twice was refused: %#v", items)
	}
	pin := func(target string) *GeneratorAssignmentSettings {
		return &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: []string{target}}
	}
	if items := validate(true, nil, group("group-1", first, pin("gen-1:9090")), group("group-2", second, pin("gen-2:9090"))); loadModelItemContains(items, "blocked", "a load generator accepts") {
		t.Fatalf("groups pinned to different load generators were refused: %#v", items)
	}
	if items := validate(true, pin("gen-1:9090"), group("group-1", first, nil), group("group-2", second, nil)); !loadModelItemContains(items, "blocked", refusal) {
		t.Fatalf("groups that inherit one load generator: %#v", items)
	}
}

func bulkSaveDataPoolRows(t *testing.T, store storage.Store, poolID string, rows []*storage.SharedDataPoolRow) {
	t.Helper()
	bulk, ok := store.(interface {
		BulkReplaceDataPoolRows(string, []*storage.SharedDataPoolRow, bool) error
	})
	if !ok {
		t.Fatal("store has no bulk row write")
	}
	if err := bulk.BulkReplaceDataPoolRows(poolID, rows, true); err != nil {
		t.Fatal(err)
	}
}

// The engine parses at most 2,000,000 values from one dataset and 4,096
// columns in a record. Replay trims a wide sample to that as it does to its
// byte share, and says so; a row too wide for any sample fails its check.
func TestReplaySampleFitsTheEngineCellAndColumnCaps(t *testing.T) {
	_, store, scriptID, _ := seedLinkedScriptServer(t, "customer_id")
	now := time.Now().UTC()
	limits := engine.DataLimits()
	script, err := store.GetScript(scriptID)
	if err != nil {
		t.Fatal(err)
	}
	// Only the wide data pool is linked, so the whole byte budget is its.
	linkOnly := func(poolID string) *dsl.Script {
		copied := *script
		copied.DataSources = []dsl.DataSource{{Name: "wide", Type: dsl.DataSourceTypeDataPool, PoolID: poolID}}
		copied.Actions = []dsl.Action{{Name: "wide", Type: "request", Method: "GET", Target: "/{{data.wide.id}}"}}
		return &copied
	}

	// 2,500 rows over 1,001 columns: about 2.5 MB of CSV, well within the
	// byte budget, and 2.5 million values.
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-cells", Name: "Cells", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	rows := make([]*storage.SharedDataPoolRow, 2500)
	for i := range rows {
		rows[i] = &storage.SharedDataPoolRow{ID: "cells-" + itoa(100000+i), PoolID: "pool-cells", Data: map[string]string{"c" + itoa(i%1000): "v", "id": itoa(i)}, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
	}
	bulkSaveDataPoolRows(t, store, "pool-cells", rows)

	// One row with more columns than a dataset holds.
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-columns", Name: "Columns", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	tooWide := map[string]string{"id": "1"}
	for i := 0; i < limits.Columns; i++ {
		tooWide["c"+itoa(i)] = "v"
	}
	bulkSaveDataPoolRows(t, store, "pool-columns", []*storage.SharedDataPoolRow{{ID: "columns-1", PoolID: "pool-columns", Data: tooWide, CreatedAt: now, UpdatedAt: now}})

	t.Run("a sample of more values than the engine parses is trimmed", func(t *testing.T) {
		resolution := resolveReplayDataPoolLinksDetailed(store, linkOnly("pool-cells"))
		if len(resolution.issues) != 0 {
			t.Fatalf("issues = %v", resolution.issues)
		}
		source := resolution.script.DataSources[0]
		if len(source.InlineData) > replayLinkedByteBudget {
			t.Fatalf("sample CSV is %d bytes, over the byte budget", len(source.InlineData))
		}
		got := engineRows(t, source)
		if cells := int64(len(got)+1) * int64(len(source.Columns)); cells > limits.SourceCells || len(got) < 1900 || len(got) >= len(rows) {
			t.Fatalf("sample has %d rows of %d columns (%d values), want the most that fit %d values", len(got), len(source.Columns), cells, limits.SourceCells)
		}
		want := `"wide": replay used the first ` + groupThousands(itoa(len(got))) + ` of 2,500 rows of the data pool "Cells"`
		if len(resolution.warnings) != 1 || !strings.Contains(resolution.warnings[0], want) {
			t.Fatalf("warnings = %v, want %q", resolution.warnings, want)
		}
		if len(resolution.checks) != 1 || resolution.checks[0].ID != "linked-data-pool:wide" || resolution.checks[0].Status != "warn" {
			t.Fatalf("checks = %#v", resolution.checks)
		}
		// What replay hands the engine, the engine loads.
		if _, err := engine.NewDataProvider(resolution.script.DataSources); err != nil {
			t.Fatalf("engine could not load the replay's datasets: %v", err)
		}
	})

	t.Run("a row with more columns than a dataset holds fails its check", func(t *testing.T) {
		resolution := resolveReplayDataPoolLinksDetailed(store, linkOnly("pool-columns"))
		want := `data source "wide": a row of the data pool "Columns" has more than ` + itoa(limits.Columns) + ` columns, the most a replay reads from one dataset`
		if len(resolution.issues) != 1 || !strings.Contains(resolution.issues[0], want) {
			t.Fatalf("issues = %v, want %q", resolution.issues, want)
		}
		if len(resolution.checks) != 1 || resolution.checks[0].Status != "fail" || !strings.Contains(resolution.checks[0].Detail, want) {
			t.Fatalf("checks = %#v", resolution.checks)
		}
		if resolution.script.DataSources[0].InlineData != "" {
			t.Fatalf("a refused replay still carries rows")
		}
	})

	t.Run("columns only later rows carry are shed with those rows", func(t *testing.T) {
		if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-shed", Name: "Shed", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		// Seven narrow rows, then one that alone has too many columns, then
		// a narrow one: replay keeps every row before the wide one.
		wide := map[string]string{"id": "wide"}
		for i := 0; i < limits.Columns; i++ {
			wide["c"+itoa(i)] = "v"
		}
		var shed []*storage.SharedDataPoolRow
		for i := 0; i < 9; i++ {
			data := map[string]string{"id": itoa(i)}
			if i == 7 {
				data = wide
			}
			shed = append(shed, &storage.SharedDataPoolRow{ID: "shed-" + itoa(i), PoolID: "pool-shed", Data: data, CreatedAt: now.Add(time.Duration(i) * time.Millisecond), UpdatedAt: now})
		}
		bulkSaveDataPoolRows(t, store, "pool-shed", shed)
		resolution := resolveReplayDataPoolLinksDetailed(store, linkOnly("pool-shed"))
		if len(resolution.issues) != 0 {
			t.Fatalf("issues = %v", resolution.issues)
		}
		if got := engineRows(t, resolution.script.DataSources[0]); len(got) != 7 || got[6]["id"] != "6" {
			t.Fatalf("engine rows = %#v", got)
		}
		if len(resolution.warnings) != 1 || !strings.Contains(resolution.warnings[0], `replay used the first 7 of 9 rows`) {
			t.Fatalf("warnings = %v", resolution.warnings)
		}
	})

	t.Run("the script's own datasets come out of the values the links share", func(t *testing.T) {
		// An inline dataset of a million values leaves the link a million.
		own := linkOnly("pool-cells")
		own.DataSources = append(own.DataSources, dsl.DataSource{Name: "own", Type: "csv", Delimiter: ",", InlineData: csvOfRecords(1000, 1000)})
		resolution := resolveReplayDataPoolLinksDetailed(store, own)
		if len(resolution.issues) != 0 {
			t.Fatalf("issues = %v", resolution.issues)
		}
		source := resolution.script.DataSources[0]
		got := engineRows(t, source)
		if cells := int64(len(got)+1) * int64(len(source.Columns)); cells > limits.Cells-1_000_000 || len(got) < 900 {
			t.Fatalf("sample has %d rows of %d columns (%d values), want the most that fit beside a million", len(got), len(source.Columns), cells)
		}
		if _, err := engine.NewDataProvider(resolution.script.DataSources); err != nil {
			t.Fatalf("engine could not load the replay's datasets: %v", err)
		}

		// Own datasets that use every value leave the links none: said so.
		full := linkOnly("pool-cells")
		full.DataSources = append(full.DataSources, dsl.DataSource{Name: "own", Type: "csv", Delimiter: ",", InlineData: csvOfRecords(2000, 1000)})
		resolution = resolveReplayDataPoolLinksDetailed(store, full)
		const want = "the script's own datasets hold 2000000 values, which leaves none of the 2000000 a replay can read for its linked data pools"
		if len(resolution.issues) != 1 || !strings.Contains(resolution.issues[0], want) {
			t.Fatalf("issues = %v", resolution.issues)
		}
		if len(resolution.checks) != 1 || resolution.checks[0].ID != "linked-data-pool:wide" || resolution.checks[0].Status != "fail" {
			t.Fatalf("checks = %#v", resolution.checks)
		}
		if resolution.script.DataSources[0].InlineData != "" {
			t.Fatalf("a refused replay still carries rows")
		}
	})

	t.Run("a first row that needs more values than are left says what took them", func(t *testing.T) {
		// The script's own dataset leaves 1,000 values; the data pool's
		// header and first row need 2,002.
		if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-row", Name: "Row", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		row := map[string]string{"id": "1"}
		for i := 0; i < 1000; i++ {
			row["c"+itoa(i)] = "v"
		}
		bulkSaveDataPoolRows(t, store, "pool-row", []*storage.SharedDataPoolRow{{ID: "row-1", PoolID: "pool-row", Data: row, CreatedAt: now, UpdatedAt: now}})
		tight := linkOnly("pool-row")
		tight.DataSources = append(tight.DataSources, dsl.DataSource{Name: "own", Type: "csv", Delimiter: ",", InlineData: csvOfRecords(1999, 1000)})
		resolution := resolveReplayDataPoolLinksDetailed(store, tight)
		const want = `data source "wide": the header and first row of the data pool "Row" need 2002 values, and 1000 are left for it: the script's own datasets hold 1999000 of the 2000000 a replay can read; shorten the script's own datasets`
		if len(resolution.issues) != 1 || !strings.Contains(resolution.issues[0], want) {
			t.Fatalf("issues = %v, want %q", resolution.issues, want)
		}
		if len(resolution.checks) != 1 || resolution.checks[0].Status != "fail" {
			t.Fatalf("checks = %#v", resolution.checks)
		}
		// A row too wide for any dataset is not blamed on the own dataset.
		wideAndOwn := linkOnly("pool-columns")
		wideAndOwn.DataSources = append(wideAndOwn.DataSources, dsl.DataSource{Name: "own", Type: "csv", Delimiter: ",", InlineData: "a,b\n1,2\n"})
		resolution = resolveReplayDataPoolLinksDetailed(store, wideAndOwn)
		if len(resolution.issues) != 1 || !strings.Contains(resolution.issues[0], "columns, the most a replay reads from one dataset") || strings.Contains(resolution.issues[0], "own datasets") {
			t.Fatalf("issues = %v", resolution.issues)
		}
	})

	t.Run("a dataset budget refusal fails the link checks", func(t *testing.T) {
		// An own dataset the engine cannot load refuses the replay as the
		// engine would, and no linked-data-pool check is left passing.
		broken := linkOnly("pool-cells")
		broken.DataSources = append(broken.DataSources, dsl.DataSource{Name: "own", Type: "csv", Delimiter: ",", InlineData: csvOfRecords(2001, 1000)})
		resolution := resolveReplayDataPoolLinksDetailed(store, broken)
		if len(resolution.issues) != 1 || !strings.Contains(resolution.issues[0], `data source "own": `) || !strings.Contains(resolution.issues[0], "parsed-cell limit") {
			t.Fatalf("issues = %v", resolution.issues)
		}
		if len(resolution.checks) != 1 || resolution.checks[0].Status != "fail" || resolution.checks[0].Detail != resolution.issues[0] {
			t.Fatalf("checks = %#v", resolution.checks)
		}
	})

	t.Run("links share the values a replay parses", func(t *testing.T) {
		// Two links to the wide data pool: each is a dataset to the engine,
		// which also bounds the values of the whole replay.
		twice := linkOnly("pool-cells")
		twice.DataSources = append(twice.DataSources, dsl.DataSource{Name: "again", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-cells"})
		twice.Actions = append(twice.Actions, dsl.Action{Name: "again", Type: "request", Method: "GET", Target: "/{{data.again.id}}"})
		resolution := resolveReplayDataPoolLinksDetailed(store, twice)
		if len(resolution.issues) != 0 {
			t.Fatalf("issues = %v", resolution.issues)
		}
		if _, err := engine.NewDataProvider(resolution.script.DataSources); err != nil {
			t.Fatalf("engine could not load the replay's datasets: %v", err)
		}
	})
}

// A pre-start parameter edit is held to the rows the test copied for its
// data bindings, with the verdicts of test creation: a column none of them
// has a value for, or that the binding lacks, is refused.
func TestParameterEditRechecksBoundColumns(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	saveTestDataPool(t, store, "pool-accounts", "Accounts", []string{"id", "tier"},
		map[string]string{"id": "A-1", "tier": " "}, map[string]string{"id": "A-2", "tier": ""})
	binding := storage.ScenarioDataPoolBinding{PoolID: "pool-accounts", Alias: "accounts", AccessMode: "read_only", SelectionStrategy: "sequential"}
	script := httpScript("script-bound-edit", "Bound edit")
	script.ProjectID = storage.DefaultProjectID
	script.Actions[0].Target = "/{{param.account}}"
	script.Parameters = []dsl.Parameter{{Name: "account", Type: "file", DataSource: "accounts", Column: "id", Selection: "sequential", Update: "each_iteration"}}
	if _, err := server.runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	request := linkedRunRequest(script.ID, binding)
	request.Groups[0].Name = "Buyers"
	created, err := server.runner.CreateTest(request)
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	// Filling in the data pool now does not change the rows the test copied.
	now := time.Now().UTC()
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "pool-accounts-row-late", PoolID: "pool-accounts", Data: map[string]string{"id": "A-3", "tier": "gold"}, CreatedAt: now.Add(time.Second), UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	view, err := server.runner.GetTestGroupParametersView(created.ID, "Buyers")
	if err != nil {
		t.Fatal(err)
	}
	edit := func(column string) error {
		edited := cloneScriptParameters(view.Parameters)
		edited[0].Column = column
		_, err := server.runner.UpdateTestGroupParameters(created.ID, "Buyers", view.Revision, edited)
		return err
	}
	if err := edit("tier"); err == nil || !strings.Contains(err.Error(), `data binding "accounts" reads the column "tier", but none of the rows this test copied from the data pool "Accounts" has a value for it`) {
		t.Fatalf("a column with no value: %v", err)
	}
	if err := edit("nickname"); err == nil || !strings.Contains(err.Error(), `data binding "accounts" has no column "nickname", which parameter "account" reads`) {
		t.Fatalf("a column the binding lacks: %v", err)
	}
	edited := cloneScriptParameters(view.Parameters)
	edited[0].Selection = "random"
	if _, err := server.runner.UpdateTestGroupParameters(created.ID, "Buyers", view.Revision, edited); err != nil {
		t.Fatalf("an edit the copied rows can serve: %v", err)
	}
}

// The copied rows of a binding are read only for the columns asked about,
// and only as far as those need: the reader stops at the first value.
func TestBoundRowsAreReadOnlyForTheColumnsAsked(t *testing.T) {
	source := dataPoolCSVSource("accounts", "sequential", "id,tier,notes\n1,,\n2, ,\n3,gold,\n", []string{"id", "tier", "notes"})
	for _, tc := range []struct {
		wanted []string
		empty  string
	}{
		{wanted: nil},
		{wanted: []string{"id"}},
		{wanted: []string{"tier"}},
		{wanted: []string{"notes"}, empty: "notes"},
		{wanted: []string{"id", "notes", "absent"}, empty: "notes"},
		{wanted: []string{"Tier"}},
	} {
		columns, empty, parsed := emptyColumnsOfCSVSource(source, tc.wanted)
		if !parsed || strings.Join(columns, ",") != "id,tier,notes" || strings.Join(empty, ",") != tc.empty {
			t.Fatalf("wanted %v: columns=%v empty=%v parsed=%v, want empty %q", tc.wanted, columns, empty, parsed, tc.empty)
		}
	}
	// A name the header repeats is judged on every copy, and a record
	// shorter than the header has no value for the columns it lacks.
	repeated := dataPoolCSVSource("accounts", "sequential", "id,tier,tier,last\n1,,gold\n2,,silver,x\n", nil)
	if _, empty, parsed := emptyColumnsOfCSVSource(repeated, []string{"tier"}); !parsed || strings.Join(empty, ",") != "tier" {
		t.Fatalf("a repeated column whose first copy is blank: empty=%v parsed=%v", empty, parsed)
	}
	lastBlank := dataPoolCSVSource("accounts", "sequential", "id,tier,tier\n1,gold,\n2,silver,\n", nil)
	if _, empty, parsed := emptyColumnsOfCSVSource(lastBlank, []string{"tier"}); !parsed || strings.Join(empty, ",") != "tier" {
		t.Fatalf("a repeated column whose last copy is blank: empty=%v parsed=%v", empty, parsed)
	}
	bothFilled := dataPoolCSVSource("accounts", "sequential", "id,tier,tier\n1,gold,\n2,,silver\n", nil)
	if _, empty, parsed := emptyColumnsOfCSVSource(bothFilled, []string{"tier"}); !parsed || len(empty) != 0 {
		t.Fatalf("a repeated column with a value in each copy: empty=%v parsed=%v", empty, parsed)
	}
	if _, empty, parsed := emptyColumnsOfCSVSource(repeated, []string{"last"}); !parsed || len(empty) != 0 {
		t.Fatalf("a column a short record lacks, filled later: empty=%v parsed=%v", empty, parsed)
	}
	short := dataPoolCSVSource("accounts", "sequential", "id,last\n1\n2\n", nil)
	if _, empty, parsed := emptyColumnsOfCSVSource(short, []string{"last"}); !parsed || strings.Join(empty, ",") != "last" {
		t.Fatalf("a column every record lacks: empty=%v parsed=%v", empty, parsed)
	}
	// A bound dataset the script does not read is not judged, or parsed.
	binding := storage.ScenarioDataPoolBinding{Alias: "accounts", PoolID: "pool-a", PoolName: "Accounts", AccessMode: "read_only"}
	other := storage.ScenarioDataPoolBinding{Alias: "unread", PoolID: "pool-b", PoolName: "Unread", AccessMode: "read_only"}
	unread := dataPoolCSVSource("unread", "sequential", "x\n\n", []string{"x"})
	script := &dsl.Script{Actions: []dsl.Action{{Name: "a", Type: "request", Target: "/{{data.accounts.id}}"}}}
	if err := validateBoundDataPoolValues(script, []storage.ScenarioDataPoolBinding{binding, other}, []dsl.DataSource{source, unread}, nil); err != nil {
		t.Fatalf("a script that reads a filled column: %v", err)
	}
	// A revision's bound rows are its source's copy even when a link reads
	// the same data pool in the same build and finds the same rows.
	reads := &dsl.Script{Actions: []dsl.Action{{Name: "a", Type: "request", Target: "/{{data.accounts.notes}}"}}}
	pools := newDataPoolLinkResolver(nil, storage.DefaultProjectID)
	pools.cache["pool-a"] = materializedDataPool{pool: &storage.SharedDataPool{ID: "pool-a", Name: "Accounts"}, inlineData: source.InlineData, columns: []string{"id", "tier", "notes"}, emptyColumns: []string{"notes"}}
	if err := validateBoundDataPoolValues(reads, []storage.ScenarioDataPoolBinding{binding}, []dsl.DataSource{source}, pools); err == nil || !strings.Contains(err.Error(), "fill in its values in Test data") {
		t.Fatalf("rows this build read: %v", err)
	}
	pools.bindingsFrozen = true
	if err := validateBoundDataPoolValues(reads, []storage.ScenarioDataPoolBinding{binding}, []dsl.DataSource{source}, pools); err == nil || !strings.Contains(err.Error(), "none of the rows this test copied") {
		t.Fatalf("rows a revision reuses: %v", err)
	}
}

// A revision that reuses its source's copied binding rows is judged on that
// copy, so the error says so: filling in the data pool changes nothing for
// it, and only a new test picks the values up.
func TestRevisionBindingWithNoValueNamesTheCopiedRows(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	saveTestDataPool(t, store, "pool-accounts", "Accounts", []string{"id", "tier"},
		map[string]string{"id": "A-1", "tier": ""}, map[string]string{"id": "A-2", "tier": " "})
	binding := storage.ScenarioDataPoolBinding{PoolID: "pool-accounts", Alias: "accounts", AccessMode: "read_only", SelectionStrategy: "sequential"}
	reader := storeLinkedScript(t, server, "script-bound-id", nil, "/{{data.accounts.id}}")
	tierReader := storeLinkedScript(t, server, "script-bound-tier", nil, "/{{data.accounts.tier}}")

	// A new test reads the data pool now: its values can still be filled in.
	if _, err := server.runner.CreateTest(linkedRunRequest(tierReader, binding)); err == nil || !strings.Contains(err.Error(), `no row has a value for "tier" yet; fill in its values in Test data`) {
		t.Fatalf("CreateTest: %v", err)
	}
	source, err := server.runner.CreateTest(linkedRunRequest(reader, binding))
	if err != nil {
		t.Fatalf("CreateTest (source): %v", err)
	}
	// The data pool is filled in after the source copied its rows.
	now := time.Now().UTC()
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "pool-accounts-row-late", PoolID: "pool-accounts", Data: map[string]string{"id": "A-3", "tier": "gold"}, CreatedAt: now.Add(time.Second), UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	index := 0
	_, err = server.runner.CreateTest(CreateTestRequest{Name: "Bound revision", RevisionSourceTestID: source.ID, Duration: "1m", DataPools: source.DataPools,
		Groups: []CreateGroupEntry{{ScriptID: reader, VUsers: 1, RevisionSourceGroupIndex: &index}, {Name: "tiers", ScriptID: tierReader, VUsers: 1, RevisionNewGroup: true}}})
	const want = `data binding "accounts" reads the column "tier", but none of the rows this test copied from the data pool "Accounts" has a value for it; fill it in and create the test again (a revised copy reuses these rows)`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("revision: %v, want %q", err, want)
	}
	if strings.Contains(err.Error(), "fill in its values in Test data") {
		t.Fatalf("revision names a remedy that cannot work: %v", err)
	}
	// A new test reads the data pool as it is now, and is created.
	if _, err := server.runner.CreateTest(linkedRunRequest(tierReader, binding)); err != nil {
		t.Fatalf("CreateTest after the values were filled in: %v", err)
	}
}

// Effective inputs pages through a data pool and stops once the columns the
// script reads have each been seen with a value: a large data pool is never
// listed whole, on a route the dashboard calls repeatedly. The verdicts are
// those of test creation.
func TestEffectiveInputsDoesNotLoadALargeDataPoolWhole(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	now := time.Now().UTC()
	const rowCount = 6000
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-large", Name: "Large", ProjectID: storage.DefaultProjectID, Columns: []string{"id", "tier", "late", "notes"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	rows := make([]*storage.SharedDataPoolRow, rowCount)
	for i := range rows {
		data := map[string]string{"id": itoa(i), "tier": "gold", "late": "", "notes": ""}
		if i == rowCount-1 {
			data["late"] = "filled in the last row"
		}
		rows[i] = &storage.SharedDataPoolRow{ID: "large-" + itoa(100000+i), PoolID: "pool-large", Data: data, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
	}
	bulkSaveDataPoolRows(t, store, "pool-large", rows)
	link := []dsl.DataSource{{Name: "large", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-large"}}
	binding := storage.ScenarioDataPoolBinding{PoolID: "pool-large", Alias: "bound", AccessMode: "read_only", SelectionStrategy: "sequential"}
	allPages := rowCount/replayLinkedPageSize + 1
	settlePages := dataPoolColumnSettleRows / replayLinkedPageSize

	evaluate := func(t *testing.T, scriptID string, bindings ...storage.ScenarioDataPoolBinding) (*EffectiveInputsResponse, *countingPoolStore) {
		t.Helper()
		counting := newCountingPoolStore(store)
		response, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Run: &EffectiveInputsLayer{DataPools: bindings},
			Groups: []EffectiveInputsGroupRequest{{Name: "one", ScriptID: scriptID}, {Name: "two", ScriptID: scriptID}}}, counting)
		if err != nil {
			t.Fatalf("EvaluateEffectiveInputs: %v", err)
		}
		return response, counting
	}
	errorMessages := func(response *EffectiveInputsResponse) string {
		var messages []string
		for _, issue := range response.Issues {
			if issue.Severity == effectiveInputsSeverityError {
				messages = append(messages, issue.Message)
			}
		}
		return strings.Join(messages, "; ")
	}

	t.Run("a link stops once the columns it reads have values", func(t *testing.T) {
		scriptID := storeLinkedScript(t, server, "script-large-link", link, "/{{data.large.id}}/{{data.large.tier}}")
		response, counting := evaluate(t, scriptID)
		if got := errorMessages(response); got != "" {
			t.Fatalf("issues = %q", got)
		}
		// "late" and "notes" have no value in the rows read, so the scan
		// reads on to settle them, and stops at its bound: never every row.
		if _, lists, pages := counting.counts("pool-large"); lists != 0 || pages != settlePages || pages >= allPages || counting.countCalls != 1 {
			t.Fatalf("lists=%d pages=%d counts=%d, want no list, %d pages of %d and one count", lists, pages, counting.countCalls, settlePages, allPages)
		}
		// The scan did not reach the end, so it cannot say that "late" and
		// "notes" are empty: they stay on offer (a script that comes to read
		// one is judged exactly, below), as "late" would have been before.
		need := response.Groups[0].Data[0]
		if got := strings.Join(need.AvailableColumns, ","); got != "id,late,notes,tier" {
			t.Fatalf("available columns = %q", got)
		}
		if other := strings.Join(response.Groups[1].Data[0].AvailableColumns, ","); other != "id,late,notes,tier" {
			t.Fatalf("the second group's available columns = %q", other)
		}
		// Test creation, which reads every row, agrees.
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
	})

	t.Run("a column filled only in the last row is found", func(t *testing.T) {
		scriptID := storeLinkedScript(t, server, "script-large-late", link, "/{{data.large.late}}")
		response, counting := evaluate(t, scriptID)
		if got := errorMessages(response); got != "" {
			t.Fatalf("issues = %q", got)
		}
		// It reads through the page that holds the last row.
		if _, lists, pages := counting.counts("pool-large"); lists != 0 || pages < rowCount/replayLinkedPageSize {
			t.Fatalf("lists=%d pages=%d, want no list and the %d pages that hold the rows", lists, pages, rowCount/replayLinkedPageSize)
		}
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err != nil {
			t.Fatalf("CreateTest: %v", err)
		}
	})

	t.Run("a column no row fills is refused as at creation", func(t *testing.T) {
		scriptID := storeLinkedScript(t, server, "script-large-notes", link, "/{{data.large.notes}}")
		response, counting := evaluate(t, scriptID)
		const want = `data source "large" reads the column "notes" of the data pool "Large", but no row has a value for "notes" yet`
		if got := errorMessages(response); !strings.Contains(got, want) {
			t.Fatalf("issues = %q", got)
		}
		if _, lists, pages := counting.counts("pool-large"); lists != 0 || pages != allPages {
			t.Fatalf("lists=%d pages=%d, want no list and every page (%d)", lists, pages, allPages)
		}
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("CreateTest: %v", err)
		}
	})

	t.Run("a column the data pool lacks is refused as at creation", func(t *testing.T) {
		scriptID := storeLinkedScript(t, server, "script-large-missing", link, "/{{data.large.Tier}}")
		response, _ := evaluate(t, scriptID)
		const want = `data source "large" reads the column "Tier", but the data pool "Large" spells it "tier"`
		if got := errorMessages(response); !strings.Contains(got, want) {
			t.Fatalf("issues = %q", got)
		}
		if _, err := server.runner.CreateTest(linkedRunRequest(scriptID)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("CreateTest: %v", err)
		}
	})

	t.Run("a binding is read the same way", func(t *testing.T) {
		scriptID := storeLinkedScript(t, server, "script-large-bound", nil, "/{{data.bound.id}}")
		response, counting := evaluate(t, scriptID, binding)
		if got := errorMessages(response); got != "" {
			t.Fatalf("issues = %q", got)
		}
		if _, lists, pages := counting.counts("pool-large"); lists != 0 || pages >= allPages {
			t.Fatalf("lists=%d pages=%d, want no list and fewer than every page (%d)", lists, pages, allPages)
		}
		emptyReader := storeLinkedScript(t, server, "script-large-bound-notes", nil, "/{{data.bound.notes}}")
		response, counting = evaluate(t, emptyReader, binding)
		const want = `data binding "bound" reads the column "notes" of the data pool "Large", but no row has a value for "notes" yet`
		if got := errorMessages(response); !strings.Contains(got, want) {
			t.Fatalf("issues = %q", got)
		}
		if _, lists, _ := counting.counts("pool-large"); lists != 0 {
			t.Fatalf("the data pool was listed whole %d times", lists)
		}
		if _, err := server.runner.CreateTest(linkedRunRequest(emptyReader, binding)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("CreateTest: %v", err)
		}
	})

	t.Run("a data pool read whole knows its empty columns", func(t *testing.T) {
		if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-small", Name: "Small", ProjectID: storage.DefaultProjectID, Columns: []string{"id", "notes"}, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		small := make([]*storage.SharedDataPoolRow, 700)
		for i := range small {
			small[i] = &storage.SharedDataPoolRow{ID: "small-" + itoa(100000+i), PoolID: "pool-small", Data: map[string]string{"id": itoa(i), "notes": ""}, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
		}
		bulkSaveDataPoolRows(t, store, "pool-small", small)
		scriptID := storeLinkedScript(t, server, "script-small", []dsl.DataSource{{Name: "small", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-small"}}, "/{{data.small.id}}")
		response, counting := evaluate(t, scriptID)
		if got := errorMessages(response); got != "" {
			t.Fatalf("issues = %q", got)
		}
		// Fewer rows than the settle bound: read to the end, without a count.
		if _, lists, pages := counting.counts("pool-small"); lists != 0 || pages != 2 || counting.countCalls != 0 {
			t.Fatalf("lists=%d pages=%d counts=%d, want two pages and no count", lists, pages, counting.countCalls)
		}
		if got := strings.Join(response.Groups[0].Data[0].AvailableColumns, ","); got != "id" {
			t.Fatalf("available columns = %q, want the empty column left out", got)
		}
	})

	t.Run("a count that fails does not hide a settled answer", func(t *testing.T) {
		scriptID := storeLinkedScript(t, server, "script-large-count", link, "/{{data.large.id}}")
		counting := newCountingPoolStore(store)
		counting.countErr = errors.New("count failed")
		response, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Groups: []EffectiveInputsGroupRequest{{ScriptID: scriptID}}}, counting)
		if err != nil {
			t.Fatalf("EvaluateEffectiveInputs: %v", err)
		}
		if got := errorMessages(response); got != "" {
			t.Fatalf("issues = %q", got)
		}
	})

	t.Run("every column filled: one page", func(t *testing.T) {
		if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-filled", Name: "Filled", ProjectID: storage.DefaultProjectID, Columns: []string{"id"}, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		filled := make([]*storage.SharedDataPoolRow, 2000)
		for i := range filled {
			filled[i] = &storage.SharedDataPoolRow{ID: "filled-" + itoa(100000+i), PoolID: "pool-filled", Data: map[string]string{"id": itoa(i)}, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
		}
		bulkSaveDataPoolRows(t, store, "pool-filled", filled)
		scriptID := storeLinkedScript(t, server, "script-filled", []dsl.DataSource{{Name: "filled", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-filled"}}, "/{{data.filled.id}}")
		response, counting := evaluate(t, scriptID)
		if got := errorMessages(response); got != "" {
			t.Fatalf("issues = %q", got)
		}
		if _, lists, pages := counting.counts("pool-filled"); lists != 0 || pages != 1 || counting.countCalls != 1 {
			t.Fatalf("lists=%d pages=%d counts=%d, want one page and one count for two groups", lists, pages, counting.countCalls)
		}
	})
}

// A file parameter that reads a bound data pool's column is judged on the
// columns its rows carry, found without listing the data pool whole. A read
// that stops before the last row keeps the columns the data pool lists on
// offer, so one only later rows carry is not lost to the column picker.
func TestEffectiveInputsFindsABoundParameterColumnWithoutListingRows(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	now := time.Now().UTC()
	// The data pool lists "id" and "later"; its rows also carry "extra", and
	// only the rows past the scan's bound carry "later".
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-undeclared", Name: "Undeclared", ProjectID: storage.DefaultProjectID, Columns: []string{"id", "later"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	rows := make([]*storage.SharedDataPoolRow, dataPoolColumnSettleRows+1000)
	for i := range rows {
		data := map[string]string{"id": itoa(i), "extra": "x"}
		if i >= dataPoolColumnSettleRows+500 {
			data["later"] = "v"
		}
		rows[i] = &storage.SharedDataPoolRow{ID: "undeclared-" + itoa(100000+i), PoolID: "pool-undeclared", Data: data, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
	}
	bulkSaveDataPoolRows(t, store, "pool-undeclared", rows)
	binding := storage.ScenarioDataPoolBinding{PoolID: "pool-undeclared", Alias: "bound", AccessMode: "read_only", SelectionStrategy: "sequential"}
	evaluate := func(id, column string) (string, string, *countingPoolStore) {
		t.Helper()
		script := httpScript(id, id)
		script.ProjectID = storage.DefaultProjectID
		script.Actions[0].Target = "/{{param.value}}"
		script.Parameters = []dsl.Parameter{{Name: "value", Type: "file", DataSource: "bound", Column: column, Selection: "sequential", Update: "each_iteration"}}
		if _, err := server.runner.StoreScriptDurable(script); err != nil {
			t.Fatal(err)
		}
		counting := newCountingPoolStore(store)
		response, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Run: &EffectiveInputsLayer{DataPools: []storage.ScenarioDataPoolBinding{binding}}, Groups: []EffectiveInputsGroupRequest{{ScriptID: id}}}, counting)
		if err != nil {
			t.Fatalf("EvaluateEffectiveInputs: %v", err)
		}
		var messages []string
		for _, issue := range response.Issues {
			if issue.Severity == effectiveInputsSeverityError {
				messages = append(messages, issue.Message)
			}
		}
		available := ""
		for _, need := range response.Groups[0].Data {
			if need.Alias == "bound" {
				available = strings.Join(need.AvailableColumns, ",")
			}
		}
		return strings.Join(messages, "; "), available, counting
	}
	allPages := len(rows)/replayLinkedPageSize + 1
	settlePages := dataPoolColumnSettleRows / replayLinkedPageSize
	got, available, counting := evaluate("script-undeclared-extra", "extra")
	if got != "" {
		t.Fatalf("issues = %q", got)
	}
	// Two reads (the data pool's shape, and the columns its rows carry), and
	// each stops at its bound: the rows carry a column the data pool does
	// not list, so each reads that far for others like it, never to the end.
	if _, lists, pages := counting.counts("pool-undeclared"); lists != 0 || pages != 2*settlePages || settlePages >= allPages {
		t.Fatalf("lists=%d pages=%d, want no list and two reads of %d pages (of %d)", lists, pages, settlePages, allPages)
	}
	if available != "extra,id,later" {
		t.Fatalf("available columns = %q, want the listed column later rows carry kept on offer", available)
	}
	// The engine reads a column exactly, so one the data pool spells in
	// another letter case is refused, naming its spelling.
	got, _, counting = evaluate("script-undeclared-cased", "Extra")
	if want := `parameter "value" reads the column "Extra" of data binding "bound", but the data pool spells it "extra"`; !strings.Contains(got, want) {
		t.Fatalf("issues = %q, want %q", got, want)
	}
	if _, lists, _ := counting.counts("pool-undeclared"); lists != 0 {
		t.Fatalf("the data pool was listed whole %d times", lists)
	}
	// A column no row carries is refused with every column the rows carry.
	got, _, counting = evaluate("script-undeclared-missing", "nickname")
	if want := `data binding "bound" has no column "nickname", which parameter "value" reads (columns: extra, id, later)`; !strings.Contains(got, want) {
		t.Fatalf("issues = %q, want %q", got, want)
	}
	if _, lists, _ := counting.counts("pool-undeclared"); lists != 0 {
		t.Fatalf("the data pool was listed whole %d times", lists)
	}
}

// A data pool that lists no columns, or whose rows carry one it does not
// list, may carry yet another further on: the read goes on to its bound
// before it stops, so a column that first appears after the first page is
// still offered, for a link and for a binding.
func TestEffectiveInputsOffersAnUnlistedColumnLaterRowsCarry(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-unlisted", Name: "Unlisted", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	rows := make([]*storage.SharedDataPoolRow, 600)
	for i := range rows {
		data := map[string]string{"id": itoa(i)}
		if i >= 500 {
			data["coupon"] = "SAVE"
		}
		rows[i] = &storage.SharedDataPoolRow{ID: "unlisted-" + itoa(100000+i), PoolID: "pool-unlisted", Data: data, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
	}
	bulkSaveDataPoolRows(t, store, "pool-unlisted", rows)
	available := func(scriptID, alias string, bindings ...storage.ScenarioDataPoolBinding) string {
		t.Helper()
		counting := newCountingPoolStore(store)
		response, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Run: &EffectiveInputsLayer{DataPools: bindings}, Groups: []EffectiveInputsGroupRequest{{ScriptID: scriptID}}}, counting)
		if err != nil {
			t.Fatalf("EvaluateEffectiveInputs: %v", err)
		}
		for _, issue := range response.Issues {
			if issue.Severity == effectiveInputsSeverityError {
				t.Fatalf("issue: %s", issue.Message)
			}
		}
		if _, lists, _ := counting.counts("pool-unlisted"); lists != 0 {
			t.Fatalf("the data pool was listed whole %d times", lists)
		}
		for _, need := range response.Groups[0].Data {
			if need.Alias == alias {
				return strings.Join(need.AvailableColumns, ",")
			}
		}
		t.Fatalf("no data need for %q: %#v", alias, response.Groups[0].Data)
		return ""
	}
	linked := storeLinkedScript(t, server, "script-unlisted-link", []dsl.DataSource{{Name: "p", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-unlisted"}}, "/{{data.p.id}}")
	if got := available(linked, "p"); got != "coupon,id" {
		t.Fatalf("a link's available columns = %q", got)
	}
	bound := storeLinkedScript(t, server, "script-unlisted-bound", nil, "/{{data.bound.id}}")
	binding := storage.ScenarioDataPoolBinding{PoolID: "pool-unlisted", Alias: "bound", AccessMode: "read_only", SelectionStrategy: "sequential"}
	if got := available(bound, "bound", binding); got != "coupon,id" {
		t.Fatalf("a binding's available columns = %q", got)
	}

	// The same for a data pool that lists some columns, once a row carries
	// one it does not list ("extra", from the first row): "coupon", which
	// first appears after the first page, is still found.
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-partly", Name: "Partly", ProjectID: storage.DefaultProjectID, Columns: []string{"id"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	partly := make([]*storage.SharedDataPoolRow, 1200)
	for i := range partly {
		data := map[string]string{"id": itoa(i), "extra": "x"}
		if i >= 600 {
			data["coupon"] = "SAVE"
		}
		partly[i] = &storage.SharedDataPoolRow{ID: "partly-" + itoa(100000+i), PoolID: "pool-partly", Data: data, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
	}
	bulkSaveDataPoolRows(t, store, "pool-partly", partly)
	read := func(scriptID, alias string, bindings ...storage.ScenarioDataPoolBinding) string {
		t.Helper()
		response, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Run: &EffectiveInputsLayer{DataPools: bindings}, Groups: []EffectiveInputsGroupRequest{{ScriptID: scriptID}}}, store)
		if err != nil {
			t.Fatalf("EvaluateEffectiveInputs: %v", err)
		}
		for _, need := range response.Groups[0].Data {
			if need.Alias == alias {
				return strings.Join(need.AvailableColumns, ",")
			}
		}
		t.Fatalf("no data need for %q: %#v", alias, response.Groups[0].Data)
		return ""
	}
	partlyLinked := storeLinkedScript(t, server, "script-partly-link", []dsl.DataSource{{Name: "p", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-partly"}}, "/{{data.p.id}}")
	if got := read(partlyLinked, "p"); got != "coupon,extra,id" {
		t.Fatalf("a link's available columns = %q", got)
	}
	// A binding's columns are read from its rows when the script reads one
	// the data pool does not list.
	partlyBound := storeLinkedScript(t, server, "script-partly-bound", nil, "/{{data.bound.extra}}")
	partlyBinding := storage.ScenarioDataPoolBinding{PoolID: "pool-partly", Alias: "bound", AccessMode: "read_only", SelectionStrategy: "sequential"}
	if got := read(partlyBound, "bound", partlyBinding); got != "coupon,extra,id" {
		t.Fatalf("a binding's available columns = %q", got)
	}
}

// A scan that stopped early answers only for the columns it was asked about:
// a later caller that asks about another column reads the data pool again,
// and a store that cannot count its active rows is read to the end.
func TestDataPoolColumnScanSettlesWhatItWasAskedAbout(t *testing.T) {
	_, store := newRuntimeOverrideTestServer(t)
	now := time.Now().UTC()
	// The data pool lists "id", so a first page of rows that carry only "id"
	// gives no reason to read on. (An unlisted column that first appears
	// after such a stop, as "Late" does here, is the one thing a partial
	// read does not report.)
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-scan", Name: "Scan", ProjectID: storage.DefaultProjectID, Columns: []string{"id"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	rows := make([]*storage.SharedDataPoolRow, 1200)
	for i := range rows {
		data := map[string]string{"id": itoa(i)}
		if i == len(rows)-1 {
			data["Late"] = "x"
		}
		rows[i] = &storage.SharedDataPoolRow{ID: "scan-" + itoa(100000+i), PoolID: "pool-scan", Data: data, CreatedAt: now.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now}
	}
	bulkSaveDataPoolRows(t, store, "pool-scan", rows)

	counting := newCountingPoolStore(store)
	cache := newDataPoolShapeCache(counting)
	shape, err := cache.shape("pool-scan", storage.DefaultProjectID, []string{"id"})
	if err != nil || shape.rowCount != len(rows) || strings.Join(shape.columns, ",") != "id" || len(shape.emptyColumns) != 0 || len(shape.unsettledColumns) != 0 {
		t.Fatalf("shape = %#v, %v", shape, err)
	}
	if _, _, pages := counting.counts("pool-scan"); pages != 1 {
		t.Fatalf("pages = %d, want 1", pages)
	}
	// The same question again is answered from the cache.
	if _, err := cache.shape("pool-scan", storage.DefaultProjectID, []string{"id"}); err != nil {
		t.Fatal(err)
	}
	if _, _, pages := counting.counts("pool-scan"); pages != 1 {
		t.Fatalf("pages = %d after a repeated question, want 1", pages)
	}
	// A column the first read did not settle is read for.
	shape, err = cache.shape("pool-scan", storage.DefaultProjectID, []string{"Late"})
	if err != nil || strings.Join(shape.columns, ",") != "Late,id" {
		t.Fatalf("shape = %#v, %v", shape, err)
	}
	if _, _, pages := counting.counts("pool-scan"); pages != 4 {
		t.Fatalf("pages = %d, want the first read's page and three more", pages)
	}

	// The columns a binding's rows carry match without regard to case.
	// A read that stops early says so: a column only later rows carry is
	// not in its answer.
	exact := newDataPoolShapeCache(newCountingPoolStore(store))
	if columns, known, complete := exact.exactColumns("pool-scan", []string{"ID"}, []string{"id"}); !known || complete || strings.Join(columns, ",") != "id" {
		t.Fatalf("exact columns = %v, known=%v complete=%v", columns, known, complete)
	}
	if columns, known, complete := exact.exactColumns("pool-scan", []string{"late"}, []string{"id"}); !known || !complete || strings.Join(columns, ",") != "Late,id" {
		t.Fatalf("exact columns = %v, known=%v complete=%v", columns, known, complete)
	}
	if columns, known, _ := exact.exactColumns("pool-missing", nil, nil); known || len(columns) != 0 {
		t.Fatalf("a data pool with no rows: %v, %v", columns, known)
	}
	// With no list to go by, the read goes on (here, to the end).
	if columns, known, complete := newDataPoolShapeCache(store).exactColumns("pool-scan", []string{"id"}, nil); !known || !complete || strings.Join(columns, ",") != "Late,id" {
		t.Fatalf("exact columns with no list = %v, known=%v complete=%v", columns, known, complete)
	}

	// A column with no value in the rows read is unsettled after an early
	// stop, and empty only once every row was read.
	now2 := now.Add(time.Hour)
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-unsettled", Name: "Unsettled", ProjectID: storage.DefaultProjectID, Columns: []string{"id", "notes"}, CreatedAt: now2, UpdatedAt: now2}); err != nil {
		t.Fatal(err)
	}
	wide := make([]*storage.SharedDataPoolRow, dataPoolColumnSettleRows+700)
	for i := range wide {
		wide[i] = &storage.SharedDataPoolRow{ID: "unsettled-" + itoa(100000+i), PoolID: "pool-unsettled", Data: map[string]string{"id": itoa(i), "notes": ""}, CreatedAt: now2.Add(time.Duration(i) * time.Microsecond), UpdatedAt: now2}
	}
	bulkSaveDataPoolRows(t, store, "pool-unsettled", wide)
	partial, err := newDataPoolShapeCache(store).shape("pool-unsettled", storage.DefaultProjectID, []string{"id"})
	if err != nil || len(partial.emptyColumns) != 0 || strings.Join(partial.unsettledColumns, ",") != "notes" || partial.rowCount != len(wide) {
		t.Fatalf("partial shape = %#v, %v", partial, err)
	}
	whole, err := newDataPoolShapeCache(store).shape("pool-unsettled", storage.DefaultProjectID, []string{"notes"})
	if err != nil || strings.Join(whole.emptyColumns, ",") != "notes" || len(whole.unsettledColumns) != 0 || whole.rowCount != len(wide) {
		t.Fatalf("whole shape = %#v, %v", whole, err)
	}
	// A listed column the rows spell in another letter case is not offered
	// as unsettled: only the rows' spelling is a column.
	cased, err := store.GetDataPool("pool-unsettled")
	if err != nil {
		t.Fatal(err)
	}
	cased.Columns = []string{"ID", "notes"}
	if err := store.SaveDataPool(cased); err != nil {
		t.Fatal(err)
	}
	partial, err = newDataPoolShapeCache(store).shape("pool-unsettled", storage.DefaultProjectID, []string{"id"})
	if err != nil || strings.Join(partial.columns, ",") != "id,notes" || strings.Join(partial.unsettledColumns, ",") != "notes" {
		t.Fatalf("partial shape with a column listed in another case = %#v, %v", partial, err)
	}

	// A store that pages but cannot count is read to the end, page by page.
	paged, err := scanDataPoolColumns(pagerOnlyStore{inner: store}, "pool-scan", dataPoolColumnWant{filled: []string{"id"}})
	if err != nil || !paged.complete || paged.activeRows != len(rows) || strings.Join(paged.columns(), ",") != "Late,id" {
		t.Fatalf("paged scan = %#v, %v", paged, err)
	}
}

// What the engine reads of the CSV a linked data pool becomes. Commas,
// quotes, tabs and line breaks inside a value survive, and an empty cell
// stays empty. The engine trims the white space around a value (so a value
// of only spaces reads as empty) and reads a CRLF inside a value as LF: its
// own, older behaviour for every CSV dataset, pinned here, not changed.
func TestLinkedDataPoolValuesRoundTripThroughTheEngine(t *testing.T) {
	cases := []struct {
		name, stored, read string
	}{
		{name: "comma", stored: "Doe, Jane", read: "Doe, Jane"},
		{name: "quotes", stored: `say "hi"`, read: `say "hi"`},
		{name: "tab inside", stored: "a\tb", read: "a\tb"},
		{name: "line break inside", stored: "line 1\nline 2", read: "line 1\nline 2"},
		{name: "empty cell", stored: "", read: ""},
		{name: "everything at once", stored: "a, \"b\"\tc\nd", read: "a, \"b\"\tc\nd"},
		// The engine's trim and line-ending rules.
		{name: "spaces around a value are trimmed", stored: "  padded  ", read: "padded"},
		{name: "tabs and line breaks around a value are trimmed", stored: "\t edge \n", read: "edge"},
		{name: "a value of only spaces reads as empty", stored: "   ", read: ""},
		{name: "CRLF inside a value becomes LF", stored: "line 1\r\nline 2", read: "line 1\nline 2"},
	}
	stored := make([]*storage.SharedDataPoolRow, len(cases))
	for i, tc := range cases {
		stored[i] = &storage.SharedDataPoolRow{ID: itoa(i), Data: map[string]string{"case": tc.name, "value": tc.stored, "other": "kept"}}
	}
	// A row that lacks a column reads it as empty.
	stored = append(stored, &storage.SharedDataPoolRow{ID: "sparse", Data: map[string]string{"case": "missing column"}})
	inline, columns, err := inlineCSVFromDataPoolRows(stored)
	if err != nil {
		t.Fatal(err)
	}
	got := engineRows(t, dataPoolCSVSource("linked", "sequential", inline, columns))
	if len(got) != len(stored) {
		t.Fatalf("engine read %d rows of %d from %q", len(got), len(stored), inline)
	}
	for i, tc := range cases {
		if got[i]["case"] != tc.name || got[i]["value"] != tc.read || got[i]["other"] != "kept" {
			t.Errorf("%s: stored %q, engine read %q (row %#v), want %q", tc.name, tc.stored, got[i]["value"], got[i], tc.read)
		}
	}
	if sparse := got[len(got)-1]; sparse["case"] != "missing column" || sparse["value"] != "" || sparse["other"] != "" {
		t.Errorf("sparse row = %#v", sparse)
	}

	// The same through a link, as a created test runs it.
	server, store := newRuntimeOverrideTestServer(t)
	rows := make([]map[string]string, len(cases))
	for i, tc := range cases {
		rows[i] = map[string]string{"case": tc.name, "value": tc.stored}
	}
	saveTestDataPool(t, store, "pool-values", "Values", nil, rows...)
	scriptID := storeLinkedScript(t, server, "script-values", []dsl.DataSource{{Name: "values", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-values"}}, "/{{data.values.case}}")
	created, err := server.runner.CreateTest(linkedRunRequest(scriptID))
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	linked := engineRows(t, compiledSource(t, created.Groups[0], "values"))
	if len(linked) != len(cases) {
		t.Fatalf("a test read %d rows of %d", len(linked), len(cases))
	}
	for i, tc := range cases {
		if linked[i]["case"] != tc.name || linked[i]["value"] != tc.read {
			t.Errorf("%s through a link: stored %q, engine read %q, want %q", tc.name, tc.stored, linked[i]["value"], tc.read)
		}
	}
}
