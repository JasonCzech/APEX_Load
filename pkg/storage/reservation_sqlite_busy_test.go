package storage

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Two controllers (replicas) on one SQLite file. A reservation write whose
// transaction read before it wrote would fail with SQLITE_BUSY at once when
// the other replica committed in between (busy_timeout does not apply to
// that upgrade); its first statement is a write, so it waits out
// busy_timeout instead, as the single-statement control does.
func TestReservationWritesWaitForAnotherReplicasSQLiteWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apexload.db")
	a, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	b, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	now := time.Now().UTC()
	if err := a.SaveProject(&Project{ID: "p", Name: "p", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_ = b.SaveSetting("review-b12b", fmt.Sprint(i))
		}
	}()
	var busy, other int64
	var firstBusy atomic.Value
	for i := 0; i < 400; i++ {
		start := now.Add(time.Duration(i+1) * time.Hour)
		err := a.SaveCapacityReservation(&CapacityReservation{ID: fmt.Sprintf("slot-%d", i), ProjectID: "p", StartAt: start, EndAt: start.Add(time.Hour)})
		if err != nil {
			if strings.Contains(err.Error(), "locked") || strings.Contains(err.Error(), "BUSY") || strings.Contains(err.Error(), "busy") {
				busy++
				if firstBusy.Load() == nil {
					firstBusy.Store(err.Error())
				}
			} else {
				other++
				t.Logf("other error: %v", err)
			}
		}
	}
	// Detail edits (both paths) on the same contended file.
	var editBusy int64
	for i := 0; i < 200; i++ {
		id := fmt.Sprintf("edit-%d", i)
		start := now.Add(time.Duration(i+5000) * time.Hour)
		if _, err := a.db.Exec(`INSERT INTO capacity_reservations (id, project_id, start_at, end_at, approval_state, created_at, updated_at) VALUES (?, 'p', ?, ?, 'approved', ?, ?)`, id, start, start.Add(time.Hour), now, now); err != nil {
			continue
		}
		current, err := a.GetCapacityReservation(id)
		if err != nil {
			continue
		}
		current.EndAt = current.EndAt.Add(time.Minute)
		if err := a.UpdateCapacityReservationDetails(current, i%2 == 0); err != nil && strings.Contains(err.Error(), "SQLITE_BUSY") {
			editBusy++
		}
	}
	t.Logf("detail edits failing with SQLITE_BUSY: %d of 200", editBusy)
	// Control: the same row written as main wrote it (one statement).
	var controlBusy int64
	for i := 0; i < 400; i++ {
		start := now.Add(time.Duration(i+1000) * time.Hour)
		if _, err := a.db.Exec(`INSERT INTO capacity_reservations (id, project_id, start_at, end_at, approval_state, created_at, updated_at) VALUES (?, 'p', ?, ?, 'pending', ?, ?)`,
			fmt.Sprintf("control-%d", i), start, start.Add(time.Hour), now, now); err != nil {
			controlBusy++
			t.Logf("control error: %v", err)
		}
	}
	close(stop)
	wg.Wait()
	t.Logf("control (single statement, as on main): %d of 400 failed", controlBusy)
	if busy > 0 {
		t.Fatalf("%d of 400 reservation creates failed with SQLITE_BUSY while the other replica wrote (first: %v); %d other errors", busy, firstBusy.Load(), other)
	}
	if editBusy > 0 {
		t.Fatalf("%d of 200 reservation edits failed with SQLITE_BUSY while the other replica wrote", editBusy)
	}
}
