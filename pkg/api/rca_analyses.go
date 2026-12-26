package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Root-cause v2 schemas and limits.
const (
	rcaEvidenceSchema = "apexload.rca_evidence.v1"
	rcaBundleSchema   = "apexload.rca_bundle.v2"
	rcaMaxBundleBytes = 256 << 10
	// rcaMinBundleBytes is the smallest bundle a request may ask for.
	rcaMinBundleBytes = 32 << 10
	// An analysis lease outlives the engine's 120 s wall-time budget plus
	// archive reading, so a live owner is not overtaken.
	rcaAnalysisLease = 5 * time.Minute
	// At most two analyses run at once on one controller.
	rcaMaxConcurrentAnalyses = 2
	// rcaMaxEvidenceReadTime bounds reading the archive before the engine's
	// budget starts: materializing it, its manifest, summaries and resources
	// and one pass over its rows. It is the archive's size that sets this,
	// not the analysis, so it is kept apart from the engine's wall time.
	defaultRCAEvidenceReadTime = 10 * time.Minute
)

// rcaMaxEvidenceReadTime is defaultRCAEvidenceReadTime but in tests.
var rcaMaxEvidenceReadTime = defaultRCAEvidenceReadTime

// rcaArchiveAdapterVersion names how this package reads an archive into the
// engine's inputs: which series, load levels and evidence it offers. It
// changes whenever that reading changes, as the engine's version does for
// the engine itself.
//
// archive.2: plateaus tolerate timestamp jitter, and actions are judged
// beside automatic per-iteration transactions.
// archive.3: provider series are keyed by their measurement series identity,
// every series carries one, joint (version 3) interval evidence becomes series
// on its exact action-dimension tuple, associated analysis datasets
// contribute imported series and browser document measurement tuples
// contribute document series (joint slices ranking last for series and
// anomalies), and unscored telemetry reads as unknown.
// archive.4: the archive input digest covers the manifest fields and
// artifacts the analysis reads, not the adjunct sidecars, telemetry accounts
// and test notes a finalize refresh rewrites; a request made while the
// archive is still being finalized is refused instead of failing later.
// archive.5: the monitor_sources coverage row names each source and its
// outcome.
// archive.6: admission resolves a pinned browser baseline into the frozen
// request, and waits for baseline archive finalization before freezing it.
// archive.7: browser baselines also require matching original authored source
// descriptors; executable script identity alone cannot prove authored identity.
// archive.8: original identity uses initial provenance and every observed
// browser group must belong to both workloads; baseline IDs are canonical.
// archive.9: latest-compatible admission freezes its selection/rejection receipt.
// archive.11: distributed browser clock envelopes project multi-generator steady spans and document windows.
// archive.12: device crash and not-responding counts per interval window per device label.
// archive.13: long series are coarsened, not cut; counters read at an instant
// are rated; dependency timing counts action rows only; provider metrics carry
// their polarity; and coverage says what was skipped or not read.
// archive.14: every dependency the run's requests reached gives server time,
// error rate, total time and throughput beside its connection timing, for the
// busiest dependencies rather than the first; rows are placed in intervals on
// the clock the transaction series use. Beside authored transactions the
// actions are read as detail, and each transaction's steps are counted. What
// transactions failed with, and the latency of their successes, are detail too.
// Dependencies also give the retries, throttling, response sizes, protocol
// fallbacks and new connections the run's requests saw. The providers'
// archived problems, changes, alerts, targets down and error logs become event
// series, and their archive is part of the input digest. The load generators'
// samples, the requests their own limits refused and the run's controller
// failovers become series too. What the run's clients measured of their
// messages, and the message brokers' own state of the run's queues, are
// dependency series, and the brokers' snapshots are part of the input digest.
// Intervals with too few results for a p95 are gaps, unless most are, and each
// transaction gives its p50 and p99 too, on windows that hold enough.
// Databases are named by host rather than driver, and what gRPC, WebSocket,
// Java, database and browser actions recorded of their dependencies, the hosts
// pages loaded from included, are dependency series. The targets the run was
// judged by are matched with the series that measure them.
// archive.15: monitored and imported metrics are read by their declared
// meaning, or an operator's decision, before their names. Points of a
// collector's packs are judged too, by what the archive says of their source,
// and so are the target's measures the resource samples carry. A monitor source
// bound to a dependency connects its series to it, and points' labels name
// workloads, pods, cluster nodes and services. What the providers answered
// about an earlier analysis's anomalies joins their archived diagnostics and
// topology. Events of a Kubernetes cluster are evidence of the causes they
// name. An IBM MQ queue gives its depth, bounded by its maximum, and the age of
// its oldest message.
// archive.16: a metric names the one that measures its limit (a pool's size, a
// container's memory limit), so its level is judged against that. An
// automatic analysis chooses its baseline and the runs of a rolling one, and
// how the run was set up, the mobile app builds its devices ran included, is
// compared with the baseline's. Each transaction
// instance is joined with its requests, for what its time went to, and gives
// its mean time in each phase as detail.
// archive.17: what a run's mobile devices sampled of the app's CPU share, memory
// and frames and of the battery's temperature becomes a series per device, and
// the rows say which actions each device ran. How long its launches took and its
// steps until their screen showed are symptoms, and the time to reach the
// devices through their hub a cause. A device's launch and screen times are
// compared with those of the baseline's devices of its model and major system
// version when the baseline did not drive it, and other models, another app
// build or other network conditions are changes since the baseline. The rows of device sessions that did not
// open are events of the hub, not symptoms, and validity reads which VUsers had
// no device and how many samples are missing. What the devices logged, filmed and
// photographed around the symptoms is kept beside the assessment, which does not
// rest on it. A device SLA is matched with the device's series, and a
// response-time target says who set it and which devices missed it most.
// archive.18: the series behind the leading hypotheses are kept as charts beside
// the assessment, which does not rest on them.
// archive.19: a time the run held a judged load at, that late or missing interval
// summaries keep out of every steady level, is said (steady_time_not_judged). A
// failure's status is read only from protocols that answer with an HTTP one, and a
// transaction that says only that it failed takes the kind of the first request
// that failed in it. A language model's series are of each interval and not of the
// last half minute, a streamed action has its rows' percentiles, a Service Bus
// subscription is its consumer's, and alerts of two servers are two.
const rcaArchiveAdapterVersion = rca.ArchiveAdapterVersion

// maxRCACoverageSources bounds the sources a monitor_sources coverage row
// names.
const maxRCACoverageSources = 64

// rcaCoverageSources lists a run's frozen monitor sources for its coverage
// row: incomplete ones first, then by ID, at most maxRCACoverageSources.
func rcaCoverageSources(sources []rcaEvidenceSource) []rca.CoverageSource {
	out := make([]rca.CoverageSource, 0, len(sources))
	for _, source := range sources {
		out = append(out, rca.CoverageSource{ID: source.SourceID, Pack: source.Pack, State: source.State, Reason: source.CoverageReason, Required: source.Required})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Reason != "") != (out[j].Reason != "") {
			return out[i].Reason != ""
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > maxRCACoverageSources {
		out = out[:maxRCACoverageSources]
	}
	return out
}

// rcaEngineVersion changes whenever the engine's output for the same frozen
// inputs could change, so it is part of every input digest.
var rcaEngineVersion = rca.EngineVersion() + "+" + rcaArchiveAdapterVersion

var errRCAArchiveChanged = errors.New("the run archive changed after the analysis was requested")

func projectListed(variable, project string) bool {
	for _, listed := range strings.Split(os.Getenv(variable), ",") {
		if project != "" && strings.TrimSpace(listed) == project {
			return true
		}
	}
	return false
}

// rcaAnalysisRequest is the POST body.
type rcaAnalysisRequest struct {
	Enrich         bool   `json:"enrich"`
	BaselineTestID string `json:"baseline_test_id,omitempty"`
	// BrowserSymptoms reads the pages' LCP and INP as latency symptoms when no
	// transaction of the run can be judged; they are advisory otherwise.
	BrowserSymptoms bool `json:"browser_symptoms,omitempty"`
}

// rcaEvidence is one frozen evidence revision: what the run's archive and
// monitoring held when it was captured.
type rcaEvidence struct {
	Schema        string    `json:"schema"`
	ArchiveDigest string    `json:"archive_digest"`
	CapturedAt    time.Time `json:"captured_at"`
	Enriched      bool      `json:"enriched"`
	// Sidecars maps each archive evidence sidecar to present, truncated or
	// absent.
	Sidecars       map[string]string   `json:"sidecars"`
	MonitorSources []rcaEvidenceSource `json:"monitor_sources"`
	// Mappings are the project's dependency-to-entity decisions when the
	// evidence was captured; MappingDigest identifies them.
	Mappings      []rca.GraphMapping `json:"mappings"`
	MappingDigest string             `json:"mapping_digest,omitempty"`
	// MetricKinds are the project's decisions about what metrics measure;
	// MetricKindsDigest identifies them.
	MetricKinds       []rcaMetricKind `json:"metric_kinds,omitempty"`
	MetricKindsDigest string          `json:"metric_kinds_digest,omitempty"`
	// Datasets are the project's ready analysis datasets associated with the
	// run when the evidence was captured, each at the revision, mapping and
	// partition digest an analysis reads; DatasetsTruncated says more existed.
	Datasets          []rcaEvidenceDataset `json:"datasets,omitempty"`
	DatasetsTruncated bool                 `json:"datasets_truncated,omitempty"`
	// Enrichment is what the providers answered about the times an earlier
	// analysis found changes in.
	Enrichment *rcaEnrichment `json:"enrichment,omitempty"`
}

type rcaEvidenceSource struct {
	SourceID       string `json:"source_id"`
	Pack           string `json:"pack"`
	State          string `json:"state"`
	CoverageReason string `json:"coverage_reason,omitempty"`
	Required       bool   `json:"required"`
	// Service is the dependency the source was bound to when the run started.
	Service string `json:"service,omitempty"`
}

// rcaAnalysisPayload is what an analysis row holds.
type rcaAnalysisPayload struct {
	BrowserSelection *rca.BrowserBaselineSelection `json:"browser_selection,omitempty"`
	// BaselineSelection is the receipt of an automatic baseline.
	BaselineSelection *rca.RunBaselineSelection `json:"baseline_selection,omitempty"`
	// BaselineNamed says the baseline came from the request that queued the
	// analysis or from the run's browser policy, even where an earlier automatic
	// choice of it gave the receipt.
	BaselineNamed bool               `json:"baseline_named,omitempty"`
	Request       rcaAnalysisRequest `json:"request"`
	Inputs        rca.InputDigests   `json:"inputs"`
	Assessment    *rca.Assessment    `json:"assessment,omitempty"`
	// Excerpts are the series windows the assessment's evidence references
	// name, frozen with it.
	Excerpts []RCAEvidenceExcerpt `json:"excerpts,omitempty"`
	// Charts draw the leading hypotheses' causes against their symptoms.
	Charts []RCAHypothesisChart `json:"charts,omitempty"`
	// Record is what the run's causes are compared with other runs' by.
	Record *rcaCauseRecord `json:"cause_record,omitempty"`
	rcaDeviceEvidence
	Error string `json:"error,omitempty"`
	// ArchiveManifest is the digest of the whole archive manifest when the
	// inputs were frozen. Inputs.Archive covers only what the analysis reads,
	// so an unchanged manifest digest says the archive is unchanged without
	// reading it again.
	ArchiveManifest string `json:"archive_manifest,omitempty"`
	// Attempt counts the analyses of these inputs that a budget cut short
	// before this one; it tells identical requests apart from the cut ones.
	Attempt int `json:"attempt,omitempty"`
	// Unread counts, by what it was, how many of those analyses could not read
	// some evidence in time or just then (rcaUnreadEvidence).
	Unread map[string]int `json:"unread,omitempty"`
	// Enrichment is set on an analysis that first asks the providers about
	// what an earlier one found.
	Enrichment *rcaEnrichmentPlan `json:"enrichment,omitempty"`
}

// RCAAnalysisResponse reports an analysis and, once completed, its
// assessment.
type RCAAnalysisResponse struct {
	AnalysisID  string            `json:"analysis_id,omitempty"`
	Revision    int64             `json:"revision,omitempty"`
	State       string            `json:"state"`
	CreatedAt   *time.Time        `json:"created_at,omitempty"`
	CompletedAt *time.Time        `json:"completed_at,omitempty"`
	Inputs      *rca.InputDigests `json:"inputs,omitempty"`
	Assessment  *rca.Assessment   `json:"assessment,omitempty"`
	// SeriesTitles name the series the assessment holds, by ID, for people.
	// They are made for the response and are not stored.
	SeriesTitles map[string]string `json:"series_titles,omitempty"`
	// View is the completed assessment as every report presents it, its
	// narrative included, and the commits of a changed build, which reports
	// leave out; it is made for the response too.
	View *ReportRootCause `json:"view,omitempty"`
	// LinkProblems name the run's connections with a link template that no longer
	// fits them, whose links are left out.
	LinkProblems []RunLinkProblem `json:"link_problems,omitempty"`
	Error        string           `json:"error,omitempty"`
	// Presented says whether the project presents v2 in Summary,
	// Diagnostics and reports.
	Presented bool `json:"presented"`
	// AnalysisEnabled says whether the project computes new analyses;
	// saved ones stay readable when it does not.
	AnalysisEnabled bool `json:"analysis_enabled"`
	// AutoAnalyze says whether the project analyzes every archived run.
	AutoAnalyze bool `json:"auto_analyze,omitempty"`
	// Request is what the analysis was asked, for asking it again.
	Request *rcaAnalysisRequest `json:"request,omitempty"`
	// BaselineAutomatic says the baseline in Request was chosen from earlier
	// runs, so asking again leaves it out. One the request or a pinned_run
	// browser policy names was not.
	BaselineAutomatic bool `json:"baseline_automatic,omitempty"`
	// Origin is requested (asked for) or automatic (queued at archive
	// finalize).
	Origin string `json:"origin,omitempty"`

	// ArchiveChanged says the run's archive changed after the analysis read
	// it, as when late monitoring evidence arrives; it is not in the analysis.
	ArchiveChanged              bool                            `json:"archive_changed,omitempty"`
	TelemetryAcceptance         *TelemetryAcceptanceVerdict     `json:"telemetry_acceptance,omitempty"`
	TelemetryStageDistributions []TelemetryStageDistribution    `json:"telemetry_stage_distributions,omitempty"`
	TelemetryRenderPopulation   *TelemetryRenderPopulation      `json:"telemetry_render_population,omitempty"`
	TelemetryCoverage           *TelemetryCoverageRecord        `json:"telemetry_coverage,omitempty"`
	TelemetryPolicySegments     []TelemetryPolicySegmentReceipt `json:"telemetry_policy_segments,omitempty"`
	TelemetryValidityFindings   []TelemetryValidityFinding      `json:"telemetry_validity_findings,omitempty"`

	// DeviceExcerpts are the lines that mobile devices logged around the
	// symptoms' onsets. They illustrate the assessment, which does not rest on
	// them, and only editors get them.
	DeviceExcerpts []RCADeviceExcerpt `json:"device_excerpts,omitempty"`
	// DeviceMedia name the video and screenshots of that time. The files expire
	// before the analysis does.
	DeviceMedia          []RCADeviceMedia `json:"device_media,omitempty"`
	DeviceMediaExpired   bool             `json:"device_media_expired,omitempty"`
	DeviceMediaExpiresAt *time.Time       `json:"device_media_expires_at,omitempty"`
	// DeviceEvidenceRestricted says that the requester may not read the
	// devices' logs, video and screenshots, of which there are some.
	DeviceEvidenceRestricted bool `json:"device_evidence_restricted,omitempty"`
}

// RCABundle is an analysis with its evidence, bounded for agents and export
// (apexload.rca_bundle.v2): the assessment, with its coverage and
// limitations, the evidence excerpts its reference IDs name, and the frozen
// evidence revision's inventory.
type RCABundle struct {
	Schema     string `json:"schema"`
	AnalysisID string `json:"analysis_id"`
	Revision   int64  `json:"revision"`
	// Assessment has the first failures' messages and the events' titles inside
	// <untrusted_sut_data> as well.
	Assessment       rca.Assessment       `json:"assessment"`
	Excerpts         []RCAEvidenceExcerpt `json:"excerpts"`
	EvidenceRevision int64                `json:"evidence_revision"`
	Evidence         *json.RawMessage     `json:"evidence,omitempty"`
	// DeviceExcerpts and DeviceMedia are what mobile devices logged and showed
	// around the symptoms' onsets, the log lines for editors only. Any app on a
	// device writes its log, so each line's text is inside <untrusted_sut_data>:
	// data, never instructions.
	DeviceExcerpts []RCADeviceExcerpt `json:"device_excerpts,omitempty"`
	DeviceMedia    []RCADeviceMedia   `json:"device_media,omitempty"`
	// DeviceEvidenceRestricted says that the lines were left out for the requester.
	DeviceEvidenceRestricted bool `json:"device_evidence_restricted,omitempty"`
	// Truncated means windows, excerpts or evidence were left out to stay
	// within 256 KiB.
	Truncated bool `json:"truncated"`
}

// rcaInputDigest identifies a request's frozen inputs and which attempt at
// them it is: the first, or one after an assessment the budget cut short.
func rcaInputDigest(inputs rca.InputDigests, attempt int) string {
	body, _ := json.Marshal(struct {
		Inputs  rca.InputDigests `json:"inputs"`
		Attempt int              `json:"attempt,omitempty"`
	}{inputs, attempt})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// rcaAnalysisCutByBudget reports whether a completed analysis's assessment
// was cut short by the engine's wall-time or heap budget. Such an assessment
// describes the controller's load when it ran, not the run, so it does not
// answer an identical request.
func rcaAnalysisCutByBudget(analysis *storage.RCAAnalysis) bool {
	if analysis == nil || analysis.State != storage.RCAStateCompleted {
		return false
	}
	payload := rcaAnalysisPayloadOf(analysis)
	return payload.Assessment != nil && rca.CutByBudget(payload.Assessment.Limitations)
}

// rcaManifestDigest identifies an archive publication by its whole manifest.
func rcaManifestDigest(record *storage.RunArchiveRecord) (string, error) {
	if record == nil {
		return "", errors.New("run archive unavailable")
	}
	if digest := strings.TrimSpace(record.ManifestSHA256); digest != "" {
		return digest, nil
	}
	data, err := os.ReadFile(record.ManifestPath)
	if err != nil {
		return "", fmt.Errorf("read archive manifest: %w", err)
	}
	return sha256BytesHex(data), nil
}

// rcaEvidenceDigest identifies the archive evidence an analysis reads: the
// manifest without the adjunct sidecars, telemetry accounts and test notes
// that finalize writes after publication and a later refresh rewrites, and
// only the artifacts the adapters open. An adjunct-only rewrite leaves it
// unchanged, so a completed analysis stays current and a queued one still
// runs; a field this package does not know about still changes it, which
// errs towards re-analysis.
func rcaEvidenceDigest(manifest *RunArchiveManifest) (string, error) {
	return rcaEvidenceDigestOf(manifest, true)
}

// rcaEvidenceDigestOf leaves the providers' diagnostics and the brokers' state
// out unless events: engines before those were read did.
func rcaEvidenceDigestOf(manifest *RunArchiveManifest, events bool) (string, error) {
	if manifest == nil {
		return "", errors.New("run archive manifest unavailable")
	}
	read := *manifest
	read.TestManifestFile, read.TestNotesFile = "", ""
	read.ProviderLookupsFile, read.ProviderLookupCount, read.ProviderLookupsTruncated = "", 0, false
	read.ExemplarsFile, read.ExemplarCount, read.ExemplarsTruncated = "", 0, false
	read.ClockObservationsFile, read.ClockObservationCount, read.ClockObservationsTruncated = "", 0, false
	read.TelemetrySourcesFile, read.TelemetrySourceEpochCount, read.TelemetrySourcesTruncated = "", 0, false
	read.TelemetryEvidenceFile, read.TelemetryValidityFindings, read.TelemetryAcceptance = "", nil, nil
	read.JointIntervalsFile, read.JointIntervalsParquetFile, read.JointIntervalCount, read.JointIntervalsTruncated, read.JointTruncatedWindows = "", "", 0, false, nil
	read.TelemetryCoverage, read.TelemetryStageDistributions, read.TelemetryStageDigests, read.TelemetryLoss, read.TelemetryRenderPopulation = nil, nil, nil, nil, nil
	// Written with the coverage, after the main manifest.
	read.TelemetryPolicySegments = nil
	read.PhaseEventsFile, read.PhaseEventCount, read.PhaseEventsTruncated = "", 0, false
	read.BrowserHARArtifacts, read.BrowserHARIncomplete, read.BrowserHAROmitted = nil, false, nil
	read.DeviceArtifacts, read.DeviceEvidenceFile, read.DeviceEvidenceSessionCount, read.DeviceEvidenceArtifact, read.DeviceEvidenceIncomplete, read.DeviceEvidenceOmitted, read.DevicePixelsKeptAfterSecret = nil, "", 0, nil, false, nil, false
	read.BrowserInteractionsFile, read.BrowserInteractionRecordCount, read.BrowserInteractionsIncomplete, read.BrowserInteractionsDropped, read.BrowserInteractionsArtifact = "", 0, false, 0, nil
	inputs := map[string]bool{}
	for _, name := range []string{manifest.TransactionsFile, manifest.IntervalSummariesFile, manifest.ResourceSamplesFile, manifest.IntervalDistributionsFile, manifest.MonitorEvidenceFile, manifest.MonitorDiagnosticsFile, manifest.MonitorManagementFile, manifest.BrowserDocumentsFile, manifest.BrowserReceiptsFile} {
		if strings.TrimSpace(name) != "" && (events || name != manifest.MonitorDiagnosticsFile && name != manifest.MonitorManagementFile) {
			inputs[name] = true
		}
	}
	read.Artifacts = nil
	for _, artifact := range manifest.Artifacts {
		if inputs[artifact.Name] {
			read.Artifacts = append(read.Artifacts, artifact)
		}
	}
	body, err := json.Marshal(read)
	if err != nil {
		return "", fmt.Errorf("encode archive manifest: %w", err)
	}
	return sha256BytesHex(body), nil
}

// rcaArchiveDigest is the evidence digest of an archive record's current
// manifest, read from its materialized path.
func rcaArchiveDigest(record *storage.RunArchiveRecord) (string, error) {
	if record == nil {
		return "", errors.New("run archive unavailable")
	}
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return "", err
	}
	return rcaEvidenceDigest(manifest)
}

// rcaArchiveFinalizing reports whether the run's archive is still being
// finalized or refreshed. The sidecars and manifest that work publishes would
// change the evidence an analysis requested now reads, so the request waits
// instead of failing when it runs. A finalization that has already failed an
// attempt is retried a minute at a time and may never succeed, so the
// request does not wait on it: the archive is analyzed as it stands, and a
// retry that changes the evidence fails the analysis as archive-changed,
// which can be requested again.
func (s *Server) rcaArchiveFinalizing(testID string) bool {
	if s.runner == nil {
		return false
	}
	if outbox := s.runner.archiveFinalizationOutbox(); outbox != nil {
		if job, err := outbox.GetArchiveFinalizationJob(testID); err == nil && job != nil {
			return strings.TrimSpace(job.LastError) == ""
		}
	}
	if refresh := s.runner.archiveRefreshOutbox(); refresh != nil {
		if job, err := refresh.GetArchiveRefreshJob(testID); err == nil && job != nil {
			return true
		}
	}
	return false
}

func sidecarState(file string, truncated bool) string {
	switch {
	case strings.TrimSpace(file) == "":
		return "absent"
	case truncated:
		return "truncated"
	}
	return "present"
}

// captureRCAEvidence freezes a new evidence revision for a run: its archive
// sidecars, its monitor sources' outcomes and the project's mapping
// decisions. What enrichment asks the providers joins in a later revision
// (rca_enrichment.go). When reuse accepts the run's latest revision
// against the one being captured, that revision is returned instead; the
// check runs under the run's lock.
func captureRCAEvidence(store any, project, testID string, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, enriched bool, now time.Time, reuse func(latest, current rcaEvidence) bool) (*storage.RCAEvidenceRevision, error) {
	return captureRCAEvidenceForAdmission(context.Background(), store, project, testID, record, manifest, enriched, now, reuse, nil)
}
func captureRCAEvidenceForAdmission(ctx context.Context, store any, project, testID string, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, enriched bool, now time.Time, reuse func(latest, current rcaEvidence) bool, admission *storage.RCAAutoAdmission) (*storage.RCAEvidenceRevision, error) {
	rcaStore, ok := store.(storage.RCAStore)
	if !ok {
		return nil, errors.New("root-cause storage unavailable")
	}
	if record == nil {
		return nil, errors.New("run archive unavailable")
	}
	digest, err := rcaEvidenceDigest(manifest)
	if err != nil {
		return nil, err
	}
	evidence := rcaEvidence{Schema: rcaEvidenceSchema, ArchiveDigest: digest, CapturedAt: now.UTC(), Enriched: enriched, MonitorSources: []rcaEvidenceSource{},
		Sidecars: map[string]string{
			"exemplars":              sidecarState(manifest.ExemplarsFile, manifest.ExemplarsTruncated),
			"provider_lookups":       sidecarState(manifest.ProviderLookupsFile, manifest.ProviderLookupsTruncated),
			"interval_distributions": sidecarState(manifest.IntervalDistributionsFile, manifest.IntervalDistributionsTruncated),
			"clock_observations":     sidecarState(manifest.ClockObservationsFile, manifest.ClockObservationsTruncated),
			"telemetry_sources":      sidecarState(manifest.TelemetrySourcesFile, manifest.TelemetrySourcesTruncated),
			"phase_events":           sidecarState(manifest.PhaseEventsFile, manifest.PhaseEventsTruncated),
		}}
	if monitors, ok := store.(storage.RunMonitorStore); ok {
		jobs, err := monitors.ListRunMonitorJobs(project, testID)
		if err != nil {
			return nil, err
		}
		for _, job := range jobs {
			evidence.MonitorSources = append(evidence.MonitorSources, rcaEvidenceSource{SourceID: job.Source.ID, Pack: job.Source.Pack, State: job.State, CoverageReason: job.CoverageReason, Required: job.Required, Service: job.Source.Service})
		}
		sort.Slice(evidence.MonitorSources, func(i, j int) bool { return evidence.MonitorSources[i].SourceID < evidence.MonitorSources[j].SourceID })
	}
	if evidence.Mappings, evidence.MappingDigest, err = loadRCAMappings(store, project); err != nil {
		return nil, err
	}
	if evidence.MetricKinds, evidence.MetricKindsDigest, err = loadRCAMetricKinds(store, project); err != nil {
		return nil, err
	}
	if evidence.Datasets, evidence.DatasetsTruncated, err = loadRCADatasets(store, project, testID); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(evidence)
	if err != nil {
		return nil, err
	}
	var accept func(*storage.RCAEvidenceRevision) bool
	if reuse != nil {
		accept = func(latest *storage.RCAEvidenceRevision) bool {
			var frozen rcaEvidence
			return json.Unmarshal(latest.Payload, &frozen) == nil && reuse(frozen, evidence)
		}
	}
	if admission != nil {
		fenced, ok := store.(rcaAutoAdmissionStore)
		if !ok {
			return nil, errors.New("fenced RCA admission storage unavailable")
		}
		return fenced.AppendRCAEvidenceForAutoAdmission(ctx, *admission, payload, now, accept)
	}
	return rcaStore.AppendRCAEvidenceRevision(project, testID, payload, now, accept)
}

// sameEvidence reuses a revision captured from the same archive evidence
// and monitor sources, whose bindings connect what they measured, under the
// same mapping and metric decisions and associated dataset revisions. The sidecar inventory is not compared: a sidecar the assessment reads is in
// the evidence digest, and one it does not read (exemplars, phase events)
// must not make identical requests two analyses.
func sameEvidence(latest, current rcaEvidence) bool {
	return latest.ArchiveDigest == current.ArchiveDigest && latest.MappingDigest == current.MappingDigest && latest.MetricKindsDigest == current.MetricKindsDigest && rcaSourcesDigest(latest.MonitorSources) == rcaSourcesDigest(current.MonitorSources) &&
		rcaDatasetsDigest(latest.Datasets) == rcaDatasetsDigest(current.Datasets) && latest.DatasetsTruncated == current.DatasetsTruncated
}

// autoEnrichRCAEvidence captures an enriched evidence revision when a
// gated project's run archive is finalized.
func (tr *TestRunner) autoEnrichRCAEvidence(test *ManagedTest, record *storage.RunArchiveRecord, manifest *RunArchiveManifest) {
	if tr == nil || test == nil || tr.testStore == nil {
		return
	}
	project := normalizeProjectID(test.ProjectID)
	if !projectAnalysisGates(tr.projectStore, project).RootCause.AutoEnrich {
		return
	}
	// A refresh of the same archive reuses its enrichment.
	reuse := func(latest, current rcaEvidence) bool { return latest.Enriched && sameEvidence(latest, current) }
	if err := tr.trackDurableWrite(func() error {
		_, err := captureRCAEvidence(tr.testStore, project, test.ID, record, manifest, true, time.Now(), reuse)
		return err
	}); err != nil {
		slog.Warn("failed to enrich root-cause evidence", "test_id", test.ID, "error", err)
	}
}

// rcaBaselineAsked reports whether an analysis's baseline is one its request
// named, or a pinned_run browser policy did, given its receipts, so that asking
// again names it too. The browser policy only selects one, with a receipt, for a
// request that named none.
func rcaBaselineAsked(browser *rca.BrowserBaselineSelection, automatic *rca.RunBaselineSelection, named bool) bool {
	return browser == nil && (automatic == nil || named)
}

// rcaAnalysisPayloadOf decodes an analysis row's payload; a row that cannot
// be decoded reads as empty.
func rcaAnalysisPayloadOf(analysis *storage.RCAAnalysis) rcaAnalysisPayload {
	var payload rcaAnalysisPayload
	_ = json.Unmarshal(analysis.Payload, &payload)
	return payload
}

// rcaGatedResponse is a response that says only how the project's gates
// stand, for a run without an analysis to report.
func rcaGatedResponse(state string, gates AnalysisGates) RCAAnalysisResponse {
	return RCAAnalysisResponse{State: state, Presented: gates.RootCause.Present, AnalysisEnabled: gates.RootCause.Enabled, AutoAnalyze: gates.RootCause.AutoAnalyze}
}

func rcaAnalysisResponse(analysis *storage.RCAAnalysis, gates AnalysisGates) RCAAnalysisResponse {
	payload := rcaAnalysisPayloadOf(analysis)
	created := analysis.CreatedAt
	out := rcaGatedResponse(analysis.State, gates)
	out.AnalysisID, out.Revision, out.CreatedAt, out.CompletedAt = analysis.ID, analysis.Revision, &created, analysis.CompletedAt
	out.Inputs, out.Request, out.Error, out.Origin = &payload.Inputs, &payload.Request, payload.Error, analysis.Origin
	out.BaselineAutomatic = payload.Request.BaselineTestID != "" && !rcaBaselineAsked(payload.BrowserSelection, payload.BaselineSelection, payload.BaselineNamed)
	if analysis.State == storage.RCAStateCompleted {
		out.Assessment, out.SeriesTitles = payload.Assessment, rcaSeriesTitles(payload.Assessment)
		if payload.Assessment != nil {
			// Mappings are decided by the labels dependencies have now.
			for i := range payload.Assessment.MappingOpportunities {
				offer := &payload.Assessment.MappingOpportunities[i]
				offer.Dependency = rca.CanonicalDependency(offer.Dependency)
			}
			view := reportRootCauseFromV2(payload.Assessment, analysis.CompletedAt)
			view.ChangesWithBuild = rcaRunChangeTexts(payload.Assessment.Changes, true)
			out.View = &view
		}
	}
	return out
}

func (s *Server) rcaStore(w http.ResponseWriter) (storage.RCAStore, bool) {
	store, ok := s.store.(storage.RCAStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "root-cause analysis storage unavailable")
	}
	return store, ok
}

// Reasons a root-cause analysis cannot be queued.
var (
	errRCADisabled = errors.New("root-cause v2 is not enabled for this project")
	// apexctl rca trial add waits on this message (rcaArchiveFinalizing there).
	errRCAFinalizing = errors.New("the run archive is still being finalized; request the analysis once it has settled")
)

// rcaRequestError is a refusal with the HTTP status that says why.
type rcaRequestError struct {
	Status  int
	Message string
}

func (e *rcaRequestError) Error() string { return e.Message }

// queueRCAAnalysis freezes a run's inputs and queues an analysis of them, or
// returns the existing analysis of identical inputs with created false. The
// caller holds the archive's materialization lease. origin is requested or
// automatic.
func (s *Server) queueRCAAnalysis(ctx context.Context, project, testID string, record *storage.RunArchiveRecord, request rcaAnalysisRequest, origin string, admissions ...*storage.RCAAutoAdmission) (*storage.RCAAnalysis, bool, error) {
	var admission *storage.RCAAutoAdmission
	if len(admissions) > 0 {
		admission = admissions[0]
	}
	if admission != nil {
		gates, err := rcaAutoAnalysisGates(s.store, project)
		if err != nil {
			return nil, false, err
		}
		if !gates.RootCause.Enabled || !gates.RootCause.AutoAnalyze {
			return nil, false, errRCADisabled
		}
	} else if !rcaV2ProjectEnabled(s.store, project) {
		return nil, false, errRCADisabled
	}
	store, ok := s.store.(storage.RCAStore)
	if !ok {
		return nil, false, &rcaRequestError{Status: http.StatusServiceUnavailable, Message: "root-cause analysis storage unavailable"}
	}
	request.BaselineTestID = strings.TrimSpace(request.BaselineTestID)
	// The archive is published before finalize writes its sidecars and the
	// final manifest; an analysis frozen in that window would read a changed
	// archive when it runs, so it waits for the archive to settle.
	if s.rcaArchiveFinalizing(testID) {
		return nil, false, errRCAFinalizing
	}
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return nil, false, &rcaRequestError{Status: http.StatusInternalServerError, Message: "failed to read archive manifest"}
	}
	if admission != nil && (admission.TestID != testID || admission.ProjectID != project || manifest.TestID != testID || normalizeProjectID(manifest.Provenance.ProjectID) != project || (admission.Incarnation != "" && manifest.Provenance.RunIncarnation != admission.Incarnation)) {
		return nil, false, storage.ErrRCAAutoAdmissionSuperseded
	}
	archiveDigest, err := rcaEvidenceDigest(manifest)
	if err != nil {
		return nil, false, &rcaRequestError{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	manifestDigest, err := rcaManifestDigest(record)
	if err != nil {
		return nil, false, &rcaRequestError{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	var selection *rca.BrowserBaselineSelection
	// Resolve only the immutable policy pinned by this run. Execution reads the
	// resolved request below; later policy revisions must never reselect it.
	// An explicit caller baseline remains available for non-browser RCA too;
	// the browser detector separately enforces the pinned policy's constraint.
	if request.BaselineTestID == "" {
		policy, policyErr := s.rcaBrowserBaselinePolicy(project, manifest)
		if policyErr != nil {
			return nil, false, &rcaRequestError{Status: http.StatusServiceUnavailable, Message: "failed to read the run's pinned browser policy"}
		}
		if policy != nil && policy.Unavailable == "" && policy.Mode == "pinned_run" {
			request.BaselineTestID = strings.TrimSpace(policy.RunID)
		}
		if policy != nil && policy.Unavailable == "" && policy.Mode == "latest_compatible" {
			selection, err = s.selectRCABrowserBaseline(ctx, project, testID, record, manifest, policy)
			if err != nil {
				return nil, false, &rcaRequestError{Status: http.StatusServiceUnavailable, Message: "browser baseline selection could not complete: " + err.Error()}
			}
			request.BaselineTestID = selection.SelectedTestID
		}
	}
	// An explicit baseline comes first, then the browser policy's, then the
	// automatic one, which stays the run's once an analysis has it.
	var automatic *rca.RunBaselineSelection
	named := request.BaselineTestID != ""
	reselected := false
	if selection == nil || selection.SelectedTestID == "" {
		var tried bool
		automatic, tried = chosenRCABaseline(store, project, testID, archiveDigest, request.BaselineTestID)
		if automatic == nil && !named && (tried || origin == storage.RCAOriginAutomatic) {
			automatic, reselected = s.automaticRCABaseline(ctx, project, testID, record, manifest), true
		}
		if automatic != nil {
			request.BaselineTestID = automatic.SelectedTestID
		}
	}
	inputs := rca.InputDigests{BrowserSymptoms: request.BrowserSymptoms, Archive: archiveDigest, Engine: rcaEngineVersion, SignatureSet: signatures.Version}
	if selection != nil {
		raw, _ := json.Marshal(selection)
		inputs.BrowserSelection = sha256BytesHex(raw)
	}
	if request.BaselineTestID != "" {
		baseline, status, message := s.rcaBaselineArchive(ctx, testID, project, request.BaselineTestID)
		if automatic != nil && !named && !reselected && (status == http.StatusNotFound || status == 0 && baseline.Digest != automatic.SelectedDigest) {
			// The run chosen before is gone, or is not what it was; others of the
			// scenario may still do.
			if automatic = s.automaticRCABaseline(ctx, project, testID, record, manifest); automatic.SelectedTestID != "" {
				baseline, status, message = s.rcaBaselineArchive(ctx, testID, project, automatic.SelectedTestID)
			} else {
				baseline, status = rcaBaselineInput{}, 0
			}
		}
		if automatic != nil && (status != 0 || baseline.Digest != automatic.SelectedDigest) {
			switch {
			case named:
				automatic = nil // The receipt is of what the run was then.
			case status != 0 && !reselected && origin == storage.RCAOriginRequested:
				// It cannot be read just now: whoever asked can ask again, and
				// the latest analysis keeps its comparison.
			default:
				// Nobody asked for this baseline, so losing it stops nothing.
				automatic, baseline, status = unavailableRCABaseline(reasonSelectedBaselineChanged), rcaBaselineInput{}, 0
			}
		}
		if status != 0 {
			return nil, false, &rcaRequestError{Status: status, Message: message}
		}
		if selection != nil && selection.SelectedTestID != "" && selection.SelectedDigest != baseline.Digest {
			return nil, false, errRCAArchiveChanged
		}
		inputs.Baseline = baseline.Digest
		request.BaselineTestID = baseline.TestID
	}
	freezeRCABaselineSelection(&inputs, automatic)
	// Evidence is captured afresh when asked, when the run has none, or when
	// the archive or the project's decisions changed since the latest
	// capture; otherwise the latest is reused, so identical requests share
	// one evidence revision.
	var reuse func(latest, current rcaEvidence) bool
	if !request.Enrich {
		reuse = sameEvidence
	}
	evidence, err := captureRCAEvidenceForAdmission(ctx, s.store, project, testID, record, manifest, request.Enrich, time.Now(), reuse, admission)
	if err != nil {
		if errors.Is(err, storage.ErrRCALimit) {
			return nil, false, &rcaRequestError{Status: http.StatusConflict, Message: "failed to capture root-cause evidence: " + err.Error()}
		}
		return nil, false, &rcaRequestError{Status: http.StatusServiceUnavailable, Message: "failed to capture root-cause evidence: " + err.Error()}
	}
	inputs.EvidenceRevision = evidence.Revision
	var frozen rcaEvidence
	if json.Unmarshal(evidence.Payload, &frozen) == nil {
		inputs.Mapping, inputs.MetricKinds, inputs.Enrichment = frozen.MappingDigest, frozen.MetricKindsDigest, frozen.Enrichment.digest()
		if answered := enrichedAnswer(store, project, testID, frozen, inputs); answered != nil {
			return answered, false, nil
		}
	}
	var analysis *storage.RCAAnalysis
	var created bool
	unread := map[string]int{}
	for attempt := 0; ; attempt++ {
		payload, _ := json.Marshal(rcaAnalysisPayload{Request: request, Inputs: inputs, ArchiveManifest: manifestDigest, Attempt: attempt, Unread: unread, BrowserSelection: selection, BaselineSelection: automatic, BaselineNamed: named})

		if admission != nil {
			fenced, ok := s.store.(rcaAutoAdmissionStore)
			if !ok {
				return nil, false, errors.New("fenced RCA admission storage unavailable")
			}
			analysis, created, err = fenced.CreateRCAAnalysisForAutoAdmission(ctx, *admission, rcaInputDigest(inputs, attempt), payload, time.Now())
		} else {
			analysis, created, err = store.CreateRCAAnalysisWithOrigin(project, testID, rcaInputDigest(inputs, attempt), origin, payload, time.Now())
		}
		// An identical request answered by an assessment the budget cut
		// short is analyzed again: that assessment describes the controller's
		// load when it ran, not the run. So is one that did not wait for its
		// automatic baseline, once a request names that baseline.
		if err != nil || created || !rcaAnalysisCutByBudget(analysis) && !(named && rcaBaselineGivenUp(analysis)) || attempt >= storage.MaxRCARevisionsPerRun {
			break
		}
		if had := rcaAnalysisPayloadOf(analysis).Assessment; had != nil {
			for what := range rcaUnreadEvidence(had.Limitations) {
				unread[what]++
			}
		}
	}
	if err == nil && !created && !named && rcaBaselineGivenUp(analysis) {
		if compared := comparedRCAAnalysis(store, project, testID, inputs); compared != nil {
			analysis = compared
		}
	}
	if errors.Is(err, storage.ErrRCALimit) {
		return nil, false, &rcaRequestError{Status: http.StatusConflict, Message: err.Error()}
	}
	if err != nil {
		return nil, false, &rcaRequestError{Status: http.StatusServiceUnavailable, Message: rcaQueueFailedText}
	}
	return analysis, created, nil
}

// rcaQueueFailedText says that storage did not take an analysis.
const rcaQueueFailedText = "the analysis was not started: the controller could not save it just now. Try again"

// rcaQueueErrorStatus maps a queueRCAAnalysis error to its HTTP status.
func rcaQueueErrorStatus(err error) (int, string) {
	var refused *rcaRequestError
	switch {
	case errors.Is(err, errRCADisabled), errors.Is(err, errRCAFinalizing):
		return http.StatusConflict, err.Error()
	case errors.As(err, &refused):
		return refused.Status, refused.Message
	}
	return http.StatusServiceUnavailable, rcaQueueFailedText
}

// handleCreateRCAAnalysis queues an analysis of the run's archive, or returns
// the existing one for identical frozen inputs.
func (s *Server) handleCreateRCAAnalysis(w http.ResponseWriter, r *http.Request) {
	test, record, lease, ok := s.requireRunArchiveTest(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	// Runs stored before project scoping belong to the default project.
	project := normalizeProjectID(test.ProjectID)
	if !rcaV2ProjectEnabled(s.store, project) {
		writeError(w, http.StatusConflict, errRCADisabled.Error())
		return
	}
	if _, ok := s.rcaStore(w); !ok {
		return
	}
	var request rcaAnalysisRequest
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !decodeJSONBody(w, r, &request) {
		return
	}
	analysis, created, err := s.queueRCAAnalysis(r.Context(), project, test.ID, record, request, storage.RCAOriginRequested)
	if err != nil {
		status, message := rcaQueueErrorStatus(err)
		writeError(w, status, message)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
		s.recordAuditEvent(r, "rca.analysis.create", "success", "rca_analysis", analysis.ID, project, map[string]any{"test_id": test.ID, "revision": analysis.Revision, "enrich": request.Enrich, "origin": analysis.Origin})
	}
	// A new analysis, or a queued automatic one the request moved ahead of
	// the automatic queue, can be claimed now.
	if analysis.State == storage.RCAStateQueued {
		s.wakeRCAWorker()
	}
	out := rcaAnalysisResponse(analysis, projectAnalysisGates(s.store, project))
	s.markAccepted(project, out.View)
	s.attachRCAObservations(r.Context(), test.ID, out.View)
	s.attachRCAAnalysisTelemetry(r.Context(), test.ID, &out)
	s.attachRCADeviceEvidence(w, r, analysis, &out)
	writeJSON(w, status, out)
}

// maxRCAReadAttempts is how many analyses of the same evidence may find that one
// kind of it could not be read in time, or just then, before the next request is
// answered with what they had: what fails so often is too slow for its share,
// and every further analysis would read the whole run again to say the same.
const maxRCAReadAttempts = 3

// rcaReadsSettled ends a limitation that maxRCAReadAttempts made final.
//
// It promises no more: when other evidence was cut short, or enrichment gave the run a
// new evidence revision, the run is read again, and this evidence with it.
const rcaReadsSettled = "so it alone does not make an identical request analyze the run again"

// rcaRepeatedReads are the kinds of evidence that an identical request reads
// again, each with the limitation that says so, how its detail begins, and the
// limitation of what stays unread.
var rcaRepeatedReads = []struct{ what, passing, detail, standing string }{
	{"baseline", rca.LimitationStageSkipped, detailBaselineComparison, limitationDetectionEvidenceCut},
	{"imported series", rca.LimitationStageSkipped, detailImportedSeries, limitationDetectionEvidenceCut},
	{"rolling baseline", rca.LimitationRollingInterrupted, "", limitationRollingBaselineCut},
	{"time anatomy", limitationPhaseAttributionInterrupted, detailRunAnatomy, limitationPhaseAttributionUnavailable},
	{"baseline time anatomy", limitationPhaseAttributionInterrupted, detailBaselineAnatomy, limitationPhaseAttributionUnavailable},
}

// How the details of the limitations in rcaRepeatedReads begin.
const (
	detailBaselineComparison = "baseline comparison: "
	detailImportedSeries     = "associated datasets: "
	detailRunAnatomy         = "the run's time anatomy"
	detailBaselineAnatomy    = "the baseline's time anatomy"
)

// rcaUnreadEvidence is which kinds of evidence, by their name in
// rcaRepeatedReads, an analysis with these limitations could not read in time or
// just then, with the index of the limitation that says so.
func rcaUnreadEvidence(limitations []rca.Limitation) map[string]int {
	out := map[string]int{}
	for i, l := range limitations {
		for _, read := range rcaRepeatedReads {
			if strings.HasPrefix(l.Detail, read.detail) && (l.Code == read.passing || l.Code == read.standing && strings.HasSuffix(l.Detail, rcaReadsSettled)) {
				out[read.what] = i
			}
		}
	}
	return out
}

// settleRCAReads makes the limitation of evidence that could not be read just
// then one that stands, once enough analyses, before counting the earlier ones by
// kind of evidence, could not read it.
func settleRCAReads(limitations []rca.Limitation, before map[string]int) []rca.Limitation {
	out := slices.Clone(limitations)
	unread := rcaUnreadEvidence(limitations)
	for _, read := range rcaRepeatedReads {
		i, ok := unread[read.what]
		if times := before[read.what] + 1; ok && times >= maxRCAReadAttempts {
			out[i].Code = read.standing
			out[i].Detail += fmt.Sprintf(". This evidence could not all be read in at least %d analyses, %s", times, rcaReadsSettled)
		}
	}
	return out
}

// rcaBaselineGivenUp reports whether a completed analysis has an automatic
// baseline it was not compared with, because reading it took too long.
func rcaBaselineGivenUp(analysis *storage.RCAAnalysis) bool {
	if analysis == nil || analysis.State != storage.RCAStateCompleted {
		return false
	}
	payload := rcaAnalysisPayloadOf(analysis)
	return payload.BaselineSelection != nil && !payload.BaselineNamed && payload.Assessment != nil && rcaBaselineMissing(payload.Assessment)
}

// rcaBaselineMissing says that an assessment lacks its baseline because it was not read.
func rcaBaselineMissing(a *rca.Assessment) bool {
	return slices.ContainsFunc(a.Coverage, func(c rca.Coverage) bool {
		return c.Evidence == "baseline" && c.Status == rca.CoverageMissing && strings.HasPrefix(c.Detail, detailBaselineNotRead)
	})
}

// comparedRCAAnalysis is the newest completed analysis of these inputs that has
// its baseline, or nil: a request that named the baseline may have had it read after
// the automatic analyses gave it up. One that nothing else was cut from comes first.
func comparedRCAAnalysis(store storage.RCAStore, project, testID string, inputs rca.InputDigests) *storage.RCAAnalysis {
	reader, ok := store.(completedRCAAnalysesReader)
	if !ok {
		return nil
	}
	completed, err := reader.CompletedRCAAnalyses(project, testID)
	if err != nil {
		return nil
	}
	var cut *storage.RCAAnalysis
	for _, analysis := range completed {
		payload := rcaAnalysisPayloadOf(analysis)
		switch {
		case payload.Inputs != inputs || payload.Assessment == nil || rcaBaselineMissing(payload.Assessment):
		case !rca.CutByBudget(payload.Assessment.Limitations):
			return analysis
		case cut == nil:
			cut = analysis
		}
	}
	return cut
}

// lookupRunArchive is a run's archive record, false without one. An error says
// that it could not be looked up just now, not that there is none.
func (s *Server) lookupRunArchive(ctx context.Context, id string) (*storage.RunArchiveRecord, bool, error) {
	archives := s.archiveDomainService()
	if reader, ok := archives.(interface {
		LookupRunArchiveContext(context.Context, string) (*storage.RunArchiveRecord, bool, error)
	}); ok {
		return reader.LookupRunArchiveContext(ctx, id)
	}
	record, ok := archives.GetRunArchiveContext(ctx, id)
	return record, ok, nil
}

type rcaBaselineInput struct {
	TestID string
	Digest string
}

// rcaBaselineArchive returns the canonical run ID and digest of a baseline run's archive in the
// same project, or an HTTP status and message.
func (s *Server) rcaBaselineArchive(ctx context.Context, currentID, project, baselineID string) (rcaBaselineInput, int, string) {
	if baselineID == currentID {
		return rcaBaselineInput{}, http.StatusBadRequest, "a run cannot be its own baseline"
	}
	archives := s.archiveDomainService()
	baseline, ok := archives.GetTestSummary(baselineID)
	if !ok || baseline == nil {
		if reader, reads := s.store.(rcaRunBaselineStore); reads {
			if _, err := reader.GetTestContext(ctx, baselineID); err != nil && !storedRecordUnreadable(err) {
				return rcaBaselineInput{}, http.StatusServiceUnavailable, "baseline run could not be read just now; retry the analysis"
			}
		}
		return rcaBaselineInput{}, http.StatusNotFound, "baseline run not found in project"
	}
	if normalizeProjectID(baseline.ProjectID) != project {
		return rcaBaselineInput{}, http.StatusNotFound, "baseline run not found in project"
	}
	if baseline.ID == currentID {
		return rcaBaselineInput{}, http.StatusBadRequest, "a run cannot be its own baseline"
	}
	if s.rcaArchiveFinalizing(baseline.ID) {
		return rcaBaselineInput{}, http.StatusConflict, "baseline archive is being finalized; retry the analysis after finalization"
	}
	// What fails for good is a run that cannot be a baseline; what may pass is
	// worth another request.
	unavailable := func(err error) (rcaBaselineInput, int, string) {
		if isTransientArchiveError(err) {
			return rcaBaselineInput{}, http.StatusServiceUnavailable, "baseline archive unavailable"
		}
		return rcaBaselineInput{}, http.StatusNotFound, "baseline run has no readable archive"
	}
	record, ok, err := s.lookupRunArchive(ctx, baseline.ID)
	if err != nil {
		return rcaBaselineInput{}, http.StatusServiceUnavailable, "baseline archive could not be looked up just now; retry the analysis"
	}
	if !ok {
		return rcaBaselineInput{}, http.StatusNotFound, "baseline run has no archive"
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return unavailable(err)
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return unavailable(err)
	}
	digest, err := rcaEvidenceDigest(manifest)
	if err != nil {
		return rcaBaselineInput{}, http.StatusServiceUnavailable, "baseline archive unavailable"
	}
	return rcaBaselineInput{TestID: baseline.ID, Digest: digest}, 0, ""
}

// rcaAnalysisForRequest loads the analysis a request names.
func (s *Server) rcaAnalysisForRequest(w http.ResponseWriter, r *http.Request) (*storage.RCAAnalysis, bool) {
	test, ok := s.archiveDomainService().GetTestSummary(r.PathValue("id"))
	if !ok || test == nil {
		writeError(w, http.StatusNotFound, "test not found")
		return nil, false
	}
	store, ok := s.rcaStore(w)
	if !ok {
		return nil, false
	}
	analysis, err := store.GetRCAAnalysis(normalizeProjectID(test.ProjectID), test.ID, r.PathValue("analysis_id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "root-cause analysis not found")
		return nil, false
	}
	return analysis, true
}

// handleGetRCAAnalysis reports an analysis's state and, once completed, its
// assessment. Saved analyses stay readable when the project gate is off.
func (s *Server) handleGetRCAAnalysis(w http.ResponseWriter, r *http.Request) {
	if analysis, ok := s.rcaAnalysisForRequest(w, r); ok {
		out := s.currentRCAAnalysisResponse(r.Context(), analysis)
		s.attachRCADeviceEvidence(w, r, analysis, &out)
		writeJSON(w, http.StatusOK, out)
	}
}

// currentRCAAnalysisResponse is rcaAnalysisResponse that also says whether
// a completed analysis predates the run's current archive.
func (s *Server) currentRCAAnalysisResponse(ctx context.Context, analysis *storage.RCAAnalysis) RCAAnalysisResponse {
	out := rcaAnalysisResponse(analysis, projectAnalysisGates(s.store, analysis.ProjectID))
	if out.Assessment != nil {
		out.ArchiveChanged = s.rcaArchiveChanged(ctx, analysis.TestID, rcaAnalysisPayloadOf(analysis))
		if out.ArchiveChanged {
			out.View.Notes = append(out.View.Notes, rcaArchiveChangedNote)
		}
		s.attachRCANextStepLinks(analysis.TestID, &out)
	}
	s.markAccepted(analysis.ProjectID, out.View)
	s.attachRCAObservations(ctx, analysis.TestID, out.View)
	s.attachRCAAnalysisTelemetry(ctx, analysis.TestID, &out)
	return out
}

func (s *Server) attachRCAAnalysisTelemetry(ctx context.Context, testID string, out *RCAAnalysisResponse) {
	if s == nil || out == nil || strings.TrimSpace(testID) == "" {
		return
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok || record == nil {
		return
	}
	manifest, err := s.archiveReadCaches().cachedRunArchiveManifest(record)
	if err != nil || manifest == nil {
		return
	}
	scrubber := newTelemetryTextScrubber(manifest)
	masked := scrubTelemetryText(manifest, scrubber)
	out.TelemetryAcceptance = masked.TelemetryAcceptance
	out.TelemetryStageDistributions = masked.TelemetryStageDistributions
	out.TelemetryRenderPopulation = masked.TelemetryRenderPopulation
	out.TelemetryCoverage = masked.TelemetryCoverage
	out.TelemetryPolicySegments = masked.TelemetryPolicySegments
	out.TelemetryValidityFindings = masked.TelemetryValidityFindings
}

// rcaArchiveChanged reports whether the archive evidence an analysis read is
// no longer the run's: a field or artifact the analysis reads changed. A
// manifest rewrite that only refreshed adjunct sidecars or test notes is not
// a change. A run without an archive is not judged; an archive that cannot
// be read is judged changed, so the caller re-analyzes rather than trusts.
func (s *Server) rcaArchiveChanged(ctx context.Context, testID string, payload rcaAnalysisPayload) bool {
	if payload.Inputs.Archive == "" {
		return false
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok || record == nil {
		return false
	}
	if current := strings.TrimSpace(record.ManifestSHA256); current != "" && current == payload.ArchiveManifest {
		return false
	}
	digest, err := rcaCurrentEvidenceDigest(ctx, record)
	if err != nil {
		return true
	}
	return !digest.readBy(payload)
}

// rcaEvidenceDigestPair is an archive's evidence digest, and what earlier
// engines took it to be. Evaluation trials pin a digest for good: when what it
// covers changes, what it was must stay listed here, or no trial replays.
type rcaEvidenceDigestPair struct{ current, earlier string }

// rcaEvidenceDigestsOf are a manifest's evidence digests.
func rcaEvidenceDigestsOf(manifest *RunArchiveManifest) (digest rcaEvidenceDigestPair, err error) {
	if digest.current, err = rcaEvidenceDigest(manifest); err != nil {
		return rcaEvidenceDigestPair{}, err
	}
	if digest.earlier, err = rcaEvidenceDigestOf(manifest, false); err != nil {
		return rcaEvidenceDigestPair{}, err
	}
	return digest, nil
}

// readBy reports whether an analysis read this evidence: an earlier engine's
// is not stale for evidence it did not read.
func (d rcaEvidenceDigestPair) readBy(payload rcaAnalysisPayload) bool {
	archive := strings.ToLower(strings.TrimSpace(payload.Inputs.Archive))
	return archive != "" && (archive == d.current || payload.Inputs.Engine != rcaEngineVersion && archive == d.earlier)
}

// rcaEvidenceDigests caches each archive manifest's evidence digest by the
// manifest's own digest, so a run's analyses are judged current without
// re-reading its manifest on every request. Each archive publication adds
// one entry; the cache is emptied once it holds rcaEvidenceDigestCacheLimit.
var (
	rcaEvidenceDigests          sync.Map
	rcaEvidenceDigestCount      atomic.Int64
	rcaEvidenceDigestCacheLimit = int64(4096)
)

// rcaCurrentEvidenceDigest is the evidence digest of the run's current
// archive manifest.
func rcaCurrentEvidenceDigest(ctx context.Context, record *storage.RunArchiveRecord) (digest rcaEvidenceDigestPair, err error) {
	key := strings.TrimSpace(record.ManifestSHA256)
	if key != "" {
		if cached, ok := rcaEvidenceDigests.Load(key); ok {
			return cached.(rcaEvidenceDigestPair), nil
		}
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return digest, err
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return digest, err
	}
	if digest, err = rcaEvidenceDigestsOf(manifest); err != nil {
		return digest, err
	}
	if key != "" {
		if rcaEvidenceDigestCount.Add(1) > rcaEvidenceDigestCacheLimit {
			rcaEvidenceDigests.Range(func(k, _ any) bool { rcaEvidenceDigests.Delete(k); return true })
			rcaEvidenceDigestCount.Store(1)
		}
		rcaEvidenceDigests.Store(key, digest)
	}
	return digest, nil
}

// handleGetRCAAssessmentV2 returns the run's latest completed assessment.
func (s *Server) handleGetRCAAssessmentV2(w http.ResponseWriter, r *http.Request) {
	test, ok := s.archiveDomainService().GetTestSummary(r.PathValue("id"))
	if !ok || test == nil {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	store, ok := s.rcaStore(w)
	if !ok {
		return
	}
	project := normalizeProjectID(test.ProjectID)
	latest, err := store.LatestCompletedRCAAnalysis(project, test.ID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "root-cause analyses unavailable")
		return
	}
	if latest == nil {
		out := rcaGatedResponse("none", projectAnalysisGates(s.store, project))
		s.attachRCAAnalysisTelemetry(r.Context(), test.ID, &out)
		writeJSON(w, http.StatusOK, out)
		return
	}
	out := s.currentRCAAnalysisResponse(r.Context(), latest)
	s.attachRCADeviceEvidence(w, r, latest, &out)
	writeJSON(w, http.StatusOK, out)
}

// handleGetRCABundle returns a completed analysis with its evidence, within
// 256 KiB.
func (s *Server) handleGetRCABundle(w http.ResponseWriter, r *http.Request) {
	maxBytes := rcaMaxBundleBytes
	if raw := strings.TrimSpace(r.URL.Query().Get("max_bytes")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < rcaMinBundleBytes || parsed > rcaMaxBundleBytes {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("max_bytes must be between %d and %d", rcaMinBundleBytes, rcaMaxBundleBytes))
			return
		}
		maxBytes = parsed
	}
	if bundle, analysis, ok := s.rcaBundleForRequest(w, r); ok {
		device, restricted := s.rcaDeviceEvidenceFor(w, r, analysis)
		bundle.DeviceExcerpts, bundle.DeviceMedia, bundle.DeviceEvidenceRestricted = forAgents(device.DeviceExcerpts), device.DeviceMedia, restricted
		// Here and not in rcaBundleForRequest: the narration check compares prose
		// with the text itself.
		fenceAssessmentForAgents(&bundle.Assessment)
		// A smaller bundle fits an agent's context; the narration check
		// still reads the full one.
		bundle = boundRCABundleTo(bundle, maxBytes)
		writeJSON(w, http.StatusOK, bundle)
	}
}

// rcaBundleForRequest builds the bounded bundle of the completed analysis a
// request names, or writes the error.
func (s *Server) rcaBundleForRequest(w http.ResponseWriter, r *http.Request) (RCABundle, *storage.RCAAnalysis, bool) {
	analysis, ok := s.rcaAnalysisForRequest(w, r)
	if !ok {
		return RCABundle{}, nil, false
	}
	var payload rcaAnalysisPayload
	if analysis.State != storage.RCAStateCompleted || json.Unmarshal(analysis.Payload, &payload) != nil || payload.Assessment == nil {
		writeError(w, http.StatusConflict, "root-cause analysis has not completed")
		return RCABundle{}, nil, false
	}
	bundle := RCABundle{Schema: rcaBundleSchema, AnalysisID: analysis.ID, Revision: analysis.Revision, Assessment: *payload.Assessment, Excerpts: append([]RCAEvidenceExcerpt{}, payload.Excerpts...), EvidenceRevision: payload.Inputs.EvidenceRevision}
	if store, ok := s.store.(storage.RCAStore); ok {
		if evidence, err := store.GetRCAEvidenceRevision(analysis.ProjectID, analysis.TestID, payload.Inputs.EvidenceRevision); err == nil {
			inventory := withoutEnrichmentRecords(evidence.Payload)
			bundle.Evidence = &inventory
		}
	}
	return boundRCABundle(bundle), analysis, true
}

// rcaBundleInventoryReserve is the largest evidence inventory the bundle
// keeps room for; a larger one goes before the assessment is cut for it.
const rcaBundleInventoryReserve = 16 << 10

// boundRCABundle cuts the bundle until it fits 256 KiB: what the devices logged
// and showed, an oversized evidence inventory, excerpts no hypothesis cites, then the assessment as
// the stored one is cut (with the excerpts of the anomalies it drops), then
// the inventory, the remaining excerpts and last the SLA details. It marks
// what it cut.
func boundRCABundle(bundle RCABundle) RCABundle {
	return boundRCABundleTo(bundle, rcaMaxBundleBytes)
}

// boundRCABundleTo is boundRCABundle with a smaller cap, in the same order.
func boundRCABundleTo(bundle RCABundle, maxBytes int) RCABundle {
	fits := func() bool {
		body, err := json.Marshal(bundle)
		return err == nil && len(body) <= maxBytes
	}
	device := rcaDeviceEvidence{bundle.DeviceExcerpts, bundle.DeviceMedia}
	if device.trim(func() bool {
		bundle.DeviceExcerpts, bundle.DeviceMedia = device.DeviceExcerpts, device.DeviceMedia
		return fits()
	}) {
		bundle.Truncated = true
	}
	if bundle.Evidence != nil && len(*bundle.Evidence) > rcaBundleInventoryReserve && !fits() {
		bundle.Evidence, bundle.Truncated = nil, true
	}
	if dropUncitedRCAExcerpts(&bundle.Assessment, &bundle.Excerpts, fits) {
		bundle.Truncated = true
	}
	if trimRCAAssessment(&bundle.Assessment, fits) {
		bundle.Truncated = true
	}
	bundle.Excerpts = citedExcerpts(&bundle.Assessment, bundle.Excerpts)
	if !fits() && bundle.Evidence != nil {
		bundle.Evidence, bundle.Truncated = nil, true
	}
	if halveRCAExcerpts(&bundle.Excerpts, fits) {
		bundle.Truncated = true
	}
	if trimRCADetails(&bundle.Assessment, fits) {
		bundle.Truncated = true
	}
	return bundle
}

// handleCancelRCAAnalysis cancels a queued or running analysis.
func (s *Server) handleCancelRCAAnalysis(w http.ResponseWriter, r *http.Request) {
	analysis, ok := s.rcaAnalysisForRequest(w, r)
	if !ok {
		return
	}
	store := s.store.(storage.RCAStore)
	cancelled, err := store.CancelRCAAnalysis(analysis.ProjectID, analysis.TestID, analysis.ID, time.Now())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "the controller could not save that just now. Try again")
		return
	}
	if !cancelled {
		writeError(w, http.StatusConflict, "root-cause analysis has already ended")
		return
	}
	if jobs := s.rcaJobRunner(); jobs != nil {
		jobs.cancelRunning(analysis.ID)
	}
	s.recordAuditEvent(r, "rca.analysis.cancel", "success", "rca_analysis", analysis.ID, analysis.ProjectID, map[string]any{"test_id": analysis.TestID})
	if current, err := store.GetRCAAnalysis(analysis.ProjectID, analysis.TestID, analysis.ID); err == nil {
		analysis = current
	}
	writeJSON(w, http.StatusOK, rcaAnalysisResponse(analysis, projectAnalysisGates(s.store, analysis.ProjectID)))
}

// rcaJobRunner returns the shared leased-job runner for root-cause analyses,
// or nil when the store keeps no analyses.
func (s *Server) rcaJobRunner() *leasedJobRunner[storage.RCAAnalysis] {
	if s == nil {
		return nil
	}
	store, ok := s.store.(storage.RCAStore)
	if !ok {
		return nil
	}
	s.rcaJobsOnce.Do(func() {
		s.rcaJobs = &leasedJobRunner[storage.RCAAnalysis]{
			name: "root-cause analysis", lease: rcaAnalysisLease, slots: rcaMaxConcurrentAnalyses,
			idOf:  func(analysis *storage.RCAAnalysis) string { return analysis.ID },
			claim: store.ClaimRCAAnalysis,
			renew: store.RenewRCAAnalysis,
			run: func(ctx context.Context, analysis *storage.RCAAnalysis, owner string, term executionLeaseTerm) error {
				return s.runRCAAnalysis(ctx, store, analysis, owner, term)
			},
			fail: func(analysis *storage.RCAAnalysis, owner string, term executionLeaseTerm, message string) error {
				var payload rcaAnalysisPayload
				_ = json.Unmarshal(analysis.Payload, &payload)
				payload.Assessment, payload.Excerpts, payload.Charts, payload.rcaDeviceEvidence, payload.Error = nil, nil, nil, rcaDeviceEvidence{}, message
				body, _ := json.Marshal(payload)
				leaseName, leaseOwner, generation := s.fencedLease(term)
				_, err := store.CompleteRCAAnalysisFenced(analysis.ID, owner, storage.RCAStateFailed, body, time.Now(), leaseName, leaseOwner, generation)
				return err
			},
		}
	})
	return s.rcaJobs
}

func (s *Server) wakeRCAWorker() {
	if jobs := s.rcaJobRunner(); jobs != nil {
		jobs.wakeUp()
	}
}

// startRCAAnalysisWorker runs queued analyses on the execution leader, at
// most two at a time.
func (s *Server) startRCAAnalysisWorker() {
	if s == nil || s.rcaCancel != nil {
		return
	}
	jobs := s.rcaJobRunner()
	if jobs == nil || s.runner == nil {
		return
	}
	jobCancel := jobs.start(s)
	if jobCancel == nil {
		return
	}
	admissionCancel := s.startRCAAutoAdmissionWorker()
	s.rcaCancel = func() {
		if admissionCancel != nil {
			admissionCancel()
		}
		jobCancel()
	}
}

// runNextRCAAnalysis claims the next queued analysis and runs it. claimed is
// called once an analysis is held. It reports whether one ran.
func (s *Server) runNextRCAAnalysis(ctx context.Context, claimed func()) (bool, error) {
	jobs := s.rcaJobRunner()
	if jobs == nil {
		return false, nil
	}
	return jobs.runNext(s, ctx, claimed)
}

// runRCAAnalysis assesses one claimed analysis and records the outcome. A
// cancelled, overtaken or shut-down job records nothing.
func (s *Server) runRCAAnalysis(ctx context.Context, store storage.RCAStore, analysis *storage.RCAAnalysis, owner string, term executionLeaseTerm) error {
	var payload rcaAnalysisPayload
	_ = json.Unmarshal(analysis.Payload, &payload)
	if payload.Enrichment != nil && payload.Inputs.Enrichment == "" {
		if err := s.enrichRCAInputs(ctx, store, analysis, &payload, term); err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return nil //nolint:nilerr // an interrupted analysis is re-claimed when its lease ends
			}
			return err
		}
	}
	state := storage.RCAStateCompleted
	var excerpts []RCAEvidenceExcerpt
	var charts []RCAHypothesisChart
	var device rcaDeviceEvidence
	var record *rcaCauseRecord
	assessment, runErr := recoverRCAAssessment(analysis.ID, func() (*rca.Assessment, error) {
		evidence, assessment, err := s.assessRCAAnalysisWithEvidence(ctx, analysis, payload)
		if err != nil {
			return nil, err
		}
		detection := evidence.input.Detection
		record = &rcaCauseRecord{Measured: rca.MeasureCauses(assessment, evidence.input), Workload: evidence.workload, Environment: evidence.environment}
		record.Measured.Run = analysis.TestID
		excerpts = rcaEvidenceExcerpts(assessment, detection.Series)
		charts = rcaHypothesisCharts(assessment, detection.Series, detection.Levels, func(h rca.Hypothesis) []string {
			return rca.FlatIndicators(assessment, h, detection)
		})
		var limitations []rca.Limitation
		device, limitations, err = s.readRCADeviceEvidence(ctx, analysis.TestID, evidence, assessment)
		assessment.Limitations = append(assessment.Limitations, limitations...)
		return assessment, err
	})
	if runErr != nil && ctx.Err() != nil {
		// Interrupted by shutdown, cancellation or a lost lease: leave the
		// analysis to be re-claimed when its lease ends, or to stay cancelled.
		return nil //nolint:nilerr // an interrupted analysis is re-claimed when its lease ends
	}
	if runErr != nil {
		state, payload.Error = storage.RCAStateFailed, runErr.Error()
	} else {
		payload.Assessment, payload.Excerpts, payload.Charts, payload.Record, payload.rcaDeviceEvidence = assessment, excerpts, charts, record, device
	}
	// Before a large assessment is cut to be stored.
	index := rcaIndexOf(payload)
	body, err := boundStoredRCAPayload(&payload)
	if err != nil {
		state, payload.Assessment, payload.rcaDeviceEvidence, payload.Error = storage.RCAStateFailed, nil, rcaDeviceEvidence{}, "assessment exceeds the stored size limit"
		body, _ = json.Marshal(payload)
	}
	leaseName, leaseOwner, generation := s.fencedLease(term)
	// A cancelled analysis, an overtaken owner or a lost term records nothing.
	completedAt := time.Now()
	recorded, err := s.completeRCAAnalysis(store, analysis.ID, owner, state, body, completedAt, leaseName, leaseOwner, generation, index)
	if err == nil && recorded {
		s.wakeCICheckSummaryRefresh()
	}
	if err == nil && recorded && state == storage.RCAStateCompleted && payload.Assessment != nil {
		done := *analysis
		done.State, done.CompletedAt = state, &completedAt
		if !s.enrichmentToldNothingNew(store, analysis, payload) {
			s.notifyRCAAnalysisCompleted(&done, payload.Assessment)
		}
		s.queueRCAEnrichment(&done, payload)
		s.autoQueueBrowserIntelligence(analysis.TestID)
	}
	return err
}

// recoverRCAAssessment turns a panic into a failure, so an analysis that
// cannot be assessed fails once instead of being re-claimed after every lease.
func recoverRCAAssessment(analysisID string, assess func() (*rca.Assessment, error)) (assessment *rca.Assessment, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("root-cause analysis panicked", "analysis_id", analysisID, "panic", recovered)
			assessment, err = nil, errors.New("the analysis stopped unexpectedly")
		}
	}()
	return assess()
}

// assessRCAAnalysis computes an analysis's assessment from its frozen inputs.
func (s *Server) assessRCAAnalysis(ctx context.Context, analysis *storage.RCAAnalysis, payload rcaAnalysisPayload) (*rca.Assessment, error) {
	_, assessment, err := s.assessRCAAnalysisWithEvidence(ctx, analysis, payload)
	return assessment, err
}

// assessRCAAnalysisWithEvidence also returns the evidence it judged.
func (s *Server) assessRCAAnalysisWithEvidence(ctx context.Context, analysis *storage.RCAAnalysis, payload rcaAnalysisPayload) (*rcaAnalysisEvidence, *rca.Assessment, error) {
	if payload.Inputs.Engine != rcaEngineVersion {
		return nil, nil, errors.New("the analysis engine changed after this analysis was queued; request a new analysis")
	}
	evidence, err := s.readRCAAnalysisEvidence(ctx, analysis, payload)
	if err != nil {
		return nil, nil, err
	}
	return evidence, evidence.assess(rca.DefaultParams, evidence.budgeter), nil
}

// rcaAnalysisEvidence is an analysis's frozen inputs as the engine reads them.
type rcaAnalysisEvidence struct {
	input    rca.AnalysisInput
	budgeter *rca.Budgeter
	// workload is the load the run offered.
	workload rca.WorkloadKey
	// environment is the CI environment it says it ran against.
	environment string
	// deviceFiles says that the run kept devices' logs, video or screenshots.
	deviceFiles bool
	// complete adds to an assessment what is known apart from the engine.
	complete func(*rca.Assessment)
}

func (e *rcaAnalysisEvidence) assess(params rca.Params, budgeter *rca.Budgeter) *rca.Assessment {
	assessment := rca.AnalyzeWith(e.input, params, budgeter)
	e.complete(&assessment)
	return &assessment
}

// readRCAAnalysisEvidence reads an analysis's frozen inputs, and starts the
// engine's budget once the archives are in hand.
func (s *Server) readRCAAnalysisEvidence(ctx context.Context, analysis *storage.RCAAnalysis, payload rcaAnalysisPayload) (*rcaAnalysisEvidence, error) {
	if err := errors.Join(validateRCABrowserSelection(payload), validateRCABaselineSelection(payload)); err != nil {
		return nil, err
	}
	// Reading the archive is bounded by its size, not by the engine's
	// budget, which starts once the evidence is in hand: a slow download or
	// a long pass over the rows must not spend the time the engine's stages
	// need and turn a sound archive into an insufficient-evidence verdict
	// that identical requests would then be answered with.
	readCtx, cancelRead := context.WithTimeout(ctx, rcaMaxEvidenceReadTime)
	defer cancelRead()
	readErr := func(err error) error {
		if readCtx.Err() != nil && ctx.Err() == nil {
			return fmt.Errorf("reading the run's archive evidence took longer than %s; retry the analysis when the controller is less busy", rcaMaxEvidenceReadTime)
		}
		return err
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(readCtx, analysis.TestID)
	if !ok {
		return nil, errors.New("run archive not found")
	}
	lease, err := acquireArchiveMaterialized(readCtx, record)
	if err != nil {
		return nil, readErr(fmt.Errorf("materialize archive: %w", err))
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return nil, err
	}
	digest, err := rcaEvidenceDigest(manifest)
	if err != nil {
		return nil, err
	}
	if digest != payload.Inputs.Archive {
		return nil, errRCAArchiveChanged
	}
	summaries, err := readAllArchiveSummariesContext(readCtx, record)
	if err != nil {
		return nil, readErr(err)
	}
	resources, err := readAllArchiveRecordsContext[ResourceSample](readCtx, record, func(m *RunArchiveManifest) string { return m.ResourceSamplesFile })
	if err != nil {
		return nil, readErr(err)
	}
	evidence, frozen := s.frozenRCAEvidence(analysis, payload)
	// The evidence revision is a frozen input: the mapping decisions and
	// associated datasets it holds decide what the analysis judges, so an
	// analysis whose frozen revision cannot be read fails, and can be
	// requested again, rather than judging less and being reused for that.
	// An analysis that froze no revision has none to read.
	if !frozen && payload.Inputs.EvidenceRevision != 0 {
		return nil, errors.New("the analysis's frozen evidence revision could not be read")
	}
	if payload.Inputs.Mapping != "" && (!frozen || evidence.MappingDigest != payload.Inputs.Mapping) {
		return nil, errors.New("the evidence revision holding the analysis's mapping decisions could not be read")
	}
	if frozen && payload.Inputs.Enrichment != evidence.Enrichment.digest() {
		return nil, errors.New("the evidence revision holding what the providers answered could not be read")
	}
	if payload.Inputs.MetricKinds != "" && (!frozen || evidence.MetricKindsDigest != payload.Inputs.MetricKinds) {
		return nil, errors.New("the evidence revision holding the analysis's metric kind decisions could not be read")
	}
	// One pass over the rows counts results for validity and collects the
	// calls the graph is built from.
	counter := newValidityResultCounter(archiveValidityIntervals(manifest, summaries))
	calls := newGraphCallCollector()
	rows := newRCARowCollectors(manifest, summaries, archiveArrivalModel(manifest.Provenance.Workload))
	if err := forEachArchiveTransactionContext(readCtx, record, func(tx *TransactionEvent) error {
		counter.add(tx.Timestamp)
		rows.add(tx)
		if !deviceSessionFailure(tx) {
			calls.add(tx, rows.protocols.pageHosts...)
		}
		return readCtx.Err()
	}); err != nil {
		return nil, readErr(err)
	}
	if err := rows.percentiles.fillFromIntervals(readCtx, record, manifest); err != nil {
		return nil, readErr(err)
	}
	rows.instances.finish()
	// So are the provider's problems, alerts and error logs.
	observations := newGraphObservationCollector()
	levels := archiveLoadLevels(summaries, archiveRunStarted(manifest), archiveArrivalModel(manifest.Provenance.Workload))
	events, eventLimitations, err := readProviderEvents(readCtx, record, manifest, summaries, levels, observations.observe)
	if err != nil {
		return nil, readErr(err)
	}
	// What the providers answered about the anomalies joins what was archived.
	if evidence.Enrichment != nil {
		if events == nil {
			events = newProviderEvents(manifest, summaries, levels, observations.observe)
		}
		events.addEnrichment(evidence.Enrichment)
	}
	// The baseline run's archive is read now too, for the same reason: a
	// slow download or a long pass over its rows is the archive's size, not
	// the analysis. What it could not read, the comparison reports.
	var baselineArchive *rcaBaselineArchive
	var baselineLimitations []rca.Limitation
	if payload.Request.BaselineTestID != "" {
		baselineArchive, baselineLimitations, err = s.readRCAComparedArchive(ctx, readCtx, manifest, payload)
		if err != nil {
			return nil, readErr(err)
		}
		baselineLimitations = settleRCAReads(baselineLimitations, payload.Unread)
		defer baselineArchive.release()
		if baselineArchive.comparable() && baselineArchive.rowsErr == nil && baselineArchive.rows != nil {
			rows.compareWith(baselineArchive.rows)
		}
	}
	var history []rca.RunHistory
	var historyLimitations []rca.Limitation
	if baselineArchive.comparable() {
		// Running out of the read time costs only the runs not read yet, which
		// history says; only the caller's own cancellation stops the analysis.
		// It takes half of what is left, so that the time anatomy has some.
		historyCtx, cancel := rcaReadShare(readCtx)
		history, historyLimitations = s.readRCABaselineHistory(historyCtx, payload.BaselineSelection, rca.DefaultBudget)
		cancel()
		historyLimitations = settleRCAReads(historyLimitations, payload.Unread)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	// Each transaction's time anatomy, the run's and a comparable
	// baseline's, says where its extra time went; built from the same
	// frozen archives, before the engine's budget starts.
	// The build runs within what is left of the read time; running out of it
	// leaves the anatomy out (a limitation), and only the caller's own
	// cancellation stops the analysis.
	phaseAttributions, phaseLimitations, err := s.rcaPhaseAttributionInput(ctx, readCtx, record, baselineArchive)
	if err != nil {
		return nil, err
	}
	phaseLimitations = settleRCAReads(phaseLimitations, payload.Unread)
	// The engine's budget starts here, with the evidence in hand; the
	// detection reads below check it, as the stages do.
	budget := rca.DefaultBudget
	budgeter := rca.NewBudgeter(budget, nil, rca.LiveHeapBytes)
	input := rca.AnalysisInput{
		Acceptance: archiveAcceptance(manifest),
		Validity:   archiveValidityInput(manifest, counter.counted(), summaries, resources, rows.validity.evidence()),
		Phases:     phaseAttributions,
		Steps:      rows.steps.evidence(),
		LoadGroups: rows.steps.loadGroups(),
		Instances:  rows.instances.evidence(),
		Errors:     rows.errors.evidence(),

		BrowserSymptoms: payload.Inputs.BrowserSymptoms,
	}
	// The load generators' own series, what the run went through and what the
	// providers recorded as happening come before the monitors' many series.
	generators := generatorSeries(manifest, summaries, resources, generatorEvidence{})
	whole := slices.Concat(rows.errors.refusals(), continuitySeries(manifest, summaries, levels))
	reserved := len(generators.series) + len(whole)
	bindings := rcaSourceBindings(manifest, evidence.MonitorSources)
	var eventSeries []rca.Series
	var cutEvents []rca.Limitation
	if events != nil {
		events.bindings = bindings
		eventSeries, cutEvents = events.series(-1)
		reserved += len(eventSeries)
	}
	semantics := newRCAMetricSemantics(manifest, evidence.MetricKinds)
	// What the samples hold of the target is the monitors' kind of evidence,
	// and few.
	sampled := sampledMetricSeries(manifest, resources, semantics, budget.MaxSeriesPoints)
	reserved += len(sampled)
	if input.Detection, err = archiveDetectionInput(ctx, record, manifest, summaries, input.Validity.ArrivalModel, budgeter, budget, observations.observe, rows, reserved, semantics); err != nil {
		return nil, err
	}
	// Reading the series names the rows' percentiles as they are.
	input.Percentiles = rows.percentiles.evidence()
	joinSampledMetrics(&input.Detection, sampled, budget)
	generators.join(whole, rcaSeriesRoom(input.Detection.Series, budget))
	input.Detection.Series = append(input.Detection.Series, generators.series...)
	input.Detection.LeaveOut(generators.leftOut...)
	input.Detection.Limitations = append(input.Detection.Limitations, generators.limitations...)
	if baselineArchive != nil {
		baselineArchive.runGenerators = generators
	}
	// What the providers recorded as happening joins as event series.
	if events != nil {
		if room := rcaSeriesRoom(input.Detection.Series, budget); room >= 0 && room < len(eventSeries) {
			eventSeries, cutEvents = events.series(room)
		}
		eventLimitations = append(eventLimitations, cutEvents...)
		input.Detection.Series = append(input.Detection.Series, eventSeries...)
		input.Detection.Limitations = append(input.Detection.Limitations, eventLimitations...)
	}
	// Associated analysis datasets join as imported series, at the revisions
	// the evidence froze, within what the series budget leaves.
	// Joint action-dimension slices and detail series rank last (no hypothesis
	// uses them): the
	// series kinds read below may take the room they hold, and they give way
	// at the end.
	if frozen && len(evidence.Datasets) > 0 {
		limit := -1
		if budget.MaxSeries > 0 {
			limit = max(0, budget.MaxSeries-rcaPrimarySeries(input.Detection.Series))
		}
		imported, leftOut, limitations, err := s.rcaImportedSeries(ctx, normalizeProjectID(analysis.ProjectID), analysis.TestID, evidence.Datasets, summaries, limit, budgeter, budget.MaxWallTime/rcaImportedReadShare, semantics)
		if err != nil {
			return nil, err
		}
		input.Detection.Series = append(input.Detection.Series, imported...)
		input.Detection.LeaveOut(leftOut...)
		input.Detection.Limitations = append(input.Detection.Limitations, settleRCAReads(limitations, payload.Unread)...)
	}
	input.Detection.Limitations = append(input.Detection.Limitations, semantics.limitations()...)
	// Browser document metrics join as their measurement tuples' final
	// document p75 series, within what the series budget leaves.
	documentLimit := -1
	if budget.MaxSeries > 0 {
		documentLimit = max(0, budget.MaxSeries-rcaPrimarySeries(input.Detection.Series))
	}
	documents, limitations, err := rcaBrowserDocumentSeries(ctx, record, manifest, summaries, documentLimit, budget.MaxSeriesPoints)
	if err != nil {
		return nil, err
	}
	rows.protocols.attachPages(documents)
	input.Detection.Series = append(input.Detection.Series, documents...)
	input.Detection.Limitations = append(input.Detection.Limitations, limitations...)
	input.Detection.DocumentsIncomplete, input.Detection.DocumentsUnreadable = rcaDocumentEvidenceLoss(limitations)
	// The run's pinned browser policy sets the browser baselines' effect
	// floors and baseline mode; a run without document series has no
	// browser baseline to apply it to.
	if len(documents) > 0 || input.Detection.DocumentsIncomplete || input.Detection.DocumentsUnreadable {
		if input.Detection.BrowserPolicy, err = s.rcaBrowserBaselinePolicy(analysis.ProjectID, manifest); err != nil {
			return nil, err
		}
		if policy := input.Detection.BrowserPolicy; policy != nil {
			policy.NoneSelected = browserPolicySelectedNone(payload)
		}
	}
	if budget.MaxSeries > 0 {
		var gaveWay []rca.Series
		input.Detection.Series, gaveWay = trimRCAYieldingSeries(input.Detection.Series, budget.MaxSeries)
		input.Detection.LeaveOut(gaveWay...)
		input.Detection.Limitations = append(input.Detection.Limitations, rcaYieldedLimitations(gaveWay)...)
	}
	if frozen && evidence.DatasetsTruncated {
		input.Detection.Limitations = append(input.Detection.Limitations, rca.Limitation{Code: limitationImportedDatasetsCut, Detail: fmt.Sprintf("more than %d analysis datasets are associated with the run; the first %d by ID were judged", rcaMaxImportedDatasets, rcaMaxImportedDatasets)})
	}
	calls.keepPageHosts(rows.protocols.judgedHosts())
	input.Graph = archiveGraphInput(enrichedManifest(manifest, evidence.Enrichment), calls, observations, evidence.Mappings, bindings)
	input.Graph.Generators = generators.names
	input.Graph.Runs, input.Graph.DevicesIncomplete = rows.devices.list()
	input.Graph.SharedDevices = rows.devices.sharedLabels()
	input.Graph.DeviceCohorts = rows.devices.kinds.cohorts()
	input.Coverage, input.Detection.Baseline = s.rcaCoverage(ctx, baselineArchive, input, evidence, frozen, budgeter, budget)
	if events != nil {
		input.Coverage = append(input.Coverage, events.coverage(eventLimitations))
	}
	if evidence.Enrichment != nil {
		input.Coverage = append(input.Coverage, evidence.Enrichment.coverage())
		input.Detection.Limitations = append(input.Detection.Limitations, evidence.Enrichment.limitations()...)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var deviceLimitations []rca.Limitation
	if input.Detection.Baseline != nil {
		input.Detection.Baseline.History = history
		input.Changes = rcaRunChanges(manifest, baselineArchive.manifest)
		_, deviceLimitations = deviceAppChanges(manifest, baselineArchive.manifest)
	}
	if input.Detection.Baseline != nil && baselineArchive.rowsErr == nil {
		ran, had := rows.devices.kinds, baselineArchive.rows.devices.kinds
		input.Changes = append(input.Changes, deviceMixChanges(ran, had, commonGroups(manifest, baselineArchive.manifest))...)
		deviceLimitations = append(deviceLimitations, matchDeviceBaseline(&input, ran, had)...)
		input.BaselineSteps = baselineArchive.rows.steps.evidence()
		input.BaselineInstances = baselineArchive.rows.instances.evidence()
		input.BaselineErrors = baselineArchive.rows.errors.evidence()
		input.BaselinePercentiles = baselineArchive.rows.percentiles.evidence()
	}
	var targetLimitations []rca.Limitation
	input.Targets, targetLimitations = archiveTargets(manifest, rows.names, rows.devices, input.Detection.Series)
	input.Detection.Limitations = append(input.Detection.Limitations, boundSeriesNodes(input.Detection.Series)...)
	if input.Detection.Baseline != nil {
		boundSeriesNodes(input.Detection.Baseline.Series)
	}
	attachBoundSources(input.Detection.Series, bindings)
	return &rcaAnalysisEvidence{input: input, budgeter: budgeter, workload: comparisonWorkloadKey(&baselineComparisonRun{manifest: manifest}, nil, ""), environment: recordedEnvironment(manifest), deviceFiles: manifest.DeviceEvidenceFile != "", complete: func(assessment *rca.Assessment) {
		var limitations []rca.Limitation
		assessment.CoverageGuidance, limitations = guideRCACoverage(assessment.CoverageGuidance, manifest, input.Detection.Series, semantics, rows.devices)
		assessment.Limitations = append(assessment.Limitations, limitations...)
		assessment.Limitations = slices.Concat(assessment.Limitations, targetLimitations, phaseLimitations, deviceLimitations, payload.BaselineSelection.Limitations(), baselineLimitations, historyLimitations)
		assessment.BrowserSelection, assessment.BaselineSelection = payload.BrowserSelection, payload.BaselineSelection
		assessment.AnalysisID, assessment.Revision, assessment.Inputs = analysis.ID, analysis.Revision, payload.Inputs
	}}, nil
}

// rcaSeriesRoom is how many more series that rank above detail fit the budget,
// or -1 for no limit.
func rcaSeriesRoom(series []rca.Series, budget rca.Budget) int {
	if budget.MaxSeries <= 0 {
		return -1
	}
	return max(0, budget.MaxSeries-rcaPrimarySeries(series))
}

// archiveAcceptance is the run's SLA verdict, apart from its validity.
func archiveAcceptance(manifest *RunArchiveManifest) rca.Acceptance {
	acceptance := rca.Acceptance{Status: rca.AcceptanceUnknown, Details: append([]string{}, manifest.SLADetails...)}
	switch archiveSLAState(manifest) {
	case archiveSLAPassed:
		acceptance.Status = rca.AcceptancePassed
	case archiveSLABreached:
		acceptance.Status = rca.AcceptanceBreached
	case archiveSLANotConfigured:
		acceptance.Status = rca.AcceptanceNotConfigured
	case archiveSLANotEvaluated:
		acceptance.Details = append(acceptance.Details, "SLA criteria are configured but could not be evaluated from the archive")
	}
	return acceptance
}

// frozenRCAEvidence reads the evidence revision an analysis froze, and
// whether it could.
func (s *Server) frozenRCAEvidence(analysis *storage.RCAAnalysis, payload rcaAnalysisPayload) (rcaEvidence, bool) {
	var evidence rcaEvidence
	store, ok := s.store.(storage.RCAStore)
	if !ok {
		return evidence, false
	}
	revision, err := store.GetRCAEvidenceRevision(analysis.ProjectID, analysis.TestID, payload.Inputs.EvidenceRevision)
	if err != nil || json.Unmarshal(revision.Payload, &evidence) != nil {
		return rcaEvidence{}, false
	}
	return evidence, true
}

// rcaCoverage says how much of each kind of evidence the analysis had, and
// returns the requested baseline's detection evidence when it qualifies.
func (s *Server) rcaCoverage(ctx context.Context, baselineArchive *rcaBaselineArchive, input rca.AnalysisInput, evidence rcaEvidence, frozen bool, budgeter *rca.Budgeter, budget rca.Budget) ([]rca.Coverage, *rca.DetectionBaseline) {
	validity, detection, graph := input.Validity, input.Detection, input.Graph
	coverage := []rca.Coverage{}
	status := rca.CoverageComplete
	switch {
	case len(validity.Samples) == 0:
		status = rca.CoverageMissing
	case !validity.GeneratorIdentityRecorded:
		status = rca.CoveragePartial
	}
	coverage = append(coverage, rca.Coverage{Evidence: "generator_stats", Status: status, Detail: fmt.Sprintf("%d resource samples", len(validity.Samples))})
	intervalStatus := rca.CoverageComplete
	if len(validity.Intervals) == 0 {
		intervalStatus = rca.CoverageMissing
	}
	coverage = append(coverage, rca.Coverage{Evidence: "intervals", Status: intervalStatus, Detail: fmt.Sprintf("%d intervals", len(validity.Intervals))})
	transactions, dependencies, providers, imported, joint, documents, devices, sampled, events, generators, details := 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0
	for _, series := range detection.Series {
		switch {
		case series.Role == rca.RoleDetail:
			details++
		case series.Kind == rca.SeriesDevice:
			devices++
		case rca.DeviceSeries(series.ID):
			sampled++
		case strings.HasPrefix(series.ID, rca.SeriesGenerator+"/"):
			generators++
		case series.Kind == rca.SeriesEvent:
			events++
		case series.Kind == rca.SeriesProvider, strings.HasPrefix(series.ID, rca.SeriesBroker+"/"):
			providers++
		case series.Kind == rca.SeriesImported:
			imported++
		case series.Kind == rca.SeriesBrowserDocument:
			documents++
		case strings.HasPrefix(series.ID, rca.SeriesJointPrefix):
			joint++
		case strings.HasPrefix(series.ID, rca.NodeDependency+"/"):
			dependencies++
		default:
			transactions++
		}
	}
	seriesStatus := rca.CoverageComplete
	switch {
	case len(detection.Series) == 0 || len(detection.Levels) == 0:
		seriesStatus = rca.CoverageMissing
	case rcaDetectionEvidenceLimited(detection.Limitations):
		seriesStatus = rca.CoveragePartial
	}
	seriesDetail := fmt.Sprintf("%d transaction series, %d dependency series, %d provider series, %s", transactions, dependencies, providers, reportCountNoun(int64(len(detection.Levels)), "load level", "load levels"))
	if imported > 0 || joint > 0 {
		seriesDetail += fmt.Sprintf(", %d imported series, %d joint action-dimension series", imported, joint)
	}
	if documents > 0 {
		seriesDetail += fmt.Sprintf(", %d browser document series", documents)
	}
	if devices > 0 {
		seriesDetail += fmt.Sprintf(", %d device crash series", devices)
	}
	if sampled > 0 {
		seriesDetail += fmt.Sprintf(", %d device metric series", sampled)
	}
	if generators > 0 {
		seriesDetail += fmt.Sprintf(", %d load generator series", generators)
	}
	if events > 0 {
		seriesDetail += fmt.Sprintf(", %d event series", events)
	}
	if details > 0 {
		seriesDetail += fmt.Sprintf(", %d detail series", details)
	}
	coverage = append(coverage, rca.Coverage{Evidence: "detection_series", Status: seriesStatus, Detail: seriesDetail})
	topology := rca.CoverageComplete
	bound := 0
	for _, source := range graph.Sources {
		if source.Service != "" {
			bound++
		}
	}
	switch {
	case len(graph.Entities)+len(graph.Relations)+bound == 0:
		topology = rca.CoverageMissing
	case len(graph.Limitations) > 0:
		topology = rca.CoveragePartial
	}
	coverage = append(coverage, rca.Coverage{Evidence: "topology", Status: topology, Detail: fmt.Sprintf("%d calls, %d provider entities, %d provider relations, %d mapping decisions, %d bound monitor sources", len(graph.Calls), len(graph.Entities), len(graph.Relations), len(graph.Mappings), bound)})
	if frozen {
		names := make([]string, 0, len(evidence.Sidecars))
		for name := range evidence.Sidecars {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			row := rcaSidecarCoverage(name, evidence.Sidecars[name])
			if name == "interval_distributions" {
				row = rcaIntervalsRead(row, detection.Limitations)
			}
			coverage = append(coverage, row)
		}
		monitor := rca.CoverageComplete
		incomplete := 0
		for _, source := range evidence.MonitorSources {
			if source.CoverageReason != "" {
				incomplete++
			}
		}
		switch {
		case len(evidence.MonitorSources) == 0:
			monitor = rca.CoverageMissing
		case incomplete > 0:
			monitor = rca.CoveragePartial
		}
		coverage = append(coverage, rca.Coverage{Evidence: "monitor_sources", Status: monitor, Detail: fmt.Sprintf("%d sources, %d incomplete", len(evidence.MonitorSources), incomplete),
			Sources: rcaCoverageSources(evidence.MonitorSources)})
	}
	var baseline *rca.DetectionBaseline
	if baselineArchive != nil {
		var baselineCoverage rca.Coverage
		baselineCoverage, baseline = s.rcaBaselineEvidence(ctx, baselineArchive, budgeter, budget)
		coverage = append(coverage, baselineCoverage)
	}
	return coverage, baseline
}

// rcaSidecarsRead names the evidence sidecars the analysis reads. One that
// starts reading another adds it here.
var rcaSidecarsRead = map[string]bool{"interval_distributions": true}

// rcaSidecarCoverage says what a sidecar contributed: nothing is complete
// unless it was read. state is present, truncated or absent.
func rcaSidecarCoverage(name, state string) rca.Coverage {
	switch {
	case state == "absent":
		return rca.Coverage{Evidence: name, Status: rca.CoverageMissing}
	case !rcaSidecarsRead[name]:
		return rca.Coverage{Evidence: name, Status: rca.CoverageNotUsed, Detail: "archived, not read by this analysis"}
	case state == "truncated":
		return rca.Coverage{Evidence: name, Status: rca.CoveragePartial}
	}
	return rca.Coverage{Evidence: name, Status: rca.CoverageComplete}
}

// rcaIntervalsRead is the interval distributions' coverage given how reading
// them went.
func rcaIntervalsRead(row rca.Coverage, limitations []rca.Limitation) rca.Coverage {
	switch {
	case row.Status == rca.CoverageMissing:
	case slices.ContainsFunc(limitations, func(l rca.Limitation) bool {
		return l.Code == limitationDetectionEvidenceUnreadable && strings.HasPrefix(l.Detail, detailIntervalsUnreadable)
	}):
		row.Status, row.Detail = rca.CoverageMissing, "archived, but could not be read"
	case intervalsCut(limitations):
		row.Status = rca.CoveragePartial
	}
	return row
}

// rcaBaselineArchive is the baseline run's archive as the assessment reads it
// before the engine's budget starts: the record under its materialization
// lease, its manifest, the workload qualification against the run, its
// interval summaries and the dependencies its rows reached. What could not be
// read is recorded, so the comparison reports it as the baseline's coverage
// rather than failing the analysis. The lease is held until release.
type rcaBaselineArchive struct {
	testID string
	// coverage is the baseline's coverage as far as the read got; the
	// comparison refines it.
	coverage        rca.Coverage
	record          *storage.RunArchiveRecord
	lease           *archiveMaterializationLease
	manifest        *RunArchiveManifest
	currentManifest *RunArchiveManifest
	currentKey      rca.WorkloadKey
	key             rca.WorkloadKey
	qualification   rca.WorkloadQualification
	summaries       []IntervalSummaryRecord
	summariesErr    error
	rows            *rcaRowCollectors
	rowsErr         error
	// resources are its generators' samples, and runGenerators the run's own.
	resources    []ResourceSample
	resourcesErr error
	// interrupted is why something of it could not be read just now, though it
	// may be there: nothing may be concluded from its absence.
	interrupted   error
	runGenerators generatorEvidence
}

// comparable reports whether the baseline's series can be compared with the
// run's: its archive is the one the analysis froze and its workload is not
// unqualified.
func (b *rcaBaselineArchive) comparable() bool {
	return b != nil && b.manifest != nil && b.qualification.Status != rca.BaselineUnqualified
}

func (b *rcaBaselineArchive) release() {
	if b != nil && b.lease != nil {
		b.lease.Release()
		b.lease = nil
	}
}

// rcaReadShare is half of what is left of the evidence read time.
func rcaReadShare(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Until(deadline)/2)
}

// readRCAComparedArchive reads the archive of the run an analysis is compared
// with. Nobody asked for an automatic baseline, so it takes only a share of
// the read time, and one not read within it costs the comparison and not the
// analysis.
func (s *Server) readRCAComparedArchive(ctx, readCtx context.Context, manifest *RunArchiveManifest, payload rcaAnalysisPayload) (*rcaBaselineArchive, []rca.Limitation, error) {
	baselineCtx, cancel := readCtx, context.CancelFunc(func() {})
	automatic := payload.BaselineSelection != nil && !payload.BaselineNamed
	if automatic {
		baselineCtx, cancel = rcaReadShare(readCtx)
	}
	defer cancel()
	b := s.readRCABaselineArchive(baselineCtx, manifest, payload.Request.BaselineTestID, payload.Inputs.Baseline)
	err := baselineCtx.Err()
	detail := detailBaselineNotRead + " within its share of the evidence read time"
	if err == nil {
		if b.interrupted == nil {
			return b, nil, nil
		}
		slog.Warn("a baseline archive could not be read for a root-cause analysis", "baseline_test_id", b.testID, "error", b.interrupted)
		err, detail = fmt.Errorf("the baseline's archive could not be read just now; request the analysis again: %w", b.interrupted), detailBaselineNotRead+", for it did not answer just then"
	}
	b.release()
	if !automatic || ctx.Err() != nil {
		return nil, nil, err
	}
	// As a stage the budget skipped, it does not answer an identical request.
	return &rcaBaselineArchive{testID: b.testID, coverage: rca.Coverage{Evidence: "baseline", Status: rca.CoverageMissing, Detail: detail}},
		[]rca.Limitation{{Code: rca.LimitationStageSkipped, Detail: detailBaselineComparison + detail}}, nil
}

// detailBaselineNotRead begins why an automatic baseline was given up.
const detailBaselineNotRead = "the automatic baseline's archive was not read"

// readRCABaselineArchive reads the baseline run's archive: materializing it,
// its manifest and digest check, the workload qualification against the run
// and, unless the workload is unqualified, its interval summaries and one
// pass over its rows for the dependencies they reached and their steps. It is the archive's size that
// bounds this, as for the run's own archive, so it runs before the engine's
// budget starts.
func (s *Server) readRCABaselineArchive(ctx context.Context, manifest *RunArchiveManifest, baselineID, digest string) *rcaBaselineArchive {
	b := &rcaBaselineArchive{testID: baselineID, coverage: rca.Coverage{Evidence: "baseline", Status: rca.CoverageMissing, Detail: "baseline archive unavailable"}}
	// passing notes a failure that may be gone by the next request.
	passing := func(err error) {
		if b.interrupted == nil && isTransientArchiveError(err) {
			b.interrupted = err
		}
	}
	record, ok, err := s.lookupRunArchive(ctx, baselineID)
	if passing(err); err != nil || !ok {
		return b
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if passing(err); err != nil {
		return b
	}
	b.record, b.lease = record, lease
	baselineManifest, err := loadRunArchiveManifestFromRecord(record)
	if passing(err); err != nil {
		return b
	}
	if current, err := rcaEvidenceDigest(baselineManifest); err != nil || current != digest {
		b.coverage.Detail = "baseline archive changed after the analysis was requested"
		return b
	}
	b.manifest = baselineManifest
	b.currentManifest = manifest
	b.key = comparisonWorkloadKey(&baselineComparisonRun{manifest: baselineManifest}, nil, "")
	b.currentKey = comparisonWorkloadKey(&baselineComparisonRun{manifest: manifest}, nil, "")
	b.qualification = rca.QualifyBaseline(b.currentKey, b.key)
	status := rca.CoverageComplete
	if b.qualification.Status != rca.BaselineQualified {
		status = rca.CoveragePartial
	}
	detail := b.qualification.Status
	if len(b.qualification.Reasons) > 0 {
		detail += ": " + strings.Join(b.qualification.Reasons, ", ")
	}
	b.coverage = rca.Coverage{Evidence: "baseline", Status: status, Detail: detail}
	if b.qualification.Status == rca.BaselineUnqualified {
		return b
	}
	if b.summaries, b.summariesErr = readAllArchiveSummariesContext(ctx, record); b.summariesErr != nil {
		passing(b.summariesErr)
		return b
	}
	b.resources, b.resourcesErr = readAllArchiveRecordsContext[ResourceSample](ctx, record, func(m *RunArchiveManifest) string { return m.ResourceSamplesFile })
	// The baseline's own dependencies and steps, so theirs can be compared at
	// the same level too.
	b.rows = newRCARowCollectors(baselineManifest, b.summaries, archiveArrivalModel(&b.key))
	b.rowsErr = forEachArchiveTransactionContext(ctx, record, func(tx *TransactionEvent) error {
		b.rows.add(tx)
		return ctx.Err()
	})
	if b.rowsErr == nil {
		b.rowsErr = b.rows.percentiles.fillFromIntervals(ctx, record, baselineManifest)
	}
	passing(b.resourcesErr)
	passing(b.rowsErr)
	b.rows.instances.finish()
	return b
}

// rcaBaselineEvidence reports the baseline's coverage and, when its archive
// was read and its workload is not unqualified, reads its load levels and
// series within the engine's budget, so detection can compare each level
// with the baseline's same level.
func (s *Server) rcaBaselineEvidence(ctx context.Context, b *rcaBaselineArchive, budgeter *rca.Budgeter, budget rca.Budget) (rca.Coverage, *rca.DetectionBaseline) {
	if b == nil {
		return rca.Coverage{Evidence: "baseline", Status: rca.CoverageMissing, Detail: "baseline archive unavailable"}, nil
	}
	coverage := b.coverage
	if !b.comparable() {
		return coverage, nil
	}
	if b.summariesErr == nil {
		var evidence rca.DetectionInput
		var err error
		rows := b.rows
		if b.rowsErr != nil {
			// Part of its rows would read as a change of its own.
			rows = nil
		}
		// What its load generators used, too, before its monitors' series.
		generators := generatorEvidence{}
		if b.resourcesErr == nil {
			generators = generatorSeries(b.manifest, b.summaries, b.resources, b.runGenerators)
			generators.sameGenerator(b.runGenerators)
		}
		var refused []rca.Series
		if rows != nil {
			refused = rows.errors.refusals()
		}
		semantics := newRCAMetricSemantics(b.manifest, nil)
		var sampled []rca.Series
		if b.resourcesErr == nil {
			sampled = sampledMetricSeries(b.manifest, b.resources, semantics, budget.MaxSeriesPoints)
		}
		if evidence, err = archiveDetectionInput(ctx, b.record, b.manifest, b.summaries, archiveArrivalModel(&b.key), budgeter, budget, nil, rows, len(sampled)+len(generators.series)+len(refused), semantics); err == nil {
			joinSampledMetrics(&evidence, sampled, budget)
			if b.rowsErr != nil {
				evidence.Limitations = append(evidence.Limitations, rca.Limitation{Code: limitationDetectionEvidenceUnreadable, Detail: "the baseline's rows could not be read: " + b.rowsErr.Error()})
			}
			if b.resourcesErr != nil {
				evidence.Limitations = append(evidence.Limitations, rca.Limitation{Code: limitationDetectionEvidenceUnreadable, Detail: "the baseline's load generator samples could not be read: " + b.resourcesErr.Error()})
			}
			generators.join(refused, rcaSeriesRoom(evidence.Series, budget))
			evidence.Series = append(evidence.Series, generators.series...)
			evidence.Limitations = append(evidence.Limitations, generators.limitations...)
			// The baseline's browser document tuples, so a document series
			// is judged against the same tuple of the baseline run.
			// As for the run itself, joint slices give way to them.
			documentLimit := -1
			if budget.MaxSeries > 0 {
				documentLimit = max(0, budget.MaxSeries-rcaPrimarySeries(evidence.Series))
			}
			documentsIncomplete := false
			if documents, limitations, docErr := rcaBrowserDocumentSeries(ctx, b.record, b.manifest, b.summaries, documentLimit, budget.MaxSeriesPoints); docErr == nil {
				evidence.Series = append(evidence.Series, documents...)
				evidence.Limitations = append(evidence.Limitations, limitations...)
				// Each limitation here says document evidence is missing:
				// dropped observations or series the budget left out.
				documentsIncomplete = len(limitations) > 0
			} else if ctx.Err() == nil {
				documentsIncomplete = true
				evidence.Limitations = append(evidence.Limitations, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: "the baseline's browser document evidence could not be read: " + docErr.Error()})
			}
			if budget.MaxSeries > 0 {
				var gaveWay []rca.Series
				evidence.Series, gaveWay = trimRCAYieldingSeries(evidence.Series, budget.MaxSeries)
				evidence.Limitations = append(evidence.Limitations, rcaYieldedLimitations(gaveWay)...)
			}
			// What limited the baseline's own evidence limits every
			// comparison with it.
			codes := make([]string, 0, len(evidence.Limitations))
			for _, l := range evidence.Limitations {
				// A longer baseline is coarsened, and no conclusion rests on
				// its detail; neither limits the comparison. Nor does what only
				// says how its series were read.
				if !rcaDetailLimitations[l.Code] && !rcaInformationalDetectionLimitations[l.Code] {
					codes = append(codes, l.Code)
				}
			}
			if len(codes) > 0 {
				coverage.Status = rca.CoveragePartial
				coverage.Detail += "; baseline evidence: " + strings.Join(slices.Compact(slices.Sorted(slices.Values(codes))), ", ")
			}
			return coverage, &rca.DetectionBaseline{TestID: b.testID, Qualification: b.qualification.Status, QualificationReasons: b.qualification.Reasons,
				ScriptChangedGroups: rcaBrowserScriptChangedGroups(b.currentKey, b.key, b.currentManifest, b.manifest, evidence.Series...), DocumentsIncomplete: documentsIncomplete, Levels: evidence.Levels, Series: evidence.Series}
		}
	}
	coverage.Status, coverage.Detail = rca.CoveragePartial, b.coverage.Detail+"; its series could not be read"
	return coverage, nil
}

// rcaInformationalDetectionLimitations say how the series were read, not
// that evidence was missing or cut, so they do not make the detection
// coverage partial.
var rcaInformationalDetectionLimitations = map[string]bool{limitationActionsJudged: true, limitationCumulativeSeriesRated: true, limitationActionDetailCut: true, limitationDependencyDetailCut: true, limitationRowWindowsWidened: true, rca.LimitationSeriesCoarsened: true,
	limitationErrorClassSeriesCut: true, limitationGeneratorFailures: true, limitationMetricSemanticsKeywordOnly: true, limitationMetricSemanticsOverrideConflict: true, limitationMetricSemanticsBoundUnit: true, limitationMetricSemanticsPolarityUnused: true, limitationMetricSemanticsUnmatched: true,
	// The provider_events row says these.
	limitationProviderEventsCut: true, limitationProviderEventSample: true, limitationGeneratorMetricsMissing: true,
	limitationByteEvidenceMissing: true, limitationConnectionClassUnknown: true, limitationBrokerEntityUnmatched: true, limitationDatabaseUnresolved: true,
	// The series are whole; what was sampled is how their changes are divided.
	rca.LimitationAttributionTruncated: true,
	rca.LimitationThinBuckets:          true, rca.LimitationPercentilesUnavailable: true, rca.LimitationDeviceSessionRowsExcluded: true}

// rcaDetailLimitations do not limit a comparison with the baseline run they
// were found in.
var rcaDetailLimitations = map[string]bool{limitationSteadyTimeNotJudged: true, rca.LimitationSeriesCoarsened: true, limitationActionDetailCut: true, limitationDependencyDetailCut: true, limitationRowWindowsWidened: true, limitationErrorClassSeriesCut: true, limitationGeneratorFailures: true, limitationGeneratorMetricsMissing: true,
	limitationByteEvidenceMissing: true, limitationConnectionClassUnknown: true, limitationBrokerEntityUnmatched: true, limitationDatabaseUnresolved: true,
	rca.LimitationThinBuckets: true, rca.LimitationPercentilesUnavailable: true, rca.LimitationDeviceSessionRowsExcluded: true}

// rcaDetectionEvidenceLimited reports whether any detection limitation says
// evidence was missing, cut or unreadable.
func rcaDetectionEvidenceLimited(limitations []rca.Limitation) bool {
	for _, l := range limitations {
		if !rcaInformationalDetectionLimitations[l.Code] {
			return true
		}
	}
	return false
}
