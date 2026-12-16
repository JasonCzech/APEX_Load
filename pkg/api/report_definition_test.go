package api

import (
	"reflect"
	"strings"
	"testing"
)

// TestBuiltinReportDefinitionsMatchProfiles: each built-in definition's blocks
// are its profile's sections, in the order the renderers draw them.
func TestBuiltinReportDefinitionsMatchProfiles(t *testing.T) {
	definitions := builtinReportDefinitions()
	profiles := buildRunArchiveReportProfiles()
	if len(definitions) != len(profiles) {
		t.Fatalf("%d built-in definitions for %d profiles", len(definitions), len(profiles))
	}
	for index, profile := range profiles {
		def := definitions[index]
		if def.ID != "builtin:"+profile.ID || def.BaseProfile != profile.ID || def.Name != profile.Label || def.SchemaVersion != reportDefinitionSchemaVersion {
			t.Fatalf("definition %+v does not describe profile %s", def, profile.ID)
		}
		var want, got []string
		for _, section := range reportSectionsForProfile(profile) {
			want = append(want, "section."+section.ID)
		}
		for _, block := range def.Blocks {
			got = append(got, block.Block)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s blocks = %v\nwant %v", def.ID, got, want)
		}
		normalized, err := normalizeReportDefinitionShape(def)
		if err != nil {
			t.Fatalf("%s does not normalize: %v", def.ID, err)
		}
		// A client cannot write into the reserved built-in namespace.
		if _, err := normalizeReportDefinition(def); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Fatalf("%s was accepted for writing: %v", def.ID, err)
		}
		if !reflect.DeepEqual(normalized, def) {
			t.Fatalf("%s changed under normalization", def.ID)
		}
		looked, ok := lookupBuiltinReportDefinition(" BUILTIN:" + strings.ToUpper(profile.ID) + " ")
		if !ok || looked.ID != def.ID {
			t.Fatalf("lookup of %s = %v, %v", def.ID, looked.ID, ok)
		}
	}
	if _, ok := lookupBuiltinReportDefinition("engineer"); ok {
		t.Fatal("a profile id resolved as a definition id")
	}
	if _, ok := lookupBuiltinReportDefinition("builtin:nope"); ok {
		t.Fatal("an unknown built-in resolved")
	}
}

func validReportDefinitionForTest() ReportDefinition {
	return ReportDefinition{
		ID:          "def-1",
		Name:        "Release review",
		BaseProfile: "engineer",
		Blocks: []ReportBlockRef{
			{ID: "b1", Block: "section.verdict"},
			{ID: "b2", Block: "card.timeline", View: &ReportBlockView{Window: &ReportViewWindow{Mode: "absolute", FromMs: 1000, ToMs: 5000}, Graphs: []string{"p95"}}},
			{ID: "b3", Block: "card.sla_scoreboard", View: &ReportBlockView{Sort: &ReportViewSort{Key: "p95_ms", Dir: "desc"}, Filter: "fail"}},
		},
	}
}

func TestNormalizeReportDefinitionAcceptsAndTrims(t *testing.T) {
	def := validReportDefinitionForTest()
	def.Name = "  Release review  "
	def.BaseProfile = " Engineer "
	def.Population = "transaction"
	def.Blocks[1].Title = "  Outcome "
	// Whitespace-only values are unset: no key check, and the view is dropped.
	def.Blocks[0].View = &ReportBlockView{Filter: "  ", Mode: " "}
	def.Blocks = append(def.Blocks, ReportBlockRef{ID: "b4", Block: "card.latency_distribution", View: &ReportBlockView{Mode: " heatmap "}})
	def.Auto = &ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"PDF", "pdf", "html"}}
	out, err := normalizeReportDefinition(def)
	if err != nil {
		t.Fatal(err)
	}
	if out.SchemaVersion != reportDefinitionSchemaVersion || out.Name != "Release review" || out.BaseProfile != "engineer" || out.Blocks[1].Title != "Outcome" {
		t.Fatalf("not trimmed: %+v", out)
	}
	if out.Blocks[0].View != nil {
		t.Fatal("an empty view was kept")
	}
	if out.Blocks[3].View.Mode != "heatmap" {
		t.Fatalf("mode = %q", out.Blocks[3].View.Mode)
	}
	if out.Blocks[2].View.Sort.Dir != "desc" || out.Blocks[1].View.Window.Mode != "absolute" {
		t.Fatalf("views changed: %+v %+v", out.Blocks[1].View, out.Blocks[2].View)
	}
	if !reflect.DeepEqual(out.Auto.Formats, []string{"pdf", "html"}) {
		t.Fatalf("auto formats = %v", out.Auto.Formats)
	}
}

// TestNormalizeReportDefinitionRejects: one invalid shape per rule.
func TestNormalizeReportDefinitionRejects(t *testing.T) {
	tooManyBlocks := make([]ReportBlockRef, maxReportDefinitionBlocks+1)
	for index := range tooManyBlocks {
		tooManyBlocks[index] = ReportBlockRef{ID: "b" + strings.Repeat("x", index+1), Block: "section.verdict"}
	}
	cases := []struct {
		name   string
		mutate func(*ReportDefinition)
		want   string
	}{
		{"future schema", func(d *ReportDefinition) { d.SchemaVersion = 3 }, "schema_version"},
		{"no name", func(d *ReportDefinition) { d.Name = "  " }, "name is required"},
		{"long name", func(d *ReportDefinition) { d.Name = strings.Repeat("n", maxReportDefinitionNameBytes+1) }, "name is"},
		{"unknown base profile", func(d *ReportDefinition) { d.BaseProfile = "marketing" }, "base_profile"},
		{"empty base profile", func(d *ReportDefinition) { d.BaseProfile = "" }, "base_profile"},
		{"unknown population", func(d *ReportDefinition) { d.Population = "everything" }, "population"},
		{"no blocks", func(d *ReportDefinition) { d.Blocks = nil }, "at least one block"},
		{"too many blocks", func(d *ReportDefinition) { d.Blocks = tooManyBlocks }, "at most 40 blocks"},
		{"duplicate ref id", func(d *ReportDefinition) { d.Blocks[1].ID = "b1" }, "used twice"},
		{"empty ref id", func(d *ReportDefinition) { d.Blocks[1].ID = " " }, "id is required"},
		{"unknown block", func(d *ReportDefinition) { d.Blocks[1].Block = "card.from_the_future" }, "not in the report block catalog"},
		{"long title", func(d *ReportDefinition) { d.Blocks[0].Title = strings.Repeat("t", maxReportBlockTitleBytes+1) }, "title is"},
		{"long note", func(d *ReportDefinition) { d.Blocks[0].Note = strings.Repeat("n", maxReportBlockNoteBytes+1) }, "note is"},
		{"invalid utf-8", func(d *ReportDefinition) { d.Blocks[0].Note = "\xff" }, "UTF-8"},
		{"view key the block does not honour", func(d *ReportDefinition) { d.Blocks[0].View = &ReportBlockView{Mode: "2d"} }, "not honoured"},
		{"view key a card does not honour", func(d *ReportDefinition) { d.Blocks[2].View.Window = &ReportViewWindow{Mode: "full"} }, "not honoured"},
		{"absolute window backwards", func(d *ReportDefinition) {
			d.Blocks[1].View.Window = &ReportViewWindow{Mode: "absolute", FromMs: 5000, ToMs: 5000}
		}, "from_ms < to_ms"},
		{"absolute window negative", func(d *ReportDefinition) {
			d.Blocks[1].View.Window = &ReportViewWindow{Mode: "absolute", FromMs: -1, ToMs: 5}
		}, "from_ms < to_ms"},
		{"bounds on a relative window", func(d *ReportDefinition) { d.Blocks[1].View.Window = &ReportViewWindow{Mode: "steady", ToMs: 5} }, "absolute mode"},
		{"unknown window mode", func(d *ReportDefinition) { d.Blocks[1].View.Window = &ReportViewWindow{Mode: "peak"} }, "full, steady or absolute"},
		{"sort without key", func(d *ReportDefinition) { d.Blocks[2].View.Sort = &ReportViewSort{Dir: "asc"} }, "sort key is required"},
		{"sort direction", func(d *ReportDefinition) { d.Blocks[2].View.Sort = &ReportViewSort{Key: "p95", Dir: "up"} }, "asc or desc"},
		{"empty graph entry", func(d *ReportDefinition) { d.Blocks[1].View.Graphs = []string{"p95", " "} }, "empty entry"},
		{"auto format", func(d *ReportDefinition) { d.Auto = &ReportDefinitionAuto{Formats: []string{"xlsx"}} }, "auto.formats"},
		{"empty id", func(d *ReportDefinition) { d.ID = "  " }, "id is required"},
		{"reserved id", func(d *ReportDefinition) { d.ID = "Builtin:mine" }, "reserved"},
		{"every block hidden", func(d *ReportDefinition) {
			for index := range d.Blocks {
				d.Blocks[index].Hidden = true
			}
		}, "at least one visible block"},
		{"unknown mode", func(d *ReportDefinition) {
			d.Blocks[1] = ReportBlockRef{ID: "b2", Block: "card.group_breakdown", View: &ReportBlockView{Mode: "2d"}}
		}, "modes"},
		{"mode on a block without modes", func(d *ReportDefinition) {
			d.Blocks[1] = ReportBlockRef{ID: "b2", Block: "card.findings", View: &ReportBlockView{Mode: "groups"}}
		}, "not honoured"},
		{"over the stored cap", func(d *ReportDefinition) {
			transactions := make([]string, maxReportViewListEntries)
			for index := range transactions {
				transactions[index] = strings.Repeat("t", maxReportViewEntryBytes)
			}
			for index := range 3 {
				d.Blocks = append(d.Blocks, ReportBlockRef{ID: "big" + strings.Repeat("x", index+1), Block: "card.timeline", View: &ReportBlockView{Transactions: transactions}})
			}
		}, "the limit is 262144"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			def := validReportDefinitionForTest()
			test.mutate(&def)
			_, err := normalizeReportDefinition(def)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want one containing %q", err, test.want)
			}
		})
	}
}

// EX5: a version 1 definition (a draft or template saved before EX5) that
// names "transaction" was built from the page's collapsed Transactions, so it
// asks for script transactions; version 2 reads "transaction" as every row.
func TestReportDefinitionPopulationFollowsSchemaVersion(t *testing.T) {
	collapsible := &RunArchiveReport{MetricPopulations: map[string]ArchiveMetricPopulation{"transaction": {ScriptOnly: &ArchiveScriptOnlyPopulation{}}}}
	plain := &RunArchiveReport{MetricPopulations: map[string]ArchiveMetricPopulation{"transaction": {}}}
	v1 := validReportDefinitionForTest()
	v1.SchemaVersion, v1.Population = reportDefinitionSchemaVersionV1, "transaction"
	// Read: a stored version 1 definition keeps its version.
	stored, err := normalizeReportDefinitionShape(v1)
	if err != nil || stored.SchemaVersion != reportDefinitionSchemaVersionV1 {
		t.Fatalf("a stored version 1 definition must keep its version: %+v %v", stored, err)
	}
	// Write: a new save must use version 2.
	if _, err := normalizeReportDefinition(v1); err == nil || !strings.Contains(err.Error(), "read only") {
		t.Fatalf("a version 1 save was accepted: %v", err)
	}
	for _, tc := range []struct {
		version    int
		population string
		report     *RunArchiveReport
		want       string
	}{
		{reportDefinitionSchemaVersionV1, "transaction", collapsible, "script"},
		{reportDefinitionSchemaVersionV1, "transaction", plain, "transaction"},
		{reportDefinitionSchemaVersionV1, "action", collapsible, "action"},
		{reportDefinitionSchemaVersion, "transaction", collapsible, "transaction"},
		{reportDefinitionSchemaVersion, "script", collapsible, "script"},
	} {
		def := ReportDefinition{SchemaVersion: tc.version, Population: tc.population}
		if got := def.populationFor(tc.report); got != tc.want {
			t.Errorf("v%d %q = %q, want %q", tc.version, tc.population, got, tc.want)
		}
	}
	fresh := validReportDefinitionForTest()
	if out, err := normalizeReportDefinition(fresh); err != nil || out.SchemaVersion != reportDefinitionSchemaVersion {
		t.Fatalf("a new definition is written as version %d: %+v %v", reportDefinitionSchemaVersion, out, err)
	}
}

func TestReportDefinitionHeaderUnitAndKPIMode(t *testing.T) {
	def := validReportDefinitionForTest()
	def.HeaderUnit = "  Platform Engineering  "
	def.Blocks = append(def.Blocks, ReportBlockRef{
		ID:    "kpi1",
		Block: "card.kpi_scorecard",
		View:  &ReportBlockView{Mode: "group"},
	})
	normalized, err := normalizeReportDefinition(def)
	if err != nil {
		t.Fatalf("unexpected error normalizing trimmed header_unit and group kpi mode: %v", err)
	}
	if normalized.HeaderUnit != "Platform Engineering" {
		t.Fatalf("HeaderUnit = %q, want %q", normalized.HeaderUnit, "Platform Engineering")
	}

	for _, mode := range []string{"overall", "group", "transaction"} {
		candidate := validReportDefinitionForTest()
		candidate.Blocks = []ReportBlockRef{{ID: "k1", Block: "card.kpi_scorecard", View: &ReportBlockView{Mode: mode}}}
		if _, err := normalizeReportDefinition(candidate); err != nil {
			t.Fatalf("mode %q should be accepted: %v", mode, err)
		}
	}

	maxLen := validReportDefinitionForTest()
	maxLen.HeaderUnit = strings.Repeat("a", 128)
	if got, err := normalizeReportDefinition(maxLen); err != nil || len(got.HeaderUnit) != 128 {
		t.Fatalf("128-byte HeaderUnit rejected: len=%d err=%v", len(got.HeaderUnit), err)
	}

	invalidCases := []struct {
		name   string
		mutate func(*ReportDefinition)
		want   string
	}{
		{"over 128 bytes", func(d *ReportDefinition) { d.HeaderUnit = strings.Repeat("a", 129) }, "128"},
		{"control character", func(d *ReportDefinition) { d.HeaderUnit = "Platform\x00Eng" }, "control"},
		{"line separator", func(d *ReportDefinition) { d.HeaderUnit = "Platform\u2028Eng" }, "control"},
		{"non-character FFFE", func(d *ReportDefinition) { d.HeaderUnit = "Platform\ufffeEng" }, "control"},
		{"invalid utf8", func(d *ReportDefinition) { d.HeaderUnit = string([]byte{0xff, 0xfe}) }, "UTF-8"},
		{"invalid kpi mode", func(d *ReportDefinition) {
			d.Blocks = []ReportBlockRef{{ID: "k1", Block: "card.kpi_scorecard", View: &ReportBlockView{Mode: "region"}}}
		}, "mode"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := validReportDefinitionForTest()
			tc.mutate(&candidate)
			if _, err := normalizeReportDefinition(candidate); err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
