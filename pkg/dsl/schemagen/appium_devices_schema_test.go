package schemagen

import (
	"encoding/json"
	"testing"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// The schema's bound on config.appium.devices is the validator's, and an
// entry holds the selector's four fields and no other.
func TestAppiumDevicesSchemaMirrorsValidator(t *testing.T) {
	raw, err := GenerateSchema()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs map[string]struct {
			Properties map[string]any `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	devices, _ := doc.Defs["AppiumConfig"].Properties["devices"].(map[string]any)
	if got := devices["maxItems"]; got != float64(deviceprovider.MaxDevices) {
		t.Fatalf("devices.maxItems = %v, want %d", got, deviceprovider.MaxDevices)
	}
	entry := doc.Defs["AppiumDevice"].Properties
	if len(entry) != 4 {
		t.Fatalf("AppiumDevice properties = %v", entry)
	}
	for _, field := range []string{"name", "platform_version", "udid", "group"} {
		property, _ := entry[field].(map[string]any)
		if property["maxLength"] != 255.0 {
			t.Errorf("%s.maxLength = %v, want 255", field, property["maxLength"])
		}
	}
}
