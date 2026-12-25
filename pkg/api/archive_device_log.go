package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Device session logs (MP4.3): a device observer VUser's whole device log,
// kept scrubbed in the run archive as a device artifact
// (device_log_<recording>_<seq>.txt) when config.appium.evidence.device_log
// was on. The route reads one log a page at a time: it never loads the
// whole file, but seeks through a sparse line index built once per file
// and cached, and filters by time window, level, text and the app's
// process. A device log can hold personal data, so the route needs editor
// access, as downloading the file does (the device artifact route), and
// stops serving at the device evidence retention.

const (
	// deviceSessionLogVersion is the log response's version.
	deviceSessionLogVersion = 1
	// deviceLogIndexBlockLines is the index's spacing: one byte offset per
	// this many lines.
	deviceLogIndexBlockLines = 512
	// defaultDeviceLogPageRows and maxDeviceLogPageRows bound a page.
	defaultDeviceLogPageRows = 500
	maxDeviceLogPageRows     = 2000
	// maxDeviceLogPageBytes bounds a page's line text; a page that reaches
	// it ends early with a cursor.
	maxDeviceLogPageBytes = 2 << 20
	// maxDeviceLogLineBytes bounds one line read back (the writer cuts
	// lines at 16 KiB); a longer one is cut.
	maxDeviceLogLineBytes = 64 << 10
	// maxDeviceLogQueryBytes bounds the text filter.
	maxDeviceLogQueryBytes = 256
	// maxDeviceLogCrashes bounds the crash lines the index lists.
	maxDeviceLogCrashes = 200
	// maxDeviceLogAppPIDs bounds the app process ids the index keeps.
	maxDeviceLogAppPIDs = 256
	// maxDeviceLogANRApps bounds the apps whose last listed not-responding
	// time the index keeps.
	maxDeviceLogANRApps = 64
	// maxDeviceLogCrashTextRunes bounds a crash line's text in the list.
	maxDeviceLogCrashTextRunes = 240
	// deviceLogWindowOverrun is how far past to_ms a page keeps scanning
	// before it takes the window as over: a device log is close to time
	// order, not strictly in it (its buffers interleave).
	deviceLogWindowOverrun = time.Minute
	// deviceLogWindowOverrunLines is how many timed lines in a row must be
	// past the window's overrun before the page ends: one line with an
	// outlying time (a reset clock) does not end it.
	deviceLogWindowOverrunLines = 64
	// deviceLogPlausibleMargin is how far before its start or after its end
	// a log's line time may be and still be placed: a time farther out (a
	// device clock reset, a date the nearest-year rule put in another year)
	// is an outlier, shown unplaced.
	deviceLogPlausibleMargin = 10 * time.Minute
	// maxDeviceLogRunOffsetMs bounds from_ms and to_ms (a year).
	maxDeviceLogRunOffsetMs = int64(366 * 24 * time.Hour / time.Millisecond)
	// maxDeviceLogInstantMs bounds from_at and to_at (Unix ms, year 2200).
	maxDeviceLogInstantMs = int64(7258118400000)
)

// maxDeviceLogScanBytes bounds the file bytes one page reads; a filter that
// matches little ends its page there, with a cursor (partial). A variable
// so a test can lower it.
var maxDeviceLogScanBytes int64 = 8 << 20

// Device log caches: an archive's log catalog (which logs each session
// has) and each log's line index, keyed under the report cache key so
// forgetRunArchiveCache drops a run's entries.
const (
	deviceLogCatalogCacheEntries = 16
	deviceLogCatalogCacheBytes   = int64(8 << 20)
	deviceLogIndexCacheEntries   = 32
	deviceLogIndexCacheBytes     = int64(16 << 20)
)

var errDeviceLogNotFound = errors.New("device log not found in archive")

func newDeviceLogCatalogCache() *boundedArchiveCache[deviceLogCatalog] {
	return newWeightedBoundedArchiveCache(deviceLogCatalogCacheEntries, deviceLogCatalogCacheBytes, archiveJSONWeight[deviceLogCatalog])
}

func newDeviceLogIndexCache() *boundedArchiveCache[deviceLogIndex] {
	return newWeightedBoundedArchiveCache(deviceLogIndexCacheEntries, deviceLogIndexCacheBytes, archiveJSONWeight[deviceLogIndex])
}

// DeviceSessionLog is one page of a device observer VUser's device log.
type DeviceSessionLog struct {
	Version    int    `json:"version"`
	TestID     string `json:"test_id"`
	SessionKey string `json:"session_key"`
	Group      string `json:"group"`
	VUserID    int    `json:"vuser_id"`
	// Log is the log read; Logs are all the VUser's logs (one per device
	// session, more after a renewal), in the order they started.
	Log  DeviceLogFile   `json:"log"`
	Logs []DeviceLogFile `json:"logs"`
	// Clock names the clock at and run_offset_ms are on: the generator's,
	// the clock the steps and the load metrics use. Linkable says the log's
	// times could be placed on it (a measured device clock offset and lines
	// with times); without it rows carry no at and the timeline is not
	// linked.
	Clock        string         `json:"clock"`
	Linkable     bool           `json:"linkable"`
	RunStartedAt time.Time      `json:"run_started_at,omitzero"`
	Rows         []DeviceLogRow `json:"rows"`
	// TotalLines counts the file's lines; ScannedLines the lines this page
	// read. NextCursor continues the page (absent at the end); Partial says
	// the page stopped at its read bound before it filled.
	TotalLines   int64  `json:"total_lines"`
	ScannedLines int64  `json:"scanned_lines"`
	NextCursor   string `json:"next_cursor,omitempty"`
	Partial      bool   `json:"partial,omitempty"`
	// Crashes are the log's crash and not-responding lines (for the jump
	// menu), at most maxDeviceLogCrashes; CrashesTruncated says there were
	// more.
	Crashes          []DeviceLogCrashLine `json:"crashes"`
	CrashesTruncated bool                 `json:"crashes_truncated,omitempty"`
	// Notes say why a filter could not apply as asked (a time window on a
	// log that cannot be linked, the app filter with no app process found).
	Notes []string `json:"notes,omitempty"`
}

// DeviceLogFile is one kept device log of a session.
type DeviceLogFile struct {
	// Index is the log's place among the VUser's logs, from 1 (the route's
	// log parameter).
	Index     int                     `json:"index"`
	Name      string                  `json:"name"`
	Recording string                  `json:"recording"`
	Sequence  int                     `json:"sequence"`
	Bytes     int64                   `json:"bytes"`
	StartedAt time.Time               `json:"started_at,omitzero"`
	EndedAt   time.Time               `json:"ended_at,omitzero"`
	Info      *protocol.DeviceLogInfo `json:"info,omitempty"`
}

// DeviceLogRow is one line of a device log: its text as kept (scrubbed),
// and what its platform's format says of it.
type DeviceLogRow struct {
	// Line is the line's number in the file, from 1.
	Line int64  `json:"line"`
	Text string `json:"text"`
	// DeviceTime is the line's time on the device, with the device's UTC
	// offset (absent when the line has no time or the log no clock).
	DeviceTime string `json:"device_time,omitempty"`
	// LocalTime is the line's own device-local time as it wrote it
	// ("12-20 10:26:01.123", no year or zone), given when the line has a
	// time but the log cannot place it (no device clock offset, or an
	// outlying time).
	LocalTime string `json:"local_time,omitempty"`
	// At is the line's time on the generator clock and RunOffsetMs the same
	// from the run's start (absent when the log cannot be linked).
	At          *time.Time `json:"at,omitempty"`
	RunOffsetMs *int64     `json:"run_offset_ms,omitempty"`
	// Level is one of V, D, I, W, E, F; absent for a line in no known
	// format (shown raw).
	Level string `json:"level,omitempty"`
	PID   string `json:"pid,omitempty"`
	TID   string `json:"tid,omitempty"`
	Tag   string `json:"tag,omitempty"`
	// App marks a line of the watched app's process; Crash a line of a
	// crash or not-responding report; Marker a line the log's writer added
	// (where the size bound left lines out, or where the log could not be
	// read for a while).
	App    bool `json:"app,omitempty"`
	Crash  bool `json:"crash,omitempty"`
	Marker bool `json:"marker,omitempty"`
}

// DeviceLogCrashLine is a line that starts a crash or not-responding
// report: a Java fatal exception, a native fatal signal, an ANR.
type DeviceLogCrashLine struct {
	Line        int64      `json:"line"`
	Kind        string     `json:"kind"`
	Process     string     `json:"process,omitempty"`
	App         bool       `json:"app,omitempty"`
	Text        string     `json:"text"`
	At          *time.Time `json:"at,omitempty"`
	RunOffsetMs *int64     `json:"run_offset_ms,omitempty"`
}

// deviceLogCatalog lists an archive's device logs by session.
type deviceLogCatalog struct {
	Sessions map[string][]deviceLogRef `json:"sessions"`
}

type deviceLogRef struct {
	Name      string                  `json:"name"`
	Recording string                  `json:"recording"`
	Sequence  int                     `json:"sequence"`
	Bytes     int64                   `json:"bytes"`
	StartedAt time.Time               `json:"started_at,omitzero"`
	EndedAt   time.Time               `json:"ended_at,omitzero"`
	Info      *protocol.DeviceLogInfo `json:"info,omitempty"`
}

func deviceLogCatalogKey(group string, vuser int) string {
	return strconv.Itoa(vuser) + "\x00" + group
}

// deviceLogIndex is a device log's sparse line index: the byte offset of
// every deviceLogIndexBlockLines-th line, with the latest generator time
// seen up to each block (for a time window's seek), the crash lines and
// the app's process ids.
type deviceLogIndex struct {
	Lines  int64            `json:"lines"`
	Blocks []deviceLogBlock `json:"blocks"`
	// Timed: a line's time could be placed on the generator clock.
	Timed            bool                 `json:"timed"`
	Crashes          []DeviceLogCrashLine `json:"crashes"`
	CrashesTruncated bool                 `json:"crashes_truncated,omitempty"`
	AppPIDs          []string             `json:"app_pids,omitempty"`
}

// deviceLogBlock starts at line i*deviceLogIndexBlockLines+1.
type deviceLogBlock struct {
	// Offset is the block's first byte; PrevAtMs is the generator time (Unix
	// ms) of the last timed line before it and MaxAtMs the latest through
	// its end (math.MinInt64: none yet).
	Offset   int64 `json:"o"`
	PrevAtMs int64 `json:"p"`
	MaxAtMs  int64 `json:"m"`
}

// deviceLogQuery is a page request.
type deviceLogQuery struct {
	logIndex int
	// logName picks the log by its artifact name instead of its place.
	logName string
	fromMs  *int64
	toMs    *int64
	// fromAt and toAt are an absolute window (Unix ms, generator clock).
	fromAt *int64
	toAt   *int64
	// includeLine is a line every filter but the page range lets through
	// (a crash the viewer jumps to).
	includeLine int64
	minLevel    int
	query       string
	appOnly     bool
	cursor      int64
	limit       int
	levelGiven  bool
}

// deviceLogLevelRank orders the levels; a line with none ranks -1.
func deviceLogLevelRank(level string) int {
	switch level {
	case "V":
		return 0
	case "D":
		return 1
	case "I":
		return 2
	case "W":
		return 3
	case "E":
		return 4
	case "F":
		return 5
	}
	return -1
}

// parseDeviceLogLevel reads the level parameter: a logcat letter or a
// level name.
func parseDeviceLogLevel(raw string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "v", "verbose":
		return 0, true
	case "d", "debug":
		return 1, true
	case "i", "info":
		return 2, true
	case "w", "warn", "warning":
		return 3, true
	case "e", "error":
		return 4, true
	case "f", "fatal", "a", "assert":
		return 5, true
	}
	return 0, false
}

// parseDeviceLogQuery reads the page parameters; a malformed one is a 400.
func parseDeviceLogQuery(r *http.Request) (deviceLogQuery, string) {
	query := r.URL.Query()
	page := deviceLogQuery{logIndex: 1, limit: defaultDeviceLogPageRows, cursor: 1}
	parseInt := func(raw string, lo, hi int64) (int64, bool) {
		if raw == "" || len(raw) > 20 {
			return 0, false
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		return n, err == nil && n >= lo && n <= hi
	}
	// parseSmall reads a value that becomes an int: parsed at 32 bits so the
	// conversion can never truncate, then held to [lo, hi].
	parseSmall := func(raw string, lo, hi int) (int, bool) {
		if raw == "" || len(raw) > 10 {
			return 0, false
		}
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < int64(lo) || n > int64(hi) {
			return 0, false
		}
		return int(n), true
	}
	if query.Has("log") {
		raw := query.Get("log")
		if n, valid := parseSmall(raw, 1, protocol.MaxDeviceArtifactsPerRun); valid && strings.Trim(raw, "0123456789") == "" {
			page.logIndex = n
		} else if kind, _, _, ok := protocol.ParseDeviceArtifactName(raw); ok && kind == protocol.ArtifactDeviceLog {
			page.logName = raw
		} else {
			return page, "invalid log: a log's number, from 1, or its name"
		}
	}
	if query.Has("from_ms") {
		n, valid := parseInt(query.Get("from_ms"), -maxDeviceLogRunOffsetMs, maxDeviceLogRunOffsetMs)
		if !valid {
			return page, "invalid from_ms: milliseconds from the run's start"
		}
		page.fromMs = &n
	}
	if query.Has("to_ms") {
		n, valid := parseInt(query.Get("to_ms"), -maxDeviceLogRunOffsetMs, maxDeviceLogRunOffsetMs)
		if !valid {
			return page, "invalid to_ms: milliseconds from the run's start"
		}
		page.toMs = &n
	}
	if page.fromMs != nil && page.toMs != nil && *page.toMs < *page.fromMs {
		return page, "invalid to_ms: before from_ms"
	}
	if query.Has("from_at") {
		n, valid := parseInt(query.Get("from_at"), 0, maxDeviceLogInstantMs)
		if !valid || page.fromMs != nil {
			return page, "invalid from_at: Unix milliseconds on the generator clock, not with from_ms"
		}
		page.fromAt = &n
	}
	if query.Has("to_at") {
		n, valid := parseInt(query.Get("to_at"), 0, maxDeviceLogInstantMs)
		if !valid || page.toMs != nil {
			return page, "invalid to_at: Unix milliseconds on the generator clock, not with to_ms"
		}
		page.toAt = &n
	}
	if page.fromAt != nil && page.toAt != nil && *page.toAt < *page.fromAt {
		return page, "invalid to_at: before from_at"
	}
	if raw := query.Get("include_line"); raw != "" {
		n, valid := parseInt(raw, 1, math.MaxInt64/2)
		if !valid || strings.Trim(raw, "0123456789") != "" {
			return page, "invalid include_line: a line number, from 1"
		}
		page.includeLine = n
	}
	if raw := query.Get("level"); raw != "" {
		rank, valid := parseDeviceLogLevel(raw)
		if !valid {
			return page, "invalid level: one of verbose, debug, info, warn, error, fatal"
		}
		page.minLevel, page.levelGiven = rank, rank > 0
	}
	if raw := query.Get("q"); raw != "" {
		if len(raw) > maxDeviceLogQueryBytes || !utf8.ValidString(raw) {
			return page, "invalid q: at most 256 bytes of text"
		}
		page.query = strings.ToLower(raw)
	}
	if raw := query.Get("app_only"); raw != "" {
		on, err := strconv.ParseBool(raw)
		if err != nil {
			return page, "invalid app_only: true or false"
		}
		page.appOnly = on
	}
	if raw := query.Get("cursor"); raw != "" {
		n, valid := parseInt(raw, 1, math.MaxInt64/2)
		if !valid || strings.Trim(raw, "0123456789") != "" {
			return page, "invalid cursor"
		}
		page.cursor = n
	}
	if raw := query.Get("limit"); raw != "" {
		n, valid := parseSmall(raw, 1, maxDeviceLogPageRows)
		if !valid {
			return page, "invalid limit: from 1 to 2000"
		}
		page.limit = n
	}
	return page, ""
}

// handleGetRunArchiveDeviceSessionLog returns one page of a device observer
// VUser's device log (editor access): rows for the run report's log viewer.
// It is admitted like an archive drill-down: per-caller shares, then the
// load slots a run's drill-downs share.
func (s *Server) handleGetRunArchiveDeviceSessionLog(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("session")
	group, vuser, ok := parseDeviceSessionKey(key)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid device session key")
		return
	}
	page, problem := parseDeviceLogQuery(r)
	if problem != "" {
		writeError(w, http.StatusBadRequest, problem)
		return
	}
	// Retention is judged before the archive is materialized (as the
	// download route does): an expired object-store run is not downloaded
	// only to be refused.
	extendArtifactWriteDeadline(w)
	archives := s.archiveDomainService()
	test, found := archives.GetTestSummary(r.PathValue("id"))
	if !found || test == nil {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	record, found := archives.GetRunArchiveContext(r.Context(), r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	}
	if expiresAt, known := deviceEvidenceExpiresAt(s.deviceEvidenceRetentionSettings(), test, record); deviceEvidenceExpired(expiresAt, known) {
		writeJSON(w, http.StatusGone, DeviceEvidenceExpiredResponse{Error: "device evidence is past its retention (archive_retention.device_evidence_retention_days)", Code: protocol.DeviceEvidenceOmittedRetention, ExpiresAt: expiresAt})
		return
	}
	lease, err := acquireArchiveMaterialized(r.Context(), record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to materialize archive: "+err.Error())
		return
	}
	defer lease.Release()
	caller, limit := archiveWaterfallAnonymousCaller, archiveWaterfallAnonymousRequests
	if principal, ok := archiveWaterfallCaller(r); ok {
		caller, limit = principal, archiveWaterfallCallerRequests
	}
	releaseCaller, admitted := archiveWaterfallCallerShares.tryAcquire(caller, limit)
	if !admitted {
		w.Header().Set("Retry-After", archiveWaterfallRetryAfterSeconds)
		writeError(w, http.StatusTooManyRequests, "too many archive drill-downs in flight; wait for one to finish")
		return
	}
	defer releaseCaller()
	writeLoadError := func(err error) {
		switch {
		case errors.Is(err, errDeviceLogNotFound):
			writeError(w, http.StatusNotFound, "no device log of this session in this archive")
		case errors.Is(err, errRunArchiveUnreadable):
			writeError(w, http.StatusConflict, "the archive's device log could not be read")
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			writeArchiveWaterfallUnavailable(w, r, err)
		default:
			writeError(w, http.StatusInternalServerError, "failed to read the archive's device log")
		}
	}
	manifest, err := s.archiveDomainService().GetRunArchiveManifest(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	caches := s.archiveReadCaches()
	catalog, err := cachedDeviceLogCatalog(r.Context(), caches.deviceLogCatalogs, record, manifest)
	if err != nil {
		writeLoadError(err)
		return
	}
	refs := catalog.Sessions[deviceLogCatalogKey(group, vuser)]
	if page.logName != "" {
		// A log picked by name: its place among the session's logs.
		page.logIndex = len(refs) + 1
		for i, ref := range refs {
			if ref.Name == page.logName {
				page.logIndex = i + 1
				break
			}
		}
	}
	if len(refs) == 0 || page.logIndex > len(refs) {
		writeError(w, http.StatusNotFound, "no device log of this session in this archive")
		return
	}
	ref := refs[page.logIndex-1]
	if writeDeviceEvidenceDeleted(w, manifest, ref.Name) {
		return
	}
	var declared *RunArchiveEvidenceArtifact
	for i := range manifest.DeviceArtifacts {
		if manifest.DeviceArtifacts[i].Name == ref.Name {
			declared = &manifest.DeviceArtifacts[i]
			break
		}
	}
	if declared == nil || declared.Kind != protocol.ArtifactDeviceLog || !validDeclaredDeviceArtifact(*declared) {
		writeError(w, http.StatusNotFound, "no device log of this session in this archive")
		return
	}
	prepCtx, cancelPrep := context.WithTimeout(r.Context(), configuredArchiveMaterializationTimeout())
	defer cancelPrep()
	file, _, ok := openVerifiedDeviceArtifact(prepCtx, w, record, lease, manifest, *declared)
	if !ok {
		return
	}
	defer file.Close()
	info := protocol.DeviceLogInfo{}
	if ref.Info != nil {
		info = *ref.Info
	}
	bounds := deviceLogPlausibleBounds(ref)
	index, err := cachedDeviceLogIndex(r.Context(), caches.deviceLogIndexes, record, *declared, info, bounds)
	if err != nil {
		writeLoadError(err)
		return
	}
	// The run's start is the Device area's origin (the run's started_at);
	// an archive whose run has none falls back to the archive's own.
	var runStart time.Time
	if test.StartedAt != nil {
		runStart = test.StartedAt.UTC()
	} else if manifest.Provenance.StartedAt != nil {
		runStart = manifest.Provenance.StartedAt.UTC()
	}
	out := &DeviceSessionLog{
		Version: deviceSessionLogVersion, TestID: r.PathValue("id"), SessionKey: key, Group: group, VUserID: vuser,
		Clock: deviceStepsClockGenerator, Linkable: index.Timed, RunStartedAt: runStart,
		Rows: []DeviceLogRow{}, TotalLines: index.Lines, Crashes: []DeviceLogCrashLine{}, CrashesTruncated: index.CrashesTruncated,
	}
	for i, item := range refs {
		file := DeviceLogFile{Index: i + 1, Name: item.Name, Recording: item.Recording, Sequence: item.Sequence, Bytes: item.Bytes, StartedAt: item.StartedAt, EndedAt: item.EndedAt, Info: item.Info}
		out.Logs = append(out.Logs, file)
		if i == page.logIndex-1 {
			out.Log = file
		}
	}
	for _, crash := range index.Crashes {
		crash.RunOffsetMs = runOffsetOf(crash.At, runStart)
		out.Crashes = append(out.Crashes, crash)
	}
	// A page's read is bounded (maxDeviceLogScanBytes) and takes the
	// run's drill-down share and a load slot like a build does.
	if _, err := runArchiveWaterfallLoad(r.Context(), record, func(ctx context.Context) (*DeviceSessionLog, error) {
		return out, scanDeviceLogPage(ctx, file, index, info, bounds, page, runStart, out)
	}); err != nil {
		writeLoadError(err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// runOffsetOf is at from the run's start, in milliseconds.
func runOffsetOf(at *time.Time, runStart time.Time) *int64 {
	if at == nil || runStart.IsZero() {
		return nil
	}
	offset := at.Sub(runStart).Milliseconds()
	return &offset
}

// cachedDeviceLogCatalog lists the archive's device logs by session, read
// from its device sessions sidecar once per archive.
func cachedDeviceLogCatalog(ctx context.Context, cache *boundedArchiveCache[deviceLogCatalog], record *storage.RunArchiveRecord, manifest *RunArchiveManifest) (*deviceLogCatalog, error) {
	load := func(loadCtx context.Context) (*deviceLogCatalog, error) {
		return runArchiveWaterfallLoad(loadCtx, record, func(ctx context.Context) (*deviceLogCatalog, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return buildDeviceLogCatalog(record, manifest)
		})
	}
	base := runArchiveReportCacheKey(record)
	if cache == nil || base == "" {
		return load(ctx)
	}
	return cache.getOrLoadShared(ctx, base+"|device-log-catalog", load)
}

func buildDeviceLogCatalog(record *storage.RunArchiveRecord, manifest *RunArchiveManifest) (*deviceLogCatalog, error) {
	catalog := &deviceLogCatalog{Sessions: map[string][]deviceLogRef{}}
	if manifest == nil || manifest.DeviceEvidenceFile == "" {
		return catalog, nil
	}
	sessions, err := readDeviceEvidenceSidecar(record.ArchivePath, manifest.DeviceEvidenceFile)
	if err != nil {
		return nil, markRunArchiveUnreadable(err)
	}
	for _, session := range sessions {
		key := deviceLogCatalogKey(session.Group, session.VUserID)
		for _, entry := range session.Artifacts {
			if entry.Kind != protocol.ArtifactDeviceLog {
				continue
			}
			kind, recording, _, ok := protocol.ParseDeviceArtifactName(entry.Name)
			if !ok || kind != protocol.ArtifactDeviceLog || recording != session.Recording {
				continue
			}
			catalog.Sessions[key] = append(catalog.Sessions[key], deviceLogRef{
				Name: entry.Name, Recording: recording, Sequence: entry.Sequence, Bytes: entry.Bytes,
				StartedAt: entry.StartedAt, EndedAt: entry.EndedAt, Info: cleanDeviceLogInfo(kind, entry.Log),
			})
		}
	}
	for key, refs := range catalog.Sessions {
		slices.SortStableFunc(refs, func(a, b deviceLogRef) int {
			if c := a.StartedAt.Compare(b.StartedAt); c != 0 {
				return c
			}
			return strings.Compare(a.Name, b.Name)
		})
		catalog.Sessions[key] = refs
	}
	return catalog, nil
}

// cachedDeviceLogIndex builds a log's line index once per file (its name
// and digest), reading it through its own handle.
func cachedDeviceLogIndex(ctx context.Context, cache *boundedArchiveCache[deviceLogIndex], record *storage.RunArchiveRecord, declared RunArchiveEvidenceArtifact, info protocol.DeviceLogInfo, bounds deviceLogTimeBounds) (*deviceLogIndex, error) {
	load := func(loadCtx context.Context) (*deviceLogIndex, error) {
		return runArchiveWaterfallLoad(loadCtx, record, func(buildCtx context.Context) (*deviceLogIndex, error) {
			if err := buildCtx.Err(); err != nil {
				return nil, err
			}
			file, stat, err := openArchiveArtifactForRead(record.ArchivePath, declared.Name)
			if err != nil {
				return nil, markArchiveLocalReadError(err)
			}
			defer file.Close()
			if stat.Size() != declared.Bytes {
				return nil, markRunArchiveUnreadable(errors.New("device log differs from its manifest"))
			}
			return buildDeviceLogIndex(buildCtx, file, info, bounds)
		})
	}
	base := runArchiveReportCacheKey(record)
	if cache == nil || base == "" {
		return load(ctx)
	}
	return cache.getOrLoadShared(ctx, strings.Join([]string{base, "device-log-index", declared.Name, declared.SHA256, bounds.key()}, "|"), load)
}

// deviceLogLineReader reads a log's lines, each within
// maxDeviceLogLineBytes (the rest of a longer line is skipped), counting
// the bytes it consumed.
type deviceLogLineReader struct {
	reader *bufio.Reader
	offset int64
	line   []byte
}

func newDeviceLogLineReader(r io.Reader, offset int64) *deviceLogLineReader {
	return &deviceLogLineReader{reader: bufio.NewReaderSize(r, 64<<10), offset: offset}
}

// next returns the next line without its newline, or io.EOF.
func (r *deviceLogLineReader) next() (string, error) {
	r.line = r.line[:0]
	read := false
	for {
		chunk, err := r.reader.ReadSlice('\n')
		r.offset += int64(len(chunk))
		if len(chunk) > 0 {
			read = true
			if room := maxDeviceLogLineBytes - len(r.line); room > 0 {
				r.line = append(r.line, chunk[:min(len(chunk), room)]...)
			}
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case err == nil:
			text := strings.TrimRight(string(r.line), "\r\n")
			return strings.ToValidUTF8(text, "�"), nil
		case errors.Is(err, io.EOF) && read:
			return strings.ToValidUTF8(strings.TrimRight(string(r.line), "\r\n"), "�"), nil
		default:
			return "", err
		}
	}
}

// deviceLogLineView is what a line says: its parsed form, its times, and
// whether it is a marker, a crash line or the app's.
type deviceLogLineView struct {
	parsed protocol.DeviceLogLine
	marker bool
	device time.Time
	at     time.Time
	timed  bool
	crash  bool
}

// deviceLogTimeBounds are the generator times a log's lines may plausibly
// have: its start and end widened by deviceLogPlausibleMargin and the
// offset's error (zero: unbounded).
type deviceLogTimeBounds struct {
	from, to time.Time
}

func deviceLogPlausibleBounds(ref deviceLogRef) deviceLogTimeBounds {
	if ref.StartedAt.IsZero() || ref.EndedAt.IsZero() || ref.EndedAt.Before(ref.StartedAt) {
		return deviceLogTimeBounds{}
	}
	margin := deviceLogPlausibleMargin
	if ref.Info != nil {
		margin += time.Duration(min(max(ref.Info.ErrorMs, 0), int64(time.Hour/time.Millisecond))) * time.Millisecond
	}
	return deviceLogTimeBounds{from: ref.StartedAt.Add(-margin).UTC(), to: ref.EndedAt.Add(margin).UTC()}
}

func (b deviceLogTimeBounds) contains(at time.Time) bool {
	return b.from.IsZero() || (!at.Before(b.from) && !at.After(b.to))
}

func (b deviceLogTimeBounds) key() string {
	if b.from.IsZero() {
		return "unbounded"
	}
	return strconv.FormatInt(b.from.UnixMilli(), 10) + "-" + strconv.FormatInt(b.to.UnixMilli(), 10)
}

func viewDeviceLogLine(text string, info protocol.DeviceLogInfo, bounds deviceLogTimeBounds) deviceLogLineView {
	view := deviceLogLineView{marker: protocol.IsDeviceLogMarker(text)}
	if view.marker {
		return view
	}
	view.parsed = protocol.ParseDeviceLogLine(text, info.Platform)
	if instant, ok := info.DeviceInstant(view.parsed); ok {
		// An outlying time is not placed: it would pull the index's seek
		// and end a window early.
		if at := info.GeneratorTime(instant); bounds.contains(at) {
			view.device, view.at, view.timed = instant, at, true
		}
	}
	view.crash = deviceLogCrashLine(view.parsed)
	return view
}

// deviceLogCrashLine reports a line of a crash or not-responding report:
// AndroidRuntime's error lines (a fatal exception and its stack), libc's
// fatal signal, a tombstone's lines, an ANR.
func deviceLogCrashLine(line protocol.DeviceLogLine) bool {
	switch {
	case !line.Parsed:
		return false
	case line.Tag == "AndroidRuntime" && (line.Level == "E" || line.Level == "F"):
		return true
	case line.Tag == "libc" && line.Level == "F":
		return true
	case line.Tag == "DEBUG" && line.Level == "F":
		return true
	case line.Tag == "ActivityManager" && strings.HasPrefix(line.Message, "ANR in "):
		return true
	case line.Tag == "WindowManager" && strings.HasPrefix(line.Message, "ANR in Window{"):
		return true
	}
	return false
}

var (
	deviceLogStartProc    = regexp.MustCompile(`^Start proc (\d+):([^/\s]+)`)
	deviceLogFatalProcess = regexp.MustCompile(`^Process:\s*([^,\s]+),\s*PID:\s*(\d+)`)
	deviceLogProcessDied  = regexp.MustCompile(`^Process (\S+) \(pid (\d+)\)`)
	deviceLogANRProcess   = regexp.MustCompile(`^ANR in ([^\s(]+)`)
	// deviceLogANRWindow is WindowManager's not-responding line (the form
	// Android 16 writes): "ANR in Window{<id> u<user> <package>/<activity>}",
	// as the Appium crash watch reads it.
	deviceLogANRWindow   = regexp.MustCompile(`^ANR in Window\{\S+ u\d+ ([^/\s}]+)[/}]`)
	deviceLogFatalSignal = regexp.MustCompile(`^Fatal signal \d+ \(\w+\).*?\bpid (\d+) \(([^)]*)\)`)
)

// deviceLogANRDedupe is the crash watch's notRespondingDedupe: the lines
// one not-responding event writes come within it.
const deviceLogANRDedupe = 30 * time.Second

// deviceLogLineInstant is a line's time for comparing nearby lines: its
// generator time when placed, else its own device-local time (any year).
func deviceLogLineInstant(view deviceLogLineView) time.Time {
	if view.timed {
		return view.at
	}
	line := view.parsed
	return time.Date(2000, time.Month(max(line.Month, 1)), max(line.Day, 1), line.Hour, line.Minute, line.Second, line.Nanos, time.UTC)
}

// deviceLogAppRoot is a process's app: its name up to a named process's
// colon (package:name).
func deviceLogAppRoot(process string) string {
	root, _, _ := strings.Cut(process, ":")
	return root
}

// deviceLogAppProcess reports a process of one of the apps: its package,
// or one of its named processes (package:name).
func deviceLogAppProcess(process string, apps []string) bool {
	for _, app := range apps {
		if app != "" && (process == app || strings.HasPrefix(process, app+":")) {
			return true
		}
	}
	return false
}

// buildDeviceLogIndex reads a log once: its line count, the byte offset of
// each block of lines with the times seen, its crash lines, and the pids of
// the app's processes (from ActivityManager's process starts and deaths
// and the crash reports that name them).
func buildDeviceLogIndex(ctx context.Context, file *os.File, info protocol.DeviceLogInfo, bounds deviceLogTimeBounds) (*deviceLogIndex, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, markArchiveLocalReadError(err)
	}
	apps := deviceLogApps(info)
	index := &deviceLogIndex{Crashes: []DeviceLogCrashLine{}}
	reader := newDeviceLogLineReader(file, 0)
	appPIDs := map[string]bool{}
	notePID := func(process, pid string) {
		if deviceLogAppProcess(process, apps) && !appPIDs[pid] && len(appPIDs) < maxDeviceLogAppPIDs {
			appPIDs[pid] = true
		}
	}
	// A fatal exception's process is named on its next line.
	fatalByPID := map[string]int{}
	// The time each app's last not-responding entry was listed: one event's
	// other line (WindowManager's and ActivityManager's, of the same app
	// within the crash watch's 30 s, whatever other apps write between them)
	// is not listed again, as the crash watch counts them once per app.
	lastANRAt := map[string]time.Time{}
	lastAt, maxAt := int64(math.MinInt64), int64(math.MinInt64)
	for line := int64(1); ; line++ {
		if line%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		start := reader.offset
		text, err := reader.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, markArchiveLocalReadError(err)
		}
		if (line-1)%deviceLogIndexBlockLines == 0 {
			index.Blocks = append(index.Blocks, deviceLogBlock{Offset: start, PrevAtMs: lastAt, MaxAtMs: maxAt})
		}
		index.Lines = line
		view := viewDeviceLogLine(text, info, bounds)
		if view.timed {
			index.Timed = true
			lastAt = view.at.UnixMilli()
			maxAt = max(maxAt, lastAt)
		}
		index.Blocks[len(index.Blocks)-1].MaxAtMs = maxAt
		parsed := view.parsed
		if !parsed.Parsed {
			continue
		}
		if parsed.Process != "" {
			// An iOS syslog line names its process.
			notePID(parsed.Process, parsed.PID)
		}
		message := strings.TrimSpace(parsed.Message)
		switch parsed.Tag {
		case "ActivityManager":
			if match := deviceLogStartProc.FindStringSubmatch(message); match != nil {
				notePID(match[2], match[1])
			} else if match := deviceLogProcessDied.FindStringSubmatch(message); match != nil {
				notePID(match[1], match[2])
			}
		case "AndroidRuntime":
			if match := deviceLogFatalProcess.FindStringSubmatch(message); match != nil {
				notePID(match[1], match[2])
				if at, ok := fatalByPID[parsed.PID]; ok {
					index.Crashes[at].Process = match[1]
					delete(fatalByPID, parsed.PID)
				}
			}
		}
		crash := DeviceLogCrashLine{Line: line, Text: truncateRunes(text, maxDeviceLogCrashTextRunes)}
		switch {
		case parsed.Tag == "AndroidRuntime" && strings.HasPrefix(message, "FATAL EXCEPTION"):
			crash.Kind = "app_crash"
		case parsed.Tag == "libc" && parsed.Level == "F" && strings.HasPrefix(message, "Fatal signal"):
			crash.Kind = "native_crash"
			if match := deviceLogFatalSignal.FindStringSubmatch(message); match != nil {
				if deviceLogAppProcess(match[2], apps) {
					crash.Process = match[2]
				}
			}
		case parsed.Tag == "ActivityManager" && strings.HasPrefix(message, "ANR in "):
			crash.Kind = "app_not_responding"
			if match := deviceLogANRProcess.FindStringSubmatch(message); match != nil {
				crash.Process = match[1]
			}
		case parsed.Tag == "WindowManager" && strings.HasPrefix(message, "ANR in Window{"):
			crash.Kind = "app_not_responding"
			if match := deviceLogANRWindow.FindStringSubmatch(message); match != nil {
				crash.Process = match[1]
			}
		default:
			continue
		}
		if view.timed {
			at := view.at.UTC()
			crash.At = &at
		}
		if crash.Kind == "app_not_responding" {
			at := deviceLogLineInstant(view)
			if app := deviceLogAppRoot(crash.Process); app != "" {
				if listed, ok := lastANRAt[app]; ok {
					apart := at.Sub(listed)
					if apart < 0 {
						apart = -apart
					}
					if apart <= deviceLogANRDedupe {
						continue
					}
				}
				if len(index.Crashes) < maxDeviceLogCrashes {
					if _, ok := lastANRAt[app]; ok || len(lastANRAt) < maxDeviceLogANRApps {
						lastANRAt[app] = at
					}
				}
			}
		}
		if len(index.Crashes) >= maxDeviceLogCrashes {
			index.CrashesTruncated = true
			continue
		}
		if crash.Kind == "app_crash" {
			fatalByPID[parsed.PID] = len(index.Crashes)
		}
		index.Crashes = append(index.Crashes, crash)
	}
	for pid := range appPIDs {
		index.AppPIDs = append(index.AppPIDs, pid)
	}
	slices.Sort(index.AppPIDs)
	for i := range index.Crashes {
		crash := &index.Crashes[i]
		crash.App = deviceLogAppProcess(crash.Process, apps)
	}
	return index, nil
}

// deviceLogApps are the apps a log's app filter matches.
func deviceLogApps(info protocol.DeviceLogInfo) []string {
	apps := slices.Clone(info.Apps)
	if info.App != "" && !slices.Contains(apps, info.App) {
		apps = append(apps, info.App)
	}
	return apps
}

// scanDeviceLogPage reads one page of rows from the cursor (or, with a
// time window, from the first block that reaches it), within the page's
// row, text and read bounds.
func scanDeviceLogPage(ctx context.Context, file *os.File, index *deviceLogIndex, info protocol.DeviceLogInfo, bounds deviceLogTimeBounds, page deviceLogQuery, runStart time.Time, out *DeviceSessionLog) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var fromAt, toAt *int64
	relative := page.fromMs != nil || page.toMs != nil
	if relative || page.fromAt != nil || page.toAt != nil {
		switch {
		case !index.Timed:
			out.Notes = append(out.Notes, "The time window was not applied: this log's lines cannot be placed on the run's timeline (no device clock offset was measured, or no line has a time).")
		case relative && runStart.IsZero():
			out.Notes = append(out.Notes, "The time window was not applied: the run has no start time.")
		default:
			fromAt, toAt = page.fromAt, page.toAt
			if page.fromMs != nil {
				at := runStart.UnixMilli() + *page.fromMs
				fromAt = &at
			}
			if page.toMs != nil {
				at := runStart.UnixMilli() + *page.toMs
				toAt = &at
			}
		}
	}
	apps := deviceLogApps(info)
	pids := map[string]bool{}
	for _, pid := range index.AppPIDs {
		pids[pid] = true
	}
	appFilter := page.appOnly
	if appFilter {
		switch {
		case len(apps) == 0:
			out.Notes = append(out.Notes, "No app was watched in this session, so no line can be told to be the app's.")
		case len(pids) == 0:
			out.Notes = append(out.Notes, "No line of this log names a process of the app (its process start may predate the log), so no line can be told to be the app's.")
		}
	}
	start := max(page.cursor, 1)
	if fromAt != nil {
		// The seek starts a block before the first that reaches the
		// window, so a marker line just before the window's first line
		// (the size bound's cut, a gap) is read too.
		seek := max(index.Lines-deviceLogIndexBlockLines, 0) + 1
		for i, block := range index.Blocks {
			if block.MaxAtMs >= *fromAt {
				seek = int64(max(i-1, 0))*deviceLogIndexBlockLines + 1
				break
			}
		}
		start = max(start, seek)
	}
	if start > index.Lines {
		return nil
	}
	block := int((start - 1) / deviceLogIndexBlockLines)
	if block >= len(index.Blocks) {
		return nil
	}
	if _, err := file.Seek(index.Blocks[block].Offset, io.SeekStart); err != nil {
		return markArchiveLocalReadError(err)
	}
	reader := newDeviceLogLineReader(file, index.Blocks[block].Offset)
	scanStart := reader.offset
	lastAt := index.Blocks[block].PrevAtMs
	textBytes := 0
	// pending is a marker line just before a window's start: it is shown
	// before the window's first line when nothing timed before the window
	// came between them, so a window that starts where lines are missing
	// says so.
	var pending *DeviceLogRow
	pastWindow := 0
	emit := func(row DeviceLogRow) {
		out.Rows = append(out.Rows, row)
		textBytes += len(row.Text)
	}
	for line := int64(block)*deviceLogIndexBlockLines + 1; line <= index.Lines; line++ {
		if line%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		text, err := reader.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return markArchiveLocalReadError(err)
		}
		view := viewDeviceLogLine(text, info, bounds)
		if view.timed {
			lastAt = view.at.UnixMilli()
		}
		if line < start {
			continue
		}
		out.ScannedLines++
		effective := lastAt
		if toAt != nil && view.timed {
			if effective > *toAt+deviceLogWindowOverrun.Milliseconds() {
				pastWindow++
			} else {
				pastWindow = 0
			}
			if pastWindow >= deviceLogWindowOverrunLines {
				// Well past the window: the page ends with no cursor. A
				// window that lies where lines are missing still shows the
				// marker that says so.
				if pending != nil && len(out.Rows) == 0 {
					emit(*pending)
				}
				return nil
			}
		}
		if fromAt != nil && len(out.Rows) == 0 {
			switch {
			case view.marker && (effective == math.MinInt64 || effective < *fromAt):
				row := deviceLogRowOf(line, text, view, pids, runStart)
				pending = &row
			case view.timed && effective < *fromAt:
				pending = nil
			}
		}
		if line == page.includeLine || deviceLogRowMatches(view, text, effective, fromAt, toAt, page, appFilter, pids) {
			if pending != nil && len(out.Rows) == 0 && pending.Line != line {
				emit(*pending)
			}
			pending = nil
			emit(deviceLogRowOf(line, text, view, pids, runStart))
		}
		if len(out.Rows) >= page.limit || textBytes >= maxDeviceLogPageBytes {
			if line < index.Lines {
				out.NextCursor = strconv.FormatInt(line+1, 10)
			}
			return nil
		}
		if reader.offset-scanStart >= maxDeviceLogScanBytes {
			// A window that starts where lines are missing shows its marker
			// even when the filters matched nothing in this read.
			if pending != nil && len(out.Rows) == 0 {
				emit(*pending)
			}
			if line < index.Lines {
				out.NextCursor, out.Partial = strconv.FormatInt(line+1, 10), true
			}
			return nil
		}
	}
	// A window that starts after the log's last timed line still shows
	// the marker that ends it (a lost session, a gap).
	if pending != nil && len(out.Rows) == 0 {
		emit(*pending)
	}
	return nil
}

// deviceLogRowMatches applies the page's filters to a line. A marker line
// passes every filter but the time window: it says where lines are missing.
// A line with no time takes the latest time before it (a continuation);
// before any, it passes only a window with no start.
func deviceLogRowMatches(view deviceLogLineView, text string, effective int64, fromAt, toAt *int64, page deviceLogQuery, appFilter bool, pids map[string]bool) bool {
	if fromAt != nil && (effective == math.MinInt64 || effective < *fromAt) {
		return false
	}
	if toAt != nil && effective != math.MinInt64 && effective > *toAt {
		return false
	}
	if view.marker {
		return true
	}
	if page.levelGiven && deviceLogLevelRank(view.parsed.Level) < page.minLevel {
		return false
	}
	if appFilter && !(view.parsed.Parsed && pids[view.parsed.PID]) {
		return false
	}
	if page.query != "" && !strings.Contains(strings.ToLower(text), page.query) {
		return false
	}
	return true
}

func deviceLogRowOf(line int64, text string, view deviceLogLineView, pids map[string]bool, runStart time.Time) DeviceLogRow {
	row := DeviceLogRow{Line: line, Text: text, Marker: view.marker, Crash: view.crash}
	if parsed := view.parsed; parsed.Parsed {
		row.Level, row.PID, row.TID, row.Tag = parsed.Level, parsed.PID, parsed.TID, parsed.Tag
		row.App = pids[parsed.PID]
	}
	if view.timed {
		row.DeviceTime = view.device.Format("2006-01-02T15:04:05.000Z07:00")
		at := view.at.UTC()
		row.At = &at
		row.RunOffsetMs = runOffsetOf(&at, runStart)
	} else if parsed := view.parsed; parsed.Parsed && parsed.Month > 0 {
		row.LocalTime = fmt.Sprintf("%02d-%02d %02d:%02d:%02d.%03d", parsed.Month, parsed.Day, parsed.Hour, parsed.Minute, parsed.Second, parsed.Nanos/int(time.Millisecond))
	}
	return row
}
