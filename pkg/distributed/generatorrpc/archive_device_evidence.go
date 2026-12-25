package generatorrpc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Device evidence in a generator run archive (MP4.1). A device session's
// screen recording segments and screenshots move from the observer's
// scratch files into the run archive as optional evidence, like native
// HARs: the controller fetches them with the run's other artifacts, records
// a durable receipt and acknowledges them, and only then does the generator
// delete its copy. An artifact that cannot be kept is counted under an
// omission reason in the manifest's device ledger and never fails the run.

// archiveDeviceArtifactFidelity marks an artifact recorded on the device.
const archiveDeviceArtifactFidelity = "native"

// deviceArtifactSourceGeneration is an artifact's receipt identity: its
// archive name without the extension, unique per artifact.
func deviceArtifactSourceGeneration(name string) string {
	if cut := strings.LastIndexByte(name, '.'); cut > 0 {
		return name[:cut]
	}
	return name
}

// syncDeviceLedgerLocked copies the device ledger into the manifest; w.mu
// is held.
func (w *archiveRecorder) syncDeviceLedgerLocked() {
	ledger := &w.deviceLedger
	w.manifest.DeviceEvidenceSessionCount = len(ledger.Sessions)
	w.manifest.DeviceEvidenceIncomplete = ledger.Incomplete || ledger.SessionsDropped > 0
	w.manifest.DeviceEvidenceOmitted = ledger.Omitted
	w.manifest.DevicePixelsKeptAfterSecret = ledger.PixelsKeptAfterSecret
}

// archiveDeviceSessionsKind is the device sessions sidecar's evidence kind.
const archiveDeviceSessionsKind = "device_sessions"

// finalizeDeviceEvidenceLocked writes the device sessions sidecar from the
// ledger and declares it for transfer; w.mu is held. A sidecar that cannot
// be written leaves the sessions out (the artifacts stay, counted as
// incomplete) and never fails the run.
func (w *archiveRecorder) finalizeDeviceEvidenceLocked() error {
	sessions := w.deviceLedger.Sessions
	if len(sessions) == 0 || w.runRoot == nil {
		return nil
	}
	name := protocol.DeviceEvidenceSessionsFile
	drop := func() error {
		_ = w.runRoot.Remove(name)
		w.manifest.DeviceEvidenceArtifact = nil
		w.manifest.DeviceEvidenceIncomplete = true
		return nil
	}
	file, err := replaceGeneratorArchiveFile(w.runRoot, name, 0o644)
	if err != nil {
		return drop()
	}
	digest := sha256.New()
	counter := &countingWriter{}
	writeErr := protocol.WriteDeviceEvidenceSessions(io.MultiWriter(&generatorArchiveQuotaWriter{file: file, budget: w.byteBudget}, digest, counter), sessions)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil || counter.n > protocol.MaxDeviceEvidenceSessionsFileBytes {
		return drop()
	}
	w.manifest.DeviceEvidenceArtifact = &archiveEvidenceArtifact{Name: name, Kind: archiveDeviceSessionsKind, Fidelity: archiveDeviceArtifactFidelity, SourceGeneration: deviceArtifactSourceGeneration(name), Sequence: 1, SHA256: hex.EncodeToString(digest.Sum(nil)), Bytes: counter.n}
	return nil
}

// countingWriter counts the bytes written through it.
type countingWriter struct{ n int64 }

func (c *countingWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

func (w *archiveRecorder) omitDeviceArtifactLocked(artifact protocol.DeviceArtifact, reason string) error {
	w.deviceLedger.Omit(artifact, reason)
	w.syncDeviceLedgerLocked()
	return &protocol.DeviceEvidenceOmissionError{Reason: reason}
}

// RecordDeviceArtifact copies a device artifact's scratch file into the run
// archive (engine.DeviceArtifactSink); the engine removes the scratch file
// afterwards. The copy runs outside w.mu; harMu keeps Finalize and Discard
// from closing the run meanwhile.
func (w *archiveRecorder) RecordDeviceArtifact(artifact protocol.DeviceArtifact) error {
	return w.recordDeviceFile(artifact, func(runRoot *os.Root, budget *generatorArchiveByteBudget, name string) (string, int64, string, error) {
		return copyDeviceArtifactIntoArchive(runRoot, budget, artifact, name)
	})
}

// RecordDeviceLogArtifact writes a device session's scrubbed log into the
// run archive (engine.DeviceLogArtifactSink) as a device artifact
// (device_log_<recording>_<seq>.txt), which the controller fetches,
// receipts and acknowledges like the session's video and screenshots.
func (w *archiveRecorder) RecordDeviceLogArtifact(log engine.ScrubbedDeviceLog) error {
	if len(log.Text) == 0 {
		// An empty log is no file (the device files' integrity needs bytes).
		return nil
	}
	artifact := log.Artifact()
	return w.recordDeviceFile(artifact, func(runRoot *os.Root, budget *generatorArchiveByteBudget, name string) (string, int64, string, error) {
		return writeDeviceArtifactIntoArchive(runRoot, budget, bytes.NewReader(log.Text), artifact.Bytes, name)
	})
}

// recordDeviceFile lists a device artifact the archive can keep, written
// into it by write (outside w.mu), or counts why it cannot.
func (w *archiveRecorder) recordDeviceFile(artifact protocol.DeviceArtifact, write func(*os.Root, *generatorArchiveByteBudget, string) (string, int64, string, error)) error {
	if w == nil {
		return &protocol.DeviceEvidenceOmissionError{Reason: protocol.DeviceEvidenceOmittedNoArchive}
	}
	w.harMu.Lock()
	defer w.harMu.Unlock()
	w.mu.Lock()
	if w.closed || w.runRoot == nil {
		w.mu.Unlock()
		return fmt.Errorf("generator archive recorder is closed")
	}
	if artifact.OmittedReason != "" {
		defer w.mu.Unlock()
		w.deviceLedger.Omit(artifact, artifact.OmittedReason)
		w.syncDeviceLedgerLocked()
		return nil
	}
	name, err := protocol.DeviceArtifactName(artifact.Kind, artifact.Recording, artifact.Sequence)
	if err != nil {
		defer w.mu.Unlock()
		return w.omitDeviceArtifactLocked(artifact, protocol.DeviceEvidenceOmittedInvalid)
	}
	switch {
	case !w.deviceLedger.CanList(artifact.Recording):
		// No session could list it: it is not kept unlisted. harMu keeps
		// the ledger's sessions from growing until this one is kept.
		defer w.mu.Unlock()
		return w.omitDeviceArtifactLocked(artifact, protocol.DeviceEvidenceOmittedSessionLimit)
	case len(w.manifest.DeviceArtifacts) >= protocol.MaxDeviceArtifactsPerRun:
		defer w.mu.Unlock()
		return w.omitDeviceArtifactLocked(artifact, protocol.DeviceEvidenceOmittedArtifactLimit)
	case artifact.Bytes > protocol.MaxDeviceArtifactBytes(artifact.Kind):
		defer w.mu.Unlock()
		return w.omitDeviceArtifactLocked(artifact, protocol.DeviceEvidenceOmittedTooLarge)
	case artifact.Bytes > protocol.MaxDeviceEvidenceRunBytes-w.deviceBytes:
		defer w.mu.Unlock()
		return w.omitDeviceArtifactLocked(artifact, protocol.DeviceEvidenceOmittedRunBytes)
	}
	for _, existing := range w.manifest.DeviceArtifacts {
		if existing.Name == name {
			defer w.mu.Unlock()
			return w.omitDeviceArtifactLocked(artifact, protocol.DeviceEvidenceOmittedDuplicate)
		}
	}
	runRoot, budget := w.runRoot, w.byteBudget
	w.mu.Unlock()

	sum, size, reason, err := write(runRoot, budget, name)
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil {
		return errors.Join(w.omitDeviceArtifactLocked(artifact, reason), err)
	}
	w.deviceBytes += size
	w.manifest.DeviceArtifacts = append(w.manifest.DeviceArtifacts, archiveEvidenceArtifact{Name: name, Kind: artifact.Kind, Fidelity: archiveDeviceArtifactFidelity, SourceGeneration: deviceArtifactSourceGeneration(name), Sequence: int64(len(w.manifest.DeviceArtifacts) + 1), SHA256: sum, Bytes: size})
	w.deviceLedger.Keep(artifact, name, size)
	w.syncDeviceLedgerLocked()
	return nil
}

// copyDeviceArtifactIntoArchive copies the scratch file within the
// optional-evidence allowance and returns its digest and size, or the
// omission reason.
func copyDeviceArtifactIntoArchive(runRoot *os.Root, budget *generatorArchiveByteBudget, artifact protocol.DeviceArtifact, name string) (string, int64, string, error) {
	source, err := os.Open(artifact.Path)
	if err != nil {
		return "", 0, protocol.DeviceEvidenceOmittedTransfer, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", 0, protocol.DeviceEvidenceOmittedInvalid, errors.Join(err, errors.New("device artifact is not a regular file"))
	}
	length := info.Size()
	if length != artifact.Bytes {
		return "", 0, protocol.DeviceEvidenceOmittedInvalid, errors.New("device artifact changed size")
	}
	return writeDeviceArtifactIntoArchive(runRoot, budget, source, length, name)
}

// deviceEvidenceFileMode and deviceEvidenceDirMode are the modes of a
// device file (screen video, screenshot, log) and of the run directory that
// holds one.
const (
	deviceEvidenceFileMode = 0o600
	deviceEvidenceDirMode  = 0o700
)

// writeDeviceArtifactIntoArchive writes length bytes from source as the
// archive's file name within the optional-evidence allowance and returns
// its digest and size, or the omission reason.
func writeDeviceArtifactIntoArchive(runRoot *os.Root, budget *generatorArchiveByteBudget, source io.Reader, length int64, name string) (string, int64, string, error) {
	if !budget.admitOptional(length) {
		return "", 0, protocol.DeviceEvidenceOmittedArchiveQuota, errors.New("archive has no room for optional evidence")
	}
	// The run's directory holds pixels from here on: this account's only.
	if err := runRoot.Chmod(".", deviceEvidenceDirMode); err != nil {
		// A volume that refuses the change keeps the directory as it was.
		slog.Warn("could not restrict a device evidence directory's permissions", "error", err)
	}
	file, err := replaceGeneratorArchiveFile(runRoot, name, deviceEvidenceFileMode)
	if err != nil {
		budget.releaseOptional(length)
		return "", 0, protocol.DeviceEvidenceOmittedTransfer, err
	}
	digest := sha256.New()
	copied, copyErr := io.Copy(io.MultiWriter(&generatorArchiveQuotaWriter{file: file, budget: budget}, digest), io.LimitReader(source, length+1))
	if copyErr == nil && copied != length {
		copyErr = io.ErrUnexpectedEOF
	}
	if copyErr == nil {
		copyErr = file.Sync()
	}
	if err := errors.Join(copyErr, file.Close()); err != nil {
		reason := protocol.DeviceEvidenceOmittedTransfer
		if strings.Contains(err.Error(), "exceeds byte limit") || strings.Contains(err.Error(), "free space") {
			reason = protocol.DeviceEvidenceOmittedArchiveQuota
		}
		_ = runRoot.Remove(name)
		budget.releaseOptional(length)
		return "", 0, reason, err
	}
	return hex.EncodeToString(digest.Sum(nil)), length, "", nil
}

// validDeviceArtifactEntry reports a manifest entry of a device artifact.
func validDeviceArtifactEntry(name, kind string) bool {
	parsedKind, _, _, ok := protocol.ParseDeviceArtifactName(name)
	return ok && parsedKind == kind && (kind == storage.EvidenceKindDeviceVideo || kind == storage.EvidenceKindDeviceScreenshot || kind == storage.EvidenceKindDeviceLog)
}
