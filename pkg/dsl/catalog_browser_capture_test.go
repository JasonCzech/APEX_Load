package dsl

import (
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/protocol/browsercontract"
)

// har_capture_policy is the runtime's legacy alias of har_capture: no editor
// offers it, and every option either field lists keeps its capture meaning.
func TestBrowserHARCaptureCatalogOptionsKeepTheirRuntimeMeaning(t *testing.T) {
	policy := catalogEntry(t, "config.browser.har_capture_policy")
	if len(policy.Scopes) != 0 {
		t.Fatalf("har_capture_policy is editable in %v; it is a legacy alias of har_capture", policy.Scopes)
	}
	if policy.Default != nil {
		t.Fatalf("har_capture_policy Default = %v; a default would override har_capture", policy.Default)
	}
	for _, path := range []string{"config.browser.har_capture", "config.browser.har_capture_policy"} {
		meta := catalogEntry(t, path)
		if !slices.Equal(meta.Options, browsercontract.HARCaptureModes) {
			t.Errorf("%s options %v, want %v", path, meta.Options, browsercontract.HARCaptureModes)
		}
		for _, option := range meta.Options {
			script := &Script{Protocol: "browser"}
			script.Config.Browser.HARCapture = "always"
			if path == "config.browser.har_capture" {
				script.Config.Browser.HARCapture = option
			} else {
				script.Config.Browser.HARCapturePolicy = option
			}
			if got := EffectiveBrowserHARCapturePolicy(script); got != option {
				t.Errorf("%s=%q: effective HAR capture %q", path, option, got)
			}
		}
	}
}

func TestBrowserCaptureValuesOutsideTheRuntimeVocabularyAreReported(t *testing.T) {
	for _, tc := range []struct {
		set  func(*BrowserConfig)
		path string
	}{
		{func(b *BrowserConfig) { b.HARCapturePolicy = "full" }, "config.browser.har_capture_policy"},
		{func(b *BrowserConfig) { b.HARCapturePolicy = "redacted" }, "config.browser.har_capture_policy"},
		{func(b *BrowserConfig) { b.HARCapture = "headers_only" }, "config.browser.har_capture"},
		{func(b *BrowserConfig) { b.CaptureScreenshots = "every_step" }, "config.browser.capture_screenshots"},
	} {
		script := &Script{Name: "browser", Protocol: "browser"}
		tc.set(&script.Config.Browser)
		if !slices.ContainsFunc(validateBrowserConfigIssues(script), func(issue string) bool { return strings.HasPrefix(issue, tc.path+" ") }) {
			t.Errorf("%s: no validation issue for %+v", tc.path, script.Config.Browser)
		}
	}
	// Legacy spellings stored scripts and templates carry still validate.
	for _, value := range []string{"always", "on_failure", "none", "Per_Action"} {
		script := &Script{Name: "browser", Protocol: "browser"}
		script.Config.Browser.CaptureScreenshots = value
		for _, issue := range validateBrowserConfigIssues(script) {
			if strings.HasPrefix(issue, "config.browser.capture_screenshots") {
				t.Errorf("legacy capture_screenshots %q rejected: %s", value, issue)
			}
		}
	}
}

func TestBrowserCatalogSelectsListTheRuntimeVocabulary(t *testing.T) {
	if got := catalogEntry(t, "config.browser.capture_screenshots").Options; !slices.Equal(got, browsercontract.ScreenshotCapturePolicies) {
		t.Errorf("capture_screenshots options %v, want %v", got, browsercontract.ScreenshotCapturePolicies)
	}
	devices := []string{""}
	for _, device := range browsercontract.ListDevices() {
		devices = append(devices, device.Name)
	}
	device := catalogEntry(t, "config.browser.device_profile")
	if device.Type != ConfigFieldTypeSelect || !slices.Equal(device.Options, devices) {
		t.Errorf("device_profile = %s %v, want select %v", device.Type, device.Options, devices)
	}
	if engine := catalogEntry(t, "config.browser.engine").Options; slices.Contains(engine, "firefox") {
		t.Errorf("browser engine options %v offer firefox, which validation rejects", engine)
	}
}
