package api

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func liveDeclaringScript(id, name string, link dsl.LiveTableLink, extra ...dsl.DataSource) *dsl.Script {
	script := httpScript(id, name)
	script.ProjectID = storage.DefaultProjectID
	script.DataSources = append([]dsl.DataSource{{Name: "work", Type: dsl.DataSourceTypeLiveTable, PoolID: "live-seed", PoolName: "Live seed", LiveTable: &link}}, extra...)
	return script
}

func storeLiveDeclaringScripts(t *testing.T, runner *TestRunner, scripts ...*dsl.Script) {
	t.Helper()
	for _, script := range scripts {
		if _, err := runner.StoreScriptDurable(script); err != nil {
			t.Fatalf("store %s: %v", script.ID, err)
		}
	}
}

func liveBindingByAlias(bindings []storage.ScenarioDataPoolBinding, alias string) (storage.ScenarioDataPoolBinding, bool) {
	for _, binding := range bindings {
		if strings.EqualFold(binding.Alias, alias) {
			return binding, true
		}
	}
	return storage.ScenarioDataPoolBinding{}, false
}

func TestCreateTestMergesScriptLiveTable(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	storeLiveDeclaringScripts(t, runner, liveDeclaringScript("declaring", "Declaring", dsl.LiveTableLink{Selection: "next"}))
	test, err := runner.CreateTest(CreateTestRequest{Name: "Declared", Duration: "1m", Groups: []CreateGroupEntry{{Name: "Workers", ScriptID: "declaring", VUsers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	binding, ok := liveBindingByAlias(test.DataPools, "work")
	if !ok || binding.AccessMode != "live" || binding.PoolID != "live-seed" || binding.SelectionStrategy != "next" || binding.LiveOptions == nil || binding.LiveOptions.Profile != "native_queue" {
		t.Fatalf("run bindings = %#v", test.DataPools)
	}
	group := test.Groups[0]
	if len(group.DeclaredLiveTables) != 1 || group.DeclaredLiveTables[0].Alias != "work" || group.DeclaredLiveTables[0].Overridden || group.DeclaredLiveTables[0].PoolID != "live-seed" {
		t.Fatalf("declared = %#v", group.DeclaredLiveTables)
	}
	for _, source := range group.script.DataSources {
		if source.IsLiveTableLink() {
			t.Fatal("the compiled script still carries the live table declaration")
		}
	}
	if group.baseScript == nil || len(dsl.ScriptLiveTableLinks(group.baseScript)) != 1 {
		t.Fatal("the base script must keep the declaration for revisions")
	}
	if len(group.ReplacedScriptSources) != 0 {
		t.Fatalf("a script's own declaration replaces nothing: %v", group.ReplacedScriptSources)
	}
	if err := runner.prepareLiveTables(context.Background(), test); err != nil {
		t.Fatalf("prepare live tables from a script declaration: %v", err)
	}
	table := runner.liveRun(test.ID).tables[liveTableID(test.ID, "work")].table
	if table.Stats().Counts.Seeded != 2 {
		t.Fatalf("seeded rows = %+v", table.Stats())
	}
}

func TestRunBindingOverridesScriptLiveTable(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	storeLiveDeclaringScripts(t, runner, liveDeclaringScript("declaring", "Declaring", dsl.LiveTableLink{Selection: "next"}))
	test, err := runner.CreateTest(CreateTestRequest{Name: "Overridden", Duration: "1m",
		Groups:    []CreateGroupEntry{{Name: "Workers", ScriptID: "declaring", VUsers: 1}},
		DataPools: []storage.ScenarioDataPoolBinding{{PoolID: "live-seed", Alias: "work", AccessMode: "live", SelectionStrategy: "pop"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, _ := liveBindingByAlias(test.DataPools, "work")
	if binding.SelectionStrategy != "pop" || len(test.DataPools) != 1 {
		t.Fatalf("the run binding must win: %#v", test.DataPools)
	}
	group := test.Groups[0]
	if len(group.DeclaredLiveTables) != 1 || !group.DeclaredLiveTables[0].Overridden {
		t.Fatalf("declared = %#v", group.DeclaredLiveTables)
	}
	if len(group.ReplacedScriptSources) != 1 || group.ReplacedScriptSourceTypes["work"] != dsl.DataSourceTypeLiveTable {
		t.Fatalf("replaced = %v %v", group.ReplacedScriptSources, group.ReplacedScriptSourceTypes)
	}
}

func TestEmptyExplicitBindingsKeepScriptLiveTables(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	storeLiveDeclaringScripts(t, runner, liveDeclaringScript("declaring", "Declaring", dsl.LiveTableLink{}))
	test, err := runner.CreateTest(CreateTestRequest{Name: "Empty list", Duration: "1m", Groups: []CreateGroupEntry{{Name: "Workers", ScriptID: "declaring", VUsers: 1}}, DataPools: []storage.ScenarioDataPoolBinding{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := liveBindingByAlias(test.DataPools, "work"); !ok {
		t.Fatalf("an explicit empty list must not remove script declarations: %#v", test.DataPools)
	}
}

func TestCreateTestRefusesScriptLiveTableConflicts(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	storeLiveDeclaringScripts(t, runner,
		liveDeclaringScript("next-script", "Next script", dsl.LiveTableLink{Selection: "next"}),
		liveDeclaringScript("pop-script", "Pop script", dsl.LiveTableLink{Selection: "pop"}),
		liveDeclaringScript("same-next", "Same next", dsl.LiveTableLink{Selection: "next"}),
	)
	holder := httpScript("holder", "Holder")
	holder.ProjectID = storage.DefaultProjectID
	holder.DataSources = []dsl.DataSource{{Name: "work", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true}}
	unchosen := liveDeclaringScript("unchosen", "Unchosen", dsl.LiveTableLink{})
	unchosen.DataSources[0].PoolID = ""
	storeLiveDeclaringScripts(t, runner, holder, unchosen)
	groups := func(ids ...string) []CreateGroupEntry {
		var out []CreateGroupEntry
		for _, id := range ids {
			out = append(out, CreateGroupEntry{Name: id, ScriptID: id, VUsers: 1})
		}
		return out
	}
	for _, tc := range []struct {
		name string
		ids  []string
		want []string
	}{
		{"declarations differ", []string{"next-script", "pop-script"}, []string{`live table "work" is declared differently by script "Next script" (group "next-script") and script "Pop script" (group "pop-script"): selection differ`}},
		{"declaration versus dataset", []string{"next-script", "holder"}, []string{`declares the live table "work", but script "Holder" (group "holder") holds its own dataset "work"`}},
		{"unchosen pool", []string{"unchosen"}, []string{`live table "work" has no data pool chosen; choose it in the script editor`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner.CreateTest(CreateTestRequest{Name: tc.name, Duration: "1m", Groups: groups(tc.ids...)})
			if err == nil {
				t.Fatal("expected the run to be refused")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) || !strings.HasPrefix(err.Error(), "invalid script live tables: ") {
					t.Fatalf("err = %v, want %q", err, want)
				}
			}
		})
	}
	t.Run("identical declarations share one table", func(t *testing.T) {
		test, err := runner.CreateTest(CreateTestRequest{Name: "Shared", Duration: "1m", Groups: groups("next-script", "same-next")})
		if err != nil {
			t.Fatal(err)
		}
		if len(test.DataPools) != 1 {
			t.Fatalf("bindings = %#v", test.DataPools)
		}
	})
	t.Run("an override suppresses the conflict", func(t *testing.T) {
		_, err := runner.CreateTest(CreateTestRequest{Name: "Overridden", Duration: "1m", Groups: groups("next-script", "pop-script"),
			DataPools: []storage.ScenarioDataPoolBinding{{PoolID: "live-seed", Alias: "work", AccessMode: "live", SelectionStrategy: "lease"}}})
		if err != nil {
			t.Fatalf("an explicit binding must settle the name: %v", err)
		}
	})
}

func TestRevisionKeepsScriptDeclaredLiveTable(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	storeLiveDeclaringScripts(t, runner, liveDeclaringScript("declaring", "Declaring", dsl.LiveTableLink{Selection: "next"}))
	source, err := runner.CreateTest(CreateTestRequest{Name: "Queued source", Duration: "1m", Groups: []CreateGroupEntry{{Name: "Workers", ScriptID: "declaring", VUsers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	// A later library edit does not change a revision of the queued run.
	storeLiveDeclaringScripts(t, runner, liveDeclaringScript("declaring", "Declaring", dsl.LiveTableLink{Selection: "pop"}))
	revised, err := runner.CreateTest(CreateTestRequest{Name: "Revised", RevisionSourceTestID: source.ID})
	if err != nil {
		t.Fatal(err)
	}
	binding, ok := liveBindingByAlias(revised.DataPools, "work")
	if !ok || binding.SelectionStrategy != "next" || len(revised.DataPools) != 1 {
		t.Fatalf("revision bindings = %#v", revised.DataPools)
	}
	if len(revised.Groups[0].DeclaredLiveTables) != 1 || revised.Groups[0].DeclaredLiveTables[0].Overridden {
		t.Fatalf("revision declared = %#v", revised.Groups[0].DeclaredLiveTables)
	}
}

func TestDeclaredLiveTableUsesKeepsMergedMarksAndAddsNewDeclarations(t *testing.T) {
	merged := []DeclaredLiveTableUse{{Alias: "work", Scope: "run", Overridden: true}}
	stripped := []dsl.DataSource{
		{Name: "Work", Type: dsl.DataSourceTypeLiveTable, PoolID: "p", LiveTable: &dsl.LiveTableLink{}},
		{Name: "orders", Type: dsl.DataSourceTypeLiveTable, LiveTable: &dsl.LiveTableLink{Scope: "project", ProjectTableID: "t"}},
	}
	uses := declaredLiveTableUses(merged, stripped)
	if len(uses) != 2 || !uses[0].Overridden || uses[1].Alias != "orders" || uses[1].Overridden || uses[1].Scope != "project" || uses[1].ProjectTableID != "t" {
		t.Fatalf("uses = %#v", uses)
	}
}

func TestEffectiveInputsScriptLiveTableLayer(t *testing.T) {
	runner, store, _ := newLiveRuntimeFixture(t, "memory", "discard")
	storeLiveDeclaringScripts(t, runner,
		liveDeclaringScript("declaring", "Declaring", dsl.LiveTableLink{Selection: "next", EndMode: "discard"}),
		liveDeclaringScript("pop-script", "Pop script", dsl.LiveTableLink{Selection: "pop"}),
	)
	needFor := func(response *EffectiveInputsResponse) EffectiveDataNeed {
		t.Helper()
		for _, need := range response.Groups[0].Data {
			if need.Alias == "work" {
				return need
			}
		}
		t.Fatalf("no need for work: %#v", response.Groups[0].Data)
		return EffectiveDataNeed{}
	}
	response, err := runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Groups: []EffectiveInputsGroupRequest{{Name: "Workers", ScriptID: "declaring"}}}, store)
	if err != nil {
		t.Fatal(err)
	}
	need := needFor(response)
	if need.Source != "live_table" || need.Layer != parameterPatchLayerScript || need.ReplacesScriptSource || need.LiveTable == nil || need.LiveTable.Scope != "run" || need.LiveTable.EndMode != "discard" || strings.Join(need.LiveTable.DeclaredInGroups, ",") != "Workers" {
		t.Fatalf("need = %#v live=%#v", need, need.LiveTable)
	}

	response, err = runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Groups: []EffectiveInputsGroupRequest{{Name: "Workers", ScriptID: "declaring"}},
		Run: &EffectiveInputsLayer{DataPools: []storage.ScenarioDataPoolBinding{{PoolID: "live-seed", Alias: "work", AccessMode: "read_only"}}}}, store)
	if err != nil {
		t.Fatal(err)
	}
	need = needFor(response)
	if need.Layer != parameterPatchLayerRun || !need.ReplacesScriptSource || need.ReplacedSourceType != dsl.DataSourceTypeLiveTable || need.LiveTable != nil {
		t.Fatalf("overridden need = %#v", need)
	}

	response, err = runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Groups: []EffectiveInputsGroupRequest{{Name: "A", ScriptID: "declaring"}, {Name: "B", ScriptID: "pop-script"}}}, store)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, issue := range response.Issues {
		if issue.Code == effectiveInputsIssueScriptLiveConflict && issue.Alias == "work" && issue.Layer == parameterPatchLayerScript {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a %s issue, got %#v", effectiveInputsIssueScriptLiveConflict, response.Issues)
	}
}

// A script declaration meets the same continuation rule as an explicit
// binding: a memory-only table cannot continue on another controller.
func TestScriptLiveTableContinuationRule(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	storeLiveDeclaringScripts(t, runner, liveDeclaringScript("memory-table", "Memory table", dsl.LiveTableLink{}))
	_, err := runner.CreateTest(CreateTestRequest{Name: "Memory continuation", Duration: "1m", Groups: []CreateGroupEntry{{ScriptID: "memory-table", VUsers: 1}},
		Assignment: &GeneratorAssignmentSettings{FailoverPolicy: "continue"}})
	if err == nil || !strings.Contains(err.Error(), errLiveTableHAContinuationUnavailable.Error()) {
		t.Fatalf("creation admitted a memory-only declared table under continuation: %v", err)
	}
}

// A revision that drops the declaring group drops its table; one that adds a
// group declaring the name differently conflicts as a fresh run would.
func TestRevisionRederivesScriptDeclaredLiveTables(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	other := httpScript("plain", "Plain")
	other.ProjectID = storage.DefaultProjectID
	storeLiveDeclaringScripts(t, runner,
		liveDeclaringScript("declaring", "Declaring", dsl.LiveTableLink{Selection: "next"}),
		liveDeclaringScript("pop-script", "Pop script", dsl.LiveTableLink{Selection: "pop"}),
		other,
	)
	source, err := runner.CreateTest(CreateTestRequest{Name: "Source", Duration: "1m", Groups: []CreateGroupEntry{
		{Name: "Workers", ScriptID: "declaring", VUsers: 1},
		{Name: "Other", ScriptID: "plain", VUsers: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	keepOther := 1
	dropped, err := runner.CreateTest(CreateTestRequest{Name: "Dropped", RevisionSourceTestID: source.ID, Duration: "1m",
		Groups: []CreateGroupEntry{{Name: "Other", ScriptID: "plain", VUsers: 1, RevisionSourceGroupIndex: &keepOther}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := liveBindingByAlias(dropped.DataPools, "work"); ok {
		t.Fatalf("a dropped group's declared table must not stay: %#v", dropped.DataPools)
	}
	keepWorkers := 0
	_, err = runner.CreateTest(CreateTestRequest{Name: "Added", RevisionSourceTestID: source.ID, Duration: "1m",
		Groups: []CreateGroupEntry{
			{Name: "Workers", ScriptID: "declaring", VUsers: 1, RevisionSourceGroupIndex: &keepWorkers},
			{Name: "Poppers", ScriptID: "pop-script", VUsers: 1, RevisionNewGroup: true},
		}})
	if err == nil || !strings.Contains(err.Error(), `live table "work" is declared differently`) {
		t.Fatalf("a new group's differing declaration must conflict: %v", err)
	}
}

// Each group's own declaration decides whether an explicit binding
// overrides it.
func TestOverrideMarksFollowEachGroupsDeclaration(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	storeLiveDeclaringScripts(t, runner,
		liveDeclaringScript("next-script", "Next script", dsl.LiveTableLink{Selection: "next"}),
		liveDeclaringScript("pop-script", "Pop script", dsl.LiveTableLink{Selection: "pop"}),
	)
	explicit, err := normalizeDataPoolBindingIntent([]storage.ScenarioDataPoolBinding{{PoolID: "live-seed", PoolName: "Live seed", Alias: "work", AccessMode: "live", SelectionStrategy: "next"}})
	if err != nil {
		t.Fatal(err)
	}
	test, err := runner.CreateTest(CreateTestRequest{Name: "Marks", Duration: "1m", DataPools: explicit, Groups: []CreateGroupEntry{
		{Name: "A", ScriptID: "next-script", VUsers: 1},
		{Name: "B", ScriptID: "pop-script", VUsers: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if test.Groups[0].DeclaredLiveTables[0].Overridden {
		t.Fatal("group A declares exactly the explicit binding; it is not overridden")
	}
	if !test.Groups[1].DeclaredLiveTables[0].Overridden || len(test.Groups[1].ReplacedScriptSources) != 1 {
		t.Fatalf("group B declares pop; the explicit next binding overrides it: %#v %v", test.Groups[1].DeclaredLiveTables, test.Groups[1].ReplacedScriptSources)
	}
}

// A preview binding equal to the declaration is the script's own, as the
// created test records it.
func TestEffectiveInputsEqualBindingStaysScriptLayer(t *testing.T) {
	runner, store, _ := newLiveRuntimeFixture(t, "memory", "discard")
	storeLiveDeclaringScripts(t, runner, liveDeclaringScript("declaring", "Declaring", dsl.LiveTableLink{Selection: "next"}))
	response, err := runner.EvaluateEffectiveInputs(EffectiveInputsRequest{ProjectID: storage.DefaultProjectID, Groups: []EffectiveInputsGroupRequest{{Name: "Workers", ScriptID: "declaring"}},
		Run: &EffectiveInputsLayer{DataPools: []storage.ScenarioDataPoolBinding{{PoolID: "live-seed", Alias: "work", AccessMode: "live", SelectionStrategy: "next"}}}}, store)
	if err != nil {
		t.Fatal(err)
	}
	for _, need := range response.Groups[0].Data {
		if need.Alias == "work" && (need.Layer != parameterPatchLayerScript || need.ReplacesScriptSource) {
			t.Fatalf("need = %#v", need)
		}
	}
}

func TestSharedAssetUsageListsLiveTableScripts(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	createScriptLinkTestProjectTable(t, store, "project-table-orders", "Orders")
	script := httpScript("linker", "Linker")
	script.ProjectID = storage.DefaultProjectID
	script.DataSources = []dsl.DataSource{{Name: "orders", Type: dsl.DataSourceTypeLiveTable, LiveTable: &dsl.LiveTableLink{Scope: "project", ProjectTableID: "project-table-orders"}}}
	if err := store.SaveScript(script); err != nil {
		t.Fatal(err)
	}
	links, err := store.ListProjectLiveTableScriptLinks(storage.DefaultProjectID)
	if err != nil || len(links) != 1 || links[0].TableID != "project-table-orders" || links[0].Dataset != "orders" || links[0].ScriptName != "Linker" {
		t.Fatalf("links = %#v, err %v", links, err)
	}
	w := serveLinkTestJSON(t, s, http.MethodGet, "/api/v1/projects/"+storage.DefaultProjectID+"/shared-asset-usage?include=live_tables", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"live_table_scripts":{"project-table-orders":[{"id":"linker","name":"Linker","dataset":"orders"}]}`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The dashboard's revised copy sends the source run's binding list back; the
// bindings the source derived from scripts are still derived again.
func TestRevisionSendingTheSourceBindingsRederives(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	other := httpScript("plain", "Plain")
	other.ProjectID = storage.DefaultProjectID
	storeLiveDeclaringScripts(t, runner, liveDeclaringScript("declaring", "Declaring", dsl.LiveTableLink{Selection: "next"}), other)
	source, err := runner.CreateTest(CreateTestRequest{Name: "Source", Duration: "1m", Groups: []CreateGroupEntry{
		{Name: "Workers", ScriptID: "declaring", VUsers: 1},
		{Name: "Other", ScriptID: "plain", VUsers: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !source.Groups[0].DeclaredLiveTables[0].Derived {
		t.Fatal("a binding added from the script must be recorded as derived")
	}
	keepOther := 1
	dropped, err := runner.CreateTest(CreateTestRequest{Name: "Dropped", RevisionSourceTestID: source.ID, Duration: "1m",
		DataPools: cloneScenarioDataPoolBindings(source.DataPools),
		Groups:    []CreateGroupEntry{{Name: "Other", ScriptID: "plain", VUsers: 1, RevisionSourceGroupIndex: &keepOther}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := liveBindingByAlias(dropped.DataPools, "work"); ok {
		t.Fatalf("the source's derived table must not stay when sent back unchanged: %#v", dropped.DataPools)
	}
}

// An explicit binding equal to one group's declaration is explicit: a
// revision keeps it rather than re-deriving (and refusing) the name.
func TestRevisionKeepsAnExplicitBindingEqualToADeclaration(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	storeLiveDeclaringScripts(t, runner,
		liveDeclaringScript("next-script", "Next script", dsl.LiveTableLink{Selection: "next"}),
		liveDeclaringScript("pop-script", "Pop script", dsl.LiveTableLink{Selection: "pop"}),
	)
	explicit, err := normalizeDataPoolBindingIntent([]storage.ScenarioDataPoolBinding{{PoolID: "live-seed", PoolName: "Live seed", Alias: "work", AccessMode: "live", SelectionStrategy: "next"}})
	if err != nil {
		t.Fatal(err)
	}
	source, err := runner.CreateTest(CreateTestRequest{Name: "Source", Duration: "1m", DataPools: explicit, Groups: []CreateGroupEntry{
		{Name: "A", ScriptID: "next-script", VUsers: 1},
		{Name: "B", ScriptID: "pop-script", VUsers: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.CreateTest(CreateTestRequest{Name: "Revised", RevisionSourceTestID: source.ID}); err != nil {
		t.Fatalf("the accepted source must revise: %v", err)
	}
}

// A runtime settings edit of a queued run keeps the declaration marks, so a
// later revision still derives the table again.
func TestRuntimeSettingsEditKeepsDeclarationMarks(t *testing.T) {
	runner, _, _ := newLiveRuntimeFixture(t, "memory", "discard")
	other := httpScript("plain", "Plain")
	other.ProjectID = storage.DefaultProjectID
	storeLiveDeclaringScripts(t, runner, liveDeclaringScript("declaring", "Declaring", dsl.LiveTableLink{Selection: "next"}), other)
	source, err := runner.CreateTest(CreateTestRequest{Name: "Source", Duration: "1m", Groups: []CreateGroupEntry{
		{Name: "Workers", ScriptID: "declaring", VUsers: 1},
		{Name: "Other", ScriptID: "plain", VUsers: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	revision := mustGroupSettingsRevision(t, runner, source.ID, "Workers")
	if _, err := runner.UpdateTestGroupRuntimeSettings(source.ID, "Workers", revision, &RuntimeSettingsOverride{ThinkTime: &dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 100}, OverrideFields: []string{"think_time.type", "think_time.mean_ms"}}, []string{"think_time"}); err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
	}
	edited, _ := runner.GetTest(source.ID)
	if uses := edited.Groups[0].DeclaredLiveTables; len(uses) != 1 || !uses[0].Derived {
		t.Fatalf("the edit lost the declaration marks: %#v", uses)
	}
	keepOther := 1
	dropped, err := runner.CreateTest(CreateTestRequest{Name: "Dropped", RevisionSourceTestID: source.ID, Duration: "1m",
		DataPools: cloneScenarioDataPoolBindings(edited.DataPools),
		Groups:    []CreateGroupEntry{{Name: "Other", ScriptID: "plain", VUsers: 1, RevisionSourceGroupIndex: &keepOther}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := liveBindingByAlias(dropped.DataPools, "work"); ok {
		t.Fatalf("the dropped group's table stayed: %#v", dropped.DataPools)
	}
}

func TestMergeDeclaredLiveTableMarksKeepsSourceUses(t *testing.T) {
	source := []DeclaredLiveTableUse{
		{Alias: "orders", Scope: "run", Overridden: true},
		{Alias: "Queue", Scope: "project", ProjectTableID: "t1", ProjectTableName: "Work queue"},
	}
	merged := []DeclaredLiveTableUse{
		{Alias: "queue", Scope: "project", ProjectTableID: "t1", Derived: true},
		{Alias: "extra", Scope: "run"},
	}
	got := mergeDeclaredLiveTableMarks(source, merged)
	want := []DeclaredLiveTableUse{
		{Alias: "orders", Scope: "run", Overridden: true},
		{Alias: "queue", Scope: "project", ProjectTableID: "t1", ProjectTableName: "Work queue", Derived: true},
		{Alias: "extra", Scope: "run"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("marks = %#v, want %#v", got, want)
	}
	if got := mergeDeclaredLiveTableMarks(source, nil); !reflect.DeepEqual(got, source) {
		t.Fatalf("no merge marks = %#v, want the source's", got)
	}
}
