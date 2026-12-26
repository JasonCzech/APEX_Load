package engine

import (
	"github.com/jasonczech/apexload/pkg/protocol"
)

// stepDeviceCount is what the attempts of one step counted on the open
// transactions so far: its transition, or its launch's mode.
type stepDeviceCount struct {
	transition bool
	notTimed   bool
	launch     string
}

// noteProtocolTiming applies a step's protocol-reported timing to the spans
// around it. ExcludedTime (a device observer's automation overhead) leaves
// the open transactions and the iteration like a quota wait or think time
// (takeLLMQuotaWait). A device transition is counted on every open
// transaction, so a transaction containing one carries the transition
// dimension, and one containing several says so (DeviceTransitionMultiple).
// A device app launch is counted apart (it is no screen transition), so a
// transaction holding one carries the launch dimension instead.
//
// Excluded time is noted for every attempt (each attempt's overhead is real
// time spent outside the screen). The transition or launch is counted once
// per step: counted holds what earlier attempts of the same step counted,
// so a retried tap does not make its one-screen transaction "multiple". The
// latest attempt (the one whose row is published) decides, replacing what
// an earlier attempt counted: a retried launch counts under its last mode,
// and an attempt that is no transition (an app crash found after its
// command succeeded) takes back an earlier attempt's transition, so the
// transaction and the row agree. counted may be nil (a single attempt).
//
// A step whose screen was already there before its command
// (DeviceStepReadyBeforeTapKey) is no transition: it is counted as not
// timed, and a transaction holding one is judged against no target, since
// its time leaves that screen out. So is a step that cannot say when its
// screen came (DeviceStepReadyCheckUnavailableKey). The iteration's row
// says the same, as its time is short by that screen too.
func (vu *VUser) noteProtocolTiming(result *protocol.Result, counted *stepDeviceCount) {
	if vu == nil || result == nil {
		return
	}
	if result.ExcludedTime > 0 {
		vu.llmQuotaWait += result.ExcludedTime
	}
	if counted == nil {
		counted = &stepDeviceCount{}
	}
	if protocol.DeviceStepMark(result.ProtocolEvidence, protocol.DeviceStepReadyBeforeTapKey) || protocol.DeviceStepMark(result.ProtocolEvidence, protocol.DeviceStepReadyCheckUnavailableKey) {
		result.DeviceNotTimed, result.DeviceTransition = true, false
	}
	if result.DeviceNotTimed {
		// Like the idle wait, a later attempt takes nothing back: the
		// iteration holds every attempt's time.
		vu.iterationNotTimed = true
	}
	if protocol.DeviceStepMark(result.ProtocolEvidence, protocol.DeviceStepIdleWaitIncludedKey) {
		// The spans around the step hold every attempt's time, so a later
		// attempt without the wait takes nothing back.
		result.DeviceIdleWait, vu.iterationIdleWait = true, true
		for _, state := range vu.sourceTransactions {
			if state != nil && state.stoppedAt.IsZero() {
				state.deviceIdleWait = true
			}
		}
	}
	// A launch is counted as a launch, never also as a transition.
	next := stepDeviceCount{launch: result.DeviceLaunch, transition: result.DeviceLaunch == "" && result.DeviceTransition, notTimed: result.DeviceNotTimed}
	if next == *counted {
		return
	}
	for _, state := range vu.sourceTransactions {
		if state == nil || !state.stoppedAt.IsZero() {
			continue
		}
		state.countLaunch(counted.launch, -1)
		state.countLaunch(next.launch, 1)
		if counted.transition {
			state.deviceTransitions = max(0, state.deviceTransitions-1)
		}
		if next.transition {
			state.deviceTransitions++
		}
		if counted.notTimed {
			state.deviceNotTimed = max(0, state.deviceNotTimed-1)
		}
		if next.notTimed {
			state.deviceNotTimed++
		}
	}
	*counted = next
}

// countLaunch adds delta launches of a mode to a transaction's counts.
func (state *sourceTransactionRuntimeState) countLaunch(mode string, delta int) {
	switch mode {
	case protocol.DeviceLaunchCold:
		state.coldLaunches = max(0, state.coldLaunches+delta)
	case protocol.DeviceLaunchWarm:
		state.warmLaunches = max(0, state.warmLaunches+delta)
	}
}

// launchTag is a transaction's launch count and mode: the mode its
// launches share, or DeviceLaunchMultiple when they differ.
func (state *sourceTransactionRuntimeState) launchTag() (int, string) {
	switch {
	case state.coldLaunches > 0 && state.warmLaunches > 0:
		return state.coldLaunches + state.warmLaunches, protocol.DeviceLaunchMultiple
	case state.coldLaunches > 0:
		return state.coldLaunches, protocol.DeviceLaunchCold
	case state.warmLaunches > 0:
		return state.warmLaunches, protocol.DeviceLaunchWarm
	}
	return 0, ""
}

// applyTransactionDeviceSteps sets a transaction row's device transition
// and launch counts from what its open span counted.
func applyTransactionDeviceSteps(source *protocol.Result, state *sourceTransactionRuntimeState) {
	if source == nil || state == nil {
		return
	}
	source.DeviceTransition = state.deviceTransitions > 0
	source.DeviceTransitions = state.deviceTransitions
	source.DeviceLaunches, source.DeviceLaunch = state.launchTag()
	source.DeviceNotTimed = state.deviceNotTimed > 0
	source.DeviceIdleWait = state.deviceIdleWait
}

// markTransactionIdleWait puts DeviceIdleWaitEvidence on a transaction row
// that holds a step whose time may include the driver's idle wait: a fixed
// engine-owned flag, set whatever evidence the run publishes.
func (vu *VUser) markTransactionIdleWait(tx *protocol.Result) {
	if !tx.DeviceIdleWait && !(vu.endingIteration && vu.iterationIdleWait) {
		return
	}
	if tx.ProtocolEvidence == nil {
		tx.ProtocolEvidence = make(map[string]any, 1)
	}
	tx.ProtocolEvidence[protocol.DeviceIdleWaitEvidence] = true
}

// withDeviceTransition adds the engine's device dimensions to a row's
// property dimensions. The transition dimension is single for a step's row
// or a transaction holding one settled step, multiple for a transaction
// holding several (a launch counts as one of them). The launch dimension is
// the launch's mode for a launch step's row or a transaction holding one
// launch and no other settled step, multiple otherwise. A row that holds a
// step that was not timed says so instead (DeviceTransitionNotTimed), and a
// launch beside one is multiple. They are set even
// when property publication is unavailable (a secret-bearing run, where
// dimensions are otherwise nil): the values are fixed engine-owned flags,
// never data from the target.
func withDeviceTransition(dimensions map[string]string, result *protocol.Result) map[string]string {
	if result == nil || (!result.DeviceTransition && !result.DeviceNotTimed && result.DeviceLaunch == "") {
		return dimensions
	}
	if dimensions == nil {
		dimensions = make(map[string]string, 1)
	}
	if result.DeviceTransition || result.DeviceNotTimed {
		value := protocol.DeviceTransitionSingle
		if result.DeviceTransitions > 1 || result.DeviceLaunches > 0 {
			value = protocol.DeviceTransitionMultiple
		}
		if result.DeviceNotTimed {
			value = protocol.DeviceTransitionNotTimed
		}
		dimensions[protocol.DeviceTransitionDimension] = value
	}
	if launch := result.DeviceLaunch; launch != "" {
		if result.DeviceLaunches > 1 || result.DeviceTransition || result.DeviceNotTimed {
			launch = protocol.DeviceLaunchMultiple
		}
		dimensions[protocol.DeviceLaunchDimension] = launch
	}
	return dimensions
}
