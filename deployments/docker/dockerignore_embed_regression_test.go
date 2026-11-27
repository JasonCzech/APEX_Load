//go:build ha_audit_regression

// Regression test for audit defect HA-BUILD-1
// (docs/qa/ha-audit/STATIC_FINDINGS.md). It is expected to FAIL until the
// defect is fixed; run it with `-tags ha_audit_regression`, and move it into
// the ordinary suite once it passes.
package docker

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var embedDirective = regexp.MustCompile(`^\s*//go:embed\s+(.+)$`)

// reincludes reports whether a .dockerignore exception pattern (the text after
// "!") covers rel, directly or through one of its parent directories. It
// understands "*" and "?" within one path segment and "**" across segments. The order of ignore lines is not modelled: an exception that a
// later line overrides again would be accepted here.
func reincludes(pattern, rel string) bool {
	pattern = strings.Trim(pattern, "/")
	if pattern == "" {
		return false
	}
	// An exception for a directory covers everything under it.
	for dir := rel; dir != "." && dir != "/" && dir != ""; dir = filepath.ToSlash(filepath.Dir(dir)) {
		if segmentsMatch(pattern, dir) {
			return true
		}
	}
	return false
}

func segmentsMatch(pattern, rel string) bool {
	var expr strings.Builder
	expr.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			expr.WriteString("(.*/)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			expr.WriteString(".*")
			i++
		case pattern[i] == '*':
			expr.WriteString("[^/]*")
		case pattern[i] == '?':
			expr.WriteString("[^/]")
		default:
			expr.WriteString(regexp.QuoteMeta(string(pattern[i])))
		}
	}
	expr.WriteString("$")
	matched, err := regexp.MatchString(expr.String(), rel)
	return err == nil && matched
}

// TestImageBuildContextKeepsEmbeddedTestdata fails when a package compiled
// into the controller or generator image embeds a file that .dockerignore
// removes from the build context: `go build` inside the image then stops with
// "pattern …: no matching files found".
func TestImageBuildContextKeepsEmbeddedTestdata(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	ignore, err := os.ReadFile(filepath.Join(root, ".dockerignore"))
	if err != nil {
		t.Fatal(err)
	}
	reincluded := map[string]bool{}
	dropsTestdata := false
	for _, line := range strings.Split(string(ignore), "\n") {
		line = strings.TrimSpace(line)
		if line == "**/testdata/**" || line == "testdata/" {
			dropsTestdata = true
		}
		if strings.HasPrefix(line, "!") {
			reincluded[strings.TrimPrefix(line, "!")] = true
		}
	}
	if !dropsTestdata {
		t.Skip(".dockerignore no longer drops testdata directories")
	}
	list := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.Dir}}{{end}}", "./cmd/controller", "./cmd/generator")
	list.Dir = root
	output, err := list.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, dir := range strings.Fields(string(output)) {
		if !strings.HasPrefix(dir, root+string(filepath.Separator)) {
			continue // module cache
		}
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			handle, err := os.Open(file)
			if err != nil {
				t.Fatal(err)
			}
			scanner := bufio.NewScanner(handle)
			scanner.Buffer(make([]byte, 0, 1<<20), 1<<20)
			for scanner.Scan() {
				match := embedDirective.FindStringSubmatch(scanner.Text())
				if match == nil {
					continue
				}
				for _, pattern := range strings.Fields(match[1]) {
					if !strings.HasPrefix(pattern, "testdata/") {
						continue
					}
					rel, _ := filepath.Rel(root, filepath.Join(dir, pattern))
					rel = filepath.ToSlash(rel)
					kept := reincluded[rel]
					for pattern := range reincluded {
						if reincludes(pattern, rel) {
							kept = true
						}
					}
					if !kept {
						source, _ := filepath.Rel(root, file)
						t.Errorf("%s embeds %s, which .dockerignore drops from the image build context (no `!%s` line)", filepath.ToSlash(source), pattern, rel)
					}
				}
			}
			handle.Close()
		}
	}
}
