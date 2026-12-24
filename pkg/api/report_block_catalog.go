package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"sync"
)

// Report block kinds (export track §1). A section block is one entry of the
// server's section registry and always renders on the server; a card block is
// a dashboard card, rendered from a browser snapshot when one is supplied and
// otherwise from its fallback sections, or named as not captured.
const (
	reportBlockKindSection = "section"
	reportBlockKindCard    = "card"

	reportBlockSectionPrefix = "section."
	reportBlockCardPrefix    = "card."
)

// ReportBlockRef.view keys a block can honour (§1.1).
const (
	reportViewWindow       = "window"
	reportViewTransactions = "transactions"
	reportViewGraphs       = "graphs"
	reportViewSort         = "sort"
	reportViewFilter       = "filter"
	reportViewMode         = "mode"
)

// Snapshot parts a card accepts (§1.2).
const (
	reportSnapshotFacts   = "facts"
	reportSnapshotTables  = "tables"
	reportSnapshotFigures = "figures"
)

// reportBlockSpec is one report block: its catalog id, label and kind, whether
// a snapshot may address it, the server sections it falls back to without a
// snapshot, and the view keys and snapshot parts it honours.
type reportBlockSpec struct {
	ID    string
	Label string
	Kind  string
	// ServerOnly blocks render from the archive only; a snapshot addressed to
	// one is refused (§1.4).
	ServerOnly bool
	// SectionFallback is a card's server rendering when it has no snapshot:
	// registry ids rendered in order. Empty means "not captured".
	SectionFallback []string
	// FallbackByProfile replaces SectionFallback for the base profiles where
	// the server rendering differs (card.kpi_scorecard, card.findings).
	FallbackByProfile map[string][]string
	// FallbackByMode replaces the fallback for a view mode; an empty list
	// means the mode has no server rendering (card.group_breakdown "stages").
	FallbackByMode map[string][]string
	// ViewKeys are the ReportBlockRef.view keys the block honours.
	ViewKeys []string
	// Accepts are the snapshot parts the block takes.
	Accepts []string
	// Modes are the view.mode values the block knows; a block that honours
	// the mode key accepts only these.
	Modes []string
	// Caveat, when set, is the sentence the card states in place of its
	// fallback section when that section does not apply to the run (§1.6:
	// card.system_under_test without imported panels). Server-side only.
	Caveat func(*runArchiveHTMLReportData) string
}

// reportSystemUnderTestCaveat is card.system_under_test's sentence when no
// imported panels observed the system under test: the server's
// sut_unobserved insight when it fired, else a plain statement.
func reportSystemUnderTestCaveat(d *runArchiveHTMLReportData) string {
	if d != nil && d.Report != nil {
		for _, insight := range d.Report.Insights {
			if insight.ID == insightSUTUnobserved && strings.TrimSpace(insight.Sentence) != "" {
				return insight.Sentence
			}
		}
	}
	return "No imported dashboard panels were captured for the system under test in this run."
}

// fallbackSections is the card's server rendering for a base profile and view
// mode: registry ids, or nil when it is not captured without a snapshot. A
// section block is its own fallback.
func (spec reportBlockSpec) fallbackSections(baseProfile, mode string) []string {
	if spec.Kind == reportBlockKindSection {
		return []string{strings.TrimPrefix(spec.ID, reportBlockSectionPrefix)}
	}
	if sections, ok := spec.FallbackByMode[mode]; ok && mode != "" {
		return sections
	}
	if sections, ok := spec.FallbackByProfile[baseProfile]; ok {
		return sections
	}
	return spec.SectionFallback
}

// reportServerOnlySections is the §1.4 list: outcome and sign-off, cross-run,
// evidence, every remaining audit section, and the facts the page track
// computes on the server.
var reportServerOnlySections = []string{
	"verdict", "official_outcome", "sla_rollup", "signoff", "recommendations",
	"baseline_comparison", "release_trend",
	"telemetry_acceptance", "completeness", "schema_compatibility", "change_attribution", "controller_failover",
	"audit_identity", "authorization", "governance", "provenance", "evidence_tiers", "artifact_integrity", "report_authorship",
	reportSectionInsights, reportSectionScalability, reportSectionTargets, reportSectionGoalAttainment,
}

// reportCardBlocks are the dashboard cards a definition can place, with the
// §1.6 server fallbacks (PT2 cards included).
func reportCardBlocks() []reportBlockSpec {
	all := []string{reportSnapshotFacts, reportSnapshotTables, reportSnapshotFigures}
	tabular := []string{reportSnapshotFacts, reportSnapshotTables}
	card := func(id, label string, fallback []string, viewKeys []string, accepts []string) reportBlockSpec {
		return reportBlockSpec{ID: reportBlockCardPrefix + id, Label: label, Kind: reportBlockKindCard, SectionFallback: fallback, ViewKeys: viewKeys, Accepts: accepts}
	}
	sections := func(ids ...string) []string { return ids }
	timeline := []string{reportViewWindow, reportViewTransactions, reportViewGraphs}

	kpi := card("kpi_scorecard", "KPI scorecard", sections("technical_overview"), []string{reportViewMode}, tabular)
	kpi.FallbackByProfile = map[string][]string{"executive": sections("executive_overview")}
	kpi.Modes = []string{"overall", "group", "transaction"}
	groups := card("group_breakdown", "Group breakdown", sections("actions"), []string{reportViewMode, reportViewSort}, tabular)
	groups.FallbackByMode = map[string][]string{"stages": nil}
	groups.Modes = []string{"groups", "stages"}
	scalability := card("scalability", "Scalability curve", sections(reportSectionScalability), []string{reportViewMode}, all)
	scalability.Modes = []string{"chart", "table"}
	// The dashboard-only cards with a server rendering (owner decision
	// 2026-12-07, open decision 4): report_sections_series.go.
	distribution := card("latency_distribution", "Latency distribution", sections(reportSectionLatencyDistribution), []string{reportViewMode, reportViewWindow, reportViewTransactions}, all)
	distribution.Modes = []string{"histogram", "curve", "heatmap"}
	sut := card("system_under_test", "System under test", sections("dashboard_panels"), nil, all)
	sut.Caveat = reportSystemUnderTestCaveat
	findings := card("findings", "Findings", sections(reportSectionInsights, "root_cause"), []string{reportViewFilter}, tabular)
	findings.FallbackByProfile = map[string][]string{"executive": sections(reportSectionInsights, "risk_summary")}

	return []reportBlockSpec{
		kpi,
		card("timeline", "Synchronized timeline", sections("graphs"), timeline, all),
		card("sla_scoreboard", "SLA scoreboard", sections("sla_detail"), []string{reportViewSort, reportViewFilter, reportViewTransactions}, tabular),
		groups,
		card("time_anatomy", "Time anatomy", sections("time_anatomy"), []string{reportViewTransactions}, all),
		card("network_phases", "Network phases", sections("network_phases"), []string{reportViewWindow}, all),
		card("resource_peaks", "Resource peaks", sections("resources"), nil, tabular),
		card("error_patterns", "Error patterns", sections("errors"), []string{reportViewSort, reportViewFilter}, tabular),
		findings,
		card("root_cause", "Root-cause analysis", sections("rca"), nil, tabular),
		card("soap_breakdown", "SOAP breakdown", sections("soap"), nil, all),
		card("llm", "LLM inference performance", sections("llm_performance"), nil, all),
		card("browser", "Browser metrics", sections("browser"), nil, all),
		card("browser_findings", "Browser findings", sections("browser_findings"), nil, tabular),
		card("interaction_map", "Interaction patterns", sections("interaction_map"), nil, all),
		card("journey_risk", "Journey risk", sections("journey_risk"), nil, tabular),
		card("device_experience", "Device experience", sections(reportSectionDeviceExperience), nil, all),
		card("imported_dashboards", "Imported dashboards", sections("dashboard_panels"), nil, all),
		card("planned_observed_load", "Planned and observed load", sections("test_setup"), nil, all),
		card("setup", "Test setup", sections("test_setup"), nil, tabular),
		card("load_impact", "Load impact", sections(reportSectionLoadImpact), []string{reportViewWindow}, all),
		card("goal_attainment", "Target vs. achieved throughput", sections(reportSectionGoalAttainment), []string{reportViewWindow}, all),
		card("exemplars", "Trace exemplars", nil, []string{reportViewFilter, reportViewTransactions}, tabular),
		card("iteration_replay", "Iteration replay", nil, nil, all),
		card("sla_margin", "SLA margin", sections("sla_detail"), []string{reportViewTransactions, reportViewSort}, all),
		card("run_shape", "Run shape", sections("graphs"), []string{reportViewWindow}, all),
		scalability,
		distribution,
		card("anatomy_stack", "Stacked time anatomy", sections("time_anatomy"), []string{reportViewTransactions}, all),
		card("connection", "Connections", sections("network_phases"), nil, all),
		card("payload", "Payload", sections("soap"), nil, all),
		card("exemplar_scatter", "Exemplar scatter", nil, []string{reportViewWindow, reportViewTransactions, reportViewFilter}, all),
		// Section timelines: the server's graphs draw the error-rate lane; the
		// phase and infrastructure lanes have their own server sections. Each
		// honours the card's window.
		card("phases_timeline", "Network phases over time", sections(reportSectionPhasesTimeline), []string{reportViewWindow, reportViewTransactions}, all),
		card("errors_timeline", "Errors over time", sections("graphs"), []string{reportViewWindow}, all),
		card("infrastructure_timeline", "Infrastructure over time", sections(reportSectionInfrastructure), []string{reportViewWindow, reportViewGraphs}, all),
		card("errors_state", "Errors", sections("errors"), nil, []string{reportSnapshotFacts}),
		sut,
		card("targets", "Targets", sections(reportSectionTargets), nil, tabular),
	}
}

var (
	reportBlockCatalogOnce  sync.Once
	reportBlockCatalogCache []reportBlockSpec
	reportBlockCatalogIndex map[string]reportBlockSpec
)

func loadReportBlockCatalog() {
	serverOnly := reportSectionSet(reportServerOnlySections)
	ids := make([]string, 0, len(reportSectionRegistry))
	for id := range reportSectionRegistry {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	blocks := make([]reportBlockSpec, 0, len(ids)+48)
	for _, id := range ids {
		_, only := serverOnly[id]
		blocks = append(blocks, reportBlockSpec{
			ID:         reportBlockSectionPrefix + id,
			Label:      reportSectionTitle(id),
			Kind:       reportBlockKindSection,
			ServerOnly: only,
		})
	}
	blocks = append(blocks, reportCardBlocks()...)
	index := make(map[string]reportBlockSpec, len(blocks))
	for _, block := range blocks {
		index[block.ID] = block
	}
	reportBlockCatalogCache = blocks
	reportBlockCatalogIndex = index
}

// reportBlockCatalog returns every report block: the section blocks, derived
// from reportSectionRegistry in id order so the two cannot disagree, then the
// card blocks. Callers must not modify the result.
func reportBlockCatalog() []reportBlockSpec {
	reportBlockCatalogOnce.Do(loadReportBlockCatalog)
	return reportBlockCatalogCache
}

// lookupReportBlock finds a block by catalog id ("section.verdict",
// "card.timeline"). A card's fallback for a base profile comes from
// fallbackSections.
func lookupReportBlock(id string) (reportBlockSpec, bool) {
	reportBlockCatalogOnce.Do(loadReportBlockCatalog)
	block, ok := reportBlockCatalogIndex[id]
	return block, ok
}

// reportBlockCatalogVersion identifies the catalog's content: the first
// twelve hex digits of the SHA-256 of every block's id, label, kind,
// server-only flag, fallbacks (default, per profile, per mode), whether it
// states a caveat, view keys, modes and accepted parts. It changes whenever
// anything a client reads from the catalog changes, so a client can tell its
// generated catalog is stale.
func reportBlockCatalogVersion() string {
	reportBlockCatalogVersionOnce.Do(func() {
		type entry struct {
			ID                string              `json:"id"`
			Label             string              `json:"label"`
			Kind              string              `json:"kind"`
			ServerOnly        bool                `json:"server_only"`
			SectionFallback   []string            `json:"section_fallback"`
			FallbackByProfile map[string][]string `json:"fallback_by_profile"`
			FallbackByMode    map[string][]string `json:"fallback_by_mode"`
			Caveat            bool                `json:"caveat"`
			ViewKeys          []string            `json:"view_keys"`
			Modes             []string            `json:"modes"`
			Accepts           []string            `json:"accepts"`
		}
		entries := make([]entry, 0, len(reportBlockCatalog()))
		for _, block := range reportBlockCatalog() {
			entries = append(entries, entry{
				ID: block.ID, Label: block.Label, Kind: block.Kind, ServerOnly: block.ServerOnly,
				SectionFallback: block.SectionFallback, FallbackByProfile: block.FallbackByProfile, FallbackByMode: block.FallbackByMode,
				Caveat: block.Caveat != nil, ViewKeys: block.ViewKeys, Modes: block.Modes, Accepts: block.Accepts,
			})
		}
		data, _ := json.Marshal(entries)
		sum := sha256.Sum256(data)
		reportBlockCatalogVersionValue = hex.EncodeToString(sum[:])[:12]
	})
	return reportBlockCatalogVersionValue
}

var (
	reportBlockCatalogVersionOnce  sync.Once
	reportBlockCatalogVersionValue string
)
