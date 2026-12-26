package api

// Device evidence (screen recordings, screenshots and device logs) is
// deleted when archive_retention.device_evidence_retention_days has passed.
// The archive is not edited in place: it is republished as a new version
// without those files, through the same durable refresh that adds test
// notes, and the old version is retired by the version cleanup outbox
// (which retries a delete that failed). The new manifest records what was
// deleted and when, so its integrity check passes without the files.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/gcerrors"
)

// RunArchiveDeviceDeletion is a manifest's record of the device files
// deleted at the end of their retention.
type RunArchiveDeviceDeletion struct {
	DeletedAt     time.Time `json:"deleted_at"`
	RetentionDays int       `json:"retention_days"`
	Files         []string  `json:"files"`
	// ReplacedManifests are the digests of the manifests this one replaces
	// with nothing changed but the deletion, and ContentSHA256 is this
	// manifest's digest without this record. While the content still has that
	// digest, a saved comparison that pinned a replaced manifest is current.
	ReplacedManifests []string `json:"replaced_manifest_sha256,omitempty"`
	ContentSHA256     string   `json:"content_sha256,omitempty"`
}

const (
	// deviceEvidenceSweepInterval is how often the primary looks for device
	// evidence past its retention.
	deviceEvidenceSweepInterval = time.Hour
	// deviceEvidenceRestartWait is the least time between a start and the
	// first pass, for a version that waited its interval before.
	deviceEvidenceRestartWait = 5 * time.Minute
	// deviceEvidenceSweepTimeout bounds one such pass.
	deviceEvidenceSweepTimeout = 10 * time.Minute
	// maxDeviceEvidenceRunsPerSweep bounds the archives one sweep
	// republishes; the rest wait for the next.
	maxDeviceEvidenceRunsPerSweep = 25
	// maxDeviceEvidenceRunsSkipped bounds the runs one sweep reads only to
	// find that they do not fit next to the old copies.
	maxDeviceEvidenceRunsSkipped = 25
	// maxDeviceEvidenceRunsFailed bounds the failed runs of one sweep. They do
	// not count towards the runs above, but each may have copied most of an
	// archive, and one that failed before that (the database or the bucket is
	// down) is likely to be followed by the same failure of every other run.
	maxDeviceEvidenceRunsFailed = 10
	// maxDeviceEvidenceRunsRetriedEarly bounds the device runs one sweep tries
	// again, after an earlier failure, before the runs without a device: half
	// of the failures, so that neither kind keeps the other waiting.
	maxDeviceEvidenceRunsRetriedEarly = maxDeviceEvidenceRunsFailed / 2
	// deviceEvidenceFreeSpaceCopies and deviceEvidenceFreeSpaceReserve are
	// the free disk a deletion needs before it starts: this many times the
	// copy it writes, plus the reserve for the runs in progress.
	deviceEvidenceFreeSpaceCopies  = 3
	deviceEvidenceFreeSpaceReserve = 1 << 30
)

// maxDeviceEvidencePendingBytes bounds the archive copies the deletions may
// hold on disk at once: old versions not removed yet and the new ones this
// pass wrote. One archive larger than it is still handled, alone.
var maxDeviceEvidencePendingBytes int64 = 5 << 30

// errDeviceDeletionNoRoom and errDeviceDeletionPending put a deletion off:
// the first for want of free disk, the second until old copies are removed.
var (
	errDeviceDeletionNoRoom  = errors.New("not enough free disk to rewrite the archive safely")
	errDeviceDeletionPending = errors.New("enough old archive copies are waiting to be removed")
	// errDeviceDeletionNotDue stops a publication that would delete nothing.
	errDeviceDeletionNotDue = errors.New("no device files of this run may be deleted now")
	// errDeviceEvidenceNotChecked is a run whose archive or database row could
	// not be read, so whether it has device files to delete is not known.
	errDeviceEvidenceNotChecked = errors.New("the run could not be read")
)

// envDeviceEvidenceRetentionDays overrides the setting from the controller's
// environment, so it can be set before the first start after an upgrade:
// "off" (or 0 or a negative number) keeps the files, a positive whole number
// is the number of days. Any other value also keeps them.
const envDeviceEvidenceRetentionDays = "APEXLOAD_ARCHIVE_DEVICE_EVIDENCE_RETENTION_DAYS"

// keepDeviceEvidence is the setting that never deletes device files.
const keepDeviceEvidence = -1

// deviceEvidenceRetentionDays is the days in force for the deployment, or
// keepDeviceEvidence.
func deviceEvidenceRetentionDays(settings ArchiveRetentionSettings) int {
	days := settings.DeviceEvidenceRetentionDays
	if days == 0 {
		days = protocol.DefaultDeviceEvidenceRetentionDays
	}
	if override, set, _ := deviceEvidenceRetentionOverride(); set {
		days = override
	}
	if _, ok := checkedDuration(days, 24*time.Hour); days < 0 || !ok {
		return keepDeviceEvidence
	}
	return days
}

// deviceEvidenceRetentionOverride reads the environment's override: the days
// it asks for, whether it is set, and whether its value is understood. A value
// that is not keeps the files.
func deviceEvidenceRetentionOverride() (days int, set, understood bool) {
	value := strings.TrimSpace(os.Getenv(envDeviceEvidenceRetentionDays))
	if value == "" {
		return 0, false, true
	}
	if strings.EqualFold(value, "off") {
		return keepDeviceEvidence, true, true
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return keepDeviceEvidence, true, false
	}
	if parsed <= 0 {
		return keepDeviceEvidence, true, true
	}
	if _, ok := checkedDuration(parsed, 24*time.Hour); !ok {
		return keepDeviceEvidence, true, false
	}
	return parsed, true, true
}

// deviceEvidenceRunRetention is how long one run's device files are served
// and kept: the days in force, or those of the retention policy that governs
// the run when it is a compliance policy that asks for longer. 0 means they
// are kept with the archive. Whether archive pruning is enabled does not
// matter.
func deviceEvidenceRunRetention(settings ArchiveRetentionSettings, test *ManagedTest) time.Duration {
	days := deviceEvidenceRetentionDays(settings)
	if days == keepDeviceEvidence {
		return 0
	}
	if policy := matchingArchiveRetentionPolicy(settings, test); archiveCompliancePolicy(policy) {
		days = max(days, policy.RetentionDays)
	}
	retention, ok := checkedDuration(days, 24*time.Hour)
	if !ok {
		return 0
	}
	return retention
}

// archiveCompliancePolicy reports a policy with a compliance class of its
// own. "standard" is the class of a policy that names none.
func archiveCompliancePolicy(policy ArchiveRetentionPolicy) bool {
	class := strings.TrimSpace(policy.ComplianceClass)
	return class != "" && !strings.EqualFold(class, "standard")
}

// deviceRetentionMarkKey starts the name of the setting that marks a refresh
// that only deletes device files; its refresh token ends it. It is in the
// database, so a controller with another archive root that takes the refresh
// over sees it. The token stays the same over retries and restarts; a later
// change to the run (a test note) replaces it, and that refresh writes the
// adjuncts again.
const deviceRetentionMarkKey = "archive.device_retention.refresh."

// deviceRetentionMarkerDir holds, under the archive root, the first pass file
// and the marks of an earlier build, a file named by its refresh token each.
// They are still read, never written.
const deviceRetentionMarkerDir = "_device_retention"

// deviceRetentionOnlyRefresh reports a refresh that changes nothing but the
// expired device files. A failed read is an error: taken for another change,
// the run would be announced.
func (tr *TestRunner) deviceRetentionOnlyRefresh(refreshToken string) (bool, error) {
	if validateArchiveIntentToken(refreshToken) != nil {
		return false, nil //nolint:nilerr // a token that is not one marks nothing: an answer, not a failure
	}
	if _, err := os.Lstat(filepath.Join(tr.runnerArchiveRoot(), deviceRetentionMarkerDir, refreshToken)); err == nil {
		return true, nil
	}
	if tr.settingsStore == nil {
		return false, nil
	}
	mark, err := tr.settingsStore.GetSetting(deviceRetentionMarkKey + refreshToken)
	if err != nil {
		return false, fmt.Errorf("read whether a refresh only deletes device files: %w", err)
	}
	return mark != "", nil
}

func (tr *TestRunner) markDeviceRetentionOnlyRefresh(refreshToken string) error {
	if err := validateArchiveIntentToken(refreshToken); err != nil {
		return err
	}
	if tr.settingsStore == nil {
		return errors.New("no settings store")
	}
	return tr.settingsStore.SaveSetting(deviceRetentionMarkKey+refreshToken, "1")
}

// forgetDeviceRetentionOnlyRefresh removes the mark of a refresh that is done
// or dropped. One it cannot remove goes with forgetStaleDeviceRetentionMarks.
func (tr *TestRunner) forgetDeviceRetentionOnlyRefresh(refreshToken string) {
	if validateArchiveIntentToken(refreshToken) != nil {
		return
	}
	err := os.Remove(filepath.Join(tr.runnerArchiveRoot(), deviceRetentionMarkerDir, refreshToken))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if settings, ok := tr.settingsStore.(interface{ DeleteSetting(string) error }); ok {
		err = errors.Join(err, settings.DeleteSetting(deviceRetentionMarkKey+refreshToken))
	}
	if err != nil {
		slog.Warn("could not remove a device retention mark", "error", err)
	}
}

// forgetStaleDeviceRetentionMarks removes the marks whose refresh is gone in
// another way: the run was deleted, a later change replaced the refresh, or
// the controller stopped before it removed the mark.
func (tr *TestRunner) forgetStaleDeviceRetentionMarks() {
	store, ok := tr.archiveStore.(interface {
		DeleteSettingsWithoutArchiveRefresh(string) (int64, error)
	})
	if !ok {
		return
	}
	if _, err := store.DeleteSettingsWithoutArchiveRefresh(deviceRetentionMarkKey); err != nil {
		slog.Warn("could not remove old device retention marks", "error", err)
	}
}

// isArchiveSpaceError reports a publication that ran out of disk.
func isArchiveSpaceError(err error) bool {
	return errors.Is(err, errArchivePublicationFreeSpace) || errors.Is(err, errArchiveOutputFreeSpace) ||
		errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// deviceDeletionAdmittedKey marks the context of the sweep's own publications.
type deviceDeletionAdmittedKey struct{}

// admitDeviceRetentionPublication checks a deletion-only publication before it
// copies the archive. The sweep has checked its own already, without the old
// copies its pass replaced, which are no extra use of the disk. One that was
// interrupted reaches the ordinary retry worker, perhaps after a start or a
// change of the settings, and on a fuller disk.
func (tr *TestRunner) admitDeviceRetentionPublication(ctx context.Context, testID string) error {
	if admitted, _ := ctx.Value(deviceDeletionAdmittedKey{}).(bool); admitted {
		return nil
	}
	if tr.deviceDeletionWaits.Load() {
		return errDeviceDeletionNotDue
	}
	due, err := tr.dueDeviceEvidence(ctx, testID)
	if err != nil {
		return err
	}
	if due == nil {
		return errDeviceDeletionNotDue
	}
	pending, err := tr.supersededArchiveBytes()
	if err != nil {
		return err
	}
	return tr.admitDeviceDeletion(due.copyBytes, pending)
}

// abandonFailedDeviceRetentionPublication is for the ordinary retry workers:
// a deletion-only publication that did not succeed is dropped rather than
// tried again there, and the sweep starts it afresh. One that was only put
// off is no failure. The caller holds the archive commit fence.
func (tr *TestRunner) abandonFailedDeviceRetentionPublication(job *storage.ArchiveFinalizationJob, err error) error {
	if err == nil || !tr.isExecutionLeader() {
		return err
	}
	if only, readErr := tr.deviceRetentionOnlyRefresh(job.RefreshToken); !only {
		return errors.Join(err, readErr)
	}
	abandoned := tr.abandonDeviceRetentionPublication(job)
	if errors.Is(err, errDeviceDeletionNotDue) || errors.Is(err, errDeviceDeletionNoRoom) || errors.Is(err, errDeviceDeletionPending) {
		slog.Info("an interrupted deletion of old device files is put off to a later pass", "test_id", job.TestID, "reason", err)
		return abandoned
	}
	return errors.Join(err, abandoned)
}

// abandonDeviceRetentionPublication drops a publication that failed or may no
// longer delete device files: its jobs, so the run does not read as finalizing
// and a later sweep starts afresh, and its partial copy, so a full disk gets
// its space back. The removal of the copy and of its uploaded objects is
// queued first: once the job is cancelled nothing else names them. The caller
// holds the archive commit fence.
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
	staging := filepath.Join(tr.runnerArchiveRoot(), "_publication", job.IntentToken)
	catalogued := false
	if current.ArchivePath != "" { // empty for an archive only in object storage
		relative, err := filepath.Rel(staging, current.ArchivePath)
		if err != nil {
			return err
		}
		catalogued = !strings.HasPrefix(relative, "..")
	}
	if !catalogued {
		// The job may still name the catalogued copy: only the private one is
		// ever queued.
		version := job.ArchiveRecord
		version.ArchivePath = filepath.Join(staging, job.TestID)
		version.ManifestPath = filepath.Join(version.ArchivePath, runArchiveManifestFileName)
		uploaded := archiveRecordBackend(&version) != archiveBackendFilesystem && !sameArchivePublicationPointer(current, &version)
		_, statErr := os.Lstat(staging)
		if uploaded || !errors.Is(statErr, fs.ErrNotExist) {
			if err := bindArchiveRecordToFinalizationVersion(&version, job.IntentToken); err != nil {
				return err
			}
			if err := tr.enqueueArchiveVersionCleanup(job.ProjectID, &version); err != nil {
				return err
			}
		}
	}
	if err := tr.cancelArchiveFinalizationJob(job.TestID); err != nil {
		return err
	}
	if _, err := tr.archiveRefreshOutbox().DeleteArchiveRefreshJobIfToken(job.TestID, job.RefreshToken); err != nil {
		return err
	}
	tr.forgetDeviceRetentionOnlyRefresh(job.RefreshToken)
	if catalogued {
		return nil
	}
	if err := removeLocalArchiveDirectory(staging); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

var (
	// deviceEvidenceSettled remembers, per run, the manifest digest that
	// needs no further work, so a sweep reads each manifest once.
	deviceEvidenceSettled sync.Map
	// deviceEvidenceFailed remembers, per run, the last failure of a sweep, so
	// the next ones take the run later. It only changes the order. Each sweep
	// drops the runs that are gone.
	deviceEvidenceFailed sync.Map
)

// deviceEvidenceFailure is a run's last failed deletion: the digest of the
// manifest it had, and when. A run with another manifest since is not held
// back by it.
type deviceEvidenceFailure struct {
	manifestSHA256 string
	at             time.Time
	noSpace        bool // its publication ran out of disk, which ends the sweep
}

// deviceEvidenceSweepOrder is the order in which a sweep takes the runs that
// may be due. An archive that can never be read (its folder is gone, say)
// fails in every sweep, and the runs without a device are read too, so enough
// of them would use up the failures of each sweep and keep the due device
// runs waiting. Hence: device runs, a few device runs that failed before,
// other runs, and last the rest of those that failed before. The ones tried
// longest ago go first among the failed; the others keep their random order.
// A run whose publication ran out of disk ended its sweep, so it is never one
// of the early ones: it would end each sweep before the other runs.
func deviceEvidenceSweepOrder(settings ArchiveRetentionSettings, tests []*ManagedTest) []*ManagedTest {
	present := make(map[string]bool, len(tests))
	failedAt := make(map[string]time.Time)
	var device, other, failedDevice, failedLast []*ManagedTest
	for _, test := range tests {
		if test == nil {
			continue
		}
		present[test.ID] = true
		if !deviceEvidenceMayBeDue(settings, test) {
			continue
		}
		hasDevice := runHasDeviceObserver(test.Groups)
		value, _ := deviceEvidenceFailed.Load(test.ID)
		failure, failed := value.(deviceEvidenceFailure)
		if failed && failure.manifestSHA256 == archivedManifestDigest(test) {
			failedAt[test.ID] = failure.at
			if hasDevice && !failure.noSpace {
				failedDevice = append(failedDevice, test)
			} else {
				failedLast = append(failedLast, test)
			}
		} else if hasDevice {
			device = append(device, test)
		} else {
			other = append(other, test)
		}
	}
	deviceEvidenceFailed.Range(func(id, _ any) bool {
		if !present[id.(string)] {
			deviceEvidenceFailed.Delete(id)
		}
		return true
	})
	oldestFirst := func(a, b *ManagedTest) int { return failedAt[a.ID].Compare(failedAt[b.ID]) }
	slices.SortStableFunc(failedDevice, oldestFirst)
	early := min(len(failedDevice), maxDeviceEvidenceRunsRetriedEarly)
	last := slices.Concat(failedDevice[early:], failedLast)
	slices.SortStableFunc(last, oldestFirst)
	return slices.Concat(device, failedDevice[:early], other, last)
}

// archivedManifestDigest is the digest of the run's manifest as this
// controller holds it in memory, empty when it has none.
func archivedManifestDigest(test *ManagedTest) string {
	if test.Archive == nil {
		return ""
	}
	return test.Archive.ManifestSHA256
}

// deviceEvidenceDeletion is one publication's deletion: the files to leave
// out, the manifest that records it, and what the audit event says of it.
type deviceEvidenceDeletion struct {
	names    map[string]bool
	manifest []byte
	days     int
	files    map[string]int
	bytes    map[string]int64
}

// newDeviceEvidenceDeletion counts the named device files of manifest, whose
// device list keeps the files that are deleted.
func newDeviceEvidenceDeletion(manifest *RunArchiveManifest, names []string, days int) *deviceEvidenceDeletion {
	deletion := &deviceEvidenceDeletion{names: map[string]bool{}, days: days, files: map[string]int{}, bytes: map[string]int64{}}
	for _, name := range names {
		deletion.names[name] = true
		kind, _, _, _ := protocol.ParseDeviceArtifactName(name)
		deletion.files[kind]++
		for _, device := range manifest.DeviceArtifacts {
			if device.Name == name {
				deletion.bytes[kind] += device.Bytes
				break
			}
		}
	}
	return deletion
}

// deviceDeletionHeld reports a run whose device files must be kept now: the
// deletion is switched off, waits after a start, or the run is kept longer.
func (tr *TestRunner) deviceDeletionHeld(ctx context.Context, test *ManagedTest, record *storage.RunArchiveRecord) bool {
	if tr.deviceDeletionWaits.Load() {
		return true
	}
	_, expired := tr.expiredDeviceRetention(ctx, test, record)
	return !expired
}

// dropHeldDeviceDeletion drops a publication that was uploaded before its
// controller stopped when it deletes device files that must be kept now.
// Another change it carries is made again by a refresh of its own. The caller
// holds the archive commit fence.
func (tr *TestRunner) dropHeldDeviceDeletion(ctx context.Context, job *storage.ArchiveFinalizationJob, test *ManagedTest, only bool) (bool, error) {
	if !tr.deviceDeletionHeld(ctx, test, &job.ArchiveRecord) {
		return false, nil
	}
	if !only {
		if _, err := tr.archiveRefreshOutbox().BumpArchiveRefreshJob(job.TestID); err != nil {
			return true, err
		}
	}
	slog.Info("an interrupted deletion of old device files is not completed: the deletion is switched off or waits, or this run is kept longer or its retention could not be told", "test_id", job.TestID)
	return true, tr.abandonDeviceRetentionPublication(job)
}

// errCataloguedManifestGone marks a catalogued archive that has no manifest
// any more, so there is no older copy to keep.
var errCataloguedManifestGone = errors.New("the catalogued archive manifest is gone")

// uploadedDeviceDeletion is what a version of a run's archive, uploaded
// before its controller stopped, deletes from the catalogued one, nil when it
// deletes nothing. only says that it changes nothing else; it is told even
// when the catalogued manifest cannot be read.
func (tr *TestRunner) uploadedDeviceDeletion(ctx context.Context, testID string, uploaded *RunArchiveManifest, data []byte) (deletion *deviceEvidenceDeletion, only bool, err error) {
	record := uploaded.DeviceEvidenceDeleted
	if record == nil {
		return nil, false, nil
	}
	current, err := tr.archiveStore.GetRunArchive(testID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && current == nil {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if replaced := strings.ToLower(strings.TrimSpace(current.ManifestSHA256)); replaced != "" && slices.Contains(record.ReplacedManifests, replaced) {
		content, err := manifestContentDigest(data)
		only = err == nil && content == record.ContentSHA256
	}
	catalogued, err := catalogArchiveManifest(ctx, current)
	if err != nil {
		gone := errors.Is(err, errRunArchiveUnreadable) && gcerrors.Code(err) == gcerrors.NotFound
		if archiveRecordBackend(current) == archiveBackendFilesystem {
			gone = errors.Is(err, fs.ErrNotExist)
		}
		if gone {
			err = fmt.Errorf("%w: %w", errCataloguedManifestGone, err)
		}
		return nil, only, err
	}
	names := slices.Clone(record.Files)
	if before := catalogued.DeviceEvidenceDeleted; before != nil {
		names = slices.DeleteFunc(names, func(name string) bool { return slices.Contains(before.Files, name) })
	}
	if len(names) == 0 {
		return nil, false, nil
	}
	return newDeviceEvidenceDeletion(uploaded, names, record.RetentionDays), only, nil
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
	if !known || !deviceEvidenceExpired(expiresAt, known) {
		return 0, false
	}
	return deviceEvidenceRunRetention(settings, test), true
}

// deviceEvidenceToDelete is what a new version of record's materialized
// archive leaves out, nil when nothing is due. only says that the new
// version differs from record's in nothing else.
func (tr *TestRunner) deviceEvidenceToDelete(ctx context.Context, test *ManagedTest, record *storage.RunArchiveRecord, only bool) (*deviceEvidenceDeletion, error) {
	if tr.deviceDeletionWaits.Load() {
		return nil, nil // nothing is deleted before the first pass after a start
	}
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
	deletion := newDeviceEvidenceDeletion(manifest, names, int(retention/(24*time.Hour)))
	manifest.Artifacts = slices.DeleteFunc(manifest.Artifacts, func(artifact RunArchiveArtifact) bool {
		return artifact.RecordType == runArchiveDeviceRecordType && deletion.names[artifact.Name]
	})
	deleted := &RunArchiveDeviceDeletion{DeletedAt: time.Now().UTC().Truncate(time.Second), RetentionDays: deletion.days}
	if before := manifest.DeviceEvidenceDeleted; before != nil {
		deleted.Files = slices.Clone(before.Files)
		if content, err := manifestContentDigest(data); only && err == nil && content == before.ContentSHA256 {
			deleted.ReplacedManifests = slices.Clone(before.ReplacedManifests)
		}
	}
	deleted.Files = append(deleted.Files, names...)
	manifest.DeviceEvidenceDeleted = deleted
	if only {
		if deletion.manifest, err = json.Marshal(manifest); err != nil {
			return nil, err
		}
		deleted.ReplacedManifests = append(deleted.ReplacedManifests, sha256BytesHex(data))
		if deleted.ContentSHA256, err = manifestContentDigest(deletion.manifest); err != nil {
			return nil, err
		}
	}
	if deletion.manifest, err = json.MarshalIndent(manifest, "", "  "); err != nil {
		return nil, err
	}
	return deletion, nil
}

// manifestContentDigest is a manifest's digest without its record of deleted
// device files, whatever the order and layout of its fields.
func manifestContentDigest(data []byte) (string, error) {
	var fields map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&fields); err != nil {
		return "", err
	}
	delete(fields, "device_evidence_deleted")
	content, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	return sha256BytesHex(content), nil
}

// archiveManifestIsPinned reports whether record's archive holds the data a
// saved selection pinned by manifest digest: it is that manifest, or one that
// replaced it with nothing changed but the deletion of expired device files.
func archiveManifestIsPinned(record *storage.RunArchiveRecord, pinned string) bool {
	current := strings.TrimSpace(record.ManifestSHA256)
	if current == "" || pinned == "" {
		return false
	}
	return strings.EqualFold(current, pinned) || slices.Contains(replacedArchiveManifests(record), strings.ToLower(pinned))
}

// replacedArchiveManifests are the digests of the manifests record's archive
// replaced with nothing changed but the deletion of expired device files.
func replacedArchiveManifests(record *storage.RunArchiveRecord) []string {
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil || manifest.DeviceEvidenceDeleted == nil || len(manifest.DeviceEvidenceDeleted.ReplacedManifests) == 0 {
		return nil
	}
	data, err := readLocalFileLimitedContext(context.Background(), record.ManifestPath, maxArchiveManifestDownloadBytes)
	if err != nil || !strings.EqualFold(sha256BytesHex(data), strings.TrimSpace(record.ManifestSHA256)) {
		return nil
	}
	if content, err := manifestContentDigest(data); err != nil || content != manifest.DeviceEvidenceDeleted.ContentSHA256 {
		return nil // something else changed too
	}
	return manifest.DeviceEvidenceDeleted.ReplacedManifests
}

// adoptPinnedManifests names each run's archive by the digest the query's
// saved inputs pinned when it only lost expired device files since, so those
// inputs still compare as unchanged.
func adoptPinnedManifests(q storage.AnalyticsQuery, response *NativeArchiveResponse) {
	if response == nil {
		return
	}
	adopt := func(series *NativeArchiveSeries, pinned string) {
		if series != nil && slices.Contains(series.replacedManifests, strings.ToLower(pinned)) {
			series.archiveManifestSHA256 = pinned
		}
	}
	if pins := q.BrowserInputs; pins != nil {
		adopt(&response.Current, pins.Current.ManifestSHA256)
		if pins.Baseline != nil {
			adopt(response.Baseline, pins.Baseline.ManifestSHA256)
		}
	}
	if pins := q.PanelInputs; pins != nil {
		adopt(&response.Current, pins.Current.ManifestSHA256)
		if pins.Baseline != nil {
			adopt(response.Baseline, pins.Baseline.ManifestSHA256)
		}
	}
}

// recordDeviceEvidenceDeletion writes the audit event of a committed
// deletion: how much was deleted and why, never a device or a file.
func (tr *TestRunner) recordDeviceEvidenceDeletion(test *ManagedTest, deletion *deviceEvidenceDeletion) {
	if tr == nil || tr.scenarioStore == nil || test == nil || deletion == nil {
		return
	}
	if err := tr.scenarioStore.SaveAuditEvent(&storage.AuditEvent{
		ID: uuid.NewString(), Action: "archive.retention.device_evidence_delete", Status: "success",
		ActorType: "system", ActorSubject: "archive-retention", ActorDisplayName: "Archive retention",
		ProjectID: normalizeProjectID(test.ProjectID), ResourceType: "test", ResourceID: test.ID,
		Details: map[string]any{
			"files": len(deletion.names), "files_by_kind": deletion.files, "bytes_by_kind": deletion.bytes,
			"device_evidence_retention_days": deletion.days,
		},
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		slog.Warn("could not write the audit event of deleted device files", "test_id", test.ID, "files", len(deletion.names),
			"files_by_kind", deletion.files, "bytes_by_kind", deletion.bytes, "device_evidence_retention_days", deletion.days, "error", err)
	}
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

// deviceEvidenceSweeper runs the deletion from the cleanup loop. The first
// pass waits one interval after a version of the controller first leads on an
// archive root, so an admin who just upgraded can still change the setting.
type deviceEvidenceSweeper struct {
	server *Server
	next   time.Time
}

// tick is one turn of the loop at now, on the leading controller.
func (w *deviceEvidenceSweeper) tick(ctx context.Context, now time.Time) {
	if w.next.IsZero() {
		w.next = now.Add(w.server.firstDeviceEvidencePassWait(ctx, now))
		runWithOwnDeadline(ctx, deviceEvidenceSweepTimeout, func(ctx context.Context) {
			w.server.announceDeviceEvidenceDeletion(ctx, w.next)
		})
		return
	}
	if now.Before(w.next) {
		return
	}
	w.next = now.Add(deviceEvidenceSweepInterval)
	w.server.renewDeviceFirstPass(now)
	if w.server.runner != nil {
		w.server.runner.deviceDeletionWaits.Store(false)
	}
	runWithOwnDeadline(ctx, deviceEvidenceSweepTimeout, w.server.deleteExpiredDeviceEvidence)
}

// deviceFirstPass is the file, in deviceRetentionMarkerDir under the archive
// root, that remembers over restarts when the first pass of a controller
// version is due. A controller that never runs for an hour deletes too that
// way. No refresh token has its name.
//
// ID is random and is also stored in the database. The time counts only while
// both are the same, and every pass renews them before it deletes: a database
// restored from before a deletion, or from before an upgrade, does not have
// the file's ID, so the controller waits the full interval on it.
type deviceFirstPass struct {
	ID      string    `json:"id"`
	Version string    `json:"version"`
	Due     time.Time `json:"due"`
}

const (
	deviceFirstPassFile       = "first_pass.json"
	deviceFirstPassSettingKey = "archive.device_retention.first_pass_id"
)

// deviceRetentionBuildVersion names the running build, a different one after
// every upgrade.
var deviceRetentionBuildVersion = func() string {
	return deviceRetentionBuildName(buildinfo.Get(), executableDigest)
}

// deviceRetentionBuildName is the build's version, commit and time. A build
// that carries neither commit nor time, or was made from changed sources, has
// the same ones as the next such build: the digest of its executable tells
// them apart.
func deviceRetentionBuildName(build buildinfo.Info, digest func() string) string {
	name := strings.TrimSpace(build.Version + " " + build.Commit + " " + build.BuildTime)
	if build.Commit == "" && build.BuildTime == "" || strings.Contains(build.Version, "dirty") {
		name = strings.TrimSpace(name + " " + digest())
	}
	return name
}

// executableDigest is the SHA-256 of the running executable, read once. Where
// it cannot be read it is a random name, so every start counts as a new build.
var executableDigest = sync.OnceValue(func() string {
	unknown := "unknown-" + uuid.NewString()
	path, err := os.Executable()
	if err != nil {
		return unknown
	}
	file, err := os.Open(path)
	if err != nil {
		return unknown
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return unknown
	}
	return hex.EncodeToString(hash.Sum(nil))
})

// firstDeviceEvidencePassWait is how long after now the first pass comes: an
// interval for a version that is new on this archive root or this database,
// the rest of it after a restart, and never less than deviceEvidenceRestartWait. Where the
// time cannot be stored, every start waits the interval.
func (s *Server) firstDeviceEvidencePassWait(ctx context.Context, now time.Time) time.Duration {
	if !s.deletesDeviceEvidence() {
		return deviceEvidenceSweepInterval
	}
	if deviceEvidenceRetentionDays(s.deviceEvidenceRetentionSettings()) == keepDeviceEvidence {
		// Switched off: the start that switches it on waits the interval.
		if err := s.forgetDeviceFirstPass(); err != nil {
			slog.Warn("could not remove the stored time of the first deletion of old device files", "error", err)
		}
		return deviceEvidenceSweepInterval
	}
	root := s.runner.runnerArchiveRoot()
	var stored deviceFirstPass
	data, err := readLocalFileLimitedContext(ctx, s.deviceFirstPassPath(), 4<<10)
	if err == nil {
		err = json.Unmarshal(data, &stored)
	}
	if err == nil && stored.Version == deviceRetentionBuildVersion() && !stored.Due.IsZero() && s.deviceFirstPassIsOfThisDatabase(stored) {
		// The wall clock decides here: the time was stored by another process.
		if wait := stored.Due.Sub(now); wait <= deviceEvidenceSweepInterval {
			return max(wait, deviceEvidenceRestartWait)
		}
		// Further ahead than any wait: the clock was set back. Stored again
		// below, or short sessions would never reach it.
	}
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return deviceEvidenceSweepInterval // no archive yet: nothing to delete
	}
	if err := s.storeDeviceFirstPass(now.Add(deviceEvidenceSweepInterval)); err != nil {
		slog.Warn("could not store when the first deletion of old device files is due; every start of this controller waits an hour for it", "error", err)
	}
	return deviceEvidenceSweepInterval
}

func (s *Server) deviceFirstPassPath() string {
	return filepath.Join(s.runner.runnerArchiveRoot(), deviceRetentionMarkerDir, deviceFirstPassFile)
}

// deviceFirstPassIsOfThisDatabase reports a file whose ID is the one in the
// database. When the database cannot say, it is not.
func (s *Server) deviceFirstPassIsOfThisDatabase(stored deviceFirstPass) bool {
	if stored.ID == "" || s.runner.settingsStore == nil {
		return false
	}
	id, err := s.runner.settingsStore.GetSetting(deviceFirstPassSettingKey)
	return err == nil && id == stored.ID
}

// renewDeviceFirstPass gives the stored time a new ID before a pass deletes
// anything, so no database from before the pass matches it. The pass still
// runs when that fails: then there is no file, unless the old one could not
// be removed.
func (s *Server) renewDeviceFirstPass(now time.Time) {
	if !s.deletesDeviceEvidence() {
		return
	}
	var err error
	if deviceEvidenceRetentionDays(s.deviceEvidenceRetentionSettings()) == keepDeviceEvidence {
		err = s.forgetDeviceFirstPass()
	} else if _, statErr := os.Stat(s.runner.runnerArchiveRoot()); statErr == nil {
		err = s.storeDeviceFirstPass(now)
	}
	if err != nil {
		slog.Warn("could not renew the stored time of the first deletion of old device files; the next start of this controller may wait an hour for it", "error", err)
	}
}

// forgetDeviceFirstPass removes the stored time, and its ID from the
// database for a file on another controller's disk.
func (s *Server) forgetDeviceFirstPass() error {
	err := os.Remove(s.deviceFirstPassPath())
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	settings := s.runner.settingsStore
	if settings == nil {
		return err
	}
	id, readErr := settings.GetSetting(deviceFirstPassSettingKey)
	if readErr == nil && id != "" {
		readErr = settings.SaveSetting(deviceFirstPassSettingKey, "")
	}
	return errors.Join(err, readErr)
}

// storeDeviceFirstPass stores the time under a new ID, in the database and in
// the file. The old file goes first: after a stop or a failed write there is
// no file, rather than one whose ID a restored backup may hold, and the next
// start waits the interval. The new file is written in one step, so another
// controller on the same archive root never reads a part of it.
func (s *Server) storeDeviceFirstPass(due time.Time) error {
	if s.runner.settingsStore == nil {
		return errors.New("no settings store")
	}
	first := deviceFirstPass{ID: uuid.NewString(), Version: deviceRetentionBuildVersion(), Due: due.UTC()}
	data, err := json.Marshal(first)
	if err != nil {
		return err
	}
	path := s.deviceFirstPassPath()
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := s.runner.settingsStore.SaveSetting(deviceFirstPassSettingKey, first.ID); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), deviceFirstPassFile+".*")
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err == nil {
		err = os.Rename(file.Name(), path)
	}
	if err != nil {
		_ = os.Remove(file.Name())
	}
	return err
}

// announceDeviceEvidenceDeletion logs, once after a start, how many runs the
// deletion is about to change, from when, and what changes that.
func (s *Server) announceDeviceEvidenceDeletion(ctx context.Context, begins time.Time) {
	if !s.deletesDeviceEvidence() {
		return
	}
	settings := s.deviceEvidenceRetentionSettings()
	days := deviceEvidenceRetentionDays(settings)
	const change = "Settings, Archive & HAR retention, Device evidence retention days (-1 keeps the files), or " + envDeviceEvidenceRetentionDays + " (off keeps them)"
	if _, _, understood := deviceEvidenceRetentionOverride(); !understood {
		slog.Warn("the value of "+envDeviceEvidenceRetentionDays+" is not a whole number of days APEX can use, so old device files are kept; set a number such as 30, or off", "variable", envDeviceEvidenceRetentionDays)
	}
	if days == keepDeviceEvidence {
		slog.Info("deletion of old device videos, screenshots and device logs is switched off", "change_with", change)
		return
	}
	runs, unread := 0, 0
	for _, test := range s.runner.listOperationalTestSnapshots() {
		if ctx.Err() != nil {
			unread++
			continue
		}
		if !deviceEvidenceMayBeDue(settings, test) {
			continue
		}
		due, err := s.runner.dueDeviceEvidence(ctx, test.ID)
		if err != nil {
			unread++
		} else if due != nil {
			runs++
		}
	}
	slog.Info("runs with device videos, screenshots or device logs past their retention; the files are deleted from the run archives and cannot be brought back",
		"runs", runs, "runs_not_checked", unread, "retention_days", days, "deletion_begins", begins.UTC().Format(time.RFC3339), "change_with", change)
}

// deletesDeviceEvidence reports a controller that can run the deletion.
func (s *Server) deletesDeviceEvidence() bool {
	tr := s.runner
	return tr != nil && tr.testStore != nil && tr.archiveStore != nil && tr.archiveRefreshOutbox() != nil && tr.archiveFinalizationOutbox() != nil && tr.runnerExecutionSlot() == 0
}

// deviceEvidenceMayBeDue rules out, from memory alone, the runs that are not
// finished or still inside their retention.
func deviceEvidenceMayBeDue(settings ArchiveRetentionSettings, test *ManagedTest) bool {
	if test == nil || !isTerminalTestStatus(test.Status) {
		return false
	}
	return deviceEvidenceExpired(deviceEvidenceExpiresAt(settings, test, test.Archive))
}

// deleteExpiredDeviceEvidence republishes, without their device files, the
// archives whose device evidence is past its retention. A run that fails is
// logged and tried again by a later sweep, after the runs that did not fail
// (deviceEvidenceSweepOrder). A controller that no longer leads stops at once.
func (s *Server) deleteExpiredDeviceEvidence(ctx context.Context) {
	if !s.deletesDeviceEvidence() {
		return
	}
	tr := s.runner
	tr.forgetStaleDeviceRetentionMarks()
	settings := s.deviceEvidenceRetentionSettings()
	if deviceEvidenceRetentionDays(settings) == keepDeviceEvidence {
		return
	}
	pending, err := tr.supersededArchiveBytes()
	if err != nil {
		slog.Warn("no expired device evidence is deleted in this pass: the old archive copies could not be listed", "error", err)
		return
	}
	published, failed, noRoom, waiting, large := 0, 0, 0, 0, 0
	var largeRun string
	var largeBytes int64
	defer func() {
		if waiting > 0 {
			slog.Info("some expired device evidence waits for a later pass: old archive copies must be removed first",
				"runs", waiting, "copies_bytes", pending, "other_runs_not_checked", waiting+large >= maxDeviceEvidenceRunsSkipped)
		}
		if large > 0 {
			slog.Warn("the archives of some runs are larger than all old archive copies may be together, so their expired device files are deleted only in a pass that starts with one of them while no old copy waits; they are tried again at the next pass",
				"runs", large, "test_id", largeRun, "archive_bytes", largeBytes, "limit_bytes", maxDeviceEvidencePendingBytes)
		}
		if noRoom > 0 {
			slog.Warn("not enough free disk to delete the expired device evidence of some runs; it is tried again at the next pass", "runs", noRoom)
		}
	}()
	for _, test := range deviceEvidenceSweepOrder(settings, tr.listOperationalTestSnapshots()) {
		if ctx.Err() != nil || published >= maxDeviceEvidenceRunsPerSweep {
			return
		}
		if failed >= maxDeviceEvidenceRunsFailed {
			slog.Warn("the other expired device evidence waits for the next pass: too many runs failed in this one", "runs_failed", failed)
			return
		}
		if pending >= maxDeviceEvidencePendingBytes {
			slog.Info("the other expired device evidence waits for the next pass: old archive copies must be removed first", "copies_bytes", pending)
			return
		}
		written, done, err := tr.deleteRunDeviceEvidence(ctx, test.ID, pending)
		if errors.Is(err, errDeviceDeletionPending) || errors.Is(err, errDeviceDeletionNoRoom) {
			// It could be read, and only waits for room. That does not show that
			// its publication would no longer run out of disk.
			if value, _ := deviceEvidenceFailed.Load(test.ID); value != nil && !value.(deviceEvidenceFailure).noSpace {
				deviceEvidenceFailed.Delete(test.ID)
			}
		} else if err == nil {
			deviceEvidenceFailed.Delete(test.ID)
		}
		if errors.Is(err, errDeviceDeletionPending) {
			// Only this run does not fit; a smaller one still may.
			if written <= maxDeviceEvidencePendingBytes {
				waiting++
			} else if large++; large == 1 {
				largeRun, largeBytes = test.ID, written
			}
			if waiting+large >= maxDeviceEvidenceRunsSkipped {
				return // the space is nearly used up: do not read every other run for it
			}
			continue
		}
		if errors.Is(err, errDeviceDeletionNoRoom) {
			noRoom++
			continue
		}
		if err != nil && (errors.Is(err, errNotExecutionLeader) || !tr.isExecutionLeader()) {
			// Every other run would end the same way.
			slog.Info("the deletion of expired device evidence stops: this controller no longer leads; the leading controller goes on with it", "test_id", test.ID, "error", err)
			return
		}
		pending += written
		if done && err == nil {
			published++
		}
		if err != nil {
			failed++
			// Also when the run failed before: with its old time it would stay
			// the first of the failed ones.
			deviceEvidenceFailed.Store(test.ID, deviceEvidenceFailure{manifestSHA256: archivedManifestDigest(test), at: time.Now(), noSpace: isArchiveSpaceError(err)})
			if errors.Is(err, errDeviceEvidenceNotChecked) {
				slog.Warn("could not check whether a finished run has device files past their retention; it is tried again", "test_id", test.ID, "error", err)
			} else {
				slog.Warn("device evidence past its retention was not deleted yet; it is tried again", "test_id", test.ID, "error", err)
			}
		}
		if isArchiveSpaceError(err) {
			slog.Warn("no disk space to republish an archive; no other expired device evidence is deleted until the next pass")
			return
		}
	}
}

// supersededArchiveBytes is the local disk held by archive versions that
// were replaced and are waiting to be removed.
func (tr *TestRunner) supersededArchiveBytes() (int64, error) {
	outbox, ok := tr.archiveStore.(archiveVersionCleanupOutbox)
	if !ok {
		return 0, nil
	}
	jobs, err := outbox.ListArchiveVersionCleanupJobs(1000)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, job := range jobs {
		if job == nil {
			continue
		}
		size, err := archiveDirectoryBytes(job.ArchiveRecord.ArchivePath)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, err
		}
		total += size
	}
	return total, nil
}

// archiveDirectoryBytes is the size of the files in an archive directory.
func archiveDirectoryBytes(dir string) (int64, error) {
	if strings.TrimSpace(dir) == "" {
		return 0, nil
	}
	var total int64
	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		info, err := entry.Info()
		if err == nil {
			total += info.Size()
		}
		return err
	})
	return total, err
}

// dueDeviceDeletion is a run whose device files are due for deletion.
type dueDeviceDeletion struct {
	test *ManagedTest
	// copyBytes is what its archive holds without them: the new version.
	copyBytes int64
}

// dueDeviceEvidence reports the run's device files that are due for
// deletion, nil when there are none.
func (tr *TestRunner) dueDeviceEvidence(ctx context.Context, testID string) (*dueDeviceDeletion, error) {
	record, err := tr.archiveStore.GetRunArchive(testID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && record == nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if settled, ok := deviceEvidenceSettled.Load(testID); ok && settled == record.ManifestSHA256 && record.ManifestSHA256 != "" {
		return nil, nil
	}
	durable, err := tr.testStore.GetTest(testID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && durable == nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !isTerminalTestStatus(durable.Status) || durable.ExecutionSlot != 0 && recordEffectivePlacementState(durable) != "completed" {
		return nil, nil
	}
	test := managedTestFromRecord(durable)
	if _, expired := tr.expiredDeviceRetention(ctx, test, record); !expired {
		return nil, nil
	}
	manifest, err := catalogArchiveManifest(ctx, record)
	if err != nil {
		return nil, err
	}
	names := expiredDeviceFiles(manifest)
	if len(names) == 0 {
		deviceEvidenceSettled.Store(testID, record.ManifestSHA256)
		return nil, nil
	}
	due := &dueDeviceDeletion{test: test}
	for _, artifact := range manifest.Artifacts {
		if !slices.Contains(names, artifact.Name) {
			due.copyBytes += max(artifact.SizeBytes, 0)
		}
	}
	return due, nil
}

// admitDeviceDeletion decides whether there is room for one more archive
// copy of size bytes next to the pending ones.
func (tr *TestRunner) admitDeviceDeletion(size, pending int64) error {
	if pending > 0 && size > maxDeviceEvidencePendingBytes-pending {
		return errDeviceDeletionPending
	}
	free, err := optionalEvidenceFreeBytes(existingParent(tr.runnerArchiveRoot()))
	if err != nil {
		return fmt.Errorf("read the free disk of the archive root: %w", err)
	}
	if (free-deviceEvidenceFreeSpaceReserve)/deviceEvidenceFreeSpaceCopies < size {
		return errDeviceDeletionNoRoom
	}
	return nil
}

// existingParent is path, or its nearest parent that exists.
func existingParent(path string) string {
	for {
		if _, err := os.Stat(path); err == nil || filepath.Dir(path) == path {
			return path
		}
		path = filepath.Dir(path)
	}
}

// deleteRunDeviceEvidence deletes one run's expired device files, while
// pending bytes of archive copies wait to be removed. It reports the bytes
// of the copy it left on disk, or did not have the room to write, and whether
// it started a publication.
func (tr *TestRunner) deleteRunDeviceEvidence(ctx context.Context, testID string, pending int64) (int64, bool, error) {
	unlock := tr.lockArchiveCommitFence(testID)
	defer unlock()
	if !tr.isExecutionLeader() {
		return 0, false, errNotExecutionLeader
	}
	ctx, stop := publicationContext(ctx)
	defer stop()
	ctx, cancel := tr.archiveOperationContext(ctx)
	defer cancel()
	due, err := tr.dueDeviceEvidence(ctx, testID)
	if err != nil {
		return 0, false, fmt.Errorf("%w: %w", errDeviceEvidenceNotChecked, err)
	}
	if due == nil {
		return 0, false, nil
	}
	// A publication already under way is left to its worker, which leaves
	// the expired files out of the version it makes.
	if job, err := tr.archiveFinalizationOutbox().GetArchiveFinalizationJob(testID); err == nil && job != nil {
		return 0, false, nil
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	if err := tr.admitDeviceDeletion(due.copyBytes, pending); err != nil {
		return due.copyBytes, false, err
	}
	refresh, err := tr.archiveRefreshOutbox().BumpArchiveRefreshJob(testID)
	if err != nil {
		return 0, false, err
	}
	// Generation 1: no other change waits for this refresh. It is marked before
	// anything else, or the retry worker would take it for a change to the run
	// and announce it.
	retentionOnly := refresh.Generation == 1
	if retentionOnly {
		if err := tr.markDeviceRetentionOnlyRefresh(refresh.IntentToken); err != nil {
			_, dropErr := tr.archiveRefreshOutbox().DeleteArchiveRefreshJobIfToken(testID, refresh.IntentToken)
			tr.forgetDeviceRetentionOnlyRefresh(refresh.IntentToken)
			return 0, false, errors.Join(fmt.Errorf("mark a deletion-only refresh: %w", err), dropErr)
		}
	}
	job, rebound, err := tr.archiveRefreshOutbox().RebindArchiveRefreshToFinalization(testID, refresh.IntentToken)
	if err != nil || !rebound || job == nil {
		return 0, false, err
	}
	// The job is synchronized from the store as it is processed.
	if retentionOnly {
		ctx = context.WithValue(ctx, deviceDeletionAdmittedKey{}, true)
	}
	if err := tr.processArchiveFinalizationJobUnderFence(ctx, job, due.test); err != nil {
		if retentionOnly {
			if abandonErr := tr.abandonDeviceRetentionPublication(job); abandonErr != nil {
				return due.copyBytes, true, errors.Join(err, abandonErr)
			}
			return 0, true, err
		}
		tr.markArchiveFinalizationFailed(job.TestID, job.IntentToken, err)
		return due.copyBytes, true, err
	}
	return due.copyBytes, true, nil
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
