package api

import (
	"encoding/json"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// restoreCreatedRun reloads a created run the way a controller restart or an
// HA follower does: from its durable record, then restoreManagedTestRuntime.
func restoreCreatedRun(t *testing.T, server *Server, testID string) *ManagedTest {
	t.Helper()
	server.runner.mu.RLock()
	created := server.runner.tests[testID]
	record := buildManagedTestRecord(created)
	server.runner.mu.RUnlock()
	restored := managedTestFromRecord(record)
	if err := server.runner.restoreManagedTestRuntime(restored); err != nil {
		t.Fatalf("restoreManagedTestRuntime: %v", err)
	}
	if restored.runtimeSnapshotRepairRequired {
		root, _ := json.Marshal(restored.RuntimeSettings)
		t.Fatalf("restore discarded the compiled snapshot (root row %s)", root)
	}
	if len(restored.groupSpecs) != 1 || restored.groupSpecs[0].Script == nil {
		t.Fatalf("restored specs = %d, want the stored compiled group", len(restored.groupSpecs))
	}
	return restored
}

// A run created from an execution plan entry stores the plan row's plain
// username as typed. Restoring it keeps that username and the stored compiled
// snapshot instead of sealing it into a reference with no value.
func TestRunRestoreKeepsPlanEntryLiteralUsername(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(parameterizedHTTPScript("script-a", "Checkout"))
	req := CreateTestRequest{
		Name:          "Plan entry run",
		Duration:      "5m",
		ExecutionPlan: &TestExecutionPlanLink{PlanID: "plan-1", PlanRunID: "plan-run-1", EntryOrder: 1},
		Groups:        []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 2}},
		RuntimeSettings: &RuntimeSettingsOverride{
			HTTP:           &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "alice", Password: "{{secret.PROJ_PW}}"}},
			OverrideFields: []string{"http.auth.type", "http.auth.username", "http.auth.password"},
		},
	}
	req.planEntryRuntimeSettings = true
	test, err := server.runner.CreateTest(req)
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	restored := restoreCreatedRun(t, server, test.ID)
	if got := restored.RuntimeSettings.HTTP.Auth.Username; got != "alice" {
		t.Fatalf("restored root username = %q, want the literal alice", got)
	}
	if got := restored.groupSpecs[0].Script.Config.HTTP.Auth.Username; got != "alice" {
		t.Fatalf("restored compiled username = %q, want the literal alice", got)
	}
	if got := restored.groupSpecs[0].Script.Config.HTTP.Auth.Password; got != "{{secret.PROJ_PW}}" {
		t.Fatalf("restored compiled password = %q, want the project reference", got)
	}
}

// A run that is not from a plan seals a username beside a credential at
// create, so a plain username its stored row holds is a legacy literal that
// restore still converts.
func TestRunRestoreStillSealsLegacyUsernameOutsidePlans(t *testing.T) {
	stored := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "alice", Password: "{{secret.PROJ_PW}}"}}}
	protected, _, changed, err := protectStoredRuntimeOverrideSecretsIdentities("t", -1, nil, stored, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || !isReservedRuntimeOverrideSecretReference(protected.HTTP.Auth.Username) {
		t.Fatalf("legacy username = %q (changed=%v), want a sealed reference", protected.HTTP.Auth.Username, changed)
	}
	kept, _, changed, err := protectStoredRuntimeOverrideSecretsIdentities("t", -1, nil, stored, true)
	if err != nil || changed || kept.HTTP.Auth.Username != "alice" {
		t.Fatalf("plan restore username = %q changed=%v err=%v, want the literal kept", kept.HTTP.Auth.Username, changed, err)
	}
}

// Native-protocol names the current write rule does not treat as
// credentials (a session-affinity metadata key, an auth scheme, a token
// endpoint URL) are stored as typed; restoring the run keeps them and its
// compiled snapshot.
func TestRunRestoreKeepsNonCredentialProtocolSettings(t *testing.T) {
	jmsScript := &dsl.Script{ID: "jms-a", Name: "jms-a", Protocol: "jms-solace", Version: "1.0", Config: dsl.ScriptConfig{JMS: dsl.JMSConfig{Provider: "solace", Mock: true, Destination: "orders", DestinationType: "queue"}}, Actions: []dsl.Action{{Name: "publish", Type: "jms_publish", Body: "{}"}}}
	grpcScript := &dsl.Script{ID: "grpc-a", Name: "grpc-a", Protocol: "grpc", Version: "1.0", Config: dsl.ScriptConfig{BaseURL: "dns:///grpc.example.test:443", GRPC: dsl.GRPCConfig{UseReflection: true}}, Actions: []dsl.Action{{Name: "call", Type: "grpc_unary", Target: "/payments.Service/Authorize", Body: "{}"}}}
	for _, tc := range []struct {
		name     string
		script   *dsl.Script
		row      *RuntimeSettingsOverride
		compiled func(*dsl.Script) string
		want     string
		// stored marks a row a run cannot be created with today (Kafka
		// properties are not executable) but a stored row can hold.
		stored bool
	}{
		{
			name:     "kafka token endpoint property",
			row:      &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Properties: map[string]string{"sasl.oauthbearer.token.endpoint.url": "https://idp.example.test/token"}}, OverrideFields: []string{"kafka.properties"}},
			compiled: func(s *dsl.Script) string { return s.Config.Kafka.Properties["sasl.oauthbearer.token.endpoint.url"] },
			want:     "https://idp.example.test/token",
			stored:   true,
		},
		{
			name:     "jms authentication scheme property",
			script:   jmsScript,
			row:      &RuntimeSettingsOverride{JMS: &dsl.JMSConfig{Properties: map[string]string{"Solace_JMS_Authentication_Scheme": "AUTHENTICATION_SCHEME_BASIC"}}, OverrideFields: []string{"jms.properties"}},
			compiled: func(s *dsl.Script) string { return s.Config.JMS.Properties["Solace_JMS_Authentication_Scheme"] },
			want:     "AUTHENTICATION_SCHEME_BASIC",
		},
		{
			name:     "grpc session affinity metadata",
			script:   grpcScript,
			row:      &RuntimeSettingsOverride{GRPC: &dsl.GRPCConfig{Metadata: map[string]string{"x-session-affinity": "blue"}}, OverrideFields: []string{"grpc.metadata"}},
			compiled: func(s *dsl.Script) string { return s.Config.GRPC.Metadata["x-session-affinity"] },
			want:     "blue",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, changed, err := protectStoredRuntimeOverrideSecrets("t", -1, nil, tc.row); err != nil || changed {
				t.Fatalf("stored-row repair changed=%v err=%v, want the literal kept", changed, err)
			}
			if tc.stored {
				return
			}
			for _, place := range []string{"root", "group"} {
				t.Run(place, func(t *testing.T) {
					server, _ := newRuntimeOverrideTestServer(t)
					server.runner.StoreScript(tc.script)
					req := CreateTestRequest{Name: "Protocol run", Duration: "5m", Groups: []CreateGroupEntry{{Name: "Callers", ScriptID: tc.script.ID, VUsers: 1}}}
					if place == "root" {
						req.RuntimeSettings = cloneRuntimeSettings(tc.row)
					} else {
						req.Groups[0].RuntimeSettings = cloneRuntimeSettings(tc.row)
					}
					test, err := server.runner.CreateTest(req)
					if err != nil {
						t.Fatalf("CreateTest: %v", err)
					}
					restored := restoreCreatedRun(t, server, test.ID)
					if got := tc.compiled(restored.groupSpecs[0].Script); got != tc.want {
						t.Fatalf("restored compiled value = %q, want %q", got, tc.want)
					}
				})
			}
		})
	}
}

// A literal both rules hold to be a credential is still converted.
func TestRunRestoreStillSealsCredentialsBothRulesAgreeOn(t *testing.T) {
	row := &RuntimeSettingsOverride{
		GRPC:           &dsl.GRPCConfig{Metadata: map[string]string{"authorization": "Bearer legacy-token-1", "x-session-affinity": "blue"}},
		JMS:            &dsl.JMSConfig{Properties: map[string]string{"password": "legacy-jms-pw"}},
		OverrideFields: []string{"grpc.metadata", "jms.properties"},
	}
	protected, values, changed, err := protectStoredRuntimeOverrideSecrets("t", -1, nil, row)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || len(values) != 2 ||
		!isReservedRuntimeOverrideSecretReference(protected.GRPC.Metadata["authorization"]) ||
		!isReservedRuntimeOverrideSecretReference(protected.JMS.Properties["password"]) ||
		protected.GRPC.Metadata["x-session-affinity"] != "blue" {
		got, _ := json.Marshal(protected)
		t.Fatalf("repair = %s (values=%d), want only the two credentials sealed", got, len(values))
	}
}

// Creation protects the root row and the group row separately, so a username
// in one partial row beside the auth type and password in the other stays a
// literal in the compiled snapshot. Restore classifies each row on its own as
// well and keeps the snapshot instead of recompiling from the library.
func TestRunRestoreClassifiesRootAndGroupRowsSeparately(t *testing.T) {
	usernameRow := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{Auth: dsl.AuthConfig{Username: "alice"}},
		OverrideFields: []string{"http.auth.username"},
	}
	authRow := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Password: "{{secret.PROJ_PW}}"}},
		OverrideFields: []string{"http.auth.type", "http.auth.password"},
	}
	for _, tc := range []struct {
		name      string
		root, grp *RuntimeSettingsOverride
	}{
		{name: "username in root, auth in group", root: usernameRow, grp: authRow},
		{name: "auth in root, username in group", root: authRow, grp: usernameRow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newRuntimeOverrideTestServer(t)
			server.runner.StoreScript(parameterizedHTTPScript("script-a", "Checkout"))
			test, err := server.runner.CreateTest(CreateTestRequest{
				Name:            "Split auth run",
				Duration:        "5m",
				Groups:          []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 2, RuntimeSettings: cloneRuntimeSettings(tc.grp)}},
				RuntimeSettings: cloneRuntimeSettings(tc.root),
			})
			if err != nil {
				t.Fatalf("CreateTest: %v", err)
			}
			restored := restoreCreatedRun(t, server, test.ID)
			if got := restored.groupSpecs[0].Script.Config.HTTP.Auth.Username; got != "alice" {
				t.Fatalf("restored compiled username = %q, want the literal alice", got)
			}
			again := managedTestFromRecord(buildManagedTestRecord(restored))
			if err := server.runner.restoreManagedTestRuntime(again); err != nil {
				t.Fatalf("second restoreManagedTestRuntime: %v", err)
			}
			if again.runtimeSnapshotRepairRequired {
				t.Fatal("second restore of the restored record recompiled the run")
			}
		})
	}
}

// fxRuntimeRevisedPlanEntryRun creates a plan entry run whose root row holds a
// plain username beside a secret password, then revises it through
// revision_source_test_id (the dashboard's "Create Revised Copy"). The
// revision has no plan link.
func fxRuntimeRevisedPlanEntryRun(t *testing.T) (*Server, string) {
	t.Helper()
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(parameterizedHTTPScript("script-a", "Checkout"))
	req := CreateTestRequest{
		Name:          "Plan entry run",
		Duration:      "5m",
		ExecutionPlan: &TestExecutionPlanLink{PlanID: "plan-1", PlanRunID: "plan-run-1", EntryOrder: 1},
		Groups:        []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 2}},
		RuntimeSettings: &RuntimeSettingsOverride{
			HTTP:           &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "svc", Password: "{{secret.PROJ_PW}}"}},
			OverrideFields: []string{"http.auth.type", "http.auth.username", "http.auth.password"},
		},
	}
	req.planEntryRuntimeSettings = true
	original, err := server.runner.CreateTest(req)
	if err != nil {
		t.Fatalf("CreateTest (plan entry): %v", err)
	}
	sourceIndex := 0
	revision, err := server.runner.CreateTest(CreateTestRequest{
		Name:                 "Plan entry run (revised)",
		Duration:             "5m",
		RevisionSourceTestID: original.ID,
		Groups:               []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 3, RevisionSourceGroupIndex: &sourceIndex}},
	})
	if err != nil {
		t.Fatalf("CreateTest (revision): %v", err)
	}
	server.runner.mu.RLock()
	created := server.runner.tests[revision.ID]
	rootUser := created.RuntimeSettings.HTTP.Auth.Username
	compiledUser := created.Groups[0].script.Config.HTTP.Auth.Username
	hasPlan := created.ExecutionPlan != nil
	server.runner.mu.RUnlock()
	if rootUser != "svc" || compiledUser != "svc" || hasPlan {
		t.Fatalf("precondition: revision root username %q, compiled %q, plan link %v; want the literal svc and no plan link", rootUser, compiledUser, hasPlan)
	}
	return server, revision.ID
}

// A revised plan entry run keeps its literal username and compiled snapshot
// on restore (controller restart, HA failover), as the plan entry run does,
// and so does a revision of that revision.
func TestRunRestoreKeepsARevisedPlanEntryRunsLiteralUsername(t *testing.T) {
	server, revisionID := fxRuntimeRevisedPlanEntryRun(t)
	restored := restoreCreatedRun(t, server, revisionID)
	if got := restored.RuntimeSettings.HTTP.Auth.Username; got != "svc" {
		t.Fatalf("restored root username = %q, want the literal svc", got)
	}
	if got := restored.groupSpecs[0].Script.Config.HTTP.Auth.Username; got != "svc" {
		t.Fatalf("restored compiled username = %q, want the literal svc", got)
	}

	sourceIndex := 0
	again, err := server.runner.CreateTest(CreateTestRequest{
		Name:                 "Plan entry run (revised twice)",
		Duration:             "5m",
		RevisionSourceTestID: revisionID,
		Groups:               []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-a", VUsers: 4, RevisionSourceGroupIndex: &sourceIndex}},
	})
	if err != nil {
		t.Fatalf("CreateTest (revision of the revision): %v", err)
	}
	if got := restoreCreatedRun(t, server, again.ID).RuntimeSettings.HTTP.Auth.Username; got != "svc" {
		t.Fatalf("restored second revision root username = %q, want the literal svc", got)
	}
}

// A Command Center edit of an unrelated field (pacing) on a revised plan
// entry run succeeds and keeps the literal username, as it does on the plan
// entry run itself.
func TestCommandCenterEditOfARevisedPlanEntryRunKeepsItsLiteralUsername(t *testing.T) {
	server, revisionID := fxRuntimeRevisedPlanEntryRun(t)
	if err := pacingOnlyGroupPatch(t, server.runner, revisionID, "Buyers"); err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings (pacing only) on a revised plan entry run: %v", err)
	}
	server.runner.mu.RLock()
	edited := server.runner.tests[revisionID].Groups[0]
	server.runner.mu.RUnlock()
	if edited.script.Config.HTTP.Auth.Username != "svc" || edited.script.Config.Pacing.DelayMs != 2000 {
		t.Fatalf("edited group username=%q pacing=%d, want svc and 2000", edited.script.Config.HTTP.Auth.Username, edited.script.Config.Pacing.DelayMs)
	}
	if !edited.literalRuntimeIdentities {
		t.Fatal("the edited group lost the literal-identity rule")
	}
}
