package api

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// A device observer's first step, and its first after a renewal that
// changed the device, carries its device session record
// (protocol_evidence.device_observer). The run report lists the latest
// record of each group's VUser: which provider ran it and which device.

// maxDeviceSessions bounds the device sessions a run reports, and
// maxDeviceSessionsUnopened the Appium VUsers it lists with no session.
const (
	maxDeviceSessions         = 256
	maxDeviceSessionsUnopened = 256
	// maxDeviceSessionAttempts bounds the Appium VUsers the report follows
	// while it reads the transactions.
	maxDeviceSessionAttempts = 1 << 16
	// maxDeviceSessionBuilds bounds the app builds kept per VUser.
	maxDeviceSessionBuilds = 8
)

// DeviceSession is one device observer VUser's latest session record
// (deviceprovider.SessionRecord): which provider ran it and which device.
type DeviceSession struct {
	Group   string `json:"group"`
	VUserID int    `json:"vuser_id"`
	// SessionKey names the session in the steps route
	// (GET /api/v1/tests/{id}/archive/device/sessions/{session}/steps).
	SessionKey      string `json:"session_key"`
	Provider        string `json:"provider"`
	ProviderRef     string `json:"provider_ref,omitempty"`
	DashboardURL    string `json:"dashboard_url,omitempty"`
	DeviceLabel     string `json:"device_label,omitempty"`
	Platform        string `json:"platform,omitempty"`
	PlatformVersion string `json:"platform_version,omitempty"`
	Model           string `json:"model,omitempty"`
	Manufacturer    string `json:"manufacturer,omitempty"`
	Screen          string `json:"screen,omitempty"`
	// DeviceTag names the device without its serial: 6 hex characters of
	// a SHA-256 over a fixed prefix and the udid the server reported.
	DeviceTag string `json:"device_tag,omitempty"`
	// DeviceKind says whether an iOS session ran on a "real" device or a
	// "simulator", or that it is "not_confirmed". Like the four fields below
	// it is empty, which is unknown, for Android, a device cloud and a run of
	// an older generator.
	DeviceKind string `json:"device_kind,omitempty"`
	// WindowSize is the size of an iOS session's window in points as it
	// opened ("820x1180"), and Orientation "portrait" or "landscape".
	WindowSize  string `json:"window_size,omitempty"`
	Orientation string `json:"orientation,omitempty"`
	// ThermalStart and ThermalEnd are an iOS device's thermal state
	// ("nominal", "fair", "serious" or "critical") as its VUser's first
	// session opened and as the VUser ended. After a renewal on the same
	// device the first known start stays, unless the device was serious or
	// critical, and hotter, at the renewal
	// (deviceprovider.SessionRecord.WithIOSDevice). A lost session has no end
	// reading.
	ThermalStart string `json:"thermal_start,omitempty"`
	ThermalEnd   string `json:"thermal_end,omitempty"`
	// AppPackage is the app the device metrics describe, and AppPackageFrom
	// where it came from ("capabilities", "app_id" or "current_package").
	AppPackage     string `json:"app_package,omitempty"`
	AppPackageFrom string `json:"app_package_from,omitempty"`
	// AppID, AppVersion and AppBuild name the app build the session opened,
	// and AppSource where the version and build came from ("provider",
	// "device", "declared" or "unknown").
	AppID      string `json:"app_id,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
	AppBuild   string `json:"app_build,omitempty"`
	AppSource  string `json:"app_source,omitempty"`
	// MetricSources says, per device metric, which source the sampler kept
	// (and whether the value is the app's or the device's, with any note
	// and app note), or why the metric is unavailable; nil when metrics
	// were off.
	MetricSources map[string]deviceprovider.MetricSource `json:"metric_sources,omitempty"`
	// VideoRecordings counts the screen recordings an iPad on its own Appium
	// server started, VideoUnavailable says why its screen was not recorded
	// (any more), and VideoCleanUp that a recording was lost and may still be
	// on it. They are as the session's last step carried them.
	VideoRecordings  int    `json:"video_recordings,omitempty"`
	VideoUnavailable string `json:"video_unavailable,omitempty"`
	VideoCleanUp     string `json:"video_cleanup,omitempty"`
	// FreezeCheckUnavailable says why the record's iOS session could not tell
	// whether the app had frozen; empty when it did not say.
	FreezeCheckUnavailable string `json:"freeze_check_unavailable,omitempty"`
	// pixelsWithheld is the record's protocol.DevicePixelsWithheld* reason,
	// for the report's device experience (DeviceExperienceDevice.PixelsNote).
	pixelsWithheld string
}

// DeviceSessionUnopened is a VUser of an Appium group that wrote rows but
// has no device session record, no successful row and no row that reached
// the device (device_step evidence): usually its session did not open (the
// engine writes one failed "Device session" row when an Appium VUser's
// Init fails), though a dropped record looks the same. FailureReason is
// its first error.
type DeviceSessionUnopened struct {
	Group   string `json:"group"`
	VUserID int    `json:"vuser_id"`
	// SessionKey names the VUser in the steps route, which returns its rows
	// and, when none reached the device, its failure reason.
	SessionKey    string `json:"session_key"`
	FailureReason string `json:"failure_reason,omitempty"`
	Steps         int64  `json:"steps"`
	FailedSteps   int64  `json:"failed_steps"`
	// DeviceSelector says which device of its group's device list the
	// VUser asked for; nil for a group without one.
	DeviceSelector *DeviceSelectorPosition `json:"device_selector,omitempty"`
}

// DeviceSelectorPosition is an entry of a group's device list as its failed
// session row names it: its place, and what it asked for, without a udid.
// Name is set on a device cloud only.
type DeviceSelectorPosition struct {
	Index           int    `json:"index"`
	Count           int    `json:"count"`
	Name            string `json:"name,omitempty"`
	Platform        string `json:"platform,omitempty"`
	PlatformVersion string `json:"platform_version,omitempty"`
}

// deviceVUserName is what a report calls a device session's VUser. The session
// of a group's shared init and teardown is no VUser's; only its init can be
// listed as not opened. The dashboard uses the same words (deviceLaneModel.ts).
func deviceVUserName(vuser int, opened bool) string {
	switch {
	case vuser != sharedLifecycleVUserID:
		return fmt.Sprintf("VUser %d", vuser)
	case opened:
		return "shared init/teardown"
	}
	return "shared init"
}

// name is what a report calls the VUser: by its device's place in the list
// ("Phones, device 2 (Galaxy S24, Android 14)"), or by its number. The
// dashboard's device lanes use the same words (deviceLaneModel.ts).
func (u DeviceSessionUnopened) name() string {
	selector := u.DeviceSelector
	if selector == nil {
		return u.Group + ", " + deviceVUserName(u.VUserID, false)
	}
	var about []string
	if selector.Name != "" {
		about = append(about, selector.Name)
	}
	if selector.PlatformVersion != "" {
		about = append(about, cmp.Or(selector.Platform, "OS")+" "+selector.PlatformVersion)
	}
	name := fmt.Sprintf("%s, device %d", u.Group, selector.Index)
	if len(about) > 0 {
		name += " (" + strings.Join(about, ", ") + ")"
	}
	return name
}

// deviceSessionAttempt is what an Appium group's VUser wrote: its step
// rows, the failed ones, its first error, the device list entry a row named,
// and whether any row succeeded or reached the device (device_step
// evidence), which shows its session opened.
type deviceSessionAttempt struct {
	steps, failed int64
	reason        string
	selector      *DeviceSelectorPosition
	opened        bool
}

type deviceSessionKey struct {
	group string
	vuser int
}

type deviceSessionRow struct {
	record deviceprovider.SessionRecord
	at     time.Time
	// builds are the app builds the VUser's sessions opened: a renewed or
	// parallel session can open another than the latest record names.
	builds []deviceSessionBuild
}

// deviceSessionBuild is the app build one session named. ref is the
// provider's session id, whose later record replaces an earlier one.
type deviceSessionBuild struct {
	provider, ref, appID, version, build, source string
	at                                           time.Time
}

func (b deviceSessionBuild) sameBuild(other deviceSessionBuild) bool {
	return b.provider == other.provider && b.appID == other.appID && b.version == other.version && b.build == other.build && b.source == other.source
}

// addBuild keeps the build a record names, and reports whether there was
// room for it.
func (r *deviceSessionRow) addBuild(record deviceprovider.SessionRecord, at time.Time) bool {
	if record.AppSource == "" {
		return true
	}
	named := deviceSessionBuild{provider: record.Provider, ref: record.ProviderRef, appID: record.AppID, version: record.AppVersion, build: record.AppBuild, source: record.AppSource, at: at}
	for i := range r.builds {
		if have := r.builds[i]; have.ref == named.ref && (named.ref != "" || have.sameBuild(named)) {
			if !at.Before(have.at) {
				r.builds[i] = named
			}
			return true
		}
	}
	if len(r.builds) >= maxDeviceSessionBuilds {
		// Sessions of one build need only one place.
		if slices.ContainsFunc(r.builds, named.sameBuild) {
			return true
		}
		spare := -1
		for i, have := range r.builds {
			if slices.ContainsFunc(r.builds[i+1:], have.sameBuild) {
				spare = i
				break
			}
		}
		if spare < 0 {
			return false
		}
		r.builds = slices.Delete(r.builds, spare, spare+1)
	}
	r.builds = append(r.builds, named)
	return true
}

type archiveDeviceSessionAccumulator struct {
	rows map[deviceSessionKey]deviceSessionRow
	// omitted counts the VUsers past maxDeviceSessions.
	omitted map[deviceSessionKey]struct{}
	// buildsDropped: a listed VUser opened more than maxDeviceSessionBuilds.
	buildsDropped bool
	// flushDropped counts the session records flushed at a VUser's end
	// that a window's device summary left out (past
	// protocol.MaxDeviceSummarySessions or shed for size on a generator, or
	// past MaxDeviceSummarySessions when the controller merged the
	// generators' windows of one interval): newer than any step's record,
	// so that VUser's listed session, if any, is older.
	flushDropped int64
	// appiumGroups are the run's Appium groups (from the archive's
	// provenance); attempts follows their VUsers' step rows, so the report
	// can list those whose session never opened. attemptsDropped holds the
	// VUsers past maxDeviceSessionAttempts and whether a row showed their
	// session opened (at most maxDeviceSessionAttempts of them;
	// attemptsOverflow notes any more).
	appiumGroups     map[string]struct{}
	attempts         map[deviceSessionKey]*deviceSessionAttempt
	attemptsDropped  map[deviceSessionKey]bool
	attemptsOverflow bool
}

func newArchiveDeviceSessionAccumulator() *archiveDeviceSessionAccumulator {
	return &archiveDeviceSessionAccumulator{rows: map[deviceSessionKey]deviceSessionRow{}, omitted: map[deviceSessionKey]struct{}{}, attempts: map[deviceSessionKey]*deviceSessionAttempt{}}
}

// watchAppiumGroups names the run's Appium groups, whose VUsers with no
// session record the report lists (archives without group provenance list
// none).
func (a *archiveDeviceSessionAccumulator) watchAppiumGroups(groups []TestGroup) {
	for _, group := range groups {
		if !strings.EqualFold(strings.TrimSpace(group.Protocol), "appium") {
			continue
		}
		if a.appiumGroups == nil {
			a.appiumGroups = map[string]struct{}{}
		}
		a.appiumGroups[group.Name] = struct{}{}
	}
}

// merge keeps the record a transaction carries; a later one for the same
// VUser replaces it. A step row of an Appium group counts toward its
// VUser's attempt.
func (a *archiveDeviceSessionAccumulator) merge(tx TransactionEvent) {
	a.attempt(tx)
	raw, present := tx.ProtocolEvidence[deviceprovider.EvidenceKey]
	if !present {
		return
	}
	a.keep(tx.Group, tx.VUserID, tx.Timestamp, raw)
}

func (a *archiveDeviceSessionAccumulator) attempt(tx TransactionEvent) {
	if _, appium := a.appiumGroups[tx.Group]; !appium || tx.BusinessTransaction || tx.Population == "transaction" {
		return
	}
	key := deviceSessionKey{group: tx.Group, vuser: tx.VUserID}
	_, reachedDevice := tx.ProtocolEvidence[deviceStepEvidenceKey]
	opened := tx.Success || reachedDevice
	attempt := a.attempts[key]
	if attempt == nil {
		if len(a.attempts) >= maxDeviceSessionAttempts {
			a.dropAttempt(key, opened)
			return
		}
		attempt = &deviceSessionAttempt{}
		a.attempts[key] = attempt
	}
	attempt.steps++
	attempt.opened = attempt.opened || opened
	if entry, named := deviceprovider.DeviceEntryFromEvidence(tx.ProtocolEvidence[deviceprovider.SelectorEvidenceKey]); named {
		attempt.selector = &DeviceSelectorPosition{Index: entry.Index, Count: entry.Count, Name: entry.Name, Platform: entry.Platform, PlatformVersion: entry.PlatformVersion}
	}
	if !tx.Success {
		attempt.failed++
		if attempt.reason == "" && tx.ErrorMessage != "" {
			attempt.reason = truncateRunes(tx.ErrorMessage, maxDeviceStepErrorRunes)
		}
	}
}

// dropAttempt notes a VUser past maxDeviceSessionAttempts: one with no
// sign that its session opened counts once toward the omitted unopened
// VUsers; once a row shows it opened it never counts, whatever its later
// rows say.
func (a *archiveDeviceSessionAccumulator) dropAttempt(key deviceSessionKey, opened bool) {
	if wasOpened, seen := a.attemptsDropped[key]; seen {
		if opened && !wasOpened {
			a.attemptsDropped[key] = true
		}
		return
	}
	if len(a.attemptsDropped) >= maxDeviceSessionAttempts {
		a.attemptsOverflow = true
		return
	}
	if a.attemptsDropped == nil {
		a.attemptsDropped = map[deviceSessionKey]bool{}
	}
	a.attemptsDropped[key] = opened
}

// unopened lists the Appium groups' VUsers that wrote rows but have no
// session record, no successful row and no row that reached the device,
// by group then VUser, at most maxDeviceSessionsUnopened; omitted counts
// the rest (a lower bound once attemptsOverflow is set).
func (a *archiveDeviceSessionAccumulator) unopened() (out []DeviceSessionUnopened, omitted int) {
	for key, attempt := range a.attempts {
		if attempt.opened {
			continue
		}
		if _, listed := a.rows[key]; listed {
			continue
		}
		if _, past := a.omitted[key]; past {
			continue
		}
		out = append(out, DeviceSessionUnopened{Group: key.group, VUserID: key.vuser, SessionKey: DeviceSessionKey(key.group, key.vuser),
			FailureReason: attempt.reason, Steps: attempt.steps, FailedSteps: attempt.failed, DeviceSelector: attempt.selector})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].VUserID < out[j].VUserID
	})
	for key, opened := range a.attemptsDropped {
		if opened {
			continue
		}
		_, listed := a.rows[key]
		_, past := a.omitted[key]
		if !listed && !past {
			omitted++
		}
	}
	if len(out) > maxDeviceSessionsUnopened {
		omitted += len(out) - maxDeviceSessionsUnopened
		out = out[:maxDeviceSessionsUnopened:maxDeviceSessionsUnopened]
	}
	return out, omitted
}

// mergeFlushed keeps the records a window's device summary carries: those
// that changed after a VUser's last step, flushed when it ended, which no
// transaction carries; and counts the ones it left out.
func (a *archiveDeviceSessionAccumulator) mergeFlushed(summary *protocol.DeviceSummary) {
	if summary == nil {
		return
	}
	if summary.SessionsDropped > 0 && a.flushDropped <= math.MaxInt64-summary.SessionsDropped {
		a.flushDropped += summary.SessionsDropped
	}
	for _, session := range summary.Sessions {
		var evidence map[string]any
		if json.Unmarshal(session.Record, &evidence) != nil {
			continue
		}
		a.keep(session.Group, session.VUserID, session.At, evidence)
	}
}

// mergeReportDeviceMetrics adds a window's device summary to the report's
// run-level one, without the flushed session records: the report lists
// those as device sessions.
func mergeReportDeviceMetrics(dst **protocol.DeviceSummary, window *protocol.DeviceSummary) {
	protocol.MergeDeviceSummaries(dst, window)
	if *dst != nil {
		(*dst).Sessions = nil
		if (*dst).Empty() {
			*dst = nil
		}
	}
}

func (a *archiveDeviceSessionAccumulator) keep(group string, vuser int, at time.Time, raw any) {
	record, ok := deviceprovider.RecordFromEvidence(raw)
	if !ok {
		return
	}
	key := deviceSessionKey{group: group, vuser: vuser}
	existing, seen := a.rows[key]
	if !seen && len(a.rows) >= maxDeviceSessions {
		if len(a.omitted) < 1<<16 {
			a.omitted[key] = struct{}{}
		}
		return
	}
	if !existing.addBuild(record, at) {
		a.buildsDropped = true
	}
	if !seen || !at.Before(existing.at) {
		existing.record, existing.at = record, at
	}
	a.rows[key] = existing
}

// groupBuild is an app build and the group of the VUser that opened it.
type groupBuild struct {
	group string
	deviceSessionBuild
}

// appBuilds is each listed VUser's distinct app builds, by group, VUser,
// then time; incomplete when some sessions' builds are left out.
func (a *archiveDeviceSessionAccumulator) appBuilds() (builds []groupBuild, incomplete bool) {
	keys := slices.SortedFunc(maps.Keys(a.rows), func(x, y deviceSessionKey) int {
		return cmp.Or(strings.Compare(x.group, y.group), cmp.Compare(x.vuser, y.vuser))
	})
	for _, key := range keys {
		var own []deviceSessionBuild
		for _, build := range a.rows[key].builds {
			if !slices.ContainsFunc(own, build.sameBuild) {
				own = append(own, build)
			}
		}
		slices.SortStableFunc(own, func(x, y deviceSessionBuild) int { return x.at.Compare(y.at) })
		for _, build := range own {
			builds = append(builds, groupBuild{group: key.group, deviceSessionBuild: build})
		}
	}
	return builds, a.buildsDropped || a.omittedCount() > 0
}

// omittedCount is how many sessions the report leaves out: the VUsers past
// maxDeviceSessions and the flushed records the windows dropped
// (staleCount).
func (a *archiveDeviceSessionAccumulator) omittedCount() int {
	return len(a.omitted) + a.staleCount()
}

// staleCount is how many session records flushed at a VUser's end
// were dropped before the report: each VUser's listed session may be an
// older one.
func (a *archiveDeviceSessionAccumulator) staleCount() int {
	return int(min(a.flushDropped, int64(math.MaxInt32)))
}

// unlisted reports a VUser the report leaves out of its device sessions
// (past maxDeviceSessions). The decision is final once made: the listed
// sessions only grow, and a VUser's first record rides on its first step
// row, which this accumulator reads before the device experience does.
func (a *archiveDeviceSessionAccumulator) unlisted(key deviceSessionKey) bool {
	_, omitted := a.omitted[key]
	return omitted
}

// crashWatchReason is why a VUser's latest session watched no app for
// crashes, as its record says.
func (a *archiveDeviceSessionAccumulator) crashWatchReason(group string, vuser int) string {
	row, ok := a.rows[deviceSessionKey{group: group, vuser: vuser}]
	if !ok {
		return ""
	}
	return row.record.CrashWatchReason
}

// result is the sessions by group, then VUser.
func (a *archiveDeviceSessionAccumulator) result() []DeviceSession {
	if len(a.rows) == 0 {
		return nil
	}
	out := make([]DeviceSession, 0, len(a.rows))
	for key, row := range a.rows {
		record := row.record
		out = append(out, DeviceSession{
			Group: key.group, VUserID: key.vuser, SessionKey: DeviceSessionKey(key.group, key.vuser),
			Provider: record.Provider, ProviderRef: record.ProviderRef, DashboardURL: record.DashboardURL,
			DeviceLabel: record.DeviceLabel, Platform: record.Platform, PlatformVersion: record.PlatformVersion,
			Model: record.Model, Manufacturer: record.Manufacturer, Screen: record.Screen, DeviceTag: record.DeviceTag,
			DeviceKind: string(record.DeviceKind), WindowSize: record.WindowSize, Orientation: record.Orientation,
			ThermalStart: record.ThermalStart, ThermalEnd: record.ThermalEnd,
			AppPackage: record.AppPackage, AppPackageFrom: record.AppPackageFrom,
			AppID: record.AppID, AppVersion: record.AppVersion, AppBuild: record.AppBuild, AppSource: record.AppSource,
			MetricSources:   maps.Clone(record.MetricSources),
			VideoRecordings: record.VideoRecordings, VideoUnavailable: record.VideoUnavailable, VideoCleanUp: record.VideoCleanUp,
			FreezeCheckUnavailable: record.FreezeCheckUnavailable,
			pixelsWithheld:         record.PixelsWithheld,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].VUserID < out[j].VUserID
	})
	return out
}
