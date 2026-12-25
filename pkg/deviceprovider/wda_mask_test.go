package deviceprovider

import (
	"strings"
	"testing"
)

func TestWebDriverAgentHostIsMaskedAndRestored(t *testing.T) {
	written := map[string]any{"appium:options": map[string]any{"webDriverAgentUrl": "http://Janes-iPad.local:8100/wda"}}
	masked := MaskCapabilities(Local, written)
	shown, _ := masked["appium:options"].(map[string]any)["webDriverAgentUrl"].(string)
	want := "http://" + MaskDeviceText("Janes-iPad.local") + ":8100/wda"
	if shown != want {
		t.Fatalf("masked %q, want %q", shown, want)
	}
	// The port was edited in the masked form.
	edited := map[string]any{"appium:webDriverAgentUrl": strings.Replace(shown, "8100", "8200", 1)}
	restored, unknown := RestoreCapabilities(edited, written)
	if unknown != "" || restored["appium:webDriverAgentUrl"] != "http://Janes-iPad.local:8200/wda" {
		t.Fatalf("restored %v %q", restored, unknown)
	}
	if _, unknown := RestoreCapabilities(edited); unknown != "webDriverAgentUrl" {
		t.Fatalf("unknown %q", unknown)
	}
	for _, address := range []string{"http://127.0.0.1:8100", "http://localhost:8100", "http://[::1]:8100", "{{secret.WDA}}", "http://{{secret.HOST:name}}:8100"} {
		if got := MaskURLHost(address); got != address {
			t.Errorf("%s masked as %s", address, got)
		}
	}
	if got := MaskURLHost("http://[fe80::1]:8100"); got != "http://"+MaskDeviceText("fe80::1")+":8100" {
		t.Errorf("IPv6: %s", got)
	}
	cloud := map[string]any{"appium:webDriverAgentUrl": "http://10.0.0.7:8100"}
	if got := MaskCapabilities(Kobiton, cloud); got["appium:webDriverAgentUrl"] != "http://10.0.0.7:8100" {
		t.Errorf("cloud: %v", got)
	}
}
