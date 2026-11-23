//go:build postgres_integration

package storage

import (
	"testing"
	"time"
)

// A session of another test's store waiting on a lock is not one of this
// store's lock waiters: waitForLockWaiters counts only the store's own
// sessions (its application_name).
func TestRaceStoreLockWaitersCountOnlyTheStoresOwnSessions(t *testing.T) {
	store := openRaceStore(t, "waiters_self")
	other := openRaceStore(t, "waiters_other")
	holder, err := other.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	if _, err := holder.Exec(`LOCK TABLE users IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = other.db.Exec(`SELECT COUNT(*) FROM users`) // waits on holder
	}()
	waitForLockWaiters(t, other, 1)
	time.Sleep(200 * time.Millisecond)
	if n := raceStoreLockWaiters(t, store); n != 0 {
		t.Errorf("this store counts %d lock waiters although none of its sessions waits (another store's does)", n)
	}
	_ = holder.Rollback()
	<-done
}
