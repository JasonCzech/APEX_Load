package signatures

// ProviderEvent: a monitoring provider recorded a problem, a change, a firing
// alert, a target down or a burst of error logs on something the symptom
// depends on, no later than the symptom began. It says that something happened
// there, not what, so on its own it is never better than medium; where a
// metric of the same entity supports another signature, the event supports that
// one instead.
var ProviderEvent = Signature{
	Name:          "provider_event",
	Title:         "Provider event",
	Required:      []string{KindProviderEvent},
	Indicators:    []Indicator{{KindProviderEvent, Increase}},
	Symptoms:      symptomsOfInference,
	Competing:     []string{"resource_pressure"},
	Falsification: "the provider's event is about something the symptom does not use, or was raised by the slowdown itself: the entity's own metrics did not change before the symptom",
	DisproofNeeds: "whether the slowdown itself raised the event was not measured",
	Ceiling:       "medium",
	CeilingReason: "a provider's event says that something happened on what the symptom depends on, not how it caused the symptom",
}
