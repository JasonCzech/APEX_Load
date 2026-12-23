package appium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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
// the device's udid, its owner's name for it and its network addresses, so
// only these fields are decoded.
type iosDeviceInfo struct {
	IsSimulator  any             `json:"isSimulator"`
	Model        any             `json:"model"`
	ThermalState any             `json:"thermalState"`
	Lockdown     json.RawMessage `json:"lockdownInfo"`
}

// askIOSDevice asks a new iOS session what it runs on. It asks nothing of
// other sessions.
func (a *Appium) askIOSDevice(ctx context.Context, session string) deviceprovider.IOSDevice {
	var device deviceprovider.IOSDevice
	if !a.ownIOS {
		return device
	}
	if info, ok := a.iosDeviceInfo(ctx, session, deviceInfoTimeout); ok {
		if simulator, answered := info.IsSimulator.(bool); answered {
			device.Simulator = &simulator
		}
		device.Model, _ = info.Model.(string)
		device.Thermal = deviceprovider.ThermalState(info.ThermalState)
		// Only a real device has these; its model names the hardware.
		var lockdown struct {
			ProductType    any `json:"ProductType"`
			ProductVersion any `json:"ProductVersion"`
		}
		if json.Unmarshal(info.Lockdown, &lockdown) == nil {
			if model, _ := lockdown.ProductType.(string); model != "" {
				device.Model = model
			}
			device.Version, _ = lockdown.ProductVersion.(string)
		}
	}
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

func (a *Appium) iosDeviceInfo(ctx context.Context, session string, limit time.Duration) (info iosDeviceInfo, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	err := a.driver.execute(ctx, session, "mobile: deviceInfo", nil, &info)
	return info, err == nil
}

// refuseSimulator closes a session on a simulator that the script did not
// name: Appium chose it for want of an iPad, and its times are not an iPad's.
// The next session would be the same, so none is asked for (reopenSession).
func (a *Appium) refuseSimulator(ctx context.Context, session string, capabilities map[string]any, device deviceprovider.IOSDevice) error {
	if !a.ownIOS || a.namedUDID != "" ||
		!(deviceprovider.SessionRecord{}).WithIOSDevice(device, deviceprovider.ReportedUDID(capabilities), deviceprovider.SessionRecord{}).IsSimulator() {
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
	a.refused = fmt.Errorf("Appium opened a simulator that the script does not name, so the session was closed: write the iPad's udid as %s, or the simulator's own udid to test on it", where)
	return a.refused
}

// explainNoSession adds the usual causes to the error of an iOS session that
// did not open in time: the server itself is silent then.
func (a *Appium) explainNoSession(ctx context.Context, requested time.Time, err error) error {
	if !a.ownIOS || !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		return err
	}
	return fmt.Errorf("%w: no session after %s. The usual causes: the iPad is locked or does not trust the Mac, the first build of WebDriverAgent is still running, or xcodebuild -showBuildSettings hangs on the Mac (the Appium log shows which)", err, time.Since(requested).Round(time.Second))
}

// readEndThermal reads the device's thermal state once more as the virtual
// user ends. A lost session, a server that stopped answering and a hard stop
// are not asked.
func (a *Appium) readEndThermal() {
	if !a.ownIOS || a.session == "" || a.lost || a.record.Provider == "" || a.driver.exchanges.snapshot().failed {
		return
	}
	parent := a.runHardStop
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		return
	}
	info, ok := a.iosDeviceInfo(parent, a.session, endThermalTimeout)
	if !ok {
		return
	}
	if state := deviceprovider.ThermalState(info.ThermalState); state != "" && state != a.record.ThermalEnd {
		a.record.ThermalEnd, a.recordPending = state, true
	}
}
