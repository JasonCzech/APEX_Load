package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// An Appium group opens one device session per VUser, which takes tens of
// seconds (an iPad's first one minutes) and can fail for one device alone. Its
// VUsers therefore open their sessions side by side, after the start barrier,
// at the group's start offset and outside the initial ramp, and one that does
// not open ends only its own VUser: the load neither waits nor fails, and the
// run is judged on its devices by the controller, never here. A group with a
// device list also has a fixed population.

// errDeviceStillOpening is why a device has no results although no server
// refused it: the run's duration was over before its session was ready.
var errDeviceStillOpening = errors.New("the session was still opening when the run ended")

// deviceSessionCounts is what became of a device group's sessions so far.
type deviceSessionCounts struct {
	opened int
	// failed holds the places in the group (vuserIdentity.local) of the
	// VUsers whose device did not open.
	failed []int
	// firstError is why the first of them did not.
	firstError error
}

// opensDeviceSessions reports a group whose VUsers open their sessions the
// way this file says. An open workload's workers come with their arrivals.
func opensDeviceSessions(group GroupConfig) bool {
	return group.Script != nil && strings.EqualFold(strings.TrimSpace(group.Script.Protocol), "appium") && !isOpenWorkload(group.Script)
}

// reservedDevice is a VUser of a device group that counts in the run before
// its session is asked for.
type reservedDevice struct {
	identity vuserIdentity
	// ctx ends when the launch closes or the group shrinks below the VUser.
	ctx    context.Context
	cancel context.CancelFunc
}

func (mge *MultiGroupEngine) resetDeviceSessionsLocked() {
	mge.deviceSessions = make(map[string]*deviceSessionCounts)
	for _, group := range mge.groups {
		if opensDeviceSessions(group) {
			mge.deviceSessions[group.Name] = &deviceSessionCounts{}
		}
	}
}

// reserveDeviceGroup takes the identities of all the group's VUsers at once.
// A VUser that ends returns its identity to a pool that hands out the lowest
// first, so taking them one by one would give the VUser after a failed
// device that same device again. Counting them now also keeps the run, and
// its scaling, open while the first session is still being asked for. The
// caller owns what it returns, with an error too.
func (mge *MultiGroupEngine) reserveDeviceGroup(group GroupConfig, wg *sync.WaitGroup) ([]reservedDevice, error) {
	mge.mu.Lock()
	defer mge.mu.Unlock()
	reserved := make([]reservedDevice, 0, group.VUsers)
	for range group.VUsers {
		identity, err := mge.allocateVUserIdentityLocked(group.Name)
		if err != nil {
			return reserved, fmt.Errorf("group %q allocate vuser id: %w", group.Name, err)
		}
		ctx, cancel := context.WithCancel(mge.launchCtx)
		mge.activeReserved++
		wg.Add(1)
		mge.vuserCancels[identity.handle] = cancel
		mge.vuserGroups[identity.handle] = group.Name
		reserved = append(reserved, reservedDevice{identity: identity, ctx: ctx, cancel: cancel})
	}
	mge.limitDeviceRendezvousLocked(group.Name)
	mge.signalVUserChangeLocked()
	return reserved, nil
}

// limitDeviceRendezvousLocked keeps the group's own rendezvous points from
// waiting for a device that will never arrive. One that is still opening is
// waited for.
func (mge *MultiGroupEngine) limitDeviceRendezvousLocked(groupName string) {
	for _, group := range mge.groups {
		// Once a failure limited a group without a list, every change of its
		// population must say so again.
		counts := mge.deviceSessions[groupName]
		if group.Name == groupName && (hasDeviceList(group.Script) || counts != nil && counts.firstError != nil) {
			group.rendezvous.SetPopulation(group.VUsers - len(mge.failedDevicesLocked(group)))
		}
	}
}

// deviceCutOff reports that the run's duration ended while the VUser's
// session was opening. A stop, or a shrink that takes the VUser away, is
// asked for and leaves no device to explain.
func (mge *MultiGroupEngine) deviceCutOff(group GroupConfig, handle int) bool {
	if !opensDeviceSessions(group) {
		return false
	}
	mge.mu.Lock()
	defer mge.mu.Unlock()
	return mge.durationDeadlineReached && !mge.hardStopRequested && !mge.gracefulStopRequested && !mge.vuserStopping[handle]
}

// openingDevicesLocked counts the device groups' VUsers that hold a place in
// the run but do not run.
func (mge *MultiGroupEngine) openingDevicesLocked() int {
	opening := 0
	if len(mge.deviceSessions) == 0 {
		return opening
	}
	for id := range mge.vuserCancels {
		if _, running := mge.vuserRunning[id]; !running && mge.deviceSessions[mge.vuserGroups[id]] != nil {
			opening++
		}
	}
	return opening
}

func (mge *MultiGroupEngine) releaseReservedDevice(device reservedDevice, wg *sync.WaitGroup) {
	device.cancel()
	mge.finishReservedVUser(device.identity.handle, wg)
}

// launchDeviceGroup opens the reserved VUsers' sessions, each on its own
// goroutine at its ramp time on the active clock. gate, of a group whose init
// runs at once, holds them until that init is done.
func (mge *MultiGroupEngine) launchDeviceGroup(group GroupConfig, devices []reservedDevice, epoch time.Duration, gate <-chan struct{}, wg *sync.WaitGroup) {
	protoConfig := buildGroupProtoConfig(group, "load")
	protoConfig["group_name"] = group.Name
	applyRuntimeMockNamespace(protoConfig, mge.mockNamespace)
	open := &deviceprovider.OpenDevices{}
	open.Hide(mge.otherDeviceUDIDs(group.Name)...)
	protoConfig[deviceprovider.ConfigOpenDevicesKey] = open
	rampDelay := time.Duration(0)
	if group.RampUp > 0 && len(devices) > 1 {
		rampDelay = group.RampUp / time.Duration(len(devices))
	}
	wg.Add(len(devices))
	for index, device := range devices {
		openAt := epoch + group.StartOffset + time.Duration(index)*rampDelay
		go func() {
			defer wg.Done()
			openAt := openAt
			if gate != nil {
				select {
				case <-device.ctx.Done():
					mge.releaseReservedDevice(device, wg)
					return
				case <-gate:
				}
				openAt = max(openAt, mge.ActiveElapsed()+time.Duration(index)*rampDelay)
			}
			mge.openReservedDevice(group, protoConfig, device, openAt, wg)
		}()
	}
}

// hideListedDevices keeps the udids that the run's other Appium groups name
// out of the errors of one that has no list of its own.
func (mge *MultiGroupEngine) hideListedDevices(protoConfig map[string]any, group GroupConfig) {
	mge.mu.Lock()
	defer mge.mu.Unlock()
	mge.hideListedDevicesLocked(protoConfig, group)
}

func (mge *MultiGroupEngine) hideListedDevicesLocked(protoConfig map[string]any, group GroupConfig) {
	if group.Script == nil || !strings.EqualFold(strings.TrimSpace(group.Script.Protocol), "appium") || hasDeviceList(group.Script) {
		return
	}
	if udids := mge.otherDeviceUDIDsLocked(group.Name); len(udids) > 0 {
		hidden := &deviceprovider.OpenDevices{}
		hidden.Hide(udids...)
		protoConfig[deviceprovider.ConfigOpenDevicesKey] = hidden
	}
}

// otherDeviceUDIDs is the udids the run's other groups name, in a device list
// or in their capabilities: groups can share an Appium server, and one that
// lists its devices in an error names theirs.
func (mge *MultiGroupEngine) otherDeviceUDIDs(groupName string) []string {
	mge.mu.Lock()
	defer mge.mu.Unlock()
	return mge.otherDeviceUDIDsLocked(groupName)
}

func (mge *MultiGroupEngine) otherDeviceUDIDsLocked(groupName string) []string {
	var udids []string
	for _, group := range mge.groups {
		if group.Name == groupName || group.Script == nil || !strings.EqualFold(strings.TrimSpace(group.Script.Protocol), "appium") {
			continue
		}
		config := buildGroupProtoConfig(group, "load")
		capabilities, _ := config["appium_capabilities"].(map[string]any)
		for _, device := range append(deviceprovider.DevicesFromConfig(config), deviceprovider.NamedDevice(capabilities)...) {
			if device.UDID != "" {
				udids = append(udids, device.UDID)
			}
		}
	}
	return udids
}

func (mge *MultiGroupEngine) openReservedDevice(group GroupConfig, protoConfig map[string]any, device reservedDevice, openAt time.Duration, wg *sync.WaitGroup) {
	defer device.cancel()
	if !mge.waitUntilActive(device.ctx, openAt) || mge.WaitIfPaused(device.ctx) != nil || device.ctx.Err() != nil {
		mge.releaseReservedDevice(device, wg)
		return
	}
	prepared, err := mge.prepareVUser(device.identity, group, protoConfig, wg, true)
	switch {
	case err != nil && (mge.launchCtx.Err() == nil || mge.deviceCutOff(group, device.identity.handle)):
		mge.deviceSettled(group, device.identity.local, scrubSensitiveError(err, group.RedactionConfig))
	case prepared != nil && mge.activatePreparedVUserWithAdmission(prepared, mge.launchCtx):
		mge.deviceSettled(group, device.identity.local, nil)
	}
}

// deviceSettled notes that the device at the given place runs (err nil), or
// failed. The last one to settle completes the run's steady population, which the end of
// the initial ramp could not see.
func (mge *MultiGroupEngine) deviceSettled(group GroupConfig, local int, err error) {
	mge.mu.Lock()
	defer mge.mu.Unlock()
	if counts := mge.deviceSessions[group.Name]; counts != nil && err != nil {
		if counts.firstError == nil {
			counts.firstError = err
		}
		counts.failed = append(counts.failed, local)
		mge.limitDeviceRendezvousLocked(group.Name)
	}
	if !mge.browserProofPhaseActive {
		mge.browserSourcePhaseLocked(true)
	}
}

func (mge *MultiGroupEngine) deviceSessionOpened(group GroupConfig) {
	if !opensDeviceSessions(group) {
		return
	}
	mge.mu.Lock()
	defer mge.mu.Unlock()
	if counts := mge.deviceSessions[group.Name]; counts != nil {
		counts.opened++
	}
}

// failedDevicesLocked is the places of the group's VUsers whose device did
// not open, in order, without the places a shrink has taken away since. A
// group without a device list has no fixed places: the count is what matters.
func (mge *MultiGroupEngine) failedDevicesLocked(group GroupConfig) []int {
	counts := mge.deviceSessions[group.Name]
	if counts == nil {
		return nil
	}
	places := slices.Sorted(slices.Values(counts.failed))
	if !hasDeviceList(group.Script) {
		return places[:min(len(places), group.VUsers)]
	}
	var failed []int
	for _, local := range places {
		if local < group.VUsers {
			failed = append(failed, local)
		}
	}
	return failed
}

// GroupDevicesOpened is how many device sessions the group has opened so far
// in the run; reported is false for a group that opens none this way.
func (mge *MultiGroupEngine) GroupDevicesOpened(groupName string) (opened int, reported bool) {
	if mge == nil {
		return 0, false
	}
	mge.mu.Lock()
	defer mge.mu.Unlock()
	for _, group := range mge.groups {
		if group.Name != groupName || !opensDeviceSessions(group) {
			continue
		}
		if counts := mge.deviceSessions[groupName]; counts != nil {
			opened = counts.opened
		}
		return opened, true
	}
	return 0, false
}

// GroupDeviceSessionError is why the group's first device that failed did not
// open; nil when none failed.
func (mge *MultiGroupEngine) GroupDeviceSessionError(groupName string) error {
	if mge == nil {
		return nil
	}
	mge.mu.Lock()
	defer mge.mu.Unlock()
	if counts := mge.deviceSessions[groupName]; counts != nil {
		return counts.firstError
	}
	return nil
}

// noObserverError fails a debug or calibration run (an IterationSink) of
// device groups without a list that opened no session at all: no controller
// judges those, and their sink measured nothing. Other runs never fail here: a
// load generator holds one group of a run whose other groups must go on.
func (mge *MultiGroupEngine) noObserverError() error {
	mge.mu.Lock()
	defer mge.mu.Unlock()
	var first error
	for _, group := range mge.groups {
		counts := mge.deviceSessions[group.Name]
		if group.IterationSink == nil || hasDeviceList(group.Script) || counts == nil || counts.opened > 0 {
			return nil
		}
		if first == nil {
			first = counts.firstError
		}
	}
	return first
}

// deviceIterationWarnings says which iterations a fixed count left out
// because their device never opened (see incompleteIterationsError).
func (mge *MultiGroupEngine) deviceIterationWarnings() []string {
	if mge.terminationMode != dsl.TerminationIterations {
		return nil
	}
	mge.mu.Lock()
	defer mge.mu.Unlock()
	var warnings []string
	for _, group := range mge.groups {
		for _, local := range mge.failedDevicesLocked(group) {
			device := "a device session"
			if hasDeviceList(group.Script) {
				device = fmt.Sprintf("device %d", groupDeviceIndex(group, local)+1)
			}
			warnings = append(warnings, fmt.Sprintf("group %q: %s never opened: %d iterations not run", group.Name, device, group.Script.Config.RunLogic.Iterations))
		}
	}
	return warnings
}

// shrinkDeviceGroupLocked is ScaleVUsers for a group with a device list,
// which never grows: a VUser is one device. A VUser whose place is at or
// above the target ends, whether it runs, opens its session or still waits
// for its ramp time; a place whose device never opened is already empty, so
// it is no error to find fewer VUsers than the target takes away.
func (mge *MultiGroupEngine) shrinkDeviceGroupLocked(group *GroupConfig, target int) error {
	current := group.VUsers
	if target == current {
		return nil
	}
	if target > current {
		return fmt.Errorf("group %q has a device list, one VUser per device: adding VUsers requires a new run", group.Name)
	}
	mge.browserSourcePhaseLocked(false)
	mge.browserProofDynamic = true
	if target == 0 && !mge.scaleGuard {
		// As for any group at zero, the run goes on to its end without it.
		mge.scaleGuard = true
		mge.wg.Add(1)
		go mge.holdScaleGuard(mge.loopCtx, mge.wg)
	}
	group.VUsers = target
	for id, cancel := range mge.vuserCancels {
		if mge.vuserGroups[id] == group.Name && !mge.vuserStopping[id] && mge.vuserIdentities[id].local >= target {
			mge.vuserStopping[id] = true
			cancel()
		}
	}
	mge.limitDeviceRendezvousLocked(group.Name)
	slog.Info("vuser count adjusted", "group", group.Name, "from", current, "to", target)
	return nil
}
