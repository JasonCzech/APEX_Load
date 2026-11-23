package storage

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestArchiveRestorationScheduleBoundary(t *testing.T) {
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "activity.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	checkArchiveRestorationScheduleBoundary(t, s)
}

func checkArchiveRestorationScheduleBoundary(t *testing.T, s *SQLiteStore) {
	t.Helper()
	for _, kind := range []string{"script", "scenario"} {
		id := "restoration-boundary-" + kind
		if kind == "script" {
			if err := s.SaveScript(&dsl.Script{ID: id, Name: "Source", Protocol: "http", Version: "1", Actions: []dsl.Action{}}); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := s.SaveScenario(&Scenario{ID: id, Name: "Scenario", Duration: "1m"}, nil); err != nil {
				t.Fatal(err)
			}
		}
		readVersion := func() time.Time {
			t.Helper()
			if kind == "script" {
				source, err := s.GetScript(id)
				if err != nil {
					t.Fatal(err)
				}
				return source.UpdatedAt
			}
			source, _, err := s.GetScenario(id)
			if err != nil {
				t.Fatal(err)
			}
			return source.UpdatedAt
		}
		plannedAt := time.Now().UTC()
		for _, archived := range []bool{true, false} {
			if _, err := s.SetObjectArchived(kind, id, readVersion(), archived); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct {
			planned time.Time
			blocked bool
		}{{plannedAt, true}, {readVersion().Add(time.Second), false}} {
			blocked, err := s.ObjectRestoredAfter(kind, id, tc.planned.In(time.FixedZone("west", -4*60*60)))
			if err != nil || blocked != tc.blocked {
				t.Fatalf("%s planned %s boundary = %v %v", kind, tc.planned, blocked, err)
			}
		}
		if _, err := s.SetObjectArchived(kind, id, readVersion(), true); err != nil {
			t.Fatal(err)
		}
		if blocked, err := s.ObjectRestoredAfter(kind, id, plannedAt); err != nil || !blocked {
			t.Fatalf("%s rearchive lost restoration boundary: %v %v", kind, blocked, err)
		}
		if kind == "script" {
			if err := s.DeleteScript(id); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveScript(&dsl.Script{ID: id, Name: "New source", Protocol: "http", Version: "1", Actions: []dsl.Action{}}); err != nil {
				t.Fatal(err)
			}
			if blocked, err := s.ObjectRestoredAfter(kind, id, plannedAt); err != nil || blocked {
				t.Fatalf("old incarnation affected new source: %v %v", blocked, err)
			}
		}
	}
}
