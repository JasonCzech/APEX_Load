package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	_ "github.com/jasonczech/apexload/pkg/protocol/appium"
)

// A device observer script replays like any other: its Appium session opens
// with the script's capabilities (secrets resolved), its steps run on the
// device, and its transactions time them.
func TestReplayAppiumDeviceObserver(t *testing.T) {
	var mu sync.Mutex
	var capabilities map[string]any
	var commands, typed []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		commands = append(commands, r.Method+" "+r.URL.Path)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/session" && r.Method == http.MethodPost:
			capabilities = body["capabilities"].(map[string]any)["alwaysMatch"].(map[string]any)
			_, _ = w.Write([]byte(`{"value":{"sessionId":"s1","capabilities":{}}}`))
		case r.URL.Path == "/session/s1/element":
			_, _ = w.Write([]byte(`{"value":{"element-6066-11e4-a5d6-4a0f6f0ba3b9":"e1"}}`))
		case r.URL.Path == "/session/s1/element/e1/value":
			typed = append(typed, body["text"].(string))
			_, _ = w.Write([]byte(`{"value":null}`))
		case r.URL.Path == "/session/s1/element/e1/text":
			_, _ = w.Write([]byte(`{"value":"3 results"}`))
		default:
			_, _ = w.Write([]byte(`{"value":null}`))
		}
	}))
	defer server.Close()
	script := &dsl.Script{
		Name:     "SearchAuth on a simulator",
		Protocol: "appium",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL:    server.URL,
			Capabilities: map[string]any{"platformName": "iOS", "appium:udid": "{{secret.SIMULATOR_UDID}}"},
		}},
		Actions: []dsl.Action{
			{Name: "Start Search", Type: "source_transaction", Params: map[string]any{"function": "lr_start_transaction", "args": []any{"Search"}}},
			{Name: "Query", Type: "appium_type", Target: "searchField", Value: "{{var.term}}"},
			// This server has no screen to read: the tap is timed as before.
			{Name: "Go", Type: "appium_tap", Target: "Search", Params: map[string]any{"settle": "none"}},
			{Name: "Results", Type: "appium_wait", Target: "resultsList", Params: map[string]any{"text": "results"}},
			{Name: "End Search", Type: "source_transaction", Params: map[string]any{"function": "lr_end_transaction", "args": []any{"Search"}}},
		},
	}
	if issues := dsl.ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("issues = %v", issues)
	}
	report, err := ReplayScript(context.Background(), script, ReplayOptions{
		IgnoreThinkTime: true,
		Variables:       map[string]string{"term": "acme"},
		SecretResolver: SecretResolverFunc(func(name string) (string, bool) {
			return "9E41B418-1930-45E6-B444-072070DF69B4", name == "SIMULATOR_UDID"
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Success {
		t.Fatalf("replay failed: %s", report.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if capabilities["appium:udid"] != "9E41B418-1930-45E6-B444-072070DF69B4" || strings.Join(typed, ",") != "acme" {
		t.Fatalf("capabilities = %v, typed %v", capabilities, typed)
	}
	var steps []string
	for _, event := range report.Events {
		if !event.Success {
			t.Fatalf("event %s failed: %+v", event.ActionName, event)
		}
		steps = append(steps, event.ActionType+":"+event.ActionName)
	}
	joined := strings.Join(steps, ",")
	for _, want := range []string{"appium_type:Query", "appium_tap:Go", "appium_wait:Results"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("events %s miss %s", joined, want)
		}
	}
	if !strings.Contains(strings.Join(commands, ","), "DELETE /session/s1") {
		t.Fatalf("the session was not closed: %v", commands)
	}
}

// A debug replay leaves a device step's settle overhead out of the
// transaction around it, as a load run does.
func TestReplayAppiumTransactionExcludesSettleOverhead(t *testing.T) {
	var mu sync.Mutex
	clicked := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/session" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"value":{"sessionId":"s1","capabilities":{}}}`))
		case r.URL.Path == "/session/s1/element":
			_, _ = w.Write([]byte(`{"value":{"element-6066-11e4-a5d6-4a0f6f0ba3b9":"e1"}}`))
		case r.URL.Path == "/session/s1/element/e1/click":
			clicked = true
			_, _ = w.Write([]byte(`{"value":null}`))
		case r.URL.Path == "/session/s1/source":
			// Each read takes 100 ms; the next screen shows from the first
			// read after the tap, then must hold for the 400 ms window.
			time.Sleep(100 * time.Millisecond)
			if clicked {
				_, _ = w.Write([]byte(`{"value":"<results/>"}`))
			} else {
				_, _ = w.Write([]byte(`{"value":"<list/>"}`))
			}
		default:
			_, _ = w.Write([]byte(`{"value":null}`))
		}
	}))
	defer server.Close()
	hubCorrection := false
	script := &dsl.Script{
		Name:     "Settled tap",
		Protocol: "appium",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL:    server.URL,
			Capabilities: map[string]any{"platformName": "iOS"},
			Timing:       dsl.AppiumTimingConfig{StableMs: 400, HubCorrection: &hubCorrection},
		}},
		Actions: []dsl.Action{
			{Name: "Start Search", Type: "source_transaction", Params: map[string]any{"function": "lr_start_transaction", "args": []any{"Search"}}},
			// No end marker: the replay closes the transaction at its end,
			// which reports the transaction's time as an event.
			{Name: "Go", Type: "appium_tap", Target: "Search"},
		},
	}
	report, err := ReplayScript(context.Background(), script, ReplayOptions{IgnoreThinkTime: true})
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	var tap, search float64
	for _, event := range report.Events {
		switch event.ActionName {
		case "Go":
			tap = event.DurationMs
		case "Search":
			search = event.DurationMs
		}
	}
	// The step reads its screen about six times (baseline, then until the
	// next screen held 400 ms): about 600 ms of wall time, of which the
	// first read after the tap, about 100 ms, is the step's.
	if tap <= 0 || tap > 300 || search <= 0 || search > tap+150 {
		t.Fatalf("tap %.0f ms, Search transaction %.0f ms, want both about the first read after the tap", tap, search)
	}
}
