package api

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/rca"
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
const noneRecorded = "none"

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
	run := rca.ChangeScopeRun

	// The build of the application under test is not recorded; the commit
	// that started the run is the nearest to it.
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
		if a.Environment != b.Environment {
			add(rca.ChangeEnvironment, run, "", archiveFirstNonEmpty(a.Environment, noneRecorded), archiveFirstNonEmpty(b.Environment, noneRecorded))
		}
	}
	if before.ReleaseID != after.ReleaseID {
		add(rca.ChangeRelease, run, "", archiveFirstNonEmpty(before.ReleaseID, noneRecorded), archiveFirstNonEmpty(after.ReleaseID, noneRecorded))
	}

	// Settings, pacing and data are found before the scripts, whose digests
	// hold them too.
	explained := map[string]bool{}
	settings := func(scope string, a, b *RuntimeSettingsOverride) {
		for _, path := range changedRuntimeSettings(a, b) {
			explained[scope] = true
			add(rca.ChangeRuntimeSetting, scope, path, "", "")
		}
	}
	settings(run, before.RuntimeSettings, after.RuntimeSettings)
	was, is := groupsByName(before.Groups), groupsByName(after.Groups)
	names := make([]string, 0, len(was)+len(is))
	for _, groups := range []map[string]TestGroup{was, is} {
		for name := range groups {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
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
		settings(name, a.RuntimeSettings, b.RuntimeSettings)
		old, now := beforeKey.Groups[name], afterKey.Groups[name]
		if old.Pacing != now.Pacing {
			explained[name] = true
			if beforeKey.Source != afterKey.Source {
				// One was read from the run's script, the other could not be.
				add(rca.ChangePacing, name, "", rca.ChangeUnrecorded, rca.ChangeUnrecorded)
			} else {
				add(rca.ChangePacing, name, "", "", "")
			}
		}
		data := changedData(a, b)
		if before.Inputs != nil && after.Inputs != nil {
			data = append(data, changedInputs(inputsBefore[name], inputsAfter[name])...)
		}
		slices.SortFunc(data, func(x, y rca.RunChange) int { return strings.Compare(x.Subject, y.Subject) })
		data = slices.CompactFunc(data, func(x, y rca.RunChange) bool { return x.Subject == y.Subject })
		for _, c := range data {
			explained[name] = true
			add(rca.ChangeData, name, c.Subject, c.Before, c.After)
		}
		if script, changed := changedScript(old, now, explained[name] || explained[run]); changed {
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

// changedRuntimeSettings lists the paths of the settings two override rows do
// not apply alike, but for pacing and think time, which are compared as
// pacing. Secrets are masked in an archive, so a new secret is not found.
func changedRuntimeSettings(a, b *RuntimeSettingsOverride) []string {
	if comparisonDigest(workloadRuntimeProjection(a)) == comparisonDigest(workloadRuntimeProjection(b)) {
		return nil
	}
	applied := func(row *RuntimeSettingsOverride) map[string]string {
		out := map[string]string{}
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
			out[path] = comparisonDigest(workloadRuntimeProjection(&alone))
		}
		return out
	}
	before, after := applied(a), applied(b)
	var out []string
	for path, digest := range before {
		if after[path] != digest {
			out = append(out, path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			out = append(out, path)
		}
	}
	if len(out) == 0 {
		return []string{""} // Something differs that no path tells apart.
	}
	slices.Sort(out)
	return out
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
			out = append(out, rca.RunChange{Subject: name, Before: old.PoolName, After: now.PoolName})
		case old.RowsRevision == "" || now.RowsRevision == "":
			out = append(out, rca.RunChange{Subject: name, Before: rca.ChangeUnrecorded, After: rca.ChangeUnrecorded})
		case old.RowsRevision != now.RowsRevision:
			out = append(out, rca.RunChange{Subject: name})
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
			out = append(out, rca.RunChange{Subject: name})
		}
	}
	for name := range after {
		if _, ok := before[name]; !ok {
			out = append(out, rca.RunChange{Subject: name})
		}
	}
	return out
}

// generatorSetup describes the generators that drove a run: how many, their
// version, pool and size. It is empty when they were not recorded.
func generatorSetup(p RunArchiveProvenance) string {
	used := map[string]bool{}
	for _, shard := range p.GeneratorShards {
		if target := strings.TrimSpace(shard.Target); target != "" {
			used[target] = true
		}
	}
	kinds := map[string]int{}
	for _, g := range p.GeneratorInventory {
		if len(used) > 0 && !used[strings.TrimSpace(g.Target)] {
			continue
		}
		kind := "version " + archiveFirstNonEmpty(g.Version, "unknown")
		if pool := archiveFirstNonEmpty(g.PoolName, g.FleetPoolID); pool != "" {
			kind += ", pool " + pool
		}
		if g.CPULimitCores > 0 || g.MemoryLimitBytes > 0 {
			kind += fmt.Sprintf(", %g cores, %g GiB", g.CPULimitCores, float64(g.MemoryLimitBytes>>20)/1024)
		}
		kinds[kind]++
	}
	out := make([]string, 0, len(kinds))
	for kind, n := range kinds {
		out = append(out, fmt.Sprintf("%d with %s", n, kind))
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}
