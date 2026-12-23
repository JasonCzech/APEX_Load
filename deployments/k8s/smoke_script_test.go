package k8s_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// smokeRequest is one call the smoke script made to the fake controller.
type smokeRequest struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

// smokeController stands in for the controller API the smoke script drives.
// Each GET of the run answers with the next entry of polls; the last entry
// repeats.
type smokeController struct {
	t      *testing.T
	server *httptest.Server

	mu           sync.Mutex
	requests     []smokeRequest
	polls        []smokePoll
	pollIndex    int
	scriptStatus int
	scriptBody   string
	testBody     string
}

// smokePoll is one answer to a status poll. transactions and errors are the
// latest-interval counters; cumulative adds the run totals, and groups the
// per-group run transactions. raw, when set, is sent as the whole body.
type smokePoll struct {
	code            int
	status          string
	transactions    int
	errors          int
	cumulative      bool
	runTransactions int
	runErrors       int
	groups          map[string]int
	raw             string
}

func newSmokeController(t *testing.T, polls ...smokePoll) *smokeController {
	t.Helper()
	controller := &smokeController{t: t, polls: polls, scriptStatus: http.StatusCreated}
	controller.server = httptest.NewServer(http.HandlerFunc(controller.serve))
	t.Cleanup(controller.server.Close)
	return controller
}

func (c *smokeController) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = append(c.requests, smokeRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/scripts":
		w.WriteHeader(c.scriptStatus)
		if c.scriptStatus >= 300 {
			_, _ = io.WriteString(w, `{"error":"authentication required"}`)
			return
		}
		if c.scriptBody != "" {
			_, _ = io.WriteString(w, c.scriptBody)
			return
		}
		_, _ = io.WriteString(w, `{"id":"script-1"}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests":
		w.WriteHeader(http.StatusCreated)
		if c.testBody != "" {
			_, _ = io.WriteString(w, c.testBody)
			return
		}
		_, _ = io.WriteString(w, `{"id":"test-1","status":"PENDING"}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests/test-1/start":
		_, _ = io.WriteString(w, `{"status":"starting","test_id":"test-1"}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tests/test-1":
		poll := c.polls[c.pollIndex]
		if c.pollIndex < len(c.polls)-1 {
			c.pollIndex++
		}
		if poll.code != 0 && poll.code != http.StatusOK {
			w.WriteHeader(poll.code)
			_, _ = io.WriteString(w, `{"error":"not the execution leader"}`)
			return
		}
		if poll.raw != "" {
			_, _ = io.WriteString(w, poll.raw)
			return
		}
		metrics := map[string]any{
			"total_transactions": poll.transactions,
			"total_errors":       poll.errors,
		}
		if poll.cumulative {
			metrics["run_total_transactions"] = poll.runTransactions
			metrics["run_total_errors"] = poll.runErrors
		}
		if poll.groups != nil {
			groups := map[string]any{}
			for name, transactions := range poll.groups {
				groups[name] = map[string]any{"name": name, "run_transactions": transactions}
			}
			metrics["groups"] = groups
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":           "test-1",
			"status":       poll.status,
			"live_metrics": metrics,
		})
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"API endpoint not found"}`)
	}
}

// answerCreatesWith overrides the answers to the script upload and the test
// creation; a zero status or empty body keeps the default.
func (c *smokeController) answerCreatesWith(scriptStatus int, scriptBody, testBody string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if scriptStatus != 0 {
		c.scriptStatus = scriptStatus
	}
	c.scriptBody = scriptBody
	c.testBody = testBody
}

func (c *smokeController) recorded() []smokeRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]smokeRequest(nil), c.requests...)
}

func (c *smokeController) find(method, path string) (smokeRequest, bool) {
	for _, request := range c.recorded() {
		if request.Method == method && request.Path == path {
			return request, true
		}
	}
	return smokeRequest{}, false
}

// smokeCommand prepares deployments/k8s/smoke-test.sh to run against the fake
// controller, with its own home and temporary directories. It returns the
// command, its output buffers and the temporary directory.
func smokeCommand(t *testing.T, ctx context.Context, controller *smokeController, env map[string]string, args ...string) (*exec.Cmd, *bytes.Buffer, *bytes.Buffer, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the smoke script is a POSIX shell script")
	}
	for _, tool := range []string{"sh", "curl", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	script, err := filepath.Abs("smoke-test.sh")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, "sh", append([]string{script}, args...)...)
	// Run from an unrelated directory: the default script file must not
	// depend on the caller standing in the repository root.
	command.Dir = t.TempDir()
	home := t.TempDir()
	scratch := t.TempDir()
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "APEXLOAD_") || strings.HasSuffix(upper, "_PROXY") ||
			upper == "HOME" || upper == "CURL_HOME" || upper == "TMPDIR" {
			continue
		}
		command.Env = append(command.Env, entry)
	}
	command.Env = append(command.Env,
		"HOME="+home,
		"CURL_HOME="+home,
		"TMPDIR="+scratch,
		"APEXLOAD_CONTROLLER_URL="+controller.server.URL,
		"APEXLOAD_SMOKE_POLL_INTERVAL=0.05",
	)
	for name, value := range env {
		command.Env = append(command.Env, name+"="+value)
	}
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	return command, &stdout, &stderr, scratch
}

// requireNoSmokeLeftovers fails when the script left its private working
// directory, which holds the credential headers, behind.
func requireNoSmokeLeftovers(t *testing.T, scratch string) {
	t.Helper()
	entries, err := os.ReadDir(scratch)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		t.Fatalf("the smoke script left %s behind in its temporary directory", entry.Name())
	}
}

// runSmokeScript runs the smoke script to its end and returns its exit code,
// stdout and stderr.
func runSmokeScript(t *testing.T, controller *smokeController, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command, stdout, stderr, scratch := smokeCommand(t, ctx, controller, env, args...)
	err := command.Run()
	if ctx.Err() != nil {
		t.Fatalf("the smoke script did not finish within a minute\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
	code := 0
	if err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("run smoke script: %v", err)
		}
		code = exit.ExitCode()
	}
	requireNoSmokeLeftovers(t, scratch)
	return code, stdout.String(), stderr.String()
}

func TestSmokeScriptPassesWhenTheRunCompletesWithTransactions(t *testing.T) {
	controller := newSmokeController(t,
		smokePoll{status: "RUNNING"},
		smokePoll{status: "RUNNING", transactions: 3},
		smokePoll{status: "COMPLETE", transactions: 6},
	)
	code, stdout, stderr := runSmokeScript(t, controller, nil)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "smoke_test=passed state=COMPLETE transactions=6 errors=0") {
		t.Fatalf("stdout lacks the pass line:\n%s", stdout)
	}
	for _, request := range controller.recorded() {
		if strings.HasSuffix(request.Path, "/stop") || strings.HasSuffix(request.Path, "/abort") {
			t.Fatalf("the script must let the run end on its own, but called %s %s", request.Method, request.Path)
		}
	}

	upload, ok := controller.find(http.MethodPost, "/api/v1/scripts")
	if !ok {
		t.Fatal("no script upload recorded")
	}
	var script struct {
		ProjectID *string `json:"project_id"`
		Script    struct {
			Config struct {
				BaseURL string `json:"base_url"`
			} `json:"config"`
		} `json:"script"`
	}
	if err := json.Unmarshal(upload.Body, &script); err != nil {
		t.Fatalf("script upload is not JSON: %v\n%s", err, upload.Body)
	}
	if script.Script.Config.BaseURL != "https://httpbin.org" || script.ProjectID != nil {
		t.Fatalf("default upload changed the example script: %s", upload.Body)
	}
	if upload.Header.Get("Authorization") != "" || upload.Header.Get("X-APEXLoad-API-Key") != "" {
		t.Fatalf("credentials sent without being configured: %v", upload.Header)
	}

	create, ok := controller.find(http.MethodPost, "/api/v1/tests")
	if !ok {
		t.Fatal("no test creation recorded")
	}
	var test struct {
		Name     string `json:"name"`
		Duration string `json:"duration"`
		Groups   []struct {
			ScriptID string `json:"script_id"`
			VUsers   int    `json:"vusers"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(create.Body, &test); err != nil {
		t.Fatalf("test creation is not JSON: %v\n%s", err, create.Body)
	}
	if test.Duration != "20s" || len(test.Groups) != 2 || test.Groups[0].ScriptID != "script-1" || test.Groups[1].VUsers != 1 {
		t.Fatalf("unexpected test payload: %s", create.Body)
	}
}

func TestSmokeScriptPointsTheDefaultScriptAtTheTargetURL(t *testing.T) {
	controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 4})
	code, stdout, stderr := runSmokeScript(t, controller, map[string]string{
		"APEXLOAD_SMOKE_TARGET_URL":    "https://health.corp.test:8443/healthz?probe=1",
		"APEXLOAD_SMOKE_EXPECT_STATUS": "204",
		"APEXLOAD_SMOKE_PROJECT_ID":    "project-7",
		"APEXLOAD_BEARER_TOKEN":        "token-value",
		"APEXLOAD_API_KEY":             "key-value",
	})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "target=https://health.corp.test:8443\n") {
		t.Fatalf("stdout does not name the target host:\n%s", stdout)
	}
	if strings.Contains(stdout+stderr, "token-value") || strings.Contains(stdout+stderr, "key-value") {
		t.Fatalf("credentials leaked into the output:\n%s\n%s", stdout, stderr)
	}

	upload, _ := controller.find(http.MethodPost, "/api/v1/scripts")
	var script struct {
		ProjectID string `json:"project_id"`
		Script    struct {
			Config struct {
				BaseURL string `json:"base_url"`
			} `json:"config"`
			Actions []struct {
				Target     string `json:"target"`
				Assertions []struct {
					Type     string `json:"type"`
					Expected any    `json:"expected"`
					Max      any    `json:"max"`
				} `json:"assertions"`
			} `json:"actions"`
		} `json:"script"`
	}
	if err := json.Unmarshal(upload.Body, &script); err != nil {
		t.Fatalf("script upload is not JSON: %v\n%s", err, upload.Body)
	}
	if script.ProjectID != "project-7" || script.Script.Config.BaseURL != "https://health.corp.test:8443" {
		t.Fatalf("project or base URL not applied: %s", upload.Body)
	}
	if len(script.Script.Actions) != 1 || script.Script.Actions[0].Target != "/healthz?probe=1" {
		t.Fatalf("action target not applied: %s", upload.Body)
	}
	var sawStatus, sawResponseTime bool
	for _, assertion := range script.Script.Actions[0].Assertions {
		switch assertion.Type {
		case "status_code":
			sawStatus = assertion.Expected == float64(204)
		case "response_time_ms":
			sawResponseTime = assertion.Max == float64(5000)
		}
	}
	if !sawStatus || !sawResponseTime {
		t.Fatalf("assertions = %+v, want status 204 and the response time limit kept", script.Script.Actions[0].Assertions)
	}

	for _, path := range []string{"/api/v1/scripts", "/api/v1/tests", "/api/v1/tests/test-1/start"} {
		request, ok := controller.find(http.MethodPost, path)
		if !ok {
			t.Fatalf("no POST %s recorded", path)
		}
		if request.Header.Get("Authorization") != "Bearer token-value" || request.Header.Get("X-APEXLoad-API-Key") != "key-value" {
			t.Fatalf("POST %s lacks the credentials: %v", path, request.Header)
		}
	}
	poll, _ := controller.find(http.MethodGet, "/api/v1/tests/test-1")
	if poll.Header.Get("Authorization") != "Bearer token-value" {
		t.Fatalf("status poll lacks the bearer token: %v", poll.Header)
	}
	create, _ := controller.find(http.MethodPost, "/api/v1/tests")
	if !strings.Contains(string(create.Body), `"project_id": "project-7"`) {
		t.Fatalf("test payload lacks the project: %s", create.Body)
	}
}

func TestSmokeScriptTargetURLWithoutPathRequestsTheRoot(t *testing.T) {
	controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 2})
	code, stdout, stderr := runSmokeScript(t, controller, map[string]string{
		"APEXLOAD_SMOKE_TARGET_URL": "http://10.20.30.40:8080",
	})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	upload, _ := controller.find(http.MethodPost, "/api/v1/scripts")
	if !strings.Contains(string(upload.Body), `"base_url": "http://10.20.30.40:8080"`) || !strings.Contains(string(upload.Body), `"target": "/"`) {
		t.Fatalf("bare target URL not applied: %s", upload.Body)
	}
}

func TestSmokeScriptFailures(t *testing.T) {
	scriptFile := filepath.Join(t.TempDir(), "own-script.json")
	if err := os.WriteFile(scriptFile, []byte(`{"name":"Own","protocol":"http","config":{"base_url":"http://own.test"},"actions":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	notAScript := filepath.Join(t.TempDir(), "not-a-script.json")
	if err := os.WriteFile(notAScript, []byte(`[1]`), 0o600); err != nil {
		t.Fatal(err)
	}
	notAWrapper := filepath.Join(t.TempDir(), "not-a-wrapper.json")
	if err := os.WriteFile(notAWrapper, []byte(`{"script":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name         string
		polls        []smokePoll
		scriptStatus int
		scriptBody   string
		testBody     string
		env          map[string]string
		args         []string
		wantStderr   []string
		wantNoUpload bool
	}{
		{
			name: "the first group recorded nothing",
			polls: []smokePoll{
				{status: "COMPLETE", cumulative: true, runTransactions: 59, groups: map[string]int{"generator-a": 0, "generator-b": 59}},
			},
			wantStderr: []string{"group generator-a recorded no transactions while the run as a whole recorded 59"},
		},
		{
			name: "one group is missing from the report",
			polls: []smokePoll{
				{status: "COMPLETE", cumulative: true, runTransactions: 59, groups: map[string]int{"generator-a": 59}},
			},
			wantStderr: []string{"group generator-b recorded no transactions"},
		},
		{
			name:       "login page answers the test creation",
			polls:      []smokePoll{{status: "COMPLETE", transactions: 5}},
			testBody:   "<html>Sign in</html>",
			wantStderr: []string{"without a test id", "login or proxy page"},
		},
		{
			name:         "target URL whose password holds a slash",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_SMOKE_TARGET_URL": "https://user:secret-pw/x@health.corp.test/healthz"},
			wantStderr:   []string{"APEXLOAD_SMOKE_TARGET_URL has a port that is not a number"},
			wantNoUpload: true,
		},
		{
			name:         "target URL whose password starts with digits and a slash",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_SMOKE_TARGET_URL": "https://user:12345/secret-pw@health.corp.test/healthz"},
			wantStderr:   []string{"APEXLOAD_SMOKE_TARGET_URL must not contain a user name or password"},
			wantNoUpload: true,
		},
		{
			name:         "controller URL whose password starts with digits and a slash",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_CONTROLLER_URL": "http://admin:12/secret-pw@controller.corp.test"},
			wantStderr:   []string{"APEXLOAD_CONTROLLER_URL must not contain a user name or password"},
			wantNoUpload: true,
		},
		{
			name:         "controller URL that is not HTTP",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_CONTROLLER_URL": "ftp://controller.corp.test"},
			wantStderr:   []string{"APEXLOAD_CONTROLLER_URL must start with http:// or https://"},
			wantNoUpload: true,
		},
		{
			name:         "target URL with white space",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_SMOKE_TARGET_URL": "https://health.corp.test/healthz "},
			wantStderr:   []string{"APEXLOAD_SMOKE_TARGET_URL must not contain white space"},
			wantNoUpload: true,
		},
		{
			name:         "token with a carriage return",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_API_KEY": "secret-token\rX-Injected: 1"},
			wantStderr:   []string{"APEXLOAD_API_KEY must not contain line breaks"},
			wantNoUpload: true,
		},
		{
			name:         "threshold too large to compare",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_SMOKE_MIN_TRANSACTIONS": "99999999999999999999"},
			wantStderr:   []string{"APEXLOAD_SMOKE_MIN_TRANSACTIONS must be a whole number of at most nine digits"},
			wantNoUpload: true,
		},
		{
			name:         "script wrapper that holds no script",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			args:         []string{notAWrapper},
			wantStderr:   []string{"script file is not a JSON script object"},
			wantNoUpload: true,
		},
		{
			name: "errors seen before the counters reset",
			polls: []smokePoll{
				{status: "RUNNING", transactions: 5, errors: 3},
				{status: "COMPLETE"},
			},
			wantStderr: []string{"ended COMPLETE with 3 errors (allowed: 0)"},
		},
		{
			name: "run totals outrank the latest interval",
			polls: []smokePoll{
				{status: "COMPLETE", transactions: 4, cumulative: true, runTransactions: 40, runErrors: 6},
			},
			wantStderr: []string{"ended COMPLETE with 6 errors (allowed: 0) and 40 transactions"},
		},
		{
			name: "one group recorded nothing",
			polls: []smokePoll{
				{status: "COMPLETE", cumulative: true, runTransactions: 59, groups: map[string]int{"generator-a": 59, "generator-b": 0}},
			},
			wantStderr: []string{"group generator-b recorded no transactions while the run as a whole recorded 59"},
		},
		{
			name:       "status polls never return JSON",
			polls:      []smokePoll{{raw: "<html>Sign in</html>"}},
			env:        map[string]string{"APEXLOAD_SMOKE_MAX_POLLS": "2"},
			wantStderr: []string{"without run status JSON; retrying", "timed out"},
		},
		{
			name:       "login page answers the upload",
			polls:      []smokePoll{{status: "COMPLETE", transactions: 5}},
			scriptBody: "<html>Sign in</html>",
			wantStderr: []string{"without a script id", "Sign in", "login or proxy page"},
		},
		{
			name:         "target URL with credentials",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_SMOKE_TARGET_URL": "https://user:secret-pw@health.corp.test/healthz"},
			wantStderr:   []string{"APEXLOAD_SMOKE_TARGET_URL must not contain a user name or password"},
			wantNoUpload: true,
		},
		{
			name:         "expected status without a target URL",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_SMOKE_EXPECT_STATUS": "204"},
			wantStderr:   []string{"APEXLOAD_SMOKE_EXPECT_STATUS applies only with APEXLOAD_SMOKE_TARGET_URL"},
			wantNoUpload: true,
		},
		{
			name:         "token with a line break",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_BEARER_TOKEN": "secret-token\nX-Injected: 1"},
			wantStderr:   []string{"APEXLOAD_BEARER_TOKEN must not contain line breaks"},
			wantNoUpload: true,
		},
		{
			name:         "poll interval that is not a number",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_SMOKE_POLL_INTERVAL": "soon"},
			wantStderr:   []string{"APEXLOAD_SMOKE_POLL_INTERVAL must be a number of seconds"},
			wantNoUpload: true,
		},
		{
			name:         "script file that is not an object",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			args:         []string{notAScript},
			wantStderr:   []string{"script file is not a JSON script object"},
			wantNoUpload: true,
		},
		{
			name:       "complete with no transactions",
			polls:      []smokePoll{{status: "RUNNING"}, {status: "COMPLETE"}},
			wantStderr: []string{"ended COMPLETE with 0 transactions (need 2)", "https://httpbin.org", "APEXLOAD_SMOKE_TARGET_URL"},
		},
		{
			name:       "complete with errors",
			polls:      []smokePoll{{status: "COMPLETE", transactions: 9, errors: 3}},
			wantStderr: []string{"ended COMPLETE with 3 errors (allowed: 0)"},
		},
		{
			name:       "aborted",
			polls:      []smokePoll{{status: "RUNNING", transactions: 5}, {status: "ABORTED", transactions: 5}},
			wantStderr: []string{"the run ended ABORTED"},
		},
		{
			name:       "failed",
			polls:      []smokePoll{{status: "FAILED"}},
			wantStderr: []string{"the run ended FAILED"},
		},
		{
			name:       "never ends",
			polls:      []smokePoll{{status: "RUNNING", transactions: 5}},
			env:        map[string]string{"APEXLOAD_SMOKE_TIMEOUT": "1"},
			wantStderr: []string{"timed out", "last state: RUNNING", "/api/v1/tests/test-1/abort"},
		},
		{
			name:       "legacy poll limit",
			polls:      []smokePoll{{status: "RUNNING"}},
			env:        map[string]string{"APEXLOAD_SMOKE_MAX_POLLS": "2"},
			wantStderr: []string{"timed out"},
		},
		{
			name:         "controller refuses the upload",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			scriptStatus: http.StatusUnauthorized,
			wantStderr:   []string{"POST /api/v1/scripts returned HTTP 401", "authentication required", "APEXLOAD_BEARER_TOKEN"},
		},
		{
			name:         "target URL with own script file",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_SMOKE_TARGET_URL": "https://health.corp.test"},
			args:         []string{scriptFile},
			wantStderr:   []string{"set the target in that file"},
			wantNoUpload: true,
		},
		{
			name:         "target URL without a scheme",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_SMOKE_TARGET_URL": "health.corp.test/healthz"},
			wantStderr:   []string{"must start with http:// or https://"},
			wantNoUpload: true,
		},
		{
			name:         "non-numeric threshold",
			polls:        []smokePoll{{status: "COMPLETE", transactions: 5}},
			env:          map[string]string{"APEXLOAD_SMOKE_MIN_TRANSACTIONS": "two"},
			wantStderr:   []string{"APEXLOAD_SMOKE_MIN_TRANSACTIONS must be a whole number"},
			wantNoUpload: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			controller := newSmokeController(t, tc.polls...)
			controller.answerCreatesWith(tc.scriptStatus, tc.scriptBody, tc.testBody)
			code, stdout, stderr := runSmokeScript(t, controller, tc.env, tc.args...)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
			}
			if strings.Contains(stdout, "smoke_test=passed") {
				t.Fatalf("a failing run printed the pass line:\n%s", stdout)
			}
			for _, want := range tc.wantStderr {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr lacks %q:\n%s", want, stderr)
				}
			}
			for _, secret := range []string{"secret-pw", "secret-token"} {
				if strings.Contains(stdout+stderr, secret) {
					t.Fatalf("output repeats the credential %q:\n%s\n%s", secret, stdout, stderr)
				}
			}
			if _, uploaded := controller.find(http.MethodPost, "/api/v1/scripts"); uploaded && tc.wantNoUpload {
				t.Fatal("the script reached the controller before rejecting its settings")
			}
		})
	}
}

func TestSmokeScriptTolerances(t *testing.T) {
	t.Run("allowed errors", func(t *testing.T) {
		controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 9, errors: 3})
		code, stdout, stderr := runSmokeScript(t, controller, map[string]string{"APEXLOAD_SMOKE_MAX_ERRORS": "3"})
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	})
	t.Run("a failed status poll is retried", func(t *testing.T) {
		controller := newSmokeController(t,
			smokePoll{status: "RUNNING", transactions: 2},
			smokePoll{code: http.StatusServiceUnavailable},
			smokePoll{status: "COMPLETE", transactions: 4},
		)
		code, stdout, stderr := runSmokeScript(t, controller, nil)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		if !strings.Contains(stderr, "controller returned HTTP 503; retrying") {
			t.Fatalf("stderr does not report the retried poll:\n%s", stderr)
		}
	})
	t.Run("own script file is uploaded unchanged", func(t *testing.T) {
		scriptFile := filepath.Join(t.TempDir(), "own-script.json")
		if err := os.WriteFile(scriptFile, []byte(`{"name":"Own","protocol":"http","config":{"base_url":"http://own.test"},"actions":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 4})
		code, stdout, stderr := runSmokeScript(t, controller, nil, scriptFile)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		upload, _ := controller.find(http.MethodPost, "/api/v1/scripts")
		var got, want any
		if err := json.Unmarshal(upload.Body, &got); err != nil {
			t.Fatalf("script upload is not JSON: %v\n%s", err, upload.Body)
		}
		if err := json.Unmarshal([]byte(`{"script":{"name":"Own","protocol":"http","config":{"base_url":"http://own.test"},"actions":[]}}`), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("own script was changed or not wrapped: %s", upload.Body)
		}
	})
	t.Run("counters that reset on the last poll", func(t *testing.T) {
		controller := newSmokeController(t,
			smokePoll{status: "RUNNING", transactions: 5},
			smokePoll{status: "COMPLETE"},
		)
		code, stdout, stderr := runSmokeScript(t, controller, nil)
		if code != 0 || !strings.Contains(stdout, "smoke_test=passed state=COMPLETE transactions=5 errors=0") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	})
	t.Run("run totals and both groups", func(t *testing.T) {
		controller := newSmokeController(t,
			smokePoll{status: "COMPLETE", transactions: 1, cumulative: true, runTransactions: 118,
				groups: map[string]int{"generator-a": 59, "generator-b": 59}},
		)
		code, stdout, stderr := runSmokeScript(t, controller, nil)
		if code != 0 || !strings.Contains(stdout, "smoke_test=passed state=COMPLETE transactions=118 errors=0") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	})
	t.Run("group counts that reset on the last poll", func(t *testing.T) {
		controller := newSmokeController(t,
			smokePoll{status: "RUNNING", cumulative: true, runTransactions: 10, groups: map[string]int{"generator-a": 5, "generator-b": 5}},
			smokePoll{status: "COMPLETE", cumulative: true, groups: map[string]int{"generator-a": 0, "generator-b": 0}},
		)
		code, stdout, stderr := runSmokeScript(t, controller, nil)
		if code != 0 || !strings.Contains(stdout, "smoke_test=passed state=COMPLETE transactions=10 errors=0") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	})
	t.Run("no group counts reported", func(t *testing.T) {
		controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 4})
		code, stdout, stderr := runSmokeScript(t, controller, nil)
		if code != 0 || !strings.Contains(stderr, "no per-group counts, so only the run total was checked") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	})
	t.Run("counters that are not usable numbers", func(t *testing.T) {
		controller := newSmokeController(t, smokePoll{raw: `{"id":"test-1","status":"complete","live_metrics":{` +
			`"run_total_transactions":1e30,"run_total_errors":"many",` +
			`"groups":{"generator-a":{"run_transactions":1e30},"generator-b":{"run_transactions":7.9}}}}`})
		code, stdout, stderr := runSmokeScript(t, controller, nil)
		if code != 0 || !strings.Contains(stdout, "smoke_test=passed state=COMPLETE transactions=999999999 errors=0") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	})
	t.Run("IPv6 target URL without a port", func(t *testing.T) {
		controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 4})
		code, stdout, stderr := runSmokeScript(t, controller, map[string]string{
			"APEXLOAD_SMOKE_TARGET_URL": "http://[fd00::1]/healthz?email=a@b.test",
		})
		if code != 0 || !strings.Contains(stdout, "target=http://[fd00::1]\n") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		upload, _ := controller.find(http.MethodPost, "/api/v1/scripts")
		if !strings.Contains(string(upload.Body), `"target": "/healthz?email=a@b.test"`) {
			t.Fatalf("target path and query not kept: %s", upload.Body)
		}
	})
	t.Run("own script whose config is not an object is left to the controller", func(t *testing.T) {
		scriptFile := filepath.Join(t.TempDir(), "own-script.json")
		if err := os.WriteFile(scriptFile, []byte(`{"script":{"config":"x"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 4})
		code, stdout, stderr := runSmokeScript(t, controller, nil, scriptFile)
		if code != 0 || !strings.Contains(stdout, "target=the script target\n") || strings.Contains(stderr, "jq:") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	})
	t.Run("own script whose password holds a slash", func(t *testing.T) {
		scriptFile := filepath.Join(t.TempDir(), "own-script.json")
		if err := os.WriteFile(scriptFile, []byte(`{"name":"Own","protocol":"http","config":{"base_url":"https://svc:own/secret@app.test"},"actions":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		controller := newSmokeController(t, smokePoll{status: "COMPLETE"})
		code, stdout, stderr := runSmokeScript(t, controller, nil, scriptFile)
		if code != 1 || !strings.Contains(stdout, "target=the script target\n") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, "secret") {
			t.Fatalf("output repeats the script's password:\n%s\n%s", stdout, stderr)
		}
	})
	t.Run("own script with credentials in its URL", func(t *testing.T) {
		scriptFile := filepath.Join(t.TempDir(), "own-script.json")
		if err := os.WriteFile(scriptFile, []byte(`{"name":"Own","protocol":"http","config":{"base_url":"https://svc:own-secret@app.test"},"actions":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		controller := newSmokeController(t, smokePoll{status: "COMPLETE"})
		code, stdout, stderr := runSmokeScript(t, controller, nil, scriptFile)
		if code != 1 || !strings.Contains(stdout, "target=https://app.test\n") || !strings.Contains(stderr, "from https://app.test:") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, "own-secret") {
			t.Fatalf("output repeats the script's password:\n%s\n%s", stdout, stderr)
		}
	})
	t.Run("a status poll that is not JSON is retried", func(t *testing.T) {
		controller := newSmokeController(t,
			smokePoll{raw: "<html>Bad gateway</html>"},
			smokePoll{status: "COMPLETE", transactions: 4},
		)
		code, stdout, stderr := runSmokeScript(t, controller, nil)
		if code != 0 || !strings.Contains(stderr, "without run status JSON; retrying") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	})
	t.Run("a proxy in the environment is not used for a local controller", func(t *testing.T) {
		controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 4})
		// Nothing listens on port 9 of this machine: a request sent to the
		// proxy would fail.
		code, stdout, stderr := runSmokeScript(t, controller, map[string]string{
			"http_proxy": "http://127.0.0.1:9",
			"ALL_PROXY":  "http://127.0.0.1:9",
		})
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	})
	t.Run("localhost and IPv6 loopback controllers skip the proxy too", func(t *testing.T) {
		deadProxy := map[string]string{"http_proxy": "http://127.0.0.1:9", "ALL_PROXY": "http://127.0.0.1:9"}
		controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 4})
		env := map[string]string{"APEXLOAD_CONTROLLER_URL": strings.Replace(controller.server.URL, "127.0.0.1", "localhost", 1)}
		for name, value := range deadProxy {
			env[name] = value
		}
		if code, stdout, stderr := runSmokeScript(t, controller, env); code != 0 {
			t.Fatalf("localhost: exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}

		listener, err := net.Listen("tcp6", "[::1]:0")
		if err != nil {
			t.Skipf("no IPv6 loopback on this machine: %v", err)
		}
		v6 := &smokeController{t: t, polls: []smokePoll{{status: "COMPLETE", transactions: 4}}, scriptStatus: http.StatusCreated}
		v6.server = httptest.NewUnstartedServer(http.HandlerFunc(v6.serve))
		_ = v6.server.Listener.Close()
		v6.server.Listener = listener
		v6.server.Start()
		t.Cleanup(v6.server.Close)
		if !strings.HasPrefix(v6.server.URL, "http://[::1]:") {
			t.Fatalf("unexpected IPv6 server URL %q", v6.server.URL)
		}
		if code, stdout, stderr := runSmokeScript(t, v6, deadProxy); code != 0 {
			t.Fatalf("[::1]: exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
	})
	t.Run("credentials are trimmed", func(t *testing.T) {
		controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 4})
		code, stdout, stderr := runSmokeScript(t, controller, map[string]string{
			"APEXLOAD_BEARER_TOKEN": "  token-value \t",
			"APEXLOAD_API_KEY":      " key-value ",
		})
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		upload, _ := controller.find(http.MethodPost, "/api/v1/scripts")
		if upload.Header.Get("Authorization") != "Bearer token-value" || upload.Header.Get("X-APEXLoad-API-Key") != "key-value" {
			t.Fatalf("credentials were not trimmed: %q %q", upload.Header.Get("Authorization"), upload.Header.Get("X-APEXLoad-API-Key"))
		}
	})
	t.Run("controller URL with credentials is refused", func(t *testing.T) {
		controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 4})
		withUser := strings.Replace(controller.server.URL, "http://", "http://admin:secret-pw@", 1)
		code, stdout, stderr := runSmokeScript(t, controller, map[string]string{"APEXLOAD_CONTROLLER_URL": withUser})
		if code != 1 || !strings.Contains(stderr, "APEXLOAD_CONTROLLER_URL must not contain a user name or password") {
			t.Fatalf("exit code = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, "secret-pw") {
			t.Fatalf("output repeats the password:\n%s\n%s", stdout, stderr)
		}
		if len(controller.recorded()) != 0 {
			t.Fatal("the script called the controller before refusing its URL")
		}
	})
	t.Run("unreachable controller", func(t *testing.T) {
		controller := newSmokeController(t, smokePoll{status: "COMPLETE", transactions: 4})
		controller.server.Close()
		code, _, stderr := runSmokeScript(t, controller, nil)
		if code != 1 || !strings.Contains(stderr, "could not reach the controller") {
			t.Fatalf("exit code = %d, stderr:\n%s", code, stderr)
		}
	})
}

func TestSmokeScriptCleansUpWhenTheTerminalCloses(t *testing.T) {
	controller := newSmokeController(t, smokePoll{status: "RUNNING", transactions: 3})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command, stdout, stderr, scratch := smokeCommand(t, ctx, controller, map[string]string{
		"APEXLOAD_BEARER_TOKEN": "token-value",
	})
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, polled := controller.find(http.MethodGet, "/api/v1/tests/test-1"); polled {
			break
		}
		if time.Now().After(deadline) {
			_ = command.Process.Kill()
			t.Fatalf("the smoke script never polled the run\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := command.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	err := command.Wait()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 130 {
		t.Fatalf("after SIGHUP: err = %v, want exit code 130\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	requireNoSmokeLeftovers(t, scratch)
}
