// Package pgtest gives PostgreSQL integration tests an isolated schema each.
// Tests that need PostgreSQL carry the postgres_integration build tag and read
// the server from APEXLOAD_TEST_POSTGRES_URL; NewSchema skips the test when it
// is unset.
package pgtest

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	// The pgx database/sql driver, as the storage package registers it.
	_ "github.com/jackc/pgx/v5/stdlib"
)

// EnvURL names the PostgreSQL server integration tests use.
const EnvURL = "APEXLOAD_TEST_POSTGRES_URL"

// SchemaPrefix starts every schema NewSchema creates, so leftovers are easy to
// find (`\dn apexload_test_*`) and never confused with another suite's.
const SchemaPrefix = "apexload_test_"

// maxLabel keeps prefix + label + "_" + nanoseconds within PostgreSQL's
// 63-byte identifier limit.
const maxLabel = 63 - len(SchemaPrefix) - 1 - 19

// URL returns the configured server URL, skipping tb when it is unset and
// failing it when it is not a postgres:// URL.
func URL(tb testing.TB) string {
	tb.Helper()
	raw := strings.TrimSpace(os.Getenv(EnvURL))
	if raw == "" {
		tb.Skip(EnvURL + " is not set")
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
		tb.Fatalf("%s must be a postgres:// or postgresql:// URL", EnvURL)
	}
	return raw
}

// NewSchema creates an empty schema named apexload_test_<label>_<nanos> and
// returns it with the server URL scoped to it through search_path. The schema
// is dropped, with everything in it, when tb ends (pass or fail). Register
// cleanups that close stores on the schema after calling NewSchema, so they
// run first.
func NewSchema(tb testing.TB, label string) (scopedURL, schema string) {
	tb.Helper()
	databaseURL := URL(tb)
	schema = SchemaPrefix + sanitizeLabel(label) + fmt.Sprintf("_%d", time.Now().UnixNano())
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		tb.Fatalf("open PostgreSQL: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	quoted := QuoteIdentifier(schema)
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+quoted); err != nil {
		admin.Close()
		tb.Fatalf("create schema %s: %v", schema, err)
	}
	tb.Cleanup(func() {
		defer admin.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+quoted+" CASCADE"); err != nil {
			tb.Errorf("drop schema %s: %v", schema, err)
		}
	})
	return WithSearchPath(tb, databaseURL, schema), schema
}

// WithSearchPath returns databaseURL with search_path set to schema.
func WithSearchPath(tb testing.TB, databaseURL, schema string) string {
	tb.Helper()
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		tb.Fatalf("parse %s: %v", EnvURL, err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// QuoteIdentifier double-quotes a PostgreSQL identifier.
func QuoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func sanitizeLabel(label string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(label) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		out = "schema"
	}
	if len(out) > maxLabel {
		out = out[:maxLabel]
	}
	return out
}
