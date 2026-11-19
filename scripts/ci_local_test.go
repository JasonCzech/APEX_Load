package scripts_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCILocalCLIHelpAndUnknownFlagContract(t *testing.T) {
	scriptAbs, err := filepath.Abs("./ci-local.sh")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		dir  string
		arg  string
	}{
		{name: "from scripts dir", dir: ".", arg: "./ci-local.sh"},
		{name: "from outside temp dir", dir: t.TempDir(), arg: scriptAbs},
	} {
		t.Run(tc.name, func(t *testing.T) {
			helpCmd := exec.Command("bash", tc.arg, "--help")
			helpCmd.Dir = tc.dir
			helpOut, runErr := helpCmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("ci-local.sh --help failed: %v\n%s", runErr, helpOut)
			}
			for _, flag := range []string{"--full", "--all-go", "--postgres", "--e2e", "--recording", "--rebuild-static", "--offline"} {
				if !strings.Contains(string(helpOut), flag) {
					t.Errorf("ci-local.sh --help missing flag %q:\n%s", flag, helpOut)
				}
			}
		})
	}

	badCmd := exec.Command("bash", scriptAbs, "--definitely-unknown-flag")
	badCmd.Dir = t.TempDir()
	badOut, err := badCmd.CombinedOutput()
	if err == nil {
		t.Fatalf("ci-local.sh accepted unknown flag:\n%s", badOut)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("unknown flag exit = %v, want exit code 2:\n%s", err, badOut)
	}
}

func TestPrePushHookForwardsFlagsAndHonorsEscapeHatch(t *testing.T) {
	hookBytes, err := os.ReadFile("./git-hooks/pre-push")
	if err != nil {
		t.Fatalf("read pre-push hook: %v", err)
	}

	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(repo, "scripts", "git-hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(repo, "scripts", "git-hooks", "pre-push")
	if err := os.WriteFile(hookPath, hookBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	argsFile := filepath.Join(repo, "invoked-args.txt")
	stub := "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" > \"" + argsFile + "\"\n"
	if err := os.WriteFile(filepath.Join(repo, "scripts", "ci-local.sh"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}

	skipCmd := exec.Command("bash", hookPath)
	skipCmd.Dir = repo
	skipCmd.Env = append(os.Environ(), "APEXLOAD_SKIP_PRE_PUSH=1")
	if out, err := skipCmd.CombinedOutput(); err != nil {
		t.Fatalf("pre-push skip failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(argsFile); !os.IsNotExist(err) {
		t.Fatal("APEXLOAD_SKIP_PRE_PUSH=1 still invoked ci-local.sh")
	}

	defaultCmd := exec.Command("bash", hookPath)
	defaultCmd.Dir = repo
	if out, err := defaultCmd.CombinedOutput(); err != nil {
		t.Fatalf("default pre-push failed: %v\n%s", err, out)
	}
	gotDefault, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(gotDefault)) != "--pre-push" {
		t.Fatalf("default pre-push args = %q, want %q", strings.TrimSpace(string(gotDefault)), "--pre-push")
	}

	fullCmd := exec.Command("bash", hookPath)
	fullCmd.Dir = repo
	fullCmd.Env = append(os.Environ(), "APEXLOAD_PRE_PUSH_FULL=1")
	if out, err := fullCmd.CombinedOutput(); err != nil {
		t.Fatalf("full pre-push failed: %v\n%s", err, out)
	}
	gotFull, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(gotFull)) != "--pre-push --full" {
		t.Fatalf("full pre-push args = %q, want %q", strings.TrimSpace(string(gotFull)), "--pre-push --full")
	}
}

func TestCILocalOfflineSkipsGovulncheckBootstrapAndFailsCleanlyWhenToolsMissing(t *testing.T) {
	ciBytes, err := os.ReadFile("./ci-local.sh")
	if err != nil {
		t.Fatal(err)
	}
	nvmrcBytes, err := os.ReadFile("../.nvmrc")
	if err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(repo, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(repo, "scripts", "ci-local.sh")
	if err := os.WriteFile(scriptPath, ciBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".nvmrc"), nvmrcBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	binDir := t.TempDir()
	for _, sysTool := range []string{"bash", "git", "uname", "tr", "sed", "mkdir", "mktemp", "rm", "find", "dirname", "basename", "grep"} {
		target, lookErr := exec.LookPath(sysTool)
		if lookErr != nil {
			t.Fatalf("locate %s: %v", sysTool, lookErr)
		}
		if symErr := os.Symlink(target, filepath.Join(binDir, sysTool)); symErr != nil {
			t.Fatal(symErr)
		}
	}

	// 1. Missing pinned Node in --offline fails immediately before network download.
	cmd := exec.Command(filepath.Join(binDir, "bash"), scriptPath, "--offline")
	cmd.Dir = repo
	cmd.Env = []string{"PATH=" + binDir, "HOME=" + repo, "TMPDIR=" + os.TempDir()}
	out, runErr := cmd.CombinedOutput()
	if runErr == nil || !strings.Contains(string(out), "ERROR: --offline set and Node.js") {
		t.Fatalf("expected offline Node.js error, got err=%v:\n%s", runErr, out)
	}

	// 2. With stubbed Node + golangci-lint (and NO govulncheck), --offline skips ensure_govulncheck
	// and reaches Step 1 (failing on missing python3 rather than govulncheck).
	pinnedNode := strings.TrimPrefix(strings.TrimSpace(string(nvmrcBytes)), "v")
	nodeStub := "#!" + filepath.Join(binDir, "bash") + "\nprintf '%s\\n' '" + pinnedNode + "'\n"
	if err := os.WriteFile(filepath.Join(binDir, "node"), []byte(nodeStub), 0o755); err != nil {
		t.Fatal(err)
	}
	lintStub := "#!" + filepath.Join(binDir, "bash") + "\nprintf 'golangci-lint has version 2.12.2\\n'\n"
	if err := os.WriteFile(filepath.Join(binDir, "golangci-lint"), []byte(lintStub), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd2 := exec.Command(filepath.Join(binDir, "bash"), scriptPath, "--offline")
	cmd2.Dir = repo
	cmd2.Env = []string{"PATH=" + binDir, "HOME=" + repo, "TMPDIR=" + os.TempDir()}
	out2, _ := cmd2.CombinedOutput()
	if strings.Contains(string(out2), "govulncheck") {
		t.Fatalf("--offline still attempted govulncheck bootstrap:\n%s", out2)
	}
	if !strings.Contains(string(out2), "1/7 Workflow & shell policy") {
		t.Fatalf("expected --offline to advance past tool bootstrap to Step 1:\n%s", out2)
	}
}

func TestCILocalDashboardStaticSyncContract(t *testing.T) {
	ciBytes, err := os.ReadFile("./ci-local.sh")
	if err != nil {
		t.Fatal(err)
	}

	writeRepoFile := func(t *testing.T, repo, rel, content string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if mkErr := os.MkdirAll(filepath.Dir(full), 0o755); mkErr != nil {
			t.Fatal(mkErr)
		}
		if wrErr := os.WriteFile(full, []byte(content), 0o644); wrErr != nil {
			t.Fatal(wrErr)
		}
	}

	setupRepo := func(t *testing.T) string {
		t.Helper()
		repo := t.TempDir()
		runGit(t, repo, "init", "-b", "main")
		runGit(t, repo, "config", "user.email", "ci@example.invalid")
		runGit(t, repo, "config", "user.name", "CI")
		writeRepoFile(t, repo, ".gitignore", ".bin/\npkg/api/static/index.html\npkg/api/static/assets/\n")
		writeRepoFile(t, repo, "scripts/ci-local.sh", string(ciBytes))
		if chErr := os.Chmod(filepath.Join(repo, "scripts", "ci-local.sh"), 0o755); chErr != nil {
			t.Fatal(chErr)
		}
		writeRepoFile(t, repo, "dashboard/tsconfig.build.json", `{
  "extends": "./tsconfig.json",
  "exclude": [
    "./src/**/*.spec.ts",
    "src/**/__tests__/**",
    "src/**/__fixtures__/**",
    "src/**/*TestFixtures.ts"
  ]
}`+"\n")
		writeRepoFile(t, repo, "dashboard/src/App.tsx", "export const v = 1\n")
		writeRepoFile(t, repo, "docs/help-content-catalog.json", `[{"id":"dm","path":"docs/DATA_MODEL.md"}]`+"\n")
		writeRepoFile(t, repo, "docs/DATA_MODEL.md", "# Data model v1\n")
		writeRepoFile(t, repo, "pkg/api/static/index.html", "<!-- build 1 -->\n")
		writeRepoFile(t, repo, "pkg/api/static/assets/index-1.js", "console.log(1)\n")
		runGit(t, repo, "add", ".")
		runGit(t, repo, "add", "-f", "pkg/api/static/index.html", "pkg/api/static/assets/index-1.js")
		runGit(t, repo, "commit", "-m", "initial")
		return repo
	}

	runCheck := func(repo string, extraArgs ...string) (string, error) {
		args := append([]string{"./scripts/ci-local.sh", "--check-static-only"}, extraArgs...)
		cmd := exec.Command("bash", args...)
		cmd.Dir = repo
		out, runErr := cmd.CombinedOutput()
		return string(out), runErr
	}

	t.Run("excludes top-level and nested test and fixture files", func(t *testing.T) {
		repo := setupRepo(t)
		runGit(t, repo, "checkout", "-b", "feat/tests-only")
		writeRepoFile(t, repo, "dashboard/src/App.hookOrder.test.tsx", "test('top-level tsx', () => {})\n")
		writeRepoFile(t, repo, "dashboard/src/helpContent.test.ts", "test('top-level ts', () => {})\n")
		writeRepoFile(t, repo, "dashboard/src/components/foo.test.js", "test('nested js', () => {})\n")
		writeRepoFile(t, repo, "dashboard/src/components/bar.testFixtures.ts", "export const fix = 1\n")
		writeRepoFile(t, repo, "dashboard/src/components/javaHttpTestFixtures.ts", "export const javaFix = 1\n")
		writeRepoFile(t, repo, "dashboard/src/components/widget.spec.ts", "test('spec', () => {})\n")
		writeRepoFile(t, repo, "dashboard/src/__tests__/helper.ts", "export const h = 1\n")
		writeRepoFile(t, repo, "dashboard/src/__fixtures__/sample.ts", "export const s = 1\n")
		writeRepoFile(t, repo, "dashboard/src/test/setup.ts", "export const setup = true\n")
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "add dashboard unit tests only")

		if out, runErr := runCheck(repo, "--pre-push"); runErr != nil {
			t.Fatalf("test-only dashboard commit failed static check: %v\n%s", runErr, out)
		}
	})

	t.Run("rejects uncommitted bundle inputs and pre-push dirty static including ignored assets", func(t *testing.T) {
		repo := setupRepo(t)
		writeRepoFile(t, repo, "dashboard/src/App.tsx", "export const v = 2\n")
		if out, runErr := runCheck(repo); runErr == nil || !strings.Contains(out, "uncommitted dashboard bundle inputs") {
			t.Fatalf("expected uncommitted bundle input rejection, got err=%v:\n%s", runErr, out)
		}

		// Rebuild static without committing: non-pre-push passes, --pre-push rejects!
		writeRepoFile(t, repo, "pkg/api/static/assets/index-2.js", "console.log(2)\n")
		if out, runErr := runCheck(repo); runErr != nil {
			t.Fatalf("working-tree static rebuild should pass non-pre-push check: %v\n%s", runErr, out)
		}
		if out, runErr := runCheck(repo, "--pre-push"); runErr == nil || !strings.Contains(out, "uncommitted changes in pkg/api/static/") {
			t.Fatalf("expected --pre-push rejection for untracked gitignored asset, got err=%v:\n%s", runErr, out)
		}
	})

	t.Run("enforces bundled help-content-catalog doc updates", func(t *testing.T) {
		repo := setupRepo(t)
		runGit(t, repo, "checkout", "-b", "feat/help-doc")
		writeRepoFile(t, repo, "docs/DATA_MODEL.md", "# Data model v2\n")
		runGit(t, repo, "add", "docs/DATA_MODEL.md")
		runGit(t, repo, "commit", "-m", "update bundled help doc without static")

		if out, runErr := runCheck(repo, "--pre-push"); runErr == nil {
			t.Fatalf("bundled help doc update without static rebuild passed:\n%s", out)
		}

		writeRepoFile(t, repo, "pkg/api/static/index.html", "<!-- build 2 -->\n")
		runGit(t, repo, "add", "-f", "pkg/api/static/index.html")
		runGit(t, repo, "commit", "-m", "rebuild static")
		if out, runErr := runCheck(repo, "--pre-push"); runErr != nil {
			t.Fatalf("rebuilt static after bundled help doc update failed: %v\n%s", runErr, out)
		}
	})

	t.Run("catches multi-commit and merge-commit ours static masking while allowing clean Go main merges", func(t *testing.T) {
		repo := setupRepo(t)
		runGit(t, repo, "checkout", "-b", "feat/ui")

		// C0: valid dashboard + static update.
		writeRepoFile(t, repo, "dashboard/src/App.tsx", "export const v = 2\n")
		writeRepoFile(t, repo, "pkg/api/static/index.html", "<!-- build C0 -->\n")
		runGit(t, repo, "add", "dashboard/src/App.tsx")
		runGit(t, repo, "add", "-f", "pkg/api/static/index.html")
		runGit(t, repo, "commit", "-m", "C0: ui + static")
		if out, runErr := runCheck(repo, "--pre-push"); runErr != nil {
			t.Fatalf("C0 failed: %v\n%s", runErr, out)
		}

		// Advance main with a Go-only change and merge into feat/ui: C0's static remains valid!
		runGit(t, repo, "checkout", "main")
		writeRepoFile(t, repo, "pkg/foo/bar.go", "package foo\n")
		runGit(t, repo, "add", "pkg/foo/bar.go")
		runGit(t, repo, "commit", "-m", "main: go-only change")
		runGit(t, repo, "checkout", "feat/ui")
		runGit(t, repo, "merge", "--no-edit", "main")
		if out, runErr := runCheck(repo, "--pre-push"); runErr != nil {
			t.Fatalf("Go-only main merge falsely demanded static rebuild: %v\n%s", runErr, out)
		}

		// C1: second dashboard change WITHOUT static rebuild -> must fail.
		writeRepoFile(t, repo, "dashboard/src/Second.tsx", "export const second = 1\n")
		runGit(t, repo, "add", "dashboard/src/Second.tsx")
		runGit(t, repo, "commit", "-m", "C1: forgot static")
		if out, runErr := runCheck(repo, "--pre-push"); runErr == nil {
			t.Fatalf("C1 without static rebuild passed:\n%s", out)
		}

		// Advance main with an independent static/UI change, then merge main into feat/ui keeping ours (C0's static).
		runGit(t, repo, "checkout", "main")
		writeRepoFile(t, repo, "dashboard/src/MainWidget.tsx", "export const m = 1\n")
		writeRepoFile(t, repo, "pkg/api/static/index.html", "<!-- build main -->\n")
		runGit(t, repo, "add", "dashboard/src/MainWidget.tsx")
		runGit(t, repo, "add", "-f", "pkg/api/static/index.html")
		runGit(t, repo, "commit", "-m", "main: independent ui + static")

		runGit(t, repo, "checkout", "feat/ui")
		runGit(t, repo, "merge", "-s", "ort", "-X", "ours", "--no-edit", "main")
		if out, runErr := runCheck(repo, "--pre-push"); runErr == nil {
			t.Fatalf("merge keeping stale C0 static passed:\n%s", out)
		}

		// Rebuilding static on top of the merge resolves both C1 and the two-sided dashboard merge.
		writeRepoFile(t, repo, "pkg/api/static/index.html", "<!-- build merged C0+C1+main -->\n")
		runGit(t, repo, "add", "-f", "pkg/api/static/index.html")
		runGit(t, repo, "commit", "-m", "rebuild static after merge")
		if out, runErr := runCheck(repo, "--pre-push"); runErr != nil {
			t.Fatalf("post-merge static rebuild failed: %v\n%s", runErr, out)
		}
	})

	t.Run("rejects merge commit inheriting main static via theirs without rebuilding branch UI", func(t *testing.T) {
		repo := setupRepo(t)
		runGit(t, repo, "checkout", "-b", "feat/theirs")
		writeRepoFile(t, repo, "dashboard/src/App.tsx", "export const v = 99\n")
		writeRepoFile(t, repo, "pkg/api/static/index.html", "<!-- build branch -->\n")
		runGit(t, repo, "add", "dashboard/src/App.tsx")
		runGit(t, repo, "add", "-f", "pkg/api/static/index.html")
		runGit(t, repo, "commit", "-m", "branch ui + static")

		runGit(t, repo, "checkout", "main")
		writeRepoFile(t, repo, "pkg/api/static/index.html", "<!-- build main-only -->\n")
		runGit(t, repo, "add", "-f", "pkg/api/static/index.html")
		runGit(t, repo, "commit", "-m", "main static update")

		runGit(t, repo, "checkout", "feat/theirs")
		runGit(t, repo, "merge", "-s", "ort", "-X", "theirs", "--no-edit", "main")
		if out, runErr := runCheck(repo, "--pre-push"); runErr == nil {
			t.Fatalf("merge inheriting main static via -X theirs passed:\n%s", out)
		}
	})

	t.Run("handles diffs exceeding OS pipe buffer without SIGPIPE exit 141", func(t *testing.T) {
		repo := setupRepo(t)
		runGit(t, repo, "checkout", "-b", "feat/massive-diff")
		for i := 0; i < 1600; i++ {
			writeRepoFile(t, repo, fmt.Sprintf("dashboard/src/generated/module_%04d_very_long_component_filename_for_pipe_buffer.tsx", i), "export const x = 1\n")
			writeRepoFile(t, repo, fmt.Sprintf("pkg/api/static/assets/chunk_%04d_very_long_asset_filename_for_pipe_buffer.js", i), "console.log(1)\n")
		}
		// Uncommitted >128 KB file list must not SIGPIPE either.
		if out, runErr := runCheck(repo); runErr != nil {
			t.Fatalf("massive uncommitted diff failed (SIGPIPE regression?): %v\n%s", runErr, out)
		}
		runGit(t, repo, "add", "dashboard/src/generated")
		runGit(t, repo, "add", "-f", "pkg/api/static/assets")
		runGit(t, repo, "commit", "-m", "massive dashboard + static update")
		if out, runErr := runCheck(repo, "--pre-push"); runErr != nil {
			t.Fatalf("massive committed diff failed (SIGPIPE regression?): %v\n%s", runErr, out)
		}
	})
}
