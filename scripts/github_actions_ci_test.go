package scripts_test

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestWorkflowPolicyRejectsObsoleteAndUnreviewedActions(t *testing.T) {
	tests := []struct {
		name        string
		sha         string
		version     string
		approved    bool
		wantSuccess bool
		wantMessage string
	}{
		{
			name:        "reviewed current generation",
			sha:         "3d3c42e5aac5ba805825da76410c181273ba90b1",
			version:     "v7.0.1",
			approved:    true,
			wantSuccess: true,
		},
		{
			name:        "obsolete generation remains blocked even if allowlisted",
			sha:         strings.Repeat("3", 40),
			version:     "v3.6.0",
			approved:    true,
			wantMessage: "obsolete actions/checkout generation",
		},
		{
			name:        "unreviewed immutable pin",
			sha:         strings.Repeat("4", 40),
			version:     "v4.3.0",
			wantMessage: "is not in .github/approved-actions.json",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, ".github", "workflows"), 0o755); err != nil {
				t.Fatal(err)
			}
			actions := []map[string]any{}
			if test.approved {
				actions = append(actions, map[string]any{
					"uses": "actions/checkout", "sha": test.sha, "version": test.version,
				})
			}
			allowlist, err := json.Marshal(map[string]any{"schema_version": 1, "actions": actions})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".github", "approved-actions.json"), allowlist, 0o600); err != nil {
				t.Fatal(err)
			}
			workflow := "name: test\non:\n  workflow_dispatch:\npermissions:\n  contents: read\njobs:\n  test:\n    runs-on: ubuntu-24.04\n    timeout-minutes: 1\n    steps:\n      - uses: actions/checkout@" + test.sha + " # " + test.version + "\n"
			if err := os.WriteFile(filepath.Join(root, ".github", "workflows", "test.yml"), []byte(workflow), 0o600); err != nil {
				t.Fatal(err)
			}
			command := exec.Command("python3", "ci/validate-github-actions.py")
			command.Dir = "."
			command.Env = append(os.Environ(), "APEXLOAD_WORKFLOW_POLICY_ROOT="+root)
			output, commandErr := command.CombinedOutput()
			if test.wantSuccess && commandErr != nil {
				t.Fatalf("valid policy fixture failed: %v\n%s", commandErr, output)
			}
			if !test.wantSuccess && commandErr == nil {
				t.Fatalf("invalid policy fixture passed:\n%s", output)
			}
			if test.wantMessage != "" && !strings.Contains(string(output), test.wantMessage) {
				t.Fatalf("expected %q in policy output:\n%s", test.wantMessage, output)
			}
		})
	}
}

func TestWorkflowPolicyRejectsTabIndentedCompositeAction(t *testing.T) {
	root := t.TempDir()
	workflowDir := filepath.Join(root, ".github", "workflows")
	actionDir := filepath.Join(root, ".github", "actions", "broken")
	if err := os.MkdirAll(workflowDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(actionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".github", "approved-actions.json"), []byte(`{"schema_version":1,"actions":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	workflow := "name: test\non:\n  workflow_dispatch:\npermissions:\n  contents: read\njobs:\n  test:\n    runs-on: ubuntu-24.04\n    timeout-minutes: 1\n    steps: []\n"
	if err := os.WriteFile(filepath.Join(workflowDir, "test.yml"), []byte(workflow), 0o600); err != nil {
		t.Fatal(err)
	}
	action := "name: broken\ndescription: broken\ninputs:\n\tvalue:\n    required: false\nruns:\n  using: composite\n  steps: []\n"
	if err := os.WriteFile(filepath.Join(actionDir, "action.yml"), []byte(action), 0o600); err != nil {
		t.Fatal(err)
	}

	command := exec.Command("python3", "ci/validate-github-actions.py")
	command.Dir = "."
	command.Env = append(os.Environ(), "APEXLOAD_WORKFLOW_POLICY_ROOT="+root)
	output, err := command.CombinedOutput()
	if err == nil {
		t.Fatalf("tab-indented composite action passed policy:\n%s", output)
	}
	if !strings.Contains(string(output), "YAML indentation must not contain tab characters") {
		t.Fatalf("tab failure was not explicit:\n%s", output)
	}
}

func TestAuthoritativeCIWorkflowContract(t *testing.T) {
	content, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	workflow := string(content)
	for _, required := range []string{
		"name: CI",
		"install-only: true",
		"run: scripts/ci/lint-go.sh",
		"-race -shuffle=on -count=1 -timeout=60m -coverprofile=test-results/coverage.out",
		"workflow_call:",
		"checkout-ref:",
		"ref: ${{ inputs.checkout-ref || github.sha }}",
		"pull_request:",
		"push:",
		"merge_group:",
		"workflow_dispatch:",
		"fork-static:",
		"name: Fork static DSL validation",
		"github.event.pull_request.head.repo.id != github.event.repository.id",
		"github.event.pull_request.head.repo.id == github.event.repository.id",
		"github.event.pull_request.head.repo.full_name != github.repository",
		"github.event.pull_request.head.repo.full_name == github.repository",
		"github.server_url == 'https://github.com'",
		"runs-on: ubuntu-24.04",
		"'apexload-ci-unprivileged'",
		"runs-on: apexload-ci-fork-blocked",
		"Fork pull requests may change only documentation and static JSON examples.",
		"jq empty -- \"${file}\"",
		"-shellcheck=\"${RUNNER_TEMP}/bin/shellcheck\"",
		"--no-deps --user \"${wheel}\"",
		"./node_modules/.bin/playwright install --with-deps chromium",
		"./node_modules/.bin/playwright install chromium",
		"name: Required",
		"if: always()",
		"IS_UNTRUSTED_PR:",
		"expected_success=",
		"expected_skipped=",
		"go test",
		"-race -shuffle=on -count=1",
		"scripts/diff-coverage.py",
		"--report test-results/coverage-current.json",
		"len .TestGoFiles",
		"--floor 80",
		"CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build",
		"jms_servicebus_real",
		"npm run lint:a11y",
		"python3 scripts/check-docs.py",
		"npm audit --audit-level=high",
		"scripts/run-dashboard-workflows.sh",
		"for stack in deployments/azure/terraform deployments/aws/terraform; do",
		`terraform -chdir="${stack}" init -backend=false -input=false -lockfile=readonly`,
		`terraform -chdir="${stack}" validate`,
		`terraform -chdir="${stack}" test`,
		"docker run --rm --entrypoint /bin/promtool",
		"scripts/ci/container-smoke.sh",
		"govulncheck@v1.1.4",
	} {
		if !strings.Contains(workflow, required) {
			t.Errorf("CI workflow missing required contract fragment %q", required)
		}
	}
	if regexp.MustCompile(`(?m)^    paths(?:-ignore)?:`).MatchString(workflow) {
		t.Fatal("authoritative CI workflow must not use workflow-level path filters")
	}
	if strings.Contains(workflow, "@latest") {
		t.Fatal("authoritative CI workflow must not install floating @latest tools")
	}
	if strings.Contains(workflow, "CI_RUNNER_LABELS") {
		t.Fatal("authoritative pull-request CI must not select configurable trusted runner labels")
	}
}

// The bundle budget check performs its own production build, so a failing
// browser workflow step before it must not skip it: otherwise budget
// regressions pile up unseen while that step is red.
func TestDashboardBundleBudgetsRunWhenWorkflowRegressionsFail(t *testing.T) {
	content, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	workflow := string(content)
	stepMarker := "      - name: Bundle budgets\n"
	start := strings.Index(workflow, stepMarker)
	if start < 0 {
		t.Fatal("CI workflow has no Bundle budgets step")
	}
	if regressions := strings.Index(workflow, "      - name: User workflow regressions against the embedded controller dashboard\n"); regressions < 0 || regressions > start {
		t.Fatal("expected the Bundle budgets step after the user workflow regressions step")
	}
	step := workflow[start+len(stepMarker):]
	if next := strings.Index(step, "\n      - name: "); next >= 0 {
		step = step[:next]
	}
	if !strings.Contains(step, "run: npm run bundle:check") {
		t.Errorf("Bundle budgets step must run npm run bundle:check:\n%s", step)
	}
	condition := regexp.MustCompile(`(?m)^        if: (.+)$`).FindStringSubmatch(step)
	if condition == nil {
		t.Fatalf("Bundle budgets step needs a status-check condition so it runs after a failed step:\n%s", step)
	}
	if !strings.Contains(condition[1], "!cancelled()") && !strings.Contains(condition[1], "always()") {
		t.Errorf("Bundle budgets step condition %q skips the check whenever an earlier step fails", condition[1])
	}
	if !strings.Contains(condition[1], "matrix.profile == 'dev-admin'") {
		t.Errorf("Bundle budgets step condition %q must keep the check on the dev-admin leg only", condition[1])
	}
}

func TestWorkflowPolicyRejectsPromtoolEntrypointRegression(t *testing.T) {
	workflowBytes, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	approvedActions, err := os.ReadFile("../.github/approved-actions.json")
	if err != nil {
		t.Fatalf("read approved actions: %v", err)
	}
	workflow := strings.Replace(
		string(workflowBytes),
		"docker run --rm --entrypoint /bin/promtool",
		"docker run --rm",
		1,
	)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".github", "approved-actions.json"), approvedActions, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".github", "workflows", "ci.yml"), []byte(workflow), 0o600); err != nil {
		t.Fatal(err)
	}

	command := exec.Command("python3", "ci/validate-github-actions.py")
	command.Dir = "."
	command.Env = append(os.Environ(), "APEXLOAD_WORKFLOW_POLICY_ROOT="+root)
	output, commandErr := command.CombinedOutput()
	if commandErr == nil {
		t.Fatalf("Prometheus image entrypoint regression passed policy:\n%s", output)
	}
	if !strings.Contains(string(output), "override the pinned Prometheus image entrypoint") {
		t.Fatalf("promtool entrypoint failure was not explicit:\n%s", output)
	}
}

func TestWorkflowPolicyRejectsForkRunnerRegressions(t *testing.T) {
	workflowBytes, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	approvedActions, err := os.ReadFile("../.github/approved-actions.json")
	if err != nil {
		t.Fatalf("read approved actions: %v", err)
	}
	workflow := string(workflowBytes)
	fullGuard := "    if: github.event_name != 'pull_request' || (github.event.pull_request.head.repo.id == github.event.repository.id && github.event.pull_request.head.repo.full_name == github.repository)\n"
	isolatedRunner := "    runs-on: ${{ github.server_url == 'https://github.com' && 'ubuntu-24.04' || 'apexload-ci-unprivileged' }}\n"
	forkHostedRunner := "    runs-on: ubuntu-24.04\n"
	ghesForkBlockRunner := "    runs-on: apexload-ci-fork-blocked\n"

	tests := []struct {
		name        string
		workflow    string
		wantSuccess bool
		wantMessage string
	}{
		{name: "current contract", workflow: workflow, wantSuccess: true},
		{
			name:        "full lane loses fork guard",
			workflow:    strings.Replace(workflow, fullGuard, "", 1),
			wantMessage: "skip fork pull requests",
		},
		{
			name:        "local-covered lane loses pr-scope guard",
			workflow:    strings.Replace(workflow, "    if: needs.pr-scope.outputs.full-ci == 'true'\n", "", 1),
			wantMessage: "skip pull requests (including fork pull requests) for locally verified lanes unless pr-scope selects full CI",
		},
		{
			name:        "local-covered lane returns to the unconditional PR skip",
			workflow:    strings.Replace(workflow, "    if: needs.pr-scope.outputs.full-ci == 'true'\n", "    if: github.event_name != 'pull_request'\n", 1),
			wantMessage: "unless pr-scope selects full CI",
		},
		{
			name:        "local-covered lane loses pr-scope dependency",
			workflow:    strings.Replace(workflow, "  go-quality:\n    name: Go quality and generated artifacts\n    needs: pr-scope\n", "  go-quality:\n    name: Go quality and generated artifacts\n", 1),
			wantMessage: "job 'go-quality' must depend on the pr-scope lane selection",
		},
		{
			name:        "pr-scope loses the bot rule",
			workflow:    strings.Replace(workflow, `if [[ "${PR_AUTHOR_TYPE}" == "Bot" ]]; then`, `if [[ "${PR_AUTHOR_TYPE}" == "Robot" ]]; then`, 1),
			wantMessage: "pr-scope is missing full-lane selection marker",
		},
		{
			name:        "pr-scope loses the dependency manifest rule",
			workflow:    strings.Replace(workflow, "go.mod|go.sum|package-lock.json|*/package-lock.json)", "go.mod|go.sum)", 1),
			wantMessage: "pr-scope is missing full-lane selection marker",
		},
		{
			name:        "pr-scope runs for fork pull requests",
			workflow:    strings.Replace(workflow, "    # expects them. Every non-pull-request event runs the full lanes.\n"+fullGuard, "    # expects them. Every non-pull-request event runs the full lanes.\n    if: always()\n", 1),
			wantMessage: "job 'pr-scope' must skip fork pull requests",
		},
		{
			name:        "go-tests matrix ignores pr-scope",
			workflow:    strings.Replace(workflow, "fromJSON(needs.pr-scope.outputs.full-ci != 'true' && ", "fromJSON(github.event_name == 'pull_request' && ", 1),
			wantMessage: "go-tests must select the slim race-only matrix only when pr-scope keeps the pull request slim",
		},
		{
			name:        "go-tests step gates full work on the event name",
			workflow:    strings.Replace(workflow, "        if: matrix.lane == 'race' && needs.pr-scope.outputs.full-ci == 'true'\n", "        if: matrix.lane == 'race' && github.event_name != 'pull_request'\n", 1),
			wantMessage: "go-tests steps must gate full-lane work on needs.pr-scope.outputs.full-ci",
		},
		{
			name:        "required ignores the pr-scope selection",
			workflow:    strings.Replace(workflow, "          PR_FULL_CI: ${{ needs.pr-scope.outputs.full-ci }}\n", "", 1),
			wantMessage: "event-specific fork aggregation marker 'PR_FULL_CI",
		},
		{
			name: "fork static loses changed-path boundary",
			workflow: strings.ReplaceAll(
				workflow,
				"disallowed+=(\"${file}\")",
				": # removed boundary rejection",
			),
			wantMessage: "static-only fork change boundary",
		},
		{
			name: "fork static gains GHES self-hosted fallback",
			workflow: strings.Replace(
				workflow,
				forkHostedRunner,
				isolatedRunner,
				1,
			),
			wantMessage: "GitHub.com hosted runner with no GHES self-hosted fallback",
		},
		{
			name: "GHES fork block gains a real runner label",
			workflow: strings.Replace(
				workflow,
				ghesForkBlockRunner,
				"    runs-on: apexload-ci-unprivileged\n",
				1,
			),
			wantMessage: "deliberately unprovisioned fail-closed runner label",
		},
		{
			name: "configurable trusted runner returns",
			workflow: strings.Replace(
				workflow,
				isolatedRunner,
				"    runs-on: ${{ fromJSON(vars.CI_RUNNER_LABELS || '[\\\"ubuntu-24.04\\\"]') }}\n",
				1,
			),
			wantMessage: "must not select configurable trusted runner labels",
		},
		{
			name:        "required aggregation loses skipped contract",
			workflow:    strings.Replace(workflow, "          expected_skipped=()\n", "          skipped=()\n", 1),
			wantMessage: "event-specific fork aggregation marker 'expected_skipped=()'",
		},
		{
			name: "fork static executes repository code",
			workflow: strings.Replace(
				workflow,
				"            jq empty -- \"${file}\"\n",
				"            go test ./pkg/dsl\n            jq empty -- \"${file}\"\n",
				1,
			),
			wantMessage: "fork-static must not execute contributor-controlled code",
		},
		{
			name: "fork static invokes package manager",
			workflow: strings.Replace(
				workflow,
				"            jq empty -- \"${file}\"\n",
				"            npm test\n            jq empty -- \"${file}\"\n",
				1,
			),
			wantMessage: "fork-static must not execute contributor-controlled code",
		},
		{
			name: "fork static invokes repository script",
			workflow: strings.Replace(
				workflow,
				"            jq empty -- \"${file}\"\n",
				"            ./scripts/validate.sh\n            jq empty -- \"${file}\"\n",
				1,
			),
			wantMessage: "fork-static must not execute contributor-controlled code",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			workflowDir := filepath.Join(root, ".github", "workflows")
			if err := os.MkdirAll(workflowDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".github", "approved-actions.json"), approvedActions, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(workflowDir, "ci.yml"), []byte(test.workflow), 0o600); err != nil {
				t.Fatal(err)
			}

			command := exec.Command("python3", "ci/validate-github-actions.py")
			command.Dir = "."
			command.Env = append(os.Environ(), "APEXLOAD_WORKFLOW_POLICY_ROOT="+root)
			output, commandErr := command.CombinedOutput()
			if test.wantSuccess && commandErr != nil {
				t.Fatalf("valid fork policy failed: %v\n%s", commandErr, output)
			}
			if !test.wantSuccess && commandErr == nil {
				t.Fatalf("invalid fork policy passed:\n%s", output)
			}
			if test.wantMessage != "" && !strings.Contains(string(output), test.wantMessage) {
				t.Fatalf("expected %q in policy output:\n%s", test.wantMessage, output)
			}
		})
	}
}

func TestForkStaticBoundaryRejectsExecutableChanges(t *testing.T) {
	content, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	script := workflowStepRunScript(t, string(content), "Enforce the static-only fork change boundary")

	tests := []struct {
		name        string
		basePath    string
		path        string
		content     string
		rename      bool
		symlinkTo   string
		wantSuccess bool
	}{
		{name: "Markdown documentation", path: "docs/fork-review.md", content: "reviewed docs\n", wantSuccess: true},
		{name: "static JSON example", path: "examples/fork-review.json", content: "{}\n", wantSuccess: true},
		{name: "Go source", path: "pkg/example/review.go", content: "package example\n"},
		{name: "dashboard source", path: "dashboard/src/review.ts", content: "export const review = true\n"},
		{name: "workflow source", path: ".github/workflows/review.yml", content: "name: review\n"},
		{name: "JSON outside static examples", path: "dashboard/review.json", content: "{}\n"},
		{name: "workflow renamed to Markdown", basePath: ".github/workflows/ci.yml", path: "docs/renamed-workflow.md", content: "name: CI\n", rename: true},
		{name: "Markdown symlink", path: "docs/linked-review.md", symlinkTo: "../README.md"},
		{name: "Markdown changed to symlink", basePath: "docs/type-change.md", path: "docs/type-change.md", content: "reviewed docs\n", symlinkTo: "../README.md"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repository := t.TempDir()
			runGit(t, repository, "init", "-b", "main")
			runGit(t, repository, "config", "user.email", "ci@example.invalid")
			runGit(t, repository, "config", "user.name", "CI")
			if err := os.WriteFile(filepath.Join(repository, "README.md"), []byte("base\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if test.basePath != "" {
				basePath := filepath.Join(repository, filepath.FromSlash(test.basePath))
				if err := os.MkdirAll(filepath.Dir(basePath), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(basePath, []byte(test.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			runGit(t, repository, "add", ".")
			runGit(t, repository, "commit", "-m", "base")
			base := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))

			path := filepath.Join(repository, filepath.FromSlash(test.path))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if test.rename {
				from := filepath.Join(repository, filepath.FromSlash(test.basePath))
				if err := os.Rename(from, path); err != nil {
					t.Fatal(err)
				}
			} else if test.symlinkTo != "" {
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if err := os.Symlink(test.symlinkTo, path); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			runGit(t, repository, "add", "-A")
			runGit(t, repository, "commit", "-m", "change")
			head := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))

			command := exec.Command("bash", "-c", script)
			command.Dir = repository
			command.Env = append(os.Environ(), "BASE_SHA="+base, "HEAD_SHA="+head)
			output, commandErr := command.CombinedOutput()
			if test.wantSuccess && commandErr != nil {
				t.Fatalf("allowed fork change failed: %v\n%s", commandErr, output)
			}
			if !test.wantSuccess && commandErr == nil {
				t.Fatalf("executable fork change passed:\n%s", output)
			}
		})
	}
}

func workflowStepRunScript(t *testing.T, workflow, stepName string) string {
	t.Helper()
	stepMarker := "      - name: " + stepName + "\n"
	stepStart := strings.Index(workflow, stepMarker)
	if stepStart < 0 {
		t.Fatalf("workflow step %q not found", stepName)
	}
	runMarker := "        run: |\n"
	runStart := strings.Index(workflow[stepStart:], runMarker)
	if runStart < 0 {
		t.Fatalf("workflow step %q has no multiline run block", stepName)
	}
	runStart += stepStart + len(runMarker)
	lines := strings.Split(workflow[runStart:], "\n")
	scriptLines := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			scriptLines = append(scriptLines, "")
			continue
		}
		if !strings.HasPrefix(line, "          ") {
			break
		}
		scriptLines = append(scriptLines, strings.TrimPrefix(line, "          "))
	}
	return strings.Join(scriptLines, "\n")
}

func runGit(t *testing.T, directory string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = directory
	// Resolve the repository from directory, never from an inherited GIT_DIR.
	command.Env = withoutGitRepositoryEnv(os.Environ())
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return string(output)
}

func TestCredentialFreeClientPackagingValidatesForkPullRequests(t *testing.T) {
	content, err := os.ReadFile("../.github/workflows/desktop.yml")
	if err != nil {
		t.Fatalf("read client packaging workflow: %v", err)
	}
	guard := "if: github.event_name != 'pull_request' || (github.event.pull_request.head.repo.id == github.event.repository.id && github.event.pull_request.head.repo.full_name == github.repository)"
	if got := strings.Count(string(content), guard); got != 0 {
		t.Fatalf("credential-free client jobs still contain %d fork-only guards", got)
	}
}

func TestRequiredAggregationEnforcesEventSpecificResults(t *testing.T) {
	content, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	marker := "        run: |\n"
	start := strings.LastIndex(string(content), marker)
	if start < 0 {
		t.Fatal("Required aggregation run block not found")
	}
	indented := strings.Split(string(content)[start+len(marker):], "\n")
	scriptLines := make([]string, 0, len(indented))
	for _, line := range indented {
		if line == "" {
			scriptLines = append(scriptLines, "")
			continue
		}
		if !strings.HasPrefix(line, "          ") {
			t.Fatalf("unexpected content after Required run block: %q", line)
		}
		scriptLines = append(scriptLines, strings.TrimPrefix(line, "          "))
	}
	script := strings.Join(scriptLines, "\n")

	prEnvJobs := []string{
		"pr-scope", "workflow-policy", "go-tests", "containers", "dependency-review", "codeql",
	}
	prLocalJobs := []string{
		"go-quality", "content-concurrency", "build", "protocol-tags",
		"dashboard", "deployment-artifacts", "govulncheck",
	}
	fullJobs := []string{
		"pr-scope", "workflow-policy", "go-quality", "go-tests", "content-concurrency", "build", "protocol-tags",
		"dashboard", "deployment-artifacts", "containers", "govulncheck", "codeql",
	}
	results := func(defaultResult string) map[string]map[string]string {
		out := map[string]map[string]string{}
		for _, job := range append([]string{"fork-static", "ghes-fork-block", "dependency-review"}, fullJobs...) {
			out[job] = map[string]string{"result": defaultResult}
		}
		return out
	}

	fork := results("skipped")
	fork["fork-static"]["result"] = "success"
	sameRepoPR := results("skipped")
	for _, job := range prEnvJobs {
		sameRepoPR[job]["result"] = "success"
	}
	mainPush := results("success")
	mainPush["fork-static"]["result"] = "skipped"
	mainPush["ghes-fork-block"]["result"] = "skipped"
	mainPush["dependency-review"]["result"] = "skipped"
	unexpectedPRSkip := results("skipped")
	for _, job := range prEnvJobs {
		unexpectedPRSkip[job]["result"] = "success"
	}
	unexpectedPRSkip["containers"]["result"] = "skipped"
	unexpectedMainSkip := results("success")
	unexpectedMainSkip["fork-static"]["result"] = "skipped"
	unexpectedMainSkip["ghes-fork-block"]["result"] = "skipped"
	unexpectedMainSkip["dependency-review"]["result"] = "skipped"
	unexpectedMainSkip[prLocalJobs[0]]["result"] = "skipped"
	forkRanFullLane := results("skipped")
	forkRanFullLane["fork-static"]["result"] = "success"
	forkRanFullLane["build"]["result"] = "success"
	// A bot-authored or dependency-manifest pull request (pr-scope full-ci)
	// runs every full lane plus dependency review.
	fullCIPR := results("success")
	fullCIPR["fork-static"]["result"] = "skipped"
	fullCIPR["ghes-fork-block"]["result"] = "skipped"
	fullCIPRSkippedLocalLane := results("success")
	fullCIPRSkippedLocalLane["fork-static"]["result"] = "skipped"
	fullCIPRSkippedLocalLane["ghes-fork-block"]["result"] = "skipped"
	fullCIPRSkippedLocalLane["dashboard"]["result"] = "skipped"
	failedScope := results("skipped")
	for _, job := range prEnvJobs {
		failedScope[job]["result"] = "success"
	}
	failedScope["pr-scope"]["result"] = "failure"

	tests := []struct {
		name        string
		isPR        bool
		isUntrusted bool
		prFullCI    string
		results     map[string]map[string]string
		wantSuccess bool
	}{
		{name: "bot or dependency pull request runs every full lane", isPR: true, prFullCI: "true", results: fullCIPR, wantSuccess: true},
		{name: "bot or dependency pull request cannot pass on the slim lanes", isPR: true, prFullCI: "true", results: sameRepoPR},
		{name: "bot or dependency pull request cannot hide a skipped local-covered lane", isPR: true, prFullCI: "true", results: fullCIPRSkippedLocalLane},
		{name: "slim pull request with explicit false scope", isPR: true, prFullCI: "false", results: sameRepoPR, wantSuccess: true},
		{name: "pull request cannot pass when pr-scope failed", isPR: true, results: failedScope},
		{name: "GitHub.com fork static only", isPR: true, isUntrusted: true, results: fork, wantSuccess: true},
		{name: "same repository pull request environment-only CI", isPR: true, results: sameRepoPR, wantSuccess: true},
		{name: "main push full CI", results: mainPush, wantSuccess: true},
		{name: "pull request cannot hide a skipped environment lane", isPR: true, results: unexpectedPRSkip},
		{name: "main push cannot hide a skipped local-covered lane", results: unexpectedMainSkip},
		{name: "fork cannot execute a full lane", isPR: true, isUntrusted: true, results: forkRanFullLane},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			encoded, err := json.Marshal(test.results)
			if err != nil {
				t.Fatal(err)
			}
			command := exec.Command("bash", "-c", script)
			command.Env = append(
				os.Environ(),
				"IS_PULL_REQUEST="+strconv.FormatBool(test.isPR),
				"IS_UNTRUSTED_PR="+strconv.FormatBool(test.isUntrusted),
				"PR_FULL_CI="+test.prFullCI,
				"JOB_RESULTS="+string(encoded),
			)
			output, commandErr := command.CombinedOutput()
			if test.wantSuccess && commandErr != nil {
				t.Fatalf("valid aggregation failed: %v\n%s", commandErr, output)
			}
			if !test.wantSuccess && commandErr == nil {
				t.Fatalf("invalid aggregation passed:\n%s", output)
			}
		})
	}
}

// Pull requests normally skip the host-portable lanes because the author's
// pre-push hook ran them. Bot-authored pull requests (Dependabot) never run
// that hook, and a go.mod, go.sum or package-lock.json change can break any
// package, so pr-scope must select the full lanes for both.
func TestPRScopeSelectsFullLanesForBotsAndDependencyManifests(t *testing.T) {
	content, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	script := workflowStepRunScript(t, string(content), "Select full or slim pull request lanes")

	tests := []struct {
		name       string
		isPR       bool
		authorType string
		changed    []string
		// mainChanged lands on main after the branch point; the PR does not
		// change it, so it must not select the full lanes.
		mainChanged []string
		wantFullCI  string
	}{
		{name: "push or merge group", isPR: false, changed: []string{"pkg/example/a.go"}, wantFullCI: "true"},
		{name: "developer source change", isPR: true, authorType: "User", changed: []string{"pkg/example/a.go", "dashboard/src/App.tsx"}, wantFullCI: "false"},
		{name: "bot source change", isPR: true, authorType: "Bot", changed: []string{"pkg/example/a.go"}, wantFullCI: "true"},
		{name: "bot workflow-only change", isPR: true, authorType: "Bot", changed: []string{".github/workflows/ci.yml"}, wantFullCI: "true"},
		{name: "developer go.mod change", isPR: true, authorType: "User", changed: []string{"go.mod"}, wantFullCI: "true"},
		{name: "developer go.sum change", isPR: true, authorType: "User", changed: []string{"go.sum"}, wantFullCI: "true"},
		{name: "developer dashboard lockfile change", isPR: true, authorType: "User", changed: []string{"dashboard/package-lock.json"}, wantFullCI: "true"},
		{name: "developer nested lockfile change", isPR: true, authorType: "User", changed: []string{"deployments/azure/appservice/package-lock.json"}, wantFullCI: "true"},
		{name: "developer package.json without lockfile", isPR: true, authorType: "User", changed: []string{"dashboard/package.json"}, wantFullCI: "false"},
		{name: "base branch dependency change is not the PR's", isPR: true, authorType: "User", changed: []string{"pkg/example/a.go"}, mainChanged: []string{"go.sum"}, wantFullCI: "false"},
	}

	write := func(t *testing.T, repository, rel, body string) {
		t.Helper()
		path := filepath.Join(repository, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repository := t.TempDir()
			runGit(t, repository, "init", "-b", "main")
			runGit(t, repository, "config", "user.email", "ci@example.invalid")
			runGit(t, repository, "config", "user.name", "CI")
			for _, rel := range []string{"README.md", "go.mod", "go.sum", "dashboard/package.json", "dashboard/package-lock.json", "pkg/example/a.go"} {
				write(t, repository, rel, "base "+rel+"\n")
			}
			runGit(t, repository, "add", ".")
			runGit(t, repository, "commit", "-m", "base")

			runGit(t, repository, "checkout", "-b", "feature")
			for _, rel := range test.changed {
				write(t, repository, rel, "changed "+rel+"\n")
			}
			runGit(t, repository, "add", "-A")
			runGit(t, repository, "commit", "-m", "change")
			head := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))

			runGit(t, repository, "checkout", "main")
			for _, rel := range test.mainChanged {
				write(t, repository, rel, "main moved "+rel+"\n")
			}
			if len(test.mainChanged) > 0 {
				runGit(t, repository, "add", "-A")
				runGit(t, repository, "commit", "-m", "main moves on")
			}
			base := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))

			outputFile := filepath.Join(t.TempDir(), "github-output")
			env := []string{
				"IS_PULL_REQUEST=" + strconv.FormatBool(test.isPR),
				"PR_AUTHOR_TYPE=" + test.authorType,
				"GITHUB_OUTPUT=" + outputFile,
			}
			if test.isPR {
				env = append(env, "BASE_SHA="+base, "HEAD_SHA="+head)
			}
			command := exec.Command("bash", "-c", script)
			command.Dir = repository
			command.Env = append(withoutGitRepositoryEnv(os.Environ()), env...)
			output, commandErr := command.CombinedOutput()
			if commandErr != nil {
				t.Fatalf("pr-scope script failed: %v\n%s", commandErr, output)
			}
			recorded, err := os.ReadFile(outputFile)
			if err != nil {
				t.Fatalf("pr-scope wrote no step output: %v\n%s", err, output)
			}
			if got, want := strings.TrimSpace(string(recorded)), "full-ci="+test.wantFullCI; got != want {
				t.Fatalf("pr-scope output = %q, want %q\n%s", got, want, output)
			}
		})
	}
}

func TestDeploymentArtifactsKustomizeValidationSkipsComponents(t *testing.T) {
	content, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	workflow := string(content)
	start := strings.Index(workflow, "      - name: Validate every standalone Kustomize overlay\n")
	if start < 0 {
		t.Fatal("standalone Kustomize validation step not found")
	}
	end := strings.Index(workflow[start:], "      - name: Validate the AKS renderer\n")
	if end < 0 {
		t.Fatal("AKS renderer step not found after Kustomize validation")
	}
	step := workflow[start : start+end]
	for _, required := range []string{
		"kind:[[:space:]]*Component",
		"Skipping non-standalone Kustomize component",
		"continue",
		"kubectl kustomize",
		"kubeconform",
	} {
		if !strings.Contains(step, required) {
			t.Errorf("Kustomize validation step missing %q", required)
		}
	}
}

func TestArtifactUploadWrapperIncludesHiddenEvidence(t *testing.T) {
	content, err := os.ReadFile("../.github/actions/upload-artifact/action.yml")
	if err != nil {
		t.Fatalf("read artifact wrapper: %v", err)
	}
	action := string(content)
	if !strings.Contains(action, "include-hidden-files:\n    description:") ||
		!strings.Contains(action, "default: \"false\"") {
		t.Fatal("artifact wrapper must default to excluding hidden files")
	}
	if got := strings.Count(action, "include-hidden-files: ${{ inputs.include-hidden-files }}"); got != 2 {
		t.Fatalf("hidden evidence forwarding count = %d, want GitHub.com and GHES upload steps", got)
	}
}

func TestHiddenEvidenceUploadsOptInNarrowly(t *testing.T) {
	tests := []struct {
		path      string
		wantCount int
	}{
		{path: "../.github/workflows/deploy-aks.yml", wantCount: 1},
		{path: "../.github/workflows/deploy-appservice.yml", wantCount: 1},
		{path: "../docs/CICD_INTEGRATION.md", wantCount: 3},
	}
	for _, test := range tests {
		content, err := os.ReadFile(test.path)
		if err != nil {
			t.Fatalf("read %s: %v", test.path, err)
		}
		if got := strings.Count(string(content), "include-hidden-files: true"); got != test.wantCount {
			t.Errorf("%s hidden evidence opt-ins = %d, want %d", test.path, got, test.wantCount)
		}
	}

	readme, err := os.ReadFile("../.github/actions/apexload-run/README.md")
	if err != nil {
		t.Fatalf("read action README: %v", err)
	}
	if !strings.Contains(string(readme), "include-hidden-files: true") ||
		!strings.Contains(string(readme), "do not enable") {
		t.Fatal("action README must document the narrow hidden-evidence opt-in")
	}
}

func TestDashboardBrowserSmokeRequiresRenderedApplication(t *testing.T) {
	content, err := os.ReadFile("../dashboard/e2e/controller-smoke.spec.ts")
	if err != nil {
		t.Fatalf("read dashboard browser smoke: %v", err)
	}
	smoke := string(content)
	for _, marker := range []string{
		"page.on('pageerror'",
		"page.on('response'",
		"!response.ok()",
		"assetResourceTypes.has(response.request().resourceType())",
		"page.locator('#root')).not.toBeEmpty()",
		"page.getByRole('main')).toBeVisible()",
		"name: 'Dashboard'",
		"name: 'Settings'",
		"expect(pageErrors).toEqual([])",
	} {
		if !strings.Contains(smoke, marker) {
			t.Errorf("dashboard browser smoke missing rendered-application marker %q", marker)
		}
	}
}

func TestScheduledSecurityAuditsAllDashboardDependencies(t *testing.T) {
	content, err := os.ReadFile("../.github/workflows/security.yml")
	if err != nil {
		t.Fatalf("read scheduled security workflow: %v", err)
	}
	workflow := string(content)
	if !strings.Contains(workflow, "npm audit --audit-level=high") {
		t.Fatal("scheduled security workflow must audit the complete dashboard dependency graph")
	}
	if strings.Contains(workflow, "npm audit --omit=dev") {
		t.Fatal("scheduled security workflow must not omit vulnerable build and test tooling")
	}
}

func TestPrivilegedManualWorkflowsUseDefaultBranchRepositoryDispatch(t *testing.T) {
	tests := []struct {
		name      string
		filename  string
		events    []string
		contracts []string
	}{
		{
			name:     "Azure infrastructure",
			filename: "infra-azure.yml",
			events:   []string{"azure-infra-plan", "azure-infra-apply"},
			contracts: []string{
				`keys == ["environment"]`,
				`keys == ["environment", "plan_run_attempt", "plan_run_id"]`,
				"github.event.client_payload.plan_run_id",
				"github.event.client_payload.plan_run_attempt",
			},
		},
		{
			name:     "protected protocol integration",
			filename: "protocol-integration.yml",
			events:   []string{"protocol-integration"},
			contracts: []string{
				"schedule:",
				"keys == []",
				"CLIENT_PAYLOAD: ${{ toJSON(github.event.client_payload) }}",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			content, err := os.ReadFile(filepath.Join("../.github/workflows", test.filename))
			if err != nil {
				t.Fatal(err)
			}
			workflow := string(content)
			for _, required := range append(
				[]string{"repository_dispatch:", "ref: ${{ github.sha }}", "refs/heads/main"},
				test.contracts...,
			) {
				if !strings.Contains(workflow, required) {
					t.Errorf("%s missing privileged default-branch contract %q", test.filename, required)
				}
			}
			for _, eventType := range test.events {
				if !strings.Contains(workflow, "- "+eventType) {
					t.Errorf("%s missing repository_dispatch event %q", test.filename, eventType)
				}
			}
			if strings.Contains(workflow, "workflow_dispatch:") {
				t.Errorf("%s permits branch-selected privileged workflow code", test.filename)
			}
		})
	}
}

func TestProtectedScheduledWorkflowsRequireTrustedMain(t *testing.T) {
	approvedActions, err := os.ReadFile("../.github/approved-actions.json")
	if err != nil {
		t.Fatalf("read approved actions: %v", err)
	}
	tests := []struct {
		name     string
		filename string
		job      string
	}{
		{name: "protocol integration", filename: "protocol-integration.yml", job: "live-protocol"},
		{name: "scheduled govulncheck", filename: "security.yml", job: "govulncheck"},
		{name: "scheduled dashboard audit", filename: "security.yml", job: "dashboard-audit"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			workflowBytes, err := os.ReadFile(filepath.Join("../.github/workflows", test.filename))
			if err != nil {
				t.Fatalf("read workflow: %v", err)
			}
			workflow := string(workflowBytes)
			jobMarker := "  " + test.job + ":\n"
			jobStart := strings.Index(workflow, jobMarker)
			if jobStart < 0 {
				t.Fatalf("job %q not found", test.job)
			}
			guard := "    if: github.ref == 'refs/heads/main'\n"
			guardStart := strings.Index(workflow[jobStart:], guard)
			if guardStart < 0 {
				t.Fatalf("job %q is missing trusted-main guard", test.job)
			}
			guardStart += jobStart
			workflow = workflow[:guardStart] + workflow[guardStart+len(guard):]

			root := t.TempDir()
			workflowDir := filepath.Join(root, ".github", "workflows")
			if err := os.MkdirAll(workflowDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".github", "approved-actions.json"), approvedActions, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(workflowDir, test.filename), []byte(workflow), 0o600); err != nil {
				t.Fatal(err)
			}

			command := exec.Command("python3", "ci/validate-github-actions.py")
			command.Dir = "."
			command.Env = append(os.Environ(), "APEXLOAD_WORKFLOW_POLICY_ROOT="+root)
			output, commandErr := command.CombinedOutput()
			if commandErr == nil {
				t.Fatalf("branch-selected protected workflow passed policy:\n%s", output)
			}
			if !strings.Contains(string(output), "must restrict protected scheduled/manual runs") {
				t.Fatalf("trusted-main failure was not explicit:\n%s", output)
			}
		})
	}
}

func TestLegacyRequiredWorkflowsAreRetired(t *testing.T) {
	for _, name := range []string{
		"dashboard-quality.yml",
		"deploy-artifacts-validation.yml",
		"go-protocol-tags.yml",
		"govulncheck.yml",
	} {
		if _, err := os.Stat("../.github/workflows/" + name); !os.IsNotExist(err) {
			t.Errorf("legacy duplicate workflow %s still exists", name)
		}
	}
}

func TestContainerBuildIsSelfContainedAndProfiled(t *testing.T) {
	content, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	dockerfile := string(content)
	// The dashboard builder must run the pinned Node on a digest-pinned Alpine
	// image. Both halves are asserted here as a *property* instead of a literal
	// `node:<version>-alpine<version>@sha256:<digest>` fragment: the literal was
	// redundant with the generic digest-pinning loop below, and its only
	// remaining effect was to fail on a correct pin-and-digest bump — the exact
	// anti-pattern dashboard/scripts/check-node-version.node-test.mjs exists to
	// avoid. That .mjs test owns `node image tag == .nvmrc`; this one owns the
	// container supply-chain contract (alpine variant, full 64-hex digest, and
	// that the pinned image is the stage the dashboard is built in).
	nodeBuilder := regexp.MustCompile(`(?m)^FROM (?:\$\{BASE_REGISTRY\}/)?node:` + regexp.QuoteMeta(pinnedNodeVersion(t)) + `-alpine[0-9.]+@sha256:[0-9a-f]{64} AS dashboard-builder\b`)
	if !nodeBuilder.MatchString(dockerfile) {
		t.Errorf("Dockerfile must build the dashboard on FROM [${BASE_REGISTRY}/]node:%s-alpine<version>@sha256:<64-hex digest> AS dashboard-builder", pinnedNodeVersion(t))
	}
	for _, required := range []string{
		"ARG BASE_REGISTRY=docker.io",
		"golang:1.26.12-alpine3.24@sha256:",
		"FROM ${BASE_REGISTRY}/alpine:3.24@sha256:",
		"AS dashboard-builder",
		"COPY dashboard/scripts/check-node-version.mjs ./dashboard/scripts/check-node-version.mjs",
		"npm --prefix dashboard run check:node",
		"npm --prefix dashboard ci --ignore-scripts",
		"COPY docs/API_USER_GUIDE.md ./docs/API_USER_GUIDE.md",
		"COPY docs/APPLICATION_USER_GUIDE.md ./docs/APPLICATION_USER_GUIDE.md",
		"COPY docs/ADMIN_USER_GUIDE.md ./docs/ADMIN_USER_GUIDE.md",
		"APEXLOAD_UX_VERSION=\"${VERSION}\" APEXLOAD_UX_BUILD_TIME=\"${BUILD_TIME}\"",
		"node_modules/playwright-core-go/package.json",
		"COPY --from=dashboard-builder /src/dashboard/node_modules/playwright-core-go/ /opt/playwright-driver/package/",
		"COPY --from=dashboard-builder /src/pkg/api/static/ ./pkg/api/static/",
		"ARG GO_BUILD_TAGS=standard",
		"jms_solace_real,jms_servicebus_real,kafka_real,eventhubs_real",
		"unsupported GO_BUILD_TAGS profile",
	} {
		if !strings.Contains(dockerfile, required) && !(strings.HasPrefix(required, "COPY docs/") && strings.Contains(dockerfile, "COPY docs/*.md ./docs/")) {
			t.Errorf("Dockerfile missing required contract fragment %q", required)
		}
	}
	if strings.Contains(dockerfile, "npm install --prefix /opt/playwright-driver") {
		t.Fatal("Dockerfile must copy the lockfile-resolved Playwright driver instead of fetching it in the runtime stage")
	}
	for _, line := range strings.Split(dockerfile, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.EqualFold(fields[0], "FROM") {
			continue
		}
		if !strings.Contains(fields[1], "@sha256:") {
			t.Errorf("release Dockerfile base image is not digest-pinned: %s", line)
		}
	}
	dockerIgnore, err := os.ReadFile("../.dockerignore")
	if err != nil {
		t.Fatalf("read .dockerignore: %v", err)
	}
	if !regexp.MustCompile(`(?m)^pkg/api/static/$`).Match(dockerIgnore) {
		t.Fatal("Docker context must exclude stale embedded dashboard output")
	}
	codeowners, err := os.ReadFile("../.github/CODEOWNERS")
	if err != nil {
		t.Fatalf("read CODEOWNERS: %v", err)
	}
	if !regexp.MustCompile(`(?m)^/\.dockerignore\s+@JasonCzech$`).Match(codeowners) {
		t.Fatal("container context boundary must require repository-owner review")
	}
	if !regexp.MustCompile(`(?m)^/\.github/CODEOWNERS\s+@JasonCzech$`).Match(codeowners) {
		t.Fatal("CODEOWNERS must protect its own supply-chain review boundary")
	}

	packageJSON, err := os.ReadFile("../dashboard/package.json")
	if err != nil {
		t.Fatalf("read dashboard package.json: %v", err)
	}
	moduleDirCommand := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/mxschmitt/playwright-go")
	moduleDirCommand.Dir = ".."
	moduleDirOutput, err := moduleDirCommand.CombinedOutput()
	if err != nil {
		t.Fatalf("resolve playwright-go module directory: %v\n%s", err, moduleDirOutput)
	}
	moduleDir := strings.TrimSpace(string(moduleDirOutput))
	driverSource, err := os.ReadFile(filepath.Join(moduleDir, "run.go"))
	if err != nil {
		t.Fatalf("read playwright-go driver source: %v", err)
	}
	driverVersionMatch := regexp.MustCompile(`(?m)^\s*playwrightCliVersion\s*=\s*"([^"]+)"`).FindSubmatch(driverSource)
	if len(driverVersionMatch) != 2 {
		t.Fatal("playwright-go driver source does not declare playwrightCliVersion")
	}
	wantDriverVersion := string(driverVersionMatch[1])

	dockerVersionMatch := regexp.MustCompile(`(?m)^ARG PLAYWRIGHT_DRIVER_VERSION=([^[:space:]]+)$`).FindStringSubmatch(dockerfile)
	gotDockerVersion := ""
	if len(dockerVersionMatch) == 2 {
		gotDockerVersion = dockerVersionMatch[1]
	}
	if gotDockerVersion != wantDriverVersion {
		t.Fatalf("Docker Playwright driver version = %q, playwright-go requires %q", gotDockerVersion, wantDriverVersion)
	}

	var dashboardManifest struct {
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(packageJSON, &dashboardManifest); err != nil {
		t.Fatalf("decode dashboard package.json: %v", err)
	}
	wantDriverAlias := "npm:playwright-core@" + wantDriverVersion
	if got := dashboardManifest.DevDependencies["playwright-core-go"]; got != wantDriverAlias {
		t.Fatalf("dashboard Playwright driver alias = %q, want %q", got, wantDriverAlias)
	}

	packageLock, err := os.ReadFile("../dashboard/package-lock.json")
	if err != nil {
		t.Fatalf("read dashboard package-lock.json: %v", err)
	}
	var dashboardLock struct {
		Packages map[string]struct {
			Version string `json:"version"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(packageLock, &dashboardLock); err != nil {
		t.Fatalf("decode dashboard package-lock.json: %v", err)
	}
	if got := dashboardLock.Packages["node_modules/playwright-core-go"].Version; got != wantDriverVersion {
		t.Fatalf("locked Playwright driver version = %q, playwright-go requires %q", got, wantDriverVersion)
	}

	moduleVersionCommand := exec.Command("go", "list", "-m", "-f", "{{.Version}}", "github.com/mxschmitt/playwright-go")
	moduleVersionCommand.Dir = ".."
	moduleVersionOutput, err := moduleVersionCommand.CombinedOutput()
	if err != nil {
		t.Fatalf("resolve playwright-go module version: %v\n%s", err, moduleVersionOutput)
	}
	workflow, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read CI workflow: %v", err)
	}
	wantInstaller := "github.com/mxschmitt/playwright-go/cmd/playwright@" + strings.TrimSpace(string(moduleVersionOutput)) + " install"
	if !strings.Contains(string(workflow), wantInstaller) {
		t.Fatalf("CI Playwright installer must match go.mod module version: missing %q", wantInstaller)
	}
}

// testsBuiltWith finds the tests of this repository that are only compiled with a build
// tag, by package directory.
func testsBuiltWith(t *testing.T, tag string) map[string][]string {
	t.Helper()
	found := map[string][]string{}
	constraint := regexp.MustCompile(`(?m)^//go:build (?:.*[^!\w])?` + tag + `\b`)
	function := regexp.MustCompile(`(?m)^func (Test[A-Z]\w*)\(t \*testing\.T\)`)
	for _, root := range []string{"cmd", "pkg", "runners"} {
		err := filepath.WalkDir(filepath.Join("..", root), func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, "_test.go") {
				if err == nil && entry.IsDir() && entry.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil || !constraint.Match(data) {
				return err
			}
			dir := "./" + filepath.ToSlash(strings.TrimPrefix(filepath.Dir(path), ".."+string(filepath.Separator)))
			for _, match := range function.FindAllStringSubmatch(string(data), -1) {
				found[dir] = append(found[dir], match[1])
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

// A test that no lane's filter selects never runs, and nobody is told: go test passes
// when nothing matches. Every test of the native analytics build has to be selected by the
// desktop workflow or by an opt-in suite that is built with its tag.
func TestNativeAnalyticsTestsAreEachSelected(t *testing.T) {
	type lane struct {
		packages string
		run      *regexp.Regexp
	}
	var lanes []lane
	filter := regexp.MustCompile(`--?run '?([^' ]+)'?`)
	for _, path := range []string{"../.github/workflows/desktop.yml", "run-optin-suites.sh"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			run := filter.FindStringSubmatch(line)
			if !strings.Contains(line, "analytics_duckdb") || run == nil {
				continue
			}
			if strings.Contains(line, "go-test-api.sh") {
				line += " ./pkg/api"
			}
			lanes = append(lanes, lane{line, regexp.MustCompile(run[1])})
		}
	}
	tests := testsBuiltWith(t, "analytics_duckdb")
	if len(lanes) < 5 || len(tests["./pkg/api"]) < 20 {
		t.Fatalf("%d lanes and %d packages: this test looks in the wrong place", len(lanes), len(tests))
	}
	for dir, names := range tests {
		for _, name := range names {
			selected := false
			for _, l := range lanes {
				selected = selected || l.run.MatchString(name) && (strings.Contains(l.packages, dir) || strings.HasPrefix(dir, "./pkg/analysis/") && strings.Contains(l.packages, "./pkg/analysis/..."))
			}
			if !selected {
				t.Errorf("%s: %s is selected by no lane", dir, name)
			}
		}
	}
}

// Every tagged test in every package must run, including new
// regression tests whose names have not been added to an explicit selector.
func TestPostgresSuitesAreNotSilentlyFiltered(t *testing.T) {
	for _, path := range []string{"../.github/workflows/ci.yml", "run-optin-suites.sh", "ci-local.sh"} {
		t.Run(path, func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			// A package whose tagged tests no command names has tests that never run.
			for dir := range testsBuiltWith(t, "postgres_integration") {
				named := false
				for _, command := range regexp.MustCompile(`go test -tags postgres_integration[^\n]+`).FindAllString(text, -1) {
					named = named || !strings.Contains(command, "-run") && regexp.MustCompile(regexp.QuoteMeta(dir)+`(\s|$)`).MatchString(command)
				}
				if dir == "./pkg/api" && strings.HasSuffix(path, ".yml") {
					named = true // by scripts/ci/go-test-api.sh, below
				}
				if !named {
					t.Errorf("no PostgreSQL command runs all of %s", dir)
				}
			}
			full := func(command, timeout string) bool {
				return strings.Contains(command, "-timeout="+timeout) && !strings.Contains(command, "-run") && !strings.Contains(command, "-skip")
			}
			command := regexp.MustCompile(`go test -tags postgres_integration[^\n]+`).FindString(text)
			if strings.HasSuffix(path, ".yml") {
				// CI compiles pkg/api in groups that fit the runner; the runner
				// script runs every group's tests unless given --run.
				api := regexp.MustCompile(`scripts/ci/go-test-api\.sh --tags postgres_integration[^\n]*`).FindString(text)
				if !strings.HasSuffix(strings.TrimSpace(command), "./pkg/storage") || !full(command, "150m") || !full(api, "35m") || strings.Contains(api, "--lane") {
					t.Fatalf("PostgreSQL lane must run both full active suites with a deadline: %q and %q", command, api)
				}
			} else if !strings.Contains(command, "./pkg/storage ./pkg/api") || !full(command, "150m") {
				t.Fatalf("PostgreSQL lane must run both full active suites with a deadline: %q", command)
			}
			if strings.HasSuffix(path, ".yml") {
				job := regexp.MustCompile(`(?s)\n  deployment-artifacts:.*?\n  containers:`).FindString(string(data))
				limit := regexp.MustCompile(`timeout-minutes: (\d+)`).FindStringSubmatch(job)
				if len(limit) != 2 {
					t.Fatal("PostgreSQL job is missing its wall-clock budget")
				}
				minutes, _ := strconv.Atoi(limit[1])
				// pkg/api's tagged suite now compiles each of its groups in turn.
				if minutes < 300 {
					t.Fatal("job deadline cannot fit the storage suite, pkg/api's grouped suite and the soak plus build/setup")
				}
			}
		})
	}
}

func TestDocumentationDiscoveryExcludesColdArchivesAndDeletedSources(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is required")
	}
	check := `import importlib.util
from pathlib import Path
from unittest.mock import patch
spec = importlib.util.spec_from_file_location("check_docs", "scripts/check-docs.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
with patch.object(module, "git_files", return_value=[Path("README.md"), Path("_retired/bruno-runner/README.md"), Path("runners/bruno/NOTICE.md")]):
    assert module.active_markdown_files() == [Path("README.md")]
assert "_retired" in Path(".dockerignore").read_text()
assert "_retired" in Path("pytest.ini").read_text()
`
	cmd := exec.Command(python, "-c", check)
	cmd.Dir = ".."
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("documentation/archive discovery: %v\n%s", err, output)
	}
}

// The cheap ownership gate must remain required and independent of the large
// API/storage suites; filtering API tests alone still compiles that package.
func TestContentConcurrencyGateIsRequiredAndIndependent(t *testing.T) {
	data, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(data)
	start := strings.Index(workflow, "  content-concurrency:\n")
	if start < 0 {
		t.Fatal("content concurrency job missing")
	}
	end := strings.Index(workflow[start:], "  go-tests:\n")
	if end < 0 {
		t.Fatal("following Go job missing")
	}
	job := workflow[start : start+end]
	for _, fragment := range []string{"timeout-minutes: 10", "-race -shuffle=on -count=20 -timeout=2m -json", "./pkg/contentmutation ./cmd/apexctl/internal/ciclient", "content-concurrency.json"} {
		if !strings.Contains(job, fragment) {
			t.Errorf("ownership gate missing %q", fragment)
		}
	}
	for _, forbidden := range []string{"npm ", "playwright", "./pkg/api", "./pkg/storage", "go test ./..."} {
		if strings.Contains(job, forbidden) {
			t.Errorf("ownership gate depends on %q", forbidden)
		}
	}
	if !strings.Contains(workflow, "      - content-concurrency\n") || !strings.Contains(workflow, "go-tests content-concurrency build") {
		t.Fatal("ownership gate is absent from required aggregation")
	}
}

func TestTestFilesAreTrackedInGitAndExcludedFromDeployments(t *testing.T) {
	// 1. Representative source test files and fixtures must never be ignored by
	// .gitignore so they remain part of GitHub sync.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	representativeTests := []string{
		"scripts/github_actions_ci_test.go",
		"deployments/k8s/deployment_artifacts_test.go",
		"dashboard/src/helpContent.test.ts",
		"dashboard/e2e/workflow-local-auth.spec.ts",
		"dashboard/scripts/check-bundle-budget.node-test.mjs",
		"deployments/azure/appservice/launcher.test.js",
		"pkg/convert/enterprisearchive/testdata/source_c_functions_26_1.txt",
	}
	for _, relPath := range representativeTests {
		if _, err := os.Stat(filepath.Join("..", relPath)); err != nil {
			t.Fatalf("expected tracked test/fixture path %s to exist: %v", relPath, err)
		}
		cmd := exec.Command("git", "check-ignore", relPath)
		cmd.Dir = ".."
		output, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("git check-ignore matched %s (%s); test files must stay included in GitHub sync", relPath, strings.TrimSpace(string(output)))
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("git check-ignore %s failed unexpectedly (%v): %s", relPath, err, output)
		}
	}

	// 2. .dockerignore must evaluate sequentially so test files/suites/harnesses
	// are excluded while keeping production //go:embed targets and runtime sources.
	dockerIgnoreBytes, err := os.ReadFile("../.dockerignore")
	if err != nil {
		t.Fatalf("read .dockerignore: %v", err)
	}
	rules := parseDockerIgnoreRules(t, string(dockerIgnoreBytes))

	mustInclude := []string{
		"cmd/controller/main.go",
		"dashboard/src/components/commandCenterPrototypeFixtures.ts",
		"pkg/convert/enterprisearchive/testdata/source_c_functions_26_1.txt",
		"pkg/convert/enterprisearchive/testdata/sapgui_functions_26_1.txt",
		"pkg/convert/enterprisearchive/testdata/web_http_functions_26_1.txt",
		"pkg/convert/enterprisearchive/testdata/java_lr_functions_26_1.txt",
		"pkg/protocol/browser/third_party/web_vitals/web-vitals-5.1.0.iife.js",
		"pkg/api/apidocs/swagger.yaml",
		"pkg/api/apidocs/api-endpoint-catalog.json",
		"pkg/recorder/browser/capture.js",
		"pkg/api/cloudtest_parity_catalog.json",
	}
	for _, relPath := range mustInclude {
		if dockerIgnoreExcludes(rules, relPath) {
			t.Errorf(".dockerignore unexpectedly excludes required production path %s", relPath)
		}
	}

	mustExclude := []string{
		"pkg/api/server_test.go",
		"scripts/github_actions_ci_test.go",
		"pkg/convert/enterprisearchive/testdata/lr_web_parity/README.md",
		"pkg/api/testdata/runtime_credential_leaves.json",
		"testdata/sample.json",
		"pkg/internal/paritytest/paritytest.go",
		"pkg/internal/extractiontest/corpus.go",
		"pkg/internal/aurafixture/fixture.go",
		"dashboard/src/helpContent.test.ts",
		"dashboard/src/components/SettingsPage.test.tsx",
		"dashboard/src/components/runtimeTabs/overrideTabTestHarness.tsx",
		"dashboard/src/components/runtimeTabs/groupEditorTestNavigation.ts",
		"dashboard/src/components/__fixtures__/debugLoadAmplification.ts",
		"dashboard/src/components/catalogActionFormFixture.ts",
		"dashboard/src/test/vitestSetup.ts",
		"dashboard/e2e/workflow-local-auth.spec.ts",
		"dashboard/e2e-recording/smoke.spec.ts",
		"dashboard/scripts/check-bundle-budget.node-test.mjs",
		"mcp/tests/test_server.py",
		"deployments/azure/terraform/tests/main.tftest.hcl",
		"deployments/aws/terraform/tests/main.tftest.hcl",
		"deployments/azure/appservice/launcher.test.js",
	}
	for _, relPath := range mustExclude {
		if !dockerIgnoreExcludes(rules, relPath) {
			t.Errorf(".dockerignore failed to exclude test/fixture path %s", relPath)
		}
	}

	// 3. Dockerfiles must copy every deployment Help README referenced in the
	// catalog individually rather than entire deployment trees containing tests.
	catalogBytes, err := os.ReadFile("../docs/help-content-catalog.json")
	if err != nil {
		t.Fatalf("read docs/help-content-catalog.json: %v", err)
	}
	var catalog []struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(catalogBytes, &catalog); err != nil {
		t.Fatalf("parse docs/help-content-catalog.json: %v", err)
	}
	deploymentDocs := make(map[string]bool)
	for _, article := range catalog {
		if strings.HasPrefix(article.Path, "deployments/") {
			deploymentDocs[article.Path] = true
		}
	}
	if len(deploymentDocs) == 0 {
		t.Fatal("expected deployments/ Help articles in docs/help-content-catalog.json")
	}
	for _, dockerfilePath := range []string{"../Dockerfile", "../Dockerfile.controller"} {
		contentBytes, err := os.ReadFile(dockerfilePath)
		if err != nil {
			t.Fatalf("read %s: %v", dockerfilePath, err)
		}
		content := string(contentBytes)
		for _, forbidden := range []string{
			"COPY deployments/ ./deployments/",
			"COPY deployments/docker/ ./deployments/docker/",
			"COPY deployments/helm/ ./deployments/helm/",
			"COPY deployments/k8s/ ./deployments/k8s/",
			"COPY deployments/azure/ ./deployments/azure/",
			"COPY deployments/aws/ ./deployments/aws/",
		} {
			if strings.Contains(content, forbidden) {
				t.Errorf("%s copies full deployment directory (%q) instead of individual Help READMEs", dockerfilePath, forbidden)
			}
		}
		for docPath := range deploymentDocs {
			requiredCopy := "COPY " + docPath + " ./" + docPath
			if !strings.Contains(content, requiredCopy) {
				t.Errorf("%s missing bundled Help doc copy %q", dockerfilePath, requiredCopy)
			}
		}
	}

	// 4. Dashboard production build must typecheck tsconfig.build.json (excluding
	// test files and harnesses) while npm run typecheck keeps checking app and test tsconfigs.
	tsconfigBuildBytes, err := os.ReadFile("../dashboard/tsconfig.build.json")
	if err != nil {
		t.Fatalf("read dashboard/tsconfig.build.json: %v", err)
	}
	var tsconfigBuild struct {
		Extends string   `json:"extends"`
		Exclude []string `json:"exclude"`
	}
	if err := json.Unmarshal(tsconfigBuildBytes, &tsconfigBuild); err != nil {
		t.Fatalf("parse dashboard/tsconfig.build.json: %v", err)
	}
	if tsconfigBuild.Extends != "./tsconfig.json" {
		t.Fatalf("dashboard/tsconfig.build.json extends = %q, want ./tsconfig.json", tsconfigBuild.Extends)
	}
	excludedSet := make(map[string]bool, len(tsconfigBuild.Exclude))
	for _, pattern := range tsconfigBuild.Exclude {
		excludedSet[pattern] = true
	}
	for _, required := range []string{
		"src/**/*.test.ts",
		"src/**/*.test.tsx",
		"src/**/*.test.mts",
		"src/**/*.spec.ts",
		"src/**/*.spec.tsx",
		"src/**/*.spec.mts",
		"src/test/**",
		"src/**/__tests__/**",
		"src/**/__fixtures__/**",
		"src/**/overrideTabTestHarness.tsx",
		"src/**/groupEditorTestNavigation.ts",
	} {
		if !excludedSet[required] {
			t.Errorf("dashboard/tsconfig.build.json missing exclude pattern %q", required)
		}
	}

	packageBytes, err := os.ReadFile("../dashboard/package.json")
	if err != nil {
		t.Fatalf("read dashboard/package.json: %v", err)
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(packageBytes, &pkg); err != nil {
		t.Fatalf("parse dashboard/package.json: %v", err)
	}
	if !strings.Contains(pkg.Scripts["build"], "-p tsconfig.build.json") {
		t.Errorf("dashboard build script %q must use tsconfig.build.json", pkg.Scripts["build"])
	}
	if !strings.Contains(pkg.Scripts["typecheck"], "-p tsconfig.json") || !strings.Contains(pkg.Scripts["typecheck"], "-p tsconfig.node.json") {
		t.Errorf("dashboard typecheck script %q must keep checking tsconfig.json and tsconfig.node.json", pkg.Scripts["typecheck"])
	}

	// 5. Helm packaging and release artifact archive verification must reject test files.
	helmIgnoreBytes, err := os.ReadFile("../deployments/helm/apexload/.helmignore")
	if err != nil {
		t.Fatalf("read deployments/helm/apexload/.helmignore: %v", err)
	}
	helmIgnore := string(helmIgnoreBytes)
	for _, required := range []string{"*_test.go", "*.test", "*.test.*", "*.spec", "*.spec.*", "*.node-test.mjs", "test_*.py", "*_test.py", "testdata/", "tests/", "__tests__/", "__fixtures__/", "e2e/", "e2e-recording/"} {
		if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(required) + `$`).MatchString(helmIgnore) {
			t.Errorf("deployments/helm/apexload/.helmignore missing %q", required)
		}
	}

	buildArtifactsBytes, err := os.ReadFile("release/build-artifacts.sh")
	if err != nil {
		t.Fatalf("read scripts/release/build-artifacts.sh: %v", err)
	}
	fnMatch := regexp.MustCompile(`(?ms)^assert_no_test_entries_in_archive\(\) \{.*?^\}`).FindString(string(buildArtifactsBytes))
	if fnMatch == "" {
		t.Fatal("scripts/release/build-artifacts.sh missing assert_no_test_entries_in_archive function")
	}

	tempDir := t.TempDir()
	cleanTar := writeSyntheticTarGz(t, filepath.Join(tempDir, "clean.tar.gz"), []string{"controller", "generator"})
	cleanHelm := writeSyntheticTarGz(t, filepath.Join(tempDir, "clean.tgz"), []string{"apexload/Chart.yaml", "apexload/values.schema.json"})
	cleanZip := writeSyntheticZip(t, filepath.Join(tempDir, "clean.zip"), []string{"launcher.js", "package.json", "bin/controller"})
	for _, archivePath := range []string{cleanTar, cleanHelm, cleanZip} {
		if out, err := runArchiveTestCheck(fnMatch, archivePath); err != nil {
			t.Fatalf("clean archive %s rejected by assert_no_test_entries_in_archive: %v\n%s", archivePath, err, out)
		}
	}

	dirtyCases := []struct {
		name  string
		kind  string
		entry string
	}{
		{name: "go test in tar.gz", kind: "tar.gz", entry: "pkg/server_test.go"},
		{name: "compiled go test binary in tar.gz", kind: "tar.gz", entry: "bin/api.test"},
		{name: "testdata in tgz", kind: "tgz", entry: "apexload/testdata/values.yaml"},
		{name: "tests dir in tgz", kind: "tgz", entry: "apexload/templates/tests/test-connection.yaml"},
		{name: "__tests__ dir in tgz", kind: "tgz", entry: "apexload/templates/__tests__/helpers.yaml"},
		{name: "__fixtures__ dir in tgz", kind: "tgz", entry: "apexload/templates/__fixtures__/values.yaml"},
		{name: "js test in zip", kind: "zip", entry: "launcher.test.js"},
		{name: "node test in zip", kind: "zip", entry: "check.node-test.mjs"},
		{name: "e2e dir in zip", kind: "zip", entry: "e2e/smoke.spec.ts"},
		{name: "python test in zip", kind: "zip", entry: "test_helper.py"},
	}
	for _, tc := range dirtyCases {
		archivePath := filepath.Join(tempDir, strings.ReplaceAll(tc.name, " ", "_")+"."+tc.kind)
		if tc.kind == "zip" {
			writeSyntheticZip(t, archivePath, []string{"launcher.js", tc.entry})
		} else {
			writeSyntheticTarGz(t, archivePath, []string{"Chart.yaml", tc.entry})
		}
		out, err := runArchiveTestCheck(fnMatch, archivePath)
		if err == nil {
			t.Fatalf("%s (%s) was unexpectedly accepted by assert_no_test_entries_in_archive:\n%s", tc.name, tc.entry, out)
		}
		if !strings.Contains(out, "unexpectedly contains test files") {
			t.Fatalf("%s (%s) failed for unexpected reason instead of test-entry rejection:\n%s", tc.name, tc.entry, out)
		}
	}
}

type dockerIgnoreRule struct {
	negated bool
	re      *regexp.Regexp
}

func parseDockerIgnoreRules(t *testing.T, content string) []dockerIgnoreRule {
	t.Helper()
	var rules []dockerIgnoreRule
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		negated := strings.HasPrefix(line, "!")
		if negated {
			line = strings.TrimSpace(strings.TrimPrefix(line, "!"))
		}
		line = strings.TrimPrefix(line, "./")
		line = strings.TrimPrefix(line, "/")
		line = strings.TrimSuffix(line, "/")
		if line == "" {
			continue
		}
		rules = append(rules, dockerIgnoreRule{
			negated: negated,
			re:      dockerPatternToRegex(t, line),
		})
	}
	return rules
}

func dockerPatternToRegex(t *testing.T, pattern string) *regexp.Regexp {
	t.Helper()
	var b strings.Builder
	b.WriteByte('^')
	for i := 0; i < len(pattern); {
		if strings.HasPrefix(pattern[i:], "**/") {
			b.WriteString("(?:.+/)?")
			i += 3
			continue
		}
		if strings.HasPrefix(pattern[i:], "/**") && i+3 == len(pattern) {
			b.WriteString("/.+")
			i += 3
			continue
		}
		if strings.HasPrefix(pattern[i:], "**") {
			b.WriteString(".*")
			i += 2
			continue
		}
		switch pattern[i] {
		case '*':
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
		i++
	}
	b.WriteByte('$')
	re, err := regexp.Compile(b.String())
	if err != nil {
		t.Fatalf("compile dockerignore pattern %q -> %q: %v", pattern, b.String(), err)
	}
	return re
}

func dockerIgnoreExcludes(rules []dockerIgnoreRule, relPath string) bool {
	parts := strings.Split(relPath, "/")
	prefixes := make([]string, 0, len(parts))
	for i := 1; i <= len(parts); i++ {
		prefixes = append(prefixes, strings.Join(parts[:i], "/"))
	}
	excluded := false
	for _, rule := range rules {
		for _, prefix := range prefixes {
			if rule.re.MatchString(prefix) {
				excluded = !rule.negated
				break
			}
		}
	}
	return excluded
}

func writeSyntheticTarGz(t *testing.T, path string, entries []string) string {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for _, entry := range entries {
		hdr := &tar.Header{Name: entry, Mode: 0o644, Size: 2}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", entry, err)
		}
		if _, err := tw.Write([]byte("ok")); err != nil {
			t.Fatalf("write tar body %s: %v", entry, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar writer %s: %v", path, err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip writer %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close archive file %s: %v", path, err)
	}
	return path
}

func writeSyntheticZip(t *testing.T, path string, entries []string) string {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	zw := zip.NewWriter(f)
	for _, entry := range entries {
		w, err := zw.Create(entry)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", entry, err)
		}
		if _, err := w.Write([]byte("ok")); err != nil {
			t.Fatalf("write zip body %s: %v", entry, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip writer %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close zip file %s: %v", path, err)
	}
	return path
}

func runArchiveTestCheck(fnDef, archivePath string) (string, error) {
	script := "set -euo pipefail\ndie() { printf '%s\\n' \"$*\" >&2; exit 1; }\n" + fnDef + "\nassert_no_test_entries_in_archive \"$1\"\n"
	cmd := exec.Command("bash", "-c", script, "bash", archivePath)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestGroupedGoLint(t *testing.T) {
	for _, fail := range []string{"", "missing", "second"} {
		t.Run("failure_"+fail, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range map[string]string{
				"go": `[[ "$*" == 'run ./cmd/apitestshards -lint -out '* ]]
if [[ "$FAIL" != missing ]]; then
  touch "$5"/group-{1,2,3}.overlay.json
fi`,
				"golangci-lint": `[[ "$GOFLAGS" == *"-gcflags=github.com/jasonczech/apexload/pkg/api=-N -l"* ]]
[[ "$GOFLAGS" == *"-overlay="* ]]
echo "$* ${GOFLAGS##*/group-}" >> "$LOG"
if [[ "$FAIL" == second && "$GOFLAGS" == *group-2.* ]]; then exit 1; fi`,
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/usr/bin/env bash\nset -eu\n"+body+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			log := filepath.Join(dir, "log")
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("RUNNER_TEMP", dir)
			t.Setenv("LOG", log)
			t.Setenv("FAIL", fail)
			out, err := exec.Command("bash", "ci/lint-go.sh").CombinedOutput()
			if (err != nil) != (fail != "") {
				t.Fatalf("lint: %v, %s", err, out)
			}
			lines, err := os.ReadFile(log)
			if fail == "missing" {
				if !os.IsNotExist(err) {
					t.Fatal("lint ran without a plan")
				}
				return
			}
			want := "run --timeout=30m ./... 1.overlay.json'\nrun --timeout=30m ./pkg/api 2.overlay.json'\n"
			if fail == "" {
				want += "run --timeout=30m ./pkg/api 3.overlay.json'\n"
			}
			if err != nil || string(lines) != want {
				t.Fatalf("lint calls %q, %v, want %q", lines, err, want)
			}
		})
	}
}
