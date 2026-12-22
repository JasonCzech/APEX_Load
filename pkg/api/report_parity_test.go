package api

import (
	"encoding/json"
	"flag"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// EX5.5: a captured card and its fallback section cannot drift apart
// silently. The dashboard's blockParity.test.ts writes each registered card's
// snapshot for a shared report fixture into a golden file; this test renders
// each card's fallback section CSV for the same fixture and compares them.

var updateParityFixture = flag.Bool("update-parity-fixture", false, "rewrite the parity fixture's server-computed fields (kpis, kpi_default, sla_rows)")

const (
	parityFixtureDir      = "../../dashboard/src/components/runReport/__fixtures__"
	parityFixtureReport   = "parityReport.json"
	parityFixtureGolden   = "blockParity.golden.json"
	parityFixtureVariants = "parityVariants.json"
)

// reportParityAllowList names every card with a server fallback that is not
// compared, and why. An entry without a reason, or for a card that has no
// fallback, fails the test.
var reportParityAllowList = map[string]string{
	// Registered cards whose fallback is deliberately coarser (§EX5.5) or of
	// another shape; each reason says what differs.
	"card.timeline":                "coarser fallback: the graphs section's CSV is a pointer to the summary_timeline rows, not the lane statistics the snapshot tabulates; the shaded windows themselves are one server list (EX5.3)",
	"card.errors_timeline":         "coarser fallback: the graphs section's CSV is a pointer to the summary_timeline rows; the card is the timeline's error lanes (one figure per lane) and their window summary (min, mean, max and samples per series)",
	"card.phases_timeline":         "coarser fallback: the phases_timeline CSV writes each phase's average and peak interval over every request; the card's window summary is min, mean, max and samples per drawn series of the page's population history, scoped to the view's transactions, which the section does not apply",
	"card.infrastructure_timeline": "coarser fallback: the infrastructure_timeline CSV writes each resource series' average and peak over the generators' samples merged per second; the card's window summary is min, mean, max and samples per drawn lane series of the page's merged history",
	"card.latency_distribution":    "coarser fallback: the latency_distribution CSV writes fixed percentiles (P50–P99.9) with sample and error counts; the card's table is the view's histogram bins, over-time columns or full percentile curve, read through GET …/latency-distribution, and the parity fixtures hold no archived interval distributions to feed either side",
	"card.time_anatomy":            "coarser fallback: the time_anatomy CSV writes each transaction's instances, P95 and tail deltas by component; the card's main table is one transaction's request-by-request breakdown at the chosen statistic (start offsets, per-phase times, status), with its Duration P50 and biggest-contributor requests, none of which the CSV carries",
	"card.anatomy_stack":           "coarser fallback: the time_anatomy CSV has no per-phase times per transaction; the card tabulates each transaction's phase segments (DNS through download, in parallel) for the average and for the median and tail bands",
	"card.connection":              "coarser fallback: the network_phases CSV has no connection reuse counts (new, reused, unknown) or new-connection setup cost; the card reads them from the time anatomy, and only its HTTP-versions share overlaps the CSV's version mix (compared on card.network_phases)",
	"card.payload":                 "coarser fallback: the soap section's CSV carries SOAP operations and fault codes, no message sizes; the card is the request, response and envelope-overhead size series from soap_payload_timeline (average, least, most, intervals)",
	"card.errors_state":            "coarser fallback: the errors CSV writes one row per error pattern; the card's facts are each population's error count of its total and the SOAP fault total, which the CSV does not carry (the patterns themselves are compared on card.error_patterns)",
	"card.findings":                "coarser fallback: the card ranks the page's findings (the verdict's own SLA sentences, metric SLAs, the top error pattern, rule-based insights and analyst findings; rankFindings) into one list with severity and source; the insights and root_cause CSVs write the rule-based insights with their evidence and the report's ReportFinding rows separately, unranked",
	"card.root_cause":              "coarser fallback: the card is the presented RCA assessment the page fetches (hypotheses with what would disprove each, contradicting evidence, anomalies with onset and recovery); the rca CSV writes the report's analysis summary (outcome, confidence, validity, revision) and its hypotheses without the anomalies",
	"card.llm":                     "coarser fallback: the card's facts come from the panel's resolved summary (E2E P50/P99, prompt, output, reasoning and cached tokens, cache hit ratio, refusals, stalls, latency decomposition) and its breakdown tables; the llm_performance CSV writes request counts, goodput and rates and TTFT/TPOT/ITL/E2E percentiles of report.llm only",
	"card.browser":                 "coarser fallback: the browser CSV writes the legacy summary's averages (samples, FCP, LCP, CLS, INP) and the cold/warm iterations; the card adds TTFB, long tasks, blocking resources, browser CPU and memory, the device/engine/group p75 comparison of the document evidence and the engine, platform and device rollups",
	"card.browser_findings":        "coarser fallback: the card is the score the page fetches under the pinned policy (score, coverage, per-metric weight, p75, component and contribution, worst documents); the browser_findings CSV writes each finding's title, state, severity, observed and baseline receipts without the score's metric breakdown",
	"card.interaction_map":         "coarser fallback: the interaction_map CSV writes each pattern and heatmap as text (kind, route, action, count; route, layout, viewport, cells); the card adds gesture coverage facts (recorded, mapped, dropped, qualifying), pointer and keyboard gesture counts per heatmap and the keyboard targets table",
	"card.journey_risk":            "coarser fallback: the card is the journey accounting the page fetches (GET …/archive/journeys) with each journey's weight, step failures and example attempts and the weighted failure and step risk indices; the journey_risk CSV writes per-journey eligible, completed, failed, aborted, skipped, censored and failure rate only",
	"card.imported_dashboards":     "coarser fallback: the dashboard_panels CSV writes each panel's value or series count with min, avg and max; the card reads the panels' graphs through the page's call and tabulates kind, thresholds and each series' latest value and time",
	"card.system_under_test":       "coarser fallback: the card states the system-under-test band (observed or why not, monitor evidence counts by source, monitor pack states with reasons); the dashboard_panels CSV writes only the imported Grafana panels' values",
	"card.setup":                   "coarser fallback: the test_setup CSV writes the environment, scenario revision and name, script and generator versions and live tables; the card's facts (configured duration, elapsed, VUsers, observed peak, provenance) and its per-group script, VUser, ramp and continue-on-error tables come from the test and its manifest",
	"card.planned_observed_load":   "coarser fallback: the test_setup CSV has no load plan; the card compares the scheduled VUser plan phase by phase with the observed VUsers (planned and observed peaks, per-phase observed min and max)",
	// The parity fixtures have no goal run, so the golden carries no
	// snapshot of this card to compare; both sides read the same archive
	// figures (overview.goal_attainment).
	"card.goal_attainment": "coarser fallback: the card's snapshot is the archive's goal attainment (run facts and the per-group table); the goal_attainment CSV writes the same figures plus the per-interval target, achieved and attempted TPS. No parity fixture is a goal run, so there is no snapshot to compare yet",
}

// reportParityColumnAllowList names the parts of a compared card's snapshot
// with no CSV counterpart in its fallback section, and why: a column label,
// "fact: <label>", "table: <caption>", "row: <first cell>", or (SLA margin)
// "<column> (<criterion>)".
var reportParityColumnAllowList = map[string]map[string]string{
	"card.group_breakdown": {
		"fact: Peak throughput":       "a KPI tile the card repeats; compared with the kpis section by card.kpi_scorecard",
		"fact: Peak VUsers":           "a KPI tile the card repeats; compared with the kpis section by card.kpi_scorecard",
		"fact: Throughput / target":   "a KPI tile the card repeats; compared with the kpis section by card.kpi_scorecard",
		"Run average throughput (/s)": "the actions CSV carries each row's peak_tps, not its run-average rate",
		"row: Whole run":              "the population's whole-run totals; compared with the kpis section by card.kpi_scorecard",
	},
	"card.sla_scoreboard": {
		"Avg response time (ms)": "the sla_detail CSV carries the distribution (min, P50–P99, max) but no mean; the mean is in the actions section's rows",
	},
	"card.error_patterns": {
		"First seen":  "the errors CSV writes each pattern's count, sample and actions, not when it was first and last seen",
		"Latest seen": "the errors CSV writes each pattern's count, sample and actions, not when it was first and last seen",
		"Snapshot":    "the errors CSV does not say whether a pattern kept an error snapshot",
	},
	"card.resource_peaks": {
		"fact: Disk write":          "the resources CSV writes CPU, memory and network peaks only; disk write is not among them",
		"table: Load generator UDP": "the resources CSV writes the four peaks only; the host-network rows are in the network_phases section's CSV",
		"table: HTTP/3 preflight":   "the resources CSV writes the four peaks only; the HTTP/3 preflight rows are in the network_phases section's CSV",
	},
	"card.network_phases": {
		"fact: Download":          "the time anatomy's request-weighted download average; the network summary the CSV writes has no download phase",
		"fact: No TTFB (unsplit)": "the time anatomy's request-weighted unsplit average; the network summary the CSV writes has no such phase",
	},
	"card.device_experience": {
		"Step": "the step is the second half of the timing row's key (device / step), which the comparison reads",
	},
	"card.soap_breakdown": {
		"table: Fault categories":                  "the soap CSV writes fault codes, not fault categories",
		"table: SOAP fault trend (minute buckets)": "the soap CSV has no fault timeline",
	},
	"card.sla_margin": {
		"Limit (Error rate)": "the error-rate limit is the run's goal (max_error_pct), which the sla_detail CSV does not repeat per row",
		"Margin":             "derived from the measured value and the limit, both compared",
		"Status":             "judges one criterion; the CSV's result judges the row as a whole (P95 and error rate together)",
		"fact: Failed":       "a tally of the Status column",
		"fact: Near limit":   "a tally of the Status column",
		"fact: Passed":       "a tally of the Status column",
		"fact: Not observed": "a tally of the Status column",
	},
	"card.load_impact": {
		"row: Telemetry intervals":  "the load_impact CSV writes each metric's mean per load, not how many intervals each load had",
		"fact: Telemetry intervals": "the load_impact CSV writes each metric's mean per load, not the interval count",
	},
}

// blockParityGolden is what blockParity.test.ts writes: per fixture case,
// each compared card's snapshot.
type blockParityGolden struct {
	// Registered are the cards the dashboard registry captures.
	Registered []string                                  `json:"registered"`
	Cases      map[string]map[string]blockParitySnapshot `json:"cases"`
}

type blockParitySnapshot struct {
	// Population is the population the export asks for ("script" for
	// collapsed Transactions).
	Population string         `json:"population"`
	Facts      []SnapshotFact `json:"facts,omitempty"`
	Columns    []string       `json:"columns,omitempty"`
	Rows       [][]string     `json:"rows,omitempty"`
	// Tables are every table of the snapshot, for the cards compared table
	// by table (report_parity_cards_test.go).
	Tables []blockParityTable `json:"tables,omitempty"`
	// Sustained and Raw are the run-shape strip's and the timeline's breach
	// windows the browser finds in the interval summaries, [start_ms, end_ms].
	Metric    string     `json:"metric,omitempty"`
	Sustained [][2]int64 `json:"sustained,omitempty"`
	Raw       [][2]int64 `json:"raw,omitempty"`
}

// parityCase is one fixture report with its raw JSON and, when it has them,
// its interval summaries.
type parityCase struct {
	Name      string
	Report    *RunArchiveReport
	Raw       map[string]json.RawMessage
	Summaries []IntervalSummaryRecord
}

func decodeParityCase(t *testing.T, name string, data []byte) parityCase {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("decode parity case %s: %v", name, err)
	}
	var report RunArchiveReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("decode parity case %s report: %v", name, err)
	}
	out := parityCase{Name: name, Report: &report, Raw: raw}
	if summaries, ok := raw["interval_summaries"]; ok {
		if err := json.Unmarshal(summaries, &out.Summaries); err != nil {
			t.Fatalf("decode parity case %s summaries: %v", name, err)
		}
	}
	return out
}

// loadParityCases reads the main fixture ("main") and the variants file
// (a report written before populations, one whose transactions have no
// script-only totals, and an error-limit goal run with interval summaries).
func loadParityCases(t *testing.T) []parityCase {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(parityFixtureDir, parityFixtureReport))
	if err != nil {
		t.Fatalf("read parity fixture: %v", err)
	}
	cases := []parityCase{decodeParityCase(t, "main", data)}
	variants, err := os.ReadFile(filepath.Join(parityFixtureDir, parityFixtureVariants))
	if err != nil {
		t.Fatalf("read parity variants: %v", err)
	}
	var byName map[string]json.RawMessage
	if err := json.Unmarshal(variants, &byName); err != nil {
		t.Fatalf("decode parity variants: %v", err)
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cases = append(cases, decodeParityCase(t, name, byName[name]))
	}
	return cases
}

// serverFields are the fields the dashboard reads that the server computes.
func (c parityCase) serverFields() map[string]any {
	kpis, kpiDefault := buildReportKPIs(c.Report)
	fields := map[string]any{"kpis": kpis, "kpi_default": kpiDefault, "sla_rows": buildSLAComplianceRowMap(c.Report)}
	if c.Summaries != nil {
		fields["breach_windows"] = buildRunArchiveBreachWindows(c.Report, c.Summaries)
	}
	return fields
}

// TestParityFixtureCarriesServerFields keeps the fixtures' server-computed
// fields (what the dashboard reads) equal to what the server computes from
// their populations and summaries. Run with -update-parity-fixture to
// rewrite them.
func TestParityFixtureCarriesServerFields(t *testing.T) {
	cases := loadParityCases(t)
	if *updateParityFixture {
		variants := map[string]map[string]json.RawMessage{}
		for _, c := range cases {
			for key, value := range c.serverFields() {
				encoded, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				c.Raw[key] = encoded
			}
			if c.Name == "main" {
				writeParityJSON(t, parityFixtureReport, c.Raw)
				continue
			}
			variants[c.Name] = c.Raw
		}
		writeParityJSON(t, parityFixtureVariants, variants)
		return
	}
	for _, c := range cases {
		for key, value := range c.serverFields() {
			expected, _ := json.Marshal(value)
			var expectedValue, fixtureValue any
			_ = json.Unmarshal(expected, &expectedValue)
			_ = json.Unmarshal(c.Raw[key], &fixtureValue)
			if !reflect.DeepEqual(expectedValue, fixtureValue) {
				t.Errorf("parity fixture %s/%s is stale; run go test ./pkg/api -run TestParityFixtureCarriesServerFields -update-parity-fixture, then the dashboard's blockParity test with UPDATE_BLOCK_PARITY=1\nwant %s", c.Name, key, expected)
			}
		}
	}
}

func writeParityJSON(t *testing.T, name string, value any) {
	t.Helper()
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parityFixtureDir, name), append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestCardSnapshotsMatchSectionCSV compares every card that has a server
// fallback and a browser snapshot with the rows its fallback section's CSV
// writes for the same fixture, in every fixture case; the run-shape strip's
// sustained periods (and the timeline's raw windows) with the report's
// breach_windows.
func TestCardSnapshotsMatchSectionCSV(t *testing.T) {
	cases := loadParityCases(t)
	data, err := os.ReadFile(filepath.Join(parityFixtureDir, parityFixtureGolden))
	if err != nil {
		t.Fatalf("read the dashboard's parity golden (written by blockParity.test.ts): %v", err)
	}
	var golden blockParityGolden
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatalf("decode parity golden: %v", err)
	}
	registered := reportSectionSet(golden.Registered)
	compared := map[string]int{}
	for _, c := range cases {
		cards, ok := golden.Cases[c.Name]
		if !ok {
			t.Errorf("the golden has no case %q: rerun the dashboard's blockParity test", c.Name)
			continue
		}
		for id, snapshot := range cards {
			block, ok := lookupReportBlock(id)
			if !ok {
				t.Errorf("golden names %s, which is not in the catalog", id)
				continue
			}
			compared[id]++
			switch id {
			case "card.kpi_scorecard":
				compareKPIScorecardParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.sla_scoreboard":
				compareSLAScoreboardParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.run_shape":
				compareRunShapeParity(t, c, snapshot)
			case "card.targets":
				compareTargetsParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.error_patterns":
				compareErrorPatternsParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.resource_peaks":
				compareResourcePeaksParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.network_phases":
				compareNetworkPhasesParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.soap_breakdown":
				compareSOAPBreakdownParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.sla_margin":
				compareSLAMarginParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.scalability":
				compareScalabilityParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.group_breakdown":
				compareGroupBreakdownParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.device_experience":
				compareDeviceExperienceParity(t, c, snapshot, parityCSVRows(t, c.Report, block, snapshot.Population))
			case "card.load_impact":
				compareLoadImpactParity(t, c, snapshot, parityCSVRows(t, parityReportWithSeries(c), block, snapshot.Population))
			default:
				t.Errorf("%s has a golden snapshot but no comparison here: add one", id)
			}
		}
	}
	for _, block := range reportBlockCatalog() {
		if block.Kind != reportBlockKindCard || len(block.SectionFallback) == 0 {
			if _, listed := reportParityAllowList[block.ID]; listed {
				t.Errorf("allow-list names %s, which has no fallback section to compare", block.ID)
			}
			continue
		}
		reason, listed := reportParityAllowList[block.ID]
		_, isRegistered := registered[block.ID]
		switch {
		case listed && strings.TrimSpace(reason) == "":
			t.Errorf("allow-list entry %s has no reason", block.ID)
		case listed && compared[block.ID] > 0:
			t.Errorf("%s is allow-listed but the golden carries its snapshot: compare it instead", block.ID)
		case listed && isRegistered && !strings.HasPrefix(reason, "coarser fallback"):
			t.Errorf("%s is registered now; compare it or give a coarser-fallback reason (%q)", block.ID, reason)
		case !listed && compared[block.ID] == 0:
			t.Errorf("%s has fallback %v but neither a golden snapshot nor an allow-list reason", block.ID, block.SectionFallback)
		}
	}
}

// compareRunShapeParity: the windows the browser finds in the case's
// interval summaries are the report's breach windows.
func compareRunShapeParity(t *testing.T, c parityCase, snapshot blockParitySnapshot) {
	t.Helper()
	windows := buildRunArchiveBreachWindows(c.Report, c.Summaries)
	if windows == nil {
		t.Fatalf("%s: the server found no breach windows", c.Name)
	}
	if snapshot.Metric != windows.SustainedMetric {
		t.Errorf("%s: the strip judges %q, the server %q", c.Name, snapshot.Metric, windows.SustainedMetric)
	}
	asPairs := func(list []RunArchiveBreachWindow) [][2]int64 {
		out := make([][2]int64, 0, len(list))
		for _, window := range list {
			out = append(out, [2]int64{window.StartMs, window.EndMs})
		}
		return out
	}
	if got := asPairs(windows.Sustained); len(got) == 0 || !reflect.DeepEqual(got, snapshot.Sustained) {
		t.Errorf("%s sustained periods: server %v, strip %v", c.Name, got, snapshot.Sustained)
	}
	if got := asPairs(windows.Raw); !reflect.DeepEqual(got, snapshot.Raw) {
		t.Errorf("%s raw windows: server %v, timeline %v", c.Name, got, snapshot.Raw)
	}
}

// parityCSVRow is one row the fallback sections' CSV writes.
type parityCSVRow struct{ Section, Key, Metric, Value string }

func parityCSVRows(t *testing.T, report *RunArchiveReport, block reportBlockSpec, population string) []parityCSVRow {
	t.Helper()
	profile, ok := lookupRunArchiveReportProfile("engineer")
	if !ok {
		t.Fatal("no engineer profile")
	}
	scoped := *report
	scoped.SelectedPopulation = population
	attachReportVerdictAndSLA(&scoped)
	data := buildRunArchiveReportRenderData(&scoped, profile, nil, nil)
	var rows []parityCSVRow
	for _, id := range block.fallbackSections("engineer", "") {
		section, ok := reportSectionRegistry[id]
		if !ok || section.CSV == nil {
			t.Fatalf("%s falls back to %s, which has no CSV renderer", block.ID, id)
		}
		if err := section.CSV(&data, func(section, key, metric, value string) error {
			rows = append(rows, parityCSVRow{section, key, metric, value})
			return nil
		}); err != nil {
			t.Fatalf("render %s CSV: %v", id, err)
		}
	}
	return rows
}

// parityNumber reads a display value ("≈ 1,007 ms", "0.58%", "41.9 /s") as
// a number and its decimal places; ok is false for a value with no number.
func parityNumber(display string) (value float64, decimals int, ok bool) {
	// A note after the value ("(+12 ms vs baseline)", a goal's attainment) is not the value.
	display, _, _ = strings.Cut(display, " (")
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(display), "≈"))
	for _, unit := range []string{" KB/s", " MB", " /s", " ms", "%"} {
		text = strings.TrimSuffix(text, unit)
	}
	text = strings.ReplaceAll(strings.TrimSpace(text), ",", "")
	if strings.HasPrefix(text, "<") {
		return 0, 2, true
	}
	if dot := strings.IndexByte(text, '.'); dot >= 0 {
		decimals = len(text) - dot - 1
	}
	value, err := strconv.ParseFloat(text, 64)
	return value, decimals, err == nil
}

// parityMatches says a display value is the CSV value rounded as shown.
func parityMatches(display, csv string) bool {
	// The CSV writes "n/a" for a limit that is not set; the card shows "—".
	if strings.TrimSpace(csv) == "n/a" {
		csv = ""
	}
	shown, decimals, ok := parityNumber(display)
	if !ok {
		return strings.TrimSpace(display) == reportMissingValue && strings.TrimSpace(csv) == ""
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(csv), 64)
	if err != nil {
		return false
	}
	if strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(display, "≈")), "<") {
		return value > 0 && value < 0.01
	}
	return math.Abs(shown-value) <= 0.5*math.Pow10(-decimals)+1e-9
}

func compareKPIScorecardParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	report := c.Report
	values := map[string]string{}
	key := ""
	for _, row := range rows {
		if row.Section == "kpis" {
			values[row.Metric] = row.Value
			key = row.Key
		}
	}
	if len(values) == 0 {
		t.Fatal("technical_overview CSV wrote no KPI rows")
	}
	scoped := *report
	scoped.SelectedPopulation = snapshot.Population
	if want := reportSelectedKPIKey(&scoped); key != want {
		t.Errorf("CSV KPI set = %q, want %q", key, want)
	}
	set := reportExportKPISet(&scoped)
	if len(snapshot.Facts) != len(set.KPIs) {
		t.Errorf("snapshot has %d KPI facts, the server's set %d", len(snapshot.Facts), len(set.KPIs))
	}
	for _, fact := range snapshot.Facts {
		var kpi *ReportKPI
		for index := range set.KPIs {
			if set.KPIs[index].Label == fact.Label {
				kpi = &set.KPIs[index]
			}
		}
		if kpi == nil {
			t.Errorf("%s: snapshot fact %q is not a server KPI label", c.Name, fact.Label)
			continue
		}
		if kpi.ID == reportKPIThroughputGoal {
			// "delivered / target /s": both halves against their CSV rows.
			delivered, target, ok := strings.Cut(fact.Value, " / ")
			if !ok || !parityMatches(delivered, values[kpi.ID]) || !parityMatches(target, values[kpi.ID+"_target"]) {
				t.Errorf("%s %s: card shows %q, the overview CSV writes %q / %q", c.Name, fact.Label, fact.Value, values[kpi.ID], values[kpi.ID+"_target"])
			}
			continue
		}
		if !parityMatches(fact.Value, values[kpi.ID]) {
			t.Errorf("%s %s: card shows %q, the overview CSV writes %q", c.Name, fact.Label, fact.Value, values[kpi.ID])
		}
		if approximate := strings.HasPrefix(strings.TrimSpace(fact.Value), "≈"); approximate != (kpi.Approximate && kpi.Value != nil) {
			t.Errorf("%s: card marks approximate %v, the CSV source %q", fact.Label, approximate, values[kpi.ID+"_percentile_source"])
		}
	}
}

func compareSLAScoreboardParity(t *testing.T, c parityCase, snapshot blockParitySnapshot, rows []parityCSVRow) {
	t.Helper()
	byName := map[string]map[string]string{}
	for _, row := range rows {
		if row.Section != "sla" || row.Key == "" {
			continue
		}
		if byName[row.Key] == nil {
			byName[row.Key] = map[string]string{}
		}
		byName[row.Key][row.Metric] = row.Value
	}
	csvColumn := map[string]string{
		"Count": "volume", "P95 (ms)": "p95_ms", "P99 (ms)": "p99_ms", "SLA (ms)": "sla_ms", "Error rate (%)": "error_pct", "Result": "result",
	}
	allowed := reportParityColumnAllowList["card.sla_scoreboard"]
	for _, column := range snapshot.Columns[1:] {
		if _, ok := csvColumn[column]; !ok && allowed[column] == "" {
			t.Errorf("scoreboard column %q has no CSV counterpart and no allow-list reason", column)
		}
	}
	seen := 0
	for _, cells := range snapshot.Rows {
		if len(cells) == 0 || strings.HasPrefix(cells[0], "Group: ") {
			continue
		}
		name := strings.TrimSpace(strings.TrimPrefix(cells[0], "↳ "))
		csv, ok := byName[name]
		if !ok {
			t.Errorf("%s: scoreboard row %q is not an SLA row of the CSV", c.Name, name)
			continue
		}
		seen++
		for index, column := range snapshot.Columns {
			field, ok := csvColumn[column]
			if !ok || index >= len(cells) {
				continue
			}
			if field == "result" {
				if cells[index] != csv["result"] {
					t.Errorf("%s %s result: card %q, CSV %q (status %s)", c.Name, name, cells[index], csv["result"], csv["result_status"])
				}
				continue
			}
			if !parityMatches(cells[index], csv[field]) {
				t.Errorf("%s %s: card %q, CSV %q", name, column, cells[index], csv[field])
			}
		}
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	if seen != len(byName) {
		t.Errorf("%s: scoreboard compared %d rows, the CSV has %d (%v)", c.Name, seen, len(byName), names)
	}
}

// TestParityNumberNormalisation pins how display values are read.
func TestParityNumberNormalisation(t *testing.T) {
	for _, tc := range []struct {
		display, csv string
		want         bool
	}{
		{"≈ 1,007 ms", "1006.6", true},
		{"1,007 ms", "1007.6", false},
		{"41.9 /s", "41.9205", true},
		{"0.58%", "0.580645", true},
		{"<0.01%", "0.004", true},
		{"—", "", true},
		{"—", "12", false},
		{"Pass", "Pass", false},
	} {
		if got := parityMatches(tc.display, tc.csv); got != tc.want {
			t.Errorf("parityMatches(%q, %q) = %v, want %v", tc.display, tc.csv, got, tc.want)
		}
	}
}
