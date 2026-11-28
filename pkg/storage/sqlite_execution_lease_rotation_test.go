package storage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestExecutionLeaseTermRotation(t *testing.T) {
	checkExecutionLeaseTermRotation(t, newHAFencingStore(t))
}

// checkExecutionLeaseTermRotation is shared with the PostgreSQL integration
// test. A rotation must never succeed for anyone but the exact unexpired term,
// and must never leave the row acquirable by another owner.
func checkExecutionLeaseTermRotation(t *testing.T, s *SQLiteStore) {
	t.Helper()
	acquire := func(name, owner string, ttl time.Duration) *SchedulerLease {
		t.Helper()
		ok, lease, err := s.TryAcquireSchedulerLeaseTerm(name, owner, time.Now(), ttl)
		if err != nil || !ok {
			t.Fatalf("acquire %s/%s: %v %v", name, owner, ok, err)
		}
		return lease
	}

	t.Run("exact term", func(t *testing.T) {
		const name = "rotation-exact"
		term := acquire(name, "owner/1", time.Minute)
		for _, stale := range []struct {
			owner      string
			generation uint64
		}{{"other", term.Generation}, {"owner/1", term.Generation + 1}, {"owner/1", term.Generation - 1}} {
			if stale.generation == 0 {
				continue
			}
			ok, lease, err := s.RotateSchedulerLeaseTerm(context.Background(), name, stale.owner, stale.generation, "owner/2", time.Minute, nil)
			if err != nil || ok || lease != nil {
				t.Fatalf("stale rotation %+v: %v %#v %v", stale, ok, lease, err)
			}
		}
		ok, rotated, err := s.RotateSchedulerLeaseTerm(context.Background(), " "+name+" ", " owner/1 ", term.Generation, " owner/2 ", time.Minute, nil)
		if err != nil || !ok || rotated == nil {
			t.Fatalf("rotation: %v %#v %v", ok, rotated, err)
		}
		if rotated.OwnerID != "owner/2" || rotated.Generation != term.Generation+1 || !rotated.ExpiresAt.After(rotated.UpdatedAt) {
			t.Fatalf("rotated term: %#v", rotated)
		}
		stored, err := s.GetSchedulerLease(name)
		if err != nil || stored.OwnerID != "owner/2" || stored.Generation != term.Generation+1 || !stored.ExpiresAt.After(stored.UpdatedAt) {
			t.Fatalf("stored term: %#v %v", stored, err)
		}
		// The old term is gone: it can neither rotate again nor pass a fence.
		if ok, _, err := s.RotateSchedulerLeaseTerm(context.Background(), name, "owner/1", term.Generation, "owner/3", time.Minute, nil); ok || err != nil {
			t.Fatalf("old term rotated twice: %v %v", ok, err)
		}
		if held, err := s.CreateTestIfAbsentIfLeaseTermHeld(&TestRecord{ID: "rotation-old-term-start", Name: "x", Status: "INITIALIZING", StartTime: time.Now(), Groups: []any{}}, name, "owner/1", term.Generation); held || err != nil {
			t.Fatalf("old term still fences writes: %v %v", held, err)
		}
		// Another replica cannot take the rotated, unexpired lease.
		if ok, _, err := s.TryAcquireSchedulerLeaseTerm(name, "replica-b", time.Now(), time.Minute); ok || err != nil {
			t.Fatalf("other replica acquired the rotated lease: %v %v", ok, err)
		}
		// The new owner renews it as its own.
		if ok, renewed, err := s.TryAcquireSchedulerLeaseTerm(name, "owner/2", time.Now(), time.Minute); !ok || err != nil || renewed.Generation != term.Generation+1 {
			t.Fatalf("new owner renewal: %v %#v %v", ok, renewed, err)
		}
	})

	t.Run("expired term", func(t *testing.T) {
		const name = "rotation-expired"
		term := acquire(name, "owner/1", time.Minute)
		if err := s.ReleaseSchedulerLease(name, "owner/1"); err != nil {
			t.Fatal(err)
		}
		if ok, _, err := s.RotateSchedulerLeaseTerm(context.Background(), name, "owner/1", term.Generation, "owner/2", time.Minute, nil); ok || err != nil {
			t.Fatalf("expired term rotated: %v %v", ok, err)
		}
		stored, err := s.GetSchedulerLease(name)
		if err != nil || stored.OwnerID != "owner/1" || stored.Generation != term.Generation {
			t.Fatalf("expired term changed: %#v %v", stored, err)
		}
		// Expiry by the lease's own TTL, not only by release.
		short := acquire("rotation-ttl", "owner/1", 20*time.Millisecond)
		time.Sleep(60 * time.Millisecond)
		if ok, _, err := s.RotateSchedulerLeaseTerm(context.Background(), "rotation-ttl", "owner/1", short.Generation, "owner/2", time.Minute, nil); ok || err != nil {
			t.Fatalf("TTL-expired term rotated: %v %v", ok, err)
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		const name = "rotation-cancelled"
		term := acquire(name, "owner/1", time.Minute)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if ok, _, err := s.RotateSchedulerLeaseTerm(ctx, name, "owner/1", term.Generation, "owner/2", time.Minute, nil); ok || !errors.Is(err, ErrLeaseRotationNotCommitted) {
			t.Fatalf("cancelled rotation: %v %v", ok, err)
		}
		stored, err := s.GetSchedulerLease(name)
		if err != nil || stored.OwnerID != "owner/1" || stored.Generation != term.Generation {
			t.Fatalf("cancelled rotation changed the term: %#v %v", stored, err)
		}
	})

	t.Run("invalid input", func(t *testing.T) {
		const name = "rotation-invalid"
		term := acquire(name, "owner/1", time.Minute)
		for _, tc := range []struct {
			owner, newOwner string
			generation      uint64
			ttl             time.Duration
		}{
			{"owner/1", "", term.Generation, time.Minute},
			{"owner/1", "owner/1", term.Generation, time.Minute},
			{"owner/1", "owner/2", term.Generation, 0},
			{"owner/1", "owner/2", 0, time.Minute},
			{"", "owner/2", term.Generation, time.Minute},
		} {
			if ok, _, err := s.RotateSchedulerLeaseTerm(context.Background(), name, tc.owner, tc.generation, tc.newOwner, tc.ttl, nil); ok || err == nil {
				t.Fatalf("invalid rotation %+v: %v %v", tc, ok, err)
			}
		}
	})

	t.Run("active tests", func(t *testing.T) {
		for i, status := range []string{"RUNNING", "INITIALIZING", "SHAKEOUT", "PAUSED", "STOPPING", "STARTING", "unknown", "", "DRAFT", "PENDING", "QUEUED", "SHAKEOUT_REVIEW", "COMPLETE", "FAILED", "ABORTED", "SCHEDULED", "RESERVED"} {
			t.Run(fmt.Sprintf("%d-%s", i, status), func(t *testing.T) {
				name := fmt.Sprintf("rotation-active-%d", i)
				term := acquire(name, "owner/1", time.Minute)
				id := fmt.Sprintf("rotation-active-test-%d", i)
				if err := s.SaveTest(&TestRecord{ID: id, Name: id, Status: status, StartTime: time.Now(), Groups: []any{}}); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = s.DeleteTest(id) }()
				idle := i >= 8
				ok, _, err := s.RotateSchedulerLeaseTerm(context.Background(), name, "owner/1", term.Generation, "owner/2", time.Minute, []string{"some-other-run"})
				if err != nil || ok != idle {
					t.Fatalf("unpermitted %q: %v %v, want %v", status, ok, err, idle)
				}
				if idle {
					return
				}
				// Listing the run (the caller hands it to the new term) permits it.
				ok, rotated, err := s.RotateSchedulerLeaseTerm(context.Background(), name, "owner/1", term.Generation, "owner/2", time.Minute, []string{"", id, id})
				if err != nil || !ok || rotated.Generation != term.Generation+1 {
					t.Fatalf("permitted %q: %v %#v %v", status, ok, rotated, err)
				}
			})
		}
	})

	t.Run("archive work does not block", func(t *testing.T) {
		const name = "rotation-archive"
		term := acquire(name, "owner/1", time.Minute)
		now := time.Now().UTC()
		start := now.Add(-time.Minute)
		row := &TestRecord{ID: "rotation-archive-run", Name: "rotation-archive-run", ProjectID: DefaultProjectID, Status: "RUNNING", StartTime: start}
		if err := s.SaveTest(row); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.DeleteTest(row.ID) }()
		if _, prepared, err := s.PrepareRunArchiveCollection(row.ID, row.ProjectID, start, map[string]string{"source": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, name, "owner/1"); err != nil || !prepared {
			t.Fatal(prepared, err)
		}
		if err := s.UpdateTestStatus(row.ID, "FAILED", &now, "generator lost"); err != nil {
			t.Fatal(err)
		}
		job := &ArchiveFinalizationJob{TestID: row.ID, ProjectID: row.ProjectID, ArchiveRecord: RunArchiveRecord{TestID: row.ID, CreatedAt: start, CompletedAt: now, ArchivePath: "/archive/" + row.ID, ManifestPath: "/archive/" + row.ID + "/manifest.json"}}
		if err := s.SaveArchiveFinalizationJob(job); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.DeleteArchiveFinalizationJob(row.ID) }()
		// The idle release refuses: the archive staging must not change hands.
		if released, err := s.ReleaseSchedulerLeaseTermIfTestsIdle(name, "owner/1", term.Generation); released || err != nil {
			t.Fatalf("idle release with archive work: %v %v", released, err)
		}
		// The same controller keeps it, so the rotation goes ahead.
		if ok, rotated, err := s.RotateSchedulerLeaseTerm(context.Background(), name, "owner/1", term.Generation, "owner/2", time.Minute, nil); !ok || err != nil || rotated.Generation != term.Generation+1 {
			t.Fatalf("rotation with archive work: %v %#v %v", ok, rotated, err)
		}
	})

	t.Run("races a fenced start", func(t *testing.T) {
		// There must never be both a rotated term and an executable test
		// committed under the old one.
		for i := 0; i < 12; i++ {
			name := fmt.Sprintf("rotation-race-%d", i)
			term := acquire(name, "owner/1", time.Minute)
			id := fmt.Sprintf("rotation-racing-start-%d", i)
			gate := make(chan struct{})
			var wg sync.WaitGroup
			var started, rotated bool
			var startErr, rotateErr error
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-gate
				started, startErr = s.CreateTestIfAbsentIfLeaseTermHeld(&TestRecord{ID: id, Name: id, Status: "INITIALIZING", StartTime: time.Now(), Groups: []any{}}, name, "owner/1", term.Generation)
			}()
			go func() {
				defer wg.Done()
				<-gate
				rotated, _, rotateErr = s.RotateSchedulerLeaseTerm(context.Background(), name, "owner/1", term.Generation, "owner/2", time.Minute, nil)
			}()
			close(gate)
			wg.Wait()
			if startErr != nil || rotateErr != nil || started == rotated {
				t.Fatalf("start=%v/%v rotate=%v/%v", started, startErr, rotated, rotateErr)
			}
			_ = s.DeleteTest(id)
		}
	})

	t.Run("concurrent rotations", func(t *testing.T) {
		const name = "rotation-concurrent"
		term := acquire(name, "owner/1", time.Minute)
		var wg sync.WaitGroup
		results := make([]bool, 8)
		errs := make([]error, 8)
		for i := range results {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[i], _, errs[i] = s.RotateSchedulerLeaseTerm(context.Background(), name, "owner/1", term.Generation, fmt.Sprintf("owner/next-%d", i), time.Minute, nil)
			}()
		}
		wg.Wait()
		won := 0
		for i := range results {
			if results[i] {
				won++
			}
			if errs[i] != nil {
				t.Fatalf("rotation %d: %v", i, errs[i])
			}
		}
		stored, err := s.GetSchedulerLease(name)
		if err != nil || won != 1 || stored.Generation != term.Generation+1 {
			t.Fatalf("won=%d stored=%#v %v", won, stored, err)
		}
	})
}
