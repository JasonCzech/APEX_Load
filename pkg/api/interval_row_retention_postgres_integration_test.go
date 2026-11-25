//go:build postgres_integration

package api

import "testing"

func TestPrunedRunServesMetricsFromArchivePostgres(t *testing.T) {
	exercisePrunedRunServesMetricsFromArchive(t, openSetBasedBootPostgres)
}

func TestPrunedRunServesMetricsEndpointsFromArchivePostgres(t *testing.T) {
	exercisePrunedRunServesMetricsEndpointsFromArchive(t, openSetBasedBootPostgres)
}
