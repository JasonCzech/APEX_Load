package scripts_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// mirrorDockerfiles are the images that can be built from private mirrors.
var mirrorDockerfiles = []string{
	"../Dockerfile",
	"../Dockerfile.controller",
	"../Dockerfile.browser-generator",
	"../runners/java_vuser/Dockerfile",
	"../runners/java_vuser/Dockerfile.broker",
	"../runners/java_vuser/Dockerfile.facade",
	"../runners/java_vuser/Dockerfile.supervisor",
	"../deployments/docker/ha-lab/tools/Dockerfile",
}

// joinDockerfileLogicalLines joins backslash-continued Dockerfile instructions
// so regex checks cannot be bypassed by splitting ENV, sed, or ARG lines. Like
// Docker, it drops comment and blank lines inside a continuation, never
// continues a comment, and joins without adding a space.
func joinDockerfileLogicalLines(content string) []string {
	raw := strings.Split(content, "\n")
	var logical []string
	var buf strings.Builder
	for _, line := range raw {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || trimmed == "" {
			if buf.Len() == 0 {
				logical = append(logical, trimmed)
			}
			continue
		}
		trimmedRight := strings.TrimRight(line, " \t\r")
		if strings.HasSuffix(trimmedRight, `\`) {
			buf.WriteString(strings.TrimSuffix(trimmedRight, `\`))
			continue
		}
		buf.WriteString(strings.TrimRight(line, "\r"))
		logical = append(logical, buf.String())
		buf.Reset()
	}
	if buf.Len() > 0 {
		logical = append(logical, buf.String())
	}
	return logical
}

func TestArtifactoryDockerfileContracts(t *testing.T) {
	syntaxDirective := regexp.MustCompile(`(?im)^\s*#\s*syntax\s*=`)
	fromLine := regexp.MustCompile(`(?i)^\s*FROM\s+(.+)$`)
	argLine := regexp.MustCompile(`(?i)^\s*ARG\s+(.+)$`)
	pinnedBase := regexp.MustCompile(`^\$\{BASE_REGISTRY\}/[a-z0-9./_-]+:[^\s@]+@sha256:[0-9a-f]{64}(\s+(?i:AS)\s+[a-z0-9._-]+)?$`)
	scratchBase := regexp.MustCompile(`(?i)^scratch(\s+AS\s+[a-z0-9._-]+)?$`)
	sedMirrorInterp := regexp.MustCompile(`\bsed\b.*(?:\$\{?(?:APK_MIRROR|APT_MIRROR|APT_SECURITY_MIRROR|mirror|sec|tok|JFROG_USER)\}?|jfrog_token)`)
	envPlaywrightHost := regexp.MustCompile(`(?i)^\s*ENV\s+.*\bPLAYWRIGHT_DOWNLOAD_HOST\b`)

	for _, rel := range mirrorDockerfiles {
		t.Run(filepath.ToSlash(rel), func(t *testing.T) {
			data, err := os.ReadFile(rel)
			if err != nil {
				t.Fatalf("read %s: %v", rel, err)
			}
			content := string(data)

			if syntaxDirective.MatchString(content) {
				t.Fatalf("%s must not include a # syntax= directive (fetched from Docker Hub before BASE_REGISTRY applies)", rel)
			}

			logicalLines := joinDockerfileLogicalLines(content)
			seenBaseArgBeforeFirstFrom := false
			fromCount := 0
			for i, line := range logicalLines {
				if m := argLine.FindStringSubmatch(line); m != nil {
					for _, field := range strings.Fields(m[1]) {
						name, defaultVal, hasEq := strings.Cut(field, "=")
						if !strings.EqualFold(name, "BASE_REGISTRY") {
							continue
						}
						defaultVal = strings.Trim(defaultVal, `"'`)
						if fromCount == 0 {
							if !hasEq || defaultVal != "docker.io" {
								t.Errorf("%s (logical line %d): ARG BASE_REGISTRY default before first FROM must be docker.io, got %q", rel, i+1, field)
							}
							seenBaseArgBeforeFirstFrom = true
						} else if hasEq && defaultVal != "" && defaultVal != "docker.io" {
							t.Errorf("%s (logical line %d): ARG BASE_REGISTRY override after FROM must not change default to %q", rel, i+1, field)
						}
					}
				}
				if m := fromLine.FindStringSubmatch(line); m != nil {
					fromCount++
					target := strings.TrimSpace(m[1])
					if !scratchBase.MatchString(target) && !pinnedBase.MatchString(target) {
						t.Errorf("%s (logical line %d) invalid FROM %q (expected scratch or ${BASE_REGISTRY}/<image>:<tag>@sha256:<64-hex>)", rel, i+1, target)
					}
				}
				if sedMirrorInterp.MatchString(line) {
					t.Errorf("%s (logical line %d) must not interpolate mirror/credential values into sed", rel, i+1)
				}
				if envPlaywrightHost.MatchString(line) {
					t.Errorf("%s (logical line %d) must not persist PLAYWRIGHT_DOWNLOAD_HOST in ENV", rel, i+1)
				}
			}
			if fromCount == 0 {
				t.Fatalf("%s has no FROM instructions", rel)
			}
			if !seenBaseArgBeforeFirstFrom {
				t.Fatalf("%s must declare ARG BASE_REGISTRY=docker.io before its first FROM instruction", rel)
			}
		})
	}
}

const mirrorHelper = "sh /run/apexload-build/mirror.sh "

// mirrorToolArgs are the build args each helper tool reads; a stage that does
// not declare one silently ignores it.
var mirrorToolArgs = map[string][]string{
	"npm":        {"NPM_CONFIG_REGISTRY", "JFROG_LOGIN_HOSTS"},
	"go":         {"GOPROXY", "GOSUMDB", "JFROG_USER", "JFROG_LOGIN_HOSTS"},
	"apk":        {"APK_MIRROR", "JFROG_USER", "JFROG_LOGIN_HOSTS"},
	"apt-get":    {"APT_MIRROR", "APT_SECURITY_MIRROR", "JFROG_USER", "JFROG_LOGIN_HOSTS"},
	"playwright": {"APT_MIRROR", "APT_SECURITY_MIRROR", "PLAYWRIGHT_DOWNLOAD_HOST", "JFROG_USER", "JFROG_LOGIN_HOSTS"},
}

var (
	runFlag        = regexp.MustCompile(`^--\S+\s+`)
	commandBreak   = regexp.MustCompile(`;|&&?|\|\|?|\x60|\b(?:then|else|do)\b|[{(]`)
	fetchCommand   = regexp.MustCompile(`\b(?:npm\b.*\b(?:ci|install|i|exec)\b|npx\b|go\s+(?:mod\s+(?:download|tidy)|get|install|run\s.*@\S+)\b|yarn\s|pnpm\s|apk\b.*\b(?:add|upgrade|update|fetch)\b|apt(?:-get)?\b.*\b(?:update|upgrade|install|dist-upgrade)\b|curl\s|wget\s|cli\.js\s+install\b|playwright\s+install\b|mvnw?\s|gradlew?\s|pip3?\s+install\b|git\s+clone\b)`)
	remoteSource   = regexp.MustCompile(`://|(?:^|[\s"'])[\w.-]+@[\w.-]+:`) // URL or git@host:path
	escapeSetting  = regexp.MustCompile(`(?im)^\s*#\s*escape\s*=`)
	declaredArg    = regexp.MustCompile(`(?i)^\s*ARG\s+(\w+)`)
	requiredMounts = []string{
		helperMount,
		"--mount=type=secret,id=jfrog_token",
		"--mount=type=secret,id=artifactory_ca",
	}
)

const (
	helperMount = "--mount=type=bind,source=scripts/docker,target=/run/apexload-build,ro"
	// An image whose build context is not the repository root gets the helper
	// from a named context.
	helperContextMount = "--mount=type=bind,from=mirror,target=/run/apexload-build,ro"
	// A slim Debian stage has no public roots before ca-certificates.
	bootstrapMount = "--mount=type=bind,from=builder,source=/etc/ssl/certs/ca-certificates.crt,target=/tmp/bootstrap-ca.crt,ro"
)

// isMirrorArg reports whether the build arg is one of the mirror settings.
func isMirrorArg(name string) bool {
	return slices.ContainsFunc(mirrorSettings, func(s string) bool { return strings.HasPrefix(s, name+"=") })
}

// copiesHelper reports whether the arguments of a COPY or ADD name a source that
// holds scripts/docker: a scripts directory (dashboard/scripts is unrelated),
// or the whole build context as another stage has it.
func copiesHelper(arguments string) bool {
	fields := strings.Fields(strings.NewReplacer("[", " ", "]", " ", ",", " ", `"`, " ", "'", " ").Replace(arguments))
	fromStage := false
	for len(fields) > 0 && strings.HasPrefix(fields[0], "--") {
		fromStage = fromStage || strings.HasPrefix(fields[0], "--from=")
		fields = fields[1:]
	}
	if len(fields) < 2 {
		return false
	}
	for _, source := range fields[:len(fields)-1] {
		source = path.Clean("/" + source)
		if fromStage && (source == "/" || source == "/src") {
			return true
		}
		parent := ""
		for _, component := range strings.Split(source, "/") {
			if match, err := path.Match(component, "scripts"); (match || err != nil) && parent != "dashboard" {
				return true
			}
			parent = component
		}
	}
	return false
}

// checkMirrorSteps reports how a Dockerfile breaks the mirror contract: every
// command that downloads runs through scripts/docker/mirror.sh with the token
// and CA secrets mounted, and the helper and secrets stay out of the image.
func checkMirrorSteps(content string) (problems []string, helperSteps int) {
	if escapeSetting.MatchString(content) {
		problems = append(problems, "changes the escape character, which this check does not follow")
	}
	args, read := map[string]bool{}, map[string]bool{}
	inStage := false
	// A mirror arg that no helper command of its stage reads is neither
	// validated nor used, but still ends up in the image history.
	endStage := func() {
		for arg := range args {
			if inStage && isMirrorArg(arg) && !read[arg] {
				problems = append(problems, "stage declares ARG "+arg+" but no helper command reads it")
			}
		}
		args, read = map[string]bool{}, map[string]bool{}
	}
	for _, line := range joinDockerfileLogicalLines(content) {
		line = strings.TrimSpace(line)
		instruction, rest, _ := strings.Cut(strings.ReplaceAll(line, "\t", " "), " ")
		instruction = strings.ToUpper(instruction)
		if slices.Contains([]string{"RUN", "COPY", "ADD"}, instruction) && strings.Contains(rest, "<<") {
			problems = append(problems, "uses a here-document, whose lines this check cannot see: "+line)
		}
		switch instruction {
		case "ONBUILD":
			problems = append(problems, "defers an instruction this check cannot see: "+line)
		case "FROM":
			endStage()
			inStage = true
		case "ARG":
			args[declaredArg.FindStringSubmatch(line)[1]] = true
		case "COPY", "ADD":
			if copiesHelper(rest) || strings.Contains(rest, "/run/") || strings.Contains(rest, "--from=mirror") {
				problems = append(problems, "copies the build helper or a secret: "+line)
			}
			if remoteSource.MatchString(rest) {
				problems = append(problems, "downloads outside the helper: "+line)
			}
		case "RUN":
			var flags []string
			rest = strings.TrimSpace(rest)
			for m := runFlag.FindString(rest); m != ""; m = runFlag.FindString(rest) {
				flags = append(flags, strings.TrimSpace(m))
				rest = strings.TrimSpace(strings.TrimPrefix(rest, m))
			}
			outside := strings.ReplaceAll(rest, mirrorHelper, "")
			if strings.Contains(outside, "/run/") || strings.Contains(outside, "bootstrap-ca") {
				problems = append(problems, "handles a secret or the helper's files directly: "+line)
			}
			const define = `mirror() { ` + mirrorHelper + `"$@"; };`
			short := strings.Contains(rest, define)
			usesHelper := false
			for _, command := range commandBreak.Split(strings.Replace(rest, define, "", 1), -1) {
				command = strings.TrimSpace(command)
				tool, helped := strings.CutPrefix(command, mirrorHelper)
				if !helped && short {
					tool, helped = strings.CutPrefix(command, "mirror ")
				}
				if !helped {
					if fetchCommand.MatchString(command + " ") {
						problems = append(problems, "downloads outside the helper: "+command)
					}
					continue
				}
				usesHelper = true
				tool, _, _ = strings.Cut(strings.TrimSpace(tool), " ")
				required, known := mirrorToolArgs[tool]
				if !known {
					problems = append(problems, "unknown helper tool: "+command)
				}
				for _, arg := range required {
					read[arg] = true
					if !args[arg] {
						problems = append(problems, "stage does not declare ARG "+arg+" for: "+command)
					}
				}
			}
			for _, flag := range flags {
				allowed := slices.Contains(requiredMounts, flag) || flag == helperContextMount || flag == bootstrapMount
				if !usesHelper || !allowed {
					problems = append(problems, "unapproved RUN option "+flag+": "+line)
				}
			}
			if usesHelper {
				helperSteps++
				for _, mount := range requiredMounts {
					if !slices.Contains(flags, mount) && !(mount == helperMount && slices.Contains(flags, helperContextMount)) {
						problems = append(problems, "helper step lacks "+mount+": "+line)
					}
				}
			}
		}
	}
	endStage()
	return problems, helperSteps
}

func TestImageDownloadsUseTheMirrorHelper(t *testing.T) {
	steps := map[string]int{
		"../Dockerfile": 3, "../Dockerfile.controller": 4, "../Dockerfile.browser-generator": 4,
		"../runners/java_vuser/Dockerfile": 3, "../runners/java_vuser/Dockerfile.broker": 1,
		"../runners/java_vuser/Dockerfile.facade": 1, "../runners/java_vuser/Dockerfile.supervisor": 3,
		"../deployments/docker/ha-lab/tools/Dockerfile": 1,
	}
	for _, rel := range mirrorDockerfiles {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		content := string(data)
		problems, got := checkMirrorSteps(content)
		for _, problem := range problems {
			t.Errorf("%s %s", rel, problem)
		}
		if got != steps[rel] {
			t.Errorf("%s has %d helper steps, want %d", rel, got, steps[rel])
		}
		// The final stage gets built files only, never the build context.
		final := content[strings.LastIndex(content, "\nFROM ")+1:]
		if regexp.MustCompile(`(?m)^(?:COPY|ADD)\s+(?:--\S+\s+)*(?:\.|\./|scripts\S*)\s`).MatchString(final) {
			t.Errorf("%s copies the build context into its final stage", rel)
		}
	}
	for _, rel := range []string{"../Dockerfile.controller", "../Dockerfile.browser-generator"} {
		for _, line := range joinDockerfileLogicalLines(readRepoFile(t, strings.TrimPrefix(rel, "../"))) {
			if strings.Contains(line, "mirror apt-get update") && !strings.Contains(line, bootstrapMount) {
				t.Errorf("%s first apt step lacks the bootstrap roots mount", rel)
			}
		}
	}
	helper := strings.Join(requiredMounts, " ")
	const apkArgs = "ARG APK_MIRROR\nARG JFROG_USER\nARG JFROG_LOGIN_HOSTS\n"
	if problems, _ := checkMirrorSteps("FROM x\n" + apkArgs + "RUN " + helper + " " + mirrorHelper + "apk add jq"); len(problems) != 0 {
		t.Errorf("checkMirrorSteps refuses the approved form: %q", problems)
	}
	for _, good := range []string{
		"COPY . .",
		"COPY dashboard/scripts/check-node-version.mjs ./dashboard/scripts/check-node-version.mjs",
		"COPY --from=builder /src/dashboard/scripts/x.mjs /x.mjs",
		"COPY tool.sh ./scripts/",
		"RUN echo failed >&2; ls >/dev/null 2>&1 && \\\n\t# comment\n\ttrue",
		"RUN go run ./cmd/x",
	} {
		if problems, _ := checkMirrorSteps("FROM x\n" + good); len(problems) != 0 {
			t.Errorf("checkMirrorSteps refuses %q: %q", good, problems)
		}
	}
	for _, bad := range []string{
		"RUN --mount=type=secret,id=artifactory_ca,target=/usr/local/share/ca-certificates/corp.crt update-ca-certificates",
		"RUN --mount=type=bind,source=scripts/docker,target=/x cp -r /x /opt/helper",
		"RUN --mount=type=secret,id=jfrog_token,env=TOK echo $TOK > /etc/tok",
		"RUN <<EOF\napk add curl\nEOF",
		"RUN --mount=type=secret,id=artifactory_ca update-ca-certificates",
		"ONBUILD RUN apk add curl",
		"COPY --from=mirror mirror.sh /opt/",
		apkArgs + "RUN " + helper + " --mount=type=secret,id=artifactory_ca,target=/etc/corp.pem " + mirrorHelper + "apk add jq",
		apkArgs + "RUN " + helper + " " + mirrorHelper + "apk add jq; cp -r /run/apexload-build /opt/",
		apkArgs + "ARG PLAYWRIGHT_DOWNLOAD_HOST\nRUN " + helper + " " + mirrorHelper + "apk add jq",
		"RUN set -eu; \\\n# comment\napk add curl",
		"RUN set -eu; \\\n\n  \napk add curl",
		"RUN set -eu; \\\n# comment \\\napk add curl",
		"# comment \\\nRUN apk add curl",
		"RUN ap\\\nk add jq",
		apkArgs + "RUN " + helper + " " + mirrorHelper + "apk add jq & curl https://x",
		apkArgs + "RUN " + helper + " " + mirrorHelper + "apk add `curl https://x`",
		"COPY scripts /opt/scripts",
		"COPY ./scripts/./docker /opt/",
		"COPY --chmod=755 go.mod docs/../scripts/ /opt/",
		`COPY ["scripts", "/opt/"]`,
		"COPY script? /opt/",
		"COPY --from=builder /src/scripts /opt/",
		"COPY --from=builder /src/ /opt/",
		"ADD git@github.com:x/y.git /x",
		"# escape=`\nRUN true",
		"RUN yarn install",
		"RUN go run x@latest",
		"RUN apk add --no-cache curl",
		"RUN set -eu; \\\n\tapk --no-cache add curl",
		"RUN true && apt-get -y install jq",
		"RUN npm --prefix dashboard ci",
		"RUN if true; then go mod download; fi",
		"RUN echo $(curl https://example.com)",
		"RUN node /opt/playwright-driver/package/cli.js install chromium",
		"ADD https://example.com/x /x",
		"COPY scripts/docker/ /opt/",
		"RUN --mount=type=secret,id=artifactory_ca cp /run/secrets/artifactory_ca /usr/local/share/",
		apkArgs + "RUN " + mirrorHelper + "apk add jq",
		"RUN " + helper + " " + mirrorHelper + "apk add jq",
	} {
		if problems, _ := checkMirrorSteps("FROM x\n" + bad); len(problems) == 0 {
			t.Errorf("checkMirrorSteps accepts %q", bad)
		}
	}
}

// az acr build runs without BuildKit and rejects RUN --mount, which every
// image Dockerfile uses.
func TestNoClassicBuilderForMountedDockerfiles(t *testing.T) {
	root := repoRoot(t)
	files := []string{filepath.Join(root, "Makefile")}
	for _, dir := range []string{".github", "scripts"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() && slices.Contains([]string{".yml", ".yaml", ".sh", ".py", ".ps1"}, filepath.Ext(path)) {
				files = append(files, path)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for number, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "#") && (strings.Contains(line, "az acr build") || strings.Contains(line, "DOCKER_BUILDKIT=0")) {
				t.Errorf("%s:%d builds without BuildKit: %s", path, number+1, line)
			}
		}
	}
}

func testCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "mirror test CA"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// mirrorRun runs a copy of mirror.sh whose fixed paths point into a temporary
// directory, with stand-ins for the package managers.
type mirrorRun struct {
	args      []string
	env       []string
	token, ca *string
	stubs     map[string]string // name -> shell body
	roots     string            // system CA store contents
	bootstrap string            // builder stage roots contents
}

const (
	stockRepositories = "https://dl-cdn.alpinelinux.org/alpine/v3.24/main\n"
	stockSources      = "URIs: https://deb.debian.org/debian\nURIs: https://deb.debian.org/debian-security\n"
)

// mirrorShell runs the helper; forEachMirrorShell also tries busybox ash, the
// shell of the Alpine stages, where it is installed.
var mirrorShell = []string{"sh"}

func forEachMirrorShell(t *testing.T, test func(*testing.T)) {
	t.Run("sh", test)
	t.Run("busybox_ash", func(t *testing.T) {
		if _, err := exec.LookPath("busybox"); err != nil {
			t.Skip("busybox not available")
		}
		defer func(shell []string) { mirrorShell = shell }(mirrorShell)
		mirrorShell = []string{"busybox", "ash"}
		test(t)
	})
}

func (r mirrorRun) run(t *testing.T) (stdout, stderr string, err error) {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, content string, mode os.FileMode) string {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	script := strings.NewReplacer(
		"/run/secrets/", dir+"/secrets/", "/etc/", dir+"/etc/", "/tmp/", dir+"/tmp/",
	).Replace(readRepoFile(t, "scripts/docker/mirror.sh"))
	helper := write("helper/mirror.sh", script, 0o644)
	write("helper/parse-url.cjs", readRepoFile(t, "scripts/docker/parse-url.cjs"), 0o644)
	write("tmp/keep", "", 0o644)
	repositories := write("etc/apk/repositories", stockRepositories, 0o644)
	sources := write("etc/apt/sources.list.d/debian.sources", stockSources, 0o644)
	if r.token != nil {
		write("secrets/jfrog_token", *r.token, 0o400)
	}
	if r.ca != nil {
		write("secrets/artifactory_ca", *r.ca, 0o400)
	}
	if r.roots != "" {
		write("etc/ssl/certs/ca-certificates.crt", r.roots, 0o644)
	}
	if r.bootstrap != "" {
		write("tmp/bootstrap-ca.crt", r.bootstrap, 0o644)
	}
	for name, body := range r.stubs {
		write("bin/"+name, "#!/bin/sh\n"+body+"\n", 0o755)
	}
	command := exec.Command(mirrorShell[0], append(append(slices.Clone(mirrorShell[1:]), helper), r.args...)...)
	command.Dir = dir // outside this module, for a real go command
	command.Env = append([]string{"PATH=" + filepath.Join(dir, "bin") + ":" + os.Getenv("PATH"), "HOME=" + dir}, r.env...)
	var out, errOut bytes.Buffer
	command.Stdout, command.Stderr = &out, &errOut
	err = command.Run()
	left, readErr := os.ReadDir(filepath.Join(dir, "tmp"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, entry := range left {
		if entry.Name() != "keep" && entry.Name() != "bootstrap-ca.crt" {
			t.Errorf("the helper left %s behind", entry.Name())
		}
	}
	for path, want := range map[string]string{repositories: stockRepositories, sources: stockSources} {
		if got, readErr := os.ReadFile(path); readErr != nil || string(got) != want {
			t.Errorf("the image's own %s changed: %q", path, got)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "etc/apt")); len(entries) != 1 {
		t.Errorf("the helper added files to /etc/apt: %v", entries)
	}
	return strings.ReplaceAll(out.String(), dir, ""), strings.ReplaceAll(errOut.String(), dir, ""), err
}

// check runs the case and compares it with the expected error or output.
func (r mirrorRun) check(t *testing.T, wantErr string, want, notWant []string) string {
	t.Helper()
	out, errOut, err := r.run(t)
	if wantErr != "" {
		if err == nil || !strings.Contains(errOut, wantErr) {
			t.Fatalf("want error %q, got %v (stdout %q, stderr %q)", wantErr, err, out, errOut)
		}
		if out != "" {
			t.Errorf("the tool ran despite the error: %q", out)
		}
		return out
	}
	if err != nil {
		t.Fatalf("unexpected error: %v (stdout %q, stderr %q)", err, out, errOut)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("output %q missing %q", out, w)
		}
	}
	for _, nw := range notWant {
		if strings.Contains(out, nw) {
			t.Errorf("output %q unexpectedly contains %q", out, nw)
		}
	}
	return out
}

const (
	npmStub   = `echo "ARGS=$*"; if [ -n "${NPM_CONFIG_USERCONFIG:-}" ]; then echo "MODE=$(ls -ld "${NPM_CONFIG_USERCONFIG}" | cut -c1-10)"; echo "AUTH=$(cat "${NPM_CONFIG_USERCONFIG}")"; else echo "NOAUTH"; fi; echo "REG=${NPM_CONFIG_REGISTRY}"`
	netrcStub = `echo "ARGS=$*"; if [ -n "${NETRC:-}" ]; then echo "MODE=$(ls -ld "${NETRC}" | cut -c1-10)"; cat "${NETRC}"; else echo "NONETRC"; fi`
	apkStub   = netrcStub + `; if [ "$1" = "--repositories-file" ]; then cat "$2"; else echo "DEFAULT_APK"; fi`
	aptStub   = `echo "APT_ARGS=$*"; if [ -n "${APT_CONFIG:-}" ]; then cat "${APT_CONFIG}"; work="$(dirname "${APT_CONFIG}")"; ls -ld "${work}" | cut -c1-10; cat "${work}"/sources.list.d/* 2>/dev/null; for f in "${work}"/auth.conf.d/*; do if [ -f "$f" ]; then echo "MODE=$(ls -ld "$f" | cut -c1-10)"; cat "$f"; fi; done; else echo "STOCK_APT"; fi`
)

func TestMirrorHelper(t *testing.T) { forEachMirrorShell(t, testMirrorHelper) }

func testMirrorHelper(t *testing.T) {
	for _, tool := range []string{"sh", "node"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	strPtr := func(s string) *string { return &s }

	t.Run("npm", func(t *testing.T) {
		cases := []struct {
			name       string
			reg        string
			secret     *string
			wantErrMsg string
			wantOut    []string
		}{
			{"private_with_token", "https://jfrog.corp/npm", strPtr("s3cr3t\n"), "", []string{"MODE=-rw-------", "AUTH=//jfrog.corp/npm/:_authToken=s3cr3t"}},
			{"at_sign_in_path_allowed", "https://jfrog.corp/artifactory/api/npm/@org-virtual/", strPtr("s3cr3t\n"), "", []string{"MODE=-rw-------", "AUTH=//jfrog.corp/artifactory/api/npm/@org-virtual/:_authToken=s3cr3t"}},
			{"uppercase_and_default_port_normalized", "https://JFROG.CORP:443/npm", strPtr("s3cr3t\n"), "", []string{"AUTH=//jfrog.corp/npm/:_authToken=s3cr3t", "REG=https://jfrog.corp/npm/"}},
			{"trailing_slashes_collapsed", "https://jfrog.corp/npm//", strPtr("s3cr3t\n"), "", []string{"AUTH=//jfrog.corp/npm/:_authToken=s3cr3t", "REG=https://jfrog.corp/npm/\n"}},
			{"query_rejected", "https://jfrog.corp/npm?foo=bar", strPtr("s3cr3t\n"), "must not contain query strings or fragments", nil},
			{"fragment_rejected", "https://jfrog.corp/npm#frag", strPtr("s3cr3t\n"), "must not contain query strings or fragments", nil},
			{"backslash_bypass_rejected", `https://registry.npmjs.org\npm`, strPtr("s3cr3t\n"), "must not contain backslashes", nil},
			{"pct_encoded_public_host_skips_auth", "https://%72egistry.npmjs.org/", strPtr("s3cr3t\n"), "", []string{"NOAUTH"}},
			{"pct_encoded_trailing_dot_public_host_skips_auth", "https://registry.npmjs.org%2e/", strPtr("s3cr3t\n"), "", []string{"NOAUTH"}},
			{"http_with_token_rejected", "http://jfrog.corp/npm/", strPtr("s3cr3t\n"), "authenticated NPM_CONFIG_REGISTRY must use https://", nil},
			{"public_trailing_dot_skips_auth", "https://REGISTRY.NPMJS.ORG./", strPtr("s3cr3t\n"), "", []string{"NOAUTH"}},
			{"crlf_only_secret_skips_auth", "https://jfrog.corp/npm/", strPtr("\r\n"), "", []string{"NOAUTH"}},
			{"multiline_token_rejected", "https://jfrog.corp/npm/", strPtr("tok1\ntok2\n"), "jfrog_token must not contain whitespace", nil},
			{"whitespace_secret_rejected", "https://jfrog.corp/npm/", strPtr("  \n"), "jfrog_token must not contain whitespace", nil},
			{"inline_creds_rejected", "https://u:p@jfrog.corp/npm/", nil, "must not contain embedded credentials", nil},
			{"empty_userinfo_at_rejected", "https://@jfrog.corp/npm/", nil, "must not contain embedded credentials", nil},
			{"empty_userinfo_colon_at_rejected", "https://:@jfrog.corp/npm/", nil, "must not contain embedded credentials", nil},
			{"single_slash_empty_userinfo_rejected", "https:/@jfrog.corp/", nil, "with a non-empty host", nil},
			{"single_slash_colon_at_rejected", "https:/:@jfrog.corp/", nil, "with a non-empty host", nil},
			{"triple_slash_no_at_rejected", "https:///jfrog.corp/", nil, "with a non-empty host", nil},
			{"triple_slash_at_rejected", "https:///@jfrog.corp/", nil, "with a non-empty host", nil},
			{"path_whitespace_rejected", "https://jfrog.corp/npm repo/", nil, "must not contain whitespace", nil},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				mirrorRun{args: []string{"npm", "ci"}, env: []string{"NPM_CONFIG_REGISTRY=" + tc.reg}, token: tc.secret, stubs: map[string]string{"npm": npmStub}}.
					check(t, tc.wantErrMsg, append(tc.wantOut, "ARGS=ci"), nil)
			})
		}
		t.Run("allow_list_excludes_the_registry", func(t *testing.T) {
			mirrorRun{args: []string{"npm", "ci"}, env: []string{"NPM_CONFIG_REGISTRY=https://jfrog.corp/npm", "JFROG_LOGIN_HOSTS=other.corp"}, token: strPtr("tok"), stubs: map[string]string{"npm": npmStub}}.
				check(t, "", []string{"NOAUTH"}, []string{"tok"})
		})
	})

	t.Run("go", func(t *testing.T) {
		cases := []struct {
			name       string
			goproxy    string
			user       string
			hosts      string
			secret     *string
			wantErrMsg string
			want       []string
			notWant    []string
			wantCnt    map[string]int
		}{
			{
				name:    "comma_pipe_dedup_port_preserved_skip_public_trailing_dot",
				goproxy: "https://proxy.golang.org.,HTTPS://JFROG.CORP:8443/go@v1|https://jfrog.corp:8443/go2|https://[2001:db8::1]:9443/go|https://[2001:db8::1]:9443/go2,direct",
				user:    "ci-bot",
				hosts:   "jfrog.corp,[2001:DB8::1]:9443",
				secret:  strPtr("tok&123\n"),
				want: []string{
					"MODE=-rw-------",
					"machine jfrog.corp:8443 login ci-bot password tok&123",
					"machine [2001:db8::1]:9443 login ci-bot password tok&123",
				},
				wantCnt: map[string]int{
					"machine JFROG.CORP:8443 login ci-bot password tok&123":    1, // as typed, for Go
					"machine jfrog.corp:8443 login ci-bot password tok&123":    1,
					"machine [2001:db8::1]:9443 login ci-bot password tok&123": 1,
				},
				notWant: []string{"machine proxy.golang.org", "machine sum.golang.org"},
			},
			{
				name:    "trailing_dot_host_kept_for_go",
				goproxy: "https://jfrog.corp./go",
				user:    "ci-bot",
				hosts:   "jfrog.corp",
				secret:  strPtr("tok\n"),
				want:    []string{"machine jfrog.corp. login ci-bot password tok", "machine jfrog.corp login ci-bot password tok"},
			},
			{
				name:    "trailing_slashes_dropped",
				goproxy: "https://jfrog.corp/go//,https://b.corp/go/|direct",
				user:    "ci-bot",
				want:    []string{"GOPROXY=https://jfrog.corp/go,https://b.corp/go|direct\n"},
			},
			{
				name:    "no_secret_skips_netrc",
				goproxy: "https://jfrog.corp/go",
				user:    "ci-bot",
				secret:  nil,
				want:    []string{"NONETRC"},
			},
			{
				name:       "uppercase_https_inline_creds_rejected",
				goproxy:    "HTTPS://u:p@jfrog.corp/go",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "uppercase_http_inline_creds_rejected",
				goproxy:    "HTTP://u:p@jfrog.corp/go",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "second_entry_inline_creds_rejected",
				goproxy:    "https://jfrog.corp/go|https://u:p@jfrog2.corp/go",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "triple_slash_rejected",
				goproxy:    "https:///jfrog.corp/go",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must include a non-empty host",
			},
			{
				name:       "http_after_https_same_host_rejected",
				goproxy:    "https://jfrog.corp/go|http://jfrog.corp/go",
				user:       "ci-bot",
				secret:     strPtr("tok\n"),
				wantErrMsg: "authenticated GOPROXY must use https://",
			},
			{
				name:       "http_with_token_rejected",
				goproxy:    "http://jfrog.corp/go",
				user:       "ci-bot",
				secret:     strPtr("tok\n"),
				wantErrMsg: "authenticated GOPROXY must use https://",
			},
			{
				name:       "empty_user_rejected",
				goproxy:    "https://jfrog.corp/go",
				user:       "",
				secret:     strPtr("tok\n"),
				wantErrMsg: "JFROG_USER must not be empty",
			},
			{
				name:       "whitespace_user_rejected",
				goproxy:    "https://jfrog.corp/go",
				user:       "ci bot",
				secret:     strPtr("tok\n"),
				wantErrMsg: "JFROG_USER must not contain whitespace",
			},
			{
				name:       "whitespace_tok_rejected",
				goproxy:    "https://jfrog.corp/go",
				user:       "ci-bot",
				secret:     strPtr("tok 1\n"),
				wantErrMsg: "jfrog_token must not contain whitespace",
			},
			{
				name:       "multiline_token_rejected",
				goproxy:    "https://jfrog.corp/go",
				user:       "ci-bot",
				secret:     strPtr("tok1\ntok2\n"),
				wantErrMsg: "jfrog_token must not contain whitespace",
			},
			{
				name:       "whitespace_authority_rejected",
				goproxy:    "https://jfrog.corp\n/go",
				user:       "ci-bot",
				secret:     strPtr("tok\n"),
				wantErrMsg: "GOPROXY must not contain whitespace",
			},
			{
				name:    "crlf_only_secret_skips_auth",
				goproxy: "https://jfrog.corp/go",
				user:    "ci-bot",
				secret:  strPtr("\r\n"),
				want:    []string{"NONETRC"},
			},
			{
				name:       "inline_creds_rejected",
				goproxy:    "https://u:p@jfrog.corp/go",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "empty_userinfo_at_rejected",
				goproxy:    "https://@jfrog.corp/go",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "empty_userinfo_colon_at_rejected",
				goproxy:    "https://:@jfrog.corp/go",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "backslash_before_at_rejected",
				goproxy:    `https://jfrog.corp\@evil.com/go`,
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:    "fallback_proxy_gets_no_token_by_default",
				goproxy: "https://proxy.golang.org,https://jfrog.corp/go,https://goproxy.example/go,direct",
				user:    "ci-bot",
				secret:  strPtr("tok\n"),
				want:    []string{"machine jfrog.corp login ci-bot password tok"},
				notWant: []string{"machine goproxy.example", "machine proxy.golang.org"},
			},
			{
				name:    "allow_list_excludes_the_mirror",
				goproxy: "https://jfrog.corp/go",
				user:    "ci-bot",
				hosts:   "other.corp",
				secret:  strPtr("tok\n"),
				want:    []string{"NONETRC"},
			},
			{
				name:    "allow_list_port_must_match",
				goproxy: "https://jfrog.corp:8443/go",
				user:    "ci-bot",
				hosts:   "jfrog.corp:9443",
				secret:  strPtr("tok\n"),
				want:    []string{"NONETRC"},
			},
			{
				name:       "allow_list_with_public_host_rejected",
				goproxy:    "https://jfrog.corp/go",
				user:       "ci-bot",
				hosts:      "jfrog.corp,Proxy.Golang.Org.",
				secret:     strPtr("tok\n"),
				wantErrMsg: "must not name the public host proxy.golang.org",
			},
			{
				name:       "allow_list_with_url_rejected",
				goproxy:    "https://jfrog.corp/go",
				user:       "ci-bot",
				hosts:      "https://jfrog.corp",
				secret:     strPtr("tok\n"),
				wantErrMsg: "JFROG_LOGIN_HOSTS must be a comma-separated list",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := []string{"GOPROXY=" + tc.goproxy, "GOSUMDB=off", "JFROG_USER=" + tc.user, "JFROG_LOGIN_HOSTS=" + tc.hosts}
				out := mirrorRun{args: []string{"go", "mod", "download"}, env: env, token: tc.secret, stubs: map[string]string{"go": netrcStub + `; echo "GOPROXY=${GOPROXY}"`}}.
					check(t, tc.wantErrMsg, tc.want, tc.notWant)
				for line, wantN := range tc.wantCnt {
					if gotN := strings.Count(out, line); gotN != wantN {
						t.Errorf("output count for %q = %d, want %d\n%s", line, gotN, wantN, out)
					}
				}
			})
		}
	})

	t.Run("go_sumdb_credentials_rejected", func(t *testing.T) {
		mirrorRun{args: []string{"go", "mod", "download"}, env: []string{"GOSUMDB=sum.corp+1+key https://u:p@sum.corp"}, stubs: map[string]string{"go": netrcStub}}.
			check(t, "GOSUMDB must not contain embedded credentials", nil, nil)
	})

	t.Run("apk", func(t *testing.T) {
		cases := []struct {
			name       string
			mirror     string
			user       string
			secret     *string
			wantErrMsg string
			want       []string
			notWant    []string
		}{
			{
				name:    "netrc_auth_and_single_pass_credential_free_repos",
				mirror:  "https://jfrog.corp:8443/http://dl-cdn.alpinelinux.org/alpine",
				user:    "ci+bot",
				secret:  strPtr("a&b|c:@/%+=\n"),
				want:    []string{"https://jfrog.corp:8443/http://dl-cdn.alpinelinux.org/alpine/v3.24/main", "MODE=-rw-------", "machine jfrog.corp login ci+bot password a&b|c:@/%+="},
				notWant: []string{"ci+bot:", "a&b|c:@/%+=@"},
			},
			{
				name:   "host_as_typed_and_trailing_slashes_dropped",
				mirror: "https://JFROG.corp./alpine//",
				user:   "ci-bot",
				secret: strPtr("s3cr3t\n"),
				want:   []string{"https://JFROG.corp./alpine/v3.24/main", "machine JFROG.corp. login ci-bot", "machine jfrog.corp login ci-bot"},
			},
			{
				name:    "at_sign_in_path_allowed",
				mirror:  "https://jfrog.corp/alpine/@team",
				user:    "ci-bot",
				secret:  strPtr("s3cr3t\n"),
				want:    []string{"https://jfrog.corp/alpine/@team/v3.24/main", "MODE=-rw-------", "machine jfrog.corp login ci-bot password s3cr3t"},
				notWant: []string{"ci-bot:s3cr3t@"},
			},
			{
				name:       "http_with_token_rejected",
				mirror:     "http://jfrog.corp/alpine",
				user:       "ci-bot",
				secret:     strPtr("s3cr3t\n"),
				wantErrMsg: "authenticated APK_MIRROR must use https://",
			},
			{
				name:       "multiline_token_rejected",
				mirror:     "https://jfrog.corp/alpine",
				user:       "ci-bot",
				secret:     strPtr("tok1\ntok2\n"),
				wantErrMsg: "jfrog_token must not contain whitespace",
			},
			{
				name:    "public_trailing_dot_skips_auth",
				mirror:  "https://dl-cdn.alpinelinux.org./alpine",
				user:    "ci-bot",
				secret:  strPtr("s3cr3t\n"),
				want:    []string{"https://dl-cdn.alpinelinux.org./alpine/v3.24/main", "NONETRC"},
				notWant: []string{"s3cr3t"},
			},
			{
				name:       "path_whitespace_rejected",
				mirror:     "https://jfrog.corp/my alpine",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "APK_MIRROR must not contain whitespace",
			},
			{
				name:       "inline_creds_rejected",
				mirror:     "https://u:p@jfrog.corp/alpine",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "empty_userinfo_at_rejected",
				mirror:     "https://@jfrog.corp/alpine",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "empty_userinfo_colon_at_rejected",
				mirror:     "https://:@jfrog.corp/alpine",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "backslash_before_at_rejected",
				mirror:     `https://jfrog.corp\@evil.com/alpine`,
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:    "crlf_only_secret_skips_auth",
				mirror:  "https://jfrog.corp/alpine",
				user:    "ci-bot",
				secret:  strPtr("\r\n"),
				want:    []string{"https://jfrog.corp/alpine/v3.24/main", "NONETRC"},
				notWant: []string{"machine "},
			},
			{
				name:       "triple_slash_rejected",
				mirror:     "https:///jfrog.corp/alpine",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must include a non-empty host",
			},
			{
				name:       "hostless_port_rejected",
				mirror:     "https://:8443/alpine",
				user:       "ci-bot",
				secret:     nil,
				wantErrMsg: "must include a non-empty host",
			},
			{
				name:       "double_scheme_rejected",
				mirror:     "http://https://jfrog.corp/alpine",
				user:       "ci-bot",
				secret:     strPtr("s3cr3t\n"),
				wantErrMsg: "authenticated APK_MIRROR must use https://",
			},
			{
				name:       "empty_user_rejected",
				mirror:     "https://jfrog.corp/alpine",
				user:       "",
				secret:     strPtr("s3cr3t\n"),
				wantErrMsg: "JFROG_USER must not be empty",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				mirrorRun{args: []string{"apk", "add", "curl"}, env: []string{"APK_MIRROR=" + tc.mirror, "JFROG_USER=" + tc.user}, token: tc.secret, stubs: map[string]string{"apk": apkStub}}.
					check(t, tc.wantErrMsg, tc.want, append(tc.notWant, "DEFAULT_APK"))
			})
		}
		t.Run("default_is_plain_apk", func(t *testing.T) {
			mirrorRun{args: []string{"apk", "add", "curl"}, token: strPtr("tok"), stubs: map[string]string{"apk": apkStub}}.
				check(t, "", []string{"ARGS=add curl\n", "DEFAULT_APK", "NONETRC"}, nil)
		})
	})

	t.Run("apt", func(t *testing.T) {
		cases := []struct {
			name       string
			mirror     string
			sec        string
			user       string
			secret     *string
			wantErrMsg string
			wantAuth   []string
			wantCnt    map[string]int
			notAuth    []string
			wantSrc    []string
		}{
			{
				name:    "default_empty_trap_clean",
				mirror:  "",
				sec:     "",
				user:    "ci-bot",
				secret:  nil,
				wantSrc: []string{"https://deb.debian.org/debian"},
			},
			{
				name:       "sec_without_mirror_rejected",
				mirror:     "",
				sec:        "https://sec.corp/debian-security",
				user:       "ci-bot",
				wantErrMsg: "APT_SECURITY_MIRROR requires APT_MIRROR to be set",
			},
			{
				name:     "single_pass_upstream_sec_and_port_preserved",
				mirror:   "https://jfrog.corp:8443/debian/@team",
				sec:      "http://deb.debian.org/debian-security",
				user:     "ci-bot",
				secret:   strPtr("s3cr3t\n"),
				wantAuth: []string{"MODE=-rw-------", "machine jfrog.corp:8443 login ci-bot password s3cr3t"},
				wantCnt:  map[string]int{"machine jfrog.corp:8443 login ci-bot password s3cr3t": 1},
				notAuth:  []string{"deb.debian.org"},
				wantSrc:  []string{"URIs: https://jfrog.corp:8443/debian/@team\n", "URIs: http://deb.debian.org/debian-security\n"},
			},
			{
				name:     "host_as_typed_and_trailing_slashes_dropped",
				mirror:   "https://JFROG.corp/debian//",
				sec:      "https://jfrog.corp/debian-security//",
				user:     "ci-bot",
				secret:   strPtr("s3cr3t\n"),
				wantAuth: []string{"machine JFROG.corp login ci-bot", "machine jfrog.corp login ci-bot"},
				wantSrc:  []string{"URIs: https://JFROG.corp/debian\n", "URIs: https://jfrog.corp/debian-security\n"},
			},
			{
				name:    "dedup_same_authority_and_ipv6",
				mirror:  "https://[2001:db8::1]:8443/debian",
				sec:     "https://[2001:db8::1]:8443/debian-security",
				user:    "ci-bot",
				secret:  strPtr("s3cr3t\n"),
				wantCnt: map[string]int{"machine [2001:db8::1]:8443 login ci-bot password s3cr3t": 1},
			},
			{
				name:       "http_mirror_with_token_rejected",
				mirror:     "http://jfrog.corp/debian",
				user:       "ci-bot",
				secret:     strPtr("s3cr3t\n"),
				wantErrMsg: "authenticated APT_MIRROR/APT_SECURITY_MIRROR must use https://",
			},
			{
				name:       "http_sec_with_https_mirror_and_token_rejected",
				mirror:     "https://jfrog.corp/debian",
				sec:        "http://sec.corp/debian-security",
				user:       "ci-bot",
				secret:     strPtr("s3cr3t\n"),
				wantErrMsg: "authenticated APT_MIRROR/APT_SECURITY_MIRROR must use https://",
			},
			{
				name:       "inline_creds_mirror_rejected",
				mirror:     "https://u:p@jfrog.corp/debian",
				user:       "ci-bot",
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "empty_userinfo_at_mirror_rejected",
				mirror:     "https://@jfrog.corp/debian",
				user:       "ci-bot",
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "empty_userinfo_colon_at_mirror_rejected",
				mirror:     "https://:@jfrog.corp/debian",
				user:       "ci-bot",
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "backslash_before_at_mirror_rejected",
				mirror:     `https://jfrog.corp\@evil.com/debian`,
				user:       "ci-bot",
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "inline_creds_sec_rejected",
				mirror:     "https://jfrog.corp/debian",
				sec:        "https://u:p@sec.corp/debian-security",
				user:       "ci-bot",
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "triple_slash_mirror_rejected",
				mirror:     "https:///jfrog.corp/debian",
				user:       "ci-bot",
				wantErrMsg: "must include a non-empty host",
			},
			{
				name:       "triple_slash_sec_rejected",
				mirror:     "https://jfrog.corp/debian",
				sec:        "https:///sec.corp/debian-security",
				user:       "ci-bot",
				wantErrMsg: "must include a non-empty host",
			},
			{
				name:       "hostless_port_mirror_rejected",
				mirror:     "https://:8443/debian",
				user:       "ci-bot",
				wantErrMsg: "must include a non-empty host",
			},
			{
				name:       "hostless_port_sec_rejected",
				mirror:     "https://jfrog.corp/debian",
				sec:        "https://:8443/debian-security",
				user:       "ci-bot",
				wantErrMsg: "must include a non-empty host",
			},
			{
				name:       "double_scheme_mirror_rejected",
				mirror:     "http://https://jfrog.corp/debian",
				user:       "ci-bot",
				secret:     strPtr("s3cr3t\n"),
				wantErrMsg: "authenticated APT_MIRROR/APT_SECURITY_MIRROR must use https://",
			},
			{
				name:       "path_whitespace_rejected",
				mirror:     "https://jfrog.corp/my debian",
				user:       "ci-bot",
				wantErrMsg: "must not contain whitespace",
			},
			{
				name:       "sec_whitespace_rejected",
				mirror:     "https://jfrog.corp/debian",
				sec:        "https://sec.corp/my debian-security",
				user:       "ci-bot",
				wantErrMsg: "must not contain whitespace",
			},
			{
				name:       "multiline_token_rejected",
				mirror:     "https://jfrog.corp/debian",
				user:       "ci-bot",
				secret:     strPtr("tok1\ntok2\n"),
				wantErrMsg: "jfrog_token must not contain whitespace",
			},
			{
				name:    "public_trailing_dot_skips_auth",
				mirror:  "https://deb.debian.org./debian",
				sec:     "https://security.debian.org./debian-security",
				user:    "ci-bot",
				secret:  strPtr("s3cr3t\n"),
				notAuth: []string{"machine "},
			},
			{
				name:    "crlf_only_secret_skips_auth",
				mirror:  "https://jfrog.corp/debian",
				user:    "ci-bot",
				secret:  strPtr("\r\n"),
				notAuth: []string{"machine "},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := []string{"APT_MIRROR=" + tc.mirror, "APT_SECURITY_MIRROR=" + tc.sec, "JFROG_USER=" + tc.user}
				if tc.mirror == "" {
					tc.wantSrc = []string{"STOCK_APT"}
				}
				var notWant []string
				for _, host := range tc.notAuth {
					notWant = append(notWant, "machine "+strings.TrimPrefix(host, "machine "))
				}
				out := mirrorRun{args: []string{"apt-get", "update"}, env: env, token: tc.secret, stubs: map[string]string{"apt-get": aptStub}}.
					check(t, tc.wantErrMsg, append(tc.wantAuth, tc.wantSrc...), notWant)
				for line, wantN := range tc.wantCnt {
					if gotN := strings.Count(out, line); gotN != wantN {
						t.Errorf("apt auth count for %q = %d, want %d\n%s", line, gotN, wantN, out)
					}
				}
			})
		}
	})

	t.Run("playwright", func(t *testing.T) {
		cases := []struct {
			name       string
			mirror     string
			sec        string
			pwHost     string
			user       string
			secret     *string
			failNode   bool
			wantErr    bool
			wantErrMsg string
			wantAuth   []string
		}{
			{
				name:     "authenticated_mirror_restores_umask_and_mode_0600",
				mirror:   "https://jfrog.corp:8443/debian",
				sec:      "https://jfrog.corp:8443/debian-security",
				pwHost:   "https://jfrog.corp/playwright/@org",
				user:     "ci-bot",
				secret:   strPtr("s3cr3t\n"),
				wantAuth: []string{"MODE=-rw-------", "PW_HOST=https://jfrog.corp/playwright/@org", "machine jfrog.corp:8443 login ci-bot password s3cr3t"},
			},
			{
				name:     "no_secret_forwards_pw_host",
				mirror:   "https://jfrog.corp/debian",
				pwHost:   "https://jfrog.corp/playwright",
				user:     "ci-bot",
				secret:   nil,
				wantAuth: []string{"PW_HOST=https://jfrog.corp/playwright"},
			},
			{
				name:     "pw_host_trailing_slashes_dropped",
				pwHost:   "https://jfrog.corp/playwright//",
				user:     "ci-bot",
				wantAuth: []string{"PW_HOST=https://jfrog.corp/playwright\n"},
			},
			{
				name:     "http_pw_host_unauthenticated_allowed",
				mirror:   "",
				pwHost:   "http://jfrog.corp/playwright",
				user:     "ci-bot",
				secret:   nil,
				wantAuth: []string{"PW_HOST=http://jfrog.corp/playwright"},
			},
			{
				name:     "node_failure_cleans_up_jfrog_conf",
				mirror:   "https://jfrog.corp/debian",
				user:     "ci-bot",
				secret:   strPtr("s3cr3t\n"),
				failNode: true,
				wantErr:  true,
			},
			{
				name:       "pw_host_inline_creds_rejected",
				pwHost:     "https://u:p@jfrog.corp/playwright",
				user:       "ci-bot",
				wantErrMsg: "PLAYWRIGHT_DOWNLOAD_HOST must not contain embedded credentials",
			},
			{
				name:       "pw_host_empty_userinfo_at_rejected",
				pwHost:     "https://@jfrog.corp/playwright",
				user:       "ci-bot",
				wantErrMsg: "PLAYWRIGHT_DOWNLOAD_HOST must not contain embedded credentials",
			},
			{
				name:       "pw_host_empty_userinfo_colon_at_rejected",
				pwHost:     "https://:@jfrog.corp/playwright",
				user:       "ci-bot",
				wantErrMsg: "PLAYWRIGHT_DOWNLOAD_HOST must not contain embedded credentials",
			},
			{
				name:       "pw_host_backslash_rejected",
				pwHost:     `https://jfrog.corp\@evil.com`,
				user:       "ci-bot",
				wantErrMsg: "PLAYWRIGHT_DOWNLOAD_HOST must not contain backslashes",
			},
			{
				name:       "pw_host_uppercase_inline_creds_rejected",
				pwHost:     "HTTPS://u:p@jfrog.corp/playwright",
				user:       "ci-bot",
				wantErrMsg: "PLAYWRIGHT_DOWNLOAD_HOST must not contain embedded credentials",
			},
			{
				name:       "pw_host_single_slash_empty_userinfo_rejected",
				pwHost:     "https:/@jfrog.corp/playwright",
				user:       "ci-bot",
				wantErrMsg: "with a non-empty host",
			},
			{
				name:       "pw_host_single_slash_colon_at_rejected",
				pwHost:     "https:/:@jfrog.corp/playwright",
				user:       "ci-bot",
				wantErrMsg: "with a non-empty host",
			},
			{
				name:       "pw_host_triple_slash_no_at_rejected",
				pwHost:     "https:///jfrog.corp/playwright",
				user:       "ci-bot",
				wantErrMsg: "with a non-empty host",
			},
			{
				name:       "pw_host_leading_space_rejected",
				pwHost:     " https://jfrog.corp/playwright",
				user:       "ci-bot",
				wantErrMsg: "PLAYWRIGHT_DOWNLOAD_HOST must not contain whitespace",
			},
			{
				name:       "pw_host_ftp_scheme_rejected",
				pwHost:     "ftp://jfrog.corp/playwright",
				user:       "ci-bot",
				wantErrMsg: "with a non-empty host",
			},
			{
				name:       "inline_creds_mirror_rejected",
				mirror:     "https://u:p@jfrog.corp/debian",
				user:       "ci-bot",
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "empty_userinfo_at_mirror_rejected",
				mirror:     "https://@jfrog.corp/debian",
				user:       "ci-bot",
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "empty_userinfo_colon_at_mirror_rejected",
				mirror:     "https://:@jfrog.corp/debian",
				user:       "ci-bot",
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "backslash_before_at_mirror_rejected",
				mirror:     `https://jfrog.corp\@evil.com/debian`,
				user:       "ci-bot",
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "inline_creds_sec_rejected",
				mirror:     "https://jfrog.corp/debian",
				sec:        "https://u:p@sec.corp/debian-security",
				user:       "ci-bot",
				wantErrMsg: "must not contain embedded credentials",
			},
			{
				name:       "http_mirror_with_token_rejected",
				mirror:     "http://jfrog.corp/debian",
				user:       "ci-bot",
				secret:     strPtr("s3cr3t\n"),
				wantErrMsg: "authenticated APT_MIRROR/APT_SECURITY_MIRROR must use https://",
			},
			{
				name:       "sec_without_mirror_rejected",
				sec:        "https://sec.corp/debian-security",
				user:       "ci-bot",
				wantErrMsg: "APT_SECURITY_MIRROR requires APT_MIRROR to be set",
			},
			{
				name:       "sec_whitespace_rejected",
				mirror:     "https://jfrog.corp/debian",
				sec:        "https://sec.corp/my security",
				user:       "ci-bot",
				wantErrMsg: "must not contain whitespace",
			},
			{
				name:       "http_sec_with_https_mirror_and_token_rejected",
				mirror:     "https://jfrog.corp/debian",
				sec:        "http://sec.corp/debian-security",
				user:       "ci-bot",
				secret:     strPtr("s3cr3t\n"),
				wantErrMsg: "authenticated APT_MIRROR/APT_SECURITY_MIRROR must use https://",
			},
			{
				name:       "empty_user_rejected",
				mirror:     "https://jfrog.corp/debian",
				user:       "",
				secret:     strPtr("s3cr3t\n"),
				wantErrMsg: "JFROG_USER must not be empty",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := []string{"APT_MIRROR=" + tc.mirror, "APT_SECURITY_MIRROR=" + tc.sec, "PLAYWRIGHT_DOWNLOAD_HOST=" + tc.pwHost, "JFROG_USER=" + tc.user}
				run := mirrorRun{args: []string{"playwright", "installer"}, env: env, token: tc.secret,
					stubs: map[string]string{"installer": aptStub + `; echo "PW_HOST=${PLAYWRIGHT_DOWNLOAD_HOST:-}"`}}
				if tc.failNode {
					run.stubs["installer"] = "exit 42"
				}
				if tc.wantErr {
					if _, _, err := run.run(t); err == nil {
						t.Fatal("the helper hid the installer's failure")
					}
					return
				}
				run.check(t, tc.wantErrMsg, tc.wantAuth, nil)
			})
		}
	})
}

// The helper names every host that receives the token, and never prints the
// token, whether the step succeeds or fails.
func TestMirrorHelperOutput(t *testing.T) { forEachMirrorShell(t, testMirrorHelperOutput) }

func testMirrorHelperOutput(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	const secret = "T0kenValue"
	quiet := map[string]string{}
	for _, name := range []string{"npm", "go", "apk", "apt-get", "installer"} {
		quiet[name] = "echo ran"
	}
	mirrors := func(scheme string) []string {
		return []string{
			"NPM_CONFIG_REGISTRY=" + scheme + "://npm.corp:8443/npm", "GOPROXY=" + scheme + "://GO.corp/go," + scheme + "://fallback.corp/go,direct",
			"APK_MIRROR=" + scheme + "://apk.corp/alpine", "APT_MIRROR=" + scheme + "://apt.corp/debian",
			"APT_SECURITY_MIRROR=" + scheme + "://sec.corp/debian-security", "PLAYWRIGHT_DOWNLOAD_HOST=" + scheme + "://pw.corp/pw", "JFROG_USER=ci",
		}
	}
	receivers := map[string][]string{"npm": {"npm.corp:8443"}, "go": {"go.corp"}, "apk": {"apk.corp"}, "apt-get": {"apt.corp", "sec.corp"}, "playwright": {"apt.corp", "sec.corp"}}
	run := func(t *testing.T, tool, token string, env []string, fails bool) string {
		t.Helper()
		stdout, stderr, err := mirrorRun{args: []string{tool, "installer"}, env: env, token: &token, stubs: quiet}.run(t)
		if (err != nil) != fails {
			t.Errorf("%s: error %v, want failure %v\n%s", tool, err, fails, stderr)
		}
		if strings.Contains(stdout+stderr, secret) {
			t.Errorf("%s prints the token: %q %q", tool, stdout, stderr)
		}
		return stderr
	}
	for tool, hosts := range receivers {
		t.Run(tool, func(t *testing.T) {
			stderr := run(t, tool, secret, mirrors("https"), false)
			for _, host := range hosts {
				if strings.Count(stderr, "note: sending the token to "+host+" (set JFROG_LOGIN_HOSTS to restrict it)\n") != 1 {
					t.Errorf("stderr does not name %s once: %q", host, stderr)
				}
			}
			if got := strings.Count(stderr, "sending the token"); got != len(hosts) {
				t.Errorf("%d hosts announced, want %d: %q", got, len(hosts), stderr)
			}
			if stderr := run(t, tool, "", mirrors("https"), false); strings.Contains(stderr, "sending") {
				t.Errorf("announces hosts without a token: %q", stderr)
			}
			run(t, tool, secret, append(mirrors("https"), "JFROG_LOGIN_HOSTS=other.corp"), false)
			run(t, tool, secret, append(mirrors("https"), "JFROG_LOGIN_HOSTS=https://bad"), true)
			run(t, tool, secret, mirrors("http"), true)
			run(t, tool, secret+"\nsecond", mirrors("https"), true)
		})
	}
}

// Go matches the netrc machine with the proxy host exactly as it is written
// in GOPROXY, so this runs the real tool against an authenticating proxy.
func TestMirrorHelperAuthenticatesGo(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Go reads SSL_CERT_FILE on Linux only")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"localhost"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := r.BasicAuth(); user != "ci" || password != "tok" {
			http.Error(w, "no login", http.StatusUnauthorized)
			return
		}
		body, known := map[string]string{
			"/go/example.com/m/@v/list":        "v1.2.3\n",
			"/go/example.com/m/@v/v1.2.3.info": `{"Version":"v1.2.3"}`,
			"/go/example.com/m/@v/v1.2.3.mod":  "module example.com/m\n",
		}[r.URL.Path]
		if !known {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.StartTLS()
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ca, token := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), "tok"
	for _, host := range []string{"localhost", "LocalHost", "localhost."} {
		stdout, stderr, err := mirrorRun{args: []string{"go", "list", "-m", "-versions", "example.com/m"}, token: &token, ca: &ca,
			env: []string{"GOPROXY=https://" + host + ":" + port + "/go/", "GOSUMDB=off", "JFROG_USER=ci", "GOTOOLCHAIN=local", "GOFLAGS=-modcacherw", "GO111MODULE=on", "GOWORK=off", "NO_PROXY=*"}}.run(t)
		if err != nil || !strings.Contains(stdout, "v1.2.3") {
			t.Errorf("host %s: %v, stdout %q, stderr %q", host, err, stdout, stderr)
		}
	}
}

// The optional artifactory_ca secret reaches every tool, in addition to the
// public roots, and nothing changes without it.
func TestMirrorHelperPrivateCA(t *testing.T) { forEachMirrorShell(t, testMirrorHelperPrivateCA) }

func testMirrorHelperPrivateCA(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	ca := testCA(t)
	report := `for v in SSL_CERT_FILE SSL_CA_CERT_FILE CURL_CA_BUNDLE NODE_EXTRA_CA_CERTS; do eval "f=\${$v:-}"; echo "$v=$f"; if [ -n "$f" ]; then ls -l "$f" | cut -c1-10; fi; done; if [ -n "${NODE_EXTRA_CA_CERTS:-}" ]; then cat "${NODE_EXTRA_CA_CERTS}"; fi; if [ -n "${APT_CONFIG:-}" ]; then cat "${APT_CONFIG}"; fi`
	base := func(tool string) mirrorRun {
		return mirrorRun{args: []string{tool, "installer"}, env: []string{"NPM_CONFIG_REGISTRY=https://jfrog.corp/npm/"},
			stubs: map[string]string{"npm": report, "go": report, "apk": report, "apt-get": report, "installer": report}, roots: "PUBLIC ROOTS"}
	}
	for tool := range mirrorToolArgs {
		t.Run(tool, func(t *testing.T) {
			run := base(tool)
			run.ca = &ca
			want := []string{"PUBLIC ROOTS\n" + ca, "-rw-r--r--"}
			for _, name := range []string{"SSL_CERT_FILE", "SSL_CA_CERT_FILE", "CURL_CA_BUNDLE", "NODE_EXTRA_CA_CERTS"} {
				want = append(want, name+"=/tmp/apexload-mirror.")
			}
			if tool == "apt-get" || tool == "playwright" {
				want = append(want, `Acquire::https::CaInfo "/tmp/apexload-mirror.`)
			}
			run.check(t, "", want, nil)

			empty := ""
			for _, absent := range []*string{nil, &empty} {
				run = base(tool)
				run.ca = absent
				run.check(t, "", []string{"SSL_CERT_FILE=\n", "NODE_EXTRA_CA_CERTS=\n"}, []string{"CaInfo", "ROOTS"})
			}
		})
	}
	t.Run("apt_before_ca_certificates", func(t *testing.T) {
		run := base("apt-get")
		run.roots, run.bootstrap = "", "BUILDER ROOTS"
		run.check(t, "", []string{`Acquire::https::CaInfo "/tmp/bootstrap-ca.crt";`}, nil)
		run.ca = &ca
		run.check(t, "", []string{"BUILDER ROOTS\n" + ca, `Acquire::https::CaInfo "/tmp/apexload-mirror.`}, []string{`"/tmp/bootstrap-ca.crt"`})
	})
	for name, bad := range map[string]string{
		"must be a PEM certificate bundle": "\x30\x82 not PEM",
		"must not contain a private key":   ca + "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n",
	} {
		run := base("go")
		run.ca = &bad
		run.check(t, name, nil, nil)
	}
}

var mirrorSettings = []string{
	"BASE_REGISTRY=artifactory.corp.internal/docker-virtual",
	"GOPROXY=https://artifactory.corp.internal/artifactory/api/go/go-virtual,https://backup.corp.internal/go|direct",
	"GOSUMDB=off",
	"NPM_CONFIG_REGISTRY=https://artifactory.corp.internal/artifactory/api/npm/npm-virtual/",
	"APK_MIRROR=https://artifactory.corp.internal/artifactory/alpine-virtual",
	"APT_MIRROR=https://artifactory.corp.internal/artifactory/debian-virtual",
	"APT_SECURITY_MIRROR=https://artifactory.corp.internal/artifactory/debian-security-virtual",
	"PLAYWRIGHT_DOWNLOAD_HOST=https://artifactory.corp.internal/artifactory/playwright-remote",
	"JFROG_USER=ci'builder",
	"JFROG_LOGIN_HOSTS=artifactory.corp.internal,backup.corp.internal",
}

const (
	mirrorTokenFile = "/tmp/my  secrets/jfrog token" // two spaces: make must not collapse them
	mirrorCAFile    = "/tmp/my secrets/corp ca.pem"
)

func mirrorEnvironment(prefix string) []string {
	env := []string{prefix + "JFROG_TOKEN_FILE=" + mirrorTokenFile, prefix + "ARTIFACTORY_CA_FILE=" + mirrorCAFile}
	for _, setting := range mirrorSettings {
		env = append(env, prefix+setting)
	}
	return env
}

// cleanEnvironment drops settings the developer's own shell may export.
func cleanEnvironment() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "APEXLOAD_BUILD_") || strings.HasPrefix(kv, "ACR_") || strings.HasPrefix(kv, "MAKE")
	})
}

func assertMirrorArguments(t *testing.T, argv []string) {
	t.Helper()
	got := map[string]bool{}
	for i := 0; i < len(argv)-1; i++ {
		got[argv[i]+" "+argv[i+1]] = true
	}
	want := []string{"--secret id=jfrog_token,src=" + mirrorTokenFile, "--secret id=artifactory_ca,src=" + mirrorCAFile}
	for _, setting := range mirrorSettings {
		want = append(want, "--build-arg "+setting)
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing %q in %q", w, argv)
		}
	}
}

// runMake runs make with recording stand-ins for docker and az and returns
// each command they were called with.
func runMake(t *testing.T, env []string, args ...string) (calls [][]string, output string, err error) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	for _, name := range []string{"docker", "az"} {
		body := "#!/bin/sh\nif [ \"$1 $2\" = 'buildx version' ]; then exit \"${NO_BUILDX:-0}\"; fi\n{ printf '%s\\0' " + name + " \"$@\"; echo; } >>'" + log + "'\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("make", append([]string{"-C", ".."}, args...)...)
	command.Env = append(append(cleanEnvironment(), "PATH="+dir+":"+os.Getenv("PATH")), env...)
	raw, err := command.CombinedOutput()
	data, readErr := os.ReadFile(log)
	if readErr != nil && !os.IsNotExist(readErr) {
		t.Fatal(readErr)
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line != "" {
			calls = append(calls, strings.Split(strings.TrimSuffix(line, "\x00"), "\x00"))
		}
	}
	return calls, string(raw), err
}

func TestMakefileDockerMirrorArgs(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not available")
	}
	for _, target := range []string{"docker-generator", "docker-controller", "docker-browser-generator", "docker-java-vuser-runner"} {
		t.Run(target, func(t *testing.T) {
			for name, run := range map[string]func() ([][]string, string, error){
				"command line": func() ([][]string, string, error) {
					return runMake(t, nil, append([]string{target}, mirrorEnvironment("APEXLOAD_BUILD_")...)...)
				},
				"environment": func() ([][]string, string, error) { return runMake(t, mirrorEnvironment("APEXLOAD_BUILD_"), target) },
			} {
				calls, out, err := run()
				if err != nil || len(calls) != 1 {
					t.Fatalf("%s: %v, calls %q\n%s", name, err, calls, out)
				}
				assertMirrorArguments(t, calls[0])
			}
			// Generic names a developer's shell exports for other tools.
			calls, out, err := runMake(t, mirrorEnvironment(""), target)
			if err != nil || len(calls) != 1 {
				t.Fatalf("%v, calls %q\n%s", err, calls, out)
			}
			if joined := strings.Join(calls[0], " "); strings.Contains(joined, "corp") || strings.Contains(joined, "GOSUMDB") || strings.Contains(joined, "--secret") {
				t.Errorf("ambient variables reached the build: %q", calls[0])
			}
			if tag := calls[0][slices.Index(calls[0], "-t")+1]; strings.Contains(tag, "+") {
				t.Errorf("image tag %q is not a valid reference", tag)
			}
		})
	}
	if _, out, err := runMake(t, nil, "docker-controller", "GOPROXY=https://jfrog.corp/go"); err == nil || !strings.Contains(out, "use APEXLOAD_BUILD_GOPROXY=") {
		t.Errorf("an old-style setting on the command line must be refused: %v\n%s", err, out)
	}
	if _, out, err := runMake(t, nil, "-n", "clean", "GOPROXY=off"); err != nil {
		t.Errorf("other targets still take GOPROXY: %v\n%s", err, out)
	}
	// Compose reads an override file by itself only when no file is named.
	makefile, err := filepath.Abs("../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"compose.override.yaml":       "-f compose.mirror.yaml -f compose.override.yaml up",
		"docker-compose.override.yml": "-f compose.mirror.yaml -f docker-compose.override.yml up",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		calls, out, err := runMake(t, nil, "-C", dir, "-f", makefile, "docker-local-up", "APEXLOAD_BUILD_GOSUMDB=off")
		if err != nil || len(calls) != 1 || !strings.Contains(strings.Join(calls[0], " "), want) {
			t.Errorf("with %s: ran %q (%v), want %q\n%s", file, calls, err, want, out)
		}
	}
	for args, want := range map[string]string{"": "docker compose up --build -d", "APEXLOAD_BUILD_GOSUMDB=off": "docker compose -f compose.yaml -f compose.mirror.yaml up --build -d"} {
		calls, out, err := runMake(t, nil, strings.Fields("docker-local-up "+args)...)
		if err != nil || len(calls) != 1 || strings.Join(calls[0], " ") != want {
			t.Errorf("docker-local-up %s ran %q (%v), want %q\n%s", args, calls, err, want, out)
		}
	}
}

func TestMakefilePushesToACRWithBuildKit(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not available")
	}
	calls, out, err := runMake(t, mirrorEnvironment("APEXLOAD_BUILD_"), "docker-push-acr", "ACR_NAME=MyRegistry", "VERSION=1.2.3-dev+abc")
	if err != nil || len(calls) != 5 {
		t.Fatalf("%v, calls %q\n%s", err, calls, out)
	}
	if got := strings.Join(calls[0], " "); got != "az acr login --name MyRegistry" {
		t.Errorf("first command = %q, want the registry login", got)
	}
	for i, image := range []struct{ component, dockerfile string }{{"controller", "Dockerfile.controller"}, {"generator", "Dockerfile"}} {
		build, push := calls[1+i], strings.Join(calls[3+i], " ")
		reference := "myregistry.azurecr.io/apexload-" + image.component + ":1.2.3-dev-abc"
		joined := strings.Join(build, " ") + " "
		for _, want := range []string{"docker buildx build ", "--platform linux/amd64 ", "--load ", "BINARY=" + image.component + " ", "VERSION=1.2.3-dev+abc ", "-t " + reference + " ", "-f " + image.dockerfile + " "} {
			if !strings.Contains(joined, want) {
				t.Errorf("build of %s missing %q: %q", image.component, want, build)
			}
		}
		assertMirrorArguments(t, build)
		if push != "docker push "+reference {
			t.Errorf("push = %q, want %s", push, reference)
		}
	}
	calls, out, err = runMake(t, nil, "docker-push-acr", "ACR_NAME=MyRegistry", "ACR_LOGIN_SERVER=myregistry.azurecr.us", "VERSION=1")
	if err != nil || len(calls) != 5 || strings.Join(calls[4], " ") != "docker push myregistry.azurecr.us/apexload-generator:1" {
		t.Errorf("ACR_LOGIN_SERVER is not used: %v, calls %q\n%s", err, calls, out)
	}
	for want, run := range map[string]func() ([][]string, string, error){
		"ACR_NAME is required": func() ([][]string, string, error) { return runMake(t, nil, "docker-push-acr") },
		"docker buildx is required": func() ([][]string, string, error) {
			return runMake(t, []string{"NO_BUILDX=1"}, "docker-push-acr", "ACR_NAME=myregistry")
		},
	} {
		if calls, out, err := run(); err == nil || len(calls) != 0 || !strings.Contains(out, want) {
			t.Errorf("want early failure %q, got %v, calls %q\n%s", want, err, calls, out)
		}
	}
}

// The other image build entry points take the same settings.
func TestOtherBuildEntryPointsTakeMirrorSettings(t *testing.T) {
	if _, err := exec.LookPath("python3"); err == nil {
		run := func(env []string) string {
			command := exec.Command("python3", "docker/mirror_args.py")
			command.Env = append(cleanEnvironment(), env...)
			out, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			return string(out)
		}
		assertMirrorArguments(t, strings.Split(run(mirrorEnvironment("APEXLOAD_BUILD_")), "\n"))
		if out := run(mirrorEnvironment("")); out != "" {
			t.Errorf("no setting must mean no arguments, got %q", out)
		}
	}
	for rel, wants := range map[string][]string{
		"scripts/ha-lab/lab.py": {`subprocess.run(["docker", "build", *mirror_args.mirror_args(),
                        "--build-arg"`, `subprocess.run(["docker", "build", *mirror_args.mirror_args(),
                    "--build-context", f"mirror={halab.REPO / 'scripts' / 'docker'}",
                    "-t", halab.TOOLS_IMAGE`},
		"scripts/multiproject/stack.py": {"'BINARY=controller', *mirrors]", "'BINARY=generator', *mirrors]", "*mirror_args.base_image_args("},
	} {
		content := readRepoFile(t, rel)
		for _, want := range wants {
			if !strings.Contains(content, want) {
				t.Errorf("%s missing %q", rel, want)
			}
		}
	}

	type build struct {
		Dockerfile string
		Args       map[string]string
		Secrets    []string
	}
	type compose struct {
		Services map[string]struct{ Build *build }
		Secrets  map[string]struct{ File string }
	}
	var stack, overlay compose
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "compose.yaml")), &stack); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "compose.mirror.yaml")), &overlay); err != nil {
		t.Fatal(err)
	}
	for secret, variable := range map[string]string{"jfrog_token": "JFROG_TOKEN_FILE", "artifactory_ca": "ARTIFACTORY_CA_FILE"} {
		if got, want := overlay.Secrets[secret].File, "${APEXLOAD_BUILD_"+variable+":-./scripts/docker/empty-secret}"; got != want {
			t.Errorf("compose.mirror.yaml secret %s file = %q, want %q", secret, got, want)
		}
	}
	// The default secret: the helper treats an empty file as no secret, and
	// unlike /dev/null it exists on Windows.
	if content := readRepoFile(t, "scripts/docker/empty-secret"); content != "" {
		t.Error("scripts/docker/empty-secret must stay empty")
	}
	argDefault := regexp.MustCompile(`(?m)^ARG (\w+)=(.*)$`)
	for name, service := range stack.Services {
		if service.Build == nil {
			continue
		}
		mirrored := overlay.Services[name].Build
		if mirrored == nil {
			t.Errorf("compose.mirror.yaml does not cover %s", name)
			continue
		}
		if !slices.Equal(mirrored.Secrets, []string{"jfrog_token", "artifactory_ca"}) {
			t.Errorf("%s secrets = %v", name, mirrored.Secrets)
		}
		// Each default is the Dockerfile's own.
		for _, m := range argDefault.FindAllStringSubmatch(readRepoFile(t, service.Build.Dockerfile), -1) {
			arg, value := m[1], strings.Trim(m[2], `"`)
			if !isMirrorArg(arg) {
				continue
			}
			if want := "${APEXLOAD_BUILD_" + arg + ":-" + value + "}"; mirrored.Args[arg] != want {
				t.Errorf("%s %s = %q, want %q", name, arg, mirrored.Args[arg], want)
			}
		}
	}
}
