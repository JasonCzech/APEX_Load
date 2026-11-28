package scriptdisclosure

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestProjectPreservesJaggedDataSourceCredentialColumnRowCounts(t *testing.T) {
	t.Parallel()

	wantCounts := map[string]int{
		"username": 4,
		"password": 4,
		"token":    2,
		"api_key":  2,
		"secret":   1,
		"region":   2,
	}
	script := &dsl.Script{
		Name:     "jagged-disclosure",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{{
			Name:            "merged_parameters",
			Type:            "csv",
			FirstRowHeader:  true,
			InlineData:      "username,password,token,api_key,secret,region\nalice,pw-alpha-123,tok-alpha-123,key-alpha-123,sec-alpha-123,US\nbob,pw-beta-456,tok-beta-456,key-beta-456,,CA\ncarol,pw-gamma-789,,,,\ndave,pw-delta-012,,,,\n",
			ColumnRowCounts: wantCounts,
		}},
		Parameters: []dsl.Parameter{
			{Name: "username", Type: "file", DataSource: "merged_parameters", Column: "username"},
			{Name: "password", Type: "file", DataSource: "merged_parameters", Column: "password"},
			{Name: "token", Type: "file", DataSource: "merged_parameters", Column: "token"},
			{Name: "api_key", Type: "file", DataSource: "merged_parameters", Column: "api_key"},
			{Name: "secret", Type: "file", DataSource: "merged_parameters", Column: "secret"},
			{Name: "region", Type: "file", DataSource: "merged_parameters", Column: "region"},
		},
		Actions: []dsl.Action{{Name: "Login", Type: "request", Method: "POST", Target: "/login"}},
	}

	projected, err := Project(script)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if !reflect.DeepEqual(projected.DataSources[0].ColumnRowCounts, wantCounts) {
		t.Fatalf("ColumnRowCounts = %#v, want %#v", projected.DataSources[0].ColumnRowCounts, wantCounts)
	}
	for _, secret := range []string{"pw-alpha-123", "tok-alpha-123", "key-alpha-123", "sec-alpha-123", "pw-delta-012"} {
		if strings.Contains(projected.DataSources[0].InlineData, secret) {
			t.Fatalf("InlineData leaked %q: %s", secret, projected.DataSources[0].InlineData)
		}
	}
	if !strings.Contains(projected.DataSources[0].InlineData, "alice") || !strings.Contains(projected.DataSources[0].InlineData, "US") {
		t.Fatalf("InlineData dropped non-sensitive cells: %s", projected.DataSources[0].InlineData)
	}

	// Non-numeric strings under column_row_counts and metadata maps named column_row_counts
	// continue to fail closed.
	p := &projector{}
	rawNode := map[string]any{
		"data_sources": []any{
			map[string]any{
				"name": "u",
				"type": "csv",
				"column_row_counts": map[string]any{
					"password": "crafted-secret-string",
					"api_key":  json.Number("bad"),
					"secret":   math.Inf(1),
					"token":    json.Number("3"),
				},
			},
		},
		"actions": []any{
			map[string]any{
				"type": "request",
				"params": map[string]any{
					"data_sources": []any{
						map[string]any{
							"column_row_counts": map[string]any{"password": json.Number("3")},
						},
					},
				},
			},
		},
		"metadata": map[string]any{
			"column_row_counts": map[string]any{
				"password": json.Number("3"),
			},
		},
	}
	outAny, err := p.project(rawNode, projectionContext{}, 0)
	if err != nil {
		t.Fatalf("projector.project: %v", err)
	}
	outMap, _ := outAny.(map[string]any)
	dsSlice, _ := outMap["data_sources"].([]any)
	dsObj, _ := dsSlice[0].(map[string]any)
	dsCounts, _ := dsObj["column_row_counts"].(map[string]any)
	if dsCounts["password"] != credential.Redacted || dsCounts["api_key"] != credential.Redacted || dsCounts["secret"] != credential.Redacted || dsCounts["token"] != json.Number("3") {
		t.Fatalf("crafted data_source column_row_counts = %#v", dsCounts)
	}
	actSlice, _ := outMap["actions"].([]any)
	actObj, _ := actSlice[0].(map[string]any)
	paramsObj, _ := actObj["params"].(map[string]any)
	nestedSlice, _ := paramsObj["data_sources"].([]any)
	nestedObj, _ := nestedSlice[0].(map[string]any)
	nestedCounts, _ := nestedObj["column_row_counts"].(map[string]any)
	if nestedCounts["password"] != credential.Redacted {
		t.Fatalf("nested params.data_sources column_row_counts = %#v, want password redacted", nestedCounts)
	}
	metaObj, _ := outMap["metadata"].(map[string]any)
	metaCounts, _ := metaObj["column_row_counts"].(map[string]any)
	if metaCounts["password"] != credential.Redacted {
		t.Fatalf("metadata column_row_counts = %#v, want password redacted", metaCounts)
	}
}

func TestProjectMasksNeutralDataSourceAndParameterCredentialTargetLocators(t *testing.T) {
	t.Parallel()

	script := &dsl.Script{
		Name:     "locator-only-disclosure",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{{
			Name:            "merged_parameters",
			Type:            "csv",
			FirstRowHeader:  true,
			InlineData:      "username,neutral_val\nalice,neutral-ds-secret-1\nbob,neutral-ds-secret-2\ncarol,\ndave,\n",
			ColumnRowCounts: map[string]int{"username": 4, "neutral_val": 2},
		}},
		Parameters: []dsl.Parameter{
			{Name: "username", Type: "file", DataSource: "merged_parameters", Column: "username"},
			{Name: "neutral_inline", Type: "list", Values: []string{"neutral-param-secret-1"}},
		},
		Actions: []dsl.Action{{Name: "Login", Type: "request", Method: "POST", Target: "/login"}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
						map[string]any{"field": "data_sources[0].inline_data", "pointer": "neutral_val"},
						map[string]any{"field": "parameters[1].values", "index": 1},
					},
				},
			},
		},
	}

	projected, err := Project(script)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if strings.Contains(projected.DataSources[0].InlineData, "neutral-ds-secret-1") ||
		strings.Contains(projected.DataSources[0].InlineData, "neutral-ds-secret-2") {
		t.Fatalf("Project leaked neutral locator-addressed CSV credential: %s", projected.DataSources[0].InlineData)
	}
	if !strings.Contains(projected.DataSources[0].InlineData, "alice") {
		t.Fatalf("Project dropped non-sensitive column cell: %s", projected.DataSources[0].InlineData)
	}
	if len(projected.Parameters[1].Values) != 1 || projected.Parameters[1].Values[0] != credential.Redacted {
		t.Fatalf("projected neutral inline parameter values = %#v, want redacted", projected.Parameters[1].Values)
	}
}

func TestProjectIgnoresResidualDataSourceOnValuesOverriddenParameters(t *testing.T) {
	t.Parallel()

	script := &dsl.Script{
		Name:     "values-override-disclosure",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{{
			Name:           "users",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "username,region\nalice,US\nbob,CA\n",
		}},
		Parameters: []dsl.Parameter{
			{Name: "password", Type: "file", Values: []string{"inline-file-secret"}, DataSource: "users", Column: "username"},
			{Name: "api_key", Type: "list", Values: []string{"inline-list-secret"}, DataSource: "users", Column: ""},
			{Name: "secret_nonce", Type: "random_string", DataSource: "users", Column: "region"},
		},
		Actions: []dsl.Action{{Name: "Login", Type: "request", Method: "POST", Target: "/login"}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialParameterNamesKey: []string{"password", "api_key", "secret_nonce"},
				},
			},
		},
	}

	projected, err := Project(script)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if !strings.Contains(projected.DataSources[0].InlineData, "alice") ||
		!strings.Contains(projected.DataSources[0].InlineData, "US") {
		t.Fatalf("Values-overridden or non-file/list parameters falsely redacted users CSV: %q", projected.DataSources[0].InlineData)
	}
	if projected.Parameters[0].Values[0] != credential.Redacted ||
		projected.Parameters[1].Values[0] != credential.Redacted {
		t.Fatalf("expected inline Values on credential parameters to be redacted, got %#v", projected.Parameters)
	}
}

func TestProjectRedactsDottedDataSourceTemplateCredentials(t *testing.T) {
	t.Parallel()

	script := &dsl.Script{
		Name:     "dotted-datasource-disclosure",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{{
			Name:           "inputs.csv",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "tok_a,region\nsecret-val-123,US\n",
		}},
		Actions: []dsl.Action{{
			Name:    "Auth",
			Type:    "request",
			Method:  "GET",
			Target:  "/me",
			Headers: map[string]string{"Authorization": "Bearer {{data.inputs.csv.tok_a}}"},
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
				},
			},
		},
	}

	projected, err := Project(script)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if strings.Contains(projected.DataSources[0].InlineData, "secret-val-123") {
		t.Fatalf("Project leaked dotted data source credential: %q", projected.DataSources[0].InlineData)
	}
	if !strings.Contains(projected.DataSources[0].InlineData, "US") {
		t.Fatalf("Project dropped non-sensitive column value: %q", projected.DataSources[0].InlineData)
	}

	// Leading space before quoted comma-containing secret cell and 1-column empty/zero-row CSVs.
	spacedQuoteAndZero := &dsl.Script{
		Name:     "spaced-quote-and-zero-row-disclosure",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{
			{
				Name:           "users",
				Type:           "csv",
				FirstRowHeader: true,
				InlineData:     "user, password\nalice, \"sec1,sec2\"\n",
			},
			{
				Name:            "credentials",
				Type:            "csv",
				FirstRowHeader:  true,
				InlineData:      "region\n\"\"\n",
				ColumnRowCounts: map[string]int{"region": 0},
			},
			{
				Name:           "passwords",
				Type:           "csv",
				FirstRowHeader: true,
				InlineData:     "password\n\"\"\nsecret2\n",
			},
		},
		Actions: []dsl.Action{{
			Name:    "Ping",
			Type:    "request",
			Method:  "GET",
			Target:  "/ping",
			Headers: map[string]string{"X-Echo": "sec1,sec2"},
		}},
	}
	projectedSpaced, err := Project(spacedQuoteAndZero)
	if err != nil {
		t.Fatalf("Project(spacedQuoteAndZero): %v", err)
	}
	if strings.Contains(projectedSpaced.DataSources[0].InlineData, "sec1") ||
		strings.Contains(projectedSpaced.DataSources[0].InlineData, "sec2") ||
		projectedSpaced.Actions[0].Headers["X-Echo"] != credential.Redacted {
		t.Fatalf("Project leaked spaced quoted CSV secret: inline=%q header=%q", projectedSpaced.DataSources[0].InlineData, projectedSpaced.Actions[0].Headers["X-Echo"])
	}
	if projectedSpaced.DataSources[1].InlineData != "region\n\"\"\n" {
		t.Fatalf("1-column zero-row CSV = %q, want \"region\\n\\\"\\\"\\n\"", projectedSpaced.DataSources[1].InlineData)
	}
	if projectedSpaced.DataSources[2].InlineData != "password\n\"\"\n[REDACTED]\n" {
		t.Fatalf("1-column active-blank CSV = %q, want \"password\\n\\\"\\\"\\n[REDACTED]\\n\"", projectedSpaced.DataSources[2].InlineData)
	}
}
