package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/convert/enterprisearchive"
	"github.com/jasonczech/apexload/pkg/convert/importreview"
	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scriptdisclosure"
	"github.com/jasonczech/apexload/pkg/scrub"
)

type importSettingField struct {
	Category    string `json:"category"`
	Group       string `json:"group,omitempty"`
	Subgroup    string `json:"subgroup,omitempty"`
	Path        string `json:"path"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	// Type is the editor type the POST validates against: number is a
	// non-negative number, signed any number; Integer narrows either to whole
	// numbers.
	Type    string   `json:"type"`
	Integer bool     `json:"integer,omitempty"`
	Unit    string   `json:"unit,omitempty"`
	Options []string `json:"options,omitempty"`
	// Min and Max bound a set value (from the catalog); ExclusiveMin and
	// ExclusiveMax exclude the bound itself.
	Min          *float64 `json:"min,omitempty"`
	Max          *float64 `json:"max,omitempty"`
	ExclusiveMin bool     `json:"exclusive_min,omitempty"`
	ExclusiveMax bool     `json:"exclusive_max,omitempty"`
	TriState     bool     `json:"tri_state,omitempty"`
	Nullable     bool     `json:"nullable,omitempty"`
	ClearOnly    bool     `json:"clear_only,omitempty"`
	Secret       bool     `json:"secret,omitempty"`
	Protocols    []string `json:"protocols,omitempty"`
	// Default is the catalog's engine default, the value an unset field
	// replays with.
	Default any `json:"default,omitempty"`
}

// importNarrowedSelectOptions lists the import selects whose choices are
// deliberately narrower than the catalog's: a new TLS bound is 1.2 or 1.3, the
// versions the select_tls repair migrates to. Every other import field takes
// its type, options and metadata from dsl.ConfigCatalog().
var importNarrowedSelectOptions = map[string][]string{
	"config.http.tls.min_version": {"1.2", "1.3"},
	"config.http.tls.max_version": {"1.2", "1.3"},
}

// importOperatorOwnedPaths are Java VUser runner settings the protocol takes
// from the operator environment (APEXLOAD_JAVA_VUSER_*), never from the
// script (pkg/engine appendJavaVuserConfig). The catalog keeps them out of
// the import scope, so the review offers no control for them; an imported
// value re-sent unchanged is accepted as a no-op, and an edit is refused.
var importOperatorOwnedPaths = map[string]bool{
	"config.java_vuser.enabled":        true,
	"config.java_vuser.runner_command": true,
	"config.java_vuser.harness_jar":    true,
	"config.java_vuser.work_dir":       true,
	"config.java_vuser.max_processes":  true,
}

// importSettingFieldForMeta is the import field the GET serves and the POST
// enforces for one import-scope catalog row.
func importSettingFieldForMeta(meta dsl.ConfigFieldMeta) importSettingField {
	f := importSettingFieldFromCatalogMeta(meta, defaultImportCategoryForCatalogMeta(meta))
	if narrowed, ok := importNarrowedSelectOptions[meta.Path]; ok {
		f.Options = append([]string(nil), narrowed...)
	}
	return f
}

type importSettingsFieldsResponse struct {
	Groups []dsl.ConfigGroupMeta `json:"groups"`
	Fields []importSettingField  `json:"fields"`
}

// handleImportSettingsFields returns the widened import setting field definitions
// combining legacy categories with the canonical dsl.ConfigCatalog() import scope.
func (s *Server) handleImportSettingsFields(w http.ResponseWriter, r *http.Request) {
	protocol := strings.TrimSpace(r.URL.Query().Get("protocol"))
	writeJSON(w, http.StatusOK, importSettingsFieldsResponse{
		Groups: dsl.ConfigGroups(),
		Fields: widenedImportSettingFields(protocol),
	})
}

// widenedImportSettingFields serves every import-scope catalog row for the
// protocol (every protocol when empty), with the category the review files it
// under and the type, options and bounds the POST enforces.
func widenedImportSettingFields(protocol string) []importSettingField {
	importCatalog := dsl.ConfigCatalogForFilter(protocol, dsl.ConfigScopeImport)
	out := make([]importSettingField, 0, len(importCatalog))
	for _, meta := range importCatalog {
		out = append(out, importSettingFieldForMeta(meta))
	}
	return out
}

type ImportSettingsChange struct {
	Path      string          `json:"path"`
	Parameter string          `json:"parameter,omitempty"`
	Value     json.RawMessage `json:"value"`
}
type ImportSettingsRequest struct {
	Script *dsl.Script `json:"script"`
	// ImportSessionID names the protected import candidate of a draft that
	// carries no draft capability (a credential-free import). The apply
	// replaces that candidate with the edited one so the commit still uses it.
	ImportSessionID string                 `json:"import_session_id,omitempty"`
	Category        string                 `json:"category"`
	Changes         []ImportSettingsChange `json:"changes"`
}
type ImportSettingsResponse struct {
	Script                    *dsl.Script                `json:"script"`
	ImportDraftExpiresAt      *time.Time                 `json:"import_draft_expires_at,omitempty"`
	ValidationIssues          []string                   `json:"validation_issues"`
	FidelityReport            map[string]any             `json:"fidelity_report,omitempty"`
	Findings                  []importreview.Finding     `json:"findings"`
	Readiness                 importreview.Readiness     `json:"readiness"`
	SecretBindingRequirements []SecretBindingRequirement `json:"secret_binding_requirements"`
	// ImportSessionID and ExpiresAt name the protected candidate that replaced
	// the request's import_session_id; absent when none was replaced.
	ImportSessionID string     `json:"import_session_id,omitempty"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	// The runtime-settings coverage of the returned draft, recomputed after
	// the edit, with the two review sections built from it. A client that
	// gates saving on the import's migration readiness replaces its copy with
	// these. All four are absent for a draft that carries no source parity.
	RuntimeSettingsParity       []enterprisearchive.RuntimeSettingParityEntry       `json:"runtime_settings_parity,omitempty"`
	RuntimeSettingsStatusCounts map[string]int                                      `json:"runtime_settings_status_counts,omitempty"`
	MigrationReadiness          *enterprisearchive.RuntimeSettingMigrationReadiness `json:"migration_readiness,omitempty"`
	ReviewSections              []scriptImportReviewSection                         `json:"review_sections,omitempty"`
}

// withRuntimeSettingsCoverage fills the response's runtime-settings coverage
// from the draft's refreshed import metadata.
func (response ImportSettingsResponse) withRuntimeSettingsCoverage(draft *dsl.Script) ImportSettingsResponse {
	if draft == nil || draft.Metadata == nil || draft.Metadata.Import == nil {
		return response
	}
	preserved := draft.Metadata.Import.Preserved
	parity := runtimeSettingsParityValue(preserved["runtime_settings_parity"])
	if len(parity) == 0 {
		return response
	}
	response.RuntimeSettingsParity = parity
	response.RuntimeSettingsStatusCounts = enterprisearchive.RuntimeSettingStatusCounts(parity)
	response.MigrationReadiness = enterpriseArchiveMigrationReadinessValue(preserved["runtime_settings_migration_readiness"])
	response.ReviewSections = runtimeSettingsReviewSections(parity, response.RuntimeSettingsStatusCounts, response.MigrationReadiness)
	return response
}

// maxImportSettingsChanges bounds one import settings request.
const maxImportSettingsChanges = 256

// importSettingsDecodeErrorMessage says why an import settings body could not
// be read: too large, an unknown key (named), or not valid JSON for the
// request shape.
func importSettingsDecodeErrorMessage(err error) string {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return fmt.Sprintf("The request body is larger than the %d MB limit", tooLarge.Limit>>20)
	}
	if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return "The request has an unknown field " + field
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" {
		return fmt.Sprintf("The request field %s has the wrong type", typeErr.Field)
	}
	return "The request body is not valid JSON"
}

// handleImportSettings applies one category atomically to the exact import draft.
// Source metadata, credentials and executable actions are never client replacements.
func (s *Server) handleImportSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	var req ImportSettingsRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		writeError(w, 400, importSettingsDecodeErrorMessage(err))
		return
	}
	if req.Script == nil {
		writeError(w, 400, "Supply the import draft in script")
		return
	}
	if len(req.Changes) == 0 || len(req.Changes) > maxImportSettingsChanges {
		writeError(w, 400, fmt.Sprintf("Supply between 1 and %d setting changes; this request has %d", maxImportSettingsChanges, len(req.Changes)))
		return
	}
	var claim *importDraftAttestationClaim
	if token := importDraftAttestationToken(req.Script); token != "" || isJMeterBatchChildDraft(req.Script) {
		var err error
		claim, err = s.claimImportDraftMutation(r, req.Script)
		if err != nil {
			if writeImportDraftBusy(w, err) {
				return
			}
			writeError(w, 409, "Import draft is stale or expired; re-import to continue")
			return
		}
		// Every server-issued capability travels with the credential-policy
		// marker. A token without it was hand-built or altered; applying it
		// statelessly would skip the claim's busy and stale fences.
		if claim == nil && token != "" {
			writeError(w, 409, "Import draft is stale or expired; re-import to continue")
			return
		}
	}
	defer func() {
		if claim != nil {
			s.releaseImportDraftAttestation(claim)
		}
	}()
	target := req.Script
	profile := genericImportDraftProfile(target, "")
	if claim != nil {
		target = claim.Script
		profile = claim.Profile
	}
	if target == nil || !s.requireDomainFeatureForProject(w, target.ProjectID, featureIDForImportProfile(profile)) {
		return
	}
	draft, fieldErrors := applyImportSettingsWithContext(r.Context(), target, req.Category, req.Changes)
	if len(fieldErrors) > 0 {
		writeJSON(w, 422, map[string]any{"error": "Check the highlighted settings", "field_errors": fieldErrors})
		return
	}

	refreshImportSettingsParity(draft)
	// Every apply re-evaluates the draft it returns, with the project's
	// secrets, so a new {{secret.*}} reference or proxy binding shows in the
	// readiness and the replay preflight at once. The rotated attestation below
	// then names that evaluated draft.
	resolver := s.runner.secretResolverForProject(draft.ProjectID)
	findings, requirements, readiness, report, err := evaluateRepairedScript(draft, resolver)
	if errors.Is(err, errRepairTraversal) {
		writeError(w, 422, "Cannot evaluate draft dependencies")
		return
	}
	if err != nil {
		writeError(w, 422, "Cannot evaluate draft readiness")
		return
	}
	selectsTLS := importSettingsSelectsTLS(req.Changes)
	if !selectsTLS {
		// The evaluation writes a fidelity report, which launch admission reads
		// as a promotion gate; a draft imported without one (HAR, OpenAPI) must
		// not gain one that no later review edit refreshes. The TLS migration
		// keeps stamping it, as the guided repair does.
		dropAddedImportFidelityReport(draft, target)
		if draft.Metadata == nil || draft.Metadata.Import == nil || draft.Metadata.Import.Preserved["fidelity_report"] == nil {
			report = nil
		}
	}
	issues := dsl.ValidateScriptIssuesWithPreservedImportCredentials(draft)
	if selectsTLS || preservedReplayPreflight(target) != nil {
		attachImportReplayPreflight(draft, profile, repairReplayPreflight(draft, target, resolver))
	}
	// Only a request that arrived without a capability names a separate
	// protected candidate: a capability's rotation below retires the session
	// it wraps, so replacing that one again would always fail.
	requestHadCapability := claim != nil
	var expiry *time.Time
	if claim != nil {
		expires, rotateErr := s.completeImportDraftMutation(r, claim, draft)
		if rotateErr == nil {
			claim = nil
			if !expires.IsZero() {
				expiry = &expires
			}
		} else {
			// The degraded tokenless draft stays saveable through the trusted
			// import path, so the apply still succeeds; record why the
			// capability and its expiry are missing.
			slog.Warn("import settings draft capability rotation failed; returning a tokenless draft", "error", rotateErr)
			stripImportDraftAttestation(draft)
		}
	}
	var sessionID string
	var sessionExpiry *time.Time
	if !requestHadCapability && strings.TrimSpace(req.ImportSessionID) != "" {
		id, expires, rotateErr := s.replaceImportSettingsCandidateSession(r, req)
		if rotateErr != nil {
			// The draft stays saveable through the legacy path; the client
			// drops the session it sent, and the uploaded source is not kept.
			slog.Warn("import settings could not replace the protected import candidate", "error", rotateErr)
		} else {
			sessionID = id
			if !expires.IsZero() {
				sessionExpiry = &expires
			}
		}
	}
	s.recordAuditEvent(r, "script.import.settings", "success", "script", draft.Name, draft.ProjectID, map[string]any{"category": req.Category, "changes": len(req.Changes)})
	writeJSON(w, 200, ImportSettingsResponse{FidelityReport: report, Script: repairDisclosure(draft), ImportDraftExpiresAt: expiry, ValidationIssues: issues, Findings: findings, Readiness: readiness, SecretBindingRequirements: requirements, ImportSessionID: sessionID, ExpiresAt: sessionExpiry}.withRuntimeSettingsCoverage(draft))
}

// refreshImportSettingsParity rebuilds runtime coverage from the current
// draft; preserved source files remain untouched.
func refreshImportSettingsParity(draft *dsl.Script) {
	if draft.Metadata != nil && draft.Metadata.Import != nil && draft.Metadata.Import.Preserved["runtime_settings_parity"] != nil {
		parity := buildValidationRuntimeSettingsParity(draft)
		if len(parity) > 0 {
			if draft.Metadata.Import.Preserved == nil {
				draft.Metadata.Import.Preserved = map[string]any{}
			}
			draft.Metadata.Import.Preserved["runtime_settings_parity"] = parity
			draft.Metadata.Import.Preserved["runtime_settings_status_counts"] = enterprisearchive.RuntimeSettingStatusCounts(parity)
			if draft.Metadata.Import.Preserved["runtime_settings_migration_readiness"] != nil {
				policy := validationRuntimeSettingMigrationPolicy(draft)
				draft.Metadata.Import.Preserved["runtime_settings_migration_readiness"] = enterprisearchive.BuildRTSMigrationReadiness(parity, policy)
			}
		}
	}
}

// replaceImportSettingsCandidateSession applies the same settings to the
// protected candidate named by req.ImportSessionID. A protected commit uses
// the candidate rather than the submitted draft, so without this the client
// must drop the session after an apply and the uploaded source is not retained.
func (s *Server) replaceImportSettingsCandidateSession(r *http.Request, req ImportSettingsRequest) (string, time.Time, error) {
	return s.replaceProtectedImportCandidateSession(r, req.Script, req.ImportSessionID, func(candidate *dsl.Script) (*dsl.Script, error) {
		draft, fieldErrors := applyImportSettingsWithContext(r.Context(), candidate, req.Category, req.Changes)
		if len(fieldErrors) > 0 {
			return nil, fmt.Errorf("settings do not apply to the protected candidate: %v", fieldErrors)
		}
		refreshImportSettingsParity(draft)
		if _, err := importreview.RefreshDependencies(draft); err != nil {
			return nil, err
		}
		return draft, nil
	})
}

// replaceProtectedImportCandidateSession claims the protected candidate named
// by sessionID for a draft that carries no draft capability, applies mutate to
// the candidate's own script, and registers the result as a new candidate
// carrying the original upload and credential requirements, then retires the
// old one. The mutation runs on the server's candidate, never on the
// submitted draft, so the commit keeps its importer trust.
func (s *Server) replaceProtectedImportCandidateSession(
	r *http.Request,
	script *dsl.Script,
	sessionID string,
	mutate func(*dsl.Script) (*dsl.Script, error),
) (string, time.Time, error) {
	if script == nil || script.Metadata == nil || script.Metadata.Import == nil {
		return "", time.Time{}, errors.New("draft has no import source")
	}
	profile := strings.ToLower(strings.TrimSpace(script.Metadata.Import.Source))
	projectID := script.ProjectID
	if authorized, scoped := authorizedProjectFromRequest(r); scoped {
		projectID = authorized
	}
	candidate, claim, err := s.claimProtectedImportCandidateSession(r, profile, sessionID, projectID)
	if err != nil {
		return "", time.Time{}, err
	}
	release := true
	defer func() {
		clearProtectedImportCandidate(candidate)
		if release {
			s.releaseImportCandidateClaim(claim)
		}
	}()
	if _, batched := scriptBatch(candidate.Script); batched {
		return "", time.Time{}, errors.New("batched import candidates are replaced by their batch")
	}
	draft, err := mutate(candidate.Script)
	if err != nil {
		return "", time.Time{}, err
	}
	if draft == nil {
		return "", time.Time{}, errors.New("protected import candidate mutation returned no script")
	}
	id, expiresAt, err := s.registerImportCandidateSessionInternal(
		r,
		profile,
		draft,
		candidate.CredentialRequirements,
		importCandidateSource{Bytes: candidate.RawSource, Format: candidate.RawSourceFormat},
		candidate.ExpirationDisabled,
	)
	if err != nil {
		return "", time.Time{}, err
	}
	if strings.TrimSpace(id) == "" {
		return "", time.Time{}, errors.New("protected import candidate was not created")
	}
	release = false
	if err := s.completeImportCandidateClaim(r.Context(), claim); err != nil {
		// The replacement is durable; the old candidate expires on its own.
		slog.Warn("replaced protected import candidate was not retired", "error", err)
	}
	return id, expiresAt, nil
}

// appliedImportSetting is one change written into the draft's wire form.
type appliedImportSetting struct {
	key   string
	path  []string
	value any
}

// importSettingNotEditableMessage says why a change has no editable field:
// a known catalog field filed under another category, a known setting
// import does not edit, or a path the catalog does not have.
func importSettingNotEditableMessage(change ImportSettingsChange, catalogMeta *dsl.ConfigFieldMeta) string {
	if change.Parameter != "" || catalogMeta != nil {
		return "This field is not editable in this category"
	}
	if _, known := dsl.ConfigFieldForPath(change.Path); known || importOperatorOwnedPaths[change.Path] {
		return "This setting cannot be changed during import"
	}
	return "Unknown setting path"
}

// importSettingsDecodeFailureKey finds the change whose value alone makes
// the strict script decode fail, by applying each change to a fresh copy of
// the source (raw). It returns "" when no single change explains it.
func importSettingsDecodeFailureKey(raw []byte, applied []appliedImportSetting) string {
	for _, change := range applied {
		var trial map[string]any
		if decodeImportSettingJSON(raw, &trial) != nil {
			return ""
		}
		setImportSettingValue(trial, change.path, change.value)
		encoded, err := json.Marshal(trial)
		if err != nil {
			return change.key
		}
		var script dsl.Script
		decoder := json.NewDecoder(bytes.NewReader(encoded))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&script) != nil {
			return change.key
		}
	}
	return ""
}

func applyImportSettings(source *dsl.Script, category string, changes []ImportSettingsChange) (*dsl.Script, map[string]string) {
	return applyImportSettingsWithContext(context.Background(), source, category, changes)
}

// applyImportSettingsWithContext is applyImportSettings bound to a request:
// the credential post-check stops when ctx ends and its probe work is capped.
func applyImportSettingsWithContext(ctx context.Context, source *dsl.Script, category string, changes []ImportSettingsChange) (*dsl.Script, map[string]string) {
	errors := map[string]string{}
	raw, _ := json.Marshal(source)
	var wire map[string]any
	_ = decodeImportSettingJSON(raw, &wire)
	var original map[string]any
	_ = decodeImportSettingJSON(raw, &original)
	seen := map[string]bool{}
	var applied []appliedImportSetting
	for _, change := range changes {
		key := change.Path
		path := strings.Split(change.Path, ".")
		// The catalog lookup trims a path, but the draft is written at the
		// path as sent, so a padded path would land under a padded key.
		if change.Path != strings.TrimSpace(change.Path) {
			errors[key] = "Remove the spaces around this setting path"
			continue
		}
		var field *importSettingField
		var parameterType string
		var catalogMeta *dsl.ConfigFieldMeta
		if change.Parameter != "" {
			key = change.Parameter + "." + change.Path
			for i, p := range source.Parameters {
				effectiveType := dsl.CanonicalParameterType(p.Type)
				if effectiveType == "" {
					effectiveType = "list"
				}
				if p.Name == change.Parameter && (category == "parameters:"+p.Type || category == "parameters:"+effectiveType) {
					if f, ok := importParameterSettingFields[change.Path]; ok {
						copy := f
						field = &copy
						path = []string{"parameters", fmt.Sprint(i), change.Path}
						parameterType = effectiveType
					}
					break
				}
			}
		} else if meta, ok := dsl.ConfigFieldForPath(change.Path); ok && slices.Contains(meta.Scopes, dsl.ConfigScopeImport) {
			metaCopy := meta
			catalogMeta = &metaCopy
			if importCatalogFieldMatchesCategory(meta, category) {
				f := importSettingFieldForMeta(meta)
				field = &f
			}
		} else if importOperatorOwnedPaths[change.Path] && !seen[key] {
			// An operator-owned runner setting resent unchanged is a no-op. The
			// DSL omits a zero value (an importer-stamped enabled=false), so
			// the zero value resends an absent leaf unchanged.
			var value any
			if decodeImportSettingJSON(change.Value, &value) == nil && (importSettingValuesEqual(value, importSettingValue(wire, path)) || importSettingValue(wire, path) == nil && importSettingZeroValue(value)) {
				seen[key] = true
				continue
			}
			errors[key] = "The operator configures this setting on the runner"
			continue
		}
		if seen[key] {
			errors[key] = "This setting is listed more than once"
			continue
		}
		if field == nil {
			errors[key] = importSettingNotEditableMessage(change, catalogMeta)
			continue
		}
		seen[key] = true
		var value any
		if decodeImportSettingJSON(change.Value, &value) != nil {
			errors[key] = "Invalid value"
			continue
		}
		// A select value the importer wrote (a mysql/oracle/odbc database
		// driver the catalog no longer offers, say) is accepted when resent
		// unchanged, even when the option list omits it; choosing such a value
		// anew is refused, and the TLS bounds stay refused so a legacy version
		// cannot pass without the guided migration.
		unchangedSelect := field.Type == "select" && value != nil && importNarrowedSelectOptions[field.Path] == nil && importSettingValuesEqual(value, importSettingValue(wire, path))
		if !unchangedSelect && !validImportSettingValue(*field, value) {
			errors[key] = "Enter a valid " + field.Type + " value"
			continue
		}
		if change.Parameter != "" && value != nil && value != "" {
			meta, _ := dsl.ParameterFieldForName(change.Path)
			unchanged := reflect.DeepEqual(value, importSettingValue(wire, path))
			if !unchanged && !dsl.ParameterFieldApplies(parameterType, change.Path) {
				errors[key] = meta.Label + " is not used by " + dsl.CanonicalParameterType(parameterType) + " parameters"
				continue
			}
			if text, ok := value.(string); ok && !unchanged {
				if allowed, narrowed := meta.TypeOptions[dsl.CanonicalParameterType(parameterType)]; narrowed && !slices.Contains(allowed, text) {
					errors[key] = "Enter a valid select value"
					continue
				}
			}
		}
		if catalogMeta != nil && catalogMeta.Type == dsl.ConfigFieldTypeInt && value != nil {
			number, ok := value.(json.Number)
			if !ok {
				errors[key] = "Enter a valid integer value"
				continue
			}
			iv, err := number.Int64()
			if err != nil {
				errors[key] = "Enter a valid integer value"
				continue
			}
			if catalogMeta.Path == "config.http.max_redirects" && iv < -1 {
				errors[key] = "Enter a valid integer value"
				continue
			}
		}
		// Only an edit that adds the masking placeholder is locked here: it
		// would write the mask over the protected value the placeholder hid.
		// Every imported leaf is script-sourced, never a secret, so it stays
		// editable: it may be replaced with a {{secret.*}} reference, cleared,
		// or re-sent unchanged. A new typed credential literal is refused by
		// the checks below and after the change, against the masking
		// projection of the new tree.
		if importSettingOverwritesProtectedValue(value, importSettingValue(wire, path), path, wire) {
			errors[key] = "Protected values must be managed in Credentials"
			continue
		}
		// A secret-typed field must hold a {{secret.*}} reference only when the
		// user types a new value; the imported value is script-sourced and
		// re-sending it unchanged always passes.
		if catalogMeta != nil && catalogMeta.Secret && value != nil && !reflect.DeepEqual(value, importSettingValue(wire, path)) {
			if s, ok := value.(string); ok && strings.TrimSpace(s) != "" && !isPortableCredentialReference(s) {
				errors[key] = "Use Credentials for sensitive values"
				continue
			}
		}
		// The disclosure projections do not recognise every credential shape
		// (URL userinfo, token query parameters, JAAS/DSN assignments), on
		// contract and catalog-widened paths alike. Inspect the new value
		// itself; an unchanged imported leaf is script-sourced and never a
		// secret, so only new or changed string leaves are inspected.
		if change.Parameter == "" && importSettingValueCarriesCredential(value, importSettingValue(wire, path)) {
			errors[key] = "Use Credentials for sensitive values"
			continue
		}
		setImportSettingValue(wire, path, value)
		applied = append(applied, appliedImportSetting{key: key, path: path, value: value})
	}
	if len(errors) > 0 {
		return nil, errors
	}
	updated, _ := json.Marshal(wire)
	var draft dsl.Script
	dec := json.NewDecoder(bytes.NewReader(updated))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&draft); err != nil {
		if key := importSettingsDecodeFailureKey(raw, applied); key != "" {
			errors[key] = "This setting has an invalid type"
		} else {
			errors["category"] = "One or more settings have an invalid type"
		}
		return nil, errors
	}
	// Only new validation failures block this category; existing import blockers remain visible.
	oldIssues := map[string]bool{}
	for _, issue := range dsl.ValidateScriptIssuesWithPreservedImportCredentials(source) {
		oldIssues[issue] = true
	}
	for _, issue := range dsl.ValidateScriptIssuesWithPreservedImportCredentials(&draft) {
		if !oldIssues[issue] {
			matched := false
			for _, change := range changes {
				if change.Parameter == "" && (strings.HasPrefix(issue, change.Path+" ") || strings.HasPrefix(issue, change.Path+":")) {
					errors[change.Path] = issue
					matched = true
				}
			}
			if !matched {
				errors["category"] = issue
			}
		}
	}
	projectMasked := func(script *dsl.Script) any { return maskScriptSecrets(&dsl.Script{Config: script.Config}) }
	afterRaw, _ := json.Marshal(&draft)
	var after map[string]any
	_ = decodeImportSettingJSON(afterRaw, &after)
	maskedAfter := importSettingProjectTree(&draft, projectMasked)
	if maskedAfter == nil {
		// A failed projection is not a credential finding: without it every
		// changed leaf would read as differing from its masked form.
		errors["category"] = "These settings could not be checked for credential material"
		return nil, errors
	}
	budget := newImportSettingProbeBudget(ctx)
	for _, change := range changes {
		// The masking projection covers Config alone; a parameter setting's
		// values are script-sourced and have no projection to differ from.
		if change.Parameter != "" {
			continue
		}
		path := strings.Split(change.Path, ".")
		key := change.Path
		projections := []importSettingProjection{{tree: maskedAfter, project: projectMasked, budget: budget}}
		if importSettingChangedLeafDiffers(importSettingValue(after, path), importSettingValue(original, path), path, after, projections...) {
			errors[key] = "Use Credentials for sensitive values"
		}
		if budget.cancelled {
			return nil, map[string]string{"category": "The request was cancelled"}
		}
		if budget.exhausted {
			errors[key] = "Too many credential-bearing values to check in one apply; apply fewer changes at a time"
			break
		}
	}
	if len(errors) > 0 {
		return nil, errors
	}
	// TLS selection is an intentional script-wide migration. Resolve only TLS
	// gates, through the same operation as the protected guided-repair flow.
	if importSettingsSelectsTLS(changes) {
		findings, err := importreview.FindingsFromScript(&draft)
		if err != nil {
			return nil, map[string]string{"category": "Cannot inspect TLS requirements"}
		}
		for _, finding := range findings {
			if finding.Code != "legacy_tls_replacement" {
				continue
			}
			minimum, maximum := draft.Config.HTTP.TLS.MinVersion, draft.Config.HTTP.TLS.MaxVersion
			if minimum == "" {
				minimum = "1.2"
			}
			if maximum == "" {
				maximum = "1.3"
			}
			_, err := applyImportRepair(&draft, ImportRepairRequest{Finding: finding.Code, ActionPath: finding.ActionPath, Operation: ImportRepairOperation{Type: "select_tls", TLSMin: minimum, TLSMax: maximum}})
			if err != nil {
				return nil, map[string]string{"category": err.Error()}
			}
			break
		}
	}
	return &draft, errors
}

// A reset to defaults is not an explicit replacement for a gated source policy.
func importSettingsSelectsTLS(changes []ImportSettingsChange) bool {
	for _, change := range changes {
		if change.Parameter == "" && string(bytes.TrimSpace(change.Value)) != "null" && (change.Path == "config.http.tls.min_version" || change.Path == "config.http.tls.max_version") {
			return true
		}
	}
	return false
}

// Keep integer tokens exact while editing the untyped tree, including unrelated
// generator seeds outside JavaScript's safe range. The typed script decoder
// retains the DSL's normal number types for assertion payloads.
func decodeImportSettingJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(target)
}

func validImportSettingValue(f importSettingField, v any) bool {
	if v == nil {
		return true
	} // Clear a setting to its documented default.
	switch f.Type {
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "number":
		number, ok := v.(json.Number)
		n, err := number.Float64()
		return ok && err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0
	case "signed":
		number, ok := v.(json.Number)
		n, err := number.Float64()
		return ok && err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	case "text":
		s, ok := v.(string)
		return ok && len(s) <= 65536
	case "select":
		s, ok := v.(string)
		if !ok {
			return false
		}
		// An empty selection is the unset value, like null: re-sending an
		// imported field that was never set must pass. The contract does not
		// list "" because the editor already offers its own Default entry.
		if s == "" {
			return true
		}
		if len(f.Options) == 0 {
			return len(s) <= 65536
		}
		for _, option := range f.Options {
			if s == option {
				return true
			}
		}
		return false
	case "lines":
		values, ok := v.([]any)
		if !ok || len(values) > 10000 {
			return false
		}
		for _, v := range values {
			s, ok := v.(string)
			if !ok || len(s) > 65536 {
				return false
			}
		}
		return true
	case "key_value_map":
		m, ok := v.(map[string]any)
		if !ok || len(m) > 1000 {
			return false
		}
		for k, val := range m {
			s, ok := val.(string)
			if len(k) > 4096 || !ok || len(s) > 65536 {
				return false
			}
		}
		return true
	case "object_list":
		values, ok := v.([]any)
		if !ok || len(values) > 10000 {
			return false
		}
		for _, val := range values {
			if _, ok := val.(map[string]any); !ok {
				return false
			}
		}
		return true
	case "object":
		_, ok := v.(map[string]any)
		return ok
	}
	return false
}

// importSettingChangedLeaf is a changed leaf with the pool of imported values
// it was compared against.
type importSettingChangedLeaf struct {
	at   []string
	pool *importSettingPriorPool
}

// importSettingChangedLeavesWithPools lists, relative to the setting, the
// leaves of next that are new or changed against prior. A value is unchanged
// when it equals an imported value at the same place: map entries match the
// same key, and a list element matches any imported element of that list (so
// reordering, inserting or removing imported elements adds nothing). A map
// element of a list is not compared with the prior element at its index,
// which an insert, remove or reorder would shift; each of its leaves instead
// matches the same key of every imported element, as
// importSettingValueCarriesCredential does. So editing one field of a moved
// element (toggling enabled, renaming) leaves its other, imported fields
// unchanged. Removed entries are not listed.
func importSettingChangedLeavesWithPools(next, prior any) []importSettingChangedLeaf {
	var out []importSettingChangedLeaf
	var walk func(next any, pool *importSettingPriorPool, at []string)
	walk = func(next any, pool *importSettingPriorPool, at []string) {
		if pool.contains(next) {
			return
		}
		switch typed := next.(type) {
		case map[string]any:
			for key, item := range typed {
				walk(item, pool.field(key), append(slices.Clip(at), key))
			}
			return
		case []any:
			elements := pool.elements()
			for i, item := range typed {
				walk(item, elements, append(slices.Clip(at), fmt.Sprint(i)))
			}
			return
		}
		out = append(out, importSettingChangedLeaf{at: slices.Clone(at), pool: pool})
	}
	walk(next, &importSettingPriorPool{values: []any{prior}}, nil)
	return out
}

// importSettingProjection is a masking projection of the new tree, with the
// function that produced it so a probe tree can be projected the same way.
type importSettingProjection struct {
	tree    map[string]any
	project func(*dsl.Script) any
	// budget, shared by every projection of one request, bounds the probe
	// trees the credential post-check builds (nil: unbounded).
	budget *importSettingProbeBudget
}

// The credential post-check builds a probe tree per candidate leaf and
// projects it. These caps bound that work for one request whatever the shape
// of the submitted values; the editor changes one entry at a time, far below
// them.
// The byte cap charges each probe its whole section, so a config section
// larger than it would refuse even a one-field apply; the first
// importSettingMinProbes probes therefore count only against the probe cap.
const (
	importSettingMaxProbes     = 512
	importSettingMaxProbeBytes = 2 << 20
	importSettingMinProbes     = 8
)

// importSettingProbeBudget counts the probe trees one request builds, stops
// when the request ends, and caches the serialized section a probe starts
// from so it is encoded once per request.
type importSettingProbeBudget struct {
	ctx       context.Context
	probes    int
	bytes     int
	exhausted bool
	cancelled bool
	sections  map[string][]byte
}

func newImportSettingProbeBudget(ctx context.Context) *importSettingProbeBudget {
	if ctx == nil {
		ctx = context.Background()
	}
	return &importSettingProbeBudget{ctx: ctx, sections: map[string][]byte{}}
}

// stopped reports whether the post-check must stop: the request ended or
// the probe budget ran out.
func (b *importSettingProbeBudget) stopped() bool {
	if b == nil {
		return false
	}
	if !b.cancelled && b.ctx.Err() != nil {
		b.cancelled = true
	}
	return b.cancelled || b.exhausted
}

// charge books one probe of size bytes and reports whether it may run.
func (b *importSettingProbeBudget) charge(size int) bool {
	if b == nil {
		return true
	}
	if b.stopped() {
		return false
	}
	b.probes++
	b.bytes += size
	if b.probes > importSettingMaxProbes || (b.probes > importSettingMinProbes && b.bytes > importSettingMaxProbeBytes) {
		b.exhausted = true
		return false
	}
	return true
}

// importSettingProbeBase returns the serialized tree a probe for the leaf at
// full starts from. The masking projection reads only the section that holds
// an editable setting (it projects Config alone), so a probe carries just that
// section rather than the whole script with its actions.
func importSettingProbeBase(tree map[string]any, full []string, budget *importSettingProbeBudget) ([]byte, bool) {
	base := tree
	section := ""
	if len(full) > 1 && (full[0] == "config" || full[0] == "parameters") {
		section = full[0]
		base = map[string]any{section: tree[section]}
	}
	if budget != nil {
		if raw, ok := budget.sections[section]; ok {
			return raw, budget.charge(len(raw))
		}
	}
	raw, err := json.Marshal(base)
	if err != nil {
		return nil, false
	}
	if budget != nil {
		budget.sections[section] = raw
		return raw, budget.charge(len(raw))
	}
	return raw, true
}

// importSettingProbeScript is the script the probe base becomes with text at
// full.
func importSettingProbeScript(text string, full []string, tree map[string]any, projections []importSettingProjection) (*dsl.Script, bool) {
	var budget *importSettingProbeBudget
	if len(projections) > 0 {
		budget = projections[0].budget
	}
	raw, ok := importSettingProbeBase(tree, full, budget)
	if !ok {
		return nil, false
	}
	var probe map[string]any
	if decodeImportSettingJSON(raw, &probe) != nil || !importSettingReplaceLeaf(probe, full, text) {
		return nil, false
	}
	probeRaw, _ := json.Marshal(probe)
	var script dsl.Script
	if json.Unmarshal(probeRaw, &script) != nil {
		return nil, false
	}
	return &script, true
}

func importSettingProjectTree(script *dsl.Script, project func(*dsl.Script) any) map[string]any {
	raw, _ := json.Marshal(project(script))
	var tree map[string]any
	_ = decodeImportSettingJSON(raw, &tree)
	return tree
}

// importSettingChangedLeafDiffers reports whether, at any leaf next adds or
// changes against prior, the tree differs from one of its masking
// projections. path locates the setting in tree and the projections.
//
// A changed string leaf whose credential material all came from the imported
// values at its place (an imported proxy URL whose port changed but whose
// userinfo stayed) is script-sourced and passes, as long as the leaf with
// that inherited material taken out is left alone by every projection; any
// other material a projection hides stays refused.
func importSettingChangedLeafDiffers(next, prior any, path []string, tree map[string]any, projections ...importSettingProjection) bool {
	for _, leaf := range importSettingChangedLeavesWithPools(next, prior) {
		if len(projections) > 0 && projections[0].budget.stopped() {
			return true
		}
		full := append(slices.Clip(path), leaf.at...)
		want := importSettingValue(tree, full)
		differs := false
		for _, projection := range projections {
			if !reflect.DeepEqual(want, importSettingValue(projection.tree, full)) {
				differs = true
				break
			}
		}
		if differs && !importSettingLeafKeepsImportedMaterial(want, leaf.pool, full, tree, projections) {
			return true
		}
	}
	return false
}

// importSettingLeafKeepsImportedMaterial reports whether a changed string
// leaf carries only credential material already in its imported values. The
// material is either what the credential detector finds (the projections must
// then leave the leaf alone once that material is stripped), or what the
// masking projections hide: a part the detector does not count (a short
// token=ab, a percent-encoded name, a quoted value, svc:@ userinfo) is still
// script-sourced when every part the projections hide in the leaf is a part
// they hide in an imported value at the same place.
func importSettingLeafKeepsImportedMaterial(value any, pool *importSettingPriorPool, full []string, tree map[string]any, projections []importSettingProjection) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	if importSettingLeafKeepsDetectedMaterial(text, pool, full, tree, projections) ||
		importSettingLeafKeepsMaskedMaterial(text, nil, pool, full, tree, projections) {
		return true
	}
	// URL userinfo whose password (or lone part) is an exact portable
	// credential reference is not material, but the URL masker hides the
	// whole userinfo, or the whole value when the braces stop url.Parse. Judge
	// the leaf with that userinfo taken out, so https://svc:{{secret.P}}@host
	// passes on a masked URL setting as it does on one the masker leaves
	// alone, while any other part the projections hide is still checked.
	stripped, ok := importSettingStripReferenceUserinfo(text)
	if !ok {
		return false
	}
	projected, ok := importSettingProjectLeaf(stripped, full, tree, projections)
	if !ok {
		return false
	}
	untouched := true
	for _, value := range projected {
		if !reflect.DeepEqual(any(stripped), value) {
			untouched = false
			break
		}
	}
	return untouched ||
		importSettingLeafKeepsDetectedMaterial(stripped, pool, full, tree, projections) ||
		importSettingLeafKeepsMaskedMaterial(stripped, projected, pool, full, tree, projections)
}

// importSettingStripReferenceUserinfo takes the URL userinfo out of text when
// every userinfo in it is reference-only: a password that is an exact
// portable credential reference (raw or percent-encoded) beside any user
// name, or a lone part that is itself such a reference. It reports false when
// text has no userinfo, or any userinfo holds a literal password, an empty
// one (svc:@), or a lone literal part (https://TOKEN@host).
func importSettingStripReferenceUserinfo(text string) (string, bool) {
	found := false
	for _, token := range strings.Fields(text) {
		token = importSettingTrimToken(token)
		schemes := importSettingURLScheme.FindAllStringIndex(token, -1)
		if len(schemes) == 0 {
			if strings.HasPrefix(strings.ToLower(token), "mailto:") {
				continue
			}
			if _, password, hasPassword, ok := importSettingAuthorityUserinfo(token); ok && hasPassword {
				if !importSettingIsExactReference(password) {
					return text, false
				}
				found = true
			}
			continue
		}
		for _, loc := range schemes {
			user, password, hasPassword, ok := importSettingAuthorityUserinfo(token[loc[1]:])
			if !ok {
				continue
			}
			if hasPassword && !importSettingIsExactReference(password) || !hasPassword && !importSettingIsExactReference(user) {
				return text, false
			}
			found = true
		}
	}
	if !found {
		return text, false
	}
	stripped := importSettingSchemeUserinfo.ReplaceAllString(text, "$1")
	return importSettingSchemelessCreds.ReplaceAllString(stripped, "$1"), true
}

// importSettingProjectLeaf projects tree with text at full through each
// projection and returns the leaf each one produces, in order.
func importSettingProjectLeaf(text string, full []string, tree map[string]any, projections []importSettingProjection) ([]any, bool) {
	script, ok := importSettingProbeScript(text, full, tree, projections)
	if !ok {
		return nil, false
	}
	out := make([]any, 0, len(projections))
	for _, projection := range projections {
		out = append(out, importSettingValue(importSettingProjectTree(script, projection.project), full))
	}
	return out, true
}

// importSettingLeafKeepsMaskedMaterial reports whether every part the masking
// projections hide in text (the substrings each projection replaces with the
// mask) is also a part they hide in one of the imported string values at the
// same place, projected in the same tree. A projection that changes the leaf
// in any other way, or a leaf that already carries the mask, does not pass.
// projected, when set, holds each projection's leaf for text (a probe text
// that is not the tree's own leaf); otherwise the projection trees are read.
func importSettingLeafKeepsMaskedMaterial(text string, projected []any, pool *importSettingPriorPool, full []string, tree map[string]any, projections []importSettingProjection) bool {
	var hidden []string
	for i, projection := range projections {
		leaf := importSettingValue(projection.tree, full)
		if projected != nil {
			leaf = projected[i]
		}
		leafText, ok := leaf.(string)
		if !ok {
			return false
		}
		spans, ok := importSettingMaskedSpans(text, leafText)
		if !ok {
			return false
		}
		hidden = append(hidden, spans...)
	}
	if len(hidden) == 0 {
		return false
	}
	imported := map[string]struct{}{}
	seen := map[string]struct{}{}
	for _, prior := range pool.values {
		priorText, ok := prior.(string)
		if !ok {
			continue
		}
		if _, dup := seen[priorText]; dup {
			continue
		}
		seen[priorText] = struct{}{}
		script, ok := importSettingProbeScript(priorText, full, tree, projections)
		if !ok {
			if len(projections) > 0 && projections[0].budget.stopped() {
				return false
			}
			continue
		}
		for _, projection := range projections {
			projected, ok := importSettingValue(importSettingProjectTree(script, projection.project), full).(string)
			if !ok {
				continue
			}
			if spans, ok := importSettingMaskedSpans(priorText, projected); ok {
				for _, span := range spans {
					imported[span] = struct{}{}
				}
			}
		}
	}
	for _, span := range hidden {
		if _, ok := imported[span]; !ok {
			return false
		}
	}
	return true
}

// importSettingMaskedSpans lists the substrings of text that projected
// replaces with the mask, in order. It reports false when projected is not
// text with some substrings swapped for the mask, or when text itself holds
// the mask (its spans would be ambiguous).
func importSettingMaskedSpans(text, projected string) ([]string, bool) {
	if strings.Contains(text, scrub.Redacted) {
		return nil, false
	}
	pieces := strings.Split(projected, scrub.Redacted)
	if len(pieces) == 1 {
		return nil, projected == text
	}
	last := len(pieces) - 1
	if !strings.HasPrefix(text, pieces[0]) || !strings.HasSuffix(text, pieces[last]) || len(text)-len(pieces[last]) < len(pieces[0]) {
		return nil, false
	}
	pos, end := len(pieces[0]), len(text)-len(pieces[last])
	spans := make([]string, 0, last)
	for _, piece := range pieces[1:last] {
		if piece == "" {
			return nil, false
		}
		idx := strings.Index(text[pos:end], piece)
		if idx < 0 {
			return nil, false
		}
		spans = append(spans, text[pos:pos+idx])
		pos += idx + len(piece)
	}
	return append(spans, text[pos:end]), true
}

// importSettingLeafKeepsDetectedMaterial reports whether text carries
// credential material the detector finds, all of it already in its imported
// values, and whether the projections leave it alone once that material is
// stripped.
func importSettingLeafKeepsDetectedMaterial(text string, pool *importSettingPriorPool, full []string, tree map[string]any, projections []importSettingProjection) bool {
	fragments := importSettingTextCredentialFragments(text)
	if len(fragments) == 0 || !pool.fragments().covers(fragments) {
		return false
	}
	stripped := importSettingStripFragments(text, fragments)
	projected, ok := importSettingProjectLeaf(stripped, full, tree, projections)
	if !ok {
		return false
	}
	for _, value := range projected {
		if !reflect.DeepEqual(any(stripped), value) {
			return false
		}
	}
	return true
}

var (
	importSettingSchemeUserinfo  = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)[^/?#\s]*@`)
	importSettingSchemelessCreds = regexp.MustCompile(`(^|\s)[^\s/?#@:]*:[^\s/?#]*@`)
)

// importSettingKeptMaterialProbe stands in for an inherited credential pair
// value in the probe leaf. It is an exact {{secret.*}} reference, which the
// masking projections leave alone; an emptied value would not do, because the
// masker still projects a credential-named pair with no value
// (access_token=) as access_token=[REDACTED].
const importSettingKeptMaterialProbe = "{{secret.import_kept_material}}"

// importSettingStripFragments takes the given credential material out of
// text: all URL userinfo when a userinfo fragment is present, and the value
// of each credential pair, which is swapped for a neutral secret reference.
func importSettingStripFragments(text string, fragments importSettingFragments) string {
	stripUserinfo := false
	for _, fragment := range fragments {
		if fragment.userinfo {
			stripUserinfo = true
			continue
		}
		for _, quote := range []string{"", `"`, `'`} {
			text = strings.ReplaceAll(text, fragment.name+"="+quote+fragment.value+quote, fragment.name+"="+quote+importSettingKeptMaterialProbe+quote)
		}
	}
	if stripUserinfo {
		text = importSettingSchemeUserinfo.ReplaceAllString(text, "$1")
		text = importSettingSchemelessCreds.ReplaceAllString(text, "$1")
	}
	return text
}

// importSettingReplaceLeaf sets the leaf at path in tree, through maps and
// list indexes, and reports whether the path exists.
func importSettingReplaceLeaf(tree any, path []string, value any) bool {
	if len(path) == 0 {
		return false
	}
	switch typed := tree.(type) {
	case map[string]any:
		if len(path) == 1 {
			if _, ok := typed[path[0]]; !ok {
				return false
			}
			typed[path[0]] = value
			return true
		}
		return importSettingReplaceLeaf(typed[path[0]], path[1:], value)
	case []any:
		var i int
		if _, err := fmt.Sscan(path[0], &i); err != nil || i < 0 || i >= len(typed) {
			return false
		}
		if len(path) == 1 {
			typed[i] = value
			return true
		}
		return importSettingReplaceLeaf(typed[i], path[1:], value)
	}
	return false
}

// importSettingOverwritesProtectedValue reports whether next, saved over
// prior at path in tree, overwrites a value that one of the masking
// projections hides. Map entries are compared by key against the prior tree.
//
// A list element has no stable identity: a value at index i need not replace
// the prior element at index i, because inserting, removing or reordering
// elements shifts every index after it. So a new or changed list element is
// never compared with whatever prior element shares its index (an unchanged
// imported element moved by an insert would then read as overwritten). Only
// the masking placeholder is refused there, since an element carrying it would
// write the mask over the credential it hid. The value the element itself
// adds is checked after the change, against the projections of the new tree.
func importSettingOverwritesProtectedValue(next, prior any, path []string, tree map[string]any, projections ...map[string]any) bool {
	var walk func(next, prior any, at []string) bool
	walk = func(next, prior any, at []string) bool {
		if reflect.DeepEqual(next, prior) {
			return false
		}
		switch typed := next.(type) {
		case map[string]any:
			priorMap, _ := prior.(map[string]any)
			for key, item := range typed {
				if walk(item, priorMap[key], append(slices.Clip(at), key)) {
					return true
				}
			}
			return false
		case []any:
			if priorList, ok := prior.([]any); ok || prior == nil {
				pool := &importSettingPriorPool{values: priorList}
				full := append(slices.Clip(path), at...)
				withheld := importSettingProjectionsWithhold(tree, full, projections)
				imported := importSettingMaskPlaceholderCount(prior)
				for _, item := range typed {
					if pool.contains(item) {
						continue
					}
					if count := importSettingMaskPlaceholderCount(item); count > 0 && (withheld || count > imported) {
						return true
					}
				}
				return false
			}
		}
		full := append(slices.Clip(path), at...)
		// A changed value that is withheld by a projection overwrites a
		// protected value.
		if importSettingProjectionsWithhold(tree, full, projections) {
			return true
		}
		// The masking placeholder would write the mask over the value it hid
		// when it adds a placeholder the imported value did not carry. An
		// imported value that itself carries a literal placeholder (a
		// pre-sanitized HAR or LR export) is script-sourced and stays editable
		// as long as the edit adds none.
		return importSettingMaskPlaceholderCount(next) > importSettingMaskPlaceholderCount(prior)
	}
	return walk(next, prior, nil)
}

// importSettingProjectionsWithhold reports whether any projection differs
// from tree at full, that is, withholds the value there.
func importSettingProjectionsWithhold(tree map[string]any, full []string, projections []map[string]any) bool {
	want := importSettingValue(tree, full)
	for _, projection := range projections {
		if !reflect.DeepEqual(want, importSettingValue(projection, full)) {
			return true
		}
	}
	return false
}

// importSettingMaskPlaceholderCount counts the masking placeholders, the form a
// protected value is displayed as, across the string leaves of v.
func importSettingMaskPlaceholderCount(v any) int {
	switch typed := v.(type) {
	case string:
		return strings.Count(typed, credential.Redacted)
	case []any:
		total := 0
		for _, item := range typed {
			total += importSettingMaskPlaceholderCount(item)
		}
		return total
	case map[string]any:
		total := 0
		for _, item := range typed {
			total += importSettingMaskPlaceholderCount(item)
		}
		return total
	}
	return 0
}

func isPortableCredentialReference(s string) bool {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "{{") || !strings.HasSuffix(trimmed, "}}") {
		return false
	}
	probe, err := scriptdisclosure.Project(&dsl.Script{Config: dsl.ScriptConfig{HTTP: dsl.HTTPConfig{Auth: dsl.AuthConfig{Password: s}}}})
	return err == nil && probe != nil && probe.Config.HTTP.Auth.Password == s
}

// importSettingCredentialAssignment matches name=value pairs inside free text:
// JAAS options (password="..."), connection strings (SharedAccessKey=...;) and
// DSN keywords (password=...).
var importSettingCredentialAssignment = regexp.MustCompile(`([A-Za-z0-9_.\-]+)\s*=\s*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|([^\s;,&"']+))`)

// importSettingURLScheme locates a URL scheme separator anywhere in a token,
// so a quoted or assigned URL (url="https://...") is still found.
var importSettingURLScheme = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://`)

// importSettingValueCarriesCredential reports whether a typed import setting
// value embeds credential material in a string leaf that is new relative to
// the current (imported) value: URL userinfo, a credential-named or Azure SAS
// signature (sig) query parameter or assignment, or a credential-named inline
// assignment. Map leaves compare by key; list elements compare against every
// imported element, and a map element's leaf against the same key of every
// imported map element, so reordering, inserting or removing elements does
// not re-inspect an unchanged imported value. Unchanged leaves are
// script-sourced and never secrets. Only exact portable references accepted
// by isPortableCredentialReference ({{secret.NAME}}) are exempt.
//
// Each value is matched against the imported values through a hashed index
// built once per level, and each distinct string is scanned at most once, so
// the work stays linear in the request and imported sizes.
func importSettingValueCarriesCredential(value, current any) bool {
	return importSettingCredentialCheck{scanned: map[string]importSettingFragments{}}.carries(value, &importSettingPriorPool{values: []any{current}})
}

type importSettingCredentialCheck struct {
	scanned map[string]importSettingFragments
}

func (c importSettingCredentialCheck) carries(value any, pool *importSettingPriorPool) bool {
	if value == nil || pool.contains(value) {
		return false
	}
	switch typed := value.(type) {
	case string:
		found, ok := c.scanned[typed]
		if !ok {
			found = importSettingTextCredentialFragments(typed)
			c.scanned[typed] = found
		}
		// Credential material already in an imported value at this place is
		// script-sourced: editing the host or port of an imported proxy URL
		// that keeps its userinfo, or of a base URL that keeps its sig=
		// parameter, adds nothing. Only added or changed material counts.
		return !pool.fragments().covers(found)
	case []any:
		elements := pool.elements()
		for _, item := range typed {
			if c.carries(item, elements) {
				return true
			}
		}
	case map[string]any:
		for key, item := range typed {
			if c.carries(item, pool.field(key)) {
				return true
			}
		}
	}
	return false
}

// importSettingPriorPool holds the imported values a new value at one place
// may equal. Its index and child pools are built lazily, once.
type importSettingPriorPool struct {
	values    []any
	index     map[string]struct{}
	children  *importSettingPriorPool
	fields    map[string]*importSettingPriorPool
	material  importSettingFragments
	collected bool
}

// fragments collects the credential material of every imported string in p.
func (p *importSettingPriorPool) fragments() importSettingFragments {
	if !p.collected {
		p.collected = true
		p.material = importSettingFragments{}
		for _, prior := range p.values {
			if text, ok := prior.(string); ok {
				for key, fragment := range importSettingTextCredentialFragments(text) {
					p.material[key] = fragment
				}
			}
		}
	}
	return p.material
}

func importSettingCanonical(v any) (string, bool) {
	raw, err := json.Marshal(v)
	return string(raw), err == nil
}

func (p *importSettingPriorPool) contains(v any) bool {
	if len(p.values) == 0 {
		return false
	}
	if p.index == nil {
		p.index = make(map[string]struct{}, len(p.values))
		for _, prior := range p.values {
			if key, ok := importSettingCanonical(prior); ok {
				p.index[key] = struct{}{}
			}
		}
	}
	key, ok := importSettingCanonical(v)
	if !ok {
		return false
	}
	_, found := p.index[key]
	return found
}

// elements pools the elements of every imported list in p.
func (p *importSettingPriorPool) elements() *importSettingPriorPool {
	if p.children == nil {
		p.children = &importSettingPriorPool{}
		for _, prior := range p.values {
			if list, ok := prior.([]any); ok {
				p.children.values = append(p.children.values, list...)
			}
		}
	}
	return p.children
}

// field pools the value under key of every imported map in p.
func (p *importSettingPriorPool) field(key string) *importSettingPriorPool {
	if child, ok := p.fields[key]; ok {
		return child
	}
	if p.fields == nil {
		p.fields = map[string]*importSettingPriorPool{}
	}
	child := &importSettingPriorPool{}
	for _, prior := range p.values {
		if m, ok := prior.(map[string]any); ok {
			if v, present := m[key]; present {
				child.values = append(child.values, v)
			}
		}
	}
	p.fields[key] = child
	return child
}

// importSettingTextCarriesCredential inspects free text without relying on a
// URL parser, so malformed URLs and scheme-less authorities
// (user:pass@host, DSNs) are still checked.
func importSettingTextCarriesCredential(text string) bool {
	return len(importSettingTextCredentialFragments(text)) > 0
}

// importSettingFragment is one piece of credential material found in text: a
// literal userinfo password or lone userinfo part, or the value of a
// credential-named or sig assignment or query parameter.
type importSettingFragment struct {
	userinfo bool
	name     string
	value    string
}

// importSettingFragments keys each fragment by its kind, case-folded name and
// exact value, so the same material in an edited string matches.
type importSettingFragments map[string]importSettingFragment

func (f importSettingFragments) add(fragment importSettingFragment) {
	kind := "pair"
	if fragment.userinfo {
		kind = "userinfo"
	}
	f[kind+"\x00"+strings.ToLower(fragment.name)+"\x00"+fragment.value] = fragment
}

// covers reports whether every fragment of next is also in f.
func (f importSettingFragments) covers(next importSettingFragments) bool {
	for key := range next {
		if _, ok := f[key]; !ok {
			return false
		}
	}
	return true
}

// importSettingTextCredentialFragments lists the credential material in free
// text; text that carries none returns an empty set.
func importSettingTextCredentialFragments(text string) importSettingFragments {
	out := importSettingFragments{}
	for _, token := range strings.Fields(text) {
		if part, ok := importSettingTokenUserinfoMaterial(importSettingTrimToken(token)); ok {
			for _, p := range part {
				out.add(importSettingFragment{userinfo: true, value: p})
			}
		}
	}
	for _, match := range importSettingCredentialAssignment.FindAllStringSubmatch(text, -1) {
		if value := match[2] + match[3] + match[4]; importSettingAssignmentIsCredential(match[1], value) {
			out.add(importSettingFragment{name: match[1], value: value})
		}
	}
	importSettingNestedCredentialPairs(text, out)
	return out
}

func importSettingAssignmentIsCredential(name, value string) bool {
	return strings.EqualFold(name, "sig") && importSettingCredentialMaterial(name, value) || importSettingCredentialPair(name, value)
}

// importSettingNestedCredentialPairs adds to out the name=value pairs an
// unquoted assignment value would otherwise swallow (a=b?sig=...,
// next=https://h/c?sig=..., url=...?api_key=...). The text is split into
// segments at whitespace, quotes and the query, fragment and parameter
// delimiters, and every '=' in a segment starts a pair whose name is the run
// of name characters before it and whose value is the rest of the segment.
func importSettingNestedCredentialPairs(text string, out importSettingFragments) {
	segments := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '?', '#', '&', ';', ',', '"', '\'', ' ', '\t', '\n', '\r', '\v', '\f':
			return true
		}
		return false
	})
	for _, segment := range segments {
		for i := 0; i < len(segment); i++ {
			if segment[i] != '=' {
				continue
			}
			nameStart := i
			for nameStart > 0 && importSettingNameByte(segment[nameStart-1]) {
				nameStart--
			}
			name := segment[nameStart:i]
			if name == "" || !strings.EqualFold(name, "sig") && !credential.SensitiveName(name) {
				continue
			}
			if value := importSettingTrimToken(segment[i+1:]); importSettingAssignmentIsCredential(name, value) {
				out.add(importSettingFragment{name: name, value: value})
			}
		}
	}
}

func importSettingNameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '.' || b == '-'
}

// importSettingTokenUserinfoMaterial returns the literal userinfo material in
// a token: each literal password, or lone userinfo part, it carries. After a
// scheme (https://...) a literal password, or a lone user part, counts;
// without one only a user:password@ form counts, so a bare email address or
// image digest does not.
func importSettingTokenUserinfoMaterial(token string) ([]string, bool) {
	schemes := importSettingURLScheme.FindAllStringIndex(token, -1)
	if len(schemes) == 0 {
		if strings.HasPrefix(strings.ToLower(token), "mailto:") {
			return nil, false
		}
		_, password, hasPassword, ok := importSettingAuthorityUserinfo(token)
		if ok && hasPassword && importSettingUserinfoPartIsMaterial(password) {
			return []string{password}, true
		}
		return nil, false
	}
	var material []string
	for _, loc := range schemes {
		user, password, hasPassword, ok := importSettingAuthorityUserinfo(token[loc[1]:])
		if !ok {
			continue
		}
		// A user name beside a password is not secret; a lone userinfo part
		// (https://TOKEN@host) is the credential itself.
		if hasPassword && importSettingUserinfoPartIsMaterial(password) {
			material = append(material, password)
		} else if !hasPassword && importSettingUserinfoPartIsMaterial(user) {
			material = append(material, user)
		}
	}
	return material, len(material) > 0
}

// importSettingAuthorityUserinfo splits the userinfo of the authority that
// starts rest. The authority ends at the first '/', '?' or '#'; userinfo is
// everything before its last '@'.
func importSettingAuthorityUserinfo(rest string) (user, password string, hasPassword, ok bool) {
	authority := rest
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	at := strings.LastIndex(authority, "@")
	if at <= 0 {
		return "", "", false, false
	}
	userinfo := authority[:at]
	user, password, hasPassword = strings.Cut(userinfo, ":")
	return user, password, hasPassword, true
}

// importSettingUserinfoPartIsMaterial reports whether a userinfo part is
// literal material: non-empty and not an exact portable reference, raw or
// percent-decoded.
func importSettingUserinfoPartIsMaterial(part string) bool {
	if part == "" {
		return false
	}
	return !importSettingIsExactReference(part)
}

// importSettingIsExactReference accepts only the exact portable credential
// reference grammar, checking the raw text and, when it decodes, its
// percent-decoded form (a browser may have encoded the braces).
func importSettingIsExactReference(value string) bool {
	if isPortableCredentialReference(value) {
		return true
	}
	if decoded, err := url.PathUnescape(value); err == nil && decoded != value {
		return isPortableCredentialReference(decoded)
	}
	return false
}

// importSettingTrimToken strips surrounding quotes and punctuation from a
// free-text token, and only unbalanced braces, so a trailing {{secret.X}}
// reference stays whole.
func importSettingTrimToken(token string) string {
	token = strings.Trim(token, `"'(),;[]`)
	open, closing := strings.Count(token, "{"), strings.Count(token, "}")
	for closing > open && strings.HasSuffix(token, "}") {
		token = token[:len(token)-1]
		closing--
	}
	for open > closing && strings.HasPrefix(token, "{") {
		token = token[1:]
		open--
	}
	return strings.Trim(token, `"'(),;[]`)
}

// importSettingCredentialMaterial reports whether a value under a name already
// known to carry a credential is literal material rather than empty or an
// exact portable reference.
func importSettingCredentialMaterial(name, value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || importSettingIsExactReference(trimmed) {
		return false
	}
	return credential.MatchableNamedValue(name, trimmed)
}

func importSettingCredentialPair(name, value string) bool {
	return credential.SensitiveName(name) && !credential.NonCredentialName(name) && importSettingCredentialMaterial(name, value)
}

func importSettingFieldFromCatalogMeta(meta dsl.ConfigFieldMeta, category string) importSettingField {
	fieldType := meta.Type
	switch meta.Type {
	case "string":
		fieldType = "text"
	case "int", "float":
		if isSignedConfigCatalogField(meta.Path) {
			fieldType = "signed"
		} else {
			fieldType = "number"
		}
	case "string_list":
		fieldType = "lines"
	}
	field := importSettingField{
		Category: category,
		Group:    meta.Group,
		Subgroup: meta.Subgroup,
		Path:     meta.Path,
		Label:    meta.Label,
		Type:     fieldType,
		Unit:     meta.Unit,
		Options:  servedImportSettingOptions(meta.Options),
		Secret:   meta.Secret,
	}
	applyCatalogValueMetadata(&field, meta)
	return field
}

// applyCatalogValueMetadata copies the catalog's value metadata onto a served
// import field, so a client builds the same form the POST enforces.
func applyCatalogValueMetadata(field *importSettingField, meta dsl.ConfigFieldMeta) {
	// The review rows sit under their subgroup, so they take the catalog's
	// short label where it declares one.
	field.Label = meta.Label
	if meta.ShortLabel != "" {
		field.Label = meta.ShortLabel
	}
	field.Description = meta.Description
	field.Integer = meta.Type == dsl.ConfigFieldTypeInt
	field.Min, field.Max = cloneFloatBound(meta.Min), cloneFloatBound(meta.Max)
	field.ExclusiveMin, field.ExclusiveMax = meta.ExclusiveMin, meta.ExclusiveMax
	field.TriState = meta.TriState
	field.Nullable = meta.Nullable
	field.ClearOnly = meta.ClearOnly
	field.Protocols = append([]string(nil), meta.Protocols...)
	field.Default = meta.Default
}

func cloneFloatBound(bound *float64) *float64 {
	if bound == nil {
		return nil
	}
	value := *bound
	return &value
}

// servedImportSettingOptions drops the catalog's blank (unset) select entry:
// the editor renders its own Default entry and the POST accepts "" anyway.
func servedImportSettingOptions(options []string) []string {
	var out []string
	for _, option := range options {
		if option != "" {
			out = append(out, option)
		}
	}
	return out
}

func isSignedConfigCatalogField(path string) bool {
	switch path {
	case "config.pacing.seed",
		"config.http.max_redirects",
		"config.browser.geolocation.latitude",
		"config.browser.geolocation.longitude":
		return true
	default:
		return false
	}
}

func defaultImportCategoryForCatalogMeta(meta dsl.ConfigFieldMeta) string {
	switch {
	case meta.Path == "config.base_url":
		// The review files the script's target under Target & identity, the
		// category the dashboard's offline field list gives it.
		return "Target & identity"
	case strings.HasPrefix(meta.Path, "config.soap."):
		return "SOAP"
	case strings.HasPrefix(meta.Path, "config.web_runtime."):
		return "HTTP"
	case strings.HasPrefix(meta.Path, "config.http.proxy."):
		return "Proxy"
	case strings.HasPrefix(meta.Path, "config.http."):
		return "HTTP"
	case strings.HasPrefix(meta.Path, "config.run_logic."):
		return "Run logic"
	case strings.HasPrefix(meta.Path, "config.pacing."):
		return "Pacing"
	case strings.HasPrefix(meta.Path, "config.think_time."):
		return "Think time"
	case strings.HasPrefix(meta.Path, "config.log."):
		return "Logging"
	case strings.HasPrefix(meta.Path, "config.error_handling.") || strings.HasPrefix(meta.Path, "config.transaction_granularity."):
		return "Error handling"
	case strings.HasPrefix(meta.Path, "config.results.") || strings.HasPrefix(meta.Path, "config.replay_diagnostics.") || strings.HasPrefix(meta.Path, "config.observability."):
		return "Diagnostics"
	case strings.HasPrefix(meta.Path, "config.browser_emulation."):
		return "Browser emulation"
	case strings.HasPrefix(meta.Path, "config.browser."):
		return "Browser"
	case strings.HasPrefix(meta.Path, "config.websocket."):
		return "WebSocket"
	case strings.HasPrefix(meta.Path, "config.kafka."):
		return "Kafka"
	case strings.HasPrefix(meta.Path, "config.jms."):
		return "JMS"
	case strings.HasPrefix(meta.Path, "config.eventhubs."):
		return "Event Hubs"
	case strings.HasPrefix(meta.Path, "config.grpc."):
		return "gRPC"
	case strings.HasPrefix(meta.Path, "config.database."):
		return "Database"
	case strings.HasPrefix(meta.Path, "config.network."):
		return "Network"
	case strings.HasPrefix(meta.Path, "config.appium."):
		return "Appium"
	case strings.HasPrefix(meta.Path, "config.java_vuser."):
		return "Java VUser"
	case strings.HasPrefix(meta.Path, "config.java_http."):
		return "Java HTTP"
	case strings.HasPrefix(meta.Path, "config.sapgui."):
		return "SAP GUI"
	case strings.HasPrefix(meta.Path, "config.native_services."):
		return "Native services"
	default:
		// A family without its own name files under the group's label, never
		// the raw group id.
		for _, group := range dsl.ConfigGroups() {
			if group.ID == meta.Group {
				return group.Label
			}
		}
		return meta.Group
	}
}

// importSettingValuesEqual reports whether a decoded change value equals the
// draft's current value at the same path.
func importSettingValuesEqual(value, current any) bool {
	return reflect.DeepEqual(value, current)
}

// importSettingZeroValue reports whether a decoded value is the JSON zero of
// its type (null, false, 0 or ""), which the DSL omits from a stored draft.
func importSettingZeroValue(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case bool:
		return !v
	case string:
		return v == ""
	case json.Number:
		n, err := v.Float64()
		return err == nil && n == 0
	}
	return false
}

func importCatalogFieldMatchesCategory(meta dsl.ConfigFieldMeta, category string) bool {
	if category == "" || category == "all" || category == "config" {
		return true
	}
	if category == meta.Group || category == meta.Subgroup || category == meta.Group+":"+meta.Subgroup {
		return true
	}
	defaultCat := defaultImportCategoryForCatalogMeta(meta)
	if strings.EqualFold(category, defaultCat) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "http", "internet_protocol:preferences":
		return strings.HasPrefix(meta.Path, "config.http.") || strings.HasPrefix(meta.Path, "config.web_runtime.") || meta.Path == "config.base_url"
	case "soap":
		return strings.HasPrefix(meta.Path, "config.soap.")
	case "web_runtime", "web runtime", "internet_protocol:download_filters", "internet_protocol:content_check":
		return strings.HasPrefix(meta.Path, "config.web_runtime.")
	case "tls", "http_tls":
		return strings.HasPrefix(meta.Path, "config.http.tls.")
	case "proxy", "http_proxy", "internet_protocol:proxy":
		return strings.HasPrefix(meta.Path, "config.http.proxy.") || meta.Path == "config.http.proxy_mode"
	case "auth", "http_auth":
		return strings.HasPrefix(meta.Path, "config.http.auth.")
	case "quic", "http_quic":
		return strings.HasPrefix(meta.Path, "config.http.quic.")
	case "base_url", "target", "target_identity":
		return meta.Path == "config.base_url" || meta.Group == dsl.ConfigGroupTargetIdentity
	case "run_logic", "run logic":
		return strings.HasPrefix(meta.Path, "config.run_logic.")
	case "pacing":
		return strings.HasPrefix(meta.Path, "config.pacing.")
	case "think_time", "think time":
		return strings.HasPrefix(meta.Path, "config.think_time.") || meta.Group == dsl.ConfigGroupThinkTime
	case "log", "logging":
		return strings.HasPrefix(meta.Path, "config.log.")
	case "error_handling", "error handling", "miscellaneous":
		return strings.HasPrefix(meta.Path, "config.error_handling.") || strings.HasPrefix(meta.Path, "config.transaction_granularity.")
	case "diagnostics":
		return strings.HasPrefix(meta.Path, "config.results.") || strings.HasPrefix(meta.Path, "config.replay_diagnostics.") || strings.HasPrefix(meta.Path, "config.observability.")
	case "browser_emulation", "browser emulation":
		return strings.HasPrefix(meta.Path, "config.browser_emulation.") || strings.HasPrefix(meta.Path, "config.browser.")
	case "browser":
		return strings.HasPrefix(meta.Path, "config.browser.") || strings.HasPrefix(meta.Path, "config.browser_emulation.")
	}
	return false
}
func importSettingValue(v any, path []string) any {
	if len(path) == 0 {
		return v
	}
	if m, ok := v.(map[string]any); ok {
		return importSettingValue(m[path[0]], path[1:])
	}
	if a, ok := v.([]any); ok {
		var i int
		if _, err := fmt.Sscan(path[0], &i); err == nil && i >= 0 && i < len(a) {
			return importSettingValue(a[i], path[1:])
		}
	}
	return nil
}
func setImportSettingValue(v any, path []string, value any) {
	if a, ok := v.([]any); ok {
		var i int
		_, _ = fmt.Sscan(path[0], &i)
		setImportSettingValue(a[i], path[1:], value)
		return
	}
	m := v.(map[string]any)
	if len(path) == 1 {
		if value == nil {
			delete(m, path[0])
		} else {
			m[path[0]] = value
		}
		return
	}
	if m[path[0]] == nil {
		if value == nil {
			return
		}
		m[path[0]] = map[string]any{}
	}
	setImportSettingValue(m[path[0]], path[1:], value)
	if sub, ok := m[path[0]].(map[string]any); ok && len(sub) == 0 {
		delete(m, path[0])
	}
}

// importParameterSettingFields is derived from the parameter catalog: every
// field outside the identity and source_owned groups is editable in review.
var importParameterSettingFields = importParameterSettingFieldsFromCatalog()

// importNonNegativeParameterFields keep the "number" (>= 0) wire type.
var importNonNegativeParameterFields = map[string]bool{"start_row": true, "block_size": true, "length": true, "pad_width": true}

func importParameterSettingFieldsFromCatalog() map[string]importSettingField {
	fields := map[string]importSettingField{}
	for _, meta := range dsl.ParameterCatalog().Fields {
		if meta.Group == dsl.ParameterGroupIdentity || meta.Group == dsl.ParameterGroupSourceOwned {
			continue
		}
		field := importSettingField{}
		switch meta.Kind {
		case dsl.ParameterFieldKindEnum:
			field.Type, field.Options = "select", meta.Options
		case dsl.ParameterFieldKindBool:
			field.Type = "boolean"
		case dsl.ParameterFieldKindStringList:
			field.Type = "lines"
		case dsl.ParameterFieldKindInt, dsl.ParameterFieldKindOptionalInt64:
			field.Type = "signed"
			if importNonNegativeParameterFields[meta.Name] {
				field.Type = "number"
			}
		default: // string, reference
			field.Type = "text"
		}
		fields[meta.Name] = field
	}
	return fields
}
