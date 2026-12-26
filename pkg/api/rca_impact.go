package api

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// rcaImpactTitles name how much what a hypothesis explains cost the run. How
// sure the hypothesis is stands apart from it.
var rcaImpactTitles = map[string]string{
	rca.ImpactCritical: "Critical impact",
	rca.ImpactMajor:    "Major impact",
	rca.ImpactMinor:    "Minor impact",
	rca.ImpactInfo:     "Slight impact",
}

func rcaImpactTitle(severity string) string {
	return firstNonEmpty(rcaImpactTitles[severity], severity+" impact")
}

// rcaImpactOf is a hypothesis's impact: the stored one or, for an analysis from
// before the engine recorded it, what its anomalies and targets tell.
func rcaImpactOf(a *rca.Assessment, h rca.Hypothesis) *rca.Impact {
	if h.Impact != nil {
		return h.Impact
	}
	return rca.ImpactOf(a, h)
}

func rcaImpactShare(i *rca.Impact) *float64 {
	if i.Reach == nil {
		return nil
	}
	return i.Reach.SharePct
}

// rcaSpan is a stretch of time in which something was changed, and whether it had
// recovered at its end or a larger change took over there.
type rcaSpan struct {
	start, end            time.Time
	recovered, superseded bool
}

// rcaSpansOf are the stretches in which what a hypothesis explains was changed, in
// order. Only a recovery of everything parts one from the next.
func rcaSpansOf(a *rca.Assessment, h rca.Hypothesis) []rcaSpan {
	var all, out []rcaSpan
	for _, x := range a.Anomalies {
		if slices.Contains(h.Symptoms, x.ID) && !x.Onset.IsZero() && !x.End.IsZero() {
			all = append(all, rcaSpan{x.Onset, x.End, x.Recovered, x.Superseded})
		}
	}
	slices.SortStableFunc(all, func(x, y rcaSpan) int { return x.start.Compare(y.start) })
	for _, s := range all {
		last := len(out) - 1
		switch {
		case last < 0 || out[last].recovered && s.start.After(out[last].end):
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

// rcaImpactLines say an impact: what it amounts to, the size of its primary
// symptom, the SLA, the reach, the devices and how long it lasted. Its times are
// the hypothesis's onset and window, which each surface writes in its own zone.
func rcaImpactLines(a *rca.Assessment, h rca.Hypothesis, i *rca.Impact, symptom rca.Anomaly) []string {
	lines := []string{rcaImpactVerdict(a, i)}
	if symptom.ID != "" {
		lines = append(lines, rcaSizeText(symptom))
	}
	if i.SLA != nil {
		what := "SLA breached: "
		if i.SLA.Status != rca.TargetFail {
			what = "Warning limit breached: "
		}
		lines = append(lines, what+rcaBreachText(i.SLA.Target)+".")
	}
	if i.Reach != nil {
		lines = append(lines, rcaReachText(i))
	}
	if i.Devices != nil {
		lines = append(lines, "Devices: "+rcaImpactNames(*i.Devices)+".")
	}
	if spans := rcaSpansOf(a, h); len(spans) > 1 {
		var lasted time.Duration
		for _, s := range spans {
			lasted += s.end.Sub(s.start)
		}
		last := spans[len(spans)-1]
		line := fmt.Sprintf("It came %d times, for %s in all over %s, and had ", len(spans), rcaLastedText(lasted), rcaLastedText(last.end.Sub(spans[0].start)))
		switch {
		case last.recovered:
			line += "recovered each time."
		case last.superseded:
			line += "not recovered the last time when a larger change took over."
		default:
			line += "not recovered the last time when its load level ended."
		}
		lines = append(lines, line)
	} else if i.Start != nil && i.End != nil {
		lasted := i.End.Sub(*i.Start)
		switch {
		case i.Superseded:
			lines = append(lines, "It had not recovered when a larger change took over, "+rcaLastedText(lasted)+" after it began.")
		case i.Ongoing:
			lines = append(lines, "It had not recovered when its load level ended, "+rcaLastedText(lasted)+" after it began.")
		default:
			lines = append(lines, "It had recovered "+rcaLastedText(lasted)+" after it began.")
		}
	}
	return lines
}

// rcaNoBreachText says, of what a hypothesis explains and no breached limit is
// linked to, what is known of the run's SLAs. A run that breached one may have done
// so by something else, or its analysis may not say by what.
func rcaNoBreachText(a *rca.Assessment) string {
	failed := func(t rca.Target) bool { return t.Status == rca.TargetFail }
	switch {
	case a.Acceptance.Status == rca.AcceptanceBreached || slices.ContainsFunc(a.StateSymptoms, func(s rca.StateSymptom) bool { return failed(s.Target) }) ||
		slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool { return slices.ContainsFunc(x.Targets, failed) }):
		return "the run breached an SLA, but nothing links that to what this explains"
	case a.Acceptance.Status == rca.AcceptancePassed:
		return "no SLA was breached"
	case a.Acceptance.Status == rca.AcceptanceNotConfigured:
		return "no SLA is set to judge it by, so it may matter more than this says"
	}
	return "whether an SLA was breached is not known"
}

// rcaImpactVerdict is an impact's severity and why.
func rcaImpactVerdict(a *rca.Assessment, i *rca.Impact) string {
	failed := i.SLA != nil && i.SLA.Status == rca.TargetFail && !i.SLA.Ambiguous
	why := ""
	switch {
	case i.SeverityCapped:
		why = "an SLA was breached, but the run is invalid, so no more is made of it"
	case failed:
		why = "an SLA was breached"
		if share := rcaImpactShare(i); share != nil {
			why += fmt.Sprintf(" in %s that made up %s of all completed meanwhile", i.Reach.Of, rcaReachShareText(*share))
			// Who ran them is no measure of who failed.
			if at := slices.IndexFunc(a.Anomalies, func(x rca.Anomaly) bool { return x.ID == i.Symptom }); at >= 0 && strings.HasSuffix(a.Anomalies[at].Series, "/error_rate") && i.After != nil && i.Unit == "%" {
				why += fmt.Sprintf(", with %s at %s", rcaSeriesTitle(a.Anomalies[at].Series), rcaPercentText(*i.After))
			}
		} else {
			why += ", and how much of the run was affected is not known"
		}
	case i.SLA != nil:
		why = "no limit that fails the run was surely breached"
	case i.Severity == rca.ImpactInfo:
		why = "the change is small, and " + rcaNoBreachText(a)
	default:
		why = rcaNoBreachText(a)
	}
	return rcaImpactTitle(i.Severity) + ": " + why + "."
}

// rcaReachText says how much of the run an impact reached. Who was not affected
// is said only of those judged as the affected were.
func rcaReachText(i *rca.Impact) string {
	r := i.Reach
	total := r.Affected.Count + r.Unaffected.Count + r.Unjudged.Count + r.Otherwise.Count
	of := r.Of
	if total == 1 {
		of = strings.TrimSuffix(of, "s")
	}
	text := fmt.Sprintf("Affected %s of %s %s (%s)", formatReportCount(int64(r.Affected.Count)), formatReportCount(int64(total)), of, rcaImpactNames(r.Affected))
	if r.SharePct != nil {
		text += fmt.Sprintf(", which made up %s of all completed meanwhile", rcaReachShareText(*r.SharePct))
	}
	text += "."
	if r.Unaffected.Count > 0 {
		text += " Not affected: " + rcaImpactNames(r.Unaffected) + "."
	}
	if r.Unjudged.Count > 0 {
		text += " Not judged: " + rcaImpactNames(r.Unjudged) + "."
	}
	if r.Otherwise.Count > 0 {
		text += " Also changed or in breach, without being explained by it: " + rcaImpactNames(r.Otherwise) + "."
	}
	return text
}

// rcaImpactNames lists the first few names and counts the rest.
func rcaImpactNames(n rca.ImpactNames) string {
	names := n.Names[:min(len(n.Names), rcaNarrativeItems)]
	text := strings.Join(names, ", ")
	if more := n.Count - len(names); more > 0 {
		text += fmt.Sprintf(" and %s more", formatReportCount(int64(more)))
	}
	return text
}

// rcaReachShareText is an affected share, never rounded onto the share that makes an
// impact critical, nor onto all of them.
func rcaReachShareText(pct float64) string {
	for _, bound := range []float64{rca.ImpactCriticalSharePct, 100} {
		if pct < bound && math.Round(pct) >= bound {
			return "just under " + rcaPercentText(bound)
		}
	}
	return rcaPercentText(pct)
}

// rcaPercentText is a share or a relative change, without a sign.
func rcaPercentText(pct float64) string {
	pct = math.Abs(pct)
	switch {
	case pct == 0:
		return "0%"
	case pct < 0.1:
		return "under 0.1%"
	case pct < 10:
		return strconv.FormatFloat(math.Round(pct*10)/10, 'f', -1, 64) + "%"
	}
	return formatReportCount(int64(math.Round(min(pct, 1e12)))) + "%"
}

// rcaQuantityText is a value in its unit, to the digits a change is stated in.
func rcaQuantityText(value float64, unit string) string {
	text := strings.TrimPrefix(rcaEffectText(rca.Anomaly{Effect: value, Unit: unit}), "+")
	if unit == "%" {
		text = strings.TrimSuffix(text, " pts") + "%"
	}
	return text
}

// rcaSizeText says how a series moved, from what to what, and against what.
func rcaSizeText(x rca.Anomaly) string {
	return rcaSeriesTitle(x.Series) + " " + rcaSizeWords(x) + " against " + rcaAgainstText(x) + "."
}

// rcaSizeWords is rcaChangeWords with the values the series moved between. One
// that began at nothing, or is in percent, has a change in its unit and none
// relative to where it began.
func rcaSizeWords(x rca.Anomaly) string {
	was, is := x.ReferenceMedian, x.ObservedMedian
	if was == nil || is == nil || x.Effect == 0 || x.Pattern == rca.PatternDispersion || math.IsNaN(*was+*is) || math.IsInf(*was+*is, 0) {
		return rcaChangeWords(x)
	}
	from, to := rcaQuantityText(*was, x.Unit), rcaQuantityText(*is, x.Unit)
	if from == to {
		return rcaChangeWords(x)
	}
	verb, sign := "rose", "+"
	if x.Effect < 0 {
		verb, sign = "fell", "-"
	}
	text := " from " + from + " to " + to
	if pct := x.ChangePct(); pct != nil {
		text += " (" + sign + rcaPercentText(*pct) + ")"
	} else if x.Unit == "%" && *was != 0 {
		text += " (" + rcaEffectText(rca.Anomaly{Effect: x.Effect, Unit: x.Unit}) + ")"
	}
	switch x.Pattern {
	case rca.PatternBursts:
		return verb + text + " in short bursts"
	case rca.PatternTail:
		return verb + text + " for the slowest results only"
	}
	return verb + text
}

// rcaBreachText is rcaLimitText, with whose breach it may be instead.
func rcaBreachText(t rca.Target) string {
	text := rcaLimitText(t)
	if t.Ambiguous {
		text += ", which may be another group's doing"
	}
	return text
}

// rcaLimitText is a breached target and how far past its threshold it was.
func rcaLimitText(t rca.Target) string {
	text := rcaTargetText(t)
	sla := rca.NewImpactSLA(t)
	if sla.Overshoot == nil || *sla.Overshoot == 0 {
		return text
	}
	past := strings.TrimPrefix(rcaEffectText(rca.Anomaly{Effect: *sla.Overshoot, Unit: t.Unit}), "+")
	if sla.OvershootPct != nil {
		past += " (" + rcaPercentText(*sla.OvershootPct) + ")"
	}
	return text + ", " + past + " past it"
}

// rcaLastedText is a duration to its two largest units.
func rcaLastedText(d time.Duration) string {
	seconds := int64(d.Round(time.Second) / time.Second)
	hours, minutes := seconds/3600, seconds/60%60
	switch {
	case hours > 0 && minutes > 0:
		return fmt.Sprintf("%d h %d min", hours, minutes)
	case hours > 0:
		return fmt.Sprintf("%d h", hours)
	case minutes > 0 && seconds%60 > 0:
		return fmt.Sprintf("%d min %d s", minutes, seconds%60)
	case minutes > 0:
		return fmt.Sprintf("%d min", minutes)
	}
	return fmt.Sprintf("%d s", seconds)
}
