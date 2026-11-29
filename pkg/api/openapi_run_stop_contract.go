package api

import "net/http"

// applyRunStopRetryContract documents the retryable 503 of the stop, abort and
// CI abort routes: the replica is not the execution leader, or the run's
// interrupted hold could not be recorded yet (with Retry-After).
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
	if _, ok := contract.Responses["400"]; !ok {
		// writeStopError answers every other failure 400; the handlers call
		// it rather than writeError, which the inference does not follow.
		contract.Responses["400"] = oasResponse{Description: "Bad Request", Content: map[string]oasMediaType{"application/json": {Schema: oasSchema{Ref: "#/components/schemas/ErrorResponse"}}}}
	}
	response := contract.Responses["503"]
	response.Description = "Retryable: this replica is not the execution leader, or the run's interrupted hold could not be recorded yet (then with Retry-After). Retry the request."
	response.Content = map[string]oasMediaType{"application/json": {Schema: oasSchema{Ref: "#/components/schemas/ErrorResponse"}}}
	response.Headers = map[string]oasHeader{"Retry-After": {Description: "Seconds to wait before retrying a stop whose run's interrupted hold could not be recorded yet; absent when the replica is not the execution leader.", Schema: oasParamSchema{Type: "string"}}}
	contract.Responses["503"] = response
}
