package api

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"

	"github.com/jasonczech/apexload/pkg/convert/requestimport"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/fileasset"
)

func importDraftFileAssetProjectID(trusted, submitted *dsl.Script, fallbackProjectID string) (string, error) {
	trustedProject := ""
	submittedProject := ""
	if trusted != nil {
		trustedProject = strings.TrimSpace(trusted.ProjectID)
	}
	if submitted != nil {
		submittedProject = strings.TrimSpace(submitted.ProjectID)
	}
	if trustedProject != "" && submittedProject != "" &&
		normalizeProjectID(trustedProject) != normalizeProjectID(submittedProject) {
		return "", errImportDraftAttestationInvalid
	}
	return normalizeProjectID(firstNonEmpty(trustedProject, strings.TrimSpace(fallbackProjectID), submittedProject)), nil
}

func (s *Server) validateImportFileAssetStorageRef(projectID, storageRef string) error {
	trimmed := strings.TrimSpace(storageRef)
	if trimmed == "" {
		return errImportDraftAttestationInvalid
	}
	if _, err := fileasset.ValidateStorageRefForProject(trimmed, projectID); err != nil {
		return err
	}
	if parsed, err := url.Parse(trimmed); err == nil && strings.EqualFold(parsed.Scheme, "asset") {
		if s == nil {
			return errImportDraftAttestationInvalid
		}
		rc, openErr := s.openImportAssetStorageRef(trimmed, fileasset.MaxBytes)
		if openErr != nil {
			return openErr
		}
		return rc.Close()
	}
	return nil
}

func scriptHasPlaceholderImportFileDataSource(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	for _, baseDS := range script.DataSources {
		if strings.EqualFold(strings.TrimSpace(baseDS.Type), "file") &&
			strings.TrimSpace(baseDS.Path) == "" &&
			strings.TrimSpace(baseDS.StorageRef) == "" &&
			(strings.TrimSpace(baseDS.InlineData) == "" || requestimport.IsImportFilePlaceholder(baseDS.InlineData)) {
			return true
		}
	}
	return false
}

// prepareImportDraftFileAssetAttestation authorizes only newly uploaded
// project-owned file asset bindings in place of placeholder file data sources
// and returns a copy matching trusted.DataSources so credential and structure
// digests stay verifiable against the server baseline.
func (s *Server) prepareImportDraftFileAssetAttestation(
	submitted, trusted *dsl.Script,
	fallbackProjectID ...string,
) (*dsl.Script, map[int]dsl.DataSource, error) {
	if submitted == nil || trusted == nil {
		return submitted, nil, nil
	}
	if len(submitted.DataSources) != len(trusted.DataSources) {
		if scriptHasPlaceholderImportFileDataSource(trusted) {
			return nil, nil, errImportDraftAttestationInvalid
		}
		return submitted, nil, nil
	}
	fallback := ""
	if len(fallbackProjectID) > 0 {
		fallback = fallbackProjectID[0]
	}
	var projectID string
	var bound map[int]dsl.DataSource
	for i := range trusted.DataSources {
		baseDS := trusted.DataSources[i]
		subDS := submitted.DataSources[i]
		if reflect.DeepEqual(subDS, baseDS) {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(baseDS.Type), "file") ||
			strings.TrimSpace(baseDS.Path) != "" ||
			strings.TrimSpace(baseDS.StorageRef) != "" ||
			(strings.TrimSpace(baseDS.InlineData) != "" && !requestimport.IsImportFilePlaceholder(baseDS.InlineData)) {
			return nil, nil, errImportDraftAttestationInvalid
		}
		if !strings.EqualFold(strings.TrimSpace(subDS.Type), "file") ||
			subDS.Name != baseDS.Name ||
			strings.TrimSpace(subDS.Path) != "" ||
			strings.TrimSpace(subDS.StagedAsset) != "" ||
			subDS.StagedAsset != baseDS.StagedAsset ||
			strings.TrimSpace(subDS.InlineData) != "" ||
			strings.TrimSpace(subDS.Encoding) != "" ||
			strings.TrimSpace(subDS.StorageRef) == "" ||
			subDS.Delimiter != baseDS.Delimiter ||
			subDS.FirstRowHeader != baseDS.FirstRowHeader ||
			!reflect.DeepEqual(subDS.Columns, baseDS.Columns) ||
			!reflect.DeepEqual(subDS.Fields, baseDS.Fields) {
			return nil, nil, errImportDraftAttestationInvalid
		}
		baseStrategy := strings.TrimSpace(baseDS.Strategy)
		subStrategy := strings.TrimSpace(subDS.Strategy)
		if subStrategy != baseStrategy && !(baseStrategy == "" && strings.EqualFold(subStrategy, "sequential")) {
			return nil, nil, errImportDraftAttestationInvalid
		}
		if projectID == "" {
			resolvedProject, err := importDraftFileAssetProjectID(trusted, submitted, fallback)
			if err != nil {
				return nil, nil, err
			}
			projectID = resolvedProject
		}
		if err := s.validateImportFileAssetStorageRef(projectID, subDS.StorageRef); err != nil {
			return nil, nil, errImportDraftAttestationInvalid
		}
		if bound == nil {
			bound = make(map[int]dsl.DataSource)
		}
		nextDS := baseDS
		nextDS.Type = "file"
		nextDS.FileName = subDS.FileName
		nextDS.ContentType = subDS.ContentType
		nextDS.StorageRef = strings.TrimSpace(subDS.StorageRef)
		nextDS.InlineData = ""
		nextDS.Encoding = ""
		nextDS.Strategy = subDS.Strategy
		bound[i] = nextDS
	}
	if len(bound) == 0 {
		return submitted, nil, nil
	}
	candidate := cloneScriptDefinition(submitted)
	if candidate == nil {
		return nil, nil, errImportDraftAttestationInvalid
	}
	for i := range bound {
		candidate.DataSources[i] = trusted.DataSources[i]
	}
	return candidate, bound, nil
}

func applyBoundImportFileDataSources(target *dsl.Script, bound map[int]dsl.DataSource) {
	if target == nil || len(bound) == 0 {
		return
	}
	for i, ds := range bound {
		if i >= 0 && i < len(target.DataSources) {
			target.DataSources[i] = ds
		}
	}
}

func (s *Server) applyVerifiedImportFileAssetBindings(
	trusted, submitted *dsl.Script,
	fallbackProjectID ...string,
) error {
	if trusted == nil || submitted == nil {
		return nil
	}
	_, bound, err := s.prepareImportDraftFileAssetAttestation(submitted, trusted, fallbackProjectID...)
	if err != nil {
		return fmt.Errorf("file asset bindings are invalid: %w", err)
	}
	applyBoundImportFileDataSources(trusted, bound)
	return nil
}

func scriptHasBoundImportFileAsset(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	for _, ds := range script.DataSources {
		if strings.EqualFold(strings.TrimSpace(ds.Type), "file") &&
			(strings.TrimSpace(ds.StorageRef) != "" || strings.TrimSpace(ds.Path) != "") {
			return true
		}
	}
	return false
}

func refreshImportReplayPreflightAfterFileBinding(s *Server, script, prior *dsl.Script, sourceProfile, projectID string) {
	if s == nil || s.runner == nil || script == nil || !scriptHasBoundImportFileAsset(script) || preservedReplayPreflight(prior) == nil {
		return
	}
	attachImportReplayPreflight(
		script,
		sourceProfile,
		repairReplayPreflight(script, prior, s.runner.secretResolverForProject(projectID)),
	)
}
