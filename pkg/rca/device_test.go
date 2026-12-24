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
	m := DeviceMetrics[i]
	s := Series{ID: m.SeriesID(label), Kind: SeriesDeviceMetric, Measures: m.Kind, Unit: m.Unit, Observation: ObservationInterval,
		Bucket: deviceBucket, Evidence: EvidenceRef{Kind: "interval", Locator: "interval_summaries.jsonl#device=" + label}}
	if m.Kind == "" {
		s.Kind, s.Role = SeriesLatency, RoleSymptom
	}
	if m.Harness {
		s.Nodes = []string{DependencyNodeID("appium:" + label)}
	}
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
	hypotheses, verdicts := explainAll(t, graph, series...)
	if len(verdicts) != 1 {
		t.Fatalf("%d symptoms", len(verdicts))
	}
	return hypotheses, verdicts[0]
}

func explainAll(t *testing.T, graph Graph, series ...Series) ([]Hypothesis, []SymptomVerdicts) {
	t.Helper()
	levels := oneLevel(deviceBuckets * 3)
	budgeter := NewBudgeter(DefaultBudget, nil, nil)
	anomalies, _, _ := Detect(DetectionInput{Levels: levels, Series: series}, DefaultDetectParams, budgeter)
	hypotheses, verdicts, _, _ := hypothesize(anomalies, series, allJudged(series), graph, levels, DefaultParams, nil, nil, nil, runStates{})
	return hypotheses, verdicts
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

// The bar of every device metric is one rule: a level that matters in itself,
// and that is news, clearly above what the metric usually was just before. Each
// of these devices was over its level all along, or warmed up to its usual one.
func TestDeviceBarIsNews(t *testing.T) {
	const cpu, memory, p90 = "cpu_pct", "mem_pss_mb", "frame_p90_ms"
	const earlier = deviceSlowAt - 5
	warm := func(steady, after float64, at int) Series {
		s := deviceSamples("Pixel 8", memory, steady, after, at)
		for i := range 4 {
			s.Points[i].Value = 150 + (steady-150)*float64(i)/4
		}
		return s
	}
	leak := deviceSamples("Pixel 8", memory, 300, 300, 0)
	for i := 10; i < deviceBuckets; i++ {
		leak.Points[i].Value = 300 + 12*float64(i-10)
	}
	for name, tc := range map[string]struct {
		signature  string
		series     Series
		confidence string
	}{
		"a warm app, 30 MiB more":           {"device_memory_growth", warm(400, 430, earlier), ""},
		"a warm app, 50 MiB more":           {"device_memory_growth", warm(400, 450, 30), ""},
		"a warm app that then grew":         {"device_memory_growth", warm(400, 900, earlier), ConfidenceHigh},
		"a leak that passed it long before": {"device_memory_growth", leak, ConfidenceLow},
		"a busy app, a little busier":       {"device_resource_pressure", deviceSamples("Pixel 8", cpu, 72, 80, earlier), ""},
		"one that just passed the level":    {"device_resource_pressure", deviceSamples("Pixel 8", cpu, 66, 73, earlier), ""},
		"a very busy app":                   {"device_resource_pressure", deviceSamples("Pixel 8", cpu, 80, 90, earlier), ""},
		"a busy app that got much busier":   {"device_resource_pressure", deviceSamples("Pixel 8", cpu, 60, 90, earlier), ConfidenceHigh},
		"a 30 fps app, a little later":      {"device_ui_jank", deviceSamples("Pixel 8", p90, 33.4, 41, earlier), ""},
		"a 30 fps app that dropped frames":  {"device_ui_jank", deviceSamples("Pixel 8", p90, 33.4, 90, earlier), ConfidenceHigh},
	} {
		t.Run(name, func(t *testing.T) {
			hypotheses, verdicts := explainDevices(t, deviceGraph(false, onPixel("Open search")), slowStep(deviceSlowAt), tc.series)
			h := hypothesisFor(hypotheses, tc.signature)
			if (h != nil) != (tc.confidence != "") || h != nil && h.Confidence != tc.confidence {
				t.Fatalf("%+v (%+v)", h, deviceVerdict(verdicts, tc.signature))
			}
			if v := deviceVerdict(verdicts, tc.signature); h == nil && v.Verdict != signatures.Contradicted {
				t.Fatalf("%+v", v)
			}
		})
	}
}

// Sessions that reported one label may be of several devices, so what is
// measured of it explains no more than that of several labels does.
func TestADeviceLabelOfSeveralSessionsIsAmbiguous(t *testing.T) {
	graph, _ := BuildGraph(GraphInput{Calls: []GraphCall{{Transaction: "Search", Action: "Open search", DependencyType: "appium", Target: "devices.lab.local"}},
		Runs: []GraphRun{onPixel("Open search")}, SharedDevices: []string{"Pixel 8"}}, nil)
	for _, metric := range []Series{deviceSamples("Pixel 8", "cpu_pct", 30, 85, deviceSlowAt-5), deviceSamples("Pixel 8", "janky_frames_pct", 2, 30, deviceSlowAt-5)} {
		for _, symptom := range []Series{slowStep(deviceSlowAt), deviceSamples("Pixel 8", DeviceUITime, 400, 900, deviceSlowAt)} {
			hypotheses, _ := explainDevices(t, graph, symptom, metric)
			if len(hypotheses) != 1 || hypotheses[0].Confidence != ConfidenceMedium || !strings.Contains(strings.Join(hypotheses[0].ConfidenceReasons, "; "), "several sessions reported the device Pixel 8") {
				t.Fatalf("%s of %s: %+v", metric.ID, symptom.ID, hypotheses)
			}
		}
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
	if walk.reachedDevices(walk.reach()).labels != 0 {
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

// The time to reach the devices is told from what they took themselves by the
// screens they showed: where those took no longer, the way there is the cause,
// where they did too both causes stay, and where the round trip was measured the
// commands' time says nothing of it.
func TestDeviceHubLatency(t *testing.T) {
	const hub, earlier = "devices.lab.local", deviceSlowAt - 5
	trip := func(after float64) Series { return deviceSamples(hub, DeviceHubRTT, 20, after, earlier) }
	command := func(after float64) Series { return deviceSamples(hub, DeviceCommandTime, 120, after, earlier) }
	detail := func(s Series) Series {
		s.Role = RoleDetail
		return s
	}
	screens := func(after float64) Series { return deviceSamples("Pixel 8", DeviceUITime, 400, after, deviceSlowAt) }
	cpu := deviceSamples("Pixel 8", "cpu_pct", 30, 85, earlier)
	for name, tc := range map[string]struct {
		series              []Series
		verdict, confidence string
		says                string
		// first is the signature that ranks first, "" for no hypothesis.
		first string
	}{
		"the hub alone":                         {[]Series{trip(250), detail(command(350)), screens(400), deviceSamples("Pixel 8", "cpu_pct", 30, 30, 0)}, signatures.Supported, ConfidenceHigh, "starting value", "device_harness_latency"},
		"the hub and the screens":               {[]Series{trip(250), screens(900)}, signatures.Supported, ConfidenceLow, "not part of that time", "device_harness_latency"},
		"the hub, the screens and the CPU":      {[]Series{trip(250), screens(900), cpu}, signatures.Supported, ConfidenceLow, "", "device_resource_pressure"},
		"the hub, with no screen timed":         {[]Series{trip(250)}, signatures.Supported, ConfidenceMedium, "nothing shows whether", "device_harness_latency"},
		"the hub, by too little for a cause":    {[]Series{trip(60), screens(400)}, signatures.Contradicted, "", "below the 70 ms", ""},
		"a slow backend, the hub flat":          {[]Series{trip(20), detail(command(120)), screens(900)}, signatures.Contradicted, "", "stayed within", ""},
		"slow commands, the hub flat":           {[]Series{trip(20), detail(command(600)), screens(900)}, signatures.Contradicted, "", "stayed within", ""},
		"commands alone, the screens flat":      {[]Series{command(400), screens(400)}, signatures.Supported, ConfidenceMedium, "no round trip", "device_harness_latency"},
		"commands and the screens":              {[]Series{command(400), screens(900)}, signatures.Supported, ConfidenceLow, "tell the two apart", "device_harness_latency"},
		"commands alone, with no screen timed":  {[]Series{command(400)}, signatures.Supported, ConfidenceLow, "may be the app's", "device_harness_latency"},
		"a slow backend, with no round trip":    {[]Series{command(120), screens(900)}, signatures.Contradicted, "", "stayed within", ""},
		"commands, by 50 ms but not by a fifth": {[]Series{deviceSamples(hub, DeviceCommandTime, 500, 580, earlier), screens(400)}, signatures.Contradicted, "", "below the 600 ms", ""},
		"a hub nothing here called":             {[]Series{deviceSamples("other.lab.local", DeviceHubRTT, 20, 250, earlier), screens(400)}, signatures.MissingEvidence, "", "", ""},
		"nothing of the way there":              {[]Series{screens(400)}, signatures.MissingEvidence, "", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			hypotheses, all := explainAll(t, deviceGraph(false, onPixel("Open search")), append([]Series{slowStep(deviceSlowAt)}, tc.series...)...)
			var verdicts SymptomVerdicts
			for _, v := range all {
				if v.Series == "action/Open search/p95_ms" {
					verdicts = v
				}
			}
			v, h := deviceVerdict(verdicts, "device_harness_latency"), hypothesisFor(hypotheses, "device_harness_latency")
			if v.Verdict != tc.verdict || (h != nil) != (tc.verdict == signatures.Supported) {
				t.Fatalf("verdict %+v, hypothesis %+v", v, h)
			}
			said := strings.Join(v.Reasons, "; ")
			if h != nil {
				said = strings.Join(h.ConfidenceReasons, "; ")
				if h.Confidence != tc.confidence || !slices.Equal(h.Nodes, []string{"dependency:appium:" + hub}) || !slices.Contains(h.Path, "dependency:appium:"+hub) {
					t.Fatalf("%+v", h)
				}
			}
			if !strings.Contains(said, tc.says) {
				t.Fatalf("%q does not say %q", said, tc.says)
			}
			if first := ""; len(hypotheses) > 0 {
				if first = hypotheses[0].Signature; first != tc.first {
					t.Fatalf("%s ranks first", first)
				}
			} else if tc.first != "" {
				t.Fatal("no hypothesis")
			}
		})
	}
}

// The rule for a slower way to the devices: it can only be the cause of a time
// that holds the way there, surely only where the round trip was measured and the
// screens did not slow, and weakly wherever that is not told.
func TestWayThereRule(t *testing.T) {
	flat, up, unjudged := signatures.Availability{Any: true}, signatures.Availability{Any: true, Up: true}, signatures.Availability{Any: true, Unjudged: true}
	none := signatures.Availability{}
	const latency, errors, throughput = signatures.KindLatency, signatures.KindErrors, signatures.KindThroughput
	for _, tc := range []struct {
		way                wayThere
		roundTrip, command string
	}{
		{wayThere{latency, false, flat}, ConfidenceHigh, ConfidenceMedium},
		{wayThere{latency, false, unjudged}, ConfidenceMedium, ConfidenceLow},
		{wayThere{latency, false, none}, ConfidenceMedium, ConfidenceLow},
		{wayThere{latency, false, up}, ConfidenceLow, ConfidenceLow},
		{wayThere{latency, true, flat}, ConfidenceLow, ConfidenceMedium},
		{wayThere{latency, true, up}, ConfidenceLow, ConfidenceLow},
		{wayThere{errors, false, flat}, ConfidenceLow, ConfidenceLow},
		{wayThere{throughput, false, flat}, ConfidenceLow, ConfidenceLow},
	} {
		trip, _ := tc.way.ceiling(true)
		command, _ := tc.way.ceiling(false)
		if trip != tc.roundTrip || command != tc.command {
			t.Errorf("%+v: %s by the round trip, %s by the commands", tc.way, trip, command)
		}
	}
}

// The hub is not blamed for what its round trip cannot have done.
func TestTheHubIsNotBlamedForTheApp(t *testing.T) {
	const earlier = deviceSlowAt - 5
	trip := func(after float64) Series {
		return deviceSamples("devices.lab.local", DeviceHubRTT, 20, after, earlier)
	}
	screens := func(after float64) Series { return deviceSamples("Pixel 8", DeviceUITime, 1000, after, deviceSlowAt) }
	settled := slowStep(deviceSlowAt)
	settled.HubTimeApart = true
	failing := deviceSamples("Pixel 8", "cpu_pct", 0, 40, deviceSlowAt)
	failing.ID, failing.Kind, failing.Measures, failing.Role, failing.Unit = "action/Open search/error_rate", SeriesErrorRate, "", "", "%"
	fewer := deviceSamples("Pixel 8", DeviceUITime, 200, 80, deviceSlowAt)
	fewer.ID, fewer.Kind, fewer.Role, fewer.Unit = "action/Open search/throughput", SeriesThroughput, "", ""
	// One of a transaction's settled steps slowed; the device's mean hides it.
	transaction := slowStep(deviceSlowAt)
	transaction.ID = "transaction/Search/p95_ms"
	launch := deviceSamples("Pixel 8", "launch_cold_ms", 900, 900, 0)
	for name, tc := range map[string]struct {
		series []Series
		says   string
	}{
		"a settled step, the mean hardly moved":       {[]Series{settled, trip(120), screens(1030)}, "not part of that time"},
		"a settled step inside a transaction":         {[]Series{transaction, settled, trip(300), screens(1030)}, "not part of that time"},
		"steps that fail":                             {[]Series{failing, trip(75), screens(1000)}, "nothing shows that it made them fail"},
		"fewer steps":                                 {[]Series{fewer, trip(75), screens(1000)}, "nothing shows that it made them fail"},
		"commands, with only a launch that was timed": {[]Series{slowStep(deviceSlowAt), deviceSamples("devices.lab.local", DeviceCommandTime, 120, 400, earlier), launch}, "may be the app's"},
	} {
		t.Run(name, func(t *testing.T) {
			hypotheses, _ := explainAll(t, deviceGraph(false, onPixel("Open search")), tc.series...)
			h := hypothesisFor(hypotheses, "device_harness_latency")
			if h == nil || h.Confidence != ConfidenceLow || !strings.Contains(strings.Join(h.ConfidenceReasons, "; "), tc.says) {
				t.Fatalf("%+v", h)
			}
		})
	}
}

// A round trip that rose by a small part of what the step did explains little.
func TestASmallHubDelayIsWeak(t *testing.T) {
	slow := slowStep(deviceSlowAt)
	for i := range slow.Points {
		if slow.Points[i].Value > 400 {
			slow.Points[i].Value += 5000
		}
	}
	hypotheses, _ := explainAll(t, deviceGraph(false, onPixel("Open search")), slow, deviceSamples("devices.lab.local", DeviceHubRTT, 20, 100, deviceSlowAt-5), deviceSamples("Pixel 8", DeviceUITime, 400, 400, 0))
	if h := hypothesisFor(hypotheses, "device_harness_latency"); h == nil || h.Confidence != ConfidenceLow || !strings.Contains(strings.Join(h.ConfidenceReasons, "; "), "too little to explain it") {
		t.Fatalf("%+v", h)
	}
}

// A device's slow launches are explained by that device and by what its steps
// called, not by another device that ran the same steps.
func TestASlowLaunchIsADevicesOwnSymptom(t *testing.T) {
	launches := deviceSamples("Pixel 8", "launch_cold_ms", 900, 2400, deviceSlowAt)
	graph := deviceGraph(true, onPixel("Open search"), GraphRun{Transaction: "Search", Action: "Open search", Device: "Galaxy S24"})
	hypotheses, _ := explainAll(t, graph, launches, deviceSamples("Pixel 8", "cpu_pct", 30, 85, deviceSlowAt-5), deviceSamples("Galaxy S24", "mem_pss_mb", 300, 900, deviceSlowAt-5))
	if len(hypotheses) != 1 || hypotheses[0].Signature != "device_resource_pressure" || hypotheses[0].Confidence != ConfidenceHigh {
		t.Fatalf("%+v", hypotheses)
	}
	walk := newGraphWalker(graph).from([]string{DeviceNodeID("Pixel 8")})
	if path := walk.path([]string{DependencyNodeID("appium:devices.lab.local")}); !slices.Equal(path, []string{"device:Pixel 8", "action:Open search", "dependency:appium:devices.lab.local"}) || walk.reachedDevices(walk.reach()).labels != 1 {
		t.Fatalf("%q of %v", path, walk.reach())
	}
	// The round trip was taken out of a launch's time, so it does not explain it.
	hypotheses, _ = explainAll(t, graph, launches, deviceSamples("devices.lab.local", DeviceHubRTT, 20, 400, deviceSlowAt-5))
	if h := hypothesisFor(hypotheses, "device_harness_latency"); h == nil || h.Confidence != ConfidenceLow {
		t.Fatalf("%+v", h)
	}
}

// A device's samples are no events: a crash flood gives way before them.
func TestDeviceMetricsAreNoEvents(t *testing.T) {
	if s := deviceSamples("Lab/Pixel 8", "cpu_pct", 1, 1, 0); s.eventRule() != "" || deviceEvents(s.ID) || !slices.Equal(seriesNodes(s), []string{"device:Lab/Pixel 8"}) || s.role() != RoleCause {
		t.Fatalf("%+v", seriesNodes(s))
	}
	if !deviceEvents("device/Pixel 8/app_crashes") || deviceEvents("device/Pixel 8/launch_cold_ms") || DeviceSeries("device/Pixel 8/hub_rtt_ms") || deviceEvents("transaction/device/cpu_pct") {
		t.Fatal("a crash series is one of events")
	}
}

// A device's confidence is for the symptom only it ran, and never covers one
// that the rows do not say it ran.
func TestDeviceConfidenceIsForTheSymptomItRan(t *testing.T) {
	cart := slowStep(deviceSlowAt)
	cart.ID = "action/Open cart/p95_ms"
	series := []Series{slowStep(deviceSlowAt), cart, deviceSamples("Pixel 8", "cpu_pct", 30, 85, deviceSlowAt-5)}
	explained := func(graph Graph) (pressure []Hypothesis, symptoms map[string]string, verdicts []SymptomVerdicts) {
		hypotheses, verdicts := explainAll(t, graph, series...)
		anomalies, _, _ := Detect(DetectionInput{Levels: oneLevel(deviceBuckets * 3), Series: series}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
		symptoms = map[string]string{}
		for _, a := range anomalies {
			symptoms[a.ID] = a.Series
		}
		for _, h := range hypotheses {
			if h.Signature == "device_resource_pressure" {
				pressure = append(pressure, h)
			}
		}
		return pressure, symptoms, verdicts
	}

	// Two devices ran the cart step, so there this cause is medium at most.
	onCart := func(device string) GraphRun { return GraphRun{Transaction: "Pay", Action: "Open cart", Device: device} }
	pressure, symptoms, _ := explained(deviceGraph(false, onPixel("Open search"), onCart("Pixel 8"), onCart("Pixel 9")))
	if len(pressure) != 1 || len(pressure[0].Symptoms) != 2 || pressure[0].Confidence != ConfidenceHigh || symptoms[pressure[0].ConfidenceSymptom] != "action/Open search/p95_ms" {
		t.Fatalf("shared device: %+v", pressure)
	}
	if reasons := strings.Join(pressure[0].ConfidenceReasons, "; "); strings.Contains(reasons, "2 devices ran") {
		t.Errorf("the reasons are another symptom's: %s", reasons)
	}

	// Some rows could not be placed, so the cart step may have run on it: that
	// stays a lead of its own, low.
	pressure, symptoms, verdicts := explained(deviceGraph(true, onPixel("Open search")))
	if len(pressure) != 2 || pressure[0].Confidence != ConfidenceHigh || pressure[1].Confidence != ConfidenceLow || !slices.Contains(pressure[1].ConfidenceReasons, ReasonDeviceUnplaced) {
		t.Fatalf("unplaced rows: %+v\n%+v", pressure, verdicts)
	}
	for i, want := range []string{"action/Open search/p95_ms", "action/Open cart/p95_ms"} {
		if h := pressure[i]; len(h.Symptoms) != 1 || h.ConfidenceSymptom != h.Symptoms[0] || symptoms[h.ConfidenceSymptom] != want {
			t.Errorf("hypothesis %d is not for %s: %+v", i, want, h)
		}
	}
}
