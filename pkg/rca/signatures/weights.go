package signatures

// Weights score a signature: an observation the graph connects counts fully,
// one it does not by Unconnected; one that precedes the symptom counts fully,
// one that is unordered with it by Unordered, and more for each other sign of
// its coming first. An indicator that was measured on the symptom's path and
// stayed in band contradicts with PenaltyFlat.
type Weights struct {
	Unconnected float64 `json:"unconnected"`
	Unordered   float64 `json:"unordered"`
	// PenaltyFollows is what an indicator that moved only after the symptom
	// costs.
	PenaltyFollows   float64 `json:"penalty_follows"`
	PenaltyFlat      float64 `json:"penalty_flat"`
	PenaltyFlatLoose float64 `json:"penalty_flat_loose"`
	// PenaltyAgainst is what a signature's own check that speaks against it
	// costs.
	PenaltyAgainst float64 `json:"penalty_against"`
	// BonusLoadStep is what a symptom at a load step adds to a cold start.
	BonusLoadStep float64 `json:"bonus_load_step"`
	// A symptom transaction whose extra time grew in one of a signature's
	// phases adds BonusPhase to a signature its other evidence already
	// supports; one whose extra time was dominated by a phase the signature
	// cannot explain costs it PenaltyPhase. Attribution alone never supports a
	// signature: it has no onset and no graph path.
	BonusPhase   float64 `json:"bonus_phase"`
	PenaltyPhase float64 `json:"penalty_phase"`
	// FollowsInWindow scales an InWindow indicator that followed the symptom's
	// onset: weaker than an unordered one. Their sum is capped at one unordered
	// observation's weight.
	FollowsInWindow float64 `json:"follows_in_window"`
	// SupportDecay scales each further entity of one evidence kind: the i-th
	// strongest counts SupportDecay^i of its weight, so a kind adds under twice
	// its strongest however many entities show it.
	SupportDecay float64 `json:"support_decay"`
	// ZCap is the peak z at which a stronger anomaly stops counting for more.
	ZCap float64 `json:"z_cap"`
	// BonusErrorClass is added to an already supported signature when the kind
	// of failure that rose most is one it explains.
	BonusErrorClass float64 `json:"bonus_error_class"`
	// PenaltyHealthyGenerators weakens load_generator when validity found the
	// run's slowdown, or its missed arrivals, while the generators were healthy.
	PenaltyHealthyGenerators float64 `json:"penalty_healthy_generators"`
	// State is that of a level at its limit. It explains a symptom that was
	// there throughout, or that bends with it: the load moves both, so no more
	// is known of their order. Beside a change that explains one that began it
	// only adds StateBeside to it: what was the same before cannot explain a
	// change by itself.
	State       float64 `json:"state"`
	StateBeside float64 `json:"state_beside"`
	// What a cause that is unordered with the symptom gains for a lag, for a
	// dose, and for ending with it.
	BonusLagged      float64 `json:"bonus_lagged"`
	BonusDose        float64 `json:"bonus_dose"`
	BonusCoRecovered float64 `json:"bonus_co_recovered"`
}

// DefaultWeights are the engine's.
var DefaultWeights = Weights{
	Unconnected: 0.5, Unordered: 0.6, PenaltyFollows: 0.5, PenaltyFlat: 1, PenaltyFlatLoose: 0.25, PenaltyAgainst: 0.5,
	BonusLoadStep: 0.5, BonusPhase: 0.5, PenaltyPhase: 0.5, FollowsInWindow: 0.3, SupportDecay: 0.5, ZCap: 20,
	BonusErrorClass: 0.5, PenaltyHealthyGenerators: 0.5, State: 0.6, StateBeside: 0.3,
	BonusLagged: 0.25, BonusDose: 0.1, BonusCoRecovered: 0.1,
}
