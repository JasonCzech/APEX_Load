package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

var (
	deviceLogRecording = strings.Repeat("a", 32)
	deviceLogUnclocked = strings.Repeat("b", 32)
	deviceLogApp       = "com.example.app"
)

// deviceLogLine is a logcat threadtime line logged at the run-relative
// offset on the generator clock, written by a device clock offsetMs ahead
// in UTC.
func deviceLogLine(start time.Time, offset time.Duration, offsetMs int64, pid int, level, tag, message string) string {
	at := start.Add(offset).Add(time.Duration(offsetMs) * time.Millisecond).UTC()
	return fmt.Sprintf("%s %5d %5d %s %s: %s", at.Format("01-02 15:04:05.000"), pid, pid, level, tag, message)
}

// deviceLogText is the fixture's first log: the app's process start, its
// lines and another process's, a cut marker, a fatal exception with an
// unparsed stack line, and a line after it.
func deviceLogText(start time.Time) string {
	const offsetMs = 1000
	lines := []string{
		deviceLogLine(start, 0, offsetMs, 900, "I", "ActivityManager", "Start proc 4321:"+deviceLogApp+"/u0a1 for activity {"+deviceLogApp+"/.Main}"),
		deviceLogLine(start, 5*time.Second, offsetMs, 4321, "D", "App", "tick"),
		deviceLogLine(start, 10*time.Second, offsetMs, 77, "W", "Other", "noise"),
		"… 12 lines (900 bytes) left out here: the device log reached its 16 MiB limit, so its start and its end are kept …",
		deviceLogLine(start, 20*time.Second, offsetMs, 4321, "E", "AndroidRuntime", "FATAL EXCEPTION: main"),
		deviceLogLine(start, 20*time.Second, offsetMs, 4321, "E", "AndroidRuntime", "Process: "+deviceLogApp+", PID: 4321"),
		"\tat com.example.Main.run(Main.java:10)",
		deviceLogLine(start, 30*time.Second, offsetMs, 4321, "I", "App", "after"),
	}
	return strings.Join(lines, "\n") + "\n"
}

// deviceLogFixture archives a run with three device logs of VUser 1 of the
// group Mobile (a renewed session): one with a measured clock, one
// without.
func deviceLogFixture(t *testing.T, end time.Time) (*Server, *storage.RunArchiveRecord, time.Time) {
	t.Helper()
	server, store := baselineTestServer(t)
	enableTrustedHeaderAuth(t, server)
	id := "log-run"
	root := t.TempDir()
	start := end.Add(-time.Minute).Truncate(time.Second)
	offset, zone := int64(1000), 0
	clocked := &protocol.DeviceLogInfo{Platform: "android", LogType: "logcat", App: deviceLogApp, Apps: []string{deviceLogApp}, Lines: 8, OmittedLines: 12, OmittedBytes: 900,
		DeviceLogClock: protocol.DeviceLogClock{OffsetMs: &offset, ErrorMs: 20, DeviceUTCOffsetMinutes: &zone, MeasuredAt: start}}
	unclocked := &protocol.DeviceLogInfo{Platform: "android", LogType: "logcat", App: deviceLogApp, Lines: 2, DeviceLogClock: protocol.DeviceLogClock{Unavailable: "the device time could not be read"}}
	files := []struct {
		recording string
		sequence  int
		text      string
		info      *protocol.DeviceLogInfo
		started   time.Time
	}{
		{deviceLogRecording, 1, deviceLogText(start), clocked, start},
		{deviceLogUnclocked, 1, deviceLogLine(start, 40*time.Second, 0, 4321, "I", "App", "second session") + "\nraw line\xff with a bad byte\n", unclocked, start.Add(40 * time.Second)},
	}
	var entries []RunArchiveEvidenceArtifact
	var descriptors []RunArchiveArtifact
	var sessions []protocol.DeviceEvidenceSession
	for i, file := range files {
		name, err := protocol.DeviceArtifactName(protocol.ArtifactDeviceLog, file.recording, file.sequence)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(file.text), 0o600); err != nil {
			t.Fatal(err)
		}
		entry := deviceEntry(name, protocol.ArtifactDeviceLog, []byte(file.text), int64(i+1))
		entries = append(entries, entry)
		descriptors = append(descriptors, RunArchiveArtifact{Name: name, Kind: "evidence", Format: "txt", RecordType: runArchiveDeviceRecordType, SizeBytes: entry.Bytes, SHA256: entry.SHA256})
		sessions = append(sessions, protocol.DeviceEvidenceSession{Recording: file.recording, Group: "Mobile", VUserID: 1,
			Artifacts: []protocol.DeviceEvidenceArtifactEntry{{Name: name, Kind: protocol.ArtifactDeviceLog, Sequence: file.sequence, Bytes: entry.Bytes, StartedAt: file.started, EndedAt: file.started.Add(10 * time.Second), Log: file.info}}})
	}
	var sidecar bytes.Buffer
	if err := protocol.WriteDeviceEvidenceSessions(&sidecar, sessions); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, protocol.DeviceEvidenceSessionsFile), sidecar.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "transactions.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sidecarSum := sha256.Sum256(sidecar.Bytes())
	descriptors = append(descriptors, RunArchiveArtifact{Name: "transactions.jsonl", Kind: "dataset", Format: "jsonl", RecordType: "transactions"},
		RunArchiveArtifact{Name: protocol.DeviceEvidenceSessionsFile, Kind: "evidence", Format: "jsonl", RecordType: runArchiveDeviceSessionsRecordType, Count: int64(len(sessions)), SizeBytes: int64(sidecar.Len()), SHA256: hex.EncodeToString(sidecarSum[:])})
	manifest := RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: id, TestName: id, Status: "COMPLETE", CreatedAt: start, CompletedAt: end, Provenance: RunArchiveProvenance{StartedAt: &start}, TransactionsFile: "transactions.jsonl",
		DeviceArtifacts: entries, DeviceEvidenceFile: protocol.DeviceEvidenceSessionsFile, DeviceEvidenceSessionCount: len(sessions), Artifacts: descriptors}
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
	return server, record, start
}

func deviceLogPath(query string) string {
	path := "/api/v1/tests/log-run/archive/device/sessions/" + DeviceSessionKey("Mobile", 1) + "/log"
	if query != "" {
		path += "?" + query
	}
	return path
}

func readDeviceLog(t *testing.T, server *Server, query string) DeviceSessionLog {
	t.Helper()
	reply := harDownloadRequest(t, server, deviceLogPath(query), "log-editor", harEditor)
	if reply.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", query, reply.Code, reply.Body.String())
	}
	var log DeviceSessionLog
	if err := json.Unmarshal(reply.Body.Bytes(), &log); err != nil {
		t.Fatal(err)
	}
	return log
}

func deviceLogRowLines(log DeviceSessionLog) []int64 {
	lines := make([]int64, len(log.Rows))
	for i, row := range log.Rows {
		lines[i] = row.Line
	}
	return lines
}

func sameLines(got []int64, want ...int64) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// A device log carries personal data: like downloading the file, reading
// it needs editor access to the run's project.
func TestDeviceLogHandlerRequiresEditor(t *testing.T) {
	server, _, _ := deviceLogFixture(t, time.Now().UTC().Add(-time.Hour))
	for _, roles := range []string{harViewer, harOtherEditor} {
		if reply := harDownloadRequest(t, server, deviceLogPath(""), "log-user", roles); reply.Code != http.StatusForbidden {
			t.Fatalf("%s read the device log: %d", roles, reply.Code)
		}
	}
	if reply := harDownloadRequest(t, server, deviceLogPath(""), "log-editor", harEditor); reply.Code != http.StatusOK || reply.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("editor: %d %v", reply.Code, reply.Header())
	}
	// Past the device evidence retention the log is gone, as the file is.
	expired, _, _ := deviceLogFixture(t, time.Now().UTC().Add(-8*24*time.Hour))
	if reply := harDownloadRequest(t, expired, deviceLogPath(""), "log-editor", harEditor); reply.Code != http.StatusGone || !strings.Contains(reply.Body.String(), protocol.DeviceEvidenceOmittedRetention) {
		t.Fatalf("expired: %d %s", reply.Code, reply.Body.String())
	}
}

// A time window, run-relative on the generator clock, returns the lines
// the device logged in it: the device clock offset maps each line, a
// continuation takes the time of the line before it. The window starts
// where the size bound left lines out, so the cut marker comes first.
func TestDeviceLogHandlerPagesByTimeWindow(t *testing.T) {
	server, _, start := deviceLogFixture(t, time.Now().UTC().Add(-time.Hour))
	log := readDeviceLog(t, server, "from_ms=15000&to_ms=25000")
	if !sameLines(deviceLogRowLines(log), 4, 5, 6, 7) || !log.Rows[0].Marker || log.NextCursor != "" || !log.Linkable || log.Clock != deviceStepsClockGenerator || log.TotalLines != 8 {
		t.Fatalf("window rows %v cursor %q linkable %v total %d", deviceLogRowLines(log), log.NextCursor, log.Linkable, log.TotalLines)
	}
	// A window that starts after the line before the cut shows no marker.
	if log := readDeviceLog(t, server, "from_ms=3000&to_ms=6000"); !sameLines(deviceLogRowLines(log), 2) {
		t.Fatalf("a window before the cut: %v", deviceLogRowLines(log))
	}
	// The same window as Unix milliseconds on the generator clock.
	absolute := readDeviceLog(t, server, fmt.Sprintf("from_at=%d&to_at=%d", start.Add(15*time.Second).UnixMilli(), start.Add(25*time.Second).UnixMilli()))
	if !sameLines(deviceLogRowLines(absolute), 4, 5, 6, 7) {
		t.Fatalf("absolute window rows %v", deviceLogRowLines(absolute))
	}
	// A log picked by name.
	second, _ := protocol.DeviceArtifactName(protocol.ArtifactDeviceLog, deviceLogUnclocked, 1)
	if byName := readDeviceLog(t, server, "log="+second); byName.Log.Index != 2 || byName.Log.Name != second {
		t.Fatalf("by name: %+v", byName.Log)
	}
	log = readDeviceLog(t, server, "from_ms=15000&to_ms=25000")
	fatal := log.Rows[1]
	if fatal.RunOffsetMs == nil || *fatal.RunOffsetMs != 20000 || fatal.At == nil || !fatal.At.Equal(start.Add(20*time.Second)) || fatal.Level != "E" || fatal.Tag != "AndroidRuntime" ||
		!fatal.Crash || !fatal.App || fatal.PID != "4321" || !strings.HasSuffix(fatal.DeviceTime, "Z") {
		t.Fatalf("fatal row %+v", fatal)
	}
	if stack := log.Rows[3]; stack.Level != "" || stack.At != nil || stack.Crash || stack.Text != "\tat com.example.Main.run(Main.java:10)" {
		t.Fatalf("stack row %+v", stack)
	}
	// The jump menu lists the crash, named by its Process: line.
	if len(log.Crashes) != 1 || log.Crashes[0].Line != 5 || log.Crashes[0].Kind != "app_crash" || log.Crashes[0].Process != deviceLogApp || !log.Crashes[0].App ||
		log.Crashes[0].RunOffsetMs == nil || *log.Crashes[0].RunOffsetMs != 20000 {
		t.Fatalf("crashes %+v", log.Crashes)
	}
	// The session's logs are listed in the order they started.
	if len(log.Logs) != 2 || log.Log.Index != 1 || log.Log.Info == nil || *log.Log.Info.OffsetMs != 1000 || log.Logs[1].Recording != deviceLogUnclocked {
		t.Fatalf("logs %+v", log.Logs)
	}
	// A window with no start reaches back to the first line.
	if log := readDeviceLog(t, server, "to_ms=6000"); !sameLines(deviceLogRowLines(log), 1, 2) {
		t.Fatalf("to_ms only: %v", deviceLogRowLines(log))
	}
	// Past every line: none.
	if log := readDeviceLog(t, server, "from_ms=600000"); len(log.Rows) != 0 || log.NextCursor != "" {
		t.Fatalf("after the log: %v", deviceLogRowLines(log))
	}
}

// Pages follow the cursor; the level, text and app filters apply on the
// server; a marker line passes them (it says where lines are missing).
func TestDeviceLogHandlerFiltersAndCursor(t *testing.T) {
	server, _, _ := deviceLogFixture(t, time.Now().UTC().Add(-time.Hour))
	first := readDeviceLog(t, server, "limit=3")
	if !sameLines(deviceLogRowLines(first), 1, 2, 3) || first.NextCursor != "4" || first.ScannedLines != 3 {
		t.Fatalf("first page %v %q", deviceLogRowLines(first), first.NextCursor)
	}
	second := readDeviceLog(t, server, "limit=3&cursor="+first.NextCursor)
	if !sameLines(deviceLogRowLines(second), 4, 5, 6) || second.NextCursor != "7" || !second.Rows[0].Marker || second.Rows[0].Level != "" {
		t.Fatalf("second page %+v %q", second.Rows, second.NextCursor)
	}
	last := readDeviceLog(t, server, "limit=3&cursor=7")
	if !sameLines(deviceLogRowLines(last), 7, 8) || last.NextCursor != "" {
		t.Fatalf("last page %v %q", deviceLogRowLines(last), last.NextCursor)
	}
	for query, want := range map[string][]int64{
		"level=error":             {4, 5, 6},
		"level=W":                 {3, 4, 5, 6},
		"q=fatal":                 {4, 5},
		"q=MAIN.RUN":              {4, 7},
		"app_only=true":           {2, 4, 5, 6, 8},
		"app_only=1&level=info":   {4, 5, 6, 8},
		"cursor=999":              {},
		"level=verbose&limit=2":   {1, 2},
		"app_only=false&q=noise":  {3, 4},
		"from_ms=0&to_ms=0&q=pro": {1},
		// A crash the viewer jumps to passes the filters that would hide it.
		"level=fatal&cursor=5&include_line=5": {5},
		"q=nothing&include_line=3":            {3, 4},
	} {
		if got := deviceLogRowLines(readDeviceLog(t, server, query)); !sameLines(got, want...) {
			t.Errorf("%s: lines %v, want %v", query, got, want)
		}
	}
}

// A log without a measured clock offset is shown, not linked: rows carry
// no generator time, a time window is not applied and the reply says why.
// A line in no known format or with a bad byte is shown raw. An empty log
// has no rows.
func TestDeviceLogHandlerWithoutClockAndEmpty(t *testing.T) {
	server, _, _ := deviceLogFixture(t, time.Now().UTC().Add(-time.Hour))
	log := readDeviceLog(t, server, "log=2&from_ms=0&to_ms=1000")
	if log.Linkable || len(log.Rows) != 2 || len(log.Notes) != 1 || !strings.Contains(log.Notes[0], "no device clock offset") || log.Log.Info == nil || log.Log.Info.Unavailable == "" {
		t.Fatalf("unclocked %+v", log)
	}
	// Its own device-local time is given, unplaced.
	if row := log.Rows[0]; row.At != nil || row.RunOffsetMs != nil || row.DeviceTime != "" || row.Level != "I" || len(row.LocalTime) != len("12-20 10:26:01.123") {
		t.Fatalf("unclocked row %+v", row)
	}
	if row := log.Rows[1]; row.Level != "" || row.Text != "raw line� with a bad byte" {
		t.Fatalf("raw row %+v", row)
	}
	// The app filter on a log with no app process line says so.
	if appOnly := readDeviceLog(t, server, "log=2&app_only=true"); len(appOnly.Rows) != 0 || len(appOnly.Notes) != 1 || !strings.Contains(appOnly.Notes[0], "names a process of the app") {
		t.Fatalf("app filter without app lines %+v", appOnly)
	}
	// An empty index pages nothing.
	index, err := buildDeviceLogIndexFromBytes(t, nil)
	if err != nil || index.Lines != 0 || len(index.Blocks) != 0 {
		t.Fatalf("empty index %+v: %v", index, err)
	}
}

// Malformed parameters are refused before the archive is read; a session
// or log the archive does not hold is not found, and a run the caller
// cannot see is refused.
func TestDeviceLogHandlerRefusesMalformedQueries(t *testing.T) {
	server, _, _ := deviceLogFixture(t, time.Now().UTC().Add(-time.Hour))
	for _, query := range []string{
		"level=loud", "limit=0", "limit=2001", "limit=x", "cursor=abc", "cursor=0", "cursor=-1", "cursor=+5",
		"from_ms=x", "to_ms=1e3", "from_ms=10&to_ms=5", "from_ms=99999999999999", "app_only=maybe", "log=0", "log=x", "log=+1",
		"log=device_video_" + deviceLogRecording + "_00001.mp4", "from_at=x", "from_at=-1", "from_at=10&from_ms=10", "to_at=10&to_ms=10", "from_at=10&to_at=5",
		"include_line=0", "include_line=x",
		"q=" + strings.Repeat("x", 257), "q=" + url.QueryEscape("\xff"),
	} {
		if reply := harDownloadRequest(t, server, deviceLogPath(query), "log-editor", harEditor); reply.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", query, reply.Code)
		}
	}
	for path, want := range map[string]int{
		deviceLogPath("log=3"): http.StatusNotFound,
		deviceLogPath("log=device_log_" + strings.Repeat("c", 32) + "_00001.txt"):                 http.StatusNotFound,
		"/api/v1/tests/log-run/archive/device/sessions/" + DeviceSessionKey("Mobile", 2) + "/log": http.StatusNotFound,
		"/api/v1/tests/log-run/archive/device/sessions/not-a-key/log":                             http.StatusBadRequest,
		"/api/v1/tests/no-run/archive/device/sessions/" + DeviceSessionKey("Mobile", 1) + "/log":  http.StatusForbidden,
	} {
		if reply := harDownloadRequest(t, server, path, "log-editor", harEditor); reply.Code != want {
			t.Errorf("%s: %d, want %d", path, reply.Code, want)
		}
	}
}

// A changed log file is refused, as the download route refuses it; a
// line longer than the read bound is cut, not refused.
func TestDeviceLogHandlerVerifiesAndBoundsLines(t *testing.T) {
	server, record, _ := deviceLogFixture(t, time.Now().UTC().Add(-time.Hour))
	name, _ := protocol.DeviceArtifactName(protocol.ArtifactDeviceLog, deviceLogRecording, 1)
	path := filepath.Join(record.ArchivePath, name)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), len(original)), 0o600); err != nil {
		t.Fatal(err)
	}
	if reply := harDownloadRequest(t, server, deviceLogPath(""), "log-editor", harEditor); reply.Code != http.StatusConflict {
		t.Fatalf("a changed log was read: %d", reply.Code)
	}
	var buf bytes.Buffer
	if err := writeLongLine(&buf); err != nil {
		t.Fatal(err)
	}
	index, err := buildDeviceLogIndexFromBytes(t, buf.Bytes())
	if err != nil || index.Lines != 2 {
		t.Fatalf("index %+v: %v", index, err)
	}
}

func writeLongLine(buf *bytes.Buffer) error {
	if _, err := buf.WriteString(strings.Repeat("y", 3*maxDeviceLogLineBytes) + "\n"); err != nil {
		return err
	}
	_, err := buf.WriteString("short\n")
	return err
}

// buildDeviceLogIndexFromBytes indexes content and reads its first page.
func buildDeviceLogIndexFromBytes(t *testing.T, content []byte) (*deviceLogIndex, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "log.txt")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	index, err := buildDeviceLogIndex(context.Background(), file, protocol.DeviceLogInfo{}, deviceLogTimeBounds{})
	if err != nil {
		return nil, err
	}
	out := &DeviceSessionLog{}
	if err := scanDeviceLogPage(context.Background(), file, index, protocol.DeviceLogInfo{}, deviceLogTimeBounds{}, deviceLogQuery{cursor: 1, limit: 10}, time.Time{}, out); err != nil {
		return nil, err
	}
	if int64(len(out.Rows)) != index.Lines {
		t.Fatalf("%d rows of %d lines", len(out.Rows), index.Lines)
	}
	if index.Lines == 2 && (len(out.Rows[0].Text) != maxDeviceLogLineBytes || out.Rows[1].Text != "short" || out.Rows[1].Line != 2) {
		t.Fatalf("first row %d bytes, second %+v", len(out.Rows[0].Text), out.Rows[1])
	}
	return index, nil
}

// Concurrent readers share one index build; the index is cached per file
// and dropped with the run's other archive caches.
func TestDeviceLogHandlerConcurrentReadersShareTheIndex(t *testing.T) {
	server, _, _ := deviceLogFixture(t, time.Now().UTC().Add(-time.Hour))
	var wg sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = harDownloadRequest(t, server, deviceLogPath(fmt.Sprintf("limit=%d", i+1)), fmt.Sprintf("log-editor-%d", i), harEditor).Code
		}()
	}
	wg.Wait()
	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("reader %d: %d", i, code)
		}
	}
	caches := server.archiveReadCaches()
	if caches.deviceLogIndexes.len() != 1 || caches.deviceLogCatalogs.len() != 1 {
		t.Fatalf("%d indexes, %d catalogs cached", caches.deviceLogIndexes.len(), caches.deviceLogCatalogs.len())
	}
	caches.forgetRunArchiveCache("log-run")
	if caches.deviceLogIndexes.len() != 0 || caches.deviceLogCatalogs.len() != 0 {
		t.Fatal("the run's device log caches outlived it")
	}
}

// A caller past its share of drill-downs waits (429); a read past its
// deadline is a retryable 503.
func TestDeviceLogHandlerAdmission(t *testing.T) {
	server, _, _ := deviceLogFixture(t, time.Now().UTC().Add(-time.Hour))
	setTimeAnatomyCap(t, &archiveWaterfallCallerShares, newArchiveWaterfallShares())
	setTimeAnatomyCap(t, &archiveWaterfallCallerRequests, 1)
	for _, key := range []string{"subject:log-busy", "user:log-busy"} {
		release, ok := archiveWaterfallCallerShares.tryAcquire(key, 1)
		if !ok {
			t.Fatal("could not hold the caller's share")
		}
		defer release()
	}
	if reply := harDownloadRequest(t, server, deviceLogPath(""), "log-busy", harEditor); reply.Code != http.StatusTooManyRequests || reply.Header().Get("Retry-After") == "" {
		t.Fatalf("a caller past its share: %d (Retry-After %q)", reply.Code, reply.Header().Get("Retry-After"))
	}
	t.Setenv(envArchiveMaterializeTimeout, "50ms")
	setTimeAnatomyCap(t, &archiveWaterfallLoadHook, func(ctx context.Context) { <-ctx.Done() })
	reply := harDownloadRequest(t, server, deviceLogPath(""), "log-editor", harEditor)
	if reply.Code != http.StatusServiceUnavailable || reply.Header().Get("Retry-After") == "" {
		t.Fatalf("a read past its deadline: %d %s", reply.Code, reply.Body.String())
	}
}

// A local run writes a device log into its archive as a device artifact,
// described in the sessions sidecar; a distributed run's log is merged
// with its session, its description cleaned, and its omissions kept.
func TestRunArchiveKeepsDeviceLogs(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "local-log", Name: "local"}, RunArchiveProvenance{})
	if err != nil {
		t.Fatal(err)
	}
	offset, zone := int64(5), 60
	log := engine.ScrubbedDeviceLog{Kind: protocol.ArtifactDeviceLog, Group: "Mobile", VUserID: 2, Platform: "android", LogType: "logcat", Recording: deviceLogRecording, Sequence: 1,
		Text: []byte("a\nb\n"), Clock: protocol.DeviceLogClock{OffsetMs: &offset, DeviceUTCOffsetMinutes: &zone, MeasuredAt: time.Now().UTC()}}
	if err := writer.RecordDeviceLogArtifact(log); err != nil {
		t.Fatal(err)
	}
	if err := writer.RecordDeviceLogArtifact(log); err == nil {
		t.Fatal("a repeated log was kept")
	}
	// An empty log is no file and no omission.
	empty := log
	empty.Recording, empty.Text = deviceLogUnclocked, nil
	if err := writer.RecordDeviceLogArtifact(empty); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Finalize("COMPLETE", time.Now().UTC(), "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	name, _ := protocol.DeviceArtifactName(protocol.ArtifactDeviceLog, deviceLogRecording, 1)
	manifest := writer.manifest
	if len(manifest.DeviceArtifacts) != 1 || manifest.DeviceArtifacts[0].Name != name || manifest.DeviceArtifacts[0].Kind != protocol.ArtifactDeviceLog {
		t.Fatalf("manifest %+v", manifest.DeviceArtifacts)
	}
	described := false
	for _, descriptor := range manifest.Artifacts {
		described = described || descriptor.Name == name && descriptor.Format == "txt" && descriptor.RecordType == runArchiveDeviceRecordType
	}
	sessions, err := readDeviceEvidenceSidecar(writer.rootDir, manifest.DeviceEvidenceFile)
	if !described || err != nil || len(sessions) != 1 || sessions[0].Artifacts[0].Log == nil || sessions[0].Artifacts[0].Log.Lines != 2 || *sessions[0].Artifacts[0].Log.DeviceUTCOffsetMinutes != 60 {
		t.Fatalf("described %v, sessions %+v (%v)", described, sessions, err)
	}

	// Distributed: the generator's log is staged, merged and receipted.
	staging, working := t.TempDir(), t.TempDir()
	text := []byte("x\n")
	staged := filepath.Join(staging, name)
	if err := os.WriteFile(staged, text, 0o600); err != nil {
		t.Fatal(err)
	}
	entry := deviceEntry(name, protocol.ArtifactDeviceLog, text, 1)
	entry.SourceIdentity = "source-a"
	if !validDeclaredDeviceArtifact(entry) {
		t.Fatalf("a declared log %+v is invalid", entry)
	}
	var accepted []RunArchiveEvidenceArtifact
	accept := func(entry RunArchiveEvidenceArtifact) (string, error) {
		accepted = append(accepted, entry)
		return storage.EvidenceReceiptAccepted, nil
	}
	far := int64(1 << 50)
	bundle := remoteArchiveBundle{target: "a", deviceSource: "source-a", deviceArtifacts: []stagedRemoteHAR{{entry: entry, path: staged}}}
	sidecarEntry := RunArchiveEvidenceArtifact{Name: protocol.DeviceEvidenceSessionsFile, Kind: storage.EvidenceKindDeviceSessions, Fidelity: "native", SourceGeneration: "device_sessions", Sequence: 1, SHA256: strings.Repeat("d", 64), Bytes: 512, SourceIdentity: "source-a"}
	bundle.deviceSessions = &remoteDeviceSessions{entry: sidecarEntry, sessions: []protocol.DeviceEvidenceSession{{Recording: deviceLogRecording, Group: "Mobile", VUserID: 2,
		Artifacts: []protocol.DeviceEvidenceArtifactEntry{{Name: name, Kind: protocol.ArtifactDeviceLog, Sequence: 1, Log: &protocol.DeviceLogInfo{Platform: strings.Repeat("p", 500), DeviceLogClock: protocol.DeviceLogClock{OffsetMs: &far}}}},
		Omitted:   map[string]map[string]int64{protocol.ArtifactDeviceLog: {protocol.DeviceEvidenceOmittedArchiveQuota: 1}}}}}
	var merged RunArchiveManifest
	if err := mergeRemoteDeviceArtifacts(working, &merged, []remoteArchiveBundle{bundle}, accept, &archiveOutputBudget{root: working, remaining: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if len(merged.DeviceArtifacts) != 1 || merged.DeviceArtifacts[0].Name != name || len(accepted) != 2 || accepted[0].Kind != storage.EvidenceKindDeviceLog {
		t.Fatalf("merged %+v accepted %+v", merged.DeviceArtifacts, accepted)
	}
	mergedSessions, err := readDeviceEvidenceSidecar(working, merged.DeviceEvidenceFile)
	if err != nil || len(mergedSessions) != 1 {
		t.Fatalf("merged sessions %+v: %v", mergedSessions, err)
	}
	info := mergedSessions[0].Artifacts[0].Log
	if info == nil || len(info.Platform) > 256 || info.OffsetMs != nil || mergedSessions[0].Omitted[protocol.ArtifactDeviceLog][protocol.DeviceEvidenceOmittedArchiveQuota] != 1 {
		t.Fatalf("merged log %+v omitted %v", info, mergedSessions[0].Omitted)
	}
}

// deviceLogBlocksText is a clocked log of several index blocks: lines a
// second apart from start, a cut marker at the first line of block 3 after
// which the times jump an hour, a continuation at the first line of block
// 2, and one line with an outlying time (a reset clock) in block 4.
func deviceLogBlocksText(start time.Time) (string, int) {
	var lines []string
	at := start
	for line := 1; line <= 3000; line++ {
		switch {
		case line == deviceLogIndexBlockLines+1:
			lines = append(lines, "\tat continuation.Line(Main.java:1)")
			continue
		case line == 2*deviceLogIndexBlockLines+1:
			lines = append(lines, "… 9000 lines (900000 bytes) left out here: the device log reached its 16 MiB limit, so its start and its end are kept …")
			at = at.Add(time.Hour)
			continue
		case line == 3*deviceLogIndexBlockLines+10:
			lines = append(lines, deviceLogLine(start.AddDate(0, -5, 0), 0, 0, 7, "I", "Reset", "outlier"))
			continue
		}
		lines = append(lines, deviceLogLine(at, 0, 0, 4321, "I", "App", fmt.Sprintf("line %d", line)))
		at = at.Add(time.Second)
	}
	return strings.Join(lines, "\n") + "\n", len(lines)
}

// The sparse index seeks: a window in a later block reads from the block
// before it, a continuation at a block's first line takes the time of the
// last timed line before it, a window inside the cut shows the marker, an
// outlying time neither pulls the seek back nor ends a window, a cursor in
// the middle of a block resumes there, and a page stops at its read bound.
func TestDeviceLogIndexSeeksAcrossBlocks(t *testing.T) {
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	text, total := deviceLogBlocksText(start)
	path := filepath.Join(t.TempDir(), "log.txt")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	offset, zone := int64(0), 0
	info := protocol.DeviceLogInfo{Platform: "android", App: deviceLogApp, DeviceLogClock: protocol.DeviceLogClock{OffsetMs: &offset, DeviceUTCOffsetMinutes: &zone, MeasuredAt: start}}
	bounds := deviceLogPlausibleBounds(deviceLogRef{StartedAt: start, EndedAt: start.Add(2 * time.Hour), Info: &info})
	index, err := buildDeviceLogIndex(context.Background(), file, info, bounds)
	if err != nil || index.Lines != int64(total) || len(index.Blocks) != 6 || !index.Timed {
		t.Fatalf("index lines %d blocks %d: %v", index.Lines, len(index.Blocks), err)
	}
	page := func(query deviceLogQuery) DeviceSessionLog {
		t.Helper()
		if query.limit == 0 {
			query.limit = 5
		}
		if query.cursor == 0 {
			query.cursor = 1
		}
		out := &DeviceSessionLog{}
		if err := scanDeviceLogPage(context.Background(), file, index, info, bounds, query, start, out); err != nil {
			t.Fatal(err)
		}
		return *out
	}
	ms := func(d time.Duration) *int64 { v := d.Milliseconds(); return &v }
	// Line n (before the cut) is at start+(n-1)s, less one second from the
	// continuation on.
	mid := page(deviceLogQuery{fromMs: ms(700 * time.Second)})
	if !sameLines(deviceLogRowLines(mid), 702, 703, 704, 705, 706) || mid.ScannedLines > 2*deviceLogIndexBlockLines {
		t.Fatalf("mid-block window: %v after %d lines", deviceLogRowLines(mid), mid.ScannedLines)
	}
	// The continuation at block 2's first line takes line 512's time.
	if cont := page(deviceLogQuery{fromMs: ms(511 * time.Second), limit: 2}); !sameLines(deviceLogRowLines(cont), 512, 513) || cont.Rows[1].At != nil {
		t.Fatalf("continuation: %+v", cont.Rows)
	}
	// Inside the cut (between line 1024 and the hour later): the marker
	// first.
	cut := page(deviceLogQuery{fromMs: ms(30 * time.Minute), limit: 2})
	if !sameLines(deviceLogRowLines(cut), 1025, 1026) || !cut.Rows[0].Marker {
		t.Fatalf("window inside the cut: %v", deviceLogRowLines(cut))
	}
	// A window with an end, all of it inside the cut: the marker alone.
	inside := page(deviceLogQuery{fromMs: ms(30 * time.Minute), toMs: ms(31 * time.Minute), limit: 10})
	if !sameLines(deviceLogRowLines(inside), 1025) || !inside.Rows[0].Marker || inside.NextCursor != "" {
		t.Fatalf("a two-sided window inside the cut: %v cursor %q", deviceLogRowLines(inside), inside.NextCursor)
	}
	// The outlier is unplaced (its own time given) and does not end a
	// window that scans past it.
	outlier := page(deviceLogQuery{cursor: 3*deviceLogIndexBlockLines + 10, limit: 1})
	if row := outlier.Rows[0]; row.At != nil || row.LocalTime == "" || !strings.HasSuffix(row.Text, "outlier") {
		t.Fatalf("outlier row %+v", row)
	}
	window := page(deviceLogQuery{fromMs: ms(time.Hour + 1530*time.Second - time.Second), toMs: ms(time.Hour + 1560*time.Second), limit: 100})
	if len(window.Rows) < 20 || window.Rows[len(window.Rows)-1].At == nil {
		t.Fatalf("a window past the outlier: %v", deviceLogRowLines(window))
	}
	// A cursor in the middle of a block resumes there, within a window.
	resumed := page(deviceLogQuery{fromMs: ms(700 * time.Second), cursor: 900, limit: 2})
	if !sameLines(deviceLogRowLines(resumed), 900, 901) {
		t.Fatalf("cursor mid-block: %v", deviceLogRowLines(resumed))
	}
	// A filter that matches nothing stops at the read bound, partial.
	previous := maxDeviceLogScanBytes
	maxDeviceLogScanBytes = 4 << 10
	t.Cleanup(func() { maxDeviceLogScanBytes = previous })
	partial := page(deviceLogQuery{query: "no such text"})
	if len(partial.Rows) != 0 || !partial.Partial || partial.NextCursor == "" || partial.ScannedLines >= int64(total) {
		t.Fatalf("read bound: rows %d partial %v cursor %q scanned %d", len(partial.Rows), partial.Partial, partial.NextCursor, partial.ScannedLines)
	}
	// A window inside the cut whose filter matches nothing before the read
	// bound (past the marker, short of the end) still shows the cut
	// marker, then goes on.
	maxDeviceLogScanBytes = 64 << 10
	cutPartial := page(deviceLogQuery{fromMs: ms(30 * time.Minute), query: "no such text"})
	if !sameLines(deviceLogRowLines(cutPartial), 1025) || !cutPartial.Rows[0].Marker || !cutPartial.Partial || cutPartial.NextCursor == "" {
		t.Fatalf("a filtered window inside the cut at the read bound: %v partial %v cursor %q", deviceLogRowLines(cutPartial), cutPartial.Partial, cutPartial.NextCursor)
	}
}

// An object-store archive's device log is fetched when first read, checked
// against its manifest entry, then paged from the reader cache.
func TestDeviceLogHandlerReadsAnObjectStoreLog(t *testing.T) {
	server, fixture, _ := deviceLogFixture(t, time.Now().UTC().Add(-time.Hour))
	archive := newObjectStoreArchiveFrom(t, server, fixture, nil)
	first := readDeviceLog(t, archive.server, "limit=3")
	if !sameLines(deviceLogRowLines(first), 1, 2, 3) {
		t.Fatalf("first page %v", deviceLogRowLines(first))
	}
	opened := archive.opened.Load()
	if again := readDeviceLog(t, archive.server, "limit=3&cursor=4"); !sameLines(deviceLogRowLines(again), 4, 5, 6) {
		t.Fatalf("second page %v", deviceLogRowLines(again))
	}
	if archive.opened.Load() != opened || archive.hashes.Load() != 1 {
		t.Fatalf("the log was fetched again (%d opens) or hashed %d times", archive.opened.Load()-opened, archive.hashes.Load())
	}
	changedServer, changedFixture, _ := deviceLogFixture(t, time.Now().UTC().Add(-time.Hour))
	changed := newObjectStoreArchiveFrom(t, changedServer, changedFixture, func(name string, data []byte) []byte {
		if strings.HasPrefix(name, "device_log_") {
			return bytes.Repeat([]byte("z"), len(data))
		}
		return data
	})
	if reply := harDownloadRequest(t, changed.server, deviceLogPath(""), "log-editor", harEditor); reply.Code != http.StatusConflict {
		t.Fatalf("a changed object-store log was read: %d", reply.Code)
	}
}

// The crash menu lists Android 16's not-responding line, WindowManager's
// "ANR in Window{…}" (lab, Android 16), as well as ActivityManager's; the
// line after it that skips the ANR is not one. A tag holding a colon is
// kept whole.
func TestDeviceLogIndexListsWindowManagerNotResponding(t *testing.T) {
	lines := []string{
		"12-22 10:05:12.100  1542  2210 D WifiClientModeImpl[9154:wlan0]: updateLink…",
		"12-22 10:05:12.345  1542  1610 I WindowManager: ANR in Window{6217e3c u0 com.android.settings/com.android.settings.Settings}. Reason:Input dispatching timed out …",
		"12-22 10:05:12.350  1542  1610 I ActivityManager: Crashing app skipping ANR: …",
		"12-22 10:05:20.000  1542  1610 E ActivityManager: ANR in com.example.app (com.example.app/.MainActivity)",
		// One event of another device version: WindowManager's line, then
		// ActivityManager's after the trace dump, listed once (the first).
		"12-22 10:06:00.000  1542  1610 I WindowManager: ANR in Window{a1b2c3 u0 com.foo/com.foo.Main}. Reason:Input dispatching timed out",
		"12-22 10:06:04.000  1542  1610 E ActivityManager: ANR in com.foo:remote (com.foo/.Main)",
		// The same app 40 s later is another event.
		"12-22 10:06:44.000  1542  1610 E ActivityManager: ANR in com.foo (com.foo/.Main)",
		// Another app's line between one event's two lines: the app's
		// second line is still not listed again; the other app is.
		"12-22 10:08:00.000  1542  1610 I WindowManager: ANR in Window{d4e5f6 u0 com.foo/com.foo.Main}. Reason:Input dispatching timed out",
		"12-22 10:08:02.000  1542  1610 E ActivityManager: ANR in com.android.systemui",
		"12-22 10:08:05.000  1542  1610 E ActivityManager: ANR in com.foo (com.foo/.Main)",
	}
	path := filepath.Join(t.TempDir(), "log.txt")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info := protocol.DeviceLogInfo{Platform: "android", Apps: []string{"com.android.settings"}}
	index, err := buildDeviceLogIndex(context.Background(), file, info, deviceLogTimeBounds{})
	if err != nil {
		t.Fatal(err)
	}
	if len(index.Crashes) != 6 || index.Crashes[2].Line != 5 || index.Crashes[2].Process != "com.foo" || index.Crashes[3].Line != 7 ||
		index.Crashes[4].Line != 8 || index.Crashes[4].Process != "com.foo" || index.Crashes[5].Line != 9 || index.Crashes[5].Process != "com.android.systemui" {
		t.Fatalf("crashes %+v", index.Crashes)
	}
	if window := index.Crashes[0]; window.Line != 2 || window.Kind != "app_not_responding" || window.Process != "com.android.settings" || !window.App {
		t.Fatalf("WindowManager ANR %+v", window)
	}
	if activity := index.Crashes[1]; activity.Line != 4 || activity.Kind != "app_not_responding" || activity.Process != "com.example.app" || activity.App {
		t.Fatalf("ActivityManager ANR %+v", activity)
	}
	out := &DeviceSessionLog{}
	if err := scanDeviceLogPage(context.Background(), file, index, info, deviceLogTimeBounds{}, deviceLogQuery{cursor: 1, limit: 10}, time.Time{}, out); err != nil {
		t.Fatal(err)
	}
	if len(out.Rows) != 10 || out.Rows[0].Tag != "WifiClientModeImpl[9154:wlan0]" || !out.Rows[1].Crash || out.Rows[2].Crash || !out.Rows[3].Crash {
		t.Fatalf("rows %+v", out.Rows)
	}
}
