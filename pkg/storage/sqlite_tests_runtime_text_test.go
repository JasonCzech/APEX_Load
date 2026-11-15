package storage

import (
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// Only the runs of the project whose runtime settings or groups mention a
// needle are read; an underscore in a needle is literal, not a wildcard.
func TestListTestsMentioningRuntimeTextReadsOnlyMatchingRuns(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "tests-runtime-text.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	for _, id := range []string{"p1", "p2"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now}); err != nil {
			t.Fatalf("SaveProject %s: %v", id, err)
		}
	}
	reference := func(name string) map[string]any {
		return map[string]any{"env": map[string]any{"API_TOKEN": "{{secret." + name + "}}"}}
	}
	for _, record := range []*TestRecord{
		{ID: "root", ProjectID: "p1", Status: "COMPLETE", StartTime: now, RuntimeSettings: reference("APEX_RUNTIME_OVERRIDE_G0_AAAA")},
		{ID: "group", ProjectID: "p1", Status: "QUEUED", StartTime: now, Groups: []any{map[string]any{"runtime_settings": reference("APEX_RUNTIME_OVERRIDE_G1_BBBB")}}},
		{ID: "wildcard-lookalike", ProjectID: "p1", Status: "COMPLETE", StartTime: now, RuntimeSettings: reference("APEXxRUNTIMExOVERRIDExG0xAAAA")},
		{ID: "unrelated", ProjectID: "p1", Status: "COMPLETE", StartTime: now, RuntimeSettings: reference("APEX_RUNTIME_OVERRIDE_G0_CCCC")},
		{ID: "other-project", ProjectID: "p2", Status: "COMPLETE", StartTime: now, RuntimeSettings: reference("APEX_RUNTIME_OVERRIDE_G0_AAAA")},
	} {
		if err := store.SaveTest(record); err != nil {
			t.Fatalf("save %s: %v", record.ID, err)
		}
	}
	tests, err := store.ListTestsMentioningRuntimeText("p1", []string{"APEX_RUNTIME_OVERRIDE_G0_AAAA", "APEX_RUNTIME_OVERRIDE_G1_BBBB", ""})
	if err != nil {
		t.Fatalf("ListTestsMentioningRuntimeText: %v", err)
	}
	var ids []string
	for _, test := range tests {
		ids = append(ids, test.ID)
	}
	sort.Strings(ids)
	if len(ids) != 2 || ids[0] != "group" || ids[1] != "root" {
		t.Fatalf("ids = %v, want [group root]", ids)
	}
	none, err := store.ListTestsMentioningRuntimeText("p1", nil)
	if err != nil || len(none) != 0 {
		t.Fatalf("no needles = (%v, %v), want no rows", none, err)
	}
}
