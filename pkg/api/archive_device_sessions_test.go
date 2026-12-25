package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// The report keeps each VUser's latest device session record, ignores
// evidence that is not one, and orders the sessions by group and VUser.
func TestArchiveDeviceSessionsKeepTheLatestRecord(t *testing.T) {
	sessions := newArchiveDeviceSessionAccumulator()
	event := func(group string, vuser int, evidence any) TransactionEvent {
		return TransactionEvent{Group: group, VUserID: vuser, ProtocolEvidence: map[string]any{deviceprovider.EvidenceKey: evidence}}
	}
	sessions.merge(event("ipad", 2, map[string]any{"provider": "local", "model": "iPad", "platform": "iOS", "platform_version": "18.2"}))
	sessions.merge(event("pixel", 1, map[string]any{"provider": "local", "model": "sdk_gphone64_arm64", "platform": "Android", "platform_version": "15"}))
	sessions.merge(event("pixel", 1, map[string]any{"provider": "local", "model": "sdk_gphone64_arm64", "platform": "Android", "platform_version": "16", "manufacturer": "Google", "device_tag": "0a1b2c"}))
	sessions.merge(event("pixel", 3, map[string]any{"provider": "elsewhere"}))
	sessions.merge(event("pixel", 4, "local"))
	sessions.merge(TransactionEvent{Group: "load", VUserID: 9})

	got := sessions.result()
	if len(got) != 2 {
		t.Fatalf("sessions = %#v", got)
	}
	if got[0].Group != "ipad" || got[0].DeviceLabel != "iPad · iOS 18.2" {
		t.Fatalf("first = %#v", got[0])
	}
	if got[1].Group != "pixel" || got[1].PlatformVersion != "16" || got[1].Manufacturer != "Google" || got[1].DeviceTag != "0a1b2c" || got[1].DeviceLabel != "sdk_gphone64_arm64 · Android 16 · 0a1b2c" {
		t.Fatalf("second = %#v", got[1])
	}
	if sessions.omittedCount() != 0 {
		t.Fatalf("omitted = %d", sessions.omittedCount())
	}
	full := newArchiveDeviceSessionAccumulator()
	for vuser := range maxDeviceSessions + 3 {
		full.merge(event("fleet", vuser, map[string]any{"provider": "local", "platform": "Android"}))
	}
	full.merge(event("fleet", maxDeviceSessions+1, map[string]any{"provider": "local", "platform": "Android"}))
	if len(full.result()) != maxDeviceSessions || full.omittedCount() != 3 {
		t.Fatalf("full: %d sessions, %d omitted", len(full.result()), full.omittedCount())
	}
	if newArchiveDeviceSessionAccumulator().result() != nil {
		t.Fatal("a run without device sessions reports an empty list")
	}
}
