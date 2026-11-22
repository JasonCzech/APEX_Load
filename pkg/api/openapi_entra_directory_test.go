package api

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestGeneratedOpenAPIDirectoryMappingRevisions(t *testing.T) {
	data, err := GenerateOpenAPIYAML("server.go")
	if err != nil {
		t.Fatal(err)
	}
	var doc oasDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}

	const collection = "/api/v1/auth/directory-mappings"
	const item = collection + "/{id}"
	for _, method := range []string{"patch", "delete"} {
		operation := doc.Paths[item][method]
		header, ok := operationParameter(operation, "header", "If-Match")
		if !ok || !header.Required || header.Schema.Type != "string" {
			t.Errorf("%s If-Match = %#v, want a required string", method, header)
		}
		for _, status := range []string{"403", "409", "412", "428"} {
			schema := operation.Responses[status].Content["application/json"].Schema
			if schema.Ref != "#/components/schemas/ErrorResponse" {
				t.Errorf("%s %s error schema = %#v", method, status, schema)
			}
		}
	}
	for _, tc := range []struct{ path, method, status string }{
		{collection, "post", "201"},
		{item, "get", "200"},
		{item, "patch", "200"},
	} {
		response := doc.Paths[tc.path][tc.method].Responses[tc.status]
		if got := response.Headers["ETag"].Schema.Type; got != "string" {
			t.Errorf("%s %s ETag type = %q", tc.method, tc.path, got)
		}
		properties := response.Content["application/json"].Schema.Properties
		if properties["id"].Type != "string" || properties["revision"].Type != "integer" || properties["grants"].Type != "array" {
			t.Errorf("%s %s response lacks a typed mapping: %#v", tc.method, tc.path, properties)
		}
	}
	responses := doc.Paths[item]["delete"].Responses
	if deleted, ok := responses["204"]; !ok || len(deleted.Content) != 0 || len(deleted.Headers) != 0 {
		t.Errorf("delete response must advertise 204 without a body or ETag: %#v", deleted)
	}
	for _, status := range []string{"200", "2XX"} {
		if _, ok := responses[status]; ok {
			t.Errorf("delete advertises unexpected response %s", status)
		}
	}
}
