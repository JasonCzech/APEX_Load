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
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/buildinfo"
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

// stoppedSettings stores a setting and then fails, as when the controller
// stops, or cannot write its file, right after the write to the database.
type stoppedSettings struct{ settingsPersistence }

func (s stoppedSettings) SaveSetting(key, value string) error {
	return errors.Join(s.settingsPersistence.SaveSetting(key, value), errors.New("injected stop"))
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
// try. A held deletion is not committed on that doubt: the job fails and is
// tried again. One that is due, or whose catalogued manifest is gone, is
// committed.
func TestHeldDeviceDeletionWaitsForTheCataloguedManifest(t *testing.T) {
	for name, setup := range map[string]struct{ held, gone, committed bool }{
		"held, read fails":    {held: true},
		"held, manifest gone": {held: true, gone: true, committed: true},
		"due, read fails":     {committed: true},
	} {
		t.Run(name, func(t *testing.T) {
			server, archive, pending := interruptedDeviceDeletion(t, true)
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
			if pending, err = tr.archiveFinalizationOutbox().GetArchiveFinalizationJob("device-run"); err != nil {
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
func interruptedDeviceDeletion(t *testing.T, only bool) (*Server, objectStoreDeviceArchive, *storage.ArchiveFinalizationJob) {
	t.Helper()
	server, fixture := expiredDeviceRun(t, 8*24*time.Hour)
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
	if err := tr.processArchiveFinalizationJob(ctx, job); err == nil || !strings.Contains(err.Error(), "injected archive catalog failure") {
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
