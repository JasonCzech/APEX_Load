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
			Columns:          []string{"iban"},
			ParameterColumns: []string{"iban"},
		},
		{
			Alias:              "users",
			Columns:            []string{"id", "email", "role"},
			ReadsEachIteration: true,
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
