package signatures

import (
	"fmt"
	"time"
)

// replicasReadyLong is how long a symptom may last once every replica wanted
// was ready before it speaks against their absence as its cause.
const replicasReadyLong = 5 * time.Minute

// AutoscalingLag: more replicas were wanted than were ready as the symptom
// began, so those there were carried the load. Scaling answers the load that
// caused the symptom, so replicas are often only wanted once it is under way:
// that is weak evidence, not a contradiction.
var AutoscalingLag = Signature{
	Name:          "autoscaling_lag",
	Title:         "Autoscaling lag",
	Required:      []string{KindReplicasDesired, KindReplicasReady},
	RequiresAll:   true,
	Indicators:    []Indicator{{KindReplicasDesired, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"cpu_throttling", "cold_start"},
	Falsification: "This is wrong if latency stayed high once replicas were ready.",
	Disproof:      disproveScaling,
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
	InWindow:      true,
	Refuses: func(o Observation) (string, bool) {
		switch {
		case o.Replicas == nil:
			return "how many of the replicas " + o.Series + " wanted were ready was not measured", true
		case !o.Replicas.Short:
			return "the replicas " + o.Series + " wanted were ready when the symptom began", false
		}
		return "", false
	},
	Extra: func(ctx Context, r *Result) {
		for _, o := range r.Supporting {
			if o.Replicas.ReadyFor <= replicasReadyLong {
				return
			}
		}
		if len(r.Supporting) > 0 {
			o := r.Supporting[0]
			r.Score -= ctx.weights().PenaltyAgainst
			r.Reasons = append(r.Reasons, fmt.Sprintf("the symptom lasted another %s once the replicas %s wanted were ready", o.Replicas.ReadyFor.Round(time.Second), o.Series))
		}
	},
}
