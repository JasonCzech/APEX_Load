package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jasonczech/apexload/pkg/convert/requestimport"
	"github.com/jasonczech/apexload/pkg/dsl"
)

const (
	asyncAPIBatchCommitProfile    = "asyncapi"
	asyncAPIBatchCommitMaxScripts = 1000
)

var asyncAPIBatchCommitWorkflow = importBatchWorkflow{
	Profile: asyncAPIBatchCommitProfile,
	Noun:    "AsyncAPI batch",
}

type asyncAPIBatchCommitRequest struct {
	Scripts     []dsl.Script `json:"scripts"`
	FolderID    *string      `json:"folder_id,omitempty"`
	OperationID string       `json:"operation_id"`
	// UpdateTargets is positional with Scripts: an entry names the earlier
	// imported script that script updates as a new version (it keeps its
	// folder); null, or no list, creates.
	UpdateTargets []*importUpdateTarget `json:"update_targets,omitempty"`
}

// OpenAPI-Responses: 201
// handleCommitAsyncAPIImportBatch persists every generated AsyncAPI lane as a
// single durable create transaction. Receipt ownership is established from the
// browser-visible request before one-shot draft capabilities are claimed, so a
// lost successful response can replay without needing an already-consumed
// capability.
func (s *Server) handleCommitAsyncAPIImportBatch(w http.ResponseWriter, r *http.Request) {
	var req asyncAPIBatchCommitRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if len(req.Scripts) == 0 {
		writeError(w, http.StatusBadRequest, "at least one AsyncAPI script is required")
		return
	}
	if len(req.Scripts) > asyncAPIBatchCommitMaxScripts {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("AsyncAPI batch must contain at most %d scripts", asyncAPIBatchCommitMaxScripts))
		return
	}
	operationID, err := validateDirectImportOperationID(req.OperationID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if operationID == "" {
		writeError(w, http.StatusBadRequest, "operation_id is required")
		return
	}
	updateTargets, err := normalizeImportUpdateTargets(req.UpdateTargets, len(req.Scripts))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updatesExisting := hasImportUpdateTargets(updateTargets)

	projectID := normalizeProjectID(req.Scripts[0].ProjectID)
	if authorized, scoped := authorizedProjectFromRequest(r); scoped {
		projectID = normalizeProjectID(authorized)
	}
	boundDrafts, ok := s.bindImportDrafts(w, req.Scripts, projectID)
	if !ok {
		return
	}
	requestScripts := make([]*dsl.Script, 0, len(req.Scripts))
	requestedFolderIDs := make([]*string, len(req.Scripts))
	for index := range boundDrafts {
		draft := boundDrafts[index]
		if status, err := s.applyProtectedImportFolderOverride(&draft, req.FolderID); err != nil {
			writeError(w, status, err.Error())
			return
		}
		requestedFolderIDs[index] = requestedImportFolderOverride(draft.FolderID, req.FolderID)
		requestScripts = append(requestScripts, &draft)
	}
	digestFields := map[string]any{
		"profile": asyncAPIBatchCommitProfile,
		"folder":  req.FolderID,
	}
	if updatesExisting {
		digestFields["update_targets"] = importUpdateTargetsDigestValue(updateTargets)
	}
	requestDigest, err := s.directImportScriptsRequestDigest(requestScripts, digestFields)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to fingerprint AsyncAPI batch")
		return
	}
	attempt, receiptReplay, ok := s.claimImportBatchReceipt(
		w, asyncAPIBatchCommitWorkflow, projectID, operationID, requestDigest,
	)
	if !ok {
		return
	}
	if receiptReplay {
		// A completed receipt is immutable. A storage inconsistency while loading
		// its response must not roll the receipt back or make an already-committed
		// batch eligible for a second create attempt.
		stored, _, loadErr := s.loadDirectImportReceiptAssets(attempt)
		if loadErr != nil {
			writeError(w, http.StatusConflict, "completed AsyncAPI batch receipt is inconsistent: "+loadErr.Error())
			return
		}
		writeImportBatchCommitResponse(w, stored, nil)
		return
	}
	batch := newImportBatchCommit(s, attempt, updateTargets)
	defer func() {
		if cleanupErr := batch.close(); cleanupErr != nil {
			slog.Warn("failed to fully compensate AsyncAPI batch", "error", cleanupErr)
		}
	}()
	plannedIDs := importBatchPlannedAssetIDs(
		attempt, asyncAPIBatchCommitWorkflow, projectID, operationID, len(requestScripts),
	)
	for index, target := range updateTargets {
		if target != nil {
			plannedIDs[index] = target.ScriptID
		}
	}
	// Recover deterministic assets before claiming ephemeral draft capabilities.
	// A controller restart loses local attestations, but the durable receipt
	// digest and server-derived IDs still authorize replay of an already-
	// committed batch; they never authorize a new create. A script to update
	// exists before the save, so its presence proves nothing; recovery
	// compares exact content after preparation instead.
	// A retry fences the earlier attempt's adoption before anything reads
	// what it wrote: the relink below restores the links it stored.
	if attempt != nil && !attempt.created {
		if !s.fenceImportBatchAdoption(w, asyncAPIBatchCommitWorkflow, attempt, projectID, plannedIDs, "") {
			return
		}
	}
	if attempt != nil && !attempt.created && !updatesExisting {
		stored, _, loadErr := batch.loadRecovery(projectID, plannedIDs, "", nil, nil)
		if loadErr == nil {
			// The first attempt stored the drafts with their data pool links relinked.
			if !recoveredImportScriptBatchIdentityMatches(stored, s.relinkedImportRecoveryRequest(requestScripts, plannedIDs, attempt), func(script *dsl.Script) bool {
				return script != nil && script.Metadata != nil && script.Metadata.Import != nil &&
					strings.EqualFold(strings.TrimSpace(script.Metadata.Import.Source), asyncAPIBatchCommitProfile)
			}) {
				writeError(w, http.StatusConflict, "a script from the prior AsyncAPI batch changed before recovery; use a new operation id")
				return
			}
			if completeErr := batch.complete(stored, nil); completeErr != nil {
				writeError(w, http.StatusInternalServerError, "failed to reconcile AsyncAPI batch receipt")
				return
			}
			writeImportBatchCommitResponse(w, stored, nil)
			return
		}
	}

	claims := make([]*importDraftAttestationClaim, len(requestScripts))
	defer func() {
		for _, claim := range claims {
			if claim != nil {
				if batch.assetsCommitted {
					s.retainCommittedImportDraftAttestation(claim)
				} else {
					s.releaseImportDraftAttestation(claim)
				}
			}
		}
	}()
	prepared := make([]*dsl.Script, 0, len(requestScripts))
	updates := make(map[string]*StoredScript)
	linkWarnings := make([][]string, len(requestScripts))
	for index, submitted := range requestScripts {
		draft := cloneScriptDefinition(submitted)
		if draft == nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("script %d is invalid", index+1))
			return
		}
		requestedName := draft.Name
		if _, fingerprintErr := fingerprintImportDraftCredentials(draft); fingerprintErr != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("script %d credential state is invalid", index+1))
			return
		}
		if token := importDraftAttestationToken(draft); token != "" {
			claim, claimErr := s.claimImportDraftAttestation(r, draft)
			if claimErr != nil || claim == nil || claim.Script == nil ||
				!strings.EqualFold(strings.TrimSpace(claim.Profile), asyncAPIBatchCommitProfile) {
				if claim != nil {
					s.releaseImportDraftAttestation(claim)
				}
				if writeImportDraftBusy(w, claimErr) {
					return
				}
				writeError(w, http.StatusConflict, fmt.Sprintf("AsyncAPI script %d draft is invalid or expired; run the conversion again", index+1))
				return
			}
			claims[index] = claim
			draft = claim.Script
		} else if scriptHasUnavailableImportCredentialValues(draft) {
			writeError(w, http.StatusConflict, fmt.Sprintf("AsyncAPI script %d is missing its server capability; run the conversion again", index+1))
			return
		}
		// Opaque restoration replaces the disclosure-safe browser draft with the
		// exact server candidate. Name is the one intentionally editable identity
		// field in this batch contract, so carry the requested name back across the
		// restore and let normal persistent-script validation enforce it.
		draft.Name = requestedName
		if err := bindDraftScriptProject(draft, projectID); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("script %d: %v", index+1, err))
			return
		}
		// After any claim restored the server's candidate: a link to another
		// project's data pool is not refused; an update keeps the target's choice.
		// A retry restores the links its earlier attempt provably wrote
		// (relinkImportDraft).
		linkWarnings[index] = s.relinkImportDraft(draft, updateTargets[index], importLinkOperationFor(attempt, plannedIDs[index]))
		if status, err := s.applyProtectedImportFolderOverride(draft, requestedFolderIDs[index]); err != nil {
			writeError(w, status, err.Error())
			return
		}
		draft, err = replaceUnavailableImportCredentialValues(draft)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("script %d: %v", index+1, err))
			return
		}
		priorForPreflight := cloneScriptDefinition(draft)
		if err := requestimport.ClearResolvedFileBindingGates(draft); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("script %d: %v", index+1, err))
			return
		}
		refreshImportReplayPreflightAfterFileBinding(s, draft, priorForPreflight, asyncAPIBatchCommitProfile, projectID)
		persistent, err := preparePersistentImportedLibraryScript(draft, nil, asyncAPIBatchCommitProfile)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("script %d: %v", index+1, err))
			return
		}
		if issues := validateStoredExecutionScript(persistent); len(issues) > 0 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("script %d: %s", index+1, strings.Join(issues, "; ")))
			return
		}
		if scriptRequiresJavaVuserAuthoringApproval(persistent) {
			writeError(w, http.StatusConflict, "Java Vuser scripts must be saved through authoring-session review and approval")
			return
		}
		persistent.ID = plannedIDs[index]
		if !s.reserveImportUpdate(w, projectID, index, persistent, updateTargets[index], updates) {
			return
		}
		persistent.RefKey = ""
		stampImportedContentDigest(persistent)
		prepared = append(prepared, persistent)
	}
	allocateAtomicImportBatchScriptNames(prepared)
	keepUpdatedScriptNames(prepared, updates)

	if attempt != nil && !attempt.created {
		if !s.fenceImportBatchAdoption(w, asyncAPIBatchCommitWorkflow, attempt, projectID, plannedIDs, "") {
			return
		}
		stored, _, loadErr := batch.loadRecovery(projectID, plannedIDs, "", prepared, updateTargets)
		if loadErr == nil {
			if !directImportPreparedAssetsMatch(s, stored, prepared, nil, nil) {
				writeError(w, http.StatusConflict, "a script from the prior AsyncAPI batch changed before recovery; use a new operation id")
				return
			}
			if completeErr := batch.complete(stored, nil); completeErr != nil {
				writeError(w, http.StatusInternalServerError, "failed to reconcile AsyncAPI batch receipt")
				return
			}
			completeImportBatchDraftClaims(s, "asyncapi batch", claims, stored)
			writeImportBatchCommitResponse(w, stored, linkWarnings)
			return
		}
	}

	stored, _, commitFailure := batch.commitPrepared(preparedImportBatch{
		Source: asyncAPIBatchCommitProfile, Scripts: prepared, Updates: updates, Targets: updateTargets,
		Claims: claims, DefaultProfile: asyncAPIBatchCommitProfile,
	})
	if commitFailure != nil {
		writeImportBatchFailure(w, commitFailure, asyncAPIImportBatchMessages)
		return
	}
	if err := batch.complete(stored, nil); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to finalize AsyncAPI batch receipt")
		return
	}
	completeImportBatchDraftClaims(s, "asyncapi batch", claims, stored)
	writeImportBatchCommitResponse(w, stored, linkWarnings)
}

func validateDirectImportOperationID(raw string) (string, error) {
	operationID := strings.TrimSpace(raw)
	if len(operationID) > 512 {
		return "", errors.New("operation_id must be at most 512 bytes")
	}
	for _, current := range []byte(operationID) {
		if current < 0x21 || current > 0x7e {
			return "", errors.New("operation_id must contain visible ASCII characters only")
		}
	}
	return operationID, nil
}
