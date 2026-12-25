package appium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// The questions about an iOS session's device run while the session opens and
// after the virtual user's last step, outside every measured time. A real
// iPad's answer needs a second connection to it, which can fail or be slow, so
// each is bounded and no answer means unknown.
const (
	deviceInfoTimeout = hubProbeTimeout
	windowTimeout     = 2 * time.Second
	// endThermalTimeout bounds the last question: it holds up the session's
	// end.
	endThermalTimeout = 2 * time.Second
	// refusedDeleteTimeout is how long a refused simulator session is waited
	// for to close; its delete goes on after that.
	refusedDeleteTimeout = 15 * time.Second
)

// iosDeviceInfo is what is read of mobile: deviceInfo. The answer also holds
// the device's udid and its network addresses, so only these fields are
// decoded. The two names are what its owner calls it: they and the serial
// number are only hidden in later errors, and never kept.
type iosDeviceInfo struct {
	IsSimulator  any             `json:"isSimulator"`
	Model        any             `json:"model"`
	ThermalState any             `json:"thermalState"`
	Name         any             `json:"name"`
	Lockdown     json.RawMessage `json:"lockdownInfo"`
}

// iosLockdownInfo is what a real device adds; its model names the hardware.
type iosLockdownInfo struct {
	ProductType    any `json:"ProductType"`
	ProductVersion any `json:"ProductVersion"`
	DeviceName     any `json:"DeviceName"`
	SerialNumber   any `json:"SerialNumber"`
}

// askIOSDevice asks a new iOS session what it runs on. It asks nothing of
// other sessions.
func (a *Appium) askIOSDevice(ctx context.Context, session string) deviceprovider.IOSDevice {
	var device deviceprovider.IOSDevice
	if !a.ownIOS {
		return device
	}
	device, _ = a.iosDeviceInfo(ctx, session, deviceInfoTimeout)
	device.VersionWritten = deviceprovider.CapabilityWritten(a.capabilities, "platformVersion")
	windowCtx, cancel := context.WithTimeout(ctx, windowTimeout)
	defer cancel()
	path := "/session/" + url.PathEscape(session)
	var window struct{ Width, Height float64 }
	if a.driver.call(windowCtx, http.MethodGet, path+"/window/rect", nil, &window) == nil {
		device.Width, device.Height = window.Width, window.Height
	}
	var orientation string
	if a.driver.call(windowCtx, http.MethodGet, path+"/orientation", nil, &orientation) == nil {
		device.Orientation = orientation
	}
	return device
}

func (a *Appium) iosDeviceInfo(ctx context.Context, session string, limit time.Duration) (device deviceprovider.IOSDevice, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var info iosDeviceInfo
	if a.driver.execute(ctx, session, "mobile: deviceInfo", nil, &info) != nil {
		return device, false
	}
	var lockdown iosLockdownInfo
	if json.Unmarshal(info.Lockdown, &lockdown) != nil {
		lockdown = iosLockdownInfo{}
	}
	for _, answer := range []any{info.Name, lockdown.DeviceName} {
		name, _ := answer.(string)
		a.driver.hidden = a.driver.hidden.withName(name)
		a.driver.group.HideNames(name)
	}
	if serial, _ := lockdown.SerialNumber.(string); strings.TrimSpace(serial) != "" {
		a.driver.hidden = a.driver.hidden.with(strings.TrimSpace(serial), hiddenAsWord)
		a.driver.group.HideSerials(serial)
	}
	if simulator, answered := info.IsSimulator.(bool); answered {
		device.Simulator = &simulator
	}
	device.Model, _ = info.Model.(string)
	if model, _ := lockdown.ProductType.(string); model != "" {
		device.Model = model
	}
	device.Version, _ = lockdown.ProductVersion.(string)
	device.Thermal = deviceprovider.ThermalState(info.ThermalState)
	return device, true
}

// sessionUDID is the udid of the session's device: what the server says or,
// when it says none, what the script asked for.
func (a *Appium) sessionUDID(capabilities map[string]any) string {
	if udid := deviceprovider.ReportedUDID(capabilities); udid != "" || len(a.namedUDIDs) == 0 {
		return udid
	}
	return a.namedUDIDs[0]
}

// onNamedDevice reports a session on a device that the script names by udid.
func (a *Appium) onNamedDevice(capabilities map[string]any) bool {
	udid := a.sessionUDID(capabilities)
	return slices.ContainsFunc(a.namedUDIDs, func(named string) bool { return strings.EqualFold(named, udid) })
}

// refuseSimulator closes a session on a simulator that the script did not
// name: Appium chose it for want of an iPad, and its times are not an iPad's.
// The next session would be the same, so none is asked for (reopenSession),
// unless the last one ran on a real device: that one may come back.
func (a *Appium) refuseSimulator(ctx context.Context, session string, capabilities map[string]any, device deviceprovider.IOSDevice) error {
	if !a.ownIOS || a.onNamedDevice(capabilities) ||
		!(deviceprovider.SessionRecord{}).WithIOSDevice(device, a.sessionUDID(capabilities), deviceprovider.SessionRecord{}).IsSimulator() {
		return nil
	}
	driver, background := a.driver.apart(), context.WithoutCancel(ctx)
	a.settleLate(func() { driver.deleteLateSession(background, session) })
	waitCtx, cancel := context.WithTimeout(ctx, refusedDeleteTimeout)
	defer cancel()
	a.awaitLateSessions(waitCtx)
	a.openDevices.Release(a.device.Index)
	where := "appium:udid"
	if a.device.Index > 0 {
		where = fmt.Sprintf("the udid of device %d of the device list", a.device.Index)
	}
	refused := fmt.Errorf("Appium opened a simulator that the script does not name, so the session was closed: write the iPad's udid as %s, or the simulator's own udid to test on it", where)
	if a.record.DeviceKind != deviceprovider.DeviceKindReal {
		a.refused = refused
	}
	return refused
}

// explainNoSession puts what happened and what to do before the driver's
// words, in the error of an iOS session that did not open: one that the
// server did not answer in time, or one whose WebDriverAgent did not launch.
// A server that cannot be reached has another cause. The words must not change
// the error's class (engine.ClassifyError), which reads the whole message.
func (a *Appium) explainNoSession(ctx context.Context, requested time.Time, err error) error {
	if !a.ownIOS || ctx.Err() != nil {
		return err
	}
	var notAwaited sessionNotAwaitedError
	var answer *webdriverError
	switch {
	case errors.As(err, &notAwaited):
		build := ""
		if a.sessionTimeout < maxSessionTimeout {
			build = fmt.Sprintf(" A first WebDriverAgent build takes minutes: raise Session start timeout (session_timeout_ms) to %d.", maxSessionTimeout.Milliseconds())
		}
		return fmt.Errorf("no session after %s. Check the iPad is not locked and trusts the Mac.%s Else see the Appium log (a hanging xcodebuild -showBuildSettings shows there). Appium: %w", time.Since(requested).Round(time.Second), build, err)
	case errors.As(err, &answer) && helperDidNotStart(answer.message):
		return fmt.Errorf("WebDriverAgent (the helper app) did not start. Unlock the iPad, check it trusts the Mac and Developer Mode is on. Else see the Appium log for the xcodebuild or signing error. Appium: %w", err)
	case errors.As(err, &answer) && strings.Contains(answer.message, startsNoSession):
		return fmt.Errorf("WebDriverAgent (the helper app) runs but could not open a session, often because the app under test did not start. Open the app by hand on the iPad, and check its bundle id and that the iPad trusts its certificate. Appium: %w", err)
	}
	return err
}

// maxSessionTimeout is the longest session_timeout_ms a script may set.
const maxSessionTimeout = 10 * time.Minute

// startsNoSession is what the driver says when WebDriverAgent answers but
// refuses the session, which is also when the app does not launch.
const startsNoSession = "Unable to start WebDriverAgent session"

// helperDidNotStart reports a server's answer that says WebDriverAgent itself
// did not run: it did not launch, or the session it was asked for failed for a
// build or a connection to it.
func helperDidNotStart(said string) bool {
	if strings.Contains(said, "Unable to launch WebDriverAgent") {
		return true
	}
	if !strings.Contains(said, startsNoSession) {
		return false
	}
	said = strings.ToLower(said)
	return slices.ContainsFunc([]string{"xcodebuild", "socket hang up", "econnrefused", "econnreset"}, func(cause string) bool { return strings.Contains(said, cause) })
}

// readEndThermal asks the device once more as the virtual user ends, for its
// thermal state and for what it did not say as the session opened. A lost
// session, a server that stopped answering and a hard stop are not asked.
func (a *Appium) readEndThermal() {
	if !a.ownIOS || a.session == "" || a.lost.Load() || a.record.Provider == "" || a.driver.exchanges.snapshot().failed {
		return
	}
	parent := a.runHardStop
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		return
	}
	device, ok := a.iosDeviceInfo(parent, a.session, endThermalTimeout)
	if !ok {
		return
	}
	if record := a.record.WithIOSDeviceAtEnd(device); !record.Equal(a.record) {
		a.record, a.recordPending = record, true
	}
}
