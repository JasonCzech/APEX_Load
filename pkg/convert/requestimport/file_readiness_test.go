package requestimport

import (
	"reflect"
	"testing"

	"github.com/jasonczech/apexload/pkg/convert/importreview"
	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestPrepareMissingFileBindingsWalksLifecycleControlAndSequenceSurfaces(t *testing.T) {
	t.Parallel()
	script := &dsl.Script{
		GeneratedFrom: "contract",
		Init: []dsl.Action{{
			Name: "init sequence",
			Type: "http_sequence",
			Params: map[string]any{
				"requests": []map[string]any{{
					"name":   "map child",
					"method": "POST",
					"target": "/init",
					"body":   "{{file.init_asset}}",
				}},
			},
		}},
		Actions: []dsl.Action{{
			Name: "control",
			Type: "control_if",
			Control: &dsl.ControlFlow{
				Else: []dsl.Action{{
					Name: "typed sequence",
					Type: "http_sequence",
					Params: map[string]any{
						"requests": []dsl.Action{{
							Name:   "typed child",
							Method: "POST",
							Target: "/main",
							Body:   "{{file.main_asset}}",
						}},
					},
				}},
			},
		}},
		Teardown: []dsl.Action{{
			Name:   "teardown",
			Type:   "request",
			Method: "POST",
			Target: "/finish",
			Body:   "{{file.finish_asset}}",
		}},
	}

	findings, err := prepareMissingFileBindings(script)
	if err != nil {
		t.Fatal(err)
	}
	var sourceNames []string
	for _, source := range script.DataSources {
		sourceNames = append(sourceNames, source.Name)
		if source.InlineData != MissingFilePlaceholder {
			t.Fatalf("source %q inline_data = %q", source.Name, source.InlineData)
		}
	}
	if want := []string{"finish_asset", "init_asset", "main_asset"}; !reflect.DeepEqual(sourceNames, want) {
		t.Fatalf("file sources = %#v, want %#v", sourceNames, want)
	}

	gotPaths := make([]string, 0, len(findings))
	for _, finding := range findings {
		gotPaths = append(gotPaths, finding.ActionPath)
		if finding.Code != "import_missing_file_bindings" {
			t.Fatalf("finding = %#v", finding)
		}
	}
	wantPaths := []string{
		"actions[0].control.else[0]",
		"init[0]",
		"teardown[0]",
	}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Fatalf("finding paths = %#v, want %#v", gotPaths, wantPaths)
	}
	for path, metadata := range map[string]map[string]any{
		"init":     script.Init[0].Metadata,
		"nested":   script.Actions[0].Control.Else[0].Metadata,
		"teardown": script.Teardown[0].Metadata,
	} {
		if metadata["execution_blocker"] != "import_missing_file_bindings" {
			t.Fatalf("%s metadata = %#v", path, metadata)
		}
	}
}

func TestPrepareMissingFileBindingsDoesNotDoubleCountSequenceChildren(t *testing.T) {
	t.Parallel()
	script := &dsl.Script{
		GeneratedFrom: "contract",
		Actions: []dsl.Action{{
			Name: "sequence",
			Type: "http_sequence",
			Params: map[string]any{
				"request_label": "{{file.payload}}",
				"requests": []any{
					map[string]any{"name": "one", "target": "{{file.payload}}"},
					map[string]any{"name": "two", "body": "{{file.payload}}"},
				},
			},
		}},
	}

	findings, err := prepareMissingFileBindings(script)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].ActionPath != "actions[0]" {
		t.Fatalf("findings = %#v", findings)
	}
	missing, _ := script.Actions[0].Metadata["missing_file_bindings"].([]string)
	if !reflect.DeepEqual(missing, []string{"payload"}) {
		t.Fatalf("missing_file_bindings = %#v", script.Actions[0].Metadata["missing_file_bindings"])
	}
}

func TestPrepareMissingFileBindingsClearsGateOnceBound(t *testing.T) {
	t.Parallel()
	script := &dsl.Script{
		GeneratedFrom: "contract",
		Actions: []dsl.Action{{
			Name:   "upload",
			Type:   "request",
			Method: "POST",
			Target: "/upload",
			Body:   "{{file.upload_doc}}",
		}},
	}

	findings, err := prepareMissingFileBindings(script)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Code != "import_missing_file_bindings" {
		t.Fatalf("initial findings = %#v", findings)
	}
	if len(script.DataSources) != 1 || script.DataSources[0].InlineData != MissingFilePlaceholder {
		t.Fatalf("initial data sources = %#v", script.DataSources)
	}

	script.DataSources[0].StorageRef = "file://assets/upload_doc"
	findings, err = prepareMissingFileBindings(script)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected 0 findings after binding, got %#v", findings)
	}
	if script.DataSources[0].InlineData != "" {
		t.Fatalf("placeholder inline_data should be cleared, got %q", script.DataSources[0].InlineData)
	}
	if _, ok := script.Actions[0].Metadata["missing_file_bindings"]; ok {
		t.Fatalf("missing_file_bindings should be removed, metadata=%#v", script.Actions[0].Metadata)
	}
	if _, ok := script.Actions[0].Metadata["import_review"]; ok {
		t.Fatalf("import_review should be removed, metadata=%#v", script.Actions[0].Metadata)
	}
	remainingFindings, err := importreview.FindingsFromScript(script)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range remainingFindings {
		if f.Code == "import_missing_file_bindings" {
			t.Fatalf("unexpected remaining blocker finding: %#v", f)
		}
	}
}

func TestPrepareMissingFileBindingsKeepsGateForRemainingFiles(t *testing.T) {
	t.Parallel()
	script := &dsl.Script{
		GeneratedFrom: "contract",
		Actions: []dsl.Action{{
			Name:   "upload two",
			Type:   "request",
			Method: "POST",
			Target: "/upload",
			Body:   "{{file.first}} {{file.second}}",
		}},
	}

	if _, err := prepareMissingFileBindings(script); err != nil {
		t.Fatal(err)
	}
	script.DataSources[0].StorageRef = "file://assets/first"
	findings, err := prepareMissingFileBindings(script)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Code != "import_missing_file_bindings" {
		t.Fatalf("expected 1 finding for remaining unbound file, got %#v", findings)
	}
	missing, _ := script.Actions[0].Metadata["missing_file_bindings"].([]string)
	if !reflect.DeepEqual(missing, []string{"second"}) {
		t.Fatalf("missing_file_bindings = %#v, want [second]", missing)
	}
}

func TestPrepareMissingFileBindingsKeepsOtherReviewReasons(t *testing.T) {
	t.Parallel()
	script := &dsl.Script{
		GeneratedFrom: "contract",
		Actions: []dsl.Action{{
			Name:   "upload",
			Type:   "request",
			Method: "POST",
			Target: "/upload",
			Body:   "{{file.upload_doc}}",
			Metadata: map[string]any{
				"import_review": map[string]any{
					"version":      1,
					"reason_codes": []string{"other_reason"},
				},
			},
		}},
	}

	if _, err := prepareMissingFileBindings(script); err != nil {
		t.Fatal(err)
	}
	script.DataSources[0].StorageRef = "file://assets/upload_doc"
	findings, err := prepareMissingFileBindings(script)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected 0 findings after binding, got %#v", findings)
	}
	if _, ok := script.Actions[0].Metadata["missing_file_bindings"]; ok {
		t.Fatalf("missing_file_bindings should be removed, metadata=%#v", script.Actions[0].Metadata)
	}
	if _, ok := script.Actions[0].Metadata["import_review"]; !ok {
		t.Fatalf("import_review with other_reason must be kept, metadata=%#v", script.Actions[0].Metadata)
	}
}

func TestReconcileMissingFileBindingsClearsJMeterReviewGateOnlyWhenResolved(t *testing.T) {
	t.Parallel()
	script := &dsl.Script{
		GeneratedFrom: "jmeter",
		DataSources: []dsl.DataSource{{
			Name:       "payload",
			Type:       "file",
			InlineData: MissingFilePlaceholder,
			Encoding:   "text",
		}},
		Actions: []dsl.Action{{
			Name:   "Upload",
			Type:   "request",
			Method: "POST",
			Target: "/upload",
			Params: map[string]any{"file": map[string]any{"value": "{{file.payload}}"}},
			Metadata: map[string]any{
				"execution_blocker": "import_review_required",
				"import_review": map[string]any{
					"version":      1,
					"source":       "jmeter",
					"reason_codes": []string{"import_missing_file_bindings"},
					"source_refs":  []string{"test.jmx"},
					"resolution":   "replace_behavior_and_remove_gate",
				},
			},
		}, {
			Name:   "UploadWithOtherGate",
			Type:   "request",
			Method: "POST",
			Target: "/upload2",
			Params: map[string]any{"file": map[string]any{"value": "{{file.payload}}"}},
			Metadata: map[string]any{
				"execution_blocker": "import_review_required",
				"import_review": map[string]any{
					"version":      1,
					"source":       "jmeter",
					"reason_codes": []string{"import_missing_file_bindings", "unsupported_jmeter_processor"},
					"source_refs":  []string{"test.jmx"},
					"resolution":   "replace_behavior_and_remove_gate",
				},
			},
		}},
	}

	script.DataSources[0].StorageRef = "file:///assets/payload.bin"
	if err := ReconcileMissingFileBindings(script); err != nil {
		t.Fatalf("ReconcileMissingFileBindings: %v", err)
	}
	if _, hasBlocker := script.Actions[0].Metadata["execution_blocker"]; hasBlocker {
		t.Fatalf("expected JMeter execution_blocker cleared when file binding was sole reason, metadata=%#v", script.Actions[0].Metadata)
	}
	if _, hasReview := script.Actions[0].Metadata["import_review"]; hasReview {
		t.Fatalf("expected import_review cleared when file binding was sole reason, metadata=%#v", script.Actions[0].Metadata)
	}
	if got := script.Actions[1].Metadata["execution_blocker"]; got != "import_review_required" {
		t.Fatalf("expected execution_blocker preserved when unsupported_jmeter_processor remains, metadata=%#v", script.Actions[1].Metadata)
	}
	review1, _ := script.Actions[1].Metadata["import_review"].(map[string]any)
	if review1 == nil {
		t.Fatalf("expected import_review preserved on second action")
	}
}

func TestClearResolvedFileBindingGatesDoesNotAddFirstTimeGates(t *testing.T) {
	t.Parallel()
	script := &dsl.Script{
		GeneratedFrom: "custom",
		DataSources: []dsl.DataSource{{
			Name:       "users",
			Type:       "csv",
			InlineData: "id\n1\n",
		}, {
			Name:       "bound_doc",
			Type:       "file",
			InlineData: MissingFilePlaceholder,
			Encoding:   "text",
			StorageRef: "file:///assets/bound.bin",
		}},
		Actions: []dsl.Action{{
			Name:   "UngatedRef",
			Type:   "request",
			Method: "POST",
			Target: "/ungated",
			Body:   "{{file.users}}",
		}, {
			Name:   "PreviouslyGated",
			Type:   "request",
			Method: "POST",
			Target: "/gated",
			Body:   "{{file.bound_doc}}",
			Metadata: map[string]any{
				"execution_blocker":     "import_missing_file_bindings",
				"missing_file_bindings": []string{"bound_doc"},
				"import_review": map[string]any{
					"version":      1,
					"source":       "custom",
					"reason_codes": []string{"missing_file_binding"},
				},
			},
		}},
	}
	if err := ClearResolvedFileBindingGates(script); err != nil {
		t.Fatalf("ClearResolvedFileBindingGates: %v", err)
	}
	if len(script.DataSources) != 2 {
		t.Fatalf("len(DataSources) = %d, want 2 (must not synthesize placeholder on save)", len(script.DataSources))
	}
	if script.DataSources[1].InlineData != "" {
		t.Fatalf("expected bound placeholder cleared, got %q", script.DataSources[1].InlineData)
	}
	if script.Actions[0].Metadata != nil {
		t.Fatalf("ungated action should receive no metadata, got %#v", script.Actions[0].Metadata)
	}
	if _, hasBlocker := script.Actions[1].Metadata["execution_blocker"]; hasBlocker {
		t.Fatalf("expected execution_blocker cleared on resolved gated action, got %#v", script.Actions[1].Metadata)
	}
}

func TestClearResolvedFileBindingGatesHandlesOpenAPIMultipartBinaryReason(t *testing.T) {
	t.Parallel()
	script := &dsl.Script{
		GeneratedFrom: "openapi",
		DataSources: []dsl.DataSource{{
			Name:       "document",
			Type:       "file",
			StorageRef: "file:///assets/document.bin",
			Encoding:   "text",
		}},
		Actions: []dsl.Action{{
			Name:   "UploadClean",
			Type:   "request",
			Method: "POST",
			Target: "/documents",
			Body:   "{{file.document}}",
			Metadata: map[string]any{
				"execution_blocker":     "import_review_required",
				"execution_blockers":    []string{"import_missing_file_bindings", "import_review_required"},
				"missing_file_bindings": []string{"document"},
				"import_review": map[string]any{
					"version":      1,
					"source":       "openapi",
					"reason_codes": []string{"multipart_binary_binding_required"},
				},
			},
		}, {
			Name:   "UploadWithComplexSibling",
			Type:   "request",
			Method: "POST",
			Target: "/documents-complex",
			Body:   "{{file.document}}",
			Metadata: map[string]any{
				"execution_blocker":     "import_review_required",
				"execution_blockers":    []string{"import_missing_file_bindings", "import_review_required"},
				"missing_file_bindings": []string{"document"},
				"import_review": map[string]any{
					"version":      1,
					"source":       "openapi",
					"reason_codes": []string{"multipart_binary_binding_required", "unsupported_multipart_complex_encoding"},
				},
			},
		}},
	}
	if err := ClearResolvedFileBindingGates(script); err != nil {
		t.Fatalf("ClearResolvedFileBindingGates: %v", err)
	}
	if _, hasBlocker := script.Actions[0].Metadata["execution_blocker"]; hasBlocker {
		t.Fatalf("expected clean OpenAPI upload blocker cleared, got %#v", script.Actions[0].Metadata)
	}
	if _, hasReview := script.Actions[0].Metadata["import_review"]; hasReview {
		t.Fatalf("expected clean OpenAPI import_review cleared, got %#v", script.Actions[0].Metadata)
	}
	if got := script.Actions[1].Metadata["execution_blocker"]; got != "import_review_required" {
		t.Fatalf("expected import_review_required preserved alongside sibling reason, got %#v", script.Actions[1].Metadata)
	}
	review1, _ := script.Actions[1].Metadata["import_review"].(map[string]any)
	reasons, _ := review1["reason_codes"].([]string)
	if len(reasons) != 1 || reasons[0] != "unsupported_multipart_complex_encoding" {
		t.Fatalf("remaining reason_codes = %#v, want [unsupported_multipart_complex_encoding]", reasons)
	}
}
