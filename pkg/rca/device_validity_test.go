package rca

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// deviceFault is a VUser without its device from one interval to before
// another; to 0 says that it never came back and did nothing more.
func deviceFault(session string, from, to int) DeviceFault {
	at := func(i int) time.Time {
		return validityStart.Add(time.Duration(i)*time.Second + 500*time.Millisecond)
	}
	f := DeviceFault{Session: session, Device: "Pixel 8 " + session, Host: "devices.lab.local", Start: at(from), End: at(from)}
	if to > 0 {
		f.End, f.Returned = validityStart.Add(time.Duration(to)*time.Second), true
	}
	return f
}

func TestDeviceLossesLeftOutAreSaid(t *testing.T) {
	input := validityRun(10)
	for more, want := range map[int]bool{0: false, 2: true} {
		input.Devices = &DeviceEvidence{Sessions: 10, Lost: []DeviceFault{deviceFault("a", 4, 7)}, MoreLost: more}
		if got := AssessValidity(input, DefaultValidityRules).Limitations; slices.Contains(got, LimitationDeviceLossesTruncated) != want {
			t.Errorf("%d more: %v", more, got)
		}
	}
}

func TestDeviceValidityRules(t *testing.T) {
	ten := func(lost ...DeviceFault) *DeviceEvidence { return &DeviceEvidence{Sessions: 10, Lost: lost} }
	for name, tc := range map[string]struct {
		devices *DeviceEvidence
		verdict string
		reasons string
		// windows are the intervals that were not valid.
		windows []int
	}{
		"no devices":              {nil, ValidityValid, "", nil},
		"every device there":      {&DeviceEvidence{Sessions: 10, Samples: 90, MissingSamples: 10}, ValidityValid, "", nil},
		"one of ten never opened": {&DeviceEvidence{Sessions: 10, Unopened: 1, Refused: []DeviceFault{deviceFault("a", 2, 0)}}, ValiditySuspect, RuleDeviceSessionUnopened, []int{2}},
		"half never opened":       {&DeviceEvidence{Sessions: 10, Unopened: 5, Refused: []DeviceFault{deviceFault("a", 2, 0)}}, ValidityInvalid, RuleDeviceSessionUnopened, []int{2}},
		// The run writes no row of when.
		"unopened, at a time not known":        {&DeviceEvidence{Sessions: 10, Unopened: 1}, ValiditySuspect, RuleDeviceSessionUnopened, nil},
		"one of ten lost, and back":            {ten(deviceFault("a", 4, 7)), ValiditySuspect, RuleDeviceLost, []int{4, 5, 6}},
		"one of ten lost for good":             {ten(deviceFault("a", 4, 0)), ValiditySuspect, RuleDeviceLost, []int{4}},
		"the only device lost":                 {&DeviceEvidence{Sessions: 1, Lost: []DeviceFault{deviceFault("a", 4, 6)}}, ValidityInvalid, RuleDeviceLost, []int{4, 5}},
		"both lost, one after the other":       {&DeviceEvidence{Sessions: 2, Lost: []DeviceFault{deviceFault("a", 2, 0), deviceFault("b", 6, 0)}}, ValidityInvalid, RuleDeviceLost, []int{2, 6}},
		"both lost, the first back by then":    {&DeviceEvidence{Sessions: 2, Lost: []DeviceFault{deviceFault("a", 2, 4), deviceFault("b", 6, 0)}}, ValiditySuspect, RuleDeviceLost, []int{2, 3, 6}},
		"one of two lost twice in an interval": {&DeviceEvidence{Sessions: 2, Lost: []DeviceFault{{Session: "a", Start: validityStart.Add(2100 * time.Millisecond), End: validityStart.Add(2200 * time.Millisecond), Returned: true}, deviceFault("a", 2, 0)}}, ValiditySuspect, RuleDeviceLost, []int{2}},
		"one lost, and one never opened":       {&DeviceEvidence{Sessions: 10, Unopened: 1, Lost: []DeviceFault{deviceFault("a", 4, 0)}}, ValiditySuspect, RuleDeviceLost + " " + RuleDeviceSessionUnopened, []int{4}},
		"too many samples missing":             {&DeviceEvidence{Sessions: 10, Samples: 80, MissingSamples: 20}, ValiditySuspect, RuleDeviceSamplesMissing, nil},
		"no sample at all":                     {&DeviceEvidence{Sessions: 10, MissingSamples: 20}, ValiditySuspect, RuleDeviceSamplesMissing, nil},
		"samples missing, half never opened":   {&DeviceEvidence{Sessions: 2, Unopened: 1, MissingSamples: 20}, ValidityInvalid, RuleDeviceSessionUnopened, nil},
	} {
		t.Run(name, func(t *testing.T) {
			input := validityRun(10)
			input.Devices = tc.devices
			// Load holds steady from the fourth interval on.
			input.SteadyLevels[0].Start = input.Intervals[3].Start
			v := AssessValidity(input, DefaultValidityRules)
			var windows []int
			for _, w := range v.Windows {
				windows = append(windows, int(w.Start.Sub(validityStart)/time.Second))
				if f := w.Findings[0]; !DeviceRule(f.Rule) || len(f.Devices) != 1 || f.Value <= 0 {
					t.Fatalf("%+v", w)
				}
			}
			if v.Verdict != tc.verdict || strings.Join(v.Reasons, " ") != tc.reasons || !slices.Equal(windows, tc.windows) || v.IntervalsJudged != 7 {
				t.Fatalf("%s for %q in %v of %d", v.Verdict, v.Reasons, windows, v.IntervalsJudged)
			}
		})
	}
}

// A lost device lowers what explains a symptom of its own time and no other,
// unless that is the way to the devices.
func TestALostDeviceAffectsOnlyItsWindow(t *testing.T) {
	during := func(from, to int) Anomaly {
		return Anomaly{Onset: validityStart.Add(time.Duration(from) * time.Second), End: validityStart.Add(time.Duration(to) * time.Second)}
	}
	assess := func(d *DeviceEvidence) Validity {
		input := validityRun(20)
		input.Devices = d
		return AssessValidity(input, DefaultValidityRules)
	}
	one, half := assess(&DeviceEvidence{Sessions: 10, Lost: []DeviceFault{deviceFault("a", 8, 10)}}), assess(&DeviceEvidence{Sessions: 2, Unopened: 1, Refused: []DeviceFault{deviceFault("a", 0, 0)}})
	missing := assess(&DeviceEvidence{Sessions: 10, MissingSamples: 20})
	for name, tc := range map[string]struct {
		validity  Validity
		symptom   Anomaly
		signature string
		ceiling   string
	}{
		"before it":                     {one, during(2, 6), signatures.DownstreamSlowdown.Name, ConfidenceHigh},
		"during it":                     {one, during(8, 12), signatures.DownstreamSlowdown.Name, ConfidenceMedium},
		"after it":                      {one, during(12, 16), signatures.DownstreamSlowdown.Name, ConfidenceHigh},
		"the hub, during it":            {one, during(8, 12), signatures.DeviceHarnessLatency.Name, ConfidenceHigh},
		"half the sessions unopened":    {half, during(12, 16), signatures.DownstreamSlowdown.Name, ConfidenceLow},
		"samples missing, of a backend": {missing, during(8, 12), signatures.DownstreamSlowdown.Name, ConfidenceHigh},
	} {
		ceiling, reason, _ := tc.validity.doubtDuring(tc.symptom, tc.signature)
		if ceiling != tc.ceiling || name == "during it" && !strings.Contains(reason.Reason, "from the devices or the way to them") {
			t.Errorf("%s: %s, %q", name, ceiling, reason.Reason)
		}
	}
}

// refusals is a hub's series of sessions it did not open, with some at bucket at.
func refusals(at int) Series {
	s := Series{ID: "device_harness/devices.lab.local/session_failures", Kind: SeriesEvent, Events: EventsRare, Role: RoleCause, Measures: signatures.KindDeviceHarness, Unit: SeriesUnitEvents,
		Observation: ObservationInterval, Bucket: deviceBucket, Nodes: []string{DependencyNodeID("appium:devices.lab.local")}, Evidence: EvidenceRef{Kind: "archive_row", Locator: "transactions.jsonl#hub=devices.lab.local"}}
	for i := range deviceBuckets {
		p := SeriesPoint{At: detectStart.Add(time.Duration(i) * deviceBucket), Valid: true}
		if i == at {
			p.Value = 4
		}
		s.Points = append(s.Points, p)
	}
	return s
}

func TestRefusedSessionsAreWeakEvidenceOfTheHub(t *testing.T) {
	for name, tc := range map[string]struct {
		at         int
		verdict    string
		confidence string
	}{
		"as the step slowed": {deviceSlowAt - 2, signatures.Supported, ConfidenceLow},
		// That it opened every session then says nothing of how fast it was.
		"long before": {0, signatures.MissingEvidence, ""},
	} {
		hypotheses, verdicts := explainDevices(t, deviceGraph(false, onPixel("Open search")), slowStep(deviceSlowAt), refusals(tc.at))
		h := hypothesisFor(hypotheses, "device_harness_latency")
		if v := deviceVerdict(verdicts, "device_harness_latency"); v.Verdict != tc.verdict || (h != nil) != (tc.confidence != "") || h != nil && (h.Confidence != tc.confidence || !strings.Contains(strings.Join(h.ConfidenceReasons, "; "), "sessions that did not open")) {
			t.Errorf("%s: %+v, %+v", name, v, h)
		}
	}
	if hypotheses, _ := explainAll(t, deviceGraph(false), refusals(deviceSlowAt)); len(hypotheses) != 0 {
		t.Fatalf("%+v", hypotheses)
	}
}

// A device whose samples are partly missing supports less, and its silence
// says nothing.
func TestMissingSamplesWeakenADevicesSeries(t *testing.T) {
	for name, tc := range map[string]struct {
		after, missing      float64
		verdict, confidence string
	}{
		"a rise":             {85, 0, signatures.Supported, ConfidenceHigh},
		"a rise, with gaps":  {85, 0.3, signatures.Supported, ConfidenceMedium},
		"no rise":            {30, 0, signatures.Contradicted, ""},
		"no rise, with gaps": {30, 0.3, signatures.MissingEvidence, ""},
	} {
		cpu := deviceSamples("Pixel 8", "cpu_pct", 30, tc.after, deviceSlowAt-5)
		cpu.MissingShare = tc.missing
		hypotheses, verdicts := explainDevices(t, deviceGraph(false, onPixel("Open search")), slowStep(deviceSlowAt), cpu)
		h := hypothesisFor(hypotheses, "device_resource_pressure")
		if v := deviceVerdict(verdicts, "device_resource_pressure"); v.Verdict != tc.verdict || (h != nil) != (tc.confidence != "") || h != nil && h.Confidence != tc.confidence {
			t.Errorf("%s: %+v, %+v", name, v, h)
		}
	}
}
