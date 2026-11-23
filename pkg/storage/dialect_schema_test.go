package storage

import (
	"testing"
)

func TestExplicitBooleanSchemaPreservesExistingDialectDDL(t *testing.T) {
	legacy := schemaCreateTableStatements()
	native := schemaCreateTableStatementsFor(storeDialectPostgres)
	if len(legacy) != len(native) {
		t.Fatal("schema statement count changed")
	}
	for i, query := range native {
		if got, want := rewriteSQL(query, storeDialectPostgres), rewriteSQL(legacy[i], storeDialectPostgres); got != want {
			t.Fatalf("schema %d changed: %s\nwant: %s", i, got, want)
		}
	}
}
