package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// expiredDeviceRun is a published run of the given age with a video segment,
// a screenshot, a file that only looks like evidence and a transactions file.
func expiredDeviceRun(t *testing.T, age time.Duration) (*Server, *storage.RunArchiveRecord) {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	server, store := baselineTestServer(t)
	enableTrustedHeaderAuth(t, server)
	id := "device-run"
	end := time.Now().UTC().Add(-age).Truncate(time.Second)
	start := end.Add(-time.Minute)
	root := filepath.Join(resolveArchiveRoot(), id)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	video := deviceEntry(deviceVideoName, protocol.ArtifactDeviceVideo, deviceVideoBytes, 1)
	shot := deviceEntry(deviceShotName, protocol.ArtifactDeviceScreenshot, deviceShotBytes, 2)
	files := map[string][]byte{deviceVideoName: deviceVideoBytes, deviceShotName: deviceShotBytes, "transactions.jsonl": []byte("{}\n")}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: id, TestName: id, Status: "COMPLETE", CreatedAt: start, CompletedAt: end, Provenance: RunArchiveProvenance{StartedAt: &start}, TransactionsFile: "transactions.jsonl",
		DeviceArtifacts: []RunArchiveEvidenceArtifact{video, shot},
		Artifacts: []RunArchiveArtifact{{Name: "transactions.jsonl", Kind: "dataset", Format: "jsonl", RecordType: "transactions", SizeBytes: 3, SHA256: sha256BytesHex([]byte("{}\n"))},
			{Name: deviceVideoName, Kind: "evidence", Format: "mp4", RecordType: runArchiveDeviceRecordType, SizeBytes: video.Bytes, SHA256: video.SHA256},
			{Name: deviceShotName, Kind: "evidence", Format: "png", RecordType: runArchiveDeviceRecordType, SizeBytes: shot.Bytes, SHA256: shot.SHA256}}}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, runArchiveManifestFileName)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, ProjectID: storage.DefaultProjectID, Status: "COMPLETE", Groups: []any{}, StartTime: start, EndTime: &end}); err != nil {
		t.Fatal(err)
	}
	record := &storage.RunArchiveRecord{TestID: id, SchemaVersion: archiveSchemaVersion, ArchiveBackend: archiveBackendFilesystem, ArchivePath: root, ManifestPath: path, ManifestSHA256: sha256BytesHex(data), CreatedAt: start, CompletedAt: end}
	if err := server.runner.archiveStore.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.archives[id] = record
	server.runner.tests[id] = &ManagedTest{ID: id, Name: id, ProjectID: storage.DefaultProjectID, Status: "COMPLETE", CreatedAt: start, EndedAt: &end, Archive: record}
	server.runner.mu.Unlock()
	return server, record
}

func catalogDeviceRecord(t *testing.T, server *Server) (*storage.RunArchiveRecord, *RunArchiveManifest) {
	t.Helper()
	record, err := server.runner.archiveStore.GetRunArchive("device-run")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := catalogArchiveManifest(context.Background(), record)
	if err != nil {
		t.Fatal(err)
	}
	return record, manifest
}

func requireNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s still exists: %v", filepath.Base(path), err)
	}
}

func TestExpiredDeviceEvidenceIsDeletedAndTheArchiveStillVerifies(t *testing.T) {
	server, original := expiredDeviceRun(t, 8*24*time.Hour)
	// A file the manifest does not declare as device evidence is not named.
	server.deleteExpiredDeviceEvidence(context.Background())

	record, manifest := catalogDeviceRecord(t, server)
	if record.ArchivePath == original.ArchivePath {
		t.Fatal("the archive was not republished")
	}
	deletion := manifest.DeviceEvidenceDeleted
	if deletion == nil || len(deletion.Files) != 2 || deletion.RetentionDays != 7 || deletion.DeletedAt.IsZero() || len(manifest.DeviceArtifacts) != 2 {
		t.Fatalf("deletion record %+v, device list %d", deletion, len(manifest.DeviceArtifacts))
	}
	requireNoFile(t, filepath.Join(record.ArchivePath, deviceVideoName))
	requireNoFile(t, filepath.Join(record.ArchivePath, deviceShotName))
	if data, err := os.ReadFile(filepath.Join(record.ArchivePath, "transactions.jsonl")); err != nil || string(data) != "{}\n" {
		t.Fatalf("another artifact changed: %q %v", data, err)
	}
	report := verifyRunArchiveIntegrity(record, manifest)
	if report.Status != integrityStatusVerified || !report.Verified || !strings.Contains(report.Summary, "2 device evidence files were deleted on "+deletion.DeletedAt.Format("2006-01-02")) {
		t.Fatalf("integrity %s: %s", report.Status, report.Summary)
	}
	// The old version, which still holds the files, is queued for removal.
	outbox := server.runner.archiveStore.(archiveVersionCleanupOutbox)
	jobs, err := outbox.ListArchiveVersionCleanupJobs(10)
	if err != nil || len(jobs) != 1 || jobs[0].ArchiveRecord.ArchivePath != original.ArchivePath {
		t.Fatalf("cleanup jobs %+v %v", jobs, err)
	}

	// A removal that fails stays queued and is done by a later pass.
	old := filepath.Dir(original.ArchivePath)
	if err := os.Chmod(old, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(old, 0o755) })
	failedErr := server.pruneSupersededArchiveVersion(context.Background(), &jobs[0].ArchiveRecord)
	if err := os.Chmod(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if failedErr == nil && os.Geteuid() != 0 {
		t.Fatal("a delete that could not remove the old version reported success")
	}
	if err := server.pruneSupersededArchiveVersion(context.Background(), &jobs[0].ArchiveRecord); err != nil {
		t.Fatalf("the retried delete failed: %v", err)
	}
	requireNoFile(t, filepath.Join(original.ArchivePath, deviceVideoName))
	requireNoFile(t, filepath.Join(original.ArchivePath, deviceShotName))

	// A longer setting cannot bring them back: the file is gone, not expired.
	settings := server.runner.GetSystemSettingsDurable()
	settings.ArchiveRetention.DeviceEvidenceRetentionDays = 90
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	reply := harDownloadRequest(t, server, deviceBase+"/artifacts/"+deviceVideoName, "device-editor", harEditor)
	if reply.Code != http.StatusGone || !strings.Contains(reply.Body.String(), "was deleted on") {
		t.Fatalf("download of a deleted file: %d %s", reply.Code, reply.Body.String())
	}

	// A second sweep changes nothing.
	server.deleteExpiredDeviceEvidence(context.Background())
	if again, _ := catalogDeviceRecord(t, server); again.ManifestSHA256 != record.ManifestSHA256 {
		t.Fatal("a second sweep republished the archive")
	}
}

func TestDeviceEvidenceInsideItsRetentionIsKept(t *testing.T) {
	for name, setup := range map[string]struct {
		age  time.Duration
		days int
	}{"inside the default": {age: 6 * 24 * time.Hour}, "inside a longer setting": {age: 8 * 24 * time.Hour, days: 30}} {
		t.Run(name, func(t *testing.T) {
			server, original := expiredDeviceRun(t, setup.age)
			if setup.days > 0 {
				settings := server.runner.GetSystemSettingsDurable()
				settings.ArchiveRetention.DeviceEvidenceRetentionDays = setup.days
				if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
					t.Fatal(err)
				}
			}
			server.deleteExpiredDeviceEvidence(context.Background())
			record, manifest := catalogDeviceRecord(t, server)
			if record.ManifestSHA256 != original.ManifestSHA256 || manifest.DeviceEvidenceDeleted != nil {
				t.Fatal("the archive changed")
			}
			for _, file := range []string{deviceVideoName, deviceShotName} {
				if _, err := os.Stat(filepath.Join(original.ArchivePath, file)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// Nothing that is not declared device evidence is ever named for deletion,
// whatever a manifest claims.
func TestExpiredDeviceFilesAreOnlyDeviceFiles(t *testing.T) {
	other := "device_video_" + strings.Repeat("d", 32) + "_00001.mp4"
	manifest := &RunArchiveManifest{
		DeviceArtifacts: []RunArchiveEvidenceArtifact{{Name: deviceVideoName}, {Name: "transactions.jsonl"}, {Name: "manifest.json"}, {Name: "../" + deviceShotName}, {Name: other}},
		Artifacts: []RunArchiveArtifact{{Name: deviceVideoName, RecordType: runArchiveDeviceRecordType}, {Name: "transactions.jsonl", RecordType: runArchiveDeviceRecordType},
			{Name: "manifest.json", RecordType: runArchiveDeviceRecordType}, {Name: "../" + deviceShotName, RecordType: runArchiveDeviceRecordType}, {Name: other, RecordType: "transactions"}},
	}
	if names := expiredDeviceFiles(manifest); len(names) != 1 || names[0] != deviceVideoName {
		t.Fatalf("names %v", names)
	}
}

// An object-store archive: the new version is uploaded without the files, the
// old version's objects are deleted, and this controller's cached copies go.
func TestExpiredDeviceEvidenceIsDeletedFromObjectStorage(t *testing.T) {
	server, fixture := expiredDeviceRun(t, 8*24*time.Hour)
	archive := newObjectStoreArchiveFrom(t, server, fixture, nil)
	cacheRoot := archive.materialized(t)
	probe := *archive.record
	manifest, err := catalogArchiveManifest(context.Background(), &probe)
	if err != nil {
		t.Fatal(err)
	}
	probe.ArchivePath = cacheRoot
	if err := ensureLazyArchiveArtifact(context.Background(), &probe, lazyArchiveArtifacts(manifest)[deviceVideoName], nil); err != nil {
		t.Fatal(err)
	}
	backend := currentArchiveBackend()
	bucket, err := openArchiveObjectBucket(context.Background(), backend)
	if err != nil {
		t.Fatal(err)
	}
	defer bucket.Close()
	exists := func(key string) bool {
		found, err := bucket.Exists(context.Background(), key)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	oldVideo := backend.objectKey("device-run", deviceVideoName)

	server.deleteExpiredDeviceEvidence(context.Background())
	record, updated := catalogDeviceRecord(t, server)
	if record.ArchiveURI == archive.record.ArchiveURI || updated.DeviceEvidenceDeleted == nil {
		t.Fatalf("not republished: %q %+v", record.ArchiveURI, updated.DeviceEvidenceDeleted)
	}
	version, err := archiveMaterializationRuntime(backend, record)
	if err != nil {
		t.Fatal(err)
	}
	if exists(version.objectKey("device-run", deviceVideoName)) || exists(version.objectKey("device-run", deviceShotName)) || !exists(version.objectKey("device-run", "transactions.jsonl")) {
		t.Fatal("the new version holds the wrong objects")
	}
	jobs, err := server.runner.archiveStore.(archiveVersionCleanupOutbox).ListArchiveVersionCleanupJobs(10)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("cleanup jobs %d %v", len(jobs), err)
	}
	if err := server.pruneSupersededArchiveVersion(context.Background(), &jobs[0].ArchiveRecord); err != nil {
		t.Fatal(err)
	}
	if exists(oldVideo) {
		t.Fatal("the old version's video object is still there")
	}
	// The cached copy went with the retired version.
	requireNoFile(t, filepath.Join(cacheRoot, deviceVideoName))
	probe = *record
	materialized, err := acquireArchiveMaterialized(context.Background(), &probe)
	if err != nil {
		t.Fatal(err)
	}
	defer materialized.Release()
	if report := verifyRunArchiveIntegrity(&probe, updated); report.Status != integrityStatusVerified {
		t.Fatalf("integrity %s: %s", report.Status, report.Summary)
	}
}

// A publication that fails deletes nothing, and the next pass does it.
func TestFailedDeviceEvidenceDeletionIsRetried(t *testing.T) {
	server, original := expiredDeviceRun(t, 8*24*time.Hour)
	publication := filepath.Join(resolveArchiveRoot(), "_publication")
	if err := os.WriteFile(publication, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	server.deleteExpiredDeviceEvidence(context.Background())
	record, manifest := catalogDeviceRecord(t, server)
	if record.ManifestSHA256 != original.ManifestSHA256 || manifest.DeviceEvidenceDeleted != nil {
		t.Fatal("a failed publication changed the archive")
	}
	if _, err := os.Stat(filepath.Join(original.ArchivePath, deviceVideoName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(publication); err != nil {
		t.Fatal(err)
	}
	// No job is left for the generic retry, which would rewrite adjuncts:
	// the next pass starts a deletion-only publication again.
	if _, err := server.runner.archiveFinalizationOutbox().GetArchiveFinalizationJob("device-run"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("finalization job left: %v", err)
	}
	server.deleteExpiredDeviceEvidence(context.Background())
	record, manifest = catalogDeviceRecord(t, server)
	if manifest.DeviceEvidenceDeleted == nil {
		t.Fatal("the retry did not delete")
	}
	requireNoFile(t, filepath.Join(record.ArchivePath, deviceVideoName))
}

// Deleting expired device files changes no evidence an analysis read, so
// finished analyses stay current.
func TestDeviceDeletionKeepsTheRCAEvidenceDigest(t *testing.T) {
	server, original := expiredDeviceRun(t, 8*24*time.Hour)
	before, err := catalogArchiveManifest(context.Background(), original)
	if err != nil {
		t.Fatal(err)
	}
	server.deleteExpiredDeviceEvidence(context.Background())
	_, after := catalogDeviceRecord(t, server)
	after.DeviceKindNotes = []string{"note"}
	if after.DeviceEvidenceDeleted == nil {
		t.Fatal("nothing was deleted")
	}
	was, err := rcaEvidenceDigest(before)
	if err != nil {
		t.Fatal(err)
	}
	if is, err := rcaEvidenceDigest(after); err != nil || is != was {
		t.Fatalf("digest changed: %s -> %s (%v)", was, is, err)
	}
}

// A deletion-only refresh stays deletion only when a restarted controller
// finishes it, until another change to the run replaces its refresh token.
func TestDeviceRetentionOnlyMarkSurvivesRetriesAndRestarts(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	first, restarted := &TestRunner{}, &TestRunner{}
	token := "3b241101-e2bb-4255-8caf-4136c566a962"
	if first.deviceRetentionOnlyRefresh(token) {
		t.Fatal("marked before marking")
	}
	if err := first.markDeviceRetentionOnlyRefresh(token); err != nil {
		t.Fatal(err)
	}
	if !restarted.deviceRetentionOnlyRefresh(token) || restarted.deviceRetentionOnlyRefresh("3b241101-e2bb-4255-8caf-4136c566a963") {
		t.Fatal("the mark is lost, or matches another token")
	}
	restarted.forgetDeviceRetentionOnlyRefresh(token)
	if first.deviceRetentionOnlyRefresh(token) {
		t.Fatal("not forgotten")
	}
}

// A publication that runs out of disk leaves no job and no partial copy, and
// the next pass does the deletion.
func TestDeviceDeletionOnAFullDiskLeavesNothingBehind(t *testing.T) {
	server, original := expiredDeviceRun(t, 8*24*time.Hour)
	t.Setenv(envArchivePublicationMinFreeBytes, "1125899906842624")
	server.deleteExpiredDeviceEvidence(context.Background())
	if _, err := server.runner.archiveFinalizationOutbox().GetArchiveFinalizationJob("device-run"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("finalization job left: %v", err)
	}
	if _, err := server.runner.archiveRefreshOutbox().GetArchiveRefreshJob("device-run"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("refresh job left: %v", err)
	}
	for _, namespace := range []string{"_publication", deviceRetentionMarkerDir} {
		if entries, _ := os.ReadDir(filepath.Join(resolveArchiveRoot(), namespace)); len(entries) != 0 {
			t.Fatalf("%s holds %v", namespace, entries)
		}
	}
	if record, _ := catalogDeviceRecord(t, server); record.ManifestSHA256 != original.ManifestSHA256 {
		t.Fatal("the archive changed")
	}
	if _, err := os.Stat(filepath.Join(original.ArchivePath, deviceVideoName)); err != nil {
		t.Fatal(err)
	}
	if !isArchiveSpaceError(fmt.Errorf("copy: %w", errArchivePublicationFreeSpace)) || isArchiveSpaceError(errors.New("other")) {
		t.Fatal("space errors are not told apart")
	}
	t.Setenv(envArchivePublicationMinFreeBytes, "1")
	server.deleteExpiredDeviceEvidence(context.Background())
	if _, manifest := catalogDeviceRecord(t, server); manifest.DeviceEvidenceDeleted == nil {
		t.Fatal("the next pass did not delete")
	}
}

// The device sweep has its own deadline: one that uses all of it leaves the
// loop's context to the other cleanups.
func TestDeviceSweepRunsOnItsOwnDeadline(t *testing.T) {
	ctx := context.Background()
	var passErr error
	runWithOwnDeadline(ctx, time.Millisecond, func(pass context.Context) {
		<-pass.Done()
		passErr = pass.Err()
	})
	if !errors.Is(passErr, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("pass %v, loop %v", passErr, ctx.Err())
	}
}

// A settings body that leaves device_evidence_retention_days out keeps the
// stored value: the default would delete files for good.
func TestOmittedDeviceRetentionDaysAreKept(t *testing.T) {
	current := SystemSettings{ArchiveRetention: ArchiveRetentionSettings{DefaultRetentionDays: 90, DeviceEvidenceRetentionDays: 90}}
	for body, want := range map[string]int{
		`{"archive_retention":{"default_retention_days":30}}`:                                       90,
		`{"archive_retention":{"default_retention_days":30,"device_evidence_retention_days":null}}`: 90,
		`{"archive_retention":{}}`: 90,
		`{}`:                       90,
		`{"archive_retention":{"default_retention_days":30,"device_evidence_retention_days":14}}`: 14,
		`{"archive_retention":{"default_retention_days":30,"Device_Evidence_Retention_Days":0}}`:  0,
	} {
		var requested SystemSettings
		if err := json.Unmarshal([]byte(body), &requested); err != nil {
			t.Fatal(err)
		}
		merged := mergeOmittedSystemSettingsSections(requested, current, []byte(body))
		if got := merged.ArchiveRetention.DeviceEvidenceRetentionDays; got != want {
			t.Errorf("%s: %d, want %d", body, got, want)
		}
	}
}

func TestPublicationOutlivesTheSweepDeadlineButNotAShutdown(t *testing.T) {
	expired, done := context.WithTimeout(context.Background(), time.Nanosecond)
	defer done()
	<-expired.Done()
	ctx, stop := publicationContext(expired)
	defer stop()
	if ctx.Err() != nil {
		t.Fatalf("cut by the sweep's deadline: %v", ctx.Err())
	}
	shutdown, cancel := context.WithCancel(context.Background())
	ctx, stop = publicationContext(shutdown)
	defer stop()
	cancel()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a shutdown did not cancel the publication")
	}
}
