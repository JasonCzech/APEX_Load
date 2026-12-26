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

// A test that the build leaves out, behind a tag that was not given, is planned all
// the same, and go test passes when it finds none to run.
func TestGoTestAPIFailsWhenTheBuildLeavesOutAllItsTests(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not available")
	}
	const plan = `out=
while [ $# -gt 0 ]; do [ "$1" = -out ] && out=$2; shift; done
for group in 1 2; do echo "TestOfGroup$group" > "$out/group-$group.tests"; done
`
	for name, tc := range map[string]struct {
		test string // What the stand-in for go does as go test.
		runs bool
		says string
	}{
		"none":                {`echo "ok  	pkg/api	0.1s [no tests to run]"`, false, "is in this build"},
		"none, with no files": {`echo "?   	pkg/api	[no test files]"`, false, "is in this build"},
		"in one group":        {`case "$*" in *TestOfGroup1*) echo "ok  	pkg/api	0.1s [no tests to run]";; *) echo "ok  	pkg/api	0.1s";; esac`, true, ""},
		"one that fails":      {`echo "FAIL	pkg/api	0.1s"; exit 1`, false, "FAIL	pkg/api"},
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\nif [ \"$1\" = test ]; then "+tc.test+"; exit 0; fi\n"+plan), 0o700); err != nil {
				t.Fatal(err)
			}
			command := exec.Command(bash, filepath.Join("ci", "go-test-api.sh"), "--run", "TestOf")
			command.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "RUNNER_TEMP="+t.TempDir())
			output, err := command.CombinedOutput()
			if (err == nil) != tc.runs || !strings.Contains(string(output), tc.says) {
				t.Fatalf("%v\n%s", err, output)
			}
		})
	}
}
