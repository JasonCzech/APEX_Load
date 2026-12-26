package api

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
)

// targetNames remembers, in the single row pass, which group ran each
// transaction and action, as the run's targets name both.
type targetNames struct {
	// groups are, per node ID, the one group that ran it.
	groups map[string]string
	shared map[string]bool
	// full says there were more names than are remembered.
	full bool
}

func newTargetNames() *targetNames {
	return &targetNames{groups: map[string]string{}, shared: map[string]bool{}}
}

func (n *targetNames) add(tx *TransactionEvent) {
	if tx.ActionName == "" {
		return
	}
	node := ""
	switch eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType) {
	case "transaction":
		node = rca.TransactionNodeID(tx.ActionName)
	case "action":
		node = rca.ActionNodeID(tx.ActionName)
	default:
		return
	}
	group, seen := n.groups[node]
	switch {
	case !seen && len(n.groups) >= 2*maxRCAActionNames:
		n.full = true
	case !seen:
		n.groups[node] = tx.Group
	case group != tx.Group:
		n.shared[node] = true
	}
}

// targetSeriesMetrics are the series metrics whose changes breach a
// transaction rule, the one that measures it best first; none when the run has
// no series of its family. exact says that the first measures the rule's own
// metric, and not only one that moves with it.
func targetSeriesMetrics(rule TransactionSLARule) (metrics []string, exact bool) {
	if rule.Phase != "" {
		// No series is of one phase of a request.
		return nil, false
	}
	metric := rule.Metric
	// A p90 moves with the p95, but is below it.
	own, near := strings.HasPrefix(metric, "p95_"), strings.HasPrefix(metric, "p90_")
	switch {
	case strings.HasSuffix(metric, "_duration_ms"):
		switch {
		case own || near:
			return []string{"p95_ms"}, own
		case strings.HasPrefix(metric, "p50_"):
			return []string{"p50_ms"}, true
		case strings.HasPrefix(metric, "p99_"):
			return []string{"p99_ms", "p95_ms"}, true
		case strings.HasPrefix(metric, "max_"):
			return []string{"p99_ms", "p95_ms"}, false
		}
		return []string{"p95_ms"}, false
	case metric == "error_count" || metric == "error_rate_pct":
		return []string{"error_rate"}, true
	case metric == "tps" || metric == "minimum_count":
		return []string{"throughput"}, true
	case strings.HasSuffix(metric, "_ttft_ms"):
		return []string{"ttft_p95_ms"}, own
	case strings.HasSuffix(metric, "_tpot_ms"):
		return []string{"tpot_p95_ms"}, own
	case strings.HasSuffix(metric, "_itl_ms"):
		// The time between two tokens stalls where a request's mean hides it.
		return []string{"tpot_p95_ms"}, false
	case metric == "output_tokens_per_sec":
		return []string{"output_tokens_per_s"}, true
	case metric == "throttle_rate_pct":
		return []string{rca.SeriesThrottleRate}, true
	}
	return nil, false
}

// opposite is the other direction of a change.
func oppositeDirection(direction string) string {
	switch direction {
	case rca.DirectionIncrease:
		return rca.DirectionDecrease
	case rca.DirectionDecrease:
		return rca.DirectionIncrease
	}
	return ""
}

func targetMetricUnit(metric string) string {
	switch {
	case strings.HasSuffix(metric, "_ms"):
		return "ms"
	case strings.HasSuffix(metric, "_pct"):
		return "%"
	case metric == "tps":
		return "1/s"
	case metric == "output_tokens_per_sec":
		return "tokens/s"
	case strings.HasPrefix(metric, "bytes_"):
		return "bytes"
	}
	return ""
}

// targetStatus reads a result's status. Anything but a pass, a failure or a
// warning was not evaluated, and is no pass.
func targetStatus(status string) string {
	switch status {
	case rca.TargetPass, rca.TargetFail, rca.TargetWarning:
		return status
	}
	return rca.TargetNotEvaluated
}

// archiveTargets reads the limits a run was judged by from its manifest and
// matches each with the series that measures it.
func archiveTargets(manifest *RunArchiveManifest, names *targetNames, devices *deviceCollector, series []rca.Series) ([]rca.Target, []rca.Limitation) {
	byID := make(map[string]int, len(series))
	bySource := map[[2]string][]int{}
	for i, s := range series {
		byID[s.ID] = i
		if s.Measured != nil {
			key := [2]string{s.Measured.Source, s.Measured.Metric}
			bySource[key] = append(bySource[key], i)
		}
	}
	hasSeries := func(id string) bool {
		_, ok := byID[id]
		return ok
	}
	// Response-time results may spell a transaction as its SLA does.
	folded := map[string][]string{}
	for node := range names.groups {
		if name, ok := strings.CutPrefix(node, rca.NodeTransaction+":"); ok {
			key := foldedTransaction(name)
			folded[key] = append(folded[key], name)
		}
	}
	// seriesOf finds a transaction's or action's series of a metric. A
	// streamed protocol's results are filed under a prefixed name.
	seriesOf := func(kind, name, metric string) string {
		for _, prefix := range []string{"", "child:", "aggregate:"} {
			id := kind + "/" + prefix + name + "/" + metric
			if _, ok := byID[id]; ok {
				return id
			}
		}
		return ""
	}
	// place finds a named transaction or action, and its series of the metrics.
	place := func(t *rca.Target, kind, name string, metrics []string, scoped bool) {
		node := rca.TransactionNodeID(name)
		if kind == rca.NodeAction {
			node = rca.ActionNodeID(name)
		}
		_, ran := names.groups[node]
		for i, metric := range metrics {
			id := seriesOf(kind, name, metric)
			switch {
			case id == "" && i == 0:
				t.Proxy = true
			case id == "":
			case t.SeriesID == "":
				t.SeriesID = id
			default:
				t.Also = append(t.Also, rca.TargetSeries{ID: id, Worsens: t.Worsens()})
			}
		}
		if ran || t.SeriesID != "" {
			t.Node = node
			t.Ambiguous = scoped && (names.shared[node] || !ran)
		}
	}
	var out []rca.Target
	policies := effectiveTransactionResponseTimeSLAPolicies(manifest)
	for i, r := range manifest.TransactionResponseTimeSLAResults {
		t := rca.Target{ID: fmt.Sprintf("%s:%d", rca.TargetTransactionSLA, i+1), Source: rca.TargetTransactionSLA,
			Name:   fmt.Sprintf("%s within %s ms", targetName(r.Group, r.Transaction), rcaTargetAmounts(r.ThresholdMs)[0]),
			Metric: "met_pct", Comparator: "gte", Threshold: r.RequiredMetPct, Unit: "%", Status: targetStatus(r.Status), Severity: rca.TargetFail}
		if r.EligibleSuccessCount > 0 {
			met := r.MetPct
			t.Observed = &met
		}
		describeTransactionSLA(&t, r, policies)
		t.Devices, t.MissedElsewhere = devices.missed(r)
		if r.Transaction != "" {
			spelled := folded[foldedTransaction(r.Transaction)]
			name := r.Transaction
			if len(spelled) > 0 && !slices.Contains(spelled, name) {
				slices.Sort(spelled)
				name = spelled[0]
			}
			place(&t, rca.NodeTransaction, name, []string{"p95_ms"}, true)
			t.Ambiguous = t.Ambiguous || len(spelled) > 1
		}
		out = append(out, t)
	}
	for i, r := range manifest.TransactionRuleResults {
		rule := r.Rule
		kind := rca.NodeTransaction
		if rule.Population == rca.NodeAction {
			kind = rca.NodeAction
		}
		t := rca.Target{ID: fmt.Sprintf("%s:%d", rca.TargetTransactionRule, i+1), Source: rca.TargetTransactionRule, Name: targetName(rule.Group, rule.Transaction),
			Metric: transactionSLAMetricLabel(rule), Comparator: rule.Comparator, Threshold: rule.Threshold, Observed: r.Observed, Unit: targetMetricUnit(rule.Metric),
			Status: targetStatus(r.Status), Severity: transactionSLASeverity(rule)}
		metrics, exact := targetSeriesMetrics(rule)
		if len(metrics) > 0 && metrics[0] == "p50_ms" && seriesOf(kind, rule.Transaction, "p50_ms") == "" {
			metrics, exact = []string{"p95_ms"}, false
		}
		place(&t, kind, rule.Transaction, metrics, rule.Group != "" || rule.Protocol != "")
		t.Proxy = t.Proxy || !exact
		if rule.Metric == "tps" && t.SeriesID != "" {
			// It counts only what succeeded, and the series everything.
			if id := seriesOf(kind, rule.Transaction, "error_rate"); id != "" {
				t.Also = append(t.Also, rca.TargetSeries{ID: id, Worsens: oppositeDirection(t.Worsens())})
			} else {
				t.Proxy = true
			}
		}
		out = append(out, t)
	}
	// provider finds the one provider series a target names.
	provider := func(t *rca.Target, want rca.Measured) {
		found := -1
		for _, i := range bySource[[2]string{want.Source, want.Metric}] {
			if !series[i].Measured.Matches(want) {
				continue
			}
			if found >= 0 {
				return
			}
			found = i
		}
		if found >= 0 {
			t.SeriesID = series[found].ID
			if len(series[found].Nodes) > 0 {
				t.Node = series[found].Nodes[0]
			}
		}
	}
	var unjoined []string
	// device finds the series of the device a device SLA judged. An SLA judges
	// the count so far, the growth so far or its own statistic of the samples,
	// and the series each bucket's, so one stands in for the other.
	device := func(t *rca.Target, metric, label string) {
		if label == "" || label == protocol.DeviceSummaryOtherLabel || label == protocol.DeviceSummaryUnknownLabel {
			// Of no single device.
			return
		}
		t.DeviceLabel, t.Node, t.Proxy = label, rca.DeviceNodeID(label), true
		if metric == analysis.DeviceSLAMetricBatteryDrop {
			// Nothing is caused by it, so it has no series.
			return
		}
		if metric == analysis.DeviceSLAMetricMemPSSGrowth {
			metric = protocol.DeviceMetricMemPSSMB
		}
		if id := rca.SeriesDevice + "/" + label + "/" + metric; hasSeries(id) {
			t.SeriesID = id
		} else if t.Status == rca.TargetFail || t.Status == rca.TargetWarning {
			unjoined = append(unjoined, t.Name)
		}
	}
	unlisted := 0
	for i, r := range manifest.MetricSLAResults {
		sla := r.SLA
		base := rca.Target{ID: fmt.Sprintf("%s:%d", rca.TargetMetricSLA, i+1), Source: rca.TargetMetricSLA, Name: firstNonEmpty(sla.Name, sla.ID, sla.Metric), Metric: sla.Metric, Statistic: sla.Statistic,
			Comparator: sla.Comparator, Threshold: sla.Threshold, Observed: r.Observed, Unit: firstNonEmpty(r.Unit, sla.Unit), Status: targetStatus(r.Status), Severity: firstNonEmpty(sla.Severity, rca.TargetFail)}
		breached := 0
		// Each series an SLA judged met or breached it by itself.
		for j, one := range r.Series {
			status := targetStatus(one.Status)
			if status != rca.TargetFail && status != rca.TargetWarning {
				continue
			}
			breached++
			t := base
			t.ID, t.Status, t.Observed = fmt.Sprintf("%s.%d", base.ID, j+1), status, one.Observed
			if of := targetDimensions(firstNonEmpty(one.SourceName, one.SourceID), one.Dimensions); of != "" {
				t.Name += " (" + of + ")"
			}
			if sla.Family == analysis.MetricSLAFamilyDevice {
				device(&t, sla.Metric, one.Dimensions[analysis.DeviceMetricSLADimension])
				out = append(out, t)
				continue
			}
			provider(&t, rca.Measured{Source: firstNonEmpty(one.SourceID, sla.SourceID), Metric: sla.Metric, Unit: sla.Unit, Dimensions: one.Dimensions})
			out = append(out, t)
		}
		unlisted += max(0, r.SeriesBreached-breached)
		if breached == 0 {
			if sla.Family == analysis.MetricSLAFamilyDevice {
				device(&base, sla.Metric, sla.Dimensions[analysis.DeviceMetricSLADimension])
			}
			out = append(out, base)
		}
	}
	for i, r := range manifest.MonitorRuleResults {
		rule := r.Rule
		t := rca.Target{ID: fmt.Sprintf("%s:%d", rca.TargetMonitorRule, i+1), Source: rca.TargetMonitorRule, Name: rule.Metric, Metric: rule.Metric, Statistic: rule.Operation(),
			Comparator: rule.Comparator, Threshold: rule.Threshold, Observed: r.Observed, Unit: rule.Unit,
			// A rule its coverage guard left unjudged keeps a warning's status.
			Status: targetStatus(legacyMetricSLAResult(i, r).Status), Severity: firstNonEmpty(rule.Severity, rca.TargetFail)}
		if of := targetDimensions(rule.SourceID, rule.Dimensions); of != "" {
			t.Name += " (" + of + ")"
		}
		provider(&t, rca.Measured{Source: rule.SourceID, Metric: rule.Metric, Unit: rule.Unit, Query: rule.QueryID, Statistic: rule.SourceStatistic, Dimensions: rule.Dimensions})
		out = append(out, t)
	}
	var limitations []rca.Limitation
	if unlisted > 0 {
		limitations = append(limitations, rca.Limitation{Code: rca.LimitationStateSymptomsCut, Detail: fmt.Sprintf("the archive lists only some of the series that breached a metric SLA; %d more are not named", unlisted)})
	}
	if len(unjoined) > 0 {
		slices.Sort(unjoined)
		limitations = append(limitations, rca.Limitation{Code: rca.LimitationDeviceSLAUnjoined, Detail: fmt.Sprintf("%d breached device SLAs are of a device without a series of what they judge, so when they began to be breached is not known (%s)", len(unjoined), namedSome(unjoined))})
	}
	return out, limitations
}

// targetOrigin says who set a part of a target, "" when the run did not store
// it.
func targetOrigin(source string) string {
	switch source {
	case "", dsl.TransactionSLASourceBuiltin:
		return source
	}
	return rca.TargetAuthored
}

// describeTransactionSLA says who set a response-time target, as the run stored
// it, in its result or else in its policy. Only the target of an Appium run's
// screen transitions is ever built in, and it is named as such: nobody asked for
// it.
func describeTransactionSLA(t *rca.Target, r TransactionResponseTimeSLAResult, policies map[string]dsl.ResolvedTransactionSLAPolicy) {
	threshold, share := r.ThresholdSource, r.RequiredMetPctSource
	if threshold == "" {
		if ms, _, thresholdSource, shareSource, ok := policies[strings.TrimSpace(r.Group)].Lookup(r.Transaction); ok && ms == r.ThresholdMs {
			threshold, share = thresholdSource, firstNonEmpty(share, shareSource)
		}
	}
	t.ThresholdMs, t.ThresholdSource, t.RequiredMetPctSource = r.ThresholdMs, targetOrigin(threshold), targetOrigin(share)
	if t.TransitionsOnly = t.ThresholdSource == rca.TargetBuiltin; !t.TransitionsOnly {
		return
	}
	set := "not set by the script"
	if t.RequiredMetPctSource == rca.TargetAuthored {
		set += "; the required share was set"
	}
	t.Name = fmt.Sprintf("%s: Built-in %s s target for screen transitions (%s)", targetName(r.Group, r.Transaction), rcaTargetAmounts(r.ThresholdMs / 1000)[0], set)
}

func foldedTransaction(name string) string {
	return strings.ToLower(dsl.NormalizeTransactionSLAMetricName(name))
}

func targetName(group, transaction string) string {
	if transaction == "" {
		transaction = "any transaction"
	}
	if group == "" {
		return transaction
	}
	return group + " / " + transaction
}

// maxTargetDimensions are the dimensions a target's name spells out.
const maxTargetDimensions = 4

func targetDimensions(source string, dimensions map[string]string) string {
	var parts []string
	if source != "" {
		parts = append(parts, source)
	}
	for _, key := range slices.Sorted(maps.Keys(dimensions)) {
		if len(parts) > maxTargetDimensions {
			parts = append(parts, "…")
			break
		}
		parts = append(parts, key+"="+dimensions[key])
	}
	return strings.Join(parts, ", ")
}
