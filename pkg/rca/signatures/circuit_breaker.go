package signatures

// CircuitBreaker: a circuit breaker opened, so calls to the dependency behind
// it failed at once without reaching it.
var CircuitBreaker = Signature{
	Name:          "circuit_breaker",
	Title:         "Circuit breaker open",
	Required:      []string{KindBreakerOpen},
	Indicators:    []Indicator{{KindBreakerOpen, Increase}},
	Symptoms:      []string{KindErrors},
	Competing:     []string{"retries", "rate_limited"},
	Falsification: "This is wrong if calls still reached the dependency.",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
}
