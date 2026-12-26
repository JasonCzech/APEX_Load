package protocol

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Device evidence artifacts (MP4.1): a device session's screen recording,
// cut into MP4 segments, and the screenshots its steps took, as PNG files.
// They follow the browser HAR model: the protocol writes each to a scratch
// file, the engine hands it to the run archive's sink at the virtual user's
// end, and the archive keeps it as optional evidence: one that cannot be
// kept is counted under an omission reason, never a failed run.
const (
	ArtifactDeviceVideo      = "device_video"
	ArtifactDeviceScreenshot = "device_screenshot"
)

// Device evidence limits (decision D-K3).
const (
	// MaxDeviceVideoSegmentBytes bounds one recorded segment.
	MaxDeviceVideoSegmentBytes = int64(64 << 20)
	// MaxDeviceVideoSessionBytes bounds the video one device session keeps.
	MaxDeviceVideoSessionBytes = int64(256 << 20)
	// MaxDeviceEvidenceRunBytes bounds the device evidence (video and
	// screenshots) one run keeps.
	MaxDeviceEvidenceRunBytes = int64(1 << 30)
	// MaxDeviceScreenshotBytes bounds one screenshot: a full-size PNG of an
	// iPad screen with photos is several MiB.
	MaxDeviceScreenshotBytes = int64(8 << 20)
	// MaxDeviceScreenshotSessionBytes bounds the screenshots one device
	// session keeps, so that stills cannot use up the run's limit and stop
	// the video.
	MaxDeviceScreenshotSessionBytes = int64(128 << 20)
	// MaxDeviceScreenshotsPerSession bounds the screenshots one device
	// session keeps.
	MaxDeviceScreenshotsPerSession = 200
	// MaxDeviceArtifactsPerRun bounds the device artifacts one run keeps:
	// far more than its byte limit allows at a segment's usual size.
	MaxDeviceArtifactsPerRun = 4096
	// MaxDeviceEvidenceSessionsPerRun bounds the device sessions a run's
	// archive describes.
	MaxDeviceEvidenceSessionsPerRun = 1024
	// MaxDeviceVideoIndexEntries bounds one segment's step index; a segment
	// with more steps keeps the first ones and says it was cut.
	MaxDeviceVideoIndexEntries = 2048
	// MaxDeviceVideoIndexEntriesPerRun bounds the step index entries a
	// run's archive keeps across its segments.
	MaxDeviceVideoIndexEntriesPerRun = 200_000
	// DefaultDeviceEvidenceRetentionDays is how long a run archive keeps its
	// device evidence unless the archive retention settings say otherwise.
	DefaultDeviceEvidenceRetentionDays = 7
)

// Reasons a device artifact is left out of a run archive. The browser HAR
// reasons apply as they do to HARs; the rest are the device's own.
const (
	DeviceEvidenceOmittedArtifactLimit = BrowserHAROmittedArtifactLimit
	DeviceEvidenceOmittedTooLarge      = BrowserHAROmittedTooLarge
	DeviceEvidenceOmittedRunBytes      = BrowserHAROmittedRunBytes
	DeviceEvidenceOmittedArchiveQuota  = BrowserHAROmittedArchiveQuota
	DeviceEvidenceOmittedTransfer      = BrowserHAROmittedTransfer
	DeviceEvidenceOmittedInvalid       = BrowserHAROmittedInvalid
	DeviceEvidenceOmittedDuplicate     = BrowserHAROmittedDuplicate
	DeviceEvidenceOmittedSource        = BrowserHAROmittedSourceUnavailable
	DeviceEvidenceOmittedSafeExport    = BrowserHAROmittedSafeExport
	DeviceEvidenceOmittedReceipt       = BrowserHAROmittedReceipt
	// DeviceEvidenceOmittedSessionBytes: the session's video limit was
	// reached.
	DeviceEvidenceOmittedSessionBytes = "session_byte_limit"
	// DeviceEvidenceOmittedScreenshotLimit: the session already kept its
	// screenshots.
	DeviceEvidenceOmittedScreenshotLimit = "screenshot_limit"
	// DeviceEvidenceOmittedSecretWithheld: a secret-store value reached the
	// device, so its pixels are no longer kept.
	DeviceEvidenceOmittedSecretWithheld = "secret_withheld"
	// DeviceEvidenceOmittedRecordingFailed: the server would not start or
	// stop a recording, or answered one that is not a video.
	DeviceEvidenceOmittedRecordingFailed = "recording_failed"
	// DeviceEvidenceOmittedSessionLost: the session ended under the
	// recording, which went with it.
	DeviceEvidenceOmittedSessionLost = "session_lost"
	// DeviceEvidenceOmittedCleanUp: an iPad's recording was lost, and its
	// file may still be on the iPad (the session record's video_cleanup says
	// why).
	DeviceEvidenceOmittedCleanUp = "lost_clean_up_needed"
	// DeviceEvidenceOmittedNotReady: a device cloud's video was not ready
	// within evidence fetch time.
	DeviceEvidenceOmittedNotReady = "not_ready"
	// DeviceEvidenceOmittedNoArchive: the run had no archive to keep it.
	DeviceEvidenceOmittedNoArchive = "no_archive"
	// DeviceEvidenceOmittedRunStopped: the run stopped while the segment
	// was being pulled off the device.
	DeviceEvidenceOmittedRunStopped = "run_stopped"
	// DeviceEvidenceOmittedIndexLimit: the run's step index reached
	// MaxDeviceVideoIndexEntriesPerRun; later steps are not placed.
	DeviceEvidenceOmittedIndexLimit = "index_limit"
	// DeviceEvidenceOmittedHandoff: the engine could not pass the artifact
	// to the run archive (its text could not be scrubbed then).
	DeviceEvidenceOmittedHandoff = "handoff_failed"
	// DeviceEvidenceOmittedSessionsUnavailable counts a distributed
	// source's device files not fetched because its sessions sidecar could
	// not be: without their sessions they could not be listed.
	DeviceEvidenceOmittedSessionsUnavailable = "sessions_unavailable"
	// DeviceEvidenceOmittedRetention: the archive's device evidence
	// retention removed it.
	DeviceEvidenceOmittedRetention = "retention_expired"
	// DeviceEvidenceOmittedSessionLimit: the run's archive already lists
	// MaxDeviceEvidenceSessionsPerRun sessions, so no session could list
	// the artifact; it is not kept unlisted.
	DeviceEvidenceOmittedSessionLimit = "session_limit"
	// DeviceEvidenceOmittedLogUnreadable: the device session's log was
	// asked for (config.appium.evidence.device_log) but never read: an iOS
	// session (its syslog is read only for the reason of a stop and not
	// kept), an unknown platform, or a server whose log could not be read
	// while the session lasted. The session record's crash_log_unavailable
	// says why.
	DeviceEvidenceOmittedLogUnreadable = "log_unreadable"
)

// Reasons a device session's pixels were withheld
// (deviceprovider.SessionRecord PixelsWithheld).
const (
	// DevicePixelsWithheldSecret: a step sent a secret-store value to the
	// device.
	DevicePixelsWithheldSecret = "secret_sent_to_device"
	// DevicePixelsWithheldSecretCapability: a session capability other
	// than a credential held a secret-store value.
	DevicePixelsWithheldSecretCapability = "secret_in_capabilities"
)

// DeviceScreenshotEvidenceKey is the ProtocolEvidence key under which a
// step's result names the device screenshot artifact it produced, so the
// timeline can show the image beside the step. The key avoids the words the
// run evidence scrubber blanks (session, token, secret).
const DeviceScreenshotEvidenceKey = "device_screenshot"

// DeviceVideoIndexEntry places one step in a recorded segment: its order in
// the session, its action name and its start as an offset from the
// recording's start.
type DeviceVideoIndexEntry struct {
	Step     int    `json:"step"`
	Action   string `json:"action,omitempty"`
	OffsetMs int64  `json:"offset_ms"`
	// Failed marks a step that failed.
	Failed bool `json:"failed,omitempty"`
}

// DeviceArtifact is one device evidence file a session produced, waiting
// in its scratch file (Path) for the run archive. The receiver owns the
// file once it is handed over: it moves or deletes it.
type DeviceArtifact struct {
	Kind string
	// Path is the scratch file; empty for an artifact that is only an
	// omission (OmittedReason set).
	Path string
	// Recording names the device session's recording: 32 lowercase hex
	// characters, unique across the run's generators.
	Recording string
	// Sequence is the artifact's order among the session's artifacts of its
	// kind, from 1.
	Sequence    int
	Bytes       int64
	ContentType string
	StartedAt   time.Time
	EndedAt     time.Time
	// Partial marks a segment that ended early (PartialReason says why).
	Partial       bool
	PartialReason string
	// Index maps the segment's steps to offsets; IndexTruncated says some
	// were left out; IndexApproximate that the offsets are estimated (a
	// device cloud's own video).
	Index            []DeviceVideoIndexEntry
	IndexTruncated   bool
	IndexApproximate bool
	// IndexErrorMs bounds the offsets' error: the recording started
	// somewhere within this many milliseconds of the moment taken as its
	// start (half the start command's round trip).
	IndexErrorMs int64
	// Step is the screenshot's step (its order in the session).
	Step int
	// OmittedReason, when set, says the artifact was not kept on the device
	// side; Path is then empty and the archive counts the omission.
	OmittedReason string
	// Session carries the session record fields the archive lists with the
	// session's artifacts (deviceprovider.SessionRecord Evidence).
	Session map[string]any
	// PixelsKeptAfterSecret is the session record's pixels_kept_despite
	// (DevicePixelsWithheld*): pixels were kept, under the script's
	// opt-in, although a secret reached the device. The engine carries it
	// apart from Session, so an omission whose record had to be stripped
	// still marks the run.
	PixelsKeptAfterSecret string
	// Group and VUserID are set by the engine.
	Group   string
	VUserID int
	// ScratchReserved is the generator scratch space the file holds
	// (ReserveDeviceScratch); DiscardDeviceArtifact gives it back.
	ScratchReserved int64
	// Log describes a device log (ArtifactDeviceLog), which the archive
	// writes from the scrubbed text it is handed, not from a scratch file.
	Log *DeviceLogInfo
}

// ValidDeviceRecording reports a recording name: 32 lowercase hex
// characters.
func ValidDeviceRecording(name string) bool {
	if len(name) != 32 || strings.ToLower(name) != name {
		return false
	}
	_, err := hex.DecodeString(name)
	return err == nil
}

// deviceArtifactSuffixes are the device artifact kinds and their file
// extensions.
var deviceArtifactSuffixes = []struct{ kind, suffix string }{{ArtifactDeviceVideo, ".mp4"}, {ArtifactDeviceScreenshot, ".png"}, {ArtifactDeviceLog, ".txt"}}

// DeviceArtifactKind reports a device artifact kind.
func DeviceArtifactKind(kind string) bool {
	return kind == ArtifactDeviceVideo || kind == ArtifactDeviceScreenshot || kind == ArtifactDeviceLog
}

// DeviceArtifactName is the run archive name of a device artifact:
// device_video_<recording>_<seq>.mp4, device_screenshot_<recording>_<seq>.png
// or device_log_<recording>_<seq>.txt.
func DeviceArtifactName(kind, recording string, sequence int) (string, error) {
	if !ValidDeviceRecording(recording) || sequence <= 0 || sequence > 99999 {
		return "", fmt.Errorf("invalid device artifact identity")
	}
	for _, candidate := range deviceArtifactSuffixes {
		if candidate.kind == kind {
			return fmt.Sprintf("%s_%s_%05d%s", kind, recording, sequence, candidate.suffix), nil
		}
	}
	return "", fmt.Errorf("unknown device artifact kind %q", kind)
}

// ParseDeviceArtifactName reads a run archive device artifact name back.
func ParseDeviceArtifactName(name string) (kind, recording string, sequence int, ok bool) {
	for _, candidate := range deviceArtifactSuffixes {
		rest, found := strings.CutPrefix(name, candidate.kind+"_")
		if !found {
			continue
		}
		rest, suffixed := strings.CutSuffix(rest, candidate.suffix)
		if !suffixed || len(rest) != 32+1+5 || rest[32] != '_' {
			return "", "", 0, false
		}
		recording = rest[:32]
		var seq int
		if _, err := fmt.Sscanf(rest[33:], "%05d", &seq); err != nil || seq <= 0 || fmt.Sprintf("%05d", seq) != rest[33:] {
			return "", "", 0, false
		}
		if !ValidDeviceRecording(recording) {
			return "", "", 0, false
		}
		return candidate.kind, recording, seq, true
	}
	return "", "", 0, false
}

// DeviceArtifactContentType is the media type of a device artifact kind.
func DeviceArtifactContentType(kind string) string {
	switch kind {
	case ArtifactDeviceVideo:
		return "video/mp4"
	case ArtifactDeviceScreenshot:
		return "image/png"
	case ArtifactDeviceLog:
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}

// MaxDeviceArtifactBytes is the size limit of one artifact of a kind.
func MaxDeviceArtifactBytes(kind string) int64 {
	switch kind {
	case ArtifactDeviceScreenshot:
		return MaxDeviceScreenshotBytes
	case ArtifactDeviceLog:
		return MaxDeviceLogBytes
	}
	return MaxDeviceVideoSegmentBytes
}

// LooksLikeMP4 reports bytes that start an ISO base media file: a box size
// and the ftyp box type.
func LooksLikeMP4(head []byte) bool {
	return len(head) >= 8 && string(head[4:8]) == "ftyp"
}

// LooksLikePNG reports bytes that start a PNG file.
func LooksLikePNG(head []byte) bool {
	return len(head) >= 8 && string(head[:8]) == "\x89PNG\r\n\x1a\n"
}

// DeviceEvidenceSession is one device session's evidence as a run archive
// lists it: who ran it, its session record, the artifacts it kept and the
// ones it could not keep, by kind and reason.
type DeviceEvidenceSession struct {
	Recording string `json:"recording"`
	Group     string `json:"group,omitempty"`
	VUserID   int    `json:"vuser_id,omitempty"`
	// SourceIdentity is the generator archive the session came from (set by
	// the controller when it merges a distributed run).
	SourceIdentity string `json:"source_identity,omitempty"`
	// Record is the session record (deviceprovider.SessionRecord
	// Evidence) as the session's latest artifact carried it; readers clean
	// it again (deviceprovider.RecordFromEvidence).
	Record    map[string]any                `json:"record,omitempty"`
	Artifacts []DeviceEvidenceArtifactEntry `json:"artifacts,omitempty"`
	// Omitted counts the artifacts left out, by kind and reason.
	Omitted map[string]map[string]int64 `json:"omitted,omitempty"`
}

// DeviceEvidenceArtifactEntry is one kept artifact of a session.
type DeviceEvidenceArtifactEntry struct {
	Name             string                  `json:"name"`
	Kind             string                  `json:"kind"`
	Sequence         int                     `json:"sequence"`
	Bytes            int64                   `json:"bytes"`
	StartedAt        time.Time               `json:"started_at,omitzero"`
	EndedAt          time.Time               `json:"ended_at,omitzero"`
	Partial          bool                    `json:"partial,omitempty"`
	PartialReason    string                  `json:"partial_reason,omitempty"`
	Step             int                     `json:"step,omitempty"`
	Index            []DeviceVideoIndexEntry `json:"index,omitempty"`
	IndexTruncated   bool                    `json:"index_truncated,omitempty"`
	IndexApproximate bool                    `json:"index_approximate,omitempty"`
	IndexErrorMs     int64                   `json:"index_error_ms,omitempty"`
	// Log describes a device log (kind device_log).
	Log *DeviceLogInfo `json:"log,omitempty"`
}

// DeviceEvidenceLedger accumulates a run archive's device sessions from the
// artifacts handed to it. It is not safe for concurrent use.
type DeviceEvidenceLedger struct {
	Sessions []DeviceEvidenceSession
	// Omitted counts every omission by reason; Incomplete is set by any.
	Omitted    map[string]int64
	Incomplete bool
	// PixelsKeptAfterSecret records that the opt-in
	// keep_pixels_after_sensitive_input was used: a secret reached a
	// session's device and its pixels were kept because of the opt-in
	// (the run's provenance). Setting the opt-in alone does not set it.
	PixelsKeptAfterSecret bool
	// SessionsDropped counts sessions past MaxDeviceEvidenceSessionsPerRun.
	SessionsDropped int64
	// IndexEntries counts the step index entries kept across the run's
	// segments (bounded by MaxDeviceVideoIndexEntriesPerRun).
	IndexEntries int
}

func (l *DeviceEvidenceLedger) session(artifact DeviceArtifact) *DeviceEvidenceSession {
	recording := artifact.Recording
	if !ValidDeviceRecording(recording) {
		return nil
	}
	for i := range l.Sessions {
		if l.Sessions[i].Recording == recording {
			if len(artifact.Session) > 0 {
				l.Sessions[i].Record = artifact.Session
			}
			return &l.Sessions[i]
		}
	}
	if len(l.Sessions) >= MaxDeviceEvidenceSessionsPerRun {
		l.SessionsDropped++
		return nil
	}
	l.Sessions = append(l.Sessions, DeviceEvidenceSession{Recording: recording, Group: artifact.Group, VUserID: artifact.VUserID, Record: artifact.Session})
	return &l.Sessions[len(l.Sessions)-1]
}

// CanList reports whether the ledger can list an artifact of recording:
// its session is listed already, or there is room for another. An artifact
// it cannot list is not kept (DeviceEvidenceOmittedSessionLimit).
func (l *DeviceEvidenceLedger) CanList(recording string) bool {
	if !ValidDeviceRecording(recording) {
		return false
	}
	if len(l.Sessions) < MaxDeviceEvidenceSessionsPerRun {
		return true
	}
	for i := range l.Sessions {
		if l.Sessions[i].Recording == recording {
			return true
		}
	}
	return false
}

func (l *DeviceEvidenceLedger) notePixels(artifact DeviceArtifact) {
	if DevicePixelsKeptReason(artifact.PixelsKeptAfterSecret) {
		l.PixelsKeptAfterSecret = true
		return
	}
	optIn, _ := artifact.Session["pixels_opt_in"].(bool)
	kept, _ := artifact.Session["pixels_kept_despite"].(string)
	if optIn && DevicePixelsKeptReason(kept) {
		l.PixelsKeptAfterSecret = true
	}
}

// DevicePixelsKeptReason reports one of the reasons pixels are withheld
// (DevicePixelsWithheld*), which a session record also gives as the
// reason pixels were kept under the opt-in.
func DevicePixelsKeptReason(reason string) bool {
	return reason == DevicePixelsWithheldSecret || reason == DevicePixelsWithheldSecretCapability
}

// Omit counts an artifact left out for reason.
func (l *DeviceEvidenceLedger) Omit(artifact DeviceArtifact, reason string) {
	if reason == "" || len(reason) > 64 {
		reason = DeviceEvidenceOmittedInvalid
	}
	l.notePixels(artifact)
	l.Incomplete = true
	if l.Omitted == nil {
		l.Omitted = map[string]int64{}
	}
	l.Omitted[reason]++
	session := l.session(artifact)
	if session == nil {
		return
	}
	kind := artifact.Kind
	if !DeviceArtifactKind(kind) {
		kind = ArtifactDeviceVideo
	}
	if session.Omitted == nil {
		session.Omitted = map[string]map[string]int64{}
	}
	if session.Omitted[kind] == nil {
		session.Omitted[kind] = map[string]int64{}
	}
	session.Omitted[kind][reason]++
}

// Keep lists an artifact the archive kept under name.
func (l *DeviceEvidenceLedger) Keep(artifact DeviceArtifact, name string, bytes int64) {
	l.notePixels(artifact)
	session := l.session(artifact)
	if session == nil {
		return
	}
	index := artifact.Index
	if len(index) > MaxDeviceVideoIndexEntries {
		index = index[:MaxDeviceVideoIndexEntries]
		artifact.IndexTruncated = true
	}
	if room := max(0, MaxDeviceVideoIndexEntriesPerRun-l.IndexEntries); len(index) > room {
		// The run's index is full: the segment is kept, its later steps
		// are not placed.
		index = index[:room]
		artifact.IndexTruncated = true
		l.Incomplete = true
		if l.Omitted == nil {
			l.Omitted = map[string]int64{}
		}
		l.Omitted[DeviceEvidenceOmittedIndexLimit]++
	}
	l.IndexEntries += len(index)
	session.Artifacts = append(session.Artifacts, DeviceEvidenceArtifactEntry{
		Name: name, Kind: artifact.Kind, Sequence: artifact.Sequence, Bytes: bytes,
		StartedAt: artifact.StartedAt, EndedAt: artifact.EndedAt,
		Partial: artifact.Partial, PartialReason: artifact.PartialReason, Step: artifact.Step,
		Index: index, IndexTruncated: artifact.IndexTruncated, IndexApproximate: artifact.IndexApproximate,
		IndexErrorMs: artifact.IndexErrorMs, Log: artifact.Log,
	})
}

// Forget removes a kept artifact (its transfer or receipt failed later)
// and counts it under reason.
func (l *DeviceEvidenceLedger) Forget(name, reason string) {
	for i := range l.Sessions {
		session := &l.Sessions[i]
		for j, entry := range session.Artifacts {
			if entry.Name != name {
				continue
			}
			session.Artifacts = append(session.Artifacts[:j:j], session.Artifacts[j+1:]...)
			l.Omit(DeviceArtifact{Kind: entry.Kind, Recording: session.Recording}, reason)
			return
		}
	}
}

// DeviceEvidenceOmissionError is a run archive's refusal of a device
// artifact; the archive counted it under Reason.
type DeviceEvidenceOmissionError struct{ Reason string }

func (e *DeviceEvidenceOmissionError) Error() string {
	return "device evidence omitted from the run archive: " + e.Reason
}

// RunWide reports a refusal every later artifact of the run would get too:
// the run's artifact or byte limit, or no archive to keep it. The
// archive's room for optional evidence (archive_quota) is not one: it
// refused this artifact's size, and a smaller one may still fit.
func (e *DeviceEvidenceOmissionError) RunWide() bool {
	switch e.Reason {
	case DeviceEvidenceOmittedArtifactLimit, DeviceEvidenceOmittedRunBytes, DeviceEvidenceOmittedNoArchive:
		return true
	}
	return false
}

// DeviceEvidenceRunFull reports a sink error that is a run-wide refusal
// (DeviceEvidenceOmissionError.RunWide): the virtual user stops recording.
func DeviceEvidenceRunFull(err error) bool {
	var omitted *DeviceEvidenceOmissionError
	return errors.As(err, &omitted) && omitted.RunWide()
}

// DeviceEvidenceRefusal says what a sink's refusal of an artifact of kind
// stops for the virtual user that recorded it. stopAll: it records nothing
// more, after a run-wide refusal or a session_limit one (the archive lists
// no more sessions, so neither the refused session nor any renewal of it
// can be listed). stopVideo: it records no more video but still takes
// screenshots, after the archive's room for optional evidence
// (archive_quota) refused a video segment, as every later segment would be
// refused too; a refused screenshot stops nothing (screenshots are at most
// MaxDeviceScreenshotBytes, so a later one may still fit).
func DeviceEvidenceRefusal(err error, kind string) (stopAll, stopVideo bool) {
	var omitted *DeviceEvidenceOmissionError
	if !errors.As(err, &omitted) {
		return false, false
	}
	switch {
	case omitted.RunWide(), omitted.Reason == DeviceEvidenceOmittedSessionLimit:
		return true, false
	case omitted.Reason == DeviceEvidenceOmittedArchiveQuota && kind == ArtifactDeviceVideo:
		return false, true
	}
	return false, false
}

// DeviceEvidenceSessionsFile is the run archive sidecar that lists the
// device sessions, one JSON object (DeviceEvidenceSession) per line, with
// their artifacts and step indexes; the manifest keeps only its name,
// its integrity descriptor and the session count.
const DeviceEvidenceSessionsFile = "device_sessions.jsonl"

// MaxDeviceEvidenceSessionsFileBytes bounds the sidecar: the run's
// sessions and its index entries (MaxDeviceVideoIndexEntriesPerRun) at
// their bounded sizes fit well inside it.
const MaxDeviceEvidenceSessionsFileBytes = int64(64 << 20)

// WriteDeviceEvidenceSessions writes sessions as the sidecar's lines.
func WriteDeviceEvidenceSessions(w io.Writer, sessions []DeviceEvidenceSession) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	for _, session := range sessions {
		if err := encoder.Encode(session); err != nil {
			return err
		}
	}
	return nil
}

// ReadDeviceEvidenceSessions reads a sidecar strictly: at most
// MaxDeviceEvidenceSessionsPerRun sessions within
// MaxDeviceEvidenceSessionsFileBytes, each a well-formed session.
func ReadDeviceEvidenceSessions(r io.Reader) ([]DeviceEvidenceSession, error) {
	limited := &io.LimitedReader{R: r, N: MaxDeviceEvidenceSessionsFileBytes + 1}
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	var sessions []DeviceEvidenceSession
	for {
		var session DeviceEvidenceSession
		err := decoder.Decode(&session)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("device sessions sidecar is malformed: %w", err)
		}
		if limited.N <= 0 {
			return nil, errors.New("device sessions sidecar exceeds its size limit")
		}
		if len(sessions) >= MaxDeviceEvidenceSessionsPerRun || !ValidDeviceRecording(session.Recording) {
			return nil, errors.New("device sessions sidecar holds an invalid or extra session")
		}
		sessions = append(sessions, session)
	}
	if limited.N <= 0 {
		return nil, errors.New("device sessions sidecar exceeds its size limit")
	}
	return sessions, nil
}
