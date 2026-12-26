package engine

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// deviceSessionInitFailureAction names the row an Appium VUser writes when
// its Init, which opens the device session, fails.
const deviceSessionInitFailureAction = "Device session"

// recordDeviceSessionInitFailure writes the one failed row of an Appium
// group's VUser whose Init failed, so the run's results (and its archived
// report's device lanes) show the VUser and why its session did not open.
// The row is counted as any failed step is, once: an Init failure counts
// nowhere else. Its duration is zero, as a session that did not open is no
// latency sample (a device cloud may queue for minutes); the error says
// how long the open took. A group with an IterationSink (debug and
// calibration runs) counts the failure there instead, and the caller skips
// a VUser or launch that was being cancelled. The row of a VUser with a
// device list says which entry it was, as no session record can. A group whose
// init runs once writes it for that init's session, as lifecycleVUserID; its
// shared teardown writes none.
func (mge *MultiGroupEngine) recordDeviceSessionInitFailure(group GroupConfig, config map[string]any, vuserID int, startedAt time.Time, err error) {
	if err == nil || group.IterationSink != nil || group.Script == nil || !strings.EqualFold(strings.TrimSpace(group.Script.Protocol), "appium") {
		return
	}
	message := fmt.Sprintf("%s (after %s)", err.Error(), deviceSessionOpenTook(time.Since(startedAt)))
	result := &protocol.Result{
		ActionName:       deviceSessionInitFailureAction,
		Group:            group.Name,
		Region:           group.Region,
		VUserID:          vuserID,
		Phase:            "init",
		StartTime:        startedAt,
		DependencyType:   "appium",
		DependencyTarget: deviceSessionDependencyTarget(config),
		ErrorMessage:     cloneBoundedResultString(message, maxResultErrorBytes),
	}
	if entry, entryErr := deviceprovider.DeviceEntryFromConfig(config); entryErr == nil && entry.Index > 0 {
		result.ProtocolEvidence = map[string]any{
			deviceprovider.SelectorEvidenceKey: entry.Evidence(protocol.ConfigString(config, "appium_provider")),
		}
	}
	scrubSensitiveResultWithOptions(result, group.RedactionConfig, false)
	if mge.metrics != nil {
		mge.metrics.Record(result)
	}
	if group.ResultSink != nil {
		_ = group.ResultSink.RecordResult(result)
	}
}

// deviceSessionOpenTook words how long a failed session open took: whole
// seconds, or milliseconds under one second.
func deviceSessionOpenTook(took time.Duration) string {
	if took < time.Second {
		return fmt.Sprintf("%d ms", max(took, 0).Milliseconds())
	}
	return fmt.Sprintf("%d s", int64(took.Round(time.Second)/time.Second))
}

// deviceSessionDependencyTarget is the Appium server's host, as the
// adapter's steps name it (the session plan's server URL, no user info);
// empty when the URL cannot be read.
func deviceSessionDependencyTarget(config map[string]any) string {
	provider, err := deviceprovider.Lookup(protocol.ConfigString(config, "appium_provider"))
	if err != nil {
		return ""
	}
	plan, err := provider.Plan(deviceprovider.RequestFromConfig(config))
	if err != nil {
		return ""
	}
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(plan.ServerURL), "/"))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	return parsed.Host
}
