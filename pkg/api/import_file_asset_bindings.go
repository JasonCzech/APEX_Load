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

func isTrustedImportPlaceholderFileDataSource(ds dsl.DataSource) bool {
	return strings.EqualFold(strings.TrimSpace(ds.Type), "file") &&
		strings.TrimSpace(ds.Path) == "" &&
		strings.TrimSpace(ds.StorageRef) == "" &&
		(strings.TrimSpace(ds.InlineData) == "" || requestimport.IsImportFilePlaceholder(ds.InlineData))
}

func scriptHasPlaceholderImportFileDataSource(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	for _, baseDS := range script.DataSources {
		if isTrustedImportPlaceholderFileDataSource(baseDS) {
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
	if submitted == nil || trusted == nil || len(submitted.DataSources) == 0 {
		return submitted, nil, nil
	}
	placeholdersByKey := make(map[string]int, len(trusted.DataSources))
	for i, baseDS := range trusted.DataSources {
		if !isTrustedImportPlaceholderFileDataSource(baseDS) {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(baseDS.Name))
		if key == "" {
			continue
		}
		if _, dup := placeholdersByKey[key]; dup {
			return nil, nil, errImportDraftAttestationInvalid
		}
		placeholdersByKey[key] = i
	}
	if len(placeholdersByKey) == 0 {
		return submitted, nil, nil
	}
	subCountByPlaceholderKey := make(map[string]int, len(placeholdersByKey))
	for _, subDS := range submitted.DataSources {
		key := strings.ToLower(strings.TrimSpace(subDS.Name))
		if _, isPlaceholder := placeholdersByKey[key]; isPlaceholder {
			subCountByPlaceholderKey[key]++
		}
	}
	fallback := ""
	if len(fallbackProjectID) > 0 {
		fallback = fallbackProjectID[0]
	}
	var projectID string
	var bound map[int]dsl.DataSource
	var swapIndices map[int]int
	for subIdx, subDS := range submitted.DataSources {
		key := strings.ToLower(strings.TrimSpace(subDS.Name))
		trustedIdx, isPlaceholder := placeholdersByKey[key]
		if !isPlaceholder {
			continue
		}
		baseDS := trusted.DataSources[trustedIdx]
		if reflect.DeepEqual(subDS, baseDS) || strings.TrimSpace(subDS.StorageRef) == "" {
			continue
		}
		if subCountByPlaceholderKey[key] > 1 {
			return nil, nil, errImportDraftAttestationInvalid
		}
		if !strings.EqualFold(strings.TrimSpace(subDS.Type), "file") ||
			!strings.EqualFold(strings.TrimSpace(subDS.Name), strings.TrimSpace(baseDS.Name)) ||
			strings.TrimSpace(subDS.Path) != "" ||
			strings.TrimSpace(subDS.StagedAsset) != "" ||
			subDS.StagedAsset != baseDS.StagedAsset ||
			strings.TrimSpace(subDS.InlineData) != "" ||
			strings.TrimSpace(subDS.Encoding) != "" ||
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
			swapIndices = make(map[int]int)
		}
		if _, alreadyBound := bound[trustedIdx]; alreadyBound {
			return nil, nil, errImportDraftAttestationInvalid
		}
		nextDS := baseDS
		nextDS.Type = "file"
		nextDS.FileName = subDS.FileName
		nextDS.ContentType = subDS.ContentType
		nextDS.StorageRef = strings.TrimSpace(subDS.StorageRef)
		nextDS.InlineData = ""
		nextDS.Encoding = ""
		nextDS.Strategy = subDS.Strategy
		bound[trustedIdx] = nextDS
		swapIndices[subIdx] = trustedIdx
	}
	if len(bound) == 0 {
		return submitted, nil, nil
	}
	candidate := cloneScriptDefinition(submitted)
	if candidate == nil {
		return nil, nil, errImportDraftAttestationInvalid
	}
	for subIdx, trustedIdx := range swapIndices {
		candidate.DataSources[subIdx] = trusted.DataSources[trustedIdx]
	}
	return candidate, bound, nil
}

// applyBoundImportFileDataSources puts each bound file data source in place
// of the target's data source of the same name. bound is keyed by the
// baseline's index, but a target may list its data sources in the submitted
// order, where the reviewer can have removed or reordered some: the name
// (unique among the baseline's placeholders, and once in the submission) is
// what identifies the source. A name the target does not hold exactly once
// is left alone.
func applyBoundImportFileDataSources(target *dsl.Script, bound map[int]dsl.DataSource) {
	if target == nil || len(bound) == 0 {
		return
	}
	for _, ds := range bound {
		key := strings.ToLower(strings.TrimSpace(ds.Name))
		if key == "" {
			continue
		}
		at, matches := -1, 0
		for i := range target.DataSources {
			if strings.ToLower(strings.TrimSpace(target.DataSources[i].Name)) == key {
				at = i
				matches++
			}
		}
		if matches == 1 {
			target.DataSources[at] = ds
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
