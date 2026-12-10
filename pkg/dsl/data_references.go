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
	// ColumnSpellings lists every distinct exact spelling of the columns
	// read, where Columns keeps only the first spelling of each. The engine
	// looks columns up exactly, so a check that must match it uses these.
	ColumnSpellings []string `json:"-"`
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
	seenExact := make(map[string]map[string]bool)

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
		seenExact[lower] = make(map[string]bool)
		return ref, lower
	}

	addColumn := func(lower, rawCol string, isParam bool) {
		col := strings.TrimSpace(rawCol)
		if col == "" {
			return
		}
		lowerCol := strings.ToLower(col)
		ref := byLower[lower]
		if !seenExact[lower][col] {
			seenExact[lower][col] = true
			ref.ColumnSpellings = append(ref.ColumnSpellings, col)
		}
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
		if len(p.Values) > 0 {
			continue
		}
		ct := CanonicalParameterType(p.Type)
		if ct != "" && ct != "file" && ct != "list" {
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

// ScriptForEachSources returns deduplicated data-source names referenced by
// control_loop for_each blocks anywhere in Init, Actions, or Teardown
// (including nested control-flow branches).
func ScriptForEachSources(script *Script) []string {
	if script == nil {
		return nil
	}
	seen := make(map[string]string)
	var walk func(actions []Action)
	walk = func(actions []Action) {
		for _, action := range actions {
			if action.Control == nil {
				continue
			}
			if action.Control.ForEach != nil {
				name := strings.TrimSpace(action.Control.ForEach.Source)
				if name != "" {
					lower := strings.ToLower(name)
					if _, ok := seen[lower]; !ok {
						seen[lower] = name
					}
				}
			}
			for _, branch := range action.Control.ActionBranches() {
				walk(branch.Actions)
			}
		}
	}
	for _, root := range [][]Action{script.Init, script.Actions, script.Teardown} {
		walk(root)
	}
	if len(seen) == 0 {
		return nil
	}
	sources := make([]string, 0, len(seen))
	for _, name := range seen {
		sources = append(sources, name)
	}
	sort.Slice(sources, func(i, j int) bool {
		li, lj := strings.ToLower(sources[i]), strings.ToLower(sources[j])
		if li != lj {
			return li < lj
		}
		return sources[i] < sources[j]
	})
	return sources
}

// ScriptDataPoolLinks returns the script's data_pool sources in script order.
// Each is a copy; callers may change them.
func ScriptDataPoolLinks(script *Script) []DataSource {
	if script == nil {
		return nil
	}
	var links []DataSource
	for _, source := range script.DataSources {
		if source.IsDataPoolLink() {
			source.Columns = append([]string(nil), source.Columns...)
			links = append(links, source)
		}
	}
	return links
}

// ScriptLiveTableLinks returns the script's live_table sources in script
// order. Each is a copy; callers may change them.
func ScriptLiveTableLinks(script *Script) []DataSource {
	if script == nil {
		return nil
	}
	var links []DataSource
	for _, source := range script.DataSources {
		if source.IsLiveTableLink() {
			source.Columns = append([]string(nil), source.Columns...)
			if source.LiveTable != nil {
				link := *source.LiveTable
				source.LiveTable = &link
			}
			links = append(links, source)
		}
	}
	return links
}

// ScriptHasLiveTableLinks reports whether any data source declares a live
// table.
func ScriptHasLiveTableLinks(script *Script) bool {
	if script == nil {
		return false
	}
	for _, source := range script.DataSources {
		if source.IsLiveTableLink() {
			return true
		}
	}
	return false
}

// ScriptReferencesDataPools reports whether any data source names a project
// data pool: a data pool link or a live table seeded from a data pool.
func ScriptReferencesDataPools(script *Script) bool {
	if script == nil {
		return false
	}
	for _, source := range script.DataSources {
		if source.ReferencesDataPool() {
			return true
		}
	}
	return false
}

// ScriptHasDataPoolLinks reports whether any data source links a data pool.
func ScriptHasDataPoolLinks(script *Script) bool {
	if script == nil {
		return false
	}
	for _, source := range script.DataSources {
		if source.IsDataPoolLink() {
			return true
		}
	}
	return false
}
