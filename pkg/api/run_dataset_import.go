package api

import (
	"archive/zip"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/internal/zipbounds"
	"github.com/jasonczech/apexload/pkg/refkey"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	defaultRunDatasetImportMaxBytes    = int64(512 << 20)
	runDatasetMultipartOverheadBytes   = int64(32 << 20)
	runDatasetImportMaxBodyBytes       = defaultRunDatasetImportMaxBytes + runDatasetMultipartOverheadBytes
	maxRunDatasetEnvelopeBytes         = int64(256 << 20)
	maxRunDatasetEntries               = 4_096
	maxRunDatasetCentralDirectoryBytes = 8 << 20
	maxRunDatasetEntryNameBytes        = 1 << 10
	maxRunDatasetEntryExtraBytes       = 4 << 10
	maxRunDatasetEntryCommentBytes     = 1 << 10
)

func runDatasetImportAccess() accessRequirement {
	req := withServiceAccountScope(editorImportAccess(resolveProjectIDFromQuery, runDatasetImportRequestMaxBodyBytes()), "results:write")
	req.NonMultipartMaxBodyBytes = defaultMaxRequestBodyBytes
	return req
}

func runDatasetImportMaxBytes() int64 {
	raw := strings.TrimSpace(os.Getenv("APEXLOAD_RUN_DATASET_IMPORT_MAX_BYTES"))
	if raw == "" {
		return defaultRunDatasetImportMaxBytes
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return defaultRunDatasetImportMaxBytes
	}
	return value
}

func runDatasetImportRequestMaxBodyBytes() int64 {
	limit := runDatasetImportMaxBytes()
	if limit > int64(^uint64(0)>>1)-runDatasetMultipartOverheadBytes {
		return int64(^uint64(0) >> 1)
	}
	return limit + runDatasetMultipartOverheadBytes
}

func runDatasetImportMaxUncompressedBytes(uploadLimit int64) int64 {
	if uploadLimit <= 0 {
		uploadLimit = defaultRunDatasetImportMaxBytes
	}
	const maxInt64 = int64(^uint64(0) >> 1)
	if uploadLimit > maxInt64/4 {
		return maxInt64
	}
	limit := uploadLimit * 4
	if limit < 16<<20 {
		limit = 16 << 20
	}
	return limit
}

type runDatasetUploadInput struct {
	ZipPath       string
	SizeBytes     int64
	ProjectID     string
	ApplicationID string
	ReleaseID     string
	Name          string
}

type runDatasetHTTPStatusError struct {
	Status int
	Err    error
}

func (e runDatasetHTTPStatusError) Error() string {
	return e.Err.Error()
}

func (e runDatasetHTTPStatusError) Unwrap() error {
	return e.Err
}

func (s *Server) handleImportRunDataset(w http.ResponseWriter, r *http.Request) {
	clearArchiveWriteDeadline(w)
	if !s.requirePrimaryExecutionLeader(w) {
		return
	}
	leaseTerm, leaseErr := s.runner.captureExecutionLeaseTerm()
	if leaseErr != nil {
		// The leader gate above passed, but this replica holds no execution
		// term (it stepped down meanwhile): the same retryable refusal.
		writeNotExecutionLeader(w, "", leaseErr)
		return
	}

	upload, cleanupUpload, err := readRunDatasetImportRequest(r)
	if cleanupUpload != nil {
		defer cleanupUpload()
	}
	if err != nil {
		var statusErr runDatasetHTTPStatusError
		if errors.As(err, &statusErr) && statusErr.Status > 0 {
			writeError(w, statusErr.Status, statusErr.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	resp, statusCode, importErr := s.importRunDatasetZip(r, upload, leaseTerm)
	if importErr != nil {
		if errors.Is(importErr, errNotExecutionLeader) {
			writeNotExecutionLeader(w, "", importErr)
			return
		}
		if statusCode <= 0 {
			statusCode = http.StatusBadRequest
		}
		writeError(w, statusCode, importErr.Error())
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func readRunDatasetImportRequest(r *http.Request) (*runDatasetUploadInput, func(), error) {
	originalBody := r.Body
	uploadLimit := runDatasetImportMaxBytes()
	requestLimit := runDatasetImportRequestMaxBodyBytes()
	r.Body = &libraryArchiveRequestBody{
		Reader: &libraryArchiveRequestReader{reader: originalBody, remaining: requestLimit},
		Closer: originalBody,
	}
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: fmt.Errorf("invalid multipart dataset import: %w", err)}
	}
	out := &runDatasetUploadInput{
		ProjectID: strings.TrimSpace(r.URL.Query().Get("project_id")),
	}
	var (
		fileSeen        bool
		projectSeen     bool
		applicationSeen bool
		releaseSeen     bool
		nameSeen        bool
	)
	cleanup := func() {
		if out.ZipPath != "" {
			_ = os.Remove(out.ZipPath)
		}
	}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			cleanup()
			if isRunDatasetRequestTooLargeError(err) {
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: err}
			}
			return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: err}
		}
		switch part.FormName() {
		case "file", "archive":
			if fileSeen {
				_ = part.Close()
				cleanup()
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: fmt.Errorf("duplicate dataset file part")}
			}
			fileSeen = true
			tmp, err := os.CreateTemp("", "apexload-run-dataset-*.zip")
			if err != nil {
				_ = part.Close()
				cleanup()
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusInternalServerError, Err: fmt.Errorf("stage uploaded dataset: %w", err)}
			}
			out.ZipPath = tmp.Name()
			written, copyErr := copyWithMaxBytes(tmp, part, uploadLimit)
			closeTmpErr := tmp.Close()
			closePartErr := part.Close()
			out.SizeBytes = written
			if copyErr != nil {
				cleanup()
				if isRunDatasetRequestTooLargeError(copyErr) {
					return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: copyErr}
				}
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: fmt.Errorf("read dataset upload: %w", copyErr)}
			}
			if closeTmpErr != nil {
				cleanup()
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusInternalServerError, Err: closeTmpErr}
			}
			if closePartErr != nil {
				cleanup()
				if isRunDatasetRequestTooLargeError(closePartErr) {
					return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: closePartErr}
				}
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: closePartErr}
			}
		case "project_id":
			if projectSeen {
				_ = part.Close()
				cleanup()
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: fmt.Errorf("duplicate project_id part")}
			}
			projectSeen = true
			data, readErr := io.ReadAll(io.LimitReader(part, 4096))
			closeErr := part.Close()
			if readErr != nil {
				cleanup()
				if isRunDatasetRequestTooLargeError(readErr) {
					return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: readErr}
				}
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: readErr}
			}
			if closeErr != nil {
				cleanup()
				if isRunDatasetRequestTooLargeError(closeErr) {
					return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: closeErr}
				}
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: closeErr}
			}
			formProject := strings.TrimSpace(string(data))
			switch {
			case out.ProjectID == "":
				out.ProjectID = formProject
			case formProject != "" && normalizeProjectID(formProject) != normalizeProjectID(out.ProjectID):
				cleanup()
				return nil, nil, runDatasetHTTPStatusError{
					Status: http.StatusBadRequest,
					Err:    fmt.Errorf("project_id form field %q does not match authorized project_id query parameter %q", formProject, out.ProjectID),
				}
			}
		case "application_id":
			if applicationSeen {
				_ = part.Close()
				cleanup()
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: fmt.Errorf("duplicate application_id part")}
			}
			applicationSeen = true
			data, readErr := io.ReadAll(io.LimitReader(part, 4096))
			closeErr := part.Close()
			if readErr != nil {
				cleanup()
				if isRunDatasetRequestTooLargeError(readErr) {
					return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: readErr}
				}
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: readErr}
			}
			if closeErr != nil {
				cleanup()
				if isRunDatasetRequestTooLargeError(closeErr) {
					return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: closeErr}
				}
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: closeErr}
			}
			out.ApplicationID = strings.TrimSpace(string(data))
		case "release_id":
			if releaseSeen {
				_ = part.Close()
				cleanup()
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: fmt.Errorf("duplicate release_id part")}
			}
			releaseSeen = true
			data, readErr := io.ReadAll(io.LimitReader(part, 4096))
			closeErr := part.Close()
			if readErr != nil {
				cleanup()
				if isRunDatasetRequestTooLargeError(readErr) {
					return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: readErr}
				}
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: readErr}
			}
			if closeErr != nil {
				cleanup()
				if isRunDatasetRequestTooLargeError(closeErr) {
					return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: closeErr}
				}
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: closeErr}
			}
			out.ReleaseID = strings.TrimSpace(string(data))
		case "name":
			if nameSeen {
				_ = part.Close()
				cleanup()
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: fmt.Errorf("duplicate name part")}
			}
			nameSeen = true
			data, readErr := io.ReadAll(io.LimitReader(part, 4096))
			closeErr := part.Close()
			if readErr != nil {
				cleanup()
				if isRunDatasetRequestTooLargeError(readErr) {
					return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: readErr}
				}
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: readErr}
			}
			if closeErr != nil {
				cleanup()
				if isRunDatasetRequestTooLargeError(closeErr) {
					return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: closeErr}
				}
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: closeErr}
			}
			out.Name = strings.TrimSpace(string(data))
		default:
			_, drainErr := io.Copy(io.Discard, io.LimitReader(part, 64*1024))
			closeErr := part.Close()
			if drainErr != nil && isRunDatasetRequestTooLargeError(drainErr) {
				cleanup()
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: drainErr}
			}
			if closeErr != nil && isRunDatasetRequestTooLargeError(closeErr) {
				cleanup()
				return nil, nil, runDatasetHTTPStatusError{Status: http.StatusRequestEntityTooLarge, Err: closeErr}
			}
		}
	}
	if !fileSeen || out.ZipPath == "" || out.SizeBytes == 0 {
		cleanup()
		return nil, nil, runDatasetHTTPStatusError{Status: http.StatusBadRequest, Err: fmt.Errorf("multipart file field containing a dataset zip is required")}
	}
	return out, cleanup, nil
}

func (s *Server) importRunDatasetZip(r *http.Request, upload *runDatasetUploadInput, leaseTerm executionLeaseTerm) (*RunDatasetImportResponse, int, error) {
	if upload == nil {
		return nil, http.StatusBadRequest, fmt.Errorf("dataset upload is required")
	}
	targetProjectID := normalizeProjectID(upload.ProjectID)
	applicationID, releaseID, statusCode, err := s.validateRunDatasetImportPlacement(targetProjectID, upload.ApplicationID, upload.ReleaseID)
	if err != nil {
		return nil, statusCode, err
	}

	stagingDir, err := os.MkdirTemp("", "apexload-run-dataset-staging-*")
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("create import staging directory: %w", err)
	}
	defer os.RemoveAll(stagingDir)

	maxUncompressed := runDatasetImportMaxUncompressedBytes(runDatasetImportMaxBytes())
	if err := extractRunDatasetZip(upload.ZipPath, stagingDir, maxUncompressed); err != nil {
		return nil, http.StatusBadRequest, err
	}

	envelope, envelopeFormat, err := consumeRunDatasetEnvelope(stagingDir, runDatasetEnvelopeMaxBytes(maxUncompressed))
	if err != nil {
		return nil, http.StatusBadRequest, err
	}

	manifestPath := filepath.Join(stagingDir, runArchiveManifestFileName)
	rawOriginalManifest, err := readStagingArchiveJSONLimited(r.Context(), manifestPath, runArchiveManifestFileName, maxArchiveManifestDownloadBytes)
	if err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("read %s: %w", runArchiveManifestFileName, err)
	}
	originalManifestSHA256 := sha256BytesHex(rawOriginalManifest)
	manifest, err := loadRunArchiveManifest(manifestPath)
	if err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("invalid archive manifest: %w", err)
	}
	var expectedManifestSHA256 string
	if envelope != nil && envelope.Test != nil && envelope.Test.Archive != nil {
		expectedManifestSHA256 = strings.TrimPrefix(strings.TrimSpace(envelope.Test.Archive.ManifestSHA256), "sha256:")
	}
	if envelope != nil && expectedManifestSHA256 == "" {
		return nil, http.StatusBadRequest, fmt.Errorf("%s is missing archive manifest_sha256", runDatasetFileName)
	}
	declaredArtifacts, err := validateStagingArchiveContents(stagingDir, manifest, originalManifestSHA256, expectedManifestSHA256)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}

	originalEvidenceDigest, _ := rcaEvidenceDigestsOf(manifest)
	importedFrom := buildImportedFromProvenance(r, s, envelope, manifest, envelopeFormat)

	newTestID := uuid.NewString()
	if err := validateArchiveRunID(newTestID); err != nil {
		return nil, http.StatusInternalServerError, err
	}
	newRunIncarnation := uuid.NewString()
	createdAt := resolveImportedCreatedAt(envelope, manifest)
	refKey, err := s.allocateImportedRunRefKey(createdAt, importedFrom.SourceRefKey)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("allocate run reference key: %w", err)
	}

	candidate, finalInitialProv := buildImportedManagedTest(
		newTestID,
		refKey,
		newRunIncarnation,
		createdAt,
		targetProjectID,
		applicationID,
		releaseID,
		upload.Name,
		envelope,
		manifest,
		importedFrom,
	)

	rebindImportedArchiveManifest(manifest, candidate, finalInitialProv, importedFrom)
	if err := rebindImportedTestManifestFile(stagingDir, manifest, candidate); err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("update %s: %w", manifest.TestManifestFile, err)
	}
	if err := rebindImportedTelemetryEvidenceFiles(stagingDir, manifest, candidate); err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("update %s: %w", telemetryEvidenceFileName, err)
	}
	if err := rebuildImportedArchiveParquets(stagingDir, manifest); err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("rebuild archive parquet tables: %w", err)
	}
	if err := updateRunArchiveArtifactIntegrity(stagingDir, manifest); err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("recompute archive integrity hashes: %w", err)
	}

	updatedManifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("encode updated archive manifest: %w", err)
	}
	if err := writeArchiveArtifactDurableWithWriter(stagingDir, runArchiveManifestFileName, updatedManifestBytes, 0o644, func(file *os.File, data []byte) (int, error) {
		return file.Write(data)
	}, nil); err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("write updated archive manifest: %w", err)
	}
	newManifestSHA256 := sha256BytesHex(updatedManifestBytes)
	newEvidenceDigest, _ := rcaEvidenceDigest(manifest)

	finalArchiveNames, err := materializationArtifactNames(manifest)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("collect final archive artifacts: %w", err)
	}
	_ = declaredArtifacts
	filesToStage := append([]string{runArchiveManifestFileName}, finalArchiveNames...)

	backend := currentArchiveBackend()
	rootDir, err := resolveArchiveDirectoryRoot(resolveArchiveRoot(), true)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("prepare archive root: %w", err)
	}
	archiveDir, err := ensureArchiveRelativeDirectory(rootDir, newTestID, 0o755)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("create final archive directory: %w", err)
	}
	committedArchive := false
	defer func() {
		if !committedArchive {
			_ = os.RemoveAll(archiveDir)
		}
	}()

	if err := copyVerifiedStagingArtifacts(stagingDir, archiveDir, filesToStage); err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("install archive artifacts: %w", err)
	}

	completedAt := manifest.CompletedAt.UTC().Truncate(time.Microsecond)
	if completedAt.IsZero() && candidate.EndedAt != nil {
		completedAt = candidate.EndedAt.UTC().Truncate(time.Microsecond)
	}
	if completedAt.IsZero() {
		completedAt = time.Now().UTC().Truncate(time.Microsecond)
	}
	archiveRecord := &storage.RunArchiveRecord{
		TestID:               newTestID,
		RunIncarnation:       newRunIncarnation,
		ExecutionGeneration:  0,
		RefKey:               refKey,
		SchemaVersion:        manifest.SchemaVersion,
		ArchiveBackend:       backend.Backend,
		ArchivePath:          archiveDir,
		ManifestPath:         filepath.Join(archiveDir, runArchiveManifestFileName),
		ManifestSHA256:       newManifestSHA256,
		ArchiveURI:           backend.runURI(newTestID),
		ManifestURI:          backend.manifestURI(newTestID),
		TransactionCount:     manifest.TransactionCount,
		ResourceSampleCount:  manifest.ResourceSampleCount,
		IntervalSummaryCount: manifest.IntervalSummaryCount,
		CreatedAt:            createdAt,
		CompletedAt:          completedAt,
	}
	if s.runner != nil {
		archiveRecord.TrendPointJSON = computeImportedArchiveTrendPointJSON(candidate, archiveRecord, archiveDir)
	}
	if archiveRecordBackend(archiveRecord) != archiveBackendFilesystem {
		if err := bindArchiveRecordToFinalizationVersion(archiveRecord, newRunIncarnation); err != nil {
			return nil, http.StatusInternalServerError, fmt.Errorf("bind object archive version: %w", err)
		}
		if err := publishRunArchive(r.Context(), archiveRecord); err != nil {
			_ = deleteArchiveBackendObjects(context.Background(), archiveRecord)
			return nil, http.StatusInternalServerError, fmt.Errorf("publish imported archive to object backend: %w", err)
		}
	}

	if err := s.runner.saveNewManagedTestRecordWithTerm(candidate, leaseTerm); err != nil {
		if archiveRecordBackend(archiveRecord) != archiveBackendFilesystem {
			_ = deleteArchiveBackendObjects(context.Background(), archiveRecord)
		}
		if errors.Is(err, errNotExecutionLeader) {
			// handleImportRunDataset answers it with writeNotExecutionLeader.
			return nil, 0, err
		}
		return nil, http.StatusInternalServerError, fmt.Errorf("persist imported test record: %w", err)
	}

	rollbackDurableTest := func() {
		if _, delErr := s.runner.deleteStoredTest(candidate.ID); delErr != nil {
			slog.Warn("failed to roll back imported test row after archive error", "test_id", candidate.ID, "error", delErr)
		}
		if archiveRecordBackend(archiveRecord) != archiveBackendFilesystem {
			if objErr := deleteArchiveBackendObjects(context.Background(), archiveRecord); objErr != nil {
				slog.Warn("failed to roll back imported archive objects", "test_id", candidate.ID, "error", objErr)
			}
		}
	}

	if err := s.persistImportedRunArchiveRecord(archiveRecord); err != nil {
		rollbackDurableTest()
		return nil, http.StatusInternalServerError, fmt.Errorf("persist imported archive catalog: %w", err)
	}

	committedArchive = true
	warnings := s.restoreImportedRunDatasetCompanions(
		r.Context(),
		candidate,
		envelope,
		originalManifestSHA256,
		originalEvidenceDigest,
		newManifestSHA256,
		newEvidenceDigest,
	)

	maskedTest := s.installImportedManagedTest(candidate, archiveRecord)
	s.recordAuditEvent(r, "test.dataset.import", "success", "test", candidate.ID, targetProjectID, map[string]any{
		"source_test_id":    importedFrom.SourceTestID,
		"source_ref_key":    importedFrom.SourceRefKey,
		"source_project_id": importedFrom.SourceProjectID,
		"source_domain_id":  importedFrom.SourceDomainID,
		"format":            importedFrom.Format,
		"ref_key":           candidate.RefKey,
		"warnings":          len(warnings),
	})

	return &RunDatasetImportResponse{
		Test:         maskedTest,
		ImportedFrom: cloneRunArchiveImportProvenance(importedFrom),
		Warnings:     warnings,
	}, http.StatusCreated, nil
}

func (s *Server) validateRunDatasetImportPlacement(projectID, applicationID, releaseID string) (string, string, int, error) {
	projectID = normalizeProjectID(projectID)
	applicationID = strings.TrimSpace(applicationID)
	releaseID = strings.TrimSpace(releaseID)
	if (applicationID == "") != (releaseID == "") {
		return "", "", http.StatusBadRequest, fmt.Errorf("application_id and release_id must be provided together")
	}
	if s.store != nil {
		project, err := s.store.GetProject(projectID)
		if err != nil || project == nil {
			return "", "", http.StatusNotFound, fmt.Errorf("project %q not found", projectID)
		}
		if applicationID != "" {
			app, err := s.store.GetApplication(applicationID)
			if err != nil || app == nil {
				return "", "", http.StatusNotFound, fmt.Errorf("application %q not found", applicationID)
			}
			if normalizeProjectID(app.ProjectID) != projectID {
				return "", "", http.StatusBadRequest, fmt.Errorf("application %q does not belong to project %q", applicationID, projectID)
			}
			release, err := s.store.GetRelease(releaseID)
			if err != nil || release == nil {
				return "", "", http.StatusNotFound, fmt.Errorf("release %q not found", releaseID)
			}
			relProjectID, _, relAppID, err := s.releaseContext(releaseID)
			if err != nil {
				return "", "", http.StatusNotFound, fmt.Errorf("release %q not found", releaseID)
			}
			if normalizeProjectID(relProjectID) != projectID || strings.TrimSpace(relAppID) != applicationID {
				return "", "", http.StatusBadRequest, fmt.Errorf("release %q does not belong to application %q in project %q", releaseID, applicationID, projectID)
			}
			if release.ArchivedAt != nil && !release.ArchivedAt.IsZero() {
				return "", "", http.StatusConflict, fmt.Errorf("target release %q is archived", releaseID)
			}
		}
	}
	return applicationID, releaseID, http.StatusOK, nil
}

func extractRunDatasetZip(zipPath, destination string, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = defaultRunDatasetImportMaxBytes * 4
	}
	if err := zipbounds.ValidateFile(zipPath, zipbounds.Limits{
		MaxArchiveBytes:          maxBytes,
		MaxEntries:               maxRunDatasetEntries,
		MaxCentralDirectoryBytes: maxRunDatasetCentralDirectoryBytes,
		MaxNameBytes:             maxRunDatasetEntryNameBytes,
		MaxExtraBytes:            maxRunDatasetEntryExtraBytes,
		MaxCommentBytes:          maxRunDatasetEntryCommentBytes,
	}); err != nil {
		return fmt.Errorf("validate dataset zip structure: %w", err)
	}
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("open dataset zip: %w", err)
	}
	defer reader.Close()
	if len(reader.File) > maxRunDatasetEntries {
		return fmt.Errorf("dataset archive contains %d entries, limit is %d", len(reader.File), maxRunDatasetEntries)
	}
	absDest, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDest, 0o700); err != nil {
		return err
	}
	var total int64
	seen := make(map[string]struct{}, len(reader.File))
	for _, entry := range reader.File {
		mode := entry.Mode()
		if mode&os.ModeSymlink != 0 {
			return fmt.Errorf("dataset archive contains symbolic link %q", entry.Name)
		}
		if strings.Contains(entry.Name, "\\") || strings.Contains(entry.Name, "\x00") || strings.HasPrefix(entry.Name, "/") {
			return fmt.Errorf("dataset archive contains unsafe path %q", entry.Name)
		}
		cleanName := filepath.Clean(entry.Name)
		if cleanName == "." || cleanName == ".." || strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) || filepath.IsAbs(cleanName) {
			return fmt.Errorf("dataset archive contains unsafe path %q", entry.Name)
		}
		if _, dup := seen[cleanName]; dup {
			return fmt.Errorf("dataset archive contains duplicate path %q", entry.Name)
		}
		seen[cleanName] = struct{}{}
		target := filepath.Join(absDest, cleanName)
		rel, relErr := filepath.Rel(absDest, target)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("dataset archive escapes staging directory: %q", entry.Name)
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			continue
		}
		if !mode.IsRegular() && mode != 0 {
			return fmt.Errorf("dataset archive contains non-regular entry %q", entry.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		src, err := entry.Open()
		if err != nil {
			return err
		}
		dst, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			_ = src.Close()
			return err
		}
		remaining := maxBytes - total
		if remaining <= 0 {
			_ = dst.Close()
			_ = src.Close()
			return fmt.Errorf("dataset uncompressed payload exceeds limit of %d bytes", maxBytes)
		}
		written, copyErr := copyWithMaxBytes(dst, src, remaining)
		closeDstErr := dst.Close()
		closeSrcErr := src.Close()
		total += written
		if copyErr != nil {
			return copyErr
		}
		if closeDstErr != nil {
			return closeDstErr
		}
		if closeSrcErr != nil {
			return closeSrcErr
		}
	}
	return nil
}

func runDatasetEnvelopeMaxBytes(maxUncompressed int64) int64 {
	limit := maxRunDatasetEnvelopeBytes
	if maxUncompressed > 0 && maxUncompressed < limit {
		limit = maxUncompressed
	}
	return limit
}

func readStagingArchiveJSONLimited(ctx context.Context, targetPath, logicalName string, limit int64) ([]byte, error) {
	info, err := os.Lstat(targetPath)
	if err == nil && info.Mode().IsRegular() && info.Size() > limit {
		return nil, fmt.Errorf("archive entry %s (%d bytes) exceeds %d bytes", logicalName, info.Size(), limit)
	}
	data, err := readLocalFileLimitedContext(ctx, targetPath, limit)
	if err != nil {
		// Replace temp staging paths so client-facing errors name the archive entry rather than /[REDACTED].json.
		replaced := strings.ReplaceAll(err.Error(), targetPath, logicalName)
		if replaced != err.Error() {
			return nil, errors.New(replaced)
		}
		return nil, err
	}
	return data, nil
}

func consumeRunDatasetEnvelope(stagingDir string, maxEnvelopeBytes int64) (*RunDatasetEnvelope, string, error) {
	if maxEnvelopeBytes <= 0 {
		maxEnvelopeBytes = maxRunDatasetEnvelopeBytes
	}
	datasetPath := filepath.Join(stagingDir, runDatasetFileName)
	info, err := os.Lstat(datasetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "legacy_archive_zip", nil
		}
		return nil, "", fmt.Errorf("inspect %s: %w", runDatasetFileName, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%s must be a regular file", runDatasetFileName)
	}
	raw, err := readStagingArchiveJSONLimited(context.Background(), datasetPath, runDatasetFileName, maxEnvelopeBytes)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", runDatasetFileName, err)
	}
	if err := os.Remove(datasetPath); err != nil {
		return nil, "", fmt.Errorf("remove %s from staging archive: %w", runDatasetFileName, err)
	}
	var env RunDatasetEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, "", fmt.Errorf("decode %s: %w", runDatasetFileName, err)
	}
	if strings.TrimSpace(env.Format) != runDatasetFormat {
		return nil, "", fmt.Errorf("unsupported dataset format %q", env.Format)
	}
	if env.SchemaVersion != runDatasetSchemaVersion {
		return nil, "", fmt.Errorf("unsupported dataset schema_version %d", env.SchemaVersion)
	}
	if env.Test == nil {
		return nil, "", fmt.Errorf("%s is missing test metadata", runDatasetFileName)
	}
	return &env, runDatasetFormat, nil
}

func isRunDatasetRequestTooLargeError(err error) bool {
	if err == nil {
		return false
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "exceeds maximum size") ||
		strings.Contains(msg, "exceeds total request limit") ||
		strings.Contains(msg, "request body too large")
}

func validateStagingArchiveContents(stagingDir string, manifest *RunArchiveManifest, actualManifestSHA256, expectedManifestSHA256 string) ([]string, error) {
	if manifest == nil {
		return nil, fmt.Errorf("archive manifest is required")
	}
	if expectedManifestSHA256 != "" {
		if len(expectedManifestSHA256) != 64 {
			return nil, fmt.Errorf("invalid exported archive manifest sha256")
		}
		if _, err := hex.DecodeString(expectedManifestSHA256); err != nil {
			return nil, fmt.Errorf("invalid exported archive manifest sha256")
		}
		if !strings.EqualFold(actualManifestSHA256, expectedManifestSHA256) {
			return nil, fmt.Errorf("archive manifest sha256 does not match exported dataset metadata")
		}
	}
	if len(manifest.Artifacts) == 0 {
		return nil, fmt.Errorf("archive manifest contains no per-artifact SHA-256 entries")
	}
	recorded := make(map[string]struct{}, len(manifest.Artifacts))
	for _, artifact := range manifest.Artifacts {
		name, normErr := normalizeArchiveArtifactName(artifact.Name)
		if normErr != nil {
			return nil, fmt.Errorf("archive manifest contains invalid artifact entry %q: %w", artifact.Name, normErr)
		}
		if strings.TrimSpace(artifact.SHA256) == "" {
			return nil, fmt.Errorf("archive manifest artifact %q has no SHA-256", name)
		}
		if _, duplicate := recorded[name]; duplicate {
			return nil, fmt.Errorf("archive manifest contains duplicate artifact entry %q", name)
		}
		recorded[name] = struct{}{}
	}
	referenced, refErr := archiveManifestArtifactNames(manifest)
	if refErr != nil {
		return nil, fmt.Errorf("invalid archive manifest artifacts: %w", refErr)
	}
	for name := range referenced {
		if name == runArchiveManifestFileName {
			continue
		}
		if _, ok := recorded[name]; !ok {
			return nil, fmt.Errorf("archive manifest does not provide a SHA-256 entry for %q", name)
		}
	}
	declared, err := materializationArtifactNames(manifest)
	if err != nil {
		return nil, fmt.Errorf("invalid archive manifest artifacts: %w", err)
	}
	allowed := make(map[string]struct{}, len(declared)+1)
	allowed[runArchiveManifestFileName] = struct{}{}
	for _, name := range declared {
		allowed[name] = struct{}{}
	}
	err = filepath.WalkDir(stagingDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == stagingDir {
			return nil
		}
		rel, err := filepath.Rel(stagingDir, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive contains symbolic link %q", relSlash)
		}
		if entry.IsDir() {
			return nil
		}
		if _, ok := allowed[relSlash]; !ok {
			return fmt.Errorf("archive contains undeclared file %q", relSlash)
		}
		if relSlash != runArchiveManifestFileName {
			if _, ok := recorded[relSlash]; !ok {
				return fmt.Errorf("archive contains unhashed artifact %q", relSlash)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, name := range declared {
		if name != runArchiveManifestFileName {
			if _, ok := recorded[name]; !ok {
				return nil, fmt.Errorf("archive manifest does not provide a SHA-256 entry for %q", name)
			}
		}
		info, statErr := os.Lstat(filepath.Join(stagingDir, name))
		if statErr != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("declared archive artifact %q is missing or invalid", name)
		}
	}

	report := verifyRunArchiveIntegrity(&storage.RunArchiveRecord{
		TestID:         manifest.TestID,
		ArchivePath:    stagingDir,
		ManifestPath:   filepath.Join(stagingDir, runArchiveManifestFileName),
		ManifestSHA256: expectedManifestSHA256,
	}, manifest)
	if report == nil {
		return nil, fmt.Errorf("failed to verify archive integrity")
	}
	if !report.Verified {
		return nil, fmt.Errorf("archive integrity check failed (%s): %s", report.Status, report.Summary)
	}
	return declared, nil
}

func buildImportedFromProvenance(r *http.Request, s *Server, envelope *RunDatasetEnvelope, manifest *RunArchiveManifest, format string) *RunArchiveImportProvenance {
	_, actorSubject, actorDisplay := s.resolveAuditActor(r)
	importedBy := firstNonEmpty(strings.TrimSpace(actorDisplay), strings.TrimSpace(actorSubject))
	out := &RunArchiveImportProvenance{
		ImportedAt: time.Now().UTC().Truncate(time.Microsecond),
		ImportedBy: importedBy,
		Format:     format,
	}
	if envelope != nil {
		if !envelope.ExportedAt.IsZero() {
			exported := envelope.ExportedAt.UTC().Truncate(time.Microsecond)
			out.ExportedAt = &exported
		}
		out.SourceTestID = firstNonEmpty(strings.TrimSpace(envelope.Source.TestID), strings.TrimSpace(envelope.Test.ID), strings.TrimSpace(manifest.TestID))
		out.SourceRefKey = firstNonEmpty(strings.TrimSpace(envelope.Source.RefKey), strings.TrimSpace(envelope.Test.RefKey))
		out.SourceProjectID = firstNonEmpty(strings.TrimSpace(envelope.Source.ProjectID), strings.TrimSpace(envelope.Test.ProjectID), strings.TrimSpace(manifest.Provenance.ProjectID))
		out.SourceProjectName = strings.TrimSpace(envelope.Source.ProjectName)
		out.SourceDomainID = strings.TrimSpace(envelope.Source.DomainID)
		out.SourceDomainName = strings.TrimSpace(envelope.Source.DomainName)
		out.SourceApplicationName = strings.TrimSpace(envelope.Source.ApplicationName)
		out.SourceReleaseName = strings.TrimSpace(envelope.Source.ReleaseName)
		out.SourceInstanceVersion = strings.TrimSpace(envelope.Source.InstanceVersion)
		return out
	}
	if manifest != nil {
		out.SourceTestID = strings.TrimSpace(manifest.TestID)
		out.SourceProjectID = strings.TrimSpace(manifest.Provenance.ProjectID)
	}
	return out
}

func resolveImportedCreatedAt(envelope *RunDatasetEnvelope, manifest *RunArchiveManifest) time.Time {
	var candidate time.Time
	if envelope != nil && envelope.Test != nil && !envelope.Test.CreatedAt.IsZero() {
		candidate = envelope.Test.CreatedAt
	} else if manifest != nil && !manifest.Provenance.RequestedAt.IsZero() {
		candidate = manifest.Provenance.RequestedAt
	} else if manifest != nil && !manifest.CreatedAt.IsZero() {
		candidate = manifest.CreatedAt
	} else {
		candidate = time.Now()
	}
	return candidate.UTC().Truncate(time.Microsecond)
}

func (s *Server) allocateImportedRunRefKey(createdAt time.Time, avoidRefKeys ...string) (string, error) {
	avoid := make(map[string]struct{}, len(avoidRefKeys))
	for _, key := range avoidRefKeys {
		if norm := normalizeRefKeyCandidate(key); norm != "" {
			avoid[norm] = struct{}{}
		}
	}
	if s == nil || s.runner == nil {
		for seq := 1; ; seq++ {
			candidate := refkey.Run(refkey.EnvCode(buildinfo.Environment()), createdAt, seq)
			if _, skip := avoid[normalizeRefKeyCandidate(candidate)]; !skip {
				return candidate, nil
			}
		}
	}
	tr := s.runner
	tr.mu.Lock()
	if tr.runRefSeqAllocator == nil {
		tr.runRefSeqAllocator = newRunReferenceSequenceAllocator(tr.envCode, tr.settingsStore)
	}
	alloc := tr.runRefSeqAllocator
	envCode := tr.envCode
	tr.mu.Unlock()
	for {
		seq, err := alloc.next(createdAt)
		if err != nil {
			return "", err
		}
		candidate := refkey.Run(envCode, createdAt, seq)
		norm := normalizeRefKeyCandidate(candidate)
		if _, skip := avoid[norm]; skip {
			continue
		}
		tr.mu.RLock()
		_, held := tr.refKeyIndex[norm]
		tr.mu.RUnlock()
		if !held {
			return candidate, nil
		}
	}
}

func buildImportedManagedTest(
	newTestID string,
	refKey string,
	newRunIncarnation string,
	createdAt time.Time,
	targetProjectID string,
	applicationID string,
	releaseID string,
	nameOverride string,
	envelope *RunDatasetEnvelope,
	manifest *RunArchiveManifest,
	importedFrom *RunArchiveImportProvenance,
) (*ManagedTest, *RunArchiveProvenance) {
	var test *ManagedTest
	if envelope != nil && envelope.Test != nil {
		test = maskManagedTestWithOptions(envelope.Test, managedTestMaskOptions{
			IncludeHistory:   false,
			IncludeSparkline: true,
		})
	} else {
		test = &ManagedTest{}
	}

	name := strings.TrimSpace(nameOverride)
	if name == "" {
		name = strings.TrimSpace(test.Name)
	}
	if name == "" && manifest != nil {
		name = strings.TrimSpace(manifest.TestName)
	}
	if name == "" {
		name = firstNonEmpty(importedFrom.SourceRefKey, "Imported Run")
	}

	status := strings.TrimSpace(strings.ToUpper(test.Status))
	if status == "" && manifest != nil {
		status = strings.TrimSpace(strings.ToUpper(manifest.Status))
	}
	if !isTerminalTestStatus(status) {
		status = "COMPLETE"
	}

	var startedAt *time.Time
	if test.StartedAt != nil && !test.StartedAt.IsZero() {
		v := test.StartedAt.UTC().Truncate(time.Microsecond)
		startedAt = &v
	} else if manifest != nil && manifest.Provenance.StartedAt != nil && !manifest.Provenance.StartedAt.IsZero() {
		v := manifest.Provenance.StartedAt.UTC().Truncate(time.Microsecond)
		startedAt = &v
	}

	var endedAt *time.Time
	if test.EndedAt != nil && !test.EndedAt.IsZero() {
		v := test.EndedAt.UTC().Truncate(time.Microsecond)
		endedAt = &v
	} else if manifest != nil && !manifest.CompletedAt.IsZero() {
		v := manifest.CompletedAt.UTC().Truncate(time.Microsecond)
		endedAt = &v
	} else {
		v := createdAt
		endedAt = &v
	}

	var scheduledAt *time.Time
	if test.ScheduledStartAt != nil && !test.ScheduledStartAt.IsZero() {
		v := test.ScheduledStartAt.UTC().Truncate(time.Microsecond)
		scheduledAt = &v
	} else if manifest != nil && manifest.Provenance.ScheduledStartAt != nil && !manifest.Provenance.ScheduledStartAt.IsZero() {
		v := manifest.Provenance.ScheduledStartAt.UTC().Truncate(time.Microsecond)
		scheduledAt = &v
	}

	test.ID = newTestID
	test.RefKey = refKey
	test.Name = name
	test.Status = status
	test.ProjectID = targetProjectID
	test.ApplicationID = applicationID
	test.ReleaseID = releaseID
	test.FolderID = nil
	test.ScenarioID = ""
	test.ScenarioAutoAssigned = false
	test.ScriptID = ""
	test.ScriptName = ""
	test.DataPools = nil
	test.TimeslotID = nil
	test.MaterializationKey = ""
	test.BaselinePinned = false
	test.BaselinePinnedAt = nil
	test.ComparisonBaseline = nil
	test.ExecutionPlan = nil
	test.ExecutionPlanApproval = nil
	test.StartAuthorization = nil
	test.MonitorBindings = nil
	test.MonitorWarnings = nil
	test.AnalysisPolicySelections = nil
	test.TelemetryAcceptancePolicyID = ""
	test.TelemetryBudgetPolicyID = ""
	test.Activity = nil
	test.CreatedBySubject = ""
	test.CreatedByDisplayName = ""
	test.StartedBySubject = ""
	test.StartedByDisplayName = ""
	test.StoppedBySubject = ""
	test.StoppedByDisplayName = ""
	test.CreatedAt = createdAt
	test.ScheduledStartAt = scheduledAt
	test.StartedAt = startedAt
	test.EndedAt = endedAt
	test.durableExecutionGeneration = 0
	test.executionGeneration = 0
	test.terminalGroupRuntimeTrimmed = false
	test.ImportedFrom = cloneRunArchiveImportProvenance(importedFrom)
	test.pinnedSecrets = &runPinnedSecretState{}

	if len(test.Groups) == 0 && manifest != nil && len(manifest.Provenance.Groups) > 0 {
		test.Groups = maskTestGroupsRuntimeSettings(manifest.Provenance.Groups)
	}
	for i := range test.Groups {
		test.Groups[i].ScriptID = ""
		test.Groups[i].RuntimeSettings = maskRuntimeSettings(test.Groups[i].RuntimeSettings)
	}
	test.RuntimeSettings = maskRuntimeSettings(test.RuntimeSettings)
	if test.TotalVUsers <= 0 && manifest != nil && manifest.Provenance.TotalVUsers > 0 {
		test.TotalVUsers = manifest.Provenance.TotalVUsers
	}
	if test.TerminationMode == "" && manifest != nil {
		test.TerminationMode = manifest.Provenance.TerminationMode
	}
	if test.ScenarioMode == "" && manifest != nil {
		test.ScenarioMode = manifest.Provenance.ScenarioMode
	}
	if test.Assignment == nil && manifest != nil {
		test.Assignment = manifest.Provenance.Assignment
	}
	if test.GoalConfig == nil && manifest != nil {
		test.GoalConfig = manifest.Provenance.GoalConfig
	}
	if test.TrafficProfile == nil && manifest != nil {
		test.TrafficProfile = cloneTrafficProfile(manifest.Provenance.TrafficProfile)
	}
	if test.JointEvidence == nil && manifest != nil && manifest.Provenance.JointEvidence != nil {
		test.JointEvidence = manifest.Provenance.JointEvidence.Clone()
	}
	if envelope == nil && manifest != nil {
		test.ciSLABreached = manifest.SLABreached
		test.ciSLADetails = append([]string(nil), manifest.SLADetails...)
	}
	if len(test.Sparkline) == 0 && envelope != nil && len(envelope.History) > 0 {
		pts := make([]*LiveMetrics, 0, len(envelope.History))
		for i := range envelope.History {
			pt := envelope.History[i]
			pts = append(pts, &pt)
		}
		test.Sparkline = buildManagedTestSparkline(pts, test.LiveMetrics, defaultManagedTestSparklinePoints)
	}

	var initialProv RunArchiveProvenance
	if envelope != nil && envelope.InitialProvenance != nil {
		initialProv = maskRunArchiveProvenance(*envelope.InitialProvenance)
	} else if manifest != nil && manifest.InitialProvenance != nil {
		initialProv = maskRunArchiveProvenance(*manifest.InitialProvenance)
	} else if manifest != nil {
		initialProv = maskRunArchiveProvenance(manifest.Provenance)
	}
	initialProv.RunIncarnation = newRunIncarnation
	initialProv.ExecutionGeneration = 0
	initialProv.ProjectID = targetProjectID
	initialProv.ApplicationID = applicationID
	initialProv.ReleaseID = releaseID
	initialProv.ScenarioID = ""
	initialProv.RequestedAt = createdAt
	initialProv.StartedAt = cloneTimePtr(startedAt)
	initialProv.ScheduledStartAt = cloneTimePtr(scheduledAt)
	initialProv.BaselinePinned = false
	initialProv.BaselinePinnedAt = nil
	initialProv.ImportedFrom = cloneRunArchiveImportProvenance(importedFrom)
	initialProv.CreatedBySubject = ""
	initialProv.CreatedByDisplayName = ""
	initialProv.StartedBySubject = ""
	initialProv.StartedByDisplayName = ""
	initialProv.StoppedBySubject = ""
	initialProv.StoppedByDisplayName = ""
	for i := range initialProv.Groups {
		initialProv.Groups[i].ScriptID = ""
	}

	test.initialArchiveProvenance = &initialProv
	return test, &initialProv
}

func rebindImportedArchiveManifest(manifest *RunArchiveManifest, candidate *ManagedTest, initialProv *RunArchiveProvenance, importedFrom *RunArchiveImportProvenance) {
	if manifest == nil || candidate == nil {
		return
	}
	manifest.TestID = candidate.ID
	manifest.TestName = candidate.Name
	manifest.CreatedAt = candidate.CreatedAt.UTC().Truncate(time.Microsecond)
	if candidate.EndedAt != nil && !candidate.EndedAt.IsZero() {
		manifest.CompletedAt = candidate.EndedAt.UTC().Truncate(time.Microsecond)
	}
	manifest.Provenance = maskRunArchiveProvenance(manifest.Provenance)
	manifest.Provenance.RunIncarnation = initialProv.RunIncarnation
	manifest.Provenance.ExecutionGeneration = 0
	manifest.Provenance.ProjectID = candidate.ProjectID
	manifest.Provenance.ApplicationID = candidate.ApplicationID
	manifest.Provenance.ReleaseID = candidate.ReleaseID
	manifest.Provenance.ScenarioID = ""
	manifest.Provenance.RequestedAt = manifest.CreatedAt
	manifest.Provenance.StartedAt = cloneTimePtr(candidate.StartedAt)
	manifest.Provenance.ScheduledStartAt = cloneTimePtr(candidate.ScheduledStartAt)
	manifest.Provenance.BaselinePinned = false
	manifest.Provenance.BaselinePinnedAt = nil
	manifest.Provenance.CreatedBySubject = ""
	manifest.Provenance.CreatedByDisplayName = ""
	manifest.Provenance.StartedBySubject = ""
	manifest.Provenance.StartedByDisplayName = ""
	manifest.Provenance.StoppedBySubject = ""
	manifest.Provenance.StoppedByDisplayName = ""
	manifest.Provenance.ImportedFrom = cloneRunArchiveImportProvenance(importedFrom)
	for i := range manifest.Provenance.Groups {
		manifest.Provenance.Groups[i].ScriptID = ""
	}
	for i := range manifest.TelemetryPolicySegments {
		manifest.TelemetryPolicySegments[i].PolicyID = ""
		manifest.TelemetryPolicySegments[i].RequestedBy = ""
	}
	copiedInitial := maskRunArchiveProvenance(*initialProv)
	manifest.InitialProvenance = &copiedInitial
}

func rebindImportedTelemetryEvidenceFiles(stagingDir string, manifest *RunArchiveManifest, candidate *ManagedTest) error {
	if manifest == nil || candidate == nil {
		return nil
	}
	evidenceNames := []string{telemetryEvidenceFileName}
	if custom := strings.TrimSpace(manifest.TelemetryEvidenceFile); custom != "" && custom != telemetryEvidenceFileName {
		evidenceNames = append(evidenceNames, custom)
	}
	for _, name := range evidenceNames {
		target := filepath.Join(stagingDir, name)
		if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		data, err := readStagingArchiveJSONLimited(context.Background(), target, name, maxArchiveManifestDownloadBytes)
		if err != nil {
			return err
		}
		var doc TelemetryEvidenceDocument
		if err := json.Unmarshal(data, &doc); err != nil {
			return err
		}
		doc.TestID = candidate.ID
		for i := range doc.PolicySegments {
			doc.PolicySegments[i].PolicyID = ""
			doc.PolicySegments[i].RequestedBy = ""
		}
		encoded, err := json.MarshalIndent(&doc, "", "  ")
		if err != nil {
			return err
		}
		if err := writeArchiveArtifactDurableWithWriter(stagingDir, name, encoded, 0o644, func(file *os.File, p []byte) (int, error) {
			return file.Write(p)
		}, nil); err != nil {
			return err
		}
	}
	return nil
}

func rebindImportedTestManifestFile(stagingDir string, manifest *RunArchiveManifest, candidate *ManagedTest) error {
	if manifest == nil || candidate == nil || strings.TrimSpace(manifest.TestManifestFile) == "" {
		return nil
	}
	name := strings.TrimSpace(manifest.TestManifestFile)
	target := filepath.Join(stagingDir, name)
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	data, err := readStagingArchiveJSONLimited(context.Background(), target, name, maxArchiveManifestDownloadBytes)
	if err != nil {
		return err
	}
	var testManifest TestRunManifest
	if err := json.Unmarshal(data, &testManifest); err != nil {
		return err
	}
	masked := maskTestRunManifest(&testManifest)
	masked.TestID = candidate.ID
	masked.RefKey = candidate.RefKey
	masked.TestName = candidate.Name
	masked.Identity.ProjectID = candidate.ProjectID
	masked.Identity.ApplicationID = candidate.ApplicationID
	masked.Identity.ReleaseID = candidate.ReleaseID
	masked.Identity.ScenarioID = ""
	masked.Identity.FolderID = nil
	masked.Identity.CreatedBySubject = ""
	masked.Identity.CreatedByDisplayName = ""
	masked.Identity.StartedBySubject = ""
	masked.Identity.StartedByDisplayName = ""
	masked.Identity.StoppedBySubject = ""
	masked.Identity.StoppedByDisplayName = ""
	masked.InitialConfiguration.BaselinePinned = false
	masked.InitialConfiguration.BaselinePinnedAt = nil
	for i := range masked.InitialConfiguration.Groups {
		masked.InitialConfiguration.Groups[i].ScriptID = ""
	}
	masked.CurrentConfiguration.BaselinePinned = false
	masked.CurrentConfiguration.BaselinePinnedAt = nil
	for i := range masked.CurrentConfiguration.Groups {
		masked.CurrentConfiguration.Groups[i].ScriptID = ""
	}
	if masked.ContinueOnError != nil {
		for i := range masked.ContinueOnError.Conflicts {
			masked.ContinueOnError.Conflicts[i].ScriptID = ""
		}
	}
	for i := range masked.Scripts {
		masked.Scripts[i].ScriptID = ""
	}
	for i := range masked.RuntimeChanges {
		masked.RuntimeChanges[i].ActorSubject = ""
		masked.RuntimeChanges[i].ActorDisplayName = ""
	}
	encoded, err := json.MarshalIndent(masked, "", "  ")
	if err != nil {
		return err
	}
	return writeArchiveArtifactDurableWithWriter(stagingDir, name, encoded, 0o644, func(file *os.File, p []byte) (int, error) {
		return file.Write(p)
	}, nil)
}

func rebuildImportedArchiveParquets(stagingDir string, manifest *RunArchiveManifest) error {
	if manifest == nil {
		return nil
	}
	if strings.TrimSpace(manifest.TransactionsFile) != "" && strings.TrimSpace(manifest.TransactionsParquetFile) == "" {
		manifest.TransactionsParquetFile = "transactions.parquet"
	}
	if strings.TrimSpace(manifest.ResourceSamplesFile) != "" && strings.TrimSpace(manifest.ResourceSamplesParquetFile) == "" {
		manifest.ResourceSamplesParquetFile = "resources.parquet"
	}
	if strings.TrimSpace(manifest.IntervalSummariesFile) != "" && strings.TrimSpace(manifest.IntervalSummariesParquetFile) == "" {
		manifest.IntervalSummariesParquetFile = "interval_summaries.parquet"
	}
	if strings.TrimSpace(manifest.BrowserDocumentsFile) != "" && strings.TrimSpace(manifest.BrowserDocumentsParquetFile) == "" {
		manifest.BrowserDocumentsParquetFile = browserDocumentsParquetFileName
	}

	if strings.TrimSpace(manifest.TransactionsFile) != "" &&
		strings.TrimSpace(manifest.ResourceSamplesFile) != "" &&
		strings.TrimSpace(manifest.IntervalSummariesFile) != "" {
		if err := writeArchiveParquetFiles(stagingDir, manifest); err != nil {
			return err
		}
	} else {
		if strings.TrimSpace(manifest.TransactionsFile) != "" {
			count, err := streamJSONLToParquetRawChecked(
				filepath.Join(stagingDir, manifest.TransactionsFile),
				filepath.Join(stagingDir, manifest.TransactionsParquetFile),
				func(item TransactionEvent, raw []byte) (parquetTransactionEvent, error) {
					return toParquetTransactions([]TransactionEvent{item}, raw)[0], nil
				},
			)
			if err != nil {
				return err
			}
			if count != manifest.TransactionCount {
				return fmt.Errorf("transaction parquet count is %d, want %d", count, manifest.TransactionCount)
			}
		}
		if strings.TrimSpace(manifest.ResourceSamplesFile) != "" {
			count, err := streamJSONLToParquet(
				filepath.Join(stagingDir, manifest.ResourceSamplesFile),
				filepath.Join(stagingDir, manifest.ResourceSamplesParquetFile),
				func(item ResourceSample) parquetResourceSample {
					return toParquetResources([]ResourceSample{item})[0]
				},
			)
			if err != nil {
				return err
			}
			if count != manifest.ResourceSampleCount {
				return fmt.Errorf("resource parquet count is %d, want %d", count, manifest.ResourceSampleCount)
			}
		}
		if strings.TrimSpace(manifest.IntervalSummariesFile) != "" {
			count, err := streamJSONLToParquet(
				filepath.Join(stagingDir, manifest.IntervalSummariesFile),
				filepath.Join(stagingDir, manifest.IntervalSummariesParquetFile),
				func(item IntervalSummaryRecord) parquetIntervalSummary {
					return toParquetSummaries([]IntervalSummaryRecord{item})[0]
				},
			)
			if err != nil {
				return err
			}
			if count != manifest.IntervalSummaryCount {
				return fmt.Errorf("summary parquet count is %d, want %d", count, manifest.IntervalSummaryCount)
			}
		}
		if strings.TrimSpace(manifest.BrowserDocumentsFile) != "" {
			if err := writeBrowserDocumentParquet(stagingDir, manifest, nil); err != nil {
				return err
			}
		}
	}

	if strings.TrimSpace(manifest.JointIntervalsFile) != "" {
		manifest.JointIntervalsParquetFile = firstNonEmpty(strings.TrimSpace(manifest.JointIntervalsParquetFile), jointIntervalsParquetFileName)
		count, err := streamJSONLToParquet(
			filepath.Join(stagingDir, manifest.JointIntervalsFile),
			filepath.Join(stagingDir, manifest.JointIntervalsParquetFile),
			toParquetJointInterval,
		)
		if err != nil {
			return fmt.Errorf("write joint interval parquet: %w", err)
		}
		if count != manifest.JointIntervalCount {
			return fmt.Errorf("joint interval parquet has %d rows, want %d", count, manifest.JointIntervalCount)
		}
	}
	return nil
}

func copyVerifiedStagingArtifacts(stagingDir, archiveDir string, names []string) error {
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		src, err := os.Open(filepath.Join(stagingDir, name))
		if err != nil {
			return fmt.Errorf("open staged artifact %q: %w", name, err)
		}
		dst, err := replaceArchiveArtifactForWrite(archiveDir, name, 0o644, false)
		if err != nil {
			_ = src.Close()
			return fmt.Errorf("create destination artifact %q: %w", name, err)
		}
		_, copyErr := io.Copy(dst, src)
		syncErr := dst.Sync()
		closeDstErr := dst.Close()
		closeSrcErr := src.Close()
		if err := errors.Join(copyErr, syncErr, closeDstErr, closeSrcErr); err != nil {
			return fmt.Errorf("copy artifact %q: %w", name, err)
		}
	}
	return syncArchiveDirectory(archiveDir)
}

func (s *Server) persistImportedRunArchiveRecord(record *storage.RunArchiveRecord) error {
	if s == nil || s.runner == nil || s.runner.archiveStore == nil {
		return nil
	}
	if store, ok := s.runner.archiveStore.(runArchiveWithoutAutoPublishStore); ok {
		return s.runner.trackDurableWrite(func() error {
			return store.SaveRunArchiveWithoutAutoPublish(record)
		})
	}
	return s.runner.trackDurableWrite(func() error {
		return s.runner.archiveStore.SaveRunArchive(record)
	})
}

func (s *Server) restoreImportedRunDatasetCompanions(
	ctx context.Context,
	candidate *ManagedTest,
	envelope *RunDatasetEnvelope,
	origManifestSHA string,
	origEvidenceDigest rcaEvidenceDigestPair,
	newManifestSHA, newEvidenceDigest string,
) []string {
	if s == nil || candidate == nil || s.store == nil || envelope == nil {
		return nil
	}
	var warnings []string
	testID := candidate.ID
	projectID := normalizeProjectID(candidate.ProjectID)

	for _, point := range envelope.History {
		if point.Timestamp.IsZero() {
			continue
		}
		pt := point
		if err := s.store.SaveHistory(testID, pt.Timestamp.UTC(), &pt); err != nil {
			warnings = append(warnings, "failed to restore all time-series history points: "+err.Error())
			break
		}
	}

	for _, note := range envelope.Notes {
		if note == nil || strings.TrimSpace(note.Body) == "" {
			continue
		}
		restored := &storage.TestNote{
			ID:        newTestNoteID(),
			TestID:    testID,
			Body:      note.Body,
			CreatedAt: note.CreatedAt.UTC(),
			UpdatedAt: note.UpdatedAt.UTC(),
			CreatedBy: note.CreatedBy,
			UpdatedBy: note.UpdatedBy,
		}
		if err := s.store.CreateTestNote(restored); err != nil {
			warnings = append(warnings, "failed to restore some run notes: "+err.Error())
		}
	}

	for profile, ann := range envelope.ReportAnnotations {
		if ann == nil {
			continue
		}
		cp := *ann
		cp.TestID = testID
		cp.Profile = normalizeReportProfileID(firstNonEmpty(ann.Profile, profile))
		if cp.SectionComments == nil {
			cp.SectionComments = map[string]string{}
		}
		if err := saveReportAnnotations(s.store, &cp); err != nil {
			warnings = append(warnings, fmt.Sprintf("failed to restore %s report commentary: %v", cp.Profile, err))
		}
	}

	if envelope.ReportVerdict != nil {
		verdict := *envelope.ReportVerdict
		if saved, err := saveRunReportVerdictIfUnchanged(s.store, testID, verdict, ""); err != nil || !saved {
			warnings = append(warnings, fmt.Sprintf("failed to restore report verdict: %v", err))
		}
	}

	if envelope.RunAnnotations != nil && len(envelope.RunAnnotations.Annotations) > 0 {
		if annStore, ok := s.store.(storage.RunAnnotationStore); ok {
			set := storage.RunAnnotationSet{
				Revision:    1,
				Annotations: append([]storage.RunAnnotation(nil), envelope.RunAnnotations.Annotations...),
			}
			if _, err := annStore.SaveRunAnnotations(projectID, testID, set, 0); err != nil {
				warnings = append(warnings, "failed to restore timeline annotations: "+err.Error())
			}
		}
	}

	if envelope.GrafanaSnapshot != nil && len(envelope.GrafanaSnapshot.Payload) > 0 {
		capturedAt := envelope.GrafanaSnapshot.CapturedAt
		if capturedAt.IsZero() {
			capturedAt = time.Now().UTC()
		}
		if err := s.store.SaveGrafanaDashboardSnapshot(&storage.GrafanaDashboardSnapshot{
			TestID:     testID,
			ProjectID:  projectID,
			Payload:    append(json.RawMessage(nil), envelope.GrafanaSnapshot.Payload...),
			CapturedAt: capturedAt.UTC(),
		}); err != nil {
			warnings = append(warnings, "failed to restore Grafana dashboard snapshot: "+err.Error())
		}
	}

	if rcaStore, ok := s.store.(runDatasetRCAStore); ok && len(envelope.RCAAnalyses) > 0 {
		verdictAuthors := rcaVerdictAuthors{}
		for _, entry := range envelope.RCAAnalyses {
			payloadRaw := append(json.RawMessage(nil), entry.Payload...)
			inputDigest := strings.TrimSpace(entry.InputDigest)
			if updatedPayload, updatedDigest, ok := rebaseImportedRCAPayload(
				payloadRaw, inputDigest,
				entry.ArchiveCurrent,
				origManifestSHA, origEvidenceDigest,
				newManifestSHA, newEvidenceDigest,
			); ok {
				payloadRaw = updatedPayload
				inputDigest = updatedDigest
			}
			analysis := &storage.RCAAnalysis{
				ProjectID:   projectID,
				TestID:      testID,
				Origin:      entry.Origin,
				State:       storage.RCAStateCompleted,
				InputDigest: inputDigest,
				CreatedAt:   entry.CreatedAt.UTC(),
				CompletedAt: cloneTimePtr(entry.CompletedAt),
				Payload:     payloadRaw,
			}
			imported := rcaAnalysisPayloadOf(analysis)
			analysis.Index = rcaIndexOf(imported)
			causes, refused := rcaCauseFactsOf(imported).causes, 0
			for _, v := range entry.Verdicts {
				// The file is held to what the API takes, and says of the cause what
				// the analysis does.
				request := rcaVerdictRequest{HypothesisID: v.HypothesisID, Verdict: v.Verdict, ActualSignature: v.ActualSignature, ActualCause: v.ActualCause, FaultStart: v.FaultStart, FaultEnd: v.FaultEnd, Note: v.Note}
				if request.refusal(causes, candidate.StartedAt, candidate.EndedAt) != "" || v.AuthorName != "" && !plainText(v.AuthorName, maxRCAVerdictTextBytes) {
					refused++
					continue
				}
				by, name := verdictAuthors.of(v.CreatedBy, v.AuthorName)
				verdict := request.stored(causes, imported)
				verdict.CreatedAt, verdict.SupersededAt = v.CreatedAt, v.SupersededAt
				verdict.CreatedBy, verdict.AuthorKind, verdict.AuthorName = rcaImportedAuthor+":"+by, rcaImportedAuthor, name
				analysis.Verdicts = append(analysis.Verdicts, verdict)
			}
			if refused > 0 {
				warnings = append(warnings, fmt.Sprintf("%s of root-cause analyses that this controller would not take", reportCountNoun(int64(refused), "verdict was left out", "verdicts were left out")))
			}
			critiques := make([]storage.RCACritique, 0, len(entry.Critiques))
			for _, critique := range entry.Critiques {
				critiques = append(critiques, storage.RCACritique{
					CreatedAt: critique.CreatedAt.UTC(),
					CreatedBy: critique.CreatedBy,
					Payload:   append(json.RawMessage(nil), critique.Payload...),
				})
			}
			if err := rcaStore.ImportCompletedRCAAnalysis(analysis, critiques); err != nil {
				warnings = append(warnings, "failed to restore RCA assessment: "+err.Error())
			}
		}
	}

	if segStore, ok := s.store.(runDatasetTelemetrySegmentRestoreStore); ok && len(envelope.TelemetryPolicySegments) > 0 {
		sanitizedSegments := sanitizePortableTelemetryPolicySegments(envelope.TelemetryPolicySegments)
		if err := segStore.RestoreTelemetryPolicySegments(testID, sanitizedSegments); err != nil {
			warnings = append(warnings, "failed to restore telemetry policy segments: "+err.Error())
		}
	}

	if threshStore, ok := s.store.(runDatasetThresholdStore); ok && (envelope.ThresholdEvaluation != nil || len(envelope.ThresholdIncidents) > 0) {
		if err := threshStore.RestoreThresholdEvaluationAndIncidents(projectID, testID, candidate.Name, envelope.ThresholdEvaluation, envelope.ThresholdIncidents); err != nil {
			warnings = append(warnings, "failed to restore threshold evaluation and incidents: "+err.Error())
		}
	}
	_ = ctx
	return warnings
}

func rebaseImportedRCAPayload(
	raw json.RawMessage,
	origInputDigest string,
	archiveCurrent bool,
	origManifestSHA string,
	origEvidenceDigest rcaEvidenceDigestPair,
	newManifestSHA, newEvidenceDigest string,
) (json.RawMessage, string, bool) {
	if newManifestSHA == "" || newEvidenceDigest == "" || len(raw) == 0 {
		return nil, "", false
	}
	var payload rcaAnalysisPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, "", false
	}
	// Only re-anchor RCA inputs if the exported assessment was current against
	// the source run's archive (or matched the exported archive digest); stale
	// assessments remain flagged for re-analysis.
	matchedManifest := origManifestSHA != "" && strings.EqualFold(strings.TrimSpace(payload.ArchiveManifest), strings.TrimSpace(origManifestSHA))
	matchedArchiveEvidence := origEvidenceDigest.readBy(payload)
	if !archiveCurrent && !matchedManifest && !matchedArchiveEvidence {
		return nil, "", false
	}
	payload.ArchiveManifest = newManifestSHA
	payload.Inputs.Archive = newEvidenceDigest
	updated, err := json.Marshal(payload)
	if err != nil {
		return nil, "", false
	}
	return updated, origInputDigest, true
}

func computeImportedArchiveTrendPointJSON(candidate *ManagedTest, archiveRecord *storage.RunArchiveRecord, archiveDir string) string {
	if candidate == nil || archiveRecord == nil || strings.TrimSpace(archiveDir) == "" {
		return ""
	}
	localRecord := *archiveRecord
	localRecord.ArchiveBackend = archiveBackendFilesystem
	localRecord.ArchivePath = archiveDir
	localRecord.ManifestPath = filepath.Join(archiveDir, runArchiveManifestFileName)
	localRecord.ArchiveURI = ""
	localRecord.ManifestURI = ""
	report, reportErr := buildRunArchiveReport(&localRecord)
	if reportErr != nil || report == nil {
		return ""
	}
	encoded, marshalErr := json.Marshal(trendPointFromRun(releaseTrendRun{Test: candidate, Report: report}))
	if marshalErr != nil {
		return ""
	}
	return string(encoded)
}

func (s *Server) installImportedManagedTest(candidate *ManagedTest, record *storage.RunArchiveRecord) *ManagedTest {
	if candidate == nil {
		return nil
	}
	candidate.Archive = cloneRunArchiveRecord(record)
	if s != nil && s.store != nil {
		// Ensure telemetry policy segments are loaded and validated on the in-memory object.
		if segStore, ok := s.store.(storage.TelemetryPolicySegmentStore); ok {
			segs, err := segStore.ListTelemetryPolicySegments(candidate.ID)
			if err != nil {
				slog.Warn("imported telemetry policy segments unavailable; live telemetry stays unscored", "test_id", candidate.ID, "error", err)
				candidate.telemetrySegmentsUnavailable = true
				candidate.telemetrySegmentsRetryAt = time.Now().Add(telemetrySegmentsRetryInterval)
			} else {
				var valid, invalid []TelemetryPolicySegmentReceipt
				for _, seg := range segs {
					receipt, recErr := telemetryPolicySegmentReceiptFromStorage(seg)
					if recErr != nil {
						slog.Warn("imported telemetry policy segment has an invalid receipt", "test_id", candidate.ID, "sequence", seg.Sequence, "error", recErr)
						invalid = append(invalid, TelemetryPolicySegmentReceipt{
							Sequence:    seg.Sequence,
							EffectiveAt: seg.EffectiveAt.UTC(),
							Source:      seg.Source,
							PolicyID:    seg.PolicyID,
							RequestedBy: firstNonEmpty(seg.RequestedByDisplayName, seg.RequestedBySubject),
						})
						continue
					}
					valid = append(valid, *receipt)
				}
				if len(invalid) > 0 {
					candidate.telemetrySegmentsUnavailable = true
					candidate.telemetrySegmentsInvalid = invalid
				}
				for _, receipt := range valid {
					installTelemetryPolicySegmentLocked(candidate, receipt)
				}
				scrubber := newManagedTestTelemetryTextScrubber(candidate)
				listed := telemetryPolicySegmentsWithInvalid(telemetryPolicySegmentsListedLocked(candidate), invalid)
				candidate.TelemetryPolicySegments = scrubTelemetryPolicySegments(listed, scrubber)
			}
		}
	}
	maskedTest := maskManagedTestWithOptions(candidate, managedTestMaskOptions{
		IncludeHistory:   false,
		IncludeSparkline: true,
	})
	if s == nil || s.runner == nil {
		return maskedTest
	}

	tr := s.runner
	storedArchive := cloneRunArchiveRecord(record)
	tr.mu.Lock()
	tr.tests[candidate.ID] = candidate
	if storedArchive != nil {
		tr.archives[candidate.ID] = storedArchive
	}
	tr.observeAndIndexRefKeyLocked(candidate.RefKey, candidate.ID)
	tr.mu.Unlock()

	tr.archiveReadCaches().forgetRunArchiveCache(candidate.ID)
	return maskedTest
}
