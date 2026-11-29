// Regression test for audit defect HA-BUILD-1
// (docs/qa/reviews/ha-leadership-failover-audit-2026-11-27.md): an embedded
// file dropped by .dockerignore breaks both image builds.
package docker

import (
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// dashboardCopyLine is an uncommented COPY instruction that puts the
// dashboard stage's build output at pkg/api/static in the Go build stage.
var dashboardCopyLine = regexp.MustCompile(`(?m)^[ \t]*COPY[ \t]+(--[^ \t]+[ \t]+)*--from=dashboard-builder[ \t]+(--[^ \t]+[ \t]+)*/src/pkg/api/static/?[ \t]+(\./)?pkg/api/static/?[ \t]*$`)

// imageBuildProfiles are the go build environments of every image built
// from the repository root with this .dockerignore: the release matrix
// (.github/workflows/release.yml), plus the controller built from the plain
// Dockerfile by the CI containers job, compose.yaml and the multi-project
// stack. An embed behind a build constraint is only seen under the right
// GOOS, CGO_ENABLED and tags.
var imageBuildProfiles = []struct {
	name, dockerfile, cgo, tags string
	packages                    []string
}{
	{"generator standard", "Dockerfile", "0", "", []string{"./cmd/generator"}},
	{"generator enterprise", "Dockerfile", "0", "jms_solace_real,jms_servicebus_real,kafka_real,eventhubs_real", []string{"./cmd/generator"}},
	{"controller via Dockerfile standard", "Dockerfile", "0", "", []string{"./cmd/controller"}},
	{"controller via Dockerfile enterprise", "Dockerfile", "0", "jms_solace_real,jms_servicebus_real,kafka_real,eventhubs_real", []string{"./cmd/controller"}},
	{"controller standard", "Dockerfile.controller", "1", "analytics_duckdb", []string{"./cmd/controller"}},
	{"controller enterprise", "Dockerfile.controller", "1", "analytics_duckdb,jms_solace_real,jms_servicebus_real,kafka_real,eventhubs_real", []string{"./cmd/controller"}},
	{"browser generator", "Dockerfile.browser-generator", "0", "", []string{"./cmd/generator"}},
	{"java vuser runner", "runners/java_vuser/Dockerfile", "0", "", []string{"./cmd/apexload-java-vuser-runner"}},
	{"java host broker", "runners/java_vuser/Dockerfile.broker", "0", "", []string{"./cmd/apexload-java-host-broker"}},
	{"java host facade", "runners/java_vuser/Dockerfile.facade", "0", "", []string{"./cmd/apexload-java-host-facade"}},
	{"java host supervisor", "runners/java_vuser/Dockerfile.supervisor", "0", "", []string{"./cmd/apexload-java-host-supervisor"}},
}

// rootContextCopy matches a COPY or ADD whose source is the whole build
// context ("." or "./", any destination), so the root .dockerignore applies;
// goBuildLine matches a Go compile (go build or go install).
var (
	rootContextCopy = regexp.MustCompile(`(?mi)^[ \t]*(COPY|ADD)[ \t]+(--[^ \t]+[ \t]+)*\.\/?[ \t]+[^ \t]+[ \t]*$`)
	goBuildLine     = regexp.MustCompile(`(?m)\bgo[ \t]+(build|install)\b`)
)

func TestRootContextPatternsRecogniseEveryForm(t *testing.T) {
	for line, want := range map[string]bool{
		"COPY . .":                  true,
		"COPY ./ ./":                true,
		"COPY . /src":               true,
		"ADD . .":                   true,
		"copy --chown=1000 . /app":  true,
		"COPY cmd/x/*.go ./":        false,
		"COPY --from=builder /a /b": false,
		"# COPY . .":                false,
	} {
		if got := rootContextCopy.MatchString(line); got != want {
			t.Errorf("rootContextCopy(%q) = %v, want %v", line, got, want)
		}
	}
	for line, want := range map[string]bool{
		"RUN go build -o /x ./cmd/x":         true,
		"RUN CGO_ENABLED=0 go install ./cmd": true,
		"RUN gofmt -l .":                     false,
	} {
		if got := goBuildLine.MatchString(line); got != want {
			t.Errorf("goBuildLine(%q) = %v, want %v", line, got, want)
		}
	}
}

// TestEveryRootContextGoImageHasAProfile keeps imageBuildProfiles complete:
// a new Dockerfile that builds Go from the repository root fails here until
// it is listed, so its embedded files are checked too.
func TestEveryRootContextGoImageHasAProfile(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	profiled := map[string]bool{}
	for _, profile := range imageBuildProfiles {
		profiled[profile.dockerfile] = true
	}
	skip := map[string]bool{".git": true, "node_modules": true, "_retired": true, ".claude": true, "review-worktrees": true, ".state": true}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if skip[entry.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasPrefix(entry.Name(), "Dockerfile") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !rootContextCopy.Match(data) || !goBuildLine.Match(data) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if !profiled[filepath.ToSlash(rel)] {
			t.Errorf("%s builds Go from the repository root but has no entry in imageBuildProfiles", filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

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
	for _, line := range strings.Split(strings.TrimPrefix(string(data), "\uFEFF"), "\n") {
		// Docker treats a line as a comment only when '#' is its first
		// character, then trims the rest.
		if strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.ContainsAny(line, "[]") {
			// Docker reads [...] as a character class; this matcher does not,
			// so it refuses rather than guess (fail closed).
			t.Fatalf(".dockerignore pattern %q uses a character class, which this guard does not model; extend compileIgnorePattern", line)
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
	for line, want := range map[string]bool{
		"COPY --from=dashboard-builder /src/pkg/api/static/ ./pkg/api/static/":       true,
		"COPY --link --from=dashboard-builder /src/pkg/api/static ./pkg/api/static":  true,
		"# COPY --from=dashboard-builder /src/pkg/api/static/ ./pkg/api/static/":     false,
		"COPY --from=dashboard-builder /src/pkg/api/static/ ./pkg/api/static-other/": false,
	} {
		if got := dashboardCopyLine.MatchString(line); got != want {
			t.Errorf("dashboardCopyLine(%q) = %v, want %v", line, got, want)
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
	// pkg/api/static is left out of the context on purpose: an image that
	// embeds it builds the dashboard in its own stage and copies it to this
	// path. The exemption applies only to a profile whose Dockerfile has that
	// copy, so it cannot hide a gap in any other image.
	const generatedInImage = "pkg/api/static/"
	checked := 0
	for _, profile := range imageBuildProfiles {
		data, err := os.ReadFile(filepath.Join(root, profile.dockerfile))
		if err != nil {
			t.Fatalf("%s: %v", profile.name, err)
		}
		copiesDashboard := dashboardCopyLine.Match(data)
		args := []string{"list", "-deps", "-f", "{{if not .Standard}}{{.Dir}}\t{{join .EmbedFiles \"\\t\"}}{{end}}"}
		if profile.tags != "" {
			args = append(args, "-tags", profile.tags)
		}
		// Release images are built for both architectures.
		for _, arch := range []string{"amd64", "arm64"} {
			list := exec.Command("go", append(args, profile.packages...)...)
			list.Dir = root
			list.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED="+profile.cgo)
			output, err := list.Output()
			if err != nil {
				t.Fatalf("go list (%s, %s): %v", profile.name, arch, err)
			}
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
						if !copiesDashboard {
							t.Errorf("%s (%s) embeds %s, but %s does not copy the dashboard build into %s", profile.name, arch, rel, profile.dockerfile, generatedInImage)
						}
						continue
					}
					checked++
					if excluded(rules, rel) {
						t.Errorf("%s (%s): %s is embedded by %s but .dockerignore drops it from the image build context", profile.name, arch, rel, filepath.ToSlash(strings.TrimPrefix(dir, root+string(filepath.Separator))))
					}
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("go list reported no embedded files; the check would pass vacuously")
	}
}
