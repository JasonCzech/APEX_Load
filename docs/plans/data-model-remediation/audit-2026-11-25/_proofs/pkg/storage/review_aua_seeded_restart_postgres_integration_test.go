//go:build postgres_integration

package storage

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/internal/scalefixture"
)

func TestReviewAUASeededRestartPostgres(t *testing.T) {
	size, set, err := scalefixture.SizeFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !set {
		size = scalefixture.Small
	}
	f, _ := newPostgresScaleFixture(t, size)
	reviewAUASeededRestart(t, "PostgreSQL", f)
}
