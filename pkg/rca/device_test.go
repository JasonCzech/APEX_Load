package rca

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

const (
	deviceBucket = 30 * time.Second
	// The runs are 30 minutes, and the step slows at 20.
	deviceBuckets, deviceSlowAt = 60, 40
)

// deviceSamples is a device metric of 30 s buckets: before until bucket at,
// then after, each with a little noise.
func deviceSamples(label, metric string, before, after float64, at int) Series {
	i := slices.IndexFunc(DeviceMetrics, func(m DeviceMetric) bool { return m.Name == metric })
	s := Series{ID: "device/" + label + "/" + metric, Kind: SeriesDeviceMetric, Measures: DeviceMetrics[i].Kind, Unit: DeviceMetrics[i].Unit, Observation: ObservationInterval,
		Bucket: deviceBucket, Evidence: EvidenceRef{Kind: "interval", Locator: "interval_summaries.jsonl#device=" + label}}
	for i := range deviceBuckets {
		value := before
		if i >= at {
			value = after
		}
		s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * deviceBucket), Value: value * (1 + 0.005*float64(i%3-1)), Valid: true, Count: 6})
	}
	return s
}

// slowStep is the p95 of a step that a device ran, which slows at bucket at.
func slowStep(at int) Series {
	s := detectSeries("action/Open search/p95_ms", steady(deviceBuckets*3))
	for i := at * 3; i < len(s.Points); i++ {
		s.Points[i].Value += 400
	}
	return s
}

func deviceGraph(incomplete bool, runs ...GraphRun) Graph {
	graph, _ := BuildGraph(GraphInput{Calls: []GraphCall{
		{Transaction: "Search", Action: "Open search", DependencyType: "appium", Target: "devices.lab.local"},
		{Transaction: "Pay", Action: "Open cart", DependencyType: "appium", Target: "devices.lab.local"},
	}, Runs: runs, DevicesIncomplete: incomplete}, nil)
	return graph
}

func onPixel(action string) GraphRun {
	return GraphRun{Transaction: "Search", Action: action, Device: "Pixel 8"}
}

func explainDevices(t *testing.T, graph Graph, series ...Series) ([]Hypothesis, SymptomVerdicts) {
	t.Helper()
	levels := oneLevel(deviceBuckets * 3)
	budgeter := NewBudgeter(DefaultBudget, nil, nil)
	anomalies, _, _ := Detect(DetectionInput{Levels: levels, Series: series}, DefaultDetectParams, budgeter)
	hypotheses, verdicts, _, _ := hypothesize(anomalies, series, allJudged(series), graph, levels, DefaultParams, nil, nil, nil, runStates{})
	if len(verdicts) != 1 {
		t.Fatalf("%d symptoms of %+v", len(verdicts), anomalies)
	}
	return hypotheses, verdicts[0]
}

func deviceVerdict(verdicts SymptomVerdicts, signature string) SignatureVerdict {
	for _, v := range verdicts.Signatures {
		if v.Signature == signature {
			return v
		}
	}
	return SignatureVerdict{}
}

func TestDeviceMetricsExplainASlowStep(t *testing.T) {
	const cpu, memory, heat, jank, p90 = "cpu_pct", "mem_pss_mb", "battery_temp_c", "janky_frames_pct", "frame_p90_ms"
	of := func(metric string, before, after float64, at int) Series {
		return deviceSamples("Pixel 8", metric, before, after, at)
	}
	const earlier, later = deviceSlowAt - 5, deviceSlowAt + 5
	for name, tc := range map[string]struct {
		signature string
		series    []Series
		// verdict, and the confidence of a supported one.
		verdict, confidence string
		says                string
	}{
		"CPU rose over its level":           {"device_resource_pressure", []Series{of(cpu, 30, 85, earlier)}, signatures.Supported, ConfidenceHigh, "starting value"},
		"CPU rose below its level":          {"device_resource_pressure", []Series{of(cpu, 20, 55, earlier)}, signatures.Contradicted, "", "below the 70%"},
		"CPU stayed flat":                   {"device_resource_pressure", []Series{of(cpu, 30, 30, earlier)}, signatures.Contradicted, "", "stayed within"},
		"CPU stayed high all along":         {"device_resource_pressure", []Series{of(cpu, 85, 85, earlier)}, signatures.Contradicted, "", "stayed within"},
		"CPU rose after the step slowed":    {"device_resource_pressure", []Series{of(cpu, 30, 85, later)}, signatures.Contradicted, "", ""},
		"CPU held its level long before":    {"device_resource_pressure", []Series{of(cpu, 30, 85, deviceSlowAt-20)}, signatures.Supported, ConfidenceLow, "does not say why it began then"},
		"nothing measured":                  {"device_resource_pressure", nil, signatures.MissingEvidence, "", ""},
		"memory grew":                       {"device_memory_growth", []Series{of(memory, 300, 500, earlier)}, signatures.Supported, ConfidenceHigh, "starting value"},
		"memory grew by under 100 MiB":      {"device_memory_growth", []Series{of(memory, 300, 390, earlier)}, signatures.Contradicted, "", "below the"},
		"memory grew by under a fifth":      {"device_memory_growth", []Series{of(memory, 900, 1040, earlier)}, signatures.Contradicted, "", "below the"},
		"memory stayed flat":                {"device_memory_growth", []Series{of(memory, 300, 300, earlier)}, signatures.Contradicted, "", "stayed within"},
		"hot, with the CPU":                 {"device_thermal", []Series{of(heat, 34, 43, earlier), of(cpu, 30, 85, earlier)}, signatures.Supported, ConfidenceMedium, "only a sign"},
		"hot, with late frames":             {"device_thermal", []Series{of(heat, 34, 43, earlier), of(jank, 2, 30, earlier)}, signatures.Supported, ConfidenceMedium, "only a sign"},
		"hot, with neither measured":        {"device_thermal", []Series{of(heat, 34, 43, earlier)}, signatures.MissingEvidence, "", ""},
		"hot, with the CPU flat":            {"device_thermal", []Series{of(heat, 34, 43, earlier), of(cpu, 30, 30, earlier)}, signatures.Contradicted, "", "rose with its temperature"},
		"warmer, but not hot":               {"device_thermal", []Series{of(heat, 28, 36, earlier), of(cpu, 30, 85, earlier)}, signatures.Contradicted, "", "below the 40"},
		"hot from the start, a little more": {"device_thermal", []Series{of(heat, 40, 42.4, earlier), of(cpu, 30, 85, earlier)}, signatures.Contradicted, "", ""},
		"temperature stayed flat":           {"device_thermal", []Series{of(heat, 34, 34, earlier), of(cpu, 30, 85, earlier)}, signatures.Contradicted, "", "stayed within"},
		"janky frames rose first":           {"device_ui_jank", []Series{of(jank, 2, 30, earlier)}, signatures.Supported, ConfidenceHigh, "starting value"},
		"janky frames rose a little":        {"device_ui_jank", []Series{of(jank, 2, 9, earlier)}, signatures.Contradicted, "", "below the 12%"},
		"janky frames rose with the step":   {"device_ui_jank", []Series{of(jank, 2, 30, deviceSlowAt)}, signatures.Supported, ConfidenceLow, "may be its effect"},
		"janky frames rose after the step":  {"device_ui_jank", []Series{of(jank, 2, 30, later)}, signatures.Contradicted, "", ""},
		"frames took longer":                {"device_ui_jank", []Series{of(p90, 14, 48, earlier)}, signatures.Supported, ConfidenceHigh, "starting value"},
		"frames took longer, but in time":   {"device_ui_jank", []Series{of(p90, 10, 22, earlier)}, signatures.Contradicted, "", "below the 32 ms"},
		"frames stayed on time":             {"device_ui_jank", []Series{of(jank, 2, 2, earlier), of(p90, 14, 14, earlier)}, signatures.Contradicted, "", "stayed within"},
	} {
		t.Run(name, func(t *testing.T) {
			hypotheses, verdicts := explainDevices(t, deviceGraph(false, onPixel("Open search")), append([]Series{slowStep(deviceSlowAt)}, tc.series...)...)
			v, h := deviceVerdict(verdicts, tc.signature), hypothesisFor(hypotheses, tc.signature)
			if v.Verdict != tc.verdict || (h != nil) != (tc.verdict == signatures.Supported) {
				t.Fatalf("verdict %+v, hypothesis %+v", v, h)
			}
			said := strings.Join(v.Reasons, "; ")
			if h != nil {
				said = strings.Join(h.ConfidenceReasons, "; ")
				if h.Confidence != tc.confidence || !slices.Contains(h.Nodes, "device:Pixel 8") {
					t.Fatalf("%+v", h)
				}
			}
			if !strings.Contains(said, tc.says) {
				t.Fatalf("%q does not say %q", said, tc.says)
			}
		})
	}
}

// A slow climb counts from when it passed its level, not from when it left
// its baseline.
func TestADeviceClimbCountsFromItsLevel(t *testing.T) {
	climb := deviceSamples("Pixel 8", "cpu_pct", 30, 30, 0)
	for i := 22; i < deviceBuckets; i++ {
		climb.Points[i].Value = min(30+float64(i-21)*3, 92)
	}
	// It passed 70% at bucket 35, two and a half minutes before the step slowed.
	hypotheses, _ := explainDevices(t, deviceGraph(false, onPixel("Open search")), slowStep(deviceSlowAt), climb)
	if h := hypothesisFor(hypotheses, "device_resource_pressure"); h == nil || h.Confidence != ConfidenceHigh {
		t.Fatalf("%+v", h)
	}
	// Before a step that slowed at bucket 28 it had not.
	hypotheses, verdicts := explainDevices(t, deviceGraph(false, onPixel("Open search")), slowStep(28), climb)
	if h := hypothesisFor(hypotheses, "device_resource_pressure"); h != nil {
		t.Fatalf("%+v (%+v)", h, verdicts)
	}
}

func TestDeviceEvidenceIsOfWhatTheDeviceRan(t *testing.T) {
	cpu := deviceSamples("Pixel 8", "cpu_pct", 30, 85, deviceSlowAt-5)
	for name, tc := range map[string]struct {
		graph               Graph
		verdict, confidence string
	}{
		"it ran the step":               {deviceGraph(false, onPixel("Open search")), signatures.Supported, ConfidenceHigh},
		"so did another":                {deviceGraph(false, onPixel("Open search"), GraphRun{Transaction: "Search", Action: "Open search", Device: "Galaxy S24"}), signatures.Supported, ConfidenceMedium},
		"it ran another step":           {deviceGraph(false, onPixel("Open cart")), signatures.MissingEvidence, ""},
		"or some rows were not placed":  {deviceGraph(true, onPixel("Open cart")), signatures.Supported, ConfidenceLow},
		"nothing says what it ran":      {deviceGraph(false), signatures.Supported, ConfidenceLow},
		"rows that name no transaction": {deviceGraph(false, GraphRun{Action: "Open search", Device: "Pixel 8"}), signatures.Supported, ConfidenceHigh},
	} {
		t.Run(name, func(t *testing.T) {
			hypotheses, verdicts := explainDevices(t, tc.graph, slowStep(deviceSlowAt), cpu)
			h := hypothesisFor(hypotheses, "device_resource_pressure")
			if v := deviceVerdict(verdicts, "device_resource_pressure"); v.Verdict != tc.verdict || h != nil && h.Confidence != tc.confidence {
				t.Fatalf("%+v %+v", v, h)
			}
			if h != nil && tc.confidence == ConfidenceLow && !slices.Contains(h.ConfidenceReasons, ReasonDeviceUnplaced) {
				t.Fatalf("%q", h.ConfidenceReasons)
			}
		})
	}
	// The same name in another transaction is another step.
	graph := deviceGraph(false, GraphRun{Transaction: "Pay", Action: "Open search", Device: "Pixel 8"})
	walk := newGraphWalker(graph).from([]string{TransactionNodeID("Search")})
	if reachedDevices(walk.reach()) != 0 {
		t.Fatal("a transaction reached the device of another's step")
	}
	walk = newGraphWalker(graph).from([]string{ActionNodeID("Open search")})
	if path := walk.path([]string{DeviceNodeID("Pixel 8")}); !slices.Equal(path, []string{"action:Open search", "device:Pixel 8"}) {
		t.Fatalf("%q", path)
	}
}

// A dependency that slowed before the step stays ahead of a device that came
// under pressure only once the step was slow.
func TestABackendCauseOutranksLaterDevicePressure(t *testing.T) {
	backend := detectSeries("dependency/appium:devices.lab.local/server_ms", steady(deviceBuckets*3))
	backend.Measures, backend.Role = signatures.KindDownstreamLatency, RoleCause
	for i := (deviceSlowAt - 4) * 3; i < len(backend.Points); i++ {
		backend.Points[i].Value += 390
	}
	graph := deviceGraph(false, onPixel("Open search"))
	for _, at := range []int{deviceSlowAt, deviceSlowAt + 4} {
		hypotheses, _ := explainDevices(t, graph, slowStep(deviceSlowAt), backend,
			deviceSamples("Pixel 8", "cpu_pct", 30, 95, at), deviceSamples("Pixel 8", "janky_frames_pct", 2, 40, at))
		if len(hypotheses) == 0 || hypotheses[0].Signature != "downstream_slowdown" {
			t.Fatalf("device pressure at %d: %+v", at, hypotheses)
		}
		if at > deviceSlowAt && len(hypotheses) != 1 {
			t.Fatalf("later device pressure is a cause: %+v", hypotheses)
		}
	}
}

// A device's samples are no events: a crash flood gives way before them.
func TestDeviceMetricsAreNoEvents(t *testing.T) {
	if s := deviceSamples("Lab/Pixel 8", "cpu_pct", 1, 1, 0); s.eventRule() != "" || deviceEvents(s.ID) || !slices.Equal(seriesNodes(s), []string{"device:Lab/Pixel 8"}) || s.role() != RoleCause {
		t.Fatalf("%+v", seriesNodes(s))
	}
	if !deviceEvents("device/Pixel 8/app_crashes") || deviceEvents("transaction/device/cpu_pct") {
		t.Fatal("a crash series is one of events")
	}
}
