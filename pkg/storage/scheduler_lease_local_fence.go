package storage

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"
)

// SchedulerLeaseLocalDeadline answers, for a lease owner token this process
// holds, how much time is left before the holder's own conservative local
// lease deadline (anchored before the renewal request was sent, so it never
// outlasts the database's expiry). known is false for a token the holder does
// not recognise; the store then relies on the database check alone.
//
// A known answer of SchedulerLeaseTokenRefused means the holder's term for the
// token has ended (superseded, refused by the database, released, or this
// process stepped down): the store refuses the write as not held. Any other
// remaining time of zero or less means only that the token is at its local
// deadline: the term may still continue (a renewal in flight can extend it),
// so the store refuses the write with ErrSchedulerLeaseLocalDeadline, which is
// retryable, not a lease loss.
//
// The answer is a duration, not an instant, so the holder may keep its
// deadline on any monotonic clock; the store measures the remaining time on
// its own.
type SchedulerLeaseLocalDeadline func(leaseName, ownerID string) (remaining time.Duration, known bool)

// SchedulerLeaseTokenRefused is the remaining time a SchedulerLeaseLocalDeadline
// answers for a token whose term has ended for its holder.
const SchedulerLeaseTokenRefused time.Duration = math.MinInt64

// ErrSchedulerLeaseLocalDeadline reports a fenced transaction refused or ended
// at the writer's local lease deadline (less its headroom), before it could
// commit; it is rolled back. It does not mean the lease was lost: the writer's
// term may continue after a late renewal. Callers retry while their term is
// current, and treat it as lost only once the term has ended.
var ErrSchedulerLeaseLocalDeadline = errors.New("scheduler lease local deadline reached before the fenced transaction committed")

// schedulerLeaseLocalFences holds the local-deadline providers registered with
// one store. Fenced transactions consult it before they lock the lease row
// (HA-19): a writer past its own deadline is refused without taking the lock,
// and a writer before it has the rest of its transaction bounded by it, so a
// slow or deposed replica cannot keep the lease row locked after its lease
// has ended and starve the healthy leader's renewal.
type schedulerLeaseLocalFences struct {
	mu        sync.RWMutex
	next      uint64
	providers map[uint64]SchedulerLeaseLocalDeadline
}

func (f *schedulerLeaseLocalFences) register(fn SchedulerLeaseLocalDeadline) func() {
	if f == nil || fn == nil {
		return func() {}
	}
	f.mu.Lock()
	if f.providers == nil {
		f.providers = map[uint64]SchedulerLeaseLocalDeadline{}
	}
	f.next++
	id := f.next
	f.providers[id] = fn
	f.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			delete(f.providers, id)
			f.mu.Unlock()
		})
	}
}

// remaining asks every provider about one token. Providers are called without
// the registry lock held: they take their own locks.
func (f *schedulerLeaseLocalFences) remaining(leaseName, ownerID string) (time.Duration, bool) {
	if f == nil {
		return 0, false
	}
	f.mu.RLock()
	if len(f.providers) == 0 {
		f.mu.RUnlock()
		return 0, false
	}
	providers := make([]SchedulerLeaseLocalDeadline, 0, len(f.providers))
	for _, provider := range f.providers {
		providers = append(providers, provider)
	}
	f.mu.RUnlock()
	for _, provider := range providers {
		if remaining, known := provider(leaseName, ownerID); known {
			return remaining, true
		}
	}
	return 0, false
}

// RegisterSchedulerLeaseLocalDeadline installs a local-deadline provider for
// the lease terms this process holds and returns the function that removes
// it. Owner tokens are unique per acquisition, so several providers (several
// lease holders sharing one store) never answer for the same token.
func (s *SQLiteStore) RegisterSchedulerLeaseLocalDeadline(fn SchedulerLeaseLocalDeadline) func() {
	if s == nil || s.db == nil {
		return func() {}
	}
	return s.db.localFences.register(fn)
}

// storeTxLeaseFence bounds one transaction by its writer's local lease
// deadline.
type storeTxLeaseFence struct {
	ctx      context.Context
	deadline time.Time
}

// localSchedulerLeaseRemaining is the writer's own view of its lease term.
func (tx *storeTx) localSchedulerLeaseRemaining(leaseName, ownerID string) (time.Duration, bool) {
	if tx == nil || tx.localFences == nil {
		return 0, false
	}
	return tx.localFences.remaining(leaseName, ownerID)
}

// bindLeaseDeadline bounds the rest of the transaction by the writer's local
// lease deadline: every later statement (including the lease row lock wait)
// is cancelled when it passes, the transaction itself is rolled back then
// even if the caller is between statements, and Commit refuses after it. A
// second, later deadline in the same transaction never extends the first.
func (tx *storeTx) bindLeaseDeadline(remaining time.Duration) {
	deadline := time.Now().Add(remaining)
	tx.fenceMu.Lock()
	defer tx.fenceMu.Unlock()
	parent := context.Background()
	if current := tx.fence; current != nil {
		if !deadline.Before(current.deadline) {
			return
		}
		parent = current.ctx
	}
	ctx, cancel := context.WithDeadline(parent, deadline)
	tx.fenceCancels = append(tx.fenceCancels, cancel)
	if tx.cancel != nil {
		// Roll the transaction back (database/sql does it when the BeginTx
		// context ends) and so release the lease row lock, instead of holding
		// it until a slow caller's next round trip.
		tx.fenceRollbackStops = append(tx.fenceRollbackStops, context.AfterFunc(ctx, tx.cancel))
	}
	tx.fence = &storeTxLeaseFence{ctx: ctx, deadline: deadline}
	tx.statementParent, tx.statementCtx = nil, nil
}

// disarmLeaseRollback stops the deadline rollback just before COMMIT is
// sent, so a COMMIT in flight when the deadline passes is not cancelled
// client-side (which would report a committed write as failed). It reports
// false when the rollback has already been triggered: the transaction is
// then being rolled back and must not be committed.
func (tx *storeTx) disarmLeaseRollback() bool {
	tx.fenceMu.Lock()
	stops := tx.fenceRollbackStops
	tx.fenceRollbackStops = nil
	tx.fenceMu.Unlock()
	disarmed := true
	for _, stop := range stops {
		if !stop() {
			disarmed = false
		}
	}
	return disarmed
}

func (tx *storeTx) leaseFence() *storeTxLeaseFence {
	if tx == nil {
		return nil
	}
	tx.fenceMu.Lock()
	defer tx.fenceMu.Unlock()
	return tx.fence
}

// leaseDeadlinePassed reports whether a bound transaction reached its
// writer's local lease deadline.
func (tx *storeTx) leaseDeadlinePassed() bool {
	fence := tx.leaseFence()
	return fence != nil && !time.Now().Before(fence.deadline)
}

// LocalDeadlineError is the store's annotation of a statement error that a
// bound fenced transaction's local deadline caused: the deadline itself (a
// cancelled statement context), or one of the server-side limits the bound
// fence set (lock_timeout, statement_timeout,
// idle_in_transaction_session_timeout, transaction_timeout). It is
// ErrSchedulerLeaseLocalDeadline (errors.Is), retryable like it, and keeps the
// statement error as its cause. Its own type lets callers tell this
// annotation, which is one deadline refusal as a whole, from an errors.Join
// that merely contains the sentinel next to unrelated failures.
type LocalDeadlineError struct {
	Cause error
}

func (e *LocalDeadlineError) Error() string {
	if e.Cause == nil {
		return ErrSchedulerLeaseLocalDeadline.Error()
	}
	return ErrSchedulerLeaseLocalDeadline.Error() + ": " + e.Cause.Error()
}

// Is makes the annotation ErrSchedulerLeaseLocalDeadline.
func (e *LocalDeadlineError) Is(target error) bool { return target == ErrSchedulerLeaseLocalDeadline }

// Unwrap returns the statement error.
func (e *LocalDeadlineError) Unwrap() error { return e.Cause }

func localDeadlineError(cause error) error { return &LocalDeadlineError{Cause: cause} }

// statementContext ends a statement at the writer's local lease deadline when
// the transaction is bound by one.
func (tx *storeTx) statementContext(ctx context.Context) context.Context {
	if tx == nil {
		return ctx
	}
	tx.fenceMu.Lock()
	defer tx.fenceMu.Unlock()
	fence := tx.fence
	if fence == nil {
		return ctx
	}
	if ctx == nil || ctx == context.Background() || ctx == context.TODO() {
		return fence.ctx
	}
	// Callers usually pass the same context to every statement: reuse one
	// merged context per caller context rather than one per statement.
	if tx.statementParent == ctx && tx.statementCtx != nil {
		return tx.statementCtx
	}
	merged, cancel := context.WithCancel(ctx)
	// The fence context is cancelled when the transaction ends, which also
	// releases this one.
	context.AfterFunc(fence.ctx, cancel)
	tx.statementParent, tx.statementCtx = ctx, merged
	return merged
}

// leaseDeadlineError marks a statement error caused by the writer's own
// lease deadline as ErrSchedulerLeaseLocalDeadline (LocalDeadlineError;
// retryable: the term may still go on), keeping the original error as its
// cause. That is an error after the deadline ended the transaction, and on
// PostgreSQL a cancellation by one of the server-side limits the bound fence
// set (lockOrStatementTimeoutFromFence). An operator's lower limit or a
// cancel that fires before the deadline is reported as itself. A COMMIT
// error is never passed here (see storeTx.Commit). QueryRowContext cannot be
// wrapped (a *sql.Row carries only its own error); its errors at the
// deadline are context or ErrTxDone errors, which callers already retry.
func (tx *storeTx) leaseDeadlineError(err error) error {
	if err == nil || errors.Is(err, ErrSchedulerLeaseLocalDeadline) {
		return err
	}
	if tx.fenceDeadlineExceeded() || tx.lockOrStatementTimeoutFromFence(err) {
		return localDeadlineError(err)
	}
	return err
}

// postgresServerLimitSlack is how early, by this process's clock, a
// server-side limit the bound fence set may fire and still count as the
// fence's own. Those limits start no earlier than the bind and are rounded up
// to whole milliseconds, so they fire at or after the deadline; the slack
// only absorbs timer granularity.
const postgresServerLimitSlack = 10 * time.Millisecond

// lockOrStatementTimeoutFromFence reports whether err is a PostgreSQL
// cancellation by a limit the bound fence set: a lock, statement, idle or
// transaction timeout that fired once the fence's deadline (less the
// slack) had passed. None of those limits fires earlier, so one that fires
// earlier is an operator's lower setting or a cancel.
func (tx *storeTx) lockOrStatementTimeoutFromFence(err error) bool {
	fence := tx.leaseFence()
	return fence != nil && tx.dialect == storeDialectPostgres && postgresLockOrStatementTimeout(err) &&
		!time.Now().Before(fence.deadline.Add(-postgresServerLimitSlack))
}

// fenceDeadlineExceeded reports whether the transaction's lease deadline has
// ended it, so an error from it means "lease lost", not a database failure.
func (tx *storeTx) fenceDeadlineExceeded() bool {
	fence := tx.leaseFence()
	return fence != nil && fence.ctx.Err() != nil && !time.Now().Before(fence.deadline)
}

// releaseLeaseFence frees the transaction's contexts once it has ended.
func (tx *storeTx) releaseLeaseFence() {
	if tx == nil {
		return
	}
	tx.fenceMu.Lock()
	cancels := tx.fenceCancels
	tx.fenceCancels = nil
	tx.fenceRollbackStops = nil
	tx.statementParent, tx.statementCtx = nil, nil
	tx.fenceMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	if tx.cancel != nil {
		tx.cancel()
	}
}
