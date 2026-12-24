package engine

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func withCredentials(serverURL string) string {
	return strings.Replace(serverURL, "://", "://tester:hub-password@", 1)
}

// A local run asks each distinct Appium server of its device groups once
// before it opens a session, and does not start when one is not there.
func TestDeviceHubPreflight(t *testing.T) {
	hub := newDeviceHub(t)
	hub.status = http.StatusNotFound // Any answer but a 5xx is one.
	first, second := deviceListScript(hub.URL, "a"), deviceListScript(withCredentials(hub.URL)+"/", "b")
	second.ID = "others"
	listless := appiumInitFailureScript("http://127.0.0.1:1")
	groups := []GroupConfig{{Name: "A", Script: first, VUsers: 1}, {Name: "B", Script: second, VUsers: 1}, {Name: "Load", Script: stubLoadScript(), VUsers: 1}}
	mge := newDeviceEngine(t, 500*time.Millisecond, groups...)
	for range 2 { // An answer is remembered.
		if err := mge.PreflightDeviceHubs(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if hub.statusAsks != 1 || len(hub.askedFor()) != 0 || !slices.Equal(hub.credentials, []string{""}) {
		t.Fatalf("asked for the status %d times with credentials %q, sessions %v", hub.statusAsks, hub.credentials, hub.askedFor())
	}
	if _, err := startEngine(t, mge)(); err != nil {
		t.Fatal(err)
	}
	if got := hub.openedNow(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("opened %v", got)
	}
	if err := CheckDeviceHubs(t.Context(), []GroupConfig{{Name: "Listless", Script: listless, VUsers: 1}, {Name: "Empty", Script: deviceListScript("http://127.0.0.1:1", "a")}}); err != nil {
		t.Fatalf("a group with nothing to open was checked: %v", err)
	}
}

func TestDeviceHubPreflightRejectsAHubThatIsNotThere(t *testing.T) {
	down := newDeviceHub(t)
	down.status = http.StatusServiceUnavailable
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for name, serverURL := range map[string]string{"503": down.URL, "closed port": closed.URL} {
		sink := &allResultsSink{}
		mge := newDeviceEngine(t, 20*time.Second, GroupConfig{Name: "Phones", Script: deviceListScript(withCredentials(serverURL), "serial-a"), VUsers: 1, ResultSink: sink})
		_, err := startEngine(t, mge)()
		if err == nil || !strings.Contains(err.Error(), `group "Phones"`) || !strings.Contains(err.Error(), strings.TrimPrefix(serverURL, "http://")) {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(err.Error(), "hub-password") || strings.Contains(err.Error(), "tester") || strings.Contains(err.Error(), "serial-a") {
			t.Fatalf("%s: the error leaks: %v", name, err)
		}
		if len(deviceSessionRows(sink)) != 0 {
			t.Fatalf("%s: a session was tried", name)
		}
	}
	if len(down.askedFor()) != 0 {
		t.Fatal("a session was opened on a server that is down")
	}

	// A failure is not remembered: the server may be back.
	mge := newDeviceEngine(t, time.Second, GroupConfig{Name: "Phones", Script: deviceListScript(down.URL, "a"), VUsers: 1})
	if err := mge.PreflightDeviceHubs(t.Context()); err == nil {
		t.Fatal("503 passed")
	}
	down.mu.Lock()
	down.status = 0
	down.mu.Unlock()
	if err := mge.PreflightDeviceHubs(t.Context()); err != nil {
		t.Fatalf("after the server is back: %v", err)
	}
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CheckDeviceHubs(stopped, mge.groups); !errors.Is(err, context.Canceled) {
		t.Fatalf("a stopped run: %v", err)
	}
}

// A governed run asks no server its target policy leaves out.
func TestDeviceHubPreflightKeepsTheTargetPolicy(t *testing.T) {
	hub := newDeviceHub(t)
	script := deviceListScript(hub.URL, "a")
	script.Metadata = &dsl.ScriptMetadata{RuntimePolicy: &dsl.ScriptRuntimePolicy{AllowedTargetHosts: []string{"allowed.test"}}}
	if err := CheckDeviceHubs(t.Context(), []GroupConfig{{Name: "Phones", Script: script, VUsers: 1}}); err == nil || !strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("policy: %v", err)
	}
	if hub.statusAsks != 0 {
		t.Fatal("the server was asked")
	}
}
