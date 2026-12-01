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
	if !errors.Is(err, ErrSchedulerLeaseNotConnected) {
		t.Fatalf("connect timeout error %v does not report that no connection was opened", err)
	}
}

// An address's own timeout (pgx's connect_timeout) or a lookup's that ended
// the dial before the dial's bound is a connect timeout too, not the caller's
// deadline; one followed by another address's failure did not end the dial,
// which is then reported as that failure. Either way the error matches what
// the driver's matches, except the context errors, and reports that no
// connection was opened.
func TestLeaseConnectorClassifiesTheDialsLastFailure(t *testing.T) {
	refused := errors.New("connection refused")
	badPassword := errors.New("FATAL: password authentication failed (SQLSTATE 28P01)")
	addressTimeout := fmt.Errorf("10.0.0.1:5432: timeout: %w", context.DeadlineExceeded)
	lookupTimeout := &leaseLookupTimeoutError{err: errors.New("lookup old-primary: i/o timeout")}
	for _, tc := range []struct {
		name     string
		failures []error
		cause    error
		timedOut bool
	}{
		{name: "address timeout last", failures: []error{fmt.Errorf("10.0.0.2:5432: %w", refused), addressTimeout}, cause: refused, timedOut: true},
		{name: "address timeout, then refused", failures: []error{addressTimeout, fmt.Errorf("10.0.0.2:5432: %w", refused)}, cause: refused},
		{name: "lookup timeout, then refused", failures: []error{lookupTimeout, fmt.Errorf("10.0.0.2:5432: %w", refused)}, cause: refused},
		{name: "lookup timeout, then bad password", failures: []error{lookupTimeout, fmt.Errorf("10.0.0.2:5432: %w", badPassword)}, cause: badPassword},
		{name: "lookup timeout only", failures: []error{lookupTimeout}, cause: lookupTimeout, timedOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			driverErr := fmt.Errorf("failed to connect: %w", errors.Join(tc.failures...))
			connector := &leaseConnector{Connector: &fakeLeaseDialer{err: driverErr}}
			_, err := connector.Connect(WithSchedulerLeaseConnectTimeout(context.Background(), time.Minute))
			if got := errors.Is(err, ErrSchedulerLeaseConnectTimeout); got != tc.timedOut {
				t.Fatalf("dial = %v: connect timeout %v, want %v", err, got, tc.timedOut)
			}
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				t.Fatalf("dial = %v, want no context error (the connect timeout's, not the caller's)", err)
			}
			if !errors.Is(err, tc.cause) || !errors.Is(err, ErrSchedulerLeaseNotConnected) {
				t.Fatalf("dial = %v, want it to match the driver's cause and ErrSchedulerLeaseNotConnected", err)
			}
		})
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
	if !errors.Is(err, ErrSchedulerLeaseNotConnected) {
		t.Fatalf("dial ended by the caller's deadline = %v, want ErrSchedulerLeaseNotConnected too", err)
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
	_, err = connector.Connect(WithSchedulerLeaseConnectTimeout(context.Background(), time.Second))
	if !errors.Is(err, refused) || errors.Is(err, ErrSchedulerLeaseConnectTimeout) || !errors.Is(err, ErrSchedulerLeaseNotConnected) {
		t.Fatalf("refused dial = %v, want the driver's error, not a connect timeout", err)
	}
	if err.Error() != refused.Error() {
		t.Fatalf("refused dial's message = %q, want the driver's %q", err.Error(), refused.Error())
	}
	if SchedulerLeaseConnectWithinDeadline(context.Background()) || !SchedulerLeaseConnectWithinDeadline(WithSchedulerLeaseConnectWithinDeadline(context.Background())) {
		t.Fatal("WithSchedulerLeaseConnectWithinDeadline is not reported")
	}
}

// A dial gets the bound once for each host name it looks up and once for
// each address pgx tries in turn with its own timeout: a run of one address
// (a host's TLS and plain attempts) once, an unresolved host once, a host
// whose lookup failed not at all.
func TestLeaseConnectUnits(t *testing.T) {
	resolved := map[string]leaseConnectLookup{
		"one":      {addrs: []string{"10.0.0.1"}},
		"two":      {addrs: []string{"10.0.0.2"}},
		"many":     {addrs: []string{"10.0.0.3", "10.0.0.4", "10.0.0.5"}},
		"withport": {addrs: []string{"10.0.0.6:6000", "10.0.0.6:6001"}},
		"failed":   {err: errors.New("no such host")},
	}
	for _, tc := range []struct {
		name                     string
		entries                  []leaseConnectEntry
		wantLookups, wantAddress int
	}{
		{name: "one host", entries: []leaseConnectEntry{{"one", 5432}}, wantLookups: 1, wantAddress: 1},
		{name: "TLS and plain attempts of one host", entries: []leaseConnectEntry{{"one", 5432}, {"one", 5432}}, wantLookups: 1, wantAddress: 1},
		{name: "two hosts", entries: []leaseConnectEntry{{"one", 5432}, {"two", 5432}}, wantLookups: 2, wantAddress: 2},
		{name: "two hosts, TLS and plain", entries: []leaseConnectEntry{{"one", 5432}, {"one", 5432}, {"two", 5432}, {"two", 5432}}, wantLookups: 2, wantAddress: 2},
		{name: "one host, ports differ", entries: []leaseConnectEntry{{"one", 5432}, {"one", 5433}}, wantLookups: 1, wantAddress: 2},
		{name: "three addresses", entries: []leaseConnectEntry{{"many", 5432}}, wantLookups: 1, wantAddress: 3},
		{name: "three addresses, TLS and plain", entries: []leaseConnectEntry{{"many", 5432}, {"many", 5432}}, wantLookups: 1, wantAddress: 6},
		{name: "lookup answers ports", entries: []leaseConnectEntry{{"withport", 5432}}, wantLookups: 1, wantAddress: 2},
		{name: "not yet resolved", entries: []leaseConnectEntry{{"pending-a", 5432}, {"pending-a", 5432}, {"pending-b", 5432}}, wantLookups: 2, wantAddress: 2},
		{name: "lookup failed", entries: []leaseConnectEntry{{"failed", 5432}, {"one", 5432}}, wantLookups: 2, wantAddress: 1},
		{name: "socket", entries: []leaseConnectEntry{{"/var/run/postgresql", 5432}, {"one", 5432}}, wantLookups: 1, wantAddress: 2},
		{name: "none", wantAddress: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookups, addresses := leaseConnectUnits(tc.entries, resolved)
			if lookups != tc.wantLookups || addresses != tc.wantAddress {
				t.Fatalf("units = %d lookups, %d addresses; want %d, %d", lookups, addresses, tc.wantLookups, tc.wantAddress)
			}
		})
	}
	if got := scaleDuration(time.Duration(1<<62), 4); got <= 0 {
		t.Fatalf("scaled bound overflowed to %v", got)
	}
	if got := scaleDuration(time.Second, 0); got != 0 {
		t.Fatalf("no units scaled to %v, want 0", got)
	}
}

// The budget lowers the per-address connect_timeout to the bound (never
// raising one the DSN set lower), looks every host up once while planning and
// answers pgx's repeated lookups from that, gives the dial's deadline one
// bound per lookup and per address found, and bounds each lookup, whose
// timeout matches context.DeadlineExceeded.
func TestLeaseConnectBudgetPlansTheDial(t *testing.T) {
	for _, tc := range []struct {
		dsn  time.Duration
		want time.Duration
	}{{0, time.Second}, {30 * time.Second, time.Second}, {200 * time.Millisecond, 200 * time.Millisecond}} {
		config := &pgconn.Config{Host: "db", Port: 5432, ConnectTimeout: tc.dsn, LookupFunc: func(context.Context, string) ([]string, error) { return nil, nil }}
		budget := newLeaseConnectBudget(context.Background(), time.Second, false)
		budget.plan(context.Background(), config)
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
	budget := newLeaseConnectBudget(context.Background(), time.Second, false)
	defer budget.stop()
	budget.plan(context.Background(), config)
	if got := lookups.Load(); got != 2 {
		t.Fatalf("lookups made while planning = %d, want one per host", got)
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
	// Two lookups, then db's three addresses for its TLS attempts, again for
	// its plain ones, then standby's one: seven addresses tried in turn.
	if got := budget.total(); got != 9*time.Second {
		t.Fatalf("planned bound after the lookups = %v, want 9s", got)
	}
	if got := budget.addressBound(); got != time.Second || config.ConnectTimeout != time.Second {
		t.Fatalf("per-address bound = %v (connect_timeout %v), want the 1s bound", got, config.ConnectTimeout)
	}

	hung := &pgconn.Config{Host: "db", Port: 5432, LookupFunc: func(ctx context.Context, _ string) ([]string, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	parent, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	slow := newLeaseConnectBudget(parent, 50*time.Millisecond, false)
	defer slow.stop()
	started := time.Now()
	slow.plan(parent, hung)
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("planning with a hung lookup took %v, want it ended at the 50ms bound", elapsed)
	}
	if _, err := hung.LookupFunc(parent, "db"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hung lookup = %v, want an error matching context.DeadlineExceeded", err)
	}
}

// A call that asks for it (WithSchedulerLeaseConnectWithinDeadline) has each
// address's bound lowered so every address it found, and one bound to spare,
// fit before its deadline; without a deadline, or without asking, it keeps
// the bound.
func TestLeaseConnectBudgetFitsTheAddressesWithinTheDeadline(t *testing.T) {
	twoHosts := func() *pgconn.Config {
		return &pgconn.Config{
			Host: "old", Port: 5432,
			Fallbacks:  []*pgconn.FallbackConfig{{Host: "new", Port: 5432}},
			LookupFunc: func(_ context.Context, host string) ([]string, error) { return []string{host + "-ip"}, nil },
		}
	}
	parent, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		within bool
		low    time.Duration
		high   time.Duration
	}{
		{name: "asked, 30s deadline, two addresses", ctx: parent, within: true, low: 9 * time.Second, high: 10 * time.Second},
		{name: "not asked", ctx: parent, low: 15 * time.Second, high: 15 * time.Second},
		{name: "asked, no deadline", ctx: context.Background(), within: true, low: 15 * time.Second, high: 15 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := twoHosts()
			budget := newLeaseConnectBudget(tc.ctx, 15*time.Second, tc.within)
			defer budget.stop()
			budget.plan(budget.ctx, config)
			got := budget.addressBound()
			if got < tc.low || got > tc.high || config.ConnectTimeout != got {
				t.Fatalf("per-address bound = %v (connect_timeout %v), want within [%v, %v]", got, config.ConnectTimeout, tc.low, tc.high)
			}
			if want := 2*15*time.Second + 2*got; budget.total() != want {
				t.Fatalf("dial's bound = %v, want %v (two lookups, two addresses)", budget.total(), want)
			}
		})
	}
}

// The dial's deadline counts as having ended it only when it had passed by
// the time pgx returned.
func TestLeaseConnectBudgetExpiredBy(t *testing.T) {
	budget := newLeaseConnectBudget(context.Background(), 20*time.Millisecond, false)
	defer budget.stop()
	before := time.Now()
	if budget.expiredBy(time.Now()) {
		t.Fatal("budget expired before its deadline")
	}
	<-budget.ctx.Done()
	if !budget.expiredBy(time.Now()) {
		t.Fatal("budget not expired after its deadline")
	}
	if budget.expiredBy(before) {
		t.Fatal("an error returned before the deadline was taken for its timeout")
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
			// The second host's failure ended the dial, not the first's
			// timeout.
			if errors.Is(err, ErrSchedulerLeaseConnectTimeout) || errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrSchedulerLeaseNotConnected) {
				t.Fatalf("dial = %v, want the second host's failure, not a connect timeout, without a context error", err)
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

	// A call that asks to fit its deadline tries both black-holed hosts and
	// fails with a connect timeout of its own before that deadline.
	t.Run("two black-holed hosts within the deadline", func(t *testing.T) {
		other := startLeaseTestListener(t, false)
		before := other.accepted.Load()
		connector, err := postgresLeaseConnector(fmt.Sprintf("host=127.0.0.1,127.0.0.1 port=%d,%d user=apexload dbname=apexload sslmode=disable", blackhole.port, other.port), StoreConnectionOptions{})
		if err != nil {
			t.Fatal(err)
		}
		const deadline = 1500 * time.Millisecond
		parent, cancel := context.WithTimeout(context.Background(), deadline)
		defer cancel()
		started := time.Now()
		_, err = connector.Connect(WithSchedulerLeaseConnectWithinDeadline(WithSchedulerLeaseConnectTimeout(parent, time.Minute)))
		elapsed := time.Since(started)
		if parent.Err() != nil {
			t.Fatalf("the call's deadline ended the dial after %v: %v", elapsed, err)
		}
		if other.accepted.Load() == before {
			t.Fatalf("the second host was never tried; dial failed after %v: %v", elapsed, err)
		}
		if !errors.Is(err, ErrSchedulerLeaseConnectTimeout) || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("dial = %v, want ErrSchedulerLeaseConnectTimeout without a context error", err)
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

// fakePooledLeaseConn is a pooled lease connection for checkPooled: its ping
// answers after delay, or hangs until its context ends (dead).
type fakePooledLeaseConn struct {
	dead   bool
	delay  time.Duration
	pinged atomic.Int32
	closed atomic.Bool
}

func (c *fakePooledLeaseConn) Ping(ctx context.Context) error {
	c.pinged.Add(1)
	if c.dead {
		<-ctx.Done()
		return ctx.Err()
	}
	select {
	case <-time.After(c.delay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *fakePooledLeaseConn) Close(ctx context.Context) error {
	if ctx.Err() == nil {
		return errors.New("closed with a context that can still wait")
	}
	c.closed.Store(true)
	return nil
}

// A lease call given up (markGivenUp) no longer discards the lease pool's
// other connections; each one last taken before it is checked when a call
// takes it, within the call's connect bound: (a) one left dead by a failover
// is closed at that bound and the call is told to ping, which fails at once
// on the closed connection, so database/sql discards it and the call dials;
// (b, c) a healthy one, on a database that is merely slow or refuses new
// connections, answers and is the call's without another ping. A connection
// taken since, or any connection before a call was given up, gets pgx's own
// rule (a ping when idle for over a second) and is not pinged here.
func TestLeaseConnectorChecksPooledConnectionsAfterACallGivenUp(t *testing.T) {
	connector := &leaseConnector{}
	ctx := WithSchedulerLeaseConnectTimeout(context.Background(), 100*time.Millisecond)

	// Before any call was given up: pgx's rule, no ping here.
	for _, tc := range []struct {
		idle time.Duration
		want bool
	}{{idle: 500 * time.Millisecond, want: false}, {idle: 2 * time.Second, want: true}} {
		conn := &fakePooledLeaseConn{dead: true}
		if got := connector.checkPooled(ctx, tc.idle, conn); got != tc.want || conn.pinged.Load() != 0 || conn.closed.Load() {
			t.Fatalf("idle %v before a call given up = %v (pinged %d, closed %v), want %v without a ping", tc.idle, got, conn.pinged.Load(), conn.closed.Load(), tc.want)
		}
	}

	connector.markGivenUp()
	acrossTheCut := leaseClockNow() + time.Hour // last taken before the call given up

	// (a) Dead: closed at the connect bound, and the call told to ping.
	dead := &fakePooledLeaseConn{dead: true}
	started := time.Now()
	if !connector.checkPooled(ctx, acrossTheCut, dead) {
		t.Fatal("a dead pooled connection was handed to the call")
	}
	if elapsed := time.Since(started); elapsed < 100*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("dead pooled connection checked for %v, want about the 100ms connect bound", elapsed)
	}
	if !dead.closed.Load() {
		t.Fatal("the dead pooled connection was not closed")
	}

	// (b, c) Healthy, if slow: handed to the call, not closed, not pinged
	// again.
	healthy := &fakePooledLeaseConn{delay: 30 * time.Millisecond}
	if connector.checkPooled(ctx, acrossTheCut, healthy) || healthy.closed.Load() || healthy.pinged.Load() != 1 {
		t.Fatalf("healthy pooled connection: pinged %d, closed %v; want it kept after one ping", healthy.pinged.Load(), healthy.closed.Load())
	}

	// The check is bounded by the call's own deadline too.
	short, cancel := context.WithTimeout(WithSchedulerLeaseConnectTimeout(context.Background(), time.Hour), 50*time.Millisecond)
	defer cancel()
	dead = &fakePooledLeaseConn{dead: true}
	started = time.Now()
	if !connector.checkPooled(short, acrossTheCut, dead) || !dead.closed.Load() {
		t.Fatal("a dead pooled connection was not given up at the call's deadline")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("dead pooled connection checked for %v, past the call's 50ms deadline", elapsed)
	}

	// Taken since the call given up: pgx's rule again.
	time.Sleep(20 * time.Millisecond)
	taken := &fakePooledLeaseConn{dead: true}
	if connector.checkPooled(ctx, 10*time.Millisecond, taken) || taken.pinged.Load() != 0 {
		t.Fatalf("connection taken after the call given up was checked (pinged %d)", taken.pinged.Load())
	}
}

// Only the execution lease's reserved pool records a call given up.
func TestMarkLeaseCallGivenUp(t *testing.T) {
	connector := &leaseConnector{}
	db := &storeDB{leaseDB: &storeDB{leaseConnector: connector}}
	db.markLeaseCallGivenUp("scenario-scheduler")
	if connector.givenUpAt.Load() != 0 {
		t.Fatal("another lease's call given up was recorded on the execution lease pool")
	}
	db.markLeaseCallGivenUp(ExecutionLeaseName)
	if connector.givenUpAt.Load() == 0 {
		t.Fatal("the execution lease call given up was not recorded")
	}
	(&storeDB{}).markLeaseCallGivenUp(ExecutionLeaseName) // no lease pool (SQLite): nothing to do
	var none *storeDB
	none.markLeaseCallGivenUp(ExecutionLeaseName)
}
