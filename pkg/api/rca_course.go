package api

import (
	"slices"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// rcaSpan is a stretch of time in which something was changed, and whether it had
// recovered at its end or a larger change took over there. An end that is not
// known is zero.
type rcaSpan struct {
	start, end            time.Time
	recovered, superseded bool
}

// rcaSpansOf are the stretches in which the changes were there, in order. Only a
// recovery of everything parts one from the next.
func rcaSpansOf(changes []rca.Anomaly) []rcaSpan {
	var all, out []rcaSpan
	for _, x := range changes {
		if !x.Onset.IsZero() {
			all = append(all, rcaSpan{x.Onset, x.End, x.Recovered, x.Superseded})
		}
	}
	slices.SortStableFunc(all, func(x, y rcaSpan) int { return x.start.Compare(y.start) })
	for _, s := range all {
		last := len(out) - 1
		switch {
		case last < 0 || out[last].recovered && !out[last].end.IsZero() && s.start.After(out[last].end):
			out = append(out, s)
		case s.end.After(out[last].end):
			out[last].end, out[last].recovered, out[last].superseded = s.end, s.recovered, s.superseded
		case s.end.Equal(out[last].end):
			ongoing := func(s rcaSpan) bool { return !s.recovered && !s.superseded }
			if ongoing(s) || out[last].recovered {
				out[last].recovered, out[last].superseded = s.recovered, s.superseded
			}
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
func rcaCourseOf(anomalies []rca.Anomaly, among []string, id string) (rcaCourse, bool) {
	at := slices.IndexFunc(anomalies, func(x rca.Anomaly) bool { return x.ID == id && !x.Onset.IsZero() })
	if at < 0 {
		return rcaCourse{}, false
	}
	of := anomalies[at]
	changes := []rca.Anomaly{of}
	for _, x := range anomalies {
		if x.ID != id && slices.Contains(among, x.ID) && x.Series == of.Series && x.Scope == of.Scope && (x.Effect < 0) == (of.Effect < 0) && !x.Onset.IsZero() {
			changes = append(changes, x)
		}
	}
	out := rcaCourse{first: of, ended: of, spans: rcaSpansOf(changes)}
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
	case last.recovered && again:
		return "recovered each time"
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
