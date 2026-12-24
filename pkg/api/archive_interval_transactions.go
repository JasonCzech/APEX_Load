package api

import (
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/scrub"
)

const (
	maxIntervalSummaryTransactions     = 512
	intervalSummaryTransactionOverflow = "__other__"
)

type intervalTransactionAccumulator struct {
	count           int64
	errors          int64
	notTimed        int64 // in count, not in totalDurationMs
	totalDurationMs float64
	// sourceTPS is the additive successful transaction rate already normalized
	// by each contributing generator's own effective publication window.
	// sourceWindows distinguishes an exact zero rate (for an errors-only
	// transaction) from accumulators that need the caller's fallback window.
	sourceTPS     float64
	sourceWindows int64
	slaActive     bool
	slaEligible   int64
	slaMissed     int64
}

func intervalTransactionName(name string) string {
	if name = strings.TrimSpace(scrub.ValueLabel(name, scrub.Policy{})); name != "" {
		return name
	}
	return "unnamed"
}

func intervalTransactionsFromLive(metrics map[string]*TxMetrics) map[string]*IntervalTransactionMetrics {
	if len(metrics) == 0 {
		return nil
	}
	result := make(map[string]*IntervalTransactionMetrics, len(metrics))
	for fallbackName, metric := range metrics {
		if metric == nil {
			continue
		}
		name := strings.TrimSpace(metric.Name)
		if name == "" {
			name = intervalTransactionName(fallbackName)
		}
		var slaEligible, slaMissed *int64
		if name != intervalSummaryTransactionOverflow && metric.SLAEligible != nil && metric.SLAMissed != nil {
			slaEligible = cloneInt64Ptr(metric.SLAEligible)
			slaMissed = cloneInt64Ptr(metric.SLAMissed)
		}
		mergeIntervalTransactionMetric(result, name, &IntervalTransactionMetrics{
			Name:        name,
			TPS:         metric.TPS,
			Count:       metric.Count,
			Errors:      metric.Errors,
			AvgMs:       metric.AvgMs,
			NotTimed:    metric.NotTimed,
			SLAEligible: slaEligible,
			SLAMissed:   slaMissed,
		})
	}
	return compactIntervalTransactions(result)
}

func intervalTransactionsFromAccumulators(metrics map[string]*intervalTransactionAccumulator, windowSeconds float64) map[string]*IntervalTransactionMetrics {
	if len(metrics) == 0 {
		return nil
	}
	result := make(map[string]*IntervalTransactionMetrics, len(metrics))
	for name, metric := range metrics {
		if metric == nil {
			continue
		}
		attempts := metric.count
		successes := attempts - metric.errors
		if successes < 0 {
			successes = 0
		}
		txName := intervalTransactionName(name)
		var slaEligible, slaMissed *int64
		if metric.slaActive && txName != intervalSummaryTransactionOverflow {
			eligible, missed := metric.slaEligible, metric.slaMissed
			slaEligible = &eligible
			slaMissed = &missed
		}
		item := &IntervalTransactionMetrics{
			Name:        txName,
			Count:       attempts,
			Errors:      metric.errors,
			NotTimed:    metric.notTimed,
			SLAEligible: slaEligible,
			SLAMissed:   slaMissed,
		}
		if timed := engine.TimedCount(attempts, metric.notTimed); timed > 0 {
			item.AvgMs = metric.totalDurationMs / float64(timed)
		}
		if metric.sourceWindows > 0 {
			item.TPS = metric.sourceTPS
		} else if windowSeconds > 0 {
			item.TPS = float64(successes) / windowSeconds
		}
		mergeIntervalTransactionMetric(result, item.Name, item)
	}
	return compactIntervalTransactions(result)
}

// mergeIntervalTransactions intentionally does not compact while merging.
// Callers combine a complete interval first and compact once so the retained
// names do not depend on generator or map iteration order.
func mergeIntervalTransactions(destination, source map[string]*IntervalTransactionMetrics) map[string]*IntervalTransactionMetrics {
	return mergeIntervalTransactionsWithMode(destination, source, false)
}

// mergeRemoteWindowIntervalTransactions merges transaction rows across generator
// bundles in one SLA-covered window: when two generators run different SLA sets
// for the same transaction name, non-nil SLA counts sum cleanly rather than
// wiping the covered generator's counts.
func mergeRemoteWindowIntervalTransactions(destination, source map[string]*IntervalTransactionMetrics) map[string]*IntervalTransactionMetrics {
	return mergeIntervalTransactionsWithMode(destination, source, true)
}

func mergeIntervalTransactionsWithMode(destination, source map[string]*IntervalTransactionMetrics, sumPartialSLA bool) map[string]*IntervalTransactionMetrics {
	if len(source) == 0 {
		return destination
	}
	if destination == nil {
		destination = make(map[string]*IntervalTransactionMetrics, len(source))
	}
	for fallbackName, metric := range source {
		if metric == nil {
			continue
		}
		name := strings.TrimSpace(metric.Name)
		if name == "" {
			name = intervalTransactionName(fallbackName)
		}
		mergeIntervalTransactionMetricWithMode(destination, name, metric, sumPartialSLA)
	}
	return destination
}

func mergeIntervalTransactionMetric(destination map[string]*IntervalTransactionMetrics, name string, incoming *IntervalTransactionMetrics) {
	mergeIntervalTransactionMetricWithMode(destination, name, incoming, false)
}

func mergeIntervalTransactionMetricWithMode(destination map[string]*IntervalTransactionMetrics, name string, incoming *IntervalTransactionMetrics, sumPartialSLA bool) {
	if destination == nil || incoming == nil {
		return
	}
	name = intervalTransactionName(name)
	current := destination[name]
	if current == nil {
		copy := *incoming
		copy.Name = name
		if name == intervalSummaryTransactionOverflow || copy.SLAEligible == nil || copy.SLAMissed == nil {
			copy.SLAEligible = nil
			copy.SLAMissed = nil
		} else {
			copy.SLAEligible = cloneInt64Ptr(copy.SLAEligible)
			copy.SLAMissed = cloneInt64Ptr(copy.SLAMissed)
		}
		destination[name] = &copy
		return
	}
	combinedCount := current.Count + incoming.Count
	currentTimed, incomingTimed := engine.TimedCount(current.Count, current.NotTimed), engine.TimedCount(incoming.Count, incoming.NotTimed)
	if timed := currentTimed + incomingTimed; timed > 0 {
		current.AvgMs = (current.AvgMs*float64(currentTimed) + incoming.AvgMs*float64(incomingTimed)) / float64(timed)
	}
	current.NotTimed += incoming.NotTimed
	current.Name = name
	current.TPS += incoming.TPS
	current.Count = combinedCount
	current.Errors += incoming.Errors
	if name == intervalSummaryTransactionOverflow {
		current.SLAEligible = nil
		current.SLAMissed = nil
		return
	}
	curHasSLA := current.SLAEligible != nil && current.SLAMissed != nil
	incHasSLA := incoming.SLAEligible != nil && incoming.SLAMissed != nil
	switch {
	case curHasSLA && incHasSLA:
		eligible := *current.SLAEligible + *incoming.SLAEligible
		missed := *current.SLAMissed + *incoming.SLAMissed
		current.SLAEligible = &eligible
		current.SLAMissed = &missed
	case sumPartialSLA && incHasSLA:
		current.SLAEligible = cloneInt64Ptr(incoming.SLAEligible)
		current.SLAMissed = cloneInt64Ptr(incoming.SLAMissed)
	case sumPartialSLA && curHasSLA:
		// keep current non-nil SLA pair
	default:
		current.SLAEligible = nil
		current.SLAMissed = nil
	}
}

func compactIntervalTransactions(metrics map[string]*IntervalTransactionMetrics) map[string]*IntervalTransactionMetrics {
	if len(metrics) == 0 {
		return nil
	}
	keys := make([]string, 0, len(metrics))
	for name, metric := range metrics {
		if metric != nil && name != intervalSummaryTransactionOverflow {
			keys = append(keys, name)
		}
	}
	sort.Strings(keys)
	overflow := metrics[intervalSummaryTransactionOverflow]
	entryCount := len(keys)
	if overflow != nil {
		entryCount++
	}
	if entryCount <= maxIntervalSummaryTransactions {
		if overflow != nil {
			overflow.Name = intervalSummaryTransactionOverflow
		}
		return metrics
	}

	compacted := make(map[string]*IntervalTransactionMetrics, maxIntervalSummaryTransactions)
	keep := maxIntervalSummaryTransactions - 1
	for index, name := range keys {
		metric := metrics[name]
		if index < keep {
			copy := *metric
			copy.Name = name
			compacted[name] = &copy
			continue
		}
		mergeIntervalTransactionMetric(compacted, intervalSummaryTransactionOverflow, metric)
	}
	if overflow != nil {
		mergeIntervalTransactionMetric(compacted, intervalSummaryTransactionOverflow, overflow)
	}
	return compacted
}
