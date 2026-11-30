//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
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
)

// The execution leader bounds each renewal attempt and retries one that
// hangs (a pooled connection left dead by a PostgreSQL failover that
// black-holes the old address) on a short timer while its term lasts
// (pkg/api executionLeadership.leaseCallTimeoutLocked). That only helps if
// the retry does not get the dead connection back: a lease call whose
// context ends must leave the lease pool without its connection. pgx's
// default context watcher sets a past deadline on the socket, the read fails,
// and pgconn closes the connection, which database/sql then discards. This
// test pins that on the real lease pool, through a proxy that stops
// forwarding the connections open when a "failover" happens and forwards new
// ones normally.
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

	// The "failover": every connection open now goes silent.
	frozen := proxy.freezeAll()
	if frozen == 0 {
		t.Fatal("test precondition: no connection to freeze")
	}
	failed := 0
	for {
		attemptCtx, cancelAttempt := context.WithTimeout(context.Background(), 2*time.Second)
		started := time.Now()
		renewed, renewedTerm, err := store.TryAcquireSchedulerLeaseTermContext(attemptCtx, ExecutionLeaseName, owner, time.Now(), 30*time.Second)
		cancelAttempt()
		if err == nil {
			if !renewed || renewedTerm == nil || renewedTerm.Generation != term.Generation || renewedTerm.OwnerID != owner {
				t.Fatalf("renewal after %d given-up attempts = (%v, %+v), want the same term renewed", failed, renewed, renewedTerm)
			}
			break
		}
		failed++
		t.Logf("renewal attempt %d gave up after %v: %v", failed, time.Since(started).Round(time.Millisecond), err)
		if elapsed := time.Since(started); elapsed > 10*time.Second {
			t.Fatalf("renewal attempt %d took %v, past its 2s context", failed, elapsed)
		}
		// Each given-up attempt can hang only on a connection opened before
		// the freeze; were its connection returned to the pool, the next
		// attempt would hang on it again.
		if failed > postgresLeasePoolConns {
			t.Fatalf("renewal still hanging after %d attempts: a given-up lease call's connection was reused", failed)
		}
	}
	if failed == 0 {
		t.Fatal("test precondition: no renewal attempt hung on a frozen connection")
	}
	// The connection of every given-up attempt was closed by the client.
	deadline := time.Now().Add(20 * time.Second)
	for proxy.frozenClosedByClient() < failed {
		if time.Now().After(deadline) {
			t.Fatalf("frozen connections closed by the client = %d, want at least %d (one per given-up attempt)", proxy.frozenClosedByClient(), failed)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// blackholeProxy forwards TCP connections to upstream until they are frozen:
// a frozen connection's bytes are read and dropped in both directions, as on
// a network path that black-holes them, so neither end sees an error.
type blackholeProxy struct {
	listener net.Listener
	upstream string

	mu    sync.Mutex
	conns []*blackholeConn
}

type blackholeConn struct {
	client, server net.Conn
	frozen         atomic.Bool
	clientClosed   atomic.Bool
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
			p.mu.Lock()
			p.conns = append(p.conns, conn)
			p.mu.Unlock()
			wg.Add(2)
			go func() {
				defer wg.Done()
				conn.pipe(client, server)
				conn.clientClosed.Store(true)
				_ = server.Close()
			}()
			go func() {
				defer wg.Done()
				conn.pipe(server, client)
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

// pipe copies src to dst until src ends, dropping everything once the
// connection is frozen.
func (c *blackholeConn) pipe(src, dst net.Conn) {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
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
