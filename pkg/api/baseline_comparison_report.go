package api

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// comparisonNumber prints a comparison value in plain decimal notation: whole
// numbers from 100, one decimal from 10, up to three below that, and three
// significant digits under 1 so a small change never reads as zero; trailing
// zeros trimmed, and thousands grouped as the dashboard groups them. %.3g
// printed 1406 as "1.41e+03" next to tables of "1,406 ms". The "+" flag (%+v)
// keeps the sign on non-negative changes.
type comparisonNumber float64

func (n comparisonNumber) Format(state fmt.State, _ rune) {
	value := float64(n)
	digits := 3
	switch abs := math.Abs(value); {
	case abs >= 100:
		digits = 0
	case abs >= 10:
		digits = 1
	case abs > 0 && abs < 1:
		digits = min(int(math.Ceil(-math.Log10(abs)))+2, 12)
	}
	text := strconv.FormatFloat(value, 'f', digits, 64)
	if strings.Contains(text, ".") {
		text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	}
	if text == "-0" {
		text = "0"
	}
	whole, fraction, hasFraction := strings.Cut(text, ".")
	text = groupThousands(whole)
	if hasFraction {
		text += "." + fraction
	}
	if state.Flag('+') && !strings.HasPrefix(text, "-") {
		text = "+" + text
	}
	_, _ = state.Write([]byte(text))
}

var baselineComparisonTemplate = template.Must(template.New("baseline-comparison").Funcs(template.FuncMap{
	"telemetryComparisonLine": baselineTelemetryComparisonLine,
	"javaLines":               baselineJavaHTTPReportLines,
	"tokenLabel":              reportTokenLabel,
	"observed": func(v *float64) string {
		if v == nil {
			return "Unavailable"
		}
		return fmt.Sprintf("%v", comparisonNumber(*v))
	},
	"measurement": func(m *BaselineMeasurement) string {
		if m == nil {
			return "Unavailable"
		}
		if m.MeanStatistic == "evaluation_grid_mean" {
			return fmt.Sprintf("evaluation-grid mean %v · range %v–%v · n=%d · grid coverage %.1f%% · %d instances", comparisonNumber(m.Mean), comparisonNumber(m.Min), comparisonNumber(m.Max), m.Samples, m.CoveragePct, m.Instances)
		}
		return fmt.Sprintf("mean %v · P95 %v · range %v–%v · n=%d · coverage %.1f%% · %d instances", comparisonNumber(m.Mean), comparisonNumber(m.P95), comparisonNumber(m.Min), comparisonNumber(m.Max), m.Samples, m.CoveragePct, m.Instances)
	},
	"delta": func(c BaselineComparisonCell) string {
		if c.Delta == nil {
			return "Change unavailable"
		}
		if c.DeltaPct == nil {
			return fmt.Sprintf("Change %+v; percentage unavailable", comparisonNumber(*c.Delta))
		}
		return fmt.Sprintf("Change %+v (%+.1f%%)", comparisonNumber(*c.Delta), *c.DeltaPct)
	},
	"transaction": func(m *BaselineMeasurement) string {
		if m == nil {
			return "Unavailable"
		}
		attempts := ""
		if m.Attempts > 0 {
			attempts = fmt.Sprintf(" of %d attempts, %d not timed", m.Attempts, m.Attempts-m.Samples)
		}
		if m.Successes == 0 {
			return fmt.Sprintf("n=%d%s; no successful latency samples; errors %.2f%%; %v/s", m.Samples, attempts, m.ErrorPct, comparisonNumber(m.Throughput))
		}
		return fmt.Sprintf("mean %v · P50 %v · P90 %v · P95 %v · P99 %v · min/max %v/%v · n=%d (%d successful)%s · %v/s (%v successful/s) · errors %.2f%%", comparisonNumber(m.Mean), comparisonNumber(m.P50), comparisonNumber(m.P90), comparisonNumber(m.P95), comparisonNumber(m.P99), comparisonNumber(m.Min), comparisonNumber(m.Max), m.Samples, m.Successes, attempts, comparisonNumber(m.Throughput), comparisonNumber(m.SuccessfulThroughput), m.ErrorPct)
	},
	"device": baselineDeviceSideText,
	"join":   strings.Join,
	// A device row keeps only its own notes; setup differences are stated once.
	"deviceOwn": func(s *BaselineComparisonSnapshot, baselineID string, qualifications []string) string {
		own, _ := baselineDeviceOwnQualifications(s, baselineID, qualifications)
		return strings.Join(own, "; ")
	},
	"deviceRunWide": func(s *BaselineComparisonSnapshot, baselineID string) []string {
		prefix := "All device rows against baseline " + baselineID + ": "
		var lines []string
		for _, line := range baselineDeviceRunWideLines(s) {
			if strings.HasPrefix(line, prefix) {
				lines = append(lines, line)
			}
		}
		return lines
	},
	"cell":      func(row BaselineComparisonRow, id string) BaselineComparisonCell { return row.Baselines[id] },
	"documents": baselineBrowserDocumentRows,
	"tuple":     baselineBrowserDocumentTuple,
	"appBuild":  func(run BaselineRunIdentity) string { return deviceAppBuildText(run.AppVersion, run.AppBuild) },
	"documentChange": func(row protocol.BrowserDocumentComparison) string {
		if !row.Comparable || row.DeltaP75 == nil {
			return "Not compared: " + row.Reason
		}
		return fmt.Sprintf("p75 change %+v %s", comparisonNumber(*row.DeltaP75), row.Unit)
	},
}).Parse(`<h2>Baseline comparison</h2>
{{if .Report.BaselineComparison}}{{$c := .Report.BaselineComparison}}<p>Advisory comparison {{$c.ID}} · rule {{$c.RuleVersion}} · {{$c.CreatedAt}}</p>
{{range javaLines $c}}<p>{{.}}</p>{{end}}
{{with $c.Verdict}}<p><strong>Regression verdict: {{tokenLabel .Status}}</strong> · {{.Evaluated}} evaluated · {{.Unavailable}} unavailable</p>{{range .Evidence}}<p>{{.Metric}}: {{tokenLabel .Status}}{{with .RowID}} · row {{.}}{{end}} · baseline {{.BaselineID}} · current {{observed .Current}} / baseline {{observed .Baseline}} · {{.Reason}}</p>{{end}}{{end}}
<p>Current run: {{$c.Current.Name}} · {{$c.Current.ReleaseName}}{{with appBuild $c.Current}} · app {{.}}{{end}}</p>
{{range $c.DeviceNotes}}<p>{{.}}</p>{{end}}
{{range $c.Warnings}}<p>{{.}}</p>{{end}}
<h3>Whole-run telemetry health</h3>{{range $c.Telemetry}}<p>Run {{.RunID}} · retained intervals {{.RetainedIntervals}} · classified {{.HealthIntervals}} · coverage {{observed .HealthCoveragePct}}% · breached classified intervals {{observed .BreachedIntervalPct}}% · peak observed drop counter {{with .DroppedResults}}{{.}}{{else}}Unavailable{{end}} · maximum sample age {{observed .MaxSampleAgeMs}} ms</p>{{range .Warnings}}<p>{{.}}</p>{{end}}{{end}}{{range $c.TelemetryComparisons}}<p>{{telemetryComparisonLine .}}</p>{{end}}
{{range $c.Findings}}<p><strong>{{tokenLabel .Status}} · {{.Category}}</strong> · baseline {{.BaselineID}}: {{.Message}}</p>{{else}}<p>No configured change threshold exceeded.</p>{{end}}
{{if ne .Profile.ID "executive"}}
<h3>Effective comparison policy</h3>
<p>Policy revision {{$c.Policy.Revision}} · load tolerance ±{{$c.Policy.LoadTolerancePct}}%.</p>
<p>Latency: {{$c.Policy.LatencyPct}}% and {{$c.Policy.LatencyMs}} ms. Throughput: {{$c.Policy.ThroughputPct}}%. Error rate: {{$c.Policy.ErrorPoints}} percentage points. Resources: {{$c.Policy.ResourcePct}}% in either direction.</p>
<p>Minimum evidence: 100 successful samples for mean/P95; 1,000 for P99; 100 attempts, timed or not, for throughput and error rate. Resources: 10 samples and 80% window coverage. Baseline zero: percentage unavailable. Stable windows exclude pauses and the first 30 seconds, with at least 60 seconds remaining.</p>
{{range $key, $value := $c.Policy.GroupMappings}}<p>Group mapping: {{$key}} → {{$value}}</p>{{end}}
{{range $c.Policy.ResourceMappings}}<p>Resource mapping: {{.Identity}} · run {{.RunID}} · {{.Kind}} / {{.Unit}} · {{.Aggregation}} over {{len .Keys}} sources · absolute threshold {{.AbsoluteThreshold}}.</p>{{end}}
{{range $c.Baselines}}{{$id := .ID}}{{$ref := .}}<div style="break-before:page"><h3 class="baseline-reference">Reference: {{.Name}} · {{.ReleaseName}}{{with appBuild .}} · app {{.}}{{end}}</h3><p>{{.ID}} · {{.Status}}</p>
<h4>Transactions — successful latency in milliseconds</h4><table><thead><tr><th>Transaction / group / load window</th><th>Current</th><th>Baseline</th><th>Evidence</th></tr></thead><tbody>
{{range $c.Transactions}}{{$b := cell . $id}}<tr><td>{{.Name}} / {{.Group}}{{with .Window}} / {{printf "%.0f" .Load}} VUsers, {{printf "%.0f–%.0f s" .StartSeconds .EndSeconds}}{{end}}</td><td>{{transaction .Current}}</td><td>{{transaction $b.Measurement}} · {{delta $b}}</td><td>{{join $b.Qualification "; "}}</td></tr>{{end}}</tbody></table>
<h4>Resources — recorded means</h4><p>Prometheus means describe settled evaluations on the saved grid. Missing cells reduce coverage; evaluation levels do not reconstruct rates, totals or request percentiles.</p><table><thead><tr><th>Resource</th><th>Current</th><th>Baseline</th><th>Evidence</th></tr></thead><tbody>{{range $c.Resources}}{{$b := cell . $id}}<tr><td>{{.Name}} ({{.Source}}), {{.Unit}}{{with .Provider}} · query {{.QueryID}} · {{.BackendProfile}} · {{.Statistic}} · {{.EvaluationStepSeconds}}s grid · {{.Dimensions}}{{end}}</td><td>{{measurement .Current}}</td><td>{{measurement $b.Measurement}} · {{delta $b}}</td><td>{{join $b.Qualification "; "}}</td></tr>{{end}}</tbody></table>
{{if $c.Devices}}<h4>Devices — device observer steps and whole runs</h4><p>Each whole run, not the load windows. Step rows show the UI time P90 and median (launch times on an app launch step), the samples behind them, the failed runs and the successful runs not timed; whole-run rows show memory maximum and crashes. Rows pair by device label and step.</p>{{range deviceRunWide $c $id}}<p>{{.}}</p>{{end}}<table><thead><tr><th>Device / step</th><th>Current</th><th>Baseline</th><th>Evidence</th></tr></thead><tbody>{{range $c.Devices}}{{$b := cell . $id}}<tr><td>{{.Device}} / {{.Name}} ({{.Group}})</td><td>{{device .Current $c.Current}}</td><td>{{device $b.Measurement $ref}} · {{delta $b}}</td><td>{{deviceOwn $c $id $b.Qualification}}</td></tr>{{end}}</tbody></table>{{end}}
{{with documents $c $id}}<h4>Browser documents — p75 of qualified final document measurements</h4><p>Compared only when algorithm, unit, lifecycle phase, frame scope, engine, device profile and runtime cohort all match; otherwise the first difference is named. Soft navigations: {{$c.BrowserSoftNavigation}} (not measured as navigations). Legacy action summaries are not compared here.</p><table><thead><tr><th>Metric tuple</th><th>Current p75</th><th>Baseline p75</th><th>Comparison</th></tr></thead><tbody>{{range .}}<tr><td>{{tuple .}}</td><td>{{observed .CurrentP75}} · n={{.CurrentFinal}}</td><td>{{observed .BaselineP75}} · n={{.BaselineFinal}}</td><td>{{documentChange .}}</td></tr>{{end}}</tbody></table>{{end}}
<h4>Setup differences</h4>{{range $c.Setup}}{{if eq .BaselineID $id}}<p><strong>{{.Field}}: {{tokenLabel .Status}}</strong> · current {{.Current}} · baseline {{.Baseline}}</p>{{end}}{{end}}</div>{{end}}
{{end}}{{else}}<p>No saved baseline comparison selected.</p>{{end}}`))

// baselineAppBuild is one compared run's app build, for the printed exports.
type baselineAppBuild struct{ label, run, runID, build string }

// baselineAppBuilds lists the compared runs that measured a known app build.
func baselineAppBuilds(c *BaselineComparisonSnapshot) []baselineAppBuild {
	var out []baselineAppBuild
	add := func(label string, run BaselineRunIdentity) {
		if build := deviceAppBuildText(run.AppVersion, run.AppBuild); build != "" {
			out = append(out, baselineAppBuild{label: label, run: run.Name, runID: run.ID, build: build})
		}
	}
	add("Current run", c.Current)
	for _, baseline := range c.Baselines {
		add("Baseline", baseline)
	}
	return out
}

func baselineComparisonReportRenderer() reportSectionRenderer {
	return reportSectionRenderer{
		ID: "baseline_comparison", Label: "Baseline Comparison",
		HTML: func(d *runArchiveHTMLReportData) (template.HTML, error) {
			var b bytes.Buffer
			err := baselineComparisonTemplate.Execute(&b, d)
			return template.HTML(b.String()), err
		},
		PDF: func(d *runArchiveHTMLReportData, lines *[]string) {
			*lines = append(*lines, "Baseline comparison (advisory)")
			if d.Report.BaselineComparison == nil {
				*lines = append(*lines, "No saved baseline comparison selected.")
				return
			}
			c := d.Report.BaselineComparison
			*lines = append(*lines, "Snapshot "+c.ID+" / "+c.RuleVersion)
			for _, line := range baselineAppBuilds(c) {
				*lines = append(*lines, line.label+" "+line.run+": app "+line.build)
			}
			*lines = append(*lines, c.DeviceNotes...)
			*lines = append(*lines, baselineJavaHTTPReportLines(c)...)
			if c.Verdict != nil {
				*lines = append(*lines, "Regression verdict: "+c.Verdict.Status)
				*lines = append(*lines, baselineVerdictReasonLines(c)...)
			}
			for _, telemetry := range c.Telemetry {
				*lines = append(*lines, baselineTelemetryLines(telemetry)...)
			}
			for _, comparison := range c.TelemetryComparisons {
				*lines = append(*lines, baselineTelemetryComparisonLine(comparison))
			}
			for _, f := range c.Findings {
				*lines = append(*lines, f.Status+": "+f.Message)
			}
			*lines = append(*lines, baselineDeviceRunWideLines(c)...)
			for _, row := range c.Devices {
				for _, b := range c.Baselines {
					cell := row.Baselines[b.ID]
					line := "Device " + row.Device + " / " + row.Name + " · baseline " + b.ID + " · current " + baselineDeviceSideText(row.Current, c.Current) + " · baseline " + baselineDeviceSideText(cell.Measurement, b)
					if cell.Delta != nil {
						line += fmt.Sprintf(" · change %+v ms", comparisonNumber(*cell.Delta))
					}
					if own, _ := baselineDeviceOwnQualifications(c, b.ID, cell.Qualification); len(own) > 0 {
						line += " · " + strings.Join(own, "; ")
					}
					*lines = append(*lines, line)
				}
			}
			if len(c.BrowserDocuments) > 0 {
				*lines = append(*lines, "Browser documents (p75 of qualified final document measurements; soft navigations "+c.BrowserSoftNavigation+")")
				for _, row := range c.BrowserDocuments {
					change := "not compared: " + row.Reason
					if row.Comparable && row.DeltaP75 != nil {
						change = fmt.Sprintf("p75 change %+v %s", comparisonNumber(*row.DeltaP75), row.Unit)
					}
					*lines = append(*lines, "Baseline "+row.BaselineID+" · "+baselineBrowserDocumentTuple(row)+" · "+change)
				}
			}
		},
		CSV: func(d *runArchiveHTMLReportData, write reportCSVWriteFunc) error {
			c := d.Report.BaselineComparison
			if c == nil {
				return write("baseline_comparison", "", "status", "No saved baseline comparison selected")
			}
			for _, line := range baselineAppBuilds(c) {
				if err := write("baseline_comparison", line.runID, "app_build", line.build); err != nil {
					return err
				}
			}
			for _, note := range c.DeviceNotes {
				if err := write("baseline_comparison", c.ID, "device_note", note); err != nil {
					return err
				}
			}
			if c.Verdict != nil {
				verdict, _ := json.Marshal(c.Verdict)
				if err := write("baseline_comparison", c.ID, "regression_verdict", string(verdict)); err != nil {
					return err
				}
			}
			for _, telemetry := range c.Telemetry {
				payload, err := json.Marshal(telemetry)
				if err != nil {
					return err
				}
				if err := write("baseline_telemetry", telemetry.RunID, "whole_run_evidence", string(payload)); err != nil {
					return err
				}
			}
			for _, comparison := range c.TelemetryComparisons {
				payload, err := json.Marshal(comparison)
				if err != nil {
					return err
				}
				if err := write("baseline_telemetry", comparison.BaselineRunID, "telemetry_compatibility", string(payload)); err != nil {
					return err
				}
			}
			payload, _ := json.Marshal(c.Policy)
			if err := write("baseline_comparison", c.ID, "effective_policy", string(payload)); err != nil {
				return err
			}
			for _, f := range c.Findings {
				if err := write("baseline_comparison", f.BaselineID+"/"+f.RowID, f.Metric, f.Status+": "+f.Message); err != nil {
					return err
				}
			}
			for _, rows := range [][]BaselineComparisonRow{c.Transactions, c.Resources, c.Devices} {
				for _, row := range rows {
					payload, _ := json.Marshal(row)
					if err := write("baseline_comparison", row.ID, "evidence", string(payload)); err != nil {
						return err
					}
				}
			}
			for _, row := range c.BrowserDocuments {
				payload, _ := json.Marshal(row)
				if err := write("baseline_browser_document", row.BaselineID+"/"+baselineBrowserDocumentTuple(row), "comparison", string(payload)); err != nil {
					return err
				}
			}
			for _, diff := range c.Setup {
				if err := write("baseline_comparison", diff.BaselineID, diff.Field, diff.Status+": "+diff.Current+" / "+diff.Baseline); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// maxBaselineVerdictReasonLines bounds baselineVerdictReasonLines, so that they
// leave room for the findings in a report with few lines.
const maxBaselineVerdictReasonLines = 12

// baselineVerdictReasonLines are the verdict's checks that did not pass, for
// the PDF: the regressed ones first, then those no row stands for. Rows without
// figures held for the same reason share a line: a run without comparable load
// has one for every transaction and metric. A name that several rows have (another group, another
// load window) comes with its group and window.
func baselineVerdictReasonLines(c *BaselineComparisonSnapshot) []string {
	names, sharing := map[string]string{}, map[string]int{}
	name := func(row BaselineComparisonRow) string {
		return strings.TrimPrefix(row.Device+" / "+row.Name, " / ")
	}
	compared := slices.Concat(c.Transactions, c.Devices)
	for _, row := range compared {
		sharing[name(row)]++
	}
	for _, row := range compared {
		text := name(row)
		if sharing[text] > 1 {
			if row.Group != "" {
				text += " · group " + row.Group
			}
			if w := row.Window; w != nil {
				text += fmt.Sprintf(" · %.0f VUsers, %.0f-%.0f s", w.Load, w.StartSeconds, w.EndSeconds)
			}
		}
		names[row.ID] = text
	}
	number := func(v *float64) string {
		if v == nil {
			return "Unavailable"
		}
		return fmt.Sprintf("%v", comparisonNumber(*v))
	}
	type check struct{ metric, status, baseline, reason, values, row string }
	var order []check
	rows := map[check][]string{}
	for _, e := range c.Verdict.Evidence {
		if e.Status == "passed" {
			continue
		}
		key := check{metric: e.Metric, status: e.Status, baseline: e.BaselineID, reason: e.Reason}
		if e.Current != nil || e.Baseline != nil {
			// Figures are one row's, also when another row has the same.
			key.values, key.row = "current "+number(e.Current)+" / baseline "+number(e.Baseline), e.RowID
		}
		if _, seen := rows[key]; !seen {
			order = append(order, key)
			rows[key] = nil
		}
		if e.RowID != "" {
			rows[key] = append(rows[key], cmp.Or(names[e.RowID], e.RowID))
		}
	}
	rank := func(key check) int {
		switch {
		case key.status == "regressed":
			return 0
		case len(rows[key]) == 0:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(order, func(x, y check) int { return cmp.Compare(rank(x), rank(y)) })
	lines := make([]string, 0, min(len(order), maxBaselineVerdictReasonLines+1))
	for i, key := range order {
		if i == maxBaselineVerdictReasonLines {
			more := 0
			for _, left := range order[i:] {
				more += max(1, len(rows[left]))
			}
			lines = append(lines, fmt.Sprintf("and %d more that did not pass", more))
			break
		}
		parts := []string{strings.TrimPrefix(key.metric+": "+reportTokenLabel(key.status), ": ")}
		switch held := rows[key]; {
		case len(held) == 1:
			parts = append(parts, held[0])
		case len(held) > 1:
			parts = append(parts, reportCountNoun(int64(len(held)), "row", "rows"))
		}
		if key.baseline != "" {
			parts = append(parts, "baseline "+key.baseline)
		}
		for _, text := range []string{key.values, key.reason} {
			if text != "" {
				parts = append(parts, text)
			}
		}
		lines = append(lines, strings.Join(parts, " · "))
	}
	return lines
}

// baselineBrowserDocumentRows are the document comparisons with one baseline.
func baselineBrowserDocumentRows(c *BaselineComparisonSnapshot, baselineID string) []protocol.BrowserDocumentComparison {
	var rows []protocol.BrowserDocumentComparison
	for _, row := range c.BrowserDocuments {
		if row.BaselineID == baselineID {
			rows = append(rows, row)
		}
	}
	return rows
}

// baselineBrowserDocumentTuple names a compared document metric tuple.
func baselineBrowserDocumentTuple(row protocol.BrowserDocumentComparison) string {
	parts := []string{strings.ToUpper(row.Metric) + " (" + row.Unit + ")", row.Engine, "profile " + row.DeviceProfile, row.FrameScope, row.LifecyclePhase}
	if row.Group != "" {
		parts = append(parts, "group "+row.Group)
	}
	if row.Region != "" {
		parts = append(parts, "region "+row.Region)
	}
	if row.Cohort != "" {
		parts = append(parts, "cohort "+row.Cohort)
	}
	return strings.Join(parts, " · ")
}

// baselineDeviceSideText is baselineDeviceMeasurementText for a run whose
// device rows may not have been readable.
func baselineDeviceSideText(m *BaselineMeasurement, run BaselineRunIdentity) string {
	if m == nil && run.DevicesUnavailable != "" {
		return "Not available"
	}
	return baselineDeviceMeasurementText(m)
}

// baselineDeviceMeasurementText is a device row's figures in a report: the
// step's UI time P90 (launch time on a launch step) or the whole run's
// memory maximum and crashes, with why the crashes are missing; never the
// generic latency statistics, which a device row does not have. The figures of
// an iOS session not known to be a real device's say so.
func baselineDeviceMeasurementText(m *BaselineMeasurement) string {
	if m == nil || m.Device == nil {
		return "Not in this run"
	}
	var median *float64
	if slices.Contains(m.AvailableStatistics, "p50") {
		median = &m.P50
	}
	text := baselineDeviceFiguresText(m.Device, median)
	if label := deviceKindText(m.Device.DeviceKind); label != "" {
		text += " · " + label
	}
	return text
}

// baselineDeviceFiguresText is a row's figures; median is a step row's
// median time (nil when it has none). A step's times cover its successful,
// timed runs only, so the failed and untimed runs are always named beside
// them.
func baselineDeviceFiguresText(d *BaselineDeviceMeasurement, median *float64) string {
	if d.Step == "" {
		var parts []string
		if d.MemoryMaxMB != nil {
			text := fmt.Sprintf("memory max %.1f MiB", *d.MemoryMaxMB)
			if d.MemoryLabelShared {
				text += " (over every VUser on this device label)"
			}
			parts = append(parts, text)
		}
		if d.Crashes != nil {
			parts = append(parts, fmt.Sprintf("%d crashes", *d.Crashes))
		}
		if d.NotResponding != nil {
			parts = append(parts, fmt.Sprintf("%d not responding", *d.NotResponding))
		} else if d.NotRespondingUnavailable != "" {
			parts = append(parts, "not responding "+d.NotRespondingUnavailable)
		}
		if len(parts) == 0 {
			return cmp.Or(d.Unavailable, "No figures")
		}
		if d.Crashes == nil && d.Unavailable != "" {
			parts = append(parts, "crashes not available: "+d.Unavailable)
		}
		return strings.Join(parts, " · ")
	}
	kind, p90 := "UI", d.UIP90Ms
	if d.Launch {
		kind, p90 = "launch", d.LaunchP90Ms
	}
	failed := fmt.Sprintf("%d of %d runs failed", d.Failed, d.Runs)
	if p90 == nil {
		text := cmp.Or(d.Unavailable, "No UI time")
		if d.Runs > 0 {
			text += " · " + failed
		}
		return text
	}
	text := fmt.Sprintf("%s P90 %v ms", kind, comparisonNumber(*p90))
	if median != nil && *median > 0 {
		text += fmt.Sprintf(" · median %v ms", comparisonNumber(*median))
	}
	text += fmt.Sprintf(" · %d samples", d.UISamples)
	if d.Launch && d.LaunchCold+d.LaunchWarm > 0 {
		text += fmt.Sprintf(" (%d cold, %d warm)", d.LaunchCold, d.LaunchWarm)
	}
	if d.Runs > 0 {
		text += fmt.Sprintf(" · %s · %d not timed", failed, max(d.Runs-d.Failed-d.UISamples, 0))
	}
	if d.IdleWaitSamples > 0 {
		text += fmt.Sprintf(" · %d may include the driver's idle wait", d.IdleWaitSamples)
	}
	return text
}
