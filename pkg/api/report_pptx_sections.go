package api

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// How the deck shapes a server section's CSV rows (EX6 restyle, part 2).
// The rows are long-form (group, item, measure, value); the deck reads them
// as the reference deck would present them:
//   - a group whose rows name no item (or one item) is a set of facts: the
//     headline measures (status, count, error %, P95, peak TPS, peak VUsers,
//     completeness) are stat cards, and the rest KEY POINTS;
//   - a group of several items that each carry a title and a severity is a
//     set of finding cards;
//   - any other group of several items is pivoted: one row per item, one
//     column per measure in first-seen order. A column the same for every
//     row becomes a KEY POINT, an empty one is dropped, and a "<x>_kind" or
//     "<x>_status" column beside "<x>" colours that column and is dropped;
//   - long automatic item names are shortened, with the full names in the
//     speaker notes.
// Every value is still in the CSV export; the deck only arranges them.

// pptxCSVRow is one CSV row of a server section.
type pptxCSVRow struct {
	Group, Key, Metric, Value string
}

// pptxFinding is one finding card.
type pptxFinding struct {
	Key      string
	Title    string
	Severity string
	Tone     string
	Body     string
}

// pptxSectionFamilies group server sections under eyebrows.
var pptxSectionFamilies = map[string]string{}

func init() {
	for family, ids := range map[string][]string{
		"VERDICT":          {"verdict", "official_outcome", "executive_overview", "technical_overview", "baseline_comparison", "risk_summary", "rca", "root_cause", "recommendations", "signoff", "release_trend", reportSectionInsights, reportSectionTargets},
		"PERFORMANCE":      {"sla_rollup", "sla_detail", "graphs", "actions", "network_phases", "time_anatomy", "llm_performance", "summary_timeline", "browser", "soap", reportSectionLatencyDistribution, reportSectionPhasesTimeline, reportSectionLoadImpact, reportSectionScalability},
		"RELIABILITY":      {"errors", "resources", "telemetry_acceptance", "completeness", "controller_failover", "dashboard_panels", reportSectionInfrastructure},
		"SETUP & EVIDENCE": {"run_context", "change_attribution", "schema_compatibility", "test_setup", "raw_exports", "generator_manifest", "audit_identity", "authorization", "governance", "provenance", "evidence_tiers", "artifact_integrity", "report_authorship"},
	} {
		for _, id := range ids {
			pptxSectionFamilies[id] = family
		}
	}
}

// pptxSectionFamily is a server section's eyebrow.
func pptxSectionFamily(id string) string {
	if family, ok := pptxSectionFamilies[id]; ok {
		return family
	}
	return "RUN ARCHIVE"
}

// pptxItemHeaders name a pivot's item column by its group.
var pptxItemHeaders = map[string]string{
	"sla": "Transaction", "sla_detail": "Transaction", "metric_populations": "Population", "telemetry_stage": "Stage",
	"telemetry_loss": "Counter", "telemetry_validity_finding": "Check", "actions": "Action", "errors": "Error",
	"resources": "Resource", "network_phases": "Phase", "generator_manifest": "Generator",
	"summary_timeline": "Time",
}

// pptxNoiseMetrics are machine fields a slide does not show.
var pptxNoiseMetrics = map[string]bool{"schema_version": true}

// pptxHeadlineConcepts are the measures a section's stat cards show, in
// order, each read from the first of its metric names present.
var pptxHeadlineConcepts = [][]string{
	{"status", "outcome", "result", "verdict"},
	{"transactions", "count"},
	{"error_pct", "errorrate"},
	{"p95_ms", "p95"},
	{"peak_tps", "throughputpeak"},
	{"peak_active_vusers", "vuserspeak"},
	{"completeness_score_pct", "completeness_pct"},
	{"avg_response_ms", "avgresponsetime"},
}

// pptxMaxStatCards bounds a server section's headline cards.
const pptxMaxStatCards = 6

// pptxCardValueRunes is the longest value a stat card shows; a longer one
// is a KEY POINT.
const pptxCardValueRunes = 28

// pptxDisplayValue is a CSV value for a slide: numbers formatted, a
// machine token ("needs_review") as words, true/false as Yes/No, and an
// RFC 3339 time in the report's zone.
func pptxDisplayValue(value string, location *time.Location) string {
	trimmed := strings.TrimSpace(value)
	switch trimmed {
	case "true":
		return "Yes"
	case "false":
		return "No"
	}
	if pptxTokenPattern.MatchString(trimmed) {
		return reportTokenLabel(trimmed)
	}
	if moment, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return formatReportDateTimeIn(moment, location)
	}
	return pptxValueText(value)
}

var pptxTokenPattern = regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)

// pptxAutoName matches an automatic transaction name: a name, a method and
// the request URL flattened with underscores.
var pptxAutoName = regexp.MustCompile(`^(.+?)_(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)_(https?|wss?)_`)

// pptxMaxNameRunes is the longest item name a deck table shows whole.
const pptxMaxNameRunes = 40

// pptxDisplayName shortens a long item name for a deck table: an automatic
// name to its name and method ("Inquire · POST …"), any other long name cut
// in the middle; ok is false when the name was shortened.
func pptxDisplayName(name string) (string, bool) {
	if match := pptxAutoName.FindStringSubmatch(name); match != nil {
		short := pptxMiddleCut(match[1], pptxMaxNameRunes-8) + " · " + match[2] + " …"
		return short, true
	}
	if utf8.RuneCountInString(name) <= pptxMaxNameRunes {
		return name, false
	}
	return pptxMiddleCut(name, pptxMaxNameRunes), true
}

// pptxMiddleCut keeps a name's start and end around an ellipsis.
func pptxMiddleCut(name string, limit int) string {
	runes := []rune(name)
	if len(runes) <= limit {
		return name
	}
	head := (limit - 1) * 2 / 3
	tail := limit - 1 - head
	return string(runes[:head]) + "…" + string(runes[len(runes)-tail:])
}

// pptxSeverityTone is a finding severity's tone.
func pptxSeverityTone(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical", "blocker", "major", "high", "severe", "fail", "failed":
		return "bad"
	case "minor", "medium", "moderate", "warn", "warning":
		return "warn"
	case "pass", "passed", "ok", "none":
		return "good"
	}
	return "neutral"
}

// pptxValueTone is a status-like value's tone ("" when it has none):
// "Pass — near limit" reads as a pass, "Passed with warnings" as a warning;
// a read failure or an unknown status ("Failed to read", "Unknown") has no
// tone, and "Pass rate below target" is not a pass.
func pptxValueTone(value string) string {
	lower := strings.ToLower(strings.TrimSpace(value))
	for _, unknown := range []string{"unknown", "failed to read", "could not read", "read failed", "not read", "unavailable", "not assessed"} {
		if strings.Contains(lower, unknown) {
			return ""
		}
	}
	if tone := pptxCellTone(value); tone != "" {
		return tone
	}
	if strings.HasPrefix(lower, "passed with warning") {
		return "warn"
	}
	for _, word := range []struct{ prefix, tone string }{{"passed", "good"}, {"pass", "good"}, {"failed", "bad"}, {"fail", "bad"}} {
		rest, ok := strings.CutPrefix(lower, word.prefix)
		if !ok {
			continue
		}
		for _, separator := range []string{" —", " –", " -", "—", "–", ":", " (", ","} {
			if strings.HasPrefix(rest, separator) {
				return word.tone
			}
		}
		return ""
	}
	return ""
}

// pptxStatusMetric says a measure is a status whose value has a tone.
func pptxStatusMetric(metric string) bool {
	switch strings.ToLower(metric) {
	case "status", "outcome", "result", "verdict", "result_status", "result_kind", "compliant", "sla_breached", "regressed":
		return true
	}
	return false
}

// pptxRowGroup is one group's rows: its items in first-seen order.
type pptxRowGroup struct {
	Name string
	// Keys are the items' ids: an item's key, then its occurrence after the
	// first (key, NUL, "2").
	Keys  []string
	Items map[string]*pptxRowItem
}

// pptxRowItem is one item's measures in first-seen order. Occurrence counts
// the item's key: a key whose measure repeats (two samples at one time, a
// transaction in two result sets) starts a new item rather than
// overwriting the first.
type pptxRowItem struct {
	Key        string
	Occurrence int
	Metrics    []string
	Values     map[string]string
}

// pptxGroupRows groups rows by group then item, keeping first-seen order
// (a group's rows may be interleaved with another's).
func pptxGroupRows(rows []pptxCSVRow) []*pptxRowGroup {
	var groups []*pptxRowGroup
	byName := map[string]*pptxRowGroup{}
	latest := map[string]map[string]*pptxRowItem{}
	for _, row := range rows {
		group, ok := byName[row.Group]
		if !ok {
			group = &pptxRowGroup{Name: row.Group, Items: map[string]*pptxRowItem{}}
			byName[row.Group] = group
			latest[row.Group] = map[string]*pptxRowItem{}
			groups = append(groups, group)
		}
		item := latest[row.Group][row.Key]
		repeated := false
		if item != nil {
			_, repeated = item.Values[row.Metric]
		}
		if item == nil || repeated {
			occurrence := 1
			if item != nil {
				occurrence = item.Occurrence + 1
			}
			id := row.Key
			if occurrence > 1 {
				id += string(rune(0)) + strconv.Itoa(occurrence)
			}
			item = &pptxRowItem{Key: row.Key, Occurrence: occurrence, Values: map[string]string{}}
			group.Items[id] = item
			group.Keys = append(group.Keys, id)
			latest[row.Group][row.Key] = item
		}
		item.Metrics = append(item.Metrics, row.Metric)
		item.Values[row.Metric] = row.Value
	}
	return groups
}

// pptxOccurrenceSuffix marks an item's repeat (" (2)"); "" for the first.
func pptxOccurrenceSuffix(item *pptxRowItem) string {
	if item.Occurrence <= 1 {
		return ""
	}
	return " (" + strconv.Itoa(item.Occurrence) + ")"
}

// pptxItemName is an item's name in a deck table and whether it was
// shortened: a time key in the report's zone, key "" (a group's own row
// beside named ones) as "Run", a long name shortened, and a repeat
// numbered.
func pptxItemName(item *pptxRowItem, location *time.Location) (string, bool) {
	name, cut := pptxDisplayName(item.Key)
	if moment, err := time.Parse(time.RFC3339, strings.TrimSpace(item.Key)); err == nil {
		// A time key is stated in the report's zone (the export time rule).
		name, cut = formatReportDateTimeIn(moment, location), false
	} else if strings.TrimSpace(item.Key) == "" {
		name, cut = "Run", false
	}
	return name + pptxOccurrenceSuffix(item), cut
}

// pptxFact is a labelled value with the group and metric it came from.
type pptxFact struct {
	Group  string
	Metric string
	Raw    string
	Fact   SnapshotFact
}

// pptxKPIGroup is the group of the report's own population's headline
// numbers (csvKPIRows): the dashboard's KPI tiles.
const pptxKPIGroup = "kpis"

// pptxKPICards are the headline cards a section with a KPI group shows, in
// order, each read from the first of its measures present; "count" is
// labelled with the set's own label ("Transactions").
var pptxKPICards = []struct {
	Metrics []string
	Labels  []string
}{
	{[]string{"count"}, []string{"Count"}},
	{[]string{"errorRate"}, []string{"Error rate (%)"}},
	{[]string{"p95"}, []string{"P95 (ms)"}},
	{[]string{"throughputPeak", "throughput"}, []string{"Peak throughput (/s)", "Throughput (/s)"}},
	{[]string{"vusersPeak"}, []string{"Peak VUsers"}},
}

// pptxFactGroupLabel names a group of facts when a section has several:
// the KPI group is the headline metrics, an archive-records overview is
// the archive records.
func pptxFactGroupLabel(group string, facts []pptxFact) string {
	if group == pptxKPIGroup {
		return "Headline metrics"
	}
	for _, fact := range facts {
		if fact.Group == group && fact.Metric == "population" && fact.Raw == "archive_records" {
			return "Archive records"
		}
	}
	return pptxMeasureLabel(group)
}

// pptxShapeServerRows lays a server section's CSV rows into the block:
// stat cards, KEY POINTS, finding cards and pivoted tables. Stat cards come
// from one group only, so one card row never mixes two populations: the KPI
// group (the dashboard's tiles) when there is one, else the first group
// with a headline measure. When facts come from several groups each KEY
// POINT names its group ("Archive records · Errors").
func pptxShapeServerRows(block *pptxBlock, rows []pptxCSVRow, location *time.Location) {
	groups := pptxGroupRows(rows)
	var facts []pptxFact
	seen := map[string]bool{}
	addFact := func(group, prefix, metric, value string) {
		if pptxNoiseMetrics[metric] || strings.TrimSpace(value) == "" {
			return
		}
		fact := SnapshotFact{Label: prefix + pptxMeasureLabel(metric), Value: pptxDisplayValue(value, location)}
		if pptxStatusMetric(metric) {
			fact.Tone = pptxValueTone(value)
		}
		// Within a group only: two groups' equal figures are two
		// populations' figures.
		dedupe := group + "\x00" + fact.Label + "\x00" + fact.Value
		if seen[dedupe] {
			return
		}
		seen[dedupe] = true
		facts = append(facts, pptxFact{Group: group, Metric: metric, Raw: strings.TrimSpace(value), Fact: fact})
	}
	itemFacts := func(group *pptxRowGroup, key string, named bool) {
		item := group.Items[key]
		prefix := ""
		if named && (strings.TrimSpace(item.Key) != "" || item.Occurrence > 1) {
			// A titleless item beside finding cards keeps its name.
			name, _ := pptxItemName(item, location)
			prefix = name + " · "
		}
		for _, metric := range item.Metrics {
			addFact(group.Name, prefix, metric, item.Values[metric])
		}
	}
	tables := 0
	for _, group := range groups {
		if findings, others, ok := pptxGroupFindings(group, location); ok {
			block.Findings = append(block.Findings, findings...)
			// An item without a title (the group's summary) is facts.
			for _, key := range others {
				itemFacts(group, key, true)
			}
			continue
		}
		if len(group.Keys) <= 1 {
			itemFacts(group, group.Keys[0], false)
			continue
		}
		if metrics := pptxGroupMetrics(group); len(metrics) == 1 {
			// One measure an item: short values are a two-column table,
			// sentences KEY POINTS.
			long := false
			for _, key := range group.Keys {
				long = long || utf8.RuneCountInString(group.Items[key].Values[metrics[0]]) > pptxCardValueRunes
			}
			if long {
				for _, key := range group.Keys {
					if value := strings.TrimSpace(group.Items[key].Values[metrics[0]]); value != "" {
						block.Points = append(block.Points, pptxPoint{Text: value})
					}
				}
				continue
			}
		}
		table, points, fullNames := pptxPivotGroup(group, location)
		block.Points = append(block.Points, points...)
		block.Notes = append(block.Notes, fullNames...)
		if len(table.Rows) > 0 {
			block.Tables = append(block.Tables, table)
			tables++
		}
	}
	if tables < 2 && len(block.Tables) == 1 && len(groups) == 1 {
		block.Tables[0].Caption = ""
	}
	cardGroup := ""
	for _, fact := range facts {
		if fact.Group == pptxKPIGroup {
			cardGroup = pptxKPIGroup
			break
		}
	}
	if cardGroup == "" {
	first:
		for _, fact := range facts {
			for _, concept := range pptxHeadlineConcepts {
				for _, name := range concept {
					if strings.EqualFold(fact.Metric, name) {
						cardGroup = fact.Group
						break first
					}
				}
			}
		}
	}
	fits := func(fact pptxFact) bool {
		return utf8.RuneCountInString(fact.Fact.Value) <= pptxCardValueRunes
	}
	used := map[int]bool{}
	var cards []SnapshotFact
	if cardGroup == pptxKPIGroup {
		// The report's own population, as the dashboard's tiles.
		setLabel := -1
		for index, fact := range facts {
			if fact.Group == pptxKPIGroup && fact.Metric == "label" {
				setLabel = index
				break
			}
		}
	kpi:
		for _, card := range pptxKPICards {
			for position, name := range card.Metrics {
				for index, fact := range facts {
					if used[index] || fact.Group != pptxKPIGroup || fact.Metric != name || !fits(fact) {
						continue
					}
					used[index] = true
					label := card.Labels[position]
					if name == "count" && setLabel >= 0 {
						label = facts[setLabel].Raw
						used[setLabel] = true
					}
					cards = append(cards, SnapshotFact{Label: label, Value: fact.Fact.Value, Tone: fact.Fact.Tone})
					continue kpi
				}
			}
		}
	} else if cardGroup != "" {
		// Headline measures are stat cards; any other fact is a KEY POINT.
		for _, concept := range pptxHeadlineConcepts {
			if len(cards) == pptxMaxStatCards {
				break
			}
		concept:
			for _, name := range concept {
				for index, fact := range facts {
					if !used[index] && fact.Group == cardGroup && strings.EqualFold(fact.Metric, name) && fits(fact) {
						used[index] = true
						cards = append(cards, fact.Fact)
						break concept
					}
				}
			}
		}
	}
	// KEY POINTS: the card group's other facts first, then the other
	// groups', each named by its group when there are several.
	factGroups := map[string]bool{}
	for _, fact := range facts {
		factGroups[fact.Group] = true
	}
	prefixed := len(factGroups) > 1
	var points []pptxPoint
	addPoints := func(cardGroupFacts bool) {
		for index, fact := range facts {
			if used[index] || (fact.Group == cardGroup) != cardGroupFacts {
				continue
			}
			label := fact.Fact.Label
			if prefixed {
				groupLabel := pptxFactGroupLabel(fact.Group, facts)
				if groupLabel == "Archive records" && fact.Metric == "population" {
					// The group's name says it.
					continue
				}
				label = groupLabel + " · " + label
			}
			points = append(points, pptxPoint{Label: label, Text: fact.Fact.Value, Tone: fact.Fact.Tone})
		}
	}
	addPoints(true)
	addPoints(false)
	block.Facts = cards
	block.Points = append(points, block.Points...)
}

// pptxGroupMetrics are a group's measures across its items, first seen
// first.
func pptxGroupMetrics(group *pptxRowGroup) []string {
	var metrics []string
	seen := map[string]bool{}
	for _, key := range group.Keys {
		for _, metric := range group.Items[key].Metrics {
			if !seen[metric] {
				seen[metric] = true
				metrics = append(metrics, metric)
			}
		}
	}
	return metrics
}

// pptxGroupFindings reads a group of items with titles and severities as
// finding cards, returning the keys of its items without a title. A
// finding's other fields are formatted as a table cell would be.
func pptxGroupFindings(group *pptxRowGroup, location *time.Location) ([]pptxFinding, []string, bool) {
	metrics := map[string]bool{}
	for _, metric := range pptxGroupMetrics(group) {
		metrics[metric] = true
	}
	if !metrics["title"] || !metrics["severity"] {
		return nil, nil, false
	}
	var findings []pptxFinding
	var others []string
	for _, key := range group.Keys {
		item := group.Items[key]
		if strings.TrimSpace(item.Values["title"]) == "" {
			others = append(others, key)
			continue
		}
		finding := pptxFinding{Key: item.Key + pptxOccurrenceSuffix(item), Title: strings.TrimSpace(item.Values["title"]), Severity: strings.TrimSpace(item.Values["severity"])}
		finding.Tone = pptxSeverityTone(finding.Severity)
		var body []string
		for _, metric := range item.Metrics {
			if metric == "title" || metric == "severity" || pptxNoiseMetrics[metric] {
				continue
			}
			value := strings.TrimSpace(item.Values[metric])
			if value == "" {
				continue
			}
			value = pptxDisplayValue(value, location)
			if metric == "observed" || metric == "detail" || metric == "summary" {
				body = append(body, value)
			} else {
				body = append(body, pptxMeasureLabel(metric)+": "+value)
			}
		}
		finding.Body = strings.Join(body, "\n")
		findings = append(findings, finding)
	}
	return findings, others, true
}

// pptxRowNoun is what a table's rows are, by its item column's header, for
// the "N more … are in the CSV export" sentence.
func pptxRowNoun(header string) (one, many string) {
	lower := strings.ToLower(strings.TrimSpace(header))
	switch {
	case lower == "" || lower == "item":
		return "item", "items"
	case strings.Contains(lower, "time"):
		return "time point", "time points"
	case strings.Contains(lower, " ") || strings.HasSuffix(lower, "s"):
		return "row", "rows"
	}
	return lower, lower + "s"
}

// pptxTransposeItems and pptxTransposeMeasures: a group of at most this
// many items with more than this many measures reads better as one row per
// measure and one column per item.
const (
	pptxTransposeItems    = 3
	pptxTransposeMeasures = 8
)

// pptxPivotGroup pivots a group into one row per item: its constant
// columns become KEY POINTS, its status companions colour their columns,
// and long item names are shortened, names that would read the same are
// numbered, and the full names are returned for the speaker notes. A few
// items with many measures are transposed (a row per measure).
func pptxPivotGroup(group *pptxRowGroup, location *time.Location) (pptxTable, []pptxPoint, []string) {
	metrics := pptxGroupMetrics(group)
	present := map[string]bool{}
	for _, metric := range metrics {
		present[metric] = true
	}
	toneSource := map[string]string{}
	var points []pptxPoint
	var columns []string
	for _, metric := range metrics {
		if pptxNoiseMetrics[metric] {
			continue
		}
		// A "<x>_kind" / "<x>_status" companion colours <x>.
		if base, ok := pptxCompanionBase(metric, present); ok {
			if _, set := toneSource[base]; !set {
				toneSource[base] = metric
			}
			continue
		}
		values := map[string]bool{}
		empty := true
		for _, key := range group.Keys {
			value := strings.TrimSpace(group.Items[key].Values[metric])
			values[value] = true
			empty = empty && value == ""
		}
		if empty {
			continue
		}
		if len(values) == 1 && len(group.Keys) > 2 && !pptxStatusMetric(metric) {
			for value := range values {
				points = append(points, pptxPoint{Label: pptxMeasureLabel(metric), Text: pptxDisplayValue(value, location) + " (every row)"})
			}
			continue
		}
		columns = append(columns, metric)
	}
	header := pptxItemHeaders[group.Name]
	if header == "" {
		header = "Item"
	}
	// Item names: shortened, and numbered when two would read the same.
	names := make([]string, len(group.Keys))
	cuts := make([]bool, len(group.Keys))
	counts := map[string]int{}
	for index, key := range group.Keys {
		names[index], cuts[index] = pptxItemName(group.Items[key], location)
		counts[names[index]]++
	}
	numbered := map[string]int{}
	for index, key := range group.Keys {
		base := names[index]
		if counts[base] < 2 {
			continue
		}
		numbered[base]++
		names[index] = base + " #" + strconv.Itoa(numbered[base])
		cuts[index] = cuts[index] || group.Items[key].Key != base
	}
	var fullNames []string
	for index, key := range group.Keys {
		if cuts[index] {
			fullNames = append(fullNames, names[index]+" = "+group.Items[key].Key)
		}
	}
	tone := func(item *pptxRowItem, metric string) string {
		tone := ""
		if source, ok := toneSource[metric]; ok {
			tone = pptxValueTone(item.Values[source])
		}
		if tone == "" && pptxStatusMetric(metric) {
			tone = pptxValueTone(item.Values[metric])
		}
		return tone
	}
	table := pptxTable{Caption: pptxMeasureLabel(group.Name), Pack: true}
	if len(group.Keys) <= pptxTransposeItems && len(columns) > pptxTransposeMeasures {
		// A row per measure, a column per item.
		table.Columns, table.Numeric = []string{"Measure"}, []bool{false}
		table.RowNoun, table.RowsNoun = "measure", "measures"
		for index, key := range group.Keys {
			table.Columns = append(table.Columns, names[index])
			numeric := true
			for _, metric := range columns {
				numeric = numeric && !pptxStatusMetric(metric) && pptxLooksNumeric(group.Items[key].Values[metric])
			}
			table.Numeric = append(table.Numeric, numeric)
		}
		for _, metric := range columns {
			row := []string{pptxMeasureLabel(metric)}
			tones := []string{""}
			for _, key := range group.Keys {
				item := group.Items[key]
				row = append(row, pptxDisplayValue(item.Values[metric], location))
				tones = append(tones, tone(item, metric))
			}
			table.Rows = append(table.Rows, row)
			table.Tones = append(table.Tones, tones)
		}
	} else {
		table.Columns, table.Numeric = []string{header}, []bool{false}
		table.RowNoun, table.RowsNoun = pptxRowNoun(header)
		for _, metric := range columns {
			table.Columns = append(table.Columns, pptxMeasureLabel(metric))
			numeric := !pptxStatusMetric(metric)
			for _, key := range group.Keys {
				numeric = numeric && pptxLooksNumeric(group.Items[key].Values[metric])
			}
			table.Numeric = append(table.Numeric, numeric)
		}
		for index, key := range group.Keys {
			item := group.Items[key]
			row := []string{names[index]}
			tones := []string{""}
			for _, metric := range columns {
				row = append(row, pptxDisplayValue(item.Values[metric], location))
				tones = append(tones, tone(item, metric))
			}
			table.Rows = append(table.Rows, row)
			table.Tones = append(table.Tones, tones)
		}
	}
	if len(fullNames) > 0 {
		fullNames = append([]string{"Full names in " + table.Caption + ":"}, fullNames...)
	}
	return table, points, fullNames
}

// pptxCompanionBase says a measure is a status companion of another
// measure present ("result_kind" of "result").
func pptxCompanionBase(metric string, present map[string]bool) (string, bool) {
	for _, suffix := range []string{"_kind", "_status"} {
		if base, ok := strings.CutSuffix(metric, suffix); ok && base != "" && present[base] {
			return base, true
		}
	}
	return "", false
}

// pptxCompactLimit is the most short items a compact section holds.
const pptxCompactLimit = 5

// pptxCompactRunes is the longest item a compact section holds.
const pptxCompactRunes = 160

// pptxBlockIsCompact says a server block is small enough to share an "At a
// glance" slide: no figures, tables or findings, a few short items, and no
// pass/fail facts (those keep their own verdict slide).
func pptxBlockIsCompact(block pptxBlock) bool {
	if !block.Server || len(block.Figures)+len(block.Tables)+len(block.Findings) > 0 {
		return false
	}
	items := len(block.Facts) + len(block.Points) + len(block.Lines)
	if items == 0 || items > pptxCompactLimit {
		return false
	}
	for _, fact := range block.Facts {
		if fact.Tone == "good" || fact.Tone == "bad" {
			return false
		}
	}
	for _, point := range block.Points {
		if point.Tone == "good" || point.Tone == "bad" || utf8.RuneCountInString(pptxPointText(point)) > pptxCompactRunes {
			return false
		}
	}
	for _, line := range block.Lines {
		if utf8.RuneCountInString(line) > pptxCompactRunes {
			return false
		}
	}
	// Every item must fit its card at the narrowest card width, or one
	// would be cut off unseen.
	return pptxCompactCardHeight(pptxCompactCardFor(block), pptxCompactNarrowW) <= pptxCompactMaxH
}

// pptxCompactCard is one compact section on an "At a glance" slide.
type pptxCompactCard struct {
	Title string
	Items []pptxPoint
}

// pptxCompactCardFor is a compact block's card: its facts, points and
// lines as items.
func pptxCompactCardFor(block pptxBlock) pptxCompactCard {
	card := pptxCompactCard{Title: block.Title}
	for _, fact := range block.Facts {
		card.Items = append(card.Items, pptxPoint{Label: fact.Label, Text: fact.Value, Tone: fact.Tone})
	}
	card.Items = append(card.Items, block.Points...)
	for _, line := range block.Lines {
		card.Items = append(card.Items, pptxPoint{Text: line})
	}
	return card
}

// pptxCompactPerSlide is how many compact cards share a slide.
const pptxCompactPerSlide = 6

// pptxCompactSlides lays consecutive compact blocks out as cards, six a
// slide; each block's speaker notes follow under its title.
func pptxCompactSlides(blocks []pptxBlock) []pptxSlide {
	var slides []pptxSlide
	for start := 0; start < len(blocks); start += pptxCompactPerSlide {
		part := blocks[start:min(start+pptxCompactPerSlide, len(blocks))]
		slide := pptxSlide{Eyebrow: part[0].Eyebrow, Title: part[0].Title, Scope: part[0].Scope}
		if len(part) > 1 {
			slide.Title = "At a glance"
			var titles []string
			for _, block := range part {
				titles = append(titles, block.Title)
				if block.Eyebrow != slide.Eyebrow {
					slide.Eyebrow = "AT A GLANCE"
				}
			}
			slide.Subtitle = strings.Join(titles, " · ")
		}
		for _, block := range part {
			slide.Compact = append(slide.Compact, pptxCompactCardFor(block))
			if len(block.Notes) > 0 {
				if len(part) > 1 {
					slide.Notes = append(slide.Notes, block.Title+":")
				}
				slide.Notes = append(slide.Notes, block.Notes...)
			}
		}
		slides = append(slides, slide)
	}
	return slides
}

// pptxCamelWords splits a camelCase key into words ("avgResponseTime").
func pptxCamelWords(word string) []string {
	var words []string
	start := 0
	runes := []rune(word)
	for index := 1; index < len(runes); index++ {
		if unicode.IsUpper(runes[index]) && unicode.IsLower(runes[index-1]) {
			words = append(words, string(runes[start:index]))
			start = index
		}
	}
	return append(words, string(runes[start:]))
}

// pptxLooksNumeric says a value reads as a number (or is absent).
func pptxLooksNumeric(value string) bool {
	value = strings.TrimSpace(value)
	switch value {
	case "", "n/a", "-", "—":
		return true
	}
	_, err := strconv.ParseFloat(strings.ReplaceAll(value, ",", ""), 64)
	return err == nil
}
