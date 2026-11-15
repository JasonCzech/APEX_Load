package api

import "github.com/jasonczech/apexload/pkg/internal/importreview"

import (
	"fmt"
	"strings"

	"github.com/jasonczech/apexload/pkg/convert/requestimport"
	"github.com/jasonczech/apexload/pkg/dsl"
)

type ReplayPreflight = importreview.ReplayPreflight

type ReplayPreflightCheck = importreview.ReplayPreflightCheck

var replayTemplateRefPattern = importreview.ReplayTemplateRefPattern

const replayPreflightMaxControlDepth = importreview.ReplayPreflightMaxControlDepth

var buildReplayPreflight = importreview.BuildReplayPreflight

// withoutSealedSessionSecretNames drops from a replay or debug preflight's
// required secrets the controller-reserved names a session override's typed
// credentials were sealed under: the session supplies them, so they are not
// project secrets to configure. One the session could not supply stays
// listed as missing. The secrets check then counts them as supplied.
func withoutSealedSessionSecretNames(script *dsl.Script, preflight *ReplayPreflight) *ReplayPreflight {
	if preflight == nil {
		return preflight
	}
	missing := make(map[string]struct{}, len(preflight.MissingSecrets))
	for _, name := range preflight.MissingSecrets {
		missing[name] = struct{}{}
	}
	required := make([]string, 0, len(preflight.RequiredSecrets))
	supplied := 0
	for _, name := range preflight.RequiredSecrets {
		if _, isMissing := missing[name]; !isMissing && strings.HasPrefix(name, runtimeOverrideSecretPrefix) {
			supplied++
			continue
		}
		required = append(required, name)
	}
	if supplied == 0 {
		return preflight
	}
	preflight.RequiredSecrets = required
	for index := range preflight.Checks {
		check := &preflight.Checks[index]
		if check.ID != "secrets" {
			continue
		}
		if check.Status != "fail" {
			check.Status = importreview.ReplayCheckStatus(true, len(required) > 0)
		}
		check.Detail = strings.TrimSuffix(importreview.ReplaySecretCheckDetail(script, required, preflight.MissingSecrets), ".") +
			fmt.Sprintf("; %d session credential%s supplied", supplied, importreview.ReplayPluralSuffix(supplied))
	}
	return preflight
}

var replayMessagingPreflight = importreview.ReplayMessagingPreflight

var cloneReplayPreflight = importreview.CloneReplayPreflight

var replayActionDefinitionCount = importreview.ReplayActionDefinitionCount

var replayExpectedActionCount = importreview.ReplayExpectedActionCount

var scriptDataSources = importreview.ScriptDataSources

var scriptParameters = importreview.ScriptParameters

var replayRuntimePrerequisites = importreview.ReplayRuntimePrerequisites

var replayEvidenceCaptureCheck = importreview.ReplayEvidenceCaptureCheck

func replayMissingVariables(script *dsl.Script, variables map[string]string) []string {
	return requestimport.MissingVariables(script, variables)
}

var replayPlaceholderVariables = importreview.ReplayPlaceholderVariables

var replayVariableDetail = importreview.ReplayVariableDetail

var replaySecretRefs = importreview.ReplaySecretRefs

var replaySecretAvailable = importreview.ReplaySecretAvailable

var replayDataSourceWarnings = importreview.ReplayDataSourceWarnings

var replayPhaseActions = importreview.ReplayPhaseActions

var replayOrderedActions = importreview.ReplayOrderedActions

var flattenReplayActionsForReadiness = importreview.FlattenReplayActionsForReadiness

var replayControlShell = importreview.ReplayControlShell

var replayDefinitionCount = importreview.ReplayDefinitionCount

var replayExpectedCount = importreview.ReplayExpectedCount

var replayTemplateRefs = importreview.ReplayTemplateRefs

var sortedSetKeys = importreview.SortedSetKeys

var replayCheckStatus = importreview.ReplayCheckStatus

var replayCheckDetail = importreview.ReplayCheckDetail

var replayListDetail = importreview.ReplayListDetail

var replaySecretDetail = importreview.ReplaySecretDetail

var replayDataSourceDetail = importreview.ReplayDataSourceDetail

var replayPluralSuffix = importreview.ReplayPluralSuffix

var nonEmptyLabel = importreview.NonEmptyLabel
