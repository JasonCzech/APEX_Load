package api

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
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
	endedEarlier := func(tx *TransactionEvent) {
		ended(tx)
		tx.ErrorMessage = protocol.SessionLostPrefix + " " + protocol.SessionEndedEarlier + " and is opened again at the next iteration"
	}
	// blocked is the row of a parallel block none of whose branches got a session.
	blocked := func(tx *TransactionEvent) {
		failed(tx)
		tx.ClientMetrics, tx.ProtocolEvidence, tx.DependencyType = nil, nil, ""
	}
	life := func(n uint64) func(*TransactionEvent) { return func(tx *TransactionEvent) { tx.VUserLifetime = n } }
	in := func(n int64) func(*TransactionEvent) { return func(tx *TransactionEvent) { tx.Iteration = n } }
	on := func(label string) func(*TransactionEvent) {
		return func(tx *TransactionEvent) { tx.ClientMetrics.Device.DeviceLabel = label }
	}
	// named is the session's record, which a row may carry though it failed.
	named := func(label string) func(*TransactionEvent) {
		return func(tx *TransactionEvent) {
			tx.ProtocolEvidence[deviceprovider.EvidenceKey] = map[string]any{"provider": "generic", "model": label}
		}
	}
	notRenewed := func(tx *TransactionEvent) {
		tx.ActionName, tx.ErrorMessage = "session renewal", protocol.SessionLostPrefix+" could not reopen the appium session (attempt 1): no device"
	}
	// block is the row of a parallel block that began at s, after its branches' rows.
	block := func(s int, change ...func(*TransactionEvent)) *TransactionEvent {
		return step(1, s, append([]func(*TransactionEvent){blocked, func(tx *TransactionEvent) { tx.ErrorMessage = protocol.ParallelBranchesFailed }}, change...)...)
	}
	// read is a step that only reads the screen, for which nothing is timed.
	read := func(tx *TransactionEvent) { tx.ClientMetrics, tx.ProtocolEvidence = nil, nil }
	says := func(message string) func(*TransactionEvent) {
		return func(tx *TransactionEvent) { read(tx); tx.Success, tx.ErrorMessage = false, message }
	}
	stopped := func(tx *TransactionEvent) { tx.Interrupted = true }
	// both drives phones A and B side by side in the first iteration.
	both := func(rows ...*TransactionEvent) []*TransactionEvent {
		return append([]*TransactionEvent{step(1, 0, in(1), on("A")), step(1, 1, in(1), on("B"))}, rows...)
	}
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
		"one branch's device of two":        {[]*TransactionEvent{step(1, 0, in(1), on("A")), step(1, 1, in(1), on("B")), step(1, 10, silent, in(1)), step(1, 11, in(1), on("B")), step(1, 30, in(1), on("B"))}, 2, 0, "app VUser 1 10-31"},
		"and the next iteration":            {[]*TransactionEvent{step(1, 0, in(1), on("A")), step(1, 1, in(1), on("B")), step(1, 10, silent, in(1)), step(1, 11, in(1), on("B")), step(1, 30, in(2), on("A"))}, 2, 0, "app VUser 1 10-30 back"},
		// Which device a failed row is of is not known: one more is lost only where
		// rows prove that two sessions were gone at once.
		"both sessions ended in one block":    {both(step(1, 10, ended, in(1)), step(1, 12, ended, in(1)), block(10, in(1))), 2, 0, "app VUser 1 10-13,app VUser 1 12-13"},
		"one after the other had answered":    {both(step(1, 10, ended, in(1)), step(1, 12, in(1), on("B")), step(1, 20, ended, in(1))), 2, 0, "app VUser 1 10-21"},
		"both ended, not known to be at once": {both(step(1, 10, ended, in(1)), step(1, 12, ended, in(1))), 2, 0, "app VUser 1 10-13"},
		"one after the other, in one block":   {both(step(1, 10, ended, in(1)), step(1, 12, in(1), on("B")), step(1, 20, ended, in(1)), block(10, in(1))), 2, 0, "app VUser 1 10-21,app VUser 1 20-21"},
		"the VUser's own, then a branch's":    {both(step(1, 5, ended, in(1)), step(1, 12, ended, in(1)), block(10, in(1))), 2, 0, "app VUser 1 5-13"},
		"one phone in each pass of a loop, the other cut short": {both(step(1, 10, ended, in(1)), step(1, 10, says("context canceled"), in(1)), block(10, in(1)),
			step(1, 20, ended, in(1)), step(1, 20, says("context canceled"), in(1)), block(20, in(1))), 2, 0, "app VUser 1 10-21"},
		"one phone in each pass, the other never opened": {both(step(1, 10, ended, in(1)), block(10, in(1)), step(1, 20, ended, named("C"), in(1)), block(20, in(1))), 2, 0, "C 10-21"},
		"one phone in each pass, the other read":         {both(step(1, 10, ended, in(1)), step(1, 11, read, in(1)), block(10, in(1)), step(1, 20, ended, in(1)), step(1, 21, read, in(1)), block(20, in(1))), 2, 0, "app VUser 1 10-22"},
		// A step that only reads the screen shows that its device answers too.
		"no answer, then a screenshot":        {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, read)}, 1, 0, "Pixel 1 10-20 back"},
		"no answer, then an element missing":  {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, says(`timeout: no element matched id "x" within 10s`))}, 1, 0, "Pixel 1 10-20 back"},
		"no answer, then another text":        {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, says(`timeout: element "x" shows "a", not "b" within 10s`))}, 1, 0, "Pixel 1 10-20 back"},
		"no answer, then a refused look":      {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, says("appium invalid selector: no such strategy"))}, 1, 0, "Pixel 1 10-20 back"},
		"no answer, then a step cut short":    {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, says("context canceled"))}, 1, 0, "Pixel 1 10-21"},
		"no answer, then a step that is none": {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, says("appium_execute needs params.script"))}, 1, 0, "Pixel 1 10-21"},
		"no answer, then a slow read":         {[]*TransactionEvent{step(1, 0), step(1, 10, silent), step(1, 20, says(`timeout: element "x" could not be read within 5s: context deadline exceeded`))}, 1, 0, "Pixel 1 10-21"},
		"both silent at once":                 {both(step(1, 10, silent, in(1)), step(1, 10, silent, in(1))), 2, 0, "app VUser 1 10-11,app VUser 1 10-11"},
		"silent in turn, maybe one":           {both(step(1, 10, silent, in(1)), step(1, 12, silent, in(1))), 2, 0, "app VUser 1 10-13"},
		"one session, and its later step":     {both(step(1, 10, ended, in(1)), step(1, 12, endedEarlier, in(1))), 2, 0, "app VUser 1 10-13"},
		"an iteration with no answer":         {both(step(1, 10, silent, in(1)), step(1, 20, silent, in(2)), step(1, 30, silent, in(3))), 2, 0, "app VUser 1 10-31"},
		"one whose branches never opened":     {both(step(1, 10, silent, in(1)), step(1, 20, blocked, in(2))), 2, 0, "app VUser 1 10-21"},
		"one the run's stop cut short":        {both(step(1, 10, silent, in(1)), step(1, 20, silent, in(2)), step(1, 20, silent, stopped, in(2))), 2, 0, "app VUser 1 10-21"},
		"one with an answer":                  {both(step(1, 10, silent, in(1)), step(1, 20, silent, in(2)), step(1, 22, in(2), on("B"))), 2, 0, "app VUser 1 10-23"},
		"both back, in turn":                  {both(step(1, 10, silent, in(1)), step(1, 10, silent, in(1)), step(1, 20, in(1), on("B")), step(1, 30, in(1), on("A"))), 2, 0, "app VUser 1 10-20 back,app VUser 1 10-30 back"},
		"one phone twice, in a loop":          {both(step(1, 10, ended, in(1)), step(1, 11, in(1), on("B")), step(1, 20, ended, in(1)), step(1, 21, in(1), on("B"))), 2, 0, "app VUser 1 10-22"},
		"a renewal on another phone":          {[]*TransactionEvent{step(1, 0, in(1), on("A")), step(1, 10, ended, in(1)), step(1, 20, in(2), on("B"))}, 1, 0, "A 10-20 back"},
		"both ended, and later both answer":   {both(step(1, 10, ended, in(1)), step(1, 12, ended, in(1)), block(10, in(1)), step(1, 20, in(2), on("B")), step(1, 21, in(2), on("A"))), 2, 0, "app VUser 1 10-20 back,app VUser 1 12-20 back"},
		"both ended, unless a step was cut":   {both(step(1, 10, ended, in(1)), step(1, 12, ended, in(1)), step(1, 13, stopped, in(1))), 2, 0, "app VUser 1 10-13"},
		"a cut step before the second ended":  {both(step(1, 10, ended, in(1)), step(1, 11, stopped, in(1)), step(1, 12, ended, in(1))), 2, 0, "app VUser 1 10-13"},
		"two steps in turn, in whole ms":      {both(step(1, 10, silent, in(1), func(tx *TransactionEvent) { tx.DurationMs = 1000.8 }), step(1, 11, silent, in(1)), step(1, 13, in(1), on("B"))), 2, 0, "app VUser 1 10-14"},
		"two names in one iteration":          {both(step(1, 10, silent, named("A"), in(1)), step(1, 12, silent, named("B"), in(1))), 2, 0, "B 10-13"},
		"two names, one back":                 {both(step(1, 10, silent, named("A"), in(1)), step(1, 12, silent, named("B"), in(1)), step(1, 14, in(1), on("A"))), 2, 0, "B 10-15"},
		"two names, then both at once":        {both(step(1, 10, silent, named("A"), in(1)), step(1, 12, silent, named("B"), in(1)), step(1, 14, silent, named("A"), in(1)), step(1, 14, silent, named("B"), in(1)), step(1, 16, in(1), on("A"))), 2, 0, "A 10-16 back,B 14-17"},
		// A phone cloud gives a renewed session another phone, with another name.
		"one session, two phones in turn": {both(step(1, 10, ended, named("A"), in(1)), step(1, 20, ended, named("C"), in(2)), step(1, 21, in(2), on("B"))), 2, 0, "C 10-22"},
		"and none answers":                {both(step(1, 10, ended, named("A"), in(1)), step(1, 20, ended, named("C"), in(2))), 2, 0, "C 10-21"},
		"and a third, in one iteration":   {both(step(1, 10, ended, named("A"), in(1)), step(1, 20, ended, named("C"), in(2)), step(1, 22, silent, named("C"), in(2))), 2, 0, "C 10-23"},
		// Rows that say nothing of the branches' devices.
		"teardown after the VUser's own ended": {both(step(1, 5, in(1), on("M")), step(1, 10, in(1), on("A")), step(1, 10, in(1), on("B")), step(1, 20, ended, in(1)), step(1, 22, endedEarlier, in(0))), 3, 0, "app VUser 1 20-23"},
		"the data ran out":                     {both(step(1, 10, silent, in(1)), step(1, 11, in(1), on("B")), step(1, 20, blocked, in(2))), 2, 0, "app VUser 1 10-21"},
		"a session not renewed":                {both(step(1, 5, in(1), on("M")), step(1, 10, ended, in(1)), step(1, 20, ended, blocked, notRenewed, in(2))), 3, 0, "app VUser 1 10-21"},
		"a step cut short by the run's stop":   {[]*TransactionEvent{step(1, 0), step(1, 10, silent, stopped)}, 1, 0, ""},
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
	// The unopened are counted past the 256 the report lists.
	c := newDeviceValidityCollector(manifest, nil)
	for i := range 300 {
		c.add(refusedSession(i+1, at(0)))
	}
	if got := c.evidence(); got.Sessions != 300 || got.Unopened != 300 || len(got.Refused) != 300 {
		t.Fatalf("%d of %d, %d", got.Unopened, got.Sessions, len(got.Refused))
	}
}

// A device whose samples are partly missing gives partial series.
func TestRCADeviceSamplesMissing(t *testing.T) {
	reader := newRCASeriesReader(-1, 0)
	addDeviceMetricSeries(reader, nil, deviceTestSummaries(30, func(i int, d *protocol.DeviceSummary) {
		for _, label := range []string{"Pixel 8", "Galaxy S24"} {
			sampleDevice(d, label, i, 3, map[string]float64{protocol.DeviceMetricCPUPct: 50})
		}
		d.AddCounters("Pixel 8", 1, 0)
	}), nil)
	series := reader.list()
	if len(series) != 2 || series[0].ID != "device/Galaxy S24/cpu_pct" || series[0].MissingShare != 0 || series[1].MissingShare != 0.25 {
		t.Fatalf("%+v", series)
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
