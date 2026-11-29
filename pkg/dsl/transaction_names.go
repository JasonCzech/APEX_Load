package dsl

import (
	"slices"
	"strings"
)

// ScriptTransactionName describes a named transaction discovered in a script
// and whether the runtime emits a BusinessTransaction metric sample for it.
type ScriptTransactionName struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Emits  bool   `json:"emits"`
	Reason string `json:"reason,omitempty"`
}

const groupedTagDisabledReason = "Tagged steps emit no transaction sample; use a Timed span instead."

// CollectScriptTransactionNames walks script and returns transaction names in
// discovery order, annotated with whether the engine emits a transaction sample
// for each entry. Emitting entries align with pkg/engine's transaction emission
// rules; non-emitting entries represent plain steps carrying a metadata tag.
func CollectScriptTransactionNames(script *Script) []ScriptTransactionName {
	if script == nil {
		return nil
	}
	var out []ScriptTransactionName
	seenEmit := make(map[string]int)
	seenNonEmit := make(map[string]bool)

	addEmit := func(raw, kind string) {
		name := strings.TrimSpace(raw)
		if name == "" {
			return
		}
		key := strings.ToLower(name)
		if _, exists := seenEmit[key]; exists {
			return
		}
		seenEmit[key] = len(out)
		out = append(out, ScriptTransactionName{
			Name:  name,
			Kind:  kind,
			Emits: true,
		})
	}
	addNonEmit := func(raw string) {
		name := strings.TrimSpace(raw)
		if name == "" {
			return
		}
		key := strings.ToLower(name)
		if _, emits := seenEmit[key]; emits || seenNonEmit[key] {
			return
		}
		seenNonEmit[key] = true
		out = append(out, ScriptTransactionName{
			Name:   name,
			Kind:   "grouped_tag",
			Emits:  false,
			Reason: groupedTagDisabledReason,
		})
	}

	autoMode := strings.ToLower(strings.TrimSpace(script.Config.RunLogic.AutoTransactions))
	perAction := autoMode == "per_action"
	hasExplicit := false

	var visit func(actions []Action, inActionsPhase bool)
	visit = func(actions []Action, inActionsPhase bool) {
		for _, action := range actions {
			canonical := CanonicalActionType(strings.ToLower(strings.TrimSpace(action.Type)))
			switch canonical {
			case "source_transaction":
				switch actionSourceTransactionFunction(action) {
				case "lr_start_transaction", "lr_start_sub_transaction", "lr_end_transaction", "lr_end_sub_transaction", "lr_end_sub_trans":
					if name := actionSourceTransactionName(action); name != "" {
						hasExplicit = true
						addEmit(name, "marker")
					}
				case "lr_set_transaction":
					if name := actionSourceSetTransactionName(action); name != "" {
						hasExplicit = true
						addEmit(name, "set")
					}
				}
			case "transaction":
				if name := strings.TrimSpace(action.Name); name != "" {
					hasExplicit = true
					addEmit(name, "marker")
				}
			case "java_vuser_run":
				if emits, _ := action.Metadata["emits_business_transactions"].(bool); emits {
					hasExplicit = true
				}
			case "http_sequence":
				if childNames := HTTPSequenceRequestTransactions(action); len(childNames) > 0 {
					hasExplicit = true
					for _, childName := range childNames {
						addEmit(childName, "sequence_child_tag")
					}
				} else if HTTPSequenceRecordsTransaction(action) {
					hasExplicit = true
					if name := strings.TrimSpace(action.Name); name != "" {
						addEmit(name, "sequence")
					}
				} else if perAction && inActionsPhase {
					for _, child := range httpSequenceChildActions(action) {
						childName := strings.TrimSpace(child.Name)
						if childName == "" {
							childName = strings.TrimSpace(child.Type)
						}
						addEmit(childName, "auto_action")
					}
				}
			case "control_if", "control_loop", "control_switch", "control_parallel", "control_break", "control_continue":
				if action.Control != nil {
					for _, branch := range action.Control.ActionBranches() {
						visit(branch.Actions, inActionsPhase)
					}
				}
				continue
			default:
				if tag := actionPlainTransactionTag(action); tag != "" {
					addNonEmit(tag)
				}
				if perAction && inActionsPhase && !isEngineControlOrMarkerAction(canonical) {
					name := strings.TrimSpace(action.Name)
					if name == "" {
						name = strings.TrimSpace(action.Type)
					}
					addEmit(name, "auto_action")
				}
			}
			if action.Control != nil {
				for _, branch := range action.Control.ActionBranches() {
					visit(branch.Actions, inActionsPhase)
				}
			}
		}
	}

	visit(script.Init, false)
	visit(script.Actions, true)
	visit(script.Teardown, false)

	if len(script.Actions) > 0 && (autoMode == "per_iteration" || ((autoMode == "" || autoMode == "none") && !hasExplicit)) {
		iterName := strings.TrimSpace(script.Name)
		if iterName == "" {
			iterName = "script_iteration"
		}
		addEmit(iterName, "auto_iteration")
	}

	return out
}

// EmittingTransactionNames returns the distinct trimmed transaction names that
// script can emit at runtime, in discovery order (case-insensitively deduped).
func EmittingTransactionNames(script *Script) []string {
	entries := CollectScriptTransactionNames(script)
	if len(entries) == 0 {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Emits {
			out = append(out, entry.Name)
		}
	}
	return out
}

// EmittingTransactionNameSet returns the lowercased set of emitting
// transaction names for fast case-insensitive lookup.
func EmittingTransactionNameSet(script *Script) map[string]string {
	names := EmittingTransactionNames(script)
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]string, len(names))
	for _, name := range names {
		key := strings.ToLower(strings.TrimSpace(name))
		if _, exists := out[key]; !exists {
			out[key] = name
		}
	}
	return out
}

func isEngineControlOrMarkerAction(canonical string) bool {
	if spec, ok := SpecForActionType(canonical); ok && spec.EngineAction() {
		return true
	}
	return slices.Contains([]string{
		"source_transaction",
		"transaction",
		"think_time",
		"set_variable",
		"wait",
		"sync",
		"log",
	}, canonical)
}

func actionSourceTransactionFunction(action Action) string {
	raw, _ := action.Params["function"].(string)
	if strings.TrimSpace(raw) == "" && action.Metadata != nil {
		raw, _ = action.Metadata["source_function"].(string)
	}
	fn := strings.ToLower(strings.TrimSpace(raw))
	if fn == "source_transaction" {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(action.Name)), "end ") {
			return "lr_end_transaction"
		}
		return "lr_start_transaction"
	}
	return fn
}

func actionSourceTransactionName(action Action) string {
	args := actionStringArgs(action)
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		return strings.TrimSpace(args[0])
	}
	return strings.TrimSpace(action.Name)
}

func actionSourceSetTransactionName(action Action) string {
	args := actionStringArgs(action)
	if len(args) > 0 {
		return strings.TrimSpace(args[0])
	}
	return ""
}

func actionStringArgs(action Action) []string {
	if action.Params == nil {
		return nil
	}
	switch raw := action.Params["args"].(type) {
	case []string:
		return raw
	case []any:
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			if s, ok := item.(string); ok {
				out = append(out, s)
			} else {
				out = append(out, "")
			}
		}
		return out
	}
	return nil
}

func actionPlainTransactionTag(action Action) string {
	if action.Metadata == nil {
		return ""
	}
	for _, key := range []string{"source_transaction", "loadrunner_transaction", "transaction"} {
		if raw, ok := action.Metadata[key].(string); ok && strings.TrimSpace(raw) != "" {
			return strings.TrimSpace(raw)
		}
	}
	return ""
}

func httpSequenceChildActions(action Action) []Action {
	if action.Params == nil {
		return nil
	}
	switch requests := action.Params["requests"].(type) {
	case []Action:
		return requests
	case []map[string]any:
		out := make([]Action, 0, len(requests))
		for _, req := range requests {
			name, _ := req["name"].(string)
			typ, _ := req["type"].(string)
			out = append(out, Action{Name: name, Type: typ})
		}
		return out
	case []any:
		out := make([]Action, 0, len(requests))
		for _, item := range requests {
			switch typed := item.(type) {
			case Action:
				out = append(out, typed)
			case map[string]any:
				name, _ := typed["name"].(string)
				typ, _ := typed["type"].(string)
				out = append(out, Action{Name: name, Type: typ})
			}
		}
		return out
	}
	return nil
}
