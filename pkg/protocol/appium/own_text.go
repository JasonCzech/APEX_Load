package appium

import (
	"fmt"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// The sentences this package writes into a row's evidence and into the session
// record, apart from those beside their code (ios_freeze.go, evidence.go,
// ios_video.go). An export keeps a text only when it knows the sentence
// (pkg/api, device_export_privacy.go): OwnTexts gives them all to its test, so
// a new or changed one belongs there too.

// Why a device metric has no value. A driver's error can follow the last %s or
// %v of a sentence.
const (
	ownNoBatteryLevel       = "the device reports no battery level"
	ownNoMeminfoSection     = "dumpsys meminfo %s answered no section for pid %s (%s)"
	ownNoTotalPSS           = "dumpsys meminfo %s answered no TOTAL PSS for %s"
	ownNoPerfData           = "getPerformanceData %s answered no data"
	ownNoPerfColumn         = "getPerformanceData answered no %s"
	ownPerfNoNumber         = "getPerformanceData answered %s %q, not a number"
	ownNoNetworkColumns     = "getPerformanceData networkinfo has no bucket start, rb or tb column"
	ownNoTopColumns         = "top's header has no %%CPU column or does not end with the command"
	ownTopNoNumber          = "top shows %%CPU %q for %s"
	ownNoTopTotal           = "top's header names no CPU total"
	ownNoTopTable           = "top answered no process table"
	ownNoFrameStats         = "dumpsys gfxinfo has no frame statistics for %s"
	ownNoBatteryTemperature = "dumpsys thermalservice reports no battery temperature"
	ownSamplerStopped       = "the sampler stopped: %v"
	ownNotProbed            = "not probed: the probe ran out of time; tried again after the next step"
	ownNoPackageAnswer      = "no app package: mobile: getCurrentPackage did not answer within the %d ms a probe may take (set appium:appPackage)"
	ownNoAnswerInRound      = "did not answer within the %d ms a sample round may take"
	ownFailedSamples        = "failed %d samples in a row: %s"
	ownDropped              = "dropped: %d sample rounds in a row went over the %d ms budget (the last took %d ms), and this was the last one's slowest optional source (%d ms)"
	ownNoSource             = "no source for %s on %s"
	ownNoSourceOnIOS        = "APEX has no source for it on iOS (checked on a simulated iPad, never on a real one)"
	ownNoAdbShell           = "this device provider is not asked for adb shell"
	ownNoPackage            = "no app package (set appium:appPackage, or have the app in front when the session opens)"
	ownNoRow                = "no row for the app"
	ownAnsweredNo           = "answered no "
)

// Why no device log was read, and what a crash says beside its log.
const (
	ownNoLogTypes      = "the server would not list its log types: "
	ownNoLogcat        = "the server offers no logcat log (log types: %s)"
	ownLogUnread       = "the device log could not be read: "
	ownLogFailed       = "the device log could not be read (%d failures in a row): %s"
	ownNoIOSLog        = "iOS crash logs are not read yet; the app's state shows that it stopped, not why"
	ownIOSLogAfterStop = "an iPad's or iPhone's log is read only after the app stopped, to find the reason, and APEX Load does not keep it"
	ownNoPlatform      = "the platform is unknown, so no device log is read"
	ownLogAgain        = "the device log became readable again at %s; it had been unavailable: %s"
	ownLogUnavailable  = "the device log is unavailable"
	ownLogBacklogGone  = "the device log became readable again before this step; what it logged while unreadable was discarded with its backlog"
	ownRunningAgain    = "the app was running again by the time of this step"
	ownStartedAgain    = "it was in the background, and this step started it again"
	ownNotIdle         = "it did not become idle for a look at its screen within %s s (frozen, or busy without a pause)"
)

// Why an iOS app stopped, as iOS logged it (parseAppExit).
const (
	stopByItself      = "iOS says the app ended itself"
	stopTrap          = "iOS says it crashed: SIGTRAP (its own code stopped on an error)"
	stopAbort         = "iOS says it crashed: SIGABRT (it gave up after an error)"
	stopSegv          = "iOS says it crashed: SIGSEGV (it used memory it may not use)"
	stopSignal        = "iOS says a signal ended it (%s)"
	stopForMemory     = "iOS says it ended the app to free memory"
	stopOnRequest     = "iOS says it was closed on request; no step of this script did that"
	stopForceQuit     = "iOS says it was force-quit; no step of this script did that"
	stopUnknownReason = "iOS gives a reason APEX Load does not know yet: %s(%s), %s"
)

// Why an app is not watched for crashes.
const (
	watchNoAppState = "the server does not know mobile: queryAppState, so nothing shows that the app stopped"
	watchOnlyBehind = "the app %s was only seen behind another app in this session, never in front; check its bundle id"
	watchNotRunning = "the app %s was not seen running in this session; if it did run, check its bundle id"
	watchNoState    = "the server gave no state for the app %s, so nothing shows that it stopped"
	watchSystemApp  = "the session's app %q is a system app, which is never watched"
)

// Why a clip may have stayed on the iPad.
const (
	clipNoStopAnswer  = "the iPad did not answer the stop in time"
	clipSessionEnded  = "the session ended while the iPad was recording"
	clipHelperStopped = "WebDriverAgent stopped while the iPad was recording"
	clipTunnelGone    = "the root tunnel to it was gone. Run sudo appium driver run xcuitest tunnel-creation on its Mac before the next run"
	clipEndedByIOS    = "iOS had already ended the recording, probably because the session that started it was over"
	clipUnknown       = "WebDriverAgent no longer knew the recording"
	clipNotFound      = "the recording was not found on it"
	clipNotStopped    = "it did not stop recording in time"
	clipNotFetched    = "Appium could not stop or fetch the recording, and Appium's log says why"
	clipNoStartAnswer = "the iPad did not answer the start of a recording, and may have started one"
	clipRunEnded      = "the run ended while the iPad was recording"
	clipMayShowSecret = "; it may show a secret typed after that"
)

// What a launch says beside its time.
const (
	launchOtherActivity = "the session's appium:appActivity %q is not an activity of %s a launch may start; the app was activated, so the OS reported no launch time"
	launchNoActivity    = "activity %q not started: mobile: startActivity needs a UiAutomator2 session; the app was activated, so the OS reported no launch time"
	launchAppState      = "app state %d"
	launchNotCounted    = "the app's state could not be read after it was sent to the background, so it may still have been in front: this is no warm launch time"
)

// OwnText is one of those sentences with its values filled in. Evidence says
// where it is written: "metric", "device_log", "device_log_recovered",
// "crash_" and the key of a crash's evidence, "record_" and the key of the
// session record, or "launch_" and the key of a launch's evidence. FromDevice
// are the values in it, or the words after it, that come from the driver or
// the device: an export keeps the sentence without them.
type OwnText struct {
	Evidence, Text string
	FromDevice     []string
}

// OwnTexts are all those sentences.
func OwnTexts() []OwnText {
	const app, driver = "com.example.shop", "kilo"
	var out []OwnText
	add := func(evidence string, texts ...string) {
		for _, text := range texts {
			out = append(out, OwnText{Evidence: evidence, Text: text})
		}
	}
	failures := []OwnText{
		{Text: ownNoBatteryLevel},
		{Text: fmt.Sprintf(ownNoMeminfoSection, "4242", "4242", app), FromDevice: []string{"4242"}},
		{Text: fmt.Sprintf(ownNoTotalPSS, "4242", app), FromDevice: []string{"4242"}},
		{Text: fmt.Sprintf(ownNoPerfData, "memoryinfo")},
		{Text: fmt.Sprintf(ownNoPerfColumn, "totalPss")},
		{Text: fmt.Sprintf(ownPerfNoNumber, "totalPss", `12 "`+driver), FromDevice: []string{"12", driver}},
		{Text: ownNoNetworkColumns},
		{Text: fmt.Sprintf(ownNoTopColumns)},
		{Text: fmt.Sprintf(ownTopNoNumber, `12 "`+driver, app), FromDevice: []string{"12", driver}},
		{Text: ownNoTopTotal},
		{Text: ownNoTopTable},
		{Text: fmt.Sprintf(ownNoFrameStats, app)},
		{Text: ownNoBatteryTemperature},
		{Text: fmt.Sprintf(ownNoAnswerInRound, 5000)},
		{Text: shellOffReason},
	}
	for _, failure := range failures {
		out = append(out, OwnText{Evidence: "metric", Text: perfMemorySource.id + ": " + failure.Text, FromDevice: failure.FromDevice},
			OwnText{Evidence: "metric", Text: fmt.Sprintf(ownFailedSamples, maxSourceFailures, failure.Text), FromDevice: failure.FromDevice})
	}
	sources := []string{providerSource(nil).id}
	for _, platform := range []map[string][]*metricSource{androidSources, iosSources} {
		for _, list := range platform {
			for _, source := range list {
				sources = append(sources, source.id)
			}
		}
	}
	for _, source := range sources {
		for _, reason := range []string{ownNoAdbShell, ownNotProbed, ownNoPackage, fmt.Sprintf(ownNoPackageAnswer, 5000), ownNoRow, ownAnsweredNo + protocol.DeviceMetricCPUPct} {
			add("metric", source+": "+reason)
		}
	}
	addDriver := func(evidence string, texts ...string) {
		for _, text := range texts {
			out = append(out, OwnText{Evidence: evidence, Text: text, FromDevice: []string{driver}})
		}
	}
	addDriver("metric", fmt.Sprintf(ownSamplerStopped, driver), fmt.Sprintf(ownFailedSamples, maxSourceFailures, driver))
	add("metric", ownNoSourceOnIOS, fmt.Sprintf(ownDropped, 3, 500, 900, 700))
	for _, platform := range []string{"ios", "android", ""} {
		add("metric", fmt.Sprintf(ownNoSource, protocol.DeviceMetricCPUPct, platformName(platform)))
	}

	addDriver("device_log", ownNoLogTypes+driver, fmt.Sprintf(ownNoLogcat, driver), ownLogUnread+driver, fmt.Sprintf(ownLogFailed, maxCrashLogFailures, driver))
	addDriver("device_log_recovered", fmt.Sprintf(ownLogAgain, "2026-12-25T10:00:09Z", ownLogUnread+driver))
	unread := []string{ownNoIOSLog, ownIOSLogAfterStop, ownNoPlatform}
	add("device_log", unread...)
	add("device_log_recovered", fmt.Sprintf(ownLogAgain, "2026-12-25T10:00:09Z", ownNoPlatform))
	add("crash_note", ownLogUnavailable, ownLogBacklogGone)
	for _, reason := range unread {
		add("crash_note", ownLogUnavailable+" ("+reason+")")
	}
	add("crash_message", ownRunningAgain, ownStartedAgain)
	add("crash_reason", fmt.Sprintf(ownNotIdle, "5"), fmt.Sprintf(ownNotIdle, "7.5"))
	for _, stop := range []string{stopNotAsked, stopNotLogged, stopLogCut, stopLogEmpty, stopLogUnread, stopInUnknownWords, stopByItself, stopTrap, stopAbort, stopSegv,
		fmt.Sprintf(stopSignal, "SIGKILL"), fmt.Sprintf(stopSignal, "9"), stopForMemory, stopOnRequest, stopForceQuit,
		fmt.Sprintf(stopUnknownReason, "fairplay", "7", "0x10"), fmt.Sprintf(stopUnknownReason, "fairplay", "7", "bad-key(0x10)")} {
		add("crash_note", stop, stop+mayHaveLeft)
		add("crash_exception", stop)
	}

	add("record_freeze_check_unavailable", freezeOnDeviceCloud, freezeLimitNotTaken, freezeSettingsUnread, freezeNotOffered, freezeLimitTooLong, freezeScreenshotProbe, freezeNotWritten,
		freezeNoAnswerBefore, freezeAppNotConfirmed, freezeNeverLooked, freezeMayBeHidden, freezeNoAnswer, freezeNotCounted)
	add("record_crash_watch_reason", watchNoAppState, fmt.Sprintf(watchOnlyBehind, app), fmt.Sprintf(watchNotRunning, app), fmt.Sprintf(watchNoState, app), fmt.Sprintf(watchSystemApp, "com.android.settings"))
	add("record_video_unavailable", videoNeedsTunnel, videoNeedsNewerOS, videoNeedsDriver, videoStopsFailed, videoUnavailableStartFailed, videoUnavailableSessionFull, videoUnavailableRunFull, videoUnavailableArchiveFull)
	for _, clip := range []string{clipNoStopAnswer, clipSessionEnded, clipHelperStopped, clipTunnelGone, clipEndedByIOS, clipUnknown, clipNotFound, clipNotStopped, clipNotFetched, clipNoStartAnswer, clipRunEnded} {
		add("record_video_cleanup", videoCleanUpPrefix+clip, videoCleanUpPrefix+clip+clipMayShowSecret)
	}
	add("launch_activity_note", fmt.Sprintf(launchOtherActivity, "other.Main", app), fmt.Sprintf(launchNoActivity, ".Main"))
	add("launch_precondition_unmet", fmt.Sprintf(launchAppState, appStateNotRunning))
	add("launch_not_counted", launchNotCounted)
	return out
}

// BoundOwnText is text as a record holds it: cut off when it is too long.
func BoundOwnText(text string) string { return boundReason(text) }
