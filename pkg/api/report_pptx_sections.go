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
// "Pass — near limit" reads as a pass.
func pptxValueTone(value string) string {
	if tone := pptxCellTone(value); tone != "" {
		return tone
	}
	lower := strings.ToLower(strings.TrimSpace(value))
	for prefix, tone := range map[string]string{"pass ": "good", "pass—": "good", "fail ": "bad", "fail—": "bad", "failed ": "bad"} {
		if strings.HasPrefix(lower, prefix) {
			return tone
		}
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
	Name  string
	Keys  []string
	Items map[string]*pptxRowItem
}

// pptxRowItem is one item's measures in first-seen order.
type pptxRowItem struct {
	Metrics []string
	Values  map[string]string
}

// pptxGroupRows groups rows by group then item, keeping first-seen order
// (a group's rows may be interleaved with another's).
func pptxGroupRows(rows []pptxCSVRow) []*pptxRowGroup {
	var groups []*pptxRowGroup
	byName := map[string]*pptxRowGroup{}
	for _, row := range rows {
		group, ok := byName[row.Group]
		if !ok {
			group = &pptxRowGroup{Name: row.Group, Items: map[string]*pptxRowItem{}}
			byName[row.Group] = group
			groups = append(groups, group)
		}
		item, ok := group.Items[row.Key]
		if !ok {
			item = &pptxRowItem{Values: map[string]string{}}
			group.Items[row.Key] = item
			group.Keys = append(group.Keys, row.Key)
		}
		if _, seen := item.Values[row.Metric]; !seen {
			item.Metrics = append(item.Metrics, row.Metric)
		}
		item.Values[row.Metric] = row.Value
	}
	return groups
}

// pptxFact is a labelled value with the metric it came from.
type pptxFact struct {
	Metric string
	Fact   SnapshotFact
}

// pptxShapeServerRows lays a server section's CSV rows into the block:
// stat cards, KEY POINTS, finding cards and pivoted tables.
func pptxShapeServerRows(block *pptxBlock, rows []pptxCSVRow, location *time.Location) {
	groups := pptxGroupRows(rows)
	var facts []pptxFact
	seen := map[string]bool{}
	addFact := func(metric, value string) {
		if pptxNoiseMetrics[metric] || strings.TrimSpace(value) == "" {
			return
		}
		fact := SnapshotFact{Label: pptxMeasureLabel(metric), Value: pptxDisplayValue(value, location)}
		if pptxStatusMetric(metric) {
			fact.Tone = pptxValueTone(value)
		}
		if seen[fact.Label+"\x00"+fact.Value] {
			return
		}
		seen[fact.Label+"\x00"+fact.Value] = true
		facts = append(facts, pptxFact{Metric: metric, Fact: fact})
	}
	tables := 0
	for _, group := range groups {
		if findings, others, ok := pptxGroupFindings(group); ok {
			block.Findings = append(block.Findings, findings...)
			// An item without a title (the group's summary) is facts.
			for _, key := range others {
				item := group.Items[key]
				for _, metric := range item.Metrics {
					addFact(metric, item.Values[metric])
				}
			}
			continue
		}
		if len(group.Keys) <= 1 {
			item := group.Items[group.Keys[0]]
			for _, metric := range item.Metrics {
				addFact(metric, item.Values[metric])
			}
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
	// Headline measures are stat cards; any other fact is a KEY POINT.
	used := map[int]bool{}
	var cards []SnapshotFact
	for _, concept := range pptxHeadlineConcepts {
		if len(cards) == pptxMaxStatCards {
			break
		}
	concept:
		for _, name := range concept {
			for index, fact := range facts {
				if !used[index] && strings.EqualFold(fact.Metric, name) && utf8.RuneCountInString(fact.Fact.Value) <= pptxCardValueRunes {
					used[index] = true
					cards = append(cards, fact.Fact)
					break concept
				}
			}
		}
	}
	var points []pptxPoint
	for index, fact := range facts {
		if !used[index] {
			points = append(points, pptxPoint{Label: fact.Fact.Label, Text: fact.Fact.Value, Tone: fact.Fact.Tone})
		}
	}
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
// finding cards, returning the keys of its items without a title.
func pptxGroupFindings(group *pptxRowGroup) ([]pptxFinding, []string, bool) {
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
		finding := pptxFinding{Key: key, Title: strings.TrimSpace(item.Values["title"]), Severity: strings.TrimSpace(item.Values["severity"])}
		finding.Tone = pptxSeverityTone(finding.Severity)
		var body []string
		for _, metric := range item.Metrics {
			switch metric {
			case "title", "severity":
				continue
			}
			value := strings.TrimSpace(item.Values[metric])
			if value == "" {
				continue
			}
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

// pptxPivotGroup pivots a group into one row per item: its constant
// columns become KEY POINTS, its status companions colour their columns,
// and long item names are shortened (their full names returned for the
// speaker notes).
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
	table := pptxTable{Caption: pptxMeasureLabel(group.Name), Columns: []string{header}, Numeric: []bool{false}, Pack: true}
	for _, metric := range columns {
		table.Columns = append(table.Columns, pptxMeasureLabel(metric))
		numeric := !pptxStatusMetric(metric)
		for _, key := range group.Keys {
			numeric = numeric && pptxLooksNumeric(group.Items[key].Values[metric])
		}
		table.Numeric = append(table.Numeric, numeric)
	}
	var fullNames []string
	for _, key := range group.Keys {
		item := group.Items[key]
		name, cut := pptxDisplayName(key)
		if moment, err := time.Parse(time.RFC3339, strings.TrimSpace(key)); err == nil {
			// A time key is stated in the report's zone (the export time
			// rule).
			name, cut = formatReportDateTimeIn(moment, location), false
		}
		if cut {
			fullNames = append(fullNames, name+" = "+key)
		}
		row := []string{name}
		tones := []string{""}
		for _, metric := range columns {
			value := item.Values[metric]
			row = append(row, pptxDisplayValue(value, location))
			tone := ""
			if source, ok := toneSource[metric]; ok {
				tone = pptxValueTone(item.Values[source])
			}
			if tone == "" && pptxStatusMetric(metric) {
				tone = pptxValueTone(value)
			}
			tones = append(tones, tone)
		}
		table.Rows = append(table.Rows, row)
		table.Tones = append(table.Tones, tones)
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
	return true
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
