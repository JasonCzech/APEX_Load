package appium

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// webdriverElementKey is the W3C WebDriver element reference key; Appium also
// answers with the older JSON Wire key "ELEMENT".
const webdriverElementKey = "element-6066-11e4-a5d6-4a0f6f0ba3b9"

// maxWebDriverResponseBytes bounds a command's response (a screenshot of a
// large tablet is the biggest).
const maxWebDriverResponseBytes = 32 << 20

// errNoSuchElement is a locator that matched nothing (yet); errStaleElement
// an element the screen replaced after it was found.
var (
	errNoSuchElement = errors.New("no such element")
	errStaleElement  = errors.New("stale element reference")
)

// webdriverError is an error the server answered with.
type webdriverError struct {
	status  int
	code    string
	message string
}

func (e *webdriverError) Error() string {
	if e.message == "" {
		return fmt.Sprintf("appium %s (HTTP %d)", e.code, e.status)
	}
	return fmt.Sprintf("appium %s: %s", e.code, e.message)
}

func (e *webdriverError) Is(target error) bool {
	return (target == errNoSuchElement || target == errStaleElement) && e.code == target.Error()
}

// elementNotReady reports a W3C error for an element that is present but
// cannot take the action yet: still animating in, covered, disabled for a
// moment, or re-rendered since it was found. A real Android search field
// refuses text with "invalid element state" while it opens.
func elementNotReady(err error) bool {
	var failure *webdriverError
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.code {
	case "invalid element state", "element not interactable", "element click intercepted", "stale element reference":
		return true
	}
	return false
}

// webdriver is a W3C WebDriver client for one Appium server: the local
// Appium of a simulator host, or a device cloud's hub (whose credentials ride
// in the URL's user info).
type webdriver struct {
	base   *url.URL
	client *http.Client
	// answered counts the commands the server answered (any status).
	answered atomic.Int64
}

// maxWebDriverRedirects bounds the redirects one command may follow.
const maxWebDriverRedirects = 5

func newWebDriver(serverURL string, policyHosts []string) (*webdriver, error) {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(serverURL), "/"))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("appium server_url must be an http or https URL")
	}
	// The environment's proxy, when there is one, is held to the same target
	// policy as the server, as for the other protocols.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = protocol.NewTargetPolicyProxy(http.ProxyFromEnvironment, policyHosts)
	return &webdriver{base: parsed, client: &http.Client{Transport: transport, CheckRedirect: redirectPolicy(policyHosts)}}, nil
}

// redirectPolicy re-checks every redirect hop against the run's target
// policy: a hub may not send a governed run to a host the run may not reach,
// off http(s), or from https to http (Go would resend the hub credentials to
// the same host in clear text). It follows at most maxWebDriverRedirects.
func redirectPolicy(policyHosts []string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		// via holds the requests already sent: the first, then one per
		// redirect followed, so this is redirect number len(via).
		if len(via) > maxWebDriverRedirects {
			return fmt.Errorf("appium server redirected more than %d times", maxWebDriverRedirects)
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return fmt.Errorf("appium server redirected to a %s URL", req.URL.Scheme)
		}
		if req.URL.Scheme == "http" && len(via) > 0 && via[len(via)-1].URL.Scheme == "https" {
			return fmt.Errorf("appium server redirected from https to http")
		}
		return protocol.ValidateTargetURL(req.URL.String(), policyHosts)
	}
}

// endpoint is the server URL with path appended.
func (d *webdriver) endpoint(path string) string {
	u := *d.base
	u.Path = strings.TrimRight(u.Path, "/") + path
	return u.String()
}

// call sends one command and decodes the response's value into out (when
// not nil). A server error comes back as a *webdriverError.
func (d *webdriver) call(ctx context.Context, method, path string, body any, out any) error {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.endpoint(path), payload)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	req.Header.Set("Accept", "application/json")
	if d.base.User != nil {
		password, _ := d.base.User.Password()
		req.SetBasicAuth(d.base.User.Username(), password)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("appium %s %s: %w", method, path, redactUserInfo(err))
	}
	d.answered.Add(1)
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxWebDriverResponseBytes+1))
	if err != nil {
		return fmt.Errorf("appium %s %s: read response: %w", method, path, err)
	}
	if len(raw) > maxWebDriverResponseBytes {
		return fmt.Errorf("appium %s %s: response exceeds %d bytes", method, path, maxWebDriverResponseBytes)
	}
	var envelope struct {
		SessionID string          `json:"sessionId"`
		Value     json.RawMessage `json:"value"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return fmt.Errorf("appium %s %s: HTTP %d with a response that is not JSON", method, path, resp.StatusCode)
		}
	}
	if resp.StatusCode >= 400 || isWebDriverError(envelope.Value) {
		var failure struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(envelope.Value, &failure)
		if failure.Error == "" {
			failure.Error = "error"
		}
		return &webdriverError{status: resp.StatusCode, code: failure.Error, message: firstLine(failure.Message)}
	}
	if out == nil {
		return nil
	}
	if session, ok := out.(*newSessionValue); ok && envelope.SessionID != "" {
		// A JSON Wire server puts the session id beside the value.
		session.SessionID = envelope.SessionID
	}
	if len(envelope.Value) == 0 || string(envelope.Value) == "null" {
		return nil
	}
	return json.Unmarshal(envelope.Value, out)
}

func isWebDriverError(value json.RawMessage) bool {
	if len(value) == 0 || value[0] != '{' {
		return false
	}
	var probe struct {
		Error string `json:"error"`
	}
	return json.Unmarshal(value, &probe) == nil && probe.Error != ""
}

func firstLine(message string) string {
	message = strings.TrimSpace(message)
	if cut := strings.IndexByte(message, '\n'); cut >= 0 {
		message = message[:cut]
	}
	const limit = 500
	if len(message) > limit {
		message = message[:limit] + "…"
	}
	return message
}

// redactUserInfo keeps a device cloud's credentials out of a transport error,
// which quotes the request URL.
func redactUserInfo(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if parsed, parseErr := url.Parse(urlErr.URL); parseErr == nil && parsed.User != nil {
			parsed.User = nil
			return &url.Error{Op: urlErr.Op, URL: parsed.String(), Err: urlErr.Err}
		}
	}
	return err
}

type newSessionValue struct {
	SessionID    string         `json:"sessionId"`
	Capabilities map[string]any `json:"capabilities"`
}

// newSession starts a session on the device the capabilities name, and
// returns its id and the capabilities the server answered with.
func (d *webdriver) newSession(ctx context.Context, capabilities map[string]any) (string, map[string]any, error) {
	var value newSessionValue
	body := map[string]any{"capabilities": map[string]any{"alwaysMatch": capabilities, "firstMatch": []any{map[string]any{}}}}
	if err := d.call(ctx, http.MethodPost, "/session", body, &value); err != nil {
		return "", nil, err
	}
	if value.SessionID == "" {
		return "", nil, fmt.Errorf("appium did not return a session id")
	}
	return value.SessionID, value.Capabilities, nil
}

func (d *webdriver) deleteSession(ctx context.Context, session string) error {
	return d.call(ctx, http.MethodDelete, "/session/"+url.PathEscape(session), nil, nil)
}

func (d *webdriver) status(ctx context.Context) error {
	return d.call(ctx, http.MethodGet, "/status", nil, nil)
}

// findElement finds one element, once.
func (d *webdriver) findElement(ctx context.Context, session, using, value string) (string, error) {
	var element map[string]string
	if err := d.call(ctx, http.MethodPost, "/session/"+url.PathEscape(session)+"/element", map[string]string{"using": using, "value": value}, &element); err != nil {
		return "", err
	}
	if id := element[webdriverElementKey]; id != "" {
		return id, nil
	}
	if id := element["ELEMENT"]; id != "" {
		return id, nil
	}
	return "", fmt.Errorf("appium returned an element without a reference")
}

// waitForElement polls for an element until it appears or timeout passes.
func (d *webdriver) waitForElement(ctx context.Context, session, using, value string, timeout, poll time.Duration) (string, error) {
	return d.waitForElementUntil(ctx, session, using, value, time.Now().Add(timeout), timeout, poll)
}

// waitForElementUntil polls for an element until it appears or deadline
// passes; timeout is the step's whole wait, which the error names.
func (d *webdriver) waitForElementUntil(ctx context.Context, session, using, value string, deadline time.Time, timeout, poll time.Duration) (string, error) {
	for {
		id, err := d.findElement(ctx, session, using, value)
		if err == nil || !errors.Is(err, errNoSuchElement) {
			return id, err
		}
		if time.Now().Add(poll).After(deadline) {
			return "", fmt.Errorf("%s no element matched %s %q within %s", timeoutPrefix, using, value, timeout)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(poll):
		}
	}
}

func (d *webdriver) elementCommand(ctx context.Context, session, element, command string, body any, out any) error {
	path := "/session/" + url.PathEscape(session) + "/element/" + url.PathEscape(element)
	if command != "" {
		path += "/" + command
	}
	method := http.MethodPost
	if body == nil {
		method = http.MethodGet
	}
	return d.call(ctx, method, path, body, out)
}

func (d *webdriver) execute(ctx context.Context, session, script string, args []any, out any) error {
	if args == nil {
		args = []any{}
	}
	return d.call(ctx, http.MethodPost, "/session/"+url.PathEscape(session)+"/execute/sync", map[string]any{"script": script, "args": args}, out)
}

func (d *webdriver) screenshot(ctx context.Context, session string) (string, error) {
	var encoded string
	err := d.call(ctx, http.MethodGet, "/session/"+url.PathEscape(session)+"/screenshot", nil, &encoded)
	return encoded, err
}

// logEntry is one entry of a WebDriver log: the time the server stamped it
// (milliseconds since the epoch), its level and its text. A logcat entry's
// text is the threadtime line ("12-20 10:26:10.403 29038 29038 E
// AndroidRuntime: FATAL EXCEPTION: main").
type logEntry struct {
	Timestamp float64 `json:"timestamp"`
	Level     string  `json:"level"`
	Message   string  `json:"message"`
}

// at is when the server stamped the entry; zero when it did not.
func (e logEntry) at() time.Time {
	if e.Timestamp <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(int64(e.Timestamp)).UTC()
}

// logPaths are the log endpoints to try, W3C extension first (Appium 2
// and later), then the JSON Wire one older servers and some hubs keep.
var logPaths = []string{"/se/log", "/log"}

// logTypes lists the session's log types and the endpoint that answered.
func (d *webdriver) logTypes(ctx context.Context, session string) ([]string, string, error) {
	var lastErr error
	for _, path := range logPaths {
		var types []string
		err := d.call(ctx, http.MethodGet, "/session/"+url.PathEscape(session)+path+"/types", nil, &types)
		if err == nil {
			return types, path, nil
		}
		lastErr = err
		if !unknownCommand(err) {
			break
		}
	}
	return nil, "", lastErr
}

// readLog returns the entries of a log type added since the previous read
// (the whole backlog on the first).
func (d *webdriver) readLog(ctx context.Context, session, path, logType string) ([]logEntry, error) {
	var entries []logEntry
	err := d.call(ctx, http.MethodPost, "/session/"+url.PathEscape(session)+path, map[string]string{"type": logType}, &entries)
	return entries, err
}

// unknownCommand reports a server that does not implement a command.
func unknownCommand(err error) bool {
	var failure *webdriverError
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.code {
	case "unknown command", "unknown method", "unsupported operation":
		return true
	}
	return failure.status == http.StatusNotFound || failure.status == http.StatusNotImplemented || failure.status == http.StatusMethodNotAllowed
}
