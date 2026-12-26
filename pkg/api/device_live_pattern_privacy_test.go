package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A live error pattern leaves the run's page: the admin support bundle copies
// it and the incident journal stores its signature. For a failed row of a
// device script it therefore holds APEX's own short reason, as a report does,
// and never the driver's words, which can name the device.
func TestLiveErrorPatternsOfDeviceRowsLeaveTheDriversWordsOut(t *testing.T) {
	const udid, name, serial = "00008112-000A1C2E3F4B501E", "Jo's iPad", "F9FXK2ABCD12"
	driver := "Unknown device or simulator UDID: " + udid + " (" + name + ", " + serial + ")"
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	live := &LiveMetrics{Timestamp: now, SampleWindowSeconds: 1, Transactions: map[string]*TxMetrics{
		"Device session": {Name: "Device session", Errors: 1, DependencyType: "appium", LastErrorDependencyType: "appium", LastErrorAt: now,
			LastErrorMessage: "start the appium session: appium POST /session: " + driver + " (after 2s)"},
		"Open order": {Name: "Open order", Errors: 4, DependencyType: "appium", LastErrorDependencyType: "appium", P99Ms: 15000, AvgMs: 15000, LastErrorAt: now,
			LastErrorMessage: "appium no such element: An element could not be located on " + name + " " + udid},
		"session renewal": {Name: "session renewal", Errors: 2, DependencyType: "appium", LastErrorDependencyType: "appium", LastErrorAt: now,
			LastErrorMessage: "session_lost: could not reopen the appium session (attempt 2): start the appium session: appium POST /session: " + driver},
		"Checkout": {Name: "Checkout", Errors: 3, DependencyType: "appium", LastErrorDependencyType: "appium", P99Ms: 900, AvgMs: 900, LastErrorAt: now,
			LastErrorMessage: "something the driver said about " + serial},
		"GET /home": {Name: "GET /home", Errors: 5, DependencyType: "http", LastErrorDependencyType: "http", LastStatusCode: 503, P99Ms: 20, AvgMs: 20, LastErrorAt: now,
			LastErrorMessage: "upstream said: device " + udid + " not ready"},
	}}
	patterns := updateLiveErrorPatterns(nil, live, "run-1")
	if len(patterns) != 5 {
		t.Fatalf("%d patterns, want 5", len(patterns))
	}
	var http, session, step bool
	for signature, pattern := range patterns {
		text := signature + "\n" + pattern.Signature + "\n" + pattern.Sample
		if len(pattern.Actions) == 1 && pattern.Actions[0] == "GET /home" {
			// Another protocol's pattern is as it was.
			http = pattern.Sample == "upstream said: device "+udid+" not ready"
			continue
		}
		for _, secret := range []string{udid, name, serial, "Unknown device"} {
			if strings.Contains(text, secret) {
				t.Errorf("pattern of %v holds %q: %s", pattern.Actions, secret, text)
			}
		}
		switch pattern.Actions[0] {
		case "Device session":
			session = strings.HasPrefix(pattern.Sample, deviceNotOpened)
		case "Open order":
			step = pattern.Sample != "" && !strings.HasPrefix(pattern.Sample, deviceNotOpened)
		case "session renewal":
			if !strings.HasPrefix(pattern.Sample, deviceNotReopened) {
				t.Errorf("renewal pattern: %q", pattern.Sample)
			}
		}
	}
	if !http || !session || !step {
		t.Fatalf("http unchanged %v, session reason %v, step reason %v: %+v", http, session, step, patterns)
	}

	// What the incident journal stores of the patterns.
	live.ErrorPatterns = nil
	for _, pattern := range patterns {
		if pattern.Actions[0] != "GET /home" {
			live.ErrorPatterns = append(live.ErrorPatterns, *pattern)
		}
	}
	for i := range live.ErrorPatterns {
		live.ErrorPatterns[i].Count = 3
	}
	alerts, err := json.Marshal(advisoryDiagnosticAlerts(live))
	if err != nil {
		t.Fatal(err)
	}
	if len(live.ErrorPatterns) != 4 || !strings.Contains(string(alerts), "error_pattern") {
		t.Fatalf("no pattern alert: %s", alerts)
	}
	for _, secret := range []string{udid, name, serial} {
		if strings.Contains(string(alerts), secret) {
			t.Errorf("incident alerts hold %q: %s", secret, alerts)
		}
	}
}

// A script's own step named like the engine's session row has a duration: it
// is a step that failed, not a session that did not open.
func TestLiveErrorPatternOfAStepNamedDeviceSession(t *testing.T) {
	tx := &TxMetrics{Name: "Device session", Errors: 1, DependencyType: "appium", LastErrorDependencyType: "appium", P99Ms: 420, AvgMs: 420,
		LastErrorMessage: "appium no such element: An element could not be located"}
	if got := liveErrorPatternSource("Device session", tx); strings.HasPrefix(got, deviceNotOpened) {
		t.Fatalf("a failed step read as a session that did not open: %q", got)
	}
}

// A transaction of a script can have the engine's name and hold a step that
// was not timed: its zero times are no sign of a session that did not open.
func TestLiveErrorPatternOfANotTimedTransactionNamedDeviceSession(t *testing.T) {
	collector := engine.NewMetricsCollector(10)
	collector.Start(time.Hour)
	collector.Record(&protocol.Result{Group: "iPad", ActionName: "Device session", BusinessTransaction: true, DependencyType: "appium", Duration: time.Second,
		ErrorMessage: "appium no such element: An element could not be located", PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionNotTimed}})
	live := liveOfCollector(t, collector)
	if tx := live.Transactions["Device session"]; tx == nil || tx.NotTimed != 1 || tx.P99Ms != 0 {
		t.Fatalf("row %+v, want one that was not timed", tx)
	}
	for _, pattern := range updateLiveErrorPatterns(nil, live, "run-1") {
		if want := deviceStepDriverError + "no such element"; pattern.Sample != want {
			t.Fatalf("pattern %q, want %q", pattern.Sample, want)
		}
	}
}

func liveOfCollector(t *testing.T, collector *engine.MetricsCollector) *LiveMetrics {
	t.Helper()
	collector.Stop()
	snapshot, ok := collector.LatestSnapshot()
	if !ok {
		t.Fatal("no snapshot")
	}
	return buildLiveMetricsFromSnapshot(snapshot, nil)
}

const (
	liveDeviceUDID   = "00008112-000A1C2E3F4B501E"
	liveDeviceName   = "Jo's iPad"
	liveDeviceSerial = "F9FXK2ABCD12"
	liveDeviceWords  = " on " + liveDeviceName + " (" + liveDeviceUDID + ", " + liveDeviceSerial + ")"
)

func requireNoLiveDeviceWords(t *testing.T, where, text string) {
	t.Helper()
	// JSON writes the apostrophe of the name as it is or escaped.
	for _, secret := range []string{liveDeviceUDID, liveDeviceName, "s iPad", liveDeviceSerial} {
		if strings.Contains(text, secret) {
			t.Errorf("%s holds %q: %s", where, secret, text)
		}
	}
}

// supportBundleFor asks the support endpoint for a report and gives the
// diagnostic bundle that it stored.
func supportBundleFor(t *testing.T, server *Server, reference string) (*SupportDiagnosticBundle, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"bug","title":"iPad failed","description":"Need help","attach_diagnostics":true,`+reference+`}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated {
		t.Fatalf("support request: %d %s", resp.Code, resp.Body.String())
	}
	var created CreateSupportRequestResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	stored, err := server.store.(storage.AdminSupportRequestStore).GetAdminSupportRequest(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	return parseStoredSupportDiagnosticBundle(stored.DiagnosticBundleJSON), stored.DiagnosticBundleJSON
}

func newDeviceSupportServer(t *testing.T) *Server {
	t.Helper()
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	configureReadyAdminSupport(t, server, newMockEntraAndTeamsHarness(t), false)
	seedTestProject(t, server, "proj-ipad")
	return server
}

// A load group and the iPad group can have steps and transactions of one name.
// The window's row then covers both, and only the failed row's own dependency
// says whose error the pattern holds.
func TestLiveErrorPatternsOfANameThatALoadGroupAndTheIPadShare(t *testing.T) {
	const webError = "upstream order service said no"
	now := time.Now().UTC().Truncate(time.Millisecond)
	row := func(group, name, dependency, said string) *protocol.Result {
		return &protocol.Result{Group: group, ActionName: name, BusinessTransaction: true, DependencyType: dependency,
			StartTime: now, Duration: 40 * time.Millisecond, Success: said == "", ErrorMessage: said}
	}
	// The failed row is neither always first nor always last.
	var rows []*protocol.Result
	for range 3 {
		rows = append(rows,
			row("Web", "Checkout", "http", ""),
			row("iPad", "Checkout", "appium", "appium unknown error: could not tap"+liveDeviceWords),
			row("Web", "Checkout", "http", ""),
			// The other way round: the web group's failures, one of them made by
			// the engine and without a dependency, beside the iPad's passes.
			row("iPad", "Pay", "appium", ""),
			row("Web", "Pay", "http", webError),
			row("iPad", "Search", "appium", ""),
			row("Web", "Search", "", webError+" to the search"),
		)
	}

	batch := generatorrpc.MetricsBatch{TimestampUnixMs: now.UnixMilli(), WindowMs: 1000}
	types := map[string]string{"Checkout": "multiple", "Pay": "multiple", "Search": "appium"}
	aggregates := map[string]*generatorrpc.MetricAggregate{}
	for _, result := range rows {
		batch.Transactions = append(batch.Transactions, generatorrpc.TransactionMetric{Name: result.ActionName, Group: result.Group, StartTimeUnixMs: now.UnixMilli(),
			DurationMs: 40, Success: result.Success, ErrorMessage: result.ErrorMessage, DependencyType: result.DependencyType})
		aggregate := aggregates[result.ActionName]
		if aggregate == nil {
			aggregate = &generatorrpc.MetricAggregate{Name: result.ActionName, DependencyType: types[result.ActionName], AvgMs: 40, P99Ms: 40}
			aggregates[result.ActionName] = aggregate
		}
		aggregate.Count++
		if !result.Success {
			aggregate.Errors++
		}
	}
	aggregated := batch
	fleet := generatorrpc.MetricAggregate{Name: "fleet", Count: int64(len(rows)), Errors: 9, AvgMs: 40, P99Ms: 40}
	aggregated.FleetMetrics = &fleet
	for _, aggregate := range aggregates {
		aggregated.TransactionMetrics = append(aggregated.TransactionMetrics, *aggregate)
	}
	// Too many names in the window: every row is in the overflow series.
	overflow := batch
	overflow.FleetMetrics = &generatorrpc.MetricAggregate{Name: "fleet", Count: 6, Errors: 3, AvgMs: 40, P99Ms: 40}
	overflow.TransactionMetrics = []generatorrpc.MetricAggregate{{Name: distributedOverflowSeries, DependencyType: "multiple", Count: 6, Errors: 3, AvgMs: 40, P99Ms: 40}}
	overflow.Transactions = batch.Transactions[:2]

	local := func(t *testing.T) *LiveMetrics {
		collector := engine.NewMetricsCollector(len(rows))
		collector.Start(time.Hour)
		for _, result := range rows {
			collector.Record(result)
		}
		return liveOfCollector(t, collector)
	}
	distributed := func(batch generatorrpc.MetricsBatch) func(*testing.T) *LiveMetrics {
		return func(*testing.T) *LiveMetrics {
			return buildLiveMetricsFromDistributedBatch(&ManagedTest{ID: "run"}, batch, 0, nil)
		}
	}
	plain := deviceStepDriverError + "unknown error"
	all := map[string]string{"Checkout": plain, "Pay": webError, "Search": webError + " to the search"}
	for _, path := range []struct {
		name  string
		live  func(*testing.T) *LiveMetrics
		want  map[string]string
		types map[string]string
	}{
		{"local", local, all, types},
		{"distributed rows", distributed(batch), all, types},
		{"distributed aggregates", distributed(aggregated), all, types},
		{"distributed overflow", distributed(overflow), map[string]string{distributedOverflowSeries: plain}, map[string]string{distributedOverflowSeries: "multiple"}},
	} {
		t.Run(path.name, func(t *testing.T) {
			server := newDeviceSupportServer(t)
			run := &ManagedTest{ID: "run-ipad", ProjectID: "proj-ipad", Name: "iPad run", Status: "RUNNING", CreatedAt: now, Groups: []TestGroup{
				{Name: "Web", Protocol: "http", script: &dsl.Script{Name: "Web", ProjectID: "proj-ipad", Protocol: "http"}},
				{Name: "iPad", Protocol: "appium", script: &dsl.Script{Name: "iPad", ProjectID: "proj-ipad", Protocol: "appium"}},
			}}
			server.runner.mu.Lock()
			server.runner.tests[run.ID] = run
			server.runner.mu.Unlock()
			live := path.live(t)
			for name, want := range path.types {
				if tx := live.Transactions[name]; tx == nil || tx.DependencyType != want {
					t.Fatalf("%s: %+v, want the window's dependency %q", name, tx, want)
				}
			}
			server.runner.publishLiveMetrics(run, live, nil)

			server.runner.mu.RLock()
			installed := run.LiveMetrics
			server.runner.mu.RUnlock()
			got := map[string]string{}
			for _, pattern := range installed.ErrorPatterns {
				got[strings.Join(pattern.Actions, ",")] = pattern.Sample
				if pattern.Count != 3 {
					t.Errorf("%v: %d errors, want 3", pattern.Actions, pattern.Count)
				}
			}
			for name, want := range path.want {
				if got[name] != want {
					t.Errorf("pattern of %s: %q, want %q", name, got[name], want)
				}
			}
			patterns, err := json.Marshal(installed.ErrorPatterns)
			if err != nil {
				t.Fatal(err)
			}
			requireNoLiveDeviceWords(t, "the live patterns", string(patterns))

			alerts := advisoryDiagnosticAlerts(installed)
			if len(alerts) != len(path.want) {
				t.Errorf("%d alerts, want %d", len(alerts), len(path.want))
			}
			journal, err := json.Marshal(alerts)
			if err != nil {
				t.Fatal(err)
			}
			requireNoLiveDeviceWords(t, "the incident alerts", string(journal))

			bundle, stored := supportBundleFor(t, server, `"test_id":"run-ipad"`)
			if bundle == nil || bundle.RunDiagnostics == nil || len(bundle.RunDiagnostics.RecentErrors) != len(path.want) {
				t.Fatalf("no recent errors in the bundle: %s", stored)
			}
			requireNoLiveDeviceWords(t, "the support bundle", stored)
			for _, recent := range bundle.RunDiagnostics.RecentErrors {
				if want := path.want[recent.Action]; recent.Error != want {
					t.Errorf("bundle: %s: %q, want %q", recent.Action, recent.Error, want)
				}
			}
		})
	}
}

// The support bundle leaves APEX with the errors of a debug session. For a
// device script they are APEX's own reasons; the debugger keeps the full text.
func TestSupportBundleOfADeviceDebugSessionLeavesTheDriversWordsOut(t *testing.T) {
	step := "appium no such element: An element could not be located" + liveDeviceWords
	refused := "start the appium session: appium session not created: Unknown device or simulator UDID: '" + liveDeviceUDID + "'" + liveDeviceWords
	for _, tc := range []struct {
		name, protocol, said string
		events               []string
		want                 string
		wantEvents           []string
	}{
		{"no session", "appium", "protocol init: " + refused, nil, deviceNotOpened + deviceNotFound, nil},
		{"failed steps", "appium", step, []string{step, "the driver said" + liveDeviceWords, "timeout: no element matched accessibility id \"" + liveDeviceName + "\" within 15s"},
			deviceStepDriverError + "no such element",
			[]string{"Tap: " + deviceStepDriverError + "no such element", "Tap: " + deviceStepFailed, "Tap: no element matched within 15s"}},
		{"lost session", "appium", "prepare replay iteration: session_lost: could not reopen the appium session (attempt 1): " + refused, nil, deviceNotReopened + deviceNotFound, nil},
		{"next iteration", "appium", "prepare replay iteration: appium GET /status:" + liveDeviceWords, nil, "the next iteration could not be prepared", nil},
		{"own error", "appium", "data source init: open users.csv: no such file", nil, "data source init: open users.csv: no such file", nil},
		{"stopped", "appium", "replay stopped after action failure", nil, "replay stopped after action failure", nil},
		{"lost lead", "appium", errNotExecutionLeader.Error(), nil, errNotExecutionLeader.Error(), nil},
		{"orphaned worker", "appium", "replay worker ignored cancellation past the abandon grace period; session orphaned and its lease force-released", nil, "replay worker ignored cancellation past the abandon grace period; session orphaned and its lease force-released", nil},
		{"retention", "appium", "Debugger session pruned after retention window", nil, "Debugger session pruned after retention window", nil},
		{"session cap", "appium", "Debugger session pruned to enforce session cap", nil, "Debugger session pruned to enforce session cap", nil},
		{"idle", "appium", "Debugger session stopped after idle timeout", nil, "Debugger session stopped after idle timeout", nil},
		{"slow secret store", "appium", "inspect script secret references: project secret resolution exceeded its overall deadline: context deadline exceeded", nil, "inspect script secret references: project secret resolution exceeded its overall deadline: context deadline exceeded", nil},
		{"too many secrets", "appium", "prepare runtime secret redaction: resolved secrets exceed the runtime redaction raw-value limit", nil, "prepare runtime secret redaction: resolved secrets exceed the runtime redaction raw-value limit", nil},
		{"too many to mask", "appium", "prepare debugger secret masking: resolved secrets exceed the runtime redaction raw-value limit", nil, "prepare debugger secret masking: resolved secrets exceed the runtime redaction raw-value limit", nil},
		{"missing secret", "appium", "inspect script secret references: required project secret(s) are not configured: GONE" + liveDeviceWords, nil, "inspect script secret references: required project secret(s) are not configured", nil},
		{"secret references", "appium", "inspect script secret references: it quotes" + liveDeviceWords, nil, "inspect script secret references failed", nil},
		{"import credentials", "appium", "inspect retained import credentials: it quotes" + liveDeviceWords, nil, "inspect retained import credentials failed", nil},
		{"redaction rule", "appium", "redaction config: it quotes" + liveDeviceWords, nil, "redaction config failed", nil},
		{"browser identity", "appium", "browser session identity: it quotes" + liveDeviceWords, nil, "browser session identity failed", nil},
		{"isolated tables", "appium", "initialize isolated replay tables: it quotes" + liveDeviceWords, nil, "initialize isolated replay tables failed", nil},
		{"step references", "appium", "replay stopped after action failure", []string{
			"unresolved secret reference(s) secret." + liveDeviceName + ": refusing to run with placeholder values (set X=true to override)",
			"unresolved file asset reference(s) file." + liveDeviceName + ": refusing to run with placeholder values (upload or attach the referenced file asset, or set X=true to override)",
		}, "replay stopped after action failure", []string{"Tap: a secret of the step has no value", "Tap: a file of the step is missing"}},
		{"driver quotes APEX", "appium", "appium unknown error: redaction config: " + liveDeviceWords, []string{"appium unknown error: unresolved secret reference(s) " + liveDeviceWords},
			deviceStepDriverError + "unknown error", []string{"Tap: " + deviceStepDriverError + "unknown error"}},
		{"no error", "appium", "", nil, "", nil},
		{"web", "http", "protocol init: proxy said no", []string{"upstream said no"}, "protocol init: proxy said no", []string{"Tap: upstream said no"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newDeviceSupportServer(t) // One user may send only a few requests.
			id := "dbg-" + strings.ReplaceAll(tc.name, " ", "-")
			session := &ScriptDebugSession{ID: id, ProjectID: "proj-ipad", Protocol: tc.protocol, Status: ScriptDebugFailed, Error: tc.said}
			if tc.events != nil {
				session.FinalReport = &engine.ReplayReport{}
				for _, said := range tc.events {
					session.FinalReport.Events = append(session.FinalReport.Events, engine.ReplayActionEvent{ActionName: "Tap", ErrorMessage: said})
				}
			}
			server.scriptDebug.mu.Lock()
			server.scriptDebug.sessions[id] = session
			server.scriptDebug.mu.Unlock()
			server.recordReplaySupportRedaction(id, &dsl.Script{Name: "iPad", ProjectID: "proj-ipad", Protocol: tc.protocol}, nil, nil, nil, nil)

			bundle, stored := supportBundleFor(t, server, `"replay_session_id":"`+id+`"`)
			if bundle == nil || bundle.ReplayDiagnostics == nil {
				t.Fatalf("no replay diagnostics: %s", stored)
			}
			requireNoLiveDeviceWords(t, "the support bundle", stored)
			if got := bundle.ReplayDiagnostics.Error; got != tc.want {
				t.Errorf("error %q, want %q", got, tc.want)
			}
			if got, want := strings.Join(bundle.ReplayDiagnostics.FailedEvents, "\n"), strings.Join(tc.wantEvents, "\n"); got != want {
				t.Errorf("events %q, want %q", got, want)
			}
		})
	}
}

// The engine's own errors keep their meaning as it really writes them.
func TestPlainDeviceDebugErrorOfTheEnginesOwnErrors(t *testing.T) {
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	script := func(url string) *dsl.Script {
		return &dsl.Script{Name: "own errors", Protocol: "http", Actions: []dsl.Action{{Name: "Open", Type: "http_request", Method: "GET", Target: url}}}
	}
	for name, tc := range map[string]struct {
		ctx    context.Context
		script *dsl.Script
		opts   engine.ReplayOptions
		want   string
	}{
		"redaction rule":  {context.Background(), script("http://127.0.0.1:1/"), engine.ReplayOptions{RedactionRules: []engine.RedactionRule{{Name: liveDeviceName, Pattern: "("}}}, "redaction config failed"},
		"isolated tables": {context.Background(), script("http://127.0.0.1:1/"), engine.ReplayOptions{LiveTableSeeds: make([]engine.LiveTableSandboxSeed, 5)}, "initialize isolated replay tables failed"},
		"missing secret":  {context.Background(), script("http://127.0.0.1:1/{{secret.GONE}}"), engine.ReplayOptions{}, deviceDebugNoSecret},
		"secret store":    {ended, script("http://127.0.0.1:1/{{secret.GONE}}"), engine.ReplayOptions{}, "inspect script secret references: project secret resolution exceeded its overall deadline: context canceled"},
	} {
		_, err := engine.ReplayScript(tc.ctx, tc.script, tc.opts)
		if err == nil {
			t.Errorf("%s: no error", name)
		} else if got := plainDeviceDebugError(err.Error()); got != tc.want {
			t.Errorf("%s: %q of %q, want %q", name, got, err, tc.want)
		}
	}
	// A secret without a value stops the session before its first step.
	report, err := engine.ReplayScript(context.Background(), script("http://127.0.0.1:1/{{file.gone}}"), engine.ReplayOptions{})
	if err != nil || report == nil || len(report.Events) == 0 {
		t.Fatalf("missing file: report %+v, error %v", report, err)
	}
	if got, want := plainDeviceDebugStepError(report.Events[0].ErrorMessage), "a file of the step is missing"; got != want {
		t.Errorf("missing file: %q of %q, want %q", got, report.Events[0].ErrorMessage, want)
	}
}
