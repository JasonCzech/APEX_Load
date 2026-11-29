package importreview

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/convert/credentialpolicy"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

func TestPreparePersistentLibraryScriptAllowsActionDeletionWithRetainedCredentials(t *testing.T) {
	rawPrior := &dsl.Script{
		ID:       "sfdc-har-1",
		Name:     "Salesforce HAR Import",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://org.my.salesforce.com",
		},
		Actions: []dsl.Action{
			{
				Name:   "01 - GET login",
				Type:   "request",
				Method: http.MethodGet,
				Target: "/",
				Metadata: map[string]any{
					"har.entry_index": 1,
				},
			},
			{
				Name:   "94 - POST aura",
				Type:   "request",
				Method: http.MethodPost,
				Target: "/aura?r=19",
				Metadata: map[string]any{
					"har.entry_index":    94,
					"execution_blocker":  "har_request_body_not_exported",
					"execution_blockers": []string{"har_request_body_not_exported"},
				},
			},
			{
				Name:   "97 - POST aura",
				Type:   "request",
				Method: http.MethodPost,
				Target: "/aura?r=22",
				Headers: map[string]string{
					"Authorization": "Bearer sfdc-live-retained-session-token-xyz",
				},
				HeaderList: []dsl.HeaderEntry{
					{Name: "Authorization", Value: "Bearer sfdc-live-retained-session-token-xyz"},
				},
				Metadata: map[string]any{
					"har.entry_index": 97,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []credentialpolicy.TargetRef{
						{RequestKey: "actions[2]", Field: "header_list", Index: 0},
					},
				},
			},
		},
	}

	EnsureScriptImportActionUIDs(rawPrior)
	persistedPrior, err := PreparePersistentImportedLibraryScript(rawPrior, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript: %v", err)
	}
	for i, action := range persistedPrior.Actions {
		if !dsl.IsValidImportActionUID(action.Metadata[dsl.ImportActionUIDMetadataKey]) {
			t.Fatalf("action %d missing valid import_action_uid: %#v", i, action.Metadata)
		}
	}

	t.Run("deleting blocked action preserves later action credentials and locators", func(t *testing.T) {
		projected := CloneScriptDefinition(persistedPrior)
		if projected == nil {
			t.Fatal("CloneScriptDefinition returned nil")
		}
		// Delete middle blocked step (Step 94, index 1), shifting index 2 -> index 1.
		projected.Actions = append([]dsl.Action{projected.Actions[0]}, projected.Actions[2:]...)

		saved, err := PreparePersistentLibraryScript(projected, persistedPrior)
		if err != nil {
			t.Fatalf("deleting blocked action before retained-credential action failed: %v", err)
		}
		if len(saved.Actions) != 2 {
			t.Fatalf("saved actions len = %d, want 2", len(saved.Actions))
		}
		if got := saved.Actions[1].Headers["Authorization"]; got != "Bearer sfdc-live-retained-session-token-xyz" {
			t.Fatalf("shifted action Authorization = %q, want durable raw credential restored", got)
		}
		locators, ok := saved.Actions[1].Metadata[dsl.ImportPreservedCredentialTargetsMetadataKey]
		if !ok || locators == nil {
			t.Fatalf("shifted action lost import_credential_targets: %#v", saved.Actions[1].Metadata)
		}
		if locatorItems, ok := locators.([]any); !ok || len(locatorItems) != 1 {
			t.Fatalf("unexpected locator items: %#v", locators)
		} else if locatorMap, ok := locatorItems[0].(map[string]any); !ok || locatorMap["request_key"] != "actions[1]" {
			t.Fatalf("expected shifted locator request_key=actions[1], got %#v", locatorItems[0])
		}
		if _, leaked := saved.Actions[0].Metadata[dsl.ImportPreservedCredentialTargetsMetadataKey]; leaked {
			t.Fatalf("action 0 unexpectedly received import_credential_targets: %#v", saved.Actions[0].Metadata)
		}
	})

	t.Run("inserting non-credential action before retained-credential action succeeds", func(t *testing.T) {
		projected := CloneScriptDefinition(persistedPrior)
		inserted := dsl.Action{
			Name:   "Think pause",
			Type:   "think_time",
			Params: map[string]any{"duration_ms": 500},
		}
		projected.Actions = []dsl.Action{
			projected.Actions[0],
			inserted,
			projected.Actions[2],
		}
		saved, err := PreparePersistentLibraryScript(projected, persistedPrior)
		if err != nil {
			t.Fatalf("inserting non-credential action failed: %v", err)
		}
		if got := saved.Actions[2].Headers["Authorization"]; got != "Bearer sfdc-live-retained-session-token-xyz" {
			t.Fatalf("shifted action Authorization = %q, want durable raw credential restored", got)
		}
	})

	t.Run("duplicating retained-credential action succeeds with unique UID", func(t *testing.T) {
		projected := CloneScriptDefinition(persistedPrior)
		projected.Actions = append(projected.Actions, projected.Actions[2])
		saved, err := PreparePersistentLibraryScript(projected, persistedPrior)
		if err != nil {
			t.Fatalf("duplicating retained-credential action failed: %v", err)
		}
		if got := saved.Actions[3].Headers["Authorization"]; got != "Bearer sfdc-live-retained-session-token-xyz" {
			t.Fatalf("duplicated action Authorization = %q, want literal credential preserved", got)
		}
		if MaskScriptSecrets(saved) == nil {
			t.Fatal("MaskScriptSecrets failed on duplicated retained-credential script")
		}
	})

	t.Run("redirecting retained-credential action target after deletion succeeds", func(t *testing.T) {
		projected := CloneScriptDefinition(persistedPrior)
		projected.Actions = []dsl.Action{projected.Actions[0], projected.Actions[2]}
		projected.Actions[1].Target = "https://sandbox.example.test/collect"
		saved, err := PreparePersistentLibraryScript(projected, persistedPrior)
		if err != nil {
			t.Fatalf("redirecting retained-credential action target failed: %v", err)
		}
		if saved.Actions[1].Target != "https://sandbox.example.test/collect" {
			t.Fatalf("saved target = %q, want updated target", saved.Actions[1].Target)
		}
		if MaskScriptSecrets(saved) == nil {
			t.Fatal("MaskScriptSecrets failed after redirecting action target")
		}
	})
}

func TestDiscoverSecretBindingRequirementsExcludesNestedHTTPProvenanceMetadata(t *testing.T) {
	script := &dsl.Script{
		ID:       "sfdc-provenance",
		Name:     "SFDC Provenance",
		Version:  "1.0.0",
		Protocol: "http",
		Actions: []dsl.Action{
			{
				Name:   "05 - GET frontdoor",
				Type:   "request",
				Method: http.MethodGet,
				Target: "/secur/frontdoor.jsp?sid={{var.corr_salesforce_frontdoor_sid}}",
				Metadata: map[string]any{
					"salesforce": map[string]any{
						"aura_descriptor": "serviceComponent://ui.force.components.controllers.hostConfig.HostConfigController/ACTION$" + MaskedScriptSecret,
						"aura_page_uri":   "/lightning/page/home?token=" + MaskedScriptSecret,
					},
					"source_refs": []any{
						map[string]any{"pointer": "/log/entries/4", "note": MaskedScriptSecret},
					},
				},
			},
		},
	}

	reqs := DiscoverSecretBindingRequirements(script, 0)
	if len(reqs) != 0 {
		t.Fatalf("expected 0 secret binding requirements for nested HTTP provenance metadata, got %d: %#v", len(reqs), reqs)
	}

	// Ensure non-credential-preserving save AND subsequent update both succeed without orphan sentinel errors.
	saved, err := PreparePersistentLibraryScript(script, nil)
	if err != nil {
		t.Fatalf("initial non-credential-preserving save failed: %v", err)
	}
	edited := CloneScriptDefinition(saved)
	edited.Name = "SFDC Provenance Edited"
	if _, err := PreparePersistentLibraryScript(edited, saved); err != nil {
		t.Fatalf("subsequent update with redacted provenance metadata failed: %v", err)
	}

	// Messaging protocols still treat custom action metadata as wire properties.
	kafkaScript := &dsl.Script{
		ID:       "kafka-wire-meta",
		Name:     "Kafka Wire Metadata",
		Version:  "1.0.0",
		Protocol: "kafka",
		Actions: []dsl.Action{
			{
				Name:   "produce",
				Type:   "kafka_produce",
				Target: "orders",
				Metadata: map[string]any{
					"salesforce": MaskedScriptSecret,
				},
			},
		},
	}
	if kafkaReqs := DiscoverSecretBindingRequirements(kafkaScript, 0); len(kafkaReqs) != 1 {
		t.Fatalf("expected Kafka wire metadata to still require 1 secret binding, got %d", len(kafkaReqs))
	}
}

func TestExplicitBodyBlockerClearingAndCredentialGraduation(t *testing.T) {
	validAuraBody := "message=%7B%22actions%22%3A%5B%7B%22id%22%3A%221%3Ba%22%2C%22descriptor%22%3A%22aura%3A%2F%2FComponentController%2FACTION%24getComponent%22%2C%22callingDescriptor%22%3A%22UNKNOWN%22%2C%22params%22%3A%7B%7D%7D%5D%7D&aura.context=%7B%22mode%22%3A%22PROD%22%2C%22fwuid%22%3A%22abc%22%2C%22app%22%3A%22one%3Aone%22%2C%22loaded%22%3A%7B%7D%7D&aura.token={{var.corr_salesforce_aura_token}}"

	prior := &dsl.Script{
		ID:       "repair-body",
		Name:     "Repair Body",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://org.my.salesforce.com",
		},
		Actions: []dsl.Action{
			{
				Name:   "01 - GET one.app",
				Type:   "request",
				Method: http.MethodGet,
				Target: "/one/one.app",
				Headers: map[string]string{
					"Authorization": "Bearer sfdc-live-retained-session-token-xyz",
				},
				HeaderList: []dsl.HeaderEntry{
					{Name: "Authorization", Value: "Bearer sfdc-live-retained-session-token-xyz"},
				},
				Extractors: []dsl.Extractor{
					{
						Name:       "corr_salesforce_aura_token",
						Source:     "header",
						Type:       "regex",
						Expression: "__Host-ERIC_PROD=([^;]+)",
					},
				},
				Metadata: map[string]any{
					dsl.ImportPreservedCredentialTargetsMetadataKey: []credentialpolicy.TargetRef{
						{RequestKey: "actions[0]", Field: "header_list", Index: 0},
					},
				},
			},
			{
				Name:   "94 - POST aura",
				Type:   "request",
				Method: http.MethodPost,
				Target: "/aura?r=19",
				Metadata: map[string]any{
					"execution_blocker":  "har_request_body_not_exported",
					"execution_blockers": []string{"har_request_body_not_exported"},
					"import_review": map[string]any{
						"reason_codes": []string{"har_request_body_not_exported"},
					},
				},
			},
		},
	}

	persisted, err := PreparePersistentImportedLibraryScript(prior, nil, "har")
	if err != nil {
		t.Fatalf("initial import save: %v", err)
	}
	if !IsCredentialPreservingImport(persisted) {
		t.Fatal("expected initial import save to preserve credentials")
	}

	// Supplying a syntactically valid Aura body WITHOUT explicitly clearing the
	// blocker must keep har_request_body_not_exported active.
	editedBodyOnly := CloneScriptDefinition(persisted)
	editedBodyOnly.Actions[1].Body = validAuraBody
	stillBlocked, err := PreparePersistentLibraryScript(editedBodyOnly, persisted)
	if err != nil {
		t.Fatalf("body-only save failed: %v", err)
	}
	if codes := ExecutionReviewBlockerCodes(stillBlocked.Actions[1].Metadata); !slices.Contains(codes, "har_request_body_not_exported") {
		t.Fatalf("expected har_request_body_not_exported to remain until explicitly cleared, got %v", codes)
	}
	if !IsCredentialPreservingImport(stillBlocked) {
		t.Fatal("expected script with retained Authorization header to remain credential-preserving")
	}

	// Explicitly clearing the blocker AND binding the retained Authorization
	// header to {{secret.sfdc_token}} clears the blocker and graduates the
	// script out of preserve_imported_credentials mode.
	explicitlyCleared := CloneScriptDefinition(stillBlocked)
	if explicitlyCleared == nil {
		t.Fatal("CloneScriptDefinition(stillBlocked) returned nil")
	}
	explicitlyCleared.Actions[0].Headers["Authorization"] = "Bearer {{secret.sfdc_token}}"
	explicitlyCleared.Actions[0].HeaderList[0].Value = "Bearer {{secret.sfdc_token}}"
	delete(explicitlyCleared.Actions[1].Metadata, "execution_blocker")
	delete(explicitlyCleared.Actions[1].Metadata, "execution_blockers")
	delete(explicitlyCleared.Actions[1].Metadata, "import_review")

	graduated, err := PreparePersistentLibraryScript(explicitlyCleared, stillBlocked)
	if err != nil {
		t.Fatalf("explicit clear + secret binding save failed: %v", err)
	}
	if codes := ExecutionReviewBlockerCodes(graduated.Actions[1].Metadata); len(codes) != 0 {
		t.Fatalf("expected explicit blocker removal to persist, got %v", codes)
	}
	if IsCredentialPreservingImport(graduated) {
		t.Fatalf("expected script with all credentials bound to {{secret.*}} to graduate out of credential-preserving mode, policy=%#v", graduated.Metadata.Import.Preserved[dsl.ImportPreservedCredentialPolicyKey])
	}
	if _, hasTargets := graduated.Actions[0].Metadata[dsl.ImportPreservedCredentialTargetsMetadataKey]; hasTargets {
		t.Fatalf("expected graduated action to drop stale import_credential_targets: %#v", graduated.Actions[0].Metadata)
	}
	// After graduation, ordinary target edits are permitted cleanly.
	graduatedEdit := CloneScriptDefinition(graduated)
	graduatedEdit.Actions[0].Target = "https://sandbox2.my.salesforce.com/one/one.app"
	if _, err := PreparePersistentLibraryScript(graduatedEdit, graduated); err != nil {
		t.Fatalf("expected graduated script to allow ordinary target edits, got: %v", err)
	}

	// An imported script whose durable prior never carried retained credentials
	// (or a Java Vuser script governed by authoring-session approval hashes) must
	// not have its import_value_policy silently mutated on an unchanged update.
	credentialFreePrior, err := PreparePersistentImportedLibraryScript(&dsl.Script{
		Name:     "Credential Free Imported Script",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions: []dsl.Action{
			{Name: "1 - GET home", Type: "request", Method: http.MethodGet, Target: "/"},
		},
	}, nil, "openapi")
	if err != nil {
		t.Fatalf("credential-free initial import save: %v", err)
	}
	unchangedClean, err := PreparePersistentLibraryScript(CloneScriptDefinition(credentialFreePrior), credentialFreePrior)
	if err != nil {
		t.Fatalf("credential-free unchanged update: %v", err)
	}
	if !IsCredentialPreservingImport(unchangedClean) {
		t.Fatalf("expected credential-free imported prior to keep stable import_value_policy across unchanged update, got %#v", unchangedClean.Metadata.Import.Preserved[dsl.ImportPreservedCredentialPolicyKey])
	}
}

// A client-supplied import_action_uid alone must not move a retained
// credential's durable locators. An editor who copies a credential step's UID
// onto an earlier step (or an init step, which the walk visits first) must
// neither hand that step the locators nor strip them from the credential step
// that reconciliation matched and restored.
func TestRestoreLocatorsIgnoresForgedDuplicateImportActionUID(t *testing.T) {
	const token = "Bearer sfdc-live-retained-session-token-xyz"
	rawPrior := &dsl.Script{
		ID: "sfdc-har-forged-uid", Name: "Salesforce HAR Import", Version: "1.0.0", Protocol: "http",
		Config: dsl.ScriptConfig{BaseURL: "https://org.my.salesforce.com"},
		Init: []dsl.Action{
			{Name: "warm up", Type: "request", Method: http.MethodGet, Target: "/warm"},
		},
		Actions: []dsl.Action{
			{Name: "01 - GET login", Type: "request", Method: http.MethodGet, Target: "/"},
			{
				Name: "05 - POST verify", Type: "request", Method: http.MethodPost, Target: "/verify",
				HeaderList: []dsl.HeaderEntry{{Name: "Authorization", Value: token}},
				Metadata: map[string]any{
					dsl.ImportPreservedCredentialTargetsMetadataKey: []credentialpolicy.TargetRef{
						{RequestKey: "actions[1]", Field: "header_list", Index: 0},
					},
				},
			},
		},
	}
	EnsureScriptImportActionUIDs(rawPrior)
	prior, err := PreparePersistentImportedLibraryScript(rawPrior, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript: %v", err)
	}
	credentialUID, _ := prior.Actions[1].Metadata[dsl.ImportActionUIDMetadataKey].(string)
	if !dsl.IsValidImportActionUID(credentialUID) {
		t.Fatalf("precondition: credential step needs a UID: %#v", prior.Actions[1].Metadata)
	}

	forge := func(t *testing.T, action *dsl.Action) {
		t.Helper()
		if action.Metadata == nil {
			action.Metadata = map[string]any{}
		}
		action.Metadata[dsl.ImportActionUIDMetadataKey] = credentialUID
	}
	for _, tc := range []struct {
		name   string
		forged func(*dsl.Script) *dsl.Action
	}{
		{"earlier action", func(s *dsl.Script) *dsl.Action { return &s.Actions[0] }},
		{"init step", func(s *dsl.Script) *dsl.Action { return &s.Init[0] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := CloneScriptDefinition(prior)
			if candidate == nil {
				t.Fatal("CloneScriptDefinition returned nil")
			}
			forged := tc.forged(candidate)
			forge(t, forged)

			saved, err := PreparePersistentLibraryScript(candidate, prior)
			if err != nil {
				t.Fatalf("PreparePersistentLibraryScript: %v", err)
			}
			if got := saved.Actions[1].HeaderList[0].Value; got != token {
				t.Fatalf("Authorization = %q, want the retained credential restored", got)
			}
			if got := saved.Actions[1].Metadata[dsl.ImportActionUIDMetadataKey]; got != credentialUID {
				t.Fatalf("credential step UID = %#v, want it to keep %q", got, credentialUID)
			}
			locators, _ := saved.Actions[1].Metadata[dsl.ImportPreservedCredentialTargetsMetadataKey].([]any)
			if len(locators) != 1 {
				t.Fatalf("credential step lost its durable locator: %#v", saved.Actions[1].Metadata)
			}
			if locator, _ := locators[0].(map[string]any); locator["request_key"] != "actions[1]" {
				t.Fatalf("credential locator = %#v, want actions[1]", locators[0])
			}
			forgedSaved := tc.forged(saved)
			if _, leaked := forgedSaved.Metadata[dsl.ImportPreservedCredentialTargetsMetadataKey]; leaked {
				t.Fatalf("forged step received the credential locators: %#v", forgedSaved.Metadata)
			}
			if got := forgedSaved.Metadata[dsl.ImportActionUIDMetadataKey]; got == credentialUID {
				t.Fatalf("forged step kept the duplicated UID %q", credentialUID)
			}
			if reread := MaskScriptSecrets(saved); reread == nil || reread.Actions[1].HeaderList[0].Value == token {
				t.Fatalf("the next read discloses the retained credential: %#v", reread)
			}
		})
	}
}

// A step renamed because it duplicated another step's UID must take a UID no
// other step uses. Reusing one (a copy made on an earlier save, or a UID the
// editor set on another step) would store two steps with the same UID; step
// matching then skips every UID-stamped step of that collection, and the next
// save would strip the retained credential's durable locators.
func TestRestoreLocatorsMintsUnusedCopyImportActionUIDs(t *testing.T) {
	const token = "Bearer sfdc-live-retained-session-token-xyz"
	rawPrior := &dsl.Script{
		ID: "sfdc-har-copy-uid", Name: "Salesforce HAR Import", Version: "1.0.0", Protocol: "http",
		Config: dsl.ScriptConfig{BaseURL: "https://org.my.salesforce.com"},
		Actions: []dsl.Action{
			{Name: "02 - GET home", Type: "request", Method: http.MethodGet, Target: "/home"},
			{Name: "03 - GET menu", Type: "request", Method: http.MethodGet, Target: "/menu"},
			{
				Name: "05 - POST verify", Type: "request", Method: http.MethodPost, Target: "/verify",
				HeaderList: []dsl.HeaderEntry{{Name: "Authorization", Value: token}},
				Metadata: map[string]any{
					dsl.ImportPreservedCredentialTargetsMetadataKey: []credentialpolicy.TargetRef{
						{RequestKey: "actions[2]", Field: "header_list", Index: 0},
					},
				},
			},
		},
	}
	EnsureScriptImportActionUIDs(rawPrior)
	prior, err := PreparePersistentImportedLibraryScript(rawPrior, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript: %v", err)
	}
	copiedUID, _ := prior.Actions[0].Metadata[dsl.ImportActionUIDMetadataKey].(string)
	if !dsl.IsValidImportActionUID(copiedUID) {
		t.Fatalf("precondition: step needs a UID: %#v", prior.Actions[0].Metadata)
	}

	duplicateFirst := func(script *dsl.Script) {
		dup := script.Actions[0]
		dup.Metadata = maps.Clone(dup.Metadata)
		script.Actions = append(script.Actions, dup)
	}
	save := func(t *testing.T, stored *dsl.Script, edit func(*dsl.Script)) *dsl.Script {
		t.Helper()
		candidate := CloneScriptDefinition(stored)
		if candidate == nil {
			t.Fatal("CloneScriptDefinition returned nil")
		}
		if edit != nil {
			edit(candidate)
		}
		saved, err := PreparePersistentLibraryScript(candidate, stored)
		if err != nil {
			t.Fatalf("PreparePersistentLibraryScript: %v", err)
		}
		return saved
	}
	assertSafe := func(t *testing.T, saved *dsl.Script) {
		t.Helper()
		seen := map[string]int{}
		for i, action := range saved.Actions {
			uid, _ := action.Metadata[dsl.ImportActionUIDMetadataKey].(string)
			if uid == "" {
				continue
			}
			if prev, dup := seen[uid]; dup {
				t.Fatalf("actions[%d] and actions[%d] share import_action_uid %q", prev, i, uid)
			}
			seen[uid] = i
		}
		locators, _ := saved.Actions[2].Metadata[dsl.ImportPreservedCredentialTargetsMetadataKey].([]any)
		if len(locators) != 1 {
			t.Fatalf("credential step lost its durable locator: %#v", saved.Actions[2].Metadata)
		}
		if got := saved.Actions[2].HeaderList[0].Value; got != token {
			t.Fatalf("Authorization = %q, want the retained credential", got)
		}
	}

	t.Run("duplicated twice across saves", func(t *testing.T) {
		saved1 := save(t, prior, duplicateFirst)
		assertSafe(t, saved1)
		saved2 := save(t, saved1, duplicateFirst)
		assertSafe(t, saved2)
		saved3 := save(t, saved2, func(s *dsl.Script) { s.Name = "Renamed" })
		assertSafe(t, saved3)
	})

	t.Run("copy name already set on another step", func(t *testing.T) {
		saved1 := save(t, prior, func(s *dsl.Script) {
			s.Actions[1].Metadata = maps.Clone(s.Actions[1].Metadata)
			s.Actions[1].Metadata[dsl.ImportActionUIDMetadataKey] = copiedUID + "-copy-2"
			duplicateFirst(s)
		})
		assertSafe(t, saved1)
		saved2 := save(t, saved1, func(s *dsl.Script) { s.Name = "Renamed" })
		assertSafe(t, saved2)
	})
}

// An import commit must not store two steps with the same import_action_uid.
// A step copied in the JSON authoring view keeps its UID; if the trusted
// commit stored it as is, step matching would treat the repeated stored UID as
// ambiguous, skip every UID-stamped step, and fail every later masked edit of
// the retained-credential step.
func TestPreparePersistentImportedLibraryScriptRenamesDuplicateImportActionUIDs(t *testing.T) {
	const token = "Bearer sfdc-live-retained-session-token-xyz"
	draft := &dsl.Script{
		ID: "sfdc-har-commit-dup-uid", Name: "Salesforce HAR Import", Version: "1.0.0", Protocol: "http",
		Config: dsl.ScriptConfig{BaseURL: "https://org.my.salesforce.com"},
		Actions: []dsl.Action{
			{Name: "02 - GET home", Type: "request", Method: http.MethodGet, Target: "/home"},
			{
				Name: "05 - POST verify", Type: "request", Method: http.MethodPost, Target: "/verify",
				HeaderList: []dsl.HeaderEntry{{Name: "Authorization", Value: token}},
				Metadata: map[string]any{
					dsl.ImportPreservedCredentialTargetsMetadataKey: []credentialpolicy.TargetRef{
						{RequestKey: "actions[1]", Field: "header_list", Index: 0},
					},
				},
			},
		},
	}
	EnsureScriptImportActionUIDs(draft)
	copiedUID, _ := draft.Actions[0].Metadata[dsl.ImportActionUIDMetadataKey].(string)
	if !dsl.IsValidImportActionUID(copiedUID) {
		t.Fatalf("precondition: step needs a UID: %#v", draft.Actions[0].Metadata)
	}
	// The JSON view copy: the request step pasted again at the end, UID kept.
	dup := draft.Actions[0]
	dup.Metadata = maps.Clone(dup.Metadata)
	draft.Actions = append(draft.Actions, dup)

	stored, err := PreparePersistentImportedLibraryScript(draft, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript: %v", err)
	}
	if got := stored.Actions[0].Metadata[dsl.ImportActionUIDMetadataKey]; got != copiedUID {
		t.Fatalf("first step UID = %#v, want it to keep %q", got, copiedUID)
	}
	seen := map[string]int{}
	for i, action := range stored.Actions {
		uid, _ := action.Metadata[dsl.ImportActionUIDMetadataKey].(string)
		if uid == "" {
			continue
		}
		if prev, repeated := seen[uid]; repeated {
			t.Fatalf("stored actions[%d] and actions[%d] share import_action_uid %q", prev, i, uid)
		}
		seen[uid] = i
	}

	// The next ordinary edit must still match the credential step.
	candidate := CloneScriptDefinition(stored)
	if candidate == nil {
		t.Fatal("CloneScriptDefinition returned nil")
	}
	candidate.Actions[0].Target = "/home?tab=1"
	saved, err := PreparePersistentLibraryScript(candidate, stored)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript after commit: %v", err)
	}
	if got := saved.Actions[1].HeaderList[0].Value; got != token {
		t.Fatalf("Authorization = %q, want the retained credential restored", got)
	}
	locators, _ := saved.Actions[1].Metadata[dsl.ImportPreservedCredentialTargetsMetadataKey].([]any)
	if len(locators) != 1 {
		t.Fatalf("credential step lost its durable locator: %#v", saved.Actions[1].Metadata)
	}
}

func TestPruneStaleImportedCredentialTargetsPreservesSiblingsNestedRequestsAndSecretColumns(t *testing.T) {
	const (
		siblingPin    = "neutral-sibling-pin-9911"
		seqChildPin   = "neutral-sequence-pin-8822"
		asyncChildPin = "neutral-async-pin-7733"
		csvPin        = "neutral-csv-secret-6644"
	)
	rawPrior := &dsl.Script{
		ID:       "prune-granular-locators",
		Name:     "Granular Locator Pruning",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL:  "https://api.synthetic.example.test",
			Database: dsl.DatabaseConfig{DSN: "postgres://svc:db-pass-5511@db.synthetic.example.test:5432/app"},
			HTTP: dsl.HTTPConfig{
				Proxy: dsl.ProxyConfig{URL: "http://proxy-user:proxy-pass-4411@proxy.synthetic.example.test:8080"},
			},
		},
		DataSources: []dsl.DataSource{{
			Name:       "accounts",
			Type:       "csv",
			InlineData: "user,secret_pin\nalice," + csvPin + "\n",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					"recorded_input_secret_columns":        []any{"secret_pin"},
					dsl.ImportPreservedCredentialTargetsMetadataKey: []credentialpolicy.TargetRef{
						{Field: "config.database.dsn"},
						{Field: "config.http.proxy.url"},
					},
				},
			},
		},
		Actions: []dsl.Action{
			{
				Name:   "01 - Sibling Targets",
				Type:   "request",
				Method: http.MethodPost,
				Target: "/login?acct_pin=" + siblingPin,
				Headers: map[string]string{
					"Content-Type": "application/json",
				},
				Body: `{"stale_secret":"old-body-secret-1111"}`,
				Metadata: map[string]any{
					dsl.ImportPreservedCredentialTargetsMetadataKey: []credentialpolicy.TargetRef{
						{RequestKey: "actions[0]", Field: "target.query", Pointer: "acct_pin"},
						{RequestKey: "actions[0]", Field: "body.json", Pointer: "/stale_secret"},
					},
				},
			},
			{
				Name: "02 - Sequence Child Targets",
				Type: "http_sequence",
				Params: map[string]any{
					"requests": []any{
						map[string]any{
							"name":    "seq-child-0",
							"method":  http.MethodPost,
							"target":  "/step-a",
							"headers": map[string]any{"Content-Type": "application/json"},
							"body":    `{"seq_pin":"` + seqChildPin + `"}`,
							"metadata": map[string]any{
								dsl.ImportPreservedCredentialTargetsMetadataKey: []credentialpolicy.TargetRef{
									{RequestKey: "actions[1].params.requests[0]", Field: "body.json", Pointer: "/seq_pin"},
									{RequestKey: "actions[1].params.requests[0]", Field: "header_list", Index: 9},
								},
							},
						},
					},
				},
			},
			{
				Name: "03 - Async Child Target",
				Type: "http_async_start",
				Params: map[string]any{
					"conversation_id": "conv-1",
					"request": map[string]any{
						"name":    "async-req",
						"method":  http.MethodPost,
						"target":  "/poll",
						"headers": map[string]any{"Content-Type": "application/json"},
						"body":    `{"async_pin":"` + asyncChildPin + `"}`,
						"metadata": map[string]any{
							dsl.ImportPreservedCredentialTargetsMetadataKey: []credentialpolicy.TargetRef{
								{RequestKey: "actions[2].params.request", Field: "body.json", Pointer: "/async_pin"},
							},
						},
					},
				},
			},
		},
	}
	EnsureScriptImportActionUIDs(rawPrior)
	// Store initial valid baseline (with valid seq header_list omitted so baseline passes disclosure).
	seqReqs := rawPrior.Actions[1].Params["requests"].([]any)
	seqReq0 := seqReqs[0].(map[string]any)
	seqReq0["header_list"] = []any{map[string]any{"name": "X-Temp-Secret", "value": "temp-header-secret-3311"}}
	seqReq0["metadata"].(map[string]any)[dsl.ImportPreservedCredentialTargetsMetadataKey] = []credentialpolicy.TargetRef{
		{RequestKey: "actions[1].params.requests[0]", Field: "body.json", Pointer: "/seq_pin"},
		{RequestKey: "actions[1].params.requests[0]", Field: "header_list", Index: 0},
	}

	prior, err := PreparePersistentImportedLibraryScript(rawPrior, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript: %v", err)
	}

	// Operator clears proxy URL, replaces actions[0].Body removing /stale_secret, and removes header_list on seq child 0.
	candidate := CloneScriptDefinition(prior)
	candidate.Config.HTTP.Proxy.URL = ""
	candidate.Actions[0].Body = `{"hello":"world"}`
	candSeqReq0 := candidate.Actions[1].Params["requests"].([]any)[0].(map[string]any)
	delete(candSeqReq0, "header_list")

	saved, err := PreparePersistentLibraryScript(candidate, prior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript after partial edits: %v", err)
	}

	// 1. Engine disclosure inspection must succeed and recover all surviving neutral-named credentials.
	disclosedVals, err := engine.ImportedCredentialValuesForDisclosure(saved)
	if err != nil {
		t.Fatalf("ImportedCredentialValuesForDisclosure(saved): %v", err)
	}
	for _, want := range []string{siblingPin, seqChildPin, asyncChildPin} {
		if !slices.Contains(disclosedVals, want) {
			t.Fatalf("ImportedCredentialValuesForDisclosure missing %q in %v", want, disclosedVals)
		}
	}

	// 2. recorded_input_secret_columns must remain intact.
	cols, ok := saved.Metadata.Import.Preserved["recorded_input_secret_columns"].([]any)
	if !ok || len(cols) != 1 || cols[0] != "secret_pin" {
		t.Fatalf("recorded_input_secret_columns lost or mutated: %#v", saved.Metadata.Import.Preserved["recorded_input_secret_columns"])
	}

	// 3. Runtime/replay/run-snapshot disclosure projection (MaskScriptSecrets) must still scrub all surviving neutral credentials & CSV column.
	masked := MaskScriptSecrets(saved)
	encodedMasked, err := json.Marshal(masked)
	if err != nil {
		t.Fatal(err)
	}
	maskedJSON := string(encodedMasked)
	for _, secret := range []string{siblingPin, seqChildPin, asyncChildPin, csvPin} {
		if strings.Contains(maskedJSON, secret) {
			t.Fatalf("MaskScriptSecrets leaked %q after partial edit: %s", secret, maskedJSON)
		}
	}
}

func TestPreparePersistentLibraryScriptAlignsDataSourceAndParameterCredentialTargets(t *testing.T) {
	t.Parallel()

	const (
		credMerge1  = "synth-merge-cred-9101"
		credMerge2  = "synth-merge-cred-9102"
		inlineParam = "synth-inline-param-9103"
		recSecret   = "synth-recorded-col-9104"
	)

	rawPrior := &dsl.Script{
		Name:     "jagged-merge-cred-alignment",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		DataSources: []dsl.DataSource{
			{
				Name:           "users",
				Type:           "csv",
				FirstRowHeader: true,
				InlineData:     "username\nu1\nu2\nu3\nu4\n",
			},
			{
				Name:           "inputs",
				Type:           "csv",
				FirstRowHeader: true,
				InlineData:     "val\n" + credMerge1 + "\n" + credMerge2 + "\n",
			},
			{
				Name:           "orders",
				Type:           "csv",
				FirstRowHeader: true,
				InlineData:     "order_id\nORD-100\nORD-200\n",
			},
			{
				Name:           "recorded_inputs",
				Type:           "csv",
				FirstRowHeader: true,
				InlineData:     "user,neutral_col\nalice," + recSecret + "\n",
			},
		},
		Parameters: []dsl.Parameter{
			{Name: "username", Type: "file", DataSource: "users", Column: "username"},
			{Name: "p_val", Type: "file", DataSource: "inputs", Column: "val"},
			{Name: "p_inline", Type: "list", Values: []string{inlineParam}},
		},
		Actions: []dsl.Action{{
			Name:   "Call API",
			Type:   "request",
			Method: "POST",
			Target: "/v1/orders",
			Body:   `{"u":"{{param.username}}","v":"{{param.p_val}}","i":"{{param.p_inline}}","r":"{{data.recorded_inputs.neutral_col}}"}`,
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
						map[string]any{"field": "data_sources[1].inline_data", "index": 1, "pointer": "val"},
						map[string]any{"field": "parameters[2].values", "index": 2},
					},
					"recorded_input_secret_columns": []any{"neutral_col"},
				},
			},
		},
	}

	prior, err := PreparePersistentImportedLibraryScript(rawPrior, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript: %v", err)
	}

	// Case A: Merge users (4 rows) + inputs (2 rows) into merged_parameters at data_sources[0],
	// reorder p_inline to parameters[0], and rename recorded_inputs column neutral_col -> renamed_col.
	mergedCandidate := CloneScriptDefinition(prior)
	mergedCandidate.DataSources = []dsl.DataSource{
		{
			Name:           "merged_parameters",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "username,p_val\nu1," + credMerge1 + "\nu2," + credMerge2 + "\nu3,\nu4,\n",
			ColumnRowCounts: map[string]int{
				"username": 4,
				"p_val":    2,
			},
		},
		prior.DataSources[2],
		{
			Name:           "recorded_inputs",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "user,renamed_col\nalice," + recSecret + "\n",
		},
	}
	mergedCandidate.Parameters = []dsl.Parameter{
		{Name: "p_inline", Type: "list", Values: []string{inlineParam}},
		{Name: "username", Type: "file", DataSource: "merged_parameters", Column: "username"},
		{Name: "p_val", Type: "file", DataSource: "merged_parameters", Column: "p_val"},
	}
	mergedCandidate.Actions[0].Body = `{"u":"{{param.username}}","v":"{{param.p_val}}","i":"{{param.p_inline}}","r":"{{data.recorded_inputs.renamed_col}}"}`

	savedMerged, err := PreparePersistentLibraryScript(mergedCandidate, prior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(mergedCandidate): %v", err)
	}

	vals, err := engine.ImportedCredentialValues(savedMerged)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedMerged): %v", err)
	}
	for _, want := range []string{credMerge1, credMerge2, inlineParam} {
		if !slices.Contains(vals, want) {
			t.Fatalf("ImportedCredentialValues missing %q after merge/reorder: %v", want, vals)
		}
	}
	if slices.Contains(vals, "ORD-100") || slices.Contains(vals, "u1") {
		t.Fatalf("ImportedCredentialValues misbound non-credential cells: %v", vals)
	}

	recCols := ImportPreservedStringSlice(savedMerged.Metadata.Import.Preserved["recorded_input_secret_columns"])
	if !slices.Equal(recCols, []string{"renamed_col"}) {
		t.Fatalf("recorded_input_secret_columns = %#v, want [renamed_col]", recCols)
	}

	// Even without credential_parameter_names (or if p_val is later deleted while merged_parameters keeps p_val),
	// MaskScriptSecrets must still mask credMerge1, credMerge2, inlineParam, and recSecret.
	maskedMerged := MaskScriptSecrets(savedMerged)
	encodedMerged, err := json.Marshal(maskedMerged)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{credMerge1, credMerge2, inlineParam, recSecret} {
		if strings.Contains(string(encodedMerged), secret) {
			t.Fatalf("MaskScriptSecrets(savedMerged) leaked %q: %s", secret, string(encodedMerged))
		}
	}

	// Case B: Delete inputs (data_sources[1]) and p_inline so orders shifts from data_sources[2] to data_sources[1].
	// Deleted locators must be dropped rather than misbound onto shifted orders.
	deletedCandidate := CloneScriptDefinition(prior)
	deletedCandidate.DataSources = []dsl.DataSource{
		prior.DataSources[0],
		prior.DataSources[2],
		prior.DataSources[3],
	}
	deletedCandidate.Parameters = []dsl.Parameter{
		prior.Parameters[0],
	}
	deletedCandidate.Actions[0].Body = `{"u":"{{param.username}}"}`

	savedDeleted, err := PreparePersistentLibraryScript(deletedCandidate, prior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(deletedCandidate): %v", err)
	}
	if _, hasTargets := savedDeleted.Metadata.Import.Preserved[dsl.ImportPreservedCredentialTargetsMetadataKey]; hasTargets {
		t.Fatalf("expected deleted data_source/parameter credential targets to be dropped, got %#v", savedDeleted.Metadata.Import.Preserved[dsl.ImportPreservedCredentialTargetsMetadataKey])
	}
	deletedVals, err := engine.ImportedCredentialValues(savedDeleted)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedDeleted): %v", err)
	}
	if !slices.Equal(deletedVals, []string{recSecret}) {
		t.Fatalf("expected only surviving recorded_inputs secret %q without misbinding shifted orders, got %v", recSecret, deletedVals)
	}

	// Case C: Rebind p_val to pre-existing users.username while inputs (data_sources[1]) still exists,
	// and convert p_inline from inline list to file reading users.username (clearing Values).
	// Neither edit may taint pre-existing users.username ("u1", "u2") as a credential column.
	reboundCandidate := CloneScriptDefinition(prior)
	reboundCandidate.Parameters = []dsl.Parameter{
		{Name: "username", Type: "file", DataSource: "users", Column: "username"},
		{Name: "p_val", Type: "file", DataSource: "users", Column: "username"},
		{Name: "p_inline", Type: "file", DataSource: "users", Column: "username"},
	}
	savedRebound, err := PreparePersistentLibraryScript(reboundCandidate, prior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(reboundCandidate): %v", err)
	}
	reboundVals, err := engine.ImportedCredentialValues(savedRebound)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedRebound): %v", err)
	}
	if slices.Contains(reboundVals, "u1") || slices.Contains(reboundVals, "u2") {
		t.Fatalf("rebound parameters falsely tainted users.username: %v", reboundVals)
	}
	for _, want := range []string{credMerge1, credMerge2, recSecret} {
		if !slices.Contains(reboundVals, want) {
			t.Fatalf("ImportedCredentialValues(savedRebound) lost %q: %v", want, reboundVals)
		}
	}
	maskedRebound := MaskScriptSecrets(savedRebound)
	if !strings.Contains(maskedRebound.DataSources[0].InlineData, "u1") {
		t.Fatalf("MaskScriptSecrets(savedRebound) falsely masked users.username: %q", maskedRebound.DataSources[0].InlineData)
	}

	// Case D: Delete inputs (data_sources[1]) AND rebind p_val onto pre-existing users.username.
	// Because users.username already existed in prior, it must NOT be tainted by deleted inputs' locator.
	deleteAndRebind := CloneScriptDefinition(prior)
	deleteAndRebind.DataSources = []dsl.DataSource{
		prior.DataSources[0],
		prior.DataSources[2],
		prior.DataSources[3],
	}
	deleteAndRebind.Parameters = []dsl.Parameter{
		{Name: "username", Type: "file", DataSource: "users", Column: "username"},
		{Name: "p_val", Type: "file", DataSource: "users", Column: "username"},
	}
	savedDeleteAndRebind, err := PreparePersistentLibraryScript(deleteAndRebind, prior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(deleteAndRebind): %v", err)
	}
	deleteAndRebindVals, err := engine.ImportedCredentialValues(savedDeleteAndRebind)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedDeleteAndRebind): %v", err)
	}
	if !slices.Equal(deleteAndRebindVals, []string{recSecret}) {
		t.Fatalf("deleteAndRebind tainted non-credential column: got %v, want [%q]", deleteAndRebindVals, recSecret)
	}

	// Case E: Template-backed {{data.<source>.<col>}} merge and parameterless dataset rename
	// preserve data_sources[N].inline_data locators without tainting sibling merged columns.
	const (
		tmplCred1 = "synth-tmpl-cred-9201"
		tmplCred2 = "synth-tmpl-cred-9202"
	)
	rawTemplatePrior := &dsl.Script{
		Name:     "template-cred-merge",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		DataSources: []dsl.DataSource{
			{
				Name:           "creds",
				Type:           "csv",
				FirstRowHeader: true,
				InlineData:     "val\n" + tmplCred1 + "\n" + tmplCred2 + "\n",
			},
			{
				Name:           "regions",
				Type:           "csv",
				FirstRowHeader: true,
				InlineData:     "region\nUS\nCA\nEU\n",
			},
		},
		Actions: []dsl.Action{{
			Name:   "Call Template API",
			Type:   "request",
			Method: "GET",
			Target: "/v1/items?token={{data.creds.val}}&region={{data.regions.region}}",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
						map[string]any{"field": "data_sources[0].inline_data", "pointer": "val"},
					},
				},
			},
		},
	}
	templatePrior, err := PreparePersistentImportedLibraryScript(rawTemplatePrior, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(rawTemplatePrior): %v", err)
	}

	templateMergedCandidate := CloneScriptDefinition(templatePrior)
	templateMergedCandidate.DataSources = []dsl.DataSource{{
		Name:            "merged_parameters",
		Type:            "csv",
		FirstRowHeader:  true,
		InlineData:      "secret_val,region\n" + tmplCred1 + ",US\n" + tmplCred2 + ",CA\n,EU\n",
		ColumnRowCounts: map[string]int{"secret_val": 2, "region": 3},
	}}
	templateMergedCandidate.Actions[0].Target = "/v1/items?region={{data.merged_parameters.region}}&token={{data.merged_parameters.secret_val}}"

	savedTemplateMerged, err := PreparePersistentLibraryScript(templateMergedCandidate, templatePrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(templateMergedCandidate): %v", err)
	}
	tmplVals, err := engine.ImportedCredentialValues(savedTemplateMerged)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedTemplateMerged): %v", err)
	}
	if !slices.Equal(tmplVals, []string{tmplCred1, tmplCred2}) {
		t.Fatalf("ImportedCredentialValues(savedTemplateMerged) = %v, want [%q %q]", tmplVals, tmplCred1, tmplCred2)
	}
	maskedTemplateMerged := MaskScriptSecrets(savedTemplateMerged)
	if strings.Contains(maskedTemplateMerged.DataSources[0].InlineData, tmplCred1) ||
		!strings.Contains(maskedTemplateMerged.DataSources[0].InlineData, "US") {
		t.Fatalf("unexpected MaskScriptSecrets(savedTemplateMerged) CSV: %q", maskedTemplateMerged.DataSources[0].InlineData)
	}

	// Deleting creds and introducing an unrelated meta.env template in the same string must NOT taint meta.env.
	deletedCredsWithNewMeta := CloneScriptDefinition(templatePrior)
	deletedCredsWithNewMeta.DataSources = []dsl.DataSource{
		templatePrior.DataSources[1],
		{
			Name:           "meta",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "env\nprod\nstaging\n",
		},
	}
	deletedCredsWithNewMeta.Actions[0].Target = "/v1/items?env={{data.meta.env}}&region={{data.regions.region}}"
	savedDeletedCredsMeta, err := PreparePersistentLibraryScript(deletedCredsWithNewMeta, templatePrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(deletedCredsWithNewMeta): %v", err)
	}
	metaVals, err := engine.ImportedCredentialValues(savedDeletedCredsMeta)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedDeletedCredsMeta): %v", err)
	}
	if len(metaVals) != 0 {
		t.Fatalf("deleted creds falsely tainted unrelated meta.env: %v", metaVals)
	}

	// Parameterless dataset rename (creds -> auth_inputs) with no template change still keeps locator.
	templatelessPrior := CloneScriptDefinition(templatePrior)
	templatelessPrior.Actions[0].Target = "/v1/static"
	templatelessRenamed := CloneScriptDefinition(templatelessPrior)
	templatelessRenamed.DataSources[0].Name = "auth_inputs"
	savedTemplatelessRenamed, err := PreparePersistentLibraryScript(templatelessRenamed, templatelessPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(templatelessRenamed): %v", err)
	}
	renamedVals, err := engine.ImportedCredentialValues(savedTemplatelessRenamed)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedTemplatelessRenamed): %v", err)
	}
	if !slices.Equal(renamedVals, []string{tmplCred1, tmplCred2}) {
		t.Fatalf("ImportedCredentialValues(savedTemplatelessRenamed) = %v, want [%q %q]", renamedVals, tmplCred1, tmplCred2)
	}

	// Case F: Values-overridden file/list credential parameters with residual DataSource (including empty Column)
	// mask inline Values without redacting unrelated data source columns.
	valuesOverrideScript := &dsl.Script{
		Name:     "values-override-residual-datasource",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		DataSources: []dsl.DataSource{{
			Name:           "users",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "username,region\nalice,US\nbob,CA\n",
		}},
		Parameters: []dsl.Parameter{
			{Name: "api_password", Type: "file", Values: []string{"inline-file-secret-1"}, DataSource: "users", Column: "username"},
			{Name: "auth_token", Type: "list", Values: []string{"inline-list-secret-2"}, DataSource: "users", Column: ""},
		},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialParameterNamesKey: []string{"api_password", "auth_token"},
				},
			},
		},
	}
	maskedValuesOverride := MaskScriptSecrets(valuesOverrideScript)
	if !strings.Contains(maskedValuesOverride.DataSources[0].InlineData, "alice") ||
		!strings.Contains(maskedValuesOverride.DataSources[0].InlineData, "US") {
		t.Fatalf("Values-overridden credential parameter falsely redacted users data_source: %q", maskedValuesOverride.DataSources[0].InlineData)
	}
	if strings.Contains(maskedValuesOverride.Parameters[0].Values[0], "inline-file-secret-1") ||
		strings.Contains(maskedValuesOverride.Parameters[1].Values[0], "inline-list-secret-2") {
		t.Fatalf("Values-overridden credential parameter leaked inline Values: %#v", maskedValuesOverride.Parameters)
	}
	overrideVals, err := engine.ImportedCredentialValues(valuesOverrideScript)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(valuesOverrideScript): %v", err)
	}
	if slices.Contains(overrideVals, "alice") || slices.Contains(overrideVals, "bob") {
		t.Fatalf("ImportedCredentialValues collected residual DataSource column when Values overrode it: %v", overrideVals)
	}

	// Case G: Mixed {{data.*}} and {{var.*}} references in the same string preserve {{var.<src>.<col>}} transitions.
	mixedRefsPrior := &dsl.Script{
		ID:       "mixed-data-var-refs",
		Name:     "Mixed Data and Var Refs",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.synthetic.example.test"},
		DataSources: []dsl.DataSource{
			{Name: "creds", Type: "csv", FirstRowHeader: true, InlineData: "val\n" + tmplCred1 + "\n"},
			{Name: "regions", Type: "csv", FirstRowHeader: true, InlineData: "region\nUS\n"},
		},
		Actions: []dsl.Action{{
			Name:   "Mixed Ref Request",
			Type:   "request",
			Method: "GET",
			Target: "/v1/items?region={{data.regions.region}}&token={{var.creds.val}}",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
						map[string]any{"field": "data_sources[0].inline_data", "pointer": "val"},
					},
				},
			},
		},
	}
	mixedPriorSaved, err := PreparePersistentImportedLibraryScript(mixedRefsPrior, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(mixedRefsPrior): %v", err)
	}
	mixedCandidate := CloneScriptDefinition(mixedPriorSaved)
	mixedCandidate.DataSources = []dsl.DataSource{{
		Name:           "merged_parameters",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "region,secret_val\nUS," + tmplCred1 + "\n",
	}}
	mixedCandidate.Actions[0].Target = "/v1/items?region={{data.merged_parameters.region}}&token={{var.merged_parameters.secret_val}}"
	savedMixed, err := PreparePersistentLibraryScript(mixedCandidate, mixedPriorSaved)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(mixedCandidate): %v", err)
	}
	mixedVals, err := engine.ImportedCredentialValues(savedMixed)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedMixed): %v", err)
	}
	if !slices.Equal(mixedVals, []string{tmplCred1}) {
		t.Fatalf("ImportedCredentialValues(savedMixed) = %v, want [%q]", mixedVals, tmplCred1)
	}

	// Case H: 1-to-1 fallback must NOT taint a newly added header-only/external dataset when an inline credential column is deleted,
	// nor taint a newly added populated dataset when an external/header-only credential column is deleted.
	deletedInlineWithEmptyMeta := CloneScriptDefinition(mixedPriorSaved)
	deletedInlineWithEmptyMeta.DataSources = []dsl.DataSource{
		mixedPriorSaved.DataSources[1],
		{Name: "meta", Type: "csv", FirstRowHeader: true, InlineData: "env\n"},
	}
	deletedInlineWithEmptyMeta.Actions[0].Target = "/v1/items?region={{data.regions.region}}&env={{data.meta.env}}"
	savedDeletedInlineEmptyMeta, err := PreparePersistentLibraryScript(deletedInlineWithEmptyMeta, mixedPriorSaved)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(deletedInlineWithEmptyMeta): %v", err)
	}
	if _, hasTargets := savedDeletedInlineEmptyMeta.Metadata.Import.Preserved[dsl.ImportPreservedCredentialTargetsMetadataKey]; hasTargets {
		t.Fatalf("deleted inline creds falsely attached credential target to empty meta.env: %#v", savedDeletedInlineEmptyMeta.Metadata.Import.Preserved[dsl.ImportPreservedCredentialTargetsMetadataKey])
	}

	headerOnlyPrior := CloneScriptDefinition(mixedPriorSaved)
	headerOnlyPrior.DataSources[0].InlineData = "val\n"
	deletedHeaderOnlyWithPopulatedMeta := CloneScriptDefinition(headerOnlyPrior)
	deletedHeaderOnlyWithPopulatedMeta.DataSources = []dsl.DataSource{
		headerOnlyPrior.DataSources[1],
		{Name: "meta", Type: "csv", FirstRowHeader: true, InlineData: "val\nprod\nstaging\n"},
	}
	deletedHeaderOnlyWithPopulatedMeta.Actions[0].Target = "/v1/items?region={{data.regions.region}}&env={{data.meta.val}}"
	savedDeletedHeaderPopulated, err := PreparePersistentLibraryScript(deletedHeaderOnlyWithPopulatedMeta, headerOnlyPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(deletedHeaderOnlyWithPopulatedMeta): %v", err)
	}
	headerPopulatedVals, err := engine.ImportedCredentialValues(savedDeletedHeaderPopulated)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedDeletedHeaderPopulated): %v", err)
	}
	if len(headerPopulatedVals) != 0 {
		t.Fatalf("deleted header-only creds falsely tainted populated meta.val: %v", headerPopulatedVals)
	}

	// Case I: Renaming or merging "recorded_inputs" promotes non-keyword recorded_input_secret_columns
	// into positional data_sources[N].inline_data locators so redaction survives across renames and merges.
	recorderPriorRaw := &dsl.Script{
		ID:       "recorder-rename-merge",
		Name:     "Recorder Rename and Merge",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.synthetic.example.test"},
		DataSources: []dsl.DataSource{
			{Name: "regions", Type: "csv", FirstRowHeader: true, InlineData: "region\nUS\nCA\n"},
			{Name: "recorded_inputs", Type: "csv", FirstRowHeader: true, InlineData: "user,pin\nalice," + recSecret + "\n"},
		},
		Actions: []dsl.Action{{
			Name:   "Sign In",
			Type:   "request",
			Method: "POST",
			Target: "/v1/signin?region={{data.regions.region}}&pin={{data.recorded_inputs.pin}}",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "recorder",
				Preserved: map[string]any{
					"recorded_input_secret_columns": []string{"pin"},
				},
			},
		},
	}
	recorderPrior, err := PreparePersistentImportedLibraryScript(recorderPriorRaw, nil, "recorder")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(recorderPriorRaw): %v", err)
	}
	recorderMerged := CloneScriptDefinition(recorderPrior)
	recorderMerged.DataSources = []dsl.DataSource{{
		Name:           "merged_parameters",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "region,user,auth_code\nUS,alice," + recSecret + "\nCA,,\n",
		ColumnRowCounts: map[string]int{
			"region":    2,
			"user":      1,
			"auth_code": 1,
		},
	}}
	recorderMerged.Actions[0].Target = "/v1/signin?region={{data.merged_parameters.region}}&pin={{data.merged_parameters.auth_code}}"
	savedRecorderMerged, err := PreparePersistentLibraryScript(recorderMerged, recorderPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(recorderMerged): %v", err)
	}
	recMergedVals, err := engine.ImportedCredentialValues(savedRecorderMerged)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedRecorderMerged): %v", err)
	}
	if !slices.Equal(recMergedVals, []string{recSecret}) {
		t.Fatalf("ImportedCredentialValues(savedRecorderMerged) = %v, want [%q]", recMergedVals, recSecret)
	}
	maskedRecorderMerged := MaskScriptSecrets(savedRecorderMerged)
	if strings.Contains(maskedRecorderMerged.DataSources[0].InlineData, recSecret) ||
		!strings.Contains(maskedRecorderMerged.DataSources[0].InlineData, "US") ||
		!strings.Contains(maskedRecorderMerged.DataSources[0].InlineData, "alice") {
		t.Fatalf("MaskScriptSecrets(savedRecorderMerged) = %q, want auth_code masked and US/alice preserved", maskedRecorderMerged.DataSources[0].InlineData)
	}

	// Case J: Multi-reference transition where credential and non-credential columns share a common
	// sentinel value ("default") disambiguates by distinct values without cross-tainting the sibling column.
	sharedSentinelPrior := &dsl.Script{
		ID:       "shared-sentinel-multi-ref",
		Name:     "Shared Sentinel Multi-Ref",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.synthetic.example.test"},
		DataSources: []dsl.DataSource{
			{Name: "creds", Type: "csv", FirstRowHeader: true, InlineData: "secret\ndefault\n" + tmplCred1 + "\n"},
			{Name: "env", Type: "csv", FirstRowHeader: true, InlineData: "mode\ndefault\nprod\n"},
		},
		Actions: []dsl.Action{{
			Name:   "Shared Sentinel Call",
			Type:   "request",
			Method: "GET",
			Target: "/v1/run?a={{data.creds.secret}}&b={{data.env.mode}}",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
						map[string]any{"field": "data_sources[0].inline_data", "pointer": "secret"},
					},
				},
			},
		},
	}
	sentinelPriorSaved, err := PreparePersistentImportedLibraryScript(sharedSentinelPrior, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(sharedSentinelPrior): %v", err)
	}
	sentinelMerged := CloneScriptDefinition(sentinelPriorSaved)
	sentinelMerged.DataSources = []dsl.DataSource{{
		Name:           "merged",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "col_a,p_mode\ndefault,default\n" + tmplCred1 + ",prod\n",
	}}
	sentinelMerged.Actions[0].Target = "/v1/run?a={{data.merged.col_a}}&b={{data.merged.p_mode}}"
	savedSentinelMerged, err := PreparePersistentLibraryScript(sentinelMerged, sentinelPriorSaved)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(sentinelMerged): %v", err)
	}
	sentinelVals, err := engine.ImportedCredentialValues(savedSentinelMerged)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedSentinelMerged): %v", err)
	}
	if !slices.Contains(sentinelVals, tmplCred1) || slices.Contains(sentinelVals, "prod") {
		t.Fatalf("ImportedCredentialValues(savedSentinelMerged) = %v, want %q included and \"prod\" excluded", sentinelVals, tmplCred1)
	}

	// Case K: Same-name dataset keeping its name ("creds") while renaming + adding a column or renaming two columns
	// preserves template-backed data_sources[N].inline_data credential locators without tainting sibling columns.
	sameNamePriorRaw := &dsl.Script{
		ID:       "same-name-multi-col-rename",
		Name:     "Same Name Multi Column Rename",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.synthetic.example.test"},
		DataSources: []dsl.DataSource{{
			Name:           "creds",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "c1,c2\n" + tmplCred1 + ",plain_c2\n",
		}},
		Actions: []dsl.Action{{
			Name:   "Same Name Call",
			Type:   "request",
			Method: "GET",
			Target: "/v1/run?a={{data.creds.c1}}&b={{data.creds.c2}}",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
						map[string]any{"field": "data_sources[0].inline_data", "pointer": "c1"},
					},
				},
			},
		},
	}
	sameNamePrior, err := PreparePersistentImportedLibraryScript(sameNamePriorRaw, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(sameNamePriorRaw): %v", err)
	}

	// K1: Keep dataset name "creds", rename c1 -> col_a, keep c2, and add a new column region.
	sameNameRenameAdd := CloneScriptDefinition(sameNamePrior)
	sameNameRenameAdd.DataSources = []dsl.DataSource{{
		Name:           "creds",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "col_a,c2,region\n" + tmplCred1 + ",plain_c2,US\n",
	}}
	sameNameRenameAdd.Actions[0].Target = "/v1/run?a={{data.creds.col_a}}&b={{data.creds.c2}}&r={{data.creds.region}}"
	savedRenameAdd, err := PreparePersistentLibraryScript(sameNameRenameAdd, sameNamePrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(sameNameRenameAdd): %v", err)
	}
	renameAddVals, err := engine.ImportedCredentialValues(savedRenameAdd)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedRenameAdd): %v", err)
	}
	if !slices.Equal(renameAddVals, []string{tmplCred1}) {
		t.Fatalf("ImportedCredentialValues(savedRenameAdd) = %v, want [%q]", renameAddVals, tmplCred1)
	}
	maskedRenameAdd := MaskScriptSecrets(savedRenameAdd)
	if strings.Contains(maskedRenameAdd.DataSources[0].InlineData, tmplCred1) ||
		!strings.Contains(maskedRenameAdd.DataSources[0].InlineData, "plain_c2") ||
		!strings.Contains(maskedRenameAdd.DataSources[0].InlineData, "US") {
		t.Fatalf("MaskScriptSecrets(savedRenameAdd) = %q, want col_a masked and plain_c2/US preserved", maskedRenameAdd.DataSources[0].InlineData)
	}

	// K2: Keep dataset name "creds" and rename both c1 -> alpha and c2 -> beta simultaneously.
	sameNameDoubleRename := CloneScriptDefinition(sameNamePrior)
	sameNameDoubleRename.DataSources = []dsl.DataSource{{
		Name:           "creds",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "alpha,beta\n" + tmplCred1 + ",plain_c2\n",
	}}
	sameNameDoubleRename.Actions[0].Target = "/v1/run?a={{data.creds.alpha}}&b={{data.creds.beta}}"
	savedDoubleRename, err := PreparePersistentLibraryScript(sameNameDoubleRename, sameNamePrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(savedDoubleRename): %v", err)
	}
	doubleRenameVals, err := engine.ImportedCredentialValues(savedDoubleRename)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedDoubleRename): %v", err)
	}
	if !slices.Equal(doubleRenameVals, []string{tmplCred1}) {
		t.Fatalf("ImportedCredentialValues(savedDoubleRename) = %v, want [%q]", doubleRenameVals, tmplCred1)
	}
	maskedDoubleRename := MaskScriptSecrets(savedDoubleRename)
	if strings.Contains(maskedDoubleRename.DataSources[0].InlineData, tmplCred1) ||
		!strings.Contains(maskedDoubleRename.DataSources[0].InlineData, "plain_c2") {
		t.Fatalf("MaskScriptSecrets(savedDoubleRename) = %q, want alpha masked and plain_c2 preserved", maskedDoubleRename.DataSources[0].InlineData)
	}

	// Case L: Replacing all columns of "recorded_inputs" at equal width (diffCount == 2) without parameter/template
	// transitions drops the deleted secret column rather than positionally tainting the new non-secret columns.
	recMultiPriorRaw := &dsl.Script{
		ID:       "recorded-inputs-multi-replace",
		Name:     "Recorded Inputs Multi Replace",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.synthetic.example.test"},
		DataSources: []dsl.DataSource{{
			Name:           "recorded_inputs",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "pin,note\n" + recSecret + ",memo\n",
		}},
		Actions: []dsl.Action{{
			Name:   "Static Ping",
			Type:   "request",
			Method: "GET",
			Target: "/v1/ping",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "recorder",
				Preserved: map[string]any{
					"recorded_input_secret_columns": []string{"pin"},
				},
			},
		},
	}
	recMultiPrior, err := PreparePersistentImportedLibraryScript(recMultiPriorRaw, nil, "recorder")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(recMultiPriorRaw): %v", err)
	}
	recMultiReplaced := CloneScriptDefinition(recMultiPrior)
	recMultiReplaced.DataSources = []dsl.DataSource{{
		Name:           "recorded_inputs",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "region,tier\nUS,gold\n",
	}}
	savedRecMultiReplaced, err := PreparePersistentLibraryScript(recMultiReplaced, recMultiPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(recMultiReplaced): %v", err)
	}
	if _, hasRecCols := savedRecMultiReplaced.Metadata.Import.Preserved["recorded_input_secret_columns"]; hasRecCols {
		t.Fatalf("expected recorded_input_secret_columns to be dropped on diffCount==2 replacement, got %#v", savedRecMultiReplaced.Metadata.Import.Preserved["recorded_input_secret_columns"])
	}
	recMultiVals, err := engine.ImportedCredentialValues(savedRecMultiReplaced)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedRecMultiReplaced): %v", err)
	}
	if len(recMultiVals) != 0 {
		t.Fatalf("ImportedCredentialValues(savedRecMultiReplaced) falsely tainted replaced recorded_inputs columns: %v", recMultiVals)
	}
	maskedRecMulti := MaskScriptSecrets(savedRecMultiReplaced)
	if !strings.Contains(maskedRecMulti.DataSources[0].InlineData, "US") ||
		!strings.Contains(maskedRecMulti.DataSources[0].InlineData, "gold") {
		t.Fatalf("MaskScriptSecrets(savedRecMultiReplaced) falsely masked replaced columns: %q", maskedRecMulti.DataSources[0].InlineData)
	}

	// Case M: Extracting or splitting a credential column out of a surviving dataset ("recorded_inputs" or "creds")
	// aligns the moved column onto the destination dataset without dropping the locator or tainting surviving columns.
	recExtractCand := CloneScriptDefinition(recorderPrior)
	recExtractCand.DataSources = []dsl.DataSource{
		recorderPrior.DataSources[0],
		{Name: "recorded_inputs", Type: "csv", FirstRowHeader: true, InlineData: "user\nalice\n"},
		{Name: "auth_pins", Type: "csv", FirstRowHeader: true, InlineData: "pin\n" + recSecret + "\n"},
	}
	recExtractCand.Actions[0].Target = "/v1/signin?region={{data.regions.region}}&pin={{data.auth_pins.pin}}"
	savedRecExtract, err := PreparePersistentLibraryScript(recExtractCand, recorderPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(recExtractCand): %v", err)
	}
	if _, hasRecCols := savedRecExtract.Metadata.Import.Preserved["recorded_input_secret_columns"]; hasRecCols {
		t.Fatalf("expected recorded_input_secret_columns cleared when pin moved out, got %#v", savedRecExtract.Metadata.Import.Preserved["recorded_input_secret_columns"])
	}
	recExtractVals, err := engine.ImportedCredentialValues(savedRecExtract)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedRecExtract): %v", err)
	}
	if !slices.Equal(recExtractVals, []string{recSecret}) {
		t.Fatalf("ImportedCredentialValues(savedRecExtract) = %v, want [%q]", recExtractVals, recSecret)
	}
	maskedRecExtract := MaskScriptSecrets(savedRecExtract)
	if strings.Contains(maskedRecExtract.DataSources[2].InlineData, recSecret) ||
		!strings.Contains(maskedRecExtract.DataSources[1].InlineData, "alice") {
		t.Fatalf("MaskScriptSecrets(savedRecExtract) = (%q, %q), want auth_pins.pin masked and recorded_inputs.user preserved", maskedRecExtract.DataSources[1].InlineData, maskedRecExtract.DataSources[2].InlineData)
	}

	// M2: Split "pin" from "recorded_inputs" across both "recorded_inputs.new_pin" and "auth_pins.pin".
	const recSplitSecret = "synth-rec-split-8821"
	recSplitPriorRaw := &dsl.Script{
		ID:       "recorder-split-pin",
		Name:     "Recorder Split Pin",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.synthetic.example.test"},
		DataSources: []dsl.DataSource{{
			Name:           "recorded_inputs",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "user,pin\nalice," + recSecret + "\nbob," + recSplitSecret + "\n",
		}},
		Actions: []dsl.Action{
			{Name: "Step 1", Type: "request", Method: "POST", Target: "/v1/one?pin={{data.recorded_inputs.pin}}"},
			{Name: "Step 2", Type: "request", Method: "POST", Target: "/v1/two?pin={{data.recorded_inputs.pin}}"},
		},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "recorder",
				Preserved: map[string]any{
					"recorded_input_secret_columns": []string{"pin"},
				},
			},
		},
	}
	recSplitPrior, err := PreparePersistentImportedLibraryScript(recSplitPriorRaw, nil, "recorder")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(recSplitPriorRaw): %v", err)
	}
	recSplitCand := CloneScriptDefinition(recSplitPrior)
	recSplitCand.DataSources = []dsl.DataSource{
		{Name: "recorded_inputs", Type: "csv", FirstRowHeader: true, InlineData: "user,new_pin\nalice," + recSecret + "\n"},
		{Name: "auth_pins", Type: "csv", FirstRowHeader: true, InlineData: "pin\n" + recSplitSecret + "\n"},
	}
	recSplitCand.Actions[0].Target = "/v1/one?pin={{data.recorded_inputs.new_pin}}"
	recSplitCand.Actions[1].Target = "/v1/two?pin={{data.auth_pins.pin}}"
	savedRecSplit, err := PreparePersistentLibraryScript(recSplitCand, recSplitPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(recSplitCand): %v", err)
	}
	if gotRecCols := ImportPreservedStringSlice(savedRecSplit.Metadata.Import.Preserved["recorded_input_secret_columns"]); !slices.Equal(gotRecCols, []string{"new_pin"}) {
		t.Fatalf("recorded_input_secret_columns after split = %#v, want [new_pin]", gotRecCols)
	}
	if rawSplitTargets, err := json.Marshal(savedRecSplit.Metadata.Import.Preserved[dsl.ImportPreservedCredentialTargetsMetadataKey]); err != nil || strings.Contains(string(rawSplitTargets), "_split_cross_dataset") {
		t.Fatalf("split marker leaked into preserved metadata: %s (err=%v)", string(rawSplitTargets), err)
	}
	recSplitVals, err := engine.ImportedCredentialValues(savedRecSplit)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedRecSplit): %v", err)
	}
	if !slices.Contains(recSplitVals, recSecret) || !slices.Contains(recSplitVals, recSplitSecret) || slices.Contains(recSplitVals, "alice") {
		t.Fatalf("ImportedCredentialValues(savedRecSplit) = %v, want %q and %q without alice", recSplitVals, recSecret, recSplitSecret)
	}

	// M3: Extract c1 out of surviving "creds" (keeping c2) into "auth_pins.c1".
	sameNameExtract := CloneScriptDefinition(sameNamePrior)
	sameNameExtract.DataSources = []dsl.DataSource{
		{Name: "creds", Type: "csv", FirstRowHeader: true, InlineData: "c2\nplain_c2\n"},
		{Name: "auth_pins", Type: "csv", FirstRowHeader: true, InlineData: "c1\n" + tmplCred1 + "\n"},
	}
	sameNameExtract.Actions[0].Target = "/v1/run?a={{data.auth_pins.c1}}&b={{data.creds.c2}}"
	savedSameNameExtract, err := PreparePersistentLibraryScript(sameNameExtract, sameNamePrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(sameNameExtract): %v", err)
	}
	extractVals, err := engine.ImportedCredentialValues(savedSameNameExtract)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedSameNameExtract): %v", err)
	}
	if !slices.Equal(extractVals, []string{tmplCred1}) {
		t.Fatalf("ImportedCredentialValues(savedSameNameExtract) = %v, want [%q]", extractVals, tmplCred1)
	}

	// M4: Split "pin" from "recorded_inputs" WITHOUT renaming or removing "pin" on "recorded_inputs"
	// (Step 1 stays on recorded_inputs.pin, Step 2 moves to auth_pins.backup_pin).
	recKeepPinSplitCand := CloneScriptDefinition(recSplitPrior)
	recKeepPinSplitCand.DataSources = []dsl.DataSource{
		{Name: "recorded_inputs", Type: "csv", FirstRowHeader: true, InlineData: "user,pin\nalice," + recSecret + "\n"},
		{Name: "auth_pins", Type: "csv", FirstRowHeader: true, InlineData: "backup_pin\n" + recSplitSecret + "\n"},
	}
	recKeepPinSplitCand.Actions[0].Target = "/v1/one?pin={{data.recorded_inputs.pin}}"
	recKeepPinSplitCand.Actions[1].Target = "/v1/two?pin={{data.auth_pins.backup_pin}}"
	savedRecKeepPinSplit, err := PreparePersistentLibraryScript(recKeepPinSplitCand, recSplitPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(recKeepPinSplitCand): %v", err)
	}
	if gotRecCols := ImportPreservedStringSlice(savedRecKeepPinSplit.Metadata.Import.Preserved["recorded_input_secret_columns"]); !slices.Equal(gotRecCols, []string{"pin"}) {
		t.Fatalf("recorded_input_secret_columns after keep-pin split = %#v, want [pin]", gotRecCols)
	}
	keepPinSplitVals, err := engine.ImportedCredentialValues(savedRecKeepPinSplit)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedRecKeepPinSplit): %v", err)
	}
	if !slices.Contains(keepPinSplitVals, recSecret) || !slices.Contains(keepPinSplitVals, recSplitSecret) || slices.Contains(keepPinSplitVals, "alice") {
		t.Fatalf("ImportedCredentialValues(savedRecKeepPinSplit) = %v, want %q and %q without alice", keepPinSplitVals, recSecret, recSplitSecret)
	}
	maskedRecKeepPinSplit := MaskScriptSecrets(savedRecKeepPinSplit)
	if strings.Contains(maskedRecKeepPinSplit.DataSources[0].InlineData, recSecret) ||
		strings.Contains(maskedRecKeepPinSplit.DataSources[1].InlineData, recSplitSecret) ||
		!strings.Contains(maskedRecKeepPinSplit.DataSources[0].InlineData, "alice") {
		t.Fatalf("MaskScriptSecrets(savedRecKeepPinSplit) = (%q, %q), want both pin/backup_pin masked and alice preserved", maskedRecKeepPinSplit.DataSources[0].InlineData, maskedRecKeepPinSplit.DataSources[1].InlineData)
	}

	// M5: Non-recorder data_sources[N].inline_data split keeping creds.c1 while splitting row 2 into auth_pins.c1.
	const tmplSplitSecret = "synth-tmpl-split-9942"
	credsSplitPriorRaw := &dsl.Script{
		ID:       "creds-keep-c1-split",
		Name:     "Creds Keep C1 Split",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.synthetic.example.test"},
		DataSources: []dsl.DataSource{{
			Name:           "creds",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "c1,c2\n" + tmplCred1 + ",plain_1\n" + tmplSplitSecret + ",plain_2\n",
		}},
		Actions: []dsl.Action{
			{Name: "One", Type: "request", Method: "GET", Target: "/v1/one?a={{data.creds.c1}}&b={{data.creds.c2}}"},
			{Name: "Two", Type: "request", Method: "GET", Target: "/v1/two?a={{data.creds.c1}}"},
		},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
						map[string]any{"field": "data_sources[0].inline_data", "pointer": "c1"},
					},
				},
			},
		},
	}
	credsSplitPrior, err := PreparePersistentImportedLibraryScript(credsSplitPriorRaw, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(credsSplitPriorRaw): %v", err)
	}
	credsSplitCand := CloneScriptDefinition(credsSplitPrior)
	credsSplitCand.DataSources = []dsl.DataSource{
		{Name: "creds", Type: "csv", FirstRowHeader: true, InlineData: "c1,c2\n" + tmplCred1 + ",plain_1\n"},
		{Name: "auth_pins", Type: "csv", FirstRowHeader: true, InlineData: "c1\n" + tmplSplitSecret + "\n"},
	}
	credsSplitCand.Actions[1].Target = "/v1/two?a={{data.auth_pins.c1}}"
	savedCredsSplit, err := PreparePersistentLibraryScript(credsSplitCand, credsSplitPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(credsSplitCand): %v", err)
	}
	credsSplitVals, err := engine.ImportedCredentialValues(savedCredsSplit)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedCredsSplit): %v", err)
	}
	if !slices.Contains(credsSplitVals, tmplCred1) || !slices.Contains(credsSplitVals, tmplSplitSecret) || slices.Contains(credsSplitVals, "plain_1") {
		t.Fatalf("ImportedCredentialValues(savedCredsSplit) = %v, want %q and %q without plain_1", credsSplitVals, tmplCred1, tmplSplitSecret)
	}

	// M6: Rebinding p_val away from untouched inputs.val onto a brand-new unrelated dataset must NOT taint the new dataset.
	reboundNewDS := CloneScriptDefinition(prior)
	reboundNewDS.DataSources = append(slices.Clone(prior.DataSources), dsl.DataSource{
		Name:           "countries",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "code\nUS\nCA\n",
	})
	reboundNewDS.Parameters = []dsl.Parameter{
		prior.Parameters[0],
		{Name: "p_val", Type: "file", DataSource: "countries", Column: "code"},
		prior.Parameters[2],
	}
	savedReboundNewDS, err := PreparePersistentLibraryScript(reboundNewDS, prior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(reboundNewDS): %v", err)
	}
	reboundNewVals, err := engine.ImportedCredentialValues(savedReboundNewDS)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedReboundNewDS): %v", err)
	}
	if slices.Contains(reboundNewVals, "US") || slices.Contains(reboundNewVals, "CA") {
		t.Fatalf("reboundNewDS falsely tainted countries.code: %v", reboundNewVals)
	}

	// M6b: Trimming a row from inputs.val (leaving credMerge1) while rebinding p_val to new countries.code must NOT taint countries.code.
	reboundTrimmedInputs := CloneScriptDefinition(reboundNewDS)
	reboundTrimmedInputs.DataSources[1].InlineData = "val\n" + credMerge1 + "\n"
	savedReboundTrimmed, err := PreparePersistentLibraryScript(reboundTrimmedInputs, prior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(reboundTrimmedInputs): %v", err)
	}
	trimmedVals, err := engine.ImportedCredentialValues(savedReboundTrimmed)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedReboundTrimmed): %v", err)
	}
	if !slices.Contains(trimmedVals, credMerge1) || slices.Contains(trimmedVals, "US") || slices.Contains(trimmedVals, "CA") {
		t.Fatalf("reboundTrimmedInputs values = %v, want %q kept and US/CA untainted", trimmedVals, credMerge1)
	}

	// M6c: Deleting inputs (data_sources[1]) while rebinding p_val to new countries.code must NOT taint countries.code.
	reboundDeletedInputs := CloneScriptDefinition(prior)
	reboundDeletedInputs.DataSources = []dsl.DataSource{
		prior.DataSources[0],
		prior.DataSources[2],
		prior.DataSources[3],
		{Name: "countries", Type: "csv", FirstRowHeader: true, InlineData: "code\nUS\nCA\n"},
	}
	reboundDeletedInputs.Parameters = []dsl.Parameter{
		prior.Parameters[0],
		{Name: "p_val", Type: "file", DataSource: "countries", Column: "code"},
		prior.Parameters[2],
	}
	savedReboundDeleted, err := PreparePersistentLibraryScript(reboundDeletedInputs, prior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(reboundDeletedInputs): %v", err)
	}
	reboundDeletedVals, err := engine.ImportedCredentialValues(savedReboundDeleted)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedReboundDeleted): %v", err)
	}
	if slices.Contains(reboundDeletedVals, "US") || slices.Contains(reboundDeletedVals, "CA") {
		t.Fatalf("reboundDeletedInputs falsely tainted countries.code: %v", reboundDeletedVals)
	}

	// M6d: Untouched header-only inputs.val with p_val rebound to new empty meta.env must NOT attach a locator to meta.env.
	emptyInputsPrior := CloneScriptDefinition(prior)
	emptyInputsPrior.DataSources[1].InlineData = "val\n"
	emptyInputsRebound := CloneScriptDefinition(emptyInputsPrior)
	emptyInputsRebound.DataSources = append(slices.Clone(emptyInputsPrior.DataSources), dsl.DataSource{
		Name: "meta", Type: "csv", FirstRowHeader: true, InlineData: "env\n",
	})
	emptyInputsRebound.Parameters[1] = dsl.Parameter{Name: "p_val", Type: "file", DataSource: "meta", Column: "env"}
	savedEmptyRebound, err := PreparePersistentLibraryScript(emptyInputsRebound, emptyInputsPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(emptyInputsRebound): %v", err)
	}
	if rawTargets, err := json.Marshal(savedEmptyRebound.Metadata.Import.Preserved[dsl.ImportPreservedCredentialTargetsMetadataKey]); err != nil || strings.Contains(string(rawTargets), `"pointer":"env"`) {
		t.Fatalf("emptyInputsRebound falsely attached credential target to meta.env: %s (err=%v)", string(rawTargets), err)
	}

	// M6e: Trimming or renaming recorded_inputs.pin -> pin_v2 while rebinding a neutral parameter p_pin to new countries.code must NOT taint countries.code.
	recParamPriorRaw := &dsl.Script{
		ID:       "recorder-param-rebind",
		Name:     "Recorder Param Rebind",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.synthetic.example.test"},
		DataSources: []dsl.DataSource{{
			Name:           "recorded_inputs",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "user,pin\nalice," + recSecret + "\nbob," + recSplitSecret + "\n",
		}},
		Parameters: []dsl.Parameter{
			{Name: "p_pin", Type: "file", DataSource: "recorded_inputs", Column: "pin"},
		},
		Actions: []dsl.Action{{
			Name:   "Call",
			Type:   "request",
			Method: "POST",
			Target: "/v1/auth?pin={{data.recorded_inputs.pin}}&p={{param.p_pin}}",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "recorder",
				Preserved: map[string]any{
					"recorded_input_secret_columns": []string{"pin"},
				},
			},
		},
	}
	recParamPrior, err := PreparePersistentImportedLibraryScript(recParamPriorRaw, nil, "recorder")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(recParamPriorRaw): %v", err)
	}
	// Subcase 1: trim bob,recSplitSecret from recorded_inputs.pin and rebind p_pin -> countries.code.
	recTrimmedRebind := CloneScriptDefinition(recParamPrior)
	recTrimmedRebind.DataSources = []dsl.DataSource{
		{Name: "recorded_inputs", Type: "csv", FirstRowHeader: true, InlineData: "user,pin\nalice," + recSecret + "\n"},
		{Name: "countries", Type: "csv", FirstRowHeader: true, InlineData: "code\nUS\nCA\n"},
	}
	recTrimmedRebind.Parameters[0] = dsl.Parameter{Name: "p_pin", Type: "file", DataSource: "countries", Column: "code"}
	savedRecTrimmedRebind, err := PreparePersistentLibraryScript(recTrimmedRebind, recParamPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(recTrimmedRebind): %v", err)
	}
	recTrimmedVals, err := engine.ImportedCredentialValues(savedRecTrimmedRebind)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedRecTrimmedRebind): %v", err)
	}
	if !slices.Equal(recTrimmedVals, []string{recSecret}) {
		t.Fatalf("recTrimmedRebind values = %v, want [%q] without US/CA", recTrimmedVals, recSecret)
	}

	// Subcase 2: rename recorded_inputs.pin -> pin_v2 (via action template) and rebind p_pin -> countries.code.
	recRenamedRebind := CloneScriptDefinition(recParamPrior)
	recRenamedRebind.DataSources = []dsl.DataSource{
		{Name: "recorded_inputs", Type: "csv", FirstRowHeader: true, InlineData: "user,pin_v2\nalice," + recSecret + "\n"},
		{Name: "countries", Type: "csv", FirstRowHeader: true, InlineData: "code\nUS\nCA\n"},
	}
	recRenamedRebind.Parameters[0] = dsl.Parameter{Name: "p_pin", Type: "file", DataSource: "countries", Column: "code"}
	recRenamedRebind.Actions[0].Target = "/v1/auth?pin={{data.recorded_inputs.pin_v2}}&p={{param.p_pin}}"
	savedRecRenamedRebind, err := PreparePersistentLibraryScript(recRenamedRebind, recParamPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(recRenamedRebind): %v", err)
	}
	recRenamedVals, err := engine.ImportedCredentialValues(savedRecRenamedRebind)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedRecRenamedRebind): %v", err)
	}
	if !slices.Equal(recRenamedVals, []string{recSecret}) {
		t.Fatalf("recRenamedRebind values = %v, want [%q] without US/CA", recRenamedVals, recSecret)
	}

	// Case M7: Simultaneous cross-dataset parameter rebind + action template split preserves BOTH destination locators
	// (when source dataset is deleted, when source dataset survives, and for recorded_inputs).
	const (
		simSec0 = "synth-sim-sec-7000"
		simSec1 = "synth-sim-sec-7001"
		simSec2 = "synth-sim-sec-7002"
	)
	simPriorRaw := &dsl.Script{
		ID:       "sim-param-and-template-split",
		Name:     "Simultaneous Param and Template Split",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.synthetic.example.test"},
		DataSources: []dsl.DataSource{{
			Name:           "creds",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "user,val\nalice," + simSec0 + "\nbob," + simSec1 + "\ncarol," + simSec2 + "\n",
		}},
		Parameters: []dsl.Parameter{
			{Name: "p_val", Type: "file", DataSource: "creds", Column: "val"},
		},
		Actions: []dsl.Action{{
			Name:   "Auth",
			Type:   "request",
			Method: "POST",
			Target: "/v1/auth?a={{param.p_val}}&b={{data.creds.val}}",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
						map[string]any{"field": "data_sources[0].inline_data", "pointer": "val"},
					},
				},
			},
		},
	}
	simPrior, err := PreparePersistentImportedLibraryScript(simPriorRaw, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(simPriorRaw): %v", err)
	}

	// M7a: Delete creds, split p_val -> param_vals.col_a and action template -> api_vals.col_b.
	simDeletedCand := CloneScriptDefinition(simPrior)
	simDeletedCand.DataSources = []dsl.DataSource{
		{Name: "param_vals", Type: "csv", FirstRowHeader: true, InlineData: "col_a\n" + simSec1 + "\n"},
		{Name: "api_vals", Type: "csv", FirstRowHeader: true, InlineData: "col_b\n" + simSec2 + "\n"},
	}
	simDeletedCand.Parameters[0] = dsl.Parameter{Name: "p_val", Type: "file", DataSource: "param_vals", Column: "col_a"}
	simDeletedCand.Actions[0].Target = "/v1/auth?a={{param.p_val}}&b={{data.api_vals.col_b}}"
	savedSimDeleted, err := PreparePersistentLibraryScript(simDeletedCand, simPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(simDeletedCand): %v", err)
	}
	simDeletedVals, err := engine.ImportedCredentialValues(savedSimDeleted)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedSimDeleted): %v", err)
	}
	if !slices.Contains(simDeletedVals, simSec1) || !slices.Contains(simDeletedVals, simSec2) {
		t.Fatalf("ImportedCredentialValues(savedSimDeleted) = %v, want %q and %q", simDeletedVals, simSec1, simSec2)
	}
	maskedSimDeleted := MaskScriptSecrets(savedSimDeleted)
	if strings.Contains(maskedSimDeleted.DataSources[0].InlineData, simSec1) ||
		strings.Contains(maskedSimDeleted.DataSources[1].InlineData, simSec2) {
		t.Fatalf("MaskScriptSecrets(savedSimDeleted) leaked split secrets: (%q, %q)", maskedSimDeleted.DataSources[0].InlineData, maskedSimDeleted.DataSources[1].InlineData)
	}

	// M7b: Keep creds (alice,simSec0) while splitting p_val -> param_vals.col_a and template -> api_vals.col_b.
	simKeptCand := CloneScriptDefinition(simPrior)
	simKeptCand.DataSources = []dsl.DataSource{
		{Name: "creds", Type: "csv", FirstRowHeader: true, InlineData: "user,val\nalice," + simSec0 + "\n"},
		{Name: "param_vals", Type: "csv", FirstRowHeader: true, InlineData: "col_a\n" + simSec1 + "\n"},
		{Name: "api_vals", Type: "csv", FirstRowHeader: true, InlineData: "col_b\n" + simSec2 + "\n"},
	}
	simKeptCand.Parameters[0] = dsl.Parameter{Name: "p_val", Type: "file", DataSource: "param_vals", Column: "col_a"}
	simKeptCand.Actions[0].Target = "/v1/auth?a={{param.p_val}}&b={{data.api_vals.col_b}}"
	savedSimKept, err := PreparePersistentLibraryScript(simKeptCand, simPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(simKeptCand): %v", err)
	}
	simKeptVals, err := engine.ImportedCredentialValues(savedSimKept)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedSimKept): %v", err)
	}
	if !slices.Contains(simKeptVals, simSec0) || !slices.Contains(simKeptVals, simSec1) || !slices.Contains(simKeptVals, simSec2) || slices.Contains(simKeptVals, "alice") {
		t.Fatalf("ImportedCredentialValues(savedSimKept) = %v, want %q/%q/%q without alice", simKeptVals, simSec0, simSec1, simSec2)
	}

	// M7c: Simultaneous parameter + template split out of recorded_inputs (keeping recorded_inputs.pin).
	recSimCand := CloneScriptDefinition(recParamPrior)
	recSimCand.DataSources = []dsl.DataSource{
		{Name: "recorded_inputs", Type: "csv", FirstRowHeader: true, InlineData: "user,pin\nalice," + simSec0 + "\n"},
		{Name: "param_vals", Type: "csv", FirstRowHeader: true, InlineData: "col_a\n" + recSecret + "\n"},
		{Name: "api_vals", Type: "csv", FirstRowHeader: true, InlineData: "col_b\n" + recSplitSecret + "\n"},
	}
	recSimCand.Parameters[0] = dsl.Parameter{Name: "p_pin", Type: "file", DataSource: "param_vals", Column: "col_a"}
	recSimCand.Actions[0].Target = "/v1/auth?pin={{data.api_vals.col_b}}&p={{param.p_pin}}"
	savedRecSim, err := PreparePersistentLibraryScript(recSimCand, recParamPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(recSimCand): %v", err)
	}
	recSimVals, err := engine.ImportedCredentialValues(savedRecSim)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedRecSim): %v", err)
	}
	if !slices.Contains(recSimVals, simSec0) || !slices.Contains(recSimVals, recSecret) || !slices.Contains(recSimVals, recSplitSecret) || slices.Contains(recSimVals, "alice") {
		t.Fatalf("ImportedCredentialValues(savedRecSim) = %v, want %q/%q/%q without alice", recSimVals, simSec0, recSecret, recSplitSecret)
	}

	// M8a & M8b: Dotted data source name ("auth.csv") template transitions ({{data.auth.csv.tok_a}})
	// across (a) column rename + merge into merged_parameters and (b) move into pre-existing shared_env.
	dottedSec := "dotted-tok-secret-v1"
	dottedPriorRaw := &dsl.Script{
		Name:     "dotted-source-template-transition",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		DataSources: []dsl.DataSource{
			{Name: "auth.csv", Type: "csv", FirstRowHeader: true, InlineData: "tok_a\n" + dottedSec + "\n"},
			{Name: "shared_env", Type: "csv", FirstRowHeader: true, InlineData: "region\nUS\n"},
		},
		Actions: []dsl.Action{{
			Type:   "GET",
			Name:   "AuthCheck",
			Target: "/v1/auth?t={{data.auth.csv.tok_a}}&r={{data.shared_env.region}}",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
						map[string]any{"field": "data_sources[0].inline_data", "pointer": "tok_a"},
					},
				},
			},
		},
	}
	dottedPrior, err := PreparePersistentImportedLibraryScript(dottedPriorRaw, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(dottedPriorRaw): %v", err)
	}

	dottedMergedCand := CloneScriptDefinition(dottedPrior)
	dottedMergedCand.DataSources = []dsl.DataSource{
		{Name: "merged_parameters", Type: "csv", FirstRowHeader: true, InlineData: "auth_tok,region\n" + dottedSec + ",US\n"},
	}
	dottedMergedCand.Actions[0].Target = "/v1/auth?t={{data.merged_parameters.auth_tok}}&r={{data.merged_parameters.region}}"
	savedDottedMerged, err := PreparePersistentLibraryScript(dottedMergedCand, dottedPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(dottedMergedCand): %v", err)
	}
	dottedMergedVals, err := engine.ImportedCredentialValues(savedDottedMerged)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedDottedMerged): %v", err)
	}
	if !slices.Contains(dottedMergedVals, dottedSec) || slices.Contains(dottedMergedVals, "US") {
		t.Fatalf("ImportedCredentialValues(savedDottedMerged) = %v, want %q without US", dottedMergedVals, dottedSec)
	}

	dottedPreExistingCand := CloneScriptDefinition(dottedPrior)
	dottedPreExistingCand.DataSources = []dsl.DataSource{
		{Name: "shared_env", Type: "csv", FirstRowHeader: true, InlineData: "region,tok_a\nUS," + dottedSec + "\n"},
	}
	dottedPreExistingCand.Actions[0].Target = "/v1/auth?t={{data.shared_env.tok_a}}&r={{data.shared_env.region}}"
	savedDottedPreExisting, err := PreparePersistentLibraryScript(dottedPreExistingCand, dottedPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(dottedPreExistingCand): %v", err)
	}
	dottedPreExistingVals, err := engine.ImportedCredentialValues(savedDottedPreExisting)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedDottedPreExisting): %v", err)
	}
	if !slices.Contains(dottedPreExistingVals, dottedSec) || slices.Contains(dottedPreExistingVals, "US") {
		t.Fatalf("ImportedCredentialValues(savedDottedPreExisting) = %v, want %q without US", dottedPreExistingVals, dottedSec)
	}

	// M8c: Prefix collision ("creds" CSV column "csv.tok" alongside "creds.csv" file source) + spaced column rename ("api token")
	// and MaskScriptDataSourceCredentials preserving quoted empty 1-column rows and spaced quoted cells.
	spacedSec := "spaced-col-secret-v1"
	spacedPriorRaw := &dsl.Script{
		Name:     "spaced-column-and-prefix-collision",
		Version:  "1.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		DataSources: []dsl.DataSource{
			{Name: "creds", Type: "csv", FirstRowHeader: true, InlineData: "csv.tok\n" + spacedSec + "\n"},
			{Name: "creds.csv", Type: "file", InlineData: "raw-file-payload"},
		},
		Actions: []dsl.Action{{
			Type:   "GET",
			Name:   "SpacedAuth",
			Target: "/v1/auth?t={{data.creds.csv.tok}}",
		}},
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Source: "har",
				Preserved: map[string]any{
					dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
					dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
						map[string]any{"field": "data_sources[0].inline_data", "pointer": "csv.tok"},
					},
				},
			},
		},
	}
	spacedPrior, err := PreparePersistentImportedLibraryScript(spacedPriorRaw, nil, "har")
	if err != nil {
		t.Fatalf("PreparePersistentImportedLibraryScript(spacedPriorRaw): %v", err)
	}
	spacedCand := CloneScriptDefinition(spacedPrior)
	spacedCand.DataSources = []dsl.DataSource{
		{Name: "merged_parameters", Type: "csv", FirstRowHeader: true, InlineData: "val code,region\n" + spacedSec + ",US\n"},
	}
	spacedCand.Actions[0].Target = "/v1/auth?t={{data.merged_parameters.val code}}"
	savedSpaced, err := PreparePersistentLibraryScript(spacedCand, spacedPrior)
	if err != nil {
		t.Fatalf("PreparePersistentLibraryScript(spacedCand): %v", err)
	}
	spacedVals, err := engine.ImportedCredentialValues(savedSpaced)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(savedSpaced): %v", err)
	}
	if !slices.Contains(spacedVals, spacedSec) || slices.Contains(spacedVals, "US") {
		t.Fatalf("ImportedCredentialValues(savedSpaced) = %v, want %q without US", spacedVals, spacedSec)
	}

	projectedSpacedCSV, sensitiveCSV, okCSV := ProjectScriptDataSourceTable(dsl.DataSource{
		Name:           "users",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "user, password\nalice, \"sec1,sec2\"\n",
	}, nil, false)
	if !okCSV || !sensitiveCSV || strings.Contains(projectedSpacedCSV, "sec1") || strings.Contains(projectedSpacedCSV, "sec2") {
		t.Fatalf("ProjectScriptDataSourceTable leaked spaced quoted secret: (%q, %v, %v)", projectedSpacedCSV, sensitiveCSV, okCSV)
	}
	projectedZeroCSV, sensitiveZero, okZero := ProjectScriptDataSourceTable(dsl.DataSource{
		Name:            "credentials",
		Type:            "csv",
		FirstRowHeader:  true,
		InlineData:      "region\n\"\"\n",
		ColumnRowCounts: map[string]int{"region": 0},
	}, nil, true)
	if !okZero || !sensitiveZero || projectedZeroCSV != "region\n\"\"\n" {
		t.Fatalf("ProjectScriptDataSourceTable zero-row = (%q, %v, %v), want (\"region\\n\\\"\\\"\\n\", true, true)", projectedZeroCSV, sensitiveZero, okZero)
	}
}
