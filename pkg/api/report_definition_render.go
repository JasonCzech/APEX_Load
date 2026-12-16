package api

import (
	"fmt"
	"html/template"
	"net/http"
	"strings"
)

// reportDefinitionPlan is what a definition adds to the profile it renders
// over: per-section heading overrides and notes, and the blocks that have no
// server rendering (EX1.4).
type reportDefinitionPlan struct {
	// Overrides holds each placed section's title and notes, by registry id.
	Overrides map[string]reportSectionOverride
	// NotCaptured names, in block order, the blocks with no server rendering:
	// cards without a fallback and block ids this build does not know.
	NotCaptured []string
	// Caveats holds, by registry id, the sentence a card states in place of
	// its fallback section when that section does not apply to the run
	// (card.system_under_test with no imported panels).
	Caveats map[string]func(*runArchiveHTMLReportData) string
	// Captured holds, by captured section id, the blocks rendered from a
	// browser snapshot (EX2.2); Charts are their figures in document order,
	// added to the chart set the PDF and Word writers embed.
	Captured map[string]reportSectionRenderer
	Charts   []reportDocumentChart
	// CapturedSlides holds, by captured section id, the captured blocks'
	// content for the PowerPoint writer (EX6.3).
	CapturedSlides map[string]pptxCapturedContent
	// Views holds, by registry id, the view of the first visible card that
	// placed a section whose server rendering honours it (its window, graphs,
	// transactions or mode; report_view_window.go).
	Views map[string]*ReportBlockView
	// Notice is a line stated on the text PDF's first page (a composed PDF
	// printed without Chromium).
	Notice string
	// HeaderUnit overrides the default "Performance Engineering" masthead text.
	HeaderUnit string
}

// headerUnit returns the custom header unit set on the profile's definition,
// or "" when the default applies.
func (profile RunArchiveReportProfile) headerUnit() string {
	if profile.definition == nil {
		return ""
	}
	return strings.TrimSpace(profile.definition.HeaderUnit)
}

// capturedSection is the captured block rendered under id, if any.
func (plan *reportDefinitionPlan) capturedSection(id string) (reportSectionRenderer, bool) {
	if plan == nil {
		return reportSectionRenderer{}, false
	}
	section, ok := plan.Captured[id]
	return section, ok
}

// capturedCharts is the captured figures, in document order.
func (plan *reportDefinitionPlan) capturedCharts() []reportDocumentChart {
	if plan == nil {
		return nil
	}
	return plan.Charts
}

// caveatSection is the section a card's caveat renders in place of a
// fallback that does not apply: the section's heading and the sentence,
// decorated with the block's title and notes.
func (plan *reportDefinitionPlan) caveatSection(section reportSectionRenderer) (reportSectionRenderer, bool) {
	if plan == nil {
		return reportSectionRenderer{}, false
	}
	caveat, ok := plan.Caveats[section.ID]
	if !ok {
		return reportSectionRenderer{}, false
	}
	id, heading := section.ID, reportSectionTitle(section.ID)
	rendered := reportSectionRenderer{ID: id, Label: heading,
		HTML: func(d *runArchiveHTMLReportData) (template.HTML, error) {
			return template.HTML("<h2>" + template.HTMLEscapeString(heading) + `</h2><p class="muted">` + template.HTMLEscapeString(caveat(d)) + "</p>"), nil
		},
		PDF: func(d *runArchiveHTMLReportData, lines *[]string) {
			*lines = append(*lines, heading, caveat(d), "")
		},
		CSV: func(d *runArchiveHTMLReportData, write reportCSVWriteFunc) error {
			return csvNote(write, id, caveat(d))
		},
	}
	return plan.decorate(rendered), true
}

// reportSectionOverride is a block's title and notes on the section it
// placed.
type reportSectionOverride struct {
	Title string
	Notes []string
}

// reportProfileForDefinition resolves a definition to the profile the
// renderers draw: its base profile with the sections the definition's blocks
// place, in block order. Section blocks place their section; card blocks
// place their fallback sections for the base profile (and view mode), each
// section once however many blocks map to it; hidden blocks are dropped; a
// card with no fallback and a block id this build does not know are named
// under "Not captured". A block's title overrides the heading of the first
// section it places and its note prints under that section.
//
// A definition that only places sections, in the order its base profile
// declares them, with no titles or notes, resolves to that profile exactly,
// so definition=builtin:<id> renders byte for byte as profile=<id>.
func reportProfileForDefinition(def ReportDefinition) (RunArchiveReportProfile, error) {
	return reportProfileForComposition(def, nil)
}

// reportProfileForComposition is reportProfileForDefinition with captured
// blocks (EX2.2): a visible card block with a captured snapshot renders it,
// under its own section id, in place of its fallback; its figures join the
// document chart set. Captured blocks are keyed by block ref id.
func reportProfileForComposition(def ReportDefinition, captured map[string]capturedBlock) (RunArchiveReportProfile, error) {
	baseID := strings.ToLower(strings.TrimSpace(def.BaseProfile))
	if !reportBaseProfileKnown(baseID) {
		return RunArchiveReportProfile{}, fmt.Errorf("report definition %q has an unknown base_profile %q", def.ID, def.BaseProfile)
	}
	base, _ := lookupRunArchiveReportProfile(baseID)
	plan := &reportDefinitionPlan{
		Overrides:  map[string]reportSectionOverride{},
		HeaderUnit: strings.TrimSpace(def.HeaderUnit),
	}
	order := make([]string, 0, len(def.Blocks))
	placed := make(map[string]struct{}, len(def.Blocks))
	notCaptured := map[string]struct{}{}
	addNotCaptured := func(label string) {
		if _, dup := notCaptured[label]; dup {
			return
		}
		notCaptured[label] = struct{}{}
		plan.NotCaptured = append(plan.NotCaptured, label)
	}
	for _, ref := range def.Blocks {
		if ref.Hidden {
			continue
		}
		title := strings.TrimSpace(ref.Title)
		spec, known := lookupReportBlock(strings.TrimSpace(ref.Block))
		if !known {
			addNotCaptured(firstNonEmptyReportText(title, strings.TrimSpace(ref.Block), ref.ID))
			continue
		}
		if block, ok := captured[ref.ID]; ok && spec.Kind == reportBlockKindCard {
			id := block.Renderer.ID
			if _, dup := placed[id]; !dup {
				placed[id] = struct{}{}
				order = append(order, id)
				if plan.Captured == nil {
					plan.Captured = map[string]reportSectionRenderer{}
				}
				plan.Captured[id] = block.Renderer
				plan.Charts = append(plan.Charts, block.Charts...)
				if block.Slide != nil {
					if plan.CapturedSlides == nil {
						plan.CapturedSlides = map[string]pptxCapturedContent{}
					}
					plan.CapturedSlides[id] = *block.Slide
				}
			}
			continue
		}
		mode := ""
		if ref.View != nil {
			mode = strings.TrimSpace(ref.View.Mode)
		}
		var sections []string
		for _, id := range spec.fallbackSections(base.ID, mode) {
			if _, registered := reportSectionRegistry[id]; registered {
				sections = append(sections, id)
			}
		}
		if len(sections) == 0 {
			addNotCaptured(firstNonEmptyReportText(title, spec.Label))
			continue
		}
		for index, id := range sections {
			_, already := placed[id]
			if !already {
				placed[id] = struct{}{}
				order = append(order, id)
			}
			if index > 0 {
				continue
			}
			// The first card to place a section sets its view, even when
			// it has none (the whole run): a later card's view never
			// replaces it. A section block carries no view.
			if spec.Kind == reportBlockKindCard && reportSectionsHonouringViews[id] {
				if _, set := plan.Views[id]; !set {
					if plan.Views == nil {
						plan.Views = map[string]*ReportBlockView{}
					}
					view := ReportBlockView{}
					if ref.View != nil {
						view = *ref.View
					}
					plan.Views[id] = &view
				}
			}
			if spec.Caveat != nil {
				if _, set := plan.Caveats[id]; !set {
					if plan.Caveats == nil {
						plan.Caveats = map[string]func(*runArchiveHTMLReportData) string{}
					}
					plan.Caveats[id] = spec.Caveat
				}
			}
			override := plan.Overrides[id]
			if title != "" && !already {
				override.Title = title
			}
			if note := strings.TrimSpace(ref.Note); note != "" {
				override.Notes = append(override.Notes, note)
			}
			if override.Title != "" || len(override.Notes) > 0 {
				plan.Overrides[id] = override
			}
		}
	}
	profile := base
	profile.IncludedSections = append([]string(nil), order...)
	profile.SectionOrder = append([]string(nil), order...)
	if name := strings.TrimSpace(def.Name); name != "" {
		profile.Label = name
	}
	if len(plan.Overrides) > 0 || len(plan.NotCaptured) > 0 || len(plan.Caveats) > 0 || len(plan.Captured) > 0 || len(plan.Views) > 0 || plan.HeaderUnit != "" {
		profile.definition = plan
	}
	return profile, nil
}

// decorate applies the plan's title and notes to a section's renderers.
func (plan *reportDefinitionPlan) decorate(section reportSectionRenderer) reportSectionRenderer {
	if plan == nil {
		return section
	}
	if view, ok := plan.Views[section.ID]; ok {
		section = plan.withView(section, view)
	}
	override, ok := plan.Overrides[section.ID]
	if !ok {
		return section
	}
	if override.Title != "" {
		section.Label = override.Title
	}
	if html := section.HTML; html != nil {
		section.HTML = func(d *runArchiveHTMLReportData) (template.HTML, error) {
			body, err := html(d)
			if err != nil {
				return "", err
			}
			return reportDecorateSectionHTML(body, override), nil
		}
	}
	if pdf := section.PDF; pdf != nil {
		section.PDF = func(d *runArchiveHTMLReportData, lines *[]string) {
			var own []string
			pdf(d, &own)
			// The first line is the section's heading, which is not always
			// its registry title (actions opens on "Top actions"): the block
			// title replaces it rather than adding a second heading.
			if len(own) == 0 {
				own = []string{reportSectionTitle(section.ID)}
			}
			if override.Title != "" {
				own[0] = pdfClientHeading(override.Title)
			}
			notes := make([]string, 0, len(override.Notes))
			for _, note := range override.Notes {
				notes = append(notes, pdfClientLine("Note: "+note))
			}
			own = append(own[:1], append(notes, own[1:]...)...)
			*lines = append(*lines, own...)
		}
	}
	if csv := section.CSV; csv != nil {
		id := section.ID
		section.CSV = func(d *runArchiveHTMLReportData, write reportCSVWriteFunc) error {
			if err := csv(d, write); err != nil {
				return err
			}
			for _, note := range override.Notes {
				if err := write(id, "", "analyst_note", note); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return section
}

// reportDecorateSectionHTML replaces the text of the section's first <h2>
// with the block title and puts the notes right under it.
func reportDecorateSectionHTML(body template.HTML, override reportSectionOverride) template.HTML {
	text := string(body)
	var notes strings.Builder
	for _, note := range override.Notes {
		notes.WriteString(`<div class="analyst block-note"><p>` + template.HTMLEscapeString(note) + `</p></div>`)
	}
	start := strings.Index(text, "<h2")
	if start < 0 {
		heading := ""
		if override.Title != "" {
			heading = "<h2>" + template.HTMLEscapeString(override.Title) + "</h2>"
		}
		return template.HTML(heading + notes.String() + text)
	}
	open := strings.Index(text[start:], ">")
	closing := strings.Index(text[start:], "</h2>")
	if open < 0 || closing < open {
		return template.HTML(notes.String() + text)
	}
	open += start + 1
	closing += start
	inner := text[open:closing]
	if override.Title != "" {
		inner = template.HTMLEscapeString(override.Title)
	}
	end := closing + len("</h2>")
	return template.HTML(text[:open] + inner + "</h2>" + notes.String() + text[end:])
}

// reportDefinitionFromQuery resolves a built-in definition= on a report
// request. present is false when the query names no definition. A definition
// and a profile in the same request must agree on the base profile. Any other
// id is unknown here; (*Server).reportDefinitionFromRequest resolves stored
// templates (EX4.3).
func reportDefinitionFromQuery(r *http.Request) (def ReportDefinition, present bool, status int, message string) {
	query := r.URL.Query()
	id := strings.TrimSpace(query.Get("definition"))
	if id == "" {
		return ReportDefinition{}, false, 0, ""
	}
	def, ok := lookupBuiltinReportDefinition(id)
	if !ok {
		return ReportDefinition{}, true, http.StatusBadRequest, fmt.Sprintf("unknown report definition %q", id)
	}
	if profile := strings.ToLower(strings.TrimSpace(query.Get("profile"))); profile != "" && profile != def.BaseProfile {
		return ReportDefinition{}, true, http.StatusBadRequest, fmt.Sprintf("report definition %q renders the %s profile, not %q", def.ID, def.BaseProfile, profile)
	}
	return def, true, 0, ""
}

// reportDefinitionFromRequest is reportDefinitionFromQuery with the project's
// stored templates: an id outside the built-in namespace names a template of
// the run's project (EX4.3); an unknown one, or one of another project, is
// not found.
func (s *Server) reportDefinitionFromRequest(r *http.Request) (def ReportDefinition, present bool, status int, message string) {
	def, present, status, message = reportDefinitionFromQuery(r)
	if status == 0 || !present {
		return def, present, status, message
	}
	query := r.URL.Query()
	id := strings.TrimSpace(query.Get("definition"))
	if strings.HasPrefix(strings.ToLower(id), reportDefinitionBuiltinPrefix) {
		return def, present, status, message
	}
	def, status, message = s.reportTemplateForRun(r, id)
	if status != 0 {
		return ReportDefinition{}, true, status, message
	}
	if profile := strings.ToLower(strings.TrimSpace(query.Get("profile"))); profile != "" && profile != def.BaseProfile {
		return ReportDefinition{}, true, http.StatusBadRequest, fmt.Sprintf("report definition %q renders the %s profile, not %q", def.ID, def.BaseProfile, profile)
	}
	return def, true, 0, ""
}

// reportDefinitionProfileFromQuery is reportDefinitionFromRequest resolved to
// the profile the renderers draw. It writes the error and returns ok=false on
// a bad request.
func (s *Server) reportDefinitionProfileFromQuery(w http.ResponseWriter, r *http.Request) (profile RunArchiveReportProfile, def ReportDefinition, present, ok bool) {
	def, present, status, message := s.reportDefinitionFromRequest(r)
	if status != 0 {
		writeError(w, status, message)
		return RunArchiveReportProfile{}, ReportDefinition{}, present, false
	}
	if !present {
		return RunArchiveReportProfile{}, ReportDefinition{}, false, true
	}
	profile, err := reportProfileForDefinition(def)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return RunArchiveReportProfile{}, ReportDefinition{}, true, false
	}
	return profile, def, true, true
}

// reportRequestNeedsIntegrity reports whether the request renders the audit
// profile, whose integrity check re-verifies the archive: profile=audit, or
// a definition whose base profile is audit.
func reportRequestNeedsIntegrity(r *http.Request, def ReportDefinition, hasDefinition bool) bool {
	if hasDefinition {
		return def.BaseProfile == "audit"
	}
	return strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("profile")), "audit")
}
