package requestimport

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/convert/diag"
	"github.com/jasonczech/apexload/pkg/convert/importreview"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/dslwalk"
)

const MissingFilePlaceholder = "[APEXLOAD_IMPORT_FILE_PLACEHOLDER]"

var importFileReferencePattern = regexp.MustCompile(`\{\{\s*file\.([^{}\s]+)\s*\}\}`)

func prepareMissingFileBindings(script *dsl.Script) ([]importreview.Finding, error) {
	if script == nil {
		return nil, nil
	}
	sourceIndex := make(map[string]int, len(script.DataSources))
	unbound := make(map[string]struct{})
	for index := range script.DataSources {
		source := &script.DataSources[index]
		if !strings.EqualFold(strings.TrimSpace(source.Type), "file") {
			continue
		}
		name := strings.TrimSpace(source.Name)
		if name == "" {
			continue
		}
		sourceIndex[name] = index
		if (strings.TrimSpace(source.Path) != "" || strings.TrimSpace(source.StorageRef) != "") &&
			IsImportFilePlaceholder(source.InlineData) {
			source.InlineData = ""
			if strings.EqualFold(strings.TrimSpace(source.Encoding), "text") {
				source.Encoding = ""
			}
		}
		if strings.TrimSpace(source.Path) == "" &&
			strings.TrimSpace(source.StorageRef) == "" &&
			(strings.TrimSpace(source.InlineData) == "" || IsImportFilePlaceholder(source.InlineData)) {
			if strings.TrimSpace(source.InlineData) == "" {
				source.InlineData = MissingFilePlaceholder
			}
			source.Encoding = "text"
			unbound[name] = struct{}{}
		}
	}

	refsByPath := make(map[string][]string)
	allRefs := make(map[string]struct{})
	if err := dslwalk.Walk(script, func(ref dslwalk.SurfaceRef) error {
		refs := surfaceFileReferences(ref)
		if len(refs) == 0 {
			return nil
		}
		// http_sequence requests are untyped children of one executable action.
		// Keep the existing durable-gate placement on that containing action
		// while scanning each child as its own request surface.
		ownerPath := ref.OwnerPath
		refsByPath[ownerPath] = uniqueSorted(append(refsByPath[ownerPath], refs...))
		for _, name := range refs {
			allRefs[name] = struct{}{}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var missingSources []string
	for name := range allRefs {
		if _, exists := sourceIndex[name]; exists {
			continue
		}
		missingSources = append(missingSources, name)
	}
	sort.Strings(missingSources)
	for _, name := range missingSources {
		sourceIndex[name] = len(script.DataSources)
		script.DataSources = append(script.DataSources, dsl.DataSource{
			Name:       name,
			Type:       "file",
			InlineData: MissingFilePlaceholder,
			Encoding:   "text",
			Strategy:   "sequential",
		})
		unbound[name] = struct{}{}
	}

	var findings []importreview.Finding
	if err := dslwalk.Walk(script, func(surface dslwalk.SurfaceRef) error {
		if surface.Kind != dslwalk.ActionSurface {
			return nil
		}
		ref := dslwalk.ActionRef{
			Phase:  surface.Phase,
			Path:   surface.Path,
			Depth:  surface.Depth,
			Action: surface.Action,
		}
		var missing []string
		for _, name := range refsByPath[ref.Path] {
			if _, needsBinding := unbound[name]; needsBinding {
				missing = append(missing, name)
			}
		}
		missing = uniqueSorted(missing)
		if len(missing) == 0 {
			if len(refsByPath[ref.Path]) > 0 {
				clearResolvedFileBindingGate(ref.Action)
			}
			return nil
		}
		if ref.Action.Metadata == nil {
			ref.Action.Metadata = make(map[string]any)
		}
		ref.Action.Metadata["missing_file_bindings"] = missing
		if _, alreadyDefined := ref.Action.Metadata["import_review"]; !alreadyDefined {
			ref.Action.Metadata["import_review"] = map[string]any{
				"version":      1,
				"source":       importSource(script),
				"reason_codes": []string{"missing_file_binding"},
				"source_refs":  []string{ref.Path},
				"resolution":   "bind_file_assets_and_remove_gate",
			}
		}
		finding := importreview.Finding{
			Code:       "import_missing_file_bindings",
			Severity:   diag.Blocker,
			Element:    firstNonEmpty(ref.Action.Name, "request"),
			Detail:     fmt.Sprintf("%d file asset binding(s) must be supplied before execution", len(missing)),
			Location:   ref.Path,
			ActionPath: ref.Path,
			Gate:       importreview.GateExecution,
		}
		importreview.ApplyToAction(ref.Action, []importreview.Finding{finding})
		findings = append(findings, finding)
		return nil
	}); err != nil {
		return nil, err
	}
	return importreview.NormalizeFindings(findings), nil
}

// ReconcileMissingFileBindings refreshes missing-file bindings across the
// script's file data sources and clears resolved missing-file review gates once
// every referenced file asset is bound.
func ReconcileMissingFileBindings(script *dsl.Script) error {
	if script == nil {
		return nil
	}
	findings, err := prepareMissingFileBindings(script)
	if err != nil {
		return err
	}
	return importreview.ApplyToScript(script, findings)
}

// ClearResolvedFileBindingGates strips placeholders on bound file sources and
// narrows or clears existing missing-file review gates once their referenced
// file assets are bound, without creating new data sources or first-time gates.
func ClearResolvedFileBindingGates(script *dsl.Script) error {
	if script == nil {
		return nil
	}
	boundFiles := make(map[string]struct{}, len(script.DataSources))
	unboundFiles := make(map[string]struct{})
	for index := range script.DataSources {
		source := &script.DataSources[index]
		if !strings.EqualFold(strings.TrimSpace(source.Type), "file") {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(source.Name))
		if key == "" {
			continue
		}
		if (strings.TrimSpace(source.Path) != "" || strings.TrimSpace(source.StorageRef) != "") &&
			IsImportFilePlaceholder(source.InlineData) {
			source.InlineData = ""
			if strings.EqualFold(strings.TrimSpace(source.Encoding), "text") {
				source.Encoding = ""
			}
		}
		if strings.TrimSpace(source.Path) == "" &&
			strings.TrimSpace(source.StorageRef) == "" &&
			(strings.TrimSpace(source.InlineData) == "" || IsImportFilePlaceholder(source.InlineData)) {
			unboundFiles[key] = struct{}{}
			continue
		}
		boundFiles[key] = struct{}{}
	}
	refsByPath := make(map[string][]string)
	if err := dslwalk.Walk(script, func(ref dslwalk.SurfaceRef) error {
		refs := surfaceFileReferences(ref)
		if len(refs) == 0 {
			return nil
		}
		refsByPath[ref.OwnerPath] = uniqueSorted(append(refsByPath[ref.OwnerPath], refs...))
		return nil
	}); err != nil {
		return err
	}
	return dslwalk.Walk(script, func(surface dslwalk.SurfaceRef) error {
		if surface.Kind != dslwalk.ActionSurface || surface.Action == nil || surface.Action.Metadata == nil {
			return nil
		}
		hadMissingFileCode := actionHasMissingFileCode(surface.Action.Metadata)
		_, hasMissingList := surface.Action.Metadata["missing_file_bindings"]
		if !hadMissingFileCode && !hasMissingList {
			return nil
		}
		var remaining []string
		for _, name := range refsByPath[surface.Path] {
			key := strings.ToLower(strings.TrimSpace(name))
			if key == "" {
				continue
			}
			if _, stillUnbound := unboundFiles[key]; stillUnbound {
				remaining = append(remaining, name)
				continue
			}
			if _, bound := boundFiles[key]; !bound {
				remaining = append(remaining, name)
			}
		}
		remaining = uniqueSorted(remaining)
		if len(remaining) == 0 {
			clearResolvedFileBindingGate(surface.Action)
			return nil
		}
		if hasMissingList || len(remaining) > 0 {
			surface.Action.Metadata["missing_file_bindings"] = remaining
		}
		return nil
	})
}

func actionHasMissingFileCode(metadata map[string]any) bool {
	if metadata == nil {
		return false
	}
	isMissingFileCode := func(code string) bool {
		return code == "missing_file_binding" ||
			code == "import_missing_file_bindings" ||
			code == "multipart_binary_binding_required"
	}
	if isMissingFileCode(dslwalk.MetadataString(metadata, "execution_blocker")) {
		return true
	}
	for _, code := range dslwalk.MetadataStrings(metadata, "execution_blockers") {
		if isMissingFileCode(code) {
			return true
		}
	}
	if review, ok := metadata["import_review"].(map[string]any); ok {
		for _, code := range dslwalk.MetadataStrings(review, "reason_codes") {
			if isMissingFileCode(code) {
				return true
			}
		}
	}
	return false
}

// clearResolvedFileBindingGate removes the missing-file gate an earlier pass
// set, once every file the action references is bound. Other review reasons
// and blockers on the action are left untouched.
func clearResolvedFileBindingGate(action *dsl.Action) {
	if action == nil || action.Metadata == nil {
		return
	}
	hadMissingFileCode := actionHasMissingFileCode(action.Metadata)
	delete(action.Metadata, "missing_file_bindings")
	importreview.RemoveActionCodes(action, func(code string) bool {
		return code == "missing_file_binding" ||
			code == "import_missing_file_bindings" ||
			code == "multipart_binary_binding_required"
	})
	if hadMissingFileCode &&
		action.Metadata["import_review"] == nil &&
		len(dslwalk.MetadataStrings(action.Metadata, "review_reasons")) == 0 &&
		dslwalk.MetadataString(action.Metadata, "review_gate") == "" {
		importreview.RemoveActionCodes(action, func(code string) bool {
			return code == "import_review_required"
		})
	}
}

func surfaceFileReferences(ref dslwalk.SurfaceRef) []string {
	if ref.Action != nil {
		action := *ref.Action
		if ref.Kind == dslwalk.ActionSurface &&
			strings.EqualFold(strings.TrimSpace(action.Type), "http_sequence") {
			action.Params = paramsWithoutSequenceRequests(action.Params)
		}
		return actionFileReferences(&action)
	}
	if ref.Request == nil {
		return nil
	}
	payload, err := json.Marshal(ref.Request)
	if err != nil {
		return nil
	}
	var action dsl.Action
	if err := json.Unmarshal(payload, &action); err != nil {
		return nil
	}
	return actionFileReferences(&action)
}

func paramsWithoutSequenceRequests(params map[string]any) map[string]any {
	if len(params) == 0 {
		return nil
	}
	out := make(map[string]any, len(params))
	for name, value := range params {
		if name != "requests" {
			out[name] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// IsImportFilePlaceholder reports whether value is an internal placeholder
// inserted when an imported file reference could not be materialized inline.
func IsImportFilePlaceholder(value string) bool {
	value = strings.TrimSpace(value)
	if value == MissingFilePlaceholder {
		return true
	}
	// Staged adopters historically emitted source-specific sentinels. Treat
	// those internal APEXLOAD file placeholders as unbound while normalizing
	// the finalized draft to the shared sentinel.
	return strings.HasPrefix(value, "[APEXLOAD_") &&
		strings.HasSuffix(value, "_FILE_PLACEHOLDER]")
}

func importSource(script *dsl.Script) string {
	if script == nil {
		return "import"
	}
	if source := strings.TrimSpace(script.GeneratedFrom); source != "" {
		return source
	}
	if script.Metadata != nil && script.Metadata.Import != nil {
		if source := strings.TrimSpace(script.Metadata.Import.Source); source != "" {
			return source
		}
	}
	return "import"
}

func actionFileReferences(action *dsl.Action) []string {
	if action == nil {
		return nil
	}
	values := []string{
		action.Target,
		action.Selector,
		action.Value,
		action.Body,
		action.BodyFile,
	}
	for name, value := range action.Headers {
		values = append(values, name, value)
	}
	for _, header := range action.HeaderList {
		values = append(values, header.Name, header.Value)
	}
	if action.Auth != nil {
		values = append(values, action.Auth.Username, action.Auth.Password, action.Auth.Token, action.Auth.Domain)
	}
	if len(action.Params) != 0 {
		if encoded, err := json.Marshal(action.Params); err == nil {
			values = append(values, string(encoded))
		}
	}
	set := make(map[string]struct{})
	for _, value := range values {
		for _, match := range importFileReferencePattern.FindAllStringSubmatch(value, -1) {
			if len(match) == 2 {
				if name := strings.TrimSpace(match[1]); name != "" {
					set[name] = struct{}{}
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
