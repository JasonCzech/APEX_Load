package signatures

// DownstreamSlowdown: a dependency the symptom's actions call took longer to
// answer, after connection set-up, as the run's own requests measured it.
var DownstreamSlowdown = Signature{
	Name:          "downstream_slowdown",
	Title:         "Slow dependency",
	Required:      []string{KindDownstreamLatency},
	Indicators:    []Indicator{{KindDownstreamLatency, Increase}},
	Symptoms:      []string{KindLatency, KindThroughput},
	Competing:     []string{"resource_pressure", "database_wait", "pool_exhaustion"},
	Falsification: "the dependency's server time stays at its baseline while the symptom holds",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
}

// DownstreamErrors: requests to a dependency the symptom's actions call began
// to fail.
var DownstreamErrors = Signature{
	Name:          "downstream_errors",
	Title:         "Failing dependency",
	Required:      []string{KindDownstreamErrors},
	Indicators:    []Indicator{{KindDownstreamErrors, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"rate_limited", "network_phase"},
	Falsification: "the failures are confined to dependencies the affected transactions do not call",
	ErrorClasses:  []string{ErrorsHTTP5xx},
}

// Downstream reports whether a signature names a dependency rather than what
// is behind it.
func Downstream(name string) bool {
	return name == DownstreamSlowdown.Name || name == DownstreamErrors.Name
}
