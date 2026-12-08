package api

import (
	"bytes"
	"fmt"
	"html"
	"strings"

	xhtml "golang.org/x/net/html"
)

// confluenceTemplatePageTitle is the title of a template's run-end page
// (EX6.4): the run, the template and the run id, so it never collides with
// the run's fixed automatic page.
func confluenceTemplatePageTitle(report *RunArchiveReport, testID, templateName string) string {
	name := strings.TrimSpace(templateName)
	if runes := []rune(name); len(runes) > 60 {
		name = string(runes[:60])
	}
	base := confluencePageTitle(report, testID)
	if name == "" {
		return base
	}
	run := strings.TrimSuffix(base, " — APEX Load run "+testID)
	return fmt.Sprintf("%s — %s — APEX Load run %s", run, name, testID)
}

// confluenceStorageMaxBytes bounds a template page body.
const confluenceStorageMaxBytes = 2 << 20

// confluenceStorageElements are the elements a converted report keeps, each
// without attributes; any other element is unwrapped to its content.
var confluenceStorageElements = map[string]bool{
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"p": true, "br": true, "hr": true, "strong": true, "b": true, "em": true, "i": true, "code": true, "pre": true, "blockquote": true,
	"ul": true, "ol": true, "li": true, "table": true, "thead": true, "tbody": true, "tr": true, "th": true, "td": true,
}

// confluenceStorageDropped are the subtrees a converted report leaves out:
// document head, scripts, styles, figures and controls.
var confluenceStorageDropped = map[string]bool{
	"head": true, "script": true, "style": true, "svg": true, "noscript": true, "template": true, "nav": true, "button": true,
	"form": true, "input": true, "select": true, "textarea": true, "iframe": true, "object": true, "embed": true, "img": true, "canvas": true,
}

// confluenceStorageFromReportHTML converts a rendered report into the
// Confluence storage format: the body's headings, paragraphs, lists and
// tables, in document order, without attributes, scripts, styles or figures
// (the page links to the full report). Text is escaped as it is written, so
// nothing from the report reaches the page as markup.
func confluenceStorageFromReportHTML(document []byte) (string, error) {
	root, err := xhtml.Parse(bytes.NewReader(document))
	if err != nil {
		return "", fmt.Errorf("read the rendered report: %w", err)
	}
	var b strings.Builder
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		switch n.Type {
		case xhtml.TextNode:
			b.WriteString(html.EscapeString(n.Data))
			return
		case xhtml.CommentNode, xhtml.DoctypeNode:
			return
		case xhtml.ElementNode:
			tag := strings.ToLower(n.Data)
			if confluenceStorageDropped[tag] {
				return
			}
			if confluenceStorageElements[tag] {
				if tag == "br" || tag == "hr" {
					b.WriteString("<" + tag + "/>")
					return
				}
				b.WriteString("<" + tag + ">")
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
