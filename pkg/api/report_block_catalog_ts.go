package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ReportBlockCatalogTSPath is where cmd/reportcatalog writes the dashboard's
// report block catalog, relative to the repository root.
const ReportBlockCatalogTSPath = "dashboard/src/types/generated/reportBlockCatalog.ts"

// reportMetricVocabularyEntry is one metric's label and unit, as the
// dashboard's runReport/metricVocabulary.ts names them.
type reportMetricVocabularyEntry struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Unit  string `json:"unit"`
}

// reportMetricVocabulary is the closed metric set every protocol shares
// (PT1.7), seeded from the dashboard's vocabulary; EX5.2 moves the dashboard
// onto the generated copy.
var reportMetricVocabulary = []reportMetricVocabularyEntry{
	{"throughput", "Throughput", "/s"},
	{"throughputPeak", "Peak throughput", "/s"},
	{"throughputAverage", "Run average throughput", "/s"},
	{"throughputTarget", "Throughput target", "/s"},
	{"avgResponseTime", "Avg response time", "ms"},
	{"p50", "P50 response time", "ms"},
	{"p90", "P90 response time", "ms"},
	{"p95", "P95 response time", "ms"},
	{"p99", "P99 response time", "ms"},
	{"count", "Count", ""},
	{"errorRate", "Error rate", "%"},
	{"vusers", "VUsers", ""},
	{"vusersPeak", "Peak VUsers", ""},
	{"vusersConfigured", "Configured VUsers", ""},
}

// reportSLAStatusVocabularyEntry is one SLA status (PT1.8, EX5.2): its
// stable key, the kind it is sorted and filtered by, its label, and the
// detail template the label takes when the observed value is known.
type reportSLAStatusVocabularyEntry struct {
	// Status is the stable key exports carry beside the label
	// (result_status); a kind's base status is the kind itself.
	Status string `json:"status"`
	Kind   string `json:"kind"`
	// Label is the status's words; a base status's label is also the
	// filter's word for its kind.
	Label string `json:"label"`
	// Detail, when set, is the label with the observed value: "{pct}" is
	// the observed value as a whole percentage of the limit.
	Detail string `json:"detail,omitempty"`
}

// SLA statuses beyond the kinds' base statuses.
const (
	slaRowStatusFailErrorRate = "fail_error_rate"
	slaRowStatusWarningOnly   = "warn_warning_only"
)

// reportSLAStatusVocabulary is the one SLA status vocabulary, worst first
// (the scoreboard's default order). The page and every export read it: the
// server through reportSLAStatusLabel, the dashboard through the generated
// catalog.
var reportSLAStatusVocabulary = []reportSLAStatusVocabularyEntry{
	{Status: slaRowKindFail, Kind: slaRowKindFail, Label: "Fail"},
	{Status: slaRowStatusFailErrorRate, Kind: slaRowKindFail, Label: "Fail — error rate"},
	{Status: slaRowKindWarn, Kind: slaRowKindWarn, Label: "Pass — near limit", Detail: "Pass — near limit ({pct}%)"},
	{Status: slaRowStatusWarningOnly, Kind: slaRowKindWarn, Label: "Missed — warning only"},
	{Status: slaRowKindPass, Kind: slaRowKindPass, Label: "Pass"},
	{Status: slaRowKindNotTimed, Kind: slaRowKindNotTimed, Label: slaRowLabelNotTimed},
	{Status: slaRowKindNotObserved, Kind: slaRowKindNotObserved, Label: slaRowLabelNotObserved},
	{Status: slaRowKindNoSLA, Kind: slaRowKindNoSLA, Label: slaRowLabelNoSLA},
}

// reportSLAStatusLabel is a status's label from the vocabulary: its detail
// with the observed percentage when it has one and pct is known, else its
// label. An unknown status reads as its kind's base label, else "No SLA".
func reportSLAStatusLabel(status string, pct *float64) string {
	for _, entry := range reportSLAStatusVocabulary {
		if entry.Status != status {
			continue
		}
		if entry.Detail != "" && pct != nil && !math.IsNaN(*pct) && !math.IsInf(*pct, 0) {
			return strings.ReplaceAll(entry.Detail, "{pct}", strconv.FormatFloat(math.Round(*pct), 'f', 0, 64))
		}
		return entry.Label
	}
	return slaRowLabelNoSLA
}

// reportSLAStatusKind is the kind a status sorts and filters by.
func reportSLAStatusKind(status string) string {
	for _, entry := range reportSLAStatusVocabulary {
		if entry.Status == status {
			return entry.Kind
		}
	}
	return slaRowKindNoSLA
}

// reportTimeRule is the one rule for how the Run Results page shows a run's
// times (runReport/metricVocabulary.ts reportTime).
type reportTimeRuleSpec struct {
	Cell        string `json:"cell"`
	Axis        string `json:"axis"`
	AxisClock   string `json:"axis_clock"`
	Hover       string `json:"hover"`
	ZoneNote    string `json:"zone_note"`
	Placeholder string `json:"placeholder"`
}

var reportTimeRule = reportTimeRuleSpec{
	Cell:        "viewer_local_datetime",
	Axis:        "elapsed_from_run_start",
	AxisClock:   "viewer_local_time_of_day",
	Hover:       "elapsed_and_utc_iso8601",
	ZoneNote:    "card_header",
	Placeholder: "—",
}

// reportBlockCatalogTSEntry is one block as the dashboard reads it.
type reportBlockCatalogTSEntry struct {
	ID                string              `json:"id"`
	Label             string              `json:"label"`
	Kind              string              `json:"kind"`
	ServerOnly        bool                `json:"serverOnly"`
	SectionFallback   []string            `json:"sectionFallback"`
	FallbackByProfile map[string][]string `json:"fallbackByProfile,omitempty"`
	FallbackByMode    map[string][]string `json:"fallbackByMode,omitempty"`
	ViewKeys          []string            `json:"viewKeys"`
	Modes             []string            `json:"modes,omitempty"`
	Caveat            bool                `json:"caveat,omitempty"`
	Accepts           []string            `json:"accepts"`
}

func nonNilFallbacks(values map[string][]string) map[string][]string {
	if values == nil {
		return nil
	}
	out := make(map[string][]string, len(values))
	for key, sections := range values {
		out[key] = nonNilStrings(sections)
	}
	return out
}

// GenerateReportBlockCatalogTS renders the dashboard's report block catalog:
// the block list, a ReportBlockId union and the shared vocabularies. The
// output is deterministic (catalog order, sorted map keys, no timestamps), so
// the freshness test is stable.
func GenerateReportBlockCatalogTS() ([]byte, error) {
	blocks := reportBlockCatalog()
	entries := make([]reportBlockCatalogTSEntry, 0, len(blocks))
	for _, block := range blocks {
		entries = append(entries, reportBlockCatalogTSEntry{
			ID:                block.ID,
			Label:             block.Label,
			Kind:              block.Kind,
			ServerOnly:        block.ServerOnly,
			SectionFallback:   nonNilStrings(block.SectionFallback),
			FallbackByProfile: nonNilFallbacks(block.FallbackByProfile),
			FallbackByMode:    nonNilFallbacks(block.FallbackByMode),
			ViewKeys:          nonNilStrings(block.ViewKeys),
			Modes:             block.Modes,
			Caveat:            block.Caveat != nil,
			Accepts:           nonNilStrings(block.Accepts),
		})
	}
	marshal := func(value any) (string, error) {
		data, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
	var out bytes.Buffer
	out.WriteString("// Code generated by cmd/reportcatalog from pkg/api/report_block_catalog.go; DO NOT EDIT.\n")
	out.WriteString("// Regenerate with `go generate ./pkg/api` (or `go run ./cmd/reportcatalog`).\n\n")
	out.WriteString("export type ReportBlockKind = 'section' | 'card'\n")
	out.WriteString("export type ReportBlockViewKey = 'window' | 'transactions' | 'graphs' | 'sort' | 'filter' | 'mode'\n")
	out.WriteString("export type ReportSnapshotPart = 'facts' | 'tables' | 'figures'\n\n")
	out.WriteString("export interface ReportBlockCatalogEntry {\n")
	out.WriteString("  id: string\n  label: string\n  kind: ReportBlockKind\n  /** Renders from the archive only; a snapshot addressed to it is refused. */\n  serverOnly: boolean\n")
	out.WriteString("  /** A card's server sections without a snapshot; empty means not captured. */\n  sectionFallback: readonly string[]\n")
	out.WriteString("  /** Fallbacks for base profiles where they differ. */\n  fallbackByProfile?: Readonly<Record<string, readonly string[]>>\n")
	out.WriteString("  /** Fallbacks for view modes; an empty list means the mode is not captured. */\n  fallbackByMode?: Readonly<Record<string, readonly string[]>>\n")
	out.WriteString("  viewKeys: readonly ReportBlockViewKey[]\n  /** The view.mode values the block knows. */\n  modes?: readonly string[]\n")
	out.WriteString("  /** Without a snapshot, states a caveat sentence when its fallback does not apply. */\n  caveat?: boolean\n  accepts: readonly ReportSnapshotPart[]\n}\n\n")
	fmt.Fprintf(&out, "export const REPORT_BLOCK_CATALOG_VERSION = %q\n\n", reportBlockCatalogVersion())
	out.WriteString("export const REPORT_BLOCK_CATALOG = [\n")
	for _, entry := range entries {
		line, err := marshal(entry)
		if err != nil {
			return nil, err
		}
		out.WriteString("  " + line + ",\n")
	}
	out.WriteString("] as const satisfies readonly ReportBlockCatalogEntry[]\n\n")
	out.WriteString("export type ReportBlockId = typeof REPORT_BLOCK_CATALOG[number]['id']\n\n")

	out.WriteString("/** Metric labels and units (runReport/metricVocabulary.ts), seeded for EX5. */\n")
	out.WriteString("export const REPORT_METRIC_VOCABULARY = [\n")
	for _, metric := range reportMetricVocabulary {
		line, err := marshal(metric)
		if err != nil {
			return nil, err
		}
		out.WriteString("  " + line + ",\n")
	}
	out.WriteString("] as const\n\n")

	out.WriteString("/** SLA statuses, worst first (PT1.8, EX5.2): stable key, kind, label, and the detail label where \"{pct}\" is the observed value as a whole percentage of the limit. */\n")
	out.WriteString("export const REPORT_SLA_STATUS_VOCABULARY = [\n")
	for _, status := range reportSLAStatusVocabulary {
		line, err := marshal(status)
		if err != nil {
			return nil, err
		}
		out.WriteString("  " + line + ",\n")
	}
	out.WriteString("] as const\n\n")

	rule, err := marshal(reportTimeRule)
	if err != nil {
		return nil, err
	}
	out.WriteString("/** How a run's times are shown (runReport/metricVocabulary.ts reportTime). */\n")
	out.WriteString("export const REPORT_TIME_RULE = " + rule + " as const\n")
	return out.Bytes(), nil
}
