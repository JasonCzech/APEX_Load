package engine

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

var helpCatalogTemplateExpr = regexp.MustCompile(`\{\{([^{}]+)\}\}`)

// Every built-in function the DSL help catalog documents must resolve, as
// written in its Example, through the same resolver the VUser uses; the help
// text is also what the AI agent repeats to authors.
func TestHelpCatalogFunctionExamplesResolve(t *testing.T) {
	now := func() time.Time { return time.Date(2026, 11, 19, 8, 30, 0, 0, time.FixedZone("EST", -5*60*60)) }
	checked := 0
	for _, tpl := range dsl.HelpCatalog().Templates {
		if tpl.Category != "function" {
			continue
		}
		matches := helpCatalogTemplateExpr.FindAllStringSubmatch(tpl.Example, -1)
		if len(matches) == 0 {
			t.Errorf("function %q: example %q has no {{...}} expression", tpl.Key, tpl.Example)
			continue
		}
		for _, match := range matches {
			expr := strings.TrimSpace(match[1])
			got, ok := resolveBuiltinFunction(expr, now, nil)
			if !ok || got == "" {
				t.Errorf("function %q: example expression %q does not resolve", tpl.Key, expr)
				continue
			}
			checked++
			switch tpl.Key {
			case "fake.email":
				domain := got[strings.LastIndex(got, "@")+1:]
				if !strings.Contains(tpl.Summary+tpl.WhatItDoes, domain) {
					t.Errorf("fake.email help does not name the domain the engine emits (%q): %s", domain, tpl.Summary)
				}
			case "fn.timestamp.iso8601", "fn.timestamp.rfc3339":
				if strings.HasSuffix(got, "Z") || strings.Contains(tpl.Summary, "UTC timestamp") {
					t.Errorf("%s: engine emitted %q in the generator zone; help says %q", tpl.Key, got, tpl.Summary)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no function example was resolved")
	}
	// The help says reversed fn.random bounds and a missing fn.random_string
	// length stay unresolved; keep the help and the resolver in step.
	for _, expr := range []string{"fn.random(500,1)", "fn.random_string", "fn.random_string()"} {
		if _, ok := resolveBuiltinFunction(expr, now, nil); ok {
			t.Errorf("%q resolved; the help catalog documents it as unresolved", expr)
		}
	}
}
