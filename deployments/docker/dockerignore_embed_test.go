// Regression test for audit defect HA-BUILD-1
// (docs/qa/reviews/ha-leadership-failover-audit-2026-11-27.md): an embedded
// file dropped by .dockerignore breaks both image builds.
package docker

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type ignoreRule struct {
	negate bool
	expr   *regexp.Regexp
}

// compileIgnorePattern turns one .dockerignore pattern into a regular
// expression with Docker's semantics: "*" and "?" stay inside one path
// segment, "**" spans segments, and the pattern is anchored at the context
// root.
func compileIgnorePattern(pattern string) *regexp.Regexp {
	pattern = strings.Trim(path.Clean(strings.TrimPrefix(pattern, "/")), "/")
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
		case pattern[i] == '\\' && i+1 < len(pattern):
			i++
			expr.WriteString(regexp.QuoteMeta(string(pattern[i])))
		default:
			expr.WriteString(regexp.QuoteMeta(string(pattern[i])))
		}
	}
	expr.WriteString("$")
	return regexp.MustCompile(expr.String())
}

func readIgnoreRules(t *testing.T, file string) []ignoreRule {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var rules []ignoreRule
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rule := ignoreRule{}
		if strings.HasPrefix(line, "!") {
			rule.negate = true
			line = strings.TrimSpace(line[1:])
		}
		rule.expr = compileIgnorePattern(line)
		rules = append(rules, rule)
	}
	return rules
}

// excluded reports whether Docker leaves rel out of the build context: the
// last rule matching rel or one of its parent directories decides.
func excluded(rules []ignoreRule, rel string) bool {
	out := false
	for _, rule := range rules {
		for candidate := rel; candidate != "." && candidate != ""; candidate = path.Dir(candidate) {
			if rule.expr.MatchString(candidate) {
				out = !rule.negate
				break
			}
		}
	}
	return out
}

func TestIgnoreMatcherFollowsDockerSemantics(t *testing.T) {
	rules := []ignoreRule{
		{expr: compileIgnorePattern("**/testdata/**")},
		{negate: true, expr: compileIgnorePattern("pkg/storage/testdata/schema-head.*.json")},
		{expr: compileIgnorePattern("dashboard/node_modules")},
	}
	for rel, want := range map[string]bool{
		"pkg/storage/testdata/schema-head.sqlite.json": false,
		"pkg/storage/testdata/other.json":              true,
		"a/b/testdata/c/d.txt":                         true,
		"dashboard/node_modules/x/index.js":            true,
		"pkg/api/static/index.html":                    false,
	} {
		if got := excluded(rules, rel); got != want {
			t.Errorf("excluded(%q) = %v, want %v", rel, got, want)
		}
	}
}

// TestImageBuildContextKeepsEmbeddedFiles fails when a package compiled into
// the controller or generator image embeds a file that .dockerignore removes
// from the build context: `go build` inside the image then stops with
// "pattern …: no matching files found". It uses the files the go tool itself
// resolves for every //go:embed directive, so quoting, directories and
// patterns outside testdata are all covered.
func TestImageBuildContextKeepsEmbeddedFiles(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	rules := readIgnoreRules(t, filepath.Join(root, ".dockerignore"))
	// pkg/api/static is left out of the context on purpose: both images
	// build the dashboard in their own stage and copy it to this path. Hold
	// every Dockerfile to that, so the exemption cannot hide a real gap.
	const generatedInImage = "pkg/api/static/"
	for _, dockerfile := range []string{"Dockerfile", "Dockerfile.controller"} {
		data, err := os.ReadFile(filepath.Join(root, dockerfile))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "COPY --from=dashboard-builder /src/"+generatedInImage+" ./"+generatedInImage) {
			t.Fatalf("%s no longer copies the dashboard build into %s; the embedded files there would be missing from the image", dockerfile, generatedInImage)
		}
	}
	list := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.Dir}}\t{{join .EmbedFiles \"\\t\"}}{{end}}", "./cmd/controller", "./cmd/generator")
	list.Dir = root
	output, err := list.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	checked := 0
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Split(line, "\t")
		dir := fields[0]
		if dir == "" || !strings.HasPrefix(dir, root+string(filepath.Separator)) {
			continue // module cache
		}
		for _, file := range fields[1:] {
			if file == "" {
				continue
			}
			rel, err := filepath.Rel(root, filepath.Join(dir, file))
			if err != nil {
				t.Fatal(err)
			}
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, generatedInImage) {
				continue
			}
			checked++
			if excluded(rules, rel) {
				t.Errorf("%s is embedded by %s but .dockerignore drops it from the image build context", rel, filepath.ToSlash(strings.TrimPrefix(dir, root+string(filepath.Separator))))
			}
		}
	}
	if checked == 0 {
		t.Fatal("go list reported no embedded files; the check would pass vacuously")
	}
}
