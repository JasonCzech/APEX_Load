//go:build postgres_integration

package storage

import (
	"net/url"
	"testing"
)

func postgresIntegrationURLWithSearchPath(t *testing.T, databaseURL, schemaName string) string {
	t.Helper()
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatalf("parse APEXLOAD_TEST_POSTGRES_URL: %v", err)
	}
	if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
		t.Fatalf("APEXLOAD_TEST_POSTGRES_URL must be a postgres:// or postgresql:// URL")
	}
	query := parsed.Query()
	query.Set("search_path", schemaName)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}
