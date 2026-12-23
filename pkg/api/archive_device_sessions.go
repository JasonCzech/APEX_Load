package api

import (
	"encoding/json"
	"maps"
	"math"
	"sort"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// A device observer's first step, and its first after a renewal that
// changed the device, carries its device session record
// (protocol_evidence.device_observer). The run report lists the latest
// record of each group's VUser: which provider ran it and which device.

// maxDeviceSessions bounds the device sessions a run reports.
const maxDeviceSessions = 256

// DeviceSession is one device observer VUser's latest session record
// (deviceprovider.SessionRecord): which provider ran it and which device.
type DeviceSession struct {
	Group           string `json:"group"`
	VUserID         int    `json:"vuser_id"`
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
	// AppPackage is the app the device metrics describe, and AppPackageFrom
	// where it came from ("capabilities" or "current_package").
	AppPackage     string `json:"app_package,omitempty"`
	AppPackageFrom string `json:"app_package_from,omitempty"`
	// MetricSources says, per device metric, which source the sampler kept
	// (and whether the value is the app's or the device's, with any note
	// and app note), or why the metric is unavailable; nil when metrics
	// were off.
	MetricSources map[string]deviceprovider.MetricSource `json:"metric_sources,omitempty"`
}

type deviceSessionKey struct {
	group string
	vuser int
}

type deviceSessionRow struct {
	record deviceprovider.SessionRecord
	at     time.Time
}

type archiveDeviceSessionAccumulator struct {
	rows map[deviceSessionKey]deviceSessionRow
	// omitted counts the VUsers past maxDeviceSessions.
	omitted map[deviceSessionKey]struct{}
	// flushDropped counts the session records flushed at a VUser's end
	// that a window's device summary left out (past
	// protocol.MaxDeviceSummarySessions or shed for size on a generator, or
	// past MaxDeviceSummarySessions when the controller merged the
	// generators' windows of one interval): newer than any step's record,
	// so that VUser's listed session, if any, is older.
	flushDropped int64
}

func newArchiveDeviceSessionAccumulator() *archiveDeviceSessionAccumulator {
	return &archiveDeviceSessionAccumulator{rows: map[deviceSessionKey]deviceSessionRow{}, omitted: map[deviceSessionKey]struct{}{}}
}

// merge keeps the record a transaction carries; a later one for the same
// VUser replaces it.
func (a *archiveDeviceSessionAccumulator) merge(tx TransactionEvent) {
	raw, present := tx.ProtocolEvidence[deviceprovider.EvidenceKey]
	if !present {
		return
	}
	a.keep(tx.Group, tx.VUserID, tx.Timestamp, raw)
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
	if seen && at.Before(existing.at) {
		return
	}
	a.rows[key] = deviceSessionRow{record: record, at: at}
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

// result is the sessions by group, then VUser.
func (a *archiveDeviceSessionAccumulator) result() []DeviceSession {
	if len(a.rows) == 0 {
		return nil
	}
	out := make([]DeviceSession, 0, len(a.rows))
	for key, row := range a.rows {
		record := row.record
		out = append(out, DeviceSession{
			Group: key.group, VUserID: key.vuser,
			Provider: record.Provider, ProviderRef: record.ProviderRef, DashboardURL: record.DashboardURL,
			DeviceLabel: record.DeviceLabel, Platform: record.Platform, PlatformVersion: record.PlatformVersion,
			Model: record.Model, Manufacturer: record.Manufacturer, Screen: record.Screen, DeviceTag: record.DeviceTag,
			AppPackage: record.AppPackage, AppPackageFrom: record.AppPackageFrom,
			MetricSources: maps.Clone(record.MetricSources),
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
