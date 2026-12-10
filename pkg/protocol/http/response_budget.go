package http

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"

	"github.com/jasonczech/apexload/pkg/protocol"
)

func canStreamDiscardResponseBody(
	ctx context.Context,
	h *HTTP,
	action *protocol.Action,
	resp *http.Response,
	cacheHit bool,
	isEventStream bool,
	llmActive bool,
	hasHARRecorder bool,
	wantResources bool,
) bool {
	if h == nil || action == nil || resp == nil || cacheHit || isEventStream || llmActive || hasHARRecorder || wantResources {
		return false
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return false
	}
	if !action.DiscardResponseBodyOnSuccess || action.CaptureMessageDetail || action.CaptureResourceDetails {
		return false
	}
	if h.cache != nil || h.captureNetworkTrace || h.captureCorrelationEvidence || h.dataFormattingAutoDetect || len(h.dataFormattingChain) > 0 {
		return false
	}
	if len(action.Extractors) > 0 || len(h.contentChecks) > 0 {
		return false
	}
	if ctx != nil && ctx.Value(verificationContextKey{}) != nil {
		return false
	}
	if h.shouldParseHTML(resp.Header) {
		return false
	}
	for _, assertion := range action.Assertions {
		if assertion.LegacyHTMLCheck && !h.outcome.legacyChecks {
			continue
		}
		if assertionNeedsResponseBody(assertion) {
			return false
		}
	}
	explicit, _ := ParseExplicitResources(action.Params)
	return len(explicit) == 0
}

type responseCaptureBudgetError struct {
	limit int64
}

func (e *responseCaptureBudgetError) Error() string {
	limit := maxHTTPResponseCaptureBytes
	if e != nil && e.limit > 0 {
		limit = e.limit
	}
	return fmt.Sprintf("HTTP response capture memory budget (%d bytes) exhausted", limit)
}

func isResponseCaptureBudgetExhausted(err error) bool {
	var target *responseCaptureBudgetError
	return errors.As(err, &target)
}

// maxHTTPResponseCaptureBytes bounds response bytes concurrently retained by
// all HTTP VUsers in this process. Per-response limits alone do not prevent
// thousands of individually valid buffers from exhausting a generator pod.
const maxHTTPResponseCaptureBytes int64 = 256 << 20

var processHTTPResponseCaptureBudget = responseCaptureBudget{limit: maxHTTPResponseCaptureBytes}

type responseCaptureBudget struct {
	limit int64
	used  atomic.Int64
}

type responseCaptureLease struct {
	budget *responseCaptureBudget
	held   int64
}

func (b *responseCaptureBudget) lease() *responseCaptureLease {
	return &responseCaptureLease{budget: b}
}

func (l *responseCaptureLease) reserve(bytes int64) bool {
	if bytes <= 0 || l == nil || l.budget == nil || l.budget.limit <= 0 {
		return true
	}
	for {
		used := l.budget.used.Load()
		if used > l.budget.limit-bytes {
			return false
		}
		if l.budget.used.CompareAndSwap(used, used+bytes) {
			l.held += bytes
			return true
		}
	}
}

func (l *responseCaptureLease) releaseBytes(bytes int64) {
	if bytes <= 0 || l == nil || l.budget == nil {
		return
	}
	if bytes > l.held {
		bytes = l.held
	}
	l.held -= bytes
	l.budget.used.Add(-bytes)
}

func (l *responseCaptureLease) release() {
	if l == nil {
		return
	}
	l.releaseBytes(l.held)
}

// responseCaptureWriter admits backing-buffer growth before allocating it. It
// intentionally does not block: blocking thousands of response readers can
// retain sockets and partial buffers indefinitely, whereas a failed sample is
// bounded, observable, and immediately releases its lease.
type responseCaptureWriter struct {
	buffer *bytes.Buffer
	lease  *responseCaptureLease
}

func (l *responseCaptureLease) exhaustedError() error {
	limit := maxHTTPResponseCaptureBytes
	if l != nil && l.budget != nil && l.budget.limit > 0 {
		limit = l.budget.limit
	}
	return &responseCaptureBudgetError{limit: limit}
}

func (w *responseCaptureWriter) Write(content []byte) (int, error) {
	if w == nil || w.buffer == nil {
		return 0, fmt.Errorf("response capture buffer is unavailable")
	}
	if !w.lease.reserve(int64(len(content))) {
		return 0, w.lease.exhaustedError()
	}
	written, err := w.buffer.Write(content)
	if unwritten := len(content) - written; unwritten > 0 {
		w.lease.releaseBytes(int64(unwritten))
	}
	return written, err
}

// responseCaptureReader accounts bytes before a parser such as bufio.Reader
// retains or copies them. The caller-provided read buffer is small and fixed;
// rejecting after the underlying read therefore cannot itself create a large
// unaccounted allocation.
type responseCaptureReader struct {
	reader io.Reader
	lease  *responseCaptureLease
}

func (r *responseCaptureReader) Read(content []byte) (int, error) {
	if r == nil || r.reader == nil {
		return 0, io.EOF
	}
	read, err := r.reader.Read(content)
	if read > 0 && !r.lease.reserve(int64(read)) {
		return 0, r.lease.exhaustedError()
	}
	return read, err
}
