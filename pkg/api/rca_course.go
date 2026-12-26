package api

import (
	"fmt"
	"slices"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// rcaSpan is a stretch of time in which something was changed, and whether it had
// recovered at its end or a larger change took over there. An end that is not
// known is zero. seen is how much of it it was seen changed for, and gaps says that
// for the rest, between its changes, it is not known whether it was.
type rcaSpan struct {
	start, end                  time.Time
	recovered, superseded, gaps bool
	seen                        time.Duration
}

// rcaSpansOf are the stretches in which the changes like of (rca.SameChange) that are
// counted were there, in order. One change is another stretch than the one before it
// where that had recovered or the engine says that the series was judged quiet between
// them (rca.Anomaly.SincePrevious). Any other time between two is a gap: an analysis
// from before the engine said so has nothing to tell it by.
func rcaSpansOf(a *rca.Assessment, of rca.Anomaly, counted func(rca.Anomaly) bool) []rcaSpan {
	all := slices.DeleteFunc(slices.Clone(a.Anomalies), func(x rca.Anomaly) bool { return x.Onset.IsZero() || !rca.SameChange(x, of) })
	slices.SortStableFunc(all, func(x, y rca.Anomaly) int { return x.Onset.Compare(y.Onset) })
	var out []rcaSpan
	// over says that the last stretch was over before one that is not counted ended.
	over := false
	for _, x := range all {
		quiet := x.SincePrevious == rca.SincePreviousQuiet
		if !counted(x) {
			over = over || quiet || x.Recovered
			continue
		}
		one := rcaSpan{start: x.Onset, end: x.End, recovered: x.Recovered, superseded: x.Superseded, seen: max(x.End.Sub(x.Onset), 0)}
		if len(out) == 0 {
			out, over = append(out, one), false
			continue
		}
		last := &out[len(out)-1]
		after := !last.end.IsZero() && x.Onset.After(last.end)
		if after && (over || quiet || last.recovered) {
			out, over = append(out, one), false
			continue
		}
		over = false
		if after {
			last.gaps = true
			last.seen += one.seen
		} else {
			last.seen += max(x.End.Sub(last.end), 0)
		}
		ongoing := !x.Recovered && !x.Superseded
		if x.End.After(last.end) || x.End.Equal(last.end) && (ongoing || last.recovered) {
			last.end, last.recovered, last.superseded = x.End, x.Recovered, x.Superseded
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
	counted := func(x rca.Anomaly) bool { return x.ID == id || slices.Contains(among, x.ID) }
	out := rcaCourse{first: of, ended: of, spans: rcaSpansOf(a, of, counted)}
	for _, x := range anomalies {
		if x.Onset.IsZero() || !counted(x) || !rca.SameChange(x, of) {
			continue
		}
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

// seen is how long the change was seen to be there, over all its stretches.
func (c rcaCourse) seen() time.Duration {
	var out time.Duration
	for _, s := range c.spans {
		out += s.seen
	}
	return out
}

// durationNote says how long the change was seen, where it is not known whether it
// was there between two of those times as well; "" where that is known, and what it
// lasted is then from its start to its end. Every surface that says how long or how
// often a change came gives it.
func (c rcaCourse) durationNote() string {
	if c.end().IsZero() || !slices.ContainsFunc(c.spans, func(s rcaSpan) bool { return s.gaps }) {
		return ""
	}
	return "seen changed for " + rcaLastedText(c.seen()) + " in all; whether it lasted in between is not known"
}

// episodesText is how often the change came, "" when it is known of one time only.
// It may have come more often where there is a duration note.
func (c rcaCourse) episodesText() string { return rcaEpisodesText(c.episodes(), c.durationNote()) }

// rcaEpisodesText words a count of episodes beside its duration note.
func rcaEpisodesText(episodes int, durationNote string) string {
	switch {
	case episodes < 2:
		return ""
	case durationNote != "":
		return fmt.Sprintf("in at least %d episodes", episodes)
	}
	return fmt.Sprintf("in %d episodes", episodes)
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

// eachRecovered says whether every stretch is known to have ended in a recovery: a gap
// in one follows a change that had not.
func (c rcaCourse) eachRecovered() bool {
	return !slices.ContainsFunc(c.spans, func(s rcaSpan) bool { return !s.recovered || s.gaps })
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
