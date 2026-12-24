package signatures

// ReplicationLag: a database's replicas fell behind, so what read from them
// waited for, or did not find, what the primary already had.
var ReplicationLag = Signature{
	Name:          "replication_lag",
	Title:         "Replication lag",
	Required:      []string{KindDBReplicationLag},
	Indicators:    []Indicator{{KindDBReplicationLag, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"slow_query", "disk_io_saturation"},
	Falsification: "This is wrong if affected reads used the primary.",
	DisproofNeeds: "which database server answered the affected reads was not measured",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
}
