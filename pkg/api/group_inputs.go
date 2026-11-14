package api

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

type groupParameterOverrideOutcome struct {
	Parameters []dsl.Parameter
	Merged     map[string]dsl.ParameterPatch
	Sources    map[string]map[string]string
	Applied    bool
}

func effectiveGroupName(explicit, scriptName string, index, total int) string {
	name := strings.TrimSpace(explicit)
	if name != "" {
		return name
	}
	name = scriptName
	if total > 1 {
		return fmt.Sprintf("%s (#%d)", scriptName, index+1)
	}
	return name
}

// existingScenarioGroupRef finds the saved scenario group a request group
// continues: same script and trimmed name, else the only group of that
// script (the rule existingGroupRuntime uses, runtime_mask.go:1233).
func existingScenarioGroupRef(scenario *StoredScenario, group CreateGroupEntry) *ScenarioScriptRef {
	if scenario == nil {
		return nil
	}
	groupName := strings.TrimSpace(group.Name)
	for i := range scenario.Scripts {
		if scenario.Scripts[i].ScriptID == group.ScriptID && strings.TrimSpace(scenario.Scripts[i].Name) == groupName {
			return &scenario.Scripts[i]
		}
	}
	var match *ScenarioScriptRef
	count := 0
	for i := range scenario.Scripts {
		if scenario.Scripts[i].ScriptID == group.ScriptID {
			match = &scenario.Scripts[i]
			count++
		}
	}
	if count == 1 {
		return match
	}
	return nil
}

func parameterPatchLayerLabel(layer string) string {
	switch layer {
	case "plan_entry":
		return "plan entry"
	default:
		return layer
	}
}

func matchingPlanEntryParameterPatches(byGroup map[string]map[string]dsl.ParameterPatch, groupName string) map[string]dsl.ParameterPatch {
	if len(byGroup) == 0 {
		return nil
	}
	target := normalizeEffectiveGroupName(groupName)
	for key, patches := range byGroup {
		if normalizeEffectiveGroupName(key) == target {
			return patches
		}
	}
	return nil
}

// applyGroupParameterOverrides applies the scenario, plan-entry and request
// layers of one group to the script's parameters. Any issue is an error.
func applyGroupParameterOverrides(index int, groupName string, group CreateGroupEntry, script *dsl.Script) (groupParameterOverrideOutcome, error) {
	planPatches := matchingPlanEntryParameterPatches(group.planEntryParameterOverrides, groupName)
	if len(group.scenarioParameterOverrides) == 0 && len(planPatches) == 0 && len(group.ParameterOverrides) == 0 {
		if script == nil {
			return groupParameterOverrideOutcome{}, nil
		}
		return groupParameterOverrideOutcome{Parameters: script.Parameters}, nil
	}
	if script == nil {
		return groupParameterOverrideOutcome{}, fmt.Errorf("group[%d]: script is required for parameter overrides", index)
	}
	if scriptRequiresJavaVuserAuthoringApproval(script) {
		return groupParameterOverrideOutcome{}, fmt.Errorf(
			"group[%d]: %q runs an approval-gated Java Vuser script; parameter overrides alter the approved content — change the parameters in the script and re-approve it",
			index, groupName,
		)
	}
	layers := []dsl.ParameterPatchLayer{
		{Name: "scenario", Patches: group.scenarioParameterOverrides},
		{Name: "plan_entry", Patches: planPatches},
		{Name: "run", Patches: group.ParameterOverrides},
	}
	result := dsl.ApplyParameterPatchLayers(script.Parameters, layers)
	if len(result.Issues) > 0 {
		issue := result.Issues[0]
		layerLabel := parameterPatchLayerLabel(issue.Layer)
		if issue.Code == dsl.ParameterPatchUnknownParameter {
			return groupParameterOverrideOutcome{}, fmt.Errorf(
				"group[%d]: %s parameter override %q names a parameter the script no longer has; remove the override or restore the parameter",
				index, layerLabel, issue.Parameter,
			)
		}
		return groupParameterOverrideOutcome{}, fmt.Errorf(
			"group[%d]: %s parameter override: %s",
			index, layerLabel, issue.Message,
		)
	}
	if err := rejectCredentialShapedParameterEditsFrom(script.Parameters, result.Parameters, "parameter overrides"); err != nil {
		return groupParameterOverrideOutcome{}, fmt.Errorf("group[%d]: %w", index, err)
	}
	return groupParameterOverrideOutcome{
		Parameters: result.Parameters,
		Merged:     result.Merged,
		Sources:    result.Sources,
		Applied:    true,
	}, nil
}

func overlayParameterPatch(base, top dsl.ParameterPatch) dsl.ParameterPatch {
	cloned := dsl.CloneParameterPatches(map[string]dsl.ParameterPatch{"b": base, "t": top})
	out := cloned["b"]
	topClone := cloned["t"]
	vOut := reflect.ValueOf(&out).Elem()
	vTop := reflect.ValueOf(topClone)
	t := vTop.Type()
	for i := 0; i < t.NumField(); i++ {
		if !t.Field(i).IsExported() {
			continue
		}
		fv := vTop.Field(i)
		if fv.Kind() == reflect.Ptr && !fv.IsNil() {
			vOut.Field(i).Set(fv)
		}
	}
	return out
}

func mergeInheritedParameterOverrides(inherited, applied map[string]dsl.ParameterPatch) map[string]dsl.ParameterPatch {
	if len(inherited) == 0 && len(applied) == 0 {
		return nil
	}
	merged := dsl.CloneParameterPatches(inherited)
	if merged == nil {
		merged = make(map[string]dsl.ParameterPatch, len(applied))
	}
	for param, patch := range dsl.CloneParameterPatches(applied) {
		if prior, exists := merged[param]; exists {
			merged[param] = overlayParameterPatch(prior, patch)
			continue
		}
		merged[param] = patch
	}
	return merged
}

func mergeInheritedParameterOverrideSources(inherited, applied map[string]map[string]string) map[string]map[string]string {
	if len(inherited) == 0 && len(applied) == 0 {
		return nil
	}
	out := cloneParameterOverrideSources(inherited)
	if out == nil {
		out = make(map[string]map[string]string, len(applied))
	}
	for param, fields := range applied {
		if out[param] == nil {
			out[param] = make(map[string]string, len(fields))
		}
		for field, layer := range fields {
			out[param][field] = layer
		}
	}
	return out
}

func unmatchedPlanEntryParameterOverrideError(byGroup map[string]map[string]dsl.ParameterPatch, testGroups []TestGroup) error {
	if len(byGroup) == 0 {
		return nil
	}
	matched := make(map[string]bool, len(testGroups))
	names := make([]string, 0, len(testGroups))
	for _, group := range testGroups {
		matched[normalizeEffectiveGroupName(group.Name)] = true
		names = append(names, group.Name)
	}
	keys := make([]string, 0, len(byGroup))
	for key := range byGroup {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !matched[normalizeEffectiveGroupName(key)] {
			return fmt.Errorf("execution plan entry parameter_overrides names group %q, which the scenario does not have (groups: %s)", key, strings.Join(names, ", "))
		}
	}
	return nil
}

func introducedValidationIssues(baseline, candidate []string) []string {
	if len(candidate) == 0 {
		return nil
	}
	counts := make(map[string]int, len(baseline))
	for _, issue := range baseline {
		counts[issue]++
	}
	var added []string
	for _, issue := range candidate {
		if counts[issue] > 0 {
			counts[issue]--
			continue
		}
		added = append(added, issue)
	}
	return added
}

func probeDataSourcesWithAliases(base []dsl.DataSource, bindingAliases []string) []dsl.DataSource {
	sources := cloneDataSources(base)
	existing := make(map[string]bool, len(sources))
	for _, src := range sources {
		if norm := strings.ToLower(strings.TrimSpace(src.Name)); norm != "" {
			existing[norm] = true
		}
	}
	for _, rawAlias := range bindingAliases {
		alias := strings.TrimSpace(rawAlias)
		if alias == "" {
			continue
		}
		norm := strings.ToLower(alias)
		if existing[norm] {
			continue
		}
		existing[norm] = true
		sources = append(sources, dsl.DataSource{
			Name:           alias,
			Type:           "csv",
			Strategy:       "sequential",
			FirstRowHeader: true,
		})
	}
	return sources
}

func validatePatchedParametersWithProbe(baseScript *dsl.Script, baselineParams, patchedParams []dsl.Parameter, bindingAliases []string) error {
	sources := probeDataSourcesWithAliases(baseScript.DataSources, bindingAliases)
	baselineProbe := *baseScript
	baselineProbe.Parameters = baselineParams
	baselineProbe.DataSources = sources

	candidateProbe := *baseScript
	candidateProbe.Parameters = patchedParams
	candidateProbe.DataSources = sources

	newIssues := introducedValidationIssues(
		validateStoredExecutionScript(&baselineProbe),
		validateStoredExecutionScript(&candidateProbe),
	)
	if len(newIssues) > 0 {
		return errors.New(newIssues[0])
	}
	return nil
}

// validateGroupParameterOverridesForSave checks one group's own overrides
// against its script. Errors block the save; warnings are returned.
func validateGroupParameterOverridesForSave(index int, groupName string, script *dsl.Script, overrides map[string]dsl.ParameterPatch, bindingAliases []string) (warnings []EffectiveInputsIssue, err error) {
	if len(overrides) == 0 || script == nil {
		return nil, nil
	}
	if scriptRequiresJavaVuserAuthoringApproval(script) {
		return nil, fmt.Errorf(
			"group[%d]: %q runs an approval-gated Java Vuser script; parameter overrides alter the approved content — change the parameters in the script and re-approve it",
			index, groupName,
		)
	}
	patched, issues := dsl.ApplyParameterPatches(script.Parameters, overrides)
	for _, issue := range issues {
		if issue.Code == dsl.ParameterPatchUnknownParameter {
			warnings = append(warnings, EffectiveInputsIssue{
				Severity:  "warning",
				Code:      dsl.ParameterPatchUnknownParameter,
				Group:     groupName,
				Parameter: issue.Parameter,
				Layer:     "scenario",
				Message:   fmt.Sprintf("Override for %q is not applied: the script no longer defines that parameter.", issue.Parameter),
			})
			continue
		}
		return nil, fmt.Errorf("group[%d]: parameter override: %s", index, issue.Message)
	}
	if err := rejectCredentialShapedParameterEditsFrom(script.Parameters, patched, "parameter overrides"); err != nil {
		return nil, fmt.Errorf("group[%d]: %w", index, err)
	}
	if err := validatePatchedParametersWithProbe(script, script.Parameters, patched, bindingAliases); err != nil {
		return nil, fmt.Errorf("group[%d]: parameter override is invalid: %w", index, err)
	}
	return warnings, nil
}

func dataBindingAliases(bindings []storage.ScenarioDataPoolBinding) []string {
	aliases := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		if alias := strings.TrimSpace(binding.Alias); alias != "" {
			aliases = append(aliases, alias)
		}
	}
	return aliases
}

// planEntryParameterOverrideError checks a plan entry's overrides against
// the scenario as saved now. A scenario that does not exist yet is not an
// error (draft plans may name one that is created later).
func (tr *TestRunner) planEntryParameterOverrideError(entry storage.ExecutionPlanEntry) error {
	if tr == nil || len(entry.ParameterOverrides) == 0 {
		return nil
	}
	scenario, ok := tr.GetScenario(entry.ScenarioID)
	if !ok || scenario == nil {
		return nil
	}

	type scenarioGroupEntry struct {
		name   string
		ref    ScenarioScriptRef
		script *dsl.Script
	}
	total := len(scenario.Scripts)
	groupNames := make([]string, 0, total)
	byNormName := make(map[string]scenarioGroupEntry, total)
	for i, ref := range scenario.Scripts {
		scriptName := ref.Name
		var scriptDef *dsl.Script
		if stored, exists := tr.GetScript(ref.ScriptID); exists && stored != nil {
			scriptName = stored.Name
			scriptDef = stored.Script
		}
		name := effectiveGroupName(ref.Name, scriptName, i, total)
		groupNames = append(groupNames, name)
		byNormName[normalizeEffectiveGroupName(name)] = scenarioGroupEntry{
			name:   name,
			ref:    ref,
			script: scriptDef,
		}
	}

	keys := make([]string, 0, len(entry.ParameterOverrides))
	for key := range entry.ParameterOverrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	combinedAliases := slices.Concat(dataBindingAliases(scenario.DataPools), dataBindingAliases(entry.DataPools))

	for _, key := range keys {
		target, exists := byNormName[normalizeEffectiveGroupName(key)]
		if !exists {
			return fmt.Errorf("entry parameter_overrides names group %q, which scenario %q does not have (groups: %s)", key, scenario.Name, strings.Join(groupNames, ", "))
		}
		if target.script == nil {
			return fmt.Errorf("entry parameter_overrides for group %q: script %s not found", target.name, target.ref.ScriptID)
		}
		if scriptRequiresJavaVuserAuthoringApproval(target.script) {
			return fmt.Errorf(
				"entry parameter_overrides for group %q: %q runs an approval-gated Java Vuser script; parameter overrides alter the approved content — change the parameters in the script and re-approve it",
				target.name, target.name,
			)
		}

		scenarioResult := dsl.ApplyParameterPatchLayers(target.script.Parameters, []dsl.ParameterPatchLayer{
			{Name: "scenario", Patches: target.ref.ParameterOverrides},
		})
		combinedResult := dsl.ApplyParameterPatchLayers(target.script.Parameters, []dsl.ParameterPatchLayer{
			{Name: "scenario", Patches: target.ref.ParameterOverrides},
			{Name: "plan_entry", Patches: entry.ParameterOverrides[key]},
		})
		for _, issue := range combinedResult.Issues {
			if issue.Layer == "plan_entry" {
				return fmt.Errorf("entry parameter_overrides for group %q: %s", target.name, issue.Message)
			}
		}
		if err := rejectCredentialShapedParameterEditsFrom(scenarioResult.Parameters, combinedResult.Parameters, "parameter overrides"); err != nil {
			return fmt.Errorf("entry parameter_overrides for group %q: %w", target.name, err)
		}
		if err := validatePatchedParametersWithProbe(target.script, scenarioResult.Parameters, combinedResult.Parameters, combinedAliases); err != nil {
			return fmt.Errorf("entry parameter_overrides for group %q: %w", target.name, err)
		}
	}
	return nil
}
