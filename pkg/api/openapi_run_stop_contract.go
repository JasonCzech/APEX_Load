package api

import "net/http"

// applyRunStopRetryContract documents the retryable 503 of the stop, abort and
// CI abort routes: the replica is not the execution leader, or the run's
// interrupted hold (or a held run's stopped-by actor) could not be recorded yet
// (with Retry-After, the cause logged under a ref: writeRunStopRecordRetry). The stop and abort routes answer every other failure 400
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
	response.Description = "Retryable: this replica is not the execution leader, or the run's interrupted hold, or who stopped an already-held run (its stopped-by actor), could not be recorded yet (then with Retry-After, code run_stop_record_retry, and a ref under which the cause is logged). Retry the request; it is safe to repeat."
	response.Content = errorBody
	response.Headers = map[string]oasHeader{"Retry-After": {Description: "Seconds to wait before retrying a request whose run's interrupted hold, or a held run's stopped-by actor, could not be recorded yet; absent when the replica is not the execution leader.", Schema: oasParamSchema{Type: "string"}}}
	contract.Responses["503"] = response
}
