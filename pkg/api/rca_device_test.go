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
	devices := newDeviceCollector()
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
		"frames of a shared label":     {"Galaxy S24", 1, protocol.DeviceMetricJankyFramesPct, 30 * time.Second, ""},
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
	c := newDeviceCollector()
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
