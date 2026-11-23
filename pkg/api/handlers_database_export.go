package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// The database browser's CSV export writes the open table, with its filter and
// order, as the browser shows it: redacted and binary cells as markers with
// their size, visible values up to storage.BrowseDetailCellChars. The whole
// file is built in memory under a byte cap before anything is sent, so a cap,
// a timeout or a failed audit is a clean status code, never a partial file.

const (
	auditActionDatabaseExport = "system.database.export"
	// databaseExportTimeout bounds the whole export, under the server's 60 s
	// write timeout. Each page also gets databaseBrowseTimeout.
	databaseExportTimeout  = 45 * time.Second
	databaseExportPageSize = storage.BrowseMaxPageSize
	// Once the file is built and audited, sending it gets its own write
	// deadline: a base grace plus a second per databaseExportSendRate bytes,
	// so a slow link is not cut off by the server-wide write timeout.
	databaseExportSendGrace = 30 * time.Second
	databaseExportSendRate  = 256 << 10
)

// The caps are variables so tests can lower them.
var (
	databaseExportMaxRows        = 50000
	databaseExportMaxBytes int64 = 15 << 20
)

type databaseExportFailure struct {
	status  int
	code    string
	message string
	outcome string
	// cause is logged under a reference for a 500; it is never sent.
	cause error
}

func (s *Server) handleExportDatabaseTableCSV(w http.ResponseWriter, r *http.Request) {
	browser, unlock, ok := s.admitDatabaseBrowse(w, r)
	if !ok {
		return
	}
	// The slot is held while the database is read and let go before the
	// audit completes and the file is sent, which may be slow.
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(unlock) }
	defer release()
	query := r.URL.Query()
	descending, ok := parseDatabaseBrowseOrder(w, query.Get("order"))
	if !ok {
		return
	}
	filterColumn, filterValue := strings.TrimSpace(query.Get("filter_column")), query.Get("filter_value")
	if filterColumn == "" && filterValue != "" {
		writeError(w, http.StatusBadRequest, "filter_value needs a filter_column")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), databaseExportTimeout)
	defer cancel()

	// The table and filter column are checked before the audit records intent,
	// so the audit trail names only real tables.
	catalogCtx, cancelCatalog := context.WithTimeout(ctx, databaseBrowseTimeout)
	catalog, err := browser.BrowseCatalog(catalogCtx)
	cancelCatalog()
	if err != nil {
		writeDatabaseBrowseError(w, err)
		return
	}
	table, ok := databaseExportTable(w, catalog, r.PathValue("table"), filterColumn)
	if !ok {
		return
	}

	order := "asc"
	if descending {
		order = "desc"
	}
	// The filter value is never recorded: it can be the very data looked up.
	auditDetails := func(extra map[string]any) map[string]any {
		details := map[string]any{"order": order}
		if filterColumn != "" {
			details["filter_column"] = filterColumn
		}
		for key, value := range extra {
			details[key] = value
		}
		return details
	}
	operationID, err := s.beginRequiredAuditOperation(r, auditActionDatabaseExport, "database_table", table.Name, "", auditDetails(nil))
	if err != nil {
		writeDatabaseExportAuditUnavailable(w, err)
		return
	}
	complete := func(status, outcome string, rows int, size int64) error {
		return s.completeRequiredAuditOperation(r, operationID, auditActionDatabaseExport, status, outcome, "database_table", table.Name, "",
			auditDetails(map[string]any{"row_count": rows, "bytes": size}))
	}

	body, rows, written, failure := s.buildDatabaseExport(ctx, r.Context(), browser, table, storage.BrowseRowsQuery{
		Table: table.Name, Limit: databaseExportPageSize, FilterColumn: filterColumn, FilterValue: filterValue,
		Descending: descending, CellChars: storage.BrowseDetailCellChars,
	})
	release()
	if failure != nil {
		auditErr := complete("failed", failure.outcome, rows, written)
		if failure.outcome == "client_canceled" {
			return
		}
		if auditErr != nil {
			writeDatabaseExportAuditUnavailable(w, auditErr)
			return
		}
		response := map[string]string{"error": failure.message, "code": failure.code}
		if failure.status >= http.StatusInternalServerError {
			cause := failure.message
			if failure.cause != nil {
				cause += ": " + failure.cause.Error()
			}
			response["ref"] = logServerErrorDetail(w, failure.status, "database export: "+cause)
		}
		writeJSON(w, failure.status, response)
		return
	}
	if err := complete("success", "exported", rows, int64(len(body))); err != nil {
		writeDatabaseExportAuditUnavailable(w, err)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(databaseExportSendGrace + time.Duration(len(body)/databaseExportSendRate)*time.Second))
	header := w.Header()
	header.Set("Content-Type", "text/csv; charset=utf-8")
	header.Set("Content-Disposition", `attachment; filename="`+databaseExportFilename(table.Name, time.Now().UTC())+`"`)
	header.Set("Content-Length", strconv.Itoa(len(body)))
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-APEXLoad-Data-Sensitivity", "redacted")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// databaseExportTable finds the table to export and checks the filter column;
// false means it answered.
func databaseExportTable(w http.ResponseWriter, catalog storage.BrowseCatalog, name, filterColumn string) (storage.BrowseTable, bool) {
	name = strings.TrimSpace(name)
	for _, table := range catalog.Tables {
		if table.Name != name {
			continue
		}
		if filterColumn == "" {
			return table, true
		}
		for _, column := range table.Columns {
			if column.Name != filterColumn {
				continue
			}
			if !column.Filterable {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("%s.%s cannot be filtered; filter on an indexed text or integer column", table.Name, filterColumn))
				return storage.BrowseTable{}, false
			}
			return table, true
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("%s has no column %q", table.Name, filterColumn))
		return storage.BrowseTable{}, false
	}
	writeError(w, http.StatusNotFound, "no such table")
	return storage.BrowseTable{}, false
}

// buildDatabaseExport reads the view page by page into a size-capped buffer.
// requestCtx is the client's request; ctx adds the export deadline to it. It
// returns the file, or on failure no file, with the rows and bytes written.
func (s *Server) buildDatabaseExport(ctx, requestCtx context.Context, browser storage.TableBrowser, table storage.BrowseTable, query storage.BrowseRowsQuery) ([]byte, int, int64, *databaseExportFailure) {
	maxRows := databaseExportMaxRows
	rowCap := databaseExportFailure{
		status: http.StatusRequestEntityTooLarge, code: "database_export_too_many_rows", outcome: "too_many_rows",
		message: fmt.Sprintf("the export has more than %s rows; filter the table to narrow it", formatThousands(maxRows)),
	}
	if table.Paging == "offset" && storage.BrowseMaxOffset < maxRows {
		// Offset paging stops where the browser stops.
		maxRows = storage.BrowseMaxOffset
		rowCap.message = fmt.Sprintf("this table is paged by position, which stops after %s rows; filter the table to narrow it", formatThousands(maxRows))
	}
	byteCap := &databaseExportFailure{
		status: http.StatusRequestEntityTooLarge, code: "database_export_too_large", outcome: "too_large",
		message: fmt.Sprintf("the export is larger than %d MiB; filter the table to narrow it", databaseExportMaxBytes>>20),
	}
	var buffer bytes.Buffer
	limited := &csvByteLimitWriter{dst: &buffer, max: databaseExportMaxBytes}
	writer := csv.NewWriter(limited)
	flush := func() *databaseExportFailure {
		writer.Flush()
		if err := writer.Error(); err != nil {
			if errors.Is(err, errCSVByteLimit) {
				return byteCap
			}
			return &databaseExportFailure{status: http.StatusInternalServerError, code: "database_export_failed", outcome: "failed", message: "the export could not be written", cause: err}
		}
		return nil
	}
	rows, header := 0, false
	for {
		if failure := databaseExportContextFailure(ctx, requestCtx); failure != nil {
			return nil, rows, limited.written, failure
		}
		// The page may hold no more value bytes than the file still has room
		// for: every value is written at least in full.
		query.MaxBytes = max(databaseExportMaxBytes-limited.written, 1)
		pageCtx, cancelPage := context.WithTimeout(ctx, databaseBrowseTimeout)
		page, err := browser.BrowseTableRows(pageCtx, query)
		cancelPage()
		if err != nil {
			return nil, rows, limited.written, databaseExportReadFailure(ctx, requestCtx, err, byteCap)
		}
		if !header {
			header = true
			if err := writer.Write(spreadsheetSafeCSVRow(page.Columns)); err != nil {
				return nil, rows, limited.written, byteCap
			}
		}
		record := make([]string, len(page.Columns))
		for _, row := range page.Rows {
			if rows >= maxRows {
				return nil, rows, limited.written, &rowCap
			}
			for index := range record {
				cell := storage.BrowseCell{Null: true}
				if index < len(row.Cells) {
					cell = row.Cells[index]
				}
				record[index] = spreadsheetSafeCSVCell(databaseExportCell(cell))
			}
			if err := writer.Write(record); err != nil {
				return nil, rows, limited.written, byteCap
			}
			rows++
		}
		if failure := flush(); failure != nil {
			return nil, rows, limited.written, failure
		}
		if !page.HasMore || page.NextCursor == "" {
			break
		}
		if rows >= maxRows {
			return nil, rows, limited.written, &rowCap
		}
		query.Cursor = page.NextCursor
	}
	return buffer.Bytes(), rows, limited.written, nil
}

// databaseExportCell is the CSV text of one cell. NULL is an empty cell.
func databaseExportCell(cell storage.BrowseCell) string {
	switch {
	case cell.Null:
		return ""
	case cell.Redacted:
		return fmt.Sprintf("[hidden · %d B]", cell.Bytes)
	case cell.Binary:
		return fmt.Sprintf("[binary · %d B]", cell.Bytes)
	}
	value := ""
	if cell.Value != nil {
		value = *cell.Value
	}
	if cell.Truncated {
		value += fmt.Sprintf("…[cut at %s characters of %d B]", formatThousands(storage.BrowseDetailCellChars), cell.Bytes)
	}
	return value
}

// databaseExportContextFailure reports a cancelled request or a spent export
// deadline.
func databaseExportContextFailure(ctx, requestCtx context.Context) *databaseExportFailure {
	switch {
	case requestCtx.Err() != nil:
		return &databaseExportFailure{outcome: "client_canceled"}
	case ctx.Err() != nil:
		return &databaseExportFailure{
			status: http.StatusServiceUnavailable, code: "database_export_timeout", outcome: "timeout",
			message: "the export took longer than " + databaseExportTimeout.String() + " and was stopped; filter the table to narrow it",
		}
	}
	return nil
}

func databaseExportReadFailure(ctx, requestCtx context.Context, err error, byteCap *databaseExportFailure) *databaseExportFailure {
	if failure := databaseExportContextFailure(ctx, requestCtx); failure != nil {
		return failure
	}
	switch {
	case errors.Is(err, storage.ErrBrowseTooLarge):
		return byteCap
	case errors.Is(err, storage.ErrBrowseTimeout):
		return &databaseExportFailure{
			status: http.StatusServiceUnavailable, code: "database_browse_timeout", outcome: "timeout",
			message: "a page of the export took longer than " + databaseBrowseTimeout.String() + " and was stopped; filter the table to narrow it",
		}
	case errors.Is(err, storage.ErrBrowseInvalidQuery):
		return &databaseExportFailure{status: http.StatusBadRequest, code: "database_export_invalid", outcome: "invalid_query", message: scrubClientErrorMessage(err.Error())}
	case errors.Is(err, storage.ErrBrowseUnknownTable):
		return &databaseExportFailure{status: http.StatusNotFound, code: "database_export_invalid", outcome: "invalid_query", message: "no such table"}
	}
	return &databaseExportFailure{status: http.StatusInternalServerError, code: "database_export_failed", outcome: "failed", message: "the export could not be read", cause: err}
}

func writeDatabaseExportAuditUnavailable(w http.ResponseWriter, err error) {
	logServerErrorDetail(w, http.StatusServiceUnavailable, "database export audit: "+err.Error())
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{
		"error": "the audit trail is unavailable, so nothing was exported",
		"code":  "database_export_audit_unavailable",
	})
}

// databaseExportFilename is apexload-<table>-<UTC date>.csv, keeping only
// letters, digits, '-' and '_' of the table name.
func databaseExportFilename(table string, now time.Time) string {
	var name strings.Builder
	for _, char := range table {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9', char == '-', char == '_':
			name.WriteRune(char)
		}
	}
	if name.Len() == 0 {
		name.WriteString("table")
	}
	return "apexload-" + name.String() + "-" + now.UTC().Format("2006-01-02") + ".csv"
}

func formatThousands(value int) string {
	digits := strconv.Itoa(value)
	var out strings.Builder
	for index, digit := range digits {
		if index > 0 && (len(digits)-index)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(digit)
	}
	return out.String()
}
