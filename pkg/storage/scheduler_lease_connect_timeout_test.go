package storage

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// fakeLeaseDialer is a driver.Connector whose Connect either hangs until its
// context ends (returning the context error wrapped, as pgx does), fails with
// a fixed error, or succeeds. It records each dial context's deadline.
type fakeLeaseDialer struct {
	hang bool
	err  error

	mu        sync.Mutex
	deadlines []time.Time
}

type fakeLeaseDriverConn struct{ driver.Conn }

func (d *fakeLeaseDialer) Connect(ctx context.Context) (driver.Conn, error) {
	deadline, _ := ctx.Deadline()
	d.mu.Lock()
	d.deadlines = append(d.deadlines, deadline)
	d.mu.Unlock()
	if d.hang {
		<-ctx.Done()
		return nil, fmt.Errorf("failed to connect: timeout: %w", ctx.Err())
	}
	if d.err != nil {
		return nil, d.err
	}
	return fakeLeaseDriverConn{}, nil
}

func (d *fakeLeaseDialer) Driver() driver.Driver { return nil }

func (d *fakeLeaseDialer) lastDeadline() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.deadlines[len(d.deadlines)-1]
}

// A dial that hangs is ended at the connect timeout the lease call carries,
// with an error of its own that wraps no context error, so the execution
// leader does not take it for an attempt given up at its bound.
func TestLeaseConnectorEndsAHungDialAtItsConnectTimeout(t *testing.T) {
	dialer := &fakeLeaseDialer{hang: true}
	connector := leaseConnector{Connector: dialer}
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
	if elapsed < 50*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("hung dial ended after %v, want about the 50ms connect timeout", elapsed)
	}
	if parent.Err() != nil {
		t.Fatal("test precondition: the lease call's own context ended")
	}
}

// The caller's context ending first is the caller's: its error passes
// through unchanged (a lease attempt given up at its bound).
func TestLeaseConnectorLeavesTheCallersDeadlineToTheCaller(t *testing.T) {
	dialer := &fakeLeaseDialer{hang: true}
	connector := leaseConnector{Connector: dialer}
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

// Without a bound of its own a lease call's dial gets the default; a bound
// that is not positive is ignored; other errors and connections pass
// through.
func TestLeaseConnectorDefaultsAndPassThrough(t *testing.T) {
	if got := SchedulerLeaseConnectTimeout(context.Background()); got != DefaultSchedulerLeaseConnectTimeout {
		t.Fatalf("default connect timeout = %v, want %v", got, DefaultSchedulerLeaseConnectTimeout)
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
	connector := leaseConnector{Connector: dialer}
	started := time.Now()
	conn, err := connector.Connect(context.Background())
	if err != nil || conn == nil {
		t.Fatalf("dial = (%v, %v), want a connection", conn, err)
	}
	if deadline := dialer.lastDeadline(); deadline.Before(started.Add(DefaultSchedulerLeaseConnectTimeout)) || deadline.After(time.Now().Add(DefaultSchedulerLeaseConnectTimeout)) {
		t.Fatalf("dial deadline %v, want the default %v from the call", deadline.Sub(started), DefaultSchedulerLeaseConnectTimeout)
	}

	refused := errors.New("connection refused")
	dialer.err = refused
	if _, err := connector.Connect(WithSchedulerLeaseConnectTimeout(context.Background(), time.Second)); !errors.Is(err, refused) || errors.Is(err, ErrSchedulerLeaseConnectTimeout) {
		t.Fatalf("refused dial = %v, want the driver's error unchanged", err)
	}
}
