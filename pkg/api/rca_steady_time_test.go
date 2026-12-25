package api

import (
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// steadyRun is a run's one-second interval summaries: vusers at each second, 0 for
// none, with late seconds before the summaries listed.
func steadyRun(started time.Time, seconds int, vusers func(i int) int64, late map[int]float64) []IntervalSummaryRecord {
	var out []IntervalSummaryRecord
	behind := 0.0
	for i := range seconds {
		behind += late[i]
		n := vusers(i)
		if n < 0 {
			continue
		}
		active := float64(i+1) + behind
		record := IntervalSummaryRecord{Timestamp: started.Add(time.Duration(active * float64(time.Second))), ActiveRuntimeSeconds: &active, ActiveVUsers: n}
		record.SampleWindowSeconds, record.TargetTPS = 1, float64(n)
		out = append(out, record)
	}
	return out
}

// A late or missing summary ends a steady level. What the run then held at the
// same load, too broken up to be a level, is said.
func TestSteadyTimeInNoLevelIsSaid(t *testing.T) {
	started := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	steady := func(int) int64 { return 10 }
	often := map[int]float64{}
	for at := 300; at < 600; at += 25 {
		often[at] = .53
	}
	for name, tc := range map[string]struct {
		summaries []IntervalSummaryRecord
		said      []string
	}{
		"broken up to the end": {steadyRun(started, 600, steady, often), []string{"5m0s", "12 times", "2026-10-05T12:05:00Z", "0.5 s"}},
		"a peak stage broken up from its start": {steadyRun(started, 600, func(i int) int64 {
			if i < 300 {
				return 50
			}
			return 100
		}, often), []string{"another 4m31s", "4m31s of it at a load that was not judged at all: vusers=100)", "11 times", "2026-10-05T12:05:25Z"}},
		"missing intervals": {steadyRun(started, 600, func(i int) int64 {
			if i > 300 && i%40 == 0 {
				return -1
			}
			return 10
		}, nil), []string{"4m", "broke it up 7 times", "missing"}},
		"a clean run":                       {steadyRun(started, 600, steady, nil), nil},
		"one gap, and a level on each side": {steadyRun(started, 600, steady, map[int]float64{300: .53}), nil},
		"a gap close to the end":            {steadyRun(started, 600, steady, map[int]float64{560: .53}), nil},
		"short stages": {steadyRun(started, 600, func(i int) int64 {
			if i < 200 {
				return 10
			}
			return int64(10 + 10*((i/70)%2))
		}, nil), nil},
		"a ramp with gaps": {steadyRun(started, 600, func(i int) int64 {
			if i < 200 {
				return 10
			}
			return int64(10 + (i-200)/4)
		}, often), nil},
		"stages too short even whole": {steadyRun(started, 440, func(i int) int64 {
			if i < 200 {
				return 10
			}
			return int64(10 + 10*((i/70)%2))
		}, map[int]float64{230: .5, 300: .5, 370: .5}), nil},
	} {
		limitations := steadyTimeLimitations(tc.summaries, started, rca.ArrivalClosed, archiveLoadLevels(tc.summaries, started, rca.ArrivalClosed))
		if len(limitations) != min(len(tc.said), 1) {
			t.Errorf("%s: %+v", name, limitations)
			continue
		}
		for _, text := range tc.said {
			if limitations[0].Code != limitationSteadyTimeNotJudged || !strings.Contains(limitations[0].Detail, text) {
				t.Errorf("%s: no %q in %+v", name, text, limitations[0])
			}
		}
	}
	// An open model holds a rate, whatever its VUsers do.
	summaries := steadyRun(started, 600, steady, often)
	for i := range summaries {
		summaries[i].ActiveVUsers = int64(5 + i%7)
	}
	if got := steadyTimeLimitations(summaries, started, rca.ArrivalOpen, archiveLoadLevels(summaries, started, rca.ArrivalOpen)); len(got) != 1 {
		t.Errorf("open: %+v", got)
	}
	// A pause is no lost time, with summaries through it or without.
	for name, reported := range map[string]bool{"reported": true, "silent": false} {
		var paused []IntervalSummaryRecord
		for i := range 1000 {
			active := float64(i + 1)
			switch {
			case i >= 300 && i < 700 && !reported:
				continue
			case i >= 700:
				active -= 400
			case i >= 300:
				active = 300
			}
			record := IntervalSummaryRecord{Timestamp: started.Add(time.Duration(i+1) * time.Second), ActiveRuntimeSeconds: &active, ActiveVUsers: 10}
			record.SampleWindowSeconds = 1
			paused = append(paused, record)
		}
		if got := steadyTimeLimitations(paused, started, rca.ArrivalClosed, archiveLoadLevels(paused, started, rca.ArrivalClosed)); len(got) != 0 {
			t.Errorf("a %s pause: %+v", name, got)
		}
	}
	// With no level at all, load_levels_unavailable says it.
	if got := steadyTimeLimitations(summaries, started, rca.ArrivalOpen, nil); len(got) != 0 {
		t.Errorf("no level: %+v", got)
	}
}
