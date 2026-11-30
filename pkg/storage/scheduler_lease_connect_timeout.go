package storage

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"
)

// ErrSchedulerLeaseConnectTimeout reports that the reserved PostgreSQL lease
// pool could not open a connection within its connect timeout while the lease
// call itself still had time. It deliberately does not wrap
// context.DeadlineExceeded: the call was not given up at its own bound (the
// execution leader records such a cut as a lower bound on the link's latency),
// it failed with an error and can be retried at once on a new dial.
var ErrSchedulerLeaseConnectTimeout = errors.New("scheduler lease connection not opened within its connect timeout")

// DefaultSchedulerLeaseConnectTimeout bounds one connection opened by the
// reserved lease pool when the lease call names no bound of its own
// (WithSchedulerLeaseConnectTimeout): the execution leader's base renewal
// attempt bound with the default 30 s lease TTL.
const DefaultSchedulerLeaseConnectTimeout = 5 * time.Second

type schedulerLeaseConnectTimeoutKey struct{}

// WithSchedulerLeaseConnectTimeout returns ctx carrying the bound for any
// connection the reserved lease pool opens for a lease call made with it. A
// bound that is not positive leaves the default
// (DefaultSchedulerLeaseConnectTimeout).
func WithSchedulerLeaseConnectTimeout(ctx context.Context, timeout time.Duration) context.Context {
	if timeout <= 0 {
		return ctx
	}
	return context.WithValue(ctx, schedulerLeaseConnectTimeoutKey{}, timeout)
}

// SchedulerLeaseConnectTimeout is the connect bound ctx carries for the
// reserved lease pool, or the default.
func SchedulerLeaseConnectTimeout(ctx context.Context) time.Duration {
	if timeout, ok := ctx.Value(schedulerLeaseConnectTimeoutKey{}).(time.Duration); ok && timeout > 0 {
		return timeout
	}
	return DefaultSchedulerLeaseConnectTimeout
}

// leaseConnector opens the reserved lease pool's connections, each within a
// connect timeout (SchedulerLeaseConnectTimeout) that covers the whole of it:
// the host name's resolution, every address tried, TLS and the startup
// exchange. pgx's own connect_timeout covers each address separately and not
// the resolution, and the lease pool would otherwise have none unless the DSN
// sets it.
//
// The bound matters after a PostgreSQL failover. A renewal given up on a dead
// pooled connection is retried with the rest of the term (the execution
// leader's last attempt), on a fresh connection; a dial that hangs (a DNS
// answer still cached with the old address, or a virtual IP or Service
// endpoint not yet moved, which black-holes the connection attempt) would hold
// that retry to the local deadline and lose the term. Bounded, it fails with
// ErrSchedulerLeaseConnectTimeout while time remains, and the leader's next
// retry dials again. Every dial resolves the host name afresh (pgx looks it
// up on each connection; Go does not cache the answer), so it can reach the
// new primary once the DNS answer changes.
type leaseConnector struct {
	driver.Connector
}

// postgresLeaseConnector is the reserved lease pool's connector: the main
// pool's (postgresConnector), each connection bounded by a connect timeout.
func postgresLeaseConnector(databaseURL string, options StoreConnectionOptions) (driver.Connector, error) {
	connector, err := postgresConnector(databaseURL, options, nil)
	if err != nil {
		return nil, err
	}
	return leaseConnector{Connector: connector}, nil
}

func (c leaseConnector) Connect(ctx context.Context) (driver.Conn, error) {
	timeout := SchedulerLeaseConnectTimeout(ctx)
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := c.Connector.Connect(dialCtx)
	if err != nil && ctx.Err() == nil && dialCtx.Err() != nil {
		// The connect timeout ended it, not the caller: an error of its own,
		// without the context error pgx wraps.
		return nil, fmt.Errorf("%w (%s): %s", ErrSchedulerLeaseConnectTimeout, timeout, err.Error())
	}
	return conn, err
}
