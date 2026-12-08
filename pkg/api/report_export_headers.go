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
// percent-encoded (url.QueryEscape), at most reportNotCapturedHeaderMaxBytes
// long; a cut list ends with an encoded "+N more". An empty value means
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
	return format
}

// reportNotCapturedLabels is the document's "Not captured" list: the
// definition's blocks with no server rendering and, unless the format keeps
// every section (CSV), the sections that do not apply to the run.
func reportNotCapturedLabels(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest, applicability bool) []string {
	if !applicability {
		if profile.definition == nil {
			return nil
		}
		return append([]string(nil), profile.definition.NotCaptured...)
	}
	data := buildRunArchiveReportRenderData(report, profile, annotations, manifest)
	_, notCaptured := reportApplicableSections(profile, &data)
	return notCaptured
}

// encodeReportNotCaptured is the header value for the labels.
func encodeReportNotCaptured(labels []string) string {
	var out strings.Builder
	for index, label := range labels {
		encoded := url.QueryEscape(label)
		more := url.QueryEscape("+" + strconv.Itoa(len(labels)-index) + " more")
		if out.Len()+len(encoded)+1+len(more)+1 > reportNotCapturedHeaderMaxBytes && index < len(labels) {
			if out.Len() > 0 {
				out.WriteByte(',')
			}
			out.WriteString(more)
			break
		}
		if out.Len() > 0 {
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

// writeReportDeckResponse renders the deck for the GET report route. It
// takes a compose slot (one per actor, reportComposeMaxInFlight per
// controller), as the compose route does, since a deck rasterizes charts.
func (s *Server) writeReportDeckResponse(w http.ResponseWriter, r *http.Request, report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest, filename string, notCaptured []string, hasDefinition bool) {
	_, actorSubject, _ := s.resolveAuditActor(r)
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
	if r.Context().Err() != nil {
		return
	}
	document := &composeLimitWriter{limit: int(maxArchiveReportBatchBytes)}
	if err := writeReportPPTX(report, document, profile, annotations, manifest); err != nil {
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
