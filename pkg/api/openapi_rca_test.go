package api

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

type rcaContractOperation struct {
	RequestBody struct {
		Content map[string]struct {
			Schema struct {
				Required []string `yaml:"required"`
			} `yaml:"schema"`
		} `yaml:"content"`
	} `yaml:"requestBody"`
	Responses map[string]any `yaml:"responses"`
}

func rcaContract(t *testing.T) map[string]map[string]rcaContractOperation {
	t.Helper()
	data, err := os.ReadFile(swaggerOutputPath)
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]rcaContractOperation `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	for path := range spec.Paths {
		if !strings.Contains(path, "root-cause") && !strings.HasSuffix(path, "/provisional-analysis") {
			delete(spec.Paths, path)
		}
	}
	return spec.Paths
}

// openRecord finds the first object in a schema that says nothing of its fields.
func openRecord(schema any, at string) string {
	switch schema := schema.(type) {
	case map[string]any:
		if open, _ := schema["additionalProperties"].(bool); open && schema["properties"] == nil {
			return at
		}
		for name, inner := range schema {
			// It names itself, as the epochs before the last.
			if name == "prior_epochs" {
				continue
			}
			if found := openRecord(inner, at+"/"+name); found != "" {
				return found
			}
		}
	case []any:
		for _, inner := range schema {
			if found := openRecord(inner, at); found != "" {
				return found
			}
		}
	}
	return ""
}

// No record of a root-cause response is published as an object of anything.
func TestRCAResponsesNameTheirFields(t *testing.T) {
	paths := rcaContract(t)
	if len(paths) < 15 {
		t.Fatalf("%d root-cause paths", len(paths))
	}
	for path, methods := range paths {
		for method, operation := range methods {
			if at := openRecord(any(operation.Responses), ""); at != "" {
				t.Errorf("%s %s: %s has no fields", method, path, at)
			}
		}
	}
}

func TestRCAOperationsNameTheirRefusalsAndRequiredFields(t *testing.T) {
	paths := rcaContract(t)
	const run = "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}"
	for path, methods := range paths {
		if !strings.HasPrefix(path, run) {
			continue
		}
		for method, operation := range methods {
			if operation.Responses["404"] == nil {
				t.Errorf("%s %s has no 404 for an analysis that is not there", method, path)
			}
		}
	}
	for path, method := range map[string]string{"/bundle": "get", "/narration-check": "post", "/critiques": "post", "/verdicts": "post"} {
		if paths[run+path][method].Responses["409"] == nil {
			t.Errorf("%s %s has no 409 for an analysis that has not completed", method, path)
		}
	}
	for path, want := range map[string][]string{
		run + "/verdicts":        {"verdict"},
		run + "/critiques":       {"narrative"},
		run + "/narration-check": {"narrative"},
		"/api/v1/projects/{id}/root-cause/accepted-causes": {"cause_key", "expires_at", "reason"},
	} {
		method := strings.ToLower(http.MethodPost)
		if strings.HasSuffix(path, "/accepted-causes") {
			method = "put"
		}
		if got := paths[path][method].RequestBody.Content["application/json"].Schema.Required; !slices.Equal(got, want) {
			t.Errorf("%s %s requires %v, want %v", method, path, got, want)
		}
	}
}
