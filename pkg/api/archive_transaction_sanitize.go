package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

type sanitizedTransactionStats struct {
	Count     int64
	SizeBytes int64
	SHA256    string
}

type archiveCountingWriter struct {
	written int64
}

func (w *archiveCountingWriter) Write(data []byte) (int, error) {
	w.written += int64(len(data))
	return len(data), nil
}

// writeSanitizedArchiveTransactions stream-decodes and rewrites one JSONL
// record at a time. The query budget bounds total work and Scanner bounds an
// individual record; no map of the archive payload is retained in memory. It
// is what an archive download and a dataset export hold, so the errors of
// device rows are worded for that (plainDeviceExportRow).
func writeSanitizedArchiveTransactions(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, destination io.Writer) (sanitizedTransactionStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if record == nil || manifest == nil {
		return sanitizedTransactionStats{}, fmt.Errorf("archive record and manifest are required")
	}
	if destination == nil {
		destination = io.Discard
	}
	file, _, err := openArchiveArtifactForRead(record.ArchivePath, manifest.TransactionsFile)
	if err != nil {
		return sanitizedTransactionStats{}, err
	}
	defer file.Close()

	hash := sha256.New()
	counter := &archiveCountingWriter{}
	encoder := json.NewEncoder(io.MultiWriter(destination, hash, counter))
	scanner := newArchiveJSONLScanner(file)
	budget := newArchiveScanBudget(ctx, maxArchiveQueryRecords, maxArchiveQueryBytes)
	var count int64
	for scanner.Scan() {
		if err := budget.Observe(scanner.Bytes()); err != nil {
			return sanitizedTransactionStats{}, err
		}
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var item TransactionEvent
		if err := json.Unmarshal(scanner.Bytes(), &item); err != nil {
			return sanitizedTransactionStats{}, fmt.Errorf("decode archived transaction %d: %w", count+1, err)
		}
		sanitizeArchivedTransaction(&item)
		plainDeviceExportRow(&item)
		if err := encoder.Encode(&item); err != nil {
			return sanitizedTransactionStats{}, fmt.Errorf("encode sanitized transaction %d: %w", count+1, err)
		}
		count++
	}
	if err := scanner.Err(); err != nil {
		return sanitizedTransactionStats{}, fmt.Errorf("scan archived transactions: %w", err)
	}
	return sanitizedTransactionStats{
		Count:     count,
		SizeBytes: counter.written,
		SHA256:    hex.EncodeToString(hash.Sum(nil)),
	}, nil
}

func sanitizeArchiveDecodedRecord(value any) {
	sanitizeArchiveDecodedRecordAt(value, 0)
}

func sanitizeArchiveDecodedRecordAt(value any, ordinal int64) {
	if item, ok := value.(*TransactionEvent); ok {
		sanitizeArchivedTransaction(item)
		finalizeTransactionEventDerivedFields(item, ordinal)
	}
}

func sanitizeArchivedTransaction(item *TransactionEvent) {
	if item == nil {
		return
	}
	policy := scrub.Policy{}
	item.TestName = scrub.ValueLabel(item.TestName, policy)
	// Group and proven business-transaction names are authored identities used as
	// report aggregation keys. They must remain visible exactly as configured.
	// Ordinary action names retain the full defense-in-depth scrub for direct and
	// legacy archive input.
	item.Region = scrub.ValueLabel(item.Region, policy)
	item.Hierarchy = scrub.ValueLabel(item.Hierarchy, policy)
	item.PageName = scrub.ValueLabel(item.PageName, policy)
	item.Phase = scrub.ValueLabel(item.Phase, policy)
	if item.BusinessTransaction {
		// Preserve the authored transaction name.
	} else {
		item.ActionName = scrub.ValueLabel(item.ActionName, policy)
	}
	item.CorrelationID = scrub.ValueLabel(item.CorrelationID, policy)
	item.TraceID = scrub.ValueLabel(item.TraceID, policy)
	item.SpanID = scrub.ValueLabel(item.SpanID, policy)
	item.SentTraceID = scrub.ValueLabel(item.SentTraceID, policy)
	item.SentSpanID = scrub.ValueLabel(item.SentSpanID, policy)
	if len(item.TraceLinks) > protocol.MaxTraceLinks {
		item.TraceLinks, item.TraceLinksTruncated = item.TraceLinks[:protocol.MaxTraceLinks], true
	}
	for i := range item.TraceLinks {
		item.TraceLinks[i].TraceID = scrub.ValueLabel(item.TraceLinks[i].TraceID, policy)
		item.TraceLinks[i].SpanID = scrub.ValueLabel(item.TraceLinks[i].SpanID, policy)
	}
	item.TraceSource = scrub.ValueLabel(item.TraceSource, policy)
	if promotedPropertyDimensionCount(item.PropertyDimensions) > 4 {
		item.PropertyDimensions = nil
	}
	for key, value := range item.PropertyDimensions {
		if len(key) > 64 || len(value) > 64 || scrub.ValueLabel(key, policy) != key || scrub.ValueLabel(value, policy) != value {
			delete(item.PropertyDimensions, key)
		}
	}
	item.NetworkProfile = scrub.ValueLabel(item.NetworkProfile, policy)
	item.DependencyType = scrub.ValueLabel(item.DependencyType, policy)
	item.DependencyTarget = scrubArchiveTarget(item.DependencyTarget, policy)
	item.ErrorMessage = scrub.ValueLabel(item.ErrorMessage, policy)
	if !engine.IsErrorClass(item.ErrorClass) {
		item.ErrorClass = ""
	}
	item.Extractions = sanitizeArchivedStringMap(item.Extractions, policy)
	item.ExtractionDigests = sanitizeBusinessKeyDigests(item.ExtractionDigests)
	item.PageURL = scrub.ValueURL(item.PageURL, policy)
	item.PageTitle = scrub.ValueLabel(item.PageTitle, policy)
	item.ConsoleEntries = sanitizeArchivedConsoleEntries(item.ConsoleEntries, policy)
	item.NetworkEntries = sanitizeArchivedNetworkEntries(item.NetworkEntries, policy)
	item.DOMSummary = sanitizeArchivedDOMSummary(item.DOMSummary, policy)
	if structured, ok := sanitizeArchivedProtocolEvidence(item.ProtocolEvidence, policy).(map[string]any); ok {
		item.ProtocolEvidence = structured
	} else {
		item.ProtocolEvidence = nil
	}
	item.Snapshot = sanitizeArchivedSnapshot(item.Snapshot, policy)
	item.SourceStepID = scrub.ValueLabel(item.SourceStepID, policy)
	item.SourceAction = scrub.ValueLabel(item.SourceAction, policy)
	item.SourceActionName = scrub.ValueLabel(item.SourceActionName, policy)
	// Preserve the authored source transaction name.
	item.SourceProfile = scrub.ValueLabel(item.SourceProfile, policy)
	item.AuthoredStep = item.AuthoredStep.Clone()
	if item.ServerTelemetry != nil {
		cloned := *item.ServerTelemetry
		if !cloned.WebSocket.Valid() {
			cloned.WebSocket = nil
		}
		cloned.JavaHTTP = cloned.JavaHTTP.Retained()
		if item.BusinessTransaction || item.Population == "transaction" {
			cloned.JavaHTTP = nil
		}
		cloned.GRPC = cloned.GRPC.Clone()
		cloned.WebSocket = cloned.WebSocket.Clone()
		if cloned.Messaging != nil && !cloned.Messaging.Valid() {
			cloned.Messaging = &protocol.MessagingDiagnostics{}
		} else {
			cloned.Messaging = cloned.Messaging.Clone()
		}
		if cloned.Messaging != nil && !cloned.Messaging.Valid() {
			cloned.Messaging = &protocol.MessagingDiagnostics{}
		}
		if !cloned.GRPC.Valid() {
			cloned.GRPC = nil
		} else {
			cloned.GRPC.Method = scrub.ValueLabel(cloned.GRPC.Method, policy)
		}
		cloned.LLM = cloned.LLM.Clone()
		if !cloned.LLM.Valid() {
			cloned.LLM = nil
		} else if cloned.LLM != nil {
			cloned.LLM.Model = scrub.ValueLabel(cloned.LLM.Model, policy)
			cloned.LLM.Dialect = scrub.ValueLabel(cloned.LLM.Dialect, policy)
			cloned.LLM.FinishReason = scrub.ValueLabel(cloned.LLM.FinishReason, policy)
			cloned.LLM.ErrorCode = scrub.ValueLabel(cloned.LLM.ErrorCode, policy)
			cloned.LLM.Region = scrub.ValueLabel(cloned.LLM.Region, policy)
		}
		cloned.SubscriptionID = scrub.ValueLabel(cloned.SubscriptionID, policy)
		if cloned.AcknowledgementMs != nil {
			v := *cloned.AcknowledgementMs
			cloned.AcknowledgementMs = &v
		}
		cloned.PartitionID = scrub.ValueLabel(cloned.PartitionID, policy)
		cloned.SOAPFaultCode = scrub.ValueLabel(cloned.SOAPFaultCode, policy)
		cloned.SOAPFaultCategory = scrub.ValueLabel(cloned.SOAPFaultCategory, policy)
		cloned.SOAPNamespaceConflict = scrub.ValueLabel(cloned.SOAPNamespaceConflict, policy)
		item.ServerTelemetry = &cloned
	}
}

func sanitizeArchivedStringMap(values map[string]string, policy scrub.Policy) map[string]string {
	out := make(map[string]string, len(values))
	for key, value := range values {
		if scrub.SensitiveName(key) {
			out[key] = scrub.Redacted
		} else {
			out[key] = scrub.ValueLabel(value, policy)
		}
	}
	return out
}

// archivedEvidenceAuthoredMarker is the engine's marker; the authored key sets
// below come from pkg/engine too, so the archive keeps exactly what the live
// view kept.
const archivedEvidenceAuthoredMarker = engine.ProtocolEvidenceAuthoredRequestMarker

// sanitizeArchivedProtocolEvidence is sanitizeArchivedEvidenceValue for a
// transaction's protocol_evidence. When the engine marked the evidence (the
// script left config.log.redact_run_evidence off), its request-describing
// entries — target, operation, metadata.headers, metadata.params and
// metadata.soap — already went through the run's exact platform-secret matcher
// and keep their authored values here, like an authored network entry's
// request side. Every other entry is re-scrubbed as before.
func sanitizeArchivedProtocolEvidence(value any, policy scrub.Policy) any {
	evidence, ok := value.(map[string]any)
	if !ok {
		return sanitizeArchivedEvidenceValue(value, policy)
	}
	if marked, _ := evidence[archivedEvidenceAuthoredMarker].(bool); !marked {
		return sanitizeArchivedEvidenceValue(value, policy)
	}
	rest := make(map[string]any, len(evidence))
	kept := map[string]any{}
	var metadata map[string]any
	for key, item := range evidence {
		switch key {
		case archivedEvidenceAuthoredMarker:
		case "metadata":
			if typed, ok := item.(map[string]any); ok {
				metadata = typed
			} else {
				rest[key] = item
			}
		default:
			if engine.IsProtocolEvidenceAuthoredKey(key) {
				kept[key] = item
			} else {
				rest[key] = item
			}
		}
	}
	out, _ := sanitizeArchivedEvidenceValue(rest, policy).(map[string]any)
	if out == nil {
		out = map[string]any{}
	}
	for key, item := range kept {
		out[key] = cloneArchivedAuthoredEvidence(item, policy)
	}
	if metadata != nil {
		metadataRest := make(map[string]any, len(metadata))
		metadataKept := map[string]any{}
		for key, item := range metadata {
			if engine.IsProtocolEvidenceAuthoredMetadataKey(key) {
				metadataKept[key] = item
			} else {
				metadataRest[key] = item
			}
		}
		scrubbed, _ := sanitizeArchivedEvidenceValue(metadataRest, policy).(map[string]any)
		if scrubbed == nil {
			scrubbed = map[string]any{}
		}
		for key, item := range metadataKept {
			scrubbed[key] = cloneArchivedAuthoredEvidence(item, policy)
		}
		out["metadata"] = scrubbed
	}
	out[archivedEvidenceAuthoredMarker] = true
	return out
}

// cloneArchivedAuthoredEvidence detaches an authored evidence value without
// re-scrubbing it. A value of a non-JSON-native type is normalized and then
// scrubbed like any other evidence: the engine only marks JSON-native shapes.
func cloneArchivedAuthoredEvidence(value any, policy scrub.Policy) any {
	switch typed := value.(type) {
	case nil, bool, string, json.Number, float64:
		return value
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = cloneArchivedAuthoredEvidence(item, policy)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = cloneArchivedAuthoredEvidence(item, policy)
		}
		return out
	case map[string]string:
		return cloneArchivedHeaders(typed)
	default:
		return sanitizeArchivedEvidenceValue(value, policy)
	}
}

func sanitizeArchivedEvidenceValue(value any, policy scrub.Policy) any {
	switch typed := value.(type) {
	case nil, bool, json.Number,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return value
	case string:
		return scrub.ValueLabel(typed, policy)
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = sanitizeArchivedEvidenceValue(item, policy)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if key == "network_trace" {
				// Its cookie name lists have keys containing "cookie"; the
				// typed model keeps them lists of value-scrubbed names
				// instead of a redaction string, and drops unknown keys.
				if trace := sanitizeArchivedNetworkTrace(item, policy); trace != nil {
					out[key] = trace
				}
				continue
			}
			if scrub.SensitiveName(key) {
				out[key] = scrub.Redacted
			} else {
				out[key] = sanitizeArchivedEvidenceValue(item, policy)
			}
		}
		return out
	default:
		return sanitizeArchivedTypedEvidence(value, policy)
	}
}

func sanitizeArchivedNetworkTrace(value any, policy scrub.Policy) map[string]any {
	trace := protocol.HTTPNetworkTraceFromEvidence(value)
	if trace == nil {
		return nil
	}
	evidence := trace.TransformStrings(func(text string) string { return scrub.ValueLabel(text, policy) }).EvidenceMap()
	if len(evidence) == 0 {
		return nil
	}
	return evidence
}

// sanitizeArchivedTypedEvidence scrubs evidence a protocol adapter recorded as a
// concrete Go value — a struct, a pointer, a typed map or slice — rather than as
// the JSON-native shapes above. Such a value used to be returned untouched, so a
// sensitive field name inside it reached the archive verbatim even though the
// encoder was about to serialize it as an ordinary JSON object.
//
// It is normalized to exactly the JSON the encoder would have produced and then
// scrubbed through the same recursion, so field-name redaction and label
// scrubbing apply uniformly regardless of how the adapter typed its evidence.
// A value that cannot be represented as JSON is dropped: it would otherwise have
// failed the whole transaction encode, and losing one evidence blob is better
// than losing the archived transaction or emitting it unscrubbed.
func sanitizeArchivedTypedEvidence(value any, policy scrub.Policy) any {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var normalized any
	if err := json.Unmarshal(encoded, &normalized); err != nil {
		return nil
	}
	return sanitizeArchivedEvidenceValue(normalized, policy)
}

func sanitizeArchivedHeaders(headers map[string]string, policy scrub.Policy) map[string]string {
	out := make(map[string]string, len(headers))
	for key, value := range headers {
		if scrub.SensitiveName(key) {
			out[key] = scrub.Redacted
		} else {
			out[key] = scrub.ValueLabel(value, policy)
		}
	}
	return out
}

func cloneArchivedHeaders(headers map[string]string) map[string]string {
	if headers == nil {
		return nil
	}
	out := make(map[string]string, len(headers))
	for key, value := range headers {
		out[key] = value
	}
	return out
}

func scrubArchiveTarget(value string, policy scrub.Policy) string {
	trimmed := strings.TrimSpace(value)
	if strings.Contains(trimmed, "://") {
		return scrub.ValueURL(value, policy)
	}
	return scrub.ValueLabel(value, policy)
}

func sanitizeArchivedConsoleEntries(entries []protocol.ConsoleEntry, policy scrub.Policy) []protocol.ConsoleEntry {
	if len(entries) == 0 {
		return nil
	}
	out := make([]protocol.ConsoleEntry, len(entries))
	copy(out, entries)
	for index := range out {
		out[index].Level = scrub.ValueLabel(out[index].Level, policy)
		out[index].Text = scrub.ValueLabel(out[index].Text, policy)
		out[index].Source = scrubArchiveTarget(out[index].Source, policy)
	}
	return out
}

func sanitizeArchivedNetworkEntries(entries []protocol.NetworkEntry, policy scrub.Policy) []protocol.NetworkEntry {
	out := protocol.CloneNetworkEntries(entries)
	for index := range out {
		if evidence := out[index].BrowserEvidence.Clone(); evidence != nil {
			evidence.Origin = scrub.ValueURL(evidence.Origin, policy)
			if evidence.InitiatorOrigin != "" && scrub.ValueURL(evidence.InitiatorOrigin, policy) != evidence.InitiatorOrigin {
				evidence.InitiatorOrigin = ""
			}
			out[index].BrowserEvidence = evidence.Clone()
		} else {
			out[index].BrowserEvidence = nil
		}
		// The engine marks a request side it already scrubbed under a script
		// that left config.log.redact_run_evidence off: exact platform-managed
		// values are gone and the authored values stay. Do not re-apply the
		// name/shape scrub to it here. Response content is always re-scrubbed.
		authored := out[index].AuthoredRequestRetained
		if har := out[index].HAR.Clone(); har != nil {
			har.ID = scrub.ValueLabel(har.ID, policy)
			for _, body := range []*protocol.ReplayHARBody{har.RequestBody, har.ResponseBody} {
				if body != nil {
					body.MimeType = scrub.ValueLabel(body.MimeType, policy)
				}
				if body != nil && (body.State == "retained" || body.Text != "") && !(authored && body == har.RequestBody) {
					body.Text = scrub.BodyText(scrub.ValueLabel(body.Text, policy))
				}
			}
			out[index].HAR = har
		}
		if out[index].Trace != nil {
			out[index].Trace = out[index].Trace.TransformStrings(func(text string) string {
				return scrub.ValueLabel(text, policy)
			})
		}
		out[index].FailureKind = sanitizeArchivedNetworkFailureKind(out[index].FailureKind)
		if !authored {
			out[index].URL = scrub.ValueURL(out[index].URL, policy)
			out[index].RequestHeaders = sanitizeArchivedHeaders(out[index].RequestHeaders, policy)
			out[index].RequestBody = scrub.BodyText(scrub.ValueLabel(out[index].RequestBody, policy))
		}
		out[index].Method = scrub.ValueLabel(out[index].Method, policy)
		out[index].ResourceType = scrub.ValueLabel(out[index].ResourceType, policy)
		out[index].ResponseHeaders = sanitizeArchivedHeaders(out[index].ResponseHeaders, policy)
		if batch := out[index].Aura; batch != nil {
			for action := range batch.Actions {
				batch.Actions[action].Name = scrub.ValueLabel(batch.Actions[action].Name, policy)
				batch.Actions[action].State = scrub.ValueLabel(batch.Actions[action].State, policy)
			}
			batch.FrameworkError = scrub.ValueLabel(batch.FrameworkError, policy)
		}
	}
	return out
}

// Failure kinds are classifications, not user-provided error messages. Reject
// unknown labels from legacy archives and remote generators before disclosure.
func sanitizeArchivedNetworkFailureKind(value string) string {
	switch value {
	case "http", "transport", "timeout", "canceled", "body_limit":
		return value
	default:
		return ""
	}
}

func sanitizeArchivedDOMSummary(summary *protocol.DOMSummary, policy scrub.Policy) *protocol.DOMSummary {
	if summary == nil {
		return nil
	}
	out := *summary
	out.Title = scrub.ValueLabel(out.Title, policy)
	out.ReadyState = scrub.ValueLabel(out.ReadyState, policy)
	out.VisibleText = append([]string(nil), summary.VisibleText...)
	for index := range out.VisibleText {
		out.VisibleText[index] = scrub.ValueLabel(out.VisibleText[index], policy)
	}
	return &out
}

func sanitizeArchivedSnapshot(snapshot *protocol.ErrorSnapshot, policy scrub.Policy) *protocol.ErrorSnapshot {
	if snapshot == nil {
		return nil
	}
	out := *snapshot
	out.RequestMethod = scrub.ValueLabel(out.RequestMethod, policy)
	// See sanitizeArchivedNetworkEntries: an engine-marked authored request
	// side keeps its values; the response side is always re-scrubbed.
	authored := snapshot.AuthoredRequestRetained
	if !authored {
		out.RequestURL = scrub.ValueURL(out.RequestURL, policy)
		out.RequestHeaders = sanitizeArchivedHeaders(out.RequestHeaders, policy)
		out.RequestBody = scrub.BodyText(scrub.ValueLabel(out.RequestBody, policy))
	} else {
		out.RequestHeaders = cloneArchivedHeaders(out.RequestHeaders)
	}
	out.ResponseHeaders = sanitizeArchivedHeaders(out.ResponseHeaders, policy)
	previousResponseBody := out.ResponseBody
	out.ResponseBody = scrub.BodyText(scrub.ValueLabel(out.ResponseBody, policy))
	if previousResponseBody != out.ResponseBody {
		out.ResponseBodyState = "redacted"
	}
	out.Resources = protocol.CloneResourceSnapshots(snapshot.Resources)
	for i := range out.Resources {
		r := &out.Resources[i]
		r.RequestURL = scrub.ValueURL(r.RequestURL, policy)
		r.RequestHeaders = sanitizeArchivedHeaders(r.RequestHeaders, policy)
		r.ResponseHeaders = sanitizeArchivedHeaders(r.ResponseHeaders, policy)
		previous := r.ResponseBody
		r.ResponseBody = scrub.BodyText(scrub.ValueLabel(r.ResponseBody, policy))
		if previous != r.ResponseBody {
			r.ResponseBodyState = "redacted"
		}
	}
	out.PageURL = scrub.ValueURL(out.PageURL, policy)
	out.PageTitle = scrub.ValueLabel(out.PageTitle, policy)
	out.HTML = scrub.BodyText(scrub.ValueLabel(out.HTML, policy))
	out.ConsoleEntries = sanitizeArchivedConsoleEntries(out.ConsoleEntries, policy)
	out.NetworkEntries = sanitizeArchivedNetworkEntries(out.NetworkEntries, policy)
	out.DOMSummary = sanitizeArchivedDOMSummary(out.DOMSummary, policy)
	return &out
}

// promotedPropertyDimensionCount counts a row's dimensions from promoted
// extractions (at most four): the engine's own tags (a browser iteration's
// cold or warm, a device transition, a device app launch) come on top of
// them.
func promotedPropertyDimensionCount(dimensions map[string]string) int {
	count := len(dimensions)
	for _, owned := range []string{protocol.BrowserIterationDimension, protocol.DeviceTransitionDimension, protocol.DeviceLaunchDimension} {
		if _, ok := dimensions[owned]; ok {
			count--
		}
	}
	return count
}
