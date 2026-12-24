package signatures

// symptomBend is what capacity_limit alone explains: that a symptom bends at a
// load, which no moment of the run shows.
const symptomBend = "load_bend"

// CapacityLimit: latency, errors or throughput bend at a load, and something
// the symptom depends on ran out, or itself bends, at that load or the one
// before. JudgeBend judges it, from how each series answered the load.
var CapacityLimit = Signature{
	Name: "capacity_limit",
	// What can run out, or queue for what has. How long a dependency took, or
	// how often it failed, is no resource: it bends because something did.
	Required: []string{KindCPU, KindMemory, KindPool, KindThreads, KindThreadQueue, KindDBWait, KindDiskBusy, KindDiskQueue, KindCPUThrottle,
		KindGC, KindQueueDepth, KindConsumerLag, KindRateLimit, KindGPUCompute, KindKVCache, KindInferenceQueue},
	Symptoms:      []string{symptomBend},
	Competing:     []string{LoadGenerator.Name},
	Falsification: "the bend stays at the same load once the named resource is given more, or the resource has room at that load when it is measured again",
}

// weightBend is a resource that bends with the symptom, or reaches its limit
// there. The load moves both, so no more is known of their order than of what
// was at its limit throughout.
const weightBend = weightState

// JudgeBend decides it for one symptom's bend: supported by what ran out or
// bends with it, contradicted when what the symptom depends on did neither,
// and otherwise without evidence.
func (s Signature) JudgeBend(l Levels, measured bool) Result {
	r := Result{Signature: s.Name, Verdict: MissingEvidence}
	var support []contribution
	for _, state := range l.Saturated {
		r.States = append(r.States, state)
		support = append(support, state.contribution(weightBend))
	}
	switch {
	case len(support) > 0:
		r.Verdict, r.Score = Supported, grouped(support)
	case !measured:
		r.Missing = append(r.Missing, s.Required...)
	case l.Connected:
		r.Verdict, r.Score, r.Reasons = Contradicted, -penaltyFlat, l.Clear
	default:
		r.Reasons = l.Unsettled
	}
	return r
}
