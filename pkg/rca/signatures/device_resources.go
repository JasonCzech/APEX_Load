package signatures

// The device signatures explain a slow or failing app step by the device that
// ran it. Their levels are starting values (rca.DeviceMetrics): no physical
// device has calibrated them.

// DeviceResourcePressure: the app used most of its device's CPU, so its steps
// waited for it.
var DeviceResourcePressure = Signature{
	Name:          "device_resource_pressure",
	Title:         "App CPU pressure on device",
	Required:      []string{KindDeviceCPU},
	Indicators:    []Indicator{{KindDeviceCPU, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"downstream_slowdown", "device_thermal"},
	Falsification: "This is wrong if devices on which the app used little CPU show the same symptom.",
	DisproofNeeds: "whether devices on which the app used little CPU show the same symptom was not compared",
}

// DeviceMemoryGrowth: the app's memory kept growing, so its steps slowed for
// garbage collection and paging, or the system stopped it.
var DeviceMemoryGrowth = Signature{
	Name:          "device_memory_growth",
	Title:         "App memory growth on device",
	Required:      []string{KindDeviceMemory},
	Indicators:    []Indicator{{KindDeviceMemory, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"downstream_slowdown", "device_resource_pressure"},
	Falsification: "This is wrong if the symptom stays after the app is restarted, with its memory back to where it started.",
	DisproofNeeds: "only a run that restarts the app while the symptom lasts can tell",
}

// DeviceThermal: the device ran hot, and a hot device slows its processor.
// Its battery's temperature alone does not say that it did: the app's CPU
// share or its slow frames must have risen beside it.
var DeviceThermal = Signature{
	Name:       "device_thermal",
	Title:      "Hot device",
	Required:   []string{KindDeviceTemperature},
	Indicators: []Indicator{{KindDeviceTemperature, Increase}},
	Refuses: func(o Observation) (string, bool) {
		switch {
		case o.Beside.Up:
			return "", false
		case !o.Beside.Any:
			return "neither the CPU nor the frames of the device that ran hot were measured, so nothing shows that it slowed", true
		case o.Beside.Unjudged:
			return "the CPU and frames of the device that ran hot were not judged through the symptom's window", true
		}
		return "neither the CPU nor the frames of the device that ran hot rose with its temperature", false
	},
	Symptoms:      symptomsOfService,
	Competing:     []string{"device_resource_pressure", "downstream_slowdown"},
	Falsification: "This is wrong if a cool device of the same model shows the same symptom.",
	DisproofNeeds: "whether a cool device of the same model shows the same symptom was not compared",
	Ceiling:       "medium",
	CeilingReason: "a battery's temperature is only a sign that a device slowed itself down, which nothing measures",
}

// DeviceUIJank: the app drew its frames late, so its steps waited for the
// screen. Work that slowed the step can delay frames as well, so frames that
// went late with the symptom are weak evidence.
var DeviceUIJank = Signature{
	Name:          "device_ui_jank",
	Title:         "Late frames on device",
	Required:      []string{KindDeviceJank},
	Indicators:    []Indicator{{KindDeviceJank, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"device_resource_pressure", "downstream_slowdown"},
	Falsification: "This is wrong if the step is as slow where the app's frames were on time.",
	DisproofNeeds: "whether the step is as slow where the app's frames were on time was not compared",
}

// DeviceHarnessLatency: the way to the devices got slower (their hub, device
// farm or the network to it), so steps took longer that the app did not slow.
// It names what the load was run with, not the system under test.
var DeviceHarnessLatency = Signature{
	Name:          "device_harness_latency",
	Title:         "Slow device hub",
	Required:      []string{KindDeviceHarness},
	Indicators:    []Indicator{{KindDeviceHarness, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"load_generator", "downstream_slowdown", "device_resource_pressure"},
	Falsification: "This is wrong if the same steps are as slow on a device attached to the load generator itself.",
	DisproofNeeds: "only the same steps on a device attached to the load generator can tell",
}

// AboutDevice reports whether a signature is about a mobile device, the app on
// it or the way to it.
func AboutDevice(name string) bool {
	switch name {
	case DeviceAppCrash.Name, DeviceResourcePressure.Name, DeviceMemoryGrowth.Name, DeviceThermal.Name, DeviceUIJank.Name, DeviceHarnessLatency.Name:
		return true
	}
	return false
}
