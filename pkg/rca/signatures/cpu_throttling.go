package signatures

// CPUThrottling: a CPU limit held a container back, so its requests waited
// for the next scheduling period while the CPU it used looked unremarkable.
var CPUThrottling = Signature{
	Name:          "cpu_throttling",
	Required:      []string{KindCPUThrottle},
	Indicators:    []Indicator{{KindCPUThrottle, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"resource_pressure", "autoscaling_lag"},
	Falsification: "This is wrong if raising the CPU limit leaves latency unchanged.",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
	Extra: func(ctx Context, r *Result) {
		// A limit is reached by using CPU: throttling beside less use of it
		// is of something else, or of short bursts.
		if cpu := ctx.Available[KindCPU]; len(r.Supporting) > 0 && cpu.Any && cpu.Down && !cpu.Up {
			r.Score -= penaltyAgainst
			r.Reasons = append(r.Reasons, "CPU use fell while throttling rose, which a CPU limit being reached does not explain")
		}
	},
}
