package signatures

// DeviceAppCrash: the mobile app under test crashed or stopped responding
// on a device, so the steps after it failed or slowed while the app was
// down and relaunched. Its evidence is a burst in a device's own crash or
// not-responding events per bucket (the run's device observer; a backend
// counter the classifier names a crash is never evidence) anywhere in the
// symptom's window: a crash during a symptom under way feeds it too.
var DeviceAppCrash = Signature{
	Name:          "device_app_crash",
	Title:         "App crash on device",
	Required:      []string{KindAppCrash},
	Indicators:    []Indicator{{KindAppCrash, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"resource_pressure", "network_phase"},
	Falsification: "the devices' app crash and not-responding events stay at zero through the window",
	InWindow:      true,
}
