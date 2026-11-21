package pgtest

import (
	"fmt"
	"strings"
	"testing"
)

func TestSchemaNamesFitPostgresIdentifiers(t *testing.T) {
	for label, want := range map[string]string{
		"scale_s":               "scale_s",
		"API Boot/M":            "api_boot_m",
		"--":                    "schema",
		strings.Repeat("x", 80): strings.Repeat("x", maxLabel),
	} {
		got := sanitizeLabel(label)
		if got != want {
			t.Errorf("sanitizeLabel(%q) = %q, want %q", label, got, want)
		}
		if name := SchemaPrefix + got + fmt.Sprintf("_%d", int64(1<<62)); len(name) > 63 {
			t.Errorf("schema name %q is %d bytes, over PostgreSQL's 63", name, len(name))
		}
	}
}

func TestQuoteIdentifierEscapesQuotes(t *testing.T) {
	if got := QuoteIdentifier(`a"b`); got != `"a""b"` {
		t.Fatalf("QuoteIdentifier = %s", got)
	}
}
