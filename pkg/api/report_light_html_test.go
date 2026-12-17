package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

func extractLightDashboardJSON(t *testing.T, htmlDoc []byte) lightDashboardPayload {
	t.Helper()
	s := string(htmlDoc)
	const startMarker = `<script type="application/json" id="apexload-light-data">`
	start := strings.Index(s, startMarker)
	if start < 0 {
		t.Fatalf("missing light dashboard JSON script tag")
	}
	rest := s[start+len(startMarker):]
	end := strings.Index(rest, `</script>`)
	if end < 0 {
		t.Fatalf("unterminated light dashboard JSON script tag")
	}
	var payload lightDashboardPayload
	if err := json.Unmarshal([]byte(rest[:end]), &payload); err != nil {
		t.Fatalf("unmarshal light dashboard payload: %v", err)
	}
	return payload
}

func TestLightDashboardPayloadBoundsAndRollup(t *testing.T) {
	baseTime := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	byTx := make(map[string]RunArchiveActionStats, 1000)
	slaRows := make(map[string]SLAComplianceRow, 1000)
	groupItems := make(map[string]ArchiveMetricPopulation, 1000)
	for i := 0; i < 1000; i++ {
		name := fmt.Sprintf("tx_%04d", i)
		p95 := float64(10 + i%200)
		errs := int64(i % 3)
		kind := "pass"
		res := "Pass"
		if i == 777 {
			kind = "fail"
			res = "Fail"
			p95 = 9999
			errs = 50
		} else if i == 333 {
			kind = "warn"
			res = "Warn"
			errs = 10
		}
		st := RunArchiveActionStats{
			Transactions:  100 + int64(i),
			Errors:        errs,
			ErrorPct:      float64(errs) * 100 / float64(100+i),
			AvgResponseMs: 50,
			MinResponseMs: 5,
			MaxResponseMs: p95 + 20,
			P95Ms:         p95,
			Origin:        archiveTransactionOriginScript,
		}
		byTx[name] = st
		slaRows[name] = SLAComplianceRow{Name: name, Volume: st.Transactions, P95Ms: p95, SLAMs: 500, HasSLA: true, ErrorPct: st.ErrorPct, Result: res, ResultKind: kind}
		groupItems[name] = ArchiveMetricPopulation{RunArchiveActionStats: st}
	}

	timeline := make([]RunArchiveSummaryPoint, 1000)
	for i := range timeline {
		p95 := 45.0
		errPct := 0.2
		if i == 420 {
			p95 = 8800.0
			errPct = 42.5
		}
		timeline[i] = RunArchiveSummaryPoint{
			Timestamp:    baseTime.Add(time.Duration(i) * time.Second),
			ActiveVUsers: int64(10 + (i % 50)),
			TPS:          120.5,
			TargetTPS:    150.0,
			P95Ms:        p95,
			ErrorPct:     errPct,
			TotalTx:      120,
			TotalErrors:  1,
		}
	}

	errPatterns := make([]RunArchiveErrorPattern, 30)
	for i := range errPatterns {
		errPatterns[i] = RunArchiveErrorPattern{
			Signature: fmt.Sprintf("HTTP 502 err-%02d", i),
			Sample:    strings.Repeat("X", 400),
			Count:     int64(100 - i),
			Actions:   []string{"checkout", "login", "search", "cart", "pay", "extra-ignored"},
			Snapshot: &protocol.ErrorSnapshot{
				ResponseBody: "SECRET_RAW_ERROR_BODY_SHOULD_NOT_EMBED",
			},
		}
	}

	report := &RunArchiveReport{
		Manifest: &RunArchiveManifest{
			TestID:      "heavy-run-1000",
			TestName:    "Peak 1000 Txn Run",
			Status:      "COMPLETE",
			CreatedAt:   baseTime,
			CompletedAt: baseTime.Add(1000 * time.Second),
		},
		Overview: RunArchiveOverview{
			Transactions: 100000,
			Errors:       250,
			ErrorPct:     0.25,
			P95Ms:        320,
			PeakTPS:      200,
		},
		ByTransaction: byTx,
		SLARows:       slaRows,
		GroupBreakdown: map[string]map[string]RunArchiveGroupBreakdown{
			"transaction": {
				"CheckoutGroup": {
					Totals: ArchiveMetricPopulation{RunArchiveActionStats: RunArchiveActionStats{Transactions: 50000, Errors: 100, P95Ms: 250}},
					Items:  groupItems,
				},
			},
		},
		SummaryTimeline: timeline,
		ErrorPatterns:   errPatterns,
	}

	profile, _ := lookupRunArchiveReportProfile("engineer")
	htmlDoc, _, err := renderLightDashboardHTML(report, profile, nil, nil, lightDashboardRenderOptions{
		FullReportURL: "https://apexload.corp.internal/#/report/heavy-run-1000",
	})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML: %v", err)
	}
	if len(htmlDoc) >= 450*1024 {
		t.Fatalf("light dashboard exceeded size cap: %d bytes", len(htmlDoc))
	}
	if strings.Contains(string(htmlDoc), "SECRET_RAW_ERROR_BODY_SHOULD_NOT_EMBED") {
		t.Fatal("raw HTTP error snapshot leaked into light dashboard HTML")
	}

	payload := extractLightDashboardJSON(t, htmlDoc)
	txSummary, ok := payload.Transactions["transaction"]
	if !ok {
		t.Fatal("missing transaction summary in payload")
	}
	if txSummary.TotalCount != 1000 || txSummary.ShownCount != 25 || txSummary.OmittedCount != 975 || len(txSummary.Rows) != 26 {
		t.Fatalf("unexpected transaction bounds: %+v (rows=%d)", txSummary, len(txSummary.Rows))
	}
	if txSummary.Rows[0].Name != "tx_0777" || txSummary.Rows[1].Name != "tx_0333" {
		t.Fatalf("unexpected priority ordering: first=%q second=%q", txSummary.Rows[0].Name, txSummary.Rows[1].Name)
	}
	rollup := txSummary.Rows[25]
	if !rollup.IsRollup || rollup.Name != "(Other 975 transactions)" || !rollup.Approximate {
		t.Fatalf("unexpected rollup row: %+v", rollup)
	}

	if len(payload.Timeline) != maxLightTimelinePoints {
		t.Fatalf("timeline len = %d, want %d", len(payload.Timeline), maxLightTimelinePoints)
	}
	var foundSpike bool
	for _, pt := range payload.Timeline {
		if pt.P95Ms == 8800.0 && pt.ErrorPct == 42.5 {
			foundSpike = true
			break
		}
	}
	if !foundSpike {
		t.Fatal("downsampled timeline lost interior latency/error spike")
	}
	if len(payload.ErrorPatterns) != maxLightErrorPatterns || payload.ErrorsTruncated != 10 {
		t.Fatalf("error patterns len=%d truncated=%d", len(payload.ErrorPatterns), payload.ErrorsTruncated)
	}
	if payload.FullReportURL != "https://apexload.corp.internal/#/report/heavy-run-1000" {
		t.Fatalf("unexpected full_report_url: %q", payload.FullReportURL)
	}
}

func TestLightDashboardHTMLSafetyAndCSP(t *testing.T) {
	xssPayload := `</script><script>alert(1)</script>` + "\u2028\u2029"
	report := &RunArchiveReport{
		Manifest: &RunArchiveManifest{
			TestID:   "xss-run",
			TestName: xssPayload,
			Status:   "COMPLETE",
		},
		ByTransaction: map[string]RunArchiveActionStats{
			xssPayload: {Transactions: 10, Errors: 1, P95Ms: 50},
		},
		ErrorPatterns: []RunArchiveErrorPattern{
			{Signature: xssPayload, Sample: xssPayload, Count: 1},
		},
	}
	profile, _ := lookupRunArchiveReportProfile("executive")
	htmlDoc, cspHeader, err := renderLightDashboardHTML(report, profile, nil, nil, lightDashboardRenderOptions{})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML: %v", err)
	}
	docStr := string(htmlDoc)
	if strings.Contains(strings.ToLower(docStr), "<script>alert(1)") {
		t.Fatal("unescaped </script><script> injection detected in rendered HTML")
	}
	if !strings.Contains(docStr, `\u003c/script\u003e`) {
		t.Fatal("expected JSON \\u003c escaping for script breakouts")
	}

	sum := sha256.Sum256([]byte(lightDashboardScript))
	wantHash := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	if !strings.Contains(cspHeader, wantHash) || !strings.Contains(docStr, wantHash) {
		t.Fatalf("CSP script hash mismatch: header=%q", cspHeader)
	}
	for _, banned := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function"} {
		if strings.Contains(lightDashboardScript, banned) {
			t.Fatalf("unsafe DOM/JS primitive %q found in lightDashboardScript", banned)
		}
	}
}

func TestLightDashboardComposeArchiveAndSectionRemoval(t *testing.T) {
	pinReportGeneratedAt(t)
	disableChromiumForTest(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "light-comp", 100, 100)

	def := ReportDefinition{
		SchemaVersion: reportDefinitionSchemaVersion,
		Name:          "Custom Light Def",
		BaseProfile:   "engineer",
		Population:    "transaction",
		Blocks: []ReportBlockRef{
			{ID: "b1", Block: "section.verdict"},
			{ID: "b2", Block: "card.kpi_scorecard"},
			{ID: "b3", Block: "section.test_setup"},
		},
	}

	previewResp := composeHTTP(t, server, "/api/v1/tests/light-comp/report/compose?format=light_html&preview=1", composeRequestBody(t, ComposeRequest{Definition: def}), nil)
	if previewResp.Code != http.StatusOK {
		t.Fatalf("preview compose status = %d %s", previewResp.Code, previewResp.Body.String())
	}
	if csp := previewResp.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "'sha256-") {
		t.Fatalf("missing SHA-256 CSP on compose light_html response: %q", csp)
	}
	payload := extractLightDashboardJSON(t, previewResp.Body.Bytes())
	if !payload.PreviewEditable {
		t.Fatal("expected preview_editable=true when preview=1")
	}
	hasTab := func(p lightDashboardPayload, id string) bool {
		for _, tab := range p.Tabs {
			if tab.ID == id {
				return true
			}
		}
		return false
	}
	if !hasTab(payload, "verdict") || !hasTab(payload, "setup") {
		t.Fatalf("expected verdict and setup tabs, got %+v", payload.Tabs)
	}

	// Remove setup block and verify the entire Setup tab disappears cleanly.
	defWithoutSetup := def
	defWithoutSetup.Blocks = def.Blocks[:2]
	reducedResp := composeHTTP(t, server, "/api/v1/tests/light-comp/report/compose?format=light_html&preview=1", composeRequestBody(t, ComposeRequest{Definition: defWithoutSetup}), nil)
	if reducedResp.Code != http.StatusOK {
		t.Fatalf("reduced compose status = %d %s", reducedResp.Code, reducedResp.Body.String())
	}
	reducedPayload := extractLightDashboardJSON(t, reducedResp.Body.Bytes())
	if hasTab(reducedPayload, "setup") {
		t.Fatalf("expected setup tab to be omitted after removing test_setup block: %+v", reducedPayload.Tabs)
	}

	// Archive GET route returns downloadable Light HTML with preview_editable=false.
	getResp := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/light-comp/archive/report?format=light_html&profile=engineer", nil)
	if getResp.Code != http.StatusOK {
		t.Fatalf("GET archive light_html = %d %s", getResp.Code, getResp.Body.String())
	}
	if disp := getResp.Header().Get("Content-Disposition"); !strings.Contains(disp, "apexload-light-dashboard-light-comp-engineer.html") {
		t.Fatalf("unexpected Content-Disposition: %q", disp)
	}
	getPayload := extractLightDashboardJSON(t, getResp.Body.Bytes())
	if getPayload.PreviewEditable {
		t.Fatal("downloadable archive light_html must not enable preview_editable")
	}

	// Static format=html compose remains printable HTML with strict no-script CSP.
	staticResp := composeHTTP(t, server, "/api/v1/tests/light-comp/report/compose?format=html", composeRequestBody(t, ComposeRequest{Definition: def}), nil)
	if staticResp.Code != http.StatusOK {
		t.Fatalf("static compose status = %d", staticResp.Code)
	}
	if gotCSP := staticResp.Header().Get("Content-Security-Policy"); gotCSP != reportComposeContentSecurityPolicy {
		t.Fatalf("format=html CSP changed: got %q want %q", gotCSP, reportComposeContentSecurityPolicy)
	}
}

func TestConfluenceLightHTMLAttachmentAndGovernance(t *testing.T) {
	t.Setenv(devFakeSecretsEnv, "false")
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "dc-light-run", 100, 100)
	server.confluenceTestAllowLoopbackTLS = true

	var mu sync.Mutex
	attachments := map[string][]byte{}
	var pageBody string
	pageTitle := "Run"
	pageAncestors := []struct {
		ID string `json:"id"`
	}{{ID: "100"}}
	var dcURL string
	dcServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer pat-light-85" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, "/confluence/rest/api")
		switch {
		case r.Method == http.MethodGet && rel == "/server-information":
			writeJSON(w, http.StatusOK, map[string]any{"version": "8.5.26"})
		case r.Method == http.MethodGet && rel == "/content/100":
			p := confluenceDCContent{ID: "100", Type: "page", Title: "Root"}
			p.Space.Key = "PERF"
			p.Version.Number = 1
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && rel == "/content":
			writeJSON(w, http.StatusOK, map[string]any{"results": []confluenceDCContent{}})
		case r.Method == http.MethodGet && rel == "/content/300":
			p := confluenceDCContent{ID: "300", Type: "page", Title: pageTitle, Ancestors: pageAncestors}
			p.Space.Key = "PERF"
			p.Version.Number = 1
			p.Links.Base = dcURL
			p.Links.WebUI = "/pages/viewpage.action?pageId=300"
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodPost && rel == "/content":
			var req struct {
				Title     string `json:"title"`
				Ancestors []struct {
					ID string `json:"id"`
				} `json:"ancestors"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Title != "" {
				pageTitle = req.Title
			}
			if len(req.Ancestors) > 0 {
				pageAncestors = req.Ancestors
			}
			p := confluenceDCContent{ID: "300", Type: "page", Title: pageTitle, Ancestors: pageAncestors}
			p.Space.Key = "PERF"
			p.Version.Number = 1
			p.Links.Base = dcURL
			p.Links.WebUI = "/pages/viewpage.action?pageId=300"
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodPut && rel == "/content/300":
			var req struct {
				Title string `json:"title"`
				Body  struct {
					Storage struct {
						Value string `json:"value"`
					} `json:"storage"`
				} `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Title != "" {
				pageTitle = req.Title
			}
			pageBody = req.Body.Storage.Value
			p := confluenceDCContent{ID: "300", Type: "page", Title: pageTitle, Ancestors: pageAncestors}
			p.Space.Key = "PERF"
			p.Version.Number = 2
			p.Links.Base = dcURL
			p.Links.WebUI = "/pages/viewpage.action?pageId=300"
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && rel == "/content/300/child/attachment":
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		case r.Method == http.MethodPost && strings.Contains(rel, "/child/attachment"):
			_ = r.ParseMultipartForm(16 << 20)
			file, header, err := r.FormFile("file")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			data, _ := io.ReadAll(file)
			_ = file.Close()
			attachments[header.Filename] = data
			writeJSON(w, http.StatusOK, map[string]any{"results": []map[string]any{{"id": "att-" + header.Filename, "title": header.Filename}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer dcServer.Close()
	dcURL = dcServer.URL + "/confluence"
	server.runner.projectSecretStore = &devSecretStore{value: "pat-light-85"}

	created := timeslotRequest(t, server, http.MethodPost, "/api/v1/projects/"+storage.DefaultProjectID+"/integrations/confluence-connections", confluenceConnectionRequest{
		Name:            "DC 8.5 Light",
		Enabled:         true,
		DeploymentType:  storage.ConfluenceDeploymentDataCenter,
		SiteURL:         dcURL,
		AuthMode:        storage.ConfluenceAuthBearerPAT,
		SpaceKey:        "PERF",
		ParentPageID:    "100",
		TokenSecretName: confluenceTestStrPtr("dc-pat"),
		CAPEM:           confluenceTestStrPtr(tlsServerCertPEM(t, dcServer)),
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create DC connection: %d %s", created.Code, created.Body.String())
	}
	var conn confluenceConnectionResponse
	_ = json.Unmarshal(created.Body.Bytes(), &conn)

	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apexload.azure.contoso.com")
	pub := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/dc-light-run/report/publish/confluence", map[string]any{
		"connection_id":      conn.ID,
		"include_charts":     true,
		"include_light_html": true,
		"definition": ReportDefinition{
			SchemaVersion: reportDefinitionSchemaVersion,
			Name:          "Engineer Light",
			BaseProfile:   "engineer",
			Blocks:        []ReportBlockRef{{ID: "b1", Block: "section.verdict"}},
		},
	})
	if pub.Code != http.StatusOK {
		t.Fatalf("publish with light html: %d %s", pub.Code, pub.Body.String())
	}

	mu.Lock()
	lightBytes := attachments["apexload-dashboard-dc-light-run.html"]
	storedBody := pageBody
	mu.Unlock()
	if len(lightBytes) == 0 || !strings.Contains(string(lightBytes), "apexload-light-data") {
		t.Fatalf("expected apexload-dashboard-dc-light-run.html attachment, got len=%d", len(lightBytes))
	}
	if !strings.Contains(storedBody, `<ac:link><ri:attachment ri:filename="apexload-dashboard-dc-light-run.html"/>`) {
		t.Fatalf("expected attachment link in page storage body, got: %s", storedBody)
	}

	// Governance toggle blocks .html attachment publishing when disabled.
	sys := server.runner.GetSystemSettings()
	sys.Confluence = server.effectiveConfluenceSettings()
	sys.Confluence.AllowHTMLAttachments = false
	if _, err := server.runner.UpdateSystemSettings(sys); err != nil {
		t.Fatalf("update system settings: %v", err)
	}
	blocked := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/dc-light-run/report/publish/confluence", map[string]any{
		"connection_id":      conn.ID,
		"include_light_html": true,
		"definition":         ReportDefinition{SchemaVersion: reportDefinitionSchemaVersion, Name: "Engineer", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "section.verdict"}}},
	})
	if blocked.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when AllowHTMLAttachments=false, got %d %s", blocked.Code, blocked.Body.String())
	}
	blockedRun := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/dc-light-run/publish/confluence", map[string]any{
		"connection_id":      conn.ID,
		"include_light_html": true,
	})
	if blockedRun.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on run publish when AllowHTMLAttachments=false, got %d %s", blockedRun.Code, blockedRun.Body.String())
	}

	// Scoped interval publish forwards from/to parameters cleanly when re-enabled.
	sys.Confluence.AllowHTMLAttachments = true
	if _, err := server.runner.UpdateSystemSettings(sys); err != nil {
		t.Fatalf("re-enable AllowHTMLAttachments: %v", err)
	}
	scopedPub := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/dc-light-run/report/publish/confluence?from=2026-09-20T12:00:00Z&to=2026-09-20T12:01:00Z", map[string]any{
		"connection_id":      conn.ID,
		"include_charts":     false,
		"include_light_html": true,
		"definition": ReportDefinition{
			SchemaVersion: reportDefinitionSchemaVersion,
			Name:          "Scoped Light",
			BaseProfile:   "engineer",
			Blocks:        []ReportBlockRef{{ID: "b1", Block: "section.verdict"}},
		},
	})
	if scopedPub.Code != http.StatusOK {
		t.Fatalf("expected 200 on scoped confluence publish, got %d %s", scopedPub.Code, scopedPub.Body.String())
	}

	// Preflight attachment size check runs before ClaimConfluencePublication and returns 413 without clobbering "complete".
	sys.Confluence.MaxAttachmentMB = 1
	if _, err := server.runner.UpdateSystemSettings(sys); err != nil {
		t.Fatalf("set MaxAttachmentMB=1: %v", err)
	}
	makeNoisyPNGB64 := func(seed uint32) string {
		img := image.NewRGBA(image.Rect(0, 0, 360, 360))
		state := seed
		for y := 0; y < 360; y++ {
			for x := 0; x < 360; x++ {
				state = state*1664525 + 1013904223
				img.SetRGBA(x, y, color.RGBA{
					R: uint8(state >> 24),
					G: uint8((state >> 16) & 0xff),
					B: uint8((state >> 8) & 0xff),
					A: 255,
				})
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatalf("encode png: %v", err)
		}
		return base64.StdEncoding.EncodeToString(buf.Bytes())
	}
	tooLargeResp := timeslotRequest(t, server, http.MethodPost, "/api/v1/tests/dc-light-run/report/publish/confluence", map[string]any{
		"connection_id":      conn.ID,
		"include_charts":     false,
		"include_light_html": true,
		"definition": ReportDefinition{
			SchemaVersion: reportDefinitionSchemaVersion,
			Name:          "Oversized Light",
			BaseProfile:   "engineer",
			Blocks: []ReportBlockRef{
				{ID: "b1", Block: "card.phases_timeline"},
				{ID: "b2", Block: "card.timeline"},
			},
		},
		"snapshots": []BlockSnapshot{
			{Ref: "b1", Figures: []SnapshotFigure{{ID: "fig1", Alt: "Chart 1", PNGB64: makeNoisyPNGB64(1), Width: 360, Height: 360}}},
			{Ref: "b2", Figures: []SnapshotFigure{{ID: "fig2", Alt: "Chart 2", PNGB64: makeNoisyPNGB64(999), Width: 360, Height: 360}}},
		},
	})
	if tooLargeResp.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 when light HTML exceeds max_attachment_mb=1, got %d %s", tooLargeResp.Code, tooLargeResp.Body.String())
	}
	statusAfter413 := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/dc-light-run/publish/confluence", nil)
	if statusAfter413.Code != http.StatusOK || !strings.Contains(statusAfter413.Body.String(), `"status":"complete"`) {
		t.Fatalf("expected existing complete publication to remain intact after 413 preflight rejection, got %d %s", statusAfter413.Code, statusAfter413.Body.String())
	}
}

func TestLightDashboardAdversarialSanitizationFallbacksAndPreflight(t *testing.T) {
	// 1. Non-finite floats (NaN, +Inf, -Inf) must be sanitized before JSON encoding,
	// and SelectedPopulation / VerdictOverride / card.system_under_test / SectionComments must propagate accurately.
	prof, ok := lookupRunArchiveReportProfile("engineer")
	if !ok {
		t.Fatal("missing engineer profile")
	}
	nanVal := math.NaN()
	infVal := math.Inf(1)
	report := &RunArchiveReport{
		Manifest:           &RunArchiveManifest{TestID: "light-edge-1", TestName: "Edge Run", Status: "COMPLETE"},
		SelectedPopulation: reportKPIPopulationAction,
		Overview: RunArchiveOverview{
			Transactions:  100,
			Errors:        2,
			ErrorPct:      nanVal,
			AvgResponseMs: infVal,
			P95Ms:         120.5,
			PeakTPS:       math.Inf(-1),
		},
		MetricPopulations: map[string]ArchiveMetricPopulation{
			reportKPIPopulationAction: {RunArchiveActionStats: RunArchiveActionStats{Transactions: 100, Errors: 2, AvgResponseMs: 50, P95Ms: 120.5}},
		},
		KPIs: map[string]ReportKPISet{
			reportKPIPopulationTransaction: {Population: reportKPIPopulationTransaction, Label: "Transactions", Count: 50, Errors: 0},
			reportKPIPopulationAction:      {Population: reportKPIPopulationAction, Label: "Requests", Count: 100, Errors: 2, KPIs: []ReportKPI{{ID: "p95", Label: "P95", Unit: "ms", Value: &nanVal}}},
		},
		ByTransaction: map[string]RunArchiveActionStats{
			"tx_a": {Transactions: 10, Errors: 1, P95Ms: nanVal, AvgResponseMs: 12},
			"tx_b": {Transactions: 20, Errors: 1, P95Ms: 42, AvgResponseMs: 15},
		},
		DashboardPanels: &RunArchiveDashboardPanels{
			Dashboards: []RunArchiveDashboard{{
				Title:  "Azure AKS",
				Panels: []RunArchiveDashboardPanel{{Title: "Pod CPU", Kind: "timeseries", Unit: "%"}},
			}},
		},
	}
	ann := &ReportAnnotations{
		Title:              "Custom Run Title",
		PreparedBy:         "Perf Team",
		VerdictOverride:    "Conditional Pass",
		VerdictExplanation: "Cache warmup spike investigated",
		SectionComments:    map[string]string{"overview": "Mapped via commentary section key"},
	}
	def := ReportDefinition{
		SchemaVersion: reportDefinitionSchemaVersion,
		Name:          "Adversarial Def",
		BaseProfile:   "engineer",
		Blocks: []ReportBlockRef{
			{ID: "b1", Block: "section.kpi_scorecard"},
			{ID: "b2", Block: "card.system_under_test"},
			{ID: "b3", Block: "card.connection"},
		},
	}
	rendered, csp, err := renderLightDashboardHTML(report, prof, ann, nil, lightDashboardRenderOptions{
		Definition:      &def,
		PreviewEditable: true,
	})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML with NaN/Inf failed: %v", err)
	}
	if !strings.Contains(csp, LightDashboardScriptCSPSource()) {
		t.Fatalf("CSP header missing expected SHA-256 hash: %q", csp)
	}
	docStr := string(rendered)
	if !strings.Contains(docStr, "apexload:print") || !strings.Contains(docStr, "fmtKPIValue") {
		t.Fatal("rendered Light HTML missing apexload:print listener or fmtKPIValue helper")
	}
	payload := extractLightDashboardJSON(t, rendered)
	if payload.KPIDefault != reportKPIPopulationAction {
		t.Fatalf("expected KPIDefault=%q, got %q", reportKPIPopulationAction, payload.KPIDefault)
	}
	if payload.Verdict == nil || payload.Verdict.Status != reportVerdictConditional || !payload.Verdict.Conditional || payload.Verdict.Explanation != "Cache warmup spike investigated" {
		t.Fatalf("expected analyst VerdictOverride applied, got %+v", payload.Verdict)
	}
	if payload.Annotations == nil || payload.Annotations.Title != "Custom Run Title" || payload.Annotations.VerdictOverride != "Conditional Pass" {
		t.Fatalf("unexpected annotations summary: %+v", payload.Annotations)
	}
	if len(payload.Blocks) < 2 || payload.Blocks[0].Comment != "Mapped via commentary section key" {
		t.Fatalf("expected mapped section comment on kpi_scorecard, got %+v", payload.Blocks)
	}
	if payload.Blocks[1].TargetKey != "system_under_test" || payload.Blocks[1].Caveat != "" {
		t.Fatalf("expected card.system_under_test with dashboards to avoid false caveat, got %+v", payload.Blocks[1])
	}

	// Empty explicit Blocks slice should produce 0 blocks instead of falling back to profile.SectionOrder.
	emptyDef := ReportDefinition{SchemaVersion: reportDefinitionSchemaVersion, Name: "Empty", BaseProfile: "engineer", Blocks: []ReportBlockRef{}}
	emptyHTML, _, err := renderLightDashboardHTML(report, prof, nil, nil, lightDashboardRenderOptions{Definition: &emptyDef})
	if err != nil {
		t.Fatal(err)
	}
	if emptyPayload := extractLightDashboardJSON(t, emptyHTML); len(emptyPayload.Blocks) != 0 || len(emptyPayload.Tabs) != 0 {
		t.Fatalf("expected empty Blocks slice to yield 0 blocks/tabs, got blocks=%d tabs=%d", len(emptyPayload.Blocks), len(emptyPayload.Tabs))
	}

	// 2. Attachment size pre-check rejects oversized attachment BEFORE creating an orphan Confluence page.
	var posts int
	noOrphanSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/content") {
			writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer noOrphanSrv.Close()
	c := &storage.ConfluenceConnection{DeploymentType: storage.ConfluenceDeploymentDataCenter, SiteURL: noOrphanSrv.URL, SpaceKey: "PERF", ParentPageID: "100"}
	oversized := []confluenceAttachment{{Filename: "huge.html", ContentType: "text/html", Data: make([]byte, (2<<20)+1)}}
	if _, _, err := publishConfluencePageContentWithPolicy(t.Context(), noOrphanSrv.Client(), c, "pat", "", "Page", "<p>Body</p>", oversized, 1, true); err == nil {
		t.Fatal("expected oversized attachment preflight failure")
	}
	if posts != 0 {
		t.Fatalf("expected 0 POST /content calls when attachment preflight fails, got %d", posts)
	}
	if !math.IsNaN(report.Overview.ErrorPct) || !math.IsNaN(report.ByTransaction["tx_a"].P95Ms) || !math.IsNaN(*report.KPIs[reportKPIPopulationAction].KPIs[0].Value) {
		t.Fatal("renderLightDashboardHTML must not mutate caller report NaN fields in-place")
	}
}

func TestLightDashboardRound2IntervalScopeScriptPopulationAndTabRouting(t *testing.T) {
	prof, ok := lookupRunArchiveReportProfile("engineer")
	if !ok {
		t.Fatal("missing engineer profile")
	}
	collapsible := &RunArchiveReport{
		Manifest: &RunArchiveManifest{
			TestID:   "round2-light",
			TestName: "Scoped & Collapsible",
			Status:   "COMPLETE",
		},
		IntervalScope: &RunArchiveIntervalScope{
			From: "2026-09-20T12:00:00Z",
			To:   "2026-09-20T12:01:00Z",
		},
		MetricPopulations: map[string]ArchiveMetricPopulation{
			reportKPIPopulationTransaction: {
				RunArchiveActionStats: RunArchiveActionStats{Transactions: 40},
				ScriptOnly:            &ArchiveScriptOnlyPopulation{RunArchiveActionStats: RunArchiveActionStats{Transactions: 10}},
			},
			reportKPIPopulationAction: {
				RunArchiveActionStats: RunArchiveActionStats{Transactions: 40},
			},
		},
		ByTransaction: map[string]RunArchiveActionStats{
			"Checkout": {Transactions: 10, Origin: "", PercentileQuality: percentileQualityApproximate, P95Ms: 88.2},
			"GET /css": {Transactions: 30, Origin: archiveTransactionOriginAutoRequest, PercentileQuality: archivePercentileQualityUnavailable, P95Ms: 0},
		},
	}
	rendered, _, err := renderLightDashboardHTML(collapsible, prof, nil, nil, lightDashboardRenderOptions{
		Definition: &ReportDefinition{
			SchemaVersion: reportDefinitionSchemaVersion,
			Name:          "Custom",
			BaseProfile:   "engineer",
			Blocks: []ReportBlockRef{
				{ID: "b-err", Block: "card.errors_timeline"},
				{ID: "b-sla", Block: "card.sla_margin"},
			},
		},
		Snapshots: []validatedSnapshot{
			{BlockIndex: 0, Ref: "b-err", Notes: []string{"Captured errors"}},
			{BlockIndex: 1, Ref: "b-sla", Notes: []string{"Captured sla margin"}},
		},
	})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML: %v", err)
	}
	payload := extractLightDashboardJSON(t, rendered)
	if payload.Verdict != nil {
		t.Fatalf("interval-scoped Light dashboard must not fabricate Verdict, got %+v", payload.Verdict)
	}
	if payload.FullReportURL != "" {
		t.Fatalf("expected empty FullReportURL without dead #/report fallback, got %q", payload.FullReportURL)
	}
	scriptSet, ok := payload.Transactions[reportKPIPopulationScript]
	if !ok || len(scriptSet.Rows) != 1 || scriptSet.Rows[0].Name != "Checkout" || !scriptSet.Rows[0].Approximate || scriptSet.Rows[0].P95Unavailable {
		t.Fatalf("unexpected script population rows: %+v (ok=%v)", scriptSet, ok)
	}
	txSet := payload.Transactions[reportKPIPopulationTransaction]
	var foundAuto bool
	for _, r := range txSet.Rows {
		if r.Name == "GET /css" {
			foundAuto = true
			if !r.P95Unavailable || r.Approximate {
				t.Fatalf("unavailable percentile row misclassified: %+v", r)
			}
		}
	}
	if !foundAuto {
		t.Fatalf("missing auto_request row in full transaction population: %+v", txSet.Rows)
	}
	if len(payload.Blocks) != 2 || payload.Blocks[0].TabID != "errors" || payload.Blocks[1].TabID != "verdict" {
		t.Fatalf("expected snapshotted errors_timeline->errors and sla_margin->verdict, got %+v", payload.Blocks)
	}
}

func TestLightDashboardRound3RootCauseVsFindingsOverrideAndUnknownPopulation(t *testing.T) {
	prof, ok := lookupRunArchiveReportProfile("engineer")
	if !ok {
		t.Fatal("missing engineer profile")
	}
	report := &RunArchiveReport{
		Manifest: &RunArchiveManifest{
			TestID:   "round3-light",
			TestName: "Findings & Populations",
			Status:   "COMPLETE",
		},
		RootCauseView: &ReportRootCause{
			Source:  "v2",
			Outcome: "bottleneck",
			Summary: "Backend DB pool saturation",
			Hypotheses: []ReportRootCauseHypothesis{
				{Rank: 1, Title: "DB connection pool exhausted", Detail: "Wait time 420 ms"},
			},
		},
		GeneratedFindings: []ReportFinding{
			{ID: "auto-1", Title: "Auto Finding", Severity: "minor", Observed: "Should be replaced when curated"},
		},
		ByUnknown: map[string]RunArchiveActionStats{
			"legacy_op": {Transactions: 25, Errors: 1, ErrorPct: 4, AvgResponseMs: 120, P95Ms: 250},
		},
	}
	annotations := &ReportAnnotations{
		Findings: []ReportFinding{
			{ID: "curated-1", Title: "Curated Finding", Severity: "major", Observed: "Operator-curated observation"},
		},
	}
	rendered, _, err := renderLightDashboardHTML(report, prof, annotations, nil, lightDashboardRenderOptions{})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML default engineer: %v", err)
	}
	payload := extractLightDashboardJSON(t, rendered)
	var rcaCount, findingsCount int
	for _, b := range payload.Blocks {
		switch b.BlockType {
		case "section.rca":
			rcaCount++
			if b.TargetKey != "rca" {
				t.Fatalf("section.rca mapped to %q, want rca", b.TargetKey)
			}
		case "section.root_cause":
			findingsCount++
			if b.TargetKey != "findings" || b.Title != "Findings" {
				t.Fatalf("section.root_cause mapped wrong: %+v", b)
			}
		}
	}
	if rcaCount != 1 || findingsCount != 1 {
		t.Fatalf("expected 1 section.rca and 1 section.root_cause->findings, got rca=%d findings=%d", rcaCount, findingsCount)
	}
	if len(payload.Findings) != 1 || payload.Findings[0].Title != "Curated Finding" {
		t.Fatalf("expected curated annotations.Findings to replace GeneratedFindings, got %+v", payload.Findings)
	}
	if unk, ok := payload.Transactions["unknown"]; !ok || len(unk.Rows) != 1 || unk.Rows[0].Name != "legacy_op" {
		t.Fatalf("expected ByUnknown projected to unknown population, got %+v (ok=%v)", unk, ok)
	}

	customHTML, _, err := renderLightDashboardHTML(report, prof, annotations, nil, lightDashboardRenderOptions{
		Definition: &ReportDefinition{
			SchemaVersion: reportDefinitionSchemaVersion,
			Name:          "Custom",
			BaseProfile:   "engineer",
			Blocks: []ReportBlockRef{
				{ID: "c-rca", Block: "card.root_cause"},
				{ID: "s-findings", Block: "section.root_cause"},
			},
		},
	})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML custom definition: %v", err)
	}
	customPayload := extractLightDashboardJSON(t, customHTML)
	if len(customPayload.Blocks) != 2 || customPayload.Blocks[0].TargetKey != "rca" || customPayload.Blocks[1].TargetKey != "findings" || customPayload.Blocks[1].Title != "Findings" {
		t.Fatalf("expected card.root_cause->rca and section.root_cause->findings, got %+v", customPayload.Blocks)
	}
	if !strings.Contains(string(rendered), "payload.kpis[kKey].count > 0") {
		t.Fatal("expected KPI runtime to filter zero-count populations")
	}
}

func TestLightDashboardRound4AuditEngineerSectionsStagesAndUnknownPopulation(t *testing.T) {
	auditProf, ok := lookupRunArchiveReportProfile("audit")
	if !ok {
		t.Fatal("missing audit profile")
	}
	engProf, ok := lookupRunArchiveReportProfile("engineer")
	if !ok {
		t.Fatal("missing engineer profile")
	}
	execProf, ok := lookupRunArchiveReportProfile("executive")
	if !ok {
		t.Fatal("missing executive profile")
	}

	report := &RunArchiveReport{
		Manifest: &RunArchiveManifest{
			TestID:   "r4-audit",
			TestName: "Audit Package",
			Status:   "COMPLETE",
			Provenance: RunArchiveProvenance{
				ProjectID:        storage.DefaultProjectID,
				ScenarioID:       "sc-1",
				CreatedBySubject: "alice",
				Duration:         "5m",
				TotalVUsers:      50,
			},
		},
		SelectedPopulation: reportKPIPopulationUnknown,
		KPIDefault:         reportKPIPopulationAction,
		MetricPopulations: map[string]ArchiveMetricPopulation{
			reportKPIPopulationAction:  {RunArchiveActionStats: RunArchiveActionStats{Transactions: 40, Errors: 0}},
			reportKPIPopulationUnknown: {RunArchiveActionStats: RunArchiveActionStats{Transactions: 12, Errors: 1}},
		},
		ByRequest: map[string]RunArchiveActionStats{
			"GET /health": {Transactions: 40},
		},
		ByUnknown: map[string]RunArchiveActionStats{
			"legacy_tx": {Transactions: 12, Errors: 1, P95Ms: 75},
		},
		SummaryTimeline: []RunArchiveSummaryPoint{
			{Timestamp: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC), ActiveVUsers: 50, TPS: 10, P95Ms: 75, PercentileQuality: archivePercentileQualityMergedSketch},
		},
		TelemetryAcceptance: &TelemetryAcceptanceVerdict{Outcome: "pass", Mode: "advisory"},
		Completeness:        RunArchiveCompletenessScore{ScorePct: 100, Status: "complete"},
		Integrity:           &RunArchiveIntegrityReport{Status: "verified", Verified: true, Summary: "All SHA-256 hashes match"},
		ArtifactInventory:   []RunArchiveArtifact{{Name: "transactions.jsonl", RecordType: "transactions", Format: "jsonl", Count: 52, SizeBytes: 2048, SHA256: "abc123"}},
	}
	ann := &ReportAnnotations{
		PreparedBy:         "Auditor One",
		ExecutiveNarrative: "Audit signoff narrative",
		VerdictOverride:    "Pass",
		VerdictExplanation: "Criteria satisfied",
		SectionComments: map[string]string{
			"audit_scope":     "Only prod staging scope",
			"exceptions":      "One minor warm-up blip",
			"approvals":       "Approved by CAB",
			"recommendations": "Increase connection pool",
		},
	}

	// 1. Built-in Audit profile renders archive-backed audit sections with zero false NotCaptured entries.
	auditHTML, _, err := renderLightDashboardHTML(report, auditProf, ann, nil, lightDashboardRenderOptions{})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML audit: %v", err)
	}
	auditPayload := extractLightDashboardJSON(t, auditHTML)
	if len(auditPayload.NotCaptured) != 0 {
		t.Fatalf("expected 0 false NotCaptured items on audit report, got %+v", auditPayload.NotCaptured)
	}
	var sawIntegrity, sawAuthorship bool
	var scopeCommentCount int
	for _, b := range auditPayload.Blocks {
		if b.Comment == "Only prod staging scope" {
			scopeCommentCount++
		}
		if b.BlockType == "section.artifact_integrity" {
			sawIntegrity = true
			if !strings.Contains(strings.Join(b.SectionLines, "\n"), "abc123") {
				t.Fatalf("expected artifact_integrity SHA-256 line, got %+v", b.SectionLines)
			}
		}
		if b.BlockType == "section.report_authorship" {
			sawAuthorship = true
			joined := strings.Join(b.SectionLines, "\n")
			if !strings.Contains(joined, "One minor warm-up blip") || !strings.Contains(joined, "Approved by CAB") {
				t.Fatalf("expected Audit commentary sections inside report_authorship SectionLines, got %+v", b.SectionLines)
			}
		}
	}
	if !sawIntegrity || !sawAuthorship {
		t.Fatalf("missing audit sections (integrity=%v authorship=%v)", sawIntegrity, sawAuthorship)
	}
	if scopeCommentCount != 1 {
		t.Fatalf("expected audit_scope comment attached only once (audit_identity), got %d blocks", scopeCommentCount)
	}

	// 2. Explicit population=unknown is preserved when unknown records exist.
	if auditPayload.KPIDefault != reportKPIPopulationUnknown || auditPayload.Population != reportKPIPopulationUnknown {
		t.Fatalf("expected explicit unknown population preserved, got kpi_default=%q pop=%q", auditPayload.KPIDefault, auditPayload.Population)
	}

	// 3. Built-in engineer separates graphs vs summary_timeline; executive keeps telemetry_acceptance distinct from recommendations/signoff.
	engHTML, _, err := renderLightDashboardHTML(report, engProf, ann, nil, lightDashboardRenderOptions{})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML engineer: %v", err)
	}
	engPayload := extractLightDashboardJSON(t, engHTML)
	var engTargets []string
	for _, b := range engPayload.Blocks {
		engTargets = append(engTargets, b.TargetKey)
	}
	if !slices.Contains(engTargets, "graphs") || !slices.Contains(engTargets, "summary_timeline") {
		t.Fatalf("expected distinct graphs and summary_timeline targets in engineer profile, got %v", engTargets)
	}
	execHTML, _, err := renderLightDashboardHTML(report, execProf, ann, nil, lightDashboardRenderOptions{})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML executive: %v", err)
	}
	execPayload := extractLightDashboardJSON(t, execHTML)
	var recLines, signoffLines []string
	for _, b := range execPayload.Blocks {
		if b.TargetKey == "recommendations" {
			recLines = b.SectionLines
		}
		if b.TargetKey == "signoff" {
			signoffLines = b.SectionLines
		}
	}
	if len(signoffLines) == 0 || slices.Equal(recLines, signoffLines) {
		t.Fatalf("expected distinct recommendations and signoff content: rec=%v signoff=%v", recLines, signoffLines)
	}

	// 4. Un-snapshotted card.group_breakdown with mode="stages" omits the card and reports Group breakdown as NotCaptured.
	stagesDef := ReportDefinition{
		SchemaVersion: reportDefinitionSchemaVersion,
		Name:          "Stages Only",
		BaseProfile:   "engineer",
		Blocks: []ReportBlockRef{
			{ID: "g1", Block: "card.group_breakdown", View: &ReportBlockView{Mode: "stages"}},
		},
	}
	stagesHTML, _, err := renderLightDashboardHTML(report, engProf, nil, nil, lightDashboardRenderOptions{Definition: &stagesDef})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML stages: %v", err)
	}
	stagesPayload := extractLightDashboardJSON(t, stagesHTML)
	if len(stagesPayload.Blocks) != 0 || !slices.Contains(stagesPayload.NotCaptured, "Group breakdown") {
		t.Fatalf("expected unsnapshotted card.group_breakdown mode=stages to be not captured, got blocks=%+v not_captured=%v", stagesPayload.Blocks, stagesPayload.NotCaptured)
	}
}

func TestLightDashboardRound5WidgetsSLAsP95NotCapturedAndCacheHeaders(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "r5-light", 100, 100)

	// 1. GET /api/v1/tests/{id}/report?format=light_html returns Cache-Control: no-store.
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/tests/r5-light/report?format=light_html", nil)
	getRec := httptest.NewRecorder()
	server.mux.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET report?format=light_html: %d %s", getRec.Code, getRec.Body.String())
	}
	if cc := getRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on GET ?format=light_html, got %q", cc)
	}

	engProf, ok := lookupRunArchiveReportProfile("engineer")
	if !ok {
		t.Fatal("missing engineer profile")
	}
	t0 := time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC)
	p95Limit := 200.0
	report := &RunArchiveReport{
		Manifest: &RunArchiveManifest{
			TestID:   "r5-light-unit",
			TestName: "Round-5 Accuracy",
			Status:   "COMPLETE",
			Provenance: RunArchiveProvenance{
				GoalConfig: &GoalConfig{P95LatencyMs: &p95Limit},
			},
			TransactionResponseTimeSLAResults: []TransactionResponseTimeSLAResult{
				{Transaction: "NeverRanTx", Status: "not_observed", EligibleSuccessCount: 0},
			},
		},
		Overview: RunArchiveOverview{
			Transactions:    100,
			Errors:          2,
			ErrorPct:        2.0,
			ResourceSamples: 5,
		},
		SelectedPopulation: reportKPIPopulationTransaction,
		KPIDefault:         reportKPIPopulationTransaction,
		MetricPopulations: map[string]ArchiveMetricPopulation{
			reportKPIPopulationTransaction: {RunArchiveActionStats: RunArchiveActionStats{Transactions: 100, Errors: 2, P95Ms: 250}},
			reportKPIPopulationAction:      {RunArchiveActionStats: RunArchiveActionStats{Transactions: 200, Errors: 0, P95Ms: 50}},
			reportKPIPopulationUnknown:     {RunArchiveActionStats: RunArchiveActionStats{Transactions: 10, Errors: 0}},
		},
		ByTransaction: map[string]RunArchiveActionStats{
			"Checkout": {Transactions: 100, Errors: 2, P95Ms: 250, PercentileQuality: archivePercentileQualityMergedSketch},
		},
		ByRequest: func() map[string]RunArchiveActionStats {
			m := map[string]RunArchiveActionStats{
				// Shares name with Transaction SLA row but is a request-level metric.
				"Checkout": {Transactions: 100, Errors: 0, P95Ms: 40, PercentileQuality: archivePercentileQualityMergedSketch},
			}
			for i := 0; i < 30; i++ {
				m[fmt.Sprintf("req-%02d", i)] = RunArchiveActionStats{
					Transactions:      1,
					P95Ms:             0,
					PercentileQuality: archivePercentileQualityUnavailable,
				}
			}
			return m
		}(),
		ByUnknown: map[string]RunArchiveActionStats{
			"Checkout": {Transactions: 10, Errors: 0, P95Ms: 12, PercentileQuality: archivePercentileQualityUnavailable},
		},
		GroupBreakdown: map[string]map[string]RunArchiveGroupBreakdown{
			"transaction": {
				"": {Totals: ArchiveMetricPopulation{RunArchiveActionStats: RunArchiveActionStats{Transactions: 100, PercentileQuality: archivePercentileQualityUnavailable}}},
			},
		},
		SLARows: map[string]SLAComplianceRow{
			"Checkout":   {Name: "Checkout", Volume: 100, P95Ms: 250, HasSLA: true, SLAMs: 200, Result: "Fail", ResultKind: "fail", PercentileQuality: archivePercentileQualityMergedSketch},
			"NeverRanTx": {Name: "NeverRanTx", Volume: 0, P95Ms: 0, HasSLA: true, SLAMs: 100, Result: "Not observed", ResultKind: "not_observed", PercentileQuality: archivePercentileQualityUnavailable},
		},
		SummaryTimeline: []RunArchiveSummaryPoint{
			{Timestamp: t0, ActiveVUsers: 20, TPS: 10, P95Ms: 100, PercentileQuality: archivePercentileQualityMergedSketch, TotalTx: 50, TotalErrors: 0},
			{Timestamp: t0.Add(10 * time.Second), ActiveVUsers: 40, TPS: 12, P95Ms: 150, PercentileQuality: archivePercentileQualityMergedSketch, TotalTx: 60, TotalErrors: 1},
		},
		TimeAnatomy: &RunArchiveTimeAnatomy{
			Transactions: []RunArchiveTransactionAnatomy{{Name: "Checkout", Instances: 100}},
		},
		NetworkPhases: RunArchiveNetworkPhaseSummary{
			Overall: RunArchiveNetworkPhases{Count: 100, AvgTTFBMs: 45},
		},
		ResourcePeaks: RunArchiveResourcePeaks{
			CPUProcessPct: 72.5,
			MemProcessMB:  512.0,
		},
		BaselineComparison: &BaselineComparisonSnapshot{
			ID:           "cmp-r5",
			Baselines:    []BaselineRunIdentity{{ID: "run-0"}},
			Verdict:      &BaselineRegressionVerdict{Status: "regressed"},
			Transactions: []BaselineComparisonRow{{ID: "txn:Checkout", Name: "Checkout", Group: "API"}},
		},
	}

	def := ReportDefinition{
		SchemaVersion: reportDefinitionSchemaVersion,
		Name:          "R5 Full",
		BaseProfile:   "engineer",
		Blocks: []ReportBlockRef{
			{ID: "b1", Block: "section.baseline_comparison"},
			{ID: "b2", Block: "card.resource_peaks"},
			{ID: "b3", Block: "card.anatomy_stack"},
			{ID: "b4", Block: "card.connection"},
			{ID: "b5", Block: "card.errors_state"},
			{ID: "b6", Block: "section.summary_timeline"},
			{ID: "b7", Block: "section.errors"},
			{ID: "b8", Block: "card.timeline", View: &ReportBlockView{Window: &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 10_000, ToMs: 10_000}}},
		},
	}
	rendered, _, err := renderLightDashboardHTML(report, engProf, nil, nil, lightDashboardRenderOptions{Definition: &def})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML round5: %v", err)
	}
	htmlStr := string(rendered)
	payload := extractLightDashboardJSON(t, rendered)

	// [H1] Asset handlers must exist for baseline_comparison, resources/resource_peaks, anatomy_stack, connection, errors_state.
	for _, needle := range []string{
		"k === 'baseline_comparison' && payload.baseline",
		"(k === 'resources' || k === 'resource_peaks') && payload.resource_peaks",
		"k === 'errors' || k === 'error_patterns' || k === 'errors_state'",
		"(k === 'time_anatomy' || k === 'anatomy_stack')",
		"(k === 'network_phases' || k === 'connection')",
	} {
		if !strings.Contains(htmlStr, needle) {
			t.Fatalf("missing JS widget branch %q in rendered Light HTML", needle)
		}
	}
	if payload.Baseline == nil || payload.ResourcePeaks == nil || len(payload.TimeAnatomy) == 0 || payload.NetworkPhases == nil {
		t.Fatalf("expected baseline/resource/anatomy/network payloads populated")
	}

	// [M1] lightTimelinePoint no longer emits fabricated avg_ms (time_anatomy uses avg_ms separately).
	if len(payload.Timeline) != 2 || payload.Timeline[0].TotalTx != 50 {
		t.Fatalf("unexpected timeline payload: %+v", payload.Timeline)
	}
	if _, timelineSegment, found := strings.Cut(htmlStr, `"timeline":`); !found || strings.Contains(strings.SplitN(timelineSegment, "]", 2)[0], `"avg_ms":`) {
		t.Fatalf("unexpected fabricated avg_ms field in timeline JSON")
	}

	// [M2] ByRequest & ByUnknown must not inherit Transaction SLA badges.
	if payload.Transactions["transaction"].Rows[0].SLAResult != "Fail" {
		t.Fatalf("expected transaction row to carry SLA badge, got %+v", payload.Transactions["transaction"].Rows[0])
	}
	for _, pop := range []string{"action", "unknown"} {
		for _, r := range payload.Transactions[pop].Rows {
			if r.Name == "Checkout" && r.SLAResult != "" {
				t.Fatalf("expected %s population NOT to inherit Transaction SLA badge, got %+v", pop, r)
			}
		}
	}

	// [M3] Omitted rollup row, not_observed SLA row, and unavailable group row carry P95Unavailable=true + "No group".
	actRows := payload.Transactions["action"].Rows
	rollup := actRows[len(actRows)-1]
	if !rollup.IsRollup || !rollup.P95Unavailable || rollup.Approximate {
		t.Fatalf("expected rollup with all-unavailable P95 to have P95Unavailable=true, Approximate=false; got %+v", rollup)
	}
	var foundNeverRan bool
	for _, r := range payload.SLARows {
		if r.Name == "NeverRanTx" {
			foundNeverRan = true
			if !r.P95Unavailable {
				t.Fatalf("expected not_observed SLA row to set P95Unavailable=true, got %+v", r)
			}
		}
	}
	if !foundNeverRan {
		t.Fatal("missing NeverRanTx SLA row")
	}
	if grp := payload.Groups["transaction"]; len(grp) != 1 || grp[0].Name != "No group" || !grp[0].P95Unavailable {
		t.Fatalf("expected normalized 'No group' with P95Unavailable=true, got %+v", grp)
	}

	// [M4] No false NotCaptured entries when errors=0 & baseline=nil on Definition!=nil.
	cleanReport := *report
	cleanReport.Overview.Errors = 0
	cleanReport.BaselineComparison = nil
	cleanReport.ByTransaction = map[string]RunArchiveActionStats{"Checkout": {Transactions: 100}}
	cleanDef := ReportDefinition{
		SchemaVersion: reportDefinitionSchemaVersion,
		Name:          "Clean Run",
		BaseProfile:   "engineer",
		Blocks: []ReportBlockRef{
			{ID: "e1", Block: "section.errors"},
			{ID: "bc1", Block: "section.baseline_comparison"},
		},
	}
	cleanHTML, _, err := renderLightDashboardHTML(&cleanReport, engProf, nil, nil, lightDashboardRenderOptions{Definition: &cleanDef})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML clean definition: %v", err)
	}
	cleanPayload := extractLightDashboardJSON(t, cleanHTML)
	if len(cleanPayload.NotCaptured) != 0 {
		t.Fatalf("expected 0 false NotCaptured entries for 0-error / no-baseline definition, got %+v", cleanPayload.NotCaptured)
	}

	// [L2] Absolute view.window populates WindowFromMs / WindowToMs on timeline card.
	var tlBlock lightBlockSpec
	for _, b := range payload.Blocks {
		if b.ID == "b8" {
			tlBlock = b
		}
	}
	if tlBlock.WindowFromMs != t0.Add(10*time.Second).UnixMilli() || tlBlock.WindowToMs != t0.Add(10*time.Second).UnixMilli() {
		t.Fatalf("expected resolved WindowFromMs/WindowToMs on timeline block, got %+v", tlBlock)
	}
}

func TestLightDashboardRound6NotCapturedKPIsMixedErrorsAndPanels(t *testing.T) {
	engProf, ok := lookupRunArchiveReportProfile("engineer")
	if !ok {
		t.Fatal("missing engineer profile")
	}
	// [M1] Unavailable P95 KPI + missing Current/Baseline measurements + unavailable load stage P95 + auto attachReportKPIs.
	report := &RunArchiveReport{
		Manifest: &RunArchiveManifest{
			TestID:   "r6-light",
			TestName: "Round-6 Light",
			Status:   "COMPLETE",
		},
		Overview: RunArchiveOverview{
			Transactions:      100,
			Errors:            30, // Double-counted cross-population overview vs 15 per population.
			ErrorPct:          30.0,
			PercentileQuality: archivePercentileQualityUnavailable,
		},
		SelectedPopulation: reportKPIPopulationTransaction,
		KPIDefault:         reportKPIPopulationTransaction,
		MetricPopulations: map[string]ArchiveMetricPopulation{
			reportKPIPopulationTransaction: {RunArchiveActionStats: RunArchiveActionStats{Transactions: 50, Errors: 15, PercentileQuality: archivePercentileQualityUnavailable}},
			reportKPIPopulationAction:      {RunArchiveActionStats: RunArchiveActionStats{Transactions: 50, Errors: 15, PercentileQuality: archivePercentileQualityUnavailable}},
		},
		ByTransaction: map[string]RunArchiveActionStats{
			"Pay": {Transactions: 50, Errors: 15, PercentileQuality: archivePercentileQualityUnavailable},
		},
		ByRequest: map[string]RunArchiveActionStats{
			"POST /pay": {Transactions: 50, Errors: 15, PercentileQuality: archivePercentileQualityUnavailable},
		},
		LoadLevelSummaries: []RunArchiveLoadLevelSummary{
			{StageIndex: 1, Name: "Warmup", Requests: 50, P95Ms: 0, PercentileQuality: archivePercentileQualityUnavailable},
		},
		BaselineComparison: &BaselineComparisonSnapshot{
			ID:        "cmp-r6",
			Baselines: []BaselineRunIdentity{{ID: "base-0"}},
			Transactions: []BaselineComparisonRow{
				{ID: "txn:NewTx", Name: "NewTx", Current: &BaselineMeasurement{Successes: 10, P95: 90}},
				{ID: "txn:OldTx", Name: "OldTx", Current: nil, Baselines: map[string]BaselineComparisonCell{"base-0": {Measurement: &BaselineMeasurement{Successes: 10, P95: 80}}}},
			},
		},
		DashboardPanels: &RunArchiveDashboardPanels{
			Dashboards: []RunArchiveDashboard{
				{
					Title: "App",
					Panels: []RunArchiveDashboardPanel{
						{Title: "Stat", Kind: "single_value", Unit: "ms", Value: ptr(42.5)},
						{Title: "Broken", Kind: "time_series", Error: "prom timeout"},
					},
				},
			},
		},
	}

	def := ReportDefinition{
		SchemaVersion: reportDefinitionSchemaVersion,
		Name:          "R6 Def",
		BaseProfile:   "engineer",
		Blocks: []ReportBlockRef{
			{ID: "s1", Block: "card.soap_breakdown"},
			{ID: "s2", Block: "card.payload"},
			{ID: "f1", Block: "card.findings"},
			{ID: "u1", Block: "card.unknown_future"},
			{ID: "e1", Block: "section.errors"},
			{ID: "d1", Block: "card.imported_dashboards"},
			{ID: "b1", Block: "section.baseline_comparison"},
		},
	}
	resolved, err := reportProfileForComposition(def, nil)
	if err != nil {
		t.Fatalf("reportProfileForComposition: %v", err)
	}
	expectedNC := reportNotCapturedLabels(report, resolved, nil, nil)
	rendered, _, err := renderLightDashboardHTML(report, engProf, nil, nil, lightDashboardRenderOptions{Definition: &def})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML round6: %v", err)
	}
	payload := extractLightDashboardJSON(t, rendered)
	htmlStr := string(rendered)

	// [M1] attachReportKPIs ran when len(report.KPIs)==0; unavailable baseline flags set cleanly.
	if len(payload.KPIs) < 2 {
		t.Fatalf("expected auto-attached multi-population KPIs, got %+v", payload.KPIs)
	}
	if len(payload.Baseline.Rows) != 2 || !payload.Baseline.Rows[0].BaseP95Unavailable || !payload.Baseline.Rows[1].CurrentP95Unavailable {
		t.Fatalf("expected unavailable flags on partial baseline rows, got %+v", payload.Baseline.Rows)
	}

	// [M2] payload.NotCaptured matches reportNotCapturedLabels (X-Report-Not-Captured) and unknown block does not render.
	if !slices.Equal(payload.NotCaptured, expectedNC) {
		t.Fatalf("payload.NotCaptured %v != X-Report-Not-Captured %v", payload.NotCaptured, expectedNC)
	}
	for _, b := range payload.Blocks {
		if b.BlockType == "card.unknown_future" {
			t.Fatalf("unknown block should not render when PreviewEditable=false: %+v", b)
		}
	}

	// [M3] Errors tab badge uses population-isolated count (15), not Overview.Errors (30).
	var errBadge string
	for _, tab := range payload.Tabs {
		if tab.ID == "errors" {
			errBadge = tab.Badge
		}
	}
	if errBadge != "15" {
		t.Fatalf("expected population-isolated errors badge '15', got %q", errBadge)
	}

	// [M4] single_value & error panel support + percentile_source === 'unavailable' in JS runtime.
	for _, needle := range []string{
		"percentile_source",
		"current_p95_unavailable",
		"baseline_p95_unavailable",
		"typeof pn.value === 'number'",
		"'Error: ' + r.error",
		"errPopSet = payload.kpis",
	} {
		if !strings.Contains(htmlStr, needle) {
			t.Fatalf("missing Round-6 runtime check %q", needle)
		}
	}
}

func TestLightDashboardSectionLinesStripPDFMarkersAndSortBaseline(t *testing.T) {
	prof, ok := lookupRunArchiveReportProfile("audit")
	if !ok {
		t.Fatal("missing audit profile")
	}
	baseTime := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	series := &reportServerSeries{
		IntervalsRead:  true,
		ResourcesRead:  true,
		IntervalsTotal: 2,
		ResourcesTotal: 2,
		Intervals: []reportIntervalPoint{
			{
				At: baseTime, VUsers: 4, TPS: 40, ErrorPct: 1, AvgMs: 40, P50: 30, P90: 70, P95: 80, P99: 95,
				Percentiles: true, HasAverage: true, HasRequest: true,
				Phases: &reportPhaseValues{DNS: 2, Connect: 4, TLS: 5, Server: 24, Download: 5},
			},
			{
				At: baseTime.Add(time.Minute), VUsers: 8, TPS: 80, ErrorPct: 1, AvgMs: 60, P50: 45, P90: 100, P95: 120, P99: 150,
				Percentiles: true, HasAverage: true, HasRequest: true,
				Phases: &reportPhaseValues{DNS: 4, Connect: 6, TLS: 8, Server: 35, Download: 7},
			},
		},
		Resources: []ResourceSample{
			{Timestamp: baseTime.Add(5 * time.Second), ActiveVUsers: 4, CPUProcessPct: 35, MemProcessMB: 100, NetSentKbps: 50, NetRecvKbps: 70, Generator: "gen-a"},
			{Timestamp: baseTime.Add(65 * time.Second), ActiveVUsers: 8, CPUProcessPct: 72, MemProcessMB: 140, NetSentKbps: 90, NetRecvKbps: 110, Generator: "gen-a"},
		},
		Latency: &ArchiveLatencyDistribution{
			Population:      latencyPopulationTransaction,
			Count:           1000,
			Errors:          3,
			Intervals:       2,
			Quality:         latencyQualitySketch,
			Histogram:       &LatencyHistogram{EdgesMs: []float64{1, 10, 100, 1000}, Counts: []int64{100, 800, 100}},
			PercentileCurve: []LatencyPercentilePoint{{P: 50, Ms: 20}, {P: 90, Ms: 80}, {P: 95, Ms: 120}, {P: 99, Ms: 400}},
		},
	}
	report := &RunArchiveReport{
		Manifest: &RunArchiveManifest{TestID: "light-r7-1", TestName: "Round7 Series & Baseline", Status: "COMPLETE"},
		Overview: RunArchiveOverview{Transactions: 40, AvgResponseMs: 32, P95Ms: 85},
		SummaryTimeline: []RunArchiveSummaryPoint{
			{Timestamp: baseTime, ActiveVUsers: 4, TPS: 40, P95Ms: 80, ErrorPct: 1, TotalTx: 20},
			{Timestamp: baseTime.Add(time.Minute), ActiveVUsers: 8, TPS: 80, P95Ms: 120, ErrorPct: 1, TotalTx: 20},
		},
		ByTransaction: map[string]RunArchiveActionStats{
			"Checkout": {Transactions: 40, AvgResponseMs: 32, P95Ms: 85},
		},
		ServerSeries: series,
		BaselineComparison: &BaselineComparisonSnapshot{
			Baselines: []BaselineRunIdentity{{ID: "base-1", Name: "Base Run"}},
		},
	}
	// Populate 27 alphabetical rows where the worst regression (Z_Checkout_Submit) sits after row 25.
	for i := 1; i <= 26; i++ {
		delta0 := 0.0
		report.BaselineComparison.Transactions = append(report.BaselineComparison.Transactions, BaselineComparisonRow{
			Name:    fmt.Sprintf("Acct_%02d", i),
			Current: &BaselineMeasurement{P95: 50, Successes: 10},
			Baselines: map[string]BaselineComparisonCell{
				"base-1": {Measurement: &BaselineMeasurement{P95: 50, Successes: 10}, DeltaPct: &delta0},
			},
		})
	}
	deltaWorst := 275.0
	report.BaselineComparison.Transactions = append(report.BaselineComparison.Transactions, BaselineComparisonRow{
		Name:    "Z_Checkout_Submit",
		Current: &BaselineMeasurement{P95: 187.5, Successes: 10},
		Baselines: map[string]BaselineComparisonCell{
			"base-1": {Measurement: &BaselineMeasurement{P95: 50, Successes: 10}, DeltaPct: &deltaWorst},
		},
	})

	def := ReportDefinition{
		SchemaVersion: reportDefinitionSchemaVersion,
		Name:          "Audit Fallback",
		BaseProfile:   "audit",
		Blocks: []ReportBlockRef{
			{ID: "p1", Block: "card.phases_timeline", Note: "|not|a|table|"},
			{ID: "i1", Block: "card.infrastructure_timeline"},
			{ID: "h1", Block: "card.latency_distribution"},
			{ID: "l1", Block: "card.load_impact"},
			{ID: "b1", Block: "section.baseline_comparison"},
		},
	}
	rendered, _, err := renderLightDashboardHTML(report, prof, nil, nil, lightDashboardRenderOptions{Definition: &def})
	if err != nil {
		t.Fatalf("renderLightDashboardHTML audit fallback: %v", err)
	}
	htmlStr := string(rendered)
	for _, forbidden := range []string{"\x1e", `\u001e`, "apexload-chart:", "\x1f", `\u001f`} {
		if strings.Contains(htmlStr, forbidden) {
			t.Fatalf("forbidden PDF control marker %q leaked into Light HTML output", forbidden)
		}
	}
	payload := extractLightDashboardJSON(t, rendered)
	sawPipeRow := false
	for _, blk := range payload.Blocks {
		for _, line := range blk.SectionLines {
			if strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") && strings.Count(line, "|") >= 3 {
				sawPipeRow = true
			}
		}
	}
	if !sawPipeRow {
		t.Fatalf("expected intact |...| pipe table row in fallback SectionLines, got %+v", payload.Blocks)
	}
	if payload.Baseline == nil || len(payload.Baseline.Rows) != maxLightBaselineRows || payload.Baseline.OmittedRows != 2 {
		t.Fatalf("expected 25 sorted baseline rows + 2 omitted, got %+v", payload.Baseline)
	}
	if payload.Baseline.Rows[0].Name != "Z_Checkout_Submit" {
		t.Fatalf("expected worst regression Z_Checkout_Submit sorted first before Top-25 truncation, got %q", payload.Baseline.Rows[0].Name)
	}
	for _, needle := range []string{
		"parsePipeCells",
		"flushPipeTable",
		"bUpper === 'REGRESSED'",
		"Verdict was not evaluated for this view.",
		"No action or group summary rows were recorded for this run.",
	} {
		if !strings.Contains(htmlStr, needle) {
			t.Fatalf("missing Round-7 runtime check %q", needle)
		}
	}
}
