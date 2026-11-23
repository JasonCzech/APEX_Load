//go:build postgres_integration

package storage

import "testing"

func newUserLookupPostgresStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, _ := newPostgresTestStore(t, "user_lookup")
	return store.SQLiteStore
}

func TestGetUserIssuesOneStatementPostgres(t *testing.T) {
	exerciseGetUserIssuesOneStatement(t, newUserLookupPostgresStore(t))
}

func TestGetUserMatchesTwoStatementReadPostgres(t *testing.T) {
	exerciseGetUserMatchesTwoStatementRead(t, newUserLookupPostgresStore(t))
}

func TestGetUserWithoutBindingsIsFoundPostgres(t *testing.T) {
	exerciseGetUserWithoutBindingsIsFound(t, newUserLookupPostgresStore(t))
}

func TestGetUserReflectsRevocationImmediatelyPostgres(t *testing.T) {
	exerciseGetUserReflectsRevocationImmediately(t, newUserLookupPostgresStore(t))
}

func TestListUsersStatementCountIndependentOfUserCountPostgres(t *testing.T) {
	exerciseListUsersStatementCountIndependentOfUserCount(t, newUserLookupPostgresStore(t), newUserLookupPostgresStore(t))
}
