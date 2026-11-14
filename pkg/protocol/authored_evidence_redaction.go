package protocol

import "github.com/jasonczech/apexload/pkg/scrub"

// AuthoredEvidenceRedactor scrubs the script-authored REQUEST content an adapter
// writes into evidence (target, headers, params, request body). It is shared by
// the adapters that publish authored request evidence so the authored rule is
// defined once.
//
// With config.log.redact_run_evidence on (Retain false) authored content gets
// the adapter's full scrub (Full: the engine runtime redactor plus the generic
// value-shape scrub) and every sensitively named value is masked. Off (Retain
// true) only Authored applies: the engine's exact runtime matcher for
// platform-managed values and project rules, so an authored literal password
// or token stays visible; a sensitively named value is masked only when that
// matcher changed it.
type AuthoredEvidenceRedactor struct {
	Retain   bool
	Full     TextRedactor
	Authored TextRedactor
}

// maxAuthoredParamDepth bounds the param walk; deeper values are masked.
const maxAuthoredParamDepth = 8

// Text scrubs one authored string.
func (r AuthoredEvidenceRedactor) Text(value string) string {
	if !r.Retain {
		if r.Full == nil {
			return scrub.ValueLabel(value, scrub.Policy{})
		}
		return r.Full(value)
	}
	if value == "" {
		return ""
	}
	if r.Authored != nil {
		return r.Authored(value)
	}
	return value
}

// NamedValue scrubs one authored string whose NAME is sensitive (a header like
// Authorization, a param like password).
func (r AuthoredEvidenceRedactor) NamedValue(value string) string {
	if !r.Retain {
		return scrub.Redacted
	}
	if scrubbed := r.Text(value); scrubbed != value {
		return scrub.Redacted
	}
	return value
}

// Headers scrubs an action's headers and redacted headers into one map; nil
// when the action has none.
func (r AuthoredEvidenceRedactor) Headers(action *Action) map[string]string {
	if action == nil || (len(action.Headers) == 0 && len(action.RedactedHeaders) == 0) {
		return nil
	}
	out := make(map[string]string, len(action.Headers)+len(action.RedactedHeaders))
	policy := scrub.Policy{}
	for _, headers := range []map[string]string{action.Headers, action.RedactedHeaders} {
		for key, value := range headers {
			if policy.SensitiveHeader(key) {
				out[key] = r.NamedValue(value)
			} else {
				out[key] = r.Text(value)
			}
		}
	}
	return out
}

// Params scrubs an action's params, preferring the already-redacted copy when
// it is present; nil when both are empty.
func (r AuthoredEvidenceRedactor) Params(redacted, raw map[string]any) map[string]any {
	src := raw
	if len(redacted) > 0 {
		src = redacted
	}
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		if scrub.SensitiveName(k) {
			if text, ok := v.(string); ok {
				out[k] = r.NamedValue(text)
				continue
			}
			if !r.Retain {
				out[k] = scrub.Redacted
				continue
			}
		}
		out[k] = r.paramValue(v, 0)
	}
	return out
}

func (r AuthoredEvidenceRedactor) paramValue(v any, depth int) any {
	if v == nil {
		return nil
	}
	if depth > maxAuthoredParamDepth {
		return scrub.Redacted
	}
	switch typed := v.(type) {
	case string:
		return r.Text(typed)
	case []string:
		cp := make([]string, len(typed))
		for i, item := range typed {
			cp[i] = r.Text(item)
		}
		return cp
	case []any:
		cp := make([]any, len(typed))
		for i, item := range typed {
			cp[i] = r.paramValue(item, depth+1)
		}
		return cp
	case map[string]string:
		cp := make(map[string]string, len(typed))
		for k, item := range typed {
			if scrub.SensitiveName(k) {
				cp[k] = r.NamedValue(item)
			} else {
				cp[k] = r.Text(item)
			}
		}
		return cp
	case map[string]any:
		cp := make(map[string]any, len(typed))
		for k, item := range typed {
			if text, ok := item.(string); ok && scrub.SensitiveName(k) {
				cp[k] = r.NamedValue(text)
			} else if scrub.SensitiveName(k) && !r.Retain {
				cp[k] = scrub.Redacted
			} else {
				cp[k] = r.paramValue(item, depth+1)
			}
		}
		return cp
	default:
		return v
	}
}
