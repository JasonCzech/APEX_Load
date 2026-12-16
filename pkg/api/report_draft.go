package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// The run's working report draft (export track EX4.1). It is shared per run
// (open decision 1): one draft every editor of the run's project works on,
// written by compare-and-swap on its revision. It is stored in
// run_report_annotations under a reserved profile key, so it needs no
// migration and goes with the run. The annotation handlers resolve every
// profile through normalizeReportProfileID, which only ever yields a
// built-in profile id, so the reserved key is unreachable through them. The
// dataset export reads the built-in profiles only, so drafts are not
// exported (open decision 10). Snapshots are never stored in a draft.
const (
	// reportDraftProfileKey is the reserved annotations key; "@" is never in
	// a profile id.
	reportDraftProfileKey = "@draft"
	// reportDraftMaxRequestBytes bounds a draft write: the 256 KiB stored
	// draft plus its envelope.
	reportDraftMaxRequestBytes = maxReportDefinitionStoredBytes + 16<<10
)

// ReportDraftBlock is one block of a run's draft. View is the card's view as
// the page held it (its own keys, absolute times included): the draft
// belongs to one run, so an absolute window stays meaningful (open decision
// 2). The builder turns it into a definition view when it composes.
type ReportDraftBlock struct {
	ID     string          `json:"id"`
	Block  string          `json:"block"`
	Title  string          `json:"title,omitempty"`
	Note   string          `json:"note,omitempty"`
	Hidden bool            `json:"hidden,omitempty"`
	View   json.RawMessage `json:"view,omitempty"`
}

// ReportDraftDefinition is a run's working report: a work in progress, so it
// may hold no block, or only hidden ones.
type ReportDraftDefinition struct {
	Name        string             `json:"name"`
	BaseProfile string             `json:"base_profile"`
	HeaderUnit  string             `json:"header_unit,omitempty"`
	Blocks      []ReportDraftBlock `json:"blocks"`
}

// ReportDraftResponse is a run's draft. Definition is null and Revision 0
// while the run has no draft.
type ReportDraftResponse struct {
	Definition *ReportDraftDefinition `json:"definition"`
	Revision   int64                  `json:"revision"`
	UpdatedAt  *time.Time             `json:"updated_at,omitempty"`
	UpdatedBy  string                 `json:"updated_by,omitempty"`
	// Unreadable says a stored draft exists that this build cannot decode;
	// it reads as no draft (revision 0), and a save replaces it.
	Unreadable bool `json:"unreadable,omitempty"`
}

// ReportDraftRequest replaces a run's draft. ExpectedRevision is the revision
// the editor loaded (0 when the run had no draft); any other stored revision
// is a conflict.
type ReportDraftRequest struct {
	Definition       ReportDraftDefinition `json:"definition"`
	ExpectedRevision int64                 `json:"expected_revision"`
}

// storedReportDraft is the stored document.
type storedReportDraft struct {
	Definition ReportDraftDefinition `json:"definition"`
	Revision   int64                 `json:"revision"`
	UpdatedAt  time.Time             `json:"updated_at"`
	UpdatedBy  string                `json:"updated_by,omitempty"`
}

// normalizeReportDraft checks a draft for writing: a known base profile, at
// most 40 blocks with unique ids naming catalog blocks, the text caps of a
// definition, and each view a JSON object.
func normalizeReportDraft(draft ReportDraftDefinition) (ReportDraftDefinition, error) {
	out := ReportDraftDefinition{Name: strings.TrimSpace(draft.Name), BaseProfile: strings.ToLower(strings.TrimSpace(draft.BaseProfile)), HeaderUnit: strings.TrimSpace(draft.HeaderUnit), Blocks: []ReportDraftBlock{}}
	if err := reportCheckText("name", out.Name, maxReportDefinitionNameBytes); err != nil {
		return ReportDraftDefinition{}, err
	}
	if err := reportCheckSingleLineText("header_unit", out.HeaderUnit, maxReportHeaderUnitBytes); err != nil {
		return ReportDraftDefinition{}, err
	}
	if !reportBaseProfileKnown(out.BaseProfile) {
		return ReportDraftDefinition{}, fmt.Errorf("base_profile %q is not executive, engineer or audit", draft.BaseProfile)
	}
	if len(draft.Blocks) > maxReportDefinitionBlocks {
		return ReportDraftDefinition{}, fmt.Errorf("a draft holds at most %d blocks, got %d", maxReportDefinitionBlocks, len(draft.Blocks))
	}
	seen := make(map[string]struct{}, len(draft.Blocks))
	for index, block := range draft.Blocks {
		normalized := ReportDraftBlock{ID: strings.TrimSpace(block.ID), Block: strings.TrimSpace(block.Block), Title: strings.TrimSpace(block.Title), Note: strings.TrimSpace(block.Note), Hidden: block.Hidden}
		if normalized.ID == "" {
			return ReportDraftDefinition{}, fmt.Errorf("blocks[%d]: id is required", index)
		}
		if err := reportCheckText("id", normalized.ID, maxReportBlockRefIDBytes); err != nil {
			return ReportDraftDefinition{}, fmt.Errorf("blocks[%d]: %w", index, err)
		}
		if _, dup := seen[normalized.ID]; dup {
			return ReportDraftDefinition{}, fmt.Errorf("blocks[%d]: id %q is used twice", index, normalized.ID)
		}
		seen[normalized.ID] = struct{}{}
		if _, ok := lookupReportBlock(normalized.Block); !ok {
			return ReportDraftDefinition{}, fmt.Errorf("blocks[%d]: block %q is not in the report block catalog", index, block.Block)
		}
		if err := reportCheckText("title", normalized.Title, maxReportBlockTitleBytes); err != nil {
			return ReportDraftDefinition{}, fmt.Errorf("blocks[%d]: %w", index, err)
		}
		if err := reportCheckText("note", normalized.Note, maxReportBlockNoteBytes); err != nil {
			return ReportDraftDefinition{}, fmt.Errorf("blocks[%d]: %w", index, err)
		}
		if view := bytes.TrimSpace(block.View); len(view) > 0 && !bytes.Equal(view, []byte("null")) {
			if view[0] != '{' {
				return ReportDraftDefinition{}, fmt.Errorf("blocks[%d]: view must be a JSON object", index)
			}
			var compact bytes.Buffer
			if err := json.Compact(&compact, view); err != nil {
				return ReportDraftDefinition{}, fmt.Errorf("blocks[%d]: view: %w", index, err)
			}
			normalized.View = compact.Bytes()
		}
		out.Blocks = append(out.Blocks, normalized)
	}
	return out, nil
}

// loadReportDraft returns the stored draft text and document of a run; raw
// is "" while the run has none. A stored text this build cannot decode comes
// back with a nil draft (revision 0) and its raw text, so a save at revision 0
// replaces it by compare-and-swap rather than every read failing.
func loadReportDraft(store storage.Store, testID string) (raw string, draft *storedReportDraft, err error) {
	records, err := reportRecordStore(store)
	if err != nil {
		return "", nil, err
	}
	raw, err = records.GetRunReportAnnotations(testID, reportDraftProfileKey)
	if err != nil || raw == "" {
		return raw, nil, err
	}
	var stored storedReportDraft
	if err := json.Unmarshal([]byte(raw), &stored); err != nil || stored.Revision < 1 {
		slog.Warn("report draft: the stored draft is unreadable; it reads as no draft until a save replaces it", "test", testID, "err", err)
		return raw, nil, nil
	}
	return raw, &stored, nil
}

// encodeReportDraft encodes a draft without HTML escaping, so '<', '>' and
// '&' in notes take one stored byte each, as in the request that was
// accepted under the route's cap.
func encodeReportDraft(draft storedReportDraft) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(draft); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func reportDraftResponse(stored *storedReportDraft) ReportDraftResponse {
	if stored == nil {
		return ReportDraftResponse{}
	}
	definition := stored.Definition
	if definition.Blocks == nil {
		definition.Blocks = []ReportDraftBlock{}
	}
	updatedAt := stored.UpdatedAt
	return ReportDraftResponse{Definition: &definition, Revision: stored.Revision, UpdatedAt: &updatedAt, UpdatedBy: stored.UpdatedBy}
}

// handleGetReportDraft returns the run's working report draft, or a null
// definition at revision 0 when the run has none. Drafts are not part of the
// run dataset export.
//
// OpenAPI-Responses: 404, 500, 503
func (s *Server) handleGetReportDraft(w http.ResponseWriter, r *http.Request) {
	testID := r.PathValue("id")
	if _, ok := s.runner.GetTest(testID); !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage backend unavailable")
		return
	}
	raw, stored, err := loadReportDraft(s.store, testID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load the report draft: "+err.Error())
		return
	}
	response := reportDraftResponse(stored)
	response.Unreadable = raw != "" && stored == nil
	writeJSON(w, http.StatusOK, response)
}

// handleSaveReportDraft replaces the run's working report draft when its
// stored revision is the expected one; another revision is a conflict (409),
// so two editors never overwrite each other unseen. The draft is stored as
// sent (trimmed) and holds no snapshots. Drafts are not part of the run
// dataset export.
//
// OpenAPI-Responses: 400, 404, 409, 413, 500, 503
func (s *Server) handleSaveReportDraft(w http.ResponseWriter, r *http.Request) {
	testID := r.PathValue("id")
	if _, ok := s.runner.GetTest(testID); !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage backend unavailable")
		return
	}
	var request ReportDraftRequest
	if !decodeStrictReportJSON(w, r, &request) {
		return
	}
	if request.ExpectedRevision < 0 {
		writeError(w, http.StatusBadRequest, "expected_revision must be 0 or more")
		return
	}
	definition, err := normalizeReportDraft(request.Definition)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid report draft: "+err.Error())
		return
	}
	raw, current, err := loadReportDraft(s.store, testID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load the report draft: "+err.Error())
		return
	}
	currentRevision := int64(0)
	if current != nil {
		currentRevision = current.Revision
	}
	if currentRevision != request.ExpectedRevision {
		writeError(w, http.StatusConflict, reportDraftConflictMessage)
		return
	}
	_, actorSubject, actorDisplay := s.resolveAuditActor(r)
	next := storedReportDraft{Definition: definition, Revision: currentRevision + 1, UpdatedAt: time.Now().UTC(), UpdatedBy: firstNonEmpty(actorDisplay, actorSubject)}
	payload, err := encodeReportDraft(next)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode the report draft: "+err.Error())
		return
	}
	if len(payload) > maxReportDefinitionStoredBytes {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the report draft is %d bytes stored; the limit is %d", len(payload), maxReportDefinitionStoredBytes))
		return
	}
	records, err := reportRecordStore(s.store)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	saved, err := records.CompareAndSwapRunReportAnnotations(storage.RunReportRecord{TestID: testID, Profile: reportDraftProfileKey, PayloadJSON: string(payload)}, raw)
	if errors.Is(err, storage.ErrRunReportRunMissing) {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save the report draft: "+err.Error())
		return
	}
	if !saved {
		writeError(w, http.StatusConflict, reportDraftConflictMessage)
		return
	}
	writeJSON(w, http.StatusOK, reportDraftResponse(&next))
}

const reportDraftConflictMessage = "the report draft was changed elsewhere since it was loaded; reload it, or save again from the latest revision to overwrite"

// decodeStrictReportJSON decodes exactly one JSON value with no unknown
// field, so a client cannot store fields the server does not know (a
// snapshot in a draft, for one).
func decodeStrictReportJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "invalid request body: empty body")
		return false
	}
	raw, err := io.ReadAll(r.Body)
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(dst); err == nil && decoder.Decode(&struct{}{}) != io.EOF {
			err = errors.New("must contain a single JSON value")
		}
	}
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds the configured size limit")
			return false
		}
		if errors.Is(err, io.EOF) {
			err = errors.New("empty body")
		}
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	return true
}
