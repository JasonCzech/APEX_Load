package api

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/dslwalk"
)

const (
	maxValidatedAIAgentProposals = 8
	maxProposalReasonRunes       = 300
	maxProposalStringRunes       = 2048
)

var aiAgentSensitiveTemplatePattern = regexp.MustCompile(`^\{\{(?:secret|param|env)\.[A-Za-z0-9_.-]+\}\}$`)

// AIAgentSettingProposal describes a single validated scalar setting edit
// proposed by the companion assistant for explicit user review and opt-in apply.
type AIAgentSettingProposal struct {
	Path          string `json:"path"`
	Label         string `json:"label"`
	BaselineValue any    `json:"baseline_value"`
	ProposedValue any    `json:"proposed_value"`
	Reason        string `json:"reason"`
	Caution       bool   `json:"caution,omitempty"`
	CautionReason string `json:"caution_reason,omitempty"`
}

func scriptUsesWebSocketActions(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	found := false
	_ = dslwalk.WalkActions(script, func(ref dslwalk.ActionRef) error {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(ref.Action.Type)), "ws_") {
			found = true
		}
		return nil
	})
	return found
}

func isEditableScalarProposalType(fieldType string) bool {
	switch fieldType {
	case dsl.ConfigFieldTypeString,
		dsl.ConfigFieldTypeInt,
		dsl.ConfigFieldTypeFloat,
		dsl.ConfigFieldTypeBoolean,
		dsl.ConfigFieldTypeSelect:
		return true
	default:
		return false
	}
}

func authorEditableScalarCatalogMap(script *dsl.Script) map[string]dsl.ConfigFieldMeta {
	if script == nil {
		return nil
	}
	proto := strings.TrimSpace(script.Protocol)
	isNativeWebSocket := strings.EqualFold(proto, "websocket")
	hasWSActions := isNativeWebSocket || scriptUsesWebSocketActions(script)

	entries := dsl.ConfigCatalogForFilter(proto, dsl.ConfigScopeAuthor)
	out := make(map[string]dsl.ConfigFieldMeta, len(entries))
	for _, entry := range entries {
		if entry.ClearOnly || !isEditableScalarProposalType(entry.Type) {
			continue
		}
		if !isNativeWebSocket && !hasWSActions && strings.HasPrefix(entry.Path, "config.websocket.") {
			continue
		}
		out[entry.Path] = entry
	}
	return out
}

func decodeScriptConfigMap(cfg dsl.ScriptConfig) map[string]any {
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(encoded))
	dec.UseNumber()
	var decoded map[string]any
	if err := dec.Decode(&decoded); err != nil {
		return nil
	}
	return decoded
}

func normalizeDecodedConfigScalar(raw any) any {
	switch val := raw.(type) {
	case nil:
		return nil
	case json.Number:
		numStr := val.String()
		if i, err := strconv.ParseInt(numStr, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(numStr, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
		return numStr
	default:
		return val
	}
}

func readConfigValueFromMap(cfgMap map[string]any, dottedPath string) (any, bool) {
	if cfgMap == nil {
		return nil, false
	}
	trimmed := strings.TrimPrefix(strings.TrimSpace(dottedPath), "config.")
	if trimmed == "" || trimmed == dottedPath {
		return nil, false
	}
	parts := strings.Split(trimmed, ".")
	var cur any = cfgMap
	for i, part := range parts {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := obj[part]
		if !exists {
			return nil, false
		}
		if i == len(parts)-1 {
			normalized := normalizeDecodedConfigScalar(next)
			if normalized == nil {
				return nil, false
			}
			return normalized, true
		}
		cur = next
	}
	return nil, false
}

func containsForbiddenRedactionSentinel(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.Contains(lower, aiAgentRedactedHostSentinel) ||
		strings.Contains(lower, aiAgentMaskedSecretSentinel) ||
		strings.Contains(lower, aiAgentPresentHeaderSentinel) ||
		strings.Contains(lower, "[redacted]") ||
		lower == "..."
}

func fieldRequiresSecretReference(meta dsl.ConfigFieldMeta) bool {
	return meta.Secret || meta.ImportReference || meta.Sealed == dsl.ConfigSealedAlways
}

func fieldHidesBaselineValue(meta dsl.ConfigFieldMeta) bool {
	return meta.Secret || meta.ImportReference || meta.Sealed != ""
}

func decodeProposalScalarJSON(raw json.RawMessage, dst any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return decodeSingleJSONValue(dec, dst, false) == nil
}

func isJSONNumberToken(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	return trimmed[0] == '-' || (trimmed[0] >= '0' && trimmed[0] <= '9')
}

func parseStrictInt64(raw json.RawMessage) (int64, bool) {
	if !isJSONNumberToken(raw) {
		return 0, false
	}
	var num json.Number
	if !decodeProposalScalarJSON(raw, &num) {
		return 0, false
	}
	numStr := strings.TrimSpace(num.String())
	if numStr == "" {
		return 0, false
	}
	if i, err := strconv.ParseInt(numStr, 10, 64); err == nil {
		return i, true
	}
	f, err := strconv.ParseFloat(numStr, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, false
	}
	const maxSafeInt = float64(int64(1) << 53)
	if f < -maxSafeInt || f > maxSafeInt {
		return 0, false
	}
	return int64(f), true
}

func parseStrictFloat64(raw json.RawMessage) (float64, bool) {
	if !isJSONNumberToken(raw) {
		return 0, false
	}
	var num json.Number
	if !decodeProposalScalarJSON(raw, &num) {
		return 0, false
	}
	numStr := strings.TrimSpace(num.String())
	if numStr == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(numStr, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func numberWithinCatalogBounds(val float64, meta dsl.ConfigFieldMeta) bool {
	if meta.Min != nil {
		if meta.ExclusiveMin && val <= *meta.Min {
			return false
		}
		if !meta.ExclusiveMin && val < *meta.Min {
			return false
		}
	}
	if meta.Max != nil {
		if meta.ExclusiveMax && val >= *meta.Max {
			return false
		}
		if !meta.ExclusiveMax && val > *meta.Max {
			return false
		}
	}
	return true
}

func validateProposalValueForMeta(raw json.RawMessage, meta dsl.ConfigFieldMeta) (any, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '[' || trimmed[0] == '{' {
		return nil, false
	}

	isResettableNull := meta.Nullable || (meta.Type == dsl.ConfigFieldTypeBoolean && meta.TriState)
	if bytes.Equal(trimmed, []byte("null")) {
		if isResettableNull {
			return nil, true
		}
		return nil, false
	}

	switch meta.Type {
	case dsl.ConfigFieldTypeBoolean:
		var asBool bool
		if decodeProposalScalarJSON(trimmed, &asBool) {
			return asBool, true
		}
		if isResettableNull {
			var asStr string
			if decodeProposalScalarJSON(trimmed, &asStr) && strings.EqualFold(strings.TrimSpace(asStr), "null") {
				return nil, true
			}
		}
		return nil, false

	case dsl.ConfigFieldTypeInt:
		asInt, ok := parseStrictInt64(trimmed)
		if !ok || !numberWithinCatalogBounds(float64(asInt), meta) {
			return nil, false
		}
		return asInt, true

	case dsl.ConfigFieldTypeFloat:
		asFloat, ok := parseStrictFloat64(trimmed)
		if !ok || !numberWithinCatalogBounds(asFloat, meta) {
			return nil, false
		}
		return asFloat, true

	case dsl.ConfigFieldTypeSelect:
		var asStr string
		if !decodeProposalScalarJSON(trimmed, &asStr) || containsControlChars(asStr) || containsForbiddenRedactionSentinel(asStr) {
			return nil, false
		}
		if len(meta.Options) > 0 {
			for _, option := range meta.Options {
				if asStr == option {
					return asStr, true
				}
			}
			return nil, false
		}
		return asStr, true

	case dsl.ConfigFieldTypeString:
		var asStr string
		if !decodeProposalScalarJSON(trimmed, &asStr) || containsControlChars(asStr) || utf8.RuneCountInString(asStr) > maxProposalStringRunes {
			return nil, false
		}
		if containsForbiddenRedactionSentinel(asStr) {
			return nil, false
		}
		if fieldRequiresSecretReference(meta) {
			trimmedRef := strings.TrimSpace(asStr)
			if trimmedRef != "" && !aiAgentSensitiveTemplatePattern.MatchString(trimmedRef) {
				return nil, false
			}
			return trimmedRef, true
		}
		return asStr, true

	default:
		return nil, false
	}
}

func proposalScalarEqual(a any, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if af, aOK := asProposalFloat(a); aOK {
		if bf, bOK := asProposalFloat(b); bOK {
			return af == bf
		}
		return false
	}
	switch av := a.(type) {
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	default:
		return false
	}
}

func asProposalFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := strconv.ParseFloat(n.String(), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func isNoOpProposal(meta dsl.ConfigFieldMeta, currentVal any, present bool, proposed any) bool {
	if present {
		return proposalScalarEqual(currentVal, proposed)
	}
	if proposed == nil {
		return true
	}
	switch v := proposed.(type) {
	case bool:
		return meta.Type == dsl.ConfigFieldTypeBoolean && !meta.TriState && !v
	case string:
		return v == ""
	default:
		return false
	}
}

func proposalDisplayLabel(meta dsl.ConfigFieldMeta) string {
	label := strings.TrimSpace(meta.Label)
	if label == "" {
		return meta.Path
	}
	if unit := strings.TrimSpace(meta.Unit); unit != "" && !strings.Contains(label, "("+unit+")") {
		return label + " (" + unit + ")"
	}
	return label
}

func sanitizeProposalReason(reason string) string {
	cleaned := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, reason))
	if cleaned == "" {
		return "Suggested adjustment based on your runtime configuration."
	}
	return truncateRunes(cleaned, maxProposalReasonRunes)
}

func cautionReasonForProposal(path string, val any) (bool, string) {
	switch path {
	case "config.http.tls.insecure_skip_verify",
		"config.jms.tls.insecure_skip_verify",
		"config.kafka.tls.insecure_skip_verify":
		if b, ok := val.(bool); ok && b {
			return true, "Disables TLS certificate chain and hostname verification; use only against trusted test targets."
		}
	case "config.http.tls.min_version",
		"config.http.tls.max_version",
		"config.kafka.tls.min_version",
		"config.kafka.tls.max_version":
		if s, ok := val.(string); ok && (s == "1.0" || s == "1.1") {
			return true, "Permits deprecated TLS versions below 1.2 with known cryptographic weaknesses."
		}
	case "config.grpc.plain_text":
		if b, ok := val.(bool); ok && b {
			return true, "Disables TLS encryption and sends gRPC requests over plaintext HTTP/2."
		}
	case "config.network.tls":
		if b, ok := val.(bool); ok && !b {
			return true, "Disables TLS transport encryption for network socket actions."
		}
	case "config.log.redact_run_evidence":
		if b, ok := val.(bool); ok && !b {
			return true, "Disables redaction on captured run evidence logs, which may expose sensitive request/response data."
		}
	case "config.error_handling.continue_on_error":
		if b, ok := val.(bool); ok && b {
			return true, "Continues virtual-user execution after action errors, which can mask functional regressions."
		}
	case "config.browser.review_policy.allow_reviewed_javascript",
		"config.browser.review_policy.allow_review_required":
		if b, ok := val.(bool); ok && b {
			return true, "Permits executing custom JavaScript or review-required browser actions during test runs."
		}
	case "config.think_time.ignore":
		if b, ok := val.(bool); ok && b {
			return true, "Disables all think times, substantially increasing request rate per VUser against the target."
		}
	}
	return false, ""
}

func validateAndFilterAIAgentProposals(raw []rawAIAgentProposal, sourceScript *dsl.Script) []AIAgentSettingProposal {
	if sourceScript == nil || len(raw) == 0 {
		return nil
	}
	allowed := authorEditableScalarCatalogMap(sourceScript)
	if len(allowed) == 0 {
		return nil
	}
	cfgMap := decodeScriptConfigMap(sourceScript.Config)
	seenPaths := make(map[string]bool, min(len(raw), maxValidatedAIAgentProposals))
	out := make([]AIAgentSettingProposal, 0, min(len(raw), maxValidatedAIAgentProposals))

	for _, item := range raw {
		if len(out) >= maxValidatedAIAgentProposals {
			break
		}
		path := strings.TrimSpace(item.Path)
		if path == "" || seenPaths[path] {
			continue
		}
		meta, ok := allowed[path]
		if !ok {
			continue
		}
		proposedVal, valid := validateProposalValueForMeta(item.Value, meta)
		if !valid {
			continue
		}
		currentVal, present := readConfigValueFromMap(cfgMap, path)
		if isNoOpProposal(meta, currentVal, present, proposedVal) {
			continue
		}
		seenPaths[path] = true

		var baseline any
		if !fieldHidesBaselineValue(meta) && present {
			baseline = currentVal
		}
		caution, cautionReason := cautionReasonForProposal(path, proposedVal)
		out = append(out, AIAgentSettingProposal{
			Path:          path,
			Label:         proposalDisplayLabel(meta),
			BaselineValue: baseline,
			ProposedValue: proposedVal,
			Reason:        sanitizeProposalReason(item.Reason),
			Caution:       caution,
			CautionReason: cautionReason,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
