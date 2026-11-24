package storage

import (
	"errors"
	"sync"
	"testing"
)

func TestCreateReusableBlockAndCollectorRefuseTakenIDs(t *testing.T) {
	exerciseCreateOnlyBlockAndCollector(t, openTimeslotStore(t))
}

// exerciseCreateOnlyBlockAndCollector covers WP4.10: CreateReusableBlock and
// CreateMonitoringCollector refuse a taken id (same project or another) with
// their typed error and leave the stored row as it was, and concurrent
// creates of one id create it once. The Postgres test runs it as written.
func exerciseCreateOnlyBlockAndCollector(t *testing.T, store *SQLiteStore) {
	t.Helper()
	requireProjectFixtures(t, store, "create-only-a", "create-only-b")

	block := &ReusableBlock{ID: "block-create-only", ProjectID: "create-only-a", Name: "First", Kind: "init", Component: `{"v":1}`}
	if err := store.CreateReusableBlock(block); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{"create-only-a", "create-only-b"} {
		err := store.CreateReusableBlock(&ReusableBlock{ID: block.ID, ProjectID: project, Name: "Second", Kind: "teardown", Component: `{"v":2}`})
		if !errors.Is(err, ErrReusableBlockExists) {
			t.Fatalf("CreateReusableBlock(taken id, %s) = %v, want ErrReusableBlockExists", project, err)
		}
	}
	if stored, err := store.GetReusableBlock(block.ID); err != nil || stored.ProjectID != "create-only-a" || stored.Name != "First" || stored.Kind != "init" || stored.Component != `{"v":1}` {
		t.Fatalf("block after refused creates = %#v, %v", stored, err)
	}

	collector := &MonitoringCollector{ID: "collector-create-only", ProjectID: "create-only-a", Name: "First", TokenHash: "hash-1", AllowedMetricPacks: []string{"go-runtime"}}
	if err := store.CreateMonitoringCollector(collector); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{"create-only-a", "create-only-b"} {
		err := store.CreateMonitoringCollector(&MonitoringCollector{ID: collector.ID, ProjectID: project, Name: "Second", TokenHash: "hash-2", Health: "healthy"})
		if !errors.Is(err, ErrMonitoringCollectorExists) {
			t.Fatalf("CreateMonitoringCollector(taken id, %s) = %v, want ErrMonitoringCollectorExists", project, err)
		}
	}
	if stored, err := store.GetMonitoringCollector(collector.ID); err != nil || stored.ProjectID != "create-only-a" || stored.Name != "First" || stored.TokenHash != "hash-1" || stored.Health != "unreachable" || len(stored.AllowedMetricPacks) != 1 {
		t.Fatalf("collector after refused creates = %#v, %v", stored, err)
	}

	const racers = 6
	var wg sync.WaitGroup
	blockErrs := make([]error, racers)
	collectorErrs := make([]error, racers)
	for index := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			blockErrs[index] = store.CreateReusableBlock(&ReusableBlock{ID: "block-race", ProjectID: "create-only-b", Name: "Racer", Component: "{}"})
			collectorErrs[index] = store.CreateMonitoringCollector(&MonitoringCollector{ID: "collector-race", ProjectID: "create-only-b", Name: "Racer", TokenHash: "h"})
		}()
	}
	wg.Wait()
	for name, results := range map[string][]error{"block": blockErrs, "collector": collectorErrs} {
		created := 0
		for _, err := range results {
			switch {
			case err == nil:
				created++
			case errors.Is(err, ErrReusableBlockExists), errors.Is(err, ErrMonitoringCollectorExists):
			default:
				t.Fatalf("concurrent %s create: %v", name, err)
			}
		}
		if created != 1 {
			t.Fatalf("concurrent %s creates of one id succeeded %d times, want 1", name, created)
		}
	}
}
