package importreview

import (
	"encoding/json"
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
