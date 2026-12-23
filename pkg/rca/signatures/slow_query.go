package signatures

// SlowQuery: a database's statements themselves took longer (a changed plan,
// a lost index, more rows), rather than waiting for a lock.
var SlowQuery = Signature{
	Name:          "slow_query",
	Required:      []string{KindDBQueryTime},
	Indicators:    []Indicator{{KindDBQueryTime, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"database_wait", "disk_io_saturation"},
	Falsification: "This is wrong if statement time matches the baseline.",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
	Extra: func(ctx Context, r *Result) {
		if len(r.Supporting) == 0 {
			return
		}
		// Statement time includes what the statement waited for.
		switch wait := ctx.Available[KindDBWait]; {
		case wait.Any && wait.Up:
			r.Score -= penaltyAgainst
			r.Reasons = append(r.Reasons, "database waits rose too, so the statements may have waited rather than worked")
		case !wait.Any || wait.Unjudged || wait.Partial:
			r.Reasons = append(r.Reasons, "database waits were not measured through the symptom's window, so this cannot be told apart from database_wait")
		}
	},
}
