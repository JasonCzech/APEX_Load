package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
)

// withRunEvidenceRedaction stamps config.log.redact_run_evidence onto a raw
// script fixture; every fixture here has a config object with other keys.
func withRunEvidenceRedaction(t *testing.T, raw string, redact bool) string {
	t.Helper()
	const marker = `"config": {`
	if strings.Count(raw, marker) != 1 {
		t.Fatalf("fixture must contain exactly one %s: %s", marker, raw)
	}
	return strings.Replace(raw, marker, fmt.Sprintf(`%s"log": {"redact_run_evidence": %t}, `, marker, redact), 1)
}

// assertCLILiteral states the contract once: a script-sourced literal is
// scrubbed from CLI output exactly when the script turns redaction on.
func assertCLILiteral(t *testing.T, label, output, secret string, redact bool) {
	t.Helper()
	if leaked := strings.Contains(output, secret); leaked == redact {
		t.Fatalf("%s: redact_run_evidence=%t but literal %q leaked=%t: %s", label, redact, secret, leaked, output)
	}
}

// assertCLINeverLeaks covers outputs that either never carry the value or pass
// it through the label scrubber every text redaction applies in both modes
// (URL userinfo, quoted validation values, token= pairs). The generic
// high-entropy and JWT guessing follows config.log.redact_run_evidence
// (docs/RUNTIME_SETTINGS_PARITY.md#apexctl-console-text-follows-the-run-evidence-setting).
func assertCLINeverLeaks(t *testing.T, label, output, secret string) {
	t.Helper()
	if strings.Contains(output, secret) {
		t.Fatalf("%s: leaked %q: %s", label, secret, output)
	}
}

// Every CLI disclosure behavior runs with config.log.redact_run_evidence on
// and off; each is its own subtest so an early failure hides no other check.
func TestScriptCommandsAllowLiteralCredentialsAndScrubCLIDisclosure(t *testing.T) {
	behaviors := []struct {
		name string
		run  func(t *testing.T, redact bool)
	}{
		{"literal_credential_script_validates_explains_and_loads", assertLiteralCredentialScriptValidatesExplainsAndLoads},
		{"invalid_script_errors_never_leak_literals", assertInvalidScriptErrorsNeverLeakLiterals},
		{"missing_body_file_error_is_scrubbed", assertMissingBodyFileErrorIsScrubbed},
		{"oversized_script_is_rejected_before_allocation", assertOversizedScriptIsRejected},
		{"local_ci_runs_literal_credential_scripts", assertLocalCIRunsLiteralCredentialScripts},
		{"env_values_follow_run_evidence_setting", assertEnvValuesFollowRunEvidenceSetting},
		{"env_values_in_local_run_follow_run_evidence_setting", assertLocalRunEnvValueFollowsRunEvidenceSetting},
		{"script_metadata_follows_run_evidence_setting", assertScriptMetadataFollowsRunEvidenceSetting},
		{"junit_names_follow_run_evidence_setting", assertJUnitNamesFollowRunEvidenceSetting},
	}
	for _, mode := range []struct {
		name   string
		redact bool
	}{{name: "redaction_on", redact: true}, {name: "redaction_off", redact: false}} {
		t.Run(mode.name, func(t *testing.T) {
			for _, behavior := range behaviors {
				t.Run(behavior.name, func(t *testing.T) {
					behavior.run(t, mode.redact)
				})
			}
		})
	}
}

// Literal values the CLI disclosure fixtures carry.
const (
	urlPwd       = "synth-cli-urlpwd-9901"
	javaVMPwd    = "synth-cli-javavm-9902"
	bearerTok    = "synth-cli-bearer-9903"
	soapPwd      = "synth-cli-soappwd-9904"
	cliEnvSecret = "short-pin-99"
	genURLSecret = "synth-gen-url-tok-77"
	namePin      = "synth-name-pin-78"
)

func assertLiteralCredentialScriptValidatesExplainsAndLoads(t *testing.T, redact bool) {
	rawScript := `{
  "name": "cli-literal-credentials",
  "protocol": "http",
  "config": {
    "base_url": "https://operator:` + urlPwd + `@api.example.test",
    "java_vuser": {
      "additional_vm_parameters": ["-Dapp.password=` + javaVMPwd + `"]
    }
  },
  "metadata": {
    "import": {
      "source": "postman",
      "review_findings": [
        {
          "code": "import_credential_preserved",
          "severity": "warning",
          "message": "Preserved literal credentials in imported script"
        }
      ]
    }
  },
  "actions": [
    {
      "name": "login",
      "type": "request",
      "method": "POST",
      "target": "/soap",
      "headers": {
        "Authorization": "Bearer ` + bearerTok + `"
      },
      "body": "<ns:Login xmlns:ns=\"urn:test\"><ns:userPassword>` + soapPwd + `</ns:userPassword></ns:Login>"
    }
  ]
}`
	path := writeTempScript(t, withRunEvidenceRedaction(t, rawScript, redact))

	valRes := validateScriptFile(path)
	if !valRes.Valid {
		t.Fatalf("validateScriptFile marked literal-credential script invalid: %+v", valRes)
	}
	valJSON, _ := json.Marshal(valRes)
	// A valid result carries no script content, so nothing surfaces in either mode.
	for _, secret := range []string{urlPwd, javaVMPwd, bearerTok, soapPwd} {
		if strings.Contains(string(valJSON), secret) {
			t.Fatalf("validateScriptFile output leaked %q: %s", secret, valJSON)
		}
	}

	expRes, err := explainScriptFile(path)
	if err != nil {
		t.Fatalf("explainScriptFile failed on script with literal credentials: %v", err)
	}
	expJSON, _ := json.Marshal(expRes)
	for _, secret := range []string{urlPwd, javaVMPwd, bearerTok, soapPwd} {
		assertCLINeverLeaks(t, "explainScriptFile", string(expJSON), secret)
	}

	loaded, cliRedaction, err := loadScriptForCLIExecution(path, runArgs{})
	if err != nil {
		t.Fatalf("loadScriptForCLIExecution blocked script with literal credentials / Java -D VM property: %v", err)
	}
	if loaded == nil {
		t.Fatalf("expected loaded script")
	}
	if redact && cliRedaction == nil {
		t.Fatalf("expected a CLI redaction config with redact_run_evidence on")
	}
	for _, secret := range []string{urlPwd, javaVMPwd, bearerTok, soapPwd} {
		assertCLILiteral(t, "scrubCLIText", scrubCLIText("failure detail: "+secret, cliRedaction), secret, redact)
	}
}

// writeInvalidLiteralCredentialScript writes a script that unmarshals but
// fails DSL validation, with a literal credential in its action type and in a
// header.
func writeInvalidLiteralCredentialScript(t *testing.T, redact bool) string {
	t.Helper()
	invalidScript := `{
  "name": "cli-invalid-with-secret",
  "protocol": "http",
  "config": {
    "base_url": "https://api.example.test"
  },
  "actions": [
    {
      "name": "bad-action",
      "type": "unsupported_action_" + "` + bearerTok + `",
      "headers": {
        "X-AccPassword": "` + bearerTok + `"
      }
    }
  ]
}`
	invalidScript = strings.ReplaceAll(invalidScript, `"unsupported_action_" + "`+bearerTok+`"`, `"unsupported_action_`+bearerTok+`"`)
	return writeTempScript(t, withRunEvidenceRedaction(t, invalidScript, redact))
}

// A script that unmarshals cleanly with literal credentials but fails DSL
// validation still gets exact-value CLI redaction, so validation errors cannot
// leak script values.
func assertInvalidScriptErrorsNeverLeakLiterals(t *testing.T, redact bool) {
	invalidPath := writeInvalidLiteralCredentialScript(t, redact)
	invalidVal := validateScriptFile(invalidPath)
	if invalidVal.Valid {
		t.Fatalf("expected invalid script to fail validation")
	}
	invalidJSON, _ := json.Marshal(invalidVal)
	assertCLINeverLeaks(t, "validateScriptFile validation error", string(invalidJSON), bearerTok)
	_, expErr := explainScriptFile(invalidPath)
	if expErr == nil {
		t.Fatalf("explainScriptFile accepted an invalid script")
	}
	assertCLINeverLeaks(t, "explainScriptFile validation error", expErr.Error(), bearerTok)
}

// A missing body_file (a ResolveBodyRefs failure, not a ValidationError)
// still returns the CLI redaction config. The error names the file, which
// carries the script's URL password bare: a script literal, so it is hidden
// exactly when config.log.redact_run_evidence is on.
func assertMissingBodyFileErrorIsScrubbed(t *testing.T, redact bool) {
	missingBodyPath := writeTempScript(t, withRunEvidenceRedaction(t, `{
  "name": "cli-missing-body-file",
  "protocol": "http",
  "config": {"base_url": "https://operator:`+urlPwd+`@api.example.test"},
  "actions": [{"name": "post", "type": "request", "method": "POST", "target": "/", "body_file": "missing-`+urlPwd+`.json"}]
}`, redact))
	_, missingRC, bodyErr := parseScriptFileForCLI(missingBodyPath)
	if bodyErr == nil || (redact && missingRC == nil) {
		t.Fatalf("expected an error (and a redaction config when on) on missing body_file, got rc=%v err=%v", missingRC, bodyErr)
	}
	assertCLILiteral(t, "missing body_file error", scrubCLIText(bodyErr.Error(), missingRC), urlPwd, redact)
}

// A script over maxCLIScriptBytes is rejected before unbounded allocation.
func assertOversizedScriptIsRejected(t *testing.T, _ bool) {
	oversizedPath := writeTempScript(t, `{"name":"big","pad":"`+strings.Repeat("a", maxCLIScriptBytes+64)+`"}`)
	if _, _, bigErr := parseScriptFileForCLI(oversizedPath); bigErr == nil || !strings.Contains(bigErr.Error(), "exceeds") {
		t.Fatalf("expected byte-limit rejection on >32MiB script, got %v", bigErr)
	}
}

// executeLocalCI runs preserved-import scripts with literal credentials and
// Java -D VM properties and scrubs literals from preparation and execution
// errors, while keeping the --variables-file secret-key rejection.
func assertLocalCIRunsLiteralCredentialScripts(t *testing.T, redact bool) {
	t.Setenv("GITHUB_ACTIONS", "false")
	ciTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ciTarget.Close()
	parsedTarget, err := url.Parse(ciTarget.URL)
	if err != nil {
		t.Fatalf("parse ciTarget URL: %v", err)
	}
	ciValidPath := writeTempScript(t, withRunEvidenceRedaction(t, `{
  "name": "ci-local-preserved-import",
  "protocol": "http",
  "config": {
    "base_url": "http://operator:`+urlPwd+`@`+parsedTarget.Host+`",
    "java_vuser": {
      "additional_vm_parameters": ["-Dapp.password=`+javaVMPwd+`"]
    },
    "run_logic": {"iterations": 1}
  },
  "actions": [
    {"name": "ping", "type": "request", "method": "GET", "target": "/"}
  ]
}`, redact))
	ciRes, ciErr := executeCI(context.Background(), ciArgs{
		executionMode: "local",
		scriptPath:    ciValidPath,
		vusers:        1,
		duration:      20 * time.Millisecond,
	})
	if ciErr != nil || ciRes.Outcome != ciOutcomePassed {
		t.Fatalf("executeLocalCI rejected valid preserved-import script: res=%+v err=%v", ciRes, ciErr)
	}

	ciErrRes, ciInvalidErr := executeCI(context.Background(), ciArgs{
		executionMode: "local",
		scriptPath:    writeInvalidLiteralCredentialScript(t, redact),
		vusers:        1,
		duration:      20 * time.Millisecond,
	})
	if ciInvalidErr == nil || ciErrRes.Outcome != ciOutcomeConfigurationError {
		t.Fatalf("executeLocalCI accepted an invalid script: res=%+v err=%v", ciErrRes, ciInvalidErr)
	}
	assertCLINeverLeaks(t, "executeLocalCI invalid script", ciInvalidErr.Error(), bearerTok)

	writeTempFile := writeTempScript(t, `{"API_SECRET":"not-allowed-in-variables-file"}`)
	_, secretVarsErr := executeCI(context.Background(), ciArgs{
		executionMode: "local",
		scriptPath:    ciValidPath,
		variablesFile: writeTempFile,
		vusers:        1,
		duration:      20 * time.Millisecond,
	})
	if secretVarsErr == nil {
		t.Fatalf("expected --variables-file secret-key guard to remain enforced")
	}
}

// --env values with sensitive names are registered on the CLI redaction
// config even when substituted into neutral-named DSL fields, but only when
// redact_run_evidence is on. They are literal operator values, not
// secret-store material, so they follow the setting like script literals and
// never count as runtime secret material (which would drop browser
// screenshots and change payload retention).
func assertEnvValuesFollowRunEvidenceSetting(t *testing.T, redact bool) {
	neutralEnvPath := writeTempScript(t, withRunEvidenceRedaction(t, `{
  "name": "cli-env-neutral-target",
  "protocol": "http",
  "config": {"base_url": "https://api.example.test"},
  "actions": [
    {"name": "fetch-{{env.api_password}}", "type": "request", "method": "GET", "target": "/v1/{{env.api_password}}/orders"}
  ]
}`, redact))
	_, envRC, envLoadErr := loadScriptForCLIExecution(neutralEnvPath, runArgs{
		env: map[string]string{"api_password": cliEnvSecret, "region": "us-east-1"},
	})
	if envLoadErr != nil || (redact && envRC == nil) {
		t.Fatalf("loadScriptForCLIExecution with -env failed: rc=%v err=%v", envRC, envLoadErr)
	}
	if envRC != nil && envRC.HasRuntimeSecretMaterial() {
		t.Fatalf("CLI -env value registered as platform-managed secret material (redact_run_evidence=%t)", redact)
	}
	scrubbedEnvMsg := scrubCLIText("action fetch-"+cliEnvSecret+" in us-east-1 failed", envRC)
	if !strings.Contains(scrubbedEnvMsg, "us-east-1") {
		t.Fatalf("CLI -env redaction scrubbed a neutral value: %q", scrubbedEnvMsg)
	}
	assertCLILiteral(t, "CLI -env value", scrubbedEnvMsg, cliEnvSecret, redact)
	// A JWT-shaped -env value under a neutral key is equally a literal: it
	// must not mark the run as carrying platform-managed secret material.
	_, jwtRC, jwtErr := loadScriptForCLIExecution(neutralEnvPath, runArgs{
		env: map[string]string{"region": "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJjbGktZW52In0.c3ludGgtY2xpLWVudi1zaWc"},
	})
	if jwtErr != nil {
		t.Fatalf("loadScriptForCLIExecution with JWT -env failed: %v", jwtErr)
	}
	if jwtRC != nil && jwtRC.HasRuntimeSecretMaterial() {
		t.Fatalf("JWT-shaped CLI -env value registered as platform-managed secret material (redact_run_evidence=%t)", redact)
	}
}

// assertLocalRunEnvValueFollowsRunEvidenceSetting runs a script whose action
// name carries an --env value through the CLI's local run engine
// (newCLIRunEngine) and checks the run result: the value is there with
// redaction off and scrubbed with it on, so dropping the redaction config from
// the engine fails the redaction_on case.
func assertLocalRunEnvValueFollowsRunEvidenceSetting(t *testing.T, redact bool) {
	envEchoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprintf(w, "failed path=%s", r.URL.Path)
	}))
	defer envEchoSrv.Close()
	neutralExecPath := writeTempScript(t, withRunEvidenceRedaction(t, `{
  "name": "cli-env-engine-run",
  "protocol": "http",
  "config": {"base_url": "`+envEchoSrv.URL+`", "run_logic": {"iterations": 1}},
  "actions": [
    {"name": "fetch-{{env.api_password}}", "type": "request", "method": "GET", "target": "/v1/{{env.api_password}}/orders"}
  ]
}`, redact))
	execScript, execRC, execLoadErr := loadScriptForCLIExecution(neutralExecPath, runArgs{
		env: map[string]string{"api_password": cliEnvSecret},
	})
	if execLoadErr != nil {
		t.Fatalf("loadScriptForCLIExecution(neutralExecPath): %v", execLoadErr)
	}
	eng, engErr := newCLIRunEngine(execScript, 1, 50*time.Millisecond, 0, execRC)
	if engErr != nil {
		t.Fatalf("newCLIRunEngine: %v", engErr)
	}
	runRes, _ := eng.Run(context.Background())
	if runRes == nil || runRes.TotalTransactions+runRes.TotalErrors == 0 {
		t.Fatalf("the run recorded no request: %+v", runRes)
	}
	snapJSON, _ := json.Marshal(runRes)
	assertCLILiteral(t, "local run result", string(snapJSON), cliEnvSecret, redact)
}

// writeCredentialMetadataScript writes a valid script whose name, generator
// and source URL carry literal credentials.
func writeCredentialMetadataScript(t *testing.T, redact bool) string {
	t.Helper()
	return writeTempScript(t, withRunEvidenceRedaction(t, `{
  "name": "import-`+namePin+`",
  "protocol": "http",
  "generated_by": "importer token=`+namePin+`",
  "generated_from": "https://svc:`+genURLSecret+`@specs.example.test/openapi.json?api_key=`+genURLSecret+`",
  "config": {"base_url": "https://api.example.test"},
  "actions": [
    {"name": "ping", "type": "request", "method": "GET", "target": "/", "headers": {"X-Api-Key": "`+namePin+`"}}
  ]
}`, redact))
}

// validateScriptFile and explainScriptFile scrub credential-bearing Name,
// GeneratedBy, GeneratedFrom URLs and Summary.
func assertScriptMetadataFollowsRunEvidenceSetting(t *testing.T, redact bool) {
	metaScriptPath := writeCredentialMetadataScript(t, redact)
	metaVal := validateScriptFile(metaScriptPath)
	metaValJSON, _ := json.Marshal(metaVal)
	if !metaVal.Valid {
		t.Fatalf("validateScriptFile rejected the metadata fixture: %s", metaValJSON)
	}
	assertCLILiteral(t, "validateScriptFile script.Name", string(metaValJSON), namePin, redact)
	metaExplain, metaExpErr := explainScriptFile(metaScriptPath)
	if metaExpErr != nil {
		t.Fatalf("explainScriptFile(metaScriptPath): %v", metaExpErr)
	}
	metaExpJSON, _ := json.Marshal(metaExplain)
	// generated_from carries the value in URL userinfo and an api_key query
	// pair, which the label scrubber hides in both modes; the bare name pin
	// follows the setting.
	assertCLINeverLeaks(t, "explainScriptFile generated_from", string(metaExpJSON), genURLSecret)
	assertCLILiteral(t, "explainScriptFile script.Name", string(metaExpJSON), namePin, redact)
}

// writeRedactedRunJUnit scrubs script.Name and the fallback args.script
// filename in JUnit suite attributes.
func assertJUnitNamesFollowRunEvidenceSetting(t *testing.T, redact bool) {
	metaScriptPath := writeCredentialMetadataScript(t, redact)
	metaScript, metaRC, metaLoadErr := loadScriptForCLIExecution(metaScriptPath, runArgs{})
	if metaLoadErr != nil {
		t.Fatalf("loadScriptForCLIExecution(metaScriptPath): %v", metaLoadErr)
	}
	junitOut := filepath.Join(t.TempDir(), "report.xml")
	if err := writeRedactedRunJUnit(runArgs{script: metaScriptPath, junit: junitOut}, metaScript, metaRC, &engine.RunResult{}, nil, nil, nil); err != nil {
		t.Fatalf("writeRedactedRunJUnit(named): %v", err)
	}
	junitBytes, err := os.ReadFile(junitOut)
	if err != nil {
		t.Fatalf("ReadFile(junitOut): %v", err)
	}
	assertCLILiteral(t, "JUnit script.Name", string(junitBytes), namePin, redact)
	blankNameScript := *metaScript
	blankNameScript.Name = ""
	fallbackScriptPath := filepath.Join(t.TempDir(), "scenario-"+namePin+".json")
	if err := writeRedactedRunJUnit(runArgs{script: fallbackScriptPath, junit: junitOut}, &blankNameScript, metaRC, &engine.RunResult{}, nil, nil, nil); err != nil {
		t.Fatalf("writeRedactedRunJUnit(fallback filename): %v", err)
	}
	fallbackBytes, err := os.ReadFile(junitOut)
	if err != nil {
		t.Fatalf("ReadFile(fallback junitOut): %v", err)
	}
	assertCLILiteral(t, "JUnit fallback filename", string(fallbackBytes), namePin, redact)
}

// Console and JUnit text apexctl prints follows config.log.redact_run_evidence
// like run evidence (docs/RUNTIME_SETTINGS_PARITY.md#apexctl-console-text-follows-the-run-evidence-setting):
// an --env credential printed bare, even one that looks like a token (high
// entropy or a JWT), is hidden exactly when the setting is on. A credential
// key=value pair or a URL query credential is hidden in both modes, as in run
// evidence text. Text apexctl prints with no parsed script to read the setting
// from keeps the full shape pass.
func TestCLIConsoleTextFollowsRunEvidenceSetting(t *testing.T) {
	const envToken = "synth-cli-envtoken-7781"
	const highEntropyToken = "Qx7vR2mK9pL4wZ8nT3bY6cH1sD5fJ0gA"
	const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJzeW50aC1jbGkifQ.c3ludGgtY2xpLXNpZ25hdHVyZQ"
	raw := `{"name": "cli-console-shapes", "protocol": "http", "config": {"base_url": "https://api.example.test"}, "actions": [{"name": "home", "type": "request", "method": "GET", "target": "/"}]}`
	for _, redact := range []bool{true, false} {
		t.Run(fmt.Sprintf("redact_run_evidence=%t", redact), func(t *testing.T) {
			path := writeTempScript(t, withRunEvidenceRedaction(t, raw, redact))
			_, rc, err := loadScriptForCLIExecution(path, runArgs{env: map[string]string{"API_TOKEN": envToken, "SIGNING_KEY": highEntropyToken}})
			if err != nil {
				t.Fatalf("loadScriptForCLIExecution: %v", err)
			}
			assertCLILiteral(t, "bare --env value", scrubCLIText("request failed for "+envToken, rc), envToken, redact)
			assertCLILiteral(t, "bare high-entropy --env value", scrubCLIText("request failed for "+highEntropyToken, rc), highEntropyToken, redact)
			assertCLILiteral(t, "bare JWT", scrubCLIText("token "+jwt+" rejected", rc), jwt, redact)
			for label, line := range map[string]string{
				"api_key query pair": "GET https://api.example.test/x?api_key=" + envToken + " failed",
				"password pair":      "login refused: password=" + envToken,
			} {
				assertCLINeverLeaks(t, label, scrubCLIText(line, rc), envToken)
			}
		})
	}
	t.Run("no parsed script", func(t *testing.T) {
		assertCLINeverLeaks(t, "bare high-entropy value", scrubCLIText("request failed for "+highEntropyToken, nil), highEntropyToken)
		assertCLINeverLeaks(t, "bare JWT", scrubCLIText("token "+jwt+" rejected", nil), jwt)
		assertCLINeverLeaks(t, "unparseable script bytes", scrubCLIText("request failed for "+highEntropyToken, cliScriptBytesExecutionRedactionConfig([]byte("not json"), nil)), highEntropyToken)
	})
}

// apexctl's console and JUnit text follows the run's effective
// config.log.redact_run_evidence, which a --runtime-overrides row sets over
// the script's: the override turning it on scrubs an --env credential, and
// the override turning it off leaves the text as the run shows it.
func TestConsoleTextFollowsARuntimeOverrideOfRunEvidenceRedaction(t *testing.T) {
	const envToken = "synth-cli-envtoken-7781"
	cases := []struct {
		name      string
		scriptLog string
		overrides string
		wantScrub bool
	}{
		{"script unset, listed leaf on", ``, `{"override_fields":["log.redact_run_evidence"],"log":{"redact_run_evidence":true}}`, true},
		{"script on, listed leaf off", `"log": {"redact_run_evidence": true}, `, `{"override_fields":["log.redact_run_evidence"],"log":{"redact_run_evidence":false}}`, false},
		{"script on, listed leaf with no value", `"log": {"redact_run_evidence": true}, `, `{"override_fields":["log.redact_run_evidence"]}`, false},
		{"script on, whole log section without it", `"log": {"redact_run_evidence": true}, `, `{"log":{"level":"debug"}}`, true},
		{"script unset, v1 log section on", ``, `{"log":{"redact_run_evidence":true}}`, true},
		{"script on, unrelated listed field", `"log": {"redact_run_evidence": true}, `, `{"override_fields":["think_time.type"],"think_time":{"type":"none"}}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"name": "cli-console-override", "protocol": "http", "config": {` + tc.scriptLog + `"base_url": "https://api.example.test"}, "actions": [{"name": "home", "type": "request", "method": "GET", "target": "/"}]}`
			path := writeTempScript(t, raw)
			args := parseRunArgs([]string{"--api", "http://127.0.0.1:8080", "--script", path, "--env", "API_TOKEN=" + envToken, "--runtime-overrides", tc.overrides})
			if args.err != nil {
				t.Fatalf("parseRunArgs: %v", args.err)
			}
			script, rc, err := loadScriptForCLIExecution(args.script, args)
			if err != nil {
				t.Fatalf("loadScriptForCLIExecution: %v", err)
			}
			rc, err = withRuntimeOverrideCredentialRedaction(rc, args.runtimeOverrides)
			if err != nil {
				t.Fatalf("withRuntimeOverrideCredentialRedaction: %v", err)
			}
			out := scrubCLIText("request failed for "+envToken, rc)
			if scrubbed := !strings.Contains(out, envToken); scrubbed != tc.wantScrub {
				t.Fatalf("console text %q: scrubbed = %v, want %v", out, scrubbed, tc.wantScrub)
			}
			if wantScript := tc.scriptLog != ""; (script.Config.Log.RedactRunEvidence != nil) != wantScript {
				t.Fatalf("loaded script log.redact_run_evidence = %v, want the uploaded script unchanged", script.Config.Log.RedactRunEvidence)
			}
		})
	}
}
