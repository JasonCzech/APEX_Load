//go:build postgres_integration

package storage

import "testing"

func TestSetBasedReadsMatchPerRowReadsPostgres(t *testing.T) {
	store, _ := newPostgresScriptRevisionFixture(t)
	exerciseSetBasedReadsMatchPerRowReads(t, store)
}

func TestSetBasedHistoryMatchesPerRowOnTimestampTiesPostgres(t *testing.T) {
	store, _ := newPostgresScriptRevisionFixture(t)
	exerciseLatestHistoryTies(t, store)
}

func TestLatestHistoryReadProbesEachRunOncePostgres(t *testing.T) {
	store, _ := newPostgresScriptRevisionFixture(t)
	exerciseLatestHistoryReadProbesEachRunOnce(t, store)
}
