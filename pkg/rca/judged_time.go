package rca

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// Judged time is kept in at most maxJudgedSlices slices of whole seconds, none
// shorter than minJudgedSlice.
const (
	maxJudgedSlices = 48
	minJudgedSlice  = 10 * time.Second
)

// JudgedSeconds is how long detection judged the symptoms or the causes of one
// kind in one scope, summed over the series: what the anomalies it found are
// counted against when detection is evaluated. A series judged in both scopes
// counts in each, as it may be wrong in each. Events are judged from EventLead
// before the first load level, so theirs begins there. Ramps, gaps and the buckets a
// baseline was built from are not judged.
type JudgedSeconds struct {
	Kind  string `json:"kind"`
	Role  string `json:"role"`
	Scope string `json:"scope"`
	// Series is how many were judged at all, and Seconds for how long.
	Series  int     `json:"series"`
	Seconds float64 `json:"seconds"`
	// Slices divide Seconds over the run: the first is the SliceSeconds from
	// From on. Those at the end without any are left out.
	From         time.Time `json:"from"`
	SliceSeconds float64   `json:"slice_s"`
	Slices       []float64 `json:"slices"`
}

// before is how much of the judged time came before a moment, in seconds. The
// slice it falls in is shared out evenly.
func (j JudgedSeconds) before(at time.Time) float64 {
	left := at.Sub(j.From).Seconds()
	if left <= 0 || j.SliceSeconds <= 0 {
		return 0
	}
	sum := 0.0
	for _, seconds := range j.Slices {
		if left < j.SliceSeconds {
			return sum + seconds*max(left, 0)/j.SliceSeconds
		}
		sum, left = sum+seconds, left-j.SliceSeconds
	}
	return sum
}

// judgedSeconds adds up what was judged of the symptoms and causes; what is
// judged of detail and context supports no conclusion.
func judgedSeconds(series []Series, judged JudgedSeries, levels []LoadLevel) []JudgedSeconds {
	out := []JudgedSeconds{}
	if len(levels) == 0 {
		return out
	}
	from, to := levels[0].Start, levels[0].End
	for _, l := range levels {
		from, to = earliest(from, l.Start), latest(to, l.End)
	}
	type key struct{ kind, role, scope string }
	// Every onset is counted against the time it was found in, so a kind that is
	// judged earlier than the load levels has a row that begins earlier.
	begins := map[key]time.Time{}
	for _, s := range series {
		for _, scope := range []string{ScopeTime, ScopeLoad} {
			k := key{s.Kind, s.role(), scope}
			for _, span := range judged.spans[scope][s.ID] {
				if begins[k].IsZero() {
					begins[k] = from
				}
				begins[k] = earliest(begins[k], span.from)
			}
		}
	}
	rows := map[key]*JudgedSeconds{}
	for _, s := range series {
		role := s.role()
		if role != RoleSymptom && role != RoleCause {
			continue
		}
		for _, scope := range []string{ScopeTime, ScopeLoad} {
			spans := judged.spans[scope][s.ID]
			if len(spans) == 0 {
				continue
			}
			k := key{s.Kind, role, scope}
			row, from := rows[k], begins[k]
			width := max(minJudgedSlice, time.Duration(math.Ceil(to.Sub(from).Seconds()/maxJudgedSlices))*time.Second)
			if row == nil {
				row = &JudgedSeconds{Kind: s.Kind, Role: role, Scope: scope, From: from.UTC(), SliceSeconds: width.Seconds(), Slices: make([]float64, maxJudgedSlices)}
				rows[k] = row
			}
			row.Series++
			for _, span := range spans {
				start, end := latest(span.from, from), earliest(span.to, to)
				for start.Before(end) {
					i := int(start.Sub(from) / width)
					next := earliest(end, from.Add(time.Duration(i+1)*width))
					row.Slices[i] += next.Sub(start).Seconds()
					start = next
				}
			}
		}
	}
	for _, row := range rows {
		last := 0
		for i, seconds := range row.Slices {
			row.Slices[i] = math.Round(seconds*10) / 10
			row.Seconds += row.Slices[i]
			if row.Slices[i] > 0 {
				last = i + 1
			}
		}
		row.Slices, row.Seconds = row.Slices[:last], math.Round(row.Seconds*10)/10
		out = append(out, *row)
	}
	slices.SortFunc(out, func(a, b JudgedSeconds) int {
		return cmp.Or(cmp.Compare(b.Role, a.Role), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Scope, b.Scope))
	})
	return out
}

// nameNodes says which graph nodes the changed causes measure, where their
// series' IDs do not.
func nameNodes(anomalies []Anomaly, series []Series) {
	nodes := causeNodes(series)
	for i := range anomalies {
		anomalies[i].Nodes = slices.Clone(nodes[anomalies[i].Series])
	}
}

// causeNodes are the graph nodes each cause's series measures, where its ID does
// not say.
func causeNodes(series []Series) map[string][]string {
	nodes := map[string][]string{}
	for _, s := range series {
		if len(s.Nodes) > 0 && s.role() == RoleCause {
			nodes[s.ID] = s.Nodes
		}
	}
	return nodes
}
