package dsl

import (
	"strings"
	"testing"
)

func TestValidateScriptIssues_Parameters(t *testing.T) {
	script := &Script{
		Name:     "param-invalid",
		Protocol: "http",
		Config: ScriptConfig{
			BaseURL: "https://example.com",
		},
		Parameters: []Parameter{
			{Name: "", Type: "counter", Step: 1},
			{Name: "dup", Type: "file"},
			{Name: "dup", Type: "random_number", Min: 10, Max: 1},
			{Name: "clock", Type: "date_time", Timezone: "Mars/Olympus"},
			{Name: "token", Type: "random_string", Length: 0},
			{Name: "password", Type: "file", DataSource: "users", Column: "password", SameLineAs: "missing"},
		},
		Actions: []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
	}

	issues := ValidateScriptIssues(script)

	assertIssue(t, issues, "parameters[0]: name is required")
	assertIssue(t, issues, "parameters[1] \"dup\": data_source is required for file parameters")
	assertIssue(t, issues, "parameters[1] \"dup\": column is required for file parameters")
	assertIssue(t, issues, "parameters[2] \"dup\": duplicate name")
	assertIssue(t, issues, "parameters[2] \"dup\": min must be less than or equal to max")
	assertIssue(t, issues, "parameters[3] \"clock\": invalid timezone \"Mars/Olympus\"")
	assertIssue(t, issues, "parameters[4] \"token\": length must be greater than zero for random_string parameters")
	assertIssue(t, issues, "parameters[5] \"password\": same_line_as references unknown parameter \"missing\"")
}

func TestValidateScriptIssues_RejectsCaseInsensitiveParameterDuplicates(t *testing.T) {
	script := &Script{
		Name:     "case-duplicate",
		Protocol: "http",
		Config:   ScriptConfig{BaseURL: "https://example.com"},
		Parameters: []Parameter{
			{Name: "Token", Type: "list", Values: []string{"first"}},
			{Name: " token ", Type: "list", Values: []string{"second"}},
		},
		Actions: []Action{{Name: "call", Type: "request", Method: "GET", Target: "/{{var.TOKEN}}"}},
	}

	issues := ValidateScriptIssues(script)
	assertIssue(t, issues, `parameters[1] "token": duplicate name`)
}

func TestValidateScriptIssuesRejectsHeaderAsData(t *testing.T) {
	script := &Script{
		Name: "soap", Protocol: "http", Config: ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []DataSource{{Name: "users", Type: "dat", InlineData: "UserName,Password\nalice,secret", Columns: []string{"UserName", "Password"}, FirstRowHeader: false}},
		Parameters:  []Parameter{{Name: "version", Type: "file", DataSource: "users", Column: "Version"}},
		Actions:     []Action{{Name: "call", Type: "POST", Target: "/soap"}},
	}
	issues := ValidateScriptIssues(script)
	assertIssueContains(t, issues, `first record matches declared columns while first_row_header is false`)
}

func TestResolveDataSourceDelimiterDetectsLegacyCommaDelimitedDat(t *testing.T) {
	source := DataSource{
		Name:           "accounts",
		Type:           "dat",
		InlineData:     "billingAccountNumber,billingMarket\n177054701279,337116375\n",
		FirstRowHeader: true,
	}
	if got := ResolveDataSourceDelimiter(source, source.InlineData); got != ',' {
		t.Fatalf("ResolveDataSourceDelimiter() = %q, want comma", got)
	}

	singleColumn := DataSource{
		Name:       "notes",
		Type:       "dat",
		InlineData: "hello, world\ngoodbye, world\n",
	}
	if got := ResolveDataSourceDelimiter(singleColumn, singleColumn.InlineData); got != '\t' {
		t.Fatalf("single-column legacy .dat delimiter = %q, want tab fallback", got)
	}
}

func TestValidateScriptIssues_ParametersAllowsSupportedValues(t *testing.T) {
	seed := int64(42)
	script := &Script{
		Name:     "param-valid",
		Protocol: "http",
		Config: ScriptConfig{
			BaseURL: "https://example.com",
		},
		Parameters: []Parameter{
			{Name: "account_id", Type: "counter", Update: "each_iteration", Step: 1, Start: 1000, End: 1002, OnExhaustion: "wrap", PadWidth: 6},
			{Name: "iteration", Type: "current_iteration", Update: "each_iteration", PadWidth: 4},
			{Name: "lg_name", Type: "host", Update: "once"},
			{Name: "clock", Type: "time", Format: "15:04:05", Timezone: "UTC"},
			{Name: "lr_iteration_alias", Type: "CurrentIteration", Update: "each_iteration"},
			{Name: "lr_host_alias", Type: "Host", Update: "once"},
			{Name: "lr_time_alias", Type: "Time", Format: "15:04:05"},
			{Name: "region", Type: "list", Selection: "random", Values: []string{"us-east-1", "us-west-2"}, Seed: &seed},
			{Name: "username", Type: "file", DataSource: "users", Column: "username", Selection: "unique", OnExhaustion: "wrap"},
			{Name: "password", Type: "file", DataSource: "users", Column: "password", Selection: "random", SameLineAs: "username"},
			{Name: "timestamp", Type: "timestamp", Format: "iso8601", Timezone: "UTC"},
		},
		DataSources: []DataSource{{Name: "users", Type: "csv", InlineData: "username,password\nalice,secret\n", FirstRowHeader: true}},
		Actions:     []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
	}

	issues := ValidateScriptIssues(script)
	if len(issues) != 0 {
		t.Fatalf("issues = %v, want none", issues)
	}
}

// A parameter column that does not exist in its data source is a data-source FIT
// problem, not a structural one. ValidateScriptIssues gates script save, test
// creation, persistence reload AND generator-side execution staging, so making
// this structural would reject already-stored scripts that run today. The fit
// report (authoring health "data_source_fit") is the channel that raises it - see
// TestDraftValidationReturnsDataSourceFitHealth, which asserts structural
// validity stays true while fit reports blocked.
//
// This asserts the POSITIVE contract (no issues at all for the fixture). An
// earlier version asserted the absence of a specific message string that no
// validator ever emits, so it passed unconditionally and would not have caught a
// re-escalation worded any other way.
func TestValidateScriptIssues_UnresolvableParameterColumnIsFitNotStructural(t *testing.T) {
	script := &Script{
		Name:        "legacy-param",
		Protocol:    "http",
		Config:      ScriptConfig{BaseURL: "https://example.com"},
		Parameters:  []Parameter{{Name: "username", Type: "file", DataSource: "users", Column: "UserName"}},
		DataSources: []DataSource{{Name: "users", Type: "dat", InlineData: "alice\n", Strategy: "sequential"}},
		Actions:     []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
	}

	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("issues = %v, a missing parameter column must not be a structural validation error", issues)
	}
}

// The structural checks the function DOES own must still fire, so the test above
// cannot pass merely because validation stopped running.
func TestValidateScriptIssues_RejectsUnknownDataSourceReference(t *testing.T) {
	script := &Script{
		Name:        "missing-source",
		Protocol:    "http",
		Config:      ScriptConfig{BaseURL: "https://example.com"},
		Parameters:  []Parameter{{Name: "username", Type: "file", DataSource: "nope", Column: "UserName"}},
		DataSources: []DataSource{{Name: "users", Type: "dat", InlineData: "alice\n", Strategy: "sequential"}},
		Actions:     []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
	}
	issues := ValidateScriptIssues(script)
	assertIssue(t, issues, `parameters[0] "username": data_source "nope" does not exist`)
}

func TestValidateScriptIssues_RejectsParameterHeaderConsumedAsData(t *testing.T) {
	script := &Script{
		Name:        "header-as-data",
		Protocol:    "http",
		Config:      ScriptConfig{BaseURL: "https://example.com"},
		Parameters:  []Parameter{{Name: "username", Type: "file", DataSource: "users", Column: "UserName"}},
		DataSources: []DataSource{{Name: "users", Type: "dat", InlineData: "UserName\nalice\n", Columns: []string{"UserName"}, Strategy: "sequential"}},
		Actions:     []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
	}

	issues := ValidateScriptIssues(script)
	assertIssue(t, issues, `parameters[0] "username": data_source "users" first record matches its columns but first_row_header is false`)
}

func TestValidateScriptIssues_ParameterColumnsRespectInspectableSchema(t *testing.T) {
	tests := []struct {
		name   string
		source DataSource
	}{
		{name: "tab header", source: DataSource{Name: "users", Type: "dat", InlineData: "UserName\tPassword\nalice\tsecret\n", Delimiter: "tab", FirstRowHeader: true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			script := &Script{
				Name:        "parameter-schema",
				Protocol:    "http",
				Config:      ScriptConfig{BaseURL: "https://example.com"},
				Parameters:  []Parameter{{Name: "username", Type: "file", DataSource: "users", Column: "UserName"}},
				DataSources: []DataSource{test.source},
				Actions:     []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
			}
			if issues := ValidateScriptIssues(script); len(issues) != 0 {
				t.Fatalf("issues = %v, want none", issues)
			}
		})
	}
}

func TestValidateSameLineAsAcrossDataSources(t *testing.T) {
	script := &Script{
		Name: "same line", Version: "1.0.0", Protocol: "http",
		Config: ScriptConfig{BaseURL: "https://example.com"},
		Parameters: []Parameter{
			{Name: "market", Type: "file", DataSource: "accounts", Column: "market"},
			{Name: "zip", Type: "file", DataSource: "addresses", Column: "zip", SameLineAs: "market"},
			{Name: "counter", Type: "counter", Start: 1, Step: 1},
			{Name: "zip_by_counter", Type: "file", DataSource: "addresses", Column: "zip", SameLineAs: "counter"},
		},
		DataSources: []DataSource{
			{Name: "accounts", Type: "csv", InlineData: "market\nm1\n", FirstRowHeader: true},
			{Name: "addresses", Type: "csv", InlineData: "zip\nz1\n", FirstRowHeader: true},
		},
		Actions: []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
	}
	issues := ValidateScriptIssues(script)
	if len(issues) != 1 || !strings.Contains(issues[0], `"zip_by_counter": same_line_as must reference a file or list parameter`) {
		t.Fatalf("issues = %v, want only the non-row reference rejected", issues)
	}
}

func TestValidateScriptIssues_PadCharIsOneCharacter(t *testing.T) {
	base := func(padChar string) *Script {
		return &Script{
			Name: "pad", Version: "1.0.0", Protocol: "http",
			Config:     ScriptConfig{BaseURL: "https://example.com"},
			Parameters: []Parameter{{Name: "seq", Type: "counter", Start: 1, Step: 1, PadWidth: 4, PadChar: padChar}},
			Actions:    []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
		}
	}
	for _, valid := range []string{"", "_", "é", "·"} {
		if issues := ValidateScriptIssues(base(valid)); len(issues) != 0 {
			t.Fatalf("valid pad_char %q rejected: %v", valid, issues)
		}
	}
	for _, invalid := range []string{"ab", "00", "\xff"} {
		issues := ValidateScriptIssues(base(invalid))
		if len(issues) != 1 || !strings.Contains(issues[0], "pad_char must be exactly one character") {
			t.Fatalf("invalid pad_char %q issues = %v", invalid, issues)
		}
	}
}

func TestValidateScriptIssues_AutoAllocateUsesCanonicalType(t *testing.T) {
	script := &Script{
		Name: "auto allocate", Version: "1.0.0", Protocol: "http",
		Config:      ScriptConfig{BaseURL: "https://example.com"},
		DataSources: []DataSource{{Name: "users", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true}},
		Parameters: []Parameter{
			{Name: "id", Type: " File ", DataSource: "users", Column: "id", Selection: "unique", AutoAllocate: true},
			{Name: "linked", Type: "LIST", Values: []string{"a", "b"}, SameLineAs: "id"},
		},
		Actions: []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
	}
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("canonical file/list type rejected: %v", issues)
	}

	invalid := &Script{
		Name: "auto allocate sequential", Version: "1.0.0", Protocol: "http",
		Config:      ScriptConfig{BaseURL: "https://example.com"},
		DataSources: []DataSource{{Name: "users", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true}},
		Parameters: []Parameter{
			{Name: "u1", Type: " File ", DataSource: "users", Column: "id", Selection: "unique", AutoAllocate: true},
			{Name: "u2", Type: "LIST", Values: []string{"a", "b"}, SameLineAs: "u1"},
			{Name: "u3", Type: " File ", DataSource: "users", Column: "id", Selection: "sequential", AutoAllocate: true},
		},
		Actions: []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
	}
	issues := ValidateScriptIssues(invalid)
	if len(issues) != 1 || !strings.Contains(issues[0], `parameters[2] "u3"`) || !strings.Contains(issues[0], "auto_allocate requires") {
		t.Fatalf("sequential auto_allocate issues = %v, want single issue on parameters[2] \"u3\" with auto_allocate requires", issues)
	}
}

func TestValidateScriptIssues_RejectsDataSourcesDifferingOnlyByCase(t *testing.T) {
	script := &Script{
		Name: "dup ds", Version: "1.0.0", Protocol: "http",
		Config: ScriptConfig{BaseURL: "https://example.com"},
		DataSources: []DataSource{
			{Name: " users ", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true},
			{Name: "Users", Type: "csv", InlineData: "id\n2\n", FirstRowHeader: true},
			{Name: "orders", Type: "csv", InlineData: "id\n3\n", FirstRowHeader: true},
		},
		Actions: []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
	}
	issues := ValidateScriptIssues(script)
	want := `data_sources[1] "Users": duplicate name`
	if len(issues) != 1 || issues[0] != want {
		t.Fatalf("case-insensitive duplicate data_sources issues = %v, want [%q]", issues, want)
	}
}

func TestValidateScriptIssues_FileTemplateAndCSVLeadingSpaceHeader(t *testing.T) {
	script := &Script{
		Name: "file ref case", Version: "1.0.0", Protocol: "http",
		Config: ScriptConfig{BaseURL: "https://example.com"},
		DataSources: []DataSource{
			{Name: "Avatar", Type: "file", InlineData: "pngbytes", Encoding: "text"},
			{Name: "Profiles", Type: "csv", InlineData: ` id , "full,name"` + "\n1,Ada\n", Delimiter: "comma", FirstRowHeader: true},
		},
		Parameters: []Parameter{
			{Name: "full", Type: "file", DataSource: "profiles", Column: "full,name"},
		},
		Actions: []Action{{Name: "call", Type: "request", Method: "POST", Target: "/upload", Body: "{{file.avatar}}"}},
	}
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("case-insensitive file ref + leading-space quoted header rejected: %v", issues)
	}
}

func TestValidateDataSourceStrategy(t *testing.T) {
	wantMsg := `data_sources[0] "users": strategy must be sequential, random, unique, or pop`
	hasMsg := func(issues []string) bool {
		for _, issue := range issues {
			if issue == wantMsg {
				return true
			}
		}
		return false
	}

	cases := []struct {
		name       string
		sourceType string
		inline     string
		strategy   string
		wantIssue  bool
	}{
		{name: "empty strategy defaults sequential", sourceType: "csv", inline: "id\n1\n", strategy: "", wantIssue: false},
		{name: "file asset ignores strategy", sourceType: "file", inline: "id\n1\n", strategy: "anything", wantIssue: false},
		{name: "csv rejects leading space", sourceType: "csv", inline: "id\n1\n", strategy: " random", wantIssue: true},
		{name: "jsonl trims strategy", sourceType: "jsonl", inline: "{\"id\":1}\n", strategy: " random ", wantIssue: false},
		{name: "empty type rejects unknown strategy", sourceType: "", inline: "id\n1\n", strategy: "roundrobin", wantIssue: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := ValidateScriptIssues(&Script{
				Name:     "ds strategy",
				Version:  "1.0.0",
				Protocol: "http",
				Config:   ScriptConfig{BaseURL: "https://example.com"},
				DataSources: []DataSource{{
					Name:           "users",
					Type:           tc.sourceType,
					InlineData:     tc.inline,
					FirstRowHeader: true,
					Strategy:       tc.strategy,
				}},
				Actions: []Action{{Name: "call", Type: "request", Method: "GET", Target: "/ping"}},
			})
			if got := hasMsg(issues); got != tc.wantIssue {
				t.Fatalf("hasMsg=%v (issues=%v), want %v", got, issues, tc.wantIssue)
			}
		})
	}
}
