package api

import (
	"slices"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// rcaSpan is a stretch of time in which something was changed, and whether it had
// recovered at its end or a larger change took over there. An end that is not
// known is zero. unjudged says that nothing is known of some time between its
// changes.
type rcaSpan struct {
	start, end                      time.Time
	recovered, superseded, unjudged bool
}

// rcaQuietBetween reports whether what x left changed when its load level ended was
// seen to have stopped before next began: it was judged in between, against the same
// as x, and nothing was found. A ramp, a pause and the time a level takes to settle
// are never judged, so they are not quiet.
func rcaQuietBetween(a *rca.Assessment, x, next rca.Anomaly) bool {
	levels := a.Detection.Levels
	at := slices.IndexFunc(levels, func(l rca.LoadLevel) bool { return x.Onset.Before(l.End) && x.End.After(l.Start) })
	// Whether a series was judged at a level where nothing of it was found is not kept.
	unsure := slices.ContainsFunc(a.Limitations, func(l rca.Limitation) bool {
		return l.Code == rca.LimitationInsufficientBaseline || l.Code == rca.LimitationAnomaliesTruncated
	})
	return slices.ContainsFunc(levels, func(l rca.LoadLevel) bool {
		from, to := l.Start, l.End
		if from.Before(x.End) {
			from = x.End
		}
		own := next.Onset.Before(to)
		if own {
			to = next.Onset
		}
		switch {
		case to.Sub(from) <= rcaFirstJudged(a, next) || unsure && !own:
			return false
		case x.Scope != rca.ScopeLoad && (at < 0 || !rca.SameLevel(levels[at], l)):
			// Another load is compared with its own beginning, which may have been changed
			// already.
			return false
		}
		return !slices.ContainsFunc(a.Anomalies, func(o rca.Anomaly) bool {
			return o.ID != next.ID && rcaSameChange(o, x) && o.Onset.Before(to) && (o.End.IsZero() || o.End.After(from))
		})
	})
}

// rcaFirstJudged is how far into its load level a change can be dated and still have
// been there when the level was first judged.
func rcaFirstJudged(a *rca.Assessment, x rca.Anomaly) time.Duration {
	return a.Detection.Params.LevelSettle + 2*x.OnsetUncertainty
}

// rcaSameChange reports whether two changes are of one series, measured against the
// same thing, and went the same way.
func rcaSameChange(x, y rca.Anomaly) bool {
	return x.Series == y.Series && x.Scope == y.Scope && (x.Effect < 0) == (y.Effect < 0)
}

// rcaSpansOf are the stretches in which the changes, which are one (rcaSameChange),
// were there, in order. A recovery parts one from the next, and so does time judged
// quiet after a load level that ended before one had recovered. A larger change that
// took over goes on.
func rcaSpansOf(a *rca.Assessment, changes []rca.Anomaly) []rcaSpan {
	all := slices.DeleteFunc(slices.Clone(changes), func(x rca.Anomaly) bool { return x.Onset.IsZero() })
	slices.SortStableFunc(all, func(x, y rca.Anomaly) int { return x.Onset.Compare(y.Onset) })
	var out []rcaSpan
	var ended rca.Anomaly // what the last stretch ends with
	for _, x := range all {
		if len(out) == 0 {
			out, ended = append(out, rcaSpan{start: x.Onset, end: x.End, recovered: x.Recovered, superseded: x.Superseded}), x
			continue
		}
		last := &out[len(out)-1]
		after := !last.end.IsZero() && x.Onset.After(last.end)
		if after && (last.recovered || !last.superseded && rcaQuietBetween(a, ended, x)) {
			out, ended = append(out, rcaSpan{start: x.Onset, end: x.End, recovered: x.Recovered, superseded: x.Superseded}), x
			continue
		}
		last.unjudged = last.unjudged || after && !last.superseded
		ongoing := !x.Recovered && !x.Superseded
		if x.End.After(last.end) || x.End.Equal(last.end) && (ongoing || last.recovered) {
			last.end, last.recovered, last.superseded, ended = x.End, x.Recovered, x.Superseded, x
		}
	}
	return out
}

// rcaCourse is one symptom, or one cause, over every change of its series: every
// surface states its first onset, how often it came and whether it recovered from
// here, so that none gives another.
type rcaCourse struct {
	// first began first, and ended is the one the last stretch ended with.
	first, ended rca.Anomaly
	spans        []rcaSpan
}

// rcaCourseOf is the course of the change id: that change and those among the
// others of the same series, measured against the same thing, that went the same
// way. ok is false when it is no change, or began at no known time.
func rcaCourseOf(a *rca.Assessment, among []string, id string) (rcaCourse, bool) {
	anomalies := a.Anomalies
	at := slices.IndexFunc(anomalies, func(x rca.Anomaly) bool { return x.ID == id && !x.Onset.IsZero() })
	if at < 0 {
		return rcaCourse{}, false
	}
	of := anomalies[at]
	changes := []rca.Anomaly{of}
	for _, x := range anomalies {
		if x.ID != id && rcaSameChange(x, of) && !x.Onset.IsZero() && slices.Contains(among, x.ID) {
			changes = append(changes, x)
		}
	}
	out := rcaCourse{first: of, ended: of, spans: rcaSpansOf(a, changes)}
	for _, x := range changes {
		if x.Onset.Before(out.first.Onset) {
			out.first = x
		}
		if !out.ended.End.Equal(out.end()) && x.End.Equal(out.end()) {
			out.ended = x
		}
	}
	return out, true
}

// end is when the last stretch ended, zero when that is not known.
func (c rcaCourse) end() time.Time { return c.last().end }

func (c rcaCourse) last() rcaSpan {
	if len(c.spans) == 0 {
		return rcaSpan{}
	}
	return c.spans[len(c.spans)-1]
}

// lasted is how long the change was there, over all its stretches.
func (c rcaCourse) lasted() time.Duration {
	var out time.Duration
	for _, s := range c.spans {
		out += max(s.end.Sub(s.start), 0)
	}
	return out
}

// recovery says whether the change recovered, "" when that is not known.
func (c rcaCourse) recovery() string {
	last, again := c.last(), len(c.spans) > 1
	text := "not recovered"
	switch {
	case last.end.IsZero():
		return ""
	case last.recovered && again && c.eachRecovered():
		return "recovered each time"
	case last.recovered && again:
		return "recovered the last time"
	case last.recovered:
		return "recovered"
	case again:
		text += " the last time"
	}
	if last.superseded {
		return text + " when a larger change took over"
	}
	return text + " when its load level ended"
}

// eachRecovered says whether every stretch ended in a recovery.
func (c rcaCourse) eachRecovered() bool {
	return !slices.ContainsFunc(c.spans, func(s rcaSpan) bool { return !s.recovered })
}

// episodes is how often the change came, 0 when it came once.
func (c rcaCourse) episodes() int {
	if len(c.spans) < 2 {
		return 0
	}
	return len(c.spans)
}

// change is the course as one change: the first, to where the last ended.
func (c rcaCourse) change() rca.Anomaly {
	x := c.first
	x.End, x.Recovered, x.Superseded = c.end(), c.last().recovered, c.last().superseded
	return x
}

// rcaOnsetSymptom is the symptom a hypothesis's onset is of: the one its
// confidence is for or, when that began at no known time, the first of the others
// to begin. It is "" without any.
func rcaOnsetSymptom(anomalies []rca.Anomaly, h rca.Hypothesis) string {
	var first *rca.Anomaly
	for i, x := range anomalies {
		if x.Onset.IsZero() || !slices.Contains(h.Symptoms, x.ID) {
			continue
		}
		if x.ID == rcaConfidenceSymptom(h) {
			return x.ID
		}
		if first == nil || x.Onset.Before(first.Onset) {
			first = &anomalies[i]
		}
	}
	if first == nil {
		return ""
	}
	return first.ID
}

// rcaSymptomsOf are the changes a hypothesis explains.
func rcaSymptomsOf(a *rca.Assessment, h rca.Hypothesis) []rca.Anomaly {
	var out []rca.Anomaly
	for _, x := range a.Anomalies {
		if slices.Contains(h.Symptoms, x.ID) {
			out = append(out, x)
		}
	}
	return out
}
