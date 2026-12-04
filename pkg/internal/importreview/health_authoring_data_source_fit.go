package importreview

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"github.com/jasonczech/apexload/pkg/dsl"
	"io"
	"slices"
	"sort"
	"strings"
	"unicode"
)

type DataSourceFitReport struct {
	Status       string              `json:"status"`
	StatusCounts map[string]int      `json:"status_counts"`
	Items        []DataSourceFitItem `json:"items"`
}

type DataSourceFitItem struct {
	DataSource    string `json:"data_source"`
	Parameter     string `json:"parameter,omitempty"`
	Column        string `json:"column,omitempty"`
	Status        string `json:"status"`
	RequiredRows  int    `json:"required_rows,omitempty"`
	AvailableRows int    `json:"available_rows,omitempty"`
	Summary       string `json:"summary"`
}

type ParsedDataSourceShape struct {
	columns    []string
	columnRows map[string]int
	rows       int
	known      bool
}

func (shape ParsedDataSourceShape) rowsForColumn(column string) int {
	column = strings.TrimSpace(column)
	if column == "" || len(shape.columnRows) == 0 {
		return shape.rows
	}
	if count, ok := shape.columnRows[column]; ok {
		return count
	}
	return shape.rows
}

func BuildDataSourceFitReport(script *dsl.Script) *DataSourceFitReport {
	if script == nil || (len(script.DataSources) == 0 && len(script.Parameters) == 0) {
		return nil
	}

	sources := make(map[string]dsl.DataSource, len(script.DataSources))
	shapes := make(map[string]ParsedDataSourceShape, len(script.DataSources))
	items := make([]DataSourceFitItem, 0)
	for _, source := range script.DataSources {
		name := strings.TrimSpace(source.Name)
		if name == "" {
			items = append(items, DataSourceFitItem{Status: "blocked", Summary: "Data source name is required."})
			continue
		}
		key := strings.ToLower(name)
		sources[key] = source
		shape := ParseDataSourceShape(source)
		shapes[key] = shape
		if source.IsLiveTableLink() {
			// A live table is provisioned when a run starts; only a link whose
			// data pool or project live table is not chosen is known to block.
			status := "ready"
			if (source.ReferencesDataPool() && strings.TrimSpace(source.PoolID) == "") ||
				(source.ReferencesProjectLiveTable() && (source.LiveTable == nil || strings.TrimSpace(source.LiveTable.ProjectTableID) == "")) {
				status = "blocked"
			}
			items = append(items, DataSourceFitItem{
				DataSource: name,
				Status:     status,
				Summary:    "Rows come from a live table; it is provisioned when a run starts.",
			})
			continue
		}
		if source.IsDataPoolLink() {
			// The script does not hold the rows, so their fit is checked where
			// they are read: at test creation and when a replay starts. Only a
			// link with no data pool chosen is known to block here.
			status := "ready"
			if strings.TrimSpace(source.PoolID) == "" {
				status = "blocked"
			}
			items = append(items, DataSourceFitItem{
				DataSource: name,
				Status:     status,
				Summary:    dataPoolLinkFitSummary(source),
			})
			continue
		}
		if !shape.known {
			items = append(items, DataSourceFitItem{
				DataSource: name,
				Status:     "needs_review",
				Summary:    "Row count is not available from inline data; verify the external data file before high-volume execution.",
			})
		}
	}

	for _, param := range script.Parameters {
		if len(param.Values) > 0 {
			continue
		}
		switch dsl.CanonicalParameterType(param.Type) {
		case "", "file", "list":
		default:
			continue
		}
		if strings.TrimSpace(param.DataSource) == "" {
			continue
		}
		items = append(items, EvaluateParameterDataSourceFit(script, param, sources, shapes)...)
	}

	if len(items) == 0 {
		return &DataSourceFitReport{Status: "ready", StatusCounts: map[string]int{"ready": 1}, Items: []DataSourceFitItem{}}
	}
	counts := map[string]int{"ready": 0, "needs_review": 0, "blocked": 0}
	for _, item := range items {
		counts[item.Status]++
	}
	status := "ready"
	if counts["blocked"] > 0 {
		status = "blocked"
	} else if counts["needs_review"] > 0 {
		status = "needs_review"
	}
	return &DataSourceFitReport{Status: status, StatusCounts: counts, Items: items}
}

func EvaluateParameterDataSourceFit(script *dsl.Script, param dsl.Parameter, sources map[string]dsl.DataSource, shapes map[string]ParsedDataSourceShape) []DataSourceFitItem {
	if len(param.Values) > 0 {
		return nil
	}
	switch dsl.CanonicalParameterType(param.Type) {
	case "", "file", "list":
	default:
		return nil
	}
	sourceName := strings.TrimSpace(param.DataSource)
	sourceKey := strings.ToLower(sourceName)
	column := strings.TrimSpace(param.Column)
	items := make([]DataSourceFitItem, 0, 2)
	source, ok := sources[sourceKey]
	if !ok {
		source, ok = sources[sourceName]
	}
	if !ok {
		return []DataSourceFitItem{{
			DataSource: sourceName,
			Parameter:  strings.TrimSpace(param.Name),
			Column:     column,
			Status:     "blocked",
			Summary:    "Referenced data source is not defined on the script.",
		}}
	}

	shape, shapeOK := shapes[sourceKey]
	if !shapeOK {
		shape = shapes[sourceName]
	}
	requiredRows := RequiredRowsForParameter(script, param, source)
	if column == "" {
		return []DataSourceFitItem{{
			DataSource:    sourceName,
			Parameter:     strings.TrimSpace(param.Name),
			Status:        "blocked",
			RequiredRows:  requiredRows,
			AvailableRows: 0,
			Summary:       "Parameter column is required for data-source-backed parameters.",
		}}
	}
	if shape.known && !slices.Contains(shape.columns, column) {
		return []DataSourceFitItem{{
			DataSource:    sourceName,
			Parameter:     strings.TrimSpace(param.Name),
			Column:        column,
			Status:        "blocked",
			RequiredRows:  requiredRows,
			AvailableRows: 0,
			Summary:       "Referenced column is not present in the data source.",
		}}
	}
	if shape.known {
		availableRows := shape.rowsForColumn(column)
		status := "ready"
		summary := "Data source has enough rows for the modeled parameter usage."
		if RequiresUniqueRows(param, source) && availableRows < requiredRows {
			status = "blocked"
			summary = "Unique data usage requires more rows than the data source provides."
		} else if RequiresUniqueRows(param, source) && strings.EqualFold(param.OnExhaustion, "wrap") {
			status = "needs_review"
			summary = "Unique data usage is configured to wrap on exhaustion; verify duplicate reuse is acceptable."
		}
		items = append(items, DataSourceFitItem{
			DataSource:    sourceName,
			Parameter:     strings.TrimSpace(param.Name),
			Column:        column,
			Status:        status,
			RequiredRows:  requiredRows,
			AvailableRows: availableRows,
			Summary:       summary,
		})
	} else {
		summary := "Data source row count is unknown; verify enough rows exist for the load model."
		if source.IsDataPoolLink() {
			summary = dataPoolLinkParameterFitSummary(source)
		} else if source.IsLiveTableLink() {
			summary = "Rows come from a live table; it is provisioned when a run starts."
		}
		items = append(items, DataSourceFitItem{
			DataSource:   sourceName,
			Parameter:    strings.TrimSpace(param.Name),
			Column:       column,
			Status:       "needs_review",
			RequiredRows: requiredRows,
			Summary:      summary,
		})
	}
	return items
}

// dataPoolLinkParameterFitSummary says where a parameter's rows come from
// when its dataset links a data pool: the script does not hold them, so they
// are counted against the load model when a test copies them.
func dataPoolLinkParameterFitSummary(source dsl.DataSource) string {
	if strings.TrimSpace(source.PoolID) == "" {
		return "Reads a dataset that links a data pool that must be chosen again before the script can run."
	}
	if name := strings.TrimSpace(source.PoolName); name != "" {
		return fmt.Sprintf("Rows come from the data pool %q when a test is created; whether there are enough for the load model is checked then.", name)
	}
	return "Rows come from a data pool when a test is created; whether there are enough for the load model is checked then."
}

// dataPoolLinkFitSummary describes a linked data pool, whose rows the script
// does not hold, so neither its row count nor its columns are known here.
func dataPoolLinkFitSummary(source dsl.DataSource) string {
	if strings.TrimSpace(source.PoolID) == "" {
		return "Links a data pool that must be chosen again before the script can run."
	}
	if name := strings.TrimSpace(source.PoolName); name != "" {
		return fmt.Sprintf("Rows come from the data pool %q; their rows and columns are checked when a test is created or a replay starts.", name)
	}
	return "Rows come from a data pool; their rows and columns are checked when a test is created or a replay starts."
}

func ParseDataSourceShape(source dsl.DataSource) ParsedDataSourceShape {
	if source.IsControllerSupplied() ||
		strings.EqualFold(strings.TrimSpace(source.Type), "file") ||
		strings.EqualFold(strings.TrimSpace(source.Encoding), "base64") ||
		strings.TrimSpace(source.InlineData) == "" {
		return ParsedDataSourceShape{columns: TrimStringSlice(source.Columns)}
	}
	if strings.EqualFold(strings.TrimSpace(source.Type), "jsonl") {
		return parseJSONLDataSourceShape(source)
	}
	rawInline := source.InlineData
	reader := csv.NewReader(strings.NewReader(rawInline))
	reader.FieldsPerRecord = -1
	reader.Comma = dsl.ResolveDataSourceDelimiter(source, rawInline)
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = !unicode.IsSpace(reader.Comma)
	records, err := reader.ReadAll()
	if err != nil && err != io.EOF {
		return ParsedDataSourceShape{known: true}
	}
	if len(records) == 0 {
		return ParsedDataSourceShape{known: true}
	}
	columns := append([]string(nil), source.Columns...)
	rowCount := len(records)
	if source.FirstRowHeader {
		columns = TrimStringSlice(records[0])
		rowCount--
	}
	if len(columns) == 0 {
		for index := range records[0] {
			columns = append(columns, fmt.Sprintf("col_%d", index+1))
		}
	} else {
		columns = TrimStringSlice(columns)
	}
	if rowCount < 0 {
		rowCount = 0
	}
	var columnRows map[string]int
	if len(source.ColumnRowCounts) > 0 {
		keys := make([]string, 0, len(source.ColumnRowCounts))
		for key := range source.ColumnRowCounts {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		columnRows = make(map[string]int, len(source.ColumnRowCounts))
		for _, key := range keys {
			trimmed := strings.TrimSpace(key)
			if trimmed == "" {
				continue
			}
			if _, hasExact := source.ColumnRowCounts[trimmed]; hasExact && key != trimmed {
				continue
			}
			if _, exists := columnRows[trimmed]; exists {
				continue
			}
			columnRows[trimmed] = min(max(0, source.ColumnRowCounts[key]), rowCount)
		}
	}
	return ParsedDataSourceShape{columns: columns, columnRows: columnRows, rows: rowCount, known: true}
}

func activeInlineDataSourceColumnValues(source dsl.DataSource, wantCol string) map[string]struct{} {
	trimmedWant := strings.TrimSpace(wantCol)
	if trimmedWant == "" || source.IsControllerSupplied() ||
		strings.EqualFold(strings.TrimSpace(source.Type), "file") ||
		strings.EqualFold(strings.TrimSpace(source.Type), "jsonl") ||
		strings.EqualFold(strings.TrimSpace(source.Encoding), "base64") ||
		strings.TrimSpace(source.InlineData) == "" ||
		len(source.InlineData) > MaxScriptProjectionDataSourceBytes {
		return nil
	}
	reader := csv.NewReader(strings.NewReader(source.InlineData))
	reader.FieldsPerRecord = -1
	reader.Comma = dsl.ResolveDataSourceDelimiter(source, source.InlineData)
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = !unicode.IsSpace(reader.Comma)
	records, err := reader.ReadAll()
	if (err != nil && err != io.EOF) || len(records) == 0 {
		return nil
	}
	shape := ParseDataSourceShape(source)
	colIdx := -1
	for i, col := range shape.columns {
		if strings.TrimSpace(col) == trimmedWant {
			colIdx = i
			break
		}
	}
	if colIdx < 0 {
		for i, col := range shape.columns {
			if strings.EqualFold(strings.TrimSpace(col), trimmedWant) {
				if colIdx >= 0 {
					return nil
				}
				colIdx = i
			}
		}
	}
	if colIdx < 0 {
		return nil
	}
	rows := records
	if source.FirstRowHeader {
		rows = records[1:]
	}
	limit := len(rows)
	resolvedCol := strings.TrimSpace(shape.columns[colIdx])
	if explicit, ok := shape.columnRows[resolvedCol]; ok {
		limit = min(max(0, explicit), len(rows))
	}
	values := make(map[string]struct{})
	for i := 0; i < limit; i++ {
		if colIdx >= len(rows[i]) {
			continue
		}
		if v := strings.TrimSpace(rows[i][colIdx]); v != "" {
			values[v] = struct{}{}
		}
	}
	return values
}

func parseJSONLDataSourceShape(source dsl.DataSource) ParsedDataSourceShape {
	discoveredKeys := make(map[string]struct{})
	rowCount := 0
	for _, rawLine := range strings.Split(source.InlineData, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		var obj map[string]any
		dec := json.NewDecoder(bytes.NewReader([]byte(line)))
		dec.UseNumber()
		if err := dec.Decode(&obj); err != nil || obj == nil {
			return ParsedDataSourceShape{known: true}
		}
		for key := range obj {
			discoveredKeys[key] = struct{}{}
		}
		rowCount++
	}
	var columns []string
	if len(source.Fields) > 0 {
		for col := range source.Fields {
			if trimmed := strings.TrimSpace(col); trimmed != "" {
				columns = append(columns, trimmed)
			}
		}
		sort.Strings(columns)
	} else if len(source.Columns) > 0 {
		for _, col := range source.Columns {
			if trimmed := strings.TrimSpace(col); trimmed != "" {
				columns = append(columns, trimmed)
			}
		}
	} else {
		for key := range discoveredKeys {
			columns = append(columns, key)
		}
		sort.Strings(columns)
	}
	return ParsedDataSourceShape{columns: columns, rows: rowCount, known: true}
}

func AuthoringDataSourceDelimiter(delimiter, sourceType, content string) rune {
	if delimiter == "\t" {
		return '\t'
	}
	switch strings.ToLower(strings.TrimSpace(delimiter)) {
	case "", "auto":
		if detected := DetectInlineDataSourceDelimiter(content); detected != 0 {
			return detected
		}
		if sourceType == "dat" {
			return '\t'
		}
		return ','
	case `\t`, "tab":
		return '\t'
	case "comma":
		return ','
	default:
		return []rune(strings.TrimSpace(delimiter))[0]
	}
}

func DetectInlineDataSourceDelimiter(content string) rune {
	commaScore := ScoreInlineDataSourceDelimiter(content, ',')
	tabScore := ScoreInlineDataSourceDelimiter(content, '\t')
	if tabScore == 0 && commaScore == 0 {
		return 0
	}
	if tabScore > commaScore {
		return '\t'
	}
	return ','
}

func ScoreInlineDataSourceDelimiter(content string, delimiter rune) int {
	score := 0
	for index, line := range strings.Split(content, "\n") {
		if index >= 20 {
			break
		}
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		count := strings.Count(line, string(delimiter))
		if count > 0 {
			score += count + 1
		}
	}
	return score
}

func RequiredRowsForParameter(script *dsl.Script, param dsl.Parameter, source dsl.DataSource) int {
	required := 1
	if script != nil && script.Config.RunLogic.Iterations > required {
		required = script.Config.RunLogic.Iterations
	}
	if script != nil && script.GoalConfig != nil {
		if script.GoalConfig.MaxVUsers != nil && *script.GoalConfig.MaxVUsers > 0 {
			required *= *script.GoalConfig.MaxVUsers
		} else if script.GoalConfig.MinVUsers != nil && *script.GoalConfig.MinVUsers > 0 {
			required *= *script.GoalConfig.MinVUsers
		}
	}
	if !RequiresUniqueRows(param, source) {
		return 1
	}
	if required < 1 {
		return 1
	}
	return required
}

func RequiresUniqueRows(param dsl.Parameter, source dsl.DataSource) bool {
	return strings.EqualFold(param.Selection, "unique") || strings.EqualFold(source.Strategy, "unique") || strings.EqualFold(source.Strategy, "pop")
}

func StringSliceContainsFold(values []string, want string) bool {
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(want)) {
			return true
		}
	}
	return false
}

func TrimStringSlice(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, strings.TrimSpace(value))
	}
	return out
}
