package api

import (
	"sort"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// acceptRemoteDeviceSummaryLocked moves an accepted batch's device summary
// out of the batch about to be stored and, when the batch is a fresh window
// (counted toward the run totals, countDistributedWindowLocked), into the
// generator's pending summary. A device summary covers only the window since
// the generator's previous batch, so it is published once, by the next
// installed point (takePendingRemoteDeviceSummariesLocked), and never
// re-merged from the stored batch. The caller holds tr.mu.
func acceptRemoteDeviceSummaryLocked(test *ManagedTest, target string, batch *generatorrpc.MetricsBatch, fresh bool) {
	device := batch.Device
	batch.Device = nil
	if !fresh || device.Empty() {
		return
	}
	if test.remoteDevicePendingByTarget == nil {
		test.remoteDevicePendingByTarget = make(map[string]*protocol.DeviceSummary)
	}
	pending := test.remoteDevicePendingByTarget[target]
	protocol.MergeDeviceSummaries(&pending, device)
	test.remoteDevicePendingByTarget[target] = pending
}

// takePendingRemoteDeviceSummariesLocked hands the device summaries accepted
// since the last installed point to the point being installed, merged across
// generators by label, and clears them: a held, rejected or retried
// publication leaves them for the next one. Nil when none is pending. The
// caller holds tr.mu.
func takePendingRemoteDeviceSummariesLocked(test *ManagedTest) *protocol.DeviceSummary {
	pending := test.remoteDevicePendingByTarget
	test.remoteDevicePendingByTarget = nil
	if len(pending) == 0 {
		return nil
	}
	targets := make([]string, 0, len(pending))
	for target := range pending {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	var combined *protocol.DeviceSummary
	for _, target := range targets {
		protocol.MergeDeviceSummaries(&combined, pending[target])
	}
	if combined.Empty() {
		return nil
	}
	return combined
}
