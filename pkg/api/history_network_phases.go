package api

import (
	"encoding/json"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// applyIntervalNetworkPhases restores the fleet network-phase fields of a
// stored interval onto its live point. A nil record (a row written before
// phases were stored, or a sample without phases) leaves them absent. The
// server and no-response split is only meaningful with the phase observation
// counts it was derived from, so a record whose observations are missing or
// unreadable restores the averages alone and keeps the split unknown.
func applyIntervalNetworkPhases(live *LiveMetrics, record *storage.IntervalNetworkPhasesRecord) {
	if live == nil || record == nil {
		return
	}
	live.AvgDNSMs = record.AvgDNSMs
	live.AvgConnectMs = record.AvgConnectMs
	live.AvgTLSMs = record.AvgTLSMs
	live.AvgTTFBMs = record.AvgTTFBMs
	live.AvgWaitMs = record.AvgWaitMs
	// Percentiles stand alone: an unreadable blob leaves them unknown.
	if len(record.PhasePercentiles) > 0 {
		var percentiles engine.PhasePercentileSet
		if err := json.Unmarshal(record.PhasePercentiles, &percentiles); err == nil {
			live.PhasePercentiles = &percentiles
		}
	}
	if len(record.PhaseObserved) == 0 {
		return
	}
	var observed engine.PhaseObservations
	if err := json.Unmarshal(record.PhaseObserved, &observed); err != nil {
		return
	}
	live.PhaseObserved = &observed
	// The counts of rows without a response time are stored with them.
	live.NotTimed, live.NotTimedErrors = observed.NotTimed, observed.NotTimedErrors
	live.PercentileQuality = notTimedQuality(live.PercentileQuality, live.TotalTx+live.TotalErrors, live.NotTimed)
	live.AvgServerMs = cloneFloat64Ptr(record.AvgServerMs)
	live.AvgNoResponseMs = cloneFloat64Ptr(record.AvgNoResponseMs)
}
