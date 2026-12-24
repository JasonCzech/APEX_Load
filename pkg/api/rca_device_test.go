package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// deviceTestSummaries are n interval summaries of 10 s, filled by fill.
func deviceTestSummaries(n int, fill func(i int, device *protocol.DeviceSummary)) []IntervalSummaryRecord {
	var out []IntervalSummaryRecord
	for i := range n {
		device := &protocol.DeviceSummary{}
		fill(i, device)
		out = append(out, IntervalSummaryRecord{Timestamp: exemplarFixtureStart.Add(time.Duration(i+1) * 10 * time.Second), SampleWindowSeconds: 10, ActiveVUsers: 5, Device: device})
	}
	return out
}

func sampleDevice(device *protocol.DeviceSummary, label string, i, times int, values map[string]float64) {
	for range times {
		device.AddSamples(label, "com.example.shop", []protocol.DeviceSample{{At: exemplarFixtureStart.Add(time.Duration(i) * 10 * time.Second), Values: values}})
	}
}

func deviceRow(vuser int, transaction, action, label string) *TransactionEvent {
	tx := &TransactionEvent{Timestamp: exemplarFixtureStart, Group: "app", VUserID: vuser, ActionName: action, SourceTransaction: transaction, Population: "action", DependencyType: "appium", Success: true}
	if label != "" {
		tx.ClientMetrics = &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{DeviceLabel: label}}
	}
	return tx
}

func TestRCADeviceMetricBuckets(t *testing.T) {
	devices := newDeviceCollector(&RunArchiveManifest{}, nil)
	devices.add(deviceRow(1, "", "Open search", "Pixel 8"))
	devices.add(deviceRow(2, "", "Open search", "Galaxy S24"))
	devices.add(deviceRow(3, "", "Open search", "Galaxy S24"))
	for name, tc := range map[string]struct {
		label  string
		every  int
		metric string
		// bucket is 0 for no series, for the reason given.
		bucket  time.Duration
		because string
	}{
		"often enough for 30 s":        {"Pixel 8", 1, protocol.DeviceMetricCPUPct, 30 * time.Second, ""},
		"for 60 s":                     {"Pixel 8", 2, protocol.DeviceMetricCPUPct, time.Minute, ""},
		"for 120 s":                    {"Pixel 8", 4, protocol.DeviceMetricCPUPct, 2 * time.Minute, ""},
		"too rarely":                   {"Pixel 8", 6, protocol.DeviceMetricCPUPct, 0, rca.LimitationDeviceMetricSparse},
		"memory of one session":        {"Pixel 8", 1, protocol.DeviceMetricMemPSSMB, 30 * time.Second, ""},
		"memory of a shared label":     {"Galaxy S24", 1, protocol.DeviceMetricMemPSSMB, 0, rca.LimitationDeviceLabelShared},
		"frames of a shared label":     {"Galaxy S24", 1, protocol.DeviceMetricJankyFramesPct, 30 * time.Second, rca.LimitationDeviceLabelShared},
		"memory no row names":          {"iPad 10", 1, protocol.DeviceMetricMemPSSMB, 0, rca.LimitationDeviceLabelShared},
		"a device without a label":     {"", 1, protocol.DeviceMetricCPUPct, 0, rca.LimitationDeviceLabelsFolded},
		"devices past the bound":       {protocol.DeviceSummaryOtherLabel, 1, protocol.DeviceMetricCPUPct, 0, rca.LimitationDeviceLabelsFolded},
		"a metric that is no evidence": {"Pixel 8", 1, protocol.DeviceMetricBatteryPct, 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			reader := newRCASeriesReader(-1, 0)
			limitations := addDeviceMetricSeries(reader, nil, deviceTestSummaries(120, func(i int, device *protocol.DeviceSummary) {
				if i%tc.every == 0 {
					sampleDevice(device, tc.label, i, 1, map[string]float64{tc.metric: 50})
				}
			}), devices)
			if codes := limitationCodes(limitations); codes != tc.because && (tc.because == "" || !strings.Contains(codes, tc.because)) {
				t.Fatalf("%q", codes)
			}
			series := reader.list()
			if (len(series) == 1) != (tc.bucket > 0) {
				t.Fatalf("%+v", series)
			}
			if len(series) == 1 && (series[0].Bucket != tc.bucket || series[0].ID != "device/"+tc.label+"/"+tc.metric || series[0].Points[0].Value != 50 || series[0].Points[0].Count != 3) {
				t.Fatalf("%+v", series[0])
			}
		})
	}
	// A bucket weighs its windows by their samples, and one without any is a gap.
	reader := newRCASeriesReader(-1, 0)
	addDeviceMetricSeries(reader, nil, deviceTestSummaries(30, func(i int, device *protocol.DeviceSummary) {
		if i/3 != 4 {
			sampleDevice(device, "Pixel 8", i, 1+2*(i%3), map[string]float64{protocol.DeviceMetricCPUPct: float64(10 * (i % 3))})
		}
	}), nil)
	points := reader.list()[0].Points
	if len(points) != 10 || points[0].Count != 9 || points[0].Value < 14.4 || points[0].Value > 14.5 || points[4].Valid || !points[5].At.Equal(exemplarFixtureStart.Add(150*time.Second)) {
		t.Fatalf("%+v", points)
	}
}

func TestRCADeviceRuns(t *testing.T) {
	c := newDeviceCollector(&RunArchiveManifest{}, nil)
	// An HTTP run's rows are not looked at.
	c.add(&TransactionEvent{Group: "shop", VUserID: 9, ActionName: "GET /cart", Population: "action", DependencyType: "http"})
	if len(c.vusers) != 0 {
		t.Fatal("an HTTP VUser is followed")
	}
	// The first steps come before any sample, and the VUser later moves on to
	// another device.
	for _, row := range []*TransactionEvent{deviceRow(1, "Search", "Start", ""), deviceRow(1, "Search", "Open search", "Pixel 8"), deviceRow(1, "Pay", "Open cart", ""), deviceRow(1, "Pay", "Open cart", "Pixel 9"), deviceRow(2, "Pay", "Open cart", "")} {
		c.add(row)
	}
	runs, unplaced := c.list()
	want := []rca.GraphRun{{Transaction: "Pay", Action: "Open cart", Device: "Pixel 8"}, {Transaction: "Search", Action: "Open search", Device: "Pixel 8"}, {Transaction: "Search", Action: "Start", Device: "Pixel 8"}, {Transaction: "Pay", Action: "Open cart", Device: "Pixel 9"}}
	if !slices.Equal(runs, want) || !unplaced {
		t.Fatalf("%+v %v", runs, unplaced)
	}
	c.add(deviceRow(2, "Pay", "Open cart", "Pixel 9"))
	if _, unplaced = c.list(); unplaced || c.oneSession("Pixel 9") || !c.oneSession("Pixel 8") {
		t.Fatal("every row was placed, and two VUsers reported the Pixel 9")
	}
	c.add(deviceRow(0, "Pay", "Open cart", "Pixel 8"))
	if _, unplaced = c.list(); !unplaced || c.oneSession("Pixel 8") {
		t.Fatal("a row that names no VUser may be another's")
	}
}

// A run on two devices whose search step slows on one, after the app took most
// of that device's CPU: the archive gives a series per device, the graph the
// steps each ran, and the analysis names the device. Too few steps ran for more
// than medium confidence.
func TestRCADevicePressureFromTheArchive(t *testing.T) {
	server, store := baselineTestServer(t)
	record := exemplarArchiveFixture(t, server, store, "rca-device-pressure", func(i int, tx *TransactionEvent) {
		// 30 minutes; the search slows at 20.
		at := time.Duration(i) * 5 * time.Second
		tx.Timestamp = exemplarFixtureStart.Add(at + 500*time.Millisecond)
		row := deviceRow(1, "", "Open search", "Pixel 8")
		if i%2 == 1 {
			row = deviceRow(2, "", "Open cart", "Galaxy S24")
		}
		tx.Group, tx.VUserID, tx.ActionName, tx.DependencyType, tx.StatusCode, tx.ClientMetrics = row.Group, row.VUserID, row.ActionName, row.DependencyType, 0, row.ClientMetrics
		tx.DurationMs = 300 + float64(i%7)
		if at >= 20*time.Minute && i%2 == 0 {
			tx.DurationMs += 900
		}
	})
	summaries := deviceTestSummaries(180, func(i int, device *protocol.DeviceSummary) {
		busy := 30 + float64(i%3)
		if i >= 105 {
			busy = 88 + float64(i%3)
		}
		sampleDevice(device, "Pixel 8", i, 2, map[string]float64{protocol.DeviceMetricCPUPct: busy, protocol.DeviceMetricMemPSSMB: 300 + float64(i%3)})
		sampleDevice(device, "Galaxy S24", i, 2, map[string]float64{protocol.DeviceMetricCPUPct: busy})
	})
	writeArchiveSidecar(t, record, "interval_summaries.jsonl", summaries, func(m *RunArchiveManifest) {
		m.IntervalSummaryCount, m.CompletedAt = int64(len(summaries)), exemplarFixtureStart.Add(30*time.Minute)
	})
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)

	assessment := completedRCAAssessment(t, server, "rca-device-pressure", map[string]any{})
	h := rcaHypothesis(assessment, "device_resource_pressure")
	if h == nil || h.Rank != 1 || h.Confidence != rca.ConfidenceMedium || !slices.Equal(h.Nodes, []string{"device:Pixel 8"}) || !slices.Equal(h.Path, []string{"action:Open search", "device:Pixel 8"}) {
		t.Fatalf("%+v of %+v", h, assessment.Anomalies)
	}
	for _, v := range assessment.Hypotheses {
		if v.Signature == "device_memory_growth" {
			t.Fatalf("flat memory: %+v", v)
		}
	}
	edges := []string{}
	for _, e := range assessment.Graph.Edges {
		if e.Kind == rca.EdgeRunsOn {
			edges = append(edges, e.From+" "+e.To)
		}
	}
	if slices.Sort(edges); !slices.Equal(edges, []string{"action:Open cart device:Galaxy S24", "action:Open search device:Pixel 8"}) {
		t.Fatalf("%q", edges)
	}
	if !slices.ContainsFunc(assessment.Coverage, func(c rca.Coverage) bool { return strings.Contains(c.Detail, "3 device metric series") }) {
		t.Fatalf("%+v", assessment.Coverage)
	}
}

// stepTimed is a device step's row with what it recorded of its time; a
// negative time was not recorded.
func stepTimed(tx *TransactionEvent, ui, trip, command float64) *TransactionEvent {
	timing := map[string]any{"settle": "none", rca.DeviceCommandTime: command}
	if ui >= 0 {
		timing["settle"], timing[rca.DeviceUITime] = "stable", ui
		tx.PropertyDimensions = map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
	}
	if trip >= 0 {
		timing[rca.DeviceHubRTT] = trip
	}
	tx.DependencyTarget, tx.ProtocolEvidence = "hub.lab.local:4444", map[string]any{deviceStepEvidenceKey: timing}
	return tx
}

func TestRCADeviceStepTimes(t *testing.T) {
	summaries := deviceTestSummaries(120, func(int, *protocol.DeviceSummary) {})
	at := func(i int, row *TransactionEvent) *TransactionEvent {
		row.Timestamp = exemplarFixtureStart.Add(time.Duration(i)*10*time.Second + time.Second)
		return row
	}
	c := newDeviceCollector(&RunArchiveManifest{}, summaries)
	for i := range 120 {
		// The device is named only once the run is half over.
		label := ""
		if i > 60 {
			label = "Pixel 8"
		}
		c.add(at(i, stepTimed(deviceRow(1, "", "Open search", label), 400, 20, 100)))
		// A step that was timed no further than its command, one of several
		// transitions, a launch, and a hub that did not answer.
		c.add(at(i, stepTimed(deviceRow(1, "", "Type", label), -1, -1, 100)))
		several := stepTimed(deviceRow(1, "", "Both", label), 9000, 20, 100)
		several.PropertyDimensions[protocol.DeviceTransitionDimension] = protocol.DeviceTransitionMultiple
		c.add(at(i, several))
		launch := stepTimed(deviceRow(1, "", "Launch", label), 9000, 900, 9000)
		launch.PropertyDimensions, launch.ProtocolEvidence[deviceLaunchEvidenceKey] = nil, map[string]any{"mode": "cold"}
		c.add(at(i, launch))
		unanswered := stepTimed(deviceRow(1, "", "Tap", label), -1, 0, 100)
		unanswered.DependencyTarget = "other.lab.local"
		c.add(at(i, unanswered))
	}
	reader := newRCASeriesReader(-1, 0)
	limitations := addDeviceMetricSeries(reader, nil, summaries, c)
	got := map[string]rca.Series{}
	for _, s := range reader.list() {
		got[s.ID] = s
	}
	for id, want := range map[string]struct {
		role, node string
		value      float64
	}{
		"device/Pixel 8/ui_ms":                         {rca.RoleSymptom, "", 400},
		"device_harness/hub.lab.local:4444/hub_rtt_ms": {rca.RoleCause, "dependency:appium:hub.lab.local:4444", 20},
		"device_harness/hub.lab.local:4444/command_ms": {rca.RoleDetail, "dependency:appium:hub.lab.local:4444", 100},
		"device_harness/other.lab.local/command_ms":    {rca.RoleCause, "dependency:appium:other.lab.local", 100},
	} {
		s, ok := got[id]
		if !ok || s.Role != want.role || strings.Join(s.Nodes, ",") != want.node || len(s.Points) != 40 || s.Points[0].Value != want.value || s.Points[39].Value != want.value {
			t.Fatalf("%s: %+v", id, s)
		}
		delete(got, id)
	}
	if len(got) != 0 || len(limitations) != 1 || limitations[0].Code != rca.LimitationDeviceHubRTTUnavailable || !strings.Contains(limitations[0].Detail, "(other.lab.local)") {
		t.Fatalf("%+v, %+v", got, limitations)
	}
	// Past the bound, times are left out and counted.
	defer func(n int) { maxDeviceCells = n }(maxDeviceCells)
	maxDeviceCells = 2
	c = newDeviceCollector(&RunArchiveManifest{}, summaries)
	for i := range 12 {
		c.add(at(i, stepTimed(deviceRow(1, "", "Type", "Pixel 8"), -1, -1, 100)))
	}
	if c.size != 2 || c.cut != 6 {
		t.Fatalf("%d cells, %d cut", c.size, c.cut)
	}
}

func TestRCADeviceLaunches(t *testing.T) {
	for name, tc := range map[string]struct {
		every   int
		bucket  time.Duration
		because string
	}{
		"often enough for 2 minutes": {2, 2 * time.Minute, ""},
		"for 8 minutes":              {8, 8 * time.Minute, ""},
		"too rarely":                 {15, 0, rca.LimitationDeviceLaunchSparse},
	} {
		t.Run(name, func(t *testing.T) {
			reader := newRCASeriesReader(-1, 0)
			limitations := addDeviceMetricSeries(reader, nil, deviceTestSummaries(240, func(i int, device *protocol.DeviceSummary) {
				if i%tc.every == 0 {
					// Cold and warm launches are never in one series.
					device.AddMeasures("Pixel 8", "", []protocol.DeviceSample{{At: exemplarFixtureStart, Values: map[string]float64{protocol.DeviceMetricLaunchColdMs: 1500}}, {At: exemplarFixtureStart, Values: map[string]float64{protocol.DeviceMetricLaunchWarmMs: 300}}})
				}
			}), nil)
			if codes := limitationCodes(limitations); !strings.Contains(codes, tc.because) || tc.because == "" && codes != "" {
				t.Fatalf("%q", codes)
			}
			series := reader.list()
			if tc.bucket == 0 {
				if len(series) != 0 {
					t.Fatalf("%+v", series)
				}
				return
			}
			if len(series) != 2 || series[0].ID != "device/Pixel 8/launch_cold_ms" || series[0].Points[0].Value != 1500 || series[1].Points[0].Value != 300 || series[0].Bucket != tc.bucket || series[0].Role != rca.RoleSymptom || series[0].Kind != rca.SeriesLatency {
				t.Fatalf("%+v", series)
			}
		})
	}
}

// A run on one device: "Type" is timed as its command, and "Open search" until
// its screen showed. A slower hub names the hub, and never the app; a slower
// backend, with the hub as quick as before, never names it.
func TestRCADeviceHubFromTheArchive(t *testing.T) {
	for name, tc := range map[string]struct {
		slowHub, corrected bool
		// confidence is "" for no hypothesis.
		confidence string
	}{
		"slow hub":                              {true, true, rca.ConfidenceMedium},
		"slow hub, its round trip not measured": {true, false, rca.ConfidenceLow},
		"slow backend":                          {false, true, ""},
		"slow backend, no round trip measured":  {false, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			server, store := baselineTestServer(t)
			id := "rca-device-hub"
			record := exemplarArchiveFixture(t, server, store, id, func(i int, tx *TransactionEvent) {
				at := time.Duration(i) * 5 * time.Second
				ui, trip, command := 400+float64(i%7), 20+float64(i%3), 120+float64(i%5)
				if at >= 20*time.Minute && !tc.slowHub {
					ui += 900
				} else if at >= 20*time.Minute {
					trip, command = trip+600, command+600
				}
				row := stepTimed(deviceRow(1, "", "Type", "Pixel 8"), -1, -1, command)
				ms := command
				if i%2 == 0 {
					measured := trip
					if ms = ui; !tc.corrected {
						// The time until the screen showed then holds the trip.
						measured, ms = -1, ui+trip
					}
					row = stepTimed(deviceRow(1, "", "Open search", "Pixel 8"), ms, measured, command)
				}
				tx.Timestamp, tx.DurationMs, tx.StatusCode = exemplarFixtureStart.Add(at+500*time.Millisecond), ms, 0
				tx.Group, tx.VUserID, tx.ActionName, tx.DependencyType, tx.DependencyTarget = row.Group, row.VUserID, row.ActionName, row.DependencyType, row.DependencyTarget
				tx.ClientMetrics, tx.ProtocolEvidence, tx.PropertyDimensions = row.ClientMetrics, row.ProtocolEvidence, row.PropertyDimensions
			})
			summaries := deviceTestSummaries(180, func(i int, device *protocol.DeviceSummary) {
				sampleDevice(device, "Pixel 8", i, 2, map[string]float64{protocol.DeviceMetricCPUPct: 30 + float64(i%3)})
			})
			writeArchiveSidecar(t, record, "interval_summaries.jsonl", summaries, func(m *RunArchiveManifest) {
				m.IntervalSummaryCount, m.CompletedAt = int64(len(summaries)), exemplarFixtureStart.Add(30*time.Minute)
			})
			t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
			assessment := completedRCAAssessment(t, server, id, map[string]any{})
			h := rcaHypothesis(assessment, "device_harness_latency")
			if (h != nil) != (tc.confidence != "") || h != nil && (h.Rank != 1 || h.Confidence != tc.confidence || !slices.Equal(h.Nodes, []string{"dependency:appium:hub.lab.local:4444"})) {
				t.Fatalf("%+v of %+v", h, assessment.Anomalies)
			}
			for _, other := range assessment.Hypotheses {
				if other.Signature != "device_harness_latency" {
					t.Fatalf("%+v", other)
				}
			}
			slowScreens := slices.ContainsFunc(assessment.Anomalies, func(a rca.Anomaly) bool { return a.Series == "device/Pixel 8/ui_ms" && a.Role == rca.RoleSymptom })
			if slowScreens != (!tc.slowHub || !tc.corrected) {
				t.Fatalf("%+v", assessment.Anomalies)
			}
			if strings.Contains(limitationCodes(assessment.Limitations), rca.LimitationDeviceHubRTTUnavailable) == tc.corrected {
				t.Fatalf("%+v", assessment.Limitations)
			}
		})
	}
}
