package storage

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// recordUnconfirmedTerminalArchive and keyShareTerminalRunProjectFirst each
// keep their own doc comment (a function inserted between a doc and its func
// takes that doc over).
func TestRunArchiveFailureFunctionsKeepTheirDocs(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "run_archive_failure.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		doc := ""
		if fn.Doc != nil {
			doc = fn.Doc.Text()
		}
		switch name := fn.Name.Name; name {
		case "recordUnconfirmedTerminalArchive", "keyShareTerminalRunProjectFirst":
			seen[name] = true
			if !strings.HasPrefix(doc, name) {
				t.Errorf("%s doc starts %q", name, strings.SplitN(doc, "\n", 2)[0])
			}
		}
	}
	if len(seen) != 2 {
		t.Fatalf("functions found: %v", seen)
	}
}
