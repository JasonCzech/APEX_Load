package signatures

// DiskIOSaturation: a disk behind the affected dependencies was busy all the
// time, or requests queued for it.
var DiskIOSaturation = Signature{
	Name:          "disk_io_saturation",
	Title:         "Disk saturation",
	Required:      []string{KindDiskBusy, KindDiskQueue},
	Indicators:    []Indicator{{KindDiskBusy, Increase}, {KindDiskQueue, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"slow_query", "database_wait"},
	Falsification: "This is wrong if disk wait stays flat in the window.",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
}
