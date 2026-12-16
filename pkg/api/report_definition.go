package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Report definitions (export track §1.1): a saved view of the Run Results
// page as an ordered list of blocks over a base profile. The three built-in
// profiles are expressed as definitions; project templates join in EX4.
const (
	// Version 2 (EX5) reads population "transaction" as every named-transaction
	// row as recorded; a version 1 definition was saved from the page's
	// collapsed Transactions and meant script transactions (populationFor).
	reportDefinitionSchemaVersion   = 2
	reportDefinitionSchemaVersionV1 = 1
	reportDefinitionBuiltinPrefix   = "builtin:"

	maxReportDefinitionBlocks      = 40
	maxReportDefinitionIDBytes     = 128
	maxReportDefinitionNameBytes   = 512
	maxReportHeaderUnitBytes       = 128
	defaultReportHeaderUnit        = "Performance Engineering"
	maxReportBlockRefIDBytes       = 64
	maxReportDefinitionStoredBytes = 256 << 10
	maxReportBlockTitleBytes       = 512
	maxReportBlockNoteBytes        = 4 << 10
	maxReportViewListEntries       = 200
	maxReportViewEntryBytes        = 512
	maxReportViewTokenBytes        = 128
	reportViewWindowFull           = "full"
	reportViewWindowSteady         = "steady"
	reportViewWindowAbsolute       = "absolute"
	reportViewSortAscending        = "asc"
	reportViewSortDescending       = "desc"
	reportDefinitionAutoMaxFormats = 8
)

// ReportDefinition is a report's shape: the base profile that keys
// commentary, the verdict and annotations, an optional metric population, and
// the blocks in order.
type ReportDefinition struct {
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	// BaseProfile is executive, engineer or audit.
	BaseProfile string `json:"base_profile"`
	// Population is "" for the report default, or action, transaction or
	// unknown.
	Population string `json:"population"`
	// HeaderUnit replaces the default "Performance Engineering" label in the
	// report masthead ("APEX Load · <HeaderUnit>").
	HeaderUnit string                `json:"header_unit,omitempty"`
	Blocks     []ReportBlockRef      `json:"blocks"`
	Auto       *ReportDefinitionAuto `json:"auto,omitempty"`
}

// ReportDefinitionAuto is what to generate when a run ends (EX6.4).
type ReportDefinitionAuto struct {
	OnRunEnd   bool     `json:"on_run_end"`
	Formats    []string `json:"formats"`
	Confluence bool     `json:"confluence"`
}

// ReportBlockRef places one catalog block in a definition.
type ReportBlockRef struct {
	// ID is unique within the definition.
	ID string `json:"id"`
	// Block is a catalog id: "section.<registry id>" or "card.<card id>".
	Block string `json:"block"`
	// Title overrides the block's heading.
	Title string `json:"title,omitempty"`
	// Note is the analyst note printed under the block.
	Note   string           `json:"note,omitempty"`
	Hidden bool             `json:"hidden,omitempty"`
	View   *ReportBlockView `json:"view,omitempty"`
}

// ReportBlockView is the view state a card was captured in; every key is
// optional and a block honours only its catalog ViewKeys.
type ReportBlockView struct {
	Window       *ReportViewWindow `json:"window,omitempty"`
	Transactions []string          `json:"transactions,omitempty"`
	Graphs       []string          `json:"graphs,omitempty"`
	Sort         *ReportViewSort   `json:"sort,omitempty"`
	Filter       string            `json:"filter,omitempty"`
	Mode         string            `json:"mode,omitempty"`
}

// ReportViewWindow is the time window a card shows.
type ReportViewWindow struct {
	Mode   string `json:"mode"`
	FromMs int64  `json:"from_ms,omitempty"`
	ToMs   int64  `json:"to_ms,omitempty"`
}

// ReportViewSort is a table card's order.
type ReportViewSort struct {
	Key string `json:"key"`
	Dir string `json:"dir"`
}

// keys names the view keys the view sets.
func (view *ReportBlockView) keys() []string {
	if view == nil {
		return nil
	}
	var keys []string
	if view.Window != nil {
		keys = append(keys, reportViewWindow)
	}
	if view.Transactions != nil {
		keys = append(keys, reportViewTransactions)
	}
	if view.Graphs != nil {
		keys = append(keys, reportViewGraphs)
	}
	if view.Sort != nil {
		keys = append(keys, reportViewSort)
	}
	if view.Filter != "" {
		keys = append(keys, reportViewFilter)
	}
	if view.Mode != "" {
		keys = append(keys, reportViewMode)
	}
	return keys
}

// builtinReportDefinitions expresses the three built-in profiles as
// definitions: each profile's sections, in the order the renderers draw them,
// as section blocks. The profiles themselves are unchanged.
func builtinReportDefinitions() []ReportDefinition {
	profiles := buildRunArchiveReportProfiles()
	definitions := make([]ReportDefinition, 0, len(profiles))
	for _, profile := range profiles {
		sections := reportSectionsForProfile(profile)
		blocks := make([]ReportBlockRef, 0, len(sections))
		for index, section := range sections {
			blocks = append(blocks, ReportBlockRef{ID: "b" + strconv.Itoa(index+1), Block: reportBlockSectionPrefix + section.ID})
		}
		definitions = append(definitions, ReportDefinition{
			SchemaVersion: reportDefinitionSchemaVersion,
			ID:            reportDefinitionBuiltinPrefix + profile.ID,
			Name:          profile.Label,
			BaseProfile:   profile.ID,
			Blocks:        blocks,
		})
	}
	return definitions
}

// lookupBuiltinReportDefinition finds a built-in definition by id
// ("builtin:engineer").
func lookupBuiltinReportDefinition(id string) (ReportDefinition, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !strings.HasPrefix(id, reportDefinitionBuiltinPrefix) {
		return ReportDefinition{}, false
	}
	for _, definition := range builtinReportDefinitions() {
		if definition.ID == id {
			return definition, true
		}
	}
	return ReportDefinition{}, false
}

// reportBaseProfileKnown reports whether id names a built-in profile exactly
// (no default for an empty id).
func reportBaseProfileKnown(id string) bool {
	if strings.TrimSpace(id) == "" {
		return false
	}
	_, ok := lookupRunArchiveReportProfile(id)
	return ok
}

// normalizeReportDefinition validates a definition for writing and returns
// it trimmed: a non-empty id outside the reserved "builtin:" namespace, then
// everything normalizeReportDefinitionShape checks. An unknown block id is an
// error here; a stored definition that names one still renders (it lands
// under "Not captured"), so a newer build's definition renders on an older
// one.
func normalizeReportDefinition(def ReportDefinition) (ReportDefinition, error) {
	id := strings.TrimSpace(def.ID)
	if id == "" {
		return ReportDefinition{}, fmt.Errorf("id is required")
	}
	if strings.HasPrefix(strings.ToLower(id), reportDefinitionBuiltinPrefix) {
		return ReportDefinition{}, fmt.Errorf("id %q is in the reserved %q namespace", id, reportDefinitionBuiltinPrefix)
	}
	// A new save states populations under version 2 (EX5); version 1 is only
	// read, from definitions stored before it.
	if def.SchemaVersion != 0 && def.SchemaVersion < reportDefinitionSchemaVersion {
		return ReportDefinition{}, fmt.Errorf("schema_version %d is read only; save version %d, where population %q is every row as recorded and %q is script transactions", def.SchemaVersion, reportDefinitionSchemaVersion, reportKPIPopulationTransaction, reportKPIPopulationScript)
	}
	return normalizeReportDefinitionShape(def)
}

// populationFor is the population a definition asks a run's export for. A
// version 1 definition (saved before EX5) that names "transaction" was made
// from the page's collapsed Transactions, so it means script transactions
// when the run can tell them apart; version 2 reads "transaction" literally.
func (def ReportDefinition) populationFor(report *RunArchiveReport) string {
	population := strings.TrimSpace(def.Population)
	if def.SchemaVersion == reportDefinitionSchemaVersionV1 && population == reportKPIPopulationTransaction && reportKPICollapsible(report) {
		return reportKPIPopulationScript
	}
	return population
}

// normalizeReportDefinitionShape is normalizeReportDefinition without the id
// rules, so the built-in definitions validate too: a known base profile, 1 to
// 40 blocks with unique ids and at least one visible, known catalog blocks,
// view keys and modes the block honours, the byte caps of §1.1, an absolute
// window that starts before it ends, and at most 256 KiB stored (§1.5).
func normalizeReportDefinitionShape(def ReportDefinition) (ReportDefinition, error) {
	out := def
	switch def.SchemaVersion {
	case 0, reportDefinitionSchemaVersion:
		out.SchemaVersion = reportDefinitionSchemaVersion
	case reportDefinitionSchemaVersionV1:
		// Kept, so its population is read as it was meant (populationFor).
		out.SchemaVersion = reportDefinitionSchemaVersionV1
	default:
		return ReportDefinition{}, fmt.Errorf("schema_version %d is not supported", def.SchemaVersion)
	}
	out.ID = strings.TrimSpace(def.ID)
	if err := reportCheckText("id", out.ID, maxReportDefinitionIDBytes); err != nil {
		return ReportDefinition{}, err
	}
	out.Name = strings.TrimSpace(def.Name)
	if out.Name == "" {
		return ReportDefinition{}, fmt.Errorf("name is required")
	}
	if err := reportCheckText("name", out.Name, maxReportDefinitionNameBytes); err != nil {
		return ReportDefinition{}, err
	}
	out.BaseProfile = strings.ToLower(strings.TrimSpace(def.BaseProfile))
	if !reportBaseProfileKnown(out.BaseProfile) {
		return ReportDefinition{}, fmt.Errorf("base_profile %q is not executive, engineer or audit", def.BaseProfile)
	}
	out.Population = strings.TrimSpace(def.Population)
	if out.Population != "" && !validReportPopulation(out.Population) {
		return ReportDefinition{}, fmt.Errorf("population %q is not action, transaction, script or unknown", def.Population)
	}
	out.HeaderUnit = strings.TrimSpace(def.HeaderUnit)
	if err := reportCheckSingleLineText("header_unit", out.HeaderUnit, maxReportHeaderUnitBytes); err != nil {
		return ReportDefinition{}, err
	}
	if len(def.Blocks) == 0 {
		return ReportDefinition{}, fmt.Errorf("a definition needs at least one block")
	}
	if len(def.Blocks) > maxReportDefinitionBlocks {
		return ReportDefinition{}, fmt.Errorf("a definition holds at most %d blocks, got %d", maxReportDefinitionBlocks, len(def.Blocks))
	}
	out.Blocks = make([]ReportBlockRef, 0, len(def.Blocks))
	seen := make(map[string]struct{}, len(def.Blocks))
	visible := false
	for index, ref := range def.Blocks {
		normalized, err := normalizeReportBlockRef(ref)
		if err != nil {
			return ReportDefinition{}, fmt.Errorf("blocks[%d]: %w", index, err)
		}
		if _, dup := seen[normalized.ID]; dup {
			return ReportDefinition{}, fmt.Errorf("blocks[%d]: id %q is used twice", index, normalized.ID)
		}
		seen[normalized.ID] = struct{}{}
		visible = visible || !normalized.Hidden
		out.Blocks = append(out.Blocks, normalized)
	}
	if !visible {
		return ReportDefinition{}, fmt.Errorf("a definition needs at least one visible block")
	}
	if def.Auto != nil {
		auto, err := normalizeReportDefinitionAuto(*def.Auto)
		if err != nil {
			return ReportDefinition{}, err
		}
		out.Auto = &auto
	}
	stored, err := json.Marshal(out)
	if err != nil {
		return ReportDefinition{}, err
	}
	if len(stored) > maxReportDefinitionStoredBytes {
		return ReportDefinition{}, fmt.Errorf("the definition is %d bytes stored; the limit is %d", len(stored), maxReportDefinitionStoredBytes)
	}
	return out, nil
}

func normalizeReportBlockRef(ref ReportBlockRef) (ReportBlockRef, error) {
	out := ref
	out.ID = strings.TrimSpace(ref.ID)
	if out.ID == "" {
		return ReportBlockRef{}, fmt.Errorf("id is required")
	}
	if err := reportCheckText("id", out.ID, maxReportBlockRefIDBytes); err != nil {
		return ReportBlockRef{}, err
	}
	out.Block = strings.TrimSpace(ref.Block)
	spec, ok := lookupReportBlock(out.Block)
	if !ok {
		return ReportBlockRef{}, fmt.Errorf("block %q is not in the report block catalog", ref.Block)
	}
	out.Title = strings.TrimSpace(ref.Title)
	if err := reportCheckText("title", out.Title, maxReportBlockTitleBytes); err != nil {
		return ReportBlockRef{}, err
	}
	out.Note = strings.TrimSpace(ref.Note)
	if err := reportCheckText("note", out.Note, maxReportBlockNoteBytes); err != nil {
		return ReportBlockRef{}, err
	}
	// A server-only block (verdict, official outcome, integrity, sign-off,
	// …) states what the archive says: a definition cannot retitle or
	// annotate it.
	if spec.ServerOnly && (out.Title != "" || out.Note != "") {
		return ReportBlockRef{}, fmt.Errorf("%s renders from the archive only and takes no title or note", spec.ID)
	}
	if ref.View != nil {
		view, err := normalizeReportBlockView(*ref.View, spec)
		if err != nil {
			return ReportBlockRef{}, err
		}
		out.View = view
	}
	return out, nil
}

// normalizeReportBlockView checks the view against what the block honours;
// an empty view is dropped.
func normalizeReportBlockView(view ReportBlockView, spec reportBlockSpec) (*ReportBlockView, error) {
	// Whitespace-only values are unset, so they never trip the key check.
	view.Filter = strings.TrimSpace(view.Filter)
	view.Mode = strings.TrimSpace(view.Mode)
	allowed := reportSectionSet(spec.ViewKeys)
	for _, key := range view.keys() {
		if _, ok := allowed[key]; !ok {
			return nil, fmt.Errorf("view key %q is not honoured by %s", key, spec.ID)
		}
	}
	out := ReportBlockView{}
	if view.Window != nil {
		window := *view.Window
		window.Mode = strings.ToLower(strings.TrimSpace(window.Mode))
		switch window.Mode {
		case reportViewWindowFull, reportViewWindowSteady:
			if window.FromMs != 0 || window.ToMs != 0 {
				return nil, fmt.Errorf("view.window from_ms and to_ms apply only to the absolute mode")
			}
		case reportViewWindowAbsolute:
			if window.FromMs < 0 || window.FromMs >= window.ToMs {
				return nil, fmt.Errorf("view.window absolute needs 0 <= from_ms < to_ms")
			}
			if window.ToMs > reportViewWindowMaxMs {
				return nil, fmt.Errorf("view.window to_ms must be at most %d (366 days)", reportViewWindowMaxMs)
			}
		default:
			return nil, fmt.Errorf("view.window mode %q is not full, steady or absolute", view.Window.Mode)
		}
		out.Window = &window
	}
	var err error
	if out.Transactions, err = normalizeReportViewList("transactions", view.Transactions); err != nil {
		return nil, err
	}
	if out.Graphs, err = normalizeReportViewList("graphs", view.Graphs); err != nil {
		return nil, err
	}
	if view.Sort != nil {
		sortView := ReportViewSort{Key: strings.TrimSpace(view.Sort.Key), Dir: strings.ToLower(strings.TrimSpace(view.Sort.Dir))}
		if sortView.Key == "" {
			return nil, fmt.Errorf("view.sort key is required")
		}
		if err := reportCheckText("view.sort key", sortView.Key, maxReportViewTokenBytes); err != nil {
			return nil, err
		}
		if sortView.Dir != reportViewSortAscending && sortView.Dir != reportViewSortDescending {
			return nil, fmt.Errorf("view.sort dir %q is not asc or desc", view.Sort.Dir)
		}
		out.Sort = &sortView
	}
	out.Filter = strings.TrimSpace(view.Filter)
	if err := reportCheckText("view.filter", out.Filter, maxReportViewEntryBytes); err != nil {
		return nil, err
	}
	out.Mode = view.Mode
	if out.Mode != "" && !slices.Contains(spec.Modes, out.Mode) {
		return nil, fmt.Errorf("view.mode %q is not one of %s's modes %v", out.Mode, spec.ID, spec.Modes)
	}
	if len(out.keys()) == 0 {
		return nil, nil
	}
	return &out, nil
}

func normalizeReportViewList(field string, values []string) ([]string, error) {
	if values == nil {
		return nil, nil
	}
	if len(values) > maxReportViewListEntries {
		return nil, fmt.Errorf("view.%s holds at most %d entries", field, maxReportViewListEntries)
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			return nil, fmt.Errorf("view.%s has an empty entry", field)
		}
		if err := reportCheckText("view."+field+" entry", value, maxReportViewEntryBytes); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, nil
}

// normalizeReportDefinitionAuto checks a definition's run-end outputs
// (EX6.4): formats a run-end report can be rendered in (the registered
// renderers: html, pdf, docx, and pptx once its writer registers), each
// once; on_run_end needs a format or confluence. Only a project template's
// auto is acted on: built-ins carry none and drafts do not store it.
func normalizeReportDefinitionAuto(auto ReportDefinitionAuto) (ReportDefinitionAuto, error) {
	out := ReportDefinitionAuto{OnRunEnd: auto.OnRunEnd, Confluence: auto.Confluence, Formats: []string{}}
	if len(auto.Formats) > reportDefinitionAutoMaxFormats {
		return ReportDefinitionAuto{}, fmt.Errorf("auto.formats holds at most %d entries", reportDefinitionAutoMaxFormats)
	}
	seen := map[string]bool{}
	for _, format := range auto.Formats {
		format = strings.ToLower(strings.TrimSpace(format))
		if !reportAutoFormatSupported(format) {
			return ReportDefinitionAuto{}, fmt.Errorf("auto.formats %q is not one of %s", format, strings.Join(reportAutoFormatNames(), ", "))
		}
		if !seen[format] {
			seen[format] = true
			out.Formats = append(out.Formats, format)
		}
	}
	if out.OnRunEnd && len(out.Formats) == 0 && !out.Confluence {
		return ReportDefinitionAuto{}, fmt.Errorf("auto.on_run_end needs at least one format or confluence")
	}
	return out, nil
}

// reportCheckText enforces a byte cap and valid UTF-8 on a definition field.
func reportCheckText(field, value string, maxBytes int) error {
	if len(value) > maxBytes {
		return fmt.Errorf("%s is %d bytes; the limit is %d", field, len(value), maxBytes)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s is not valid UTF-8", field)
	}
	return nil
}

// reportCheckSingleLineText enforces reportCheckText and refuses control,
// line/paragraph separator, non-character, surrogate, and bidi-override runes.
func reportCheckSingleLineText(field, value string, maxBytes int) error {
	if err := reportCheckText(field, value, maxBytes); err != nil {
		return err
	}
	for _, r := range value {
		if unicode.IsControl(r) || composeBidiControl(r) || r == 0xFEFF || r == 0x2028 || r == 0x2029 || r == 0xFFFE || r == 0xFFFF || (r >= 0xD800 && r <= 0xDFFF) {
			return fmt.Errorf("%s contains a control character (U+%04X)", field, r)
		}
	}
	return nil
}
