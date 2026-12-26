package api

// Live-metrics construction and emission: build LiveMetrics from engine
// snapshots, derive transaction/dependency/error-pattern + live-evidence views,
// compute live capacity status, cache run-live-state snapshots, and run the
// publish/broadcast pipeline that fans metrics out to subscribers.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// copyErrorClassCounts returns a defensive copy of the error-taxonomy counts, or
// nil when empty so the field is omitted from JSON.
func copyErrorClassCounts(in map[string]int64) map[string]int64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int64, len(in))
	for class, count := range in {
		out[class] = count
	}
	return out
}

// groupActiveVUsers prefers the engine's live per-group active count so
// group-scoped metrics follow the live ramp. ActiveVUsersReported distinguishes
// an authoritative zero from an older snapshot that has no per-group gauge.
func groupActiveVUsers(gm *engine.GroupMetrics, configured int) int {
	if gm != nil && (gm.ActiveVUsersReported || gm.ActiveVUsers > 0) {
		return int(gm.ActiveVUsers)
	}
	return configured
}

// applyLivePhaseSplit sets AvgServerMs and AvgNoResponseMs from the phase
// averages over count samples, or clears them when the observations are
// unknown. It reports the matching download tail (duration - TTFB over the
// samples that got a first byte) for callers that derive AvgWaitMs.
func applyLivePhaseSplit(live *LiveMetrics, count int64) (downloadMs float64, ok bool) {
	if live == nil {
		return 0, false
	}
	live.AvgServerMs, live.AvgNoResponseMs, downloadMs, ok = phaseSplitFields(live.PhaseObserved, count, live.AvgResponseMs, live.AvgDNSMs, live.AvgConnectMs, live.AvgTLSMs, live.AvgTTFBMs)
	return downloadMs, ok
}

// applyTxPhaseSplit is applyLivePhaseSplit for one transaction's metrics.
func applyTxPhaseSplit(metrics *TxMetrics) {
	if metrics == nil {
		return
	}
	metrics.AvgServerMs, metrics.AvgNoResponseMs, _, _ = phaseSplitFields(metrics.PhaseObserved, engine.TimedCount(metrics.Count, metrics.NotTimed), metrics.AvgMs, metrics.AvgDNSMs, metrics.AvgConnectMs, metrics.AvgTLSMs, metrics.AvgTTFBMs)
}

func phaseSplitFields(observed *engine.PhaseObservations, count int64, avgMs, dnsMs, connectMs, tlsMs, ttfbMs float64) (serverMs, noResponseMs *float64, downloadMs float64, ok bool) {
	server, download, noResponse, ok := observed.ResponseSplit(count, avgMs, dnsMs, connectMs, tlsMs, ttfbMs)
	if !ok {
		return nil, nil, 0, false
	}
	return &server, &noResponse, download, true
}

func buildLiveMetricsFromSnapshot(snap engine.MetricsSnapshot, groupVUsers map[string]int) *LiveMetrics {
	live := &LiveMetrics{
		BrowserDocuments:           browserDocumentsForLive(snap.BrowserDocuments, snap.Browser != nil),
		MessagingProgress:          snap.MessagingProgress.Clone(),
		Timestamp:                  snap.Timestamp,
		CompletedIterations:        snap.CompletedIterations,
		ActiveVUsers:               snap.ActiveVUsers,
		TPS:                        snap.TPS,
		TargetTPS:                  snap.TargetTPS,
		ThroughputGapPct:           snap.ThroughputGapPct,
		ThroughputTargetMissed:     snap.ThroughputTargetMissed,
		AvgResponseMs:              float64(snap.AvgDuration.Microseconds()) / 1000.0,
		TotalTx:                    snap.Transactions,
		TotalErrors:                snap.Errors,
		Requests:                   snap.Requests,
		RequestErrors:              snap.RequestErrors,
		RequestRate:                snap.RequestRate,
		P50Ms:                      float64(snap.P50.Microseconds()) / 1000.0,
		P90Ms:                      float64(snap.P90.Microseconds()) / 1000.0,
		P95Ms:                      float64(snap.P95.Microseconds()) / 1000.0,
		P99Ms:                      float64(snap.P99.Microseconds()) / 1000.0,
		NotTimed:                   snap.NotTimed,
		NotTimedErrors:             snap.NotTimedErrors,
		PercentileQuality:          notTimedQuality("", snap.Transactions+snap.Errors, snap.NotTimed),
		AvgDNSMs:                   snap.AvgDNSMs,
		AvgConnectMs:               snap.AvgConnectMs,
		AvgTLSMs:                   snap.AvgTLSMs,
		AvgTTFBMs:                  snap.AvgTTFBMs,
		AvgWaitMs:                  snap.AvgWaitMs,
		PhaseObserved:              snap.PhaseObserved.Clone(),
		PhasePercentiles:           snap.PhaseSketches.Percentiles(),
		ErrorBreakdown:             copyErrorClassCounts(snap.ErrorsByClass),
		Transactions:               make(map[string]*TxMetrics),
		DependencyHealth:           make(map[string]*TxMetrics),
		SOAPOperations:             make(map[string]*TxMetrics),
		GroupMetrics:               make(map[string]*GroupLiveMetrics),
		NetworkProfiles:            make(map[string]*TxMetrics),
		Properties:                 make(map[string]*TxMetrics),
		ByRegion:                   make(map[string]*TxMetrics),
		Resources:                  snap.Resources,
		SLAEligible:                cloneInt64Ptr(snap.SLAEligible),
		SLAMissed:                  cloneInt64Ptr(snap.SLAMissed),
		TransactionResponseTimeSLA: transactionResponseTimeSLAResultsFromEngine(snap.TransactionResponseTimeSLA),
		HTTPVersions:               buildRunArchiveHTTPVersionMix(snap.HTTPVersions, nil),
		SampleWindowSeconds:        snap.Window.Seconds(),
	}
	applyLivePhaseSplit(live, engine.TimedCount(snap.Transactions+snap.Errors, snap.NotTimed))
	live.Device = snap.Device.Clone()
	if snap.Browser != nil {
		live.Browser = &BrowserLiveMetrics{
			Samples:              snap.Browser.Samples,
			DocumentLoads:        snap.Browser.DocumentLoads,
			AvgFCPMs:             snap.Browser.AvgFCPMs,
			AvgLCPMs:             snap.Browser.AvgLCPMs,
			AvgCLSScore:          snap.Browser.AvgCLSScore,
			AvgINPMs:             snap.Browser.AvgINPMs,
			AvgTTFBMs:            snap.Browser.AvgTTFBMs,
			AvgBlockingResources: snap.Browser.AvgBlockingResources,
			AvgLongTaskCount:     snap.Browser.AvgLongTaskCount,
			AvgJSHeapUsedMB:      snap.Browser.AvgJSHeapUsedMB,
			AvgBrowserProcessCPU: snap.Browser.AvgBrowserProcessCPU,
			AvgBrowserProcessMem: snap.Browser.AvgBrowserProcessMem,
		}
	}
	if len(snap.BrowserByDevice) > 0 {
		live.BrowserByDevice = make(map[string]*BrowserDeviceLiveMetrics, len(snap.BrowserByDevice))
		for name, metrics := range snap.BrowserByDevice {
			live.BrowserByDevice[name] = &BrowserDeviceLiveMetrics{
				DeviceProfile:        metrics.DeviceProfile,
				DevicePlatform:       metrics.DevicePlatform,
				DeviceTier:           metrics.DeviceTier,
				BrowserEngine:        metrics.BrowserEngine,
				Samples:              metrics.Samples,
				DocumentLoads:        metrics.DocumentLoads,
				AvgFCPMs:             metrics.AvgFCPMs,
				AvgLCPMs:             metrics.AvgLCPMs,
				AvgCLSScore:          metrics.AvgCLSScore,
				AvgINPMs:             metrics.AvgINPMs,
				AvgTTFBMs:            metrics.AvgTTFBMs,
				AvgBlockingResources: metrics.AvgBlockingResources,
				AvgLongTaskCount:     metrics.AvgLongTaskCount,
				AvgJSHeapUsedMB:      metrics.AvgJSHeapUsedMB,
				AvgBrowserProcessCPU: metrics.AvgBrowserProcessCPU,
				AvgBrowserProcessMem: metrics.AvgBrowserProcessMem,
			}
		}
	}
	if snap.Telemetry != nil {
		var oldestObsStart time.Time
		if snap.Window > 0 && !snap.Timestamp.IsZero() {
			oldestObsStart = snap.Timestamp.Add(-snap.Window).UTC()
		} else if !snap.Timestamp.IsZero() {
			oldestObsStart = snap.Timestamp.UTC()
		}
		live.Telemetry = &TelemetryHealth{
			DroppedResults:              snap.Telemetry.DroppedResults,
			DroppedResultsAvailable:     true,
			SheddedArrivals:             snap.Telemetry.SheddedArrivals,
			CollectedAt:                 snap.Timestamp,
			oldestObservationStartAt:    oldestObsStart,
			newestCollectedControllerAt: snap.Timestamp.UTC(),
			Loss:                        localTelemetryLossTotals(snap.Telemetry.DroppedResults, snap.Telemetry.SheddedArrivals),
		}
	}

	transactionAttempts := live.TotalTx + live.TotalErrors
	if transactionAttempts > 0 {
		live.ErrorPct = float64(live.TotalErrors) / float64(transactionAttempts) * 100
	}

	for name, am := range snap.ByTransaction {
		live.Transactions[name] = buildTxMetricsFromAction(name, am, snap.Window)
	}
	groupTransactions := make(map[string]map[string]*TransactionGroupShare, len(snap.ByGroupTransaction))
	for group, transactions := range snap.ByGroupTransaction {
		shares := make(map[string]*TransactionGroupShare, len(transactions))
		for name, am := range transactions {
			if share := groupTransactionShareFromAction(am, snap.Window); share != nil {
				shares[name] = share
			}
		}
		groupTransactions[group] = shares
	}
	attributeTransactionsToGroups(live.Transactions, groupTransactions)

	for name, am := range snap.ByDependencyTarget {
		live.DependencyHealth[name] = buildTxMetricsFromAction(name, am, snap.Window)
	}
	live.DependencyMap = buildLiveDependencyMap(live.DependencyHealth)

	for name, am := range snap.BySOAPOperation {
		live.SOAPOperations[name] = buildTxMetricsFromAction(name, am, snap.Window)
	}

	for name, am := range snap.ByNetworkProfile {
		live.NetworkProfiles[name] = buildTxMetricsFromAction(name, am, snap.Window)
	}
	for name, am := range snap.ByProperty {
		live.Properties[name] = buildTxMetricsFromAction(name, am, snap.Window)
	}
	for name, am := range snap.ByRegion {
		live.ByRegion[name] = buildTxMetricsFromAction(name, am, snap.Window)
	}

	for name, gm := range snap.ByGroup {
		live.GroupMetrics[name] = &GroupLiveMetrics{
			Name:                   name,
			VUsers:                 groupActiveVUsers(gm, groupVUsers[name]),
			Transactions:           gm.Transactions,
			Errors:                 gm.Errors,
			Requests:               gm.Requests,
			RequestErrors:          gm.RequestErrors,
			RequestRate:            gm.RequestRate,
			TPS:                    gm.TPS,
			TargetTPS:              gm.TargetTPS,
			ThroughputGapPct:       gm.ThroughputGapPct,
			ThroughputTargetMissed: gm.ThroughputTargetMissed,
			AvgResponseMs:          float64(gm.AvgDuration.Microseconds()) / 1000.0,
			P50Ms:                  float64(gm.P50.Microseconds()) / 1000.0,
			P90Ms:                  float64(gm.P90.Microseconds()) / 1000.0,
			P95Ms:                  float64(gm.P95.Microseconds()) / 1000.0,
			P99Ms:                  float64(gm.P99.Microseconds()) / 1000.0,
			NotTimed:               gm.NotTimed,
			NotTimedErrors:         gm.NotTimedErrors,
			PercentileQuality:      notTimedQuality("", gm.Transactions+gm.Errors, gm.NotTimed),
			DurationDigest:         gm.DurationDigest,
			DurationSketch:         gm.DurationSketch,
		}
		if gm.CompletedIterationsReported {
			iterations := gm.CompletedIterations
			live.GroupMetrics[name].CompletedIterations = &iterations
		}
		if gm.ThroughputCapWaitingReported {
			waiting := gm.ThroughputCapWaiting
			live.GroupMetrics[name].CapWaitingVUsers = &waiting
		}
	}

	live.JavaHTTP = nil
	live.Messaging = map[string]*protocol.MessagingSummary{}
	actions := map[string]*TxMetrics{}
	for name, am := range snap.ByAction {
		actions[name] = buildTxMetricsFromAction(name, am, snap.Window)
		if am != nil && am.ServerTelemetry != nil {
			protocol.AddJavaHTTPAction(&live.JavaHTTP, name, am.Count, am.ServerTelemetry.JavaHTTP)
		}
		if am != nil && am.ServerTelemetry != nil && am.ServerTelemetry.Messaging != nil {
			live.Messaging[name] = am.ServerTelemetry.Messaging.Clone()
		}
	}

	live.LLM = buildLiveLLMMetricsFromEngineActions(snap.ByAction, snap.Window)
	live.Messaging = protocol.CloneMessagingSummaries(live.Messaging)
	live.NativeEvidence = nativeIntervalEvidence(live, actions, true, snap.Window.Seconds())
	if snap.ByActionProperty != nil {
		live.NativeEvidence.Version = 2
		joint := map[string]*TxMetrics{}
		for key, metric := range snap.ByActionProperty {
			joint[key] = buildTxMetricsFromAction(key, metric, snap.Window)
		}
		addNativeJointEvidence(live.NativeEvidence, joint)
	}
	if snap.ByDimensions != nil {
		live.NativeEvidence.Version = 3
		dimensions := map[string]*TxMetrics{}
		for key, metric := range snap.ByDimensions {
			dimensions[key] = buildTxMetricsFromAction(key, metric, snap.Window)
		}
		addNativeDimensionEvidence(live.NativeEvidence, dimensions)
	}
	if snap.Joint != nil {
		// A local run's engine counts under the run's own projection.
		published, tuples, other, omitted, incomplete := jointEvidenceFromEngine(snap.Joint, snap.Window)
		setNativeJointEvidence(live.NativeEvidence, nil, published, tuples, other, omitted, incomplete || telemetryWindowLost(live.Telemetry))
	}
	return live
}

func transactionResponseTimeSLAResultsFromEngine(values []engine.TransactionResponseTimeSLACompliance) []TransactionResponseTimeSLAResult {
	if len(values) == 0 {
		return nil
	}
	results := make([]TransactionResponseTimeSLAResult, 0, len(values))
	for _, value := range values {
		acc := &transactionResponseTimeSLAAccumulator{
			total: value.TotalCount, eligible: value.EligibleSuccessCount,
			excluded: value.ExcludedErrorCount, missed: value.MissedCount,
		}
		configuredExplicit := value.Transaction != "" && value.TotalCount == 0
		var accArg *transactionResponseTimeSLAAccumulator
		if value.TotalCount > 0 {
			accArg = acc
		}
		results = append(results, buildTransactionResponseTimeSLAResultWithPolicy(
			value.Group,
			value.Transaction,
			value.ThresholdMs,
			value.RequiredMetPct,
			"",
			"",
			accArg,
			configuredExplicit,
		))
	}
	return results
}

func enrichTransactionResponseTimeSLASources(rows []TransactionResponseTimeSLAResult, test *ManagedTest) {
	if len(rows) == 0 || test == nil {
		return
	}
	for i := range rows {
		policy, ok := transactionSLAPolicyForTestGroup(test, rows[i].Group)
		if !ok {
			continue
		}
		if rows[i].Transaction == "" {
			rows[i].ThresholdSource = policy.DefaultThresholdSource
			rows[i].RequiredMetPctSource = policy.DefaultRequiredMetPctSource
			continue
		}
		if _, _, thrSrc, pctSrc, active := policy.Lookup(rows[i].Transaction); active {
			rows[i].ThresholdSource = thrSrc
			rows[i].RequiredMetPctSource = pctSrc
		}
	}
}

func buildLiveDependencyMap(dependencies map[string]*TxMetrics) *LiveDependencyMap {
	if len(dependencies) == 0 {
		return nil
	}
	targets := make([]string, 0, len(dependencies))
	for target, tx := range dependencies {
		if tx == nil {
			continue
		}
		targets = append(targets, target)
	}
	if len(targets) == 0 {
		return nil
	}
	sort.Strings(targets)
	nodes := []LiveDependencyNode{{
		ID:     "apexload",
		Label:  "APEX Load VUsers",
		Kind:   "source",
		Status: "healthy",
	}}
	edges := make([]LiveDependencyEdge, 0, len(targets))
	for _, target := range targets {
		tx := dependencies[target]
		nodeID := "dependency:" + target
		status := dependencyHealthStatus(tx)
		errorPct := txErrorPct(tx)
		nodes = append(nodes, LiveDependencyNode{
			ID:             nodeID,
			Label:          target,
			Kind:           "dependency",
			DependencyType: firstNonEmpty(tx.DependencyType, "unknown"),
			Status:         status,
			Transactions:   tx.Count,
			Errors:         tx.Errors,
			ErrorPct:       errorPct,
			P95Ms:          tx.P95Ms,
		})
		edges = append(edges, LiveDependencyEdge{
			Source:         "apexload",
			Target:         nodeID,
			DependencyType: firstNonEmpty(tx.DependencyType, "unknown"),
			Transactions:   tx.Count,
			Errors:         tx.Errors,
			ErrorPct:       errorPct,
			P95Ms:          tx.P95Ms,
		})
	}
	return &LiveDependencyMap{Nodes: nodes, Edges: edges}
}

func dependencyHealthStatus(tx *TxMetrics) string {
	if tx == nil {
		return "unknown"
	}
	if tx.Errors > 0 {
		return "danger"
	}
	if tx.P95Ms >= slowTransactionDiagnosticThresholdMs {
		return "warning"
	}
	return "healthy"
}

func txErrorPct(tx *TxMetrics) float64 {
	if tx == nil || tx.Count <= 0 {
		return 0
	}
	return float64(tx.Errors) / float64(tx.Count) * 100
}

func buildTxMetricsFromAction(name string, am *engine.ActionMetrics, window time.Duration) *TxMetrics {
	if am == nil {
		return nil
	}
	successes := am.Count - am.Errors
	if successes < 0 {
		successes = 0
	}
	tps := 0.0
	if window > 0 {
		tps = float64(successes) / window.Seconds()
	}
	metrics := &TxMetrics{
		DurationDigest:   engine.CloneTDigestSnapshot(am.DurationDigest),
		DurationSketch:   engine.CloneDurationSketchSnapshot(am.DurationSketch),
		Name:             name,
		TPS:              tps,
		DependencyType:   am.DependencyType,
		DependencyTarget: am.DependencyTarget,
		LastErrorMessage: am.LastErrorMessage,
		LastStatusCode:   am.LastStatusCode,
		LastErrorAt:      am.LastErrorAt,
		ServerTelemetry:  cloneEngineServerTelemetrySummary(am.ServerTelemetry),
		AvgDNSMs:         am.AvgDNSMs,
		AvgConnectMs:     am.AvgConnectMs,
		AvgTLSMs:         am.AvgTLSMs,
		AvgTTFBMs:        am.AvgTTFBMs,
		PhaseObserved:    am.PhaseObserved.Clone(),
		PhasePercentiles: am.PhaseSketches.Percentiles(),
		CorrelationIDs:   append([]string(nil), am.CorrelationIDs...),
		CorrelationCount: am.CorrelationCount,
		Exemplars:        append([]engine.TraceExemplar(nil), am.Exemplars...),
		Count:            am.Count,
		Errors:           am.Errors,
		SLAEligible:      cloneInt64Ptr(am.SLAEligible),
		SLAMissed:        cloneInt64Ptr(am.SLAMissed),
		BytesSent:        am.BytesSent,
		BytesReceived:    am.BytesRecv,
		ByteEvidence:     am.ByteEvidence,
		ByteSamples:      am.ByteSamples,
		AvgMs:            float64(am.AvgDuration.Microseconds()) / 1000.0,
		P50Ms:            float64(am.P50.Microseconds()) / 1000.0,
		P90Ms:            float64(am.P90.Microseconds()) / 1000.0,
		P95Ms:            float64(am.P95.Microseconds()) / 1000.0,
		P99Ms:            float64(am.P99.Microseconds()) / 1000.0,

		NotTimed:          am.NotTimed,
		NotTimedErrors:    am.NotTimedErrors,
		PercentileQuality: notTimedQuality("", am.Count, am.NotTimed),

		LastErrorDependencyType: am.LastErrorDependencyType,
	}
	applyTxPhaseSplit(metrics)
	return metrics
}

func buildLiveMetricsForBroadcast(snap engine.MetricsSnapshot, groupVUsers map[string]int, now time.Time) *LiveMetrics {
	live := buildLiveMetricsFromSnapshot(snap, groupVUsers)
	live.Timestamp = now
	if live.Telemetry == nil {
		live.Telemetry = &TelemetryHealth{}
	}
	if live.Telemetry.CollectedAt.IsZero() {
		live.Telemetry.CollectedAt = snap.Timestamp
	}
	live.Telemetry.PublishedAt = now
	if !live.Telemetry.CollectedAt.IsZero() {
		live.Telemetry.SampleAgeMs = float64(now.Sub(live.Telemetry.CollectedAt).Microseconds()) / 1000.0
	}
	return live
}

func buildLiveCapacityStatus(current *ManagedTest, live *LiveMetrics, tests []*ManagedTest) *LiveCapacityStatus {
	if current == nil || current.CapacityAdvisory == nil {
		return nil
	}
	status := &LiveCapacityStatus{
		AllocatedVUsers:       int(liveActiveVUsers(live, current)),
		AvailableGenerators:   current.CapacityAdvisory.AvailableGenerators,
		RecommendedGenerators: current.CapacityAdvisory.RecommendedGenerators,
		Saturated:             current.CapacityAdvisory.RequiresOverride || current.CapacityAdvisory.ShortfallGenerators > 0 || current.CapacityAdvisory.RecommendedGenerators >= current.CapacityAdvisory.AvailableGenerators,
		ByProtocol:            make(map[string]*LiveCapacityBreakdown),
		ByRegion:              make(map[string]*LiveCapacityBreakdown),
	}
	currentProject := normalizeProjectID(current.ProjectID)
	for _, test := range tests {
		if test == nil || normalizeProjectID(test.ProjectID) != currentProject {
			continue
		}
		switch test.Status {
		case "INITIALIZING", "RUNNING", "PAUSED":
			addCapacityDemand(status, test, "allocated")
		case "QUEUED", "PENDING", "RESERVED":
			status.QueuedVUsers += test.TotalVUsers
			addCapacityDemand(status, test, "queued")
		}
		if test.CapacityAdvisory != nil && test.CapacityAdvisory.RequiresOverride {
			status.RejectedVUsers += test.TotalVUsers
			addCapacityDemand(status, test, "rejected")
		}
	}
	if len(status.ByProtocol) == 0 {
		status.ByProtocol = nil
	}
	if len(status.ByRegion) == 0 {
		status.ByRegion = nil
	}
	return status
}

func liveActiveVUsers(live *LiveMetrics, test *ManagedTest) int64 {
	if live != nil && live.ActiveVUsers > 0 {
		return live.ActiveVUsers
	}
	if test != nil && (test.Status == "INITIALIZING" || test.Status == "RUNNING" || test.Status == "PAUSED") {
		return int64(test.TotalVUsers)
	}
	return 0
}

func addCapacityDemand(status *LiveCapacityStatus, test *ManagedTest, bucket string) {
	for protocol, vusers := range capacityDemandByProtocol(test.Groups) {
		addCapacityBreakdown(status.ByProtocol, protocol, bucket, vusers)
	}
	for region, vusers := range capacityDemandByRegion(test) {
		addCapacityBreakdown(status.ByRegion, region, bucket, vusers)
	}
}

func addCapacityBreakdown(target map[string]*LiveCapacityBreakdown, key string, bucket string, vusers int) {
	if vusers <= 0 {
		return
	}
	key = strings.TrimSpace(key)
	if key == "" {
		key = "unknown"
	}
	breakdown := target[key]
	if breakdown == nil {
		breakdown = &LiveCapacityBreakdown{}
		target[key] = breakdown
	}
	switch bucket {
	case "allocated":
		breakdown.AllocatedVUsers += vusers
	case "queued":
		breakdown.QueuedVUsers += vusers
	case "rejected":
		breakdown.RejectedVUsers += vusers
	}
}

func capacityDemandByProtocol(groups []TestGroup) map[string]int {
	out := make(map[string]int)
	for _, group := range groups {
		protocol := strings.TrimSpace(group.Protocol)
		if protocol == "" {
			protocol = "unknown"
		}
		out[protocol] += group.VUsers
	}
	return out
}

func capacityDemandByRegion(test *ManagedTest) map[string]int {
	out := make(map[string]int)
	if test == nil || test.TotalVUsers <= 0 {
		return out
	}
	assignment := test.Assignment
	if assignment == nil || assignment.Mode == "" || assignment.Mode == generatorAssignmentModeAuto {
		out["auto"] = test.TotalVUsers
		return out
	}
	if assignment.Mode == generatorAssignmentModeSpecificHosts {
		if len(assignment.SelectedTargets) == 0 {
			out["selected_hosts"] = test.TotalVUsers
			return out
		}
		for _, target := range assignment.SelectedTargets {
			out[firstNonEmpty(strings.TrimSpace(target), "selected_hosts")] += test.TotalVUsers / len(assignment.SelectedTargets)
		}
		remainder := test.TotalVUsers % len(assignment.SelectedTargets)
		if remainder > 0 {
			out[firstNonEmpty(strings.TrimSpace(assignment.SelectedTargets[0]), "selected_hosts")] += remainder
		}
		return out
	}
	if (assignment.Mode == generatorAssignmentModeRegionWeighted || assignment.Mode == generatorAssignmentModeLoadZoneWeighted) && len(effectiveRegionWeights(assignment)) > 0 {
		weights := effectiveRegionWeights(assignment)
		totalWeight := 0
		regions := make([]string, 0, len(weights))
		for region, weight := range weights {
			if weight <= 0 {
				continue
			}
			regions = append(regions, region)
			totalWeight += weight
		}
		sort.Strings(regions)
		allocated := 0
		for index, region := range regions {
			vusers := 0
			if index == len(regions)-1 {
				vusers = test.TotalVUsers - allocated
			} else {
				vusers = test.TotalVUsers * weights[region] / totalWeight
				allocated += vusers
			}
			out[firstNonEmpty(strings.TrimSpace(region), "unassigned")] += vusers
		}
		if len(out) > 0 {
			return out
		}
	}
	out["unassigned"] = test.TotalVUsers
	return out
}

// publishLiveMetrics installs and broadcasts one live snapshot. Optional
// install guards run while tr.mu is held immediately before any ManagedTest
// mutation; returning false rejects the snapshot atomically.
func (tr *TestRunner) publishLiveMetrics(test *ManagedTest, live *LiveMetrics, artifacts *runArtifacts, installGuards ...func() bool) bool {
	enrichTransactionResponseTimeSLASources(live.TransactionResponseTimeSLA, test)
	// The point is one interval, identified by its time in the runner's
	// history, the stored history and the archive. PostgreSQL keeps
	// microseconds, so every copy takes that precision; early-stop windows
	// measure elapsed time from it on the monotonic clock.
	live.Timestamp = atMicrosecond(live.Timestamp)
	now := time.Now()
	hubStats := HubStats{}
	if tr.hub != nil {
		hubStats = tr.hub.StatsForTest(test.ID, normalizeProjectID(test.ProjectID))
	}
	if live.Telemetry == nil {
		live.Telemetry = &TelemetryHealth{}
	}
	if live.Telemetry.ControllerReceivedAt.IsZero() {
		live.Telemetry.ControllerReceivedAt = now
	}
	if live.Telemetry.CollectedAt.IsZero() {
		live.Telemetry.CollectedAt, live.Telemetry.collectedAtAssumed = live.Timestamp, true
	}
	live.Telemetry.PublishedAt = now
	if !live.Telemetry.ControllerReceivedAt.IsZero() {
		fanout := now.Sub(live.Telemetry.ControllerReceivedAt)
		if !live.Telemetry.qualifiedAt.IsZero() {
			// From aggregation on, the lag is measured on the monotonic
			// clock, so a wall-clock step while the publication waited
			// cannot inflate it.
			fanout = live.Telemetry.qualifiedAt.Sub(live.Telemetry.ControllerReceivedAt) + (now.Sub(clockProcessStart) - live.Telemetry.qualifiedMonotonic)
		}
		live.Telemetry.ControllerFanoutLagMs = float64(fanout.Microseconds()) / 1000.0
	}
	if wallClockSteppedSince(live.Telemetry.qualifiedAt, live.Telemetry.qualifiedMonotonic, now) {
		// The controller's clock stepped after the collection time was
		// qualified (a publication that waited): its age now includes the
		// step.
		live.Telemetry.collectedAtQuality = &generatorrpc.ClockQuality{Reason: clockReasonStep}
		live.Telemetry.collectedAtOffsetMs, live.Telemetry.collectedAtBoundUnixMs = 0, 0
		live.Telemetry.oldestObservationStartAt = time.Time{}
		live.Telemetry.newestCollectedControllerAt = time.Time{}
	}
	if !live.Telemetry.CollectedAt.IsZero() {
		live.Telemetry.SampleAgeMs = float64(now.Sub(live.Telemetry.CollectedAt).Microseconds()) / 1000.0
		// A generator's sample was collected on its own clock.
		boundAgeMs := 0.0
		if live.Telemetry.collectedAtBoundUnixMs > 0 {
			boundAgeMs = float64(now.UnixMilli()) - live.Telemetry.collectedAtBoundUnixMs
		}
		live.Telemetry.SampleAgeMs, live.Telemetry.SampleAgeQuality = sampleAgeQualified(live.Telemetry.SampleAgeMs, live.Telemetry.collectedAtOffsetMs, live.Telemetry.collectedAtQuality, boundAgeMs)
		if !live.Telemetry.collectedAtAssumed && live.Telemetry.oldestObservationStartAt.IsZero() {
			windowDur := time.Duration(0)
			if live.SampleWindowSeconds > 0 {
				windowDur = time.Duration(live.SampleWindowSeconds * float64(time.Second))
			}
			if live.Telemetry.collectedAtQuality == nil {
				live.Telemetry.oldestObservationStartAt = live.Telemetry.CollectedAt.Add(-windowDur).UTC()
				if live.Telemetry.newestCollectedControllerAt.IsZero() {
					if !live.Telemetry.newestCollectedAt.IsZero() {
						live.Telemetry.newestCollectedControllerAt = live.Telemetry.newestCollectedAt.UTC()
					} else {
						live.Telemetry.newestCollectedControllerAt = live.Telemetry.CollectedAt.UTC()
					}
				}
			} else if live.Telemetry.collectedAtQuality.Qualified {
				startGenMs := float64(live.Telemetry.CollectedAt.Add(-windowDur).UnixMilli())
				live.Telemetry.oldestObservationStartAt = unixMillisFloatToTime(startGenMs - live.Telemetry.collectedAtOffsetMs - live.Telemetry.collectedAtQuality.UncertaintyMs)
				if live.Telemetry.newestCollectedControllerAt.IsZero() {
					newestRaw := live.Telemetry.newestCollectedAt
					if newestRaw.IsZero() {
						newestRaw = live.Telemetry.CollectedAt
					}
					live.Telemetry.newestCollectedControllerAt = unixMillisFloatToTime(float64(newestRaw.UnixMilli()) - live.Telemetry.collectedAtOffsetMs)
				}
			}
		} else if live.Telemetry.collectedAtQuality != nil && !live.Telemetry.collectedAtQuality.Qualified {
			live.Telemetry.oldestObservationStartAt = time.Time{}
			live.Telemetry.newestCollectedControllerAt = time.Time{}
		}
	}
	live.Telemetry.WebsocketClients = hubStats.ConnectedClients
	live.Telemetry.WebsocketDroppedMessages = hubStats.DroppedClientMessages
	live.Telemetry.WebsocketDroppedEvents = hubStats.DroppedBroadcasts
	artifacts.enrichLiveMetrics(test, live)
	tr.retryTelemetryPolicySegments(test, now)
	policyEvidence, policyThresholds, policyInterval := tr.runTelemetryIntervalPolicy(test, now, telemetryMeasurementOf(live))
	live.TelemetryPolicy = policyEvidence
	// No segment classifies an interval a change fell inside (its
	// measurements were taken partly under each policy, and none is
	// proportionally invented) or one whose segments could not be read: its
	// budgets are unscored, and only what no policy decides is judged.
	policyUnscored := ""
	if policyInterval.unavailable {
		policyUnscored = telemetryPolicySegmentsUnavailableUnscored
	} else if policyInterval.spanning {
		policyUnscored = telemetryPolicyBoundaryUnscored
	}
	diagnostic, diagnosticSignature := buildTelemetryDiagnostic(test, live, policyThresholds, policyUnscored)
	// Marshal the heavy pre-lock payload once before acquiring tr.mu so
	// appendManagedTestHistoryPreweighted does not JSON-encode large history
	// snapshots while blocking every other run's tick and API reader.
	baseHistoryWeight := managedTestHistoryPointWeight(live, maxManagedTestHistoryBytes)
	publishDiagnostic := false
	var telemetryRunHealth *TelemetryRunHealth
	var previousTelemetryRunHealth *TelemetryRunHealth
	// A distributed point takes its device windows in the install guard,
	// after the weight above was measured.
	deviceBeforeGuards := live.Device

	tr.mu.Lock()
	for _, guard := range installGuards {
		if guard != nil && !guard() {
			tr.mu.Unlock()
			return false
		}
	}
	sampleTelemetryStagesLocked(test, live)
	assignTelemetryPublicationLocked(test, live)
	live.ActiveRuntimeSeconds = activeRuntimeSecondsLocked(test, now)
	live.LoadLevels = activeLoadLevelsLocked(test)
	test.runTotals.apply(live, test.History)
	updateTestLLMRollingWindowLocked(test, live)
	if live.HTTPVersions != nil {
		// The builders have no run; evaluate the finding against its
		// declared expectation.
		live.HTTPVersions = buildRunArchiveHTTPVersionMix(&live.HTTPVersions.HTTPVersionMix, declaredProtocolMixExpectation(test))
	}
	var capacityScopeTests []*ManagedTest
	if test.CapacityAdvisory != nil {
		testProjectID := normalizeProjectID(test.ProjectID)
		capacityScopeTests = make([]*ManagedTest, 0, 8)
		for _, candidate := range tr.tests {
			if candidate == nil || normalizeProjectID(candidate.ProjectID) != testProjectID {
				continue
			}
			if candidate == test || !isTerminalTestStatus(candidate.Status) {
				capacityScopeTests = append(capacityScopeTests, candidate)
			}
		}
	}
	previousTelemetryRunHealth = cloneTelemetryRunHealth(test.TelemetryHealth)
	if policyInterval.boundary {
		// A sustained breach is a breach under one policy: a new segment
		// starts its own. A change merely pending (its write may fail) keeps
		// the current spell.
		test.telemetryDiagnostic.BreachStartedAt = nil
	}
	telemetryRunHealth = updateTelemetryRunHealth(&test.telemetryDiagnostic, diagnostic, diagnosticSignature, now)
	if telemetryRunHealth != nil && policyInterval.ok && !policyInterval.spanning {
		telemetryRunHealth.PolicySegment = policyInterval.segment.Sequence
		if test.telemetryDiagnostic.Health != nil {
			test.telemetryDiagnostic.Health.PolicySegment = policyInterval.segment.Sequence
		}
	}
	if telemetryRunHealth != nil {
		telemetryRunHealth.ConditionLabels = deriveTelemetryIntervalConditionLabels(live, telemetryRunHealth)
		if test.telemetryDiagnostic.Health != nil {
			test.telemetryDiagnostic.Health.ConditionLabels = append([]string(nil), telemetryRunHealth.ConditionLabels...)
		}
		if live.Telemetry != nil {
			live.Telemetry.IntervalConditionLabels = append([]string(nil), telemetryRunHealth.ConditionLabels...)
		}
	}
	test.telemetryLastClassifiedAt = now
	live.TelemetryStatus = cloneTelemetryRunHealth(telemetryRunHealth)
	recordTelemetryResourceSamplesLocked(test, live, now)
	live.CapacityStatus = buildLiveCapacityStatus(test, live, capacityScopeTests)
	tr.appendLiveErrorEvidenceLocked(test, live.ErrorEvidence)
	test.errorPatterns = updateLiveErrorPatterns(test.errorPatterns, live, test.ID)
	trimLiveErrorPatternsLocked(test.errorPatterns)
	enrichLiveErrorPatternsWithEvidence(test, test.errorPatterns)
	live.ErrorPatterns = liveErrorPatternsList(test.errorPatterns)
	live.ErrorEvidence = nil
	if diagnosticsProjectEnabled(test.ProjectID) && test.Status == "RUNNING" {
		live.StatisticalFindings = statisticalFindings(test.ProjectID, test.ID, live, test.History)
	}
	test.TelemetryHealth = cloneTelemetryRunHealth(telemetryRunHealth)
	if live.Latency == nil {
		live.Latency = cloneNetworkLatency(test.lastNetworkLatency)
		if live.Latency == nil && test.LiveMetrics != nil {
			live.Latency = cloneNetworkLatency(test.LiveMetrics.Latency)
		}
	} else {
		test.lastNetworkLatency = cloneNetworkLatency(live.Latency)
	}
	live.Telemetry.HistoryPoints = min(len(test.History)+1, maxManagedTestHistory)
	installedLive := cloneLiveMetrics(live)
	normalizePausedLiveVUsers(test, installedLive)
	recordCISLAStateLocked(test, installedLive)
	test.LiveMetrics = installedLive
	installedWeight := baseHistoryWeight
	if installedWeight <= maxManagedTestHistoryBytes {
		added := lockAddedLiveMetricsWeight(installedLive)
		if live.Device != deviceBeforeGuards {
			added += int64(installedLive.Device.ApproxBytes())
		}
		installedWeight = min(maxManagedTestHistoryBytes, installedWeight+added)
	}
	appendManagedTestHistoryPreweighted(test, installedLive, installedWeight, maxManagedTestHistory, maxManagedTestHistoryBytes)
	if installedLive.Telemetry != nil {
		installedLive.Telemetry.HistoryPoints = len(test.History)
	}
	if diagnostic != nil {
		publishDiagnostic = shouldPublishTelemetryDiagnostic(&test.telemetryDiagnostic, diagnosticSignature, now)
	}
	// Emit a one-time warning the first time the generator(s) shed open-workload
	// arrivals — the offered TPS is exceeding achievable throughput, so the
	// in-flight worker cap is dropping load to protect the generator.
	emitSheddingWarning := false
	sheddedArrivals := int64(0)
	if live.Telemetry != nil && live.Telemetry.SheddedArrivals > 0 && !test.openWorkloadSheddingWarned {
		test.openWorkloadSheddingWarned = true
		emitSheddingWarning = true
		sheddedArrivals = live.Telemetry.SheddedArrivals
	}
	snapshot := buildRunLiveStateSnapshotLocked(test, now)
	publishedLive := cloneLiveMetrics(installedLive)
	testID := test.ID
	testName := test.Name
	projectID := normalizeProjectID(test.ProjectID)
	goalConfig := cloneGoalConfig(test.GoalConfig)
	scrubber := newManagedTestTelemetryTextScrubber(test)
	tr.mu.Unlock()

	tr.cacheRunSnapshot(snapshot)
	if err := tr.saveLiveMetricsHistory(testID, publishedLive.Timestamp, publishedLive); err != nil {
		slog.Warn("failed to persist live metrics history", "test_id", testID, "timestamp", publishedLive.Timestamp, "error", err)
	}
	artifacts.recordLiveMetrics(test, goalConfig, publishedLive)

	// Detailed native selections travel on the bounded query path, not every websocket tick.
	scrubbedTestName := scrubTelemetryIdentity(scrubber.text(testName))
	broadcastLive := *snapshot.LiveMetrics
	broadcastLive.NativeEvidence = nil
	tr.hub.BroadcastScopedJSON(testID, projectID, map[string]any{
		"type":       "metrics_update",
		"test_id":    testID,
		"project_id": projectID,
		"test_name":  scrubbedTestName,
		"timestamp":  publishedLive.Timestamp,
		"data":       &broadcastLive,
	})
	if publishDiagnostic {
		scrubbedDiagnostic := scrubTelemetryDiagnostic(diagnostic, broadcastLive.Telemetry, scrubber)
		tr.hub.BroadcastScopedJSON(testID, projectID, map[string]any{
			"type":       "telemetry_diagnostic",
			"test_id":    testID,
			"project_id": projectID,
			"test_name":  scrubbedTestName,
			"timestamp":  now,
			"data":       scrubbedDiagnostic,
		})
	}
	tr.broadcastTelemetryHealthTransition(test, previousTelemetryRunHealth, telemetryRunHealth, now)
	if emitSheddingWarning {
		tr.broadcastOpenWorkloadShedding(test, sheddedArrivals, now)
	}
	return true
}

func appendManagedTestHistoryWithLimits(test *ManagedTest, point *LiveMetrics, maxPoints int, maxBytes int64) bool {
	if test == nil || point == nil || maxPoints <= 0 || maxBytes <= 0 {
		return false
	}
	return appendManagedTestHistoryPreweighted(test, point, managedTestHistoryPointWeight(point, maxBytes), maxPoints, maxBytes)
}

func appendManagedTestHistoryPreweighted(test *ManagedTest, point *LiveMetrics, weight int64, maxPoints int, maxBytes int64) bool {
	if test == nil || point == nil || maxPoints <= 0 || maxBytes <= 0 {
		return false
	}
	ensureManagedTestHistoryAccounting(test, maxPoints, maxBytes)
	if weight > maxBytes {
		return false
	}
	test.History = append(test.History, point)
	recordRemoteArchiveTarget(test, point)
	test.historyWeights = append(test.historyWeights, weight)
	test.historyBytes += weight
	trimManagedTestHistoryToLimits(test, maxPoints, maxBytes)
	return len(test.History) > 0 && test.History[len(test.History)-1] == point
}

func lockAddedLiveMetricsWeight(live *LiveMetrics) int64 {
	if live == nil {
		return 0
	}
	extra := int64(512) +
		int64(len(live.LoadLevels))*96 +
		int64(len(live.ErrorPatterns))*384 +
		int64(len(live.StatisticalFindings))*384
	if live.CapacityStatus != nil {
		extra += 512 + int64(len(live.CapacityStatus.ByProtocol))*128
	}
	return extra
}

func ensureManagedTestHistoryAccounting(test *ManagedTest, maxPoints int, maxBytes int64) {
	if test == nil {
		return
	}
	if len(test.historyWeights) != len(test.History) {
		test.historyWeights = make([]int64, len(test.History))
		test.historyBytes = 0
		for index, point := range test.History {
			weight := managedTestHistoryPointWeight(point, maxBytes)
			test.historyWeights[index] = weight
			test.historyBytes += weight
		}
	}
	trimManagedTestHistoryToLimits(test, maxPoints, maxBytes)
}

func trimManagedTestHistoryToLimits(test *ManagedTest, maxPoints int, maxBytes int64) {
	if test == nil {
		return
	}
	for len(test.History) > 0 && (len(test.History) > maxPoints || test.historyBytes > maxBytes) {
		test.historyBytes -= test.historyWeights[0]
		test.History[0] = nil
		test.historyTrimmed++
		test.historyWeights[0] = 0
		test.History = test.History[1:]
		test.historyWeights = test.historyWeights[1:]
	}
	if len(test.History) == 0 {
		test.History = nil
		test.historyWeights = nil
		test.historyBytes = 0
	}
}

func managedTestHistoryPointWeight(point *LiveMetrics, maxBytes int64) int64 {
	if point == nil {
		return 4 // JSON "null"
	}
	payload, err := json.Marshal(point)
	if err != nil || int64(len(payload)) > maxBytes {
		return maxBytes + 1
	}
	return int64(len(payload))
}

// normalizePausedLiveVUsers keeps API/history/WebSocket snapshots aligned with
// the durable lifecycle state. Engines and generators can emit a buffered
// nonzero sample after Pause has committed; capacity reservations remain on the
// ManagedTest, while the user-facing active counts stay at zero until Resume.
func normalizePausedLiveVUsers(test *ManagedTest, live *LiveMetrics) {
	if test == nil || live == nil || test.Status != "PAUSED" {
		return
	}
	live.ActiveVUsers = 0
	for _, group := range live.GroupMetrics {
		if group != nil {
			group.VUsers = 0
		}
	}
}

// broadcastOpenWorkloadShedding emits a one-time WebSocket warning when an
// open-model run begins shedding arrivals because the in-flight worker cap is
// saturated (the system under test cannot keep up with the offered TPS).
func (tr *TestRunner) broadcastOpenWorkloadShedding(test *ManagedTest, sheddedArrivals int64, now time.Time) {
	if tr == nil || tr.hub == nil || test == nil {
		return
	}
	projectID := normalizeProjectID(test.ProjectID)
	tr.hub.BroadcastScopedJSON(test.ID, projectID, map[string]any{
		"type":       "open_workload_shedding",
		"test_id":    test.ID,
		"project_id": projectID,
		"test_name":  test.Name,
		"timestamp":  now,
		"data": map[string]any{
			"shedded_arrivals": sheddedArrivals,
			"message":          "Open-model arrivals are being shed: the system under test cannot keep up with the offered rate. In-flight workers are capped to protect the generator, so effective throughput is below target. Lower the TPS or raise run_logic.max_in_flight.",
		},
	})
}

func buildRunLiveStateSnapshotLocked(test *ManagedTest, updatedAt time.Time) RunLiveStateSnapshot {
	if test == nil {
		return RunLiveStateSnapshot{UpdatedAt: updatedAt}
	}
	return RunLiveStateSnapshot{
		TestID:                         test.ID,
		TestName:                       test.Name,
		ProjectID:                      normalizeProjectID(test.ProjectID),
		Status:                         test.Status,
		UpdatedAt:                      updatedAt.UTC(),
		StartedAt:                      cloneTimePtr(test.StartedAt),
		EndedAt:                        cloneTimePtr(test.EndedAt),
		LiveMetrics:                    cloneRunLiveMetrics(test),
		ProvisionalBrowserIntelligence: cloneProvisionalBrowserIntelligenceSnapshot(test.provisionalBrowserIntelligence),
		HistoryPoints:                  len(test.History),
	}
}

// replaceLiveMetricsLocked installs a copy-on-write replacement and keeps the
// latest history slot aligned when it referred to the replaced live snapshot.
// Installed snapshots are otherwise immutable so background encoders can use
// them safely after tr.mu is released.
func replaceLiveMetricsLocked(test *ManagedTest, replacement *LiveMetrics) {
	if test == nil {
		return
	}
	previous := test.LiveMetrics
	test.LiveMetrics = replacement
	if len(test.History) > 0 && test.History[len(test.History)-1] == previous {
		ensureManagedTestHistoryAccounting(test, maxManagedTestHistory, maxManagedTestHistoryBytes)
		if len(test.History) == 0 || test.History[len(test.History)-1] != previous {
			return
		}
		last := len(test.History) - 1
		test.historyBytes -= test.historyWeights[last]
		test.History[last] = replacement
		test.historyWeights[last] = managedTestHistoryPointWeight(replacement, maxManagedTestHistoryBytes)
		test.historyBytes += test.historyWeights[last]
		trimManagedTestHistoryToLimits(test, maxManagedTestHistory, maxManagedTestHistoryBytes)
	}
}

type runSnapshotWriteState struct {
	latest  RunLiveStateSnapshot
	dirty   bool
	writing bool
}

func (tr *TestRunner) cacheRunSnapshot(snapshot RunLiveStateSnapshot) {
	testID := strings.TrimSpace(snapshot.TestID)
	if tr == nil || testID == "" {
		return
	}
	tr.mu.RLock()
	store := tr.liveState
	current := tr.tests[testID]
	// A snapshot is derived under tr.mu, then queued after that lock is released.
	// Reject it if a lifecycle transition or deletion won in between; otherwise
	// a delayed RUNNING sample can overwrite a terminal cache record even after
	// the per-run writer has drained.
	if store == nil || current == nil || snapshot.Status != current.Status {
		tr.mu.RUnlock()
		return
	}
	// Keep the lifecycle read lock through queue admission. A terminal mutation
	// cannot otherwise win after the status check but before this snapshot is
	// admitted as the newest per-run value.
	tr.snapshotWriteMu.Lock()
	tr.mu.RUnlock()
	if tr.snapshotWrites == nil {
		tr.snapshotWrites = make(map[string]*runSnapshotWriteState)
	}
	if pending := tr.snapshotWrites[testID]; pending != nil {
		if snapshot.Status == pending.latest.Status && snapshot.UpdatedAt.Before(pending.latest.UpdatedAt) &&
			(snapshot.ProvisionalBrowserIntelligence != nil ||
				(isTerminalTestStatus(snapshot.Status) && pending.latest.ProvisionalBrowserIntelligence != nil && snapshot.ProvisionalBrowserIntelligence == nil)) {
			snapshot.UpdatedAt = pending.latest.UpdatedAt
		}
		if pending.latest.UpdatedAt.IsZero() || snapshot.Status != pending.latest.Status || !snapshot.UpdatedAt.Before(pending.latest.UpdatedAt) {
			if snapshot.LiveMetrics == nil && pending.latest.LiveMetrics != nil {
				snapshot.LiveMetrics = pending.latest.LiveMetrics
				if snapshot.HistoryPoints == 0 {
					snapshot.HistoryPoints = pending.latest.HistoryPoints
				}
			}
			pending.latest = snapshot
			pending.dirty = true
		}
		if !pending.writing && pending.dirty {
			pending.writing = true
			tr.snapshotWriteMu.Unlock()
			go tr.runSnapshotWriter(testID, pending)
			return
		}
		tr.snapshotWriteMu.Unlock()
		return
	}
	state := &runSnapshotWriteState{latest: snapshot, dirty: true, writing: true}
	tr.snapshotWrites[testID] = state
	tr.snapshotWriteMu.Unlock()
	go tr.runSnapshotWriter(testID, state)
}

// runSnapshotWriter serializes and coalesces cache writes for one run. Metrics
// streams can publish concurrently; a goroutine-per-sample both grows without
// bound during a cache stall and lets an older RUNNING write land after a newer
// terminal snapshot. One short-lived writer per run preserves write order and
// always drains the latest coalesced state.
func (tr *TestRunner) runSnapshotWriter(testID string, state *runSnapshotWriteState) {
	for {
		tr.snapshotWriteMu.Lock()
		current := tr.snapshotWrites[testID]
		if current != state {
			tr.snapshotWriteMu.Unlock()
			return
		}
		if !state.dirty {
			state.writing = false
			tr.snapshotWriteMu.Unlock()
			return
		}
		snapshot := state.latest
		state.dirty = false
		tr.snapshotWriteMu.Unlock()

		tr.mu.RLock()
		store := tr.liveState
		tr.mu.RUnlock()
		if store != nil {
			ctx, cancel := context.WithTimeout(context.Background(), defaultCacheWriteTimeout)
			err := store.SetRunSnapshot(ctx, snapshot, defaultRunSnapshotTTL)
			cancel()
			if err != nil {
				slog.Warn("failed to cache live run snapshot", "test_id", snapshot.TestID, "err", err)
			}
		}

		tr.snapshotWriteMu.Lock()
		if tr.snapshotWrites[testID] != state {
			tr.snapshotWriteMu.Unlock()
			return
		}
		if !state.dirty {
			state.writing = false
			tr.snapshotWriteMu.Unlock()
			return
		}
		tr.snapshotWriteMu.Unlock()
	}
}

// forgetRunSnapshotWriteStateLocked removes the per-run ordering watermark
// when its owning ManagedTest is removed. Callers hold tr.mu, matching the
// queue-admission lock order (tr.mu -> snapshotWriteMu).
func (tr *TestRunner) forgetRunSnapshotWriteStateLocked(testID string) {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return
	}
	tr.snapshotWriteMu.Lock()
	delete(tr.snapshotWrites, testID)
	tr.snapshotWriteMu.Unlock()
}

func (tr *TestRunner) broadcastMetrics(test *ManagedTest, mge *engine.MultiGroupEngine, artifacts *runArtifacts, done chan struct{}) time.Time {
	// The cadence is the receipt's in force: a telemetry policy segment can
	// change it while the run runs (TEL-B).
	interval := func() time.Duration {
		policyEvidence, _ := tr.runTelemetryPolicy(test)
		intervalSec := tr.GetSystemSettings().General.MetricsIntervalSeconds
		if policyEvidence.Policy != nil {
			intervalSec = int(policyEvidence.Policy.ExpectedControllerPublicationIntervalMs / 1000)
		}
		interval, ok := checkedDuration(intervalSec, time.Second)
		if !ok || interval <= 0 {
			return time.Second
		}
		return interval
	}
	lastLatencyCheck := time.Time{}
	lastPublishedSnapshot := time.Time{}
	// The latency probe sends a request to the target. It waits one cadence
	// from the broadcaster's start, as the probe on the old one-cadence ticker
	// did: the first publication now follows the first collection, so a run
	// shorter than a cadence would otherwise send the target a request its
	// script never made.
	broadcastStarted := time.Now()

	// Publish right after the engine's collections, at the receipt's cadence:
	// on an unrelated ticker the published snapshot was as old as the two
	// tickers' phase offset, which was reported as generator processing.
	engine.PublishOnCollectionEvery(done, interval, mge.CollectionTicked, func() {
		// The device series is the one window series whose samples are
		// taken, not sampled: a publication spanning several collection
		// windows carries all their device samples (and the final
		// publication takes what is left), so history, the archive and the
		// report count each sample once.
		snap, ok := mge.LatestSnapshotTakingDevice()
		if !ok || (!lastPublishedSnapshot.IsZero() && !snap.Timestamp.After(lastPublishedSnapshot)) {
			return
		}
		lastPublishedSnapshot = snap.Timestamp

		// Runtime scaling mutates the group targets while this broadcaster is
		// alive. Snapshot them for every sample so active-VUser accounting and
		// goal-control decisions use the configuration that produced it.
		groupVUsers := tr.groupVUsersSnapshot(test)
		live := buildLiveMetricsForBroadcast(snap, groupVUsers, time.Now())
		// Prefer the engine's observed per-group count when the collector
		// reports one; the runner snapshot remains the fallback for quiet groups.
		for groupName, metrics := range live.GroupMetrics {
			if metrics != nil {
				groupVUsers[groupName] = metrics.VUsers
			}
		}
		if update, ok := tr.evaluateGoalControllerLocked(test, live, groupVUsers); ok {
			applyGoalControllerUpdate(tr, test, live, groupVUsers, update, mge.ScaleVUsers)
		}

		// Throttle network latency pings to every 5 seconds
		if time.Since(lastLatencyCheck) >= 5*time.Second && time.Since(broadcastStarted) >= interval() {
			tr.mu.RLock()
			probeCtx := test.executionCtx
			tr.mu.RUnlock()
			if probeCtx == nil {
				probeCtx = context.Background()
			}
			go tr.measureNetworkLatency(probeCtx, test, live)
			lastLatencyCheck = time.Now()
		}

		tr.publishLiveMetrics(test, live, artifacts)
		tr.evaluateThresholdAlertsAndStops(test, live, true)
	})
	return lastPublishedSnapshot
}

func (tr *TestRunner) groupVUsersSnapshot(test *ManagedTest) map[string]int {
	groupVUsers := make(map[string]int)
	if tr == nil || test == nil {
		return groupVUsers
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	for _, group := range test.Groups {
		groupVUsers[group.Name] = groupCurrentVUsers(group)
	}
	return groupVUsers
}

// publishFinalLocalMetrics sends the collector's shutdown drain through the
// same goal/SLA/live/archive pipeline as periodic samples. It deliberately does
// not issue runtime scale/stop operations: the engine has already quiesced.
// lastPublishedSnapshot suppresses a duplicate when the periodic broadcaster
// won the shutdown race and already emitted this exact collector window.
func (tr *TestRunner) publishFinalLocalMetrics(test *ManagedTest, snap engine.MetricsSnapshot, lastPublishedSnapshot time.Time, groupVUsers map[string]int, artifacts *runArtifacts) bool {
	if snap.Timestamp.IsZero() {
		return false
	}
	if !lastPublishedSnapshot.IsZero() && !snap.Timestamp.After(lastPublishedSnapshot) {
		tr.reconcilePublishedFinalLocalMetrics(test, snap, lastPublishedSnapshot, groupVUsers, artifacts)
		return false
	}
	live := buildLiveMetricsFromSnapshot(snap, groupVUsers)
	live.ActiveVUsers = 0
	for _, group := range live.GroupMetrics {
		if group != nil {
			group.VUsers = 0
		}
	}
	if update, ok := tr.evaluateTerminalGoalControllerLocked(test, live, groupVUsers); ok {
		// Retain the terminal evaluation and breach evidence without attempting a
		// late scale after MultiGroupEngine.Run has stopped accepting controls.
		live.GoalStatus = update.Status
	}
	tr.publishLiveMetrics(test, live, artifacts)

	// Broadcast + webhook-route final-drain breaches, but never issue stops
	// here: the engine has already quiesced (see the function contract above).
	tr.evaluateThresholdAlertsAndStops(test, live, false)
	return true
}

// reconcilePublishedFinalLocalMetrics closes the narrow shutdown race where
// the periodic broadcaster observes the collector's final timestamp after
// scaling admission has closed. That publication correctly skips live control,
// but therefore has no GoalStatus. Re-evaluate only that already-installed
// point and replace it copy-on-write; do not append another history/archive
// interval or resource sample for the same collector window.
func (tr *TestRunner) reconcilePublishedFinalLocalMetrics(test *ManagedTest, snap engine.MetricsSnapshot, lastPublishedSnapshot time.Time, groupVUsers map[string]int, artifacts *runArtifacts) {
	if tr == nil || test == nil || lastPublishedSnapshot.IsZero() {
		return
	}

	tr.mu.Lock()
	current := cloneLiveMetrics(test.LiveMetrics)
	if current == nil || current.GoalStatus != nil || !lastPublishedSnapshot.Equal(snap.Timestamp) ||
		current.Telemetry == nil || !current.Telemetry.CollectedAt.Equal(lastPublishedSnapshot) {
		tr.mu.Unlock()
		return
	}

	current.ActiveVUsers = 0
	for _, group := range current.GroupMetrics {
		if group != nil {
			group.VUsers = 0
		}
	}
	update, ok := tr.evaluateGoalControllerSnapshotAssumingLocked(test, current, groupVUsers, false)
	if !ok || update.Status == nil {
		tr.mu.Unlock()
		return
	}
	current.GoalStatus = update.Status

	recordCISLAStateLocked(test, current)
	replaceLiveMetricsLocked(test, current)
	snapshot := buildRunLiveStateSnapshotLocked(test, time.Now())
	testID := test.ID
	testName := test.Name
	projectID := normalizeProjectID(test.ProjectID)
	goalConfig := cloneGoalConfig(test.GoalConfig)
	published := cloneRunLiveMetrics(test)
	tr.mu.Unlock()

	artifacts.recordSLAEvidence(goalConfig, published)
	tr.cacheRunSnapshot(snapshot)
	if tr.hub != nil {
		tr.hub.BroadcastScopedJSON(testID, projectID, map[string]any{
			"type":       "metrics_update",
			"test_id":    testID,
			"project_id": projectID,
			"test_name":  testName,
			"timestamp":  published.Timestamp,
			"data":       published,
		})
	}
}

// evaluateGoalControllerLocked applies runtime goal targets to live and, for
// goal-oriented runs, evaluates the goal controller — all under tr.mu so the
// reads of test.Groups/GoalConfig/GoalTargets/ScenarioMode and the goalControl
// state machine are serialized with the locked writers (UpdateGoalTargetTPS,
// applyGoalControllerUpdate, updateTestGroupVUsers). The returned scale decision
// must be applied AFTER the lock is released, since applyGoalControllerUpdate
// re-locks internally and issues blocking scale calls.
func (tr *TestRunner) evaluateGoalControllerLocked(test *ManagedTest, live *LiveMetrics, groupVUsers map[string]int) (goalControllerUpdate, bool) {
	return tr.evaluateGoalControllerSnapshotLocked(test, live, groupVUsers, true)
}

// evaluateTerminalGoalControllerLocked evaluates the collector's final drained
// window after the engine has quiesced. Runtime readiness is intentionally not
// required here: a stopped engine is no longer scaling-ready, but its terminal
// transaction window is still authoritative SLA evidence.
func (tr *TestRunner) evaluateTerminalGoalControllerLocked(test *ManagedTest, live *LiveMetrics, groupVUsers map[string]int) (goalControllerUpdate, bool) {
	return tr.evaluateGoalControllerSnapshotLocked(test, live, groupVUsers, false)
}

func (tr *TestRunner) evaluateGoalControllerSnapshotLocked(test *ManagedTest, live *LiveMetrics, groupVUsers map[string]int, requireLoadReady bool) (goalControllerUpdate, bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.evaluateGoalControllerSnapshotAssumingLocked(test, live, groupVUsers, requireLoadReady)
}

// evaluateGoalControllerSnapshotAssumingLocked contains the state-machine
// evaluation for callers that already hold tr.mu (the terminal reconciliation
// path needs evaluation and copy-on-write installation to be atomic).
func (tr *TestRunner) evaluateGoalControllerSnapshotAssumingLocked(test *ManagedTest, live *LiveMetrics, groupVUsers map[string]int, requireLoadReady bool) (goalControllerUpdate, bool) {
	updateTestLLMRollingWindowLocked(test, live)
	applyRuntimeGoalTargetsToLiveMetrics(test, live)
	if test.ScenarioMode == "goal_oriented" && test.GoalConfig != nil && !test.resumePersistPending {
		loadReady := !requireLoadReady || tr.testLoadReadyLocked(test, time.Now().UTC())
		// The goal window takes every running sample, an initial ramp's too
		// (its throughput is real and the page shows it), but not a paused one.
		if test.Status == "RUNNING" {
			recordPublishedGoalThroughputWithReadiness(test, live, loadReady)
		}
		// Baseline snapshots are deliberately idle and paused snapshots do not
		// represent controllable throughput. Neither may advance breach/cooldown
		// state, accumulate error windows, or trigger an early scale.
		if requireLoadReady && !loadReady {
			return goalControllerUpdate{}, false
		}
		recordGoalErrorWindow(test.goalControl, "local", live.Timestamp, live.TotalErrors)
		currentTotalVUsers := totalGroupVUsers(groupVUsers)
		return evaluateGoalControllerForTest(test, live.Timestamp, currentTotalVUsers, live), true
	}
	return goalControllerUpdate{}, false
}

// processMetricsSnapshot is a TEST-HARNESS driver for the shared per-sample
// pipeline (goal controller → publish → evaluateThresholdAlertsAndStops). It
// has no production callers: live local runs sample through broadcastMetrics'
// ticker and distributed runs through consumeMetrics — both of which call the
// same evaluateThresholdAlertsAndStops, with the wiring pinned by
// TestLiveLocalRunEnforcesErrorRateThreshold. Do not add behavior here that is
// not also reachable from those live paths.
func (tr *TestRunner) processMetricsSnapshot(test *ManagedTest, snap engine.MetricsSnapshot, groupVUsers map[string]int, scaleVUsers func(groupName string, target int) error, artifacts *runArtifacts) {
	live := buildLiveMetricsFromSnapshot(snap, groupVUsers)
	if update, ok := tr.evaluateGoalControllerLocked(test, live, groupVUsers); ok {
		applyGoalControllerUpdate(tr, test, live, groupVUsers, update, scaleVUsers)
	}

	tr.publishLiveMetrics(test, live, artifacts)

	// Measure network latency in background if not already measured for this interval
	go tr.measureNetworkLatency(context.Background(), test, live)

	tr.evaluateThresholdAlertsAndStops(test, live, true)
}

// evaluateThresholdAlertsAndStops runs the per-sample global-threshold actions
// on a freshly published live snapshot: broadcast threshold_alert events,
// route them to notification webhooks, and (when allowStops) request the
// error-rate, sustained-P99, and goal-status auto-stops. This is the single
// enforcement point shared by the local broadcast ticker, the distributed
// batch consumers, the final drain (allowStops=false — the engine has already
// quiesced), and processMetricsSnapshot. Callers must not hold tr.mu.
func (tr *TestRunner) evaluateThresholdAlertsAndStops(test *ManagedTest, live *LiveMetrics, allowStops bool) {
	if tr == nil || test == nil || live == nil {
		return
	}
	tr.mu.RLock()
	resumePending := test.resumePersistPending
	tr.mu.RUnlock()
	if resumePending {
		return
	}
	settings := tr.GetSystemSettings()
	projectID := normalizeProjectID(test.ProjectID)
	effectiveThresholds := settings.Thresholds
	earlyStop := tr.scenarioEarlyStop(test)
	if earlyStop != nil && earlyStop.Enabled {
		threshold := earlyStop.ErrorRatePct
		effectiveThresholds.MaxErrorRatePct = &threshold
	}
	alerts := buildThresholdAlerts(test, live, effectiveThresholds, earlyStop != nil && earlyStop.Enabled)

	// Decide stops before emitting so every alert's "action" reflects what this
	// evaluation actually does: no stop can be requested when allowStops is
	// false (final drain, terminal distributed batches), and the sustained-P99
	// stop must stamp the p99 alert that triggered it.
	stopForError := allowStops && tr.shouldStopForEffectiveErrorThreshold(test, live, settings.Thresholds)
	stopForP99 := allowStops && tr.shouldStopForSustainedP99(test, live, settings.Thresholds)
	// Like the P99 streak, the phase streaks advance only on evaluations that
	// may stop the run.
	var phaseRule PhaseLatencyThreshold
	var phaseValue float64
	stopForPhase := false
	if allowStops {
		phaseRule, phaseValue, stopForPhase = tr.shouldStopForSustainedPhaseLatency(test, live, settings.Thresholds)
	}
	stopForPhaseMetric := ""
	if stopForPhase {
		stopForPhaseMetric = phaseLatencyMetric(phaseRule)
	}
	applyThresholdAlertStopActions(alerts, stopForError, stopForP99, stopForPhaseMetric)
	if diagnosticsProjectEnabled(test.ProjectID) {
		alerts = append(alerts, advisoryDiagnosticAlerts(live)...)
	}
	tr.journalThresholdEvaluation(test, live, alerts)
	for _, alert := range alerts {
		alert["project_id"] = projectID
		if len(live.LoadLevels) > 0 {
			alert["load_levels"] = live.LoadLevels
		}
		tr.hub.BroadcastScopedJSON(test.ID, projectID, alert)
	}
	tr.routeThresholdAlertNotifications(test, alerts, time.Now())

	var trigger *RunStopTrigger
	if allowStops {
		switch {
		case stopForError:
			trigger = tr.recordAutoStopTrigger(test, runStopRuleErrorRate, "error rate threshold breached")
		case stopForP99:
			trigger = tr.recordAutoStopTrigger(test, runStopRuleSustainedP99, "sustained p99 latency threshold breached")
		case stopForPhase:
			trigger = tr.recordAutoStopTrigger(test, runStopRuleSustainedPhaseLatency, phaseLatencyStopReason(phaseRule, phaseValue))
		case shouldStopForGoalStatus(live):
			trigger = tr.recordAutoStopTrigger(test, runStopRuleGoal, live.GoalStatus.StopReason)
		}
	}
	if tr.autoStopSuperseded(test, trigger) {
		// An operator's stop got there first; this rule did not stop the run.
		tr.clearAutoStopTriggerAnyStatus(test, trigger)
		trigger = nil
	}
	var stopErr error
	if stopForError {
		if earlyStop != nil && earlyStop.Enabled {
			stopErr = errors.Join(stopErr, tr.requestStopIfRunningWithReason(test, earlyStopReason(live, *earlyStop), "threshold stop failed"))
		} else {
			stopErr = errors.Join(stopErr, tr.requestStopIfRunning(test, "threshold stop failed"))
		}
	}
	if stopForP99 {
		stopErr = errors.Join(stopErr, tr.requestStopIfRunning(test, "p99 threshold stop failed"))
	}
	if stopForPhase {
		stopErr = errors.Join(stopErr, tr.requestStopIfRunning(test, "phase latency threshold stop failed"))
	}
	if allowStops && shouldStopForGoalStatus(live) {
		stopErr = errors.Join(stopErr, tr.requestStopIfRunning(test, "goal-oriented stop failed"))
	}
	if stopErr != nil {
		// The stop did not happen, so the run was not stopped automatically;
		// the next sample may record the trigger again.
		tr.clearAutoStopTrigger(test, trigger)
	}
}

func earlyStopReason(live *LiveMetrics, config EarlyStopConfig) string {
	levels := make([]string, 0, len(live.LoadLevels))
	for _, level := range live.LoadLevels {
		if level.Group == "__total__" {
			continue
		}
		name := strings.TrimSpace(level.Name)
		if name == "" {
			name = fmt.Sprintf("stage %d", level.StageIndex+1)
		}
		levels = append(levels, fmt.Sprintf("%s %s (%d VUsers)", level.Group, name, level.TargetVUsers))
	}
	if len(levels) == 0 && len(live.GroupMetrics) > 0 {
		groupNames := make([]string, 0, len(live.GroupMetrics))
		for name := range live.GroupMetrics {
			groupNames = append(groupNames, name)
		}
		sort.Strings(groupNames)
		for _, name := range groupNames {
			metrics := live.GroupMetrics[name]
			if metrics != nil {
				levels = append(levels, fmt.Sprintf("%s (%d VUsers)", name, metrics.VUsers))
			}
		}
	}
	context := ""
	if len(levels) > 0 {
		context = " at " + strings.Join(levels, ", ")
	}
	return fmt.Sprintf("early stop: error rate %.2f%% remained at or above %.2f%% for %s%s", live.ErrorPct, config.ErrorRatePct, config.BreachWindow, context)
}

func (tr *TestRunner) scenarioEarlyStop(test *ManagedTest) *EarlyStopConfig {
	if tr == nil || test == nil {
		return nil
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	if test.GoalConfig == nil || test.GoalConfig.EarlyStop == nil {
		return nil
	}
	copy := *test.GoalConfig.EarlyStop
	return &copy
}

func (tr *TestRunner) shouldStopForEffectiveErrorThreshold(test *ManagedTest, live *LiveMetrics, system ThresholdSettings) bool {
	if tr == nil || test == nil || live == nil {
		return false
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if test.GoalConfig == nil || test.GoalConfig.EarlyStop == nil || !test.GoalConfig.EarlyStop.Enabled {
		test.earlyStopBreachStartedAt = nil
		return test.Status == "RUNNING" && shouldStopForErrorThreshold(live, system)
	}
	config := test.GoalConfig.EarlyStop
	if !tr.testLoadReadyLocked(test, live.Timestamp) {
		test.earlyStopBreachStartedAt = nil
		return false
	}
	window, err := time.ParseDuration(config.BreachWindow)
	if err != nil || window <= 0 {
		test.earlyStopBreachStartedAt = nil
		return false
	}
	now := live.Timestamp
	if now.IsZero() {
		now = time.Now()
	}
	if live.ErrorPct < config.ErrorRatePct {
		test.earlyStopBreachStartedAt = nil
		return false
	}
	if test.earlyStopBreachStartedAt == nil {
		started := now
		test.earlyStopBreachStartedAt = &started
		return false
	}
	return now.Sub(*test.earlyStopBreachStartedAt) >= window
}

func activeLoadLevelsLocked(test *ManagedTest) []ActiveLoadLevel {
	if test == nil {
		return nil
	}
	levels := make([]ActiveLoadLevel, 0, len(test.Groups))
	for _, group := range test.Groups {
		if group.ActiveStage == nil {
			continue
		}
		level := *group.ActiveStage
		levels = append(levels, level)
	}
	if len(levels) > 1 {
		total := 0
		for _, level := range levels {
			total += level.TargetVUsers
		}
		levels = append(levels, ActiveLoadLevel{Group: "__total__", StageIndex: -1, Name: "Aggregate load", TargetVUsers: total, StartedAt: time.Now().UTC()})
	}
	return levels
}

func activeRuntimeSecondsLocked(test *ManagedTest, now time.Time) float64 {
	if test == nil || test.StartedAt == nil || test.StartedAt.IsZero() {
		return 0
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	active := now.Sub(test.StartedAt.UTC()) - test.CumulativePause
	if test.PausedAt != nil && !test.PausedAt.IsZero() && now.After(test.PausedAt.UTC()) {
		active -= now.Sub(test.PausedAt.UTC())
	}
	if active < 0 {
		return 0
	}
	return active.Seconds()
}

func (tr *TestRunner) broadcastEvent(eventType string, test *ManagedTest) {
	now := time.Now()
	if tr.hub != nil {
		projectID := normalizeProjectID(test.ProjectID)
		message := map[string]any{
			"type":       eventType,
			"test_id":    test.ID,
			"project_id": projectID,
			"test_name":  test.Name,
			"status":     test.Status,
			"timestamp":  now,
		}
		if eventType == notificationEventTestAborted {
			message["aborted_by"] = testAbortOrigin(test)
		}
		tr.hub.BroadcastScopedJSON(test.ID, projectID, message)
	}
	// Pause, resume and stop are phase events too; their lifecycle
	// notification is the delivery, so its outcomes attach to the phase.
	log, index, phase := tr.recordLifecyclePhase(test.ID, eventType, now)
	if tr.notifier != nil {
		event := NotificationEvent{
			Type:      eventType,
			TestID:    test.ID,
			ProjectID: normalizeProjectID(test.ProjectID),
			TestName:  test.Name,
			Status:    test.Status,
			Timestamp: now,
		}
		if eventType == notificationEventTestAborted {
			applyTestAbortedNotificationDetail(&event, test)
		}
		if phase {
			tr.dispatchPhaseNotification(log, index, event)
		} else {
			tr.notifier.Dispatch(tr.currentNotificationSettings(), event)
		}
	}
}

// cloneManagedTestLifecycleEvent returns a lightweight immutable lifecycle
// snapshot used for asynchronous broadcasts. Callers should snapshot while holding
// tr.mu to avoid races with in-progress lifecycle transitions.
func cloneManagedTestLifecycleEvent(test *ManagedTest) *ManagedTest {
	if test == nil {
		return nil
	}
	return &ManagedTest{
		ID:        test.ID,
		ProjectID: test.ProjectID,
		Name:      test.Name,
		Status:    test.Status,
	}
}
