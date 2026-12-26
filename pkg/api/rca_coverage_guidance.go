package api

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// guidancePack is a monitor source pack that can measure evidence kinds.
type guidancePack struct {
	pack string
	// namespace is where what it can measure is declared, "" for kinds.
	namespace string
	// fixed says it reports its declared metrics unasked.
	fixed bool
	// collector says a collector agent runs it, beside its other packs.
	collector bool
	// kinds are what a management pack's polls measure, and events those the
	// provider's recorded events are.
	kinds, events []string
}

// kubernetesEventKinds are the kinds a kubernetes source's events are.
var kubernetesEventKinds = []string{signatures.KindNodeCondition, signatures.KindEviction, signatures.KindDeployEvent, signatures.KindProviderEvent}

// guidancePacks are the packs guidance can suggest, in the order it does.
var guidancePacks = []guidancePack{
	{pack: monitorprovider.PackPrometheusQuery, namespace: metricsemantics.PrometheusQuery, events: []string{signatures.KindProviderEvent}},
	{pack: monitorprovider.PackDynatrace, namespace: metricsemantics.DynatraceSelector, events: []string{signatures.KindProviderEvent, signatures.KindDeployEvent}},
	{pack: "kafka-offsets", collector: true, fixed: true, kinds: []string{signatures.KindConsumerLag}},
	{pack: "servicebus-runtime", collector: true, fixed: true, kinds: []string{signatures.KindQueueDepth, signatures.KindDeadLetters}},
	{pack: "solace-semp", collector: true, fixed: true, kinds: []string{signatures.KindQueueDepth}},
	{pack: "ibmmq-queues", collector: true, fixed: true, kinds: []string{signatures.KindQueueDepth, signatures.KindConsumerLag}},
	{pack: "jmx", namespace: metricsemantics.Collector, collector: true, fixed: true},
	{pack: "linux-hosts", namespace: metricsemantics.Collector, collector: true, fixed: true},
	{pack: "ssh-linux", namespace: metricsemantics.Collector, collector: true, fixed: true},
	{pack: "otel-metrics", namespace: metricsemantics.OTelMetric, collector: true},
	{pack: "cloudwatch", namespace: metricsemantics.CloudWatch, collector: true},
	{pack: "azure-monitor", namespace: metricsemantics.AzureMonitor, collector: true},
	{pack: monitorprovider.PackKubernetes, events: kubernetesEventKinds},
	{pack: monitorprovider.PackElastic, events: []string{signatures.KindProviderEvent}},
}

// entries are the declared metrics of a kind the pack can measure: the shipped
// presets and packs of queries, and only without one a metric to query.
func (p guidancePack) entries(kind string) []metricsemantics.Entry {
	in := func(namespace string) []metricsemantics.Entry {
		var out []metricsemantics.Entry
		for _, e := range metricsemantics.All() {
			if e.Namespace == namespace && e.Kind == kind && e.Role == metricsemantics.RoleCause &&
				(namespace != metricsemantics.Collector || slices.Contains(e.Packs, p.pack)) {
				out = append(out, e)
			}
		}
		return out
	}
	if p.namespace == "" {
		return nil
	}
	out := in(p.namespace)
	if len(out) == 0 && p.namespace == metricsemantics.PrometheusQuery {
		out = in(metricsemantics.PrometheusMetric)
	}
	return out
}

// guidanceMetric is what a metric is asked for by.
func guidanceMetric(e metricsemantics.Entry, pack string) string {
	if e.Namespace == metricsemantics.Collector {
		return strings.TrimPrefix(e.Key, pack+"/")
	}
	return e.Key
}

// runEvidence is how the run itself measures a kind.
type runEvidence struct{ label, text string }

const (
	runEvidenceRequests    = "The run measures this itself, from its requests to a dependency; this one recorded none it could use."
	runEvidenceConnections = "The run measures this itself, from requests that open a new connection; this one recorded none it could use."
	runEvidenceDevices     = "The run measures this itself where it drives mobile devices; this one recorded none it could use."
)

var runEvidenceKinds = map[string]runEvidence{
	signatures.KindDownstreamLatency: {"the dependencies' response time", runEvidenceRequests},
	signatures.KindDownstreamErrors:  {"the dependencies' error rate", runEvidenceRequests},
	signatures.KindPayloadSize:       {"the size of the dependencies' responses", runEvidenceRequests},
	signatures.KindRetries:           {"", runEvidenceRequests},
	signatures.KindRateLimit:         {"", runEvidenceRequests},
	signatures.KindDNS:               {"DNS lookup time", runEvidenceConnections},
	signatures.KindConnect:           {"connection time", runEvidenceConnections},
	signatures.KindTLS:               {"TLS handshake time", runEvidenceConnections},
	signatures.KindGeneratorPressure: {"the load generators' resources", "The load generators report this with the run's resource samples; this run archived none it could use."},
	signatures.KindAppCrash:          {"app crashes on the devices", runEvidenceDevices},
	signatures.KindDeviceCPU:         {"the app's CPU share on the devices", runEvidenceDevices},
	signatures.KindDeviceMemory:      {"the app's memory on the devices", runEvidenceDevices},
	signatures.KindDeviceTemperature: {"the devices' battery temperature", runEvidenceDevices},
	signatures.KindDeviceJank:        {"late frames on the devices", runEvidenceDevices},
	signatures.KindDeviceHarness:     {"the time to reach the devices through their hub", runEvidenceDevices},
}

// runEvidenceNotOnIOS begins the text of what no run on iOS alone can measure.
const runEvidenceNotOnIOS = "This is not available on iOS"

// runEvidenceOn is how the run measures a kind where it drove iOS devices, and
// any others: what is sampled of the app is read on Android only.
func runEvidenceOn(kind string, ios, others bool) string {
	text := runEvidenceKinds[kind].text
	if !ios || !sampledOnAndroid(kind) {
		return text
	}
	if others {
		return text + " It is not available on iOS."
	}
	return runEvidenceNotOnIOS + ": APEX Load reads it on Android devices only."
}

// sampledOnAndroid reports whether a kind is one ApexLoad samples of the app, which
// it can on Android only.
func sampledOnAndroid(kind string) bool {
	return slices.ContainsFunc(rca.DeviceMetrics, func(m rca.DeviceMetric) bool { return m.Sampled() && m.Kind == kind })
}

// guidanceKindLabel names a kind inside a sentence.
func guidanceKindLabel(kind string) string {
	if e := runEvidenceKinds[kind]; e.label != "" {
		return e.label
	}
	if kind == signatures.KindProviderEvent {
		return "events a monitoring provider recorded"
	}
	if kind == signatures.KindValidityAnomaly {
		return "signs that the run fell behind its load"
	}
	k, _ := metricsemantics.KindNamed(kind)
	label := []rune(cmp.Or(k.Label, kind))
	// An abbreviation (CPU, KV cache) keeps its capitals.
	if len(label) > 1 && !unicode.IsUpper(label[1]) {
		label[0] = unicode.ToLower(label[0])
	}
	return string(label)
}

// guidanceSource is one of the run's monitor sources as guidance sees it.
type guidanceSource struct {
	RunMonitorCoverage
	guidancePack
	// asked are the metrics of each kind the source was asked for, and events
	// whether it was asked for the events of each.
	asked  map[string][]string
	events map[string]bool
	// returned says some series or batch came of it.
	returned bool
}

// eventReads are the reads a source's events of a kind come from, by their
// coverage keys. An Elastic source's do not say which of them read its logs.
func (s guidanceSource) eventReads(kind string) []string {
	if !s.events[kind] {
		return nil
	}
	var out []string
	add := func(asked bool, key string) {
		if asked {
			out = append(out, key)
		}
	}
	recorded := kind == signatures.KindProviderEvent
	switch {
	case s.Dynatrace != nil:
		add(s.Dynatrace.Events, "events")
		add(s.Dynatrace.Problems && recorded, "problems")
		for _, q := range s.Dynatrace.Grail {
			add(q.Kind == "event" || q.Kind == "log" && recorded, "grail:"+q.Name)
		}
	case s.PrometheusSelection != nil:
		add(s.PrometheusSelection.Alerts, "alerts")
		add(s.PrometheusSelection.Targets, "targets")
	case s.guidancePack.pack == monitorprovider.PackKubernetes:
		for _, key := range slices.Sorted(maps.Keys(s.ProviderCoverage)) {
			add(strings.HasPrefix(key, kubernetesCoveragePrefix), key)
		}
	}
	return out
}

// wholePollReads are the coverage keys of a poll that failed before it could
// ask anything. Nothing clears one when a later poll succeeds.
var wholePollReads = []string{"collection", "controller", "executor", "query"}

// failed says why a read was refused or failed, and whether it was.
func (s guidanceSource) failed(key string) (string, bool) {
	switch read := s.ProviderCoverage[key]; read.Status {
	case "", "complete", "partial", "truncated", "pending", "no_data", "empty":
		return "", false
	default:
		return cmp.Or(read.Message, rcaHumanize(read.Status)), true
	}
}

// refused says why some of a source's events of a kind could not be read, and
// whether that is so.
func (s guidanceSource) refused(kind string) (string, bool) {
	if !s.events[kind] {
		return "", false
	}
	reads := s.eventReads(kind)
	for _, key := range reads {
		if why, is := s.failed(key); is && !s.polled(key) {
			return why, true
		}
	}
	for _, key := range wholePollReads {
		if why, is := s.failed(key); is && !s.recovered(s.ProviderCoverage[key], reads) {
			return why, true
		}
	}
	return "", false
}

// polled reports whether nearly every poll of a current state read it.
func (s guidanceSource) polled(key string) bool {
	return s.ProviderCoverage[key+"_polling"].Status == "complete"
}

// recovered reports whether the reads finished one that reached the end of
// the window a failed poll was to read. A refused or unfinished read names the
// window's end too. Where the reads are not known, one that reached it
// unfinished may have been them.
func (s guidanceSource) recovered(failure monitorprovider.Coverage, reads []string) bool {
	reached := func(key string) bool {
		read, has := s.ProviderCoverage[key]
		return s.polled(key) || has && !read.To.Before(failure.To)
	}
	finished := func(key string) bool {
		switch read := s.ProviderCoverage[key]; read.Status {
		case "complete", "no_data", "empty", "truncated":
			return true
		default:
			return s.polled(key) || read.Status == "partial" && read.Truncated
		}
	}
	if len(reads) > 0 {
		return !slices.ContainsFunc(reads, func(key string) bool { return !reached(key) || !finished(key) })
	}
	read := false
	for key := range s.ProviderCoverage {
		if key != "retention" && key != "archive" && !slices.Contains(wholePollReads, key) && reached(key) {
			if !finished(key) {
				return false
			}
			read = true
		}
	}
	return read
}

// unwatchedNodes reports whether a kubernetes source leaves out the namespace
// a cluster records its nodes' events in.
func (s guidanceSource) unwatchedNodes(kind string) bool {
	reads := s.eventReads(kind)
	return kind == signatures.KindNodeCondition && s.guidancePack.pack == monitorprovider.PackKubernetes && len(reads) > 0 && !slices.Contains(reads, kubernetesCoveragePrefix+kubernetesNodeNamespace)
}

func (s guidanceSource) named() string {
	return fmt.Sprintf("the %s source %q", s.guidancePack.pack, printableSource(cmp.Or(s.SourceName, s.SourceID)))
}

// eventsAskedFor are the kinds of events a source was asked for.
func eventsAskedFor(c RunMonitorCoverage) map[string]bool {
	out := map[string]bool{}
	if selection := c.PrometheusSelection; selection != nil {
		out[signatures.KindProviderEvent] = selection.Alerts || selection.Targets
	}
	if selection := c.Dynatrace; selection != nil {
		events := selection.Events
		recorded := selection.Problems || events
		for _, q := range selection.Grail {
			events = events || q.Kind == "event"
			recorded = recorded || q.Kind == "event" || q.Kind == "log"
		}
		out[signatures.KindProviderEvent], out[signatures.KindDeployEvent] = recorded, events
	}
	// Error logs are what an Elastic source records.
	out[signatures.KindProviderEvent] = out[signatures.KindProviderEvent] || c.Elastic != nil
	if c.Pack == monitorprovider.PackKubernetes {
		for _, kind := range kubernetesEventKinds {
			out[kind] = true
		}
	}
	return out
}

// guidanceSources reads what each of the run's sources was asked to measure,
// ordered by ID.
func guidanceSources(manifest *RunArchiveManifest, series []rca.Series, semantics *rcaMetricSemantics) []guidanceSource {
	returned := map[string]bool{}
	for _, s := range series {
		if s.Measured != nil && slices.ContainsFunc(s.Points, func(p rca.SeriesPoint) bool { return p.Valid }) {
			returned[s.Measured.Source] = true
		}
	}
	var out []guidanceSource
	seen := map[string]bool{}
	for _, coverage := range manifest.MonitorCoverage {
		i := slices.IndexFunc(guidancePacks, func(p guidancePack) bool { return p.pack == coverage.Pack })
		// One deleted since it was bound to the run cannot be checked or added to.
		if i < 0 || seen[coverage.SourceID] || coverage.Reason == "source_deleted" {
			continue
		}
		seen[coverage.SourceID] = true
		source := guidanceSource{RunMonitorCoverage: coverage, guidancePack: guidancePacks[i], asked: map[string][]string{}, events: eventsAskedFor(coverage), returned: returned[coverage.SourceID] || coverage.Batches > 0}
		ask := func(point analysis.MetricPoint) {
			point.Source = coverage.SourceID
			if measured, _ := semantics.provider(point); measured.Kind != "" {
				source.asked[measured.Kind] = append(source.asked[measured.Kind], point.MetricName)
			}
		}
		if selection := coverage.PrometheusSelection; selection != nil {
			for _, q := range selection.Queries {
				ask(analysis.MetricPoint{MetricName: q.Name, Unit: q.Unit, Provider: &analysis.ProviderMeasurement{QueryID: q.ID, MetricID: q.ID}})
			}
		}
		if selection := coverage.Dynatrace; selection != nil {
			for _, m := range selection.Metrics {
				ask(analysis.MetricPoint{MetricName: m.Name, Unit: m.Unit, Provider: &analysis.ProviderMeasurement{MetricID: dynatrace.MetricID(m), CatalogPath: m.MetricSelector}})
			}
			for _, q := range selection.Grail {
				if q.Kind == "metric" {
					ask(analysis.MetricPoint{MetricName: q.Name, Unit: q.Unit, Provider: &analysis.ProviderMeasurement{MetricID: dynatrace.GrailMetricID(q)}})
				}
			}
		}
		out = append(out, source)
	}
	slices.SortStableFunc(out, func(a, b guidanceSource) int { return strings.Compare(a.SourceID, b.SourceID) })
	return out
}

// check suggests looking at a source that should have measured a kind.
func (s guidanceSource) check(kind string) (rca.CoverageSuggestion, bool) {
	out := rca.CoverageSuggestion{Action: rca.SuggestCheckSource, Kind: kind, Pack: s.guidancePack.pack, SourceID: s.SourceID}
	var because string
	if s.Reason != "" {
		because = " (" + strings.ToLower(rcaHumanize(printableSource(s.Reason))) + ")"
	}
	entries := s.entries(kind)
	if why, ok := s.refused(kind); ok {
		out.Text = fmt.Sprintf("Check %s: %s could not be read (%s).", s.named(), guidanceKindLabel(kind), printableSource(why))
		return out, true
	}
	switch asked := s.asked[kind]; {
	case len(asked) > 0:
		out.Metric = printableSource(asked[0])
	case s.fixed && len(entries) > 0:
		out.Metric, out.Label = guidanceMetric(entries[0], s.guidancePack.pack), entries[0].Label
	case s.fixed && slices.Contains(s.kinds, kind), s.events[kind] && !s.returned:
	case len(entries) > 0 && !s.returned && s.PrometheusSelection == nil && s.Dynatrace == nil:
		// What its target reports is not known here, only that nothing came.
		out.Text = fmt.Sprintf("Check %s: it returned no data%s.", s.named(), because)
		return out, true
	default:
		return rca.CoverageSuggestion{}, false
	}
	what := cmp.Or(out.Metric, guidanceKindLabel(kind))
	out.Text = fmt.Sprintf("Check %s: it was to report %s, and returned nothing that could be used%s.", s.named(), what, because)
	return out, true
}

// Tiers of a suggestion: what takes the least to set up comes first.
const (
	tierCheck = iota
	tierConnected
	tierConnection
	tierNew
)

type tieredSuggestion struct {
	rca.CoverageSuggestion
	tier, nth int
}

// suggestMeasuring lists what would measure a kind, the least work first and
// then turn about between packs.
func suggestMeasuring(kind string, sources []guidanceSource, ios, others bool) []rca.CoverageSuggestion {
	var found []tieredSuggestion
	checked := map[string]bool{}
	for _, s := range sources {
		if suggestion, ok := s.check(kind); ok {
			checked[s.SourceID] = true
			found = append(found, tieredSuggestion{suggestion, tierCheck, 0})
		}
	}
	collector := slices.ContainsFunc(sources, func(s guidanceSource) bool { return s.collector || s.ExecutorMode == "collector" })
	for _, p := range guidancePacks {
		var connected *guidanceSource
		waiting := false
		for i := range sources {
			if sources[i].guidancePack.pack != p.pack {
				continue
			}
			if checked[sources[i].SourceID] {
				waiting = true
			} else if connected == nil {
				connected = &sources[i]
			}
		}
		if waiting && connected == nil {
			// Once the source that should measure it does, no other is needed.
			continue
		}
		nth := 0
		add := func(suggestion rca.CoverageSuggestion, tier int) {
			suggestion.Kind = kind
			if tier == tierNew || p.fixed {
				suggestion.SourceID = ""
			}
			found = append(found, tieredSuggestion{suggestion, tier, nth})
			nth++
		}
		if slices.Contains(p.events, kind) {
			what := "problems and events"
			switch p.pack {
			case monitorprovider.PackPrometheusQuery:
				what = "alerts and targets"
			case monitorprovider.PackElastic:
				what = "error logs"
			case monitorprovider.PackKubernetes:
				what = "the cluster's events"
			}
			if connected != nil && p.pack == monitorprovider.PackKubernetes {
				if connected.unwatchedNodes(kind) {
					add(rca.CoverageSuggestion{Action: rca.SuggestAddMetric, Pack: p.pack, SourceID: connected.SourceID, Text: fmt.Sprintf("Have %s read the namespace %s, where a cluster records its nodes' events.", connected.named(), kubernetesNodeNamespace)}, tierConnected)
				}
				// It collects all else there is; the namespaces it reads had none.
				continue
			}
			if connected != nil {
				add(rca.CoverageSuggestion{Action: rca.SuggestAddMetric, Pack: p.pack, SourceID: connected.SourceID, Text: fmt.Sprintf("Have %s collect %s.", connected.named(), what)}, tierConnected)
			} else {
				add(rca.CoverageSuggestion{Action: rca.SuggestConnectSource, Pack: p.pack, Text: fmt.Sprintf("Connect a source with the %s pack that collects %s.", p.pack, what)}, tierNew)
			}
		}
		if slices.Contains(p.kinds, kind) && connected == nil {
			action, tier := rca.SuggestConnectSource, tierNew
			if collector {
				action, tier = rca.SuggestAddPack, tierConnection
			}
			add(rca.CoverageSuggestion{Action: action, Pack: p.pack, Text: fmt.Sprintf("Connect a source with the %s pack: it reports %s.", p.pack, guidanceKindLabel(kind))}, tier)
		}
		for _, e := range p.entries(kind) {
			suggestion, tier := rca.CoverageSuggestion{Action: rca.SuggestConnectSource, Pack: p.pack, Label: e.Label}, tierNew
			what := "the metric "
			switch {
			case e.Namespace == metricsemantics.PrometheusQuery && slices.Contains(e.Packs, metricsemantics.PackPrometheusPresets):
				suggestion.Preset, what = e.Key, "the preset "
			case e.Namespace == metricsemantics.PrometheusQuery:
				suggestion.Preset, what = e.Key, "the "+strings.Join(e.Packs, ", ")+" metric pack's query "
			case e.Namespace == metricsemantics.PrometheusMetric:
				suggestion.Metric, what = e.Key, "a query of "
			default:
				suggestion.Metric = guidanceMetric(e, p.pack)
			}
			what += suggestion.Preset + suggestion.Metric
			switch {
			case p.fixed && connected != nil:
				// It reports all it has.
				continue
			case p.fixed && collector:
				suggestion.Action, tier = rca.SuggestAddPack, tierConnection
			case connected != nil && suggestion.Preset != "" && !slices.Contains(e.Packs, metricsemantics.PackPrometheusPresets):
				suggestion.Action, suggestion.Pack, suggestion.SourceID, tier = rca.SuggestAddPack, e.Packs[0], connected.SourceID, tierConnection
			case connected != nil:
				suggestion.Action, suggestion.SourceID, tier = rca.SuggestAddMetric, connected.SourceID, tierConnected
			}
			switch {
			case connected != nil:
				suggestion.Text = fmt.Sprintf("Add %s to %s: %s.", what, connected.named(), e.Label)
			case p.fixed:
				suggestion.Text = fmt.Sprintf("Connect a source with the %s pack: it reports %s (%s).", p.pack, suggestion.Metric, e.Label)
			default:
				suggestion.Text = fmt.Sprintf("Connect a source with the %s pack and add %s: %s.", p.pack, what, e.Label)
			}
			add(suggestion, tier)
		}
	}
	slices.SortStableFunc(found, func(a, b tieredSuggestion) int {
		return cmp.Or(cmp.Compare(a.tier, b.tier), cmp.Compare(a.nth, b.nth))
	})
	out := make([]rca.CoverageSuggestion, 0, len(found)+2)
	for _, f := range found {
		out = append(out, f.CoverageSuggestion)
	}
	if _, custom := metricsemantics.KindNamed(kind); custom && len(out) == 0 {
		out = append(out, rca.CoverageSuggestion{Action: rca.SuggestCustomMetric, Kind: kind,
			Text: fmt.Sprintf("No shipped preset or pack measures %s: add a query of your own to a monitor source, and record a metric-kind decision (rca_metric_kind) that its metric is of kind %s.", guidanceKindLabel(kind), kind)})
	}
	if text := runEvidenceOn(kind, ios, others); text != "" {
		out = append(out, rca.CoverageSuggestion{Action: rca.SuggestRunEvidence, Kind: kind, Text: text})
	}
	return out
}

// guideRCACoverage says what would measure what each signature lacked, and
// keeps the most relevant signatures. It reads only what the run's archive
// froze, so the same analysis always suggests the same.
func guideRCACoverage(guidance []rca.CoverageGuidance, manifest *RunArchiveManifest, series []rca.Series, semantics *rcaMetricSemantics, devices *deviceCollector) ([]rca.CoverageGuidance, []rca.Limitation) {
	if len(guidance) == 0 {
		return nil, nil
	}
	sources := guidanceSources(manifest, series, semantics)
	ios, others := devices.platforms()
	// A provider that was asked for its events and answered had none to record.
	// One whose answer was a refusal is worth checking whatever others said.
	quiet := func(kind string) bool {
		return slices.ContainsFunc(sources, func(s guidanceSource) bool {
			return s.events[kind] && s.returned && !s.unwatchedNodes(kind)
		})
	}
	refused := func(kind string) bool {
		return slices.ContainsFunc(sources, func(s guidanceSource) bool { _, is := s.refused(kind); return is })
	}
	// What none of the run's devices can report is worth no place that something
	// could be done about: the coverage says it of the platform too.
	var out, never []rca.CoverageGuidance
	for _, g := range guidance {
		if slices.ContainsFunc(g.MissingKinds, quiet) && !slices.ContainsFunc(g.MissingKinds, refused) {
			continue
		}
		var labels []string
		var lists [][]rca.CoverageSuggestion
		for _, kind := range g.MissingKinds {
			labels = append(labels, guidanceKindLabel(kind))
			lists = append(lists, suggestMeasuring(kind, sources, ios, others))
		}
		g.Text = "Nothing measured " + strings.Join(labels, " or ") + "."
		g.Suggestions = turnAbout(lists, rca.MaxCoverageSuggestions)
		if ios && !others && !slices.ContainsFunc(g.MissingKinds, func(kind string) bool { return !sampledOnAndroid(kind) }) {
			never = append(never, g)
			continue
		}
		out = append(out, g)
	}
	out = append(out, never...)
	if len(out) <= rca.MaxCoverageGuidance {
		return out, nil
	}
	var left []string
	for _, g := range out[rca.MaxCoverageGuidance:] {
		left = append(left, rcaSignatureTitle(g.Signature))
	}
	return out[:rca.MaxCoverageGuidance], []rca.Limitation{{Code: rca.LimitationCoverageGuidanceTruncated,
		Detail: fmt.Sprintf("%d causes had no evidence to be judged by; guidance is given for the %d most relevant, and none for: %s", len(out), rca.MaxCoverageGuidance, strings.Join(left, ", "))}}
}

// turnAbout takes the first of each list, then the second of each, without
// saying the same twice.
func turnAbout(lists [][]rca.CoverageSuggestion, limit int) []rca.CoverageSuggestion {
	out, said := []rca.CoverageSuggestion{}, map[string]bool{}
	for i, more := 0, true; more; i++ {
		more = false
		for _, list := range lists {
			if i >= len(list) {
				continue
			}
			more = true
			if s := list[i]; len(out) < limit && !said[s.Text] {
				said[s.Text] = true
				out = append(out, s)
			}
		}
	}
	return out
}
