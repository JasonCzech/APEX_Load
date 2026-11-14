package dsl

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

var dataTemplateReferencePattern = regexp.MustCompile(`\{\{\s*data\.([\w-]+)\.([\w-]+)\s*\}\}`)

// DataAliasReference is one data alias a script reads or changes.
type DataAliasReference struct {
	Alias              string   `json:"alias"`
	Columns            []string `json:"columns,omitempty"`
	ReadsEachIteration bool     `json:"reads_each_iteration,omitempty"`
	UsesTableSteps     bool     `json:"uses_table_steps,omitempty"`
	ParameterColumns   []string `json:"parameter_columns,omitempty"`
}

// ScriptDataReferences lists every alias the script references, sorted by
// alias (case-insensitive). Aliases that differ only in case are merged
// under the first spelling seen.
func ScriptDataReferences(script *Script) []DataAliasReference {
	if script == nil {
		return nil
	}

	byLower := make(map[string]*DataAliasReference)
	seenCols := make(map[string]map[string]bool)
	seenParamCols := make(map[string]map[string]bool)

	ensureEntry := func(rawAlias string) (*DataAliasReference, string) {
		alias := strings.TrimSpace(rawAlias)
		if alias == "" {
			return nil, ""
		}
		lower := strings.ToLower(alias)
		if ref, ok := byLower[lower]; ok {
			return ref, lower
		}
		ref := &DataAliasReference{Alias: alias}
		byLower[lower] = ref
		seenCols[lower] = make(map[string]bool)
		seenParamCols[lower] = make(map[string]bool)
		return ref, lower
	}

	addColumn := func(lower, rawCol string, isParam bool) {
		col := strings.TrimSpace(rawCol)
		if col == "" {
			return
		}
		lowerCol := strings.ToLower(col)
		ref := byLower[lower]
		if !seenCols[lower][lowerCol] {
			seenCols[lower][lowerCol] = true
			ref.Columns = append(ref.Columns, col)
		}
		if isParam && !seenParamCols[lower][lowerCol] {
			seenParamCols[lower][lowerCol] = true
			ref.ParameterColumns = append(ref.ParameterColumns, col)
		}
	}

	// Scan config, lifecycle actions, and parameters without DataSources so
	// inline CSV/DAT row text is never mistaken for template references.
	scanInput := struct {
		Config     ScriptConfig
		Init       []Action
		Actions    []Action
		Teardown   []Action
		Parameters []Parameter
	}{
		Config:     script.Config,
		Init:       script.Init,
		Actions:    script.Actions,
		Teardown:   script.Teardown,
		Parameters: script.Parameters,
	}
	if encoded, err := json.Marshal(scanInput); err == nil {
		for _, match := range dataTemplateReferencePattern.FindAllStringSubmatch(string(encoded), -1) {
			if len(match) != 3 {
				continue
			}
			ref, lower := ensureEntry(match[1])
			if ref == nil {
				continue
			}
			ref.ReadsEachIteration = true
			addColumn(lower, match[2], false)
		}
	}

	if aliases, err := ScriptLiveTableAliases(script); err == nil {
		for _, alias := range aliases {
			if ref, _ := ensureEntry(alias); ref != nil {
				ref.UsesTableSteps = true
			}
		}
	}

	for _, p := range script.Parameters {
		ct := CanonicalParameterType(p.Type)
		if ct != "file" && ct != "list" {
			continue
		}
		ref, lower := ensureEntry(p.DataSource)
		if ref == nil {
			continue
		}
		addColumn(lower, p.Column, true)
	}

	if len(byLower) == 0 {
		return nil
	}
	out := make([]DataAliasReference, 0, len(byLower))
	for _, ref := range byLower {
		out = append(out, *ref)
	}
	sort.Slice(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i].Alias), strings.ToLower(out[j].Alias)
		if li != lj {
			return li < lj
		}
		return out[i].Alias < out[j].Alias
	})
	return out
}
