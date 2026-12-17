package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// oversizedScriptCredentialScript carries one retained credential larger than
// the runtime matcher's raw-value bound, so turning redact_run_evidence on
// cannot fit its script-sourced half.
func oversizedScriptCredentialScript(redact bool) *dsl.Script {
	// Use a recognized JSON credential so the evidence scrubber can mask it
	// before its generic token scans. The runtime matcher still sees the full
	// raw value, one byte beyond its limit, even under the race detector.
	password := strings.Repeat("q", maxRuntimeSecretRedactionRawBytes+1)
	return setRunEvidenceRedaction(credentialPreservingRuntimeScript(dsl.Action{
		Name:       "verify",
		Type:       "POST",
		Method:     "POST",
		Target:     "https://api.example.test/verify",
		HeaderList: dsl.HeaderList{{Name: "Content-Type", Value: "application/json"}},
		Body:       `{"password":"` + password + `"}`,
		Metadata: map[string]any{
			dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
				map[string]any{"field": "body", "pointer": "/password"},
			},
		},
	}), redact)
}

func TestMultiGroupRecordsDroppedScriptSourcedRedactionOnTheRun(t *testing.T) {
	const platformSecret = "run-warning-platform-secret-5527"
	resolver := SecretResolverFunc(func(name string) (string, bool) {
		if name == "PLATFORM_TOKEN" {
			return platformSecret, true
		}
		return "", false
	})
	withPlatformHeader := func(script *dsl.Script) *dsl.Script {
		script.Actions[0].HeaderList = append(script.Actions[0].HeaderList, dsl.HeaderEntry{Name: "X-Platform", Value: "{{secret.PLATFORM_TOKEN}}"})
		return script
	}
	mge, err := NewMultiGroup(MultiGroupConfig{
		Duration: time.Second,
		Groups: []GroupConfig{
			{Name: "oversized", Script: withPlatformHeader(oversizedScriptCredentialScript(true)), VUsers: 1, SecretResolver: resolver},
			{Name: "oversized twin", Script: withPlatformHeader(oversizedScriptCredentialScript(true)), VUsers: 1, SecretResolver: resolver},
			{Name: "disclosing", Script: withPlatformHeader(oversizedScriptCredentialScript(false)), VUsers: 1, SecretResolver: resolver},
		},
	})
	if err != nil {
		t.Fatalf("the setting failed the run: %v", err)
	}
	got := mge.ScriptSourcedRedactionDroppedGroups()
	if strings.Join(got, ",") != "oversized,oversized twin" {
		t.Fatalf("dropped groups = %q, want both redacting groups (including the one reusing the shared matcher)", got)
	}
	warnings := mge.redactionNotices.warnings()
	if len(warnings) != 2 || !strings.Contains(warnings[0], `group "oversized"`) || !strings.Contains(warnings[0], "Secret-store values remain redacted") {
		t.Fatalf("run warnings = %q", warnings)
	}
	for _, group := range mge.groups {
		if evidence := scrubSensitiveTextWithConfig("x "+platformSecret, group.RedactionConfig); strings.Contains(evidence, platformSecret) {
			t.Fatalf("group %q lost platform-managed redaction after the drop: %q", group.Name, evidence)
		}
	}
}

func TestEngineRecordsDroppedScriptSourcedRedactionOnTheRun(t *testing.T) {
	eng, err := New(Config{Script: oversizedScriptCredentialScript(true), VUsers: 1, Duration: time.Second})
	if err != nil {
		t.Fatalf("the setting failed the run: %v", err)
	}
	if !eng.ScriptSourcedRedactionDropped() {
		t.Fatal("the drop was recorded only in the process log")
	}
	if warnings := eng.redactionNotices.warnings(); len(warnings) != 1 || strings.Contains(warnings[0], "for group") {
		t.Fatalf("single-script run warnings = %q", warnings)
	}

	quiet, err := New(Config{Script: oversizedScriptCredentialScript(false), VUsers: 1, Duration: time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if quiet.ScriptSourcedRedactionDropped() {
		t.Fatal("a run with the setting off reported a redaction drop")
	}
}

func TestVUserScriptSourcedRedactionDropReachesTheRunRecord(t *testing.T) {
	oversized := make([]string, maxRuntimeSecretRedactionValues+1)
	for index := range oversized {
		oversized[index] = "vuser-overflow-" + strconv.Itoa(index)
	}
	notices := newScriptSourcedRedactionNotices(false)
	vu := &VUser{
		Script:           setRunEvidenceRedaction(credentialPreservingRuntimeScript(dsl.Action{Name: "noop"}), true),
		Group:            "checkout",
		redactionNotices: notices,
	}
	if err := vu.replaceRuntimeCredentialScopes(map[string][]string{runtimeCredentialTemplateScope: oversized}); err != nil {
		t.Fatalf("oversized script-sourced set failed the VUser: %v", err)
	}
	if got := notices.scopes(); len(got) != 1 || got[0] != "checkout" {
		t.Fatalf("run drop record = %q, want the VUser's group", got)
	}
}

// With redact_run_evidence off the funnel discards the script-sourced scope
// unread, so the per-action value walk must not run; only the metadata-only
// unsupported-locator failure is kept.
func TestResolvedActionCredentialWalkIsSkippedWithRunEvidenceRedactionOff(t *testing.T) {
	newAction := func(bodyBytes int, field string) *protocol.Action {
		var body strings.Builder
		body.WriteString(`{"items":[`)
		for body.Len() < bodyBytes {
			body.WriteString(`{"name":"widget","password":"p-4471","note":"plain text"},`)
		}
		body.WriteString(`{"name":"last"}]}`)
		return &protocol.Action{
			Name:       "submit",
			Type:       "POST",
			Method:     "POST",
			Target:     "https://api.example.test/items",
			HeaderList: protocol.HeaderList{{Name: "Content-Type", Value: "application/json"}},
			Body:       []byte(body.String()),
			Metadata: map[string]any{
				dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
					map[string]any{"field": field, "pointer": "/items/0/password"},
				},
			},
		}
	}
	off := setRunEvidenceRedaction(credentialPreservingRuntimeScript(dsl.Action{Name: "noop"}), false)

	unsupported := &VUser{Script: off}
	err := unsupported.extendRuntimeRedactionForResolvedAction(newAction(64, "cookie_jar"))
	if err == nil || !strings.Contains(err.Error(), "unsupported executable field") {
		t.Fatalf("unsupported locator field with the setting off: err = %v, want the unsupported-field failure", err)
	}
	stale := &VUser{Script: off}
	if err := stale.extendRuntimeRedactionForResolvedAction(newAction(64, "headers")); err != nil {
		t.Fatalf("a stale locator failed the action with the setting off: %v", err)
	}

	allocs := func(bodyBytes int) float64 {
		action := newAction(bodyBytes, "body")
		vu := &VUser{Script: off}
		return testing.AllocsPerRun(20, func() {
			if err := vu.extendRuntimeRedactionForResolvedAction(action); err != nil {
				t.Fatalf("extendRuntimeRedactionForResolvedAction: %v", err)
			}
		})
	}
	small, large := allocs(256), allocs(64<<10)
	if large > small+4 {
		t.Fatalf("setting-off allocations grow with the body: %.0f for 256 B, %.0f for 64 KB", small, large)
	}
}

func TestAuthoredScrubberDoesNotAllocatePerByteWithoutAMatch(t *testing.T) {
	config := withAuthoredEvidenceScrubbing(WithSecretValueRedaction(nil, []string{"absent-secret-value-8812"}), false)
	body := strings.Repeat(`{"name":"widget","note":"plain text"},`, (64<<10)/38)
	var out string
	allocs := testing.AllocsPerRun(20, func() {
		out = scrubAuthoredTextWithConfig(body, config)
	})
	if out != body {
		t.Fatal("the scrubber changed evidence that carries no secret")
	}
	if allocs > 4 {
		t.Fatalf("scrubAuthoredTextWithConfig allocated %.0f times on a 64 KB body without a match", allocs)
	}
	secret := "present-secret-value-9931"
	present := withAuthoredEvidenceScrubbing(WithSecretValueRedaction(nil, []string{secret}), false)
	if got := scrubAuthoredTextWithConfig(body+secret, present); strings.Contains(got, secret) {
		t.Fatalf("a registered secret survived the authored scrubber: %q", got[len(got)-80:])
	}
}

// localOversizedScript points the oversized-credential fixture at a local
// server, so replay and shakeout really execute it.
func localOversizedScript(t *testing.T, redact bool) *dsl.Script {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	script := oversizedScriptCredentialScript(redact)
	script.Actions[0].Target = server.URL + "/verify"
	return script
}

func TestMultiGroupTellsItsCallerEachDroppedGroupOnce(t *testing.T) {
	var mu sync.Mutex
	var told []string
	mge, err := NewMultiGroup(MultiGroupConfig{
		Duration: time.Second,
		Groups: []GroupConfig{
			{Name: "oversized", Script: oversizedScriptCredentialScript(true), VUsers: 1},
			{Name: "oversized twin", Script: oversizedScriptCredentialScript(true), VUsers: 1},
			{Name: "disclosing", Script: oversizedScriptCredentialScript(false), VUsers: 1},
		},
		ScriptSourcedRedactionDropped: func(group string) {
			mu.Lock()
			told = append(told, group)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	if strings.Join(told, ",") != "oversized,oversized twin" {
		t.Fatalf("caller was told %q, want each redacting group once", told)
	}
	// A later drop in a VUser of a group already reported is not repeated; a
	// drop in a new group is told as it happens.
	mge.redactionNotices.record("oversized")
	mge.redactionNotices.record("late")
	if strings.Join(told, ",") != "oversized,oversized twin,late" {
		t.Fatalf("caller was told %q after mid-run drops", told)
	}
}

func TestReplayReportCarriesDroppedScriptSourcedRedactionWarning(t *testing.T) {
	report, err := ReplayScript(context.Background(), localOversizedScript(t, true), ReplayOptions{GroupName: "checkout"})
	if err != nil {
		t.Fatalf("ReplayScript: %v", err)
	}
	if len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], `group "checkout"`) || !strings.Contains(report.Warnings[0], "Secret-store values remain redacted") {
		t.Fatalf("replay warnings = %q, want the redaction drop", report.Warnings)
	}
	quiet, err := ReplayScript(context.Background(), localOversizedScript(t, false), ReplayOptions{GroupName: "checkout"})
	if err != nil {
		t.Fatalf("ReplayScript: %v", err)
	}
	if len(quiet.Warnings) != 0 {
		t.Fatalf("replay with the setting off warned: %q", quiet.Warnings)
	}
}

func TestShakeoutReturnsDroppedScriptSourcedRedactionWarning(t *testing.T) {
	warnings, err := RunScriptShakeoutWithWarnings(context.Background(), "checkout", localOversizedScript(t, true), "", nil)
	if err != nil {
		t.Fatalf("shakeout: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], `group "checkout"`) {
		t.Fatalf("shakeout warnings = %q, want the redaction drop", warnings)
	}
	quiet, err := RunScriptShakeoutWithWarnings(context.Background(), "checkout", localOversizedScript(t, false), "", nil)
	if err != nil {
		t.Fatalf("shakeout: %v", err)
	}
	if len(quiet) != 0 {
		t.Fatalf("shakeout with the setting off warned: %q", quiet)
	}
}
