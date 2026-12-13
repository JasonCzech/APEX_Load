package storage

import (
	"strings"
	"testing"
	"time"
)

func TestRunArchiveSourceProcesses(t *testing.T) {
	checkRunArchiveSourceProcesses(t, newHAFencingStore(t))
}

// checkRunArchiveSourceProcesses: an intent starts with no source processes;
// records merge per target, must name an expected source with a generator
// identity, survive a read, follow a retraction, and are fenced by the lease.
func checkRunArchiveSourceProcesses(t *testing.T, s *SQLiteStore) {
	t.Helper()
	const lease, owner = "collection-source-processes", "processes-owner"
	if held, err := s.TryAcquireSchedulerLease(lease, owner, time.Now(), time.Minute); err != nil || !held {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	row := &TestRecord{ID: "collection-source-processes-run", ProjectID: DefaultProjectID, Name: "processes", Status: "RUNNING", StartTime: started, StartedAt: &started, Groups: []any{}}
	if err := s.SaveTest(row); err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{"10.0.0.1:9090": strings.Repeat("a", 64), "10.0.0.2:9090": strings.Repeat("b", 64)}
	intent, ok, err := s.PrepareRunArchiveCollection(row.ID, row.ProjectID, row.StartTime, sources, lease, owner)
	if err != nil || !ok {
		t.Fatalf("prepare = %v, %v", ok, err)
	}
	if got := mustRunArchiveCollection(t, s, row.ID); got.SourceProcesses != nil {
		t.Fatalf("a new intent has source processes %v", got.SourceProcesses)
	}
	first := RunArchiveSourceProcess{GeneratorID: "apexload-generator-0", ProcessIncarnation: "inc-0", PodUID: "uid-0", PodName: "apexload-generator-0", Namespace: "apexload", NodeName: "node-a", Zone: "zone-a", Generation: 3}
	if saved, err := s.RecordRunArchiveSourceProcesses(row.ID, intent.IntentToken, map[string]RunArchiveSourceProcess{"10.0.0.1:9090": first}, lease, owner); err != nil || !saved {
		t.Fatalf("record = %v, %v", saved, err)
	}
	second := RunArchiveSourceProcess{GeneratorID: "apexload-generator-1", ProcessIncarnation: "inc-1", Generation: 3}
	if saved, err := s.RecordRunArchiveSourceProcesses(row.ID, intent.IntentToken, map[string]RunArchiveSourceProcess{"10.0.0.2:9090": second}, lease, owner); err != nil || !saved {
		t.Fatalf("merge = %v, %v", saved, err)
	}
	got := mustRunArchiveCollection(t, s, row.ID)
	if len(got.SourceProcesses) != 2 || got.SourceProcesses["10.0.0.1:9090"] != first || got.SourceProcesses["10.0.0.2:9090"] != second {
		t.Fatalf("source processes = %+v", got.SourceProcesses)
	}
	for name, bad := range map[string]map[string]RunArchiveSourceProcess{
		"unknown source": {"10.0.0.9:9090": first},
		"no identity":    {"10.0.0.1:9090": {Generation: 3}},
		"no generation":  {"10.0.0.1:9090": {GeneratorID: "g", ProcessIncarnation: "i"}},
		"control char":   {"10.0.0.1:9090": {GeneratorID: "g\n", ProcessIncarnation: "i", Generation: 1}},
	} {
		if saved, err := s.RecordRunArchiveSourceProcesses(row.ID, intent.IntentToken, bad, lease, owner); err == nil || saved {
			t.Fatalf("%s: record = %v, %v; want refused", name, saved, err)
		}
	}
	if saved, err := s.RecordRunArchiveSourceProcesses(row.ID, intent.IntentToken, map[string]RunArchiveSourceProcess{"10.0.0.1:9090": first}, lease, "stale"); err != nil || saved {
		t.Fatalf("record without the lease = %v, %v", saved, err)
	}
	if saved, err := s.RetractRunArchiveCollectionSources(row.ID, intent.IntentToken, []string{"10.0.0.2:9090"}, nil, lease, owner); err != nil || !saved {
		t.Fatalf("retract = %v, %v", saved, err)
	}
	if got := mustRunArchiveCollection(t, s, row.ID); len(got.SourceProcesses) != 1 || got.SourceProcesses["10.0.0.1:9090"] != first {
		t.Fatalf("after retract: source processes = %+v", got.SourceProcesses)
	}
}
