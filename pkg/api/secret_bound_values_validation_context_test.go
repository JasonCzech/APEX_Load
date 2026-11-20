package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/importartifact"
	"github.com/jasonczech/apexload/pkg/internal/importreview"
	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
)

// boundValueContextServer wires the real encrypted DatabaseStore (the production
// managed store) as the project secret store.
func boundValueContextServer(t *testing.T, withSecret bool) *Server {
	t.Helper()
	records, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "bound-values-context.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = records.Close() })
	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x44}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	managed := &secretstore.DatabaseStore{Records: records, Wrapper: wrapper}
	if withSecret {
		// CRM_LOGIN exists, but without the "username" bound value.
		if _, err := managed.Create(context.Background(), storage.DefaultProjectID, "CRM_LOGIN", "pw-one", "editor"); err != nil {
			t.Fatal(err)
		}
	}
	return NewServer(ServerConfig{Store: records, ProjectSecretStore: managed})
}

func boundValueContextScript() *dsl.Script {
	script := httpScript("", "Bound value script")
	script.ProjectID = storage.DefaultProjectID
	script.Actions[0].Target = "/login?user={{secret.CRM_LOGIN:username}}"
	return script
}

func hasBoundValueFinding(findings []importreview.ValidationContextFinding) bool {
	for _, finding := range findings {
		if finding.Cause == "secret_unavailable" && strings.EqualFold(finding.Subject, "CRM_LOGIN:username") {
			return true
		}
	}
	return false
}

func TestScriptValidationContextReportsMissingBoundValue(t *testing.T) {
	for _, tc := range []struct {
		name       string
		withSecret bool
	}{
		{"secret_without_field", true},
		{"secret_missing", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := boundValueContextServer(t, tc.withSecret)
			script := boundValueContextScript()

			// Mechanism: a bound key the resolver missed is a genuine miss,
			// not a provider failure.
			binding := scriptSecretBinding{ProjectID: storage.DefaultProjectID}
			if err := server.secretProviderFailure(context.Background(), binding, []string{"CRM_LOGIN:username"}); err != nil {
				t.Errorf("secretProviderFailure treats an unset bound value as a provider failure: %v", err)
			}

			// Probe: expect 200 with a secret_unavailable finding.
			probe := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/scripts/validation-context",
				map[string]any{"project_id": storage.DefaultProjectID, "script": script}, "")
			if probe.Code != http.StatusOK {
				t.Errorf("POST /api/v1/scripts/validation-context = %d %s; want 200 with a secret_unavailable finding for CRM_LOGIN:username",
					probe.Code, strings.TrimSpace(probe.Body.String()))
			} else {
				var vctx importreview.ValidationContext
				if err := json.Unmarshal(probe.Body.Bytes(), &vctx); err != nil {
					t.Fatal(err)
				}
				if !hasBoundValueFinding(vctx.Findings) {
					t.Errorf("probe context lacks the secret_unavailable finding: %+v", vctx.Findings)
				}
			}

			// Validate: the response must carry the validation context.
			validate := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/scripts/validate",
				map[string]any{"project_id": storage.DefaultProjectID, "script": script, "fingerprint": "sdf1-test"}, "")
			if validate.Code != http.StatusOK {
				t.Fatalf("validate: %d %s", validate.Code, validate.Body.String())
			}
			var body importreview.ScriptValidationResponse
			if err := json.Unmarshal(validate.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.ValidationContext == nil {
				t.Errorf("POST /api/v1/scripts/validate silently omitted validation_context")
			} else if !hasBoundValueFinding(body.ValidationContext.Findings) {
				t.Errorf("validate context lacks the secret_unavailable finding: %+v", body.ValidationContext.Findings)
			}
		})
	}
}

func TestScenarioContextOnlyReportsMissingBoundValue(t *testing.T) {
	server := boundValueContextServer(t, true)
	draft := boundValueContextScript()
	draft.ID = "bound-values-scenario-script"
	stored, err := server.runner.CreateScriptAuthoringDurable(draft)
	if err != nil {
		t.Fatal(err)
	}
	req := CreateScenarioRequest{
		Name:     "F18 Scenario",
		Duration: "30s",
		Groups:   []CreateGroupEntry{{Name: "Main", ScriptID: stored.ID, VUsers: 1}},
	}
	report, code := validateScenarioWithContext(t, server, req, true)
	if code != http.StatusOK {
		t.Fatalf("POST /api/v1/scenarios/validate-load-model?context_only=true = %d; want 200", code)
	}
	if report.ValidationContext == nil || !hasBoundValueFinding(report.ValidationContext.Findings) {
		t.Fatalf("scenario context lacks the secret_unavailable finding: %+v", report.ValidationContext)
	}
}

// A bound value the answering row holds is not a miss: the resolver
// reporting it missing means a read failed, so validation must not call it
// unconfigured. And an application row without the field answers for its
// secret even when the project row has the field.
func TestSecretProviderFailureReadsBoundValuesFromTheAnsweringRow(t *testing.T) {
	server, _, _ := boundValueScopeServer(t)
	ctx := context.Background()
	project := scriptSecretBinding{ProjectID: "bound-project"}
	application := scriptSecretBinding{ProjectID: "bound-project", ApplicationID: "bound-app"}
	if err := server.secretProviderFailure(ctx, project, []string{"SHARED:username"}); !errors.Is(err, errSecretResolutionInconsistent) {
		t.Fatalf("a held bound value reported missing = %v; want the inconsistency error", err)
	}
	if err := server.secretProviderFailure(ctx, application, []string{"SHARED:domain"}); err != nil {
		t.Fatalf("an application row without the field = %v; want a genuine miss", err)
	}
	if err := server.secretProviderFailure(ctx, application, []string{"PROJECT_ONLY:username"}); !errors.Is(err, errSecretResolutionInconsistent) {
		t.Fatalf("a project row holding the field under an application binding = %v; want the inconsistency error", err)
	}
}
