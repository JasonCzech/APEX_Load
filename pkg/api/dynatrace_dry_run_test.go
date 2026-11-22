package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestDynatraceDryRunChecksSavedRunProject(t *testing.T) {
	server, store := newLocalAuthTestServer(t, false)
	now := time.Now().UTC()
	if err := store.SaveDomain(&storage.Domain{ID: "foreign-domain", Name: "Foreign", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveApplicationRepository(&storage.ApplicationRepository{ID: "foreign-repo", DomainID: "foreign-domain", Name: "Foreign", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRepositoryCategory(&storage.RepositoryCategory{ID: "foreign-category", DomainID: "foreign-domain", RepositoryID: "foreign-repo", Name: "Foreign", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveProject(&storage.Project{ID: "foreign-project", DomainID: "foreign-domain", CategoryID: "foreign-category", Name: "Foreign", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, run := range []*ManagedTest{
		{ID: "foreign-test", Name: "Confidential foreign test", ProjectID: "foreign-project", Status: "CREATED"},
		{ID: "own-test", Name: "Allowed test", ProjectID: storage.DefaultProjectID, Status: "CREATED"},
	} {
		server.runner.mu.Lock()
		server.runner.tests[run.ID] = run
		server.runner.mu.Unlock()
		if err := store.SaveTest(&storage.TestRecord{ID: run.ID, Name: run.Name, ProjectID: run.ProjectID, Status: run.Status}); err != nil {
			t.Fatal(err)
		}
	}
	login, cookie := localLogin(t, server, "user", "user")
	if login.Code != http.StatusOK || cookie == nil {
		t.Fatal("login failed")
	}
	direct := httptest.NewRequest(http.MethodGet, "/api/v1/tests/foreign-test", nil)
	direct.AddCookie(cookie)
	denied := httptest.NewRecorder()
	server.mux.ServeHTTP(denied, direct)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("foreign test must be inaccessible to the fixture: %d %s", denied.Code, denied.Body.String())
	}
	for _, tc := range []struct {
		name, body, wantName string
		wantStatus           int
	}{
		{"foreign top-level ID", `{"test_id":"foreign-test"}`, "", http.StatusForbidden},
		{"foreign event ID", `{"event":{"test_id":"foreign-test"}}`, "", http.StatusForbidden},
		{"conflicting IDs", `{"test_id":"own-test","event":{"test_id":"foreign-test"}}`, "", http.StatusBadRequest},
		{"own top-level ID", `{"test_id":"own-test"}`, "Allowed test", http.StatusOK},
		{"own event ID", `{"event":{"test_id":"own-test"}}`, "Allowed test", http.StatusOK},
		{"matching IDs", `{"test_id":" own-test ","event":{"test_id":"own-test"}}`, "Allowed test", http.StatusOK},
		{"synthetic event", `{"event":{"test_name":"Synthetic event"}}`, "Synthetic event", http.StatusOK},
		{"synthetic ID", `{"test_id":"not-a-saved-test"}`, "not-a-saved-test", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/dynatrace/dry-run", strings.NewReader(tc.body))
			req.AddCookie(cookie)
			response := httptest.NewRecorder()
			server.mux.ServeHTTP(response, req)
			if response.Code != tc.wantStatus {
				t.Fatalf("status %d, want %d: %s", response.Code, tc.wantStatus, response.Body.String())
			}
			if strings.Contains(response.Body.String(), "Confidential foreign test") {
				t.Fatalf("foreign run disclosed: %s", response.Body.String())
			}
			if tc.wantStatus == http.StatusOK {
				var result DynatraceDryRunResponse
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.CorrelationManifest.TestName != tc.wantName {
					t.Fatalf("test name %q, want %q", result.CorrelationManifest.TestName, tc.wantName)
				}
			}
		})
	}
}

func TestDynatraceArchiveIdentityRequiresAuthorizedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name, projectID, testID string
		withoutTest             bool
		wantErr                 bool
	}{
		{name: "matching archive", projectID: "project-a", testID: "test-a"},
		{name: "replacement project", projectID: "project-b", testID: "test-a", wantErr: true},
		{name: "replacement test", projectID: "project-a", testID: "test-b", wantErr: true},
		{name: "unresolved test", projectID: "project-a", testID: "test-a", withoutTest: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			manifest := RunArchiveManifest{TestID: tc.testID, Provenance: RunArchiveProvenance{ProjectID: tc.projectID}, TransactionsFile: "transactions.jsonl"}
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			manifestPath := filepath.Join(root, "manifest.json")
			if err := os.WriteFile(manifestPath, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "transactions.jsonl"), []byte(`{"trace_id":"trace-a","span_id":"span-a","dependency_target":"private.example"}`+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			record := &storage.RunArchiveRecord{TestID: "test-a", ArchivePath: root, ManifestPath: manifestPath}
			test := &ManagedTest{ID: "test-a", ProjectID: "project-a"}
			if tc.withoutTest {
				test = nil
			}
			traces, spans, targets, err := streamDynatraceArchiveIdentity(context.Background(), record, test, 100)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v; want error %v", err, tc.wantErr)
			}
			if tc.wantErr {
				if len(traces)+len(spans)+len(targets) != 0 {
					t.Fatalf("unauthorized archive identities: %v %v %v", traces, spans, targets)
				}
			} else if len(traces) != 1 || traces[0] != "trace-a" || len(spans) != 1 || spans[0] != "span-a" || len(targets) != 1 || targets[0] != "private.example" {
				t.Fatalf("missing authorized archive identities: %v %v %v", traces, spans, targets)
			}
		})
	}
}

func TestDynatraceDryRunRedactsConfiguredWebhookURLForNonAdmins(t *testing.T) {
	server, _ := newLocalAuthTestServer(t, false)
	secretURL := "https://dt.example.test/api/v2/events/ingest?Api-Token=dt-secret-query-999"
	seed := server.runner.GetSystemSettings()
	seed.Notifications = NotificationsSettings{
		Webhooks: []NotificationWebhookSettings{{
			Name:           "Dynatrace SaaS",
			Enabled:        true,
			URL:            secretURL,
			Format:         notificationFormatDynatrace,
			APIToken:       "dt0c01.secret-token",
			EntitySelector: "type(SERVICE),entityName.equals(CheckoutService)",
			TimeoutMinutes: 30,
		}},
	}
	if _, err := server.runner.UpdateSystemSettings(seed); err != nil {
		t.Fatalf("seed Dynatrace webhook: %v", err)
	}

	callDryRun := func(username, body string) (*httptest.ResponseRecorder, DynatraceDryRunResponse) {
		t.Helper()
		_, cookie := localLogin(t, server, username, username)
		if cookie == nil {
			t.Fatalf("login failed for %s", username)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/dynatrace/dry-run", strings.NewReader(body))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s dry-run status = %d body=%s", username, rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("%s Cache-Control = %q, want no-store", username, cc)
		}
		var resp DynatraceDryRunResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode %s dry-run response: %v", username, err)
		}
		return rec, resp
	}

	for _, nonAdmin := range []string{"user", "dev", "domainadmin"} {
		t.Run("local_"+nonAdmin+"_redacts_stored_endpoint", func(t *testing.T) {
			rec, resp := callDryRun(nonAdmin, `{}`)
			if strings.Contains(rec.Body.String(), "dt-secret-query-999") || strings.Contains(rec.Body.String(), "dt0c01.secret-token") {
				t.Fatalf("%s dry-run leaked stored secret: %s", nonAdmin, rec.Body.String())
			}
			if resp.Endpoint != "https://dt.example.test/[redacted]" {
				t.Fatalf("%s dry-run endpoint = %q, want redacted", nonAdmin, resp.Endpoint)
			}
		})
	}

	// Verify caller-supplied explicit webhook.url is echoed back cleanly without revealing stored secret.
	t.Run("local_viewer_caller_supplied_url", func(t *testing.T) {
		rec, resp := callDryRun("user", `{"webhook":{"url":"https://caller.example.test/custom-ingest"}}`)
		if strings.Contains(rec.Body.String(), "dt-secret-query-999") {
			t.Fatalf("stored secret leaked when caller supplied custom url: %s", rec.Body.String())
		}
		if resp.Endpoint != "https://caller.example.test/custom-ingest" {
			t.Fatalf("caller endpoint = %q, want echoed caller URL", resp.Endpoint)
		}
	})

	t.Run("local_admin_receives_full_endpoint", func(t *testing.T) {
		rec, resp := callDryRun("admin", `{"timestamp":"2026-11-21T12:00:00Z"}`)
		if strings.Contains(rec.Body.String(), "dt0c01.secret-token") {
			t.Fatalf("admin dry-run unexpectedly leaked write-only APIToken: %s", rec.Body.String())
		}
		if resp.Endpoint != secretURL {
			t.Fatalf("admin dry-run endpoint = %q, want %q", resp.Endpoint, secretURL)
		}
		// Compare idempotency key for identical fixed timestamp between admin and viewer: must differ so viewer has no URL hash oracle.
		_, viewerResp := callDryRun("user", `{"timestamp":"2026-11-21T12:00:00Z"}`)
		adminKey := resp.CorrelationManifest.EventProperties["apexload.idempotency_key"]
		viewerKey := viewerResp.CorrelationManifest.EventProperties["apexload.idempotency_key"]
		if adminKey == "" || viewerKey == "" || adminKey == viewerKey {
			t.Fatalf("viewer idempotency key matched admin secret-derived key (%q == %q)", viewerKey, adminKey)
		}
	})

	t.Run("dev_user_preview_redacts_stored_endpoint", func(t *testing.T) {
		devServer := NewServer(ServerConfig{MaxConcurrent: 2, Addr: ":8080"})
		s := devServer.runner.GetSystemSettings()
		s.Notifications = NotificationsSettings{
			Webhooks: []NotificationWebhookSettings{{
				Name: "Dev DT", Enabled: true, URL: secretURL, Format: notificationFormatDynatrace, APIToken: "tok",
			}},
		}
		if _, err := devServer.runner.UpdateSystemSettings(s); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/dynatrace/dry-run", strings.NewReader(`{}`))
		req.Header.Set(devViewHeader, devViewModeUser)
		rec := httptest.NewRecorder()
		devServer.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("dev user preview dry-run status = %d body=%s", rec.Code, rec.Body.String())
		}
		var resp DynatraceDryRunResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Endpoint != "https://dt.example.test/[redacted]" {
			t.Fatalf("dev user preview dry-run endpoint = %q, want redacted", resp.Endpoint)
		}
	})
}
