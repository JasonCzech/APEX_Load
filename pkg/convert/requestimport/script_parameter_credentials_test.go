package requestimport

import (
	"reflect"
	"testing"

	"github.com/jasonczech/apexload/pkg/convert/credentialpolicy"
	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestFilterCredentialDataSourceColumnsPrunesColumnRowCounts(t *testing.T) {
	t.Parallel()

	// Dropping the credential column leaves two unequal columns (4 vs 2):
	// password must be removed from ColumnRowCounts while keeping {username: 4, region: 2}.
	jagged := dsl.DataSource{
		Name:           "merged_parameters",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "username,password,region\nalice,sec1,US\nbob,sec2,CA\ncarol,sec3,\ndave,sec4,\n",
		ColumnRowCounts: map[string]int{
			"username": 4,
			"Password": 4,
			" region":  1,
			"region":   2,
		},
	}
	filtered, ok := filterCredentialDataSourceColumns(jagged, map[string]struct{}{"password": {}})
	if !ok {
		t.Fatal("expected filterCredentialDataSourceColumns to succeed")
	}
	wantJagged := map[string]int{"username": 4, "region": 2}
	if !reflect.DeepEqual(filtered.ColumnRowCounts, wantJagged) {
		t.Fatalf("ColumnRowCounts = %#v, want %#v (dropped credential column stripped)", filtered.ColumnRowCounts, wantJagged)
	}

	// Dropping the only shorter column leaves all remaining columns equal to dataRowCount (4):
	// ColumnRowCounts should be normalized to nil.
	uniformAfterDrop := dsl.DataSource{
		Name:           "merged_uniform",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "username,api_secret\nalice,s1\nbob,s2\ncarol,\ndave,\n",
		ColumnRowCounts: map[string]int{
			"username":   4,
			"api_secret": 2,
		},
	}
	filteredUniform, ok := filterCredentialDataSourceColumns(uniformAfterDrop, map[string]struct{}{"api_secret": {}})
	if !ok {
		t.Fatal("expected filterCredentialDataSourceColumns uniformAfterDrop to succeed")
	}
	if filteredUniform.ColumnRowCounts != nil {
		t.Fatalf("ColumnRowCounts = %#v, want nil when remaining columns match row count", filteredUniform.ColumnRowCounts)
	}
}

func TestConstantDataSourceParameterVariableHonorsColumnRowCounts(t *testing.T) {
	t.Parallel()

	script := &dsl.Script{
		DataSources: []dsl.DataSource{{
			Name:           "merged_parameters",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "username,api_key,rotating_secret\nalice,const-secret-1,rot-1\nbob,,rot-2\ncarol,,\ndave,,\n",
			ColumnRowCounts: map[string]int{
				"username":        4,
				"api_key":         1,
				"rotating_secret": 2,
			},
		}},
	}

	got, ok := constantDataSourceParameterVariable(
		script,
		dsl.Parameter{Name: "api_key", Type: "file", DataSource: "merged_parameters", Column: "api_key"},
		"loadrunner",
	)
	if !ok {
		t.Fatal("expected constant 1-row column inside jagged dataset to resolve")
	}
	if got.Value != "const-secret-1" {
		t.Fatalf("got.Value = %q, want %q", got.Value, "const-secret-1")
	}

	if _, rotatingOK := constantDataSourceParameterVariable(
		script,
		dsl.Parameter{Name: "rotating_secret", Type: "file", DataSource: "merged_parameters", Column: "rotating_secret"},
		"loadrunner",
	); rotatingOK {
		t.Fatal("expected 2-row rotating credential column to refuse constant folding")
	}
}

func TestFilterCredentialDataSourceColumnsIgnoresStaleColumnsWhenFirstRowHeader(t *testing.T) {
	t.Parallel()

	// Fewer stale entries in Columns than dropped columns must not panic on cap calculation,
	// and stale reordered Columns must not corrupt ColumnRowCounts for retained headers.
	staleShort := dsl.DataSource{
		Name:            "merged_stale_short",
		Type:            "csv",
		FirstRowHeader:  true,
		Columns:         []string{"username"},
		InlineData:      "username,password,api_token,region\nalice,p1,t1,US\nbob,p2,t2,CA\ncarol,p3,t3,\ndave,p4,t4,\n",
		ColumnRowCounts: map[string]int{"username": 4, "password": 4, "api_token": 4, "region": 2},
	}
	gotShort, ok := filterCredentialDataSourceColumns(staleShort, map[string]struct{}{"password": {}, "api_token": {}})
	if !ok {
		t.Fatal("expected filterCredentialDataSourceColumns on staleShort to succeed")
	}
	if gotShort.Columns != nil {
		t.Fatalf("gotShort.Columns = %#v, want nil when FirstRowHeader is true", gotShort.Columns)
	}
	if !reflect.DeepEqual(gotShort.ColumnRowCounts, map[string]int{"username": 4, "region": 2}) {
		t.Fatalf("gotShort.ColumnRowCounts = %#v, want {username:4, region:2}", gotShort.ColumnRowCounts)
	}

	staleReordered := dsl.DataSource{
		Name:            "merged_stale_reordered",
		Type:            "csv",
		FirstRowHeader:  true,
		Columns:         []string{"region", "username"},
		InlineData:      "username,password,region\nalice,p1,US\nbob,p2,CA\ncarol,p3,\ndave,p4,\n",
		ColumnRowCounts: map[string]int{"username": 3, "password": 4, "region": 2},
	}
	gotReordered, ok := filterCredentialDataSourceColumns(staleReordered, map[string]struct{}{"password": {}})
	if !ok {
		t.Fatal("expected filterCredentialDataSourceColumns on staleReordered to succeed")
	}
	if !reflect.DeepEqual(gotReordered.ColumnRowCounts, map[string]int{"username": 3, "region": 2}) {
		t.Fatalf("gotReordered.ColumnRowCounts = %#v, want {username:3, region:2}", gotReordered.ColumnRowCounts)
	}

	// Ragged short data rows with len(record) < len(drop) must not panic on filtered slice allocation.
	raggedShort := dsl.DataSource{
		Name:            "merged_ragged_short",
		Type:            "csv",
		FirstRowHeader:  true,
		InlineData:      "username,password,api_token\nalice,p1,t1\nbob\n",
		ColumnRowCounts: map[string]int{"username": 2, "password": 1, "api_token": 1},
	}
	gotRagged, ok := filterCredentialDataSourceColumns(raggedShort, map[string]struct{}{"password": {}, "api_token": {}})
	if !ok {
		t.Fatal("expected filterCredentialDataSourceColumns on raggedShort to succeed")
	}
	if gotRagged.ColumnRowCounts != nil {
		t.Fatalf("gotRagged.ColumnRowCounts = %#v, want nil when single remaining column has uniform count 2", gotRagged.ColumnRowCounts)
	}

	// Single surviving column with an active blank cell and an inactive jagged tail row:
	// the active blank row must remain quoted ("") without shifting "US" to row 0 or resurrecting "inactive_tail".
	singleBlankAndTail := dsl.DataSource{
		Name:            "single_blank_and_tail",
		Type:            "csv",
		FirstRowHeader:  true,
		InlineData:      "password,region\np1,\np2,US\np3,inactive_tail\n",
		ColumnRowCounts: map[string]int{"password": 3, "region": 2},
	}
	gotSingleBlank, ok := filterCredentialDataSourceColumns(singleBlankAndTail, map[string]struct{}{"password": {}})
	if !ok {
		t.Fatal("expected filterCredentialDataSourceColumns on singleBlankAndTail to succeed")
	}
	if gotSingleBlank.ColumnRowCounts != nil {
		t.Fatalf("gotSingleBlank.ColumnRowCounts = %#v, want nil after trimming to region's 2 rows", gotSingleBlank.ColumnRowCounts)
	}
	parsedCols, parsedRows, ok := parseCredentialDataSource(gotSingleBlank)
	if !ok || !reflect.DeepEqual(parsedCols, []string{"region"}) || !reflect.DeepEqual(parsedRows, [][]string{{""}, {"US"}}) {
		t.Fatalf("re-parsed singleBlankAndTail = (%#v, %#v, %v), want ([region], [[\"\"] [\"US\"]], true)", parsedCols, parsedRows, ok)
	}

	// Dropping a longer credential column trims trailing blank rows and clears ColumnRowCounts when remaining column is uniform.
	trailingDroppedRows := dsl.DataSource{
		Name:            "trailing_dropped_rows",
		Type:            "csv",
		FirstRowHeader:  true,
		InlineData:      "password,region\np1,US\np2,CA\np3,\np4,\n",
		ColumnRowCounts: map[string]int{"password": 4, "region": 2},
	}
	gotTrailing, ok := filterCredentialDataSourceColumns(trailingDroppedRows, map[string]struct{}{"password": {}})
	if !ok {
		t.Fatal("expected filterCredentialDataSourceColumns on trailingDroppedRows to succeed")
	}
	if gotTrailing.ColumnRowCounts != nil {
		t.Fatalf("gotTrailing.ColumnRowCounts = %#v, want nil", gotTrailing.ColumnRowCounts)
	}
	_, trailingRows, ok := parseCredentialDataSource(gotTrailing)
	if !ok || !reflect.DeepEqual(trailingRows, [][]string{{"US"}, {"CA"}}) {
		t.Fatalf("re-parsed trailingDroppedRows = (%#v, %v), want ([[\"US\"] [\"CA\"]], true)", trailingRows, ok)
	}

	// All-dropped ragged short row preserves row positions without dropping the blank line on re-parse.
	allDroppedRagged := dsl.DataSource{
		Name:           "all_dropped_ragged",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "password,username,region\np1,alice,US\np2\np3,bob,CA\n",
	}
	gotAllDropped, ok := filterCredentialDataSourceColumns(allDroppedRagged, map[string]struct{}{"password": {}})
	if !ok {
		t.Fatal("expected filterCredentialDataSourceColumns on allDroppedRagged to succeed")
	}
	_, allDroppedRows, ok := parseCredentialDataSource(gotAllDropped)
	if !ok || !reflect.DeepEqual(allDroppedRows, [][]string{{"alice", "US"}, {"", ""}, {"bob", "CA"}}) {
		t.Fatalf("re-parsed allDroppedRagged = (%#v, %v), want 3 rows with preserved middle empty row", allDroppedRows, ok)
	}

	// Surviving columns with ColumnRowCounts == 0 keep a loadable 1-blank-row CSV and explicit 0 count.
	for _, zeroCase := range []dsl.DataSource{
		{
			Name:            "zero_kept_headered",
			Type:            "csv",
			FirstRowHeader:  true,
			InlineData:      "password,region\np1,\np2,\n",
			ColumnRowCounts: map[string]int{"password": 2, "region": 0},
		},
		{
			Name:            "zero_kept_headerless",
			Type:            "csv",
			FirstRowHeader:  false,
			Columns:         []string{"password", "region"},
			InlineData:      "p1,\np2,\n",
			ColumnRowCounts: map[string]int{"password": 2, "region": 0},
		},
	} {
		gotZero, ok := filterCredentialDataSourceColumns(zeroCase, map[string]struct{}{"password": {}})
		if !ok {
			t.Fatalf("expected filterCredentialDataSourceColumns on %s to succeed", zeroCase.Name)
		}
		if !reflect.DeepEqual(gotZero.ColumnRowCounts, map[string]int{"region": 0}) {
			t.Fatalf("%s ColumnRowCounts = %#v, want {region: 0}", zeroCase.Name, gotZero.ColumnRowCounts)
		}
		if _, rows, ok := parseCredentialDataSource(gotZero); !ok || len(rows) != 1 {
			t.Fatalf("re-parsed %s = (%#v, %v), want 1 placeholder row", zeroCase.Name, rows, ok)
		}
	}

	// Headerless comma-separated .dat shrinking from 2 columns to 1 column with literal \t in kept cell pins delimiter.
	headerlessDat := dsl.DataSource{
		Name:           "headerless_dat",
		Type:           "dat",
		Delimiter:      "",
		FirstRowHeader: false,
		Columns:        []string{"password", "note"},
		InlineData:     "p1,x\ty\np2,\"a,b\"\np3,\"c,d\"\n",
	}
	gotDat, ok := filterCredentialDataSourceColumns(headerlessDat, map[string]struct{}{"password": {}})
	if !ok {
		t.Fatal("expected filterCredentialDataSourceColumns on headerlessDat to succeed")
	}
	if gotDat.Delimiter != "comma" {
		t.Fatalf("gotDat.Delimiter = %q, want \"comma\"", gotDat.Delimiter)
	}
	datCols, datRows, ok := parseCredentialDataSource(gotDat)
	if !ok || !reflect.DeepEqual(datCols, []string{"note"}) || !reflect.DeepEqual(datRows, [][]string{{"x\ty"}, {"a,b"}, {"c,d"}}) {
		t.Fatalf("re-parsed headerlessDat = (%#v, %#v, %v), want ([note], [[x\\ty] [a,b] [c,d]], true)", datCols, datRows, ok)
	}
}

func TestPreserveCredentialSourceVariablesSkipsDataSourceOnNonDatasetParameterType(t *testing.T) {
	t.Parallel()

	script := &dsl.Script{
		Name:     "non-dataset-type-credential-projection",
		Version:  "1.0",
		Protocol: "http",
		DataSources: []dsl.DataSource{{
			Name:           "users",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "username\nalice\nbob\n",
		}},
		Parameters: []dsl.Parameter{{
			Name:       "api_token",
			Type:       "random_string",
			Values:     []string{"secret-inline-token"},
			DataSource: "users",
			Column:     "username",
		}},
	}
	preserveCredentialSourceVariables(script, []credentialpolicy.Requirement{{
		SourceVariableNames: []string{"api_token"},
	}})
	if script.Metadata == nil || script.Metadata.Import == nil || script.Metadata.Import.Preserved == nil {
		t.Fatal("expected preserved credential targets metadata")
	}
	got, ok := script.Metadata.Import.Preserved[dsl.ImportPreservedCredentialTargetsMetadataKey].([]credentialpolicy.TargetRef)
	if !ok {
		t.Fatalf("preserved targets type = %T, want []credentialpolicy.TargetRef", script.Metadata.Import.Preserved[dsl.ImportPreservedCredentialTargetsMetadataKey])
	}
	want := []credentialpolicy.TargetRef{{Field: "parameters[0].values", Index: 0}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("preserved targets = %#v, want %#v (non-file/list parameter type must not emit data_sources[0].inline_data)", got, want)
	}
}
