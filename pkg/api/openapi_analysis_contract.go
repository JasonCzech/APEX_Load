package api

import (
	"go/ast"
	"maps"
	"net/http"
	"strings"
)

// Closed analytical decoders retain raw mapping bytes until bounded semantic
// admission. Publish the admitted typed shape rather than opaque RawMessage;
// the generated client must not advertise options that runtime ignores/refuses.
func applyAnalysisRequestContract(route discoveredRoute, analysis *handlerContractAnalysis, types map[string]ast.Expr) {
	if analysis == nil || analysis.requestSchema == nil {
		return
	}
	mapping := route.Method == http.MethodPut && route.Path == "/api/v1/analysis/imports/{id}/mapping" || route.Method == http.MethodPost && route.Path == "/api/v1/analysis/imports/{id}/precision-review"
	mappingDefinition := (route.Method == http.MethodPost && route.Path == "/api/v1/analysis/mappings") || (route.Method == http.MethodPut && route.Path == "/api/v1/analysis/mappings/{id}")
	comparisonDefinition := (route.Method == http.MethodPost && route.Path == "/api/v1/analysis/comparisons") || (route.Method == http.MethodPut && route.Path == "/api/v1/analysis/comparisons/{id}")
	query := route.Method == http.MethodPost && (route.Path == "/api/v1/analysis/compare" || route.Path == "/api/v1/analysis/datasets/{id}/series")
	rcaDefinition, isRCADefinition := rcaDefinitionSchema(route.Path, types)
	isRCADefinition = isRCADefinition && (route.Method == http.MethodPost || route.Method == http.MethodPut)
	if !mapping && !mappingDefinition && !comparisonDefinition && !query && !isRCADefinition {
		return
	}
	schema := analysis.requestSchema
	if mapping || mappingDefinition {
		name := "mapping"
		if mappingDefinition {
			name = "definition"
		}
		schema.Properties[name] = openAPISchemaForASTType(explicitOpenAPITypeExpression("analysis.ParquetMapping"), types, map[string]bool{}, 0)
	} else if comparisonDefinition {
		schema.Properties["definition"] = openAPISchemaForASTType(explicitOpenAPITypeExpression("AnalysisComparisonRequest"), types, map[string]bool{}, 0)
	}
	if isRCADefinition {
		schema.Properties["definition"] = rcaDefinition
	}
	closeAnalysisRequestSchema(schema)
}

// rcaDefinitionSchema is the body of the decision a root-cause route keeps, and
// what its validation requires. It is stored and returned as it was sent.
func rcaDefinitionSchema(path string, types map[string]ast.Expr) (schema oasSchema, ok bool) {
	name, required := "", []string(nil)
	switch strings.TrimSuffix(path, "/{id}") {
	case "/api/v1/analysis/rca-mappings":
		// provider and entity_id, or node_id in their place.
		name, required = "rcaMappingDefinition", []string{"decision", "dependency"}
	case "/api/v1/analysis/rca-metric-kinds":
		name, required = "rcaMetricKindDefinition", []string{"kind", "metric", "source_id"}
	default:
		return oasSchema{}, false
	}
	schema = openAPISchemaForASTType(explicitOpenAPITypeExpression(name), types, map[string]bool{}, 0)
	schema.Required = required
	return schema, true
}

// applyRCADefinitionContract says what a root-cause decision holds where it is
// returned, that the list is one, and that a deletion takes its revision from the
// query and no body. One handler serves every kind of analytical definition, so
// inference sees none of it.
func applyRCADefinitionContract(route discoveredRoute, contract *inferredRouteContract, types map[string]ast.Expr) {
	definition, ok := rcaDefinitionSchema(route.Path, types)
	if !ok {
		return
	}
	if route.Method == http.MethodDelete {
		contract.RequestBody = nil
	}
	if contract.RequestBody != nil {
		// Inference takes no field of a request for required.
		for _, body := range contract.RequestBody.Content {
			sent := body.Schema.Properties["definition"]
			sent.Required = definition.Required
			body.Schema.Properties["definition"] = sent
		}
	}
	for media, body := range contract.Responses["200"].Content {
		if body.Schema.Properties == nil {
			continue
		}
		row := body.Schema
		row.Properties = maps.Clone(row.Properties)
		row.Properties["definition"] = definition
		if route.Method == http.MethodGet && !strings.HasSuffix(route.Path, "/{id}") {
			body.Schema = oasSchema{Type: "array", Items: &row}
		} else {
			body.Schema = row
		}
		contract.Responses["200"].Content[media] = body
	}
}

func closeAnalysisRequestSchema(schema *oasSchema) {
	if schema == nil {
		return
	}
	// Unlike historical reads, authored closed analytical requests reject null
	// for every present field, including optional identity pointers.
	schema.Nullable = false
	if schema.Type == "object" && schema.Properties != nil {
		schema.AdditionalProperties = boolPointer(false)
		for name, property := range schema.Properties {
			closeAnalysisRequestSchema(&property)
			schema.Properties[name] = property
		}
	}
	closeAnalysisRequestSchema(schema.Items)
	if value, ok := schema.AdditionalProperties.(*oasSchema); ok {
		closeAnalysisRequestSchema(value)
	}
}
