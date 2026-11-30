package storage

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// fakeLeaseDialer is a driver.Connector whose Connect either hangs until its
// context ends (returning the context error wrapped, as pgx does), fails with
// a fixed error, or succeeds.
type fakeLeaseDialer struct {
	hang bool
	err  error
}

type fakeLeaseDriverConn struct{ driver.Conn }

// fakeDialError stands for the driver's own error type (pgx's
// *pgconn.ConnectError) wrapping the context error.
type fakeDialError struct{ err error }

func (e *fakeDialError) Error() string { return "failed to connect: timeout: " + e.err.Error() }
func (e *fakeDialError) Unwrap() error { return e.err }

func (d *fakeLeaseDialer) Connect(ctx context.Context) (driver.Conn, error) {
	if d.hang {
		<-ctx.Done()
		return nil, &fakeDialError{err: ctx.Err()}
	}
	if d.err != nil {
		return nil, d.err
	}
	return fakeLeaseDriverConn{}, nil
}

func (d *fakeLeaseDialer) Driver() driver.Driver { return nil }

// A dial that hangs is ended at the connect timeout the lease call carries,
// with an error of its own that wraps no context error, so the execution
// leader does not take it for an attempt given up at its bound. The driver's
// error stays in it for errors.As.
func TestLeaseConnectorEndsAHungDialAtItsConnectTimeout(t *testing.T) {
	connector := &leaseConnector{Connector: &fakeLeaseDialer{hang: true}}
	parent, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	started := time.Now()
	conn, err := connector.Connect(WithSchedulerLeaseConnectTimeout(parent, 50*time.Millisecond))
	elapsed := time.Since(started)
	if conn != nil || !errors.Is(err, ErrSchedulerLeaseConnectTimeout) {
		t.Fatalf("hung dial = (%v, %v), want ErrSchedulerLeaseConnectTimeout", conn, err)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("connect timeout error %v wraps a context error", err)
	}
	var dialErr *fakeDialError
	if !errors.As(err, &dialErr) {
		t.Fatalf("connect timeout error %v lost the driver's error", err)
	}
	if elapsed < 50*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("hung dial ended after %v, want about the 50ms connect timeout", elapsed)
	}
	if parent.Err() != nil {
		t.Fatal("test precondition: the lease call's own context ended")
	}
}

// An address's own timeout (pgx's connect_timeout) that ended the dial
// before the dial's bound is a connect timeout too, not the caller's
// deadline, and the error still matches what the driver's matches, except
// the context errors.
func TestLeaseConnectorClassifiesAnAddressTimeoutAsAConnectTimeout(t *testing.T) {
	refused := errors.New("connection refused")
	driverErr := fmt.Errorf("failed to connect: %w", errors.Join(
		fmt.Errorf("10.0.0.1:5432: timeout: %w", context.DeadlineExceeded),
		fmt.Errorf("10.0.0.2:5432: %w", refused),
	))
	connector := &leaseConnector{Connector: &fakeLeaseDialer{err: driverErr}}
	_, err := connector.Connect(WithSchedulerLeaseConnectTimeout(context.Background(), time.Minute))
	if !errors.Is(err, ErrSchedulerLeaseConnectTimeout) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("dial ended by an address's timeout = %v, want ErrSchedulerLeaseConnectTimeout without a context error", err)
	}
	if !errors.Is(err, refused) {
		t.Fatalf("connect timeout error %v lost the driver's cause", err)
	}
}

// The caller's context ending first is the caller's: its error passes
// through unchanged (a lease attempt given up at its bound).
func TestLeaseConnectorLeavesTheCallersDeadlineToTheCaller(t *testing.T) {
	connector := &leaseConnector{Connector: &fakeLeaseDialer{hang: true}}
	parent, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := connector.Connect(WithSchedulerLeaseConnectTimeout(parent, time.Minute))
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrSchedulerLeaseConnectTimeout) {
		t.Fatalf("dial ended by the caller's deadline = %v, want the context error", err)
	}

	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := connector.Connect(canceled); !errors.Is(err, context.Canceled) || errors.Is(err, ErrSchedulerLeaseConnectTimeout) {
		t.Fatalf("dial of a canceled call = %v, want context.Canceled", err)
	}
}

// Without a bound of its own a dial gets the last bound a lease call named,
// or the default before any (a background opener's, a release's); the
// startup check gets its own longer bound and leaves the named one alone. A
// bound that is not positive is ignored; other errors and connections pass
// through.
func TestLeaseConnectorDefaultsAndPassThrough(t *testing.T) {
	if got := SchedulerLeaseConnectTimeout(context.Background()); got != DefaultSchedulerLeaseConnectTimeout {
		t.Fatalf("default connect timeout = %v, want %v", got, DefaultSchedulerLeaseConnectTimeout)
	}
	if DefaultSchedulerLeaseConnectTimeout < 10*time.Second {
		t.Fatalf("default connect timeout %v does not leave room for a DNS lookup's second try (5 s each)", DefaultSchedulerLeaseConnectTimeout)
	}
	for _, bound := range []time.Duration{0, -time.Second} {
		if got := SchedulerLeaseConnectTimeout(WithSchedulerLeaseConnectTimeout(context.Background(), bound)); got != DefaultSchedulerLeaseConnectTimeout {
			t.Fatalf("connect timeout with bound %v = %v, want the default", bound, got)
		}
	}
	if got := SchedulerLeaseConnectTimeout(WithSchedulerLeaseConnectTimeout(context.Background(), 7*time.Second)); got != 7*time.Second {
		t.Fatalf("connect timeout = %v, want 7s", got)
	}

	dialer := &fakeLeaseDialer{}
	connector := &leaseConnector{Connector: dialer}
	if got := connector.addressBound(context.Background()); got != DefaultSchedulerLeaseConnectTimeout {
		t.Fatalf("bound before any lease call named one = %v, want the default", got)
	}
	if got := connector.addressBound(withSchedulerLeaseStartupConnect(context.Background())); got != schedulerLeaseStartupConnectTimeout {
		t.Fatalf("startup check bound = %v, want %v", got, schedulerLeaseStartupConnectTimeout)
	}
	if got := connector.addressBound(context.Background()); got != DefaultSchedulerLeaseConnectTimeout {
		t.Fatalf("bound after the startup check = %v, want the default (the startup bound is not kept)", got)
	}
	if got := connector.addressBound(WithSchedulerLeaseConnectTimeout(context.Background(), 8*time.Second)); got != 8*time.Second {
		t.Fatalf("named bound = %v, want 8s", got)
	}
	if got := connector.addressBound(context.Background()); got != 8*time.Second {
		t.Fatalf("bound of a dial that names none = %v, want the last named 8s", got)
	}
	if got := connector.addressBound(WithSchedulerLeaseConnectTimeout(context.Background(), 0)); got != 8*time.Second {
		t.Fatalf("bound of a dial naming 0 = %v, want the last named 8s", got)
	}

	conn, err := connector.Connect(context.Background())
	if err != nil || conn == nil {
		t.Fatalf("dial = (%v, %v), want a connection", conn, err)
	}
	refused := errors.New("connection refused")
	dialer.err = refused
	if _, err := connector.Connect(WithSchedulerLeaseConnectTimeout(context.Background(), time.Second)); !errors.Is(err, refused) || errors.Is(err, ErrSchedulerLeaseConnectTimeout) {
		t.Fatalf("refused dial = %v, want the driver's error unchanged", err)
	}
}

// A dial gets the bound once for each address pgx tries in turn with its own
// timeout: a run of one address (a host's TLS and plain attempts) once, an
// unresolved host once (its lookup).
func TestLeaseConnectUnits(t *testing.T) {
	resolved := map[string]leaseConnectLookup{
		"one":      {addrs: []string{"10.0.0.1"}},
		"two":      {addrs: []string{"10.0.0.2"}},
		"many":     {addrs: []string{"10.0.0.3", "10.0.0.4", "10.0.0.5"}},
		"withport": {addrs: []string{"10.0.0.6:6000", "10.0.0.6:6001"}},
		"failed":   {err: errors.New("no such host")},
	}
	for _, tc := range []struct {
		name    string
		entries []leaseConnectEntry
		want    int
	}{
		{name: "one host", entries: []leaseConnectEntry{{"one", 5432}}, want: 1},
		{name: "TLS and plain attempts of one host", entries: []leaseConnectEntry{{"one", 5432}, {"one", 5432}}, want: 1},
		{name: "two hosts", entries: []leaseConnectEntry{{"one", 5432}, {"two", 5432}}, want: 2},
		{name: "two hosts, TLS and plain", entries: []leaseConnectEntry{{"one", 5432}, {"one", 5432}, {"two", 5432}, {"two", 5432}}, want: 2},
		{name: "one host, ports differ", entries: []leaseConnectEntry{{"one", 5432}, {"one", 5433}}, want: 2},
		{name: "three addresses", entries: []leaseConnectEntry{{"many", 5432}}, want: 3},
		{name: "three addresses, TLS and plain", entries: []leaseConnectEntry{{"many", 5432}, {"many", 5432}}, want: 6},
		{name: "lookup answers ports", entries: []leaseConnectEntry{{"withport", 5432}}, want: 2},
		{name: "not yet resolved", entries: []leaseConnectEntry{{"pending-a", 5432}, {"pending-a", 5432}, {"pending-b", 5432}}, want: 2},
		{name: "lookup failed", entries: []leaseConnectEntry{{"failed", 5432}, {"one", 5432}}, want: 2},
		{name: "socket", entries: []leaseConnectEntry{{"/var/run/postgresql", 5432}, {"one", 5432}}, want: 2},
		{name: "none", want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := leaseConnectUnits(tc.entries, resolved); got != tc.want {
				t.Fatalf("units = %d, want %d", got, tc.want)
			}
		})
	}
	if got := scaleDuration(time.Duration(1<<62), 4); got <= 0 {
		t.Fatalf("scaled bound overflowed to %v", got)
	}
}

// The budget lowers the per-address connect_timeout to the bound (never
// raising one the DSN set lower), answers a host's repeated lookups from the
// first, extends the dial's deadline by the addresses a lookup found, and
// bounds each lookup.
func TestLeaseConnectBudgetPlansTheDial(t *testing.T) {
	for _, tc := range []struct {
		dsn  time.Duration
		want time.Duration
	}{{0, time.Second}, {30 * time.Second, time.Second}, {200 * time.Millisecond, 200 * time.Millisecond}} {
		config := &pgconn.Config{Host: "db", Port: 5432, ConnectTimeout: tc.dsn, LookupFunc: func(context.Context, string) ([]string, error) { return nil, nil }}
		budget := newLeaseConnectBudget(context.Background(), time.Second)
		budget.plan(config)
		budget.stop()
		if config.ConnectTimeout != tc.want {
			t.Fatalf("connect_timeout %v planned as %v, want %v", tc.dsn, config.ConnectTimeout, tc.want)
		}
	}

	var lookups atomic.Int32
	config := &pgconn.Config{
		Host: "db", Port: 5432,
		Fallbacks: []*pgconn.FallbackConfig{{Host: "db", Port: 5432}, {Host: "standby", Port: 5432}, {Host: "standby", Port: 5432}},
		LookupFunc: func(_ context.Context, host string) ([]string, error) {
			lookups.Add(1)
			if host == "db" {
				return []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}, nil
			}
			return []string{"10.0.1.1"}, nil
		},
	}
	budget := newLeaseConnectBudget(context.Background(), time.Second)
	defer budget.stop()
	budget.plan(config)
	if got := budget.total(); got != 2*time.Second {
		t.Fatalf("planned bound before any lookup = %v, want 2s (two hosts)", got)
	}
	for range 2 {
		if addrs, err := config.LookupFunc(context.Background(), "db"); err != nil || len(addrs) != 3 {
			t.Fatalf("lookup = (%v, %v), want the three addresses", addrs, err)
		}
	}
	if _, err := config.LookupFunc(context.Background(), "standby"); err != nil {
		t.Fatal(err)
	}
	if got := lookups.Load(); got != 2 {
		t.Fatalf("lookups made = %d, want one per host", got)
	}
	// db's three addresses for its TLS attempts, again for its plain ones,
	// then standby's one: seven addresses tried in turn.
	if got := budget.total(); got != 7*time.Second {
		t.Fatalf("planned bound after the lookups = %v, want 7s", got)
	}

	hung := &pgconn.Config{Host: "db", Port: 5432, LookupFunc: func(ctx context.Context, _ string) ([]string, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	parent, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	slow := newLeaseConnectBudget(parent, 50*time.Millisecond)
	defer slow.stop()
	slow.plan(hung)
	started := time.Now()
	if _, err := hung.LookupFunc(parent, "db"); err == nil || time.Since(started) > 5*time.Second {
		t.Fatalf("hung lookup = %v after %v, want it ended at the 50ms bound", err, time.Since(started))
	}
	if !slow.lookupTimedOut.Load() {
		t.Fatal("a lookup ended at its bound was not recorded")
	}
}

// pgx tries a DSN's hosts one after another. With the first one
// black-holing the connection attempt (as an old primary's address can
// after a failover), the second is still tried within the dial's bound: each
// address gets the bound, whether the DSN sets no connect_timeout or a
// longer one. A single black-holed host still fails at the bound.
func TestLeaseConnectorTriesTheNextHostAfterABlackHoledOne(t *testing.T) {
	blackhole := startLeaseTestListener(t, false)
	second := startLeaseTestListener(t, true)
	const bound = 300 * time.Millisecond
	for _, tc := range []struct {
		name  string
		extra string
	}{{name: "no connect_timeout"}, {name: "longer connect_timeout", extra: " connect_timeout=30"}} {
		t.Run(tc.name, func(t *testing.T) {
			before := second.accepted.Load()
			dsn := fmt.Sprintf("host=127.0.0.1,127.0.0.1 port=%d,%d user=apexload dbname=apexload sslmode=disable%s", blackhole.port, second.port, tc.extra)
			connector, err := postgresLeaseConnector(dsn, StoreConnectionOptions{})
			if err != nil {
				t.Fatal(err)
			}
			parent, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			started := time.Now()
			conn, err := connector.Connect(WithSchedulerLeaseConnectTimeout(parent, bound))
			elapsed := time.Since(started)
			if conn != nil {
				_ = conn.Close()
				t.Fatal("test precondition: the second host answered as PostgreSQL")
			}
			if second.accepted.Load() == before {
				t.Fatalf("the second host was never tried; dial failed after %v: %v", elapsed, err)
			}
			if elapsed < bound || elapsed > 2*bound+time.Second {
				t.Fatalf("dial failed after %v, want about the %v bound of the black-holed host", elapsed, bound)
			}
			if !errors.Is(err, ErrSchedulerLeaseConnectTimeout) || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("dial = %v, want ErrSchedulerLeaseConnectTimeout without a context error", err)
			}
			var connectErr *pgconn.ConnectError
			if !errors.As(err, &connectErr) {
				t.Fatalf("dial error %v lost pgx's ConnectError", err)
			}
		})
	}

	t.Run("one black-holed host", func(t *testing.T) {
		connector, err := postgresLeaseConnector(fmt.Sprintf("host=127.0.0.1 port=%d user=apexload dbname=apexload sslmode=prefer", blackhole.port), StoreConnectionOptions{})
		if err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		_, err = connector.Connect(WithSchedulerLeaseConnectTimeout(context.Background(), bound))
		elapsed := time.Since(started)
		if !errors.Is(err, ErrSchedulerLeaseConnectTimeout) {
			t.Fatalf("dial = %v, want ErrSchedulerLeaseConnectTimeout", err)
		}
		// sslmode=prefer's TLS and plain attempts share the address's bound.
		if elapsed < bound || elapsed > bound+time.Second {
			t.Fatalf("dial failed after %v, want about the %v bound", elapsed, bound)
		}
	})
}

// leaseTestListener accepts TCP connections and either holds them silent (a
// black hole) or closes them at once (closeAtOnce), counting them.
type leaseTestListener struct {
	port     int
	accepted atomic.Int32
}

func startLeaseTestListener(t *testing.T, closeAtOnce bool) *leaseTestListener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, portText, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	l := &leaseTestListener{port: port}
	var (
		mu    sync.Mutex
		conns []net.Conn
		wg    sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			l.accepted.Add(1)
			if closeAtOnce {
				_ = conn.Close()
				continue
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		wg.Wait()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	return l
}
