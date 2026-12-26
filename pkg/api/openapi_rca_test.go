package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/internal/rcafixture"
	yaml "gopkg.in/yaml.v3"
)

type rcaContractOperation struct {
	RequestBody struct {
		Content map[string]struct {
			Schema struct {
				Required   []string `yaml:"required"`
				Properties map[string]struct {
					Required []string `yaml:"required"`
				} `yaml:"properties"`
			} `yaml:"schema"`
		} `yaml:"content"`
	} `yaml:"requestBody"`
	Responses map[string]any `yaml:"responses"`
}

// untypedValue finds the first value in a schema that says nothing of what it is.
func untypedValue(schema any, at string) string {
	node, _ := schema.(map[string]any)
	properties, _ := node["properties"].(map[string]any)
	for name, inner := range properties {
		if value, _ := inner.(map[string]any); len(value) == 0 {
			return at + "/" + name
		}
		if found := untypedValue(inner, at+"/"+name); found != "" {
			return found
		}
	}
	if node["items"] != nil {
		return untypedValue(node["items"], at)
	}
	return ""
}

// What a mapping or a metric kind decides is published with its fields, going in
// and coming out.
func TestRCADecisionsNameTheirFields(t *testing.T) {
	paths := rcaContract(t)
	for base, required := range map[string][]string{
		"/api/v1/analysis/rca-mappings":     {"dependency", "decision"},
		"/api/v1/analysis/rca-metric-kinds": {"source_id", "metric", "kind"},
	} {
		if len(paths[base]) != 2 || len(paths[base+"/{id}"]) != 3 {
			t.Fatalf("%s: %d and %d operations", base, len(paths[base]), len(paths[base+"/{id}"]))
		}
		for _, path := range []string{base, base + "/{id}"} {
			for method, operation := range paths[path] {
				content, _ := operation.Responses["200"].(map[string]any)
				content, _ = content["content"].(map[string]any)
				content, _ = content["application/json"].(map[string]any)
				answer, _ := content["schema"].(map[string]any)
				if path == base && method == "get" {
					if answer["type"] != "array" {
						t.Errorf("%s %s answers %v, not a list", method, path, answer["type"])
					}
				}
				if at := untypedValue(answer, ""); at != "" || answer == nil {
					t.Errorf("%s %s: the answer's %s has no type", method, path, at)
				}
				if method != "post" && method != "put" {
					if len(operation.RequestBody.Content) != 0 {
						t.Errorf("%s %s takes a body", method, path)
					}
					continue
				}
				if whole := operation.RequestBody.Content["application/json"].Schema.Required; !slices.Contains(whole, "definition") || method == "put" && !slices.Contains(whole, "revision") {
					t.Errorf("%s %s requires %v", method, path, whole)
				}
				got := slices.Clone(operation.RequestBody.Content["application/json"].Schema.Properties["definition"].Required)
				slices.Sort(got)
				slices.Sort(required)
				if !slices.Equal(got, required) {
					t.Errorf("%s %s requires %v of a definition, want %v", method, path, got, required)
				}
			}
		}
	}
	if paths["/api/v1/analysis/rca-mapping-candidates"]["get"].Responses["503"] == nil {
		t.Error("the mapping candidates have no 503 for a store that cannot keep analyses")
	}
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
		if !strings.Contains(path, "root-cause") && !strings.HasSuffix(path, "/provisional-analysis") && !strings.HasPrefix(path, "/api/v1/analysis/rca-") {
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

// misvalued finds the first value of an answer that its published schema does not list.
func misvalued(value, schema any, at string) string {
	node, _ := schema.(map[string]any)
	if values, _ := node["enum"].([]any); len(values) > 0 && value != nil && !slices.Contains(values, value) {
		return fmt.Sprintf("%s is %v, not one of %v", at, value, values)
	}
	switch value := value.(type) {
	case map[string]any:
		properties, _ := node["properties"].(map[string]any)
		for name, inner := range value {
			if found := misvalued(inner, properties[name], at+"/"+name); found != "" {
				return found
			}
		}
	case []any:
		for _, inner := range value {
			if found := misvalued(inner, node["items"], at); found != "" {
				return found
			}
		}
	}
	return ""
}

// Every value an analysis answers with, where the contract lists the values, is listed.
func TestRCAAnswersHoldPublishedValues(t *testing.T) {
	data, err := os.ReadFile(swaggerOutputPath)
	if err != nil {
		t.Fatal(err)
	}
	for name, fields := range rcaContractEnums() {
		for field, values := range fields {
			if len(values) == 0 || slices.Contains(values, "") {
				t.Errorf("%s.%s: %q", name, field, values)
			}
		}
	}
	var spec struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Content map[string]struct {
					Schema map[string]any `yaml:"schema"`
				} `yaml:"content"`
			} `yaml:"responses"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	schema := func(path, method string) map[string]any {
		out := spec.Paths[path][method].Responses["200"].Content["application/json"].Schema
		if out == nil {
			t.Fatalf("no answer of %s %s", method, path)
		}
		return out
	}
	enableSyntheticRCA(t)
	server, store := syntheticRCAServer(t)
	const base = "/api/v1/tests/{id}/archive/root-cause"
	for _, shape := range []rcafixture.Shape{rcafixture.ShapeStep, rcafixture.ShapeHealthy, rcafixture.ShapeGeneratorSaturated} {
		run := syntheticArchive(t, server, store, shape, 1, nil)
		completedRCAAssessment(t, server, run.id, map[string]any{})
		var id string
		for _, path := range []string{base + "/v2", base + "/analyses/{analysis_id}/charts"} {
			reply := timeslotRequest(t, server, http.MethodGet, strings.NewReplacer("{id}", run.id, "{analysis_id}", id).Replace(path), nil)
			var answer any
			if err := json.Unmarshal(reply.Body.Bytes(), &answer); err != nil || reply.Code != http.StatusOK {
				t.Fatalf("%s: %d %v %s", path, reply.Code, err, reply.Body)
			}
			if id == "" {
				id, _ = answer.(map[string]any)["analysis_id"].(string)
			}
			if found := misvalued(answer, schema(path, "get"), ""); found != "" {
				t.Errorf("%s of %s: %s", path, shape, found)
			}
		}
	}
	if misvalued(map[string]any{"state": "odd"}, schema(base+"/v2", "get"), "") == "" {
		t.Error("a value that is not published passes")
	}
}
