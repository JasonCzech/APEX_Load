package api

import (
	"fmt"
	"html"
	"strings"

	"github.com/jasonczech/apexload/pkg/protocol/browser"
)

// exportPDFClass is added to <html> for the PDF export so the print stylesheet can
// keep the contents list (hidden when a person prints the on-screen report) and
// drop screen-only chrome.
const exportPDFClass = "export-pdf"

// reportPDFChromiumRenderer is a seam so tests that assert on the built-in text
// PDF can disable the Chromium path deterministically.
var reportPDFChromiumRenderer = renderRunArchiveReportPDFViaChromium

// renderRunArchiveReportPDFViaChromium prints the HTML report — the same document
// the HTML export produces — to a paginated PDF. It returns an error when headless
// Chromium is unavailable so callers can fall back to the built-in text renderer.
// The profile is resolved: a built-in one or one resolved from a report
// definition.
func renderRunArchiveReportPDFViaChromium(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) ([]byte, error) {
	if strings.TrimSpace(profile.ID) == "" {
		return nil, fmt.Errorf("report profile is not resolved")
	}
	body, err := renderRunArchiveHTMLReportForProfile(report, profile, annotations, manifest)
	if err != nil {
		return nil, err
	}
	footerLabel := profile.Label + " Report"
	if unit := profile.headerUnit(); unit != "" {
		footerLabel = unit + " · " + footerLabel
	}
	return renderReportHTMLDocumentToPDF(body, footerLabel)
}

// renderReportHTMLDocumentToPDF prints a finished report HTML document to a
// paginated Letter PDF through headless Chromium (JavaScript off, network
// blocked), with a footer naming footerLabel and the page count. It returns
// an error when Chromium is unavailable.
func renderReportHTMLDocumentToPDF(body []byte, footerLabel string) ([]byte, error) {
	doc := strings.Replace(string(body), "<html", "<html class=\""+exportPDFClass+"\"", 1)
	const style = `font-family:Helvetica,Arial,sans-serif;font-size:8px;color:#5b6875;width:100%;padding:0 14mm;`
	footer := `<div style="` + style + `display:flex;justify-content:space-between;">` +
		`<span>APEX Load · ` + html.EscapeString(footerLabel) + `</span>` +
		`<span>Page <span class="pageNumber"></span> of <span class="totalPages"></span></span></div>`
	return browser.RenderHTMLToPDF(doc, browser.HTMLPDFOptions{
		Format:         "Letter",
		HeaderTemplate: "<span></span>",
		FooterTemplate: footer,
	})
}
