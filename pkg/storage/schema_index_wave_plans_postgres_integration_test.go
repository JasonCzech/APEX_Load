//go:build postgres_integration

package storage

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/internal/scalefixture"
)

// TestSchemaQueryPlansPostgres is TestSchemaQueryPlans on PostgreSQL: the
// fixture is vacuumed and analyzed after seeding, and the plan helper
// analyzes every table a plan reads before asserting on it. PostgreSQL plans
// by table size, so it skips unless APEXLOAD_SCALE_FIXTURE is M or L (at S
// several tables are small enough that a sequential scan is the right plan);
// the exit check runs it at M:
//
//	APEXLOAD_TEST_POSTGRES_URL=... APEXLOAD_SCALE_FIXTURE=M go test -timeout 0 \
//		-tags postgres_integration ./pkg/storage -run TestSchemaQueryPlansPostgres
func TestSchemaQueryPlansPostgres(t *testing.T) {
	size, set, err := scalefixture.SizeFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !set || size.Runs < scalefixture.Medium.Runs {
		t.Skip(scalefixture.EnvSize + " is not M or L; PostgreSQL plans tables by size and needs at least the M fixture")
	}
	scalefixture.RequireTimeBudget(t, size.SeedBudget())
	f, _ := newPostgresScaleFixture(t, size)
	runSchemaQueryPlans(t, f)
}
