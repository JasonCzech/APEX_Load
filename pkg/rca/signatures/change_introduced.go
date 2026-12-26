package signatures

// symptomShift is what change_introduced alone explains: a difference from the
// baseline run that nothing measured in the run does.
const symptomShift = "baseline_shift"

// ChangeIntroduced: the run differs from its baseline, nothing in it says why,
// and something about how it was set up changed in between. No series measures
// that, so the engine judges it by itself, after every other signature.
var ChangeIntroduced = Signature{
	Name:          "change_introduced",
	Title:         "Change since the baseline",
	Symptoms:      []string{symptomShift},
	Competing:     []string{DeploymentChange.Name, LoadGenerator.Name},
	Falsification: "a run with the change undone, and nothing else, differs from the baseline as much",
	DisproofNeeds: "only a run with the change undone can tell",
}
