//go:build postgres_integration

package storage

import "testing"

func TestBrowserRecordingSaveLocatorsPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "recording_locators")
	exerciseBrowserRecordingSaveLocators(t, store.SQLiteStore)
}
