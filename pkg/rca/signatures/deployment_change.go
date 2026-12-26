package signatures

// DeploymentChange: something the symptom depends on was deployed, rolled out
// or rolled back as the symptom began.
var DeploymentChange = Signature{
	Name:          "deployment_change",
	Title:         "Deployment",
	Required:      []string{KindDeployEvent},
	Indicators:    []Indicator{{KindDeployEvent, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"cold_start"},
	LeadsTo:       []string{"replicas_lost"},
	Falsification: "This is wrong if the previous version shows the same symptom.",
	DisproofNeeds: "only a run against the previous version can tell",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
	InWindow:      true,
}
