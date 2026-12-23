package api

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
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

// targetSeriesMetric is the series metric whose changes breach a transaction
// rule's metric, "" when the run has no series of its family.
func targetSeriesMetric(metric string) string {
	switch {
	case strings.HasSuffix(metric, "_duration_ms"):
		return "p95_ms"
	case metric == "error_count" || metric == "error_rate_pct":
		return "error_rate"
	case metric == "tps" || metric == "minimum_count":
		return "throughput"
	case strings.HasSuffix(metric, "_ttft_ms"):
		return "ttft_p95_ms"
	case strings.HasSuffix(metric, "_tpot_ms"), strings.HasSuffix(metric, "_itl_ms"):
		return "tpot_p95_ms"
	case metric == "output_tokens_per_sec":
		return "output_tokens_per_s"
	case metric == "throttle_rate_pct":
		return "throttle_rate"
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
func archiveTargets(manifest *RunArchiveManifest, names *targetNames, series []rca.Series) ([]rca.Target, []rca.Limitation) {
	byID := make(map[string]int, len(series))
	bySource := map[[2]string][]int{}
	for i, s := range series {
		byID[s.ID] = i
		if s.Measured != nil {
			key := [2]string{s.Measured.Source, s.Measured.Metric}
			bySource[key] = append(bySource[key], i)
		}
	}
	// Response-time results may spell a transaction as its SLA does.
	folded := map[string][]string{}
	for node := range names.groups {
		if name, ok := strings.CutPrefix(node, rca.NodeTransaction+":"); ok {
			key := foldedTransaction(name)
			folded[key] = append(folded[key], name)
		}
	}
	// place finds a named transaction or action, and its series of a metric.
	place := func(t *rca.Target, kind, name, metric string, scoped bool) {
		node := rca.TransactionNodeID(name)
		if kind == rca.NodeAction {
			node = rca.ActionNodeID(name)
		}
		_, ran := names.groups[node]
		// A streamed protocol's results are filed under a prefixed name.
		for _, prefix := range []string{"", "child:", "aggregate:"} {
			id := kind + "/" + prefix + name + "/" + metric
			if _, ok := byID[id]; metric != "" && ok {
				t.SeriesID = id
				break
			}
		}
		if ran || t.SeriesID != "" {
			t.Node = node
			t.Ambiguous = scoped && (names.shared[node] || !ran)
		}
	}
	var out []rca.Target
	for i, r := range manifest.TransactionResponseTimeSLAResults {
		t := rca.Target{ID: fmt.Sprintf("%s:%d", rca.TargetTransactionSLA, i+1), Source: rca.TargetTransactionSLA,
			Name:   fmt.Sprintf("%s within %.6g ms", targetName(r.Group, r.Transaction), r.ThresholdMs),
			Metric: "met_pct", Comparator: "gte", Threshold: r.RequiredMetPct, Unit: "%", Status: targetStatus(r.Status), Severity: rca.TargetFail}
		if r.EligibleSuccessCount > 0 {
			met := r.MetPct
			t.Observed = &met
		}
		if r.Transaction != "" {
			spelled := folded[foldedTransaction(r.Transaction)]
			name := r.Transaction
			if len(spelled) > 0 && !slices.Contains(spelled, name) {
				slices.Sort(spelled)
				name = spelled[0]
			}
			place(&t, rca.NodeTransaction, name, "p95_ms", true)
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
		place(&t, kind, rule.Transaction, targetSeriesMetric(rule.Metric), rule.Group != "" || rule.Protocol != "")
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
			provider(&t, rca.Measured{Source: firstNonEmpty(one.SourceID, sla.SourceID), Metric: sla.Metric, Unit: sla.Unit, Dimensions: one.Dimensions})
			out = append(out, t)
		}
		unlisted += max(0, r.SeriesBreached-breached)
		if breached == 0 {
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
	return out, limitations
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
