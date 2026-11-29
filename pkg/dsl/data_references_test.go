package dsl

import (
	"reflect"
	"testing"
)

func TestScriptDataReferencesFindsTemplatesParametersAndTableSteps(t *testing.T) {
	script := &Script{
		Name:     "Checkout",
		Protocol: "http",
		Parameters: []Parameter{
			{
				Name:       "acct",
				Type:       "file",
				DataSource: "accounts",
				Column:     "iban",
			},
			{
				Name:       "omitted_type",
				Type:       "",
				DataSource: "accounts",
				Column:     "routing",
			},
			{
				Name:       "generated_token",
				Type:       "random_string",
				DataSource: "stale_source",
				Column:     "ignored_col",
			},
			{
				Name:   "static",
				Type:   "list",
				Values: []string{"a", "b"},
			},
		},
		Actions: []Action{
			{
				Name:   "GetUser",
				Type:   "GET",
				Target: "/u/{{data.users.id}}",
				Body:   "{{ data.users.email }} and {{data.users.id}} and {{data.Users.Email}} and {{data.Users.role}}",
			},
			{
				Name:   "PopWork",
				Type:   "live_table",
				Params: map[string]any{"alias": "work", "operation": "pop"},
			},
		},
	}

	got := ScriptDataReferences(script)
	want := []DataAliasReference{
		{
			Alias:            "accounts",
			Columns:          []string{"iban", "routing"},
			ParameterColumns: []string{"iban", "routing"},
			ColumnSpellings:  []string{"iban", "routing"},
		},
		{
			Alias:              "users",
			Columns:            []string{"id", "email", "role"},
			ReadsEachIteration: true,
			// Columns keeps the first spelling; every spelling read is kept here.
			ColumnSpellings: []string{"id", "email", "Email", "role"},
		},
		{
			Alias:          "work",
			UsesTableSteps: true,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ScriptDataReferences() = %#v, want %#v", got, want)
	}
}

func TestScriptDataReferencesIgnoresInlineData(t *testing.T) {
	script := &Script{
		Name:     "Inline",
		Protocol: "http",
		DataSources: []DataSource{
			{
				Name:           "raw",
				Type:           "csv",
				FirstRowHeader: true,
				InlineData:     "note\n{{data.x.y}}\n",
			},
		},
		Actions: []Action{
			{
				Name:   "Open",
				Type:   "GET",
				Target: "/{{data.valid}}", // missing column -> ignored
			},
		},
	}

	if got := ScriptDataReferences(script); len(got) != 0 {
		t.Fatalf("ScriptDataReferences() = %#v, want nil/empty", got)
	}
	if got := ScriptDataReferences(nil); got != nil {
		t.Fatalf("ScriptDataReferences(nil) = %#v, want nil", got)
	}
}

func TestScriptForEachSourcesTraversesAllSectionsAndBranches(t *testing.T) {
	if got := ScriptForEachSources(nil); got != nil {
		t.Fatalf("ScriptForEachSources(nil) = %#v, want nil", got)
	}
	script := &Script{
		Name:     "ForEachSweep",
		Protocol: "http",
		Init: []Action{
			{
				Name: "InitLoop",
				Type: "control_loop",
				Control: &ControlFlow{
					ForEach: &ForEachLoop{Source: "  Seeds  ", Var: "s"},
				},
			},
		},
		Actions: []Action{
			{
				Name: "BranchIf",
				Type: "control_if",
				Control: &ControlFlow{
					Steps: []Action{
						{
							Name: "EmptySourceLoop",
							Type: "control_loop",
							Control: &ControlFlow{
								ForEach: &ForEachLoop{Source: "   ", Var: "e"},
							},
						},
					},
					Else: []Action{
						{
							Name: "NestedLoop",
							Type: "control_loop",
							Control: &ControlFlow{
								ForEach: &ForEachLoop{Source: "Orders", Var: "o"},
								Steps: []Action{
									{
										Name: "DeepLoop",
										Type: "control_loop",
										Control: &ControlFlow{
											ForEach: &ForEachLoop{Source: "LineItems", Var: "li"},
										},
									},
								},
							},
						},
					},
				},
			},
		},
		Teardown: []Action{
			{
				Name: "SwitchCleanup",
				Type: "control_switch",
				Control: &ControlFlow{
					Default: []Action{
						{
							Name: "DuplicateCaseLoop",
							Type: "control_loop",
							Control: &ControlFlow{
								ForEach: &ForEachLoop{Source: "seeds", Var: "s2"},
							},
						},
					},
				},
			},
		},
	}

	got := ScriptForEachSources(script)
	want := []string{"LineItems", "Orders", "Seeds"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ScriptForEachSources() = %#v, want %#v", got, want)
	}
}
