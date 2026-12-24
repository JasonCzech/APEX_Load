// Command apexrca-sut is the system under test of the root-cause lab
// (scripts/rca-lab): a gateway, the service behind it, a Kafka consumer the
// service waits for, and an exporter of what PostgreSQL, Kafka and Kubernetes
// say of them. Faults are set on a port only the pod itself can reach. It is no
// part of the product.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

const (
	roleGateway  = "gateway"
	roleService  = "service"
	roleConsumer = "consumer"
	roleExporter = "exporter"
)

// app is what every role has: its settings, its metrics and the time it began.
type app struct {
	role     string
	faults   *faults
	metrics  *prometheus.Registry
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

func newApp(role string) *app {
	a := &app{
		role: role, faults: newFaults(role), metrics: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "http_requests_total", Help: "Requests answered."}, []string{"route", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "http_request_duration_seconds", Help: "Time to answer.", Buckets: prometheus.ExponentialBuckets(0.001, 2, 15)}, []string{"route"}),
	}
	a.metrics.MustRegister(a.requests, a.duration,
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		collectors.NewGoCollector(collectors.WithGoCollectorRuntimeMetrics(collectors.GoRuntimeMetricsRule{Matcher: regexp.MustCompile(`^/cpu/classes/gc/total:cpu-seconds$`)})))
	return a
}

// route counts and times what a handler answers, and traces it.
func (a *app) route(mux *http.ServeMux, pattern, route string, h http.HandlerFunc) {
	mux.Handle(pattern, otelhttp.NewHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		began := time.Now()
		recorded := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		h(recorded, r)
		a.requests.WithLabelValues(route, strconv.Itoa(recorded.code)).Inc()
		a.duration.WithLabelValues(route).Observe(time.Since(began).Seconds())
	}), route))
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	w.code = code
	w.ResponseWriter.WriteHeader(code)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "apexrca-sut:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "admin" {
		return adminClient(ctx, adminAddress(), args[1:], os.Stdout)
	}
	if len(args) != 1 || roleSettings[args[0]] == nil {
		return errors.New("usage: apexrca-sut gateway|service|consumer|exporter|admin")
	}
	a := newApp(args[0])
	// The admin port is first, so an address others could reach ends the process
	// before it does anything.
	admin, err := listenAdmin(adminAddress())
	if err != nil {
		return err
	}
	defer admin.Close()
	flush, err := startTracing(ctx, "apexrca-"+a.role)
	if err != nil {
		return err
	}
	defer flush()

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(a.metrics, promhttp.HandlerOpts{ErrorHandling: promhttp.ContinueOnError}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	start := map[string]func(context.Context, *app, *http.ServeMux, context.CancelCauseFunc) (func(), error){
		roleGateway: startGateway, roleService: startService, roleConsumer: startConsumer, roleExporter: startExporter,
	}[a.role]
	closeRole, err := start(ctx, a, mux, cancel)
	if err != nil {
		return err
	}
	defer closeRole()

	servers := []*http.Server{
		{Handler: a.faults.handler(), ReadHeaderTimeout: 5 * time.Second},
		{Addr: env("APEXRCA_LISTEN", ":8080"), Handler: mux, ReadHeaderTimeout: 5 * time.Second},
	}
	go func() { cancel(servers[0].Serve(admin)) }()
	go func() { cancel(servers[1].ListenAndServe()) }()
	<-ctx.Done()
	shutdown, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	for _, s := range servers {
		_ = s.Shutdown(shutdown)
	}
	return context.Cause(ctx)
}

// startTracing sends spans to OTEL_EXPORTER_OTLP_ENDPOINT, when it is set.
func startTracing(ctx context.Context, service string) (func(), error) {
	otel.SetTextMapPropagator(propagation.TraceContext{})
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return func() {}, nil
	}
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("tracing: %w", err)
	}
	provider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(resource.NewSchemaless(semconv.ServiceName(service))))
	otel.SetTracerProvider(provider)
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = provider.Shutdown(ctx)
	}, nil
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func envDuration(name string) (time.Duration, error) {
	d, err := time.ParseDuration(env(name, "0s"))
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%s must be a duration", name)
	}
	return d, nil
}

// sleep waits, and reports false when the context ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func milliseconds(n int) time.Duration { return time.Duration(n) * time.Millisecond }
