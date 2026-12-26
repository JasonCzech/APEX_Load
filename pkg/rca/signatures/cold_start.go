package signatures

// ColdStart: instances were added, restarted or killed, and new instances
// served requests before they warmed up. Replicas that were only wanted served
// nothing (autoscaling_lag), and fewer replicas or restarts than before started
// nothing. A symptom that begins at a load step fits it better.
var ColdStart = Signature{
	Name:          "cold_start",
	Title:         "Cold start",
	Required:      []string{KindScaling, KindReplicasReady},
	Indicators:    []Indicator{{KindScaling, Increase}, {KindReplicasReady, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"resource_pressure"},
	Falsification: "ready replicas, restarts and kills stay constant through the window",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
	Extra: func(ctx Context, r *Result) {
		if len(r.Supporting) > 0 && ctx.Symptom.LoadCoincident {
			r.Score += ctx.weights().BonusLoadStep
			r.Notes = append(r.Notes, "the symptom began at a load step")
		}
	},
}
