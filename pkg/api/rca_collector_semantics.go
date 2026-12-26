package api

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/collectoragent"
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// limitationMonitorKindUnsupported: a collector sent points of a kind that
// cannot be judged bucket to bucket.
const limitationMonitorKindUnsupported = "monitor_kind_unsupported"

// packGoRuntime measures the collector agent's own process.
const packGoRuntime = "go-runtime"

// collectorPack is how the points of a collector's pack are read. The points
// carry no provider semantics (ingestion refuses them), so what they are is
// known only from the pack the run's archive froze for their source.
type collectorPack struct {
	// observation is what a gauge's or a summary's value is of.
	observation string
	// bucket is the pack's own grid; 0 takes the source's interval, or the
	// points' own spacing when they are timed by what sent them.
	bucket  time.Duration
	pushed  bool
	summary bool
	// namespace is where the pack's metrics are declared, "" for those listed
	// under the pack's own name.
	namespace string
}

var collectorPacks = map[string]collectorPack{
	"linux-hosts": {observation: rca.ObservationSnapshot},
	"ssh-linux":   {observation: rca.ObservationSnapshot},
	"jmx":         {observation: rca.ObservationSnapshot},
	"jdbc":        {observation: rca.ObservationSnapshot},
	packGoRuntime: {observation: rca.ObservationSnapshot},
	// A scrape of one exporter; the governed prometheus-query is a provider.
	"prometheus":   {observation: rca.ObservationSnapshot, namespace: metricsemantics.PrometheusMetric},
	"otel-metrics": {observation: rca.ObservationSnapshot, pushed: true, namespace: metricsemantics.OTelMetric},
	// Each value is a statistic of the minute its timestamp starts.
	"cloudwatch":    {observation: rca.ObservationInterval, bucket: time.Minute, summary: true, namespace: metricsemantics.CloudWatch},
	"azure-monitor": {observation: rca.ObservationInterval, bucket: time.Minute, summary: true, namespace: metricsemantics.AzureMonitor},
}

// observes is how a point of a kind is observed, or "" for one that cannot be
// judged: a histogram's or summary's parts, or a value nothing typed.
func (p collectorPack) observes(kind string) string {
	switch {
	case kind == analysis.KindGauge, kind == analysis.KindSummary && p.summary:
		return p.observation
	case kind == analysis.KindCounter:
		return rca.ObservationCumulative
	}
	return ""
}

// collectorSource is a monitor source whose points carry no provider semantics.
type collectorSource struct {
	name     string
	pack     collectorPack
	known    bool
	interval time.Duration
}

// collectorSources are a run's monitor sources, as its archive froze them.
func collectorSources(manifest *RunArchiveManifest) map[string]collectorSource {
	out := map[string]collectorSource{}
	for _, coverage := range manifest.MonitorCoverage {
		if _, seen := out[coverage.SourceID]; seen {
			continue
		}
		pack, known := collectorPacks[coverage.Pack]
		out[coverage.SourceID] = collectorSource{name: coverage.Pack, pack: pack, known: known, interval: time.Duration(coverage.IntervalSeconds) * time.Second}
	}
	return out
}

// template builds the series a collector's point belongs to, or says why it
// cannot be judged. Its Host names the collector and never what was measured.
func (c collectorSource) template(point analysis.MetricPoint, project, file string, metrics *rcaMetricSemantics) (rca.Series, string) {
	switch {
	case c.name == "":
		return rca.Series{}, "the archive does not name its pack"
	case !c.known:
		return rca.Series{}, "no observation semantics"
	}
	observation := c.pack.observes(point.Kind)
	if observation == "" {
		return rca.Series{}, ""
	}
	bucket := c.pack.bucket
	if bucket == 0 && !c.pack.pushed {
		bucket = c.interval
	}
	digest, identity := measuredSeriesDigest(point, project, analysis.SeriesObservation{Mode: observation, BucketNanos: int64(bucket)},
		[]string{c.name, point.Source, point.MetricName, point.Kind, point.Unit, point.Host, point.Service})
	semantics, role := metrics.collected(c.name, point)
	id := "monitor/" + c.name + "/" + point.Source + "/" + point.MetricName + "/" + digest[:12]
	return rca.Series{
		ID: id, Kind: rca.SeriesProvider, Unit: point.Unit, Observation: observation, Identity: identity, Bucket: bucket, ClockUncertainty: pointClockUncertainty(point), ClockUnmeasured: clockUnmeasured(point),
		Evidence: rca.EvidenceRef{Kind: "monitor_series", Locator: file + "#" + id},
		Measures: semantics.Kind, Semantics: semantics, Role: role, Nodes: pointNodes(point),
		Measured: &rca.Measured{Source: point.Source, Metric: point.MetricName, Unit: point.Unit, Statistic: point.Dimensions["statistic"], Dimensions: maps.Clone(point.Dimensions)},
	}, ""
}

// settleSampledBucket gives a sampled series the width its samples have: those
// a sender timed say only by their spacing what it is, and a collector that
// wakes less often than a source's interval samples at its own pace. It is
// for a series that was not coarsened, whose buckets are already wider.
func settleSampledBucket(s *rca.Series) {
	if s.Observation == rca.ObservationInterval || s.Native > 0 {
		return
	}
	if step := rca.MedianStep(s.Points); s.Bucket <= 0 || step > s.Bucket*3/2 {
		s.Bucket = step
	}
}

// collected is what a collector's point measures, and its series' role.
func (m *rcaMetricSemantics) collected(pack string, point analysis.MetricPoint) (signatures.Semantics, string) {
	key := sourceMetric{point.Source, point.MetricName}
	if pack == packGoRuntime {
		m.decision(key)
		// Whatever a decision calls it, it is of the collector agent.
		entry, _ := metricsemantics.Lookup(metricsemantics.Collector, pack+"/"+point.MetricName)
		semantics, _ := typedSemantics(entry, point.Unit)
		return semantics, rca.RoleContext
	}
	var entry metricsemantics.Entry
	var found bool
	switch namespace := collectorPacks[pack].namespace; namespace {
	case "":
		entry, found = metricsemantics.Lookup(metricsemantics.Collector, pack+"/"+point.MetricName)
	case metricsemantics.PrometheusMetric, metricsemantics.OTelMetric:
		entry, found = metricsemantics.Metric(namespace, point.MetricName, metricsemantics.Labels(point.Dimensions))
	default:
		entry, found = metricsemantics.Lookup(namespace, point.MetricName)
	}
	if !found {
		entry, found = metricsemantics.Lookup(metricsemantics.Canonical, point.MetricName)
	}
	over := cloudCombines(pack, point)
	var semantics signatures.Semantics
	var role string
	if found {
		semantics, role = typedSemantics(boundThrough(entry, 1, point.Kind == analysis.KindCounter || over.summed), point.Unit)
	}
	if decision, as, ok := m.decided(key, point.Unit, semantics, over); ok {
		return decision, as
	}
	if found {
		return over.of(semantics), role
	}
	return m.named(key, partWords(point.MetricName, point.Dimensions))
}

// azureOneServer are the Azure metrics of one server, whatever resource has them;
// those of the others may be of a scale set's or a plan's instances together,
// unless the resource is itself one instance.
var azureOneServer = map[string]bool{"cpu_percent": true, "memory_percent": true}

var azureOneInstance = map[string]bool{
	"microsoft.compute/virtualmachines": true, "microsoft.compute/virtualmachinescalesets/virtualmachines": true, "microsoft.classiccompute/virtualmachines": true,
}

// cloudCombines is how a cloud's statistic combines several instances. A
// minute's Average of an Auto Scaling group does, and so does that of anything
// whose point does not say it is of one instance.
func cloudCombines(pack string, point analysis.MetricPoint) combined {
	over := byStatistic(point.Dimensions["statistic"], point.Dimensions)
	switch pack {
	case "cloudwatch":
		over.single = slices.ContainsFunc(collectoragent.CloudInstanceDimensions, over.names)
	case "azure-monitor":
		over.single = azureOneServer[point.MetricName] || azureOneInstance[point.Dimensions[collectoragent.AzureResourceType]]
	default:
		over.single = true
	}
	return over
}

// sampledMetricsSource names, for decisions and series, the source of what a
// run's resource samples carry of its target.
const sampledMetricsSource = "resource_samples"

// sampledMetricSeries reads the target's measures a script's external_metrics
// scraped under the platform's own contracts (oracle.db.*, llm.gpu.*) beside
// each resource sample. What else samples carry (capture totals of a provider)
// repeats what that provider's own evidence says.
func sampledMetricSeries(manifest *RunArchiveManifest, resources []ResourceSample, metrics *rcaMetricSemantics, maxPoints int) []rca.Series {
	reader := newRCASeriesReader(-1, maxPoints)
	project := archiveIdentityScope(manifest).project
	templates := map[string]*rca.Series{}
	for _, sample := range resources {
		if sample.Timestamp.IsZero() {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(sample.External)) {
			template := templates[name]
			if template == nil {
				profile := sampledMetricProfile(name)
				if profile == "" {
					continue
				}
				entry, _ := metricsemantics.Lookup(metricsemantics.Canonical, name)
				semantics, role := metrics.sampled(name, entry)
				point := analysis.MetricPoint{Source: sampledMetricsSource, MetricName: name, Kind: analysis.KindGauge, Unit: entry.Unit}
				digest, identity := measuredSeriesDigest(point, project, analysis.SeriesObservation{Mode: rca.ObservationSnapshot}, []string{sampledMetricsSource, name})
				template = &rca.Series{
					ID: "monitor/" + profile + "/" + sampledMetricsSource + "/" + name + "/" + digest[:12], Kind: rca.SeriesProvider, Unit: entry.Unit,
					Observation: rca.ObservationSnapshot, Identity: identity, Measures: semantics.Kind, Semantics: semantics, Role: role,
					Evidence: rca.EvidenceRef{Kind: "resource_samples", Locator: manifest.ResourceSamplesFile + "#external_metrics=" + name},
					Measured: &rca.Measured{Source: sampledMetricsSource, Metric: name, Unit: entry.Unit},
				}
				templates[name] = template
			}
			value := sample.External[name]
			reader.add(template, rca.SeriesPoint{At: sample.Timestamp.UTC(), Value: value, Valid: finiteNonNegative(value)})
		}
	}
	for _, s := range reader.series {
		settleSampledBucket(s)
	}
	return reader.list()
}

// joinSampledMetrics adds them, within the series budget.
func joinSampledMetrics(input *rca.DetectionInput, sampled []rca.Series, budget rca.Budget) {
	if room := rcaSeriesRoom(input.Series, budget); room >= 0 && len(sampled) > room {
		input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: fmt.Sprintf("the series budget left out %d metrics of the resource samples", len(sampled)-room)})
		input.LeaveOut(sampled[room:]...)
		sampled = sampled[:room]
	}
	input.Series = append(input.Series, sampled...)
}

// sampledMetricProfile is the readiness profile whose contract a sampled
// metric's name is under, or "".
func sampledMetricProfile(name string) string {
	switch {
	case isOracleDBMetricName(name):
		return oracleDBMonitoringProfile().ID
	case strings.HasPrefix(name, gpuInferenceMetricPrefix):
		return gpuInferenceMonitoringProfile().ID
	}
	return ""
}

func (m *rcaMetricSemantics) sampled(name string, entry metricsemantics.Entry) (signatures.Semantics, string) {
	key := sourceMetric{sampledMetricsSource, name}
	declared, _ := typedSemantics(entry, entry.Unit)
	if decision, role, ok := m.decided(key, entry.Unit, declared, combined{}); ok {
		return decision, role
	}
	if entry.Key != "" {
		return typedSemantics(entry, entry.Unit)
	}
	return m.named(key, name)
}
