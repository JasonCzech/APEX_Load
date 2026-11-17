//go:build postgres_integration

package storage

import (
	"os"
	"strings"
	"testing"
)

func TestPostgresCountActiveDataPoolRowsFollowsTheRowRule(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if url == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	store, err := NewPostgresStore(url, StoreConnectionOptions{MaxOpenConns: 3}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkCountActiveDataPoolRows(t, store.SQLiteStore)
}
