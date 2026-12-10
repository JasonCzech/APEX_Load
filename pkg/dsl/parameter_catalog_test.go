package dsl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// parameterJSONFields maps each exported JSON field of a struct type to its Go reflect.Type.
func parameterJSONFields(t *testing.T, typ reflect.Type) map[string]reflect.Type {
	t.Helper()
	fields := make(map[string]reflect.Type, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		fields[name] = f.Type
	}
	return fields
}

func TestParameterCatalogReflectionCoverageAndInvariants(t *testing.T) {
	catalog := ParameterCatalog()

	validKinds := map[string]bool{
		ParameterFieldKindEnum:          true,
		ParameterFieldKindInt:           true,
		ParameterFieldKindString:        true,
		ParameterFieldKindBool:          true,
		ParameterFieldKindStringList:    true,
		ParameterFieldKindOptionalInt64: true,
		ParameterFieldKindReference:     true,
	}
	validGroups := map[string]bool{
		ParameterGroupIdentity:    true,
		ParameterGroupSelection:   true,
		ParameterGroupAllocation:  true,
		ParameterGroupGeneration:  true,
		ParameterGroupFormat:      true,
		ParameterGroupSourceOwned: true,
	}

	fields := parameterJSONFields(t, reflect.TypeOf(Parameter{}))
	if len(fields) != 30 {
		t.Errorf("len(parameterJSONFields(Parameter)) = %d, want 30", len(fields))
	}

	seen := make(map[string]bool, len(catalog.Fields))
	nonOverridable := make(map[string]bool)
	sourceOwned := make(map[string]bool)

	for _, entry := range catalog.Fields {
		if entry.Name == "" || seen[entry.Name] {
			t.Fatalf("duplicate or empty catalog field name %q", entry.Name)
		}
		seen[entry.Name] = true
		goType, exists := fields[entry.Name]
		if !exists {
			t.Errorf("catalog field %q does not exist on dsl.Parameter", entry.Name)
			continue
		}
		if entry.Label == "" || entry.Description == "" {
			t.Errorf("field %q missing label or description", entry.Name)
		}
		if !isSentenceCaseConfigLabel(entry.Label) {
			t.Errorf("field %q label %q is not sentence case", entry.Name, entry.Label)
		}
		if !validKinds[entry.Kind] {
			t.Errorf("field %q has invalid kind %q", entry.Name, entry.Kind)
		}
		if !validGroups[entry.Group] {
			t.Errorf("field %q has invalid group %q", entry.Name, entry.Group)
		}
		if len(entry.Types) == 0 {
			t.Errorf("field %q has empty Types", entry.Name)
		}
		for _, typ := range entry.Types {
			if !slices.Contains(parameterTypeNames, typ) {
				t.Errorf("field %q lists unknown type %q", entry.Name, typ)
			}
		}
		for typeKey, opts := range entry.TypeOptions {
			if !slices.Contains(entry.Types, typeKey) {
				t.Errorf("field %q type_options key %q not in Types %v", entry.Name, typeKey, entry.Types)
			}
			if len(entry.Options) > 0 {
				for _, opt := range opts {
					if !slices.Contains(entry.Options, opt) {
						t.Errorf("field %q type_options[%q] includes %q outside Options %v", entry.Name, typeKey, opt, entry.Options)
					}
				}
			}
		}

		// Go type matches catalog kind.
		switch {
		case goType.Kind() == reflect.String:
			if entry.Kind != ParameterFieldKindString && entry.Kind != ParameterFieldKindEnum && entry.Kind != ParameterFieldKindReference {
				t.Errorf("string field %q has kind %q", entry.Name, entry.Kind)
			}
		case goType.Kind() == reflect.Int:
			if entry.Kind != ParameterFieldKindInt {
				t.Errorf("int field %q has kind %q", entry.Name, entry.Kind)
			}
		case goType.Kind() == reflect.Bool:
			if entry.Kind != ParameterFieldKindBool {
				t.Errorf("bool field %q has kind %q", entry.Name, entry.Kind)
			}
		case goType.Kind() == reflect.Slice && goType.Elem().Kind() == reflect.String:
			if entry.Kind != ParameterFieldKindStringList {
				t.Errorf("[]string field %q has kind %q", entry.Name, entry.Kind)
			}
		case goType.Kind() == reflect.Pointer && goType.Elem().Kind() == reflect.Int64:
			if entry.Kind != ParameterFieldKindOptionalInt64 {
				t.Errorf("*int64 field %q has kind %q", entry.Name, entry.Kind)
			}
		default:
			t.Errorf("unexpected Go type %s on Parameter.%s", goType, entry.Name)
		}

		if entry.Kind == ParameterFieldKindEnum && len(entry.Options) == 0 {
			t.Errorf("enum field %q has empty Options", entry.Name)
		}
		if entry.Kind != ParameterFieldKindEnum && len(entry.Options) > 0 {
			t.Errorf("non-enum field %q has non-empty Options %v", entry.Name, entry.Options)
		}

		if !entry.Overridable {
			nonOverridable[entry.Name] = true
		}
		if entry.Group == ParameterGroupSourceOwned {
			sourceOwned[entry.Name] = true
		}
	}

	for name := range fields {
		if !seen[name] {
			t.Errorf("dsl.Parameter field %q is missing from parameterFieldCatalog", name)
		}
	}

	wantNonOverridable := map[string]bool{
		"name": true, "type": true, "scope": true, "scope_id": true, "random_algorithm": true,
	}
	if !reflect.DeepEqual(nonOverridable, wantNonOverridable) {
		t.Errorf("non-overridable fields = %v, want %v", nonOverridable, wantNonOverridable)
	}
	wantSourceOwned := map[string]bool{"scope": true, "scope_id": true, "random_algorithm": true}
	if !reflect.DeepEqual(sourceOwned, wantSourceOwned) {
		t.Errorf("source_owned fields = %v, want %v", sourceOwned, wantSourceOwned)
	}

	// DataSource reflection coverage
	dsFields := parameterJSONFields(t, reflect.TypeOf(DataSource{}))
	if len(dsFields) != 18 {
		t.Errorf("len(parameterJSONFields(DataSource)) = %d, want 18", len(dsFields))
	}
	validDSKinds := map[string]bool{
		ParameterFieldKindString:     true,
		ParameterFieldKindEnum:       true,
		ParameterFieldKindBool:       true,
		ParameterFieldKindStringList: true,
		ParameterFieldKindStringMap:  true,
		ParameterFieldKindIntMap:     true,
		ParameterFieldKindObject:     true,
	}
	validDSGroups := map[string]bool{
		DataSourceGroupIdentity:    true,
		DataSourceGroupContent:     true,
		DataSourceGroupParsing:     true,
		DataSourceGroupSourceOwned: true,
	}
	dsSeen := make(map[string]bool, len(catalog.DataSourceFields))
	dsSourceOwned := make(map[string]bool)
	for _, entry := range catalog.DataSourceFields {
		if entry.Name == "" || dsSeen[entry.Name] {
			t.Fatalf("duplicate or empty data source field name %q", entry.Name)
		}
		dsSeen[entry.Name] = true
		goType, exists := dsFields[entry.Name]
		if !exists {
			t.Errorf("catalog data source field %q does not exist on dsl.DataSource", entry.Name)
			continue
		}
		if entry.Label == "" || entry.Description == "" {
			t.Errorf("data source field %q missing label or description", entry.Name)
		}
		if !isSentenceCaseConfigLabel(entry.Label) {
			t.Errorf("data source field %q label %q is not sentence case", entry.Name, entry.Label)
		}
		if !validDSKinds[entry.Kind] {
			t.Errorf("data source field %q has invalid kind %q", entry.Name, entry.Kind)
		}
		if !validDSGroups[entry.Group] {
			t.Errorf("data source field %q has invalid group %q", entry.Name, entry.Group)
		}
		if len(entry.Types) == 0 {
			t.Errorf("data source field %q has empty Types", entry.Name)
		}
		for _, typ := range entry.Types {
			if !slices.Contains(dataSourceTypeOptions, typ) {
				t.Errorf("data source field %q lists unknown type %q", entry.Name, typ)
			}
		}
		switch {
		case goType.Kind() == reflect.String:
			if entry.Kind != ParameterFieldKindString && entry.Kind != ParameterFieldKindEnum {
				t.Errorf("string data source field %q has kind %q", entry.Name, entry.Kind)
			}
		case goType.Kind() == reflect.Bool:
			if entry.Kind != ParameterFieldKindBool {
				t.Errorf("bool data source field %q has kind %q", entry.Name, entry.Kind)
			}
		case goType.Kind() == reflect.Slice && goType.Elem().Kind() == reflect.String:
			if entry.Kind != ParameterFieldKindStringList {
				t.Errorf("[]string data source field %q has kind %q", entry.Name, entry.Kind)
			}
		case goType.Kind() == reflect.Map && goType.Key().Kind() == reflect.String && goType.Elem().Kind() == reflect.String:
			if entry.Kind != ParameterFieldKindStringMap {
				t.Errorf("map[string]string data source field %q has kind %q", entry.Name, entry.Kind)
			}
		case goType.Kind() == reflect.Map && goType.Key().Kind() == reflect.String && goType.Elem().Kind() == reflect.Int:
			if entry.Kind != ParameterFieldKindIntMap {
				t.Errorf("map[string]int data source field %q has kind %q", entry.Name, entry.Kind)
			}
		case goType.Kind() == reflect.Pointer && goType.Elem().Kind() == reflect.Struct:
			if entry.Kind != ParameterFieldKindObject {
				t.Errorf("pointer-to-struct data source field %q has kind %q", entry.Name, entry.Kind)
			}
		default:
			t.Errorf("unexpected Go type %s on DataSource.%s", goType, entry.Name)
		}
		if entry.Kind == ParameterFieldKindEnum && len(entry.Options) == 0 {
			t.Errorf("enum data source field %q has empty Options", entry.Name)
		}
		if entry.Kind != ParameterFieldKindEnum && len(entry.Options) > 0 {
			t.Errorf("non-enum data source field %q has Options %v", entry.Name, entry.Options)
		}
		if entry.Group == DataSourceGroupSourceOwned {
			dsSourceOwned[entry.Name] = true
		}
	}
	for name := range dsFields {
		if !dsSeen[name] {
			t.Errorf("dsl.DataSource field %q is missing from dataSourceFieldCatalog", name)
		}
	}
	if !reflect.DeepEqual(dsSourceOwned, map[string]bool{"staged_asset": true}) {
		t.Errorf("data source source_owned = %v, want staged_asset only", dsSourceOwned)
	}
}

func TestParameterCatalogTypesMatchCanonicalParameterType(t *testing.T) {
	catalog := ParameterCatalog()
	if len(catalog.Types) != 12 {
		t.Fatalf("len(catalog.Types) = %d, want 12", len(catalog.Types))
	}

	seen := make(map[string]bool, len(catalog.Types))
	knownSpellings := make(map[string]string)
	dataBacked := make(map[string]bool)

	for _, meta := range catalog.Types {
		if meta.Type == "" || seen[meta.Type] {
			t.Fatalf("duplicate or empty parameter type %q", meta.Type)
		}
		seen[meta.Type] = true
		if !slices.Contains(parameterTypeNames, meta.Type) {
			t.Errorf("type %q not in parameterTypeNames", meta.Type)
		}
		if meta.Label == "" || meta.Summary == "" {
			t.Errorf("type %q missing label or summary", meta.Type)
		}
		if !isSentenceCaseConfigLabel(meta.Label) {
			t.Errorf("type %q label %q is not sentence case", meta.Type, meta.Label)
		}
		if meta.DataBacked {
			dataBacked[meta.Type] = true
		}
		if got := CanonicalParameterType(meta.Type); got != meta.Type {
			t.Errorf("CanonicalParameterType(%q) = %q, want %q", meta.Type, got, meta.Type)
		}
		knownSpellings[strings.ReplaceAll(meta.Type, "_", "")] = meta.Type
		for _, alias := range meta.Aliases {
			if got := CanonicalParameterType(alias); got != meta.Type {
				t.Errorf("CanonicalParameterType(%q) = %q, want %q", alias, got, meta.Type)
			}
			knownSpellings[alias] = meta.Type
		}
	}

	if !reflect.DeepEqual(dataBacked, map[string]bool{"file": true, "list": true}) {
		t.Errorf("dataBacked = %v, want file and list", dataBacked)
	}

	raw, err := os.ReadFile("parameters.go")
	if err != nil {
		t.Fatalf("read parameters.go: %v", err)
	}
	reLiteral := regexp.MustCompile(`"([a-z0-9]+)"`)
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "case ") {
			continue
		}
		for _, match := range reLiteral.FindAllStringSubmatch(trimmed, -1) {
			lit := match[1]
			if _, ok := knownSpellings[lit]; !ok {
				t.Errorf("CanonicalParameterType switch case spelling %q is not in parameterTypeCatalog", lit)
			}
		}
	}
}

func TestParameterFieldApplies(t *testing.T) {
	tests := []struct {
		paramType string
		field     string
		want      bool
	}{
		{"random_number", "min", true},
		{"RandomNumber", "min", true},
		{"uuid", "seed", false},
		{"counter", "seed", false},
		{"counter", "block_size", true},
		{"vuser_id", "pad_width", true},
		{"current_iteration", "end", true},
		{"file", "values", true},
		{"host", "values", true},
		{"timestamp", "format_dialect", false},
		{"nope", "min", false},
		{"list", "nope", false},
	}
	for _, tc := range tests {
		if got := ParameterFieldApplies(tc.paramType, tc.field); got != tc.want {
			t.Errorf("ParameterFieldApplies(%q, %q) = %v, want %v", tc.paramType, tc.field, got, tc.want)
		}
	}
}

func TestParameterCatalogReturnsCopies(t *testing.T) {
	first := ParameterCatalog()
	first.Fields[0].Types[0] = "mutated"
	for i := range first.Fields {
		if first.Fields[i].Name == "selection" {
			first.Fields[i].TypeOptions["counter"][0] = "mutated"
		}
	}
	second := ParameterCatalog()
	if second.Fields[0].Types[0] == "mutated" {
		t.Fatal("mutating ParameterCatalog().Fields[0].Types affected subsequent call")
	}
	for i := range second.Fields {
		if second.Fields[i].Name == "selection" && second.Fields[i].TypeOptions["counter"][0] == "mutated" {
			t.Fatal("mutating ParameterCatalog().Fields[selection].TypeOptions affected subsequent call")
		}
	}
}

func TestParameterCatalogGolden(t *testing.T) {
	encoded, err := json.MarshalIndent(ParameterCatalog(), "", "  ")
	if err != nil {
		t.Fatalf("marshal catalog: %v", err)
	}
	encoded = append(encoded, '\n')
	goldenPath := filepath.Join("testdata", "parameter_catalog.golden.json")
	if os.Getenv("UPDATE_PARAMETER_CATALOG_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
			t.Fatalf("mkdir testdata: %v", err)
		}
		if err := os.WriteFile(goldenPath, encoded, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		return
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("parameter catalog golden is stale; run UPDATE_PARAMETER_CATALOG_GOLDEN=1 go test ./pkg/dsl/ -run TestParameterCatalogGolden and update dashboard/src/components/dslParameterCatalogFallback.ts (%v)", err)
	}
	if string(encoded) != string(want) {
		t.Fatalf("parameter catalog golden is stale; run UPDATE_PARAMETER_CATALOG_GOLDEN=1 go test ./pkg/dsl/ -run TestParameterCatalogGolden and update dashboard/src/components/dslParameterCatalogFallback.ts")
	}
}

func TestParameterValidatorsAcceptExactlyCatalogOptions(t *testing.T) {
	issuesFor := func(p Parameter) []string {
		cfg := DefaultScriptConfig()
		cfg.BaseURL = "https://example.test"
		script := &Script{
			Name:     "p",
			Version:  "1",
			Protocol: "http",
			Config:   cfg,
			DataSources: []DataSource{
				{Name: "users", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true},
			},
			Parameters: []Parameter{p},
			Actions:    []Action{{Name: "a", Type: "request", Method: "GET", Target: "https://example.test/"}},
		}
		return ValidateScriptIssues(script)
	}
	containsField := func(issues []string, substr string) bool {
		for _, issue := range issues {
			if strings.Contains(issue, substr) {
				return true
			}
		}
		return false
	}

	for _, opt := range parameterUpdateOptions {
		if issues := issuesFor(Parameter{Name: "p", Type: "list", Values: []string{"a"}, Update: opt}); containsField(issues, "update") {
			t.Errorf("valid update %q rejected: %v", opt, issues)
		}
	}
	if issues := issuesFor(Parameter{Name: "p", Type: "list", Values: []string{"a"}, Update: "not_an_option"}); !containsField(issues, "update") {
		t.Errorf("invalid update accepted: %v", issues)
	}

	for _, opt := range parameterSelectionOptions {
		if issues := issuesFor(Parameter{Name: "p", Type: "list", Values: []string{"a"}, Selection: opt}); containsField(issues, "selection") {
			t.Errorf("valid selection %q rejected: %v", opt, issues)
		}
	}
	if issues := issuesFor(Parameter{Name: "p", Type: "list", Values: []string{"a"}, Selection: "not_an_option"}); !containsField(issues, "selection") {
		t.Errorf("invalid selection accepted: %v", issues)
	}

	for _, opt := range parameterOnExhaustionOptions {
		if issues := issuesFor(Parameter{Name: "p", Type: "list", Values: []string{"a"}, OnExhaustion: opt}); containsField(issues, "on_exhaustion") {
			t.Errorf("valid on_exhaustion %q rejected: %v", opt, issues)
		}
	}
	if issues := issuesFor(Parameter{Name: "p", Type: "list", Values: []string{"a"}, OnExhaustion: "not_an_option"}); !containsField(issues, "on_exhaustion") {
		t.Errorf("invalid on_exhaustion accepted: %v", issues)
	}

	for _, opt := range parameterTimestampFormatOptions {
		if issues := issuesFor(Parameter{Name: "p", Type: "timestamp", Format: opt}); containsField(issues, "format") {
			t.Errorf("valid timestamp format %q rejected: %v", opt, issues)
		}
	}
	if issues := issuesFor(Parameter{Name: "p", Type: "timestamp", Format: "not_an_option"}); !containsField(issues, "format") {
		t.Errorf("invalid timestamp format accepted: %v", issues)
	}

	minimalBody := map[string]Parameter{
		"file":          {Name: "p", Type: "file", DataSource: "users", Column: "id"},
		"list":          {Name: "p", Type: "list", Values: []string{"a"}},
		"counter":       {Name: "p", Type: "counter", Step: 1},
		"random_string": {Name: "p", Type: "random_string", Length: 8},
	}
	for _, typ := range parameterTypeNames {
		p, ok := minimalBody[typ]
		if !ok {
			p = Parameter{Name: "p", Type: typ}
		}
		if issues := issuesFor(p); containsField(issues, "unsupported type") {
			t.Errorf("valid type %q reported unsupported: %v", typ, issues)
		}
	}
	if issues := issuesFor(Parameter{Name: "p", Type: "nope"}); !containsField(issues, "unsupported type") {
		t.Errorf("invalid type nope not rejected: %v", issues)
	}
}

func TestParameterFieldApplicabilityIssues(t *testing.T) {
	ptr := func(v int64) *int64 { return &v }

	if got := ParameterFieldApplicabilityIssues(nil); len(got) != 0 {
		t.Fatalf("nil script issues = %v, want none", got)
	}

	cases := []struct {
		name      string
		param     Parameter
		wantLen   int
		wantField string
		wantType  string
		wantMsg   string
	}{
		{
			name:    "inert defaults ignored",
			param:   Parameter{Name: "n", Type: "random_number", Selection: "sequential", OnExhaustion: "wrap", PadChar: "0"},
			wantLen: 0,
		},
		{
			name:      "non-default inapplicable string",
			param:     Parameter{Name: "n", Type: "random_number", Selection: "random"},
			wantLen:   1,
			wantField: "selection",
			wantType:  "random_number",
		},
		{
			name:      "uuid seed pointer",
			param:     Parameter{Name: "id", Type: "uuid", Seed: ptr(7)},
			wantLen:   1,
			wantField: "seed",
			wantType:  "uuid",
			wantMsg:   `parameters[0] "id": seed is not used by uuid parameters`,
		},
		{
			name:    "empty values slice on list or uuid ignored",
			param:   Parameter{Name: "u", Type: "uuid", Values: []string{}},
			wantLen: 0,
		},
		{
			name:    "empty values slice on list ignored",
			param:   Parameter{Name: "l", Type: "list", Values: []string{}},
			wantLen: 0,
		},
		{
			name:    "alias type canonicalized",
			param:   Parameter{Name: "n", Type: "RandomNumber", Min: 1, Max: 2},
			wantLen: 0,
		},
		{
			name:    "unknown type skipped",
			param:   Parameter{Name: "n", Type: "nope", Min: 1},
			wantLen: 0,
		},
		{
			name:      "counter source_owned ok, format reported",
			param:     Parameter{Name: "c", Type: "counter", ScopeID: "x", Format: "000"},
			wantLen:   1,
			wantField: "format",
			wantType:  "counter",
		},
		{
			name:    "vuser_id pad_width accepted",
			param:   Parameter{Name: "v", Type: "vuser_id", PadWidth: 4},
			wantLen: 0,
		},
		{
			name:    "list empty values ok",
			param:   Parameter{Name: "l", Type: "list", Values: []string{}},
			wantLen: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := ParameterFieldApplicabilityIssues(&Script{Parameters: []Parameter{tc.param}})
			if len(issues) != tc.wantLen {
				t.Fatalf("len(issues) = %d (%v), want %d", len(issues), issues, tc.wantLen)
			}
			if tc.wantLen == 1 {
				if issues[0].Field != tc.wantField || issues[0].Type != tc.wantType || issues[0].Index != 0 {
					t.Fatalf("issue = %+v, want field=%q type=%q index=0", issues[0], tc.wantField, tc.wantType)
				}
				if tc.wantMsg != "" && issues[0].Message != tc.wantMsg {
					t.Fatalf("message = %q, want %q", issues[0].Message, tc.wantMsg)
				}
			}
		})
	}

	cfg := DefaultScriptConfig()
	cfg.BaseURL = "https://example.test"
	blockingIssues := ValidateScriptIssues(&Script{
		Name:       "s",
		Version:    "1",
		Protocol:   "http",
		Config:     cfg,
		Parameters: []Parameter{{Name: "n", Type: "random_number", Min: 1, Max: 9, Selection: "random", Format: "x"}},
		Actions:    []Action{{Name: "a", Type: "request", Method: "GET", Target: "https://example.test/"}},
	})
	if len(blockingIssues) != 0 {
		t.Fatalf("ValidateScriptIssues returned blocking issues %v for inapplicable fields", blockingIssues)
	}
}
