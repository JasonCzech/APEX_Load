package importreview

import (
	"github.com/jasonczech/apexload/pkg/dsl"
	"strings"
)

func EnsureCredentialPreservingImportMetadata(script *dsl.Script, sourceProfile string) {
	if script == nil {
		return
	}
	sourceProfile = strings.TrimSpace(sourceProfile)
	if script.Metadata == nil {
		script.Metadata = &dsl.ScriptMetadata{}
	}
	if script.Metadata.Import == nil {
		script.Metadata.Import = &dsl.ImportMetadata{}
	}
	if strings.TrimSpace(script.Metadata.Import.Source) == "" {
		script.Metadata.Import.Source = sourceProfile
	}
	MarkCredentialPreservingImportScript(script)
}

func IsCredentialPreservingImport(script *dsl.Script) bool {
	if script == nil || script.Metadata == nil || script.Metadata.Import == nil ||
		strings.TrimSpace(script.Metadata.Import.Source) == "" {
		return false
	}
	policy, _ := script.Metadata.Import.Preserved[dsl.ImportPreservedCredentialPolicyKey].(string)
	return strings.EqualFold(
		strings.TrimSpace(policy),
		dsl.ImportPreservedCredentialPolicyPreserve,
	)
}

func ValidateStoredExecutionScript(script *dsl.Script) []string {
	var issues []string
	if IsCredentialPreservingImport(script) {
		issues = dsl.ValidateScriptIssuesWithPreservedImportCredentials(script)
	} else {
		issues = dsl.ValidateScriptIssues(script)
	}
	return WithLiveTableDeclarationIssues(script, issues)
}

// LiveTableDeclarationIssues, set by the controller, reports live_table
// declarations the controller could not turn into a run binding (option
// ranges and cross-field rules the DSL does not own). It is nil in packages
// that do not link the controller.
var LiveTableDeclarationIssues func(script *dsl.Script) []string

// WithLiveTableDeclarationIssues appends LiveTableDeclarationIssues to the
// DSL's issues for the script.
func WithLiveTableDeclarationIssues(script *dsl.Script, issues []string) []string {
	if LiveTableDeclarationIssues == nil || script == nil {
		return issues
	}
	return append(issues, LiveTableDeclarationIssues(script)...)
}

func MarkCredentialPreservingImportScript(script *dsl.Script) {
	if script == nil || script.Metadata == nil || script.Metadata.Import == nil ||
		strings.TrimSpace(script.Metadata.Import.Source) == "" {
		return
	}
	if script.Metadata.Import.Preserved == nil {
		script.Metadata.Import.Preserved = make(map[string]any)
	}
	script.Metadata.Import.Preserved[dsl.ImportPreservedCredentialPolicyKey] =
		dsl.ImportPreservedCredentialPolicyPreserve
}
