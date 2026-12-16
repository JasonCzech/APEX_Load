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
// (*Server).retryReportAutoOutputs drains it on its own worker beside the
// archive finalization sweep (one drain at a time, so a render never delays
// a finalization retry), on the execution leader at slot 0 only, like the
// Confluence retry. Each row has three attempts; a failure is recorded on the
// row and shown by GET /api/v1/tests/{id}/report/auto-outputs. A template
// deleted (or no longer generating that output) before its row runs, a run
// whose archive retention removed, and a template page with no
// auto-publishing Confluence connection abandon the row. Nothing here changes
// the run's recorded outcome.

const (
	reportAutoOutputSweepLimit = 20
	// reportAutoOutputRunsPerDrain bounds the runs one drain works through.
	reportAutoOutputRunsPerDrain = 16
	// reportAutoOutputMaxBytes bounds one generated file (the report batch
	// response limit); each file is stored under an allowance of its own
	// size, apart from the archive adjunct allowance. It is also the most
	// rendered bytes held for one archive refresh.
	reportAutoOutputMaxBytes = 64 << 20
	// reportAutoOutputMaxFilesPerRun bounds the run-end report files one
	// run's archive keeps (templates × formats), far below the archive's
	// materialized artifact limit; a new file past it fails with that reason.
	reportAutoOutputMaxFilesPerRun = 32
	// reportAutoOutputMaxLinkBytes is the row's artifact field (the
	// storage limit), which holds a Confluence row's page links.
	reportAutoOutputMaxLinkBytes = 4 << 10
	// reportAutoOutputAttemptTimeout bounds one row's render or publish.
	reportAutoOutputAttemptTimeout = 5 * time.Minute
	reportAutoOutputRecordType     = "report_auto_output"
	reportAutoOutputArtifactPrefix = "report-"
)

// reportAutoOutputRetryDelay is how long a failed row waits before its next
// attempt (a variable so tests can retry at once). It is also the shortest
// wait of a run passed over after an error.
var reportAutoOutputRetryDelay = time.Minute

// reportAutoOutputMaxDeferAge bounds how long a run whose reports cannot be
// processed at all (its archive manifest cannot be read, say) is retried:
// once its rows were queued this long ago, the next deferral fails them with
// the reason (a variable so tests can end a run at once).
var reportAutoOutputMaxDeferAge = 24 * time.Hour

// reportAutoOutputMaxDeferDelay is the longest wait of a run passed over after
// an error: the wait doubles with the rows' age, from the retry delay up to
// this, so a run that keeps failing is retried about 30 times before the
// bound ends it.
const reportAutoOutputMaxDeferDelay = time.Hour

// reportAutoOutputDeferDelay is the wait before a failing run is tried again:
// its oldest row's age, at least the retry delay and at most
// reportAutoOutputMaxDeferDelay.
func reportAutoOutputDeferDelay(items []storage.ReportAutoOutput, now time.Time) time.Duration {
	var age time.Duration
	for _, item := range items {
		if !item.CreatedAt.IsZero() {
			age = max(age, now.Sub(item.CreatedAt))
		}
	}
	return min(max(age, reportAutoOutputRetryDelay), reportAutoOutputMaxDeferDelay)
}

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
// definition's population and archived series, times in UTC. A variable so
// tests can stand in for the renderers.
var renderReportAutoOutput = func(ctx context.Context, s *Server, testID string, def ReportDefinition, format string) ([]byte, error) {
	return s.renderReportDefinitionServerOnly(ctx, testID, def, format)
}

// renderReportDefinitionServerOnly honours ctx while it reads the archive
// and waits for a compose slot; the writers themselves take no context (the
// Chromium PDF path bounds its own load and print), so ctx is checked again
// before the result is returned.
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
	if format == "pptx" {
		// A deck rasterizes charts: share the controller's compose slots
		// with the compose and deck routes, waiting rather than failing. The
		// slot is held before the archive series are read, so a deck waiting
		// for one does not hold their memory.
		select {
		case reportComposeSlots <- struct{}{}:
			defer func() { <-reportComposeSlots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	// Every format reads the definition's server-rendered cards from the
	// archive series, as the GET report route does for a definition (the
	// HTML file and the Confluence page included).
	s.attachReportServerSeries(ctx, record, report, profile)
	s.enrichArchiveReportForResolvedProfile(ctx, report, profile)
	annotations, err := resolveReportAnnotations(s.store, report, testID, profile.ID)
	if err != nil {
		return nil, fmt.Errorf("load report commentary: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := renderer(report, profile, annotations, s.reportTestManifest(testID))
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(data) > reportAutoOutputMaxBytes {
		return nil, reportAutoOutputTooLarge(format, len(data))
	}
	return data, nil
}

func reportAutoOutputTooLarge(format string, size int) error {
	return fmt.Errorf("the %s report is %d bytes; a run-end report file may be at most %d bytes", format, size, reportAutoOutputMaxBytes)
}

// stagedReportAutoOutput is a rendered file waiting for the archive refresh
// that publishes it.
type stagedReportAutoOutput struct {
	output RunArchiveReportAutoOutput
	data   []byte
	// result is shared by the copies the staging hands out: the refresh
	// records there why it left this file out of the archive.
	result *stagedReportAutoOutputResult
}

type stagedReportAutoOutputResult struct {
	mu  sync.Mutex
	err error
	// written says the adjunct step wrote the file into the archive version
	// it was building (set with no error); that version may not commit.
	written bool
}

func (r *stagedReportAutoOutputResult) set(err error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
	r.written = err == nil
}

// wasWritten reports whether the adjunct step wrote the file into an archive
// version (false when it left the file out or never reached it).
func (r *stagedReportAutoOutputResult) wasWritten() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.written
}

func (r *stagedReportAutoOutputResult) get() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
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

// reportAutoOutputFileBudget is the byte allowance of one run-end report
// file: exactly its size, on the adjunct budget's archive root, free-space
// floor and backlog accounting, but not on its byte allowance, which the
// notes, the test manifest and the replacement archive manifest keep whole.
// A file of its own allowance never latches a failure on another file or on
// the archive version being built.
func reportAutoOutputFileBudget(adjunct *archiveOutputBudget, size int) *archiveOutputBudget {
	if adjunct == nil {
		return nil
	}
	return &archiveOutputBudget{
		backlog:      adjunct.backlog,
		root:         adjunct.root,
		remaining:    int64(size),
		minFree:      adjunct.minFree,
		limitErr:     errArchiveAdjunctLimit,
		freeSpaceErr: errArchiveAdjunctFreeSpace,
		ctx:          adjunct.ctx,
	}
}

// writeStagedReportAutoOutputs is the archive adjunct step: it writes the
// run's staged run-end reports into the archive version being built and
// declares them in the manifest (replacing an entry of the same name). Each
// file is written under its own allowance (reportAutoOutputFileBudget). A
// file that cannot be stored (over the per-file cap, a new file past the
// per-run file cap, or refused for disk space) is left out with its reason
// recorded for the worker, and the rest of the version commits.
func (tr *TestRunner) writeStagedReportAutoOutputs(testID, root string, manifest *RunArchiveManifest, budget *archiveOutputBudget) error {
	for _, staged := range tr.stagedReportAutoOutputs(testID) {
		output := staged.output
		name, err := normalizeArchiveArtifactName(output.Name)
		if err != nil || strings.Contains(name, "/") {
			staged.result.set(fmt.Errorf("run-end report %q has an invalid archive name", output.Name))
			continue
		}
		if len(staged.data) > reportAutoOutputMaxBytes {
			staged.result.set(reportAutoOutputTooLarge(output.Format, len(staged.data)))
			continue
		}
		existing := -1
		for i := range manifest.ReportAutoOutputs {
			if manifest.ReportAutoOutputs[i].Name == name {
				existing = i
			}
		}
		if existing < 0 && len(manifest.ReportAutoOutputs) >= reportAutoOutputMaxFilesPerRun {
			staged.result.set(errReportAutoOutputRunFileLimit)
			continue
		}
		if err := writeArchiveArtifactDurableWithBudget(root, name, staged.data, 0o644, reportAutoOutputFileBudget(budget, len(staged.data))); err != nil {
			if isArchiveOutputAdmissionError(err) {
				staged.result.set(fmt.Errorf("the archive could not take the %d-byte file: %w", len(staged.data), err))
				continue
			}
			return fmt.Errorf("write run-end report %s: %w", name, err)
		}
		output.Name = name
		output.SHA256 = sha256BytesHex(staged.data)
		if existing >= 0 {
			manifest.ReportAutoOutputs[existing] = output
		} else {
			manifest.ReportAutoOutputs = append(manifest.ReportAutoOutputs, output)
		}
		if err := updateRunArchiveSingleArtifactIntegrity(root, manifest, reportAutoOutputArtifactDescriptor(output)); err != nil {
			return err
		}
		staged.result.set(nil)
	}
	return nil
}

// errReportAutoOutputRunFileLimit is a new run-end report file of a run that
// already keeps reportAutoOutputMaxFilesPerRun of them.
var errReportAutoOutputRunFileLimit = fmt.Errorf("the run already keeps %d run-end report files, the most one run's archive holds", reportAutoOutputMaxFilesPerRun)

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
		return ReportDefinition{}, "the report template can no longer be read", nil //nolint:nilerr // an unreadable template ends the row with this reason; a retry cannot fix it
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

// retryReportAutoOutputs drains the run-end report queue: one run at a time,
// up to reportAutoOutputRunsPerDrain runs that make progress, while this
// controller is the execution leader at slot 0. It runs on its own worker
// (startArchiveFinalizationRetry), never on the archive finalization sweep,
// and under the leadership operation context, so a controller that loses
// the lease stops before its next claim.
func (s *Server) retryReportAutoOutputs(ctx context.Context) error {
	if s == nil || s.runner == nil || !s.isExecutionLeader() || s.runner.runnerExecutionSlot() != 0 {
		return nil
	}
	store, ok := s.store.(storage.ReportAutoOutputStore)
	if !ok {
		return nil
	}
	ctx, cancel := s.runner.archiveOperationContext(ctx)
	defer cancel()
	failures := []error{}
	for range reportAutoOutputRunsPerDrain {
		progressed, err := s.retryReportAutoOutputsOnce(ctx, store)
		if err != nil {
			failures = append(failures, err)
		}
		if !progressed || ctx.Err() != nil {
			break
		}
	}
	return errors.Join(failures...)
}

// retryReportAutoOutputsOnce runs the pending rows of the first run that can
// make progress (claims or ends a row); a run that is waiting (its archive
// not yet committed) is passed over. A run whose processing fails without
// progress is recorded and passed over, so it never holds up the other runs:
// its rows wait (DeferReportAutoOutputs, no attempt counted) for a delay that
// grows with their age (reportAutoOutputDeferDelay), and once they were
// queued reportAutoOutputMaxDeferAge ago they fail with the reason.
func (s *Server) retryReportAutoOutputsOnce(ctx context.Context, store storage.ReportAutoOutputStore) (bool, error) {
	items, err := store.ListPendingReportAutoOutputs(reportAutoOutputSweepLimit, reportAutoOutputRetryDelay)
	if err != nil {
		return false, err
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
			return false, errors.Join(append(failures, err)...)
		}
		progressed, err := s.processReportAutoOutputsForRun(ctx, store, testID, byRun[testID])
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", testID, err))
			if !progressed && ctx.Err() == nil && !errors.Is(err, errNotExecutionLeader) {
				slog.Warn("run-end report: run passed over after an error", "test_id", testID, "error", err)
				delay := reportAutoOutputDeferDelay(byRun[testID], time.Now().UTC())
				if deferErr := store.DeferReportAutoOutputs(testID, delay, reportAutoOutputMaxDeferAge, err.Error()); deferErr != nil {
					failures = append(failures, fmt.Errorf("%s: defer: %w", testID, deferErr))
				}
			}
		}
		if progressed {
			return true, errors.Join(failures...)
		}
		if ctx.Err() != nil || !s.isExecutionLeader() {
			break
		}
	}
	return false, errors.Join(failures...)
}

// reportAutoOutputArchiveState says whether the run has a catalogued archive
// and, when it has none, whether one is still being finalized.
func (s *Server) reportAutoOutputArchiveState(ctx context.Context, testID string) (present, pending bool, err error) {
	if s.runner != nil && s.runner.archiveStore != nil {
		record, err := s.runner.archiveStore.GetRunArchive(testID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return false, false, fmt.Errorf("load the run archive: %w", err)
		default:
			present = record != nil
		}
	} else {
		record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
		present = ok && record != nil
	}
	if present {
		return true, false, nil
	}
	if outbox := s.runner.archiveFinalizationOutbox(); outbox != nil {
		job, err := outbox.GetArchiveFinalizationJob(testID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, false, fmt.Errorf("load the pending archive finalization: %w", err)
		}
		pending = err == nil && job != nil
	}
	return false, pending, nil
}

// reportAutoOutputRendered is a claimed file row whose report rendered and
// waits to be published.
type reportAutoOutputRendered struct {
	item    storage.ReportAutoOutput
	attempt int
	file    stagedReportAutoOutput
}

// processReportAutoOutputsForRun runs one run's pending rows: Confluence
// pages publish directly; files render, and are published as new archive
// versions in batches of at most reportAutoOutputMaxBytes rendered bytes
// (so at most one batch and one file are held in memory). progressed says a
// row was claimed or ended.
func (s *Server) processReportAutoOutputsForRun(ctx context.Context, store storage.ReportAutoOutputStore, testID string, items []storage.ReportAutoOutput) (progressed bool, err error) {
	test, err := s.store.GetTest(testID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && test == nil {
		return false, nil // the rows go with the run
	}
	if err != nil {
		return false, err
	}
	present, pending, err := s.reportAutoOutputArchiveState(ctx, testID)
	if err != nil {
		return false, err
	}
	if !present {
		if pending {
			return false, nil // the archive is still being committed
		}
		// Retention removed the archive but kept the run: nothing can be
		// rendered from it, or stored in it, any more.
		for _, item := range items {
			if err := store.GiveUpReportAutoOutput(item.TestID, item.DefinitionID, item.Format, storage.ReportAutoOutputAbandoned, "the run archive was removed before the report was generated"); err != nil {
				return progressed, err
			}
			progressed = true
		}
		return progressed, nil
	}
	published, manifestErr := s.publishedReportAutoOutputs(ctx, testID)
	if manifestErr != nil {
		// Without the manifest a published file would render (and fail)
		// again: nothing is claimed, and the caller defers the other rows. A
		// stale last claim is left generating for a later sweep (its file
		// may be stored) until the deferral bound; a cancelled drain or a
		// lost lease ends nothing.
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return progressed, errors.Join(manifestErr, err)
			}
			if !s.isExecutionLeader() {
				return progressed, errors.Join(manifestErr, errNotExecutionLeader)
			}
			if !reportAutoOutputStaleLastClaim(item) {
				continue
			}
			ended, err := s.endStaleLastReportAutoOutput(ctx, store, item, test.ProjectID, nil, manifestErr)
			if err != nil {
				return progressed, errors.Join(manifestErr, err)
			}
			progressed = progressed || ended
		}
		return progressed, manifestErr
	}
	var batch []reportAutoOutputRendered
	batchBytes := 0
	failures := []error{}
	// Every claim this run holds is refreshed until its attempt ends, so a
	// long batch (renders, then the archive refresh) never looks stale.
	claims := newReportAutoOutputClaimKeeper(store)
	defer claims.stop()
	go claims.keep(ctx)
	// Whatever rendered is published (or, failing that, its rows fail with
	// the reason) even when the loop stops early, so no claimed row is left
	// generating until its claim goes stale.
	defer func() {
		if len(batch) > 0 {
			if flushErr := s.flushReportAutoOutputs(ctx, store, claims, testID, batch, published); flushErr != nil {
				err = errors.Join(err, flushErr)
			}
		}
	}()
	finish := func(item storage.ReportAutoOutput, attempt int, status, artifact, message string) {
		claims.release(item)
		if err := store.FinishReportAutoOutput(item.TestID, item.DefinitionID, item.Format, attempt, status, artifact, message); errors.Is(err, storage.ErrReportAutoOutputClaimLost) {
			slog.Warn("run-end report: claim lost before the attempt ended", "test_id", item.TestID, "definition_id", item.DefinitionID, "format", item.Format, "attempt", attempt)
		} else if err != nil {
			failures = append(failures, err)
		}
	}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return progressed, errors.Join(append(failures, err)...)
		}
		if !s.isExecutionLeader() {
			return progressed, errors.Join(append(failures, errNotExecutionLeader)...)
		}
		isFile := item.Format != storage.ReportAutoOutputFormatConfluence
		name := reportAutoOutputArtifactName(item.DefinitionID, item.Format)
		_, alreadyPublished := published[name]
		if reportAutoOutputStaleLastClaim(item) {
			// A claim that went stale on its last attempt: the controller
			// stopped, perhaps after its file reached the archive or its
			// page was published.
			ended, err := s.endStaleLastReportAutoOutput(ctx, store, item, test.ProjectID, published, nil)
			if err != nil {
				return progressed, errors.Join(append(failures, err)...)
			}
			progressed = progressed || ended
			continue
		}
		def, reason, err := s.reportAutoOutputTemplate(item, test.ProjectID)
		if err != nil {
			return progressed, errors.Join(append(failures, err)...)
		}
		giveUp := ""
		giveUpStatus := storage.ReportAutoOutputFailed
		switch {
		case reason != "":
			giveUp, giveUpStatus = reason, storage.ReportAutoOutputAbandoned
		case isFile && !alreadyPublished && !reportAutoFormatSupported(item.Format):
			giveUp = fmt.Sprintf("format %q is not supported; supported formats are %s", item.Format, strings.Join(reportAutoFormatNames(), ", "))
		case isFile && !alreadyPublished && len(published)+len(batch) >= reportAutoOutputMaxFilesPerRun:
			giveUp = errReportAutoOutputRunFileLimit.Error()
		case !isFile:
			destinations, err := s.reportAutoConfluenceDestinations(test.ProjectID)
			if err != nil {
				return progressed, errors.Join(append(failures, err)...)
			}
			if len(destinations) == 0 {
				giveUp, giveUpStatus = reportAutoConfluenceNoDestination, storage.ReportAutoOutputAbandoned
			}
		}
		if giveUp != "" {
			if err := store.GiveUpReportAutoOutput(item.TestID, item.DefinitionID, item.Format, giveUpStatus, giveUp); err != nil {
				return progressed, errors.Join(append(failures, err)...)
			}
			progressed = true
			continue
		}
		claim, claimed, err := store.ClaimReportAutoOutput(item.TestID, item.DefinitionID, item.Format, reportAutoOutputRetryDelay)
		if err != nil {
			return progressed, errors.Join(append(failures, err)...)
		}
		if !claimed || claim == nil {
			continue
		}
		progressed = true
		attempt := claim.Attempts
		claims.hold(item, attempt)
		if isFile && alreadyPublished {
			// A commit that landed before its row was marked (a crash) is
			// already published.
			finish(item, attempt, storage.ReportAutoOutputComplete, name, "")
			continue
		}
		attemptCtx, cancel := context.WithTimeout(ctx, reportAutoOutputAttemptTimeout)
		if !isFile {
			// The page is found again by its title: the first attempt's title
			// (kept on the row) is reused, so a template renamed between
			// attempts does not publish a second page.
			title := claim.Artifact
			// A title that cannot be kept stops the attempt before anything
			// publishes: under a lost claim another controller holds the row,
			// and a title not stored would let a rename publish a second page.
			keepTitle := func(title string) error {
				if err := store.RefreshReportAutoOutputClaim(item.TestID, item.DefinitionID, item.Format, attempt, title); err != nil {
					return fmt.Errorf("keep the Confluence page title: %w", err)
				}
				return nil
			}
			links, title, publishErr := s.publishReportAutoConfluence(attemptCtx, testID, test.ProjectID, def, title, keepTitle)
			cancel()
			if publishErr != nil {
				slog.Warn("run-end report: Confluence publish failed", "test_id", testID, "definition_id", item.DefinitionID, "attempt", attempt, "error", publishErr)
				finish(item, attempt, storage.ReportAutoOutputFailed, title, publishErr.Error())
				continue
			}
			finish(item, attempt, storage.ReportAutoOutputComplete, joinReportAutoOutputLinks(links), "")
			continue
		}
		data, renderErr := renderReportAutoOutput(attemptCtx, s, testID, def, item.Format)
		cancel()
		if renderErr == nil && len(data) > reportAutoOutputMaxBytes {
			renderErr = reportAutoOutputTooLarge(item.Format, len(data))
		}
		if renderErr != nil && ctx.Err() != nil {
			// The drain stopped (leadership lost) mid-render: the attempt
			// is given back, not counted, for the next leader.
			claims.release(item)
			if err := store.RequeueReportAutoOutputClaim(item.TestID, item.DefinitionID, item.Format, attempt); err != nil && !errors.Is(err, storage.ErrReportAutoOutputClaimLost) {
				failures = append(failures, err)
			}
			return progressed, errors.Join(append(failures, ctx.Err())...)
		}
		if renderErr != nil {
			slog.Warn("run-end report: render failed", "test_id", testID, "definition_id", item.DefinitionID, "format", item.Format, "attempt", attempt, "error", renderErr)
			finish(item, attempt, storage.ReportAutoOutputFailed, "", "render failed: "+renderErr.Error())
			continue
		}
		if len(batch) > 0 && batchBytes+len(data) > reportAutoOutputMaxBytes {
			flushing := batch
			batch, batchBytes = nil, 0
			if err := s.flushReportAutoOutputs(ctx, store, claims, testID, flushing, published); err != nil {
				failures = append(failures, err)
			}
		}
		batch = append(batch, reportAutoOutputRendered{item: item, attempt: attempt, file: stagedReportAutoOutput{
			output: RunArchiveReportAutoOutput{Name: name, DefinitionID: item.DefinitionID, DefinitionName: def.Name, Format: item.Format, GeneratedAt: time.Now().UTC()},
			data:   data,
			result: &stagedReportAutoOutputResult{},
		}})
		batchBytes += len(data)
	}
	return progressed, errors.Join(failures...)
}

// reportAutoOutputStaleLastClaim is a row whose claim went stale on its last
// attempt (listed by the sweep, never claimed again).
func reportAutoOutputStaleLastClaim(item storage.ReportAutoOutput) bool {
	return item.Status == storage.ReportAutoOutputGenerating && item.Attempts >= storage.ReportAutoOutputMaxAttempts
}

// endStaleLastReportAutoOutput ends a claim that went stale on its last
// attempt. A file row completes when published (the archive manifest)
// declares its file, and fails otherwise. A Confluence row completes when
// its page (the title the row kept) is found on every destination; found on
// some only, it fails saying where it was published, with those links kept.
// When whether it was published cannot be checked (manifestErr, or a page
// lookup that failed), the row is left generating for a later sweep, and
// fails with the reason only once the run's rows were queued
// reportAutoOutputMaxDeferAge ago. A controller that is no longer the
// leader, or whose drain was cancelled, ends nothing: the next leader
// checks. ended is false when the row was left, or no longer this claim's.
func (s *Server) endStaleLastReportAutoOutput(ctx context.Context, store storage.ReportAutoOutputStore, item storage.ReportAutoOutput, projectID string, published map[string]string, manifestErr error) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !s.isExecutionLeader() {
		return false, errNotExecutionLeader
	}
	finish := func(status, artifact, message string) (bool, error) {
		err := store.FinishReportAutoOutput(item.TestID, item.DefinitionID, item.Format, item.Attempts, status, artifact, message)
		if errors.Is(err, storage.ErrReportAutoOutputClaimLost) || errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
	// unchecked leaves a row whose publication could not be checked for a
	// later sweep, until the deferral bound ends it with message.
	unchecked := func(message string, cause error) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if !s.isExecutionLeader() {
			return false, errNotExecutionLeader
		}
		if time.Since(item.CreatedAt) < reportAutoOutputMaxDeferAge {
			slog.Warn("run-end report: stale last attempt left for a later sweep, its publication could not be checked", "test_id", item.TestID, "definition_id", item.DefinitionID, "format", item.Format, "error", cause)
			// Its stale clock restarts, so it is checked again after the
			// stale-claim window rather than on every drain (no attempt is
			// left for anyone to claim it meanwhile).
			if err := store.RefreshReportAutoOutputClaim(item.TestID, item.DefinitionID, item.Format, item.Attempts, ""); err != nil && !errors.Is(err, storage.ErrReportAutoOutputClaimLost) {
				return false, err
			}
			return false, nil
		}
		return finish(storage.ReportAutoOutputFailed, item.Artifact, message)
	}
	message := "the report was not finished: the controller generating it stopped"
	if item.Format == storage.ReportAutoOutputFormatConfluence {
		if title := strings.TrimSpace(item.Artifact); title != "" {
			lookupCtx, cancel := context.WithTimeout(ctx, time.Minute)
			links, destinations, err := s.findReportAutoConfluencePages(lookupCtx, projectID, title)
			cancel()
			found := ""
			if len(links) > 0 {
				found = fmt.Sprintf("; it was found on %d of %d destinations: %s", len(links), destinations, strings.Join(links, " "))
			}
			switch {
			case err != nil:
				return unchecked(fmt.Sprintf("the report was not confirmed: the controller publishing it stopped and the page %q could not be looked up (%v); it may have been published%s", title, err, found), err)
			case destinations > 0 && len(links) == destinations:
				return finish(storage.ReportAutoOutputComplete, joinReportAutoOutputLinks(links), "")
			case len(links) > 0:
				return finish(storage.ReportAutoOutputFailed, joinReportAutoOutputLinks(links), fmt.Sprintf("the report was not finished: the controller publishing it stopped after the page %q was published on %d of %d destinations: %s", title, len(links), destinations, strings.Join(links, " ")))
			case destinations == 0:
				message = fmt.Sprintf("the report was not confirmed: the controller publishing it stopped, and no Confluence destination is left to look the page %q up on", title)
			}
		}
	} else {
		name := reportAutoOutputArtifactName(item.DefinitionID, item.Format)
		if manifestErr != nil {
			return unchecked(fmt.Sprintf("the report was not confirmed: the controller generating it stopped and whether its file reached the archive could not be checked (%v)", manifestErr), manifestErr)
		}
		if _, ok := published[name]; ok {
			return finish(storage.ReportAutoOutputComplete, name, "")
		}
	}
	return finish(storage.ReportAutoOutputFailed, item.Artifact, message)
}

// flushReportAutoOutputs publishes a batch of rendered files as one new
// archive version, then completes each row whose file the catalogued archive
// now declares with its bytes, and fails the rest with their reason.
// published is updated with what the archive declares afterwards. When the
// archive cannot be read back, a row whose file the refresh wrote into the
// version it was building is left generating (that version may have
// committed): its claim goes stale and a later sweep completes it from the
// archive manifest instead of failing a file that may be stored. A file the
// refresh refused, or never reached (it failed before its adjunct step),
// fails with the reason, except that a file never reached because the drain
// was cancelled (leadership lost) is queued again without counting the
// attempt.
func (s *Server) flushReportAutoOutputs(ctx context.Context, store storage.ReportAutoOutputStore, claims *reportAutoOutputClaimKeeper, testID string, batch []reportAutoOutputRendered, published map[string]string) error {
	staged := make([]stagedReportAutoOutput, 0, len(batch))
	for _, file := range batch {
		staged = append(staged, file.file)
	}
	publishErr := s.publishStagedReportAutoOutputs(ctx, testID, staged)
	// A fresh bound: the refresh may have used up the drain's deadline.
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	now, readErr := s.publishedReportAutoOutputs(readCtx, testID)
	cancel()
	for name, sum := range now {
		published[name] = sum
	}
	failures := []error{}
	if readErr != nil {
		failures = append(failures, fmt.Errorf("read the run archive after publishing run-end reports: %w", readErr))
	}
	for _, file := range batch {
		item := file.item
		claims.release(item)
		if readErr != nil && file.file.result.wasWritten() {
			slog.Warn("run-end report: left for the stale-claim sweep, the archive could not be read back", "test_id", item.TestID, "definition_id", item.DefinitionID, "format", item.Format, "attempt", file.attempt, "error", readErr)
			continue
		}
		sum, stored := now[file.file.output.Name]
		stored = stored && sum == sha256BytesHex(file.file.data)
		if !stored && ctx.Err() != nil && !file.file.result.wasWritten() && file.file.result.get() == nil {
			// The drain stopped (leadership lost) before the refresh
			// reached this file: nothing of the attempt was stored, so it
			// is given back, not counted, for the next leader.
			err := store.RequeueReportAutoOutputClaim(item.TestID, item.DefinitionID, item.Format, file.attempt)
			if errors.Is(err, storage.ErrReportAutoOutputClaimLost) {
				slog.Warn("run-end report: claim lost before the attempt ended", "test_id", item.TestID, "definition_id", item.DefinitionID, "format", item.Format, "attempt", file.attempt)
			} else if err != nil {
				failures = append(failures, err)
			}
			continue
		}
		status, artifact, message := storage.ReportAutoOutputComplete, file.file.output.Name, ""
		if !stored {
			status, artifact = storage.ReportAutoOutputFailed, ""
			switch fileErr := file.file.result.get(); {
			case fileErr != nil:
				message = "store in the run archive: " + fileErr.Error()
			case publishErr != nil:
				message = "store in the run archive: " + publishErr.Error()
			default:
				message = "the run archive was not updated with the report"
			}
		}
		err := store.FinishReportAutoOutput(item.TestID, item.DefinitionID, item.Format, file.attempt, status, artifact, message)
		if errors.Is(err, storage.ErrReportAutoOutputClaimLost) {
			slog.Warn("run-end report: claim lost before the attempt ended", "test_id", item.TestID, "definition_id", item.DefinitionID, "format", item.Format, "attempt", file.attempt)
		} else if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// publishStagedReportAutoOutputs publishes the rendered files as a new
// version of the run's archive through the durable archive refresh, which
// copies the catalogued archive, adds the files (writeStagedReportAutoOutputs)
// and commits the version under the archive's own fences. The refresh gets
// its own deadline, not what a render left of an attempt's.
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
// declares to their SHA-256. An archive that cannot be read is an error, not
// an empty map: a caller must not take a stored file for a missing one.
func (s *Server) publishedReportAutoOutputs(ctx context.Context, testID string) (map[string]string, error) {
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok || record == nil {
		return nil, errors.New("the run archive is unavailable")
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return nil, fmt.Errorf("materialize run archive: %w", err)
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return nil, fmt.Errorf("read the run archive manifest: %w", err)
	}
	out := map[string]string{}
	for _, output := range manifest.ReportAutoOutputs {
		out[output.Name] = output.SHA256
	}
	return out, nil
}

// reportAutoOutputClaimRefreshInterval is how often the claims a run holds
// are refreshed, well inside the storage stale-claim window (15 minutes); a
// variable so tests can refresh at once.
var reportAutoOutputClaimRefreshInterval = 3 * time.Minute

// reportAutoOutputClaimKeeper refreshes the claims one run's processing
// holds (rendered rows waiting in a batch, the row being rendered, the
// archive refresh that publishes them) until each attempt ends, so another
// controller never takes over a claim that is still being worked.
type reportAutoOutputClaimKeeper struct {
	store storage.ReportAutoOutputStore
	mu    sync.Mutex
	held  map[[3]string]int
	done  chan struct{}
	exit  chan struct{}
	once  sync.Once
}

func newReportAutoOutputClaimKeeper(store storage.ReportAutoOutputStore) *reportAutoOutputClaimKeeper {
	return &reportAutoOutputClaimKeeper{store: store, held: map[[3]string]int{}, done: make(chan struct{}), exit: make(chan struct{})}
}

func reportAutoOutputClaimKey(item storage.ReportAutoOutput) [3]string {
	return [3]string{item.TestID, item.DefinitionID, item.Format}
}

func (k *reportAutoOutputClaimKeeper) hold(item storage.ReportAutoOutput, attempt int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.held[reportAutoOutputClaimKey(item)] = attempt
}

func (k *reportAutoOutputClaimKeeper) release(item storage.ReportAutoOutput) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.held, reportAutoOutputClaimKey(item))
}

// keep refreshes the held claims every interval until stop or ctx ends; a
// claim found lost is dropped.
func (k *reportAutoOutputClaimKeeper) keep(ctx context.Context) {
	defer close(k.exit)
	ticker := time.NewTicker(reportAutoOutputClaimRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-k.done:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		k.mu.Lock()
		held := make(map[[3]string]int, len(k.held))
		for key, attempt := range k.held {
			held[key] = attempt
		}
		k.mu.Unlock()
		for key, attempt := range held {
			err := k.store.RefreshReportAutoOutputClaim(key[0], key[1], key[2], attempt, "")
			switch {
			case errors.Is(err, storage.ErrReportAutoOutputClaimLost):
				k.mu.Lock()
				if k.held[key] == attempt {
					delete(k.held, key)
				}
				k.mu.Unlock()
			case err != nil:
				slog.Warn("run-end report: claim refresh failed", "test_id", key[0], "definition_id", key[1], "format", key[2], "attempt", attempt, "error", err)
			}
		}
	}
}

// stop ends keep and waits for it to return.
func (k *reportAutoOutputClaimKeeper) stop() {
	k.once.Do(func() { close(k.done) })
	<-k.exit
}

// joinReportAutoOutputLinks joins the published page links with spaces, as
// many whole links as fit the row's artifact field.
func joinReportAutoOutputLinks(links []string) string {
	var b strings.Builder
	for _, link := range links {
		link = strings.TrimSpace(link)
		if link == "" {
			continue
		}
		extra := len(link)
		if b.Len() > 0 {
			extra++
		}
		if b.Len()+extra > reportAutoOutputMaxLinkBytes {
			break
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(link)
	}
	return b.String()
}

// reportAutoConfluenceNoDestination ends a template's page row when the
// project has no connection that publishes automatically.
const reportAutoConfluenceNoDestination = "the project has no enabled Confluence connection set to publish automatically"

// reportAutoConfluenceDestinations are the connections a template's run-end
// page publishes to: those of the run's project that are enabled and set to
// publish automatically, as for the run's automatic page.
func (s *Server) reportAutoConfluenceDestinations(projectID string) ([]*storage.ConfluenceConnection, error) {
	store, ok := s.store.(storage.ConfluenceStore)
	if !ok {
		return nil, nil
	}
	connections, err := store.ListConfluenceConnections(projectID)
	if err != nil {
		return nil, fmt.Errorf("list Confluence connections: %w", err)
	}
	out := connections[:0:0]
	for _, c := range connections {
		if c != nil && c.Enabled && c.AutoPublish && s.confluenceConnectionGovernanceError(c) == nil {
			out = append(out, c)
		}
	}
	return out, nil
}

// publishReportAutoConfluence publishes the template's report to every
// enabled, auto-publishing Confluence connection of the run's project, under
// a title naming the template (confluenceTemplatePageTitle), with a body
// built from the template's rendered blocks. The page is found again by its
// title on a retry: title is the title an earlier attempt kept (empty on the
// first), and a new title is handed to keepTitle before anything publishes.
// The title used is returned with the page links.
func (s *Server) publishReportAutoConfluence(ctx context.Context, testID, projectID string, def ReportDefinition, title string, keepTitle func(string) error) ([]string, string, error) {
	destinations, err := s.reportAutoConfluenceDestinations(projectID)
	if err != nil {
		return nil, title, err
	}
	if len(destinations) == 0 {
		return nil, title, errors.New(reportAutoConfluenceNoDestination)
	}
	rendered, err := renderReportAutoOutput(ctx, s, testID, def, "html")
	if err != nil {
		return nil, title, fmt.Errorf("render the report: %w", err)
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok || record == nil {
		return nil, title, errors.New("the run archive is unavailable")
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return nil, title, fmt.Errorf("materialize run archive: %w", err)
	}
	// The title needs only the manifest's run name: it is chosen (and kept)
	// first, so every later attempt reuses it whatever this one fails on.
	if title = strings.TrimSpace(title); title == "" {
		manifest, err := loadRunArchiveManifestFromRecord(record)
		if err != nil {
			lease.Release()
			return nil, title, fmt.Errorf("read the run archive manifest: %w", err)
		}
		title = confluenceTemplatePageTitle(&RunArchiveReport{Manifest: manifest}, testID, def.Name, def.ID)
		if keepTitle != nil {
			if err := keepTitle(title); err != nil {
				lease.Release()
				return nil, title, err
			}
		}
	}
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		lease.Release()
		return nil, title, fmt.Errorf("build archived report: %w", err)
	}
	reportCopy := *report
	report = &reportCopy
	report.SelectedPopulation = def.populationFor(report)
	report.TimeLocation = time.UTC
	var (
		attachments    []confluenceAttachment
		chartFilenames map[string]string
	)
	profile, profileErr := reportProfileForComposition(def, nil)
	if profileErr == nil {
		s.attachReportServerSeries(ctx, record, report, profile)
	}
	lease.Release()
	if profileErr == nil {
		s.enrichArchiveReportForResolvedProfile(ctx, report, profile)
		select {
		case reportComposeSlots <- struct{}{}:
			charts, chartErr := func() ([]reportDocumentChart, error) {
				defer func() { <-reportComposeSlots }()
				return buildReportDocumentChartsForProfile(report, profile)
			}()
			if chartErr == nil && len(charts) > 0 {
				attachments, chartFilenames = buildConfluenceChartAttachments(charts)
			}
		case <-ctx.Done():
			return nil, title, ctx.Err()
		}
	}
	blocks, err := confluenceStorageFromReportHTMLWithCharts(rendered, chartFilenames)
	if err != nil {
		return nil, title, err
	}
	// The link is optional on a template page: without a public URL the page
	// is still published.
	link, _ := s.confluenceReportURL(nil, testID)
	body := confluencePageBody(report, link, blocks)
	cfg := s.effectiveConfluenceSettings()
	maxAttachMB := cfg.MaxAttachmentMB
	allowHTMLAttach := cfg.AllowHTMLAttachments
	var links []string
	var failures []error
	for _, c := range destinations {
		client, err := s.confluenceHTTPClient(c)
		if err == nil {
			var token string
			if token, err = s.confluenceToken(ctx, c); err == nil {
				var pageURL string
				if _, pageURL, err = publishConfluencePageContentWithPolicy(ctx, client, c, token, "", title, body, attachments, maxAttachMB, allowHTMLAttach); err == nil {
					links = append(links, pageURL)
					continue
				}
			}
		}
		failures = append(failures, fmt.Errorf("%s: %w", c.Name, err))
	}
	if len(failures) > 0 {
		return links, title, errors.Join(failures...)
	}
	return links, title, nil
}

// ReportAutoOutputView is one run-end report of a run.
type ReportAutoOutputView struct {
	storage.ReportAutoOutput
	DefinitionName string `json:"definition_name,omitempty"`
	MaxAttempts    int    `json:"max_attempts"`
	// Final says the row will not run again (complete, abandoned, or failed
	// with no attempt left).
	Final bool `json:"final"`
	// DownloadURL is the archive file of a complete file report, while the
	// run's archive is kept.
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
		slog.Error("list run-end reports", "test_id", test.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to list run-end reports")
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
	// A file is downloadable only while the run has a catalogued archive:
	// retention can remove the archive (and the files with it) but keep the
	// run. A failed lookup keeps the links (the file route answers for itself).
	archived := true
	if len(rows) > 0 {
		if present, _, err := s.reportAutoOutputArchiveState(r.Context(), test.ID); err == nil {
			archived = present
		}
	}
	for _, row := range rows {
		view := ReportAutoOutputView{ReportAutoOutput: row, DefinitionName: names[row.DefinitionID], MaxAttempts: storage.ReportAutoOutputMaxAttempts}
		if row.Format == storage.ReportAutoOutputFormatConfluence && row.Status != storage.ReportAutoOutputComplete {
			// Until the page publishes, the row keeps its page title there.
			view.Artifact = ""
		}
		view.Final = row.Status == storage.ReportAutoOutputComplete || row.Status == storage.ReportAutoOutputAbandoned ||
			(row.Status == storage.ReportAutoOutputFailed && row.Attempts >= storage.ReportAutoOutputMaxAttempts)
		if archived && row.Status == storage.ReportAutoOutputComplete && row.Format != storage.ReportAutoOutputFormatConfluence && row.Artifact != "" {
			view.DownloadURL = "/api/v1/tests/" + url.PathEscape(test.ID) + "/archive/files/" + url.PathEscape(row.Artifact)
		}
		response.Outputs = append(response.Outputs, view)
	}
	writeJSON(w, http.StatusOK, response)
}
