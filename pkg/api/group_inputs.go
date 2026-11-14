package api

import (
	"context"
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

func containsColumnFold(columns []string, target string) bool {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return false
	}
	for _, col := range columns {
		if strings.EqualFold(strings.TrimSpace(col), trimmed) {
			return true
		}
	}
	return false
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
		canonicalType := dsl.CanonicalParameterType(param.Type)
		if canonicalType != "file" && canonicalType != "list" {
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
			return fmt.Errorf(
				"parameter %q reads %q as a %s parameter, but the data binding %q is a live table; bind a read-only data pool or read the table with {{data.%s.<column>}}",
				param.Name, param.DataSource, canonicalType, alias, alias,
			)
		}
		if inShared && len(sharedSource.Columns) > 0 && strings.TrimSpace(param.Column) != "" && !containsColumnFold(sharedSource.Columns, param.Column) {
			return fmt.Errorf(
				"data binding %q has no column %q, which parameter %q reads (columns: %s)",
				alias, param.Column, param.Name, strings.Join(sharedSource.Columns, ", "),
			)
		}
	}
	return nil
}

// boundColumnsForBinding returns the columns a binding supplies when they
// are known without reading rows: a read-only pool's Columns plus Schema
// keys; a run-scoped live table's declared columns (plus the pool's unless
// seed_policy is "empty"; unknown for "original_seed"); a project table's
// configured columns.
func boundColumnsForBinding(poolStore dataPoolPersistence, projectID string, binding storage.ScenarioDataPoolBinding) ([]string, bool) {
	seen := make(map[string]bool)
	var cols []string

	mergePoolCols := func(poolID string) {
		id := strings.TrimSpace(poolID)
		if poolStore == nil || id == "" {
			return
		}
		pool, err := poolStore.GetDataPool(id)
		if err != nil || pool == nil {
			return
		}
		cols = appendUniqueColumns(cols, seen, pool.Columns...)
		if len(pool.Schema) > 0 {
			schemaKeys := make([]string, 0, len(pool.Schema))
			for key := range pool.Schema {
				schemaKeys = append(schemaKeys, key)
			}
			sort.Strings(schemaKeys)
			cols = appendUniqueColumns(cols, seen, schemaKeys...)
		}
	}

	if binding.Scope == "project" {
		if poolStore == nil || strings.TrimSpace(binding.ProjectTableID) == "" {
			return nil, false
		}
		projectStore, ok := poolStore.(storage.ProjectLiveTableStore)
		if !ok {
			return nil, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), projectLiveTableServiceTimeout)
		defer cancel()
		def, err := projectStore.GetProjectLiveTable(ctx, normalizeProjectID(projectID), strings.TrimSpace(binding.ProjectTableID))
		if err != nil || def == nil {
			return nil, false
		}
		cols = appendUniqueColumns(cols, seen, def.Config.Columns...)
		if len(cols) == 0 {
			return nil, false
		}
		return cols, true
	}

	if binding.AccessMode == "live" {
		if binding.LiveOptions != nil {
			cols = appendUniqueColumns(cols, seen, binding.LiveOptions.Columns...)
		}
		switch {
		case liveTableBindingUsesFrozenSeed(binding):
			// Unknown from metadata alone unless declared columns are set on live_options.
		case liveTableBindingHasNoPool(binding):
			// Empty seed never inherits columns from a pool.
		default:
			mergePoolCols(binding.PoolID)
		}
		if len(cols) == 0 {
			return nil, false
		}
		return cols, true
	}

	mergePoolCols(binding.PoolID)
	if len(cols) == 0 {
		return nil, false
	}
	return cols, true
}

// exactDataPoolColumns reads the pool's active rows and returns the union of
// their keys (the columns a run would get). known is false when the pool has
// no active rows or cannot be read.
func exactDataPoolColumns(poolStore dataPoolPersistence, poolID string) ([]string, bool) {
	id := strings.TrimSpace(poolID)
	if poolStore == nil || id == "" {
		return nil, false
	}
	rows, err := poolStore.ListDataPoolRows(id)
	if err != nil {
		return nil, false
	}
	active := activeDataPoolRows(rows)
	if len(active) == 0 {
		return nil, false
	}
	cols, err := dataPoolRowColumns(active)
	if err != nil || len(cols) == 0 {
		return nil, false
	}
	return cols, true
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
	_, replaced, err := replaceBoundScriptDataSources(script.DataSources, bindings, nil)
	if err != nil {
		return nil, err
	}

	replacedByLower := make(map[string]string, len(replaced))
	for _, name := range replaced {
		if lower := strings.ToLower(strings.TrimSpace(name)); lower != "" {
			replacedByLower[lower] = name
		}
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

	type cachedColumns struct {
		cols          []string
		known         bool
		resolvedHints bool
		checkedExact  bool
	}
	cache := make(map[string]*cachedColumns, len(bindingByLower))
	getHintCols := func(lower string, binding storage.ScenarioDataPoolBinding) *cachedColumns {
		entry := cache[lower]
		if entry == nil {
			entry = &cachedColumns{}
			cache[lower] = entry
		}
		if !entry.resolvedHints {
			entry.cols, entry.known = boundColumnsForBinding(poolStore, projectID, binding)
			entry.resolvedHints = true
		}
		return entry
	}
	confirmExactForReadOnly := func(entry *cachedColumns, binding storage.ScenarioDataPoolBinding) {
		if binding.Scope == "project" || binding.AccessMode == "live" || entry.checkedExact {
			return
		}
		entry.checkedExact = true
		if exactCols, exactKnown := exactDataPoolColumns(poolStore, binding.PoolID); exactKnown {
			entry.cols = exactCols
			entry.known = true
		}
	}

	for _, param := range parameters {
		canonicalType := dsl.CanonicalParameterType(param.Type)
		if canonicalType != "file" && canonicalType != "list" {
			continue
		}
		ds := strings.TrimSpace(param.DataSource)
		if ds == "" {
			continue
		}
		lower := strings.ToLower(ds)
		binding, isBound := bindingByLower[lower]
		if !isBound {
			continue
		}
		alias := strings.TrimSpace(binding.Alias)
		if binding.AccessMode == "live" {
			return nil, fmt.Errorf(
				"parameter %q reads %q as a %s parameter, but the data binding %q is a live table; bind a read-only data pool or read the table with {{data.%s.<column>}}",
				param.Name, param.DataSource, canonicalType, alias, alias,
			)
		}
		col := strings.TrimSpace(param.Column)
		if col == "" {
			continue
		}
		entry := getHintCols(lower, binding)
		if !entry.known || !containsColumnFold(entry.cols, col) {
			confirmExactForReadOnly(entry, binding)
		}
		if entry.known && !containsColumnFold(entry.cols, col) {
			return nil, fmt.Errorf(
				"data binding %q has no column %q, which parameter %q reads (columns: %s)",
				alias, param.Column, param.Name, strings.Join(entry.cols, ", "),
			)
		}
	}

	scriptForRefs := *script
	scriptForRefs.Parameters = parameters
	var issues []EffectiveInputsIssue
	for _, ref := range dsl.ScriptDataReferences(&scriptForRefs) {
		if !ref.ReadsEachIteration {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(ref.Alias))
		binding, isBound := bindingByLower[lower]
		if !isBound {
			continue
		}
		alias := strings.TrimSpace(binding.Alias)
		entry := getHintCols(lower, binding)
		if !entry.known {
			confirmExactForReadOnly(entry, binding)
		}
		if !entry.known {
			continue
		}
		for _, column := range ref.Columns {
			if containsColumnFold(entry.cols, column) {
				continue
			}
			confirmExactForReadOnly(entry, binding)
			if containsColumnFold(entry.cols, column) {
				continue
			}
			if replacedSource, isReplaced := replacedByLower[lower]; isReplaced {
				return nil, fmt.Errorf(
					"data binding %q replaces script data source %q but has no column %q, which the script reads as {{data.%s.%s}} (columns: %s)",
					alias, replacedSource, column, ref.Alias, column, strings.Join(entry.cols, ", "),
				)
			}
			issues = append(issues, EffectiveInputsIssue{
				Severity: "warning",
				Code:     "binding_missing_column",
				Group:    groupName,
				Alias:    alias,
				Message:  fmt.Sprintf("%s has no column %q, which the script reads as {{data.%s.%s}}.", alias, column, ref.Alias, column),
			})
		}
	}
	return issues, nil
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
