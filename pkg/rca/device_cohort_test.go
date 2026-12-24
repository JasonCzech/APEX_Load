package rca

import (
	"slices"
	"strings"
	"testing"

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
	pixels := map[string]string{"a": "Pixel 8", "b": "Pixel 8", "s24": "Galaxy S24", "x": ""}
	for name, tc := range map[string]struct {
		run, base []Series
		// value is the median compared with, 0 for none.
		value              float64
		matched, unmatched string
	}{
		"the same device":             {[]Series{launches("a", 9)}, []Series{launches("a", 1000), launches("b", 2000)}, 0, "", ""},
		"another of its kind":         {[]Series{launches("b", 9)}, []Series{launches("a", 1000), launches("s24", 5000)}, 1000, "b", ""},
		"several of its kind":         {[]Series{launches("c", 9)}, []Series{launches("a", 1000), launches("b", 2000)}, 1500, "c", ""},
		"none of its kind":            {[]Series{launches("b", 9)}, []Series{launches("s24", 5000)}, 0, "", "b"},
		"of no known kind":            {[]Series{launches("y", 9)}, []Series{launches("x", 1000)}, 0, "", "y"},
		"its kind was too rare there": {[]Series{launches("b", 9)}, []Series{deviceSamples("a", "launch_warm_ms", 5, 5, 0)}, 0, "", ""},
		"a cause is no symptom":       {[]Series{deviceSamples("b", "cpu_pct", 9, 9, 0)}, []Series{deviceSamples("a", "cpu_pct", 5, 5, 0)}, 0, "", ""},
		"an action is no device":      {[]Series{slowStep(1)}, []Series{launches("a", 1000)}, 0, "", ""},
		"cold launches are not warm":  {[]Series{deviceSamples("b", "launch_warm_ms", 9, 9, 0)}, []Series{launches("a", 1000)}, 0, "", ""},
	} {
		had := map[string]string{}
		for _, s := range tc.base {
			label, _, _ := deviceMetricOf(s.ID)
			had[label] = pixels[label]
		}
		added, matched, unmatched := MatchDeviceCohorts(tc.run, map[string]string{"b": "Pixel 8", "c": "Pixel 8"}, tc.base, had)
		if strings.Join(matched, " ") != tc.matched || strings.Join(unmatched, " ") != tc.unmatched || (len(added) == 1) != (tc.value > 0) {
			t.Errorf("%s: %+v matched %q unmatched %q", name, added, matched, unmatched)
			continue
		}
		if len(added) == 1 {
			if got := medianOf(pointValues(added[0].Points)); added[0].ID != tc.run[0].ID || got < tc.value*0.98 || got > tc.value*1.02 {
				t.Errorf("%s: %s %v", name, added[0].ID, got)
			}
		}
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
