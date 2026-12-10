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

func TestDeleteRunArchiveCollectionSource(t *testing.T) {
	checkDeleteRunArchiveCollectionSource(t, newHAFencingStore(t))
}

func TestRetractRunArchiveCollectionSources(t *testing.T) {
	checkRetractRunArchiveCollectionSources(t, newHAFencingStore(t))
}

func TestRetractRunArchiveCollectionSourcesRestoresReplaced(t *testing.T) {
	checkRetractRestoresReplacedSources(t, newHAFencingStore(t))
}

// checkRetractRestoresReplacedSources: one retraction write takes a fresh
// candidate out of the sources and puts a reused one back in the replaced
// set, merging with the replaced set it finds under the row lock, never with
// the one the caller read; a target both retracted and restored is refused,
// and a restore of a source already replaced, or of no source, changes
// nothing.
func checkRetractRestoresReplacedSources(t *testing.T, s *SQLiteStore) {
	t.Helper()
	const lease, owner = "collection-retract-restore", "restore-owner"
	if held, err := s.TryAcquireSchedulerLease(lease, owner, time.Now(), time.Minute); err != nil || !held {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	row := &TestRecord{ID: "collection-retract-restore-run", ProjectID: DefaultProjectID, Name: "restore", Status: "RUNNING", StartTime: started, StartedAt: &started, Groups: []any{}}
	if err := s.SaveTest(row); err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{"a": strings.Repeat("a", 64), "b": strings.Repeat("b", 64), "fresh": strings.Repeat("c", 64), "reused": strings.Repeat("d", 64)}
	intent, ok, err := s.PrepareRunArchiveCollection(row.ID, row.ProjectID, row.StartTime, sources, lease, owner)
	if err != nil || !ok {
		t.Fatalf("prepare = %v, %v", ok, err)
	}
	// Recorded after the caller read the intent: the restore keeps it.
	if saved, err := s.RecordRunArchiveCollectionReplacedSources(row.ID, intent.IntentToken, []string{"b"}, lease, owner); err != nil || !saved {
		t.Fatalf("record replaced = %v, %v", saved, err)
	}
	if saved, err := s.RetractRunArchiveCollectionSources(row.ID, intent.IntentToken, []string{"fresh"}, []string{"fresh"}, lease, owner); err == nil || saved {
		t.Fatalf("retract and restore of one target = %v, %v; want refused", saved, err)
	}
	if saved, err := s.RetractRunArchiveCollectionSources(row.ID, intent.IntentToken, []string{"fresh"}, []string{"reused", "b", "not-a-source"}, lease, owner); err != nil || !saved {
		t.Fatalf("retract with restore = %v, %v", saved, err)
	}
	got, err := s.GetRunArchiveCollection(row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := got.Sources["fresh"]; kept || len(got.Sources) != 3 || !slices.Equal(got.ReplacedSources, []string{"b", "reused"}) {
		t.Fatalf("after retract with restore: sources %v, replaced %v", got.Sources, got.ReplacedSources)
	}
	// A restore alone is accepted, and repeating it changes nothing.
	if saved, err := s.RetractRunArchiveCollectionSources(row.ID, intent.IntentToken, nil, []string{"reused"}, lease, owner); err != nil || !saved {
		t.Fatalf("repeat restore = %v, %v", saved, err)
	}
	if got := mustRunArchiveCollection(t, s, row.ID); !slices.Equal(got.ReplacedSources, []string{"b", "reused"}) {
		t.Fatalf("replaced after a repeat restore = %v", got.ReplacedSources)
	}
	// The lease still fences it.
	if saved, err := s.RetractRunArchiveCollectionSources(row.ID, intent.IntentToken, nil, []string{"a"}, lease, "stale"); err != nil || saved {
		t.Fatalf("restore without the lease = %v, %v", saved, err)
	}
}

func mustRunArchiveCollection(t *testing.T, s *SQLiteStore, id string) *RunArchiveCollectionIntent {
	t.Helper()
	job, err := s.GetRunArchiveCollection(id)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

// checkRetractRunArchiveCollectionSources: a rolled-back evacuation candidate
// leaves the intent's sources, fenced by the lease, the intent token and an
// open collection; a target that is no source is skipped; a replaced or
// cached source, or the last source, is never retracted; the source can be
// merged again later, and the replaced set stays valid.
func checkRetractRunArchiveCollectionSources(t *testing.T, s *SQLiteStore) {
	t.Helper()
	const lease, owner = "collection-retract", "retract-owner"
	if held, err := s.TryAcquireSchedulerLease(lease, owner, time.Now(), time.Minute); err != nil || !held {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	row := &TestRecord{ID: "collection-retract-run", ProjectID: DefaultProjectID, Name: "retract", Status: "RUNNING", StartTime: started, StartedAt: &started, Groups: []any{}}
	if err := s.SaveTest(row); err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{"a": strings.Repeat("a", 64), "b": strings.Repeat("b", 64), "c": strings.Repeat("c", 64), "candidate": strings.Repeat("d", 64)}
	intent, ok, err := s.PrepareRunArchiveCollection(row.ID, row.ProjectID, row.StartTime, sources, lease, owner)
	if err != nil || !ok {
		t.Fatalf("prepare = %v, %v", ok, err)
	}
	if saved, err := s.RecordRunArchiveCollectionReplacedSources(row.ID, intent.IntentToken, []string{"b"}, lease, owner); err != nil || !saved {
		t.Fatalf("record replaced = %v, %v", saved, err)
	}
	get := func() *RunArchiveCollectionIntent {
		t.Helper()
		job, err := s.GetRunArchiveCollection(row.ID)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	retract := func(token, who string, targets ...string) (bool, error) {
		return s.RetractRunArchiveCollectionSources(row.ID, token, targets, nil, lease, who)
	}
	if saved, err := retract(intent.IntentToken, "stale", "candidate"); err != nil || saved {
		t.Fatalf("retract without the lease = %v, %v", saved, err)
	}
	if saved, err := retract("00000000-0000-0000-0000-000000000000", owner, "candidate"); err != nil || saved {
		t.Fatalf("retract with a stale token = %v, %v", saved, err)
	}
	if saved, err := retract(intent.IntentToken, owner, "b"); err == nil || saved {
		t.Fatalf("retract of a replaced source = %v, %v; want refused", saved, err)
	}
	if _, err := s.RetractRunArchiveCollectionSources(row.ID, intent.IntentToken, nil, nil, lease, owner); err == nil {
		t.Fatal("an empty retraction was accepted")
	}
	if got := get(); len(got.Sources) != 4 {
		t.Fatalf("refused retractions changed the sources: %v", got.Sources)
	}
	if saved, err := retract(intent.IntentToken, owner, "candidate", "not-a-source"); err != nil || !saved {
		t.Fatalf("retract = %v, %v", saved, err)
	}
	got := get()
	if _, kept := got.Sources["candidate"]; kept || len(got.Sources) != 3 || !slices.Equal(got.ReplacedSources, []string{"b"}) {
		t.Fatalf("after retract: sources %v, replaced %v", got.Sources, got.ReplacedSources)
	}
	// Retracting it again, or a target that is no source, changes nothing.
	if saved, err := retract(intent.IntentToken, owner, "candidate"); err != nil || !saved {
		t.Fatalf("repeat retract = %v, %v", saved, err)
	}
	// A later evacuation may stage the same generator again.
	if _, ok, err := s.PrepareRunArchiveCollection(row.ID, row.ProjectID, row.StartTime, map[string]string{"candidate": strings.Repeat("e", 64)}, lease, owner); err != nil || !ok {
		t.Fatalf("merge after retract = %v, %v", ok, err)
	}
	if got := get(); got.Sources["candidate"] != strings.Repeat("e", 64) {
		t.Fatalf("re-added source identity = %q", got.Sources["candidate"])
	}
	// A source with a cached archive produced evidence: it is never retracted.
	if _, ok, err := s.ConfigureRunArchiveCollectionCache(row.ID, intent.IntentToken, 1000, lease, owner); err != nil || !ok {
		t.Fatalf("configure = %v, %v", ok, err)
	}
	if ok, err := s.SaveRunArchiveCollectionSource(row.ID, intent.IntentToken, "c", RunArchiveCollectionSource{ReceiptSHA256: strings.Repeat("1", 64), Bytes: 10}, lease, owner); err != nil || !ok {
		t.Fatalf("cache c = %v, %v", ok, err)
	}
	if saved, err := retract(intent.IntentToken, owner, "c"); err == nil || saved {
		t.Fatalf("retract of a cached source = %v, %v; want refused", saved, err)
	}
	// The last source is never retracted.
	if _, err := s.db.Exec(`UPDATE run_archive_collection_intents SET sources_json = ?, replaced_sources_json = NULL, cached_sources_json = '{}' WHERE test_id = ?`, `{"a":"`+strings.Repeat("a", 64)+`"}`, row.ID); err != nil {
		t.Fatal(err)
	}
	if saved, err := retract(intent.IntentToken, owner, "a"); err == nil || saved {
		t.Fatalf("retract of the last source = %v, %v; want refused", saved, err)
	}
	// A closed collection is frozen.
	if _, err := s.db.Exec(`UPDATE run_archive_collection_intents SET sources_json = ?, exhausted = 1 WHERE test_id = ?`, `{"a":"`+strings.Repeat("a", 64)+`","x":"`+strings.Repeat("f", 64)+`"}`, row.ID); err != nil {
		t.Fatal(err)
	}
	if saved, err := retract(intent.IntentToken, owner, "x"); err != nil || saved {
		t.Fatalf("retract on an exhausted collection = %v, %v", saved, err)
	}
}

// checkDeleteRunArchiveCollectionSource: only a replaced source's cache anchor
// can be removed, only with the lease and the intent token, and only while it
// is the anchor the caller saw; every other anchor stays.
func checkDeleteRunArchiveCollectionSource(t *testing.T, s *SQLiteStore) {
	t.Helper()
	const lease, owner = "collection-cache-delete", "delete-owner"
	if ok, err := s.TryAcquireSchedulerLease(lease, owner, time.Now(), time.Minute); err != nil || !ok {
		t.Fatal(err)
	}
	row := &TestRecord{ID: "cache-delete-run", ProjectID: DefaultProjectID, Name: "cache delete", Status: "RUNNING", StartTime: time.Now().UTC()}
	if err := s.SaveTest(row); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	job, ok, err := s.PrepareRunArchiveCollection(row.ID, row.ProjectID, row.StartTime, map[string]string{"a": digest, "b": digest}, lease, owner)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if _, ok, err := s.ConfigureRunArchiveCollectionCache(row.ID, job.IntentToken, 1000, lease, owner); err != nil || !ok {
		t.Fatalf("configure = %v, %v", ok, err)
	}
	sourceA := RunArchiveCollectionSource{ReceiptSHA256: strings.Repeat("1", 64), Bytes: 60}
	sourceB := RunArchiveCollectionSource{ReceiptSHA256: strings.Repeat("2", 64), Bytes: 70}
	for target, source := range map[string]RunArchiveCollectionSource{"a": sourceA, "b": sourceB} {
		if ok, err := s.SaveRunArchiveCollectionSource(row.ID, job.IntentToken, target, source, lease, owner); err != nil || !ok {
			t.Fatalf("save %s = %v, %v", target, ok, err)
		}
	}
	// b is not yet a replaced source: its acknowledged anchor is immutable.
	if ok, err := s.DeleteRunArchiveCollectionSource(row.ID, job.IntentToken, "b", sourceB, lease, owner); err != nil || ok {
		t.Fatalf("delete of a required source's anchor = %v, %v; want refused", ok, err)
	}
	if ok, err := s.RecordRunArchiveCollectionReplacedSources(row.ID, job.IntentToken, []string{"b"}, lease, owner); err != nil || !ok {
		t.Fatalf("record replaced = %v, %v", ok, err)
	}
	for _, tc := range []struct {
		name, token, target, who string
		source                   RunArchiveCollectionSource
	}{
		{"stale owner", job.IntentToken, "b", "stale", sourceB},
		{"stale token", "00000000-0000-0000-0000-000000000000", "b", owner, sourceB},
		{"different anchor", job.IntentToken, "b", owner, sourceA},
		{"not a replaced source", job.IntentToken, "a", owner, sourceA},
	} {
		if ok, err := s.DeleteRunArchiveCollectionSource(row.ID, tc.token, tc.target, tc.source, lease, tc.who); err != nil || ok {
			t.Fatalf("%s: delete = %v, %v; want refused", tc.name, ok, err)
		}
	}
	if ok, err := s.DeleteRunArchiveCollectionSource(row.ID, job.IntentToken, "b", sourceB, lease, owner); err != nil || !ok {
		t.Fatalf("delete = %v, %v", ok, err)
	}
	got, err := s.GetRunArchiveCollection(row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := got.CachedSources["b"]; kept || got.CachedSources["a"] != sourceA {
		t.Fatalf("cached sources after delete = %v, want a only", got.CachedSources)
	}
	if ok, err := s.DeleteRunArchiveCollectionSource(row.ID, job.IntentToken, "b", sourceB, lease, owner); err != nil || ok {
		t.Fatalf("second delete = %v, %v; want nothing to delete", ok, err)
	}
	// The source can be cached again with another receipt after its eviction.
	if ok, err := s.SaveRunArchiveCollectionSource(row.ID, job.IntentToken, "b", sourceA, lease, owner); err != nil || !ok {
		t.Fatalf("save after eviction = %v, %v", ok, err)
	}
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
