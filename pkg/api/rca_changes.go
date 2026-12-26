package api

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/jasonczech/apexload/pkg/trafficprofile"
)

// RunArchiveCISource is the commit a CI run was started for, and the
// deployment environment its job named. The repository is not recorded here.
type RunArchiveCISource struct {
	Commit      string `json:"commit"`
	Environment string `json:"environment,omitempty"`
}

// runArchiveCISource reads it from the run's own row; nil when no CI job
// started the run.
func runArchiveCISource(materializationKey string) *RunArchiveCISource {
	metadata, err := decodeCIRunMetadata(materializationKey)
	if err != nil {
		return nil
	}
	source := metadata.Source
	out := RunArchiveCISource{Commit: strings.ToLower(strings.TrimSpace(source.SHA)), Environment: strings.TrimSpace(source.Environment)}
	if head := strings.TrimSpace(source.HeadSHA); head != "" && strings.EqualFold(strings.TrimSpace(source.EventName), "pull_request") {
		// SHA is then the merge GitHub made up to test it.
		out.Commit = strings.ToLower(head)
	}
	if out.Commit == "" {
		return nil
	}
	return &out
}

func cloneRunArchiveCISource(src *RunArchiveCISource) *RunArchiveCISource {
	if src == nil {
		return nil
	}
	out := *src
	return &out
}

// workloadFlowDigest identifies what a script does: its requests and logic,
// apart from the settings, parameters and data a run may override. script is
// its disclosure-safe projection.
func workloadFlowDigest(script *dsl.Script) string {
	return comparisonDigest(struct {
		Protocol                string
		Init, Actions, Teardown []dsl.Action
	}{script.Protocol, script.Init, script.Actions, script.Teardown})
}

// noneRecorded says a run had none of something, as opposed to not saying.
const noneRecorded = rca.ChangeNone

// rcaRunChanges is what differs in how a run and its baseline were set up. It
// names runtime settings, never their values.
func rcaRunChanges(current, baseline *RunArchiveManifest) []rca.RunChange {
	if current == nil || baseline == nil {
		return nil
	}
	after, before := startProvenance(current), startProvenance(baseline)
	afterKey := comparisonWorkloadKey(&baselineComparisonRun{manifest: current}, nil, "")
	beforeKey := comparisonWorkloadKey(&baselineComparisonRun{manifest: baseline}, nil, "")
	var changes []rca.RunChange
	add := func(kind, scope, subject, before, after string) {
		changes = append(changes, rca.RunChange{Kind: kind, Scope: scope, Subject: subject, Before: before, After: after})
	}
	// unsaid adds what differs in a way that is not printed.
	unsaid := func(kind, scope, subject string, before, after any) {
		changes = append(changes, rca.RunChange{Kind: kind, Scope: scope, Subject: subject, Versions: changeVersions(before, after)})
	}
	run := rca.ChangeScopeRun

	// Only a mobile app's build is recorded (deviceAppChanges). Of any other
	// application under test, the commit that started the run is the nearest.
	switch a, b := before.CI, after.CI; {
	case a == nil && b == nil:
	case a == nil:
		add(rca.ChangeBuild, run, "", rca.ChangeUnrecorded, shortCommit(b.Commit))
	case b == nil:
		add(rca.ChangeBuild, run, "", shortCommit(a.Commit), rca.ChangeUnrecorded)
	default:
		if a.Commit != b.Commit {
			add(rca.ChangeBuild, run, "", shortCommit(a.Commit), shortCommit(b.Commit))
		}
		if !strings.EqualFold(a.Environment, b.Environment) {
			add(rca.ChangeEnvironment, run, "", archiveFirstNonEmpty(a.Environment, noneRecorded), archiveFirstNonEmpty(b.Environment, noneRecorded))
		}
	}
	if before.ReleaseID != after.ReleaseID {
		add(rca.ChangeRelease, run, "", archiveFirstNonEmpty(before.ReleaseID, noneRecorded), archiveFirstNonEmpty(after.ReleaseID, noneRecorded))
	}

	// Settings, pacing and data are found before the scripts, whose digests
	// hold them too.
	explained := map[string]bool{}
	was, is := groupsByName(before.Groups), groupsByName(after.Groups)
	names := make([]string, 0, len(was)+len(is))
	for _, groups := range []map[string]TestGroup{was, is} {
		for name := range groups {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	// What a group applies is the scenario's settings with its own over them:
	// one that only moved between the two, or that every group overrides, did
	// not change.
	settings, everywhere := map[string]map[string]string{}, map[string]int{}
	common := 0
	for _, name := range names {
		a, had := was[name]
		b, has := is[name]
		if !had || !has {
			continue
		}
		common++
		settings[name] = runtimeSettingChanges(mergeRuntimeSettings(before.RuntimeSettings, a.RuntimeSettings), mergeRuntimeSettings(after.RuntimeSettings, b.RuntimeSettings))
		for path := range settings[name] {
			everywhere[path]++
		}
	}
	// What only some of the groups' traffic passes is told apart by group.
	ofDevices := func(name, path string) bool {
		return networkShapingPath(path) && runHasDeviceObserver([]TestGroup{is[name]})
	}
	shared := map[string]bool{}
	ofRun := runtimeSettingChanges(before.RuntimeSettings, after.RuntimeSettings)
	for _, path := range slices.Sorted(maps.Keys(ofRun)) {
		if everywhere[path] == common && !slices.ContainsFunc(names, func(name string) bool { return ofDevices(name, path) }) {
			shared[path] = true
			changes = append(changes, rca.RunChange{Kind: rca.ChangeRuntimeSetting, Scope: run, Subject: path, Versions: ofRun[path]})
		}
	}
	builds, _ := deviceAppChanges(current, baseline)
	changes = append(changes, builds...)
	addLoadPlan(add, unsaid, before, after, was, is)
	inputsBefore, inputsAfter := inputsByGroup(before.Inputs), inputsByGroup(after.Inputs)
	if (before.Inputs == nil) != (after.Inputs == nil) {
		add(rca.ChangeData, run, "", rca.ChangeUnrecorded, rca.ChangeUnrecorded)
	}
	for _, name := range names {
		a, had := was[name]
		b, has := is[name]
		if !had || !has {
			present := map[bool]string{true: "present", false: "absent"}
			add(rca.ChangeWorkload, name, "", present[had], present[has])
			continue
		}
		for _, path := range slices.Sorted(maps.Keys(settings[name])) {
			explained[name] = true
			if !shared[path] {
				changes = append(changes, rca.RunChange{Kind: rca.ChangeRuntimeSetting, Scope: name, Subject: path, Context: ofDevices(name, path), Versions: settings[name][path]})
			}
		}
		old, now := beforeKey.Groups[name], afterKey.Groups[name]
		if old.Pacing != now.Pacing {
			explained[name] = true
			if beforeKey.Source != afterKey.Source {
				// One was read from the run's script, the other could not be.
				add(rca.ChangePacing, name, "", rca.ChangeUnrecorded, rca.ChangeUnrecorded)
			} else {
				unsaid(rca.ChangePacing, name, "", old.Pacing, now.Pacing)
			}
		}
		data := changedData(a, b)
		if before.Inputs != nil && after.Inputs != nil {
			data = append(data, changedInputs(inputsBefore[name], inputsAfter[name])...)
		}
		// Of two about one dataset, what certainly changed is the one to name.
		doubt := func(c rca.RunChange) int {
			if c.Uncertain {
				return 1
			}
			return 0
		}
		slices.SortStableFunc(data, func(x, y rca.RunChange) int {
			return cmp.Or(strings.Compare(x.Subject, y.Subject), cmp.Compare(doubt(x), doubt(y)))
		})
		data = slices.CompactFunc(data, func(x, y rca.RunChange) bool { return x.Subject == y.Subject })
		for _, c := range data {
			explained[name] = true
			c.Kind, c.Scope = rca.ChangeData, name
			changes = append(changes, c)
		}
		if script, changed := changedScript(old, now, explained[name]); changed {
			script.Kind, script.Scope = rca.ChangeScript, name
			changes = append(changes, script)
		}
	}
	// Generators are known only once the run has used them.
	if a, b := generatorSetup(baseline.Provenance), generatorSetup(current.Provenance); a != b {
		add(rca.ChangeGenerators, run, "", archiveFirstNonEmpty(a, rca.ChangeUnrecorded), archiveFirstNonEmpty(b, rca.ChangeUnrecorded))
	}
	return changes
}

// networkShapingPath reports whether a runtime setting is of the network
// conditions a load generator gives its own HTTP and browser traffic. The link
// of a phone it drives is not part of that.
func networkShapingPath(path string) bool {
	return strings.HasPrefix(path, "web_runtime.network_simulation") || strings.HasPrefix(path, "web_runtime.network_profiles")
}

// addLoadPlan adds what differs in when and how the load was offered: what a
// comparable workload may still differ in.
func addLoadPlan(add func(kind, scope, subject, before, after string), unsaid func(kind, scope, subject string, before, after any), before, after RunArchiveProvenance, was, is map[string]TestGroup) {
	run := rca.ChangeScopeRun
	workload := func(scope, subject, old, now string) {
		if old != now {
			add(rca.ChangeWorkload, scope, subject, archiveFirstNonEmpty(old, noneRecorded), archiveFirstNonEmpty(now, noneRecorded))
		}
	}
	// What is too long to print is only named.
	named := func(scope, subject string, old, now any) {
		if comparisonDigest(old) != comparisonDigest(now) {
			unsaid(rca.ChangeWorkload, scope, subject, old, now)
		}
	}
	if len(was) == 0 || len(is) == 0 {
		workload(run, "duration", plainDuration(before.Duration), plainDuration(after.Duration))
	}
	named(run, "traffic profile", offeredTraffic(before.TrafficProfile), offeredTraffic(after.TrafficProfile))
	// The rest of a goal only says what the run is judged by.
	goal := func(g *GoalConfig) any {
		if g == nil {
			g = &GoalConfig{}
		}
		return []any{g.TargetAverageTPS, g.MinVUsers, g.MaxVUsers}
	}
	named(run, "goal", goal(before.GoalConfig), goal(after.GoalConfig))
	for _, scope := range movedPlacements(before.Assignment, after.Assignment, was, is) {
		unsaid(rca.ChangeWorkload, scope, "generator placement", loadPlacements(before.Assignment, was, scope), loadPlacements(after.Assignment, is, scope))
	}
	for _, name := range slices.Sorted(maps.Keys(was)) {
		a, b := was[name], is[name]
		if _, both := is[name]; !both {
			continue
		}
		workload(name, "start offset", plainDuration(a.StartOffset), plainDuration(b.StartOffset))
		workload(name, "initialization", a.Initialization, b.Initialization)
		// Stages say how many VUsers ran and for how long.
		if len(a.Stages) > 0 || len(b.Stages) > 0 {
			named(name, "load stages", plainStages(a.Stages), plainStages(b.Stages))
			if len(a.Stages) > 0 && len(b.Stages) > 0 {
				continue
			}
		}
		workload(name, "VUsers", strconv.Itoa(a.VUsers), strconv.Itoa(b.VUsers))
		workload(name, "duration", plainDuration(archiveFirstNonEmpty(a.TargetDuration, before.Duration)), plainDuration(archiveFirstNonEmpty(b.TargetDuration, after.Duration)))
		workload(name, "ramp up", plainDuration(a.RampUp), plainDuration(b.RampUp))
		workload(name, "ramp down", plainDuration(a.RampDown), plainDuration(b.RampDown))
	}
}

// offeredTraffic is the load a traffic profile makes: each group's targets over
// time. The rest says where they came from, when, and what they may need.
func offeredTraffic(profile *TrafficProfile) any {
	if profile == nil {
		return nil
	}
	groups := make(map[string][]trafficprofile.RuntimePoint, len(profile.Mappings))
	for _, m := range profile.Mappings {
		groups[normalizeEffectiveGroupName(m.GroupName)] = m.Points
	}
	return []any{profile.RuntimeTarget, profile.Interpolation, plainDuration(profile.TargetDuration), groups}
}

// movedPlacements is whose load is placed otherwise. Only groups have load, so
// each is compared by where the scheduler may put it; the run's own assignment
// counts through them. It is the run's change when that changed and every group
// moved, or when the runs have no group in common to tell by.
func movedPlacements(before, after *GeneratorAssignmentSettings, was, is map[string]TestGroup) []string {
	var moved []string
	common := 0
	for _, name := range slices.Sorted(maps.Keys(was)) {
		b, both := is[name]
		if !both {
			continue
		}
		common++
		if comparisonDigest(groupPlacement(was[name], before)) != comparisonDigest(groupPlacement(b, after)) {
			moved = append(moved, name)
		}
	}
	if len(moved) == common && comparisonDigest(loadPlacement(before)) != comparisonDigest(loadPlacement(after)) {
		return []string{rca.ChangeScopeRun}
	}
	return moved
}

// loadPlacements is where the load of what movedPlacements names is placed.
func loadPlacements(run *GeneratorAssignmentSettings, groups map[string]TestGroup, scope string) GeneratorAssignmentSettings {
	if group, ok := groups[scope]; ok {
		return groupPlacement(group, run)
	}
	return loadPlacement(run)
}

// changeVersions tells what differs before and after from the next difference in the
// same, without saying either. A digest is as long as a script's: were two values to
// share one, accepting the first change would accept the second unseen. An archive
// masks its secrets, so none is in it.
func changeVersions(before, after any) string {
	return shortScriptDigest(comparisonDigest(before)) + ">" + shortScriptDigest(comparisonDigest(after))
}

// loadPlacement is where an assignment puts a run's load. What is to happen
// when a generator or the controller is lost, and what is held spare for it,
// moves none.
func loadPlacement(a *GeneratorAssignmentSettings) GeneratorAssignmentSettings {
	var out GeneratorAssignmentSettings
	if a != nil {
		out = *a
	}
	out.TolerateGeneratorLoss, out.FailoverPolicy, out.RecoverySpareVUsers = false, "", 0
	if out.PoolID != "" {
		out.SelectedTargets = nil // The pool's members when the run was created.
	}
	if out.Mode == generatorAssignmentModeAuto {
		out.Mode = "" // What none is.
	}
	if out.SharingMode == "shared" {
		out.SharingMode = "" // What none is.
	}
	return out
}

// groupPlacement is where a group's load may go, as chooseGeneratorShardsForGroup
// decides it: where its own assignment says, or the run's when it has none. An
// explicit auto is one, and leaves the run's. But a group on Java hosts stays in
// the run's pool: its own assignment can only narrow that.
func groupPlacement(group TestGroup, run *GeneratorAssignmentSettings) GeneratorAssignmentSettings {
	ofRun := loadPlacement(run)
	out := ofRun
	if !groupInheritsAssignment(group) {
		out = loadPlacement(group.Assignment)
		// These are the run's, whatever the group's assignment.
		out.SharingMode, out.SourceAffinity = ofRun.SharingMode, ofRun.SourceAffinity
	}
	java := javaHostSettings(group)
	out.JavaHost = java
	if java == nil {
		return out
	}
	out.ShardStrategy = "" // Java hosts are always shared out by capacity.
	if ofRun.PoolID == "" || groupInheritsAssignment(group) {
		return out
	}
	if out.Mode == generatorAssignmentModeSpecificHosts {
		out.SelectedTargets = slices.DeleteFunc(slices.Clone(out.SelectedTargets), func(target string) bool {
			return !slices.Contains(run.SelectedTargets, target)
		})
		return out
	}
	out.PoolID, out.Mode = ofRun.PoolID, ofRun.Mode
	return out
}

// plainDuration writes a duration one way: 10m and 600s are alike, and none is
// nothing.
func plainDuration(text string) string {
	text = strings.TrimSpace(text)
	d, err := time.ParseDuration(text)
	if err != nil {
		return text
	}
	if d == 0 {
		return ""
	}
	return d.String()
}

func plainStages(stages []storage.LoadStage) []storage.LoadStage {
	out := slices.Clone(stages)
	for i := range out {
		out[i].Name, out[i].Duration = "", plainDuration(out[i].Duration)
	}
	return out
}

// startProvenance is how a run was set up when it began.
func startProvenance(manifest *RunArchiveManifest) RunArchiveProvenance {
	if manifest.InitialProvenance != nil {
		out := *manifest.InitialProvenance
		if out.CI == nil {
			out.CI = manifest.Provenance.CI
		}
		if out.Inputs == nil {
			out.Inputs = manifest.Provenance.Inputs
		}
		return out
	}
	return manifest.Provenance
}

func groupsByName(groups []TestGroup) map[string]TestGroup {
	out := make(map[string]TestGroup, len(groups))
	for _, g := range groups {
		out[g.Name] = g
	}
	return out
}

func inputsByGroup(inputs *RunInputsSnapshot) map[string]EffectiveInputsGroup {
	out := map[string]EffectiveInputsGroup{}
	if inputs != nil {
		for _, g := range inputs.Groups {
			out[g.Name] = g
		}
	}
	return out
}

// shortCommit is as much of a commit as names it.
func shortCommit(commit string) string { return commit[:min(12, len(commit))] }

// shortScriptDigest is as much of a digest as tells two apart.
func shortScriptDigest(digest string) string {
	if _, hex, ok := strings.Cut(digest, ":"); ok {
		digest = hex
	}
	return digest[:min(12, len(digest))]
}

// changedScript compares a group's script. Its digest covers the compiled
// script, so whatever else changed of the group changes it too; its flow does
// not. A digest that differs by itself says something in the script does,
// which may be a note.
func changedScript(old, now rca.WorkloadGroup, otherwise bool) (rca.RunChange, bool) {
	switch {
	case old.FlowDigest != "" && now.FlowDigest != "" && old.FlowDigest != now.FlowDigest:
		return rca.RunChange{Before: shortScriptDigest(old.FlowDigest), After: shortScriptDigest(now.FlowDigest)}, true
	case old.ScriptDigest == "" || now.ScriptDigest == "":
		return rca.RunChange{Before: rca.ChangeUnrecorded, After: rca.ChangeUnrecorded}, true
	case old.ScriptDigest == now.ScriptDigest:
		return rca.RunChange{}, false
	case old.FlowDigest != "" && now.FlowDigest != "" && otherwise:
		return rca.RunChange{}, false
	}
	return rca.RunChange{Before: shortScriptDigest(old.ScriptDigest), After: shortScriptDigest(now.ScriptDigest), Uncertain: true}, true
}

// runtimeSettingChanges are the settings two override rows do
// not apply alike, by path with their versions, but for pacing and think time, which are compared as
// pacing. Secrets are masked in an archive, so a new secret is not found.
func runtimeSettingChanges(a, b *RuntimeSettingsOverride) map[string]string {
	if comparisonDigest(workloadRuntimeProjection(a)) == comparisonDigest(workloadRuntimeProjection(b)) {
		return nil
	}
	applied := func(row *RuntimeSettingsOverride) map[string]string {
		out := map[string]string{}
		// The app is compared by its build.
		row = runtimeSettingsWithoutDeviceApp(row)
		for _, path := range resolveEffectiveOverrideFields(row) {
			if top := overrideFieldTopSection(path); top == "pacing" || top == "think_time" {
				continue
			}
			alone := *row
			alone.OverrideFields = []string{path}
			if overrideFieldTopSection(path) != "env" {
				alone.Env = nil
			}
			if path != "redaction_rules" {
				alone.RedactionRules = nil
			}
			onlyCompactAlias(&alone, path)
			out[path] = comparisonDigest(workloadRuntimeProjection(&alone))
		}
		return out
	}
	before, after := applied(a), applied(b)
	out := map[string]string{}
	for path, digest := range before {
		if after[path] != digest {
			out[path] = changeVersions(digest, after[path])
		}
	}
	for path, digest := range after {
		if _, ok := before[path]; !ok {
			out[path] = changeVersions("", digest)
		}
	}
	if len(out) == 0 { // Something differs that no path tells apart.
		out[""] = changeVersions(workloadRuntimeProjection(a), workloadRuntimeProjection(b))
	}
	return out
}

// onlyCompactAlias leaves a row that lists one path the compact fields that
// belong to it: the others apply whether they are listed or not.
func onlyCompactAlias(row *RuntimeSettingsOverride, path string) {
	of := func(section, field string) bool { return path == section || path == section+"."+field }
	if !of("run_logic", "iterations") {
		row.Iterations = nil
	}
	if !of("run_logic", "auto_transactions") {
		row.AutoTransactions = ""
	}
	if !of("log", "level") {
		row.LogLevel = ""
	}
	if row.Browser == nil {
		return
	}
	browser := *row.Browser
	row.Browser = &browser
	if !of("browser", "headless") {
		browser.Headless = nil
	}
	if !of("browser", "device_profile") {
		browser.DeviceProfile = ""
	}
	if !of("browser", "touch_mode") {
		browser.TouchMode = nil
	}
	if !of("browser", "orientation") {
		browser.Orientation = ""
	}
	if browser == (RuntimeBrowserOverride{}) {
		row.Browser = nil
	}
}

// changedData lists the datasets linked to data pools whose pool, or its rows,
// changed between two runs of a group.
func changedData(a, b TestGroup) []rca.RunChange {
	pools := func(g TestGroup) map[string]LinkedDataPoolUse {
		out := map[string]LinkedDataPoolUse{}
		for _, use := range g.LinkedDataPools {
			out[use.Dataset] = use
		}
		return out
	}
	before, after := pools(a), pools(b)
	var out []rca.RunChange
	for name, old := range before {
		now, ok := after[name]
		switch {
		case !ok:
			out = append(out, rca.RunChange{Subject: name, Before: old.PoolName, After: noneRecorded})
		case old.PoolID != now.PoolID:
			change := rca.RunChange{Subject: name, Before: old.PoolName, After: now.PoolName}
			if old.PoolName == now.PoolName {
				change.Versions = changeVersions(old.PoolID, now.PoolID)
			}
			out = append(out, change)
		case old.RowsRevision == "" || now.RowsRevision == "":
			out = append(out, rca.RunChange{Subject: name, Before: rca.ChangeUnrecorded, After: rca.ChangeUnrecorded})
		case old.RowsRevision != now.RowsRevision:
			// The revision is of the rows' own IDs and states too, so loading
			// the same data again changes it.
			out = append(out, rca.RunChange{Subject: name, Uncertain: true, Versions: changeVersions(old.RowsRevision, now.RowsRevision)})
		}
	}
	for name, now := range after {
		if _, ok := before[name]; !ok {
			out = append(out, rca.RunChange{Subject: name, Before: noneRecorded, After: now.PoolName})
		}
	}
	return out
}

// changedInputs lists the data a group's needs were bound to differently, and
// the parameters whose overrides differ, by name.
func changedInputs(a, b EffectiveInputsGroup) []rca.RunChange {
	inputs := func(g EffectiveInputsGroup) map[string]string {
		out := map[string]string{}
		for _, need := range g.Data {
			out[need.Alias] = comparisonDigest([]any{need.Source, need.Strategy, need.PoolID, need.ProjectTableID, need.LiveTable})
		}
		for _, p := range g.Parameters {
			if len(p.OverriddenFields) > 0 {
				out["parameter "+p.Name] = comparisonDigest(p.Effective)
			}
		}
		return out
	}
	before, after := inputs(a), inputs(b)
	var out []rca.RunChange
	for name, digest := range before {
		if after[name] != digest {
			out = append(out, rca.RunChange{Subject: name, Versions: changeVersions(digest, after[name])})
		}
	}
	for name, digest := range after {
		if _, ok := before[name]; !ok {
			out = append(out, rca.RunChange{Subject: name, Versions: changeVersions("", digest)})
		}
	}
	return out
}

// generatorSetup describes the generators that drove a run: how many, their
// version, pool and size. It is empty when they were not recorded, or one that
// was used could not be asked: its size is then missing, not changed.
func generatorSetup(p RunArchiveProvenance) string {
	used := map[string]bool{}
	for _, shard := range p.GeneratorShards {
		if target := strings.TrimSpace(shard.Target); target != "" {
			used[target] = true
		}
	}
	kinds, found := map[string]int{}, map[string]bool{}
	for _, g := range p.GeneratorInventory {
		target := strings.TrimSpace(g.Target)
		if len(used) > 0 && !used[target] {
			continue
		}
		if g.Status == "unreachable" {
			return ""
		}
		found[target] = true
		kind := "version " + archiveFirstNonEmpty(g.Version, "unknown")
		if pool := archiveFirstNonEmpty(g.PoolName, g.FleetPoolID); pool != "" {
			kind += ", pool " + pool
		}
		if g.CPULimitCores > 0 || g.MemoryLimitBytes > 0 {
			kind += fmt.Sprintf(", %g cores, %g GiB", g.CPULimitCores, float64(g.MemoryLimitBytes>>20)/1024)
		}
		kinds[kind]++
	}
	if len(used) > len(found) {
		return ""
	}
	out := make([]string, 0, len(kinds))
	for kind, n := range kinds {
		out = append(out, fmt.Sprintf("%d with %s", n, kind))
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}
