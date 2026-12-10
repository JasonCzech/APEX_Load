//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// The execution leader bounds each renewal attempt and retries one that
// hangs (a pooled connection left dead by a PostgreSQL failover that
// black-holes the old address) on a short timer while its term lasts
// (pkg/api executionLeadership.leaseCallTimeoutLocked). That only helps if
// the retry does not get the dead connection back: a lease call whose
// context ends must leave the lease pool without its connection. pgx's
// default context watcher sets a past deadline on the socket, the read fails,
// and pgconn closes the connection, which database/sql then discards. The
// other pooled lease connection, idle and just as dead, is checked within the
// retry's connect bound before the retry uses it (leaseConnector.checkPooled):
// it does not answer, so it is closed and the single retry opens a fresh
// connection. This test pins that on the real lease pool, through a proxy that stops
// forwarding the connections open when a "failover" happens and forwards new
// ones normally. It also pins that pgconn, closing the interrupted
// connection, sends a best-effort cancel request on a new connection: a
// cancel that cannot stop statement bytes already on their way, which is why
// a renewal given up can still land late (executionLeadership.tick).
func TestSchedulerLeaseRenewalGivenUpOnAHungConnectionRetriesOnAFreshOne(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	schema := fmt.Sprintf("apexload_hung_lease_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+quotePostgresIdentifier(schema)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+quotePostgresIdentifier(schema)+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	scoped, err := url.Parse(postgresIntegrationURLWithSearchPath(t, databaseURL, schema))
	if err != nil {
		t.Fatal(err)
	}
	upstream := scoped.Host
	if scoped.Port() == "" {
		upstream = net.JoinHostPort(scoped.Hostname(), "5432")
	}
	proxy := startBlackholeProxy(t, upstream)
	scoped.Host = proxy.addr()
	store, err := NewPostgresStore(scoped.String(), StoreConnectionOptions{MaxOpenConns: 4}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	// Runs before store.Close: cut every proxied connection, so closing the
	// store does not wait on frozen ones.
	t.Cleanup(proxy.closeConns)

	owner := "controller-hung/0123456789abcdef/1"
	acquired, term, err := store.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
	if err != nil || !acquired || term == nil {
		t.Fatalf("acquisition = (%v, %+v, %v), want acquired", acquired, term, err)
	}

	// Fill the lease pool: both of its connections open and idle.
	var held []*sql.Conn
	for range postgresLeasePoolConns {
		conn, err := store.db.leaseDB.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.PingContext(ctx); err != nil {
			t.Fatal(err)
		}
		held = append(held, conn)
	}
	for _, conn := range held {
		_ = conn.Close()
	}
	if idle := store.db.leaseDB.db.Stats().Idle; idle != postgresLeasePoolConns {
		t.Fatalf("test precondition: idle lease connections = %d, want %d", idle, postgresLeasePoolConns)
	}

	// The "failover": every connection open now goes silent.
	frozen := proxy.freezeAll()
	if frozen < postgresLeasePoolConns {
		t.Fatalf("test precondition: froze %d connections, want at least the %d pooled lease ones", frozen, postgresLeasePoolConns)
	}
	failed := 0
	for {
		// The first attempt is given up at 2 s; the retry, like the leader's
		// last attempt, has more time than its connect bound (500ms).
		attemptTimeout := 2 * time.Second
		if failed > 0 {
			attemptTimeout = 10 * time.Second
		}
		attemptCtx, cancelAttempt := context.WithTimeout(WithSchedulerLeaseConnectTimeout(context.Background(), 500*time.Millisecond), attemptTimeout)
		started := time.Now()
		renewed, renewedTerm, err := store.TryAcquireSchedulerLeaseTermContext(attemptCtx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
		cancelAttempt()
		elapsed := time.Since(started)
		if err == nil {
			if !renewed || renewedTerm == nil || renewedTerm.Generation != term.Generation || renewedTerm.OwnerID != owner {
				t.Fatalf("renewal after %d given-up attempts = (%v, %+v), want the same term renewed", failed, renewed, renewedTerm)
			}
			// The other pooled connection, frozen too, was checked for its
			// 500ms before the retry opened a fresh one.
			if elapsed < 500*time.Millisecond || elapsed > 5*time.Second {
				t.Fatalf("retry renewed after %v, want about the 500ms check of the dead pooled connection", elapsed)
			}
			break
		}
		failed++
		t.Logf("renewal attempt %d gave up after %v: %v", failed, elapsed.Round(time.Millisecond), err)
		if elapsed > attemptTimeout+8*time.Second {
			t.Fatalf("renewal attempt %d took %v, past its %v context", failed, elapsed, attemptTimeout)
		}
		// Only the first attempt may hang: its connection is discarded, and
		// the other pooled connection, idle and frozen too, is given up at
		// the check. Were either handed to the retry, it would hang again.
		if failed > 1 {
			t.Fatalf("renewal still hanging after %d attempts: the retry was given a pooled dead connection", failed)
		}
	}
	if failed == 0 {
		t.Fatal("test precondition: no renewal attempt hung on a frozen connection")
	}
	// Both frozen lease connections were closed by the client: the given-up
	// attempt's and the one the check gave up (pgconn's asynchronous close,
	// which waits up to 15 s for the server). (The main pool's frozen
	// connections stay.)
	deadline := time.Now().Add(25 * time.Second)
	for proxy.frozenClosedByClient() < postgresLeasePoolConns {
		if time.Now().After(deadline) {
			t.Fatalf("frozen connections closed by the client = %d, want the %d lease connections", proxy.frozenClosedByClient(), postgresLeasePoolConns)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if proxy.cancelRequests.Load() == 0 {
		t.Fatal("no cancel request was sent for the given-up attempt")
	}
}

// After a failover the retry of a renewal given up on a dead pooled
// connection opens a new one, and that dial can hang too: a DNS answer still
// cached with the old address, or a virtual IP or Service endpoint not yet
// moved. The execution leader gives that retry the rest of its term, so the
// lease pool bounds every dial by a connect timeout (leaseConnector) that the
// lease call carries: a hung dial fails with ErrSchedulerLeaseConnectTimeout
// (no context error, so the leader does not take it for an attempt given up
// at its bound) while the call still has time, and the next attempt dials
// again and renews the term once new dials get through. A call without a
// bound of its own gets the last bound one named.
func TestSchedulerLeaseRenewalDialThatHangsFailsAtTheConnectTimeout(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	schema := fmt.Sprintf("apexload_hung_dial_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+quotePostgresIdentifier(schema)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+quotePostgresIdentifier(schema)+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	scoped, err := url.Parse(postgresIntegrationURLWithSearchPath(t, databaseURL, schema))
	if err != nil {
		t.Fatal(err)
	}
	upstream := scoped.Host
	if scoped.Port() == "" {
		upstream = net.JoinHostPort(scoped.Hostname(), "5432")
	}
	proxy := startBlackholeProxy(t, upstream)
	scoped.Host = proxy.addr()
	store, err := NewPostgresStore(scoped.String(), StoreConnectionOptions{MaxOpenConns: 4}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	t.Cleanup(proxy.closeConns)

	owner := "controller-hung-dial/0123456789abcdef/1"
	acquired, term, err := store.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
	if err != nil || !acquired || term == nil {
		t.Fatalf("acquisition = (%v, %+v, %v), want acquired", acquired, term, err)
	}

	// The "failover": the open connections go silent, and so does every
	// connection opened in the next 9 s.
	hangUntil := time.Now().Add(9 * time.Second)
	proxy.hangNewConnsUntil(hangUntil)
	proxy.freezeAll()

	// The renewal on the dead pooled connection is given up at its bound; its
	// connection and the idle one are discarded.
	attemptCtx, cancelAttempt := context.WithTimeout(context.Background(), time.Second)
	_, _, err = store.TryAcquireSchedulerLeaseTermContext(attemptCtx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
	cancelAttempt()
	if err == nil {
		t.Fatal("test precondition: the renewal on a frozen pooled connection was answered")
	}

	// The retry has the rest of the term (20 s here), but its dial hangs and
	// fails at the 1 s connect timeout it carries.
	lastAttempt := func(connectTimeout time.Duration) (time.Duration, error) {
		t.Helper()
		callCtx, cancelCall := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancelCall()
		if connectTimeout > 0 {
			callCtx = WithSchedulerLeaseConnectTimeout(callCtx, connectTimeout)
		}
		started := time.Now()
		renewed, renewedTerm, err := store.TryAcquireSchedulerLeaseTermContext(callCtx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
		elapsed := time.Since(started)
		if err == nil && (!renewed || renewedTerm == nil || renewedTerm.Generation != term.Generation || renewedTerm.OwnerID != owner) {
			t.Fatalf("renewal = (%v, %+v), want the same term renewed", renewed, renewedTerm)
		}
		if err != nil && callCtx.Err() != nil {
			t.Fatalf("renewal ran out its own 20s context after %v: %v", elapsed, err)
		}
		return elapsed, err
	}
	elapsed, err := lastAttempt(time.Second)
	if !errors.Is(err, ErrSchedulerLeaseConnectTimeout) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("renewal whose dial hangs = %v after %v, want ErrSchedulerLeaseConnectTimeout without a context error", err, elapsed)
	}
	if elapsed < time.Second || elapsed > 3*time.Second {
		t.Fatalf("renewal whose dial hangs failed after %v, want about the 1s connect timeout", elapsed)
	}
	// Without a bound of its own a lease call's dial gets the last bound a
	// lease call named (the 1 s above), as database/sql's background opener
	// does.
	elapsed, err = lastAttempt(0)
	if !errors.Is(err, ErrSchedulerLeaseConnectTimeout) {
		t.Fatalf("renewal whose dial hangs, no bound of its own = %v after %v, want ErrSchedulerLeaseConnectTimeout", err, elapsed)
	}
	if elapsed < time.Second || elapsed > 3*time.Second {
		t.Fatalf("renewal whose dial hangs, no bound of its own, failed after %v, want about the last named 1s", elapsed)
	}
	if proxy.hungStartupDials() < 2 {
		t.Fatalf("test precondition: %d startup dials hung from the start, want the two dials", proxy.hungStartupDials())
	}

	// Once new connections get through, the next attempt dials again and
	// renews the term. Attempts keep failing fast until then.
	for {
		elapsed, err = lastAttempt(time.Second)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrSchedulerLeaseConnectTimeout) {
			t.Fatalf("renewal while dials hang = %v after %v, want ErrSchedulerLeaseConnectTimeout", err, elapsed)
		}
		if time.Now().After(hangUntil.Add(10 * time.Second)) {
			t.Fatalf("renewal still failing %v after new connections got through: %v", time.Since(hangUntil), err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if time.Now().Before(hangUntil) {
		t.Fatal("a renewal was answered while new connections hung")
	}
}

// With a DSN that lists two hosts (host=a,b) pgx tries them in turn. After a
// failover whose old address (the first host here) black-holes every new
// connection, the lease pool's dial gives that address its connect bound and
// then tries the second host, the live database, within the same dial: the
// renewal lands on the first attempt that dials, whether the DSN sets no
// connect_timeout or a longer one. Before the bound was per address, the
// first host used up the whole dial and the second was never tried, so no
// replica could renew or acquire the lease.
func TestSchedulerLeaseDialTriesTheNextHostAfterABlackHoledOne(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	for _, tc := range []struct {
		name           string
		connectTimeout string
	}{{name: "no connect_timeout"}, {name: "longer connect_timeout", connectTimeout: "30"}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			admin, err := sql.Open("pgx", databaseURL)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { admin.Close() })
			schema := fmt.Sprintf("apexload_two_host_lease_%d", time.Now().UnixNano())
			if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+quotePostgresIdentifier(schema)); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+quotePostgresIdentifier(schema)+" CASCADE"); err != nil {
					t.Error(err)
				}
			})
			scoped, err := url.Parse(postgresIntegrationURLWithSearchPath(t, databaseURL, schema))
			if err != nil {
				t.Fatal(err)
			}
			upstream := scoped.Host
			if scoped.Port() == "" {
				upstream = net.JoinHostPort(scoped.Hostname(), "5432")
			}
			if tc.connectTimeout != "" {
				query := scoped.Query()
				query.Set("connect_timeout", tc.connectTimeout)
				scoped.RawQuery = query.Encode()
			}
			// The first host is the proxy (the primary before the failover),
			// the second the database itself.
			proxy := startBlackholeProxy(t, upstream)
			scoped.Host = proxy.addr() + "," + upstream
			store, err := NewPostgresStore(scoped.String(), StoreConnectionOptions{MaxOpenConns: 4}, false)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { store.Close() })
			t.Cleanup(proxy.closeConns)

			owner := "controller-two-host/0123456789abcdef/1"
			acquired, term, err := store.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
			if err != nil || !acquired || term == nil {
				t.Fatalf("acquisition = (%v, %+v, %v), want acquired", acquired, term, err)
			}

			// The "failover": the first host's open connections go silent, and
			// so does every new connection to it.
			proxy.hangNewConnsUntil(time.Now().Add(time.Hour))
			proxy.freezeAll()

			// The renewal on the dead pooled connection is given up at its
			// bound; its connection and the idle one are discarded.
			attemptCtx, cancelAttempt := context.WithTimeout(context.Background(), time.Second)
			_, _, err = store.TryAcquireSchedulerLeaseTermContext(attemptCtx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
			cancelAttempt()
			if err == nil {
				t.Fatal("test precondition: the renewal on a frozen pooled connection was answered")
			}

			// The retry dials: the first host hangs for its 1 s, then the
			// second answers and the term is renewed.
			callCtx, cancelCall := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancelCall()
			started := time.Now()
			renewed, renewedTerm, err := store.TryAcquireSchedulerLeaseTermContext(WithSchedulerLeaseConnectTimeout(callCtx, time.Second), ExecutionLeaseName, owner, time.Now(), 30*time.Second)
			elapsed := time.Since(started)
			if err != nil || !renewed || renewedTerm == nil || renewedTerm.Generation != term.Generation || renewedTerm.OwnerID != owner {
				t.Fatalf("renewal after %v = (%v, %+v, %v), want the same term renewed through the second host", elapsed, renewed, renewedTerm, err)
			}
			if elapsed < time.Second || elapsed > 5*time.Second {
				t.Fatalf("renewal took %v, want about the first host's 1s bound", elapsed)
			}
			if proxy.hungStartupDials() < 1 {
				t.Fatal("test precondition: the renewal's dial did not try the black-holed first host")
			}
		})
	}
}

// A renewal given up on one pooled connection while the database is only slow
// (or at max_connections, refusing new connections) must not cost the lease
// pool its other, healthy connection: the retry checks it, finds it
// answering and renews on it, without opening a connection. Before, the
// store closed every idle lease connection with the one given up, so the
// retry had to dial: on a database slow to open connections it failed, and
// at max_connections the freed slots went to other clients. Here only the
// connection the first attempt takes is frozen (that attempt stands for one
// slow past its bound); the other stays healthy.
func TestSchedulerLeaseRenewalGivenUpKeepsTheHealthyPooledConnection(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	schema := fmt.Sprintf("apexload_kept_lease_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+quotePostgresIdentifier(schema)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+quotePostgresIdentifier(schema)+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	scoped, err := url.Parse(postgresIntegrationURLWithSearchPath(t, databaseURL, schema))
	if err != nil {
		t.Fatal(err)
	}
	upstream := scoped.Host
	if scoped.Port() == "" {
		upstream = net.JoinHostPort(scoped.Hostname(), "5432")
	}
	proxy := startBlackholeProxy(t, upstream)
	scoped.Host = proxy.addr()
	store, err := NewPostgresStore(scoped.String(), StoreConnectionOptions{MaxOpenConns: 4}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	t.Cleanup(proxy.closeConns)

	owner := "controller-kept/0123456789abcdef/1"
	acquired, term, err := store.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
	if err != nil || !acquired || term == nil {
		t.Fatalf("acquisition = (%v, %+v, %v), want acquired", acquired, term, err)
	}
	// Fill the lease pool. The connection returned last is the one the next
	// lease call takes (database/sql reuses the most recently returned).
	var held []*sql.Conn
	for range postgresLeasePoolConns {
		conn, err := store.db.leaseDB.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.PingContext(ctx); err != nil {
			t.Fatal(err)
		}
		held = append(held, conn)
	}
	var next string
	if err := held[len(held)-1].Raw(func(driverConn any) error {
		next = driverConn.(*stdlib.Conn).Conn().PgConn().Conn().LocalAddr().String()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, conn := range held {
		_ = conn.Close()
	}
	if idle := store.db.leaseDB.db.Stats().Idle; idle != postgresLeasePoolConns {
		t.Fatalf("test precondition: idle lease connections = %d, want %d", idle, postgresLeasePoolConns)
	}
	if !proxy.freezeClient(next) {
		t.Fatalf("test precondition: no proxied connection from %s", next)
	}

	attemptCtx, cancelAttempt := context.WithTimeout(WithSchedulerLeaseConnectTimeout(context.Background(), 2*time.Second), time.Second)
	_, _, err = store.TryAcquireSchedulerLeaseTermContext(attemptCtx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
	cancelAttempt()
	if err == nil {
		t.Fatal("test precondition: the renewal on the frozen pooled connection was answered")
	}
	dials := proxy.startupDials()

	retryCtx, cancelRetry := context.WithTimeout(WithSchedulerLeaseConnectTimeout(context.Background(), 2*time.Second), 10*time.Second)
	defer cancelRetry()
	renewed, renewedTerm, err := store.TryAcquireSchedulerLeaseTermContext(retryCtx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
	if err != nil || !renewed || renewedTerm == nil || renewedTerm.Generation != term.Generation || renewedTerm.OwnerID != owner {
		t.Fatalf("retry = (%v, %+v, %v), want the same term renewed", renewed, renewedTerm, err)
	}
	if opened := proxy.startupDials() - dials; opened != 0 {
		t.Fatalf("the retry opened %d connections, want it to renew on the healthy pooled one", opened)
	}
	if open := store.db.leaseDB.db.Stats().OpenConnections; open != 1 {
		t.Fatalf("open lease connections after the retry = %d, want the healthy one", open)
	}
}

// blackholeProxy forwards TCP connections to upstream until they are frozen:
// a frozen connection's bytes are read and dropped in both directions, as on
// a network path that black-holes them, so neither end sees an error.
type blackholeProxy struct {
	listener net.Listener
	upstream string
	// hangUntil, in Unix nanoseconds, freezes connections accepted before it
	// from the start: a dial that hangs (hangNewConnsUntil).
	hangUntil atomic.Int64
	// hungStartup counts the connections frozen when accepted whose first
	// message is a startup (or SSL) request: dials, not pgconn's cancel
	// requests.
	hungStartup atomic.Int32
	// startups counts every connection whose first message is a startup (or
	// SSL) request.
	startups atomic.Int32

	mu    sync.Mutex
	conns []*blackholeConn
	// cancelRequests counts connections that opened with a PostgreSQL
	// CancelRequest (plaintext connections only).
	cancelRequests atomic.Int32
}

type blackholeConn struct {
	client, server net.Conn
	frozen         atomic.Bool
	clientClosed   atomic.Bool
	// hungAtOpen: frozen when accepted (hangNewConnsUntil).
	hungAtOpen bool
}

func startBlackholeProxy(t *testing.T, upstream string) *blackholeProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &blackholeProxy{listener: listener, upstream: upstream}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", upstream)
			if err != nil {
				_ = client.Close()
				continue
			}
			conn := &blackholeConn{client: client, server: server}
			if time.Now().UnixNano() < p.hangUntil.Load() {
				conn.frozen.Store(true)
				conn.hungAtOpen = true
			}
			p.mu.Lock()
			p.conns = append(p.conns, conn)
			p.mu.Unlock()
			wg.Add(2)
			go func() {
				defer wg.Done()
				conn.pipe(client, server, func(first []byte) {
					if isPostgresCancelRequest(first) {
						p.cancelRequests.Add(1)
						return
					}
					p.startups.Add(1)
					if conn.hungAtOpen {
						p.hungStartup.Add(1)
					}
				})
				conn.clientClosed.Store(true)
				_ = server.Close()
			}()
			go func() {
				defer wg.Done()
				conn.pipe(server, client, nil)
				_ = client.Close()
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		p.closeConns()
		wg.Wait()
	})
	return p
}

// closeConns closes both ends of every proxied connection.
func (p *blackholeProxy) closeConns() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, conn := range p.conns {
		_ = conn.client.Close()
		_ = conn.server.Close()
	}
}

func (p *blackholeProxy) addr() string { return p.listener.Addr().String() }

// freezeAll freezes every connection open now and reports how many.
func (p *blackholeProxy) freezeAll() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, conn := range p.conns {
		if !conn.clientClosed.Load() {
			conn.frozen.Store(true)
			n++
		}
	}
	return n
}

// freezeClient freezes the connection from the client address addr and
// reports whether there is one.
func (p *blackholeProxy) freezeClient(addr string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, conn := range p.conns {
		if conn.client.RemoteAddr().String() == addr {
			conn.frozen.Store(true)
			return true
		}
	}
	return false
}

// startupDials reports how many connections opened with a startup (or SSL)
// request: dials, not cancel requests.
func (p *blackholeProxy) startupDials() int { return int(p.startups.Load()) }

// hangNewConnsUntil freezes every connection accepted before until from its
// first byte: the client's connection attempt hangs, as one to an address
// that black-holes it, until then.
func (p *blackholeProxy) hangNewConnsUntil(until time.Time) {
	p.hangUntil.Store(until.UnixNano())
}

// hungStartupDials reports how many connections frozen when accepted were
// dials (their first message a startup or SSL request), leaving out the
// CancelRequest connections pgconn opens when it gives up a connection.
func (p *blackholeProxy) hungStartupDials() int { return int(p.hungStartup.Load()) }

// frozenClosedByClient reports how many frozen connections the client has
// closed.
func (p *blackholeProxy) frozenClosedByClient() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, conn := range p.conns {
		if conn.frozen.Load() && conn.clientClosed.Load() {
			n++
		}
	}
	return n
}

// isPostgresCancelRequest reports whether a connection's first bytes are a
// PostgreSQL CancelRequest: length 16, request code 80877102.
func isPostgresCancelRequest(first []byte) bool {
	return len(first) >= 8 && binary.BigEndian.Uint32(first[:4]) == 16 && binary.BigEndian.Uint32(first[4:8]) == 80877102
}

// pipe copies src to dst until src ends, dropping everything once the
// connection is frozen. onFirst, when set, sees the first bytes read.
func (c *blackholeConn) pipe(src, dst net.Conn, onFirst func([]byte)) {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 && onFirst != nil {
			onFirst(buf[:n])
			onFirst = nil
		}
		if n > 0 && !c.frozen.Load() {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				_, _ = io.Copy(io.Discard, src)
				return
			}
		}
		if err != nil {
			return
		}
	}
}
