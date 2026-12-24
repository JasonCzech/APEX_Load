package rca

import (
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// The CPU rises under a latency symptom; the memory beside it is measured too.
func TestFlatIndicators(t *testing.T) {
	const memory, elsewhere = "monitor/dynatrace/src/memory/abc", "monitor/dynatrace/src/memory/def"
	for name, tc := range map[string]struct {
		change func(*Assessment, *[]Series)
		want   []string
	}{
		"judged and unmoved":        {func(*Assessment, *[]Series) {}, []string{memory}},
		"another component's moved": {func(a *Assessment, _ *[]Series) { a.Anomalies[2].Series = elsewhere }, []string{memory}},
		"moved":                     {func(a *Assessment, _ *[]Series) { a.Anomalies[2].Series = memory }, nil},
		"cut": {func(a *Assessment, _ *[]Series) {
			a.Detection.Judged.markCut(memory, detectStart.Add(8*time.Minute), detectStart.Add(9*time.Minute))
		}, nil},
		"held at its limit": {func(a *Assessment, _ *[]Series) {
			a.StateEvidence = []StateEvidence{{ID: "s", Series: memory, State: StateSaturated}}
		}, nil},
		"samples missing": {func(_ *Assessment, s *[]Series) { (*s)[2].MissingShare = .5 }, nil},
		"no onset":        {func(a *Assessment, _ *[]Series) { a.Anomalies = a.Anomalies[1:] }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
			other := anomalies[1]
			other.ID, other.Series = "other", "monitor/dynatrace/src/unclassified/x"
			series = append(series,
				Series{ID: memory, Kind: SeriesProvider, Measures: signatures.KindMemory, Nodes: []string{EntityNodeID("dynatrace", "SERVICE-1")}},
				Series{ID: elsewhere, Kind: SeriesProvider, Measures: signatures.KindMemory, Nodes: []string{EntityNodeID("dynatrace", "SERVICE-2")}})
			judged := allJudged(series)
			hypotheses, _, _ := Hypothesize(anomalies, series, judged, graph, oneLevel(200), DefaultDetectParams)
			h := hypothesisFor(hypotheses, "resource_pressure")
			if h == nil {
				t.Fatalf("%+v", hypotheses)
			}
			a := Assessment{Anomalies: append(anomalies, other)}
			a.Detection.Judged = judged
			tc.change(&a, &series)
			if got := FlatIndicators(&a, *h, DetectionInput{Levels: oneLevel(200), Series: series}); !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
