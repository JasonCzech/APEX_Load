package appium

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

func settingsReads(fake *fakeAppium) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	count := 0
	for _, command := range fake.commands {
		if command == "GET /session/s1/appium/settings" {
			count++
		}
	}
	return count
}

func startAwake(t *testing.T, paused *atomic.Bool) (*fakeAppium, *Appium) {
	t.Helper()
	fake := &fakeAppium{}
	capabilities := maps.Clone(withUDID(realUDID))
	capabilities["appium:newCommandTimeout"] = 0.3
	device := &Appium{}
	if paused != nil {
		device.BindRunPause(paused.Load)
	}
	if _, err := startAppiumOn(t, fake, device, capabilities, local(nil)); err != nil {
		t.Fatal(err)
	}
	return fake, device
}

// A paused run keeps an iPad's session alive after its steps too; a run that
// is not paused leaves the script's own pauses alone.
func TestIPadSessionIsKeptAliveWhileTheRunIsPaused(t *testing.T) {
	var paused atomic.Bool
	fake, device := startAwake(t, &paused)
	run(t, device, quickStep)
	stepped := settingsReads(fake)
	time.Sleep(400 * time.Millisecond)
	if got := settingsReads(fake); got != stepped {
		t.Fatalf("%d reads between steps of a running run", got-stepped)
	}
	paused.Store(true)
	for deadline := time.Now().Add(5 * time.Second); settingsReads(fake) < stepped+3; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d reads while the run was paused", settingsReads(fake)-stepped)
		}
	}
}

// A session found gone while it waited is marked lost as a step would mark it,
// so a new one is opened before anything runs on it; one the server still
// holds, its automation server dead, is kept to be deleted. SessionLost is
// read without the session's lock, as the engine does (go test -race).
func TestIPadSessionLostWhileWaitingIsMarkedLost(t *testing.T) {
	for name, tc := range map[string]struct {
		code, message string
		abandoned     []string
	}{
		"ended":      {"invalid session id", "the session ended", nil},
		"automation": {"unknown error", "the instrumentation process is not running (probably crashed)", []string{"s1"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, device := startAwake(t, nil)
			gone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"value": map[string]any{"error": tc.code, "message": tc.message}})
			}))
			t.Cleanup(gone.Close)
			// The wait starts again on a server that no longer has the session.
			device.endAwake()
			moved, err := url.Parse(gone.URL)
			if err != nil {
				t.Fatal(err)
			}
			device.driver.base = moved
			device.keepAwake()
			for deadline := time.Now().Add(5 * time.Second); !device.SessionLost(); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the lost session was not noticed")
				}
			}
			device.endAwake()
			if device.session != "" || !slices.Equal(device.abandoned, tc.abandoned) {
				t.Fatalf("session %q, abandoned %v", device.session, device.abandoned)
			}
		})
	}
}

// Readings pushed out while the session waits for its first step are not lost
// samples; later ones are.
func TestSamplesPushedOutBeforeTheFirstStepAreNotDropped(t *testing.T) {
	sampler := &deviceSampler{}
	for range maxPendingSamples + 3 {
		sampler.keep(protocol.DeviceSample{})
	}
	if sampler.dropped != 0 || len(sampler.pending) != maxPendingSamples {
		t.Fatalf("before the first step: %d dropped, %d pending", sampler.dropped, len(sampler.pending))
	}
	device := &Appium{sampler: sampler}
	device.takeOwedRound(t.Context())
	sampler.keep(protocol.DeviceSample{})
	if sampler.dropped != 1 {
		t.Fatalf("after the first step: %d dropped", sampler.dropped)
	}
}
