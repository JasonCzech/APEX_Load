package engine

import (
	"reflect"
	"testing"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// The device session record reaches the archive: the evidence scrubber
// redacts values under keys that name a session, token or secret, and the
// record's key and fields avoid them. A run on the lab emulator lost the
// record to that rule under its first key, device_session.
func TestDeviceObserverRecordSurvivesEvidenceScrubbing(t *testing.T) {
	record := deviceprovider.DescribeDevice(map[string]any{
		"platformName": "Android", "platformVersion": "16", "deviceModel": "sdk_gphone64_arm64",
		"deviceManufacturer": "Google", "deviceScreenSize": "1080x2400",
	})
	record.Provider = deviceprovider.Local
	record.ProviderRef = "a1b2c3d4"
	record.DashboardURL = "https://portal.example.com/sessions/a1b2c3d4"
	want := record.Evidence()
	result := &protocol.Result{ProtocolEvidence: map[string]any{deviceprovider.EvidenceKey: record.Evidence()}}
	scrubSensitiveResultWithOptions(result, nil, false)
	if got := result.ProtocolEvidence[deviceprovider.EvidenceKey]; !reflect.DeepEqual(got, want) {
		t.Fatalf("scrubbed record = %#v, want %#v", got, want)
	}
}

// So does the entry of a device that never opened, and a record's position
// in the device list.
func TestDeviceListEvidenceSurvivesScrubbing(t *testing.T) {
	entry := deviceprovider.DeviceEntry{DeviceSelector: deviceprovider.DeviceSelector{Name: "Galaxy S24", PlatformVersion: "14"}, Index: 2, Count: 3}
	record := deviceprovider.SessionRecord{Provider: deviceprovider.Kobiton, DeviceIndex: 2, DeviceCount: 3, DeviceEmulator: true}
	result := &protocol.Result{ProtocolEvidence: map[string]any{
		deviceprovider.SelectorEvidenceKey: entry.Evidence(deviceprovider.Kobiton),
		deviceprovider.EvidenceKey:         record.Evidence(),
	}}
	scrubSensitiveResultWithOptions(result, nil, false)
	if got, ok := deviceprovider.DeviceEntryFromEvidence(result.ProtocolEvidence[deviceprovider.SelectorEvidenceKey]); !ok || got != entry {
		t.Fatalf("scrubbed entry = %#v, %v", got, ok)
	}
	if got, ok := deviceprovider.RecordFromEvidence(result.ProtocolEvidence[deviceprovider.EvidenceKey]); !ok || got.DeviceIndex != 2 || got.DeviceCount != 3 || !got.DeviceEmulator {
		t.Fatalf("scrubbed record = %#v, %v", got, ok)
	}
}
