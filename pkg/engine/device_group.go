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
var errDeviceStillOpening = errors.New(DeviceStillOpening)

// errDeviceSharedInitRunning is why a group has no results although its shared
// init had a session: the run's duration was over before that init was done.
var errDeviceSharedInitRunning = errors.New(DeviceSharedInitRunning)

// errDeviceTeardownNotInTime is why a shared teardown did not run: its time
// limit was over before its session was ready.
var errDeviceTeardownNotInTime = errors.New(deviceTeardownNotInTime)

// noDevicePlace is the place in the group (vuserIdentity.local) of an added
// VUser that still waits for one: see awaitDevicePlace.
const noDevicePlace = -1

// deviceSessionCounts is what became of a device group's sessions so far.
type deviceSessionCounts struct {
	opened int
	// failed holds the places in the group (vuserIdentity.local) of the
	// VUsers whose device did not open.
	failed []int
	// firstError is why the first of them did not.
	firstError error
	// reserved holds the latest reservation of each VUser id
	// (vuserIdentity.handle): an ended VUser's id is given out again.
	reserved map[int]*deviceReservation
}

// opensDeviceSessions reports a group whose VUsers open their sessions the
// way this file says. An open workload's workers come with their arrivals.
func opensDeviceSessions(group GroupConfig) bool {
	return group.Script != nil && strings.EqualFold(strings.TrimSpace(group.Script.Protocol), "appium") && !isOpenWorkload(group.Script)
}

// deviceReservation is what a scale-down leaves for one reserved VUser.
type deviceReservation struct {
	// taken: a scale-down took the VUser before its device ran, so its place
	// is gone. Read and written under mge.mu.
	taken bool
	// awaited: a scale-down waits for the VUser to end (RetiredVUsersWait).
	awaited bool
	// cutOffPlace is the place in the group of a VUser that still waited for
	// one when the run's duration ended (placeCutOffDevicesLocked).
	cutOffPlace int
}

// reservedDevice is a VUser of a device group that counts in the run before
// its session is asked for.
type reservedDevice struct {
	identity vuserIdentity
	// ctx ends when the launch closes or the group shrinks below the VUser.
	ctx         context.Context
	cancel      context.CancelFunc
	reservation *deviceReservation
}

func (mge *MultiGroupEngine) resetDeviceSessionsLocked() {
	mge.deviceSessions = make(map[string]*deviceSessionCounts)
	for _, group := range mge.groups {
		if opensDeviceSessions(group) {
			mge.deviceSessions[group.Name] = &deviceSessionCounts{reserved: make(map[int]*deviceReservation)}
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
	return mge.reserveDevicesLocked(group, group.VUsers, wg)
}

// reserveDevicesLocked is reserveDeviceGroup for count VUsers of the group.
// While other VUsers of it are ending, the new ones get no place yet.
func (mge *MultiGroupEngine) reserveDevicesLocked(group GroupConfig, count int, wg *sync.WaitGroup) ([]reservedDevice, error) {
	reserved := make([]reservedDevice, 0, count)
	allocate := mge.allocateVUserIdentityLocked
	if mge.groupRetiringLocked(group.Name) {
		allocate = mge.allocateWaitingIdentityLocked
	}
	for range count {
		identity, err := allocate(group.Name)
		if err != nil {
			return reserved, fmt.Errorf("group %q allocate vuser id: %w", group.Name, err)
		}
		ctx, cancel := context.WithCancel(mge.launchCtx)
		mge.activeReserved++
		wg.Add(1)
		mge.vuserCancels[identity.handle] = cancel
		mge.vuserGroups[identity.handle] = group.Name
		device := reservedDevice{identity: identity, ctx: ctx, cancel: cancel, reservation: &deviceReservation{}}
		if counts := mge.deviceSessions[group.Name]; counts != nil {
			counts.reserved[identity.handle] = device.reservation
		}
		reserved = append(reserved, device)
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

func (mge *MultiGroupEngine) allocateWaitingIdentityLocked(groupName string) (vuserIdentity, error) {
	handle, err := mge.allocateVUserIDLocked()
	if err != nil {
		return vuserIdentity{}, err
	}
	mge.vuserIdentities[handle] = allocatedVUserIdentity{groupName: groupName, local: noDevicePlace}
	return vuserIdentity{handle: handle, local: noDevicePlace}, nil
}

// awaitDevicePlace gives an added VUser its place in the group once every
// VUser that a scale-down took has ended: until then that one owns its place
// (see waitForGroupRetirementsLocked), and it can hold the very device the new
// one is to open. It reports false when the new VUser is taken away too, or
// the launch closes, before that.
func (mge *MultiGroupEngine) awaitDevicePlace(group GroupConfig, device *reservedDevice) bool {
	mge.mu.Lock()
	defer mge.mu.Unlock()
	for device.identity.local == noDevicePlace {
		if device.ctx.Err() != nil {
			return false
		}
		if !mge.groupRetiringLocked(group.Name) {
			local, err := mge.takeGroupPlaceLocked(group.Name, mge.groupVUserIDPools[group.Name], device.identity.handle)
			if err != nil {
				// ScaleVUsers counted the places before it added the VUser.
				slog.Error("no place for an added device", "group", group.Name, "err", err)
				return false
			}
			device.identity.local = local
			return true
		}
		changed := mge.vuserChanged
		mge.mu.Unlock()
		select {
		case <-device.ctx.Done():
		case <-changed:
		}
		mge.mu.Lock()
	}
	return true
}

// placeCutOffDevicesLocked gives each VUser that still waits for its place when
// the run's duration ends the one its row will name. It is chosen before any
// VUser ends with the run, so it is never that of a device that ran to the end.
// The VUser does not hold it: the one it waited for still does.
func (mge *MultiGroupEngine) placeCutOffDevicesLocked() {
	for groupName, counts := range mge.deviceSessions {
		held := make(map[int]bool)
		var waiting []int
		for id, name := range mge.vuserGroups {
			if name != groupName || mge.vuserStopping[id] {
				continue
			}
			if local := mge.vuserIdentities[id].local; local != noDevicePlace {
				held[local] = true
			} else if counts.reserved[id] != nil {
				waiting = append(waiting, id)
			}
		}
		slices.Sort(waiting)
		place := 0
		for _, id := range waiting {
			for held[place] {
				place++
			}
			counts.reserved[id].cutOffPlace = place
			place++
		}
	}
}

// settleCutOffDevice records why an added VUser that never got its place has no
// results, when the end of the run's duration is the reason, as prepareVUser
// does for one whose session was opening.
func (mge *MultiGroupEngine) settleCutOffDevice(group GroupConfig, protoConfig map[string]any, device reservedDevice, askedAt time.Time) {
	if !mge.deviceCutOff(group, device.identity.handle) {
		return
	}
	mge.mu.Lock()
	device.identity.local = device.reservation.cutOffPlace
	mge.mu.Unlock()
	runtimeID := group.VUserIDOffset + device.identity.local
	if group.IterationSink != nil {
		group.IterationSink.OnVUserInitFailed(runtimeID, errDeviceStillOpening)
	}
	mge.recordDeviceSessionInitFailure(group, vuserProtoConfig(protoConfig, runtimeID), runtimeID, askedAt, errDeviceStillOpening)
	mge.deviceSettled(group, device, errDeviceStillOpening)
}

// settleCutOffSharedInit records why a group whose init runs once has no
// results, when the run's duration ended while that init was opening its
// session: its VUsers wait for it and open none, so nothing else would say so.
// err is what the init returned, nil when its session opened too late for a
// step. It reports false, and records nothing, for any other end.
func (mge *MultiGroupEngine) settleCutOffSharedInit(group GroupConfig, config map[string]any, startedAt time.Time, err error) bool {
	if !mge.deviceCutOff(group, lifecycleVUserID) {
		return false
	}
	if err == nil || errors.Is(err, context.Canceled) {
		err = errDeviceStillOpening
	}
	groupLogger(group).Error("failed to init lifecycle protocol", "group", group.Name, "phase", "init", "err", protocolInitLogError(group.Script, group.LogHandler, err))
	mge.recordDeviceSessionInitFailure(group, config, lifecycleVUserID, startedAt, err)
	mge.noteSharedInitError(group, err)
	return true
}

// noteSharedInitCutOff keeps why a group whose init runs once has no results,
// when the run's duration ended during that init's steps. It writes no row:
// the init's session opened, and its steps have theirs.
func (mge *MultiGroupEngine) noteSharedInitCutOff(group GroupConfig) {
	if mge.deviceCutOff(group, lifecycleVUserID) {
		mge.noteSharedInitError(group, errDeviceSharedInitRunning)
	}
}

func (mge *MultiGroupEngine) noteSharedInitError(group GroupConfig, err error) {
	mge.mu.Lock()
	defer mge.mu.Unlock()
	if counts := mge.deviceSessions[group.Name]; counts != nil && counts.firstError == nil {
		counts.firstError = err
	}
}

// claimRetiringDevicesLocked gives the reservations, by VUser id, of the
// group's VUsers that are ending and that no earlier scale-down waits for.
func (mge *MultiGroupEngine) claimRetiringDevicesLocked(groupName string) map[int]*deviceReservation {
	retiring := make(map[int]*deviceReservation)
	for id, reservation := range mge.deviceSessions[groupName].reserved {
		if mge.vuserStopping[id] && mge.vuserGroups[id] == groupName && !reservation.awaited {
			reservation.awaited = true
			retiring[id] = reservation
		}
	}
	return retiring
}

// waitForRetiredDevices waits until every VUser of retiring has ended. An id is
// given out again, so a VUser is still there only with the same reservation.
func (mge *MultiGroupEngine) waitForRetiredDevices(ctx context.Context, groupName string, retiring map[int]*deviceReservation) error {
	if ctx == nil {
		ctx = context.Background()
	}
	mge.mu.Lock()
	defer mge.mu.Unlock()
	for {
		counts := mge.deviceSessions[groupName]
		for id, reservation := range retiring {
			if counts == nil || counts.reserved[id] != reservation || mge.vuserGroups[id] != groupName {
				delete(retiring, id)
			}
		}
		if len(retiring) == 0 {
			return nil
		}
		changed := mge.vuserChanged
		mge.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
		mge.mu.Lock()
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

// addDevicesLocked is ScaleVUsers adding VUsers to a group without a device
// list. The VUsers are admitted here and open their sessions on their own
// goroutines, as at the start of the run: a session can take minutes, and the
// caller holds up every other scale of the run while it waits. One that does
// not open leaves its failed row, and the scale stands.
func (mge *MultiGroupEngine) addDevicesLocked(group GroupConfig, protoConfig map[string]any, count int) error {
	open := &deviceprovider.OpenDevices{}
	open.Hide(mge.otherDeviceUDIDsLocked(group.Name)...)
	protoConfig[deviceprovider.ConfigOpenDevicesKey] = open
	wg := mge.wg
	devices, err := mge.reserveDevicesLocked(group, count, wg)
	if err != nil {
		mge.mu.Unlock()
		for _, device := range devices {
			mge.releaseReservedDevice(device, wg)
		}
		mge.mu.Lock()
		return err
	}
	wg.Add(len(devices))
	askedAt := time.Now()
	for _, device := range devices {
		go func() {
			defer wg.Done()
			if !mge.awaitDevicePlace(group, &device) {
				mge.settleCutOffDevice(group, protoConfig, device, askedAt)
				mge.releaseReservedDevice(device, wg)
				return
			}
			mge.openReservedDevice(group, protoConfig, device, 0, wg)
		}()
	}
	return nil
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
		mge.deviceSettled(group, device, scrubSensitiveError(err, group.RedactionConfig))
	case prepared != nil && mge.activatePreparedVUserWithAdmission(prepared, mge.launchCtx):
		mge.deviceSettled(group, device, nil)
	}
}

// deviceSettled notes that the VUser's device runs (err nil), or
// failed. The last one to settle completes the run's steady population, which the end of
// the initial ramp could not see.
func (mge *MultiGroupEngine) deviceSettled(group GroupConfig, device reservedDevice, err error) {
	mge.mu.Lock()
	defer mge.mu.Unlock()
	if counts := mge.deviceSessions[group.Name]; counts != nil && err != nil {
		if counts.firstError == nil {
			counts.firstError = err
		}
		// Its teardown can take long. A scale-down in that time took this
		// VUser, so its place is gone already: counted here, the next one would
		// take it once more and leave a running device. Its context alone does
		// not tell that once the launch has closed: that ends it too.
		taken := device.reservation != nil && device.reservation.taken
		if !taken && (device.ctx.Err() == nil || mge.launchCtx.Err() != nil) {
			counts.failed = append(counts.failed, device.identity.local)
		}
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
