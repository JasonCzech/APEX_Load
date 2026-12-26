package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Only a missing private source can use this path. A corrupt or unreadable local
// source still follows normal validation and prepared-manifest repair. The immutable manifest is uploaded last; matching
// its durable digest proves this exact publication completed before source loss.
func (tr *TestRunner) recoverUploadedArchiveWithoutSource(ctx context.Context, job *storage.ArchiveFinalizationJob, durable *storage.TestRecord) (bool, error) {
	if durable == nil || tr.archiveFinalizationOutbox() == nil {
		return false, nil
	}
	if _, ok := tr.archiveStore.(incarnationArchiveFinalizationStore); !ok {
		return false, nil
	}
	record := &job.ArchiveRecord
	if archiveRecordBackend(record) == archiveBackendFilesystem {
		return false, nil
	}
	if err := validateArchivePublicationPaths(record); err == nil || !errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if job.TestID != durable.ID || record.TestID != job.TestID || durable.EndTime == nil || !isTerminalTestStatus(durable.Status) {
		return true, errors.New("pending archive recovery requires the exact durable terminal run")
	}
	// A newly queued refresh still points to the previous catalog version. Leave
	// that case to normal catalog materialization, never recover the old version
	// as though it were the new opaque intent.
	expected := *record
	if err := bindArchiveRecordToFinalizationVersion(&expected, job.IntentToken); err != nil {
		return true, err
	}
	if expected.ArchiveURI != record.ArchiveURI || expected.ManifestURI != record.ManifestURI {
		return false, nil
	}
	if err := validatePublishedArchiveSourceRecord(record); err != nil {
		return true, err
	}
	runtime, err := archiveMaterializationRuntime(currentArchiveBackend(), record)
	if err != nil {
		return true, err
	}
	bucket, err := openArchiveObjectBucket(ctx, runtime)
	if err != nil {
		return true, err
	}
	defer bucket.Close()
	data, err := readArchiveObjectLimited(ctx, bucket, runtime.objectKey(record.TestID, runArchiveManifestFileName), maxArchiveManifestDownloadBytes)
	if err != nil {
		return true, fmt.Errorf("pending archive source unavailable; read immutable commit marker: %w", err)
	}
	inspection, err := tr.validateArchiveFinalizationSource(job, record, durable, data)
	if err != nil {
		return true, err
	}
	identity := inspection.identity
	if err := tr.bindArchiveFinalizationLease(identity); err != nil {
		return true, err
	}
	// The crash may precede creation of the snapshot-backfill dirty intent.
	// Schedule one normal refresh atomically with catalog completion, preserving
	// any newer dirty token. Never edit an already uploaded immutable version.
	// A version that only lost its expired device files skipped no such step;
	// a refresh would rewrite it, and saved comparisons would read as stale.
	test := managedTestFromRecord(durable)
	canDrop := tr.archiveRefreshOutbox() != nil && tr.isExecutionLeader()
	deviceDeletion, deviceDeletionOnly, err := tr.uploadedDeviceDeletion(ctx, job.TestID, inspection.manifest, data)
	if err != nil {
		// The files of a held deletion may still be in the catalogued version:
		// the job is tried again rather than committed on a failed read.
		if canDrop && !errors.Is(err, errCataloguedManifestGone) && tr.deviceDeletionHeld(ctx, test, record) {
			return true, fmt.Errorf("an interrupted deletion of old device files must not be completed now, and the current archive could not be read: %w", err)
		}
		slog.Warn("could not tell which device files an interrupted publication deleted; the deletion gets no audit event", "test_id", job.TestID, "error", err)
	}
	marked, err := tr.deviceRetentionOnlyRefresh(job.RefreshToken)
	if err != nil {
		return true, err
	}
	deviceDeletionOnly = deviceDeletionOnly || marked
	identity.RequireAdjunctRefresh = !deviceDeletionOnly
	identity.AnnounceNothing = deviceDeletionOnly
	if deviceDeletion != nil && canDrop {
		if dropped, err := tr.dropHeldDeviceDeletion(ctx, job, test, deviceDeletionOnly); dropped || err != nil {
			return true, err
		}
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	if !tr.isExecutionLeader() {
		return true, errNotExecutionLeader
	}
	committed, err := tr.commitArchiveFinalization(ctx, job, identity, inspection.manifest)
	if err != nil {
		return true, err
	}
	if committed {
		if marked {
			tr.forgetDeviceRetentionOnlyRefresh(job.RefreshToken)
		}
		tr.recordDeviceEvidenceDeletion(test, deviceDeletion)
		tr.attachFinalizedRunArchive(job.TestID, record, identity)
	}
	return true, nil
}
