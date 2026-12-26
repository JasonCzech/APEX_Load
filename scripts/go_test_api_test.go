package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A filter that matches no pkg/api test names tests that were renamed or removed: the
// step that asked for them must not pass without them.
func TestGoTestAPIFailsWhenItsFilterMatchesNothing(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not available")
	}
	// The stand-in for go plans no group, as the planner does then.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(bash, filepath.Join("ci", "go-test-api.sh"), "--run", "TestGoneByNow")
	command.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "RUNNER_TEMP="+t.TempDir())
	output, err := command.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "no tests matching TestGoneByNow") {
		t.Fatalf("%v\n%s", err, output)
	}
}
