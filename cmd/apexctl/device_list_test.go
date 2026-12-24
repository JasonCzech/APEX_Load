package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func deviceListScriptJSON(serverURL string, devices ...string) string {
	list := ""
	if len(devices) > 0 {
		names, _ := json.Marshal(devices)
		list = `,"devices":[{"name":` + strings.ReplaceAll(strings.Trim(string(names), "[]"), ",", `},{"name":`) + `}]`
	}
	return `{"name":"phones","protocol":"appium","config":{"appium":{"server_url":"` + serverURL + `","capabilities":{"platformName":"Android"}` + list + `}},"actions":[{"name":"look","type":"appium_screenshot"}]}`
}

// fakeAppiumServer opens a session for whoever asks and counts them.
func fakeAppiumServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	sessions := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/session" {
			_, _ = fmt.Fprintf(w, `{"value":{"sessionId":"s%d","capabilities":{"platformName":"Android"}}}`, sessions.Add(1))
			return
		}
		_, _ = io.WriteString(w, `{"value":""}`)
	}))
	t.Cleanup(server.Close)
	return server.URL, sessions
}

func TestRunCountsTheScriptsDevices(t *testing.T) {
	const childArgs = "APEXLOAD_TEST_RUN_DEVICE_LIST_ARGS"
	if raw := os.Getenv(childArgs); raw != "" {
		var args []string
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			t.Fatalf("child args: %v", err)
		}
		os.Args = append([]string{"apexctl", "run"}, args...)
		runTest()
		return
	}
	run := func(args ...string) string {
		raw, _ := json.Marshal(append(args, "--duration", "1s"))
		cmd := exec.Command(os.Args[0], "-test.run=^TestRunCountsTheScriptsDevices$")
		cmd.Env = append(os.Environ(), childArgs+"="+string(raw), "APEXLOAD_API=", "APEXLOAD_API_KEY=key", "APEXLOAD_BEARER_TOKEN=")
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	hub, sessions := fakeAppiumServer(t)
	listed := writeTempScript(t, deviceListScriptJSON(hub, "Pixel 8", "Galaxy S24", "Pixel 9"))
	if out := run("--script", listed); !strings.Contains(out, "VUsers:   3\n") || sessions.Load() != 3 {
		t.Fatalf("local run opened %d sessions, want one per device:\n%s", sessions.Load(), out)
	}
	if out := run("--script", writeTempScript(t, deviceListScriptJSON(hub))); !strings.Contains(out, "VUsers:   10\n") {
		t.Fatalf("a script without a list no longer runs the default:\n%s", out)
	}

	bodies := make(chan map[string]json.RawMessage, 1)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/scripts"):
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"phones"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests":
			var body map[string]json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&body)
			bodies <- body
			http.Error(w, "enough seen", http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer controller.Close()
	for _, tc := range []struct {
		flags []string
		want  string
	}{{nil, ""}, {[]string{"--vusers", "10"}, "10"}, {[]string{"-v", "2"}, "2"}} {
		out := run(append([]string{"--api", controller.URL, "--script", listed}, tc.flags...)...)
		select {
		case body := <-bodies:
			if got := string(body["vusers"]); got != tc.want {
				t.Fatalf("%q: the request says vusers %q, want %q", tc.flags, got, tc.want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%q: no run was created:\n%s", tc.flags, out)
		}
	}
}

func TestDeviceGroupInGoalRunWithSLAOnly(t *testing.T) {
	t.Setenv("APEXLOAD_ALLOW_INSECURE_HTTP", "true")
	hub, sessions := fakeAppiumServer(t)
	path := filepath.Join(t.TempDir(), "phones.json")
	if err := os.WriteFile(path, []byte(deviceListScriptJSON(hub, "Pixel 8", "Galaxy S24", "Pixel 9")), 0o600); err != nil {
		t.Fatal(err)
	}
	parse := func(mode string, flags ...string) ciArgs {
		args, err := parseCIArgs(append([]string{"--execution-mode", mode, "--script-path", path, "--duration", "1s", "--p95-latency-ms", "5000", "--controller-url", "http://controller.test", "--project-id", "p"}, flags...))
		if err != nil {
			t.Fatal(err)
		}
		args.requireResults = false
		return args
	}
	if result, err := executeLocalCI(t.Context(), parse("local", "--publish-check=false"), nil); sessions.Load() != 3 {
		t.Fatalf("local CI opened %d sessions, want one per device: %#v, %v", sessions.Load(), result, err)
	}

	var requested atomic.Int32
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/ci/runs" {
			var request CIRunRequest
			_ = json.NewDecoder(r.Body).Decode(&request)
			requested.Store(int32(request.Execution.VUsers))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"schema_version":1,"test_id":"test-1","status":"COMPLETE","outcome":"passed"}`)
	}))
	defer controller.Close()
	for _, tc := range []struct {
		flags []string
		want  int32
	}{{nil, 3}, {[]string{"--vusers", "10"}, 10}} {
		args := parse("controller", tc.flags...)
		args.controllerURL, args.authMode, args.apiKey, args.publishCheck = controller.URL, "api-key", "key-1", false
		if _, err := executeControllerCI(t.Context(), args, nil); err != nil {
			t.Fatal(err)
		}
		if requested.Load() != tc.want {
			t.Fatalf("%q: controller CI asked for %d VUsers, want %d", tc.flags, requested.Load(), tc.want)
		}
	}
}
