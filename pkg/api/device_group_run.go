package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

// deviceGroupEndRetryDelays are the waits before a generator that did not
// answer is told again to end a device group: a dropped connection fails each
// call at once, and giving up stops the whole run.
var deviceGroupEndRetryDelays = []time.Duration{200 * time.Millisecond, 500 * time.Millisecond, time.Second}

// noDeviceOpenedError is why a run whose groups are all device groups fails
// when none of them opened a device.
const noDeviceOpenedError = "no device session could be opened"

// deviceBaseOffset is where the group's range of the run's shared parameter
// index starts: its generators subtract it to find their entries of the
// device list. It is nil for every group without a list.
func deviceBaseOffset(group TestGroup, allocation engine.ParameterAllocation) *uint32 {
	if !isDeviceGroup(group) {
		return nil
	}
	base := uint32(allocation.Offset)
	return &base
}

// noteRemoteDevicesOpenedLocked keeps the running totals of a batch. A final
// batch may leave them out, so the highest one stays.
func noteRemoteDevicesOpenedLocked(test *ManagedTest, target string, groups []generatorrpc.GroupMetric) {
	for _, group := range groups {
		if group.DevicesOpened == nil {
			continue
		}
		if test.remoteDevicesOpened == nil {
			test.remoteDevicesOpened = make(map[string]int32)
		}
		key := throughputCapKey(target, group.Name)
		test.remoteDevicesOpened[key] = max(test.remoteDevicesOpened[key], *group.DevicesOpened)
	}
}

// remoteDevicesOpenedLocked is how many device sessions each device group
// opened over all its generators. A group with a generator that never said,
// for example after a controller takeover, is left out as unknown.
func remoteDevicesOpenedLocked(test *ManagedTest) map[string]int {
	totals := map[string]int{}
	unknown := map[string]bool{}
	for _, shard := range test.GeneratorShards {
		opened, reported := test.remoteDevicesOpened[throughputCapKey(shard.Target, shard.Group)]
		if !reported {
			unknown[shard.Group] = true
			continue
		}
		totals[shard.Group] += int(opened)
	}
	for group := range unknown {
		delete(totals, group)
	}
	return totals
}

// deviceSessionCounter is a run's *engine.MultiGroupEngine.
type deviceSessionCounter interface {
	GroupDevicesOpened(groupName string) (opened int, reported bool)
}

// localDevicesOpened is remoteDevicesOpenedLocked for a run of this process.
func localDevicesOpened(counter deviceSessionCounter, groups []TestGroup) map[string]int {
	totals := map[string]int{}
	for _, group := range groups {
		if opened, reported := counter.GroupDevicesOpened(group.Name); reported {
			totals[group.Name] = opened
		}
	}
	return totals
}

// configuredDevices is how many devices the group was to open: its list's, or
// for an Appium group without one its VUsers, as compiled or since raised. 0
// for any other group.
func configuredDevices(group TestGroup) int {
	if group.DeviceCount > 0 || !isAppiumProtocol(group.Protocol) {
		return group.DeviceCount
	}
	return max(group.SingleDeviceCount, group.VUsers)
}

// unopenedDeviceGroups names the device groups known to have opened no
// device session: those with a device list and the other Appium groups, which
// open their sessions the same way. A run that has ended no longer holds its
// scripts; its groups still say how many devices they listed.
func unopenedDeviceGroups(groups []TestGroup, opened map[string]int) []string {
	var names []string
	for _, group := range groups {
		if count, known := opened[group.Name]; known && count == 0 && (isDeviceGroup(group) || configuredDevices(group) > 0) {
			names = append(names, group.Name)
		}
	}
	return names
}

// deviceRunWarnings says for how many devices of each group the run has no
// session, and which iterations a fixed count leaves out for that: such a run
// is still complete (engine.MultiGroupEngine leaves them out of the count it
// expects). A group none of whose devices opened is in unopenedDeviceGroups
// already.
func deviceRunWarnings(groups []TestGroup, terminationMode string, opened map[string]int) []string {
	var warnings []string
	for _, group := range groups {
		count, known := opened[group.Name]
		devices := configuredDevices(group)
		missing := devices - count
		if !known || missing <= 0 {
			continue
		}
		iterations := 0
		if terminationMode == dsl.TerminationIterations && group.Iterations != nil {
			iterations = missing * *group.Iterations
		}
		warning := fmt.Sprintf("Group %q: %d of %d devices never opened", group.Name, missing, devices)
		if group.DeviceCount == 0 {
			// Without a list the count is the group's planned peak, so a
			// device here may also never have been tried.
			warning += " (a session failed, or the run stopped or scaled down first)"
		}
		switch {
		case iterations > 0:
			warning += fmt.Sprintf(": %d iteration%s not run", iterations, pluralSuffix(iterations))
		case count == 0:
			continue
		}
		warnings = append(warnings, warning+".")
	}
	return warnings
}

// noteRemoteDeviceSessionErrorsLocked keeps, per group, why the first device
// session a generator reported as failed did not open.
func noteRemoteDeviceSessionErrorsLocked(test *ManagedTest, groups []generatorrpc.GroupMetric) {
	for _, group := range groups {
		if group.DeviceSessionError == "" || test.remoteDeviceErrors[group.Name] != "" {
			continue
		}
		if test.remoteDeviceErrors == nil {
			test.remoteDeviceErrors = make(map[string]string)
		}
		test.remoteDeviceErrors[group.Name] = group.DeviceSessionError
	}
}

// localDeviceErrors is remoteDeviceErrors for a run of this process.
func localDeviceErrors(mge *engine.MultiGroupEngine, groups []TestGroup) map[string]string {
	reasons := map[string]string{}
	for _, group := range groups {
		if err := mge.GroupDeviceSessionError(group.Name); err != nil {
			reasons[group.Name] = err.Error()
		}
	}
	return reasons
}

// withDeviceSessionError adds, to the reason of a run that opened no device,
// why the first Appium group without a device list could not. In any other
// reason it replaces what a session's error says: one that stopped the run,
// as an arrival-rate group's can, is part of it.
func withDeviceSessionError(groups []TestGroup, reason string, reasons map[string]string) string {
	if start := strings.Index(reason, deviceSessionErrorStart); start >= 0 {
		return reason[:start] + plainDeviceSessionReason(reason[start:]) + deviceSessionDetails
	}
	if reason != noDeviceOpenedError {
		return reason
	}
	for _, group := range groups {
		if isDeviceGroup(group) || group.DeviceCount > 0 || reasons[group.Name] == "" {
			continue
		}
		return reason + ": " + plainDeviceSessionReason(reasons[group.Name]) + deviceSessionDetails
	}
	return reason
}

// deviceSessionDetails says where the full text is.
const deviceSessionDetails = ". See the run's Device tab for details."

// deviceGroupsFinalState fails a completed run that consists of device
// groups only and opened no device at all: no engine sees that, because each
// has a part of the run. Beside a load group the run stays completed and its
// archive names the device groups (unopened_device_groups).
func deviceGroupsFinalState(groups []TestGroup, opened map[string]int, status, reason string) (string, string) {
	if status != "COMPLETE" || len(groups) == 0 || len(unopenedDeviceGroups(groups, opened)) != len(groups) {
		return status, reason
	}
	return "FAILED", noDeviceOpenedError
}

// endDeviceGroup takes every device of the group away at once: 0 goes to each
// generator that still runs a part of it. One that has completed its part has
// nothing left to stop. A lost answer is asked again, since 0 is safe to
// repeat, and nothing is ever scaled back up: its phones may be gone.
func (b *distributedExecutionBackend) endDeviceGroup(tr *TestRunner, test *ManagedTest, groupName, singleTarget string, shards []GeneratorShardSummary, clientsByTarget map[string]generatorClient, single generatorClient, ctx context.Context, generation uint64, token []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	targetDone := func(target string) bool {
		tr.mu.RLock()
		defer tr.mu.RUnlock()
		return tr.tests[test.ID] == test && test.executionGeneration == generation && remoteTargetStateDone(test.remoteTargetStates[target])
	}
	targets := shardTargets(shards)
	tr.mu.RLock()
	_, sharded := test.remoteGroupShards[groupName]
	tr.mu.RUnlock()
	if len(targets) == 0 && !sharded && singleTarget != "" && !targetDone(singleTarget) {
		targets = []string{singleTarget}
	}
	clients, err := b.clientsFromSnapshot(clientsByTarget, single, singleTarget)
	if err != nil && len(targets) > 0 {
		return err
	}
	type answer struct {
		target    string
		completed bool
		err       error
	}
	answers := make(chan answer, len(targets))
	for _, target := range targets {
		go func() {
			completed, err := b.sendZeroVUsers(ctx, clients[target], generatorrpc.VUserAdjustment{
				TestID: test.ID, ExecutionGeneration: generation, GroupName: groupName, RunSupervisionToken: token,
			}, func() bool { return targetDone(target) })
			answers <- answer{target: target, completed: completed, err: err}
		}()
	}
	var completed, unresolved []string
	var refused, lost []error
	for range targets {
		result := <-answers
		var uncertain *distributedVUserUncertainError
		switch {
		case errors.As(result.err, &uncertain):
			unresolved = append(unresolved, result.target)
			lost = append(lost, fmt.Errorf("end device group on %s: %w", result.target, result.err))
		case result.err != nil:
			refused = append(refused, fmt.Errorf("end device group on %s: %w", result.target, result.err))
		case result.completed:
			completed = append(completed, result.target)
		}
	}
	if len(unresolved) > 0 {
		return &distributedVUserUncertainError{testID: test.ID, unresolvedTargets: unresolved, err: errors.Join(append(lost, refused...)...)}
	}
	if len(refused) > 0 {
		return errors.Join(refused...)
	}

	tr.mu.Lock()
	if tr.tests[test.ID] != test || test.executionGeneration != generation || test.remoteFinalizing {
		tr.mu.Unlock()
		return fmt.Errorf("distributed scale became stale before commit")
	}
	for _, shard := range test.remoteGroupShards[groupName] {
		if remoteTargetStateDone(test.remoteTargetStates[shard.Target]) {
			completed = append(completed, shard.Target)
		}
	}
	retired := false
	for _, target := range completed {
		retired = retireGroupShardTargetLocked(test, groupName, target) || retired
	}
	remaining := cloneGeneratorShardSummaries(test.remoteGroupShards[groupName])
	for index := range remaining {
		remaining[index].VUsers = 0
	}
	if len(remaining) > 0 {
		test.remoteGroupShards[groupName] = remaining
		test.GeneratorShards = mergeActiveGroupShardsWithCompletedLocked(test, "")
	}
	ended := len(remaining) == 0 && (sharded || len(completed) > 0 || len(targets) == 0)
	applyRetiredShardGroupStateLocked(test, groupName, ended, 0)
	bumpRemoteGroupScaleEpochLocked(test, groupName)
	shardsSnapshot := cloneGroupShardMap(test.remoteGroupShards)
	tr.mu.Unlock()
	if retired {
		tr.scheduleReconcileRetiredShardAccounting(test.ID)
	}
	if _, ownerID, _, claimErr := tr.generatorExecutionClaim(); claimErr == nil && tr.runAdoptionEnabled() {
		tr.armRunContinuity(ctx, test, generation, ownerID, token, shardsSnapshot)
	}
	return nil
}

// sendZeroVUsers scales one generator's part of a group to 0. completed says
// the generator had already finished that part. A generator that never answered
// is a distributedVUserUncertainError; one that refused is its plain error.
func (b *distributedExecutionBackend) sendZeroVUsers(ctx context.Context, client generatorClient, zero generatorrpc.VUserAdjustment, done func() bool) (completed bool, err error) {
	if client == nil {
		return false, errors.New("the generator is not connected")
	}
	for attempt := 0; ; attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, b.timeout)
		adjustment, callErr := client.AdjustVUsers(callCtx, zero)
		cancel()
		switch {
		case callErr == nil && adjustment.Accepted && adjustment.CurrentVUsers == 0:
			return false, nil
		case isDistributedGroupCompletedError(callErr) || done():
			return true, nil
		case callErr == nil:
			err = fmt.Errorf("the generator did not scale the group to 0 (accepted %t, %d VUsers left)", adjustment.Accepted, adjustment.CurrentVUsers)
		case isDistributedScalingRejectedBeforeMutationError(callErr) && !isDistributedAssignmentGoneError(callErr):
			return false, callErr
		default:
			err = callErr
		}
		if attempt == len(deviceGroupEndRetryDelays) {
			return false, &distributedVUserUncertainError{testID: zero.TestID, err: err}
		}
		wait := time.NewTimer(deviceGroupEndRetryDelays[attempt])
		select {
		case <-wait.C:
		case <-ctx.Done():
			wait.Stop()
			return false, &distributedVUserUncertainError{testID: zero.TestID, err: err}
		}
	}
}
