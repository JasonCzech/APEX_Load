package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// A run on a simulator says so inside the JSON document, never beside it: a
// pipeline parses the whole of stdout.
func TestDeviceNotesStayInsideTheJSONOutput(t *testing.T) {
	const childArgs = "APEXLOAD_TEST_DEVICE_NOTES_ARGS"
	if raw := os.Getenv(childArgs); raw != "" {
		if err := json.Unmarshal([]byte(raw), &os.Args); err != nil {
			t.Fatal(err)
		}
		main()
		os.Exit(0)
	}
	const note = "Simulator, not iPad performance: Mobile VUser 1."
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/scripts":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"script-1"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"t1","status":"pending"}`)
		case r.URL.Path == "/api/v1/tests/t1/sla-status":
			_, _ = io.WriteString(w, `{"test_id":"t1","status":"COMPLETE","sla_evaluated":true,"device_notes":["`+note+`"]}`)
		case strings.HasPrefix(r.URL.Path, "/api/v1/tests/t1"):
			_, _ = io.WriteString(w, `{"id":"t1","status":"COMPLETE"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	script := writeTempScript(t, `{"name":"notes","protocol":"http","config":{"base_url":"https://example.com"},"goal_config":{"p95_latency_ms":5000},"actions":[{"name":"home","type":"request","method":"GET","target":"/"}]}`)
	for _, command := range [][]string{
		{"run", "--script", script, "--vusers", "1", "--duration", "1s", "--p95-latency-ms", "5000"},
		{"wait", "--test", "t1"},
		{"status", "--test", "t1"},
	} {
		for _, format := range []string{"json", "text"} {
			args, _ := json.Marshal(append(append([]string{"apexctl"}, command...), "--api", server.URL, "--format", format))
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDeviceNotesStayInsideTheJSONOutput$")
			cmd.Env = append(os.Environ(), childArgs+"="+string(args), "APEXLOAD_API_KEY=", "APEXLOAD_BEARER_TOKEN=", "APEXLOAD_ENV=")
			var stderr strings.Builder
			cmd.Stderr = &stderr
			stdout, err := cmd.Output()
			if err != nil {
				t.Errorf("%s %s: %v\n%s%s", command[0], format, err, stdout, stderr.String())
				continue
			}
			if format == "text" {
				if !strings.Contains(string(stdout), note) {
					t.Errorf("%s: the text output lacks the note:\n%s", command[0], stdout)
				}
				continue
			}
			var out struct {
				DeviceNotes []string `json:"device_notes"`
			}
			if err := json.Unmarshal(stdout, &out); err != nil || !slices.Equal(out.DeviceNotes, []string{note}) {
				t.Errorf("%s: %v: %q in\n%s", command[0], err, out.DeviceNotes, stdout)
			}
		}
	}
}
