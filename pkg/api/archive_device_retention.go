package api

// Device evidence (screen recordings, screenshots and device logs) is
// deleted when archive_retention.device_evidence_retention_days has passed.
// The archive is not edited in place: it is republished as a new version
// without those files, through the same durable refresh that adds test
// notes, and the old version is retired by the version cleanup outbox
// (which retries a delete that failed). The new manifest records what was
// deleted and when, so its integrity check passes without the files.

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// RunArchiveDeviceDeletion is a manifest's record of the device files
// deleted at the end of their retention.
type RunArchiveDeviceDeletion struct {
	DeletedAt     time.Time `json:"deleted_at"`
	RetentionDays int       `json:"retention_days"`
	Files         []string  `json:"files"`
}

const (
	// deviceEvidenceSweepInterval is how often the primary looks for device
	// evidence past its retention.
	deviceEvidenceSweepInterval = time.Hour
	// deviceEvidenceSweepTimeout bounds one such pass.
	deviceEvidenceSweepTimeout = 10 * time.Minute
	// maxDeviceEvidenceRunsPerSweep bounds the archives one sweep
	// republishes; the rest wait for the next.
	maxDeviceEvidenceRunsPerSweep = 25
)

// deviceRetentionMarkerDir holds, under the archive root, a marker per
// refresh that only deletes device files, named by its refresh token. The
// token stays the same over retries and restarts; a later change to the run
// (a test note) replaces it, and that refresh writes the adjuncts again.
const deviceRetentionMarkerDir = "_device_retention"

func (tr *TestRunner) deviceRetentionMarker(refreshToken string) (string, bool) {
	if validateArchiveIntentToken(refreshToken) != nil {
		return "", false
	}
	return filepath.Join(tr.runnerArchiveRoot(), deviceRetentionMarkerDir, refreshToken), true
}

// deviceRetentionOnlyRefresh reports a refresh that changes nothing but the
// expired device files.
func (tr *TestRunner) deviceRetentionOnlyRefresh(refreshToken string) bool {
	path, ok := tr.deviceRetentionMarker(refreshToken)
	if !ok {
		return false
	}
	_, err := os.Lstat(path)
	return err == nil
}

func (tr *TestRunner) markDeviceRetentionOnlyRefresh(refreshToken string) error {
	path, ok := tr.deviceRetentionMarker(refreshToken)
	if !ok {
		return errors.New("invalid archive refresh token")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, nil, 0o600)
}

func (tr *TestRunner) forgetDeviceRetentionOnlyRefresh(refreshToken string) {
	if path, ok := tr.deviceRetentionMarker(refreshToken); ok {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("could not remove a device retention marker", "error", err)
		}
	}
}

// isArchiveSpaceError reports a publication that ran out of disk.
func isArchiveSpaceError(err error) bool {
	return errors.Is(err, errArchivePublicationFreeSpace) || errors.Is(err, errArchiveOutputFreeSpace) ||
		errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// abandonDeviceRetentionPublication drops a deletion-only publication that
// failed: its jobs, so the run does not read as finalizing and a later sweep
// starts afresh, and its partial copy, so a full disk gets its space back.
// The caller holds the archive commit fence.
func (tr *TestRunner) abandonDeviceRetentionPublication(job *storage.ArchiveFinalizationJob) error {
	current, err := tr.archiveStore.GetRunArchive(job.TestID)
	if err != nil {
		return err
	}
	pending, err := tr.archiveFinalizationOutbox().GetArchiveFinalizationJob(job.TestID)
	if errors.Is(err, sql.ErrNoRows) {
		pending = nil
	} else if err != nil {
		return err
	}
	if pending == nil || pending.IntentToken != job.IntentToken {
		return nil // committed, or replaced by another change
	}
	if err := tr.cancelArchiveFinalizationJob(job.TestID); err != nil {
		return err
	}
	if _, err := tr.archiveRefreshOutbox().DeleteArchiveRefreshJobIfToken(job.TestID, job.RefreshToken); err != nil {
		return err
	}
	tr.forgetDeviceRetentionOnlyRefresh(job.RefreshToken)
	staging := filepath.Join(tr.runnerArchiveRoot(), "_publication", job.IntentToken)
	relative, err := filepath.Rel(staging, current.ArchivePath)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(relative, "..") {
		return nil // the catalog names it
	}
	if err := removeLocalArchiveDirectory(staging); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// Objects already uploaded under the abandoned version go too.
	if archiveRecordBackend(&job.ArchiveRecord) != archiveBackendFilesystem && !sameArchivePublicationPointer(current, &job.ArchiveRecord) {
		return tr.enqueueArchiveVersionCleanup(job.ProjectID, &job.ArchiveRecord)
	}
	return nil
}

var (
	// deviceEvidenceSettled remembers, per run, the manifest digest that
	// needs no further work, so a sweep reads each manifest once.
	deviceEvidenceSettled sync.Map
)

// deviceEvidenceDeletion is one publication's deletion: the files to leave
// out and the manifest that records it.
type deviceEvidenceDeletion struct {
	names    map[string]bool
	manifest []byte
}

// expiredDeviceFiles are the manifest's device files that deletion may
// remove: declared as device evidence by both the device list and the
// artifact list, with a device file's name. Nothing else is ever named.
func expiredDeviceFiles(manifest *RunArchiveManifest) []string {
	described := map[string]bool{}
	for _, artifact := range manifest.Artifacts {
		if artifact.RecordType == runArchiveDeviceRecordType {
			described[artifact.Name] = true
		}
	}
	var names []string
	for _, device := range manifest.DeviceArtifacts {
		if _, _, _, ok := protocol.ParseDeviceArtifactName(device.Name); !ok {
			continue
		}
		if described[device.Name] && filepath.Base(device.Name) == device.Name && !slices.Contains(names, device.Name) {
			names = append(names, device.Name)
		}
	}
	return names
}

// expiredDeviceRetention reports the run's device evidence past its
// retention. It answers false whenever that cannot be told: the settings
// cannot be read, or the run has no completion time. (Serving fails closed
// on the same doubt; deleting must not.)
func (tr *TestRunner) expiredDeviceRetention(ctx context.Context, test *ManagedTest, record *storage.RunArchiveRecord) (time.Duration, bool) {
	if err := tr.refreshSystemSettingsFromStoreContext(ctx, true); err != nil {
		slog.Warn("device evidence retention: the settings could not be read; nothing is deleted", "error", err)
		return 0, false
	}
	tr.mu.RLock()
	settings := normalizeArchiveRetentionSettings(tr.settings.ArchiveRetention)
	tr.mu.RUnlock()
	expiresAt, known := deviceEvidenceExpiresAt(settings, test, record)
	if !known || time.Now().Before(expiresAt) {
		return 0, false
	}
	return deviceEvidenceRetention(settings), true
}

// deviceEvidenceToDelete is what a new version of record's materialized
// archive leaves out, nil when nothing is due.
func (tr *TestRunner) deviceEvidenceToDelete(ctx context.Context, test *ManagedTest, record *storage.RunArchiveRecord) (*deviceEvidenceDeletion, error) {
	retention, expired := tr.expiredDeviceRetention(ctx, test, record)
	if !expired {
		return nil, nil
	}
	// The materialized copy may be in the reader cache, which is not a
	// publication path: it is read as the staging copy reads it.
	data, err := readLocalFileLimitedContext(ctx, record.ManifestPath, maxArchiveManifestDownloadBytes)
	if err != nil {
		return nil, err
	}
	if record.ManifestSHA256 != "" && !strings.EqualFold(sha256BytesHex(data), record.ManifestSHA256) {
		return nil, errors.New("the archive manifest differs from its trust anchor")
	}
	manifest, _, err := decodeMaterializationManifest(record, data)
	if err != nil {
		return nil, err
	}
	names := expiredDeviceFiles(manifest)
	if len(names) == 0 {
		return nil, nil
	}
	deletion := &deviceEvidenceDeletion{names: map[string]bool{}}
	for _, name := range names {
		deletion.names[name] = true
	}
	manifest.Artifacts = slices.DeleteFunc(manifest.Artifacts, func(artifact RunArchiveArtifact) bool {
		return artifact.RecordType == runArchiveDeviceRecordType && deletion.names[artifact.Name]
	})
	deleted := &RunArchiveDeviceDeletion{DeletedAt: time.Now().UTC().Truncate(time.Second), RetentionDays: int(retention / (24 * time.Hour))}
	if before := manifest.DeviceEvidenceDeleted; before != nil {
		deleted.Files = slices.Clone(before.Files)
	}
	deleted.Files = append(deleted.Files, names...)
	manifest.DeviceEvidenceDeleted = deleted
	if deletion.manifest, err = json.MarshalIndent(manifest, "", "  "); err != nil {
		return nil, err
	}
	return deletion, nil
}

// catalogArchiveManifest reads a catalogued archive's manifest without
// materializing the archive, checked against its trust anchor.
func catalogArchiveManifest(ctx context.Context, record *storage.RunArchiveRecord) (*RunArchiveManifest, error) {
	var data []byte
	var err error
	if archiveRecordBackend(record) == archiveBackendFilesystem {
		data, err = readFinalizationLocalManifest(ctx, record)
	} else {
		if digest, e := hex.DecodeString(record.ManifestSHA256); e != nil || len(digest) != 32 {
			return nil, errors.New("the archive lacks a manifest trust anchor")
		}
		runtime, e := archiveMaterializationRuntime(currentArchiveBackend(), record)
		if e != nil {
			return nil, e
		}
		bucket, e := openArchiveObjectBucket(ctx, runtime)
		if e != nil {
			return nil, e
		}
		defer bucket.Close()
		data, err = readArchiveObjectLimited(ctx, bucket, runtime.objectKey(record.TestID, runArchiveManifestFileName), maxArchiveManifestDownloadBytes)
	}
	if err != nil {
		return nil, err
	}
	if record.ManifestSHA256 != "" && !strings.EqualFold(sha256BytesHex(data), record.ManifestSHA256) {
		return nil, errors.New("the archive manifest differs from its trust anchor")
	}
	manifest, _, err := decodeMaterializationManifest(record, data)
	return manifest, err
}

// purgeCachedDeviceFiles removes the device files of a retired object-store
// version from this controller's reader cache. Only files directly in that
// version's cache directory with a device file's name are removed.
func purgeCachedDeviceFiles(record *storage.RunArchiveRecord) error {
	if archiveRecordBackend(record) == archiveBackendFilesystem {
		return nil
	}
	backend, err := archiveMaterializationRuntime(currentArchiveBackend(), record)
	if err != nil {
		return err
	}
	if backend, err = archiveReaderRuntime(backend); err != nil {
		return err
	}
	dir, err := archiveMaterializationLocalRoot(backend, record)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	var failed error
	for _, entry := range entries {
		if _, _, _, ok := protocol.ParseDeviceArtifactName(entry.Name()); !ok || entry.IsDir() {
			continue
		}
		if err := root.Remove(entry.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

// deleteExpiredDeviceEvidence republishes, without their device files, the
// archives whose device evidence is past its retention. A run that fails is
// logged and tried again by the next sweep.
func (s *Server) deleteExpiredDeviceEvidence(ctx context.Context) {
	tr := s.runner
	if tr == nil || tr.testStore == nil || tr.archiveStore == nil || tr.archiveRefreshOutbox() == nil || tr.archiveFinalizationOutbox() == nil || tr.runnerExecutionSlot() != 0 {
		return
	}
	settings := s.deviceEvidenceRetentionSettings()
	published := 0
	for _, test := range tr.listOperationalTestSnapshots() {
		if ctx.Err() != nil || published >= maxDeviceEvidenceRunsPerSweep {
			return
		}
		if test == nil || !isTerminalTestStatus(test.Status) {
			continue
		}
		if completed := archiveRetentionCompletedAt(test); !completed.IsZero() && time.Since(completed) < deviceEvidenceRetention(settings) {
			continue
		}
		done, err := tr.deleteRunDeviceEvidence(ctx, test.ID)
		if done {
			published++
		}
		if err != nil {
			slog.Warn("device evidence past its retention was not deleted yet; it is tried again", "test_id", test.ID, "error", err)
		}
		if isArchiveSpaceError(err) {
			slog.Warn("no disk space to republish an archive; no other expired device evidence is deleted until the next pass")
			return
		}
	}
}

// deleteRunDeviceEvidence deletes one run's expired device files. It
// reports whether it started a publication.
func (tr *TestRunner) deleteRunDeviceEvidence(ctx context.Context, testID string) (bool, error) {
	unlock := tr.lockArchiveCommitFence(testID)
	defer unlock()
	if !tr.isExecutionLeader() {
		return false, errNotExecutionLeader
	}
	ctx, stop := publicationContext(ctx)
	defer stop()
	ctx, cancel := tr.archiveOperationContext(ctx)
	defer cancel()
	record, err := tr.archiveStore.GetRunArchive(testID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && record == nil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if settled, ok := deviceEvidenceSettled.Load(testID); ok && settled == record.ManifestSHA256 && record.ManifestSHA256 != "" {
		return false, nil
	}
	durable, err := tr.testStore.GetTest(testID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && durable == nil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !isTerminalTestStatus(durable.Status) || durable.ExecutionSlot != 0 && recordEffectivePlacementState(durable) != "completed" {
		return false, nil
	}
	test := managedTestFromRecord(durable)
	if _, expired := tr.expiredDeviceRetention(ctx, test, record); !expired {
		return false, nil
	}
	manifest, err := catalogArchiveManifest(ctx, record)
	if err != nil {
		return false, err
	}
	if len(expiredDeviceFiles(manifest)) == 0 {
		deviceEvidenceSettled.Store(testID, record.ManifestSHA256)
		return false, nil
	}
	// A publication already under way is left to its worker, which leaves
	// the expired files out of the version it makes.
	if pending, err := tr.archiveFinalizationOutbox().GetArchiveFinalizationJob(testID); err == nil && pending != nil {
		return false, nil
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	refresh, err := tr.archiveRefreshOutbox().BumpArchiveRefreshJob(testID)
	if err != nil {
		return false, err
	}
	job, rebound, err := tr.archiveRefreshOutbox().RebindArchiveRefreshToFinalization(testID, refresh.IntentToken)
	if err != nil || !rebound || job == nil {
		return false, err
	}
	// Generation 1: no other change waits for this refresh.
	retentionOnly := refresh.Generation == 1
	if retentionOnly {
		if err := tr.markDeviceRetentionOnlyRefresh(job.RefreshToken); err != nil {
			slog.Warn("could not mark a deletion-only refresh; it also writes the run's adjuncts again", "test_id", testID, "error", err)
		}
	}
	// The job is synchronized from the store as it is processed.
	if err := tr.processArchiveFinalizationJobUnderFence(ctx, job, test); err != nil {
		if retentionOnly {
			return true, errors.Join(err, tr.abandonDeviceRetentionPublication(job))
		}
		tr.markArchiveFinalizationFailed(job.TestID, job.IntentToken, err)
		return true, err
	}
	return true, nil
}

// publicationContext gives one publication a full attempt of its own: the
// sweep's deadline only decides whether another one starts, or a run too
// large to republish within it would never have its files deleted. A
// shutdown still cancels it.
func publicationContext(sweep context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(sweep), archiveFinalizationAttemptTimeout)
	stop := context.AfterFunc(sweep, func() {
		if errors.Is(sweep.Err(), context.Canceled) {
			cancel()
		}
	})
	return ctx, func() {
		stop()
		cancel()
	}
}
