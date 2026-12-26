package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	maxLightTransactions    = 25
	maxLightTimelinePoints  = 360
	maxLightErrorPatterns   = 20
	maxLightTimeAnatomyRows = 15
	maxLightSLARows         = 40
	maxLightLoadStages      = 32
	maxLightBaselineRows    = 25
	maxLightHypotheses      = 6
	maxLightRootCauseItems  = 12
	maxLightRootCauseRunes  = 480
)

type lightDashboardRenderOptions struct {
	Definition      *ReportDefinition
	Snapshots       []validatedSnapshot
	Provenance      *composeProvenance
	FullReportURL   string
	PreviewEditable bool
}

type lightDashboardPayload struct {
	SchemaVersion   string                             `json:"schema_version"`
	TestID          string                             `json:"test_id"`
	TestName        string                             `json:"test_name"`
	HeaderUnit      string                             `json:"header_unit,omitempty"`
	ProfileID       string                             `json:"profile_id"`
	ProfileLabel    string                             `json:"profile_label"`
	Status          string                             `json:"status,omitempty"`
	StartedAt       string                             `json:"started_at,omitempty"`
	CompletedAt     string                             `json:"completed_at,omitempty"`
	DurationLabel   string                             `json:"duration_label,omitempty"`
	TimeZone        string                             `json:"time_zone"`
	FullReportURL   string                             `json:"full_report_url"`
	PreviewEditable bool                               `json:"preview_editable,omitempty"`
	GeneratedAt     string                             `json:"generated_at"`
	Verdict         *ReportVerdict                     `json:"verdict,omitempty"`
	Overview        RunArchiveOverview                 `json:"overview"`
	KPIs            map[string]ReportKPISet            `json:"kpis,omitempty"`
	KPIDefault      string                             `json:"kpi_default,omitempty"`
	Population      string                             `json:"population,omitempty"`
	Annotations     *lightAnnotationsSummary           `json:"annotations,omitempty"`
	Tabs            []lightTabSpec                     `json:"tabs"`
	Blocks          []lightBlockSpec                   `json:"blocks"`
	Transactions    map[string]lightTransactionSummary `json:"transactions,omitempty"`
	Groups          map[string][]lightGroupSummaryRow  `json:"groups,omitempty"`
	Timeline        []lightTimelinePoint               `json:"timeline,omitempty"`
	BreachWindows   *RunArchiveBreachWindows           `json:"breach_windows,omitempty"`
	Scalability     *RunArchiveScalability             `json:"scalability,omitempty"`
	LoadStages      []RunArchiveLoadLevelSummary       `json:"load_stages,omitempty"`
	SLARows         []lightSLARow                      `json:"sla_rows,omitempty"`
	SLATruncated    int                                `json:"sla_truncated,omitempty"`
	ErrorPatterns   []lightErrorPattern                `json:"error_patterns,omitempty"`
	ErrorsTruncated int                                `json:"errors_truncated,omitempty"`
	Findings        []lightFindingRow                  `json:"findings,omitempty"`
	Insights        []lightFindingRow                  `json:"insights,omitempty"`
	RootCause       *lightRootCauseSummary             `json:"root_cause,omitempty"`
	TimeAnatomy     []lightTimeAnatomyRow              `json:"time_anatomy,omitempty"`
	NetworkPhases   *RunArchiveNetworkPhaseSummary     `json:"network_phases,omitempty"`
	ResourcePeaks   *RunArchiveResourcePeaks           `json:"resource_peaks,omitempty"`
	Dashboards      *RunArchiveDashboardPanels         `json:"dashboards,omitempty"`
	Browser         *lightBrowserSummary               `json:"browser,omitempty"`
	Baseline        *lightBaselineSummary              `json:"baseline,omitempty"`
	ReleaseTrend    *RunArchiveReleaseTrendSummary     `json:"release_trend,omitempty"`
	Setup           *lightSetupSummary                 `json:"setup,omitempty"`
	NotCaptured     []string                           `json:"not_captured,omitempty"`
}

type lightAnnotationsSummary struct {
	Title              string            `json:"title,omitempty"`
	PreparedBy         string            `json:"prepared_by,omitempty"`
	ExecutiveNarrative string            `json:"executive_narrative,omitempty"`
	VerdictOverride    string            `json:"verdict_override,omitempty"`
	VerdictExplanation string            `json:"verdict_explanation,omitempty"`
	SectionComments    map[string]string `json:"section_comments,omitempty"`
}

type lightTabSpec struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Badge    string   `json:"badge,omitempty"`
	BlockIDs []string `json:"block_ids"`
}

type lightBlockSpec struct {
	ID           string                 `json:"id"`
	BlockType    string                 `json:"block_type"`
	TargetKey    string                 `json:"target_key"`
	TabID        string                 `json:"tab_id"`
	Title        string                 `json:"title"`
	Note         string                 `json:"note,omitempty"`
	Comment      string                 `json:"comment,omitempty"`
	Caveat       string                 `json:"caveat,omitempty"`
	SectionLines []string               `json:"section_lines,omitempty"`
	View         *ReportBlockView       `json:"view,omitempty"`
	WindowFromMs int64                  `json:"window_from_ms,omitempty"`
	WindowToMs   int64                  `json:"window_to_ms,omitempty"`
	Snapshot     *lightCapturedSnapshot `json:"snapshot,omitempty"`
	Provenance   string                 `json:"provenance,omitempty"`
}

type lightCapturedSnapshot struct {
	Scope   string               `json:"scope,omitempty"`
	Facts   []SnapshotFact       `json:"facts,omitempty"`
	Tables  []SnapshotTable      `json:"tables,omitempty"`
	Figures []lightCapturedImage `json:"figures,omitempty"`
	Notes   []string             `json:"notes,omitempty"`
}

type lightCapturedImage struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Alt    string `json:"alt,omitempty"`
	Data   string `json:"data_uri"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

type lightTransactionSummary struct {
	Label        string                `json:"label"`
	TotalCount   int                   `json:"total_count"`
	ShownCount   int                   `json:"shown_count"`
	OmittedCount int                   `json:"omitted_count,omitempty"`
	Rows         []lightTransactionRow `json:"rows"`
}

type lightTransactionRow struct {
	Name           string  `json:"name"`
	Origin         string  `json:"origin,omitempty"`
	Transactions   int64   `json:"transactions"`
	Errors         int64   `json:"errors"`
	ErrorPct       float64 `json:"error_pct"`
	AvgResponseMs  float64 `json:"avg_response_ms"`
	MinResponseMs  float64 `json:"min_response_ms"`
	P50Ms          float64 `json:"p50_ms"`
	P90Ms          float64 `json:"p90_ms"`
	P95Ms          float64 `json:"p95_ms"`
	P99Ms          float64 `json:"p99_ms"`
	MaxResponseMs  float64 `json:"max_response_ms"`
	PeakTPS        float64 `json:"peak_tps"`
	SLAResult      string  `json:"sla_result,omitempty"`
	SLAResultKind  string  `json:"sla_result_kind,omitempty"`
	SLAMs          float64 `json:"sla_ms,omitempty"`
	Approximate    bool    `json:"approximate,omitempty"`
	P95Unavailable bool    `json:"p95_unavailable,omitempty"`
	IsRollup       bool    `json:"is_rollup,omitempty"`
}

type lightGroupSummaryRow struct {
	Name           string  `json:"name"`
	Transactions   int64   `json:"transactions"`
	Errors         int64   `json:"errors"`
	ErrorPct       float64 `json:"error_pct"`
	AvgResponseMs  float64 `json:"avg_response_ms"`
	P95Ms          float64 `json:"p95_ms"`
	P99Ms          float64 `json:"p99_ms"`
	PeakTPS        float64 `json:"peak_tps"`
	AverageRate    float64 `json:"average_rate"`
	Approximate    bool    `json:"approximate,omitempty"`
	P95Unavailable bool    `json:"p95_unavailable,omitempty"`
}

type lightTimelinePoint struct {
	TimestampMs  int64   `json:"t_ms"`
	Label        string  `json:"label"`
	ActiveVUsers int64   `json:"vusers"`
	TPS          float64 `json:"tps"`
	TargetTPS    float64 `json:"target_tps,omitempty"`
	P95Ms        float64 `json:"p95_ms"`
	HasP95       bool    `json:"has_p95"`
	ErrorPct     float64 `json:"error_pct"`
	TotalTx      int64   `json:"total_tx,omitempty"`
	TotalErrors  int64   `json:"total_errors,omitempty"`
}

type lightSLARow struct {
	Name           string   `json:"name"`
	Volume         int64    `json:"volume"`
	P95Ms          float64  `json:"p95_ms"`
	SLAMs          float64  `json:"sla_ms,omitempty"`
	HasSLA         bool     `json:"has_sla"`
	ErrorPct       float64  `json:"error_pct"`
	Result         string   `json:"result"`
	ResultKind     string   `json:"result_kind"`
	LimitPct       *float64 `json:"limit_pct,omitempty"`
	Approximate    bool     `json:"approximate,omitempty"`
	P95Unavailable bool     `json:"p95_unavailable,omitempty"`
}

type lightErrorPattern struct {
	Signature  string   `json:"signature"`
	Sample     string   `json:"sample"`
	Count      int64    `json:"count"`
	FirstSeen  string   `json:"first_seen,omitempty"`
	LatestSeen string   `json:"latest_seen,omitempty"`
	Actions    []string `json:"actions,omitempty"`
}

type lightFindingRow struct {
	Severity string `json:"severity"`
	Title    string `json:"title,omitempty"`
	Summary  string `json:"summary"`
	Category string `json:"category,omitempty"`
}

type lightRootCauseSummary struct {
	Facts      []reportRootCauseRow          `json:"facts,omitempty"`
	Hypotheses []lightRootCauseHypothesisRow `json:"hypotheses,omitempty"`
	Groups     []reportRootCauseGroup        `json:"groups,omitempty"`
	Next       []string                      `json:"next_actions,omitempty"`
	// Chart is what changed without a cause that explains it, as an SVG data URI.
	Chart string `json:"chart,omitempty"`
}

type lightRootCauseHypothesisRow struct {
	Rank  int    `json:"rank"`
	Title string `json:"title"`
	// Strength is its confidence or severity.
	Strength string               `json:"strength,omitempty"`
	Rows     []reportRootCauseRow `json:"rows,omitempty"`
	// Chart is its cause against its symptom, as an SVG data URI.
	Chart string `json:"chart,omitempty"`
}

type lightTimeAnatomyRow struct {
	Name          string  `json:"name"`
	Instances     int64   `json:"instances"`
	Failed        int64   `json:"failed"`
	SLAStatus     string  `json:"sla_status,omitempty"`
	AvgDurationMs float64 `json:"avg_ms"`
	P95Ms         float64 `json:"p95_ms"`
	DNSMs         float64 `json:"dns_ms"`
	ConnectMs     float64 `json:"connect_ms"`
	TLSMs         float64 `json:"tls_ms"`
	ServerMs      float64 `json:"server_ms"`
	DownloadMs    float64 `json:"download_ms"`
	NonRequestMs  float64 `json:"non_request_ms"`
}

type lightBrowserSummary struct {
	Live         *BrowserLiveMetrics                  `json:"live,omitempty"`
	Documents    *protocolSummaryWrapper              `json:"documents,omitempty"`
	ByEngine     map[string]*BrowserEngineLiveMetrics `json:"by_engine,omitempty"`
	Navigation   string                               `json:"soft_navigation,omitempty"`
	FindingCount int                                  `json:"finding_count,omitempty"`
}

type protocolSummaryWrapper struct {
	DocumentLoads int64   `json:"document_loads"`
	AvgFCPMs      float64 `json:"avg_fcp_ms,omitempty"`
	AvgLCPMs      float64 `json:"avg_lcp_ms,omitempty"`
	AvgCLSScore   float64 `json:"avg_cls_score,omitempty"`
	AvgINPMs      float64 `json:"avg_inp_ms,omitempty"`
	AvgTTFBMs     float64 `json:"avg_ttfb_ms,omitempty"`
}

type lightBaselineSummary struct {
	BaselineTestIDs []string                `json:"baseline_test_ids,omitempty"`
	Verdict         string                  `json:"verdict,omitempty"`
	Summary         string                  `json:"summary,omitempty"`
	Warnings        []string                `json:"warnings,omitempty"`
	Rows            []lightBaselineDeltaRow `json:"rows,omitempty"`
	OmittedRows     int                     `json:"omitted_rows,omitempty"`
}

type lightBaselineDeltaRow struct {
	Name                  string   `json:"name"`
	Group                 string   `json:"group,omitempty"`
	Unit                  string   `json:"unit,omitempty"`
	CurrentP95            float64  `json:"current_p95"`
	BaseP95               float64  `json:"baseline_p95"`
	DeltaPct              *float64 `json:"delta_pct,omitempty"`
	CurrentP95Unavailable bool     `json:"current_p95_unavailable,omitempty"`
	BaseP95Unavailable    bool     `json:"baseline_p95_unavailable,omitempty"`
}

type lightSetupSummary struct {
	VUserGroups       []string                     `json:"vuser_groups,omitempty"`
	Targets           []RunArchiveTarget           `json:"targets,omitempty"`
	Completeness      *RunArchiveCompletenessScore `json:"completeness,omitempty"`
	Telemetry         *TelemetryAcceptanceVerdict  `json:"telemetry_acceptance,omitempty"`
	ChangeAttribution *RunArchiveChangeAttribution `json:"change_attribution,omitempty"`
	TerminationReason string                       `json:"termination_reason,omitempty"`
}

type lightTabMeta struct {
	ID    string
	Label string
}

var lightCanonicalTabs = []lightTabMeta{
	{ID: "verdict", Label: "Verdict"},
	{ID: "performance", Label: "Performance"},
	{ID: "time", Label: "Where time goes"},
	{ID: "errors", Label: "Errors"},
	{ID: "infrastructure", Label: "Infrastructure"},
	{ID: "browser", Label: "Browser"},
	{ID: "device", Label: "Device"},
	{ID: "comparison", Label: "Baseline comparison"},
	{ID: "setup", Label: "Setup & evidence"},
}

func lightTabForTarget(target string) string {
	switch target {
	case "verdict", "official_outcome", "executive_overview", "technical_overview", "sla_rollup", "sla_detail",
		"goal_attainment", "insights", "risk_summary", "root_cause", "rca", "recommendations", "signoff",
		"kpi_scorecard", "sla_scoreboard", "findings", "sla_margin", "report_authorship":
		return "verdict"
	case "graphs", "summary_timeline", "actions", "scalability", "latency_distribution", "load_impact",
		"soap", "llm_performance", "timeline", "group_breakdown", "soap_breakdown", "llm",
		"run_shape", "phases_timeline", "exemplars", "exemplar_scatter", "iteration_replay":
		return "performance"
	case "time_anatomy", "network_phases", "anatomy_stack", "connection", "payload":
		return "time"
	case "errors", "protocol_diagnostics", "error_patterns", "errors_timeline", "errors_state":
		return "errors"
	case "resources", "dashboard_panels", "resource_peaks", "system_under_test", "imported_dashboards",
		"infrastructure_timeline":
		return "infrastructure"
	case "browser", "browser_findings", "interaction_map", "journey_risk", "web2_migration":
		return "browser"
	case "device_experience":
		return "device"
	case "baseline_comparison", "release_trend":
		return "comparison"
	default:
		return "setup"
	}
}

func lightSectionTargetKey(sectionID string) string {
	trimmed := strings.TrimSpace(sectionID)
	if trimmed == "root_cause" {
		return "findings"
	}
	return trimmed
}

func lightBlockTargetKey(blockRef string) string {
	trimmed := strings.TrimSpace(blockRef)
	if after, ok := strings.CutPrefix(trimmed, reportBlockSectionPrefix); ok {
		return lightSectionTargetKey(after)
	}
	if after, ok := strings.CutPrefix(trimmed, reportBlockCardPrefix); ok {
		if after == "root_cause" {
			return "rca"
		}
		return after
	}
	return lightSectionTargetKey(trimmed)
}

func finiteLightFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func hasNonFiniteFloats(v reflect.Value, seen map[uintptr]struct{}) bool {
	if !v.IsValid() {
		return false
	}
	switch v.Kind() {
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		return math.IsNaN(f) || math.IsInf(f, 0)
	case reflect.Pointer:
		if v.IsNil() {
			return false
		}
		ptr := v.Pointer()
		if ptr != 0 {
			if _, ok := seen[ptr]; ok {
				return false
			}
			seen[ptr] = struct{}{}
		}
		return hasNonFiniteFloats(v.Elem(), seen)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f := v.Field(i)
			if !f.CanInterface() {
				continue
			}
			if hasNonFiniteFloats(f, seen) {
				return true
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if hasNonFiniteFloats(v.Index(i), seen) {
				return true
			}
		}
	case reflect.Map:
		if v.IsNil() {
			return false
		}
		for _, k := range v.MapKeys() {
			if hasNonFiniteFloats(v.MapIndex(k), seen) {
				return true
			}
		}
	}
	return false
}

func cloneAndSanitizeFloats(v reflect.Value, seen map[uintptr]reflect.Value) reflect.Value {
	if !v.IsValid() {
		return v
	}
	switch v.Kind() {
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return reflect.Zero(v.Type())
		}
		return v
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		ptr := v.Pointer()
		if ptr != 0 {
			if cloned, ok := seen[ptr]; ok {
				return cloned
			}
		}
		out := reflect.New(v.Type().Elem())
		if ptr != 0 {
			seen[ptr] = out
		}
		out.Elem().Set(cloneAndSanitizeFloats(v.Elem(), seen))
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := 0; i < v.NumField(); i++ {
			f := v.Field(i)
			if !out.Field(i).CanSet() || !f.CanInterface() {
				continue
			}
			out.Field(i).Set(cloneAndSanitizeFloats(f, seen))
		}
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(cloneAndSanitizeFloats(v.Index(i), seen))
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(cloneAndSanitizeFloats(v.Index(i), seen))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		for _, k := range v.MapKeys() {
			out.SetMapIndex(k, cloneAndSanitizeFloats(v.MapIndex(k), seen))
		}
		return out
	}
	return v
}

func lightSectionCommentKeys(target string) []string {
	switch target {
	case "executive_overview", "technical_overview", "kpi_scorecard":
		return []string{target, "overview"}
	case "verdict", "official_outcome":
		return []string{target, "decision", "business_impact"}
	case "sla_rollup", "sla_detail", "sla_scoreboard", "goal_attainment", "sla_margin":
		return []string{target, "sla"}
	case "graphs", "summary_timeline", "timeline", "actions", "group_breakdown", "scalability", "load_impact",
		"run_shape", "phases_timeline", "exemplars", "exemplar_scatter", "iteration_replay":
		return []string{target, "performance"}
	case "insights", "findings", "risk_summary":
		return []string{target, "risks", "bottlenecks", "errors"}
	case "root_cause", "rca", "time_anatomy", "network_phases", "anatomy_stack", "connection", "payload",
		"resources", "resource_peaks", "dashboard_panels", "imported_dashboards", "system_under_test", "infrastructure_timeline":
		return []string{target, "bottlenecks"}
	case "errors", "error_patterns", "protocol_diagnostics", "errors_timeline", "errors_state":
		return []string{target, "errors"}
	case "recommendations":
		return []string{"recommendations"}
	case "signoff":
		return []string{"signoff"}
	case "report_authorship":
		return []string{"report_authorship"}
	case "test_setup", "planned_observed_load", "setup", "audit_identity":
		return []string{target, "audit_scope"}
	default:
		return []string{target}
	}
}

func lightSectionCommentForTarget(annotations *ReportAnnotations, target string) string {
	if annotations == nil || len(annotations.SectionComments) == 0 {
		return ""
	}
	for _, key := range lightSectionCommentKeys(target) {
		if text := strings.TrimSpace(annotations.SectionComments[key]); text != "" {
			return text
		}
	}
	return ""
}

// LightDashboardScriptCSPSource returns the single-quoted CSP hash source
// ('sha256-...') for the static interactive Light Dashboard runtime script so
// parent documents can authorize it inside sandboxed srcdoc preview iframes
// without enabling 'unsafe-inline'.
func LightDashboardScriptCSPSource() string {
	sum := sha256.Sum256([]byte(lightDashboardScript))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

func renderLightDashboardHTML(
	report *RunArchiveReport,
	profile RunArchiveReportProfile,
	annotations *ReportAnnotations,
	manifest *TestRunManifest,
	opts lightDashboardRenderOptions,
) ([]byte, string, error) {
	if report == nil {
		return nil, "", errors.New("run report is unavailable")
	}
	payload := buildLightDashboardPayload(report, profile, annotations, manifest, opts)
	if hasNonFiniteFloats(reflect.ValueOf(&payload), make(map[uintptr]struct{})) {
		sanitized := cloneAndSanitizeFloats(reflect.ValueOf(&payload).Elem(), make(map[uintptr]reflect.Value))
		payload = sanitized.Interface().(lightDashboardPayload)
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, "", fmt.Errorf("encode light dashboard payload: %w", err)
	}
	// Escape Unicode line separators that JS parsers treat as line terminators
	// when embedded in HTML; encoding/json already escapes <, >, and &.
	safeJSON := strings.ReplaceAll(string(rawJSON), "\u2028", `\u2028`)
	safeJSON = strings.ReplaceAll(safeJSON, "\u2029", `\u2029`)

	scriptSrc := LightDashboardScriptCSPSource()
	httpCSP := fmt.Sprintf("default-src 'none'; script-src %s; img-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'", scriptSrc)
	metaCSP := fmt.Sprintf("default-src 'none'; script-src %s; img-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'", scriptSrc)

	title := firstNonEmptyReportText(payload.TestName, payload.TestID, "APEX Load") + " — Interactive Light Dashboard"
	e := html.EscapeString

	var b strings.Builder
	b.Grow(len(lightDashboardCSS) + len(lightDashboardScript) + len(safeJSON) + 2048)
	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "<meta http-equiv=\"Content-Security-Policy\" content=\"%s\">\n", e(metaCSP))
	fmt.Fprintf(&b, "<title>%s</title>\n<style>\n", e(title))
	b.WriteString(lightDashboardCSS)
	b.WriteString("\n</style>\n</head>\n<body>\n<div id=\"app\" class=\"light-shell\">\n<noscript><p style=\"padding:16px\">JavaScript is required to view the interactive tabs and charts in this Light Dashboard. Open the full Run Results page in APEX Load to inspect all tables.</p></noscript>\n</div>\n")
	fmt.Fprintf(&b, "<script type=\"application/json\" id=\"apexload-light-data\">%s</script>\n", safeJSON)
	b.WriteString("<script>")
	b.WriteString(lightDashboardScript)
	b.WriteString("</script>\n</body>\n</html>\n")
	return []byte(b.String()), httpCSP, nil
}

func buildLightDashboardPayload(
	srcReport *RunArchiveReport,
	profile RunArchiveReportProfile,
	annotations *ReportAnnotations,
	manifest *TestRunManifest,
	opts lightDashboardRenderOptions,
) lightDashboardPayload {
	reportCopy := *srcReport
	report := &reportCopy
	if report.Verdict == nil && report.IntervalScope == nil {
		attachReportVerdictAndSLA(report)
	}
	if len(report.KPIs) == 0 {
		attachReportKPIs(report)
	}
	testID := ""
	testName := ""
	status := ""
	var startedAt, completedAt time.Time
	var vuserGroups []string
	termination := ""
	if report.Manifest != nil {
		testID = strings.TrimSpace(report.Manifest.TestID)
		testName = strings.TrimSpace(report.Manifest.TestName)
		status = strings.TrimSpace(report.Manifest.Status)
		if report.Manifest.Provenance.StartedAt != nil && !report.Manifest.Provenance.StartedAt.IsZero() {
			startedAt = *report.Manifest.Provenance.StartedAt
		} else {
			startedAt = report.Manifest.CreatedAt
		}
		completedAt = report.Manifest.CompletedAt
		for _, grp := range report.Manifest.Provenance.Groups {
			if name := strings.TrimSpace(grp.Name); name != "" {
				vuserGroups = append(vuserGroups, name)
			}
		}
		termination = report.Manifest.TerminationReason
	}
	if manifest != nil {
		if testID == "" {
			testID = strings.TrimSpace(manifest.TestID)
		}
		if testName == "" {
			testName = strings.TrimSpace(manifest.TestName)
		}
		if status == "" {
			status = strings.TrimSpace(manifest.Status)
		}
	}

	loc := report.TimeLocation
	if loc == nil {
		loc = time.UTC
	}
	fullURL := strings.TrimSpace(opts.FullReportURL)

	durationLabel := ""
	if !startedAt.IsZero() && !completedAt.IsZero() && completedAt.After(startedAt) {
		durationLabel = completedAt.Sub(startedAt).Round(time.Second).String()
	}

	defHeaderUnit := ""
	if opts.Definition != nil {
		defHeaderUnit = strings.TrimSpace(opts.Definition.HeaderUnit)
	}
	kpiDefault := reportSelectedKPIKey(report)
	if kpiDefault == "" || (kpiDefault == reportKPIPopulationUnknown && len(report.ByUnknown) == 0 && report.MetricPopulations[reportKPIPopulationUnknown].Transactions == 0 && report.KPIDefault != "") {
		kpiDefault = report.KPIDefault
	}
	renderData := buildRunArchiveReportRenderData(report, profile, annotations, manifest)
	payload := lightDashboardPayload{
		SchemaVersion:   "light-dashboard.v1",
		TestID:          testID,
		TestName:        firstNonEmptyReportText(testName, testID, "Run Report"),
		HeaderUnit:      firstNonEmptyReportText(defHeaderUnit, profile.headerUnit(), defaultReportHeaderUnit),
		ProfileID:       firstNonEmptyReportText(profile.ID, "engineer"),
		ProfileLabel:    firstNonEmptyReportText(profile.Label, profile.ID, "Engineer"),
		Status:          status,
		TimeZone:        loc.String(),
		DurationLabel:   durationLabel,
		FullReportURL:   fullURL,
		PreviewEditable: opts.PreviewEditable,
		GeneratedAt:     time.Now().In(loc).Format(time.RFC3339),
		Verdict:         report.Verdict,
		Overview:        report.Overview,
		KPIs:            report.KPIs,
		KPIDefault:      kpiDefault,
		Population:      firstNonEmptyReportText(kpiDefault, report.SelectedPopulation, "transaction"),
		BreachWindows:   report.BreachWindows,
		Scalability:     report.Scalability,
		ResourcePeaks:   &report.ResourcePeaks,
		Dashboards:      report.DashboardPanels,
		ReleaseTrend:    report.ReleaseTrend,
	}
	if !startedAt.IsZero() {
		payload.StartedAt = formatReportDateTimeIn(startedAt, loc)
	}
	if !completedAt.IsZero() {
		payload.CompletedAt = formatReportDateTimeIn(completedAt, loc)
	}
	if annotations != nil {
		notes := &lightAnnotationsSummary{
			Title:              strings.TrimSpace(annotations.Title),
			PreparedBy:         strings.TrimSpace(annotations.PreparedBy),
			ExecutiveNarrative: strings.TrimSpace(annotations.ExecutiveNarrative),
			SectionComments:    annotations.SectionComments,
		}
		if report.IntervalScope == nil && strings.TrimSpace(annotations.VerdictOverride) != "" {
			notes.VerdictOverride = strings.TrimSpace(annotations.VerdictOverride)
			notes.VerdictExplanation = strings.TrimSpace(annotations.VerdictExplanation)
			if payload.Verdict != nil {
				overridden := applyVerdictOverride(notes.VerdictOverride, notes.VerdictExplanation, *payload.Verdict)
				payload.Verdict = &overridden
			}
		}
		if notes.Title != "" || notes.PreparedBy != "" || notes.ExecutiveNarrative != "" || notes.VerdictOverride != "" || len(notes.SectionComments) > 0 {
			payload.Annotations = notes
		}
	}

	payload.Transactions = buildLightTransactions(report)
	payload.Groups = buildLightGroups(report)
	payload.Timeline = buildLightTimeline(report.SummaryTimeline, loc)
	if len(report.LoadLevelSummaries) > maxLightLoadStages {
		payload.LoadStages = append([]RunArchiveLoadLevelSummary(nil), report.LoadLevelSummaries[:maxLightLoadStages]...)
	} else if len(report.LoadLevelSummaries) > 0 {
		payload.LoadStages = append([]RunArchiveLoadLevelSummary(nil), report.LoadLevelSummaries...)
	}
	payload.SLARows, payload.SLATruncated = buildLightSLARows(report.SLARows)
	payload.ErrorPatterns, payload.ErrorsTruncated = buildLightErrorPatterns(report.ErrorPatterns)
	payload.Findings = buildLightFindings(report, annotations, &renderData)
	payload.Insights = buildLightInsights(report)
	payload.RootCause = buildLightRootCause(&renderData, loc)
	payload.TimeAnatomy = buildLightTimeAnatomy(report.TimeAnatomy)
	if report.NetworkPhases.Samples > 0 || report.NetworkPhases.Overall.Count > 0 {
		netCopy := RunArchiveNetworkPhaseSummary{
			Samples:       report.NetworkPhases.Samples,
			Overall:       report.NetworkPhases.Overall,
			ByHTTPVersion: report.NetworkPhases.ByHTTPVersion,
			VersionMix:    report.NetworkPhases.VersionMix,
		}
		payload.NetworkPhases = &netCopy
	}
	payload.Browser = buildLightBrowserSummary(report)
	payload.Baseline = buildLightBaselineSummary(report.BaselineComparison)
	payload.Setup = buildLightSetupSummary(report, vuserGroups, termination)

	if opts.Definition != nil {
		defProfile := profile
		if defProfile.definition == nil {
			var defProv composeProvenance
			if opts.Provenance != nil {
				defProv = *opts.Provenance
			}
			if resolved, rErr := reportProfileForComposition(*opts.Definition, buildCapturedBlocks(*opts.Definition, opts.Snapshots, defProv)); rErr == nil {
				defProfile = resolved
			}
		}
		_, defNotCaptured := reportApplicableSections(defProfile, &renderData)
		payload.NotCaptured = defNotCaptured
	} else if profile.definition != nil && len(profile.definition.NotCaptured) > 0 {
		payload.NotCaptured = append([]string(nil), profile.definition.NotCaptured...)
	}

	// Build blocks & non-empty tabs.
	snapByIndex := make(map[int]validatedSnapshot, len(opts.Snapshots))
	for _, snap := range opts.Snapshots {
		snapByIndex[snap.BlockIndex] = snap
	}

	var blocks []lightBlockSpec
	if opts.Definition != nil {
		for idx, ref := range opts.Definition.Blocks {
			if ref.Hidden {
				continue
			}
			spec, known := lookupReportBlock(ref.Block)
			target := lightBlockTargetKey(ref.Block)
			rawSection := strings.TrimPrefix(strings.TrimSpace(ref.Block), reportBlockSectionPrefix)
			snap, hasSnap := snapByIndex[idx]
			title := firstNonEmptyReportText(strings.TrimSpace(ref.Title), spec.Label, reportSectionTitle(rawSection), reportSectionTitle(target), ref.Block)
			hasData := hasSnap
			matchedSectionID := ""
			if !hasData && known {
				mode := ""
				if ref.View != nil {
					mode = strings.TrimSpace(ref.View.Mode)
				}
				fallbacks := spec.fallbackSections(profile.ID, mode)
				for _, fb := range fallbacks {
					fbTarget := lightSectionTargetKey(fb)
					if lightSectionApplicableForLightHTML(fb, fbTarget, &renderData, &payload) {
						matchedSectionID = fb
						if spec.Kind == reportBlockKindSection || !lightUsesRichInteractiveWidget(target, &payload) {
							target = fbTarget
						}
						hasData = true
						break
					}
				}
				if !hasData {
					for _, fb := range fallbacks {
						if lightSectionCapturedByRun(fb, &renderData) {
							fbTarget := lightSectionTargetKey(fb)
							matchedSectionID = fb
							if spec.Kind == reportBlockKindSection || !lightUsesRichInteractiveWidget(target, &payload) {
								target = fbTarget
							}
							hasData = true
							break
						}
					}
				}
			}
			var caveat string
			if !hasData && known && spec.Caveat != nil {
				caveat = spec.Caveat(&renderData)
				hasData = caveat != ""
			}
			if !hasData {
				if !opts.PreviewEditable {
					continue
				}
				caveat = "No " + title + " data was captured for this run."
			}
			comment := lightSectionCommentForTarget(annotations, target)
			var sectionLines []string
			if !hasSnap && hasData && matchedSectionID != "" && lightShouldAttachSectionLines(target, &payload) {
				sectionLines = buildLightSectionLines(matchedSectionID, &renderData, ref.View, comment)
			}
			if !hasSnap && hasData && !lightUsesRichInteractiveWidget(target, &payload) && len(sectionLines) == 0 && caveat == "" {
				caveat = "No " + strings.ToLower(title) + " recorded for this run."
			}
			var winFromMs, winToMs int64
			if ref.View != nil && ref.View.Window != nil {
				if win := resolveReportWindow(report, ref.View.Window); win.bounded() {
					winFromMs = win.From.UnixMilli()
					winToMs = win.To.UnixMilli()
				}
			}
			block := lightBlockSpec{
				ID:           firstNonEmptyReportText(strings.TrimSpace(ref.ID), fmt.Sprintf("block-%d", idx)),
				BlockType:    ref.Block,
				TargetKey:    target,
				TabID:        lightTabForTarget(target),
				Title:        title,
				Note:         strings.TrimSpace(ref.Note),
				Comment:      comment,
				Caveat:       caveat,
				SectionLines: sectionLines,
				View:         ref.View,
				WindowFromMs: winFromMs,
				WindowToMs:   winToMs,
			}
			if hasSnap {
				block.Snapshot = projectLightSnapshot(snap)
				if opts.Provenance != nil {
					block.Provenance = opts.Provenance.statement(snap.Scope)
				}
			}
			blocks = append(blocks, block)
		}
	} else {
		order := profile.SectionOrder
		if len(order) == 0 {
			order = profile.IncludedSections
		}
		seen := make(map[string]struct{}, len(order))
		for idx, sec := range order {
			target := lightSectionTargetKey(sec)
			if _, dup := seen[sec]; dup {
				continue
			}
			seen[sec] = struct{}{}
			if !lightSectionApplicableForLightHTML(sec, target, &renderData, &payload) {
				continue
			}
			comment := lightSectionCommentForTarget(annotations, target)
			var sectionLines []string
			if lightShouldAttachSectionLines(target, &payload) {
				sectionLines = buildLightSectionLines(sec, &renderData, nil, comment)
			}
			blocks = append(blocks, lightBlockSpec{
				ID:           fmt.Sprintf("sec-%d-%s", idx, sec),
				BlockType:    reportBlockSectionPrefix + sec,
				TargetKey:    target,
				TabID:        lightTabForTarget(target),
				Title:        reportSectionTitle(sec),
				Comment:      comment,
				SectionLines: sectionLines,
			})
		}
	}

	tabBlocks := make(map[string][]string)
	for _, blk := range blocks {
		tabBlocks[blk.TabID] = append(tabBlocks[blk.TabID], blk.ID)
	}
	tabs := make([]lightTabSpec, 0, len(lightCanonicalTabs))
	for _, meta := range lightCanonicalTabs {
		ids := tabBlocks[meta.ID]
		if len(ids) == 0 {
			continue
		}
		badge := ""
		switch meta.ID {
		case "verdict":
			if payload.Verdict != nil {
				badge = payload.Verdict.Status
			}
		case "errors":
			if errCount, _ := lightEffectiveErrorStats(&payload); errCount > 0 {
				badge = fmt.Sprintf("%d", errCount)
			}
		}
		tabs = append(tabs, lightTabSpec{
			ID:       meta.ID,
			Label:    meta.Label,
			Badge:    badge,
			BlockIDs: ids,
		})
	}
	payload.Blocks = blocks
	payload.Tabs = tabs
	return payload
}

func projectLightSnapshot(snap validatedSnapshot) *lightCapturedSnapshot {
	out := &lightCapturedSnapshot{
		Scope:  snap.Scope,
		Facts:  snap.Facts,
		Tables: snap.Tables,
		Notes:  snap.Notes,
	}
	for _, fig := range snap.Figures {
		if len(fig.PNG) == 0 {
			continue
		}
		out.Figures = append(out.Figures, lightCapturedImage{
			ID:     fig.ChartID,
			Title:  fig.Title,
			Alt:    fig.Alt,
			Data:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(fig.PNG),
			Width:  fig.Width,
			Height: fig.Height,
		})
	}
	return out
}

func buildLightTransactions(report *RunArchiveReport) map[string]lightTransactionSummary {
	out := make(map[string]lightTransactionSummary)
	if len(report.ByTransaction) > 0 {
		out["transaction"] = prioritizeLightTransactions("Transactions (Top 25)", "transactions", report.ByTransaction, report.SLARows)
		if reportKPICollapsible(report) {
			scriptOnly := make(map[string]RunArchiveActionStats, len(report.ByTransaction))
			for name, stats := range report.ByTransaction {
				if stats.Origin != archiveTransactionOriginAutoRequest {
					scriptOnly[name] = stats
				}
			}
			out[reportKPIPopulationScript] = prioritizeLightTransactions("Script Transactions (Top 25)", "transactions", scriptOnly, report.SLARows)
		}
	}
	if len(report.ByRequest) > 0 {
		out["action"] = prioritizeLightTransactions("Requests (Top 25)", "requests", report.ByRequest, nil)
	}
	if len(report.ByUnknown) > 0 {
		out["unknown"] = prioritizeLightTransactions("Unclassified Records (Top 25)", "records", report.ByUnknown, nil)
	}
	if len(out) == 0 && len(report.ByAction) > 0 {
		out["action"] = prioritizeLightTransactions("Actions (Top 25)", "actions", report.ByAction, report.SLARows)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func prioritizeLightTransactions(label, noun string, source map[string]RunArchiveActionStats, slaRows map[string]SLAComplianceRow) lightTransactionSummary {
	type entry struct {
		name  string
		stats RunArchiveActionStats
		sla   SLAComplianceRow
		has   bool
		prio  int
	}
	items := make([]entry, 0, len(source))
	for name, stats := range source {
		row, ok := slaRows[name]
		prio := 2
		if ok {
			switch row.ResultKind {
			case "fail":
				prio = 0
			case "warn":
				prio = 1
			}
		}
		items = append(items, entry{name: name, stats: stats, sla: row, has: ok, prio: prio})
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.prio != b.prio {
			return a.prio < b.prio
		}
		if a.stats.Errors != b.stats.Errors {
			return a.stats.Errors > b.stats.Errors
		}
		if aP95, bP95 := lightSortP95(a.stats.P95Ms, a.stats.PercentileQuality), lightSortP95(b.stats.P95Ms, b.stats.PercentileQuality); aP95 != bP95 {
			return aP95 > bP95
		}
		if a.stats.Transactions != b.stats.Transactions {
			return a.stats.Transactions > b.stats.Transactions
		}
		return a.name < b.name
	})

	limit := min(len(items), maxLightTransactions)
	rows := make([]lightTransactionRow, 0, limit+1)
	for i := 0; i < limit; i++ {
		it := items[i]
		r := lightTransactionRow{
			Name:           it.name,
			Origin:         it.stats.Origin,
			Transactions:   it.stats.Transactions,
			Errors:         it.stats.Errors,
			ErrorPct:       it.stats.ErrorPct,
			AvgResponseMs:  it.stats.AvgResponseMs,
			MinResponseMs:  it.stats.MinResponseMs,
			P50Ms:          it.stats.P50Ms,
			P90Ms:          it.stats.P90Ms,
			P95Ms:          it.stats.P95Ms,
			P99Ms:          it.stats.P99Ms,
			MaxResponseMs:  it.stats.MaxResponseMs,
			PeakTPS:        it.stats.PeakTPS,
			Approximate:    archivePercentileAvailable(it.stats.PercentileQuality) && reportPercentileQualityDescription(it.stats.PercentileQuality) != "",
			P95Unavailable: !archivePercentileAvailable(it.stats.PercentileQuality),
		}
		if it.has {
			r.SLAResult = it.sla.Result
			r.SLAResultKind = it.sla.ResultKind
			r.SLAMs = it.sla.SLAMs
		}
		rows = append(rows, r)
	}
	omitted := len(items) - limit
	if omitted > 0 {
		var txTotal, errTotal int64
		var weightedDur, minResp, maxResp, maxP95 float64
		hasMin := false
		hasP95 := false
		for i := limit; i < len(items); i++ {
			st := items[i].stats
			txTotal += st.Transactions
			errTotal += st.Errors
			weightedDur += st.AvgResponseMs * float64(st.Transactions)
			if !hasMin || st.MinResponseMs < minResp {
				minResp = st.MinResponseMs
				hasMin = true
			}
			if st.MaxResponseMs > maxResp {
				maxResp = st.MaxResponseMs
			}
			if archivePercentileAvailable(st.PercentileQuality) && (!hasP95 || st.P95Ms > maxP95) {
				maxP95 = st.P95Ms
				hasP95 = true
			}
		}
		var errPct, avgMs float64
		if txTotal > 0 {
			errPct = float64(errTotal) * 100.0 / float64(txTotal)
			avgMs = weightedDur / float64(txTotal)
		}
		rows = append(rows, lightTransactionRow{
			Name:           fmt.Sprintf("(Other %d %s)", omitted, noun),
			Transactions:   txTotal,
			Errors:         errTotal,
			ErrorPct:       errPct,
			AvgResponseMs:  avgMs,
			MinResponseMs:  minResp,
			P95Ms:          maxP95,
			MaxResponseMs:  maxResp,
			Approximate:    hasP95,
			P95Unavailable: !hasP95,
			IsRollup:       true,
		})
	}
	return lightTransactionSummary{
		Label:        label,
		TotalCount:   len(items),
		ShownCount:   limit,
		OmittedCount: max(omitted, 0),
		Rows:         rows,
	}
}

func buildLightGroups(report *RunArchiveReport) map[string][]lightGroupSummaryRow {
	out := make(map[string][]lightGroupSummaryRow)
	groupLabel := func(raw string) string {
		if strings.TrimSpace(raw) == "" {
			return "No group"
		}
		return raw
	}
	for pop, groups := range report.GroupBreakdown {
		rows := make([]lightGroupSummaryRow, 0, len(groups))
		for name, gb := range groups {
			var rate float64
			if gb.Totals.AverageRate != nil {
				rate = *gb.Totals.AverageRate
			}
			hasP95 := archivePercentileAvailable(gb.Totals.PercentileQuality)
			rows = append(rows, lightGroupSummaryRow{
				Name:           groupLabel(name),
				Transactions:   gb.Totals.Transactions,
				Errors:         gb.Totals.Errors,
				ErrorPct:       gb.Totals.ErrorPct,
				AvgResponseMs:  gb.Totals.AvgResponseMs,
				P95Ms:          gb.Totals.P95Ms,
				P99Ms:          gb.Totals.P99Ms,
				PeakTPS:        gb.Totals.PeakTPS,
				AverageRate:    rate,
				Approximate:    hasP95 && reportPercentileQualityDescription(gb.Totals.PercentileQuality) != "",
				P95Unavailable: !hasP95,
			})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
		if len(rows) > 0 {
			out[pop] = rows
		}
	}
	if len(out) == 0 && len(report.ByGroup) > 0 {
		rows := make([]lightGroupSummaryRow, 0, len(report.ByGroup))
		for name, st := range report.ByGroup {
			hasP95 := archivePercentileAvailable(st.PercentileQuality)
			rows = append(rows, lightGroupSummaryRow{
				Name:           groupLabel(name),
				Transactions:   st.Transactions,
				Errors:         st.Errors,
				ErrorPct:       st.ErrorPct,
				AvgResponseMs:  st.AvgResponseMs,
				P95Ms:          st.P95Ms,
				P99Ms:          st.P99Ms,
				PeakTPS:        st.PeakTPS,
				Approximate:    hasP95 && reportPercentileQualityDescription(st.PercentileQuality) != "",
				P95Unavailable: !hasP95,
			})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
		out["overall"] = rows
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildLightTimeline(points []RunArchiveSummaryPoint, loc *time.Location) []lightTimelinePoint {
	n := len(points)
	if n == 0 {
		return nil
	}
	if loc == nil {
		loc = time.UTC
	}
	toPoint := func(p RunArchiveSummaryPoint) lightTimelinePoint {
		return lightTimelinePoint{
			TimestampMs:  p.Timestamp.UnixMilli(),
			Label:        p.Timestamp.In(loc).Format("15:04:05"),
			ActiveVUsers: p.ActiveVUsers,
			TPS:          p.TPS,
			TargetTPS:    p.TargetTPS,
			P95Ms:        p.P95Ms,
			HasP95:       p.HasP95(),
			ErrorPct:     p.ErrorPct,
			TotalTx:      p.TotalTx,
			TotalErrors:  p.TotalErrors,
		}
	}
	if n <= maxLightTimelinePoints {
		out := make([]lightTimelinePoint, n)
		for i, p := range points {
			out[i] = toPoint(p)
		}
		return out
	}

	// Preserve first, last, and bucket extrema across interior points so no spike is hidden.
	out := make([]lightTimelinePoint, 0, maxLightTimelinePoints)
	out = append(out, toPoint(points[0]))
	interiorBuckets := maxLightTimelinePoints - 2
	interiorCount := n - 2
	for b := 0; b < interiorBuckets; b++ {
		start := 1 + (b*interiorCount)/interiorBuckets
		end := 1 + ((b+1)*interiorCount)/interiorBuckets
		if end <= start {
			end = start + 1
		}
		if end > n-1 {
			end = n - 1
		}
		rep := toPoint(points[start])
		var sumTPS float64
		var totalTx, totalErr int64
		count := end - start
		for idx := start; idx < end; idx++ {
			cur := points[idx]
			sumTPS += cur.TPS
			totalTx += cur.TotalTx
			totalErr += cur.TotalErrors
			if cur.ActiveVUsers > rep.ActiveVUsers {
				rep.ActiveVUsers = cur.ActiveVUsers
			}
			if cur.HasP95() && (!rep.HasP95 || cur.P95Ms > rep.P95Ms) {
				rep.P95Ms = cur.P95Ms
				rep.HasP95 = true
			}
			if cur.ErrorPct > rep.ErrorPct {
				rep.ErrorPct = cur.ErrorPct
			}
			if cur.TargetTPS > rep.TargetTPS {
				rep.TargetTPS = cur.TargetTPS
			}
		}
		if count > 0 {
			rep.TPS = math.Round((sumTPS/float64(count))*100) / 100
		}
		rep.TotalTx = totalTx
		rep.TotalErrors = totalErr
		mid := start + count/2
		rep.TimestampMs = points[mid].Timestamp.UnixMilli()
		rep.Label = points[mid].Timestamp.In(loc).Format("15:04:05")
		out = append(out, rep)
	}
	out = append(out, toPoint(points[n-1]))
	return out
}

func buildLightSLARows(rows map[string]SLAComplianceRow) ([]lightSLARow, int) {
	if len(rows) == 0 {
		return nil, 0
	}
	list := make([]lightSLARow, 0, len(rows))
	for _, r := range rows {
		hasP95 := r.Volume > 0 && archivePercentileAvailable(r.PercentileQuality)
		list = append(list, lightSLARow{
			Name:           r.Name,
			Volume:         r.Volume,
			P95Ms:          r.P95Ms,
			SLAMs:          r.SLAMs,
			HasSLA:         r.HasSLA,
			ErrorPct:       r.ErrorPct,
			Result:         r.Result,
			ResultKind:     r.ResultKind,
			LimitPct:       r.LimitPct,
			Approximate:    hasP95 && reportPercentileQualityDescription(r.PercentileQuality) != "",
			P95Unavailable: !hasP95,
		})
	}
	prio := func(kind string) int {
		switch kind {
		case "fail":
			return 0
		case "warn":
			return 1
		case "pass":
			return 2
		default:
			return 3
		}
	}
	sort.Slice(list, func(i, j int) bool {
		pi, pj := prio(list[i].ResultKind), prio(list[j].ResultKind)
		if pi != pj {
			return pi < pj
		}
		slaP95 := func(r lightSLARow) float64 {
			if r.P95Unavailable {
				return -1
			}
			return finiteLightFloat(r.P95Ms)
		}
		if ai, aj := slaP95(list[i]), slaP95(list[j]); ai != aj {
			return ai > aj
		}
		return list[i].Name < list[j].Name
	})
	if len(list) > maxLightSLARows {
		return list[:maxLightSLARows], len(list) - maxLightSLARows
	}
	return list, 0
}

func truncateLightRunes(s string, limit int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}

func buildLightErrorPatterns(patterns []RunArchiveErrorPattern) ([]lightErrorPattern, int) {
	if len(patterns) == 0 {
		return nil, 0
	}
	sorted := append([]RunArchiveErrorPattern(nil), patterns...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Count != sorted[j].Count {
			return sorted[i].Count > sorted[j].Count
		}
		return sorted[i].Signature < sorted[j].Signature
	})
	limit := min(len(sorted), maxLightErrorPatterns)
	out := make([]lightErrorPattern, 0, limit)
	for i := 0; i < limit; i++ {
		p := sorted[i]
		actions := p.Actions
		if len(actions) > 5 {
			actions = actions[:5]
		}
		item := lightErrorPattern{
			Signature: truncateLightRunes(p.Signature, 200),
			Sample:    truncateLightRunes(p.Sample, 320),
			Count:     p.Count,
			Actions:   append([]string(nil), actions...),
		}
		if !p.FirstSeen.IsZero() {
			item.FirstSeen = p.FirstSeen.UTC().Format(time.RFC3339)
		}
		if !p.LatestSeen.IsZero() {
			item.LatestSeen = p.LatestSeen.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	return out, max(len(sorted)-limit, 0)
}

func buildLightFindings(report *RunArchiveReport, annotations *ReportAnnotations, renderData *runArchiveHTMLReportData) []lightFindingRow {
	var out []lightFindingRow
	if annotations != nil && len(annotations.Findings) > 0 {
		for _, f := range normalizeReportFindings(annotations.Findings) {
			out = append(out, lightFindingRow{
				Severity: firstNonEmptyReportText(f.Severity, "info"),
				Title:    f.Title,
				Summary:  firstNonEmptyReportText(f.Observed, f.Evidence, f.RootCause),
				Category: f.ID,
			})
		}
		return out
	}
	if renderData != nil && len(renderData.Findings) > 0 {
		for _, f := range renderData.Findings {
			out = append(out, lightFindingRow{
				Severity: firstNonEmptyReportText(f.Severity, "info"),
				Title:    f.Title,
				Summary:  firstNonEmptyReportText(f.Observed, f.Evidence, f.RootCause),
				Category: f.ID,
			})
		}
		return out
	}
	if report != nil {
		for _, f := range report.GeneratedFindings {
			out = append(out, lightFindingRow{
				Severity: firstNonEmptyReportText(f.Severity, "info"),
				Title:    f.Title,
				Summary:  firstNonEmptyReportText(f.Observed, f.Evidence, f.RootCause),
				Category: f.ID,
			})
		}
	}
	return out
}

func buildLightInsights(report *RunArchiveReport) []lightFindingRow {
	if report == nil || len(report.Insights) == 0 {
		return nil
	}
	out := make([]lightFindingRow, 0, len(report.Insights))
	for _, ins := range report.Insights {
		out = append(out, lightFindingRow{
			Severity: firstNonEmptyReportText(ins.Severity, "info"),
			Title:    ins.Subject,
			Summary:  ins.Sentence,
			Category: ins.ID,
		})
	}
	return out
}

func lightSortP95(p95 float64, quality string) float64 {
	if !archivePercentileAvailable(quality) {
		return -1
	}
	return finiteLightFloat(p95)
}

func lightEffectiveErrorStats(payload *lightDashboardPayload) (int64, float64) {
	if payload == nil {
		return 0, 0
	}
	key := firstNonEmptyReportText(payload.KPIDefault, payload.Population)
	if set, ok := payload.KPIs[key]; ok {
		pct := 0.0
		if set.Count > 0 && set.Errors > 0 {
			pct = float64(set.Errors) * 100.0 / float64(set.Count)
		}
		return set.Errors, pct
	}
	return payload.Overview.Errors, payload.Overview.ErrorPct
}

func lightUsesRichInteractiveWidget(target string, payload *lightDashboardPayload) bool {
	if payload == nil {
		return false
	}
	switch target {
	case "verdict", "official_outcome", "executive_overview", "technical_overview", "kpi_scorecard":
		return true
	case "goal_attainment":
		return payload.Overview.GoalAttainment != nil
	case "sla_rollup", "sla_detail", "sla_scoreboard":
		return len(payload.SLARows) > 0
	case "findings", "risk_summary":
		return len(payload.Findings) > 0
	case "insights":
		return len(payload.Insights) > 0
	case "rca":
		return payload.RootCause != nil
	case "graphs", "summary_timeline", "timeline":
		return len(payload.Timeline) > 0
	case "actions", "group_breakdown":
		return len(payload.Transactions) > 0 || len(payload.Groups) > 0
	case "scalability":
		return payload.Scalability != nil || len(payload.LoadStages) > 0
	case "time_anatomy", "anatomy_stack":
		return len(payload.TimeAnatomy) > 0
	case "network_phases", "connection":
		return payload.NetworkPhases != nil && payload.NetworkPhases.Overall.Count > 0
	case "errors", "error_patterns", "errors_state":
		errCount, _ := lightEffectiveErrorStats(payload)
		return len(payload.ErrorPatterns) > 0 || errCount > 0
	case "resources", "resource_peaks":
		return payload.ResourcePeaks != nil && payload.Overview.ResourceSamples > 0
	case "dashboard_panels", "imported_dashboards", "system_under_test":
		return payload.Dashboards != nil && len(payload.Dashboards.Dashboards) > 0
	case "browser":
		return payload.Browser != nil && payload.Browser.Documents != nil
	case "baseline_comparison":
		return payload.Baseline != nil
	case "release_trend":
		return payload.ReleaseTrend != nil
	case "targets":
		return payload.Setup != nil && len(payload.Setup.Targets) > 0
	default:
		return false
	}
}

func lightShouldAttachSectionLines(target string, payload *lightDashboardPayload) bool {
	return !lightUsesRichInteractiveWidget(target, payload) || target == "test_setup" || target == "planned_observed_load" || target == "setup" || target == "browser"
}

func lightSectionApplicableForLightHTML(sectionID, target string, renderData *runArchiveHTMLReportData, payload *lightDashboardPayload) bool {
	renderer, ok := reportSectionRegistry[sectionID]
	if !ok {
		return lightUsesRichInteractiveWidget(target, payload)
	}
	if renderer.Applies != nil && !renderer.Applies(renderData) {
		return false
	}
	switch sectionID {
	case "audit_identity", "authorization", "governance", "provenance":
		return renderData != nil && renderData.Report != nil && renderData.Report.Manifest != nil
	case "raw_exports", "generator_manifest", "schema_compatibility", "evidence_tiers",
		"artifact_integrity", "report_authorship", "telemetry_acceptance", "completeness",
		"change_attribution", "test_setup", "run_context",
		"verdict", "official_outcome", "executive_overview", "technical_overview":
		return true
	case "recommendations":
		hasText := renderData != nil && renderData.Annotations != nil &&
			(strings.TrimSpace(renderData.Annotations.SectionComments["recommendations"]) != "" ||
				strings.TrimSpace(renderData.Annotations.ExecutiveNarrative) != "")
		hasNext := payload != nil && payload.RootCause != nil && len(payload.RootCause.Next) > 0
		return hasText || hasNext
	case "signoff":
		return renderData != nil && renderData.Annotations != nil &&
			(strings.TrimSpace(renderData.Annotations.PreparedBy) != "" ||
				strings.TrimSpace(renderData.Annotations.VerdictOverride) != "" ||
				strings.TrimSpace(renderData.Annotations.SectionComments["signoff"]) != "")
	case "root_cause":
		return payload != nil && len(payload.Findings) > 0
	case "risk_summary":
		return payload != nil && (len(payload.Findings) > 0 || (renderData != nil && renderData.Annotations != nil && strings.TrimSpace(renderData.Annotations.SectionComments["risk_summary"]) != ""))
	case "sla_rollup", "sla_detail":
		return payload != nil && (len(payload.SLARows) > 0 || payload.Overview.GoalAttainment != nil)
	case "graphs", "summary_timeline":
		return payload != nil && len(payload.Timeline) > 0
	case "actions":
		return payload != nil && (len(payload.Transactions) > 0 || len(payload.Groups) > 0)
	case "network_phases":
		return payload != nil && payload.NetworkPhases != nil && payload.NetworkPhases.Overall.Count > 0
	case "errors":
		errCount, _ := lightEffectiveErrorStats(payload)
		return payload != nil && (len(payload.ErrorPatterns) > 0 || errCount > 0)
	case "resources":
		return payload != nil && payload.ResourcePeaks != nil && payload.Overview.ResourceSamples > 0
	case "baseline_comparison":
		return payload != nil && payload.Baseline != nil
	case "release_trend":
		return payload != nil && payload.ReleaseTrend != nil
	default:
		if renderer.Applies != nil {
			return true
		}
		return lightUsesRichInteractiveWidget(target, payload)
	}
}

func lightSectionCapturedByRun(sectionID string, renderData *runArchiveHTMLReportData) bool {
	renderer, ok := reportSectionRegistry[sectionID]
	if !ok {
		return false
	}
	if renderer.Applies != nil && !renderer.Applies(renderData) {
		return false
	}
	switch sectionID {
	case "audit_identity", "authorization", "governance", "provenance":
		return renderData != nil && renderData.Report != nil && renderData.Report.Manifest != nil
	default:
		return true
	}
}

func buildLightSectionLines(sectionID string, d *runArchiveHTMLReportData, view *ReportBlockView, commentAlreadyShown string) []string {
	if d == nil || d.Report == nil {
		return nil
	}
	renderer, ok := reportSectionRegistry[sectionID]
	if !ok || renderer.PDF == nil {
		return nil
	}
	var windowNote string
	if view != nil {
		copied := *d
		window := resolveReportWindow(d.Report, view.Window)
		copied.blockView, copied.blockWindow = view, &window
		if sectionID == "graphs" && window.bounded() {
			copied.Report = reportWindowedTimeline(d.Report, window)
			copied.Charts = buildReportCharts(copied.Report)
		}
		if sectionID == "graphs" && view.Window != nil {
			windowNote = window.statement(reportTimeLocation(copied.Report))
		}
		d = &copied
	}
	var raw []string
	if sectionID == reportSectionDeviceExperience {
		// The tab's few lines go to what a reader looks for first.
		lightDeviceExperienceLines(d, &raw)
	} else {
		renderer.PDF(d, &raw)
	}
	if windowNote != "" && len(raw) > 0 {
		raw = append(raw[:1], append([]string{windowNote}, raw[1:]...)...)
	}

	const (
		maxLines = 36
		maxRunes = 280
	)
	headingTitle := reportSectionTitle(sectionID)
	skipComment := strings.TrimSpace(commentAlreadyShown)
	out := make([]string, 0, min(len(raw), maxLines))
	dropped := 0
	appendClean := func(line string) {
		if len(out) >= maxLines {
			dropped++
			return
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			return
		}
		if cells, isTable := parseReportTableLine(trimmed); isTable {
			for ci := range cells {
				cellRunes := []rune(cells[ci])
				if len(cellRunes) > 96 {
					cells[ci] = string(cellRunes[:95]) + "…"
				}
			}
			out = append(out, "|"+strings.Join(cells, "|")+"|")
			return
		}
		runes := []rune(trimmed)
		if len(runes) > maxRunes {
			trimmed = string(runes[:maxRunes-1]) + "…"
		}
		out = append(out, trimmed)
	}
	for idx, line := range raw {
		rawTrimmed := strings.TrimSpace(line)
		if rawTrimmed == "" || strings.HasPrefix(rawTrimmed, reportDocumentChartMarker) {
			continue
		}
		trimmed := rawTrimmed
		if plain, isPlain := strings.CutPrefix(line, reportPDFPlainLineMarker); isPlain {
			trimmed = strings.TrimSpace(plain)
			if trimmed == "" {
				continue
			}
			// Keep client plain lines from being interpreted as pipe tables once the marker is stripped.
			if strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") {
				trimmed = "> " + trimmed
			}
		}
		if idx == 0 && (strings.EqualFold(trimmed, headingTitle) || strings.EqualFold(trimmed, renderer.Label)) {
			continue
		}
		if skipComment != "" && trimmed == skipComment {
			continue
		}
		appendClean(trimmed)
	}
	if sectionID == "recommendations" && d.RootCause != nil {
		for _, next := range d.RootCause.NextActions {
			if strings.TrimSpace(next) != "" {
				appendClean("- " + next)
			}
		}
	}
	if sectionID == "report_authorship" && d.Annotations != nil && len(d.Annotations.SectionComments) > 0 {
		for _, sec := range d.CommentarySections {
			if text := strings.TrimSpace(d.Annotations.SectionComments[sec.ID]); text != "" {
				appendClean(sec.Label + ": " + text)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	if dropped > 0 {
		out = append(out, fmt.Sprintf("%s of this section %s in the full report (the HTML, PDF and CSV exports).", reportCountNoun(int64(dropped), "more line", "more lines"), pluralVerb(int64(dropped))))
	}
	return out
}

// buildLightRootCause is the root cause the report's profile shows, in the rows
// and groups the other documents print, bounded for one self-contained page.
func buildLightRootCause(d *runArchiveHTMLReportData, loc *time.Location) *lightRootCauseSummary {
	if d == nil || d.RootCause == nil {
		return nil
	}
	view := d.RootCause
	hypotheses := d.RootCauseHypotheses
	if len(hypotheses) > maxLightHypotheses {
		hypotheses = hypotheses[:maxLightHypotheses]
	}
	out := &lightRootCauseSummary{Facts: lightRootCauseRows(reportRootCauseFacts(view, loc)), Next: append([]string(nil), view.NextActions...)}
	for _, h := range hypotheses {
		row := lightRootCauseHypothesisRow{
			Rank: h.Rank, Title: h.Title, Strength: h.Strength(), Rows: lightRootCauseRows(reportHypothesisRows(view, h, loc)),
		}
		if spec, ok := rcaDocumentChartSpec(view, h, loc); ok {
			row.Chart = lightPanelChart(spec)
		}
		out.Hypotheses = append(out.Hypotheses, row)
	}
	if spec, ok := rcaUnexplainedChartSpec(view, loc); ok {
		out.Chart = lightPanelChart(spec)
	}
	if more := len(d.RootCauseHypotheses) - len(hypotheses); more > 0 {
		out.Groups = append(out.Groups, reportRootCauseGroup{Items: []reportRootCauseItem{{Text: lightRootCauseMore(more)}}})
	}
	for _, group := range reportRootCauseGroups(view, d.RootCauseHypotheses, loc) {
		limit := min(len(group.Items), maxLightRootCauseItems)
		if group.Whole {
			limit = len(group.Items)
		}
		items := make([]reportRootCauseItem, 0, limit)
		for _, item := range group.Items[:limit] {
			items = append(items, reportRootCauseItem{Text: truncateLightRunes(item.Text, maxLightRootCauseRunes), Details: lightRootCauseTexts(item.Details)})
		}
		if more := len(group.Items) - len(items); more > 0 {
			items = append(items, reportRootCauseItem{Text: lightRootCauseMore(more)})
		}
		out.Groups = append(out.Groups, reportRootCauseGroup{Title: group.Title, Items: items})
	}
	return out
}

// lightPanelChart is a chart as an SVG data URI.
func lightPanelChart(spec reportDocumentChartSpec) string {
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svgPanelChart(spec)))
}

func lightRootCauseRows(rows []reportRootCauseRow) []reportRootCauseRow {
	out := make([]reportRootCauseRow, len(rows))
	for i, row := range rows {
		out[i] = reportRootCauseRow{Label: row.Label, Values: lightRootCauseTexts(row.Values)}
	}
	return out
}

func lightRootCauseTexts(values []string) []string {
	var out []string
	for _, value := range values[:min(len(values), maxLightRootCauseItems)] {
		out = append(out, truncateLightRunes(value, maxLightRootCauseRunes))
	}
	if more := len(values) - len(out); more > 0 {
		out = append(out, lightRootCauseMore(more))
	}
	return out
}

func lightRootCauseMore(n int) string {
	return fmt.Sprintf("%d more in the HTML, PDF and CSV exports.", n)
}

func buildLightTimeAnatomy(ta *RunArchiveTimeAnatomy) []lightTimeAnatomyRow {
	if ta == nil || len(ta.Transactions) == 0 {
		return nil
	}
	sorted := append([]RunArchiveTransactionAnatomy(nil), ta.Transactions...)
	sort.Slice(sorted, func(i, j int) bool {
		if ai, aj := finiteLightFloat(sorted[i].Duration.P95Ms), finiteLightFloat(sorted[j].Duration.P95Ms); ai != aj {
			return ai > aj
		}
		return sorted[i].Instances > sorted[j].Instances
	})
	limit := min(len(sorted), maxLightTimeAnatomyRows)
	out := make([]lightTimeAnatomyRow, 0, limit)
	for i := 0; i < limit; i++ {
		tx := sorted[i]
		p := tx.Decomposition.Phases
		out = append(out, lightTimeAnatomyRow{
			Name:          tx.Name,
			Instances:     tx.Instances,
			Failed:        tx.FailedInstances,
			SLAStatus:     tx.SLAStatus,
			AvgDurationMs: tx.Duration.AvgMs,
			P95Ms:         tx.Duration.P95Ms,
			DNSMs:         p.DNSMs,
			ConnectMs:     p.ConnectMs,
			TLSMs:         p.TLSMs,
			ServerMs:      p.ServerMs,
			DownloadMs:    p.DownloadMs,
			NonRequestMs:  tx.Decomposition.NonRequestMs,
		})
	}
	return out
}

func buildLightBrowserSummary(report *RunArchiveReport) *lightBrowserSummary {
	if report.Overview.Browser == nil && report.BrowserDocuments == nil && len(report.BrowserByEngine) == 0 {
		return nil
	}
	out := &lightBrowserSummary{
		Live:       report.Overview.Browser,
		ByEngine:   report.BrowserByEngine,
		Navigation: report.BrowserSoftNavigation,
	}
	if report.Overview.Browser != nil {
		out.Documents = &protocolSummaryWrapper{
			DocumentLoads: report.Overview.Browser.DocumentLoads,
			AvgFCPMs:      report.Overview.Browser.AvgFCPMs,
			AvgLCPMs:      report.Overview.Browser.AvgLCPMs,
			AvgCLSScore:   report.Overview.Browser.AvgCLSScore,
			AvgINPMs:      report.Overview.Browser.AvgINPMs,
			AvgTTFBMs:     report.Overview.Browser.AvgTTFBMs,
		}
	} else if report.BrowserDocuments != nil {
		docWrap := &protocolSummaryWrapper{}
		var fcpSum, lcpSum, clsSum, inpSum, ttfbSum float64
		var fcpCnt, lcpCnt, clsCnt, inpCnt, ttfbCnt int64
		for _, m := range report.BrowserDocuments.Metrics {
			if m.Distribution.Count > docWrap.DocumentLoads {
				docWrap.DocumentLoads = m.Distribution.Count
			}
			switch strings.ToLower(strings.TrimSpace(m.Metric)) {
			case "fcp":
				fcpSum += m.Distribution.Sum
				fcpCnt += m.Distribution.Count
			case "lcp":
				lcpSum += m.Distribution.Sum
				lcpCnt += m.Distribution.Count
			case "cls":
				clsSum += m.Distribution.Sum
				clsCnt += m.Distribution.Count
			case "inp":
				inpSum += m.Distribution.Sum
				inpCnt += m.Distribution.Count
			case "ttfb":
				ttfbSum += m.Distribution.Sum
				ttfbCnt += m.Distribution.Count
			}
		}
		if fcpCnt > 0 {
			docWrap.AvgFCPMs = fcpSum / float64(fcpCnt)
		}
		if lcpCnt > 0 {
			docWrap.AvgLCPMs = lcpSum / float64(lcpCnt)
		}
		if clsCnt > 0 {
			docWrap.AvgCLSScore = clsSum / float64(clsCnt)
		}
		if inpCnt > 0 {
			docWrap.AvgINPMs = inpSum / float64(inpCnt)
		}
		if ttfbCnt > 0 {
			docWrap.AvgTTFBMs = ttfbSum / float64(ttfbCnt)
		}
		out.Documents = docWrap
	}
	return out
}

func buildLightBaselineSummary(b *BaselineComparisonSnapshot) *lightBaselineSummary {
	if b == nil {
		return nil
	}
	out := &lightBaselineSummary{
		Warnings: append([]string(nil), b.Warnings...),
	}
	for _, base := range b.Baselines {
		out.BaselineTestIDs = append(out.BaselineTestIDs, base.ID)
	}
	if b.Verdict != nil {
		out.Verdict = b.Verdict.Status
		out.Summary = fmt.Sprintf("Baseline status %s (%d evaluated, %d unavailable)", b.Verdict.Status, b.Verdict.Evaluated, b.Verdict.Unavailable)
	}
	var baseID string
	if len(b.Baselines) > 0 {
		baseID = b.Baselines[0].ID
	}
	measHasP95 := func(m *BaselineMeasurement) bool {
		if m == nil {
			return false
		}
		if m.Successes > 0 {
			return true
		}
		return len(m.AvailableStatistics) > 0 && slices.Contains(m.AvailableStatistics, "p95")
	}
	allRows := make([]lightBaselineDeltaRow, 0, len(b.Transactions))
	for _, row := range b.Transactions {
		var curP95, prevP95 float64
		curHasP95 := measHasP95(row.Current)
		if row.Current != nil {
			curP95 = row.Current.P95
		}
		var prevHasP95 bool
		var deltaPct *float64
		if baseID != "" {
			if cell, ok := row.Baselines[baseID]; ok {
				prevHasP95 = measHasP95(cell.Measurement)
				if cell.Measurement != nil {
					prevP95 = cell.Measurement.P95
				}
				deltaPct = cell.DeltaPct
			}
		}
		allRows = append(allRows, lightBaselineDeltaRow{
			Name:                  row.Name,
			Group:                 row.Group,
			Unit:                  row.Unit,
			CurrentP95:            curP95,
			BaseP95:               prevP95,
			DeltaPct:              deltaPct,
			CurrentP95Unavailable: !curHasP95,
			BaseP95Unavailable:    !prevHasP95,
		})
	}
	hasFiniteDelta := func(d *float64) bool {
		return d != nil && !math.IsNaN(*d) && !math.IsInf(*d, 0)
	}
	sort.SliceStable(allRows, func(i, j int) bool {
		di, dj := hasFiniteDelta(allRows[i].DeltaPct), hasFiniteDelta(allRows[j].DeltaPct)
		if di != dj {
			return di
		}
		if di && dj && *allRows[i].DeltaPct != *allRows[j].DeltaPct {
			return *allRows[i].DeltaPct > *allRows[j].DeltaPct
		}
		if allRows[i].CurrentP95Unavailable != allRows[j].CurrentP95Unavailable {
			return !allRows[i].CurrentP95Unavailable
		}
		return allRows[i].CurrentP95 > allRows[j].CurrentP95
	})
	limit := min(len(allRows), maxLightBaselineRows)
	out.Rows = allRows[:limit]
	out.OmittedRows = max(len(allRows)-limit, 0)
	return out
}

func buildLightSetupSummary(report *RunArchiveReport, vuserGroups []string, termination string) *lightSetupSummary {
	out := &lightSetupSummary{
		VUserGroups:       vuserGroups,
		Targets:           report.Targets,
		Completeness:      &report.Completeness,
		Telemetry:         report.TelemetryAcceptance,
		ChangeAttribution: &report.ChangeAttribution,
		TerminationReason: termination,
	}
	return out
}
