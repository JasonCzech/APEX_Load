package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type harMergePart struct {
	field, name string
	data        []byte
}

func harMergeCapture(started, path, response string) []byte {
	if response == "" {
		response = `{"ok":true}`
	}
	entry := map[string]any{
		"startedDateTime": started,
		"request":         map[string]any{"method": "GET", "url": "https://app.example.test" + path, "httpVersion": "HTTP/1.1", "headers": []any{}},
		"response": map[string]any{"status": 200, "httpVersion": "HTTP/1.1",
			"headers": []any{map[string]string{"name": "Content-Type", "value": "application/json"}},
			"content": map[string]any{"mimeType": "application/json", "text": response}},
	}
	data, _ := json.Marshal(map[string]any{"log": map[string]any{"version": "1.2", "creator": map[string]string{"name": "synthetic", "version": "1"}, "entries": []any{entry}}})
	return data
}

func postHARMerge(t *testing.T, route string, fields map[string]string, parts ...harMergePart) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range fields {
		_ = writer.WriteField(key, value)
	}
	for _, p := range parts {
		part, err := writer.CreateFormFile(p.field, p.name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(p.data)
	}
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, route, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	NewServer(ServerConfig{}).mux.ServeHTTP(response, req)
	return response
}

type harMergeResponse struct {
	Script struct {
		Actions []struct {
			Target string `json:"target"`
		} `json:"actions"`
	} `json:"script"`
	Warnings []string `json:"warnings"`
}

func decodeHARMerge(t *testing.T, response *httptest.ResponseRecorder) harMergeResponse {
	t.Helper()
	if response.Code != http.StatusOK {
		t.Fatalf("import: %d %s", response.Code, response.Body.String())
	}
	var decoded harMergeResponse
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestImportHARAcceptsRepeatedFileParts(t *testing.T) {
	token := "tok-merge-api-abcdef123456"
	signIn := harMergeCapture("2026-12-19T10:00:01Z", "/login", `{"access_token":"`+token+`"}`)
	orders := harMergeCapture("2026-12-19T10:05:00Z", "/orders?access_token="+token, "")
	response := postHARMerge(t, "/api/v1/scripts/import/har", nil,
		harMergePart{"file", "orders.har", orders},
		harMergePart{"file", "signin.har", signIn})
	decoded := decodeHARMerge(t, response)
	if len(decoded.Script.Actions) != 2 || !strings.HasSuffix(decoded.Script.Actions[0].Target, "/login") {
		t.Fatalf("actions = %#v, want both captures in start order", decoded.Script.Actions)
	}
	if !strings.Contains(decoded.Script.Actions[1].Target, "{{var.corr_access_token}}") {
		t.Fatalf("second action = %q, want the sign-in token correlated across files", decoded.Script.Actions[1].Target)
	}
	body := response.Body.String()
	for _, want := range []string{"Merged 2 HAR files", "orders.har (1 entry)", "signin.har (1 entry)", "orders and 1 more.har"} {
		if !strings.Contains(body, want) {
			t.Fatalf("response lacks %q: %s", want, body)
		}
	}
}

func TestImportHARSingleFileUnchanged(t *testing.T) {
	capture := harMergeCapture("2026-12-19T10:00:01Z", "/only", "")
	response := postHARMerge(t, "/api/v1/scripts/import/har", nil, harMergePart{"file", "only.har", capture})
	decoded := decodeHARMerge(t, response)
	if len(decoded.Script.Actions) != 1 || strings.Contains(response.Body.String(), "har_files_merged") || strings.Contains(response.Body.String(), "Merged ") {
		t.Fatalf("single-file import changed: %s", response.Body.String())
	}
	// The Salesforce route still converts only the first file.
	second := harMergeCapture("2026-12-19T10:00:02Z", "/second", "")
	sf := postHARMerge(t, "/api/v1/scripts/import/salesforce", nil, harMergePart{"file", "a.har", capture}, harMergePart{"file", "b.har", second})
	if strings.Contains(sf.Body.String(), "Merged ") {
		t.Fatalf("Salesforce route merged files: %d %s", sf.Code, sf.Body.String())
	}
}

func TestImportHARReportsDamagedFileByName(t *testing.T) {
	good := harMergeCapture("2026-12-19T10:00:01Z", "/good", "")
	damaged := postHARMerge(t, "/api/v1/scripts/import/har", nil,
		harMergePart{"file", "good.har", good},
		harMergePart{"file", "broken.har", []byte(`{"log":{"entries":[{"request":`)})
	if damaged.Code == http.StatusOK || !strings.Contains(damaged.Body.String(), `broken.har`) {
		t.Fatalf("damaged file: %d %s, want an error naming broken.har", damaged.Code, damaged.Body.String())
	}
	truncated := []byte(truncatedSalvageHAR())
	refused := postHARMerge(t, "/api/v1/scripts/import/har", nil, harMergePart{"file", "good.har", good}, harMergePart{"file", "cut.har", truncated})
	if refused.Code != http.StatusUnprocessableEntity || !strings.Contains(refused.Body.String(), `cut.har`) || !strings.Contains(refused.Body.String(), "salvage_truncated=true") {
		t.Fatalf("truncated file without salvage: %d %s", refused.Code, refused.Body.String())
	}
	salvaged := decodeHARMerge(t, postHARMerge(t, "/api/v1/scripts/import/har", map[string]string{"salvage_truncated": "true"},
		harMergePart{"file", "good.har", good}, harMergePart{"file", "cut.har", truncated}))
	if len(salvaged.Script.Actions) != 3 || !strings.Contains(strings.Join(salvaged.Warnings, "\n"), `HAR file "cut.har": The HAR file is truncated`) {
		t.Fatalf("salvaged merge = %d actions, warnings %q", len(salvaged.Script.Actions), salvaged.Warnings)
	}
}

// The shared budget is checked while the parts are read: the part that
// passes it is refused before the rest of the body is read.
func TestImportHARTotalSizeLimit(t *testing.T) {
	capture := harMergeCapture("2026-12-19T10:00:01Z", "/a", "")
	limits := importUploadLimits{Body: 1 << 20, File: int64(len(capture)*2 - 1), MaxFileParts: 20}
	decode := func(parts ...harMergePart) (*importUpload, *httptest.ResponseRecorder) {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for _, p := range parts {
			part, _ := writer.CreateFormFile(p.field, p.name)
			_, _ = part.Write(p.data)
		}
		_ = writer.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/har", &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		response := httptest.NewRecorder()
		upload, _, _ := decodeImportUploadWithLimits(response, req, limits)
		return upload, response
	}
	upload, response := decode(harMergePart{"file", "a.har", capture})
	if upload == nil || len(upload.ExtraFiles) != 0 {
		t.Fatalf("one capture within the limit: %d %s", response.Code, response.Body.String())
	}
	upload, response = decode(harMergePart{"file", "a.har", capture}, harMergePart{"file", "b.har", capture})
	if upload != nil || response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), "files together") {
		t.Fatalf("two captures over the shared limit: %d %s", response.Code, response.Body.String())
	}
	limits.File = int64(len(capture) * 2)
	upload, _ = decode(harMergePart{"file", "dir/a.har", capture}, harMergePart{"file", "b.har", capture})
	if upload == nil || len(upload.ExtraFiles) != 1 || upload.ExtraFiles[0].Filename != "b.har" || upload.Filename != "a.har" {
		t.Fatalf("two captures within the shared limit: %#v", upload)
	}
	limits.MaxFileParts = 0
	upload, _ = decode(harMergePart{"file", "a.har", capture}, harMergePart{"file", "b.har", capture})
	if upload == nil || len(upload.ExtraFiles) != 0 {
		t.Fatalf("a route without MaxFileParts kept a second file part: %#v", upload)
	}
}

func TestImportHARRefusesTooManyFiles(t *testing.T) {
	capture := harMergeCapture("2026-12-19T10:00:01Z", "/a", "")
	parts := make([]harMergePart, 21)
	for i := range parts {
		parts[i] = harMergePart{"file", "a.har", capture}
	}
	response := postHARMerge(t, "/api/v1/scripts/import/har", nil, parts...)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "at most 20 files") {
		t.Fatalf("21 files: %d %s", response.Code, response.Body.String())
	}
}

// Each archive is unzipped within what the files before it left, so a small
// zip cannot expand past the shared budget.
func TestImportHARMergeZipsShareTheUnzipBudget(t *testing.T) {
	capture := harMergeCapture("2026-12-19T10:00:01Z", "/a", "")
	archive := zipFiles(t, map[string][]byte{"a.har": capture, "filler.bin": bytes.Repeat([]byte{0}, 64<<10)}, "a.har", "filler.bin")
	if _, _, err := unwrapHARArchiveWithin(archive, false, 32<<10); err == nil {
		t.Fatal("an archive expanding past its budget was unzipped")
	}
	if data, _, err := unwrapHARArchiveWithin(archive, false, 1<<20); err != nil || !bytes.Equal(data, capture) {
		t.Fatalf("archive within its budget: err=%v", err)
	}
	merged := decodeHARMerge(t, postHARMerge(t, "/api/v1/scripts/import/har", nil,
		harMergePart{"file", "a.zip", archive},
		harMergePart{"file", "b.har", harMergeCapture("2026-12-19T10:00:02Z", "/b", "")}))
	if len(merged.Script.Actions) != 2 {
		t.Fatalf("zip + har merge = %d actions, want 2", len(merged.Script.Actions))
	}
}

func TestImportHARMergeNotesAComparisonDuplicatingAMergedFile(t *testing.T) {
	first := harMergeCapture("2026-12-19T10:00:01Z", "/a", "")
	second := harMergeCapture("2026-12-19T10:00:02Z", "/b", "")
	response := postHARMerge(t, "/api/v1/scripts/import/har", nil,
		harMergePart{"file", "a.har", first},
		harMergePart{"file", "b.har", second},
		harMergePart{"secondary_file", "copy.har", second})
	decodeHARMerge(t, response)
	if !strings.Contains(response.Body.String(), duplicateComparisonHARCode) {
		t.Fatalf("comparison identical to a merged file was not noted: %s", response.Body.String())
	}
}
