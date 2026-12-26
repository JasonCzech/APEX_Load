package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/collectoragent"
	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Limitations on how metrics were read.
const (
	limitationMetricSemanticsKeywordOnly      = "metric_semantics_keyword_only"
	limitationMetricSemanticsOverrideConflict = "metric_semantics_override_conflict"
	limitationMetricSemanticsBoundUnit        = "metric_semantics_bound_unit"
	limitationMetricSemanticsPolarityUnused   = "metric_semantics_polarity_unused"
	limitationMetricSemanticsUnmatched        = "metric_semantics_decision_unmatched"
)

// Bounds on an operator's decision about a metric. A metric name is as long
// as a dataset or provider may write it.
const (
	maxRCAMetricKindSourceBytes = 256
	maxRCAMetricKindMetricBytes = 512
	maxRCAMetricKindUnitBytes   = 64
)

// rcaMetricKindDefinition is the body of an rca_metric_kind analysis
// definition: what one source's metric measures.
type rcaMetricKindDefinition struct {
	SourceID string `json:"source_id"`
	Metric   string `json:"metric"`
	// Kind is an evidence kind (metricsemantics.Kinds), or none.
	Kind string `json:"kind"`
	// Polarity is higher_is_worse or lower_is_worse; omitted, the kind's own. A count
	// of replicas is read as it moves, for both ways are causes: it takes none but the
	// kind's own, and another in a decision saved before that was so is not applied.
	Polarity string `json:"polarity,omitempty"`
	// Bound is the value the metric cannot pass, in Unit or, without one, in
	// the metric's own unit.
	Bound *float64 `json:"bound,omitempty"`
	Unit  string   `json:"unit,omitempty"`
}

// rcaMetricKind is a decision as an evidence revision froze it.
type rcaMetricKind struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	rcaMetricKindDefinition
}

func validateRCAMetricKindDefinition(raw json.RawMessage) error {
	var m rcaMetricKindDefinition
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&m) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return errors.New("invalid metric kind")
	}
	kind, known := metricsemantics.KindNamed(m.Kind)
	switch {
	case !plainText(m.SourceID, maxRCAMetricKindSourceBytes):
		return fmt.Errorf("source_id must be 1 to %d bytes", maxRCAMetricKindSourceBytes)
	case !plainText(m.Metric, maxRCAMetricKindMetricBytes):
		return fmt.Errorf("metric must be 1 to %d bytes", maxRCAMetricKindMetricBytes)
	case !known:
		names := []string{}
		for _, k := range metricsemantics.Kinds() {
			names = append(names, k.Name)
		}
		return errors.New("kind must be one of " + strings.Join(names, ", "))
	case kind.Name == metricsemantics.KindNone && (m.Polarity != "" && m.Polarity != signatures.Neutral || m.Bound != nil):
		return errors.New("a metric of kind none has no polarity or bound")
	case kind.Name != metricsemantics.KindNone && m.Polarity != "" && m.Polarity != signatures.HigherIsWorse && m.Polarity != signatures.LowerIsWorse:
		return errors.New("polarity must be higher_is_worse or lower_is_worse")
	case m.polarityUnused():
		return errors.New("a count of replicas has no polarity: fewer and more of them are each read as a cause of their own")
	case m.Bound != nil && (math.IsNaN(*m.Bound) || math.IsInf(*m.Bound, 0) || *m.Bound < 0):
		return errors.New("bound must be a number of at least 0")
	case m.Unit != "" && !plainText(m.Unit, maxRCAMetricKindUnitBytes):
		return fmt.Errorf("unit must be at most %d bytes", maxRCAMetricKindUnitBytes)
	}
	return nil
}

// polarityUnused reports whether the decision gives a count of replicas a way it
// worsens, which is not applied.
func (m rcaMetricKindDefinition) polarityUnused() bool {
	kind, _ := metricsemantics.KindNamed(m.Kind)
	return (kind.Name == signatures.KindReplicasReady || kind.Name == signatures.KindReplicasDesired) && m.Polarity != "" && m.Polarity != kind.Polarity
}

// rcaMetricKindSubject is the metric a stored decision is about, so that a
// project keeps one decision for each.
func rcaMetricKindSubject(raw json.RawMessage) string {
	var m rcaMetricKindDefinition
	_ = json.Unmarshal(raw, &m)
	return m.SourceID + "\x00" + m.Metric
}

// loadRCAMetricKinds reads a project's current decisions about what metrics
// measure, ordered by ID, and their digest.
func loadRCAMetricKinds(store any, project string) ([]rcaMetricKind, string, error) {
	return loadRCADefinitions(store, project, storage.AnalysisDefinitionKindRCAMetricKind, func(d storage.AnalysisDefinition) (rcaMetricKind, bool) {
		out := rcaMetricKind{ID: d.ID, Revision: d.Revision}
		return out, json.Unmarshal(d.Definition, &out.rcaMetricKindDefinition) == nil
	}, func(a, b rcaMetricKind) int { return strings.Compare(a.ID, b.ID) })
}

func (m rcaMetricKind) semantics(unit string) signatures.Semantics {
	kind, _ := metricsemantics.KindNamed(m.Kind)
	if m.polarityUnused() {
		m.Polarity = ""
	}
	out := signatures.Semantics{Kind: kind.Name, Polarity: cmp.Or(m.Polarity, kind.Polarity), Unit: cmp.Or(unit, m.Unit), Source: signatures.SourceOverride}
	if out.Kind == metricsemantics.KindNone {
		out.Kind = ""
	}
	if m.bounds(unit) {
		out.Bound = signatures.Bound{Value: *m.Bound, Source: signatures.BoundOperator}
	}
	return out
}

// bounds reports whether the decision's limit applies to values in unit.
func (m rcaMetricKind) bounds(unit string) bool {
	return m.Bound != nil && sameUnit(m.Unit, unit)
}

// sourceMetric names a metric of a monitor source or an imported source.
type sourceMetric struct{ source, metric string }

// rcaMetricSemantics says what a run's monitored and imported metrics
// measure: as an operator decided, else as the metric is declared
// (metricsemantics), else by the keywords in its name. It is for one
// analysis, not for concurrent use.
type rcaMetricSemantics struct {
	queries   map[sourceMetric]prometheus.Query
	read      map[sourceMetric]readExpression
	overrides map[sourceMetric]rcaMetricKind
	// repeated are the metrics more than one decision names; those a series
	// was read by are conflicts, and those read by name alone keywords.
	repeated, conflicts map[sourceMetric]bool
	keywords            map[sourceMetric]string
	// otherUnits are the metrics whose decided limit was not used, for it is in
	// another unit than theirs, and both units.
	otherUnits map[sourceMetric]string
	// met are the metrics met in the run that a decision names, and sources the
	// sources of all that were met.
	met     map[sourceMetric]bool
	sources map[string]bool
}

type readExpression struct {
	base    prometheus.BaseMetric
	follows bool
	names   []string
	// whole is how the expression combines what it reads, when it follows none.
	whole prometheus.BaseMetric
	// lead is the shipped metric the value still moves with (1) or against
	// (-1), for a query that kept a preset's ID; direction 0 says neither.
	lead      prometheus.BaseMetric
	direction int
}

// newRCAMetricSemantics reads the queries a run froze and a project's
// decisions, which are in ID order: the first about a metric applies.
func newRCAMetricSemantics(manifest *RunArchiveManifest, decisions []rcaMetricKind) *rcaMetricSemantics {
	m := &rcaMetricSemantics{queries: map[sourceMetric]prometheus.Query{}, read: map[sourceMetric]readExpression{}, overrides: map[sourceMetric]rcaMetricKind{},
		repeated: map[sourceMetric]bool{}, conflicts: map[sourceMetric]bool{}, keywords: map[sourceMetric]string{}, otherUnits: map[sourceMetric]string{},
		met: map[sourceMetric]bool{}, sources: map[string]bool{}}
	for _, coverage := range manifest.MonitorCoverage {
		if coverage.PrometheusSelection == nil {
			continue
		}
		for _, query := range coverage.PrometheusSelection.Queries {
			m.queries[sourceMetric{coverage.SourceID, query.ID}] = query
		}
	}
	for _, decision := range decisions {
		key := sourceMetric{decision.SourceID, decision.Metric}
		if _, taken := m.overrides[key]; taken {
			m.repeated[key] = true
			continue
		}
		m.overrides[key] = decision
	}
	return m
}

// decision is what an operator decided about a metric that the run has.
func (m *rcaMetricSemantics) decision(key sourceMetric) (rcaMetricKind, bool) {
	m.sources[key.source] = true
	decision, ok := m.overrides[key]
	if ok {
		m.met[key] = true
	}
	return decision, ok
}

// decided is the operator's decision about a metric, over what that is declared
// to be. It says what the metric measures and leaves what it does not speak of:
// that the metric is the limit of another, what its value stands for and, where
// the two agree on the kind and which way it worsens, the limit it has. A limit
// decided in another unit than the metric's is none, and is said to be.
func (m *rcaMetricSemantics) decided(key sourceMetric, unit string, declared signatures.Semantics, over combined) (signatures.Semantics, string, bool) {
	decision, ok := m.decision(key)
	if !ok {
		return signatures.Semantics{}, "", false
	}
	if m.repeated[key] {
		m.conflicts[key] = true
	}
	if decision.Bound != nil && !decision.bounds(unit) {
		m.otherUnits[key] = fmt.Sprintf(" (limit in %s, metric in %s)", decision.Unit, unit)
	}
	out := decision.semantics(unit)
	out.Metric = declared.Metric
	if out.Kind == declared.Kind && out.Polarity == declared.Polarity && !decision.bounds(unit) {
		out.Bound, out.LimitedBy = declared.Bound, declared.LimitedBy
	}
	return over.of(out), seriesRole(metricsemantics.RoleOf(decision.Kind)), true
}

// named is what a metric's name alone says, with words added for the
// keywords to read.
func (m *rcaMetricSemantics) named(key sourceMetric, words string) (signatures.Semantics, string) {
	semantics := signatures.Describe(words)
	if semantics.Kind != "" {
		m.keywords[key] = semantics.Kind
	}
	return semantics, ""
}

// provider is what a monitor point's series measures, and its role: "" for
// one that takes its kind's default.
func (m *rcaMetricSemantics) provider(point analysis.MetricPoint) (signatures.Semantics, string) {
	key := sourceMetric{point.Source, point.MetricName}
	semantics, role, words, over := m.providerDeclares(point)
	if decision, as, ok := m.decided(key, point.Unit, semantics, over); ok {
		return decision, as
	}
	if words != "" {
		semantics, role = m.named(key, words)
		read := m.read[sourceMetric{point.Source, point.Provider.QueryID}]
		if semantics.Kind == signatures.KindMemory && metricsemantics.CountsPageCache(read.names) {
			role = metricsemantics.RoleDetail
		}
		return semantics, role
	}
	return over.of(semantics), role
}

// providerDeclares is what a monitor point's metric is declared to be, or the
// words to read it by when it is not, and how its value combines several.
func (m *rcaMetricSemantics) providerDeclares(point analysis.MetricPoint) (semantics signatures.Semantics, role, words string, over combined) {
	// The keywords also read the metric a query or selector follows: its own
	// name may say nothing.
	words = point.MetricName + " " + point.Provider.MetricID
	entry, follows, ok := m.queried(point)
	if read, frozen := m.read[sourceMetric{point.Source, point.Provider.QueryID}]; frozen {
		whole := read.whole
		if read.follows {
			whole = read.base
		}
		over = byExpression(whole, point.Dimensions)
	}
	if ok {
		semantics, role = typedSemantics(entry, point.Unit)
		return semantics, role, "", over
	}
	words += " " + follows
	for _, selector := range []string{point.Provider.CatalogPath, point.Provider.MetricID} {
		name, own, ok := dynatrace.BaseMetric(selector)
		if !ok {
			continue
		}
		if over.names == nil {
			merged, onePlace := dynatrace.Merged(selector)
			over = byStatistic(point.Provider.Statistic, point.Dimensions)
			over.single, over.place = !merged, onePlace
		}
		over.ofContainers = over.ofContainers || ofEachContainer(name)
		if entry, ok := metricsemantics.Lookup(metricsemantics.DynatraceSelector, name); ok {
			semantics, role = typedSemantics(boundThrough(entry, 1, !own || point.Provider.Statistic == "sum"), point.Unit)
			return semantics, role, "", over
		}
		words += " " + name
	}
	if entry, ok := metricsemantics.Lookup(metricsemantics.Canonical, point.MetricName); ok {
		semantics, role = typedSemantics(entry, point.Unit)
		return semantics, role, "", over
	}
	return signatures.Semantics{}, "", words, over
}

// combined is how one value stands for several things, whatever they are said to
// measure.
type combined struct {
	summed, averaged, lowest, highest bool
	// single says it is of one thing after all.
	single bool
	// names reports whether the series' labels, or what was selected, name one
	// value of a label.
	names func(label string) bool
	// averagedBy reports whether what was averaged is of one value of a label, though
	// the result may no longer name it: the busiest of several hosts' averages.
	averagedBy func(label string) bool
	// place says one host, process or pod was selected in another way.
	place bool
	// ofContainers says the metric is measured for each container.
	ofContainers bool
}

// byStatistic is how a statistic taken over several things combines them.
func byStatistic(statistic string, dimensions map[string]string) combined {
	c := combined{names: func(label string) bool { return dimensions[label] != "" }}
	switch strings.ToLower(statistic) {
	case "sum":
		c.summed = true
	case "max", "maximum":
		c.highest = true
	case "min", "minimum":
		c.lowest = true
	default:
		c.averaged = true
	}
	return c
}

func byExpression(base prometheus.BaseMetric, dimensions map[string]string) combined {
	return combined{summed: base.Summed, averaged: base.Averaged, lowest: base.Lowest, highest: base.Highest,
		names:        func(label string) bool { return dimensions[label] != "" || base.Selects(label) },
		averagedBy:   base.AveragedBy,
		ofContainers: ofEachContainer(base.Name)}
}

// containerMetrics begin the names of what is measured for each container, in
// Prometheus, Dynatrace and OpenTelemetry.
var containerMetrics = []string{"container_", "kube_pod_container_", "builtin:containers.", "builtin:kubernetes.container.", "container.", "k8s.container."}

func ofEachContainer(metric string) bool {
	return slices.ContainsFunc(containerMetrics, func(prefix string) bool { return strings.HasPrefix(metric, prefix) })
}

// of is what a metric measures, with what its value stands for: several added
// up, or several that may each run out behind their average or the best of them.
func (c combined) of(s signatures.Semantics) signatures.Semantics {
	if s.Kind == "" || s.Source == signatures.SourceKeyword {
		return s
	}
	best := c.lowest
	if s.Polarity == signatures.LowerIsWorse {
		best = c.highest
	}
	s.Summed = c.summed
	if s.Blended = best && !c.ofOne(s.Kind, c.names); c.averaged && !s.Blended {
		s.Blended = !c.ofOne(s.Kind, func(label string) bool {
			return c.names != nil && c.names(label) || c.averagedBy != nil && c.averagedBy(label)
		})
	}
	return s
}

// ofOne reports whether the value is of one thing of its kind, by the labels that
// names knows it by. A host, a process or a pod has one processor time and one memory
// to run out of, so the average over a host's processors is the host's. It has several
// disks, pools and devices, of which one may be full, so those need a name of their
// own. So do a pod's containers, of which each has its own limits, and the engines of
// a model server.
func (c combined) ofOne(kind string, names func(label string) bool) bool {
	if c.single {
		return true
	}
	if names == nil {
		return false
	}
	if kind == signatures.KindQueueDepth {
		for label, of := range rca.PlaceDimensions {
			if of == rca.InfraQueue && names(label) {
				return true
			}
		}
	}
	place := c.place || slices.ContainsFunc(onePlaceEntities, names)
	for label, of := range rca.PlaceDimensions {
		place = place || (of == rca.InfraPod || of == rca.InfraHost || of == rca.InfraNode) && names(label)
	}
	if !place {
		return false
	}
	switch {
	case kind == signatures.KindCPUThrottle || c.ofContainers && (kind == signatures.KindCPU || kind == signatures.KindMemory):
		return slices.ContainsFunc(containerLabels, names)
	case kind == signatures.KindKVCache:
		return slices.ContainsFunc(engineLabels, names)
	}
	return !severalInOnePlace[kind] || slices.ContainsFunc(thingLabels, names)
}

// containerLabels name one container of a pod or a node, and engineLabels one
// engine of a model server.
var (
	containerLabels = []string{"container", "container_name", "container.name", "container_id", "container.id", "k8s.container.name", "name", "id", "dt.entity.container_group_instance"}
	engineLabels    = []string{"engine", "engine_id", "engine_index"}
)

// severalInOnePlace are the kinds a host, process or pod may have several of.
var severalInOnePlace = map[string]bool{
	signatures.KindDiskBusy: true, signatures.KindDiskQueue: true, signatures.KindPool: true, signatures.KindThreads: true, signatures.KindThreadQueue: true,
	signatures.KindGPUCompute: true, signatures.KindGPUThermal: true, signatures.KindQueueDepth: true, signatures.KindRateLimit: true, signatures.KindBreakerOpen: true,
}

// thingLabels name one disk, pool, device or breaker of a host, process or pod.
var thingLabels = []string{
	"device", "disk", "disk.device", "disk_name", "mountpoint", "dt.entity.disk",
	"pool", "pool_name", "pool.name", "db.client.connection.pool.name", "db.client.connections.pool.name", "db_client_connection_pool_name", "db_client_connections_pool_name", "datasource", "jvm.thread.pool.name",
	"name", "id", "gpu", "gpu_id", "uuid", "UUID", "minor_number", "index", "hw.id",
}

// onePlaceEntities are the Dynatrace entities that are one host, process or pod, or a
// cloud's instance.
var onePlaceEntities = []string{
	"dt.entity.ec2_instance", "dt.entity.relational_database_service", "dt.entity.azure_vm", "dt.entity.virtualmachine",
	"dt.entity.host", "dt.entity.process_group_instance", "dt.entity.container_group_instance", "dt.entity.kubernetes_node", "dt.entity.cloud_application_instance",
}

// window is how long before its time what a query returns may describe: the
// longest range it reads.
func (m *rcaMetricSemantics) window(point analysis.MetricPoint) time.Duration {
	m.queried(point)
	return m.read[sourceMetric{point.Source, point.Provider.QueryID}].base.Window
}

// queried is the entry of the Prometheus query behind a point. The metric the
// expression follows says more than the query's ID, which an edit keeps: a
// preset made to return what is free, not what is used, still has its ID. Where
// it follows none, as through a ratio, the shipped meaning holds only while the
// value moves with the shipped metric as it did: turned around, it worsens the
// other way, and when nothing says which way it moves only its name is read.
// The followed metric's name is returned too.
func (m *rcaMetricSemantics) queried(point analysis.MetricPoint) (metricsemantics.Entry, string, bool) {
	key := sourceMetric{point.Source, point.Provider.QueryID}
	query, frozen := m.queries[key]
	if !frozen {
		return metricsemantics.Entry{}, "", false
	}
	expression, seen := m.read[key]
	if !seen {
		expression.base, expression.follows, expression.names = prometheus.ExpressionMetrics(query)
		if !expression.follows {
			expression.whole, _ = prometheus.LeadingMetric(query, expression.names)
		}
		if entry, ok := metricsemantics.Lookup(metricsemantics.PrometheusQuery, query.ID); ok {
			expression.lead, expression.direction = prometheus.LeadingMetric(query, entry.Metrics)
		}
		m.read[key] = expression
	}
	shipped, isShipped := metricsemantics.Query(query.ID, expression.names)
	if expression.follows {
		if entry, ok := metricsemantics.Metric(metricsemantics.PrometheusMetric, expression.base.Name, selectedPart(expression.base, point.Dimensions)); ok {
			if isShipped && entry.Kind == shipped.Kind && entry.Polarity == shipped.Polarity {
				if !keepsShare(shipped, entry, expression.base) {
					shipped.Bound = nil
				}
				return shipped, expression.base.Name, true
			}
			entry = boundThrough(entry, expression.base.Scale, expression.base.Reshaped)
			// The frozen expression gives the value's scale, and nothing its
			// unit but what the query calls it.
			entry.Unit = point.Unit
			return entry, expression.base.Name, true
		}
	}
	if !isShipped || shipped.Kind == "" {
		return shipped, expression.base.Name, isShipped
	}
	if expression.direction == 0 {
		return metricsemantics.Entry{}, expression.lead.Name, false
	}
	if expression.lead.Summed && shipped.Bound != nil && *shipped.Bound != 0 {
		shipped.Bound = nil
	}
	turned := (expression.direction < 0) != shipped.Inverse
	if entry, ok := metricsemantics.Metric(metricsemantics.PrometheusMetric, expression.lead.Name, selectedPart(expression.lead, point.Dimensions)); ok && entry.Kind == shipped.Kind {
		turned = (expression.direction < 0) == (entry.Polarity == shipped.Polarity)
	}
	if turned {
		shipped = shipped.Flipped()
		shipped.Unit = point.Unit
	}
	return shipped, expression.base.Name, true
}

// keepsShare reports whether an expression that follows a shipped query's metric
// still gives the share the query's limit is of: on the scale it was shipped
// with, and of one thing, for several added up have no limit.
func keepsShare(shipped, metric metricsemantics.Entry, base prometheus.BaseMetric) bool {
	if shipped.Bound == nil || *shipped.Bound == 0 {
		return true
	}
	// A metric without a limit of its own, as time in use is, is a share of one
	// as a rate.
	scale := *shipped.Bound
	if metric.Bound != nil {
		scale /= *metric.Bound
	}
	return !base.Summed && !base.Increased && math.Abs(base.Scale-scale) <= 1e-9*scale
}

// selectedPart reads which part of a metric a series is from its query's
// matchers and its own labels.
func selectedPart(base prometheus.BaseMetric, dimensions map[string]string) metricsemantics.Part {
	labels := metricsemantics.Labels(dimensions)
	return func(label, value string) (bool, bool) {
		only, never := labels(label, value)
		return only || base.Only(label, value), never || base.Never(label, value)
	}
}

// imported is what an imported dataset's series measures, and its role. A
// dataset keeps the name and labels its metric had where it was exported.
func (m *rcaMetricSemantics) imported(source, metric, unit string, dimensions map[string]string) (signatures.Semantics, string) {
	key := sourceMetric{source, metric}
	semantics, role, over, declared := importedDeclares(metric, unit, dimensions)
	if decision, as, ok := m.decided(key, unit, semantics, over); ok {
		return decision, as
	}
	if !declared {
		return m.named(key, partWords(metric, dimensions))
	}
	return over.of(semantics), role
}

// importedRole is the role imported gives a series, for one that is not read:
// it notes nothing of how the metric was read.
func (m *rcaMetricSemantics) importedRole(source, metric string, dimensions map[string]string) string {
	if decision, ok := m.decision(sourceMetric{source, metric}); ok {
		return seriesRole(metricsemantics.RoleOf(decision.Kind))
	}
	_, role, _, _ := importedDeclares(metric, "", dimensions)
	return role
}

// cloudNamed reports whether a metric's name is a cloud's own. Two of Azure's are
// what others call theirs too, which may count each processor as 100%.
func cloudNamed(metric string) bool { return metric != "cpu_percent" && metric != "memory_percent" }

// importedDeclares is what an imported metric is declared to be, when it is, and
// how its value combines several.
func importedDeclares(metric, unit string, dimensions map[string]string) (semantics signatures.Semantics, role string, over combined, declared bool) {
	for _, namespace := range []string{metricsemantics.Canonical, metricsemantics.PrometheusMetric, metricsemantics.OTelMetric, metricsemantics.DynatraceSelector, metricsemantics.CloudWatch, metricsemantics.AzureMonitor} {
		if entry, ok := metricsemantics.Metric(namespace, metric, metricsemantics.Labels(dimensions)); ok {
			cloud := namespace == metricsemantics.CloudWatch || namespace == metricsemantics.AzureMonitor
			if cloud && !cloudNamed(metric) {
				continue
			}
			if cloud || namespace == metricsemantics.DynatraceSelector {
				over = importedCombines(metric, dimensions)
			}
			semantics, role = typedSemantics(boundThrough(entry, 1, over.summed), unit)
			if cloud && unit == "" {
				// Its name alone does not say that a cloud measured it, nor so
				// that it is in the cloud's unit.
				semantics.Bound = signatures.Bound{}
			}
			return semantics, role, over, true
		}
	}
	// A metric that is not listed is a cloud's when it is labelled as one's is.
	if dimensions["period_seconds"] != "" && dimensions["statistic"] != "" {
		over = importedCombines(metric, dimensions)
	}
	return signatures.Semantics{}, "", over, false
}

// importedCombines is how the value of an imported series of a cloud's or
// Dynatrace's metric combines several instances, unless a label names the one it
// is of. A Dynatrace entity may be a group of hosts, or a host with several disks, so
// it is read as a monitored series' is.
func importedCombines(metric string, dimensions map[string]string) combined {
	over := byStatistic(dimensions["statistic"], dimensions)
	over.ofContainers = ofEachContainer(metric)
	over.names = func(label string) bool { return strings.HasPrefix(label, "dt.entity.") && dimensions[label] != "" }
	for label, value := range dimensions {
		over.single = over.single || value != "" && slices.Contains(collectoragent.CloudInstanceDimensions, label)
	}
	return over
}

// partWords are the words of a metric's name and of the state its series is
// of: idle, free, used.
func partWords(metric string, dimensions map[string]string) string {
	return strings.Join([]string{metric, dimensions["state"], dimensions["mode"]}, " ")
}

// limitations say which metrics were read by name alone, which more than one
// decision named and which decisions found nothing to be about.
func (m *rcaMetricSemantics) limitations() []rca.Limitation {
	var out []rca.Limitation
	if len(m.keywords) > 0 {
		out = append(out, rca.Limitation{Code: limitationMetricSemanticsKeywordOnly, Detail: fmt.Sprintf("what %d metrics measure was read from their names alone: %s; an rca_metric_kind decision settles it",
			len(m.keywords), listSourceMetrics(m.keywords, func(kind string) string { return " (" + kind + ")" }))})
	}
	if len(m.conflicts) > 0 {
		out = append(out, rca.Limitation{Code: limitationMetricSemanticsOverrideConflict, Detail: fmt.Sprintf("more than one rca_metric_kind decision names each of %d metrics, and the one with the lowest ID applied: %s",
			len(m.conflicts), listSourceMetrics(m.conflicts, func(bool) string { return "" }))})
	}
	if len(m.otherUnits) > 0 {
		out = append(out, rca.Limitation{Code: limitationMetricSemanticsBoundUnit, Detail: fmt.Sprintf("the limit that an rca_metric_kind decision gives %d metrics was not used, for it is in another unit than the metric: %s; give it in the metric's unit",
			len(m.otherUnits), listSourceMetrics(m.otherUnits, func(units string) string { return units }))})
	}
	ways := map[sourceMetric]bool{}
	for key := range m.met {
		if m.overrides[key].polarityUnused() {
			ways[key] = true
		}
	}
	if len(ways) > 0 {
		out = append(out, rca.Limitation{Code: limitationMetricSemanticsPolarityUnused, Detail: fmt.Sprintf("the way of getting worse that an rca_metric_kind decision gives %d counts of replicas was not applied, for fewer and more of them are each read as a cause of their own: %s",
			len(ways), listSourceMetrics(ways, func(bool) string { return "" }))})
	}
	unmatched := map[sourceMetric]string{}
	for key := range m.overrides {
		query, isQuery := m.queries[key]
		switch {
		case m.met[key]:
		case isQuery && query.Name != key.metric:
			unmatched[key] = " (the ID of a query whose metric is " + printableSource(query.Name) + ")"
		case !m.sources[key.source]:
			unmatched[key] = " (nothing of this source was read)"
		default:
			unmatched[key] = ""
		}
	}
	if len(unmatched) > 0 {
		out = append(out, rca.Limitation{Code: limitationMetricSemanticsUnmatched, Detail: "no series of this run is of the metrics these decisions name: " + listSourceMetrics(unmatched, func(note string) string { return note }) +
			"; a decision is found by the source and the metric name that the run recorded"})
	}
	return out
}

func listSourceMetrics[V any](metrics map[sourceMetric]V, note func(V) string) string {
	keys := slices.SortedFunc(maps.Keys(metrics), func(a, b sourceMetric) int {
		return cmp.Or(cmp.Compare(a.source, b.source), cmp.Compare(a.metric, b.metric))
	})
	named := make([]string, 0, maxRCAListedSources+1)
	for _, key := range keys[:min(len(keys), maxRCAListedSources)] {
		named = append(named, printableSource(key.source)+"/"+printableSource(key.metric)+note(metrics[key]))
	}
	if more := len(keys) - maxRCAListedSources; more > 0 {
		named = append(named, fmt.Sprintf("%d more", more))
	}
	return strings.Join(named, ", ")
}

// typedSemantics is an entry as a series in unit carries it: its bound only
// where the two agree on the unit.
func typedSemantics(entry metricsemantics.Entry, unit string) (signatures.Semantics, string) {
	out := entry.Semantics()
	if !sameUnit(entry.Unit, unit) {
		out.Bound = signatures.Bound{}
	}
	out.Unit = cmp.Or(unit, entry.Unit)
	return out, seriesRole(entry.Role)
}

// boundThrough is an entry whose metric was multiplied by scale and, when
// reshaped, rated or summed: only a bound of zero survives that, and no limit
// another metric measures.
func boundThrough(entry metricsemantics.Entry, scale float64, reshaped bool) metricsemantics.Entry {
	if reshaped || scale != 1 {
		entry = entry.Derived()
	}
	if entry.Bound == nil {
		return entry
	}
	bound := *entry.Bound * scale
	entry.Bound = &bound
	if reshaped && bound != 0 {
		entry.Bound = nil
	}
	return entry
}

// seriesRole is a series' Role for an entry's: a cause takes the default.
func seriesRole(role string) string {
	if role == metricsemantics.RoleCause {
		return ""
	}
	return role
}

// sameUnit reports whether a value reads the same in two units, taking an
// unnamed one to be the other.
func sameUnit(a, b string) bool {
	if a == "" || b == "" || a == b {
		return true
	}
	aUnit, aScale, aErr := analysis.NormalizeUnit(a)
	bUnit, bScale, bErr := analysis.NormalizeUnit(b)
	return aErr == nil && bErr == nil && aUnit == bUnit && aScale == bScale
}
