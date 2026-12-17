package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// reportNotCapturedHeader names, on a report rendered from a definition
// (definition= on the GET report routes, and the compose route), the blocks
// the document lists as not captured, so the CLI can warn without parsing
// the document (EX6.5). The value is a comma-separated list of labels, each
// percent-encoded as a URI component (url.PathEscape; decodeURIComponent
// reads it), at most reportNotCapturedHeaderMaxBytes long; a cut list ends
// with the encoded marker "+N more" (+N%20more). An empty value means
// every block was rendered. A render without a definition sends no header.
const (
	reportNotCapturedHeader         = "X-Report-Not-Captured"
	reportNotCapturedHeaderMaxBytes = 4096
)

// reportDocumentFormat is the profile export format a requested format
// needs: a deck is offered wherever Word is.
func reportDocumentFormat(format string) string {
	if format == "pptx" {
		return "docx"
	}
	if format == "light_html" {
		return "html"
	}
	return format
}

// reportNotCapturedLabels is the document's "Not captured" list: the
// definition's blocks with no server rendering and the sections that have
// nothing for the run. Every format names the same list; the CSV still
// writes those sections' rows (a note at least), so it stays a complete
// data export.
func reportNotCapturedLabels(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) []string {
	data := buildRunArchiveReportRenderData(report, profile, annotations, manifest)
	_, notCaptured := reportApplicableSections(profile, &data)
	return notCaptured
}

// encodeReportNotCaptured is the header value for the labels: each label
// percent-encoded as a URI component (url.PathEscape: a space is %20, a
// comma %2C; decodeURIComponent and url.PathUnescape both read it), joined
// by commas, at most reportNotCapturedHeaderMaxBytes long. A cut list ends
// with the encoded marker "+N more" (+3%20more); room for it is kept only
// while labels remain after the one being written.
func encodeReportNotCaptured(labels []string) string {
	encodedAll := make([]string, len(labels))
	for index, label := range labels {
		encodedAll[index] = url.PathEscape(label)
	}
	// A list that fits whole is written whole: no room is kept for a
	// marker it does not need.
	if whole := strings.Join(encodedAll, ","); len(whole) <= reportNotCapturedHeaderMaxBytes {
		return whole
	}
	var out strings.Builder
	more := func(count int) string { return url.PathEscape("+" + strconv.Itoa(count) + " more") }
	for index, encoded := range encodedAll {
		separator := 0
		if out.Len() > 0 {
			separator = 1
		}
		need := out.Len() + separator + len(encoded)
		if remaining := len(labels) - index - 1; remaining > 0 {
			need += 1 + len(more(remaining))
		}
		if need > reportNotCapturedHeaderMaxBytes {
			if separator == 1 {
				out.WriteByte(',')
			}
			out.WriteString(more(len(labels) - index))
			break
		}
		if separator == 1 {
			out.WriteByte(',')
		}
		out.WriteString(encoded)
	}
	return out.String()
}

// setReportNotCaptured sets the header for a definition render.
func setReportNotCaptured(w http.ResponseWriter, labels []string) {
	w.Header().Set(reportNotCapturedHeader, encodeReportNotCaptured(labels))
}

// reportRenderNeedsComposeSlots says a GET report render takes the compose
// slots: a deck (it rasterizes charts), and a render in one of the route's
// seriesFormats (the formats it attaches the archive series for) from a
// definition that places a section reading them
// (reportProfileReadsServerSeries: the windowed timelines, load impact, the
// latency distribution, infrastructure). Any other render reads no series
// and draws what its profile would; a builtin:<id> definition renders as
// profile=<id>, so it takes no slot either (one slot per actor would refuse
// an actor's concurrent exports).
func reportRenderNeedsComposeSlots(format string, hasDefinition bool, profile RunArchiveReportProfile, seriesFormats ...string) bool {
	if format == "pptx" {
		return true
	}
	if !hasDefinition || !reportProfileReadsServerSeries(profile) {
		return false
	}
	return reportFormatIn(format, seriesFormats)
}

// reportProfileReadsServerSeries says the profile places one of the
// sections attachReportServerSeries reads archive series for.
func reportProfileReadsServerSeries(profile RunArchiveReportProfile) bool {
	included := reportSectionSet(profile.IncludedSections)
	for _, id := range reportSeriesSectionIDs {
		if _, ok := included[id]; ok {
			return true
		}
	}
	return false
}

// reportArchiveRouteSeriesFormats are the formats the archive report route
// attaches the archive series for; it answers html with the JSON report.
var reportArchiveRouteSeriesFormats = []string{"csv", "pdf", "docx", "pptx", "light_html"}

func reportFormatIn(format string, formats []string) bool {
	for _, candidate := range formats {
		if format == candidate {
			return true
		}
	}
	return false
}

// acquireReportRenderSlots takes a compose slot for a GET report render
// (reportRenderNeedsComposeSlots; one per actor, reportComposeMaxInFlight
// per controller), as the compose route does. It is taken before the
// report is read, scoped or given its series, so a refused request does
// none of that work. ok false means a 429 was written.
func (s *Server) acquireReportRenderSlots(w http.ResponseWriter, r *http.Request) (release func(), ok bool) {
	_, actorSubject, _ := s.resolveAuditActor(r)
	releaseActor, ok := acquireComposeActor(actorSubject)
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(reportComposeRetryAfterSeconds))
		writeError(w, http.StatusTooManyRequests, "you already have a report being composed; retry when it finishes")
		return nil, false
	}
	select {
	case reportComposeSlots <- struct{}{}:
	default:
		releaseActor()
		w.Header().Set("Retry-After", strconv.Itoa(reportComposeRetryAfterSeconds))
		writeError(w, http.StatusTooManyRequests, "the controller is composing other reports; retry shortly")
		return nil, false
	}
	return func() {
		<-reportComposeSlots
		releaseActor()
	}, true
}

// writeReportDeckResponse renders the deck for the GET report route; the
// caller holds the compose slots (acquireReportRenderSlots). The "Not
// captured" header is the list the deck itself states, from the one render.
func (s *Server) writeReportDeckResponse(w http.ResponseWriter, r *http.Request, report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest, filename string, hasDefinition bool) {
	if r.Context().Err() != nil {
		return
	}
	document := &composeLimitWriter{limit: int(maxArchiveReportBatchBytes)}
	notCaptured, err := writeReportPPTXNotCaptured(report, document, profile, annotations, manifest)
	if err != nil {
		if errors.Is(err, errComposeOutputTooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "archive report pptx exceeds the 64 MiB response limit")
			return
		}
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to write archive report pptx: %v", err))
		return
	}
	if hasDefinition {
		setReportNotCaptured(w, notCaptured)
	}
	w.Header().Set("Content-Type", pptxContentType)
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+".pptx\"")
	w.Header().Set("Content-Length", strconv.Itoa(document.buf.Len()))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(document.buf.Bytes())
}
