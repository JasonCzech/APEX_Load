package signatures

// SlowQuery: a database's statements themselves took longer (a changed plan,
// a lost index, more rows), rather than waiting for a lock.
var SlowQuery = Signature{
	Name:          "slow_query",
	Title:         "Slow query",
	Required:      []string{KindDBQueryTime},
	Indicators:    []Indicator{{KindDBQueryTime, Increase}},
	Symptoms:      symptomsOfService,
	Competing:     []string{"database_wait", "disk_io_saturation"},
	Falsification: "This is wrong if statement time matches the baseline.",
	Phases:        []PhaseIndicator{{Phase: PhaseServer}},
	Extra: func(ctx Context, r *Result) {
		// Statement time includes what the statement waited for, so the waits
		// of that database decide, not another's.
		var rose, unknown, counted bool
		for _, o := range r.decisive() {
			switch wait := o.Beside; {
			case wait.Any && wait.Up:
				rose = true
			case !wait.Any || wait.Unjudged || wait.Partial:
				unknown = true
			case wait.Counted:
				counted = true
			}
		}
		switch {
		case rose:
			r.Score -= ctx.weights().PenaltyAgainst
			r.Reasons = append(r.Reasons, "database waits rose too, so the statements may have waited rather than worked")
		case unknown:
			r.Reasons = append(r.Reasons, "that database's waits were not measured through the symptom's window, so this cannot be told apart from database_wait")
		case counted:
			r.Reasons = append(r.Reasons, "that database's waits were only counted, not timed, and a few long ones leave the count flat, so this cannot be told apart from database_wait")
		}
	},
}
