package appium

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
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

// webdriverError is an error the server answered with. code and message are
// the server's own words, for telling errors apart; they may quote the
// device, so only Error may leave the adapter.
type webdriverError struct {
	status  int
	code    string
	message string
	// masked, when set, is the error's text with the device's own hidden.
	masked string
	// refused is set where WebDriverAgent refused to look at an app that did
	// not become idle (ios_freeze.go). code is then only what Appium called
	// that: no element was missed or stale.
	refused *refusedLook
}

func (e *webdriverError) Error() string {
	if e.masked != "" {
		return e.masked
	}
	if e.message == "" {
		return fmt.Sprintf("appium %s (HTTP %d)", e.code, e.status)
	}
	return fmt.Sprintf("appium %s: %s", e.code, e.message)
}

func (e *webdriverError) Is(target error) bool {
	return e.refused == nil && (target == errNoSuchElement || target == errStaleElement) && e.code == target.Error()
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
	if failure.appNotRunning() || appFrozen(err) {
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
	// exchanges is what became of the commands sent through call.
	exchanges exchangeLog
	// looks is what they said of the app's screen (ios_freeze.go).
	looks lookLog
	// hidden is what no error may repeat of the server's own text; group
	// adds the udids, names and serial numbers hidden in every error of the
	// virtual user's group.
	hidden deviceText
	group  *deviceprovider.OpenDevices
}

// apart is a client of the same server that keeps its own counts, for a
// command that can still run while the virtual user takes its steps.
func (d *webdriver) apart() *webdriver {
	return &webdriver{base: d.base, client: d.client, hidden: d.hidden, group: d.group}
}

// hiddenIn is what of the text no error may repeat.
func (d *webdriver) hiddenIn(text string) deviceText {
	hidden := d.hidden.withUDIDs(d.group.HiddenIn(text))
	names, serials := d.group.OwnedIn(text)
	for _, name := range names {
		hidden = hidden.withName(name)
	}
	for _, serial := range serials {
		hidden = hidden.with(serial, hiddenAsWord)
	}
	return hidden
}

func (d *webdriver) mask(text string) string { return d.hiddenIn(text).mask(text) }

func (d *webdriver) maskError(err error) error { return d.hiddenIn(err.Error()).maskError(err) }

// FeatureDeviceNoAnswerV1 is the runtime feature of marking a failed step
// whose last command got no usable answer (protocol.DeviceStepNoAnswerKey).
// A device SLA reads the mark, so a generator that would not write it must
// refuse the script instead of a lost device passing for one that finished.
const FeatureDeviceNoAnswerV1 = "device_no_answer_v1"

// hungCommandWait is how long the server must have been silent before a
// command cut off by its deadline counts as unanswered without asking the
// server: longer than the 10 s UiAutomator2 may wait for an idle screen, so
// one slow lookup is not a hung server.
const hungCommandWait = 11 * time.Second

// exchangeLog keeps whether the server's answers were usable: any
// WebDriver answer is, an error about the element or the command included.
type exchangeLog struct {
	mu    sync.Mutex
	state exchangeState
}

type exchangeState struct {
	// sent counts the commands with an outcome.
	sent int64
	// failed and timedOut describe the last of them.
	failed, timedOut bool
	// silentSince is when the first command without a usable answer since
	// the last usable one was sent; zero when the last answer was usable.
	silentSince time.Time
}

func (l *exchangeLog) snapshot() exchangeState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

// note records a command sent at sent; answered is false when no WebDriver
// answer came back. A command the caller canceled says nothing.
func (l *exchangeLog) note(sent time.Time, answered bool, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	var failure *webdriverError
	usable := answered && (!errors.As(err, &failure) || !failure.deviceUnreachable())
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state.sent++
	l.state.failed = !usable
	l.state.timedOut = !usable && errors.Is(err, context.DeadlineExceeded)
	if usable {
		l.state.silentSince = time.Time{}
	} else if l.state.silentSince.IsZero() {
		l.state.silentSince = sent
	}
}

// noAnswerSince reports that the last command sent since before, a snapshot
// taken at start, got no usable answer. unsure is set instead when that
// command was only cut off by its deadline and the server had been silent
// for less than hungAfter: a slow screen looks the same.
func (l *exchangeLog) noAnswerSince(before exchangeState, start time.Time, hungAfter time.Duration) (noAnswer, unsure bool) {
	now := l.snapshot()
	if now.sent == before.sent || !now.failed {
		return false, false
	}
	silentSince := now.silentSince
	if silentSince.Before(start) {
		// The time between two steps is not the server's silence.
		silentSince = start
	}
	if !now.timedOut || time.Since(silentSince) >= hungAfter {
		return true, false
	}
	return false, true
}

// deviceUnreachable reports an error answer that is not the device's: not a
// WebDriver error at all (a gateway's), or Appium's report that it could not
// reach the device or its automation server. Appium answers "unknown error"
// for a command that ran and failed too, so only its connection texts count.
// "could not proxy command" is its text for a dead WebDriverAgent on iOS.
func (e *webdriverError) deviceUnreachable() bool {
	if e.refused != nil {
		return false
	}
	if e.code == "error" {
		return true
	}
	if e.code != "unknown error" {
		return false
	}
	message := strings.ToLower(e.message)
	for _, text := range []string{"could not proxy command", "econnrefused", "econnreset", "socket hang up", "could not reach the device", "device offline"} {
		if strings.Contains(message, text) {
			return true
		}
	}
	return strings.Contains(message, "device '") && strings.Contains(message, "' not found")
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
	sent := time.Now()
	answered, err := d.exchange(ctx, method, path, body, out)
	d.exchanges.note(sent, answered, err)
	d.looks.note(path, body, sent, time.Now(), answered, err)
	return err
}

// exchange is call; answered reports that a WebDriver answer came back.
func (d *webdriver) exchange(ctx context.Context, method, path string, body any, out any) (answered bool, err error) {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return false, err
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.endpoint(path), payload)
	if err != nil {
		return false, err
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
		return false, fmt.Errorf("appium %s %s: %w", method, path, d.maskError(redactUserInfo(err)))
	}
	d.answered.Add(1)
	defer resp.Body.Close()
	if log, ok := out.(*hostLog); ok {
		log.noteHostTime(resp.Header)
		out = &log.entries
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxWebDriverResponseBytes+1))
	if err != nil {
		return false, fmt.Errorf("appium %s %s: read response: %w", method, path, err)
	}
	if len(raw) > maxWebDriverResponseBytes {
		return true, fmt.Errorf("appium %s %s: response exceeds %d bytes", method, path, maxWebDriverResponseBytes)
	}
	var envelope struct {
		SessionID string          `json:"sessionId"`
		Value     json.RawMessage `json:"value"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return false, fmt.Errorf("appium %s %s: HTTP %d with a response that is not JSON", method, path, resp.StatusCode)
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
		return true, d.answeredError(resp.StatusCode, failure.Error, failure.Message)
	}
	if out == nil {
		return true, nil
	}
	if session, ok := out.(*newSessionValue); ok && envelope.SessionID != "" {
		// A JSON Wire server puts the session id beside the value.
		session.SessionID = envelope.SessionID
	}
	if len(envelope.Value) == 0 || string(envelope.Value) == "null" {
		return true, nil
	}
	return true, json.Unmarshal(envelope.Value, out)
}

// answeredError is the server's error answer. The device's own texts go
// before the message is cut, or part of one could be left.
func (d *webdriver) answeredError(status int, code, message string) *webdriverError {
	if refused := d.looks.refusal(message); refused != nil {
		return &webdriverError{status: status, code: code, message: notIdleText, masked: notIdleText, refused: refused}
	}
	failure := &webdriverError{status: status, code: code, message: firstLine(message)}
	if shownCode, shown := d.mask(code), d.mask(message); shownCode != code || shown != message {
		failure.masked = (&webdriverError{status: status, code: shownCode, message: firstLine(shown)}).Error()
	}
	return failure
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
	return d.waitForElementUntil(ctx, session, using, value, time.Now().Add(timeout), timeout, poll, pause)
}

// waitForElementUntil polls for an element until it appears or deadline
// passes; timeout is the step's whole wait, which the error names. wait
// pauses between two looks, and ends the wait with its error.
func (d *webdriver) waitForElementUntil(ctx context.Context, session, using, value string, deadline time.Time, timeout, poll time.Duration, wait func(context.Context, time.Duration) error) (string, error) {
	for {
		id, err := d.findElement(ctx, session, using, value)
		if err == nil || !errors.Is(err, errNoSuchElement) && (!lookRefused(err) || appFrozen(err)) {
			return id, err
		}
		if time.Now().Add(poll).After(deadline) {
			return "", fmt.Errorf("%s no element matched %s %q within %s", timeoutPrefix, using, value, timeout)
		}
		if err := wait(ctx, poll); err != nil {
			return "", err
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
	if !errors.As(err, &failure) || failure.refused != nil {
		return false
	}
	switch failure.code {
	case "unknown command", "unknown method", "unsupported operation":
		return true
	}
	return failure.status == http.StatusNotFound || failure.status == http.StatusNotImplemented || failure.status == http.StatusMethodNotAllowed
}

// errStreamLimit is a streamed response whose decoded content ran past the
// caller's limit.
var errStreamLimit = errors.New("the streamed content exceeds its limit")

// maxStreamErrorBytes bounds an error answer read instead of a stream.
const maxStreamErrorBytes = 1 << 20

// streamedAnswerError is a failure to read or keep a streamed answer that
// began well: the server had carried the command out before it answered.
type streamedAnswerError struct{ err error }

func (e *streamedAnswerError) Error() string { return e.err.Error() }
func (e *streamedAnswerError) Unwrap() error { return e.err }

// streamAnswered reports that the server carried out a command whose answer
// is streamed, whatever became of the content.
func streamAnswered(err error) bool {
	var kept *streamedAnswerError
	return err == nil || errors.As(err, &kept)
}

// callStreamingBase64 sends one command whose answer holds a base64 string
// at field (a screen recording: "value", or a member of the value) and
// decodes that string straight into dst as it arrives, never holding the
// response in memory: at most limit decoded bytes, past which it stops with
// errStreamLimit. It returns the decoded bytes written. An error answer
// comes back as a *webdriverError, as from call.
func (d *webdriver) callStreamingBase64(ctx context.Context, method, path string, body any, field []string, dst io.Writer, limit int64) (int64, error) {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.endpoint(path), payload)
	if err != nil {
		return 0, err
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
		return 0, fmt.Errorf("appium %s %s: %w", method, path, d.maskError(redactUserInfo(err)))
	}
	d.answered.Add(1)
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, d.decodeErrorAnswer(resp.StatusCode, io.LimitReader(resp.Body, maxStreamErrorBytes), method, path)
	}
	reader := bufio.NewReaderSize(resp.Body, 64<<10)
	decoder := &base64StreamWriter{dst: dst, limit: limit}
	found, other, err := streamJSONStringField(reader, field, decoder)
	if err != nil {
		if errors.Is(err, errStreamLimit) {
			return decoder.written, &streamedAnswerError{err}
		}
		return decoder.written, &streamedAnswerError{fmt.Errorf("appium %s %s: read the streamed answer: %w", method, path, err)}
	}
	if isWebDriverError(other) {
		return 0, d.decodeErrorAnswer(resp.StatusCode, bytes.NewReader([]byte(`{"value":`+string(other)+`}`)), method, path)
	}
	if !found {
		return 0, &streamedAnswerError{fmt.Errorf("appium %s %s: the answer holds no base64 value", method, path)}
	}
	if err := decoder.Close(); err != nil {
		return decoder.written, &streamedAnswerError{err}
	}
	return decoder.written, nil
}

// decodeErrorAnswer reads a WebDriver error answer.
func (d *webdriver) decodeErrorAnswer(status int, body io.Reader, method, path string) error {
	raw, err := io.ReadAll(body)
	if err != nil {
		return fmt.Errorf("appium %s %s: read response: %w", method, path, err)
	}
	var envelope struct {
		Value json.RawMessage `json:"value"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &envelope) != nil {
		return fmt.Errorf("appium %s %s: HTTP %d with a response that is not JSON", method, path, status)
	}
	var failure struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(envelope.Value, &failure)
	if failure.Error == "" {
		failure.Error = "error"
	}
	return d.answeredError(status, failure.Error, failure.Message)
}

// base64StreamWriter decodes standard base64 written to it in pieces into
// dst, ignoring line breaks, within limit decoded bytes.
type base64StreamWriter struct {
	dst     io.Writer
	limit   int64
	written int64
	pending []byte
	scratch []byte
}

func (w *base64StreamWriter) Write(p []byte) (int, error) {
	for _, c := range p {
		if c == '\r' || c == '\n' {
			continue
		}
		w.pending = append(w.pending, c)
	}
	if len(w.pending) >= 64<<10 {
		if err := w.flush(len(w.pending) / 4 * 4); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (w *base64StreamWriter) flush(n int) error {
	if n == 0 {
		return nil
	}
	if cap(w.scratch) < base64.StdEncoding.DecodedLen(n) {
		w.scratch = make([]byte, base64.StdEncoding.DecodedLen(n))
	}
	decoded, err := base64.StdEncoding.Decode(w.scratch[:base64.StdEncoding.DecodedLen(n)], w.pending[:n])
	if err != nil {
		return fmt.Errorf("the answer is not base64: %w", err)
	}
	if w.written+int64(decoded) > w.limit {
		return errStreamLimit
	}
	if _, err := w.dst.Write(w.scratch[:decoded]); err != nil {
		return err
	}
	w.written += int64(decoded)
	w.pending = append(w.pending[:0], w.pending[n:]...)
	return nil
}

// Close decodes what is left; base64 ends on a four-character boundary.
func (w *base64StreamWriter) Close() error {
	if len(w.pending)%4 != 0 {
		return fmt.Errorf("the answer is not base64: it ends mid-quantum")
	}
	return w.flush(len(w.pending))
}

// streamJSONStringField reads a JSON object from r and streams the
// contents of the string at path (unescaped) into w, skipping everything
// else wherever it stands. other is the raw JSON of the first member of the
// path without that string (bounded), so an error object can be read.
func streamJSONStringField(r *bufio.Reader, path []string, w io.Writer) (found bool, other []byte, err error) {
	if err := expectJSONByte(r, '{'); err != nil {
		return false, nil, err
	}
	return streamJSONMembers(r, path, w, nil)
}

// streamJSONMembers is streamJSONStringField after the object's opening
// brace. It adds the members it skips to skipped, up to maxStreamErrorBytes.
func streamJSONMembers(r *bufio.Reader, path []string, w io.Writer, skipped *bytes.Buffer) (found bool, other []byte, err error) {
	for {
		c, err := nextJSONByte(r)
		if err != nil {
			return false, nil, err
		}
		if c == '}' {
			return found, other, nil
		}
		if c == ',' {
			continue
		}
		if c != '"' {
			return false, nil, fmt.Errorf("unexpected %q in an object", c)
		}
		var name bytes.Buffer
		if err := readJSONString(r, &name, 256); err != nil {
			return false, nil, err
		}
		if err := expectJSONByte(r, ':'); err != nil {
			return false, nil, err
		}
		c, err = nextJSONByte(r)
		if err != nil {
			return false, nil, err
		}
		if name.String() == path[0] && !found {
			if len(path) == 1 && c == '"' {
				if err := readJSONString(r, w, -1); err != nil {
					return false, nil, err
				}
				found = true
				continue
			}
			if len(path) > 1 && c == '{' {
				var rest bytes.Buffer
				if found, _, err = streamJSONMembers(r, path[1:], w, &rest); err != nil {
					return false, nil, err
				}
				other = append(append([]byte{'{'}, rest.Bytes()...), '}')
				continue
			}
		}
		var raw bytes.Buffer
		raw.WriteByte(c)
		if err := skipJSONValue(r, c, &raw); err != nil {
			return false, nil, err
		}
		if name.String() == path[0] {
			other = raw.Bytes()
		}
		if skipped != nil && skipped.Len()+raw.Len() < maxStreamErrorBytes {
			if skipped.Len() > 0 {
				skipped.WriteByte(',')
			}
			key, _ := json.Marshal(name.String())
			skipped.Write(append(append(key, ':'), raw.Bytes()...))
		}
	}
}

func nextJSONByte(r *bufio.Reader) (byte, error) {
	for {
		c, err := r.ReadByte()
		if err != nil {
			if err == io.EOF {
				return 0, io.ErrUnexpectedEOF
			}
			return 0, err
		}
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			return c, nil
		}
	}
}

func expectJSONByte(r *bufio.Reader, want byte) error {
	c, err := nextJSONByte(r)
	if err != nil {
		return err
	}
	if c != want {
		return fmt.Errorf("expected %q, found %q", want, c)
	}
	return nil
}

// readJSONString copies a JSON string's contents (after its opening quote)
// to w, unescaping the escapes base64 and names use; limit bounds it (-1:
// none).
func readJSONString(r *bufio.Reader, w io.Writer, limit int) error {
	var chunk [4096]byte
	n := 0
	total := 0
	flush := func() error {
		if n == 0 {
			return nil
		}
		_, err := w.Write(chunk[:n])
		n = 0
		return err
	}
	for {
		c, err := r.ReadByte()
		if err != nil {
			if err == io.EOF {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		if c == '"' {
			return flush()
		}
		if c == '\\' {
			escaped, err := r.ReadByte()
			if err != nil {
				return io.ErrUnexpectedEOF
			}
			switch escaped {
			case '/', '\\', '"':
				c = escaped
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			default:
				return fmt.Errorf("unsupported escape \\%c", escaped)
			}
		}
		chunk[n] = c
		n++
		total++
		if limit >= 0 && total > limit {
			return fmt.Errorf("a string runs past %d bytes", limit)
		}
		if n == len(chunk) {
			if err := flush(); err != nil {
				return err
			}
		}
	}
}

// skipJSONValue reads past one JSON value that starts with first, keeping
// at most maxStreamErrorBytes of it in raw.
func skipJSONValue(r *bufio.Reader, first byte, raw *bytes.Buffer) error {
	keep := func(c byte) {
		if raw.Len() < maxStreamErrorBytes {
			raw.WriteByte(c)
		}
	}
	switch first {
	case '"':
		return skipJSONStringBody(r, keep)
	case '{', '[':
		depth := 1
		for depth > 0 {
			c, err := r.ReadByte()
			if err != nil {
				return io.ErrUnexpectedEOF
			}
			keep(c)
			switch c {
			case '"':
				if err := skipJSONStringBody(r, keep); err != nil {
					return err
				}
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
		return nil
	default:
		for {
			c, err := r.Peek(1)
			if err != nil {
				return io.ErrUnexpectedEOF
			}
			if c[0] == ',' || c[0] == '}' || c[0] == ' ' || c[0] == '\n' || c[0] == '\r' || c[0] == '\t' {
				return nil
			}
			b, _ := r.ReadByte()
			keep(b)
		}
	}
}

func skipJSONStringBody(r *bufio.Reader, keep func(byte)) error {
	for {
		c, err := r.ReadByte()
		if err != nil {
			return io.ErrUnexpectedEOF
		}
		keep(c)
		if c == '\\' {
			escaped, err := r.ReadByte()
			if err != nil {
				return io.ErrUnexpectedEOF
			}
			keep(escaped)
			continue
		}
		if c == '"' {
			return nil
		}
	}
}

// startRecording starts the session's screen recording.
func (d *webdriver) startRecording(ctx context.Context, session string, options map[string]any) error {
	return d.call(ctx, http.MethodPost, "/session/"+url.PathEscape(session)+"/appium/start_recording_screen", map[string]any{"options": options}, nil)
}

// stopRecording stops the session's screen recording and streams the
// video into dst, at most limit bytes.
func (d *webdriver) stopRecording(ctx context.Context, session string, dst io.Writer, limit int64) (int64, error) {
	return d.callStreamingBase64(ctx, http.MethodPost, "/session/"+url.PathEscape(session)+"/appium/stop_recording_screen", map[string]any{"options": map[string]any{}}, []string{"value"}, dst, limit)
}
