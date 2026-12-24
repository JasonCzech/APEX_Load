package signatures

import "slices"

// CPUThrottling: a CPU limit held a container back, so its requests waited
// for the next scheduling period while the CPU it used looked unremarkable.
var CPUThrottling = Signature{
	Name:          "cpu_throttling",
	Title:         "CPU throttling",
	Required:      []string{KindCPUThrottle},
	Indicators:    []Indicator{{KindCPUThrottle, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"resource_pressure", "autoscaling_lag"},
	Falsification: "This is wrong if raising the CPU limit leaves latency unchanged.",
	DisproofNeeds: "only a run with a higher CPU limit can tell",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
	Extra: func(ctx Context, r *Result) {
		// A limit is reached by using CPU: throttling beside less use of it by
		// the same container is of something else, or of short bursts. Another
		// host's CPU, which may idle because of the throttling, says nothing.
		throttled := r.decisive()
		if len(throttled) > 0 && !slices.ContainsFunc(throttled, func(o Observation) bool { return !o.Beside.Any || !o.Beside.Down || o.Beside.Up }) {
			r.Score -= ctx.weights().PenaltyAgainst
			r.Reasons = append(r.Reasons, "CPU use fell while throttling rose, which a CPU limit being reached does not explain")
		}
	},
}
