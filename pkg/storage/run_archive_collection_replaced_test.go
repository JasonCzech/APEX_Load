package storage

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRunArchiveCollectionReplacedSources(t *testing.T) {
	checkRunArchiveCollectionReplacedSources(t, newHAFencingStore(t))
}

// checkRunArchiveCollectionReplacedSources: an intent written before
// migration 102 (NULL column) has no replaced source; a recorded set is
// sorted, deduplicated, limited to the intent's sources, fenced by the intent
// token and the execution lease, kept when sources are merged later, and
// frozen once the collection is closed.
func checkRunArchiveCollectionReplacedSources(t *testing.T, s *SQLiteStore) {
	t.Helper()
	const lease, owner = "archive-collection-replaced", "replaced-owner"
	if held, err := s.TryAcquireSchedulerLease(lease, owner, time.Now(), time.Minute); err != nil || !held {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	row := &TestRecord{ID: "collection-replaced-run", ProjectID: DefaultProjectID, Name: "replaced", Status: "RUNNING", StartTime: started, StartedAt: &started, Groups: []any{}}
	if err := s.SaveTest(row); err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{"a:9091": strings.Repeat("a", 64), "b:9091": strings.Repeat("b", 64), "c:9091": strings.Repeat("c", 64)}
	intent, ok, err := s.PrepareRunArchiveCollection(row.ID, row.ProjectID, row.StartTime, sources, lease, owner)
	if err != nil || !ok {
		t.Fatalf("prepare = %v, %v", ok, err)
	}
	get := func() *RunArchiveCollectionIntent {
		t.Helper()
		job, err := s.GetRunArchiveCollection(row.ID)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	if job := get(); job.ReplacedSources != nil {
		t.Fatalf("an intent with no recorded set (NULL) lists replaced sources %v", job.ReplacedSources)
	}
	record := func(token string, replaced []string, who string) (bool, error) {
		return s.RecordRunArchiveCollectionReplacedSources(row.ID, token, replaced, lease, who)
	}
	if saved, err := record(intent.IntentToken, []string{"c:9091", "b:9091", "c:9091"}, "stale"); err != nil || saved {
		t.Fatalf("record without the lease = %v, %v", saved, err)
	}
	if saved, err := record("00000000-0000-0000-0000-000000000000", []string{"b:9091"}, owner); err != nil || saved {
		t.Fatalf("record with a stale token = %v, %v", saved, err)
	}
	if saved, err := record(intent.IntentToken, []string{"z:9091"}, owner); err == nil || saved {
		t.Fatalf("record of a target that is no expected source = %v, %v", saved, err)
	}
	if saved, err := record(intent.IntentToken, []string{"c:9091", "b:9091", "c:9091"}, owner); err != nil || !saved {
		t.Fatalf("record = %v, %v", saved, err)
	}
	if got := get().ReplacedSources; !slices.Equal(got, []string{"b:9091", "c:9091"}) {
		t.Fatalf("replaced sources = %v, want sorted and unique", got)
	}
	// Merging a source later (an evacuation's replacement) keeps the set.
	sources["d:9091"] = strings.Repeat("d", 64)
	if _, ok, err := s.PrepareRunArchiveCollection(row.ID, row.ProjectID, row.StartTime, sources, lease, owner); err != nil || !ok {
		t.Fatalf("merge = %v, %v", ok, err)
	}
	if got := get().ReplacedSources; !slices.Equal(got, []string{"b:9091", "c:9091"}) {
		t.Fatalf("merge dropped replaced sources: %v", got)
	}
	// The set is replaced as a whole; an empty set is recorded as empty.
	if saved, err := record(intent.IntentToken, nil, owner); err != nil || !saved {
		t.Fatalf("record empty = %v, %v", saved, err)
	}
	if got := get().ReplacedSources; got == nil || len(got) != 0 {
		t.Fatalf("empty set = %#v, want recorded and empty", got)
	}
	if saved, err := record(intent.IntentToken, []string{"b:9091"}, owner); err != nil || !saved {
		t.Fatalf("record = %v, %v", saved, err)
	}
	// A closed collection is frozen.
	if _, err := s.db.Exec(`UPDATE run_archive_collection_intents SET exhausted = 1 WHERE test_id = ?`, row.ID); err != nil {
		t.Fatal(err)
	}
	if saved, err := record(intent.IntentToken, []string{"c:9091"}, owner); err != nil || saved {
		t.Fatalf("record on an exhausted collection = %v, %v", saved, err)
	}
	if got := get().ReplacedSources; !slices.Equal(got, []string{"b:9091"}) {
		t.Fatalf("exhausted collection changed: %v", got)
	}
	// A stored set naming a target outside the sources is refused on read.
	if _, err := s.db.Exec(`UPDATE run_archive_collection_intents SET replaced_sources_json = ? WHERE test_id = ?`, `["z:9091"]`, row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRunArchiveCollection(row.ID); err == nil {
		t.Fatal("a replaced source outside the intent's sources was accepted")
	}
}
