package api

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"

	"github.com/jasonczech/apexload/pkg/netpolicy"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	confluenceAttachmentListLimit    = 200
	confluenceAttachmentMaxListPages = 10
	confluenceMaxTotalAttachBytes    = 64 << 20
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

func confluenceAttachmentIsHTML(att confluenceAttachment) bool {
	lowerName := strings.ToLower(strings.TrimSpace(att.Filename))
	lowerCT := strings.ToLower(strings.TrimSpace(att.ContentType))
	return strings.HasSuffix(lowerName, ".html") || strings.HasSuffix(lowerName, ".htm") || strings.HasPrefix(lowerCT, "text/html")
}

var (
	errConfluenceHTMLAttachmentDisabled = errors.New("interactive HTML attachments are disabled by system administrator")
	errConfluenceAttachmentTooLarge     = errors.New("Confluence attachment exceeds configured size limit")
)

func validateConfluenceAttachments(attachments []confluenceAttachment, maxAttachmentMB int, allowHTMLAttachments bool) error {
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
			return errors.New("Confluence attachment filename is required")
		}
		if !allowHTMLAttachments && confluenceAttachmentIsHTML(att) {
			return errConfluenceHTMLAttachmentDisabled
		}
		if len(att.Data) > perFileMax {
			return fmt.Errorf("%w: %q (%d bytes) exceeds configured max_attachment_mb (%d MiB)", errConfluenceAttachmentTooLarge, att.Filename, len(att.Data), maxAttachmentMB)
		}
		totalBytes += len(att.Data)
		if totalBytes > confluenceMaxTotalAttachBytes {
			return fmt.Errorf("%w: total attachments (%d bytes) exceed 64 MiB limit", errConfluenceAttachmentTooLarge, totalBytes)
		}
	}
	return nil
}

func classifyConfluenceTransportError(prefix string, err error) error {
	if err == nil {
		return nil
	}
	if refused := netpolicy.UnresolvedIntegrationTarget(err); refused != nil {
		return fmt.Errorf("%s: %w", prefix, refused)
	}
	msg := err.Error()
	if strings.Contains(msg, "outside approved network policy") || strings.Contains(msg, "blocked by network policy") || strings.Contains(msg, "destination host mismatch") {
		return errors.New(prefix + ": destination is outside approved network policy")
	}
	if strings.Contains(msg, "integration proxy") {
		return errors.New(prefix + ": integration proxy connection failed")
	}
	if strings.Contains(msg, "could not be resolved") {
		return errors.New(prefix + ": destination host could not be resolved")
	}
	if strings.Contains(msg, "context path") {
		return errors.New(prefix + ": redirect leaves configured Confluence context path")
	}
	if strings.Contains(msg, "redirect") {
		return errors.New(prefix + ": cross-origin redirect blocked")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New(prefix + ": request timed out")
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return errors.New(prefix + ": request timed out")
	}
	var certInvalid x509.CertificateInvalidError
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	if errors.As(err, &unknownAuth) || errors.As(err, &certInvalid) || errors.As(err, &hostErr) || strings.Contains(msg, "x509:") {
		return errors.New(prefix + ": TLS certificate verification failed; configure the enterprise Root CA bundle in Confluence settings")
	}
	return errors.New(prefix)
}

func confluenceAttachmentBaseURL(c *storage.ConfluenceConnection, pageID string) string {
	base := strings.TrimRight(c.SiteURL, "/")
	if c.DeploymentType == storage.ConfluenceDeploymentDataCenter {
		return base + "/rest/api/content/" + url.PathEscape(pageID) + "/child/attachment"
	}
	return base + "/wiki/rest/api/content/" + url.PathEscape(pageID) + "/child/attachment"
}

func fetchConfluenceAttachmentJSON(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, rawURL string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, err
	}
	applyConfluenceAuth(req, c, token)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, classifyConfluenceTransportError("Confluence attachment lookup failed", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, confluenceMaxResponseBytes+1))
	if err != nil {
		return resp.StatusCode, nil, errors.New("Confluence attachment response could not be read")
	}
	if len(data) > confluenceMaxResponseBytes {
		return resp.StatusCode, nil, errors.New("Confluence attachment listing exceeded response limit")
	}
	return resp.StatusCode, data, nil
}

func listConfluencePageAttachmentsCloudV2(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, pageID string) (map[string]string, bool, error) {
	base := strings.TrimRight(c.SiteURL, "/")
	siteParsed, _ := url.Parse(base)
	nextURL := fmt.Sprintf("%s/wiki/api/v2/pages/%s/attachments?limit=%d", base, url.PathEscape(pageID), confluenceAttachmentListLimit)
	out := make(map[string]string)
	for page := 0; page < confluenceAttachmentMaxListPages && nextURL != ""; page++ {
		status, data, err := fetchConfluenceAttachmentJSON(ctx, client, c, token, nextURL)
		if err != nil {
			return nil, false, err
		}
		if status == http.StatusNotFound && page == 0 {
			return nil, false, nil
		}
		if status < 200 || status >= 300 {
			return nil, true, fmt.Errorf("Confluence attachment listing returned HTTP %d", status)
		}
		var decoded struct {
			Results []struct {
				ID    string `json:"id"`
				Title string `json:"title"`
			} `json:"results"`
			Links struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		if err := json.Unmarshal(data, &decoded); err != nil {
			return nil, true, errors.New("Confluence attachment listing returned invalid JSON")
		}
		for _, item := range decoded.Results {
			if strings.TrimSpace(item.Title) != "" && strings.TrimSpace(item.ID) != "" {
				out[item.Title] = item.ID
			}
		}
		next := strings.TrimSpace(decoded.Links.Next)
		if next == "" {
			break
		}
		var candidateNext string
		if strings.HasPrefix(next, "http://") || strings.HasPrefix(next, "https://") {
			candidateNext = next
		} else if siteParsed != nil {
			origin := siteParsed.Scheme + "://" + siteParsed.Host
			if strings.HasPrefix(next, "/") {
				candidateNext = origin + next
			} else {
				candidateNext = base + "/wiki/api/v2/" + strings.TrimLeft(next, "/")
			}
		} else {
			break
		}
		nextURL = confluenceAttachmentNextURL(siteParsed, candidateNext)
	}
	return out, true, nil
}

// An unusable continuation ends pagination. Keep the attachments already
// listed and never forward credentials outside the configured Cloud API.
func confluenceAttachmentNextURL(site *url.URL, candidate string) string {
	next, err := url.Parse(candidate)
	if err != nil || site == nil ||
		!strings.EqualFold(next.Scheme, site.Scheme) ||
		!strings.EqualFold(next.Host, site.Host) ||
		next.Fragment != "" ||
		!confluenceSafeRelativeOrPrefixedPath(next, "/wiki/api/v2") {
		return ""
	}
	return next.String()
}

func listConfluencePageAttachments(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, pageID, attBase string) (map[string]string, error) {
	if c.DeploymentType != storage.ConfluenceDeploymentDataCenter {
		if out, supported, err := listConfluencePageAttachmentsCloudV2(ctx, client, c, token, pageID); err != nil {
			return nil, err
		} else if supported {
			return out, nil
		}
	}
	out := make(map[string]string)
	for page := 0; page < confluenceAttachmentMaxListPages; page++ {
		start := page * confluenceAttachmentListLimit
		pageURL := fmt.Sprintf("%s?limit=%d&start=%d", attBase, confluenceAttachmentListLimit, start)
		status, data, err := fetchConfluenceAttachmentJSON(ctx, client, c, token, pageURL)
		if err != nil {
			return nil, err
		}
		if status < 200 || status >= 300 {
			return nil, fmt.Errorf("Confluence attachment listing returned HTTP %d", status)
		}
		var decoded struct {
			Results []struct {
				ID    string `json:"id"`
				Title string `json:"title"`
			} `json:"results"`
			Size int `json:"size"`
		}
		if err := json.Unmarshal(data, &decoded); err != nil {
			return nil, errors.New("Confluence attachment listing returned invalid JSON")
		}
		for _, item := range decoded.Results {
			if strings.TrimSpace(item.Title) != "" && strings.TrimSpace(item.ID) != "" {
				out[item.Title] = item.ID
			}
		}
		if len(decoded.Results) < confluenceAttachmentListLimit {
			break
		}
	}
	return out, nil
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
		return classifyConfluenceTransportError(fmt.Sprintf("Confluence attachment upload failed for %q", att.Filename), err)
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
func uploadConfluenceAttachments(ctx context.Context, client *http.Client, c *storage.ConfluenceConnection, token, pageID string, attachments []confluenceAttachment, maxAttachmentMB int, allowHTMLAttachments bool) error {
	if len(attachments) == 0 {
		return nil
	}
	if err := validateConfluenceAttachments(attachments, maxAttachmentMB, allowHTMLAttachments); err != nil {
		return err
	}

	attBase := confluenceAttachmentBaseURL(c, pageID)
	existing, err := listConfluencePageAttachments(ctx, client, c, token, pageID, attBase)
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
