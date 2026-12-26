package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/storage"
)

func (s *Server) handleAnalysisDefinitions(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project_id")
	kind := "mapping"
	switch {
	case strings.Contains(r.URL.Path, "/comparisons"):
		kind = "comparison"
	case strings.Contains(r.URL.Path, "/rca-mappings"):
		kind = storage.AnalysisDefinitionKindRCAMapping
	case strings.Contains(r.URL.Path, "/rca-metric-kinds"):
		kind = storage.AnalysisDefinitionKindRCAMetricKind
	case strings.Contains(r.URL.Path, "/business-key-mappings"):
		kind = storage.AnalysisDefinitionKindBusinessKeyMapping
	}
	// Root-cause mappings and metric kinds follow the root-cause v2 gate and
	// business-key mappings the business-key gate.
	var enabled bool
	switch kind {
	case storage.AnalysisDefinitionKindRCAMapping, storage.AnalysisDefinitionKindRCAMetricKind:
		enabled = rcaV2ProjectEnabled(s.store, project)
	case storage.AnalysisDefinitionKindBusinessKeyMapping:
		enabled = businessKeyProjectEnabled(s.store, project)
	default:
		enabled = analysisProjectEnabled(project)
	}
	if !enabled {
		writeError(w, 409, "analysis is not enabled for project")
		return
	}
	store, ok := s.store.(storage.AnalysisDefinitionStore)
	if !ok {
		writeError(w, 503, "analysis definitions unavailable")
		return
	}
	switch kind {
	case storage.AnalysisDefinitionKindRCAMapping:
		// An approval would hide a rejection of the same pair, so a pair has
		// one decision.
		store = storage.OneDecisionPerSubject(store, rcaMappingSubject)
	case storage.AnalysisDefinitionKindRCAMetricKind:
		// Of two decisions about a metric only one would apply.
		store = storage.OneDecisionPerSubject(store, rcaMetricKindSubject)
	}
	id := r.PathValue("id")
	if r.Method == http.MethodGet {
		if id != "" {
			revision := int64(0)
			if raw := r.URL.Query().Get("revision"); raw != "" {
				var err error
				revision, err = strconv.ParseInt(raw, 10, 64)
				if err != nil || revision < 1 {
					writeError(w, 400, "revision must be a positive integer")
					return
				}
			}
			in, err := store.GetAnalysisDefinition(project, id, revision)
			if err != nil || in.Kind != kind || in.Deleted {
				writeError(w, 404, "analytical definition not found")
				return
			}
			if kind == storage.AnalysisDefinitionKindRCAMapping {
				relabelRCAMapping(in)
			}
			writeJSON(w, 200, in)
		} else {
			limit, offset := parseLimitOffsetQuery(r, 50)
			list, err := store.ListAnalysisDefinitions(project, kind, min(limit, 100), offset)
			if err != nil {
				writeError(w, 500, "cannot list analytical definitions")
				return
			}
			if kind == storage.AnalysisDefinitionKindRCAMapping {
				for i := range list {
					relabelRCAMapping(&list[i])
				}
			}
			writeJSON(w, 200, list)
		}
		return
	}
	var in storage.AnalysisDefinition
	if r.Method == http.MethodDelete {
		revision, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
		if err != nil || revision < 1 {
			writeError(w, 400, "revision required")
			return
		}
		current, err := store.GetAnalysisDefinition(project, id, 0)
		if err != nil || current.Kind != kind {
			writeError(w, 404, "analytical definition not found")
			return
		}
		in = *current
		in.Revision = revision
		in.Deleted = true
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				writeError(w, 413, "analytical definition exceeds request byte limit")
			} else {
				writeError(w, 400, "invalid analytical definition request")
			}
			return
		}
		if err := decodeAnalysisDefinitionJSON(body, &in); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if in.ProjectID != "" && in.ProjectID != project || in.ID != "" && in.ID != id {
			writeError(w, 400, "analytical definition identity mismatch")
			return
		}
		if r.Method == http.MethodPost {
			if in.Revision != 0 || in.ID != "" {
				writeError(w, 400, "new definition must omit revision and id")
				return
			}
			id = uuid.NewString()
		} else if in.Revision < 1 {
			writeError(w, 400, "revision required")
			return
		}
		in.ID, in.ProjectID, in.Kind, in.Deleted = id, project, kind, false
		if kind == storage.AnalysisDefinitionKindRCAMapping {
			if err := validateRCAMappingDefinition(in.Definition); err != nil {
				writeError(w, 400, err.Error())
				return
			}
		} else if kind == storage.AnalysisDefinitionKindRCAMetricKind {
			if err := validateRCAMetricKindDefinition(in.Definition); err != nil {
				writeError(w, 400, err.Error())
				return
			}
		} else if kind == storage.AnalysisDefinitionKindBusinessKeyMapping {
			if !s.validBusinessKeyMapping(w, project, in.Definition) {
				return
			}
		} else if kind == "mapping" {
			mapping, err := analysis.DecodeParquetMappingDefinition(in.Definition)
			if err == nil {
				err = mapping.RequireDeclaredSummaries()
			}
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
		} else {
			var comparison AnalysisComparisonRequest
			if decodeAnalysisDefinitionJSON(in.Definition, &comparison) != nil || comparison.validate() != nil {
				writeError(w, 400, "invalid saved comparison")
				return
			}
			// Recheck ownership on save and again at execution; saved definitions
			// never grant access to datasets/runs that have moved or been deleted.
			for _, selection := range []*AnalysisSeriesSelection{&comparison.Left, &comparison.Right} {
				if selection.DatasetID != "" {
					imports, ok := s.store.(storage.AnalysisImportStore)
					if !ok {
						writeError(w, 503, "dataset storage unavailable")
						return
					}
					dataset, err := imports.GetAnalysisImport(selection.DatasetID)
					if err != nil || dataset.ProjectID != project || dataset.State != "ready" {
						writeError(w, 404, "missing_input: dataset not found in project")
						return
					}
					if err := checkAnalysisDatasetPin(selection.DatasetArtifactSHA256, dataset); err != nil {
						writeError(w, 409, err.Error())
						return
					}
					if selection.DatasetArtifactSHA256 == "" && len(dataset.Normalized) > 0 {
						selection.DatasetArtifactSHA256 = analysisDatasetArtifactSHA256(dataset)
					}
				} else {
					run, err := s.store.GetTest(selection.RunID)
					if err != nil || run.ProjectID != project {
						writeError(w, 404, "missing_input: run not found in project")
						return
					}
					record, hasArchive := s.archiveDomainService().GetRunArchiveContext(r.Context(), selection.RunID)
					if selection.ArchiveManifestSHA256 != "" {
						if !hasArchive || record == nil {
							writeError(w, 404, "missing_input: pinned run archive not found")
							return
						}
						if err := s.checkAnalysisRunArchivePin(r.Context(), selection.RunID, selection.ArchiveManifestSHA256, run); err != nil {
							writeError(w, 409, err.Error())
							return
						}
					} else if hasArchive && record != nil && len(record.ManifestSHA256) == 64 {
						selection.ArchiveManifestSHA256 = strings.ToLower(record.ManifestSHA256)
					}
				}
			}
			if comparison.CatalogVersion == "" {
				comparison.CatalogVersion = analysis.CatalogVersion
			}
			if comparison.Alignment == "" {
				comparison.Alignment = "utc"
			}
			if comparison.CoveragePolicy == "" {
				comparison.CoveragePolicy = "complete_bucket"
			}
			if frozen, err := json.Marshal(comparison); err == nil {
				in.Definition = frozen
			}
		}
	}
	saved, err := store.SaveAnalysisDefinition(in, in.Revision)
	if errors.Is(err, storage.ErrAnalysisDecisionExists) {
		writeError(w, 409, err.Error()+"; update that decision instead")
		return
	}
	if err != nil {
		writeError(w, 409, "analytical definition revision conflict or resource limit")
		return
	}
	s.recordAuditEvent(r, "analysis."+kind+".save", "success", "analysis_definition", in.ID, project, map[string]any{"revision": saved.Revision, "deleted": saved.Deleted})
	writeJSON(w, 200, saved)
}
