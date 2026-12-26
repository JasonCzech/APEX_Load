package api

import (
	"math"
	"strings"
)

// Stacked cards and tables, finding cards and compact "At a glance" cards
// for the deck (report_pptx_layout.go draws the rest).

// pptxStackGap separates stacked cards and tables.
const pptxStackGap = 12.0

// pptxStackedCardHeight is a stat card's height above tables.
const pptxStackedCardHeight = 74.0

// pptxStackedCardsHeight is the height of n stat cards above tables.
func pptxStackedCardsHeight(n int, width float64) float64 {
	columns := pptxStatColumns(n, width)
	rows := (n + columns - 1) / columns
	return float64(rows)*pptxStackedCardHeight + float64(rows-1)*pptxStackGap
}

// pptxCardsCaptionH is the height of the caption over a row of stat cards.
const pptxCardsCaptionH = 20.0

// pptxSlideCardsHeight is the height of a slide's stat cards above tables,
// with their caption.
func pptxSlideCardsHeight(slide pptxSlide, width float64) float64 {
	height := pptxStackedCardsHeight(len(slide.Facts), width)
	if strings.TrimSpace(slide.FactsCaption) != "" {
		height += pptxCardsCaptionH
	}
	return height
}

// pptxPackedTableHeight is a short table's height in a stack (its caption,
// a header of up to two lines, one-line rows, and the gap after it).
func pptxPackedTableHeight(table *pptxTable) float64 {
	_, headerSize := pptxTableType(max(1, len(table.Columns)))
	height := 2*headerSize*pptxLineHeight + 6 + 20*float64(max(1, len(table.Rows))) + pptxStackGap
	if strings.TrimSpace(table.Caption) != "" {
		height += 20
	}
	return height
}

// pptxSlideStackHeight is how much of the content height a slide's cards
// and tables take.
func pptxSlideStackHeight(slide pptxSlide, width float64) float64 {
	used := 0.0
	if len(slide.Facts) > 0 {
		used += pptxSlideCardsHeight(slide, width) + pptxStackGap
	}
	if slide.Table != nil {
		used += pptxPackedTableHeight(slide.Table)
	}
	for _, table := range slide.Stack {
		used += pptxPackedTableHeight(table)
	}
	return used
}

// pptxToneTint is a tone's light fill.
var pptxToneTint = map[string]string{"good": "ECFCCB", "warn": "FEF3C7", "bad": "FCE7F3", "neutral": "E0F2FE"}

func pptxToneTintColor(tone string) string {
	if tint, ok := pptxToneTint[tone]; ok {
		return tint
	}
	return pptxToneTint["neutral"]
}

// pptxFindingColumns is the finding grid's column count for a width.
func pptxFindingColumns(width float64) int {
	if width < pptxFullW {
		return 2
	}
	return 3
}

// pptxFitParagraphs keeps as much of each paragraph as fits lines lines in
// all, cutting the last one kept with an ellipsis.
func pptxFitParagraphs(paragraphs []string, width, size float64, lines int) []string {
	var out []string
	for _, paragraph := range paragraphs {
		paragraph = strings.TrimSpace(paragraph)
		if paragraph == "" {
			continue
		}
		if lines <= 0 {
			break
		}
		need := pptxLines(paragraph, width, size, pptxProseEm)
		if need > lines {
			paragraph, _ = pptxFitText(paragraph, width, lines, pptxProseEm, size)
			need = lines
		}
		out = append(out, paragraph)
		lines -= need
	}
	return out
}

// pptxFindingBodySize is the type size of a finding card's text.
const pptxFindingBodySize = 9.5

// pptxFindingRows is how many cards a row of findings has and how high each row is:
// what its longest text needs. Rows that need more than h get their share of it.
func pptxFindingRows(findings []pptxFinding, w, h float64) (columns int, heights []float64) {
	columns = pptxFindingColumns(w)
	least := (h - pptxStackGap) / 2
	if len(findings) <= columns {
		columns, least = max(len(findings), 1), h
	}
	least = math.Min(least, 220)
	cardW := (w - float64(columns-1)*pptxStackGap) / float64(columns)
	total := 0.0
	for start := 0; start < len(findings); start += columns {
		need := least
		for _, finding := range findings[start:min(start+columns, len(findings))] {
			lines, paragraphs := 0, strings.Split(finding.Body, "\n")
			for _, paragraph := range paragraphs {
				lines += pptxLines(paragraph, cardW-28, pptxFindingBodySize, pptxProseEm)
			}
			need = max(need, 92+float64(lines)*(pptxFindingBodySize*pptxLineHeight+1.5)+3*float64(len(paragraphs)))
		}
		heights = append(heights, need)
		total += need
	}
	if room := h - float64(len(heights)-1)*pptxStackGap; total > room {
		for i := range heights {
			heights[i] *= room / total
		}
	}
	return columns, heights
}

// pptxFindingsPerSlide is how many of the next findings one slide holds: two rows
// when their texts fit, else one, else as many wider cards as fit.
func pptxFindingsPerSlide(findings []pptxFinding, w float64) int {
	const h = pptxContentBotPt - pptxContentTopPt
	columns := pptxFindingColumns(w)
	two := min(2*columns, len(findings))
	if two <= columns {
		return pptxFindingsPerRow(findings, two, w, h)
	}
	// Judged with no limit, so that nothing is squeezed.
	total := pptxStackGap
	_, heights := pptxFindingRows(findings[:two], w, 1e6)
	for _, height := range heights {
		if height <= 220 {
			height = (h - pptxStackGap) / 2 // The least a row of two has.
		}
		total += height
	}
	if total > h {
		return pptxFindingsPerRow(findings, columns, w, h)
	}
	return two
}

// pptxFindingsPerRow is how many of the first most findings one row holds without
// cutting any of their texts; at least one.
func pptxFindingsPerRow(findings []pptxFinding, most int, w, h float64) int {
	for ; most > 1; most-- {
		if _, heights := pptxFindingRows(findings[:most], w, 1e6); heights[0] <= h {
			break
		}
	}
	return most
}

// findingCards lays findings out as cards: a tone bar, a severity chip and
// the finding's key, its title, and what was observed.
func (s *pptxShapes) findingCards(findings []pptxFinding, x, y, w, h float64) {
	columns, rows := pptxFindingRows(findings, w, h)
	cardW := (w - float64(columns-1)*pptxStackGap) / float64(columns)
	cardH := 0.0
	for index, finding := range findings {
		if index > 0 && index%columns == 0 {
			y += cardH + pptxStackGap
		}
		cardH = rows[index/columns]
		cx, cy := x+float64(index%columns)*(cardW+pptxStackGap), y
		tone := pptxToneColor(finding.Tone)
		s.shape("Finding card", "roundRect", cx, cy, cardW, cardH, pptxWhite, 0, pptxBorder)
		s.shape("Finding tone", "rect", cx, cy, 5, cardH, tone, 0, "")
		innerX, innerW := cx+16, cardW-28
		chip := strings.ToUpper(pptxTruncate(firstNonEmptyReportText(finding.Severity, "Finding"), 16))
		chipW := pptxTextUnits(chip, 0.62)*8*0.62 + 14
		s.shape("Severity chip", "roundRect", innerX, cy+14, chipW, 16, pptxToneTintColor(finding.Tone), 0, "")
		s.text("Severity", innerX, cy+14, chipW, 16, "ctr", pptxPara("ctr", false, 0, pptxRun(chip, pptxRunStyle{Size: 8, Bold: true, Color: tone, Spacing: 50})))
		if key := strings.TrimSpace(finding.Key); key != "" {
			key, _ = pptxFitText(key, innerW-chipW-8, 1, pptxBoldCharEm, 9)
			s.text("Finding key", innerX+chipW+8, cy+14, innerW-chipW-8, 16, "ctr", pptxPara("", false, 0, pptxRun(key, pptxRunStyle{Size: 9, Bold: true, Color: pptxSlate})))
		}
		title, size := pptxFitText(firstNonEmptyReportText(finding.Title, "Untitled finding"), innerW, 2, pptxBoldCharEm, 13, 11.5)
		s.text("Finding title", innerX, cy+38, innerW, 34, "t", pptxPara("", false, 0, pptxRun(title, pptxRunStyle{Size: size, Bold: true, Color: pptxInk})))
		const bodySize = pptxFindingBodySize
		bodyTop := cy + 78
		lines := int((cy + cardH - 12 - bodyTop) / (bodySize*pptxLineHeight + 1.5))
		var paragraphs []string
		for _, paragraph := range pptxFitParagraphs(strings.Split(finding.Body, "\n"), innerW, bodySize, lines) {
			paragraphs = append(paragraphs, pptxPara("", false, 3, pptxRun(paragraph, pptxRunStyle{Size: bodySize, Color: pptxSlate})))
		}
		if len(paragraphs) > 0 {
			s.text("Finding body", innerX, bodyTop, innerW, cy+cardH-10-bodyTop, "t", paragraphs...)
		}
	}
}

// Compact card type and bounds.
const (
	pptxCompactSize = 10.5
	// pptxCompactMaxH is the tallest compact card; a block whose items need
	// more is not compact (pptxBlockIsCompact).
	pptxCompactMaxH = 180.0
	// pptxCompactNarrowW is a compact card's width three a row across the
	// full width, the narrowest it is laid out at.
	pptxCompactNarrowW = (pptxFullW - 2*pptxStackGap) / 3
)

// pptxCompactCardHeight is the height a compact card's title and items
// need at a card width.
func pptxCompactCardHeight(card pptxCompactCard, cardW float64) float64 {
	height := 52.0
	for _, item := range card.Items {
		height += float64(pptxLines(pptxPointText(item), cardW-32-pptxPointsIndent, pptxCompactSize, pptxProseEm))*(pptxCompactSize*pptxLineHeight+1) + 4
	}
	return height
}

// compactCards lays near-empty sections out as small cards, each under its
// own title, two or three a row.
func (s *pptxShapes) compactCards(cards []pptxCompactCard, x, y, w, h float64) {
	columns := min(len(cards), pptxFindingColumns(w))
	rows := (len(cards) + columns - 1) / columns
	cardW := (w - float64(columns-1)*pptxStackGap) / float64(columns)
	const size = pptxCompactSize
	// Cards are as tall as their longest content needs, within bounds.
	needed := 0.0
	for _, card := range cards {
		needed = math.Max(needed, pptxCompactCardHeight(card, cardW))
	}
	cardH := math.Min(math.Max(84, math.Min(pptxCompactMaxH, needed)), (h-float64(rows-1)*pptxStackGap)/float64(rows))
	for index, card := range cards {
		cx := x + float64(index%columns)*(cardW+pptxStackGap)
		cy := y + float64(index/columns)*(cardH+pptxStackGap)
		s.shape("Compact card", "roundRect", cx, cy, cardW, cardH, pptxWhite, 0, pptxBorder)
		innerX, innerW := cx+16, cardW-32
		title, _ := pptxFitText(card.Title, innerW, 1, pptxBoldCharEm, 12.5)
		s.text("Compact title", innerX, cy+12, innerW, 20, "ctr", pptxPara("", false, 0, pptxRun(title, pptxRunStyle{Size: 12.5, Bold: true, Color: pptxDeepBlue})))
		lines := int((cardH - 52) / (size*pptxLineHeight + 1))
		var paragraphs []string
		for _, item := range card.Items {
			if lines <= 0 {
				break
			}
			need := min(lines, pptxLines(pptxPointText(item), innerW-pptxPointsIndent, size, pptxProseEm))
			lines -= need
			if item.Label == "" {
				text, _ := pptxFitText(item.Text, innerW-pptxPointsIndent, need, pptxProseEm, size)
				paragraphs = append(paragraphs, pptxPara("", true, 4, pptxRun(text, pptxRunStyle{Size: size, Color: pptxInk})))
				continue
			}
			label := pptxTruncate(item.Label, 60)
			value, _ := pptxFitText(item.Text, innerW-pptxPointsIndent, need, pptxProseEm, size)
			valueStyle := pptxRunStyle{Size: size, Bold: true, Color: pptxInk}
			if item.Tone != "" {
				valueStyle.Color = pptxToneColor(item.Tone)
			}
			paragraphs = append(paragraphs, pptxPara("", true, 4, pptxRun(label+": ", pptxRunStyle{Size: size, Color: pptxSlate}), pptxRun(value, valueStyle)))
		}
		if len(paragraphs) > 0 {
			s.text("Compact items", innerX, cy+40, innerW, cardH-50, "t", paragraphs...)
		}
	}
}
