package api

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The deck's visual system (EX6 restyle): blue full-bleed cover and closing
// slides with accent circles; content slides on a light grey ground under a
// thin blue bar, with an eyebrow, a bold title and an italic subtitle, the
// content on the left and a KEY POINTS card on the right, an italic
// provenance line and a footer with the slide number. Every text box is
// sized from its text: long text shrinks to a floor and is then cut with
// an ellipsis, so nothing runs off its box (normAutofit is a safety net).
// Geometry is in points (1 pt = 12700 EMU) on the 960 × 540 pt slide.

// Palette.
const (
	pptxBlue      = "009FDB"
	pptxCyan      = "00C9FF"
	pptxDeepBlue  = "00388F"
	pptxInk       = "0F172A"
	pptxSlate     = "475569"
	pptxMuted     = "94A3B8"
	pptxBorder    = "CBD5E1"
	pptxGround    = "F3F4F6"
	pptxZebra     = "F8FAFC"
	pptxOnBlue    = "BFE3FA"
	pptxOnBlueTag = "D6EFFC"
	pptxWhite     = "FFFFFF"
)

// pptxToneInk is a tone's text and bar colour.
var pptxToneInk = map[string]string{"good": "4D7C0F", "warn": "B45309", "bad": "BE185D", "neutral": pptxDeepBlue}

func pptxToneColor(tone string) string {
	if color, ok := pptxToneInk[tone]; ok {
		return color
	}
	return pptxToneInk["neutral"]
}

// Grid (pt).
const (
	pptxMarginPt     = 36.0
	pptxFullW        = 888.0
	pptxMainW        = 616.0
	pptxContentTopPt = 96.0
	pptxContentBotPt = 490.0
	pptxCardX        = 670.0
	pptxCardW        = 254.0

	// KEY POINTS text: its box and type.
	pptxPointsTextW   = 225.0
	pptxPointsIndent  = 9.0
	pptxPointsSize    = 9.5
	pptxPointsGap     = 4.0
	pptxPointsH       = pptxContentBotPt - 12 - 134
	pptxPointMaxRunes = 280

	// pptxCharEm is an average Calibri character's width in ems, set a
	// little wide so an estimate errs toward cutting, never overflowing.
	pptxCharEm = 0.5
	// pptxProseEm is the same for running prose (mostly lower case, with
	// word-wrap loss allowed for).
	pptxProseEm    = 0.47
	pptxBoldCharEm = 0.54
	pptxLineHeight = 1.2
)

func pptxEMU(points float64) int { return int(math.Round(points * 12700)) }

// pptxCharsPerLine is how many characters of a size fit a width.
func pptxCharsPerLine(width, size, em float64) int {
	return max(1, int(width/(size*em)))
}

// pptxWideRune says a rune is set about a full em wide: East Asian wide
// and fullwidth characters and emoji.
func pptxWideRune(r rune) bool {
	switch {
	case r < 0x1100:
		return false
	case r <= 0x115F, r == 0x2329, r == 0x232A:
		return true
	case r >= 0x2600 && r <= 0x27BF:
		// Miscellaneous symbols and dingbats: emoji presentation.
		return true
	case r >= 0x2E80 && r <= 0xA4CF && r != 0x303F:
		return true
	case r >= 0xAC00 && r <= 0xD7A3, r >= 0xF900 && r <= 0xFAFF, r >= 0xFE30 && r <= 0xFE4F:
		return true
	case r >= 0xFF00 && r <= 0xFF60, r >= 0xFFE0 && r <= 0xFFE6:
		return true
	case r >= 0x1F000 && r <= 0x1FAFF, r >= 0x20000 && r <= 0x3FFFD:
		return true
	}
	return false
}

// pptxRuneUnits is a rune's width in average characters of em: a wide rune
// is a full em, a joiner, variation selector or combining mark nothing.
func pptxRuneUnits(r rune, em float64) float64 {
	switch {
	case r == 0x200B || r == 0x200C || r == 0x200D || r == 0x2060 || (r >= 0xFE00 && r <= 0xFE0F) || unicode.Is(unicode.Mn, r):
		return 0
	case pptxWideRune(r):
		return 1 / em
	}
	return 1
}

// pptxTextUnits is text's width in average characters of em (its rune count
// for Latin text).
func pptxTextUnits(text string, em float64) float64 {
	units := 0.0
	for _, r := range text {
		units += pptxRuneUnits(r, em)
	}
	return units
}

// pptxLines estimates how many lines text wraps to.
func pptxLines(text string, width, size, em float64) int {
	units := pptxTextUnits(text, em)
	if units == 0 {
		return 1
	}
	return max(1, int(math.Ceil(units/float64(pptxCharsPerLine(width, size, em))-1e-9)))
}

// pptxTruncateUnits cuts text to limit average characters of em, ending it
// with an ellipsis (pptxTruncate weighted by rune width).
func pptxTruncateUnits(text string, limit, em float64) string {
	if pptxTextUnits(text, em) <= limit {
		return text
	}
	var out strings.Builder
	used := 0.0
	for _, r := range text {
		units := pptxRuneUnits(r, em)
		if used+units > limit-1 {
			break
		}
		used += units
		out.WriteRune(r)
	}
	return out.String() + "…"
}

// pptxFitText picks the largest size (of sizes, largest first) at which text
// fits lines lines of width, cutting it with an ellipsis at the smallest
// size when even that does not fit.
func pptxFitText(text string, width float64, lines int, em float64, sizes ...float64) (string, float64) {
	for _, size := range sizes {
		if pptxLines(text, width, size, em) <= lines {
			return text, size
		}
	}
	size := sizes[len(sizes)-1]
	return pptxTruncateUnits(text, float64(max(2, lines*pptxCharsPerLine(width, size, em)-1)), em), size
}

// pptxPointText is a point as one string, for measuring.
func pptxPointText(point pptxPoint) string {
	if point.Label != "" {
		return point.Label + " — " + point.Text
	}
	return point.Text
}

// pptxPointHeight is a point's estimated height in the KEY POINTS card.
func pptxPointHeight(point pptxPoint) float64 {
	text := pptxTruncate(pptxPointText(point), pptxPointMaxRunes)
	return float64(pptxLines(text, pptxPointsTextW-pptxPointsIndent, pptxPointsSize, pptxProseEm))*pptxPointsSize*pptxLineHeight + pptxPointsGap
}

// pptxKeyPointsFit counts the leading points that fit the card.
func pptxKeyPointsFit(points []pptxPoint) int {
	return pptxKeyPointsFitIn(points, pptxPointsH)
}

// pptxKeyPointsFitWithMore counts the leading points that fit with room
// left for the "N more" line.
func pptxKeyPointsFitWithMore(points []pptxPoint) int {
	return pptxKeyPointsFitIn(points, pptxPointsH-2*pptxPointsSize*pptxLineHeight-pptxPointsGap)
}

func pptxKeyPointsFitIn(points []pptxPoint, budget float64) int {
	used := 0.0
	for index, point := range points {
		used += pptxPointHeight(point)
		if used > budget {
			return index
		}
	}
	return len(points)
}

// ---- XML builders ---------------------------------------------------------------

// pptxRunStyle is one text run's look.
type pptxRunStyle struct {
	Size    float64
	Bold    bool
	Italic  bool
	Color   string
	Spacing int // letter spacing, hundredths of a point
}

func pptxRun(text string, style pptxRunStyle) string {
	var attrs strings.Builder
	fmt.Fprintf(&attrs, ` sz="%d"`, int(math.Round(style.Size*100)))
	if style.Bold {
		attrs.WriteString(` b="1"`)
	}
	if style.Italic {
		attrs.WriteString(` i="1"`)
	}
	if style.Spacing != 0 {
		fmt.Fprintf(&attrs, ` spc="%d"`, style.Spacing)
	}
	return `<a:r><a:rPr lang="en-US"` + attrs.String() + ` dirty="0"><a:solidFill><a:srgbClr val="` + style.Color + `"/></a:solidFill><a:latin typeface="Calibri"/><a:cs typeface="Calibri"/></a:rPr><a:t>` + pptxText(text) + `</a:t></a:r>`
}

// pptxPara is a paragraph of runs: align ("" left, "r", "ctr"), and a
// bullet when bullet is true.
func pptxPara(align string, bullet bool, spaceAfter float64, runs ...string) string {
	attrs := ""
	if align != "" {
		attrs += ` algn="` + align + `"`
	}
	inner := ""
	if spaceAfter > 0 {
		inner += fmt.Sprintf(`<a:spcAft><a:spcPts val="%d"/></a:spcAft>`, int(spaceAfter*100))
	}
	if bullet {
		attrs += fmt.Sprintf(` marL="%d" indent="%d"`, pptxEMU(pptxPointsIndent), -pptxEMU(pptxPointsIndent))
		inner += `<a:buClr><a:srgbClr val="` + pptxDeepBlue + `"/></a:buClr><a:buFont typeface="Arial"/><a:buChar char="•"/>`
	} else {
		attrs += ` marL="0" indent="0"`
		inner += `<a:buNone/>`
	}
	return `<a:p><a:pPr` + attrs + `>` + inner + `</a:pPr>` + strings.Join(runs, "") + `</a:p>`
}

// pptxShapes builds one slide's shape tree with unique shape ids.
type pptxShapes struct {
	body strings.Builder
	id   int
}

func (s *pptxShapes) nextID() int {
	s.id++
	return s.id
}

// text is a text box at (x, y) sized (w, h) in points.
func (s *pptxShapes) text(name string, x, y, w, h float64, anchor string, paragraphs ...string) {
	fmt.Fprintf(&s.body, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="%s"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/></p:spPr><p:txBody><a:bodyPr wrap="square" lIns="0" tIns="0" rIns="0" bIns="0" anchor="%s"><a:normAutofit/></a:bodyPr><a:lstStyle/>%s</p:txBody></p:sp>`,
		s.nextID(), name, pptxEMU(x), pptxEMU(y), pptxEMU(w), pptxEMU(h), anchor, strings.Join(paragraphs, ""))
}

// shape is a filled shape: geometry "rect", "roundRect" or "ellipse";
// alpha in thousandths of a percent (100000 opaque); line "" for none.
func (s *pptxShapes) shape(name, geometry string, x, y, w, h float64, fill string, alpha int, line string) {
	adj := `<a:avLst/>`
	if geometry == "roundRect" {
		radius := math.Min(6, math.Min(w, h)/2)
		adj = fmt.Sprintf(`<a:avLst><a:gd name="adj" fmla="val %d"/></a:avLst>`, int(radius/math.Min(w, h)*100000))
	}
	alphaXML := ""
	if alpha > 0 && alpha < 100000 {
		alphaXML = fmt.Sprintf(`<a:alpha val="%d"/>`, alpha)
	}
	lineXML := `<a:ln><a:noFill/></a:ln>`
	if line != "" {
		lineXML = `<a:ln w="9525"><a:solidFill><a:srgbClr val="` + line + `"/></a:solidFill></a:ln>`
	}
	fmt.Fprintf(&s.body, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="%s"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="%s">%s</a:prstGeom><a:solidFill><a:srgbClr val="%s">%s</a:srgbClr></a:solidFill>%s</p:spPr></p:sp>`,
		s.nextID(), name, pptxEMU(x), pptxEMU(y), pptxEMU(w), pptxEMU(h), geometry, adj, fill, alphaXML, lineXML)
}

// ---- slides -----------------------------------------------------------------------

// pptxSlideXML is one slide part; number is its 1-based position.
func pptxSlideXML(slide pptxSlide, imageRel string, number int) string {
	shapes := &pptxShapes{id: 1}
	background := pptxGround
	switch slide.Kind {
	case pptxKindCover:
		background = pptxBlue
		shapes.cover(slide)
	case pptxKindClosing:
		background = pptxBlue
		shapes.closing(slide)
	default:
		shapes.content(slide, imageRel)
	}
	shapes.footer(slide, number)
	return pptxXMLHeader + `<p:sld ` + pptxNamespaces + `><p:cSld><p:bg><p:bgPr><a:solidFill><a:srgbClr val="` + background + `"/></a:solidFill><a:effectLst/></p:bgPr></p:bg><p:spTree>` + pptxGroupProps + shapes.body.String() + `</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sld>`
}

// accentCircles are the blue slides' decorative circles, partly off-slide.
func (s *pptxShapes) accentCircles() {
	s.shape("Accent", "ellipse", 784.8, -57.6, 230.4, 230.4, pptxDeepBlue, 45000, "")
	s.shape("Accent", "ellipse", 885.6, 86.4, 144, 144, pptxCyan, 30000, "")
	s.shape("Accent", "ellipse", -72, 403.2, 216, 216, pptxDeepBlue, 45000, "")
	s.shape("Accent", "ellipse", 43.2, 475.2, 115.2, 115.2, pptxWhite, 15000, "")
}

// footer is the slide number and the deck's footer line.
func (s *pptxShapes) footer(slide pptxSlide, number int) {
	color := pptxMuted
	if slide.Kind != pptxKindContent {
		color = pptxOnBlue
	}
	s.text("Slide number", 29, 523, 43, 17, "ctr", pptxPara("", false, 0, pptxRun(strconv.Itoa(number), pptxRunStyle{Size: 9, Color: color})))
	if footer := strings.TrimSpace(slide.Footer); footer != "" {
		footer, _ = pptxFitText(footer, 852, 1, pptxCharEm, 7.5)
		s.text("Footer", 79, 523, 852, 17, "ctr", pptxPara("r", false, 0, pptxRun(footer, pptxRunStyle{Size: 7.5, Color: color})))
	}
}

// cover is the title slide: brand line, report title, run, verdict
// tagline, prepared-by and generated lines, and the agenda.
func (s *pptxShapes) cover(slide pptxSlide) {
	const x, w = 65.0, 828.0
	s.accentCircles()
	s.text("Brand", x, 118, w, 16, "b", pptxPara("", false, 0, pptxRun(slide.Eyebrow, pptxRunStyle{Size: 11, Bold: true, Color: pptxOnBlue, Spacing: 200})))
	title, size := pptxFitText(slide.Title, w, 1, pptxBoldCharEm, 48, 42, 36)
	if pptxLines(slide.Title, w, 36, pptxBoldCharEm) > 1 {
		title, size = pptxFitText(slide.Title, w, 2, pptxBoldCharEm, 36, 32, 28)
	}
	s.text("Title", x, 138, w, 120, "b", pptxPara("", false, 0, pptxRun(title, pptxRunStyle{Size: size, Bold: true, Color: pptxWhite})))
	subtitle, size := pptxFitText(slide.Subtitle, w, 1, pptxCharEm, 22, 18, 16)
	s.text("Subtitle", x, 266, w, 32, "ctr", pptxPara("", false, 0, pptxRun(subtitle, pptxRunStyle{Size: size, Color: pptxWhite})))
	tagline, size := pptxFitText(slide.Tagline, w, 2, pptxProseEm, 14, 12.5)
	s.text("Verdict", x, 304, w, 40, "t", pptxPara("", false, 0, pptxRun(tagline, pptxRunStyle{Size: size, Italic: true, Color: pptxOnBlueTag})))
	var lead []string
	for _, line := range slide.Lead[:min(len(slide.Lead), 3)] {
		line, _ = pptxFitText(line, w, 1, pptxProseEm, 11)
		lead = append(lead, pptxPara("", false, 2, pptxRun(line, pptxRunStyle{Size: 11, Color: pptxWhite})))
	}
	if len(lead) > 0 {
		s.text("Prepared", x, 356, w, 50, "t", lead...)
	}
	if len(slide.Agenda) > 0 {
		agenda := pptxAgenda(slide.Agenda, w, 9.5)
		s.text("Agenda label", x, 432, w, 12, "b", pptxPara("", false, 0, pptxRun("CONTENTS", pptxRunStyle{Size: 8, Bold: true, Color: pptxOnBlue, Spacing: 150})))
		s.text("Agenda", x, 448, w, 30, "t", pptxPara("", false, 0, pptxRun(agenda, pptxRunStyle{Size: 9.5, Color: pptxOnBlue})))
	}
}

// pptxAgenda joins the block titles with " · " in two lines at most,
// ending "+N more" when they do not all fit.
func pptxAgenda(titles []string, width, size float64) string {
	budget := 2*pptxCharsPerLine(width, size, pptxCharEm) - 12
	joined := ""
	for index, title := range titles {
		title = pptxTruncate(strings.TrimSpace(title), 60)
		next := title
		if joined != "" {
			next = joined + "  ·  " + title
		}
		if pptxTextUnits(next, pptxCharEm) > float64(budget) {
			return joined + "  ·  +" + strconv.Itoa(len(titles)-index) + " more"
		}
		joined = next
	}
	return joined
}

// pptxIndexColumnRows is how many index entries one closing column holds
// at each size.
var pptxIndexLayouts = []struct {
	Size, Pitch float64
	Rows        int
}{{14, 24, 11}, {12, 19, 14}, {10.5, 16.5, 16}}

// closing is the last slide: "End of report" and a two-column numbered
// contents index.
func (s *pptxShapes) closing(slide pptxSlide) {
	const x, w = 65.0, 828.0
	s.accentCircles()
	s.text("Title", x, 64, w, 64, "b", pptxPara("", false, 0, pptxRun(slide.Title, pptxRunStyle{Size: 48, Bold: true, Color: pptxWhite})))
	subtitle, size := pptxFitText(slide.Subtitle, w, 1, pptxCharEm, 20, 16)
	s.text("Subtitle", x, 134, w, 28, "ctr", pptxPara("", false, 0, pptxRun(subtitle, pptxRunStyle{Size: size, Color: pptxWhite})))
	s.text("Index label", x, 184, w, 14, "b", pptxPara("", false, 0, pptxRun("CONTENTS", pptxRunStyle{Size: 10, Bold: true, Color: pptxOnBlue, Spacing: 200})))
	entries := slide.Index
	if len(entries) == 0 {
		s.text("Index", x, 208, w, 24, "t", pptxPara("", false, 0, pptxRun("This report has no blocks.", pptxRunStyle{Size: 14, Italic: true, Color: pptxOnBlueTag})))
		return
	}
	layout := pptxIndexLayouts[len(pptxIndexLayouts)-1]
	for _, candidate := range pptxIndexLayouts {
		if len(entries) <= 2*candidate.Rows {
			layout = candidate
			break
		}
	}
	capacity := 2 * layout.Rows
	more := 0
	if len(entries) > capacity {
		more = len(entries) - (capacity - 1)
		entries = entries[:capacity-1]
	}
	const columnW, numberW, gap = 399.0, 30.0, 8.0
	place := func(position int) (float64, float64) {
		column := position / layout.Rows
		return x + float64(column)*(columnW+30), 208 + float64(position%layout.Rows)*layout.Pitch
	}
	for position, entry := range entries {
		ex, ey := place(position)
		s.text("Index number", ex, ey, numberW, layout.Pitch, "t", pptxPara("r", false, 0, pptxRun(strconv.Itoa(entry.Number), pptxRunStyle{Size: layout.Size, Bold: true, Color: pptxOnBlue})))
		title, _ := pptxFitText(entry.Title, columnW-numberW-gap, 1, pptxCharEm, layout.Size)
		s.text("Index entry", ex+numberW+gap+4, ey, columnW-numberW-gap-4, layout.Pitch, "t", pptxPara("", false, 0, pptxRun(title, pptxRunStyle{Size: layout.Size, Color: pptxWhite})))
	}
	if more > 0 {
		ex, ey := place(len(entries))
		s.text("Index more", ex+numberW+gap+4, ey, columnW-numberW-gap-4, layout.Pitch, "t", pptxPara("", false, 0, pptxRun("+"+strconv.Itoa(more)+" more", pptxRunStyle{Size: layout.Size, Italic: true, Color: pptxOnBlueTag})))
	}
}

// content is a content slide: header, the main content (left, or full
// width with no KEY POINTS), the KEY POINTS card and the provenance line.
func (s *pptxShapes) content(slide pptxSlide, imageRel string) {
	s.shape("Top bar", "rect", 0, 0, 960, 6, pptxBlue, 0, "")
	if eyebrow := strings.TrimSpace(slide.Eyebrow); eyebrow != "" {
		eyebrow, _ = pptxFitText(strings.ToUpper(eyebrow), pptxFullW, 1, pptxBoldCharEm, 9.5)
		s.text("Eyebrow", pptxMarginPt, 11, pptxFullW, 12, "ctr", pptxPara("", false, 0, pptxRun(eyebrow, pptxRunStyle{Size: 9.5, Bold: true, Color: pptxSlate, Spacing: 100})))
	}
	title, size := pptxFitText(slide.Title, pptxFullW, 1, pptxBoldCharEm, 27, 24, 21, 18)
	s.text("Title", pptxMarginPt, 23, pptxFullW, 38, "ctr", pptxPara("", false, 0, pptxRun(title, pptxRunStyle{Size: size, Bold: true, Color: pptxInk})))
	if subtitle := strings.TrimSpace(slide.Subtitle); subtitle != "" {
		subtitle, size = pptxFitText(subtitle, pptxFullW, 1, pptxProseEm, 13, 11.5)
		s.text("Subtitle", pptxMarginPt, 62, pptxFullW, 22, "ctr", pptxPara("", false, 0, pptxRun(subtitle, pptxRunStyle{Size: size, Italic: true, Color: pptxSlate})))
	}
	mainW := pptxFullW
	if len(slide.Points) > 0 || slide.PointsMore > 0 {
		mainW = pptxMainW
		s.keyPoints(slide.Points, slide.PointsMore)
	}
	top, height := pptxContentTopPt, pptxContentBotPt-pptxContentTopPt
	stacked := len(slide.Stack) > 0 || (len(slide.Facts) > 0 && slide.Table != nil)
	switch {
	case slide.Figure != nil && slide.Figure2 != nil:
		// Two figures stacked, each in half the height.
		half := (height - 12) / 2
		s.picture(slide.Figure, imageRel, pptxMarginPt, top, mainW, half)
		s.picture(slide.Figure2, "rId4", pptxMarginPt, top+half+12, mainW, half)
	case slide.Figure != nil && slide.Table != nil:
		// A figure over a short table: the table at its packed height, the
		// figure in what is left.
		tableH := pptxPackedTableHeight(slide.Table) - pptxStackGap
		figureH := s.picture(slide.Figure, imageRel, pptxMarginPt, top, mainW, height-tableH-pptxStackGap)
		s.table(slide.Table, pptxMarginPt, top+figureH+pptxStackGap, mainW, tableH)
	case slide.Figure != nil:
		s.picture(slide.Figure, imageRel, pptxMarginPt, top, mainW, height)
	case len(slide.Facts) > 0 && len(slide.Findings) > 0:
		// A row of stat cards over a row of findings.
		cardsH := pptxSlideCardsHeight(slide, mainW)
		s.statCards(slide.FactsCaption, slide.Facts, pptxMarginPt, top, mainW, cardsH)
		rest := height - cardsH - pptxStackGap
		s.findingCards(slide.Findings, pptxMarginPt, top+cardsH+pptxStackGap, mainW, math.Min(rest, 2*220+pptxStackGap))
	case stacked:
		// Stat cards and short tables one under another, each at its
		// estimated height.
		y := top
		if len(slide.Facts) > 0 {
			cardsH := pptxSlideCardsHeight(slide, mainW)
			s.statCards(slide.FactsCaption, slide.Facts, pptxMarginPt, y, mainW, cardsH)
			y += cardsH + pptxStackGap
		}
		for _, table := range append([]*pptxTable{slide.Table}, slide.Stack...) {
			if table == nil {
				continue
			}
			tableH := pptxPackedTableHeight(table) - pptxStackGap
			s.table(table, pptxMarginPt, y, mainW, tableH)
			y += tableH + pptxStackGap
		}
	case slide.Table != nil:
		s.table(slide.Table, pptxMarginPt, top, mainW, height)
	case len(slide.Findings) > 0:
		s.findingCards(slide.Findings, pptxMarginPt, top, mainW, height)
	case len(slide.Compact) > 0:
		s.compactCards(slide.Compact, pptxMarginPt, top, mainW, height)
	case len(slide.Facts) > 0:
		s.statCards(slide.FactsCaption, slide.Facts, pptxMarginPt, top, mainW, height)
	case len(slide.Lines) > 0:
		s.linesCard(slide.LinesHeading, slide.Lines, pptxMarginPt, top, mainW, height)
	}
	if scope := strings.TrimSpace(slide.Scope); scope != "" {
		scope, _ = pptxFitText(scope, pptxFullW, 2, pptxProseEm, 7.5)
		s.text("Source", pptxMarginPt, 495, pptxFullW, 22, "t", pptxPara("", false, 0, pptxRun(scope, pptxRunStyle{Size: 7.5, Italic: true, Color: pptxSlate})))
	}
}

// keyPoints is the KEY POINTS card: facts as "Label — value" bullets with
// the value in its tone's colour, sentences as plain bullets, and a line
// saying how many more are in the speaker notes.
func (s *pptxShapes) keyPoints(points []pptxPoint, more int) {
	s.shape("Key points card", "roundRect", pptxCardX, pptxContentTopPt, pptxCardW, pptxContentBotPt-pptxContentTopPt, pptxWhite, 0, pptxBorder)
	s.text("Key points heading", pptxCardX+15, pptxContentTopPt+14, pptxPointsTextW, 16, "ctr", pptxPara("", false, 0, pptxRun("KEY POINTS", pptxRunStyle{Size: 11.5, Bold: true, Color: pptxDeepBlue, Spacing: 100})))
	var paragraphs []string
	for _, point := range points {
		style := pptxRunStyle{Size: pptxPointsSize, Color: pptxInk}
		if point.Label == "" {
			paragraphs = append(paragraphs, pptxPara("", true, pptxPointsGap, pptxRun(pptxTruncate(point.Text, pptxPointMaxRunes), style)))
			continue
		}
		label := pptxTruncate(point.Label, 120)
		value := pptxTruncate(point.Text, max(8, pptxPointMaxRunes-utf8.RuneCountInString(label)-3))
		valueStyle := pptxRunStyle{Size: pptxPointsSize, Bold: true, Color: pptxToneColor(point.Tone)}
		paragraphs = append(paragraphs, pptxPara("", true, pptxPointsGap, pptxRun(label+" — ", style), pptxRun(value, valueStyle)))
	}
	if more > 0 {
		paragraphs = append(paragraphs, pptxPara("", false, 0, pptxRun(pptxCount(more, "more key point is", "more key points are")+" in the speaker notes.", pptxRunStyle{Size: pptxPointsSize, Italic: true, Color: pptxSlate})))
	}
	s.text("Key points", pptxCardX+15, 134, pptxPointsTextW, pptxPointsH, "t", paragraphs...)
}

// picture places a figure in the box, keeping its aspect ratio, centred
// across and top-aligned, and returns the height it takes.
func (s *pptxShapes) picture(chart *reportDocumentChart, relID string, x, y, w, h float64) float64 {
	width, height := w, h
	if chart.Width > 0 && chart.Height > 0 {
		if scaled := w * float64(chart.Height) / float64(chart.Width); scaled <= h {
			height = scaled
		} else {
			width = h * float64(chart.Width) / float64(chart.Height)
		}
	}
	fmt.Fprintf(&s.body, `<p:pic><p:nvPicPr><p:cNvPr id="%d" name="Figure" descr="%s"/><p:cNvPicPr><a:picLocks noChangeAspect="1"/></p:cNvPicPr><p:nvPr/></p:nvPicPr><p:blipFill><a:blip r:embed="%s"/><a:stretch><a:fillRect/></a:stretch></p:blipFill><p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:ln w="9525"><a:solidFill><a:srgbClr val="%s"/></a:solidFill></a:ln></p:spPr></p:pic>`,
		s.nextID(), pptxText(chart.Title), relID, pptxEMU(x+(w-width)/2), pptxEMU(y), pptxEMU(width), pptxEMU(height), pptxBorder)
	return height
}

// pptxCellTone reads a status cell's tone from its text.
func pptxCellTone(text string) string {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "pass", "passed", "met", "ok", "good", "healthy":
		return "good"
	case "fail", "failed", "breached", "not met", "error", "bad":
		return "bad"
	case "warn", "warning", "at risk", "conditional", "degraded":
		return "warn"
	}
	return ""
}

// pptxTableType is a table's body and header sizes by its column count.
func pptxTableType(columns int) (body, header float64) {
	switch {
	case columns <= 6:
		return 9.5, 10
	case columns <= 9:
		return 8.5, 9
	default:
		return 7.5, 8
	}
}

// pptxColumnWidths shares width among the columns by their longest text,
// each at least wide enough for a few characters.
func pptxColumnWidths(table *pptxTable, columns int, width, size float64) []float64 {
	weights := make([]float64, columns)
	total := 0.0
	for index := range weights {
		longest := 0.0
		if index < len(table.Columns) {
			// A header may wrap to two lines.
			longest = math.Ceil(pptxTextUnits(table.Columns[index], pptxCharEm) / 2)
		}
		for _, row := range table.Rows {
			if index < len(row) {
				longest = math.Max(longest, pptxTextUnits(row[index], pptxCharEm))
			}
		}
		weights[index] = math.Min(32, math.Max(4, longest))
		total += weights[index]
	}
	minimum := math.Min(width/float64(columns), 4*size*pptxCharEm+10)
	spare := width - minimum*float64(columns)
	out := make([]float64, columns)
	for index, weight := range weights {
		out[index] = minimum + spare*weight/total
	}
	return out
}

// table draws a table: a navy header row, zebra body rows with hairline
// borders, numbers right-aligned and the first column left-aligned; every
// cell is cut to the lines its row has room for.
func (s *pptxShapes) table(table *pptxTable, x, y, w, h float64) {
	columns := max(1, len(table.Columns))
	if caption := strings.TrimSpace(table.Caption); caption != "" {
		caption, _ = pptxFitText(caption, w, 1, pptxBoldCharEm, 11)
		s.text("Caption", x, y, w, 16, "ctr", pptxPara("", false, 0, pptxRun(caption, pptxRunStyle{Size: 11, Bold: true, Color: pptxDeepBlue})))
		y += 20
		h -= 20
	}
	bodySize, headerSize := pptxTableType(columns)
	const padX, padY = 5.0, 3.0
	headerH := 2*headerSize*pptxLineHeight + 2*padY
	bodyLines := 1
	rowH := bodySize*pptxLineHeight + 2*padY + 5
	if rows := len(table.Rows); rows > 0 {
		budget := (h - headerH) / float64(rows)
		bodyLines = max(1, min(3, int((budget-2*padY)/(bodySize*pptxLineHeight))))
		rowH = math.Min(math.Max(rowH, 20), budget)
	}
	widths := pptxColumnWidths(table, columns, w, bodySize)
	numeric := func(index int) bool { return index > 0 && index < len(table.Numeric) && table.Numeric[index] }
	cell := func(text string, index int, right bool, size float64, lines int, bold bool, color, fill string) string {
		align := ""
		// A numeric column's sentence (a verdict's explanation in a
		// Measure/Value table) reads left-aligned like text.
		if right && utf8.RuneCountInString(text) <= 32 {
			align = "r"
		}
		text = pptxTruncate(text, pptxMaxCellRunes)
		text, _ = pptxFitText(text, widths[index]-2*padX, lines, pptxCharEm, size)
		border := func(side string) string {
			return `<a:` + side + ` w="6350"><a:solidFill><a:srgbClr val="` + pptxBorder + `"/></a:solidFill></a:` + side + `>`
		}
		return `<a:tc><a:txBody><a:bodyPr/><a:lstStyle/>` + pptxPara(align, false, 0, pptxRun(text, pptxRunStyle{Size: size, Bold: bold, Color: color})) + `</a:txBody>` +
			fmt.Sprintf(`<a:tcPr marL="%d" marR="%d" marT="%d" marB="%d" anchor="ctr">`, pptxEMU(padX), pptxEMU(padX), pptxEMU(padY), pptxEMU(padY)) +
			border("lnL") + border("lnR") + border("lnT") + border("lnB") +
			`<a:solidFill><a:srgbClr val="` + fill + `"/></a:solidFill></a:tcPr></a:tc>`
	}
	var grid, rows strings.Builder
	for _, width := range widths {
		fmt.Fprintf(&grid, `<a:gridCol w="%d"/>`, pptxEMU(width))
	}
	fmt.Fprintf(&rows, `<a:tr h="%d">`, pptxEMU(headerSize*pptxLineHeight+2*padY+6))
	for index := 0; index < columns; index++ {
		label := ""
		if index < len(table.Columns) {
			label = table.Columns[index]
		}
		rows.WriteString(cell(label, index, numeric(index), headerSize, 2, true, pptxWhite, pptxInk))
	}
	rows.WriteString(`</a:tr>`)
	for rowIndex, row := range table.Rows {
		fill := pptxWhite
		if rowIndex%2 == 1 {
			fill = pptxZebra
		}
		fmt.Fprintf(&rows, `<a:tr h="%d">`, pptxEMU(rowH))
		for index := 0; index < columns; index++ {
			text := ""
			if index < len(row) {
				text = row[index]
			}
			color, bold := pptxInk, false
			tone := ""
			if rowIndex < len(table.Tones) && index < len(table.Tones[rowIndex]) {
				tone = table.Tones[rowIndex][index]
			}
			if tone == "" && rowIndex >= len(table.Tones) && index > 0 {
				// A row without explicit tones (a captured or series
				// table's) reads a status cell's text; the item column never.
				tone = pptxCellTone(text)
			}
			if tone != "" {
				color, bold = pptxToneColor(tone), true
			}
			right := numeric(index)
			if rowIndex < len(table.NumericCells) && index < len(table.NumericCells[rowIndex]) {
				right = index > 0 && table.NumericCells[rowIndex][index]
			}
			rows.WriteString(cell(text, index, right, bodySize, bodyLines, bold, color, fill))
		}
		rows.WriteString(`</a:tr>`)
	}
	totalW := 0.0
	for _, width := range widths {
		totalW += width
	}
	fmt.Fprintf(&s.body, `<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="%d" name="Table"/><p:cNvGraphicFramePr><a:graphicFrameLocks noGrp="1"/></p:cNvGraphicFramePr><p:nvPr/></p:nvGraphicFramePr><p:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></p:xfrm><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/table"><a:tbl><a:tblPr firstRow="1" bandRow="1"/><a:tblGrid>%s</a:tblGrid>%s</a:tbl></a:graphicData></a:graphic></p:graphicFrame>`,
		s.nextID(), pptxEMU(x), pptxEMU(y), pptxEMU(totalW), pptxEMU(headerSize*pptxLineHeight+2*padY+6+rowH*float64(len(table.Rows))), grid.String(), rows.String())
}

// pptxStatColumns is the stat-card grid's column count for n cards in a
// box of the given width.
func pptxStatColumns(n int, width float64) int {
	limit := 4
	if width < pptxFullW {
		limit = 3
	}
	switch {
	case n <= limit:
		return max(1, n)
	case n <= 6 && limit == 4:
		return 3
	case n == 4:
		return 2
	}
	return limit
}

// statCards lays facts out as stat cards: a white card with a tone bar on
// its left, the value large in the tone's colour, the label under it.
func (s *pptxShapes) statCards(caption string, facts []SnapshotFact, x, y, w, h float64) {
	const gap = 12.0
	if caption = strings.TrimSpace(caption); caption != "" {
		// What the cards count ("Headline metrics: Transactions · whole
		// run"), as the other formats state it above their tiles.
		caption, _ = pptxFitText(caption, w, 1, pptxProseEm, 11)
		s.text("Cards caption", x, y, w, 16, "ctr", pptxPara("", false, 0, pptxRun(caption, pptxRunStyle{Size: 11, Italic: true, Color: pptxSlate})))
		y += pptxCardsCaptionH
		h -= pptxCardsCaptionH
	}
	columns := pptxStatColumns(len(facts), w)
	rows := (len(facts) + columns - 1) / columns
	// A card is never wider than a third of the full width, so one or two
	// cards stay cards rather than banners.
	cardW := math.Min(290, (w-float64(columns-1)*gap)/float64(columns))
	cardH := math.Min(120, (h-float64(rows-1)*gap)/float64(rows))
	valueSize := math.Max(14, math.Min(30, math.Floor(cardH*0.36)))
	labelSize := 9.5
	if cardH >= 90 {
		labelSize = 11
	}
	for index, fact := range facts {
		cx := x + float64(index%columns)*(cardW+gap)
		cy := y + float64(index/columns)*(cardH+gap)
		tone := pptxToneColor(fact.Tone)
		s.shape("Stat card", "roundRect", cx, cy, cardW, cardH, pptxWhite, 0, pptxBorder)
		s.shape("Stat tone", "rect", cx, cy, 5, cardH, tone, 0, "")
		innerX, innerW := cx+16, cardW-26
		value, size := pptxFitText(fact.Value, innerW, 1, pptxBoldCharEm, valueSize, valueSize*0.8, math.Max(12, valueSize*0.6))
		valueH := size * 1.25
		top := cy + math.Max(6, (cardH-valueH-labelSize*pptxLineHeight*2-4)/2)
		s.text("Stat value", innerX, top, innerW, valueH, "b", pptxPara("", false, 0, pptxRun(value, pptxRunStyle{Size: size, Bold: true, Color: tone})))
		labelTop := top + valueH + 2
		labelLines := max(1, min(2, int((cy+cardH-6-labelTop)/(labelSize*pptxLineHeight))))
		label, _ := pptxFitText(fact.Label, innerW, labelLines, pptxProseEm, labelSize)
		s.text("Stat label", innerX, labelTop, innerW, cy+cardH-4-labelTop, "t", pptxPara("", false, 0, pptxRun(label, pptxRunStyle{Size: labelSize, Color: pptxSlate})))
	}
}

// pptxLinesLayout is how linesCard lays its lines out: one column, or two
// when the lines are short and many, at the largest type that holds them.
type pptxLinesLayout struct {
	// TextTop is where the text starts below the card's top; TextH the
	// height the text has.
	TextTop, TextH float64
	Columns        int
	PerColumn      int
	ColumnW        float64
	Size           float64
	// Tallest is the height the tallest column's shown lines take.
	Tallest float64
	// Shown are the lines drawn, as drawn (a two-column line fitted to one
	// line); Cut says a shown line was shortened.
	Shown []string
	Cut   bool
}

// Fits says every line is shown whole.
func (layout pptxLinesLayout) Fits(lines []string) bool {
	return len(layout.Shown) == len(lines) && !layout.Cut
}

// whole counts the lines shown unshortened.
func (layout pptxLinesLayout) whole(lines []string) int {
	count := 0
	for index, shown := range layout.Shown {
		if shown == lines[index] {
			count++
		}
	}
	return count
}

// pptxLayoutLines lays lines out in a linesCard of w by h: the column
// choice, the type size and the lines shown. The deck sizes a text slide's
// card with it before drawing (pptxLinesCardFits). More than seven lines
// try both one and two columns and keep the layout that shows more lines
// whole (two columns on a tie when every line is short), so one long line
// does not halve the card.
func pptxLayoutLines(heading string, lines []string, w, h float64) pptxLinesLayout {
	one := pptxLayoutLinesIn(heading, lines, w, h, 1)
	if len(lines) <= 7 {
		return one
	}
	two := pptxLayoutLinesIn(heading, lines, w, h, 2)
	longest := 0.0
	for _, line := range lines {
		longest = math.Max(longest, pptxTextUnits(line, pptxProseEm))
	}
	oneWhole, twoWhole := one.whole(lines), two.whole(lines)
	if twoWhole > oneWhole || (twoWhole == oneWhole && longest <= 60) {
		return two
	}
	return one
}

func pptxLayoutLinesIn(heading string, lines []string, w, h float64, columns int) pptxLinesLayout {
	layout := pptxLinesLayout{TextTop: 16, Columns: columns}
	if heading != "" {
		layout.TextTop = 40
	}
	layout.TextH = h - 14 - layout.TextTop
	layout.ColumnW = (w - 36 - float64(layout.Columns-1)*24) / float64(layout.Columns)
	layout.PerColumn = max(1, (len(lines)+layout.Columns-1)/layout.Columns)
	for _, candidate := range []float64{14, 13, 12, 11, 10} {
		layout.Size = candidate
		layout.Shown = layout.Shown[:0]
		layout.Cut = false
		used := 0.0
		layout.Tallest = 0
		for index, line := range lines {
			drawn := pptxTruncate(line, 600)
			if layout.Columns == 2 {
				drawn, _ = pptxFitText(drawn, layout.ColumnW-pptxPointsIndent, 1, pptxProseEm, candidate)
			}
			if index%layout.PerColumn == 0 {
				used = 0
			}
			used += float64(pptxLines(drawn, layout.ColumnW-pptxPointsIndent, candidate, pptxProseEm))*candidate*pptxLineHeight + 6
			if used > layout.TextH {
				break
			}
			layout.Tallest = math.Max(layout.Tallest, used)
			layout.Shown = append(layout.Shown, drawn)
			layout.Cut = layout.Cut || drawn != line
		}
		if len(layout.Shown) == len(lines) {
			break
		}
	}
	return layout
}

// pptxLinesCardFits says a text slide's card (full width, the content
// height) shows every line whole.
func pptxLinesCardFits(heading string, lines []string) bool {
	return pptxLayoutLines(heading, lines, pptxFullW, pptxContentBotPt-pptxContentTopPt).Fits(lines)
}

// linesCard is a white card of bullets under a heading, in two columns
// when the lines are short and many; the type shrinks to fit and lines
// that still do not fit are counted.
func (s *pptxShapes) linesCard(heading string, lines []string, x, y, w, h float64) {
	layout := pptxLayoutLines(heading, lines, w, h)
	textTop, textH := y+layout.TextTop, layout.TextH
	columns, perColumn, columnW, size := layout.Columns, layout.PerColumn, layout.ColumnW, layout.Size
	shown, tallest := layout.Shown, layout.Tallest
	if len(shown) < len(lines) {
		shown = shown[:max(0, len(shown)-1)]
		tallest = textH
	}
	// The card fits its text (the whole box when it is full).
	cardH := math.Min(h, math.Max(120, textTop-y+tallest+18))
	s.shape("Card", "roundRect", x, y, w, cardH, pptxWhite, 0, pptxBorder)
	if heading != "" {
		s.text("Card heading", x+18, y+14, w-36, 16, "ctr", pptxPara("", false, 0, pptxRun(heading, pptxRunStyle{Size: 11.5, Bold: true, Color: pptxDeepBlue, Spacing: 100})))
	}
	for column := 0; column < columns; column++ {
		var paragraphs []string
		for index := column * perColumn; index < min(len(shown), (column+1)*perColumn); index++ {
			paragraphs = append(paragraphs, pptxPara("", true, 6, pptxRun(shown[index], pptxRunStyle{Size: size, Color: pptxInk})))
		}
		if column == columns-1 && len(shown) < len(lines) {
			paragraphs = append(paragraphs, pptxPara("", false, 0, pptxRun(pptxCount(len(lines)-len(shown), "more note is", "more notes are")+" not shown.", pptxRunStyle{Size: size, Italic: true, Color: pptxSlate})))
		}
		if len(paragraphs) > 0 {
			s.text("Card text", x+18+float64(column)*(columnW+24), textTop, columnW, y+cardH-12-textTop, "t", paragraphs...)
		}
	}
}
