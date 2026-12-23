package scripts_test

import (
	"os"
	"regexp"
	"testing"
)

// The generator, Java images and initialization helpers share a base image.
// Dependabot updates the root Dockerfile separately from the other consumers.
func TestAlpineBaseImagePinsAgree(t *testing.T) {
	pin := regexp.MustCompile(`(?m)^FROM (?:\$\{BASE_REGISTRY\}/)?(alpine:[0-9]+\.[0-9]+@sha256:[a-f0-9]{64})\r?$`)
	root, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	match := pin.FindSubmatch(root)
	if match == nil {
		t.Fatal("missing digest-pinned Alpine runtime in Dockerfile")
	}
	want := string(match[1])
	for _, tc := range []struct {
		file    string
		pattern string
		count   int
	}{
		{"../compose.yaml", `(?m)^  bruno-artifacts-init:\r?\n    image: (\S+)\r?$`, 1},
		{"multiproject/stack.py", `(?m)^\s*'MP_INIT_IMAGE': '([^']+)',`, 1},
		{"../deployments/docker/ha-lab/tools/Dockerfile", `(?m)^FROM \$\{BASE_REGISTRY\}/(alpine:\S+)`, 1},
		{"../runners/java_vuser/Dockerfile", `(?m)^FROM (?:\$\{BASE_REGISTRY\}/)?(alpine:\S+)`, 2},
		{"../runners/java_vuser/Dockerfile.supervisor", `(?m)^FROM (?:\$\{BASE_REGISTRY\}/)?(alpine:\S+)`, 2},
	} {
		data, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		refs := regexp.MustCompile(tc.pattern).FindAllSubmatch(data, -1)
		if len(refs) != tc.count {
			t.Errorf("%s: found %d Alpine references, want %d", tc.file, len(refs), tc.count)
		}
		for _, ref := range refs {
			if string(ref[1]) != want {
				t.Errorf("%s: got %s, want %s from Dockerfile", tc.file, ref[1], want)
			}
		}
	}
}
