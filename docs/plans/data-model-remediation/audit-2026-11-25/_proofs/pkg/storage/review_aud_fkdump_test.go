package storage

import (
	"fmt"
	"os"
	"testing"
)

// TestReviewAUDDumpForeignKeys writes the declared foreign keys to a file for the audit.
func TestReviewAUDDumpForeignKeys(t *testing.T) {
	out := os.Getenv("AUD_FK_OUT")
	if out == "" {
		t.Skip("AUD_FK_OUT not set")
	}
	specs, err := postgresForeignKeySpecs()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, s := range specs {
		fmt.Fprintf(f, "%s.%s -> %s.%s %s\n", s.table, s.column, s.references, s.refColumn, s.onDelete)
	}
}
