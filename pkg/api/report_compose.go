package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

// Compose route limits (see the cap table in report_compose_snapshot.go).
const (
	// reportComposeMaxBodyBytes is the request body cap (§1.5).
	reportComposeMaxBodyBytes = 8 << 20
	// reportComposeMaxHTMLBytes bounds the rendered HTML before it is
	// converted to Word or printed to PDF.
	reportComposeMaxHTMLBytes = 48 << 20
	// reportComposeMaxInFlight is how many compose requests one controller
	// renders at once; more are refused with 429.
	reportComposeMaxInFlight = 2
	// reportComposeRetryAfterSeconds is the Retry-After of that 429.
	reportComposeRetryAfterSeconds = 5
)

// reportComposeSlots holds one token per compose request in flight.
var reportComposeSlots = make(chan struct{}, reportComposeMaxInFlight)

// reportComposeActors holds the request identities with a compose in
// flight: one per actor, so one user cannot take both controller slots.
var reportComposeActors = struct {
	sync.Mutex
	busy map[string]bool
}{busy: map[string]bool{}}

// acquireComposeActor reserves the actor's one compose; release frees it.
func acquireComposeActor(actor string) (release func(), ok bool) {
	reportComposeActors.Lock()
	defer reportComposeActors.Unlock()
	if reportComposeActors.busy[actor] {
		return nil, false
	}
	reportComposeActors.busy[actor] = true
	return func() {
		reportComposeActors.Lock()
		delete(reportComposeActors.busy, actor)
		reportComposeActors.Unlock()
	}, true
}

// reportComposePDFRenderer prints the composed HTML through Chromium; a seam
// so tests can disable Chromium. It receives the HTML the handler already
// rendered and bounded.
var reportComposePDFRenderer = renderReportHTMLDocumentToPDF

// errComposeOutputTooLarge stops a document writer at the response cap.
var errComposeOutputTooLarge = errors.New("the composed report exceeds the 64 MiB response limit")

// composeLimitWriter is a buffer that refuses to grow past limit, so an
// oversized document is stopped while it is written, not after.
type composeLimitWriter struct {
	buf   bytes.Buffer
	limit int
}

func (w *composeLimitWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.limit {
		return 0, errComposeOutputTooLarge
	}
	return w.buf.Write(p)
}

// reportComposeContentSecurityPolicy confines a composed HTML document if a
// reader opens it from the controller: no script, no network, images only
// from data: URIs, inline styles only.
const reportComposeContentSecurityPolicy = "default-src 'none'; img-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; sandbox"

// handleComposeTestReport renders a report definition plus browser block
// snapshots into an HTML, PDF or Word document (export track EX2.4). It
// builds the report exactly as the GET report routes do (archive lease,
// report cache, audit integrity, population, comparison_id, profile
// enrichment, annotations for the base profile) and persists nothing from
// the request.
func (s *Server) handleComposeTestReport(w http.ResponseWriter, r *http.Request) {
	extendArtifactWriteDeadline(w)
	format := queryFormat(r)
	if format == "" {
		format = "html"
	}
	switch format {
	case "html", "light_html", "pdf", "docx", "pptx":
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("format %q is not html, light_html, pdf, docx or pptx", truncateComposeText(format)))
		return
	}
	// The body is read (bounded by the route's 8 MiB cap) before a slot is
	// taken, so a client that trickles its body cannot hold one.
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "invalid request body: empty body")
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds the configured size limit")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	// Decoding, figure checks and rendering are the expensive part: one
	// compose per actor, and at most reportComposeMaxInFlight per controller.
	_, actorSubject, actorDisplay := s.resolveAuditActor(r)
	releaseActor, ok := acquireComposeActor(actorSubject)
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(reportComposeRetryAfterSeconds))
		writeError(w, http.StatusTooManyRequests, "you already have a report being composed; retry when it finishes")
		return
	}
	defer releaseActor()
	select {
	case reportComposeSlots <- struct{}{}:
		defer func() { <-reportComposeSlots }()
	default:
		w.Header().Set("Retry-After", strconv.Itoa(reportComposeRetryAfterSeconds))
		writeError(w, http.StatusTooManyRequests, "the controller is composing other reports; retry shortly")
		return
	}
	var request ComposeRequest
	if err := decodeComposeRequest(raw, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	// The server's receive time, not the browser's capture time, is what the
	// document states.
	receivedAt := reportGeneratedAt()
	location, err := composeTimeZone(request.TimeZone)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	definition, status, err := s.resolveComposeDefinitionForRun(r, request.Definition)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	snapshots, err := validateBlockSnapshots(definition, request.Snapshots)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid snapshot: "+err.Error())
		return
	}
	provenance := composeProvenance{Actor: composeActorName(actorDisplay, actorSubject), ReceivedAt: receivedAt, Location: location}
	profile, err := reportProfileForComposition(definition, buildCapturedBlocks(definition, snapshots, provenance))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if format != "html" && format != "light_html" && !runArchiveReportProfileSupportsFormat(profile, reportDocumentFormat(format)) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("report profile %q does not support %s export", profile.ID, format))
		return
	}
	selectedPopulation, ok := parseOptionalReportPopulation(w, r)
	if !ok {
		return
	}
	intervalScope, scopeErr := parseArchiveIntervalScopeQuery(r.URL.Query())
	if scopeErr != "" {
		writeError(w, http.StatusBadRequest, scopeErr)
		return
	}

	record, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build archive report: "+err.Error())
		return
	}
	if intervalScope.active() {
		report, err = buildScopedRunArchiveReport(r.Context(), record, report, intervalScope)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to scope archive report: "+err.Error())
			return
		}
	}
	// The audit integrity check keys on the base profile, as on the GET routes.
	if definition.BaseProfile == "audit" {
		report.Integrity = verifyRunArchiveIntegrity(record, report.Manifest)
	}
	// The report is now a memory snapshot. Release before cross-run enrichment
	// so a one-archive budget cannot deadlock on its own baseline/trend read.
	lease.Release()
	if selectedPopulation == "" {
		selectedPopulation = definition.populationFor(report)
	}
	report.SelectedPopulation = selectedPopulation
	// The dashboard-only cards' server sections read their archive series
	// (EX6); a profile that places none reads nothing.
	s.attachReportServerSeries(r.Context(), record, report, profile)
	// A composed export states times in the viewer's zone (EX5.4).
	report.TimeLocation = location
	// It links the device evidence files for a requester who may download
	// them (MP7.1); every other export names them.
	report.DeviceArtifactLinks = s.reportDeviceArtifactLinks(r, record, report)
	if !s.attachSelectedBaselineComparison(w, r, report, r.URL.Query().Get("comparison_id")) {
		return
	}
	s.enrichArchiveReportForResolvedProfile(r.Context(), report, profile)
	testID := r.PathValue("id")
	annotations, err := resolveReportAnnotations(s.store, report, testID, profile.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
		return
	}
	manifest := s.reportTestManifest(testID)
	filename := "apexload-archive-report-" + sanitizeFilename(testID) + "-" + profile.ID

	// The HTML is the source of every format but the deck: it is rendered
	// once and bounded before any conversion; the documents are bounded as
	// they are written. The deck is laid out from the same sections and
	// snapshots (report_pptx.go).
	var htmlReport []byte
	if format != "pptx" && format != "light_html" {
		htmlReport, err = renderRunArchiveHTMLReportForProfile(report, profile, annotations, manifest)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to render report: "+err.Error())
			return
		}
		if len(htmlReport) > reportComposeMaxHTMLBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "the composed report is too large to convert")
			return
		}
	}
	document := &composeLimitWriter{limit: int(maxArchiveReportBatchBytes)}
	contentType := ""
	downloadExt := format
	var writeErr error
	// The deck returns the list it states, so its header needs no second
	// render; the other formats compute it below.
	var notCaptured []string
	deckListed := false
	switch format {
	case "html":
		_, writeErr = document.Write(htmlReport)
		contentType = "text/html; charset=utf-8"
		w.Header().Set("Content-Security-Policy", reportComposeContentSecurityPolicy)
	case "light_html":
		fullReportURL, _ := s.confluenceReportURL(r, testID)
		previewEditable := strings.TrimSpace(r.URL.Query().Get("preview")) == "1"
		lightHTML, lightCSP, renderErr := renderLightDashboardHTML(report, profile, annotations, manifest, lightDashboardRenderOptions{
			Definition:      &definition,
			Snapshots:       snapshots,
			Provenance:      &provenance,
			FullReportURL:   fullReportURL,
			PreviewEditable: previewEditable,
		})
		if renderErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to render light dashboard: "+renderErr.Error())
			return
		}
		if len(lightHTML) > reportComposeMaxHTMLBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "the composed report is too large to convert")
			return
		}
		_, writeErr = document.Write(lightHTML)
		contentType = "text/html; charset=utf-8"
		downloadExt = "html"
		filename = "apexload-light-dashboard-" + sanitizeFilename(testID) + "-" + profile.ID
		w.Header().Set("Content-Security-Policy", lightCSP)
	case "pdf":
		// Prefer printing the composed HTML so the PDF matches it; without
		// Chromium, fall back to the built-in text renderer, which embeds the
		// captured rasters and says so on its first page (open decision 5).
		// Both outputs are built in memory before the 64 MiB check; they are
		// bounded by the inputs: Chromium prints at most 48 MiB of HTML (its
		// load and print each time out), and the text PDF holds the report's
		// lines plus at most 16M pixels of zlib RGB.
		// A client that has gone away frees its slot before the costly step.
		if r.Context().Err() != nil {
			return
		}
		pdfFooter := profile.Label + " Report"
		if unit := profile.headerUnit(); unit != "" {
			pdfFooter = unit + " · " + pdfFooter
		}
		if rendered, err := reportComposePDFRenderer(htmlReport, pdfFooter); err == nil {
			_, writeErr = document.Write(rendered)
		} else {
			if r.Context().Err() != nil {
				return
			}
			slog.Warn("composed report pdf: chromium render unavailable, using built-in renderer", "test", testID, "err", err)
			// The notice concerns captured blocks; a composition without any
			// prints exactly as the GET route's fallback does.
			fallback := profile
			if len(snapshots) > 0 {
				fallback = profile.withFallbackNotice(reportComposeFallbackNotice)
			}
			writeErr = writeRunArchiveReportPDFForProfile(report, document, fallback, annotations, manifest)
		}
		contentType = "application/pdf"
	case "docx":
		writeErr = writeReportDOCXFromHTML(report, document, profile, htmlReport)
		contentType = docxContentType
	case "pptx":
		if r.Context().Err() != nil {
			return
		}
		notCaptured, writeErr = writeReportPPTXNotCaptured(report, document, profile, annotations, manifest)
		deckListed = true
		contentType = pptxContentType
	}
	if errors.Is(writeErr, errComposeOutputTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, writeErr.Error())
		return
	}
	if writeErr != nil {
		writeError(w, http.StatusInternalServerError, "failed to write the composed report: "+writeErr.Error())
		return
	}
	if !deckListed {
		notCaptured = reportNotCapturedLabels(report, profile, annotations, manifest)
	}
	setReportNotCaptured(w, notCaptured)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"."+downloadExt+"\"")
	w.Header().Set("Content-Length", strconv.Itoa(document.buf.Len()))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(document.buf.Bytes())
}

// decodeComposeRequest decodes exactly one JSON value with no unknown field.
func decodeComposeRequest(raw []byte, request *ComposeRequest) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return errors.New("empty body")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(request); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("must contain a single JSON value")
	}
	return nil
}

// resolveComposeDefinition resolves the request's definition. An inline
// definition has no id and is validated like a saved one (a missing name
// defaults to the base profile's). A built-in id with no blocks renders that
// built-in; with blocks, they must be the built-in's. Any other id names a
// stored template, which (*Server).resolveComposeDefinitionForRun resolves in
// the run's project before this is reached (EX4.3).
func resolveComposeDefinition(def ReportDefinition) (ReportDefinition, error) {
	id := strings.TrimSpace(def.ID)
	if id != "" {
		builtin, ok := lookupBuiltinReportDefinition(id)
		if !ok {
			if strings.HasPrefix(strings.ToLower(id), reportDefinitionBuiltinPrefix) {
				return ReportDefinition{}, fmt.Errorf("unknown report definition %q", truncateComposeText(id))
			}
			return ReportDefinition{}, fmt.Errorf("report definition %q is not a built-in; stored report templates cannot be composed yet, so send the definition inline without an id", truncateComposeText(id))
		}
		if len(def.Blocks) == 0 {
			return builtin, nil
		}
		inline, err := normalizeReportDefinitionShape(def)
		if err != nil {
			return ReportDefinition{}, fmt.Errorf("definition: %w", err)
		}
		inline.ID = builtin.ID
		if !reflect.DeepEqual(inline, builtin) {
			return ReportDefinition{}, fmt.Errorf("the inline definition differs from %s; omit its blocks or send it without an id", builtin.ID)
		}
		return builtin, nil
	}
	if strings.TrimSpace(def.Name) == "" {
		base := strings.ToLower(strings.TrimSpace(def.BaseProfile))
		if reportBaseProfileKnown(base) {
			profile, _ := lookupRunArchiveReportProfile(base)
			def.Name = profile.Label
		}
	}
	normalized, err := normalizeReportDefinitionShape(def)
	if err != nil {
		return ReportDefinition{}, fmt.Errorf("definition: %w", err)
	}
	if err := composeCheckDefinitionText(normalized); err != nil {
		return ReportDefinition{}, fmt.Errorf("definition: %w", err)
	}
	return normalized, nil
}

// composeCheckDefinitionText applies the snapshot text rule to an inline
// definition's free text: its name, block ids, titles and notes (a note may
// hold line breaks) and view strings carry no control or bidi-override
// characters, which a document line could otherwise turn into structure (a
// text-PDF chart marker, for one).
func composeCheckDefinitionText(def ReportDefinition) error {
	if err := composeCheckText("name", def.Name, maxReportDefinitionNameBytes, false); err != nil {
		return err
	}
	if err := composeCheckText("header_unit", def.HeaderUnit, maxReportHeaderUnitBytes, false); err != nil {
		return err
	}
	for index, block := range def.Blocks {
		field := fmt.Sprintf("blocks[%d]", index)
		for _, check := range []struct {
			name, value string
			limit       int
			newlines    bool
		}{{"id", block.ID, maxReportBlockRefIDBytes, false}, {"title", block.Title, maxReportBlockTitleBytes, false}, {"note", block.Note, maxReportBlockNoteBytes, true}} {
			if err := composeCheckText(field+"."+check.name, check.value, check.limit, check.newlines); err != nil {
				return err
			}
		}
		if block.View == nil {
			continue
		}
		values := append(append([]string{block.View.Filter, block.View.Mode}, block.View.Transactions...), block.View.Graphs...)
		if block.View.Sort != nil {
			values = append(values, block.View.Sort.Key)
		}
		for _, value := range values {
			if err := composeCheckText(field+".view", value, maxReportViewEntryBytes, false); err != nil {
				return err
			}
		}
	}
	return nil
}
