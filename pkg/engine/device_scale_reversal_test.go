package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// scaleWithin fails when the scale waits for a device session or its teardown.
func scaleWithin(t *testing.T, mge *MultiGroupEngine, group string, target int) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- mge.ScaleVUsers(group, target) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("scale %s to %d: %v", group, target, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("scale %s to %d waits for a device", group, target)
	}
}

// devicePlaces is the places the group's VUsers hold, and how many VUsers wait
// for one.
func devicePlaces(mge *MultiGroupEngine, group string) (held []int, waiting int) {
	mge.mu.Lock()
	defer mge.mu.Unlock()
	for id, name := range mge.vuserGroups {
		if name != group {
			continue
		}
		if local := mge.vuserIdentities[id].local; local == noDevicePlace {
			waiting++
		} else {
			held = append(held, local)
		}
	}
	return held, waiting
}

// retiredWait is the wait for the VUsers the scale before it took; the channel
// closes when they have ended.
func retiredWait(t *testing.T, mge *MultiGroupEngine, group string, maxLive int) <-chan struct{} {
	t.Helper()
	wait, ended := mge.RetiredVUsersWait(group, maxLive), make(chan struct{})
	go func() {
		if wait(t.Context()) == nil {
			close(ended)
		}
	}()
	return ended
}

func endsWithin(ended <-chan struct{}, limit time.Duration) bool {
	select {
	case <-ended:
		return true
	case <-time.After(limit):
		return false
	}
}

func holdDeviceSessions(hub *deviceHub) (release chan struct{}) {
	release = make(chan struct{})
	hub.mu.Lock()
	defer hub.mu.Unlock()
	hub.hold[""] = release
	return release
}

// Taking a device away while its session opens, and adding it again, holds up
// neither call nor another group's scale. The new VUser waits for the old one's
// teardown on its own: it asks for no session before that, and gets its place.
func TestADeviceAddedAgainWaitsForTheOldOneByItself(t *testing.T) {
	hub := newDeviceHub(t)
	release := holdDeviceSessions(hub)
	mge := newDeviceEngine(t, 30*time.Second,
		GroupConfig{Name: "iPads", Script: observerScript(hub.URL), AllowZeroVUsers: true, VUserIDSpan: 1},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	wait := startEngine(t, mge)
	eventually(t, "scaling opens", mge.ScalingReady)
	scaleWithin(t, mge, "iPads", 1)
	eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
	scaleWithin(t, mge, "iPads", 0)
	scaleWithin(t, mge, "iPads", 1)
	scaleWithin(t, mge, "Load", 3)
	eventually(t, "the load grows", func() bool {
		mge.mu.Lock()
		defer mge.mu.Unlock()
		return mge.runningGroupVUsersLocked("Load") == 3
	})
	if held, waiting := devicePlaces(mge, "iPads"); len(held) != 1 || waiting != 1 {
		t.Fatalf("places held %v, %d waiting: the old VUser should still end", held, waiting)
	}
	if got := len(hub.askedFor()); got != 1 {
		t.Fatalf("%d sessions asked for while the first one is not closed", got)
	}
	reaped := retiredWait(t, mge, "iPads", 0)
	if endsWithin(reaped, 50*time.Millisecond) {
		t.Fatal("the old VUser counts as ended")
	}
	close(release)
	eventually(t, "the device runs", func() bool {
		return devicesOpened(t, mge, "iPads") == 1 && mge.GroupCompletedIterations("iPads") > 0
	})
	if held, waiting := devicePlaces(mge, "iPads"); len(held) != 1 || held[0] != 0 || waiting != 0 {
		t.Fatalf("places held %v, %d waiting", held, waiting)
	}
	if !endsWithin(reaped, 3*time.Second) {
		t.Fatal("the old VUser never counts as ended")
	}
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// A VUser that waits for its place goes before a device that runs, leaves no
// failed device behind, and can be added once more.
func TestADeviceThatWaitsForItsPlaceIsTakenAwayFirst(t *testing.T) {
	hub := newDeviceHub(t)
	mge := newDeviceEngine(t, 40*time.Second, GroupConfig{Name: "iPads", Script: observerScript(hub.URL), VUsers: 1})
	wait := startEngine(t, mge)
	eventually(t, "the first device runs", func() bool { return mge.GroupCompletedIterations("iPads") > 0 })
	release := holdDeviceSessions(hub)
	scaleWithin(t, mge, "iPads", 2)
	eventually(t, "the second session is asked for", func() bool { return len(hub.askedFor()) == 2 })
	for range 3 {
		scaleWithin(t, mge, "iPads", 1)
		scaleWithin(t, mge, "iPads", 2)
	}
	scaleWithin(t, mge, "iPads", 1)
	eventually(t, "no VUser waits", func() bool { _, waiting := devicePlaces(mge, "iPads"); return waiting == 0 })
	if held, _ := devicePlaces(mge, "iPads"); len(held) != 2 {
		t.Fatalf("places held %v: the second device should still end", held)
	}
	close(release)
	eventually(t, "one device is left", func() bool { held, _ := devicePlaces(mge, "iPads"); return len(held) == 1 && held[0] == 0 })
	if got := len(hub.askedFor()); got != 2 {
		t.Fatalf("%d sessions asked for", got)
	}
	before := mge.GroupCompletedIterations("iPads")
	eventually(t, "the first device goes on", func() bool { return mge.GroupCompletedIterations("iPads") > before+1 })
	if err := mge.GroupDeviceSessionError("iPads"); err != nil {
		t.Fatalf("a device taken away is judged: %v", err)
	}
	scaleWithin(t, mge, "iPads", 2)
	eventually(t, "the second device runs", func() bool { return devicesOpened(t, mge, "iPads") == 2 })
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// A stop ends a VUser that waits for its place: it asks for no session, and
// every place and id is given back.
func TestAStopEndsADeviceThatWaitsForItsPlace(t *testing.T) {
	hub := newDeviceHub(t)
	release := holdDeviceSessions(hub)
	mge := newDeviceEngine(t, 30*time.Second,
		GroupConfig{Name: "iPads", Script: observerScript(hub.URL), AllowZeroVUsers: true},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	wait := startEngine(t, mge)
	eventually(t, "scaling opens", mge.ScalingReady)
	scaleWithin(t, mge, "iPads", 1)
	eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
	scaleWithin(t, mge, "iPads", 0)
	scaleWithin(t, mge, "iPads", 2)
	mge.Stop()
	eventually(t, "no VUser waits", func() bool { _, waiting := devicePlaces(mge, "iPads"); return waiting == 0 })
	close(release)
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	if got := len(hub.askedFor()); got != 1 {
		t.Fatalf("%d sessions asked for", got)
	}
	mge.mu.Lock()
	defer mge.mu.Unlock()
	if pool := mge.groupVUserIDPools["iPads"]; pool.allocated != 0 || len(pool.free) != pool.next || len(mge.vuserIDsInUse) != 0 || mge.activeReserved != 0 {
		t.Fatalf("after the run: %d places held, %d of %d free, %d ids in use, %d reserved", pool.allocated, len(pool.free), pool.next, len(mge.vuserIDsInUse), mge.activeReserved)
	}
}

// Scale-downs that overlap wait each for the VUser it took: one that is gone is
// not held back by those that still end.
func TestOverlappingScaleDownsWaitForTheirOwnDevices(t *testing.T) {
	hub := newDeviceHub(t)
	mge := newDeviceEngine(t, 60*time.Second,
		GroupConfig{Name: "iPads", Script: observerScript(hub.URL), AllowZeroVUsers: true},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	wait := startEngine(t, mge)
	eventually(t, "scaling opens", mge.ScalingReady)
	var release []chan struct{}
	for target := 1; target <= 3; target++ {
		release = append(release, holdDeviceSessions(hub))
		scaleWithin(t, mge, "iPads", target)
		eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == target })
	}
	// ended[n] is the wait for the device whose session release[n] holds.
	ended := make([]<-chan struct{}, 3)
	for target := 2; target >= 0; target-- {
		scaleWithin(t, mge, "iPads", target)
		ended[target] = retiredWait(t, mge, "iPads", target)
	}
	left := []int{0, 1, 2}
	for _, next := range []int{1, 2, 0} {
		close(release[next])
		if !endsWithin(ended[next], 5*time.Second) {
			t.Fatalf("the wait for device %d goes on after it ended", next)
		}
		left = slices.DeleteFunc(left, func(device int) bool { return device == next })
		for _, device := range left {
			if endsWithin(ended[device], 50*time.Millisecond) {
				t.Fatalf("device %d counts as ended while it ends", device)
			}
		}
	}
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// Quick changes down and up give VUser ids out again. A wait ends with the
// VUser it was for, although the id has a new one, which may be ending too.
func TestAWaitForAnEndedDeviceIgnoresTheNextOneOfItsID(t *testing.T) {
	hub := newDeviceHub(t)
	release := holdDeviceSessions(hub)
	mge := newDeviceEngine(t, 60*time.Second,
		GroupConfig{Name: "iPads", Script: observerScript(hub.URL), AllowZeroVUsers: true, VUserIDSpan: 1},
		GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
	wait := startEngine(t, mge)
	eventually(t, "scaling opens", mge.ScalingReady)
	scaleWithin(t, mge, "iPads", 1)
	eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == 1 })
	var waits []func(context.Context) error
	for range 5 {
		scaleWithin(t, mge, "iPads", 0)
		waits = append(waits, mge.RetiredVUsersWait("iPads", 0))
		scaleWithin(t, mge, "iPads", 1)
	}
	// Only the first scale took the device whose session hangs.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for index, ended := range waits[1:] {
		if err := ended(ctx); err != nil {
			t.Fatalf("wait %d: %v", index+1, err)
		}
	}
	short, cancelShort := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancelShort()
	if err := waits[0](short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the wait for the device that still ends = %v", err)
	}
	close(release)
	if err := waits[0](ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the last device runs", func() bool { return devicesOpened(t, mge, "iPads") == 1 })
	mge.Stop()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

// A VUser that still waits for its place when the run's duration ends has a row
// and a reason, like one whose session was opening, and never the place of a
// device that ran.
func TestADeviceThatWaitsForItsPlaceAtTheEndIsReported(t *testing.T) {
	for _, tc := range []struct {
		name          string
		running, last int
		want          []int
	}{
		{"the only device", 0, 1, []int{40}},
		{"beside one that runs", 1, 3, []int{41, 42}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub, sink := newDeviceHub(t), &allResultsSink{}
			// The run is shortened once everything is set up, however long
			// that took.
			mge := newDeviceEngine(t, 5*time.Minute,
				GroupConfig{Name: "iPads", Script: observerScript(hub.URL), VUsers: tc.running, AllowZeroVUsers: true, VUserIDOffset: 40, ResultSink: sink},
				GroupConfig{Name: "Load", Script: stubLoadScript(), VUsers: 1})
			wait := startEngine(t, mge)
			eventually(t, "scaling opens", mge.ScalingReady)
			eventually(t, "the first device runs", func() bool { return devicesOpened(t, mge, "iPads") == tc.running })
			release := holdDeviceSessions(hub)
			scaleWithin(t, mge, "iPads", tc.running+1)
			eventually(t, "the session is asked for", func() bool { return len(hub.askedFor()) == tc.running+1 })
			scaleWithin(t, mge, "iPads", tc.running)
			scaleWithin(t, mge, "iPads", tc.last)
			if _, waiting := devicePlaces(mge, "iPads"); waiting != tc.last-tc.running {
				t.Fatalf("%d VUsers wait for a place, want %d", waiting, tc.last-tc.running)
			}
			if err := mge.AdjustDuration(mge.ActiveElapsed() + 50*time.Millisecond); err != nil {
				t.Fatal(err)
			}
			eventually(t, "no VUser waits", func() bool { _, waiting := devicePlaces(mge, "iPads"); return waiting == 0 })
			if _, ended := mge.DurationDeadline(); !ended {
				t.Fatal("a VUser got its place before the old one ended")
			}
			close(release)
			if _, err := wait(); err != nil {
				t.Fatal(err)
			}
			var vusers []int
			for _, row := range deviceSessionRows(sink) {
				vusers = append(vusers, row.VUserID)
				if row.Success || !strings.HasPrefix(row.ErrorMessage, errDeviceStillOpening.Error()+" (after ") {
					t.Fatalf("row = %+v", row)
				}
			}
			if slices.Sort(vusers); !slices.Equal(vusers, tc.want) {
				t.Fatalf("rows of VUsers %v, want %v", vusers, tc.want)
			}
			if err := mge.GroupDeviceSessionError("iPads"); !errors.Is(err, errDeviceStillOpening) {
				t.Fatalf("the group's reason = %v", err)
			}
			mge.mu.Lock()
			defer mge.mu.Unlock()
			if pool := mge.groupVUserIDPools["iPads"]; pool.allocated != 0 || len(pool.free) != pool.next {
				t.Fatalf("%d places held, %d of %d free", pool.allocated, len(pool.free), pool.next)
			}
		})
	}
}
