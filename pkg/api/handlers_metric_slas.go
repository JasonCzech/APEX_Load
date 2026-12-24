package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/collectoragent"
	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/elastic"
	"github.com/jasonczech/apexload/pkg/storage"
)

// MetricSLAPackCatalog lists the metrics one monitor pack can report.
// Dynamic packs (JMX, JDBC, scrape, OTLP, cloud) name their metrics from the
// monitored target, so their list is empty and SLAs match reported evidence.
type MetricSLAPackCatalog struct {
	Pack    string                           `json:"pack"`
	Dynamic bool                             `json:"dynamic"`
	Metrics []analysis.MetricSLACatalogEntry `json:"metrics"`
}

// MetricSLACatalog is everything a metric SLA can name.
type MetricSLACatalog struct {
	RouteLatency []analysis.MetricSLACatalogEntry `json:"route_latency"`
	Packs        []MetricSLAPackCatalog           `json:"packs"`
	// Device lists the device SLA metrics (family "device"): series of a
	// run's device observers, one per device label.
	Device []analysis.MetricSLACatalogEntry `json:"device"`
}

// MetricSLASourceSummary is one project monitor source and the metrics it
// declares, for picking and for applicability hints.
type MetricSLASourceSummary struct {
	ID      string                           `json:"id"`
	Name    string                           `json:"name"`
	Pack    string                           `json:"pack"`
	Enabled bool                             `json:"enabled"`
	Dynamic bool                             `json:"dynamic"`
	Metrics []analysis.MetricSLACatalogEntry `json:"metrics"`
}

// MetricSLALimits mirrors the server-side limits for editors.
type MetricSLALimits struct {
	MaxDefaults           int     `json:"max_defaults"`
	MaxOverrides          int     `json:"max_overrides"`
	MaxAdditional         int     `json:"max_additional"`
	MaxReportedSeries     int     `json:"max_reported_series"`
	DefaultMinCoveragePct float64 `json:"default_min_coverage_pct"`
	// DefaultDeviceMinCoveragePct is the default of a device SLA, whose
	// sampled series are sparser (the observer samples between steps).
	DefaultDeviceMinCoveragePct float64 `json:"default_device_min_coverage_pct"`
}

// ProjectMetricSLAsResponse lets project members who cannot read system
// settings see the deployment-wide defaults and what an SLA can name.
type ProjectMetricSLAsResponse struct {
	Defaults          []analysis.MetricSLA     `json:"defaults"`
	SettingsRevision  string                   `json:"settings_revision"`
	Catalog           MetricSLACatalog         `json:"catalog"`
	MonitoringEnabled bool                     `json:"monitoring_enabled"`
	Sources           []MetricSLASourceSummary `json:"sources"`
	Limits            MetricSLALimits          `json:"limits"`
}

// Advisory applicability of an SLA to a scenario before it runs. A system
// default that nothing reports is not applicable and ignored; a scenario's
// own SLA in the same position cannot be judged, which makes a fail-severity
// SLA's run Inconclusive; one on monitor data blocks the start when the
// project has run monitoring off.
const (
	metricSLAApplicabilityApplies       = "applies"
	metricSLAApplicabilityNotApplicable = "not_applicable"
	metricSLAApplicabilityNotEvaluated  = "not_evaluated"
	metricSLAApplicabilityBlocksStart   = "blocks_start"
	metricSLAApplicabilityUnknown       = "unknown"
)

// ScenarioMetricSLAPreview is one SLA a scenario's runs would be judged by.
type ScenarioMetricSLAPreview struct {
	SLA               analysis.ResolvedMetricSLA `json:"sla"`
	Applicability     string                     `json:"applicability"`
	MatchingSourceIDs []string                   `json:"matching_source_ids,omitempty"`
	Message           string                     `json:"message"`
}

// ScenarioMetricSLAsResponse previews the SLAs a scenario's next run would
// freeze, with today's defaults and the scenario's saved monitor bindings.
type ScenarioMetricSLAsResponse struct {
	ScenarioID        string                     `json:"scenario_id"`
	SLAs              []ScenarioMetricSLAPreview `json:"slas"`
	OrphanedOverrides []string                   `json:"orphaned_overrides"`
	// ShadowedAdditional names scenario SLAs ignored because a system default
	// now uses the same id.
	ShadowedAdditional []string `json:"shadowed_additional"`
	MonitoringEnabled  bool     `json:"monitoring_enabled"`
	SettingsRevision   string   `json:"settings_revision"`
}

func metricSLACatalog() MetricSLACatalog {
	catalog := MetricSLACatalog{RouteLatency: append([]analysis.MetricSLACatalogEntry(nil), analysis.RouteLatencyMetrics...), Device: append([]analysis.MetricSLACatalogEntry(nil), analysis.DeviceMetrics...)}
	fixed := collectoragent.FixedPackMetrics()
	packs := make([]string, 0, len(fixed))
	for pack := range fixed {
		packs = append(packs, pack)
	}
	sort.Strings(packs)
	for _, pack := range packs {
		catalog.Packs = append(catalog.Packs, MetricSLAPackCatalog{Pack: pack, Metrics: fixed[pack]})
	}
	for _, pack := range collectoragent.DynamicMetricPacks {
		catalog.Packs = append(catalog.Packs, MetricSLAPackCatalog{Pack: pack, Dynamic: true, Metrics: []analysis.MetricSLACatalogEntry{}})
	}
	return catalog
}

func metricSLALimits() MetricSLALimits {
	return MetricSLALimits{
		MaxDefaults: analysis.MaxMetricSLADefaults, MaxOverrides: analysis.MaxMetricSLAOverrides,
		MaxAdditional: analysis.MaxMetricSLAAdditional, MaxReportedSeries: analysis.MaxMetricSLAReportedSeries,
		DefaultMinCoveragePct:       analysis.DefaultMetricSLAMinCoveragePct,
		DefaultDeviceMinCoveragePct: analysis.DefaultDeviceMetricSLAMinCoveragePct,
	}
}

// metricSLASourceMetrics returns the metrics a monitor source declares ahead
// of a run. Governed provider sources declare theirs in their selection; fixed
// collector packs come from the collector catalogue; other packs are dynamic.
func metricSLASourceMetrics(source storage.MonitorSource) ([]analysis.MetricSLACatalogEntry, bool) {
	out := []analysis.MetricSLACatalogEntry{}
	add := func(name, unit string) {
		if name != "" {
			out = append(out, analysis.MetricSLACatalogEntry{Metric: name, Unit: unit, DisplayName: name})
		}
	}
	switch {
	case source.Prometheus != nil:
		for _, query := range source.Prometheus.Queries {
			add(query.Name, query.Unit)
		}
	case source.Elastic != nil:
		for _, definition := range elastic.QueryMetricDefinitions(*source.Elastic) {
			add(definition.Name, elasticCollectedUnit(definition))
		}
	case source.Dynatrace != nil:
		for _, metric := range source.Dynatrace.Metrics {
			add(metric.Name, dynatrace.NormalizeUnit(metric.Unit))
		}
		for _, query := range source.Dynatrace.Grail {
			if query.Kind == "metric" {
				add(query.Name, dynatrace.NormalizeUnit(query.Unit))
			}
		}
	default:
		if fixed, ok := collectoragent.FixedPackMetrics()[source.Pack]; ok {
			return append(out, fixed...), false
		}
		return out, true
	}
	return out, false
}

// elasticCollectedUnit is the unit Elastic points carry for a definition: the
// collector converts duration units to ms and reports count and cardinality
// statistics in count; any other unit is kept, including an empty one.
func elasticCollectedUnit(definition elastic.MetricDefinition) string {
	if definition.Statistic == "count" || definition.Statistic == "cardinality" {
		return "count"
	}
	switch definition.Unit {
	case "ns", "us", "s":
		return "ms"
	}
	return definition.Unit
}

func (s *Server) metricSLASourceSummaries(project string) ([]MetricSLASourceSummary, bool, error) {
	if !runMonitoringEnabled(project) {
		return []MetricSLASourceSummary{}, false, nil
	}
	store, ok := s.store.(storage.RunMonitorStore)
	if !ok {
		return []MetricSLASourceSummary{}, false, nil
	}
	sources, err := store.ListMonitorSources(project)
	if err != nil {
		return nil, true, err
	}
	out := make([]MetricSLASourceSummary, 0, len(sources))
	for _, source := range sources {
		metrics, dynamic := metricSLASourceMetrics(source)
		out = append(out, MetricSLASourceSummary{ID: source.ID, Name: source.Name, Pack: source.Pack, Enabled: source.Enabled, Dynamic: dynamic, Metrics: metrics})
	}
	return out, true, nil
}

func (s *Server) handleProjectMetricSLAs(w http.ResponseWriter, r *http.Request) {
	project := normalizeProjectID(r.PathValue("id"))
	settings := s.runner.GetSystemSettingsDurable()
	sources, enabled, err := s.metricSLASourceSummaries(project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot load monitor sources")
		return
	}
	// Authoring lists only sources a run can use: a disabled source reports
	// nothing. (The scenario preview still names a pinned source that was
	// disabled.)
	sources = slices.DeleteFunc(sources, func(source MetricSLASourceSummary) bool { return !source.Enabled })
	defaults := analysis.CloneMetricSLAs(settings.MetricSLAs.Defaults)
	if defaults == nil {
		defaults = []analysis.MetricSLA{}
	}
	writeJSON(w, http.StatusOK, ProjectMetricSLAsResponse{
		Defaults: defaults, SettingsRevision: systemSettingsRevision(settings), Catalog: metricSLACatalog(),
		MonitoringEnabled: enabled, Sources: sources, Limits: metricSLALimits(),
	})
}

func (s *Server) handleScenarioMetricSLAs(w http.ResponseWriter, r *http.Request) {
	project, status, message := resolveScenarioProjectID(r, s.store)
	if status != 0 {
		writeError(w, status, message)
		return
	}
	scenarioID := strings.TrimSpace(r.PathValue("id"))
	scenario, scenarioScripts, err := getPublishedImportScenario(s.store, scenarioID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "scenario not found")
		return
	}
	if err != nil || scenario == nil {
		// The project lookup above already found the scenario, so a failure
		// here is a storage problem rather than a missing scenario.
		writeError(w, http.StatusServiceUnavailable, "scenario could not be loaded")
		return
	}
	goals := decodeStoredGoalConfig(scenario.GoalConfig)
	if goals == nil && scenario.GoalConfig != nil {
		writeError(w, http.StatusInternalServerError, "the scenario's stored goal configuration could not be read")
		return
	}
	var layer *analysis.MetricSLAConfig
	if goals != nil {
		layer = goals.MetricSLAs
	}
	settings := s.runner.GetSystemSettingsDurable()
	resolution := analysis.ResolveMetricSLAs(settings.MetricSLAs.Defaults, layer)
	sources, enabled, err := s.metricSLASourceSummaries(project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot load monitor sources")
		return
	}
	attached := map[string]bool{}
	if enabled {
		if store, ok := s.store.(storage.RunMonitorStore); ok {
			bindings, err := store.GetMonitorBindings(project, scenarioID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "cannot load monitor bindings")
				return
			}
			if bindings != nil {
				for _, binding := range bindings.Sources {
					attached[binding.SourceID] = true
				}
			}
		}
	}
	var attachedSources []MetricSLASourceSummary
	for _, source := range sources {
		if attached[source.ID] {
			attachedSources = append(attachedSources, source)
		}
	}
	_, distributed := s.runner.execution.(*distributedExecutionBackend)
	observers := deviceObserverUnknown
	for _, sla := range resolution.SLAs {
		if sla.Family == analysis.MetricSLAFamilyDevice {
			observers = scenarioDeviceObservers(s.store, scenarioScripts)
			break
		}
	}
	previews := make([]ScenarioMetricSLAPreview, 0, len(resolution.SLAs))
	for _, sla := range resolution.SLAs {
		preview := previewMetricSLA(sla, enabled, distributed, attachedSources)
		if sla.Family == analysis.MetricSLAFamilyDevice {
			preview = previewDeviceMetricSLA(sla, observers)
		}
		previews = append(previews, preview)
	}
	orphaned, shadowed := resolution.OrphanedOverrides, resolution.ShadowedAdditional
	if orphaned == nil {
		orphaned = []string{}
	}
	if shadowed == nil {
		shadowed = []string{}
	}
	writeJSON(w, http.StatusOK, ScenarioMetricSLAsResponse{ScenarioID: scenarioID, SLAs: previews, OrphanedOverrides: orphaned, ShadowedAdditional: shadowed, MonitoringEnabled: enabled, SettingsRevision: systemSettingsRevision(settings)})
}

// Whether a scenario has a device observer (Appium) group: read from its
// scripts' protocols only when it has a device SLA.
const (
	deviceObserverUnknown = iota
	deviceObserverAbsent
	deviceObserverPresent
)

// scenarioDeviceObservers reports whether a scenario runs a device observer
// group; unknown when a script could not be read.
func scenarioDeviceObservers(store storage.Store, scripts []storage.ScenarioScript) int {
	if store == nil {
		return deviceObserverUnknown
	}
	unknown := false
	for _, entry := range scripts {
		script, err := store.GetScript(entry.ScriptID)
		if err != nil || script == nil {
			unknown = true
			continue
		}
		if strings.EqualFold(scriptProtocol(script), "appium") {
			return deviceObserverPresent
		}
	}
	if unknown {
		return deviceObserverUnknown
	}
	return deviceObserverAbsent
}

// previewDeviceMetricSLA is the advisory applicability of a device SLA: it
// applies to a scenario with a device observer group (judged per device);
// otherwise a default does not apply and a scenario's own SLA is not judged.
func previewDeviceMetricSLA(sla analysis.ResolvedMetricSLA, observers int) ScenarioMetricSLAPreview {
	preview := ScenarioMetricSLAPreview{SLA: sla}
	switch observers {
	case deviceObserverPresent:
		preview.Applicability = metricSLAApplicabilityApplies
		preview.Message = "Applies to every device the scenario's device observer groups report, one series per device label."
		unjudged, example := "without a source for this metric", "an iOS device samples only battery"
		if analysis.IsDeviceCounterMetric(sla.Metric) {
			unjudged, example = "that was not watched for crashes", "no app to watch, or an iOS app that was never seen in front"
		}
		if metricSLADeviceStrict(sla) {
			preview.Message += fmt.Sprintf(" A device %s (%s), or whose session never opened, makes the run Inconclusive.", unjudged, example)
		} else {
			preview.Message += fmt.Sprintf(" A device %s (%s) is not judged.", unjudged, example)
		}
		if sla.Metric == analysis.DeviceSLAMetricAppNotResponding {
			preview.Message += " On an iPad or iPhone this counts only on your own Appium server, when the script turns the freeze check on (see the guide). Zero then means that no freeze of about 5 s was seen while a step looked. Otherwise it is not measured and never passes."
		}
	case deviceObserverAbsent:
		preview.Applicability = metricSLAApplicabilityNotApplicable
		preview.Message = "This scenario has no device observer (Appium) group."
		if sla.Provenance == analysis.MetricSLAProvenanceScenario {
			preview.Applicability = metricSLAApplicabilityNotEvaluated
			preview.Message += " This SLA will not be judged"
			if sla.Severity == analysis.MetricSLASeverityFail {
				preview.Message += ", which makes the run Inconclusive."
			} else {
				preview.Message += "."
			}
		}
	default:
		preview.Applicability = metricSLAApplicabilityUnknown
		preview.Message = "Whether the scenario has a device observer group could not be read; applicability is checked when the run ends."
	}
	return preview
}

// previewMetricSLA is advisory; the run-end evaluation is authoritative. It
// follows the run-end rule: what a system default cannot match is ignored,
// while a scenario's own SLA that cannot be judged is reported as such.
// attached lists every source bound to the scenario, enabled or not (only
// enabled sources can report evidence).
func previewMetricSLA(sla analysis.ResolvedMetricSLA, monitoringEnabled, distributed bool, attached []MetricSLASourceSummary) ScenarioMetricSLAPreview {
	preview := ScenarioMetricSLAPreview{SLA: sla}
	scenarioOwned := sla.Provenance == analysis.MetricSLAProvenanceScenario
	unmatched := func(message string) ScenarioMetricSLAPreview {
		preview.Applicability = metricSLAApplicabilityNotApplicable
		preview.Message = message
		if scenarioOwned {
			preview.Applicability = metricSLAApplicabilityNotEvaluated
			preview.Message = message + " This SLA will not be judged"
			if sla.Severity == analysis.MetricSLASeverityFail {
				preview.Message += ", which makes the run Inconclusive."
			} else {
				preview.Message += "."
			}
		}
		return preview
	}
	if sla.Family == analysis.MetricSLAFamilyNetworkLatency {
		if distributed {
			return unmatched("Route latency is probed only on local runs, and this controller runs tests on distributed load generators.")
		}
		preview.Applicability = metricSLAApplicabilityApplies
		preview.Message = "Applies to every probed endpoint."
		return preview
	}
	if !monitoringEnabled {
		if scenarioOwned {
			preview.Applicability = metricSLAApplicabilityBlocksStart
			preview.Message = "Run monitoring is not enabled for this project, so a run with this SLA cannot start."
			return preview
		}
		preview.Applicability = metricSLAApplicabilityNotApplicable
		preview.Message = "Run monitoring is not enabled for this project."
		return preview
	}
	if scenarioOwned && sla.SourceID != "" {
		pinnedAttached := false
		for _, source := range attached {
			pinnedAttached = pinnedAttached || source.ID == sla.SourceID
		}
		if !pinnedAttached {
			preview.Applicability = metricSLAApplicabilityBlocksStart
			preview.Message = "The pinned monitor source is not attached to this scenario, so a run with this SLA cannot start."
			return preview
		}
	}
	var otherUnits []string
	dynamic := false
	for _, source := range attached {
		if !source.Enabled || sla.SourceID != "" && source.ID != sla.SourceID || sla.Pack != "" && source.Pack != sla.Pack {
			continue
		}
		if source.Dynamic {
			dynamic = true
			continue
		}
		for _, metric := range source.Metrics {
			if metric.Metric != sla.Metric {
				continue
			}
			// An SLA without a unit only judges unitless collector samples;
			// declared metrics always name a unit, so they never match it.
			if metric.Unit == sla.Unit && sla.Unit != "" {
				preview.MatchingSourceIDs = append(preview.MatchingSourceIDs, source.ID)
			} else if metric.Unit != "" {
				otherUnits = append(otherUnits, metric.Unit)
			}
		}
	}
	switch {
	case len(preview.MatchingSourceIDs) > 0:
		preview.Applicability = metricSLAApplicabilityApplies
		preview.Message = "Reported by an attached monitor."
	case dynamic:
		preview.Applicability = metricSLAApplicabilityUnknown
		preview.Message = "An attached monitor names its metrics at run time; applicability is checked when the run ends."
	case len(otherUnits) > 0 && sla.Unit == "":
		return unmatched("Attached monitors report this metric in " + otherUnits[0] + "; set the SLA's unit to " + otherUnits[0] + ".")
	case len(otherUnits) > 0:
		return unmatched("Attached monitors report this metric in " + otherUnits[0] + ", not " + sla.Unit + ".")
	case sla.SourceID != "":
		for _, source := range attached {
			if source.ID == sla.SourceID && !source.Enabled {
				return unmatched("The pinned monitor source is disabled.")
			}
		}
		return unmatched("The pinned monitor source does not declare this metric.")
	default:
		return unmatched("No attached monitor reports this metric.")
	}
	return preview
}
