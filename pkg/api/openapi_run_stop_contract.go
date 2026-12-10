package api

import "net/http"

// applyRunStopRetryContract documents the retryable 503 of the stop, abort and
// CI abort routes: the replica is not the execution leader
// (writeNotExecutionLeader), or the run's interrupted hold (or a held run's
// stopped-by actor) could not be recorded yet (the cause logged under a ref:
// writeRunStopRecordRetry); both with Retry-After. The stop and abort routes answer every other failure 400
// (writeStopError); the CI abort route answers 409 (handleAbortCIRun).
func applyRunStopRetryContract(route discoveredRoute, contract *inferredRouteContract) {
	if contract == nil || route.Method != http.MethodPost {
		return
	}
	switch route.Path {
	case "/api/v1/tests/{id}/stop", "/api/v1/tests/{id}/abort", "/api/v1/ci/runs/{id}/abort":
	default:
		return
	}
	if contract.Responses == nil {
		contract.Responses = map[string]oasResponse{}
	}
	errorBody := map[string]oasMediaType{"application/json": {Schema: oasSchema{Ref: "#/components/schemas/ErrorResponse"}}}
	if route.Path == "/api/v1/ci/runs/{id}/abort" {
		conflict := contract.Responses["409"]
		conflict.Description = "The run could not be aborted (other than the retryable answers below)."
		conflict.Content = errorBody
		contract.Responses["409"] = conflict
	} else if _, ok := contract.Responses["400"]; !ok {
		// writeStopError answers every other failure 400; the handlers call
		// it rather than writeError, which the inference does not follow.
		contract.Responses["400"] = oasResponse{Description: "Bad Request", Content: errorBody}
	}
	response := contract.Responses["503"]
	response.Description = "Retryable: this replica is not the execution leader (code not_execution_leader; retry, against the active controller if another one leads), or the run's interrupted hold, or who stopped an already-held run (its stopped-by actor), could not be recorded yet (code run_stop_record_retry, with a ref under which the cause is logged). Both carry Retry-After. Retry the request; it is safe to repeat."
	response.Content = errorBody
	response.Headers = map[string]oasHeader{"Retry-After": {Description: "Seconds to wait before retrying: 1 when the replica is not the execution leader (not_execution_leader), 5 when the run's interrupted hold or a held run's stopped-by actor could not be recorded yet (run_stop_record_retry).", Schema: oasParamSchema{Type: "string"}}}
	contract.Responses["503"] = response
}
