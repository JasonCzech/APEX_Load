package api

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// llmCollector reads what the run's language model requests took from its
// interval summaries, on windows wide enough to hold the results a p95 needs.
// Most intervals of a slow model finish no request at all, and detection starts
// over after a few intervals without a value.
type llmCollector struct {
	rows      rcaRowWindows
	intervals []llmInterval
	// first is the first interval in which a request finished, -1 for none.
	first int
	// peer is that of the run this one is compared with
	// (dependencyCollector.peer).
	peer *llmCollector
}

// llmInterval is what finished in one interval, or in several joined ones.
// streamed are the requests its token times are of: one that does not stream has
// none.
type llmInterval struct {
	requests, streamed, throttled int64
	tokens                        float64
	ttft, tpot                    []weightedValue
	incomplete                    bool
}

// weightedValue is a value that stands for several results.
type weightedValue struct {
	value float64
	count int64
}

func newLLMCollector(summaries []IntervalSummaryRecord, levels []rca.LoadLevel) *llmCollector {
	ordered := slices.Clone(summaries)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Timestamp.Before(ordered[j].Timestamp) })
	c := &llmCollector{rows: newRCARowWindows(&RunArchiveManifest{}, ordered), first: -1}
	c.rows.levels = levels
	c.intervals = make([]llmInterval, len(c.rows.native))
	for i, w := range c.rows.native {
		m, to := ordered[w.summary].LLM, &c.intervals[i]
		to.incomplete = m != nil && m.Incomplete
		seconds := w.end.Sub(w.start).Seconds()
		ok, streamed, ttft, tpot, tokens, _ := extractIntervalLLMValues(m, seconds)
		if !ok {
			continue
		}
		if c.first < 0 {
			c.first = i
		}
		to.requests, to.throttled = max(m.IntervalRequests, m.IntervalSummary.Requests), m.IntervalSummary.ThrottledRequests
		if finiteNonNegative(tokens) {
			to.tokens = tokens * seconds
		}
		if !streamed {
			continue
		}
		if to.streamed = m.IntervalSummary.StreamedRequests; to.streamed <= 0 {
			to.streamed = to.requests // Times without a count of their own.
		}
		if finiteNonNegative(ttft) {
			to.ttft = []weightedValue{{ttft, to.streamed}}
		}
		if finiteNonNegative(tpot) {
			to.tpot = []weightedValue{{tpot, to.streamed}}
		}
	}
	return c
}

func (i *llmInterval) join(other llmInterval) {
	i.requests, i.streamed, i.throttled, i.tokens = i.requests+other.requests, i.streamed+other.streamed, i.throttled+other.throttled, i.tokens+other.tokens
	i.ttft, i.tpot = append(i.ttft, other.ttft...), append(i.tpot, other.tpot...)
	i.incomplete = i.incomplete || other.incomplete
}

// p95 is the value 95% of the results are at or below, each interval's results
// taken to have been as long as its own p95: a summary keeps no more of them. Of
// the few an interval holds when intervals need joining, that is the longest.
func p95(values []weightedValue) (float64, bool) {
	if len(values) == 0 {
		return 0, false
	}
	slices.SortFunc(values, func(a, b weightedValue) int { return cmp.Compare(a.value, b.value) })
	var total, below int64
	for _, v := range values {
		total += v.count
	}
	for _, v := range values {
		if below += v.count; float64(below) >= .95*float64(total) {
			return v.value, true
		}
	}
	return values[len(values)-1].value, true
}

// llmRequests and llmStreamed are the requests a series' values are of: its
// windows are as wide as it takes to hold enough of those.
func llmRequests(i *llmInterval) int64 { return i.requests }
func llmStreamed(i *llmInterval) int64 { return i.streamed }

func (c *llmCollector) needs(of func(*llmInterval) int64, maxPoints int) rowNeeds {
	counts := make([]int, len(c.intervals)-c.first)
	for i := range counts {
		counts[i] = int(of(&c.intervals[c.first+i]))
	}
	return c.rows.needs(c.first, counts, rca.P95MinSamples, 0, maxPoints)
}

// joined are the run's windows for values of those requests, and what finished in
// each.
func (c *llmCollector) joined(of func(*llmInterval) int64, maxPoints int) (rowGrid, []rowWindow, []llmInterval) {
	needs := c.needs(of, maxPoints)
	grid := needs.agree(nil)
	if c.peer != nil && c.peer.first >= 0 {
		theirs := c.peer.needs(of, maxPoints)
		grid = needs.agree(&theirs)
	}
	windows, to := c.rows.join(c.first, grid)
	out := make([]llmInterval, len(windows))
	for i, at := range to {
		out[at].join(c.intervals[c.first+i])
	}
	return grid, windows, out
}

// addTo adds the run's series of its language model requests (ttft_p95_ms,
// tpot_p95_ms, output_tokens_per_s, throttle_rate) to the transactions', when no
// transaction has its own. They are of the whole run, whichever transaction or
// action they are filed under.
func (c *llmCollector) addTo(reader *rcaSeriesReader, scope rcaIdentityScope) []rca.Limitation {
	if reader == nil || c == nil || c.first < 0 {
		return nil
	}
	dimension, key := rca.NodeTransaction, "llm"
	for _, id := range slices.Sorted(maps.Keys(reader.series)) {
		if strings.HasSuffix(id, "/ttft_p95_ms") {
			return nil
		}
		// A name may hold slashes of its own.
		of, rest, _ := strings.Cut(id, "/")
		if at := strings.LastIndex(rest, "/"); key == "llm" && at > 0 && (of == rca.NodeTransaction || of == rca.NodeAction) {
			dimension, key = of, rest[:at]
		}
	}
	templatesOn := func(grid rowGrid) *transactionTemplates {
		templates, _ := newTransactionSeries(dimension, scope, -1, reader.maxPoints).templatesFor(key, grid.widest)
		for _, s := range []*rca.Series{&templates.ttft, &templates.tpot, &templates.outputTokensPerSec, &templates.throttleRate} {
			s.RunLevel, s.Widths = true, c.rows.levelWidths(grid)
		}
		return templates
	}
	point := func(w rowWindow, value float64, valid bool, count int64) rca.SeriesPoint {
		if !valid {
			return rca.SeriesPoint{At: w.start}
		}
		return rca.SeriesPoint{At: w.start, Value: value, Valid: true, Count: addCount(0, count)}
	}
	grid, windows, joined := c.joined(llmRequests, reader.maxPoints)
	templates := templatesOn(grid)
	for i, w := range windows {
		of := &joined[i]
		// Where nothing finished, that is no tokens, and no rate.
		reader.add(&templates.outputTokensPerSec, point(w, of.tokens/w.seconds, w.seconds > 0 && (of.requests > 0 || !of.incomplete), 0))
		// A rate of few requests weighs as few when intervals are merged.
		reader.add(&templates.throttleRate, point(w, float64(of.throttled)/float64(of.requests)*100, of.requests > 0, of.requests))
	}
	grid, windows, joined = c.joined(llmStreamed, reader.maxPoints)
	templates = templatesOn(grid)
	used, thin := 0, 0
	for i, w := range windows {
		of := &joined[i]
		if of.streamed > 0 {
			if used++; of.streamed < rca.P95MinSamples {
				thin++
			}
		}
		ttft, ok := p95(of.ttft)
		reader.add(&templates.ttft, point(w, ttft, ok, of.streamed))
		tpot, ok := p95(of.tpot)
		reader.add(&templates.tpot, point(w, tpot, ok, of.streamed))
	}
	for _, id := range []string{templates.ttft.ID, templates.tpot.ID} {
		if s := reader.series[id]; s != nil && float64(thin) > rca.ThinSeriesShare*float64(used) {
			s.Thin = true
		}
	}
	if thin == 0 {
		return nil
	}
	return []rca.Limitation{{Code: rca.LimitationThinBuckets, Detail: fmt.Sprintf("%d of the %d windows of up to %s in which streamed language model requests finished held fewer than %d, too few for a p95 of the time to the first token or per token",
		thin, used, grid.widest.Round(time.Second), rca.P95MinSamples)}}
}
