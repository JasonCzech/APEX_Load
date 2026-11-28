package api

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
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
	if err := rejectProtectedParameterOverrideEdits(script, script.Parameters, result.Parameters, "parameter overrides"); err != nil {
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
		if fv.Kind() == reflect.Pointer && !fv.IsNil() {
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

var validationIssueIndex = regexp.MustCompile(`\[\d+\]`)

// introducedValidationIssues returns the issues of the merged script that
// the unmodified script does not already have. Positional indexes are
// ignored so dropping a replaced data source does not make an old issue
// look new.
func introducedValidationIssues(baseline, candidate []string) []string {
	if len(candidate) == 0 {
		return nil
	}
	counts := make(map[string]int, len(baseline))
	for _, issue := range baseline {
		counts[validationIssueIndex.ReplaceAllString(issue, "[]")]++
	}
	var added []string
	for _, issue := range candidate {
		key := validationIssueIndex.ReplaceAllString(issue, "[]")
		if counts[key] > 0 {
			counts[key]--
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
func collectGroupParameterOverrideIssues(index int, groupName, scriptID string, script *dsl.Script, overrides map[string]dsl.ParameterPatch, bindingAliases []string) ([]EffectiveInputsIssue, error) {
	if len(overrides) == 0 || script == nil {
		return nil, nil
	}
	res, err := evaluateGroupInputs(evaluateGroupInputsSpec{
		GroupIndex:     index,
		GroupName:      groupName,
		ScriptID:       scriptID,
		Script:         script,
		Layers:         []dsl.ParameterPatchLayer{{Name: parameterPatchLayerScenario, Patches: overrides}},
		BindingAliases: bindingAliases,
		CheckBindings:  false,
	})
	if err != nil {
		return nil, fmt.Errorf("group[%d]: parameter override is invalid: %w", index, err)
	}
	issues := make([]EffectiveInputsIssue, 0, len(res.Issues))
	for _, issue := range res.Issues {
		if issue.Severity == effectiveInputsSeverityWarning && issue.Code == dsl.ParameterPatchUnknownParameter {
			issue.Message = fmt.Sprintf("Override for %q is not applied: the script no longer defines that parameter.", issue.Parameter)
		}
		issues = append(issues, issue)
	}
	return issues, nil
}

func validateGroupParameterOverridesForSave(index int, groupName string, script *dsl.Script, overrides map[string]dsl.ParameterPatch, bindingAliases []string) (warnings []EffectiveInputsIssue, err error) {
	issues, err := collectGroupParameterOverrideIssues(index, groupName, "", script, overrides, bindingAliases)
	if err != nil {
		return nil, err
	}
	for _, issue := range issues {
		if issue.Severity == effectiveInputsSeverityWarning {
			warnings = append(warnings, issue)
			continue
		}
		switch issue.Code {
		case effectiveInputsIssueJavaVuser, effectiveInputsIssueCred:
			return nil, fmt.Errorf("group[%d]: %s", index, issue.Message)
		case effectiveInputsIssueInvalid:
			return nil, fmt.Errorf("group[%d]: parameter override is invalid: %s", index, issue.Message)
		default:
			return nil, fmt.Errorf("group[%d]: parameter override: %s", index, issue.Message)
		}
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

// containsColumnExact reports whether columns has target spelled exactly:
// the engine looks a column up exactly, so a column that differs only in
// letter case cannot serve it.
func containsColumnExact(columns []string, target string) bool {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return false
	}
	for _, col := range columns {
		if strings.TrimSpace(col) == trimmed {
			return true
		}
	}
	return false
}

// columnSpelledOtherwise returns the column of columns that equals target
// only without regard to letter case, or "" when none does.
func columnSpelledOtherwise(columns []string, target string) string {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return ""
	}
	for _, col := range columns {
		if col = strings.TrimSpace(col); col != trimmed && strings.EqualFold(col, trimmed) {
			return col
		}
	}
	return ""
}

// boundColumnProblem words a column a data binding's columns cannot serve:
// one the data pool spells in another letter case, or one it lacks.
func boundColumnProblem(alias, column, parameter string, columns []string) string {
	if have := columnSpelledOtherwise(columns, column); have != "" {
		return fmt.Sprintf("parameter %q reads the column %q of data binding %q, but the data pool spells it %q", parameter, column, alias, have)
	}
	return fmt.Sprintf("data binding %q has no column %q, which parameter %q reads (columns: %s)", alias, column, parameter, strings.Join(columns, ", "))
}

func appendUniqueColumns(dst []string, seen map[string]bool, cols ...string) []string {
	for _, raw := range cols {
		col := strings.TrimSpace(raw)
		if col == "" {
			continue
		}
		lower := strings.ToLower(col)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		dst = append(dst, col)
	}
	return dst
}

// replaceBoundScriptDataSources returns the script's data sources without
// those a binding alias (or a shared source name) replaces, and the replaced
// names. Matching is case-insensitive on the trimmed name.
func replaceBoundScriptDataSources(sources []dsl.DataSource, bindings []storage.ScenarioDataPoolBinding, shared []dsl.DataSource) (kept []dsl.DataSource, replaced []string, err error) {
	if len(sources) == 0 {
		return nil, nil, nil
	}
	bound := make(map[string]string, len(bindings)+len(shared))
	for _, binding := range bindings {
		alias := strings.TrimSpace(binding.Alias)
		if alias == "" {
			continue
		}
		lower := strings.ToLower(alias)
		if _, exists := bound[lower]; !exists {
			bound[lower] = alias
		}
	}
	for _, src := range shared {
		name := strings.TrimSpace(src.Name)
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		if _, exists := bound[lower]; !exists {
			bound[lower] = name
		}
	}

	kept = make([]dsl.DataSource, 0, len(sources))
	for _, source := range sources {
		lower := strings.ToLower(strings.TrimSpace(source.Name))
		alias, isBound := bound[lower]
		if !isBound {
			kept = append(kept, cloneDataSources([]dsl.DataSource{source})[0])
			continue
		}
		if strings.EqualFold(strings.TrimSpace(source.Type), "file") {
			return nil, nil, fmt.Errorf(
				"data binding %q cannot replace script data source %q: it is a file data source read with {{file.%s}}; rename the binding alias",
				alias, source.Name, source.Name,
			)
		}
		replaced = append(replaced, source.Name)
	}
	return kept, replaced, nil
}

// replacedDataSourceTypes records the DSL type of each replaced data source,
// by lower-cased name, from the sources before the replacement.
func replacedDataSourceTypes(sources []dsl.DataSource, replaced []string) map[string]string {
	if len(replaced) == 0 {
		return nil
	}
	names := make(map[string]bool, len(replaced))
	for _, name := range replaced {
		names[strings.ToLower(strings.TrimSpace(name))] = true
	}
	types := make(map[string]string, len(replaced))
	for _, source := range sources {
		key := strings.ToLower(strings.TrimSpace(source.Name))
		if _, done := types[key]; names[key] && !done {
			types[key] = strings.ToLower(strings.TrimSpace(source.Type))
		}
	}
	return types
}

// validateBoundParameterColumns rejects file and list parameters that read a
// bound alias the binding cannot serve.
func validateBoundParameterColumns(parameters []dsl.Parameter, bindings []storage.ScenarioDataPoolBinding, shared []dsl.DataSource) error {
	if len(parameters) == 0 || (len(bindings) == 0 && len(shared) == 0) {
		return nil
	}
	bindingByLower := make(map[string]storage.ScenarioDataPoolBinding, len(bindings))
	for _, binding := range bindings {
		if alias := strings.TrimSpace(binding.Alias); alias != "" {
			lower := strings.ToLower(alias)
			if _, exists := bindingByLower[lower]; !exists {
				bindingByLower[lower] = binding
			}
		}
	}
	sharedByLower := make(map[string]dsl.DataSource, len(shared))
	for _, src := range shared {
		if name := strings.TrimSpace(src.Name); name != "" {
			lower := strings.ToLower(name)
			if _, exists := sharedByLower[lower]; !exists {
				sharedByLower[lower] = src
			}
		}
	}

	for _, param := range parameters {
		if len(param.Values) > 0 {
			continue
		}
		canonicalType := dsl.CanonicalParameterType(param.Type)
		if canonicalType != "" && canonicalType != "file" && canonicalType != "list" {
			continue
		}
		ds := strings.TrimSpace(param.DataSource)
		if ds == "" {
			continue
		}
		lower := strings.ToLower(ds)
		binding, isBound := bindingByLower[lower]
		sharedSource, inShared := sharedByLower[lower]
		if !isBound && !inShared {
			continue
		}
		alias := ds
		if isBound && strings.TrimSpace(binding.Alias) != "" {
			alias = strings.TrimSpace(binding.Alias)
		} else if inShared && strings.TrimSpace(sharedSource.Name) != "" {
			alias = strings.TrimSpace(sharedSource.Name)
		}
		if isBound && binding.AccessMode == "live" {
			displayType := canonicalType
			if displayType == "" {
				displayType = "list"
			}
			return fmt.Errorf(
				"parameter %q reads %q as a %s parameter, but the data binding %q is a live table; bind a read-only data pool or read the table with {{data.%s.<column>}}",
				param.Name, param.DataSource, displayType, alias, alias,
			)
		}
		if inShared && len(sharedSource.Columns) > 0 && strings.TrimSpace(param.Column) != "" && !containsColumnExact(sharedSource.Columns, param.Column) {
			return errors.New(boundColumnProblem(alias, param.Column, param.Name, sharedSource.Columns))
		}
	}
	return nil
}

// exactDataPoolColumns reads the pool's active rows and returns the union of
// their keys (the columns a run would get). known is false when the pool has
// no active rows or cannot be read. It pages through the rows without
// keeping them and may stop once every column in wanted (matched without
// regard to letter case) has been seen: the columns returned then list
// what the rows read carry, in the rows' own spelling, which its callers
// match exactly, as the engine reads them. listed are the columns the caller knows the data pool to list; a
// row that carries another keeps the read going (see scanDataPoolColumns,
// whose scan is returned for a cache).
func exactDataPoolColumns(poolStore dataPoolPersistence, poolID string, wanted, listed []string) ([]string, bool, *dataPoolColumnScan) {
	id := strings.TrimSpace(poolID)
	if poolStore == nil || id == "" {
		return nil, false, nil
	}
	scan, err := scanDataPoolColumns(poolStore, id, dataPoolColumnWant{keys: wanted, declared: listed})
	if err != nil || scan.activeRows == 0 {
		return nil, false, nil
	}
	cols := scan.columns()
	if len(cols) == 0 {
		return nil, false, scan
	}
	return cols, true, scan
}

type scenarioBindingCheck struct {
	name      string
	script    *dsl.Script
	overrides map[string]dsl.ParameterPatch
}

func (tr *TestRunner) scenarioBindingChecksLocked(groups []CreateGroupEntry, testGroups []TestGroup) []scenarioBindingCheck {
	checks := make([]scenarioBindingCheck, 0, len(groups))
	for i, grp := range groups {
		var name string
		if i < len(testGroups) {
			name = testGroups[i].Name
		}
		var scriptCopy *dsl.Script
		if stored, ok := tr.scripts[tr.resolveRefKeyLocked(grp.ScriptID)]; ok && stored != nil && stored.Script != nil {
			sc := *stored.Script
			sc.Parameters = cloneScriptParameters(stored.Script.Parameters)
			sc.DataSources = cloneDataSources(stored.Script.DataSources)
			scriptCopy = &sc
			if name == "" {
				name = stored.Name
			}
		}
		checks = append(checks, scenarioBindingCheck{
			name:      name,
			script:    scriptCopy,
			overrides: dsl.CloneParameterPatches(grp.ParameterOverrides),
		})
	}
	return checks
}

// checkScenarioBindingReplacement applies the WS2-08 rules to one group
// without building rows. It returns the first blocking problem as an error
// and non-blocking column gaps as issues.
func checkScenarioBindingReplacement(poolStore dataPoolPersistence, projectID, groupName string, script *dsl.Script, parameters []dsl.Parameter, bindings []storage.ScenarioDataPoolBinding) ([]EffectiveInputsIssue, error) {
	if script == nil || len(bindings) == 0 {
		return nil, nil
	}
	layered := make([]layeredDataBinding, len(bindings))
	for i, binding := range bindings {
		layered[i] = layeredDataBinding{layer: parameterPatchLayerScenario, binding: binding}
	}
	_, allIssues := evaluateBindingDataNeeds(
		poolStore,
		projectID,
		groupName,
		script,
		parameters,
		layered,
		nil,
		nil,
		false,
		false,
		// Only bindings are judged here: a script's own link is checked when a
		// test is created or a replay starts, so it never blocks a save.
		dataPoolLinkMode{skip: true},
	)
	var warnings []EffectiveInputsIssue
	for _, issue := range allIssues {
		if issue.Severity == effectiveInputsSeverityError {
			return nil, errors.New(issue.Message)
		}
		warnings = append(warnings, issue)
	}
	return warnings, nil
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
		res, err := evaluateGroupInputs(evaluateGroupInputsSpec{
			GroupName: target.name,
			ScriptID:  target.ref.ScriptID,
			Script:    target.script,
			Layers: []dsl.ParameterPatchLayer{
				{Name: parameterPatchLayerScenario, Patches: target.ref.ParameterOverrides},
				{Name: parameterPatchLayerPlanEntry, Patches: entry.ParameterOverrides[key]},
			},
			BindingAliases: combinedAliases,
			CheckBindings:  false,
		})
		if err != nil {
			return fmt.Errorf("entry parameter_overrides for group %q: %w", target.name, err)
		}
		for _, issue := range res.Issues {
			if issue.Layer != parameterPatchLayerPlanEntry {
				continue
			}
			if issue.Severity != effectiveInputsSeverityError && issue.Code != dsl.ParameterPatchUnknownParameter {
				continue
			}
			return fmt.Errorf("entry parameter_overrides for group %q: %s", target.name, issue.Message)
		}
	}
	return nil
}

func isLiveDataBinding(b storage.ScenarioDataPoolBinding) bool {
	return strings.EqualFold(strings.TrimSpace(b.AccessMode), "live") ||
		strings.EqualFold(strings.TrimSpace(b.Scope), "project") ||
		strings.TrimSpace(b.ProjectTableID) != ""
}

// validateBoundForEachSources rejects live table bindings for data sources
// iterated by a control_loop for_each block: for_each iterates static rows
// rather than dynamic live-table queues.
func validateBoundForEachSources(script *dsl.Script, bindings []storage.ScenarioDataPoolBinding) error {
	if script == nil || len(bindings) == 0 {
		return nil
	}
	sources := dsl.ScriptForEachSources(script)
	if len(sources) == 0 {
		return nil
	}
	byAlias := make(map[string]storage.ScenarioDataPoolBinding, len(bindings))
	for _, binding := range bindings {
		alias := strings.ToLower(strings.TrimSpace(binding.Alias))
		if alias != "" {
			byAlias[alias] = binding
		}
	}
	for _, src := range sources {
		binding, ok := byAlias[strings.ToLower(strings.TrimSpace(src))]
		if !ok || !isLiveDataBinding(binding) {
			continue
		}
		return fmt.Errorf(
			"for_each loop reads %q as a static data source, but the data binding %q is a live table; bind a read-only data pool or read the table with live_table steps or {{data.%s.<column>}}",
			src, binding.Alias, binding.Alias,
		)
	}
	return nil
}
