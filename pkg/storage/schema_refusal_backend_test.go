package storage

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// Every SchemaRefusalError the store builds says its backend ("sqlite" or
// "postgres"): the desktop chooses its wording by it. Every composite
// literal of the type outside tests sets Backend.
func TestEverySchemaRefusalSetsItsBackend(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	found := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			literal, ok := node.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if ident, ok := literal.Type.(*ast.Ident); !ok || ident.Name != "SchemaRefusalError" {
				return true
			}
			found++
			for _, element := range literal.Elts {
				if kv, ok := element.(*ast.KeyValueExpr); ok {
					if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Backend" {
						return true
					}
				}
			}
			t.Errorf("%s: a SchemaRefusalError without Backend", fset.Position(literal.Pos()))
			return true
		})
	}
	if found < 2 {
		t.Fatalf("found %d SchemaRefusalError literals; the scan is not reading the package", found)
	}
}
