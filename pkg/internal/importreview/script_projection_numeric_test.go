package importreview

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// A numeric runtime setting is never credential material: masking it would
// replace the number with the redaction text, which no longer decodes into
// the typed config, and the whole projection would be lost.
func TestMaskScriptSecretsKeepsEveryNumericCatalogSetting(t *testing.T) {
	checked := 0
	for _, entry := range dsl.ConfigCatalog() {
		if entry.Type != dsl.ConfigFieldTypeInt && entry.Type != dsl.ConfigFieldTypeFloat {
			continue
		}
		if !strings.HasPrefix(entry.Path, "config.") {
			continue
		}
		protocol := "http"
		if len(entry.Protocols) > 0 && entry.Protocols[0] != "*" {
			protocol = entry.Protocols[0]
		}
		segments := strings.Split(entry.Path, ".")
		root := map[string]any{"name": "numeric", "version": "1", "protocol": protocol}
		node := root
		for _, segment := range segments[:len(segments)-1] {
			child := map[string]any{}
			node[segment] = child
			node = child
		}
		node[segments[len(segments)-1]] = 7
		raw, _ := json.Marshal(root)
		var script dsl.Script
		if err := json.Unmarshal(raw, &script); err != nil {
			t.Errorf("%s: %v", entry.Path, err)
			continue
		}
		checked++
		masked := MaskScriptSecrets(&script)
		if masked == nil {
			t.Errorf("%s: MaskScriptSecrets returned nil", entry.Path)
			continue
		}
		out, _ := json.Marshal(masked)
		var tree map[string]any
		_ = json.Unmarshal(out, &tree)
		var value any = tree
		for _, segment := range segments {
			object, _ := value.(map[string]any)
			value = object[segment]
		}
		if value != float64(7) {
			t.Errorf("%s: masked value %#v, want 7", entry.Path, value)
		}
	}
	if checked < 50 {
		t.Fatalf("checked only %d numeric settings", checked)
	}
}

func TestMaskScriptSecretsKeepsAppiumSessionTimeout(t *testing.T) {
	script := &dsl.Script{Name: "appium", Version: "1", Protocol: "appium"}
	script.Config.Appium.SessionTimeoutMs = 30000
	masked := MaskScriptSecrets(script)
	if masked == nil {
		t.Fatal("MaskScriptSecrets returned nil for an Appium session timeout")
	}
	if masked.Config.Appium.SessionTimeoutMs != 30000 {
		t.Fatalf("session_timeout_ms = %d, want 30000", masked.Config.Appium.SessionTimeoutMs)
	}
}

func TestMaskScriptSecretsKeepsJaggedDataSourceCredentialColumnRowCounts(t *testing.T) {
	wantCounts := map[string]int{
		"username": 4,
		"password": 4,
		"token":    2,
		"api_key":  2,
		"region":   2,
	}
	script := &dsl.Script{
		Name:     "jagged-creds",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{{
			Name:            "merged_parameters",
			Type:            "csv",
			FirstRowHeader:  true,
			InlineData:      "username,password,token,api_key,region\nalice,pw-secret-1,tok-secret-1,key-secret-1,US\nbob,pw-secret-2,tok-secret-2,key-secret-2,CA\ncarol,pw-secret-3,,,\ndave,pw-secret-4,,,\n",
			ColumnRowCounts: wantCounts,
		}},
		Parameters: []dsl.Parameter{
			{Name: "username", Type: "file", DataSource: "merged_parameters", Column: "username"},
			{Name: "password", Type: "file", DataSource: "merged_parameters", Column: "password"},
			{Name: "token", Type: "file", DataSource: "merged_parameters", Column: "token"},
			{Name: "api_key", Type: "file", DataSource: "merged_parameters", Column: "api_key"},
			{Name: "region", Type: "file", DataSource: "merged_parameters", Column: "region"},
		},
		Actions: []dsl.Action{{Name: "Login", Type: "request", Method: "POST", Target: "/login"}},
	}

	masked := MaskScriptSecrets(script)
	if masked == nil {
		t.Fatal("MaskScriptSecrets returned nil for jagged credential-bearing DataSource")
	}
	if !reflect.DeepEqual(masked.DataSources[0].ColumnRowCounts, wantCounts) {
		t.Fatalf("ColumnRowCounts = %#v, want %#v", masked.DataSources[0].ColumnRowCounts, wantCounts)
	}
	for _, secret := range []string{"pw-secret-1", "tok-secret-1", "key-secret-1", "pw-secret-4"} {
		if strings.Contains(masked.DataSources[0].InlineData, secret) {
			t.Fatalf("InlineData leaked %q: %s", secret, masked.DataSources[0].InlineData)
		}
	}

	// Non-numeric strings inside data_sources[*].column_row_counts and any map named
	// column_row_counts inside metadata must still fail closed.
	crafted := map[string]any{
		"data_sources": []any{
			map[string]any{
				"name": "u",
				"type": "csv",
				"column_row_counts": map[string]any{
					"password": "leaked-string-secret",
					"api_key":  json.Number("bad"),
					"secret":   math.NaN(),
					"token":    4,
				},
			},
		},
		"actions": []any{
			map[string]any{
				"type": "request",
				"params": map[string]any{
					"data_sources": []any{
						map[string]any{
							"column_row_counts": map[string]any{"password": 4},
						},
					},
				},
			},
		},
		"metadata": map[string]any{
			"column_row_counts": map[string]any{
				"password": 4,
			},
		},
	}
	projectedNode, _ := ProjectScriptNode(crafted, ScriptProjectionContext{}).(map[string]any)
	dsList, _ := projectedNode["data_sources"].([]any)
	dsMap, _ := dsList[0].(map[string]any)
	dsCounts, _ := dsMap["column_row_counts"].(map[string]any)
	if dsCounts["password"] != MaskedScriptSecret || dsCounts["api_key"] != MaskedScriptSecret || dsCounts["secret"] != MaskedScriptSecret || dsCounts["token"] != 4 {
		t.Fatalf("crafted data_source column_row_counts = %#v, want invalid/string entries masked and numeric token preserved", dsCounts)
	}
	actionsList, _ := projectedNode["actions"].([]any)
	actionMap, _ := actionsList[0].(map[string]any)
	paramsMap, _ := actionMap["params"].(map[string]any)
	nestedDS, _ := paramsMap["data_sources"].([]any)
	nestedObj, _ := nestedDS[0].(map[string]any)
	nestedCounts, _ := nestedObj["column_row_counts"].(map[string]any)
	if nestedCounts["password"] != MaskedScriptSecret {
		t.Fatalf("nested params.data_sources column_row_counts = %#v, want password masked", nestedCounts)
	}
	metaMap, _ := projectedNode["metadata"].(map[string]any)
	metaCounts, _ := metaMap["column_row_counts"].(map[string]any)
	if metaCounts["password"] != MaskedScriptSecret {
		t.Fatalf("metadata column_row_counts = %#v, want password masked", metaCounts)
	}
}
