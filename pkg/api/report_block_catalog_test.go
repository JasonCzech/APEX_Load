package api

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

// TestReportBlockCatalogCoversSectionRegistry: every registry section has
// exactly one section block, labelled as the section is titled.
func TestReportBlockCatalogCoversSectionRegistry(t *testing.T) {
	counts := map[string]int{}
	for _, block := range reportBlockCatalog() {
		if block.Kind != reportBlockKindSection {
			continue
		}
		id := strings.TrimPrefix(block.ID, reportBlockSectionPrefix)
		if _, ok := reportSectionRegistry[id]; !ok {
			t.Errorf("section block %s has no registry entry", block.ID)
		}
		if block.Label != reportSectionTitle(id) {
			t.Errorf("section block %s label %q, want %q", block.ID, block.Label, reportSectionTitle(id))
		}
		counts[id]++
	}
	for id := range reportSectionRegistry {
		if counts[id] != 1 {
			t.Errorf("registry section %q has %d blocks, want 1", id, counts[id])
		}
	}
}

// TestReportBlockCatalogFallbacksAreRegistered: every fallback names a
// registry section, and the ids are unique, prefixed by kind and labelled.
func TestReportBlockCatalogFallbacksAreRegistered(t *testing.T) {
	seen := map[string]bool{}
	for _, block := range reportBlockCatalog() {
		if seen[block.ID] {
			t.Errorf("block id %s is used twice", block.ID)
		}
		seen[block.ID] = true
		if !strings.HasPrefix(block.ID, block.Kind+".") {
			t.Errorf("block %s is not prefixed by its kind %q", block.ID, block.Kind)
		}
		if strings.TrimSpace(block.Label) == "" {
			t.Errorf("block %s has no label", block.ID)
		}
		if got, ok := lookupReportBlock(block.ID); !ok || got.ID != block.ID {
			t.Errorf("lookupReportBlock(%s) = %v, %v", block.ID, got.ID, ok)
		}
		fallbacks := [][]string{block.SectionFallback}
		for _, sections := range block.FallbackByProfile {
			fallbacks = append(fallbacks, sections)
		}
		for _, sections := range block.FallbackByMode {
			fallbacks = append(fallbacks, sections)
		}
		for _, sections := range fallbacks {
			for _, id := range sections {
				if _, ok := reportSectionRegistry[id]; !ok {
					t.Errorf("block %s falls back to unregistered section %q", block.ID, id)
				}
			}
		}
		if block.Kind == reportBlockKindSection && (len(block.SectionFallback) > 0 || len(block.ViewKeys) > 0 || len(block.Accepts) > 0) {
			t.Errorf("section block %s declares card-only fields", block.ID)
		}
		for _, key := range block.ViewKeys {
			if !slices.Contains([]string{reportViewWindow, reportViewTransactions, reportViewGraphs, reportViewSort, reportViewFilter, reportViewMode}, key) {
				t.Errorf("block %s honours unknown view key %q", block.ID, key)
			}
		}
		for _, part := range block.Accepts {
			if !slices.Contains([]string{reportSnapshotFacts, reportSnapshotTables, reportSnapshotFigures}, part) {
				t.Errorf("block %s accepts unknown snapshot part %q", block.ID, part)
			}
		}
	}
	if _, ok := lookupReportBlock("card.does_not_exist"); ok {
		t.Fatal("an unknown block resolved")
	}
}

// TestReportBlockCatalogServerOnlyMatchesSpec: the server-only set is the
// export track's §1.4 list, the three computed sections included.
func TestReportBlockCatalogServerOnlyMatchesSpec(t *testing.T) {
	want := []string{
		"section.verdict", "section.official_outcome", "section.sla_rollup", "section.signoff", "section.recommendations",
		"section.baseline_comparison", "section.release_trend",
		"section.telemetry_acceptance", "section.completeness", "section.schema_compatibility", "section.change_attribution", "section.controller_failover",
		"section.audit_identity", "section.authorization", "section.governance", "section.provenance", "section.evidence_tiers", "section.artifact_integrity", "section.report_authorship",
		"section.insights", "section.scalability", "section.targets",
	}
	var got []string
	for _, block := range reportBlockCatalog() {
		if block.ServerOnly {
			got = append(got, block.ID)
		}
	}
	sort.Strings(want)
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("server-only blocks = %v\nwant %v", got, want)
	}
}

// TestReportBlockCatalogCardFallbacks pins the §1.6 fallbacks that depend on
// the base profile or the view mode, and the cards with no server rendering.
func TestReportBlockCatalogCardFallbacks(t *testing.T) {
	cases := []struct {
		block, profile, mode string
		want                 []string
	}{
		{"card.kpi_scorecard", "executive", "", []string{"executive_overview"}},
		{"card.kpi_scorecard", "engineer", "", []string{"technical_overview"}},
		{"card.findings", "executive", "", []string{"insights", "risk_summary"}},
		{"card.findings", "engineer", "", []string{"insights", "root_cause"}},
		{"card.group_breakdown", "engineer", "groups", []string{"actions"}},
		{"card.group_breakdown", "engineer", "stages", nil},
		{"card.timeline", "audit", "", []string{"graphs"}},
		{"card.scalability", "engineer", "", []string{"scalability"}},
		{"card.targets", "engineer", "", []string{"targets"}},
		{"card.latency_distribution", "engineer", "", nil},
		{"card.exemplar_scatter", "engineer", "", nil},
		{"card.phases_timeline", "engineer", "", nil},
		{"card.infrastructure_timeline", "engineer", "", nil},
		{"card.errors_timeline", "engineer", "", []string{"graphs"}},
		{"section.verdict", "engineer", "", []string{"verdict"}},
	}
	for _, test := range cases {
		spec, ok := lookupReportBlock(test.block)
		if !ok {
			t.Fatalf("%s is not in the catalog", test.block)
		}
		if got := spec.fallbackSections(test.profile, test.mode); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s (%s, %q) falls back to %v, want %v", test.block, test.profile, test.mode, got, test.want)
		}
	}
}

func TestReportBlockCatalogVersionIsStable(t *testing.T) {
	version := reportBlockCatalogVersion()
	if len(version) != 12 || strings.Trim(version, "0123456789abcdef") != "" {
		t.Fatalf("catalog version %q is not 12 hex digits", version)
	}
	if reportBlockCatalogVersion() != version {
		t.Fatal("catalog version changed between calls")
	}
}

// TestReportBlockCatalogTSIsFresh: the committed dashboard catalog equals a
// fresh render (pattern: TestGeneratedConfigCatalogTSIsFresh).
func TestReportBlockCatalogTSIsFresh(t *testing.T) {
	generated, err := GenerateReportBlockCatalogTS()
	if err != nil {
		t.Fatal(err)
	}
	again, err := GenerateReportBlockCatalogTS()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(generated, again) {
		t.Fatal("the generated catalog is not deterministic")
	}
	committed, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(ReportBlockCatalogTSPath)))
	if err != nil {
		t.Fatalf("read committed report block catalog: %v (run `go run ./cmd/reportcatalog`)", err)
	}
	if !bytes.Equal(generated, committed) {
		t.Fatalf("%s is stale — run `go run ./cmd/reportcatalog`", ReportBlockCatalogTSPath)
	}
	text := string(generated)
	for _, block := range reportBlockCatalog() {
		if !strings.Contains(text, `{"id":"`+block.ID+`","label":`) {
			t.Errorf("block %s missing from the generated catalog", block.ID)
		}
	}
}
