package signatures

// NetworkLoss: hosts or pods behind the affected dependencies dropped packets
// or sent TCP segments again, so set-up, answers and transfers waited for the
// retransmission timer. On a connection already open the wait is before the
// first byte, so connect and download times that stay flat disprove nothing:
// the falsification check is on the drops and retransmits themselves.
var NetworkLoss = Signature{
	Name:          "network_loss",
	Title:         "Packet loss",
	Required:      []string{KindNetLoss},
	Indicators:    []Indicator{{KindNetLoss, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"network_phase", "retries"},
	Falsification: "This is wrong if drops and retransmitted segments stay flat while the symptom holds.",
	Phases:        []PhaseIndicator{{Phase: PhaseConnect}, {Phase: PhaseTLS}, {Phase: PhaseServer}, {Phase: PhaseDownload}},
}
