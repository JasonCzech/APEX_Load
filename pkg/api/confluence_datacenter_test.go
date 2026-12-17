package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func tlsServerCertPEM(t *testing.T, server *httptest.Server) string {
	t.Helper()
	cert := server.Certificate()
	if cert == nil {
		t.Fatal("httptest server has no certificate")
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
}

func TestConfluenceDataCenter85PATAndAttachments(t *testing.T) {
	t.Setenv(devFakeSecretsEnv, "false")
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "dc-run", 100, 100)
	server.confluenceTestAllowLoopbackTLS = true

	var mu sync.Mutex
	var authHeaders []string
	var attachmentCalls []string
	pages := map[string]confluenceDCContent{}
	attachments := map[string]map[string][]byte{} // pageID -> filename -> bytes
	attachmentIDs := map[string]map[string]string{}
	nextPageID := 200

	var dcURL string
	dcServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer pat-secret-8526" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/confluence/rest/api/") {
			t.Errorf("unexpected DC path without /confluence context: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, "/confluence/rest/api")
		switch {
		case r.Method == http.MethodGet && rel == "/serverInfo":
			t.Errorf("unexpected legacy Jira /serverInfo probe; expected Confluence /server-information")
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && rel == "/server-information":
			writeJSON(w, http.StatusOK, map[string]any{"version": "8.5.26"})
		case r.Method == http.MethodGet && rel == "/content/100":
			p := confluenceDCContent{ID: "100", Type: "page", Title: "Perf Root"}
			p.Space.Key = "PERF"
			p.Version.Number = 1
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && rel == "/content":
			title := r.URL.Query().Get("title")
			spaceKey := r.URL.Query().Get("spaceKey")
			var results []confluenceDCContent
			for _, p := range pages {
				if p.Title == title && strings.EqualFold(p.Space.Key, spaceKey) {
					results = append(results, p)
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"results": results})
		case r.Method == http.MethodGet && strings.HasPrefix(rel, "/content/") && !strings.Contains(rel, "/child/attachment"):
			id := strings.TrimPrefix(rel, "/content/")
			p, ok := pages[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodPost && rel == "/content":
			var req struct {
				Title string `json:"title"`
				Space struct {
					Key string `json:"key"`
				} `json:"space"`
				Ancestors []struct {
					ID string `json:"id"`
				} `json:"ancestors"`
				Body struct {
					Storage struct {
						Value string `json:"value"`
					} `json:"storage"`
				} `json:"body"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			id := "200"
			if nextPageID > 200 {
				id = "201"
			}
			nextPageID++
			p := confluenceDCContent{ID: id, Type: "page", Title: req.Title}
			p.Space.Key = req.Space.Key
			p.Version.Number = 1
			p.Ancestors = req.Ancestors
			p.Links.Base = dcURL
			p.Links.WebUI = "/pages/viewpage.action?pageId=" + id
			pages[id] = p
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodPut && strings.HasPrefix(rel, "/content/"):
			id := strings.TrimPrefix(rel, "/content/")
			existing, ok := pages[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			var req struct {
				Title   string `json:"title"`
				Version struct {
					Number int `json:"number"`
				} `json:"version"`
				Body struct {
					Storage struct {
						Value string `json:"value"`
					} `json:"storage"`
				} `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			existing.Title = req.Title
			existing.Version.Number = req.Version.Number
			existing.Links.WebUI = "/pages/viewpage.action?pageId=" + id + "&v=" + req.Body.Storage.Value[:0]
			existing.Links.WebUI = "/pages/viewpage.action?pageId=" + id
			// Stash latest XHTML body on attachments["__body__"][id] for inspection.
			if attachments["__body__"] == nil {
				attachments["__body__"] = map[string][]byte{}
			}
			attachments["__body__"][id] = []byte(req.Body.Storage.Value)
			pages[id] = existing
			writeJSON(w, http.StatusOK, existing)
		case r.Method == http.MethodGet && strings.HasSuffix(rel, "/child/attachment"):
			pageID := strings.TrimSuffix(strings.TrimPrefix(rel, "/content/"), "/child/attachment")
			var results []map[string]any
			for name, attID := range attachmentIDs[pageID] {
				results = append(results, map[string]any{"id": attID, "title": name})
			}
			writeJSON(w, http.StatusOK, map[string]any{"results": results})
		case r.Method == http.MethodPost && strings.Contains(rel, "/child/attachment"):
			if r.Header.Get("X-Atlassian-Token") != "nocheck" {
				t.Errorf("missing X-Atlassian-Token: nocheck on attachment POST %s", r.URL.Path)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			parts := strings.Split(strings.TrimPrefix(rel, "/content/"), "/")
			pageID := parts[0]
			if err := r.ParseMultipartForm(16 << 20); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			data, _ := io.ReadAll(file)
			_ = file.Close()
			if attachments[pageID] == nil {
				attachments[pageID] = map[string][]byte{}
				attachmentIDs[pageID] = map[string]string{}
			}
			attachments[pageID][header.Filename] = data
			attachmentIDs[pageID][header.Filename] = "att-" + header.Filename
			attachmentCalls = append(attachmentCalls, r.URL.Path+":"+header.Filename)
			writeJSON(w, http.StatusOK, map[string]any{"results": []map[string]any{{"id": "att-" + header.Filename, "title": header.Filename}}})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer dcServer.Close()
	dcURL = dcServer.URL + "/confluence"

	server.runner.projectSecretStore = &devSecretStore{value: "pat-secret-8526"}

	connReq := confluenceConnectionRequest{
		Name:            "Azure Confluence 8.5.26",
		Enabled:         true,
		DeploymentType:  storage.ConfluenceDeploymentDataCenter,
		SiteURL:         dcURL,
		AuthMode:        storage.ConfluenceAuthBearerPAT,
		SpaceKey:        "PERF",
		ParentPageID:    "100",
		TokenSecretName: confluenceTestStrPtr("confluence-pat"),
		CAPEM:           confluenceTestStrPtr(tlsServerCertPEM(t, dcServer)),
	}
	created := timeslotRequest(t, server, http.MethodPost, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections", connReq)
	if created.Code != http.StatusCreated {
		t.Fatalf("create DC connection: %d %s", created.Code, created.Body.String())
	}
	var connResp confluenceConnectionResponse
	_ = json.Unmarshal(created.Body.Bytes(), &connResp)
	if connResp.DeploymentType != storage.ConfluenceDeploymentDataCenter || connResp.AuthMode != storage.ConfluenceAuthBearerPAT || !connResp.HasCustomCA {
		t.Fatalf("unexpected DC connection response: %+v", connResp)
	}
	if strings.Contains(created.Body.String(), "BEGIN CERTIFICATE") {
		t.Fatal("raw ca_pem leaked in HTTP response")
	}

	// Test saved connection verifies space + Confluence 8.5.26 server-information.
	tested := timeslotRequest(t, server, http.MethodPost, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections/"+connResp.ID+"/test", nil)
	if tested.Code != http.StatusOK || !strings.Contains(tested.Body.String(), "Confluence 8.5.26") {
		t.Fatalf("test connection: %d %s", tested.Code, tested.Body.String())
	}

	// First publish creates page, uploads chart PNGs, and links <ac:image>.
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apexload.azure.contoso.com")
	pub1 := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/dc-run/publish/confluence", map[string]any{"connection_id": connResp.ID})
	if pub1.Code != http.StatusOK {
		t.Fatalf("first publish: %d %s", pub1.Code, pub1.Body.String())
	}
	var pubResp1 struct {
		Publication storage.ConfluencePublication `json:"publication"`
	}
	_ = json.Unmarshal(pub1.Body.Bytes(), &pubResp1)
	if pubResp1.Publication.PageID != "200" || pubResp1.Publication.PageURL != dcURL+"/pages/viewpage.action?pageId=200" {
		t.Fatalf("unexpected publication: %+v", pubResp1.Publication)
	}
	mu.Lock()
	body1 := string(attachments["__body__"]["200"])
	firstAttCount := len(attachments["200"])
	mu.Unlock()
	if firstAttCount == 0 || !strings.Contains(body1, `<ac:image ac:alt="`) || !strings.Contains(body1, `<ri:attachment ri:filename="apexload-chart-01-throughput.png"/>`) {
		t.Fatalf("expected inline chart PNG attachments in storage body (count=%d): %s", firstAttCount, body1)
	}

	// Second publish updates existing attachment via /child/attachment/{id}/data and increments page version.
	pub2 := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/dc-run/publish/confluence", map[string]any{"connection_id": connResp.ID})
	if pub2.Code != http.StatusOK {
		t.Fatalf("republish: %d %s", pub2.Code, pub2.Body.String())
	}
	mu.Lock()
	pageVersion := pages["200"].Version.Number
	hasDataUpdate := false
	for _, call := range attachmentCalls {
		if strings.Contains(call, "/child/attachment/att-") && strings.Contains(call, "/data:") {
			hasDataUpdate = true
			break
		}
	}
	mu.Unlock()
	if pageVersion != 3 || !hasDataUpdate {
		t.Fatalf("expected version 3 and /data update on republish, got v=%d calls=%v", pageVersion, attachmentCalls)
	}
}

func TestConfluenceDataCenterBasicAuthAndCloudCutover(t *testing.T) {
	t.Setenv(devFakeSecretsEnv, "false")
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "cutover-run", 100, 100)
	server.confluenceTestAllowLoopbackTLS = true

	var dcBasicUser string
	dcServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "svc_apexload" || pass != "svc-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		dcBasicUser = user
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content":
			p := confluenceDCContent{ID: "300", Type: "page", Title: "Cutover"}
			p.Space.Key = "LOAD"
			p.Version.Number = 1
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/content/300":
			p := confluenceDCContent{ID: "300", Type: "page", Title: "Cutover"}
			p.Space.Key = "LOAD"
			p.Version.Number = 2
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/300/child/attachment":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content/300/child/attachment":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer dcServer.Close()

	var cloudPosts int
	var cloudFetchedOldDCPage bool
	cloudServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "cloud@contoso.com" || pass != "svc-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/wiki/api/v2/pages/300" {
			cloudFetchedOldDCPage = true
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/wiki/api/v2/pages":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/wiki/api/v2/pages":
			cloudPosts++
			p := confluencePage{ID: "900", Title: "Cloud", SpaceID: "4200", ParentID: "800"}
			p.Version.Number = 1
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodPut && r.URL.Path == "/wiki/api/v2/pages/900":
			p := confluencePage{ID: "900", Title: "Cloud", SpaceID: "4200", ParentID: "800"}
			p.Version.Number = 2
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && r.URL.Path == "/wiki/rest/api/content/900/child/attachment":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/wiki/rest/api/content/900/child/attachment":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cloudServer.Close()

	server.runner.projectSecretStore = &devSecretStore{value: "svc-secret"}
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apexload.azure.contoso.com")

	// Start as Data Center Basic Auth.
	created := timeslotRequest(t, server, http.MethodPost, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections", confluenceConnectionRequest{
		Name:            "Confluence",
		Enabled:         true,
		DeploymentType:  storage.ConfluenceDeploymentDataCenter,
		SiteURL:         dcServer.URL,
		AuthMode:        storage.ConfluenceAuthBasic,
		Username:        "svc_apexload",
		SpaceKey:        "LOAD",
		ParentPageID:    "100",
		TokenSecretName: confluenceTestStrPtr("secret-ref"),
		CAPEM:           confluenceTestStrPtr(tlsServerCertPEM(t, dcServer)),
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create DC basic: %d %s", created.Code, created.Body.String())
	}
	var conn confluenceConnectionResponse
	_ = json.Unmarshal(created.Body.Bytes(), &conn)

	pubDC := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/cutover-run/publish/confluence", map[string]any{"connection_id": conn.ID})
	if pubDC.Code != http.StatusOK || dcBasicUser != "svc_apexload" {
		t.Fatalf("DC publish failed: %d %s user=%q", pubDC.Code, pubDC.Body.String(), dcBasicUser)
	}

	// Configure system-level CA bundle so the cut-over Cloud loopback server's self-signed TLS cert is trusted
	// without needing a per-connection custom CA on a Cloud connection.
	sys := server.runner.GetSystemSettings()
	sys.Confluence = server.effectiveConfluenceSettings()
	sys.Confluence.CACertPEM = tlsServerCertPEM(t, cloudServer)
	if _, err := server.runner.UpdateSystemSettings(sys); err != nil {
		t.Fatalf("update system Confluence CA: %v", err)
	}

	// Cut over the existing connection to Cloud: omitting token_secret_name across endpoint/deployment change clears the saved reference (400 when enabled).
	rejectedCutover := timeslotRequest(t, server, http.MethodPut, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections/"+conn.ID, confluenceConnectionRequest{
		Name:           "Confluence",
		Enabled:        true,
		DeploymentType: storage.ConfluenceDeploymentCloud,
		SiteURL:        cloudServer.URL,
		AuthMode:       storage.ConfluenceAuthBasic,
		Email:          "cloud@contoso.com",
		SpaceID:        "4200",
		ParentPageID:   "800",
		UpdatedAt:      conn.UpdatedAt,
	})
	if rejectedCutover.Code != http.StatusBadRequest {
		t.Fatalf("expected DC->Cloud update without re-supplying token_secret_name to clear secret ref and return 400, got %d %s", rejectedCutover.Code, rejectedCutover.Body.String())
	}
	updated := timeslotRequest(t, server, http.MethodPut, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections/"+conn.ID, confluenceConnectionRequest{
		Name:            "Confluence",
		Enabled:         true,
		DeploymentType:  storage.ConfluenceDeploymentCloud,
		SiteURL:         cloudServer.URL,
		AuthMode:        storage.ConfluenceAuthBasic,
		Email:           "cloud@contoso.com",
		SpaceID:         "4200",
		ParentPageID:    "800",
		TokenSecretName: confluenceTestStrPtr("secret-ref"),
		UpdatedAt:       conn.UpdatedAt,
	})
	if updated.Code != http.StatusOK {
		t.Fatalf("update DC->Cloud: %d %s", updated.Code, updated.Body.String())
	}

	pubCloud := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/cutover-run/publish/confluence", map[string]any{"connection_id": conn.ID})
	if pubCloud.Code != http.StatusOK {
		t.Fatalf("Cloud cutover republish: %d %s", pubCloud.Code, pubCloud.Body.String())
	}
	if cloudFetchedOldDCPage || cloudPosts != 1 {
		t.Fatalf("cutover should detach from stale DC page ID (fetchedOld=%v, cloudPosts=%d)", cloudFetchedOldDCPage, cloudPosts)
	}
}

func TestConfluenceComposedReportPublishAndWAFDiagnostics(t *testing.T) {
	t.Setenv(devFakeSecretsEnv, "false")
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "compose-pub", 100, 100)
	server.confluenceTestAllowLoopbackTLS = true

	var mu sync.Mutex
	var uploadedFiles []string
	var finalBody string
	var storedPage *confluenceDCContent
	rejectAttachment := false

	dcServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/500":
			if storedPage == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			writeJSON(w, http.StatusOK, storedPage)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content":
			var req struct {
				Title string `json:"title"`
				Space struct {
					Key string `json:"key"`
				} `json:"space"`
				Ancestors []struct {
					ID string `json:"id"`
				} `json:"ancestors"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			p := confluenceDCContent{ID: "500", Type: "page", Title: req.Title, Ancestors: req.Ancestors}
			p.Space.Key = req.Space.Key
			p.Version.Number = 1
			storedPage = &p
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/content/500":
			var req struct {
				Title   string `json:"title"`
				Version struct {
					Number int `json:"number"`
				} `json:"version"`
				Body struct {
					Storage struct {
						Value string `json:"value"`
					} `json:"storage"`
				} `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			finalBody = req.Body.Storage.Value
			if storedPage != nil {
				storedPage.Version.Number = req.Version.Number
			}
			p := confluenceDCContent{ID: "500", Type: "page", Title: req.Title}
			p.Space.Key = "PERF"
			p.Version.Number = req.Version.Number
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/500/child/attachment":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content/500/child/attachment":
			if rejectAttachment {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = r.ParseMultipartForm(16 << 20)
			_, header, err := r.FormFile("file")
			if err == nil {
				uploadedFiles = append(uploadedFiles, header.Filename)
			}
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer dcServer.Close()

	server.runner.projectSecretStore = &devSecretStore{value: "pat-compose"}
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apexload.azure.contoso.com")

	created := timeslotRequest(t, server, http.MethodPost, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections", confluenceConnectionRequest{
		Name:            "DC Compose",
		Enabled:         true,
		DeploymentType:  storage.ConfluenceDeploymentDataCenter,
		SiteURL:         dcServer.URL,
		AuthMode:        storage.ConfluenceAuthBearerPAT,
		SpaceKey:        "PERF",
		ParentPageID:    "100",
		TokenSecretName: confluenceTestStrPtr("pat-compose"),
		CAPEM:           confluenceTestStrPtr(tlsServerCertPEM(t, dcServer)),
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create conn: %d %s", created.Code, created.Body.String())
	}
	var conn confluenceConnectionResponse
	_ = json.Unmarshal(created.Body.Bytes(), &conn)

	def := composeTestDefinition()
	snap := BlockSnapshot{
		Ref:     "b1",
		Scope:   "Full run window",
		Figures: []SnapshotFigure{composeTestFigure(t)},
		Tables: []SnapshotTable{{
			Caption: "Lane summary",
			Columns: []SnapshotColumn{{Label: "Metric"}, {Label: "Peak", Numeric: true}},
			Rows:    [][]string{{"Throughput", "120"}},
		}},
	}
	pubReq := ConfluenceComposedPublishRequest{
		ConnectionID: conn.ID,
		Definition:   def,
		Snapshots:    []BlockSnapshot{snap},
		TimeZone:     "UTC",
	}
	resp := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/compose-pub/report/publish/confluence", pubReq)
	if resp.Code != http.StatusOK {
		t.Fatalf("composed publish failed: %d %s", resp.Code, resp.Body.String())
	}
	mu.Lock()
	hasCapturedPNG := false
	for _, f := range uploadedFiles {
		if strings.Contains(f, "captured-1-1") && strings.HasSuffix(f, ".png") {
			hasCapturedPNG = true
		}
	}
	bodyCopy := finalBody
	mu.Unlock()
	if !hasCapturedPNG {
		t.Fatalf("expected captured snapshot PNG attachment in %v", uploadedFiles)
	}
	if !strings.Contains(bodyCopy, `<ac:image ac:alt="Throughput over the run"><ri:attachment ri:filename="apexload-chart-`) || !strings.Contains(bodyCopy, "Lane summary") {
		t.Fatalf("expected inline <ac:image> and paired summary table in composed XHTML: %s", bodyCopy)
	}

	// Verify HTTP 403 reverse-proxy WAF rejection records actionable publication error.
	mu.Lock()
	rejectAttachment = true
	mu.Unlock()
	wafResp := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/compose-pub/report/publish/confluence", pubReq)
	if wafResp.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on WAF rejection, got %d %s", wafResp.Code, wafResp.Body.String())
	}
	pubStatus := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/compose-pub/publish/confluence", nil)
	if pubStatus.Code != http.StatusOK || !strings.Contains(pubStatus.Body.String(), "HTTP 403") {
		t.Fatalf("expected stored publication error containing HTTP 403, got %d %s", pubStatus.Code, pubStatus.Body.String())
	}
}

func TestConfluenceSystemGovernanceAndAzureSSRF(t *testing.T) {
	server, _ := newTimeslotServer(t)
	enableTrustedHeaderAuth(t, server)

	sendAs := func(method, path, role string, body any, headers ...[2]string) *httptest.ResponseRecorder {
		req := scopedLibraryRequest(t, method, path, body)
		req.Header.Set("X-Auth-Request-User", "user-"+role)
		req.Header.Set("X-APEXLoad-Roles", role)
		req.Header.Set("X-APEXLoad-Project-Roles", storage.DefaultProjectID+"="+role)
		for _, h := range headers {
			req.Header.Set(h[0], h[1])
		}
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Project Admin cannot set unallowlisted DC host or private CIDRs without System Admin approval.
	base := "/api/v1/projects/" + storage.DefaultProjectID + "/integrations/confluence-connections"
	deniedHost := sendAs(http.MethodPost, base, RoleProjectAdmin, confluenceConnectionRequest{
		Name: "Internal DC", Enabled: false, DeploymentType: storage.ConfluenceDeploymentDataCenter,
		SiteURL: "https://wiki.azure.internal/confluence", AuthMode: storage.ConfluenceAuthBearerPAT,
	})
	if deniedHost.Code != http.StatusForbidden {
		t.Fatalf("unallowlisted DC host by Project Admin = %d %s, want 403", deniedHost.Code, deniedHost.Body.String())
	}

	deniedCIDR := sendAs(http.MethodPost, base, RoleProjectAdmin, confluenceConnectionRequest{
		Name: "Internal DC", Enabled: false, DeploymentType: storage.ConfluenceDeploymentDataCenter,
		ApprovedCIDRs: &[]string{"10.20.0.0/16"},
	})
	if deniedCIDR.Code != http.StatusForbidden {
		t.Fatalf("private CIDR by Project Admin = %d %s, want 403", deniedCIDR.Code, deniedCIDR.Body.String())
	}

	// 2. System Admin configures SystemSettings.Confluence (ETag round-trip, CA PEM redaction & preservation).
	caServer := httptest.NewTLSServer(http.NotFoundHandler())
	defer caServer.Close()
	caPEM := tlsServerCertPEM(t, caServer)

	get1 := sendAs(http.MethodGet, "/api/v1/system/settings", RoleSystemAdmin, nil)
	if get1.Code != http.StatusOK {
		t.Fatalf("GET settings: %d %s", get1.Code, get1.Body.String())
	}
	var sysDoc map[string]any
	_ = json.Unmarshal(get1.Body.Bytes(), &sysDoc)
	etag1 := get1.Header().Get("ETag")

	sysDoc["confluence"] = map[string]any{
		"enabled":                true,
		"allow_data_center":      true,
		"allow_cloud":            true,
		"allowed_hosts":          []string{"wiki.azure.internal"},
		"approved_private_cidrs": []string{"10.20.0.0/16"},
		"ca_cert_pem":            caPEM,
		"public_base_url":        "https://apexload.contoso.com",
		"timeout_seconds":        45,
		"max_attachment_mb":      20,
		"allow_html_attachments": false,
	}
	put1 := sendAs(http.MethodPut, "/api/v1/system/settings", RoleSystemAdmin, sysDoc, [2]string{"If-Match", etag1})
	if put1.Code != http.StatusOK {
		t.Fatalf("PUT Confluence settings: %d %s", put1.Code, put1.Body.String())
	}
	if strings.Contains(put1.Body.String(), "BEGIN CERTIFICATE") || !strings.Contains(put1.Body.String(), `"has_ca_cert_pem":true`) {
		t.Fatalf("expected has_ca_cert_pem without disclosing PEM: %s", put1.Body.String())
	}

	// Non-admin viewer GET must see redacted private CIDRs & allowed hosts, while preserving stored CA on next admin save.
	viewerGet := sendAs(http.MethodGet, "/api/v1/system/settings", RoleViewer, nil)
	if viewerGet.Code != http.StatusOK || strings.Contains(viewerGet.Body.String(), "10.20.0.0/16") || strings.Contains(viewerGet.Body.String(), "wiki.azure.internal") {
		t.Fatalf("viewer GET leaked private network policy: %d %s", viewerGet.Code, viewerGet.Body.String())
	}

	// Re-save without sending ca_cert_pem and confirm explicit false (allow_html_attachments=false) and CA PEM both stay preserved!
	get2 := sendAs(http.MethodGet, "/api/v1/system/settings", RoleSystemAdmin, nil)
	var sysDoc2 map[string]any
	_ = json.Unmarshal(get2.Body.Bytes(), &sysDoc2)
	etag2 := get2.Header().Get("ETag")
	put2 := sendAs(http.MethodPut, "/api/v1/system/settings", RoleSystemAdmin, sysDoc2, [2]string{"If-Match", etag2})
	if put2.Code != http.StatusOK || !strings.Contains(put2.Body.String(), `"has_ca_cert_pem":true`) {
		t.Fatalf("re-save lost CA PEM: %d %s", put2.Code, put2.Body.String())
	}
	if eff := server.effectiveConfluenceSettings(); eff.AllowHTMLAttachments || eff.TimeoutSeconds != 45 || eff.MaxAttachmentMB != 20 || strings.TrimSpace(eff.CACertPEM) == "" {
		t.Fatalf("unexpected effective settings after re-save: %+v", eff)
	}

	// Now Project Admin CAN create a Data Center connection targeting the System Admin allowlisted host!
	allowedCreate := sendAs(http.MethodPost, base, RoleProjectAdmin, confluenceConnectionRequest{
		Name: "Internal DC", Enabled: false, DeploymentType: storage.ConfluenceDeploymentDataCenter,
		SiteURL: "https://wiki.azure.internal/confluence", AuthMode: storage.ConfluenceAuthBearerPAT,
	})
	if allowedCreate.Code != http.StatusCreated {
		t.Fatalf("Project Admin with allowlisted host failed: %d %s", allowedCreate.Code, allowedCreate.Body.String())
	}

	// 3. Azure IMDS (169.254.169.254) and Azure wireserver (168.63.129.16) are strictly blocked even with VNet CIDRs approved;
	// approved RFC 6598 CGNAT (100.64.0.0/10) is permitted for Data Center when listed.
	vnetPrefix := []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16"), netip.MustParsePrefix("100.64.10.0/24")}
	if !confluenceAllowedAddr(netip.MustParseAddr("10.20.5.42"), storage.ConfluenceDeploymentDataCenter, true, vnetPrefix, false) {
		t.Fatal("approved Azure VNet private IP should be permitted for DC")
	}
	if !confluenceAllowedAddr(netip.MustParseAddr("100.64.10.12"), storage.ConfluenceDeploymentDataCenter, false, vnetPrefix, false) {
		t.Fatal("approved CGNAT 100.64/10 IP should be permitted for DC")
	}
	for _, blocked := range []string{"169.254.169.254", "::ffff:169.254.169.254", "168.63.129.16", "::ffff:168.63.129.16", "127.0.0.1", "10.99.1.5", "100.65.0.1", "fe80::1", "fd00:ec2::254"} {
		if confluenceAllowedAddr(netip.MustParseAddr(blocked), storage.ConfluenceDeploymentDataCenter, true, vnetPrefix, false) {
			t.Fatalf("disallowed IP %s was permitted", blocked)
		}
	}
}

func TestConfluenceSecurityHardeningPartialPublishAndXMLEscaping(t *testing.T) {
	t.Setenv(devFakeSecretsEnv, "false")
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "retry-run", 100, 100)
	enableTrustedHeaderAuth(t, server)
	server.confluenceTestAllowLoopbackTLS = true

	// 1. Secret exfiltration protection: Project Admin cannot retain TokenSecretName when changing SiteURL/port/context/auth/CA.
	dcCert := tlsServerCertPEM(t, httptest.NewTLSServer(http.NotFoundHandler()))
	secretConn := &storage.ConfluenceConnection{
		ID:              "sec-conn",
		ProjectID:       storage.DefaultProjectID,
		Name:            "Approved DC",
		Enabled:         true,
		DeploymentType:  storage.ConfluenceDeploymentDataCenter,
		SiteURL:         "https://wiki.azure.internal:8443/confluence",
		AuthMode:        storage.ConfluenceAuthBearerPAT,
		SpaceKey:        "PERF",
		ParentPageID:    "100",
		TokenSecretName: "prod-pat",
		CAPEM:           dcCert,
		ApprovedCIDRs:   []string{"10.20.0.0/16"},
	}
	if err := store.CreateConfluenceConnection(secretConn); err != nil {
		t.Fatal(err)
	}

	reqWithHeaders := func(method, path, role string, body any) *httptest.ResponseRecorder {
		req := scopedLibraryRequest(t, method, path, body)
		req.Header.Set("X-Auth-Request-User", "actor")
		req.Header.Set("X-APEXLoad-Roles", role)
		req.Header.Set("X-APEXLoad-Project-Roles", storage.DefaultProjectID+"="+role)
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	// Project Admin changing port (:6443 instead of :8443) or context path (/other) cannot keep ApprovedCIDRs without System Admin!
	pivotPort := reqWithHeaders(http.MethodPut, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections/"+secretConn.ID, RoleProjectAdmin, confluenceConnectionRequest{
		Name: "Pivot", Enabled: false, DeploymentType: storage.ConfluenceDeploymentDataCenter,
		SiteURL: "https://wiki.azure.internal:6443/confluence", AuthMode: storage.ConfluenceAuthBearerPAT,
		SpaceKey: "PERF", ParentPageID: "100", UpdatedAt: secretConn.UpdatedAt,
	})
	if pivotPort.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when pivoting port on approved CIDR connection, got %d %s", pivotPort.Code, pivotPort.Body.String())
	}

	// Project Admin switching to public Cloud host without supplying token_secret_name clears TokenSecretName!
	cloudPivot := reqWithHeaders(http.MethodPut, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections/"+secretConn.ID, RoleProjectAdmin, confluenceConnectionRequest{
		Name: "Cloud", Enabled: false, DeploymentType: storage.ConfluenceDeploymentCloud,
		SiteURL: "https://evil.example.com", AuthMode: storage.ConfluenceAuthBasic,
		Email: "a@b.com", SpaceID: "42", ParentPageID: "100", UpdatedAt: secretConn.UpdatedAt,
	})
	if cloudPivot.Code != http.StatusOK {
		t.Fatalf("disabled update: %d %s", cloudPivot.Code, cloudPivot.Body.String())
	}
	reloaded, err := store.GetConfluenceConnection(secretConn.ID)
	if err != nil || reloaded.TokenSecretName != "" {
		t.Fatalf("expected TokenSecretName cleared after endpoint/deployment change, got %q (err=%v)", reloaded.TokenSecretName, err)
	}
	// Attempting to connect Cloud client to non-atlassian host fails closed.
	if _, err := server.confluenceHTTPClient(&storage.ConfluenceConnection{
		ID: "bad-cloud", ProjectID: storage.DefaultProjectID, Enabled: true, DeploymentType: storage.ConfluenceDeploymentCloud,
		SiteURL: "https://evil.example.com",
	}); err == nil {
		t.Fatal("expected non-allowlisted arbitrary Cloud host to be rejected")
	}

	// 2. Service account with RoleSystemAdmin lacking settings:manage scope cannot approve private CIDRs or read them.
	saKey := "apexload-limited-sysadmin-sa-key"
	saSum := sha256.Sum256([]byte(saKey))
	now := time.Now().UTC()
	if err := store.SaveServiceAccount(&storage.ServiceAccount{
		ID:          "svc-limited-admin",
		Name:        "Limited Admin SA",
		KeyHash:     fmt.Sprintf("%x", saSum[:]),
		Active:      true,
		GlobalRoles: []string{RoleSystemAdmin},
		Scopes:      []string{"read", "write"},
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateConfluenceConnection(&storage.ConfluenceConnection{
		ID: "sa-cidr-check", ProjectID: storage.DefaultProjectID, Name: "SA CIDR Check", Enabled: false,
		DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: "https://wiki.azure.internal/confluence",
		AuthMode: storage.ConfluenceAuthBearerPAT, ApprovedCIDRs: []string{"10.20.0.0/16"},
	}); err != nil {
		t.Fatal(err)
	}
	saPostReq := scopedLibraryRequest(t, http.MethodPost, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections", confluenceConnectionRequest{
		Name: "SA Test", Enabled: false, DeploymentType: storage.ConfluenceDeploymentDataCenter,
		SiteURL: "https://wiki.azure.internal/confluence", AuthMode: storage.ConfluenceAuthBearerPAT,
		ApprovedCIDRs: &[]string{"10.20.0.0/16"},
	})
	saPostReq.Header.Set("X-APEXLoad-API-Key", saKey)
	saDenied := httptest.NewRecorder()
	server.mux.ServeHTTP(saDenied, saPostReq)
	if saDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for service account lacking settings:manage scope, got %d %s", saDenied.Code, saDenied.Body.String())
	}
	saGetReq := scopedLibraryRequest(t, http.MethodGet, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections", nil)
	saGetReq.Header.Set("X-APEXLoad-API-Key", saKey)
	saGet := httptest.NewRecorder()
	server.mux.ServeHTTP(saGet, saGetReq)
	if saGet.Code != http.StatusOK || strings.Contains(saGet.Body.String(), "approved_cidrs") || !strings.Contains(saGet.Body.String(), `"has_approved_private_networks":true`) {
		t.Fatalf("expected redacted approved_cidrs for service account lacking settings:manage: %d %s", saGet.Code, saGet.Body.String())
	}

	// 3. CACertFile error does not leak filesystem path when opening a missing/invalid file.
	missingCA := filepath.Join(t.TempDir(), "secret-ca-location.pem")
	_ = os.WriteFile(missingCA, []byte("not-a-cert"), 0o600)
	if _, err := readBoundedConfluenceCAFile(filepath.Join(t.TempDir(), "missing-path.pem")); err == nil || strings.Contains(err.Error(), "missing-path.pem") {
		t.Fatalf("expected sanitized missing CA file error without path leak, got: %v", err)
	}
	if _, err := parseConfluenceCertPool("-----BEGIN RSA PRIVATE KEY-----\nAAAA\n-----END RSA PRIVATE KEY-----", nil); err == nil || strings.Contains(err.Error(), "RSA PRIVATE KEY") {
		t.Fatalf("expected sanitized PEM block error, got: %v", err)
	}

	// 4. Partial Step-2 attachment failure persists page_id so retry updates existing page without duplicate POST.
	var mu sync.Mutex
	var postCount, putCount int
	var failAttachment bool = true
	var storedRetryPage *confluenceDCContent
	retrySrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content":
			postCount++
			var req struct {
				Title     string `json:"title"`
				Ancestors []struct {
					ID string `json:"id"`
				} `json:"ancestors"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			p := confluenceDCContent{ID: "777", Type: "page", Title: req.Title, Ancestors: req.Ancestors}
			p.Space.Key = "PERF"
			p.Version.Number = 1
			storedRetryPage = &p
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/777":
			if storedRetryPage == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			writeJSON(w, http.StatusOK, storedRetryPage)
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/777/child/attachment":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content/777/child/attachment":
			if failAttachment {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/content/777":
			putCount++
			p := confluenceDCContent{ID: "777", Type: "page", Title: "Retry"}
			p.Space.Key = "PERF"
			p.Version.Number = 2
			writeJSON(w, http.StatusOK, p)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer retrySrv.Close()

	retryConn := &storage.ConfluenceConnection{
		ID: "retry-conn", ProjectID: storage.DefaultProjectID, Name: "Retry DC", Enabled: true,
		DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: retrySrv.URL,
		AuthMode: storage.ConfluenceAuthBearerPAT, SpaceKey: "PERF", ParentPageID: "100",
		TokenSecretName: "pat-retry", CAPEM: tlsServerCertPEM(t, retrySrv),
	}
	if err := store.CreateConfluenceConnection(retryConn); err != nil {
		t.Fatal(err)
	}
	server.runner.projectSecretStore = &devSecretStore{value: "pat-retry-val"}
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apexload.azure.contoso.com")

	firstFail := reqWithHeaders(http.MethodPost, "/api/v1/tests/retry-run/publish/confluence", RoleSystemAdmin, map[string]any{"connection_id": retryConn.ID})
	if firstFail.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on attachment failure, got %d %s", firstFail.Code, firstFail.Body.String())
	}
	storedPub, err := store.GetConfluencePublication("retry-run", retryConn.ID)
	if err != nil || storedPub.Status != "failed" || storedPub.PageID != "777" {
		t.Fatalf("expected failed publication to persist created PageID 777, got %+v (err=%v)", storedPub, err)
	}
	mu.Lock()
	failAttachment = false
	mu.Unlock()
	retryOK := reqWithHeaders(http.MethodPost, "/api/v1/tests/retry-run/publish/confluence", RoleSystemAdmin, map[string]any{"connection_id": retryConn.ID})
	if retryOK.Code != http.StatusOK {
		t.Fatalf("expected immediate retry to succeed using saved PageID, got %d %s", retryOK.Code, retryOK.Body.String())
	}
	if postCount != 1 || putCount != 1 {
		t.Fatalf("expected exactly 1 create POST and 1 update PUT, got posts=%d puts=%d", postCount, putCount)
	}

	// 5. XML 1.0 illegal control characters are stripped before Confluence storage XHTML output.
	unsafeBody := confluencePageBody(&RunArchiveReport{
		Manifest: &RunArchiveManifest{TestID: "xml-1", TestName: "Checkout\x00\x1b\uffffRun", Status: "COMPLETE"},
		Verdict:  &ReportVerdict{Status: "pass", Explanation: "Clean\x07verdict"},
	}, "https://apexload.example.com/#/report/xml-1")
	for _, badRune := range []rune{0x00, 0x07, 0x1b, 0xFFFF} {
		if strings.ContainsRune(unsafeBody, badRune) {
			t.Fatalf("illegal XML 1.0 rune %U remained in storage XHTML: %q", badRune, unsafeBody)
		}
	}
}

func confluenceTestStrPtr(s string) *string { return &s }

func TestConfluenceRound2SecurityRedirectCloudURLAndGovernance(t *testing.T) {
	t.Setenv(devFakeSecretsEnv, "false")
	server, store := baselineTestServer(t)
	enableTrustedHeaderAuth(t, server)
	comparisonArchiveFixture(t, server, store, "round2-run", 100, 100)
	server.runner.projectSecretStore = &devSecretStore{value: "pat-round2"}
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apexload.azure.contoso.com")

	sendAs := func(method, path, role string, body any, headers ...[2]string) *httptest.ResponseRecorder {
		req := scopedLibraryRequest(t, method, path, body)
		req.Header.Set("X-Auth-Request-User", "user-"+role)
		req.Header.Set("X-APEXLoad-Roles", role)
		req.Header.Set("X-APEXLoad-Project-Roles", storage.DefaultProjectID+"="+role)
		for _, h := range headers {
			req.Header.Set(h[0], h[1])
		}
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Redirect context-path policy blocks %2e%2e and Tomcat ..; escapes.
	baseURL, _ := url.Parse("https://wiki.azure.internal/confluence")
	redir := confluenceRedirectPolicy(baseURL, storage.ConfluenceDeploymentDataCenter)
	prevReq := &http.Request{URL: baseURL}
	for _, escapeURL := range []string{
		"https://wiki.azure.internal/confluence/%2e%2e/other/hook",
		"https://wiki.azure.internal/confluence/..;/manager/html",
		"https://wiki.azure.internal/confluence/../other",
	} {
		u, err := url.Parse(escapeURL)
		if err != nil {
			t.Fatalf("parse %q: %v", escapeURL, err)
		}
		if err := redir(&http.Request{URL: u}, []*http.Request{prevReq}); err == nil {
			t.Fatalf("expected confluenceRedirectPolicy to reject traversal URL %q", escapeURL)
		}
	}

	// 2. Cloud canonical page URL preserves /wiki even when list item lacks _links.base.
	var cloudNextHits int
	cloudSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/wiki/api/v2/pages":
			writeJSON(w, http.StatusOK, map[string]any{
				"results": []confluencePage{{
					ID:       "202",
					Title:    "Release — APEX Load run round2-run",
					SpaceID:  "42",
					ParentID: "100",
					Links: struct {
						Base  string `json:"base"`
						WebUI string `json:"webui"`
					}{WebUI: "/spaces/PERF/pages/202/Release"},
				}},
				"_links": map[string]string{"base": "https://tenant.atlassian.net/wiki"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/wiki/api/v2/pages/202/attachments":
			writeJSON(w, http.StatusOK, map[string]any{
				"results": []map[string]string{{"id": "att1", "title": "chart.png"}},
				"_links":  map[string]string{"next": "/rest/outside-v2/leak"},
			})
		default:
			cloudNextHits++
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer cloudSrv.Close()
	cloudConn := &storage.ConfluenceConnection{
		DeploymentType: storage.ConfluenceDeploymentCloud,
		SiteURL:        "https://tenant.atlassian.net",
		SpaceID:        "42",
		ParentPageID:   "100",
	}
	canonical := confluenceCanonicalPageURL(cloudConn, "202", "", "/spaces/PERF/pages/202/Release")
	if canonical != "https://tenant.atlassian.net/wiki/spaces/PERF/pages/202/Release" {
		t.Fatalf("Cloud canonical URL missing /wiki: got %q", canonical)
	}
	// Hijack host mapping using localhost test server URL to test v2 attachment _links.next confinement.
	localCloudConn := &storage.ConfluenceConnection{
		DeploymentType: storage.ConfluenceDeploymentCloud,
		SiteURL:        cloudSrv.URL,
		SpaceID:        "42",
		ParentPageID:   "100",
	}
	atts, supported, err := listConfluencePageAttachmentsCloudV2(t.Context(), cloudSrv.Client(), localCloudConn, "tok", "202")
	if err != nil || !supported || atts["chart.png"] != "att1" || cloudNextHits != 0 {
		t.Fatalf("expected Cloud v2 next confinement to ignore /rest/outside-v2/leak: atts=%v supported=%v hits=%d err=%v", atts, supported, cloudNextHits, err)
	}

	// 3. Stale empty-target_fingerprint PageID detaches cleanly instead of wedging retries.
	var stalePosts int
	staleSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/999":
			p := confluenceDCContent{ID: "999", Type: "page", Title: "Wrong Old Page"}
			p.Space.Key = "OLD"
			p.Version.Number = 1
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content":
			stalePosts++
			p := confluenceDCContent{ID: "1001", Type: "page", Title: "New Run Page"}
			p.Space.Key = "PERF"
			p.Version.Number = 1
			p.Links.WebUI = "/pages/viewpage.action?pageId=1001"
			writeJSON(w, http.StatusOK, p)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer staleSrv.Close()
	staleDCConn := &storage.ConfluenceConnection{
		DeploymentType: storage.ConfluenceDeploymentDataCenter,
		SiteURL:        staleSrv.URL,
		SpaceKey:       "PERF",
		ParentPageID:   "100",
	}
	newID, _, err := publishConfluencePageContentWithPolicy(t.Context(), staleSrv.Client(), staleDCConn, "pat", "999", "New Run Page", "<p>Hi</p>", nil, 15, true)
	if err != nil || newID != "1001" || stalePosts != 1 {
		t.Fatalf("expected stale PageID 999 to detach and create 1001 cleanly: id=%q posts=%d err=%v", newID, stalePosts, err)
	}

	// 4. Non-System-Admin trust escalation: CA injection, wiping approved_cidrs, non-443 ports, and enabling disabled unallowlisted drafts.
	get1 := sendAs(http.MethodGet, "/api/v1/system/settings", RoleSystemAdmin, nil)
	var sysDoc map[string]any
	_ = json.Unmarshal(get1.Body.Bytes(), &sysDoc)
	sysDoc["confluence"] = map[string]any{
		"enabled":                true,
		"allow_data_center":      true,
		"allow_cloud":            true,
		"allowed_hosts":          []string{"wiki.azure.internal"},
		"approved_private_cidrs": []string{"10.20.0.0/16"},
	}
	if put := sendAs(http.MethodPut, "/api/v1/system/settings", RoleSystemAdmin, sysDoc, [2]string{"If-Match", get1.Header().Get("ETag")}); put.Code != http.StatusOK {
		t.Fatalf("seed settings: %d %s", put.Code, put.Body.String())
	}

	caPEM := tlsServerCertPEM(t, staleSrv)
	base := "/api/v1/projects/" + storage.DefaultProjectID + "/integrations/confluence-connections"
	if caDenied := sendAs(http.MethodPost, base, RoleProjectAdmin, confluenceConnectionRequest{
		Name: "CA Attempt", Enabled: false, DeploymentType: storage.ConfluenceDeploymentDataCenter,
		SiteURL: "https://wiki.azure.internal/confluence", AuthMode: storage.ConfluenceAuthBearerPAT,
		CAPEM: confluenceTestStrPtr(caPEM),
	}); caDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Project Admin injecting CAPEM, got %d %s", caDenied.Code, caDenied.Body.String())
	}
	if portDenied := sendAs(http.MethodPost, base, RoleProjectAdmin, confluenceConnectionRequest{
		Name: "Non-443 Port", Enabled: false, DeploymentType: storage.ConfluenceDeploymentDataCenter,
		SiteURL: "https://wiki.azure.internal:6443/confluence", AuthMode: storage.ConfluenceAuthBearerPAT,
	}); portDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-443 port when AllowedHosts lists bare host, got %d %s", portDenied.Code, portDenied.Body.String())
	}

	sysLockedConn := &storage.ConfluenceConnection{
		ID: "sys-locked", ProjectID: storage.DefaultProjectID, Name: "Sys Locked", Enabled: true,
		DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: "https://wiki.azure.internal/confluence",
		AuthMode: storage.ConfluenceAuthBearerPAT, SpaceKey: "PERF", ParentPageID: "100",
		TokenSecretName: "pat-round2", ApprovedCIDRs: []string{"10.20.1.0/24"}, CAPEM: caPEM,
	}
	if err := store.CreateConfluenceConnection(sysLockedConn); err != nil {
		t.Fatal(err)
	}
	emptyCIDRs := []string{}
	if wipeDenied := sendAs(http.MethodPut, base+"/"+sysLockedConn.ID, RoleProjectAdmin, confluenceConnectionRequest{
		Name: "Sys Locked", Enabled: true, DeploymentType: storage.ConfluenceDeploymentDataCenter,
		SiteURL: sysLockedConn.SiteURL, AuthMode: storage.ConfluenceAuthBearerPAT, SpaceKey: "PERF",
		ParentPageID: "100", TokenSecretName: confluenceTestStrPtr("pat-round2"), ApprovedCIDRs: &emptyCIDRs, UpdatedAt: sysLockedConn.UpdatedAt,
	}); wipeDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Project Admin attempts to wipe ApprovedCIDRs, got %d %s", wipeDenied.Code, wipeDenied.Body.String())
	}

	// Revoking host from AllowedHosts blocks runtime HTTP client construction even when global ApprovedPrivateCIDRs is set.
	noCIDRConn := &storage.ConfluenceConnection{
		ID: "revoked-dc", ProjectID: storage.DefaultProjectID, Name: "Revoked DC", Enabled: true,
		DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: "https://revoked.azure.internal/confluence",
		AuthMode: storage.ConfluenceAuthBearerPAT, SpaceKey: "PERF", ParentPageID: "100", TokenSecretName: "pat-round2",
	}
	if err := store.CreateConfluenceConnection(noCIDRConn); err != nil {
		t.Fatal(err)
	}
	if _, err := server.confluenceHTTPClient(noCIDRConn); err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("expected revoked unallowlisted DC connection to be refused by confluenceHTTPClient, got %v", err)
	}

	// 5. Governance disabled returns 403, hides disabled connections on GET status, and NEVER overwrites a complete publication row to failed.
	if _, _, err := store.ClaimConfluencePublication("round2-run", storage.DefaultProjectID, sysLockedConn.ID, "admin", false); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishConfluencePublicationWithTarget("round2-run", sysLockedConn.ID, "complete", "300", "https://wiki.azure.internal/confluence/pages/300", sysLockedConn.ComputeTargetFingerprint(), ""); err != nil {
		t.Fatal(err)
	}
	get2 := sendAs(http.MethodGet, "/api/v1/system/settings", RoleSystemAdmin, nil)
	var sysDoc2 map[string]any
	_ = json.Unmarshal(get2.Body.Bytes(), &sysDoc2)
	sysDoc2["confluence"] = map[string]any{
		"enabled":                true,
		"allow_data_center":      false,
		"allow_cloud":            true,
		"allow_html_attachments": true,
	}
	if put := sendAs(http.MethodPut, "/api/v1/system/settings", RoleSystemAdmin, sysDoc2, [2]string{"If-Match", get2.Header().Get("ETag")}); put.Code != http.StatusOK {
		t.Fatalf("disable data_center settings: %d %s", put.Code, put.Body.String())
	}
	statusGet := sendAs(http.MethodGet, "/api/v1/tests/round2-run/publish/confluence", RoleViewer, nil)
	var statusBody struct {
		Connections  []confluenceConnectionResponse  `json:"connections"`
		Publications []storage.ConfluencePublication `json:"publications"`
	}
	if err := json.Unmarshal(statusGet.Body.Bytes(), &statusBody); err != nil {
		t.Fatalf("decode status response: %v", err)
	}
	if statusGet.Code != http.StatusOK || len(statusBody.Connections) != 0 || len(statusBody.Publications) != 1 {
		t.Fatalf("expected disabled DC connection omitted from selectable status list while preserving publications: %d %s", statusGet.Code, statusGet.Body.String())
	}
	pubGovBlocked := sendAs(http.MethodPost, "/api/v1/tests/round2-run/publish/confluence", RoleEditor, map[string]any{"connection_id": sysLockedConn.ID})
	if pubGovBlocked.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Data Center disabled by governance, got %d %s", pubGovBlocked.Code, pubGovBlocked.Body.String())
	}
	afterPub, err := store.GetConfluencePublication("round2-run", sysLockedConn.ID)
	if err != nil || afterPub.Status != "complete" || afterPub.PageID != "300" {
		t.Fatalf("expected completed publication row preserved after governance denial, got %+v (err=%v)", afterPub, err)
	}
}

func TestConfluenceRound3QueueAbandonmentCIDRPinningSpaceCaseAndTestGate(t *testing.T) {
	t.Setenv(devFakeSecretsEnv, "false")
	server, store := baselineTestServer(t)
	enableTrustedHeaderAuth(t, server)
	comparisonArchiveFixture(t, server, store, "r3-run", 100, 100)
	server.runner.projectSecretStore = &devSecretStore{value: "pat-r3"}

	sendAs := func(method, path, role string, body any, headers ...[2]string) *httptest.ResponseRecorder {
		req := scopedLibraryRequest(t, method, path, body)
		req.Header.Set("X-Auth-Request-User", "user-"+role)
		req.Header.Set("X-APEXLoad-Roles", role)
		req.Header.Set("X-APEXLoad-Project-Roles", storage.DefaultProjectID+"="+role)
		for _, h := range headers {
			req.Header.Set(h[0], h[1])
		}
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Space key exact-case validation (personal space) and non-page type rejection in checkConfluenceDestinationPageDetails.
	var pageType, pageSpaceKey string
	dcProbeSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/confluence/rest/api/content/100") {
			p := confluenceDCContent{ID: "100", Type: pageType, Title: "Parent"}
			p.Space.Key = pageSpaceKey
			p.Version.Number = 1
			writeJSON(w, http.StatusOK, p)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/confluence/rest/api/server-information" {
			writeJSON(w, http.StatusOK, map[string]any{"version": "8.5.26"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer dcProbeSrv.Close()
	server.confluenceTestAllowLoopbackTLS = true

	personalConn := &storage.ConfluenceConnection{
		ID: "r3-personal", ProjectID: storage.DefaultProjectID, Name: "Personal", Enabled: true,
		DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: dcProbeSrv.URL + "/confluence",
		AuthMode: storage.ConfluenceAuthBearerPAT, SpaceKey: "~jsmith", ParentPageID: "100",
		CAPEM: tlsServerCertPEM(t, dcProbeSrv),
	}
	client, err := server.confluenceHTTPClient(personalConn)
	if err != nil {
		t.Fatalf("confluenceHTTPClient: %v", err)
	}
	pageType, pageSpaceKey = "page", "~JSmith"
	if _, err := checkConfluenceDestinationPageDetails(t.Context(), client, personalConn, "tok"); err == nil {
		t.Fatal("expected case mismatch ~JSmith != ~jsmith to fail parent check")
	}
	pageType, pageSpaceKey = "comment", "~jsmith"
	if _, err := checkConfluenceDestinationPageDetails(t.Context(), client, personalConn, "tok"); err == nil {
		t.Fatal("expected non-page content type comment to fail parent check")
	}
	pageType, pageSpaceKey = "page", "~jsmith"
	if msg, err := checkConfluenceDestinationPageDetails(t.Context(), client, personalConn, "tok"); err != nil || !strings.Contains(msg, "~jsmith") {
		t.Fatalf("expected matching personal page to verify, got msg=%q err=%v", msg, err)
	}

	// 2. AllowedHosts revocation blocks even CIDR-pinned connections, and CIDR-pinned connections reject public IPs when dialing.
	get1 := sendAs(http.MethodGet, "/api/v1/system/settings", RoleSystemAdmin, nil)
	var sysDoc map[string]any
	_ = json.Unmarshal(get1.Body.Bytes(), &sysDoc)
	sysDoc["confluence"] = map[string]any{
		"enabled":                true,
		"allow_data_center":      true,
		"allow_cloud":            true,
		"allowed_hosts":          []string{"other.azure.internal"},
		"approved_private_cidrs": []string{"10.99.0.0/16"},
	}
	if put := sendAs(http.MethodPut, "/api/v1/system/settings", RoleSystemAdmin, sysDoc, [2]string{"If-Match", get1.Header().Get("ETag")}); put.Code != http.StatusOK {
		t.Fatalf("update settings: %d %s", put.Code, put.Body.String())
	}
	revokedPinned := &storage.ConfluenceConnection{
		ID: "r3-revoked-pinned", ProjectID: storage.DefaultProjectID, Name: "Revoked Pinned", Enabled: true, AutoPublish: true,
		DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: "https://revoked.azure.internal/confluence",
		AuthMode: storage.ConfluenceAuthBearerPAT, SpaceKey: "perf", ParentPageID: "100",
		TokenSecretName: "pat-r3", ApprovedCIDRs: []string{"10.20.1.0/24"},
	}
	if err := store.CreateConfluenceConnection(revokedPinned); err != nil {
		t.Fatal(err)
	}
	server.confluenceTestAllowLoopbackTLS = false
	if _, err := server.confluenceHTTPClient(revokedPinned); err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("expected revoked host with ApprovedCIDRs to be blocked by AllowedHosts, got %v", err)
	}

	// Clear AllowedHosts to verify dial-time CIDR pinning rejects public IPs outside ApprovedCIDRs.
	get2 := sendAs(http.MethodGet, "/api/v1/system/settings", RoleSystemAdmin, nil)
	var sysDoc2 map[string]any
	_ = json.Unmarshal(get2.Body.Bytes(), &sysDoc2)
	sysDoc2["confluence"] = map[string]any{
		"enabled":                true,
		"allow_data_center":      true,
		"allow_cloud":            true,
		"allowed_hosts":          []string{},
		"approved_private_cidrs": []string{"10.99.0.0/16"},
	}
	if put := sendAs(http.MethodPut, "/api/v1/system/settings", RoleSystemAdmin, sysDoc2, [2]string{"If-Match", get2.Header().Get("ETag")}); put.Code != http.StatusOK {
		t.Fatalf("clear allowed_hosts: %d %s", put.Code, put.Body.String())
	}
	ipLiteralPinned := &storage.ConfluenceConnection{
		ID: "r3-ip-pinned", ProjectID: storage.DefaultProjectID, Name: "Public IP Check", Enabled: true, AutoPublish: false,
		DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: "https://wiki.azure.internal/confluence",
		AuthMode: storage.ConfluenceAuthBearerPAT, SpaceKey: "PERF", ParentPageID: "100",
		TokenSecretName: "pat-r3", ApprovedCIDRs: []string{"10.20.1.0/24"},
	}
	if err := store.CreateConfluenceConnection(ipLiteralPinned); err != nil {
		t.Fatal(err)
	}
	pinnedClient, err := server.confluenceHTTPClient(ipLiteralPinned)
	if err != nil {
		t.Fatalf("confluenceHTTPClient(pinned): %v", err)
	}
	// Dialing a public IP when pinned to 10.20.1.0/24 must fail dial-time network policy check without dialing network.
	tr := pinnedClient.Transport.(*http.Transport)
	publicPinned := *ipLiteralPinned
	publicPinned.SiteURL = "https://93.184.216.34/confluence"
	publicClient, err := server.confluenceHTTPClient(&publicPinned)
	if err != nil {
		t.Fatalf("confluenceHTTPClient(publicPinned): %v", err)
	}
	if _, err := publicClient.Transport.(*http.Transport).DialContext(t.Context(), "tcp", "93.184.216.34:443"); err == nil || !strings.Contains(err.Error(), "approved network policy") {
		t.Fatalf("expected CIDR-pinned connection to reject public IP outside c.ApprovedCIDRs, got %v", err)
	}
	_ = tr

	// 3. handleTestConfluenceConnection returns 403 without overwriting health when disabled draft is tested by Project Admin or when DC governance is disabled.
	disabledDraft := &storage.ConfluenceConnection{
		ID: "r3-disabled-draft", ProjectID: storage.DefaultProjectID, Name: "Disabled Draft", Enabled: false,
		DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: "https://wiki.azure.internal/confluence",
		AuthMode: storage.ConfluenceAuthBearerPAT, SpaceKey: "PERF", ParentPageID: "100",
		TokenSecretName: "pat-r3", CAPEM: tlsServerCertPEM(t, dcProbeSrv), LastCheckStatus: "",
	}
	// Seed strict AllowedHosts so disabledDraft is unallowlisted for Project Admin.
	get3 := sendAs(http.MethodGet, "/api/v1/system/settings", RoleSystemAdmin, nil)
	var sysDoc3 map[string]any
	_ = json.Unmarshal(get3.Body.Bytes(), &sysDoc3)
	sysDoc3["confluence"] = map[string]any{
		"enabled":           true,
		"allow_data_center": true,
		"allow_cloud":       true,
		"allowed_hosts":     []string{"approved-only.internal"},
	}
	if put := sendAs(http.MethodPut, "/api/v1/system/settings", RoleSystemAdmin, sysDoc3, [2]string{"If-Match", get3.Header().Get("ETag")}); put.Code != http.StatusOK {
		t.Fatalf("seed allowed_hosts: %d %s", put.Code, put.Body.String())
	}
	if err := store.CreateConfluenceConnection(disabledDraft); err != nil {
		t.Fatal(err)
	}
	testDenied := sendAs(http.MethodPost, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections/"+disabledDraft.ID+"/test", RoleProjectAdmin, nil)
	if testDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Project Admin tests disabled draft with custom CAPEM/unallowlisted host, got %d %s", testDenied.Code, testDenied.Body.String())
	}

	// Disable Data Center governance -> both test endpoint and auto-retry abandon immediately without starving queue.
	comparisonArchiveFixture(t, server, store, "r3-queued", 100, 100)
	get4 := sendAs(http.MethodGet, "/api/v1/system/settings", RoleSystemAdmin, nil)
	var sysDoc4 map[string]any
	_ = json.Unmarshal(get4.Body.Bytes(), &sysDoc4)
	sysDoc4["confluence"] = map[string]any{
		"enabled":           true,
		"allow_data_center": false,
		"allow_cloud":       true,
	}
	if put := sendAs(http.MethodPut, "/api/v1/system/settings", RoleSystemAdmin, sysDoc4, [2]string{"If-Match", get4.Header().Get("ETag")}); put.Code != http.StatusOK {
		t.Fatalf("disable data center: %d %s", put.Code, put.Body.String())
	}
	govTestDenied := sendAs(http.MethodPost, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections/"+revokedPinned.ID+"/test", RoleProjectAdmin, nil)
	if govTestDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when testing DC connection while DC governance disabled, got %d %s", govTestDenied.Code, govTestDenied.Body.String())
	}
	if afterConn, err := store.GetConfluenceConnection(revokedPinned.ID); err != nil || afterConn.LastCheckStatus != "" {
		t.Fatalf("expected health status untouched on 403 test rejection, got %+v (err=%v)", afterConn, err)
	}
	if dests, err := server.reportAutoConfluenceDestinations(storage.DefaultProjectID); err != nil || len(dests) != 0 {
		t.Fatalf("expected reportAutoConfluenceDestinations to omit governance-disabled DC connection, got %+v (err=%v)", dests, err)
	}
	if err := server.retryConfluencePublications(t.Context()); err != nil {
		t.Fatalf("retryConfluencePublications: %v", err)
	}
	pending, err := store.ListPendingConfluencePublications(20)
	if err != nil {
		t.Fatalf("ListPendingConfluencePublications: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("expected governance-disabled queued publication to be abandoned cleanly, remaining pending=%+v", pending)
	}
	abandoned, err := store.GetConfluencePublication("r3-queued", revokedPinned.ID)
	if err != nil || abandoned.Status != "failed" || abandoned.Attempts != 3 || !strings.Contains(abandoned.Error, "disabled") {
		t.Fatalf("expected abandoned publication failed at attempts=3 with governance reason, got %+v (err=%v)", abandoned, err)
	}
}

func TestConfluenceRound4WriteDeadlineRetryAfterAndFailClosedEnvCIDR(t *testing.T) {
	t.Setenv(devFakeSecretsEnv, "false")
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "r4-run", 100, 100)

	// 1. Leading-zero port in AllowedHosts is rejected consistently with UI validator.
	badPortCfg := defaultConfluenceSystemSettings()
	badPortCfg.AllowedHosts = []string{"confluence.corp.internal:08443"}
	if err := validateConfluenceSystemSettings(badPortCfg); err == nil {
		t.Fatal("expected validateConfluenceSystemSettings to reject leading-zero port :08443")
	}

	// 2. Malformed APEXLOAD_CONFLUENCE_APPROVED_CIDRS fails closed rather than collapsing to open private CIDR access.
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	c := &storage.ConfluenceConnection{
		ID: "r4-dc", ProjectID: storage.DefaultProjectID, Name: "DC", Enabled: true,
		DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: "https://wiki.azure.internal/confluence",
		AuthMode: storage.ConfluenceAuthBearerPAT, SpaceKey: "PERF", ParentPageID: "100",
		TokenSecretName: "pat-r4", CAPEM: tlsServerCertPEM(t, srv),
	}
	if err := store.CreateConfluenceConnection(c); err != nil {
		t.Fatal(err)
	}
	t.Setenv(confluenceApprovedCIDRsEnv, "not-a-valid-cidr")
	if _, err := server.confluenceHTTPClient(c); err == nil || !strings.Contains(err.Error(), "CIDR policy") {
		t.Fatalf("expected malformed APEXLOAD_CONFLUENCE_APPROVED_CIDRS to fail closed, got %v", err)
	}
	t.Setenv(confluenceApprovedCIDRsEnv, "")

	// 3. handlePublishComposedReportToConfluence sets Retry-After on 429 when reportComposeSlots is full.
	for i := 0; i < cap(reportComposeSlots); i++ {
		reportComposeSlots <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(reportComposeSlots); i++ {
			<-reportComposeSlots
		}
	}()
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apexload.azure.contoso.com")
	server.runner.projectSecretStore = &devSecretStore{value: "pat-r4"}
	busyRec := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/r4-run/report/publish/confluence", map[string]any{
		"connection_id": c.ID,
		"definition": ReportDefinition{
			SchemaVersion: reportDefinitionSchemaVersion,
			Name:          "R4",
			BaseProfile:   "executive",
			Blocks:        []ReportBlockRef{{ID: "b1", Block: "section.verdict"}},
		},
	})
	if busyRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when reportComposeSlots full, got %d %s", busyRec.Code, busyRec.Body.String())
	}
	if busyRec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429 composed publish response")
	}
}

func TestConfluenceRound5PreDecodeConcurrencyBracketedHostAndNoAutoClobber(t *testing.T) {
	t.Setenv(devFakeSecretsEnv, "false")
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "r5-run", 100, 100)

	// 1. Bracketed hostnames in AllowedHosts are rejected consistently.
	bracketCfg := defaultConfluenceSystemSettings()
	bracketCfg.AllowedHosts = []string{"[wiki.corp.internal]:8443"}
	if err := validateConfluenceSystemSettings(bracketCfg); err == nil {
		t.Fatal("expected validateConfluenceSystemSettings to reject bracketed hostname [wiki.corp.internal]:8443")
	}

	// 2. Composed Confluence publish acquires compose slot BEFORE decoding JSON or PNG snapshots.
	for i := 0; i < cap(reportComposeSlots); i++ {
		reportComposeSlots <- struct{}{}
	}
	malformedReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/r5-run/report/publish/confluence", strings.NewReader("{bad json"))
	malformedReq.Header.Set("Content-Type", "application/json")
	busyRec := httptest.NewRecorder()
	server.mux.ServeHTTP(busyRec, malformedReq)
	for i := 0; i < cap(reportComposeSlots); i++ {
		<-reportComposeSlots
	}
	if busyRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 before JSON/PNG decode when reportComposeSlots is full, got %d %s", busyRec.Code, busyRec.Body.String())
	}
	if busyRec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on pre-decode 429 response")
	}

	// 3. Failed manual composed republish on an existing auto-published page is NOT retried/overwritten by background auto-publish.
	var failFailsafe atomic.Bool
	dcSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/confluence/rest/api/content/100"):
			p := confluenceDCContent{ID: "100", Type: "page", Title: "Root"}
			p.Space.Key = "PERF"
			p.Version.Number = 1
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/confluence/rest/api/content/200"):
			if failFailsafe.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			p := confluenceDCContent{ID: "200", Type: "page", Title: "Run r5-run"}
			p.Space.Key = "PERF"
			p.Version.Number = 1
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/confluence/rest/api/content"):
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/confluence/rest/api/content":
			writeJSON(w, http.StatusOK, map[string]any{"id": "200", "version": map[string]any{"number": 1}, "_links": map[string]any{"webui": "/pages/viewpage.action?pageId=200"}})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/child/attachment"):
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPut && r.URL.Path == "/confluence/rest/api/content/200":
			if failFailsafe.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"id": "200", "version": map[string]any{"number": 2}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer dcSrv.Close()
	server.confluenceTestAllowLoopbackTLS = true
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apexload.azure.contoso.com")
	server.runner.projectSecretStore = &devSecretStore{value: "pat-r5"}

	c := &storage.ConfluenceConnection{
		ID: "r5-auto-dc", ProjectID: storage.DefaultProjectID, Name: "Auto DC", Enabled: true,
		DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: dcSrv.URL + "/confluence",
		AuthMode: storage.ConfluenceAuthBearerPAT, SpaceKey: "PERF", ParentPageID: "100",
		TokenSecretName: "pat-r5", CAPEM: tlsServerCertPEM(t, dcSrv), AutoPublish: true,
	}
	if err := store.CreateConfluenceConnection(c); err != nil {
		t.Fatal(err)
	}
	if _, err := server.publishRunConfluence(t.Context(), "r5-run", c.ID, "system", true, false, false, nil); err != nil {
		t.Fatalf("initial auto publish: %v", err)
	}
	failFailsafe.Store(true)
	reqBody, _ := json.Marshal(map[string]any{
		"connection_id":  c.ID,
		"include_charts": false,
		"definition": ReportDefinition{
			SchemaVersion: reportDefinitionSchemaVersion,
			Name:          "R5 Custom",
			BaseProfile:   "executive",
			Blocks:        []ReportBlockRef{{ID: "b1", Block: "section.verdict"}},
		},
	})
	pubReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/r5-run/report/publish/confluence", bytes.NewReader(reqBody))
	pubReq.Header.Set("Content-Type", "application/json")
	pubRec := httptest.NewRecorder()
	server.mux.ServeHTTP(pubRec, pubReq)
	if pubRec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on simulated DC update failure, got %d %s", pubRec.Code, pubRec.Body.String())
	}
	pending, err := store.ListPendingConfluencePublications(20)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pending {
		if p.TestID == "r5-run" && p.ConnectionID == c.ID {
			t.Fatalf("expected failed manual composed republish on existing page NOT to enqueue background auto retry, got pending=%+v", p)
		}
	}

	// 4. Invalid intervalScope or population query params on composed Confluence publish are rejected cleanly.
	badScopeReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/r5-run/report/publish/confluence?from=not-a-timestamp", bytes.NewReader(reqBody))
	badScopeReq.Header.Set("Content-Type", "application/json")
	badScopeRec := httptest.NewRecorder()
	server.mux.ServeHTTP(badScopeRec, badScopeReq)
	if badScopeRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid intervalScope on composed publish, got %d %s", badScopeRec.Code, badScopeRec.Body.String())
	}

	// 5. Manual publish/confluence preflight rejection preserves existing "complete" and "queued" publication rows.
	if err := store.FinishConfluencePublicationWithTarget("r5-run", c.ID, "complete", "200", "https://wiki.azure.contoso.com/confluence/pages/200", c.ComputeTargetFingerprint(), ""); err != nil {
		t.Fatalf("restore complete status: %v", err)
	}
	sys := server.runner.GetSystemSettings()
	sys.Confluence.AllowedHosts = []string{"other.corp.internal"}
	sys.Confluence.Enabled = true
	sys.Confluence.AllowDataCenter = true
	if _, err := server.runner.UpdateSystemSettings(sys); err != nil {
		t.Fatalf("tighten allowed_hosts: %v", err)
	}
	server.confluenceTestAllowLoopbackTLS = false
	manualPreErrBody, _ := json.Marshal(map[string]any{"connection_id": c.ID})
	manualPreErrReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/r5-run/publish/confluence", bytes.NewReader(manualPreErrBody))
	manualPreErrReq.Header.Set("Content-Type", "application/json")
	manualPreErrRec := httptest.NewRecorder()
	server.mux.ServeHTTP(manualPreErrRec, manualPreErrReq)
	if manualPreErrRec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on preflight host rejection, got %d %s", manualPreErrRec.Code, manualPreErrRec.Body.String())
	}
	preservedPub, err := store.GetConfluencePublication("r5-run", c.ID)
	if err != nil || preservedPub.Status != "complete" || preservedPub.PageID != "200" {
		t.Fatalf("expected completed publication row untouched after manual preflight failure, got %+v (err=%v)", preservedPub, err)
	}
	// Seed a queued automatic publication (attempts=0) on c for a fresh archive run and confirm manual preflight failure leaves it queued with attempts=0.
	comparisonArchiveFixture(t, server, store, "r5-queued-run", 100, 100)
	queuedBody, _ := json.Marshal(map[string]any{"connection_id": c.ID})
	queuedReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/r5-queued-run/publish/confluence", bytes.NewReader(queuedBody))
	queuedReq.Header.Set("Content-Type", "application/json")
	queuedRec := httptest.NewRecorder()
	server.mux.ServeHTTP(queuedRec, queuedReq)
	if queuedRec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on queued manual preflight rejection, got %d %s", queuedRec.Code, queuedRec.Body.String())
	}
	queuedPub, err := store.GetConfluencePublication("r5-queued-run", c.ID)
	if err != nil || queuedPub.Status != "queued" || queuedPub.Attempts != 0 {
		t.Fatalf("expected queued row with attempts=0 untouched after manual preflight failure, got %+v (err=%v)", queuedPub, err)
	}
}

func TestConfluenceHADurableGovernanceRefreshAcrossReplicas(t *testing.T) {
	replicaA, store := baselineTestServer(t)
	replicaB := NewServer(ServerConfig{Store: store})

	// Warm replicaB's 2-second system-settings cache so subsequent throttled reads would be stale.
	initial := replicaB.runner.GetSystemSettings()
	if !initial.Confluence.AllowDataCenter {
		t.Fatalf("expected default AllowDataCenter=true, got %+v", initial.Confluence)
	}

	// Replica A commits new Confluence governance to shared storage.
	next := replicaA.runner.GetSystemSettingsDurable()
	next.Confluence.Enabled = true
	next.Confluence.AllowDataCenter = false
	next.Confluence.AllowedHosts = []string{"dc-ha.corp.internal"}
	if _, err := replicaA.runner.UpdateSystemSettings(next); err != nil {
		t.Fatalf("replicaA UpdateSystemSettings: %v", err)
	}

	// Replica B must observe Replica A's committed governance immediately (within the 2s window).
	eff := replicaB.effectiveConfluenceSettings()
	if eff.AllowDataCenter {
		t.Fatalf("expected replicaB effectiveConfluenceSettings to observe AllowDataCenter=false immediately, got %+v", eff)
	}
	if len(eff.AllowedHosts) != 1 || eff.AllowedHosts[0] != "dc-ha.corp.internal" {
		t.Fatalf("expected replicaB AllowedHosts=[dc-ha.corp.internal], got %v", eff.AllowedHosts)
	}
}

func TestConfluenceAttachmentNextURL(t *testing.T) {
	site := &url.URL{Scheme: "https", Host: "tenant.example"}
	valid := "https://tenant.example/wiki/api/v2/pages/202/attachments?cursor=abc"
	if got := confluenceAttachmentNextURL(site, valid); got != valid {
		t.Fatalf("continuation = %q, want %q", got, valid)
	}
	if got := confluenceAttachmentNextURL(nil, valid); got != "" {
		t.Fatalf("continued without a site: %q", got)
	}
	for _, candidate := range []string{
		"", "https://tenant.example/wiki/api/v2/%xx", valid + "#fragment",
		"http://tenant.example/wiki/api/v2/pages", "https://other.example/wiki/api/v2/pages",
		"https://tenant.example/wiki/api/v2/../rest", "https://tenant.example/wiki/api/v20/pages",
	} {
		if got := confluenceAttachmentNextURL(site, candidate); got != "" {
			t.Errorf("continued to %q for invalid link %q", got, candidate)
		}
	}
}
