package api

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/engine"
)

type concurrencyRetainedEvent struct {
	event engine.ReplayActionEvent
	bytes int
}

type concurrencyRetainedLog struct {
	entry ScriptDebugLogEntry
	raw   string
	bytes int
}

// concurrencyRetentionBuffer manages bounded events (with a separate failure
// reserve never evicted by passing traffic) and logs with monotonic cursors.
type concurrencyRetentionBuffer struct {
	maxEvents      int
	maxEventBytes  int
	failureReserve int
	maxLogs        int
	maxLogBytes    int

	nextEventIndex int
	failureEvents  []concurrencyRetainedEvent
	failureBytes   int
	sampledEvents  []concurrencyRetainedEvent
	sampledBytes   int

	failureEventsDropped int
	sampledEventsDropped int

	nextLogSeq  int64
	logs        []concurrencyRetainedLog
	logBytes    int
	logsDropped int
}

func newConcurrencyRetentionBuffer(maxEvents, maxEventBytes, failureReserve, maxLogs, maxLogBytes int) *concurrencyRetentionBuffer {
	if maxEvents <= 0 {
		maxEvents = defaultScriptDebugConcurrencyMaxEvents
	}
	if maxEventBytes <= 0 {
		maxEventBytes = defaultScriptDebugConcurrencyMaxEventBytes
	}
	if failureReserve < 0 {
		failureReserve = 0
	}
	if failureReserve > maxEvents {
		failureReserve = maxEvents
	}
	if maxLogs <= 0 {
		maxLogs = defaultScriptDebugConcurrencyMaxLogs
	}
	if maxLogBytes <= 0 {
		maxLogBytes = defaultScriptDebugConcurrencyMaxLogBytes
	}
	return &concurrencyRetentionBuffer{
		maxEvents:      maxEvents,
		maxEventBytes:  maxEventBytes,
		failureReserve: failureReserve,
		maxLogs:        maxLogs,
		maxLogBytes:    maxLogBytes,
	}
}

func estimateConcurrencyEventJSONBytes(event engine.ReplayActionEvent) int {
	data, err := json.Marshal(event)
	if err != nil {
		return 1024
	}
	return len(data)
}

// recordEvent retains failure events inside the protected failure reserve (first
// failureReserve failures, never evicted by passing traffic) and sampled-VUser
// passing events inside a separate FIFO ring within the remaining budget.
// Returns (retainedCopy, retained).
func (b *concurrencyRetentionBuffer) recordEvent(sessionID string, ev engine.ReplayActionEvent, isFailure bool) (engine.ReplayActionEvent, bool) {
	ev.EventIndex = b.nextEventIndex
	b.nextEventIndex++
	if strings.TrimSpace(ev.EventID) == "" {
		vuNum := 0
		if ev.VUserID != nil {
			vuNum = *ev.VUserID
		}
		ev.EventID = buildConcurrencyEventID(sessionID, vuNum, ev.RunIteration, ev.Phase, ev.ActionName, ev.EventIndex)
	}
	size := estimateConcurrencyEventJSONBytes(ev)
	if isFailure {
		if len(b.failureEvents) >= b.failureReserve || (b.failureBytes+size > b.maxEventBytes && len(b.failureEvents) > 0) {
			// Reserve full: still check if total budget would be violated before accepting more.
			b.failureEventsDropped++
			return ev, false
		}
		// Evict sampled passing events if needed to respect combined byte/count ceiling.
		for (len(b.sampledEvents)+len(b.failureEvents)+1 > b.maxEvents || b.sampledBytes+b.failureBytes+size > b.maxEventBytes) && len(b.sampledEvents) > 0 {
			evicted := popHeadRetainedEvent(&b.sampledEvents)
			b.sampledBytes -= evicted.bytes
			b.sampledEventsDropped++
		}
		if b.failureBytes+b.sampledBytes+size > b.maxEventBytes && b.failureReserve > 0 {
			// Even with empty sampled ring, single oversized failure exceeds total budget.
			b.failureEventsDropped++
			return ev, false
		}
		stored := cloneBrowserReplayEvent(ev)
		b.failureEvents = append(b.failureEvents, concurrencyRetainedEvent{event: stored, bytes: size})
		b.failureBytes += size
		return cloneBrowserReplayEvent(stored), true
	}

	sampledCountCap := b.maxEvents - len(b.failureEvents)
	sampledByteCap := b.maxEventBytes - b.failureBytes
	if sampledCountCap <= 0 || size > sampledByteCap {
		b.sampledEventsDropped++
		return ev, false
	}
	for len(b.sampledEvents)+1 > sampledCountCap || b.sampledBytes+size > sampledByteCap {
		if len(b.sampledEvents) == 0 {
			b.sampledEventsDropped++
			return ev, false
		}
		evicted := popHeadRetainedEvent(&b.sampledEvents)
		b.sampledBytes -= evicted.bytes
		b.sampledEventsDropped++
	}
	stored := cloneBrowserReplayEvent(ev)
	b.sampledEvents = append(b.sampledEvents, concurrencyRetainedEvent{event: stored, bytes: size})
	b.sampledBytes += size
	return cloneBrowserReplayEvent(stored), true
}

func buildConcurrencyEventID(sessionID string, vuserID, runIteration int, phase, actionName string, seq int) string {
	safePhase := strings.TrimSpace(phase)
	if safePhase == "" {
		safePhase = "action"
	}
	safeAction := sanitizeConcurrencyIDPart(actionName)
	return strings.Join([]string{
		sessionID,
		"vu" + strconv.Itoa(vuserID),
		"it" + strconv.Itoa(runIteration),
		safePhase,
		safeAction,
		strconv.Itoa(seq),
	}, ":")
}

func sanitizeConcurrencyIDPart(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "action"
	}
	var out strings.Builder
	for _, r := range trimmed {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
		if out.Len() >= 32 {
			break
		}
	}
	return out.String()
}

// appendLog records a log entry filtered by sessionLevel, assigning monotonic
// Seq and prefixing [VU N] in the formatted raw line. Non-error lines are evicted
// before error lines.
func (b *concurrencyRetentionBuffer) appendLog(sessionLevel, level, category, message, raw string, vuserID *int, runIteration int, event *engine.ReplayActionEvent, timestamp time.Time) {
	level = normalizeDebugLogLevel(level)
	if debugLogLevelWeight(level) > debugLogLevelWeight(sessionLevel) {
		return
	}
	if timestamp.IsZero() {
		timestamp = time.Now()
	}
	b.nextLogSeq++
	var vuCopy *int
	if vuserID != nil {
		v := *vuserID
		vuCopy = &v
	}
	entry := ScriptDebugLogEntry{
		ID:           uuid.New().String(),
		Timestamp:    timestamp,
		Level:        level,
		Category:     strings.TrimSpace(category),
		Message:      strings.TrimSpace(message),
		Raw:          strings.TrimSpace(raw),
		VUserID:      vuCopy,
		RunIteration: runIteration,
		Seq:          b.nextLogSeq,
	}
	if event != nil {
		entry.Phase = event.Phase
		entry.ActionName = event.ActionName
		entry.ActionIndex = event.ActionIndex
		eventIndex := event.EventIndex
		entry.EventIndex = &eventIndex
		if entry.VUserID == nil && event.VUserID != nil {
			v := *event.VUserID
			entry.VUserID = &v
		}
		if entry.RunIteration == 0 && event.RunIteration > 0 {
			entry.RunIteration = event.RunIteration
		}
	}
	line := formatDebugLogLine(entry)
	if entry.Raw != "" {
		line = line + "\n" + entry.Raw
	}
	size := len(entry.Message) + len(entry.Raw) + len(line)
	b.logs = append(b.logs, concurrencyRetainedLog{entry: entry, raw: line, bytes: size})
	b.logBytes += size

	for len(b.logs) > b.maxLogs || b.logBytes > b.maxLogBytes {
		evictIdx := -1
		for i := range b.logs {
			if b.logs[i].entry.Level != "error" {
				evictIdx = i
				break
			}
		}
		if evictIdx < 0 {
			evictIdx = 0
		}
		evicted := b.logs[evictIdx]
		copy(b.logs[evictIdx:], b.logs[evictIdx+1:])
		b.logs[len(b.logs)-1] = concurrencyRetainedLog{}
		b.logs = b.logs[:len(b.logs)-1]
		b.logBytes -= evicted.bytes
		b.logsDropped++
	}
}

func popHeadRetainedEvent(slice *[]concurrencyRetainedEvent) concurrencyRetainedEvent {
	evicted := (*slice)[0]
	(*slice)[0] = concurrencyRetainedEvent{}
	*slice = (*slice)[1:]
	if cap(*slice) > 32 && len(*slice)*4 < cap(*slice) {
		compacted := make([]concurrencyRetainedEvent, len(*slice), len(*slice)*2)
		copy(compacted, *slice)
		*slice = compacted
	}
	return evicted
}

func (b *concurrencyRetentionBuffer) mergedEventsLocked() []engine.ReplayActionEvent {
	total := len(b.failureEvents) + len(b.sampledEvents)
	if total == 0 {
		return nil
	}
	out := make([]engine.ReplayActionEvent, 0, total)
	fi, si := 0, 0
	for fi < len(b.failureEvents) && si < len(b.sampledEvents) {
		if b.failureEvents[fi].event.EventIndex <= b.sampledEvents[si].event.EventIndex {
			out = append(out, cloneBrowserReplayEvent(b.failureEvents[fi].event))
			fi++
		} else {
			out = append(out, cloneBrowserReplayEvent(b.sampledEvents[si].event))
			si++
		}
	}
	for fi < len(b.failureEvents) {
		out = append(out, cloneBrowserReplayEvent(b.failureEvents[fi].event))
		fi++
	}
	for si < len(b.sampledEvents) {
		out = append(out, cloneBrowserReplayEvent(b.sampledEvents[si].event))
		si++
	}
	return out
}

func (b *concurrencyRetentionBuffer) sliceEventsLocked(after *int) []engine.ReplayActionEvent {
	if after == nil {
		return b.mergedEventsLocked()
	}
	cutoff := *after
	fi := sort.Search(len(b.failureEvents), func(i int) bool {
		return b.failureEvents[i].event.EventIndex > cutoff
	})
	si := sort.Search(len(b.sampledEvents), func(i int) bool {
		return b.sampledEvents[i].event.EventIndex > cutoff
	})
	total := (len(b.failureEvents) - fi) + (len(b.sampledEvents) - si)
	if total <= 0 {
		return nil
	}
	out := make([]engine.ReplayActionEvent, 0, total)
	for fi < len(b.failureEvents) && si < len(b.sampledEvents) {
		if b.failureEvents[fi].event.EventIndex <= b.sampledEvents[si].event.EventIndex {
			out = append(out, cloneBrowserReplayEvent(b.failureEvents[fi].event))
			fi++
		} else {
			out = append(out, cloneBrowserReplayEvent(b.sampledEvents[si].event))
			si++
		}
	}
	for fi < len(b.failureEvents) {
		out = append(out, cloneBrowserReplayEvent(b.failureEvents[fi].event))
		fi++
	}
	for si < len(b.sampledEvents) {
		out = append(out, cloneBrowserReplayEvent(b.sampledEvents[si].event))
		si++
	}
	return out
}

func (b *concurrencyRetentionBuffer) sliceLogsLocked(after *int64) ([]ScriptDebugLogEntry, []string) {
	if len(b.logs) == 0 {
		return nil, nil
	}
	cutoff := int64(-1)
	hasCursor := after != nil
	if hasCursor {
		cutoff = *after
	}
	var entries []ScriptDebugLogEntry
	var rawLines []string
	for _, item := range b.logs {
		if hasCursor && item.entry.Seq <= cutoff {
			continue
		}
		entries = append(entries, cloneScriptDebugLogEntry(item.entry))
		rawLines = append(rawLines, item.raw)
	}
	return entries, rawLines
}
