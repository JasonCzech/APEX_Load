package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/protocol/browsercontract"
	playwright "github.com/mxschmitt/playwright-go"
)

const (
	// Artifact capture happens before the engine's retained-result projection.
	// Keep the acquisition itself bounded so a hostile page cannot make the
	// generator materialize an arbitrary-size Playwright response first.
	browserHTMLCaptureLimitBytes        = 4 << 20
	browserHTMLCaptureLimitCodeUnits    = 4 << 20
	browserScreenshotLimitBytes         = 8 << 20
	browserScreenshotDimensionLimit     = 16_384
	browserScreenshotPixelLimit         = 16 << 20
	browserDOMURLLimitBytes             = 16 << 10
	browserDOMTitleLimitBytes           = 4 << 10
	browserDOMReadyStateLimitBytes      = 128
	browserDOMVisibleEntryLimit         = 10
	browserDOMVisibleLineLimitBytes     = 16 << 10
	browserDOMVisibleAggregateLimitByte = 128 << 10
)

// Screenshot acquisition can fail while a separate action error is already
// present. Preserve its identity so the debugger can report both outcomes.
type browserScreenshotCaptureError struct{ cause error }

func (err *browserScreenshotCaptureError) Error() string { return err.cause.Error() }
func (err *browserScreenshotCaptureError) Unwrap() error { return err.cause }

type browserHTMLCaptureError struct{ cause error }

func (err *browserHTMLCaptureError) Error() string { return err.cause.Error() }
func (err *browserHTMLCaptureError) Unwrap() error { return err.cause }

// Keep the primary acquisition error stable while allowing callers to inspect
// independently acquired artifact errors, including a screenshot failure.
type browserArtifactCaptureErrors struct{ primary, secondary error }

func (err *browserArtifactCaptureErrors) Error() string   { return err.primary.Error() }
func (err *browserArtifactCaptureErrors) Unwrap() []error { return []error{err.primary, err.secondary} }

func combineBrowserCaptureErrors(primary, secondary error) error {
	if primary == nil {
		return secondary
	}
	if secondary == nil {
		return primary
	}
	return &browserArtifactCaptureErrors{primary: primary, secondary: secondary}
}

func (b *Browser) resolveURL(target string) string {
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		return target
	}
	// about:blank is a page of its own, and a browser-internal URL is refused
	// by navigate: neither is a path under the base URL.
	if isAboutURL(target) || browsercontract.IsBrowserInternalURL(target) {
		return target
	}
	if b.baseURL == "" {
		return target
	}
	return strings.TrimRight(b.baseURL, "/") + "/" + strings.TrimLeft(target, "/")
}

func (b *Browser) captureRequestedArtifacts(ctx context.Context, action *protocol.Action, capturedHTML *string) (string, string, error) {
	captureEveryAction := b.captureScreenshots == browsercontract.ScreenshotCapturePerAction
	if action.Type != "browser_screenshot" && action.Capture == nil && !captureEveryAction {
		if capturedHTML != nil {
			return *capturedHTML, "", nil
		}
		return "", "", nil
	}

	var html string
	if capturedHTML != nil {
		html = *capturedHTML
	}
	var screenshot string
	var captureErr error
	if captureEveryAction || action.Type == "browser_screenshot" || (action.Capture != nil && action.Capture.Screenshot) {
		var err error
		screenshot, err = b.captureScreenshot(ctx, action)
		if err != nil {
			captureErr = &browserScreenshotCaptureError{cause: err}
		}
	}
	if capturedHTML == nil && action.Capture != nil && action.Capture.HTML && ctx.Err() == nil {
		var err error
		html, err = b.captureHTML(ctx)
		if err != nil {
			captureErr = combineBrowserCaptureErrors(captureErr, &browserHTMLCaptureError{cause: err})
		}
	}
	if err := ctx.Err(); err != nil {
		captureErr = combineBrowserCaptureErrors(err, captureErr)
	}
	return html, screenshot, captureErr
}

func (b *Browser) capturePageState(ctx context.Context, action *protocol.Action, forceArtifacts bool) (string, string, *protocol.DOMSummary, string, string, error) {
	return b.capturePageStateWithHTML(ctx, action, forceArtifacts, nil)
}

func (b *Browser) capturePageStateWithHTML(ctx context.Context, action *protocol.Action, forceArtifacts bool, capturedHTML *string) (string, string, *protocol.DOMSummary, string, string, error) {
	pageURL, pageTitle, domSummary, domErr := b.readDOMSummary(ctx)
	if err := ctx.Err(); err != nil {
		return pageURL, pageTitle, domSummary, "", "", combineBrowserCaptureErrors(err, domErr)
	}

	html, screenshot, captureErr := b.captureRequestedArtifacts(ctx, action, capturedHTML)
	if (forceArtifacts || domErr != nil || captureErr != nil) && ctx.Err() == nil {
		if capturedHTML == nil && html == "" && (action.Capture == nil || !action.Capture.HTML) {
			var err error
			html, err = b.captureHTML(ctx)
			if err != nil {
				captureErr = combineBrowserCaptureErrors(captureErr, &browserHTMLCaptureError{cause: err})
			}
		}
		var screenshotErr *browserScreenshotCaptureError
		if screenshot == "" && ctx.Err() == nil && !errors.As(captureErr, &screenshotErr) && b.captureScreenshots != browsercontract.ScreenshotCaptureOff {
			var err error
			screenshot, err = b.captureScreenshot(ctx, action)
			if err != nil {
				captureErr = combineBrowserCaptureErrors(captureErr, &browserScreenshotCaptureError{cause: err})
			}
		}
	}
	combinedErr := combineBrowserCaptureErrors(domErr, captureErr)
	if err := ctx.Err(); err != nil {
		combinedErr = combineBrowserCaptureErrors(err, combinedErr)
	}
	return pageURL, pageTitle, domSummary, html, screenshot, combinedErr
}

func (b *Browser) navigate(ctx context.Context, action *protocol.Action, result *protocol.Result, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if browsercontract.IsBrowserInternalURL(target) {
		// A recording that ended on the browser's error page for a failed load
		// kept it as a step. Loading it shows nothing of the site, and adding
		// http:// would load a different, wrong URL.
		return fmt.Errorf("browser_navigate target %q is a page the browser draws itself (such as its error page for a failed load), not a site page; delete this step", target)
	}
	page := b.currentPage()
	if page == nil {
		return fmt.Errorf("browser page is not initialized")
	}
	resolvedTarget := target
	if b.baseURL != "" && strings.HasPrefix(target, "/") {
		resolvedTarget = strings.TrimRight(b.baseURL, "/") + target
	} else if !strings.HasPrefix(target, "http") && !isAboutURL(target) {
		resolvedTarget = "http://" + target
	}
	if b.eptCalibration {
		resolvedTarget = salesforceEPTURL(resolvedTarget)
	}

	timeout := b.actionTimeout(action)
	b.recordNavPreSequence(page)
	response, err := page.Goto(resolvedTarget, playwright.PageGotoOptions{
		Timeout: playwright.Float(b.timeoutMS(ctx, timeout)),
	})
	if err != nil {
		return err
	}
	b.currentURL = resolvedTarget
	if err := b.noteDocumentResponse(ctx, action, result, page, response); err != nil {
		return err
	}
	if isAboutURL(resolvedTarget) {
		// about:blank has an empty body, which never counts as visible.
		return nil
	}
	return b.waitVisibleWithTimeout(ctx, "body", timeout)
}

// documentRefusal explains a page load the site answered with an error
// status, such as a bot-protection "Access Denied" 403. Steps that need the
// page cannot run on it, so the load fails. A step that asserts its
// status_code expects that answer, and a script that treats HTTP errors as
// warnings accepts it.
func (b *Browser) documentRefusal(action *protocol.Action, target string, status int, page playwright.Page) string {
	if status < 400 || b.httpErrorsAsWarnings {
		return ""
	}
	for _, assertion := range action.Assertions {
		if assertion.Type == "status_code" {
			return ""
		}
	}
	refusal := fmt.Sprintf("the site refused the page: %s answered HTTP %d", target, status)
	if title, err := page.Title(); err == nil && strings.TrimSpace(title) != "" {
		refusal += fmt.Sprintf(" (%q)", strings.TrimSpace(title))
	}
	return refusal
}

func (b *Browser) click(ctx context.Context, action *protocol.Action, selector string) error {
	timeout := b.actionTimeout(action)
	if err := b.waitVisibleWithTimeout(ctx, selector, timeout); err != nil {
		return err
	}
	page := b.currentPage()
	if page == nil {
		return fmt.Errorf("browser page is not initialized")
	}
	options := locatorClickOptions(action)
	options.Timeout = playwright.Float(b.timeoutMS(ctx, timeout))
	return firstMatch(page, selector).Click(options)
}

func (b *Browser) fill(ctx context.Context, action *protocol.Action, selector, value string) error {
	timeout := b.actionTimeout(action)
	if err := b.waitVisibleWithTimeout(ctx, selector, timeout); err != nil {
		return err
	}
	page := b.currentPage()
	if page == nil {
		return fmt.Errorf("browser page is not initialized")
	}
	return firstMatch(page, selector).Fill(value, playwright.LocatorFillOptions{
		Timeout: playwright.Float(b.timeoutMS(ctx, timeout)),
	})
}

func (b *Browser) waitVisible(ctx context.Context, selector string) error {
	return b.waitVisibleWithTimeout(ctx, selector, 10*time.Second)
}

func (b *Browser) waitVisibleWithTimeout(ctx context.Context, selector string, timeout time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	page := b.currentPage()
	if page == nil {
		return fmt.Errorf("browser page is not initialized")
	}
	return firstMatch(page, selector).WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: playwright.Float(b.timeoutMS(ctx, timeout)),
	})
}

func (b *Browser) waitHidden(ctx context.Context, selector string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	page := b.currentPage()
	if page == nil {
		return fmt.Errorf("browser page is not initialized")
	}
	return firstMatch(page, selector).WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateHidden,
		Timeout: playwright.Float(b.timeoutMS(ctx, 10*time.Second)),
	})
}

func (b *Browser) evaluatePageExpression(ctx context.Context, expression string, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	page := b.currentPage()
	if page == nil {
		return fmt.Errorf("browser page is not initialized")
	}
	res, err := page.Evaluate(expression)
	if err != nil {
		return err
	}
	if result == nil {
		return nil
	}
	data, _ := json.Marshal(res)
	return json.Unmarshal(data, result)
}

func (b *Browser) captureHTML(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	page := b.currentPage()
	if page == nil {
		return "", fmt.Errorf("browser page is not initialized")
	}
	// page.Content serializes the entire document into the Playwright transport
	// before the caller can enforce any result limit. Slice in the browser
	// process as well, then apply a byte-accurate UTF-8 cap in Go.
	res, err := page.Evaluate(fmt.Sprintf(`(() => {
		const html = document.documentElement?.outerHTML || '';
		return html.slice(0, %d);
	})()`, browserHTMLCaptureLimitCodeUnits))
	if err != nil {
		return "", err
	}
	html, ok := res.(string)
	if !ok {
		return "", fmt.Errorf("invalid HTML capture")
	}
	return boundedtext.TruncateUTF8(html, browserHTMLCaptureLimitBytes), nil
}

func (b *Browser) captureScreenshot(ctx context.Context, action *protocol.Action) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !b.debugDisclosureEnabled() && b.hasRuntimeSecretMaterial() {
		return "", nil
	}
	opts := playwright.PageScreenshotOptions{}
	selector := b.screenshotSelector(action)
	page := b.currentPage()
	if page == nil {
		return "", fmt.Errorf("browser page is not initialized")
	}
	if selector != "" {
		// Like the element-handle query it replaces, a selector with no match
		// falls back to a page screenshot instead of waiting for one.
		matches, err := page.Locator(selector).Count()
		if err != nil {
			return "", err
		}
		if matches > 0 {
			target := firstMatch(page, selector)
			timeout := playwright.Float(b.timeoutMS(ctx, b.actionTimeout(action)))
			box, err := target.BoundingBox(playwright.LocatorBoundingBoxOptions{Timeout: timeout})
			if err != nil {
				return "", err
			}
			if box == nil {
				return "", fmt.Errorf("browser screenshot target is not visible")
			}
			if err := validateBrowserScreenshotDimensions(box.Width, box.Height); err != nil {
				return "", err
			}
			buf, err := target.Screenshot(playwright.LocatorScreenshotOptions{
				Timeout: timeout,
				Scale:   playwright.ScreenshotScaleCss,
			})
			return encodeBrowserScreenshot(buf, err)
		}
	}
	if action != nil && action.Capture != nil && action.Capture.FullPage {
		width, height, err := browserFullPageDimensions(page)
		if err != nil {
			return "", err
		}
		if err := validateBrowserScreenshotDimensions(width, height); err != nil {
			return "", err
		}
		opts.FullPage = playwright.Bool(true)
	} else {
		viewport := b.browserViewport()
		if err := validateBrowserScreenshotDimensions(float64(viewport.Width), float64(viewport.Height)); err != nil {
			return "", err
		}
	}
	opts.Timeout = playwright.Float(b.timeoutMS(ctx, b.actionTimeout(action)))
	opts.Scale = playwright.ScreenshotScaleCss
	buf, err := page.Screenshot(opts)
	return encodeBrowserScreenshot(buf, err)
}

func encodeBrowserScreenshot(buf []byte, captureErr error) (string, error) {
	if captureErr != nil {
		return "", captureErr
	}
	if len(buf) > browserScreenshotLimitBytes {
		return "", fmt.Errorf("browser screenshot exceeds %d-byte capture limit", browserScreenshotLimitBytes)
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}

func validateBrowserScreenshotDimensions(width, height float64) error {
	if math.IsNaN(width) || math.IsInf(width, 0) || math.IsNaN(height) || math.IsInf(height, 0) || width <= 0 || height <= 0 {
		return fmt.Errorf("browser screenshot has invalid dimensions")
	}
	if width > browserScreenshotDimensionLimit || height > browserScreenshotDimensionLimit || width*height > browserScreenshotPixelLimit {
		return fmt.Errorf("browser screenshot dimensions %.0fx%.0f exceed capture limit", width, height)
	}
	return nil
}

func browserFullPageDimensions(page playwright.Page) (float64, float64, error) {
	res, err := page.Evaluate(`(() => ({
		width: Math.max(document.documentElement?.scrollWidth || 0, document.body?.scrollWidth || 0),
		height: Math.max(document.documentElement?.scrollHeight || 0, document.body?.scrollHeight || 0)
	}))()`)
	if err != nil {
		return 0, 0, err
	}
	data, ok := res.(map[string]any)
	if !ok {
		return 0, 0, fmt.Errorf("invalid browser page dimensions")
	}
	width, widthOK := data["width"].(float64)
	height, heightOK := data["height"].(float64)
	if !widthOK || !heightOK {
		return 0, 0, fmt.Errorf("invalid browser page dimensions")
	}
	return width, height, nil
}

func (b *Browser) readDOMSummary(ctx context.Context) (string, string, *protocol.DOMSummary, error) {
	if err := ctx.Err(); err != nil {
		return "", "", nil, err
	}
	page := b.currentPage()
	if page == nil {
		return "", "", nil, fmt.Errorf("browser page is not initialized")
	}
	res, err := page.Evaluate(`(() => {
		const visible = [];
		const body = document.body;
		if (body) {
			const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
			let visited = 0;
			while (visible.length < 10 && visited < 4096) {
				const node = walker.nextNode();
				if (!node) break;
				visited++;
				const parent = node.parentElement;
				if (!parent) continue;
				const style = window.getComputedStyle(parent);
				if (style.display === 'none' || style.visibility === 'hidden') continue;
				const lines = (node.nodeValue || '').slice(0, 16384).split(/\n+/);
				for (const raw of lines) {
					const line = raw.trim();
					if (line) visible.push(line.slice(0, 16384));
					if (visible.length >= 10) break;
				}
			}
		}
		return {
			url: String(window.location.href || '').slice(0, 16384),
			title: String(document.title || '').slice(0, 4096),
			readyState: String(document.readyState || '').slice(0, 128),
			visible
		};
	})()`)
	if err != nil {
		return "", "", nil, err
	}
	data, ok := res.(map[string]any)
	if !ok {
		return "", "", nil, fmt.Errorf("invalid dom summary")
	}
	return domSummaryFromPageData(data)
}

func domSummaryFromPageData(data map[string]any) (string, string, *protocol.DOMSummary, error) {
	title, _ := data["title"].(string)
	url, _ := data["url"].(string)
	readyState, _ := data["readyState"].(string)
	title = boundedtext.TruncateUTF8(title, browserDOMTitleLimitBytes)
	url = boundedtext.TruncateUTF8(url, browserDOMURLLimitBytes)
	readyState = boundedtext.TruncateUTF8(readyState, browserDOMReadyStateLimitBytes)

	visibleList, _ := data["visible"].([]any)
	visibleText := make([]string, 0, min(len(visibleList), browserDOMVisibleEntryLimit))
	remaining := browserDOMVisibleAggregateLimitByte
	for index, v := range visibleList {
		if index >= browserDOMVisibleEntryLimit || remaining <= 0 {
			break
		}
		if s, ok := v.(string); ok {
			line := boundedtext.TruncateUTF8(s, min(browserDOMVisibleLineLimitBytes, remaining))
			remaining -= len(line)
			if line != "" {
				visibleText = append(visibleText, line)
			}
		}
	}

	return url, title, &protocol.DOMSummary{
		Title:       title,
		ReadyState:  readyState,
		VisibleText: visibleText,
	}, nil
}

func (b *Browser) selectOption(ctx context.Context, action *protocol.Action, selector string, values []string) error {
	timeout := b.actionTimeout(action)
	if err := b.waitVisibleWithTimeout(ctx, selector, timeout); err != nil {
		return err
	}
	page := b.currentPage()
	if page == nil {
		return fmt.Errorf("browser page is not initialized")
	}
	_, err := firstMatch(page, selector).SelectOption(playwright.SelectOptionValues{
		ValuesOrLabels: playwright.StringSlice(values...),
	}, playwright.LocatorSelectOptionOptions{
		Timeout: playwright.Float(b.timeoutMS(ctx, timeout)),
	})
	return err
}

// isAboutURL reports about:blank, about:srcdoc and the like: pages the browser
// opens as they are.
func isAboutURL(target string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(target)), "about:")
}
