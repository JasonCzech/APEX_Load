package api

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"sync"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/protocol/appium"
	"github.com/jasonczech/apexload/pkg/storage"
)

// An export of raw rows leaves the run's page, so a failed row of a device
// script gives APEX's own short reason there (plainDeviceRowError), not the
// driver's words. The archive on disk keeps the full error for the Device tab,
// and the rows of every other protocol are exported as they are.

// plainDeviceExportRow words the errors of one exported row, and leaves the
// driver's words and the device's log out of its evidence. The class of the
// full error goes beside the reason, so that an imported run counts its
// failures as this one does. It changes the row it is given, but none of the
// maps that row shares.
func plainDeviceExportRow(tx *TransactionEvent) {
	if reason, ok := plainDeviceRowError(*tx); ok {
		tx.ErrorClass, tx.ErrorMessage = rowErrorClass(tx), reason
	}
	// Why an app that crashed could not be started again before the step.
	relaunch, _ := tx.ProtocolEvidence[appium.DeviceRelaunchEvidence].(map[string]any)
	if said, _ := relaunch["error"].(string); said != "" {
		reason, _ := plainDeviceRowError(TransactionEvent{ErrorMessage: said, DependencyType: "appium"})
		relaunch = maps.Clone(relaunch)
		relaunch["error"] = reason
		tx.ProtocolEvidence = maps.Clone(tx.ProtocolEvidence)
		tx.ProtocolEvidence[appium.DeviceRelaunchEvidence] = relaunch
	}
	for key, plain := range map[string]func(map[string]any) map[string]any{
		deviceprovider.EvidenceKey:       plainDeviceSessionEvidence,
		deviceCrashEvidenceKey:           plainDeviceCrashEvidence,
		deviceBackgroundCrashEvidenceKey: plainDeviceCrashEvidence,
	} {
		if evidence, ok := tx.ProtocolEvidence[key].(map[string]any); ok {
			tx.ProtocolEvidence = maps.Clone(tx.ProtocolEvidence)
			tx.ProtocolEvidence[key] = plain(evidence)
		}
	}
}

// plainDeviceSessionEvidence is a session record with APEX's own reasons for
// a metric, or a device log, that could not be read.
func plainDeviceSessionEvidence(record map[string]any) map[string]any {
	out := maps.Clone(record)
	for key, plain := range map[string]func(string) string{"crash_log_unavailable": plainDeviceLogReason, "crash_log_recovered": plainDeviceLogRecovered} {
		if said, _ := record[key].(string); said != "" {
			out[key] = plain(said)
		}
	}
	if sources, ok := record["metric_sources"].(map[string]any); ok {
		worded := maps.Clone(sources)
		for metric, value := range sources {
			source, _ := value.(map[string]any)
			if said, _ := source["unavailable"].(string); said != "" {
				source = maps.Clone(source)
				source["unavailable"] = plainDeviceMetricReason(said)
				worded[metric] = source
			}
		}
		out["metric_sources"] = worded
	}
	return out
}

// plainDeviceSummary is an interval's device summary with the session records
// it carries worded (plainDeviceSessionEvidence): a record that changed after
// its virtual user's last step is only there. changed is false, and the summary
// returned as it is, when none needs it.
func plainDeviceSummary(summary *protocol.DeviceSummary) (plain *protocol.DeviceSummary, changed bool) {
	if summary == nil {
		return nil, false
	}
	sessions := slices.Clone(summary.Sessions)
	for i := range sessions {
		var record map[string]any
		if json.Unmarshal(sessions[i].Record, &record) != nil {
			sessions[i].Record, changed = json.RawMessage(`{}`), true
			continue
		}
		worded := plainDeviceSessionEvidence(record)
		if reflect.DeepEqual(record, worded) {
			continue
		}
		data, err := json.Marshal(worded)
		if err != nil {
			data = []byte(`{}`)
		}
		sessions[i].Record, changed = data, true
	}
	if !changed {
		return summary, false
	}
	out := *summary
	out.Sessions = sessions
	return &out, true
}

// plainDeviceSummaryLine is plainDeviceSummary for one line of the interval
// summaries file, whose other fields stay as they are.
func plainDeviceSummaryLine(line []byte) (plain []byte, changed bool, err error) {
	if !bytes.Contains(line, []byte(`"sessions"`)) {
		return line, false, nil
	}
	var row, device map[string]json.RawMessage
	if err := json.Unmarshal(line, &row); err != nil {
		return nil, false, err
	}
	if len(row["device"]) == 0 {
		return line, false, nil
	}
	var summary protocol.DeviceSummary
	if err := json.Unmarshal(row["device"], &summary); err != nil {
		return nil, false, err
	}
	worded, changed := plainDeviceSummary(&summary)
	if !changed {
		return line, false, nil
	}
	if err := json.Unmarshal(row["device"], &device); err != nil {
		return nil, false, err
	}
	if device["sessions"], err = json.Marshal(worded.Sessions); err != nil {
		return nil, false, err
	}
	if row["device"], err = json.Marshal(device); err != nil {
		return nil, false, err
	}
	plain, err = json.Marshal(row)
	return plain, true, err
}

// writePlainDeviceSummaries writes the run's interval summaries as an export
// holds them. changed is false when the file is exported as it is on disk: a
// run without a device group is not even read.
func writePlainDeviceSummaries(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, destination io.Writer) (stats sanitizedTransactionStats, changed bool, err error) {
	if strings.TrimSpace(manifest.IntervalSummariesFile) == "" || !runHasDeviceObserver(manifest.Provenance.Groups) {
		return stats, false, nil
	}
	file, _, err := openArchiveArtifactForRead(record.ArchivePath, manifest.IntervalSummariesFile)
	if errors.Is(err, os.ErrNotExist) {
		return stats, false, nil
	}
	if err != nil {
		return stats, false, err
	}
	defer file.Close()
	hash, counter := sha256.New(), &archiveCountingWriter{}
	out := io.MultiWriter(destination, hash, counter)
	scanner := newArchiveJSONLScanner(file)
	budget := newArchiveScanBudget(ctx, maxArchiveQueryRecords, maxArchiveQueryBytes)
	for scanner.Scan() {
		if err := budget.Observe(scanner.Bytes()); err != nil {
			return stats, false, err
		}
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		line, worded, err := plainDeviceSummaryLine(scanner.Bytes())
		if err != nil {
			return stats, false, fmt.Errorf("interval summary %d: %w", stats.Count+1, err)
		}
		changed = changed || worded
		if _, err := fmt.Fprintf(out, "%s\n", line); err != nil {
			return stats, false, err
		}
		stats.Count++
	}
	if err := scanner.Err(); err != nil {
		return stats, false, err
	}
	stats.SizeBytes, stats.SHA256 = counter.written, hex.EncodeToString(hash.Sum(nil))
	return stats, changed, nil
}

// deviceCrashOwnKeys are the parts of a crash's evidence that APEX derived
// itself.
var deviceCrashOwnKeys = []string{"kind", "source", "app", "timestamp", "last_in_front", "detected_before_step", "closed_from_outside", "events", "relaunch", "taken_as_in_front", "instead_of"}

// iosStopWords matches why an iOS app stopped, as APEX says it
// (pkg/protocol/appium, ios_stop_reason.go).
const iosStopWords = `iOS does not say why` +
	`|the device's log (?:does not say why|did not reach back far enough to say why|has nothing from that time, so the reason is not known|could not be read, so the reason is not known)` +
	`|iOS says the app ended itself` +
	`|iOS says it crashed: SIG[A-Z]+ \([a-z ]+\)` +
	`|iOS says a signal ended it \([A-Za-z0-9_-]+\)` +
	`|iOS says it ended the app to free memory` +
	`|iOS says it was (?:closed on request|force-quit); no step of this script did that` +
	`|iOS logged that the app ended, in a form APEX Load does not know yet` +
	`|iOS gives a reason APEX Load does not know yet: [A-Za-z0-9_-]+\([0-9]+\), [A-Za-z0-9_-]+(?:\([A-Za-z0-9]+\))?`

// deviceCrashOwnText matches, per key of a crash's evidence, the texts that
// are APEX's own, or a fixed word of the platform: a signal's name or an
// exception's class. Any other comes from the device's log.
var deviceCrashOwnText = map[string]*regexp.Regexp{
	"exception": regexp.MustCompile(`^(?:native crash|native signal \d+ \(\w+\)|(?:[A-Za-z_$][\w$]*\.)+[A-Za-z_$][\w$]*|` + iosStopWords + `)$`),
	"message":   regexp.MustCompile(`^(?:the app was running again by the time of this step|it was in the background, and this step started it again)$`),
	"reason":    regexp.MustCompile(`^it did not become idle for a look at its screen within [0-9.]+ s \(frozen, or busy without a pause\)$`),
	"note": regexp.MustCompile(`^(?:(?:` + iosStopWords + `)(?:; it was not seen to leave the front, but may have)?` +
		`|the device log is unavailable` +
		`|the device log became readable again before this step; what it logged while unreadable was discarded with its backlog)$`),
}

var deviceProcessSuffix = regexp.MustCompile(`^(?::\w+)?$`)

// plainDeviceCrashEvidence is a crash's evidence without the device's log: no
// line, no stack frame, no message or reason of the app or the system.
func plainDeviceCrashEvidence(crash map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range deviceCrashOwnKeys {
		if value, ok := crash[key]; ok {
			out[key] = value
		}
	}
	for key, own := range deviceCrashOwnText {
		if said, _ := crash[key].(string); own.MatchString(said) {
			out[key] = said
		}
	}
	const noLog = "the device log is unavailable ("
	if note, _ := crash["note"].(string); strings.HasPrefix(note, noLog) {
		out["note"] = noLog + plainDeviceLogReason(strings.TrimSuffix(note[len(noLog):], ")")) + ")"
	}
	// An app's own process has its name, or its name and a suffix.
	app, _ := crash["app"].(string)
	process, _ := crash["process"].(string)
	if suffix, ok := strings.CutPrefix(process, app); app != "" && ok && deviceProcessSuffix.MatchString(suffix) {
		out["process"] = process
	}
	return out
}

// Why no device log was read (pkg/protocol/appium, crash.go). What follows
// such an opening is the server's.
var (
	deviceLogFailed = regexp.MustCompile(`^(the server would not list its log types|the server offers no logcat log|the device log could not be read(?: \(\d+ failures in a row\))?)(?:$|: | \(log types: )`)
	deviceLogUnread = []string{
		"iOS crash logs are not read yet; the app's state shows that it stopped, not why",
		"an iPad's or iPhone's log is read only after the app stopped, to find the reason, and APEX Load does not keep it",
		"the platform is unknown, so no device log is read",
		deviceLogNotRead,
	}
	deviceLogAgain = regexp.MustCompile(`^(the device log became readable again at [0-9TZ:+.-]+; it had been unavailable: )(.*)$`)
)

const deviceLogNotRead = "no device log was read"

func plainDeviceLogReason(said string) string {
	said = strings.TrimSpace(said)
	if slices.Contains(deviceLogUnread, said) {
		return said
	}
	if match := deviceLogFailed.FindStringSubmatch(said); match != nil {
		return match[1]
	}
	return deviceLogNotRead
}

func plainDeviceLogRecovered(said string) string {
	if match := deviceLogAgain.FindStringSubmatch(strings.TrimSpace(said)); match != nil {
		return match[1] + plainDeviceLogReason(match[2])
	}
	return "the device log became readable again"
}

// deviceMetricUnread stands for what a driver, or the device, answered in
// place of a metric.
const deviceMetricUnread = "could not be read"

// Why a device metric has no value (pkg/protocol/appium, metrics.go and
// metric_sources.go): one "<source>: <reason>" for each source tried, joined
// by "; ". An error of the driver can be such a reason, and the adapter cuts a
// long text off with "…".
var (
	deviceMetricSource = `(?:mobile: (?:getPerformanceData (?:memoryinfo|batteryinfo|networkinfo|cpuinfo)|batteryInfo|shell (?:top|dumpsys (?:gfxinfo|meminfo <pid>|thermalservice)))|provider metrics API)`
	deviceMetricReason = func() string {
		failed := `(?:` + strings.Join([]string{
			deviceMetricUnread,
			engine.DeviceServerReasonPattern,
			`did not answer within the \d+ ms a sample round may take`,
			`mobile: shell is off on this Appium server \(your own server needs --allow-insecure=uiautomator2:adb_shell\)`,
			`the device reports no battery level`,
			`getPerformanceData [a-z]+ answered no data`,
			`getPerformanceData answered no \w+`,
			`getPerformanceData networkinfo has no bucket start, rb or tb column`,
			`top's header (?:has no %CPU column or does not end with the command|names no CPU total)`,
			`top answered no process table`,
			`dumpsys gfxinfo has no frame statistics for [\w.]+`,
			`dumpsys thermalservice reports no battery temperature`,
			`dumpsys meminfo <pid> answered no (?:section for pid <pid> \([\w.]+\)|TOTAL PSS for [\w.]+)`,
			`getPerformanceData answered no number for \w+`,
			`top shows no number in %CPU for [\w.]+`,
		}, "|") + `)`
		return `(?:(?:` + deviceMetricSource + `: )?(?:` + strings.Join([]string{
			failed,
			`failed \d+ samples in a row(?:: ` + failed + `)?`,
			`this device provider is not asked for adb shell`,
			`not probed: the probe ran out of time; tried again after the next step`,
			`no app package: mobile: getCurrentPackage did not answer within the \d+ ms a probe may take \(set appium:appPackage\)`,
			`no app package \(set appium:appPackage, or have the app in front when the session opens\)`,
			`answered no \w+`,
			`no row for the app`,
			`dropped: \d+ sample rounds in a row went over the \d+ ms budget \(the last took \d+ ms\), and this was the last one's slowest optional source \(\d+ ms\)`,
		}, "|") + `)|APEX has no source for it on iOS \(checked on a simulated iPad, never on a real one\)|no source for \w+ on (?:iOS|Android|an unknown platform)|the sampler stopped)`
	}()
	deviceMetricOwn = regexp.MustCompile(`^` + deviceMetricReason + `(?:; |$)`)
	// deviceMetricCut matches the start of such a reason, cut off.
	deviceMetricCut = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(?:` + patternOfStarts(deviceMetricReason) + `)…$`)
	})
	deviceMetricFailed = regexp.MustCompile(`^(` + deviceMetricSource + `: )?(failed \d+ samples in a row|the sampler stopped)?`)
	deviceMetricNext   = regexp.MustCompile(`; ` + deviceMetricSource + `: `)
	// deviceMetricValues are the parts of APEX's own reasons that come from
	// the device: a process id, and what stood in place of a number.
	deviceMetricValues = []struct {
		said  *regexp.Regexp
		plain string
	}{
		{regexp.MustCompile(`\b(dumpsys meminfo|for pid) \d+`), "$1 <pid>"},
		{regexp.MustCompile(`\bgetPerformanceData answered (\w+) "(?:[^"\\]|\\.)*(?:", not a number|…$)`), "getPerformanceData answered no number for $1"},
		{regexp.MustCompile(`\btop shows %CPU "(?:[^"\\]|\\.)*" for `), "top shows no number in %CPU for "},
	}
)

// patternOfStarts is a regular expression of every start of what pattern
// matches.
func patternOfStarts(pattern string) string {
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		panic(err)
	}
	var starts func(re *syntax.Regexp) string
	starts = func(re *syntax.Regexp) string {
		switch re.Op {
		case syntax.OpLiteral:
			out := ""
			for _, letter := range slices.Backward(re.Rune) {
				out = `(?:` + regexp.QuoteMeta(string(letter)) + out + `)?`
			}
			return out
		case syntax.OpConcat:
			out := ""
			for _, part := range slices.Backward(re.Sub) {
				out = `(?:(?:` + part.String() + `)` + out + `|` + starts(part) + `)`
			}
			return out
		case syntax.OpAlternate:
			var out []string
			for _, choice := range re.Sub {
				out = append(out, starts(choice))
			}
			return `(?:` + strings.Join(out, `|`) + `)`
		case syntax.OpCapture, syntax.OpQuest:
			return starts(re.Sub[0])
		case syntax.OpStar, syntax.OpPlus:
			return `(?:` + re.Sub[0].String() + `)*` + starts(re.Sub[0])
		}
		return `(?:` + re.String() + `)?`
	}
	return starts(parsed.Simplify())
}

// plainDeviceMetricReason is why a device metric has no value, in APEX's words
// only: each source keeps a reason that is APEX's own, any other gives the
// driver's fixed error code as a failed step's reason does, and one without a
// code reads "could not be read".
func plainDeviceMetricReason(said string) string {
	var out []string
	rest := strings.TrimSpace(said)
	for _, value := range deviceMetricValues {
		rest = value.said.ReplaceAllString(rest, value.plain)
	}
	for rest != "" {
		if own := deviceMetricOwn.FindString(rest); own != "" {
			out = append(out, strings.TrimSuffix(own, "; "))
			rest = rest[len(own):]
			continue
		}
		reason, next := rest, ""
		if at := deviceMetricNext.FindStringIndex(rest); at != nil {
			reason, next = rest[:at[0]], rest[at[0]+len("; "):]
		}
		rest = next
		if strings.HasSuffix(reason, "…") && deviceMetricCut().MatchString(reason) {
			out = append(out, reason)
			continue
		}
		match := deviceMetricFailed.FindStringSubmatch(reason)
		answer := engine.DeviceServerReason(reason)
		switch {
		case match[2] == "the sampler stopped":
			answer = match[2]
		case match[2] != "" && answer != "":
			answer = match[2] + ": " + answer
		}
		out = append(out, match[1]+cmp.Or(answer, match[2], deviceMetricUnread))
	}
	return strings.Join(out, "; ")
}

// Why the report has no figure of a device metric that a source may have.
const (
	deviceMetricsOff       = "device metrics were off"
	deviceMetricNoSample   = "no sample of it was recorded"
	deviceMetricMerged     = "several devices are merged in this row"
	deviceMetricFirstGone  = "the first sample is not in the archived steps"
	deviceMetricSourceGone = "the source was not recorded"
)

func plainReportMetricReason(said string) string {
	switch said {
	case "", deviceMetricsOff, deviceMetricNoSample, deviceMetricMerged, deviceMetricFirstGone, deviceMetricSourceGone:
		return said
	}
	return plainDeviceMetricReason(said)
}

// plainDeviceExperience is the report's device section in APEX's words only.
// It is a copy: the run's page reads the report itself.
func plainDeviceExperience(experience *RunArchiveDeviceExperience) *RunArchiveDeviceExperience {
	if experience == nil {
		return nil
	}
	out := *experience
	out.Devices = slices.Clone(out.Devices)
	for i := range out.Devices {
		device := &out.Devices[i]
		if reason := plainDeviceFailureReason(*device); reason != "" {
			device.FailureReason, device.FailureReasonPlain = reason, reason
		}
	}
	out.Resources = slices.Clone(out.Resources)
	for i := range out.Resources {
		row := &out.Resources[i]
		for _, value := range []*DeviceExperienceValue{&row.CPUAvg, &row.CPUMax, &row.MemoryMax, &row.MemoryGrow, &row.BatteryDrop, &row.JankyPct} {
			value.Unavailable = plainReportMetricReason(value.Unavailable)
		}
		row.Sources = slices.Clone(row.Sources)
		for j := range row.Sources {
			row.Sources[j].Unavailable = plainReportMetricReason(row.Sources[j].Unavailable)
		}
	}
	return &out
}

// plainDeviceReport is the report as its JSON download gives it: like every
// other format, without the driver's words. It is a copy, because the run's
// page reads the report itself, with the full errors.
func plainDeviceReport(report *RunArchiveReport) *RunArchiveReport {
	if report == nil {
		return nil
	}
	out := *report
	out.DeviceExperience = plainDeviceExperience(out.DeviceExperience)
	out.DeviceSessions = slices.Clone(out.DeviceSessions)
	for i := range out.DeviceSessions {
		session := &out.DeviceSessions[i]
		session.MetricSources = maps.Clone(session.MetricSources)
		for metric, source := range session.MetricSources {
			if source.Unavailable != "" {
				source.Unavailable = plainDeviceMetricReason(source.Unavailable)
				session.MetricSources[metric] = source
			}
		}
	}
	out.DeviceSessionsUnopened = slices.Clone(out.DeviceSessionsUnopened)
	for i := range out.DeviceSessionsUnopened {
		if said := strings.TrimSpace(out.DeviceSessionsUnopened[i].FailureReason); said != "" {
			out.DeviceSessionsUnopened[i].FailureReason = plainDeviceSessionReason(said)
		}
	}
	return &out
}

// deviceErrorText matches an error of the device adapter by its own words, with
// or without a driver's beside them.
var deviceErrorText = regexp.MustCompile(`(?i)^(?:` + deviceSessionErrorStart + `|session_lost: .*appium|mobile: )|\bappium (?:(?:get|post|delete) /|[a-z ]+(?:: | \(http \d+\)))`)

// deviceSharedOpening matches how other protocols open an error too, so that
// it names no device by itself.
var deviceSharedOpening = regexp.MustCompile(`(?i)^(?:session_lost: |refusing to execute action |unresolved (?:secret|file asset) reference)`)

// plainDeviceTxError is plainDeviceRowError for the last error of an
// aggregate. A stored point does not say which of a name's rows failed last:
// where an HTTP group and a device group share the name, the error's own
// opening tells.
func plainDeviceTxError(action string, tx *TxMetrics) (reason string, ok bool) {
	row := TransactionEvent{ActionName: cmp.Or(strings.TrimSpace(tx.Name), action), ErrorMessage: tx.LastErrorMessage, DependencyType: tx.LastErrorDependencyType, DurationMs: tx.P99Ms}
	if row.ActionName == metricSLADeviceSessionAction && tx.P99Ms == 0 && tx.AvgMs == 0 && tx.NotTimed == 0 {
		// The engine's own row of a session that never opened: it has no
		// duration, which a script's step of that name has unless it was
		// not timed.
		row.Phase, row.DurationMs = "init", 0
	}
	return plainDeviceRowError(row)
}

// plainDeviceLiveMetrics is point with the last errors of device rows worded
// for an export. A point without any, as every point of a run without a device
// group is, is returned as it is.
func plainDeviceLiveMetrics(point *LiveMetrics, groups []TestGroup) *LiveMetrics {
	if point == nil || !runHasDeviceObserver(groups) {
		return point
	}
	out := *point
	var changed bool
	out.Device, changed = plainDeviceSummary(point.Device)
	for _, values := range []*map[string]*TxMetrics{&out.Transactions, &out.DependencyHealth, &out.SOAPOperations, &out.NetworkProfiles, &out.Properties, &out.ByRegion} {
		copied := false
		for name, tx := range *values {
			if tx == nil || strings.TrimSpace(tx.LastErrorMessage) == "" {
				continue
			}
			row := *tx
			if row.LastErrorDependencyType == "" {
				row.LastErrorDependencyType = row.DependencyType
				if (row.DependencyType == "" || row.DependencyType == "multiple") &&
					(deviceErrorText.MatchString(row.LastErrorMessage) || !deviceSharedOpening.MatchString(row.LastErrorMessage) && plainDeviceStepReason(row.LastErrorMessage) != "") {
					row.LastErrorDependencyType = "appium"
				}
			}
			if strings.HasPrefix(row.LastErrorMessage, deviceSessionErrorStart) && row.LastErrorDependencyType == "appium" {
				// A region's or a dependency's entry has no name of the row.
				row.Name, row.P99Ms, row.AvgMs, row.NotTimed = metricSLADeviceSessionAction, 0, 0, 0
			}
			reason, ok := plainDeviceTxError(name, &row)
			if !ok || reason == tx.LastErrorMessage {
				continue
			}
			if !copied {
				*values = maps.Clone(*values)
				copied, changed = true, true
			}
			worded := *tx
			worded.LastErrorMessage = reason
			(*values)[name] = &worded
		}
	}
	if !changed {
		return point
	}
	return &out
}
