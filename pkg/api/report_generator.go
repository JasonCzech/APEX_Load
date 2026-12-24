package api

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html/template"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type runArchiveHTMLActionRow struct {
	Name  string
	Stats RunArchiveActionStats
}

type runArchiveHTMLCountRow struct {
	Name  string
	Count int64
}

type runArchiveHTMLSOAPFaultBucketRow struct {
	Timestamp  time.Time
	Total      int64
	Codes      string
	Categories string
}

type runArchiveHTMLSOAPPayloadBucketRow struct {
	Timestamp             time.Time
	Samples               int64
	AvgRequestPayloadKB   float64
	AvgResponsePayloadKB  float64
	AvgEnvelopeOverheadKB float64
	MaxEnvelopeOverheadKB float64
}

// runArchiveHTMLReportData is the shared, format-agnostic render context. It is
// built once per report render (see buildRunArchiveReportRenderData) and consumed
// by the section registry across the HTML, PDF, and CSV renderers. Charts are
// populated by the HTML path only.
type runArchiveHTMLReportData struct {
	GeneratedAt        time.Time
	Report             *RunArchiveReport
	Profile            RunArchiveReportProfile
	Annotations        *ReportAnnotations
	CommentarySections []reportCommentarySection
	Charts             reportCharts
	LogoDataURI        template.URL
	Manifest           *TestRunManifest
	Verdict            ReportVerdict
	EvidenceGaps       []string
	Findings           []ReportFinding
	// RootCause is the generated root cause, kept apart from Findings, which
	// hold analyst-authored or derived findings. RootCauseHypotheses is the
	// part of it the profile shows.
	RootCause                         *ReportRootCause
	RootCauseHypotheses               []ReportRootCauseHypothesis
	SLARows                           []SLAComplianceRow
	TransactionResponseTimeSLAResults []TransactionResponseTimeSLAResult
	TransactionRuleResults            []TransactionSLARuleResult
	MetricSLAs                        reportMetricSLAView
	GeneratorCount                    int
	InventoryRows                     []GeneratorInventoryEntry
	InventoryOverflow                 int
	ActionRows                        []runArchiveHTMLActionRow
	SOAPOperationRows                 []runArchiveHTMLActionRow
	SOAPFaultCodeRows                 []runArchiveHTMLCountRow
	SOAPFaultCategoryRows             []runArchiveHTMLCountRow
	SOAPFaultBuckets                  []runArchiveHTMLSOAPFaultBucketRow
	SOAPPayloadBuckets                []runArchiveHTMLSOAPPayloadBucketRow
	BrowserEngineRows                 []*BrowserEngineLiveMetrics
	BrowserPlatformRows               []*BrowserPlatformLiveMetrics
	BrowserDeviceRows                 []*BrowserDeviceLiveMetrics
	// blockView and blockWindow are the placing card's view and its window
	// resolved against the run, set while a section that honours views
	// renders (report_view_window.go); nil otherwise.
	blockView   *ReportBlockView
	blockWindow *reportResolvedWindow
	// keepDeviceConditions: the output may not show the verdict's note, so
	// the run context states what the devices were as well.
	keepDeviceConditions bool
}

// HeaderUnit returns the custom masthead unit text, defaulting to
// "Performance Engineering" when unset.
func (d *runArchiveHTMLReportData) HeaderUnit() string {
	if d != nil {
		if unit := d.Profile.headerUnit(); unit != "" {
			return unit
		}
	}
	return defaultReportHeaderUnit
}

// reportTokenLabel turns a stored status token ("needs_review") into reader
// text ("Needs review"), so exports never show snake_case enums.
func reportTokenLabel(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "_", " "))
	if value == "" {
		return "Not available"
	}
	return strings.ToUpper(value[:1]) + value[1:]
}

var profileHTMLFuncMap = template.FuncMap{
	"liveTableObservations":    boundedLiveTableObservations,
	"tokenLabel":               reportTokenLabel,
	"responseTimeSLAStatus":    responseTimeSLAStatusText,
	"transactionRuleStatus":    transactionRuleStatusText,
	"legacyBrowserSummaryNote": func() string { return legacyBrowserSummaryNote },
	"reportRunName":            reportRunName,
	"identityName":             identityName,
	"reportEnvironment":        reportEnvironment,
	"deviceConditions":         runContextDeviceConditions,
	"reportScripts":            reportScriptLabels,
	"reportScenario":           reportScenarioLabel,
	"populationRate": func(rate *float64) string {
		if rate == nil {
			return "Unknown"
		}
		return fmt.Sprintf("%.1f", *rate)
	},
	// approx marks a percentile that is not exact, explained on hover.
	"approx": func(quality string) template.HTML {
		description := reportPercentileQualityDescription(quality)
		if description == "" {
			return ""
		}
		return template.HTML(`<span class="approx" title="` + template.HTMLEscapeString(description) + `">≈</span> `)
	},
	"headline":        reportHeadline,
	"kpis":            reportExportKPISet,
	"kpiBreakdown":    reportKPIBreakdownData,
	"fms":             formatReportMs,
	"executionLabel":  reportExecutionLabel,
	"elapsedDuration": reportElapsedDuration,
	"formatTime": func(value any) string {
		var t time.Time
		switch typed := value.(type) {
		case time.Time:
			t = typed
		case *time.Time:
			if typed != nil {
				t = *typed
			}
		default:
			return "Not recorded"
		}
		if t.IsZero() {
			return "Not recorded"
		}
		return formatReportDateTime(t)
	},
	"formatFloat": func(value float64) string {
		return fmt.Sprintf("%.1f", value)
	},
	"optFloat": func(value *float64) string {
		if value == nil {
			return "—"
		}
		return strconv.FormatFloat(*value, 'f', -1, 64)
	},
	"formatPercent": formatReportPercentage,
	"optRate": func(rate *float64) string {
		if rate == nil {
			return reportMissingValue
		}
		return formatReportMetric("/s", *rate, false)
	},
	"optInt": func(value *int64) string {
		if value == nil {
			return reportMissingValue
		}
		return formatReportCount(*value)
	},
	"formatScore": func(value float64) string {
		return fmt.Sprintf("%.3f", value)
	},
	"versionMixRows":        reportHTTPVersionMixRows,
	"versionPhaseRows":      reportHTTPVersionPhaseRows,
	"ratioText":             reportRatioText,
	"countText":             reportCountText,
	"hostNetworkRows":       reportHostNetworkRows,
	"http3PreflightRows":    reportHTTP3PreflightRows,
	"http3PreflightSummary": reportHTTP3PreflightSummary,
	"f0": func(value float64) string {
		return groupThousands(fmt.Sprintf("%.0f", value))
	},
	"hint": func(value any) string {
		switch typed := value.(type) {
		case int:
			return formatReportCount(int64(typed))
		case int32:
			return formatReportCount(int64(typed))
		case int64:
			return formatReportCount(typed)
		case uint64:
			return groupThousands(strconv.FormatUint(typed, 10))
		case float64:
			return groupThousands(fmt.Sprintf("%.0f", typed))
		}
		return fmt.Sprint(value)
	},
	"clock":     formatReportClock,
	"clockTime": formatChartClock,
	// msValue is a millisecond value for a column whose header carries the
	// unit: one decimal below 100 ms, whole and grouped from there.
	"msValue": func(value float64) string {
		return strings.TrimSuffix(formatReportMs(value), " ms")
	},
	// notTimed marks a row that has no response time; f0Time and msTime are
	// f0 and msValue for a response time of the row.
	"notTimed": func(of responseTimed) bool { return of.noResponseTime() },
	"f0Time": func(of responseTimed, value float64) string {
		return reportResponseTime(of, value, func(value float64) string { return groupThousands(fmt.Sprintf("%.0f", value)) })
	},
	"msTime": func(of responseTimed, value float64) string {
		return strings.TrimSuffix(reportResponseTime(of, value, formatReportMs), " ms")
	},
	"join": func(values []string) string {
		return strings.Join(values, ", ")
	},
	// signed/signedPct render run-over-run deltas with an explicit +/- so a
	// regression reads at a glance in the release-trend table.
	"signed": func(value float64) string {
		return fmt.Sprintf("%+.1f", value)
	},
	"signedPct": func(value float64) string {
		return fmt.Sprintf("%+.2f%%", value)
	},
	"rootCauseSource":    reportRootCauseSourceLabel,
	"sectionTitle":       reportSectionTitle,
	"telemetryExclusion": telemetryExclusionText,
	"telemetryLabel":     telemetryReportLabel,
	"rootCauseOutcome":   rcaHumanize,
	"sub":                func(a, b int) int { return a - b },
	"sevPill": func(severity string) string {
		if strings.EqualFold(severity, "major") {
			return "warn"
		}
		return "info"
	},
	"sevLabel": func(severity string) string {
		switch strings.ToLower(strings.TrimSpace(severity)) {
		case "major":
			return "Major"
		case "minor":
			return "Minor"
		default:
			return "Info"
		}
	},
}

// reportGeneratedAt is the moment a report states it was generated; a seam
// so tests can compare two renders byte for byte.
var reportGeneratedAt = func() time.Time { return time.Now().UTC() }

func renderRunArchiveHTMLReport(report *RunArchiveReport) ([]byte, error) {
	return renderRunArchiveHTMLReportWithProfile(report, "engineer")
}

func renderRunArchiveHTMLReportWithProfile(report *RunArchiveReport, profileID string) ([]byte, error) {
	return renderRunArchiveHTMLReportWithAnnotations(report, profileID, nil, nil)
}

// renderRunArchiveHTMLReportWithAnnotations renders the report with analyst
// commentary, an auto-derived verdict and findings, supporting graphs, and a
// generator-assignment manifest appendix. When annotations is nil, generated
// defaults are derived from the report data so the document still reads well
// unedited. When manifest is nil, the manifest appendix renders an
// "unavailable" note rather than failing.
//
// The document is assembled from the shared section registry: the profile's
// SectionOrder (gated by IncludedSections) selects and orders the section
// fragments, so the profile metadata is the single source of truth for what
// renders. There are no per-profile page templates — a 4th profile renders
// exactly its declared sections rather than fail-open to another profile's
// content.
func renderRunArchiveHTMLReportWithAnnotations(report *RunArchiveReport, profileID string, annotations *ReportAnnotations, manifest *TestRunManifest) ([]byte, error) {
	if report == nil || report.Manifest == nil {
		return nil, fmt.Errorf("archive report is incomplete")
	}
	profile, ok := lookupRunArchiveReportProfile(profileID)
	if !ok {
		return nil, fmt.Errorf("unknown report profile %q", profileID)
	}
	return renderRunArchiveHTMLReportForProfile(report, profile, annotations, manifest)
}

// renderRunArchiveHTMLReportForProfile is renderRunArchiveHTMLReportWithAnnotations
// for a resolved profile, including one resolved from a report definition
// (reportProfileForDefinition).
func renderRunArchiveHTMLReportForProfile(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) ([]byte, error) {
	if report == nil || report.Manifest == nil {
		return nil, fmt.Errorf("archive report is incomplete")
	}
	data := buildRunArchiveReportRenderData(report, profile, annotations, manifest)
	data.Charts = buildReportCharts(report)

	sections, notCaptured := reportApplicableSections(profile, &data)
	rendered := make([]renderedReportSection, 0, len(sections))
	for _, section := range sections {
		body, err := section.HTML(&data)
		if err != nil {
			return nil, fmt.Errorf("render report section %q: %w", section.ID, err)
		}
		rendered = append(rendered, renderedReportSection{ID: section.ID, Label: section.Label, Body: body})
	}

	var buf bytes.Buffer
	if err := runArchiveReportShellTemplate.Execute(&buf, reportShellData{Data: &data, Sections: rendered, NotCaptured: notCaptured}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// buildRunArchiveReportRenderData assembles the shared render context used by all
// section renderers. Charts are intentionally left unset (the HTML path fills
// them in); PDF/CSV sections never need them.
func buildRunArchiveReportRenderData(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) runArchiveHTMLReportData {
	testID := ""
	if report != nil && report.Manifest != nil {
		testID = report.Manifest.TestID
	}
	if annotations == nil {
		annotations = defaultReportAnnotations(report, testID, profile.ID)
	}

	actionStats, _ := reportPopulationActions(report)
	actionRows := make([]runArchiveHTMLActionRow, 0, len(actionStats))
	for name, stats := range actionStats {
		actionRows = append(actionRows, runArchiveHTMLActionRow{Name: name, Stats: stats})
	}
	sort.Slice(actionRows, func(i, j int) bool {
		if actionRows[i].Stats.Transactions == actionRows[j].Stats.Transactions {
			return actionRows[i].Name < actionRows[j].Name
		}
		return actionRows[i].Stats.Transactions > actionRows[j].Stats.Transactions
	})

	soapOperationRows := make([]runArchiveHTMLActionRow, 0, len(report.BySOAPOperation))
	for name, stats := range report.BySOAPOperation {
		soapOperationRows = append(soapOperationRows, runArchiveHTMLActionRow{Name: name, Stats: stats})
	}
	sort.Slice(soapOperationRows, func(i, j int) bool {
		if soapOperationRows[i].Stats.Transactions == soapOperationRows[j].Stats.Transactions {
			return soapOperationRows[i].Name < soapOperationRows[j].Name
		}
		return soapOperationRows[i].Stats.Transactions > soapOperationRows[j].Stats.Transactions
	})

	verdict := deriveReportVerdict(report)
	findings := annotations.Findings
	if len(findings) == 0 {
		findings = deriveReportFindings(report)
	} else {
		findings = normalizeReportFindings(findings)
	}
	inventoryRows, inventoryOverflow := manifestInventoryRows(manifest, 50)
	// A report without an attached root cause renders the v1 summary, so the
	// rca section is never blank.
	rootCause := report.RootCauseView
	if rootCause == nil && slices.Contains(profile.IncludedSections, "rca") {
		v1 := reportRootCauseFromV1(buildRunRootCauseSummary(testID, report))
		rootCause = &v1
	}

	return runArchiveHTMLReportData{
		GeneratedAt:                       reportGeneratedAt(),
		Report:                            report,
		Profile:                           profile,
		Annotations:                       annotations,
		CommentarySections:                reportCommentarySectionOrder(profile.ID),
		LogoDataURI:                       reportLogoDataURI(),
		Manifest:                          manifest,
		Verdict:                           verdict,
		EvidenceGaps:                      reportPresentationEvidenceGaps(report, profile.ID, annotations, verdict),
		Findings:                          findings,
		RootCause:                         rootCause,
		RootCauseHypotheses:               reportRootCauseHypotheses(rootCause, profile),
		SLARows:                           buildSLAComplianceRows(report),
		TransactionResponseTimeSLAResults: append([]TransactionResponseTimeSLAResult(nil), report.TransactionResponseTimeSLAResults...),
		TransactionRuleResults:            reportTransactionSLARuleResults(report),
		MetricSLAs:                        buildReportMetricSLAView(reportArchiveMetricSLAResults(report)),
		GeneratorCount:                    manifestGeneratorCount(manifest),
		InventoryRows:                     inventoryRows,
		InventoryOverflow:                 inventoryOverflow,
		ActionRows:                        actionRows,
		SOAPOperationRows:                 soapOperationRows,
		SOAPFaultCodeRows:                 buildHTMLCountRows(report.BySOAPFaultCode),
		SOAPFaultCategoryRows:             buildHTMLCountRows(report.BySOAPFaultCategory),
		SOAPFaultBuckets:                  buildHTMLSOAPFaultBuckets(report.SOAPFaultTimeline),
		SOAPPayloadBuckets:                buildHTMLSOAPPayloadBuckets(report.SOAPPayloadTimeline),
		BrowserEngineRows:                 buildHTMLBrowserEngineRows(report.BrowserByEngine),
		BrowserPlatformRows:               buildHTMLBrowserPlatformRows(report.BrowserByPlatform),
		BrowserDeviceRows:                 buildHTMLBrowserDeviceRows(report.BrowserByDevice),
	}
}

func reportPresentationEvidenceGaps(report *RunArchiveReport, profileID string, annotations *ReportAnnotations, verdict ReportVerdict) []string {
	if report == nil {
		return []string{"Archived run evidence is unavailable."}
	}
	var gaps []string
	if verdict.Status == reportVerdictNotAssessed {
		gaps = append(gaps, "Acceptance criteria were not configured; a pass/fail decision is unavailable.")
	}
	if report.Completeness.ScorePct < 100 {
		gaps = append(gaps, fmt.Sprintf("Archive evidence completeness is %.0f%%; review the completeness section before relying on missing signals.", report.Completeness.ScorePct))
	}
	if profileID == "audit" {
		if report.Integrity == nil {
			gaps = append(gaps, "Artifact integrity verification is unavailable.")
		}
		if annotations == nil || strings.TrimSpace(annotations.PreparedBy) == "" {
			gaps = append(gaps, "The report preparer was not recorded.")
		}
	} else {
		if len(report.SummaryTimeline) == 0 {
			gaps = append(gaps, "No interval timeline was captured for time-series review.")
		}
		if profileID == "executive" && report.ReleaseTrend == nil {
			gaps = append(gaps, "No release trend is available for comparison.")
		}
	}
	return gaps
}

func reportTransactionSLARuleResults(report *RunArchiveReport) []TransactionSLARuleResult {
	if report == nil || report.Manifest == nil {
		return nil
	}
	return append([]TransactionSLARuleResult(nil), report.Manifest.TransactionRuleResults...)
}

// applyVerdictOverride replaces the auto-derived verdict with an analyst-set
// status (and optional explanation), recomputing the conditional/failed styling
// flags from the override label.
func applyVerdictOverride(status, explanation string, base ReportVerdict) ReportVerdict {
	// The computed verdict's reasons and note are intentionally not carried over: they explain the computed result, not the analyst's.
	override := ReportVerdict{Status: strings.TrimSpace(status)}
	switch strings.ToLower(override.Status) {
	case "fail", "failed":
		override.Status = reportVerdictFail
		override.Failed = true
	case "conditional pass", "conditional":
		override.Status = reportVerdictConditional
		override.Conditional = true
	case "pass", "passed":
		override.Status = reportVerdictPass
	default:
		// An out-of-vocabulary override (e.g. a direct API client bypassing the
		// constrained dashboard dropdown) must NOT fall through to clean green
		// pass styling on a sign-off document. Surface it as a Conditional Pass so
		// it gets the warn badge while keeping the submitted label visible.
		override.Conditional = true
	}
	if strings.TrimSpace(explanation) != "" {
		override.Explanation = explanation
	} else {
		override.Explanation = base.Explanation
	}
	return override
}

// manifestGeneratorCount returns the number of distinct generator targets in
// the run manifest (preferring the inventory snapshot, falling back to shards).
func manifestGeneratorCount(manifest *TestRunManifest) int {
	if manifest == nil {
		return 0
	}
	seen := make(map[string]struct{})
	for _, entry := range manifest.LoadGenerators.GeneratorInventory {
		if entry.Target != "" {
			seen[entry.Target] = struct{}{}
		}
	}
	if len(seen) == 0 {
		for _, shard := range manifest.LoadGenerators.GeneratorShards {
			if shard.Target != "" {
				seen[shard.Target] = struct{}{}
			}
		}
	}
	return len(seen)
}

// manifestInventoryRows returns the generator-inventory rows for the appendix,
// capped at limit, plus the count of any rows beyond the cap.
func manifestInventoryRows(manifest *TestRunManifest, limit int) ([]GeneratorInventoryEntry, int) {
	if manifest == nil {
		return nil, 0
	}
	inventory := manifest.LoadGenerators.GeneratorInventory
	if limit > 0 && len(inventory) > limit {
		return inventory[:limit], len(inventory) - limit
	}
	return inventory, 0
}

var (
	reportLogoOnce  sync.Once
	reportLogoURI   template.URL
	reportLogoBytes []byte
)

// reportLogoDataURI returns the APEX Load logo as a base64 data URI so reports
// are self-contained (no external asset fetch). Returns "" if the embedded
// asset cannot be read. Wrapped as template.URL so html/template emits the
// data: URI without rewriting it to a safe placeholder.
func reportLogoDataURI() template.URL {
	reportLogoOnce.Do(loadReportLogo)
	return reportLogoURI
}

// reportLogoPNG is the APEX Load mark the reports embed (nil when the static
// bundle has none).
func reportLogoPNG() []byte {
	reportLogoOnce.Do(loadReportLogo)
	return reportLogoBytes
}

func loadReportLogo() {
	data, err := StaticFS.ReadFile("static/apex-load-logo.png")
	if err != nil {
		return
	}
	reportLogoBytes = data
	reportLogoURI = template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(data))
}

func buildHTMLCountRows(source map[string]int64) []runArchiveHTMLCountRow {
	rows := make([]runArchiveHTMLCountRow, 0, len(source))
	for name, count := range source {
		rows = append(rows, runArchiveHTMLCountRow{Name: name, Count: count})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Count == rows[j].Count {
			return rows[i].Name < rows[j].Name
		}
		return rows[i].Count > rows[j].Count
	})
	return rows
}

func buildHTMLSOAPFaultBuckets(source []RunArchiveSOAPFaultTimelineBucket) []runArchiveHTMLSOAPFaultBucketRow {
	rows := make([]runArchiveHTMLSOAPFaultBucketRow, 0, len(source))
	for _, bucket := range source {
		rows = append(rows, runArchiveHTMLSOAPFaultBucketRow{
			Timestamp:  bucket.Timestamp,
			Total:      bucket.Total,
			Codes:      joinCountRows(buildHTMLCountRows(bucket.ByCode)),
			Categories: joinCountRows(buildHTMLCountRows(bucket.ByCategory)),
		})
	}
	return rows
}

func buildHTMLSOAPPayloadBuckets(source []RunArchiveSOAPPayloadTimelineBucket) []runArchiveHTMLSOAPPayloadBucketRow {
	rows := make([]runArchiveHTMLSOAPPayloadBucketRow, 0, len(source))
	for _, bucket := range source {
		rows = append(rows, runArchiveHTMLSOAPPayloadBucketRow{
			Timestamp:             bucket.Timestamp,
			Samples:               bucket.Samples,
			AvgRequestPayloadKB:   bucket.AvgRequestPayloadKB,
			AvgResponsePayloadKB:  bucket.AvgResponsePayloadKB,
			AvgEnvelopeOverheadKB: bucket.AvgEnvelopeOverheadKB,
			MaxEnvelopeOverheadKB: bucket.MaxEnvelopeOverheadKB,
		})
	}
	return rows
}

func buildHTMLBrowserEngineRows(source map[string]*BrowserEngineLiveMetrics) []*BrowserEngineLiveMetrics {
	rows := make([]*BrowserEngineLiveMetrics, 0, len(source))
	for _, row := range source {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].BrowserEngine < rows[j].BrowserEngine
	})
	return rows
}

func buildHTMLBrowserPlatformRows(source map[string]*BrowserPlatformLiveMetrics) []*BrowserPlatformLiveMetrics {
	rows := make([]*BrowserPlatformLiveMetrics, 0, len(source))
	for _, row := range source {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].DevicePlatform == rows[j].DevicePlatform {
			return rows[i].BrowserEngine < rows[j].BrowserEngine
		}
		return rows[i].DevicePlatform < rows[j].DevicePlatform
	})
	return rows
}

func buildHTMLBrowserDeviceRows(source map[string]*BrowserDeviceLiveMetrics) []*BrowserDeviceLiveMetrics {
	rows := make([]*BrowserDeviceLiveMetrics, 0, len(source))
	for _, row := range source {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].DeviceProfile < rows[j].DeviceProfile
	})
	return rows
}

func joinCountRows(rows []runArchiveHTMLCountRow) string {
	if len(rows) == 0 {
		return "n/a"
	}
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		parts = append(parts, fmt.Sprintf("%s (%d)", row.Name, row.Count))
	}
	return strings.Join(parts, ", ")
}

// Reader-facing context never substitutes internal identifiers for missing names.
func reportRunName(report *RunArchiveReport) string {
	if report != nil && report.Manifest != nil && strings.TrimSpace(report.Manifest.TestName) != "" {
		return strings.TrimSpace(report.Manifest.TestName)
	}
	return "Unnamed test"
}
func reportEnvironment(report *RunArchiveReport) string {
	if report != nil && strings.TrimSpace(report.ChangeAttribution.Environment) != "" {
		return strings.TrimSpace(report.ChangeAttribution.Environment)
	}
	return "Not recorded"
}

// reportScriptLabels names the run's scripts for the change-attribution
// section: each archived script ID as its group's script name with the ID's
// first eight characters, so a reader recognizes the script and can still
// match it; an ID no group names stays as recorded. Labels are in name
// order. The CSV keeps the IDs.
func reportScriptLabels(report *RunArchiveReport) string {
	if report == nil || len(report.ChangeAttribution.ScriptRevisions) == 0 {
		return "Not recorded"
	}
	names := reportScriptNames(report)
	labels := make([]string, 0, len(report.ChangeAttribution.ScriptRevisions))
	for _, id := range report.ChangeAttribution.ScriptRevisions {
		if name, ok := names[id]; ok {
			short := id
			if len(short) > 8 {
				short = short[:8]
			}
			labels = append(labels, name+" ("+short+")")
			continue
		}
		labels = append(labels, id)
	}
	sort.Strings(labels)
	return strings.Join(labels, ", ")
}

// reportScenarioLabel names the run's scenario for the change-attribution
// and test-setup sections; an ID the controller could not resolve (a
// deleted scenario) stays as recorded.
func reportScenarioLabel(report *RunArchiveReport) string {
	if report == nil || strings.TrimSpace(report.ChangeAttribution.ScenarioRevision) == "" {
		return "Not recorded"
	}
	return identityName(report.IdentityNames.Scenario, report.ChangeAttribution.ScenarioRevision)
}

// reportDataLabel names each script's data in the data revision, which lists
// "<script ID>:data" per script.
func reportDataLabel(report *RunArchiveReport) string {
	if report == nil || strings.TrimSpace(report.ChangeAttribution.DataRevision) == "" {
		return ""
	}
	names := reportScriptNames(report)
	entries := strings.Split(report.ChangeAttribution.DataRevision, ",")
	labels := make([]string, 0, len(entries))
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		id, kind, found := strings.Cut(entry, ":")
		if name, ok := names[id]; ok && found {
			labels = append(labels, name+" "+kind)
			continue
		}
		labels = append(labels, entry)
	}
	sort.Strings(labels)
	return strings.Join(labels, ", ")
}

// reportScriptNames maps each archived script ID to its group's script name.
func reportScriptNames(report *RunArchiveReport) map[string]string {
	names := map[string]string{}
	if report != nil && report.Manifest != nil {
		for _, group := range report.Manifest.Provenance.Groups {
			if id, name := strings.TrimSpace(group.ScriptID), strings.TrimSpace(group.ScriptName); id != "" && name != "" {
				names[id] = name
			}
		}
	}
	return names
}

// formatReportDateTime is how a report states a moment: readable, to the
// second, and always in UTC so every reader sees the same time.
func formatReportDateTime(t time.Time) string {
	return t.UTC().Format("Jan 2, 2006, 3:04:05 PM") + " UTC"
}

// formatReportClock is a time of day within the run, labelled UTC.
func formatReportClock(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return formatChartClock(t) + " UTC"
}

// formatReportCount groups a count's thousands for readers ("7,970"); CSV
// and machine fields keep formatPDFInt.
func formatReportCount(value int64) string {
	return groupThousands(strconv.FormatInt(value, 10))
}

func formatReportPercentage(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return reportMissingValue
	}
	if value > 0 && value < 0.01 {
		return "<0.01%"
	}
	return fmt.Sprintf("%.2f%%", value)
}

// identityName returns the display name for a provenance id, falling back to
// the id itself when no name could be resolved.
func identityName(name, id string) string {
	if strings.TrimSpace(name) != "" {
		return name
	}
	if strings.TrimSpace(id) != "" {
		return id
	}
	return "n/a"
}
