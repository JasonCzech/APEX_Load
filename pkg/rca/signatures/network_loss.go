package signatures

// NetworkLoss: hosts or pods behind the affected dependencies dropped packets
// or sent TCP segments again, so set-up and transfers waited for the
// retransmission timer.
var NetworkLoss = Signature{
	Name:          "network_loss",
	Required:      []string{KindNetLoss},
	Indicators:    []Indicator{{KindNetLoss, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"network_phase", "retries"},
	Falsification: "This is wrong if connect and download times stay flat.",
	Phases:        []PhaseIndicator{{Phase: PhaseConnect}, {Phase: PhaseTLS}, {Phase: PhaseDownload}},
}
