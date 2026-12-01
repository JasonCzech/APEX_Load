package api

import "testing"

// A bare executionLeadership (no clock), as several tests build, must not
// panic when a background timer asks whether this replica leads: a full
// package run crashed on exactly that.
func TestExecutionLeadershipWithoutAClockDoesNotPanic(t *testing.T) {
	l := &executionLeadership{}
	if l.IsLeader() {
		t.Fatal("a bare leadership that never acquired reports leading")
	}
	if l.IsAdmitted() {
		t.Fatal("a bare leadership that never acquired reports admitted")
	}
}
