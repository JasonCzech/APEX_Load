package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/storage"
	xhtml "golang.org/x/net/html"
)

// confluenceTemplatePageTitle is the title of a template's run-end page
// (EX6.4): the run, the template, a short stable id of the template and the
// run id. The id keeps two templates whose names share their first 60
// characters (or are equal) on separate pages, and the run id keeps the page
// apart from the run's fixed automatic page. The run name is cut so the
// title stays within Confluence's 255-character limit. The page is found
// again by its title on a retry, so the first attempt's title is kept on the
// row and reused (a template renamed between attempts keeps its page).
func confluenceTemplatePageTitle(report *RunArchiveReport, testID, templateName, templateID string) string {
	name := strings.Join(strings.Fields(sanitizeDOCXText(templateName)), " ")
	if runes := []rune(name); len(runes) > 60 {
		name = strings.TrimSpace(string(runes[:60]))
	}
	if name == "" {
		name = "Report"
	}
	if short := confluenceTemplateShortID(templateID); short != "" {
		name += " [" + short + "]"
	}
	base := confluencePageTitle(report, testID)
	suffix := fmt.Sprintf(" — %s — APEX Load run %s", name, testID)
	run := []rune(strings.TrimSuffix(base, " — APEX Load run "+testID))
	if budget := confluenceTitleMaxRunes - utf8.RuneCountInString(suffix); len(run) > budget {
		run = run[:max(budget, 0)]
	}
	return strings.TrimSpace(string(run)) + suffix
}

// confluenceTitleMaxRunes is the longest page title Confluence accepts.
const confluenceTitleMaxRunes = 255

// confluenceTemplateShortID is the first 8 characters of a template id
// (server-assigned UUIDs), letters and digits only.
func confluenceTemplateShortID(id string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(id) {
		if b.Len() == 8 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// confluenceStorageMaxBytes bounds a template page body.
const confluenceStorageMaxBytes = 2 << 20

// confluenceStorageElements are the elements a converted report keeps, each
// without attributes (table cells keep colspan and rowspan); any other
// element is unwrapped to its content.
var confluenceStorageElements = map[string]bool{
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"p": true, "br": true, "hr": true, "strong": true, "b": true, "em": true, "i": true, "code": true, "pre": true, "blockquote": true,
	"ul": true, "ol": true, "li": true, "table": true, "thead": true, "tbody": true, "tr": true, "th": true, "td": true,
}

// confluenceStorageDropped are the subtrees a converted report leaves out:
// document head, scripts, styles, figures and controls. Table captions are
// written before their table instead (Confluence storage has no caption).
var confluenceStorageDropped = map[string]bool{
	"head": true, "script": true, "style": true, "svg": true, "noscript": true, "template": true, "nav": true, "button": true,
	"form": true, "input": true, "select": true, "textarea": true, "iframe": true, "object": true, "embed": true, "img": true, "canvas": true,
	"caption": true,
}

// confluenceStorageMaxSpan bounds a kept colspan or rowspan.
const confluenceStorageMaxSpan = 1000

// confluenceStorageFromReportHTML converts a rendered report into the
// Confluence storage format: the body's headings, paragraphs, lists and
// tables, in document order, without attributes, scripts, styles, figures or
// the report's in-page navigation (skip and "back to contents" links); the
// page links to the full report. A table caption becomes a bold paragraph
// before its table; table cells keep their colspan and rowspan. Text is
// escaped as it is written, so nothing from the report reaches the page as
// markup.
func confluenceStorageFromReportHTML(document []byte) (string, error) {
	return confluenceStorageFromReportHTMLWithCharts(document, nil)
}

// confluenceStorageFromReportHTMLWithCharts extends confluenceStorageFromReportHTML
// by turning any matched <svg> or <img data-chart-id="..."> node into an
// <ac:image><ri:attachment ... /></ac:image> referencing the uploaded chart PNG.
func confluenceStorageFromReportHTMLWithCharts(document []byte, chartFilenames map[string]string) (string, error) {
	root, err := xhtml.Parse(bytes.NewReader(document))
	if err != nil {
		return "", fmt.Errorf("read the rendered report: %w", err)
	}
	var b strings.Builder
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		switch n.Type {
		case xhtml.TextNode:
			b.WriteString(confluenceEscapeXML(n.Data))
			return
		case xhtml.CommentNode, xhtml.DoctypeNode:
			return
		case xhtml.ElementNode:
			tag := strings.ToLower(n.Data)
			if len(chartFilenames) > 0 && (tag == "svg" || tag == "img") {
				var chartKey string
				if id := strings.TrimSpace(attr(n, "data-chart-id")); id != "" {
					chartKey = docxChartIDKey(id)
				} else if tag == "svg" {
					chartKey = strings.TrimSpace(attr(n, "aria-label"))
				}
				if filename := chartFilenames[chartKey]; filename != "" {
					alt := firstNonEmptyReportText(strings.TrimSpace(attr(n, "aria-label")), strings.TrimSpace(attr(n, "alt")), strings.TrimSpace(attr(n, "title")), "Chart")
					fmt.Fprintf(&b, `<p><ac:image ac:alt="%s"><ri:attachment ri:filename="%s"/></ac:image></p>`, confluenceEscapeXML(alt), confluenceEscapeXML(filename))
					return
				}
			}
			if confluenceStorageDropped[tag] || hasClass(n, "back-link") || hasClass(n, "skip-link") {
				return
			}
			if tag == "table" {
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					if child.Type == xhtml.ElementNode && strings.EqualFold(child.Data, "caption") {
						if text := nodeText(child); text != "" {
							b.WriteString("<p><strong>" + confluenceEscapeXML(text) + "</strong></p>")
						}
					}
				}
			}
			if confluenceStorageElements[tag] {
				if tag == "br" || tag == "hr" {
					b.WriteString("<" + tag + "/>")
					return
				}
				b.WriteString("<" + tag + confluenceStorageCellSpans(n, tag) + ">")
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					walk(child)
				}
				b.WriteString("</" + tag + ">")
				return
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	out := b.String()
	if len(out) > confluenceStorageMaxBytes {
		return "", fmt.Errorf("the report is %d bytes as a Confluence page; the limit is %d", len(out), confluenceStorageMaxBytes)
	}
	return out, nil
}

// confluenceStorageCellSpans is a table cell's colspan and rowspan, each a
// whole number from 2 to confluenceStorageMaxSpan, rewritten from the parsed
// value; anything else is left out.
func confluenceStorageCellSpans(n *xhtml.Node, tag string) string {
	if tag != "th" && tag != "td" {
		return ""
	}
	out := ""
	for _, name := range []string{"colspan", "rowspan"} {
		value, err := strconv.Atoi(strings.TrimSpace(attr(n, name)))
		if err == nil && value > 1 && value <= confluenceStorageMaxSpan {
			out += " " + name + `="` + strconv.Itoa(value) + `"`
		}
	}
	return out
}

// reportAutoConfluencePageLookup finds a template page by its title on one
// connection: its link, or found false when no page of that title is under
// the connection's parent. A variable so tests can stand in for Confluence.
var reportAutoConfluencePageLookup = func(ctx context.Context, s *Server, c *storage.ConfluenceConnection, title string) (string, bool, error) {
	client, err := s.confluenceHTTPClient(c)
	if err != nil {
		return "", false, err
	}
	token, err := s.confluenceToken(ctx, c)
	if err != nil {
		return "", false, err
	}
	page, err := findConfluenceRunPage(ctx, client, c, token, title)
	if err != nil || page == nil || page.ID == "" {
		return "", false, err
	}
	return confluenceCanonicalPageURL(c, page.ID, page.Links.Base, page.Links.WebUI), true, nil
}

// findReportAutoConfluencePages looks a template's run-end page up by the
// title a row kept, on every destination of the run's project (a claim that
// went stale on its last attempt may have published it). links are the
// destinations the page was found on, out of destinations; the page is on
// every destination when len(links) == destinations > 0. An error is a
// lookup that failed, so whether the page was published there is unknown
// (the links found elsewhere are still returned).
func (s *Server) findReportAutoConfluencePages(ctx context.Context, projectID, title string) (links []string, destinations int, err error) {
	targets, err := s.reportAutoConfluenceDestinations(projectID)
	if err != nil || len(targets) == 0 {
		return nil, 0, err
	}
	links = make([]string, 0, len(targets))
	var failures []error
	for _, c := range targets {
		link, ok, err := reportAutoConfluencePageLookup(ctx, s, c, title)
		switch {
		case err != nil:
			failures = append(failures, fmt.Errorf("%s: %w", c.Name, err))
		case ok:
			links = append(links, link)
		}
	}
	return links, len(targets), errors.Join(failures...)
}
