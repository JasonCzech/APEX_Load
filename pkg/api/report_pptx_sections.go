package api

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/rca"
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
	// Notes repeat a hypothesis whole in the speaker notes: its card shows
	// what fits.
	Notes []string
}

// pptxSectionFamilies group server sections under eyebrows.
var pptxSectionFamilies = map[string]string{}

func init() {
	for family, ids := range map[string][]string{
		"VERDICT":          {"verdict", "official_outcome", "executive_overview", "technical_overview", "baseline_comparison", "risk_summary", "rca", "root_cause", "recommendations", "signoff", "release_trend", reportSectionInsights, reportSectionTargets},
		"PERFORMANCE":      {"sla_rollup", "sla_detail", reportSectionGoalAttainment, "graphs", "actions", "network_phases", "time_anatomy", "llm_performance", "summary_timeline", "browser", reportSectionDeviceExperience, "soap", reportSectionLatencyDistribution, reportSectionPhasesTimeline, reportSectionLoadImpact, reportSectionScalability},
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
	"summary_timeline":    "Time",
	"kpi_breakdown_group": "Group", "kpi_breakdown_transaction": "Transaction",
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
// a read failure or an unknown status ("Failed to read", "Unknown", "Fail
// (unknown)") has no tone, and "Pass rate below target" is not a pass. The
// unknown words count only as the value's first words or its parenthesised
// qualifier: "Not ready" is not "not read", and "Fail — 3 unknown
// transactions" is a failure.
func pptxValueTone(value string) string {
	lower := strings.ToLower(strings.TrimSpace(value))
	for _, unknown := range []string{"unknown", "failed to read", "could not read", "read failed", "not read", "unavailable", "not assessed"} {
		if pptxHasLeadingWords(lower, unknown) || strings.Contains(lower, "("+unknown+")") {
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

// pptxHasLeadingWords says text starts with words, ending at a word
// boundary ("not read" starts "not read: 2", not "not ready").
func pptxHasLeadingWords(text, words string) bool {
	rest, ok := strings.CutPrefix(text, words)
	if !ok {
		return false
	}
	next, _ := utf8.DecodeRuneInString(rest)
	return rest == "" || !(unicode.IsLetter(next) || unicode.IsDigit(next))
}

// pptxStatusMetric says a measure is a status whose value has a tone.
func pptxStatusMetric(metric string) bool {
	switch strings.ToLower(metric) {
	case "status", "outcome", "result", "verdict", "result_status", "result_kind", "compliant", "sla_breached", "regressed":
		return true
	}
	return false
}

// pptxStatusTone is a status measure's tone: a boolean status by the
// measure's polarity (an SLA breach or a regression is bad, compliance
// good and its absence bad; no breach or regression is not itself a pass,
// so it has no tone), any other value by its words (pptxValueTone).
func pptxStatusTone(metric, value string) string {
	switch strings.TrimSpace(value) {
	case "true", "false":
		yes := strings.TrimSpace(value) == "true"
		switch strings.ToLower(metric) {
		case "sla_breached", "regressed":
			if yes {
				return "bad"
			}
			return ""
		case "compliant":
			if yes {
				return "good"
			}
			return "bad"
		}
	}
	return pptxValueTone(value)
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
// (a group's rows may be interleaved with another's). A key's rows are read
// in runs (consecutive rows of the group with that key): a run that brings
// back a measure the key's latest item already has is a new occurrence as a
// whole, so a second result set written in another measure order does not
// leave its first rows on the first occurrence; within a run, a measure
// that repeats starts a new occurrence too.
func pptxGroupRows(rows []pptxCSVRow) []*pptxRowGroup {
	type run struct {
		key  string
		rows []pptxCSVRow
	}
	var groups []*pptxRowGroup
	byName := map[string]*pptxRowGroup{}
	runs := map[string][]*run{}
	for _, row := range rows {
		if _, ok := byName[row.Group]; !ok {
			group := &pptxRowGroup{Name: row.Group, Items: map[string]*pptxRowItem{}}
			byName[row.Group] = group
			groups = append(groups, group)
		}
		groupRuns := runs[row.Group]
		if len(groupRuns) == 0 || groupRuns[len(groupRuns)-1].key != row.Key {
			groupRuns = append(groupRuns, &run{key: row.Key})
			runs[row.Group] = groupRuns
		}
		last := groupRuns[len(groupRuns)-1]
		last.rows = append(last.rows, row)
	}
	for _, group := range groups {
		latest := map[string]*pptxRowItem{}
		start := func(key string) *pptxRowItem {
			occurrence := 1
			if previous := latest[key]; previous != nil {
				occurrence = previous.Occurrence + 1
			}
			id := key
			if occurrence > 1 {
				id += string(rune(0)) + strconv.Itoa(occurrence)
			}
			item := &pptxRowItem{Key: key, Occurrence: occurrence, Values: map[string]string{}}
			group.Items[id] = item
			group.Keys = append(group.Keys, id)
			latest[key] = item
			return item
		}
		for _, run := range runs[group.Name] {
			item := latest[run.key]
			if item != nil {
				for _, row := range run.rows {
					if _, repeated := item.Values[row.Metric]; repeated {
						item = nil
						break
					}
				}
			}
			if item == nil {
				item = start(run.key)
			}
			for _, row := range run.rows {
				if _, repeated := item.Values[row.Metric]; repeated {
					item = start(run.key)
				}
				item.Metrics = append(item.Metrics, row.Metric)
				item.Values[row.Metric] = row.Value
			}
		}
		for _, item := range group.Items {
			if pptxHypothesisItem(item) {
				item.Metrics = pptxHypothesisMetricOrder(item.Metrics)
			}
		}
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

// pptxItemKeyLabels name a group's machine keys: the release trend's run
// and its baseline as the HTML table's "This run" and "Prior run", and the
// network-phase section's own rows beside its per-action rows (whose keys
// are names, kept as written).
var pptxItemKeyLabels = map[string]map[string]string{
	"release_trend":  {"current": "This run", "baseline": "Prior run"},
	"network_phases": {"overall": "Overall", "http_version_mix": "HTTP version mix", "http3_preflight": "HTTP/3 preflight"},
}

// pptxItemKeyPrefixes name a group's machine key prefixes
// ("host_network:controller" reads "Host network · controller").
var pptxItemKeyPrefixes = map[string]map[string]string{
	"network_phases": {"host_network:": "Host network", "http3_preflight:": "HTTP/3 preflight"},
}

// pptxItemOrder puts a group's machine keys in the order the HTML reads
// them: the release trend's prior run before this run.
var pptxItemOrder = map[string][]string{"release_trend": {"baseline", "current"}}

// pptxOrderKeys orders a group's item ids by pptxItemOrder; other items
// keep their places after the ordered ones' first place.
func pptxOrderKeys(group *pptxRowGroup, keys []string) []string {
	order := pptxItemOrder[group.Name]
	if len(order) == 0 {
		return keys
	}
	rank := map[string]int{}
	for index, key := range order {
		rank[key] = index + 1
	}
	var ranked []string
	slot := -1
	out := make([]string, 0, len(keys))
	for _, id := range keys {
		if rank[group.Items[id].Key] > 0 {
			if slot < 0 {
				slot = len(out)
			}
			ranked = append(ranked, id)
			continue
		}
		out = append(out, id)
	}
	if slot < 0 {
		return keys
	}
	// Stable by rank, so occurrences keep their order.
	sort.SliceStable(ranked, func(i, j int) bool { return rank[group.Items[ranked[i]].Key] < rank[group.Items[ranked[j]].Key] })
	ordered := append(append(append(make([]string, 0, len(keys)), out[:slot]...), ranked...), out[slot:]...)
	return ordered
}

// pptxPopulationLabel names a metric-population token as the HTML and PDF
// exports name it in the same section (reportPopulationLabel: "Requests /
// actions", "Named transactions", "Unclassified legacy records"; the KPI
// set's script-only population "Transactions"). The page's collapsed
// choices (Requests, Transactions, All recorded rows) name only the KPI
// set, through its own label. ok is false for any other value
// ("archive_records" is the archive-records overview's).
func pptxPopulationLabel(token string) (string, bool) {
	switch token {
	case reportKPIPopulationAction, reportKPIPopulationTransaction, reportKPIPopulationUnknown:
		return reportPopulationLabel(token), true
	case reportKPIPopulationScript:
		return "Transactions", true
	}
	return "", false
}

// pptxReleaseTrendPopulationLabel is a release trend's metric population
// as the PDF states it (the HTML's words): named transaction attempts, or
// legacy archive records for any other value.
func pptxReleaseTrendPopulationLabel(token string) string {
	if token == reportKPIPopulationTransaction {
		return "Named transaction attempts"
	}
	return "Unknown (legacy archive records)"
}

// pptxLabelPopulations names the populations in a section's rows as the
// HTML and PDF of that section do: the metric populations' keys, a release
// trend's metric population, and every other population or
// metric_population value. The KPI group keeps its raw rows (its caption
// states its label).
func pptxLabelPopulations(rows []pptxCSVRow) []pptxCSVRow {
	out := make([]pptxCSVRow, len(rows))
	for index, row := range rows {
		switch {
		case row.Group == pptxKPIGroup:
		case row.Group == "release_trend" && row.Metric == "metric_population" && strings.TrimSpace(row.Value) != "":
			row.Value = pptxReleaseTrendPopulationLabel(strings.TrimSpace(row.Value))
		default:
			if row.Group == "metric_populations" {
				if label, ok := pptxPopulationLabel(strings.TrimSpace(row.Key)); ok {
					row.Key = label
				}
			}
			if row.Metric == "population" || row.Metric == "metric_population" {
				if label, ok := pptxPopulationLabel(strings.TrimSpace(row.Value)); ok {
					row.Value = label
				}
			}
		}
		out[index] = row
	}
	return out
}

// pptxItemName is an item's name in a deck table and whether it was
// shortened: a time key in the report's zone, key "" (a group's own row
// beside named ones) as "Summary", a group's known machine key in words, a
// machine key of a group whose keys are not names ("current") in words, a
// long name shortened, and a repeat numbered.
func pptxItemName(group string, item *pptxRowItem, location *time.Location) (string, bool) {
	key := strings.TrimSpace(item.Key)
	name, cut := pptxDisplayName(item.Key)
	prefixLabel, prefixRest := "", ""
	for prefix, label := range pptxItemKeyPrefixes[group] {
		if rest, ok := strings.CutPrefix(key, prefix); ok && rest != "" {
			prefixLabel, prefixRest = label, rest
		}
	}
	if moment, err := time.Parse(time.RFC3339, key); err == nil {
		// A time key is stated in the report's zone (the export time rule).
		name, cut = formatReportDateTimeIn(moment, location), false
	} else if key == "" {
		name, cut = "Summary", false
	} else if label, ok := pptxItemKeyLabels[group][key]; ok {
		name, cut = label, false
	} else if prefixLabel != "" {
		name, cut = pptxDisplayName(prefixRest)
		name = prefixLabel + " · " + name
	} else if pptxItemHeaders[group] == "" && pptxTokenPattern.MatchString(key) {
		// A group with an item header keys its rows by names (transactions,
		// errors), which are kept as written.
		name, cut = reportTokenLabel(key), false
	}
	return name + pptxOccurrenceSuffix(item), cut
}

// pptxItemFullName is an item's key for the speaker notes: a time key in
// the report's zone to the fraction of a second it was written with, any
// other key as written; a repeat says which occurrence it is, so it never
// reads as a key literally written "A (2)".
func pptxItemFullName(item *pptxRowItem, location *time.Location) string {
	occurrence := ""
	if item.Occurrence > 1 {
		occurrence = " (occurrence " + strconv.Itoa(item.Occurrence) + ")"
	}
	moment, err := time.Parse(time.RFC3339, strings.TrimSpace(item.Key))
	if err != nil {
		return item.Key + occurrence
	}
	if location == nil {
		location = time.UTC
	}
	return moment.In(location).Format("Jan 2, 2006, 3:04:05.999999999 PM") + " " + reportZoneAbbreviation(location, moment) + occurrence
}

// pptxItemNames names a group's items for the deck (pptxItemName), each id
// to its name: names that would read the same are numbered, a number is
// never a name another item already reads, and cut marks a name that is
// not the item's key as written (its full name belongs in the notes).
func pptxItemNames(group *pptxRowGroup, location *time.Location) (names map[string]string, cut map[string]bool) {
	names, cut = map[string]string{}, map[string]bool{}
	counts := map[string]int{}
	taken := map[string]bool{}
	for _, id := range group.Keys {
		names[id], cut[id] = pptxItemName(group.Name, group.Items[id], location)
		counts[names[id]]++
		taken[names[id]] = true
	}
	numbered := map[string]int{}
	for _, id := range group.Keys {
		base := names[id]
		if counts[base] < 2 {
			continue
		}
		number := numbered[base]
		candidate := ""
		for {
			number++
			candidate = base + " #" + strconv.Itoa(number)
			if !taken[candidate] {
				break
			}
		}
		numbered[base] = number
		taken[candidate] = true
		// A numbered name is never the key as written ("A (2) #1" is the
		// key "A (2)"), so its full name is always noted.
		names[id] = candidate
		cut[id] = true
	}
	return names, cut
}

// pptxFact is a labelled value with the group and metric it came from.
type pptxFact struct {
	Group  string
	Metric string
	Raw    string
	Fact   SnapshotFact
	// Record marks a fact of a key-named record (a release trend's run, a
	// titleless item beside findings): it is a KEY POINT, never a stat
	// card, since a card's label would not say whose figure it is.
	Record bool
}

// pptxKPIGroup is the group of the report's own population's headline
// numbers (csvKPIRows): the dashboard's KPI tiles.
const pptxKPIGroup = "kpis"

// pptxKPIScopeWholeRun is the scope the KPI caption names for a report of
// the whole run (the HTML overview's "Headline metrics: <label> · whole
// run"); a scoped report's caption names its filtered window instead.
const pptxKPIScopeWholeRun = "whole run"

// pptxKPISet reads the KPI group's facts back into the KPI set csvKPIRows
// wrote them from, so the cards are the set's own tiles: the same labels,
// the same throughput choice (ThroughputTile) and the same formatting
// (formatReportMetric) as the other formats. positions maps each KPI's
// id, and "label", "population", "count", each "<id>_target" and each
// "<id>_percentile_source", to its fact.
func pptxKPISet(facts []pptxFact) (ReportKPISet, map[string]int) {
	var set ReportKPISet
	positions := map[string]int{}
	parse := func(raw string) *float64 {
		value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return nil
		}
		return reportKPIFloat(value)
	}
	sources := map[string]string{}
	targets := map[string]*float64{}
	for position, fact := range facts {
		if fact.Group != pptxKPIGroup {
			continue
		}
		switch fact.Metric {
		case "label":
			set.Label, positions["label"] = fact.Raw, position
			continue
		case "population":
			set.Population, positions["population"] = fact.Raw, position
			continue
		case "count", "errors":
			value := parse(fact.Raw)
			if value == nil {
				continue
			}
			if fact.Metric == "count" {
				set.Count, positions["count"] = int64(*value), position
			} else {
				set.Errors = int64(*value)
			}
			continue
		}
		if id, ok := strings.CutSuffix(fact.Metric, "_percentile_source"); ok {
			sources[id], positions[fact.Metric] = fact.Raw, position
			continue
		}
		if id, ok := strings.CutSuffix(fact.Metric, "_target"); ok {
			targets[id], positions[fact.Metric] = parse(fact.Raw), position
			continue
		}
		// A KPI with no value is kept: its tile reads "—", as the HTML's.
		kpi := reportVocabularyKPI(fact.Metric, parse(fact.Raw))
		if kpi.Label == "" {
			continue
		}
		if fact.Metric == reportKPIThroughputGoal {
			kpi.Label = reportKPIThroughputGoalLabel
		}
		set.KPIs = append(set.KPIs, kpi)
		positions[fact.Metric] = position
	}
	for index := range set.KPIs {
		kpi := &set.KPIs[index]
		if source := sources[kpi.ID]; source != "" {
			// The builder's rule: a quality with a description is
			// approximate; "exact" and an unknown word are not.
			kpi.PercentileSource, kpi.Approximate = source, reportPercentileQualityDescription(source) != ""
		}
		kpi.Target = targets[kpi.ID]
	}
	return set, positions
}

// pptxKPIFact says a KPI group measure is one of the set's tiles (a value
// the HTML shows as "—" when empty), not its label, count or errors.
func pptxKPIFact(metric string) bool {
	switch metric {
	case "label", "population", "count", "errors":
		return false
	}
	return reportVocabularyKPI(metric, nil).Label != ""
}

// pptxKPICards are the KPI set's cards in the HTML executive overview's
// tile order: the throughput tile the set shows (the goal against its
// target on a goal run, else the peak), P95 (marked "≈" when approximate),
// error rate and peak VUsers. Every other tile's fact (average, P99) is
// rewritten as its tile reads ("≈ 1,444 ms", "—" when empty) and stays a
// KEY POINT, as does the count. The caption states the set's label, so the
// label and population facts are marked used; used marks the facts the
// cards show.
func pptxKPICards(facts []pptxFact, used map[int]bool) ([]SnapshotFact, string) {
	set, positions := pptxKPISet(facts)
	tileText := func(tile reportKPITile) string {
		if tile.Quality != "" {
			return "≈ " + tile.Value
		}
		return tile.Value
	}
	for _, kpi := range set.KPIs {
		if position, ok := positions[kpi.ID]; ok {
			tile := kpi.tile()
			facts[position].Fact.Label, facts[position].Fact.Value = tile.Label, tileText(tile)
		}
	}
	var cards []SnapshotFact
	add := func(card SnapshotFact, ids ...string) {
		if utf8.RuneCountInString(card.Value) > pptxCardValueRunes {
			return
		}
		for _, id := range ids {
			if position, ok := positions[id]; ok {
				used[position] = true
			}
		}
		cards = append(cards, card)
	}
	has := func(id string) bool {
		_, ok := positions[id]
		return ok
	}
	if tile := set.ThroughputTile(); has(tile.ID) {
		add(SnapshotFact{Label: tile.Label, Value: tile.Value}, tile.ID, tile.ID+"_target")
	}
	if has(reportKPIP95) {
		tile := set.Tile(reportKPIP95)
		add(SnapshotFact{Label: tile.Label, Value: tileText(tile)}, reportKPIP95)
	}
	if has(reportKPIErrorRate) {
		tile := set.Tile(reportKPIErrorRate)
		card := SnapshotFact{Label: tile.Label, Value: tile.Value}
		if tile.Warn {
			card.Tone = "warn"
		}
		add(card, reportKPIErrorRate)
	}
	if has(reportKPIVUsersPeak) {
		tile := set.Tile(reportKPIVUsersPeak)
		add(SnapshotFact{Label: tile.Label, Value: tile.Value}, reportKPIVUsersPeak)
	}
	caption := ""
	if label := strings.TrimSpace(set.Label); label != "" && len(cards) > 0 {
		// The caption states the set's label (its population's name), so
		// the label and population points are dropped.
		caption = "Headline metrics: " + label + " · " + pptxKPIScopeWholeRun
		for _, id := range []string{"label", "population"} {
			if position, ok := positions[id]; ok {
				used[position] = true
			}
		}
	} else if position, ok := positions["population"]; ok {
		// No caption: the population point names the set as its caption
		// would (the set's label), else in the shared words; the label
		// point would repeat it.
		if label := strings.TrimSpace(set.Label); label != "" {
			facts[position].Fact.Value = label
			if labelAt, ok := positions["label"]; ok {
				used[labelAt] = true
			}
		} else if label, ok := pptxPopulationLabel(set.Population); ok {
			facts[position].Fact.Value = label
		}
	}
	// A percentile's source is the "≈" its tile and point already carry.
	for id, position := range positions {
		if strings.HasSuffix(id, "_percentile_source") {
			used[position] = true
		}
	}
	return cards, caption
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

// pptxFillRatio is the least share of a pivot's cells that must hold a
// value; a sparser pivot (items that mostly do not share measures) reads
// better as facts.
const pptxFillRatio = 0.5

// pptxShapeServerRows lays a server section's CSV rows into the block:
// stat cards, KEY POINTS, finding cards and pivoted tables. Stat cards come
// from one group only, so one card row never mixes two populations: the KPI
// group (the dashboard's tiles, captioned with what they count) when there
// is one, else the first group with a headline measure. When facts come
// from several groups each KEY POINT names its group ("Archive records ·
// Errors"). Within a group, an item that shares no measure with any other
// (a release's own summary beside its runs) is a record of its own: its
// measures are facts, named by its key, and only the items that share
// measures are pivoted; a record of "<x>_delta" measures beside a pivot of
// at most three items is the pivot's "Change" column. A key-named record's
// facts are KEY POINTS, never stat cards. Populations are named as the
// HTML and PDF name them (pptxLabelPopulations).
func pptxShapeServerRows(block *pptxBlock, rows []pptxCSVRow, location *time.Location) {
	rows = pptxReleaseTrendRows(block, rows, location)
	groups := pptxGroupRows(pptxLabelPopulations(rows))
	var facts []pptxFact
	seen := map[string]bool{}
	addFact := func(group, prefix, metric, value string) {
		empty := strings.TrimSpace(value) == ""
		if pptxNoiseMetrics[metric] || (empty && !(group == pptxKPIGroup && pptxKPIFact(metric))) {
			// A KPI tile with no value stays: it reads "—", as the HTML's.
			return
		}
		fact := SnapshotFact{Label: prefix + pptxMeasureLabel(metric), Value: pptxDisplayValue(value, location)}
		if pptxStatusMetric(metric) {
			fact.Tone = pptxStatusTone(metric, value)
		}
		// Within a group only: two groups' equal figures are two
		// populations' figures.
		dedupe := group + "\x00" + fact.Label + "\x00" + fact.Value
		if seen[dedupe] {
			return
		}
		seen[dedupe] = true
		facts = append(facts, pptxFact{Group: group, Metric: metric, Raw: strings.TrimSpace(value), Fact: fact, Record: prefix != ""})
	}
	addPivotPoints := func(group *pptxRowGroup, points []pptxPoint) {
		if len(groups) > 1 {
			// A constant column's point names its table when the section
			// has several ("Metric populations · Errors — 0 (every row)").
			// An unnamed sentence (the group's own) is named by its table.
			caption := pptxMeasureLabel(group.Name)
			for index := range points {
				if points[index].Label != "" {
					points[index].Label = caption + " · " + points[index].Label
				} else {
					points[index].Label = caption
				}
			}
		}
		block.Points = append(block.Points, points...)
	}
	// loneNames are the names of the lone named items whose facts are
	// unprefixed (by group): the stat cards' caption, or their KEY POINTS'
	// name when they are not cards.
	loneNames := map[string]string{}
	tables := 0
	for _, group := range groups {
		// One naming for the group's table rows and record prefixes, so two
		// names that shorten alike are numbered wherever they are shown.
		names, cuts := pptxItemNames(group, location)
		shown := map[string]bool{}
		itemFacts := func(key string, named bool, skip map[string]bool) {
			item := group.Items[key]
			prefix := ""
			if named && (strings.TrimSpace(item.Key) != "" || item.Occurrence > 1) {
				// A titleless item beside finding cards, or a record beside
				// others, keeps its name; key "" (the group's own) needs none.
				prefix = names[key] + " · "
				shown[key] = true
			}
			for _, metric := range item.Metrics {
				if !skip[metric] {
					addFact(group.Name, prefix, metric, item.Values[metric])
				}
			}
		}
		pivotGroup := func() {
			if len(group.Keys) <= 1 {
				key := group.Keys[0]
				itemKey := strings.TrimSpace(group.Items[key].Key)
				if _, machine := pptxItemKeyLabels[group.Name][itemKey]; machine {
					// A machine key ("current") is a record: its facts are
					// KEY POINTS named by it, never stat cards.
					itemFacts(key, true, nil)
					return
				}
				if pptxItemHeaders[group.Name] != "" && itemKey != "" {
					// A lone item of a group whose items are named (one
					// transaction's SLA, one metric population) can be stat
					// cards, as the HTML's one-row table: its facts stay
					// unprefixed and its name is their caption (or names
					// its KEY POINTS when they are not cards).
					loneNames[group.Name] = names[key]
					shown[key] = true
				}
				itemFacts(key, false, nil)
				return
			}
			shared, isolated := pptxSplitByOverlap(group)
			if len(shared) == 0 {
				for _, key := range isolated {
					itemFacts(key, true, nil)
				}
				return
			}
			pivot := &pptxRowGroup{Name: group.Name, Keys: pptxOrderKeys(group, shared), Items: group.Items}
			// A delta record beside a pivot of a few items is its Change
			// column; any measure that does not map stays a fact.
			changes := map[string]string{}
			consumed := map[string]map[string]bool{}
			if len(shared) <= pptxTransposeItems {
				for _, key := range isolated {
					mapped, used := pptxDeltaChanges(pivot, group.Items[key], location)
					for metric, text := range mapped {
						if _, taken := changes[metric]; !taken {
							changes[metric] = text
						}
					}
					consumed[key] = used
				}
			}
			if metrics := pptxGroupMetrics(pivot); len(metrics) == 1 && len(changes) == 0 {
				// One measure an item: short values are a two-column table,
				// sentences KEY POINTS.
				long := false
				for _, key := range pivot.Keys {
					long = long || utf8.RuneCountInString(pivot.Items[key].Values[metrics[0]]) > pptxCardValueRunes
				}
				if long {
					for _, key := range isolated {
						itemFacts(key, true, nil)
					}
					var points []pptxPoint
					for _, key := range pivot.Keys {
						if value := strings.TrimSpace(pivot.Items[key].Values[metrics[0]]); value != "" {
							// Each sentence says whose it is.
							point := pptxPoint{Text: value}
							if item := pivot.Items[key]; strings.TrimSpace(item.Key) != "" || item.Occurrence > 1 {
								point.Label = names[key]
								shown[key] = true
							}
							points = append(points, point)
						}
					}
					// Named by the group too when the section has several.
					addPivotPoints(group, points)
					return
				}
			}
			table, points, ok := pptxPivotGroup(pivot, location, changes, names)
			if !ok {
				// Too sparse for a table: each item's measures are facts,
				// a delta record's included (its changes have no column).
				for _, key := range isolated {
					itemFacts(key, true, nil)
				}
				for _, key := range pivot.Keys {
					itemFacts(key, true, nil)
				}
				return
			}
			for _, key := range isolated {
				itemFacts(key, true, consumed[key])
			}
			for _, key := range pivot.Keys {
				shown[key] = true
			}
			addPivotPoints(group, points)
			if len(table.Rows) > 0 {
				block.Tables = append(block.Tables, table)
				tables++
			}
		}
		if findings, others, ok := pptxGroupFindings(group, location); ok {
			block.Findings = append(block.Findings, findings...)
			// An item without a title (the group's summary) is facts.
			for _, key := range others {
				itemFacts(key, true, nil)
			}
		} else {
			pivotGroup()
		}
		// The full names of the shortened or numbered names shown.
		var fullNames []string
		for _, key := range group.Keys {
			if shown[key] && cuts[key] {
				fullNames = append(fullNames, names[key]+" = "+pptxItemFullName(group.Items[key], location))
			}
		}
		if len(fullNames) > 0 {
			block.Notes = append(block.Notes, "Full names in "+pptxMeasureLabel(group.Name)+":")
			block.Notes = append(block.Notes, fullNames...)
		}
	}
	if tables < 2 && len(block.Tables) == 1 && len(groups) == 1 {
		block.Tables[0].Caption = ""
	}
	// Stat cards come from the KPI group, else the first group with a
	// headline measure of its own (not a key-named record's: a run's figures
	// as cards would sit beside the headline's as if they were its own).
	cardGroup := ""
	for _, fact := range facts {
		if fact.Group == pptxKPIGroup {
			cardGroup = pptxKPIGroup
			break
		}
	}
	headline := func(fact pptxFact) bool {
		if fact.Record {
			return false
		}
		for _, concept := range pptxHeadlineConcepts {
			for _, name := range concept {
				if strings.EqualFold(fact.Metric, name) {
					return true
				}
			}
		}
		return false
	}
	if cardGroup == "" {
		for _, fact := range facts {
			if headline(fact) {
				cardGroup = fact.Group
				break
			}
		}
	}
	used := map[int]bool{}
	var cards []SnapshotFact
	if cardGroup == pptxKPIGroup {
		// The report's own population, as the dashboard's tiles.
		cards, block.FactsCaption = pptxKPICards(facts, used)
	} else if cardGroup != "" {
		// Headline measures are stat cards; any other fact is a KEY POINT.
		for _, concept := range pptxHeadlineConcepts {
			if len(cards) == pptxMaxStatCards {
				break
			}
		concept:
			for _, name := range concept {
				for index, fact := range facts {
					if !used[index] && fact.Group == cardGroup && headline(fact) && strings.EqualFold(fact.Metric, name) && utf8.RuneCountInString(fact.Fact.Value) <= pptxCardValueRunes {
						used[index] = true
						cards = append(cards, fact.Fact)
						break concept
					}
				}
			}
		}
		// The population the cards count is their caption.
		for index, fact := range facts {
			if len(cards) == 0 || fact.Group != cardGroup || fact.Record || used[index] {
				continue
			}
			if fact.Metric == "population" || fact.Metric == "metric_population" {
				block.FactsCaption = pptxMeasureLabel(fact.Metric) + ": " + fact.Fact.Value
				used[index] = true
				break
			}
		}
		// A lone named item's cards are captioned with its name.
		if name := loneNames[cardGroup]; name != "" && len(cards) > 0 {
			block.FactsCaption = strings.TrimSuffix(name+" · "+block.FactsCaption, " · ")
		}
	}
	// A lone named item's facts that are not under its captioned cards are
	// KEY POINTS named by it.
	captioned := cardGroup != "" && len(cards) > 0 && loneNames[cardGroup] != ""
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
			if name := loneNames[fact.Group]; name != "" && !(captioned && fact.Group == cardGroup) {
				label = name + " · " + label
			}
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

// pptxReleaseTrendNoBaselineNote is the HTML's sentence for a release trend
// with no prior run, when the trend carries no note of its own.
const pptxReleaseTrendNoBaselineNote = "First archived run for this release; no prior run to compare against."

// pptxReleaseTrendRows reads a release trend as the HTML and PDF do. The
// release is named by its name, else its ID (never both), and its metric
// population is always stated: a trend with no population (legacy points,
// which the CSV omits) reads "Unknown (legacy archive records)". With no
// prior run (has_baseline false) it is the release, the metric
// population, the run count and the note: a trend, a regression flag or
// "has baseline" measured against no prior run would read as a flat trend
// or a passed comparison, so they are dropped; the run's own measures,
// which those formats do not show, are the speaker notes. With a prior run
// the trajectory facts keep their labels, which say they span the release
// (pptxMeasureLabels). Any other rows are returned as they are.
func pptxReleaseTrendRows(block *pptxBlock, rows []pptxCSVRow, location *time.Location) []pptxCSVRow {
	noBaseline, named, populated := false, false, false
	for _, row := range rows {
		if row.Group != "release_trend" || strings.TrimSpace(row.Key) != "" {
			continue
		}
		switch row.Metric {
		case "has_baseline":
			noBaseline = strings.TrimSpace(row.Value) == "false"
		case "release_name":
			named = strings.TrimSpace(row.Value) != ""
		case "metric_population":
			populated = strings.TrimSpace(row.Value) != ""
		}
	}
	kept := make([]pptxCSVRow, 0, len(rows)+1)
	var measures []string
	release, placed := false, populated
	for _, row := range rows {
		if row.Group != "release_trend" {
			kept = append(kept, row)
			continue
		}
		if key := strings.TrimSpace(row.Key); key != "" {
			if !noBaseline {
				kept = append(kept, row)
				continue
			}
			value := strings.TrimSpace(row.Value)
			if value == "" || pptxNoiseMetrics[row.Metric] {
				continue
			}
			name := key
			if label, ok := pptxItemKeyLabels["release_trend"][key]; ok {
				name = label
			}
			measures = append(measures, pptxPointText(pptxPoint{Label: name + " · " + pptxMeasureLabel(row.Metric), Text: pptxDisplayValue(value, location)}))
			continue
		}
		release = true
		switch row.Metric {
		case "release_id":
			if named {
				continue
			}
		case "release_name":
		case "metric_population":
			if !populated {
				continue
			}
		case "has_baseline", "regressed", "regressions", "avg_response_trend_pct", "error_pct_trend":
			if noBaseline {
				continue
			}
		}
		if !placed && row.Metric != "release_id" && row.Metric != "release_name" {
			// The population follows the release's name, as the PDF's.
			kept = append(kept, pptxCSVRow{Group: "release_trend", Metric: "metric_population", Value: pptxReleaseTrendPopulationLabel("")})
			placed = true
		}
		kept = append(kept, row)
	}
	if release && !placed {
		kept = append(kept, pptxCSVRow{Group: "release_trend", Metric: "metric_population", Value: pptxReleaseTrendPopulationLabel("")})
	}
	if noBaseline && len(block.Lines) == 0 {
		// The section's note rows are already its lines (pptxBlockForSection).
		block.Lines = append(block.Lines, pptxReleaseTrendNoBaselineNote)
	}
	if len(measures) > 0 {
		block.Notes = append(block.Notes, "Run measures (in the CSV export; the HTML and PDF show none without a prior run):")
		block.Notes = append(block.Notes, measures...)
	}
	return kept
}

// pptxSplitByOverlap splits a group's items into those that share a
// measure (with a value) with another item and those that share none, each
// in first-seen order.
func pptxSplitByOverlap(group *pptxRowGroup) (shared, isolated []string) {
	measures := make([][]string, len(group.Keys))
	count := map[string]int{}
	for index, key := range group.Keys {
		item := group.Items[key]
		for _, metric := range item.Metrics {
			if pptxNoiseMetrics[metric] || strings.TrimSpace(item.Values[metric]) == "" {
				continue
			}
			measures[index] = append(measures[index], metric)
			count[metric]++
		}
	}
	for index, key := range group.Keys {
		sharing := false
		for _, metric := range measures[index] {
			sharing = sharing || count[metric] > 1
		}
		if sharing {
			shared = append(shared, key)
		} else {
			isolated = append(isolated, key)
		}
	}
	return shared, isolated
}

// pptxDeltaUnits are the unit suffixes a bare "<x>_delta" maps through:
// completeness_delta is the change of completeness_pct.
var pptxDeltaUnits = []string{"_pct", "_ms"}

// pptxCountStems are stems a bare delta never maps through a unit: an
// error_delta is a change in a count of errors, not in error_pct.
var pptxCountStems = map[string]bool{"error": true, "errors": true, "count": true, "transactions": true, "requests": true, "failures": true, "samples": true}

// pptxErrorStems are the count stems a relative "<x>_pct_delta" is
// ambiguous for: beside an error count it reads as the change of the
// error rate <x>_pct.
var pptxErrorStems = map[string]bool{"error": true, "errors": true}

// pptxDeltaChanges reads a record of "<x>_delta" measures as a pivot's
// changes: "<x>_delta" is the change of measure <x> (or of the one measure
// "<x>_pct" or "<x>_ms", as completeness_delta of completeness_pct), and
// "<x>_pct_delta" its relative change, shown beside it in brackets. A
// change of a "_pct" measure is in points ("+0.25 pts"), as the HTML's. It
// returns the change text by measure and the delta measures it placed; nil
// when the record is not all deltas or none maps.
func pptxDeltaChanges(pivot *pptxRowGroup, item *pptxRowItem, location *time.Location) (map[string]string, map[string]bool) {
	metrics := pptxGroupMetrics(pivot)
	present := map[string]bool{}
	for _, metric := range metrics {
		present[metric] = true
	}
	withUnit := func(stem string) string {
		if pptxCountStems[stem] {
			return ""
		}
		found := ""
		for _, unit := range pptxDeltaUnits {
			if present[stem+unit] {
				if found != "" {
					return ""
				}
				found = stem + unit
			}
		}
		return found
	}
	changes := map[string]string{}
	placed := map[string]bool{}
	var relative []string
	for _, metric := range item.Metrics {
		stem, ok := strings.CutSuffix(metric, "_delta")
		if !ok || stem == "" {
			return nil, nil
		}
		target := stem
		if !present[target] {
			target = withUnit(stem)
		}
		if target == "" {
			relative = append(relative, metric)
			continue
		}
		if value := strings.TrimSpace(item.Values[metric]); value != "" {
			text := pptxSignedChange(value, location)
			if strings.HasSuffix(target, "_pct") && pptxFiniteNumber(value) {
				text += " pts"
			}
			changes[target] = text
		}
		placed[metric] = true
	}
	for _, metric := range relative {
		stem, ok := strings.CutSuffix(strings.TrimSuffix(metric, "_delta"), "_pct")
		if !ok || stem == "" {
			continue
		}
		// The relative change of <x> itself ("p95_ms_pct_delta" of
		// p95_ms, "p95_pct_delta" of a bare p95), else of the one measure
		// <x>_ms or <x>_pct. An error stem never maps to itself:
		// "error_pct_delta" is the change of an error rate, not a relative
		// change of errors. Another count's ("requests_pct_delta" beside
		// requests) is plainly relative.
		target := ""
		if present[stem] && !pptxErrorStems[stem] {
			target = stem
		} else {
			target = withUnit(stem)
		}
		if target == "" {
			continue
		}
		if value := strings.TrimSpace(item.Values[metric]); value != "" {
			text := pptxSignedChange(value, location)
			if pptxFiniteNumber(value) {
				text += "%"
			}
			if changes[target] != "" {
				text = changes[target] + " (" + text + ")"
			}
			changes[target] = text
		}
		placed[metric] = true
	}
	if len(changes) == 0 {
		return nil, nil
	}
	return changes, placed
}

// pptxFiniteNumber says a CSV value is a finite number (a unit can follow
// it; "Unknown pts" would read as a measured change).
func pptxFiniteNumber(raw string) bool {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	return err == nil && !math.IsNaN(value) && !math.IsInf(value, 0)
}

// pptxSignedChange is a change with its sign: "+40", "-2", "+0.25"; a
// change too small to show reads "0", never "+<0.01" or "-0.00".
func pptxSignedChange(raw string, location *time.Location) string {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return pptxDisplayValue(raw, location)
	}
	magnitude := math.Abs(value)
	text := ""
	if magnitude >= 1 || magnitude == math.Trunc(magnitude) {
		text = pptxValueText(strconv.FormatFloat(magnitude, 'f', -1, 64))
	} else {
		text = strconv.FormatFloat(magnitude, 'f', 2, 64)
	}
	if strings.Trim(text, "0.,") == "" {
		return "0"
	}
	if value < 0 {
		return "-" + text
	}
	return "+" + text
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

// pptxGroupFindings reads a group of items with titles and severities, or
// root-cause hypotheses, as finding cards, returning the keys of its items without a title. A
// finding's other fields are formatted as a table cell would be.
func pptxGroupFindings(group *pptxRowGroup, location *time.Location) ([]pptxFinding, []string, bool) {
	metrics := map[string]bool{}
	for _, metric := range pptxGroupMetrics(group) {
		metrics[metric] = true
	}
	hypotheses := slices.ContainsFunc(group.Keys, func(key string) bool { return pptxHypothesisItem(group.Items[key]) })
	if !metrics["title"] || !metrics["severity"] && !hypotheses {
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
		hypothesis := pptxHypothesisItem(item)
		if hypothesis && finding.Severity == "" {
			finding.Severity = "Hypothesis"
		}
		if hypothesis && finding.Severity == rca.ImpactMinor {
			finding.Tone = "neutral" // A minor impact is no warning.
		}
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
		if hypothesis {
			finding.Notes = append([]string{finding.Key + " · " + finding.Title + ":"}, body...)
		}
		findings = append(findings, finding)
	}
	return findings, others, true
}

// pptxHypothesisLead are a root-cause hypothesis's measures that follow its
// title and confidence on a slide, in this order: what a full slide would
// otherwise cut is when it began, what it cost, what to do about it and what would
// disprove it. Why the confidence is what it is can take the most room.
var pptxHypothesisLead = []string{"onset", rcaThroughoutTitle, "recovery", rcaSlideLabels["duration_note"], "impact", "next_steps", rcaSlideLabels["falsification"], "confidence_reasons"}

// pptxHypothesisItem says an item is a root-cause hypothesis: by the key
// rcaSlideRows gives it, for one may have no reasons for its confidence.
func pptxHypothesisItem(item *pptxRowItem) bool {
	return strings.HasPrefix(item.Key, rcaSlideHypothesisKey)
}

// pptxHypothesisMetricOrder is a hypothesis's measures in slide order, which is
// not the CSV's.
func pptxHypothesisMetricOrder(metrics []string) []string {
	var first, lead, rest, last []string
	for _, metric := range metrics {
		switch {
		case metric == "title" || metric == "confidence":
			first = append(first, metric)
		case metric == rcaSlideLabels["evidence"]:
			last = append(last, metric) // Long, and of use only beside the archive.
		case slices.Contains(pptxHypothesisLead, metric):
			lead = append(lead, metric)
		default:
			rest = append(rest, metric)
		}
	}
	slices.SortStableFunc(lead, func(x, y string) int {
		return cmp.Compare(slices.Index(pptxHypothesisLead, x), slices.Index(pptxHypothesisLead, y))
	})
	return slices.Concat(first, lead, rest, last)
}

// pptxRowNoun is what a table's rows are, by its item column's header, for
// the "N more … are in the CSV export" sentence: a header with the word
// "time" (not "Runtime") counts time points, and a one-word acronym keeps
// its capitals ("URLs").
func pptxRowNoun(header string) (one, many string) {
	trimmed := strings.TrimSpace(header)
	lower := strings.ToLower(trimmed)
	words := strings.Fields(lower)
	for _, word := range words {
		if word == "time" || word == "times" || word == "timestamp" {
			return "time point", "time points"
		}
	}
	switch {
	case lower == "" || lower == "item":
		return "item", "items"
	case len(words) > 1 || strings.HasSuffix(lower, "s"):
		return "row", "rows"
	case utf8.RuneCountInString(trimmed) > 1 && strings.ToUpper(trimmed) == trimmed && strings.ToLower(trimmed) != trimmed:
		return trimmed, trimmed + "s"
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
// and each item reads its name in names (pptxItemNames: shortened and
// numbered; the caller writes the full names to the speaker notes). A few
// items with many measures, or with changes (a delta record's values by
// measure), are transposed: a row per measure, a column per item and a
// "Change" column, each cell aligned by its own value (a run ID beside
// numbers). ok is false when under pptxFillRatio of the table's cells would
// hold a value (the caller shows the items as facts).
func pptxPivotGroup(group *pptxRowGroup, location *time.Location, changes map[string]string, names map[string]string) (table pptxTable, points []pptxPoint, ok bool) {
	metrics := pptxGroupMetrics(group)
	present := map[string]bool{}
	for _, metric := range metrics {
		present[metric] = true
	}
	toneSource := map[string]string{}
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
		if empty && changes[metric] == "" {
			continue
		}
		if len(values) == 1 && len(group.Keys) > 2 && !pptxStatusMetric(metric) && changes[metric] == "" {
			for value := range values {
				points = append(points, pptxPoint{Label: pptxMeasureLabel(metric), Text: pptxDisplayValue(value, location) + " (every row)"})
			}
			continue
		}
		columns = append(columns, metric)
	}
	// Items that mostly do not share measures make a table of blanks.
	filled := 0
	for _, key := range group.Keys {
		for _, metric := range columns {
			if strings.TrimSpace(group.Items[key].Values[metric]) != "" {
				filled++
			}
		}
	}
	if cells := len(group.Keys) * len(columns); cells > 0 && float64(filled) < pptxFillRatio*float64(cells) {
		return pptxTable{}, nil, false
	}
	header := pptxItemHeaders[group.Name]
	if header == "" {
		header = "Item"
	}
	name := func(key string) string {
		if text, ok := names[key]; ok {
			return text
		}
		text, _ := pptxItemName(group.Name, group.Items[key], location)
		return text
	}
	tone := func(item *pptxRowItem, metric string) string {
		tone := ""
		if source, ok := toneSource[metric]; ok {
			tone = pptxValueTone(item.Values[source])
		}
		if tone == "" && pptxStatusMetric(metric) {
			tone = pptxStatusTone(metric, item.Values[metric])
		}
		return tone
	}
	table = pptxTable{Caption: pptxMeasureLabel(group.Name), Pack: true}
	if len(group.Keys) <= pptxTransposeItems && (len(columns) > pptxTransposeMeasures || len(changes) > 0) {
		// A row per measure, a column per item (and the change); a cell is
		// right-aligned when its own value is a number.
		table.Columns, table.Numeric = []string{"Measure"}, []bool{false}
		table.RowNoun, table.RowsNoun = "measure", "measures"
		cellNumeric := func(item *pptxRowItem, metric string) bool {
			return !pptxStatusMetric(metric) && pptxLooksNumeric(item.Values[metric])
		}
		for _, key := range group.Keys {
			table.Columns = append(table.Columns, name(key))
			// The header reads as most of its column's values do.
			numbers, texts := 0, 0
			for _, metric := range columns {
				if strings.TrimSpace(group.Items[key].Values[metric]) == "" {
					continue
				}
				if cellNumeric(group.Items[key], metric) {
					numbers++
				} else {
					texts++
				}
			}
			table.Numeric = append(table.Numeric, numbers >= texts)
		}
		if len(changes) > 0 {
			table.Columns, table.Numeric = append(table.Columns, "Change"), append(table.Numeric, true)
		}
		for _, metric := range columns {
			row := []string{pptxMeasureLabel(metric)}
			tones := []string{""}
			numeric := []bool{false}
			for _, key := range group.Keys {
				item := group.Items[key]
				row = append(row, pptxDisplayValue(item.Values[metric], location))
				tones = append(tones, tone(item, metric))
				numeric = append(numeric, cellNumeric(item, metric))
			}
			if len(changes) > 0 {
				row, tones, numeric = append(row, changes[metric]), append(tones, ""), append(numeric, true)
			}
			table.Rows = append(table.Rows, row)
			table.Tones = append(table.Tones, tones)
			table.NumericCells = append(table.NumericCells, numeric)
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
		for _, key := range group.Keys {
			item := group.Items[key]
			row := []string{name(key)}
			tones := []string{""}
			for _, metric := range columns {
				row = append(row, pptxDisplayValue(item.Values[metric], location))
				tones = append(tones, tone(item, metric))
			}
			table.Rows = append(table.Rows, row)
			table.Tones = append(table.Tones, tones)
		}
	}
	return table, points, true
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
// glance" slide: no figures, tables, findings or captioned cards, a few
// short items, and no pass/fail facts (those keep their own verdict slide).
func pptxBlockIsCompact(block pptxBlock) bool {
	if !block.Server || len(block.Figures)+len(block.Tables)+len(block.Findings) > 0 || block.FactsCaption != "" {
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
