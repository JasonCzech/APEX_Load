package api

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Run-end reports (export track EX6.4). A project template whose definition
// sets auto.on_run_end renders server-only (§1.6, UTC) in each of its
// formats when the run's archive is first committed, and each file becomes a
// declared artifact of the run's archive: listed in the manifest's
// report_auto_outputs, downloadable from GET /api/v1/tests/{id}/archive/files/{name},
// and removed with the archive by retention or deletion. auto.confluence
// also publishes a page whose body follows the template's blocks.
//
// The archive-save transaction queues the work (storage.ReportAutoOutputStore);
// (*Server).retryReportAutoOutputs drains it from the archive finalization
// sweep, on the execution leader at slot 0 only, like the Confluence retry.
// Each row has three attempts; a failure is recorded on the row and shown by
// GET /api/v1/tests/{id}/report/auto-outputs. A template deleted (or no longer
// generating that output) before its row runs abandons the row. Nothing here
// changes the run's recorded outcome.

const (
	reportAutoOutputSweepLimit = 20
	// reportAutoOutputMaxBytes bounds one generated file (the report batch
	// response limit).
	reportAutoOutputMaxBytes = 64 << 20
	// reportAutoOutputAttemptTimeout bounds one row's render or publish.
	reportAutoOutputAttemptTimeout = 5 * time.Minute
	reportAutoOutputRecordType     = "report_auto_output"
	reportAutoOutputArtifactPrefix = "report-"
)

// reportAutoOutputRetryDelay is how long a failed row waits before its next
// attempt (a variable so tests can retry at once).
var reportAutoOutputRetryDelay = time.Minute

// RunArchiveReportAutoOutput is a run-end report stored in the run archive.
type RunArchiveReportAutoOutput struct {
	Name           string    `json:"name"`
	DefinitionID   string    `json:"definition_id"`
	DefinitionName string    `json:"definition_name,omitempty"`
	Format         string    `json:"format"`
	SHA256         string    `json:"sha256,omitempty"`
	GeneratedAt    time.Time `json:"generated_at"`
}

func reportAutoOutputArtifactDescriptor(output RunArchiveReportAutoOutput) RunArchiveArtifact {
	return RunArchiveArtifact{Name: output.Name, Kind: "report", Format: output.Format, RecordType: reportAutoOutputRecordType}
}

// reportAutoOutputArtifactName is the archive file of a template's report in
// a format. Template ids are server-assigned UUIDs; anything else is refused
// by the archive name rules.
func reportAutoOutputArtifactName(definitionID, format string) string {
	return reportAutoOutputArtifactPrefix + definitionID + "." + format
}

// reportAutoOutputRenderer writes a resolved report in one format.
type reportAutoOutputRenderer func(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) ([]byte, error)

var (
	reportAutoOutputRenderersMu sync.RWMutex
	reportAutoOutputRenderers   = map[string]reportAutoOutputRenderer{
		"html": renderRunArchiveHTMLReportForProfile,
		"pdf":  renderReportAutoOutputPDF,
		"docx": renderReportAutoOutputDOCX,
		"pptx": renderReportAutoOutputPPTX,
	}
)

// registerReportAutoOutputRenderer adds a run-end format; validation of
// auto.formats accepts exactly the registered ones.
func registerReportAutoOutputRenderer(format string, renderer reportAutoOutputRenderer) {
	reportAutoOutputRenderersMu.Lock()
	defer reportAutoOutputRenderersMu.Unlock()
	reportAutoOutputRenderers[format] = renderer
}

func lookupReportAutoOutputRenderer(format string) (reportAutoOutputRenderer, bool) {
	reportAutoOutputRenderersMu.RLock()
	defer reportAutoOutputRenderersMu.RUnlock()
	renderer, ok := reportAutoOutputRenderers[format]
	return renderer, ok
}

// reportAutoFormatSupported reports whether a run-end report can be written
// in format.
func reportAutoFormatSupported(format string) bool {
	_, ok := lookupReportAutoOutputRenderer(format)
	return ok
}

// reportAutoFormatNames lists the supported formats, sorted.
func reportAutoFormatNames() []string {
	reportAutoOutputRenderersMu.RLock()
	defer reportAutoOutputRenderersMu.RUnlock()
	names := make([]string, 0, len(reportAutoOutputRenderers))
	for name := range reportAutoOutputRenderers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func renderReportAutoOutputPDF(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) ([]byte, error) {
	if rendered, err := reportPDFChromiumRenderer(report, profile, annotations, manifest); err == nil {
		return rendered, nil
	}
	var body bytes.Buffer
	if err := writeRunArchiveReportPDFForProfile(report, &body, profile, annotations, manifest); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

func renderReportAutoOutputDOCX(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) ([]byte, error) {
	var body bytes.Buffer
	if err := writeRunArchiveReportDOCXForProfile(report, &body, profile, annotations, manifest); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

// renderReportAutoOutputPPTX writes the deck the GET report route serves for
// format=pptx, under the same 64 MiB cap.
func renderReportAutoOutputPPTX(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) ([]byte, error) {
	document := &composeLimitWriter{limit: reportAutoOutputMaxBytes}
	if err := writeReportPPTX(report, document, profile, annotations, manifest); err != nil {
		return nil, err
	}
	return document.buf.Bytes(), nil
}

// renderReportAutoOutput renders a template for a run server-only, as the
// GET archive report route does with definition=<id>: no snapshots, the
// definition's population, times in UTC. A variable so tests can stand in
// for the renderers.
var renderReportAutoOutput = func(ctx context.Context, s *Server, testID string, def ReportDefinition, format string) ([]byte, error) {
	return s.renderReportDefinitionServerOnly(ctx, testID, def, format)
}

func (s *Server) renderReportDefinitionServerOnly(ctx context.Context, testID string, def ReportDefinition, format string) ([]byte, error) {
	renderer, ok := lookupReportAutoOutputRenderer(format)
	if !ok {
		return nil, fmt.Errorf("format %q is not supported", format)
	}
	profile, err := reportProfileForDefinition(def)
	if err != nil {
		return nil, err
	}
	document := format == "pdf" || format == "docx" || format == "pptx"
	if document && !runArchiveReportProfileSupportsFormat(profile, reportDocumentFormat(format)) {
		return nil, fmt.Errorf("report profile %q does not support %s export", profile.ID, format)
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok || record == nil {
		return nil, errors.New("the run archive is unavailable")
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return nil, fmt.Errorf("materialize run archive: %w", err)
	}
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		lease.Release()
		return nil, fmt.Errorf("build archived report: %w", err)
	}
	if def.BaseProfile == "audit" {
		report.Integrity = verifyRunArchiveIntegrity(record, report.Manifest)
	}
	lease.Release()
	report.SelectedPopulation = def.populationFor(report)
	// Server-only renders state UTC (EX5.4).
	report.TimeLocation = time.UTC
	// Document formats read the definition's server-rendered cards from the
	// archive series, as the GET report route does.
	if document {
		s.attachReportServerSeries(ctx, record, report, profile)
	}
	s.enrichArchiveReportForResolvedProfile(ctx, report, profile)
	annotations, err := resolveReportAnnotations(s.store, report, testID, profile.ID)
	if err != nil {
		return nil, fmt.Errorf("load report commentary: %w", err)
	}
	if format == "pptx" {
		// A deck rasterizes charts: share the controller's compose slots
		// with the compose and deck routes, waiting rather than failing.
		select {
		case reportComposeSlots <- struct{}{}:
			defer func() { <-reportComposeSlots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	data, err := renderer(report, profile, annotations, s.reportTestManifest(testID))
	if err != nil {
		return nil, err
	}
	if len(data) > reportAutoOutputMaxBytes {
		return nil, fmt.Errorf("the %s report is %d bytes; the limit is %d", format, len(data), reportAutoOutputMaxBytes)
	}
	return data, nil
}

// stagedReportAutoOutput is a rendered file waiting for the archive refresh
// that publishes it.
type stagedReportAutoOutput struct {
	output RunArchiveReportAutoOutput
	data   []byte
}

// reportAutoOutputStaging holds, per runner and run, the files the worker
// rendered for the archive refresh it is running; the refresh's adjunct step
// (writeStagedReportAutoOutputs) writes them into the new archive version.
var reportAutoOutputStaging = struct {
	sync.Mutex
	byRunner map[*TestRunner]map[string][]stagedReportAutoOutput
}{byRunner: map[*TestRunner]map[string][]stagedReportAutoOutput{}}

func (tr *TestRunner) stageReportAutoOutputs(testID string, files []stagedReportAutoOutput) {
	reportAutoOutputStaging.Lock()
	defer reportAutoOutputStaging.Unlock()
	runs := reportAutoOutputStaging.byRunner[tr]
	if runs == nil {
		runs = map[string][]stagedReportAutoOutput{}
		reportAutoOutputStaging.byRunner[tr] = runs
	}
	runs[testID] = files
}

func (tr *TestRunner) clearStagedReportAutoOutputs(testID string) {
	reportAutoOutputStaging.Lock()
	defer reportAutoOutputStaging.Unlock()
	if runs := reportAutoOutputStaging.byRunner[tr]; runs != nil {
		delete(runs, testID)
		if len(runs) == 0 {
			delete(reportAutoOutputStaging.byRunner, tr)
		}
	}
}

func (tr *TestRunner) stagedReportAutoOutputs(testID string) []stagedReportAutoOutput {
	reportAutoOutputStaging.Lock()
	defer reportAutoOutputStaging.Unlock()
	return append([]stagedReportAutoOutput(nil), reportAutoOutputStaging.byRunner[tr][testID]...)
}

// writeStagedReportAutoOutputs is the archive adjunct step: it writes the
// run's staged run-end reports into the archive version being built and
// declares them in the manifest (replacing an entry of the same name).
func (tr *TestRunner) writeStagedReportAutoOutputs(testID, root string, manifest *RunArchiveManifest, budget *archiveOutputBudget) error {
	for _, staged := range tr.stagedReportAutoOutputs(testID) {
		output := staged.output
		name, err := normalizeArchiveArtifactName(output.Name)
		if err != nil || strings.Contains(name, "/") {
			return fmt.Errorf("run-end report %q has an invalid archive name", output.Name)
		}
		if err := writeArchiveArtifactDurableWithBudget(root, name, staged.data, 0o644, budget); err != nil {
			return fmt.Errorf("write run-end report %s: %w", name, err)
		}
		output.Name = name
		output.SHA256 = sha256BytesHex(staged.data)
		replaced := false
		for i := range manifest.ReportAutoOutputs {
			if manifest.ReportAutoOutputs[i].Name == name {
				manifest.ReportAutoOutputs[i] = output
				replaced = true
			}
		}
		if !replaced {
			manifest.ReportAutoOutputs = append(manifest.ReportAutoOutputs, output)
		}
		if err := updateRunArchiveSingleArtifactIntegrity(root, manifest, reportAutoOutputArtifactDescriptor(output)); err != nil {
			return err
		}
	}
	return nil
}

// reportAutoOutputTemplate loads a row's template; a reason is returned when
// the row can never run (the template is gone, belongs elsewhere, or no
// longer generates this output at run end).
func (s *Server) reportAutoOutputTemplate(item storage.ReportAutoOutput, projectID string) (ReportDefinition, string, error) {
	store, ok := s.reportTemplateStore()
	if !ok {
		return ReportDefinition{}, "", errors.New("report template storage is unavailable")
	}
	row, err := store.GetReportDefinition(item.DefinitionID)
	if errors.Is(err, storage.ErrReportDefinitionNotFound) || err == nil && normalizeProjectID(row.ProjectID) != normalizeProjectID(projectID) {
		return ReportDefinition{}, "the report template was deleted before the report was generated", nil
	}
	if err != nil {
		return ReportDefinition{}, "", err
	}
	template, err := reportTemplateFromStored(row)
	if err != nil {
		return ReportDefinition{}, "the report template can no longer be read", nil
	}
	def := template.Definition
	auto := def.Auto
	if auto == nil || !auto.OnRunEnd {
		return ReportDefinition{}, "the report template no longer generates reports at run end", nil
	}
	if item.Format == storage.ReportAutoOutputFormatConfluence {
		if !auto.Confluence {
			return ReportDefinition{}, "the report template no longer publishes to Confluence", nil
		}
		return def, "", nil
	}
	for _, format := range auto.Formats {
		if strings.EqualFold(strings.TrimSpace(format), item.Format) {
			return def, "", nil
		}
	}
	return ReportDefinition{}, fmt.Sprintf("the report template no longer generates %s at run end", item.Format), nil
}

// retryReportAutoOutputs drains the run-end report queue. It runs on the
// execution leader at slot 0 only (the sweep gates it as it gates the
// Confluence retry; the check here keeps a direct call honest too).
func (s *Server) retryReportAutoOutputs(ctx context.Context) error {
	if s == nil || s.runner == nil || !s.isExecutionLeader() || s.runner.runnerExecutionSlot() != 0 {
		return nil
	}
	store, ok := s.store.(storage.ReportAutoOutputStore)
	if !ok {
		return nil
	}
	items, err := store.ListPendingReportAutoOutputs(reportAutoOutputSweepLimit, reportAutoOutputRetryDelay)
	if err != nil {
		return err
	}
	order := []string{}
	byRun := map[string][]storage.ReportAutoOutput{}
	for _, item := range items {
		if _, seen := byRun[item.TestID]; !seen {
			order = append(order, item.TestID)
		}
		byRun[item.TestID] = append(byRun[item.TestID], item)
	}
	failures := []error{}
	for _, testID := range order {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		if err := s.processReportAutoOutputsForRun(ctx, store, testID, byRun[testID]); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", testID, err))
		}
	}
	return errors.Join(failures...)
}

// processReportAutoOutputsForRun runs one run's pending rows: Confluence
// pages publish directly; files render, then one archive refresh publishes
// them all as a new archive version.
func (s *Server) processReportAutoOutputsForRun(ctx context.Context, store storage.ReportAutoOutputStore, testID string, items []storage.ReportAutoOutput) error {
	test, err := s.store.GetTest(testID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && test == nil {
		return nil // the rows go with the run
	}
	if err != nil {
		return err
	}
	published := s.publishedReportAutoOutputs(ctx, testID)
	type rendered struct {
		item storage.ReportAutoOutput
		file stagedReportAutoOutput
	}
	var files []rendered
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		def, reason, err := s.reportAutoOutputTemplate(item, test.ProjectID)
		if err != nil {
			return err
		}
		if reason != "" {
			if err := store.GiveUpReportAutoOutput(item.TestID, item.DefinitionID, item.Format, storage.ReportAutoOutputAbandoned, reason); err != nil {
				return err
			}
			continue
		}
		name := reportAutoOutputArtifactName(item.DefinitionID, item.Format)
		if item.Format != storage.ReportAutoOutputFormatConfluence {
			// A commit that landed before its row was marked (a crash) is
			// already published.
			if _, done := published[name]; done {
				if err := store.FinishReportAutoOutput(item.TestID, item.DefinitionID, item.Format, storage.ReportAutoOutputComplete, name, ""); err != nil {
					return err
				}
				continue
			}
			if !reportAutoFormatSupported(item.Format) {
				if err := store.GiveUpReportAutoOutput(item.TestID, item.DefinitionID, item.Format, storage.ReportAutoOutputFailed, fmt.Sprintf("format %q is not supported; supported formats are %s", item.Format, strings.Join(reportAutoFormatNames(), ", "))); err != nil {
					return err
				}
				continue
			}
		}
		claim, claimed, err := store.ClaimReportAutoOutput(item.TestID, item.DefinitionID, item.Format, reportAutoOutputRetryDelay)
		if err != nil {
			return err
		}
		if !claimed || claim == nil {
			continue
		}
		attemptCtx, cancel := context.WithTimeout(ctx, reportAutoOutputAttemptTimeout)
		if item.Format == storage.ReportAutoOutputFormatConfluence {
			links, publishErr := s.publishReportAutoConfluence(attemptCtx, testID, test.ProjectID, def)
			cancel()
			if publishErr != nil {
				slog.Warn("run-end report: Confluence publish failed", "test_id", testID, "definition_id", item.DefinitionID, "attempt", claim.Attempts, "error", publishErr)
				if err := store.FinishReportAutoOutput(item.TestID, item.DefinitionID, item.Format, storage.ReportAutoOutputFailed, "", publishErr.Error()); err != nil {
					return err
				}
				continue
			}
			if err := store.FinishReportAutoOutput(item.TestID, item.DefinitionID, item.Format, storage.ReportAutoOutputComplete, strings.Join(links, " "), ""); err != nil {
				return err
			}
			continue
		}
		data, renderErr := renderReportAutoOutput(attemptCtx, s, testID, def, item.Format)
		cancel()
		if renderErr != nil {
			slog.Warn("run-end report: render failed", "test_id", testID, "definition_id", item.DefinitionID, "format", item.Format, "attempt", claim.Attempts, "error", renderErr)
			if err := store.FinishReportAutoOutput(item.TestID, item.DefinitionID, item.Format, storage.ReportAutoOutputFailed, "", "render failed: "+renderErr.Error()); err != nil {
				return err
			}
			continue
		}
		files = append(files, rendered{item: item, file: stagedReportAutoOutput{
			output: RunArchiveReportAutoOutput{Name: name, DefinitionID: item.DefinitionID, DefinitionName: def.Name, Format: item.Format, GeneratedAt: time.Now().UTC()},
			data:   data,
		}})
	}
	if len(files) == 0 {
		return nil
	}
	staged := make([]stagedReportAutoOutput, 0, len(files))
	for _, file := range files {
		staged = append(staged, file.file)
	}
	publishErr := s.publishStagedReportAutoOutputs(ctx, testID, staged)
	now := s.publishedReportAutoOutputs(ctx, testID)
	for _, file := range files {
		item := file.item
		if sum, ok := now[file.file.output.Name]; ok && sum == sha256BytesHex(file.file.data) {
			if err := store.FinishReportAutoOutput(item.TestID, item.DefinitionID, item.Format, storage.ReportAutoOutputComplete, file.file.output.Name, ""); err != nil {
				return err
			}
			continue
		}
		message := "the run archive was not updated with the report"
		if publishErr != nil {
			message = "store in the run archive: " + publishErr.Error()
		}
		if err := store.FinishReportAutoOutput(item.TestID, item.DefinitionID, item.Format, storage.ReportAutoOutputFailed, "", message); err != nil {
			return err
		}
	}
	return nil
}

// publishStagedReportAutoOutputs publishes the rendered files as a new
// version of the run's archive through the durable archive refresh, which
// copies the catalogued archive, adds the files (writeStagedReportAutoOutputs)
// and commits the version under the archive's own fences.
func (s *Server) publishStagedReportAutoOutputs(ctx context.Context, testID string, files []stagedReportAutoOutput) error {
	outbox := s.runner.archiveRefreshOutbox()
	if outbox == nil {
		return errors.New("archive refresh is unavailable with the configured store")
	}
	s.runner.stageReportAutoOutputs(testID, files)
	defer s.runner.clearStagedReportAutoOutputs(testID)
	job, err := outbox.BumpArchiveRefreshJob(testID)
	if err != nil {
		return fmt.Errorf("queue archive refresh: %w", err)
	}
	attemptCtx, cancel := context.WithTimeout(ctx, archiveFinalizationAttemptTimeout)
	defer cancel()
	return s.runner.processArchiveRefreshJob(attemptCtx, job)
}

// publishedReportAutoOutputs maps the run-end reports the catalogued archive
// declares to their SHA-256.
func (s *Server) publishedReportAutoOutputs(ctx context.Context, testID string) map[string]string {
	out := map[string]string{}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok || record == nil {
		return out
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return out
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return out
	}
	for _, output := range manifest.ReportAutoOutputs {
		out[output.Name] = output.SHA256
	}
	return out
}

// publishReportAutoConfluence publishes the template's report to every
// enabled Confluence connection of the run's project, under a title naming
// the template, with a body built from the template's rendered blocks.
func (s *Server) publishReportAutoConfluence(ctx context.Context, testID, projectID string, def ReportDefinition) ([]string, error) {
	store, ok := s.store.(storage.ConfluenceStore)
	if !ok {
		return nil, errors.New("Confluence storage is unavailable")
	}
	connections, err := store.ListConfluenceConnections(projectID)
	if err != nil {
		return nil, fmt.Errorf("list Confluence connections: %w", err)
	}
	enabled := connections[:0:0]
	for _, c := range connections {
		if c != nil && c.Enabled {
			enabled = append(enabled, c)
		}
	}
	if len(enabled) == 0 {
		return nil, errors.New("the project has no enabled Confluence connection")
	}
	rendered, err := renderReportAutoOutput(ctx, s, testID, def, "html")
	if err != nil {
		return nil, fmt.Errorf("render the report: %w", err)
	}
	blocks, err := confluenceStorageFromReportHTML(rendered)
	if err != nil {
		return nil, err
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok {
		return nil, errors.New("the run archive is unavailable")
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return nil, fmt.Errorf("materialize run archive: %w", err)
	}
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	lease.Release()
	if err != nil {
		return nil, fmt.Errorf("build archived report: %w", err)
	}
	// The link is optional on a template page: without a public URL the page
	// is still published.
	link, _ := confluenceReportURL(nil, testID)
	title := confluenceTemplatePageTitle(report, testID, def.Name)
	body := confluencePageBody(report, link, blocks)
	var links []string
	var failures []error
	for _, c := range enabled {
		client, err := s.confluenceHTTPClient(c)
		if err == nil {
			var token string
			if token, err = s.confluenceToken(ctx, c); err == nil {
				var pageURL string
				if _, pageURL, err = publishConfluencePageContent(ctx, client, c, token, "", title, body); err == nil {
					links = append(links, pageURL)
					continue
				}
			}
		}
		failures = append(failures, fmt.Errorf("%s: %w", c.Name, err))
	}
	if len(failures) > 0 {
		return links, errors.Join(failures...)
	}
	return links, nil
}

// ReportAutoOutputView is one run-end report of a run.
type ReportAutoOutputView struct {
	storage.ReportAutoOutput
	DefinitionName string `json:"definition_name,omitempty"`
	MaxAttempts    int    `json:"max_attempts"`
	// Final says the row will not run again (complete, abandoned, or failed
	// with no attempt left).
	Final bool `json:"final"`
	// DownloadURL is the archive file of a complete file report.
	DownloadURL string `json:"download_url,omitempty"`
}

// ReportAutoOutputsResponse lists a run's run-end reports.
type ReportAutoOutputsResponse struct {
	Outputs []ReportAutoOutputView `json:"outputs"`
}

// handleListReportAutoOutputs lists the run-end reports queued for a run,
// with their state, attempts and last error.
//
// OpenAPI-Responses: 404, 500
func (s *Server) handleListReportAutoOutputs(w http.ResponseWriter, r *http.Request) {
	test, err := s.store.GetTest(r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) || err == nil && test == nil {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load test")
		return
	}
	response := ReportAutoOutputsResponse{Outputs: []ReportAutoOutputView{}}
	store, ok := s.store.(storage.ReportAutoOutputStore)
	if !ok {
		writeJSON(w, http.StatusOK, response)
		return
	}
	rows, err := store.ListReportAutoOutputs(test.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list run-end reports: "+err.Error())
		return
	}
	names := map[string]string{}
	if templates, ok := s.reportTemplateStore(); ok {
		for _, row := range rows {
			if _, done := names[row.DefinitionID]; done {
				continue
			}
			names[row.DefinitionID] = ""
			if def, err := templates.GetReportDefinition(row.DefinitionID); err == nil && normalizeProjectID(def.ProjectID) == normalizeProjectID(test.ProjectID) {
				names[row.DefinitionID] = def.Name
			}
		}
	}
	for _, row := range rows {
		view := ReportAutoOutputView{ReportAutoOutput: row, DefinitionName: names[row.DefinitionID], MaxAttempts: storage.ReportAutoOutputMaxAttempts}
		view.Final = row.Status == storage.ReportAutoOutputComplete || row.Status == storage.ReportAutoOutputAbandoned ||
			(row.Status == storage.ReportAutoOutputFailed && row.Attempts >= storage.ReportAutoOutputMaxAttempts)
		if row.Status == storage.ReportAutoOutputComplete && row.Format != storage.ReportAutoOutputFormatConfluence && row.Artifact != "" {
			view.DownloadURL = "/api/v1/tests/" + url.PathEscape(test.ID) + "/archive/files/" + url.PathEscape(row.Artifact)
		}
		response.Outputs = append(response.Outputs, view)
	}
	writeJSON(w, http.StatusOK, response)
}
