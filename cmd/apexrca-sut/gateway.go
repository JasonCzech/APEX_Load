package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

const (
	defaultAttempts = 2
	retryBackoff    = 25 * time.Millisecond
	maxAnswer       = 16 << 20
)

type gateway struct {
	*app
	upstream string
	client   *http.Client
	quota    quota
	retries  prometheus.Counter
	limited  prometheus.Counter
}

func startGateway(_ context.Context, a *app, mux *http.ServeMux, _ context.CancelCauseFunc) (func(), error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 256
	g := &gateway{
		app: a, upstream: env("APEXRCA_SERVICE_URL", "http://service:8080"),
		client:  &http.Client{Transport: otelhttp.NewTransport(transport), Timeout: 30 * time.Second},
		retries: prometheus.NewCounter(prometheus.CounterOpts{Name: "http_client_retries_total", Help: "Calls to the service made again."}),
		limited: prometheus.NewCounter(prometheus.CounterOpts{Name: "gateway_rate_limit_rejections_total", Help: "Requests over the quota."}),
	}
	a.metrics.MustRegister(g.retries, g.limited)
	a.route(mux, "GET /catalog", "catalog", g.forward)
	a.route(mux, "POST /orders", "orders", g.forward)
	a.route(mux, "POST /fulfil", "fulfil", g.forward)
	return transport.CloseIdleConnections, nil
}

// forward calls the service, and again when the call failed.
func (g *gateway) forward(w http.ResponseWriter, r *http.Request) {
	if limit := g.faults.get(quotaRPS); limit > 0 && !g.quota.take(limit, time.Now()) {
		g.limited.Inc()
		w.Header().Set("Retry-After", "1")
		http.Error(w, "over the quota", http.StatusTooManyRequests)
		return
	}
	attempts := g.faults.get(retryAttempts)
	if attempts == 0 {
		attempts = defaultAttempts
	}
	var code int
	var body []byte
	for attempt := 1; ; attempt++ {
		var err error
		code, body, err = g.call(r)
		if err != nil {
			code, body = http.StatusBadGateway, []byte("the service did not answer\n")
		}
		if code < 500 || attempt >= attempts || !sleep(r.Context(), time.Duration(attempt)*retryBackoff) {
			break
		}
		g.retries.Inc()
	}
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

func (g *gateway) call(r *http.Request) (int, []byte, error) {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, g.upstream+r.URL.Path, nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return 0, nil, err
	}
	if len(body) > maxAnswer {
		return 0, nil, fmt.Errorf("answer over %d bytes", maxAnswer)
	}
	return resp.StatusCode, body, nil
}

// quota lets so many requests through in each second of the clock.
type quota struct {
	mu     sync.Mutex
	second int64
	used   int
}

func (q *quota) take(limit int, now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if s := now.Unix(); s != q.second {
		q.second, q.used = s, 0
	}
	q.used++
	return q.used <= limit
}
