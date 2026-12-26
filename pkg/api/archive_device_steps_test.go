package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// writeDeviceStepTransactions writes the device fixture's transactions: two
// steps of Mobile VUser 1 (written in end order, the later-starting one
// first), its business transaction, a step of another VUser and of another
// group's VUser 1, a VUser whose session never reached the device, and one
// whose only passed step needed no command (a wait).
func writeDeviceStepTransactions(t *testing.T, dir string, at time.Time) {
	t.Helper()
	rows := []TransactionEvent{
		{EventID: "tap", Timestamp: at.Add(2 * time.Second), Group: "Mobile", VUserID: 1, Iteration: 1, ActionName: "Tap login", DurationMs: 1500, Success: false, ErrorMessage: "app crashed: java.lang.IllegalStateException",
			PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: "single"}, NetworkProfile: "3g",
			ProtocolEvidence: map[string]any{
				deviceStepEvidenceKey:                map[string]any{"settle": "none", "command_ms": 300.5, "recording": deviceRecording, "step": 2},
				deviceCrashEvidenceKey:               map[string]any{"kind": "app_crash", "source": "log", "app": "com.example.app", "exception": "java.lang.IllegalStateException", "timestamp": "2026-12-21T10:00:02Z", "frames": []any{"at com.example.Login.onTap"}},
				protocol.DeviceScreenshotEvidenceKey: map[string]any{"artifact": deviceShotName, "step": 2},
				"device_observer":                    map[string]any{"provider": "generic"},
			}},
		{EventID: "open", Timestamp: at, Group: "Mobile", VUserID: 1, Iteration: 1, ActionName: "Open app", DurationMs: 820, Success: true,
			ProtocolEvidence: map[string]any{
				deviceStepEvidenceKey:   map[string]any{"settle": "ready", "ui_ms": 820, "command_ms": 120, "hub_rtt_ms": 40, "ui_resolution_ms": 50, "sent_offset_ms": 180, "recording": deviceRecording, "step": 1},
				deviceLaunchEvidenceKey: map[string]any{"mode": "cold", "counted_as": "cold", "launch_ms": 820, "os_state": "COLD"},
			}},
		{EventID: "login", Timestamp: at, Group: "Mobile", VUserID: 1, Iteration: 1, ActionName: "Login", Population: "transaction", BusinessTransaction: true, DurationMs: 2400, Success: false},
		{EventID: "other-vuser", Timestamp: at, Group: "Mobile", VUserID: 2, ActionName: "Open app", DurationMs: 700, Success: true},
		{EventID: "other-group", Timestamp: at, Group: "Load", VUserID: 1, ActionName: "GET /", DurationMs: 30, Success: true},
		{EventID: "never", Timestamp: at, Group: "Mobile", VUserID: 3, ActionName: "Open app", DurationMs: 0, Success: false, ErrorMessage: "session lost: could not create the appium session"},
		{EventID: "wait", Timestamp: at, Group: "Mobile", VUserID: 4, ActionName: "Wait", DurationMs: 500, Success: true},
		{EventID: "unsent", Timestamp: at.Add(time.Second), Group: "Mobile", VUserID: 4, ActionName: "Tap", DurationMs: 5000, Success: false, ErrorMessage: "element not found"},
	}
	var lines []string
	for _, row := range rows {
		data, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(data))
	}
	if err := os.WriteFile(filepath.Join(dir, "transactions.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func deviceStepsPath(group string, vuser int) string {
	return deviceBase + "/sessions/" + DeviceSessionKey(group, vuser) + "/steps"
}

func TestDeviceSessionStepsHandler(t *testing.T) {
	server, record := deviceEvidenceFixture(t)
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	writeDeviceStepTransactions(t, record.ArchivePath, at)

	t.Run("rows", func(t *testing.T) {
		reply := harDownloadRequest(t, server, deviceStepsPath("Mobile", 1), "device-viewer", harViewer)
		if reply.Code != http.StatusOK {
			t.Fatalf("steps: %d %s", reply.Code, reply.Body.String())
		}
		if strings.Contains(reply.Body.String(), "device_observer") || strings.Contains(reply.Body.String(), "Login\"") {
			t.Fatalf("the steps carry more than step rows: %s", reply.Body.String())
		}
		var steps DeviceSessionSteps
		if err := json.Unmarshal(reply.Body.Bytes(), &steps); err != nil {
			t.Fatal(err)
		}
		if steps.Group != "Mobile" || steps.VUserID != 1 || steps.SessionKey != DeviceSessionKey("Mobile", 1) || steps.Clock != "generator" || steps.Total != 2 || len(steps.Steps) != 2 || steps.Truncated || steps.FailureReason != "" {
			t.Fatalf("steps %+v", steps)
		}
		open, tap := steps.Steps[0], steps.Steps[1]
		// Placed by start, not by the order the rows ended in.
		if open.EventID != "open" || tap.EventID != "tap" || !open.StartedAt.Equal(at) {
			t.Fatalf("order %s, %s", open.EventID, tap.EventID)
		}
		if open.UIMs == nil || *open.UIMs != 820 || *open.CommandMs != 120 || *open.HubRTTMs != 40 || *open.ResolutionMs != 50 || open.SentOffsetMs == nil || *open.SentOffsetMs != 180 || open.Settle != "ready" || open.Recording != deviceRecording || open.Step != 1 || !open.Success {
			t.Fatalf("open %+v", open)
		}
		if open.Launch == nil || open.Launch.Mode != "cold" || open.Launch.LaunchMs == nil || *open.Launch.LaunchMs != 820 || open.HasCrash {
			t.Fatalf("open launch %+v", open.Launch)
		}
		if tap.UIMs != nil || tap.SentOffsetMs != nil || tap.CommandMs == nil || *tap.CommandMs != 300.5 || tap.Step != 2 || tap.Success || tap.Error == "" || tap.Transition != "single" || tap.NetworkProfile != "3g" || tap.Screenshot != deviceShotName {
			t.Fatalf("tap %+v", tap)
		}
		if !tap.HasCrash || tap.Crash == nil || tap.Crash.Kind != "app_crash" || tap.Crash.Exception != "java.lang.IllegalStateException" || len(tap.Crash.Frames) != 1 || tap.Crash.Timestamp == "" {
			t.Fatalf("tap crash %+v", tap.Crash)
		}
	})

	t.Run("role check", func(t *testing.T) {
		if reply := harDownloadRequest(t, server, deviceStepsPath("Mobile", 1), "device-editor", harEditor); reply.Code != http.StatusOK {
			t.Fatalf("an editor read the steps: %d", reply.Code)
		}
		if reply := harDownloadRequest(t, server, deviceStepsPath("Mobile", 1), "device-user", harOtherEditor); reply.Code != http.StatusForbidden {
			t.Fatalf("another project's editor read device steps: %d", reply.Code)
		}
	})

	t.Run("unknown session", func(t *testing.T) {
		if reply := harDownloadRequest(t, server, deviceStepsPath("Mobile", 9), "device-viewer", harViewer); reply.Code != http.StatusNotFound {
			t.Fatalf("an unknown VUser: %d", reply.Code)
		}
		if reply := harDownloadRequest(t, server, deviceStepsPath("Nobody", 1), "device-viewer", harViewer); reply.Code != http.StatusNotFound {
			t.Fatalf("an unknown group: %d", reply.Code)
		}
		// The group's shared init and teardown, which this run has none of.
		if reply := harDownloadRequest(t, server, deviceStepsPath("Mobile", sharedLifecycleVUserID), "device-viewer", harViewer); reply.Code != http.StatusNotFound {
			t.Fatalf("no shared session: %d", reply.Code)
		}
		for _, key := range []string{"x.TW9iaWxl", "1", "-2.TW9iaWxl", "+1.TW9iaWxl", "01.TW9iaWxl", "1.%21%21", "1_0.TW9iaWxl",
			// Past the engine's int: refused, not wrapped.
			"9223372036854775808.TW9iaWxl", "99999999999999999999.TW9iaWxl"} {
			if reply := harDownloadRequest(t, server, deviceBase+"/sessions/"+key+"/steps", "device-viewer", harViewer); reply.Code != http.StatusBadRequest {
				t.Fatalf("key %q: %d", key, reply.Code)
			}
		}
		if reply := harDownloadRequest(t, server, "/api/v1/tests/no-such-run/archive/device/sessions/"+DeviceSessionKey("Mobile", 1)+"/steps", "device-viewer", harViewer); reply.Code != http.StatusNotFound && reply.Code != http.StatusForbidden {
			t.Fatalf("an unknown run: %d", reply.Code)
		}
	})

	t.Run("session that never reached the device", func(t *testing.T) {
		reply := harDownloadRequest(t, server, deviceStepsPath("Mobile", 3), "device-viewer", harViewer)
		var steps DeviceSessionSteps
		if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &steps) != nil {
			t.Fatalf("steps: %d %s", reply.Code, reply.Body.String())
		}
		if !strings.Contains(steps.FailureReason, "could not create the appium session") || len(steps.Steps) != 1 || steps.Steps[0].Success {
			t.Fatalf("steps %+v", steps)
		}
	})

	t.Run("a passed step with no device timing", func(t *testing.T) {
		// The wait passed, so the lane draws the steps, not the first error.
		steps := readDeviceStepsReply(t, server, deviceStepsPath("Mobile", 4))
		if steps.FailureReason != "" || len(steps.Steps) != 2 {
			t.Fatalf("steps %+v", steps)
		}
	})
}

func TestDeviceSessionKeyRoundTrips(t *testing.T) {
	for _, tc := range []struct {
		group string
		vuser int
	}{{"Mobile", 1}, {"", 0}, {"iOS / Android · 设备", 12}, {"a.b.c", 7},
		// A distributed run's later groups have ids in shard namespaces past
		// 2^31.
		{"Mobile", 2147483648}, {"Mobile", 4294967294}, {"Mobile", math.MaxInt64},
		// The group's shared init and teardown.
		{"Mobile", -1}} {
		key := DeviceSessionKey(tc.group, tc.vuser)
		if strings.ContainsAny(key, "/?#%") {
			t.Fatalf("key %q is not one path segment", key)
		}
		group, vuser, ok := parseDeviceSessionKey(key)
		if !ok || group != tc.group || vuser != tc.vuser {
			t.Fatalf("%q -> %q %d %v", key, group, vuser, ok)
		}
	}
	for _, key := range []string{"-2.TW9iaWxl", "-01.TW9iaWxl", "-.TW9iaWxl", "+1.TW9iaWxl", "-1TW9iaWxl"} {
		if _, _, ok := parseDeviceSessionKey(key); ok {
			t.Fatalf("key %q was read", key)
		}
	}
	accumulator := newArchiveDeviceSessionAccumulator()
	accumulator.keep("Mobile", 4, time.Now(), map[string]any{"provider": "generic"})
	if sessions := accumulator.result(); len(sessions) != 1 || sessions[0].SessionKey != DeviceSessionKey("Mobile", 4) {
		t.Fatalf("report sessions %+v", sessions)
	}
}

func writeDeviceStepLines(t *testing.T, dir string, lines []string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "transactions.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func deviceStepLine(t *testing.T, row TransactionEvent) string {
	t.Helper()
	data, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func readDeviceStepsReply(t *testing.T, server *Server, path string) DeviceSessionSteps {
	t.Helper()
	reply := harDownloadRequest(t, server, path, "device-viewer", harViewer)
	var steps DeviceSessionSteps
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &steps) != nil {
		t.Fatalf("%s: %d %s", path, reply.Code, reply.Body.String())
	}
	return steps
}

// The first VUser of a group has id 0 (vuser_id left out of its rows) and a
// distributed group's VUsers have ids past 2^31: both read their own rows.
// A line that cannot be decoded is skipped: one of another group, or of
// another VUser, never touches the lane; one of the lane's own counts as
// unreadable, and the steps it could read are still served.
func TestDeviceSessionStepsVUserZeroLargeIDsAndUnreadableLines(t *testing.T) {
	server, record := deviceEvidenceFixture(t)
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	const shard = 4294967294
	lines := []string{
		deviceStepLine(t, TransactionEvent{EventID: "zero-open", Timestamp: at, Group: "Mobile", ActionName: "Open app", DurationMs: 800, Success: true,
			ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "ready", "ui_ms": 700}}}),
		`{"event_id":"load-broken","group":"Load","vuser_id":5,"action_name":`,
		deviceStepLine(t, TransactionEvent{EventID: "one-open", Timestamp: at, Group: "Mobile", VUserID: 1, ActionName: "Open app", DurationMs: 600, Success: true,
			ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "ready", "ui_ms": 500}}}),
		`{"event_id":"seven-broken","group":"Mobile","vuser_id":7,"action_name":`,
		`{"event_id":"zero-broken","group":"Mobile","action_name":`,
		deviceStepLine(t, TransactionEvent{EventID: "zero-tap", Timestamp: at.Add(time.Second), Group: "Mobile", ActionName: "Tap", DurationMs: 300, Success: true,
			ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "none", "command_ms": 300}}}),
		deviceStepLine(t, TransactionEvent{EventID: "shard-open", Timestamp: at, Group: "Tablet", VUserID: shard, ActionName: "Open app", DurationMs: 900, Success: true,
			ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "ready", "ui_ms": 880}}}),
		// A name that JSON escapes differently with and without HTML escaping.
		deviceStepLine(t, TransactionEvent{EventID: "escaped", Timestamp: at, Group: "Phones <EU> & UK", VUserID: 2, ActionName: "Open app", DurationMs: 400, Success: true}),
	}
	lines = append(lines, `{"event_id":"raw","timestamp":"2026-12-21T10:00:01Z","group":"Phones <EU> & UK","vuser_id":2,"action_name":"Tap","duration_ms":100,"success":true}`)
	writeDeviceStepLines(t, record.ArchivePath, lines)

	zero := readDeviceStepsReply(t, server, deviceStepsPath("Mobile", 0))
	if zero.VUserID != 0 || zero.Total != 2 || len(zero.Steps) != 2 || zero.Steps[0].EventID != "zero-open" || zero.Steps[1].EventID != "zero-tap" || zero.UnreadableRows != 1 {
		t.Fatalf("VUser 0: %+v", zero)
	}
	one := readDeviceStepsReply(t, server, deviceStepsPath("Mobile", 1))
	if one.Total != 1 || one.Steps[0].EventID != "one-open" || one.UnreadableRows != 0 {
		t.Fatalf("VUser 1 read another VUser's broken line: %+v", one)
	}
	// Only unreadable lines: the lane says so rather than not found.
	seven := readDeviceStepsReply(t, server, deviceStepsPath("Mobile", 7))
	if seven.Total != 0 || len(seven.Steps) != 0 || seven.UnreadableRows != 1 {
		t.Fatalf("VUser 7: %+v", seven)
	}
	sharded := readDeviceStepsReply(t, server, deviceStepsPath("Tablet", shard))
	if sharded.VUserID != shard || sharded.SessionKey != DeviceSessionKey("Tablet", shard) || sharded.Total != 1 || sharded.Steps[0].EventID != "shard-open" {
		t.Fatalf("sharded VUser: %+v", sharded)
	}
	escaped := readDeviceStepsReply(t, server, deviceStepsPath("Phones <EU> & UK", 2))
	if escaped.Total != 2 {
		t.Fatalf("a group whose name JSON escapes two ways: %+v", escaped)
	}
}

// A session with more steps than one response holds keeps its earliest by
// start (rows are written as steps end, here latest first), says it was cut,
// and gives crash excerpts to the earliest crashes it kept.
func TestDeviceSessionStepsKeepTheEarliestAndCapCrashExcerpts(t *testing.T) {
	server, record := deviceEvidenceFixture(t)
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	total := 2*maxDeviceSessionStepRows + 10
	crashes := maxDeviceStepCrashExcerpts + 10
	lines := make([]string, 0, total)
	for i := total - 1; i >= 0; i-- {
		row := TransactionEvent{EventID: fmt.Sprintf("s%05d", i), Timestamp: at.Add(time.Duration(i) * time.Millisecond), Group: "Mobile", VUserID: 1, ActionName: "Tap", DurationMs: 1, Success: true,
			ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "none", "command_ms": 1}}}
		if i < crashes {
			row.Success = false
			row.ProtocolEvidence[deviceCrashEvidenceKey] = map[string]any{"kind": "app_crash", "exception": "E"}
		}
		lines = append(lines, deviceStepLine(t, row))
	}
	writeDeviceStepLines(t, record.ArchivePath, lines)
	steps := readDeviceStepsReply(t, server, deviceStepsPath("Mobile", 1))
	if !steps.Truncated || steps.Total != total || len(steps.Steps) != maxDeviceSessionStepRows {
		t.Fatalf("truncated %v, total %d, %d rows", steps.Truncated, steps.Total, len(steps.Steps))
	}
	if steps.Steps[0].EventID != "s00000" || steps.Steps[len(steps.Steps)-1].EventID != fmt.Sprintf("s%05d", maxDeviceSessionStepRows-1) {
		t.Fatalf("kept %s .. %s, want the earliest", steps.Steps[0].EventID, steps.Steps[len(steps.Steps)-1].EventID)
	}
	for i, step := range steps.Steps[:crashes] {
		if !step.HasCrash || (step.Crash != nil) != (i < maxDeviceStepCrashExcerpts) {
			t.Fatalf("crash %d: flag %v, excerpt %v (the earliest %d carry one)", i, step.HasCrash, step.Crash != nil, maxDeviceStepCrashExcerpts)
		}
	}
}

// At most maxDeviceStepCrashExcerpts excerpts are held while scanning: a
// crash that starts early but was written late gets its excerpt back from a
// second read, so the earliest crashes kept still carry theirs.
func TestDeviceSessionStepsRefillCrashExcerptsWrittenLate(t *testing.T) {
	server, record := deviceEvidenceFixture(t)
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	crashRow := func(i int) string {
		return deviceStepLine(t, TransactionEvent{EventID: fmt.Sprintf("c%04d", i), Timestamp: at.Add(time.Duration(i) * time.Millisecond), Group: "Mobile", VUserID: 1, ActionName: "Tap", DurationMs: 1,
			ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"settle": "none", "command_ms": 1}, deviceCrashEvidenceKey: map[string]any{"kind": "app_crash", "exception": fmt.Sprintf("E%d", i)}}})
	}
	late := maxDeviceStepCrashExcerpts + 100
	lines := make([]string, 0, late+10)
	for i := range late {
		lines = append(lines, crashRow(1000+i))
	}
	for i := range 10 {
		lines = append(lines, crashRow(i))
	}
	writeDeviceStepLines(t, record.ArchivePath, lines)
	steps := readDeviceStepsReply(t, server, deviceStepsPath("Mobile", 1))
	if len(steps.Steps) != late+10 || steps.Steps[0].EventID != "c0000" {
		t.Fatalf("%d rows, first %s", len(steps.Steps), steps.Steps[0].EventID)
	}
	for i, step := range steps.Steps {
		wantExcerpt := i < maxDeviceStepCrashExcerpts
		if !step.HasCrash || (step.Crash != nil) != wantExcerpt {
			t.Fatalf("step %d (%s): flag %v, excerpt %v", i, step.EventID, step.HasCrash, step.Crash != nil)
		}
		var n int
		if _, err := fmt.Sscanf(step.EventID, "c%d", &n); err != nil {
			t.Fatal(err)
		}
		if wantExcerpt && step.Crash.Exception != fmt.Sprintf("E%d", n) {
			t.Fatalf("step %s carries excerpt %q", step.EventID, step.Crash.Exception)
		}
	}
}

// A session's steps are read once and served from the cache until the
// run's archive caches are forgotten; a session the archive does not have
// is remembered as missing.
func TestDeviceSessionStepsCache(t *testing.T) {
	server, record := deviceEvidenceFixture(t)
	setTimeAnatomyCap(t, &archiveWaterfallMisses, newArchiveWaterfallMissCache())
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	step := func(id string, vuser int) string {
		return deviceStepLine(t, TransactionEvent{EventID: id, Timestamp: at, Group: "Mobile", VUserID: vuser, ActionName: "Tap", DurationMs: 1, Success: true})
	}
	writeDeviceStepLines(t, record.ArchivePath, []string{step("first", 1)})
	if first := readDeviceStepsReply(t, server, deviceStepsPath("Mobile", 1)); first.Total != 1 || first.Steps[0].EventID != "first" {
		t.Fatalf("first read %+v", first)
	}
	if reply := harDownloadRequest(t, server, deviceStepsPath("Mobile", 9), "device-viewer", harViewer); reply.Code != http.StatusNotFound {
		t.Fatalf("VUser 9 before it has rows: %d", reply.Code)
	}
	writeDeviceStepLines(t, record.ArchivePath, []string{step("second", 1), step("nine", 9)})
	if cached := readDeviceStepsReply(t, server, deviceStepsPath("Mobile", 1)); cached.Steps[0].EventID != "first" {
		t.Fatalf("the second read was not served from the cache: %+v", cached)
	}
	if reply := harDownloadRequest(t, server, deviceStepsPath("Mobile", 9), "device-viewer", harViewer); reply.Code != http.StatusNotFound {
		t.Fatalf("a missing session was not remembered: %d", reply.Code)
	}
	server.archiveReadCaches().forgetRunArchiveCache(record.TestID)
	if fresh := readDeviceStepsReply(t, server, deviceStepsPath("Mobile", 1)); fresh.Steps[0].EventID != "second" {
		t.Fatalf("forgetting the run's caches kept its device steps: %+v", fresh)
	}
}

// Steps are read like an archive drill-down: past a caller's share the
// request is answered 429 at once, and a read that runs out of time is a
// retryable 503, not a server error.
func TestDeviceSessionStepsAdmission(t *testing.T) {
	server, record := deviceEvidenceFixture(t)
	writeDeviceStepTransactions(t, record.ArchivePath, time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC))
	setTimeAnatomyCap(t, &archiveWaterfallCallerShares, newArchiveWaterfallShares())
	setTimeAnatomyCap(t, &archiveWaterfallCallerRequests, 1)
	for _, key := range []string{"subject:device-busy", "user:device-busy"} {
		release, ok := archiveWaterfallCallerShares.tryAcquire(key, 1)
		if !ok {
			t.Fatal("could not hold the caller's share")
		}
		defer release()
	}
	if reply := harDownloadRequest(t, server, deviceStepsPath("Mobile", 1), "device-busy", harViewer); reply.Code != http.StatusTooManyRequests || reply.Header().Get("Retry-After") == "" {
		t.Fatalf("a caller past its share: %d (Retry-After %q)", reply.Code, reply.Header().Get("Retry-After"))
	}

	t.Setenv(envArchiveMaterializeTimeout, "50ms")
	setTimeAnatomyCap(t, &archiveWaterfallLoadHook, func(ctx context.Context) { <-ctx.Done() })
	reply := harDownloadRequest(t, server, deviceStepsPath("Mobile", 2), "device-viewer", harViewer)
	if reply.Code != http.StatusServiceUnavailable || reply.Header().Get("Retry-After") == "" {
		t.Fatalf("a read past its deadline: %d %s", reply.Code, reply.Body.String())
	}
}

// The report lists the Appium groups' VUsers that wrote rows but have no
// session record, no successful row and no row that reached the device,
// with their first error, so each gets a lane. A VUser of an older archive
// (written before the session record) that ran steps is not listed; a load
// group's VUsers and business transactions do not count.
func TestArchiveDeviceSessionsListUnopenedVUsers(t *testing.T) {
	sessions := newArchiveDeviceSessionAccumulator()
	sessions.watchAppiumGroups([]TestGroup{{Name: "Mobile", Protocol: "appium"}, {Name: "Load", Protocol: "http"}})
	sessions.merge(TransactionEvent{Group: "Mobile", VUserID: 1, Success: true, ProtocolEvidence: map[string]any{"device_observer": map[string]any{"provider": "local", "platform": "Android"}}})
	sessions.merge(TransactionEvent{Group: "Mobile", VUserID: 2, ErrorMessage: "session lost: could not create the appium session"})
	sessions.merge(TransactionEvent{Group: "Mobile", VUserID: 2, ErrorMessage: "the appium session is not open"})
	sessions.merge(TransactionEvent{Group: "Mobile", VUserID: 2, BusinessTransaction: true, Population: "transaction", ErrorMessage: "Login failed"})
	// An older archive's VUser: steps, some failed, no session record.
	sessions.merge(TransactionEvent{Group: "Mobile", VUserID: 0, ErrorMessage: "element not found"})
	sessions.merge(TransactionEvent{Group: "Mobile", VUserID: 0, Success: true})
	// Every step failed, but they reached the device.
	sessions.merge(TransactionEvent{Group: "Mobile", VUserID: 4, ErrorMessage: "element not found", ProtocolEvidence: map[string]any{deviceStepEvidenceKey: map[string]any{"command_ms": 12}}})
	// The engine's row for a VUser whose Init failed.
	sessions.merge(TransactionEvent{Group: "Mobile", VUserID: 5, ActionName: "Device session", Phase: "init", ErrorMessage: "start the appium session: no device available"})
	sessions.merge(TransactionEvent{Group: "Load", VUserID: 3, ErrorMessage: "connection refused"})
	got, omitted := sessions.unopened()
	if omitted != 0 || len(got) != 2 {
		t.Fatalf("unopened %+v, %d omitted", got, omitted)
	}
	if got[0].VUserID != 2 || got[0].SessionKey != DeviceSessionKey("Mobile", 2) || got[0].Steps != 2 || got[0].FailedSteps != 2 || got[0].FailureReason != "session lost: could not create the appium session" {
		t.Fatalf("VUser 2: %+v", got[0])
	}
	if got[1].VUserID != 5 || got[1].Steps != 1 || got[1].FailedSteps != 1 || got[1].FailureReason != "start the appium session: no device available" {
		t.Fatalf("VUser 5: %+v", got[1])
	}

	many := newArchiveDeviceSessionAccumulator()
	many.watchAppiumGroups([]TestGroup{{Name: "Fleet", Protocol: "Appium"}})
	for vuser := range maxDeviceSessionsUnopened + 4 {
		many.merge(TransactionEvent{Group: "Fleet", VUserID: vuser, ErrorMessage: "no device"})
	}
	if listed, omitted := many.unopened(); len(listed) != maxDeviceSessionsUnopened || omitted != 4 {
		t.Fatalf("%d listed, %d omitted", len(listed), omitted)
	}
	if listed, _ := newArchiveDeviceSessionAccumulator().unopened(); listed != nil {
		t.Fatal("a run with no Appium group lists VUsers")
	}
}

// Past maxDeviceSessionAttempts followed VUsers, each further VUser with no
// sign its session opened is counted once, however many rows it wrote, and
// one with any row that shows it opened is not counted, before or after
// its failed rows.
func TestArchiveDeviceSessionsCountDroppedVUsersOnce(t *testing.T) {
	sessions := newArchiveDeviceSessionAccumulator()
	sessions.watchAppiumGroups([]TestGroup{{Name: "Fleet", Protocol: "appium"}})
	for vuser := range maxDeviceSessionAttempts {
		sessions.attempts[deviceSessionKey{group: "Fleet", vuser: vuser}] = &deviceSessionAttempt{steps: 1, opened: true}
	}
	for range 3 {
		sessions.merge(TransactionEvent{Group: "Fleet", VUserID: maxDeviceSessionAttempts, ErrorMessage: "no device"})
	}
	sessions.merge(TransactionEvent{Group: "Fleet", VUserID: maxDeviceSessionAttempts + 1, ErrorMessage: "element not found"})
	sessions.merge(TransactionEvent{Group: "Fleet", VUserID: maxDeviceSessionAttempts + 1, Success: true})
	sessions.merge(TransactionEvent{Group: "Fleet", VUserID: maxDeviceSessionAttempts + 2, Success: true})
	// Opened first, then a failed row: still opened.
	sessions.merge(TransactionEvent{Group: "Fleet", VUserID: maxDeviceSessionAttempts + 3, Success: true})
	sessions.merge(TransactionEvent{Group: "Fleet", VUserID: maxDeviceSessionAttempts + 3, ErrorMessage: "element not found"})
	if listed, omitted := sessions.unopened(); len(listed) != 0 || omitted != 1 {
		t.Fatalf("%d listed, %d omitted, want 0 and 1", len(listed), omitted)
	}
}

// Through the archive: the report names the unopened VUser and its error,
// and the steps route serves that VUser's failure reason.
func TestArchiveReportListsUnopenedDeviceSessions(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "device-unopened", Name: "Device"}, RunArchiveProvenance{Groups: []TestGroup{{Name: "Mobile", Protocol: "appium"}}})
	if err != nil {
		t.Fatal(err)
	}
	results := []*protocol.Result{
		{Group: "Mobile", VUserID: 1, ActionName: "Open app", StartTime: at, Success: true, ProtocolEvidence: map[string]any{"device_observer": map[string]any{"provider": "local", "platform": "Android"}}},
		// The row the engine writes when an Appium VUser's Init fails.
		{Group: "Mobile", VUserID: 2, ActionName: "Device session", Phase: "init", DependencyType: "appium", StartTime: at, ErrorMessage: "start the appium session: could not create the appium session"},
		// A VUser with no session record that ran a step is not listed.
		{Group: "Mobile", VUserID: 3, ActionName: "Open app", StartTime: at, Success: true},
	}
	for _, result := range results {
		if err := writer.RecordResult(result); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := writer.Finalize("COMPLETE", at.Add(time.Second), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(archive)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.DeviceSessions) != 1 || len(report.DeviceSessionsUnopened) != 1 || report.DeviceSessionsUnopenedOmitted != 0 {
		t.Fatalf("sessions %+v, unopened %+v", report.DeviceSessions, report.DeviceSessionsUnopened)
	}
	if unopened := report.DeviceSessionsUnopened[0]; unopened.VUserID != 2 || unopened.FailedSteps != 1 || !strings.Contains(unopened.FailureReason, "could not create the appium session") {
		t.Fatalf("unopened %+v", unopened)
	}
}

// The session of a group's shared init (VUser -1) is no device observer: the
// report lists it when it did not open, and the device SLAs do not call the
// run's devices unopened for it.
func TestSharedLifecycleSessionIsNoUnopenedDeviceForTheSLAs(t *testing.T) {
	sessions := newMetricSLADeviceSessions([]TestGroup{{Name: "Mobile", Protocol: "appium"}})
	failed := TransactionEvent{Group: "Mobile", VUserID: sharedLifecycleVUserID, ActionName: metricSLADeviceSessionAction, Phase: "init", ErrorMessage: "the session did not open"}
	sessions.sessions.merge(failed)
	if listed, _ := sessions.sessions.unopened(); len(listed) != 1 || listed[0].VUserID != sharedLifecycleVUserID {
		t.Fatalf("the report lists %+v", listed)
	}
	if names, more := sessions.unopened(); len(names) != 0 || more != 0 {
		t.Fatalf("the device SLAs name %q and %d more", names, more)
	}
	failed.VUserID = 3
	sessions.sessions.merge(failed)
	if names, _ := sessions.unopened(); !slices.Equal(names, []string{"Mobile VUser 3"}) {
		t.Fatalf("the device SLAs name %q", names)
	}
}
