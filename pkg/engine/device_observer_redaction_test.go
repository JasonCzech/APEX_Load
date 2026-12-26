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
