package appium

import (
	"errors"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// The check is on but no look was answered with it: each result says the zero
// is not proven yet, until one is.
func TestZeroIsPendingUntilALookIsAnswered(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	first := run(t, device, snap()).ClientMetrics.Device
	if !first.NoHangPending || first.NoHangProved || first.NoHangWatch {
		t.Fatalf("before: %+v", first)
	}
	after := checked(t, device).ClientMetrics
	if after == nil || after.Device == nil || after.Device.NoHangPending || !after.Device.NoHangProved {
		t.Fatalf("after: %+v", after)
	}
}

// What one virtual user learned of its iPad, no error of the group repeats,
// also one from before another's session opened.
func TestDeviceNameAndSerialAreHiddenForTheGroup(t *testing.T) {
	t.Parallel()
	open := &deviceprovider.OpenDevices{}
	fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0)}}}}
	device, err := startAppiumWith(t, fake, withUDID(realUDID), local(map[string]any{deviceprovider.ConfigOpenDevicesKey: open}))
	if err != nil {
		t.Fatal(err)
	}
	other := &webdriver{group: open}
	for _, driver := range []*webdriver{device.driver, other} {
		masked := driver.maskError(errors.New(personalName + " (DMPXK1234567) is not paired")).Error()
		if strings.Contains(masked, "Jason") || strings.Contains(masked, "DMPXK1234567") {
			t.Errorf("%s", masked)
		}
	}
}

func TestWebDriverAgentHostIsHiddenInErrors(t *testing.T) {
	t.Parallel()
	capabilities := withUDID(realUDID)
	capabilities["appium:webDriverAgentUrl"] = "http://Janes-iPad.local:8100"
	fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0)}}}}
	device, err := startAppiumWith(t, fake, capabilities, local(nil))
	if err != nil {
		t.Fatal(err)
	}
	masked := device.driver.maskError(errors.New("WebDriverAgent URL 'http://janes-ipad.local:8100' is invalid")).Error()
	if strings.Contains(strings.ToLower(masked), "janes-ipad") {
		t.Fatal(masked)
	}
}
