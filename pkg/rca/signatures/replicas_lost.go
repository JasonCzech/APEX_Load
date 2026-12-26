package signatures

import (
	"fmt"
	"time"
)

// ReplicasLost: fewer of a workload's replicas could serve than were wanted, for
// they failed, or failed their readiness check, so those left carried the load.
// Replicas nobody wanted any more were not lost. A slow service fails its checks
// too, so a loss that only followed the symptom is its effect.
var ReplicasLost = Signature{
	Name:          "replicas_lost",
	Title:         "Lost replicas",
	Required:      []string{KindReplicasReady},
	Indicators:    []Indicator{{KindReplicasReady, Decrease}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"node_pressure", "deployment_change"},
	Falsification: "This is wrong if the symptom went on once the replicas were ready again.",
	Disproof:      disproveLoss,
	Phases:        []PhaseIndicator{{Phase: PhaseConnect}, {Phase: PhaseServer}},
	Refuses: func(o Observation) (string, bool) {
		if o.Replicas != nil && !o.Replicas.Short {
			return "fewer replicas were ready by " + o.Series + ", but nearly all of those wanted were when the symptom began", false
		}
		return "", false
	},
	Extra: outlastedReplicas,
}

// outlastedReplicas weakens a cause that was too few ready replicas when the
// symptom went on long after there were enough.
func outlastedReplicas(ctx Context, r *Result) {
	for _, o := range r.Supporting {
		if o.readyFor() <= replicasReadyLong {
			return
		}
	}
	if len(r.Supporting) > 0 {
		o := r.Supporting[0]
		r.Score -= ctx.weights().PenaltyAgainst
		r.Reasons = append(r.Reasons, fmt.Sprintf("the symptom lasted another %s once the replicas wanted were ready, by %s", o.readyFor().Round(time.Second), o.Series))
	}
}
