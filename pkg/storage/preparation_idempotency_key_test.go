package storage

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// PreparationIdempotencyKeyUsed tells a create that is a replay (answered by
// CreatePreparation from the existing row) from a new one, per test.
func TestPreparationIdempotencyKeyUsedRecognizesReplaysPerTest(t *testing.T) {
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, id := range []string{"prep-key-a", "prep-key-b"} {
		if err := s.SaveTest(&TestRecord{ID: id, Name: id, ProjectID: DefaultProjectID, Status: "QUEUED"}); err != nil {
			t.Fatal(err)
		}
	}
	if used, err := s.PreparationIdempotencyKeyUsed("prep-key-a", "key-1"); err != nil || used {
		t.Fatalf("before any create = (%v, %v), want unused", used, err)
	}
	now := time.Now().UTC()
	if _, err := s.CreatePreparation(Preparation{ID: "prep-1", ProjectID: DefaultProjectID, TestID: "prep-key-a", ExecutionRevision: strings.Repeat("c", 64), IdempotencyKey: "key-1", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		testID, key string
		want        bool
	}{
		{"prep-key-a", "key-1", true},
		{"prep-key-a", "key-2", false},
		{"prep-key-b", "key-1", false},
		{"prep-key-a", "", false},
	} {
		if used, err := s.PreparationIdempotencyKeyUsed(tc.testID, tc.key); err != nil || used != tc.want {
			t.Errorf("PreparationIdempotencyKeyUsed(%q, %q) = (%v, %v), want %v", tc.testID, tc.key, used, err, tc.want)
		}
	}
}
