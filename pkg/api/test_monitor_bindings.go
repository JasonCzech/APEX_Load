package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/storage"
)

// effectiveScenarioMetricSLAs are a layer's enabled SLAs that will be in
// force: those shadowed by a system default with the same id are dropped,
// exactly as ResolveMetricSLAs drops them.
func effectiveScenarioMetricSLAs(goals *GoalConfig, defaults []analysis.MetricSLA) []analysis.MetricSLA {
	if goals == nil || goals.MetricSLAs == nil {
		return nil
	}
	var out []analysis.MetricSLA
	for _, sla := range analysis.ResolveMetricSLAs(defaults, goals.MetricSLAs).SLAs {
		if sla.Provenance == analysis.MetricSLAProvenanceScenario {
			out = append(out, sla.MetricSLA)
		}
	}
	return out
}

// validateMetricSLAPinnedSources requires every scenario metric SLA that pins
// a monitor source to name a source attached to the run.
func validateMetricSLAPinnedSources(b *storage.MonitorBindings, goals *GoalConfig, defaults []analysis.MetricSLA) error {
	attached := map[string]bool{}
	if b != nil {
		for _, source := range b.Sources {
			attached[source.SourceID] = true
		}
	}
	for _, sla := range effectiveScenarioMetricSLAs(goals, defaults) {
		if sla.SourceID != "" && !attached[sla.SourceID] {
			return fmt.Errorf("metric SLA %q pins monitor source %q, which is not attached to this run", sla.ID, sla.SourceID)
		}
	}
	return nil
}

// hasEnabledMonitorMetricSLA reports whether the scenario adds a metric SLA
// on monitor data (route latency SLAs need no monitoring).
func hasEnabledMonitorMetricSLA(goals *GoalConfig, defaults []analysis.MetricSLA) bool {
	for _, sla := range effectiveScenarioMetricSLAs(goals, defaults) {
		if sla.Family == analysis.MetricSLAFamilyMonitor {
			return true
		}
	}
	return false
}

func cloneMonitorBindings(b *storage.MonitorBindings) *storage.MonitorBindings {
	if b == nil {
		return nil
	}
	out := *b
	out.Sources = append([]storage.MonitorBinding{}, b.Sources...)
	return &out
}

// validateTestMonitorBindings checks a test's bindings and goal rules.
// metricSLADefaults are the system defaults the caller read safely (under
// tr.mu, from a private build snapshot, or as a GetSystemSettings copy); they
// decide which scenario SLAs are shadowed.
func (tr *TestRunner) validateTestMonitorBindings(project string, b *storage.MonitorBindings, goals *GoalConfig, metricSLADefaults []analysis.MetricSLA) error {
	if goals != nil {
		if len(goals.MonitorRules) > 128 {
			return errors.New("at most 128 monitoring rules are allowed")
		}
		for _, r := range goals.MonitorRules {
			if err := r.Validate(); err != nil {
				return err
			}
		}
		if err := goals.MetricSLAs.Validate(); err != nil {
			return fmt.Errorf("invalid goal_config.metric_slas: %w", err)
		}
		// Bindings omitted from the request are resolved from the scenario at
		// preparation, which re-checks pinned sources against them.
		if b != nil {
			if err := validateMetricSLAPinnedSources(b, goals, metricSLADefaults); err != nil {
				return err
			}
		}
	}
	if b == nil {
		return nil
	}
	if len(b.Sources) > storage.MaxRunMonitorSources {
		return errors.New("at most 32 monitors may be selected")
	}
	if b.ProjectID != "" && b.ProjectID != project {
		return errors.New("monitor binding project mismatch")
	}
	if len(b.Sources) == 0 {
		return nil
	}
	store, ok := tr.testStore.(storage.RunMonitorStore)
	if !ok {
		return errors.New("monitoring storage unavailable")
	}
	sources, err := store.ListMonitorSources(project)
	if err != nil {
		return err
	}
	if err := validateRetiredMonitorBindings(b, sources); err != nil {
		return err
	}
	if !runMonitoringEnabled(project) {
		return errors.New("run monitoring is not enabled for this project")
	}
	available := map[string]bool{}
	for _, s := range sources {
		available[s.ID] = true
	}
	seen := map[string]bool{}
	for _, v := range b.Sources {
		if !available[v.SourceID] || seen[v.SourceID] {
			return errors.New("monitor source unavailable or duplicated")
		}
		seen[v.SourceID] = true
	}
	return nil
}
func safeMonitorSource(source storage.MonitorSource) storage.MonitorSource {
	if source.CanonicalProvider() {
		source.CredentialRef = ""
		source.CollectorPublicKey = ""
	}
	if source.Dynatrace != nil {
		selection := *source.Dynatrace
		selection.Cursor = ""
		selection.QueryOffset = 0
		source.Dynatrace = &selection
	}
	return source
}
func safeMonitorJob(job storage.RunMonitorJob) storage.RunMonitorJob {
	job.ConnectionSnapshot = nil
	job.PrometheusConnectionSnapshot = nil
	job.DynatraceSnapshot = nil
	job.ElasticSnapshot = nil
	job.ProviderCursor = ""
	job.AbandonedCursor = ""
	job.RunTraceIDs = nil
	job.ElasticConnectionSnapshot = nil
	job.ElasticContinuation = nil
	job.ElasticResolvedIndices = nil
	job.ElasticRetiredContinuations = nil
	job.ElasticPendingIngestionWatermark = time.Time{}
	job.TruncatedQueries = nil
	job.AcceptedArtifactBytes = 0
	job.RetainedEvidenceBytes = 0
	job.QueryCoverage = nil
	job.PrometheusDiagnosticTimes = nil
	job.StableSinceAt = nil
	job.Source = safeMonitorSource(job.Source)
	job.FinalDigest = ""
	return job
}
func safePreparation(p *storage.Preparation) *storage.Preparation {
	if p == nil {
		return nil
	}
	raw, _ := json.Marshal(p)
	var out storage.Preparation
	_ = json.Unmarshal(raw, &out)
	if out.Monitors != nil {
		out.Monitors.Connections = nil
		out.Monitors.PrometheusConnections = nil
		out.Monitors.DynatraceConnections = nil
		out.Monitors.ElasticConnections = nil
		for id, s := range out.Monitors.Sources {
			out.Monitors.Sources[id] = safeMonitorSource(s)
		}
	}
	return &out
}

func requestMonitorBindings(b *[]storage.MonitorBinding) *storage.MonitorBindings {
	if b == nil {
		return nil
	}
	return &storage.MonitorBindings{Sources: append([]storage.MonitorBinding{}, (*b)...)}
}

func (tr *TestRunner) resolvedTestMonitorBindings(record *storage.TestRecord) (*storage.MonitorBindings, error) {
	if record.MonitorBindings != nil {
		return cloneMonitorBindings(record.MonitorBindings), nil
	}
	store, ok := tr.testStore.(storage.RunMonitorStore)
	if !ok {
		return &storage.MonitorBindings{}, nil
	}
	if record.ScenarioID == "" {
		return &storage.MonitorBindings{Sources: []storage.MonitorBinding{}}, nil
	}
	return store.GetMonitorBindings(record.ProjectID, record.ScenarioID)
}
func (tr *TestRunner) validateMonitorStorageAndSigning(record *storage.TestRecord) error {
	if err := tr.validateRetiredMonitoringRecord(record, ""); err != nil {
		return err
	}
	b, err := tr.resolvedTestMonitorBindings(record)
	if err != nil {
		return err
	}
	if len(b.Sources) == 0 {
		return nil
	}
	if err := tr.trackDurableWrite(func() error { return ensureAnalysisBackend(tr.testStore) }); err != nil {
		return err
	}
	store, ok := tr.testStore.(storage.RunMonitorStore)
	if !ok {
		return errors.New("monitor storage unavailable")
	}
	sources, err := store.ListMonitorSources(record.ProjectID)
	if err != nil {
		return err
	}
	if err := tr.validateProviderSharedArtifacts(sources, b); err != nil {
		return err
	}
	for _, binding := range b.Sources {
		for _, source := range sources {
			if source.ID == binding.SourceID && source.Enabled && source.ExecutorMode != "direct" {
				_, err := monitorSigningKey()
				return err
			}
		}
	}
	return nil
}
