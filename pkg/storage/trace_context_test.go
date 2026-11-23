package storage

import (
	"path/filepath"
	"testing"
	"time"
)

func TestTestTraceContextRoundTripsAndSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace-context.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	requireProjectFixtures(t, store, "trace-p")
	now := time.Now().UTC()
	policy := map[string]any{"enabled": true, "origins": []any{"https://checkout.example.test"}}
	if err := store.SaveTest(&TestRecord{ID: "trace-run", ProjectID: "trace-p", Name: "run", Status: "QUEUED", StartTime: now, TraceContext: policy}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&TestRecord{ID: "plain-run", ProjectID: "trace-p", Name: "run", Status: "QUEUED", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.GetTest("trace-run")
	if err != nil {
		t.Fatal(err)
	}
	decoded, ok := loaded.TraceContext.(map[string]any)
	if !ok || decoded["enabled"] != true {
		t.Fatalf("trace context = %#v, want the saved policy", loaded.TraceContext)
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := store.GetTest("trace-run")
	if decoded, ok := reopened.TraceContext.(map[string]any); err != nil || !ok || decoded["enabled"] != true {
		t.Fatalf("trace context after restart = %#v, %v; want the saved policy", reopened.TraceContext, err)
	}
	plain, err := store.GetTest("plain-run")
	if err != nil || plain.TraceContext != nil {
		t.Fatalf("plain row trace context after restart = %#v, %v; want none", plain, err)
	}
}
