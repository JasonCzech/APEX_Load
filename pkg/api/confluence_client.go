package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

const confluenceMaxResponseBytes = 2 << 20

type confluencePage struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	SpaceID  string `json:"spaceId"`
	ParentID string `json:"parentId"`
	Version  struct {
		Number int `json:"number"`
	} `json:"version"`
	Links struct {
		Base  string `json:"base"`
		WebUI string `json:"webui"`
	} `json:"_links"`
}

type confluenceDCContent struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
	Space struct {
		Key string `json:"key"`
	} `json:"space"`
	Version struct {
		Number int `json:"number"`
	} `json:"version"`
	Ancestors []struct {
		ID string `json:"id"`
	} `json:"ancestors"`
	Links struct {
		Base  string `json:"base"`
		WebUI string `json:"webui"`
	} `json:"_links"`
}

func confluenceEscapeXML(value string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == 0xFFFE || r == 0xFFFF {
			return -1
		}
		return r
	}, sanitizeDOCXText(value))
	return html.EscapeString(cleaned)
}

func confluencePageTitle(report *RunArchiveReport, testID string) string {
	name := "Run"
	if report != nil && report.Manifest != nil {
		if collapsed := strings.Join(strings.Fields(sanitizeDOCXText(report.Manifest.TestName)), " "); collapsed != "" {
			name = collapsed
		}
	}
	runes := []rune(name)
	if len(runes) > 160 {
		name = strings.TrimSpace(string(runes[:160]))
	}
	if name == "" {
		name = "Run"
	}
	return fmt.Sprintf("%s — APEX Load run %s", name, testID)
}

// confluenceInfoBannerXHTML emits an Atlassian Storage Format info macro linking
// the full Run Results view and (when attached) the interactive Light HTML export.
func confluenceInfoBannerXHTML(reportURL, lightHTMLFilename string) string {
	var parts []string
	e := confluenceEscapeXML
	if strings.TrimSpace(lightHTMLFilename) != "" {
		parts = append(parts, fmt.Sprintf(`<ac:link><ri:attachment ri:filename="%s"/><ac:plain-text-link-body><![CDATA[Download Interactive Light HTML Dashboard]]></ac:plain-text-link-body></ac:link>`, e(lightHTMLFilename)))
	}
	if strings.TrimSpace(reportURL) != "" {
		parts = append(parts, fmt.Sprintf(`<a href="%s">Open full report in APEX Load</a>`, e(reportURL)))
	}
	if len(parts) == 0 {
		return ""
	}
	return `<ac:structured-macro ac:name="info"><ac:rich-text-body><p>` + strings.Join(parts, ` · `) + `</p></ac:rich-text-body></ac:structured-macro>`
}

func confluenceRunHeaderXHTML(report *RunArchiveReport) string {
	if report == nil || report.Manifest == nil {
		return ""
	}
	e := confluenceEscapeXML
	m := report.Manifest
	return fmt.Sprintf("<p><strong>Run:</strong> %s<br/><strong>Execution:</strong> %s<br/><strong>Completed:</strong> %s</p>", e(m.TestID), e(m.Status), e(m.CompletedAt.UTC().Format(time.RFC3339)))
}

// confluencePageBody is the page body of a run. Without templateBlocks it is
// the fixed summary page (run line, verdict, summary and transaction tables).
// With them (a template's auto.confluence page, EX6.4) it is the run line
// followed by the template's rendered blocks, already converted to the
// Confluence storage format (confluenceStorageFromReportHTML).
func confluencePageBody(report *RunArchiveReport, reportURL string, templateBlocks ...string) string {
	return confluencePageBodyWithCharts(report, reportURL, nil, nil, templateBlocks...)
}

func confluencePageBodyWithCharts(report *RunArchiveReport, reportURL string, charts []reportDocumentChart, chartFilenames map[string]string, templateBlocks ...string) string {
	return confluencePageBodyWithOptions(report, reportURL, "", charts, chartFilenames, templateBlocks...)
}

func confluencePageBodyWithOptions(report *RunArchiveReport, reportURL, lightHTMLFilename string, charts []reportDocumentChart, chartFilenames map[string]string, templateBlocks ...string) string {
	if report == nil || report.Manifest == nil {
		return "<p>Run evidence is unavailable.</p>"
	}
	e := confluenceEscapeXML
	o := report.Overview
	var b strings.Builder
	b.WriteString(confluenceRunHeaderXHTML(report))
	if len(templateBlocks) > 0 {
		if banner := confluenceInfoBannerXHTML(reportURL, lightHTMLFilename); banner != "" {
			b.WriteString(banner)
		}
		for _, block := range templateBlocks {
			b.WriteString(block)
		}
		if reportURL != "" {
			fmt.Fprintf(&b, "<p><a href=\"%s\">Open full report in APEX Load</a></p>", e(reportURL))
		}
		return b.String()
	}
	if lightHTMLFilename != "" {
		if banner := confluenceInfoBannerXHTML(reportURL, lightHTMLFilename); banner != "" {
			b.WriteString(banner)
		}
	}
	if report.Verdict != nil {
		fmt.Fprintf(&b, "<p><strong>Verdict:</strong> %s — %s</p>", e(report.Verdict.Status), e(report.Verdict.Explanation))
		if note := strings.TrimSpace(report.Verdict.Note); note != "" {
			fmt.Fprintf(&b, "<p><strong>Note:</strong> %s</p>", e(note))
		}
	}
	// An analyst's verdict has no note, and the page has no device section.
	for _, condition := range reportDeviceConditions(report) {
		if report.Verdict == nil || !strings.Contains(report.Verdict.Note, condition) {
			fmt.Fprintf(&b, "<p><strong>Device conditions:</strong> %s</p>", e(condition))
		}
	}
	twoDecimals := func(unit string) func(float64) string {
		return func(value float64) string { return fmt.Sprintf("%.2f", value) + unit }
	}
	fmt.Fprintf(&b, "<h2>Summary</h2><table><tbody><tr><th>Transactions</th><td>%d</td></tr><tr><th>Errors</th><td>%d</td></tr><tr><th>Error rate</th><td>%.2f%%</td></tr><tr><th>Average response</th><td>%s</td></tr><tr><th>p95 response</th><td>%s</td></tr><tr><th>Peak VUsers</th><td>%d</td></tr></tbody></table>", o.Transactions, o.Errors, o.ErrorPct, reportResponseTime(o, o.AvgResponseMs, twoDecimals(" ms")), reportResponseTime(o, o.P95Ms, twoDecimals(" ms")), o.PeakActiveVUsers)
	if len(charts) > 0 && len(chartFilenames) > 0 {
		wroteChartHeading := false
		for _, chart := range charts {
			filename := chartFilenames[docxChartIDKey(chart.ID)]
			if filename == "" {
				continue
			}
			if !wroteChartHeading {
				b.WriteString("<h2>Charts</h2>")
				wroteChartHeading = true
			}
			title := firstNonEmptyReportText(chart.Title, chart.ID)
			fmt.Fprintf(&b, "<h3>%s</h3><p><ac:image ac:alt=\"%s\"><ri:attachment ri:filename=\"%s\"/></ac:image></p>", e(title), e(title), e(filename))
		}
	}
	if len(report.ByTransaction) > 0 {
		b.WriteString("<h2>Transactions</h2><table><tbody><tr><th>Name</th><th>Count</th><th>Errors</th><th>p95 ms</th></tr>")
		names := make([]string, 0, len(report.ByTransaction))
		for name := range report.ByTransaction {
			names = append(names, name)
		}
		sort.Strings(names)
		for i, name := range names {
			if i >= 100 {
				break
			}
			stats := report.ByTransaction[name]
			fmt.Fprintf(&b, "<tr><td>%s</td><td>%d</td><td>%d</td><td>%s</td></tr>", e(name), stats.Transactions, stats.Errors, reportResponseTime(stats, stats.P95Ms, twoDecimals("")))
		}
		b.WriteString("</tbody></table>")
	}
	if reportURL != "" {
		fmt.Fprintf(&b, "<p><a href=\"%s\">Open full report in APEX Load</a></p>", e(reportURL))
	}
	return b.String()
}

func applyConfluenceAuth(req *http.Request, c *storage.ConfluenceConnection, token string) {
	if c != nil && c.DeploymentType == storage.ConfluenceDeploymentDataCenter {
		if c.AuthMode == "" || c.AuthMode == storage.ConfluenceAuthBearerPAT {
			req.Header.Set("Authorization", "Bearer "+token)
			return
		}
		req.SetBasicAuth(c.Username, token)
		return
	}
	email := ""
	if c != nil {
		email = c.Email
	}
	req.SetBasicAuth(email, token)
}

func confluenceCanonicalPageURL(c *storage.ConfluenceConnection, pageID, linksBase, linksWebUI string) string {
	siteBase := strings.TrimRight(strings.TrimSpace(c.SiteURL), "/")
	siteParsed, siteErr := url.Parse(siteBase)
	if siteErr == nil && strings.TrimSpace(linksWebUI) != "" {
		candidate := ""
		trimmedUI := strings.TrimSpace(linksWebUI)
		if strings.HasPrefix(trimmedUI, "http://") || strings.HasPrefix(trimmedUI, "https://") {
			candidate = trimmedUI
		} else {
			basePart := strings.TrimRight(strings.TrimSpace(linksBase), "/")
			if basePart == "" {
				basePart = siteParsed.Scheme + "://" + siteParsed.Host
				if strings.TrimSpace(siteParsed.Path) != "" && siteParsed.Path != "/" {
					if !strings.HasPrefix(trimmedUI, siteParsed.Path+"/") && trimmedUI != siteParsed.Path {
						basePart = siteBase
					}
				} else if c.DeploymentType != storage.ConfluenceDeploymentDataCenter && !strings.HasPrefix(trimmedUI, "/wiki/") && trimmedUI != "/wiki" {
					basePart = siteBase + "/wiki"
				}
			} else if parsedBase, err := url.Parse(basePart); err != nil || !strings.EqualFold(parsedBase.Scheme, siteParsed.Scheme) || !strings.EqualFold(parsedBase.Host, siteParsed.Host) {
				basePart = siteBase
				if c.DeploymentType != storage.ConfluenceDeploymentDataCenter && strings.TrimSpace(siteParsed.Path) == "" && !strings.HasPrefix(trimmedUI, "/wiki/") && trimmedUI != "/wiki" {
					basePart = siteBase + "/wiki"
				}
			}
			candidate = strings.TrimRight(basePart, "/") + "/" + strings.TrimLeft(trimmedUI, "/")
		}
		if parsed, err := url.Parse(candidate); err == nil && strings.EqualFold(parsed.Scheme, siteParsed.Scheme) && strings.EqualFold(parsed.Host, siteParsed.Host) && parsed.User == nil {
			return candidate
		}
	}
	if c.DeploymentType == storage.ConfluenceDeploymentDataCenter {
		return siteBase + "/pages/viewpage.action?pageId=" + url.QueryEscape(pageID)
	}
	return siteBase + "/wiki/spaces/" + url.PathEscape(c.SpaceID) + "/pages/" + url.PathEscape(pageID)
}

func confluenceAPIRoot(c *storage.ConfluenceConnection) string {
	base := strings.TrimRight(c.SiteURL, "/")
	if c.DeploymentType == storage.ConfluenceDeploymentDataCenter {
		return base + "/rest/api"
	}
	return base + "/wiki/api/v2"
}

func confluenceRequest(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, confluenceAPIRoot(c)+path, reader)
	if err != nil {
		return err
	}
	applyConfluenceAuth(req, c, token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return classifyConfluenceTransportError("Confluence request failed", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, confluenceMaxResponseBytes+1))
	if err != nil {
		return errors.New("Confluence response could not be read")
	}
	if len(data) > confluenceMaxResponseBytes {
		return errors.New("Confluence response is too large")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Confluence returned HTTP %d", resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return errors.New("Confluence returned invalid JSON")
		}
	}
	return nil
}

func (s *Server) confluenceToken(ctx context.Context, c *storage.ConfluenceConnection) (string, error) {
	if s.runner == nil {
		return "", errors.New("project secret resolution is unavailable")
	}
	token, ok := engine.ResolveSecret(ctx, s.runner.prometheusSecretResolverForProject(c.ProjectID), c.TokenSecretName)
	if !ok || token == "" {
		return "", errors.New("Confluence API token secret is unavailable")
	}
	return token, nil
}

func (s *Server) verifyConfluenceDestination(ctx context.Context, c *storage.ConfluenceConnection) (string, error) {
	client, err := s.confluenceHTTPClient(c)
	if err != nil {
		return "", err
	}
	token, err := s.confluenceToken(ctx, c)
	if err != nil {
		return "", err
	}
	return checkConfluenceDestinationPageDetails(ctx, client, c, token)
}

func checkConfluenceDestinationPage(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token string) error {
	_, err := checkConfluenceDestinationPageDetails(ctx, client, c, token)
	return err
}

func confluenceEffectiveSpaceKey(c *storage.ConfluenceConnection) string {
	if c == nil {
		return ""
	}
	return storage.CanonicalConfluenceSpaceKey(c.SpaceKey)
}

func checkConfluenceDestinationPageDetails(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token string) (string, error) {
	if c.DeploymentType == storage.ConfluenceDeploymentDataCenter {
		var page confluenceDCContent
		if err := confluenceRequest(ctx, client, c, token, http.MethodGet, "/content/"+url.PathEscape(c.ParentPageID)+"?expand=space,version", nil, &page); err != nil {
			return "", err
		}
		expectedSpace := confluenceEffectiveSpaceKey(c)
		if (page.Type != "" && !strings.EqualFold(page.Type, "page")) || page.ID != c.ParentPageID || page.Space.Key != expectedSpace {
			return "", errors.New("parent page does not belong to the configured space")
		}
		var info struct {
			Version string `json:"version"`
		}
		infoCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := confluenceRequest(infoCtx, client, c, token, http.MethodGet, "/server-information", nil, &info); err == nil && strings.TrimSpace(info.Version) != "" {
			return fmt.Sprintf("Parent page and space %s verified (Confluence %s)", page.Space.Key, strings.TrimSpace(info.Version)), nil
		}
		return fmt.Sprintf("Parent page and space %s verified", page.Space.Key), nil
	}

	var page confluencePage
	if err := confluenceRequest(ctx, client, c, token, http.MethodGet, "/pages/"+url.PathEscape(c.ParentPageID), nil, &page); err != nil {
		return "", err
	}
	if page.ID != c.ParentPageID || page.SpaceID != c.SpaceID {
		return "", errors.New("parent page does not belong to the configured space")
	}
	return "Parent page and space verified", nil
}

func confluenceDCImmediateParentID(page confluenceDCContent) string {
	if len(page.Ancestors) == 0 {
		return ""
	}
	return page.Ancestors[len(page.Ancestors)-1].ID
}

func findConfluenceRunPage(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, title string) (*confluencePage, error) {
	trimmedTitle := strings.TrimSpace(title)
	if c.DeploymentType == storage.ConfluenceDeploymentDataCenter {
		expectedSpace := confluenceEffectiveSpaceKey(c)
		query := url.Values{
			"type":     {"page"},
			"spaceKey": {expectedSpace},
			"title":    {title},
			"expand":   {"ancestors,space,version"},
			"limit":    {"25"},
		}
		var result struct {
			Results []confluenceDCContent `json:"results"`
			Links   struct {
				Base string `json:"base"`
			} `json:"_links"`
		}
		if err := confluenceRequest(ctx, client, c, token, http.MethodGet, "/content?"+query.Encode(), nil, &result); err != nil {
			return nil, err
		}
		var differentParent bool
		for _, item := range result.Results {
			if strings.TrimSpace(item.Title) == trimmedTitle && item.Space.Key == expectedSpace {
				if confluenceDCImmediateParentID(item) == c.ParentPageID {
					if strings.TrimSpace(item.Links.Base) == "" {
						item.Links.Base = result.Links.Base
					}
					return &confluencePage{
						ID:       item.ID,
						Title:    item.Title,
						SpaceID:  item.Space.Key,
						ParentID: c.ParentPageID,
						Version:  item.Version,
						Links:    item.Links,
					}, nil
				}
				differentParent = true
			}
		}
		if differentParent {
			return nil, fmt.Errorf("a Confluence page titled %q already exists in space %s under a different parent page", title, expectedSpace)
		}
		return nil, nil
	}

	query := url.Values{"title": {title}, "space-id": {c.SpaceID}, "limit": {"25"}}
	var result struct {
		Results []confluencePage `json:"results"`
		Links   struct {
			Base string `json:"base"`
		} `json:"_links"`
	}
	if err := confluenceRequest(ctx, client, c, token, http.MethodGet, "/pages?"+query.Encode(), nil, &result); err != nil {
		return nil, err
	}
	var differentParent bool
	for _, page := range result.Results {
		if strings.TrimSpace(page.Title) == trimmedTitle && page.SpaceID == c.SpaceID {
			if page.ParentID == c.ParentPageID {
				if strings.TrimSpace(page.Links.Base) == "" {
					page.Links.Base = result.Links.Base
				}
				return &page, nil
			}
			differentParent = true
		}
	}
	if differentParent {
		return nil, fmt.Errorf("a Confluence page titled %q already exists in this space under a different parent page", title)
	}
	return nil, nil
}

func publishConfluencePage(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token string, previous *storage.ConfluencePublication, report *RunArchiveReport, reportURL string) (string, string, error) {
	pageID := confluenceReusablePageID(c, previous)
	return publishConfluencePageContent(ctx, client, c, token, pageID, confluencePageTitle(report, report.Manifest.TestID), confluencePageBody(report, reportURL))
}

func confluenceReusablePageID(c *storage.ConfluenceConnection, previous *storage.ConfluencePublication) string {
	if previous == nil || strings.TrimSpace(previous.PageID) == "" {
		return ""
	}
	currentFP := c.ComputeTargetFingerprint()
	if previous.TargetFingerprint != "" && currentFP != "" && previous.TargetFingerprint != currentFP {
		return ""
	}
	return previous.PageID
}

// publishConfluencePageContent creates or updates the page of a title under
// the connection's parent: the page pageID names when given, else the page
// of that title found there, else a new page.
func publishConfluencePageContent(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, pageID, title, value string) (string, string, error) {
	return publishConfluencePageContentWithPolicy(ctx, client, c, token, pageID, title, value, nil, defaultConfluenceMaxAttachmentMB, true)
}

func publishConfluencePageContentWithAttachments(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, pageID, title, value string, attachments []confluenceAttachment, maxAttachmentMB int) (string, string, error) {
	return publishConfluencePageContentWithPolicy(ctx, client, c, token, pageID, title, value, attachments, maxAttachmentMB, true)
}

func publishConfluencePageContentWithPolicy(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, pageID, title, value string, attachments []confluenceAttachment, maxAttachmentMB int, allowHTMLAttachments bool) (string, string, error) {
	if err := validateConfluenceAttachments(attachments, maxAttachmentMB, allowHTMLAttachments); err != nil {
		return "", "", err
	}
	if c.DeploymentType == storage.ConfluenceDeploymentDataCenter {
		return publishConfluencePageContentDC(ctx, client, c, token, pageID, title, value, attachments, maxAttachmentMB, allowHTMLAttachments)
	}
	return publishConfluencePageContentCloud(ctx, client, c, token, pageID, title, value, attachments, maxAttachmentMB, allowHTMLAttachments)
}

func publishConfluencePageContentCloud(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, pageID, title, value string, attachments []confluenceAttachment, maxAttachmentMB int, allowHTMLAttachments bool) (string, string, error) {
	var existing *confluencePage
	if pageID != "" {
		existing = &confluencePage{ID: pageID}
		if err := confluenceRequest(ctx, client, c, token, http.MethodGet, "/pages/"+url.PathEscape(pageID), nil, existing); err != nil {
			if strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "HTTP 403") {
				existing = nil
			} else {
				return "", "", err
			}
		} else if existing.Title != title || existing.SpaceID != c.SpaceID || existing.ParentID != c.ParentPageID {
			// Detach stale reusable page ID (e.g., pre-122 publication row whose
			// connection parent/space changed or crossed deployments) instead of wedging retries.
			existing = nil
		}
	}
	if existing == nil {
		found, err := findConfluenceRunPage(ctx, client, c, token, title)
		if err != nil {
			return "", "", err
		}
		existing = found
	}
	putBodyWithRetry := func(targetID, targetTitle, bodyValue string, baseVersion int) (confluencePage, error) {
		var updated confluencePage
		payload := map[string]any{
			"id":      targetID,
			"status":  "current",
			"title":   targetTitle,
			"body":    map[string]any{"representation": "storage", "value": bodyValue},
			"version": map[string]any{"number": baseVersion + 1},
		}
		err := confluenceRequest(ctx, client, c, token, http.MethodPut, "/pages/"+url.PathEscape(targetID), payload, &updated)
		if err != nil && strings.Contains(err.Error(), "HTTP 409") {
			var latest confluencePage
			if getErr := confluenceRequest(ctx, client, c, token, http.MethodGet, "/pages/"+url.PathEscape(targetID), nil, &latest); getErr == nil && latest.Version.Number > 0 {
				payload["version"] = map[string]any{"number": latest.Version.Number + 1}
				err = confluenceRequest(ctx, client, c, token, http.MethodPut, "/pages/"+url.PathEscape(targetID), payload, &updated)
			}
		}
		return updated, err
	}

	var page confluencePage
	if existing == nil {
		initialValue := value
		if len(attachments) > 0 {
			initialValue = "<p>Publishing APEX Load report attachments…</p>"
		}
		payload := map[string]any{
			"spaceId":  c.SpaceID,
			"parentId": c.ParentPageID,
			"status":   "current",
			"title":    title,
			"body":     map[string]any{"representation": "storage", "value": initialValue},
		}
		if err := confluenceRequest(ctx, client, c, token, http.MethodPost, "/pages", payload, &page); err != nil {
			return "", "", err
		}
		if page.ID == "" {
			return "", "", errors.New("Confluence returned no page ID")
		}
		createdURL := confluenceCanonicalPageURL(c, page.ID, page.Links.Base, page.Links.WebUI)
		if len(attachments) > 0 {
			if err := uploadConfluenceAttachments(ctx, client, c, token, page.ID, attachments, maxAttachmentMB, allowHTMLAttachments); err != nil {
				return page.ID, createdURL, err
			}
			updated, err := putBodyWithRetry(page.ID, title, value, max(page.Version.Number, 1))
			if err != nil {
				return page.ID, createdURL, err
			}
			page = updated
		}
	} else {
		if existing.Title != title || existing.SpaceID != c.SpaceID || existing.ParentID != c.ParentPageID {
			return "", "", errors.New("existing Confluence page has a different destination")
		}
		existingURL := confluenceCanonicalPageURL(c, existing.ID, existing.Links.Base, existing.Links.WebUI)
		if len(attachments) > 0 {
			if err := uploadConfluenceAttachments(ctx, client, c, token, existing.ID, attachments, maxAttachmentMB, allowHTMLAttachments); err != nil {
				return existing.ID, existingURL, err
			}
		}
		updated, err := putBodyWithRetry(existing.ID, title, value, existing.Version.Number)
		if err != nil {
			return existing.ID, existingURL, err
		}
		page = updated
	}
	if page.ID == "" {
		return "", "", errors.New("Confluence returned no page ID")
	}
	return page.ID, confluenceCanonicalPageURL(c, page.ID, page.Links.Base, page.Links.WebUI), nil
}

func publishConfluencePageContentDC(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, pageID, title, value string, attachments []confluenceAttachment, maxAttachmentMB int, allowHTMLAttachments bool) (string, string, error) {
	expectedSpace := confluenceEffectiveSpaceKey(c)
	var existing *confluenceDCContent
	if pageID != "" {
		existing = &confluenceDCContent{ID: pageID}
		if err := confluenceRequest(ctx, client, c, token, http.MethodGet, "/content/"+url.PathEscape(pageID)+"?expand=ancestors,space,version", nil, existing); err != nil {
			if strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "HTTP 403") {
				existing = nil
			} else {
				return "", "", err
			}
		} else if existing.Title != title || existing.Space.Key != expectedSpace || (existing.Type != "" && !strings.EqualFold(existing.Type, "page")) || confluenceDCImmediateParentID(*existing) != c.ParentPageID {
			existing = nil
		}
	}
	if existing == nil {
		found, err := findConfluenceRunPage(ctx, client, c, token, title)
		if err != nil {
			return "", "", err
		}
		if found != nil {
			existing = &confluenceDCContent{
				ID:      found.ID,
				Title:   found.Title,
				Version: found.Version,
				Links:   found.Links,
				Ancestors: []struct {
					ID string `json:"id"`
				}{{ID: found.ParentID}},
			}
			existing.Space.Key = found.SpaceID
		}
	}
	putBodyWithRetry := func(targetID, targetTitle, bodyValue string, baseVersion int) (confluenceDCContent, error) {
		var updated confluenceDCContent
		payload := map[string]any{
			"id":        targetID,
			"type":      "page",
			"title":     targetTitle,
			"space":     map[string]any{"key": expectedSpace},
			"ancestors": []map[string]any{{"id": c.ParentPageID}},
			"version":   map[string]any{"number": baseVersion + 1, "minorEdit": false},
			"body": map[string]any{
				"storage": map[string]any{"value": bodyValue, "representation": "storage"},
			},
		}
		err := confluenceRequest(ctx, client, c, token, http.MethodPut, "/content/"+url.PathEscape(targetID), payload, &updated)
		if err != nil && strings.Contains(err.Error(), "HTTP 409") {
			var latest confluenceDCContent
			if getErr := confluenceRequest(ctx, client, c, token, http.MethodGet, "/content/"+url.PathEscape(targetID)+"?expand=version", nil, &latest); getErr == nil && latest.Version.Number > 0 {
				payload["version"] = map[string]any{"number": latest.Version.Number + 1, "minorEdit": false}
				err = confluenceRequest(ctx, client, c, token, http.MethodPut, "/content/"+url.PathEscape(targetID), payload, &updated)
			}
		}
		return updated, err
	}

	var page confluenceDCContent
	if existing == nil {
		initialValue := value
		if len(attachments) > 0 {
			initialValue = "<p>Publishing APEX Load report attachments…</p>"
		}
		payload := map[string]any{
			"type":      "page",
			"title":     title,
			"space":     map[string]any{"key": expectedSpace},
			"ancestors": []map[string]any{{"id": c.ParentPageID}},
			"body": map[string]any{
				"storage": map[string]any{"value": initialValue, "representation": "storage"},
			},
		}
		if err := confluenceRequest(ctx, client, c, token, http.MethodPost, "/content", payload, &page); err != nil {
			return "", "", err
		}
		if page.ID == "" {
			return "", "", errors.New("Confluence returned no page ID")
		}
		createdURL := confluenceCanonicalPageURL(c, page.ID, page.Links.Base, page.Links.WebUI)
		if len(attachments) > 0 {
			if err := uploadConfluenceAttachments(ctx, client, c, token, page.ID, attachments, maxAttachmentMB, allowHTMLAttachments); err != nil {
				return page.ID, createdURL, err
			}
			updated, err := putBodyWithRetry(page.ID, title, value, max(page.Version.Number, 1))
			if err != nil {
				return page.ID, createdURL, err
			}
			page = updated
		}
	} else {
		if existing.Title != title || existing.Space.Key != expectedSpace || confluenceDCImmediateParentID(*existing) != c.ParentPageID {
			return "", "", errors.New("existing Confluence page has a different destination")
		}
		existingURL := confluenceCanonicalPageURL(c, existing.ID, existing.Links.Base, existing.Links.WebUI)
		if len(attachments) > 0 {
			if err := uploadConfluenceAttachments(ctx, client, c, token, existing.ID, attachments, maxAttachmentMB, allowHTMLAttachments); err != nil {
				return existing.ID, existingURL, err
			}
		}
		updated, err := putBodyWithRetry(existing.ID, title, value, existing.Version.Number)
		if err != nil {
			return existing.ID, existingURL, err
		}
		page = updated
	}
	if page.ID == "" {
		return "", "", errors.New("Confluence returned no page ID")
	}
	return page.ID, confluenceCanonicalPageURL(c, page.ID, page.Links.Base, page.Links.WebUI), nil
}
