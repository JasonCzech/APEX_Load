package rca

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

func TestDeviceCohort(t *testing.T) {
	for _, tc := range [][4]string{
		{"Android", "14", "Pixel 8", "Pixel 8 · Android 14"},
		{"iOS", "17.6.1", "iPhone15,2", "iPhone15,2 · iOS 17"},
		{"Android", "14", "", ""},
		{"Android", "", "Pixel 8", ""},
		{"", "14", "Pixel 8", ""},
	} {
		if got := DeviceCohort(tc[0], tc[1], tc[2]); got != tc[3] {
			t.Errorf("%v: %q", tc, got)
		}
	}
}

func TestMatchDeviceCohorts(t *testing.T) {
	launches := func(label string, ms float64) Series { return deviceSamples(label, "launch_cold_ms", ms, ms, 0) }
	const emulator = "Android 14 · eeeeee" // The tag of every first emulator of a host.
	had := map[string]DeviceKind{"a": {"Pixel 8", "shop", ""}, "b": {"Pixel 8", "shop", ""}, "s24": {"Galaxy S24", "shop", ""}, "x": {"", "shop", ""},
		"pay": {"Pixel 8", "pay", ""}, "moved": {"Pixel 8", "pay", ""}, "ipad 18.1": {"", "shop", "aaaaaa iOS 18"}, "emulator": {"Pixel 4", "shop", emulator}}
	ran := map[string]DeviceKind{"a": {"Pixel 8", "shop", ""}, "b": {"Pixel 8", "shop", ""}, "c": {"Pixel 8", "shop", ""}, "y": {"", "shop", ""}, "moved": {"Pixel 8", "shop", ""},
		"ipad 18.2": {"", "shop", "aaaaaa iOS 18"}, "ipad 19.0": {"", "shop", "aaaaaa iOS 19"}, "ipad pay": {"", "pay", "aaaaaa iOS 18"}, "emulated 8": {"Pixel 8", "shop", emulator}, "emulated": {"", "shop", emulator}}
	for name, tc := range map[string]struct {
		run, base []Series
		// value is the median the device is compared with, 0 for none.
		value              float64
		matched, unmatched string
	}{
		"the same device":              {[]Series{launches("a", 9)}, []Series{launches("a", 1000), launches("b", 2000)}, 1000, "", ""},
		"another of its kind":          {[]Series{launches("b", 9)}, []Series{launches("a", 1000), launches("s24", 5000)}, 1000, "b", ""},
		"several of its kind":          {[]Series{launches("c", 9)}, []Series{launches("a", 1000), launches("b", 2000)}, 1500, "c", ""},
		"none of its kind":             {[]Series{launches("b", 9)}, []Series{launches("s24", 5000)}, 0, "", "b"},
		"of no known kind":             {[]Series{launches("y", 9)}, []Series{launches("x", 1000)}, 0, "", "y"},
		"its kind was too rare there":  {[]Series{launches("b", 9)}, []Series{deviceSamples("a", "launch_warm_ms", 5, 5, 0)}, 0, "", "b"},
		"a cause is no symptom":        {[]Series{deviceSamples("b", "cpu_pct", 9, 9, 0)}, []Series{deviceSamples("a", "cpu_pct", 5, 5, 0)}, 0, "", ""},
		"an action is no device":       {[]Series{slowStep(1)}, []Series{launches("a", 1000)}, 0, "", ""},
		"cold launches are not warm":   {[]Series{deviceSamples("b", "launch_warm_ms", 9, 9, 0)}, []Series{launches("a", 1000)}, 0, "", "b"},
		"its kind ran another script":  {[]Series{launches("b", 9)}, []Series{launches("pay", 1000)}, 0, "", "b"},
		"beside others that did":       {[]Series{launches("c", 9)}, []Series{launches("pay", 9000), launches("a", 1000)}, 1000, "c", ""},
		"itself, but another script":   {[]Series{launches("moved", 9)}, []Series{launches("moved", 9000)}, 0, "", "moved"},
		"itself, and its kind as now":  {[]Series{launches("moved", 9)}, []Series{launches("moved", 9000), launches("a", 1000)}, 1000, "moved", ""},
		"itself, after a minor update": {[]Series{launches("ipad 18.2", 9)}, []Series{launches("ipad 18.1", 1000)}, 1000, "", ""},
		"itself, after a major one":    {[]Series{launches("ipad 19.0", 9)}, []Series{launches("ipad 18.1", 1000)}, 0, "", "ipad 19.0"},
		"updated, and another script":  {[]Series{launches("ipad pay", 9)}, []Series{launches("ipad 18.1", 1000)}, 0, "", "ipad pay"},
		"another emulator, one serial": {[]Series{launches("emulated 8", 9)}, []Series{launches("emulator", 1000)}, 0, "", "emulated 8"},
		"perhaps the same emulator":    {[]Series{launches("emulated", 9)}, []Series{launches("emulator", 1000)}, 1000, "", ""},
		"driven, but measured too few": {[]Series{launches("b", 9)}, []Series{deviceSamples("b", "launch_warm_ms", 5, 5, 0), launches("a", 1000)}, 1000, "b", ""},
	} {
		base, matched, unmatched := MatchDeviceCohorts(tc.run, ran, tc.base, had)
		value := 0.0
		for _, s := range base {
			if s.ID == tc.run[0].ID {
				value = medianOf(pointValues(s.Points))
			}
		}
		if strings.Join(matched, " ") != tc.matched || strings.Join(unmatched, " ") != tc.unmatched || value < tc.value*0.98 || value > tc.value*1.02 {
			t.Errorf("%s: %v matched %q unmatched %q", name, value, matched, unmatched)
		}
	}
}

// Another device of a kind is not slower for being itself: a farm that hands out
// other units than last time gives no regression, however many the baseline had,
// how long it ran, and how much its units differ. A real one is still found.
func TestDevicesOfAKindDiffer(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 11))
	device := func(label string, usual float64, buckets int) Series {
		s := deviceSamples(label, DeviceUITime, 1, 1, 0)
		s.Points = nil
		for i := range buckets {
			s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * deviceBucket), Value: usual * (1 + 0.08*random.NormFloat64()), Valid: true, Count: 6})
		}
		return s
	}
	slower := func(spread float64, devices, buckets int, factor float64) int {
		const trials = 100
		found := 0
		for range trials {
			had, base := map[string]DeviceKind{}, []Series(nil)
			for i := range devices {
				label := fmt.Sprint("farm ", i)
				had[label] = DeviceKind{"Pixel 8", "shop", ""}
				base = append(base, device(label, 1000*(1+spread*random.NormFloat64()), buckets))
			}
			run := []Series{device("new", factor*1000*(1+spread*random.NormFloat64()), buckets)}
			base, _, _ = MatchDeviceCohorts(run, map[string]DeviceKind{"new": {"Pixel 8", "shop", ""}}, base, had)
			levels := oneLevel(buckets * 3)
			anomalies, _, _ := Detect(DetectionInput{Levels: levels, Series: run, Baseline: &DetectionBaseline{TestID: "before", Levels: levels, Series: base}}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
			if slices.ContainsFunc(anomalies, func(a Anomaly) bool { return a.Scope == ScopeLoad && a.Direction == DirectionIncrease }) {
				found++
			}
		}
		return found
	}
	for _, tc := range []struct {
		spread           float64
		devices, buckets int
	}{{0, 1, 60}, {0.05, 4, 60}, {0.1, 1, 60}, {0.1, 4, 60}, {0.15, 4, 60}, {0.15, 60, 60}, {0.15, 60, 240}} {
		if found := slower(tc.spread, tc.devices, tc.buckets, 1); found > 8 {
			t.Errorf("%+v: %d of 100 unchanged devices are slower", tc, found)
		}
	}
	if found := slower(0.05, 4, 60, 1.8); found < 95 {
		t.Errorf("%d of 100 slower builds were found", found)
	}
}

func TestAppBuildCandidate(t *testing.T) {
	build := RunChange{Kind: ChangeAppBuild, Scope: "phones", Subject: "com.example.shop", Before: "4.2.0", After: "4.3.0"}
	network := RunChange{Kind: ChangeRuntimeSetting, Scope: "phones", Subject: "web_runtime.network_profiles", Context: true}
	declared := build
	declared.Uncertain = true
	earlier := []float64{200, 201, 199, 202}
	for name, tc := range map[string]struct {
		changes    []RunChange
		confidence string
		says       string
	}{
		"a build the devices reported": {[]RunChange{build}, ConfidenceMedium, "app build com.example.shop of phones (4.2.0 to 4.3.0) changed"},
		"one only declared":            {[]RunChange{declared}, ConfidenceLow, "nothing confirms that these are what the devices ran"},
		"beside a network preset":      {[]RunChange{network, build}, ConfidenceMedium, "app build"},
		"a network preset alone":       {[]RunChange{network}, "", ""},
	} {
		a := comparedRun(t, tc.changes, earlier...)
		h := hypothesisFor(a.Hypotheses, signatures.ChangeIntroduced.Name)
		if len(a.Changes) != len(tc.changes) || slices.IndexFunc(a.Changes, func(c RunChange) bool { return c.Context }) == 0 && len(a.Changes) > 1 {
			t.Errorf("%s: %+v", name, a.Changes)
		}
		if tc.confidence == "" {
			if h != nil {
				t.Errorf("%s: %+v", name, h)
			}
			continue
		}
		if h == nil || h.Confidence != tc.confidence || !strings.Contains(h.ConfidenceReasons[0], tc.says) || strings.Contains(strings.Join(h.ConfidenceReasons, " "), "network") {
			t.Errorf("%s: %+v", name, h)
		}
	}
}
