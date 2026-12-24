package scripts_test

import (
	"os/exec"
	"testing"
)

func TestRCALabSafety(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is required")
	}
	cmd := exec.Command("python3", "-m", "unittest", "discover", "-s", "rca-lab", "-p", "test_*.py")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("root-cause lab: %v\n%s", err, output)
	}
}
