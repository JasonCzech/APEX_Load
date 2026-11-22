//go:build postgres_integration

package storage

import "testing"

func TestEntraUserPagesKeepOneSnapshotPostgres(t *testing.T) {
	reader, url := newPostgresTestStore(t, "entra_users_snapshot")
	writer, _ := sourcePeer(t, url, "entra_users_snapshot_writer")
	testEntraUserPagesKeepOneSnapshot(t, reader.SQLiteStore, writer)
}
