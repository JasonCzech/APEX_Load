package browser

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// Every capture_screenshots value the catalog and the legacy spellings
// offer has the runtime effect its name states.
func TestScreenshotCapturePolicyDecidesAutomaticScreenshots(t *testing.T) {
	for _, tc := range []struct {
		policy                     string
		successCalls, failureCalls int
	}{
		{"", 0, 1},
		{"on_error", 0, 1},
		{"on_failure", 0, 1},
		{"per_action", 1, 1},
		{"always", 1, 1},
		{"off", 0, 0},
	} {
		for _, failed := range []bool{false, true} {
			page := &failingScreenshotPage{image: []byte("png")}
			b := &Browser{pwPage: page}
			if tc.policy != "" {
				b.applyConfigOverrides(map[string]any{"browser_capture_screenshots": tc.policy})
			}
			var actionErr error
			want := tc.successCalls
			if failed {
				actionErr = errors.New("primary action failure")
				want = tc.failureCalls
			}
			result := &protocol.Result{}
			b.finalizeActionResult(context.Background(), &protocol.Action{Type: "browser_click"}, result, actionErr, 0, 0, browserNetworkActionOwner{}, browserProcessSnapshot{}, time.Millisecond)
			if page.calls != want {
				t.Errorf("policy %q failed=%v: screenshot calls = %d, want %d", tc.policy, failed, page.calls, want)
			}
		}
	}
}

// A browser_screenshot step is captured whatever the automatic policy.
func TestScreenshotCaptureOffKeepsExplicitScreenshotSteps(t *testing.T) {
	page := &failingScreenshotPage{image: []byte("png")}
	b := &Browser{pwPage: page}
	b.applyConfigOverrides(map[string]any{"browser_capture_screenshots": "off"})
	result := &protocol.Result{}
	b.finalizeActionResult(context.Background(), &protocol.Action{Type: "browser_screenshot"}, result, nil, 0, 0, browserNetworkActionOwner{}, browserProcessSnapshot{}, time.Millisecond)
	if page.calls != 1 {
		t.Fatalf("explicit screenshot calls = %d, want 1", page.calls)
	}
}
