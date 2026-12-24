package signatures

// ThreadExhaustion: a service ran out of worker threads, or work queued for
// one. The engine holds a thread count against its bound first: far from it,
// idle threads remained, and without one more threads are only weak evidence.
var ThreadExhaustion = Signature{
	Name:          "thread_exhaustion",
	Title:         "Thread exhaustion",
	Required:      []string{KindThreads, KindThreadQueue},
	Indicators:    []Indicator{{KindThreads, Increase}, {KindThreadQueue, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"pool_exhaustion", "garbage_collection"},
	Falsification: "This is wrong if idle threads remained.",
	Disproof:      disproveThreads,
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
}
