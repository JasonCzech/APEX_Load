//go:build postgres_integration

package api

import "testing"

// The WP5.4 follower exercises (run_change_log_follower_test.go) on
// PostgreSQL, where the run change log is written by statement triggers and
// the revision is taken at commit.

func TestFollowerAppliesOnlyChangedRunsPostgres(t *testing.T) {
	exerciseFollowerAppliesOnlyChangedRuns(t, openSetBasedBootPostgres)
}

func TestFollowerFallsBackToFullReloadPastHorizonPostgres(t *testing.T) {
	exerciseFollowerFallsBackToFullReloadPastHorizon(t, openSetBasedBootPostgres)
}

func TestDeletedRunDisappearsFromFollowerPostgres(t *testing.T) {
	exerciseDeletedRunDisappearsFromFollower(t, openSetBasedBootPostgres)
}

func TestLeaderReloadInvalidatesRunChangeCursorPostgres(t *testing.T) {
	exerciseLeaderReloadInvalidatesRunChangeCursor(t, openSetBasedBootPostgres)
}

func TestFollowerRetriesRunDeferredByIncrementalRefreshPostgres(t *testing.T) {
	exerciseFollowerRetriesRunDeferredByIncrementalRefresh(t, openSetBasedBootPostgres)
}

func TestFollowerRetriesRunDeferredByFullReloadPostgres(t *testing.T) {
	exerciseFollowerRetriesRunDeferredByFullReload(t, openSetBasedBootPostgres)
}

func TestFollowerRemovesDeletedRunOnceItsRuntimeEndsPostgres(t *testing.T) {
	exerciseFollowerRemovesDeletedRunOnceItsRuntimeEnds(t, openSetBasedBootPostgres)
}
