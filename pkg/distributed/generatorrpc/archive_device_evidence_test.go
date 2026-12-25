package generatorrpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

func scratchDeviceArtifact(t *testing.T, kind, recording string, sequence int, content []byte) protocol.DeviceArtifact {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scratch")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return protocol.DeviceArtifact{Kind: kind, Path: path, Recording: recording, Sequence: sequence, Bytes: int64(len(content)), Group: "Mobile", VUserID: 3,
		Session: map[string]any{"provider": "generic", "pixels_opt_in": true, "pixels_kept_despite": protocol.DevicePixelsWithheldSecret}}
}

// Device artifacts move into the run archive as optional evidence, are
// served, listed per session and deleted by acknowledgement.
func TestArchiveRecorderKeepsDeviceEvidenceAndAcknowledgementDeletesIt(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	service := NewService("device-generator", 10)
	writer, err := newArchiveRecorder("device-generator", "device-run", "device")
	if err != nil {
		t.Fatal(err)
	}
	recording := strings.Repeat("d", 32)
	video := append([]byte("\x00\x00\x00\x18ftypmp42"), bytes.Repeat([]byte{7}, 4096)...)
	segment := scratchDeviceArtifact(t, protocol.ArtifactDeviceVideo, recording, 1, video)
	segment.Index = []protocol.DeviceVideoIndexEntry{{Step: 1, Action: "Open", OffsetMs: 0}, {Step: 2, Action: "Search", OffsetMs: 900, Failed: true}}
	if err := writer.RecordDeviceArtifact(segment); err != nil {
		t.Fatal(err)
	}
	// A repeated sequence, an oversized screenshot and a missing file are
	// counted, never kept.
	if err := writer.RecordDeviceArtifact(scratchDeviceArtifact(t, protocol.ArtifactDeviceVideo, recording, 1, video)); err == nil {
		t.Fatal("a repeated artifact was kept")
	}
	huge := scratchDeviceArtifact(t, protocol.ArtifactDeviceScreenshot, recording, 1, []byte("x"))
	huge.Bytes = protocol.MaxDeviceScreenshotBytes + 1
	if err := writer.RecordDeviceArtifact(huge); err == nil {
		t.Fatal("an oversized screenshot was kept")
	}
	if err := writer.RecordDeviceArtifact(protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceScreenshot, Path: filepath.Join(t.TempDir(), "missing"), Recording: recording, Sequence: 2, Bytes: 4}); err == nil {
		t.Fatal("a missing scratch file was kept")
	}
	// An omission the protocol made is counted without a file.
	if err := writer.RecordDeviceArtifact(protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceVideo, Recording: recording, OmittedReason: protocol.DeviceEvidenceOmittedSecretWithheld}); err != nil {
		t.Fatal(err)
	}
	if err := service.finalizeArchiveWriter(writer, "COMPLETE", time.Now().UTC(), ""); err != nil {
		t.Fatal(err)
	}
	manifest := writer.manifest
	name, _ := protocol.DeviceArtifactName(protocol.ArtifactDeviceVideo, recording, 1)
	sum := sha256.Sum256(video)
	if len(manifest.DeviceArtifacts) != 1 || manifest.DeviceArtifacts[0].Name != name || manifest.DeviceArtifacts[0].SHA256 != hex.EncodeToString(sum[:]) || manifest.DeviceArtifacts[0].Kind != protocol.ArtifactDeviceVideo {
		t.Fatalf("device artifacts %+v", manifest.DeviceArtifacts)
	}
	if !manifest.DeviceEvidenceIncomplete || !manifest.DevicePixelsKeptAfterSecret || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedSecretWithheld] != 1 || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedDuplicate] != 1 || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedTooLarge] != 1 {
		t.Fatalf("device omissions %+v", manifest.DeviceEvidenceOmitted)
	}
	// The sessions travel in a sidecar the manifest declares; the manifest
	// keeps their count.
	sidecar := manifest.DeviceEvidenceArtifact
	if manifest.DeviceEvidenceSessionCount != 1 || sidecar == nil || sidecar.Name != protocol.DeviceEvidenceSessionsFile || sidecar.Bytes <= 0 || len(sidecar.SHA256) != 64 {
		t.Fatalf("sessions %d, sidecar %+v", manifest.DeviceEvidenceSessionCount, sidecar)
	}
	if encoded, _ := json.Marshal(manifest); strings.Contains(string(encoded), "Search") {
		t.Fatal("the step index is still in the manifest")
	}
	var sidecarBytes bytes.Buffer
	sidecarClient := harTestClient(t, service)
	sidecarCtx, sidecarCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer sidecarCancel()
	if _, err := sidecarClient.StreamArchiveArtifact(sidecarCtx, ArchiveArtifactRequest{TestID: "device-run", Name: sidecar.Name}, &sidecarBytes, 1<<20); err != nil || int64(sidecarBytes.Len()) != sidecar.Bytes {
		t.Fatalf("sidecar served %d bytes: %v", sidecarBytes.Len(), err)
	}
	if digest := sha256.Sum256(sidecarBytes.Bytes()); hex.EncodeToString(digest[:]) != sidecar.SHA256 {
		t.Fatal("the sidecar differs from its descriptor")
	}
	sessions, err := protocol.ReadDeviceEvidenceSessions(&sidecarBytes)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sidecar sessions %+v: %v", sessions, err)
	}
	session := sessions[0]
	if session.Recording != recording || session.Group != "Mobile" || session.VUserID != 3 || len(session.Artifacts) != 1 || len(session.Artifacts[0].Index) != 2 || !session.Artifacts[0].Index[1].Failed || session.Omitted[protocol.ArtifactDeviceScreenshot][protocol.DeviceEvidenceOmittedTooLarge] != 1 {
		t.Fatalf("session %+v", session)
	}
	if !strings.Contains(strings.Join(writer.ArtifactNames(), ","), name) {
		t.Fatal("the segment is not a served artifact")
	}
	client := harTestClient(t, service)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var served bytes.Buffer
	if _, err := client.StreamArchiveArtifact(ctx, ArchiveArtifactRequest{TestID: "device-run", Name: name}, &served, 1<<20); err != nil || !bytes.Equal(served.Bytes(), video) {
		t.Fatalf("served %d bytes: %v", served.Len(), err)
	}
	result, err := client.AcknowledgeEvidence(ctx, EvidenceAcknowledgement{TestID: "device-run", Artifacts: []AcknowledgedEvidence{{Name: name, SHA256: hex.EncodeToString(sum[:])}}})
	if err != nil || len(result.Deleted) != 1 {
		t.Fatalf("acknowledgement: %+v %v", result, err)
	}
	served.Reset()
	if _, err := client.StreamArchiveArtifact(ctx, ArchiveArtifactRequest{TestID: "device-run", Name: name}, &served, 1<<20); err == nil {
		t.Fatal("an acknowledged segment is still served")
	}
	// The sessions sidecar is acknowledged like the pixels, so the
	// generator deletes it too.
	result, err = client.AcknowledgeEvidence(ctx, EvidenceAcknowledgement{TestID: "device-run", Artifacts: []AcknowledgedEvidence{{Name: sidecar.Name, SHA256: sidecar.SHA256}}})
	if err != nil || len(result.Deleted) != 1 || result.Deleted[0] != sidecar.Name {
		t.Fatalf("sidecar acknowledgement: %+v %v", result, err)
	}
	served.Reset()
	if _, err := client.StreamArchiveArtifact(ctx, ArchiveArtifactRequest{TestID: "device-run", Name: sidecar.Name}, &served, 1<<20); err == nil {
		t.Fatal("an acknowledged sidecar is still served")
	}
}

// The run's device evidence stops at 1 GiB; further artifacts are counted.
func TestArchiveRecorderDeviceRunByteLimit(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	writer, err := newArchiveRecorder("device-limit", "device-limit-run", "device")
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Discard()
	writer.deviceBytes = protocol.MaxDeviceEvidenceRunBytes - 2
	artifact := scratchDeviceArtifact(t, protocol.ArtifactDeviceScreenshot, strings.Repeat("e", 32), 1, []byte("\x89PNG"))
	if err := writer.RecordDeviceArtifact(artifact); err == nil {
		t.Fatal("an artifact past the run limit was kept")
	}
	if writer.manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedRunBytes] != 1 || len(writer.manifest.DeviceArtifacts) != 0 {
		t.Fatalf("manifest %+v", writer.manifest.DeviceEvidenceOmitted)
	}
}

// Past the run's session limit no session lists an artifact, so it is
// refused (counted session_limit) instead of copied unlisted; a session
// already listed still keeps its files.
func TestArchiveRecorderRefusesDeviceFilesPastSessionLimit(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	writer, err := newArchiveRecorder("device-sessions", "device-sessions-run", "device")
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Discard()
	first := fmt.Sprintf("%032x", 0)
	for i := range protocol.MaxDeviceEvidenceSessionsPerRun {
		if err := writer.RecordDeviceArtifact(protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceScreenshot, Recording: fmt.Sprintf("%032x", i), OmittedReason: protocol.DeviceEvidenceOmittedSecretWithheld}); err != nil {
			t.Fatal(err)
		}
	}
	shot := []byte("\x89PNG\r\n\x1a\nsynthetic")
	extra := scratchDeviceArtifact(t, protocol.ArtifactDeviceScreenshot, strings.Repeat("f", 32), 1, shot)
	err = writer.RecordDeviceArtifact(extra)
	var omitted *protocol.DeviceEvidenceOmissionError
	if !errors.As(err, &omitted) || omitted.Reason != protocol.DeviceEvidenceOmittedSessionLimit || omitted.RunWide() {
		t.Fatalf("an artifact past the session limit: %v", err)
	}
	// Not run-wide (a listed session's files are still kept), but the
	// virtual user whose session it was records nothing more.
	if stopAll, _ := protocol.DeviceEvidenceRefusal(err, extra.Kind); !stopAll {
		t.Fatal("a session_limit refusal left the virtual user recording")
	}
	name, _ := protocol.DeviceArtifactName(extra.Kind, extra.Recording, extra.Sequence)
	if _, err := writer.runRoot.Stat(name); !os.IsNotExist(err) {
		t.Fatalf("an unlisted artifact was copied: %v", err)
	}
	if err := writer.RecordDeviceArtifact(scratchDeviceArtifact(t, protocol.ArtifactDeviceScreenshot, first, 1, shot)); err != nil {
		t.Fatalf("a listed session's artifact was refused: %v", err)
	}
	if len(writer.manifest.DeviceArtifacts) != 1 || writer.manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedSessionLimit] != 1 || !writer.manifest.DeviceEvidenceIncomplete {
		t.Fatalf("manifest %+v %v", writer.manifest.DeviceArtifacts, writer.manifest.DeviceEvidenceOmitted)
	}
}

// With no archive to keep device evidence the refusal is no_archive, a
// run-wide one: the virtual user stops recording.
func TestDeviceArtifactWithoutArchiveIsNoArchive(t *testing.T) {
	artifact := protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceScreenshot, Recording: strings.Repeat("a", 32), Sequence: 1}
	var recorder *archiveRecorder
	for name, err := range map[string]error{
		"nil recorder":   recorder.RecordDeviceArtifact(artifact),
		"no device sink": (&combinedSink{}).RecordDeviceArtifact(artifact),
	} {
		var omitted *protocol.DeviceEvidenceOmissionError
		if !errors.As(err, &omitted) || omitted.Reason != protocol.DeviceEvidenceOmittedNoArchive || !protocol.DeviceEvidenceRunFull(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A device log moves into the run archive like a segment: a device
// artifact named device_log_<recording>_<seq>.txt, listed with its
// session and its description, served, and deleted by acknowledgement. A
// repeated one is counted, and a nil recorder or a sink without device
// evidence refuses it as no_archive.
func TestArchiveRecorderKeepsDeviceLogs(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	service := NewService("log-generator", 10)
	writer, err := newArchiveRecorder("log-generator", "log-run", "device")
	if err != nil {
		t.Fatal(err)
	}
	recording := strings.Repeat("e", 32)
	offset, zone := int64(40), 0
	text := []byte("12-20 10:00:00.000 1 1 I T: first\n… 3 lines (90 bytes) left out here: the device log reached its 16 MiB limit, so its start and its end are kept …\n12-20 10:00:01.000 1 1 E T: last\n")
	log := engine.ScrubbedDeviceLog{Kind: protocol.ArtifactDeviceLog, Group: "Mobile", VUserID: 3, Platform: "android", LogType: "logcat", App: "com.example.app",
		Recording: recording, Sequence: 2, Text: text, OmittedLines: 3, OmittedBytes: 90,
		Clock: protocol.DeviceLogClock{OffsetMs: &offset, DeviceUTCOffsetMinutes: &zone, MeasuredAt: time.Now().UTC()}}
	if err := writer.RecordDeviceLogArtifact(log); err != nil {
		t.Fatal(err)
	}
	if err := writer.RecordDeviceLogArtifact(log); err == nil {
		t.Fatal("a repeated log was kept")
	}
	if err := service.finalizeArchiveWriter(writer, "COMPLETE", time.Now().UTC(), ""); err != nil {
		t.Fatal(err)
	}
	name, _ := protocol.DeviceArtifactName(protocol.ArtifactDeviceLog, recording, 2)
	sum := sha256.Sum256(text)
	manifest := writer.manifest
	if len(manifest.DeviceArtifacts) != 1 || manifest.DeviceArtifacts[0].Name != name || manifest.DeviceArtifacts[0].Kind != protocol.ArtifactDeviceLog ||
		manifest.DeviceArtifacts[0].SHA256 != hex.EncodeToString(sum[:]) || manifest.DeviceArtifacts[0].Bytes != int64(len(text)) || manifest.DeviceEvidenceOmitted[protocol.DeviceEvidenceOmittedDuplicate] != 1 {
		t.Fatalf("manifest %+v %v", manifest.DeviceArtifacts, manifest.DeviceEvidenceOmitted)
	}
	client := harTestClient(t, service)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var sidecar bytes.Buffer
	if _, err := client.StreamArchiveArtifact(ctx, ArchiveArtifactRequest{TestID: "log-run", Name: manifest.DeviceEvidenceArtifact.Name}, &sidecar, 1<<20); err != nil {
		t.Fatal(err)
	}
	sessions, err := protocol.ReadDeviceEvidenceSessions(&sidecar)
	if err != nil || len(sessions) != 1 || len(sessions[0].Artifacts) != 1 {
		t.Fatalf("sessions %+v: %v", sessions, err)
	}
	entry := sessions[0].Artifacts[0]
	if entry.Kind != protocol.ArtifactDeviceLog || entry.Log == nil || entry.Log.Lines != 3 || entry.Log.OmittedLines != 3 || entry.Log.OffsetMs == nil || *entry.Log.OffsetMs != 40 || entry.Log.App != "com.example.app" ||
		sessions[0].Omitted[protocol.ArtifactDeviceLog][protocol.DeviceEvidenceOmittedDuplicate] != 1 {
		t.Fatalf("entry %+v, omitted %v", entry, sessions[0].Omitted)
	}
	var served bytes.Buffer
	if _, err := client.StreamArchiveArtifact(ctx, ArchiveArtifactRequest{TestID: "log-run", Name: name}, &served, 1<<20); err != nil || !bytes.Equal(served.Bytes(), text) {
		t.Fatalf("served %q: %v", served.String(), err)
	}
	result, err := client.AcknowledgeEvidence(ctx, EvidenceAcknowledgement{TestID: "log-run", Artifacts: []AcknowledgedEvidence{{Name: name, SHA256: hex.EncodeToString(sum[:])}}})
	if err != nil || len(result.Deleted) != 1 {
		t.Fatalf("acknowledgement: %+v %v", result, err)
	}
	var recorder *archiveRecorder
	for label, err := range map[string]error{
		"nil recorder":   recorder.RecordDeviceLogArtifact(log),
		"no device sink": (&combinedSink{}).RecordDeviceLogArtifact(log),
	} {
		var omitted *protocol.DeviceEvidenceOmissionError
		if !errors.As(err, &omitted) || omitted.Reason != protocol.DeviceEvidenceOmittedNoArchive {
			t.Errorf("%s: %v", label, err)
		}
	}
}

func TestDeviceFilesAreThisAccountsOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	name := "device_screenshot_" + strings.Repeat("c", 32) + "_00001.png"
	if _, _, reason, err := writeDeviceArtifactIntoArchive(root, &generatorArchiveByteBudget{root: dir, maxBytes: 1 << 20}, strings.NewReader("pixels"), 6, name); err != nil {
		t.Fatal(reason, err)
	}
	for path, want := range map[string]os.FileMode{filepath.Join(dir, name): 0o600, dir: 0o700} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s: mode %v, want %o (%v)", filepath.Base(path), info.Mode().Perm(), want, err)
		}
	}
}
