package signatures

// NodePressure: a cluster node ran short of memory, disk or process IDs, or
// stopped being ready, or pods were evicted, so what ran there was squeezed
// or moved. It feeds a symptom already under way too.
var NodePressure = Signature{
	Name:          "node_pressure",
	Title:         "Node pressure",
	Required:      []string{KindNodeCondition, KindEviction},
	Indicators:    []Indicator{{KindNodeCondition, Increase}, {KindEviction, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"resource_pressure", "cold_start"},
	LeadsTo:       []string{"replicas_lost"},
	Falsification: "This is wrong if affected pods ran on other nodes.",
	Phases:        []PhaseIndicator{{Phase: PhaseConnect}, {Phase: PhaseServer}},
	InWindow:      true,
	NeedsPlace:    true,
}
