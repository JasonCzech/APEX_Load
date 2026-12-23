package appium_test

import (
	"context"
	"testing"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/protocol/appium"
)

// Each kind of device-step failure lands in its error class when the
// engine's own classifier reads the result this package produced, so a
// change to how the steps word their errors cannot move them silently (for
// example back into http_5xx, or out of session_lost).
func TestAppiumFailuresClassifyThroughTheEngine(t *testing.T) {
	step := func(t *testing.T, device *appium.Appium, action protocol.Action) *protocol.Result {
		t.Helper()
		result, err := device.Execute(context.Background(), &action)
		if err != nil {
			t.Fatalf("%s returned an error: %v", action.Type, err)
		}
		if result.Success {
			t.Fatalf("%s succeeded: %+v", action.Type, result)
		}
		return result
	}
	classOf := func(result *protocol.Result) string {
		return engine.ClassifyError(result.StatusCode, result.ErrorMessage, result.Success)
	}

	t.Run("element never appears", func(t *testing.T) {
		fake := appium.StartFakeDevice(t)
		result := step(t, fake.Device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(300)}})
		if got := classOf(result); got != engine.ErrorClassTimeout {
			t.Fatalf("class = %q for %q", got, result.ErrorMessage)
		}
	})
	t.Run("text never shows", func(t *testing.T) {
		fake := appium.StartFakeDevice(t)
		result := step(t, fake.Device, protocol.Action{Name: "Results", Type: "appium_wait", Target: "Search", Params: map[string]any{"text": "no match", "timeout_ms": float64(600)}})
		if got := classOf(result); got != engine.ErrorClassTimeout {
			t.Fatalf("class = %q for %q", got, result.ErrorMessage)
		}
	})
	t.Run("step without its script", func(t *testing.T) {
		fake := appium.StartFakeDevice(t)
		result := step(t, fake.Device, protocol.Action{Name: "Odd", Type: "appium_execute"})
		if got := classOf(result); got != engine.ErrorClassOther {
			t.Fatalf("class = %q for %q", got, result.ErrorMessage)
		}
	})
	// What real Appium servers answer, with status 500, for commands they
	// cannot carry out. None is an HTTP failure of the target, so none may
	// land in http_5xx.
	refusals := []struct {
		name, code, message, want string
	}{
		{name: "unknown mobile command", code: "unknown method", message: `Unknown mobile command "mobile: swipeUp". Only shell,execEmuConsoleCommand,dragGesture commands are supported.`, want: engine.ErrorClassOther},
		{name: "app cannot start", code: "unknown error", message: "An unknown server-side error occurred while processing the command. Original error: Cannot start the 'com.example.app' application.", want: engine.ErrorClassOther},
		{name: "command timed out on the device", code: "unknown error", message: "An unknown server-side error occurred while processing the command. Original error: Error executing adbExec. Original error: 'Command 'adb shell screencap' timed out after 20000ms'", want: engine.ErrorClassTimeout},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name, func(t *testing.T) {
			fake := appium.StartFakeDevice(t)
			fake.Refuse(refusal.code, refusal.message)
			result := step(t, fake.Device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
			if result.StatusCode != 0 {
				t.Fatalf("status = %d, want none", result.StatusCode)
			}
			if got := classOf(result); got != refusal.want {
				t.Fatalf("class = %q for %q, want %q", got, result.ErrorMessage, refusal.want)
			}
		})
	}
	t.Run("session ended", func(t *testing.T) {
		fake := appium.StartFakeDevice(t)
		fake.EndSession()
		result := step(t, fake.Device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
		if got := classOf(result); got != engine.ErrorClassSessionLost {
			t.Fatalf("class = %q for %q", got, result.ErrorMessage)
		}
		// The next step, before the session is renewed, is lost too.
		again := step(t, fake.Device, protocol.Action{Name: "Go", Type: "appium_tap", Target: "Search"})
		if got := classOf(again); got != engine.ErrorClassSessionLost {
			t.Fatalf("class after the loss = %q for %q", got, again.ErrorMessage)
		}
	})
	t.Run("automation server crashed", func(t *testing.T) {
		fake := appium.StartFakeDevice(t)
		fake.CrashAutomationServer()
		result := step(t, fake.Device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
		if got := classOf(result); got != engine.ErrorClassSessionLost {
			t.Fatalf("class = %q for %q", got, result.ErrorMessage)
		}
	})
	t.Run("server unreachable", func(t *testing.T) {
		fake := appium.StartFakeDevice(t)
		fake.StopServer()
		result := step(t, fake.Device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
		if got := classOf(result); got != engine.ErrorClassConnection {
			t.Fatalf("class = %q for %q", got, result.ErrorMessage)
		}
	})
}
