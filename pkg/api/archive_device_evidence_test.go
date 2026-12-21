package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

var (
	deviceRecording  = strings.Repeat("c", 32)
	deviceVideoName  = "device_video_" + strings.Repeat("c", 32) + "_00001.mp4"
	deviceShotName   = "device_screenshot_" + strings.Repeat("c", 32) + "_00001.png"
	deviceVideoBytes = append([]byte("\x00\x00\x00\x18ftypmp42"), bytes.Repeat([]byte("v"), 5000)...)
	deviceShotBytes  = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("p"), 64)...)
	deviceBase       = "/api/v1/tests/device-run/archive/device"
)

func deviceEntry(name, kind string, content []byte, sequence int64) RunArchiveEvidenceArtifact {
	sum := sha256.Sum256(content)
	return RunArchiveEvidenceArtifact{Name: name, Kind: kind, Fidelity: "native", SourceGeneration: strings.TrimSuffix(name, filepath.Ext(name)), Sequence: sequence, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(content))}
}

// deviceEvidenceFixture archives a run that completed just now with one
// video segment and one screenshot.
func deviceEvidenceFixture(t *testing.T) (*Server, *storage.RunArchiveRecord) {
	t.Helper()
	return deviceEvidenceFixtureEnded(t, time.Now().UTC().Add(-time.Hour))
}

func deviceEvidenceFixtureEnded(t *testing.T, end time.Time) (*Server, *storage.RunArchiveRecord) {
	t.Helper()
	server, store := baselineTestServer(t)
	enableTrustedHeaderAuth(t, server)
	id := "device-run"
	root := t.TempDir()
	start := end.Add(-time.Minute)
	for name, content := range map[string][]byte{deviceVideoName: deviceVideoBytes, deviceShotName: deviceShotBytes, "transactions.jsonl": nil} {
		if err := os.WriteFile(filepath.Join(root, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	video, shot := deviceEntry(deviceVideoName, protocol.ArtifactDeviceVideo, deviceVideoBytes, 1), deviceEntry(deviceShotName, protocol.ArtifactDeviceScreenshot, deviceShotBytes, 2)
	// The session record carries a key no session record has: the list
	// cleans it out.
	sessions := []protocol.DeviceEvidenceSession{{Recording: deviceRecording, Group: "Mobile", VUserID: 1, Record: map[string]any{"provider": "generic", "unexpected_key": "leak"},
		Artifacts: []protocol.DeviceEvidenceArtifactEntry{{Name: deviceVideoName, Kind: protocol.ArtifactDeviceVideo, Sequence: 1, Bytes: video.Bytes, Index: []protocol.DeviceVideoIndexEntry{{Step: 1, Action: "Open", OffsetMs: 0}}}, {Name: deviceShotName, Kind: protocol.ArtifactDeviceScreenshot, Sequence: 1, Bytes: shot.Bytes, Step: 1}}}}
	var sidecar bytes.Buffer
	if err := protocol.WriteDeviceEvidenceSessions(&sidecar, sessions); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, protocol.DeviceEvidenceSessionsFile), sidecar.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sidecarSum := sha256.Sum256(sidecar.Bytes())
	manifest := RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: id, TestName: id, Status: "COMPLETE", CreatedAt: start, CompletedAt: end, Provenance: RunArchiveProvenance{StartedAt: &start}, TransactionsFile: "transactions.jsonl",
		DeviceArtifacts:    []RunArchiveEvidenceArtifact{video, shot},
		DeviceEvidenceFile: protocol.DeviceEvidenceSessionsFile, DeviceEvidenceSessionCount: 1,
		Artifacts: []RunArchiveArtifact{{Name: "transactions.jsonl", Kind: "dataset", Format: "jsonl", RecordType: "transactions"},
			{Name: deviceVideoName, Kind: "evidence", Format: "mp4", RecordType: runArchiveDeviceRecordType, SizeBytes: video.Bytes, SHA256: video.SHA256},
			{Name: deviceShotName, Kind: "evidence", Format: "png", RecordType: runArchiveDeviceRecordType, SizeBytes: shot.Bytes, SHA256: shot.SHA256},
			{Name: protocol.DeviceEvidenceSessionsFile, Kind: "evidence", Format: "jsonl", RecordType: runArchiveDeviceSessionsRecordType, Count: 1, SizeBytes: int64(sidecar.Len()), SHA256: hex.EncodeToString(sidecarSum[:])}}}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, ProjectID: storage.DefaultProjectID, Status: "COMPLETE", Groups: []any{}, StartTime: start}); err != nil {
		t.Fatal(err)
	}
	record := &storage.RunArchiveRecord{TestID: id, SchemaVersion: archiveSchemaVersion, ArchivePath: root, ManifestPath: filepath.Join(root, "manifest.json"), CreatedAt: start, CompletedAt: end}
	if err := store.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	server.runner.archives[id] = record
	return server, record
}

func TestDeviceSessionsListedToViewers(t *testing.T) {
	server, _ := deviceEvidenceFixture(t)
	for _, tc := range []struct {
		roles       string
		canDownload bool
	}{{harViewer, false}, {harEditor, true}} {
		reply := harDownloadRequest(t, server, deviceBase+"/sessions", "device-user", tc.roles)
		if reply.Code != http.StatusOK {
			t.Fatalf("%s list: %d %s", tc.roles, reply.Code, reply.Body.String())
		}
		var list DeviceEvidenceList
		if err := json.Unmarshal(reply.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Sessions) != 1 || len(list.Sessions[0].Artifacts) != 2 || list.CanDownload != tc.canDownload || list.Expired || list.ExpiresAt.IsZero() || list.DownloadRole != RoleEditor {
			t.Fatalf("%s list %+v", tc.roles, list)
		}
		// The list reads the sidecar and cleans each record as a merge does.
		if _, leaked := list.Sessions[0].Record["unexpected_key"]; leaked || list.Sessions[0].Record["provider"] != "generic" || len(list.Sessions[0].Artifacts[0].Index) != 1 {
			t.Fatalf("%s session %+v", tc.roles, list.Sessions[0])
		}
	}
	if reply := harDownloadRequest(t, server, deviceBase+"/sessions", "device-user", harOtherEditor); reply.Code != http.StatusForbidden {
		t.Fatalf("another project's editor listed device sessions: %d", reply.Code)
	}
}

func TestDeviceArtifactDownloadRequiresEditor(t *testing.T) {
	server, record := deviceEvidenceFixture(t)
	path := deviceBase + "/artifacts/" + deviceShotName
	for _, roles := range []string{harViewer, harOtherEditor} {
		if reply := harDownloadRequest(t, server, path, "device-user", roles); reply.Code != http.StatusForbidden {
			t.Fatalf("%s downloaded a screenshot: %d", roles, reply.Code)
		}
	}
	reply := harDownloadRequest(t, server, path, "device-editor", harEditor)
	if reply.Code != http.StatusOK || reply.Header().Get("Content-Type") != "image/png" || !bytes.Equal(reply.Body.Bytes(), deviceShotBytes) {
		t.Fatalf("screenshot download %d %v", reply.Code, reply.Header())
	}
	// The generic archive file route never serves pixels, even to an editor.
	if reply := harDownloadRequest(t, server, "/api/v1/tests/device-run/archive/files/"+deviceShotName, "device-editor", harEditor); reply.Code != http.StatusNotFound {
		t.Fatalf("the generic file route served a screenshot: %d", reply.Code)
	}
	// Only declared device artifacts are served.
	for _, name := range []string{"manifest.json", "transactions.jsonl", "device_video_" + strings.Repeat("d", 32) + "_00001.mp4", "..%2Fmanifest.json"} {
		if reply := harDownloadRequest(t, server, deviceBase+"/artifacts/"+name, "device-editor", harEditor); reply.Code != http.StatusNotFound {
			t.Fatalf("%s: %d", name, reply.Code)
		}
	}
	if err := os.WriteFile(filepath.Join(record.ArchivePath, deviceShotName), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if reply := harDownloadRequest(t, server, path, "device-editor", harEditor); reply.Code != http.StatusConflict {
		t.Fatalf("a changed screenshot was served: %d", reply.Code)
	}
}

func TestDeviceVideoServedWithRange(t *testing.T) {
	server, _ := deviceEvidenceFixture(t)
	req := httptest.NewRequest(http.MethodGet, deviceBase+"/artifacts/"+deviceVideoName, nil)
	req.Header.Set("X-Auth-Request-User", "device-editor")
	req.Header.Set("X-APEXLoad-Project-Roles", harEditor)
	req.Header.Set("Range", "bytes=4-11")
	reply := httptest.NewRecorder()
	server.mux.ServeHTTP(reply, req)
	if reply.Code != http.StatusPartialContent || reply.Body.String() != "ftypmp42" || reply.Header().Get("Content-Type") != "video/mp4" || reply.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("range %d %q %v", reply.Code, reply.Body.String(), reply.Header())
	}
}

func TestDeviceEvidenceRetentionExpiresDownloads(t *testing.T) {
	server, _ := deviceEvidenceFixtureEnded(t, time.Now().UTC().Add(-8*24*time.Hour))
	reply := harDownloadRequest(t, server, deviceBase+"/artifacts/"+deviceVideoName, "device-editor", harEditor)
	if reply.Code != http.StatusGone || !strings.Contains(reply.Body.String(), protocol.DeviceEvidenceOmittedRetention) {
		t.Fatalf("expired download %d (%d bytes)", reply.Code, reply.Body.Len())
	}
	var list DeviceEvidenceList
	reply = harDownloadRequest(t, server, deviceBase+"/sessions", "device-editor", harEditor)
	if err := json.Unmarshal(reply.Body.Bytes(), &list); err != nil || !list.Expired || list.CanDownload {
		t.Fatalf("expired list %+v %v", list, err)
	}
	// A longer setting keeps them served.
	settings := server.runner.GetSystemSettingsDurable()
	settings.ArchiveRetention.DeviceEvidenceRetentionDays = 30
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	if reply := harDownloadRequest(t, server, deviceBase+"/artifacts/"+deviceVideoName, "device-editor", harEditor); reply.Code != http.StatusOK {
		t.Fatalf("download within a 30-day retention: %d", reply.Code)
	}
	if err := validateArchiveRetentionSettings(ArchiveRetentionSettings{DefaultRetentionDays: 1, DeviceEvidenceRetentionDays: -1}); err == nil {
		t.Fatal("a negative device evidence retention was accepted")
	}
}

// Retention falls back to the archive's creation, and with no time known
// at all serves nothing.
func TestDeviceEvidenceRetentionFailsClosed(t *testing.T) {
	settings := normalizeArchiveRetentionSettings(ArchiveRetentionSettings{})
	created := time.Now().UTC().Add(-time.Hour)
	expiresAt, known := deviceEvidenceExpiresAt(settings, &ManagedTest{}, &storage.RunArchiveRecord{CreatedAt: created})
	if !known || !expiresAt.Equal(created.Add(7*24*time.Hour)) || deviceEvidenceExpired(expiresAt, known) {
		t.Fatalf("created-at fallback %v %v", expiresAt, known)
	}
	if expiresAt, known := deviceEvidenceExpiresAt(settings, &ManagedTest{}, &storage.RunArchiveRecord{}); known || !deviceEvidenceExpired(expiresAt, known) {
		t.Fatal("device evidence with no known time is served")
	}
}

// A video's SHA-256 is checked once per file, not on every range request.
func TestDeviceArtifactHashedOncePerFile(t *testing.T) {
	server, record := deviceEvidenceFixture(t)
	path := filepath.Join(record.ArchivePath, deviceVideoName)
	get := func() int {
		req := httptest.NewRequest(http.MethodGet, deviceBase+"/artifacts/"+deviceVideoName, nil)
		req.Header.Set("X-Auth-Request-User", "device-editor")
		req.Header.Set("X-APEXLoad-Project-Roles", harEditor)
		req.Header.Set("Range", "bytes=0-15")
		reply := httptest.NewRecorder()
		server.mux.ServeHTTP(reply, req)
		return reply.Code
	}
	if code := get(); code != http.StatusPartialContent {
		t.Fatalf("first range %d", code)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Same size and time, other bytes: a re-hash would refuse it, the
	// verified file is served.
	changed := bytes.Repeat([]byte("z"), len(deviceVideoBytes))
	if err := os.WriteFile(path, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if code := get(); code != http.StatusPartialContent {
		t.Fatalf("second range re-hashed the video: %d", code)
	}
	// A new modification time is verified again.
	if err := os.Chtimes(path, info.ModTime().Add(time.Second), info.ModTime().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if code := get(); code != http.StatusConflict {
		t.Fatalf("a changed video was served: %d", code)
	}
}

// A distributed run's device artifacts are merged with their sessions; one
// whose receipt is refused is counted, not listed.
func TestDeviceScreenshotSurvivesDistributedRun(t *testing.T) {
	staging, working := t.TempDir(), t.TempDir()
	var staged []stagedRemoteHAR
	for name, content := range map[string][]byte{deviceShotName: deviceShotBytes, deviceVideoName: deviceVideoBytes} {
		path := filepath.Join(staging, name)
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		kind := protocol.ArtifactDeviceScreenshot
		if strings.HasSuffix(name, ".mp4") {
			kind = protocol.ArtifactDeviceVideo
		}
		entry := deviceEntry(name, kind, content, 1)
		entry.SourceIdentity = "source-a"
		if !validDeclaredDeviceArtifact(entry) {
			t.Fatalf("fixture entry %+v is invalid", entry)
		}
		staged = append(staged, stagedRemoteHAR{entry: entry, path: path})
	}
	var accepted []RunArchiveEvidenceArtifact
	accept := func(entry RunArchiveEvidenceArtifact) (string, error) {
		if entry.Kind == protocol.ArtifactDeviceVideo {
			return storage.EvidenceReceiptTombstoned, nil
		}
		accepted = append(accepted, entry)
		return storage.EvidenceReceiptAccepted, nil
	}
	bundle := remoteArchiveBundle{target: "a", deviceSource: "source-a", deviceArtifacts: staged}
	bundle.manifest.DevicePixelsKeptAfterSecret = true
	sidecarEntry := RunArchiveEvidenceArtifact{Name: protocol.DeviceEvidenceSessionsFile, Kind: storage.EvidenceKindDeviceSessions, Fidelity: "native", SourceGeneration: "device_sessions", Sequence: 1, SHA256: strings.Repeat("d", 64), Bytes: 512, SourceIdentity: "source-a"}
	bundle.deviceSessions = &remoteDeviceSessions{entry: sidecarEntry, sessions: []protocol.DeviceEvidenceSession{{Recording: deviceRecording, Group: "Mobile", Record: map[string]any{"provider": "generic", "pixels_opt_in": true},
		Artifacts: []protocol.DeviceEvidenceArtifactEntry{{Name: deviceVideoName, Kind: protocol.ArtifactDeviceVideo, Sequence: 1}, {Name: deviceShotName, Kind: protocol.ArtifactDeviceScreenshot, Sequence: 1, Step: 3}, {Name: "device_video_" + strings.Repeat("e", 32) + "_00001.mp4", Kind: protocol.ArtifactDeviceVideo}}}}}
	var manifest RunArchiveManifest
	if err := mergeRemoteDeviceArtifacts(working, &manifest, []remoteArchiveBundle{bundle}, accept, &archiveOutputBudget{root: working, remaining: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	// The screenshot is receipted, and so is the source's sessions
	// sidecar once the archive holds its sessions.
	if len(manifest.DeviceArtifacts) != 1 || manifest.DeviceArtifacts[0].Name != deviceShotName || len(accepted) != 2 || accepted[0].Kind != storage.EvidenceKindDeviceScreenshot || accepted[1] != sidecarEntry {
		t.Fatalf("merged %+v accepted %+v", manifest.DeviceArtifacts, accepted)
	}
	if _, err := os.Stat(filepath.Join(working, deviceVideoName)); !os.IsNotExist(err) {
		t.Fatal("a segment without a receipt stayed in the archive")
	}
	if !manifest.DeviceEvidenceIncomplete || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedReceipt] != 1 || !manifest.DevicePixelsKeptAfterSecret {
		t.Fatalf("manifest %+v", manifest)
	}
	if manifest.DeviceEvidenceFile != protocol.DeviceEvidenceSessionsFile || manifest.DeviceEvidenceSessionCount != 1 {
		t.Fatalf("sidecar %q, %d sessions", manifest.DeviceEvidenceFile, manifest.DeviceEvidenceSessionCount)
	}
	sessions, err := readDeviceEvidenceSidecar(working, manifest.DeviceEvidenceFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].SourceIdentity != "source-a" || len(sessions[0].Artifacts) != 1 || sessions[0].Artifacts[0].Step != 3 || sessions[0].Omitted[protocol.ArtifactDeviceVideo][protocol.DeviceEvidenceOmittedReceipt] != 1 {
		t.Fatalf("sessions %+v", sessions)
	}
	if keep, _ := sessions[0].Record["pixels_opt_in"].(bool); !keep {
		t.Fatalf("the opt-in left the session record: %+v", sessions[0].Record)
	}
}

// A local run copies device artifacts into its archive and lists them in
// the integrity descriptors; a safe export never carries them.
func TestLocalRunArchiveKeepsDeviceEvidence(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "local-device", Name: "local"}, RunArchiveProvenance{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "scratch")
	if err := os.WriteFile(path, deviceVideoBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	artifact := protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceVideo, Path: path, Recording: deviceRecording, Sequence: 1, Bytes: int64(len(deviceVideoBytes)), Index: []protocol.DeviceVideoIndexEntry{{Step: 1, Action: "Open"}}}
	if err := writer.RecordDeviceArtifact(artifact); err != nil {
		t.Fatal(err)
	}
	if err := writer.RecordDeviceArtifact(artifact); err == nil {
		t.Fatal("a repeated segment was kept")
	}
	if err := writer.RecordDeviceArtifact(protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceScreenshot, Recording: deviceRecording, OmittedReason: protocol.DeviceEvidenceOmittedSecretWithheld}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Finalize("COMPLETE", time.Now().UTC(), "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	manifest := writer.manifest
	if len(manifest.DeviceArtifacts) != 1 || manifest.DeviceArtifacts[0].Name != deviceVideoName || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedSecretWithheld] != 1 || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedDuplicate] != 1 {
		t.Fatalf("manifest device evidence %+v %v", manifest.DeviceArtifacts, manifest.DeviceEvidenceOmitted)
	}
	described := false
	for _, descriptor := range manifest.Artifacts {
		described = described || descriptor.Name == deviceVideoName && descriptor.RecordType == runArchiveDeviceRecordType && descriptor.SHA256 == manifest.DeviceArtifacts[0].SHA256
	}
	sidecarDescribed := false
	for _, descriptor := range manifest.Artifacts {
		sidecarDescribed = sidecarDescribed || descriptor.Name == protocol.DeviceEvidenceSessionsFile && descriptor.RecordType == runArchiveDeviceSessionsRecordType && descriptor.SHA256 != ""
	}
	sessions, err := readDeviceEvidenceSidecar(writer.rootDir, manifest.DeviceEvidenceFile)
	if !described || !sidecarDescribed || err != nil || len(sessions) != 1 || len(sessions[0].Artifacts) != 1 || manifest.DeviceEvidenceSessionCount != 1 {
		t.Fatalf("descriptors %+v sessions %+v (%v)", manifest.Artifacts, sessions, err)
	}
}

// An archive keeping far more device artifacts than the generic 256 stays
// readable: materialization's inventory, integrity validation (the CI
// evidence path), and orphan recovery all cover every device file.
func TestArchiveWithManyDeviceArtifactsStaysReadable(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "many-device", Name: "many"}, RunArchiveProvenance{})
	if err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	const shots = 320
	for i := 0; i < shots; i++ {
		recording := strings.Repeat(string("ab"[i%2]), 32)
		path := filepath.Join(scratch, fmt.Sprintf("shot-%d", i))
		content := append(append([]byte(nil), deviceShotBytes...), byte(i), byte(i>>8))
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		artifact := protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceScreenshot, Path: path, Recording: recording, Sequence: i/2 + 1, Bytes: int64(len(content)), Step: i}
		if err := writer.RecordDeviceArtifact(artifact); err != nil {
			t.Fatal(err)
		}
	}
	record, err := writer.Finalize("COMPLETE", time.Now().UTC(), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest := writer.manifest
	if len(manifest.DeviceArtifacts) != shots || manifest.DeviceEvidenceSessionCount != 2 {
		t.Fatalf("%d device artifacts, %d sessions", len(manifest.DeviceArtifacts), manifest.DeviceEvidenceSessionCount)
	}
	names, err := materializationArtifactNames(&manifest)
	if err != nil || len(names) < shots+1 {
		t.Fatalf("materialization inventory: %d names, %v", len(names), err)
	}
	if err := validateMaterializedArchiveWithManifestContext(context.Background(), record, record.ArchivePath, record.ManifestPath, &manifest); err != nil {
		t.Fatalf("integrity validation (the CI evidence path): %v", err)
	}
	root, err := os.OpenRoot(record.ArchivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := validateOrphanArchiveArtifacts(context.Background(), root, &manifest, 0, archiveBackendFilesystem); err != nil {
		t.Fatalf("orphan recovery validation: %v", err)
	}
	// A filesystem archive's device files are hashed like any other file:
	// a changed one fails. An object-store archive's are checked against
	// their manifest entry only (their digest is checked when they are
	// fetched or served): one that is not local passes, a descriptor that
	// differs from its entry fails.
	changed := filepath.Join(record.ArchivePath, manifest.DeviceArtifacts[shots/2].Name)
	original, err := os.ReadFile(changed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(changed, bytes.Repeat([]byte("z"), len(original)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateOrphanArchiveArtifacts(context.Background(), root, &manifest, 0, archiveBackendFilesystem); err == nil {
		t.Fatal("a changed device file passed filesystem orphan validation")
	}
	if err := validateMaterializedArchiveWithManifestContext(context.Background(), record, record.ArchivePath, record.ManifestPath, &manifest); err == nil {
		t.Fatal("a changed device file passed filesystem integrity validation")
	}
	if err := os.Remove(changed); err != nil {
		t.Fatal(err)
	}
	if err := validateOrphanArchiveArtifacts(context.Background(), root, &manifest, 0, archiveBackendS3); err != nil {
		t.Fatalf("object-store orphan validation needed a device file locally: %v", err)
	}
	objectStore := *record
	objectStore.ArchiveBackend = archiveBackendS3
	if err := validateMaterializedArchiveWithManifestContext(context.Background(), &objectStore, record.ArchivePath, record.ManifestPath, &manifest); err != nil {
		t.Fatalf("object-store integrity validation needed a device file locally: %v", err)
	}
	for index := range manifest.Artifacts {
		if manifest.Artifacts[index].Name == manifest.DeviceArtifacts[shots/2].Name {
			manifest.Artifacts[index].SizeBytes++
		}
	}
	if err := validateOrphanArchiveArtifacts(context.Background(), root, &manifest, 0, archiveBackendS3); err == nil {
		t.Fatal("a device descriptor that differs from its entry passed orphan validation")
	}
	// Past the device list's own limit the inventory is refused.
	over := RunArchiveManifest{}
	for i := 0; i <= maxArchiveMaterializedArtifacts; i++ {
		over.Artifacts = append(over.Artifacts, RunArchiveArtifact{Name: fmt.Sprintf("file-%05d.jsonl", i)})
	}
	if _, err := materializationArtifactNames(&over); err == nil {
		t.Fatal("an inventory past the limit was accepted")
	}
}

// A generator's sessions sidecar is fetched, verified against its
// descriptor and read; a broken or miscounted one leaves the sessions out
// and returns its reservation.
func TestRemoteDeviceSessionsSidecarFetched(t *testing.T) {
	var content bytes.Buffer
	sessions := []protocol.DeviceEvidenceSession{{Recording: deviceRecording, Group: "Mobile", Artifacts: []protocol.DeviceEvidenceArtifactEntry{{Name: deviceVideoName, Kind: protocol.ArtifactDeviceVideo, Sequence: 1, Index: []protocol.DeviceVideoIndexEntry{{Step: 1, Action: "Open"}}}}}}
	if err := protocol.WriteDeviceEvidenceSessions(&content, sessions); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content.Bytes())
	declared := &RunArchiveEvidenceArtifact{Name: protocol.DeviceEvidenceSessionsFile, Kind: remoteDeviceSessionsKind, Fidelity: "native", SourceGeneration: "device_sessions", Sequence: 1, Bytes: int64(content.Len()), SHA256: hex.EncodeToString(sum[:])}
	allowance := &remoteArchiveTransferBudget{remaining: 1 << 20}
	whole := &partialArchiveClient{content: map[string][]byte{declared.Name: content.Bytes()}}
	read, unavailable := fetchRemoteDeviceSessions(context.Background(), &optionalEvidenceSource{client: whole}, "run", "source-a", t.TempDir(), declared, 1, allowance)
	if unavailable || read == nil || len(read.sessions) != 1 || len(read.sessions[0].Artifacts[0].Index) != 1 || allowance.remaining != 1<<20 || read.entry.SourceIdentity != "source-a" || read.entry.SHA256 != declared.SHA256 {
		t.Fatalf("sessions %+v unavailable %v remaining %d", read, unavailable, allowance.remaining)
	}
	broken := &partialArchiveClient{content: map[string][]byte{declared.Name: content.Bytes()}, failAfter: map[string]int{declared.Name: content.Len() / 2}}
	if read, unavailable := fetchRemoteDeviceSessions(context.Background(), &optionalEvidenceSource{client: broken}, "run", "source-b", t.TempDir(), declared, 1, allowance); !unavailable || read != nil || allowance.remaining != 1<<20 {
		t.Fatalf("a broken sidecar: %+v %v remaining %d", read, unavailable, allowance.remaining)
	}
	if _, unavailable := fetchRemoteDeviceSessions(context.Background(), &optionalEvidenceSource{client: whole}, "run", "source-c", t.TempDir(), declared, 2, allowance); !unavailable {
		t.Fatal("a sidecar holding fewer sessions than declared was read")
	}
}
