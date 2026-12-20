package engine

import (
	"github.com/jasonczech/apexload/pkg/protocol"
)

// noteProtocolTiming applies a step's protocol-reported timing to the spans
// around it. ExcludedTime (a device observer's automation overhead) leaves
// the open transactions and the iteration like a quota wait or think time
// (takeLLMQuotaWait). A device transition is latched on every open
// transaction, so a transaction containing one carries the transition
// dimension.
func (vu *VUser) noteProtocolTiming(result *protocol.Result) {
	if vu == nil || result == nil {
		return
	}
	if result.ExcludedTime > 0 {
		vu.llmQuotaWait += result.ExcludedTime
	}
	if result.DeviceTransition {
		for _, state := range vu.sourceTransactions {
			if state != nil && state.stoppedAt.IsZero() {
				state.deviceTransition = true
			}
		}
	}
}

// withDeviceTransition adds the transition dimension to a row's property
// dimensions. It is set even when property publication is unavailable (a
// secret-bearing run, where dimensions are otherwise nil): the value is a
// fixed engine-owned flag, never data from the target.
func withDeviceTransition(dimensions map[string]string, transition bool) map[string]string {
	if !transition {
		return dimensions
	}
	if dimensions == nil {
		dimensions = make(map[string]string, 1)
	}
	dimensions[protocol.DeviceTransitionDimension] = "true"
	return dimensions
}
