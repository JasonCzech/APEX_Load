package rca

import (
	"fmt"
	"math"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// ThreadsNearBound is the part of its bound a thread count must reach before
// a service can be said to have run out of threads.
const ThreadsNearBound = 0.9

// threadFit is how far more threads in use explain a symptom: they do near
// their bound, not while idle ones remained, and without a known bound they
// are only weak evidence. A use counts by what it was as the symptom began.
func threadFit(a, symptom Anomaly, s Series, confirm int) dependencyFit {
	reached, bound := a.from+a.Effect, s.Semantics.Bound
	if s.Semantics.Polarity == signatures.LowerIsWorse {
		// What is left: idle threads, down to none.
		if bound.Source == "" || a.from <= bound.Value {
			return dependencyFit{ceiling: ConfidenceLow, reason: "how many threads " + s.ID + " may leave idle is not known"}
		}
		if share := (reached - bound.Value) / (a.from - bound.Value); share > 1-ThreadsNearBound {
			return idleThreads(s, fmt.Sprintf("%s fell only to %.3g, %.0f%% of what it was: idle threads remained", s.ID, reached, math.Round(share*100)))
		}
		return dependencyFit{}
	}
	if use, known := useAround(s, symptom.Onset, a.OnsetUncertainty+symptom.OnsetUncertainty, confirm); known {
		reached = use
	}
	if bound.Source == "" || bound.Value <= 0 {
		return dependencyFit{ceiling: ConfidenceLow, reason: "how many threads " + s.ID + " counts at most is not known, so more of them is weak evidence that none was left"}
	}
	if reached < ThreadsNearBound*bound.Value {
		return idleThreads(s, fmt.Sprintf("%s was only at %.3g of at most %.3g when the symptom began: idle threads remained", s.ID, reached, bound.Value))
	}
	return dependencyFit{}
}

// idleThreads is what the threads left idle make of a rise: no part of the cause,
// but for a value that stands for several pools, of which one may have had none left.
func idleThreads(s Series, reason string) dependencyFit {
	if s.Semantics.Blended {
		ceiling, said := roomSaid(s, reason)
		return dependencyFit{ceiling: ceiling, reason: said}
	}
	return dependencyFit{slight: true, reason: reason}
}
