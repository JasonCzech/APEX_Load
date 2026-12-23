package signatures

// PayloadGrowth: a dependency the symptom's actions call began to return more
// bytes per response, so each took longer to download.
var PayloadGrowth = Signature{
	Name:          "payload_growth",
	Required:      []string{KindPayloadSize},
	Indicators:    []Indicator{{KindPayloadSize, Increase}},
	Symptoms:      []string{KindLatency, KindThroughput},
	Competing:     []string{"network_phase", "downstream_slowdown"},
	Falsification: "the bytes per response are unchanged, or the time per byte rose instead",
	Phases:        []PhaseIndicator{{Phase: PhaseDownload}},
}
