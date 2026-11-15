package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEnterpriseArchiveDatabaseImportFlagsUnlinkedDriverAsBlocker(t *testing.T) {
	server := NewServer(ServerConfig{})
	for _, tc := range []struct {
		source, driver string
		blocked        bool
	}{
		{source: "ODBC", driver: "odbc", blocked: true},
		{source: "Oracle Database", driver: "oracle", blocked: true},
		{source: "PostgreSQL Database", driver: "postgres", blocked: false},
	} {
		archive := buildEnterpriseArchiveProtocolArchive(t, tc.source, `Action()
{
    lrd_stmt("select id from customers where status = ?", "ParamStatus=active", LAST);
}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/enterprise-script-archive/validate", bytes.NewReader(archive))
		req.Header.Set("Content-Type", "application/zip")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body=%s", tc.source, resp.Code, resp.Body.String())
		}
		var result struct {
			DetectedProtocol struct {
				ImportMode   string `json:"import_mode"`
				ReviewReason string `json:"review_reason"`
			} `json:"detected_protocol"`
			Script struct {
				Config struct {
					Database struct {
						Driver string `json:"driver"`
					} `json:"database"`
				} `json:"config"`
			} `json:"script"`
			RepairSuggestions []struct {
				ID          string `json:"id"`
				Severity    string `json:"severity"`
				Description string `json:"description"`
			} `json:"repair_suggestions"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
			t.Fatalf("%s: json.Unmarshal: %v", tc.source, err)
		}
		if result.Script.Config.Database.Driver != tc.driver {
			t.Fatalf("%s: driver = %q, want %q (import preserves the source driver)", tc.source, result.Script.Config.Database.Driver, tc.driver)
		}
		wantMode, wantReason := "executable", ""
		if tc.blocked {
			wantMode, wantReason = "review_only", "database_driver_not_in_build"
		}
		if result.DetectedProtocol.ImportMode != wantMode || result.DetectedProtocol.ReviewReason != wantReason {
			t.Fatalf("%s: detected_protocol = %+v, want %s/%q", tc.source, result.DetectedProtocol, wantMode, wantReason)
		}
		blocked := false
		for _, suggestion := range result.RepairSuggestions {
			if suggestion.ID == "protocol:review-artifact" {
				t.Fatalf("%s: the driver gate is cleared by changing the driver, not by a review artifact: %#v", tc.source, suggestion)
			}
			if suggestion.ID == "database:unsupported-driver" {
				if suggestion.Severity != "blocker" || !strings.Contains(suggestion.Description, `"`+tc.driver+`" is not included in this build`) {
					t.Fatalf("%s: suggestion = %#v, want a blocker naming the driver", tc.source, suggestion)
				}
				blocked = true
			}
		}
		if blocked != tc.blocked {
			t.Fatalf("%s: driver blocker = %v, want %v (suggestions %#v)", tc.source, blocked, tc.blocked, result.RepairSuggestions)
		}
	}
}
