//go:build postgres_integration

package storage

import (
	"testing"
	"time"
)

func TestPostgresListRunLatencySince(t *testing.T) {
	store, _ := newPostgresScriptRevisionFixture(t)
	runLatencySinceExercise(t, store)
	saved := time.Local
	defer func() { time.Local = saved }()
	for _, c := range runLatencyZoneCases(t) {
		time.Local = c.zone
		runLatencySinceZoneExercise(t, store, "run-"+c.name, c.start, c.rows)
	}
}

func TestPostgresListRunDeviceAfter(t *testing.T) {
	store, _ := newPostgresScriptRevisionFixture(t)
	runDeviceAfterExercise(t, store)
}
