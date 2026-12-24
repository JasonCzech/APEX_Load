package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// iPadServer is an Appium server with one XCUITest session: Orders is on
// the screen from the start, CartItems once CartButton was tapped, and every
// tap changes the screen. One that refuses knows neither the settings nor
// the short screen read, as a device cloud may.
func iPadServer(t *testing.T, refuses bool) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	taps, cartOpen := 0, false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		reply := func(status int, value any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"value": value})
		}
		screen := fmt.Sprintf("<AppiumAUT taps='%d'/>", taps)
		switch {
		case r.URL.Path == "/session" && r.Method == http.MethodPost:
			reply(http.StatusOK, map[string]any{"sessionId": "s1", "capabilities": map[string]any{"platformName": "iOS", "automationName": "XCUITest", "deviceName": "iPad"}})
		case r.URL.Path == "/session/s1/appium/settings" && !refuses:
			reply(http.StatusOK, map[string]any{"waitForIdleTimeout": 10, "animationCoolOffTimeout": 2})
		case r.URL.Path == "/session/s1/appium/settings", body["script"] == "mobile: source" && refuses:
			reply(http.StatusNotFound, map[string]any{"error": "unknown command", "message": "not supported here"})
		case body["script"] == "mobile: source", r.URL.Path == "/session/s1/source":
			reply(http.StatusOK, screen)
		case r.URL.Path == "/session/s1/element":
			if name, _ := body["value"].(string); name != "CartItems" || cartOpen {
				reply(http.StatusOK, map[string]any{"element-6066-11e4-a5d6-4a0f6f0ba3b9": name})
				return
			}
			reply(http.StatusNotFound, map[string]any{"error": "no such element", "message": "An element could not be located"})
		case strings.HasSuffix(r.URL.Path, "/click"):
			taps++
			cartOpen = cartOpen || path.Base(path.Dir(r.URL.Path)) == "CartButton"
			reply(http.StatusOK, nil)
		default:
			reply(http.StatusOK, nil)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// The timing marks of an iPad session keep their names from the Appium
// protocol through the engine to the archive's step rows, its SLA verdict
// and the run report.
func TestIPadTimingMarksReachTheArchive(t *testing.T) {
	for name, refuses := range map[string]bool{"settings and short read": false, "refused": true} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
			t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
			threshold, off := 60000.0, false
			archive, err := newRunArchiveWriter(&ManagedTest{ID: "ipad-run", Name: "iPad run"}, RunArchiveProvenance{Groups: []TestGroup{{
				Name: "Mobile", Protocol: "appium", Role: GroupRoleObserver, VUsers: 1,
				ResolvedTransactionSLA: &dsl.ResolvedTransactionSLAPolicy{DefaultThresholdMs: &threshold, DefaultRequiredMetPct: 95},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			script := &dsl.Script{
				ID: "ipad", Name: "iPad", Protocol: "appium",
				Config: dsl.ScriptConfig{
					Appium: dsl.AppiumConfig{
						ServerURL:    iPadServer(t, refuses).URL,
						Capabilities: map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest"},
						Timing:       dsl.AppiumTimingConfig{StableMs: 60, HubCorrection: &off},
					},
					RunLogic: dsl.RunLogicConfig{Iterations: 1, AutoTransactions: "per_action"},
				},
				Actions: []dsl.Action{
					{Name: "Open list", Type: "appium_tap", Target: "ListButton", Params: map[string]any{"ready": "Orders"}},
					{Name: "Open cart", Type: "appium_tap", Target: "CartButton", Params: map[string]any{"ready": "CartItems"}},
					{Name: "Next page", Type: "appium_tap", Target: "NextButton"},
				},
			}
			run, err := engine.NewMultiGroup(engine.MultiGroupConfig{Duration: 20 * time.Second, Groups: []engine.GroupConfig{{Name: "Mobile", Script: script, VUsers: 1, ResultSink: archive, RunID: "ipad-run"}}})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			if _, err := run.Run(ctx); err != nil {
				t.Fatal(err)
			}
			record, err := archive.Finalize("COMPLETE", time.Now().UTC(), "", false, false, nil)
			if err != nil {
				t.Fatal(err)
			}

			steps, err := buildDeviceSessionSteps(ctx, record, "Mobile", 0)
			if err != nil || len(steps.Steps) != 3 {
				t.Fatalf("steps %+v, %v", steps, err)
			}
			list, cart, next := steps.Steps[0], steps.Steps[1], steps.Steps[2]
			for _, row := range steps.Steps {
				if !row.Success || row.CommandMs == nil || row.IdleWaitIncluded != refuses {
					t.Fatalf("%s: %+v", row.Name, row)
				}
			}
			if !list.ReadyBeforeTap || list.ReadyAtFirstLook || list.UIMs != nil || list.ResolutionMs != nil || list.Transition != protocol.DeviceTransitionNotTimed {
				t.Fatalf("a screen that was there: %+v", list)
			}
			if cart.ReadyBeforeTap || !cart.ReadyAtFirstLook || cart.UIMs == nil || cart.ResolutionMs == nil || *cart.ResolutionMs > *cart.UIMs || cart.Transition != protocol.DeviceTransitionSingle || cart.ScreenRead != "" {
				t.Fatalf("a screen the first look found: %+v", cart)
			}
			if next.UIMs == nil || next.ReadyBeforeTap || next.ReadyAtFirstLook || (next.ScreenRead == protocol.DeviceScreenReadFull) != refuses {
				t.Fatalf("a stable step: %+v", next)
			}

			report, err := buildRunArchiveReport(record)
			if err != nil {
				t.Fatal(err)
			}
			judged := map[string]int64{}
			for _, result := range report.Manifest.TransactionResponseTimeSLAResults {
				judged[result.Transaction] = result.EligibleSuccessCount
			}
			if judged["Open list"] != 0 || judged["Open cart"] != 1 || judged["Next page"] != 1 {
				t.Fatalf("judged %v", judged)
			}
			if report.DeviceExperience == nil {
				t.Fatal("no device experience section")
			}
			timed := map[string]DeviceExperienceTiming{}
			for _, timing := range report.DeviceExperience.Timings {
				timed[timing.Step] = timing
			}
			if timed["Open list"].ReadyBeforeTap != 1 || timed["Open list"].UIP95Ms != nil || timed["Open cart"].UIP95Ms == nil {
				t.Fatalf("timings %+v", report.DeviceExperience.Timings)
			}
			warned := slices.ContainsFunc(report.Completeness.Findings, func(finding RunArchiveCompletenessFinding) bool {
				return finding.Dimension == "device_timing" && strings.Contains(finding.Message, protocol.WarningIdleWaitIncluded) && strings.HasPrefix(finding.Message, "2 device step runs")
			})
			if warned != refuses {
				t.Fatalf("findings %+v", report.Completeness.Findings)
			}
		})
	}
}
