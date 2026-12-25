package api

import (
	"testing"
	"time"
)

// A group with a start offset begins that much later, so it ends that much
// later too. Counting its duration from the run's start ended it early by its
// offset, and at once when the offset was more than half the run.
func TestGroupWithStartOffsetEndsAfterItsOwnDuration(t *testing.T) {
	started := time.Date(2026, 8, 18, 12, 0, 0, 0, time.UTC)
	test := &ManagedTest{
		Duration: 70 * time.Second,
		Groups: []TestGroup{
			{Name: "load", TargetDuration: "70s", RuntimeState: "running"},
			{Name: "iPad", StartOffset: "45s", TargetDuration: "25s", RuntimeState: "running"},
			{Name: "early", StartOffset: "10s", TargetDuration: "20s", RuntimeState: "running"},
		},
	}
	refreshRuntimeGroupEffectiveEndsLocked(test, started)
	for index, want := range []time.Duration{70 * time.Second, 70 * time.Second, 30 * time.Second} {
		if got := test.Groups[index].EffectiveEndAt; got == nil || !got.Equal(started.Add(want)) {
			t.Fatalf("%s ends %v, want %s after the start", test.Groups[index].Name, got, want)
		}
	}
}

func TestGroupDeadlineCountsTheStartOffset(t *testing.T) {
	runner := NewTestRunner(4, NewHub(), nil)
	test := newDeviceShardRun(t, runner, &pausingBackendSpy{}, nil)
	test.Groups[1] = deviceRunGroup("Phones", 3)
	// Due at 30 minutes after an offset of 30 minutes: an hour, the run's own end.
	test.Duration = time.Hour
	test.Groups[1].StartOffset = "30m0s"
	test.Groups[1].TargetDuration = "30m0s"
	test.distributedTestRuntime = distributedTestRuntime{}
	started := time.Now().Add(-31 * time.Minute).UTC()
	runner.scheduleRuntimeGroupDeadline(test.ID, "Phones", started, 30*time.Minute)
	time.Sleep(3 * initialRampScaleRetryInterval)
	if group, status := testGroupByName(t, runner, test, "Phones"); group.RuntimeState == "ended" || group.RuntimeState == "stopping" {
		t.Fatalf("an offset group was ended before its duration passed: state %q, run %s", group.RuntimeState, status)
	}
}

// A change of VUsers must not lengthen a run because a group's offset leaves it
// no time of its own.
func TestChangingVUsersDoesNotLengthenARunWithALateGroup(t *testing.T) {
	vusers := 3
	test := &ManagedTest{
		Duration: time.Minute,
		Status:   "RUNNING",
		Groups: []TestGroup{
			{Name: "load", VUsers: 2, TargetDuration: "1m0s", RuntimeState: "running"},
			{Name: "late", VUsers: 1, StartOffset: "1m0s", TargetDuration: "0s", RuntimeState: "running"},
		},
	}
	proposal, _, err := applyRuntimeAdjustmentRequest(test, RuntimeAdjustmentRequest{Groups: []RuntimeAdjustmentGroupRequest{{Name: "load", TargetVUsers: &vusers}}})
	if err != nil {
		t.Fatal(err)
	}
	if proposal.Duration != time.Minute {
		t.Fatalf("run duration = %s, want 1m0s", proposal.Duration)
	}
}

// The other half: a group with a start offset that does not last to the run's
// end is ended when its offset and its duration have passed.
func TestGroupDeadlineEndsAnOffsetGroupBeforeTheRunDoes(t *testing.T) {
	runner := NewTestRunner(4, NewHub(), nil)
	test := newDeviceShardRun(t, runner, &pausingBackendSpy{}, nil)
	test.Groups[1] = deviceRunGroup("Phones", 3)
	test.Duration = time.Hour
	test.Groups[1].StartOffset = "10m0s"
	test.Groups[1].TargetDuration = "20m0s"
	test.distributedTestRuntime = distributedTestRuntime{}
	// Due half a second from now, half an hour before the run's own end.
	started := time.Now().Add(-30*time.Minute + 500*time.Millisecond).UTC()
	runner.scheduleRuntimeGroupDeadline(test.ID, "Phones", started, 20*time.Minute)
	ended := func() bool {
		group, _ := testGroupByName(t, runner, test, "Phones")
		return group.RuntimeState == "ended" || group.RuntimeState == "stopping"
	}
	if ended() {
		t.Fatal("ended before its offset and duration passed")
	}
	for deadline := time.Now().Add(10 * time.Second); !ended(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			group, status := testGroupByName(t, runner, test, "Phones")
			t.Fatalf("never ended: state %q, run %s", group.RuntimeState, status)
		}
	}
}
