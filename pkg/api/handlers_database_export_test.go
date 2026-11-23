package api

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/storage"
)

// newDatabaseExportTestServer seeds rows the export must show, mark or guard:
// a formula-like name, a value longer than the cell cap, a NULL and the
// project secret newDatabaseBrowserTestServer stores.
func newDatabaseExportTestServer(t *testing.T) (*Server, *storage.SQLiteStore) {
	t.Helper()
	server, store, _ := newDatabaseExportTestServerAt(t)
	return server, store
}

// newDatabaseExportTestServerAt also returns the database path, for seeding
// rows the store has no method for.
func newDatabaseExportTestServerAt(t *testing.T) (*Server, *storage.SQLiteStore, string) {
	t.Helper()
	t.Setenv(config.EnvDatabaseBrowserEnabled, "true")
	path := filepath.Join(t.TempDir(), "export.db")
	store, err := storage.NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Now().UTC()
	if err := store.SaveProjectSecretCipher(&storage.ProjectSecretCipher{
		ProjectID: storage.DefaultProjectID, SecretName: "DB_PASSWORD", Provider: "local",
		Ciphertext: "CIPHER-must-not-leak", WrappedKeyJSON: `{"wrapped":"KEY-must-not-leak"}`,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, row := range []struct {
		id, name    string
		description any
	}{
		{"export-a", "=HYPERLINK(\"http://evil\")", "plain"},
		{"export-b", "Long", strings.Repeat("y", storage.BrowseDetailCellChars+10)},
		{"export-c", "Null description", nil},
	} {
		if _, err := raw.Exec(`INSERT INTO domains (id, name, description, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
			row.id, row.name, row.description, now, now); err != nil {
			t.Fatal(err)
		}
	}
	return &Server{store: store}, store, path
}

func exportDatabaseTable(server *Server, path string) *httpResponse {
	response := serveDatabaseBrowser(server, databaseBrowserRequest(path, databaseBrowserAdmin()))
	return &httpResponse{code: response.Code, header: response.Header(), body: response.Body.String()}
}

type httpResponse struct {
	code   int
	header http.Header
	body   string
}

func readExportCSV(t *testing.T, body string) (header []string, rows map[string][]string) {
	t.Helper()
	records, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil || len(records) == 0 {
		t.Fatalf("export is not CSV: %v %.300q", err, body)
	}
	rows = map[string][]string{}
	for _, record := range records[1:] {
		rows[record[0]] = record
	}
	return records[0], rows
}

func TestDatabaseExportWritesTheRedactedView(t *testing.T) {
	server, store := newDatabaseExportTestServer(t)
	response := exportDatabaseTable(server, "/api/v1/system/database/tables/domains/export.csv")
	if response.code != http.StatusOK {
		t.Fatalf("export = %d %s", response.code, response.body)
	}
	for name, want := range map[string]string{
		"Content-Type":                "text/csv; charset=utf-8",
		"Cache-Control":               "no-store",
		"X-Content-Type-Options":      "nosniff",
		"X-APEXLoad-Data-Sensitivity": "redacted",
		"Content-Disposition":         `attachment; filename="apexload-domains-` + time.Now().UTC().Format("2006-01-02") + `.csv"`,
	} {
		if got := response.header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	header, rows := readExportCSV(t, response.body)
	if strings.Join(header, ",") != "id,name,description,created_at,updated_at" {
		t.Fatalf("header = %v", header)
	}
	if got := rows["export-a"]; got[1] != `'=HYPERLINK("http://evil")` || got[2] != "plain" {
		t.Errorf("formula row = %q", got)
	}
	long := rows["export-b"][2]
	wantSuffix := fmt.Sprintf("…[cut at 262,144 characters of %d B]", storage.BrowseDetailCellChars+10)
	if !strings.HasSuffix(long, wantSuffix) || len(long) != storage.BrowseDetailCellChars+len(wantSuffix) {
		t.Errorf("long cell = %d bytes ending %q", len(long), long[max(len(long)-40, 0):])
	}
	if got := rows["export-c"][2]; got != "" {
		t.Errorf("NULL cell = %q", got)
	}

	// Redacted cells are markers with their size; the secret never appears.
	secrets := exportDatabaseTable(server, "/api/v1/system/database/tables/project_secrets/export.csv?filter_column=project_id&filter_value="+storage.DefaultProjectID+"&order=desc")
	if secrets.code != http.StatusOK || strings.Contains(secrets.body, "must-not-leak") {
		t.Fatalf("secrets export = %d %s", secrets.code, secrets.body)
	}
	secretHeader, secretRows := readExportCSV(t, secrets.body)
	cipher := secretRows[storage.DefaultProjectID][indexOfString(secretHeader, "ciphertext")]
	if cipher != fmt.Sprintf("[hidden · %d B]", len("CIPHER-must-not-leak")) || len(secretRows) != 1 {
		t.Errorf("ciphertext cell = %q, rows %d", cipher, len(secretRows))
	}

	// Each export is audited as a begun and a completed operation, without
	// the filter value.
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: auditActionDatabaseExport, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 {
		t.Fatalf("export audit events = %d, want a pending and a success event per export", len(events))
	}
	completed := 0
	for _, event := range events {
		if event.ResourceType != "database_table" || event.ActorSubject != "admin@example.test" {
			t.Errorf("audit event = %+v", event)
		}
		encoded, _ := json.Marshal(event.Details)
		if strings.Contains(string(encoded), storage.DefaultProjectID) {
			t.Errorf("audit details record the filter value: %s", encoded)
		}
		if event.Status == "success" {
			completed++
			if event.ResourceID == "project_secrets" && (event.Details["filter_column"] != "project_id" || event.Details["order"] != "desc" ||
				fmt.Sprint(event.Details["row_count"]) != "1" || fmt.Sprint(event.Details["bytes"]) != fmt.Sprint(len(secrets.body))) {
				t.Errorf("project_secrets export audit details = %s", encoded)
			}
		}
	}
	if completed != 2 {
		t.Errorf("completed export events = %d", completed)
	}
}

func indexOfString(values []string, want string) int {
	for index, value := range values {
		if value == want {
			return index
		}
	}
	return -1
}

func TestDatabaseExportPagesThroughTheTable(t *testing.T) {
	server, _, path := newDatabaseExportTestServerAt(t)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := raw.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	// More than two 200-row pages of a key-paged table and of an offset-paged
	// one (its primary key is a token hash, which is hidden).
	exec(`INSERT INTO users (id, subject, email, created_at, updated_at) VALUES ('export-user', 'export@example.test', 'export@example.test', ?, ?)`, now, now)
	const seeded = 450
	for index := range seeded {
		exec(`INSERT INTO domains (id, name, description, created_at, updated_at) VALUES (?, ?, '', ?, ?)`, fmt.Sprintf("page-%04d", index), "Paged", now, now)
		exec(`INSERT INTO local_auth_sessions (token_hash, user_id, session_epoch, created_at, expires_at) VALUES (?, 'export-user', 0, ?, ?)`,
			fmt.Sprintf("session-token-hash-%04d", index), now, now.Add(time.Hour))
		exec(`INSERT INTO github_app_installations (installation_id, created_at, updated_at) VALUES (?, ?, ?)`, (index+1)*3, now, now)
	}
	for _, tc := range []struct{ table, prefix string }{{"domains", "page-"}, {"local_auth_sessions", ""}} {
		response := exportDatabaseTable(server, "/api/v1/system/database/tables/"+tc.table+"/export.csv")
		if response.code != http.StatusOK || strings.Contains(response.body, "session-token-hash") {
			t.Fatalf("%s export = %d %.300s", tc.table, response.code, response.body)
		}
		var records [][]string
		records, err = csv.NewReader(strings.NewReader(response.body)).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		if tc.prefix == "" {
			if len(records)-1 != seeded {
				t.Errorf("%s exported %d rows, want %d", tc.table, len(records)-1, seeded)
			}
			continue
		}
		seen := map[string]int{}
		for _, record := range records[1:] {
			if strings.HasPrefix(record[0], tc.prefix) {
				seen[record[0]]++
			}
		}
		for index := range seeded {
			if id := fmt.Sprintf("page-%04d", index); seen[id] != 1 {
				t.Fatalf("%s row %s exported %d times", tc.table, id, seen[id])
			}
		}
	}
	// Descending integer keys arrive once each, in order.
	response := exportDatabaseTable(server, "/api/v1/system/database/tables/github_app_installations/export.csv?order=desc")
	var records [][]string
	records, err = csv.NewReader(strings.NewReader(response.body)).ReadAll()
	if err != nil || response.code != http.StatusOK || len(records) != seeded+1 {
		t.Fatalf("github_app_installations export = %d, %d records, %v", response.code, len(records), err)
	}
	for index, record := range records[1:] {
		if want := fmt.Sprint((seeded - index) * 3); record[0] != want {
			t.Fatalf("row %d installation_id = %s, want %s", index, record[0], want)
		}
	}
}

func TestDatabaseExportCapsAnswer413WithNoFile(t *testing.T) {
	server, store := newDatabaseExportTestServer(t)
	for name, tc := range map[string]struct {
		rows  int
		bytes int64
		path  string
		code  string
	}{
		"rows":                         {rows: 2, bytes: 15 << 20, path: "/api/v1/system/database/tables/domains/export.csv", code: "database_export_too_many_rows"},
		"bytes":                        {rows: 50000, bytes: 100 << 10, path: "/api/v1/system/database/tables/domains/export.csv", code: "database_export_too_large"},
		"a small view under a low cap": {rows: 50000, bytes: 1 << 10, path: "/api/v1/system/database/tables/domains/export.csv?filter_column=id&filter_value=export-a", code: ""},
	} {
		t.Run(name, func(t *testing.T) {
			restoreRows, restoreBytes := databaseExportMaxRows, databaseExportMaxBytes
			databaseExportMaxRows, databaseExportMaxBytes = tc.rows, tc.bytes
			t.Cleanup(func() { databaseExportMaxRows, databaseExportMaxBytes = restoreRows, restoreBytes })
			response := exportDatabaseTable(server, tc.path)
			if tc.code == "" {
				if response.code != http.StatusOK {
					t.Fatalf("small filtered export = %d %s", response.code, response.body)
				}
				return
			}
			if response.code != http.StatusRequestEntityTooLarge || response.header.Get("Content-Disposition") != "" ||
				!strings.Contains(response.body, `"code":"`+tc.code+`"`) || !strings.Contains(response.body, "filter the table to narrow it") ||
				strings.Contains(response.body, "export-a") {
				t.Fatalf("capped export = %d %v %s", response.code, response.header, response.body)
			}
		})
	}
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: auditActionDatabaseExport, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	outcomes := map[string]int{}
	for _, event := range events {
		outcomes[event.Status+"/"+fmt.Sprint(event.Details["outcome"])]++
	}
	if outcomes["failed/too_many_rows"] != 1 || outcomes["failed/too_large"] != 1 || outcomes["success/exported"] != 1 {
		t.Errorf("export audit outcomes = %v", outcomes)
	}
}

func TestDatabaseExportOffsetTablesStopAtTheBrowserCap(t *testing.T) {
	// local_auth_sessions pages by offset; with the row cap above the offset
	// cap, the offset cap applies.
	server, _ := newDatabaseExportTestServer(t)
	table := storage.BrowseTable{Name: "local_auth_sessions", Paging: "offset"}
	restore := databaseExportMaxRows
	databaseExportMaxRows = storage.BrowseMaxOffset + 1
	t.Cleanup(func() { databaseExportMaxRows = restore })
	browser := &countingExportBrowser{rows: storage.BrowseMaxOffset + 5}
	_, rows, _, got := server.buildDatabaseExport(t.Context(), t.Context(), browser, table, storage.BrowseRowsQuery{Table: table.Name, Limit: databaseExportPageSize})
	if got == nil || got.status != http.StatusRequestEntityTooLarge || !strings.Contains(got.message, "paged by position") || rows != storage.BrowseMaxOffset {
		t.Fatalf("offset export failure = %+v after %d rows", got, rows)
	}
	browser.rows = storage.BrowseMaxOffset
	if _, rows, _, got := server.buildDatabaseExport(t.Context(), t.Context(), browser, table, storage.BrowseRowsQuery{Table: table.Name, Limit: databaseExportPageSize}); got != nil || rows != storage.BrowseMaxOffset {
		t.Fatalf("export of exactly the offset cap = %+v, %d rows", got, rows)
	}
}

// countingExportBrowser serves rows numbered 0..rows-1 in pages.
type countingExportBrowser struct{ rows int }

func (b *countingExportBrowser) BrowseCatalog(context.Context) (storage.BrowseCatalog, error) {
	return storage.BrowseCatalog{}, nil
}

func (b *countingExportBrowser) BrowseTableRow(context.Context, string, string) (storage.BrowseRowDetail, error) {
	return storage.BrowseRowDetail{}, storage.ErrBrowseRowNotFound
}

func (b *countingExportBrowser) BrowseTableRows(_ context.Context, query storage.BrowseRowsQuery) (storage.BrowseRowsPage, error) {
	start := 0
	if query.Cursor != "" {
		start, _ = strconv.Atoi(query.Cursor)
	}
	page := storage.BrowseRowsPage{Table: query.Table, Columns: []string{"n"}}
	for index := start; index < b.rows && index < start+query.Limit; index++ {
		value := fmt.Sprint(index)
		page.Rows = append(page.Rows, storage.BrowseRow{Key: value, Cells: []storage.BrowseCell{{Value: &value}}})
	}
	if next := start + len(page.Rows); next < b.rows {
		page.HasMore, page.NextCursor = true, fmt.Sprint(next)
	}
	return page, nil
}

func TestDatabaseExportFailsClosedWithoutAudit(t *testing.T) {
	_, store := newDatabaseExportTestServer(t)
	failing := &failingAuditBrowseStore{SQLiteStore: store, fail: true}
	server := &Server{store: failing}
	path := "/api/v1/system/database/tables/project_secrets/export.csv"
	response := exportDatabaseTable(server, path)
	if response.code != http.StatusServiceUnavailable || strings.Contains(response.body, "DB_PASSWORD") ||
		!strings.Contains(response.body, "database_export_audit_unavailable") || response.header.Get("Content-Disposition") != "" {
		t.Fatalf("export with a failing audit = %d %s", response.code, response.body)
	}
	// The intent is recorded but the completion cannot be: still no file.
	completion := &completionFailingAuditStore{SQLiteStore: store}
	server = &Server{store: completion}
	response = exportDatabaseTable(server, path)
	if response.code != http.StatusServiceUnavailable || strings.Contains(response.body, "DB_PASSWORD") || completion.saved != 1 {
		t.Fatalf("export with a failing completion audit = %d %s (saved %d)", response.code, response.body, completion.saved)
	}
}

func TestDatabaseExportCapWithAFailedCompletionAuditIs503(t *testing.T) {
	_, store := newDatabaseExportTestServer(t)
	restore := databaseExportMaxRows
	databaseExportMaxRows = 1
	t.Cleanup(func() { databaseExportMaxRows = restore })
	completion := &completionFailingAuditStore{SQLiteStore: store}
	response := exportDatabaseTable(&Server{store: completion}, "/api/v1/system/database/tables/domains/export.csv")
	if response.code != http.StatusServiceUnavailable || !strings.Contains(response.body, "database_export_audit_unavailable") {
		t.Fatalf("capped export with a failing completion audit = %d %s", response.code, response.body)
	}
}

// completionFailingAuditStore stores the first audit event and fails the rest.
type completionFailingAuditStore struct {
	*storage.SQLiteStore
	saved int
}

func (s *completionFailingAuditStore) SaveAuditEvent(event *storage.AuditEvent) error {
	if s.saved > 0 {
		return fmt.Errorf("audit store down")
	}
	s.saved++
	return s.SQLiteStore.SaveAuditEvent(event)
}

func TestDatabaseExportGuards(t *testing.T) {
	server, store := newDatabaseExportTestServer(t)
	account := authResolution{ServiceAccount: &AuthenticatedServiceAccount{ID: "svc", Name: "CI", Scopes: []string{"*"}}}
	if response := serveDatabaseBrowser(server, databaseBrowserRequest("/api/v1/system/database/tables/domains/export.csv", account)); response.Code != http.StatusForbidden {
		t.Errorf("service account export = %d", response.Code)
	}
	for path, want := range map[string]int{
		"/api/v1/system/database/tables/nope/export.csv":                                                   http.StatusNotFound,
		"/api/v1/system/database/tables/domains/export.csv?order=sideways":                                 http.StatusBadRequest,
		"/api/v1/system/database/tables/domains/export.csv?filter_value=x":                                 http.StatusBadRequest,
		"/api/v1/system/database/tables/domains/export.csv?filter_column=description":                      http.StatusBadRequest,
		"/api/v1/system/database/tables/domains/export.csv?filter_column=nope&filter_value=x":              http.StatusBadRequest,
		"/api/v1/system/database/tables/schema_migrations/export.csv?filter_column=version&filter_value=x": http.StatusBadRequest,
	} {
		if response := exportDatabaseTable(server, path); response.code != want {
			t.Errorf("%s = %d %s, want %d", path, response.code, response.body, want)
		}
	}
	server.databaseBrowse.Lock()
	busy := exportDatabaseTable(server, "/api/v1/system/database/tables/domains/export.csv")
	server.databaseBrowse.Unlock()
	if busy.code != http.StatusTooManyRequests {
		t.Errorf("busy export = %d", busy.code)
	}
	t.Setenv(config.EnvDatabaseBrowserEnabled, "false")
	if response := exportDatabaseTable(server, "/api/v1/system/database/tables/domains/export.csv"); response.code != http.StatusNotFound {
		t.Errorf("export while disabled = %d", response.code)
	}
	// Requests refused before reading record nothing; the bad integer filter
	// is refused by the read, after the audit recorded intent.
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: auditActionDatabaseExport, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].ResourceID != "schema_migrations" {
		t.Errorf("guard audit events = %d %+v", len(events), events)
	}
}

func TestDatabaseExportFilename(t *testing.T) {
	day := time.Date(2026, 11, 20, 23, 30, 0, 0, time.FixedZone("x", -5*3600))
	for table, want := range map[string]string{
		"domains":         "apexload-domains-2026-11-21.csv",
		`bad"; name/..\x`: "apexload-badnamex-2026-11-21.csv",
		"":                "apexload-table-2026-11-21.csv",
	} {
		if got := databaseExportFilename(table, day); got != want {
			t.Errorf("databaseExportFilename(%q) = %q, want %q", table, got, want)
		}
	}
	if got := formatThousands(50000); got != "50,000" {
		t.Errorf("formatThousands = %q", got)
	}
}

func TestDatabaseExportStopsAtTheWriterCapAndTheDeadline(t *testing.T) {
	server := &Server{}
	table := storage.BrowseTable{Name: "numbers", Paging: "key"}
	query := storage.BrowseRowsQuery{Table: table.Name, Limit: databaseExportPageSize}
	restore := databaseExportMaxBytes
	databaseExportMaxBytes = 1 << 10
	t.Cleanup(func() { databaseExportMaxBytes = restore })
	// Many short values: each page fits its value budget, the file does not.
	_, rows, written, got := server.buildDatabaseExport(t.Context(), t.Context(), &countingExportBrowser{rows: 1000}, table, query)
	if got == nil || got.code != "database_export_too_large" || rows == 0 || written == 0 || written > 1<<10 {
		t.Fatalf("writer cap failure = %+v after %d rows, %d bytes", got, rows, written)
	}
	databaseExportMaxBytes = restore
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if _, _, _, got := server.buildDatabaseExport(expired, t.Context(), &countingExportBrowser{rows: 10}, table, query); got == nil || got.status != http.StatusServiceUnavailable || got.outcome != "timeout" {
		t.Fatalf("expired export = %+v", got)
	}
	// An unexpected read error keeps its cause for the server log.
	if _, _, _, got := server.buildDatabaseExport(t.Context(), t.Context(), &failingExportBrowser{}, table, query); got == nil || got.status != http.StatusInternalServerError || got.cause == nil || strings.Contains(got.message, "boom") {
		t.Fatalf("read error failure = %+v", got)
	}
	gone, leave := context.WithCancel(t.Context())
	leave()
	if _, _, _, got := server.buildDatabaseExport(gone, gone, &countingExportBrowser{rows: 10}, table, query); got == nil || got.outcome != "client_canceled" {
		t.Fatalf("cancelled export = %+v", got)
	}
}

type failingExportBrowser struct{ countingExportBrowser }

func (*failingExportBrowser) BrowseTableRows(context.Context, storage.BrowseRowsQuery) (storage.BrowseRowsPage, error) {
	return storage.BrowseRowsPage{}, fmt.Errorf("driver: boom")
}
