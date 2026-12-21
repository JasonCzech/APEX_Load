package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/blob"
	"gocloud.dev/blob/fileblob"
)

// objectStoreDeviceArchive is the device evidence fixture published to a
// local bucket as an object-store archive, with this test's own counters.
type objectStoreDeviceArchive struct {
	server *Server
	record *storage.RunArchiveRecord
	// opened counts bucket opens (one per whole-archive download and one
	// per lazy device fetch), hashes device artifact digests.
	opened, hashes *atomic.Int64
}

// newObjectStoreDeviceArchive publishes the fixture's files (changed by
// object, when given) and swaps a fresh object-store catalog record in,
// saved to the store and set under the runner's lock.
func newObjectStoreDeviceArchive(t *testing.T, object func(name string, data []byte) []byte) objectStoreDeviceArchive {
	t.Helper()
	server, fixture := deviceEvidenceFixture(t)
	t.Setenv("APEXLOAD_ARCHIVE_STAGING_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendS3)
	t.Setenv("APEXLOAD_ARCHIVE_BUCKET", "lazy-device")
	t.Setenv("APEXLOAD_ARCHIVE_REGION", "us-east-1")
	t.Setenv(envArchiveReaderCacheDir, t.TempDir())
	bucketDir := t.TempDir()
	opened, hashes := &atomic.Int64{}, &atomic.Int64{}
	previousOpen, previousHash := openArchiveObjectBucket, onDeviceArtifactHash
	openArchiveObjectBucket = func(context.Context, archiveBackendRuntime) (*blob.Bucket, error) {
		opened.Add(1)
		return fileblob.OpenBucket(bucketDir, nil)
	}
	onDeviceArtifactHash = func() { hashes.Add(1) }
	t.Cleanup(func() { openArchiveObjectBucket, onDeviceArtifactHash = previousOpen, previousHash })

	backend := currentArchiveBackend()
	bucket, err := fileblob.OpenBucket(bucketDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer bucket.Close()
	entries, err := os.ReadDir(fixture.ArchivePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(fixture.ArchivePath, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if object != nil {
			data = object(entry.Name(), data)
		}
		if err := bucket.WriteAll(context.Background(), backend.objectKey(fixture.TestID, entry.Name()), data, nil); err != nil {
			t.Fatal(err)
		}
	}
	manifestData, err := os.ReadFile(fixture.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	record := &storage.RunArchiveRecord{TestID: fixture.TestID, SchemaVersion: fixture.SchemaVersion, ArchiveBackend: archiveBackendS3,
		ArchiveURI: backend.runURI(fixture.TestID), ManifestURI: backend.manifestURI(fixture.TestID), ManifestSHA256: sha256BytesHex(manifestData),
		CreatedAt: fixture.CreatedAt, CompletedAt: fixture.CompletedAt}
	if err := server.runner.archiveStore.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.archives[record.TestID] = record
	server.runner.mu.Unlock()
	return objectStoreDeviceArchive{server: server, record: record, opened: opened, hashes: hashes}
}

// materialized acquires the archive and returns its cache directory.
func (a objectStoreDeviceArchive) materialized(t *testing.T) string {
	t.Helper()
	probe := *a.record
	lease, err := acquireArchiveMaterialized(context.Background(), &probe)
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()
	return probe.ArchivePath
}

// An object-store archive's device files are lazy: the report path never
// downloads them, and the device artifact route downloads the one it
// serves, once, and serves several ranges with one hash.
func TestObjectStoreDeviceEvidenceIsFetchedOnDemand(t *testing.T) {
	archive := newObjectStoreDeviceArchive(t, nil)
	// The report path: the sessions list materializes the archive.
	if reply := harDownloadRequest(t, archive.server, deviceBase+"/sessions", "device-user", harViewer); reply.Code != http.StatusOK {
		t.Fatalf("sessions %d: %s", reply.Code, reply.Body.String())
	}
	cacheRoot := archive.materialized(t)
	for _, name := range []string{deviceVideoName, deviceShotName} {
		if _, err := os.Stat(filepath.Join(cacheRoot, name)); !os.IsNotExist(err) {
			t.Fatalf("the archive's materialization downloaded %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(cacheRoot, "transactions.jsonl")); err != nil {
		t.Fatalf("the archive was not materialized: %v", err)
	}
	if got := archive.opened.Load(); got != 1 {
		t.Fatalf("the report path opened the bucket %d times, want the one archive download", got)
	}

	ranges := []struct {
		header string
		want   []byte
	}{{"bytes=0-15", deviceVideoBytes[:16]}, {"bytes=100-199", deviceVideoBytes[100:200]}, {"bytes=4000-", deviceVideoBytes[4000:]}}
	for _, tc := range ranges {
		req := httptest.NewRequest(http.MethodGet, deviceBase+"/artifacts/"+deviceVideoName, nil)
		req.Header.Set("X-Auth-Request-User", "device-editor")
		req.Header.Set("X-APEXLoad-Project-Roles", harEditor)
		req.Header.Set("Range", tc.header)
		reply := httptest.NewRecorder()
		archive.server.mux.ServeHTTP(reply, req)
		if reply.Code != http.StatusPartialContent || !bytes.Equal(reply.Body.Bytes(), tc.want) {
			t.Fatalf("range %s: %d, %d bytes", tc.header, reply.Code, reply.Body.Len())
		}
	}
	if got := archive.opened.Load() - 1; got != 1 {
		t.Fatalf("the video was downloaded %d times", got)
	}
	if got := archive.hashes.Load(); got != 1 {
		t.Fatalf("the video was hashed %d times", got)
	}
	if _, err := os.Stat(filepath.Join(cacheRoot, deviceShotName)); !os.IsNotExist(err) {
		t.Fatalf("serving the video fetched the screenshot: %v", err)
	}
}

// A lazily fetched object that differs from its manifest entry is refused
// and not kept.
func TestObjectStoreDeviceArtifactVerifiedOnFetch(t *testing.T) {
	archive := newObjectStoreDeviceArchive(t, func(name string, data []byte) []byte {
		if name == deviceVideoName {
			return bytes.Repeat([]byte("z"), len(data))
		}
		return data
	})
	reply := harDownloadRequest(t, archive.server, deviceBase+"/artifacts/"+deviceVideoName, "device-editor", harEditor)
	if reply.Code != http.StatusConflict {
		t.Fatalf("a changed object was served: %d", reply.Code)
	}
	if _, err := os.Stat(filepath.Join(archive.materialized(t), deviceVideoName)); !os.IsNotExist(err) {
		t.Fatalf("a refused object was kept: %v", err)
	}
}

// Verifying an object-store archive does not fetch its device files: each
// one not downloaded yet is not_checked, counted as unverifiable, so the
// verdict is verified_partial and says why. A downloaded one is hashed.
func TestObjectStoreDeviceEvidenceNotCheckedByVerify(t *testing.T) {
	archive := newObjectStoreDeviceArchive(t, nil)
	verify := func() *RunArchiveIntegrityReport {
		probe := *archive.record
		lease, err := acquireArchiveMaterialized(context.Background(), &probe)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Release()
		manifest, err := loadRunArchiveManifestFromRecord(&probe)
		if err != nil {
			t.Fatal(err)
		}
		return verifyRunArchiveIntegrity(&probe, manifest)
	}
	report := verify()
	statuses := map[string]string{}
	for _, artifact := range report.Artifacts {
		statuses[artifact.Name] = artifact.Status
	}
	// The fixture's transactions file has no recorded hash, so it is
	// unverifiable too; the device files add two.
	baseline := report.Unverifiable - 2
	if report.Status != integrityStatusVerifiedPartial || report.Verified || integrityNotCheckedCount(report) != 2 || statuses[deviceVideoName] != integrityArtifactNotChecked || statuses[deviceShotName] != integrityArtifactNotChecked || report.Matched+report.Unverifiable != report.Total || report.Mismatched != 0 {
		t.Fatalf("report %s: %+v", report.Status, statuses)
	}
	if !strings.Contains(report.Summary, "not checked until downloaded") {
		t.Fatalf("summary %q", report.Summary)
	}
	if got := archive.opened.Load(); got != 1 {
		t.Fatalf("verification fetched device files: %d bucket opens", got)
	}
	if reply := harDownloadRequest(t, archive.server, deviceBase+"/artifacts/"+deviceVideoName, "device-editor", harEditor); reply.Code != http.StatusOK {
		t.Fatalf("download %d", reply.Code)
	}
	report = verify()
	if report.Unverifiable != baseline+1 || integrityNotCheckedCount(report) != 1 || report.Status != integrityStatusVerifiedPartial {
		t.Fatalf("after the video's download: %s, %d unverifiable", report.Status, report.Unverifiable)
	}
}

// A lazy fetch flags its lease, so releasing it runs the cache's
// retention for the bytes it added.
func TestLazyFetchFlagsTheLease(t *testing.T) {
	archive := newObjectStoreDeviceArchive(t, nil)
	probe := *archive.record
	lease, err := acquireArchiveMaterialized(context.Background(), &probe)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(&probe)
	if err != nil {
		t.Fatal(err)
	}
	if lease.lazyDownloaded.Load() {
		t.Fatal("a lease was flagged before any lazy fetch")
	}
	if err := ensureLazyArchiveArtifact(context.Background(), &probe, lazyArchiveArtifacts(manifest)[deviceShotName], lease); err != nil {
		t.Fatal(err)
	}
	if !lease.lazyDownloaded.Load() {
		t.Fatal("a lazy fetch did not flag its lease")
	}
}

// A source whose sessions sidecar could not be fetched has its files
// counted, not fetched.
func TestDeviceFilesWithoutSessionsCounted(t *testing.T) {
	omitted, names := sessionsUnavailableOmissions([]RunArchiveEvidenceArtifact{deviceEntry(deviceVideoName, protocol.ArtifactDeviceVideo, deviceVideoBytes, 1), deviceEntry(deviceShotName, protocol.ArtifactDeviceScreenshot, deviceShotBytes, 2)})
	bundle := remoteArchiveBundle{target: "a", deviceSource: "source-a", deviceSessionsUnavailable: true, deviceOmitted: omitted, deviceOmittedNames: names}
	working := t.TempDir()
	var manifest RunArchiveManifest
	accept := func(RunArchiveEvidenceArtifact) (string, error) { return storage.EvidenceReceiptAccepted, nil }
	if err := mergeRemoteDeviceArtifacts(working, &manifest, []remoteArchiveBundle{bundle}, accept, &archiveOutputBudget{root: working, remaining: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if !manifest.DeviceEvidenceIncomplete || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedSessionsUnavailable] != 2 || len(manifest.DeviceArtifacts) != 0 {
		t.Fatalf("manifest %+v", manifest)
	}
}

// The verified-file memory holds the file's identity: a file replaced
// under the same name, size and time is hashed again.
func TestDeviceArtifactVerifiedKeepsFileIdentity(t *testing.T) {
	server, record := deviceEvidenceFixture(t)
	path := filepath.Join(record.ArchivePath, deviceVideoName)
	if reply := harDownloadRequest(t, server, deviceBase+"/artifacts/"+deviceVideoName, "device-editor", harEditor); reply.Code != http.StatusOK {
		t.Fatalf("first download %d", reply.Code)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(record.ArchivePath, "replacement")
	if err := os.WriteFile(replacement, bytes.Repeat([]byte("z"), len(deviceVideoBytes)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if reply := harDownloadRequest(t, server, deviceBase+"/artifacts/"+deviceVideoName, "device-editor", harEditor); reply.Code != http.StatusConflict {
		t.Fatalf("a replaced file was served from the verified memory: %d", reply.Code)
	}
}

// The merged sessions sidecar's room is reserved before any pixel is
// copied: pixels that would fill the optional room are omitted, and the
// sessions are still written.
func TestDeviceSessionsSidecarRoomReservedBeforePixels(t *testing.T) {
	previousFree := optionalEvidenceFreeBytes
	optionalEvidenceFreeBytes = func(string) (int64, error) { return 1 << 40, nil }
	t.Cleanup(func() { optionalEvidenceFreeBytes = previousFree })
	// Staged files on another filesystem are copied within the merge
	// budget (a same-filesystem move is charged at transfer).
	previousRename := renameStagedHAR
	renameStagedHAR = func(string, string) error { return &os.LinkError{Op: "rename", Err: errors.New("cross-device link")} }
	t.Cleanup(func() { renameStagedHAR = previousRename })
	staging, working := t.TempDir(), t.TempDir()
	path := filepath.Join(staging, deviceVideoName)
	if err := os.WriteFile(path, deviceVideoBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	entry := deviceEntry(deviceVideoName, protocol.ArtifactDeviceVideo, deviceVideoBytes, 1)
	entry.SourceIdentity = "source-a"
	sidecarEntry := RunArchiveEvidenceArtifact{Name: protocol.DeviceEvidenceSessionsFile, Kind: storage.EvidenceKindDeviceSessions, Fidelity: "native", SourceGeneration: "device_sessions", Sequence: 1, SHA256: strings.Repeat("d", 64), Bytes: 2048, SourceIdentity: "source-a"}
	bundle := remoteArchiveBundle{target: "a", deviceSource: "source-a", deviceArtifacts: []stagedRemoteHAR{{entry: entry, path: path}}}
	bundle.deviceSessions = &remoteDeviceSessions{entry: sidecarEntry, sessions: []protocol.DeviceEvidenceSession{{Recording: deviceRecording, Group: "Mobile",
		Artifacts: []protocol.DeviceEvidenceArtifactEntry{{Name: deviceVideoName, Kind: protocol.ArtifactDeviceVideo, Sequence: 1}}}}}
	room := sidecarEntry.Bytes + int64(len("source-a")+64)
	// The optional room (a quarter of the budget) holds the video or the
	// sessions, not both.
	optional := entry.Bytes + room/2
	budget := &archiveOutputBudget{root: working, remaining: 4 * optional}
	var manifest RunArchiveManifest
	accept := func(RunArchiveEvidenceArtifact) (string, error) { return storage.EvidenceReceiptAccepted, nil }
	if err := mergeRemoteDeviceArtifacts(working, &manifest, []remoteArchiveBundle{bundle}, accept, budget); err != nil {
		t.Fatal(err)
	}
	if manifest.DeviceEvidenceFile != protocol.DeviceEvidenceSessionsFile || manifest.DeviceEvidenceSessionCount != 1 {
		t.Fatalf("the sessions were crowded out: %q %d", manifest.DeviceEvidenceFile, manifest.DeviceEvidenceSessionCount)
	}
	if len(manifest.DeviceArtifacts) != 0 || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedArchiveQuota] != 1 {
		t.Fatalf("artifacts %+v omitted %+v", manifest.DeviceArtifacts, manifest.DeviceEvidenceOmitted)
	}
	// The unused part of the reservation went back.
	info, err := os.Stat(filepath.Join(working, protocol.DeviceEvidenceSessionsFile))
	if err != nil {
		t.Fatal(err)
	}
	if want := optional - info.Size(); budget.optional != want {
		t.Fatalf("optional room left %d, want %d", budget.optional, want)
	}
}
