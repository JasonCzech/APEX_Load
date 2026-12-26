package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/protocol/appium"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// refusedSession is the row the engine writes for a session that did not open.
func refusedSession(vuser int, at time.Time) *TransactionEvent {
	return &TransactionEvent{Timestamp: at, Group: "app", VUserID: vuser, ActionName: metricSLADeviceSessionAction, Population: "action", Phase: "init",
		DependencyType: "appium", DependencyTarget: "hub.lab.local", ErrorMessage: "no device is free (after 30 s)"}
}

func TestRCADeviceSessionFailureRows(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(tx *TransactionEvent)
		want   bool
	}{
		"the engine's":           {func(*TransactionEvent) {}, true},
		"a step of the script":   {func(tx *TransactionEvent) { tx.Phase = "action" }, false},
		"another action of init": {func(tx *TransactionEvent) { tx.ActionName = "Log in" }, false},
		"another protocol's":     {func(tx *TransactionEvent) { tx.DependencyType = "http" }, false},
		"a success":              {func(tx *TransactionEvent) { tx.Success = true }, false},
		"an init step so called": {func(tx *TransactionEvent) { tx.DurationMs = 5000 }, false},
		"one that did not send": {func(tx *TransactionEvent) {
			tx.ProtocolEvidence = map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "none"}}
		}, false},
	} {
		row := refusedSession(1, exemplarFixtureStart)
		if tc.change(row); deviceSessionFailure(row) != tc.want {
			t.Errorf("%s", name)
		}
	}
}

func TestRCADeviceEvidence(t *testing.T) {
	at := func(s int) time.Time { return exemplarFixtureStart.Add(time.Duration(s) * time.Second) }
	step := func(vuser, s int, change ...func(*TransactionEvent)) *TransactionEvent {
		row := stepTimed(deviceRow(vuser, "", "Open search", fmt.Sprintf("Pixel %d", vuser)), -1, -1, 100)
		row.Timestamp, row.DurationMs = at(s), 1000
		for _, c := range change {
			c(row)
		}
		return row
	}
	failed := func(tx *TransactionEvent) { tx.Success, tx.ErrorMessage = false, "no such element" }
	silent := func(tx *TransactionEvent) {
		tx.Success, tx.ClientMetrics, tx.ErrorMessage = false, nil, "timeout"
		tx.ProtocolEvidence[deviceStepEvidenceKey].(map[string]any)[protocol.DeviceStepNoAnswerKey] = true
	}
	ended := func(tx *TransactionEvent) {
		tx.Success, tx.ClientMetrics, tx.ErrorMessage = false, nil, protocol.SessionLostPrefix+" the appium session ended"
	}
	life := func(n uint64) func(*TransactionEvent) { return func(tx *TransactionEvent) { tx.VUserLifetime = n } }
	in := func(n int64) func(*TransactionEvent) { return func(tx *TransactionEvent) { tx.Iteration = n } }
	on := func(label string) func(*TransactionEvent) {
		return func(tx *TransactionEvent) { tx.ClientMetrics.Device.DeviceLabel = label }
	}
	// read is a step that only reads the screen, for which nothing is timed; an open
	// session still names its place in the recording.
	read := func(tx *TransactionEvent) {
		tx.ClientMetrics, tx.ProtocolEvidence = nil, map[string]any{deviceStepEvidenceKey: map[string]any{"recording": "r1", "step": 2}}
	}
	unsure := func(tx *TransactionEvent) { read(tx); tx.Success, tx.ErrorMessage = false, "timeout" }
	answered := func(tx *TransactionEvent) {
		unsure(tx)
		tx.ProtocolEvidence[deviceStepEvidenceKey].(map[string]any)[protocol.DeviceStepAnsweredKey] = true
	}
	skipped := func(tx *TransactionEvent) {
		unsure(tx)
		tx.ClientMetrics = &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{DeviceLabel: "Pixel 1", SkippedTicks: 3}}
	}
	stopped := func(tx *TransactionEvent) { tx.Interrupted = true }
	manifest := &RunArchiveManifest{Provenance: RunArchiveProvenance{Groups: []TestGroup{{Name: "app", Protocol: "appium"}, {Name: "shop", Protocol: "http"}}}}
	for name, tc := range map[string]struct {
		rows               []*TransactionEvent
		sessions, unopened int
		// faults are when each VUser had no device, those refused first.
		faults string
	}{
		"devices that finished":             {[]*TransactionEvent{step(1, 0), step(2, 5), step(1, 10, failed)}, 2, 0, ""},
		"a load group's rows":               {[]*TransactionEvent{{Timestamp: at(0), Group: "shop", VUserID: 7, ActionName: "GET /", Population: "action"}}, 0, 0, ""},
		"never opened":                      {[]*TransactionEvent{step(1, 0), refusedSession(2, at(3))}, 2, 1, "app VUser 2 33-33"},
		"opened at a second attempt":        {[]*TransactionEvent{refusedSession(1, at(0)), step(1, 40)}, 2, 1, "app VUser 1 30-30"},
		"no answer, then one":               {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, silent), step(1, 30), step(2, 0)}, 2, 0, "Pixel 1 10-30 back"},
		"a session that ended":              {[]*TransactionEvent{step(1, 0), step(1, 10, ended), step(1, 12, ended)}, 1, 0, "Pixel 1 10-13"},
		"lost twice":                        {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20), step(1, 30, ended)}, 1, 0, "Pixel 1 10-20 back,Pixel 1 30-31"},
		"one ID, used again":                {[]*TransactionEvent{step(1, 0, life(7)), refusedSession(1, at(5)), step(1, 40, life(8)), step(1, 60, life(9))}, 4, 1, "app VUser 1 35-35"},
		"steps that never reached a device": {[]*TransactionEvent{step(1, 0), step(2, 0, failed, func(tx *TransactionEvent) { tx.ProtocolEvidence = nil })}, 2, 1, ""},
		"a renewal on another phone":        {[]*TransactionEvent{step(1, 0, in(1), on("A")), step(1, 10, ended, in(1)), step(1, 20, in(2), on("B"))}, 1, 0, "A 10-20 back"},
		// A phone cloud gives a renewed session another phone, with another name.
		"no answer, then a screenshot":                  {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, read)}, 1, 0, "Pixel 1 10-20 back"},
		"no answer, then a failure the device answered": {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, answered)}, 1, 0, "Pixel 1 10-20 back"},
		"no answer, then a failure that proves nothing": {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, unsure)}, 1, 0, "Pixel 1 10-21"},
		"and one that counts skipped samples":           {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, skipped)}, 1, 0, "Pixel 1 10-21"},
		"no answer, then a row of no device":            {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, func(tx *TransactionEvent) { tx.DependencyType, tx.ProtocolEvidence = "", nil })}, 1, 0, "Pixel 1 10-21"},
		"a step cut short by the run's stop":            {[]*TransactionEvent{step(1, 0), step(1, 10, silent, stopped)}, 1, 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			c := newDeviceValidityCollector(manifest, deviceTestSummaries(3, func(i int, d *protocol.DeviceSummary) {
				sampleDevice(d, "Pixel 1", i, 2, map[string]float64{protocol.DeviceMetricCPUPct: 5})
				d.AddCounters("Pixel 1", 1, 1)
			}))
			for _, row := range tc.rows {
				c.add(row)
			}
			got := c.evidence()
			var faults []string
			for _, f := range slices.Concat(got.Refused, got.Lost) {
				name := f.Session
				if f.Device != "" {
					name = f.Device
				}
				text := fmt.Sprintf("%s %.0f-%.0f", name, f.Start.Sub(at(0)).Seconds(), f.End.Sub(at(0)).Seconds())
				if f.Returned {
					text += " back"
				}
				if faults = append(faults, text); !strings.HasPrefix(f.Host, "hub.lab.local") {
					t.Fatalf("%+v", f)
				}
			}
			if got.Sessions != tc.sessions || got.Unopened != tc.unopened || strings.Join(faults, ",") != tc.faults || got.Samples != 6 || got.MissingSamples != 6 {
				t.Fatalf("%+v", got)
			}
		})
	}
	if newDeviceValidityCollector(&RunArchiveManifest{}, nil).evidence() != nil {
		t.Fatal("a run without devices has device evidence")
	}
	// Past the bound the last loss still is one of its own, and says when it ended.
	flapping := newDeviceValidityCollector(manifest, nil)
	for i := range maxDeviceFaults + 6 {
		flapping.add(step(1, 100*i, silent))
		flapping.add(step(1, 100*i+10))
	}
	last := at(100 * (maxDeviceFaults + 5))
	if got := flapping.evidence(); len(got.Lost) != maxDeviceFaults || got.MoreLost != 6 || !got.Lost[maxDeviceFaults-1].Start.Equal(last) || !got.Lost[maxDeviceFaults-1].End.Equal(last.Add(10*time.Second)) {
		t.Fatalf("%d faults, %d more, %+v", len(got.Lost), got.MoreLost, got.Lost[len(got.Lost)-1])
	}
	// Hubs past the bound on their series are said to be.
	var hubs refusedSessions
	for i := range maxRefusingHubs + 3 {
		row := refusedSession(1, at(0))
		row.DependencyTarget = fmt.Sprintf("hub-%02d.local", i)
		hubs.add(row, 0)
	}
	if said := hubs.addSeries(newRCASeriesReader(100, 100), nil, time.Second, "rows"); len(said) != 1 || !strings.Contains(said[0].Detail, "3 more were left out") {
		t.Fatalf("%+v", said)
	}
	// The unopened are counted past the 256 the report lists.
	c := newDeviceValidityCollector(manifest, nil)
	for i := range 300 {
		c.add(refusedSession(i+1, at(0)))
	}
	if got := c.evidence(); got.Sessions != 300 || got.Unopened != 300 || len(got.Refused) != 300 {
		t.Fatalf("%d of %d, %d", got.Unopened, got.Sessions, len(got.Refused))
	}
}

// What real steps leave on their rows after a device was lost: only one whose device
// answered ends the loss.
func TestRCADeviceLossEndsWhenTheDeviceAnswers(t *testing.T) {
	wait := &protocol.Action{Type: "appium_wait", Target: "D", Params: map[string]any{"timeout_ms": 300}}
	refuse := func(status int, code string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"value":{"error":%q,"message":"none"}}`, code)
		}
	}
	for name, tc := range map[string]struct {
		action *protocol.Action
		// element answers a lookup, nil hangs as a phone does behind a live hub.
		element http.HandlerFunc
		back    bool
	}{
		"a wait cut off":         {wait, nil, false},
		"a step that sends none": {&protocol.Action{Type: "appium_execute"}, nil, false},
		"the hub's own refusal":  {wait, refuse(http.StatusBadRequest, "invalid argument"), false},
		"an element missing":     {wait, refuse(http.StatusNotFound, "no such element"), true},
		"an element found": {wait, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"value":{"element-6066-11e4-a5d6-4a0f6f0ba3b9":"e1"}}`))
		}, true},
		"a screenshot": {&protocol.Action{Type: "appium_screenshot"}, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/session":
					_, _ = w.Write([]byte(`{"value":{"sessionId":"s1","capabilities":{"platformName":"Android"}}}`))
				case strings.HasSuffix(r.URL.Path, "/element") && tc.element != nil:
					tc.element(w, r)
				case strings.HasSuffix(r.URL.Path, "/element"):
					<-r.Context().Done()
				default:
					_, _ = w.Write([]byte(`{"value":"x"}`))
				}
			}))
			defer server.Close()
			device := &appium.Appium{}
			if err := device.Init(context.Background(), map[string]any{"appium_server_url": server.URL, "appium_provider": "generic",
				"appium_capabilities": map[string]any{"platformName": "Android"}}); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = device.Teardown(context.Background()) }()
			result, err := device.Execute(context.Background(), tc.action)
			if err != nil {
				t.Fatal(err)
			}
			if result.ProtocolEvidence[deviceStepEvidenceKey] == nil {
				t.Fatal("a step of an open session has no device_step evidence")
			}
			c := newDeviceValidityCollector(&RunArchiveManifest{Provenance: RunArchiveProvenance{Groups: []TestGroup{{Name: "app", Protocol: "appium"}}}}, nil)
			row := func(s int) *TransactionEvent {
				return &TransactionEvent{Timestamp: exemplarFixtureStart.Add(time.Duration(s) * time.Second), Group: "app", VUserID: 1, Population: "action", DependencyType: "appium", Success: true}
			}
			lost, next := row(10), row(20)
			lost.Success, lost.ProtocolEvidence = false, map[string]any{deviceStepEvidenceKey: map[string]any{protocol.DeviceStepNoAnswerKey: true}}
			next.Success, next.ErrorMessage, next.ProtocolEvidence, next.ClientMetrics = result.Success, result.ErrorMessage, result.ProtocolEvidence, result.ClientMetrics
			for _, tx := range []*TransactionEvent{row(0), lost, next} {
				c.add(tx)
			}
			if got := c.evidence().Lost; len(got) != 1 || got[0].Returned != tc.back {
				t.Fatalf("back = %+v, want %v (%q, %v)", got, tc.back, result.ErrorMessage, result.ProtocolEvidence)
			}
		})
	}
}

// A device whose samples are partly missing gives partial series.
func TestRCADeviceSamplesMissing(t *testing.T) {
	reader := newRCASeriesReader(-1, 0)
	limitations := addDeviceMetricSeries(reader, nil, deviceTestSummaries(30, func(i int, d *protocol.DeviceSummary) {
		for _, label := range []string{"Pixel 8", "Galaxy S24"} {
			sampleDevice(d, label, i, 3, map[string]float64{protocol.DeviceMetricCPUPct: 50})
		}
		d.AddCounters("Pixel 8", 1, 0)
	}), nil)
	series := reader.list()
	if len(series) != 2 || series[0].ID != "device/Galaxy S24/cpu_pct" || series[0].MissingShare != 0 || series[1].MissingShare != 0.25 {
		t.Fatalf("%+v", series)
	}
	i := slices.IndexFunc(limitations, func(l rca.Limitation) bool { return l.Code == rca.RuleDeviceSamplesMissing })
	if i < 0 || !strings.Contains(limitations[i].Detail, "of 1 devices were not taken or were lost") || !strings.Contains(limitations[i].Detail, "(25% of Pixel 8)") {
		t.Fatalf("%+v", limitations)
	}
}

// A run in which sessions failed to open halfway, and everything else went on
// as before: nothing blames the app, and validity names the hub.
func TestRCAUnopenedSessionsFromTheArchive(t *testing.T) {
	for name, tc := range map[string]struct {
		// refused of the 12 VUsers get no device.
		refused int
		// named says the script has an action of the same name.
		named   bool
		verdict string
	}{
		"some":                             {4, false, rca.ValiditySuspect},
		"most":                             {8, false, rca.ValidityInvalid},
		"some, beside an action so called": {4, true, rca.ValiditySuspect},
	} {
		t.Run(name, func(t *testing.T) {
			server, store := baselineTestServer(t)
			id := "rca-device-unopened"
			record := exemplarArchiveFixture(t, server, store, id, func(i int, tx *TransactionEvent) {
				at := exemplarFixtureStart.Add(time.Duration(i)*5*time.Second + 500*time.Millisecond)
				action := "Open search"
				if tc.named && i%2 == 0 {
					action = metricSLADeviceSessionAction
				}
				row := stepTimed(deviceRow(1+i%(12-tc.refused), "", action, "Pixel 8"), -1, -1, 100)
				row.Phase, row.DurationMs = "action", 100+float64(i%7)
				if n := i - 240; n >= 0 && n < tc.refused {
					row = refusedSession(20+n, at)
				}
				row.Timestamp = at
				*tx = *row
			})
			summaries := deviceTestSummaries(180, func(int, *protocol.DeviceSummary) {})
			writeArchiveSidecar(t, record, "interval_summaries.jsonl", summaries, func(m *RunArchiveManifest) {
				m.IntervalSummaryCount, m.CompletedAt = int64(len(summaries)), exemplarFixtureStart.Add(30*time.Minute)
				m.Provenance.Groups = []TestGroup{{Name: "app", Protocol: "appium"}}
			})
			t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
			assessment := completedRCAAssessment(t, server, id, map[string]any{})
			if assessment.Validity.Verdict != tc.verdict || !slices.Equal(assessment.Validity.Reasons, []string{rca.RuleDeviceSessionUnopened}) || len(assessment.Validity.Windows) == 0 {
				t.Fatalf("%+v", assessment.Validity)
			}
			if !slices.ContainsFunc(assessment.Validity.Windows, func(w rca.ValidityWindow) bool {
				return slices.ContainsFunc(w.Findings, func(f rca.ValidityFinding) bool {
					return f.Rule == rca.RuleDeviceSessionUnopened && f.Host == "hub.lab.local" && len(f.Devices) > 0
				})
			}) {
				t.Fatalf("%+v", assessment.Validity.Windows)
			}
			failures := false
			for _, a := range assessment.Anomalies {
				failures = failures || a.Series == "device_harness/hub.lab.local/session_failures"
				if !tc.named && (strings.Contains(a.Series, metricSLADeviceSessionAction) || a.Role == rca.RoleSymptom) {
					t.Fatalf("a symptom of the app: %+v", a)
				}
			}
			if !failures || !rcaLimitation(assessment, rca.LimitationDeviceSessionRowsExcluded) {
				t.Fatalf("%+v, %+v", assessment.Anomalies, assessment.Limitations)
			}
			for _, h := range assessment.Hypotheses {
				if h.Signature != "device_harness_latency" || h.Confidence != rca.ConfidenceLow {
					t.Fatalf("%+v", h)
				}
			}
			if !tc.named && len(assessment.Hypotheses) != 0 {
				t.Fatalf("%+v", assessment.Hypotheses)
			}
			// The rows are in the run's own series only beside the script's.
			rows := newRCARowCollectors(manifestOf(t, record), summaries, "")
			if err := forEachArchiveTransactionContext(context.Background(), record, func(tx *TransactionEvent) error { rows.add(tx); return nil }); err != nil {
				t.Fatal(err)
			}
			detection, err := archiveDetectionInput(context.Background(), record, manifestOf(t, record), summaries, "", rca.NewBudgeter(rca.DefaultBudget, nil, nil), rca.DefaultBudget, nil, rows, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(detection.Series, func(s rca.Series) bool { return strings.Contains(s.ID, metricSLADeviceSessionAction) }) != tc.named ||
				!slices.ContainsFunc(detection.Series, func(s rca.Series) bool { return s.ID == "action/Open search/error_rate" }) ||
				slices.ContainsFunc(detection.Series, func(s rca.Series) bool {
					return strings.HasPrefix(s.ID, "dependency/") && strings.HasSuffix(s.ID, "/errors") && slices.ContainsFunc(s.Points, func(p rca.SeriesPoint) bool { return p.Value > 0 })
				}) {
				t.Fatal("the rows of unopened sessions are in the wrong series")
			}
			// The report and a baseline's selection judge the run the same.
			manifest := manifestOf(t, record)
			devices, err := readDeviceEvidence(context.Background(), record, manifest, summaries)
			if err != nil {
				t.Fatal(err)
			}
			report, err := buildRunArchiveReport(record)
			if err != nil {
				t.Fatal(err)
			}
			if v := archiveRunValidity(manifest, archiveValidityIntervals(manifest, summaries), summaries, nil, devices); v.Verdict != tc.verdict || report.Validity.Verdict != tc.verdict {
				t.Fatalf("%s and %s", v.Verdict, report.Validity.Verdict)
			}
			if detail := validityRootCauseDetail(report.Validity); !strings.Contains(detail, "did not open") || strings.Contains(detail, "consecutive") {
				t.Fatal(detail)
			}
		})
	}
}

func manifestOf(t *testing.T, record *storage.RunArchiveRecord) *RunArchiveManifest {
	t.Helper()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}
