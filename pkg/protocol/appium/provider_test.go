package appium

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// The first step of a session carries the device session record; later
// steps do not, until a renewal changes the device.
func TestAppiumCarriesTheDeviceSessionRecord(t *testing.T) {
	fake := &fakeAppium{}
	server := httptest.NewServer(fake.handler(t))
	t.Cleanup(server.Close)
	device := &Appium{}
	if err := device.Init(context.Background(), map[string]any{
		"appium_server_url":   server.URL,
		"appium_capabilities": map[string]any{"platformName": "iOS", "platformVersion": "18.2"},
		"appium_provider":     "local",
	}); err != nil {
		t.Fatal(err)
	}
	first := run(t, device, protocol.Action{Name: "Status", Type: "appium_screenshot"})
	record, ok := deviceprovider.RecordFromEvidence(first.ProtocolEvidence[deviceprovider.EvidenceKey])
	if !ok || record.Provider != "local" || record.DeviceLabel != "iPad (10th generation) · iOS 18.2" {
		t.Fatalf("first step evidence = %#v", first.ProtocolEvidence)
	}
	if second := run(t, device, protocol.Action{Name: "Status", Type: "appium_screenshot"}); second.ProtocolEvidence[deviceprovider.EvidenceKey] != nil {
		t.Fatal("the record was sent again unchanged")
	}

	// A renewal on the same device sends nothing new.
	device.markSessionLost(errors.New("gone"))
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if again := run(t, device, protocol.Action{Name: "Status", Type: "appium_screenshot"}); again.ProtocolEvidence[deviceprovider.EvidenceKey] != nil {
		t.Fatal("an unchanged renewal resent the record")
	}
	// One that lands on another OS version sends the new record.
	device.capabilities["platformVersion"] = "18.3"
	device.markSessionLost(errors.New("gone"))
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	changed := run(t, device, protocol.Action{Name: "Status", Type: "appium_screenshot"})
	if record, ok := deviceprovider.RecordFromEvidence(changed.ProtocolEvidence[deviceprovider.EvidenceKey]); !ok || record.PlatformVersion != "18.3" {
		t.Fatalf("changed device evidence = %#v", changed.ProtocolEvidence)
	}
}

func TestAppiumRefusesAnUnknownProvider(t *testing.T) {
	device := &Appium{}
	err := device.Init(context.Background(), map[string]any{
		"appium_server_url":   "http://127.0.0.1:4723",
		"appium_capabilities": map[string]any{"platformName": "iOS"},
		"appium_provider":     "devicefarm-x",
	})
	if err == nil || !strings.Contains(err.Error(), "unknown device provider") {
		t.Fatalf("err = %v", err)
	}
}

// With no provider the session is generic and the record still names the
// device.
func TestAppiumWithoutProviderIsGeneric(t *testing.T) {
	device, err := startAppium(t, &fakeAppium{}, map[string]any{"platformName": "iOS"})
	if err != nil {
		t.Fatal(err)
	}
	if record := device.SessionRecord(); record.Provider != deviceprovider.Generic || record.Model != "iPad (10th generation)" {
		t.Fatalf("record = %#v", record)
	}
}
