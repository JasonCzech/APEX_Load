package api

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/jasonczech/apexload/pkg/storage"
)

// These messages are adapter contracts. Keep their existing status, wording
// and item numbering independent of transaction/recovery decisions.
type importBatchMessages struct {
	Prepare, Receipt, Draft, Script, Commit string
	IndexedScript                           bool
}

var (
	asyncAPIImportBatchMessages = importBatchMessages{
		Prepare: "failed to prepare AsyncAPI batch: ", Receipt: "AsyncAPI batch receipt ownership was lost; retry the save",
		Draft: "AsyncAPI import draft lease was lost; retry the save", Script: "failed to save AsyncAPI script %d: %v",
		Commit: "failed to commit AsyncAPI batch: ", IndexedScript: true,
	}
	genericImportBatchMessages = importBatchMessages{
		Prepare: "failed to prepare import batch: ", Receipt: "import batch receipt ownership was lost; retry the save",
		Draft: "import draft lease was lost; retry the save", Script: "failed to save imported script %d: %v",
		Commit: "failed to commit import batch: ", IndexedScript: true,
	}
	enterpriseImportBatchMessages = importBatchMessages{
		Prepare: "failed to prepare enterprise archive batch: ", Receipt: "enterprise archive batch receipt ownership was lost; retry the save",
		Draft: "enterprise archive import draft lease was lost; retry the save", Script: "failed to save enterprise archive script %d: %v",
		Commit: "failed to commit enterprise archive batch: ", IndexedScript: true,
	}
	jmeterImportBatchMessages = importBatchMessages{
		Prepare: "failed to prepare imported assets: ", Receipt: "JMeter import receipt ownership was lost; retry the save",
		Draft: "JMeter import draft lease was lost; retry the save", Script: "failed to save imported script: ",
		Commit: "failed to commit imported assets: ",
	}
)

func writeImportBatchFailure(w http.ResponseWriter, failure *importBatchFailure, messages importBatchMessages) {
	status := http.StatusInternalServerError
	var message string
	if failure.Err != nil && errors.Is(failure.Err, storage.ErrScriptDataPoolLink) {
		// A script links a data pool outside the destination project: a client
		// problem the author fixes by choosing another data pool.
		writeError(w, http.StatusConflict, dataPoolLinkErrorText(failure.Err))
		return
	}
	switch failure.Stage {
	case importBatchReadUpdate:
		message = "failed to read re-import update target: " + failure.Err.Error()
	case importBatchStaleUpdate:
		writeImportUpdateTargetStale(w, failure.Index, failure.Err)
		return
	case importBatchPrepare:
		message = messages.Prepare + failure.Err.Error()
	case importBatchReceipt:
		status, message = http.StatusConflict, messages.Receipt
	case importBatchDraft:
		status, message = http.StatusConflict, messages.Draft
	case importBatchScript:
		if messages.IndexedScript {
			message = fmt.Sprintf(messages.Script, failure.Index+1, failure.Err)
		} else {
			message = messages.Script + failure.Err.Error()
		}
	case importBatchScenario:
		status, message = http.StatusBadRequest, "failed to save scenario draft: "+failure.Err.Error()
	case importBatchCommitStage:
		message = messages.Commit + failure.Err.Error()
	default:
		message = "failed to commit imported assets"
	}
	writeError(w, status, message)
}

func completeImportBatchDraftClaims(s *Server, importKind string, claims []*importDraftAttestationClaim, stored []*StoredScript) {
	for index, claim := range claims {
		if claim == nil {
			continue
		}
		if err := s.completeImportDraftAttestation(claim); err != nil {
			// Assets and their receipt are already durable. Strand this one-shot
			// claim for expiry instead of letting the handler defer reopen it.
			claims[index] = nil
			scriptID := ""
			if index < len(stored) && stored[index] != nil {
				scriptID = stored[index].ID
			}
			slogImportAttestationCompletionFailure(importKind, scriptID, err)
			continue
		}
		claims[index] = nil
	}
}

// ImportBatchCommitResponse is a committed import batch.
type ImportBatchCommitResponse struct {
	Scripts []*StoredScript `json:"scripts"`
	Count   int             `json:"count"`
	// Warnings name, per script, each dataset whose data pool link did not
	// resolve in this project and must be chosen again in the script editor.
	// Always present; empty when there are none.
	Warnings []string `json:"warnings"`
	// ScriptWarnings is positional with Scripts: the warnings that name each
	// script, so a client can tell same-named scripts apart.
	ScriptWarnings [][]string `json:"script_warnings"`
}

// writeImportBatchCommitResponse answers a committed batch. perScript holds
// this attempt's relink warnings, positional with stored; nil, for a replayed
// or recovered batch, names the links the stored scripts still have to choose.
func writeImportBatchCommitResponse(w http.ResponseWriter, stored []*StoredScript, perScript [][]string) {
	scriptWarnings := importBatchScriptWarnings(stored, perScript)
	writeJSON(w, http.StatusCreated, ImportBatchCommitResponse{
		Scripts:        maskStoredScripts(stored),
		Count:          len(stored),
		Warnings:       flattenImportWarnings(scriptWarnings),
		ScriptWarnings: scriptWarnings,
	})
}

// importBatchScriptWarnings is, for each stored script, its relink warnings
// prefixed with its stored name. perScript nil reads them off the stored
// scripts' links still to choose.
func importBatchScriptWarnings(stored []*StoredScript, perScript [][]string) [][]string {
	out := make([][]string, len(stored))
	for index, script := range stored {
		var raw []string
		switch {
		case perScript == nil:
			raw = unresolvedDataPoolLinkWarnings(script)
		case index < len(perScript):
			raw = perScript[index]
		}
		name := ""
		if script != nil {
			name = script.Name
		}
		out[index] = nonNilStrings(scriptLinkWarnings(name, raw))
	}
	return out
}

// flattenImportWarnings lists every script's warnings in order.
func flattenImportWarnings(perScript [][]string) []string {
	warnings := []string{}
	for _, scriptWarnings := range perScript {
		warnings = append(warnings, scriptWarnings...)
	}
	return warnings
}
