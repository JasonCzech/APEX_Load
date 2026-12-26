package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// What a run's mobile devices logged, filmed and photographed around the
// symptoms' onsets. The log lines are frozen with the analysis, because the
// files expire before it; video and screenshots stay in the archive and are
// only named. All of it is for the reader: it changes no score, and a device
// log may hold personal data, so its lines are for editors only.

const (
	// rcaDeviceLead is how far around an onset the devices are looked at, or as
	// far as the onset is uncertain.
	rcaDeviceLead = 30 * time.Second
	// maxRCADevices bounds the devices shown, and the others what is shown of
	// each.
	maxRCADevices           = 3
	maxRCADeviceLines       = 40
	maxRCADeviceBytes       = 8 << 10
	maxRCADeviceLineBytes   = 1 << 10
	maxRCADeviceScreenshots = 3
	// maxRCADeviceClockError is the largest error of a device's clock with which
	// its lines are placed. Less is allowed where the symptom's buckets are
	// narrower.
	maxRCADeviceClockError = 2 * time.Second
)

// rcaDeviceEvidence is the devices' part of a stored analysis.
type rcaDeviceEvidence struct {
	DeviceExcerpts []RCADeviceExcerpt `json:"device_excerpts,omitempty"`
	DeviceMedia    []RCADeviceMedia   `json:"device_media,omitempty"`
}

// RCADeviceMoment is a device's session and the anomaly it is shown for.
type RCADeviceMoment struct {
	Device  string `json:"device"`
	Group   string `json:"group,omitempty"`
	VUserID int    `json:"vuser_id"`
	// SessionKey names the VUser in the device session routes, and Recording
	// the device session.
	SessionKey string `json:"session_key"`
	Recording  string `json:"recording"`
	AnomalyID  string `json:"anomaly_id"`
}

// RCADeviceExcerpt is what one device log holds around an anomaly's onset,
// crashes and errors first where there was more than is kept. Times are on the
// load generator's clock.
type RCADeviceExcerpt struct {
	RCADeviceMoment
	// Log is the archived file, which expires before the excerpt.
	Log  string    `json:"log"`
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// ClockErrorMs is how far off the lines' times may be.
	ClockErrorMs int64              `json:"clock_error_ms"`
	Lines        []RCADeviceLogLine `json:"lines"`
	// OmittedLines is how many more lines the log has in that time. Incomplete
	// says that it does not hold all the device wrote then, so having none does
	// not say that there were none.
	OmittedLines int64 `json:"omitted_lines,omitempty"`
	Incomplete   bool  `json:"incomplete,omitempty"`
	// Digest identifies the lines as the analysis stored them.
	Digest string `json:"digest"`
}

// RCADeviceLogLine is a line of a device log, scrubbed as the archive holds it.
type RCADeviceLogLine struct {
	Line  int64      `json:"line"`
	At    *time.Time `json:"at,omitempty"`
	Level string     `json:"level,omitempty"`
	Text  string     `json:"text"`
	// App marks a line of the app under test, Crash one of a crash or
	// not-responding report, and Marker one that says where lines are missing.
	App    bool `json:"app,omitempty"`
	Crash  bool `json:"crash,omitempty"`
	Marker bool `json:"marker,omitempty"`
}

// RCADeviceMedia names a video at an anomaly's onset, or a screenshot near it.
type RCADeviceMedia struct {
	RCADeviceMoment
	Kind     string `json:"kind"`
	Artifact string `json:"artifact"`
	// At is the moment shown: OffsetMs into a video, or when the screenshot was
	// taken.
	At       time.Time `json:"at"`
	OffsetMs int64     `json:"offset_ms,omitempty"`
	// Step is the step it shows, in the session's order, and Action its name.
	Step   int    `json:"step,omitempty"`
	Action string `json:"action,omitempty"`
	// Approximate says that where the video began is estimated, and
	// OffsetErrorMs bounds the offset's error where that is known.
	Approximate   bool  `json:"approximate,omitempty"`
	OffsetErrorMs int64 `json:"offset_error_ms,omitempty"`
}

// forAgents is the excerpts for a reader that may be a model: any app on the
// device can write a log line, so each line's text loses what would hide or reorder
// it and sits inside the boundary that marks text of the system under test.
func forAgents(excerpts []RCADeviceExcerpt) []RCADeviceExcerpt {
	out := slices.Clone(excerpts)
	for i := range out {
		out[i].Lines = slices.Clone(out[i].Lines)
		for j := range out[i].Lines {
			out[i].Lines[j].Text = agentFenced(out[i].Lines[j].Text)
		}
	}
	return out
}

// agentFenced is text of the system under test inside the boundary that marks it.
func agentFenced(text string) string {
	return "<" + agentUntrustedTag + ">" + neutralizeAgentBoundary(stripAgentUnsafeRunes(text, false)) + "</" + agentUntrustedTag + ">"
}

// fenceAssessmentForAgents puts what an assessment quotes of others inside that
// boundary: the message of the first failure, and the titles of events, which
// anyone who can write to the monitored system may have worded. The assessment
// must be the caller's own.
func fenceAssessmentForAgents(a *rca.Assessment) {
	titles := func(refs []rca.EvidenceRef) {
		for i := range refs {
			if refs[i].Title != "" {
				refs[i].Title = agentFenced(refs[i].Title)
			}
		}
	}
	for i := range a.Anomalies {
		titles(a.Anomalies[i].Evidence)
		if first := a.Anomalies[i].FirstFailure; first != nil && first.Signature != "" {
			first.Signature = agentFenced(first.Signature)
		}
	}
	for i := range a.Hypotheses {
		titles(a.Hypotheses[i].Supporting)
		titles(a.Hypotheses[i].Contradicting)
	}
	for i := range a.Limitations {
		if a.Limitations[i].Code == rca.LimitationProviderEventsUnconnected {
			a.Limitations[i].Detail = agentFenced(a.Limitations[i].Detail)
		}
	}
}

// trim drops what the devices logged and showed, the last first, until fits
// reports true. It reports whether it cut.
func (e *rcaDeviceEvidence) trim(fits func() bool) bool {
	cut := false
	for !fits() && len(e.DeviceExcerpts) > 0 {
		e.DeviceExcerpts, cut = e.DeviceExcerpts[:len(e.DeviceExcerpts)-1], true
	}
	for !fits() && len(e.DeviceMedia) > 0 {
		e.DeviceMedia, cut = e.DeviceMedia[:len(e.DeviceMedia)-1], true
	}
	return cut
}

// withoutRCADeviceEvidence is a stored analysis for a run's dataset, which any
// viewer may export and the devices' files do not go with.
func withoutRCADeviceEvidence(payload []byte) json.RawMessage {
	raw := append(json.RawMessage(nil), payload...)
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields["device_excerpts"] == nil && fields["device_media"] == nil {
		return raw
	}
	delete(fields, "device_excerpts")
	delete(fields, "device_media")
	if body, err := json.Marshal(fields); err == nil {
		return body
	}
	return nil
}

// rcaDeviceEvidenceFor is a completed analysis's device evidence for whoever
// asks. restricted says that they may not read the devices' logs and files.
func (s *Server) rcaDeviceEvidenceFor(w http.ResponseWriter, r *http.Request, analysis *storage.RCAAnalysis) (device rcaDeviceEvidence, restricted bool) {
	if analysis.State != storage.RCAStateCompleted {
		return device, false
	}
	device = rcaAnalysisPayloadOf(analysis).rcaDeviceEvidence
	if len(device.DeviceExcerpts)+len(device.DeviceMedia) == 0 {
		return device, false
	}
	w.Header().Set("Cache-Control", "no-store")
	if !s.canDownloadBrowserHAR(r, analysis.ProjectID) {
		device.DeviceExcerpts, restricted = nil, true
	}
	return device, restricted
}

// attachRCADeviceEvidence adds the device evidence to an analysis's response,
// and whether its files are still served.
func (s *Server) attachRCADeviceEvidence(w http.ResponseWriter, r *http.Request, analysis *storage.RCAAnalysis, out *RCAAnalysisResponse) {
	device, restricted := s.rcaDeviceEvidenceFor(w, r, analysis)
	out.DeviceExcerpts, out.DeviceMedia, out.DeviceEvidenceRestricted = device.DeviceExcerpts, device.DeviceMedia, restricted
	if len(device.DeviceMedia) == 0 {
		return
	}
	archives := s.archiveDomainService()
	test, _ := archives.GetTestSummary(analysis.TestID)
	record, _ := archives.GetRunArchiveContext(r.Context(), analysis.TestID)
	expiresAt, known := deviceEvidenceExpiresAt(s.deviceEvidenceRetentionSettings(), test, record)
	if out.DeviceMediaExpired = deviceEvidenceExpired(expiresAt, known); known {
		out.DeviceMediaExpiresAt = &expiresAt
	}
}

// deviceMoment is a device and the anomaly it is looked at for.
type deviceMoment struct {
	device  string
	anomaly rca.Anomaly
}

// lead is how far around the onset the device is looked at.
func (m deviceMoment) lead() time.Duration { return max(rcaDeviceLead, m.anomaly.OnsetUncertainty) }

// rcaDeviceMoments lists the devices the assessment is about, each with the
// first anomaly that concerns it: the hypotheses' symptoms, the best ranked
// first, then the other symptoms, then changes of the device itself. Devices
// that changed themselves come before those that only ran what did. Anomalies
// that chance explains are left out.
func rcaDeviceMoments(a *rca.Assessment, runs []rca.GraphRun) []deviceMoment {
	byID, changed := map[string]rca.Anomaly{}, map[string]bool{}
	var symptoms, others []string
	for _, x := range a.Anomalies {
		if x.FDRRejected {
			continue
		}
		byID[x.ID] = x
		own := rca.DevicesOfSeries(x.Series, nil)
		for _, label := range own {
			changed[label] = true
		}
		if x.Role == rca.RoleSymptom {
			symptoms = append(symptoms, x.ID)
		} else if len(own) > 0 {
			others = append(others, x.ID)
		}
	}
	var ids []string
	for _, h := range a.Hypotheses {
		ids = append(ids, h.Symptoms...)
	}
	seen := map[string]bool{}
	var out []deviceMoment
	for _, id := range slices.Concat(ids, symptoms, others) {
		x, ok := byID[id]
		if !ok {
			continue
		}
		for _, label := range rca.DevicesOfSeries(x.Series, runs) {
			if !seen[label] {
				seen[label] = true
				out = append(out, deviceMoment{label, x})
			}
		}
	}
	slices.SortStableFunc(out, func(x, y deviceMoment) int {
		switch {
		case changed[x.device] == changed[y.device]:
			return 0
		case changed[x.device]:
			return -1
		}
		return 1
	})
	return out
}

// shownDevice is a device's VUser with the files it kept around the onset.
type shownDevice struct {
	deviceMoment
	group string
	vuser int
	files []deviceFile
}

type deviceFile struct {
	recording string
	protocol.DeviceEvidenceArtifactEntry
}

func (d shownDevice) of(recording string) RCADeviceMoment {
	return RCADeviceMoment{Device: d.device, Group: d.group, VUserID: d.vuser, SessionKey: DeviceSessionKey(d.group, d.vuser), Recording: recording, AnomalyID: d.anomaly.ID}
}

// rcaShownDevices are the first devices that kept a file of their moment.
func rcaShownDevices(moments []deviceMoment, sessions []protocol.DeviceEvidenceSession) []shownDevice {
	var out []shownDevice
	for _, m := range moments {
		from, to := m.anomaly.Onset.Add(-m.lead()), m.anomaly.Onset.Add(m.lead())
		var found []shownDevice
		for _, session := range sessions {
			label, _ := session.Record["device_label"].(string)
			if label == "" || protocol.DeviceSummaryLabel(label) != m.device {
				continue
			}
			var files []deviceFile
			for _, entry := range session.Artifacts {
				kind, recording, _, ok := protocol.ParseDeviceArtifactName(entry.Name)
				if !ok || kind != entry.Kind || recording != session.Recording || entry.StartedAt.IsZero() || entry.StartedAt.After(to) || entry.StartedAt.Before(from) && entry.EndedAt.Before(from) {
					continue
				}
				files = append(files, deviceFile{recording, entry})
			}
			if len(files) == 0 {
				continue
			}
			i := slices.IndexFunc(found, func(d shownDevice) bool { return d.group == session.Group && d.vuser == session.VUserID })
			if i < 0 {
				i, found = len(found), append(found, shownDevice{deviceMoment: m, group: session.Group, vuser: session.VUserID})
			}
			found[i].files = append(found[i].files, files...)
		}
		slices.SortFunc(found, func(x, y shownDevice) int {
			return cmp.Or(cmp.Compare(x.group, y.group), cmp.Compare(x.vuser, y.vuser))
		})
		for _, d := range found {
			slices.SortStableFunc(d.files, func(x, y deviceFile) int {
				return cmp.Or(x.StartedAt.Compare(y.StartedAt), cmp.Compare(x.Name, y.Name))
			})
			if out = append(out, d); len(out) == maxRCADevices {
				return out
			}
		}
	}
	return out
}

// media are the video that shows the onset, or comes nearest to it, and the
// screenshots nearest to it.
func (d shownDevice) media() []RCADeviceMedia {
	onset := d.anomaly.Onset
	var out []RCADeviceMedia
	var video *RCADeviceMedia
	var shots []RCADeviceMedia
	apart := func(m RCADeviceMedia) time.Duration { return m.At.Sub(onset).Abs() }
	for _, f := range d.files {
		m := RCADeviceMedia{RCADeviceMoment: d.of(f.recording), Kind: f.Kind, Artifact: f.Name, At: f.StartedAt.UTC(), Step: f.Step}
		switch f.Kind {
		case protocol.ArtifactDeviceVideo:
			offset := min(max(onset.Sub(f.StartedAt), 0), max(f.EndedAt.Sub(f.StartedAt), 0))
			m.At, m.OffsetMs, m.Approximate, m.OffsetErrorMs = f.StartedAt.Add(offset).UTC(), offset.Milliseconds(), f.IndexApproximate, max(f.IndexErrorMs, 0)
			for _, step := range f.Index {
				if step.OffsetMs <= m.OffsetMs {
					m.Step, m.Action = step.Step, step.Action
				}
			}
			if video == nil || apart(m) < apart(*video) {
				video = &m
			}
		case protocol.ArtifactDeviceScreenshot:
			shots = append(shots, m)
		}
	}
	if video != nil {
		out = append(out, *video)
	}
	slices.SortStableFunc(shots, func(x, y RCADeviceMedia) int { return cmp.Compare(apart(x), apart(y)) })
	shots = shots[:min(len(shots), maxRCADeviceScreenshots)]
	slices.SortStableFunc(shots, func(x, y RCADeviceMedia) int { return x.At.Compare(y.At) })
	return append(out, shots...)
}

// deviceClockFault is why a log's lines cannot be placed on the run's timeline,
// for a symptom found in buckets of a width; "" when they can.
func deviceClockFault(info *protocol.DeviceLogInfo, bucket time.Duration) string {
	allowed := maxRCADeviceClockError
	if bucket > 0 {
		allowed = min(allowed, bucket)
	}
	switch {
	case info == nil || !info.Known():
		return rca.LimitationDeviceClockUnknown
	case info.ErrorMs > allowed.Milliseconds():
		return rca.LimitationDeviceClockErrorLarge
	}
	return ""
}

// excerptLine is a line that may be kept, and how far from the onset it is.
type excerptLine struct {
	log   int
	apart time.Duration
	RCADeviceLogLine
}

// rank orders lines by what they tell: crashes and gaps, then errors, then the
// rest, the app's own first in each.
func (l excerptLine) rank() int {
	rank := 4
	switch {
	case l.Crash || l.Marker:
		rank = 0
	case l.Level == "E" || l.Level == "F":
		rank = 2
	}
	if !l.App {
		rank++
	}
	return rank
}

// keepExcerptLines keeps the lines that tell most, the nearest to the onset
// first among equals, within a device's bounds.
func keepExcerptLines(lines []excerptLine) []excerptLine {
	slices.SortStableFunc(lines, func(x, y excerptLine) int {
		return cmp.Or(cmp.Compare(x.rank(), y.rank()), cmp.Compare(x.apart, y.apart), cmp.Compare(x.log, y.log), cmp.Compare(x.Line, y.Line))
	})
	size := 0
	for i, l := range lines {
		if size += len(l.Text); i == maxRCADeviceLines || size > maxRCADeviceBytes {
			return lines[:i]
		}
	}
	return lines
}

func boundExcerptText(text string) string {
	const mark = " …"
	if len(text) <= maxRCADeviceLineBytes {
		return text
	}
	cut := maxRCADeviceLineBytes - len(mark)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + mark
}

// readRCADeviceEvidence takes what the devices the assessment is about logged
// and showed around their symptoms. What it cannot take, its limitations say:
// only a cancelled ctx is an error.
func (s *Server) readRCADeviceEvidence(ctx context.Context, testID string, evidence *rcaAnalysisEvidence, a *rca.Assessment) (rcaDeviceEvidence, []rca.Limitation, error) {
	var out rcaDeviceEvidence
	if !evidence.deviceFiles {
		return out, nil, nil
	}
	moments := rcaDeviceMoments(a, evidence.input.Graph.Runs)
	if len(moments) == 0 {
		return out, nil, nil
	}
	unreadable := []rca.Limitation{{Code: rca.LimitationDeviceLogUnreadable, Detail: "the list of what the run's devices logged and showed could not be read"}}
	readCtx, cancel := context.WithTimeout(ctx, configuredArchiveMaterializationTimeout())
	defer cancel()
	archives := s.archiveDomainService()
	test, _ := archives.GetTestSummary(testID)
	record, ok := archives.GetRunArchiveContext(readCtx, testID)
	if !ok {
		return out, unreadable, ctx.Err()
	}
	lease, err := acquireArchiveMaterialized(readCtx, record)
	if err != nil {
		return out, unreadable, ctx.Err()
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return out, unreadable, ctx.Err()
	}
	sessions, err := readDeviceEvidenceSidecar(record.ArchivePath, manifest.DeviceEvidenceFile)
	if err != nil {
		return out, unreadable, ctx.Err()
	}
	reader := rcaDeviceLogReader{s: s, record: record, lease: lease, manifest: manifest, faults: map[string][]string{}, omitted: map[string]bool{}}
	expiresAt, known := deviceEvidenceExpiresAt(s.deviceEvidenceRetentionSettings(), test, record)
	reader.expired = deviceEvidenceExpired(expiresAt, known)
	reader.missing(moments, sessions)
	for _, d := range rcaShownDevices(moments, sessions) {
		bucket := time.Duration(0)
		if i := slices.IndexFunc(evidence.input.Detection.Series, func(s rca.Series) bool { return s.ID == d.anomaly.Series }); i >= 0 {
			bucket = evidence.input.Detection.Series[i].BucketAt(d.anomaly.Onset)
		}
		excerpts := reader.read(readCtx, d, bucket)
		if err := ctx.Err(); err != nil {
			return rcaDeviceEvidence{}, nil, err
		}
		out.DeviceExcerpts = append(out.DeviceExcerpts, excerpts...)
		out.DeviceMedia = append(out.DeviceMedia, d.media()...)
	}
	return out, reader.limitations(), nil
}

// rcaDeviceLogReader reads excerpts of an archive's device logs, whose lease
// its caller holds, and keeps the devices whose log had a fault, by limitation.
type rcaDeviceLogReader struct {
	s        *Server
	record   *storage.RunArchiveRecord
	lease    *archiveMaterializationLease
	manifest *RunArchiveManifest
	expired  bool
	faults   map[string][]string
	// omitted is why logs that were asked for were not archived.
	omitted map[string]bool
}

func (l *rcaDeviceLogReader) fault(code, device string) {
	if !slices.Contains(l.faults[code], device) {
		l.faults[code] = append(l.faults[code], device)
	}
}

// missing notes the devices no log of which covers any of their moment, though
// one was asked for: it was not archived, or ended before or began after it.
func (l *rcaDeviceLogReader) missing(moments []deviceMoment, sessions []protocol.DeviceEvidenceSession) {
	for _, m := range moments {
		from, to := m.anomaly.Onset.Add(-m.lead()), m.anomaly.Onset.Add(m.lead())
		var elsewhere, covered bool
		reasons := map[string]bool{}
		for _, session := range sessions {
			label, _ := session.Record["device_label"].(string)
			if label == "" || protocol.DeviceSummaryLabel(label) != m.device {
				continue
			}
			for _, entry := range session.Artifacts {
				if entry.Kind == protocol.ArtifactDeviceLog {
					elsewhere = true
					covered = covered || !entry.StartedAt.After(to) && !entry.EndedAt.Before(from)
				}
			}
			for reason, n := range session.Omitted[protocol.ArtifactDeviceLog] {
				if n > 0 {
					reasons[reason] = true
				}
			}
		}
		switch {
		case covered:
		case reasons[protocol.DeviceEvidenceOmittedRetention]:
			l.fault(rca.LimitationDeviceLogExpired, m.device)
		case len(reasons) > 0:
			l.fault(rca.LimitationDeviceLogOmitted, m.device)
			maps.Copy(l.omitted, reasons)
		case elsewhere:
			l.fault(rca.LimitationDeviceLogTruncated, m.device)
		}
	}
}

// covers reports whether a log was read through all of a time, or of the part of
// it that the run lasted.
func (l *rcaDeviceLogReader) covers(f deviceFile, from, to time.Time) bool {
	if started := archiveRunStarted(l.manifest); started.After(from) {
		from = started
	}
	if ended := l.manifest.CompletedAt; !ended.IsZero() && ended.Before(to) {
		to = ended
	}
	return !f.StartedAt.After(from) && !f.EndedAt.Before(to)
}

// read takes a device's excerpts, one per log it kept around the onset.
func (l *rcaDeviceLogReader) read(ctx context.Context, d shownDevice, bucket time.Duration) []RCADeviceExcerpt {
	var out []RCADeviceExcerpt
	var kept []excerptLine
	var found []int64
	for _, f := range d.files {
		if f.Kind != protocol.ArtifactDeviceLog {
			continue
		}
		info := cleanDeviceLogInfo(f.Kind, f.Log)
		code := deviceClockFault(info, bucket)
		if l.expired {
			code = rca.LimitationDeviceLogExpired
		}
		if code != "" {
			l.fault(code, d.device)
			continue
		}
		reach := d.lead() + time.Duration(info.ErrorMs)*time.Millisecond
		excerpt := RCADeviceExcerpt{RCADeviceMoment: d.of(f.recording), Log: f.Name, From: d.anomaly.Onset.Add(-reach).UTC(), To: d.anomaly.Onset.Add(reach).UTC(), ClockErrorMs: info.ErrorMs, Lines: []RCADeviceLogLine{}}
		lines, n, incomplete, code := l.lines(ctx, f, *info, excerpt.From, excerpt.To, d.anomaly.Onset, len(out))
		if code != "" {
			l.fault(code, d.device)
			continue
		}
		if excerpt.Incomplete = incomplete || !l.covers(f, excerpt.From, excerpt.To); excerpt.Incomplete {
			l.fault(rca.LimitationDeviceLogTruncated, d.device)
		}
		out, kept, found = append(out, excerpt), append(kept, lines...), append(found, n)
	}
	for _, line := range keepExcerptLines(kept) {
		out[line.log].Lines = append(out[line.log].Lines, line.RCADeviceLogLine)
	}
	for i := range out {
		lines := out[i].Lines
		slices.SortFunc(lines, func(x, y RCADeviceLogLine) int { return cmp.Compare(x.Line, y.Line) })
		out[i].OmittedLines = found[i] - int64(len(lines))
		body, _ := json.Marshal(lines)
		sum := sha256.Sum256(body)
		out[i].Digest = hex.EncodeToString(sum[:])
	}
	return out
}

// lines reads a log's lines between two times, keeping those that tell most,
// and counts them all. incomplete says that some the device wrote are missing.
// It returns a limitation's code when it cannot.
func (l *rcaDeviceLogReader) lines(ctx context.Context, f deviceFile, info protocol.DeviceLogInfo, from, to, onset time.Time, log int) (kept []excerptLine, total int64, incomplete bool, code string) {
	i := slices.IndexFunc(l.manifest.DeviceArtifacts, func(a RunArchiveEvidenceArtifact) bool { return a.Name == f.Name })
	if i < 0 || !validDeclaredDeviceArtifact(l.manifest.DeviceArtifacts[i]) {
		return nil, 0, false, rca.LimitationDeviceLogUnreadable
	}
	declared := l.manifest.DeviceArtifacts[i]
	file, _, problem := openDeviceArtifact(ctx, l.record, l.lease, l.manifest, declared)
	if problem != nil {
		return nil, 0, false, rca.LimitationDeviceLogUnreadable
	}
	defer file.Close()
	bounds := deviceLogPlausibleBounds(deviceLogRef{StartedAt: f.StartedAt, EndedAt: f.EndedAt, Info: &info})
	index, err := cachedDeviceLogIndex(ctx, l.s.archiveReadCaches().deviceLogIndexes, l.record, declared, info, bounds)
	if err != nil {
		return nil, 0, false, rca.LimitationDeviceLogUnreadable
	}
	if !index.Timed {
		return nil, 0, false, rca.LimitationDeviceClockUnknown
	}
	fromAt, toAt := from.UnixMilli(), to.UnixMilli()
	page := deviceLogQuery{fromAt: &fromAt, toAt: &toAt, cursor: 1, limit: maxDeviceLogPageRows}
	near := max(onset.Sub(from), to.Sub(onset))
	for {
		var rows DeviceSessionLog
		if err := scanDeviceLogPage(ctx, file, index, info, bounds, page, time.Time{}, &rows); err != nil {
			return nil, 0, false, rca.LimitationDeviceLogUnreadable
		}
		for _, row := range rows.Rows {
			// A line without a time is as near as the one before it.
			if row.At != nil {
				near = row.At.Sub(onset).Abs()
			}
			total++
			incomplete = incomplete || row.Marker
			kept = append(kept, excerptLine{log: log, apart: near, RCADeviceLogLine: RCADeviceLogLine{Line: row.Line, At: row.At, Level: row.Level, Text: boundExcerptText(row.Text), App: row.App, Crash: row.Crash, Marker: row.Marker}})
		}
		kept = keepExcerptLines(kept)
		next, err := strconv.ParseInt(rows.NextCursor, 10, 64)
		if err != nil {
			return kept, total, incomplete, ""
		}
		page.cursor = next
	}
}

// limitations say which devices' logs are not shown, or not whole, and why.
func (l *rcaDeviceLogReader) limitations() []rca.Limitation {
	var out []rca.Limitation
	for _, x := range []struct{ code, text string }{
		{rca.LimitationDeviceClockUnknown, "the log of %s is not shown around the symptom: the device's clock was not compared with the run's, so its lines cannot be placed"},
		{rca.LimitationDeviceClockErrorLarge, "the log of %s is not shown around the symptom: the device's clock is known less closely than the symptom's onset needs, which is to 2 s or the width of its buckets"},
		{rca.LimitationDeviceLogExpired, "the log of %s was past its retention when the run was analyzed"},
		{rca.LimitationDeviceLogUnreadable, "the log of %s could not be read"},
		{rca.LimitationDeviceLogTruncated, "the log of %s does not hold every line the device wrote around the symptom, so a crash or an error may be missing"},
		{rca.LimitationDeviceLogOmitted, "the log of %s was asked for and not archived (" + strings.Join(slices.Sorted(maps.Keys(l.omitted)), ", ") + "), so a crash or an error around the symptom may be missing"},
	} {
		if devices := l.faults[x.code]; len(devices) > 0 {
			out = append(out, rca.Limitation{Code: x.code, Detail: strings.Replace(x.text, "%s", namedSome(devices), 1)})
		}
	}
	return out
}
