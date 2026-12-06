package analysis

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

// MonitorRule is a terminal guardrail. It deliberately has no runtime stop flag.
type MonitorRule struct {
	QueryID             string            `json:"query_id,omitempty"`
	EvaluationMode      string            `json:"evaluation_mode,omitempty"`
	RequireFreshness    bool              `json:"require_freshness,omitempty"`
	SourceID            string            `json:"source_id"`
	Metric              string            `json:"metric"`
	Dimensions          map[string]string `json:"dimensions,omitempty"`
	Unit                string            `json:"unit"`
	Statistic           string            `json:"statistic"`
	Comparator          string            `json:"comparator"`
	Threshold           float64           `json:"threshold"`
	Severity            string            `json:"severity,omitempty"`
	MinCoveragePct      float64           `json:"min_coverage_pct,omitempty"`
	StartOffsetSeconds  int               `json:"start_offset_seconds,omitempty"`
	EndOffsetSeconds    *int              `json:"end_offset_seconds,omitempty"`
	Provider            string            `json:"provider,omitempty"`
	Backend             string            `json:"backend,omitempty"`
	MetricID            string            `json:"metric_id,omitempty"`
	EntityIDs           map[string]string `json:"entity_ids,omitempty"`
	SourceStatistic     string            `json:"source_statistic,omitempty"`
	ResolutionSeconds   int               `json:"resolution_seconds,omitempty"`
	EvaluationOperation string            `json:"evaluation_operation,omitempty"`
}
type MonitorRuleResult struct {
	Approximate     bool        `json:"approximate,omitempty"`
	Rule            MonitorRule `json:"rule"`
	Status          string      `json:"status"`
	Observed        *float64    `json:"observed,omitempty"`
	CoveragePct     float64     `json:"coverage_pct"`
	EligibleBuckets int         `json:"eligible_buckets"`
	Message         string      `json:"message"`
}

func (r MonitorRule) Validate() error {
	if len(r.QueryID) > 128 || r.EvaluationMode != "" && r.EvaluationMode != "series_points" && r.EvaluationMode != "exact_window" {
		return errors.New("invalid monitoring evaluation mode")
	}
	if r.Provider != "" && !monitorprovider.KnownProviderName(r.Provider) || len(r.Backend) > 64 || len(r.MetricID) > 256 || len(r.SourceStatistic) > 64 || r.ResolutionSeconds < 0 || r.ResolutionSeconds > 86400 || len(r.EntityIDs) > 16 {
		return errors.New("invalid provider monitoring series selection")
	}
	for k, v := range r.EntityIDs {
		if k == "" || len(k) > 128 || len(v) > 128 {
			return errors.New("invalid monitoring rule entity identity")
		}
	}
	if r.SourceID == "" || r.Metric == "" || r.Unit == "" || len(r.SourceID) > 256 || len(r.Metric) > 256 || len(r.Unit) > 64 || math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0) || math.IsNaN(r.MinCoveragePct) || r.MinCoveragePct < 0 || r.MinCoveragePct > 100 || len(r.Dimensions) > 16 || r.StartOffsetSeconds < 0 || r.EndOffsetSeconds != nil && *r.EndOffsetSeconds <= r.StartOffsetSeconds {
		return errors.New("invalid monitoring rule identity, threshold or window")
	}
	for k, v := range r.Dimensions {
		if k == "" || len(k) > 128 || len(v) > 128 {
			return errors.New("invalid monitoring rule dimensions")
		}
	}
	op := r.operation()
	switch op {
	case "avg", "min", "max", "sum":
	case "value":
		if r.Provider != "" && r.Provider != monitorprovider.ProviderElasticsearch && r.Provider != monitorprovider.ProviderOpenSearch {
			return errors.New("value requires an Elastic exact-window metric")
		}
	case "time_average", "weighted_average":
	default:
		return errors.New("unsupported monitor statistic")
	}
	switch r.Comparator {
	case "lt", "lte", "gt", "gte", "eq", "neq":
	default:
		return errors.New("unsupported monitor comparator")
	}
	if r.Severity != "" && r.Severity != "fail" && r.Severity != "warning" {
		return errors.New("unsupported monitoring rule severity")
	}
	return nil
}

// Operation is the operation the rule is evaluated with: the explicit
// evaluation operation when set, otherwise its statistic.
func (r MonitorRule) Operation() string { return r.operation() }

// MonitorRuleSeriesKey identifies what a rule judges, independent of its
// limit: source, provider series selection, metric, unit, operation and
// filters. Two rules on the same series with different operations differ.
func MonitorRuleSeriesKey(r MonitorRule) string {
	sortedPairs := func(m map[string]string) []string {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]string, 0, len(keys)*2)
		for _, k := range keys {
			out = append(out, k, m[k])
		}
		return out
	}
	parts := []string{r.SourceID, r.Provider, r.Backend, r.QueryID, r.EvaluationMode, r.MetricID, r.Metric, r.Unit, r.operation(), r.SourceStatistic, strconv.Itoa(r.ResolutionSeconds)}
	parts = append(parts, "dims")
	parts = append(parts, sortedPairs(r.Dimensions)...)
	parts = append(parts, "entities")
	parts = append(parts, sortedPairs(r.EntityIDs)...)
	encoded, _ := json.Marshal(parts)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:12])
}

func (r MonitorRule) operation() string {
	if r.EvaluationOperation != "" {
		return r.EvaluationOperation
	}
	return r.Statistic
}
func EvaluateMonitorRule(rule MonitorRule, points []MetricPoint, start, end time.Time) MonitorRuleResult {
	for _, p := range points {
		if p.Source == rule.SourceID && p.Provider != nil && p.Provider.Name == monitorprovider.ProviderPrometheus && (rule.Provider == "" || rule.Provider == monitorprovider.ProviderPrometheus) {
			return evaluatePrometheusRule(rule, points, start, end)
		}
	}
	result := MonitorRuleResult{Rule: rule, Status: "not_evaluated", Message: "insufficient settled monitoring evidence"}
	if rule.Validate() != nil {
		return result
	}
	from := start.Add(time.Duration(rule.StartOffsetSeconds) * time.Second)
	until := end
	if rule.EndOffsetSeconds != nil {
		until = start.Add(time.Duration(*rule.EndOffsetSeconds) * time.Second)
		if until.After(end) {
			until = end
		}
	}
	if !until.After(from) {
		return result
	}
	queryFrom := from.Truncate(time.Second)
	if queryFrom.Before(from) {
		queryFrom = queryFrom.Add(time.Second)
	}
	queryUntil := until.Truncate(time.Second)
	var eligible []MetricPoint
	for _, p := range points {
		if p.Source != rule.SourceID || p.MetricName != rule.Metric || p.Unit != rule.Unit || p.Value == nil || p.Quality != QualityValid || p.Provider == nil || p.Provider.Synthetic || !p.Provider.Settled || (rule.operation() != "value" && !p.Provider.AggregationEligible) || p.Provider.BucketStart.Before(from) || p.Provider.BucketEnd.After(until) || p.Validate() != nil {
			continue
		}
		meta := p.Provider
		if rule.operation() == "value" {
			if !isElasticProvider(meta) || !meta.QueryWindow {
				continue
			}
		} else if meta.Statistic == "p95" || meta.Statistic == "p99" || isElasticProvider(meta) && (meta.Statistic == "p50" || meta.Statistic == "p90" || meta.Approximate) {
			continue
		}
		if isElasticProvider(meta) && rule.QueryID != "" && meta.QueryID != rule.QueryID || rule.Provider != "" && meta.Name != rule.Provider || rule.Backend != "" && meta.Backend != rule.Backend || rule.MetricID != "" && meta.MetricID != rule.MetricID || rule.SourceStatistic != "" && meta.Statistic != rule.SourceStatistic || rule.ResolutionSeconds > 0 && meta.ResolutionSeconds != rule.ResolutionSeconds || len(rule.EntityIDs) > 0 && !maps.Equal(rule.EntityIDs, meta.EntityIDs) {
			continue
		}
		if len(rule.Dimensions) > 0 && !maps.Equal(rule.Dimensions, p.Dimensions) {
			continue
		}
		// Unbucketed Analytics aggregates describe their entire query window.
		// Earlier overlapping live queries cannot be combined or substituted
		// for the terminal evaluation window.
		exactFrom, exactUntil := queryFrom, queryUntil
		if isElasticProvider(p.Provider) {
			exactFrom, exactUntil = from, until
		}
		if p.Provider.QueryWindow && (!p.Provider.BucketStart.Equal(exactFrom) || !p.Provider.BucketEnd.Equal(exactUntil)) {
			continue
		}
		eligible = append(eligible, p)
	}
	if len(eligible) == 0 {
		return result
	}
	if rule.operation() == "value" {
		exactFrom, exactUntil := queryFrom, queryUntil
		if len(eligible) == 1 && isElasticProvider(eligible[0].Provider) {
			exactFrom, exactUntil = from, until
		}
		if len(eligible) != 1 || !eligible[0].Provider.QueryWindow || !eligible[0].Provider.BucketStart.Equal(exactFrom) || !eligible[0].Provider.BucketEnd.Equal(exactUntil) {
			result.Message = "value requires one exact terminal query-window measurement"
			return result
		}
		result.Approximate = eligible[0].Provider.Approximate
		result.Observed = eligible[0].Value
		result.CoveragePct = 100
		result.EligibleBuckets = 1
		result.Status = "pass"
		result.Message = "monitoring criterion met"
		v := *result.Observed
		pass := rule.Comparator == "lt" && v < rule.Threshold || rule.Comparator == "lte" && v <= rule.Threshold || rule.Comparator == "gt" && v > rule.Threshold || rule.Comparator == "gte" && v >= rule.Threshold || rule.Comparator == "eq" && v == rule.Threshold || rule.Comparator == "neq" && v != rule.Threshold
		if !pass {
			result.Status = "fail"
			if rule.Severity == "warning" {
				result.Status = "warning"
			}
			result.Message = "monitoring criterion breached"
		}
		return result
	}
	sort.Slice(eligible, func(i, j int) bool { return eligible[i].TimestampUTC.Before(eligible[j].TimestampUTC) })
	identity := eligible[0]
	previousEnd := time.Time{}
	var covered, numerator, weight, sum float64
	min, max := math.Inf(1), math.Inf(-1)
	resolution := time.Duration(identity.Provider.ResolutionSeconds) * time.Second
	// Provider buckets need not begin on a UTC minute. Grail time series use
	// their returned timeframe as the bucket origin, so count expected full
	// buckets on that grid rather than silently dropping a boundary bucket.
	windowFrom := identity.Provider.BucketStart
	windowFrom = windowFrom.Add(-windowFrom.Sub(from).Truncate(resolution))
	windowEnd := windowFrom.Add(until.Sub(windowFrom).Truncate(resolution))
	if identity.Provider.QueryWindow {
		windowFrom, windowEnd = from, until
	}
	if !windowEnd.After(windowFrom) {
		return result
	}
	for _, p := range eligible {
		if !maps.Equal(identity.Dimensions, p.Dimensions) || !compatibleProvider(identity.Provider, p.Provider) {
			result.Message = "rule must identify one consistent source series"
			return result
		}
		if !identity.Provider.QueryWindow && p.Provider.BucketStart.Sub(windowFrom)%resolution != 0 {
			result.Message = "rule must identify one consistent bucket grid"
			return result
		}
		if !previousEnd.IsZero() && p.Provider.BucketStart.Before(previousEnd) {
			result.Message = "overlapping monitoring buckets"
			return result
		}
		previousEnd = p.Provider.BucketEnd
		value := *p.Value
		covered += p.Provider.BucketEnd.Sub(p.Provider.BucketStart).Seconds()
		min = math.Min(min, value)
		max = math.Max(max, value)
		if rule.operation() == "weighted_average" && p.Provider.Statistic != "average" {
			result.Message = "weighted average requires weighted source averages"
			return result
		}
		if rule.operation() == "time_average" && p.Provider.Statistic != "time_average" {
			result.Message = "time average requires declared gauge semantics"
			return result
		}
		if p.Provider.Statistic == "average" {
			if p.Provider.Count == nil || *p.Provider.Count <= 0 || p.Provider.Sum == nil {
				result.Message = "source average has no valid observation weights"
				return result
			}
			numerator += *p.Provider.Sum
			weight += *p.Provider.Count
		} else {
			seconds := p.Provider.BucketEnd.Sub(p.Provider.BucketStart).Seconds()
			numerator += value * seconds
			weight += seconds
		}
		sum += value
	}
	result.CoveragePct = math.Min(100, 100*covered/windowEnd.Sub(windowFrom).Seconds())
	result.EligibleBuckets = len(eligible)
	required := rule.MinCoveragePct
	if required == 0 {
		required = 95
	}
	if result.CoveragePct < required {
		return result
	}
	var observed float64
	switch rule.operation() {
	case "avg", "time_average", "weighted_average":
		observed = numerator / weight
	case "min":
		observed = min
	case "max":
		observed = max
	case "sum":
		if !providerIntervalSumEligible(identity.Provider) {
			result.Message = "sum requires an interval count or sum metric"
			return result
		}
		observed = sum
	}
	if math.IsNaN(observed) || math.IsInf(observed, 0) {
		return result
	}
	result.Observed = &observed
	pass := false
	switch rule.Comparator {
	case "lt":
		pass = observed < rule.Threshold
	case "lte":
		pass = observed <= rule.Threshold
	case "gt":
		pass = observed > rule.Threshold
	case "gte":
		pass = observed >= rule.Threshold
	case "eq":
		pass = observed == rule.Threshold
	case "neq":
		pass = observed != rule.Threshold
	}
	result.Status = "pass"
	result.Message = "monitoring criterion met"
	if !pass {
		result.Status = "fail"
		if rule.Severity == "warning" {
			result.Status = "warning"
		}
		result.Message = "monitoring criterion breached"
	}
	return result
}
