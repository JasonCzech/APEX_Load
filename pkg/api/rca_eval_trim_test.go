package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
)

// What only evaluation reads goes first, so an assessment that still says how
// long it judged lists every change; a bundle's cut leaves the stored one whole.
func TestRCATrimCutsWhatEvaluationReadsFirst(t *testing.T) {
	stored := rca.Assessment{
		Anomalies: []rca.Anomaly{{ID: "a", Role: rca.RoleCause, Nodes: []string{"n"}}},
		Detection: rca.Detection{JudgedSeriesSeconds: []rca.JudgedSeconds{{Seconds: 60}}, Spikes: []rca.Spike{{Series: "s"}}},
	}
	whole := stored
	if trimRCAAssessment(&whole, func() bool { return true }) || whole.Detection.JudgedSeriesSeconds == nil {
		t.Fatalf("cut one that fits: %+v", whole.Detection)
	}
	a := stored
	if !trimRCAAssessment(&a, func() bool { return a.Detection.JudgedSeriesSeconds == nil }) || len(a.Anomalies[0].Nodes) != 1 || len(a.Detection.Spikes) != 1 {
		t.Fatalf("%+v", a)
	}
	if !trimRCAAssessment(&a, func() bool { return a.Anomalies[0].Nodes == nil }) || len(a.Anomalies) != 1 || len(a.Detection.Spikes) != 1 {
		t.Fatalf("%+v", a)
	}
	if len(stored.Anomalies[0].Nodes) != 1 || stored.Detection.JudgedSeriesSeconds == nil {
		t.Fatalf("the stored assessment changed: %+v", stored)
	}
}
