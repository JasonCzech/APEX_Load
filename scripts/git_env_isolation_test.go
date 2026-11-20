package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitRepositoryEnvVars are git's repository-local variables, as printed by
// `git rev-parse --local-env-vars`. Git exports GIT_DIR (and sometimes
// GIT_WORK_TREE / GIT_INDEX_FILE) to hooks; in a linked worktree GIT_DIR is
// <repo>/.git/worktrees/<name>. When the pre-push hook runs these tests, any
// git command that inherits them acts on the developer's repository instead of
// the test's temp directory: `git init` flips core.bare to true in the shared
// config, `git config user.*` rewrites the identity, and add/commit/checkout
// land on the pushed branch.
var gitRepositoryEnvVars = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_CONFIG",
	"GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_COUNT",
	"GIT_OBJECT_DIRECTORY",
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_IMPLICIT_WORK_TREE",
	"GIT_GRAFT_FILE",
	"GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_REPLACE_REF_BASE",
	"GIT_PREFIX",
	"GIT_SHALLOW_FILE",
	"GIT_COMMON_DIR",
}

// TestMain clears the inherited repository selection before any test runs, so
// every git, bash or script process these tests start (including through
// append(os.Environ(), ...)) resolves its repository from its own directory.
func TestMain(m *testing.M) {
	for _, name := range gitRepositoryEnvVars {
		_ = os.Unsetenv(name)
	}
	os.Exit(m.Run())
}

func withoutGitRepositoryEnv(env []string) []string {
	cleaned := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		drop := false
		for _, gitVar := range gitRepositoryEnvVars {
			if name == gitVar {
				drop = true
				break
			}
		}
		if !drop {
			cleaned = append(cleaned, entry)
		}
	}
	return cleaned
}

func TestGitRepositoryEnvVarsMatchGit(t *testing.T) {
	out, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		t.Fatalf("git rev-parse --local-env-vars: %v", err)
	}
	listed := map[string]bool{}
	for _, name := range gitRepositoryEnvVars {
		listed[name] = true
	}
	for _, name := range strings.Fields(string(out)) {
		if !listed[name] {
			t.Errorf("git reports repository-local variable %s; add it to gitRepositoryEnvVars", name)
		}
	}
}

// sentinelRepo returns a real repository whose config the tests must never change.
func sentinelRepo(t *testing.T) (dir string, config func() string) {
	t.Helper()
	dir = t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	return dir, func() string {
		data, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}

func assertSentinelUntouched(t *testing.T, before, after string) {
	t.Helper()
	if after != before {
		t.Fatalf("a test git command wrote to the inherited GIT_DIR repository:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if strings.Contains(after, "bare = true") || strings.Contains(after, "ci@example.invalid") {
		t.Fatalf("inherited repository config was rewritten:\n%s", after)
	}
}

func TestRunGitIgnoresInheritedRepositoryEnv(t *testing.T) {
	sentinel, config := sentinelRepo(t)
	before := config()
	t.Setenv("GIT_DIR", filepath.Join(sentinel, ".git"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(sentinel, ".git", "index"))

	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.email", "ci@example.invalid")
	runGit(t, repo, "config", "user.name", "CI")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "initial")
	runGit(t, repo, "checkout", "-b", "feat/x")

	assertSentinelUntouched(t, before, config())
	if _, err := os.Stat(filepath.Join(repo, ".git", "HEAD")); err != nil {
		t.Fatalf("temp repository was not created in its own directory: %v", err)
	}
}

func TestPrePushHookClearsInheritedGitRepositoryEnv(t *testing.T) {
	hookBytes, err := os.ReadFile("./git-hooks/pre-push")
	if err != nil {
		t.Fatalf("read pre-push hook: %v", err)
	}
	cases := []struct {
		name string
		env  func(sentinel string) []string
	}{
		{
			// What git exports to a hook in a linked worktree (the 2026-11-19 incident).
			name: "linked worktree GIT_DIR only",
			env: func(sentinel string) []string {
				return []string{"GIT_DIR=" + filepath.Join(sentinel, ".git"), "GIT_PREFIX="}
			},
		},
		{
			name: "GIT_DIR with work tree and index",
			env: func(sentinel string) []string {
				return []string{
					"GIT_DIR=" + filepath.Join(sentinel, ".git"),
					"GIT_WORK_TREE=" + sentinel,
					"GIT_INDEX_FILE=" + filepath.Join(sentinel, ".git", "index"),
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sentinel, config := sentinelRepo(t)
			before := config()

			repo := t.TempDir()
			runGit(t, repo, "init", "-b", "main")
			if err := os.MkdirAll(filepath.Join(repo, "scripts", "git-hooks"), 0o755); err != nil {
				t.Fatal(err)
			}
			hookPath := filepath.Join(repo, "scripts", "git-hooks", "pre-push")
			if err := os.WriteFile(hookPath, hookBytes, 0o755); err != nil {
				t.Fatal(err)
			}
			envFile := filepath.Join(repo, "ci-local-env.txt")
			// The stub stands in for ci-local.sh: it records the environment it was
			// given and runs the same kind of git command the real tests run.
			stub := "#!/usr/bin/env bash\nset -euo pipefail\nenv > \"" + envFile + "\"\n" +
				"tmp=\"$(mktemp -d \"" + repo + "/scratch.XXXXXX\")\"\ncd \"$tmp\"\ngit init -q -b main\ngit config user.email ci@example.invalid\n"
			if err := os.WriteFile(filepath.Join(repo, "scripts", "ci-local.sh"), []byte(stub), 0o755); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command("bash", hookPath)
			cmd.Dir = repo
			cmd.Env = append(withoutGitRepositoryEnv(os.Environ()), tc.env(sentinel)...)
			if out, runErr := cmd.CombinedOutput(); runErr != nil {
				t.Fatalf("pre-push with inherited git env failed: %v\n%s", runErr, out)
			}
			recorded, err := os.ReadFile(envFile)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(recorded), "\n") {
				name, _, _ := strings.Cut(line, "=")
				for _, gitVar := range gitRepositoryEnvVars {
					if name == gitVar {
						t.Errorf("ci-local.sh inherited %s from the hook", line)
					}
				}
			}
			assertSentinelUntouched(t, before, config())
		})
	}
}

func TestPrePushHookWarnsWhenPushedRefIsNotHEAD(t *testing.T) {
	hookBytes, err := os.ReadFile("./git-hooks/pre-push")
	if err != nil {
		t.Fatalf("read pre-push hook: %v", err)
	}
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.email", "ci@example.invalid")
	runGit(t, repo, "config", "user.name", "CI")
	runGit(t, repo, "commit", "--allow-empty", "-m", "one")
	headSHA := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "branch", "other")
	runGit(t, repo, "checkout", "-q", "other")
	runGit(t, repo, "commit", "--allow-empty", "-m", "two")
	otherSHA := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "checkout", "-q", "main")
	if err := os.MkdirAll(filepath.Join(repo, "scripts", "git-hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(repo, "scripts", "git-hooks", "pre-push")
	if err := os.WriteFile(hookPath, hookBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "scripts", "ci-local.sh"), []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	zero := strings.Repeat("0", 40)
	run := func(stdin string) string {
		cmd := exec.Command("bash", hookPath)
		cmd.Dir = repo
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("pre-push failed: %v\n%s", err, out)
		}
		return string(out)
	}
	if out := run("refs/heads/main " + headSHA + " refs/heads/main " + zero + "\n"); strings.Contains(out, "WARNING") {
		t.Fatalf("pushing HEAD should not warn:\n%s", out)
	}
	if out := run("refs/heads/other " + otherSHA + " refs/heads/other " + zero + "\n"); !strings.Contains(out, "WARNING: pushing refs/heads/other") {
		t.Fatalf("pushing a ref other than HEAD should warn:\n%s", out)
	}
	if out := run("(delete) " + zero + " refs/heads/old " + headSHA + "\n"); strings.Contains(out, "WARNING") {
		t.Fatalf("a branch delete should not warn:\n%s", out)
	}
}

func TestCILocalClearsGitRepositoryEnvBeforeFirstGitCommand(t *testing.T) {
	ciBytes, err := os.ReadFile("./ci-local.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(ciBytes)
	clearAt := strings.Index(text, "git rev-parse --local-env-vars")
	if clearAt < 0 {
		t.Fatal("ci-local.sh must clear git's repository-local variables (git rev-parse --local-env-vars)")
	}
	for _, line := range strings.Split(text[:clearAt], "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(trimmed, "git ") {
			t.Fatalf("ci-local.sh runs git before clearing the inherited repository env: %q", trimmed)
		}
	}
}
