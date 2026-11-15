package main

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

func TestTopLevelSubcommandsDocumentedInUsageAndReadme(t *testing.T) {
	commands := collectTopLevelSubcommands(t)
	if len(commands) == 0 {
		t.Fatal("discovered zero top-level apexctl subcommands")
	}

	usageOutput := capturePrintUsage(t)
	usageCommands := parseUsageCommandSection(usageOutput)

	readmeBytes, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	readmeText := string(readmeBytes)

	for _, cmd := range commands {
		if !usageCommands[cmd] {
			t.Errorf("top-level subcommand %q is handled in main.go but missing from printUsage() Commands block", cmd)
		}
		if cmd == "help" {
			continue
		}
		if !readmeMentionsSubcommand(readmeText, cmd) {
			t.Errorf("top-level subcommand %q is handled in main.go but missing from README.md", cmd)
		}
	}
}

// A v1 runtime override (no override_fields) replaces most sections whole but
// merges web_runtime, java_vuser, the compact browser block and env; the help
// and the CI guide must say so, and must not promise more than apexctl does.
func TestRuntimeOverridesHelpAndCIGuideDescribeBothShapes(t *testing.T) {
	usage := strings.Join(strings.Fields(capturePrintUsage(t)), " ")
	start := strings.Index(usage, "--runtime-overrides JSON")
	end := strings.Index(usage, "--runtime-overrides-file PATH")
	if start < 0 || end < start {
		t.Fatal("apexctl run help has no --runtime-overrides entry")
	}
	usage = usage[start:end]
	for _, phrase := range []string{
		"web_runtime, java_vuser, the compact browser block and env merge the values given",
		"credentials apexctl recognizes are scrubbed from its output",
		"docs/RUNTIME_SETTINGS_PARITY.md#runtime-override-rows",
	} {
		if !strings.Contains(usage, phrase) {
			t.Errorf("apexctl run help must say %q", phrase)
		}
	}
	for _, overclaim := range []string{"never printed", "GitHub OIDC"} {
		if strings.Contains(usage, overclaim) {
			t.Errorf("apexctl run help must not say %q", overclaim)
		}
	}
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "CICD_INTEGRATION.md"))
	if err != nil {
		t.Fatalf("read CICD_INTEGRATION.md: %v", err)
	}
	text := string(guide)
	for _, phrase := range []string{"### Per-run runtime overrides", "--runtime-overrides", "override_fields", "{{secret.NAME}}", "`apexctl ci run` does not take runtime overrides", "RUNTIME_SETTINGS_PARITY.md#runtime-override-rows"} {
		if !strings.Contains(text, phrase) {
			t.Errorf("CICD_INTEGRATION.md must mention %q", phrase)
		}
	}
}

func collectTopLevelSubcommands(t *testing.T) []string {
	t.Helper()

	discovered := make(map[string]bool, len(apexctlCommandHandlers)+2)
	for cmd := range apexctlCommandHandlers {
		discovered[cmd] = true
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ValueSpec:
			for i, name := range node.Names {
				if name.Name != "apexctlCommandHandlers" || i >= len(node.Values) {
					continue
				}
				comp, ok := node.Values[i].(*ast.CompositeLit)
				if !ok {
					continue
				}
				for _, elt := range comp.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					if lit, ok := kv.Key.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if unquoted, err := strconv.Unquote(lit.Value); err == nil && unquoted != "" {
							discovered[unquoted] = true
						}
					}
				}
			}
		case *ast.FuncDecl:
			if node.Name == nil || node.Name.Name != "main" || node.Body == nil {
				return true
			}
			ast.Inspect(node.Body, func(inner ast.Node) bool {
				sw, ok := inner.(*ast.SwitchStmt)
				if !ok || !isOSArgsOne(sw.Tag) {
					return true
				}
				for _, stmt := range sw.Body.List {
					clause, ok := stmt.(*ast.CaseClause)
					if !ok {
						continue
					}
					for _, expr := range clause.List {
						lit, ok := expr.(*ast.BasicLit)
						if !ok || lit.Kind != token.STRING {
							continue
						}
						unquoted, err := strconv.Unquote(lit.Value)
						if err != nil || unquoted == "" || strings.HasPrefix(unquoted, "-") {
							continue
						}
						discovered[unquoted] = true
					}
				}
				return false
			})
			return false
		}
		return true
	})

	out := make([]string, 0, len(discovered))
	for cmd := range discovered {
		out = append(out, cmd)
	}
	sort.Strings(out)
	return out
}

func isOSArgsOne(expr ast.Expr) bool {
	idx, ok := expr.(*ast.IndexExpr)
	if !ok {
		return false
	}
	sel, ok := idx.X.(*ast.SelectorExpr)
	if !ok || sel.Sel == nil || sel.Sel.Name != "Args" {
		return false
	}
	pkgIdent, ok := sel.X.(*ast.Ident)
	if !ok || pkgIdent.Name != "os" {
		return false
	}
	lit, ok := idx.Index.(*ast.BasicLit)
	return ok && lit.Kind == token.INT && lit.Value == "1"
}

func capturePrintUsage(t *testing.T) string {
	t.Helper()
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdout pipe: %v", err)
	}
	os.Stdout = w
	defer func() {
		os.Stdout = origStdout
	}()

	printUsage()
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatalf("read captured usage: %v", err)
	}
	_ = r.Close()
	return buf.String()
}

func parseUsageCommandSection(usage string) map[string]bool {
	commands := make(map[string]bool)
	inCommands := false
	for _, rawLine := range strings.Split(usage, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "Commands:" {
			inCommands = true
			continue
		}
		if !inCommands {
			continue
		}
		if trimmed == "" {
			if len(commands) > 0 {
				break
			}
			continue
		}
		if !strings.HasPrefix(rawLine, " ") && !strings.HasPrefix(rawLine, "\t") {
			break
		}
		fields := strings.Fields(trimmed)
		if len(fields) > 0 {
			commands[fields[0]] = true
		}
	}
	return commands
}

func readmeMentionsSubcommand(readme string, cmd string) bool {
	patterns := []string{
		"apexctl " + cmd + " ",
		"apexctl " + cmd + "`",
		"apexctl " + cmd + "\n",
		"`" + cmd + "`",
	}
	for _, pattern := range patterns {
		if strings.Contains(readme, pattern) {
			return true
		}
	}
	return false
}

// The runtime settings reference records apexctl's deliberate scope limits;
// the refusals the CLI prints must point where that record says.
func TestRuntimeSettingsReferenceRecordsApexctlScopeDecisions(t *testing.T) {
	reference, err := os.ReadFile(filepath.Join("..", "..", "docs", "RUNTIME_SETTINGS_PARITY.md"))
	if err != nil {
		t.Fatalf("read RUNTIME_SETTINGS_PARITY.md: %v", err)
	}
	text := strings.Join(strings.Fields(string(reference)), " ")
	for _, phrase := range []string{
		"## Scope Decisions",
		"### apexctl runtime overrides need the controller",
		"a local run refuses the flags",
		"`apexctl ci run`, in either execution mode, takes no runtime overrides",
		"### apexctl console text follows the run evidence setting",
		"secret-store values are always hidden",
		"### Run logic blocks are edited in the script",
		"### New Test run defaults are quick-edit cards",
	} {
		if !strings.Contains(text, phrase) {
			t.Errorf("RUNTIME_SETTINGS_PARITY.md must say %q", phrase)
		}
	}
	local := parseRunArgs([]string{"--script", "s.json", "--runtime-overrides", `{}`})
	if local.err == nil || !strings.Contains(local.err.Error(), "--runtime-overrides requires --api") {
		t.Errorf("a local run must refuse --runtime-overrides, got %v", local.err)
	}
	if _, err := parseCIArgs([]string{"--execution-mode", "local", "--publish-check=false", "--script-path", "s.json", "--runtime-overrides", `{}`}); err == nil || !strings.Contains(err.Error(), "apexctl run --api") {
		t.Errorf("apexctl ci run must refuse --runtime-overrides naming apexctl run --api, got %v", err)
	}
}

// The CI/CD exit code table and the application guide state the codes
// testRunExitCode and runcontract.CIResultExitCode return: a wait timeout is
// a controller-backed observation error (3), and ci run maps an executed run
// that failed and a telemetry_failed verdict to 1, telemetry_inconclusive to 2.
func TestExitCodeDocsMatchWaitTimeoutAndCIOutcomeCodes(t *testing.T) {
	if got := testRunExitCode(true, "RUNNING", false, errors.New("timed out after 5s waiting for test")); got != exitCodeControllerOrTransport {
		t.Fatalf("wait timeout exit code = %d, want %d", got, exitCodeControllerOrTransport)
	}
	for _, tc := range []struct {
		outcome, status string
		want            int
	}{
		{runcontract.CIOutcomeTelemetryFailed, "", 1},
		{runcontract.CIOutcomeExecutionError, "FAILED", 1},
		{runcontract.CIOutcomeTelemetryInconclusive, "", 2},
	} {
		if got := runcontract.CIResultExitCode(tc.outcome, tc.status); got != tc.want {
			t.Fatalf("CIResultExitCode(%q, %q) = %d, want %d", tc.outcome, tc.status, got, tc.want)
		}
	}
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", "docs", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return strings.Join(strings.Fields(string(raw)), " ")
	}
	cicd := read("CICD_INTEGRATION.md")
	if strings.Contains(cicd, "| breach, FAILED/ABORTED, or timeout |") {
		t.Errorf("CICD_INTEGRATION.md lists a wait timeout under exit 1; it exits 3")
	}
	if !strings.Contains(cicd, "3: timeout before a terminal state") {
		t.Errorf("CICD_INTEGRATION.md must list a wait timeout under exit 3")
	}
	guide := read("APPLICATION_USER_GUIDE.md")
	for _, phrase := range []string{
		"a `fail_ci` telemetry acceptance failure (`telemetry_failed`), or a run that executed and then failed or was aborted (`execution_error` or `cancelled` with status `FAILED`, `ABORTED` or `NO_RESULTS`) is `1`",
		"an unmapped inconclusive telemetry verdict (`telemetry_inconclusive`) are `2`",
	} {
		if !strings.Contains(guide, phrase) {
			t.Errorf("APPLICATION_USER_GUIDE.md must say %q", phrase)
		}
	}
}
