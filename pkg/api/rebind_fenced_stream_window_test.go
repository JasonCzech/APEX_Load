package api

import (
	"testing"
	"time"
)

// Review round 6, L5: the window a fenced continue-policy stream waits for a
// rotation is derived from the adoption grace the run was started with, less
// the new term's adoption budgets and a margin, and is never negative. (No
// generator reply reports a lower effective grace, so it stays an upper
// bound; a rotation after the generator gave the run up finds it gone and the
// adoption path finalizes it.)
func TestRebindFencedStreamWindowFollowsTheRunsAdoptionGrace(t *testing.T) {
	if got, want := rebindFencedStreamWindowFor(defaultRunAdoptionGrace), rebindFencedStreamWindow; got != want {
		t.Fatalf("window for the default grace = %v, want %v", got, want)
	}
	if got := rebindFencedStreamWindowFor(defaultRunAdoptionGrace); got != defaultRunAdoptionGrace-runAdoptionPrepBudget-runAdoptionClaimBudget-5*time.Second {
		t.Fatalf("window for the default grace = %v", got)
	}
	if got := rebindFencedStreamWindowFor(rebindFencedStreamReserve + 7*time.Second); got != 7*time.Second {
		t.Fatalf("window for a shorter grace = %v, want 7s", got)
	}
	for _, grace := range []time.Duration{0, time.Second, rebindFencedStreamReserve} {
		if got := rebindFencedStreamWindowFor(grace); got != 0 {
			t.Fatalf("window for grace %v = %v, want none", grace, got)
		}
	}
}
