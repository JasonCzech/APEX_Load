package scripts_test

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
	"sync"
	"testing"
)

// deviceGatesHarness runs the device gates script of docs/CICD_INTEGRATION.md
// against a stand-in for the controller that holds one scenario.
type deviceGatesHarness struct {
	t        *testing.T
	dir      string
	url      string
	scenario map[string]any
	// putStatus is what a PUT answers with instead of 200, as a proxy in front
	// of the controller does; putLost drops the change too.
	putStatus int
	putLost   bool
	// shell runs the script instead of sh.
	shell string
	// mu orders the stand-in controller's handler with the test: the handler
	// holds it, and exec takes it before and after each run of the script.
	mu sync.Mutex
}

func newDeviceGatesHarness(t *testing.T, groups ...string) *deviceGatesHarness {
	t.Helper()
	for _, tool := range []string{"sh", "curl", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("the device gates script needs %s", tool)
		}
	}
	guide, err := os.ReadFile("../docs/CICD_INTEGRATION.md")
	if err != nil {
		t.Fatal(err)
	}
	const start = "```sh\n#!/bin/sh\n# Writes the device gates into a scenario."
	_, script, found := strings.Cut(string(guide), start)
	script, _, closed := strings.Cut(script, "\n```\n")
	if !found || !closed {
		t.Fatal("docs/CICD_INTEGRATION.md has no device gates script")
	}
	h := &deviceGatesHarness{t: t, dir: t.TempDir(), scenario: map[string]any{"name": "s", "goal_config": map[string]any{}}}
	h.setGroups(groups...)
	script = strings.TrimPrefix(start, "```sh\n") + script + "\n"
	if err := os.WriteFile(filepath.Join(h.dir, "gates.sh"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if r.URL.Path != "/api/v1/scenarios/sc1" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", `"1"`)
		if r.Method == http.MethodPut {
			body, err := io.ReadAll(r.Body)
			next := map[string]any{}
			if err != nil || r.Header.Get("If-Match") != `"1"` || json.Unmarshal(body, &next) != nil {
				http.Error(w, "bad PUT", http.StatusBadRequest)
				return
			}
			if !h.putLost {
				h.scenario = next
			}
			if h.putStatus != 0 {
				http.Error(w, "from the proxy", h.putStatus)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"authoring_projection": map[string]any{"scenario": h.scenario}})
	}))
	t.Cleanup(server.Close)
	h.url = server.URL
	return h
}

func (h *deviceGatesHarness) setGroups(names ...string) {
	groups := []any{}
	for _, name := range names {
		groups = append(groups, map[string]any{"name": name})
	}
	h.scenario["groups"] = groups
}

func (h *deviceGatesHarness) run(args ...string) string {
	h.t.Helper()
	out, err := h.exec(args...)
	if err != nil {
		h.t.Fatalf("gates.sh %q: %v\n%s", args, err, out)
	}
	return out
}

func (h *deviceGatesHarness) exec(args ...string) (string, error) {
	shell := h.shell
	if shell == "" {
		shell = "sh"
	}
	cmd := exec.Command(shell, append([]string{"gates.sh"}, args...)...)
	cmd.Dir = h.dir
	cmd.Env = append(os.Environ(), "APEXLOAD_API="+h.url, "APEXLOAD_API_KEY=test", "APEXLOAD_SCENARIO_ID=sc1",
		"APEXLOAD_GATES_STATE=", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
	h.mu.Lock()
	h.mu.Unlock() //nolint:staticcheck // only orders the test's writes before the handler
	out, err := cmd.CombinedOutput()
	h.mu.Lock()
	h.mu.Unlock() //nolint:staticcheck // only orders the handler's writes before the test
	return string(out), err
}

func (h *deviceGatesHarness) rules() []any {
	rules, _ := h.scenario["goal_config"].(map[string]any)["transaction_rules"].([]any)
	return rules
}

func (h *deviceGatesHarness) addRule(rule map[string]any) {
	h.scenario["goal_config"].(map[string]any)["transaction_rules"] = append(h.rules(), rule)
}

// has reports a rule for the group and transaction, with any metric when
// metric is empty.
func (h *deviceGatesHarness) has(group, transaction, metric string) bool {
	for _, item := range h.rules() {
		rule := item.(map[string]any)
		if fmt.Sprint(rule["group"]) == group && rule["transaction"] == transaction && (metric == "" || rule["metric"] == metric) {
			return true
		}
	}
	return false
}

func TestDeviceGatesScriptDropsItsRulesForARenamedStep(t *testing.T) {
	h := newDeviceGatesHarness(t, "iPad", "API")
	h.run("iPad", "Launch app", "1500", "20", "Open the order")
	out := h.run("iPad", "Launch app", "1500", "20", "Open order")
	if h.has("iPad", "Open the order", "") || !h.has("iPad", "Open order", "minimum_count") || len(h.rules()) != 6 {
		t.Fatalf("rules after a renamed step: %v", h.rules())
	}
	if !strings.Contains(out, "removed: Open the order: minimum_count gte 20\n") {
		t.Fatalf("the script does not say what it removed:\n%s", out)
	}
}

// The minimum_count of a group that is gone finds 0 and fails every build.
func TestDeviceGatesScriptDropsItsRulesForARenamedGroup(t *testing.T) {
	h := newDeviceGatesHarness(t, "iPad", "Phone", "API")
	h.run("Phone", "Launch app", "2000", "10", "Tap")
	h.run("iPad", "Launch app", "1500", "20", "Open the order")
	// Rules the script did not write stay, also those for the old name.
	h.addRule(map[string]any{"transaction": "Open the order", "group": "iPad", "metric": "error_rate_pct", "comparator": "lte", "threshold": 1})
	h.addRule(map[string]any{"transaction": "Login", "metric": "error_count", "comparator": "lte", "threshold": 0})
	h.setGroups("iPad Air", "Phone", "API")

	out := h.run("iPad Air", "Launch app", "1500", "20", "Open the order")
	for _, transaction := range []string{"Launch app", "session renewal"} {
		if h.has("iPad", transaction, "") {
			t.Fatalf("the old group still has a rule for %q: %v", transaction, h.rules())
		}
	}
	if h.has("iPad", "Open the order", "minimum_count") || !h.has("iPad Air", "Open the order", "minimum_count") ||
		!h.has("iPad", "Open the order", "error_rate_pct") || !h.has("<nil>", "Login", "error_count") ||
		!h.has("Phone", "Tap", "minimum_count") || len(h.rules()) != 14 {
		t.Fatalf("rules after a renamed group: %v", h.rules())
	}
	for _, line := range []string{
		"removed: Open the order: minimum_count gte 20 (the scenario has no group iPad)\n",
		"left as it is: Open the order: error_rate_pct lte 1 (the scenario has no group iPad)\n",
		"The scenario has no group iPad, so its gates are gone.",
	} {
		if !strings.Contains(out, line) {
			t.Fatalf("the script does not say %q:\n%s", line, out)
		}
	}
	if strings.Contains(out, "Login") || strings.Contains(out, "Tap") {
		t.Fatalf("the script lists rules of other groups:\n%s", out)
	}

	// The state file dropped the old group too: a rule written by hand for a
	// new group of that name is not taken for the script's own.
	state, err := os.ReadFile(filepath.Join(h.dir, "apexload-device-gates.sc1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(state), `"iPad"`) || !strings.Contains(string(state), `"Phone"`) {
		t.Fatalf("state after a renamed group: %s", state)
	}
	h.run("iPad Air", "Launch app", "1500", "20", "Open the order")
	if len(h.rules()) != 14 {
		t.Fatalf("an identical run changed the rules: %v", h.rules())
	}
}

// A proxy can answer 502 after the controller saved the rules. The script must
// still know them as its own, or they stay behind after a later rename.
func TestDeviceGatesScriptKeepsItsRulesAfterAProxyError(t *testing.T) {
	for _, lostToo := range []bool{false, true} {
		t.Run(fmt.Sprintf("second change lost %v", lostToo), func(t *testing.T) {
			h := newDeviceGatesHarness(t, "iPad", "API")
			h.putStatus = http.StatusBadGateway
			out, err := h.exec("iPad", "Launch app", "1500", "20", "Open the order")
			if err == nil || !strings.Contains(out, "HTTP 502") {
				t.Fatalf("a 502 is not reported: %v\n%s", err, out)
			}
			if lostToo {
				// The next change does not arrive: the first one's rules are
				// still in the scenario.
				h.putLost = true
				if out, err := h.exec("iPad", "Launch app", "1500", "20", "Open order"); err == nil {
					t.Fatalf("a 502 is not reported:\n%s", out)
				}
				h.putLost = false
			}
			h.putStatus = 0
			if !lostToo {
				h.run("iPad", "Launch app", "1500", "20", "Open the order")
			}
			h.setGroups("iPad Air", "API")
			h.run("iPad Air", "Launch app", "1500", "20", "Open the order")
			if h.has("iPad", "Open the order", "") || !h.has("iPad Air", "Open the order", "minimum_count") || len(h.rules()) != 6 {
				t.Fatalf("rules after a proxy error and a renamed group: %v", h.rules())
			}
			if _, err := os.Stat(filepath.Join(h.dir, "apexload-device-gates.sc1.json.next")); !os.IsNotExist(err) {
				t.Fatalf("the pending file is still there: %v", err)
			}
		})
	}
}

// The run that removed the rules of a renamed group ended with a proxy's 502
// and could not say so: the next run must, though the rules are gone by then.
func TestDeviceGatesScriptNamesAGoneGroupAfterAProxyError(t *testing.T) {
	h := newDeviceGatesHarness(t, "iPad", "Phone")
	h.run("iPad", "Launch app", "1500", "20", "Open the order")
	h.setGroups("iPad Air", "Phone")
	h.putStatus = http.StatusBadGateway
	if out, err := h.exec("Phone", "Launch app", "2000", "10", "Tap"); err == nil || !strings.Contains(out, "HTTP 502") {
		t.Fatalf("a 502 is not reported: %v\n%s", err, out)
	}
	if h.has("iPad", "Open the order", "") {
		t.Fatalf("the stand-in did not save the change: %v", h.rules())
	}
	h.putStatus = 0
	const note = "The scenario has no group iPad, so its gates are gone."
	if out := h.run("Phone", "Launch app", "2000", "10", "Tap"); !strings.Contains(out, note) {
		t.Fatalf("the script does not say %q:\n%s", note, out)
	}
	if out := h.run("Phone", "Launch app", "2000", "10", "Tap"); strings.Contains(out, note) {
		t.Fatalf("the script says it again after a saved run:\n%s", out)
	}
}

// A mistyped group name, or the old one after a rename, would get rules that
// fail every build while the real group has none.
func TestDeviceGatesScriptRefusesAGroupTheScenarioLacks(t *testing.T) {
	for _, shell := range []string{"sh", "bash", "dash"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("no %s", shell)
			}
			h := newDeviceGatesHarness(t, "iPad", "API")
			h.shell = shell
			h.run("iPad", "Launch app", "1500", "20", "Open the order")
			statePath := filepath.Join(h.dir, "apexload-device-gates.sc1.json")
			before, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			h.setGroups("iPad Air", "API")

			for _, group := range []string{"iPad", "ipad air", ""} {
				out, err := h.exec(group, "Launch app", "1500", "20", "Open the order")
				if err == nil || !strings.Contains(out, "The scenario has no group "+group+", so nothing was changed. Its groups:\niPad Air\nAPI\n") {
					t.Fatalf("group %q is not refused: %v\n%s", group, err, out)
				}
				if len(h.rules()) != 6 || !h.has("iPad", "Open the order", "minimum_count") {
					t.Fatalf("the refused run changed the rules: %v", h.rules())
				}
				after, err := os.ReadFile(statePath)
				if err != nil || string(after) != string(before) {
					t.Fatalf("the refused run changed the state file: %v\n%s", err, after)
				}
				if _, err := os.Stat(statePath + ".next"); !os.IsNotExist(err) {
					t.Fatalf("the refused run left a pending file: %v", err)
				}
			}

			h.run("iPad Air", "Launch app", "1500", "20", "Open the order")
			if h.has("iPad", "Open the order", "") || !h.has("iPad Air", "Open the order", "minimum_count") || len(h.rules()) != 6 {
				t.Fatalf("rules after the run with the right name: %v", h.rules())
			}
		})
	}
}

// A scenario saved through the API can have groups without a name. A run names
// them after their script, but the script here goes by the scenario's names.
func TestDeviceGatesScriptNamesGroupsWithoutAName(t *testing.T) {
	for _, shell := range []string{"sh", "bash", "dash"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("no %s", shell)
			}
			h := newDeviceGatesHarness(t)
			h.shell = shell
			h.scenario["groups"] = []any{
				map[string]any{"script_id": "a"}, map[string]any{"name": ""}, map[string]any{"name": "API"},
			}
			const list = " Its groups:\n(no name)\n(no name)\nAPI\nA group without a name needs one in the scenario before it can have gates.\n"
			for _, group := range []string{"iPad", ""} {
				out, err := h.exec(group, "Launch app", "1500", "20", "Open the order")
				if err == nil || !strings.Contains(out, list) || strings.Contains(out, "null") {
					t.Fatalf("group %q: %v\n%s", group, err, out)
				}
				if len(h.rules()) != 0 {
					t.Fatalf("the refused run wrote rules: %v", h.rules())
				}
			}
			h.run("API", "Launch app", "1500", "20", "Open the order")
			if !h.has("API", "Open the order", "minimum_count") {
				t.Fatalf("rules of the named group: %v", h.rules())
			}
		})
	}
}
