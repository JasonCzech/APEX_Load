package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

const (
	defaultPool       = 20
	defaultPayloadKiB = 2
	stockRows         = 100
	fulfilWait        = 10 * time.Second
	// coldDelay is what a request waits just after the process began to serve;
	// it falls to nothing over the warm-up.
	coldDelay = 400 * time.Millisecond
	// workBytes is what each request hashes, so that it needs the CPU.
	workBytes = 64 << 10

	fulfilTopic = "fulfilments"
	doneTopic   = "fulfilments-done"
	fulfilGroup = "fulfilment"
)

type service struct {
	*app
	db      *sql.DB
	kafka   *kgo.Client
	began   time.Time
	warmup  time.Duration
	waiting sync.Map // request ID to chan struct{}
	load    background
	work    []byte
}

func startService(ctx context.Context, a *app, mux *http.ServeMux, fail context.CancelCauseFunc) (func(), error) {
	startup, err := envDuration("APEXRCA_STARTUP_DELAY")
	if err != nil {
		return nil, err
	}
	warmup, err := envDuration("APEXRCA_WARMUP")
	if err != nil {
		return nil, err
	}
	if !sleep(ctx, startup) {
		return nil, ctx.Err()
	}
	db, err := openDatabase("apexrca-service", defaultPool)
	if err != nil {
		return nil, err
	}
	if err := retry(ctx, func(ctx context.Context) error { return createSchema(ctx, db) }); err != nil {
		db.Close()
		return nil, err
	}
	client, err := openKafka(kgo.ConsumeTopics(doneTopic), kgo.ConsumeResetOffset(kgo.NewOffset().AtEnd()))
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &service{app: a, db: db, kafka: client, began: time.Now(), warmup: warmup, work: make([]byte, workBytes)}
	a.faults.changed = s.apply
	a.metrics.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "db_pool_connections_in_use", Help: "Pooled database connections in use."}, func() float64 { return float64(db.Stats().InUse) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "db_pool_connections_max", Help: "Most pooled database connections."}, func() float64 { return float64(db.Stats().MaxOpenConnections) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "db_pool_wait_seconds_total", Help: "Time requests waited for a pooled database connection."}, func() float64 { return db.Stats().WaitDuration.Seconds() }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "tcp_retransmits_total", Help: "TCP segments this pod sent again."}, func() float64 { return float64(retransmits("/proc/net/snmp")) }),
	)
	a.route(mux, "GET /catalog", "catalog", s.catalog)
	a.route(mux, "POST /orders", "orders", s.order)
	a.route(mux, "POST /fulfil", "fulfil", s.fulfil)
	go func() { fail(s.receive(ctx)) }()
	return func() {
		s.load.stop()
		client.Close()
		db.Close()
	}, nil
}

// apply puts the settings that are not read by each request in force.
func (s *service) apply(v map[string]int) {
	limit := v[poolMax]
	if limit == 0 {
		limit = defaultPool
	}
	s.db.SetMaxOpenConns(limit)
	s.db.SetMaxIdleConns(limit)
	s.load.run(v[cpuWorkers], v[gcLiveMiB], v[gcChurnMiB])
}

// begin does what every request does first, and reports whether to go on.
func (s *service) begin(ctx context.Context) bool {
	cold := time.Duration(0)
	if age := time.Since(s.began); age < s.warmup {
		cold = time.Duration(float64(coldDelay) * (1 - float64(age)/float64(s.warmup)))
	}
	if !sleep(ctx, cold+milliseconds(s.faults.get(delayMS))) {
		return false
	}
	_ = sha256.Sum256(s.work)
	return true
}

// finish answers: a share fails, once the work was done.
func (s *service) finish(w http.ResponseWriter, body []byte, err error) {
	switch {
	case err != nil:
		http.Error(w, "the request could not be completed", http.StatusInternalServerError)
	case rand.IntN(100) < s.faults.get(failPercent):
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	default:
		_, _ = w.Write(body)
	}
}

func (s *service) catalog(w http.ResponseWriter, r *http.Request) {
	if !s.begin(r.Context()) {
		return
	}
	var stock int
	err := s.withConn(r.Context(), func(c *sql.Conn) error {
		return c.QueryRowContext(r.Context(), "SELECT sum(stock) FROM inventory").Scan(&stock)
	})
	size := s.faults.get(payloadKiB)
	if size == 0 {
		size = defaultPayloadKiB
	}
	s.finish(w, bytes.Repeat([]byte("a"), size<<10), err)
}

func (s *service) order(w http.ResponseWriter, r *http.Request) {
	if !s.begin(r.Context()) {
		return
	}
	err := s.withConn(r.Context(), func(c *sql.Conn) error {
		_, err := c.ExecContext(r.Context(), "UPDATE inventory SET stock = stock - 1 WHERE sku = $1", rand.IntN(stockRows))
		return err
	})
	s.finish(w, []byte("ordered\n"), err)
}

// withConn does work on a pooled connection, kept for a while when done if so set.
func (s *service) withConn(ctx context.Context, work func(*sql.Conn) error) error {
	c, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := work(c); err != nil {
		return err
	}
	sleep(ctx, milliseconds(s.faults.get(poolHoldMS)))
	return nil
}

// fulfil sends a message and waits until the consumer has dealt with it.
func (s *service) fulfil(w http.ResponseWriter, r *http.Request) {
	if !s.begin(r.Context()) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), fulfilWait)
	defer cancel()
	id, done := uuid.NewString(), make(chan struct{})
	s.waiting.Store(id, done)
	defer s.waiting.Delete(id)
	record := &kgo.Record{Topic: fulfilTopic, Key: []byte(id)}
	otel.GetTextMapPropagator().Inject(ctx, recordHeaders{record})
	if err := s.kafka.ProduceSync(ctx, record).FirstErr(); err != nil {
		s.finish(w, nil, err)
		return
	}
	select {
	case <-done:
		s.finish(w, []byte("fulfilled\n"), nil)
	case <-ctx.Done():
		http.Error(w, "not fulfilled in time", http.StatusGatewayTimeout)
	}
}

// receive wakes the requests whose messages the consumer has dealt with.
func (s *service) receive(ctx context.Context) error {
	for {
		fetches := s.kafka.PollFetches(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		fetches.EachRecord(func(r *kgo.Record) {
			if done, ok := s.waiting.LoadAndDelete(string(r.Key)); ok {
				close(done.(chan struct{}))
			}
		})
	}
}

// openDatabase opens DATABASE_URL under a name PostgreSQL shows for its sessions.
func openDatabase(name string, limit int) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		// The parser's own error may quote the URL.
		return nil, fmt.Errorf("DATABASE_URL is not a valid PostgreSQL URL")
	}
	cfg.RuntimeParams["application_name"] = name
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(limit)
	db.SetMaxIdleConns(limit)
	return db, nil
}

func createSchema(ctx context.Context, db *sql.DB) error {
	for _, statement := range []string{
		"CREATE TABLE IF NOT EXISTS inventory (sku int PRIMARY KEY, stock bigint NOT NULL)",
		fmt.Sprintf("INSERT INTO inventory SELECT n, 1000000000 FROM generate_series(0, %d) n ON CONFLICT DO NOTHING", stockRows-1),
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func openKafka(opts ...kgo.Opt) (*kgo.Client, error) {
	return kgo.NewClient(append([]kgo.Opt{
		kgo.SeedBrokers(strings.Split(env("KAFKA_BROKERS", "kafka:9092"), ",")...),
		kgo.ProducerLinger(0), kgo.FetchMaxWait(500 * time.Millisecond),
	}, opts...)...)
}

// retry tries for two minutes, for what the process needs to start.
func retry(ctx context.Context, try func(context.Context) error) error {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := try(attempt)
		cancel()
		if err == nil || time.Now().After(deadline) || !sleep(ctx, time.Second) {
			return err
		}
	}
}

// recordHeaders carries a trace in a message's headers.
type recordHeaders struct{ record *kgo.Record }

var _ propagation.TextMapCarrier = recordHeaders{}

func (h recordHeaders) Get(key string) string {
	for _, header := range h.record.Headers {
		if header.Key == key {
			return string(header.Value)
		}
	}
	return ""
}

func (h recordHeaders) Set(key, value string) {
	h.record.Headers = append(h.record.Headers, kgo.RecordHeader{Key: key, Value: []byte(value)})
}

func (h recordHeaders) Keys() []string {
	var keys []string
	for _, header := range h.record.Headers {
		keys = append(keys, header.Key)
	}
	return keys
}

// retransmits reads the TCP segments sent again from the kernel's counters for
// this pod's network, 0 where there are none to read.
func retransmits(path string) uint64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var names []string
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "Tcp:" {
			continue
		}
		if names == nil {
			names = fields
			continue
		}
		for i, name := range names {
			if name == "RetransSegs" && i < len(fields) {
				n, _ := strconv.ParseUint(fields[i], 10, 64)
				return n
			}
		}
	}
	return 0
}
