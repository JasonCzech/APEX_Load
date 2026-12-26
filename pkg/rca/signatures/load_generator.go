package signatures

import (
	"cmp"
	"strings"
)

// LoadGenerator: the load generators were short of something (CPU, memory,
// ports, garbage collection time) before the symptom began, so what the run
// measured may be theirs and not the system's. It explains every symptom of
// the run, whatever the system's own evidence says, and competes with every
// cause in the system.
var LoadGenerator = Signature{
	Name:          "load_generator",
	Title:         "Load generator",
	Required:      []string{KindGeneratorPressure, KindValidityAnomaly},
	Indicators:    []Indicator{{KindGeneratorPressure, Increase}},
	Symptoms:      symptomsOfInference,
	Competing:     []string{"resource_pressure", "network_phase", "downstream_slowdown", "downstream_errors"},
	Falsification: "the generators that were not under pressure show the same symptom, or it stays when the load is spread over more generators",
	DisproofNeeds: "only a run with the load spread over more generators can tell",
	ErrorClasses:  []string{ErrorsResourceLimit},
	// A slowdown or a missed arrival target is a validity anomaly only while
	// every generator was within its limits, so it speaks for the system.
	Extra: func(ctx Context, r *Result) {
		anomaly := ctx.Available[KindValidityAnomaly]
		if !anomaly.Any {
			return
		}
		r.Reasons = append(r.Reasons, "the generators were within their limits during the run's "+strings.Join(validityNames(anomaly.Names), " and "))
		// They make every request, so this has to do with any symptom.
		r.Refuted = true
		if len(r.Supporting) > 0 {
			r.Score -= ctx.weights().PenaltyHealthyGenerators
		}
	},
}

// validityNames say what the run's validity found in words.
func validityNames(anomalies []string) []string {
	words := map[string]string{"open_model_shortfall": "missed arrival target", "closed_model_slowdown": "loss of throughput while responses slowed"}
	out := make([]string, len(anomalies))
	for i, name := range anomalies {
		out[i] = cmp.Or(words[name], strings.ReplaceAll(name, "_", " "))
	}
	return out
}
