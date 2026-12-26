package signatures

// CacheMissStorm: a cache began to miss (it was flushed, restarted, or its
// keys expired together), so the calls it used to answer went to what is
// behind it.
var CacheMissStorm = Signature{
	Name:          "cache_miss_storm",
	Title:         "Cache misses",
	Required:      []string{KindCacheHit},
	Indicators:    []Indicator{{KindCacheHit, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"slow_query", "cold_start"},
	Falsification: "This is wrong if the backend call rate did not rise.",
	DisproofNeeds: "how often the backend behind the cache was called was not compared",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
}
