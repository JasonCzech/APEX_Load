package requestimport

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/jasonczech/apexload/pkg/convert/credentialpolicy"
	"github.com/jasonczech/apexload/pkg/dsl"
)

const (
	maxCredentialDataSourceBytes = 8 << 20
	maxCredentialDataSourceCells = 100_000
)

var parameterTemplatePattern = regexp.MustCompile(`\{\{\s*param\.([a-zA-Z0-9_.-]+)`)

type scriptCredentialDataBinding struct {
	source string
	column string
}

func trustedScriptParameterValues(script *dsl.Script) map[string]struct{} {
	if script == nil || len(script.Parameters) == 0 {
		return nil
	}
	nameCounts := make(map[string]int, len(script.Parameters))
	for _, parameter := range script.Parameters {
		name := strings.ToLower(strings.TrimSpace(parameter.Name))
		if name != "" {
			nameCounts[name]++
		}
	}
	trusted := make(map[string]struct{}, len(nameCounts))
	for name, count := range nameCounts {
		if count == 1 {
			trusted["{{param."+name+"}}"] = struct{}{}
		}
	}
	if len(trusted) == 0 {
		return nil
	}
	return trusted
}

func parseCredentialDataSourceForColumns(
	source dsl.DataSource,
	requiredColumns []string,
) ([]string, [][]string, rune, bool) {
	for _, delimiter := range credentialDataSourceDelimiterCandidates(source) {
		columns, rows, ok := parseCredentialDataSourceWithDelimiter(source, delimiter)
		if !ok {
			continue
		}
		allPresent := true
		for _, column := range requiredColumns {
			if uniqueFoldedColumnIndex(columns, column) < 0 {
				allPresent = false
				break
			}
		}
		if allPresent {
			return columns, rows, delimiter, true
		}
	}
	return nil, nil, 0, false
}

func credentialDataSourceDelimiterCandidates(source dsl.DataSource) []rune {
	candidates := []rune{dsl.ResolveDataSourceDelimiter(source, source.InlineData)}
	if detected := dsl.DetectDataSourceDelimiter(source.InlineData); detected != 0 {
		candidates = append(candidates, detected)
	}
	candidates = append(candidates, ',', '\t', ';', '|')
	unique := candidates[:0]
	for _, candidate := range candidates {
		if candidate == 0 {
			continue
		}
		seen := false
		for _, existing := range unique {
			if existing == candidate {
				seen = true
				break
			}
		}
		if !seen {
			unique = append(unique, candidate)
		}
	}
	return unique
}

// ReconcileProtectedScriptCredentialSources upgrades requirements created by
// an earlier conversion pass before source parameters were attached. It keeps
// stable requirement identities and targets while moving any now-provable
// static source value into the protected requirement. Its public
// parameter/data-source representation is removed only when no authored
// non-credential surface still references it.
//
// Requirement.Value remains protected material. Callers must not serialize or
// log the returned slice.
func ReconcileProtectedScriptCredentialSources(
	script *dsl.Script,
	requirements []credentialpolicy.Requirement,
	sourceProfile string,
	candidateKey string,
) []credentialpolicy.Requirement {
	reconciled := credentialpolicy.CloneRequirements(requirements)
	if script == nil || len(reconciled) == 0 {
		return reconciled
	}
	sourceVariables := literalScriptSourceVariables(script, sourceProfile)
	candidateRequirements := make([]credentialpolicy.Requirement, 0)
	for index := range reconciled {
		requirement := &reconciled[index]
		if !credentialRequirementTargetsCandidate(*requirement, candidateKey) {
			continue
		}
		sourceExpression := requirement.Value
		if strings.TrimSpace(requirement.DeferredSourceExpression) != "" {
			sourceExpression = requirement.DeferredSourceExpression
		}
		materialized, names := credentialpolicy.MaterializeSourceVariables(
			sourceExpression,
			credentialpolicy.Options{SourceVariables: sourceVariables},
		)
		if len(names) > 0 && !credentialpolicy.HasRuntimeTemplate(materialized) {
			requirement.Value = materialized
			requirement.DeferredSourceExpression = ""
			requirement.SourceVariableNames = mergeSourceVariableNames(
				requirement.SourceVariableNames,
				names,
			)
			requirement.SourceValueAvailable = materialized != ""
		} else if requirement.DeferredSourceExpression != "" {
			// Partial materialization is not an executable project-secret value:
			// a second template pass is not guaranteed, and persisting the
			// expression would falsely claim the source credential was present.
			requirement.Value = ""
			requirement.SourceValueAvailable = false
			requirement.SourceVariableNames = mergeSourceVariableNames(
				requirement.SourceVariableNames,
				names,
			)
		}
		candidateRequirements = append(candidateRequirements, *requirement)
	}
	// Locators published for an EARLIER candidate address the two slices the next
	// two calls compact. Capture the layout they were published against before
	// anything moves, so realignment can follow each element to its new position.
	layout := captureScriptCredentialLocatorLayout(script)
	removeConsumedLiteralScriptParameters(script, candidateRequirements)
	realignPreservedScriptCredentialLocators(script, layout)
	// Runs last, so this candidate's own locators are published against the
	// already-compacted slices and need no realignment.
	preserveCredentialSourceVariables(script, candidateRequirements)
	return reconciled
}

// The positional retained-credential locator vocabulary. The producer formats
// these and pkg/engine parses them (importedParameterValuesTargetPrefix and
// friends); TestPublishedCredentialLocatorFieldsAreRuntimeResolvable pins the
// two halves together. Formatting and parsing both go through these constants so
// the publisher and the realignment pass below cannot drift apart.
const (
	scriptParameterValuesLocatorPrefix = "parameters["
	scriptParameterValuesLocatorSuffix = "].values"
	scriptDataSourceLocatorPrefix      = "data_sources["
	scriptDataSourceLocatorSuffix      = "].inline_data"
)

// scriptCredentialLocatorLayout is the identity of every element a positional
// locator can address, in the order the locators index them.
type scriptCredentialLocatorLayout struct {
	parameters  []string
	dataSources []string
}

func captureScriptCredentialLocatorLayout(script *dsl.Script) scriptCredentialLocatorLayout {
	if script == nil {
		return scriptCredentialLocatorLayout{}
	}
	layout := scriptCredentialLocatorLayout{
		parameters:  make([]string, 0, len(script.Parameters)),
		dataSources: make([]string, 0, len(script.DataSources)),
	}
	for _, parameter := range script.Parameters {
		layout.parameters = append(layout.parameters, scriptCredentialLocatorIdentity(parameter.Name))
	}
	for _, source := range script.DataSources {
		layout.dataSources = append(layout.dataSources, scriptCredentialLocatorIdentity(source.Name))
	}
	return layout
}

// scriptCredentialLocatorIdentity keys an element the way the runtime addresses
// it: by name, case-insensitively, exactly as {{param.*}} and a parameter's
// DataSource binding resolve.
func scriptCredentialLocatorIdentity(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// realignPreservedScriptCredentialLocators moves the already-attached positional
// locators onto the positions their elements now occupy.
//
// A locator whose element this pass DELETED is dropped rather than left dangling.
// Deletion here always takes the addressed executable value with it — a consumed
// parameter has its value list blanked before it is dropped, and a data source is
// only dropped once its credential column has been filtered out or the whole
// source removed — so there is nothing left at that address for run-evidence
// redaction to mask. Keeping the stale index instead would either refuse the run
// (fail-closed, index past the end) or register an unrelated element's values.
//
// Anything this pass cannot account for is left verbatim: a locator that was
// already stale before this call, or one in a vocabulary this package does not
// publish, keeps whatever meaning it had. Realignment repairs the drift this
// producer causes; it never invents an address.
func realignPreservedScriptCredentialLocators(
	script *dsl.Script,
	before scriptCredentialLocatorLayout,
) {
	if script == nil || script.Metadata == nil || script.Metadata.Import == nil ||
		script.Metadata.Import.Preserved == nil {
		return
	}
	preserved := script.Metadata.Import.Preserved
	attached := preservedCredentialTargetsFromMetadata(preserved)
	if len(attached) == 0 {
		return
	}
	after := captureScriptCredentialLocatorLayout(script)
	moves := map[string]map[int]int{
		scriptParameterValuesLocatorPrefix: compactedIndexMapping(before.parameters, after.parameters),
		scriptDataSourceLocatorPrefix:      compactedIndexMapping(before.dataSources, after.dataSources),
	}
	sizes := map[string]int{
		scriptParameterValuesLocatorPrefix: len(before.parameters),
		scriptDataSourceLocatorPrefix:      len(before.dataSources),
	}
	realigned := make([]credentialpolicy.TargetRef, 0, len(attached))
	changed := false
	for _, target := range attached {
		prefix, suffix, positional := scriptCredentialLocatorFamily(target.Field)
		if !positional {
			realigned = append(realigned, target)
			continue
		}
		index, ok := scriptPositionalLocatorIndex(target.Field, prefix, suffix)
		if !ok || index >= sizes[prefix] {
			realigned = append(realigned, target)
			continue
		}
		moved, survived := moves[prefix][index]
		if !survived {
			changed = true
			continue
		}
		if moved == index {
			realigned = append(realigned, target)
			continue
		}
		if target.Index == index {
			// Index mirrors the address encoded in Field for these families. Only
			// rewrite it when it actually agrees, so a hand-authored locator that
			// uses Index for something else keeps its own meaning.
			target.Index = moved
		}
		target.Field = fmt.Sprintf(prefix+"%d"+suffix, moved)
		realigned = append(realigned, target)
		changed = true
	}
	if !changed {
		return
	}
	if len(realigned) == 0 {
		delete(preserved, dsl.ImportPreservedCredentialTargetsMetadataKey)
		return
	}
	// Realignment can collapse two locators onto one address; reuse the shared
	// merge so normalization and exact-duplicate removal stay in one place.
	normalized := MergePreservedCredentialTargetsMetadata(nil, realigned)
	value, ok := normalized[dsl.ImportPreservedCredentialTargetsMetadataKey]
	if !ok {
		delete(preserved, dsl.ImportPreservedCredentialTargetsMetadataKey)
		return
	}
	preserved[dsl.ImportPreservedCredentialTargetsMetadataKey] = value
}

func scriptCredentialLocatorFamily(field string) (prefix, suffix string, positional bool) {
	field = strings.ToLower(strings.TrimSpace(field))
	switch {
	case strings.HasPrefix(field, scriptParameterValuesLocatorPrefix) &&
		strings.HasSuffix(field, scriptParameterValuesLocatorSuffix):
		return scriptParameterValuesLocatorPrefix, scriptParameterValuesLocatorSuffix, true
	case strings.HasPrefix(field, scriptDataSourceLocatorPrefix) &&
		strings.HasSuffix(field, scriptDataSourceLocatorSuffix):
		return scriptDataSourceLocatorPrefix, scriptDataSourceLocatorSuffix, true
	default:
		return "", "", false
	}
}

func scriptPositionalLocatorIndex(field, prefix, suffix string) (int, bool) {
	field = strings.ToLower(strings.TrimSpace(field))
	if len(field) < len(prefix)+len(suffix) {
		return 0, false
	}
	index, err := strconv.Atoi(field[len(prefix) : len(field)-len(suffix)])
	if err != nil || index < 0 {
		return 0, false
	}
	return index, true
}

// compactedIndexMapping maps each pre-compaction position to the position the
// same element occupies afterwards. Compaction only deletes elements and never
// reorders or inserts them, so the post-compaction identities are a subsequence
// of the pre-compaction ones and a single in-order walk recovers the mapping
// exactly. A position with no entry names an element this pass deleted.
func compactedIndexMapping(before, after []string) map[int]int {
	if len(before) == 0 || len(after) == 0 {
		return nil
	}
	mapping := make(map[int]int, len(after))
	next := 0
	for index, identity := range before {
		if next >= len(after) {
			break
		}
		if after[next] != identity {
			continue
		}
		mapping[index] = next
		next++
	}
	return mapping
}

func credentialRequirementTargetsCandidate(
	requirement credentialpolicy.Requirement,
	candidateKey string,
) bool {
	candidateKey = strings.TrimSpace(candidateKey)
	if candidateKey == "" {
		return false
	}
	for _, target := range requirement.Targets {
		requestKey := strings.TrimSpace(target.RequestKey)
		if requestKey == candidateKey ||
			strings.HasPrefix(requestKey, candidateKey+":") {
			return true
		}
	}
	return false
}

func collectParameterReferences(value string, set map[string]struct{}) {
	for _, match := range parameterTemplatePattern.FindAllStringSubmatch(value, -1) {
		if len(match) != 2 {
			continue
		}
		if name := strings.TrimSpace(match[1]); name != "" {
			set[name] = struct{}{}
		}
	}
}

func stringSetContainsFold(set map[string]struct{}, value string) bool {
	value = strings.TrimSpace(value)
	for candidate := range set {
		if strings.EqualFold(strings.TrimSpace(candidate), value) {
			return true
		}
	}
	return false
}

func constantDataSourceParameterVariable(
	script *dsl.Script,
	parameter dsl.Parameter,
	sourceProfile string,
) (credentialpolicy.SourceVariable, bool) {
	if len(parameter.Values) > 0 {
		return credentialpolicy.SourceVariable{}, false
	}
	switch dsl.CanonicalParameterType(parameter.Type) {
	case "", "file", "list":
	default:
		return credentialpolicy.SourceVariable{}, false
	}
	sourceName := strings.TrimSpace(parameter.DataSource)
	columnName := strings.TrimSpace(parameter.Column)
	if script == nil || sourceName == "" || columnName == "" {
		return credentialpolicy.SourceVariable{}, false
	}
	sourceIndex := -1
	for index := range script.DataSources {
		if !strings.EqualFold(strings.TrimSpace(script.DataSources[index].Name), sourceName) {
			continue
		}
		if sourceIndex >= 0 {
			// Case-colliding source names are ambiguous at import time.
			return credentialpolicy.SourceVariable{}, false
		}
		sourceIndex = index
	}
	if sourceIndex < 0 {
		return credentialpolicy.SourceVariable{}, false
	}
	columns, rows, _, ok := parseCredentialDataSourceForColumns(
		script.DataSources[sourceIndex],
		[]string{columnName},
	)
	if !ok || len(rows) == 0 {
		return credentialpolicy.SourceVariable{}, false
	}
	columnIndex := uniqueFoldedColumnIndex(columns, columnName)
	if columnIndex < 0 {
		return credentialpolicy.SourceVariable{}, false
	}
	activeRowCount := effectiveCredentialColumnRowCount(script.DataSources[sourceIndex], columns[columnIndex], len(rows))
	rows = rows[:activeRowCount]
	if len(rows) == 0 {
		return credentialpolicy.SourceVariable{}, false
	}
	var value string
	for rowIndex, row := range rows {
		if columnIndex >= len(row) {
			return credentialpolicy.SourceVariable{}, false
		}
		if rowIndex == 0 {
			value = row[columnIndex]
			continue
		}
		if row[columnIndex] != value {
			// One project secret cannot preserve a rotating source credential.
			return credentialpolicy.SourceVariable{}, false
		}
	}
	return credentialpolicy.SourceVariable{
		Value: value,
		Source: credentialpolicy.SourceRef{
			Format: sourceProfile,
			Pointer: fmt.Sprintf(
				"/data_sources/%d/inline_data/%s",
				sourceIndex,
				columnName,
			),
		},
	}, true
}

func parseCredentialDataSource(source dsl.DataSource) ([]string, [][]string, bool) {
	return parseCredentialDataSourceWithDelimiter(
		source,
		dsl.ResolveDataSourceDelimiter(source, source.InlineData),
	)
}

func parseCredentialDataSourceWithDelimiter(
	source dsl.DataSource,
	delimiter rune,
) ([]string, [][]string, bool) {
	if len(source.InlineData) == 0 ||
		len(source.InlineData) > maxCredentialDataSourceBytes {
		return nil, nil, false
	}
	reader := csv.NewReader(strings.NewReader(source.InlineData))
	reader.Comma = delimiter
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = !unicode.IsSpace(delimiter)

	records := make([][]string, 0, 16)
	cellCount := 0
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(record) > maxCredentialDataSourceCells-cellCount {
			return nil, nil, false
		}
		cellCount += len(record)
		records = append(records, record)
	}
	if len(records) == 0 {
		return nil, nil, false
	}
	if source.FirstRowHeader {
		if len(records) < 2 {
			return nil, nil, false
		}
		return records[0], records[1:], true
	}
	if len(source.Columns) == 0 {
		return nil, nil, false
	}
	return append([]string(nil), source.Columns...), records, true
}

func uniqueFoldedColumnIndex(columns []string, name string) int {
	found := -1
	for index, column := range columns {
		if !strings.EqualFold(strings.TrimSpace(column), strings.TrimSpace(name)) {
			continue
		}
		if found >= 0 {
			return -1
		}
		found = index
	}
	return found
}

func parameterUsesCredentialDataBinding(
	parameter dsl.Parameter,
	bindings []scriptCredentialDataBinding,
) bool {
	source := strings.TrimSpace(parameter.DataSource)
	column := strings.TrimSpace(parameter.Column)
	if source == "" {
		return false
	}
	for _, binding := range bindings {
		if !strings.EqualFold(strings.TrimSpace(binding.source), source) {
			continue
		}
		if strings.TrimSpace(binding.column) == "" ||
			strings.EqualFold(strings.TrimSpace(binding.column), column) {
			return true
		}
	}
	return false
}

func removeCredentialDataSourceColumns(
	script *dsl.Script,
	bindings []scriptCredentialDataBinding,
	retainedBindings []scriptCredentialDataBinding,
) {
	if script == nil || len(bindings) == 0 {
		return
	}
	protected := make(map[string]map[string]struct{}, len(bindings))
	for _, binding := range bindings {
		source := strings.ToLower(strings.TrimSpace(binding.source))
		if source == "" {
			continue
		}
		if protected[source] == nil {
			protected[source] = make(map[string]struct{})
		}
		protected[source][strings.ToLower(strings.TrimSpace(binding.column))] = struct{}{}
	}
	if len(protected) == 0 {
		return
	}

	referenced := make(map[string]struct{}, len(script.Parameters))
	for _, parameter := range script.Parameters {
		if source := strings.ToLower(strings.TrimSpace(parameter.DataSource)); source != "" {
			referenced[source] = struct{}{}
		}
	}
	for _, binding := range retainedBindings {
		if source := strings.ToLower(strings.TrimSpace(binding.source)); source != "" {
			referenced[source] = struct{}{}
		}
	}
	unusable := make(map[string]struct{})
	keptSources := script.DataSources[:0]
	for index := range script.DataSources {
		source := script.DataSources[index]
		sourceName := strings.ToLower(strings.TrimSpace(source.Name))
		columns, affected := protected[sourceName]
		if !affected {
			keptSources = append(keptSources, source)
			continue
		}
		if _, stillReferenced := referenced[sourceName]; !stillReferenced {
			// Omitting an unreferenced source is the only way to guarantee its
			// protected raw column cannot leave the conversion boundary.
			continue
		}
		filtered, ok := filterCredentialDataSourceColumns(source, columns)
		if !ok {
			// A source that also supplies a still-executable binding cannot be
			// surgically rewritten when its format is opaque or malformed. Preserve
			// the whole source rather than turning that retained {{data.*}} or
			// {{param.*}} reference into a dangling runtime token.
			if scriptCredentialDataBindingOverlapsAny(
				scriptCredentialDataBinding{source: source.Name},
				retainedBindings,
			) {
				keptSources = append(keptSources, source)
				continue
			}
			// External/opaque or malformed sources cannot be safely rewritten.
			// Remove the source and any parameters that depended on it.
			unusable[sourceName] = struct{}{}
			continue
		}
		keptSources = append(keptSources, filtered)
	}
	script.DataSources = keptSources
	if len(unusable) == 0 {
		return
	}
	keptParameters := script.Parameters[:0]
	for _, parameter := range script.Parameters {
		sourceName := strings.ToLower(strings.TrimSpace(parameter.DataSource))
		if _, remove := unusable[sourceName]; remove {
			for index := range parameter.Values {
				parameter.Values[index] = ""
			}
			continue
		}
		keptParameters = append(keptParameters, parameter)
	}
	script.Parameters = keptParameters
}

func writeCredentialCSVRecord(
	output *bytes.Buffer,
	writer *csv.Writer,
	delimiter rune,
	record []string,
) error {
	if len(record) == 1 && record[0] == "" {
		writer.Flush()
		if err := writer.Error(); err != nil {
			return err
		}
		output.WriteString("\"\"\n")
		return nil
	}
	if unicode.IsSpace(delimiter) {
		hasEmpty := false
		for _, cell := range record {
			if cell == "" {
				hasEmpty = true
				break
			}
		}
		if hasEmpty {
			writer.Flush()
			if err := writer.Error(); err != nil {
				return err
			}
			for i, cell := range record {
				if i > 0 {
					output.WriteRune(delimiter)
				}
				if cell == "" {
					output.WriteString("\"\"")
				} else if strings.ContainsRune(cell, delimiter) || strings.ContainsAny(cell, "\"\r\n\t,") {
					output.WriteByte('"')
					output.WriteString(strings.ReplaceAll(cell, "\"", "\"\""))
					output.WriteByte('"')
				} else {
					output.WriteString(cell)
				}
			}
			output.WriteByte('\n')
			return nil
		}
	}
	return writer.Write(record)
}

func filterCredentialDataSourceColumns(
	source dsl.DataSource,
	protected map[string]struct{},
) (dsl.DataSource, bool) {
	delimiter := dsl.ResolveDataSourceDelimiter(source, source.InlineData)
	columns, dataRows, ok := parseCredentialDataSourceWithDelimiter(source, delimiter)
	if !ok {
		return dsl.DataSource{}, false
	}
	drop := make(map[int]struct{}, len(protected))
	protectAll := false
	if _, protectAll = protected[""]; protectAll {
		for index := range columns {
			drop[index] = struct{}{}
		}
	} else {
		for name := range protected {
			index := uniqueFoldedColumnIndex(columns, name)
			if index < 0 {
				return dsl.DataSource{}, false
			}
			drop[index] = struct{}{}
		}
	}
	if len(drop) == 0 || len(drop) == len(columns) {
		return dsl.DataSource{}, false
	}

	keptWidth := len(columns) - len(drop)
	keptIndices := make([]int, 0, keptWidth)
	keptHeader := make([]string, 0, keptWidth)
	keptColumns := make([]string, 0, keptWidth)
	droppedNames := make([]string, 0, len(drop))
	for index, column := range columns {
		if _, remove := drop[index]; remove {
			if trimmed := strings.TrimSpace(column); trimmed != "" {
				droppedNames = append(droppedNames, trimmed)
			}
		} else {
			keptIndices = append(keptIndices, index)
			keptHeader = append(keptHeader, column)
			keptColumns = append(keptColumns, strings.TrimSpace(column))
		}
	}

	keptColumnLimits := make([]int, keptWidth)
	activeRowLimit := len(dataRows)
	preserveZeroRowTable := false
	if len(source.ColumnRowCounts) > 0 {
		activeRowLimit = 0
		for pos, col := range keptColumns {
			limit := effectiveCredentialColumnRowCount(source, col, len(dataRows))
			keptColumnLimits[pos] = limit
			if limit > activeRowLimit {
				activeRowLimit = limit
			}
		}
		if activeRowLimit == 0 && len(dataRows) > 0 {
			preserveZeroRowTable = true
		}
	}
	activeDataRows := dataRows[:activeRowLimit]

	var output bytes.Buffer
	writer := csv.NewWriter(&output)
	writer.Comma = delimiter
	if source.FirstRowHeader {
		if err := writeCredentialCSVRecord(&output, writer, delimiter, keptHeader); err != nil {
			return dsl.DataSource{}, false
		}
	}
	if preserveZeroRowTable {
		if err := writeCredentialCSVRecord(&output, writer, delimiter, make([]string, keptWidth)); err != nil {
			return dsl.DataSource{}, false
		}
	} else {
		for rowIdx, record := range activeDataRows {
			filtered := make([]string, keptWidth)
			for pos, origIdx := range keptIndices {
				if len(source.ColumnRowCounts) > 0 && rowIdx >= keptColumnLimits[pos] {
					filtered[pos] = ""
				} else if origIdx < len(record) {
					filtered[pos] = record[origIdx]
				}
			}
			if err := writeCredentialCSVRecord(&output, writer, delimiter, filtered); err != nil {
				return dsl.DataSource{}, false
			}
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return dsl.DataSource{}, false
	}
	source.InlineData = output.String()
	if source.FirstRowHeader {
		source.Columns = nil
	} else if len(source.Columns) > 0 {
		filteredColumns := make([]string, 0, max(0, len(source.Columns)-len(drop)))
		for index, column := range source.Columns {
			if _, remove := drop[index]; !remove {
				filteredColumns = append(filteredColumns, column)
			}
		}
		source.Columns = filteredColumns
	}
	if source.InlineData != "" && dsl.ResolveDataSourceDelimiter(source, source.InlineData) != delimiter {
		switch delimiter {
		case '\t':
			source.Delimiter = "tab"
		case ',':
			source.Delimiter = "comma"
		default:
			source.Delimiter = string(delimiter)
		}
	}
	if len(source.ColumnRowCounts) > 0 {
		dataRowCount := len(activeDataRows)
		if preserveZeroRowTable {
			dataRowCount = 1
		}
		keys := make([]string, 0, len(source.ColumnRowCounts))
		for key := range source.ColumnRowCounts {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		filteredCounts := make(map[string]int, len(source.ColumnRowCounts))
		for _, key := range keys {
			trimmed := strings.TrimSpace(key)
			if trimmed == "" {
				continue
			}
			if _, hasExact := source.ColumnRowCounts[trimmed]; hasExact && key != trimmed {
				continue
			}
			if _, exists := filteredCounts[trimmed]; exists {
				continue
			}
			removed := false
			for _, dropped := range droppedNames {
				if strings.EqualFold(trimmed, dropped) {
					removed = true
					break
				}
			}
			if removed {
				continue
			}
			filteredCounts[trimmed] = min(max(0, source.ColumnRowCounts[key]), dataRowCount)
		}
		if preserveZeroRowTable {
			for pos, col := range keptColumns {
				if col != "" {
					filteredCounts[col] = keptColumnLimits[pos]
				}
			}
		}
		allUniform := true
		for _, col := range keptColumns {
			if col == "" {
				continue
			}
			if count, exists := filteredCounts[col]; exists && count != dataRowCount {
				allUniform = false
				break
			}
		}
		if allUniform {
			for _, count := range filteredCounts {
				if count != dataRowCount {
					allUniform = false
					break
				}
			}
		}
		if len(filteredCounts) == 0 || allUniform {
			source.ColumnRowCounts = nil
		} else {
			source.ColumnRowCounts = filteredCounts
		}
	}
	return source, true
}

func effectiveCredentialColumnRowCount(source dsl.DataSource, column string, rowCount int) int {
	trimmed := strings.TrimSpace(column)
	if trimmed == "" || len(source.ColumnRowCounts) == 0 {
		return rowCount
	}
	if count, ok := source.ColumnRowCounts[trimmed]; ok {
		return min(max(0, count), rowCount)
	}
	keys := make([]string, 0, len(source.ColumnRowCounts))
	for key := range source.ColumnRowCounts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.TrimSpace(key) == trimmed {
			return min(max(0, source.ColumnRowCounts[key]), rowCount)
		}
	}
	return rowCount
}
