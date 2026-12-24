package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	analytics "github.com/jasonczech/apexload/pkg/analysis/duckdb"
	"github.com/jasonczech/apexload/pkg/internal/diskspace"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

type AnalysisSeriesSelection struct {
	DatasetID   string            `json:"dataset_id,omitempty"`
	RunID       string            `json:"run_id,omitempty"`
	SourceID    string            `json:"source_id,omitempty"`
	Transaction string            `json:"transaction,omitempty"`
	Protocol    string            `json:"protocol,omitempty"`
	Group       string            `json:"group,omitempty"`
	Dimensions  map[string]string `json:"dimensions,omitempty"`
	Host        string            `json:"host,omitempty"`
	Service     string            `json:"service,omitempty"`
	Metric      string            `json:"metric"`
	Aggregation string            `json:"aggregation"`
	// DatasetArtifactSHA256 pins a dataset selection to the committed
	// artifacts it was saved against (the dataset's artifact_sha256); a
	// dataset that changed since is refused rather than read.
	DatasetArtifactSHA256 string `json:"dataset_artifact_sha256,omitempty"`
	// ArchiveManifestSHA256 pins a run selection to the run archive manifest
	// SHA-256 it was saved against; a run archive that changed since is refused.
	ArchiveManifestSHA256 string `json:"archive_manifest_sha256,omitempty"`
}

type AnalysisComparisonRequest struct {
	Left           AnalysisSeriesSelection                             `json:"left"`
	Right          AnalysisSeriesSelection                             `json:"right"`
	From           time.Time                                           `json:"from"`
	To             time.Time                                           `json:"to"`
	BucketSeconds  int                                                 `json:"bucket_seconds"`
	MaxLagSeconds  int                                                 `json:"max_lag_seconds"`
	Mode           string                                              `json:"mode"` // overlay or correlation
	Alignment      string                                              `json:"alignment,omitempty"`
	CoveragePolicy string                                              `json:"coverage_policy,omitempty"`
	CatalogVersion string                                              `json:"catalog_version,omitempty"`
	providerSeries map[analysisSeriesSelectionKey]analysis.MetricPoint `json:"-"`
	// sampleExclusions, when set, receives each run selection's raw sample
	// exclusions (reasons bucketing would reduce to missing buckets).
	sampleExclusions map[analysisSeriesSelectionKey]map[string]int `json:"-"`
}

type analysisSeriesSelectionKey string

func analysisSelectionKey(selection AnalysisSeriesSelection) analysisSeriesSelectionKey {
	body, _ := json.Marshal(selection)
	return analysisSeriesSelectionKey(body)
}

func (q AnalysisComparisonRequest) validate() error {
	if q.From.IsZero() || !q.To.After(q.From) || q.To.Sub(q.From) > 366*24*time.Hour || q.BucketSeconds < 1 || q.BucketSeconds > 86400 || q.To.Sub(q.From).Seconds()/float64(q.BucketSeconds) > analysis.MaxSeriesPoints || q.MaxLagSeconds < 0 || q.MaxLagSeconds > 3600 || q.MaxLagSeconds%q.BucketSeconds != 0 || 2*q.MaxLagSeconds/q.BucketSeconds+1 > 121 {
		return errors.New("invalid bounded comparison window or lag")
	}
	if q.Mode != "overlay" && q.Mode != "correlation" {
		return errors.New("choose overlay or correlation")
	}
	if q.Alignment != "" && q.Alignment != "utc" && q.Alignment != "elapsed" {
		return errors.New("alignment must be utc or elapsed")
	}
	if q.CoveragePolicy != "" && q.CoveragePolicy != "complete_bucket" && q.CoveragePolicy != "required" {
		return errors.New("coverage_policy must be complete_bucket or required")
	}
	if q.CatalogVersion != "" && q.CatalogVersion != analysis.CatalogVersion {
		return errors.New("unsupported catalog_version")
	}
	for _, s := range []AnalysisSeriesSelection{q.Left, q.Right} {
		if s.DatasetID != "" {
			if err := validateImportedIdentitySelection(s); err != nil {
				return err
			}
		}
		if len(s.Protocol) > 64 || len(s.Group) > 256 || len(s.Host) > 256 || len(s.Service) > 256 || len(s.Dimensions) > 16 {
			return errors.New("protocol or group identity exceeds limit")
		}
		if s.DatasetArtifactSHA256 != "" && (s.DatasetID == "" || !analysisDatasetArtifactDigestValid(s.DatasetArtifactSHA256)) {
			return errors.New("dataset_artifact_sha256 pins a dataset selection and is a lowercase SHA-256")
		}
		if s.ArchiveManifestSHA256 != "" && (s.RunID == "" || !analysisDatasetArtifactDigestValid(s.ArchiveManifestSHA256)) {
			return errors.New("archive_manifest_sha256 pins a run selection and is a lowercase SHA-256")
		}
		for k, v := range s.Dimensions {
			if k == "" || len(k) > 128 || len(v) > 128 {
				return errors.New("invalid selected dimensions")
			}
		}
		switch s.Aggregation {
		case "avg", "min", "max", "sum", "count", "rate", "p50", "p95", "p99":
		case "p90":
			if s.DatasetID == "" && !isAnalysisByteMetric(s.Metric) {
				return errors.New("unsupported aggregation")
			}
		case "p75", "p999":
			// Only an imported summary can declare these statistics.
			if s.DatasetID == "" {
				return errors.New("unsupported aggregation")
			}
		default:
			return errors.New("unsupported aggregation")
		}
		if (s.DatasetID == "") == (s.RunID == "") || s.Metric == "" || len(s.Metric) > 256 || len(s.Transaction) > 256 || s.DatasetID == "" && len(s.SourceID) > 128 || s.DatasetID != "" && len(s.SourceID) > 256 || len(s.RunID) > 128 || len(s.DatasetID) > 128 {
			return errors.New("each series requires a dataset or run and bounded metric identity")
		}
	}
	return nil
}

func (s *Server) handleAnalysisAssociation(w http.ResponseWriter, r *http.Request) {
	store, in := s.loadAnalysisImport(w, r)
	if in == nil {
		return
	}
	if in.State != "ready" {
		writeError(w, 409, "only committed datasets can be associated")
		return
	}
	var req struct {
		RunID    string `json:"run_id"`
		Revision int64  `json:"revision"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if saved := s.applyAnalysisAssociation(w, r, store, in, req.RunID, req.Revision); saved != nil {
		writeJSON(w, 200, saved)
	}
}

// The legacy and negotiated routes share the same project and revision CAS owner.
func (s *Server) applyAnalysisAssociation(w http.ResponseWriter, r *http.Request, store storage.AnalysisImportStore, in *storage.AnalysisImport, runID string, revision int64) *storage.AnalysisImport {
	if revision != in.Revision {
		writeError(w, 409, "dataset revision conflict")
		return nil
	}
	if runID != "" {
		run, err := s.store.GetTest(runID)
		if err != nil || run.ProjectID != in.ProjectID {
			writeError(w, 404, "run not found in this project")
			return nil
		}
	}
	in.RunID = runID
	saved, err := store.SaveAnalysisImport(*in, in.Revision)
	if err != nil {
		writeError(w, 409, "dataset association changed concurrently")
		return nil
	}
	s.recordAuditEvent(r, "analysis.dataset.associate", "success", "analysis_import", in.ID, in.ProjectID, map[string]any{"run_id": runID})
	reportAnalysisArtifactDigest(saved)
	return saved
}

func (s *Server) handleAnalysisComparison(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project_id")
	if !analysisProjectEnabled(project) && !runMonitoringEnabled(project) {
		writeError(w, 409, "analysis is not enabled for this project")
		return
	}
	var q AnalysisComparisonRequest
	if !decodeAnalysisQueryRequest(w, r, &q) {
		return
	}
	if err := q.validate(); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	releasePipeline, ok := s.admitAnalysisPipeline(w)
	if !ok {
		return
	}
	defer releasePipeline()
	ctx, cancel := context.WithTimeout(withAnalysisArtifactSelections(r.Context()), time.Minute)
	defer cancel()
	requested := q
	if q.Left.DatasetID != "" || q.Right.DatasetID != "" {
		window := nativeAnalysisTimeWindow(q.From, q.To)
		q.From, q.To = window.From, window.To
		if err := q.validate(); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		ctx = withAnalysisTimeWindow(ctx, window)
	}
	// A pinned dataset that changed conflicts with its current artifacts.
	ctx, pipeline, dir, err := s.prepareNativeAnalysisComparison(ctx, project, q)
	if errors.Is(err, errAnalysisDatasetChanged) {
		writeError(w, 409, err.Error())
		return
	}
	if err != nil {
		writeError(w, 422, err.Error())
		return
	}
	defer closeNativeAnalysisPipeline(pipeline, dir)
	q.providerSeries = map[analysisSeriesSelectionKey]analysis.MetricPoint{}
	q.sampleExclusions = map[analysisSeriesSelectionKey]map[string]int{}
	left, leftRun, err := s.loadAnalysisSelection(ctx, project, q.Left, q)
	if errors.Is(err, errAnalysisDatasetChanged) {
		writeError(w, 409, err.Error())
		return
	}
	if err != nil {
		writeError(w, 422, err.Error())
		return
	}
	right, rightRun, err := s.loadAnalysisSelection(ctx, project, q.Right, q)
	if errors.Is(err, errAnalysisDatasetChanged) {
		writeError(w, 409, err.Error())
		return
	}
	if err != nil {
		writeError(w, 422, err.Error())
		return
	}
	// An explicit, project-authorized association is required before overlaying
	// external evidence with a managed run. Dataset identities remain separate.
	if q.Left.RunID != "" && q.Right.DatasetID != "" && rightRun != q.Left.RunID || q.Right.RunID != "" && q.Left.DatasetID != "" && leftRun != q.Right.RunID {
		writeError(w, 409, "associate the external dataset with this run before comparison")
		return
	}
	response := AnalysisComparisonResponse{Left: left, Right: right, Request: requested, TimeWindow: completedAnalysisTimeWindow(ctx), Advisory: true, Interpretation: "Correlation is association, not proof of causation.", ArtifactSelections: completedAnalysisArtifactSelections(ctx), PanelInputs: s.buildComparisonSavedPanelInputs(ctx, project, q)}
	if q.Mode == "overlay" {
		leftProvider, leftNative := q.providerSeries[analysisSelectionKey(q.Left)]
		rightProvider, rightNative := q.providerSeries[analysisSelectionKey(q.Right)]
		if leftNative && rightNative && !compatibleNativeMonitorComparison(leftProvider, rightProvider) {
			writeError(w, 422, "provider metric identity, dimensions, statistic and resolution must match for comparison")
			return
		}
		if q.Left.Aggregation != q.Right.Aggregation || len(left) > 0 && len(right) > 0 && !analysis.CompatibleOverlay(left[0], right[0]) {
			writeError(w, 422, "incompatible units or measurement semantics prevent overlay")
			return
		}
	} else {
		// Normalize only the authorized calculation copies; response evidence
		// retains its original dataset/run/source identities.
		a, b := append([]analysis.MetricPoint(nil), left...), append([]analysis.MetricPoint(nil), right...)
		for _, points := range [][]analysis.MetricPoint{a, b} {
			for i := range points {
				points[i].RunID = ""
				points[i].DatasetID = ""
				points[i].RelativeTimeMS = nil
				points[i].ActiveRuntimeMS = nil
			}
		}
		scores, err := analysis.LaggedCorrelation(a, b, q.From, q.To, q.BucketSeconds, q.MaxLagSeconds)
		if err != nil {
			writeError(w, 422, err.Error())
			return
		}
		response.Correlation = scores
		semantics := analysis.DescribeCorrelation(q.Left.Metric, q.Left.Aggregation, left, q.Right.Metric, q.Right.Aggregation, right)
		semantics.Left.ExcludedSamples = q.sampleExclusions[analysisSelectionKey(q.Left)]
		semantics.Right.ExcludedSamples = q.sampleExclusions[analysisSelectionKey(q.Right)]
		response.CorrelationSemantics = &semantics
	}
	if err := s.verifyNativeAnalysisComparison(ctx, project); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if !requireAuthorizedProjectMatch(w, r, project) {
		return
	}
	if !analysisQueryContextLive(ctx) {
		writeError(w, 409, "comparison deadline or cancellation reached")
		return
	}
	writeJSON(w, 200, response)
}

func compatibleNativeMonitorComparison(a, b analysis.MetricPoint) bool {
	if a.Provider == nil || b.Provider == nil {
		return false
	}
	x, y := a.Provider, b.Provider
	return a.Unit == b.Unit && a.Kind == b.Kind && a.InputKind == b.InputKind && maps.Equal(a.Dimensions, b.Dimensions) && maps.Equal(x.EntityIDs, y.EntityIDs) && x.Name == y.Name && x.Backend == y.Backend && x.MetricID == y.MetricID && x.Statistic == y.Statistic && x.ResolutionSeconds == y.ResolutionSeconds && x.QueryWindow == y.QueryWindow && x.Synthetic == y.Synthetic
}

func (s *Server) loadAnalysisSelection(ctx context.Context, project string, selection AnalysisSeriesSelection, q AnalysisComparisonRequest) ([]analysis.MetricPoint, string, error) {
	if err := ensureAnalysisBackend(s.store); err != nil {
		return nil, "", err
	}
	if selection.DatasetID != "" {
		if shared, _ := ctx.Value(analysisComparisonPipelineKey{}).(*analysisComparisonPipeline); shared != nil {
			if len(shared.plans) > 2 {
				return nil, "", errors.New("comparison plan exceeds admitted population")
			}
			var plan analysisDatasetQueryPlan
			var nativeQuery analytics.SeriesQuery
			found := false
			for _, candidate := range shared.plans {
				if candidate.dataset == nil || candidate.dataset.ID != selection.DatasetID || candidate.dataset.ProjectID != project {
					continue
				}
				if err := checkAnalysisDatasetPin(selection.DatasetArtifactSHA256, candidate.dataset); err != nil {
					return nil, "", err
				}
				query, err := importedNativeSeriesQuery(project, candidate.dataset, selection, q)
				if err != nil {
					return nil, "", err
				}
				identity, err := analysisNativeQueryIdentity(candidate.dataset, query)
				if err != nil {
					return nil, "", err
				}
				if exact, exists := shared.plans[identity]; exists {
					plan, nativeQuery, found = exact, query, true
					break
				}
			}
			if !found {
				return nil, "", errors.New("dataset selection is outside comparison plan")
			}
			points, err := queryAnalysisDataset(ctx, plan.dataset, nativeQuery)
			return points, plan.dataset.RunID, err
		}
		store, ok := s.store.(storage.AnalysisImportStore)
		if !ok {
			return nil, "", errors.New("dataset storage unavailable")
		}
		in, err := store.GetAnalysisImport(selection.DatasetID)
		if err != nil || in == nil || in.ProjectID != project || in.State != "ready" {
			if selection.DatasetArtifactSHA256 != "" {
				return nil, "", errors.New("missing_input: committed dataset not found in project")
			}
			return nil, "", errors.New("committed dataset not found in project")
		}
		if err := checkAnalysisDatasetPin(selection.DatasetArtifactSHA256, in); err != nil {
			return nil, "", err
		}
		if !analysisProjectEnabled(project) {
			return nil, "", errors.New("native analysis disabled for project")
		}
		nativeQuery, err := importedNativeSeriesQuery(project, in, selection, q)
		if err != nil {
			return nil, "", err
		}
		snapshot, err := snapshotAnalysisQueryDataset(in)
		if err != nil {
			return nil, "", err
		}
		points, err := queryAnalysisDataset(ctx, snapshot, nativeQuery)
		if err != nil {
			return nil, "", err
		}
		if err := s.verifyNativeDatasetQuery(ctx, project, snapshot); err != nil {
			return nil, "", err
		}
		return points, snapshot.RunID, nil
	}
	run, err := s.store.GetTest(selection.RunID)
	if err != nil || run.ProjectID != project {
		if selection.ArchiveManifestSHA256 != "" {
			return nil, "", errors.New("missing_input: run not found in project")
		}
		return nil, "", errors.New("run not found in project")
	}
	if selection.ArchiveManifestSHA256 != "" {
		if err := s.checkAnalysisRunArchivePin(ctx, selection.RunID, selection.ArchiveManifestSHA256, run); err != nil {
			return nil, "", err
		}
	}
	points := []analysis.MetricPoint{}
	exactPrometheusWindow := false
	appendPoint := func(p analysis.MetricPoint) error {
		if p.Provider != nil && p.Provider.Name == monitorprovider.ProviderPrometheus && p.Provider.Mode == "query_window" {
			exactPrometheusWindow = true
			return nil
		}
		if p.TimestampUTC.Before(q.From) || !p.TimestampUTC.Before(q.To) {
			return nil
		}
		if len(points) >= analysis.MaxSeriesPoints {
			return errors.New("selected raw evidence exceeds 10000 samples; narrow the time window")
		}
		points = append(points, p)
		return nil
	}
	if selection.SourceID != "" {
		store, ok := s.store.(storage.RunMonitorStore)
		if !ok {
			return nil, "", errors.New("monitor storage unavailable")
		}
		job, jobErr := store.GetRunMonitorJob(project, selection.RunID+":"+selection.SourceID)
		if jobErr == nil && job.Source.CanonicalProvider() {
			after := ""
			for n := 0; n < 100; n++ {
				page, err := loadCanonicalMonitorData(ctx, store, project, selection.RunID, selection.SourceID, "point", after, 999)
				if err != nil {
					return nil, "", err
				}
				for _, p := range page.Points {
					if p.MetricName == selection.Metric && matchesAnalysisDimensions(p, selection) {
						p.RelativeTimeMS = nil
						if err := appendPoint(p); err != nil {
							return nil, "", err
						}
					}
				}
				if !page.HasMore {
					if len(points) == 0 && exactPrometheusWindow {
						return nil, "", errors.New("exact-window Prometheus results cannot be rebucketed into intervals; select evaluation timeline evidence")
					}
					if q.providerSeries != nil && len(points) > 0 {
						q.providerSeries[analysisSelectionKey(selection)] = points[0]
					}
					if q.sampleExclusions != nil {
						q.sampleExclusions[analysisSelectionKey(selection)] = analysis.RawSampleExclusions(points)
					}
					result, err := analysis.BucketSeries(points, q.From, q.To, q.BucketSeconds, selection.Aggregation)
					return result, selection.RunID, err
				}
				after = page.AfterKey
			}
			return nil, "", errors.New("monitor scan exceeds canonical budget")
		}
		afterJob, afterSequence := "", int64(-1)
		for page := 0; ; page++ {
			if err := ctx.Err(); err != nil {
				return nil, "", errors.New("analysis query deadline exceeded")
			}
			if page >= 100 {
				return nil, "", errors.New("monitor scan exceeds 10000 batches; use the archived monitor evidence")
			}
			receipts, err := store.ListMonitorBatchReceipts(project, selection.RunID, afterJob, afterSequence, 100)
			if err != nil {
				return nil, "", errors.New("monitor evidence unavailable")
			}
			if len(receipts) == 0 {
				break
			}
			for _, receipt := range receipts {
				evidence, err := readMonitorEvidence(ctx, project, selection.RunID, receipt)
				if err != nil {
					return nil, "", errors.New("monitor evidence unavailable or corrupt")
				}
				for _, p := range evidence.Points {
					if p.Source == selection.SourceID && p.MetricName == selection.Metric && matchesAnalysisDimensions(p, selection) {
						p.ReceivedAt = receipt.ReceivedAt
						p.Quality = monitorPointQuality(p, receipt.ReceivedAt)
						p.RelativeTimeMS = nil
						if err := appendPoint(p); err != nil {
							return nil, "", err
						}
					}
				}
				afterJob, afterSequence = receipt.JobID, receipt.Sequence
			}
		}
	} else {
		if isAnalysisByteMetric(selection.Metric) {
			return s.loadRunByteAnalysisSelection(ctx, project, selection, q)
		}
		if selection.Metric != "transaction.duration" || selection.Transaction == "" {
			return nil, "", errors.New("select a monitor source, a byte metric, or a named transaction.duration measurement")
		}
		record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, selection.RunID)
		if !ok {
			return nil, "", errors.New("transaction analysis requires a completed run archive")
		}
		err := forEachArchiveTransactionContext(ctx, record, func(tx *TransactionEvent) error {
			if tx.ActionName != selection.Transaction || !tx.Success || protocol.DeviceRowNotTimed(tx.PropertyDimensions) || selection.Protocol != "" && selection.Protocol != tx.DependencyType || selection.Group != "" && selection.Group != tx.Group {
				return nil
			}
			value := tx.DurationMs
			point := analysis.MetricPoint{SchemaVersion: analysis.SchemaVersion, ProjectID: project, RunID: selection.RunID, Source: "transaction:" + sha256String(selection.Transaction), TimestampUTC: tx.Timestamp.UTC(), MetricName: selection.Metric, Kind: analysis.KindObservation, Value: &value, Unit: "ms", Quality: analysis.QualityValid, Dimensions: map[string]string{"protocol": analysisDimensionIdentity(tx.DependencyType), "group": analysisDimensionIdentity(tx.Group), "population": archiveEventPopulation(*tx)}}
			// Apply the same exact selectors as monitor evidence. In particular,
			// an archive without host/service evidence cannot satisfy a requested
			// host/service, and a population filter must not change cohorts.
			if !matchesAnalysisDimensions(point, selection) {
				return nil
			}
			return appendPoint(point)
		})
		if err != nil {
			return nil, "", errors.New("transaction evidence unavailable or exceeds bounded query limits")
		}
	}
	if q.sampleExclusions != nil {
		q.sampleExclusions[analysisSelectionKey(selection)] = analysis.RawSampleExclusions(points)
	}
	points, err = analysis.BucketSeries(points, q.From, q.To, q.BucketSeconds, selection.Aggregation)
	return points, selection.RunID, err
}

func matchesAnalysisDimensions(p analysis.MetricPoint, selection AnalysisSeriesSelection) bool {
	if selection.Host != "" && p.Host != selection.Host || selection.Service != "" && p.Service != selection.Service {
		return false
	}
	for k, v := range selection.Dimensions {
		if actual, ok := p.Dimensions[k]; !ok || actual != v {
			return false
		}
	}
	return true
}

func analysisDimensionIdentity(value string) string {
	if len(value) <= 128 {
		return value
	}
	return "sha256:" + sha256String(value)
}

// Staging includes an aggregate disk bound; per-file limits alone would permit
// a large partition set to consume all controller disk before native admission.
type analysisStagingWriter struct {
	out        io.Writer
	dir        string
	remaining  *int64
	untilCheck int64
}

func (w *analysisStagingWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > *w.remaining {
		return 0, errors.New("analysis staging quota exceeded")
	}
	if w.untilCheck <= 0 {
		free, err := diskspace.AvailablePath(w.dir)
		if err != nil || free < 512<<20 {
			return 0, errors.New("analysis cancelled to preserve disk headroom")
		}
		w.untilCheck = 8 << 20
	}
	n, err := w.out.Write(p)
	*w.remaining -= int64(n)
	w.untilCheck -= int64(n)
	return n, err
}

// errAnalyticalAdmissionUnavailable: the single native-analysis slot is held
// by another job; the read may be retried.
var errAnalyticalAdmissionUnavailable = errors.New("analytical admission unavailable")

// analyticalAdmissionError is any other admission refusal (a build without
// native analysis, resource limits, an invalid resource configuration):
// retrying does not help. Its text is fixed, since the cause can name server
// paths and configuration; the cause is logged.
type analyticalAdmissionError struct{ cause error }

func (e *analyticalAdmissionError) Error() string { return "analytical admission unavailable" }
func (e *analyticalAdmissionError) Unwrap() error { return e.cause }

func queryAnalysisDataset(ctx context.Context, in *storage.AnalysisImport, query analytics.SeriesQuery) ([]analysis.MetricPoint, error) {
	if !analysisQueryContextLive(ctx) {
		return nil, errors.New("analysis deadline or cancellation reached")
	}
	var queryErr error
	query, queryErr = bindImportedNativeSeriesQuery(in, query)
	if queryErr != nil {
		return nil, queryErr
	}
	var pipeline *analytics.NativePipeline
	var dir string
	var selected []analysisDatasetQueryPart
	var total int64
	if shared, _ := ctx.Value(analysisComparisonPipelineKey{}).(*analysisComparisonPipeline); shared != nil {
		identity, err := analysisNativeQueryIdentity(in, query)
		if err != nil {
			return nil, err
		}
		plan, exists := shared.plans[identity]
		if !exists || shared.pipeline == nil || len(shared.plans) > 2 || plan.dataset == nil || plan.dataset.ProjectID != in.ProjectID || plan.dataset.Revision != in.Revision {
			return nil, errors.New("dataset query is outside reserved comparison")
		}
		in, selected, total, pipeline = plan.dataset, plan.parts, plan.bytes, shared.pipeline
		if len(selected) == 0 {
			if err := recordAnalysisArtifactSelection(ctx, in, selected, total); err != nil {
				return nil, err
			}
			return []analysis.MetricPoint{}, nil
		}
		dir, err = pipeline.CreateStagingDirectory(shared.root)
		if err != nil {
			return nil, errors.New("comparison staging ownership unavailable")
		}
		// The enclosing comparison owns this directory, all entered IO, both
		// sequential children and final cleanup. No per-side Release is permitted.
	} else {
		var err error
		in, err = snapshotAnalysisQueryDataset(in)
		if err != nil {
			return nil, err
		}
		ctx, pipeline, dir, err = beginNativeAnalysisPipeline(ctx, 12, 12)
		if errors.Is(err, analytics.ErrBusy) {
			return nil, errAnalyticalAdmissionUnavailable
		}
		if err != nil {
			slog.Warn("native analysis admission refused", "dataset_id", in.ID, "error", err)
			return nil, &analyticalAdmissionError{cause: err}
		}
		defer closeNativeAnalysisPipeline(pipeline, dir)
		selected, total, err = selectAnalysisDatasetParts(ctx, in, query)
		if err != nil {
			return nil, err
		}
		if len(selected) == 0 {
			if err := recordAnalysisArtifactSelection(ctx, in, selected, total); err != nil {
				return nil, err
			}
			return []analysis.MetricPoint{}, nil
		}
		if err = pipeline.AdmitGeometry(filepath.Dir(dir), total, 12, total); err != nil {
			return nil, errors.New("analytical geometry admission unavailable")
		}
	}
	files := []string{}
	remaining := total
	for _, part := range selected {
		ioLease, err := pipeline.AcquireIO()
		if err != nil {
			return nil, err
		}
		file := filepath.Join(dir, fmt.Sprintf("part-%d.parquet", part.index))
		out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			ioLease.Joined()
			return nil, errors.New("cannot stage dataset")
		}
		ioLease.TrackOwner(out)
		before := remaining
		digest, readErr := analysisObjectRead(ctx, part.key, &analysisStagingWriter{out: out, dir: dir, remaining: &remaining}, part.size)
		syncErr, closeErr := out.Sync(), ioLease.CloseOwner(out)
		ioLease.Joined()
		if errors.Join(readErr, syncErr, closeErr) != nil || before-remaining != part.size || in.NormalizedSHA256[part.key] == "" || digest != in.NormalizedSHA256[part.key] {
			return nil, errors.New("dataset artifact unavailable, corrupt, or exceeds staging quota")
		}
		files = append(files, file)
	}
	engine, err := analytics.NewForNativePipeline(ctx, dir)
	if err != nil {
		return nil, err
	}
	points, err := engine.Series(ctx, files, query)
	if err != nil {
		return nil, errors.New("analytical query failed: verify measurement semantics, time bounds, and resource limits")
	}
	if err := recordAnalysisArtifactSelection(ctx, in, selected, total); err != nil {
		return nil, err
	}
	return points, nil
}

// errAnalysisDatasetChanged refuses a pinned dataset selection whose dataset
// no longer holds the artifacts it was saved against.
var errAnalysisDatasetChanged = errors.New("dataset changed since the selection was saved")

// analysisDatasetArtifactSHA256 identifies a committed dataset's normalized
// artifacts (name and digest of each), which a mapping change or a new
// commit replaces; association with a run does not change it.
func analysisDatasetArtifactSHA256(in *storage.AnalysisImport) string {
	names := append([]string(nil), in.Normalized...)
	sort.Strings(names)
	hash := sha256.New()
	for _, name := range names {
		fmt.Fprintf(hash, "%s\x00%s\x00", name, in.NormalizedSHA256[name])
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// reportAnalysisArtifactDigest sets a committed dataset's artifact digest on
// a response, so every read of it names the artifacts a selection may pin.
func reportAnalysisArtifactDigest(in *storage.AnalysisImport) {
	if in != nil && in.State == "ready" {
		in.ArtifactSHA256 = analysisDatasetArtifactSHA256(in)
	}
}

// checkAnalysisDatasetPin refuses a dataset whose artifacts are not the ones
// a saved selection pinned; an unpinned selection reads the current ones.
func checkAnalysisDatasetPin(pinned string, in *storage.AnalysisImport) error {
	if pinned == "" {
		return nil
	}
	if current := analysisDatasetArtifactSHA256(in); current != pinned {
		return fmt.Errorf("stale: %w: it was saved against artifacts %s, and the dataset now holds %s; save the selection again to read the current artifacts", errAnalysisDatasetChanged, shortDigest(pinned), shortDigest(current))
	}
	return nil
}

func (s *Server) checkAnalysisRunArchivePin(ctx context.Context, runID, pinned string, run *storage.TestRecord) error {
	if pinned == "" {
		return nil
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, runID)
	if !ok || record == nil {
		return errors.New("missing_input: completed run archive not found")
	}
	if record.ManifestSHA256 == "" || !strings.EqualFold(record.ManifestSHA256, pinned) {
		return fmt.Errorf("stale: %w: run archive changed since the selection was saved (expected %s, got %s)", errAnalysisDatasetChanged, shortDigest(pinned), shortDigest(record.ManifestSHA256))
	}
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil || (run != nil && !runArchiveManifestMatchesStoredTest(manifest, run, s.store)) {
		return fmt.Errorf("stale: %w: run archive manifest changed or is unreadable", errAnalysisDatasetChanged)
	}
	return nil
}

func (s *Server) buildComparisonSourcePin(ctx context.Context, project string, sel AnalysisSeriesSelection) (storage.SavedPanelSourcePin, bool) {
	pin := storage.SavedPanelSourcePin{
		SourceID: strings.TrimSpace(sel.SourceID),
		Protocol: strings.ToLower(strings.TrimSpace(sel.Protocol)),
	}
	if sel.DatasetID != "" {
		pin.DatasetID = sel.DatasetID
		pin.DatasetArtifactSHA256 = sel.DatasetArtifactSHA256
		if pin.DatasetArtifactSHA256 == "" {
			if imports, ok := s.store.(storage.AnalysisImportStore); ok {
				if in, err := imports.GetAnalysisImport(sel.DatasetID); err == nil && in != nil && in.ProjectID == project {
					pin.DatasetArtifactSHA256 = analysisDatasetArtifactSHA256(in)
				}
			}
		}
		return pin, len(pin.DatasetArtifactSHA256) == 64
	}
	if sel.RunID != "" {
		pin.RunID = sel.RunID
		pin.ManifestSHA256 = sel.ArchiveManifestSHA256
		if record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, sel.RunID); ok && record != nil {
			if pin.ManifestSHA256 == "" {
				pin.ManifestSHA256 = record.ManifestSHA256
			}
			if manifest, err := loadRunArchiveManifestFromRecord(record); err == nil {
				if pPins, err := browserPanelPolicyPinsFromManifest(manifest); err == nil && len(pPins) > 0 {
					pin.PolicyPins = pPins
				}
			}
		}
		return pin, len(pin.ManifestSHA256) == 64
	}
	return pin, false
}

func (s *Server) buildComparisonSavedPanelInputs(ctx context.Context, project string, q AnalysisComparisonRequest) *storage.SavedPanelInputs {
	current, okCurrent := s.buildComparisonSourcePin(ctx, project, q.Left)
	baseline, okBaseline := s.buildComparisonSourcePin(ctx, project, q.Right)
	if !okCurrent || !okBaseline {
		return nil
	}
	alignment := q.Alignment
	if alignment == "" {
		alignment = "utc"
	}
	coverage := q.CoveragePolicy
	if coverage == "" {
		coverage = "complete_bucket"
	}
	catalogVersion := q.CatalogVersion
	if catalogVersion == "" {
		catalogVersion = analysis.CatalogVersion
	}
	panelQuery := storage.AnalyticsQuery{
		QueryVersion:   5,
		CatalogVersion: catalogVersion,
		Alignment:      alignment,
		CoveragePolicy: coverage,
		Metric:         q.Left.Metric,
		Aggregation:    q.Left.Aggregation,
		BucketSeconds:  q.BucketSeconds,
		EndSeconds:     max(1, int(q.To.Sub(q.From).Seconds())),
	}
	if isAnalysisByteMetric(q.Left.Metric) {
		panelQuery.Population = analysis.PopulationByte
	}
	if proto := strings.ToLower(strings.TrimSpace(q.Left.Protocol)); proto != "" || q.Left.Transaction != "" {
		panelQuery.Filters = map[string]string{}
		if proto != "" {
			panelQuery.Filters["protocol"] = proto
		}
		if q.Left.Transaction != "" {
			panelQuery.Filters["action"] = q.Left.Transaction
		}
	}
	if current.RunID != "" && baseline.RunID != "" {
		panelQuery.ComparisonRunID = baseline.RunID
	}
	storage.NormalizeSavedPanelQueryDefaults(&panelQuery)
	return &storage.SavedPanelInputs{
		Version:        2,
		CatalogVersion: panelQuery.CatalogVersion,
		Alignment:      panelQuery.Alignment,
		CoveragePolicy: panelQuery.CoveragePolicy,
		Population:     panelQuery.Population,
		Metric:         panelQuery.Metric,
		Aggregation:    panelQuery.Aggregation,
		QuerySHA256:    storage.SavedPanelQueryDigest(panelQuery),
		PolicyPins:     current.PolicyPins,
		Drilldown: storage.SavedPanelDrilldownBounds{
			StartSeconds:  panelQuery.StartSeconds,
			EndSeconds:    panelQuery.EndSeconds,
			BucketSeconds: panelQuery.BucketSeconds,
			MaxSeries:     panelQuery.MaxSeries,
			MaxLagSeconds: q.MaxLagSeconds,
		},
		Current:  current,
		Baseline: &baseline,
	}
}

func shortDigest(digest string) string {
	return digest[:min(12, len(digest))]
}
