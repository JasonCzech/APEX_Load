package api

import (
	"cmp"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Load generator limitations.
const (
	limitationGeneratorSeriesCut      = "generator_series_cut"
	limitationGeneratorMetricsMissing = "generator_metrics_missing"
)

// localGenerator names the generator of a run that names none: the controller
// itself. unnamedGenerators are a distributed run's before samples said whose
// they were.
const (
	localGenerator    = "local"
	unnamedGenerators = "unidentified generators"
)

// maxGeneratorGaps bounds the times between samples their cadence is read from.
const maxGeneratorGaps = 10_000

// generatorGCPausePct is the share of the time since a generator's previous
// sample it spent paused for garbage collection. previous holds when each was
// last sampled. Samples that do not say whose they are have no previous one.
//
// It is a share and not the milliseconds the sample holds: those are what was
// paused since the previous sample, so they grow with the time between samples,
// which differs between runs and stretches on a generator that falls behind.
// The limit, like the validity rule's, is a share of the time.
func generatorGCPausePct(sample ResourceSample, previous map[string]time.Time, unidentified bool) float64 {
	last, seen := previous[sample.Generator]
	previous[sample.Generator] = sample.Timestamp
	if gap := sample.Timestamp.Sub(last); seen && !unidentified && gap > 0 && sample.GCPauseMs > 0 {
		return min(sample.GCPauseMs/(gap.Seconds()*1000)*100, 100)
	}
	return 0
}

// generatorValues are a sample's uses, in the order of rca.GeneratorMetrics.
func generatorValues(sample ResourceSample, gcPct float64) []float64 {
	throttled := 0.0
	if sample.ContainerCPUPeriodsDelta > 0 {
		throttled = min(float64(sample.ContainerCPUThrottledPeriodsDelta)/float64(sample.ContainerCPUPeriodsDelta)*100, 100)
	}
	of := map[string]float64{
		"cpu_pct": math.Max(sample.CPUProcessPct, sample.ContainerCPUUsagePct), "memory_pct": sample.ContainerMemoryUsagePct, "gc_pause_pct": gcPct,
		"ephemeral_port_pct": sample.EphemeralPortUtilizationPct, "steal_pct": sample.CPUStealPct, "throttled_pct": throttled,
		"net_drops": sample.NetDropInPerSec + sample.NetDropOutPerSec, "retransmits": sample.TCPRetransmitsPerSec,
	}
	out := make([]float64, len(rca.GeneratorMetrics))
	for i, m := range rca.GeneratorMetrics {
		if v := of[m.Name]; !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
			out[i] = v
		}
	}
	return out
}

// generatorEvidence is what a run's load generators measured of themselves.
type generatorEvidence struct {
	names  []string
	series []rca.Series
	// leftOut are those the series budget had no room for.
	leftOut []rca.Series
	// limitations say what of it is missing.
	limitations []rca.Limitation
}

// generatorSeries reads a run's resource samples as one series per generator
// and use, of the generators that came closest to a limit. A use no sample of
// any generator recorded is a limitation, and one a generator never showed no
// series, unless compared, the generators of the run this one is a baseline
// for, did: none is then what theirs is compared with. Each bucket holds the
// mean of its samples.
func generatorSeries(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord, resources []ResourceSample, compared generatorEvidence) generatorEvidence {
	type generator struct {
		name  string
		peaks []float64
		last  time.Time
		sums  []float64
		count []int
	}
	distributed := len(manifest.Provenance.GeneratorShards) > 0
	ordered := make([]int, 0, len(resources))
	for i := range resources {
		if !externalOnlyResourceSample(resources[i]) && !resources[i].Timestamp.IsZero() {
			ordered = append(ordered, i)
		}
	}
	slices.SortStableFunc(ordered, func(a, b int) int { return resources[a].Timestamp.Compare(resources[b].Timestamp) })
	// The samples are read twice, so that only the generators that are kept
	// hold more than their peaks.
	each := func(visit func(name string, at time.Time, values []float64)) {
		previous := map[string]time.Time{}
		for _, i := range ordered {
			sample := resources[i]
			name := localGenerator
			switch {
			case sample.Generator != "":
				name = printableSource(sample.Generator)
			case distributed:
				name = unnamedGenerators
			}
			visit(name, sample.Timestamp, generatorValues(sample, generatorGCPausePct(sample, previous, distributed && sample.Generator == "")))
		}
	}
	byName := map[string]*generator{}
	var generators []*generator
	var gaps []time.Duration
	each(func(name string, at time.Time, values []float64) {
		g := byName[name]
		if g == nil {
			g = &generator{name: name, peaks: make([]float64, len(rca.GeneratorMetrics))}
			byName[name] = g
			generators = append(generators, g)
		} else if len(gaps) < maxGeneratorGaps {
			gaps = append(gaps, at.Sub(g.last))
		}
		g.last = at
		for m, v := range values {
			g.peaks[m] = max(g.peaks[m], v)
		}
	})
	var out generatorEvidence
	if len(generators) == 0 {
		return out
	}
	recorded := make([]bool, len(rca.GeneratorMetrics))
	severity := func(g *generator) float64 {
		worst := 0.0
		for m, metric := range rca.GeneratorMetrics {
			worst = max(worst, g.peaks[m]/metric.Pressing)
		}
		return worst
	}
	for _, g := range generators {
		for m, peak := range g.peaks {
			recorded[m] = recorded[m] || peak > 0
		}
	}
	slices.SortStableFunc(generators, func(a, b *generator) int {
		return cmp.Or(cmp.Compare(severity(b), severity(a)), cmp.Compare(a.name, b.name))
	})
	if cut := len(generators) - rca.MaxGenerators; cut > 0 {
		generators = generators[:rca.MaxGenerators]
		out.limitations = append(out.limitations, rca.Limitation{Code: limitationGeneratorSeriesCut, Detail: fmt.Sprintf("the resource use of %d load generators, those furthest from their limits, was left out", cut)})
	}
	var missing []string
	for m, metric := range rca.GeneratorMetrics {
		// The others are zero on a healthy generator.
		if !recorded[m] && !zeroWhenHealthy(metric) {
			missing = append(missing, metric.Name)
		}
	}
	if len(missing) > 0 {
		out.limitations = append(out.limitations, rca.Limitation{Code: limitationGeneratorMetricsMissing, Detail: "no load generator recorded " + strings.Join(missing, ", ") + ", so running short of that was not looked for"})
	}

	wanted := map[string]bool{}
	for _, s := range compared.series {
		wanted[s.ID[strings.LastIndex(s.ID, "/")+1:]] = true
	}
	shown := func(g *generator, m int) bool {
		metric := rca.GeneratorMetrics[m]
		return g.peaks[m] > 0 || wanted[metric.Name] && zeroWhenHealthy(metric)
	}
	count := 0
	first, last := resources[ordered[0]].Timestamp, resources[ordered[len(ordered)-1]].Timestamp
	for _, g := range generators {
		for m := range g.peaks {
			if shown(g, m) {
				count++
			}
		}
	}
	bucket := time.Second
	if len(gaps) > 0 {
		slices.Sort(gaps)
		// A cadence jitters: samples a little further apart than the usual gap
		// must not leave a bucket empty in between.
		bucket = max(bucket, gaps[len(gaps)/2].Round(time.Second))
	}
	origin := first.Add(-bucket)
	if windows := archiveIntervalWindows(summaries); len(windows) > 0 {
		bucket = max(bucket, windows[0].end.Sub(windows[0].start))
		// A sample is taken at the end of what it measured, as an interval is.
		origin = windows[0].start
		if first.Before(origin) {
			origin = origin.Add(-time.Duration(int64(origin.Sub(first)/bucket)+1) * bucket)
		}
	}
	if limit := rowSeriesPoints(count); last.Sub(origin) > time.Duration(limit-1)*bucket {
		bucket *= time.Duration(int64(last.Sub(origin)/(time.Duration(limit-1)*bucket)) + 1)
	}
	points := int((last.Sub(origin)-1)/bucket) + 1
	kept := map[string]*generator{}
	for _, g := range generators {
		g.sums, g.count = make([]float64, points*len(rca.GeneratorMetrics)), make([]int, points)
		kept[g.name] = g
	}
	each(func(name string, at time.Time, values []float64) {
		g := kept[name]
		if g == nil {
			return
		}
		i := min(max(int((at.Sub(origin)-1)/bucket), 0), points-1)
		g.count[i]++
		for m, v := range values {
			g.sums[i*len(rca.GeneratorMetrics)+m] += v
		}
	})
	for _, g := range generators {
		out.names = append(out.names, g.name)
		for m, metric := range rca.GeneratorMetrics {
			if !shown(g, m) {
				continue
			}
			s := rca.Series{ID: rca.SeriesGenerator + "/" + g.name + "/" + metric.Name, Kind: rca.SeriesGenerator, Unit: metric.Unit, Observation: rca.ObservationInterval, Bucket: bucket,
				Role: rca.RoleCause, Measures: signatures.KindGeneratorPressure, Nodes: []string{rca.GeneratorNodeID(g.name)},
				Evidence: rca.EvidenceRef{Kind: "resource_samples", Locator: manifest.ResourceSamplesFile + "#generator=" + url.QueryEscape(g.name) + "&metric=" + metric.Name}, Points: make([]rca.SeriesPoint, points)}
			for i := range s.Points {
				s.Points[i].At = origin.Add(time.Duration(i) * bucket)
				if g.count[i] > 0 {
					s.Points[i].Value, s.Points[i].Valid = g.sums[i*len(rca.GeneratorMetrics)+m]/float64(g.count[i]), true
				}
			}
			out.series = append(out.series, s)
		}
	}
	// The run was driven by those that reported nothing too.
	for _, shard := range manifest.Provenance.GeneratorShards {
		if target := strings.TrimSpace(shard.Target); target != "" && len(out.names) < rca.MaxGenerators {
			out.names = appendUniqueStrings(out.names, printableSource(target))
		}
	}
	slices.Sort(out.names)
	return out
}

// zeroWhenHealthy reports whether a generator's use is zero as long as nothing
// is wrong, so that never seeing it is no missing evidence.
func zeroWhenHealthy(m rca.GeneratorMetric) bool {
	return !slices.Contains([]string{"cpu_pct", "memory_pct", "gc_pause_pct", "ephemeral_port_pct"}, m.Name)
}

// join adds series of the generators as a whole, which need a generator to be
// about, and fits all to the series budget (negative for no limit), those of
// the generators furthest from their limits giving way first.
func (g *generatorEvidence) join(whole []rca.Series, limit int) {
	if len(whole) > 0 && len(g.names) == 0 {
		g.names = []string{localGenerator}
	}
	g.series = append(whole, g.series...)
	if limit >= 0 && len(g.series) > limit {
		g.limitations = append(g.limitations, rca.Limitation{Code: limitationGeneratorSeriesCut, Detail: fmt.Sprintf("the series budget left out %d load generator series", len(g.series)-limit)})
		g.leftOut = g.series[limit:]
		g.series = g.series[:limit]
	}
}

// sameGenerator renames a baseline's only generator to the run's only one: a
// generator's address changes between runs, and there is no other to mistake it
// for.
func (g *generatorEvidence) sameGenerator(run generatorEvidence) {
	if len(g.names) != 1 || len(run.names) != 1 || g.names[0] == run.names[0] {
		return
	}
	from, to := rca.SeriesGenerator+"/"+g.names[0]+"/", rca.SeriesGenerator+"/"+run.names[0]+"/"
	for i := range g.series {
		if metric, ok := strings.CutPrefix(g.series[i].ID, from); ok {
			g.series[i].ID = to + metric
		}
	}
	g.names = run.names
}

// continuitySeries are the controller failovers a run went through, at the
// time the lost controller last saw it, and the VUsers started again for them.
func continuitySeries(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord, levels []rca.LoadLevel) []rca.Series {
	if manifest.Continuity == nil || len(manifest.Continuity.Failovers) == 0 || len(levels) == 0 {
		return nil
	}
	grid := newProviderEvents(manifest, summaries, levels, nil)
	records := map[string][]rca.SeriesEventRecord{}
	add := func(kind string, at time.Time, title string) {
		if grid.inRange(at) && len(records[kind]) < rca.MaxEventRecords {
			records[kind] = append(records[kind], rca.SeriesEventRecord{At: at.UTC(), Ref: rca.EvidenceRef{ID: "event-" + sha256BytesHex([]byte(kind + at.UTC().Format(time.RFC3339Nano)))[:16], Kind: rca.EvidenceRunEvent,
				Locator: "manifest.json#continuity.failovers", Source: "the run", Title: title}})
		}
	}
	for _, f := range manifest.Continuity.Failovers {
		at := f.AdoptedAt
		if f.LastObservedAt != nil && !f.LastObservedAt.IsZero() {
			at = *f.LastObservedAt
		}
		add("failover", at, fmt.Sprintf("controller failover, %.0f s without observations", max(f.GapSeconds, 0)))
		if f.RestartedVUsers > 0 {
			add("vuser_restart", f.AdoptedAt, fmt.Sprintf("%d VUsers started again after a controller failover", f.RestartedVUsers))
		}
	}
	var out []rca.Series
	for _, kind := range []string{"failover", "vuser_restart"} {
		if len(records[kind]) == 0 {
			continue
		}
		slices.SortStableFunc(records[kind], func(a, b rca.SeriesEventRecord) int { return a.At.Compare(b.At) })
		counts := map[int]int32{}
		for _, r := range records[kind] {
			counts[int(r.At.Sub(grid.from)/grid.bucket)]++
		}
		out = append(out, rca.Series{ID: rca.SeriesContinuity + kind, Kind: rca.SeriesEvent, Events: rca.EventsRare, Unit: rca.SeriesUnitEvents, Measures: signatures.KindGeneratorPressure, Role: rca.RoleCause,
			Observation: rca.ObservationSnapshot, Bucket: grid.bucket, Nodes: []string{rca.GeneratorsNodeID}, Records: records[kind],
			Evidence: rca.EvidenceRef{Kind: rca.EvidenceRunEvent, Locator: "manifest.json#continuity." + kind}, Points: grid.points(counts)})
	}
	return out
}
