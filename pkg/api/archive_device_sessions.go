package api

import (
	"sort"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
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
}

type deviceSessionKey struct {
	group string
	vuser int
}

type archiveDeviceSessionAccumulator struct {
	rows map[deviceSessionKey]deviceprovider.SessionRecord
	// omitted counts the VUsers past maxDeviceSessions.
	omitted map[deviceSessionKey]struct{}
}

func newArchiveDeviceSessionAccumulator() *archiveDeviceSessionAccumulator {
	return &archiveDeviceSessionAccumulator{rows: map[deviceSessionKey]deviceprovider.SessionRecord{}, omitted: map[deviceSessionKey]struct{}{}}
}

// merge keeps the record a transaction carries; a later one for the same
// VUser replaces it (events arrive in time order).
func (a *archiveDeviceSessionAccumulator) merge(tx TransactionEvent) {
	raw, present := tx.ProtocolEvidence[deviceprovider.EvidenceKey]
	if !present {
		return
	}
	record, ok := deviceprovider.RecordFromEvidence(raw)
	if !ok {
		return
	}
	key := deviceSessionKey{group: tx.Group, vuser: tx.VUserID}
	if _, seen := a.rows[key]; !seen && len(a.rows) >= maxDeviceSessions {
		if len(a.omitted) < 1<<16 {
			a.omitted[key] = struct{}{}
		}
		return
	}
	a.rows[key] = record
}

// omittedCount is how many VUsers' sessions the report leaves out.
func (a *archiveDeviceSessionAccumulator) omittedCount() int {
	return len(a.omitted)
}

// result is the sessions by group, then VUser.
func (a *archiveDeviceSessionAccumulator) result() []DeviceSession {
	if len(a.rows) == 0 {
		return nil
	}
	out := make([]DeviceSession, 0, len(a.rows))
	for key, record := range a.rows {
		out = append(out, DeviceSession{
			Group: key.group, VUserID: key.vuser,
			Provider: record.Provider, ProviderRef: record.ProviderRef, DashboardURL: record.DashboardURL,
			DeviceLabel: record.DeviceLabel, Platform: record.Platform, PlatformVersion: record.PlatformVersion,
			Model: record.Model, Manufacturer: record.Manufacturer, Screen: record.Screen, DeviceTag: record.DeviceTag,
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
