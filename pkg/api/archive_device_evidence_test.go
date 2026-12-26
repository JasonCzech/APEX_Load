package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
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
	if err := validateArchiveRetentionSettings(ArchiveRetentionSettings{DefaultRetentionDays: 1, DeviceEvidenceRetentionDays: -2}); err == nil {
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
	for _, entry := range manifest.DeviceArtifacts {
		if info, err := os.Stat(filepath.Join(working, entry.Name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("merged device file mode: %v %v", info, err)
		}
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
	// A device file is its owner's only.
	if info, err := os.Stat(filepath.Join(writer.rootDir, deviceVideoName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("device file mode: %v %v", info, err)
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

// A generator whose every device file was omitted still has its sessions
// sidecar receipted; the receipt names that generator, so the published
// archive's acknowledgement reaches it and it deletes the sidecar.
func TestSidecarOnlySourceReceiptNamesItsGenerator(t *testing.T) {
	working := t.TempDir()
	sidecarEntry := RunArchiveEvidenceArtifact{Name: protocol.DeviceEvidenceSessionsFile, Kind: storage.EvidenceKindDeviceSessions, Fidelity: "native", SourceGeneration: "device_sessions", Sequence: 1, SHA256: strings.Repeat("d", 64), Bytes: 512, SourceIdentity: "source-b"}
	bundle := remoteArchiveBundle{target: "generator-b:9091", deviceSource: "source-b"}
	bundle.manifest.DeviceEvidenceOmitted = map[string]int64{protocol.DeviceEvidenceOmittedSecretWithheld: 2}
	bundle.deviceSessions = &remoteDeviceSessions{entry: sidecarEntry, sessions: []protocol.DeviceEvidenceSession{{Recording: deviceRecording, Group: "Mobile",
		Omitted: map[string]map[string]int64{protocol.ArtifactDeviceVideo: {protocol.DeviceEvidenceOmittedSecretWithheld: 1}, protocol.ArtifactDeviceScreenshot: {protocol.DeviceEvidenceOmittedSecretWithheld: 1}}}}}
	bundles := []remoteArchiveBundle{bundle}
	targets := remoteEvidenceTargets(bundles)
	receiptTargets := map[string]string{}
	accept := func(entry RunArchiveEvidenceArtifact) (string, error) {
		receiptTargets[entry.Name] = targets[entry.SourceIdentity]
		return storage.EvidenceReceiptAccepted, nil
	}
	var manifest RunArchiveManifest
	if err := mergeRemoteDeviceArtifacts(working, &manifest, bundles, accept, &archiveOutputBudget{root: working, remaining: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if manifest.DeviceEvidenceFile != protocol.DeviceEvidenceSessionsFile || len(manifest.DeviceArtifacts) != 0 {
		t.Fatalf("merged %q, %d files", manifest.DeviceEvidenceFile, len(manifest.DeviceArtifacts))
	}
	if target, ok := receiptTargets[protocol.DeviceEvidenceSessionsFile]; !ok || target != "generator-b:9091" {
		t.Fatalf("the sidecar's receipt names %q (receipted %v)", target, ok)
	}
}

// A local run past the run's session limit refuses a new session's file
// (counted session_limit) instead of copying it unlisted.
func TestLocalRunArchiveRefusesDeviceFilesPastSessionLimit(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "local-device-sessions", Name: "local"}, RunArchiveProvenance{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range protocol.MaxDeviceEvidenceSessionsPerRun {
		if err := writer.RecordDeviceArtifact(protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceVideo, Recording: fmt.Sprintf("%032x", i), OmittedReason: protocol.DeviceEvidenceOmittedSecretWithheld}); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "scratch")
	if err := os.WriteFile(path, deviceShotBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	err = writer.RecordDeviceArtifact(protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceScreenshot, Path: path, Recording: deviceRecording, Sequence: 1, Bytes: int64(len(deviceShotBytes))})
	var omitted *protocol.DeviceEvidenceOmissionError
	if !errors.As(err, &omitted) || omitted.Reason != protocol.DeviceEvidenceOmittedSessionLimit {
		t.Fatalf("an artifact past the session limit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(writer.rootDir, deviceShotName)); !os.IsNotExist(err) {
		t.Fatalf("an unlisted artifact was copied: %v", err)
	}
	if len(writer.manifest.DeviceArtifacts) != 0 || writer.manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedSessionLimit] != 1 {
		t.Fatalf("manifest %+v %v", writer.manifest.DeviceArtifacts, writer.manifest.DeviceEvidenceOmitted)
	}
	if _, err := writer.Finalize("COMPLETE", time.Now().UTC(), "", false, false, nil); err != nil {
		t.Fatal(err)
	}
}

// Merging generators past the run's session limit does not copy the files
// of the sessions it cannot list: they are counted session_limit, never
// receipted.
func TestMergedDeviceFilesPastSessionLimitAreNotCopied(t *testing.T) {
	staging, working := t.TempDir(), t.TempDir()
	full := make([]protocol.DeviceEvidenceSession, protocol.MaxDeviceEvidenceSessionsPerRun)
	for i := range full {
		full[i] = protocol.DeviceEvidenceSession{Recording: fmt.Sprintf("%032x", i)}
	}
	sidecar := func(source string, sessions int) *remoteDeviceSessions {
		entry := RunArchiveEvidenceArtifact{Name: protocol.DeviceEvidenceSessionsFile, Kind: storage.EvidenceKindDeviceSessions, Fidelity: "native", SourceGeneration: "device_sessions", Sequence: 1, SHA256: strings.Repeat("d", 64), Bytes: int64(sessions) * 128, SourceIdentity: source}
		return &remoteDeviceSessions{entry: entry}
	}
	first := remoteArchiveBundle{target: "a", deviceSource: "source-a", deviceSessions: sidecar("source-a", len(full))}
	first.deviceSessions.sessions = full
	path := filepath.Join(staging, deviceShotName)
	if err := os.WriteFile(path, deviceShotBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	entry := deviceEntry(deviceShotName, protocol.ArtifactDeviceScreenshot, deviceShotBytes, 1)
	entry.SourceIdentity = "source-b"
	second := remoteArchiveBundle{target: "b", deviceSource: "source-b", deviceSessions: sidecar("source-b", 1), deviceArtifacts: []stagedRemoteHAR{{entry: entry, path: path}}}
	second.deviceSessions.sessions = []protocol.DeviceEvidenceSession{{Recording: deviceRecording, Artifacts: []protocol.DeviceEvidenceArtifactEntry{{Name: deviceShotName, Kind: protocol.ArtifactDeviceScreenshot, Sequence: 1}}}}
	var receipted []string
	accept := func(entry RunArchiveEvidenceArtifact) (string, error) {
		receipted = append(receipted, entry.Name)
		return storage.EvidenceReceiptAccepted, nil
	}
	var manifest RunArchiveManifest
	if err := mergeRemoteDeviceArtifacts(working, &manifest, []remoteArchiveBundle{first, second}, accept, &archiveOutputBudget{root: working, remaining: 4 << 20}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(working, deviceShotName)); !os.IsNotExist(err) {
		t.Fatalf("an unlisted file was copied: %v", err)
	}
	for _, name := range receipted {
		if name == deviceShotName {
			t.Fatal("an unlisted file was receipted")
		}
	}
	if len(manifest.DeviceArtifacts) != 0 || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedSessionLimit] != 1 || !manifest.DeviceEvidenceIncomplete || manifest.DeviceEvidenceSessionCount != protocol.MaxDeviceEvidenceSessionsPerRun {
		t.Fatalf("manifest %d files, %v, %d sessions", len(manifest.DeviceArtifacts), manifest.DeviceEvidenceOmitted, manifest.DeviceEvidenceSessionCount)
	}
}

// countingArchiveClient records which artifacts were asked for.
type countingArchiveClient struct {
	partialArchiveClient
	asked []string
}

func (c *countingArchiveClient) StreamArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, limit int64) (int64, error) {
	c.asked = append(c.asked, request.Name)
	return c.partialArchiveClient.StreamArchiveArtifact(ctx, request, destination, limit)
}

// Each generator's sessions take the merged archive's session slots as its
// sidecar is read; the files of a session that got none are never fetched
// (counted session_limit, never receipted), and the merge does not list
// it. A replaced source that is dropped gives its slots back.
func TestDeviceFilesOfUnlistedSessionsAreNotFetched(t *testing.T) {
	slots := newRemoteDeviceSessionSlots()
	if got := slots.claim(protocol.MaxDeviceEvidenceSessionsPerRun - 1); got != protocol.MaxDeviceEvidenceSessionsPerRun-1 {
		t.Fatalf("claimed %d slots", got)
	}
	dropped := slots.share()
	if got := dropped.claim(5); got != 1 {
		t.Fatalf("a share claimed %d of the last slot", got)
	}
	dropped.refund()
	other := strings.Repeat("e", 32)
	otherShot := "device_screenshot_" + other + "_00001.png"
	sidecarEntry := RunArchiveEvidenceArtifact{Name: protocol.DeviceEvidenceSessionsFile, Kind: storage.EvidenceKindDeviceSessions, Fidelity: "native", SourceGeneration: "device_sessions", Sequence: 1, SHA256: strings.Repeat("d", 64), Bytes: 512, SourceIdentity: "source-a"}
	sessions := &remoteDeviceSessions{entry: sidecarEntry, sessions: []protocol.DeviceEvidenceSession{
		{Recording: deviceRecording, Artifacts: []protocol.DeviceEvidenceArtifactEntry{{Name: deviceShotName, Kind: protocol.ArtifactDeviceScreenshot, Sequence: 1}}},
		{Recording: other, Artifacts: []protocol.DeviceEvidenceArtifactEntry{{Name: otherShot, Kind: protocol.ArtifactDeviceScreenshot, Sequence: 1}}},
	}}
	unlisted := unlistedDeviceSessions(sessions, slots)
	if len(unlisted) != 1 || !unlisted[other] {
		t.Fatalf("unlisted %v", unlisted)
	}
	client := &countingArchiveClient{partialArchiveClient: partialArchiveClient{content: map[string][]byte{deviceShotName: deviceShotBytes, otherShot: deviceShotBytes}}}
	budget := newRemoteDeviceBudget()
	declared := []RunArchiveEvidenceArtifact{deviceEntry(deviceShotName, protocol.ArtifactDeviceScreenshot, deviceShotBytes, 1), deviceEntry(otherShot, protocol.ArtifactDeviceScreenshot, deviceShotBytes, 2)}
	staged, omitted, reasons := fetchRemoteDeviceArtifacts(context.Background(), &optionalEvidenceSource{client: client}, "run", "source-a", t.TempDir(), declared, unlisted, budget, &remoteArchiveTransferBudget{remaining: 1 << 20})
	if len(client.asked) != 1 || client.asked[0] != deviceShotName {
		t.Fatalf("asked the generator for %v", client.asked)
	}
	if len(staged) != 1 || omitted[protocol.DeviceEvidenceOmittedSessionLimit] != 1 || reasons[otherShot] != protocol.DeviceEvidenceOmittedSessionLimit || budget.artifacts != protocol.MaxDeviceArtifactsPerRun-1 {
		t.Fatalf("staged %d, omitted %v, reasons %v, %d artifacts left", len(staged), omitted, reasons, budget.artifacts)
	}
	bundle := remoteArchiveBundle{target: "a", deviceSource: "source-a", deviceSessions: sessions, deviceUnlisted: unlisted, deviceArtifacts: staged, deviceOmitted: omitted, deviceOmittedNames: reasons}
	var receipted []string
	accept := func(entry RunArchiveEvidenceArtifact) (string, error) {
		receipted = append(receipted, entry.Name)
		return storage.EvidenceReceiptAccepted, nil
	}
	working := t.TempDir()
	var manifest RunArchiveManifest
	if err := mergeRemoteDeviceArtifacts(working, &manifest, []remoteArchiveBundle{bundle}, accept, &archiveOutputBudget{root: working, remaining: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if len(manifest.DeviceArtifacts) != 1 || manifest.DeviceArtifacts[0].Name != deviceShotName || manifest.DeviceEvidenceSessionCount != 1 || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedSessionLimit] != 1 || !manifest.DeviceEvidenceIncomplete {
		t.Fatalf("merged %d files, %d sessions, omitted %v", len(manifest.DeviceArtifacts), manifest.DeviceEvidenceSessionCount, manifest.DeviceEvidenceOmitted)
	}
	for _, name := range receipted {
		if name == otherShot {
			t.Fatal("an unlisted session's file was receipted")
		}
	}
	listed, err := readDeviceEvidenceSidecar(working, manifest.DeviceEvidenceFile)
	if err != nil || len(listed) != 1 || listed[0].Recording != deviceRecording {
		t.Fatalf("listed %+v (%v)", listed, err)
	}
}

// With no archive to keep device evidence the refusal is no_archive, a
// run-wide one: the virtual user stops recording instead of pulling video
// that is dropped.
func TestDeviceArtifactWithoutArchiveIsNoArchive(t *testing.T) {
	artifact := protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceScreenshot, Recording: deviceRecording, Sequence: 1}
	var writer *runArchiveWriter
	for name, err := range map[string]error{
		"nil writer":     writer.RecordDeviceArtifact(artifact),
		"no device sink": combinedResultSink{resultOnlySink{}}.RecordDeviceArtifact(artifact),
	} {
		var omitted *protocol.DeviceEvidenceOmissionError
		if !errors.As(err, &omitted) || omitted.Reason != protocol.DeviceEvidenceOmittedNoArchive || !protocol.DeviceEvidenceRunFull(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A starting controller reclaims the device evidence scratch a controller
// that stopped mid-session left, and keeps a live session's.
func TestControllerReclaimsStaleDeviceEvidenceScratch(t *testing.T) {
	root := t.TempDir()
	stale, fresh := filepath.Join(root, "apexload-device-evidence-1"), filepath.Join(root, "apexload-device-evidence-2")
	for _, dir := range []string{stale, fresh} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * protocol.DeviceEvidenceScratchStaleAfter)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if reclaimed := reclaimStaleDeviceEvidenceScratchIn(root); reclaimed != 1 {
		t.Fatalf("reclaimed %d", reclaimed)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("the stale scratch directory was kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("a live session's scratch directory was removed")
	}
}

// The verified-file memo has room for every device file one run can hold,
// and forgets the least recently used first.
func TestDeviceArtifactVerifiedMemoHoldsARunsFiles(t *testing.T) {
	if maxDeviceArtifactVerified < protocol.MaxDeviceArtifactsPerRun {
		t.Fatalf("the memo holds %d files, a run up to %d", maxDeviceArtifactVerified, protocol.MaxDeviceArtifactsPerRun)
	}
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	memo := newDeviceArtifactVerifiedCache()
	key := func(i int) string { return fmt.Sprintf("file-%d", i) }
	for i := range maxDeviceArtifactVerified {
		memo.add(key(i), info)
	}
	// Using the first keeps it; the second is now the oldest.
	if !memo.has(key(0), info) {
		t.Fatal("a full run's first file was forgotten")
	}
	memo.add(key(maxDeviceArtifactVerified), info)
	if !memo.has(key(0), info) || memo.has(key(1), info) || !memo.has(key(maxDeviceArtifactVerified), info) || memo.order.Len() != maxDeviceArtifactVerified {
		t.Fatalf("after one more file: %d remembered", memo.order.Len())
	}
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	replaced, err := os.Stat(other)
	if err != nil {
		t.Fatal(err)
	}
	if memo.has(key(0), replaced) {
		t.Fatal("another file under a remembered key passed as verified")
	}
}

// withDeviceSessions declares, in a fixture generator's manifest, a
// sessions sidecar listing count sessions (recordings numbered from first).
func withDeviceSessions(t *testing.T, client *archiveStreamingFakeClient, first, count int) {
	t.Helper()
	sessions := make([]protocol.DeviceEvidenceSession, count)
	for i := range sessions {
		sessions[i] = protocol.DeviceEvidenceSession{Recording: fmt.Sprintf("%032x", first+i), Group: "Mobile"}
	}
	var content bytes.Buffer
	if err := protocol.WriteDeviceEvidenceSessions(&content, sessions); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), protocol.DeviceEvidenceSessionsFile)
	if err := os.WriteFile(path, content.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content.Bytes())
	client.mu.Lock()
	client.artifacts[protocol.DeviceEvidenceSessionsFile] = path
	manifestPath := client.artifacts["manifest.json"]
	client.mu.Unlock()
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["device_evidence_session_count"] = count
	manifest["device_evidence_artifact"] = RunArchiveEvidenceArtifact{Name: protocol.DeviceEvidenceSessionsFile, Kind: remoteDeviceSessionsKind, Fidelity: "native", SourceGeneration: "device_sessions", Sequence: 1, Bytes: int64(content.Len()), SHA256: hex.EncodeToString(sum[:])}
	if data, err = json.Marshal(manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// slowSessionsClient serves its sessions sidecar only after a delay.
type slowSessionsClient struct {
	*archiveStreamingFakeClient
	delay time.Duration
}

func (c *slowSessionsClient) StreamArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, maxBytes int64) (int64, error) {
	if request.Name == protocol.DeviceEvidenceSessionsFile {
		select {
		case <-time.After(c.delay):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return c.archiveStreamingFakeClient.StreamArchiveArtifact(ctx, request, destination, maxBytes)
}

// Required generators take the merged archive's session slots in target
// order, not in the order their sidecars arrive, so every attempt lists
// the same sessions: the first generator keeps all its sessions although
// its sidecar is read last.
func TestRequiredGeneratorsClaimSessionSlotsInTargetOrder(t *testing.T) {
	const id = "device-session-slot-order"
	runner, test, _, backend := replacedSourceRun(t, id, coverageArchiveClient(t, id), false)
	first := test.remoteClientsByTarget["gen-1"].(*archiveStreamingFakeClient)
	last := test.remoteClientsByTarget["gen-3"].(*archiveStreamingFakeClient)
	withDeviceSessions(t, first, 0, 600)
	withDeviceSessions(t, last, 600, 600)
	test.remoteClientsByTarget["gen-1"] = &slowSessionsClient{archiveStreamingFakeClient: first, delay: 300 * time.Millisecond}
	bundles, _, err := backend.fetchRemoteArchiveBundlesWithCoverage(context.Background(), runner, test, true)
	defer cleanupRemoteArchiveBundles(bundles)
	if err != nil {
		t.Fatal(err)
	}
	unlisted := map[string]int{}
	for _, bundle := range bundles {
		if bundle.deviceSessions != nil {
			unlisted[bundle.target] = len(bundle.deviceUnlisted)
		}
	}
	if len(unlisted) != 2 || unlisted["gen-1"] != 0 || unlisted["gen-3"] != 1200-protocol.MaxDeviceEvidenceSessionsPerRun {
		t.Fatalf("unlisted sessions per generator %v", unlisted)
	}
}

// A replaced source dropped after it took session slots (its cache save
// failed) gives them back through the collection itself.
func TestDroppedReplacedSourceReturnsItsSessionSlots(t *testing.T) {
	var (
		mu       sync.Mutex
		attempts []*remoteDeviceSessionSlots
	)
	previous := remoteDeviceSessionSlotsTestHook
	remoteDeviceSessionSlotsTestHook = func(slots *remoteDeviceSessionSlots) {
		mu.Lock()
		attempts = append(attempts, slots)
		mu.Unlock()
	}
	t.Cleanup(func() { remoteDeviceSessionSlotsTestHook = previous })
	lastFree := func(t *testing.T) int {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(attempts) == 0 {
			t.Fatal("no collection attempt ran")
		}
		slots := attempts[len(attempts)-1]
		slots.mu.Lock()
		defer slots.mu.Unlock()
		return slots.free
	}
	setup := func(t *testing.T) (*TestRunner, *ManagedTest, *distributedExecutionBackend, func() map[string]int64) {
		tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
		for index, target := range []string{"gen-1", "gen-2", "gen-spare"} {
			withDeviceSessions(t, run.remoteClientsByTarget[target].(*archiveStreamingFakeClient), index*10, 10)
		}
		run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": run.remoteClientsByTarget["gen-2"]}
		delete(run.remoteClientsByTarget, "gen-2")
		run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated}
		run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-spare", VUsers: 1}}
		sizes := func() map[string]int64 {
			intent, err := store.GetRunArchiveCollection(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]int64{}
			for target, source := range intent.CachedSources {
				out[target] = source.Bytes
			}
			return out
		}
		return tr, run, backend, sizes
	}
	var perSource int64
	t.Run("room for every source", func(t *testing.T) {
		tr, run, backend, sizes := setup(t)
		if record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true); err != nil || record == nil {
			t.Fatalf("control stage: %v", err)
		}
		cached := sizes()
		if len(cached) != 3 {
			t.Fatalf("cached sources = %v, want all three", cached)
		}
		for _, size := range cached {
			perSource = max(perSource, size)
		}
		if free := lastFree(t); free != protocol.MaxDeviceEvidenceSessionsPerRun-30 {
			t.Fatalf("%d session slots left after three collected sources", free)
		}
	})
	if perSource == 0 {
		t.Fatal("no per-source size measured")
	}
	t.Run("the replaced source is dropped", func(t *testing.T) {
		tr, run, backend, _ := setup(t)
		t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_CACHE_MAX_BYTES", strconv.FormatInt(2*perSource+perSource/2, 10))
		record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
		if err != nil || record == nil {
			t.Fatalf("stage: %v", err)
		}
		manifest, err := loadRunArchiveManifest(record.ManifestPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, source := range manifest.SourceCoverage.Sources {
			if source.Collected != (source.Target != "gen-2") {
				t.Fatalf("coverage: %+v", manifest.SourceCoverage)
			}
		}
		if free := lastFree(t); free != protocol.MaxDeviceEvidenceSessionsPerRun-20 {
			t.Fatalf("%d session slots left; the dropped source kept its slots", free)
		}
		if manifest.DeviceEvidenceSessionCount != 20 {
			t.Fatalf("the archive lists %d sessions, want the two collected sources' 20", manifest.DeviceEvidenceSessionCount)
		}
	})
}
