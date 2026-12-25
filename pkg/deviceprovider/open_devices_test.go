package deviceprovider

import (
	"slices"
	"sync"
	"testing"
)

func TestOpenDevices(t *testing.T) {
	open := &OpenDevices{}
	claim := func(index int, udid string, holder int) {
		t.Helper()
		if got, ok := open.Claim(index, udid); got != holder || ok != (holder == 0) {
			t.Fatalf("claim of %q by %d = %d, %v", udid, index, got, ok)
		}
	}
	claim(1, "a", 0)
	claim(2, "a", 1)
	claim(1, "a", 0) // Its own, renewed.
	claim(1, "b", 0) // Another one instead.
	claim(2, "a", 0)
	claim(3, "", 0)
	claim(4, "", 0)
	open.Release(2)
	claim(3, "a", 0)
	open = nil
	open.Release(1)
	open.Lose(1)
	open.Hide("a")
	if open.HiddenIn("a") != nil {
		t.Fatal("no registry hides a udid")
	}
	claim(1, "a", 0)
	claim(2, "a", 0)
}

// Virtual users that lost their sessions may come back on each other's
// devices, whichever of them is first and however many there are.
func TestLostDevicesAreTraded(t *testing.T) {
	const pad = "00008112-001A2B3C4D5E6F70"
	open := &OpenDevices{}
	claim := func(index int, udid string, holder int) {
		t.Helper()
		if got, ok := open.Claim(index, udid); got != holder || ok != (holder == 0) {
			t.Fatalf("claim of %q by %d = %d, %v", udid, index, got, ok)
		}
	}
	claim(1, pad, 0)
	claim(2, "b", 0)
	claim(3, "c", 0)
	claim(4, "", 0)
	open.Lose(2)
	claim(2, pad, 1) // Its holder runs.
	open.Lose(1)
	claim(3, pad, 1) // The claimant's own session runs.
	claim(5, pad, 1) // The claimant had no device.
	open.Lose(4)
	claim(4, pad, 1) // Nor is it known which one this had.
	open.Lose(3)
	claim(2, pad, 0)
	claim(1, pad, 2) // The one that took it runs now.
	claim(5, "b", 1) // Traded to 1, which has still to open a session.
	claim(1, "c", 0)
	claim(3, "b", 0)
	claim(1, "c", 0)
	claim(2, "c", 1)
	open.Release(9)
	open.Lose(9)
	claim(9, pad, 2)
}

// No two virtual users run on one device at a time, whatever a grid gives
// them while they lose and renew their sessions side by side.
func TestOpenDevicesNeverSharesALiveDevice(t *testing.T) {
	udids := []string{"00008112-001A2B3C4D5E6F70", "b", "c", "d"}
	open := &OpenDevices{}
	var mu sync.Mutex
	live := map[string]int{}
	set := func(udid string, index int) {
		mu.Lock()
		defer mu.Unlock()
		if other := live[udid]; index != 0 && other != 0 {
			t.Errorf("%d claimed %q, on which %d runs", index, udid, other)
		}
		live[udid] = index
	}
	for index, udid := range udids {
		open.Claim(index+1, udid)
		set(udid, index+1)
	}
	var users sync.WaitGroup
	for position, udid := range udids {
		users.Go(func() {
			index, on := position+1, udid
			for round := range 2000 {
				set(on, 0)
				open.Lose(index)
				for try := round * index; ; try++ {
					next := udids[try%len(udids)]
					if _, ok := open.Claim(index, next); ok {
						on = next
						break
					}
				}
				set(on, index)
			}
		})
	}
	users.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(live) != len(udids) {
		t.Fatalf("live: %v", live)
	}
}

func TestHiddenUDIDsOfAGroup(t *testing.T) {
	open := &OpenDevices{}
	open.Hide(" R5CT1234567 ", "", "emulator-5554")
	open.Hide("R5CT1234567")
	open.Claim(1, "R5CT1234567")
	open.Release(1)
	if got := open.HiddenIn("adb: r5ct1234567 is offline"); !slices.Equal(got, []string{"R5CT1234567"}) {
		t.Fatalf("hidden = %q", got)
	}
	if got := open.HiddenIn("no device"); got != nil {
		t.Fatalf("hidden = %q", got)
	}
}
