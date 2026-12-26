package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Device session steps (MP4.2): the run report's device lanes read one
// device observer VUser's steps from the archive's transactions: when each
// started (on the generator clock, the clock the load metrics use), its
// perceived time and the parts of it, its outcome, and what evidence it
// carries (a screenshot, a crash excerpt, a launch). The rows come from
// transactions.jsonl, which a viewer may already read, so the route needs
// view access; the pixels a row names stay behind the editor-only artifact
// route.

const (
	// deviceSessionStepsVersion is the steps response's version.
	deviceSessionStepsVersion = 1
	// maxDeviceSessionStepRows bounds the steps one response carries; a
	// session with more is cut at its earliest steps and says so.
	maxDeviceSessionStepRows = 20_000
	// maxDeviceStepCrashExcerpts bounds the crash excerpts one response
	// carries; later crash rows keep their flag without the excerpt.
	maxDeviceStepCrashExcerpts = 500
	// maxDeviceStepErrorRunes bounds a step's error message.
	maxDeviceStepErrorRunes = 512
	// maxDeviceStepAppStateRunes bounds what a step says of the app's state.
	maxDeviceStepAppStateRunes = 128
	// deviceStepsClockGenerator names the clock a step's start is on.
	deviceStepsClockGenerator = "generator"
)

// Protocol evidence keys a device step carries (pkg/protocol/appium): the
// step's timing and its place in the session, a crash or not-responding
// event, a crash of an app behind the one in front, a launch.
const (
	deviceStepEvidenceKey            = "device_step"
	deviceCrashEvidenceKey           = "device_crash"
	deviceLaunchEvidenceKey          = "device_launch"
	deviceBackgroundCrashEvidenceKey = protocol.DeviceBackgroundCrashEvidenceKey
)

// DeviceSessionKey names one device observer VUser's session in the steps
// route: its VUser id, a dot, and its group name in unpadded base64url, so
// any group name fits one path segment.
//
// The key is per (group, VUser): a VUser whose parallel branches drive
// devices of their own has one key, so its lane holds every branch's steps.
func DeviceSessionKey(group string, vuser int) string {
	return strconv.Itoa(vuser) + "." + base64.RawURLEncoding.EncodeToString([]byte(group))
}

// sharedLifecycleVUserID is the VUser id on the rows of a group's shared
// init and teardown ("Init/teardown once per group"), which no VUser of the
// group runs. It is the only negative id a session key may hold.
const sharedLifecycleVUserID = -1

// parseDeviceSessionKey reads a DeviceSessionKey back. The VUser id is any
// id the engine's int holds (a distributed run's shard namespaces put every
// group after the first past 2^31): digits only, no sign, no leading zero
// but "0" itself; or exactly "-1", the group's shared init and teardown.
func parseDeviceSessionKey(key string) (group string, vuser int, ok bool) {
	head, tail, found := strings.Cut(key, ".")
	if !found {
		return "", 0, false
	}
	vuser = sharedLifecycleVUserID
	if head != strconv.Itoa(sharedLifecycleVUserID) {
		if head == "" || len(head) > 19 || strings.Trim(head, "0123456789") != "" {
			return "", 0, false
		}
		var err error
		vuser, err = strconv.Atoi(head)
		if err != nil || vuser < 0 || strconv.Itoa(vuser) != head {
			return "", 0, false
		}
	}
	raw, err := base64.RawURLEncoding.DecodeString(tail)
	if err != nil || len(raw) > 1024 {
		return "", 0, false
	}
	return string(raw), vuser, true
}

// DeviceSessionSteps is one device observer VUser's steps in a run archive.
type DeviceSessionSteps struct {
	Version    int    `json:"version"`
	TestID     string `json:"test_id"`
	SessionKey string `json:"session_key"`
	Group      string `json:"group"`
	VUserID    int    `json:"vuser_id"`
	// Clock names the clock started_at is on: the generator's, the one the
	// load metrics use. No device clock offset is recorded, so device log
	// times inside crash excerpts are the device's own.
	Clock string          `json:"clock"`
	Steps []DeviceStepRow `json:"steps"`
	Total int             `json:"total"`
	// Truncated says the session had more than the response carries: the
	// earliest steps are kept.
	Truncated bool `json:"truncated,omitempty"`
	// FailureReason is the VUser's first error when none of its rows is a
	// device step and none succeeded (a session that never started a step).
	FailureReason string `json:"failure_reason,omitempty"`
	// UnreadableRows counts lines of the session's group that could not be
	// decoded (for VUser 0, those not naming another VUser): they are
	// skipped, so the lane may miss steps.
	UnreadableRows int `json:"unreadable_rows,omitempty"`
}

// DeviceStepRow is one device step: when it started and how long its
// screen took, the timing parts its evidence names, and its evidence.
type DeviceStepRow struct {
	EventID   string `json:"event_id"`
	Name      string `json:"name"`
	Iteration int64  `json:"iteration,omitempty"`
	// StartedAt is when the step started (absent for a row without a
	// timestamp, which a lane cannot place).
	StartedAt time.Time `json:"started_at,omitzero"`
	// DurationMs is the step's recorded time: its perceived (UI) time when
	// its screen settled, else the whole command.
	DurationMs float64 `json:"duration_ms"`
	// UIMs, CommandMs, HubRTTMs and ResolutionMs come from the step's
	// timing evidence when it has it.
	UIMs         *float64 `json:"ui_ms,omitempty"`
	CommandMs    *float64 `json:"command_ms,omitempty"`
	HubRTTMs     *float64 `json:"hub_rtt_ms,omitempty"`
	ResolutionMs *float64 `json:"resolution_ms,omitempty"`
	Settle       string   `json:"settle,omitempty"`
	// ReadyBeforeTap: the step's screen was already there before its
	// command, so it was not timed (no ui_ms, no resolution_ms) and is
	// judged against no target; duration_ms is then its command's time.
	ReadyBeforeTap bool `json:"ready_before_tap,omitempty"`
	// ReadyAtFirstLook: the first look after the command already found the
	// screen, so it came within resolution_ms before ui_ms.
	ReadyAtFirstLook bool `json:"ready_at_first_look,omitempty"`
	// IdleWaitIncluded: the times may include the driver's wait for the
	// app to be still.
	IdleWaitIncluded bool `json:"idle_wait_included,omitempty"`
	// ScreenRead is "full" when the server refused the quick screen read
	// and the session read whole screens.
	ScreenRead string `json:"screen_read,omitempty"`
	// AppState says that the app was not in front after the step though it
	// had not crashed: it left the front, ended in the background, or was
	// not running (iOS).
	AppState string `json:"app_state,omitempty"`
	// SentOffsetMs is the time from the step's start to its command being
	// sent (the element lookup, a launch's preparation): ui_ms, and a
	// launch's time, count from there. Absent in archives written before it
	// and for a step whose command was never sent.
	SentOffsetMs *float64 `json:"sent_offset_ms,omitempty"`
	// Recording and Step place the step in its session's recording (the
	// video index entry's step); absent in archives written before them.
	Recording string `json:"recording,omitempty"`
	Step      int    `json:"step,omitempty"`
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
	// Transition is the step's device transition dimension: "true" when it
	// was timed until the next screen, "not_timed" when that screen was
	// already there.
	Transition     string `json:"transition,omitempty"`
	NetworkProfile string `json:"network_profile,omitempty"`
	// Screenshot names the device screenshot artifact the step kept
	// (download needs editor access).
	Screenshot string `json:"screenshot,omitempty"`
	// Crash is the crash or not-responding event the step names; HasCrash
	// stays set when the excerpt is left out (past
	// maxDeviceStepCrashExcerpts). BackgroundCrash marks a crash of a
	// watched app behind the one in front.
	HasCrash        bool              `json:"has_crash,omitempty"`
	Crash           *DeviceStepCrash  `json:"crash,omitempty"`
	BackgroundCrash string            `json:"background_crash,omitempty"`
	Launch          *DeviceStepLaunch `json:"launch,omitempty"`
	// line is the row's line in the transactions file, which a second
	// read uses to fetch crash excerpts left out while scanning.
	line int64
}

// DeviceStepCrash is a step's crash excerpt as the observer kept it. Its
// timestamp is the device log's, on the device clock; with source app_state
// it is when the observer found the crash, on the generator's.
type DeviceStepCrash struct {
	Kind               string `json:"kind,omitempty"`
	Source             string `json:"source,omitempty"`
	App                string `json:"app,omitempty"`
	Process            string `json:"process,omitempty"`
	Exception          string `json:"exception,omitempty"`
	Message            string `json:"message,omitempty"`
	Reason             string `json:"reason,omitempty"`
	Note               string `json:"note,omitempty"`
	Timestamp          string `json:"timestamp,omitempty"`
	DetectedBeforeStep bool   `json:"detected_before_step,omitempty"`
	// ClosedFromOutside: the app was closed, not crashed, by something
	// outside the script (iOS logged a force quit no step did).
	ClosedFromOutside bool     `json:"closed_from_outside,omitempty"`
	Events            int      `json:"events,omitempty"`
	Frames            []string `json:"frames,omitempty"`
	Lines             []string `json:"lines,omitempty"`
}

// DeviceStepLaunch is a launch step's launch: the mode asked for, the
// mode it counted as, and its time when measured.
type DeviceStepLaunch struct {
	Mode      string   `json:"mode,omitempty"`
	CountedAs string   `json:"counted_as,omitempty"`
	LaunchMs  *float64 `json:"launch_ms,omitempty"`
	OSState   string   `json:"os_state,omitempty"`
	// NotCounted is set for a launch whose time the protocol did not count:
	// the step has no launch time, whatever its ui_ms says.
	NotCounted bool `json:"not_counted,omitempty"`
}

// Steps cache: a session's steps, built once with the full row cap, are kept
// per archive and session, so the lanes of a report page reloaded or opened
// by several viewers read the archive once. Its keys start with the report
// cache key, so forgetRunArchiveCache drops a run's entries.
const (
	deviceSessionStepsCacheEntries = 16
	deviceSessionStepsCacheBytes   = int64(32 << 20)
)

var errDeviceSessionNotFound = errors.New("device session not found in archive")

func newDeviceSessionStepsCache() *boundedArchiveCache[DeviceSessionSteps] {
	return newWeightedBoundedArchiveCache(deviceSessionStepsCacheEntries, deviceSessionStepsCacheBytes, archiveJSONWeight[DeviceSessionSteps])
}

func deviceSessionStepsCacheKey(record *storage.RunArchiveRecord, group string, vuser int) string {
	base := runArchiveReportCacheKey(record)
	if base == "" {
		return ""
	}
	return strings.Join([]string{base, "device-steps", strconv.Quote(group), strconv.Itoa(vuser)}, "|")
}

// handleGetRunArchiveDeviceSessionSteps returns one device observer
// VUser's steps (view access): rows for the run report's device lane. It is
// admitted like an archive drill-down: per-caller shares, then the load
// slots a run's drill-downs share, under the materialization timeout.
func (s *Server) handleGetRunArchiveDeviceSessionSteps(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("session")
	group, vuser, ok := parseDeviceSessionKey(key)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid device session key")
		return
	}
	record, lease, ok := s.requireRunArchive(w, r)
	if !ok {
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
	steps, err := cachedDeviceSessionSteps(r.Context(), s.archiveReadCaches().deviceSteps, record, group, vuser)
	if err != nil {
		var budget *archiveScanBudgetError
		switch {
		case errors.Is(err, errDeviceSessionNotFound):
			writeError(w, http.StatusNotFound, "device session not found in this archive")
		case errors.As(err, &budget):
			writeError(w, http.StatusRequestEntityTooLarge, "archive too large to read this device session: "+budget.Error())
		case errors.Is(err, errRunArchiveUnreadable):
			writeError(w, http.StatusConflict, "the archive's transactions could not be read")
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			writeArchiveWaterfallUnavailable(w, r, err)
		default:
			writeError(w, http.StatusInternalServerError, "failed to read the archive's transactions")
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, deviceSessionStepsReply(steps, r.PathValue("id"), key))
}

// deviceSessionStepsReply is a cached session's steps for one request: a
// copy (the cached value is shared) naming the run and the key asked for.
func deviceSessionStepsReply(steps *DeviceSessionSteps, testID, key string) *DeviceSessionSteps {
	reply := *steps
	reply.TestID, reply.SessionKey = testID, key
	return &reply
}

// cachedDeviceSessionSteps serves a session's steps from the bounded cache,
// built behind the drill-down miss cache, load slots and lease.
func cachedDeviceSessionSteps(ctx context.Context, cache *boundedArchiveCache[DeviceSessionSteps], record *storage.RunArchiveRecord, group string, vuser int) (*DeviceSessionSteps, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	load := func(loadCtx context.Context) (*DeviceSessionSteps, error) {
		return runArchiveWaterfallLoad(loadCtx, record, func(ctx context.Context) (*DeviceSessionSteps, error) {
			return buildDeviceSessionSteps(ctx, record, group, vuser)
		})
	}
	key := deviceSessionStepsCacheKey(record, group, vuser)
	if key != "" && archiveWaterfallMisses.has(key) {
		return nil, errDeviceSessionNotFound
	}
	var (
		steps *DeviceSessionSteps
		err   error
	)
	if cache == nil || key == "" {
		steps, err = load(ctx)
	} else {
		steps, err = cache.getOrLoadShared(ctx, key, load)
	}
	if err != nil {
		if key != "" && errors.Is(err, errDeviceSessionNotFound) {
			archiveWaterfallMisses.add(key)
		}
		return nil, err
	}
	return steps, nil
}

// deviceStepsLineFilter picks the lines worth decoding: a line naming the
// session's group (in either JSON escaping of its name), and for a VUser
// other than 0 naming the VUser too (vuser_id is left out when zero).
type deviceStepsLineFilter struct {
	group, vuser, otherVUser *regexp.Regexp
}

func newDeviceStepsLineFilter(group string, vuser int) deviceStepsLineFilter {
	var filter deviceStepsLineFilter
	if group != "" {
		// group is left out when empty, so an empty group filters nothing.
		escaped, _ := json.Marshal(group)
		var raw bytes.Buffer
		encoder := json.NewEncoder(&raw)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(group)
		names := []string{regexp.QuoteMeta(string(escaped))}
		if unescaped := strings.TrimSuffix(raw.String(), "\n"); unescaped != string(escaped) {
			names = append(names, regexp.QuoteMeta(unescaped))
		}
		filter.group = regexp.MustCompile(`"group"\s*:\s*(?:` + strings.Join(names, "|") + `)`)
	}
	if vuser != 0 {
		filter.vuser = regexp.MustCompile(`"vuser_id"\s*:\s*` + strconv.Itoa(vuser) + `[\s,}]`)
	} else {
		filter.otherVUser = regexp.MustCompile(`"vuser_id"\s*:\s*[1-9]`)
	}
	return filter
}

func (f deviceStepsLineFilter) match(line []byte) bool {
	return (f.group == nil || f.group.Match(line)) && (f.vuser == nil || f.vuser.Match(line))
}

// ownsUnreadable reports whether a line that matched but could not be
// decoded is counted against the session: for VUser 0 a line naming
// another VUser is not.
func (f deviceStepsLineFilter) ownsUnreadable(line []byte) bool {
	return f.otherVUser == nil || !f.otherVUser.Match(line)
}

// buildDeviceSessionSteps reads a VUser's rows from the archive's
// transactions: its action rows are its steps. The caller holds the
// archive lease. errDeviceSessionNotFound: the archive has no line of that
// VUser. A line of the session's group that cannot be decoded is skipped
// and counted (UnreadableRows); lines of other groups are never decoded.
func buildDeviceSessionSteps(ctx context.Context, record *storage.RunArchiveRecord, group string, vuser int) (*DeviceSessionSteps, error) {
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return nil, err
	}
	out := &DeviceSessionSteps{Version: deviceSessionStepsVersion, Group: group, VUserID: vuser, Clock: deviceStepsClockGenerator, Steps: []DeviceStepRow{}}
	if manifest.TransactionsFile == "" {
		return nil, errDeviceSessionNotFound
	}
	file, _, err := openArchiveArtifactForRead(record.ArchivePath, manifest.TransactionsFile)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	filter := newDeviceStepsLineFilter(group, vuser)
	scanner := newArchiveJSONLScanner(file)
	budget := newArchiveScanBudget(ctx, maxArchiveQueryRecords, maxArchiveQueryBytes)
	found := false
	// At most maxDeviceStepCrashExcerpts excerpts are held while scanning;
	// a kept crash row that lost its excerpt gets it back below.
	heldCrashes := 0
	for ordinal := int64(0); scanner.Scan(); ordinal++ {
		line := scanner.Bytes()
		if err := budget.Observe(line); err != nil {
			return nil, err
		}
		if !filter.match(line) {
			continue
		}
		var tx TransactionEvent
		if err := json.Unmarshal(line, &tx); err != nil {
			if filter.ownsUnreadable(line) {
				out.UnreadableRows++
			}
			continue
		}
		sanitizeArchiveDecodedRecordAt(&tx, ordinal)
		if tx.Group != group || tx.VUserID != vuser {
			continue
		}
		found = true
		if tx.BusinessTransaction || tx.Population == "transaction" {
			continue
		}
		out.Total++
		if !tx.Success && out.FailureReason == "" && tx.ErrorMessage != "" {
			out.FailureReason = truncateRunes(tx.ErrorMessage, maxDeviceStepErrorRunes)
		}
		row := deviceStepRowOf(&tx)
		row.line = ordinal
		if row.Crash != nil {
			if heldCrashes < maxDeviceStepCrashExcerpts {
				heldCrashes++
			} else {
				row.Crash = nil
			}
		}
		out.Steps = append(out.Steps, row)
		if len(out.Steps) >= 2*maxDeviceSessionStepRows {
			// Rows are written as steps end, close to start order: keeping
			// the earliest as the scan goes bounds what is held.
			out.Steps = earliestDeviceSteps(out.Steps, maxDeviceSessionStepRows)
			out.Truncated = true
			heldCrashes = countDeviceStepCrashExcerpts(out.Steps)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, markArchiveLocalReadError(err)
	}
	if !found && out.UnreadableRows == 0 {
		// A session whose only lines are unreadable is served, so its lane
		// says why it is empty.
		return nil, errDeviceSessionNotFound
	}
	// The lane places rows by start; the earliest are kept.
	if len(out.Steps) > maxDeviceSessionStepRows {
		out.Truncated = true
	}
	out.Steps = earliestDeviceSteps(out.Steps, maxDeviceSessionStepRows)
	// Crash excerpts go to the earliest crashes kept; later ones keep their
	// flag.
	missing := map[int64]int{}
	crashes := 0
	for i := range out.Steps {
		if !out.Steps[i].HasCrash {
			continue
		}
		if crashes < maxDeviceStepCrashExcerpts {
			crashes++
			if out.Steps[i].Crash == nil {
				missing[out.Steps[i].line] = i
			}
		} else {
			out.Steps[i].Crash = nil
		}
	}
	if len(missing) > 0 {
		if err := fillDeviceStepCrashExcerpts(ctx, file, out.Steps, missing); err != nil {
			return nil, err
		}
	}
	if out.Total > 0 && (deviceStepsCarryTiming(out.Steps) || deviceStepsAnyPassed(out.Steps)) {
		// A session with device steps, or with a step that passed (a wait,
		// a network profile change), names its failures on them.
		out.FailureReason = ""
	}
	return out, nil
}

// deviceStepsAnyPassed reports whether any kept step succeeded.
func deviceStepsAnyPassed(steps []DeviceStepRow) bool {
	for i := range steps {
		if steps[i].Success {
			return true
		}
	}
	return false
}

// countDeviceStepCrashExcerpts counts the steps holding a crash excerpt.
func countDeviceStepCrashExcerpts(steps []DeviceStepRow) int {
	held := 0
	for i := range steps {
		if steps[i].Crash != nil {
			held++
		}
	}
	return held
}

// fillDeviceStepCrashExcerpts reads the transactions file again for the
// crash excerpts of the kept steps that lost theirs while scanning
// (missing maps a line to its step), decoding only those lines.
func fillDeviceStepCrashExcerpts(ctx context.Context, file *os.File, steps []DeviceStepRow, missing map[int64]int) error {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return markArchiveLocalReadError(err)
	}
	scanner := newArchiveJSONLScanner(file)
	budget := newArchiveScanBudget(ctx, maxArchiveQueryRecords, maxArchiveQueryBytes)
	for ordinal := int64(0); len(missing) > 0 && scanner.Scan(); ordinal++ {
		line := scanner.Bytes()
		if err := budget.Observe(line); err != nil {
			return err
		}
		index, wanted := missing[ordinal]
		if !wanted {
			continue
		}
		delete(missing, ordinal)
		var tx TransactionEvent
		if json.Unmarshal(line, &tx) != nil {
			continue
		}
		sanitizeArchiveDecodedRecordAt(&tx, ordinal)
		if raw, ok := tx.ProtocolEvidence[deviceCrashEvidenceKey]; ok && raw != nil {
			steps[index].Crash = deviceStepCrashOf(raw)
		}
	}
	if err := scanner.Err(); err != nil {
		return markArchiveLocalReadError(err)
	}
	return nil
}

// earliestDeviceSteps sorts steps by start (ties keep their file order) and
// keeps the first limit.
func earliestDeviceSteps(steps []DeviceStepRow, limit int) []DeviceStepRow {
	sort.SliceStable(steps, func(i, j int) bool { return steps[i].StartedAt.Before(steps[j].StartedAt) })
	if len(steps) > limit {
		clear(steps[limit:])
		steps = steps[:limit]
	}
	return steps
}

// deviceStepsCarryTiming reports a session whose rows include a device
// step (one with device evidence), as opposed to rows of a VUser whose
// session never let a step reach the device.
func deviceStepsCarryTiming(steps []DeviceStepRow) bool {
	for _, step := range steps {
		if step.Settle != "" || step.CommandMs != nil || step.SentOffsetMs != nil || step.Recording != "" || step.HasCrash || step.Launch != nil || step.Screenshot != "" {
			return true
		}
	}
	return false
}

func deviceStepRowOf(tx *TransactionEvent) DeviceStepRow {
	row := DeviceStepRow{
		EventID: tx.EventID, Name: tx.ActionName, Iteration: tx.Iteration, StartedAt: tx.Timestamp.UTC(),
		DurationMs: tx.DurationMs, Success: tx.Success, NetworkProfile: tx.NetworkProfile,
		Transition: tx.PropertyDimensions[protocol.DeviceTransitionDimension],
	}
	if tx.ErrorMessage != "" {
		row.Error = truncateRunes(tx.ErrorMessage, maxDeviceStepErrorRunes)
	}
	evidence := tx.ProtocolEvidence
	if timing, ok := evidence[deviceStepEvidenceKey].(map[string]any); ok {
		row.UIMs = deviceEvidenceNumber(timing, "ui_ms")
		row.CommandMs = deviceEvidenceNumber(timing, "command_ms")
		row.HubRTTMs = deviceEvidenceNumber(timing, "hub_rtt_ms")
		row.ResolutionMs = deviceEvidenceNumber(timing, "ui_resolution_ms")
		row.Settle, _ = timing["settle"].(string)
		row.ReadyBeforeTap, _ = timing[protocol.DeviceStepReadyBeforeTapKey].(bool)
		row.ReadyAtFirstLook, _ = timing[protocol.DeviceStepReadyAtFirstLookKey].(bool)
		row.IdleWaitIncluded, _ = timing[protocol.DeviceStepIdleWaitIncludedKey].(bool)
		if read, _ := timing[protocol.DeviceStepScreenReadKey].(string); read == protocol.DeviceScreenReadFull {
			row.ScreenRead = read
		}
		if state, _ := timing[protocol.DeviceStepAppStateKey].(string); state != "" {
			row.AppState = truncateRunes(state, maxDeviceStepAppStateRunes)
		}
		if row.ReadyBeforeTap {
			// Nothing was timed, whatever the evidence also carries.
			row.UIMs, row.ResolutionMs, row.ReadyAtFirstLook = nil, nil, false
		}
		if offset := deviceEvidenceNumber(timing, "sent_offset_ms"); offset != nil && *offset >= 0 {
			row.SentOffsetMs = offset
		}
		if recording, _ := timing["recording"].(string); protocol.ValidDeviceRecording(recording) {
			row.Recording = recording
		}
		if step := deviceEvidenceNumber(timing, "step"); step != nil && *step >= 1 && *step <= 1e9 {
			row.Step = int(*step)
		}
	}
	if shot, ok := evidence[protocol.DeviceScreenshotEvidenceKey].(map[string]any); ok {
		if name, _ := shot["artifact"].(string); name != "" {
			if kind, _, _, valid := protocol.ParseDeviceArtifactName(name); valid && kind == protocol.ArtifactDeviceScreenshot {
				row.Screenshot = name
			}
		}
	}
	if raw, ok := evidence[deviceCrashEvidenceKey]; ok && raw != nil {
		row.HasCrash = true
		row.Crash = deviceStepCrashOf(raw)
	}
	if background, ok := evidence[deviceBackgroundCrashEvidenceKey].(map[string]any); ok {
		row.BackgroundCrash, _ = background["kind"].(string)
		if row.BackgroundCrash == "" {
			row.BackgroundCrash = "app_crash"
		}
	}
	if launch, ok := evidence[deviceLaunchEvidenceKey].(map[string]any); ok {
		row.Launch = &DeviceStepLaunch{LaunchMs: deviceEvidenceNumber(launch, "launch_ms")}
		row.Launch.Mode, _ = launch["mode"].(string)
		row.Launch.CountedAs, _ = launch["counted_as"].(string)
		row.Launch.OSState, _ = launch["os_state"].(string)
		row.Launch.NotCounted = deviceExperienceLaunchUnmeasured(tx) != ""
	}
	return row
}

// deviceStepCrashOf reads a crash excerpt through its JSON form, keeping
// only the fields an excerpt has.
func deviceStepCrashOf(raw any) *DeviceStepCrash {
	data, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var crash DeviceStepCrash
	if json.Unmarshal(data, &crash) != nil {
		return nil
	}
	return &crash
}

// deviceEvidenceNumber reads a number from decoded evidence.
func deviceEvidenceNumber(evidence map[string]any, key string) *float64 {
	var value float64
	switch typed := evidence[key].(type) {
	case float64:
		value = typed
	case int:
		value = float64(typed)
	case int64:
		value = float64(typed)
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return nil
		}
		value = parsed
	default:
		return nil
	}
	if value != value || value > 1e15 || value < -1e15 {
		return nil
	}
	return &value
}
