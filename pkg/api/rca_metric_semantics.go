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

	"github.com/jasonczech/apexload/pkg/analysis"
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
	// Polarity is higher_is_worse or lower_is_worse; omitted, the kind's own.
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
	case m.Bound != nil && (math.IsNaN(*m.Bound) || math.IsInf(*m.Bound, 0) || *m.Bound < 0):
		return errors.New("bound must be a number of at least 0")
	case m.Unit != "" && !plainText(m.Unit, maxRCAMetricKindUnitBytes):
		return fmt.Errorf("unit must be at most %d bytes", maxRCAMetricKindUnitBytes)
	}
	return nil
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
	out := signatures.Semantics{Kind: kind.Name, Polarity: cmp.Or(m.Polarity, kind.Polarity), Unit: cmp.Or(unit, m.Unit), Source: signatures.SourceOverride}
	if out.Kind == metricsemantics.KindNone {
		out.Kind = ""
	}
	if m.Bound != nil && sameUnit(m.Unit, unit) {
		out.Bound = signatures.Bound{Value: *m.Bound, Source: signatures.BoundOperator}
	}
	return out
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
}

type readExpression struct {
	base    prometheus.BaseMetric
	follows bool
	names   []string
}

// newRCAMetricSemantics reads the queries a run froze and a project's
// decisions, which are in ID order: the first about a metric applies.
func newRCAMetricSemantics(manifest *RunArchiveManifest, decisions []rcaMetricKind) *rcaMetricSemantics {
	m := &rcaMetricSemantics{queries: map[sourceMetric]prometheus.Query{}, read: map[sourceMetric]readExpression{}, overrides: map[sourceMetric]rcaMetricKind{},
		repeated: map[sourceMetric]bool{}, conflicts: map[sourceMetric]bool{}, keywords: map[sourceMetric]string{}}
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

// decided is the operator's decision about a metric.
func (m *rcaMetricSemantics) decided(key sourceMetric, unit string) (signatures.Semantics, string, bool) {
	decision, ok := m.overrides[key]
	if !ok {
		return signatures.Semantics{}, "", false
	}
	if m.repeated[key] {
		m.conflicts[key] = true
	}
	return decision.semantics(unit), seriesRole(metricsemantics.RoleOf(decision.Kind)), true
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
	if semantics, role, ok := m.decided(key, point.Unit); ok {
		return semantics, role
	}
	// The keywords also read the metric a query or selector follows: its own
	// name may say nothing.
	words := point.MetricName + " " + point.Provider.MetricID
	entry, follows, ok := m.queried(point)
	if ok {
		return typedSemantics(entry, point.Unit)
	}
	words += " " + follows
	for _, selector := range []string{point.Provider.CatalogPath, point.Provider.MetricID} {
		name, own, ok := dynatrace.BaseMetric(selector)
		if !ok {
			continue
		}
		if entry, ok := metricsemantics.Lookup(metricsemantics.DynatraceSelector, name); ok {
			return typedSemantics(boundThrough(entry, 1, !own || point.Provider.Statistic == "sum"), point.Unit)
		}
		words += " " + name
	}
	if entry, ok := metricsemantics.Lookup(metricsemantics.Canonical, point.MetricName); ok {
		return typedSemantics(entry, point.Unit)
	}
	return m.named(key, words)
}

// queried is the entry of the Prometheus query behind a point. The metric the
// expression follows says more than the query's ID, which an edit keeps: a
// preset made to return what is free, not what is used, still has its ID. The
// followed metric's name is returned too.
func (m *rcaMetricSemantics) queried(point analysis.MetricPoint) (metricsemantics.Entry, string, bool) {
	key := sourceMetric{point.Source, point.Provider.QueryID}
	query, frozen := m.queries[key]
	if !frozen {
		return metricsemantics.Entry{}, "", false
	}
	expression, seen := m.read[key]
	if !seen {
		expression.base, expression.follows, expression.names = prometheus.ExpressionMetrics(query)
		m.read[key] = expression
	}
	shipped, isShipped := metricsemantics.Query(query.ID, expression.names)
	if expression.follows {
		only := func(label, value string) bool {
			return expression.base.Only(label, value) || point.Dimensions[label] == value
		}
		if entry, ok := metricsemantics.Metric(metricsemantics.PrometheusMetric, expression.base.Name, only); ok && (!isShipped || entry.Kind != shipped.Kind || entry.Polarity != shipped.Polarity) {
			entry = boundThrough(entry, expression.base.Scale, expression.base.Reshaped)
			// The frozen expression gives the value's scale, and nothing its
			// unit but what the query calls it.
			entry.Unit = point.Unit
			return entry, expression.base.Name, true
		}
	}
	return shipped, expression.base.Name, isShipped
}

// imported is what an imported dataset's series measures, and its role. A
// dataset keeps the name its metric had where it was exported.
func (m *rcaMetricSemantics) imported(source, metric, unit string) (signatures.Semantics, string) {
	key := sourceMetric{source, metric}
	if semantics, role, ok := m.decided(key, unit); ok {
		return semantics, role
	}
	for _, namespace := range []string{metricsemantics.Canonical, metricsemantics.PrometheusMetric, metricsemantics.DynatraceSelector, metricsemantics.CloudWatch, metricsemantics.AzureMonitor} {
		if entry, ok := metricsemantics.Lookup(namespace, metric); ok {
			return typedSemantics(entry, unit)
		}
	}
	return m.named(key, metric)
}

// limitations say which metrics were read by name alone and which more than
// one decision named.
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
// reshaped, rated or summed: only a bound of zero survives that.
func boundThrough(entry metricsemantics.Entry, scale float64, reshaped bool) metricsemantics.Entry {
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
