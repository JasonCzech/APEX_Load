package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/livetable"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/blob"
)

// expiredDeviceRun is a published run of the given age with a video segment,
// a screenshot, a file that only looks like evidence and a transactions file.
func expiredDeviceRun(t *testing.T, age time.Duration) (*Server, *storage.RunArchiveRecord) {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	server, store := baselineTestServer(t)
	enableTrustedHeaderAuth(t, server)
	return server, addExpiredDeviceRun(t, server, store, "device-run", age)
}

func addExpiredDeviceRun(t *testing.T, server *Server, store *storage.SQLiteStore, id string, age time.Duration) *storage.RunArchiveRecord {
	t.Helper()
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
	return record
}

// deletedDeviceRuns counts the given runs whose device files were deleted.
func deletedDeviceRuns(t *testing.T, server *Server, ids ...string) int {
	t.Helper()
	deleted := 0
	for _, id := range ids {
		record, err := server.runner.archiveStore.GetRunArchive(id)
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := catalogArchiveManifest(context.Background(), record)
		if err != nil {
			t.Fatal(err)
		}
		if manifest.DeviceEvidenceDeleted != nil {
			deleted++
		}
	}
	return deleted
}

func setDeviceRetention(t *testing.T, server *Server, change func(*ArchiveRetentionSettings)) {
	t.Helper()
	settings := server.runner.GetSystemSettingsDurable()
	change(&settings.ArchiveRetention)
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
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

// A deletion-only refresh stays deletion only when a restarted controller, or
// one with another archive root, finishes it, until another change to the run
// replaces its refresh token. A mark an earlier build left as a file counts too.
func TestDeviceRetentionOnlyMarkSurvivesRetriesAndRestarts(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	first, other := server.runner, &TestRunner{settingsStore: server.runner.settingsStore}
	marked := func(tr *TestRunner, token string) bool {
		t.Helper()
		only, err := tr.deviceRetentionOnlyRefresh(token)
		if err != nil {
			t.Fatal(err)
		}
		return only
	}
	const token, unmarked = "3b241101-e2bb-4255-8caf-4136c566a962", "3b241101-e2bb-4255-8caf-4136c566a963"
	if marked(first, token) {
		t.Fatal("marked before marking")
	}
	if err := first.markDeviceRetentionOnlyRefresh(token); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	if !marked(other, token) || marked(other, unmarked) || marked(other, "") {
		t.Fatal("the mark is lost, or matches another token")
	}
	other.forgetDeviceRetentionOnlyRefresh(token)
	if marked(first, token) {
		t.Fatal("not forgotten")
	}
	file := filepath.Join(resolveArchiveRoot(), deviceRetentionMarkerDir, token)
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if !marked(first, token) {
		t.Fatal("the mark of an earlier build is not read")
	}
	first.forgetDeviceRetentionOnlyRefresh(token)
	requireNoFile(t, file)
}

// unreadableMarks fails to read the marks of deletion-only refreshes.
type unreadableMarks struct{ settingsPersistence }

func (s unreadableMarks) GetSetting(key string) (string, error) {
	if strings.HasPrefix(key, deviceRetentionMarkKey) {
		return "", errors.New("injected read failure")
	}
	return s.settingsPersistence.GetSetting(key)
}

// requireNoDeviceMark fails when a refresh's mark is left in the database.
func requireNoDeviceMark(t *testing.T, server *Server, token string) {
	t.Helper()
	if mark, err := server.runner.settingsStore.GetSetting(deviceRetentionMarkKey + token); err != nil || mark != "" {
		t.Fatalf("the refresh's mark is left: %q %v", mark, err)
	}
}

// A controller with another archive root takes over a deletion that its
// predecessor had only begun: it knows it for one, so it announces nothing,
// writes no adjunct, and drops it without a copy when there is no room.
func TestDeviceDeletionTakenOverOnAnotherArchiveRoot(t *testing.T) {
	takenOver := func(t *testing.T, bound bool) (*Server, objectStoreDeviceArchive, string) {
		t.Helper()
		server, fixture := expiredDeviceRun(t, 8*24*time.Hour)
		suspectRun(t, server, fixture)
		archive := newObjectStoreArchiveFrom(t, server, fixture, nil)
		token := stoppedDeviceDeletion(t, server, bound)
		t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
		t.Setenv("APEXLOAD_ARCHIVE_STAGING_DIR", t.TempDir())
		return server, archive, token
	}
	retry := func(server *Server) error {
		ctx := context.Background()
		return errors.Join(server.retryArchiveFinalizationJobs(ctx), server.retryArchiveRefreshJobs(ctx))
	}
	for _, bound := range []bool{true, false} {
		t.Run(fmt.Sprintf("completed, bound %t", bound), func(t *testing.T) {
			server, archive, token := takenOver(t, bound)
			received := announceArchivedRuns(t, server)
			settings := server.runner.settingsStore
			server.runner.settingsStore = unreadableMarks{settings}
			if err := retry(server); err == nil || !strings.Contains(err.Error(), "injected read failure") {
				t.Fatalf("the unread mark is not reported: %v", err)
			}
			if record, _ := catalogDeviceRecord(t, server); record.ArchiveURI != archive.record.ArchiveURI {
				t.Fatal("an unread mark was taken for another change")
			}
			server.runner.settingsStore = settings
			if err := retry(server); err != nil {
				t.Fatal(err)
			}
			record, manifest := catalogDeviceRecord(t, server)
			if manifest.DeviceEvidenceDeleted == nil || !slices.Contains(manifest.DeviceEvidenceDeleted.ReplacedManifests, archive.record.ManifestSHA256) {
				t.Fatalf("not a deletion-only version of the archive: %+v", manifest.DeviceEvidenceDeleted)
			}
			if record.ArchiveURI == archive.record.ArchiveURI {
				t.Fatal("no new version")
			}
			expectNoNotification(t, received)
			if page, analysis := announcedArchive(t, server); page || analysis {
				t.Fatalf("Confluence page %t, automatic analysis %t", page, analysis)
			}
			requireNoDeviceMark(t, server, token)
		})
		t.Run(fmt.Sprintf("no room, bound %t", bound), func(t *testing.T) {
			server, archive, token := takenOver(t, bound)
			free := optionalEvidenceFreeBytes
			t.Cleanup(func() { optionalEvidenceFreeBytes = free })
			optionalEvidenceFreeBytes = func(string) (int64, error) { return deviceEvidenceFreeSpaceReserve, nil }
			if err := retry(server); err != nil {
				t.Fatal(err)
			}
			if record, _ := catalogDeviceRecord(t, server); record.ArchiveURI != archive.record.ArchiveURI {
				t.Fatal("the archive was copied without room")
			}
			if _, err := server.runner.archiveRefreshOutbox().GetArchiveRefreshJob("device-run"); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("refresh job left: %v", err)
			}
			requireNoDeviceMark(t, server, token)
		})
	}
}

// A mark whose refresh went away without its controller is removed by the
// next pass, also while the deletion is switched off. One in use stays.
func TestDevicePassRemovesStaleMarks(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	t.Setenv(envDeviceEvidenceRetentionDays, "off")
	token := stoppedDeviceDeletion(t, server, false)
	server.deleteExpiredDeviceEvidence(context.Background())
	if only, err := server.runner.deviceRetentionOnlyRefresh(token); err != nil || !only {
		t.Fatalf("the mark of a waiting refresh is gone: %v", err)
	}
	if err := server.runner.archiveRefreshOutbox().DeleteArchiveRefreshJob("device-run"); err != nil {
		t.Fatal(err)
	}
	server.deleteExpiredDeviceEvidence(context.Background())
	requireNoDeviceMark(t, server, token)
}

// The old copies a pass replaced were on disk before it, so they do not count
// against its room: only the new copies do.
func TestDevicePassDoesNotCountTheCopiesItReplaced(t *testing.T) {
	server, first := expiredDeviceRun(t, 8*24*time.Hour)
	store := server.store.(*storage.SQLiteStore)
	ids := []string{"device-run"}
	for i := range 5 {
		ids = append(ids, fmt.Sprintf("device-run-%d", i))
		addExpiredDeviceRun(t, server, store, ids[i+1], 8*24*time.Hour)
	}
	old, err := archiveDirectoryBytes(first.ArchivePath)
	if err != nil {
		t.Fatal(err)
	}
	limit := maxDeviceEvidencePendingBytes
	t.Cleanup(func() { maxDeviceEvidencePendingBytes = limit })
	maxDeviceEvidencePendingBytes = old // one old copy fills it, the six new ones do not
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, ids...); got != len(ids) {
		t.Fatalf("%d of %d runs done in one pass", got, len(ids))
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

// A start deletes nothing: it says what is due and when, and the first
// deletion comes an hour later. A refresh in that hour deletes nothing either.
func TestDeviceDeletionWaitsAnHourAfterAStart(t *testing.T) {
	server, original := expiredDeviceRun(t, 8*24*time.Hour)
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	server.runner.deviceDeletionWaits.Store(true)
	sweeper := deviceEvidenceSweeper{server: server}
	start := time.Now()

	sweeper.tick(context.Background(), start)
	line := logged.String()
	for _, want := range []string{"runs=1", "retention_days=7", "deletion_begins=" + start.Add(time.Hour).UTC().Format(time.RFC3339), "Device evidence retention days", envDeviceEvidenceRetentionDays} {
		if !strings.Contains(line, want) {
			t.Errorf("the start line lacks %q: %s", want, line)
		}
	}
	if deletion, err := server.runner.deviceEvidenceToDelete(context.Background(), server.runner.tests["device-run"], original, false); err != nil || deletion != nil {
		t.Fatalf("a refresh in the first hour deletes: %+v %v", deletion, err)
	}
	sweeper.tick(context.Background(), start.Add(59*time.Minute))
	if deletedDeviceRuns(t, server, "device-run") != 0 {
		t.Fatal("device files were deleted within an hour of the start")
	}
	sweeper.tick(context.Background(), start.Add(61*time.Minute))
	if deletedDeviceRuns(t, server, "device-run") != 1 {
		t.Fatal("the first pass did not delete")
	}
}

// The real cleanup loop deletes nothing when it starts.
func TestArchiveCleanupLoopDeletesNoDeviceFilesAtStart(t *testing.T) {
	server, original := expiredDeviceRun(t, 8*24*time.Hour)
	server.startArchiveCleanupRetry()
	if !server.runner.deviceDeletionWaits.Load() {
		t.Fatal("the deletion does not wait")
	}
	time.Sleep(300 * time.Millisecond)
	server.archiveCleanupCancel()
	<-server.archiveCleanupDone
	if record, _ := catalogDeviceRecord(t, server); record.ManifestSHA256 != original.ManifestSHA256 {
		t.Fatal("the archive changed at the start")
	}
}

// -1 in Settings, or the environment before the first start, keeps the files
// and keeps serving them; the environment wins over the setting.
func TestDeviceDeletionCanBeSwitchedOff(t *testing.T) {
	for name, setup := range map[string]struct {
		days    int
		env     string
		deleted int
	}{
		"setting":                    {days: -1},
		"environment off":            {env: "off"},
		"environment zero":           {env: "0"},
		"environment not understood": {env: "seven"},
		"environment negative":       {env: "-7"},
		"environment huge":           {env: "9000000000000000000"},
		"environment beyond a clock": {env: "2000000"},
		"environment longer":         {env: "30"},
		"environment over setting":   {days: -1, env: "3", deleted: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(envDeviceEvidenceRetentionDays, setup.env)
			server, _ := expiredDeviceRun(t, 8*24*time.Hour)
			setDeviceRetention(t, server, func(r *ArchiveRetentionSettings) { r.DeviceEvidenceRetentionDays = setup.days })
			server.deleteExpiredDeviceEvidence(context.Background())
			if got := deletedDeviceRuns(t, server, "device-run"); got != setup.deleted {
				t.Fatalf("deleted %d, want %d", got, setup.deleted)
			}
			want := http.StatusOK
			if setup.deleted > 0 {
				want = http.StatusGone
			}
			if reply := harDownloadRequest(t, server, deviceBase+"/artifacts/"+deviceVideoName, "device-editor", harEditor); reply.Code != want {
				t.Fatalf("download %d, want %d: %s", reply.Code, want, reply.Body.String())
			}
		})
	}
}

// A compliance policy that keeps the run longer keeps and serves its device
// files, with archive pruning off too; an ordinary policy does not.
func TestCompliancePolicyKeepsDeviceFiles(t *testing.T) {
	for name, setup := range map[string]struct {
		policy  ArchiveRetentionPolicy
		deleted int
	}{
		"longer compliance":  {policy: ArchiveRetentionPolicy{Name: "audit", RunStatus: "COMPLETE", ComplianceClass: "sox", RetentionDays: 2555}},
		"ended compliance":   {policy: ArchiveRetentionPolicy{Name: "audit", RunStatus: "COMPLETE", ComplianceClass: "sox", RetentionDays: 8}, deleted: 1},
		"another run status": {policy: ArchiveRetentionPolicy{Name: "audit", RunStatus: "FAILED", ComplianceClass: "sox", RetentionDays: 2555}, deleted: 1},
		"ordinary policy":    {policy: ArchiveRetentionPolicy{Name: "long", RunStatus: "COMPLETE", RetentionDays: 2555}, deleted: 1},
	} {
		t.Run(name, func(t *testing.T) {
			server, _ := expiredDeviceRun(t, 9*24*time.Hour)
			setDeviceRetention(t, server, func(r *ArchiveRetentionSettings) {
				r.Enabled, r.Policies = false, []ArchiveRetentionPolicy{setup.policy}
			})
			server.deleteExpiredDeviceEvidence(context.Background())
			if got := deletedDeviceRuns(t, server, "device-run"); got != setup.deleted {
				t.Fatalf("deleted %d, want %d", got, setup.deleted)
			}
			if reply := harDownloadRequest(t, server, deviceBase+"/artifacts/"+deviceVideoName, "device-editor", harEditor); (reply.Code == http.StatusOK) != (setup.deleted == 0) {
				t.Fatalf("download %d", reply.Code)
			}
		})
	}
}

// One audit event per run says how much was deleted, by kind, and why. It
// names no file and no device.
func TestDeviceDeletionIsAudited(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	server.deleteExpiredDeviceEvidence(context.Background())
	server.deleteExpiredDeviceEvidence(context.Background())
	events, err := server.store.ListAuditEvents(storage.AuditEventFilter{Action: "archive.retention.device_evidence_delete", Limit: 10})
	if err != nil || len(events) != 1 {
		t.Fatalf("audit events %d %v", len(events), err)
	}
	event := events[0]
	if event.ResourceType != "test" || event.ResourceID != "device-run" || event.ActorType != "system" || event.Status != "success" || event.ProjectID != storage.DefaultProjectID {
		t.Fatalf("event %+v", event)
	}
	details, err := json.Marshal(event.Details)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`{"bytes_by_kind":{"device_screenshot":%d,"device_video":%d},"device_evidence_retention_days":7,"files":2,"files_by_kind":{"device_screenshot":1,"device_video":1}}`, len(deviceShotBytes), len(deviceVideoBytes))
	if string(details) != want {
		t.Fatalf("details %s, want %s", details, want)
	}
}

// A saved comparison stays current when its run only lost expired device
// files, and is stale again once anything else in the archive changes.
func TestSavedComparisonSurvivesDeviceDeletion(t *testing.T) {
	server, original := expiredDeviceRun(t, 8*24*time.Hour)
	ctx, pinned := context.Background(), original.ManifestSHA256
	run, err := server.store.GetTest("device-run")
	if err != nil {
		t.Fatal(err)
	}
	server.deleteExpiredDeviceEvidence(ctx)
	record, manifest := catalogDeviceRecord(t, server)
	if manifest.DeviceEvidenceDeleted == nil || record.ManifestSHA256 == pinned {
		t.Fatal("nothing was deleted")
	}
	if err := server.checkAnalysisRunArchivePin(ctx, "device-run", pinned, run); err != nil {
		t.Fatalf("the saved comparison: %v", err)
	}
	if status, reason := server.verifySavedPanelSourcePin(ctx, storage.DefaultProjectID, storage.SavedPanelSourcePin{RunID: "device-run", ManifestSHA256: pinned}); status != "ready" {
		t.Fatalf("the saved panel: %s %s", status, reason)
	}
	if err := server.checkAnalysisRunArchivePin(ctx, "device-run", strings.Repeat("e", 64), run); err == nil {
		t.Fatal("a pin of another archive was accepted")
	}
	response := NativeArchiveResponse{Current: NativeArchiveSeries{archiveManifestSHA256: record.ManifestSHA256, replacedManifests: replacedArchiveManifests(record)}}
	adoptPinnedManifests(storage.AnalyticsQuery{PanelInputs: &storage.SavedPanelInputs{Current: storage.SavedPanelSourcePin{ManifestSHA256: pinned}}}, &response)
	if response.Current.archiveManifestSHA256 != pinned {
		t.Fatal("a reopened panel does not match its pin")
	}

	// Another change to the archive, with the deletion record carried along.
	manifest.TransactionCount++
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record.ManifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	changed := *record
	changed.ManifestSHA256 = sha256BytesHex(data)
	if archiveManifestIsPinned(&changed, pinned) {
		t.Fatal("a changed archive still passes for the pinned one")
	}
}

// A pass stops while old copies wait to be removed, and needs free disk for
// several copies and the runs in progress before it writes one.
func TestDeviceDeletionBoundsItsDiskUse(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	store := server.store.(*storage.SQLiteStore)
	ids := []string{"device-run", "device-run-2", "device-run-3"}
	for _, id := range ids[1:] {
		addExpiredDeviceRun(t, server, store, id, 8*24*time.Hour)
	}
	free, limit := optionalEvidenceFreeBytes, maxDeviceEvidencePendingBytes
	t.Cleanup(func() { optionalEvidenceFreeBytes, maxDeviceEvidencePendingBytes = free, limit })

	optionalEvidenceFreeBytes = func(string) (int64, error) { return deviceEvidenceFreeSpaceReserve + 5, nil }
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, ids...); got != 0 {
		t.Fatalf("%d archives rewritten without room", got)
	}
	optionalEvidenceFreeBytes = func(string) (int64, error) { return 1 << 40, nil }
	maxDeviceEvidencePendingBytes = 1
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, ids...); got != 1 {
		t.Fatalf("%d archives rewritten in a pass over its limit, want 1", got)
	}
	// The old copy still waits, so the next pass adds none.
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, ids...); got != 1 {
		t.Fatalf("%d archives rewritten while an old copy waits, want 1", got)
	}
	maxDeviceEvidencePendingBytes = limit
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, ids...); got != 3 {
		t.Fatalf("%d archives rewritten with room, want 3", got)
	}
}

// The recovery the runbook gives after a rollback that restored only the
// database: with the run's catalog row gone, the copy left on disk, moved to
// the run's own directory, is catalogued again by orphan recovery.
func TestRolledBackRunIsCataloguedAgainFromItsNewCopy(t *testing.T) {
	server, original := expiredDeviceRun(t, 8*24*time.Hour)
	ctx := context.Background()
	server.deleteExpiredDeviceEvidence(ctx)
	record, _ := catalogDeviceRecord(t, server)
	if err := os.RemoveAll(original.ArchivePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(record.ArchivePath, original.ArchivePath); err != nil {
		t.Fatal(err)
	}
	if err := server.store.(*storage.SQLiteStore).DeleteRunArchive("device-run"); err != nil {
		t.Fatal(err)
	}
	if err := server.runner.recoverOrphanedLocalRunArchives(ctx); err != nil {
		t.Fatal(err)
	}
	job, err := server.runner.archiveFinalizationOutbox().GetArchiveFinalizationJob("device-run")
	if err != nil || job.ArchiveRecord.ArchivePath == "" {
		t.Fatalf("not queued again: %+v %v", job, err)
	}
}

func captureDeviceRetentionLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logged
}

// rewriteDeviceRunManifest changes a catalogued fixture's manifest in place.
func rewriteDeviceRunManifest(t *testing.T, server *Server, record *storage.RunArchiveRecord, change func(*RunArchiveManifest)) {
	t.Helper()
	manifest, err := catalogArchiveManifest(context.Background(), record)
	if err != nil {
		t.Fatal(err)
	}
	change(manifest)
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record.ManifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	record.ManifestSHA256 = sha256BytesHex(data)
	if err := server.runner.archiveStore.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
}

// The first pass of a version is due an hour after it first leads on an
// archive root. A restart, or another controller that takes over, keeps that
// time and waits at least 5 minutes, so short sessions delete too.
func TestFirstDevicePassIsRememberedOverRestarts(t *testing.T) {
	const version = "2.0 abc"
	now := time.Now()
	for name, setup := range map[string]struct {
		stored string
		id     string // in the database; empty: the file's
		env    string
		noRoot bool
		wait   time.Duration
		due    time.Duration // of the file afterwards; 0: no file
	}{
		"no file":              {wait: time.Hour, due: time.Hour},
		"unreadable file":      {stored: "{", wait: time.Hour, due: time.Hour},
		"file without a time":  {stored: `{"version":"2.0 abc"}`, wait: time.Hour, due: time.Hour},
		"another version":      {stored: storedFirstPass(t, "1.0 abc", now.Add(-24*time.Hour)), wait: time.Hour, due: time.Hour},
		"time passed":          {stored: storedFirstPass(t, version, now.Add(-24*time.Hour)), wait: 5 * time.Minute, due: -24 * time.Hour},
		"time to come":         {stored: storedFirstPass(t, version, now.Add(20*time.Minute)), wait: 20 * time.Minute, due: 20 * time.Minute},
		"time almost here":     {stored: storedFirstPass(t, version, now.Add(time.Second)), wait: 5 * time.Minute, due: time.Second},
		"database from before": {stored: storedFirstPass(t, version, now.Add(-24*time.Hour)), id: "another-id", wait: time.Hour, due: time.Hour},
		"file without an ID":   {stored: strings.Replace(storedFirstPass(t, version, now.Add(-24*time.Hour)), storedFirstPassID, "", 1), id: "-", wait: time.Hour, due: time.Hour},
		"clock set back":       {stored: storedFirstPass(t, version, now.Add(400*24*time.Hour)), wait: time.Hour, due: time.Hour},
		"switched off":         {stored: storedFirstPass(t, version, now.Add(-24*time.Hour)), env: "off", wait: time.Hour},
		"no archive root":      {noRoot: true, wait: time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(envDeviceEvidenceRetentionDays, setup.env)
			server, _ := expiredDeviceRun(t, 8*24*time.Hour)
			setDeviceRetentionBuild(t, version)
			if setup.noRoot {
				t.Setenv("APEXLOAD_ARCHIVE_DIR", filepath.Join(t.TempDir(), "none"))
			}
			path := filepath.Join(resolveArchiveRoot(), deviceRetentionMarkerDir, deviceFirstPassFile)
			if setup.stored != "" {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(setup.stored), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			switch setup.id {
			case "":
				setup.id = storedFirstPassID
			case "-":
				setup.id = ""
			}
			settings := server.runner.settingsStore
			if err := settings.SaveSetting(deviceFirstPassSettingKey, setup.id); err != nil {
				t.Fatal(err)
			}
			wait := server.firstDeviceEvidencePassWait(context.Background(), now)
			if diff := wait - setup.wait; diff < -time.Second || diff > time.Second {
				t.Fatalf("wait %s, want %s", wait, setup.wait)
			}
			id, err := settings.GetSetting(deviceFirstPassSettingKey)
			if err != nil {
				t.Fatal(err)
			}
			if setup.due == 0 {
				requireNoFile(t, path)
				if setup.env != "" && id != "" {
					t.Fatal("the database keeps the ID of a removed time")
				}
				if setup.noRoot {
					requireNoFile(t, resolveArchiveRoot())
				}
				return
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var stored deviceFirstPass
			if err := json.Unmarshal(data, &stored); err != nil || stored.Version != version || stored.ID == "" || stored.ID != id {
				t.Fatalf("stored %s, ID in the database %q: %v", data, id, err)
			}
			if diff := stored.Due.Sub(now) - setup.due; diff < -time.Second || diff > time.Second {
				t.Fatalf("stored due in %s, want %s", stored.Due.Sub(now), setup.due)
			}
			if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 1 {
				t.Fatalf("the directory holds %v %v", entries, err)
			}
		})
	}
}

const storedFirstPassID = "3b241101-e2bb-4255-8caf-4136c566a963"

func storedFirstPass(t *testing.T, version string, due time.Time) string {
	t.Helper()
	data, err := json.Marshal(deviceFirstPass{ID: storedFirstPassID, Version: version, Due: due})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func setDeviceRetentionBuild(t *testing.T, version string) {
	t.Helper()
	previous := deviceRetentionBuildVersion
	deviceRetentionBuildVersion = func() string { return version }
	t.Cleanup(func() { deviceRetentionBuildVersion = previous })
}

// A controller used in sessions shorter than an hour deletes in a later one,
// and its start line gives the true time. An upgrade waits the hour again.
func TestShortSessionsDeleteDeviceFiles(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	setDeviceRetentionBuild(t, "2.0")
	logged := captureDeviceRetentionLog(t)
	session := func(start time.Time, length time.Duration) string {
		logged.Reset()
		server.runner.deviceDeletionWaits.Store(true)
		sweeper := deviceEvidenceSweeper{server: server}
		for at := time.Duration(0); at <= length; at += time.Minute {
			sweeper.tick(context.Background(), start.Add(at))
		}
		return logged.String()
	}
	start := time.Now()
	session(start, 20*time.Minute)
	next := start.Add(3 * time.Hour)
	line := session(next, 4*time.Minute)
	if want := "deletion_begins=" + next.Add(5*time.Minute).UTC().Format(time.RFC3339); !strings.Contains(line, want) {
		t.Fatalf("the start line lacks %q: %s", want, line)
	}
	if deletedDeviceRuns(t, server, "device-run") != 0 {
		t.Fatal("deleted within 5 minutes of a start")
	}
	setDeviceRetentionBuild(t, "2.1")
	session(start.Add(6*time.Hour), 20*time.Minute)
	if deletedDeviceRuns(t, server, "device-run") != 0 {
		t.Fatal("deleted within an hour of an upgrade")
	}
	session(start.Add(9*time.Hour), 20*time.Minute)
	if deletedDeviceRuns(t, server, "device-run") != 1 {
		t.Fatal("short sessions never delete")
	}
	// No scan takes the file for an archive.
	found, err := discoverOrphanArchiveDirectories(context.Background(), resolveArchiveRoot())
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range found {
		if strings.Contains(candidate.path, deviceRetentionMarkerDir) {
			t.Fatalf("orphan candidate %s", candidate.path)
		}
	}
}

// A database restored beside an archive root that is not does not match the
// stored time: the start after it waits the full hour, whether the backup is
// from before the upgrade (a rollback and a second upgrade with the same
// build) or from before the last pass that deleted.
func TestRestoredDatabaseWaitsAnHourForTheDevicePass(t *testing.T) {
	for name, upgraded := range map[string]bool{"rollback and second upgrade": false, "backup from before a deletion": true} {
		t.Run(name, func(t *testing.T) {
			server, _ := expiredDeviceRun(t, 8*24*time.Hour)
			setDeviceRetentionBuild(t, "2.0")
			start := time.Now()
			ctx := context.Background()
			backup := ""
			sweeper := deviceEvidenceSweeper{server: server}
			sweeper.tick(ctx, start)
			if upgraded {
				var err error
				if backup, err = server.runner.settingsStore.GetSetting(deviceFirstPassSettingKey); err != nil || backup == "" {
					t.Fatalf("no ID after the start: %q %v", backup, err)
				}
			}
			sweeper.tick(ctx, start.Add(61*time.Minute))
			if deletedDeviceRuns(t, server, "device-run") != 1 {
				t.Fatal("the first pass did not delete")
			}
			// An ordinary restart matches.
			if wait := server.firstDeviceEvidencePassWait(ctx, start.Add(2*time.Hour)); wait != deviceEvidenceRestartWait {
				t.Fatalf("a restart waits %s", wait)
			}
			if err := server.runner.settingsStore.SaveSetting(deviceFirstPassSettingKey, backup); err != nil {
				t.Fatal(err)
			}
			again := start.Add(72 * time.Hour)
			if wait := server.firstDeviceEvidencePassWait(ctx, again); wait != deviceEvidenceSweepInterval {
				t.Fatalf("the start on the restored database waits %s, want an hour", wait)
			}
			if wait := server.firstDeviceEvidencePassWait(ctx, again.Add(20*time.Minute)); wait != 40*time.Minute {
				t.Fatalf("a restart in that hour waits %s, want 40 minutes", wait)
			}
		})
	}
}

// stoppedSettings stores the first pass's ID and then fails, as when the controller
// stops, or cannot write its file, right after the write to the database.
type stoppedSettings struct{ settingsPersistence }

func (s stoppedSettings) SaveSetting(key, value string) error {
	err := s.settingsPersistence.SaveSetting(key, value)
	if key == deviceFirstPassSettingKey {
		err = errors.Join(err, errors.New("injected stop"))
	}
	return err
}

// A pass whose new ID reaches the database but not the file leaves no file
// with the old ID: a backup that holds that one would match it.
func TestFailedRenewalLeavesNoOldFirstPass(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	setDeviceRetentionBuild(t, "2.0")
	logged := captureDeviceRetentionLog(t)
	ctx, start, settings := context.Background(), time.Now(), server.runner.settingsStore
	sweeper := deviceEvidenceSweeper{server: server}
	sweeper.tick(ctx, start)
	backup, err := settings.GetSetting(deviceFirstPassSettingKey)
	if err != nil || backup == "" {
		t.Fatalf("no ID after the start: %q %v", backup, err)
	}
	server.runner.settingsStore = stoppedSettings{settings}
	sweeper.tick(ctx, start.Add(61*time.Minute))
	server.runner.settingsStore = settings
	if !strings.Contains(logged.String(), `level=WARN msg="could not renew the stored time`) {
		t.Errorf("the failure is not a warning: %s", logged)
	}
	if deletedDeviceRuns(t, server, "device-run") != 1 {
		t.Fatal("the pass did not delete")
	}
	if err := settings.SaveSetting(deviceFirstPassSettingKey, backup); err != nil {
		t.Fatal(err)
	}
	if wait := server.firstDeviceEvidencePassWait(ctx, start.Add(72*time.Hour)); wait != deviceEvidenceSweepInterval {
		t.Fatalf("the start on the restored database waits %s, want an hour", wait)
	}
}

// Two builds without a commit and a build time, or from changed sources, are
// told apart by their executable.
func TestDeviceRetentionBuildName(t *testing.T) {
	digest := func() string { return "digest" }
	for _, test := range []struct {
		build buildinfo.Info
		want  string
	}{
		{buildinfo.Info{Version: "2.0", Commit: "abc1234", BuildTime: "2026-12-01"}, "2.0 abc1234 2026-12-01"},
		{buildinfo.Info{Version: "2.0", BuildTime: "2026-12-01"}, "2.0  2026-12-01"},
		{buildinfo.Info{Version: "local"}, "local digest"},
		{buildinfo.Info{Version: "dev"}, "dev digest"},
		{buildinfo.Info{Version: "0.1.0-dev.20261201+abc1234.dirty", Commit: "abc1234", BuildTime: "2026-12-01"}, "0.1.0-dev.20261201+abc1234.dirty abc1234 2026-12-01 digest"},
	} {
		if got := deviceRetentionBuildName(test.build, digest); got != test.want {
			t.Errorf("%+v: %q, want %q", test.build, got, test.want)
		}
	}
	if got := executableDigest(); len(got) != 64 || got != executableDigest() {
		t.Errorf("digest of this executable %q", got)
	}
	if name := deviceRetentionBuildVersion(); name == "" || name != deviceRetentionBuildVersion() {
		t.Errorf("build name %q", name)
	}
}

// Where the time cannot be stored, every start waits the hour and says so
// once.
func TestFirstDevicePassWithoutAWritableRoot(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	if err := os.WriteFile(filepath.Join(resolveArchiveRoot(), deviceRetentionMarkerDir), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	logged := captureDeviceRetentionLog(t)
	sweeper := deviceEvidenceSweeper{server: server}
	start := time.Now()
	for minute := range 59 {
		sweeper.tick(context.Background(), start.Add(time.Duration(minute)*time.Minute))
	}
	if got := strings.Count(logged.String(), "could not store when the first deletion"); got != 1 {
		t.Fatalf("logged %d times: %s", got, logged)
	}
	if deletedDeviceRuns(t, server, "device-run") != 0 {
		t.Fatal("deleted within the hour")
	}
}

// A value of the variable that cannot be used is named in a warning, without
// the value itself.
func TestUnreadableDeviceRetentionVariableIsReported(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	logged := captureDeviceRetentionLog(t)
	for value, warns := range map[string]bool{"30d": true, "7 days": true, "2000000": true, "off": false, "OFF": false, "0": false, "-1": false, "30": false, "": false} {
		logged.Reset()
		t.Setenv(envDeviceEvidenceRetentionDays, value)
		server.announceDeviceEvidenceDeletion(context.Background(), time.Now())
		line := logged.String()
		if got := strings.Contains(line, "level=WARN") && strings.Contains(line, "variable="+envDeviceEvidenceRetentionDays); got != warns {
			t.Errorf("%q: warned %t, want %t: %s", value, got, warns, line)
		}
		if warns && strings.Contains(line, value) {
			t.Errorf("the log repeats the value %q: %s", value, line)
		}
	}
}

// One archive too large for the space old copies may take is skipped and
// named; the smaller ones of the same pass are still done.
func TestOneLargeArchiveDoesNotEndTheDevicePass(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	server.deleteExpiredDeviceEvidence(context.Background()) // its old copy now waits
	store := server.store.(*storage.SQLiteStore)
	large := addExpiredDeviceRun(t, server, store, "large-run", 8*24*time.Hour)
	rewriteDeviceRunManifest(t, server, large, func(manifest *RunArchiveManifest) {
		manifest.Artifacts = append(manifest.Artifacts, RunArchiveArtifact{Name: "big.jsonl", SizeBytes: 6 << 30})
	})
	var small []string
	for i := range 8 {
		small = append(small, fmt.Sprintf("small-run-%d", i))
		addExpiredDeviceRun(t, server, store, small[i], 8*24*time.Hour)
	}
	free := optionalEvidenceFreeBytes
	t.Cleanup(func() { optionalEvidenceFreeBytes = free })
	optionalEvidenceFreeBytes = func(string) (int64, error) { return 1 << 40, nil }
	logged := captureDeviceRetentionLog(t)
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, small...); got != len(small) {
		t.Fatalf("%d of %d small runs done", got, len(small))
	}
	if deletedDeviceRuns(t, server, "large-run") != 0 {
		t.Fatal("the large archive was rewritten next to a waiting copy")
	}
	if line := logged.String(); !strings.Contains(line, "level=WARN") || !strings.Contains(line, "test_id=large-run") || !strings.Contains(line, fmt.Sprintf("archive_bytes=%d", int64(6<<30)+3)) {
		t.Fatalf("the large run is not named: %s", line)
	}
}

// A pass does not read every other run once many did not fit, and names the
// archives over the limit in one line.
func TestDevicePassStopsAfterManySkippedRuns(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	server.deleteExpiredDeviceEvidence(context.Background()) // its old copy now waits
	store := server.store.(*storage.SQLiteStore)
	for i := range maxDeviceEvidenceRunsSkipped + 5 {
		record := addExpiredDeviceRun(t, server, store, fmt.Sprintf("large-run-%d", i), 8*24*time.Hour)
		rewriteDeviceRunManifest(t, server, record, func(manifest *RunArchiveManifest) {
			manifest.Artifacts = append(manifest.Artifacts, RunArchiveArtifact{Name: "big.jsonl", SizeBytes: 6 << 30})
		})
	}
	logged := captureDeviceRetentionLog(t)
	server.deleteExpiredDeviceEvidence(context.Background())
	line := logged.String()
	if got := strings.Count(line, "level=WARN"); got != 1 || !strings.Contains(line, fmt.Sprintf("runs=%d ", maxDeviceEvidenceRunsSkipped)) {
		t.Fatalf("%d warnings, want one for %d runs: %s", got, maxDeviceEvidenceRunsSkipped, line)
	}
}

// A second deletion from the same archive keeps the digests of all the
// manifests before it.
func TestChainedDeviceDeletionKeepsEarlierDigests(t *testing.T) {
	server, record := expiredDeviceRun(t, 8*24*time.Hour)
	first := strings.Repeat("a", 64)
	rewriteDeviceRunManifest(t, server, record, func(manifest *RunArchiveManifest) {
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		content, err := manifestContentDigest(data)
		if err != nil {
			t.Fatal(err)
		}
		manifest.DeviceEvidenceDeleted = &RunArchiveDeviceDeletion{DeletedAt: time.Now().Add(-time.Hour), RetentionDays: 7, Files: []string{"earlier"}, ReplacedManifests: []string{first}, ContentSHA256: content}
	})
	second := record.ManifestSHA256
	server.deleteExpiredDeviceEvidence(context.Background())
	current, manifest := catalogDeviceRecord(t, server)
	if deleted := manifest.DeviceEvidenceDeleted; len(deleted.Files) != 3 || deleted.Files[0] != "earlier" {
		t.Fatalf("deletion record %+v", deleted)
	}
	if !archiveManifestIsPinned(current, first) || !archiveManifestIsPinned(current, second) {
		t.Fatal("an earlier digest is lost")
	}
}

// A deletion whose audit event cannot be written leaves the same counts in
// the log.
func TestFailedDeviceDeletionAuditLogsTheCounts(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	logged := captureDeviceRetentionLog(t)
	if err := server.store.(*storage.SQLiteStore).Close(); err != nil {
		t.Fatal(err)
	}
	server.runner.recordDeviceEvidenceDeletion(server.runner.tests["device-run"], &deviceEvidenceDeletion{
		names: map[string]bool{deviceVideoName: true}, days: 7, files: map[string]int{protocol.ArtifactDeviceVideo: 1}, bytes: map[string]int64{protocol.ArtifactDeviceVideo: 42}})
	line := logged.String()
	for _, want := range []string{"files=1", "device_video:42", "device_evidence_retention_days=7", "test_id=device-run"} {
		if !strings.Contains(line, want) {
			t.Errorf("the warning lacks %q: %s", want, line)
		}
	}
	if strings.Contains(line, deviceVideoName) {
		t.Error("the warning names a file")
	}
}

// A controller that stopped between the upload and the commit of a deletion,
// and lost its local copy: the next one commits it with its audit event, and
// a version that lost nothing but device files is not refreshed again.
func TestRecoveredDeviceDeletionIsAuditedAndNotRefreshed(t *testing.T) {
	for name, only := range map[string]bool{"deletion only": true, "with another change": false} {
		t.Run(name, func(t *testing.T) {
			server, archive, pending := interruptedDeviceDeletion(t, only)
			ctx, tr := context.Background(), server.runner
			if err := tr.processArchiveFinalizationJob(ctx, pending); err != nil {
				t.Fatal(err)
			}
			record, manifest := catalogDeviceRecord(t, server)
			if record.ArchiveURI == archive.record.ArchiveURI || manifest.DeviceEvidenceDeleted == nil {
				t.Fatal("the deletion was not committed")
			}
			if _, err := tr.archiveRefreshOutbox().GetArchiveRefreshJob("device-run"); errors.Is(err, sql.ErrNoRows) != only {
				t.Fatalf("refresh job: %v", err)
			}
			events, err := server.store.ListAuditEvents(storage.AuditEventFilter{Action: "archive.retention.device_evidence_delete", Limit: 10})
			if err != nil || len(events) != 1 {
				t.Fatalf("audit events %d %v", len(events), err)
			}
			if details, _ := json.Marshal(events[0].Details); !strings.Contains(string(details), `"files":2`) || !strings.Contains(string(details), fmt.Sprintf(`"device_video":%d`, len(deviceVideoBytes))) {
				t.Fatalf("details %s", details)
			}
		})
	}
}

// The same crash, but the deletion is switched off, waits after the start, or
// a policy keeps the run longer when the next controller finds it: the files are kept, and another change
// in the interrupted version is made again without the deletion.
func TestInterruptedDeviceDeletionIsDroppedWhileHeld(t *testing.T) {
	for name, hold := range map[string]func(*testing.T, *Server){
		"switched off": func(t *testing.T, _ *Server) { t.Setenv(envDeviceEvidenceRetentionDays, "off") },
		"waiting":      func(_ *testing.T, server *Server) { server.runner.deviceDeletionWaits.Store(true) },
		"kept longer by a policy": func(t *testing.T, server *Server) {
			setDeviceRetention(t, server, func(r *ArchiveRetentionSettings) {
				r.Policies = []ArchiveRetentionPolicy{{Name: "audit", RunStatus: "COMPLETE", ComplianceClass: "sox", RetentionDays: 2555}}
			})
		},
	} {
		for _, only := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, deletion only %t", name, only), func(t *testing.T) {
				server, archive, pending := interruptedDeviceDeletion(t, only)
				ctx, tr := context.Background(), server.runner
				tr.archiveAttachedHook = nil // it would read the archive while the test ends
				hold(t, server)
				if err := tr.processArchiveFinalizationJob(ctx, pending); err != nil {
					t.Fatal(err)
				}
				record, manifest := catalogDeviceRecord(t, server)
				if record.ArchiveURI != archive.record.ArchiveURI || manifest.DeviceEvidenceDeleted != nil {
					t.Fatal("the held deletion was committed")
				}
				if _, err := tr.archiveFinalizationOutbox().GetArchiveFinalizationJob("device-run"); !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("the interrupted publication is still queued: %v", err)
				}
				if jobs, err := server.store.(*storage.SQLiteStore).ListArchiveVersionCleanupJobs(10); err != nil || len(jobs) != 1 {
					t.Fatalf("the uploaded version is not cleaned up: %d %v", len(jobs), err)
				}
				refresh, err := tr.archiveRefreshOutbox().GetArchiveRefreshJob("device-run")
				if only {
					if !errors.Is(err, sql.ErrNoRows) {
						t.Fatalf("refresh job: %v", err)
					}
				} else {
					if err != nil || refresh.IntentToken == pending.RefreshToken {
						t.Fatalf("the other change is lost: %+v %v", refresh, err)
					}
					if err := tr.processArchiveRefreshJob(ctx, refresh); err != nil {
						t.Fatal(err)
					}
					if record, manifest = catalogDeviceRecord(t, server); record.ArchiveURI == archive.record.ArchiveURI || manifest.DeviceEvidenceDeleted != nil || len(manifest.DeviceArtifacts) != 2 {
						t.Fatal("the refresh did not publish the other change with the device files")
					}
				}
				events, err := server.store.ListAuditEvents(storage.AuditEventFilter{Action: "archive.retention.device_evidence_delete", Limit: 10})
				if err != nil || len(events) != 0 {
					t.Fatalf("audit events %d %v", len(events), err)
				}
			})
		}
	}
}

// The same crash, and the catalogued manifest cannot be read at the first
// try. A held deletion is not committed on that doubt: one that carries
// another change fails and is tried again, and one that only deletes is
// dropped, for a later pass to start afresh. One that is due, or whose catalogued manifest is gone, is
// committed.
func TestHeldDeviceDeletionWaitsForTheCataloguedManifest(t *testing.T) {
	for name, setup := range map[string]struct{ held, gone, committed, change bool }{
		"held, read fails":                      {held: true},
		"held, with another change, read fails": {held: true, change: true},
		"held, manifest gone":                   {held: true, gone: true, committed: true},
		"due, read fails":                       {committed: true},
	} {
		t.Run(name, func(t *testing.T) {
			server, archive, pending := interruptedDeviceDeletion(t, !setup.change)
			ctx, tr := context.Background(), server.runner
			tr.deviceDeletionWaits.Store(setup.held)
			open, opened := openArchiveObjectBucket, 0
			t.Cleanup(func() { openArchiveObjectBucket = open })
			if setup.gone {
				bucket, err := open(ctx, currentArchiveBackend())
				if err != nil {
					t.Fatal(err)
				}
				defer bucket.Close()
				if err := bucket.Delete(ctx, currentArchiveBackend().objectKey("device-run", runArchiveManifestFileName)); err != nil {
					t.Fatal(err)
				}
			} else {
				// The first bucket is for the uploaded manifest, the second for the catalogued one.
				openArchiveObjectBucket = func(ctx context.Context, runtime archiveBackendRuntime) (*blob.Bucket, error) {
					if opened++; opened == 2 {
						return nil, errors.New("injected network failure")
					}
					return open(ctx, runtime)
				}
			}
			err := tr.processArchiveFinalizationJob(ctx, pending)
			current, readErr := tr.archiveStore.GetRunArchive("device-run")
			if readErr != nil {
				t.Fatal(readErr)
			}
			if committed := current.ArchiveURI != archive.record.ArchiveURI; committed != setup.committed {
				t.Fatalf("committed %t, want %t: %v", committed, setup.committed, err)
			}
			if setup.committed {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "injected network failure") {
				t.Fatalf("the failed read is not reported: %v", err)
			}
			pending, err = tr.archiveFinalizationOutbox().GetArchiveFinalizationJob("device-run")
			if !setup.change {
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("the deletion is not dropped: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("the job is not kept for another try: %v", err)
			}
			if err := tr.processArchiveFinalizationJob(ctx, pending); err != nil {
				t.Fatal(err)
			}
			if record, manifest := catalogDeviceRecord(t, server); record.ArchiveURI != archive.record.ArchiveURI || manifest.DeviceEvidenceDeleted != nil {
				t.Fatal("the second try committed the held deletion")
			}
		})
	}
}

// interruptedDeviceDeletion is a run in object storage whose controller
// stopped between the upload and the commit of a deletion and lost its local
// copy, with the publication it left. Without only it carries another change.
func interruptedDeviceDeletion(t *testing.T, only bool, change ...func(*testing.T, *Server, *storage.RunArchiveRecord)) (*Server, objectStoreDeviceArchive, *storage.ArchiveFinalizationJob) {
	t.Helper()
	server, fixture := expiredDeviceRun(t, 8*24*time.Hour)
	for _, apply := range change {
		apply(t, server, fixture)
	}
	archive := newObjectStoreArchiveFrom(t, server, fixture, nil)
	ctx, tr, sqlite := context.Background(), server.runner, server.runner.archiveStore
	tr.archiveStore = sqliteOverlay(&failingArchiveCatalogStore{SQLiteStore: server.store.(*storage.SQLiteStore), failCatalog: true})
	refresh, err := tr.archiveRefreshOutbox().BumpArchiveRefreshJob("device-run")
	if err != nil {
		t.Fatal(err)
	}
	job, rebound, err := tr.archiveRefreshOutbox().RebindArchiveRefreshToFinalization("device-run", refresh.IntentToken)
	if err != nil || !rebound {
		t.Fatal(rebound, err)
	}
	if only {
		if err := tr.markDeviceRetentionOnlyRefresh(job.RefreshToken); err != nil {
			t.Fatal(err)
		}
	}
	// Not through the retry worker, which would drop a failed deletion.
	if err := tr.processArchiveFinalizationJobUnderFence(ctx, job, nil); err == nil || !strings.Contains(err.Error(), "injected archive catalog failure") {
		t.Fatalf("crash before the commit: %v", err)
	}
	tr.archiveStore = sqlite
	pending, err := tr.archiveFinalizationOutbox().GetArchiveFinalizationJob("device-run")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(tr.runnerArchiveRoot()); err != nil {
		t.Fatal(err)
	}
	return server, archive, pending
}

// suspectRun makes a fixture's archive one with a report whose validity is
// suspect.
func suspectRun(t *testing.T, server *Server, record *storage.RunArchiveRecord) {
	t.Helper()
	rewriteDeviceRunManifest(t, server, record, func(manifest *RunArchiveManifest) {
		manifest.IntervalSummariesFile, manifest.ResourceSamplesFile = "interval_summaries.jsonl", "resources.jsonl"
		for name, kind := range map[string]string{manifest.IntervalSummariesFile: "interval_summaries", manifest.ResourceSamplesFile: "resources"} {
			if err := os.WriteFile(filepath.Join(record.ArchivePath, name), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			manifest.Artifacts = append(manifest.Artifacts, RunArchiveArtifact{Name: name, Kind: "dataset", Format: "jsonl", RecordType: kind, SHA256: sha256BytesHex(nil)})
		}
		manifest.Provenance.LiveTables = []RunArchiveLiveTableSummary{{TableID: "table", Observations: &livetable.Observations{Version: 1, Throttled: 1}}}
	})
}

// announceArchivedRuns switches on, for runs already archived, everything an
// archived run announces itself to.
func announceArchivedRuns(t *testing.T, server *Server) chan map[string]any {
	t.Helper()
	if err := server.store.(*storage.SQLiteStore).CreateConfluenceConnection(&storage.ConfluenceConnection{ID: "wiki", ProjectID: storage.DefaultProjectID, Name: "Wiki", Enabled: true, AutoPublish: true,
		SiteURL: "https://example.atlassian.net", Email: "writer@example.com", SpaceID: "42", ParentPageID: "100", TokenSecretName: "wiki-token"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envRCAV2Projects, storage.DefaultProjectID)
	t.Setenv(envRCAAutoAnalyzeProjects, storage.DefaultProjectID)
	return notificationCapture(t, server, notificationEventRunValidity, "telemetry_acceptance")
}

// announcedArchive reports what a commit announced: a Confluence page, an
// automatic analysis (queued, or waiting to be).
func announcedArchive(t *testing.T, server *Server) (page, analysis bool) {
	t.Helper()
	store := server.store.(*storage.SQLiteStore)
	pages, err := store.ListConfluencePublications("device-run")
	if err != nil {
		t.Fatal(err)
	}
	analyses, err := store.LatestRCAAnalyses(storage.DefaultProjectID, []string{"device-run"})
	if err != nil {
		t.Fatal(err)
	}
	waiting, _, err := store.ListRCAAutoAdmissions(context.Background(), "", 4)
	if err != nil {
		t.Fatal(err)
	}
	return len(pages) != 0, analyses["device-run"].Latest != nil || len(waiting) != 0
}

// archivingActivity counts the run's "Automatic result archiving" entries.
func archivingActivity(t *testing.T, server *Server) int {
	t.Helper()
	events, err := server.store.(*storage.SQLiteStore).ListObjectActivity(storage.ObjectActivityFilter{ProjectID: storage.DefaultProjectID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.ActorSubject == "archive-finalizer" && event.ResourceID == "device-run" {
			count++
		}
	}
	return count
}

// Deleting old device files changes no result, so an old run is not announced
// by it to a Confluence space, webhook or automatic analysis that was switched
// on after the run. Any other change to the archive still is.
func TestDeviceDeletionAnnouncesNothing(t *testing.T) {
	deleted := func(t *testing.T, server *Server, pinned string) {
		t.Helper()
		record, manifest := catalogDeviceRecord(t, server)
		if manifest.DeviceEvidenceDeleted == nil || record.ManifestSHA256 == pinned {
			t.Fatal("nothing was deleted")
		}
		if run, ok := server.runner.GetTestSummary("device-run"); !ok || run.Archive == nil || run.Archive.ManifestSHA256 != record.ManifestSHA256 {
			t.Fatal("the run does not read its new archive")
		}
		reply := harDownloadRequest(t, server, "/api/v1/tests/device-run/archive/report?include_release_trend=false", "device-editor", harEditor)
		var report RunArchiveReport
		if err := json.Unmarshal(reply.Body.Bytes(), &report); err != nil || reply.Code != http.StatusOK || report.Validity == nil || report.Validity.Verdict != "suspect" {
			t.Fatalf("the run's report: %d %s", reply.Code, reply.Body.String())
		}
		lease, err := acquireArchiveMaterialized(context.Background(), record)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Release()
		if !archiveManifestIsPinned(record, pinned) {
			t.Fatal("a saved comparison of the run is stale")
		}
	}
	silent := func(t *testing.T, server *Server, received chan map[string]any) {
		t.Helper()
		expectNoNotification(t, received)
		if page, analysis := announcedArchive(t, server); page || analysis {
			t.Fatalf("Confluence page %t, automatic analysis %t", page, analysis)
		}
		if got := archivingActivity(t, server); got != 0 {
			t.Fatalf("%d activity entries", got)
		}
	}
	t.Run("sweep", func(t *testing.T) {
		server, record := expiredDeviceRun(t, 8*24*time.Hour)
		suspectRun(t, server, record)
		pinned := record.ManifestSHA256
		received := announceArchivedRuns(t, server)
		server.deleteExpiredDeviceEvidence(context.Background())
		deleted(t, server, pinned)
		silent(t, server, received)
		// The run is one that any other new archive would announce.
		server.runArchiveAttached("device-run")
		if payload := expectNotification(t, received); !strings.Contains(fmt.Sprint(payload), "suspect") {
			t.Fatalf("webhook %v", payload)
		}
		if _, analysis := announcedArchive(t, server); !analysis {
			t.Fatal("no automatic analysis")
		}
	})
	t.Run("retry worker", func(t *testing.T) {
		server, record := expiredDeviceRun(t, 8*24*time.Hour)
		suspectRun(t, server, record)
		pinned := record.ManifestSHA256
		received := announceArchivedRuns(t, server)
		stoppedDeviceDeletion(t, server, true)
		if err := server.retryArchiveFinalizationJobs(context.Background()); err != nil {
			t.Fatal(err)
		}
		deleted(t, server, pinned)
		silent(t, server, received)
	})
	t.Run("recovered upload", func(t *testing.T) {
		server, archive, pending := interruptedDeviceDeletion(t, true, suspectRun)
		received := announceArchivedRuns(t, server)
		if err := server.runner.processArchiveFinalizationJob(context.Background(), pending); err != nil {
			t.Fatal(err)
		}
		deleted(t, server, archive.record.ManifestSHA256)
		silent(t, server, received)
	})
	t.Run("recovered upload, old manifest gone", func(t *testing.T) {
		server, _, pending := interruptedDeviceDeletion(t, true, suspectRun)
		received := announceArchivedRuns(t, server)
		ctx := context.Background()
		bucket, err := openArchiveObjectBucket(ctx, currentArchiveBackend())
		if err != nil {
			t.Fatal(err)
		}
		defer bucket.Close()
		if err := bucket.Delete(ctx, currentArchiveBackend().objectKey("device-run", runArchiveManifestFileName)); err != nil {
			t.Fatal(err)
		}
		if err := server.runner.processArchiveFinalizationJob(ctx, pending); err != nil {
			t.Fatal(err)
		}
		if _, err := server.runner.archiveRefreshOutbox().GetArchiveRefreshJob("device-run"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("refresh job, which would announce the run: %v", err)
		}
		silent(t, server, received)
	})
	t.Run("recovered upload with another change", func(t *testing.T) {
		server, _, pending := interruptedDeviceDeletion(t, false)
		announceArchivedRuns(t, server)
		attached := make(chan string, 1)
		server.runner.archiveAttachedHook = func(testID string) { attached <- testID }
		if err := server.runner.processArchiveFinalizationJob(context.Background(), pending); err != nil {
			t.Fatal(err)
		}
		select {
		case <-attached:
		case <-time.After(10 * time.Second):
			t.Fatal("the new archive was not announced")
		}
		if page, _ := announcedArchive(t, server); !page {
			t.Fatal("no Confluence page")
		}
		if got := archivingActivity(t, server); got != 1 {
			t.Fatalf("%d activity entries, want 1", got)
		}
	})
}

// stoppedDeviceDeletion leaves what a controller leaves that stopped while it
// copied the archive for a deletion, or before it bound the copy to a job.
// It returns the refresh token.
func stoppedDeviceDeletion(t *testing.T, server *Server, bound bool) string {
	t.Helper()
	outbox := server.runner.archiveRefreshOutbox()
	refresh, err := outbox.BumpArchiveRefreshJob("device-run")
	if err != nil {
		t.Fatal(err)
	}
	if err := server.runner.markDeviceRetentionOnlyRefresh(refresh.IntentToken); err != nil {
		t.Fatal(err)
	}
	if !bound {
		return refresh.IntentToken
	}
	job, rebound, err := outbox.RebindArchiveRefreshToFinalization("device-run", refresh.IntentToken)
	if err != nil || !rebound {
		t.Fatal(rebound, err)
	}
	partial := filepath.Join(server.runner.runnerArchiveRoot(), "_publication", job.IntentToken, "device-run")
	if err := os.MkdirAll(partial, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partial, "transactions.jsonl"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	return refresh.IntentToken
}

// An interrupted deletion that the ordinary retry worker finds is dropped,
// with its partial copy, when the deletion waits, there is no room for the
// copy, or it fails; the next pass starts it afresh.
func TestRetryWorkerDropsAnInterruptedDeviceDeletion(t *testing.T) {
	for name, setup := range map[string]struct {
		block func(*testing.T, *Server)
		fails bool
	}{
		"waiting":      {block: func(_ *testing.T, server *Server) { server.runner.deviceDeletionWaits.Store(true) }},
		"switched off": {block: func(t *testing.T, _ *Server) { t.Setenv(envDeviceEvidenceRetentionDays, "off") }},
		"no room": {block: func(*testing.T, *Server) {
			optionalEvidenceFreeBytes = func(string) (int64, error) { return deviceEvidenceFreeSpaceReserve, nil }
		}},
		"fails": {fails: true, block: func(t *testing.T, _ *Server) { t.Setenv(envArchivePublicationMinFreeBytes, "1125899906842624") }},
	} {
		for _, bound := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, bound %t", name, bound), func(t *testing.T) {
				server, original := expiredDeviceRun(t, 8*24*time.Hour)
				free := optionalEvidenceFreeBytes
				t.Cleanup(func() { optionalEvidenceFreeBytes = free })
				token := stoppedDeviceDeletion(t, server, bound)
				setup.block(t, server)
				ctx, tr := context.Background(), server.runner
				err := errors.Join(server.retryArchiveFinalizationJobs(ctx), server.retryArchiveRefreshJobs(ctx))
				if (err != nil) != setup.fails {
					t.Fatalf("retry: %v", err)
				}
				if record, _ := catalogDeviceRecord(t, server); record.ArchivePath != original.ArchivePath {
					t.Fatal("the archive was copied for nothing")
				}
				if _, err := tr.archiveFinalizationOutbox().GetArchiveFinalizationJob("device-run"); !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("finalization job left: %v", err)
				}
				if _, err := tr.archiveRefreshOutbox().GetArchiveRefreshJob("device-run"); !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("refresh job left: %v", err)
				}
				requireNoDeviceMark(t, server, token)
				for _, namespace := range []string{"_publication", deviceRetentionMarkerDir} {
					if entries, _ := os.ReadDir(filepath.Join(resolveArchiveRoot(), namespace)); len(entries) != 0 {
						t.Fatalf("%s holds %v", namespace, entries)
					}
				}
			})
		}
	}
}

// Failed publications leave no copy, so they use up neither the runs nor the
// disk space of a pass; a limit of their own ends it.
func TestFailedDeviceDeletionsDoNotUseUpThePass(t *testing.T) {
	broken := func(t *testing.T, server *Server, record *storage.RunArchiveRecord) {
		rewriteDeviceRunManifest(t, server, record, func(manifest *RunArchiveManifest) {
			manifest.Artifacts = append(manifest.Artifacts, RunArchiveArtifact{Name: "gone.jsonl", Kind: "dataset", Format: "jsonl", SizeBytes: maxDeviceEvidencePendingBytes / 2})
		})
	}
	free := optionalEvidenceFreeBytes
	t.Cleanup(func() { optionalEvidenceFreeBytes = free })
	optionalEvidenceFreeBytes = func(string) (int64, error) { return 1 << 40, nil }

	server, first := expiredDeviceRun(t, 8*24*time.Hour)
	store := server.store.(*storage.SQLiteStore)
	broken(t, server, first)
	for i := range 4 {
		broken(t, server, addExpiredDeviceRun(t, server, store, fmt.Sprintf("broken-run-%d", i), 8*24*time.Hour))
	}
	var healthy []string
	for i := range maxDeviceEvidenceRunsPerSweep {
		healthy = append(healthy, fmt.Sprintf("healthy-run-%d", i))
		addExpiredDeviceRun(t, server, store, healthy[i], 8*24*time.Hour)
	}
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, healthy...); got != len(healthy) {
		t.Fatalf("%d of %d healthy runs done", got, len(healthy))
	}

	for i := range maxDeviceEvidenceRunsFailed {
		broken(t, server, addExpiredDeviceRun(t, server, store, fmt.Sprintf("more-broken-%d", i), 8*24*time.Hour))
	}
	logged := captureDeviceRetentionLog(t)
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := strings.Count(logged.String(), "was not deleted yet"); got != maxDeviceEvidenceRunsFailed {
		t.Fatalf("%d failed publications in one pass, want %d", got, maxDeviceEvidenceRunsFailed)
	}
}

// A pass whose controller loses the lease ends there, with one line.
func TestDevicePassEndsWhenTheLeaseIsLost(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	store := server.store.(*storage.SQLiteStore)
	ids := []string{"device-run"}
	for i := range 7 {
		ids = append(ids, fmt.Sprintf("lease-run-%d", i))
		addExpiredDeviceRun(t, server, store, ids[i+1], 8*24*time.Hour)
	}
	leadership := newExecutionLeadership(store, "device-pass")
	leadership.tick()
	t.Cleanup(leadership.relinquish)
	if !leadership.IsAdmitted() {
		t.Fatal("fixture: the lease was not acquired")
	}
	WithExecutionLeadership(leadership)(server.runner)
	free := optionalEvidenceFreeBytes
	t.Cleanup(func() { optionalEvidenceFreeBytes = free })
	started := 0
	optionalEvidenceFreeBytes = func(string) (int64, error) {
		if started++; started == 3 {
			leadership.relinquish()
		}
		return 1 << 40, nil
	}
	logged := captureDeviceRetentionLog(t)
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, ids...); got != 2 {
		t.Fatalf("%d runs done, want the 2 before the lease was lost: %s", got, logged)
	}
	if lines := logged.String(); strings.Count(lines, "no longer leads") != 1 || strings.Contains(lines, "was not deleted yet") {
		t.Fatalf("want one line for the lost lease: %s", lines)
	}
}

// Runs that fail before their publication starts end a pass too: an outage
// does not log one line for every due run.
func TestDevicePassEndsInAnOutage(t *testing.T) {
	server, _ := expiredDeviceRun(t, 8*24*time.Hour)
	store := server.store.(*storage.SQLiteStore)
	ids := []string{"device-run"}
	for i := range maxDeviceEvidenceRunsFailed + 5 {
		ids = append(ids, fmt.Sprintf("outage-run-%d", i))
		record := addExpiredDeviceRun(t, server, store, ids[i+1], 8*24*time.Hour)
		if err := os.Rename(record.ManifestPath, record.ManifestPath+".away"); err != nil {
			t.Fatal(err)
		}
	}
	logged := captureDeviceRetentionLog(t)
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := strings.Count(logged.String(), "could not check whether"); got != maxDeviceEvidenceRunsFailed {
		t.Fatalf("%d failed runs in one pass, want %d: %s", got, maxDeviceEvidenceRunsFailed, logged)
	}
	if strings.Contains(logged.String(), "was not deleted yet") {
		t.Fatalf("a run that could not be read is logged as one with device files: %s", logged)
	}
	if got := strings.Count(logged.String(), "too many runs failed"); got != 1 {
		t.Fatalf("%d lines for the end of the pass, want 1: %s", got, logged)
	}

	for _, id := range ids[1:] {
		path := filepath.Join(resolveArchiveRoot(), id, runArchiveManifestFileName)
		if err := os.Rename(path+".away", path); err != nil {
			t.Fatal(err)
		}
	}
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, ids...); got != len(ids) {
		t.Fatalf("%d of %d runs done after the outage", got, len(ids))
	}
}

// Archives that can never be read, of runs with or without a device, do not
// keep the due device runs waiting: those are done within two passes.
func TestUnreadableArchivesDoNotKeepDueDeviceRunsWaiting(t *testing.T) {
	for name, tc := range map[string]struct {
		broken, due               int
		brokenDevices, dueDevices bool // the stored groups say the run had a device
		passes                    int
	}{
		"device runs go first":                    {broken: 45, due: 10, dueDevices: true, passes: 1},
		"runs that failed go last":                {broken: 2*maxDeviceEvidenceRunsFailed - 1, due: 15, passes: 2},
		"unreadable device runs do not go first":  {broken: 12, due: 10, brokenDevices: true, passes: 2},
		"unreadable device runs that failed last": {broken: 19, due: 15, brokenDevices: true, dueDevices: true, passes: 2},
	} {
		t.Run(name, func(t *testing.T) {
			server, broken, due := unreadableAndDueRuns(t, tc.broken, tc.brokenDevices, tc.due, tc.dueDevices)
			logged := captureDeviceRetentionLog(t)
			for range tc.passes {
				logged.Reset()
				server.deleteExpiredDeviceEvidence(context.Background())
				if got := strings.Count(logged.String(), "could not check whether"); got > maxDeviceEvidenceRunsFailed {
					t.Fatalf("%d failed runs in one pass, want at most %d", got, maxDeviceEvidenceRunsFailed)
				}
			}
			if got := deletedDeviceRuns(t, server, due...); got != len(due) {
				t.Fatalf("%d of %d due device runs done after %d passes with %d unreadable archives", got, len(due), tc.passes, len(broken))
			}
		})
	}
}

// A device run that failed only for a while is tried again early, not after
// every unreadable archive of a run without a device.
func TestDeviceRunThatFailedOnceIsTriedAgainEarly(t *testing.T) {
	server, _, due := unreadableAndDueRuns(t, 45, false, 4, true)
	for _, id := range due {
		path := filepath.Join(resolveArchiveRoot(), id, runArchiveManifestFileName)
		if err := os.Rename(path, path+".away"); err != nil {
			t.Fatal(err)
		}
	}
	server.deleteExpiredDeviceEvidence(context.Background())
	for _, id := range due {
		if _, failed := deviceEvidenceFailed.Load(id); !failed {
			t.Fatalf("fixture: %s did not fail", id)
		}
		path := filepath.Join(resolveArchiveRoot(), id, runArchiveManifestFileName)
		if err := os.Rename(path+".away", path); err != nil {
			t.Fatal(err)
		}
	}
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, due...); got != len(due) {
		t.Fatalf("%d of %d device runs done in the pass after their failure", got, len(due))
	}
	for _, id := range due {
		if _, failed := deviceEvidenceFailed.Load(id); failed {
			t.Fatalf("the failure of %s is still remembered", id)
		}
	}
}

// lastReadArchive remembers which run's archive record was read last.
type lastReadArchive struct {
	*storage.SQLiteStore
	id string
}

func (s *lastReadArchive) GetRunArchive(id string) (*storage.RunArchiveRecord, error) {
	s.id = id
	return s.SQLiteStore.GetRunArchive(id)
}

// A run whose publication always runs out of disk ends each pass that comes to
// it, and does not keep the runs behind it waiting: neither a device run that
// failed before nor one whose groups do not name the device observer, also when
// the run waited for room in between.
func TestRunThatAlwaysRunsOutOfDiskDoesNotEndEveryPass(t *testing.T) {
	server, _, ids := unreadableAndDueRuns(t, 0, false, 2, true)
	store := &lastReadArchive{SQLiteStore: server.store.(*storage.SQLiteStore)}
	server.runner.archiveStore = sqliteOverlay(store)
	full, failedBefore := ids[0], ids[1]
	const unnamed = "unnamed-run"
	addExpiredDeviceRun(t, server, store.SQLiteStore, unnamed, 8*24*time.Hour)

	// The free disk is read when a run is admitted, right before its
	// publication reads the floor it keeps free.
	t.Setenv(envArchivePublicationMinFreeBytes, "1")
	noRoom := false
	optionalEvidenceFreeBytes = func(string) (int64, error) {
		floor := "1"
		if store.id == full {
			floor = "1125899906842624"
			if noRoom {
				return 0, nil
			}
		}
		return 1 << 40, os.Setenv(envArchivePublicationMinFreeBytes, floor)
	}
	failure := func(id string, at time.Time) deviceEvidenceFailure {
		return deviceEvidenceFailure{manifestSHA256: archivedManifestDigest(server.runner.tests[id]), at: at}
	}
	t.Cleanup(func() { deviceEvidenceFailed.Delete(full) })
	// Both failed before, the full one first: its new failure must renew the time.
	old := time.Now().Add(-2 * time.Hour)
	deviceEvidenceFailed.Store(full, failure(full, old))
	deviceEvidenceFailed.Store(failedBefore, failure(failedBefore, old.Add(time.Hour)))

	logged := captureDeviceRetentionLog(t)
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, failedBefore, unnamed); got != 0 || !strings.Contains(logged.String(), "no disk space to republish") {
		t.Fatalf("%d runs done, want the pass to end at the first run: %s", got, logged)
	}
	value, _ := deviceEvidenceFailed.Load(full)
	if remembered, _ := value.(deviceEvidenceFailure); !remembered.noSpace || !remembered.at.After(old.Add(time.Hour)) {
		t.Errorf("remembered %+v, want the new failure", value)
	}
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, failedBefore, unnamed); got != 2 {
		t.Fatalf("%d of the 2 other runs done in the second pass: %s", got, logged)
	}

	noRoom = true
	server.deleteExpiredDeviceEvidence(context.Background())
	noRoom = false
	const later = "later-run"
	addExpiredDeviceRun(t, server, store.SQLiteStore, later, 8*24*time.Hour)
	server.deleteExpiredDeviceEvidence(context.Background())
	if got := deletedDeviceRuns(t, server, later); got != 1 {
		t.Fatalf("a run behind the one that waited for room is not done: %s", logged)
	}
	if deletedDeviceRuns(t, server, full) != 0 {
		t.Fatal("fixture: the run that has no disk space was done")
	}
}

// The failures are remembered only for runs that still exist, and hold back
// only the archive that failed.
func TestDevicePassForgetsFailuresOfOtherArchives(t *testing.T) {
	server, broken, _ := unreadableAndDueRuns(t, 3, false, 1, false)
	server.deleteExpiredDeviceEvidence(context.Background())
	order := func() []string {
		var ids []string
		for _, test := range deviceEvidenceSweepOrder(server.deviceEvidenceRetentionSettings(), server.runner.listOperationalTestSnapshots()) {
			ids = append(ids, test.ID)
		}
		return ids
	}
	server.runner.mu.Lock()
	delete(server.runner.tests, broken[0])
	republished := *server.runner.tests[broken[1]].Archive
	republished.ManifestSHA256 = strings.Repeat("a", 64)
	server.runner.tests[broken[1]].Archive = &republished
	server.runner.mu.Unlock()
	if ids := order(); len(ids) != 3 || ids[2] != broken[2] {
		t.Fatalf("order %v, want only %s last", ids, broken[2])
	}
	if _, kept := deviceEvidenceFailed.Load(broken[0]); kept {
		t.Fatal("the failure of a run that is gone is still remembered")
	}
}

// unreadableAndDueRuns is a server with old runs whose manifest is gone and
// runs with due device files, in no order.
func unreadableAndDueRuns(t *testing.T, broken int, brokenDevices bool, due int, dueDevices bool) (*Server, []string, []string) {
	t.Helper()
	free := optionalEvidenceFreeBytes
	t.Cleanup(func() { optionalEvidenceFreeBytes = free })
	optionalEvidenceFreeBytes = func(string) (int64, error) { return 1 << 40, nil }
	server, first := expiredDeviceRun(t, 8*24*time.Hour)
	store := server.store.(*storage.SQLiteStore)
	add := func(record *storage.RunArchiveRecord, device bool) string {
		if device {
			server.runner.mu.Lock()
			server.runner.tests[record.TestID].Groups = []TestGroup{{Name: "device", Protocol: "appium"}}
			server.runner.mu.Unlock()
		}
		return record.TestID
	}
	dueIDs := []string{add(first, dueDevices)}
	for i := 1; i < due; i++ {
		dueIDs = append(dueIDs, add(addExpiredDeviceRun(t, server, store, fmt.Sprintf("due-run-%d", i), 8*24*time.Hour), dueDevices))
	}
	var brokenIDs []string
	for i := range broken {
		record := addExpiredDeviceRun(t, server, store, fmt.Sprintf("unreadable-run-%d", i), 8*24*time.Hour)
		if err := os.Remove(record.ManifestPath); err != nil {
			t.Fatal(err)
		}
		brokenIDs = append(brokenIDs, add(record, brokenDevices))
	}
	return server, brokenIDs, dueIDs
}

// A dropped publication whose local copy cannot be removed now still has the
// removal of the copy and of its uploaded objects queued.
func TestDroppedDeviceDeletionQueuesItsCleanupFirst(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("needs a directory it cannot write to")
	}
	server, _, pending := interruptedDeviceDeletion(t, true)
	tr := server.runner
	tr.deviceDeletionWaits.Store(true)
	staging := filepath.Join(tr.runnerArchiveRoot(), "_publication", pending.IntentToken)
	if err := os.MkdirAll(filepath.Join(staging, "partial"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(staging, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(staging, 0o700) })
	if err := tr.processArchiveFinalizationJob(context.Background(), pending); err == nil {
		t.Fatal("the failed removal is not reported")
	}
	jobs, err := server.store.(*storage.SQLiteStore).ListArchiveVersionCleanupJobs(10)
	if err != nil || len(jobs) != 1 || jobs[0].ArchiveRecord.ArchiveURI != pending.ArchiveRecord.ArchiveURI || jobs[0].ArchiveRecord.ArchivePath != filepath.Join(staging, "device-run") {
		t.Fatalf("cleanup jobs %+v %v", jobs, err)
	}
}
