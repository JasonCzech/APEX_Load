package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"

	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	confluenceAttachmentListLimit = 200
	confluenceMaxTotalAttachBytes = 64 << 20
)

type confluenceAttachment struct {
	Filename    string
	ContentType string
	Data        []byte
	Comment     string
}

func sanitizeConfluenceAttachmentSlug(id string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.TrimSpace(id) {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
		if isAlnum {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "chart"
	}
	return out
}

// buildConfluenceChartAttachments builds deterministic PNG attachment payloads
// and returns a lookup map keyed both by docxChartIDKey(chart.ID) and (for
// non-captured server charts) by chart.Title so HTML-to-Storage conversion can
// match both <svg> and captured <img data-chart-id="..."> nodes identically to DOCX.
func buildConfluenceChartAttachments(charts []reportDocumentChart) ([]confluenceAttachment, map[string]string) {
	if len(charts) == 0 {
		return nil, nil
	}
	attachments := make([]confluenceAttachment, 0, len(charts))
	lookup := make(map[string]string, len(charts)*2)
	for i, chart := range charts {
		if len(chart.PNG) == 0 {
			continue
		}
		filename := fmt.Sprintf("apexload-chart-%02d-%s.png", i+1, sanitizeConfluenceAttachmentSlug(chart.ID))
		comment := "APEX Load chart"
		if strings.TrimSpace(chart.Title) != "" {
			comment = "APEX Load chart: " + strings.TrimSpace(chart.Title)
		}
		attachments = append(attachments, confluenceAttachment{
			Filename:    filename,
			ContentType: "image/png",
			Data:        chart.PNG,
			Comment:     comment,
		})
		lookup[docxChartIDKey(chart.ID)] = filename
		if !strings.HasPrefix(chart.ID, capturedSectionPrefix) && strings.TrimSpace(chart.Title) != "" {
			if _, exists := lookup[chart.Title]; !exists {
				lookup[chart.Title] = filename
			}
		}
	}
	return attachments, lookup
}

func confluenceAttachmentBaseURL(c *storage.ConfluenceConnection, pageID string) string {
	base := strings.TrimRight(c.SiteURL, "/")
	if c.DeploymentType == storage.ConfluenceDeploymentDataCenter {
		return base + "/rest/api/content/" + url.PathEscape(pageID) + "/child/attachment"
	}
	return base + "/wiki/rest/api/content/" + url.PathEscape(pageID) + "/child/attachment"
}

func listConfluencePageAttachments(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, attBase string) (map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s?limit=%d", attBase, confluenceAttachmentListLimit), nil)
	if err != nil {
		return nil, err
	}
	applyConfluenceAuth(req, c, token)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errorsWithConfluencePrefix("Confluence attachment lookup failed", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, confluenceMaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("Confluence attachment response could not be read")
	}
	if len(data) > confluenceMaxResponseBytes {
		return nil, fmt.Errorf("Confluence attachment listing exceeded response limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Confluence attachment listing returned HTTP %d", resp.StatusCode)
	}
	var decoded struct {
		Results []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, fmt.Errorf("Confluence attachment listing returned invalid JSON")
	}
	out := make(map[string]string, len(decoded.Results))
	for _, item := range decoded.Results {
		if strings.TrimSpace(item.Title) != "" && strings.TrimSpace(item.ID) != "" {
			out[item.Title] = item.ID
		}
	}
	return out, nil
}

func errorsWithConfluencePrefix(prefix string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

func uploadSingleConfluenceAttachment(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, endpoint string, att confluenceAttachment) error {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	header := make(textproto.MIMEHeader)
	safeName := strings.NewReplacer(`"`, "_", `\`, "_", "\r", "", "\n", "").Replace(att.Filename)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, safeName))
	contentType := strings.TrimSpace(att.ContentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	header.Set("Content-Type", contentType)

	part, err := writer.CreatePart(header)
	if err != nil {
		return err
	}
	if _, err := part.Write(att.Data); err != nil {
		return err
	}
	if err := writer.WriteField("minorEdit", "true"); err != nil {
		return err
	}
	if strings.TrimSpace(att.Comment) != "" {
		if err := writer.WriteField("comment", att.Comment); err != nil {
			return err
		}
	}
	if err := writer.Close(); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return err
	}
	applyConfluenceAuth(req, c, token)
	req.Header.Set("X-Atlassian-Token", "nocheck")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Confluence attachment upload failed for %q: %w", att.Filename, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, confluenceMaxResponseBytes))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusRequestEntityTooLarge || resp.StatusCode == http.StatusUnsupportedMediaType {
		return fmt.Errorf("Confluence or reverse-proxy WAF rejected attachment %q (HTTP %d)", att.Filename, resp.StatusCode)
	}
	return fmt.Errorf("Confluence attachment upload for %q returned HTTP %d", att.Filename, resp.StatusCode)
}

// uploadConfluenceAttachments uploads or updates each attachment sequentially so
// reverse-proxy WAF per-request payload limits (e.g. Azure App Gateway) are respected.
func uploadConfluenceAttachments(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, pageID string, attachments []confluenceAttachment, maxAttachmentMB int) error {
	if len(attachments) == 0 {
		return nil
	}
	if maxAttachmentMB <= 0 {
		maxAttachmentMB = defaultConfluenceMaxAttachmentMB
	}
	perFileMax := maxAttachmentMB << 20
	totalBytes := 0
	for _, att := range attachments {
		if strings.TrimSpace(att.Filename) == "" {
			return fmt.Errorf("Confluence attachment filename is required")
		}
		if len(att.Data) > perFileMax {
			return fmt.Errorf("Confluence attachment %q (%d bytes) exceeds configured max_attachment_mb (%d MiB)", att.Filename, len(att.Data), maxAttachmentMB)
		}
		totalBytes += len(att.Data)
		if totalBytes > confluenceMaxTotalAttachBytes {
			return fmt.Errorf("total Confluence attachments (%d bytes) exceed 64 MiB limit", totalBytes)
		}
	}

	attBase := confluenceAttachmentBaseURL(c, pageID)
	existing, err := listConfluencePageAttachments(ctx, client, c, token, attBase)
	if err != nil {
		return err
	}
	for _, att := range attachments {
		endpoint := attBase
		if existingID, ok := existing[att.Filename]; ok && existingID != "" {
			endpoint = attBase + "/" + url.PathEscape(existingID) + "/data"
		}
		if err := uploadSingleConfluenceAttachment(ctx, client, c, token, endpoint, att); err != nil {
			return err
		}
	}
	return nil
}
