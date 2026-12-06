package browser

import (
	"errors"
	"fmt"
	"strings"
	"time"

	playwright "github.com/mxschmitt/playwright-go"
)

// HTMLPDFOptions controls RenderHTMLToPDF.
type HTMLPDFOptions struct {
	// Format is a paper size such as "Letter" or "A4". Defaults to "Letter".
	Format string
	// HeaderTemplate / FooterTemplate use Chromium's print-template markup
	// (classes pageNumber, totalPages, title, date). Empty disables them.
	HeaderTemplate string
	FooterTemplate string
	// Timeout bounds the print itself (loading has its own 30 s limit);
	// zero means defaultHTMLPDFPrintTimeout. On timeout the page is closed,
	// which stops Chromium's work on it, and an error is returned.
	Timeout time.Duration
}

// defaultHTMLPDFPrintTimeout bounds a print so content that is costly to
// paint cannot hold the shared browser indefinitely.
const defaultHTMLPDFPrintTimeout = 60 * time.Second

// errHTMLPDFPrintTimeout is returned when a print outlives its timeout.
var errHTMLPDFPrintTimeout = errors.New("print report pdf: timed out")

// runWithDeadline runs printPDF, and when it has not returned within timeout
// calls abort (which must make printPDF return) and reports a timeout. The
// result of a print that finishes late is discarded.
func runWithDeadline(timeout time.Duration, printPDF func() ([]byte, error), abort func()) ([]byte, error) {
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := printPDF()
		done <- result{out, err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.out, r.err
	case <-timer.C:
		abort()
		return nil, errHTMLPDFPrintTimeout
	}
}

// RenderHTMLToPDF prints a self-contained HTML document to PDF with headless
// Chromium, so the PDF export is the same document as the HTML report with
// print pagination. JavaScript is disabled and every non-inline request is
// aborted: the input is rendered, never executed or allowed to reach the network.
func RenderHTMLToPDF(html string, opts HTMLPDFOptions) ([]byte, error) {
	activePoolOperations.Add(1)
	defer activePoolOperations.Add(-1)
	browser, err := getBrowserInstance("chromium", true)
	if err != nil {
		return nil, fmt.Errorf("start chromium: %w", err)
	}
	ctx, err := browser.NewContext(playwright.BrowserNewContextOptions{
		JavaScriptEnabled: playwright.Bool(false),
	})
	if err != nil {
		return nil, fmt.Errorf("new browser context: %w", err)
	}
	defer ctx.Close()
	if err := ctx.Route("**/*", func(route playwright.Route) {
		if u := route.Request().URL(); strings.HasPrefix(u, "data:") || u == "about:blank" {
			_ = route.Continue()
			return
		}
		_ = route.Abort()
	}); err != nil {
		return nil, fmt.Errorf("restrict report network access: %w", err)
	}
	page, err := ctx.NewPage()
	if err != nil {
		return nil, fmt.Errorf("new page: %w", err)
	}
	if err := page.SetContent(html, playwright.PageSetContentOptions{
		WaitUntil: playwright.WaitUntilStateLoad,
		Timeout:   playwright.Float(30000),
	}); err != nil {
		return nil, fmt.Errorf("load report html: %w", err)
	}
	format := opts.Format
	if format == "" {
		format = "Letter"
	}
	pdf := playwright.PagePdfOptions{
		Format:          playwright.String(format),
		PrintBackground: playwright.Bool(true),
		Outline:         playwright.Bool(true),
		Tagged:          playwright.Bool(true),
		Margin: &playwright.Margin{
			Top:    playwright.String("18mm"),
			Bottom: playwright.String("18mm"),
			Left:   playwright.String("14mm"),
			Right:  playwright.String("14mm"),
		},
	}
	if opts.HeaderTemplate != "" || opts.FooterTemplate != "" {
		pdf.DisplayHeaderFooter = playwright.Bool(true)
		pdf.HeaderTemplate = playwright.String(opts.HeaderTemplate)
		pdf.FooterTemplate = playwright.String(opts.FooterTemplate)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultHTMLPDFPrintTimeout
	}
	out, err := runWithDeadline(timeout, func() ([]byte, error) { return page.PDF(pdf) }, func() { _ = page.Close() })
	if err != nil {
		return nil, fmt.Errorf("print report pdf: %w", err)
	}
	return out, nil
}
