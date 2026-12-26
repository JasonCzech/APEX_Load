package engine

import (
	"slices"
	"testing"
	"time"
)

// A scale-up admits the devices' VUsers and returns: a session that takes
// long, or never opens, holds up neither the call nor another group's scale.
func TestScaleUpDoesNotWaitForADeviceSession(t *testing.T) {
	hub := newDeviceHub(t)
	release := make(chan struct{})
	hub.hold[""] = release
	mge := newDeviceEngine(t, 20*time.Second,
		GroupConfig{Name: "iPads", Script: observerScript(hub.URL), AllowZeroVUsers: true},
		GroupConfig{Name: "Load", Script: stubLoadScript(), AllowZeroVUsers: true})
	wait := startEngine(t, mge)
	eventually(t, "scaling opens", mge.ScalingReady)
	scaled := make(chan error, 2)
	go func() {
		scaled <- mge.ScaleVUsers("iPads", 2)
		scaled <- mge.ScaleVUsers("Load", 2)
	}()
	for range 2 {
		select {
		case err := <-scaled:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the scale waits for the session")
		}
	}
	eventually(t, "both sessions are asked for", func() bool { return len(hub.askedFor()) == 2 })
	if got := devicesOpened(t, mge, "iPads"); got != 0 {
		t.Fatalf("%d devices count as opened before their session is", got)
	}
	eventually(t, "the load runs", func() bool { return mge.GroupCompletedIterations("Load") > 0 })
	close(release)
	eventually(t, "both devices run", func() bool {
		return devicesOpened(t, mge, "iPads") == 2 && mge.GroupCompletedIterations("iPads") > 0
	})
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// A device added while its session is still opening can be taken away again.
func TestScaleDownTakesAwayADeviceThatIsStillOpening(t *testing.T) {
	hub := newDeviceHub(t)
	release := make(chan struct{})
	hub.hold[""] = release
	mge := newDeviceEngine(t, 20*time.Second,
		GroupConfig{Name: "iPads", Script: observerScript(hub.URL), AllowZeroVUsers: true},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	wait := startEngine(t, mge)
	eventually(t, "scaling opens", mge.ScalingReady)
	if err := mge.ScaleVUsers("iPads", 1); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
	if err := mge.ScaleVUsers("iPads", 0); err != nil {
		t.Fatal(err)
	}
	close(release)
	eventually(t, "the place is given back", func() bool {
		mge.mu.Lock()
		defer mge.mu.Unlock()
		return len(mge.vuserCancels) == 1
	})
	if err := mge.GroupDeviceSessionError("iPads"); err != nil || devicesOpened(t, mge, "iPads") != 0 {
		t.Fatalf("a device taken away is judged: %v", err)
	}
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// A device whose session failed still waits for the late session while its
// VUser ends. A scale-down in that time takes that VUser; its place must not
// count as empty as well, or the next scale to zero leaves the other device
// running.
func TestScaleDownDuringAFailedDevicesTeardownCountsItOnce(t *testing.T) {
	hub := newDeviceHub(t)
	script := observerScript(hub.URL)
	script.Config.Appium.SessionTimeoutMs = 1000
	sink := &allResultsSink{}
	mge := newDeviceEngine(t, 25*time.Second, GroupConfig{Name: "iPads", Script: script, VUsers: 1, ResultSink: sink})
	wait := startEngine(t, mge)
	eventually(t, "the first device runs", func() bool { return mge.GroupCompletedIterations("iPads") > 0 })
	release := make(chan struct{})
	hub.mu.Lock()
	hub.hold[""] = release
	hub.mu.Unlock()
	if err := mge.ScaleVUsers("iPads", 2); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the second session fails", func() bool { return len(deviceSessionRows(sink)) == 1 })
	if err := mge.ScaleVUsers("iPads", 1); err != nil {
		t.Fatal(err)
	}
	close(release)
	eventually(t, "the failure is noted", func() bool { return mge.GroupDeviceSessionError("iPads") != nil })
	if err := mge.ScaleVUsers("iPads", 0); err != nil {
		t.Fatal(err)
	}
	eventually(t, "no device is left running", func() bool {
		mge.mu.Lock()
		defer mge.mu.Unlock()
		return len(mge.vuserCancels) == 0
	})
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// The run's duration can end during that teardown too. A VUser that a
// scale-down took is still no failed device of the group.
func TestScaleDownDuringATeardownThatOutlivesTheRunCountsNoFailure(t *testing.T) {
	hub := newDeviceHub(t)
	script := observerScript(hub.URL)
	script.Config.Appium.SessionTimeoutMs = 1000
	sink := &allResultsSink{}
	// The run is shortened once everything is set up, however long that took.
	mge := newDeviceEngine(t, 5*time.Minute, GroupConfig{Name: "iPads", Script: script, VUsers: 1, ResultSink: sink})
	wait := startEngine(t, mge)
	eventually(t, "the first device runs", func() bool { return mge.GroupCompletedIterations("iPads") > 0 })
	release := make(chan struct{})
	hub.mu.Lock()
	hub.hold[""] = release
	hub.mu.Unlock()
	if err := mge.ScaleVUsers("iPads", 2); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the second session fails", func() bool { return len(deviceSessionRows(sink)) == 1 })
	if err := mge.ScaleVUsers("iPads", 1); err != nil {
		t.Fatal(err)
	}
	if err := mge.AdjustDuration(mge.ActiveElapsed() + 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the duration ends", func() bool { _, over := mge.DurationDeadline(); return over })
	close(release)
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	mge.mu.Lock()
	defer mge.mu.Unlock()
	counts := mge.deviceSessions["iPads"]
	if counts.firstError == nil {
		t.Fatal("the failure was not noted: the test missed its moment")
	}
	if len(counts.failed) != 0 {
		t.Fatalf("a VUser that a scale-down took counts as failed: %v", counts.failed)
	}
}

// A VUser that a scale-down took while its session opened gives its id to the
// next one added. That one's own failure is a failed device all the same: the
// next scale-down takes its empty place and leaves the running device.
func TestAFailureAfterAScaleDownIsStillCounted(t *testing.T) {
	hub := newDeviceHub(t)
	script := observerScript(hub.URL)
	script.Config.Appium.SessionTimeoutMs = 1000
	sink := &allResultsSink{}
	mge := newDeviceEngine(t, 40*time.Second, GroupConfig{Name: "iPads", Script: script, VUsers: 1, ResultSink: sink})
	wait := startEngine(t, mge)
	eventually(t, "the first device runs", func() bool { return mge.GroupCompletedIterations("iPads") > 0 })
	// places is the group's VUsers that hold an id, and its failed ones.
	places := func() (ids []int, failed int) {
		mge.mu.Lock()
		defer mge.mu.Unlock()
		for id := range mge.vuserIDsInUse {
			ids = append(ids, id)
		}
		return ids, len(mge.deviceSessions["iPads"].failed)
	}
	running, _ := places()
	release := make(chan struct{})
	hub.mu.Lock()
	hub.hold[""] = release
	hub.mu.Unlock()
	scale := func(target int) {
		t.Helper()
		if err := mge.ScaleVUsers("iPads", target); err != nil {
			t.Fatal(err)
		}
	}
	asked := len(hub.askedFor())
	scale(2)
	eventually(t, "the second session is asked for", func() bool { return len(hub.askedFor()) > asked })
	taken, _ := places()
	scale(1)
	close(release)
	eventually(t, "its id is free", func() bool { ids, _ := places(); return len(ids) == 1 })

	again := make(chan struct{})
	hub.mu.Lock()
	hub.hold[""] = again
	hub.mu.Unlock()
	rows := len(deviceSessionRows(sink))
	scale(2)
	reused, _ := places()
	slices.Sort(taken)
	slices.Sort(reused)
	if !slices.Equal(taken, reused) {
		t.Fatalf("ids %v, then %v: the test needs the same id again", taken, reused)
	}
	eventually(t, "the added session fails", func() bool { return len(deviceSessionRows(sink)) > rows })
	close(again)
	eventually(t, "its id is free again", func() bool { ids, _ := places(); return len(ids) == 1 })
	eventually(t, "the failed device is counted", func() bool { _, failed := places(); return failed == 1 })
	scale(1)
	mge.mu.Lock()
	stopping := mge.vuserStopping[running[0]]
	mge.mu.Unlock()
	if _, failed := places(); failed != 0 || stopping {
		t.Fatalf("failed places %d, the running device ends: %v", failed, stopping)
	}
	before := mge.GroupCompletedIterations("iPads")
	eventually(t, "the first device goes on", func() bool { return mge.GroupCompletedIterations("iPads") > before+1 })
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}
