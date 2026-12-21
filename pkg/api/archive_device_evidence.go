package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/internal/archivequota"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Device evidence in run archives (MP4.1). A device session's screen
// recording segments and screenshots are optional evidence that follows the
// native HAR model: a local run copies them into its archive as the virtual
// user finishes; a distributed run fetches each generator's declared
// artifacts, verifies their size and SHA-256, records a durable receipt and
// acknowledges them once the archive is published. An artifact that cannot
// be kept is counted under an omission reason and never fails the run.
//
// Pixels can show personal data, so listing a run's device sessions needs
// view access while downloading an artifact needs editor access, safe
// exports never carry them, and they are served only for
// archive_retention.device_evidence_retention_days after the run.

const (
	// runArchiveDeviceRecordType marks device artifacts among the archive's
	// integrity descriptors.
	runArchiveDeviceRecordType = "device_evidence"
	// runArchiveDeviceSessionsRecordType marks the device sessions sidecar.
	runArchiveDeviceSessionsRecordType = "device_sessions"
	// remoteDeviceSessionsKind is a generator sidecar's declared kind (its
	// receipt kind too).
	remoteDeviceSessionsKind = storage.EvidenceKindDeviceSessions
	// maxRunDeviceSessionsTransferBytes bounds the generators' sessions
	// sidecars staged at once during a collection: each is at most
	// protocol.MaxDeviceEvidenceSessionsFileBytes, read and removed before
	// the next source's is fetched.
	maxRunDeviceSessionsTransferBytes = 2 * protocol.MaxDeviceEvidenceSessionsFileBytes
	deviceEvidenceListVersion         = 1
	// maxDeviceSessionGroupRunes bounds a declared session's group name.
	maxDeviceSessionGroupRunes = 256
)

// validDeclaredDeviceArtifact checks a manifest's device artifact entry.
func validDeclaredDeviceArtifact(a RunArchiveEvidenceArtifact) bool {
	kind, _, _, ok := protocol.ParseDeviceArtifactName(a.Name)
	stem := strings.TrimSuffix(strings.TrimSuffix(a.Name, ".mp4"), ".png")
	return ok && kind == a.Kind && a.Fidelity == "native" && a.SourceGeneration == stem && validDeclaredSHA256(a.SHA256) && a.Bytes >= 0 && a.Bytes <= protocol.MaxDeviceArtifactBytes(kind) && a.Sequence > 0
}

func newRemoteDeviceBudget() *remoteHARBudget {
	return &remoteHARBudget{remaining: protocol.MaxDeviceEvidenceRunBytes, artifacts: protocol.MaxDeviceArtifactsPerRun}
}

// syncDeviceLedgerLocked copies the device ledger into the manifest; w.mu
// is held.
func (w *runArchiveWriter) syncDeviceLedgerLocked() {
	ledger := &w.deviceLedger
	w.manifest.DeviceEvidenceSessionCount = len(ledger.Sessions)
	w.manifest.DeviceEvidenceIncomplete = ledger.Incomplete || ledger.SessionsDropped > 0
	w.manifest.DeviceEvidenceOmitted = ledger.Omitted
	w.manifest.DevicePixelsKeptAfterSecret = ledger.PixelsKeptAfterSecret
}

// writeDeviceEvidenceSessionsLocked writes the device sessions sidecar from
// the ledger at Finalize; w.mu is held. A sidecar the archive has no room
// for leaves the sessions out (marked incomplete) and never fails the run.
func (w *runArchiveWriter) writeDeviceEvidenceSessionsLocked() {
	w.manifest.DeviceEvidenceFile = ""
	if len(w.deviceLedger.Sessions) == 0 {
		return
	}
	if _, err := writeDeviceEvidenceSidecar(w.rootDir, w.deviceLedger.Sessions, w.captureBudget.admitOptional, w.captureBudget.releaseOptional); err != nil {
		w.manifest.DeviceEvidenceIncomplete = true
		return
	}
	w.manifest.DeviceEvidenceFile = protocol.DeviceEvidenceSessionsFile
}

// writeDeviceEvidenceSidecar writes sessions as the archive's device
// sessions sidecar in dir, within admit, and returns its size. A write that
// fails after admit gives the room back through release.
func writeDeviceEvidenceSidecar(dir string, sessions []protocol.DeviceEvidenceSession, admit func(int64) bool, release func(int64)) (int64, error) {
	var encoded bytes.Buffer
	if err := protocol.WriteDeviceEvidenceSessions(&encoded, sessions); err != nil {
		return 0, err
	}
	size := int64(encoded.Len())
	if size > protocol.MaxDeviceEvidenceSessionsFileBytes || !admit(size) {
		return 0, errors.New("device sessions sidecar exceeds the archive's room")
	}
	file, err := createArchiveArtifactExclusive(dir, protocol.DeviceEvidenceSessionsFile, 0o644, false)
	if err != nil {
		release(size)
		return 0, err
	}
	_, err = file.Write(encoded.Bytes())
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		// Join cleans the path, so a ".." left in it would name a parent.
		if sidecar := filepath.Join(dir, protocol.DeviceEvidenceSessionsFile); !strings.Contains(sidecar, "..") {
			_ = os.Remove(sidecar)
		}
		release(size)
		return 0, err
	}
	return size, nil
}

// readDeviceEvidenceSidecar reads an archive's device sessions sidecar.
func readDeviceEvidenceSidecar(dir, name string) ([]protocol.DeviceEvidenceSession, error) {
	if name != protocol.DeviceEvidenceSessionsFile {
		return nil, errors.New("device sessions sidecar is not named as declared")
	}
	file, _, err := openArchiveArtifactForRead(dir, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return protocol.ReadDeviceEvidenceSessions(file)
}

// validDeclaredDeviceSessions checks a generator's declared sessions
// sidecar.
func validDeclaredDeviceSessions(a *RunArchiveEvidenceArtifact, count int) bool {
	return a != nil && a.Name == protocol.DeviceEvidenceSessionsFile && a.Kind == remoteDeviceSessionsKind && a.Fidelity == "native" && validDeclaredSHA256(a.SHA256) && a.Bytes > 0 && a.Bytes <= protocol.MaxDeviceEvidenceSessionsFileBytes && a.Sequence > 0 && count > 0 && count <= protocol.MaxDeviceEvidenceSessionsPerRun
}

// sessionsUnavailableOmissions counts a source's declared device files
// under sessions_unavailable: its sidecar could not be fetched, so they
// are not.
func sessionsUnavailableOmissions(declared []RunArchiveEvidenceArtifact) (map[string]int64, map[string]string) {
	if len(declared) == 0 {
		return nil, nil
	}
	count := min(len(declared), protocol.MaxDeviceArtifactsPerRun)
	names := make(map[string]string, count)
	for _, entry := range declared[:count] {
		names[entry.Name] = protocol.DeviceEvidenceOmittedSessionsUnavailable
	}
	return map[string]int64{protocol.DeviceEvidenceOmittedSessionsUnavailable: int64(len(declared))}, names
}

// remoteDeviceSessions is a source's device sessions as its sidecar lists
// them, and the sidecar's receipt entry.
type remoteDeviceSessions struct {
	sessions []protocol.DeviceEvidenceSession
	entry    RunArchiveEvidenceArtifact
}

// fetchRemoteDeviceSessions fetches a source's device sessions sidecar,
// verifies it, and reads its sessions; the staged file is removed. It is
// fetched before the source's pixels, against its own run-wide allowance
// (maxRunDeviceSessionsTransferBytes), so pixels near their limit never
// crowd the sessions out. A sidecar that cannot be fetched or read leaves
// the source's sessions out (its artifacts are kept, the archive marked
// incomplete).
func fetchRemoteDeviceSessions(ctx context.Context, source *optionalEvidenceSource, testID, sourceIdentity, dir string, declared *RunArchiveEvidenceArtifact, count int, transfer *remoteArchiveTransferBudget) (*remoteDeviceSessions, bool) {
	if declared == nil {
		return nil, count > 0
	}
	if !validDeclaredDeviceSessions(declared, count) || !source.canFetch(declared.Name) {
		return nil, true
	}
	if (source.cached == nil || !source.cached.hasOptional(declared.Name)) && source.stalled {
		return nil, true
	}
	path := filepath.Join(dir, declared.Name)
	artifact, err := transfer.reserveOptional(declared.Bytes)
	if err != nil {
		return nil, true
	}
	defer func() {
		_ = removeArchiveTransferFile(transfer.transferLease(), path)
		transfer.release(declared.Bytes)
	}()
	copied, err := source.fetch(ctx, testID, declared.Name, sourceIdentity, path, declared.Bytes, artifact)
	if err == nil && copied != declared.Bytes {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = verifyHARFile(path, *declared)
	}
	if err != nil {
		return nil, true
	}
	sessions, err := readDeviceEvidenceSidecar(dir, declared.Name)
	if err != nil || len(sessions) != count {
		return nil, true
	}
	entry := *declared
	entry.SourceIdentity = sourceIdentity
	return &remoteDeviceSessions{sessions: sessions, entry: entry}, false
}

// RecordDeviceArtifact copies a device artifact's scratch file into a run
// archive this controller writes itself (engine.DeviceArtifactSink); the
// engine removes the scratch file afterwards. The copy runs outside w.mu.
func (w *runArchiveWriter) RecordDeviceArtifact(artifact protocol.DeviceArtifact) error {
	if w == nil {
		return errors.New("run archive is unavailable")
	}
	w.harMu.Lock()
	defer w.harMu.Unlock()
	omit := func(reason string) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.deviceLedger.Omit(artifact, reason)
		w.syncDeviceLedgerLocked()
		return &protocol.DeviceEvidenceOmissionError{Reason: reason}
	}
	w.mu.Lock()
	closed, rootDir, count, runBytes := w.txFile == nil, w.rootDir, len(w.manifest.DeviceArtifacts), w.deviceBytes
	if !closed && artifact.OmittedReason != "" {
		w.deviceLedger.Omit(artifact, artifact.OmittedReason)
		w.syncDeviceLedgerLocked()
		w.mu.Unlock()
		return nil
	}
	name, nameErr := protocol.DeviceArtifactName(artifact.Kind, artifact.Recording, artifact.Sequence)
	duplicate := false
	for _, existing := range w.manifest.DeviceArtifacts {
		duplicate = duplicate || existing.Name == name
	}
	w.mu.Unlock()
	switch {
	case closed:
		return errors.New("run archive is closed")
	case nameErr != nil:
		return omit(protocol.DeviceEvidenceOmittedInvalid)
	case duplicate:
		return omit(protocol.DeviceEvidenceOmittedDuplicate)
	case count >= protocol.MaxDeviceArtifactsPerRun:
		return omit(protocol.DeviceEvidenceOmittedArtifactLimit)
	case artifact.Bytes < 0 || artifact.Bytes > protocol.MaxDeviceArtifactBytes(artifact.Kind):
		return omit(protocol.DeviceEvidenceOmittedTooLarge)
	case artifact.Bytes > protocol.MaxDeviceEvidenceRunBytes-runBytes:
		return omit(protocol.DeviceEvidenceOmittedRunBytes)
	}
	sum, reason, err := w.copyDeviceScratch(artifact, rootDir, name)
	if err != nil {
		return errors.Join(omit(reason), err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deviceBytes += artifact.Bytes
	w.manifest.DeviceArtifacts = append(w.manifest.DeviceArtifacts, RunArchiveEvidenceArtifact{Name: name, Kind: artifact.Kind, Fidelity: "native", SourceGeneration: strings.TrimSuffix(name, filepath.Ext(name)), Sequence: int64(len(w.manifest.DeviceArtifacts) + 1), SHA256: sum, Bytes: artifact.Bytes})
	w.deviceLedger.Keep(artifact, name, artifact.Bytes)
	w.syncDeviceLedgerLocked()
	return nil
}

// copyDeviceScratch copies the scratch file into the archive within the
// optional share of the capture budget, returning its digest or the
// omission reason.
func (w *runArchiveWriter) copyDeviceScratch(artifact protocol.DeviceArtifact, rootDir, name string) (string, string, error) {
	source, err := os.Open(artifact.Path)
	if err != nil {
		return "", protocol.DeviceEvidenceOmittedTransfer, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != artifact.Bytes {
		return "", protocol.DeviceEvidenceOmittedInvalid, errors.Join(err, errors.New("device artifact is not the file it declares"))
	}
	if !w.captureBudget.admitOptional(artifact.Bytes) {
		return "", protocol.DeviceEvidenceOmittedArchiveQuota, errors.New("archive capture has no room for optional evidence")
	}
	file, err := createArchiveArtifactExclusive(rootDir, name, 0o644, false)
	if err != nil {
		w.captureBudget.releaseOptional(artifact.Bytes)
		return "", protocol.DeviceEvidenceOmittedTransfer, err
	}
	digest := sha256.New()
	var destination io.Writer = file
	if w.captureBudget != nil {
		destination = archiveCaptureFileWriter{file: file, budget: w.captureBudget}
	}
	copied, err := io.Copy(io.MultiWriter(destination, digest), io.LimitReader(source, artifact.Bytes+1))
	if err == nil && copied != artifact.Bytes {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		_ = os.Remove(filepath.Join(rootDir, name))
		w.captureBudget.releaseOptional(artifact.Bytes)
		reason := protocol.DeviceEvidenceOmittedTransfer
		if errors.Is(err, errArchiveCaptureLimit) || errors.Is(err, errArchiveCaptureFreeSpace) || errors.Is(err, archivequota.ErrCapacity) {
			reason = protocol.DeviceEvidenceOmittedArchiveQuota
		}
		return "", reason, err
	}
	return hex.EncodeToString(digest.Sum(nil)), "", nil
}

// fetchRemoteDeviceArtifacts fetches a source's declared device artifacts
// and remembers, per artifact, why one was left out.
func fetchRemoteDeviceArtifacts(ctx context.Context, source *optionalEvidenceSource, testID, sourceIdentity, dir string, declared []RunArchiveEvidenceArtifact, budget *remoteHARBudget, transfer *remoteArchiveTransferBudget) ([]stagedRemoteHAR, map[string]int64, map[string]string) {
	reasons := map[string]string{}
	if len(declared) > protocol.MaxDeviceArtifactsPerRun {
		declared = declared[:protocol.MaxDeviceArtifactsPerRun]
	}
	staged, omitted := fetchRemoteEvidenceArtifacts(ctx, source, testID, sourceIdentity, dir, declared, validDeclaredDeviceArtifact, func(name, reason string) { reasons[name] = reason }, budget, transfer)
	return staged, omitted, reasons
}

// mergeRemoteDeviceArtifacts places the sources' staged device artifacts in
// the run archive working directory and lists them, with each source's
// sessions, in the manifest. A session lists only the artifacts the archive
// holds; the rest are counted under the reason they were left out.
func mergeRemoteDeviceArtifacts(workingDir string, manifest *RunArchiveManifest, bundles []remoteArchiveBundle, accept harReceiptAcceptor, budget *archiveOutputBudget) error {
	omitted := map[string]int64{}
	incomplete, pixelsKept := false, false
	seen := map[string]bool{}
	indexEntries := 0
	var sessions []protocol.DeviceEvidenceSession
	// The merged sessions sidecar's room is reserved before any pixel is
	// copied, so pixels near the archive's limit never crowd the sessions
	// out: the sources' sidecars bound it (each session gains its source
	// identity).
	sidecarRoom := int64(0)
	for _, bundle := range bundles {
		if bundle.deviceSessions != nil {
			sidecarRoom += bundle.deviceSessions.entry.Bytes + int64(len(bundle.deviceSessions.sessions))*int64(len(bundle.deviceSource)+64)
		}
	}
	sidecarRoom = min(sidecarRoom, protocol.MaxDeviceEvidenceSessionsFileBytes)
	reserved := sidecarRoom > 0 && budget.admitOptional(sidecarRoom)
	for _, bundle := range bundles {
		incomplete = incomplete || bundle.manifest.DeviceEvidenceIncomplete
		pixelsKept = pixelsKept || bundle.manifest.DevicePixelsKeptAfterSecret
		for reason, count := range bundle.manifest.DeviceEvidenceOmitted {
			if reason != "" && len(reason) <= 64 && count > 0 && count <= int64(protocol.MaxDeviceArtifactsPerRun)*1024 {
				omitted[reason] += count
			}
		}
		for reason, count := range bundle.deviceOmitted {
			omitted[reason] += count
		}
		reasons := maps.Clone(bundle.deviceOmittedNames)
		if reasons == nil {
			reasons = map[string]string{}
		}
		kept := map[string]bool{}
		for _, staged := range bundle.deviceArtifacts {
			name := staged.entry.Name
			if seen[name] {
				omitted[protocol.DeviceEvidenceOmittedDuplicate]++
				reasons[name] = protocol.DeviceEvidenceOmittedDuplicate
				continue
			}
			seen[name] = true
			if err := copyStagedHAR(staged, workingDir, budget, bundle.transferLease); err != nil {
				reason := protocol.DeviceEvidenceOmittedTransfer
				if errors.Is(err, errHARArchiveQuota) {
					reason = protocol.DeviceEvidenceOmittedArchiveQuota
				}
				omitted[reason]++
				reasons[name] = reason
				continue
			}
			state, err := accept(staged.entry)
			if err != nil || state != storage.EvidenceReceiptAccepted {
				// Join cleans the path, so a ".." left in it would name a parent.
				rejected := filepath.Join(workingDir, name)
				if strings.Contains(rejected, "..") {
					return fmt.Errorf("device artifact path %q is not confined to the archive", name)
				}
				if removeErr := os.Remove(rejected); removeErr != nil && !os.IsNotExist(removeErr) {
					return removeErr
				}
				omitted[protocol.DeviceEvidenceOmittedReceipt]++
				reasons[name] = protocol.DeviceEvidenceOmittedReceipt
				continue
			}
			kept[name] = true
			manifest.DeviceArtifacts = append(manifest.DeviceArtifacts, staged.entry)
		}
		incomplete = incomplete || bundle.deviceSessionsUnavailable
		var declaredSessions []protocol.DeviceEvidenceSession
		if bundle.deviceSessions != nil {
			declaredSessions = bundle.deviceSessions.sessions
		}
		for _, declared := range declaredSessions {
			if len(sessions) >= protocol.MaxDeviceEvidenceSessionsPerRun {
				incomplete = true
				break
			}
			if session, ok := mergedDeviceSession(declared, bundle.deviceSource, kept, reasons, &indexEntries, omitted); ok {
				sessions = append(sessions, session)
			}
		}
	}
	manifest.DeviceEvidenceFile, manifest.DeviceEvidenceSessionCount, manifest.DeviceEvidenceArtifact = "", 0, nil
	admit, release := budget.admitOptional, budget.releaseOptional
	if reserved {
		admit = func(n int64) bool { return n <= sidecarRoom }
		release = func(int64) {}
	}
	written := int64(0)
	if len(sessions) > 0 {
		size, err := writeDeviceEvidenceSidecar(workingDir, sessions, admit, release)
		if err != nil {
			incomplete = true
		} else {
			written = size
			manifest.DeviceEvidenceFile, manifest.DeviceEvidenceSessionCount = protocol.DeviceEvidenceSessionsFile, len(sessions)
		}
	}
	if reserved {
		budget.releaseOptional(sidecarRoom - written)
	}
	if manifest.DeviceEvidenceFile != "" {
		// Each source's sidecar is receipted once the archive holds its
		// sessions, so the generator deletes its copy when the archive is
		// published. One that is not receipted stays on its generator.
		for _, bundle := range bundles {
			if bundle.deviceSessions != nil && len(bundle.deviceSessions.sessions) > 0 {
				_, _ = accept(bundle.deviceSessions.entry)
			}
		}
	}
	if len(omitted) > 0 || incomplete {
		manifest.DeviceEvidenceIncomplete = true
		manifest.DeviceEvidenceOmitted = omitted
	}
	manifest.DevicePixelsKeptAfterSecret = pixelsKept
	slices.SortFunc(manifest.DeviceArtifacts, func(a, b RunArchiveEvidenceArtifact) int {
		return strings.Compare(a.SourceIdentity+"\x00"+a.Name, b.SourceIdentity+"\x00"+b.Name)
	})
	return syncArchiveDirectory(workingDir)
}

// mergedDeviceSession is a generator's declared session as the merged
// archive lists it.
func mergedDeviceSession(declared protocol.DeviceEvidenceSession, source string, kept map[string]bool, reasons map[string]string, indexEntries *int, omitted map[string]int64) (protocol.DeviceEvidenceSession, bool) {
	if !protocol.ValidDeviceRecording(declared.Recording) {
		return protocol.DeviceEvidenceSession{}, false
	}
	group := declared.Group
	if runes := []rune(group); len(runes) > maxDeviceSessionGroupRunes {
		group = string(runes[:maxDeviceSessionGroupRunes])
	}
	session := protocol.DeviceEvidenceSession{Recording: declared.Recording, Group: group, VUserID: declared.VUserID, SourceIdentity: source}
	// The record is cleaned through the session record's own reader.
	if len(declared.Record) > 0 {
		if record, ok := deviceprovider.RecordFromEvidence(declared.Record); ok {
			session.Record = record.Evidence()
		}
	}
	add := func(kind, reason string, n int64) {
		if session.Omitted == nil {
			session.Omitted = map[string]map[string]int64{}
		}
		if session.Omitted[kind] == nil {
			session.Omitted[kind] = map[string]int64{}
		}
		session.Omitted[kind][reason] += n
	}
	count := func(kind, reason string) { add(kind, reason, 1) }
	for kind, byReason := range declared.Omitted {
		if kind != protocol.ArtifactDeviceVideo && kind != protocol.ArtifactDeviceScreenshot {
			continue
		}
		for reason, n := range byReason {
			if reason != "" && len(reason) <= 64 && n > 0 && n <= int64(protocol.MaxDeviceArtifactsPerRun)*1024 {
				add(kind, reason, n)
			}
		}
	}
	if len(declared.Artifacts) > protocol.MaxDeviceArtifactsPerRun {
		declared.Artifacts = declared.Artifacts[:protocol.MaxDeviceArtifactsPerRun]
	}
	for _, entry := range declared.Artifacts {
		kind, recording, _, ok := protocol.ParseDeviceArtifactName(entry.Name)
		if !ok || recording != declared.Recording || kind != entry.Kind {
			continue
		}
		if !kept[entry.Name] {
			reason := reasons[entry.Name]
			if reason == "" {
				reason = protocol.DeviceEvidenceOmittedSource
			}
			count(kind, reason)
			continue
		}
		if len(entry.Index) > protocol.MaxDeviceVideoIndexEntries {
			entry.Index, entry.IndexTruncated = entry.Index[:protocol.MaxDeviceVideoIndexEntries], true
		}
		if room := max(0, protocol.MaxDeviceVideoIndexEntriesPerRun-*indexEntries); len(entry.Index) > room {
			// The run's index is full across its sources.
			entry.Index, entry.IndexTruncated = entry.Index[:room], true
			omitted[protocol.DeviceEvidenceOmittedIndexLimit]++
		}
		*indexEntries += len(entry.Index)
		for i := range entry.Index {
			if runes := []rune(entry.Index[i].Action); len(runes) > 256 {
				entry.Index[i].Action = string(runes[:256])
			}
		}
		session.Artifacts = append(session.Artifacts, entry)
	}
	return session, true
}

// runArchiveDeviceMatches reports whether an archive file is the device
// artifact its manifest entry describes.
func runArchiveDeviceMatches(manifest *RunArchiveManifest, artifact RunArchiveArtifact) bool {
	for _, device := range manifest.DeviceArtifacts {
		if device.Name == artifact.Name {
			return device.SHA256 == artifact.SHA256 && device.Bytes == artifact.SizeBytes
		}
	}
	return false
}

// deviceEvidenceRetention is how long a run's device evidence is served.
func deviceEvidenceRetention(settings ArchiveRetentionSettings) time.Duration {
	days := settings.DeviceEvidenceRetentionDays
	if days <= 0 {
		days = protocol.DefaultDeviceEvidenceRetentionDays
	}
	retention, ok := checkedDuration(days, 24*time.Hour)
	if !ok {
		retention = time.Duration(protocol.DefaultDeviceEvidenceRetentionDays) * 24 * time.Hour
	}
	return retention
}

// deviceEvidenceExpiresAt is when a run's device evidence stops being
// served: its retention after the run's archive completed, or else the run
// ended, or else the archive was created. With none of those known it
// answers false, and nothing is served (fail closed).
func deviceEvidenceExpiresAt(settings ArchiveRetentionSettings, test *ManagedTest, record *storage.RunArchiveRecord) (time.Time, bool) {
	completed := time.Time{}
	if record != nil {
		completed = record.CompletedAt
	}
	if completed.IsZero() {
		completed = archiveRetentionCompletedAt(test)
	}
	if completed.IsZero() && record != nil {
		completed = record.CreatedAt
	}
	if completed.IsZero() {
		return time.Time{}, false
	}
	return completed.Add(deviceEvidenceRetention(settings)).UTC(), true
}

// deviceEvidenceExpired reports device evidence past its retention, or
// whose retention cannot be told.
func deviceEvidenceExpired(expiresAt time.Time, known bool) bool {
	return !known || !time.Now().Before(expiresAt)
}

// deviceEvidenceRetentionSettings reads the archive retention settings from
// the durable system settings alone (no snapshot of the runs).
func (s *Server) deviceEvidenceRetentionSettings() ArchiveRetentionSettings {
	if s != nil && s.runner != nil {
		return normalizeArchiveRetentionSettings(s.runner.GetSystemSettingsDurable().ArchiveRetention)
	}
	return normalizeArchiveRetentionSettings(ArchiveRetentionSettings{})
}

// deviceArtifactVerified remembers device artifacts whose SHA-256 was
// checked, keyed by archive, name, size and modification time and held
// with the file's identity, so a video served in many range requests is
// hashed once and a file replaced under the same name, size and time is
// hashed again. Bounded LRU.
type deviceArtifactVerifiedCache struct {
	mu    sync.Mutex
	order []string
	known map[string]os.FileInfo
}

const maxDeviceArtifactVerified = 512

var deviceArtifactVerified = &deviceArtifactVerifiedCache{known: map[string]os.FileInfo{}}

// onDeviceArtifactHash, when set (tests), is called for each device
// artifact digest computed to serve it.
var onDeviceArtifactHash func()

func noteDeviceArtifactHash() {
	if hook := onDeviceArtifactHash; hook != nil {
		hook()
	}
}

func deviceArtifactVerifiedKey(archivePath, name, sha string, size int64, modified time.Time) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d", archivePath, name, sha, size, modified.UnixNano())
}

func (c *deviceArtifactVerifiedCache) has(key string, info os.FileInfo) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	known, ok := c.known[key]
	if !ok || info == nil || !os.SameFile(known, info) {
		return false
	}
	// Most recently used last.
	if index := slices.Index(c.order, key); index >= 0 {
		c.order = append(append(c.order[:index:index], c.order[index+1:]...), key)
	}
	return true
}

func (c *deviceArtifactVerifiedCache) add(key string, info os.FileInfo) {
	if info == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.known[key]; ok {
		c.known[key] = info
		return
	}
	if len(c.order) >= maxDeviceArtifactVerified {
		delete(c.known, c.order[0])
		c.order = c.order[1:]
	}
	c.order = append(c.order, key)
	c.known[key] = info
}

// DeviceEvidenceList is a run archive's device sessions and their evidence.
type DeviceEvidenceList struct {
	Version   int                              `json:"version"`
	TestID    string                           `json:"test_id"`
	ProjectID string                           `json:"project_id,omitempty"`
	Sessions  []protocol.DeviceEvidenceSession `json:"sessions"`
	// Incomplete and Omitted describe artifacts the archive could not keep
	// (by reason).
	Incomplete bool             `json:"incomplete"`
	Omitted    map[string]int64 `json:"omitted,omitempty"`
	// PixelsKeptAfterSecret records that a session kept pixels after a
	// secret reached the device (keep_pixels_after_sensitive_input).
	PixelsKeptAfterSecret bool `json:"pixels_opt_in_used,omitempty"`
	// ExpiresAt is when the artifacts stop being served; Expired is set
	// after it.
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	Expired   bool      `json:"expired,omitempty"`
	// DownloadRole is the least project role that may download an
	// artifact; CanDownload says whether the requester may.
	DownloadRole string `json:"download_role"`
	CanDownload  bool   `json:"can_download"`
}

// DeviceEvidenceExpiredResponse is the 410 body for device evidence past
// its retention.
type DeviceEvidenceExpiredResponse struct {
	Error     string    `json:"error"`
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (s *Server) handleListRunArchiveDeviceSessions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	archives := s.archiveDomainService()
	test, ok := archives.GetTest(id)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	record, ok := archives.GetRunArchiveContext(r.Context(), id)
	if !ok {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	}
	manifest, err := archives.GetRunArchiveManifest(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	sessions := []protocol.DeviceEvidenceSession{}
	if manifest.DeviceEvidenceFile != "" {
		prepCtx, cancelPrep := context.WithTimeout(r.Context(), configuredArchiveMaterializationTimeout())
		defer cancelPrep()
		lease, err := acquireArchiveMaterialized(prepCtx, record)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to materialize archive: "+err.Error())
			return
		}
		read, err := readDeviceEvidenceSidecar(record.ArchivePath, manifest.DeviceEvidenceFile)
		lease.Release()
		if err != nil {
			writeError(w, http.StatusConflict, "the archive's device sessions could not be read")
			return
		}
		for _, session := range read {
			sessions = append(sessions, listedDeviceSession(session))
		}
	}
	expiresAt, known := deviceEvidenceExpiresAt(s.deviceEvidenceRetentionSettings(), test, record)
	expired := deviceEvidenceExpired(expiresAt, known)
	list := DeviceEvidenceList{Version: deviceEvidenceListVersion, TestID: id, ProjectID: normalizeProjectID(test.ProjectID), Sessions: sessions, Incomplete: manifest.DeviceEvidenceIncomplete, Omitted: manifest.DeviceEvidenceOmitted, PixelsKeptAfterSecret: manifest.DevicePixelsKeptAfterSecret, ExpiresAt: expiresAt, Expired: expired, DownloadRole: RoleEditor}
	list.CanDownload = s.canDownloadBrowserHAR(r, test.ProjectID) && !expired
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, list)
}

// listedDeviceSession is a sidecar session as the list serves it: its
// record cleaned through the session record's own reader, as a
// distributed merge cleans it.
func listedDeviceSession(session protocol.DeviceEvidenceSession) protocol.DeviceEvidenceSession {
	if raw := session.Record; len(raw) > 0 {
		session.Record = nil
		if record, ok := deviceprovider.RecordFromEvidence(raw); ok {
			session.Record = record.Evidence()
		}
	}
	if runes := []rune(session.Group); len(runes) > maxDeviceSessionGroupRunes {
		session.Group = string(runes[:maxDeviceSessionGroupRunes])
	}
	return session
}

// handleDownloadRunArchiveDeviceArtifact serves one archived device
// artifact (editor access), with range support for video seeking.
func (s *Server) handleDownloadRunArchiveDeviceArtifact(w http.ResponseWriter, r *http.Request) {
	clearArchiveWriteDeadline(w)
	prepCtx, cancelPrep := context.WithTimeout(r.Context(), configuredArchiveMaterializationTimeout())
	defer cancelPrep()
	id, name := r.PathValue("id"), r.PathValue("artifact")
	archives := s.archiveDomainService()
	test, ok := archives.GetTest(id)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	record, ok := archives.GetRunArchiveContext(r.Context(), id)
	if !ok {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	}
	if expiresAt, known := deviceEvidenceExpiresAt(s.deviceEvidenceRetentionSettings(), test, record); deviceEvidenceExpired(expiresAt, known) {
		writeJSON(w, http.StatusGone, DeviceEvidenceExpiredResponse{Error: "device evidence is past its retention (archive_retention.device_evidence_retention_days)", Code: protocol.DeviceEvidenceOmittedRetention, ExpiresAt: expiresAt})
		return
	}
	lease, err := acquireArchiveMaterialized(prepCtx, record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to materialize archive: "+err.Error())
		return
	}
	defer lease.Release()
	manifest, err := archives.GetRunArchiveManifest(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	var declared *RunArchiveEvidenceArtifact
	for index := range manifest.DeviceArtifacts {
		if manifest.DeviceArtifacts[index].Name == name {
			declared = &manifest.DeviceArtifacts[index]
			break
		}
	}
	if declared == nil || !validDeclaredDeviceArtifact(*declared) {
		writeError(w, http.StatusNotFound, "device artifact not found in this archive")
		return
	}
	// An object-store archive's device files are not materialized with
	// the archive: this one is fetched on demand and verified once.
	descriptor, described := lazyArchiveArtifacts(manifest)[name]
	if !described || checkLazyArchiveArtifact(manifest, descriptor) != nil {
		writeError(w, http.StatusConflict, "archived device artifact differs from its manifest")
		return
	}
	if err := ensureLazyArchiveArtifact(prepCtx, record, descriptor, lease); err != nil {
		if errors.Is(err, errRunArchiveUnreadable) {
			writeError(w, http.StatusConflict, "archived device artifact differs from its manifest")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "the archived device artifact could not be fetched")
		return
	}
	file, info, err := openArchiveArtifactForRead(record.ArchivePath, name)
	if err != nil {
		writeError(w, http.StatusNotFound, "device artifact not found in this archive")
		return
	}
	defer file.Close()
	if info.Size() != declared.Bytes {
		writeError(w, http.StatusConflict, "archived device artifact differs from its manifest")
		return
	}
	// The file is hashed once per archive, name, size and modification
	// time, not on every range request of a video being seeked.
	verifiedKey := deviceArtifactVerifiedKey(record.ArchivePath, name, declared.SHA256, info.Size(), info.ModTime())
	if !deviceArtifactVerified.has(verifiedKey, info) {
		noteDeviceArtifactHash()
		sum, err := sha256Reader(io.LimitReader(file, declared.Bytes+1))
		if err != nil || sum != declared.SHA256 {
			writeError(w, http.StatusConflict, "archived device artifact differs from its manifest")
			return
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read the archived device artifact")
			return
		}
		deviceArtifactVerified.add(verifiedKey, info)
	}
	filename := fmt.Sprintf("%s-%s-%s", sanitizeFilename(test.Name), id, name)
	w.Header().Set("Content-Type", protocol.DeviceArtifactContentType(declared.Kind))
	w.Header().Set("Content-Disposition", "inline; filename=\""+filename+"\"")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, filename, info.ModTime(), file)
}
