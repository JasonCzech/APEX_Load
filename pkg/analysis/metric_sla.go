package analysis

import (
	"errors"
	"fmt"
	"math"
	"regexp"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

// Metric SLAs are pass/fail limits on metrics other than transaction response
// time: route latency probes measured by the controller and series reported by
// attached monitors (governed providers and collector packs). They are judged
// when a run ends; they never alert and never stop a run.

const (
	MetricSLAFamilyNetworkLatency = "network_latency"
	MetricSLAFamilyMonitor        = "monitor"

	MetricSLAStatisticAvg = "avg"
	MetricSLAStatisticMin = "min"
	MetricSLAStatisticMax = "max"

	MetricSLASeverityFail    = "fail"
	MetricSLASeverityWarning = "warning"

	MetricSLAProvenanceSystemDefault    = "system_default"
	MetricSLAProvenanceScenarioOverride = "scenario_override"
	MetricSLAProvenanceScenario         = "scenario"

	MetricSLAStatusPass          = "pass"
	MetricSLAStatusFail          = "fail"
	MetricSLAStatusWarning       = "warning"
	MetricSLAStatusNotEvaluated  = "not_evaluated"
	MetricSLAStatusNotApplicable = "not_applicable"
)

// Limits shared by the API, the evaluator and the dashboard.
const (
	MaxMetricSLADefaults           = 64
	MaxMetricSLAOverrides          = 64
	MaxMetricSLAAdditional         = 64
	MaxResolvedMetricSLAs          = 128
	MaxMetricSLASeriesPerSLA       = 256
	MaxMetricSLASeriesPerRun       = 2000
	MaxMetricSLAReportedSeries     = 20
	DefaultMetricSLAMinCoveragePct = 95.0

	// MaxMetricSLAOffsetSeconds bounds window offsets (7 days) so offset
	// arithmetic can never overflow a time.Duration.
	MaxMetricSLAOffsetSeconds = 7 * 24 * 60 * 60

	maxMetricSLAIDBytes     = 64
	maxMetricSLANameBytes   = 128
	maxMetricSLAMetricBytes = 256
	maxMetricSLAUnitBytes   = 64
)

var metricSLAIDPattern = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// MetricSLA is the authoring shape of one metric SLA, used both for system
// defaults and for SLAs a scenario adds itself.
type MetricSLA struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name,omitempty"`
	Family             string            `json:"family"`
	Metric             string            `json:"metric"`
	Unit               string            `json:"unit"`
	SourceID           string            `json:"source_id,omitempty"`
	Pack               string            `json:"pack,omitempty"`
	Dimensions         map[string]string `json:"dimensions,omitempty"`
	Statistic          string            `json:"statistic"`
	Comparator         string            `json:"comparator"`
	Threshold          float64           `json:"threshold"`
	Severity           string            `json:"severity"`
	MinCoveragePct     float64           `json:"min_coverage_pct,omitempty"`
	StartOffsetSeconds int               `json:"start_offset_seconds,omitempty"`
	EndOffsetSeconds   *int              `json:"end_offset_seconds,omitempty"`
	// Enabled must be sent explicitly: an omitted key decodes as false and
	// the SLA is not applied. apexctl rejects files that omit it.
	Enabled bool `json:"enabled"`
}

// MetricSLAOverride changes one system default for a scenario. Absent fields
// inherit the default; Disabled removes it from the scenario's runs.
type MetricSLAOverride struct {
	Disabled   *bool    `json:"disabled,omitempty"`
	Threshold  *float64 `json:"threshold,omitempty"`
	Comparator *string  `json:"comparator,omitempty"`
	Severity   *string  `json:"severity,omitempty"`
}

// MetricSLAConfig is a scenario's (or a test's) metric SLA layer.
type MetricSLAConfig struct {
	Overrides  map[string]MetricSLAOverride `json:"overrides,omitempty"`
	Additional []MetricSLA                  `json:"additional,omitempty"`
}

// ResolvedMetricSLA is one SLA in force for a run, with where it came from.
type ResolvedMetricSLA struct {
	MetricSLA
	Provenance       string   `json:"provenance"`
	OverriddenFields []string `json:"overridden_fields,omitempty"`
}

// MetricSLASeriesResult is the judgement of one series (one probe target, one
// host, one provider series) against an SLA.
type MetricSLASeriesResult struct {
	SourceID    string            `json:"source_id,omitempty"`
	SourceName  string            `json:"source_name,omitempty"`
	Pack        string            `json:"pack,omitempty"`
	Dimensions  map[string]string `json:"dimensions,omitempty"`
	Status      string            `json:"status"`
	Observed    *float64          `json:"observed,omitempty"`
	CoveragePct float64           `json:"coverage_pct"`
	// Samples is the number of values judged: individual samples for a
	// sample series (route latency, collector packs) and eligible provider
	// buckets for a provider series.
	Samples int    `json:"samples"`
	Message string `json:"message,omitempty"`
}

// MetricSLAResult is the judgement of one SLA over every series it matched.
type MetricSLAResult struct {
	SLA                ResolvedMetricSLA       `json:"sla"`
	Status             string                  `json:"status"`
	Observed           *float64                `json:"observed,omitempty"`
	Unit               string                  `json:"unit"`
	SeriesEvaluated    int                     `json:"series_evaluated"`
	SeriesBreached     int                     `json:"series_breached"`
	SeriesNotEvaluated int                     `json:"series_not_evaluated"`
	Series             []MetricSLASeriesResult `json:"series,omitempty"`
	SeriesTruncated    bool                    `json:"series_truncated,omitempty"`
	CoveragePct        float64                 `json:"coverage_pct"`
	Message            string                  `json:"message"`
	Legacy             bool                    `json:"legacy,omitempty"`
	// LegacyKey identifies a projected provider-pinned rule across runs (its
	// id is positional): the series it judges, then "#N" for the Nth rule on
	// the same series in the run.
	LegacyKey string `json:"legacy_key,omitempty"`
}

// MetricSLACatalogEntry describes one metric an SLA can name.
type MetricSLACatalogEntry struct {
	Metric      string `json:"metric"`
	Unit        string `json:"unit"`
	DisplayName string `json:"display_name"`
}

// RouteLatencyMetrics are the metrics the controller's route latency probe
// yields per target. probe_success_pct is derived per probe (100 or 0), so its
// average is the exact success rate over the window.
var RouteLatencyMetrics = []MetricSLACatalogEntry{
	{Metric: "latency_ms", Unit: "ms", DisplayName: "Route latency"},
	{Metric: "probe_total_ms", Unit: "ms", DisplayName: "Route probe total time"},
	{Metric: "dns_ms", Unit: "ms", DisplayName: "Route DNS time"},
	{Metric: "connect_ms", Unit: "ms", DisplayName: "Route connect time"},
	{Metric: "tls_ms", Unit: "ms", DisplayName: "Route TLS time"},
	{Metric: "ttfb_ms", Unit: "ms", DisplayName: "Route time to first byte"},
	{Metric: "jitter_ms", Unit: "ms", DisplayName: "Route jitter"},
	{Metric: "probe_success_pct", Unit: "percent", DisplayName: "Route probe success rate"},
}

// RouteLatencyMetric returns the catalogue entry for a route latency metric.
func RouteLatencyMetric(metric string) (MetricSLACatalogEntry, bool) {
	for _, entry := range RouteLatencyMetrics {
		if entry.Metric == metric {
			return entry, true
		}
	}
	return MetricSLACatalogEntry{}, false
}

// metricSLALocalPacks are the collector packs that are not governed providers.
var metricSLALocalPacks = map[string]bool{
	"linux-hosts": true, "go-runtime": true, "ssh-linux": true, "jmx": true, "jdbc": true,
	"prometheus": true, "otel-metrics": true, "cloudwatch": true, "azure-monitor": true,
	"kafka-offsets": true, "servicebus-runtime": true, "solace-semp": true, "ibmmq-queues": true,
}

// KnownMetricSLAPack reports whether pack names a monitor pack an SLA can filter on.
func KnownMetricSLAPack(pack string) bool {
	if metricSLALocalPacks[pack] {
		return true
	}
	_, governed := monitorprovider.Lookup(pack)
	return governed
}

// MetricSLAScope says where an SLA is authored; system defaults cannot pin a
// project-scoped monitor source.
type MetricSLAScope int

const (
	MetricSLAScopeSystemDefault MetricSLAScope = iota
	MetricSLAScopeScenario
)

// Validate checks one SLA's shape. It does not check list-level rules.
func (s MetricSLA) Validate(scope MetricSLAScope) error {
	if !metricSLAIDPattern.MatchString(s.ID) {
		return errors.New("id must be 1-64 characters of a-z, 0-9, '_' or '-'")
	}
	if len(s.Name) > maxMetricSLANameBytes {
		return fmt.Errorf("name must be at most %d bytes", maxMetricSLANameBytes)
	}
	if s.Metric == "" || len(s.Metric) > maxMetricSLAMetricBytes {
		return fmt.Errorf("metric must be 1-%d bytes", maxMetricSLAMetricBytes)
	}
	if len(s.Unit) > maxMetricSLAUnitBytes {
		return fmt.Errorf("unit must be at most %d bytes", maxMetricSLAUnitBytes)
	}
	switch s.Family {
	case MetricSLAFamilyNetworkLatency:
		entry, ok := RouteLatencyMetric(s.Metric)
		if !ok {
			return fmt.Errorf("metric %q is not a route latency metric", s.Metric)
		}
		if s.Unit != entry.Unit {
			return fmt.Errorf("route latency metric %q is measured in %s", s.Metric, entry.Unit)
		}
		if s.SourceID != "" || s.Pack != "" {
			return errors.New("route latency SLAs cannot name a monitor source or pack")
		}
	case MetricSLAFamilyMonitor:
		if s.Pack != "" && !KnownMetricSLAPack(s.Pack) {
			return fmt.Errorf("unknown monitor pack %q", s.Pack)
		}
		if len(s.SourceID) > 256 {
			return errors.New("source_id must be at most 256 bytes")
		}
	default:
		return errors.New("family must be network_latency or monitor")
	}
	if scope == MetricSLAScopeSystemDefault && s.SourceID != "" {
		return errors.New("system defaults cannot pin a monitor source")
	}
	if len(s.Dimensions) > maxDimensions {
		return fmt.Errorf("at most %d dimensions", maxDimensions)
	}
	for k, v := range s.Dimensions {
		if k == "" || len(k) > maxDimensionBytes || len(v) > maxDimensionBytes {
			return errors.New("dimension keys must be 1-128 bytes and values at most 128 bytes")
		}
	}
	switch s.Statistic {
	case MetricSLAStatisticAvg, MetricSLAStatisticMin, MetricSLAStatisticMax:
	default:
		return errors.New("statistic must be avg, min or max")
	}
	if !validMetricSLAComparator(s.Comparator) {
		return errors.New("comparator must be lt, lte, gt, gte, eq or neq")
	}
	if !validMetricSLASeverity(s.Severity) {
		return errors.New("severity must be fail or warning")
	}
	if math.IsNaN(s.Threshold) || math.IsInf(s.Threshold, 0) {
		return errors.New("threshold must be a finite number")
	}
	if math.IsNaN(s.MinCoveragePct) || s.MinCoveragePct < 0 || s.MinCoveragePct > 100 {
		return errors.New("min_coverage_pct must be between 0 and 100")
	}
	if s.StartOffsetSeconds < 0 || s.EndOffsetSeconds != nil && *s.EndOffsetSeconds <= s.StartOffsetSeconds {
		return errors.New("end_offset_seconds must be after start_offset_seconds, which must not be negative")
	}
	if s.StartOffsetSeconds > MaxMetricSLAOffsetSeconds || s.EndOffsetSeconds != nil && *s.EndOffsetSeconds > MaxMetricSLAOffsetSeconds {
		return fmt.Errorf("offsets must be at most %d seconds", MaxMetricSLAOffsetSeconds)
	}
	return nil
}

func validMetricSLAComparator(comparator string) bool {
	switch comparator {
	case "lt", "lte", "gt", "gte", "eq", "neq":
		return true
	}
	return false
}

func validMetricSLASeverity(severity string) bool {
	return severity == MetricSLASeverityFail || severity == MetricSLASeverityWarning
}

// ValidateMetricSLADefaults checks a system default list.
func ValidateMetricSLADefaults(defaults []MetricSLA) error {
	if len(defaults) > MaxMetricSLADefaults {
		return fmt.Errorf("defaults: at most %d metric SLA defaults", MaxMetricSLADefaults)
	}
	seen := make(map[string]bool, len(defaults))
	for i, sla := range defaults {
		if err := sla.Validate(MetricSLAScopeSystemDefault); err != nil {
			return fmt.Errorf("defaults[%d]: %w", i, err)
		}
		if seen[sla.ID] {
			return fmt.Errorf("defaults[%d]: duplicate id %q", i, sla.ID)
		}
		seen[sla.ID] = true
	}
	return nil
}

// Validate checks a scenario layer's shape. Override ids that match no
// default are allowed: a deleted default must not break unrelated saves.
func (c *MetricSLAConfig) Validate() error {
	if c == nil {
		return nil
	}
	if len(c.Overrides) > MaxMetricSLAOverrides {
		return fmt.Errorf("at most %d metric SLA overrides", MaxMetricSLAOverrides)
	}
	for id, override := range c.Overrides {
		if !metricSLAIDPattern.MatchString(id) {
			return fmt.Errorf("overrides: invalid default id %q", id)
		}
		if override.Threshold != nil && (math.IsNaN(*override.Threshold) || math.IsInf(*override.Threshold, 0)) {
			return fmt.Errorf("overrides[%s]: threshold must be a finite number", id)
		}
		if override.Comparator != nil && !validMetricSLAComparator(*override.Comparator) {
			return fmt.Errorf("overrides[%s]: comparator must be lt, lte, gt, gte, eq or neq", id)
		}
		if override.Severity != nil && !validMetricSLASeverity(*override.Severity) {
			return fmt.Errorf("overrides[%s]: severity must be fail or warning", id)
		}
	}
	if len(c.Additional) > MaxMetricSLAAdditional {
		return fmt.Errorf("at most %d scenario metric SLAs", MaxMetricSLAAdditional)
	}
	seen := make(map[string]bool, len(c.Additional))
	for i, sla := range c.Additional {
		if err := sla.Validate(MetricSLAScopeScenario); err != nil {
			return fmt.Errorf("additional[%d]: %w", i, err)
		}
		if seen[sla.ID] {
			return fmt.Errorf("additional[%d]: duplicate id %q", i, sla.ID)
		}
		seen[sla.ID] = true
	}
	return nil
}

// ValidateAgainstDefaults rejects scenario SLAs whose id equals a system
// default id: overrides refer to defaults by id, and results are keyed by it.
// Ids already present in previous (the stored layer being replaced) are
// accepted: a default created after the scenario was saved must never block
// an unrelated save; ResolveMetricSLAs reports such SLAs as shadowed.
func (c *MetricSLAConfig) ValidateAgainstDefaults(defaults []MetricSLA, previous *MetricSLAConfig) error {
	if c == nil {
		return nil
	}
	known := make(map[string]bool, len(defaults))
	for _, def := range defaults {
		known[def.ID] = true
	}
	existing := map[string]bool{}
	if previous != nil {
		for _, sla := range previous.Additional {
			existing[sla.ID] = true
		}
	}
	for i, sla := range c.Additional {
		if known[sla.ID] && !existing[sla.ID] {
			return fmt.Errorf("additional[%d]: id %q is already used by a system default; choose another id or override the default instead", i, sla.ID)
		}
	}
	return nil
}

// CloneMetricSLA deep-copies an SLA.
func CloneMetricSLA(s MetricSLA) MetricSLA {
	out := s
	if s.Dimensions != nil {
		out.Dimensions = make(map[string]string, len(s.Dimensions))
		for k, v := range s.Dimensions {
			out.Dimensions[k] = v
		}
	}
	if s.EndOffsetSeconds != nil {
		end := *s.EndOffsetSeconds
		out.EndOffsetSeconds = &end
	}
	return out
}

// CloneMetricSLAs deep-copies a list, preserving nil versus empty.
func CloneMetricSLAs(list []MetricSLA) []MetricSLA {
	if list == nil {
		return nil
	}
	out := make([]MetricSLA, len(list))
	for i, s := range list {
		out[i] = CloneMetricSLA(s)
	}
	return out
}

// CloneMetricSLAConfig deep-copies a scenario layer.
func CloneMetricSLAConfig(c *MetricSLAConfig) *MetricSLAConfig {
	if c == nil {
		return nil
	}
	out := &MetricSLAConfig{Additional: CloneMetricSLAs(c.Additional)}
	if c.Overrides != nil {
		out.Overrides = make(map[string]MetricSLAOverride, len(c.Overrides))
		for id, o := range c.Overrides {
			copied := MetricSLAOverride{}
			if o.Disabled != nil {
				v := *o.Disabled
				copied.Disabled = &v
			}
			if o.Threshold != nil {
				v := *o.Threshold
				copied.Threshold = &v
			}
			if o.Comparator != nil {
				v := *o.Comparator
				copied.Comparator = &v
			}
			if o.Severity != nil {
				v := *o.Severity
				copied.Severity = &v
			}
			out.Overrides[id] = copied
		}
	}
	return out
}

// HasEnabledAdditional reports whether the layer adds an SLA of its own.
// Overrides alone do not count as acceptance criteria.
func (c *MetricSLAConfig) HasEnabledAdditional() bool {
	if c == nil {
		return false
	}
	for _, sla := range c.Additional {
		if sla.Enabled {
			return true
		}
	}
	return false
}

// CloneResolvedMetricSLAs deep-copies a resolved set.
func CloneResolvedMetricSLAs(list []ResolvedMetricSLA) []ResolvedMetricSLA {
	if list == nil {
		return nil
	}
	out := make([]ResolvedMetricSLA, len(list))
	for i, s := range list {
		out[i] = ResolvedMetricSLA{MetricSLA: CloneMetricSLA(s.MetricSLA), Provenance: s.Provenance}
		if s.OverriddenFields != nil {
			out[i].OverriddenFields = append([]string(nil), s.OverriddenFields...)
		}
	}
	return out
}
