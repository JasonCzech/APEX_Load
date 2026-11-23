package api

import (
	"os"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

// Every operation whose handler answers a scenario deleted while it saved
// with 409 (writeScenarioDeletedConflict) lists 409 in the generated
// contract, in both copies of it.
func TestScenarioDeletedConflictOperationsList409(t *testing.T) {
	operations := map[string][]string{
		"/api/v1/capacity/timeslots":                      {"post"},
		"/api/v1/capacity/timeslots/{id}":                 {"put"},
		"/api/v1/execution-plans":                         {"post"},
		"/api/v1/execution-plans/{id}":                    {"put"},
		"/api/v1/projects/{id}/scenario-drafts":           {"post"},
		"/api/v1/projects/{id}/scenario-drafts/{draftID}": {"put"},
		"/api/v1/results/import":                          {"post"},
		"/api/v1/scenarios/{id}/schedules":                {"post"},
		"/api/v1/scenarios/{id}/schedules/{schedule_id}":  {"put"},
	}
	for _, source := range []string{swaggerOutputPath, swaggerEmbedOutputPath} {
		data, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		var spec struct {
			Paths map[string]map[string]struct {
				Responses map[string]any `yaml:"responses"`
			} `yaml:"paths"`
		}
		if err := yaml.Unmarshal(data, &spec); err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		for path, methods := range operations {
			for _, method := range methods {
				operation, ok := spec.Paths[path][method]
				if !ok {
					t.Errorf("%s: no %s %s", source, method, path)
					continue
				}
				if _, ok := operation.Responses["409"]; !ok {
					t.Errorf("%s: %s %s does not list 409", source, method, path)
				}
			}
		}
	}
}
