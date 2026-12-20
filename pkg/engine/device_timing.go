package engine

import (
	"github.com/jasonczech/apexload/pkg/protocol"
)

// noteProtocolTiming applies a step's protocol-reported timing to the spans
// around it. ExcludedTime (a device observer's automation overhead) leaves
// the open transactions and the iteration like a quota wait or think time
// (takeLLMQuotaWait). A device transition is counted on every open
// transaction, so a transaction containing one carries the transition
// dimension, and one containing several says so (DeviceTransitionMultiple).
//
// Excluded time is noted for every attempt (each attempt's overhead is real
// time spent outside the screen). The transition is counted once per step:
// countTransition is false once an earlier attempt of the same step counted
// it, so a retried tap does not make its one-screen transaction "multiple".
// It reports whether this call counted the step's transition.
func (vu *VUser) noteProtocolTiming(result *protocol.Result, countTransition bool) bool {
	if vu == nil || result == nil {
		return false
	}
	if result.ExcludedTime > 0 {
		vu.llmQuotaWait += result.ExcludedTime
	}
	if !result.DeviceTransition || !countTransition {
		return false
	}
	for _, state := range vu.sourceTransactions {
		if state != nil && state.stoppedAt.IsZero() {
			state.deviceTransitions++
		}
	}
	return true
}

// withDeviceTransition adds the transition dimension to a row's property
// dimensions: single for a step's row or a transaction holding one settled
// step, multiple for a transaction holding several. It is set even when
// property publication is unavailable (a secret-bearing run, where
// dimensions are otherwise nil): the value is a fixed engine-owned flag,
// never data from the target.
func withDeviceTransition(dimensions map[string]string, result *protocol.Result) map[string]string {
	if result == nil || !result.DeviceTransition {
		return dimensions
	}
	if dimensions == nil {
		dimensions = make(map[string]string, 1)
	}
	value := protocol.DeviceTransitionSingle
	if result.DeviceTransitions > 1 {
		value = protocol.DeviceTransitionMultiple
	}
	dimensions[protocol.DeviceTransitionDimension] = value
	return dimensions
}
