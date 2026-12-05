package dsl

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// Parameter catalog field kinds.
const (
	ParameterFieldKindEnum          = "enum"
	ParameterFieldKindInt           = "int"
	ParameterFieldKindString        = "string"
	ParameterFieldKindBool          = "bool"
	ParameterFieldKindStringList    = "string_list"
	ParameterFieldKindOptionalInt64 = "optional_int64"
	ParameterFieldKindReference     = "reference"
	// Data source fields only (DataSource.Fields is a map[string]string; DataSource.ColumnRowCounts is a map[string]int).
	ParameterFieldKindStringMap = "string_map"
	ParameterFieldKindIntMap    = "int_map"
	// ParameterFieldKindObject is a nested object (DataSource.LiveTable). Editors
	// render it with a dedicated form rather than a single input.
	ParameterFieldKindObject = "object"
)

// Parameter field groups.
const (
	ParameterGroupIdentity    = "identity"
	ParameterGroupSelection   = "selection"
	ParameterGroupAllocation  = "allocation"
	ParameterGroupGeneration  = "generation"
	ParameterGroupFormat      = "format"
	ParameterGroupSourceOwned = "source_owned"
)

// Data source field groups.
const (
	DataSourceGroupIdentity    = "identity"
	DataSourceGroupContent     = "content"
	DataSourceGroupParsing     = "parsing"
	DataSourceGroupSourceOwned = "source_owned"
)

type ParameterTypeMeta struct {
	Type       string   `json:"type"`
	Label      string   `json:"label"`
	Summary    string   `json:"summary"`
	Aliases    []string `json:"aliases,omitempty"`
	DataBacked bool     `json:"data_backed"`
}

type ParameterFieldMeta struct {
	Name        string   `json:"name"` // JSON field on dsl.Parameter
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Kind        string   `json:"kind"`
	Options     []string `json:"options,omitempty"`
	// TypeOptions narrows the accepted values for one canonical type.
	// A type with no entry accepts Options (or any value when Options is empty).
	TypeOptions map[string][]string `json:"type_options,omitempty"`
	Group       string              `json:"group"`
	Types       []string            `json:"types"`
	Advanced    bool                `json:"advanced"`
	Overridable bool                `json:"overridable"`
}

type DataSourceFieldMeta struct {
	Name        string   `json:"name"` // JSON field on dsl.DataSource
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Kind        string   `json:"kind"`
	Options     []string `json:"options,omitempty"`
	Types       []string `json:"types"` // data source types the field applies to
	Group       string   `json:"group"`
}

type ParameterCatalogDoc struct {
	Types            []ParameterTypeMeta   `json:"types"`
	Fields           []ParameterFieldMeta  `json:"fields"`
	DataSourceFields []DataSourceFieldMeta `json:"data_source_fields"`
}

var (
	parameterTypeNames              = []string{"file", "list", "random_number", "date_time", "timestamp", "counter", "current_iteration", "vuser_id", "host", "time", "uuid", "random_string"}
	parameterUpdateOptions          = []string{"once", "each_iteration", "each_occurrence"}
	parameterSelectionOptions       = []string{"sequential", "random", "unique"}
	parameterOnExhaustionOptions    = []string{"wrap", "empty", "error", "last"}
	parameterScopeOptions           = []string{"vuser", "source_engine"}
	parameterRandomAlgorithmOptions = []string{"java48"}
	parameterFormatDialectOptions   = []string{"loadrunner_strftime", "java_simple_date_format"}
	parameterTimestampFormatOptions = []string{"unix", "unix_ms", "iso8601", "rfc3339", "rfc3339_nano"}
	dataSourceTypeOptions           = []string{"csv", "dat", "jsonl", "file", "data_pool", "live_table"}
	dataSourceStrategyOptions       = []string{"sequential", "random", "unique", "pop"}
	dataSourceEncodingOptions       = []string{"text", "base64"}

	parameterRowTypes     = []string{"file", "list"}
	parameterTimeTypes    = []string{"date_time", "time", "timestamp"}
	parameterNumericTypes = []string{"random_number", "counter", "current_iteration", "vuser_id"}
	parameterCounterTypes = []string{"counter", "current_iteration"}
	dataSourceTabular     = []string{"csv", "dat"}
	// dataSourceContentTypes hold their own data; data_pool and live_table links hold none.
	dataSourceContentTypes = []string{"csv", "dat", "jsonl", "file"}
	dataSourceRowTypes     = []string{"csv", "dat", "jsonl", "data_pool"}
)

var parameterTypeCatalog = []ParameterTypeMeta{
	{Type: "file", Label: "File", Summary: "Reads values from a column of a data source.", DataBacked: true},
	{Type: "list", Label: "List", Summary: "Uses inline values, or a column of a data source.", DataBacked: true},
	{Type: "random_number", Label: "Random number", Summary: "Generates a whole number between the minimum and maximum, inclusive."},
	{Type: "date_time", Label: "Date and time", Summary: "Formats the current date and time with a layout, timezone and offset."},
	{Type: "timestamp", Label: "Timestamp", Summary: "Writes the current time as Unix seconds, Unix milliseconds, or an ISO 8601 / RFC 3339 string."},
	{Type: "counter", Label: "Counter", Summary: "Counts from the start value by the step. A unique counter reserves a block of numbers for each virtual user."},
	{Type: "current_iteration", Label: "Current iteration", Summary: "Counts the virtual user's iterations, starting at 1 unless changed.", Aliases: []string{"currentiterationnumber"}},
	{Type: "vuser_id", Label: "VUser ID", Summary: "The one-based number of the virtual user.", Aliases: []string{"userid", "vuser", "vusernum", "vusernumber"}},
	{Type: "host", Label: "Host", Summary: "The load generator's host name, or the first override value when one is set.", Aliases: []string{"hostname", "loadgenerator", "loadgeneratorname"}},
	{Type: "time", Label: "Time", Summary: "Formats the current time of day with a layout, timezone and offset."},
	{Type: "uuid", Label: "UUID", Summary: "Generates a random UUID each time the parameter refreshes."},
	{Type: "random_string", Label: "Random string", Summary: "Generates a string of the configured length from a character set."},
}

var parameterFieldCatalog = []ParameterFieldMeta{
	// identity
	{Name: "name", Label: "Name", Description: "Parameter name, referenced in the script as {{param.<name>}}.", Kind: ParameterFieldKindString, Group: ParameterGroupIdentity, Types: parameterTypeNames},
	{Name: "type", Label: "Type", Description: "How the parameter gets its value. Set when the parameter is created.", Kind: ParameterFieldKindEnum, Options: parameterTypeNames, Group: ParameterGroupIdentity, Types: parameterTypeNames},

	// selection
	{Name: "update", Label: "Update cadence", Description: "When the value refreshes: once per virtual user, at the start of each iteration (default), or every time the parameter is used.", Kind: ParameterFieldKindEnum, Options: parameterUpdateOptions, Group: ParameterGroupSelection, Types: parameterTypeNames, Overridable: true},
	{Name: "data_source", Label: "Data source", Description: "Data source that supplies the values.", Kind: ParameterFieldKindReference, Group: ParameterGroupSelection, Types: parameterRowTypes, Overridable: true},
	{Name: "column", Label: "Column", Description: "Column of the data source to read.", Kind: ParameterFieldKindReference, Group: ParameterGroupSelection, Types: parameterRowTypes, Overridable: true},
	{Name: "values", Label: "Values", Description: "Inline values, one per line. A host parameter uses the first non-blank value instead of the host name. On a file parameter, inline values replace the data source.", Kind: ParameterFieldKindStringList, Group: ParameterGroupSelection, Types: []string{"file", "list", "host"}, Overridable: true},
	{Name: "selection", Label: "Selection", Description: "How the next value is chosen: in order (default), at random, or unique for each virtual user. A counter supports sequential and unique only.", Kind: ParameterFieldKindEnum, Options: parameterSelectionOptions, TypeOptions: map[string][]string{"counter": {"sequential", "unique"}}, Group: ParameterGroupSelection, Types: []string{"file", "list", "counter"}, Overridable: true},
	{Name: "same_line_as", Label: "Same row as", Description: "Use the row another file or list parameter picked, so related columns stay together. The parameter then follows that row instead of its own selection and update cadence.", Kind: ParameterFieldKindReference, Group: ParameterGroupSelection, Types: parameterRowTypes, Overridable: true},
	{Name: "on_exhaustion", Label: "On exhaustion", Description: "What happens when the values run out: start again (default), keep the last value, return an empty value, or fail the step.", Kind: ParameterFieldKindEnum, Options: parameterOnExhaustionOptions, Group: ParameterGroupSelection, Types: []string{"file", "list", "counter", "current_iteration"}, Overridable: true},

	// allocation
	{Name: "start_row", Label: "Start row", Description: "First data row to use, counting from 1.", Kind: ParameterFieldKindInt, Group: ParameterGroupAllocation, Types: parameterRowTypes, Advanced: true, Overridable: true},
	{Name: "block_size", Label: "Block size", Description: "Rows, or counter numbers, reserved for each virtual user. Unset uses automatic allocation on a unique file or list parameter, or all available rows for sequential or random selection. A unique counter requires a block size.", Kind: ParameterFieldKindInt, Group: ParameterGroupAllocation, Types: []string{"file", "list", "counter"}, Overridable: true},
	{Name: "auto_allocate", Label: "Allocate blocks automatically", Description: "Size each virtual user's unique block from the run's virtual users and iterations. Requires unique selection.", Kind: ParameterFieldKindBool, Group: ParameterGroupAllocation, Types: parameterRowTypes, Overridable: true},
	{Name: "value_for_each_vuser", Label: "One row per virtual user", Description: "Give each virtual user a single fixed row. Ignored when a block size is set.", Kind: ParameterFieldKindBool, Group: ParameterGroupAllocation, Types: parameterRowTypes, Advanced: true, Overridable: true},

	// generation
	{Name: "min", Label: "Minimum", Description: "Lowest number generated, inclusive.", Kind: ParameterFieldKindInt, Group: ParameterGroupGeneration, Types: []string{"random_number"}, Overridable: true},
	{Name: "max", Label: "Maximum", Description: "Highest number generated, inclusive.", Kind: ParameterFieldKindInt, Group: ParameterGroupGeneration, Types: []string{"random_number"}, Overridable: true},
	{Name: "start", Label: "Start", Description: "First value. A current iteration parameter starts at 1 when this is unset.", Kind: ParameterFieldKindInt, Group: ParameterGroupGeneration, Types: parameterCounterTypes, Overridable: true},
	{Name: "end", Label: "End", Description: "Last value before the on-exhaustion rule applies. Unset means no limit. Not allowed on a unique counter.", Kind: ParameterFieldKindInt, Group: ParameterGroupGeneration, Types: parameterCounterTypes, Overridable: true},
	{Name: "step", Label: "Step", Description: "Amount added each time. A counter needs a non-zero step and a unique counter needs 1. A current iteration parameter uses 1 when this is unset.", Kind: ParameterFieldKindInt, Group: ParameterGroupGeneration, Types: parameterCounterTypes, Overridable: true},
	{Name: "length", Label: "Length", Description: "Number of characters to generate.", Kind: ParameterFieldKindInt, Group: ParameterGroupGeneration, Types: []string{"random_string"}, Overridable: true},
	{Name: "charset", Label: "Character set", Description: "Characters to draw from. Letters and digits are used when unset.", Kind: ParameterFieldKindString, Group: ParameterGroupGeneration, Types: []string{"random_string"}, Overridable: true},
	{Name: "seed", Label: "Seed", Description: "Fixed seed so random values repeat from run to run. Unset uses a different seed each run.", Kind: ParameterFieldKindOptionalInt64, Group: ParameterGroupGeneration, Types: []string{"file", "list", "random_number", "random_string"}, Advanced: true, Overridable: true},

	// format
	{Name: "format", Label: "Format", Description: "Output format. Timestamp: a named format. Date and time, Time: a layout in the selected format syntax. UUID: uppercase, or unset for lowercase.", Kind: ParameterFieldKindString, TypeOptions: map[string][]string{"timestamp": parameterTimestampFormatOptions, "uuid": {"uppercase"}}, Group: ParameterGroupFormat, Types: []string{"date_time", "time", "timestamp", "uuid"}, Overridable: true},
	{Name: "format_dialect", Label: "Format syntax", Description: "How the format is read: a Go layout when unset, a LoadRunner strftime pattern, or a Java SimpleDateFormat pattern (Date and time only).", Kind: ParameterFieldKindEnum, Options: parameterFormatDialectOptions, TypeOptions: map[string][]string{"time": {"loadrunner_strftime"}}, Group: ParameterGroupFormat, Types: []string{"date_time", "time"}, Advanced: true, Overridable: true},
	{Name: "timezone", Label: "Timezone", Description: "IANA timezone such as UTC or America/New_York. The load generator's local time is used when unset.", Kind: ParameterFieldKindString, Group: ParameterGroupFormat, Types: parameterTimeTypes, Overridable: true},
	{Name: "offset_seconds", Label: "Offset seconds", Description: "Seconds added to the current time. Negative values go back in time.", Kind: ParameterFieldKindInt, Group: ParameterGroupFormat, Types: parameterTimeTypes, Advanced: true, Overridable: true},
	{Name: "pad_width", Label: "Pad width", Description: "Minimum number of characters. Shorter numbers are padded on the left. Unset means no padding.", Kind: ParameterFieldKindInt, Group: ParameterGroupFormat, Types: parameterNumericTypes, Overridable: true},
	{Name: "pad_char", Label: "Pad character", Description: "Single character used for padding. 0 is used when unset.", Kind: ParameterFieldKindString, Group: ParameterGroupFormat, Types: parameterNumericTypes, Advanced: true, Overridable: true},

	// source_owned (importer-owned; never editable, never overridable)
	{Name: "scope", Label: "Scope", Description: "Set by the importer. Where an imported counter or random number keeps its sequence: for each virtual user, or shared across the source engine.", Kind: ParameterFieldKindEnum, Options: parameterScopeOptions, Group: ParameterGroupSourceOwned, Types: []string{"counter", "random_number"}},
	{Name: "scope_id", Label: "Scope ID", Description: "Set by the importer. Identity of the source element this parameter came from.", Kind: ParameterFieldKindString, Group: ParameterGroupSourceOwned, Types: []string{"counter", "random_number"}},
	{Name: "random_algorithm", Label: "Random algorithm", Description: "Set by the importer. Reproduces the source tool's random number sequence.", Kind: ParameterFieldKindEnum, Options: parameterRandomAlgorithmOptions, Group: ParameterGroupSourceOwned, Types: []string{"random_number"}},
}

var dataSourceFieldCatalog = []DataSourceFieldMeta{
	{Name: "name", Label: "Name", Description: "Name that parameters and {{data.<name>.<column>}} references use. Unique, matched without regard to case.", Kind: ParameterFieldKindString, Types: dataSourceTypeOptions, Group: DataSourceGroupIdentity},
	{Name: "type", Label: "Type", Description: "csv and dat hold delimited rows, jsonl holds one JSON object per line, file is a single asset referenced as {{file.<name>}}, data_pool links a project data pool, and live_table links a live table.", Kind: ParameterFieldKindEnum, Options: dataSourceTypeOptions, Types: dataSourceTypeOptions, Group: DataSourceGroupIdentity},
	{Name: "pool_id", Label: "Data pool", Description: "The project data pool a data_pool dataset reads, or that seeds a live_table. Blank means the link must be chosen again.", Kind: ParameterFieldKindString, Types: []string{"data_pool", "live_table"}, Group: DataSourceGroupContent},
	{Name: "pool_name", Label: "Data pool name", Description: "The data pool's name when the link was last saved. Shown with the link, and kept when the link must be chosen again.", Kind: ParameterFieldKindString, Types: []string{"data_pool", "live_table"}, Group: DataSourceGroupContent},
	{Name: "live_table", Label: "Live table", Description: "For live_table: how the table is provided.", Kind: ParameterFieldKindObject, Types: []string{"live_table"}, Group: DataSourceGroupContent},
	{Name: "inline_data", Label: "Inline data", Description: "The data itself, stored in the script.", Kind: ParameterFieldKindString, Types: dataSourceContentTypes, Group: DataSourceGroupContent},
	{Name: "path", Label: "Path", Description: "File path on the load generator, used when no inline data is stored.", Kind: ParameterFieldKindString, Types: dataSourceContentTypes, Group: DataSourceGroupContent},
	{Name: "storage_ref", Label: "Storage reference", Description: "Reference to a governed asset uploaded to the controller.", Kind: ParameterFieldKindString, Types: dataSourceContentTypes, Group: DataSourceGroupContent},
	{Name: "encoding", Label: "Encoding", Description: "How the inline data of a file source is stored: text (default) or base64.", Kind: ParameterFieldKindEnum, Options: dataSourceEncodingOptions, Types: []string{"file"}, Group: DataSourceGroupContent},
	{Name: "file_name", Label: "File name", Description: "Original file name, sent as the upload file name.", Kind: ParameterFieldKindString, Types: []string{"file"}, Group: DataSourceGroupContent},
	{Name: "content_type", Label: "Content type", Description: "Media type sent with the file.", Kind: ParameterFieldKindString, Types: []string{"file"}, Group: DataSourceGroupContent},
	{Name: "strategy", Label: "Row strategy", Description: "How {{data.*}} references pick the next row: sequential (default), random, unique or pop. File and list parameters use their own selection instead.", Kind: ParameterFieldKindEnum, Options: dataSourceStrategyOptions, Types: dataSourceRowTypes, Group: DataSourceGroupParsing},
	{Name: "delimiter", Label: "Delimiter", Description: "Column separator: auto, comma, tab, or a single character. Unset detects it from the data.", Kind: ParameterFieldKindString, Types: dataSourceTabular, Group: DataSourceGroupParsing},
	{Name: "first_row_header", Label: "First row is a header", Description: "The first row holds the column names. When off, the names come from Columns, or are col_1, col_2 and so on.", Kind: ParameterFieldKindBool, Types: dataSourceTabular, Group: DataSourceGroupParsing},
	{Name: "columns", Label: "Columns", Description: "Column names when the first row is not a header. For jsonl, the columns to expose. For data_pool, the pool's columns when last saved; for live_table, the table's columns.", Kind: ParameterFieldKindStringList, Types: append(slices.Clone(dataSourceRowTypes), "live_table"), Group: DataSourceGroupParsing},
	{Name: "column_row_counts", Label: "Column row counts", Description: "For csv and dat: optional row count for each column when columns in one file have different lengths. File parameters iterate each column up to its count; row-wide {{data.*}} and for_each reads return empty strings past a shorter column's count.", Kind: ParameterFieldKindIntMap, Types: dataSourceTabular, Group: DataSourceGroupParsing},
	{Name: "fields", Label: "Fields", Description: "For jsonl: maps a column name to a JSON path or top-level key.", Kind: ParameterFieldKindStringMap, Types: []string{"jsonl"}, Group: DataSourceGroupParsing},
	{Name: "staged_asset", Label: "Staged asset", Description: "Internal. Set by the controller when it stages data for distributed generators. Never authored.", Kind: ParameterFieldKindString, Types: dataSourceContentTypes, Group: DataSourceGroupSourceOwned},
}

func cloneParameterFieldMeta(meta ParameterFieldMeta) ParameterFieldMeta {
	cloned := meta
	cloned.Options = slices.Clone(meta.Options)
	cloned.Types = slices.Clone(meta.Types)
	if meta.TypeOptions != nil {
		typeOpts := make(map[string][]string, len(meta.TypeOptions))
		for k, v := range meta.TypeOptions {
			typeOpts[k] = slices.Clone(v)
		}
		cloned.TypeOptions = typeOpts
	}
	return cloned
}

// ParameterCatalog returns a copy of the parameter contract: types, the
// fields each type uses, and the data source fields.
func ParameterCatalog() ParameterCatalogDoc {
	types := make([]ParameterTypeMeta, len(parameterTypeCatalog))
	for i, item := range parameterTypeCatalog {
		types[i] = item
		types[i].Aliases = slices.Clone(item.Aliases)
	}
	fields := make([]ParameterFieldMeta, len(parameterFieldCatalog))
	for i, item := range parameterFieldCatalog {
		fields[i] = cloneParameterFieldMeta(item)
	}
	dsFields := make([]DataSourceFieldMeta, len(dataSourceFieldCatalog))
	for i, item := range dataSourceFieldCatalog {
		dsFields[i] = item
		dsFields[i].Options = slices.Clone(item.Options)
		dsFields[i].Types = slices.Clone(item.Types)
	}
	return ParameterCatalogDoc{
		Types:            types,
		Fields:           fields,
		DataSourceFields: dsFields,
	}
}

// ParameterFieldForName returns the catalog entry for a dsl.Parameter JSON field.
func ParameterFieldForName(name string) (ParameterFieldMeta, bool) {
	for _, meta := range parameterFieldCatalog {
		if meta.Name == name {
			return cloneParameterFieldMeta(meta), true
		}
	}
	return ParameterFieldMeta{}, false
}

// ParameterFieldApplies reports whether a canonical or alias parameter type
// uses the named field. Unknown types and unknown fields report false.
func ParameterFieldApplies(paramType, field string) bool {
	meta, ok := ParameterFieldForName(field)
	if !ok {
		return false
	}
	return slices.Contains(meta.Types, CanonicalParameterType(paramType))
}

// DataSourceStrategyOptions returns the accepted strategy values for tabular and JSONL data sources.
func DataSourceStrategyOptions() []string {
	return slices.Clone(dataSourceStrategyOptions)
}

// ParameterFieldIssue reports a field that is set on a parameter whose type
// does not use it. It is advisory: the engine ignores the field.
type ParameterFieldIssue struct {
	Index     int    `json:"index"`     // index in script.parameters
	Parameter string `json:"parameter"` // parameter name
	Type      string `json:"type"`      // canonical type
	Field     string `json:"field"`     // JSON field name
	Message   string `json:"message"`
}

// parameterFieldInertDefaults are values importers and the editor stamp on
// every parameter and that equal the engine default: reporting them is noise.
var parameterFieldInertDefaults = map[string]string{
	"selection":     "sequential",
	"on_exhaustion": "wrap",
	"pad_char":      "0",
}

// ParameterFieldApplicabilityIssues lists every non-zero field set on a
// parameter whose canonical type is outside the field's catalog Types.
// It is NOT part of ValidateScriptIssues: stored imports and editor-created
// scripts carry such fields, and they must keep validating and running.
func ParameterFieldApplicabilityIssues(script *Script) []ParameterFieldIssue {
	if script == nil || len(script.Parameters) == 0 {
		return nil
	}
	var issues []ParameterFieldIssue
	for i, p := range script.Parameters {
		canonical := CanonicalParameterType(p.Type)
		if !slices.Contains(parameterTypeNames, canonical) {
			continue
		}
		v := reflect.ValueOf(p)
		t := v.Type()
		paramName := strings.TrimSpace(p.Name)
		for fi := 0; fi < t.NumField(); fi++ {
			f := t.Field(fi)
			if !f.IsExported() {
				continue
			}
			jsonName, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if jsonName == "" || jsonName == "-" {
				continue
			}
			meta, ok := ParameterFieldForName(jsonName)
			if !ok || slices.Contains(meta.Types, canonical) {
				continue
			}
			fv := v.Field(fi)
			if fv.IsZero() {
				continue
			}
			if fv.Kind() == reflect.Slice && fv.Len() == 0 {
				continue
			}
			if inert, hasInert := parameterFieldInertDefaults[jsonName]; hasInert && fv.Kind() == reflect.String && fv.String() == inert {
				continue
			}
			issues = append(issues, ParameterFieldIssue{
				Index:     i,
				Parameter: paramName,
				Type:      canonical,
				Field:     jsonName,
				Message:   fmt.Sprintf("parameters[%d] %q: %s is not used by %s parameters", i, paramName, jsonName, canonical),
			})
		}
	}
	return issues
}
