package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	maxArchiveComparisonRuns = 10
	maxArchivePageLimit      = 1000
	// The downsampler reserves two temporal endpoints plus independent min/max
	// slots for every resource or interval-summary dimension. Keeping the public
	// minimum at this bound prevents a small request from silently dropping
	// critical extrema.
	minArchiveSampleLimit = 20
	maxArchiveSampleLimit = 5000
)
const (
	maxArchiveReportBatchIDs   = 50
	maxArchiveReportBatchBytes = int64(64 << 20)
)

func (s *Server) handleGetRunArchiveManifest(w http.ResponseWriter, r *http.Request) {
	record, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	manifest, err := s.archiveReadCaches().cachedRunArchiveManifest(record)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	manifest, err = s.archiveReadCaches().sanitizedRunArchiveManifest(r.Context(), record, manifest)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to prepare safe archive manifest: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, manifest)
}

// handleVerifyRunArchive re-verifies an archived run against the SHA-256 hashes
// recorded per artifact in its manifest, recomputing each artifact's hash on disk
// and reporting match / mismatch (tampered) / missing (corrupt). It always returns
// 200 with the verdict in the body — a tampered or corrupt archive is a reportable
// result, not a server error.
func (s *Server) handleVerifyRunArchive(w http.ResponseWriter, r *http.Request) {
	extendArtifactWriteDeadline(w)
	id := r.PathValue("id")
	archives := s.archiveDomainService()
	if _, ok := archives.GetTest(id); !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	record, ok := archives.GetRunArchiveContext(r.Context(), id)
	if !ok {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	}
	lease, err := acquireArchiveMaterialized(r.Context(), record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to materialize archive: "+err.Error())
		return
	}
	defer lease.Release()
	manifest, err := archives.GetRunArchiveManifest(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, verifyRunArchiveIntegrity(record, manifest))
}

func (s *Server) handleDownloadRunArchive(w http.ResponseWriter, r *http.Request) {
	clearArchiveWriteDeadline(w)
	prepCtx, cancelPrep := context.WithTimeout(r.Context(), configuredArchiveMaterializationTimeout())
	defer cancelPrep()
	id := r.PathValue("id")
	archives := s.archiveDomainService()
	test, ok := archives.GetTest(id)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	record, ok := archives.GetRunArchiveContext(r.Context(), id)
	if !ok {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	}
	lease, err := acquireArchiveMaterialized(prepCtx, record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to materialize archive: "+err.Error())
		return
	}
	defer lease.Release()
	manifest, err := archives.GetRunArchiveManifest(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	// ?include=har keeps the run's native HARs (scrubbed, with response
	// content) in the export; only a requester who may download HARs gets it.
	includeHAR := false
	switch r.URL.Query().Get("include") {
	case "":
	case "har":
		if !s.canDownloadBrowserHAR(r, test.ProjectID) {
			writeError(w, http.StatusForbidden, "browser HAR downloads require editor access to the project")
			return
		}
		includeHAR = true
	default:
		writeError(w, http.StatusBadRequest, "include must be har")
		return
	}
	staged, err := stageArchiveDownload(prepCtx, func(destination io.Writer) error {
		return s.archiveReadCaches().zipSanitizedRunArchiveWith(prepCtx, record, manifest, includeHAR, destination)
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build archive bundle: "+err.Error())
		return
	}
	defer removeStagedArchiveDownload(staged)
	filename := fmt.Sprintf("%s-%s.zip", sanitizeFilename(test.Name), id)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
	if includeHAR {
		// The same path serves the viewer-safe export; never let a cache
		// replay the editor-only one, which embeds scrubbed response content.
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Add("Vary", "Cookie, Authorization")
	}
	clearArchiveWriteDeadline(w)
	http.ServeContent(w, r, filename, record.CompletedAt.UTC(), staged.File)
}

func (s *Server) handleDownloadRunArchiveArtifact(w http.ResponseWriter, r *http.Request) {
	clearArchiveWriteDeadline(w)
	prepCtx, cancelPrep := context.WithTimeout(r.Context(), configuredArchiveMaterializationTimeout())
	defer cancelPrep()
	id := r.PathValue("id")
	name := r.PathValue("name")
	archives := s.archiveDomainService()
	test, ok := archives.GetTest(id)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	record, ok := archives.GetRunArchiveContext(r.Context(), id)
	if !ok {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	}
	lease, err := acquireArchiveMaterialized(prepCtx, record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to materialize archive: "+err.Error())
		return
	}
	defer lease.Release()
	manifest, err := archives.GetRunArchiveManifest(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	name, err = normalizeArchiveArtifactName(name)
	if err != nil {
		writeError(w, http.StatusNotFound, "archive artifact not found")
		return
	}
	for _, export := range manifest.CSVExports {
		if export.FileName == name && export.Status != "complete" {
			writeError(w, http.StatusConflict, "CSV export is incomplete: "+export.Error)
			return
		}
	}
	artifacts, err := archiveManifestArtifactNames(manifest)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "invalid archive manifest: "+err.Error())
		return
	}
	if _, allowed := artifacts[name]; !allowed {
		writeError(w, http.StatusNotFound, "archive artifact not found")
		return
	}
	if parquetName := strings.TrimSpace(manifest.TransactionsParquetFile); parquetName != "" && name == parquetName {
		// Transaction parquet from legacy controllers may contain raw extraction
		// and snapshot fields. It is omitted rather than served byte-for-byte;
		// clients can regenerate it from the sanitized JSONL artifact.
		writeError(w, http.StatusNotFound, "archive artifact has no safe legacy representation")
		return
	}
	if name == strings.TrimSpace(manifest.TransactionsFile) {
		staged, err := stageArchiveDownload(prepCtx, func(destination io.Writer) error {
			_, err := writeSanitizedArchiveTransactions(prepCtx, record, manifest, destination)
			return err
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to prepare safe archive artifact: "+err.Error())
			return
		}
		defer removeStagedArchiveDownload(staged)
		filename := fmt.Sprintf("%s-%s-%s", sanitizeFilename(test.Name), id, name)
		w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
		w.Header().Set("Content-Type", artifactContentType(name))
		clearArchiveWriteDeadline(w)
		http.ServeContent(w, r, filename, record.CompletedAt.UTC(), staged.File)
		return
	}
	if parquetName := strings.TrimSpace(manifest.IntervalSummariesParquetFile); runHasDeviceObserver(manifest.Provenance.Groups) && (name == strings.TrimSpace(manifest.IntervalSummariesFile) || parquetName != "" && name == parquetName) {
		var changed bool
		staged, err := stageArchiveDownload(prepCtx, func(destination io.Writer) (err error) {
			_, changed, err = writePlainDeviceSummaries(prepCtx, record, manifest, destination)
			return err
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to prepare safe archive artifact: "+err.Error())
			return
		}
		defer removeStagedArchiveDownload(staged)
		if changed {
			if name == parquetName {
				writeError(w, http.StatusNotFound, "this run's interval summaries can hold device details in the parquet file: download the JSONL file")
				return
			}
			filename := fmt.Sprintf("%s-%s-%s", sanitizeFilename(test.Name), id, name)
			w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
			w.Header().Set("Content-Type", artifactContentType(name))
			clearArchiveWriteDeadline(w)
			http.ServeContent(w, r, filename, record.CompletedAt.UTC(), staged.File)
			return
		}
	}
	if data, info, handled, err := s.archiveReadCaches().sanitizedRunArchiveArtifact(prepCtx, record, manifest, name); handled {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, http.StatusNotFound, "archive artifact not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to prepare safe archive artifact: "+err.Error())
			return
		}
		filename := fmt.Sprintf("%s-%s-%s", sanitizeFilename(test.Name), id, name)
		w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
		w.Header().Set("Content-Type", artifactContentType(name))
		clearArchiveWriteDeadline(w)
		http.ServeContent(w, r, filename, info.ModTime(), bytes.NewReader(data))
		return
	}
	artifact, info, err := openArchiveArtifactForRead(record.ArchivePath, name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "archive artifact not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to read archive artifact: "+err.Error())
		return
	}
	defer artifact.Close()
	filename := fmt.Sprintf("%s-%s-%s", sanitizeFilename(test.Name), id, name)
	for _, export := range manifest.CSVExports {
		if export.FileName == name && export.Status == "complete" {
			expected := ""
			for _, descriptor := range manifest.Artifacts {
				if descriptor.Name == name {
					expected = descriptor.SHA256
				}
			}
			sum, err := sha256Reader(artifact)
			if err != nil || expected == "" || sum != expected {
				writeError(w, http.StatusConflict, "CSV export integrity could not be verified")
				return
			}
			if _, err := artifact.Seek(0, io.SeekStart); err != nil {
				writeError(w, http.StatusInternalServerError, "CSV export could not be read")
				return
			}
			filename = name
		}
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	w.Header().Set("Content-Type", artifactContentType(name))
	clearArchiveWriteDeadline(w)
	http.ServeContent(w, r, filename, info.ModTime(), artifact)
}

func (s *Server) handleDownloadRunArchiveBrowserDiagnostics(w http.ResponseWriter, r *http.Request) {
	clearArchiveWriteDeadline(w)
	prepCtx, cancelPrep := context.WithTimeout(r.Context(), configuredArchiveMaterializationTimeout())
	defer cancelPrep()
	id := r.PathValue("id")
	archives := s.archiveDomainService()
	test, ok := archives.GetTest(id)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	record, ok := archives.GetRunArchiveContext(r.Context(), id)
	if !ok {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	}
	lease, err := acquireArchiveMaterialized(prepCtx, record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to materialize archive: "+err.Error())
		return
	}
	defer lease.Release()
	staged, err := stageArchiveDownload(prepCtx, func(destination io.Writer) error {
		bundle, err := buildRunArchiveBrowserDiagnosticsContext(prepCtx, record)
		if err != nil {
			return fmt.Errorf("build browser diagnostics bundle: %w", err)
		}
		return writeRunArchiveBrowserDiagnosticsZipContext(prepCtx, bundle, destination)
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to write browser diagnostics bundle: "+err.Error())
		return
	}
	defer removeStagedArchiveDownload(staged)
	filename := fmt.Sprintf("%s-%s-browser-diagnostics.zip", sanitizeFilename(test.Name), id)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
	clearArchiveWriteDeadline(w)
	http.ServeContent(w, r, filename, record.CompletedAt.UTC(), staged.File)
}

// extendArtifactWriteDeadline allows generated and staged artifact transfers to
// outlive the server's short default WriteTimeout while retaining a finite
// bound. The grace interval is intentional: preparation can use the complete
// materialization timeout, so its timeout response must still be writable.
func extendArtifactWriteDeadline(w http.ResponseWriter) {
	const archiveErrorWriteGrace = 5 * time.Second
	window := configuredArchiveMaterializationTimeout() + archiveErrorWriteGrace
	if uploadWindow := largeUploadReadWindow + largeUploadWriteGrace; uploadWindow > window {
		window = uploadWindow
	}
	deadline := time.Now().Add(window)
	_ = http.NewResponseController(w).SetWriteDeadline(deadline)
}

func clearArchiveWriteDeadline(w http.ResponseWriter) {
	extendArtifactWriteDeadline(w)
}

func (s *Server) handleGetRunArchiveTransactions(w http.ResponseWriter, r *http.Request) {
	record, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	page, ok := parseArchivePage(w, r)
	if !ok {
		return
	}
	filter, ok := parseTransactionEventFilter(w, r)
	if !ok {
		return
	}
	items, total, err := loadArchiveTransactionsContext(r.Context(), record, filter, page)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read archive transactions: "+err.Error())
		return
	}
	if wantsCSV(r) {
		testID := r.PathValue("id")
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"apexload-archive-transactions-"+testID+".csv\"")
		if err := writeArchiveTransactionsCSV(items, w); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to write archive transactions csv: "+err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"transactions": items,
		"count":        len(items),
		"total":        total,
		"limit":        page.Limit,
		"offset":       page.Offset,
		"filters": map[string]any{
			"action":             filter.Action,
			"action_exact":       filter.ActionExactNames,
			"soap_operation":     filter.SOAPOperation,
			"group":              filter.Group,
			"region":             filter.Region,
			"network_profile":    filter.NetworkProfile,
			"source_transaction": filter.SourceTransaction,
			"hierarchy":          filter.Hierarchy,
			"phase":              filter.Phase,
			"has_detail":         filter.HasDetail,
			"time_from":          filter.TimeFrom,
			"time_to":            filter.TimeTo,
			"vusers_min":         filter.VUsersMin,
			"vusers_max":         filter.VUsersMax,
			"vuser_group":        filter.VUserGroups,
			"status":             filter.Status,
			"min_duration_ms":    filter.MinDurationMs,
			"max_duration_ms":    filter.MaxDurationMs,
			"min_bytes":          filter.MinBytes,
			"max_bytes":          filter.MaxBytes,
			"error_contains":     filter.ErrorContains,
			"success":            filter.Success,
			"sort_by":            filter.SortBy,
			"sort_dir":           filter.SortDir,
		},
	})
}

func (s *Server) handleGetRunArchiveResources(w http.ResponseWriter, r *http.Request) {
	record, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	page, ok := parseArchivePage(w, r)
	if !ok {
		return
	}
	sampleLimit, ok := parseArchiveSampleLimit(w, r)
	if !ok {
		return
	}
	var (
		items   []ResourceSample
		total   int
		err     error
		sampled bool
	)
	if sampleLimit > 0 {
		items, total, err = loadArchiveResourceSamplesDownsampledContext(r.Context(), record, sampleLimit)
		page = archivePage{Limit: sampleLimit}
		sampled = true
	} else {
		items, total, err = loadArchiveResourceSamplesContext(r.Context(), record, page)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read archive resources: "+err.Error())
		return
	}
	if wantsCSV(r) {
		testID := r.PathValue("id")
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"apexload-archive-resources-"+testID+".csv\"")
		if err := writeArchiveResourcesCSV(items, w); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to write archive resources csv: "+err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"resources": items,
		"count":     len(items),
		"total":     total,
		"limit":     page.Limit,
		"offset":    page.Offset,
		"sampled":   sampled,
	})
}

func (s *Server) handleGetRunArchiveSummaries(w http.ResponseWriter, r *http.Request) {
	record, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	page, ok := parseArchivePage(w, r)
	if !ok {
		return
	}
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	groupFilter := parseGroupFilterQuery(r.URL.Query())
	if groupFilter.Invalid {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("groups must contain at most %d names of at most %d bytes", maxGroupFilterNames, maxGroupFilterNameBytes))
		return
	}
	sampleLimit, ok := parseArchiveSampleLimit(w, r)
	if !ok {
		return
	}
	var (
		items   []IntervalSummaryRecord
		total   int
		err     error
		sampled bool
	)
	if sampleLimit > 0 {
		if action != "" || groupFilter.Explicit {
			items, total, err = loadArchiveIntervalSummariesForFiltersDownsampledContext(r.Context(), record, sampleLimit, action, groupFilter)
		} else {
			items, total, err = loadArchiveIntervalSummariesDownsampledContext(r.Context(), record, sampleLimit)
		}
		page = archivePage{Limit: sampleLimit}
		sampled = true
	} else {
		items, total, err = loadArchiveIntervalSummariesContext(r.Context(), record, page, action, groupFilter)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read archive summaries: "+err.Error())
		return
	}
	if wantsCSV(r) {
		testID := r.PathValue("id")
		filename := "apexload-archive-summaries-" + testID
		if action != "" {
			filename += "-" + sanitizeFilename(action)
		}
		for _, groupName := range groupFilter.Names {
			filename += "-" + sanitizeFilename(groupName)
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+".csv\"")
		if err := writeArchiveSummariesCSV(items, w); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to write archive summaries csv: "+err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"summaries": items,
		"count":     len(items),
		"total":     total,
		"limit":     page.Limit,
		"offset":    page.Offset,
		"sampled":   sampled,
		"filters": map[string]any{
			"action": action,
			"groups": groupFilter.Names,
		},
	})
}

func (s *Server) handleGetRunArchiveReport(w http.ResponseWriter, r *http.Request) {
	extendArtifactWriteDeadline(w)
	// definition= selects the content like profile= (EX1.4); a bad one is
	// refused before the archive is read.
	definitionProfile, definition, hasDefinition, ok := s.reportDefinitionProfileFromQuery(w, r)
	if !ok {
		return
	}
	resolveProfile := func(profileID string) (RunArchiveReportProfile, bool) {
		if hasDefinition {
			return definitionProfile, true
		}
		return lookupRunArchiveReportProfile(profileID)
	}
	scope, scopeErr := parseArchiveIntervalScopeQuery(r.URL.Query())
	if scopeErr != "" {
		writeError(w, http.StatusBadRequest, scopeErr)
		return
	}
	// A deck, and a document rendered from a definition that places a
	// section reading the archive series, takes its compose slots before
	// any expensive work (reading, scoping, series, enrichment), so a
	// refused request does none of it. This route answers html with the
	// JSON report, so only the formats it attaches series for count.
	if reportRenderNeedsComposeSlots(queryFormat(r), hasDefinition, definitionProfile, reportArchiveRouteSeriesFormats...) {
		releaseSlots, ok := s.acquireReportRenderSlots(w, r)
		if !ok {
			return
		}
		defer releaseSlots()
	}
	record, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build archive report: "+err.Error())
		return
	}
	if scope.active() {
		report, err = buildScopedRunArchiveReport(r.Context(), record, report, scope)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to scope archive report: "+err.Error())
			return
		}
	}
	// The audit integrity check keys on the rendered base profile, so a
	// definition over the audit profile verifies the archive too.
	if reportRequestNeedsIntegrity(r, definition, hasDefinition) {
		report.Integrity = verifyRunArchiveIntegrity(record, report.Manifest)
	}
	// The report is now a memory snapshot. Release before cross-run enrichment
	// so a one-archive budget cannot deadlock on its own baseline/trend read.
	lease.Release()
	selectedPopulation, ok := parseOptionalReportPopulation(w, r)
	if !ok {
		return
	}
	if selectedPopulation == "" && hasDefinition {
		selectedPopulation = definition.populationFor(report)
	}
	report.SelectedPopulation = selectedPopulation
	if !s.attachSelectedBaselineComparison(w, r, report, r.URL.Query().Get("comparison_id")) {
		return
	}
	format := queryFormat(r)
	// A definition's dashboard-only cards render from archive series the
	// report does not carry (EX6); only document formats read them.
	if hasDefinition && reportFormatIn(format, reportArchiveRouteSeriesFormats) {
		s.attachReportServerSeries(r.Context(), record, report, definitionProfile)
	}
	switch format {
	case "pptx":
		profileID := r.URL.Query().Get("profile")
		profile, ok := resolveProfile(profileID)
		if !ok {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown report profile %q", profileID))
			return
		}
		if !runArchiveReportProfileSupportsFormat(profile, reportDocumentFormat("pptx")) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("report profile %q does not support pptx export", profile.ID))
			return
		}
		s.enrichArchiveReportForResolvedProfile(r.Context(), report, profile)
		testID := r.PathValue("id")
		annotations, err := resolveReportAnnotations(s.store, report, testID, profile.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
			return
		}
		manifest := s.reportTestManifest(testID)
		s.writeReportDeckResponse(w, r, report, profile, annotations, manifest, "apexload-archive-report-"+sanitizeFilename(testID)+"-"+profile.ID, hasDefinition)
		return
	case "analysis_zip":
		profile, ok := resolveProfile(r.URL.Query().Get("profile"))
		if !ok {
			writeError(w, http.StatusBadRequest, "unknown report profile")
			return
		}
		// The analysis tables are per entity, not per section: a definition
		// writes its base profile's tables.
		s.enrichArchiveReportForResolvedProfile(r.Context(), report, profile)
		testID := r.PathValue("id")
		annotations, err := resolveReportAnnotations(s.store, report, testID, profile.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
			return
		}
		manifest := s.reportTestManifest(testID)
		var bundle bytes.Buffer
		if err := writeRunArchiveAnalysisBundle(report, &bundle, profile.ID, annotations, manifest); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to write analysis tables: "+err.Error())
			return
		}
		if bundle.Len() > int(maxArchiveReportBatchBytes) {
			writeError(w, http.StatusRequestEntityTooLarge, "analysis tables exceed the 64 MiB response limit")
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", "attachment; filename=\"apexload-analysis-"+sanitizeFilename(testID)+"-"+profile.ID+".zip\"")
		w.Header().Set("Content-Length", strconv.Itoa(bundle.Len()))
		_, _ = w.Write(bundle.Bytes())
		return
	case "csv":
		testID := r.PathValue("id")
		profile, ok := resolveProfile(r.URL.Query().Get("profile"))
		if !ok {
			writeError(w, http.StatusBadRequest, "unknown report profile")
			return
		}
		profileID := profile.ID
		s.enrichArchiveReportForResolvedProfile(r.Context(), report, profile)
		annotations, err := resolveReportAnnotations(s.store, report, testID, profileID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
			return
		}
		manifest := s.reportTestManifest(testID)
		if hasDefinition {
			// The CSV still writes every section's rows; the header names
			// the same blocks as the other formats.
			setReportNotCaptured(w, reportNotCapturedLabels(report, profile, annotations, manifest))
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"apexload-archive-report-"+sanitizeFilename(testID)+"-"+profileID+".csv\"")
		if err := writeRunArchiveReportCSVForProfile(report, w, profile, annotations, manifest); err != nil {
			if strings.Contains(err.Error(), "unknown report profile") {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to write archive report csv: "+err.Error())
		}
		return
	case "pdf":
		profileID := r.URL.Query().Get("profile")
		profile, ok := resolveProfile(profileID)
		if !ok {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown report profile %q", profileID))
			return
		}
		if !runArchiveReportProfileSupportsFormat(profile, "pdf") {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("report profile %q does not support pdf export", profile.ID))
			return
		}
		s.enrichArchiveReportForResolvedProfile(r.Context(), report, profile)
		testID := r.PathValue("id")
		annotations, err := resolveReportAnnotations(s.store, report, testID, profile.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
			return
		}
		manifest := s.reportTestManifest(testID)
		var pdfBody bytes.Buffer
		// Prefer printing the HTML report so the PDF matches it; fall back to the
		// built-in text renderer when headless Chromium is not available.
		if rendered, err := reportPDFChromiumRenderer(report, profile, annotations, manifest); err == nil {
			pdfBody.Write(rendered)
		} else {
			slog.Warn("archive report pdf: chromium render unavailable, using built-in renderer", "test", testID, "err", err)
			if err := writeRunArchiveReportPDFForProfile(report, &pdfBody, profile, annotations, manifest); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to write archive report pdf: "+err.Error())
				return
			}
		}
		if hasDefinition {
			setReportNotCaptured(w, reportNotCapturedLabels(report, profile, annotations, manifest))
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", "attachment; filename=\"apexload-archive-report-"+testID+"-"+profile.ID+".pdf\"")
		w.Header().Set("Content-Length", strconv.Itoa(pdfBody.Len()))
		_, _ = w.Write(pdfBody.Bytes())
		return
	case "light_html":
		profileID := r.URL.Query().Get("profile")
		profile, ok := resolveProfile(profileID)
		if !ok {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown report profile %q", profileID))
			return
		}
		if !runArchiveReportProfileSupportsFormat(profile, reportDocumentFormat("light_html")) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("report profile %q does not support html export", profile.ID))
			return
		}
		s.enrichArchiveReportForResolvedProfile(r.Context(), report, profile)
		if !scope.active() && report.Verdict == nil {
			attachReportVerdictAndSLA(report)
		}
		testID := r.PathValue("id")
		annotations, err := resolveReportAnnotations(s.store, report, testID, profile.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
			return
		}
		manifest := s.reportTestManifest(testID)
		fullReportURL, _ := s.confluenceReportURL(r, testID)
		var defPtr *ReportDefinition
		if hasDefinition {
			defCopy := definition
			defPtr = &defCopy
		}
		lightHTML, lightCSP, err := renderLightDashboardHTML(report, profile, annotations, manifest, lightDashboardRenderOptions{
			Definition:    defPtr,
			FullReportURL: fullReportURL,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to render light dashboard: "+err.Error())
			return
		}
		if len(lightHTML) > int(maxArchiveReportBatchBytes) {
			writeError(w, http.StatusRequestEntityTooLarge, "light dashboard exceeds the 64 MiB response limit")
			return
		}
		if hasDefinition {
			setReportNotCaptured(w, reportNotCapturedLabels(report, profile, annotations, manifest))
		}
		w.Header().Set("Content-Security-Policy", lightCSP)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"apexload-light-dashboard-"+sanitizeFilename(testID)+"-"+profile.ID+".html\"")
		w.Header().Set("Content-Length", strconv.Itoa(len(lightHTML)))
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(lightHTML)
		return
	case "docx":
		profileID := r.URL.Query().Get("profile")
		profile, ok := resolveProfile(profileID)
		if !ok {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown report profile %q", profileID))
			return
		}
		if !runArchiveReportProfileSupportsFormat(profile, "docx") {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("report profile %q does not support docx export", profile.ID))
			return
		}
		s.enrichArchiveReportForResolvedProfile(r.Context(), report, profile)
		testID := r.PathValue("id")
		annotations, err := resolveReportAnnotations(s.store, report, testID, profile.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
			return
		}
		manifest := s.reportTestManifest(testID)
		var document bytes.Buffer
		if err := writeRunArchiveReportDOCXForProfile(report, &document, profile, annotations, manifest); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to write archive report docx: "+err.Error())
			return
		}
		if document.Len() > int(maxArchiveReportBatchBytes) {
			writeError(w, http.StatusRequestEntityTooLarge, "archive report docx exceeds the 64 MiB response limit")
			return
		}
		if hasDefinition {
			setReportNotCaptured(w, reportNotCapturedLabels(report, profile, annotations, manifest))
		}
		w.Header().Set("Content-Type", docxContentType)
		w.Header().Set("Content-Disposition", "attachment; filename=\"apexload-archive-report-"+testID+"-"+profile.ID+".docx\"")
		w.Header().Set("Content-Length", strconv.Itoa(document.Len()))
		_, _ = w.Write(document.Bytes())
		return
	}
	// Interactive result summaries can omit the release-wide scan. Full reports
	// retain the prior-run trend by default.
	if !scope.active() {
		attachReportVerdictAndSLA(report)
	}
	// The provenance and change-attribution panels name the run's project,
	// application, release and scenario rather than their ids.
	s.attachIdentityNames(report)
	if r.URL.Query().Get("include_release_trend") != "false" {
		s.attachReleaseTrend(report)
	}
	s.attachDashboardPanels(report)
	if !scope.active() {
		s.attachRootCause(report)
		s.attachRootCauseSummary(r.Context(), report)
	}
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("download")), "true") {
		testID := sanitizeFilename(r.PathValue("id"))
		w.Header().Set("Content-Disposition", "attachment; filename=\"apexload-archive-report-"+testID+".json\"")
		report = plainDeviceReport(report)
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleGetRunArchiveReportsBatch(w http.ResponseWriter, r *http.Request) {
	extendArtifactWriteDeadline(w)
	var req struct {
		IDs []string `json:"ids"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "ids is required")
		return
	}
	if len(req.IDs) > maxArchiveReportBatchIDs {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d archive reports can be requested at once", maxArchiveReportBatchIDs))
		return
	}
	projectID := normalizeProjectID(r.URL.Query().Get("project_id"))
	reports := make(map[string]*RunArchiveReport, len(req.IDs))
	errorsByID := make(map[string]string)
	seen := make(map[string]struct{}, len(req.IDs))
	var reportBytes int64
	archives := s.archiveDomainService()
	for _, rawID := range req.IDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		test, ok := archives.GetTest(id)
		if !ok {
			errorsByID[id] = "test not found"
			continue
		}
		if projectID != "" && normalizeProjectID(test.ProjectID) != projectID {
			errorsByID[id] = "test not found"
			continue
		}
		record, ok := archives.GetRunArchiveContext(r.Context(), id)
		if !ok {
			errorsByID[id] = "archive not found"
			continue
		}
		lease, err := acquireArchiveMaterialized(r.Context(), record)
		if err != nil {
			errorsByID[id] = err.Error()
			continue
		}
		report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
		lease.Release()
		if err != nil {
			errorsByID[id] = err.Error()
			continue
		}
		attachReportVerdictAndSLA(report)
		s.attachIdentityNames(report)
		s.attachReleaseTrend(report)
		s.attachDashboardPanels(report)
		encodedBytes := archiveJSONWeight(report)
		if encodedBytes < 0 {
			errorsByID[id] = "archive report could not be encoded"
			continue
		}
		if encodedBytes > maxArchiveReportBatchBytes-reportBytes {
			errorsByID[id] = "archive report batch exceeds response byte limit"
			continue
		}
		reportBytes += encodedBytes
		reports[id] = report
	}
	// One read of the project's analyses summarizes every run in the batch.
	ids := make([]string, 0, len(reports))
	for id := range reports {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	summaries := s.rootCauseSummaries(r.Context(), projectID, ids)
	for id, report := range reports {
		report.RootCauseSummary = summaries[id]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"reports": reports,
		"errors":  errorsByID,
	})
}

func (s *Server) handleGetRunArchiveAnalysis(w http.ResponseWriter, r *http.Request) {
	currentRecord, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	page, ok := parseArchivePage(w, r)
	if !ok {
		return
	}
	filter, ok := parseTransactionEventFilter(w, r)
	if !ok {
		return
	}
	currentID := r.PathValue("id")
	currentName := currentID
	archives := s.archiveDomainService()
	currentTest, currentTestOK := archives.GetTest(currentID)
	if currentTestOK {
		currentName = currentTest.Name
	}
	currentRun, err := archiveAnalysisRunFromRecord(currentID, currentName, currentRecord, filter, &page)
	lease.Release()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read archive transactions: "+err.Error())
		return
	}

	var baselineRun *archiveAnalysisRun
	if baselineID := strings.TrimSpace(r.URL.Query().Get("baseline_id")); baselineID != "" {
		baselineTest, ok := archives.GetTest(baselineID)
		if !ok || !currentTestOK || !testsShareProject(currentTest, baselineTest) {
			writeError(w, http.StatusNotFound, "baseline test not found")
			return
		}
		baselineRecord, ok := archives.GetRunArchiveContext(r.Context(), baselineID)
		if !ok {
			writeError(w, http.StatusNotFound, "baseline archive not found")
			return
		}
		baselineLease, err := acquireArchiveMaterialized(r.Context(), baselineRecord)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to materialize baseline archive: "+err.Error())
			return
		}
		baselineName := baselineTest.Name
		run, err := archiveAnalysisRunFromRecord(baselineID, baselineName, baselineRecord, filter, nil)
		baselineLease.Release()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read baseline archive transactions: "+err.Error())
			return
		}
		baselineRun = &run
	}

	writeJSON(w, http.StatusOK, buildRunArchiveAnalysis(currentRun, baselineRun, filter, page))
}

func (s *Server) handleGetRunArchiveComparison(w http.ResponseWriter, r *http.Request) {
	currentRecord, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	if format := queryFormat(r); format != "" && format != "csv" {
		writeError(w, http.StatusBadRequest, "unsupported comparison format")
		return
	}
	breakdown := normalizeArchiveComparisonBreakdown(strings.ToLower(strings.TrimSpace(r.URL.Query().Get("breakdown"))))
	if breakdown == "" {
		writeError(w, http.StatusBadRequest, "unsupported comparison breakdown")
		return
	}
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	if comparisonIDs := strings.TrimSpace(r.URL.Query().Get("comparison_ids")); comparisonIDs != "" {
		s.handleGetRunArchiveMultiComparison(w, r, currentRecord, lease, breakdown, action, comparisonIDs)
		return
	}
	baselineID := strings.TrimSpace(r.URL.Query().Get("baseline_id"))
	if baselineID == "" {
		writeError(w, http.StatusBadRequest, "baseline_id is required")
		return
	}
	currentID := r.PathValue("id")
	archives := s.archiveDomainService()
	currentTest, currentOK := archives.GetTest(currentID)
	baselineTest, baselineOK := archives.GetTest(baselineID)
	if !currentOK || !baselineOK || !testsShareProject(currentTest, baselineTest) {
		writeError(w, http.StatusNotFound, "baseline test not found")
		return
	}
	currentRun, err := s.archiveComparisonRunFromRecord(currentID, currentTest, currentRecord, action)
	lease.Release()
	if err != nil {
		s.writeArchiveComparisonRunError(w, err)
		return
	}
	baselineRecord, ok := archives.GetRunArchiveContext(r.Context(), baselineID)
	if !ok {
		writeError(w, http.StatusNotFound, "baseline archive not found")
		return
	}
	baselineLease, err := acquireArchiveMaterialized(r.Context(), baselineRecord)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to materialize baseline archive: "+err.Error())
		return
	}
	defer baselineLease.Release()
	baselineRun, err := s.archiveComparisonRunFromRecord(baselineID, baselineTest, baselineRecord, action)
	baselineLease.Release()
	if err != nil {
		s.writeArchiveComparisonRunError(w, err)
		return
	}
	filename := "apexload-archive-comparison-" + currentID + "-" + baselineID
	if action != "" {
		filename += "-" + sanitizeFilename(action)
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+".csv\"")
	if err := writeArchiveComparisonCSV(w, breakdown,
		action,
		baselineRun.archiveComparisonRun,
		currentRun.archiveComparisonRun,
	); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to write archive comparison csv: "+err.Error())
	}
}

func (s *Server) handleGetRunArchiveMultiComparison(w http.ResponseWriter, r *http.Request, baselineRecord *storage.RunArchiveRecord, baselineLease *archiveMaterializationLease, breakdown string, action string, rawComparisonIDs string) {
	baselineID := r.PathValue("id")
	ids, ok := parseArchiveComparisonIDs(rawComparisonIDs)
	if !ok {
		writeError(w, http.StatusBadRequest, "comparison_ids contains duplicate run IDs")
		return
	}
	for _, id := range ids {
		if id == baselineID {
			writeError(w, http.StatusBadRequest, "comparison_ids must not include the baseline run")
			return
		}
	}
	totalRuns := len(ids) + 1
	if totalRuns < 2 {
		writeError(w, http.StatusBadRequest, "comparison_ids is required")
		return
	}
	if totalRuns > maxArchiveComparisonRuns {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("archive comparison supports at most %d runs", maxArchiveComparisonRuns))
		return
	}

	runs, err := s.archiveComparisonRunsFromRecords(r.Context(), baselineID, baselineRecord, baselineLease, ids, action)
	if err != nil {
		s.writeArchiveComparisonRunError(w, err)
		return
	}
	sort.SliceStable(runs, func(i, j int) bool {
		left := archiveComparisonRunStartedAt(runs[i])
		right := archiveComparisonRunStartedAt(runs[j])
		if !left.Equal(right) {
			return left.Before(right)
		}
		return runs[i].ID < runs[j].ID
	})

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	filename := "apexload-archive-comparison-" + baselineID + "-" + strconv.Itoa(len(runs)) + "-runs"
	if action != "" {
		filename += "-" + sanitizeFilename(action)
	}
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+".csv\"")
	csvRuns := make([]archiveComparisonRun, 0, len(runs))
	for _, run := range runs {
		csvRuns = append(csvRuns, run.archiveComparisonRun)
	}
	if err := writeArchiveComparisonCSV(w, breakdown, action, csvRuns...); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to write archive comparison csv: "+err.Error())
	}
}

type archiveComparisonRunWithStart struct {
	archiveComparisonRun
	startedAt time.Time
}

func parseArchiveComparisonIDs(raw string) ([]string, bool) {
	parts := strings.Split(raw, ",")
	ids := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		id := strings.TrimSpace(part)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			return nil, false
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, true
}

func (s *Server) archiveComparisonRunsFromRecords(ctx context.Context, baselineID string, baselineRecord *storage.RunArchiveRecord, baselineLease *archiveMaterializationLease, comparisonIDs []string, action string) ([]archiveComparisonRunWithStart, error) {
	archives := s.archiveDomainService()
	baselineTest, ok := archives.GetTest(baselineID)
	if !ok {
		return nil, fmt.Errorf("baseline test not found")
	}
	runs := make([]archiveComparisonRunWithStart, 0, len(comparisonIDs)+1)
	baselineRun, err := s.archiveComparisonRunFromRecord(baselineID, baselineTest, baselineRecord, action)
	baselineLease.Release()
	if err != nil {
		return nil, fmt.Errorf("failed to build baseline archive report: %w", err)
	}
	runs = append(runs, baselineRun)

	for _, id := range comparisonIDs {
		test, ok := archives.GetTest(id)
		if !ok || !testsShareProject(baselineTest, test) {
			return nil, fmt.Errorf("comparison test not found: %s", id)
		}
		record, ok := archives.GetRunArchiveContext(ctx, id)
		if !ok {
			return nil, fmt.Errorf("comparison archive not found: %s", id)
		}
		lease, err := acquireArchiveMaterialized(ctx, record)
		if err != nil {
			return nil, fmt.Errorf("failed to materialize comparison archive: %w", err)
		}
		run, err := s.archiveComparisonRunFromRecord(id, test, record, action)
		lease.Release()
		if err != nil {
			return nil, fmt.Errorf("failed to build comparison archive report: %w", err)
		}
		runs = append(runs, run)
	}
	return runs, nil
}

func testsShareProject(left *ManagedTest, right *ManagedTest) bool {
	if left == nil || right == nil {
		return false
	}
	return normalizeProjectID(left.ProjectID) == normalizeProjectID(right.ProjectID)
}

func (s *Server) archiveComparisonRunFromRecord(id string, test *ManagedTest, record *storage.RunArchiveRecord, action string) (archiveComparisonRunWithStart, error) {
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		return archiveComparisonRunWithStart{}, err
	}
	name := id
	startedAt := record.CreatedAt
	if test != nil {
		name = test.Name
		if !test.CreatedAt.IsZero() {
			startedAt = test.CreatedAt
		}
		if test.StartedAt != nil && !test.StartedAt.IsZero() {
			startedAt = *test.StartedAt
		}
	}
	if startedAt.IsZero() && report.Manifest != nil {
		startedAt = report.Manifest.CreatedAt
	}
	if startedAt.IsZero() {
		startedAt = record.CompletedAt
	}
	run := archiveComparisonRunWithStart{
		archiveComparisonRun: archiveComparisonRun{ID: id, Name: name, Report: report},
		startedAt:            startedAt,
	}
	if strings.TrimSpace(action) != "" {
		if err := applyArchiveComparisonActionScope(record, &run.archiveComparisonRun, action); err != nil {
			return archiveComparisonRunWithStart{}, err
		}
	}
	return run, nil
}

type archiveComparisonActionNotFoundError struct {
	runID  string
	action string
}

func (err archiveComparisonActionNotFoundError) Error() string {
	return fmt.Sprintf("action %q not found in run %s", err.action, err.runID)
}

func applyArchiveComparisonActionScope(record *storage.RunArchiveRecord, run *archiveComparisonRun, action string) error {
	action = strings.TrimSpace(action)
	if action == "" {
		return nil
	}
	populationStats := run.Report.ByAction
	if run.Report.MetricPopulations != nil {
		populationStats = run.Report.ByRequest
	}
	stats, ok := populationStats[action]
	if !ok {
		return archiveComparisonActionNotFoundError{runID: run.ID, action: action}
	}
	summaries, err := loadArchiveIntervalSummariesForAction(record, action)
	if err != nil {
		return err
	}
	run.Action = action
	run.ActionStats = &stats
	run.ActionSummaries = summaries
	return nil
}

func (s *Server) writeArchiveComparisonRunError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	message := err.Error()
	var actionErr archiveComparisonActionNotFoundError
	switch {
	case errors.As(err, &actionErr):
		status = http.StatusBadRequest
	case strings.Contains(message, "test not found"):
		status = http.StatusNotFound
	case strings.Contains(message, "archive not found"):
		status = http.StatusNotFound
	}
	writeError(w, status, message)
}

func archiveComparisonRunStartedAt(run archiveComparisonRunWithStart) time.Time {
	return run.startedAt
}

func (s *Server) handleGetTestHTMLReport(w http.ResponseWriter, r *http.Request) {
	extendArtifactWriteDeadline(w)
	definitionProfile, definition, hasDefinition, ok := s.reportDefinitionProfileFromQuery(w, r)
	if !ok {
		return
	}
	scope, scopeErr := parseArchiveIntervalScopeQuery(r.URL.Query())
	if scopeErr != "" {
		writeError(w, http.StatusBadRequest, scopeErr)
		return
	}
	// A definition render that places a series section reads the archive
	// series: it takes the compose slots before any of that work, as the
	// archive report route does.
	if reportRenderNeedsComposeSlots("html", hasDefinition, definitionProfile, "html") {
		releaseSlots, ok := s.acquireReportRenderSlots(w, r)
		if !ok {
			return
		}
		defer releaseSlots()
	}
	record, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build archive report: "+err.Error())
		return
	}
	if scope.active() {
		report, err = buildScopedRunArchiveReport(r.Context(), record, report, scope)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to scope archive report: "+err.Error())
			return
		}
	}
	if reportRequestNeedsIntegrity(r, definition, hasDefinition) {
		report.Integrity = verifyRunArchiveIntegrity(record, report.Manifest)
	}
	// The report is now a memory snapshot. Release before cross-run enrichment
	// so a one-archive budget cannot deadlock on its own baseline/trend read.
	lease.Release()
	selectedPopulation, ok := parseOptionalReportPopulation(w, r)
	if !ok {
		return
	}
	if selectedPopulation == "" && hasDefinition {
		selectedPopulation = definition.populationFor(report)
	}
	report.SelectedPopulation = selectedPopulation
	if !s.attachSelectedBaselineComparison(w, r, report, r.URL.Query().Get("comparison_id")) {
		return
	}
	if hasDefinition {
		s.attachReportServerSeries(r.Context(), record, report, definitionProfile)
	}
	profileID := r.URL.Query().Get("profile")
	if profileID == "" {
		profileID = "engineer"
	}
	resolved := definitionProfile
	if !hasDefinition {
		var known bool
		if resolved, known = lookupRunArchiveReportProfile(profileID); !known {
			writeError(w, http.StatusBadRequest, "failed to render archive report: "+fmt.Sprintf("unknown report profile %q", profileID))
			return
		}
	}
	// Attach the cross-run and storage-backed sections before rendering, each
	// only for profiles that display it.
	s.enrichArchiveReportForResolvedProfile(r.Context(), report, resolved)
	annotations, err := resolveReportAnnotations(s.store, report, r.PathValue("id"), resolved.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
		return
	}
	// The generator-assignment manifest powers Appendix C. It is best-effort:
	// a failure (e.g. an archived run whose live state is gone) must not block
	// the report, so the renderer degrades to an "unavailable" note on nil.
	manifest := s.reportTestManifest(r.PathValue("id"))
	if queryFormat(r) == "light_html" {
		if report.Verdict == nil && !scope.active() {
			attachReportVerdictAndSLA(report)
		}
		testID := r.PathValue("id")
		fullReportURL, _ := s.confluenceReportURL(r, testID)
		var defPtr *ReportDefinition
		if hasDefinition {
			defCopy := definition
			defPtr = &defCopy
		}
		lightHTML, lightCSP, err := renderLightDashboardHTML(report, resolved, annotations, manifest, lightDashboardRenderOptions{
			Definition:    defPtr,
			FullReportURL: fullReportURL,
		})
		if err != nil {
			writeError(w, http.StatusBadRequest, "failed to render light dashboard: "+err.Error())
			return
		}
		if hasDefinition {
			setReportNotCaptured(w, reportNotCapturedLabels(report, resolved, annotations, manifest))
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", lightCSP)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(lightHTML)
		return
	}
	html, err := renderRunArchiveHTMLReportForProfile(report, resolved, annotations, manifest)
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to render archive report: "+err.Error())
		return
	}
	if hasDefinition {
		setReportNotCaptured(w, reportNotCapturedLabels(report, resolved, annotations, manifest))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(html)
}

func (s *Server) requireRunArchive(w http.ResponseWriter, r *http.Request) (*storage.RunArchiveRecord, *archiveMaterializationLease, bool) {
	_, record, lease, ok := s.requireRunArchiveTest(w, r)
	return record, lease, ok
}

// requireRunArchiveTest is requireRunArchive for handlers that also need the
// run. The run is a summary snapshot: archive reads never need its metrics
// history.
func (s *Server) requireRunArchiveTest(w http.ResponseWriter, r *http.Request) (*ManagedTest, *storage.RunArchiveRecord, *archiveMaterializationLease, bool) {
	extendArtifactWriteDeadline(w)
	id := r.PathValue("id")
	archives := s.archiveDomainService()
	test, ok := archives.GetTestSummary(id)
	if !ok || test == nil {
		writeError(w, http.StatusNotFound, "test not found")
		return nil, nil, nil, false
	}
	record, ok := archives.GetRunArchiveContext(r.Context(), id)
	if !ok {
		writeError(w, http.StatusNotFound, "archive not found")
		return nil, nil, nil, false
	}
	lease, err := acquireArchiveMaterialized(r.Context(), record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to materialize archive: "+err.Error())
		return nil, nil, nil, false
	}
	return test, record, lease, true
}

func parseArchivePage(w http.ResponseWriter, r *http.Request) (archivePage, bool) {
	limit := 100
	offset := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > maxArchivePageLimit {
			writeError(w, http.StatusBadRequest, "invalid limit")
			return archivePage{}, false
		}
		limit = parsed
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "invalid offset")
			return archivePage{}, false
		}
		offset = parsed
	}
	return archivePage{Limit: limit, Offset: offset}, true
}

func parseArchiveSampleLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("sample_limit"))
	if raw == "" {
		return 0, true
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < minArchiveSampleLimit || parsed > maxArchiveSampleLimit {
		writeError(w, http.StatusBadRequest, "invalid sample_limit")
		return 0, false
	}
	return parsed, true
}

func parseTransactionEventFilter(w http.ResponseWriter, r *http.Request) (transactionEventFilter, bool) {
	query := r.URL.Query()
	filter := transactionEventFilter{
		ActionExact:       query.Get("action_exact"),
		GroupDimension:    query.Get("group_dimension"),
		GroupValue:        query.Get("group_value"),
		TimeToExclusive:   query.Get("time_to_exclusive") == "true",
		PropertyName:      query.Get("property_name"),
		PropertyValue:     query.Get("property_value"),
		Population:        strings.TrimSpace(query.Get("population")),
		Action:            strings.TrimSpace(query.Get("action")),
		SOAPOperation:     strings.TrimSpace(query.Get("soap_operation")),
		Group:             strings.TrimSpace(query.Get("group")),
		Region:            strings.TrimSpace(query.Get("region")),
		NetworkProfile:    strings.TrimSpace(query.Get("network_profile")),
		SourceTransaction: strings.TrimSpace(query.Get("source_transaction")),
		Hierarchy:         strings.TrimSpace(query.Get("hierarchy")),
		Phase:             strings.TrimSpace(query.Get("phase")),
		CorrelationID:     strings.TrimSpace(query.Get("correlation_id")),
		TraceID:           strings.TrimSpace(query.Get("trace_id")),
		DependencyType:    strings.TrimSpace(query.Get("dependency_type")),
		DependencyTarget:  strings.TrimSpace(query.Get("dependency_target")),
		Status:            strings.TrimSpace(query.Get("status")),
		ErrorContains:     strings.TrimSpace(query.Get("error_contains")),
	}
	actionExactNames, actionNamesErr := parseArchiveExactActionNames(query)
	if actionNamesErr != "" {
		writeError(w, http.StatusBadRequest, actionNamesErr)
		return transactionEventFilter{}, false
	}
	if len(actionExactNames) > 0 {
		filter.ActionExactNames = actionExactNames
		filter.ActionExact = actionExactNames[0]
		filter.ActionExactSet = make(map[string]struct{}, len(actionExactNames))
		for _, name := range actionExactNames {
			filter.ActionExactSet[name] = struct{}{}
		}
	}
	scope, scopeErr := parseArchiveIntervalScopeQuery(query)
	if scopeErr != "" {
		writeError(w, http.StatusBadRequest, scopeErr)
		return transactionEventFilter{}, false
	}
	filter.IntervalScopeActive = scope.active()
	filter.VUsersMin = scope.vusersMin
	filter.VUsersMax = scope.vusersMax
	filter.VUserGroups = scope.groupList
	if (filter.PropertyName == "") != (filter.PropertyValue == "") || len(filter.PropertyName) > 64 || len(filter.PropertyValue) > 64 {
		writeError(w, http.StatusBadRequest, "property filters require a bounded name and value")
		return transactionEventFilter{}, false
	}
	if filter.Population != "" && filter.Population != "action" && filter.Population != "transaction" && filter.Population != "unknown" {
		writeError(w, http.StatusBadRequest, "invalid population")
		return transactionEventFilter{}, false
	}
	if raw := query.Get("has_detail"); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid has_detail")
			return transactionEventFilter{}, false
		}
		filter.HasDetail = &parsed
	}
	if raw := query.Get("success"); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid success")
			return transactionEventFilter{}, false
		}
		filter.Success = &parsed
	}
	if raw := query.Get("time_from"); raw != "" {
		parsed, err := parseArchiveFilterTime(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid time_from")
			return transactionEventFilter{}, false
		}
		filter.TimeFrom = &parsed
	}
	if raw := query.Get("time_to"); raw != "" {
		parsed, err := parseArchiveFilterTime(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid time_to")
			return transactionEventFilter{}, false
		}
		filter.TimeTo = &parsed
	}
	if !scope.from.IsZero() {
		fromUTC := scope.from.UTC()
		if filter.TimeFrom == nil || fromUTC.After(*filter.TimeFrom) {
			filter.TimeFrom = &fromUTC
		}
	}
	if !scope.to.IsZero() {
		toUTC := scope.to.UTC()
		if filter.TimeTo == nil || toUTC.Before(*filter.TimeTo) {
			filter.TimeTo = &toUTC
		}
	}
	if filter.TimeFrom != nil && filter.TimeTo != nil && filter.TimeFrom.After(*filter.TimeTo) {
		writeError(w, http.StatusBadRequest, "time_from cannot be after time_to")
		return transactionEventFilter{}, false
	}

	var ok bool
	if filter.MinDurationMs, ok = parseOptionalFloatQuery(w, r, "min_duration_ms"); !ok {
		return transactionEventFilter{}, false
	}
	if filter.MaxDurationMs, ok = parseOptionalFloatQuery(w, r, "max_duration_ms"); !ok {
		return transactionEventFilter{}, false
	}
	if filter.MinDurationMs != nil && filter.MaxDurationMs != nil && *filter.MinDurationMs > *filter.MaxDurationMs {
		writeError(w, http.StatusBadRequest, "min_duration_ms cannot be greater than max_duration_ms")
		return transactionEventFilter{}, false
	}
	if filter.MinBytes, ok = parseOptionalInt64Query(w, r, "min_bytes"); !ok {
		return transactionEventFilter{}, false
	}
	if filter.MaxBytes, ok = parseOptionalInt64Query(w, r, "max_bytes"); !ok {
		return transactionEventFilter{}, false
	}
	if filter.MinBytes != nil && filter.MaxBytes != nil && *filter.MinBytes > *filter.MaxBytes {
		writeError(w, http.StatusBadRequest, "min_bytes cannot be greater than max_bytes")
		return transactionEventFilter{}, false
	}

	if raw := strings.TrimSpace(query.Get("sort_by")); raw != "" {
		switch raw {
		case "time", "status", "duration", "bytes", "error":
			filter.SortBy = raw
		default:
			writeError(w, http.StatusBadRequest, "invalid sort_by")
			return transactionEventFilter{}, false
		}
		sortDir := strings.ToLower(strings.TrimSpace(query.Get("sort_dir")))
		switch sortDir {
		case "", "asc":
			filter.SortDir = "asc"
		case "desc":
			filter.SortDir = "desc"
		default:
			writeError(w, http.StatusBadRequest, "invalid sort_dir")
			return transactionEventFilter{}, false
		}
	}
	if filter.GroupDimension != "" || filter.GroupValue != "" {
		switch filter.GroupDimension {
		case "region", "dependency", "network_profile", "hierarchy", "phase":
		default:
			writeError(w, 400, "invalid exact group dimension")
			return transactionEventFilter{}, false
		}
		if filter.GroupValue == "" || len(filter.GroupValue) > 256 {
			writeError(w, 400, "invalid exact group identity")
			return transactionEventFilter{}, false
		}
	}

	return filter, true
}

func parseOptionalFloatQuery(w http.ResponseWriter, r *http.Request, name string) (*float64, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return nil, true
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || parsed < 0 {
		writeError(w, http.StatusBadRequest, "invalid "+name)
		return nil, false
	}
	return &parsed, true
}

func parseOptionalInt64Query(w http.ResponseWriter, r *http.Request, name string) (*int64, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return nil, true
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || parsed < 0 {
		writeError(w, http.StatusBadRequest, "invalid "+name)
		return nil, false
	}
	return &parsed, true
}

func parseArchiveFilterTime(raw string) (time.Time, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return time.Time{}, fmt.Errorf("empty time")
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported time format")
}

func artifactContentType(name string) string {
	switch filepath.Ext(name) {
	case ".json", ".jsonl":
		return "application/x-ndjson"
	case ".parquet":
		return "application/octet-stream"
	default:
		return "application/octet-stream"
	}
}
