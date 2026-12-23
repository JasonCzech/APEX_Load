package signatures

import "strings"

// LoadGenerator: the load generators were short of something (CPU, memory,
// ports, garbage collection time) before the symptom began, so what the run
// measured may be theirs and not the system's. It explains every symptom of
// the run, whatever the system's own evidence says, and competes with every
// cause in the system.
var LoadGenerator = Signature{
	Name:          "load_generator",
	Required:      []string{KindGeneratorPressure, KindValidityAnomaly},
	Indicators:    []Indicator{{KindGeneratorPressure, Increase}},
	Symptoms:      symptomsOfInference,
	Competing:     []string{"resource_pressure", "network_phase", "downstream_slowdown", "downstream_errors"},
	Falsification: "the generators that were not under pressure show the same symptom, or it stays when the load is spread over more generators",
	ErrorClasses:  []string{ErrorsResourceLimit},
	// A slowdown or a missed arrival target is a validity anomaly only while
	// every generator was within its limits, so it speaks for the system.
	Extra: func(ctx Context, r *Result) {
		anomaly := ctx.Available[KindValidityAnomaly]
		if !anomaly.Any {
			return
		}
		r.Reasons = append(r.Reasons, "the generators were within their limits during the run's "+strings.Join(anomaly.Names, " and "))
		if len(r.Supporting) > 0 {
			r.Score -= penaltyHealthyGenerators
		}
	},
}

// penaltyHealthyGenerators weakens load_generator when validity found the
// run's slowdown, or its missed arrivals, while the generators were healthy.
const penaltyHealthyGenerators = 0.5
