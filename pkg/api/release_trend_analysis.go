package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// Regression thresholds for run-over-run trend analysis. Conservative defaults
// so the trend only flags meaningful regressions, not noise.
const (
	trendErrorPctRegressionPoints = 1.0  // error rate up by >1 percentage point
	trendAvgResponseRegressionPct = 10.0 // avg response up by >10%
	trendCompletenessDropPoints   = 10.0 // completeness down by >10 points
	trendLLMGoodputDropPoints     = 5.0  // LLM goodput down by >5 percentage points
)

// ReleaseTrendLLMSummary holds run-level LLM headline metrics and the workload
// digest (dataset SHA, arrival process, SLOs) required for comparable LLM
// regression flags.
type ReleaseTrendLLMSummary struct {
	WorkloadDigest     string  `json:"workload_digest,omitempty"`
	P95TTFTMs          float64 `json:"p95_ttft_ms,omitempty"`
	P95TPOTMs          float64 `json:"p95_tpot_ms,omitempty"`
	OutputTokensPerSec float64 `json:"output_tokens_per_sec,omitempty"`
	GoodputPct         float64 `json:"goodput_pct,omitempty"`
	ThrottleRatePct    float64 `json:"throttle_rate_pct,omitempty"`
	CostPerMillionUSD  float64 `json:"cost_per_million_usd,omitempty"`
}

// ReleaseTrendDeltas holds run-over-run changes vs the immediately prior run.
type ReleaseTrendDeltas struct {
	ErrorPctDelta       float64 `json:"error_pct_delta"`
	AvgResponseMsDelta  float64 `json:"avg_response_ms_delta"`
	AvgResponsePctDelta float64 `json:"avg_response_pct_delta"`
	PeakTPSDelta        float64 `json:"peak_tps_delta"`
	CompletenessDelta   float64 `json:"completeness_delta"`
	P95TTFTMsDelta      float64 `json:"p95_ttft_ms_delta,omitempty"`
	P95TPOTMsDelta      float64 `json:"p95_tpot_ms_delta,omitempty"`
	GoodputPctDelta     float64 `json:"goodput_pct_delta,omitempty"`
}

// ReleaseTrendPoint is one run in the series, with deltas and regression flags
// relative to the previous run.
type ReleaseTrendPoint struct {
	MetricPopulation string    `json:"metric_population,omitempty"`
	RunID            string    `json:"run_id"`
	RunName          string    `json:"run_name"`
	Status           string    `json:"status"`
	CompletedAt      time.Time `json:"completed_at"`
	Transactions     int64     `json:"transactions"`
	ErrorPct         float64   `json:"error_pct"`
	AvgResponseMs    float64   `json:"avg_response_ms"`
	PeakTPS          float64   `json:"peak_tps"`
	PeakActiveVUsers int64     `json:"peak_active_vusers"`
	CompletenessPct  float64   `json:"completeness_pct"`
	SLABreached      bool      `json:"sla_breached"`
	TelemetryStatus  string    `json:"telemetry_status,omitempty"`
	// ResponseNotTimed is set when none of the run's successes was timed:
	// AvgResponseMs is then no response time and a reader shows "Not timed".
	ResponseNotTimed bool `json:"response_not_timed,omitempty"`
	// IdleWaitSteps counts the device step runs whose time may include the
	// mobile driver's wait for the app to be still.
	IdleWaitSteps int64 `json:"idle_wait_steps,omitempty"`
	// ResponseNote says why the average response time is not judged against
	// the prior run, or that both runs' times may include that wait.
	ResponseNote string                  `json:"response_note,omitempty"`
	LLM          *ReleaseTrendLLMSummary `json:"llm,omitempty"`
	Deltas       *ReleaseTrendDeltas     `json:"deltas,omitempty"`
	Regressions  []string                `json:"regressions,omitempty"`
}

// ReleaseTrend is the multi-run trend analysis for a release.
type ReleaseTrend struct {
	ReleaseID string              `json:"release_id"`
	RunCount  int                 `json:"run_count"`
	Points    []ReleaseTrendPoint `json:"points"`
	Summary   ReleaseTrendSummary `json:"summary"`
}

// ReleaseTrendSummary highlights the latest run's health and the overall
// trajectory across the series.
type ReleaseTrendSummary struct {
	LatestRegressed     bool     `json:"latest_regressed"`
	LatestRegressions   []string `json:"latest_regressions,omitempty"`
	AvgResponseTrendPct float64  `json:"avg_response_trend_pct"`
	ErrorPctTrend       float64  `json:"error_pct_trend"`
}

// buildReleaseTrend converts archived runs into an ordered trend series with
// run-over-run deltas, per-run regression flags, and a first→last trajectory.
func buildReleaseTrend(releaseID string, runs []releaseTrendRun) ReleaseTrend {
	ordered := make([]releaseTrendRun, 0, len(runs))
	for _, run := range runs {
		if run.Test == nil || (run.Report == nil && run.Point == nil) {
			continue
		}
		ordered = append(ordered, run)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return releaseTrendRunCompletedAt(ordered[i]).Before(releaseTrendRunCompletedAt(ordered[j]))
	})

	points := make([]ReleaseTrendPoint, 0, len(ordered))
	for i, run := range ordered {
		point := trendPointFromRun(run)
		if i > 0 {
			prev := points[i-1]
			if comparableTrendPoints(prev, point) {
				point.ResponseNote, _ = trendResponseNote(prev, point)
				point.Deltas = computeTrendDeltas(prev, point)
				point.Regressions = detectTrendRegressions(prev, point)
			}
		}
		points = append(points, point)
	}

	trend := ReleaseTrend{
		ReleaseID: releaseID,
		RunCount:  len(points),
		Points:    points,
	}
	if len(points) > 0 {
		latest := points[len(points)-1]
		trend.Summary.LatestRegressed = len(latest.Regressions) > 0
		trend.Summary.LatestRegressions = latest.Regressions
	}
	if len(points) >= 2 && comparableTrendPoints(points[0], points[len(points)-1]) {
		first := points[0]
		last := points[len(points)-1]
		if _, judged := trendResponseNote(first, last); judged && first.AvgResponseMs > 0 {
			trend.Summary.AvgResponseTrendPct = (last.AvgResponseMs - first.AvgResponseMs) / first.AvgResponseMs * 100
		}
		trend.Summary.ErrorPctTrend = last.ErrorPct - first.ErrorPct
	}
	return trend
}

func trendPointFromRun(run releaseTrendRun) ReleaseTrendPoint {
	if run.Point != nil {
		point := *run.Point
		point.Deltas = nil
		point.Regressions = nil
		point.ResponseNote = ""
		return point
	}
	report := run.Report
	point := ReleaseTrendPoint{
		MetricPopulation: "unknown_archive_records",
		RunID:            run.Test.ID,
		RunName:          run.Test.Name,
		Status:           run.Test.Status,
		CompletedAt:      releaseTrendRunCompletedAt(run),
		Transactions:     report.Overview.Transactions,
		ErrorPct:         report.Overview.ErrorPct,
		AvgResponseMs:    report.Overview.AvgResponseMs,
		PeakTPS:          report.Overview.PeakTPS,
		PeakActiveVUsers: report.Overview.PeakActiveVUsers,
		CompletenessPct:  report.Completeness.ScorePct,
	}
	if named, ok := report.MetricPopulations["transaction"]; ok {
		point.MetricPopulation = "transaction"
		point.Transactions, point.ErrorPct, point.AvgResponseMs, point.PeakTPS = named.Transactions, named.ErrorPct, named.AvgResponseMs, named.PeakTPS
		point.ResponseNotTimed = named.latencyNotTimed()
	}
	if report.DeviceExperience != nil {
		point.IdleWaitSteps = report.DeviceExperience.IdleWaitSteps
	}
	if report.Manifest != nil {
		point.SLABreached = report.Manifest.SLABreached
	}
	if report.Overview.Telemetry != nil {
		point.TelemetryStatus = report.Overview.Telemetry.Status
	}
	if report.LLM != nil && report.LLM.TotalRequests > 0 {
		point.LLM = &ReleaseTrendLLMSummary{
			WorkloadDigest:     computeLLMWorkloadDigest(report.Manifest),
			P95TTFTMs:          report.LLM.TTFT.P95Ms,
			P95TPOTMs:          report.LLM.TPOT.P95Ms,
			OutputTokensPerSec: report.LLM.OutputTokensPerSec,
			GoodputPct:         report.LLM.GoodputPct,
			ThrottleRatePct:    report.LLM.ThrottleRatePct,
		}
	}
	return point
}

func computeLLMWorkloadDigest(manifest *RunArchiveManifest) string {
	if manifest == nil {
		return ""
	}
	prov := manifest.Provenance
	if manifest.InitialProvenance != nil {
		prov = *manifest.InitialProvenance
	}
	type digestInput struct {
		ComparisonFingerprint string   `json:"comparison_fingerprint,omitempty"`
		ScenarioID            string   `json:"scenario_id,omitempty"`
		TotalVUsers           int      `json:"total_vusers,omitempty"`
		Duration              string   `json:"duration,omitempty"`
		GroupScripts          []string `json:"group_scripts,omitempty"`
	}
	in := digestInput{
		ComparisonFingerprint: prov.ComparisonFingerprint,
		ScenarioID:            prov.ScenarioID,
		TotalVUsers:           prov.TotalVUsers,
		Duration:              prov.Duration,
	}
	for _, g := range prov.Groups {
		in.GroupScripts = append(in.GroupScripts, g.Name+":"+g.ScriptID+":"+g.TargetDuration)
	}
	sort.Strings(in.GroupScripts)
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func comparableTrendPoints(a, b ReleaseTrendPoint) bool {
	return a.MetricPopulation == b.MetricPopulation && a.Transactions > 0 && b.Transactions > 0
}

func comparableLLMTrendPoints(a, b ReleaseTrendPoint) bool {
	return a.LLM != nil && b.LLM != nil && a.LLM.WorkloadDigest != "" && a.LLM.WorkloadDigest == b.LLM.WorkloadDigest
}

// trendResponsePair is the prior run and this run of a release trend.
type trendResponsePair [2]ReleaseTrendPoint

// noResponseTime reports a pair without two response times to compare.
func (pair trendResponsePair) noResponseTime() bool {
	return pair[0].noResponseTime() || pair[1].noResponseTime()
}

func (trend *RunArchiveReleaseTrendSummary) responsePair() trendResponsePair {
	pair := trendResponsePair{1: trend.Current}
	if trend.Baseline != nil {
		pair[0] = *trend.Baseline
	}
	return pair
}

// averageLatencyLine is the average latency of the prior run and this run, and
// the change when both have one.
func (trend *RunArchiveReleaseTrendSummary) averageLatencyLine() string {
	pair := trend.responsePair()
	line := fmt.Sprintf("Avg latency: %s -> %s", reportResponseTime(pair[0], pair[0].AvgResponseMs, formatReportMs), reportResponseTime(pair[1], pair[1].AvgResponseMs, formatReportMs))
	if pair.noResponseTime() {
		return line
	}
	return line + fmt.Sprintf(" (%+.1f ms / %+.1f%%)", trend.Deltas.AvgResponseMsDelta, trend.Deltas.AvgResponsePctDelta)
}

// trendResponseNote says whether the average response time of a run is
// judged against another run's, and why not, or what to know when it is.
func trendResponseNote(prev, cur ReleaseTrendPoint) (note string, judged bool) {
	switch {
	case prev.ResponseNotTimed || cur.ResponseNotTimed:
		run := "this run"
		if !cur.ResponseNotTimed {
			run = "the prior run"
		}
		return "Avg latency is not judged: no success of " + run + " was timed (" + dsl.TransactionSLANotTimedReason + ").", false
	case prev.IdleWaitSteps > 0 && cur.IdleWaitSteps > 0:
		return "Avg latency of both runs may include the mobile driver's wait for the app to be still (warning " + protocol.WarningIdleWaitIncluded + ").", true
	case prev.IdleWaitSteps > 0 || cur.IdleWaitSteps > 0:
		run := "this run"
		if cur.IdleWaitSteps == 0 {
			run = "the prior run"
		}
		return "Avg latency is not judged: only the times of " + run + " may include the mobile driver's wait for the app to be still (warning " + protocol.WarningIdleWaitIncluded + ").", false
	}
	return "", true
}

func computeTrendDeltas(prev, cur ReleaseTrendPoint) *ReleaseTrendDeltas {
	deltas := &ReleaseTrendDeltas{
		ErrorPctDelta:      cur.ErrorPct - prev.ErrorPct,
		AvgResponseMsDelta: cur.AvgResponseMs - prev.AvgResponseMs,
		PeakTPSDelta:       cur.PeakTPS - prev.PeakTPS,
		CompletenessDelta:  cur.CompletenessPct - prev.CompletenessPct,
	}
	if prev.ResponseNotTimed || cur.ResponseNotTimed {
		deltas.AvgResponseMsDelta = 0
	} else if prev.AvgResponseMs > 0 {
		deltas.AvgResponsePctDelta = (cur.AvgResponseMs - prev.AvgResponseMs) / prev.AvgResponseMs * 100
	}
	if comparableLLMTrendPoints(prev, cur) {
		deltas.P95TTFTMsDelta = cur.LLM.P95TTFTMs - prev.LLM.P95TTFTMs
		deltas.P95TPOTMsDelta = cur.LLM.P95TPOTMs - prev.LLM.P95TPOTMs
		deltas.GoodputPctDelta = cur.LLM.GoodputPct - prev.LLM.GoodputPct
	}
	return deltas
}

// detectTrendRegressions flags a run as regressed vs the previous run when a key
// quality metric crosses its threshold.
func detectTrendRegressions(prev, cur ReleaseTrendPoint) []string {
	regressions := make([]string, 0, 4)
	if cur.ErrorPct-prev.ErrorPct > trendErrorPctRegressionPoints {
		regressions = append(regressions, "error rate regressed")
	}
	if _, judged := trendResponseNote(prev, cur); judged && prev.AvgResponseMs > 0 && (cur.AvgResponseMs-prev.AvgResponseMs)/prev.AvgResponseMs*100 > trendAvgResponseRegressionPct {
		regressions = append(regressions, "avg response time regressed")
	}
	if !prev.SLABreached && cur.SLABreached {
		regressions = append(regressions, "SLA newly breached")
	}
	if prev.CompletenessPct-cur.CompletenessPct > trendCompletenessDropPoints {
		regressions = append(regressions, "run completeness dropped")
	}
	if comparableLLMTrendPoints(prev, cur) {
		if prev.LLM.P95TTFTMs > 0 && (cur.LLM.P95TTFTMs-prev.LLM.P95TTFTMs)/prev.LLM.P95TTFTMs*100 > trendAvgResponseRegressionPct {
			regressions = append(regressions, "LLM TTFT P95 regressed")
		}
		if prev.LLM.P95TPOTMs > 0 && (cur.LLM.P95TPOTMs-prev.LLM.P95TPOTMs)/prev.LLM.P95TPOTMs*100 > trendAvgResponseRegressionPct {
			regressions = append(regressions, "LLM TPOT P95 regressed")
		}
		if prev.LLM.GoodputPct-cur.LLM.GoodputPct > trendLLMGoodputDropPoints {
			regressions = append(regressions, "LLM goodput dropped")
		}
	}
	if len(regressions) == 0 {
		return nil
	}
	return regressions
}

// RunArchiveReleaseTrendSummary is the compact, single-run slice of the multi-run
// ReleaseTrend that the executive archive report renders: this run measured against
// the immediately prior run in the same release, plus the release-wide first→last
// trajectory. It is attached at the storage-aware handler layer (which can read the
// sibling archives); buildRunArchiveReport stays a pure function of one record.
type RunArchiveReleaseTrendSummary struct {
	ReleaseName string              `json:"release_name,omitempty"`
	ReleaseID   string              `json:"release_id"`
	RunCount    int                 `json:"run_count"`
	HasBaseline bool                `json:"has_baseline"`
	Regressed   bool                `json:"regressed"`
	Regressions []string            `json:"regressions,omitempty"`
	Current     ReleaseTrendPoint   `json:"current"`
	Baseline    *ReleaseTrendPoint  `json:"baseline,omitempty"`
	Deltas      *ReleaseTrendDeltas `json:"deltas,omitempty"`
	Trajectory  ReleaseTrendSummary `json:"trajectory"`
	Note        string              `json:"note,omitempty"`
}

// buildRunArchiveReleaseTrendSummary distills a full ReleaseTrend down to the
// compact this-run-vs-prior-run view for runID. The prior run is the point that
// immediately precedes runID in completion-time order, so the deltas/regression
// flags are exactly those the multi-run analysis already computed for this run.
//
// Returns nil when runID is empty or is not represented in the trend series (e.g.
// the run has no release association, or its sibling archives were unreadable), so
// callers can treat a nil summary as "no release-over-release trend available".
// The first archived run in a release has no baseline; that case returns a non-nil
// summary with HasBaseline=false and an explanatory Note.
func buildRunArchiveReleaseTrendSummary(trend ReleaseTrend, runID string) *RunArchiveReleaseTrendSummary {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil
	}
	index := -1
	for i := range trend.Points {
		if trend.Points[i].RunID == runID {
			index = i
			break
		}
	}
	if index < 0 {
		return nil
	}

	current := trend.Points[index]
	// Surface the deltas/regressions at the top level so renderers read one place;
	// blank them on the embedded Current point so it stays a clean headline snapshot.
	deltas := current.Deltas
	regressions := current.Regressions
	current.Deltas = nil
	current.Regressions = nil

	summary := &RunArchiveReleaseTrendSummary{
		ReleaseID:   trend.ReleaseID,
		RunCount:    trend.RunCount,
		Current:     current,
		Regressed:   len(regressions) > 0,
		Regressions: regressions,
		Deltas:      deltas,
		Trajectory:  trend.Summary,
	}
	if index > 0 && comparableTrendPoints(trend.Points[index-1], current) {
		baseline := trend.Points[index-1]
		baseline.Deltas = nil
		baseline.Regressions = nil
		summary.HasBaseline = true
		summary.Baseline = &baseline
		summary.Note = current.ResponseNote
	} else {
		if current.Transactions == 0 || (index > 0 && trend.Points[index-1].Transactions == 0) {
			summary.Note = "No comparable samples: the current or prior run has no records in this metric population."
		} else if index > 0 {
			summary.Note = "Prior run uses a different or unknown metric population; a comparison is unavailable."
		} else {
			summary.Note = "First archived run for this release; no prior run to compare against."
		}
	}
	return summary
}
