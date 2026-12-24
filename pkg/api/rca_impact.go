package api

import (
	"fmt"
	"math"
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

// rcaImpactLines say an impact: what it amounts to, the size of its primary
// symptom, the SLA, the reach, the devices and how long it lasted. Its times are
// the hypothesis's onset and window, which each surface writes in its own zone.
func rcaImpactLines(i *rca.Impact, symptom rca.Anomaly) []string {
	lines := []string{rcaImpactVerdict(i)}
	if symptom.ID != "" {
		lines = append(lines, rcaSizeText(symptom))
	}
	if i.SLA != nil {
		what := "SLA breached: "
		if i.SLA.Status != rca.TargetFail {
			what = "Warning limit breached: "
		}
		line := what + rcaLimitText(i.SLA.Target)
		if i.SLA.Ambiguous {
			line += ", which may be another group's doing"
		}
		lines = append(lines, line+".")
	}
	if i.Reach != nil {
		lines = append(lines, rcaReachText(i))
	}
	if i.Devices != nil {
		lines = append(lines, "Devices: "+rcaImpactNames(*i.Devices)+".")
	}
	if i.Start != nil && i.End != nil {
		lasted := i.End.Sub(*i.Start)
		if i.Ongoing {
			lines = append(lines, "It had not recovered when its load level ended, "+rcaLastedText(lasted)+" after it began.")
		} else {
			lines = append(lines, "It had recovered "+rcaLastedText(lasted)+" after it began.")
		}
	}
	return lines
}

// rcaImpactVerdict is an impact's severity and why.
func rcaImpactVerdict(i *rca.Impact) string {
	failed := i.SLA != nil && i.SLA.Status == rca.TargetFail && !i.SLA.Ambiguous
	why := ""
	switch {
	case i.SeverityCapped:
		why = "an SLA was breached, but the run is invalid, so no more is made of it"
	case failed:
		why = "an SLA was breached"
		if share := rcaImpactShare(i); share != nil {
			why += fmt.Sprintf(" and %s of the run's %s were affected meanwhile", rcaPercentText(*share), i.Reach.Of)
		} else {
			why += ", and how much of the run was affected is not known"
		}
	case i.SLA != nil:
		why = "no limit that fails the run was surely breached"
	case i.Severity == rca.ImpactInfo:
		why = "the change is small and no SLA was breached"
	default:
		why = "no SLA was breached"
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
		text += fmt.Sprintf(", %s of those completed meanwhile", rcaPercentText(*r.SharePct))
	}
	text += "."
	if n := r.Unaffected.Count; n > 0 {
		text += fmt.Sprintf(" %s judged unaffected.", rcaWere(n))
	}
	if r.Unjudged.Count > 0 {
		text += " Not judged: " + rcaImpactNames(r.Unjudged) + "."
	}
	if r.Otherwise.Count > 0 {
		text += " Also changed or in breach, without being explained by it: " + rcaImpactNames(r.Otherwise) + "."
	}
	return text
}

func rcaWere(n int) string {
	if n == 1 {
		return "1 was"
	}
	return formatReportCount(int64(n)) + " were"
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
